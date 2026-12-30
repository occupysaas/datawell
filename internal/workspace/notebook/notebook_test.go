package notebook

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseAndFormatSourceRoundTrip(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		lang      Language
		input     string
		wantCells int
		wantOut   string
	}{
		{
			name:      "empty notebook",
			lang:      LanguagePython,
			input:     "# Databricks notebook source\n",
			wantCells: 0,
			wantOut:   "# Databricks notebook source\n",
		},
		{
			name:      "empty notebook without trailing newline",
			lang:      LanguagePython,
			input:     "# Databricks notebook source",
			wantCells: 0,
			wantOut:   "# Databricks notebook source",
		},
		{
			name:      "completely empty input",
			lang:      LanguagePython,
			input:     "",
			wantCells: 0,
			wantOut:   "# Databricks notebook source\n",
		},
		{
			name:      "one python cell without header or final newline keeps no final newline",
			lang:      LanguagePython,
			input:     "x = 1 + 2",
			wantCells: 1,
			wantOut:   "# Databricks notebook source\nx = 1 + 2",
		},
		{
			name:      "python notebook with header and no final newline preserves exact text",
			lang:      LanguagePython,
			input:     "# Databricks notebook source\nx = 1 + 2",
			wantCells: 1,
			wantOut:   "# Databricks notebook source\nx = 1 + 2",
		},
		{
			name: "multi-cell python with sql and markdown magic",
			lang: LanguagePython,
			input: strings.Join([]string{
				"# Databricks notebook source",
				"a = 1",
				"b = 2",
				"# COMMAND ----------",
				"# MAGIC %md",
				"# MAGIC # Report",
				"# MAGIC",
				"# MAGIC Summary line.",
				"# COMMAND ----------",
				"# MAGIC %sql",
				"# MAGIC SELECT 1 AS ok",
				"",
			}, "\n"),
			wantCells: 3,
			wantOut: strings.Join([]string{
				"# Databricks notebook source",
				"a = 1",
				"b = 2",
				"# COMMAND ----------",
				"# MAGIC %md",
				"# MAGIC # Report",
				"# MAGIC",
				"# MAGIC Summary line.",
				"# COMMAND ----------",
				"# MAGIC %sql",
				"# MAGIC SELECT 1 AS ok",
				"",
			}, "\n"),
		},
		{
			name: "inline %md and empty %md cells round-trip identically",
			lang: LanguagePython,
			input: strings.Join([]string{
				"# Databricks notebook source",
				"# MAGIC %md # Inline Heading",
				"# COMMAND ----------",
				"# MAGIC %md",
				"",
			}, "\n"),
			wantCells: 2,
			wantOut: strings.Join([]string{
				"# Databricks notebook source",
				"# MAGIC %md # Inline Heading",
				"# COMMAND ----------",
				"# MAGIC %md",
				"",
			}, "\n"),
		},
		{
			name: "separator inside python triple-quoted string stays one cell",
			lang: LanguagePython,
			input: strings.Join([]string{
				"# Databricks notebook source",
				`doc = """`,
				"# COMMAND ----------",
				`"""`,
				"print(doc)",
				"# COMMAND ----------",
				"second = True",
				"",
			}, "\n"),
			wantCells: 2,
			wantOut: strings.Join([]string{
				"# Databricks notebook source",
				`doc = """`,
				"# COMMAND ----------",
				`"""`,
				"print(doc)",
				"# COMMAND ----------",
				"second = True",
				"",
			}, "\n"),
		},
		{
			name: "windows line endings normalized cleanly",
			lang: LanguageSQL,
			input: "-- Databricks notebook source\r\nSELECT 1\r\n-- COMMAND ----------\r\n" +
				"-- MAGIC %python\r\n-- MAGIC print('hi')\r\n",
			wantCells: 2,
			wantOut: "-- Databricks notebook source\nSELECT 1\n-- COMMAND ----------\n" +
				"-- MAGIC %python\n-- MAGIC print('hi')\n",
		},
		{
			name:      "scala notebook with separator inside raw string and no final newline",
			lang:      LanguageScala,
			input:     "// Databricks notebook source\nval s = \"\"\"\n// COMMAND ----------\n\"\"\"\n// COMMAND ----------\nprintln(s)",
			wantCells: 2,
			wantOut:   "// Databricks notebook source\nval s = \"\"\"\n// COMMAND ----------\n\"\"\"\n// COMMAND ----------\nprintln(s)",
		},
		{
			name:      "R notebook with magic",
			lang:      LanguageR,
			input:     "# Databricks notebook source\nx <- c(1, 2, 3)\n# COMMAND ----------\n# MAGIC %md\n# MAGIC Notes\n",
			wantCells: 2,
			wantOut:   "# Databricks notebook source\nx <- c(1, 2, 3)\n# COMMAND ----------\n# MAGIC %md\n# MAGIC Notes\n",
		},
		{
			name: "magic cells adjacent to blank separator lines preserve exact text and parse as magic",
			lang: LanguagePython,
			input: strings.Join([]string{
				"# Databricks notebook source",
				"# MAGIC %md",
				"# MAGIC # Title",
				"",
				"# COMMAND ----------",
				"",
				"# MAGIC %sql",
				"# MAGIC SELECT 1",
				"",
			}, "\n"),
			wantCells: 2,
			wantOut: strings.Join([]string{
				"# Databricks notebook source",
				"# MAGIC %md",
				"# MAGIC # Title",
				"",
				"# COMMAND ----------",
				"",
				"# MAGIC %sql",
				"# MAGIC SELECT 1",
				"",
			}, "\n"),
		},
		{
			name:      "U+0000 preserved in source",
			lang:      LanguagePython,
			input:     "# Databricks notebook source\ns = \"a\x00b\"\n",
			wantCells: 1,
			wantOut:   "# Databricks notebook source\ns = \"a\x00b\"\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stored, err := ParseSource([]byte(tc.input), tc.lang)
			if err != nil {
				t.Fatalf("ParseSource: %v", err)
			}
			// Stored representation must itself be valid Jupyter nbformat v4!
			jup, detectedLang, err := ParseJupyter(stored, "")
			if err != nil {
				t.Fatalf("stored bytes are not valid nbformat v4: %v\n%s", err, stored)
			}
			if detectedLang != tc.lang {
				t.Errorf("detected lang from stored nbformat = %q, want %q", detectedLang, tc.lang)
			}
			var parsed struct {
				NBFormat int `json:"nbformat"`
				Cells    []struct {
					ID       string   `json:"id"`
					CellType string   `json:"cell_type"`
					Source   []string `json:"source"`
				} `json:"cells"`
			}
			if err := json.Unmarshal(jup, &parsed); err != nil {
				t.Fatalf("unmarshal nbformat: %v", err)
			}
			if parsed.NBFormat != 4 {
				t.Fatalf("nbformat = %d, want 4", parsed.NBFormat)
			}
			if len(parsed.Cells) != tc.wantCells {
				t.Fatalf("cells = %d, want %d (%+v)", len(parsed.Cells), tc.wantCells, parsed.Cells)
			}
			if tc.name == "magic cells adjacent to blank separator lines preserve exact text and parse as magic" {
				if parsed.Cells[0].CellType != "markdown" || strings.Join(parsed.Cells[0].Source, "") != "# Title" {
					t.Errorf("cell 0 misparsed in nbformat: %+v", parsed.Cells[0])
				}
				if parsed.Cells[1].CellType != "code" || strings.Join(parsed.Cells[1].Source, "") != "%sql\nSELECT 1" {
					t.Errorf("cell 1 misparsed in nbformat: %+v", parsed.Cells[1])
				}
			}

			got, err := FormatSource(stored, tc.lang)
			if err != nil {
				t.Fatalf("FormatSource: %v", err)
			}
			if string(got) != tc.wantOut {
				t.Errorf("round-trip mismatch:\ngot:\n%q\nwant:\n%q", string(got), tc.wantOut)
			}
		})
	}
}

