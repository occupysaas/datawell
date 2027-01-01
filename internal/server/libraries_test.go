package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/packages"
)

// pretendFetcher has every package in one version, except those named bad.
type pretendFetcher struct {
	mu      sync.Mutex
	target  string
	version string
	err     error
	from    packages.Source
	asked   []string            // each request to resolve
	given   map[string][]string // by environment, the names in its last folder
	during  func()              // while it fetches
}

func (p *pretendFetcher) Target(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.target, p.err
}

func (p *pretendFetcher) Resolve(_ context.Context, from packages.Source, asked []string, before []packages.Package) (all []packages.Package, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.from, p.asked = from, append(p.asked, strings.Join(asked, " "))
	for _, line := range asked {
		name, exact, pinned := strings.Cut(line, "==")
		if name == "bad" {
			return nil, packages.ErrInvalid
		}
		one := packages.Package{Name: name, Version: p.version, Hash: "00"}
		if at := slices.IndexFunc(before, func(b packages.Package) bool { return b.Name == name }); at >= 0 {
			one = before[at]
		}
		if pinned {
			one.Version = exact
		}
		if name == "lamp" && exact == "9" {
			return nil, packages.ErrInvalid
		}
		all = append(all, one)
	}
	return all, p.err
}

func (p *pretendFetcher) Fetch(_ context.Context, _ packages.Source, all []packages.Package) (list []packages.Licence, err error) {
	p.mu.Lock()
	during := p.during
	p.during = nil // once
	p.mu.Unlock()
	if during != nil {
		during()
	}
	for _, a := range all {
		l := packages.Licence{Name: a.Name, Version: a.Version, Licence: "MIT", Kind: packages.Open}
		if strings.HasPrefix(a.Name, "gpl") || a.Version == "666" {
			l.Licence, l.Kind = "GPL-3.0-only", packages.Copyleft
		}
		list = append(list, l)
	}
	return list, nil
}

func (p *pretendFetcher) Give(_ context.Context, _ packages.Source, all []packages.Package, environment string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	names := []string{}
	for _, a := range all {
		names = append(names, a.Name+" "+a.Version)
	}
	p.given[environment] = names
	return strings.Join(names, ","), nil
}

func (p *pretendFetcher) do(change func()) { p.mu.Lock(); change(); p.mu.Unlock() }

type librarySite struct {
	*site
	p              *pretendRunner
	f              *pretendFetcher
	ada, mei, noam *client
	service        *compute.Service
}

func newLibrarySite(t *testing.T) librarySite {
	t.Helper()
	s, p, _, _, _ := newComputeSite(t)
	f := &pretendFetcher{target: "python 3.13", version: "1.0", given: map[string][]string{}}
	l := &libraries.Service{DB: s.db, Fetcher: f}
	handler, err := New(Config{App: fstest.MapFS{}, DB: s.db, Runner: p, Libraries: l})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return librarySite{s, p, f, s.signIn("ada@example.com"), s.signIn("mei@example.com"), s.signIn("noam@example.com"),
		&compute.Service{DB: s.db, Runner: p, Libraries: l}}
}

const libraryPath = "/api/2.0/libraries/"

func pypi(id string, names ...string) string {
	all := []string{}
	for _, n := range names {
		all = append(all, fmt.Sprintf(`{"pypi":{"package":%q}}`, n))
	}
	return fmt.Sprintf(`{"cluster_id":%q,"libraries":[%s]}`, id, strings.Join(all, ","))
}

// fill does all that waits.
func (s librarySite) fill() {
	s.t.Helper()
	for range 10 {
		more, err := s.service.FillOne(s.t.Context())
		if err != nil {
			s.t.Fatal(err)
		}
		if !more {
			return
		}
	}
	s.t.Fatal("it never ends")
}

// want compares the libraries of a cluster, such as "lamp INSTALLED, oil PENDING".
func (s librarySite) want(id, want string) (messages string) {
	s.t.Helper()
	got := s.mei.want(200, "GET", libraryPath+"cluster-status?cluster_id="+id, "")
	strict[compatible.ComputeClusterLibraryStatuses](got)
	var all []string
	for _, l := range got.at("library_statuses").([]any) {
		one := l.(map[string]any)
		all = append(all, fmt.Sprint(one["library"].(map[string]any)["pypi"].(map[string]any)["package"], " ", one["status"]))
		if m, ok := one["messages"]; ok {
			messages += fmt.Sprint(m)
		}
	}
	if text := strings.Join(all, ", "); text != want {
		s.t.Errorf("the libraries are %q, not %q", text, want)
	}
	return messages
}

