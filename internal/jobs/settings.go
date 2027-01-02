package jobs

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/notifications"
)

const (
	mostTasks      = 100
	mostRetries    = 20
	mostAtOnce     = 1000
	mostParameters = 100
	mostSeconds    = 30 * 24 * 60 * 60
	mostMillis     = 24 * 60 * 60 * 1000
)

func bad(format string, a ...any) error {
	return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf(format, a...))
}

// settings are what DataWell can do of the compatible API's settings of a job. Any other
// field is refused by name, so that nobody believes that it works.
type settings struct {
	Name                 string            `json:"name,omitempty"`
	Description          string            `json:"description,omitempty"`
	Tags                 map[string]string `json:"tags,omitempty"`
	Tasks                []task            `json:"tasks,omitempty"`
	JobClusters          []jobCluster      `json:"job_clusters,omitempty"`
	Parameters           []parameter       `json:"parameters,omitempty"`
	RunAs                *runAs            `json:"run_as,omitempty"`
	MaxConcurrentRuns    *int              `json:"max_concurrent_runs,omitempty"`
	TimeoutSeconds       int               `json:"timeout_seconds,omitempty"`
	Queue                *queue            `json:"queue,omitempty"`
	Health               *health           `json:"health,omitempty"`
	EmailNotifications   *emails           `json:"email_notifications,omitempty"`
	WebhookNotifications *webhooks         `json:"webhook_notifications,omitempty"`
	NotificationSettings *quiet            `json:"notification_settings,omitempty"`
	Schedule             *cron             `json:"schedule,omitempty"`
	Trigger              *trigger          `json:"trigger,omitempty"`
	Format               string            `json:"format,omitempty"` // it says nothing, but old programs send it
}

type (
	runAs struct {
		UserName             string `json:"user_name,omitempty"`
		ServicePrincipalName string `json:"service_principal_name,omitempty"`
	}
	parameter struct {
		Name    string `json:"name"`
		Default string `json:"default"`
	}
	queue struct {
		Enabled bool `json:"enabled"`
	}
	jobCluster struct {
		Key        string         `json:"job_cluster_key"`
		NewCluster map[string]any `json:"new_cluster"`
	}
	emails struct {
		OnStart   []string `json:"on_start,omitempty"`
		OnSuccess []string `json:"on_success,omitempty"`
		OnFailure []string `json:"on_failure,omitempty"`
		OnLate    []string `json:"on_duration_warning_threshold_exceeded,omitempty"`
		NoSkipped bool     `json:"no_alert_for_skipped_runs,omitempty"`
	}
	webhook struct {
		ID string `json:"id"`
	}
	webhooks struct {
		OnStart   []webhook `json:"on_start,omitempty"`
		OnSuccess []webhook `json:"on_success,omitempty"`
		OnFailure []webhook `json:"on_failure,omitempty"`
		OnLate    []webhook `json:"on_duration_warning_threshold_exceeded,omitempty"`
	}
	quiet struct {
		LastOnly   bool `json:"alert_on_last_attempt,omitempty"` // of a task only
		NoCanceled bool `json:"no_alert_for_canceled_runs,omitempty"`
		NoSkipped  bool `json:"no_alert_for_skipped_runs,omitempty"`
	}
	dependency struct {
		Key string `json:"task_key"`
	}
	library struct {
		PyPI *pypi `json:"pypi"`
	}
	pypi struct {
		Package string `json:"package"`
	}
	notebookTask struct {
		Path       string            `json:"notebook_path"`
		Source     string            `json:"source,omitempty"`
		Parameters map[string]string `json:"base_parameters,omitempty"`
	}
	pythonTask struct {
		File       string   `json:"python_file"`
		Source     string   `json:"source,omitempty"`
		Parameters []string `json:"parameters,omitempty"`
	}
	sqlQuery struct {
		ID string `json:"query_id"`
	}
	sqlFile struct {
		Path   string `json:"path"`
		Source string `json:"source,omitempty"`
	}
	sqlTask struct {
		Warehouse  string            `json:"warehouse_id"`
		Query      *sqlQuery         `json:"query,omitempty"`
		File       *sqlFile          `json:"file,omitempty"`
		Parameters map[string]string `json:"parameters,omitempty"`
	}
)

