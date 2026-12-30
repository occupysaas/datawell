// Package notebook reads and writes notebook documents without a database.
//
// Notebooks are stored in DataWell as raw UTF-8 JSON bytes (not PostgreSQL
// jsonb) so that U+0000 characters and arbitrary unknown fields survive
// round-tripping untouched. The Databricks SOURCE format (Python, SQL, Scala,
// and R) is parsed and serialized according to Databricks' public
// documentation. Support for the JUPYTER format is intentionally deferred
// until the Jupyter specification is approved in CLEAN_ROOM.md.
package notebook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Language is the primary language of a notebook.
type Language string

const (
	LanguagePython Language = "PYTHON"
	LanguageSQL    Language = "SQL"
	LanguageScala  Language = "SCALA"
	LanguageR      Language = "R"
)

// Valid reports whether l is one of the four supported notebook languages.
func (l Language) Valid() bool {
	switch l {
	case LanguagePython, LanguageSQL, LanguageScala, LanguageR:
		return true
	default:
		return false
	}
}

// CommentPrefix returns the Databricks SOURCE line-comment prefix for l.
func (l Language) CommentPrefix() string {
	switch l {
	case LanguagePython, LanguageR:
		return "#"
	case LanguageSQL:
		return "--"
	case LanguageScala:
		return "//"
	default:
		return "#"
	}
}

// FileExtension returns the source file extension (without leading dot) for l.
func (l Language) FileExtension() string {
	switch l {
	case LanguagePython:
		return "py"
	case LanguageSQL:
		return "sql"
	case LanguageScala:
		return "scala"
	case LanguageR:
		return "r"
	default:
		return ""
	}
}

const (
	headerSuffix    = " Databricks notebook source"
	separatorSuffix = " COMMAND ----------"
	magicSuffix     = " MAGIC"
)

var (
	// ErrInvalidNotebook reports a malformed notebook payload.
	ErrInvalidNotebook = errors.New("invalid notebook document")
	// ErrUnsupportedConversion reports a conversion that would lose cell data.
	ErrUnsupportedConversion = errors.New("cannot convert notebook without losing data")
)

// Document is DataWell's internal stored notebook representation.
// Extra preserves any unknown top-level JSON fields on round-trip.
type Document struct {
	FormatVersion     int                        `json:"format_version"`
	Language          Language                   `json:"language"`
	Cells             []Cell                     `json:"cells"`
	Metadata          map[string]json.RawMessage `json:"metadata,omitempty"`
	NoTrailingNewline bool                       `json:"no_trailing_newline,omitempty"`
	Extra             map[string]json.RawMessage `json:"-"`
}

// Cell is one cell inside a notebook Document.
// Magic is true when the cell came from `<prefix> MAGIC ...` lines (for example
// `%sql`, `%md`, `%sh`, `%run`, etc.) and should be re-emitted with MAGIC lines.
// LeadingBlanks and TrailingBlanks preserve blank separator lines adjacent to
// MAGIC cells so Source -> Source round-trips keep the exact text.
// Extra preserves any unknown cell-level JSON fields on round-trip.
type Cell struct {
	ID             string                     `json:"id,omitempty"`
	CellType       string                     `json:"cell_type"`
	Magic          bool                       `json:"magic,omitempty"`
	LeadingBlanks  int                        `json:"leading_blanks,omitempty"`
	TrailingBlanks int                        `json:"trailing_blanks,omitempty"`
	Source         string                     `json:"source"`
	Metadata       map[string]json.RawMessage `json:"metadata,omitempty"`
	Outputs        []json.RawMessage          `json:"outputs,omitempty"`
	Attachments    map[string]json.RawMessage `json:"attachments,omitempty"`
	Extra          map[string]json.RawMessage `json:"-"`
}

