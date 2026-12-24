package parquetscan

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"

	"dbpad/internal/sqlengine"
)

type testRow struct {
	ID    int64     `parquet:"id"`
	Name  *string   `parquet:"name,optional"`
	Price *float64  `parquet:"price,optional"`
	Qty   int32     `parquet:"qty"`
	Day   int32     `parquet:"day,date"`
	At    time.Time `parquet:"at,timestamp(microsecond)"`
	Flag  bool      `parquet:"flag"`
	Tags  []string  `parquet:"tags,list"`
	Brand string    `parquet:"brand,dict"`
	Small float32   `parquet:"small"`
}

func testRows(count int) []testRow {
	random := rand.New(rand.NewSource(7))
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]testRow, count)
	for index := range rows {
		row := testRow{
			ID: int64(index), Qty: int32(random.Intn(100)), Day: int32(start.Unix()/86400) + int32(index/1000),
			At: start.Add(time.Duration(index) * time.Second), Flag: random.Intn(3) == 0,
			Brand: fmt.Sprintf("b%d", random.Intn(10)), Small: random.Float32(), Tags: []string{},
		}
		if random.Intn(10) > 0 {
			name := fmt.Sprintf("n%d", random.Intn(5000))
			row.Name = &name
		}
		if random.Intn(7) > 0 {
			price := float64(random.Intn(10000)) / 100
			row.Price = &price
		}
		for tag := random.Intn(3); tag > 0; tag-- {
			row.Tags = append(row.Tags, fmt.Sprintf("t%d", random.Intn(5)))
		}
		rows[index] = row
	}
	return rows
}

// writeFile writes rows as small row groups and pages, so every query crosses many of both.
func writeFile(t testing.TB, path string, rows []testRow) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := parquet.NewGenericWriter[testRow](file, parquet.MaxRowsPerRowGroup(5000), parquet.PageBufferSize(4096),
		parquet.DataPageStatistics(true), parquet.Compression(&zstd.Codec{}))
	if _, err := writer.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// memoryTable holds the same rows the engine way, as the expected answer.
func memoryTable(columns []sqlengine.Column, rows []testRow) *sqlengine.MemoryTable {
	vectors := make([]*sqlengine.Vector, len(columns))
	for index, column := range columns {
		vectors[index] = &sqlengine.Vector{T: column.Type, F32: column.Name == "small"}
	}
	for _, row := range rows {
		name, price := sqlengine.Value{}, sqlengine.Value{}
		if row.Name != nil {
			name = sqlengine.NewText(*row.Name)
		}
		if row.Price != nil {
			price = sqlengine.NewFloat(*row.Price)
		}
		tags := make([]any, len(row.Tags))
		for index, tag := range row.Tags {
			tags[index] = tag
		}
		values := []sqlengine.Value{
			sqlengine.NewInt(row.ID), name, price, sqlengine.NewInt(int64(row.Qty)), {K: sqlengine.Date, N: int64(row.Day)},
			{K: columns[5].Type, N: row.At.UnixMicro()}, sqlengine.NewBool(row.Flag), sqlengine.NewJSON(tags),
			sqlengine.NewText(row.Brand), sqlengine.NewFloat(float64(row.Small)),
		}
		for index, value := range values {
			vectors[index].Append(value)
		}
	}
	return &sqlengine.MemoryTable{Cols: columns, Batches: []*sqlengine.Batch{{Cols: vectors, N: len(rows)}}}
}

