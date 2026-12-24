package sqlengine

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind uint8

const (
	endToken tokenKind = iota
	wordToken
	quotedToken
	stringToken
	numberToken
	symbolToken
)

type token struct {
	kind tokenKind
	text string // words are lower case
	at   int
}

// SyntaxError says where in the statement parsing stopped.
type SyntaxError struct {
	Message string
	Offset  int
}

func (syntaxError *SyntaxError) Error() string { return syntaxError.Message }

func syntaxErrorAt(source string, offset int, format string, arguments ...any) error {
	before := source[:min(offset, len(source))]
	line := strings.Count(before, "\n") + 1
	column := utf8.RuneCountInString(before[strings.LastIndexByte(before, '\n')+1:]) + 1
	return &SyntaxError{Message: fmt.Sprintf(format, arguments...) + fmt.Sprintf(" (line %d, column %d)", line, column), Offset: offset}
}

var symbols = []string{"->>", "!~*", "<=", ">=", "<>", "!=", "||", "::", "->", "~*", "!~"}

func isWordStart(character rune) bool { return character == '_' || unicode.IsLetter(character) }

func tokenize(source string) ([]token, error) {
	var tokens []token
	position := 0
	for position < len(source) {
		character, width := utf8.DecodeRuneInString(source[position:])
		start := position
		switch {
		case unicode.IsSpace(character):
			position += width
		case strings.HasPrefix(source[position:], "--"):
			if newline := strings.IndexByte(source[position:], '\n'); newline >= 0 {
				position += newline
			} else {
				position = len(source)
			}
		case strings.HasPrefix(source[position:], "/*"):
			depth := 0
			for {
				if position >= len(source) {
					return nil, syntaxErrorAt(source, start, "comment is not closed")
				}
				if strings.HasPrefix(source[position:], "/*") {
					depth++
					position += 2
				} else if strings.HasPrefix(source[position:], "*/") {
					depth--
					position += 2
					if depth == 0 {
						break
					}
				} else {
					position++
				}
			}
		case character == '\'' || ((character == 'e' || character == 'E') && strings.HasPrefix(source[position+1:], "'")):
			escapes := character != '\''
			if escapes {
				position++
			}
			text, next, closed := readQuoted(source, position, '\'', escapes)
			if !closed {
				return nil, syntaxErrorAt(source, start, "text is not closed: a ' is missing")
			}
			tokens = append(tokens, token{stringToken, text, start})
			position = next
		case character == '"':
			text, next, closed := readQuoted(source, position, '"', false)
			if !closed || text == "" {
				return nil, syntaxErrorAt(source, start, "name is not closed: a \" is missing")
			}
			tokens = append(tokens, token{quotedToken, text, start})
			position = next
		case isWordStart(character):
			for position < len(source) {
				next, nextWidth := utf8.DecodeRuneInString(source[position:])
				if !isWordStart(next) && !unicode.IsDigit(next) && next != '$' {
					break
				}
				position += nextWidth
			}
			tokens = append(tokens, token{wordToken, strings.ToLower(source[start:position]), start})
		case isDigit(character) || (character == '.' && position+1 < len(source) && isDigit(rune(source[position+1]))):
			position = skipNumber(source, position)
			tokens = append(tokens, token{numberToken, source[start:position], start})
		default:
			text := source[position : position+width]
			for _, symbol := range symbols {
				if strings.HasPrefix(source[position:], symbol) {
					text = symbol
					break
				}
			}
			if len(text) == 1 && !strings.Contains("()[],.;+-*/%<>=~", text) || len(text) > 1 && width > 1 {
				return nil, syntaxErrorAt(source, start, "unexpected character %q", text)
			}
			position += len(text)
			tokens = append(tokens, token{symbolToken, text, start})
		}
	}
	return append(tokens, token{endToken, "", len(source)}), nil
}

func isDigit(character rune) bool { return character >= '0' && character <= '9' }

func skipNumber(source string, position int) int {
	digits := func() {
		for position < len(source) && isDigit(rune(source[position])) {
			position++
		}
	}
	digits()
	if position < len(source) && source[position] == '.' {
		position++
		digits()
	}
	if position < len(source) && (source[position] == 'e' || source[position] == 'E') {
		exponent := position + 1
		if exponent < len(source) && (source[exponent] == '+' || source[exponent] == '-') {
			exponent++
		}
		if exponent < len(source) && isDigit(rune(source[exponent])) {
			position = exponent
			digits()
		}
	}
	return position
}

func readQuoted(source string, position int, quote byte, escapes bool) (text string, next int, closed bool) {
	var builder strings.Builder
	for position++; position < len(source); position++ {
		character := source[position]
		switch {
		case character == quote && position+1 < len(source) && source[position+1] == quote:
			builder.WriteByte(quote)
			position++
		case character == quote:
			return builder.String(), position + 1, true
		case escapes && character == '\\' && position+1 < len(source):
			position++
			switch source[position] {
			case 'n':
				builder.WriteByte('\n')
			case 'r':
				builder.WriteByte('\r')
			case 't':
				builder.WriteByte('\t')
			default:
				builder.WriteByte(source[position])
			}
		default:
			builder.WriteByte(character)
		}
	}
	return "", position, false
}

// fromFunctions take FROM as part of their own syntax.
var fromFunctions = map[string]bool{"extract": true, "substring": true, "trim": true, "position": true, "overlay": true}

// QuotedTable is a quoted name or a text literal standing right after FROM or JOIN: Start..End is where it is written.
type QuotedTable struct {
	Start, End int
	Name       string
}

// QuotedTables finds the quoted table names of a statement; a statement this lexer cannot read gives none.
func QuotedTables(statement string) []QuotedTable {
	tokens, err := tokenize(statement)
	if err != nil {
		return nil
	}
	var found []QuotedTable
	// callers[depth] is the word before each open parenthesis: extract(… FROM 'text') names no table
	var callers []string
	for index := 1; index+1 < len(tokens); index++ {
		previous, current, next := tokens[index-1], tokens[index], tokens[index+1]
		if previous.kind == symbolToken && previous.text == "(" {
			caller := ""
			if index >= 2 && tokens[index-2].kind == wordToken {
				caller = tokens[index-2].text
			}
			callers = append(callers, caller)
		} else if previous.kind == symbolToken && previous.text == ")" && len(callers) > 0 {
			callers = callers[:len(callers)-1]
		}
		if previous.kind != wordToken || previous.text != "from" && previous.text != "join" {
			continue
		}
		if len(callers) > 0 && fromFunctions[callers[len(callers)-1]] {
			continue
		}
		if current.kind != quotedToken && current.kind != stringToken || next.kind == symbolToken && (next.text == "." || next.text == "(") {
			continue
		}
		quote, start := byte('"'), current.at
		if current.kind == stringToken {
			if quote = '\''; statement[start] != '\'' {
				start++ // the E of E'…'
			}
		}
		if _, end, closed := readQuoted(statement, start, quote, start != current.at); closed {
			found = append(found, QuotedTable{Start: current.at, End: end, Name: current.text})
		}
	}
	return found
}
