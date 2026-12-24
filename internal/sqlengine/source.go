package sqlengine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

// Column is a column of a table or of a result.
type Column struct {
	Name string
	Type Type
}

// Catalog finds the tables a statement names. path is the name as written: "a"."b" is two parts, 'text' one.
type Catalog interface {
	Table(ctx context.Context, path []string) (Table, error)
}

// Table is something rows can be read from.
type Table interface {
	Columns() []Column
	// Scan plans a read; nothing is read until the parts are opened.
	Scan(ctx context.Context, request ScanRequest) ([]Part, error)
}

// ScanRequest says what a read needs. Batches keep the table's full width; a column not asked for stays nil.
type ScanRequest struct {
	Columns []bool
	// Filter: rows it rejects must not be emitted. nil = every row.
	Filter *Filter
	// Prune holds simple facts every emitted row satisfies, for skipping files and row groups without reading them.
	Prune []Predicate
	// Limit: the plan takes at most this many rows, in table order (a preview); 0 = it may read everything.
	Limit int64
}

// Part is one piece of a table that has to be opened before its size is known (a file).
type Part interface {
	Units(ctx context.Context) ([]Unit, error)
}

// Unit is a run of rows that can be read on its own, in parallel with others (a row group).
type Unit interface {
	Read(ctx context.Context, emit func(*Batch) error) error
}

type PredicateOp uint8

const (
	PredEq PredicateOp = iota
	PredNe
	PredLt
	PredLe
	PredGt
	PredGe
	PredIn
	PredIsNull
	PredNotNull
	PredPrefix
)

// Predicate is "column op values" over table column Column.
type Predicate struct {
	Column int
	Op     PredicateOp
	Values []Value
}

type conjunct struct {
	expression expr
	columns    []int
	safe       bool
}

// Filter is a WHERE clause as a list of conditions that must all hold.
type Filter struct{ conjuncts []conjunct }

func newFilter(conditions []expr) *Filter {
	if len(conditions) == 0 {
		return nil
	}
	filter := &Filter{}
	for _, condition := range conditions {
		filter.conjuncts = append(filter.conjuncts, conjunct{condition, columnsOf(condition), isSafe(condition)})
	}
	return filter
}

func (filter *Filter) Len() int { return len(filter.conjuncts) }

// Columns lists every column the filter reads.
func (filter *Filter) Columns() []int {
	var columns []int
	seen := map[int]bool{}
	for _, condition := range filter.conjuncts {
		for _, column := range condition.columns {
			if !seen[column] {
				seen[column] = true
				columns = append(columns, column)
			}
		}
	}
	return columns
}

// Column reports the one column condition index reads, when it reads exactly one and cannot fail.
func (filter *Filter) Column(index int) (column int, ok bool) {
	condition := filter.conjuncts[index]
	if len(condition.columns) != 1 || !condition.safe {
		return 0, false
	}
	return condition.columns[0], true
}

// OnValues runs a one-column condition over a list of that column's values (a dictionary) and over NULL.
func (filter *Filter) OnValues(index int, values *Vector) (pass []bool, passNull bool, err error) {
	condition := filter.conjuncts[index]
	run := func(input *Vector) (*Vector, error) {
		batch := &Batch{Cols: make([]*Vector, condition.columns[0]+1), N: input.N}
		batch.Cols[condition.columns[0]] = input
		return condition.expression.eval(batch)
	}
	result, err := run(values)
	if err != nil {
		return nil, false, err
	}
	pass = make([]bool, values.N)
	for row := range pass {
		pass[row] = !result.IsNull(row) && result.I[row] != 0
	}
	onNull, err := run(nullVector(values.T, 1))
	if err != nil {
		return nil, false, err
	}
	return pass, !onNull.IsNull(0) && onNull.I[0] != 0, nil
}

// Apply clears keep[row] for rows that fail; conditions marked in done were applied already.
func (filter *Filter) Apply(batch *Batch, done []bool, keep []bool) error {
	for pass := 0; pass < 2; pass++ {
		for index, condition := range filter.conjuncts {
			if done != nil && done[index] || condition.safe != (pass == 0) {
				continue
			}
			if condition.safe {
				result, err := condition.expression.eval(batch)
				if err != nil {
					return err
				}
				for row := range keep {
					keep[row] = keep[row] && !result.IsNull(row) && result.I[row] != 0
				}
				continue
			}
			// a condition that can fail only sees rows the others let through
			var rows []int32
			for row, kept := range keep {
				if kept {
					rows = append(rows, int32(row))
				}
			}
			if len(rows) == 0 {
				return nil
			}
			result, err := condition.expression.eval(batchFor(batch, condition.columns, rows))
			if err != nil {
				return err
			}
			for position, row := range rows {
				keep[row] = !result.IsNull(position) && result.I[position] != 0
			}
		}
	}
	return nil
}

