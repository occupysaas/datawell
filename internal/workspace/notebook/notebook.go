// Package notebook reads and writes notebook documents without a database.
//
// Notebooks are stored in DataWell as raw UTF-8 Jupyter nbformat v4 JSON bytes
// (not PostgreSQL jsonb) so that U+0000 characters, key order, IDs, metadata,
// attachments, outputs, and unknown fields survive round-tripping untouched.
//
// Sources:
//   - Jupyter nbformat v4 specification: https://github.com/jupyter/nbformat
//     at commit cfb73afdd2a7f358953f2a34f747fd0d0e9d6288 (BSD-3-Clause).
//   - Databricks SOURCE format (Python, SQL, Scala, R): Databricks public
//     documentation ("Export and import Databricks notebooks" and
//     "Develop code in Databricks notebooks").
package notebook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Language is the primary language of a notebook version.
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

// NbformatLanguageName returns the lowercase nbformat language_info.name for l.
func (l Language) NbformatLanguageName() string {
	switch l {
	case LanguagePython:
		return "python"
	case LanguageSQL:
		return "sql"
	case LanguageScala:
		return "scala"
	case LanguageR:
		return "r"
	default:
		return "python"
	}
}

const (
	headerSuffix    = " Databricks notebook source"
	separatorSuffix = " COMMAND ----------"
	magicSuffix     = " MAGIC"

	// MaxSourceExportBytes bounds the total bytes FormatSource may produce,
	// checked before writing so untrusted metadata cannot amplify a tiny
	// notebook into huge allocations.
	MaxSourceExportBytes = 10 << 20
)

var (
	// ErrInvalidNotebook reports a malformed notebook payload.
	ErrInvalidNotebook = errors.New("invalid notebook document")
	// ErrUnsupportedConversion reports a conversion that would lose cell data
	// or exceed output limits.
	ErrUnsupportedConversion = errors.New("cannot convert notebook without losing data")
)

type datawellDocMeta struct {
	NoTrailingNewline bool `json:"no_trailing_newline,omitempty"`
}

type datawellCellMeta struct {
	Magic          bool   `json:"magic,omitempty"`
	PlainCode      bool   `json:"plain_code,omitempty"`
	MagicHeader    string `json:"magic_header,omitempty"`
	InlineHeader   bool   `json:"inline_header,omitempty"`
	EmptyBody      bool   `json:"empty_body,omitempty"`
	LeadingBlanks  int    `json:"leading_blanks,omitempty"`
	TrailingBlanks int    `json:"trailing_blanks,omitempty"`
}

// nbformat v4 structures used when generating nbformat 4.5 JSON from SOURCE.
type nbv4Document struct {
	NBFormat      int            `json:"nbformat"`
	NBFormatMinor int            `json:"nbformat_minor"`
	Metadata      map[string]any `json:"metadata"`
	Cells         []nbv4Cell     `json:"cells"`
}

type nbv4Cell struct {
	ID             string         `json:"id"`
	CellType       string         `json:"cell_type"`
	Metadata       map[string]any `json:"metadata"`
	Source         []string       `json:"source"`
	Outputs        []any          `json:"outputs,omitempty"`
	ExecutionCount *int           `json:"execution_count,omitempty"`
	includeCode    bool
}

// MarshalJSON ensures code cells always emit "outputs": [] and
// "execution_count": null as required by the nbformat 4.5 schema.
func (c nbv4Cell) MarshalJSON() ([]byte, error) {
	if c.includeCode {
		type codeCell struct {
			ID             string         `json:"id"`
			CellType       string         `json:"cell_type"`
			Metadata       map[string]any `json:"metadata"`
			Source         []string       `json:"source"`
			Outputs        []any          `json:"outputs"`
			ExecutionCount *int           `json:"execution_count"`
		}
		outputs := c.Outputs
		if outputs == nil {
			outputs = []any{}
		}
		return json.Marshal(codeCell{
			ID:             c.ID,
			CellType:       c.CellType,
			Metadata:       c.Metadata,
			Source:         c.Source,
			Outputs:        outputs,
			ExecutionCount: c.ExecutionCount,
		})
	}
	type textCell struct {
		ID       string         `json:"id"`
		CellType string         `json:"cell_type"`
		Metadata map[string]any `json:"metadata"`
		Source   []string       `json:"source"`
	}
	return json.Marshal(textCell{
		ID:       c.ID,
		CellType: c.CellType,
		Metadata: c.Metadata,
		Source:   c.Source,
	})
}

