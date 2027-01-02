package notebooks

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// What Python was given and mustn't show by accident: the keys for tables, and secrets.
// It finds all of them at once in a stream of text, in time that grows only with the
// text, however many there are and however often they nearly match.

const (
	blacked    = "██████"
	leastRunes = 4       // shorter ones would make results unreadable
	mostHidden = 3 << 20 // bytes of everything that one Python looks for, except for its first secret
	mostPiece  = 1 << 10 // bytes that are looked for at once, so that little is held back
)

// words is an automaton as Aho and Corasick describe it. After each byte, it is at the
// longest piece of text so far that some word begins with.
type words []node

type node struct {
	child, next int32 // the first one below, and the next one beside it
	back        int32 // the longest end of this piece that another word begins with
	depth       int32 // how long this piece is
	ends        int32 // how long the longest word is that ends here, or 0
	letter      byte
}

func newWords(all []string) words {
	most := 1
	for _, word := range all {
		most += len(word)
	}
	w := make(words, 1, most) // at once, because growing would take several times as much
	for _, word := range all {
		at := int32(0)
		for i := range len(word) {
			to := w.below(at, word[i])
			if to == 0 {
				to = int32(len(w))
				w = append(w, node{next: w[at].child, depth: w[at].depth + 1, letter: word[i]})
				w[at].child = to
			}
			at = to
		}
		w[at].ends = w[at].depth
	}
	// One length after the other, because each needs the shorter ones.
	line := make([]int32, 1, len(w))
	for i := 0; i < len(line); i++ {
		at := line[i]
		for to := w[at].child; to != 0; to = w[to].next {
			if at != 0 {
				w[to].back = w.step(w[at].back, w[to].letter)
			}
			if w[to].ends == 0 {
				w[to].ends = w[w[to].back].ends
			}
			line = append(line, to)
		}
	}
	return w
}

func (w words) below(at int32, letter byte) int32 {
	for to := w[at].child; to != 0; to = w[to].next {
		if w[to].letter == letter {
			return to
		}
	}
	return 0
}

func (w words) step(at int32, letter byte) int32 {
	for {
		if to := w.below(at, letter); to != 0 || at == 0 {
			return to
		}
		at = w[at].back
	}
}

// grow adds words to those that there are. Each group has at least twice as many steps as
// the next one, so a word is built into a new group only a few times, however many come.
func grow(groups []group, fresh []string) []group {
	if len(fresh) == 0 {
		return groups
	}
	groups = slices.Clone(groups) // others may still read the old list
	size := 0
	for _, word := range fresh {
		size += len(word)
	}
	for last := len(groups) - 1; last >= 0 && groups[last].size < 2*size; last-- {
		fresh, size = append(fresh, groups[last].all...), size+groups[last].size
		groups = groups[:last]
	}
	return append(groups, group{newWords(fresh), fresh, size})
}

type group struct {
	words words
	all   []string
	size  int // bytes in all
}

// span is a part of the text to black out, counted from the beginning of the text. begun
// means that its blocks were shown already.
type span struct {
	from, to int
	begun    bool
}

// blackout takes text in pieces, and holds back what may be the beginning of a word.
type blackout struct {
	groups []group
	at     []int32 // in each group
	from   int     // where held begins
	held   []byte
	spans  []span // that end in held, in order, and none touches another
	black  int    // where the last blocks that were shown end, or 0
}

// look changes the words that it looks for, also in what it holds back.
func (b *blackout) look(groups []group) {
	if slices.EqualFunc(b.groups, groups, func(x, y group) bool { return &x.words[0] == &y.words[0] }) {
		return
	}
	before, held := b.spans, b.held
	b.groups, b.at, b.held, b.spans = groups, make([]int32, len(groups)), nil, nil
	b.read(string(held))
	all := append(before, b.spans...)
	slices.SortStableFunc(all, func(x, y span) int { return cmp.Compare(x.from, y.from) })
	b.spans = nil
	for _, one := range all {
		if last := len(b.spans) - 1; last >= 0 && one.from <= b.spans[last].to {
			b.spans[last].to = max(b.spans[last].to, one.to)
			b.spans[last].begun = b.spans[last].begun || one.begun
		} else {
			b.spans = append(b.spans, one)
		}
	}
}

func (b *blackout) read(text string) {
	for i := range len(text) {
		b.held = append(b.held, text[i])
		size := int32(0)
		for g, one := range b.groups {
			b.at[g] = one.words.step(b.at[g], text[i])
			size = max(size, one.words[b.at[g]].ends)
		}
		if size > 0 {
			to := b.from + len(b.held)
			found := span{from: to - int(size), to: to}
			for last := len(b.spans) - 1; last >= 0 && b.spans[last].to >= found.from; last-- {
				found.from, found.begun = min(found.from, b.spans[last].from), b.spans[last].begun
				b.spans = b.spans[:last]
			}
			if b.black > 0 && found.from == b.black { // one long secret comes in several pieces
				found.begun = true
			}
			b.spans = append(b.spans, found)
		}
	}
}

// take returns what may be shown now.
func (b *blackout) take(text string) string {
	b.read(text)
	hold := int32(0)
	for g, one := range b.groups {
		at := b.at[g]
		for at != 0 && one.words[at].child == 0 { // this word is complete, so only a later one can go on
			at = one.words[at].back
		}
		hold = max(hold, one.words[at].depth)
	}
	return b.show(len(b.held) - int(hold))
}

