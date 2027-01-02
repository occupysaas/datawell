package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/mail"
	"github.com/occupysaas/datawell/internal/outbound"
)

// Event is what happened to a run, as webhooks call it.
type Event string

// These are all the events there are messages about.
const (
	Started   Event = "jobs.on_start"
	Succeeded Event = "jobs.on_success"
	Failed    Event = "jobs.on_failure"
	Late      Event = "jobs.on_duration_warning_threshold_exceeded"
)

// trial is a message that an administrator sends to see whether a destination
// works. It is about no job, and is tried once.
const trial Event = "datawell.test"

// Run is what a message says. It has no room for errors, parameters or output,
// because those can hold data from tables.
type Run struct {
	Event         Event
	JobID, RunID  int64 // JobID is 0 for a run without a job
	JobName, Step string
	At            time.Time
	JobPath, Path string // pages on this site, such as /jobs/7
}

// To is who hears of one event of a job.
type To struct {
	Emails       []string
	Destinations []string // IDs
}

const (
	mostDestinations = 3
	mostWaiting      = 10_000 // about: messages of the same moment can go over it
	keep             = 7 * 24 * time.Hour

	// A try gets sending. After taking, another server may think that this one
	// ended in the middle, so it has to be longer.
	sending = 30 * time.Second
	taking  = 2 * time.Minute
	atOnce  = 16
	// mailAtOnce leaves room for webhooks when the mail server is slow.
	mailAtOnce = 4
)

// waits are the times between tries.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// Check says what is wrong with to, for whoever saves it with a job.
func Check(ctx context.Context, db querier, to To) error {
	if _, err := addresses(to.Emails); err != nil {
		return err
	}
	if len(to.Destinations) > mostDestinations {
		return bad(fmt.Sprintf("Use up to %d destinations for each event.", mostDestinations))
	}
	for _, id := range to.Destinations {
		if !shape.MatchString(id) {
			return bad("There is no notification destination with one of these IDs.")
		}
	}
	var known int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM notification_destinations WHERE destination_id = ANY($1::uuid[])", to.Destinations).Scan(&known); err != nil {
		return err
	}
	distinct := slices.Compact(slices.Sorted(slices.Values(to.Destinations)))
	if known != len(distinct) {
		return bad("There is no notification destination with one of these IDs.")
	}
	return nil
}

// ErrFull means Queue dropped the messages because too many wait.
var ErrFull = errors.New("notification queue full")

// Queue adds the messages about a run. They are sent once tx is committed, and
// never if it isn't. Destinations that are gone are left out.
func Queue(ctx context.Context, tx pgx.Tx, run Run, to To) error {
	if !slices.Contains([]Event{Started, Succeeded, Failed, Late}, run.Event) {
		return fmt.Errorf("there are no messages about %q", run.Event)
	}
	emails := make([]string, len(to.Emails))
	for i, a := range to.Emails {
		emails[i] = strings.ToLower(strings.TrimSpace(a))
	}
	var ids []string
	for _, id := range to.Destinations {
		if shape.MatchString(id) {
			ids = append(ids, id)
		}
	}
	var waiting int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT FROM notifications WHERE done_at IS NULL LIMIT $1) w", mostWaiting).Scan(&waiting); err != nil {
		return err
	}
	if waiting >= mostWaiting {
		slog.Error("too many notifications wait, so one was dropped", "job", run.JobID, "run", run.RunID, "event", run.Event)
		return ErrFull
	}
	// Without this, deleting one meanwhile would fail the job's transaction.
	if _, err := tx.Exec(ctx, "SELECT FROM notification_destinations WHERE destination_id = ANY($1::uuid[]) ORDER BY destination_id FOR KEY SHARE", ids); err != nil {
		return err
	}
	// Someone who is named twice, also in a list of addresses, gets one message.
	_, err := tx.Exec(ctx, `INSERT INTO notifications (destination_id, address, direct, through, event, job_id, run_id, job_name, happened_at, run_path, job_path, step)
		SELECT NULL::uuid, address, bool_or(id IS NULL), coalesce(array_agg(id) FILTER (WHERE id IS NOT NULL), '{}'),
			$3::text, $4::bigint, $5::bigint, $6::text, $7::timestamptz, $8::text, $9::text, $10::text FROM (
				SELECT NULL::uuid AS id, unnest($1::text[]) AS address
				UNION ALL SELECT destination_id, unnest(addresses) FROM notification_destinations WHERE destination_id = ANY($2::uuid[])
			) named GROUP BY address
		UNION ALL SELECT destination_id, NULL, false, '{}'::uuid[], $3::text, $4::bigint, $5::bigint, $6::text, $7::timestamptz, $8::text, $9::text, $10::text FROM notification_destinations
			WHERE destination_id = ANY($2::uuid[]) AND type <> 'EMAIL'`,
		emails, ids, string(run.Event), run.JobID, run.RunID, run.JobName, run.At, run.Path, run.JobPath, run.Step)
	return err
}

