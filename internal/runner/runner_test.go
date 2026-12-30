package runner

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeDocker remembers containers and networks, and answers as Docker does.
type fakeDocker struct {
	t    *testing.T
	mu   sync.Mutex
	next int
	// By ID.
	containers map[string]*fakeContainer
	networks   map[string]*fakeNetwork
	failStart  bool
}

type fakeContainer struct {
	labels        map[string]string
	state, status string
	networks      map[string]string // ID to address
	made          map[string]any
}

type fakeNetwork struct {
	name, subnet string
	labels       map[string]string
	made         map[string]any
}

func (f *fakeDocker) add(labels map[string]string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := fmt.Sprintf("c%d", f.next)
	f.containers[id] = &fakeContainer{labels: labels, state: "running", networks: map[string]string{}}
	return id
}

func labelsOf(body map[string]any) map[string]string {
	labels := map[string]string{}
	found, _ := body["Labels"].(map[string]any)
	for k, v := range found {
		labels[k] = v.(string)
	}
	return labels
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, apiVersion)
	if !ok {
		f.t.Errorf("called %s, another version of the API", r.URL.Path)
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	part := strings.Split(strings.Trim(path, "/"), "/")
	say := func(status int, answer any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
	}
	address := func(config any) string {
		return config.(map[string]any)["IPAMConfig"].(map[string]any)["IPv4Address"].(string)
	}
	switch call := r.Method + " " + path; {
	case call == "GET /info":
		say(200, map[string]any{"Runtimes": map[string]any{"runc": struct{}{}, "runsc": struct{}{}}})
	case call == "GET /containers/json":
		var filter struct{ Label []string }
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filter)
		if len(filter.Label) < 2 {
			f.t.Error("asked for containers without naming whose")
		}
		found := []any{}
		for id, c := range f.containers {
			if c.state != "running" && r.URL.Query().Get("all") != "true" {
				continue
			}
			if slices.ContainsFunc(filter.Label, func(l string) bool {
				k, v, exact := strings.Cut(l, "=")
				has, ok := c.labels[k]
				return !ok || exact && has != v
			}) {
				continue
			}
			nets := map[string]any{}
			for n := range c.networks {
				nets[n] = map[string]string{"NetworkID": n}
			}
			found = append(found, map[string]any{"Id": id, "State": c.state, "Status": c.status, "Labels": c.labels, "NetworkSettings": map[string]any{"Networks": nets}})
		}
		say(200, found)
	case call == "POST /containers/create":
		f.next++
		id := fmt.Sprintf("c%d", f.next)
		c := &fakeContainer{labels: labelsOf(body), state: "created", networks: map[string]string{}, made: body}
		for n, config := range body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any) {
			c.networks[n] = address(config)
		}
		f.containers[id] = c
		say(201, map[string]string{"Id": id})
	case part[0] == "containers" && len(part) == 3 && part[2] == "start":
		if f.failStart {
			say(500, map[string]string{"message": "no room"})
			return
		}
		f.containers[part[1]].state = "running"
		f.containers[part[1]].status = "Up 1 second (health: starting)"
		w.WriteHeader(204)
	case r.Method == "DELETE" && part[0] == "containers":
		delete(f.containers, part[1])
		w.WriteHeader(204)
	case part[0] == "containers" && len(part) == 3 && part[2] == "exec":
		if f.containers[part[1]].made == nil {
			f.t.Error("ran a command in a container that isn't an environment")
		}
		say(201, map[string]string{"Id": "x1"})
	case part[0] == "exec":
		conn, buffered, _ := w.(http.Hijacker).Hijack()
		go echo(conn, buffered.Reader)
	case call == "GET /networks":
		found := []any{}
		for id, n := range f.networks {
			found = append(found, map[string]any{"Id": id, "Name": n.name, "Labels": n.labels, "IPAM": map[string]any{"Config": []any{map[string]string{"Subnet": n.subnet}}}})
		}
		say(200, found)
	case call == "POST /networks/create":
		f.next++
		id := fmt.Sprintf("n%d", f.next)
		subnet := body["IPAM"].(map[string]any)["Config"].([]any)[0].(map[string]any)["Subnet"].(string)
		f.networks[id] = &fakeNetwork{name: body["Name"].(string), subnet: subnet, labels: labelsOf(body), made: body}
		say(201, map[string]string{"Id": id})
	case part[0] == "networks" && len(part) == 3 && part[2] == "connect":
		f.containers[body["Container"].(string)].networks[part[1]] = address(body["EndpointConfig"])
	case part[0] == "networks" && len(part) == 3 && part[2] == "disconnect":
		delete(f.containers[body["Container"].(string)].networks, part[1])
	case r.Method == "DELETE" && part[0] == "networks":
		for id, c := range f.containers {
			if _, in := c.networks[part[1]]; in {
				say(403, map[string]string{"message": "network has active endpoints: " + id})
				return
			}
		}
		delete(f.networks, part[1])
		w.WriteHeader(204)
	default:
		f.t.Errorf("unexpected call: %s", call)
		w.WriteHeader(500)
	}
}

