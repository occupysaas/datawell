package notebooks

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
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
		if last := len(parts) - 1; last >= 0 && from <= parts[last].to {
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
		b.look(grow(grow(nil, all[:2]), all[2:])) // in one group or two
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
	b.look(grow(nil, []string{"xabcdefgh"}))
	out := b.take("1 xabcd")
	b.look(grow(nil, []string{"xabcdefgh", "cdef"}))
	out += b.take("efg") + b.take("h 2 xab")
	b.look(grow(nil, []string{"q"}))
	if out += b.take(" 3") + b.rest(); out != "1 "+blacked+" 2 xab 3" {
		t.Errorf("%q", out)
	}
}

func TestDisguises(t *testing.T) {
	t.Parallel()
	hidden := func(secret, text string) bool {
		var b blackout
		b.look(grow(nil, disguises([]byte(secret))))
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
			b.look(grow(nil, disguises([]byte(secret))))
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
	for _, secret := range []string{" abc", "abc\n", "a\n\n "} {
		if !hidden(secret, secret) {
			t.Errorf("%q shows as it is", secret)
		}
	}
	for _, secret := range []string{"abc", "a\n ", "", "öäü"} {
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

// The first parts of a text that goes on for long are shown once, and nothing is looked at
// again for each new piece.
func TestManySmallPieces(t *testing.T) { // alone, because it counts allocations
	text := strings.Repeat("abcd ", 20_000)
	var b blackout
	b.look(grow(nil, []string{"abcd", text + "X"}))
	for i := range len(text) {
		if got := b.take(text[i : i+1]); got != "" {
			t.Fatalf("%q shows after %d", got, i)
		}
	}
	if len(b.spans) != 20_000 || cap(b.spans) > 40_000 {
		t.Errorf("%d spans, room for %d", len(b.spans), cap(b.spans))
	}
	if got := testing.AllocsPerRun(100, func() { b.show(0) }); got != 0 {
		t.Errorf("waiting takes %v allocations", got)
	}
	if got := b.take("Y") + b.rest(); got != strings.Repeat(blacked+" ", 20_000)+"Y" {
		t.Errorf("%d bytes", len(got))
	}
}

// However many secrets come one by one, what is built for them stays in proportion.
func TestGrowing(t *testing.T) {
	t.Parallel()
	var groups []group
	built, size := 0, 0
	add := func(word string) {
		groups = grow(groups, []string{word})
		built, size = built+groups[len(groups)-1].size, size+len(word)
	}
	add(strings.Repeat("large", 50_000))
	for i := range 5000 {
		add(fmt.Sprintf("word%06d", i))
	}
	if built > 20*size || len(groups) > 20 {
		t.Errorf("built %d bytes for %d, in %d groups", built, size, len(groups))
	}
	var b blackout
	b.look(groups)
	for _, word := range []string{"word000000", "word004999", "word002345", strings.Repeat("large", 50_000)} {
		if got := b.take(" "+word) + b.rest(); got != " "+blacked {
			t.Errorf("%.20q shows", word)
		}
	}
}

// A long one shows as one block, wherever it is cut, and little of it is ever held back.
func TestLongSecrets(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewPCG(3, 4))
	var long strings.Builder
	for long.Len() < 20_000 {
		long.WriteString(string([]rune("aö漢😀'\\")[random.IntN(6)]))
	}
	plain := []byte("x" + long.String() + "x\n")
	binary := append([]byte("\xff\xfe\xfd"), strings.Repeat(" ", 5000)...)
	for name, one := range map[string]struct {
		secret []byte
		text   string
	}{
		"text": {plain, strings.TrimSpace(string(plain))}, "JSON": {plain, inJSON(strings.TrimSpace(string(plain)), true)},
		"Python": {plain, inPython(strings.TrimSpace(string(plain)), false)}, "bytes": {plain, inPython(strings.TrimSpace(string(plain)), true)},
		"padded bytes": {binary, inPython(string(binary), true)}, "padded hex": {binary, hex.EncodeToString(binary)},
	} {
		var b blackout
		b.look(grow(nil, disguises(one.secret)))
		got, most := "", 0
		for rest := "before " + one.text + "|after"; rest != ""; {
			size := min(len(rest), 1+random.IntN(3000))
			for size < len(rest) && !utf8.RuneStart(rest[size]) {
				size++
			}
			got += storable(b.take(rest[:size]))
			most = max(most, len(b.held))
			rest = rest[size:]
		}
		if got += storable(b.rest()); got != "before "+blacked+"|after" {
			t.Errorf("%s: %.200q", name, got)
		}
		if most > mostPiece {
			t.Errorf("%s: %d bytes were held back", name, most)
		}
	}
}
