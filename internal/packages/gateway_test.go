package packages

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/outbound"
)

// through asks the source at address through a gateway, as uv would.
func through(t *testing.T, networks string, known, hosts []string, address string) (string, error) {
	t.Helper()
	open, err := outbound.ReadNetworks(networks)
	if err != nil {
		t.Fatal(err)
	}
	own, err := NewGateway(known, open)
	if err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(own)
	t.Cleanup(gateway.Close)
	proxy, err := Proxy(strings.TrimPrefix(gateway.URL, "http://"), hosts)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := url.Parse(proxy)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(at)
	transport.TLSClientConfig = trusted.Clone()
	defer transport.CloseIdleConnections()
	r, err := (&http.Client{Transport: transport}).Get(address)
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	text, err := io.ReadAll(r.Body)
	return string(text), err
}

var trusted *tls.Config // knows the certificate of the pretend source

func TestTheGateway(t *testing.T) {
	reached := 0
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		if r.URL.Path == "/elsewhere" {
			http.Redirect(w, r, "https://"+strings.Replace(r.Host, "127.0.0.1", "localhost", 1)+"/", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "a package")
	}))
	defer source.Close()
	trusted = source.Client().Transport.(*http.Transport).TLSClientConfig
	host := strings.TrimPrefix(source.URL, "https://")
	const here = "127.0.0.0/8"
	all := []string{"pypi.org:443", host, "127.0.0.1:1", "localhost" + host[strings.Index(host, ":"):]}

	if got, err := through(t, here, all, []string{"pypi.org:443", host}, source.URL); err != nil || got != "a package" {
		t.Fatalf("the source gives %q, %v", got, err)
	}
	reached = 0
	for what, try := range map[string]func() (string, error){
		"another host":                    func() (string, error) { return through(t, here, all, []string{"pypi.org:443"}, source.URL) },
		"one that only the request names": func() (string, error) { return through(t, here, []string{"pypi.org:443"}, []string{host}, source.URL) },
		"no hosts":                        func() (string, error) { return through(t, here, all, nil, source.URL) },
		"another port":                    func() (string, error) { return through(t, here, all, []string{"127.0.0.1:1"}, source.URL) },
		"a local address":                 func() (string, error) { return through(t, "", all, []string{host}, source.URL) },
		"an unencrypted request":          func() (string, error) { return through(t, here, all, []string{host}, "http://"+host) },
	} {
		if got, err := try(); err == nil && got == "a package" || reached != 0 {
			t.Errorf("%s was reached: %q, %v", what, got, err)
		}
	}
	if got, err := through(t, here, all, []string{host}, source.URL+"/elsewhere"); err == nil || reached != 1 {
		t.Errorf("a source led to another host: %q", got)
	}
}

func TestHostsForTheGateway(t *testing.T) {
	for _, host := range []string{"pypi.org", "pypi.org:443,evil.example:443", "a b:443", "user@pypi.org:443", "https://pypi.org:443", ""} {
		if _, err := Proxy("gateway:3128", []string{host}); err == nil {
			t.Errorf("%q was taken as a host", host)
		}
		if _, err := NewGateway([]string{host}, nil); err == nil {
			t.Errorf("the gateway took %q as a host", host)
		}
	}
}
