package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"
)

const (
	upgrade         = "datawell-spark"
	upgradeNotebook = "datawell-notebook"
)

// Handler answers the server, over a socket file that only the two share.
func (r *Runner) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /sizes", func(w http.ResponseWriter, _ *http.Request) { answer(w, r.Sizes(), nil) })
	mux.HandleFunc("GET /environments", func(w http.ResponseWriter, q *http.Request) {
		all, err := r.List(q.Context())
		answer(w, all, err)
	})
	mux.HandleFunc("GET /environments/{id}", func(w http.ResponseWriter, q *http.Request) {
		e, err := r.Get(q.Context(), q.PathValue("id"))
		answer(w, e, err)
	})
	mux.HandleFunc("PUT /environments/{id}", func(w http.ResponseWriter, q *http.Request) {
		var body struct{ Size string }
		read := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<10))
		read.DisallowUnknownFields()
		if err := read.Decode(&body); err != nil {
			answer(w, nil, errInvalid)
			return
		}
		e, err := r.Start(q.Context(), q.PathValue("id"), body.Size)
		answer(w, e, err)
	})
	mux.HandleFunc("DELETE /environments/{id}", func(w http.ResponseWriter, q *http.Request) {
		answer(w, struct{}{}, r.Stop(q.Context(), q.PathValue("id")))
	})
	mux.HandleFunc("POST /environments/{id}/connection", func(w http.ResponseWriter, q *http.Request) {
		id := q.PathValue("id")
		r.connect(w, q, upgrade, id, perEnv, func() (net.Conn, error) { return r.Dial(q.Context(), id) })
	})
	mux.HandleFunc("POST /environments/{id}/notebook", func(w http.ResponseWriter, q *http.Request) {
		id := q.PathValue("id")
		// What can't be read must not count as "no packages".
		asked, err := url.ParseQuery(q.URL.RawQuery)
		if packages := asked["packages"]; err != nil || len(asked) != 1 || len(packages) != 1 {
			answer(w, nil, errInvalid)
			return
		}
		// Counted apart, so that notebooks don't take the places of queries.
		r.connect(w, q, upgradeNotebook, id+"/notebook", notebooks, func() (net.Conn, error) {
			return r.Notebook(q.Context(), id, asked.Get("packages"))
		})
	})
	return mux
}

func answer(w http.ResponseWriter, body any, err error) {
	status, message := http.StatusOK, ""
	switch {
	case err == nil:
	case errors.Is(err, errMissing):
		status, message = http.StatusNotFound, err.Error()
	case errors.Is(err, errInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, errBusy):
		status, message = http.StatusTooManyRequests, err.Error()
	case errors.Is(err, errLarge):
		status, message = http.StatusUnprocessableEntity, err.Error()
	case errors.Is(err, errFull):
		status, message = http.StatusConflict, err.Error()
	default:
		slog.Error("the runner failed", "error", err)
		status, message = http.StatusBadGateway, "the runner failed; its log says why"
	}
	if err != nil {
		body = map[string]string{"message": message}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// connect turns a request into a connection with what open starts. At most most of them
// with the same key are open at once.
func (r *Runner) connect(w http.ResponseWriter, q *http.Request, kind, key string, most int, open func() (net.Conn, error)) {
	if !r.enter(key, most) {
		answer(w, nil, errBusy)
		return
	}
	defer r.leave(key)
	inside, err := open()
	if err != nil {
		answer(w, nil, err)
		return
	}
	defer inside.Close()
	outside, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		answer(w, nil, err)
		return
	}
	defer outside.Close()
	if _, err := io.WriteString(outside, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+kind+"\r\n\r\n"); err != nil {
		return
	}
	r.carry(outside, buffered, inside)
}

func (r *Runner) enter(key string, most int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open[key] >= most {
		return false
	}
	r.open[key]++
	return true
}

func (r *Runner) leave(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open[key]--; r.open[key] == 0 {
		delete(r.open, key)
	}
}

// carry copies both ways until the environment's side ends, nothing has moved for too
// long, or the server's side ended a while ago. The environment can't be trusted to
// end a connection.
func (r *Runner) carry(outside net.Conn, from io.Reader, inside net.Conn) {
	end := func() { outside.Close(); inside.Close() }
	watch := time.AfterFunc(r.idle, end)
	defer watch.Stop()
	moved := func() { watch.Reset(r.idle) }
	go func() {
		_, _ = io.Copy(noting{inside, moved}, from)
		time.AfterFunc(r.rest, end) // whatever still moves
		_ = inside.(interface{ CloseWrite() error }).CloseWrite()
	}()
	_, _ = io.Copy(noting{outside, moved}, inside)
}

// noting calls moved for everything that is written.
type noting struct {
	to    io.Writer
	moved func()
}

func (n noting) Write(p []byte) (int, error) {
	done, err := n.to.Write(p)
	n.moved()
	return done, err
}

// Client is the server's side.
type Client struct {
	Socket string
}

func (c Client) dial(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket)
}