type task struct {
	Key                  string         `json:"task_key"`
	Description          string         `json:"description,omitempty"`
	DependsOn            []dependency   `json:"depends_on,omitempty"`
	RunIf                string         `json:"run_if,omitempty"`
	Notebook             *notebookTask  `json:"notebook_task,omitempty"`
	Python               *pythonTask    `json:"spark_python_task,omitempty"`
	SQL                  *sqlTask       `json:"sql_task,omitempty"`
	ExistingCluster      string         `json:"existing_cluster_id,omitempty"`
	JobCluster           string         `json:"job_cluster_key,omitempty"`
	NewCluster           map[string]any `json:"new_cluster,omitempty"`
	Libraries            []library      `json:"libraries,omitempty"`
	MaxRetries           int            `json:"max_retries,omitempty"`
	RetryWait            int            `json:"min_retry_interval_millis,omitempty"`
	RetryOnTimeout       bool           `json:"retry_on_timeout,omitempty"`
	TimeoutSeconds       int            `json:"timeout_seconds,omitempty"`
	Health               *health        `json:"health,omitempty"`
	EmailNotifications   *emails        `json:"email_notifications,omitempty"`
	WebhookNotifications *webhooks      `json:"webhook_notifications,omitempty"`
	NotificationSettings *quiet         `json:"notification_settings,omitempty"`
}

// strict reads JSON as it is written: fields that value doesn't have are refused, also in
// another case, and so are fields that come twice.
func strict(raw []byte, value any) error {
	err := jsonv2.Unmarshal(raw, value, jsonv2.RejectUnknownMembers(true))
	var wrong *jsonv2.SemanticError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jsontext.ErrDuplicateName):
		return bad("The request has a field twice.")
	case errors.As(err, &wrong) && errors.Is(err, jsonv2.ErrUnknownName):
		return bad("DataWell doesn't support %s in a job.", wrong.JSONPointer.LastToken())
	case errors.As(err, &wrong) && wrong.JSONPointer != "":
		return bad("%s has the wrong type.", strings.ReplaceAll(strings.TrimPrefix(string(wrong.JSONPointer), "/"), "/", "."))
	}
	return bad("The request body is not valid JSON for this operation.")
}

var (
	key      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	variable = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	filledIn = regexp.MustCompile(`\{\{(.*?)\}\}`)
)

var pinned = regexp.MustCompile(`^[^=<>!~]+== *[a-zA-Z0-9][a-zA-Z0-9.!+_-]* *$`)

// orders are the values of run_if. The first is the usual one.
var orders = []string{"ALL_SUCCESS", "ALL_DONE", "NONE_FAILED", "AT_LEAST_ONE_SUCCESS", "ALL_FAILED", "AT_LEAST_ONE_FAILED"}

