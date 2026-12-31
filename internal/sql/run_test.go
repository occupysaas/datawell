package sql

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWriter(t *testing.T) {
	w := writer{}
	odd := "\x00\x1f\"\\\n<é\u2028\U0001F600"
	for range 3 {
		if err := w.add([]*string{&odd, nil}); err != nil {
			t.Fatal(err)
		}
	}
	data := append(w.chunks[0].data, ']')
	var got [][]*string
	if err := json.Unmarshal(data, &got); err != nil || len(got) != 3 || *got[2][0] != odd || got[2][1] != nil {
		t.Errorf("%s gives %v, %v", data, got, err)
	}
	if int64(len(data)) < w.bytes-20 || int64(len(data)) > w.bytes {
		t.Errorf("%d bytes were counted as %d", len(data), w.bytes)
	}
	// Such a text gets six times as long.
	long := strings.Repeat("\x01", mostBytes/5)
	if err := w.add([]*string{&long}); !errors.Is(err, errLarge) || cap(w.chunks[0].data) > 1<<20 {
		t.Errorf("gives %v", err)
	}
}
