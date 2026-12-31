package packages

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/occupysaas/datawell/internal/outbound"
)

// index is a package source with a password.
type index struct {
	mu    sync.Mutex
	files map[string][]byte // by file name
	asked []string
}

func (x *index) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.asked = append(x.asked, r.URL.Path)
	if user, password, _ := r.BasicAuth(); user != "mei" || password != "s3cret/&word" {
		w.Header().Set("WWW-Authenticate", "Basic")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if file, ok := x.files[strings.TrimPrefix(r.URL.Path, "/files/")]; ok {
		_, _ = w.Write(file)
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/simple/"), "/")
	w.Header().Set("Content-Type", "text/html")
	found := false
	for f, data := range x.files {
		if strings.HasPrefix(f, name+"-") {
			found = true
			fmt.Fprintf(w, "<a href=\"/files/%s#sha256=%x\">%s</a>\n", f, sha256.Sum256(data), f)
		}
	}
	if !found {
		w.WriteHeader(http.StatusNotFound)
	}
}

func (x *index) requests() int { x.mu.Lock(); defer x.mu.Unlock(); return len(x.asked) }

func (x *index) remove(f string) { x.mu.Lock(); defer x.mu.Unlock(); delete(x.files, f) }

// add makes a wheel. more has other files in it.
func (x *index) add(name, version string, needs []string, more map[string]string) string {
	info := name + "-" + version + ".dist-info/"
	meta := "Metadata-Version: 2.1\nName: " + name + "\nVersion: " + version + "\n"
	for _, n := range needs {
		meta += "Requires-Dist: " + n + "\n"
	}
	files := map[string]string{name + ".py": "V = '" + version + "'\n", info + "METADATA": meta, info + "WHEEL": "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n"}
	for f, text := range more {
		files[f] = text
	}
	record := info + "RECORD,,\n"
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	put := func(f, text string) { w, _ := z.Create(f); _, _ = w.Write([]byte(text)) }
	for f, text := range files {
		sum := sha256.Sum256([]byte(text))
		record += fmt.Sprintf("%s,sha256=%s,%d\n", f, base64.RawURLEncoding.EncodeToString(sum[:]), len(text))
		put(f, text)
	}
	put(info+"RECORD", record)
	_ = z.Close()
	file := name + "-" + version + "-py3-none-any.whl"
	x.mu.Lock()
	defer x.mu.Unlock()
	x.files[file] = out.Bytes()
	return file
}

// sourceCode is a package that has to be built. Its code makes the file ran.
func sourceCode(ran string) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	a := tar.NewWriter(z)
	for name, text := range map[string]string{
		"PKG-INFO":       "Metadata-Version: 2.1\nName: brick\nVersion: 1.0\n",
		"pyproject.toml": "[build-system]\nrequires = []\nbuild-backend = 'own'\nbackend-path = ['.']\n",
		"own.py":         "open(" + strconv.Quote(ran) + ", 'w').close()\n",
	} {
		_ = a.WriteHeader(&tar.Header{Name: "brick-1.0/" + name, Mode: 0o644, Size: int64(len(text))})
		_, _ = a.Write([]byte(text))
	}
	_, _ = a.Close(), z.Close()
	return out.Bytes()
}