// check says what is wrong with settings, as far as that doesn't depend on who asks.
func (s *settings) check() error {
	if s.Name = strings.TrimSpace(s.Name); s.Name == "" {
		s.Name = "Untitled"
	}
	if utf8.RuneCountInString(s.Name) > 255 || strings.ContainsAny(s.Name, "\r\n\x00") {
		return bad("name can have 255 characters, on one line.")
	}
	if len(s.Description) > 27700 {
		return bad("description can have 27700 bytes.")
	}
	if len(s.Tags) > 25 {
		return bad("tags can have 25 entries.")
	}
	if s.Format != "" && s.Format != "MULTI_TASK" {
		return bad("DataWell supports only MULTI_TASK as format.")
	}
	if s.MaxConcurrentRuns == nil {
		s.MaxConcurrentRuns = new(1)
	}
	if n := *s.MaxConcurrentRuns; n < 0 || n > mostAtOnce {
		return bad("max_concurrent_runs must be between 0 and %d.", mostAtOnce)
	}
	if s.TimeoutSeconds < 0 || s.TimeoutSeconds > mostSeconds {
		return bad("timeout_seconds must be between 0, for none, and %d.", mostSeconds)
	}
	if s.NotificationSettings != nil && s.NotificationSettings.LastOnly {
		return bad("alert_on_last_attempt belongs in the notification_settings of a task.")
	}
	if len(s.Parameters) > mostParameters {
		return bad("A job can have %d parameters.", mostParameters)
	}
	if err := s.checkTimes(); err != nil {
		return err
	}
	if err := s.Health.check(); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, p := range s.Parameters {
		if !variable.MatchString(p.Name) || names[p.Name] {
			return bad("Each parameter needs a name of its own, with letters, digits, _, - and dots.")
		}
		if filledIn.MatchString(p.Default) || strings.ContainsRune(p.Default, 0) {
			return bad("The default of a parameter is plain text, so DataWell fills in nothing there.")
		}
		names[p.Name] = true
	}
	shared := map[string]string{} // sizes by key
	for _, c := range s.JobClusters {
		if _, twice := shared[c.Key]; twice || !key.MatchString(c.Key) {
			return bad("Each of job_clusters needs a job_cluster_key of its own, with letters, digits, _ and -.")
		}
		size, err := compute.ForRun(c.NewCluster)
		if err != nil {
			return err
		}
		shared[c.Key] = size
	}
	switch {
	case len(s.Tasks) == 0:
		return bad("A job needs at least one task.")
	case len(s.Tasks) > mostTasks:
		return bad("A job can have %d tasks.", mostTasks)
	}
	size := ""
	for i := range s.Tasks {
		own, err := s.Tasks[i].check(shared, names)
		if err != nil {
			return err
		}
		if own != "" && size != "" && own != size {
			return bad("All tasks of a run share one environment in DataWell, so their new clusters must have the same node_type_id.")
		}
		if own != "" {
			size = own
		}
	}
	return inOrder(s.Tasks)
}

func source(field, value string) error {
	if value != "" && value != "WORKSPACE" {
		return bad("DataWell supports only WORKSPACE as source of %s.", field)
	}
	return nil
}

// check returns the size of the environment that the task asks for, if it does.
func (t *task) check(shared map[string]string, parameters map[string]bool) (size string, err error) {
	if !key.MatchString(t.Key) {
		return "", bad("Each task needs a task_key with up to 100 letters, digits, _ and -.")
	}
	wrong := func(format string, a ...any) (string, error) {
		return "", bad("Task %s: %s", t.Key, fmt.Sprintf(format, a...))
	}
	if err := t.Health.check(); err != nil {
		return "", err
	}
	var values []string
	kinds := 0
	if n := t.Notebook; n != nil {
		kinds++
		if err := source("notebook_task", n.Source); err != nil {
			return "", err
		}
		for name, v := range n.Parameters {
			if name == "" {
				return wrong("A parameter has no name.")
			}
			values = append(values, v)
		}
	}
	if p := t.Python; p != nil {
		kinds++
		if err := source("spark_python_task", p.Source); err != nil {
			return "", err
		}
		values = append(values, p.Parameters...)
	}
	if q := t.SQL; q != nil {
		kinds++
		if (q.Query == nil) == (q.File == nil) {
			return wrong("sql_task needs either query or file.")
		}
		if q.Warehouse == "" {
			return wrong("sql_task needs a warehouse_id.")
		}
		if q.File != nil {
			if err := source("sql_task", q.File.Source); err != nil {
				return "", err
			}
		}
		for name, v := range q.Parameters {
			if !variable.MatchString(name) {
				return wrong("The name of a parameter has letters, digits, _, - and dots.")
			}
			values = append(values, v)
		}
		if t.ExistingCluster != "" || t.JobCluster != "" || t.NewCluster != nil || len(t.Libraries) > 0 {
			return wrong("SQL runs in its warehouse, so it has no cluster and no libraries.")
		}
	}
	if kinds != 1 {
		return wrong("It needs one of notebook_task, spark_python_task and sql_task.")
	}
	for _, v := range values {
		if strings.ContainsRune(v, 0) {
			return wrong("A parameter contains a character that can't be stored.")
		}
		if why := unknownIn(v, func(name string) bool { return parameters[name] }); why != "" {
			return wrong("%s", why)
		}
	}

	places := 0
	if t.ExistingCluster != "" {
		places++
	}
	if t.JobCluster != "" {
		places++
		var known bool
		if size, known = shared[t.JobCluster]; !known {
			return wrong("There is no job_cluster_key %s in job_clusters.", t.JobCluster)
		}
	}
	if t.NewCluster != nil {
		places++
		if size, err = compute.ForRun(t.NewCluster); err != nil {
			return "", err
		}
	}
	if places > 1 {
		return wrong("Use only one of existing_cluster_id, job_cluster_key and new_cluster.")
	}
	if err := t.checkPackages(); err != nil {
		return wrong("%s", err)
	}
	if t.RunIf != "" && !slices.Contains(orders, t.RunIf) {
		return wrong("There is no run_if %s.", t.RunIf)
	}
	switch {
	case t.MaxRetries < 0 || t.MaxRetries > mostRetries:
		return wrong("max_retries must be between 0 and %d.", mostRetries)
	case t.RetryWait < 0 || t.RetryWait > mostMillis:
		return wrong("min_retry_interval_millis must be between 0 and %d.", mostMillis)
	case t.TimeoutSeconds < 0 || t.TimeoutSeconds > mostSeconds:
		return wrong("timeout_seconds must be between 0, for none, and %d.", mostSeconds)
	}
	return size, nil
}