// echo answers in Docker's frames, with something on the error stream between.
func echo(conn net.Conn, from *bufio.Reader) {
	defer conn.Close()
	_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	frame := func(stream byte, data []byte) {
		head := make([]byte, 8)
		head[0] = stream
		binary.BigEndian.PutUint32(head[4:], uint32(len(data)))
		_, _ = conn.Write(append(head, data...))
	}
	data, _ := io.ReadAll(from)
	frame(2, []byte("a warning"))
	frame(1, data[:len(data)/2])
	frame(1, nil)
	frame(1, data[len(data)/2:])
}

func setup(t *testing.T, most int) (*fakeDocker, *Runner, Client) {
	t.Helper()
	f := &fakeDocker{t: t, containers: map[string]*fakeContainer{}, networks: map[string]*fakeNetwork{}}
	serve := func(name string, h http.Handler) string {
		path := filepath.Join(t.TempDir(), name)
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		s := &httptest.Server{Listener: l, Config: &http.Server{Handler: h}}
		s.Start()
		t.Cleanup(s.Close)
		return path
	}
	f.add(map[string]string{installLabel: "main", serviceLabel: "catalog"})
	f.add(map[string]string{installLabel: "main", serviceLabel: "files"})
	r, err := New(t.Context(), Config{Docker: serve("d", f), Install: "main", Image: "spark", Runtime: "runsc", Range: netip.MustParsePrefix("10.213.0.0/16"), Max: most})
	if err != nil {
		t.Fatal(err)
	}
	return f, r, Client{Socket: serve("r", r.Handler())}
}

func (f *fakeDocker) environment(id string) (string, *fakeContainer) {
	for key, c := range f.containers {
		if c.labels[environmentLabel] == id {
			return key, c
		}
	}
	return "", nil
}

func TestAnEnvironmentIsLockedDown(t *testing.T) {
	f, _, client := setup(t, 5)
	if e, err := client.Start(t.Context(), "ada", "small"); err != nil || e != (Environment{"ada", "small", "starting"}) {
		t.Fatal(e, err)
	}
	_, c := f.environment("ada")
	host := c.made["HostConfig"].(map[string]any)
	for name, want := range map[string]any{
		"ReadonlyRootfs": true, "Privileged": false, "CapDrop": []any{"ALL"}, "SecurityOpt": []any{"no-new-privileges:true"},
		"Runtime": "runsc", "Memory": float64(3 << 30), "MemorySwap": float64(3 << 30), "NanoCpus": 2e9, "PidsLimit": 1024.0,
		"ExtraHosts": []any{"catalog:10.213.0.2", "files:10.213.0.3"},
	} {
		if !reflect.DeepEqual(host[name], want) {
			t.Errorf("%s is %v, not %v", name, host[name], want)
		}
	}
	for _, never := range []string{"Binds", "Mounts", "VolumesFrom", "Devices", "CapAdd", "PidMode", "IpcMode", "UsernsMode", "PortBindings", "PublishAllPorts"} {
		if _, set := host[never]; set {
			t.Errorf("%s is set", never)
		}
	}
	if c.made["User"] != "185:185" {
		t.Errorf("it runs as %v", c.made["User"])
	}
	if len(c.networks) != 1 {
		t.Fatalf("it is in %d networks", len(c.networks))
	}
	for id, address := range c.networks {
		n := f.networks[id].made
		if address != "10.213.0.4" || n["Internal"] != true || n["Options"].(map[string]any)["com.docker.network.bridge.gateway_mode_ipv4"] != "isolated" {
			t.Errorf("address %s in network %v", address, n)
		}
	}
}

func TestEveryEnvironmentHasItsOwnNetwork(t *testing.T) {
	f, _, client := setup(t, 2)
	// Someone else's network takes the first addresses.
	f.networks["other"] = &fakeNetwork{subnet: "10.213.0.0/27"}
	for _, id := range []string{"ada", "ben"} {
		if _, err := client.Start(t.Context(), id, "small"); err != nil {
			t.Fatal(err)
		}
	}
	_, ada := f.environment("ada")
	_, ben := f.environment("ben")
	seen := map[string]bool{}
	for _, c := range []*fakeContainer{ada, ben} {
		for id := range c.networks {
			seen[id] = true
			if p := netip.MustParsePrefix(f.networks[id].subnet); p.Overlaps(netip.MustParsePrefix("10.213.0.0/27")) {
				t.Errorf("%s overlaps another network", p)
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("two environments have %d networks", len(seen))
	}
	if _, err := client.Start(t.Context(), "cleo", "small"); !errors.Is(err, ErrFull) {
		t.Errorf("a third gave %v", err)
	}
	before, _ := f.environment("ada")
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Errorf("starting a running one: %v", err)
	}
	if after, _ := f.environment("ada"); after != before {
		t.Error("a running environment was replaced")
	}
	ada.state = "exited"
	if e, _ := client.Get(t.Context(), "ada"); e.State != "stopped" {
		t.Errorf("an exited one is %s", e.State)
	}
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Errorf("starting a stopped one: %v", err)
	}
	if after, _ := f.environment("ada"); after == before {
		t.Error("a stopped environment was not replaced")
	}
}