func run(t testing.TB, catalog sqlengine.Catalog, statement string, options sqlengine.Options) []string {
	t.Helper()
	query, err := sqlengine.Prepare(context.Background(), catalog, statement, options)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	var lines []string
	err = query.Run(func(batch *sqlengine.Batch) error {
		for row := 0; row < batch.N; row++ {
			cells := make([]string, len(batch.Cols))
			for index, vector := range batch.Cols {
				cells[index] = fmt.Sprint(vector.Output(row))
			}
			lines = append(lines, strings.Join(cells, "|"))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return lines
}

func openTable(t testing.TB, directory string, names ...string) *Table {
	t.Helper()
	var files []File
	for _, name := range names {
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		_, values := PartitionsOf("", name)
		files = append(files, File{Key: name, Size: info.Size(), Partition: values})
	}
	partitions, _ := PartitionsOf("", names[0])
	table, err := Open(context.Background(), DirStore{Root: directory}, NewCache(16), files, partitions)
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func TestSameAnswersAsMemory(t *testing.T) {
	directory := t.TempDir()
	rows := testRows(20000)
	writeFile(t, filepath.Join(directory, "a.parquet"), rows[:12000])
	writeFile(t, filepath.Join(directory, "b.parquet"), rows[12000:])
	table := openTable(t, directory, "a.parquet", "b.parquet")
	files := sqlengine.MemoryCatalog{"t": table}
	memory := sqlengine.MemoryCatalog{"t": memoryTable(table.Columns(), rows)}
	statements := []string{
		`select * from t order by id`,
		`select id, name from t where brand = 'b3' order by id`,
		`select count(*), sum(qty), min(price), max(price), count(name) from t`,
		`select brand, count(*), round(avg(price), 6) from t group by brand order by brand`,
		`select id from t where name is null and qty > 50 order by id`,
		`select id, price from t where price between 10 and 20 order by id`,
		`select id from t where id > 15000 order by id`,
		`select id from t where name like 'n1%' order by id`,
		`select count(*) from t where brand in ('b1', 'b7') and flag`,
		`select id, tags from t where id % 1000 = 0 order by id`,
		`select day, count(*) from t where day >= '2026-01-10' group by day order by day`,
		`select id, at from t where at >= '2026-01-01 05:00:00' order by id limit 5`,
		`select count(*) from t where brand = 'zzz'`,
		`select id, small from t where small > 0.5 order by id limit 20`,
		`select count(*) from t`,
		`select name, qty from t where name = 'n42' or qty = 99 order by id`,
		`select brand, max(tags ->> 0) from t where flag group by 1 order by 1`,
		`select id from t where lower(brand) = 'b2' and price is not null and 100 / (qty + 1) > 3 order by id limit 50 offset 10`,
	}
	for _, statement := range statements {
		for _, workers := range []int{1, 6} {
			options := sqlengine.Options{Workers: workers}
			got, want := run(t, files, statement, options), run(t, memory, statement, options)
			if !strings.Contains(statement, "order by") {
				sort.Strings(got)
				sort.Strings(want)
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("%s (workers %d): %d rows, want %d\n  first got  %.200v\n  first want %.200v", statement, workers, len(got), len(want), got, want)
			}
		}
	}
	// the preview keeps file order
	if got := run(t, files, `select id from t limit 7`, sqlengine.Options{}); strings.Join(got, ",") != "0,1,2,3,4,5,6" {
		t.Errorf("preview: %v", got)
	}
}

func TestSkipsWhatItCan(t *testing.T) {
	directory := t.TempDir()
	rows := testRows(20000)
	writeFile(t, filepath.Join(directory, "a.parquet"), rows)
	info, _ := os.Stat(filepath.Join(directory, "a.parquet"))

	table := openTable(t, directory, "a.parquet")
	run(t, sqlengine.MemoryCatalog{"t": table}, `select id from t where id >= 19000`, sqlengine.Options{})
	if skipped := table.Stats.RowGroupsSkipped.Load(); skipped != 3 {
		t.Errorf("id >= 19000 skipped %d row groups, want 3 of 4", skipped)
	}

	table = openTable(t, directory, "a.parquet")
	if got := run(t, sqlengine.MemoryCatalog{"t": table}, `select count(*) from t`, sqlengine.Options{}); got[0] != "20000" {
		t.Errorf("count: %v", got)
	}
	if read := table.Stats.Bytes.Load(); read > footerRead {
		t.Errorf("count(*) read %d bytes: it should only need the file's index", read)
	}

	table = openTable(t, directory, "a.parquet")
	run(t, sqlengine.MemoryCatalog{"t": table}, `select qty from t where id = 12345`, sqlengine.Options{})
	if read := table.Stats.Bytes.Load(); read > info.Size()/3 {
		t.Errorf("a one-row lookup read %d of %d bytes", read, info.Size())
	}
}

func TestPartitionFolders(t *testing.T) {
	directory := t.TempDir()
	rows := testRows(3000)
	var names []string
	for index, day := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		name := "dt=" + day + "/part.parquet"
		if err := os.MkdirAll(filepath.Join(directory, "dt="+day), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(directory, filepath.FromSlash(name)), rows[index*1000:(index+1)*1000])
		names = append(names, name)
	}
	table := openTable(t, directory, names...)
	catalog := sqlengine.MemoryCatalog{"t": table}
	if got := run(t, catalog, `select dt, count(*), min(id) from t where dt >= '2026-01-02' group by dt order by dt`, sqlengine.Options{}); strings.Join(got, ";") != "2026-01-02|1000|1000;2026-01-03|1000|2000" {
		t.Errorf("got %v", got)
	}
	if skipped := table.Stats.FilesSkipped.Load(); skipped != 1 {
		t.Errorf("skipped %d files, want 1", skipped)
	}
}