// IsNbformat4JSON reports whether raw is a JSON object with integer nbformat == 4.
func IsNbformat4JSON(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return false
	}
	nbRaw, ok := top["nbformat"]
	if !ok {
		return false
	}
	v, ok := parseExactInt(nbRaw)
	return ok && v == 4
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

// ParseJupyter validates a Jupyter nbformat v4 JSON document and returns the
// original bytes unchanged (preserving key order, unknown fields, cell IDs,
// metadata, attachments, outputs, and U+0000) along with the resolved notebook
// language.
func ParseJupyter(raw []byte, explicitLang Language) ([]byte, Language, error) {
	if !utf8.Valid(raw) {
		return nil, "", fmt.Errorf("%w: Jupyter notebook must be valid UTF-8", ErrInvalidNotebook)
	}
	if explicitLang != "" && !explicitLang.Valid() {
		return nil, "", fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, explicitLang)
	}
	top, err := decodeJSONObject(raw)
	if err != nil {
		return nil, "", fmt.Errorf("%w: Jupyter notebook must be a JSON object", ErrInvalidNotebook)
	}

	nbRaw, ok := top["nbformat"]
	if !ok {
		return nil, "", fmt.Errorf("%w: missing nbformat", ErrInvalidNotebook)
	}
	nbMajor, ok := parseExactInt(nbRaw)
	if !ok || nbMajor != 4 {
		return nil, "", fmt.Errorf("%w: nbformat must be 4", ErrInvalidNotebook)
	}

	minorRaw, ok := top["nbformat_minor"]
	if !ok {
		return nil, "", fmt.Errorf("%w: missing nbformat_minor", ErrInvalidNotebook)
	}
	nbMinor, ok := parseExactInt(minorRaw)
	if !ok || nbMinor < 0 {
		return nil, "", fmt.Errorf("%w: nbformat_minor must be a non-negative integer", ErrInvalidNotebook)
	}

	metaRaw, ok := top["metadata"]
	if !ok {
		return nil, "", fmt.Errorf("%w: missing metadata object", ErrInvalidNotebook)
	}
	metaObj, err := decodeJSONObject(metaRaw)
	if err != nil {
		return nil, "", fmt.Errorf("%w: metadata must be a JSON object", ErrInvalidNotebook)
	}

	cellsRaw, ok := top["cells"]
	if !ok {
		return nil, "", fmt.Errorf("%w: missing cells array", ErrInvalidNotebook)
	}
	var rawCells []json.RawMessage
	if err := json.Unmarshal(cellsRaw, &rawCells); err != nil || rawCells == nil {
		return nil, "", fmt.Errorf("%w: cells must be a JSON array", ErrInvalidNotebook)
	}

	for i, rc := range rawCells {
		if err := validateJupyterCell(rc, i+1); err != nil {
			return nil, "", err
		}
	}

	lang := explicitLang
	if lang == "" {
		lang = detectJupyterLanguage(metaObj)
	}
	// Preserve the original validated bytes untouched so key order, unknown
	// fields, U+0000 escapes, IDs, metadata, attachments, and outputs survive
	// Jupyter -> Jupyter round-trips identically.
	out := make([]byte, len(raw))
	copy(out, raw)
	return out, lang, nil
}