func TestJupyterRoundTripPreservesExactBytesFieldsOutputsAttachmentsAndNul(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
  "nbformat": 4,
  "nbformat_minor": 5,
  "metadata": {
    "language_info": {"name": "python"},
    "custom_top": {"z": 1, "a": 2}
  },
  "cells": [
    {
      "id": "md-intro",
      "cell_type": "markdown",
      "metadata": {"tags": ["intro"], "unknown_cell_meta": true},
      "attachments": {"logo.png": {"image/png": "AAAA"}},
      "source": ["# Hello\n", "World"]
    },
    {
      "id": "code-1",
      "cell_type": "code",
      "execution_count": 7,
      "metadata": {"collapsed": false},
      "outputs": [
        {"output_type": "stream", "name": "stdout", "text": ["<script>alert(1)</script>\n"]}
      ],
      "source": "x = \"nul:\u0000\"\nprint(x)"
    }
  ]
}`)
	stored, lang, err := ParseJupyter(raw, "")
	if err != nil {
		t.Fatalf("ParseJupyter: %v", err)
	}
	if lang != LanguagePython {
		t.Fatalf("lang = %q, want PYTHON", lang)
	}
	// Jupyter -> Jupyter preserves exact bytes (key order, IDs, metadata, attachments, outputs, U+0000).
	out, err := FormatJupyter(stored)
	if err != nil {
		t.Fatalf("FormatJupyter: %v", err)
	}
	if !bytes.Equal(out, raw) {
		t.Fatalf("Jupyter round-trip changed bytes:\ngot:\n%s\nwant:\n%s", out, raw)
	}
}

func TestJupyterToSourceOmitsOutputsConvertsMarkdownAndLanguageMarkers(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
  "nbformat": 4,
  "nbformat_minor": 5,
  "metadata": {"language_info": {"name": "python"}},
  "cells": [
    {
      "id": "c1",
      "cell_type": "markdown",
      "metadata": {"datawell": {"empty_body": true}},
      "source": ["# Query\n", "Never dropped."]
    },
    {
      "id": "c2",
      "cell_type": "code",
      "execution_count": 1,
      "metadata": {},
      "outputs": [{"output_type": "stream", "name": "stdout", "text": "<script>alert(1)</script>"}],
      "source": ["%sql\n", "SELECT 1\n", "FROM dual"]
    },
    {
      "id": "c3",
      "cell_type": "code",
      "execution_count": 2,
      "metadata": {},
      "outputs": [],
      "source": "print(42)"
    }
  ]
}`)
	stored, lang, err := ParseJupyter(raw, "")
	if err != nil {
		t.Fatalf("ParseJupyter: %v", err)
	}
	if lang != LanguagePython {
		t.Fatalf("lang = %q, want PYTHON", lang)
	}
	src, err := FormatSource(stored, lang)
	if err != nil {
		t.Fatalf("FormatSource: %v", err)
	}
	want := strings.Join([]string{
		"# Databricks notebook source",
		"# MAGIC %md",
		"# MAGIC # Query",
		"# MAGIC Never dropped.",
		"# COMMAND ----------",
		"# MAGIC %sql",
		"# MAGIC SELECT 1",
		"# MAGIC FROM dual",
		"# COMMAND ----------",
		"print(42)",
		"",
	}, "\n")
	if string(src) != want {
		t.Errorf("Jupyter -> Source mismatch:\ngot:\n%q\nwant:\n%q", string(src), want)
	}
	if bytes.Contains(src, []byte("<script>")) {
		t.Errorf("SOURCE export leaked output: %s", src)
	}
}

