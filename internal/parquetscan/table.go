package parquetscan

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"

	"dbpad/internal/sqlengine"
)

// File is one Parquet file of a table.
type File struct {
	Key  string
	Size int64
	// Version changes when the content does (the ETag): cached indexes are kept per version.
	Version string
	// Partition holds the values of the table's partition columns (from dt=2026-01-01 folders).
	Partition []string
}

type fileMeta struct {
	file  *parquet.File
	specs []columnSpec
	names map[string]int
}

type cacheEntry struct {
	id    string
	ready chan struct{}
	meta  *fileMeta
	err   error
	place *list.Element
}

// Cache keeps the indexes (footers) of opened files. ponytail: bounded by file count; weigh by footer size if wide files make it heavy.
type Cache struct {
	mutex   sync.Mutex
	entries map[string]*cacheEntry
	order   *list.List
	limit   int
}

func NewCache(files int) *Cache {
	return &Cache{entries: map[string]*cacheEntry{}, order: list.New(), limit: files}
}

func (cache *Cache) get(ctx context.Context, store Store, file File, stats *Stats) (*fileMeta, error) {
	id := fmt.Sprintf("%s\x00%d\x00%s", file.Key, file.Size, file.Version)
	cache.mutex.Lock()
	entry, found := cache.entries[id]
	if found {
		cache.order.MoveToFront(entry.place)
	} else {
		entry = &cacheEntry{id: id, ready: make(chan struct{})}
		entry.place = cache.order.PushFront(entry)
		cache.entries[id] = entry
		for cache.order.Len() > cache.limit {
			oldest := cache.order.Remove(cache.order.Back()).(*cacheEntry)
			delete(cache.entries, oldest.id)
		}
	}
	cache.mutex.Unlock()
	if found {
		select {
		case <-entry.ready:
			if entry.err != nil && ctx.Err() == nil && (errors.Is(entry.err, context.Canceled) || errors.Is(entry.err, context.DeadlineExceeded)) {
				return cache.get(ctx, store, file, stats) // the query that was opening it gave up; this one has not
			}
			return entry.meta, entry.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	entry.meta, entry.err = openFile(ctx, store, file, stats)
	if entry.err != nil {
		// not remembered: the next query tries again
		cache.mutex.Lock()
		if cache.entries[id] == entry {
			delete(cache.entries, id)
			cache.order.Remove(entry.place)
		}
		cache.mutex.Unlock()
	}
	close(entry.ready)
	return entry.meta, entry.err
}

// Forget drops every cached index (the user asked for a refresh).
func (cache *Cache) Forget() {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	cache.entries, cache.order = map[string]*cacheEntry{}, list.New()
}

// footerRead is how much of a file's end is fetched at once; most indexes fit.
const footerRead = 64 << 10

func openFile(ctx context.Context, store Store, file File, stats *Stats) (*fileMeta, error) {
	if file.Size < 12 {
		return nil, fmt.Errorf("%s is not a Parquet file (%d bytes)", file.Key, file.Size)
	}
	reader := &rangeReader{ctx: ctx, store: store, key: file.Key, size: file.Size, stats: stats}
	opened, err := parquet.OpenFile(reader, file.Size, parquet.SkipMagicBytes(true), parquet.SkipPageIndex(true),
		parquet.SkipBloomFilters(true), parquet.OptimisticRead(true), parquet.ReadBufferSize(footerRead))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s is not a readable Parquet file: %w", file.Key, err)
	}
	meta := &fileMeta{file: opened, names: map[string]int{}}
	for _, column := range opened.Root().Columns() {
		meta.names[column.Name()] = len(meta.specs)
		meta.specs = append(meta.specs, specOf(column))
	}
	return meta, nil
}

// Table is a set of Parquet files read as one table.
type Table struct {
	store   Store
	cache   *Cache
	files   []File
	columns []sqlengine.Column
	// partitionOf[c] is the position in File.Partition for partition columns, -1 for columns stored in the files.
	partitionOf []int
	Stats       *Stats
}

// Open reads the schema from the first and the last file: files in between that lack a column give NULL for it.
func Open(ctx context.Context, store Store, cache *Cache, files []File, partitions []string) (*Table, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("no Parquet files")
	}
	table := &Table{store: store, cache: cache, files: files, Stats: &Stats{}}
	seen := map[string]bool{}
	for _, file := range []File{files[0], files[len(files)-1]} {
		meta, err := cache.get(ctx, store, file, table.Stats)
		if err != nil {
			return nil, err
		}
		for _, spec := range meta.specs {
			if !seen[spec.name] {
				seen[spec.name] = true
				table.columns = append(table.columns, sqlengine.Column{Name: spec.name, Type: spec.typ})
				table.partitionOf = append(table.partitionOf, -1)
			}
		}
	}
	for position, name := range partitions {
		if !seen[name] {
			seen[name] = true
			table.columns = append(table.columns, sqlengine.Column{Name: name, Type: sqlengine.Text})
			table.partitionOf = append(table.partitionOf, position)
		}
	}
	return table, nil
}

