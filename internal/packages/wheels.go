package packages

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// wheel is a ready-built file, as uv lists it.
type wheel struct {
	Name   string
	URL    string
	Hashes map[string]string
}

var (
	digits    = regexp.MustCompile(`[0-9]+`)
	manylinux = regexp.MustCompile(`manylinux_([0-9]+)_([0-9]+)_`)
	// The older names for the same.
	older = strings.NewReplacer("manylinux1_", "manylinux_2_5_", "manylinux2010_", "manylinux_2_12_", "manylinux2014_", "manylinux_2_17_")
)

func number(s string) int { n, _ := strconv.Atoi(digits.FindString(s)); return n }

// rank reads the name of a file: name-version(-build)-python-abi-platform.whl. Higher
// is better: made for this very Python, for a newer Python, for a newer system, and
// then the later build. One without machine code comes last, because it is slower.
func (w wheel) rank() []int {
	file := w.Name
	if file == "" {
		file = path.Base(w.URL)
	}
	parts := strings.Split(strings.TrimSuffix(file, ".whl"), "-")
	if len(parts) < 5 {
		return []int{0}
	}
	python, abi, platform := parts[len(parts)-3], parts[len(parts)-2], parts[len(parts)-1]
	own, version, system, build := 1, 0, 0, 0
	switch abi {
	case "none":
	case "abi3":
		own = 2
	default:
		own = 3
	}
	for p := range strings.SplitSeq(python, ".") {
		version = max(version, number(p))
	}
	for _, m := range manylinux.FindAllStringSubmatch(older.Replace(platform), -1) {
		system = max(system, number(m[1])*1000+number(m[2]))
	}
	if platform != "any" {
		system++
	}
	if len(parts) > 5 {
		build = number(parts[2])
	}
	return []int{own, version, system, build}
}

func compareWheels(a, b wheel) int {
	return cmp.Or(slices.Compare(a.rank(), b.rank()), cmp.Compare(a.Hashes["sha256"], b.Hashes["sha256"]))
}