func validateJupyterCell(raw json.RawMessage, num int) error {
	obj, err := decodeJSONObject(raw)
	if err != nil {
		return fmt.Errorf("%w: cell %d must be a JSON object", ErrInvalidNotebook, num)
	}
	ctRaw, ok := obj["cell_type"]
	if !ok {
		return fmt.Errorf("%w: cell %d is missing cell_type", ErrInvalidNotebook, num)
	}
	var cellType string
	if err := json.Unmarshal(ctRaw, &cellType); err != nil || cellType == "" {
		return fmt.Errorf("%w: cell %d cell_type must be a non-empty string", ErrInvalidNotebook, num)
	}
	if idRaw, ok := obj["id"]; ok {
		var id string
		if err := json.Unmarshal(idRaw, &id); err != nil || id == "" {
			return fmt.Errorf("%w: cell %d id must be a non-empty string", ErrInvalidNotebook, num)
		}
	}
	if metaRaw, ok := obj["metadata"]; ok {
		if _, err := decodeJSONObject(metaRaw); err != nil {
			return fmt.Errorf("%w: cell %d metadata must be a JSON object", ErrInvalidNotebook, num)
		}
	} else if cellType == "code" || cellType == "markdown" || cellType == "raw" {
		return fmt.Errorf("%w: cell %d is missing metadata", ErrInvalidNotebook, num)
	}

	if srcRaw, ok := obj["source"]; ok {
		if _, err := decodeMultilineString(srcRaw); err != nil {
			return fmt.Errorf("%w: cell %d source must be a string or array of strings", ErrInvalidNotebook, num)
		}
	} else if cellType == "code" || cellType == "markdown" || cellType == "raw" {
		return fmt.Errorf("%w: cell %d is missing source", ErrInvalidNotebook, num)
	}

	if attRaw, ok := obj["attachments"]; ok {
		if _, err := decodeJSONObject(attRaw); err != nil {
			return fmt.Errorf("%w: cell %d attachments must be a JSON object", ErrInvalidNotebook, num)
		}
	}

	if cellType == "code" {
		if outRaw, ok := obj["outputs"]; ok {
			var outs []json.RawMessage
			if err := json.Unmarshal(outRaw, &outs); err != nil || outs == nil {
				return fmt.Errorf("%w: cell %d outputs must be an array", ErrInvalidNotebook, num)
			}
			for j, o := range outs {
				oObj, err := decodeJSONObject(o)
				if err != nil {
					return fmt.Errorf("%w: cell %d output %d must be a JSON object", ErrInvalidNotebook, num, j+1)
				}
				otRaw, ok := oObj["output_type"]
				if !ok {
					return fmt.Errorf("%w: cell %d output %d is missing output_type", ErrInvalidNotebook, num, j+1)
				}
				var ot string
				if err := json.Unmarshal(otRaw, &ot); err != nil || ot == "" {
					return fmt.Errorf("%w: cell %d output %d output_type must be a non-empty string", ErrInvalidNotebook, num, j+1)
				}
			}
		}
		if ecRaw, ok := obj["execution_count"]; ok && string(bytes.TrimSpace(ecRaw)) != "null" {
			n, ok := parseExactInt(ecRaw)
			if !ok || n < 0 {
				return fmt.Errorf("%w: cell %d execution_count must be null or a non-negative integer", ErrInvalidNotebook, num)
			}
		}
	}
	return nil
}

func detectJupyterLanguage(meta map[string]json.RawMessage) Language {
	if liRaw, ok := meta["language_info"]; ok {
		if li, err := decodeJSONObject(liRaw); err == nil {
			if nameRaw, ok := li["name"]; ok {
				var name string
				if json.Unmarshal(nameRaw, &name) == nil {
					if l, matched := matchLanguageName(name); matched {
						return l
					}
				}
			}
		}
	}
	if ksRaw, ok := meta["kernelspec"]; ok {
		if ks, err := decodeJSONObject(ksRaw); err == nil {
			for _, key := range []string{"language", "name"} {
				if vRaw, ok := ks[key]; ok {
					var val string
					if json.Unmarshal(vRaw, &val) == nil {
						if l, matched := matchLanguageName(val); matched {
							return l
						}
					}
				}
			}
		}
	}
	return LanguagePython
}

func matchLanguageName(raw string) (Language, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "python", "python3", "python2", "pyspark":
		return LanguagePython, true
	case "sql", "sparksql":
		return LanguageSQL, true
	case "scala", "almond", "spylon-kernel":
		return LanguageScala, true
	case "r", "ir", "sparkr":
		return LanguageR, true
	default:
		return "", false
	}
}

