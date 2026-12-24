package sqlengine

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
)

// Options tune one statement.
type Options struct {
	// MaxRows stops the statement after that many result rows; 0 = all.
	MaxRows     int64
	MemoryLimit int64
	Workers     int
	Now         time.Time
}

// Query is a statement ready to run.
type Query struct {
	Columns []Column
	root    plan
	rc      *runContext
}

// Prepare parses and plans a statement; nothing is read yet (except what resolving the tables needs).
func Prepare(ctx context.Context, catalog Catalog, statement string, options Options) (*Query, error) {
	syntax, err := parse(statement)
	if err != nil {
		return nil, err
	}
	if options.Workers <= 0 {
		options.Workers = min(runtime.GOMAXPROCS(0), 16)
	}
	if options.MemoryLimit <= 0 {
		options.MemoryLimit = DefaultMemoryLimit
	}
	if options.Now.IsZero() {
		options.Now = time.Now()
	}
	rc := &runContext{ctx: ctx, workers: options.Workers, memory: &memoryBudget{limit: options.MemoryLimit}, source: statement}
	planner := &binder{ctx: ctx, catalog: catalog, rc: rc, now: options.Now.UnixMicro()}
	root, err := planner.planQuery(syntax, nil)
	if err != nil {
		return nil, err
	}
	if options.MaxRows > 0 {
		root = &limitPlan{child: root, limit: options.MaxRows}
	}
	query := &Query{rc: rc}
	for _, column := range root.schema() {
		query.Columns = append(query.Columns, Column{Name: column.name, Type: column.typ})
	}
	query.root = finish(root)
	return query, nil
}

// Run executes the statement; batches arrive one at a time.
func (query *Query) Run(emit func(*Batch) error) error {
	err := query.root.run(query.rc, emit)
	if errors.Is(err, errStop) {
		return nil
	}
	return err
}

// MemoryTable is a table held in memory.
type MemoryTable struct {
	Cols    []Column
	Batches []*Batch
}

func (table *MemoryTable) Columns() []Column { return table.Cols }
func (table *MemoryTable) Scan(_ context.Context, request ScanRequest) ([]Part, error) {
	parts := make([]Part, len(table.Batches))
	for index, batch := range table.Batches {
		parts[index] = &memoryPart{batch: batch, request: request}
	}
	return parts, nil
}

type memoryPart struct {
	batch   *Batch
	request ScanRequest
}

func (part *memoryPart) Units(context.Context) ([]Unit, error) { return []Unit{part}, nil }
func (part *memoryPart) Read(_ context.Context, emit func(*Batch) error) error {
	batch := &Batch{Cols: make([]*Vector, len(part.batch.Cols)), N: part.batch.N}
	for index, column := range part.batch.Cols {
		if part.request.Columns[index] {
			batch.Cols[index] = column
		}
	}
	if part.request.Filter != nil {
		var err error
		if batch, err = part.request.Filter.Select(batch); err != nil {
			return err
		}
	}
	if batch.N == 0 {
		return nil
	}
	return emit(batch)
}

// MemoryCatalog names memory tables; a dotted path is joined with dots.
type MemoryCatalog map[string]Table

func (catalog MemoryCatalog) Table(_ context.Context, path []string) (Table, error) {
	if table, found := catalog[strings.Join(path, ".")]; found {
		return table, nil
	}
	return nil, fmt.Errorf("table %q does not exist", strings.Join(path, "."))
}
