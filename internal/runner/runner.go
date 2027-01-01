// Package runner starts environments: containers in which people's code runs.
//
// It has access to Docker, which is as good as control of the machine. So it runs
// as a program of its own, without a network, and whoever asks it for something
// can only choose a name and a size. docs/user-code.md has the rules.
package runner

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Labels say what belongs to DataWell. The runner touches nothing else.
const (
	environmentLabel = "com.occupysaas.datawell.environment" // the ID
	sizeLabel        = "com.occupysaas.datawell.size"
	installLabel     = "com.occupysaas.datawell.install" // which installation, if there are several
	serviceLabel     = "com.occupysaas.datawell.service" // catalog or files, set in compose.yaml
)

// The places in each environment's network. gVisor can't use Docker's names, so
// the environment gets them in its hosts file.
var services = map[string]int{"catalog": 2, "files": 3}

const (
	ownPlace  = 4
	rangeBits = 28 // 16 addresses for each environment

	changeTime = 50 * time.Second // for starting or stopping one
	perEnv     = 32               // connections to one environment
	notebooks  = 12               // in one environment; the server allows fewer
	spark      = "185:185"
)

type size struct {
	memory int64 // MiB
	cpus   int64
}

// Sizes are what an environment may use.
var sizes = map[string]size{"small": {3 << 10, 2}, "medium": {6 << 10, 4}, "large": {12 << 10, 8}}

//go:embed relay.py
var relay string

//go:embed notebook.py
var notebook string

// validPackages is how the package service names a folder. Empty means none.
var validPackages = regexp.MustCompile(`^([0-9a-f]{64})?$`)

var (
	validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

	errMissing = errors.New("there is no such environment")
	errInvalid = errors.New("an environment needs a valid ID and size")
	errFull    = errors.New("no more environments fit")
	errLarge   = errors.New("this machine is too small for an environment of that size")
	errBusy    = errors.New("the environment has too many connections")
)

// Config is what the administrator of the machine sets.
type Config struct {
	Docker  string       // path of Docker's socket
	Install string       // name of this installation
	Image   string       // what environments run
	Runtime string       // such as runsc for gVisor. Empty means Docker's usual one
	Range   netip.Prefix // where the networks get their addresses
	Max     int          // how many environments may exist
	Memory  int64        // MiB for all of them together. 0 means three quarters of the machine's.

	// Docker's volume with Python packages, and where the runner itself has it.
	// Without them, environments have only the image's packages.
	Packages, PackagesFolder string
}

// Environment is what others may know about one.
type Environment struct {
	ID    string `json:"id"`
	Size  string `json:"size"`
	State string `json:"state"` // starting, running or stopped
}

// Runner starts, stops and joins environments.
type Runner struct {
	Config
	docker *docker
	// The volume with packages, or nil. The package service fills it, so links in it
	// aren't trusted: a Root doesn't follow them out.
	packages *os.Root
	// One change at a time, so that nothing is tidied up while it is being made.
	changing chan struct{}

	mu   sync.Mutex
	open map[string]int // connections by environment
	idle time.Duration  // how long a connection may be silent
	rest time.Duration  // and how long after the server's side has ended
}

