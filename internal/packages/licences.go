package packages

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Kind says roughly what a licence asks for. It isn't legal advice.
type Kind string

const (
	Open       Kind = "open"       // free to use, also in products that are sold
	Shared     Kind = "shared"     // so is this, but changes to the package itself have to be published
	Copyleft   Kind = "copyleft"   // whoever passes it on may have to publish their own code
	Restricted Kind = "restricted" // not open source
	Unknown    Kind = "unknown"    // not stated in a form that a program can read
)

// Marked says whether people should look at the licence before they rely on it.
func (k Kind) Marked() bool { return k != Open && k != Shared }

// Licence is what the author of a package states.
type Licence struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Licence string `json:"licence"` // as it was stated, or empty
	Kind    Kind   `json:"kind"`
}

// From the least to the most that somebody has to look at.
var order = []Kind{Open, Shared, Unknown, Copyleft, Restricted}

func worse(a, b Kind) Kind  { return order[max(slices.Index(order, a), slices.Index(order, b))] }
func better(a, b Kind) Kind { return order[min(slices.Index(order, a), slices.Index(order, b))] }

// By SPDX's names, in small letters.
var known = func() map[string]Kind {
	all := map[string]Kind{}
	for kind, names := range map[Kind]string{
		Open:     "0bsd apache-1.1 apache-2.0 blueoak-1.0.0 bsd-1-clause bsd-2-clause bsd-3-clause bsd-3-clause-clear bsd-4-clause bsl-1.0 cc0-1.0 cnri-python hpnd isc mit mit-0 mit-cmu ncsa openssl pddl-1.0 postgresql psf-2.0 python-2.0 python-2.0.1 unicode-3.0 unicode-dfs-2016 unlicense upl-1.0 w3c x11 zlib zpl-2.1",
		Shared:   "artistic-2.0 cddl-1.0 cddl-1.1 epl-1.0 epl-2.0 mpl-1.1 mpl-2.0 ms-pl",
		Copyleft: "cecill-2.1 cc-by-sa-4.0 eupl-1.1 eupl-1.2 osl-3.0 sleepycat",
	} {
		for name := range strings.FieldsSeq(names) {
			all[name] = kind
		}
	}
	return all
}()

func kindOf(name string) Kind {
	name = strings.TrimSuffix(strings.ToLower(name), "+")
	switch {
	case known[name] != "":
		return known[name]
	case slices.Contains([]string{"lgpl-2.0", "lgpl-2.1", "lgpl-3.0"}, strings.TrimSuffix(strings.TrimSuffix(name, "-only"), "-or-later")):
		return Shared
	case strings.HasPrefix(name, "gpl-"), strings.HasPrefix(name, "agpl-"):
		return Copyleft
	case strings.HasPrefix(name, "sspl-"), strings.HasPrefix(name, "busl-"), strings.HasPrefix(name, "elastic-"), strings.HasPrefix(name, "polyform-"),
		strings.HasPrefix(name, "cc-by-nc"), strings.HasPrefix(name, "licenseref-") && strings.Contains(name, "proprietary"):
		return Restricted
	}
	return Unknown
}

// expression reads SPDX's form, such as "MIT OR (Apache-2.0 AND BSD-3-Clause)".
// Whoever uses the package may choose at OR, and has to keep to both at AND.
func expression(text string) Kind {
	words := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(text))
	at, depth := 0, 0
	next := func() string {
		if at < len(words) {
			return strings.ToUpper(words[at])
		}
		return ""
	}
	var either func() (Kind, bool)
	one := func() (Kind, bool) {
		word := next()
		at++
		switch word {
		case "", ")", "AND", "OR", "WITH":
			return Unknown, false
		case "(":
			if depth++; depth > 20 {
				return Unknown, false
			}
			kind, ok := either()
			depth--
			ok = ok && next() == ")"
			at++
			return kind, ok
		}
		kind := kindOf(word)
		if next() == "WITH" {
			at++
			// It allows any use of what a compiler puts into programs.
			if slices.Contains([]string{"GPL-3.0", "GPL-3.0+", "GPL-3.0-ONLY", "GPL-3.0-OR-LATER"}, word) && next() == "GCC-EXCEPTION-3.1" {
				kind = Open
			}
			at++
		}
		return kind, true
	}
	both := func() (Kind, bool) {
		kind, ok := one()
		for ok && next() == "AND" {
			at++
			var more Kind
			more, ok = one()
			kind = worse(kind, more)
		}
		return kind, ok
	}
	either = func() (Kind, bool) {
		kind, ok := both()
		for ok && next() == "OR" {
			at++
			var more Kind
			more, ok = both()
			kind = better(kind, more)
		}
		return kind, ok
	}
	if kind, ok := either(); ok && at == len(words) {
		return kind
	}
	return Unknown
}

