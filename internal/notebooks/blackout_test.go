package notebooks

import (
	"encoding/base64"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
)

// slow does the same in the plainest way, to compare with.
func slow(text string, all []string) string {
	hide := make([]int, len(text)) // for each byte, which block it belongs to
	type part struct{ from, to int }
	var parts []part
	for from := range len(text) {
		longest := 0
		for _, word := range all {
			if strings.HasPrefix(text[from:], word) {
				longest = max(longest, len(word))
			}
		}
		if longest == 0 {
			continue
		}
		if last := len(parts) - 1; last >= 0 && from < parts[last].to {
			parts[last].to = max(parts[last].to, from+longest)
		} else {
			parts = append(parts, part{from, from + longest})
		}
	}
	for i, p := range parts {
		for at := p.from; at < p.to; at++ {
			hide[at] = i + 1
		}
	}
	out, last := "", 0
	for at := range len(text) {
		switch {
		case hide[at] == 0:
			out += text[at : at+1]
		case hide[at] != last:
			out += blacked
		}
		last = hide[at]
	}
	return out
}

func TestBlackingOutAnyText(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewPCG(1, 2))
	word := func(most int) string {
		out := make([]byte, 1+random.IntN(most))
		for i := range out {
			out[i] = "ab"[random.IntN(2)]
		}
		return string(out)
	}
	for range 20_000 {
		all := []string{word(6), word(6), word(3)}
		text := word(40)
		var b blackout
		got, more := "", []string{all[0], all[1], all[2]}
		b.look(newWords(all))
		for rest := text; rest != ""; {
			size := 1 + random.IntN(len(rest))
			got += b.take(rest[:size])
			rest = rest[size:]
		}
		if got += b.rest(); got != slow(text, more) {
			t.Fatalf("%q without %q is %q, not %q", text, all, got, slow(text, more))
		}
	}
}

// A secret can come while text that was held back still waits.
func TestBlackingOutANewWord(t *testing.T) {
	t.Parallel()
	var b blackout
	b.look(newWords([]string{"xabcdefgh"}))
	out := b.take("1 xabcd")
	b.look(newWords([]string{"xabcdefgh", "cdef"}))
	out += b.take("efg") + b.take("h 2 xab")
	b.look(newWords([]string{"q"}))
	if out += b.take(" 3") + b.rest(); out != "1 "+blacked+" 2 xab 3" {
		t.Errorf("%q", out)
	}
}

func TestDisguises(t *testing.T) {
	t.Parallel()
	hidden := func(secret, text string) bool {
		var b blackout
		b.look(newWords(disguises([]byte(secret))))
		return !strings.Contains(b.take("before "+text+" after")+b.rest(), text)
	}
	for _, secret := range []string{"hunter22", `p&ss/w "ö<'d\ 😀`, "a+b=c?d~e.f"} {
		for name, text := range map[string]string{
			"as it is": secret, "base64": base64.StdEncoding.EncodeToString([]byte(secret)),
			"base64 in an address": base64.RawURLEncoding.EncodeToString([]byte(secret)),
			"a query":              url.QueryEscape(secret),
			"JSON":                 inJSON(secret, false), "JSON in ASCII": inJSON(secret, true),
		} {
			if !hidden(secret, text) {
				t.Errorf("%q shows up as %s: %s", secret, name, text)
			}
		}
		// With a name before it, as in basic authentication. A sign at each end may stay.
		for _, name := range []string{"a:", "ab:", "abc:"} {
			text := base64.StdEncoding.EncodeToString([]byte(name + secret))
			var b blackout
			b.look(newWords(disguises([]byte(secret))))
			if out := b.take(text) + b.rest(); !strings.Contains(out, blacked) || len(strings.ReplaceAll(out, blacked, "")) > 10 {
				t.Errorf("%q after %q shows up as %s", secret, name, out)
			}
		}
	}
	for secret, text := range map[string]string{
		"-----BEGIN KEY-----\nMIIabcdef\r\nxyz\n-----END KEY-----\n": "MIIabcdef", // a line alone
		"trailing\n": "trailing",
	} {
		if !hidden(secret, text) {
			t.Errorf("%q shows %q", secret, text)
		}
	}
	for _, secret := range []string{"abc", "a\n\n ", "", "  ab  "} {
		if got := disguises([]byte(secret)); len(got) != 0 {
			t.Errorf("%q hides %q", secret, got)
		}
	}
	if got := disguises([]byte("\xff\xfe\xfd\xfc\xfb")); len(got) == 0 {
		t.Error("bytes that aren't text aren't hidden as Base64")
	}
}

// However often the largest secret nearly matches, the work only grows with the text.
func TestBlackingOutTakesStepsNotSquares(t *testing.T) {
	t.Parallel()
	w := newWords([]string{strings.Repeat("a", 128<<10) + "b"})
	steps, at := 0, int32(0)
	text := strings.Repeat(strings.Repeat("a", 100<<10)+"c", 5)
	for i := range len(text) {
		for w.below(at, text[i]) == 0 && at != 0 {
			at = w[at].back
			steps++
		}
		at = w.below(at, text[i])
		steps++
	}
	if steps > 2*len(text)+2 {
		t.Errorf("%d steps for %d bytes", steps, len(text))
	}
}
