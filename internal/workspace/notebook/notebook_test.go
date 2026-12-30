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
			name:      "one python cell without header or final newline",
			lang:      LanguagePython,
			input:     "x = 1 + 2",
			wantCells: 1,
			wantOut:   "# Databricks notebook source\nx = 1 + 2\n",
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
			doc, err := ParseSource([]byte(tc.input), tc.lang)
			if err != nil {
				t.Fatalf("ParseSource: %v", err)
			}
			if len(doc.Cells) != tc.wantCells {
				t.Fatalf("cells = %d, want %d (%+v)", len(doc.Cells), tc.wantCells, doc.Cells)
			}
			// Round-trip through JSON storage bytes (proving U+0000 survives).
			encoded, err := EncodeDocument(doc)
			if err != nil {
				t.Fatalf("EncodeDocument: %v", err)
			}
			decoded, err := ParseDocument(encoded)
			if err != nil {
				t.Fatalf("ParseDocument: %v", err)
			}
			got, err := FormatSource(decoded)
			if err != nil {
				t.Fatalf("FormatSource: %v", err)
			}
			if string(got) != tc.wantOut {
				t.Errorf("round-trip mismatch:\ngot:\n%q\nwant:\n%q", string(got), tc.wantOut)
			}
			if tc.name == "magic cells adjacent to blank separator lines preserve exact text and parse as magic" {
				if doc.Cells[0].CellType != "markdown" || !doc.Cells[0].Magic || strings.Contains(doc.Cells[0].Source, "# MAGIC") {
					t.Errorf("cell 0 misparsed: %+v", doc.Cells[0])
				}
				if !doc.Cells[1].Magic || doc.Cells[1].Source != "%sql\nSELECT 1" {
					t.Errorf("cell 1 misparsed: %+v", doc.Cells[1])
				}
			}
		})
	}
}

func TestDocumentPreservesUnknownFieldsOutputsAndNul(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"format_version": 1,
		"language": "PYTHON",
		"custom_top": {"nested": [1, 2, 3]},
		"cells": [
			{
				"id": "cell-1",
				"cell_type": "code",
				"source": "x = \"nul:\u0000\"",
				"outputs": [{"output_type": "stream", "text": "<script>alert(1)</script>"}],
				"future_cell_field": "keep-me"
			}
		]
	}`)
	doc, err := ParseDocument(raw)
	if err != nil {
		t.Fatalf("ParseDocument: %v", err)
	}
	if !strings.Contains(doc.Cells[0].Source, "\x00") {
		t.Fatalf("U+0000 lost in cell source: %q", doc.Cells[0].Source)
	}
	encoded, err := EncodeDocument(doc)
	if err != nil {
		t.Fatalf("EncodeDocument: %v", err)
	}
	var check map[string]any
	if err := json.Unmarshal(encoded, &check); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if check["custom_top"] == nil {
		t.Errorf("unknown top-level field dropped: %s", encoded)
	}
	cells := check["cells"].([]any)
	cell0 := cells[0].(map[string]any)
	if cell0["future_cell_field"] != "keep-me" {
		t.Errorf("unknown cell field dropped: %s", encoded)
	}
	if len(cell0["outputs"].([]any)) != 1 {
		t.Errorf("outputs dropped: %s", encoded)
	}
	// Formatting to SOURCE omits outputs cleanly.
	src, err := FormatSource(doc)
	if err != nil {
		t.Fatalf("FormatSource: %v", err)
	}
	if bytes.Contains(src, []byte("<script>")) {
		t.Errorf("SOURCE export leaked output: %s", src)
	}
}

func TestFormatSourceRefusesLossyConversionsWithCellNumber(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		doc      Document
		wantCell string
	}{
		{
			name: "raw cell refused",
			doc: Document{
				Language: LanguagePython,
				Cells: []Cell{
					{CellType: "code", Source: "x = 1"},
					{CellType: "raw", Source: "raw text"},
				},
			},
			wantCell: "cell 2",
		},
		{
			name: "cell with attachments refused",
			doc: Document{
				Language: LanguagePython,
				Cells: []Cell{
					{
						CellType:    "markdown",
						Magic:       true,
						Source:      "%md\n![img](attachment:img.png)",
						Attachments: map[string]json.RawMessage{"img.png": json.RawMessage(`{"image/png":"AAAA"}`)},
					},
				},
			},
			wantCell: "cell 1",
		},
		{
			name: "cell with unescaped separator line refused",
			doc: Document{
				Language: LanguagePython,
				Cells: []Cell{
					{CellType: "code", Source: "x = 1"},
					{CellType: "code", Source: "y = 2"},
					{CellType: "code", Source: "a = 1\n# COMMAND ----------\nb = 2"},
				},
			},
			wantCell: "cell 3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := FormatSource(tc.doc)
			if !errors.Is(err, ErrUnsupportedConversion) {
				t.Fatalf("FormatSource err = %v, want ErrUnsupportedConversion", err)
			}
			if !strings.Contains(err.Error(), tc.wantCell) {
				t.Errorf("error %q does not name %q", err.Error(), tc.wantCell)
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
	if !IsNbformat4JSON([]byte(`{"nbformat": 4, "cells": []}`)) {
		t.Errorf("nbformat 4 JSON not detected")
	}
	if IsNbformat4JSON([]byte(`{"nbformat": 3, "cells": []}`)) {
		t.Errorf("nbformat 3 falsely detected as 4")
	}
	if IsNbformat4JSON([]byte(`plain text`)) {
		t.Errorf("plain text falsely detected as nbformat 4")
	}
}

func FuzzParseSource(f *testing.F) {
	f.Add([]byte("# Databricks notebook source\nprint(1)\n# COMMAND ----------\n# MAGIC %sql\n# MAGIC SELECT 1\n"), 0)
	f.Add([]byte("-- Databricks notebook source\r\nSELECT 1\r\n-- COMMAND ----------\r\n"), 1)
	f.Add([]byte("// Databricks notebook source\nval s = \"\"\"\n// COMMAND ----------\n"), 2)
	f.Add([]byte("a\x00b\n# COMMAND ----------\n"), 3)
	langs := []Language{LanguagePython, LanguageSQL, LanguageScala, LanguageR}
	f.Fuzz(func(t *testing.T, data []byte, idx int) {
		if idx < 0 {
			idx = -idx
		}
		lang := langs[idx%len(langs)]
		doc, err := ParseSource(data, lang)
		if err != nil {
			return
		}
		out, err := FormatSource(doc)
		if err != nil {
			t.Fatalf("FormatSource failed on parsed doc: %v", err)
		}
		if _, err := ParseSource(out, lang); err != nil {
			t.Fatalf("re-parsing formatted source failed: %v", err)
		}
	})
}

func FuzzParseDocument(f *testing.F) {
	f.Add([]byte(`{"format_version":1,"language":"PYTHON","cells":[{"cell_type":"code","source":"x=1"}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := ParseDocument(data)
		if err != nil {
			return
		}
		enc, err := EncodeDocument(doc)
		if err != nil {
			t.Fatalf("EncodeDocument failed: %v", err)
		}
		if _, err := ParseDocument(enc); err != nil {
			t.Fatalf("re-parsing encoded document failed: %v", err)
		}
	})
}
