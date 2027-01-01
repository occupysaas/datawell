package packages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

// Source is where packages come from: PyPI, or the one that an administrator set.
type Source struct {
	URL      string        `json:"url"`            // the index, without a password
	User     string        `json:"user,omitempty"` // both may be empty
	Password string        `json:"password,omitempty"`
	Hosts    []string      `json:"hosts,omitempty"` // where its files are, besides its own host, such as files.example.com:443
	Age      time.Duration `json:"age,omitempty"`   // only versions at least this old. 0 means all.
}

// Package is one of an exact list.
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Hash    string `json:"sha256"` // of the one file that fits here
}

// Store fetches packages with uv, and keeps finished sets. Folder has:
//
//	sets/KEY   a finished set, never changed afterwards
//	env/ID     what one environment sees. The runner makes and removes these.
//	work       everything unfinished, emptied at each start
type Store struct {
	Folder  string
	UV      string // the program
	Python  string // the one that environments have
	System  string // what they run on, in uv's words, such as x86_64-manylinux_2_35
	Target  string // its version, the processor and the image: sets for another don't fit
	Gateway string // host:port. Without it, uv has no way out.
	Most    int64  // bytes for everything
	MostSet int64  // and for one set
	Spare   uint64 // bytes of the disk that stay free for everything else

	turn chan struct{} // one download at a time, so that the limits hold
	now  func() time.Time
}

const (
	mostFiles    = 200_000 // in one set
	longestList  = 4 << 20
	mostPackages = 2000 // in an exact list
)

var (
	// ErrInvalid is for what can't be asked for, and says why.
	ErrInvalid = errors.New("invalid")
	// ErrFull says that every set is in use and no more fit.
	ErrFull = errors.New("there is no room for more packages")
)

type invalid string

func (e invalid) Error() string        { return string(e) }
func (e invalid) Is(target error) bool { return target == ErrInvalid }