// message is one that this server is sending.
type message struct {
	id, destination, address string
	taken, tries             int
	Run
}

// place is what can be slow by itself.
func (m message) place() string {
	if m.address != "" {
		return "mail"
	}
	return m.destination
}

// stop is a problem that another try won't solve.
type stop struct{ error }

// Run sends messages until ctx ends, then finishes those it began.
func (s *Service) Run(ctx context.Context) {
	client := s.client()
	var work sync.WaitGroup
	defer work.Wait()
	var mu sync.Mutex
	busy := map[string]int{}
	slots, freed := make(chan struct{}, atOnce), make(chan struct{}, 1)
	tidied := time.Time{}
	for {
		if time.Since(tidied) > time.Hour {
			tidied = time.Now()
			if _, err := s.DB.Exec(ctx, "DELETE FROM notifications WHERE done_at < now() - $1::interval", keep); err != nil && ctx.Err() == nil {
				slog.Error("delete old notifications", "error", err)
			}
		}
		idle := true
		select {
		case slots <- struct{}{}:
			mu.Lock()
			var full []string
			mailFull := busy["mail"] >= mailAtOnce
			for place, n := range busy {
				if place != "mail" && n > 0 {
					full = append(full, place)
				}
			}
			mu.Unlock()
			m, err := s.take(ctx, full, mailFull)
			if err != nil {
				<-slots
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.Error("look for notifications", "error", err)
				}
				break
			}
			idle = false
			mu.Lock()
			busy[m.place()]++
			mu.Unlock()
			work.Go(func() {
				defer func() {
					mu.Lock()
					if busy[m.place()]--; busy[m.place()] == 0 {
						delete(busy, m.place())
					}
					mu.Unlock()
					<-slots
					select {
					case freed <- struct{}{}:
					default:
					}
				}()
				s.try(context.WithoutCancel(ctx), client, m)
			})
		default: // every slot is busy
		}
		if !idle && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-freed:
		case <-time.After(5 * time.Second):
		}
	}
}

// take claims one message that is due. If this server ends in the middle, another
// one takes it later.
func (s *Service) take(ctx context.Context, busy []string, mailBusy bool) (m message, err error) {
	err = s.DB.QueryRow(ctx, `UPDATE notifications SET taken = taken + 1, next_at = now() + $1::interval
		WHERE notification_id = (SELECT notification_id FROM notifications WHERE done_at IS NULL AND next_at <= now()
			AND CASE WHEN address IS NOT NULL THEN NOT $2 ELSE destination_id <> ALL(coalesce($3::uuid[], '{}')) END
			ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING notification_id::text, coalesce(destination_id::text, ''), coalesce(address, ''), taken,
			event, job_id, run_id, job_name, step, happened_at, run_path, job_path`, taking, mailBusy, busy).
		Scan(&m.id, &m.destination, &m.address, &m.taken, &m.Event, &m.JobID, &m.RunID, &m.JobName, &m.Step, &m.At, &m.Path, &m.JobPath)
	return m, err
}

// begin counts a try just before it. It says no if another server took the message
// meanwhile, or if every try was used without anyone noting how the last one went.
func (s *Service) begin(ctx context.Context, m *message) bool {
	again := len(waits)
	if m.Event == trial {
		again = 0
	}
	err := s.DB.QueryRow(ctx, `UPDATE notifications SET tries = tries + 1, next_at = now() + $3::interval
		WHERE notification_id = $1 AND taken = $2 AND done_at IS NULL AND tries <= $4 RETURNING tries`, m.id, m.taken, taking, again).Scan(&m.tries)
	if errors.Is(err, pgx.ErrNoRows) {
		_, err = s.DB.Exec(ctx, `UPDATE notifications SET done_at = now(), problem = 'nobody knows whether the last try arrived'
			WHERE notification_id = $1 AND taken = $2 AND done_at IS NULL AND tries > $3`, m.id, m.taken, again)
		if err == nil {
			return false
		}
	}
	if err != nil {
		slog.Error("begin to send a notification", "notification", m.id, "error", err)
	}
	return err == nil
}