// ParseSource parses a Databricks SOURCE text file and encodes it as Jupyter
// nbformat 4.5 JSON bytes.
//
// Rules derived from Databricks' public notebook source documentation:
//   - Line endings are normalized from CRLF/CR to LF.
//   - An optional first line `<prefix> Databricks notebook source` is consumed.
//   - Cells are separated by `<prefix> COMMAND ----------` lines outside
//     multiline string literals.
//   - Inside a cell, lines prefixed with `<prefix> MAGIC ` (or `<prefix> MAGIC`
//     for blank lines) represent magic cells (e.g. `%md`, `%sql`, `%scala`, `%r`,
//     `%python`, `%sh`, `%fs`, `%run`).
func ParseSource(raw []byte, lang Language) ([]byte, error) {
	if !lang.Valid() {
		return nil, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, lang)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: source is not valid UTF-8", ErrInvalidNotebook)
	}

	prefix := lang.CommentPrefix()
	headerLine := prefix + headerSuffix
	sepLine := prefix + separatorSuffix

	text := normalizeNewlines(string(raw))
	docMeta := map[string]any{
		"language_info": map[string]any{
			"name": lang.NbformatLanguageName(),
		},
	}

	if text == "" {
		return marshalNBV4(nbv4Document{
			NBFormat:      4,
			NBFormatMinor: 5,
			Metadata:      docMeta,
			Cells:         []nbv4Cell{},
		})
	}

	lines := strings.Split(text, "\n")
	hasTrailingNewline := strings.HasSuffix(text, "\n")
	if hasTrailingNewline && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	start := 0
	if len(lines) > 0 && strings.TrimRight(lines[0], " \t") == headerLine {
		start = 1
	}

	if !hasTrailingNewline {
		docMeta["datawell"] = datawellDocMeta{NoTrailingNewline: true}
	}

	bodyLines := lines[start:]
	if len(bodyLines) == 0 {
		return marshalNBV4(nbv4Document{
			NBFormat:      4,
			NBFormatMinor: 5,
			Metadata:      docMeta,
			Cells:         []nbv4Cell{},
		})
	}

	chunks := splitSourceCells(bodyLines, lang, sepLine)
	cells := make([]nbv4Cell, 0, len(chunks))
	for i, chunk := range chunks {
		cells = append(cells, parseSourceCell(chunk, prefix, i+1))
	}

	return marshalNBV4(nbv4Document{
		NBFormat:      4,
		NBFormatMinor: 5,
		Metadata:      docMeta,
		Cells:         cells,
	})
}

func marshalNBV4(doc nbv4Document) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// FormatJupyter validates and returns the stored nbformat v4 JSON bytes as-is.
func FormatJupyter(stored []byte) ([]byte, error) {
	if _, _, err := ParseJupyter(stored, ""); err != nil {
		return nil, err
	}
	out := make([]byte, len(stored))
	copy(out, stored)
	return out, nil
}

