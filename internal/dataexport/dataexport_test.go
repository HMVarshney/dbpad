package dataexport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type goldenInput struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// goldenCases name each golden file and how it is produced; the TypeScript
// serializers are tested against the same files.
var goldenCases = map[string]Options{
	"csv.txt":            {Format: CSV},
	"csv-nullbs.txt":     {Format: CSV, NullAsBackslashN: true},
	"tsv.txt":            {Format: TSV},
	"tsv-nullbs.txt":     {Format: TSV, NullAsBackslashN: true},
	"json.txt":           {Format: JSON},
	"jsonl.txt":          {Format: JSONL},
	"sql-postgres.txt":   {Format: SQL, Dialect: Postgres, TableName: "public.items"},
	"sql-clickhouse.txt": {Format: SQL, Dialect: ClickHouse, TableName: "analytics.items"},
	"sql-exported.txt":   {Format: SQL, Dialect: Postgres},
	"markdown.txt":       {Format: Markdown},
}

func loadInput(t *testing.T) goldenInput {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "input.json"))
	if err != nil {
		t.Fatal(err)
	}
	var input goldenInput
	if err := json.Unmarshal(content, &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func render(t *testing.T, input goldenInput, options Options) string {
	t.Helper()
	var buffer bytes.Buffer
	writer := NewWriter(&buffer, options)
	if err := writer.Begin(input.Columns); err != nil {
		t.Fatal(err)
	}
	for _, row := range input.Rows {
		if err := writer.Row(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.End(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func TestGoldenFiles(t *testing.T) {
	input := loadInput(t)
	for fileName, options := range goldenCases {
		got := render(t, input, options)
		path := filepath.Join("testdata", fileName)
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (run with UPDATE_GOLDEN=1)", fileName, err)
		}
		if got != string(want) {
			t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", fileName, got, want)
		}
	}
}

func TestEmptyJSONIsAnEmptyArray(t *testing.T) {
	if got := render(t, goldenInput{Columns: []string{"a"}}, Options{Format: JSON}); got != "[]\n" {
		t.Fatalf("got %q", got)
	}
}
