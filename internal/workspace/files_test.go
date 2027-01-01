package workspace

import (
	"bytes"
	"testing"
)

func TestFileImport(t *testing.T) {
	for _, raw := range [][]byte{[]byte("\xef\xbb\xbfprint(1)\r\n"), make([]byte, maxContentBytes)} {
		lang, stored, err := decodeImportContent("RAW", "", raw, "a.py")
		if err != nil || lang != "" || !bytes.Equal(stored, raw) {
			t.Fatalf("RAW changed content or language: %v", err)
		}
	}
	for _, test := range []struct {
		name string
		raw  []byte
	}{{"a.exe", nil}, {"a.sql", []byte{255}}, {"a.py", make([]byte, maxContentBytes+1)}} {
		if _, _, err := decodeImportContent("RAW", "", test.raw, test.name); err == nil {
			t.Errorf("accepted %s", test.name)
		}
	}
}

func TestAutoPrefersNotebook(t *testing.T) {
	const header = "-- Databricks notebook source\nselect 1"
	lang, _, err := decodeImportContent("AUTO", "", []byte(header), "task.sql")
	if err != nil || lang != "SQL" {
		t.Fatalf("AUTO notebook: %q, %v", lang, err)
	}
	for _, text := range []string{"", "\ufeffselect 1\r\n"} {
		lang, stored, err := decodeImportContent("AUTO", "", []byte(text), "task.sql")
		if err != nil || lang != "" || string(stored) != text {
			t.Fatalf("AUTO file: %q, %v", lang, err)
		}
	}
}
