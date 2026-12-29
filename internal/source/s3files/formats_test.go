package s3files

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"dbpad/internal/core"
	"dbpad/internal/parquetscan"
)

func gzipped(t *testing.T, content string) string {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func zstandard(t *testing.T, content string) string {
	t.Helper()
	writer, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	return string(writer.EncodeAll([]byte(content), nil))
}

func TestFileKinds(t *testing.T) {
	cases := map[string]fileKind{
		"a.parquet": {formatParquet, core.FileViewTable, false}, "a.PQ": {formatParquet, core.FileViewTable, false},
		"a.parq": {formatParquet, core.FileViewTable, false}, "a.parquet.gz": {"", core.FileViewNone, true},
		"a.csv": {formatCSV, core.FileViewTable, false}, "dt=1/A.CSV.GZ": {formatCSV, core.FileViewTable, true},
		"a.tsv": {formatTSV, core.FileViewTable, false}, "a.tab.zst": {formatTSV, core.FileViewTable, true},
		"a.json": {formatJSON, core.FileViewTable, false}, "a.jsonl.zst": {formatJSON, core.FileViewTable, true}, "a.ndjson": {formatJSON, core.FileViewTable, false},
		"a.png": {"", core.FileViewImage, false}, "a.JPEG": {"", core.FileViewImage, false}, "a.webp": {"", core.FileViewImage, false}, "a.png.gz": {"", core.FileViewNone, true},
		"a.log.gz": {"", core.FileViewText, true}, "a.svg": {"", core.FileViewText, false}, "a.html": {"", core.FileViewText, false}, ".env": {"", core.FileViewText, false},
		"a": {"", core.FileViewNone, false}, "a.bin": {"", core.FileViewNone, false}, "a.gz": {"", core.FileViewNone, true}, "a.csv.bak": {"", core.FileViewNone, false},
	}
	for name, want := range cases {
		if got := kindOf(name); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

func TestResolveFormats(t *testing.T) {
	source, _ := openOffline(t, "", map[string]string{
		"every/a.parquet": "x", "every/b.csv": "x", "every/c.tsv": "x", "every/d.json": "x",
		"text/b.csv": "x", "text/b2.csv.gz": "x", "text/c.tsv": "x", "text/d.json": "x", "text/notes.txt": "x", "text/plain": "x", "text/empty.csv": "",
		"tabs/c.tab": "x", "tabs/d.json": "x",
		"json/d.jsonl": "x", "json/_SUCCESS": "x",
		"bare/part-0": "x", "bare/notes.txt": "x",
		"prose/notes.txt": "x",
	})
	cases := []struct {
		name   string
		format tableFormat
		keys   []string
	}{
		{"every", formatParquet, []string{"every/a.parquet"}},
		{"every/*", formatParquet, []string{"every/a.parquet"}},
		{"text", formatCSV, []string{"text/b.csv", "text/b2.csv.gz"}},
		{"text/*", formatCSV, []string{"text/b.csv", "text/b2.csv.gz"}},
		{"tabs/", formatTSV, []string{"tabs/c.tab"}},
		{"json", formatJSON, []string{"json/d.jsonl"}},
		{"text/d.json", formatJSON, []string{"text/d.json"}},
		{"bare", formatParquet, []string{"bare/part-0"}},
		{"bare/*", formatParquet, []string{"bare/notes.txt", "bare/part-0"}},
		{"prose/notes.txt", formatParquet, []string{"prose/notes.txt"}},
	}
	for _, testCase := range cases {
		found, err := source.files(context.Background(), testCase.name)
		if err != nil {
			t.Errorf("%s: %v", testCase.name, err)
			continue
		}
		var keys []string
		for _, file := range found.files {
			keys = append(keys, strings.TrimPrefix(file.Key, "backups/"))
		}
		if found.format != testCase.format || !slices.Equal(keys, testCase.keys) {
			t.Errorf("%s: %s %v, want %s %v", testCase.name, found.format, keys, testCase.format, testCase.keys)
		}
	}
	for _, name := range []string{"prose", "nothing", "nothing.csv"} {
		if _, err := source.files(context.Background(), name); err == nil || !strings.Contains(err.Error(), "there are no table files (Parquet, CSV, TSV or JSON)") {
			t.Errorf("%s: %v", name, err)
		}
	}
	page, err := source.ListFiles(context.Background(), "text", "")
	if err != nil {
		t.Fatal(err)
	}
	views := map[string]core.FileView{}
	for _, entry := range page.Entries {
		views[entry.Name] = entry.View
	}
	if views["b.csv"] != core.FileViewTable || views["notes.txt"] != core.FileViewText || views["plain"] != core.FileViewNone {
		t.Errorf("views: %v", views)
	}
}

func TestTableFileLimit(t *testing.T) {
	for _, format := range []tableFormat{formatCSV, formatTSV, formatJSON} {
		if _, _, _, err := checked(make([]parquetscan.File, maxTextTableFiles), "", "many", format); err != nil {
			t.Errorf("%s at the limit: %v", format, err)
		}
		if _, _, _, err := checked(make([]parquetscan.File, maxTextTableFiles+1), "", "many", format); err == nil || !strings.Contains(err.Error(), "more than 1000 files: name a narrower folder or a pattern") {
			t.Errorf("%s over the limit: %v", format, err)
		}
	}
	if _, _, _, err := checked(make([]parquetscan.File, maxTextTableFiles+1), "", "many", formatParquet); err != nil {
		t.Errorf("parquet keeps its own limit: %v", err)
	}
}

func TestReaderNames(t *testing.T) {
	cases := []struct {
		format tableFormat
		files  []parquetscan.File
		want   string
	}{
		{formatParquet, []parquetscan.File{{Key: "a.parquet", Size: 1}}, "read_parquet"},
		{formatJSON, []parquetscan.File{{Key: "a.json", Size: 1}}, "dbpad_json"},
		{formatCSV, []parquetscan.File{{Key: "a.csv", Size: smallTableBytes}}, "dbpad_csv_small"},
		{formatCSV, []parquetscan.File{{Key: "a.csv", Size: smallTableBytes}, {Key: "b.csv", Size: 1}}, "dbpad_csv"},
		{formatCSV, []parquetscan.File{{Key: "a.csv.gz", Size: smallCompressedBytes}}, "dbpad_csv_small"},
		{formatCSV, []parquetscan.File{{Key: "a.csv", Size: smallCompressedBytes}, {Key: "b.csv.zst", Size: 1}}, "dbpad_csv"},
		{formatTSV, []parquetscan.File{{Key: "a.tsv", Size: 1}}, "dbpad_tsv_small"},
		{formatTSV, []parquetscan.File{{Key: "a.tsv", Size: smallTableBytes + 1}}, "dbpad_tsv"},
	}
	for _, testCase := range cases {
		if got := readerName(resolved{format: testCase.format, files: testCase.files}); got != testCase.want {
			t.Errorf("%s %+v: %s, want %s", testCase.format, testCase.files, got, testCase.want)
		}
	}
}

func TestLocatedReadsByFormat(t *testing.T) {
	source, fake := openOffline(t, "", map[string]string{"x.csv": "a\n1\n", "x.tsv": "a\n1\n", "old.csv": "a\n1\n"})
	fake.classes["backups/old.csv"] = "GLACIER"
	duck := source.engine.(*duckEngine)
	rewritten, err := duck.located(context.Background(), `select * from "x.csv" join 'x.tsv' using (a)`)
	want := `select * from dbpad_csv_small(['s3://bucket/backups/x.csv']) join dbpad_tsv_small(['s3://bucket/backups/x.tsv']) using (a)`
	if err != nil || rewritten != want {
		t.Errorf("rewritten: %s, %v", rewritten, err)
	}
	// what the error hints tell people to run goes to DuckDB as written
	for _, statement := range []string{`select * from read_csv('s3://bucket/backups/x.csv', all_varchar=true)`, `select * from "main.sales"`} {
		if rewritten, err := duck.located(context.Background(), statement); err != nil || rewritten != statement {
			t.Errorf("%s: %s, %v", statement, rewritten, err)
		}
	}
	for name, message := range map[string]string{"old.csv": "archived in Glacier", "gone.csv": "there are no table files"} {
		if _, err := duck.located(context.Background(), `select * from "`+name+`"`); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%s: %v", name, err)
		}
	}
	reader, arguments, err := duck.replace("x.csv")
	if err != nil || reader != "dbpad_csv_small" || len(arguments) != 1 {
		t.Errorf("replace: %s %v %v", reader, arguments, err)
	}
}

func TestExperimentalEngineReadsParquetOnly(t *testing.T) {
	source, _ := openOffline(t, core.EngineExperimental, map[string]string{"x.csv": "a\n1\n"})
	session, _ := source.OpenSession(context.Background())
	_, queryError := session.Query(context.Background(), core.QueryRequest{QueryID: "q", SQL: `select * from "x.csv"`, RowCap: 10}, &collected{})
	_, describeError := source.DescribeFiles(context.Background(), "x.csv")
	for _, err := range []error{queryError, describeError} {
		if err == nil || !strings.Contains(err.Error(), "dbpad's experimental engine reads Parquet only: switch this connection to DuckDB to open CSV, TSV or JSON files") {
			t.Errorf("got %v", err)
		}
	}
}

func TestReadFile(t *testing.T) {
	// "é" is two bytes: the cap falls between them
	long := strings.Repeat("a", maxTextBytes-1) + "é" + "tail"
	cut := strings.Repeat("a", maxTextBytes-1)
	exact := strings.Repeat("b", maxTextBytes)
	source, fake := openOffline(t, "", map[string]string{
		"notes.txt": "\xef\xbb\xbfhello\n", "empty.txt": "", "long.log": long, "exact.log": exact,
		"small.log.gz": gzipped(t, "from gzip\n"), "small.log.zst": zstandard(t, "from zstd\n"),
		"long.log.gz": gzipped(t, long), "long.log.zst": zstandard(t, long), "exact.log.gz": gzipped(t, exact),
		"broken.log.gz": gzipped(t, "broken")[:12], "binary.dat": "ab\x00cd", "latin.csv": "caf\xe9\n",
		"wide.txt": "\xff\xfeh\x00i\x00", "shot.PNG": "\x89PNG\x00\x01", "old.txt": "old",
	})
	fake.classes["backups/old.txt"] = "DEEP_ARCHIVE"
	read := func(name string) core.FileContent {
		t.Helper()
		content, err := source.ReadFile(context.Background(), name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return content
	}
	texts := []struct {
		name, text string
		truncated  bool
	}{
		{"notes.txt", "hello\n", false}, {"empty.txt", "", false}, {"long.log", cut, true}, {"exact.log", exact, false},
		{"small.log.gz", "from gzip\n", false}, {"small.log.zst", "from zstd\n", false},
		{"long.log.gz", cut, true}, {"long.log.zst", cut, true}, {"exact.log.gz", exact, false},
		{"latin.csv", "café\n", false}, {"wide.txt", "hi", false},
	}
	for _, testCase := range texts {
		content := read(testCase.name)
		if content.Kind != core.ContentText || content.Text == nil || *content.Text != testCase.text || content.Truncated != testCase.truncated {
			t.Errorf("%s: kind %s, truncated %v, text of %d bytes", testCase.name, content.Kind, content.Truncated, len(deref(content.Text)))
		}
	}
	image := read("shot.PNG")
	if image.Kind != core.ContentImage || image.Mime != "image/png" || image.Base64 != base64.StdEncoding.EncodeToString([]byte("\x89PNG\x00\x01")) || image.Size != 6 || image.Text != nil {
		t.Errorf("image: %+v", image)
	}

	// a large compressed file is fetched only as far as the preview needs
	noise := make([]byte, 3*maxTextBytes)
	state := uint32(1)
	for index := range noise {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		noise[index] = 'a' + byte(state%26)
	}
	for name, packed := range map[string]string{"noise.log.gz": gzipped(t, string(noise)), "noise.log.zst": zstandard(t, string(noise))} {
		writeFile(t, filepath.Join(fake.root, "backups", name), packed)
		before := fake.served.Load()
		content := read(name)
		if sent := fake.served.Load() - before; sent > maxTextBytes || !content.Truncated || content.Size <= maxTextBytes || !strings.HasPrefix(string(noise), deref(content.Text)) {
			t.Errorf("%s: served %d, size %d, truncated %v", name, sent, content.Size, content.Truncated)
		}
	}

	huge := filepath.Join(fake.root, "backups", "huge.jpg")
	writeFile(t, huge, "")
	if err := os.Truncate(huge, maxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	for name, message := range map[string]string{
		"huge.jpg": "images over 20 MB are not shown", "binary.dat": "this is not a text file", "broken.log.gz": "could not be decompressed",
		"old.txt": "archived in Glacier", "gone.txt": "the file does not exist", "": "name a file", "folder/": "name a file",
	} {
		if _, err := source.ReadFile(context.Background(), name); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%q: %v, want %q", name, err, message)
		}
	}
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}
