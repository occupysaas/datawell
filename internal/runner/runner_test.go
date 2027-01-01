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
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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
	stall      chan struct{} // if set, answers wait for it
	notebook   *string       // a notebook is expected, with this folder of packages
	silent     bool          // the environment accepts connections and says nothing
	chatty     bool          // it never stops talking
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
	if f.stall != nil {
		select {
		case <-f.stall:
		case <-r.Context().Done():
		}
	}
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
		say(200, map[string]any{"Runtimes": map[string]any{"runc": struct{}{}, "runsc": struct{}{}}, "MemTotal": 32 << 30})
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
				nets["name of "+n] = map[string]string{"NetworkID": n}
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
			if mode := body["HostConfig"].(map[string]any)["NetworkMode"]; mode != n {
				f.t.Errorf("joins network %s, but its mode is %v", n, mode)
			}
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
		if c := f.containers[part[1]]; c.state == "running" && r.URL.Query().Get("force") != "true" {
			say(409, map[string]string{"message": "it is running"})
			return
		}
		delete(f.containers, part[1])
		w.WriteHeader(204)
	case part[0] == "containers" && len(part) == 3 && part[2] == "exec":
		if f.containers[part[1]].made == nil {
			f.t.Error("ran a command in a container that isn't an environment")
		}
		// -I matters: without it, Python loads what code left in a folder.
		want := []any{"python3", "-I", "-c", relay}
		if f.notebook != nil {
			want = []any{"python3", "-I", "-c", notebook, *f.notebook}
		}
		if want := map[string]any{"AttachStdin": true, "AttachStdout": true, "Cmd": want}; !reflect.DeepEqual(body, want) {
			f.t.Errorf("ran %.200v", body)
		}
		say(201, map[string]string{"Id": "x1"})
	case part[0] == "exec":
		conn, buffered, _ := w.(http.Hijacker).Hijack()
		if f.silent {
			_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			f.t.Cleanup(func() { conn.Close() })
			if f.chatty {
				go func() {
					for {
						if _, err := conn.Write([]byte{1, 0, 0, 0, 0, 0, 0, 1, 'x'}); err != nil {
							return
						}
						time.Sleep(time.Millisecond)
					}
				}()
			}
			return
		}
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
		c, wanted := f.containers[body["Container"].(string)], address(body["EndpointConfig"])
		for _, other := range f.containers {
			if there, in := other.networks[part[1]]; in && (other == c || there == wanted) {
				say(403, map[string]string{"message": "it is in there already, or the address is taken"})
				return
			}
		}
		c.networks[part[1]] = wanted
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

// withPackages gives a runner a volume for packages.
func withPackages(t *testing.T, r *Runner) string {
	t.Helper()
	folder := t.TempDir()
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	r.Packages, r.PackagesFolder, r.packages = "main_packages", folder, root
	return folder
}

