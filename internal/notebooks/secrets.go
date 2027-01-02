package notebooks

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/occupysaas/datawell/internal/httpapi"
)

const (
	mostAsked = 1000 // times that one cell asks for secrets
	mostName  = 256  // bytes in the name of a scope or key
	answering = 10 * time.Second
)

// Asked is what a cell wants to know about secrets. It comes from people's code, so it
// doesn't say who asks.
type Asked struct {
	What  string `json:"what"` // get, list or scopes
	Scope string `json:"scope"`
	Key   string `json:"key"`
}

// Answer goes back to Python. Why is set if there is a problem: missing, refused or failed.
type Answer struct {
	Value   []byte   `json:"value,omitempty"`
	Names   []string `json:"names,omitempty"`
	Why     string   `json:"why,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

// question is what waits for an answer. It has only what that needs, because a made-up
// message can be large.
type question struct {
	number int64
	asked  Asked
	ask    func(context.Context, Asked) Answer
	no     string // why there is no answer
	why    string
}

func newQuestion(m message, ask func(context.Context, Asked) Answer, late bool) question {
	q := question{number: m.Ask, why: "failed"}
	switch {
	case late:
		q.no = "One cell can ask for secrets 1,000 times. Keep them in a variable."
	case ask == nil:
		q.no = "Secrets can't be used here."
	case len(m.Scope) > mostName || len(m.Key) > mostName:
		q.no, q.why = "There is no secret with such a long name.", "missing"
	case m.What != "get" && m.What != "list" && m.What != "scopes":
		q.no = "DataWell doesn't know this request."
	default:
		q.asked, q.ask = m.Asked, ask
	}
	return q
}

// answer asks for what a cell wants to know, and hides the value before Python has it.
func (p *Python) answer(ctx context.Context, q question) {
	if ctx.Err() != nil { // the cell has ended
		return
	}
	ctx, cancel := context.WithTimeout(ctx, answering)
	defer cancel()
	out := Answer{Why: q.why, Problem: q.no}
	if q.ask != nil {
		out = q.ask(ctx, q.asked)
	}
	if out.Why == "" && len(out.Value) > 0 && !p.conceal(out.Value) {
		out = Answer{Why: "failed", Problem: "This Python already has as many secrets as it can hide in its results. Restart it to use others."}
	}
	_ = p.send(struct { // if it fails, Python is gone
		Do  string `json:"do"`
		Ask int64  `json:"ask"`
		Answer
	}{"secret", q.number, out})
}

// conceal keeps a secret out of results until Python ends. It says no if there is no room.
// The first one always has room, whatever is in it.
func (p *Python) conceal(value []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	size, fresh := p.size, []string{}
	for _, word := range disguises(value) {
		if !p.secrets[word] {
			fresh = append(fresh, strings.Clone(word)) // it is a piece of a text that can be much longer
			size += len(word)
		}
	}
	if size > mostHidden && p.size > 0 && len(fresh) > 0 {
		return false
	}
	if len(fresh) > 0 {
		if p.secrets == nil {
			p.secrets = map[string]bool{}
		}
		for _, word := range fresh {
			p.secrets[word] = true
		}
		p.size, p.words = size, grow(p.words, fresh)
	}
	return true
}

// secret answers for the account that the session runs as, with the rights that it has now.
func (h *held) secret(ctx context.Context, in Asked) (out Answer) {
	if h.Secrets == nil {
		return Answer{Why: "failed", Problem: "Secrets aren't set up on this server."}
	}
	var err error
	switch in.What {
	case "get":
		found, failed := h.Secrets.Read(ctx, h.person, in.Scope, in.Key, func(place string) bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.noted[place]
		})
		if err = failed; err == nil {
			h.mu.Lock()
			if h.noted == nil {
				h.noted = map[string]bool{}
			}
			h.noted[found.Place] = true
			h.mu.Unlock()
			out.Value = found.Value
		}
	case "list":
		list, failed := h.Secrets.List(ctx, h.person, in.Scope)
		err = failed
		for _, one := range list {
			out.Names = append(out.Names, one.Name)
		}
	case "scopes":
		out.Names, err = h.Secrets.Scopes(ctx, h.person)
	}
	var known *httpapi.Error
	switch {
	case err == nil:
		return out
	case errors.As(err, &known):
		why := map[int]string{http.StatusNotFound: "missing", http.StatusForbidden: "refused"}[known.Status]
		if why == "" {
			why = "failed"
		}
		return Answer{Why: why, Problem: known.Message}
	case ctx.Err() == nil:
		slog.Error("could not read a secret for a notebook", "error", err)
	}
	return Answer{Why: "failed", Problem: "The secret could not be read. Try again."}
}
