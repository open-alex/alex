package feishu

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/say"
)

const csvMediaType = "text/csv"

var (
	errCSVFormat = say.Errorf("CSV 格式无效，请用 UTF-8 编码并检查引号和每行的列数")
	errCSVRecord = say.Errorf("CSV 单条记录超过 1 MiB，请拆短后再发")
)

// CSV files from desktop spreadsheets and Feishu often carry only a
// generic type. Never treat other binary files as CSV based on MIME alone.
// A conflicting type must not bypass validation through the image path.
func csvAttachment(name, raw string) (bool, error) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	kind := strings.ToLower(strings.TrimSpace(strings.SplitN(raw, ";", 2)[0]))
	switch kind {
	case csvMediaType, "application/csv", "text/x-csv", "application/x-csv", "text/comma-separated-values":
		if ext != "" && ext != ".csv" && ext != ".txt" {
			return false, errCSVFormat
		}
	case "", "application/octet-stream", "binary/octet-stream", "application/vnd.ms-excel", "text/plain":
		if ext != ".csv" {
			return false, nil
		}
	default:
		if ext == ".csv" {
			return false, errCSVFormat
		}
		return false, nil
	}
	if raw != "" {
		_, params, err := mime.ParseMediaType(raw)
		charset := strings.ToLower(params["charset"])
		if charset == "binary" && (kind == "application/octet-stream" || kind == "binary/octet-stream") {
			charset = ""
		}
		if err != nil || charset != "" && charset != "utf-8" && charset != "utf8" && charset != "us-ascii" {
			return false, errCSVFormat
		}
	}
	return true, nil
}

// Validate a read-only view of the bounded temporary asset, leaving its
// bytes (including BOM, quoting and line endings) and digest untouched.
// The asset size policy applies to the entire table. Bound a single record
// separately so a malformed quote cannot make the parser buffer the file.
func checkCSV(src io.Reader) error {
	const maxRecord = 1 << 20
	input := bufio.NewReader(src)
	head, err := input.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if bom := []byte{0xef, 0xbb, 0xbf}; bytes.HasPrefix(head, bom) {
		head = head[len(bom):]
		_, _ = input.Discard(len(bom))
	}
	if !strings.HasPrefix(http.DetectContentType(head), "text/plain") {
		return errCSVFormat
	}
	window := &io.LimitedReader{R: input}
	reader := csv.NewReader(window)
	reader.ReuseRecord = true
	records := 0
	for {
		window.N = maxRecord + 1
		before := reader.InputOffset()
		row, err := reader.Read()
		if reader.InputOffset()-before > maxRecord {
			return errCSVRecord
		}
		if errors.Is(err, io.EOF) && records > 0 {
			return nil
		}
		if err != nil {
			return errCSVFormat
		}
		for _, field := range row {
			if !utf8.ValidString(field) || strings.IndexFunc(field, func(r rune) bool {
				return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
			}) >= 0 {
				return errCSVFormat
			}
		}
		records++
	}
}
