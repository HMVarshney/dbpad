// Package dataexport serializes result rows (CSV, TSV, JSON, JSON Lines, SQL
// INSERT, Markdown) for "Export data" and "Copy as". The web UI has a TypeScript
// twin (web/src/components/exportFormats.ts) used for the rows the grid holds;
// both are checked against the same golden files in testdata/.
package dataexport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Format is an output format.
type Format string

const (
	CSV      Format = "csv"
	TSV      Format = "tsv"
	JSON     Format = "json"
	JSONL    Format = "jsonl"
	SQL      Format = "sql"
	Markdown Format = "markdown"
)

// Dialect decides SQL quoting.
type Dialect string

const (
	Postgres   Dialect = "postgres"
	ClickHouse Dialect = "clickhouse"
)

// Options configure a Writer.
type Options struct {
	Format Format
	// NullAsBackslashN writes NULL as \N in CSV and TSV (empty otherwise).
	NullAsBackslashN bool
	// TableName is the INSERT target: "schema.table", "table" or "" (= exported).
	TableName string
	Dialect   Dialect
}

// ValidFormat reports a known format name.
func ValidFormat(format Format) bool {
	switch format {
	case CSV, TSV, JSON, JSONL, SQL, Markdown:
		return true
	}
	return false
}

// Writer streams rows to an io.Writer.
type Writer struct {
	out         io.Writer
	options     Options
	columns     []string
	rowsWritten int64
	err         error
}

// NewWriter returns a writer; call Begin, Row* and End.
func NewWriter(out io.Writer, options Options) *Writer {
	if options.Dialect == "" {
		options.Dialect = Postgres
	}
	return &Writer{out: out, options: options}
}

func (writer *Writer) write(text string) {
	if writer.err == nil {
		_, writer.err = io.WriteString(writer.out, text)
	}
}

// RowsWritten is the number of rows written so far.
func (writer *Writer) RowsWritten() int64 { return writer.rowsWritten }

// Begin writes the header part.
func (writer *Writer) Begin(columns []string) error {
	writer.columns = columns
	switch writer.options.Format {
	case CSV:
		fields := make([]string, len(columns))
		for index, name := range columns {
			fields[index] = csvField(name)
		}
		writer.write(strings.Join(fields, ",") + "\r\n")
	case TSV:
		fields := make([]string, len(columns))
		for index, name := range columns {
			fields[index] = tsvText(name)
		}
		writer.write(strings.Join(fields, "\t") + "\n")
	case JSON:
		writer.write("[")
	case Markdown:
		header := make([]string, len(columns))
		divider := make([]string, len(columns))
		for index, name := range columns {
			header[index] = markdownText(name)
			divider[index] = "---"
		}
		writer.write("| " + strings.Join(header, " | ") + " |\n| " + strings.Join(divider, " | ") + " |\n")
	}
	return writer.err
}

// Row writes one row.
func (writer *Writer) Row(values []any) error {
	switch writer.options.Format {
	case CSV:
		fields := make([]string, len(values))
		for index, value := range values {
			text, isNull := cellText(value)
			switch {
			case isNull && writer.options.NullAsBackslashN:
				fields[index] = `\N`
			case isNull:
				fields[index] = ""
			default:
				fields[index] = csvField(text)
			}
		}
		writer.write(strings.Join(fields, ",") + "\r\n")
	case TSV:
		fields := make([]string, len(values))
		for index, value := range values {
			text, isNull := cellText(value)
			switch {
			case isNull && writer.options.NullAsBackslashN:
				fields[index] = `\N`
			case isNull:
				fields[index] = ""
			default:
				fields[index] = tsvText(text)
			}
		}
		writer.write(strings.Join(fields, "\t") + "\n")
	case JSON:
		if writer.rowsWritten == 0 {
			writer.write("\n  ")
		} else {
			writer.write(",\n  ")
		}
		writer.write(writer.objectText(values))
	case JSONL:
		writer.write(writer.objectText(values) + "\n")
	case SQL:
		literals := make([]string, len(values))
		for index, value := range values {
			literals[index] = sqlLiteral(value, writer.options.Dialect)
		}
		names := make([]string, len(writer.columns))
		for index, name := range writer.columns {
			names[index] = quoteIdentifier(name, writer.options.Dialect)
		}
		writer.write("INSERT INTO " + qualifiedTable(writer.options.TableName, writer.options.Dialect) +
			" (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(literals, ", ") + ");\n")
	case Markdown:
		fields := make([]string, len(values))
		for index, value := range values {
			text, isNull := cellText(value)
			if isNull {
				text = "NULL"
			}
			fields[index] = markdownText(text)
		}
		writer.write("| " + strings.Join(fields, " | ") + " |\n")
	}
	writer.rowsWritten++
	return writer.err
}

// End writes the trailer.
func (writer *Writer) End() error {
	if writer.options.Format == JSON {
		if writer.rowsWritten == 0 {
			writer.write("]\n")
		} else {
			writer.write("\n]\n")
		}
	}
	return writer.err
}

func jsonText(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return strconv.Quote(fmt.Sprint(value))
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

func (writer *Writer) objectText(values []any) string {
	var builder strings.Builder
	builder.WriteByte('{')
	for index, name := range writer.columns {
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(jsonText(name))
		builder.WriteByte(':')
		builder.WriteString(jsonText(values[index]))
	}
	builder.WriteByte('}')
	return builder.String()
}

// cellText is a cell's plain text. Containers become compact JSON.
func cellText(value any) (text string, isNull bool) {
	switch typed := value.(type) {
	case nil:
		return "", true
	case string:
		return typed, false
	case bool:
		return strconv.FormatBool(typed), false
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), false
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32), false
	case json.Number:
		return typed.String(), false
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(typed), false
	}
	return jsonText(value), false
}

func csvField(text string) string {
	if !strings.ContainsAny(text, ",\"\r\n") {
		return text
	}
	return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
}

func tsvText(text string) string {
	if !strings.ContainsAny(text, "\t\r\n") {
		return text
	}
	return strings.NewReplacer("\t", `\t`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`).Replace(text)
}

func markdownText(text string) string {
	return strings.NewReplacer("|", `\|`, "\r\n", "<br>", "\n", "<br>", "\r", "<br>").Replace(text)
}

func quoteIdentifier(name string, dialect Dialect) string {
	if dialect == ClickHouse {
		return "`" + strings.NewReplacer(`\`, `\\`, "`", "\\`").Replace(name) + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// qualifiedTable quotes "schema.table" part by part; empty means "exported".
func qualifiedTable(tableName string, dialect Dialect) string {
	if tableName == "" {
		tableName = "exported"
	}
	parts := strings.Split(tableName, ".")
	for index, part := range parts {
		parts[index] = quoteIdentifier(part, dialect)
	}
	return strings.Join(parts, ".")
}

func sqlLiteral(value any, dialect Dialect) string {
	text, isNull := cellText(value)
	if isNull {
		return "NULL"
	}
	switch value.(type) {
	case bool, float64, float32, json.Number, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return text
	}
	if dialect == ClickHouse {
		return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(text) + "'"
	}
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}