// The older form has fixed texts. Those that leave the version open, such as "BSD
// License", still say enough.
func classifier(text string) Kind {
	last := text[strings.LastIndex(text, "::")+2:]
	last = strings.ToLower(strings.TrimSpace(last))
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(last, w) })
	}
	switch {
	case has("proprietary", "other/proprietary", "free for non-commercial", "freeware", "free for home use", "free for educational use"):
		return Restricted
	case has("lesser general public", "library or lesser", "mozilla public", "eclipse public", "common development and distribution"):
		return Shared
	case has("general public license", "affero", "sleepycat", "european union public"):
		return Copyleft
	case has("mit license", "mit no attribution", "bsd license", "apache software", "python software foundation", "isc license", "zlib", "the unlicense", "public domain", "boost software", "cc0", "zope public", "historical permission", "universal permissive", "academic free", "w3c license", "postgresql"):
		return Open
	}
	return Unknown
}

const (
	longestLicence = 200
	longestHeader  = 1 << 20
)

var (
	goesOn    = regexp.MustCompile(`\n[ \t]+`)
	fieldName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
)

// licence reads what the metadata of a package states.
func licence(metadata io.Reader) (l Licence) {
	l.Kind = Unknown
	var classifiers []string
	var free string
	text, err := io.ReadAll(io.LimitReader(metadata, longestHeader+1))
	if err != nil {
		return l
	}
	// Then the description, where an author may write anything.
	head, _, ended := strings.Cut(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n\n")
	if !ended && len(text) > longestHeader {
		return l
	}
	// A line that begins with a space goes on with the one before.
	head = goesOn.ReplaceAllString(strings.TrimRight(head, "\n"), " ")
	if strings.HasPrefix(head, "\n") {
		return l
	}
	stated := 0
	for line := range strings.SplitSeq(head, "\n") {
		field, value, ok := strings.Cut(line, ":")
		if !ok || !fieldName.MatchString(field) { // what else is wrong with it?
			return Licence{Kind: Unknown}
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(field) {
		case "name":
			l.Name = Name(value)
		case "license-expression":
			l.Licence = value
			stated++
		case "license":
			free = value
		case "classifier":
			if strings.HasPrefix(value, "License ::") {
				classifiers = append(classifiers, value)
			}
		}
	}
	switch {
	case stated > 1: // which one counts?
	case l.Licence != "":
		l.Kind = expression(l.Licence)
	default:
		// Several mean that all apply, as nothing says that one may choose.
		var names []string
		for _, c := range classifiers {
			name := strings.TrimSpace(c[strings.LastIndex(c, "::")+2:])
			if name == "OSI Approved" { // says nothing by itself
				continue
			}
			if names = append(names, name); len(names) == 1 {
				l.Kind = classifier(c)
			} else {
				l.Kind = worse(l.Kind, classifier(c))
			}
		}
		l.Licence = strings.Join(names, ", ")
		if names == nil && free != "" && !strings.EqualFold(free, "unknown") {
			l.Licence, l.Kind = free, expression(free)
		}
	}
	if r := []rune(l.Licence); len(r) > longestLicence {
		l.Licence = string(r[:longestLicence]) + "…"
	}
	// Copies, because a part keeps the whole text in memory.
	l.Name, l.Licence = strings.Clone(l.Name), strings.Clone(l.Licence)
	return l
}

// licences reads them for all packages of a finished set.
func licences(ctx context.Context, set string, all []Package) ([]Licence, error) {
	// Only what was asked for is kept, whatever else the files name.
	found := make(map[string]Licence, len(all))
	for _, p := range all {
		found[p.Name] = Licence{}
	}
	files, err := filepath.Glob(filepath.Join(set, "*.dist-info", "METADATA"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		l := licence(file)
		file.Close()
		before, asked := found[l.Name]
		switch {
		case !asked:
		case before.Kind != "": // a second one of the same name: which counts?
			found[l.Name] = Licence{Kind: Unknown}
		default:
			found[l.Name] = l
		}
	}
	list := make([]Licence, 0, len(all))
	for _, p := range all {
		l := found[p.Name]
		if l.Kind == "" {
			l.Kind = Unknown
		}
		l.Name, l.Version = p.Name, p.Version
		list = append(list, l)
	}
	return list, nil
}