// FormatSource converts stored Jupyter nbformat v4 JSON bytes into Databricks
// SOURCE text for lang.
//
// Conversion rules:
//   - Source -> Source preserves the same text (apart from line endings).
//   - Jupyter -> Source omits outputs, which the SOURCE format does not have,
//     and emits code cells starting with a Databricks language marker (%sql,
//     %python, %scala, %r, %md, %sh, %fs, %run, etc.) as MAGIC lines.
//   - Raw cells, unrecognized cell types, non-empty attachments, an unescaped
//     separator line, or an unclosed multiline string before another cell are
//     refused with the 1-based cell number.
//   - Total exported size is checked before writing against MaxSourceExportBytes,
//     and negative or out-of-bounds blank counts are refused.
func FormatSource(stored []byte, lang Language) ([]byte, error) {
	if !lang.Valid() {
		return nil, fmt.Errorf("%w: unsupported language %q", ErrInvalidNotebook, lang)
	}
	top, err := decodeJSONObject(stored)
	if err != nil {
		return nil, fmt.Errorf("%w: stored notebook is not a JSON object", ErrInvalidNotebook)
	}
	var docMeta datawellDocMeta
	if metaRaw, ok := top["metadata"]; ok {
		if metaObj, err := decodeJSONObject(metaRaw); err == nil {
			if dwRaw, ok := metaObj["datawell"]; ok {
				_ = json.Unmarshal(dwRaw, &docMeta)
			}
		}
	}
	cellsRaw, ok := top["cells"]
	if !ok {
		return nil, fmt.Errorf("%w: missing cells array", ErrInvalidNotebook)
	}
	var rawCells []json.RawMessage
	if err := json.Unmarshal(cellsRaw, &rawCells); err != nil {
		return nil, fmt.Errorf("%w: invalid cells array", ErrInvalidNotebook)
	}

	prefix := lang.CommentPrefix()
	sepLine := prefix + separatorSuffix

	totalBytes := len(prefix) + len(headerSuffix)
	headerNewline := len(rawCells) > 0 || !docMeta.NoTrailingNewline
	if headerNewline {
		totalBytes++
	}
	finalNewline := len(rawCells) > 0 && !docMeta.NoTrailingNewline
	if finalNewline {
		totalBytes++
	}
	if totalBytes > MaxSourceExportBytes {
		return nil, fmt.Errorf("%w: exported SOURCE exceeds %d byte limit", ErrUnsupportedConversion, MaxSourceExportBytes)
	}

	type preparedCell struct {
		asMagic        bool
		text           string
		leadingBlanks  int
		trailingBlanks int
	}
	prepared := make([]preparedCell, len(rawCells))

	for i, rc := range rawCells {
		cellNum := i + 1
		obj, err := decodeJSONObject(rc)
		if err != nil {
			return nil, fmt.Errorf("%w: cell %d is not a JSON object", ErrInvalidNotebook, cellNum)
		}
		var cellType string
		if ctRaw, ok := obj["cell_type"]; ok {
			_ = json.Unmarshal(ctRaw, &cellType)
		}
		switch cellType {
		case "raw":
			return nil, fmt.Errorf("%w: cell %d is a raw cell and cannot be exported to SOURCE", ErrUnsupportedConversion, cellNum)
		case "code", "markdown":
		default:
			return nil, fmt.Errorf("%w: cell %d has unsupported cell_type %q and cannot be exported to SOURCE", ErrUnsupportedConversion, cellNum, cellType)
		}
		if attRaw, ok := obj["attachments"]; ok {
			if attObj, err := decodeJSONObject(attRaw); err == nil && len(attObj) > 0 {
				return nil, fmt.Errorf("%w: cell %d has attachments and cannot be exported to SOURCE", ErrUnsupportedConversion, cellNum)
			}
		}

		src := ""
		if srcRaw, ok := obj["source"]; ok {
			src, err = decodeMultilineString(srcRaw)
			if err != nil {
				return nil, fmt.Errorf("%w: cell %d source is invalid", ErrInvalidNotebook, cellNum)
			}
		}
		src = normalizeNewlines(src)

		var dwCell datawellCellMeta
		if metaRaw, ok := obj["metadata"]; ok {
			if metaObj, err := decodeJSONObject(metaRaw); err == nil {
				if dwRaw, ok := metaObj["datawell"]; ok {
					_ = json.Unmarshal(dwRaw, &dwCell)
				}
			}
		}
		if dwCell.LeadingBlanks < 0 || dwCell.LeadingBlanks > MaxSourceExportBytes {
			return nil, fmt.Errorf("%w: cell %d has invalid leading_blanks", ErrUnsupportedConversion, cellNum)
		}
		if dwCell.TrailingBlanks < 0 || dwCell.TrailingBlanks > MaxSourceExportBytes {
			return nil, fmt.Errorf("%w: cell %d has invalid trailing_blanks", ErrUnsupportedConversion, cellNum)
		}

		if i > 0 {
			totalBytes += 1 + len(sepLine) + 1
		}

		var p preparedCell
		if cellType == "markdown" {
			p = preparedCell{
				asMagic:        true,
				text:           formatMarkdownCellText(src, dwCell),
				leadingBlanks:  dwCell.LeadingBlanks,
				trailingBlanks: dwCell.TrailingBlanks,
			}
		} else if dwCell.Magic || (!dwCell.PlainCode && startsWithLanguageMarker(src)) {
			p = preparedCell{
				asMagic:        true,
				text:           src,
				leadingBlanks:  dwCell.LeadingBlanks,
				trailingBlanks: dwCell.TrailingBlanks,
			}
		} else {
			if err := validateCodeCellForSource(src, lang, sepLine, i < len(rawCells)-1, cellNum); err != nil {
				return nil, err
			}
			p = preparedCell{asMagic: false, text: src}
		}

		if p.asMagic {
			totalBytes += magicCellSize(prefix, p.text, p.leadingBlanks, p.trailingBlanks)
		} else {
			totalBytes += len(p.text)
		}
		if totalBytes > MaxSourceExportBytes {
			return nil, fmt.Errorf("%w: exported SOURCE exceeds %d byte limit", ErrUnsupportedConversion, MaxSourceExportBytes)
		}
		prepared[i] = p
	}

	var buf bytes.Buffer
	buf.Grow(totalBytes)
	buf.WriteString(prefix)
	buf.WriteString(headerSuffix)
	if headerNewline {
		buf.WriteByte('\n')
	}
	for i, p := range prepared {
		if i > 0 {
			buf.WriteByte('\n')
			buf.WriteString(sepLine)
			buf.WriteByte('\n')
		}
		if p.asMagic {
			writeMagicCell(&buf, prefix, p.text, p.leadingBlanks, p.trailingBlanks)
		} else {
			buf.WriteString(p.text)
		}
	}
	if finalNewline {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func isValidMarkdownMagicHeader(h string, inline bool) bool {
	if strings.ContainsAny(h, "\r\n") {
		return false
	}
	trimmed := strings.TrimSpace(h)
	if inline {
		return strings.HasSuffix(h, " ") && (trimmed == "%md" || trimmed == "%md-sandbox")
	}
	return trimmed == "%md" || trimmed == "%md-sandbox"
}

func formatMarkdownCellText(src string, dw datawellCellMeta) string {
	header := "%md"
	hasValidHeader := dw.MagicHeader != "" && isValidMarkdownMagicHeader(dw.MagicHeader, dw.InlineHeader)
	if hasValidHeader {
		header = dw.MagicHeader
	}
	// Only apply inline_header when magic_header is valid and cell has text.
	if dw.InlineHeader && hasValidHeader {
		if src == "" {
			return strings.TrimRight(header, " ")
		}
		return header + src
	}
	// Only honor empty_body when the cell source is actually empty, so custom
	// metadata can never drop real cell text.
	if src == "" && (dw.EmptyBody || !hasValidHeader) {
		return header
	}
	return header + "\n" + src
}

// startsWithLanguageMarker reports whether a code cell starts with a Databricks
// magic command line (such as %sql, %python, %scala, %r, %md, %sh, %fs, %run, %pip).
func startsWithLanguageMarker(src string) bool {
	firstLine, _, _ := strings.Cut(src, "\n")
	trimmed := strings.TrimSpace(firstLine)
	if !strings.HasPrefix(trimmed, "%") {
		return false
	}
	cmd := trimmed
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		cmd = trimmed[:idx]
	}
	switch strings.ToLower(cmd) {
	case "%python", "%sql", "%scala", "%r", "%md", "%md-sandbox", "%sh", "%fs", "%run", "%pip", "%lsmagic", "%skip":
		return true
	default:
		return false
	}
}

func decodeJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("not a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, errors.New("not a JSON object")
	}
	return obj, nil
}

