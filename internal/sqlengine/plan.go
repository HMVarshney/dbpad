package sqlengine

import (
	"errors"
	"slices"
	"strings"
)

type planColumn struct {
	table, name string
	typ         Type
	// hidden columns are left out of `*` (the right side's copy of a USING column).
	hidden bool
}

// plan is a step of a query: it produces batches of its schema's width.
type plan interface {
	schema() []planColumn
	// require says which output columns the parent reads, so the rest is never read or computed.
	require(needed []bool)
	// unordered tells the step that nothing above it depends on row order.
	unordered()
	run(rc *runContext, out func(*Batch) error) error
}

func allNeeded(count int) []bool {
	needed := make([]bool, count)
	for index := range needed {
		needed[index] = true
	}
	return needed
}

func needColumns(needed []bool, expressions ...expr) {
	for _, expression := range expressions {
		if expression == nil {
			continue
		}
		for _, column := range columnsOf(expression) {
			needed[column] = true
		}
	}
}

func emitChunks(batch *Batch, out func(*Batch) error) error {
	for from := 0; from < batch.N; from += BatchRows {
		if err := out(batch.slice(from, min(from+BatchRows, batch.N))); err != nil {
			return err
		}
	}
	return nil
}

type scanPlan struct {
	table      Table
	columns    []planColumn
	needed     []bool
	conditions []expr
	stages     []func(*runContext) stage
	staged     []planColumn // the schema after the stages, when they change it
	anyOrder   bool
	// limit is how many rows the plan above wants at most; -1 = all.
	limit int64
}

func (scan *scanPlan) schema() []planColumn {
	if scan.staged != nil {
		return scan.staged
	}
	return scan.columns
}
func (scan *scanPlan) require(needed []bool) {
	if scan.needed == nil {
		scan.needed = make([]bool, len(scan.columns))
	}
	for index, isNeeded := range needed {
		scan.needed[index] = scan.needed[index] || isNeeded
	}
	needColumns(scan.needed, scan.conditions...)
}
func (scan *scanPlan) unordered() { scan.anyOrder = true }
func (scan *scanPlan) run(rc *runContext, out func(*Batch) error) error {
	request := ScanRequest{Columns: scan.needed, Filter: newFilter(scan.conditions), Prune: predicates(scan.conditions)}
	if request.Columns == nil {
		request.Columns = make([]bool, len(scan.columns))
	}
	if !scan.anyOrder && len(scan.conditions) == 0 && scan.limit > 0 {
		request.Limit = scan.limit
	}
	parts, err := scan.table.Scan(rc.ctx, request)
	if err != nil {
		return err
	}
	if scan.anyOrder {
		return readParallel(rc, parts, scan.stages, out)
	}
	ahead := rc.workers
	if len(scan.conditions) == 0 && scan.limit >= 0 && scan.limit <= 4*BatchRows {
		ahead = 1 // a plain preview: the first rows are in the first row group
	}
	return readOrdered(rc, parts, scan.stages, ahead, out)
}

type valuesPlan struct {
	columns []planColumn
	batch   *Batch
}

func (values *valuesPlan) schema() []planColumn { return values.columns }
func (values *valuesPlan) require([]bool)       {}
func (values *valuesPlan) unordered()           {}
func (values *valuesPlan) run(rc *runContext, out func(*Batch) error) error {
	return emitChunks(values.batch, out)
}

type filterPlan struct {
	child      plan
	conditions []expr
}

func (filter *filterPlan) schema() []planColumn { return filter.child.schema() }
func (filter *filterPlan) require(needed []bool) {
	needed = slices.Clone(needed)
	needColumns(needed, filter.conditions...)
	filter.child.require(needed)
}
func (filter *filterPlan) unordered() { filter.child.unordered() }
func (filter *filterPlan) stage() mapStage {
	compiled := newFilter(filter.conditions)
	return compiled.Select
}
func (filter *filterPlan) run(rc *runContext, out func(*Batch) error) error {
	apply := filter.stage()
	return filter.child.run(rc, func(batch *Batch) error { return apply.push(batch, out) })
}

type projectPlan struct {
	child       plan
	expressions []expr
	columns     []planColumn
	needed      []bool
}

