package redissource

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SplitCommandLine splits one command line into arguments like redis-cli (sdssplitargs):
// whitespace separates arguments; "double quotes" understand \n \r \t \b \a \xHH \\ \" and
// any other \c as c; 'single quotes' understand only \'. A closing quote must be followed
// by whitespace or the end of the line.
func SplitCommandLine(commandLine string) ([]string, error) {
	arguments := []string{}
	position := 0
	for {
		for position < len(commandLine) && isSpaceByte(commandLine[position]) {
			position++
		}
		if position >= len(commandLine) {
			return arguments, nil
		}
		var argument strings.Builder
		inDoubleQuotes, inSingleQuotes := false, false
		for done := false; !done; {
			if inDoubleQuotes {
				switch {
				case position >= len(commandLine):
					return nil, errors.New("unbalanced quotes in the command")
				case commandLine[position] == '\\' && position+3 < len(commandLine) && commandLine[position+1] == 'x' &&
					isHexByte(commandLine[position+2]) && isHexByte(commandLine[position+3]):
					decoded, _ := strconv.ParseUint(commandLine[position+2:position+4], 16, 8)
					argument.WriteByte(byte(decoded))
					position += 3
				case commandLine[position] == '\\' && position+1 < len(commandLine):
					position++
					argument.WriteByte(unescapeDoubleQuoted(commandLine[position]))
				case commandLine[position] == '"':
					if position+1 < len(commandLine) && !isSpaceByte(commandLine[position+1]) {
						return nil, errors.New("closing quote must be followed by a space")
					}
					done = true
				default:
					argument.WriteByte(commandLine[position])
				}
			} else if inSingleQuotes {
				switch {
				case position >= len(commandLine):
					return nil, errors.New("unbalanced quotes in the command")
				case commandLine[position] == '\\' && position+1 < len(commandLine) && commandLine[position+1] == '\'':
					position++
					argument.WriteByte('\'')
				case commandLine[position] == '\'':
					if position+1 < len(commandLine) && !isSpaceByte(commandLine[position+1]) {
						return nil, errors.New("closing quote must be followed by a space")
					}
					done = true
				default:
					argument.WriteByte(commandLine[position])
				}
			} else {
				switch {
				case position >= len(commandLine) || isSpaceByte(commandLine[position]):
					done = true
				case commandLine[position] == '"':
					inDoubleQuotes = true
				case commandLine[position] == '\'':
					inSingleQuotes = true
				default:
					argument.WriteByte(commandLine[position])
				}
			}
			if position < len(commandLine) {
				position++
			}
		}
		arguments = append(arguments, argument.String())
	}
}

func isSpaceByte(character byte) bool {
	return character == ' ' || character == '\n' || character == '\r' || character == '\t' || character == '\v' || character == '\f'
}

func isHexByte(character byte) bool {
	return (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F')
}

func unescapeDoubleQuoted(escaped byte) byte {
	switch escaped {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'b':
		return '\b'
	case 'a':
		return '\a'
	}
	return escaped
}

// QuoteArgument renders one argument like redis-cli: double-quoted, with \" \\ \n \r \t \a \b and
// \xHH for control characters and bytes that are not valid UTF-8. Printable text (also non-ASCII) stays as is,
// so SplitCommandLine reads it back unchanged.
func QuoteArgument(argument string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	for position := 0; position < len(argument); {
		character, width := utf8.DecodeRuneInString(argument[position:])
		switch {
		case character == utf8.RuneError && width <= 1:
			quoted.WriteString(hexEscape(argument[position]))
		case character == '"':
			quoted.WriteString(`\"`)
		case character == '\\':
			quoted.WriteString(`\\`)
		case character == '\n':
			quoted.WriteString(`\n`)
		case character == '\r':
			quoted.WriteString(`\r`)
		case character == '\t':
			quoted.WriteString(`\t`)
		case character == '\a':
			quoted.WriteString(`\a`)
		case character == '\b':
			quoted.WriteString(`\b`)
		case unicode.IsPrint(character):
			quoted.WriteString(argument[position : position+width])
		default:
			for offset := 0; offset < width; offset++ {
				quoted.WriteString(hexEscape(argument[position+offset]))
			}
		}
		position += width
	}
	quoted.WriteByte('"')
	return quoted.String()
}

func hexEscape(character byte) string {
	const digits = "0123456789abcdef"
	return `\x` + string([]byte{digits[character>>4], digits[character&0x0f]})
}