func (s librarySite) has(environment, want string) {
	s.t.Helper()
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if got := strings.Join(s.f.given[environment], ", "); got != want {
		s.t.Errorf("%s has %q, not %q", environment, got, want)
	}
}

func (s librarySite) set(what string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(s.t.Context(), what, args...); err != nil {
		s.t.Fatal(err)
	}
}

func TestLibrariesOfACluster(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.want(id, "")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "Lamp", "oil==1.0"))
	s.want(id, "lamp PENDING, oil==1.0 PENDING")
	s.fill()
	s.want(id, "lamp INSTALLED, oil==1.0 INSTALLED")
	s.has(id+"-1", "lamp 1.0, oil 1.0")
	if s.f.from.URL != "https://pypi.org/simple" || s.f.from.Age.Hours() != 7*24 {
		t.Errorf("they came from %+v", s.f.from)
	}

	// A new version came out. What is written down stays, also with one more.
	s.f.do(func() { s.f.version = "2.0" })
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "wick"))
	s.want(id, "lamp INSTALLED, oil==1.0 INSTALLED, wick PENDING")
	s.fill()
	s.has(id+"-1", "lamp 1.0, oil 1.0, wick 2.0")
	asked := len(s.f.asked)
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.want(id, "lamp PENDING, oil==1.0 PENDING, wick PENDING")
	s.fill()
	s.has(id+"-2", "lamp 1.0, oil 1.0, wick 2.0")
	other := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(other, "wick", "oil==1.0", "lamp"))
	s.fill()
	s.has(other+"-1", "lamp 1.0, oil 1.0, wick 2.0")
	if len(s.f.asked) != asked {
		t.Error("versions were looked for again:", s.f.asked)
	}

	// A removed one stays until the cluster starts again.
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "oil", "never-there"))
	s.want(id, "lamp INSTALLED, oil==1.0 UNINSTALL_ON_RESTART, wick INSTALLED")
	s.fill()
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "lamp INSTALLED, wick INSTALLED")
	s.has(id+"-3", "lamp 1.0, wick 2.0")
	s.mei.want(200, "POST", clusterPath+"delete", body(id))
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "lamp"))
	s.want(id, "wick PENDING")
	s.fill() // nothing for one that doesn't run
	s.want(id, "wick PENDING")

	all := s.mei.want(200, "GET", libraryPath+"all-cluster-statuses", "")
	strict[compatible.ComputeListAllClusterLibraryStatusesResponse](all)
	if n := len(all.at("statuses").([]any)); n != 2 {
		t.Errorf("%d clusters", n)
	}
	if n := len(s.noam.want(200, "GET", libraryPath+"all-cluster-statuses", "").at("statuses").([]any)); n != 0 {
		t.Errorf("a stranger sees %d", n)
	}
	s.mei.want(200, "POST", clusterPath+"permanent-delete", body(id))
	s.mei.want(404, "GET", libraryPath+"cluster-status?cluster_id="+id, "")

	// Another Python needs another list.
	s.f.do(func() { s.f.target = "python 3.14" })
	s.mei.want(200, "POST", clusterPath+"restart", body(other))
	s.fill()
	s.has(other+"-2", "lamp 2.0, oil 1.0, wick 2.0")
}