// Select returns the rows of a batch that pass.
func (filter *Filter) Select(batch *Batch) (*Batch, error) {
	keep := make([]bool, batch.N)
	for row := range keep {
		keep[row] = true
	}
	if err := filter.Apply(batch, nil, keep); err != nil {
		return nil, err
	}
	rows := make([]int32, 0, batch.N)
	for row, kept := range keep {
		if kept {
			rows = append(rows, int32(row))
		}
	}
	if len(rows) == batch.N {
		return batch, nil
	}
	return batch.gather(rows), nil
}

var cmpPredicates = map[cmpOp]PredicateOp{opEq: PredEq, opNe: PredNe, opLt: PredLt, opLe: PredLe, opGt: PredGt, opGe: PredGe}

// predicates turns the conditions simple enough for it into facts a source can prune with.
func predicates(conditions []expr) []Predicate {
	var facts []Predicate
	for _, condition := range conditions {
		switch typed := condition.(type) {
		case *cmpExpr:
			column, isColumn := typed.left.(*columnExpr)
			constant, isConst := typed.right.(*constExpr)
			if isColumn && isConst && !constant.value.IsNull() && constant.value.K == column.t {
				facts = append(facts, Predicate{column.index, cmpPredicates[typed.op], []Value{constant.value}})
			}
		case *inExpr:
			if column, isColumn := typed.arg.(*columnExpr); isColumn && typed.values != nil && !typed.negated {
				facts = append(facts, Predicate{column.index, PredIn, typed.values.values})
			}
		case *isExpr:
			if column, isColumn := typed.arg.(*columnExpr); isColumn && typed.what == "null" {
				op := PredIsNull
				if typed.negated {
					op = PredNotNull
				}
				facts = append(facts, Predicate{Column: column.index, Op: op})
			}
		case *matchExpr:
			if column, isColumn := typed.arg.(*columnExpr); isColumn && typed.prefix != "" {
				facts = append(facts, Predicate{column.index, PredPrefix, []Value{NewText(typed.prefix)}})
			}
		}
	}
	return facts
}

// errStop travels up from a consumer that has all the rows it wants.
var errStop = errors.New("enough rows")

// DefaultMemoryLimit bounds what GROUP BY, ORDER BY, DISTINCT and joins may hold.
const DefaultMemoryLimit = 1 << 30

type memoryBudget struct {
	used  atomic.Int64
	limit int64
}

func (budget *memoryBudget) add(bytes int64) error {
	if budget.used.Add(bytes) > budget.limit {
		return fmt.Errorf("this query needs more than %d MB of memory: add a filter or LIMIT, or group by fewer values", budget.limit>>20)
	}
	return nil
}

type runContext struct {
	ctx     context.Context
	workers int
	memory  *memoryBudget
	source  string // the statement, for error positions
}

// stage is a step that runs inside each reading worker, before rows meet the rest of the plan.
type stage interface {
	push(batch *Batch, out func(*Batch) error) error
	finish(out func(*Batch) error) error
}

type mapStage func(batch *Batch) (*Batch, error)

func (stage mapStage) push(batch *Batch, out func(*Batch) error) error {
	mapped, err := stage(batch)
	if err != nil || mapped.N == 0 {
		return err
	}
	return out(mapped)
}
func (stage mapStage) finish(func(*Batch) error) error { return nil }

// chain links fresh stages in front of a consumer.
func chain(factories []func(*runContext) stage, rc *runContext, final func(*Batch) error) (push func(*Batch) error, finish func() error) {
	push, finish = final, func() error { return nil }
	for index := len(factories) - 1; index >= 0; index-- {
		current, next, nextFinish := factories[index](rc), push, finish
		push = func(batch *Batch) error { return current.push(batch, next) }
		finish = func() error {
			if err := current.finish(next); err != nil {
				return err
			}
			return nextFinish()
		}
	}
	return push, finish
}

// guarded turns a panic in a worker into an error: an uncaught one would end the whole app.
func guarded(work func() error) (err error) {
	defer func() {
		if panicValue := recover(); panicValue != nil {
			log.Printf("dbpad: panic while reading: %v\n%s", panicValue, debug.Stack())
			err = fmt.Errorf("dbpad hit an internal error (details in dbpad.log): %v", panicValue)
		}
	}()
	return work()
}