func TestOnlyANameAndASizeCanBeChosen(t *testing.T) {
	f, r, _ := setup(t, 5)
	for path, body := range map[string]string{
		"/environments/ada":       `{"size":"small","image":"other"}`,
		"/environments/ben":       `{"size":"huge"}`,
		"/environments/cleo":      `{}`,
		"/environments/dora":      `not JSON`,
		"/environments/A":         `{"size":"small"}`,
		"/environments/..%2Finfo": `{"size":"small"}`,
		"/environments/a%2Fb":     `{"size":"small"}`,
	} {
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, httptest.NewRequest("PUT", path, strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s gave %d", path, body, w.Code)
		}
	}
	if len(f.containers) != 2 || len(f.networks) != 0 {
		t.Error("something was made anyway")
	}
}

func TestItTouchesOnlyItsOwn(t *testing.T) {
	f, r, client := setup(t, 5)
	foreign := map[string]string{environmentLabel: "ada", installLabel: "second"}
	id := f.add(foreign)
	f.networks["foreign"] = &fakeNetwork{subnet: "10.9.0.0/28", labels: foreign}
	f.networks["unlabelled"] = &fakeNetwork{subnet: "10.8.0.0/28"}
	for name, err := range map[string]error{
		"stop":    client.Stop(t.Context(), "ada"),
		"get":     second(client.Get(t.Context(), "ada")),
		"dial":    second(client.Dial(t.Context(), "ada")),
		"service": client.Stop(t.Context(), "catalog"),
	} {
		if !errors.Is(err, ErrMissing) {
			t.Errorf("%s gave %v", name, err)
		}
	}
	if err := r.Tidy(t.Context()); err != nil {
		t.Error(err)
	}
	if f.containers[id] == nil || len(f.networks) != 2 {
		t.Error("something of someone else is gone")
	}
}

func second[T any](_ T, err error) error { return err }

func TestStoppingLeavesNothing(t *testing.T) {
	f, _, client := setup(t, 5)
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Fatal(err)
	}
	if err := client.Stop(t.Context(), "ada"); err != nil {
		t.Fatal(err)
	}
	f.failStart = true
	if _, err := client.Start(t.Context(), "ben", "small"); err == nil {
		t.Error("a failed start gave no error")
	}
	if len(f.containers) != 2 || len(f.networks) != 0 {
		t.Errorf("%d containers and %d networks are left", len(f.containers), len(f.networks))
	}
}

func TestTidy(t *testing.T) {
	f, r, client := setup(t, 5)
	for _, id := range []string{"ada", "ben"} {
		if _, err := client.Start(t.Context(), id, "small"); err != nil {
			t.Fatal(err)
		}
	}
	// The catalog is replaced, and Ben's environment disappears.
	for id, c := range f.containers {
		if c.labels[serviceLabel] == "catalog" {
			delete(f.containers, id)
		}
	}
	catalog := f.add(map[string]string{installLabel: "main", serviceLabel: "catalog"})
	gone, _ := f.environment("ben")
	delete(f.containers, gone)
	for range 2 { // again changes nothing
		if err := r.Tidy(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.networks) != 1 {
		t.Errorf("%d networks are left", len(f.networks))
	}
	_, ada := f.environment("ada")
	for network := range ada.networks {
		if got := f.containers[catalog].networks[network]; got != "10.213.0.2" {
			t.Errorf("the new catalog is at %q", got)
		}
	}
}

func TestAConnectionCarriesBothWays(t *testing.T) {
	_, _, client := setup(t, 5)
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(t.Context(), "ada")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sent := strings.Repeat("0123456789", 50_000)
	go func() {
		_, _ = io.WriteString(conn, sent)
		_ = conn.(interface{ CloseWrite() error }).CloseWrite()
	}()
	if got, err := io.ReadAll(conn); err != nil || string(got) != sent {
		t.Errorf("%d of %d bytes came back: %v", len(got), len(sent), err)
	}
}

func TestSettings(t *testing.T) {
	_, r, _ := setup(t, 1)
	for name, change := range map[string]func(*Config){
		"an unknown runtime": func(c *Config) { c.Runtime = "missing" },
		"no image":           func(c *Config) { c.Image = "" },
		"a tiny range":       func(c *Config) { c.Range = netip.MustParsePrefix("10.0.0.0/30") },
		"an odd range":       func(c *Config) { c.Range = netip.MustParsePrefix("10.0.0.1/16") },
		"no limit":           func(c *Config) { c.Max = 0 },
	} {
		config := r.Config
		change(&config)
		if _, err := New(context.Background(), config); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