// alone waits for its turn to change something, and limits how long that may take.
func (r *Runner) alone(ctx context.Context, do func(ctx context.Context) error) error {
	ctx, done := context.WithTimeout(ctx, changeTime)
	defer done()
	select {
	case r.changing <- struct{}{}:
		defer func() { <-r.changing }()
		return do(ctx)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// New returns a runner, if Docker is there and new enough.
func New(ctx context.Context, c Config) (*Runner, error) {
	if !validID.MatchString(c.Install) || c.Image == "" || c.Max < 1 || c.Memory < 0 || !c.Range.Addr().Is4() || c.Range.Bits() > rangeBits || c.Range != c.Range.Masked() {
		return nil, errors.New("the runner needs a name, an image, a limit and a range of IPv4 addresses such as 10.213.0.0/16")
	}
	r := &Runner{
		Config: c, docker: newDocker(c.Docker), changing: make(chan struct{}, 1), open: map[string]int{},
		idle: 24 * time.Hour, // a long query can be silent, and their number is limited
		rest: time.Minute,
	}
	if (c.Packages == "") != (c.PackagesFolder == "") {
		return nil, errors.New("the runner needs both the volume with packages and its folder, or neither")
	}
	if c.Packages != "" {
		var err error
		if r.packages, err = os.OpenRoot(c.PackagesFolder); err != nil {
			return nil, err
		}
	}
	var info struct {
		Runtimes map[string]any
		MemTotal int64
	}
	if err := r.docker.call(ctx, http.MethodGet, "/info", nil, nil, &info); err != nil {
		return nil, fmt.Errorf("asking Docker, which must be version 28 or later: %w", err)
	}
	// Never fall back to weaker isolation than was asked for.
	if _, known := info.Runtimes[c.Runtime]; c.Runtime != "" && !known {
		return nil, fmt.Errorf("Docker has no runtime %q", c.Runtime)
	}
	if r.Memory == 0 {
		r.Memory = info.MemTotal >> 20 * 3 / 4
	}
	if len(r.Sizes()) == 0 {
		return nil, fmt.Errorf("environments may use %d MB together, and the smallest needs %d", r.Memory, sizes["small"].memory)
	}
	return r, nil
}

func (r *Runner) mine() string { return installLabel + "=" + r.Install }

func (r *Runner) name(id string) string { return "datawell-" + r.Install + "-env-" + id }

func describe(c container) Environment {
	state := "stopped"
	switch {
	case c.State != "running" && c.State != "created":
	// Spark hasn't answered for minutes. Whoever starts it again gets a new one.
	case strings.Contains(c.Status, "(unhealthy)"):
	case strings.Contains(c.Status, "(healthy)"):
		state = "running"
	default:
		state = "starting"
	}
	return Environment{ID: c.Labels[environmentLabel], Size: c.Labels[sizeLabel], State: state}
}

// Sizes names those that fit when nothing else runs.
func (r *Runner) Sizes() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(sizes)), func(name string) bool { return sizes[name].memory > r.Memory })
}

// List returns every environment.
func (r *Runner) List(ctx context.Context) ([]Environment, error) {
	found, err := r.docker.containers(ctx, true, r.mine(), environmentLabel)
	if err != nil {
		return nil, err
	}
	all := make([]Environment, 0, len(found))
	for _, c := range found {
		all = append(all, describe(c))
	}
	slices.SortFunc(all, func(a, b Environment) int { return strings.Compare(a.ID, b.ID) })
	return all, nil
}

func (r *Runner) find(ctx context.Context, id string) (container, error) {
	if !validID.MatchString(id) {
		return container{}, errMissing
	}
	found, err := r.docker.containers(ctx, true, r.mine(), environmentLabel+"="+id)
	if err != nil {
		return container{}, err
	}
	if len(found) == 0 {
		return container{}, errMissing
	}
	return found[0], nil
}

// Get returns one environment.
func (r *Runner) Get(ctx context.Context, id string) (Environment, error) {
	c, err := r.find(ctx, id)
	if err != nil {
		return Environment{}, err
	}
	return describe(c), nil
}

// Start starts an environment. One that already runs stays as it is, and a stopped
// one is replaced.
func (r *Runner) Start(ctx context.Context, id, wanted string) (e Environment, err error) {
	return e, r.alone(ctx, func(ctx context.Context) error {
		e, err = r.start(ctx, id, wanted)
		return err
	})
}

func (r *Runner) start(ctx context.Context, id, wanted string) (Environment, error) {
	limits, ok := sizes[wanted]
	if !ok || !validID.MatchString(id) {
		return Environment{}, errInvalid
	}
	if limits.memory > r.Memory {
		return Environment{}, errLarge
	}
	// Nothing is being made now, so what was made and never started is left over.
	if err := r.removeUnstarted(ctx); err != nil {
		return Environment{}, err
	}
	all, err := r.List(ctx)
	if err != nil {
		return Environment{}, err
	}
	at := slices.IndexFunc(all, func(e Environment) bool { return e.ID == id })
	switch {
	case at >= 0 && all[at].State != "stopped":
		return all[at], nil
	case at >= 0:
		if err := r.remove(ctx, id); err != nil {
			return Environment{}, err
		}
		all = slices.Delete(all, at, at+1)
	}
	taken := limits.memory
	for _, e := range all {
		taken += sizes[e.Size].memory
	}
	if len(all) >= r.Max || taken > r.Memory {
		return Environment{}, errFull
	}
	if err := r.create(ctx, id, wanted, limits); err != nil {
		// Also when the one who asked has gone.
		tidy, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if undo := r.remove(tidy, id); undo != nil && !errors.Is(undo, errMissing) {
			slog.Error("could not remove a half-made environment", "environment", id, "error", undo)
		}
		return Environment{}, err
	}
	return Environment{ID: id, Size: wanted, State: "starting"}, nil
}

