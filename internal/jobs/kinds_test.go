package jobs

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStatements(t *testing.T) {
	for input, want := range map[string][]string{
		" ; select 1; ;select 2; -- end":                  {"select 1", "select 2"},
		"select ';', \";\", `;`, 'a'';b';":                {"select ';', \";\", `;`, 'a'';b'"},
		"/* ; /* ; */ */ select $$;$$;select $tag$;$tag$": {"/* ; /* ; */ */ select $$;$$", "select $tag$;$tag$"},
		"select `a\\`; select r'\\'; select 'b\\';'":      {"select `a\\`", "select r'\\'", "select 'b\\';'"},
		"select 1; -- on \\\nselect 2;\nselect 3;":        {"select 1", "-- on \\\nselect 2;\nselect 3"},
		"select 1 -- a\rselect 2;select 3":                {"select 1 -- a\rselect 2", "select 3"},
		"select $a1$;$a1$":                                {"select $a1$", "$a1$"},
		"-- ;\nselect 1;":                                 {"-- ;\nselect 1"},
	} {
		if got := statements(input); !slices.Equal(got, want) {
			t.Errorf("%q: %q", input, got)
		}
	}
}

func TestExportEscapes(t *testing.T) {
	var b strings.Builder
	pre(&b, "</script><img src=x>")
	if strings.Contains(b.String(), "<img") || !strings.Contains(b.String(), "&lt;/script&gt;") {
		t.Fatal(b.String())
	}
}

func TestPinnedPackages(t *testing.T) {
	for _, name := range []string{"lamp", "lamp>=1", "lamp==1.*", "lamp===1", "lamp==1,!=2", "lamp==1.2"} {
		_, err := parse(t, `{"tasks":[{"task_key":"a",`+nb+`,"libraries":[{"pypi":{"package":"`+name+`"}}]}]}`)
		if (err == nil) != (name == "lamp==1.2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestQueryParameters(t *testing.T) {
	config, err := parse(t, `{"parameters":[{"name":"city","default":"York"}],"tasks":[{"task_key":"first","sql_task":{"warehouse_id":"w","query":{"query_id":"q"},"parameters":{"city":"Leeds","task":"{{task.name}}"}}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	r := run{config: config}
	params := r.parameters(config.Tasks[0])
	var base defaults
	if err := json.Unmarshal([]byte(`{"parameters":[{"name":"city","text_value":{"value":"Bath"}},{"name":"task","text_value":{"value":"last"}},{"name":"count","numeric_value":{"value":42}}]}`), &base); err != nil {
		t.Fatal(err)
	}
	if err := base.apply(params); err != nil {
		t.Fatal(err)
	}
	if base.kind("count", "42") != "INT" || base.kind("count", "4.5") != "DOUBLE" || base.kind("city", "42") != "" {
		t.Error("types")
	}
	if params["city"] != "York" || params["task"] != "first" || params["count"] != "42" {
		t.Fatal(params)
	}
}