func TestFormatSourceRefusesLossyConversionsAndAbusiveBlanks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{
			name: "raw cell refused",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{"id": "c1", "cell_type": "code", "metadata": {}, "source": "x = 1", "outputs": [], "execution_count": null},
					{"id": "c2", "cell_type": "raw", "metadata": {}, "source": "raw text"}
				]
			}`,
			wantSub: "cell 2",
		},
		{
			name: "cell with attachments refused",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{
						"id": "c1",
						"cell_type": "markdown",
						"metadata": {},
						"source": "![img](attachment:img.png)",
						"attachments": {"img.png": {"image/png": "AAAA"}}
					}
				]
			}`,
			wantSub: "cell 1",
		},
		{
			name: "cell with unescaped separator line refused",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{"id": "c1", "cell_type": "code", "metadata": {}, "source": "x = 1", "outputs": [], "execution_count": null},
					{"id": "c2", "cell_type": "code", "metadata": {}, "source": "y = 2", "outputs": [], "execution_count": null},
					{"id": "c3", "cell_type": "code", "metadata": {}, "source": "a = 1\n# COMMAND ----------\nb = 2", "outputs": [], "execution_count": null}
				]
			}`,
			wantSub: "cell 3",
		},
		{
			name: "unclosed triple-quoted string before next cell refused",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{"id": "c1", "cell_type": "code", "metadata": {}, "source": "x = \"\"\"unclosed", "outputs": [], "execution_count": null},
					{"id": "c2", "cell_type": "code", "metadata": {}, "source": "y = 2", "outputs": [], "execution_count": null}
				]
			}`,
			wantSub: "cell 1",
		},
		{
			name: "huge leading_blanks memory bomb refused before writing",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{"id": "c1", "cell_type": "markdown", "metadata": {"datawell": {"leading_blanks": 50000000}}, "source": "hi"}
				]
			}`,
			wantSub: "cell 1",
		},
		{
			name: "negative trailing_blanks refused",
			raw: `{
				"nbformat": 4, "nbformat_minor": 5, "metadata": {},
				"cells": [
					{"id": "c1", "cell_type": "markdown", "metadata": {"datawell": {"trailing_blanks": -5}}, "source": "hi"}
				]
			}`,
			wantSub: "cell 1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stored, _, err := ParseJupyter([]byte(tc.raw), LanguagePython)
			if err != nil {
				t.Fatalf("ParseJupyter: %v", err)
			}
			_, err = FormatSource(stored, LanguagePython)
			if !errors.Is(err, ErrUnsupportedConversion) {
				t.Fatalf("FormatSource err = %v, want ErrUnsupportedConversion", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestDetectSourceHeaderAndNbformat4(t *testing.T) {
	t.Parallel()
	if lang, ok := DetectSourceHeader([]byte("# Databricks notebook source\nx=1")); !ok || lang != LanguagePython {
		t.Errorf("python header = %q %v", lang, ok)
	}
	if lang, ok := DetectSourceHeader([]byte("-- Databricks notebook source\r\nSELECT 1")); !ok || lang != LanguageSQL {
		t.Errorf("sql header = %q %v", lang, ok)
	}
	if lang, ok := DetectSourceHeader([]byte("// Databricks notebook source\nval x = 1")); !ok || lang != LanguageScala {
		t.Errorf("scala header = %q %v", lang, ok)
	}
	if _, ok := DetectSourceHeader([]byte("plain text file")); ok {
		t.Errorf("plain text falsely detected as notebook")
	}
	if _, ok := DetectSourceHeader([]byte{0xff, 0xfe, 0x00}); ok {
		t.Errorf("binary bytes falsely detected as notebook")
	}
	if !IsNbformat4JSON([]byte(`{"nbformat": 4, "nbformat_minor": 5, "metadata": {}, "cells": []}`)) {
		t.Errorf("nbformat 4 JSON not detected")
	}
	if IsNbformat4JSON([]byte(`{"nbformat": 3, "cells": []}`)) {
		t.Errorf("nbformat 3 falsely detected as 4")
	}
	if IsNbformat4JSON([]byte(`plain text`)) {
		t.Errorf("plain text falsely detected as nbformat 4")
	}
}

func extractCellsForTest(t *testing.T, stored []byte) []struct {
	CellType string
	Source   string
} {
	t.Helper()
	var doc struct {
		Cells []struct {
			CellType string          `json:"cell_type"`
			Source   json.RawMessage `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(stored, &doc); err != nil {
		t.Fatalf("unmarshal stored cells: %v", err)
	}
	out := make([]struct {
		CellType string
		Source   string
	}, len(doc.Cells))
	for i, c := range doc.Cells {
		s, err := decodeMultilineString(c.Source)
		if err != nil {
			t.Fatalf("cell %d source: %v", i, err)
		}
		out[i].CellType = c.CellType
		out[i].Source = s
	}
	return out
}

