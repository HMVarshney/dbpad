package sqlsplit

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parameter is a named placeholder found in a statement.
//
// Postgres statements use :name (a "::" cast is not a parameter).
// ClickHouse statements use the server's native {name:Type} syntax, so
// values are bound by the server with the type the user wrote.
type Parameter struct {
	Name string
	// Type is the ClickHouse type for {name:Type}; empty for Postgres.
	Type  string
	Start int
	End   int
}

// Parameters returns the placeholders in statement, skipping quotes and comments.
func Parameters(statement string, dialect Dialect) []Parameter {
	var parameters []Parameter
	position := 0
	length := len(statement)
	for position < length {
		character := statement[position]
		switch {
		case character == '-' && position+1 < length && statement[position+1] == '-':
			position = skipLineComment(statement, position)
		case character == '#' && dialect == ClickHouse && (position+1 >= length || statement[position+1] == ' ' || statement[position+1] == '!'):
			position = skipLineComment(statement, position)
		case character == '/' && position+1 < length && statement[position+1] == '*':
			position = skipBlockComment(statement, position, dialect == Postgres)
		case character == '\'':
			position = skipQuoted(statement, position, '\'', dialect == ClickHouse || isEscapeStringPrefix(statement, position))
		case character == '"':
			position = skipQuoted(statement, position, '"', dialect == ClickHouse)
		case character == '`' && dialect == ClickHouse:
			position = skipQuoted(statement, position, '`', true)
		case character == '$' && dialect == Postgres:
			position = skipDollarQuoted(statement, position)
		case character == ':' && dialect == Postgres:
			if position+1 < length && statement[position+1] == ':' {
				position += 2 // cast
				continue
			}
			if position > 0 && statement[position-1] == ':' {
				position++
				continue
			}
			nameEnd := position + 1
			if nameEnd < length && isNameStart(statement[nameEnd]) {
				for nameEnd < length && isIdentifierByte(statement[nameEnd]) {
					nameEnd++
				}
				parameters = append(parameters, Parameter{Name: statement[position+1 : nameEnd], Start: position, End: nameEnd})
				position = nameEnd
				continue
			}
			position++
		case character == '{' && dialect == ClickHouse:
			if parameter, found := clickHouseParameterAt(statement, position); found {
				parameters = append(parameters, parameter)
				position = parameter.End
				continue
			}
			position++
		default:
			position++
		}
	}
	return parameters
}

func clickHouseParameterAt(statement string, position int) (Parameter, bool) {
	nameStart := position + 1
	nameEnd := nameStart
	for nameEnd < len(statement) && isIdentifierByte(statement[nameEnd]) {
		nameEnd++
	}
	if nameEnd == nameStart || nameEnd >= len(statement) || statement[nameEnd] != ':' || !isNameStart(statement[nameStart]) {
		return Parameter{}, false
	}
	depth := 0
	for typeEnd := nameEnd + 1; typeEnd < len(statement); typeEnd++ {
		switch statement[typeEnd] {
		case '(':
			depth++
		case ')':
			depth--
		case '}':
			if depth == 0 && typeEnd > nameEnd+1 {
				return Parameter{Name: statement[nameStart:nameEnd], Type: statement[nameEnd+1 : typeEnd], Start: position, End: typeEnd + 1}, true
			}
			return Parameter{}, false
		case '\n', ';':
			return Parameter{}, false
		}
	}
	return Parameter{}, false
}

func isNameStart(character byte) bool {
	return character == '_' || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// FirstKeyword returns the first word of statement, skipping whitespace,
// comments and opening parentheses ("(SELECT ..." gives "SELECT").
func FirstKeyword(statement string, dialect Dialect) string {
	position := 0
	length := len(statement)
	for position < length {
		character := statement[position]
		switch {
		case character == ' ' || character == '\t' || character == '\r' || character == '\n' || character == '(':
			position++
		case character == '-' && position+1 < length && statement[position+1] == '-':
			position = skipLineComment(statement, position)
		case character == '#' && dialect == ClickHouse:
			position = skipLineComment(statement, position)
		case character == '/' && position+1 < length && statement[position+1] == '*':
			position = skipBlockComment(statement, position, dialect == Postgres)
		default:
			wordEnd := position
			for wordEnd < length && isIdentifierByte(statement[wordEnd]) {
				wordEnd++
			}
			return statement[position:wordEnd]
		}
	}
	return ""
}

// ContainsKeyword reports whether any of keywords (upper case) appears as a
// bare word in statement outside quotes and comments.
func ContainsKeyword(statement string, dialect Dialect, keywords ...string) bool {
	wanted := map[string]bool{}
	for _, keyword := range keywords {
		wanted[keyword] = true
	}
	position := 0
	length := len(statement)
	for position < length {
		character := statement[position]
		switch {
		case character == '-' && position+1 < length && statement[position+1] == '-':
			position = skipLineComment(statement, position)
		case character == '#' && dialect == ClickHouse:
			position = skipLineComment(statement, position)
		case character == '/' && position+1 < length && statement[position+1] == '*':
			position = skipBlockComment(statement, position, dialect == Postgres)
		case character == '\'':
			position = skipQuoted(statement, position, '\'', dialect == ClickHouse || isEscapeStringPrefix(statement, position))
		case character == '"':
			position = skipQuoted(statement, position, '"', dialect == ClickHouse)
		case character == '`' && dialect == ClickHouse:
			position = skipQuoted(statement, position, '`', true)
		case character == '$' && dialect == Postgres:
			position = skipDollarQuoted(statement, position)
		case isIdentifierByte(character):
			wordEnd := position
			for wordEnd < length && isIdentifierByte(statement[wordEnd]) {
				wordEnd++
			}
			if wanted[strings.ToUpper(statement[position:wordEnd])] {
				return true
			}
			position = wordEnd
		default:
			position++
		}
	}
	return false
}

// HidesFromClickHouseScan reports whether ClickHouse could read statement differently than this package does: it also
// takes other spaces (no-break, zero-width, vertical tab) and curly quotes as spaces and quotes, and a backslash in a
// quoted name can spell another name. Text inside '…' strings and comments does not count.
func HidesFromClickHouseScan(statement string) bool {
	position := 0
	length := len(statement)
	for position < length {
		character := statement[position]
		switch {
		case character == '-' && position+1 < length && statement[position+1] == '-':
			position = skipLineComment(statement, position)
		case character == '#':
			position = skipLineComment(statement, position)
		case character == '/' && position+1 < length && statement[position+1] == '*':
			position = skipBlockComment(statement, position, false)
		case character == '\'':
			position = skipQuoted(statement, position, '\'', true)
		case character == '"' || character == '`':
			nameEnd := skipQuoted(statement, position, character, true)
			if nameEnd > length || strings.Contains(statement[position:nameEnd], `\`) {
				return true
			}
			position = nameEnd
		default:
			symbol, symbolLength := utf8.DecodeRuneInString(statement[position:])
			isPlainSpace := symbol == ' ' || symbol == '\t' || symbol == '\r' || symbol == '\n'
			if !isPlainSpace && (unicode.In(symbol, unicode.Z, unicode.C, unicode.Pi, unicode.Pf) || symbol == utf8.RuneError) {
				return true
			}
			position += symbolLength
		}
	}
	return false
}
