package notebooks

import (
	"regexp"
	"strings"

	"github.com/occupysaas/datawell/internal/packages"
)

// problem is something that whoever ran a cell can read.
type problem string

func (p problem) Error() string { return string(p) }

// work is what a cell asks for.
type work struct {
	language string   // python or sql
	text     string   // for Python or Spark
	install  []string // packages, instead of a text
}

var magic = regexp.MustCompile(`^\s*%(\w+)[ \t]*`)

// read finds out what to do with a cell. language is the one that the cell has in the
// notebook, and a first line such as %sql can change it.
func read(language, text string) (w work, err error) {
	if language == "FILE" {
		return work{language: "python", text: text}, nil
	}
	found := magic.FindStringSubmatchIndex(text)
	if found == nil {
		switch language {
		case "PYTHON":
			return work{language: "python", text: text}, nil
		case "SQL":
			return work{language: "sql", text: text}, nil
		case "SCALA":
			return w, problem("DataWell doesn't run Scala. Use Python or SQL.")
		}
		return w, problem("DataWell doesn't run R. Use Python or SQL.")
	}
	name, rest := text[found[2]:found[3]], text[found[1]:]
	// As many lines as before, so that errors name the right one.
	above := strings.Repeat("\n", strings.Count(text[:found[1]], "\n"))
	switch name {
	case "python":
		return work{language: "python", text: above + rest}, nil
	case "sql":
		return work{language: "sql", text: above + rest}, nil
	case "pip":
		w.install, err = pip(rest)
		return w, err
	case "scala", "r":
		return w, problem("DataWell doesn't run %" + name + ". Use Python or SQL.")
	case "sh", "run", "fs":
		return w, problem("DataWell doesn't have %" + name + " yet.")
	case "md":
		return w, problem("This cell is text, so there is nothing to run.")
	}
	return w, problem("DataWell doesn't know %" + name + ".")
}

// pip reads a line such as: install pandas "duckdb>=1.2".
func pip(text string) (names []string, err error) {
	line, seen := "", false
	for one := range strings.Lines(text) {
		if one = strings.TrimSpace(one); one == "" || strings.HasPrefix(one, "#") {
			continue
		}
		if seen {
			return nil, problem("%pip has to be alone in its cell. Put the code into the next one.")
		}
		line, seen = one, true
	}
	words := strings.Fields(line)
	if len(words) < 2 || words[0] != "install" {
		return nil, problem("DataWell knows only %pip install, followed by the names of packages.")
	}
	for _, word := range words[1:] {
		if q := word[0]; len(word) > 1 && (q == '"' || q == '\'') && word[len(word)-1] == q {
			word = word[1 : len(word)-1]
		}
		if strings.HasPrefix(word, "-") {
			return nil, problem("%pip install takes no options here, only names of packages.")
		}
		names = append(names, word)
	}
	if _, err := packages.Read(names); err != nil {
		return nil, problem(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
	}
	return names, nil
}

// merge adds packages to those from before. A name that is there already gets what was
// asked for last.
func merge(before, more []string) ([]string, error) {
	fresh, err := packages.Read(more)
	if err != nil {
		return nil, err
	}
	old, err := packages.Read(before)
	if err != nil {
		return nil, err
	}
	names, all := map[string]bool{}, []string{}
	for _, w := range fresh {
		names[w.Name] = true
		all = append(all, w.Line)
	}
	for _, w := range old {
		if !names[w.Name] {
			all = append(all, w.Line)
		}
	}
	return all, nil
}
