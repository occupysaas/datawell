package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// apiVersion came with Docker 28, the first with isolated networks.
const apiVersion = "/v1.48"

// callTime is how long Docker may take for one answer. Without it, one that never
// comes would stop everything.
const callTime = 20 * time.Second

// docker speaks to Docker's documented Engine API, and knows only the few calls
// that the runner needs.
type docker struct {
	socket string
	http   *http.Client
	limit  time.Duration
}

func newDocker(socket string) *docker {
	d := &docker{socket: socket, limit: callTime}
	d.http = &http.Client{Transport: &http.Transport{DialContext: d.dial}}
	return d
}

func (d *docker) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", d.socket)
}

type dockerError struct {
	status  int
	message string
}

func (e *dockerError) Error() string {
	return fmt.Sprintf("Docker answered %d: %s", e.status, e.message)
}

func missing(err error) bool {
	var e *dockerError
	return errors.As(err, &e) && e.status == http.StatusNotFound
}

func (d *docker) call(ctx context.Context, method, path string, query url.Values, body, into any) error {
	ctx, done := context.WithTimeout(ctx, d.limit)
	defer done()
	var send io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		send = bytes.NewReader(text)
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://docker"+apiVersion+path+"?"+query.Encode(), send)
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	reply, err := d.http.Do(r)
	if err != nil {
		return err
	}
	defer reply.Body.Close()
	if reply.StatusCode >= 400 {
		return failure(reply)
	}
	if into == nil {
		_, err = io.Copy(io.Discard, reply.Body)
		return err
	}
	return json.NewDecoder(reply.Body).Decode(into)
}

func failure(reply *http.Response) error {
	var said struct{ Message string }
	_ = json.NewDecoder(io.LimitReader(reply.Body, 1<<16)).Decode(&said)
	return &dockerError{reply.StatusCode, said.Message}
}

// labelled is the query for things with a label.
func labelled(labels ...string) url.Values {
	text, _ := json.Marshal(map[string][]string{"label": labels})
	return url.Values{"filters": {string(text)}}
}

type container struct {
	ID              string `json:"Id"`
	State           string
	Status          string
	Labels          map[string]string
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID string }
	}
}

func (c container) joined(network string) bool {
	for _, n := range c.NetworkSettings.Networks {
		if n.NetworkID == network {
			return true
		}
	}
	return false
}

type network struct {
	ID     string `json:"Id"`
	Name   string
	Labels map[string]string
	IPAM   struct {
		Config []struct{ Subnet string }
	}
}

func (d *docker) containers(ctx context.Context, all bool, labels ...string) ([]container, error) {
	query := labelled(labels...)
	if all {
		query.Set("all", "true")
	}
	var found []container
	return found, d.call(ctx, http.MethodGet, "/containers/json", query, nil, &found)
}

func (d *docker) networks(ctx context.Context) ([]network, error) {
	var found []network
	return found, d.call(ctx, http.MethodGet, "/networks", nil, nil, &found)
}

// exec runs a command in a container, and joins its input and output.
func (d *docker) exec(ctx context.Context, id string, command []string) (net.Conn, error) {
	ctx, done := context.WithTimeout(ctx, d.limit) // to open it, not for how long it lasts
	defer done()
	var made struct {
		ID string `json:"Id"`
	}
	if err := d.call(ctx, http.MethodPost, "/containers/"+id+"/exec", nil, map[string]any{
		"AttachStdin": true, "AttachStdout": true, "Cmd": command,
	}, &made); err != nil {
		return nil, err
	}
	conn, err := d.dial(ctx, "", "")
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	r, _ := http.NewRequest(http.MethodPost, "http://docker"+apiVersion+"/exec/"+made.ID+"/start", bytes.NewReader([]byte(`{"Detach":false,"Tty":false}`)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "tcp")
	if err := r.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	reply, err := http.ReadResponse(reader, r)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if reply.StatusCode != http.StatusSwitchingProtocols && reply.StatusCode != http.StatusOK {
		defer conn.Close()
		return nil, failure(reply)
	}
	if !stop() {
		return nil, ctx.Err()
	}
	return &execConn{Conn: conn, from: reader}, nil
}

// execConn takes the output out of Docker's frames: one byte that names the
// stream, three empty ones, and four with the length.
type execConn struct {
	net.Conn
	from *bufio.Reader
	left uint32
	out  bool
}

func (c *execConn) Read(p []byte) (int, error) {
	for {
		if c.left == 0 {
			var head [8]byte
			if _, err := io.ReadFull(c.from, head[:]); err != nil {
				return 0, err // io.EOF only between two frames
			}
			c.left, c.out = binary.BigEndian.Uint32(head[4:]), head[0] == 1
			continue
		}
		if !c.out { // errors of the command, which nobody reads
			n, err := io.CopyN(io.Discard, c.from, int64(c.left))
			c.left -= uint32(n)
			if err != nil {
				return 0, cut(err)
			}
			continue
		}
		if uint32(len(p)) > c.left {
			p = p[:c.left]
		}
		n, err := c.from.Read(p)
		c.left -= uint32(n)
		return n, cut(err)
	}
}

// cut is for an end inside a frame, which isn't a clean one.
func cut(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (c *execConn) CloseWrite() error { return c.Conn.(*net.UnixConn).CloseWrite() }