// ErrMissing says that there is no such environment, ErrFull that no more fit now, and
// ErrLarge that one of this size never will.
var (
	ErrMissing = errMissing
	ErrFull    = errFull
	ErrLarge   = errLarge
)

func (c Client) call(ctx context.Context, method, path string, body, into any) error {
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	conn := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx) },
	}}
	r, err := http.NewRequestWithContext(ctx, method, "http://runner"+path, bytes.NewReader(text))
	if err != nil {
		return err
	}
	reply, err := conn.Do(r)
	if err != nil {
		return err
	}
	defer reply.Body.Close()
	if err := refusal(reply); err != nil {
		return err
	}
	return json.NewDecoder(reply.Body).Decode(into)
}

func refusal(reply *http.Response) error {
	switch reply.StatusCode {
	case http.StatusOK, http.StatusSwitchingProtocols:
		return nil
	case http.StatusNotFound:
		return ErrMissing
	case http.StatusConflict:
		return ErrFull
	case http.StatusUnprocessableEntity:
		return ErrLarge
	}
	return fmt.Errorf("the runner answered %d", reply.StatusCode)
}

// Sizes names those that fit when nothing else runs.
func (c Client) Sizes(ctx context.Context) (all []string, err error) {
	return all, c.call(ctx, http.MethodGet, "/sizes", nil, &all)
}

// List returns every environment.
func (c Client) List(ctx context.Context) (all []Environment, err error) {
	return all, c.call(ctx, http.MethodGet, "/environments", nil, &all)
}

// Get returns one environment.
func (c Client) Get(ctx context.Context, id string) (e Environment, err error) {
	return e, c.call(ctx, http.MethodGet, "/environments/"+id, nil, &e)
}

// Start starts an environment, unless it already runs.
func (c Client) Start(ctx context.Context, id, size string) (e Environment, err error) {
	return e, c.call(ctx, http.MethodPut, "/environments/"+id, map[string]string{"size": size}, &e)
}

// Stop removes an environment.
func (c Client) Stop(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "/environments/"+id, nil, &struct{}{})
}

// Dial opens a connection to Spark in an environment. Trust nothing that it sends.
func (c Client) Dial(ctx context.Context, id string) (net.Conn, error) {
	return c.join(ctx, id, "connection", upgrade)
}

// Notebook starts a Python for one notebook, which ends with the connection. packages
// is the folder that libraries.Give returned, or empty. Trust nothing that it sends.
func (c Client) Notebook(ctx context.Context, id, packages string) (net.Conn, error) {
	return c.join(ctx, id, "notebook?packages="+url.QueryEscape(packages), upgradeNotebook)
}

func (c Client) join(ctx context.Context, id, operation, kind string) (net.Conn, error) {
	if !validID.MatchString(id) { // or it could name another operation
		return nil, errInvalid
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	r, err := http.NewRequest(http.MethodPost, "http://runner/environments/"+id+"/"+operation, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", kind)
	reader := bufio.NewReader(conn)
	err = r.Write(conn)
	var reply *http.Response
	if err == nil {
		reply, err = http.ReadResponse(reader, r)
	}
	if err == nil && reply.StatusCode != http.StatusSwitchingProtocols {
		err = errors.Join(refusal(reply), errors.New("no connection to the environment"))
	}
	if err == nil && !stop() {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &buffered{conn, reader}, nil
}

type buffered struct {
	net.Conn
	from *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.from.Read(p) }

func (b *buffered) CloseWrite() error { return b.Conn.(*net.UnixConn).CloseWrite() }