func (r *Runner) create(ctx context.Context, id, sizeName string, limits size) error {
	subnet, err := r.freeRange(ctx)
	if err != nil {
		return err
	}
	labels := map[string]string{installLabel: r.Install, environmentLabel: id, sizeLabel: sizeName}
	var net struct {
		ID string `json:"Id"`
	}
	if err := r.docker.call(ctx, http.MethodPost, "/networks/create", nil, map[string]any{
		"Name": r.name(id), "Driver": "bridge", "Internal": true, "Labels": labels,
		"IPAM": map[string]any{"Config": []any{map[string]string{"Subnet": subnet.String()}}},
		// Without this, the machine itself has an address in the network, and code
		// could reach whatever listens on it.
		"Options": map[string]string{"com.docker.network.bridge.gateway_mode_ipv4": "isolated"},
	}, &net); err != nil {
		return err
	}
	running, err := r.services(ctx)
	if err != nil {
		return err
	}
	hosts := []string{}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		c, ok := running[name]
		if !ok {
			return fmt.Errorf("the %s isn't running", name)
		}
		if err := r.join(ctx, net.ID, c, place(subnet, services[name])); err != nil {
			return err
		}
		hosts = append(hosts, name+":"+place(subnet, services[name]))
	}

	const mib = 1 << 20
	host := map[string]any{
		"NetworkMode":    net.ID,
		"ExtraHosts":     hosts,
		"ReadonlyRootfs": true,
		"CapDrop":        []string{"ALL"},
		"SecurityOpt":    []string{"no-new-privileges:true"},
		"Privileged":     false,
		// Spark unpacks libraries of its own there and loads them, hence exec. It
		// counts as memory, so nothing that code writes ends up on the machine's disk.
		"Tmpfs":         map[string]string{"/tmp": fmt.Sprintf("rw,exec,nosuid,nodev,mode=1777,size=%dm", limits.memory/3)},
		"Memory":        limits.memory * mib,
		"MemorySwap":    limits.memory * mib, // together with swap, so no swap
		"NanoCpus":      limits.cpus * 1e9,
		"PidsLimit":     1024,
		"OomScoreAdj":   500, // if the machine runs out of memory, environments go first
		"RestartPolicy": map[string]string{"Name": "no"},
		"LogConfig":     map[string]any{"Type": "local", "Config": map[string]string{"max-size": "10m", "max-file": "2"}},
		"Ulimits":       []any{map[string]any{"Name": "core", "Soft": 0, "Hard": 0}},
	}
	if r.Runtime != "" {
		host["Runtime"] = r.Runtime
	}
	if r.packages != nil {
		if err := r.makeFolder(id); err != nil {
			return err
		}
		// Only its own folder, and only to read.
		host["Mounts"] = []any{map[string]any{
			"Type": "volume", "Source": r.Packages, "Target": "/packages", "ReadOnly": true,
			"VolumeOptions": map[string]any{"NoCopy": true, "Subpath": folderOf(id)},
		}}
	}
	var made struct {
		ID string `json:"Id"`
	}
	if err := r.docker.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {r.name(id)}}, map[string]any{
		"Image": r.Image, "User": spark, "Labels": labels, "Hostname": "environment",
		"Cmd": []string{"/opt/spark/sbin/start-connect-server.sh", "--driver-memory", fmt.Sprintf("%dm", limits.memory/2)},
		"Env": []string{"HOME=/tmp", "SPARK_LOG_DIR=/tmp/logs", "SPARK_PID_DIR=/tmp"},
		"Healthcheck": map[string]any{
			"Test":     []string{"CMD", "bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/15002"},
			"Interval": 2 * time.Second, "Timeout": 5 * time.Second, "Retries": 90,
		},
		"HostConfig": host,
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{
			net.ID: map[string]any{"IPAMConfig": map[string]string{"IPv4Address": place(subnet, ownPlace)}},
		}},
	}, &made); err != nil {
		return err
	}
	return r.docker.call(ctx, http.MethodPost, "/containers/"+made.ID+"/start", nil, nil, nil)
}