// Open prepares the folder.
func (s *Store) Open() error {
	s.turn, s.now = make(chan struct{}, 1), time.Now
	// The image has them already, because the folder itself belongs to root.
	for _, name := range []string{"sets", "env", "work"} {
		if err := os.MkdirAll(filepath.Join(s.Folder, name), 0o755); err != nil {
			return err
		}
	}
	// Left behind if the program was killed.
	left, err := os.ReadDir(filepath.Join(s.Folder, "work"))
	if err != nil {
		return err
	}
	for _, d := range left {
		if err := os.RemoveAll(filepath.Join(s.Folder, "work", d.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) alone(ctx context.Context, do func(work string) error) error {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return ctx.Err()
	}
	work, err := os.MkdirTemp(filepath.Join(s.Folder, "work"), "")
	if err != nil {
		return err
	}
	defer func() {
		// What stays counts as taken, until the next start removes it.
		if err := os.RemoveAll(work); err != nil {
			slog.Error("unfinished work couldn't be removed", "error", err)
		}
	}()
	return do(work)
}

// Resolve finds the exact version of everything that the wants need. Versions in
// before stay, unless they no longer fit.
func (s *Store) Resolve(ctx context.Context, from Source, wants []Want, before []Package) (all []Package, err error) {
	if len(wants) == 0 {
		return nil, nil
	}
	err = s.alone(ctx, func(work string) error {
		if err := s.makeRoom(ctx, work, s.finding()); err != nil {
			return err
		}
		var in strings.Builder
		for _, w := range wants {
			in.WriteString(w.Line + "\n")
		}
		// uv takes the versions in this file if they fit, and others if not.
		list, exact := filepath.Join(work, "in.txt"), filepath.Join(work, "pylock.toml")
		if len(before) > 0 {
			if _, err := lines(before); err != nil {
				return err
			}
			var keep strings.Builder
			keep.WriteString("lock-version = \"1.0\"\ncreated-by = \"datawell\"\n")
			for _, p := range before {
				fmt.Fprintf(&keep, "[[packages]]\nname = %q\nversion = %q\n", p.Name, p.Version)
			}
			if err := os.WriteFile(exact, []byte(keep.String()), 0o600); err != nil {
				return err
			}
		}
		if err := os.WriteFile(list, []byte(in.String()), 0o600); err != nil {
			return err
		}
		// This format names one file for each package: the one that fits here.
		args := []string{"pip", "compile", "--format", "pylock.toml", "--no-header", "--output-file", exact}
		if from.Age > 0 {
			args = append(args, "--exclude-newer", s.now().Add(-from.Age).UTC().Format(time.RFC3339))
		}
		if err := s.uv(ctx, work, s.finding(), from, append(args, list)...); err != nil {
			return err
		}
		if at, err := os.Stat(exact); err != nil {
			return err
		} else if at.Size() > longestList {
			return invalid("these packages need too many others")
		}
		text, err := os.ReadFile(exact)
		if err != nil {
			return err
		}
		all, err = parse(string(text))
		return err
	})
	return all, err
}

var (
	exactVersion = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.+!_-]*[A-Za-z0-9])?$`)
	exactName    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	exactHash    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// lines writes an exact list for uv. It checks each part, because the list was
// stored elsewhere in between, and uv would also follow an address.
func lines(all []Package) (string, error) {
	if len(all) > mostPackages {
		return "", invalid(fmt.Sprintf("a list may have %d packages, with all that they need", mostPackages))
	}
	var out strings.Builder
	for _, p := range all {
		if !exactName.MatchString(p.Name) || !exactVersion.MatchString(p.Version) || !exactHash.MatchString(p.Hash) {
			return "", invalid(fmt.Sprintf("the exact list has a package that isn't valid: %q", short(p.Name)))
		}
		out.WriteString(p.Name + "==" + p.Version + " --hash=sha256:" + p.Hash + "\n")
	}
	return out.String(), nil
}

// parse reads what uv wrote, and takes nothing but names, versions and checksums.
func parse(text string) (all []Package, err error) {
	var in struct {
		Packages []struct {
			Name, Version string
			Wheels        []wheel
		}
	}
	if _, err := toml.Decode(text, &in); err != nil {
		return nil, fmt.Errorf("uv wrote a list that isn't understood: %w", err)
	}
	for _, p := range in.Packages {
		if len(p.Wheels) == 0 {
			return nil, invalid(fmt.Sprintf("the package source has no ready-built file for %q", short(p.Name)))
		}
		// All of them fit here. Only one is written down, or the source could later give
		// another one.
		best := slices.MaxFunc(p.Wheels, compareWheels)
		if best.Hashes["sha256"] == "" {
			return nil, invalid(fmt.Sprintf("the package source gives no checksum for %q", short(p.Name)))
		}
		all = append(all, Package{Name: p.Name, Version: p.Version, Hash: best.Hashes["sha256"]})
	}
	slices.SortFunc(all, func(a, b Package) int { return strings.Compare(a.Name, b.Name) })
	_, err = lines(all)
	return all, err
}

// Key names the set for an exact list.
func (s *Store) Key(all []Package) (string, error) {
	text, err := lines(all)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(s.Target + "\n" + text))
	return hex.EncodeToString(sum[:]), nil
}

var validEnvironment = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Fetch gets the packages, if they aren't here, and says which licences they state.
// Nobody can use them until Give.
func (s *Store) Fetch(ctx context.Context, from Source, all []Package) (list []Licence, err error) {
	key, err := s.Key(all)
	if err != nil {
		return nil, err
	}
	err = s.alone(ctx, func(work string) error {
		set, err := s.have(ctx, from, all, work, key)
		if err != nil {
			return err
		}
		list, err = licences(ctx, set, all)
		return err
	})
	return list, err
}

// have returns the folder of a set, and fetches it first if it isn't here.
func (s *Store) have(ctx context.Context, from Source, all []Package, work, key string) (set string, err error) {
	set = filepath.Join(s.Folder, "sets", key)
	if _, err := os.Lstat(set); errors.Is(err, fs.ErrNotExist) {
		if err := s.fetch(ctx, from, all, work, set); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	now := s.now()
	return set, os.Chtimes(set, now, now) // when it was last used
}

// Give puts the packages into an environment's folder, and fetches them first if
// they aren't here. It returns the name of their folder in there.
func (s *Store) Give(ctx context.Context, from Source, all []Package, environment string) (key string, err error) {
	if !validEnvironment.MatchString(environment) {
		return "", invalid("there is no such environment")
	}
	if key, err = s.Key(all); err != nil {
		return "", err
	}
	own := filepath.Join(s.Folder, "env", environment)
	// Not made here: only the runner knows which environments there are.
	// Kept open, because waiting and fetching take a while: another environment may
	// have the same name by then.
	folder, err := os.OpenFile(own, syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", invalid("this environment can't get packages, because it has ended or started before they were turned on")
	}
	defer folder.Close()
	return key, s.alone(ctx, func(work string) error {
		if err := still(folder, own); err != nil {
			return err
		}
		if _, err := os.Lstat(filepath.Join(own, key)); err == nil {
			return nil
		}
		set, err := s.have(ctx, from, all, work, key)
		if err != nil {
			return err
		}
		// Links take no space, and stay when the shared set goes.
		linked := filepath.Join(work, "linked")
		if err := link(ctx, set, linked); err != nil {
			return err
		}
		return publish(linked, folder, own, key)
	})
}

// publish moves what is finished into an open folder, which has to be at path still.
func publish(from string, folder *os.File, path, name string) error {
	const here = -100 // AT_FDCWD: from is an ordinary path
	if err := syscall.Renameat(here, from, int(folder.Fd()), name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := still(folder, path); err != nil {
		return err
	}
	_, err := os.Lstat(filepath.Join(path, name))
	return err
}

// still says whether an open folder is the one at path.
func still(folder *os.File, path string) error {
	was, err := folder.Stat()
	if err != nil {
		return err
	}
	if is, err := os.Lstat(path); err != nil || !os.SameFile(was, is) {
		return invalid("the environment has ended")
	}
	return nil
}

func (s *Store) fetch(ctx context.Context, from Source, all []Package, work, set string) error {
	if err := s.makeRoom(ctx, work, 2*s.MostSet); err != nil {
		return err
	}
	text, err := lines(all)
	if err != nil {
		return err
	}
	list, made := filepath.Join(work, "exact.txt"), filepath.Join(work, "set")
	if err := errors.Join(os.WriteFile(list, []byte(text), 0o600), os.Mkdir(made, 0o755)); err != nil {
		return err
	}
	// Nothing here runs a package's code: installing a wheel only unpacks it.
	if err := s.uv(ctx, work, 2*s.MostSet, from, "pip", "install", "--require-hashes", "--no-deps", "--no-compile-bytecode", "--link-mode", "copy", "--target", made, "--requirements", list); err != nil {
		return err
	}
	// uv's own, which everyone could write to.
	if err := os.Remove(filepath.Join(made, ".lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if used, files, err := size(ctx, made, mostFiles); err != nil {
		return err
	} else if used > s.MostSet || files > mostFiles {
		return s.large()
	}
	if err := settle(ctx, made); err != nil {
		return err
	}
	return os.Rename(made, set)
}

// settle makes everything readable for environments, and refuses what isn't an
// ordinary file or folder: a link could lead out of the set.
func settle(ctx context.Context, folder string) error {
	return filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err := errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.Chmod(path, 0o755)
		case d.Type().IsRegular():
			at, err := d.Info()
			if err != nil {
				return err
			}
			return os.Chmod(path, 0o444|at.Mode().Perm()&0o111)
		}
		return invalid("a package contains something that isn't a file or a folder")
	})
}

func link(ctx context.Context, from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err := errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		inside, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(to, inside), 0o755)
		}
		return os.Link(path, filepath.Join(to, inside))
	})
}

// uv runs uv, stops it when it takes too much room, and says why it failed.
func (s *Store) uv(ctx context.Context, work string, most int64, from Source, args ...string) error {
	index, err := url.Parse(from.URL)
	if err != nil || index.Scheme != "https" || index.Host == "" || index.User != nil || index.RawQuery != "" || index.Fragment != "" {
		return invalid("the package source needs an address such as https://pypi.org/simple")
	}
	port := index.Port()
	if port == "" {
		port = "443"
	}
	proxy, err := Proxy(s.Gateway, append([]string{strings.ToLower(index.Hostname()) + ":" + port}, from.Hosts...))
	if err != nil {
		return invalid(err.Error())
	}
	if from.User != "" || from.Password != "" {
		index.User = url.UserPassword(from.User, from.Password)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c := exec.CommandContext(ctx, s.UV, append(args, "--quiet", "--no-config", "--no-sources", "--only-binary", ":all:", "--python", s.Python)...)
	out := &start{most: 64 << 10}
	c.Dir, c.Stdout, c.Stderr, c.WaitDelay = work, nil, out, 5*time.Second
	if s.System != "" {
		c.Args = append(c.Args, "--python-platform", s.System)
	}
	// All that it gets. The source with its password isn't an argument, because
	// other programs can see those.
	c.Env = []string{
		"HOME=" + work, "TMPDIR=" + work, "UV_CACHE_DIR=" + filepath.Join(work, "cache"),
		"UV_DEFAULT_INDEX=" + index.String(), "HTTPS_PROXY=" + proxy, "HTTP_PROXY=" + proxy, "ALL_PROXY=" + proxy,
		"UV_PYTHON_DOWNLOADS=never", "UV_NO_PROGRESS=1", "NO_COLOR=1",
	}
	if own := os.Getenv("SSL_CERT_FILE"); own != "" {
		c.Env = append(c.Env, "SSL_CERT_FILE="+own)
	}
	if err := s.within(ctx, work, most); err != nil {
		return err
	}
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				if err := s.within(ctx, work, most); err != nil {
					cancel(err)
				}
			}
		}
	}()
	err = c.Run()
	why := context.Cause(ctx)
	cancel(nil)
	<-watched
	if why != nil {
		return why
	}
	if err == nil {
		return s.within(context.WithoutCancel(ctx), work, most) // it can be faster than the watch
	}
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		return invalid(said(string(out.kept)))
	}
	return err
}

// start keeps the beginning of what a program writes, and drops the rest.
type start struct {
	kept []byte
	most int
}

func (s *start) Write(p []byte) (int, error) {
	s.kept = append(s.kept, p[:min(len(p), s.most-len(s.kept))]...)
	return len(p), nil
}

var signIn = regexp.MustCompile(`//[^/\s]*@`)

// said is uv's explanation, without what stands before the @ in an address. It
// doesn't look for the password itself: then someone could ask for a package named
// like a guess, and see whether the name disappears.
func said(text string) string {
	text = strings.TrimSpace(signIn.ReplaceAllString(text, "//…@"))
	if r := []rune(text); len(r) > 2000 {
		text = string(r[:2000]) + "…"
	}
	return text
}

// within checks what one request has taken so far, and what the disk has left.
func (s *Store) within(ctx context.Context, work string, most int64) error {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(work, &disk); err != nil {
		return err
	}
	if disk.Bavail*uint64(disk.Bsize) < s.Spare {
		return ErrFull
	}
	used, files, err := size(ctx, work, 2*mostFiles)
	if err != nil {
		return err
	}
	if used > most || files > 2*mostFiles {
		return s.large()
	}
	return nil
}

// finding is the room for finding versions, which reads only descriptions. Fetching
// needs twice a set: for the downloads, and for what is unpacked.
func (s *Store) finding() int64 { return min(s.MostSet, 512<<20) }

func (s *Store) large() error {
	return invalid(fmt.Sprintf("these packages need more than %d MB or %d files", s.MostSet>>20, mostFiles))
}

// size says how much of the disk a folder takes. It stops soon after most files.
func size(ctx context.Context, folder string, most int) (all int64, files int, err error) {
	seen := map[uint64]bool{} // a file that is moved meanwhile counts once
	err = filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			var at fs.FileInfo
			if at, err = d.Info(); err == nil {
				if on, ok := at.Sys().(*syscall.Stat_t); ok && !seen[on.Ino] {
					seen[on.Ino] = true
					files++
					all += max(on.Blocks*512, at.Size())
				}
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // gone in between
		}
		if err == nil && files > most {
			return fs.SkipAll
		}
		return err
	})
	return all, files, err
}