func (project *projectPlan) schema() []planColumn { return project.columns }
func (project *projectPlan) require(needed []bool) {
	project.needed = needed
	below := make([]bool, len(project.child.schema()))
	for index, expression := range project.expressions {
		if needed[index] {
			needColumns(below, expression)
		}
	}
	project.child.require(below)
}
func (project *projectPlan) unordered() { project.child.unordered() }
func (project *projectPlan) stage() mapStage {
	return func(batch *Batch) (*Batch, error) {
		out := &Batch{Cols: make([]*Vector, len(project.expressions)), N: batch.N}
		for index, expression := range project.expressions {
			if project.needed != nil && !project.needed[index] {
				continue
			}
			column, err := expression.eval(batch)
			if err != nil {
				return nil, err
			}
			out.Cols[index] = column
		}
		return out, nil
	}
}
func (project *projectPlan) run(rc *runContext, out func(*Batch) error) error {
	apply := project.stage()
	return project.child.run(rc, func(batch *Batch) error {
		mapped, err := apply(batch)
		if err != nil {
			return err
		}
		return out(mapped)
	})
}

type limitPlan struct {
	child         plan
	limit, offset int64 // limit -1 = none
}

func (limit *limitPlan) schema() []planColumn  { return limit.child.schema() }
func (limit *limitPlan) require(needed []bool) { limit.child.require(needed) }
func (limit *limitPlan) unordered()            {} // which rows a LIMIT keeps follows the order below it
func (limit *limitPlan) run(rc *runContext, out func(*Batch) error) error {
	if limit.limit == 0 {
		return nil
	}
	skip, left, done := limit.offset, limit.limit, false
	err := limit.child.run(rc, func(batch *Batch) error {
		if skip >= int64(batch.N) {
			skip -= int64(batch.N)
			return nil
		}
		if skip > 0 {
			batch = batch.slice(int(skip), batch.N)
			skip = 0
		}
		if left >= 0 && int64(batch.N) >= left {
			batch, done = batch.slice(0, int(left)), true
		}
		left -= int64(batch.N)
		if err := out(batch); err != nil {
			done = false
			return err
		}
		if done {
			return errStop
		}
		return nil
	})
	if done && errors.Is(err, errStop) {
		return nil
	}
	return err
}

func rowKey(key []byte, batch *Batch, row int) []byte {
	for _, column := range batch.Cols {
		if column != nil {
			key = appendKey(key, column.Value(row))
		}
	}
	return key
}

type distinctPlan struct{ child plan }

func (distinct *distinctPlan) schema() []planColumn { return distinct.child.schema() }
func (distinct *distinctPlan) require([]bool) {
	distinct.child.require(allNeeded(len(distinct.child.schema())))
}
func (distinct *distinctPlan) unordered() {}
func (distinct *distinctPlan) run(rc *runContext, out func(*Batch) error) error {
	seen := map[string]struct{}{}
	var key []byte
	return distinct.child.run(rc, func(batch *Batch) error {
		rows := make([]int32, 0, batch.N)
		added := int64(0)
		for row := 0; row < batch.N; row++ {
			key = rowKey(key[:0], batch, row)
			if _, found := seen[string(key)]; !found {
				seen[string(key)] = struct{}{}
				rows = append(rows, int32(row))
				added += int64(len(key)) + 48
			}
		}
		if err := rc.memory.add(added); err != nil || len(rows) == 0 {
			return err
		}
		return out(batch.orGather(batch, rows))
	})
}

// orGather is gather, unless the rows are the whole batch.
func (batch *Batch) orGather(source *Batch, rows []int32) *Batch {
	if len(rows) == source.N {
		return source
	}
	return source.gather(rows)
}

// setPlan is UNION ALL, INTERSECT [ALL] and EXCEPT [ALL] (UNION is UNION ALL under a distinctPlan).
type setPlan struct {
	operator    string
	all         bool
	left, right plan
}