func guardedUnits(ctx context.Context, part Part) (units []Unit, err error) {
	err = guarded(func() (err error) {
		units, err = part.Units(ctx)
		return err
	})
	return units, err
}

func guardedRead(ctx context.Context, unit Unit, stages []func(*runContext) stage, rc *runContext, out func(*Batch) error) error {
	return guarded(func() error {
		push, finish := chain(stages, rc, out)
		if err := unit.Read(ctx, push); err != nil {
			return err
		}
		return finish()
	})
}

// readParallel reads every unit with up to rc.workers at once; batches reach out one at a time, in no order.
func readParallel(rc *runContext, parts []Part, stages []func(*runContext) stage, out func(*Batch) error) error {
	ctx, cancel := context.WithCancel(rc.ctx)
	defer cancel()
	var (
		group    sync.WaitGroup
		outMutex sync.Mutex
		failOnce sync.Once
		failure  error
	)
	fail := func(err error) {
		failOnce.Do(func() { failure = err })
		cancel()
	}
	emit := func(batch *Batch) error {
		outMutex.Lock()
		defer outMutex.Unlock()
		if ctx.Err() != nil {
			return errStop
		}
		return out(batch)
	}
	slots := make(chan struct{}, max(rc.workers, 1))
	acquire := func() bool {
		select {
		case slots <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	workerContext := &runContext{ctx: ctx, workers: 1, memory: rc.memory, source: rc.source}
	readUnit := func(unit Unit) {
		defer group.Done()
		defer func() { <-slots }()
		if err := guardedRead(ctx, unit, stages, workerContext, emit); err != nil {
			fail(err)
		}
	}
	for _, part := range parts {
		if !acquire() {
			break
		}
		group.Add(1)
		go func(part Part) {
			defer group.Done()
			units, err := guardedUnits(ctx, part)
			if err != nil || len(units) == 0 {
				<-slots
				if err != nil {
					fail(err)
				}
				return
			}
			for index, unit := range units {
				if index > 0 && !acquire() {
					return
				}
				group.Add(1)
				go readUnit(unit)
			}
		}(part)
	}
	group.Wait()
	if failure != nil {
		return failure
	}
	return rc.ctx.Err()
}

type unitResult struct {
	batches chan *Batch
	err     error
}

type opened struct {
	units []Unit
	err   error
}

// readOrdered reads units up to `ahead` at a time and hands their batches on in table order.
func readOrdered(rc *runContext, parts []Part, stages []func(*runContext) stage, ahead int, out func(*Batch) error) error {
	ctx, cancel := context.WithCancel(rc.ctx)
	var group sync.WaitGroup
	defer group.Wait()
	defer cancel()
	ahead = max(ahead, 1)
	workerContext := &runContext{ctx: ctx, workers: 1, memory: rc.memory, source: rc.source}

	// footers of the next few files are fetched while earlier files are still being read
	openings := make([]chan opened, len(parts))
	open := func(index int) {
		if index >= len(parts) || openings[index] != nil {
			return
		}
		openings[index] = make(chan opened, 1)
		group.Add(1)
		go func() {
			defer group.Done()
			units, err := guardedUnits(ctx, parts[index])
			openings[index] <- opened{units, err}
		}()
	}
	results := make(chan *unitResult, ahead-1)
	group.Add(1)
	go func() {
		defer group.Done()
		defer close(results)
		for index := range parts {
			for next := index; next < index+ahead; next++ {
				open(next)
			}
			var part opened
			select {
			case part = <-openings[index]:
			case <-ctx.Done():
				return
			}
			if part.err != nil {
				failed := &unitResult{batches: make(chan *Batch), err: part.err}
				close(failed.batches)
				select {
				case results <- failed:
				case <-ctx.Done():
				}
				return
			}
			for _, unit := range part.units {
				result := &unitResult{batches: make(chan *Batch, 4)}
				select {
				case results <- result:
				case <-ctx.Done():
					return
				}
				group.Add(1)
				go func(unit Unit) {
					defer group.Done()
					defer close(result.batches)
					result.err = guardedRead(ctx, unit, stages, workerContext, func(batch *Batch) error {
						select {
						case result.batches <- batch:
							return nil
						case <-ctx.Done():
							return errStop
						}
					})
				}(unit)
			}
		}
	}()
	for result := range results {
		for batch := range result.batches {
			if err := out(batch); err != nil {
				return err
			}
		}
		if result.err != nil && !errors.Is(result.err, errStop) {
			return result.err
		}
	}
	return rc.ctx.Err()
}