func TestAnEnvironmentSeesOnlyItsOwnPackages(t *testing.T) {
	f, r, client := setup(t, 5)
	folder := withPackages(t, r)
	start := func(id string) {
		t.Helper()
		if _, err := client.Start(t.Context(), id, "small"); err != nil {
			t.Fatal(err)
		}
	}
	start("ada")
	start("ben")
	_, ada := f.environment("ada")
	want := []any{map[string]any{"Type": "volume", "Source": "main_packages", "Target": "/packages", "ReadOnly": true,
		"VolumeOptions": map[string]any{"NoCopy": true, "Subpath": "env/ada"}}}
	if got := ada.made["HostConfig"].(map[string]any)["Mounts"]; !reflect.DeepEqual(got, want) {
		t.Errorf("it gets %v", got)
	}
	own := func(id string) string { return filepath.Join(folder, "env", id) }
	if at, err := os.Stat(own("ada")); err != nil || at.Mode().Perm() != 0o777 {
		t.Errorf("the package service can't fill it: %v %v", at, err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := errors.Join(os.Mkdir(outside, 0o755), os.WriteFile(filepath.Join(outside, "kept"), nil, 0o600),
		os.Mkdir(filepath.Join(own("ada"), "set"), 0o755), os.WriteFile(filepath.Join(own("ada"), "set", "lamp.py"), nil, 0o600),
		os.Symlink(outside, filepath.Join(own("ada"), "out")), os.WriteFile(filepath.Join(own("ben"), "lamp.py"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}

	// One that runs keeps its packages, and a new one of the same name has none.
	start("ada")
	if _, err := os.Stat(filepath.Join(own("ada"), "set", "lamp.py")); err != nil {
		t.Error("asking again for one that runs took its packages:", err)
	}
	ada.state = "exited"
	start("ada")
	if left, err := os.ReadDir(own("ada")); err != nil || len(left) != 0 {
		t.Errorf("a new environment begins with %v, %v", left, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "kept")); err != nil {
		t.Error("removing followed a link:", err)
	}

	if err := client.Stop(t.Context(), "ada"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(own("ada")); !errors.Is(err, os.ErrNotExist) {
		t.Error("its packages stay after it has gone:", err)
	}
	// Left by a runner that ended in between, also as a link.
	if err := errors.Join(os.Mkdir(own("gone"), 0o777), os.Symlink(outside, own("link"))); err != nil {
		t.Fatal(err)
	}
	if err := r.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(filepath.Join(folder, "env"))
	if len(left) != 1 || left[0].Name() != "ben" {
		t.Errorf("tidying leaves %v", left)
	}
	if _, err := os.Stat(filepath.Join(own("ben"), "lamp.py")); err != nil {
		t.Error("tidying took the packages of one that runs:", err)
	}
	if old, _ := os.ReadDir(filepath.Join(folder, "trash")); len(old) != 4 { // two of ada's
		t.Errorf("moved aside: %v", old)
	}
	for range 2 {
		if err := r.Empty(); err != nil {
			t.Fatal(err)
		}
	}
	if old, _ := os.ReadDir(filepath.Join(folder, "trash")); len(old) != 0 {
		t.Errorf("emptying leaves %v", old)
	}
	if _, err := os.Stat(filepath.Join(outside, "kept")); err != nil {
		t.Error("tidying followed a link:", err)
	}

	f.failStart = true
	if _, err := client.Start(t.Context(), "cleo", "small"); err == nil {
		t.Error("a failed start gave no error")
	}
	if _, err := os.Lstat(own("cleo")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a failed start leaves its folder:", err)
	}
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
		"Tmpfs":      map[string]any{"/tmp": "rw,exec,nosuid,nodev,mode=1777,size=1024m"},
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
	for name, want := range map[string]any{
		"User": "185:185", "Image": "spark", "Hostname": "environment", "Entrypoint": nil, "Volumes": nil,
		"Cmd": []any{"/opt/spark/sbin/start-connect-server.sh", "--driver-memory", "1536m"},
		// Nothing of the runner's or the server's own settings.
		"Env": []any{"HOME=/tmp", "SPARK_LOG_DIR=/tmp/logs", "SPARK_PID_DIR=/tmp"},
	} {
		if !reflect.DeepEqual(c.made[name], want) {
			t.Errorf("%s is %v, not %v", name, c.made[name], want)
		}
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
		"memory for none":    func(c *Config) { c.Memory = 3071 },
		"negative memory":    func(c *Config) { c.Memory = -1 },
	} {
		config := r.Config
		change(&config)
		if _, err := New(context.Background(), config); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestWhatACrashLeftIsReplaced(t *testing.T) {
	f, r, client := setup(t, 1)
	leave := func() {
		t.Helper()
		if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
			t.Fatal(err)
		}
		_, c := f.environment("ada")
		c.state, c.status = "created", "Created" // the runner ended before it started this
	}
	leave()
	if _, err := client.Start(t.Context(), "ben", "small"); err != nil {
		t.Errorf("a left-over one takes a place: %v", err)
	}
	if err := client.Stop(t.Context(), "ben"); err != nil {
		t.Fatal(err)
	}
	leave()
	if err := r.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.containers) != 2 || len(f.networks) != 0 {
		t.Errorf("%d containers and %d networks are left", len(f.containers), len(f.networks))
	}
}

func TestOneThatDoesntAnswerIsReplaced(t *testing.T) {
	f, _, client := setup(t, 1)
	for _, status := range []string{"Up 2 minutes (healthy)", "Up 9 minutes (unhealthy)"} {
		if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
			t.Fatal(err)
		}
		before, c := f.environment("ada")
		c.status = status
		if e, err := client.Get(t.Context(), "ada"); err != nil || (e.State == "running") != strings.Contains(status, "(healthy)") {
			t.Errorf("%s counts as %s, %v", status, e.State, err)
		}
		_, err := client.Start(t.Context(), "ada", "small")
		after, _ := f.environment("ada")
		if err != nil || (before != after) != strings.Contains(status, "unhealthy") {
			t.Errorf("%s: %v, replaced %v", status, err, before != after)
		}
	}
}

func TestADockerThatHangsDoesntBlockForever(t *testing.T) {
	f, r, _ := setup(t, 5)
	f.stall = make(chan struct{})
	r.docker.limit = 20 * time.Millisecond
	if err := r.Tidy(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("it gave %v", err)
	}
	r.changing <- struct{}{} // someone else's turn
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Stop(ctx, "ada"); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting for a turn gave %v", err)
	}
	<-r.changing
	close(f.stall)
	r.docker.limit = callTime
	if _, err := r.Start(t.Context(), "ada", "small"); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}

func TestConnectionsEnd(t *testing.T) {
	f, r, client := setup(t, 5)
	f.silent, r.rest = true, 20*time.Millisecond
	for _, id := range []string{"ada", "ben"} {
		if _, err := client.Start(t.Context(), id, "small"); err != nil {
			t.Fatal(err)
		}
	}
	open := []net.Conn{}
	for range perEnv {
		conn, err := client.Dial(t.Context(), "ada")
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, conn)
	}
	if conn, err := client.Dial(t.Context(), "ada"); err == nil {
		conn.Close()
		t.Error("connections aren't limited")
	}
	if conn, err := client.Dial(t.Context(), "ben"); err != nil {
		t.Errorf("another environment is affected: %v", err)
	} else {
		conn.Close()
	}
	for _, conn := range open {
		conn.Close()
	}
	for t.Context().Err() == nil { // the runner notices in its own time
		if conn, err := client.Dial(t.Context(), "ada"); err == nil {
			conn.Close()
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNotebooks(t *testing.T) {
	f, _, client := setup(t, 5)
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"..", "../ben", "/", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("A", 64), strings.Repeat("a", 64) + "\n", "-c"} {
		if conn, err := client.Notebook(t.Context(), "ada", wrong); err == nil {
			conn.Close()
			t.Errorf("the folder %q was accepted", wrong)
		}
	}
	if conn, err := client.Notebook(t.Context(), "ben", ""); err == nil {
		conn.Close()
		t.Error("it started in an environment that doesn't exist")
	}
	for _, folder := range []string{"", strings.Repeat("0a", 32)} {
		f.notebook = &folder
		conn, err := client.Notebook(t.Context(), "ada", folder)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, "hello")
		_ = conn.(interface{ CloseWrite() error }).CloseWrite()
		if got, err := io.ReadAll(conn); err != nil || string(got) != "hello" {
			t.Errorf("%q came back: %v", got, err)
		}
		conn.Close()
	}
}

func TestConnectionsNeedAPlainRequest(t *testing.T) {
	f, r, client := setup(t, 5)
	f.notebook = new(string)
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "ada/notebook?packages=#", "ada?x=", "../environments/ada", "ada%2f", "Ada"} {
		for name, open := range map[string]func() (net.Conn, error){
			"Dial":     func() (net.Conn, error) { return client.Dial(t.Context(), id) },
			"Notebook": func() (net.Conn, error) { return client.Notebook(t.Context(), id, "") },
		} {
			if conn, err := open(); err == nil {
				conn.Close()
				t.Errorf("%s took %q", name, id)
			}
		}
	}
	for _, query := range []string{"", "packages=%zz", "packages=&packages=", "packages=;", "packages=&more=1", "more="} {
		w := httptest.NewRecorder()
		r.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/environments/ada/notebook?"+query, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%q gave %d", query, w.Code)
		}
	}
}