// rest returns what was held back, because nothing more comes.
func (b *blackout) rest() string {
	clear(b.at)
	return b.show(len(b.held))
}

// show lets the first bytes go. What stays isn't copied, because many small pieces can come
// while much is held back.
func (b *blackout) show(size int) string {
	if size == 0 {
		return ""
	}
	var out strings.Builder
	at, until, gone := b.from, b.from+size, 0
	for i := range b.spans {
		one := &b.spans[i]
		if one.from >= until {
			break
		}
		if !one.begun {
			out.Write(b.held[at-b.from : one.from-b.from])
			out.WriteString(blacked)
			one.begun = true
		}
		at = min(one.to, until)
		if b.black = at; one.to > until {
			break
		}
		gone++
	}
	out.Write(b.held[at-b.from : size])
	b.from, b.held, b.spans = until, b.held[size:], b.spans[gone:]
	return out.String()
}

// disguises lists how a secret can turn up without anyone wanting to hide it: as it is,
// each of its lines, and as Base64, in an address, in JSON, in HTML, and as Python writes
// text and bytes.
func disguises(value []byte) []string {
	if utf8.RuneCount(value) < leastRunes {
		return nil
	}
	var all []string
	known := map[string]bool{}
	add := func(s string) {
		if utf8.RuneCountInString(s) < leastRunes {
			return
		}
		for _, piece := range pieces(s) {
			if !known[piece] {
				known[piece] = true
				all = append(all, piece)
			}
		}
	}
	html := func(quote, apostrophe string) *strings.Replacer {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, quote, "'", apostrophe)
	}
	web := strings.NewReplacer("+", "-", "/", "_")
	// Often a file ends with a new line that its user then takes away.
	forms := [][]byte{bytes.TrimSpace(value), value}
	large := len(value) > 4<<10
	if large && utf8.RuneCount(forms[0]) >= leastRunes { // the forms of both are nearly the same, and take much room
		forms = forms[:1]
	}
	for _, v := range forms {
		if utf8.RuneCount(v) < leastRunes {
			continue
		}
		both := func(s string) { add(s); add(web.Replace(s)) }
		if !large {
			whole := base64.StdEncoding.EncodeToString(v)
			both(whole)
			both(strings.TrimRight(whole, "="))
		}
		// Inside something longer, such as a name and a password together, it begins at
		// another place. The signs at both ends then belong to its neighbours too.
		for shift := range 3 {
			text := base64.StdEncoding.EncodeToString(append(make([]byte, shift), v...))
			both(text[(8*shift+5)/6 : 8*(shift+len(v))/6])
		}
		add(hex.EncodeToString(v)) // as a table shows bytes
		add(inPython(string(v), true))
		if !utf8.Valid(v) {
			continue
		}
		text := string(v)
		add(text)
		add(inPython(text, false))
		add(inJSON(text, false))
		add(inJSON(text, true))
		if large { // nobody has an address of this length, and HTML mostly shows its lines as they are
			continue
		}
		address := url.QueryEscape(text)
		add(address)
		address = strings.ReplaceAll(address, "+", "%20")
		add(address)
		add(strings.ReplaceAll(address, "%2F", "/"))
		add(html(`"`, "'").Replace(text))
		add(html("&quot;", "&#x27;").Replace(text))
		add(html("&#34;", "&#39;").Replace(text))
	}
	if utf8.Valid(value) {
		for line := range strings.Lines(string(value)) {
			add(strings.TrimSpace(line))
		}
	}
	return all
}

// pieces cuts what is long, between characters. The last one begins earlier instead of
// being short, so that it isn't found where it means nothing.
func pieces(s string) (all []string) {
	for len(s) > mostPiece {
		size := mostPiece
		for !utf8.RuneStart(s[size]) {
			size--
		}
		all = append(all, s[:size])
		if len(s)-size < mostPiece {
			from := len(s) - mostPiece
			for !utf8.RuneStart(s[from]) {
				from++
			}
			return append(all, s[from:])
		}
		s = s[size:]
	}
	return append(all, s)
}

// inPython writes text or bytes as Python's repr does, without the quotes around them.
func inPython(text string, plain bool) string {
	var out strings.Builder
	both := strings.Contains(text, "'") && strings.Contains(text, `"`)
	for i, r := range text {
		switch {
		case r == '\\' || r == '\'' && both:
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r < 0x20 || r == 0x7F:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x7F || !plain && unicode.In(r, unicode.PrintRanges...):
			out.WriteRune(r)
		case plain:
			_, size := utf8.DecodeRuneInString(text[i:])
			for _, b := range []byte(text[i : i+size]) {
				fmt.Fprintf(&out, `\x%02x`, b)
			}
		case r < 0x100:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	return out.String()
}

// inJSON writes text as it stands between quotes in JSON, with only ASCII if plain is set.
func inJSON(text string, plain bool) string {
	var out strings.Builder
	for _, r := range text {
		switch {
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\b':
			out.WriteString(`\b`)
		case r == '\f':
			out.WriteString(`\f`)
		case r > 0xFFFF && plain:
			a, b := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, a, b)
		case r < 0x20 || r > 0x7E && plain:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}