func parseExactInt(raw json.RawMessage) (int, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		c := s[i]
		if i == 0 && c == '-' {
			continue
		}
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func decodeMultilineString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("empty value")
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	if trimmed[0] == '[' {
		var parts []string
		if err := json.Unmarshal(trimmed, &parts); err != nil {
			return "", err
		}
		return strings.Join(parts, ""), nil
	}
	return "", errors.New("expected string or string array")
}

// splitNbformatLines splits a string into nbformat's canonical line array where
// each line keeps its trailing '\n' except the final line when it has none.
func splitNbformatLines(s string) []string {
	if s == "" {
		return []string{}
	}
	raw := strings.SplitAfter(s, "\n")
	if len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	return raw
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// validateCodeCellForSource checks that a plain code cell does not contain an
// unescaped cell separator line AND, when another cell follows, does not leave
// a multiline string literal open (which would swallow the next separator).
func validateCodeCellForSource(src string, lang Language, sepLine string, hasNextCell bool, cellNum int) error {
	var delim string
	if src != "" {
		for _, line := range strings.Split(src, "\n") {
			if delim == "" && strings.TrimRight(line, " \t") == sepLine {
				return fmt.Errorf("%w: cell %d contains a line that looks like a cell separator and cannot be exported to SOURCE", ErrUnsupportedConversion, cellNum)
			}
			if lang == LanguagePython || lang == LanguageScala {
				delim = advanceMultilineStringState(line, delim, lang)
			}
		}
	}
	if hasNextCell && delim != "" {
		return fmt.Errorf("%w: cell %d has an unclosed %s string that would swallow the next cell separator", ErrUnsupportedConversion, cellNum, delim)
	}
	return nil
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

func parseSourceCell(lines []string, prefix string, num int) nbv4Cell {
	cellID := fmt.Sprintf("cell-%d", num)
	if len(lines) == 0 {
		return nbv4Cell{
			ID:          cellID,
			CellType:    "code",
			Metadata:    map[string]any{},
			Source:      []string{},
			includeCode: true,
		}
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
		src := strings.Join(lines, "\n")
		meta := map[string]any{}
		if startsWithLanguageMarker(src) {
			meta["datawell"] = datawellCellMeta{PlainCode: true}
		}
		return nbv4Cell{
			ID:          cellID,
			CellType:    "code",
			Metadata:    meta,
			Source:      splitNbformatLines(src),
			includeCode: true,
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

	dw := datawellCellMeta{
		Magic:          true,
		LeadingBlanks:  start,
		TrailingBlanks: len(lines) - end,
	}

	first := stripped[0]
	firstTrimmed := strings.TrimSpace(first)
	if firstTrimmed == "%md" || firstTrimmed == "%md-sandbox" || strings.HasPrefix(firstTrimmed, "%md ") || strings.HasPrefix(firstTrimmed, "%md-sandbox ") {
		mdSrc := ""
		if firstTrimmed == "%md" || firstTrimmed == "%md-sandbox" {
			dw.MagicHeader = first
			if len(stripped) == 1 {
				dw.EmptyBody = true
			} else {
				mdSrc = strings.Join(stripped[1:], "\n")
			}
		} else {
			marker := "%md "
			if strings.HasPrefix(firstTrimmed, "%md-sandbox ") {
				marker = "%md-sandbox "
			}
			idx := strings.Index(first, marker)
			dw.MagicHeader = first[:idx+len(marker)]
			dw.InlineHeader = true
			rest := append([]string{first[idx+len(marker):]}, stripped[1:]...)
			mdSrc = strings.Join(rest, "\n")
		}
		return nbv4Cell{
			ID:       cellID,
			CellType: "markdown",
			Metadata: map[string]any{"datawell": dw},
			Source:   splitNbformatLines(mdSrc),
		}
	}

	return nbv4Cell{
		ID:          cellID,
		CellType:    "code",
		Metadata:    map[string]any{"datawell": dw},
		Source:      splitNbformatLines(strings.Join(stripped, "\n")),
		includeCode: true,
	}
}

func magicCellSize(prefix, src string, leadingBlanks, trailingBlanks int) int {
	n := leadingBlanks + trailingBlanks
	lines := strings.Split(src, "\n")
	leadLen := len(prefix) + len(magicSuffix)
	for i, line := range lines {
		if i > 0 {
			n++
		}
		n += leadLen
		if line != "" {
			n += 1 + len(line)
		}
	}
	return n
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
