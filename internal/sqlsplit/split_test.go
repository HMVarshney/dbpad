package sqlsplit

import (
	"reflect"
	"testing"
)

func statementTexts(statements []Statement) []string {
	texts := make([]string, 0, len(statements))
	for _, statement := range statements {
		texts = append(texts, statement.Text)
	}
	return texts
}

func TestSplit(t *testing.T) {
	testCases := []struct {
		name     string
		buffer   string
		dialect  Dialect
		expected []string
	}{
		{"simple", "select 1; select 2;", Postgres, []string{"select 1", "select 2"}},
		{"no trailing semicolon", "select 1;\n\nselect 2", Postgres, []string{"select 1", "select 2"}},
		{"semicolon in string", "select 'a;b'; select 2", Postgres, []string{"select 'a;b'", "select 2"}},
		{"doubled quote", "select 'it''s;'; select 2", Postgres, []string{"select 'it''s;'", "select 2"}},
		{"line comment", "select 1 -- x;y\n; select 2", Postgres, []string{"select 1 -- x;y", "select 2"}},
		{"block comment", "select /* ; */ 1; select 2", Postgres, []string{"select /* ; */ 1", "select 2"}},
		{"nested block comment pg", "select /* a /* ; */ ; */ 1; select 2", Postgres, []string{"select /* a /* ; */ ; */ 1", "select 2"}},
		{"comment-only tail dropped", "select 1; -- trailing\n", Postgres, []string{"select 1"}},
		{"dollar quote", "create function f() returns int as $$ select 1; $$ language sql; select 2", Postgres,
			[]string{"create function f() returns int as $$ select 1; $$ language sql", "select 2"}},
		{"tagged dollar quote", "do $body$ begin perform 1; end $body$; select 2", Postgres,
			[]string{"do $body$ begin perform 1; end $body$", "select 2"}},
		{"positional parameter", "select $1; select 2", Postgres, []string{"select $1", "select 2"}},
		{"escape string", `select E'a\';b'; select 2`, Postgres, []string{`select E'a\';b'`, "select 2"}},
		{"standard string backslash", `select 'a\'; select 2`, Postgres, []string{`select 'a\'`, "select 2"}},
		{"clickhouse backslash", `select 'a\';b'; select 2`, ClickHouse, []string{`select 'a\';b'`, "select 2"}},
		{"clickhouse backtick", "select `a;b` from t; select 2", ClickHouse, []string{"select `a;b` from t", "select 2"}},
		{"clickhouse hash comment", "select 1 # x;y\n; select 2", ClickHouse, []string{"select 1 # x;y", "select 2"}},
		{"empty", "  ;; \n", Postgres, nil},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := statementTexts(Split(testCase.buffer, testCase.dialect))
			if len(actual) == 0 && len(testCase.expected) == 0 {
				return
			}
			if !reflect.DeepEqual(actual, testCase.expected) {
				t.Fatalf("got %q, want %q", actual, testCase.expected)
			}
		})
	}
}

func TestSplitOffsets(t *testing.T) {
	buffer := "  select 1;\n  select 2  "
	for _, statement := range Split(buffer, Postgres) {
		if buffer[statement.Start:statement.End] != statement.Text {
			t.Fatalf("offsets %d-%d give %q, want %q", statement.Start, statement.End, buffer[statement.Start:statement.End], statement.Text)
		}
	}
}

func TestStatementAt(t *testing.T) {
	buffer := "select 1;\nselect 2;\n\nselect 3"
	testCases := []struct {
		offset   int
		expected string
	}{
		{0, "select 1"},
		{5, "select 1"},
		{9, "select 1"}, // right after the first semicolon
		{12, "select 2"},
		{20, "select 2"}, // blank line between 2 and 3
		{len(buffer), "select 3"},
	}
	for _, testCase := range testCases {
		statement, ok := StatementAt(buffer, testCase.offset, Postgres)
		if !ok || statement.Text != testCase.expected {
			t.Fatalf("offset %d: got %q, want %q", testCase.offset, statement.Text, testCase.expected)
		}
	}
}