func (table *Table) Columns() []sqlengine.Column { return table.columns }

// Files is how many files the table reads.
func (table *Table) Files() []File { return table.files }

// Rows is the row count of a one-file table, from its index; ok is false for several files.
func (table *Table) Rows(ctx context.Context) (rows int64, ok bool) {
	if len(table.files) != 1 {
		return 0, false
	}
	meta, err := table.cache.get(ctx, table.store, table.files[0], table.Stats)
	if err != nil {
		return 0, false
	}
	return meta.file.NumRows(), true
}

func textVector(value string, rows int) *sqlengine.Vector {
	vector := sqlengine.NewVector(sqlengine.Text, rows)
	for row := range vector.S {
		vector.S[row] = value
	}
	return vector
}

func (table *Table) Scan(ctx context.Context, request sqlengine.ScanRequest) ([]sqlengine.Part, error) {
	// conditions on partition columns alone decide per file, before any file is opened
	type check struct {
		condition, position int
		passes              map[string]bool
	}
	var checks []check
	if request.Filter != nil {
		for condition := 0; condition < request.Filter.Len(); condition++ {
			if column, single := request.Filter.Column(condition); single && table.partitionOf[column] >= 0 {
				checks = append(checks, check{condition, table.partitionOf[column], map[string]bool{}})
			}
		}
	}
	var parts []sqlengine.Part
files:
	for _, file := range table.files {
		for _, current := range checks {
			value := file.Partition[current.position]
			passes, known := current.passes[value]
			if !known {
				result, _, err := request.Filter.OnValues(current.condition, textVector(value, 1))
				if err != nil {
					return nil, err
				}
				passes = result[0]
				current.passes[value] = passes
			}
			if !passes {
				table.Stats.FilesSkipped.Add(1)
				continue files
			}
		}
		parts = append(parts, &filePart{table: table, file: file, request: request})
	}
	return parts, nil
}

type filePart struct {
	table   *Table
	file    File
	request sqlengine.ScanRequest
}

func (part *filePart) Units(ctx context.Context) ([]sqlengine.Unit, error) {
	table := part.table
	meta, err := table.cache.get(ctx, table.store, part.file, table.Stats)
	if err != nil {
		return nil, err
	}
	table.Stats.Files.Add(1)
	// specs[c] is the file's column for table column c; nil = the file does not have it
	specs := make([]*columnSpec, len(table.columns))
	for index, column := range table.columns {
		if position, found := meta.names[column.Name]; found && table.partitionOf[index] < 0 {
			specs[index] = &meta.specs[position]
			if !compatible(meta.specs[position].typ, column.Type) {
				return nil, fmt.Errorf("%s: column %q is %s here but %s in the table's first file", part.file.Key, column.Name, meta.specs[position].typ, column.Type)
			}
		}
	}
	var units []sqlengine.Unit
	for index, rowGroup := range meta.file.RowGroups() {
		if rowGroup.NumRows() == 0 {
			continue
		}
		if part.excluded(rowGroup, specs) {
			table.Stats.RowGroupsSkipped.Add(1)
			continue
		}
		units = append(units, &groupUnit{part: part, meta: meta, group: index, specs: specs})
	}
	return units, nil
}

