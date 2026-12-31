package packages

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheServersSide(t *testing.T) {
	s, x, from := shop(t)
	x.add("lamp", "1.0", nil, nil)
	folder, err := os.MkdirTemp("", "dw") // a socket's path has to be short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	c := Client{Socket: filepath.Join(folder, "s")}
	listener, err := net.Listen("unix", c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(listener)
	defer server.Close()
	ctx := context.Background()

	all, err := c.Resolve(ctx, from, []string{"lamp"}, nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("got %v, %v", all, err)
	}
	if list, err := c.Fetch(ctx, from, all); err != nil || len(list) != 1 || list[0].Kind != Unknown {
		t.Errorf("the licences are %v, %v", list, err)
	}
	key, err := c.Give(ctx, from, all, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Folder, "env", "ada", key, "lamp.py")); err != nil {
		t.Error(err)
	}
	if _, err := c.Resolve(ctx, from, []string{"x @ https://example.com/x.whl"}, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("an address gives %v", err)
	}
	if _, err := c.Resolve(ctx, from, []string{"nothing"}, nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "nothing") {
		t.Errorf("a missing package gives %v", err)
	}
	if _, err := c.Give(ctx, from, all, "../sets"); !errors.Is(err, ErrInvalid) {
		t.Errorf("another folder gives %v", err)
	}
	x.add("rug", "1.0", nil, nil)
	rug := s.must(t, from, nil, "rug")
	s.Most = 1
	if _, err := c.Give(ctx, from, rug, "ada"); !errors.Is(err, ErrFull) {
		t.Errorf("a full store gives %v", err)
	}
}