// inOrder refuses tasks that wait for each other, or for one that isn't there.
func inOrder(tasks []task) error {
	waits := map[string][]string{}
	for _, t := range tasks {
		if _, twice := waits[t.Key]; twice {
			return bad("There are two tasks with the task_key %s.", t.Key)
		}
		waits[t.Key] = []string{}
		for _, d := range t.DependsOn {
			if slices.Contains(waits[t.Key], d.Key) {
				return bad("Task %s names %s twice in depends_on.", t.Key, d.Key)
			}
			waits[t.Key] = append(waits[t.Key], d.Key)
		}
	}
	for _, t := range tasks {
		for _, before := range waits[t.Key] {
			if _, known := waits[before]; !known {
				return bad("Task %s waits for %s, which isn't a task of this job.", t.Key, before)
			}
		}
	}
	done := map[string]bool{}
	for len(done) < len(tasks) {
		some := false
		for _, t := range tasks {
			if !done[t.Key] && !slices.ContainsFunc(waits[t.Key], func(k string) bool { return !done[k] }) {
				done[t.Key], some = true, true
			}
		}
		if !some {
			return bad("Some tasks wait for each other in a circle, so none of them could begin.")
		}
	}
	return nil
}

// told lists who hears of what, for the job and each of its tasks.
func (s *settings) told() (all []notifications.To) {
	add := func(e *emails, w *webhooks) {
		if e == nil {
			e = &emails{}
		}
		if w == nil {
			w = &webhooks{}
		}
		for _, one := range []struct {
			emails []string
			hooks  []webhook
		}{{e.OnStart, w.OnStart}, {e.OnSuccess, w.OnSuccess}, {e.OnFailure, w.OnFailure}, {e.OnLate, w.OnLate}} {
			to := recipients(one.emails, one.hooks)
			if len(to.Emails)+len(to.Destinations) > 0 {
				all = append(all, to)
			}
		}
	}
	add(s.EmailNotifications, s.WebhookNotifications)
	for _, t := range s.Tasks {
		add(t.EmailNotifications, t.WebhookNotifications)
	}
	return all
}

func text(v any) string {
	out, _ := json.Marshal(v) // only strings, numbers, lists and maps
	return string(out)
}