func FuzzParseSource(f *testing.F) {
	f.Add([]byte("# Databricks notebook source\nprint(1)\n# COMMAND ----------\n# MAGIC %sql\n# MAGIC SELECT 1\n"), 0)
	f.Add([]byte("-- Databricks notebook source\r\nSELECT 1\r\n-- COMMAND ----------\r\n"), 1)
	f.Add([]byte("// Databricks notebook source\nval s = \"\"\"\n// COMMAND ----------\n"), 2)
	f.Add([]byte("a\x00b\n# COMMAND ----------\n"), 3)
	f.Add([]byte("x = 1"), 0)
	f.Add([]byte("# MAGIC %md\n# MAGIC hi\n"), 0)
	langs := []Language{LanguagePython, LanguageSQL, LanguageScala, LanguageR}
	f.Fuzz(func(t *testing.T, data []byte, idx int) {
		if idx < 0 {
			idx = -idx
		}
		lang := langs[idx%len(langs)]
		stored1, err := ParseSource(data, lang)
		if err != nil {
			return
		}
		if _, _, err := ParseJupyter(stored1, ""); err != nil {
			t.Fatalf("ParseSource produced invalid nbformat v4: %v", err)
		}
		out, err := FormatSource(stored1, lang)
		if err != nil {
			t.Fatalf("FormatSource failed on parsed source: %v", err)
		}
		stored2, err := ParseSource(out, lang)
		if err != nil {
			t.Fatalf("re-parsing formatted source failed: %v", err)
		}
		c1 := extractCellsForTest(t, stored1)
		c2 := extractCellsForTest(t, stored2)
		if len(c1) != len(c2) {
			t.Fatalf("cell count changed across parse -> format -> parse: %d vs %d\nin=%q\nout=%q", len(c1), len(c2), data, out)
		}
		for i := range c1 {
			if c1[i] != c2[i] {
				t.Fatalf("cell %d changed across parse -> format -> parse:\ngot:  %+v\nwant: %+v\nin=%q\nout=%q", i, c2[i], c1[i], data, out)
			}
		}
	})
}

func FuzzParseJupyter(f *testing.F) {
	f.Add([]byte(`{"nbformat":4,"nbformat_minor":5,"metadata":{"language_info":{"name":"python"}},"cells":[{"id":"c1","cell_type":"code","metadata":{},"source":["x = 1"],"outputs":[],"execution_count":null}]}`))
	f.Add([]byte(`{"nbformat":4,"nbformat_minor":0,"metadata":{},"cells":[{"cell_type":"markdown","metadata":{},"source":"# hi"}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		stored, lang, err := ParseJupyter(data, "")
		if err != nil {
			return
		}
		out, err := FormatJupyter(stored)
		if err != nil {
			t.Fatalf("FormatJupyter failed on parsed jupyter: %v", err)
		}
		if !bytes.Equal(out, stored) {
			t.Fatalf("FormatJupyter mutated bytes")
		}
		if _, err := FormatSource(stored, lang); err != nil && !errors.Is(err, ErrUnsupportedConversion) {
			t.Fatalf("FormatSource unexpected error on valid jupyter: %v", err)
		}
	})
}