func TestWhoChoosesLibraries(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.noam.want(404, "POST", libraryPath+"install", pypi(id, "lamp"))
	for _, level := range []string{"CAN_ATTACH_TO", "CAN_RESTART", "CAN_MANAGE"} {
		s.mei.want(200, "PATCH", "/api/2.0/permissions/clusters/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"`+level+`"}]}`)
		s.noam.want(200, "GET", libraryPath+"cluster-status?cluster_id="+id, "")
		s.noam.want(403, "POST", libraryPath+"install", pypi(id, "lamp"))
		s.noam.want(403, "POST", libraryPath+"uninstall", pypi(id, "lamp"))
	}
	s.want(id, "")
	s.ada.want(200, "POST", libraryPath+"install", pypi(id, "lamp"))
	s.fill()
	s.want(id, "lamp INSTALLED")
	// Whoever takes it over gets none of the packages that Mei chose.
	s.noam.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"noam@example.com"}`)
	s.fill()
	s.want(id, "")
	s.has(id+"-2", "")
	s.mei.want(403, "POST", libraryPath+"install", pypi(id, "lamp"))
	s.noam.want(200, "POST", libraryPath+"install", pypi(id, "oil"))
	s.fill()
	s.has(id+"-2", "oil 1.0")
}

func TestATakeoverWhileLibrariesCome(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "PATCH", "/api/2.0/permissions/clusters/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp"))
	s.f.do(func() {
		s.f.during = func() {
			s.noam.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"noam@example.com"}`)
		}
	})
	s.fill()
	s.want(id, "")
	s.has(id+"-2", "")
	var list *string
	if err := s.db.QueryRow(t.Context(), "SELECT library_list::text FROM clusters WHERE cluster_id = $1", id).Scan(&list); err != nil || list != nil {
		t.Errorf("Noam's cluster has a list: %v %v", list, err)
	}
}

func TestLibrariesThatFail(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp"))
	s.fill()
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "bad"))
	s.fill()
	if said := s.want(id, "bad FAILED, lamp INSTALLED"); said == "" {
		t.Error("nobody is told why")
	}
	// The one that failed doesn't take the other down, and others can still come.
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "bad FAILED, lamp INSTALLED")
	s.has(id+"-2", "lamp 1.0")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "oil"))
	s.fill()
	s.want(id, "bad FAILED, lamp INSTALLED, oil INSTALLED")
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "bad"))
	s.want(id, "lamp INSTALLED, oil INSTALLED")

	// If the service doesn't answer, it is tried again.
	s.f.do(func() { s.f.err = errors.New("broken") })
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "wick"))
	if _, err := s.service.FillOne(t.Context()); err == nil {
		t.Error("the log says nothing")
	}
	if said := s.want(id, "lamp INSTALLED, oil INSTALLED, wick PENDING"); !strings.Contains(said, "again") || strings.Contains(said, "broken") {
		t.Errorf("it says %q", said)
	}
	s.f.do(func() { s.f.err = nil })
	s.fill() // not at once
	s.want(id, "lamp INSTALLED, oil INSTALLED, wick PENDING")
	s.set("UPDATE clusters SET library_next = now()")
	s.fill()
	s.want(id, "lamp INSTALLED, oil INSTALLED, wick INSTALLED")

	for _, wrong := range []string{
		`{"jar":"x.jar"}`, `{"egg":"x.egg"}`, `{"whl":"/x.whl"}`, `{"maven":{"coordinates":"a:b:1"}}`, `{"cran":{"package":"x"}}`, `{"requirements":"/r.txt"}`, `{}`,
		`{"pypi":{"package":"lamp","repo":"https://example.com/simple"}}`, `{"pypi":{"package":"https://example.com/lamp.whl"}}`, `{"pypi":{"package":"--index-url x"}}`,
		`{"pypi":{"package":"new==1"}},{"pypi":{"package":"new==2"}}`,
	} {
		s.mei.want(400, "POST", libraryPath+"install", `{"cluster_id":"`+id+`","libraries":[`+wrong+`]}`)
	}
	s.mei.want(400, "POST", libraryPath+"install", `{"cluster_id":"`+id+`","libraries":[]}`)
	s.want(id, "lamp INSTALLED, oil INSTALLED, wick INSTALLED")
}

