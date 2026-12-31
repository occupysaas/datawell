package packages

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/occupysaas/datawell/internal/outbound"
)

// Gateway is the only way from uv to the internet: a proxy for encrypted connections
// to a few hosts. uv's container has no other network, so a package source can't lead
// it anywhere else, whatever it answers.
//
// Hosts are all that it ever connects to, whatever uv's container asks for. Each
// request names those of its own source, which can only be fewer.
type Gateway struct {
	Hosts    []string
	Networks outbound.Networks // local ones that whoever runs the server opened, for a mirror
	Resolver *net.Resolver     // the usual one if nil

	slots chan struct{}
	quiet time.Duration
}

const (
	gatewayConnections = 200
	gatewayQuiet       = 2 * time.Minute
)

// NewGateway returns one for these hosts, such as pypi.org:443. They may also be in
// the given local networks.
func NewGateway(hosts []string, networks outbound.Networks) (*Gateway, error) {
	for _, h := range hosts {
		if !hostPort.MatchString(h) {
			return nil, fmt.Errorf("%q isn't a host with a port, such as pypi.org:443", h)
		}
	}
	return &Gateway{Hosts: hosts, Networks: networks, slots: make(chan struct{}, gatewayConnections), quiet: gatewayQuiet}, nil
}

var hostPort = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?:[0-9]{1,5}$`)

// Proxy is the address of the gateway for uv. It says which hosts, such as
// pypi.org:443, this one request may reach.
func Proxy(gateway string, hosts []string) (string, error) {
	for _, h := range hosts {
		if !hostPort.MatchString(h) {
			return "", fmt.Errorf("%q isn't a host with a port", h)
		}
	}
	list := base64.RawURLEncoding.EncodeToString([]byte(strings.Join(hosts, ",")))
	return (&url.URL{Scheme: "http", User: url.UserPassword("hosts", list), Host: gateway}).String(), nil
}

func allowed(r *http.Request) []string {
	in := &http.Request{Header: http.Header{"Authorization": r.Header["Proxy-Authorization"]}}
	_, list, _ := in.BasicAuth()
	text, err := base64.RawURLEncoding.DecodeString(list)
	if err != nil {
		return nil
	}
	return strings.Split(string(text), ",")
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	if r.Method != http.MethodConnect || !slices.Contains(g.Hosts, host) || !slices.Contains(allowed(r), host) {
		slog.Warn("the gateway refused a connection", "method", r.Method, "host", host)
		http.Error(w, "this host isn't part of the package source", http.StatusForbidden)
		return
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		http.Error(w, "too many connections", http.StatusServiceUnavailable)
		return
	}
	there, err := g.dial(r.Context(), host)
	if err != nil {
		slog.Warn("the gateway couldn't connect", "host", host, "error", err)
		status := http.StatusBadGateway
		if errors.Is(err, errLocal) {
			status = http.StatusForbidden
		}
		http.Error(w, "couldn't connect", status)
		return
	}
	defer there.Close()
	here, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer here.Close()
	_ = here.SetDeadline(time.Time{})
	if _, err := io.WriteString(here, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	g.join(here, buffered.Reader, there)
}

var errLocal = errors.New("the address isn't on the internet")

// dial asks about the address that it is about to connect to, because a name can
// lead anywhere, and somewhere else a moment later.
func (g *Gateway) dial(ctx context.Context, host string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second, Resolver: g.Resolver, Control: func(_, address string, _ syscall.RawConn) error {
		to, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !g.Networks.Allows(to.Addr()) {
			return errLocal
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", host)
}

// join copies both ways until one side ends or nothing has moved for a while.
func (g *Gateway) join(here net.Conn, from *bufio.Reader, there net.Conn) {
	end := func() { here.Close(); there.Close() }
	watch := time.AfterFunc(g.quiet, end)
	defer watch.Stop()
	copied := make(chan struct{}, 2)
	carry := func(to io.Writer, from io.Reader) {
		buffer := make([]byte, 32<<10)
		for {
			n, err := from.Read(buffer)
			if n > 0 {
				watch.Reset(g.quiet)
				if _, err := to.Write(buffer[:n]); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		copied <- struct{}{}
	}
	go carry(there, from)
	go carry(here, there)
	<-copied
	end()
	<-copied
}
