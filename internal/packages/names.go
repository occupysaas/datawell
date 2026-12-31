// Package packages fetches Python packages for people's code, which has no internet
// itself. It runs as a program of its own, without access to data. The design is
// docs/superpowers/specs/2026-12-31-k3-libraries-design.md.
package packages

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	mostNames  = 200
	longestAsk = 200 // characters in one line
)

// What Python's packaging standards (PEP 508 and 440) allow, without web addresses,
// extra options and conditions. uv would follow an address, so none may get to it.
var (
	name     = `[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?`
	extras   = `(?:\[ *` + name + `(?: *, *` + name + `)* *\])?`
	version  = `(?:===?|~=|!=|<=|>=|<|>) *[A-Za-z0-9](?:[A-Za-z0-9.+!_-]*[A-Za-z0-9])?(?:\.\*)?`
	wellMade = regexp.MustCompile(`^(` + name + `) *(` + extras + `) *((?:` + version + `(?: *, *` + version + `)*)?)$`)
	joins    = regexp.MustCompile(`[-_.]+`)
)

// Want is one package that somebody asked for.
type Want struct {
	Name string // in the form in which names are compared
	Line string // for uv, for example pandas[excel]>=2,<3
}

// Name returns the form in which names are compared: My_Package is my-package.
func Name(s string) string { return strings.ToLower(joins.ReplaceAllString(s, "-")) }

// Read reads what somebody asked for, such as "pandas" or "pandas>=2,<3".
func Read(asked []string) ([]Want, error) {
	if len(asked) > mostNames {
		return nil, fmt.Errorf("a list may have %d packages", mostNames)
	}
	all := make([]Want, 0, len(asked))
	for _, line := range asked {
		line = strings.Trim(line, " ")
		var parts []string
		if len(line) <= longestAsk {
			parts = wellMade.FindStringSubmatch(line)
		}
		if parts == nil {
			return nil, fmt.Errorf("%q isn't a package name with an optional version, such as pandas or pandas>=2,<3. Web addresses, files and options aren't possible", short(line))
		}
		w := Want{Name: Name(parts[1])}
		w.Line = strings.ReplaceAll(w.Name+parts[2]+parts[3], " ", "")
		all = append(all, w)
	}
	// The order doesn't matter, so the same list always looks the same.
	slices.SortFunc(all, func(a, b Want) int { return strings.Compare(a.Line, b.Line) })
	return slices.Compact(all), nil
}

func short(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}
