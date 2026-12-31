package sealed

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func key(t *testing.T, fill byte) *Key {
	t.Helper()
	k, err := Read(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestASecretOpensOnlyWithItsKeyAndPlace(t *testing.T) {
	t.Parallel()
	mine, secret := key(t, 1), []byte("https://hooks.example.com/abc")
	box := mine.Seal("destination 1", secret)
	if bytes.Contains(box, []byte("hooks")) {
		t.Error("the secret can be read")
	}
	if bytes.Equal(box, mine.Seal("destination 1", secret)) {
		t.Error("the same secret looks the same twice")
	}
	if got, err := mine.Open("destination 1", box); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("open = %q, %v", got, err)
	}
	changed := bytes.Clone(box)
	changed[len(changed)-1] ^= 1
	newer := bytes.Clone(box)
	newer[0]++
	for name, open := range map[string]func() ([]byte, error){
		"another key":   func() ([]byte, error) { return key(t, 2).Open("destination 1", box) },
		"another place": func() ([]byte, error) { return mine.Open("destination 2", box) },
		"changed":       func() ([]byte, error) { return mine.Open("destination 1", changed) },
		"newer":         func() ([]byte, error) { return mine.Open("destination 1", newer) },
		"cut":           func() ([]byte, error) { return mine.Open("destination 1", box[:5]) },
		"empty":         func() ([]byte, error) { return mine.Open("destination 1", nil) },
	} {
		if got, err := open(); !errors.Is(err, ErrOpen) || got != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestReadAKey(t *testing.T) {
	t.Parallel()
	if k, err := Read(""); k != nil || err != nil {
		t.Errorf("no key = %v, %v", k, err)
	}
	for _, text := range []string{"hunter2hunter2", base64.StdEncoding.EncodeToString(make([]byte, 16)), strings.Repeat("!", 44)} {
		if _, err := Read(text); err == nil || strings.Contains(err.Error(), text) {
			t.Errorf("%q: %v", text, err)
		}
	}
}
