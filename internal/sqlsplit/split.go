// Package sqlsplit splits a SQL buffer into statements on top-level
// semicolons, respecting quotes, comments and Postgres dollar quoting.
package sqlsplit

import "strings"

// Dialect selects the lexical rules.
type Dialect int

const (
	Postgres Dialect = iota
	ClickHouse
)

// Statement is one statement in a buffer. Start and End are byte offsets of
// the trimmed text in the original buffer (End is exclusive).
type Statement struct {
	Text  string
	Start int
	End   int
}

// Split returns the non-empty statements of buffer, in order.
func Split(buffer string, dialect Dialect) []Statement {
	var statements []Statement
	statementStart := 0
	position := 0
	length := len(buffer)

	emit := func(statementEnd int) {
		rawText := buffer[statementStart:statementEnd]
		leadingTrimmed := strings.TrimLeft(rawText, " \t\r\n")
		trimmedText := strings.TrimRight(leadingTrimmed, " \t\r\n")
		if !isOnlyComments(trimmedText, dialect) {
			trimmedStart := statementStart + (len(rawText) - len(leadingTrimmed))
			statements = append(statements, Statement{Text: trimmedText, Start: trimmedStart, End: trimmedStart + len(trimmedText)})
		}
	}

	for position < length {
		character := buffer[position]
		switch {
		case character == '-' && position+1 < length && buffer[position+1] == '-':
			position = skipLineComment(buffer, position)
		case character == '#' && dialect == ClickHouse && (position+1 >= length || buffer[position+1] == ' ' || buffer[position+1] == '!'):
			position = skipLineComment(buffer, position)
		case character == '/' && position+1 < length && buffer[position+1] == '*':
			position = skipBlockComment(buffer, position, dialect == Postgres)
		case character == '\'':
			position = skipQuoted(buffer, position, '\'', dialect == ClickHouse || isEscapeStringPrefix(buffer, position))
		case character == '"':
			position = skipQuoted(buffer, position, '"', dialect == ClickHouse)
		case character == '`' && dialect == ClickHouse:
			position = skipQuoted(buffer, position, '`', true)
		case character == '$' && dialect == Postgres:
			position = skipDollarQuoted(buffer, position)
		case character == ';':
			emit(position)
			position++
			statementStart = position
		default:
			position++
		}
	}
	emit(length)
	return statements
}

// StatementAt returns the statement containing offset, or the nearest
// statement before it when offset sits between statements (e.g. just after a
// semicolon). ok is false when the buffer has no statements.
func StatementAt(buffer string, offset int, dialect Dialect) (statement Statement, ok bool) {
	statements := Split(buffer, dialect)
	if len(statements) == 0 {
		return Statement{}, false
	}
	chosen := statements[0]
	for _, candidate := range statements {
		if candidate.Start <= offset {
			chosen = candidate
		}
		if offset <= candidate.End && offset >= candidate.Start {
			return candidate, true
		}
	}
	return chosen, true
}

func skipLineComment(buffer string, position int) int {
	newlineIndex := strings.IndexByte(buffer[position:], '\n')
	if newlineIndex < 0 {
		return len(buffer)
	}
	return position + newlineIndex + 1
}

func skipBlockComment(buffer string, position int, nested bool) int {
	depth := 0
	length := len(buffer)
	for position < length {
		if position+1 < length && buffer[position] == '/' && buffer[position+1] == '*' {
			if depth == 0 || nested {
				depth++
			}
			position += 2
			continue
		}
		if position+1 < length && buffer[position] == '*' && buffer[position+1] == '/' {
			depth--
			position += 2
			if depth == 0 {
				return position
			}
			continue
		}
		position++
	}
	return length
}

// skipQuoted skips a quoted token starting at position. A doubled quote is
// always an escape; a backslash escapes when backslashEscapes is set.
func skipQuoted(buffer string, position int, quote byte, backslashEscapes bool) int {
	length := len(buffer)
	position++
	for position < length {
		character := buffer[position]
		if backslashEscapes && character == '\\' {
			position += 2
			continue
		}
		if character == quote {
			if position+1 < length && buffer[position+1] == quote {
				position += 2
				continue
			}
			return position + 1
		}
		position++
	}
	return length
}

// isEscapeStringPrefix reports whether the quote at position opens a
// Postgres E'...' string, where backslashes escape.
func isEscapeStringPrefix(buffer string, position int) bool {
	if position == 0 {
		return false
	}
	previous := buffer[position-1]
	if previous != 'E' && previous != 'e' {
		return false
	}
	return position < 2 || !isIdentifierByte(buffer[position-2])
}

// skipDollarQuoted skips $tag$...$tag$ if position starts a dollar quote;
// otherwise (a $1 parameter, or $ inside an identifier) it skips one byte.
func skipDollarQuoted(buffer string, position int) int {
	if position > 0 && isIdentifierByte(buffer[position-1]) {
		return position + 1
	}
	tagEnd := position + 1
	for tagEnd < len(buffer) && isIdentifierByte(buffer[tagEnd]) {
		tagEnd++
	}
	if tagEnd >= len(buffer) || buffer[tagEnd] != '$' {
		return position + 1
	}
	if tagEnd > position+1 && buffer[position+1] >= '0' && buffer[position+1] <= '9' {
		return position + 1
	}
	delimiter := buffer[position : tagEnd+1]
	closingIndex := strings.Index(buffer[tagEnd+1:], delimiter)
	if closingIndex < 0 {
		return len(buffer)
	}
	return tagEnd + 1 + closingIndex + len(delimiter)
}

func isIdentifierByte(character byte) bool {
	return character == '_' || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9') || character >= 0x80
}

func isOnlyComments(text string, dialect Dialect) bool {
	position := 0
	length := len(text)
	for position < length {
		character := text[position]
		switch {
		case character == ' ' || character == '\t' || character == '\r' || character == '\n':
			position++
		case character == '-' && position+1 < length && text[position+1] == '-':
			position = skipLineComment(text, position)
		case character == '#' && dialect == ClickHouse:
			position = skipLineComment(text, position)
		case character == '/' && position+1 < length && text[position+1] == '*':
			position = skipBlockComment(text, position, dialect == Postgres)
		default:
			return false
		}
	}
	return true
}
