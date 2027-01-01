package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/notebooks"
)

func pre(b *strings.Builder, value string) {
	b.WriteString("<pre>")
	b.WriteString(html.EscapeString(value))
	b.WriteString("</pre>")
}

func table(b *strings.Builder, o notebooks.Output) {
	b.WriteString("<table border=1><tr>")
	for _, c := range o.Columns {
		b.WriteString("<th>" + html.EscapeString(c.Name))
	}
	for _, row := range o.Rows {
		b.WriteString("<tr>")
		for _, v := range row {
			b.WriteString("<td>")
			if v != nil {
				b.WriteString(html.EscapeString(*v))
			}
		}
	}
	b.WriteString("</table>")
	if o.More {
		b.WriteString("<p>There are more rows.</p>")
	}
}

func export(ctx context.Context, tx pgx.Tx, t step, view string) (map[string]any, error) {
	switch view {
	case "", "ALL", "CODE":
	default:
		return nil, bad("DataWell doesn't support view_to_export %s.", view)
	}
	var content []byte
	if err := tx.QueryRow(ctx, "SELECT content FROM job_steps WHERE id=$1", t.ID).Scan(&content); err != nil {
		return nil, err
	}
	var doc struct{ Cells []struct{ Source []string } }
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, "SELECT cell,data FROM job_results WHERE step=$1 ORDER BY cell", t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var b strings.Builder
	b.WriteString(`<!doctype html><meta charset="utf-8"><title>Notebook</title>`)
	next := 0
	code := func(end int) {
		for next <= end && next < len(doc.Cells) {
			pre(&b, strings.Join(doc.Cells[next].Source, ""))
			next++
		}
	}
	for rows.Next() {
		var i int
		var outputs []notebooks.Output
		if err := rows.Scan(&i, &outputs); err != nil {
			return nil, err
		}
		code(i)
		for _, o := range outputs {
			switch o.Kind {
			case "text", "exit":
				pre(&b, o.Text)
			case "html":
				pre(&b, o.HTML)
			case "error":
				pre(&b, o.Name+": "+o.Message+"\n"+o.Trace)
			case "table":
				table(&b, o)
			case "picture": // its type was checked when it came
				b.WriteString(`<p><img alt="" src="data:` + html.EscapeString(o.Type) + ";base64," + base64.StdEncoding.EncodeToString(o.Data) + `"></p>`)
			case "dropped":
				pre(&b, "A result was left out because it was too large.")
			default:
				raw, _ := json.MarshalIndent(o, "", "  ")
				pre(&b, string(raw))
			}
			if b.Len() > 50<<20 {
				return nil, bad("The export exceeds 50 MiB.")
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	code(len(doc.Cells))
	if b.Len() > 50<<20 {
		return nil, bad("The export exceeds 50 MiB.")
	}
	return map[string]any{"views": []any{map[string]string{"type": "NOTEBOOK", "name": t.Key, "content": b.String()}}}, nil
}