// try sends a message once and remembers how that went.
func (s *Service) try(ctx context.Context, client *http.Client, m message) {
	attempt, cancel := context.WithTimeout(ctx, sending)
	defer cancel()
	if !s.begin(attempt, &m) {
		return
	}
	problem := s.send(attempt, client, m)
	after, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var err error
	var final stop
	last := errors.As(problem, &final) || m.tries > len(waits) || m.Event == trial
	// taken says whether another server took over meanwhile.
	switch {
	case problem == nil:
		_, err = s.DB.Exec(after, "UPDATE notifications SET done_at = now(), problem = '' WHERE notification_id = $1 AND taken = $2 AND done_at IS NULL", m.id, m.taken)
	case last:
		slog.Warn("a notification was not sent", "notification", m.id, "destination", m.destination, "job", m.JobID, "run", m.RunID, "tries", m.tries, "problem", problem)
		_, err = s.DB.Exec(after, "UPDATE notifications SET done_at = now(), problem = $3 WHERE notification_id = $1 AND taken = $2 AND done_at IS NULL", m.id, m.taken, problem.Error())
	default:
		_, err = s.DB.Exec(after, "UPDATE notifications SET next_at = now() + $4::interval, problem = $3 WHERE notification_id = $1 AND taken = $2 AND done_at IS NULL", m.id, m.taken, problem.Error(), waits[m.tries-1])
	}
	if err != nil {
		slog.Error("remember what became of a notification", "notification", m.id, "error", err)
	}
}

// send returns only problems that everyone may read: no addresses, passwords or
// answers.
func (s *Service) send(ctx context.Context, client *http.Client, m message) error {
	if m.address != "" {
		return s.sendMail(ctx, m)
	}
	d, err := find(ctx, s.DB, m.destination, "")
	if err != nil {
		var gone *httpapi.Error
		if errors.As(err, &gone) {
			return stop{errors.New("the destination was deleted")}
		}
		slog.Error("read a notification destination", "destination", m.destination, "error", err)
		return errors.New("the destination could not be read")
	}
	if s.Key == nil {
		return errors.New("DATAWELL_ENCRYPTION_KEY is not set")
	}
	raw, err := s.Key.Open(place(d.id), d.secret)
	if err != nil {
		return errors.New("DATAWELL_ENCRYPTION_KEY is not the key that this destination was saved with")
	}
	var t target
	if err := json.Unmarshal(raw, &t); err != nil {
		return stop{errors.New("the destination could not be read")}
	}
	var body any = s.payload(m)
	if d.kind == slack {
		body = map[string]string{"text": s.chat(m)}
	}
	return post(ctx, client, t, m, body)
}

func post(ctx context.Context, client *http.Client, t target, m message, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return stop{errors.New("the message could not be written")}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(data))
	if err != nil {
		return stop{errors.New("the address of the destination is wrong")}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "DataWell")
	req.Header.Set("X-DataWell-Message", m.id)
	req.Header.Set("X-DataWell-Time", m.At.UTC().Format(time.RFC3339))
	if t.Username != "" {
		req.SetBasicAuth(t.Username, t.Password)
	}
	res, err := client.Do(req)
	if err != nil {
		// The error's own text has the address in it.
		switch {
		case errors.Is(err, errPrivate):
			return stop{errPrivate}
		case errors.Is(err, context.DeadlineExceeded):
			return errors.New("the destination didn't answer in time")
		}
		return errors.New("the destination could not be reached")
	}
	_ = res.Body.Close()
	problem := fmt.Errorf("the destination answered with status %d", res.StatusCode)
	switch c := res.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c >= 500, c == http.StatusRequestTimeout, c == http.StatusTooEarly, c == http.StatusTooManyRequests:
		return problem
	}
	return stop{problem}
}

var errPrivate = errors.New("the destination is on a private network that DATAWELL_NOTIFICATION_NETWORKS doesn't open, or needs https")