func TestWhatAdministratorsAllow(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "gpl-lamp"))
	s.fill()
	s.want(id, "gpl-lamp INSTALLED")

	// A changed rule counts from the next start, also for a list that is there already.
	s.set("UPDATE library_settings SET refuse_marked = true")
	s.fill()
	s.want(id, "gpl-lamp INSTALLED")
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	if said := s.want(id, "gpl-lamp FAILED"); !strings.Contains(said, "gpl-lamp (GPL-3.0-only)") {
		t.Errorf("it says %q", said)
	}
	s.has(id+"-2", "")
	s.set("INSERT INTO library_names (name, accepted) VALUES ('gpl-lamp', true)")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "gpl-lamp"))
	s.fill()
	s.want(id, "gpl-lamp INSTALLED")

	s.set("UPDATE library_settings SET only_approved = true")
	if said := s.mei.want(400, "POST", libraryPath+"install", pypi(id, "oil", "gpl-lamp")).at("message"); !strings.Contains(fmt.Sprint(said), "gpl-lamp, oil") {
		t.Errorf("it says %v", said)
	}
	s.set("INSERT INTO library_names (name, approved) VALUES ('oil', true)")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "Oil"))
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "gpl-lamp FAILED, oil INSTALLED")
	s.has(environmentOf(s, id), "oil 1.0")
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "gpl-lamp"))
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "oil"))
	s.fill()
	s.want(id, "oil INSTALLED")

	// With a source of their own, nothing comes from PyPI, and older lists don't count.
	s.set("UPDATE library_settings SET url = 'https://mirror.example.com/simple', hosts = '{files.example.com:443}'")
	s.f.do(func() { s.f.version = "3.0" })
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.f.mu.Lock()
	if s.f.from.URL != "https://mirror.example.com/simple" || !slices.Equal(s.f.from.Hosts, []string{"files.example.com:443"}) || s.f.from.Age != 0 {
		t.Errorf("they came from %+v", s.f.from)
	}
	s.f.mu.Unlock()
	s.has(environmentOf(s, id), "oil 3.0")
	s.mei.want(200, "POST", libraryPath+"install", `{"cluster_id":"`+id+`","libraries":[{"pypi":{"package":"oil","repo":"https://mirror.example.com/simple/"}}]}`)
}

func TestLibrariesThatChangeWhileOthersCome(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	list := func(want string) {
		t.Helper()
		var folder string
		if err := s.db.QueryRow(t.Context(), "SELECT library_folder FROM clusters WHERE cluster_id = $1", id).Scan(&folder); err != nil || folder != want {
			t.Errorf("the cluster uses %q, not %q: %v", folder, want, err)
		}
	}
	meanwhile := func(do func()) { s.f.do(func() { s.f.during = do }) }

	// Removed while it comes.
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp", "oil"))
	meanwhile(func() { s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "oil")) })
	s.fill()
	s.want(id, "lamp INSTALLED")
	list("lamp 1.0")

	// Another server is faster with a longer list.
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "wick"))
	meanwhile(func() {
		s.mei.want(200, "POST", libraryPath+"install", pypi(id, "oil"))
		if more, err := s.service.FillOne(t.Context()); !more || err != nil {
			t.Error(more, err)
		}
		list("lamp 1.0,oil 1.0,wick 1.0")
	})
	s.fill()
	s.want(id, "lamp INSTALLED, oil INSTALLED, wick INSTALLED")
	list("lamp 1.0,oil 1.0,wick 1.0")

	// The rules change.
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "gpl-lamp"))
	meanwhile(func() { s.set("UPDATE library_settings SET refuse_marked = true") })
	s.fill()
	s.want(id, "gpl-lamp FAILED, lamp INSTALLED, oil INSTALLED, wick INSTALLED")
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "gpl-lamp"))
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "late"))
	meanwhile(func() { s.set("UPDATE library_settings SET only_approved = true") })
	s.fill()
	s.want(id, "lamp INSTALLED, late FAILED, oil INSTALLED, wick INSTALLED")
	list("lamp 1.0,oil 1.0,wick 1.0")
	var waits int
	if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM clusters WHERE library_next IS NOT NULL").Scan(&waits); err != nil || waits != 0 {
		t.Errorf("%d clusters are looked at although nothing is to do: %v", waits, err)
	}
}

func TestTheVersionThatWorkedStandsIn(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==1"))
	s.fill()
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==9"))
	s.fill()
	s.want(id, "lamp==9 FAILED")
	s.has(id+"-1", "lamp 1")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "oil"))
	s.fill()
	s.has(id+"-1", "lamp 1, oil 1.0")
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "lamp==9 FAILED, oil INSTALLED")
	s.has(id+"-2", "lamp 1, oil 1.0")
	// Asked for while the cluster doesn't run.
	s.mei.want(200, "POST", clusterPath+"delete", body(id))
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==9"))
	s.mei.want(200, "POST", clusterPath+"start", body(id))
	s.fill()
	s.want(id, "lamp==9 FAILED, oil INSTALLED")
	s.has(id+"-3", "lamp 1, oil 1.0")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==2", "oil"))
	s.fill()
	s.want(id, "lamp==2 INSTALLED, oil INSTALLED")
	s.has(id+"-3", "lamp 2, oil 1.0")

	// A removed one doesn't come back when the cluster ends.
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "oil"))
	s.want(id, "lamp==2 INSTALLED, oil UNINSTALL_ON_RESTART")
	s.mei.want(200, "POST", clusterPath+"delete", body(id))
	s.want(id, "lamp==2 PENDING")
}