func compatible(stored, wanted sqlengine.Type) bool {
	if stored == wanted {
		return true
	}
	numeric := func(typ sqlengine.Type) bool {
		return typ == sqlengine.Int || typ == sqlengine.Float || typ == sqlengine.Decimal
	}
	timed := func(typ sqlengine.Type) bool {
		return typ == sqlengine.Date || typ == sqlengine.Timestamp || typ == sqlengine.TimestampTZ
	}
	return numeric(stored) && numeric(wanted) || timed(stored) && timed(wanted) || wanted == sqlengine.Text
}

// excluded reports that no row of the row group can satisfy the query's simple conditions, going by its statistics.
func (part *filePart) excluded(rowGroup parquet.RowGroup, specs []*columnSpec) bool {
	chunks := rowGroup.ColumnChunks()
	for _, fact := range part.request.Prune {
		if part.table.partitionOf[fact.Column] >= 0 {
			continue
		}
		spec := specs[fact.Column]
		if spec == nil {
			// the file lacks the column: every value is NULL
			if fact.Op != sqlengine.PredIsNull {
				return true
			}
			continue
		}
		if spec.kind == kindNested || spec.typ != part.table.columns[fact.Column].Type {
			continue
		}
		chunk, isFile := chunks[spec.leaf].(*parquet.FileColumnChunk)
		if !isFile {
			continue
		}
		low, high, bounded := bounds(chunk)
		nulls := chunk.NullCount()
		switch fact.Op {
		case sqlengine.PredIsNull:
			continue // a null count of 0 can also mean the writer did not record one
		case sqlengine.PredNotNull:
			if nulls == rowGroup.NumRows() {
				return true
			}
			continue
		}
		if nulls == rowGroup.NumRows() {
			return true
		}
		if bounded && outside(fact, spec.value(low), spec.value(high)) {
			return true
		}
	}
	return false
}

// bounds are the chunk's smallest and largest value; statistics the library cannot read count as none.
func bounds(chunk *parquet.FileColumnChunk) (low, high parquet.Value, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return chunk.Bounds()
}

// outside: no value between low and high satisfies the fact.
func outside(fact sqlengine.Predicate, low, high sqlengine.Value) bool {
	below := func(value sqlengine.Value) bool { return sqlengine.Compare(value, low) < 0 }
	above := func(value sqlengine.Value) bool { return sqlengine.Compare(value, high) > 0 }
	value := sqlengine.Value{}
	if len(fact.Values) > 0 {
		value = fact.Values[0]
	}
	switch fact.Op {
	case sqlengine.PredEq:
		return below(value) || above(value)
	case sqlengine.PredNe:
		return sqlengine.Compare(low, high) == 0 && sqlengine.Compare(low, value) == 0
	case sqlengine.PredLt:
		return sqlengine.Compare(low, value) >= 0
	case sqlengine.PredLe:
		return sqlengine.Compare(low, value) > 0
	case sqlengine.PredGt:
		return sqlengine.Compare(high, value) <= 0
	case sqlengine.PredGe:
		return sqlengine.Compare(high, value) < 0
	case sqlengine.PredIn:
		for _, candidate := range fact.Values {
			if !below(candidate) && !above(candidate) {
				return false
			}
		}
		return true
	case sqlengine.PredPrefix:
		prefix := value.S
		return high.S < prefix || len(low.S) >= len(prefix) && low.S[:len(prefix)] > prefix || len(low.S) < len(prefix) && low.S > prefix
	}
	return false
}

type groupUnit struct {
	part  *filePart
	meta  *fileMeta
	group int
	specs []*columnSpec
}

type dictVerdict struct {
	dict     *sqlengine.Vector
	pass     []bool
	passNull bool
	none     bool // no dictionary value passes
}

// emptyBatchRows is the batch size when no column is read at all (count(*)).
const emptyBatchRows = 1 << 20