// Stop removes an environment and all that it held.
func (r *Runner) Stop(ctx context.Context, id string) error {
	if !validID.MatchString(id) {
		return errMissing
	}
	return r.alone(ctx, func(ctx context.Context) error { return r.remove(ctx, id) })
}

// removeUnstarted removes environments that a runner made and couldn't start,
// because it ended in between.
func (r *Runner) removeUnstarted(ctx context.Context) error {
	found, err := r.docker.containers(ctx, true, r.mine(), environmentLabel)
	if err != nil {
		return err
	}
	for _, c := range found {
		if c.State == "created" {
			if err := r.remove(ctx, c.Labels[environmentLabel]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Runner) remove(ctx context.Context, id string) error {
	c, err := r.find(ctx, id)
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	gone := err != nil
	if !gone {
		if err := r.docker.call(ctx, http.MethodDelete, "/containers/"+c.ID, url.Values{"force": {"true"}, "v": {"true"}}, nil, nil); err != nil && !missing(err) {
			return err
		}
	}
	all, err := r.ownNetworks(ctx)
	if err != nil {
		return err
	}
	for _, n := range all {
		if n.Labels[environmentLabel] == id {
			if err := r.removeNetwork(ctx, n); err != nil {
				return err
			}
		}
	}
	if err := r.removeFolder(id); err != nil {
		return err
	}
	if gone {
		return errMissing
	}
	return nil
}

func folderOf(id string) string { return "env/" + id }

// makeFolder makes the folder in which an environment finds its packages. What a
// former one of the same name had goes.
func (r *Runner) makeFolder(id string) error {
	if err := r.removeFolder(id); err != nil {
		return err
	}
	if err := r.packages.MkdirAll("env", 0o755); err != nil {
		return err
	}
	if err := r.packages.Mkdir(folderOf(id), 0o755); err != nil {
		return err
	}
	// The package service, which is another user, puts packages in. Environments
	// can't, because they have it read-only.
	return r.packages.Chmod(folderOf(id), 0o777)
}

// removeFolder only moves it aside, because it can be large and others wait. Empty
// deletes it.
func (r *Runner) removeFolder(id string) error {
	if r.packages == nil {
		return nil
	}
	if err := r.packages.MkdirAll("trash", 0o700); err != nil {
		return err
	}
	err := r.packages.Rename(folderOf(id), fmt.Sprintf("trash/%s-%d", id, time.Now().UnixNano()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Empty deletes the packages of environments that are gone. Nothing waits for it.
func (r *Runner) Empty() error {
	if r.packages == nil {
		return nil
	}
	old, err := fs.ReadDir(r.packages.FS(), "trash")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var wrong []error
	for _, f := range old {
		wrong = append(wrong, r.packages.RemoveAll("trash/"+f.Name()))
	}
	return errors.Join(wrong...)
}

// tidyFolders removes the folders of environments that are gone.
func (r *Runner) tidyFolders(ctx context.Context) error {
	if r.packages == nil {
		return nil
	}
	folders, err := fs.ReadDir(r.packages.FS(), "env")
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(folders) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := r.List(ctx)
	if err != nil {
		return err
	}
	var wrong []error
	for _, f := range folders {
		if !slices.ContainsFunc(all, func(e Environment) bool { return e.ID == f.Name() }) {
			wrong = append(wrong, r.removeFolder(f.Name()))
		}
	}
	return errors.Join(wrong...)
}

// Dial opens a connection to Spark in an environment. What comes back is written
// by people's code.
func (r *Runner) Dial(ctx context.Context, id string) (net.Conn, error) {
	return r.run(ctx, id, relay)
}

// Notebook starts a Python for one notebook, and joins its input and output. It ends
// with the connection. packages names a folder that the package service made in this
// environment. What comes back is written by people's code.
func (r *Runner) Notebook(ctx context.Context, id, packages string) (net.Conn, error) {
	if !validPackages.MatchString(packages) {
		return nil, errInvalid
	}
	return r.run(ctx, id, notebook, packages)
}

// run starts one of the runner's own programs in an environment.
func (r *Runner) run(ctx context.Context, id, program string, options ...string) (net.Conn, error) {
	c, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.State != "running" {
		return nil, errMissing
	}
	// -I: nothing that code left in a folder is loaded.
	return r.docker.exec(ctx, c.ID, append([]string{"python3", "-I", "-c", program}, options...))
}

// Tidy joins a replaced catalog or gateway to the environments again, and removes
// networks whose environment is gone.
func (r *Runner) Tidy(ctx context.Context) error { return r.alone(ctx, r.tidy) }

func (r *Runner) tidy(ctx context.Context) error {
	if err := r.removeUnstarted(ctx); err != nil {
		return err
	}
	// Networks matter more, so this doesn't stop them.
	folders := r.tidyFolders(ctx)
	nets, err := r.ownNetworks(ctx)
	if err != nil || len(nets) == 0 {
		return errors.Join(folders, err)
	}
	all, err := r.List(ctx)
	if err != nil {
		return err
	}
	running, err := r.services(ctx)
	if err != nil {
		return err
	}
	wrong := []error{folders}
	for _, n := range nets {
		if !slices.ContainsFunc(all, func(e Environment) bool { return e.ID == n.Labels[environmentLabel] }) {
			wrong = append(wrong, r.removeNetwork(ctx, n))
			continue
		}
		if len(n.IPAM.Config) == 0 {
			continue
		}
		subnet, err := netip.ParsePrefix(n.IPAM.Config[0].Subnet)
		if err != nil {
			wrong = append(wrong, err)
			continue
		}
		for name, c := range running {
			if !c.joined(n.ID) {
				wrong = append(wrong, r.join(ctx, n.ID, c, place(subnet, services[name])))
			}
		}
	}
	return errors.Join(wrong...)
}

// services returns the catalog and the gateway to the files, if they run.
func (r *Runner) services(ctx context.Context) (map[string]container, error) {
	found, err := r.docker.containers(ctx, false, r.mine(), serviceLabel)
	if err != nil {
		return nil, err
	}
	running := map[string]container{}
	for _, c := range found {
		if _, known := services[c.Labels[serviceLabel]]; known {
			running[c.Labels[serviceLabel]] = c
		}
	}
	return running, nil
}

func (r *Runner) join(ctx context.Context, network string, c container, address string) error {
	return r.docker.call(ctx, http.MethodPost, "/networks/"+network+"/connect", nil, map[string]any{
		"Container":      c.ID,
		"EndpointConfig": map[string]any{"IPAMConfig": map[string]string{"IPv4Address": address}},
	}, nil)
}

func (r *Runner) ownNetworks(ctx context.Context) ([]network, error) {
	all, err := r.docker.networks(ctx)
	return slices.DeleteFunc(all, func(n network) bool {
		return n.Labels[installLabel] != r.Install || n.Labels[environmentLabel] == ""
	}), err
}

func (r *Runner) removeNetwork(ctx context.Context, n network) error {
	running, err := r.services(ctx)
	if err != nil {
		return err
	}
	for _, c := range running {
		if !c.joined(n.ID) {
			continue
		}
		if err := r.docker.call(ctx, http.MethodPost, "/networks/"+n.ID+"/disconnect", nil, map[string]any{"Container": c.ID, "Force": true}, nil); err != nil && !missing(err) {
			return err
		}
	}
	if err := r.docker.call(ctx, http.MethodDelete, "/networks/"+n.ID, nil, nil, nil); err != nil && !missing(err) {
		return err
	}
	return nil
}

// freeRange finds addresses that no network of Docker uses.
func (r *Runner) freeRange(ctx context.Context) (netip.Prefix, error) {
	all, err := r.docker.networks(ctx)
	if err != nil {
		return netip.Prefix{}, err
	}
	var used []netip.Prefix
	for _, n := range all {
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil {
				used = append(used, p)
			}
		}
	}
	for next := netip.PrefixFrom(r.Range.Addr(), rangeBits); r.Range.Contains(next.Addr()); next = netip.PrefixFrom(after(next.Addr(), 1<<(32-rangeBits)), rangeBits) {
		if !slices.ContainsFunc(used, next.Overlaps) {
			return next, nil
		}
	}
	return netip.Prefix{}, errFull
}

func after(a netip.Addr, n int) netip.Addr {
	for range n {
		a = a.Next()
	}
	return a
}

func place(subnet netip.Prefix, n int) string { return after(subnet.Masked().Addr(), n).String() }
