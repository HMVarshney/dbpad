package server

import (
	"net/http"

	"dbpad/internal/core"
	"dbpad/internal/sqlsplit"
)

type statementJSON struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// utf16OffsetToByteOffset converts a JS string index into a Go byte offset.
// An index inside a surrogate pair rounds up to the end of that character.
func utf16OffsetToByteOffset(text string, utf16Offset int) int {
	if utf16Offset <= 0 {
		return 0
	}
	utf16Units := 0
	for byteOffset, character := range text {
		if utf16Units >= utf16Offset {
			return byteOffset
		}
		utf16Units += utf16Length(character)
	}
	return len(text)
}

// byteOffsetToUTF16Offset converts a Go byte offset into a JS string index.
func byteOffsetToUTF16Offset(text string, byteOffset int) int {
	if byteOffset > len(text) {
		byteOffset = len(text)
	}
	utf16Units := 0
	for _, character := range text[:byteOffset] {
		utf16Units += utf16Length(character)
	}
	return utf16Units
}

func utf16Length(character rune) int {
	if character >= 0x10000 {
		return 2
	}
	return 1
}

func (apiServer *server) handleStatements(w http.ResponseWriter, r *http.Request) {
	var statementsRequest struct {
		SQL    string    `json:"sql"`
		Kind   core.Kind `json:"kind"`
		Offset *int      `json:"offset"`
	}
	if !decodeBody(w, r, &statementsRequest) {
		return
	}
	dialect := sqlsplit.Postgres
	if statementsRequest.Kind == core.KindClickHouse {
		dialect = sqlsplit.ClickHouse
	}
	toJSON := func(statement sqlsplit.Statement) statementJSON {
		return statementJSON{
			Text:  statement.Text,
			Start: byteOffsetToUTF16Offset(statementsRequest.SQL, statement.Start),
			End:   byteOffsetToUTF16Offset(statementsRequest.SQL, statement.End),
		}
	}
	splitStatements := sqlsplit.Split(statementsRequest.SQL, dialect)
	response := struct {
		Statements []statementJSON `json:"statements"`
		Current    *statementJSON  `json:"current,omitempty"`
	}{Statements: make([]statementJSON, 0, len(splitStatements))}
	for _, statement := range splitStatements {
		response.Statements = append(response.Statements, toJSON(statement))
	}
	if statementsRequest.Offset != nil {
		byteOffset := utf16OffsetToByteOffset(statementsRequest.SQL, *statementsRequest.Offset)
		if currentStatement, found := sqlsplit.StatementAt(statementsRequest.SQL, byteOffset, dialect); found {
			currentJSON := toJSON(currentStatement)
			response.Current = &currentJSON
		}
	}
	writeJSON(w, http.StatusOK, response)
}
