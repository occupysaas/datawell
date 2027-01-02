package notebooks

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// What Python was given and mustn't show by accident: the keys for tables, and secrets.
// It finds all of them at once in a stream of text, in time that grows only with the
// text, however many there are and however often they nearly match.

const (
	blacked    = "██████"
	leastRunes = 4       // shorter ones would make results unreadable
	mostHidden = 2 << 20 // bytes of everything that one Python looks for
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

// span is a part of the text to black out. begun means that its blocks were shown already.
type span struct {
	from, to int
	begun    bool
}

// blackout takes text in pieces, and holds back what may be the beginning of a word.
type blackout struct {
	words words
	at    int32
	held  []byte
	spans []span // of held, in order, and none overlaps another
}

// look changes the words that it looks for, also in what it holds back.
func (b *blackout) look(w words) {
	if b.words != nil && &b.words[0] == &w[0] {
		return
	}
	before, held := b.spans, b.held
	b.words, b.at, b.held, b.spans = w, 0, nil, nil
	b.read(string(held))
	all := append(before, b.spans...)
	slices.SortStableFunc(all, func(x, y span) int { return cmp.Compare(x.from, y.from) })
	b.spans = nil
	for _, one := range all {
		if last := len(b.spans) - 1; last >= 0 && one.from < b.spans[last].to {
			b.spans[last].to = max(b.spans[last].to, one.to)
			b.spans[last].begun = b.spans[last].begun || one.begun
		} else {
			b.spans = append(b.spans, one)
		}
	}
}

func (b *blackout) read(text string) {
	w := b.words
	for i := range len(text) {
		b.at = w.step(b.at, text[i])
		b.held = append(b.held, text[i])
		if size := int(w[b.at].ends); size > 0 {
			new := span{from: len(b.held) - size, to: len(b.held)}
			for last := len(b.spans) - 1; last >= 0 && b.spans[last].to > new.from; last-- {
				new.from, new.begun = min(new.from, b.spans[last].from), b.spans[last].begun
				b.spans = b.spans[:last]
			}
			b.spans = append(b.spans, new)
		}
	}
}

// take returns what may be shown now.
func (b *blackout) take(text string) string {
	b.read(text)
	w, at := b.words, b.at
	for at != 0 && w[at].child == 0 { // this word is complete, so only a later one can go on
		at = w[at].back
	}
	return b.show(len(b.held) - int(w[at].depth))
}

// rest returns what was held back, because nothing more comes.
func (b *blackout) rest() string {
	b.at = 0
	return b.show(len(b.held))
}

func (b *blackout) show(until int) string {
	var out strings.Builder
	at, left := 0, b.spans[:0:0]
	for _, one := range b.spans {
		if one.from >= until {
			left = append(left, span{one.from - until, one.to - until, one.begun})
			continue
		}
		out.Write(b.held[at:one.from])
		if !one.begun {
			out.WriteString(blacked)
		}
		if at = min(one.to, until); one.to > until {
			left = append(left, span{0, one.to - until, true})
		}
	}
	out.Write(b.held[at:until])
	b.held, b.spans = slices.Delete(b.held, 0, until), left
	return out.String()
}

// disguises lists how a secret can turn up without anyone wanting to hide it: as it is,
// each of its lines, and as Base64, in an address, in JSON and in HTML.
func disguises(value []byte) []string {
	var all []string
	add := func(s string, least int) {
		if utf8.RuneCountInString(s) >= least && !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	trimmed := []byte(strings.TrimSpace(string(value)))
	if utf8.RuneCount(trimmed) < leastRunes {
		return nil
	}
	for _, v := range [][]byte{value, trimmed} {
		whole := base64.StdEncoding.EncodeToString(v)
		forms := []string{whole, strings.TrimRight(whole, "=")}
		// Inside something longer, such as a name and a password together, it begins at
		// another place. The signs at both ends then belong to its neighbours too.
		for shift := range 3 {
			text := base64.StdEncoding.EncodeToString(append(make([]byte, shift), v...))
			forms = append(forms, text[(8*shift+5)/6:8*(shift+len(v))/6])
		}
		for _, form := range forms {
			add(form, 6)
			add(strings.NewReplacer("+", "-", "/", "_").Replace(form), 6)
		}
		if !utf8.Valid(v) {
			continue
		}
		text := string(v)
		add(text, leastRunes)
		add(inJSON(text, false), leastRunes)
		add(inJSON(text, true), leastRunes)
		address := url.QueryEscape(text)
		add(address, leastRunes)
		address = strings.ReplaceAll(address, "+", "%20")
		add(address, leastRunes)
		add(strings.ReplaceAll(address, "%2F", "/"), leastRunes)
		add(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text), leastRunes)
		add(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;").Replace(text), leastRunes)
		add(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;").Replace(text), leastRunes)
	}
	if utf8.Valid(value) {
		known := map[string]bool{}
		for line := range strings.Lines(string(value)) {
			line = strings.TrimSpace(line)
			if utf8.RuneCountInString(line) >= leastRunes && !known[line] {
				known[line] = true
				all = append(all, line)
			}
		}
	}
	return all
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
