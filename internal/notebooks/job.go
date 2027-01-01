package notebooks

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Patience is how long a holder can go without its database.
const Patience = 45 * time.Second

// RunNotebook gives a step its own Python. Store a cell before starting the next.
func (s *Service) RunNotebook(ctx context.Context, person int64, cluster, language string, content []byte, parameters map[string]string, save func(int, []Output) error) error {
	var doc struct {
		Cells []struct {
			Kind   string `json:"cell_type"`
			Source []string
		}
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return problem("The notebook could not be read.")
	}
	quick := usual
	quick.grace = 3 * time.Second // a job that is cancelled ends within about 10 seconds
	h := &held{Service: s, pace: quick, person: person, cluster: cluster, job: true, parameters: parameters}
	defer func() {
		if h.python != nil {
			h.python.Close()
		}
	}()
	for i, c := range doc.Cells {
		if c.Kind != "code" {
			continue
		}
		t := task{id: int64(i + 1), number: i + 1, language: language, source: strings.Join(c.Source, "")}
		w, err := read(language, t.source)
		if err != nil {
			return err
		}
		if w.install != nil {
			if h.python != nil {
				return problem("%pip must come before code in a job.")
			}
			h.own, err = merge(h.own, w.install)
			if err != nil {
				return err
			}
			continue
		}
		if strings.TrimSpace(w.text) == "" {
			continue
		}
		if h.environment == "" {
			if err = s.DB.QueryRow(ctx, "SELECT cluster_id||'-'||run FROM clusters WHERE cluster_id=$1", cluster).Scan(&h.environment); err != nil {
				return err
			}
		}
		out := &show{}
		state, err := h.do(ctx, t, out)
		// What a cell showed before it was stopped, or broke Python, helps to find out why.
		if unsaved := save(i, out.wait); unsaved != nil && err == nil {
			return unsaved
		}
		if err != nil {
			return problem(explain(err))
		}
		if state != "SUCCEEDED" {
			return problem("A notebook cell failed.")
		}
		for _, o := range out.wait {
			if o.Kind == "exit" {
				return nil
			}
		}
	}
	return nil
}

// JobError returns only errors intended for the person who ran a notebook.
func JobError(err error) string {
	if e, ok := err.(problem); ok {
		return string(e)
	}
	return ""
}