func TestNotebooksAreLimitedApart(t *testing.T) {
	f, _, client := setup(t, 5)
	f.silent, f.notebook = true, new(string)
	if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
		t.Fatal(err)
	}
	for range notebooks {
		conn, err := client.Notebook(t.Context(), "ada", "")
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	if conn, err := client.Notebook(t.Context(), "ada", ""); err == nil {
		conn.Close()
		t.Error("notebooks aren't limited")
	}
	f.notebook = nil
	conn, err := client.Dial(t.Context(), "ada")
	if err != nil {
		t.Fatalf("queries have no place left: %v", err)
	}
	conn.Close()
}

// The environment never ends the connection.
func TestUselessConnectionsEnd(t *testing.T) {
	for name, limits := range map[string][2]time.Duration{"silent": {20 * time.Millisecond, time.Hour}, "ended": {time.Hour, 20 * time.Millisecond}, "ended, chatty": {time.Hour, 20 * time.Millisecond}} {
		f, r, client := setup(t, 5)
		f.silent, f.chatty, r.idle, r.rest = true, strings.Contains(name, "chatty"), limits[0], limits[1]
		if _, err := client.Start(t.Context(), "ada", "small"); err != nil {
			t.Fatal(err)
		}
		conn, err := client.Dial(t.Context(), "ada")
		if err != nil {
			t.Fatal(err)
		}
		if name != "silent" {
			_ = conn.(interface{ CloseWrite() error }).CloseWrite()
		}
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s: %v", name, err)
		}
		conn.Close()
	}
}

