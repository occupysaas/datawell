package notebooks

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Patience is how long a holder can go without its database.
const Patience = 45 * time.Second

// RunStep gives a step its own Python and runs a notebook in it or, when argv is set, one
// Python file. A cell's results are saved before the next one starts.
func (s *Service) RunStep(ctx context.Context, person int64, cluster, language string, content []byte, parameters map[string]string, argv, packages []string, save func(int, []Output) error) error {
	type cell struct {
		Kind   string `json:"cell_type"`
		Source []string
	}
	var doc struct{ Cells []cell }
	if len(argv) > 0 {
		language = "FILE"
		doc.Cells = []cell{{Kind: "code", Source: []string{string(content)}}}
	} else if err := json.Unmarshal(content, &doc); err != nil {
		return problem("The notebook could not be read.")
	}
	quick := usual
	quick.grace = 3 * time.Second      // a job that is cancelled ends within about 10 seconds
	fixed, err := merge(nil, packages) // as merge writes them
	if err != nil {
		return err
	}
	packages = fixed
	h := &held{Service: s, pace: quick, person: person, cluster: cluster, job: true, argv: argv, own: packages, parameters: parameters}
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
			if h.own, err = merge(h.own, w.install); err != nil {
				return err
			}
			for _, pinned := range packages {
				if !slices.Contains(h.own, pinned) {
					return problem("%pip can't replace " + pinned + ", which the job names for this step.")
				}
			}
			continue
		}
		if len(argv) == 0 && strings.TrimSpace(w.text) == "" {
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
			if h.unconfirmed {
				return unconfirmed{problem(explain(err))}
			}
			return problem(explain(err))
		}
		if state != "SUCCEEDED" {
			if len(argv) > 0 {
				for _, o := range out.wait {
					if o.Kind == "error" {
						return problem(o.Name + ": " + o.Message)
					}
				}
				return problem("The Python file failed.")
			}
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
	if u, ok := err.(unconfirmed); ok {
		err = u.error
	}
	if e, ok := err.(problem); ok {
		return string(e)
	}
	return ""
}

// JobTable applies the same limits and hides the same keys as a notebook cell.
func JobTable(table Output, settings map[string]string) ([]Output, error) {
	p := &Python{hidden: map[string]time.Time{}}
	p.hide(settings)
	var out []Output
	filter := sieve{p: p, each: func(o Output) error { out = append(out, o); return nil }}
	err := filter.take(message{Output: table})
	return out, err
}

type unconfirmed struct{ error }

// Unconfirmed means Python may still be executing the cell.
func Unconfirmed(err error) bool { _, ok := err.(unconfirmed); return ok }
