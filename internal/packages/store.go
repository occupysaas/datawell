package packages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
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
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Hashes  []string `json:"hashes"` // sha256 of each file that would do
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
	Target  string // its version, the processor and the image: sets for another don't fit
	Gateway string // host:port. Without it, uv has no way out.
	Most    int64  // bytes for everything
	MostSet int64  // and for one set

	turn chan struct{} // one download at a time, so that the limits hold
	now  func() time.Time
}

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
	// Left behind if the program was killed.
	if err := os.RemoveAll(filepath.Join(s.Folder, "work")); err != nil {
		return err
	}
	for _, name := range []string{"sets", "env", "work"} {
		if err := os.MkdirAll(filepath.Join(s.Folder, name), 0o755); err != nil {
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
	defer os.RemoveAll(work)
	return do(work)
}

// Resolve finds the exact version of everything that the wants need. Versions in
// before stay, unless they no longer fit.
func (s *Store) Resolve(ctx context.Context, from Source, wants []Want, before []Package) (all []Package, err error) {
	if len(wants) == 0 {
		return nil, nil
	}
	return all, s.alone(ctx, func(work string) error {
		var in, keep, out bytes.Buffer
		for _, w := range wants {
			fmt.Fprintln(&in, w.Line)
		}
		// uv takes the versions in this file if they fit, and others if not.
		if len(before) > 0 {
			text, err := lines(before)
			if err != nil {
				return err
			}
			keep.WriteString(text)
		}
		list, exact := filepath.Join(work, "in.txt"), filepath.Join(work, "out.txt")
		if err := errors.Join(os.WriteFile(list, in.Bytes(), 0o600), os.WriteFile(exact, keep.Bytes(), 0o600)); err != nil {
			return err
		}
		args := []string{"pip", "compile", "--generate-hashes", "--no-header", "--no-annotate", "--output-file", exact}
		if from.Age > 0 {
			args = append(args, "--exclude-newer", s.now().Add(-from.Age).UTC().Format(time.RFC3339))
		}
		if err := s.uv(ctx, work, from, &out, append(args, list)...); err != nil {
			return err
		}
		text, err := os.ReadFile(exact)
		if err != nil {
			return err
		}
		all, err = parse(string(text))
		return err
	})
}

var (
	exactVersion = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.+!_-]*[A-Za-z0-9])?$`)
	exactName    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)
	exactHash    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// lines writes an exact list for uv. It checks each part, because the list was
// stored elsewhere in between, and uv would also follow an address.
func lines(all []Package) (string, error) {
	var out strings.Builder
	for _, p := range all {
		if !exactName.MatchString(p.Name) || !exactVersion.MatchString(p.Version) || len(p.Hashes) == 0 {
			return "", invalid(fmt.Sprintf("the exact list has a package that isn't valid: %q", short(p.Name)))
		}
		out.WriteString(p.Name + "==" + p.Version)
		for _, h := range p.Hashes {
			if !exactHash.MatchString(h) {
				return "", invalid(fmt.Sprintf("the exact list has a checksum of %s that isn't valid", p.Name))
			}
			out.WriteString(" --hash=sha256:" + h)
		}
		out.WriteString("\n")
	}
	return out.String(), nil
}

// parse reads what uv wrote, and takes nothing but names, versions and checksums.
func parse(text string) (all []Package, err error) {
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\\\n", " "), "\n") {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		name, version, _ := strings.Cut(words[0], "==")
		p := Package{Name: name, Version: version}
		for _, w := range words[1:] {
			hash, ok := strings.CutPrefix(w, "--hash=sha256:")
			if !ok {
				return nil, fmt.Errorf("uv wrote a line that isn't understood: %q", short(line))
			}
			p.Hashes = append(p.Hashes, hash)
		}
		slices.Sort(p.Hashes)
		all = append(all, p)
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
	return list, s.alone(ctx, func(work string) error {
		set, err := s.have(ctx, from, all, work, key)
		if err != nil {
			return err
		}
		list, err = licences(set, all)
		return err
	})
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
	return key, s.alone(ctx, func(work string) error {
		own := filepath.Join(s.Folder, "env", environment)
		// Not made here: only the runner knows which environments there are.
		if at, err := os.Lstat(own); err != nil || !at.IsDir() {
			return invalid("there is no such environment")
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
		if err := link(set, linked); err != nil {
			return err
		}
		return os.Rename(linked, filepath.Join(own, key))
	})
}

func (s *Store) fetch(ctx context.Context, from Source, all []Package, work, set string) error {
	if err := s.makeRoom(work); err != nil {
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
	var out bytes.Buffer
	// Nothing here runs a package's code: installing a wheel only unpacks it.
	if err := s.uv(ctx, work, from, &out, "pip", "install", "--require-hashes", "--no-deps", "--no-compile-bytecode", "--link-mode", "copy", "--target", made, "--requirements", list); err != nil {
		return err
	}
	// uv's own, which everyone could write to.
	if err := os.Remove(filepath.Join(made, ".lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := settle(made); err != nil {
		return err
	}
	return os.Rename(made, set)
}

// settle makes everything readable for environments, and refuses what isn't an
// ordinary file or folder: a link could lead out of the set.
func settle(folder string) error {
	return filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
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

func link(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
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
func (s *Store) uv(ctx context.Context, work string, from Source, out *bytes.Buffer, args ...string) error {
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
	c := exec.CommandContext(ctx, s.UV, append(args, "--no-config", "--no-sources", "--only-binary", ":all:", "--python", s.Python)...)
	c.Dir, c.Stdout, c.Stderr, c.WaitDelay = work, out, out, 5*time.Second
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
	errLarge := invalid(fmt.Sprintf("these packages need more than %d MB", s.MostSet>>20))
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for over := 0; ; {
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
				// The downloads and the unpacked set together. Files that are moved
				// meanwhile can count twice, so once isn't enough.
				if used, _ := size(work); used <= 2*s.MostSet {
					over = 0
				} else if over++; over == 3 {
					cancel(errLarge)
				}
			}
		}
	}()
	err = c.Run()
	why := context.Cause(ctx)
	cancel(nil)
	<-watched
	if used, _ := size(filepath.Join(work, "set")); used > s.MostSet {
		why = errLarge
	}
	if why != nil {
		return why
	}
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		return invalid(said(out.String(), index, proxy))
	}
	return err
}

// said is uv's explanation without anything secret.
func said(text string, secret *url.URL, proxy string) string {
	hide := []string{secret.String(), proxy}
	if p, ok := secret.User.Password(); ok && p != "" {
		hide = append(hide, p, url.QueryEscape(p), url.PathEscape(p), strings.TrimPrefix(url.UserPassword("", p).String(), ":"))
	}
	for _, h := range hide {
		text = strings.ReplaceAll(text, h, "…")
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > 2000 {
		text = string(r[:2000]) + "…"
	}
	return text
}

func size(folder string) (all int64, err error) {
	return all, filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // gone in between
			}
			return err
		}
		if at, err := d.Info(); err == nil && d.Type().IsRegular() {
			all += at.Size()
		}
		return nil
	})
}

// makeRoom removes sets that no environment has, the one that was unused longest
// first, until a set of the largest size would fit.
func (s *Store) makeRoom(work string) error {
	type set struct {
		key  string
		used time.Time
		size int64
	}
	inUse := map[string]bool{}
	given, err := filepath.Glob(filepath.Join(s.Folder, "env", "*", "*"))
	if err != nil {
		return err
	}
	for _, g := range given {
		inUse[filepath.Base(g)] = true
	}
	all, err := os.ReadDir(filepath.Join(s.Folder, "sets"))
	if err != nil {
		return err
	}
	var taken int64
	var free []set
	for _, d := range all {
		at, err := d.Info()
		if err != nil {
			return err
		}
		n, err := size(filepath.Join(s.Folder, "sets", d.Name()))
		if err != nil {
			return err
		}
		taken += n
		if !inUse[d.Name()] {
			free = append(free, set{d.Name(), at.ModTime(), n})
		}
	}
	slices.SortFunc(free, func(a, b set) int { return a.used.Compare(b.used) })
	// Downloads need as much again until the set is finished.
	for ; taken+2*s.MostSet > s.Most; free = free[1:] {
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