func TestDockersFrames(t *testing.T) {
	frame := func(stream, length byte, data string) string {
		return string([]byte{stream, 0, 0, 0, 0, 0, 0, length}) + data
	}
	for name, c := range map[string]struct {
		sent, got string
		err       error
	}{
		"whole":               {frame(1, 2, "ab") + frame(2, 3, "bad") + frame(1, 1, "c"), "abc", nil},
		"cut in the head":     {frame(1, 2, "ab") + "\x01\x00", "ab", io.ErrUnexpectedEOF},
		"cut in the data":     {frame(1, 9, "ab"), "ab", io.ErrUnexpectedEOF},
		"cut in another part": {frame(2, 9, "ab"), "", io.ErrUnexpectedEOF},
	} {
		got, err := io.ReadAll(&execConn{from: bufio.NewReader(strings.NewReader(c.sent))})
		if string(got) != c.got || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestMemoryIsCountedTogether(t *testing.T) {
	_, r, client := setup(t, 10) // three quarters of 32 GB
	start := func(id, size string, want error) {
		t.Helper()
		if _, err := client.Start(t.Context(), id, size); !errors.Is(err, want) {
			t.Errorf("%s gives %v, not %v", id, err, want)
		}
	}
	start("ada", "large", nil)
	start("ben", "medium", nil)
	start("cleo", "medium", nil)
	start("dov", "small", ErrFull)
	start("ben", "medium", nil) // it runs already
	if err := client.Stop(t.Context(), "ben"); err != nil {
		t.Fatal(err)
	}
	start("eli", "large", ErrFull)
	start("dov", "small", nil)

	r.Memory = 7 << 10
	if got, err := client.Sizes(t.Context()); err != nil || !slices.Equal(got, []string{"medium", "small"}) {
		t.Errorf("sizes = %v, %v", got, err)
	}
	start("eli", "large", ErrLarge)
}