func TestRemovingAnUpgradeThatFailed(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==1", "oil"))
	s.fill()
	for _, tried := range []bool{true, false} {
		s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp==9"))
		if tried {
			s.fill()
		}
		s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "lamp"))
		s.want(id, "lamp==1 UNINSTALL_ON_RESTART, oil INSTALLED")
		s.fill()
		s.want(id, "lamp==1 UNINSTALL_ON_RESTART, oil INSTALLED")
	}
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "oil INSTALLED")
	s.has(id+"-2", "oil 1.0")
}

func TestOneThatIsForbiddenLater(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "gpl-lamp", "oil"))
	s.fill()
	s.set("UPDATE library_settings SET refuse_marked = true")
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	if said := s.want(id, "gpl-lamp FAILED, oil INSTALLED"); !strings.Contains(said, "gpl-lamp (GPL") {
		t.Errorf("it says %q", said)
	}
	s.has(id+"-2", "oil 1.0")
	// Allowed again, it comes back with the next start.
	s.set("INSERT INTO library_names (name, accepted) VALUES ('gpl-lamp', true)")
	s.mei.want(200, "POST", clusterPath+"restart", body(id))
	s.fill()
	s.want(id, "gpl-lamp INSTALLED, oil INSTALLED")
	s.mei.want(200, "POST", libraryPath+"uninstall", pypi(id, "gpl-lamp"))
	s.fill()
	s.want(id, "gpl-lamp UNINSTALL_ON_RESTART, oil INSTALLED")

	// What worked stands in for a failed upgrade, and is then forbidden too.
	other := s.mei.cluster("")
	s.mei.want(200, "POST", libraryPath+"install", pypi(other, "lamp==1", "oil"))
	s.fill()
	s.mei.want(200, "POST", libraryPath+"install", pypi(other, "lamp==9"))
	s.fill()
	s.set("INSERT INTO library_names (name, approved) VALUES ('oil', true)")
	s.set("UPDATE library_settings SET only_approved = true")
	s.mei.want(200, "POST", clusterPath+"restart", body(other))
	s.fill()
	if said := s.want(other, "lamp==9 FAILED, oil INSTALLED"); !strings.Contains(said, "approve") {
		t.Errorf("it says %q", said)
	}
	s.has(other+"-2", "oil 1.0")
}

func TestASourceWhosePasswordCantBeRead(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.set("UPDATE library_settings SET url = 'https://mirror.example.com/simple', secret = 'x'")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "lamp"))
	s.fill()
	if said := s.want(id, "lamp FAILED"); !strings.Contains(said, "password") {
		t.Errorf("it says %q", said)
	}
	if len(s.f.asked) != 0 {
		t.Error("the source was asked without its password")
	}
}

func TestAForbiddenUpgrade(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	s.set("UPDATE library_settings SET refuse_marked = true")
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "wick==1", "oil"))
	s.fill()
	s.mei.want(200, "POST", clusterPath+"delete", body(id))
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, "wick==666")) // with another licence
	s.mei.want(200, "POST", clusterPath+"start", body(id))
	s.fill()
	if said := s.want(id, "oil INSTALLED, wick==666 FAILED"); !strings.Contains(said, "wick (GPL-3.0-only)") {
		t.Errorf("it says %q", said)
	}
	s.has(id+"-2", "oil 1.0, wick 1")
}

func environmentOf(s librarySite, id string) string { return id + "-" + s.p.of(id) }

func TestALongListOfLibraries(t *testing.T) {
	t.Parallel()
	s := newLibrarySite(t)
	id := s.mei.cluster("")
	var names []string
	for range 60 {
		names = append(names, strings.ToLower(rand.Text()+rand.Text()+rand.Text()+rand.Text()+rand.Text()+rand.Text()))
	}
	s.mei.want(200, "POST", libraryPath+"install", pypi(id, names...))
	s.fill()
	s.has(id+"-1", strings.Join(slices.Sorted(slices.Values(names)), " 1.0, ")+" 1.0")
}
