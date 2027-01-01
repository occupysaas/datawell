package notifications

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/mail"
	"github.com/occupysaas/datawell/internal/mail/mailtest"
	"github.com/occupysaas/datawell/internal/outbound"
	"github.com/occupysaas/datawell/internal/sealed"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

// receiver is a webhook that remembers what it got.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	got    []*http.Request
	bodies []string
	status int
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{status: 200}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got, r.bodies = append(r.got, q), append(r.bodies, string(body))
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(r.status)
		_, _ = w.Write([]byte("ANSWER-SECRET"))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int) { r.mu.Lock(); r.status = status; r.mu.Unlock() }

func (r *receiver) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.got) }

func newKey(t *testing.T, fill byte) *sealed.Key {
	t.Helper()
	k, err := sealed.Read(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newService(t *testing.T) *Service {
	t.Helper()
	return &Service{DB: storetest.New(t), Key: newKey(t, 1), URL: "https://datawell.example.com",
		Networks: outbound.Networks{netip.MustParsePrefix("127.0.0.0/8")}}
}

func (s *Service) add(t *testing.T, kind, address, name, password string) (id string) {
	t.Helper()
	if err := s.DB.QueryRow(t.Context(), "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		t.Fatal(err)
	}
	secret, err := s.seal(id, webhook, target{address, name, password})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(t.Context(), "INSERT INTO notification_destinations (destination_id, name, type, secret, sign_in) VALUES ($1, 'x', $2, $3, $4)", id, kind, secret, name != ""); err != nil {
		t.Fatal(err)
	}
	return id
}

var failure = Run{Event: Failed, JobID: 7, RunID: 9007199254740993, JobName: "Night load", At: time.Date(2026, 12, 30, 20, 25, 0, 0, time.UTC), Path: "/jobs/7/runs/9", JobPath: "/jobs/7"}

func (s *Service) queue(t *testing.T, run Run, to To) {
	t.Helper()
	if err := pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error { return Queue(t.Context(), tx, run, to) }); err != nil {
		t.Fatal(err)
	}
}

// once sends everything that is due, one after the other.
func (s *Service) once(t *testing.T) (n int) {
	t.Helper()
	for ; ; n++ {
		m, err := s.take(t.Context(), nil, false)
		if err == pgx.ErrNoRows {
			return n
		}
		if err != nil {
			t.Fatal(err)
		}
		s.try(t.Context(), s.client(), m)
	}
}

func (s *Service) row(t *testing.T) (done bool, tries int, wait time.Duration, problem string) {
	t.Helper()
	if err := s.DB.QueryRow(t.Context(), "SELECT done_at IS NOT NULL, tries, next_at - now(), problem FROM notifications").Scan(&done, &tries, &wait, &problem); err != nil {
		t.Fatal(err)
	}
	return done, tries, wait, problem
}

func (s *Service) due(t *testing.T) {
	t.Helper()
	if _, err := s.DB.Exec(t.Context(), "UPDATE notifications SET next_at = now()"); err != nil {
		t.Fatal(err)
	}
}

func TestWhatAWebhookGets(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	s.queue(t, failure, To{Destinations: []string{s.add(t, "WEBHOOK", r.URL+"/hook", "ada", "pass")}})
	s.once(t)
	if r.count() != 1 {
		t.Fatalf("%d messages", r.count())
	}
	if name, password, _ := r.got[0].BasicAuth(); name != "ada" || password != "pass" || r.got[0].Header.Get("X-DataWell-Message") == "" || r.got[0].Header.Get("X-DataWell-Time") != "2026-12-30T20:25:00Z" {
		t.Errorf("header = %v", r.got[0].Header)
	}
	want := `{"event_type":"jobs.on_failure","job":{"job_id":"7","name":"Night load"},"links":[{"href":"https://datawell.example.com/jobs/7/runs/9","text":"Run"},{"href":"https://datawell.example.com/jobs/7","text":"Job"}],"run":{"run_id":"9007199254740993"},"workspace_id":"1"}`
	if r.bodies[0] != want {
		t.Errorf("body = %s", r.bodies[0])
	}
	if done, _, _, problem := s.row(t); !done || problem != "" {
		t.Errorf("done %v, problem %q", done, problem)
	}
}

func TestAJobsNameStaysText(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	smtp := mailtest.New(t)
	sender, err := mail.New(mail.Config{Addr: smtp.Addr, From: "datawell@example.com", TLS: "off"}, s.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.Mail = sender
	run := failure
	run.JobName = "<!channel> <b>Load</b>\r\nBcc: eve@example.com & <https://evil.example.com|click>"
	s.queue(t, run, To{Emails: []string{"mei@example.com"}, Destinations: []string{s.add(t, "SLACK", r.URL, "", "")}})
	s.once(t)
	var chat map[string]string
	if err := json.Unmarshal([]byte(r.bodies[0]), &chat); err != nil || len(chat) != 1 {
		t.Fatalf("%v in %s", err, r.bodies[0])
	}
	if want := "&lt;!channel&gt; &lt;b&gt;Load&lt;/b&gt; Bcc: eve@example.com &amp; &lt;https://evil.example.com|click&gt; failed (2026-12-30 20:25 UTC)\n<https://datawell.example.com/jobs/7/runs/9|View the run>"; chat["text"] != want {
		t.Errorf("text = %s", chat["text"])
	}
	if len(smtp.Messages()) != 1 {
		t.Fatalf("%d emails", len(smtp.Messages()))
	}
	header, text, page := mailtest.Read(t, smtp.Messages()[0].Data)
	if !strings.Contains(header.Get("Subject"), "Load") || !strings.Contains(text, "Load") {
		t.Errorf("the name is missing: %v %s", header, text)
	}
	if header.Get("Bcc") != "" || strings.Contains(page, "<b>") || strings.Contains(page, "<!channel>") {
		t.Errorf("the name became more than text: %v %s", header, page)
	}
}

func TestEmailsAboutARun(t *testing.T) {
	t.Parallel()
	s := newService(t)
	smtp := mailtest.New(t)
	var err error
	if s.Mail, err = mail.New(mail.Config{Addr: smtp.Addr, From: "datawell@example.com", TLS: "off"}, s.URL); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"mei@example.com", "gone@example.com"} {
		if _, err := auth.AddUser(t.Context(), s.DB, auth.User{Email: email, DisplayName: "Mei"}, "correct horse battery"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec(t.Context(), `UPDATE users SET language = 'de' WHERE email = 'mei@example.com';
		UPDATE users SET active = false WHERE email = 'gone@example.com';
		INSERT INTO notification_destinations (destination_id, name, type, addresses) VALUES ('00000000-0000-4000-8000-000000000001', 'x', 'EMAIL', '{mei@example.com,team@example.com}')`); err != nil {
		t.Fatal(err)
	}
	s.queue(t, failure, To{Emails: []string{"Mei@example.com", "gone@example.com"}, Destinations: []string{"00000000-0000-4000-8000-000000000001"}})
	s.once(t)
	got := map[string]string{}
	for _, m := range smtp.Messages() {
		header, text, _ := mailtest.Read(t, m.Data)
		if got[m.To] != "" {
			t.Errorf("two emails to %s", m.To)
		}
		got[m.To] = header.Get("Subject")
		if !strings.Contains(text, "https://datawell.example.com/jobs/7/runs/9") {
			t.Errorf("no link in %s", text)
		}
	}
	if len(got) != 2 || !strings.Contains(got["mei@example.com"], "fehlgeschlagen") || got["team@example.com"] != "Night load failed" {
		t.Errorf("emails = %v", got)
	}
}

func TestTriesAndGivingUp(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	id := s.add(t, "WEBHOOK", r.URL, "", "")
	s.queue(t, failure, To{Destinations: []string{id}})
	r.answer(503)
	schedule := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	if !slices.Equal(waits, schedule) {
		t.Fatalf("waits = %v", waits)
	}
	earlier := time.Duration(0)
	for n, want := range schedule {
		s.once(t)
		if done, tries, wait, problem := s.row(t); done || tries != n+1 || wait <= earlier || wait > want || problem != "the destination answered with status 503" {
			t.Fatalf("try %d: done %v, tries %d, waits %v, %q", n+1, done, tries, wait, problem)
		}
		earlier = want
		s.due(t)
	}
	s.once(t)
	if done, tries, _, _ := s.row(t); !done || tries != len(waits)+1 || r.count() != tries {
		t.Errorf("done %v after %d tries, %d arrived", done, tries, r.count())
	}
	first := r.got[0].Header.Get("X-DataWell-Message")
	for _, q := range r.got {
		if q.Header.Get("X-DataWell-Message") != first {
			t.Error("the ID changed between tries")
		}
	}
	// These don't get better by waiting. A redirect isn't followed.
	for _, status := range []int{400, 401, 404, 410, 302, 307} {
		if _, err := s.DB.Exec(t.Context(), "DELETE FROM notifications"); err != nil {
			t.Fatal(err)
		}
		before := r.count()
		r.answer(status)
		s.queue(t, failure, To{Destinations: []string{id}})
		s.once(t)
		if done, _, _, _ := s.row(t); !done || r.count() != before+1 {
			t.Errorf("status %d: done %v, %d requests", status, done, r.count()-before)
		}
	}
}

func TestPrivateAddressesAreRefused(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	local := strings.Replace(r.URL, "127.0.0.1", "localhost", 1) // a name, checked when it connects
	for name, networks := range map[string]outbound.Networks{"none open": nil, "another open": {netip.MustParsePrefix("10.0.0.0/8")}} {
		s.Networks = networks
		for _, address := range []string{r.URL, local, strings.Replace(r.URL, "http:", "https:", 1)} {
			if err := post(t.Context(), s.client(), target{URL: address}, message{id: "x"}, "x"); err == nil || !strings.Contains(err.Error(), "private network") {
				t.Errorf("%s, %s: %v", name, address, err)
			}
		}
	}
	if r.count() != 0 {
		t.Error("a request arrived")
	}
}

func TestSecretsStayOutOfProblemsAndLogs(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	s, r := newService(t), newReceiver(t)
	closed := httptest.NewServer(nil)
	closed.Close()
	r.answer(404)
	for _, address := range []string{r.URL + "/URL-SECRET", closed.URL + "/URL-SECRET"} {
		s.queue(t, failure, To{Destinations: []string{s.add(t, "WEBHOOK", address, "NAME-SECRET", "PASS-SECRET")}})
	}
	for range len(waits) + 1 {
		s.once(t)
		if _, err := s.DB.Exec(t.Context(), "UPDATE notifications SET next_at = now() WHERE done_at IS NULL"); err != nil {
			t.Fatal(err)
		}
	}
	var stored string
	if err := s.DB.QueryRow(t.Context(), "SELECT string_agg(n::text, ' ') FROM notifications n").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored+log.String(), "SECRET") || !strings.Contains(log.String(), "a notification was not sent") {
		t.Errorf("stored %s\nlogged %s", stored, log.String())
	}
}

func TestAnotherKeyNeverSends(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	s.queue(t, failure, To{Destinations: []string{s.add(t, "WEBHOOK", r.URL, "", "")}})
	for _, key := range []*sealed.Key{newKey(t, 2), nil} {
		s.Key = key
		s.once(t)
		if done, _, _, problem := s.row(t); done || !strings.Contains(problem, "DATAWELL_ENCRYPTION_KEY") || r.count() != 0 {
			t.Errorf("done %v, %q, %d sent", done, problem, r.count())
		}
		s.due(t)
	}
	s.Key = newKey(t, 1) // putting the right one back is enough
	s.once(t)
	if r.count() != 1 {
		t.Errorf("%d sent", r.count())
	}
}

func TestNothingIsLostOrSentTwiceAtOnce(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	id := s.add(t, "WEBHOOK", r.URL, "", "")
	// One that isn't committed is never sent.
	tx, err := s.DB.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if err := Queue(t.Context(), tx, failure, To{Destinations: []string{id}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.queue(t, failure, To{Destinations: []string{id, id}})
	first, err := s.take(t.Context(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.take(t.Context(), nil, false); err != pgx.ErrNoRows {
		t.Fatalf("a second server took it too: %v", err)
	}
	// The first server ended in the middle. Another one goes on.
	s.due(t)
	second, err := s.take(t.Context(), nil, false)
	if err != nil || second.id != first.id {
		t.Fatalf("%v, %v", second.id, err)
	}
	// What the first one says now no longer counts.
	s.try(t.Context(), s.client(), first)
	if done, _, _, _ := s.row(t); done || r.count() != 0 {
		t.Errorf("the earlier server went on: done %v, %d sent", done, r.count())
	}
	s.try(t.Context(), s.client(), second)
	if done, _, _, problem := s.row(t); !done || problem != "" || r.count() != 1 {
		t.Errorf("done %v, %q", done, problem)
	}
}

func TestServersThatStopInTheMiddle(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	s.queue(t, failure, To{Destinations: []string{s.add(t, "WEBHOOK", r.URL, "", "")}})
	take := func() message {
		t.Helper()
		s.due(t)
		m, err := s.take(t.Context(), nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// Stopping before sending uses up no try.
	for range len(waits) + 3 {
		take()
	}
	r.answer(503)
	s.try(t.Context(), s.client(), take())
	if done, tries, _, _ := s.row(t); done || tries != 1 {
		t.Fatalf("done %v after %d tries", done, tries)
	}
	// If nobody can note how it went, it still ends.
	for range len(waits) {
		if m := take(); !s.begin(t.Context(), &m) {
			t.Fatal("a try was refused")
		}
	}
	s.try(t.Context(), s.client(), take())
	if done, tries, _, problem := s.row(t); !done || tries != len(waits)+1 || problem == "" || r.count() != 1 {
		t.Errorf("done %v, %d tries, %q, %d sent", done, tries, problem, r.count())
	}
}

func TestListsThatChangeWhileAMessageWaits(t *testing.T) {
	t.Parallel()
	for _, deleted := range []string{"a", "b"} { // either one can be the last that a message remembers
		t.Run(deleted, func(t *testing.T) { listChanges(t, deleted) })
	}
}

func listChanges(t *testing.T, deleted string) {
	s := newService(t)
	smtp := mailtest.New(t)
	var err error
	if s.Mail, err = mail.New(mail.Config{Addr: smtp.Addr, From: "datawell@example.com", TLS: "off"}, s.URL); err != nil {
		t.Fatal(err)
	}
	a, b := "00000000-0000-4000-8000-00000000000a", "00000000-0000-4000-8000-00000000000b"
	run := func(sql string) {
		t.Helper()
		if _, err := s.DB.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	run(`INSERT INTO notification_destinations (destination_id, name, type, addresses) VALUES
		('` + a + `', 'a', 'EMAIL', '{both@example.com,removed@example.com,stays@example.com,named@example.com}'), ('` + b + `', 'b', 'EMAIL', '{both@example.com,removed@example.com,stays@example.com}')`)
	s.queue(t, failure, To{Emails: []string{"named@example.com"}, Destinations: []string{a, b}})
	run("DELETE FROM notification_destinations WHERE name = '" + deleted + "'")
	run("UPDATE notification_destinations SET addresses = '{both@example.com,stays@example.com}'")
	s.once(t)
	got := map[string]int{}
	for _, m := range smtp.Messages() {
		got[m.To]++
	}
	if len(got) != 3 || got["both@example.com"] != 1 || got["named@example.com"] != 1 || got["stays@example.com"] != 1 {
		t.Errorf("emails = %v", got)
	}
}

func TestASlowPlaceHoldsUpNobodyElse(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	arrived, release := make(chan struct{}, 40), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { arrived <- struct{}{}; <-release }))
	defer slow.Close()
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	to := s.add(t, "WEBHOOK", slow.URL, "", "")
	for range atOnce + 4 {
		s.queue(t, failure, To{Destinations: []string{to}})
	}
	s.queue(t, failure, To{Destinations: []string{s.add(t, "WEBHOOK", r.URL, "", "")}})
	ctx, end := context.WithCancel(t.Context())
	defer end()
	ended := make(chan struct{})
	go func() { s.Run(ctx); close(ended) }()
	<-arrived
	for until := time.Now().Add(10 * time.Second); r.count() == 0 && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	if r.count() != 1 {
		t.Error("the other place got nothing")
	}
	// Stopping waits for what was begun.
	end()
	select {
	case <-ended:
		t.Error("it stopped in the middle of a message")
	case <-time.After(100 * time.Millisecond):
	}
	free()
	<-ended
	var sent int
	if err := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM notifications WHERE done_at IS NOT NULL AND destination_id = $1", to).Scan(&sent); err != nil || sent != 1 {
		t.Errorf("%d of the slow place's are done, %v", sent, err)
	}
}

func TestServersShareTheWork(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	for range 10 {
		id := s.add(t, "WEBHOOK", r.URL, "", "")
		for range 3 {
			s.queue(t, failure, To{Destinations: []string{id}})
		}
	}
	ctx, end := context.WithCancel(t.Context())
	var work sync.WaitGroup
	for range 2 {
		work.Go(func() { s.Run(ctx) })
	}
	for until := time.Now().Add(time.Minute); r.count() < 30 && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	end()
	work.Wait() // and what was begun is finished
	seen := map[string]bool{}
	for _, q := range r.got {
		seen[q.Header.Get("X-DataWell-Message")] = true
	}
	var waiting int
	if err := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM notifications WHERE done_at IS NULL").Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 30 || len(r.got) != 30 || waiting != 0 {
		t.Errorf("%d messages arrived %d times, %d wait", len(seen), len(r.got), waiting)
	}
}

func TestCheckAndQueueLimits(t *testing.T) {
	t.Parallel()
	s := newService(t)
	id := s.add(t, "WEBHOOK", "https://a.example.com", "", "")
	if err := Check(t.Context(), s.DB, To{Emails: []string{"mei@example.com"}, Destinations: []string{id, id}}); err != nil {
		t.Error(err)
	}
	for name, to := range map[string]To{
		"four": {Destinations: []string{id, id, id, id}}, "unknown": {Destinations: []string{"00000000-0000-4000-8000-000000000001"}},
		"no ID": {Destinations: []string{"x"}}, "no address": {Emails: []string{"mei"}},
	} {
		if err := Check(t.Context(), s.DB, to); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	// A full queue drops the message, and the run goes on.
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO notifications (address, direct, event, job_id, run_id, job_name, happened_at, run_path, job_path)
		SELECT 'a@example.com', true, 'jobs.on_start', 1, 1, 'x', now(), '', '' FROM generate_series(1, $1)`, mostWaiting); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error { return Queue(t.Context(), tx, failure, To{Destinations: []string{id}}) }); err != ErrFull {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRow(t.Context(), "SELECT count(*) FROM notifications").Scan(&n); err != nil || n != mostWaiting {
		t.Errorf("%d messages, %v", n, err)
	}
	err := pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error { return Queue(t.Context(), tx, Run{Event: "jobs.on_other"}, To{}) })
	if err == nil {
		t.Error("an unknown event is accepted")
	}
}

func TestATrialIsTriedOnce(t *testing.T) {
	t.Parallel()
	s, r := newService(t), newReceiver(t)
	smtp := mailtest.New(t)
	var err error
	if s.Mail, err = mail.New(mail.Config{Addr: smtp.Addr, From: "datawell@example.com", TLS: "off"}, s.URL); err != nil {
		t.Fatal(err)
	}
	s.Auth = &auth.Service{DB: s.DB}
	ada := auth.User{Administrator: true}
	if err := s.DB.QueryRow(t.Context(), "INSERT INTO users (email, display_name, password_hash, administrator) VALUES ('ada@example.com', 'Ada', '', true) RETURNING user_id").Scan(&ada.ID); err != nil {
		t.Fatal(err)
	}
	trial := func(id string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/", nil)
		req.SetPathValue("id", id)
		if err := s.test(httptest.NewRecorder(), req, ada); err != nil {
			t.Fatal(err)
		}
		s.once(t)
	}
	hook := s.add(t, "WEBHOOK", r.URL+"/hook", "", "")
	trial(hook)
	trial(s.add(t, "SLACK", r.URL+"/chat", "", ""))
	want := []string{`{"event_type":"datawell.test","links":[],"workspace_id":"1"}`, `{"text":"This is a test message from DataWell."}`}
	if !slices.Equal(r.bodies, want) {
		t.Errorf("bodies = %q", r.bodies)
	}
	var list string
	if err := s.DB.QueryRow(t.Context(), "INSERT INTO notification_destinations (name, type, addresses) VALUES ('x', 'EMAIL', '{a@example.com,b@example.com}') RETURNING destination_id::text").Scan(&list); err != nil {
		t.Fatal(err)
	}
	trial(list)
	if got := smtp.Messages(); len(got) != 2 {
		t.Fatalf("%d emails", len(got))
	} else if _, text, _ := mailtest.Read(t, got[0].Data); !strings.Contains(text, "This is a test message.") || strings.Contains(text, "job") {
		t.Errorf("text = %s", text)
	}

	// A server that ended before it could note the result: nobody sends it again.
	req := httptest.NewRequest("POST", "/", nil)
	req.SetPathValue("id", hook)
	if err := s.test(httptest.NewRecorder(), req, ada); err != nil {
		t.Fatal(err)
	}
	if m, err := s.take(t.Context(), nil, false); err != nil || !s.begin(t.Context(), &m) {
		t.Fatalf("take: %v", err)
	}
	s.due(t)
	sent := r.count()
	s.once(t)
	if r.count() != sent {
		t.Error("the test was sent again")
	}

	r.answer(503)
	trial(hook)
	s.due(t)
	if n := s.once(t); n != 0 {
		t.Errorf("tried %d more times", n)
	}
	var problem string
	if err := s.DB.QueryRow(t.Context(), "SELECT problem FROM notifications WHERE done_at IS NOT NULL ORDER BY created_at DESC LIMIT 1").Scan(&problem); err != nil || !strings.Contains(problem, "503") {
		t.Errorf("problem = %q, %v", problem, err)
	}
}

// A step that is tried again mustn't read as if its job had failed.
func TestStepIsNamed(t *testing.T) {
	s := &Service{}
	m := message{Run: Run{Event: Failed, JobName: "Nightly"}}
	if got := s.chat(m); !strings.HasPrefix(got, "Nightly failed") || s.payload(m)["task"] != nil {
		t.Error(got)
	}
	if got := fmt.Sprint(s.payload(m)["job"]); got != "map[name:Nightly]" {
		t.Error("a run without a job", got)
	}
	m.Step = "load"
	if got := s.chat(m); !strings.HasPrefix(got, "Nightly › load failed") || fmt.Sprint(s.payload(m)["task"]) != "map[task_key:load]" {
		t.Error(got)
	}
}
