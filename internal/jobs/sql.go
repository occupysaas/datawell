package jobs

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/notebooks"
	"github.com/occupysaas/datawell/internal/spark"
	"github.com/occupysaas/datawell/internal/sql"
)

var dollar = regexp.MustCompile(`^\$[a-zA-Z]*\$`)

func inWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c|32 >= 'a' && c|32 <= 'z'
}

// statements splits a file at the semicolons that end one.
func statements(source string) []string {
	var parts []string
	start, depth := 0, 0
	code := false
	emit := func(end int) {
		if code {
			parts = append(parts, strings.TrimSpace(source[start:end]))
		}
		start = end + 1
		code = false
	}
	for i := 0; i < len(source); i++ {
		tail := source[i:]
		switch {
		case strings.HasPrefix(tail, "/*"):
			depth++
			i++
		case depth > 0:
			if strings.HasPrefix(tail, "*/") {
				depth--
				i++
			}
		case strings.HasPrefix(tail, "--"):
			// As in Spark, a backslash at the end of a line goes on with the comment.
			for i < len(source) && source[i] != '\r' && (source[i] != '\n' || source[i-1] == '\\') {
				i++
			}
		case source[i] == ';':
			emit(i)
		case strings.ContainsRune(" \r\n\t", rune(source[i])):
		default:
			code = true
			q := source[i]
			if q == '$' {
				if tag := dollar.FindString(tail); tag != "" {
					n := strings.Index(tail[len(tag):], tag)
					if n < 0 {
						i = len(source)
					} else {
						i += 2*len(tag) + n - 1
					}
				}
			} else if q == '\'' || q == '"' || q == '`' {
				// In `names` and in r'raw text', a backslash is only a backslash.
				raw := q == '`' || i > 0 && (source[i-1]|32) == 'r' && (i < 2 || !inWord(source[i-2]))
				for i++; i < len(source); i++ {
					if source[i] == '\\' && !raw {
						i++
					} else if source[i] == q {
						if i+1 < len(source) && source[i+1] == q {
							i++
							continue
						}
						break
					}
				}
			}
		}
	}
	emit(len(source))
	return parts
}

type defaults struct {
	Catalog, Schema string
	Parameters      []struct {
		Name    string
		Text    *struct{ Value string }      `json:"text_value"`
		Numeric *struct{ Value json.Number } `json:"numeric_value"`
		Date    *struct {
			Value string `json:"date_value"`
		} `json:"date_value"`
		Enum *struct{ Values []string } `json:"enum_value"`
	}
}

func (r *run) runSQL(ctx context.Context, step int64, t task, source string, base defaults, check func() error, save func(int, []notebooks.Output) error) error {
	if r.DialSQL == nil {
		return bad("Running SQL isn't set up.")
	}
	service := sql.Service{DB: r.DB, Compute: r.Compute, Dial: r.DialSQL}
	var settings map[string]string
	if r.Settings != nil {
		service.Settings = func(ctx context.Context, person int64) (map[string]string, error) {
			var err error
			settings, err = r.Settings(ctx, person)
			return settings, err
		}
	}
	values := r.parameters(t)
	if err := base.apply(values); err != nil {
		return err
	}
	params := []spark.Parameter{}
	for name, value := range values {
		params = append(params, spark.Parameter{Name: name, Value: &value, Type: base.kind(name, value)})
	}
	parts := []string{source}
	if t.SQL.File != nil {
		parts = statements(source)
	}
	if len(parts) == 0 {
		return bad("The SQL file has no statements.")
	}
	table, size := notebooks.Output{Kind: "table"}, 0
	return service.JobStatements(ctx, r.account, t.SQL.Warehouse, base.Catalog, base.Schema, params, parts, 1000, func(tx pgx.Tx, id string) error {
		tag, err := tx.Exec(ctx, "UPDATE job_steps SET statement=$4 WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL FOR UPDATE)", r.id, r.holder, step, id)
		if err == nil && tag.RowsAffected() != 1 {
			err = pgx.ErrNoRows
		}
		return err
	}, check, func(row []*string) error {
		raw, _ := json.Marshal(row)
		size += len(raw) + 1
		if size > 7<<20 { // with its columns it stays below what a cell may show
			table.More = true
		} else {
			table.Rows = append(table.Rows, slices.Clone(row)) // the next one comes in the same place
		}
		return nil
	}, func(i int, result spark.Result) error {
		whole := table
		table, size = notebooks.Output{Kind: "table"}, 0
		if len(result.Columns) == 0 {
			return nil // the result of the step is the last table
		}
		for _, c := range result.Columns {
			whole.Columns = append(whole.Columns, notebooks.Column{Name: c.Name, Type: c.Text})
		}
		whole.More = whole.More || result.Truncated
		outputs, err := notebooks.JobTable(whole, settings)
		if err != nil {
			return err
		}
		return save(i, outputs)
	})
}

// kind is the type of a parameter. Only a number in a saved query has one that matters:
// Spark takes no text after LIMIT, for example.
func (base defaults) kind(name, value string) string {
	for _, p := range base.Parameters {
		if p.Name != name || p.Numeric == nil {
			continue
		}
		if _, err := strconv.ParseInt(value, 10, 32); err == nil {
			return "INT"
		}
		if _, err := strconv.ParseInt(value, 10, 64); err == nil {
			return "BIGINT"
		}
		return "DOUBLE"
	}
	return ""
}

func (base defaults) apply(params map[string]string) error {
	for _, p := range base.Parameters {
		if _, ok := params[p.Name]; ok {
			continue
		}
		switch {
		case p.Text != nil:
			params[p.Name] = p.Text.Value
		case p.Numeric != nil && p.Numeric.Value != "":
			params[p.Name] = p.Numeric.Value.String()
		case p.Date != nil && p.Date.Value != "":
			params[p.Name] = p.Date.Value
		case p.Enum != nil && len(p.Enum.Values) == 1:
			params[p.Name] = p.Enum.Values[0]
		default:
			return bad("Supply a value for query parameter %s.", p.Name)
		}
	}
	return nil
}