func (set *setPlan) schema() []planColumn { return set.left.schema() }
func (set *setPlan) require(needed []bool) {
	if set.operator != "union" {
		needed = allNeeded(len(set.left.schema()))
	}
	set.left.require(needed)
	set.right.require(needed)
}
func (set *setPlan) unordered() {
	set.left.unordered()
	set.right.unordered()
}
func (set *setPlan) run(rc *runContext, out func(*Batch) error) error {
	if set.operator == "union" {
		if err := set.left.run(rc, out); err != nil {
			return err
		}
		return set.right.run(rc, out)
	}
	counts := map[string]int{}
	var key []byte
	err := set.right.run(rc, func(batch *Batch) error {
		added := int64(0)
		for row := 0; row < batch.N; row++ {
			key = rowKey(key[:0], batch, row)
			if counts[string(key)]++; counts[string(key)] == 1 {
				added += int64(len(key)) + 56
			}
		}
		return rc.memory.add(added)
	})
	if err != nil {
		return err
	}
	intersect := set.operator == "intersect"
	emitted := map[string]struct{}{}
	return set.left.run(rc, func(batch *Batch) error {
		rows := make([]int32, 0, batch.N)
		for row := 0; row < batch.N; row++ {
			key = rowKey(key[:0], batch, row)
			count := counts[string(key)]
			keep := (count > 0) == intersect
			if set.all {
				if count > 0 {
					counts[string(key)] = count - 1
				}
			} else if keep {
				if _, found := emitted[string(key)]; found {
					keep = false
				} else {
					emitted[string(key)] = struct{}{}
				}
			}
			if keep {
				rows = append(rows, int32(row))
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return out(batch.orGather(batch, rows))
	})
}

type sortKey struct {
	column                 int
	descending, nullsFirst bool
}

// comparator orders rows of one long batch by the keys.
func comparator(batch *Batch, keys []sortKey) func(a, b int32) int {
	compares := make([]func(a, b int32) int, len(keys))
	for index, key := range keys {
		column := batch.Cols[key.column]
		var base func(a, b int32) int
		switch column.T.store() {
		case intStore:
			base = func(a, b int32) int { return order(column.I[a], column.I[b]) }
		case floatStore:
			base = func(a, b int32) int { return compareFloats(column.F[a], column.F[b]) }
		case textStore:
			base = func(a, b int32) int { return strings.Compare(column.S[a], column.S[b]) }
		case anyStore:
			base = func(a, b int32) int { return Compare(column.Value(int(a)), column.Value(int(b))) }
		default:
			base = func(a, b int32) int { return 0 }
		}
		nullOrder, direction := 1, 1
		if key.nullsFirst {
			nullOrder = -1
		}
		if key.descending {
			direction = -1
		}
		if column.T != Null && column.Null == nil {
			compares[index] = func(a, b int32) int { return direction * base(a, b) }
			continue
		}
		compares[index] = func(a, b int32) int {
			aNull, bNull := column.IsNull(int(a)), column.IsNull(int(b))
			switch {
			case aNull && bNull:
				return 0
			case aNull:
				return nullOrder
			case bNull:
				return -nullOrder
			}
			return direction * base(a, b)
		}
	}
	if len(compares) == 1 {
		return compares[0]
	}
	return func(a, b int32) int {
		for _, compare := range compares {
			if result := compare(a, b); result != 0 {
				return result
			}
		}
		return 0
	}
}

// sorter collects rows and sorts them; with a limit it only ever keeps about twice that many.
type sorter struct {
	keys    []sortKey
	limit   int64
	width   int
	store   rowStore
	memory  *memoryBudget
	charged int64
}

func (sorter *sorter) charge() error {
	delta := sorter.store.bytes - sorter.charged
	sorter.charged = sorter.store.bytes
	return sorter.memory.add(delta)
}

func (sorter *sorter) add(batch *Batch) error {
	sorter.store.add(batch)
	if sorter.limit >= 0 && int64(sorter.store.rows) > max(2*sorter.limit, 4*BatchRows) {
		sorted := sorter.sorted()
		sorter.store = rowStore{}
		sorter.store.add(sorted)
	}
	return sorter.charge()
}

func (sorter *sorter) sorted() *Batch {
	batch := sorter.store.batch(sorter.width)
	rows := allRows(batch.N)
	slices.SortStableFunc(rows, comparator(batch, sorter.keys))
	if sorter.limit >= 0 && int64(len(rows)) > sorter.limit {
		rows = rows[:sorter.limit]
	}
	sorted := batch.gather(rows)
	if sorter.limit >= 0 {
		sorted.detach()
	}
	return sorted
}

func (sorter *sorter) release() { _ = sorter.memory.add(-sorter.charged) }

type sortPlan struct {
	child plan
	keys  []sortKey
	// limit is how many rows the plan above takes from the top; -1 = all.
	limit int64
}

func (sort *sortPlan) schema() []planColumn { return sort.child.schema() }
func (sort *sortPlan) require(needed []bool) {
	needed = slices.Clone(needed)
	for _, key := range sort.keys {
		needed[key.column] = true
	}
	sort.child.require(needed)
}
func (sort *sortPlan) unordered() {}
func (sort *sortPlan) run(rc *runContext, out func(*Batch) error) error {
	sorting := &sorter{keys: sort.keys, limit: sort.limit, width: len(sort.schema()), memory: rc.memory}
	defer sorting.release()
	if err := sort.child.run(rc, sorting.add); err != nil {
		return err
	}
	return emitChunks(sorting.sorted(), out)
}

// topStage keeps each worker's own top rows, so the final sort sees few.
type topStage struct{ sorter *sorter }

func (stage *topStage) push(batch *Batch, out func(*Batch) error) error {
	return stage.sorter.add(batch)
}
func (stage *topStage) finish(out func(*Batch) error) error {
	defer stage.sorter.release()
	if stage.sorter.store.rows == 0 {
		return nil
	}
	return out(stage.sorter.sorted())
}
