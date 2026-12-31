package packages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	callTime    = 10 * time.Minute // for one request, with its downloads
	longestCall = 4 << 20
)

// Call is what the server asks for. Each operation uses some of it.
type Call struct {
	Source      Source    `json:"source"`
	Asked       []string  `json:"asked,omitempty"`
	Packages    []Package `json:"packages,omitempty"` // for resolve, the versions to keep
	Environment string    `json:"environment,omitempty"`
}

type answer struct {
	Packages []Package `json:"packages,omitempty"`
	Licences []Licence `json:"licences,omitempty"`
	Folder   string    `json:"folder,omitempty"`
	Target   string    `json:"target,omitempty"`
	Message  string    `json:"message,omitempty"`
}

// Handler answers the server, over a socket file that only the two share.
func (s *Store) Handler() http.Handler {
	mux := http.NewServeMux()
	on := func(path string, do func(ctx context.Context, c Call) (answer, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			var c Call
			read := json.NewDecoder(http.MaxBytesReader(w, r.Body, longestCall))
			read.DisallowUnknownFields()
			var a answer
			err := read.Decode(&c)
			if err != nil {
				err = invalid("the request isn't valid")
			} else {
				ctx, done := context.WithTimeout(r.Context(), callTime)
				defer done()
				a, err = do(ctx, c)
			}
			status := http.StatusOK
			switch {
			case err == nil:
			case errors.Is(err, ErrInvalid):
				status, a = http.StatusUnprocessableEntity, answer{Message: err.Error()}
			case errors.Is(err, ErrFull):
				status, a = http.StatusConflict, answer{Message: err.Error()}
			case errors.Is(err, context.DeadlineExceeded):
				status, a = http.StatusGatewayTimeout, answer{Message: "fetching the packages took too long"}
			default:
				slog.Error("fetching packages failed", "operation", path, "error", err)
				status, a = http.StatusBadGateway, answer{Message: "fetching packages failed; its log says why"}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(a)
		})
	}
	on("/resolve", func(ctx context.Context, c Call) (a answer, err error) {
		wants, err := Read(c.Asked)
		if err != nil {
			return a, invalid(err.Error())
		}
		a.Packages, err = s.Resolve(ctx, c.Source, wants, c.Packages)
		return a, err
	})
	on("/fetch", func(ctx context.Context, c Call) (a answer, err error) {
		a.Licences, err = s.Fetch(ctx, c.Source, c.Packages)
		return a, err
	})
	on("/give", func(ctx context.Context, c Call) (a answer, err error) {
		a.Folder, err = s.Give(ctx, c.Source, c.Packages, c.Environment)
		return a, err
	})
	on("/target", func(context.Context, Call) (answer, error) { return answer{Target: s.Target}, nil })
	return mux
}

// Client is the server's side.
type Client struct {
	Socket string
}

func (c Client) call(ctx context.Context, path string, body Call) (a answer, err error) {
	text, err := json.Marshal(body)
	if err != nil {
		return a, err
	}
	conn := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket)
		},
	}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://packages"+path, bytes.NewReader(text))
	if err != nil {
		return a, err
	}
	reply, err := conn.Do(r)
	if err != nil {
		return a, err
	}
	defer reply.Body.Close()
	if err := json.NewDecoder(io.LimitReader(reply.Body, longestCall)).Decode(&a); err != nil {
		return a, err
	}
	switch reply.StatusCode {
	case http.StatusOK:
		return a, nil
	case http.StatusUnprocessableEntity:
		return a, invalid(a.Message)
	case http.StatusConflict:
		return a, ErrFull
	}
	return a, fmt.Errorf("the package service answered %d: %s", reply.StatusCode, a.Message)
}

// Target names the Python and the system that packages are fetched for. A list for
// another one has to be made again.
func (c Client) Target(ctx context.Context) (string, error) {
	a, err := c.call(ctx, "/target", Call{})
	if err == nil && a.Target == "" {
		err = errors.New("the package service doesn't say what it fetches packages for")
	}
	return a.Target, err
}

// Resolve finds the exact versions. Those in before stay if they can.
func (c Client) Resolve(ctx context.Context, from Source, asked []string, before []Package) ([]Package, error) {
	a, err := c.call(ctx, "/resolve", Call{Source: from, Asked: asked, Packages: before})
	return a.Packages, err
}

// Fetch gets the packages and says which licences they state.
func (c Client) Fetch(ctx context.Context, from Source, all []Package) ([]Licence, error) {
	a, err := c.call(ctx, "/fetch", Call{Source: from, Packages: all})
	return a.Licences, err
}

// Give puts them into an environment, and returns the name of their folder there.
func (c Client) Give(ctx context.Context, from Source, all []Package, environment string) (string, error) {
	a, err := c.call(ctx, "/give", Call{Source: from, Packages: all, Environment: environment})
	return a.Folder, err
}