func (unit *groupUnit) Read(ctx context.Context, emit func(*sqlengine.Batch) error) error {
	table, request := unit.part.table, unit.part.request
	file := unit.part.file
	rowGroup := unit.meta.file.RowGroups()[unit.group]
	chunks := rowGroup.ColumnChunks()
	stored := unit.meta.file.Metadata().RowGroups[unit.group].Columns
	rows := rowGroup.NumRows()
	table.Stats.RowGroups.Add(1)

	reader := &rangeReader{ctx: ctx, store: table.store, key: file.Key, size: file.Size, stats: table.Stats, first: scanFetch}
	if request.Limit > 0 {
		reader.first = previewFetch
	}
	filter := request.Filter
	inFilter := make([]bool, len(table.columns))
	if filter != nil {
		for _, column := range filter.Columns() {
			inFilter[column] = true
		}
	}
	flat := make([]*columnReader, len(table.columns))
	nested := make([]*nestedReader, len(table.columns))
	var allPages []*parquet.FilePages
	defer func() {
		for _, pages := range allPages {
			_ = pages.Close()
		}
	}()
	// early holds the columns the filter reads; the others are only fetched once a row passes
	var early, late []*span
	open := func(column int, leaf int) *parquet.FilePages {
		chunk := chunks[leaf].(*parquet.FileColumnChunk)
		info := stored[leaf].MetaData
		start := info.DataPageOffset
		if info.DictionaryPageOffset > 0 && info.DictionaryPageOffset < start {
			start = info.DictionaryPageOffset
		}
		added := reader.addSpan(start, start+info.TotalCompressedSize)
		if filter == nil || inFilter[column] {
			early = append(early, added)
		} else {
			late = append(late, added)
		}
		pages := chunk.PagesFrom(reader)
		allPages = append(allPages, pages)
		return pages
	}
	anyColumn := false
	for column, needed := range request.Columns {
		spec := unit.specs[column]
		if !needed || spec == nil {
			continue
		}
		anyColumn = true
		if spec.kind != kindNested {
			flat[column] = &columnReader{
				spec: spec, target: table.columns[column].Type, pages: open(column, spec.leaf), maxDef: byte(spec.column.MaxDefinitionLevel()),
			}
			continue
		}
		var leaves []*parquet.Column
		tree := &nestedReader{name: spec.name, root: nestedTree(spec.column, &leaves)}
		for _, leaf := range leaves {
			tree.streams = append(tree.streams, &leafStream{pages: open(column, leaf.Index()), buffer: make([]parquet.Value, 512)})
		}
		nested[column] = tree
	}
	if err := reader.prefetch(early); err != nil {
		return err
	}
	lateFetched := len(late) == 0
	if filter != nil {
		// with page offsets known, pages without a passing row are never fetched
		for column, columnReader := range flat {
			if columnReader == nil || inFilter[column] || stored[columnReader.spec.leaf].OffsetIndexOffset == 0 {
				continue
			}
			if _, err := chunks[columnReader.spec.leaf].(*parquet.FileColumnChunk).OffsetIndexFrom(reader); err == nil {
				columnReader.indexed = true
			}
		}
	}
	verdicts := map[int]*dictVerdict{}

	constant := func(column int, count int) *sqlengine.Vector {
		if position := table.partitionOf[column]; position >= 0 {
			return textVector(file.Partition[position], count)
		}
		return sqlengine.NullVector(table.columns[column].Type, count)
	}
	batchRows := int64(sqlengine.BatchRows)
	if !anyColumn {
		batchRows = emptyBatchRows
	}
	for done := int64(0); done < rows; {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := int(min(batchRows, rows-done))
		done += int64(count)
		batch := &sqlengine.Batch{Cols: make([]*sqlengine.Vector, len(table.columns)), N: count}
		var selection []int32 // nil = every row
		if filter != nil {
			data := map[int]*columnData{}
			for column, needed := range request.Columns {
				if !needed || !inFilter[column] {
					continue
				}
				switch {
				case flat[column] != nil:
					read, err := flat[column].read(count, nil, true)
					if err != nil {
						return err
					}
					data[column] = &read
				case nested[column] != nil:
					vector, err := nested[column].read(count, nil)
					if err != nil {
						return err
					}
					data[column] = &columnData{vector: vector}
				default:
					data[column] = &columnData{vector: constant(column, count)}
				}
			}
			keep := make([]bool, count)
			for row := range keep {
				keep[row] = true
			}
			applied := make([]bool, filter.Len())
			pending := false
			for condition := range applied {
				column, single := filter.Column(condition)
				if !single || data[column] == nil || data[column].codes == nil {
					pending = true
					continue
				}
				// the condition is worked out once per dictionary value, not once per row
				verdict := verdicts[condition]
				if verdict == nil || verdict.dict != data[column].dict {
					pass, passNull, err := filter.OnValues(condition, data[column].dict)
					if err != nil {
						return err
					}
					verdict = &dictVerdict{dict: data[column].dict, pass: pass, passNull: passNull, none: !passNull}
					for _, passes := range pass {
						verdict.none = verdict.none && !passes
					}
					verdicts[condition] = verdict
				}
				if verdict.none && dictionaryOnly(stored[flat[column].spec.leaf].MetaData) {
					return nil // nothing in this row group can pass
				}
				for row, code := range data[column].codes {
					if code < 0 {
						keep[row] = keep[row] && verdict.passNull
					} else {
						keep[row] = keep[row] && verdict.pass[code]
					}
				}
				applied[condition] = true
			}
			if pending {
				for column, read := range data {
					batch.Cols[column] = read.materialize()
				}
				if err := filter.Apply(batch, applied, keep); err != nil {
					return err
				}
			}
			selection = make([]int32, 0, count)
			for row, kept := range keep {
				if kept {
					selection = append(selection, int32(row))
				}
			}
			if len(selection) == 0 {
				for column, columnReader := range flat {
					if columnReader != nil && !inFilter[column] {
						columnReader.skip(int64(count))
					}
				}
				for column, tree := range nested {
					if tree != nil && !inFilter[column] {
						if err := tree.skip(int64(count)); err != nil {
							return err
						}
					}
				}
				continue
			}
			all := len(selection) == count
			for column, read := range data {
				switch {
				case all:
					batch.Cols[column] = read.materialize()
				case read.vector != nil:
					batch.Cols[column] = read.vector.Gather(selection)
				default:
					codes := make([]int32, len(selection))
					for index, row := range selection {
						codes[index] = read.codes[row]
					}
					batch.Cols[column] = read.dict.Gather(codes)
				}
			}
			if all {
				selection = nil
			}
		}
		if !lateFetched {
			if err := reader.prefetch(late); err != nil {
				return err
			}
			lateFetched = true
		}
		emitted := count
		if selection != nil {
			emitted = len(selection)
		}
		for column, needed := range request.Columns {
			if !needed || batch.Cols[column] != nil || filter != nil && inFilter[column] {
				continue
			}
			switch {
			case flat[column] != nil:
				read, err := flat[column].read(count, selection, false)
				if err != nil {
					return err
				}
				batch.Cols[column] = read.materialize()
			case nested[column] != nil:
				vector, err := nested[column].read(count, selection)
				if err != nil {
					return err
				}
				batch.Cols[column] = vector
			default:
				batch.Cols[column] = constant(column, emitted)
			}
		}
		batch.N = emitted
		if err := emit(batch); err != nil {
			return err
		}
	}
	return nil
}

// dictionaryOnly: every data page of the column chunk is dictionary encoded, going by the file's own bookkeeping.
func dictionaryOnly(info format.ColumnMetaData) bool {
	dataPages := 0
	for _, stat := range info.EncodingStats {
		if stat.PageType != format.DataPage && stat.PageType != format.DataPageV2 {
			continue
		}
		if stat.Encoding != format.PlainDictionary && stat.Encoding != format.RLEDictionary {
			return false
		}
		dataPages += int(stat.Count)
	}
	return dataPages > 0
}

// PartitionsOf reads dt=2026-01-01 style folders between a table's root and a file: names and values, in path order.
func PartitionsOf(root, key string) (names, values []string) {
	relative := strings.TrimPrefix(key, root)
	folders := strings.Split(relative, "/")
	for _, folder := range folders[:len(folders)-1] {
		if name, value, isPair := strings.Cut(folder, "="); isPair && name != "" {
			names, values = append(names, name), append(values, value)
		}
	}
	return names, values
}