// MarshalJSON writes Document while preserving any unknown top-level Extra keys.
func (d Document) MarshalJSON() ([]byte, error) {
	if d.FormatVersion == 0 {
		d.FormatVersion = 1
	}
	if d.Cells == nil {
		d.Cells = []Cell{}
	}
	out := make(map[string]any, 5+len(d.Extra))
	for k, v := range d.Extra {
		out[k] = v
	}
	out["format_version"] = d.FormatVersion
	out["language"] = d.Language
	out["cells"] = d.Cells
	if len(d.Metadata) > 0 {
		out["metadata"] = d.Metadata
	}
	if d.NoTrailingNewline {
		out["no_trailing_newline"] = true
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads Document while preserving any unknown top-level keys in Extra.
func (d *Document) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidNotebook, err)
	}
	if raw == nil {
		return fmt.Errorf("%w: expected JSON object", ErrInvalidNotebook)
	}
	var doc Document
	if v, ok := raw["format_version"]; ok {
		if err := json.Unmarshal(v, &doc.FormatVersion); err != nil {
			return fmt.Errorf("%w: format_version: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "format_version")
	}
	if v, ok := raw["language"]; ok {
		if err := json.Unmarshal(v, &doc.Language); err != nil {
			return fmt.Errorf("%w: language: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "language")
	}
	if v, ok := raw["cells"]; ok {
		if err := json.Unmarshal(v, &doc.Cells); err != nil {
			return fmt.Errorf("%w: cells: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "cells")
	}
	if v, ok := raw["metadata"]; ok {
		if err := json.Unmarshal(v, &doc.Metadata); err != nil {
			return fmt.Errorf("%w: metadata: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "metadata")
	}
	if v, ok := raw["no_trailing_newline"]; ok {
		if err := json.Unmarshal(v, &doc.NoTrailingNewline); err != nil {
			return fmt.Errorf("%w: no_trailing_newline: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "no_trailing_newline")
	}
	if len(raw) > 0 {
		doc.Extra = raw
	}
	if doc.Cells == nil {
		doc.Cells = []Cell{}
	}
	*d = doc
	return nil
}

// MarshalJSON writes Cell while preserving any unknown cell-level Extra keys.
func (c Cell) MarshalJSON() ([]byte, error) {
	if c.CellType == "" {
		c.CellType = "code"
	}
	out := make(map[string]any, 9+len(c.Extra))
	for k, v := range c.Extra {
		out[k] = v
	}
	if c.ID != "" {
		out["id"] = c.ID
	}
	out["cell_type"] = c.CellType
	if c.Magic {
		out["magic"] = true
	}
	if c.LeadingBlanks > 0 {
		out["leading_blanks"] = c.LeadingBlanks
	}
	if c.TrailingBlanks > 0 {
		out["trailing_blanks"] = c.TrailingBlanks
	}
	out["source"] = c.Source
	if len(c.Metadata) > 0 {
		out["metadata"] = c.Metadata
	}
	if len(c.Outputs) > 0 {
		out["outputs"] = c.Outputs
	}
	if len(c.Attachments) > 0 {
		out["attachments"] = c.Attachments
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads Cell while preserving any unknown cell-level keys in Extra.
func (c *Cell) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("%w: cell: %v", ErrInvalidNotebook, err)
	}
	if raw == nil {
		return fmt.Errorf("%w: cell must be an object", ErrInvalidNotebook)
	}
	var cell Cell
	if v, ok := raw["id"]; ok {
		if err := json.Unmarshal(v, &cell.ID); err != nil {
			return fmt.Errorf("%w: cell id: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "id")
	}
	if v, ok := raw["cell_type"]; ok {
		if err := json.Unmarshal(v, &cell.CellType); err != nil {
			return fmt.Errorf("%w: cell_type: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "cell_type")
	}
	if v, ok := raw["magic"]; ok {
		if err := json.Unmarshal(v, &cell.Magic); err != nil {
			return fmt.Errorf("%w: magic: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "magic")
	}
	if v, ok := raw["leading_blanks"]; ok {
		if err := json.Unmarshal(v, &cell.LeadingBlanks); err != nil {
			return fmt.Errorf("%w: leading_blanks: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "leading_blanks")
	}
	if v, ok := raw["trailing_blanks"]; ok {
		if err := json.Unmarshal(v, &cell.TrailingBlanks); err != nil {
			return fmt.Errorf("%w: trailing_blanks: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "trailing_blanks")
	}
	if v, ok := raw["source"]; ok {
		if err := json.Unmarshal(v, &cell.Source); err != nil {
			return fmt.Errorf("%w: source: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "source")
	}
	if v, ok := raw["metadata"]; ok {
		if err := json.Unmarshal(v, &cell.Metadata); err != nil {
			return fmt.Errorf("%w: cell metadata: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "metadata")
	}
	if v, ok := raw["outputs"]; ok {
		if err := json.Unmarshal(v, &cell.Outputs); err != nil {
			return fmt.Errorf("%w: outputs: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "outputs")
	}
	if v, ok := raw["attachments"]; ok {
		if err := json.Unmarshal(v, &cell.Attachments); err != nil {
			return fmt.Errorf("%w: attachments: %v", ErrInvalidNotebook, err)
		}
		delete(raw, "attachments")
	}
	if len(raw) > 0 {
		cell.Extra = raw
	}
	*c = cell
	return nil
}

// IsNbformat4JSON reports whether raw is a JSON object with nbformat set to 4.
// Used by AUTO detection so Jupyter notebooks receive a clear message while
// JUPYTER format support awaits clean-room source approval.
func IsNbformat4JSON(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var probe struct {
		Nbformat *int `json:"nbformat"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return false
	}
	return probe.Nbformat != nil && *probe.Nbformat == 4
}

// DetectSourceHeader inspects raw bytes and reports whether they begin with a
// Databricks SOURCE notebook header line, along with a default language inferred
// from the comment prefix.
func DetectSourceHeader(raw []byte) (Language, bool) {
	if !utf8.Valid(raw) {
		return "", false
	}
	s := normalizeNewlines(string(raw))
	firstLine, _, _ := strings.Cut(s, "\n")
	switch strings.TrimRight(firstLine, " \t") {
	case "#" + headerSuffix:
		return LanguagePython, true
	case "--" + headerSuffix:
		return LanguageSQL, true
	case "//" + headerSuffix:
		return LanguageScala, true
	default:
		return "", false
	}
}

// ParseSource parses a Databricks SOURCE text file into a Document.
//
// Rules derived from Databricks' public notebook source documentation:
//   - Line endings are normalized from CRLF/CR to LF.
//   - An optional first line `<prefix> Databricks notebook source` is consumed.
//   - Cells are separated by `<prefix> COMMAND ----------` lines outside
//     multiline string literals.
//   - Inside a cell, lines prefixed with `<prefix> MAGIC ` (or `<prefix> MAGIC`
//     for blank lines) represent magic cells (e.g. `%md`, `%sql`, `%scala`, `%r`,
//     `%python`, `%sh`, `%fs`, `%run`).
func ParseSource(raw []byte, lang Language) (Document, error) {
	if !lang.Valid() {
		return Document{}, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, lang)
	}
	if !utf8.Valid(raw) {
		return Document{}, fmt.Errorf("%w: source is not valid UTF-8", ErrInvalidNotebook)
	}

	prefix := lang.CommentPrefix()
	headerLine := prefix + headerSuffix
	sepLine := prefix + separatorSuffix

	text := normalizeNewlines(string(raw))
	if text == "" {
		return Document{FormatVersion: 1, Language: lang, Cells: []Cell{}}, nil
	}

	lines := strings.Split(text, "\n")
	hasTrailingNewline := strings.HasSuffix(text, "\n")
	if hasTrailingNewline && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	start := 0
	hasHeader := false
	if len(lines) > 0 && strings.TrimRight(lines[0], " \t") == headerLine {
		start = 1
		hasHeader = true
	}

	bodyLines := lines[start:]
	if len(bodyLines) == 0 {
		return Document{
			FormatVersion:     1,
			Language:          lang,
			Cells:             []Cell{},
			NoTrailingNewline: hasHeader && !hasTrailingNewline,
		}, nil
	}

	chunks := splitSourceCells(bodyLines, lang, sepLine)
	cells := make([]Cell, 0, len(chunks))
	for _, chunk := range chunks {
		cells = append(cells, parseSourceCell(chunk, prefix))
	}

	return Document{
		FormatVersion:     1,
		Language:          lang,
		Cells:             cells,
		NoTrailingNewline: hasHeader && !hasTrailingNewline,
	}, nil
}

// FormatSource serializes a Document into Databricks SOURCE text.
// Outputs are omitted because the SOURCE format has none.
// Cells that cannot be represented in SOURCE without losing data (raw cells,
// attachments, or an unescaped separator line) are refused with the 1-based
// cell number.
func FormatSource(doc Document) ([]byte, error) {
	if !doc.Language.Valid() {
		return nil, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, doc.Language)
	}
	prefix := doc.Language.CommentPrefix()
	sepLine := prefix + separatorSuffix

	var buf bytes.Buffer
	buf.WriteString(prefix)
	buf.WriteString(headerSuffix)
	if len(doc.Cells) > 0 || !doc.NoTrailingNewline {
		buf.WriteByte('\n')
	}

	for i, cell := range doc.Cells {
		if cell.CellType == "raw" {
			return nil, fmt.Errorf("%w: cell %d is a raw cell", ErrUnsupportedConversion, i+1)
		}
		if len(cell.Attachments) > 0 {
			return nil, fmt.Errorf("%w: cell %d has attachments", ErrUnsupportedConversion, i+1)
		}
		if i > 0 {
			buf.WriteByte('\n')
			buf.WriteString(sepLine)
			buf.WriteByte('\n')
		}
		src := normalizeNewlines(cell.Source)
		if isMagicCell(cell) {
			writeMagicCell(&buf, prefix, src, cell.LeadingBlanks, cell.TrailingBlanks)
		} else {
			if containsUnescapedSeparator(src, doc.Language, sepLine) {
				return nil, fmt.Errorf("%w: cell %d contains a line that looks like a cell separator", ErrUnsupportedConversion, i+1)
			}
			buf.WriteString(src)
		}
	}
	if len(doc.Cells) > 0 && !doc.NoTrailingNewline {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// ParseDocument decodes DataWell's stored JSON notebook bytes.
func ParseDocument(raw []byte) (Document, error) {
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, err
	}
	if !doc.Language.Valid() {
		return Document{}, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, doc.Language)
	}
	return doc, nil
}

// EncodeDocument encodes a Document into DataWell's stored JSON bytes.
func EncodeDocument(doc Document) ([]byte, error) {
	if !doc.Language.Valid() {
		return nil, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, doc.Language)
	}
	return json.Marshal(doc)
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// containsUnescapedSeparator reports whether src contains a line outside a
// multiline string literal that would be parsed as a cell separator.
func containsUnescapedSeparator(src string, lang Language, sepLine string) bool {
	if src == "" {
		return false
	}
	var delim string
	for _, line := range strings.Split(src, "\n") {
		if delim == "" && strings.TrimRight(line, " \t") == sepLine {
			return true
		}
		if lang == LanguagePython || lang == LanguageScala {
			delim = advanceMultilineStringState(line, delim, lang)
		}
	}
	return false
}

// splitSourceCells splits lines on sepLine while ignoring separator lines that
// appear inside multiline string literals (Python/Scala triple quotes).
func splitSourceCells(lines []string, lang Language, sepLine string) [][]string {
	var chunks [][]string
	var current []string
	var delim string // `"""` or `'''` when inside a multiline string literal

	for _, line := range lines {
		if delim == "" && strings.TrimRight(line, " \t") == sepLine {
			chunks = append(chunks, current)
			current = nil
			continue
		}
		current = append(current, line)
		if lang == LanguagePython || lang == LanguageScala {
			delim = advanceMultilineStringState(line, delim, lang)
		}
	}
	chunks = append(chunks, current)
	return chunks
}

// advanceMultilineStringState tracks whether a line opens or closes a triple-quoted
// string literal in Python (double or single triple quotes) or Scala.
func advanceMultilineStringState(line, delim string, lang Language) string {
	i := 0
	n := len(line)
	for i < n {
		if delim != "" {
			if lang == LanguagePython && line[i] == '\\' {
				i += 2
				continue
			}
			if strings.HasPrefix(line[i:], delim) {
				i += len(delim)
				delim = ""
				continue
			}
			i++
			continue
		}
		// Outside a multiline string: stop scanning at a line comment.
		if lang == LanguagePython && line[i] == '#' {
			break
		}
		if lang == LanguageScala && i+1 < n && line[i] == '/' && line[i+1] == '/' {
			break
		}
		if strings.HasPrefix(line[i:], `"""`) {
			delim = `"""`
			i += 3
			continue
		}
		if lang == LanguagePython && strings.HasPrefix(line[i:], `'''`) {
			delim = `'''`
			i += 3
			continue
		}
		// Skip single-line quoted strings so a triple quote inside `"..."` doesn't open multiline state.
		if line[i] == '"' || (lang == LanguagePython && line[i] == '\'') {
			q := line[i]
			i++
			for i < n {
				if line[i] == '\\' {
					i += 2
					continue
				}
				if line[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		i++
	}
	return delim
}

func parseSourceCell(lines []string, prefix string) Cell {
	if len(lines) == 0 {
		return Cell{CellType: "code", Source: ""}
	}
	magicLead := prefix + magicSuffix
	magicSpace := magicLead + " "

	// Standard Databricks exports often place blank separator lines before and
	// after `<prefix> COMMAND ----------`. Ignore leading/trailing blank lines
	// when checking whether a cell is a MAGIC cell, and record their counts so
	// Source -> Source round-trips preserve the exact text.
	start, end := 0, len(lines)
	for start < end && lines[start] == "" {
		start++
	}
	for end > start && lines[end-1] == "" {
		end--
	}

	allMagic := start < end
	for i := start; i < end; i++ {
		line := lines[i]
		if line != magicLead && !strings.HasPrefix(line, magicSpace) {
			allMagic = false
			break
		}
	}
	if !allMagic {
		return Cell{
			CellType: "code",
			Source:   strings.Join(lines, "\n"),
		}
	}

	trimmed := lines[start:end]
	stripped := make([]string, len(trimmed))
	for i, line := range trimmed {
		if strings.HasPrefix(line, magicSpace) {
			stripped[i] = strings.TrimPrefix(line, magicSpace)
		} else {
			stripped[i] = ""
		}
	}
	src := strings.Join(stripped, "\n")
	cellType := "code"
	first := strings.TrimSpace(stripped[0])
	if first == "%md" || strings.HasPrefix(first, "%md ") || first == "%md-sandbox" {
		cellType = "markdown"
	}
	return Cell{
		CellType:       cellType,
		Magic:          true,
		LeadingBlanks:  start,
		TrailingBlanks: len(lines) - end,
		Source:         src,
	}
}

func isMagicCell(cell Cell) bool {
	return cell.Magic || cell.CellType == "markdown"
}

func writeMagicCell(buf *bytes.Buffer, prefix, src string, leadingBlanks, trailingBlanks int) {
	for range leadingBlanks {
		buf.WriteByte('\n')
	}
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		if i > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(prefix)
		buf.WriteString(magicSuffix)
		if line != "" {
			buf.WriteByte(' ')
			buf.WriteString(line)
		}
	}
	for range trailingBlanks {
		buf.WriteByte('\n')
	}
}