// work is what the job does, as text to compare: everything but its name, description,
// tags, messages and account. Who changes this changes what runs with the account's rights.
func (s settings) work() string {
	s.Name, s.Description, s.Tags, s.Format, s.RunAs = "", "", nil, "", nil
	s.EmailNotifications, s.WebhookNotifications, s.NotificationSettings = nil, nil, nil
	s.Health = nil
	s.Schedule, s.Trigger = nil, nil // Whoever manages the job can start it at any time anyway.
	s.Tasks = slices.Clone(s.Tasks)
	for i := range s.Tasks {
		t := &s.Tasks[i]
		t.Health = nil
		t.Description, t.EmailNotifications, t.WebhookNotifications, t.NotificationSettings = "", nil, nil, nil
	}
	return text(s)
}

// unknownIn says which {{...}} in a parameter can't be filled in.
func unknownIn(v string, parameter func(name string) bool) string {
	for _, m := range filledIn.FindAllStringSubmatch(v, -1) {
		name, ofJob := strings.CutPrefix(m[1], "job.parameters.")
		switch {
		case ofJob && !parameter(name):
			return fmt.Sprintf("The job has no parameter %s.", name)
		case !ofJob && !slices.Contains([]string{"job.id", "job.run_id", "task.name"}, m[1]):
			return fmt.Sprintf("DataWell doesn't fill in %s. It knows job.id, job.run_id, job.parameters.NAME and task.name.", m[0])
		}
	}
	return ""
}

// fields are the names of all settings.
var fields = func() (names []string) {
	for f := range reflect.TypeFor[settings]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		names = append(names, name)
	}
	return names
}()

// merge changes settings as the operation "update" does: what it names is replaced, except
// that tasks and job clusters are replaced or added one by one.
func merge(now settings, changes map[string]json.RawMessage, remove []string) (out settings, err error) {
	all := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(text(now)), &all); err != nil {
		return out, err
	}
	keys := map[string]string{"tasks": "task_key", "job_clusters": "job_cluster_key"}
	for _, name := range remove {
		list, one, inside := strings.Cut(name, "/")
		if !inside {
			if !slices.Contains(fields, name) {
				return out, bad("DataWell doesn't support %s in a job.", name)
			}
			delete(all, name)
			continue
		}
		if keys[list] == "" || !key.MatchString(one) {
			return out, bad("fields_to_remove can name a field, or one of tasks and job_clusters, as in tasks/first.")
		}
		old, err := entries(all[list], list, keys[list])
		if err != nil {
			return out, err
		}
		all[list] = json.RawMessage(text(slices.DeleteFunc(old, func(e entry) bool { return e.key == one })))
	}
	for name, value := range changes {
		if keys[name] == "" {
			all[name] = value
			continue
		}
		old, err := entries(all[name], name, keys[name])
		if err != nil {
			return out, err
		}
		more, err := entries(value, name, keys[name])
		if err != nil {
			return out, err
		}
		for _, e := range more {
			if i := slices.IndexFunc(old, func(o entry) bool { return o.key == e.key }); i >= 0 {
				old[i] = e
			} else {
				old = append(old, e)
			}
		}
		all[name] = json.RawMessage(text(old))
	}
	return out, strict([]byte(text(all)), &out)
}

// entry is one of a list of tasks or job clusters.
type entry struct {
	key string
	raw json.RawMessage
}

func (e entry) MarshalJSON() ([]byte, error) { return e.raw, nil }

func entries(raw json.RawMessage, list, by string) (out []entry, err error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return nil, bad("%s has the wrong type.", list)
	}
	for _, p := range parts {
		var fields map[string]any
		if json.Unmarshal(p, &fields) != nil {
			return nil, bad("%s has the wrong type.", list)
		}
		name, _ := fields[by].(string)
		if name == "" || slices.ContainsFunc(out, func(e entry) bool { return e.key == name }) {
			return nil, bad("Each of %s needs a %s of its own.", list, by)
		}
		out = append(out, entry{name, p})
	}
	return out, nil
}

func (t task) checkPackages() error {
	for _, l := range t.Libraries {
		if l.PyPI == nil || !pinned.MatchString(l.PyPI.Package) {
			return errors.New("Use pypi.package with an exact version, such as lamp==1.2.")
		}
	}
	return nil
}