// inUse says whether files of a set have another link: in an environment's folder, or
// in one that the runner hasn't deleted yet. Removing the set would free nothing.
func inUse(ctx context.Context, set string) (used bool, err error) {
	err = filepath.WalkDir(set, func(_ string, d fs.DirEntry, err error) error {
		if err = errors.Join(err, ctx.Err()); err != nil || !d.Type().IsRegular() {
			return err
		}
		at, err := d.Info()
		if err != nil {
			return err
		}
		if on, ok := at.Sys().(*syscall.Stat_t); ok && on.Nlink > 1 {
			used = true
			return fs.SkipAll
		}
		return nil
	})
	return used, err
}

// makeRoom removes sets that no environment has, the one that was unused longest
// first, until there is room for what is needed.
func (s *Store) makeRoom(ctx context.Context, work string, need int64) error {
	type set struct {
		key  string
		used time.Time
		size int64
	}
	all, err := os.ReadDir(filepath.Join(s.Folder, "sets"))
	if err != nil {
		return err
	}
	// What earlier requests couldn't remove. This one's is part of what it needs.
	var taken int64
	left, err := os.ReadDir(filepath.Join(s.Folder, "work"))
	if err != nil {
		return err
	}
	for _, d := range left {
		if path := filepath.Join(s.Folder, "work", d.Name()); path != work {
			n, _, err := size(ctx, path, math.MaxInt)
			if err != nil {
				return err
			}
			taken += n
		}
	}
	var free []set
	for _, d := range all {
		at, err := d.Info()
		if err != nil {
			return err
		}
		n, _, err := size(ctx, filepath.Join(s.Folder, "sets", d.Name()), math.MaxInt)
		if err != nil {
			return err
		}
		taken += n
		used, err := inUse(ctx, filepath.Join(s.Folder, "sets", d.Name()))
		if err != nil {
			return err
		}
		if !used {
			free = append(free, set{d.Name(), at.ModTime(), n})
		}
	}
	slices.SortFunc(free, func(a, b set) int { return a.used.Compare(b.used) })
	for ; taken+need > s.Most; free = free[1:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(free) == 0 {
			return ErrFull
		}
		// Moved first, so that never half of one is left.
		old := filepath.Join(work, "old-"+free[0].key)
		if err := os.Rename(filepath.Join(s.Folder, "sets", free[0].key), old); err != nil {
			return err
		}
		if err := os.RemoveAll(old); err != nil {
			return err
		}
		taken -= free[0].size
	}
	return nil
}