// client connects to public addresses with HTTPS, and to the opened networks with
// or without it. It checks the address of each connection, not the name.
func (s *Service) client() *http.Client {
	check := func(open func(netip.Addr) bool) *http.Transport {
		return outbound.Transport(func(to netip.AddrPort) error {
			if !open(to.Addr()) {
				return errPrivate
			}
			return nil
		})
	}
	return &http.Client{
		Transport:     byScheme{secure: check(s.Networks.Allows), plain: check(s.Networks.Listed)},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type byScheme struct{ secure, plain http.RoundTripper }

func (b byScheme) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme == "https" {
		return b.secure.RoundTrip(r)
	}
	return b.plain.RoundTrip(r)
}

func (s *Service) link(path string) string {
	if s.URL == "" || path == "" {
		return ""
	}
	return s.URL + path
}

// payload is what Databricks' documentation describes. IDs are text, because
// JavaScript would round large numbers.
func (s *Service) payload(m message) map[string]any {
	if m.Event == trial {
		return map[string]any{"event_type": m.Event, "workspace_id": "1", "links": []map[string]string{}}
	}
	links := []map[string]string{}
	for _, l := range [][2]string{{"Run", s.link(m.Path)}, {"Job", s.link(m.JobPath)}} {
		if l[1] != "" {
			links = append(links, map[string]string{"text": l[0], "href": l[1]})
		}
	}
	out := map[string]any{
		"event_type":   m.Event,
		"workspace_id": "1", // DataWell has one workspace
		"run":          map[string]string{"run_id": strconv.FormatInt(m.RunID, 10)},
		"job":          map[string]string{"job_id": strconv.FormatInt(m.JobID, 10), "name": m.JobName},
		"links":        links,
	}
	if m.JobID == 0 { // a run without a job
		out["job"] = map[string]string{"name": m.JobName}
	}
	if m.Step != "" {
		out["task"] = map[string]string{"task_key": m.Step}
	}
	return out
}

// about names the job, and the step if the message is about one. Without that, a step
// that is tried again would read as if the job had failed.
func (m message) about() string {
	if m.Step == "" {
		return m.JobName
	}
	return m.JobName + " › " + m.Step
}

var said = map[Event]string{Started: "started", Succeeded: "succeeded", Failed: "failed", Late: "is taking longer than its limit"}

// chat is the text for Slack. Escaping these three keeps a job's name from
// mentioning a whole channel or hiding where a link goes.
func (s *Service) chat(m message) string {
	if m.Event == trial {
		return "This is a test message from DataWell."
	}
	name := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(strings.Join(strings.Fields(m.about()), " "))
	out := name + " " + said[m.Event] + " (" + when(m.At) + ")"
	if link := s.link(m.Path); link != "" {
		out += "\n<" + link + "|View the run>"
	}
	return out
}

func when(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

var texts = map[Event]string{Started: "email.jobStarted", Succeeded: "email.jobSucceeded", Failed: "email.jobFailed", Late: "email.jobLate"}

func (s *Service) sendMail(ctx context.Context, m message) error {
	if s.Mail == nil {
		return stop{errors.New("email isn't set up")}
	}
	// Whoever was taken off a list since then doesn't hear of the job any more.
	var wanted bool
	if err := s.DB.QueryRow(ctx, `SELECT direct OR EXISTS (SELECT FROM notification_destinations d WHERE d.destination_id = ANY(n.through) AND n.address = ANY(d.addresses))
		FROM notifications n WHERE notification_id = $1`, m.id).Scan(&wanted); err != nil {
		return errors.New("the destination could not be read")
	}
	if !wanted {
		return stop{errors.New("the address was removed from the destination")}
	}
	var language string
	active := true
	err := s.DB.QueryRow(ctx, "SELECT coalesce(language, ''), active AND NOT removed FROM users WHERE email_matches(email, $1)", m.address).Scan(&language, &active)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return errors.New("the account could not be read")
	}
	if !active {
		return stop{errors.New("the account is turned off")}
	}
	out := mail.Message{
		To: m.address, Language: language, ID: m.id,
		Text:   mail.Phrase{Key: texts[m.Event], Values: map[string]string{"job": m.about()}},
		Link:   s.link(m.Path),
		Button: mail.Phrase{Key: "email.jobButton"},
		Note:   mail.Phrase{Key: "email.jobNote", Values: map[string]string{"time": when(m.At)}},
	}
	if m.Event == trial {
		out = mail.Message{To: m.address, Language: language, ID: m.id, Text: mail.Phrase{Key: "email.testText"}}
	}
	err = s.Mail.Send(ctx, out)
	if err == nil {
		return nil
	}
	slog.Warn("the mail server didn't take a notification", "notification", m.id, "error", err)
	if errors.Is(err, mail.ErrRefused) {
		return stop{errors.New("the mail server refused the message")}
	}
	return errors.New("the mail server didn't take the message")
}