// certificates makes an authority and a certificate for 127.0.0.1. uv doesn't take
// the one that httptest has, which is both.
func certificates(t *testing.T) (authority []byte, own tls.Certificate) {
	t.Helper()
	make := func(c, by *x509.Certificate, with *ecdsa.PrivateKey) ([]byte, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if with == nil {
			with = key
		}
		c.SerialNumber, c.NotBefore, c.NotAfter = big.NewInt(time.Now().UnixNano()), time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		raw, err := x509.CreateCertificate(rand.Reader, c, by, &key.PublicKey, with)
		if err != nil {
			t.Fatal(err)
		}
		return raw, key
	}
	ca := &x509.Certificate{Subject: pkix.Name{CommonName: "test"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	authority, key := make(ca, ca, nil)
	raw, leaf := make(&x509.Certificate{IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, ca, key)
	return authority, tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: leaf}
}

// shop starts all of it: the source, the gateway and a store with two environments.
func shop(t *testing.T) (*Store, *index, Source) {
	t.Helper()
	uv := os.Getenv("DATAWELL_TEST_UV")
	if uv == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("DATAWELL_TEST_UV isn't set")
		}
		t.Skip("DATAWELL_TEST_UV names the uv to test with")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	x := &index{files: map[string][]byte{}}
	authority, own := certificates(t)
	source := httptest.NewUnstartedServer(x)
	source.TLS = &tls.Config{Certificates: []tls.Certificate{own}}
	source.StartTLS()
	t.Cleanup(source.Close)
	trust := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(trust, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", trust)
	local, _ := outbound.ReadNetworks("127.0.0.0/8")
	own2, err := NewGateway([]string{strings.TrimPrefix(source.URL, "https://")}, local)
	if err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(own2)
	t.Cleanup(gateway.Close)
	s := &Store{Folder: t.TempDir(), UV: uv, Python: python, Target: "test", Gateway: strings.TrimPrefix(gateway.URL, "http://"), Most: 1 << 30, MostSet: 10 << 20}
	if err := s.Open(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ada", "ben"} {
		if err := os.Mkdir(filepath.Join(s.Folder, "env", id), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s, x, Source{URL: source.URL + "/simple", User: "mei", Password: "s3cret/&word"}
}

func (s *Store) must(t *testing.T, from Source, before []Package, asked ...string) []Package {
	t.Helper()
	wants, err := Read(asked)
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.Resolve(context.Background(), from, wants, before)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func versions(all []Package) (v []string) {
	for _, p := range all {
		v = append(v, p.Name+" "+p.Version)
	}
	return v
}

func (s *Store) nothingHalf(t *testing.T) {
	t.Helper()
	if left, _ := os.ReadDir(filepath.Join(s.Folder, "work")); len(left) != 0 {
		t.Errorf("unfinished work is left: %v", left)
	}
}

func TestTheSamePackagesEveryTime(t *testing.T) {
	s, x, from := shop(t)
	ctx := context.Background()
	x.add("lamp", "1.0", []string{"bulb"}, nil)
	x.add("bulb", "1.0", nil, nil)
	first := s.must(t, from, nil, "lamp")
	if got := versions(first); !slices.Equal(got, []string{"bulb 1.0", "lamp 1.0"}) {
		t.Fatalf("got %v", got)
	}
	x.add("bulb", "2.0", nil, nil)
	x.add("shade", "1.0", nil, nil)
	if got := versions(s.must(t, from, first, "lamp", "shade")); !slices.Equal(got, []string{"bulb 1.0", "lamp 1.0", "shade 1.0"}) {
		t.Errorf("a version changed by itself: %v", got)
	}
	if got := versions(s.must(t, from, first, "lamp", "bulb>1")); !slices.Equal(got, []string{"bulb 2.0", "lamp 1.0"}) {
		t.Errorf("a version that no longer fits stayed: %v", got)
	}
	if got := versions(s.must(t, from, nil, "lamp")); !slices.Equal(got, []string{"bulb 2.0", "lamp 1.0"}) {
		t.Errorf("asking for newer ones gives %v", got)
	}

	list, err := s.Fetch(ctx, from, first)
	if err != nil || len(list) != 2 || list[0] != (Licence{"bulb", "1.0", "", Unknown}) || list[1].Name != "lamp" {
		t.Errorf("the licences are %v, %v", list, err)
	}
	if given, _ := filepath.Glob(filepath.Join(s.Folder, "env", "*", "*")); given != nil {
		t.Errorf("somebody got packages before they were given: %v", given)
	}
	key, err := s.Give(ctx, from, first, "ada")
	if err != nil {
		t.Fatal(err)
	}
	read := func(who string) string {
		text, _ := os.ReadFile(filepath.Join(s.Folder, "env", who, key, "bulb.py"))
		return string(text)
	}
	if read("ada") != "V = '1.0'\n" || read("ben") != "" {
		t.Errorf("Ada has %q and Ben %q", read("ada"), read("ben"))
	}
	before := x.requests()
	if _, err := s.Give(ctx, from, first, "ben"); err != nil || read("ben") != read("ada") {
		t.Errorf("Ben has %q, %v", read("ben"), err)
	}
	if x.requests() != before {
		t.Error("a set that is here was fetched again")
	}
	s.nothingHalf(t)

	// The shared one goes. Ada's stays, and the same can be fetched again.
	if err := os.RemoveAll(filepath.Join(s.Folder, "sets", key)); err != nil || read("ada") != "V = '1.0'\n" {
		t.Errorf("Ada has %q, %v", read("ada"), err)
	}
	_ = os.RemoveAll(filepath.Join(s.Folder, "env", "ben", key))
	if again, err := s.Give(ctx, from, first, "ben"); err != nil || again != key || read("ben") != read("ada") {
		t.Errorf("the second time gives %s, %v", again, err)
	}
	s.Target = "another Python"
	if other, _ := s.Key(first); other == key {
		t.Error("a set for another Python has the same name")
	}
}

func TestWhatTheStoreRefuses(t *testing.T) {
	s, x, from := shop(t)
	ctx := context.Background()
	x.add("lamp", "1.0", nil, nil)
	good := s.must(t, from, nil, "lamp")

	wrong := []Package{{Name: "lamp", Version: "1.0", Hash: strings.Repeat("0", 64)}}
	if _, err := s.Give(ctx, from, wrong, "ada"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a wrong checksum gives %v", err)
	}
	for _, p := range []Package{
		{Name: "lamp @ https://example.com/x.whl", Version: "1", Hash: good[0].Hash},
		{Name: "lamp", Version: "1\n--index-url https://example.com", Hash: good[0].Hash},
		{Name: "lamp", Version: "1", Hash: "x"}, {Name: "lamp", Version: "1"},
	} {
		if _, err := s.Give(ctx, from, []Package{p}, "ada"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v gives %v", p, err)
		}
	}
	for _, id := range []string{"", "..", "../sets", "cleo", "a/b"} {
		if _, err := s.Give(ctx, from, good, id); !errors.Is(err, ErrInvalid) {
			t.Errorf("the environment %q gives %v", id, err)
		}
	}
	wants, _ := Read([]string{"nothing"})
	if _, err := s.Resolve(ctx, from, wants, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "nothing") {
		t.Errorf("a missing package gives %v", err)
	}
	for _, address := range []string{"http://127.0.0.1/simple", "https://a:b@127.0.0.1/simple", "file:///etc", "", "https://127.0.0.1/?x=1"} {
		if _, err := s.Resolve(ctx, Source{URL: address}, wants, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("the source %q gives %v", address, err)
		}
	}

	x.mu.Lock()
	ran := filepath.Join(t.TempDir(), "ran")
	x.files["brick-1.0.tar.gz"] = sourceCode(ran)
	x.mu.Unlock()
	wants, _ = Read([]string{"brick"})
	if _, err := s.Resolve(ctx, from, wants, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "brick") {
		t.Errorf("a package that has to be built gives %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a package's own code ran while it was fetched")
	}

	// uv leaves out a file that points outside the package. Whatever it does, nothing
	// may get there.
	x.add("sly", "1.0", nil, map[string]string{"../../../escaped": "x", "/escaped": "x"})
	sly, err := s.Give(ctx, from, s.must(t, from, nil, "sly"), "ada")
	_ = filepath.WalkDir(filepath.Dir(s.Folder), func(path string, _ fs.DirEntry, _ error) error {
		if filepath.Base(path) == "escaped" {
			t.Errorf("a file got out of its package: %s", path)
		}
		return nil
	})
	if err == nil {
		if err := os.RemoveAll(filepath.Join(s.Folder, "sets", sly)); err != nil {
			t.Fatal(err)
		}
	}
	x.add("needy", "1.0", []string{"lamp @ https://example.com/lamp.whl"}, nil)
	wants, _ = Read([]string{"needy"})
	if all, err := s.Resolve(ctx, from, wants, nil); err == nil {
		t.Errorf("a package that needs an address gives %v", all)
	}
	file := x.add("gone", "1.0", nil, nil)
	gone := s.must(t, from, nil, "gone")
	x.remove(file)
	if _, err := s.Give(ctx, from, gone, "ada"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("a removed package gives %v", err)
	}
	if sets, _ := os.ReadDir(filepath.Join(s.Folder, "sets")); len(sets) != 0 {
		t.Errorf("a refused set was kept: %v", sets)
	}
	s.nothingHalf(t)
}

func TestThePasswordStaysSecret(t *testing.T) {
	s, x, from := shop(t)
	wants, _ := Read([]string{"nothing"})
	from.Password = "wr0ng/&word"
	_, err := s.Resolve(context.Background(), from, wants, nil)
	if err == nil {
		t.Fatal("a wrong password worked")
	}
	if x.requests() == 0 {
		t.Errorf("the source was never asked, so this proves nothing: %v", err)
	}
	for _, secret := range []string{"wr0ng", "hosts:"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the message has the password: %v", err)
		}
	}
}

func TestWhatUVSaidIsCleaned(t *testing.T) {
	index := (&url.URL{Scheme: "https", Host: "example.com", User: url.UserPassword("mei", "s3cret/&word@")}).String()
	proxy, _ := Proxy("gateway:3128", []string{"example.com:443"})
	got := said("at " + index + "/simple by " + proxy + ", " + strings.Repeat("x", 5000))
	if strings.Contains(got, "s3cret") || strings.Contains(got, "hosts:") || !strings.Contains(got, "example.com") || len(got) > 2100 {
		t.Errorf("got %q", got)
	}
	// A guess must look the same, whether it is right or not.
	if got := said("there is no package s3cret"); got != "there is no package s3cret" {
		t.Errorf("a guess shows in %q", got)
	}
	s := start{most: 5}
	for range 3 {
		if n, err := s.Write([]byte("abc")); n != 3 || err != nil {
			t.Error(n, err)
		}
	}
	if string(s.kept) != "abcab" {
		t.Errorf("kept %q", s.kept)
	}
}

// A source has two files for one version, and later only the other.
func TestAnotherFileForTheSameVersion(t *testing.T) {
	s, x, from := shop(t)
	x.add("lamp", "1.0", nil, nil)
	second := strings.Replace(x.add("lamp", "1.0", nil, map[string]string{"more.py": "x"}), "-1.0-", "-1.0-1-", 1)
	x.mu.Lock()
	x.files[second] = x.files["lamp-1.0-py3-none-any.whl"] // with a build number, so it comes first
	x.mu.Unlock()
	x.add("lamp", "1.0", nil, nil)
	all := s.must(t, from, nil, "lamp")
	x.remove(second)
	if _, err := s.Give(context.Background(), from, all, "ada"); !errors.Is(err, ErrInvalid) {
		t.Errorf("another file of the same version was taken: %v", err)
	}
}

func TestRoom(t *testing.T) {
	s, x, from := shop(t)
	ctx := context.Background()
	exact := map[string][]Package{}
	give := func(name, who string) error {
		_, err := s.Give(ctx, from, exact[name], who)
		return err
	}
	sets := func() int { all, _ := os.ReadDir(filepath.Join(s.Folder, "sets")); return len(all) }
	large := strings.Repeat("0123456789abcdef", 1<<17) // 2 MB
	for _, name := range []string{"one", "two", "three", "four"} {
		x.add(name, "1.0", nil, map[string]string{name + ".dat": large})
		exact[name] = s.must(t, from, nil, name)
	}
	s.MostSet, s.Most = 3<<20, 10<<20
	s.Most = 2 * s.MostSet // the least that the program allows
	if err := give("one", "ada"); err != nil {
		t.Errorf("the smallest store has no room: %v", err)
	}
	s.Most = 10 << 20
	if err := errors.Join(give("one", "ada"), give("two", "ben")); err != nil {
		t.Fatal(err)
	}
	// Ben's environment ends. While the runner hasn't deleted its folder, removing
	// the set would free nothing.
	trash := filepath.Join(s.Folder, "trash")
	if err := errors.Join(os.Rename(filepath.Join(s.Folder, "env", "ben"), trash), os.Mkdir(filepath.Join(s.Folder, "env", "ben"), 0o755)); err != nil {
		t.Fatal(err)
	}
	if err := give("three", "ben"); !errors.Is(err, ErrFull) || sets() != 2 {
		t.Errorf("with the old folder still there: %v, %d sets", err, sets())
	}
	if err := os.RemoveAll(trash); err != nil {
		t.Fatal(err)
	}
	// Two sets and room for a third don't fit, so Ben's unused one goes and Ada's stays.
	if err := give("three", "ben"); err != nil || sets() != 2 {
		t.Errorf("a third gives %v with %d sets", err, sets())
	}
	if err := give("one", "ben"); err != nil {
		t.Errorf("Ada's set is gone: %v", err)
	}
	if err := give("four", "ada"); !errors.Is(err, ErrFull) {
		t.Errorf("a full store gives %v", err)
	}
	s.Most, s.MostSet = 1<<30, 1<<20
	if err := give("four", "ada"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "MB") {
		t.Errorf("a set that is too large gives %v", err)
	}
	s.nothingHalf(t)

	// Resolving counts too, and the disk itself may be nearly full.
	s.Most = 1
	wants, _ := Read([]string{"one"})
	if _, err := s.Resolve(ctx, from, wants, nil); !errors.Is(err, ErrFull) {
		t.Errorf("resolving without room gives %v", err)
	}
	s.Most, s.MostSet, s.Spare = 1<<30, 3<<20, math.MaxUint64
	if err := s.within(ctx, s.Folder, math.MaxInt64); !errors.Is(err, ErrFull) {
		t.Errorf("a full disk gives %v", err)
	}
	// Also before uv starts, which can be done before anybody looks.
	before := x.requests()
	if _, err := s.Resolve(ctx, from, wants, nil); !errors.Is(err, ErrFull) || x.requests() != before {
		t.Errorf("work on a full disk gives %v", err)
	}
	// What a request couldn't remove counts.
	s.Spare, s.Most = 0, 20<<20
	left := filepath.Join(s.Folder, "work", "left")
	if err := os.WriteFile(left, make([]byte, 18<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, from, wants, nil); !errors.Is(err, ErrFull) {
		t.Errorf("leftovers don't count: %v", err)
	}
	_ = os.Remove(left)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.makeRoom(stopped, s.Folder, 1<<40); !errors.Is(err, context.Canceled) {
		t.Errorf("sets go although nobody waits: %v", err)
	}
	if err := errors.Join(link(stopped, s.Folder, t.TempDir()+"/x"), settle(stopped, s.Folder)); !errors.Is(err, context.Canceled) {
		t.Errorf("work goes on after it was stopped: %v", err)
	}
}

func TestTwoAtOnceAndOneThatStops(t *testing.T) {
	s, x, from := shop(t)
	x.add("lamp", "1.0", nil, nil)
	all := s.must(t, from, nil, "lamp")
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Give(stopped, from, all, "ada"); err == nil {
		t.Error("a request that was stopped worked")
	}
	var wait sync.WaitGroup
	for _, who := range []string{"ada", "ben", "ada", "ben"} {
		wait.Go(func() {
			if _, err := s.Give(context.Background(), from, all, who); err != nil {
				t.Errorf("%s: %v", who, err)
			}
		})
	}
	wait.Wait()
	s.nothingHalf(t)
	// As after a crash.
	if err := os.Mkdir(filepath.Join(s.Folder, "work", "half"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Open(); err != nil {
		t.Fatal(err)
	}
	s.nothingHalf(t)
	s.now = func() time.Time { return time.Now() }
}

func TestPackagesDontReachALaterEnvironment(t *testing.T) {
	top := t.TempDir()
	path, old := filepath.Join(top, "ada"), filepath.Join(top, "old")
	set := func() string {
		dir := filepath.Join(top, "set")
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "lamp.py"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	open := func() *os.File {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	_ = os.Mkdir(path, 0o755)
	if err := publish(set(), open(), path, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, "one", "lamp.py")); err != nil {
		t.Error(err)
	}
	for what, end := range map[string]func() error{
		"moved away": func() error { return os.Rename(path, old) },
		"removed":    func() error { return os.RemoveAll(path) },
	} {
		folder := open()
		if err := errors.Join(end(), os.Mkdir(path, 0o755)); err != nil {
			t.Fatal(err)
		}
		if err := publish(set(), folder, path, "two"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
		if left, _ := os.ReadDir(path); len(left) != 0 {
			t.Errorf("%s: the new one got %v", what, left)
		}
		_ = os.RemoveAll(old)
	}
}

// waits tells when somebody begins to wait for it.
type waits struct {
	context.Context
	once *sync.Once
	now  chan struct{}
}

func (w waits) Done() <-chan struct{} {
	w.once.Do(func() { close(w.now) })
	return w.Context.Done()
}

func TestALaterEnvironmentGetsNothingFromTheQueue(t *testing.T) {
	s, x, from := shop(t)
	x.add("lamp", "1.0", nil, map[string]string{"lamp.py": ""})
	all := s.must(t, from, nil, "lamp")
	own := filepath.Join(s.Folder, "env", "ada")
	for range 2 { // the second time, the set is there already
		w := waits{t.Context(), &sync.Once{}, make(chan struct{})}
		s.turn <- struct{}{} // somebody else's request
		done := make(chan error)
		go func() {
			_, err := s.Give(w, from, all, "ada")
			done <- err
		}()
		<-w.now
		if err := errors.Join(os.Rename(own, own+"-old"), os.Mkdir(own, 0o755)); err != nil {
			t.Fatal(err)
		}
		<-s.turn
		if err := <-done; !errors.Is(err, ErrInvalid) {
			t.Errorf("the queue gives %v", err)
		}
		if left, _ := os.ReadDir(own); len(left) != 0 {
			t.Errorf("the new environment got %v", left)
		}
		_ = os.RemoveAll(own + "-old")
		if _, err := s.Give(t.Context(), from, all, "ben"); err != nil {
			t.Fatal(err)
		}
	}
}
