package sqlengine

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"

	"github.com/shopspring/decimal"
)

type orderExpr struct {
	expression             expr
	descending, nullsFirst bool
}

// aggCall is one aggregate of a query: its arguments come first in args, then its ORDER BY keys.
type aggCall struct {
	kind     string
	args     []expr
	orderBy  []orderExpr
	star     bool
	distinct bool
	filter   expr
	t        Type
	fraction float64 // quantile
}

func (call *aggCall) inputs() []expr {
	inputs := slices.Clone(call.args)
	for _, key := range call.orderBy {
		inputs = append(inputs, key.expression)
	}
	return inputs
}

// orderMatters: the result depends on the order rows arrive in.
func (call *aggCall) orderMatters() bool {
	switch call.kind {
	case "any_value", "string_agg", "array_agg":
		return len(call.orderBy) == 0
	}
	return false
}

// aggState holds one aggregate's running values for every group, by group number.
type aggState interface {
	grow(groups int)
	update(ids []int32, args []*Vector) error
	result() *Vector
}

func grown[Element any](values []Element, count int) []Element {
	if count <= len(values) {
		return values
	}
	return append(values, make([]Element, count-len(values))...)
}

func nullsOf(seen []bool) []bool {
	var nulls []bool
	for index, isSeen := range seen {
		if !isSeen {
			if nulls == nil {
				nulls = make([]bool, len(seen))
			}
			nulls[index] = true
		}
	}
	return nulls
}

type countState struct {
	counts []int64
	star   bool
}

func (state *countState) grow(groups int) { state.counts = grown(state.counts, groups) }
func (state *countState) update(ids []int32, args []*Vector) error {
	switch {
	case state.star || args[0].T != Null && args[0].Null == nil:
		for _, id := range ids {
			state.counts[id]++
		}
	case args[0].T != Null:
		for row, id := range ids {
			if !args[0].Null[row] {
				state.counts[id]++
			}
		}
	}
	return nil
}
func (state *countState) result() *Vector {
	return &Vector{T: Int, N: len(state.counts), I: state.counts}
}

// sumState adds numbers; zero makes a group without values 0 instead of NULL (merged counts).
type sumState struct {
	t        Type
	zero     bool
	ints     []int64
	floats   []float64
	carry    []float64 // what rounding dropped from floats, so the order of adding does not change the result
	decimals []decimal.Decimal
	seen     []bool
}

func (state *sumState) grow(groups int) {
	state.seen = grown(state.seen, groups)
	switch state.t {
	case Int:
		state.ints = grown(state.ints, groups)
	case Float:
		state.floats, state.carry = grown(state.floats, groups), grown(state.carry, groups)
	default:
		state.decimals = grown(state.decimals, groups)
	}
}
func (state *sumState) update(ids []int32, args []*Vector) error {
	values := args[0]
	if values.T == Null {
		return nil
	}
	switch state.t {
	case Int:
		for row, id := range ids {
			if values.Null != nil && values.Null[row] {
				continue
			}
			before, added := state.ints[id], values.I[row]
			if sum := before + added; (sum > before) != (added > 0) {
				return errIntRange
			}
			state.ints[id] += added
			state.seen[id] = true
		}
	case Float:
		for row, id := range ids {
			if values.Null != nil && values.Null[row] {
				continue
			}
			sum, added := state.floats[id], values.F[row]
			total := sum + added
			if math.Abs(sum) >= math.Abs(added) {
				state.carry[id] += (sum - total) + added
			} else {
				state.carry[id] += (added - total) + sum
			}
			state.floats[id] = total
			state.seen[id] = true
		}
	default:
		for row, id := range ids {
			if values.Null != nil && values.Null[row] {
				continue
			}
			state.decimals[id] = state.decimals[id].Add(values.X[row].(decimal.Decimal))
			state.seen[id] = true
		}
	}
	return nil
}
func (state *sumState) result() *Vector {
	out := &Vector{T: state.t, N: len(state.seen), I: state.ints}
	if state.t == Float {
		out.F = make([]float64, len(state.floats))
		for index, sum := range state.floats {
			if out.F[index] = sum + state.carry[index]; math.IsNaN(out.F[index]) {
				out.F[index] = sum // infinities have no carry
			}
		}
	}
	if state.t == Decimal {
		out.X = make([]any, len(state.decimals))
		for index, sum := range state.decimals {
			out.X[index] = sum
		}
	}
	if !state.zero {
		out.Null = nullsOf(state.seen)
	}
	return out
}

type extremeState struct {
	t      Type
	max    bool
	ints   []int64
	floats []float64
	texts  []string
	values []Value
	seen   []bool
}

func (state *extremeState) grow(groups int) {
	state.seen = grown(state.seen, groups)
	switch state.t.store() {
	case intStore:
		state.ints = grown(state.ints, groups)
	case floatStore:
		state.floats = grown(state.floats, groups)
	case textStore:
		state.texts = grown(state.texts, groups)
	default:
		state.values = grown(state.values, groups)
	}
}
func (state *extremeState) update(ids []int32, args []*Vector) error {
	values := args[0]
	if values.T == Null {
		return nil
	}
	// better: the new value replaces the kept one
	better := func(order int) bool { return order < 0 }
	if state.max {
		better = func(order int) bool { return order > 0 }
	}
	for row, id := range ids {
		if values.Null != nil && values.Null[row] {
			continue
		}
		first := !state.seen[id]
		state.seen[id] = true
		switch state.t.store() {
		case intStore:
			if first || better(order(values.I[row], state.ints[id])) {
				state.ints[id] = values.I[row]
			}
		case floatStore:
			if first || better(compareFloats(values.F[row], state.floats[id])) {
				state.floats[id] = values.F[row]
			}
		case textStore:
			if first || better(strings.Compare(values.S[row], state.texts[id])) {
				state.texts[id] = strings.Clone(values.S[row])
			}
		default:
			if value := values.Value(row); first || better(Compare(value, state.values[id])) {
				state.values[id] = value
			}
		}
	}
	return nil
}
func (state *extremeState) result() *Vector {
	out := &Vector{T: state.t, N: len(state.seen), I: state.ints, F: state.floats, S: state.texts, Null: nullsOf(state.seen)}
	if state.t.store() == anyStore {
		out.X = make([]any, len(state.values))
		for index, value := range state.values {
			out.X[index] = value.X
		}
	}
	return out
}

type boolState struct {
	and    bool
	values []int64
	seen   []bool
}

func (state *boolState) grow(groups int) {
	state.seen = grown(state.seen, groups)
	state.values = grown(state.values, groups)
}
func (state *boolState) update(ids []int32, args []*Vector) error {
	for row, id := range ids {
		if args[0].IsNull(row) {
			continue
		}
		value := args[0].I[row]
		if !state.seen[id] {
			state.values[id], state.seen[id] = value, true
		} else if state.and {
			state.values[id] &= value
		} else {
			state.values[id] |= value
		}
	}
	return nil
}
func (state *boolState) result() *Vector {
	return &Vector{T: Bool, N: len(state.seen), I: state.values, Null: nullsOf(state.seen)}
}

// spreadState is variance and standard deviation (Welford's running mean and squared distance).
type spreadState struct {
	kind            string
	count, mean, m2 []float64
}

func (state *spreadState) grow(groups int) {
	state.count, state.mean, state.m2 = grown(state.count, groups), grown(state.mean, groups), grown(state.m2, groups)
}
func (state *spreadState) update(ids []int32, args []*Vector) error {
	for row, id := range ids {
		if args[0].IsNull(row) {
			continue
		}
		value := args[0].Value(row).asFloat()
		state.count[id]++
		delta := value - state.mean[id]
		state.mean[id] += delta / state.count[id]
		state.m2[id] += delta * (value - state.mean[id])
	}
	return nil
}
func (state *spreadState) result() *Vector {
	out := NewVector(Float, len(state.count))
	population := strings.HasSuffix(state.kind, "_pop")
	for id, count := range state.count {
		divisor := count - 1
		if population {
			divisor = count
		}
		if divisor <= 0 {
			out.SetNull(id)
			continue
		}
		out.F[id] = state.m2[id] / divisor
		if strings.HasPrefix(state.kind, "stddev") {
			out.F[id] = math.Sqrt(out.F[id])
		}
	}
	return out
}

type listItem struct {
	values []Value
}

// listState keeps every row of a group: string_agg, array_agg, median, quantile and any_value.
type listState struct {
	call   *aggCall
	groups [][]listItem
	memory *memoryBudget
}

func (state *listState) grow(groups int) { state.groups = grown(state.groups, groups) }
func (state *listState) update(ids []int32, args []*Vector) error {
	first := state.call.kind == "any_value" && len(state.call.orderBy) == 0
	added := int64(0)
	for row, id := range ids {
		if first && (len(state.groups[id]) > 0 || args[0].IsNull(row)) {
			continue
		}
		item := listItem{values: make([]Value, len(args))}
		for index, arg := range args {
			item.values[index] = detached(arg.Value(row))
			added += item.values[index].size()
		}
		state.groups[id] = append(state.groups[id], item)
	}
	return state.memory.add(added)
}
func (state *listState) result() *Vector {
	call := state.call
	out := NewVector(call.t, len(state.groups))
	keysAt := len(call.args)
	for id, items := range state.groups {
		if len(call.orderBy) > 0 {
			slices.SortStableFunc(items, func(left, right listItem) int {
				for index, key := range call.orderBy {
					a, b := left.values[keysAt+index], right.values[keysAt+index]
					result := 0
					switch {
					case a.IsNull() && b.IsNull():
					case a.IsNull() || b.IsNull():
						if result = 1; a.IsNull() == key.nullsFirst {
							result = -1
						}
					default:
						if result = Compare(a, b); key.descending {
							result = -result
						}
					}
					if result != 0 {
						return result
					}
				}
				return 0
			})
		}
		switch call.kind {
		case "array_agg":
			list := make([]any, len(items))
			for index, item := range items {
				list[index] = toJSON(item.values[0])
			}
			if len(items) == 0 {
				out.SetNull(id)
			} else {
				out.Set(id, NewJSON(list))
			}
		case "string_agg":
			var text strings.Builder
			any := false
			for _, item := range items {
				if item.values[0].IsNull() {
					continue
				}
				if any && !item.values[1].IsNull() {
					text.WriteString(item.values[1].S)
				}
				text.WriteString(item.values[0].S)
				any = true
			}
			if any {
				out.Set(id, NewText(text.String()))
			} else {
				out.SetNull(id)
			}
		case "any_value":
			out.SetNull(id)
			for _, item := range items {
				if !item.values[0].IsNull() {
					out.Null[id] = false
					out.Set(id, item.values[0])
					break
				}
			}
		default:
			var numbers []float64
			for _, item := range items {
				if !item.values[0].IsNull() {
					numbers = append(numbers, item.values[0].asFloat())
				}
			}
			if len(numbers) == 0 {
				out.SetNull(id)
				continue
			}
			slices.Sort(numbers)
			position := call.fraction * float64(len(numbers)-1)
			low := int(math.Floor(position))
			high := min(low+1, len(numbers)-1)
			out.F[id] = numbers[low] + (numbers[high]-numbers[low])*(position-float64(low))
		}
	}
	return out
}

func newAggState(call *aggCall, memory *memoryBudget) aggState {
	switch call.kind {
	case "count":
		return &countState{star: call.star}
	case "count_merge":
		return &sumState{t: Int, zero: true}
	case "sum":
		return &sumState{t: call.t}
	case "min", "max":
		return &extremeState{t: call.t, max: call.kind == "max"}
	case "bool_and", "bool_or":
		return &boolState{and: call.kind == "bool_and"}
	case "stddev_samp", "stddev_pop", "var_samp", "var_pop":
		return &spreadState{kind: call.kind}
	}
	return &listState{call: call, memory: memory}
}

// aggregator groups rows and feeds the aggregates.
type aggregator struct {
	groups   []expr
	calls    []aggCall
	states   []aggState
	keys     []*Vector
	ints     map[int64]int32
	texts    map[string]int32
	other    map[string]int32
	nullID   int32
	count    int
	distinct []map[string]struct{}
	memory   *memoryBudget
	charged  int64
	key      []byte
}

func newAggregator(groups []expr, calls []aggCall, memory *memoryBudget) *aggregator {
	aggregator := &aggregator{groups: groups, calls: calls, nullID: -1, memory: memory, distinct: make([]map[string]struct{}, len(calls))}
	for index := range calls {
		aggregator.states = append(aggregator.states, newAggState(&calls[index], memory))
		if calls[index].distinct {
			aggregator.distinct[index] = map[string]struct{}{}
		}
	}
	for _, group := range groups {
		aggregator.keys = append(aggregator.keys, &Vector{T: group.typ()})
	}
	return aggregator
}

func (aggregator *aggregator) charge(bytes int64) error {
	aggregator.charged += bytes
	return aggregator.memory.add(bytes)
}

func (aggregator *aggregator) release() { _ = aggregator.memory.add(-aggregator.charged) }

// assign gives every row its group number, making new groups as new keys appear.
func (aggregator *aggregator) assign(keys []*Vector, ids []int32) int64 {
	added := int64(0)
	create := func(row int) int32 {
		for index, key := range keys {
			value := detached(key.Value(row))
			aggregator.keys[index].appendValue(value)
			added += value.size()
		}
		added += 32 + 24*int64(len(aggregator.states))
		aggregator.count++
		return int32(aggregator.count - 1)
	}
	single := keys[0]
	switch {
	case len(keys) == 1 && single.T.store() == intStore:
		if aggregator.ints == nil {
			aggregator.ints = map[int64]int32{}
		}
		for row := range ids {
			if single.Null != nil && single.Null[row] {
				if aggregator.nullID < 0 {
					aggregator.nullID = create(row)
				}
				ids[row] = aggregator.nullID
				continue
			}
			id, found := aggregator.ints[single.I[row]]
			if !found {
				id = create(row)
				aggregator.ints[single.I[row]] = id
			}
			ids[row] = id
		}
	case len(keys) == 1 && single.T.store() == textStore:
		if aggregator.texts == nil {
			aggregator.texts = map[string]int32{}
		}
		for row := range ids {
			if single.Null != nil && single.Null[row] {
				if aggregator.nullID < 0 {
					aggregator.nullID = create(row)
				}
				ids[row] = aggregator.nullID
				continue
			}
			id, found := aggregator.texts[single.S[row]]
			if !found {
				id = create(row)
				aggregator.texts[aggregator.keys[0].S[id]] = id
			}
			ids[row] = id
		}
	default:
		if aggregator.other == nil {
			aggregator.other = map[string]int32{}
		}
		for row := range ids {
			aggregator.key = aggregator.key[:0]
			for _, key := range keys {
				aggregator.key = appendKey(aggregator.key, key.Value(row))
			}
			id, found := aggregator.other[string(aggregator.key)]
			if !found {
				id = create(row)
				aggregator.other[string(aggregator.key)] = id
				added += int64(len(aggregator.key))
			}
			ids[row] = id
		}
	}
	return added
}

func (aggregator *aggregator) add(batch *Batch) error {
	ids := make([]int32, batch.N)
	added := int64(0)
	if len(aggregator.groups) == 0 {
		aggregator.count = 1
	} else {
		keys := make([]*Vector, len(aggregator.groups))
		for index, group := range aggregator.groups {
			key, err := group.eval(batch)
			if err != nil {
				return err
			}
			keys[index] = key
		}
		added = aggregator.assign(keys, ids)
	}
	for index := range aggregator.calls {
		call := &aggregator.calls[index]
		aggregator.states[index].grow(aggregator.count)
		inputs := call.inputs()
		args := make([]*Vector, len(inputs))
		for position, input := range inputs {
			arg, err := input.eval(batch)
			if err != nil {
				return err
			}
			args[position] = arg
		}
		var rows []int32
		limited := false
		if call.filter != nil {
			mask, err := call.filter.eval(batch)
			if err != nil {
				return err
			}
			rows, limited = selectTrue(mask), true
		}
		if seen := aggregator.distinct[index]; seen != nil {
			if !limited {
				rows = allRows(batch.N)
			}
			kept := rows[:0:0]
			for _, row := range rows {
				aggregator.key = binary.AppendVarint(aggregator.key[:0], int64(ids[row]))
				for _, arg := range args[:len(call.args)] {
					aggregator.key = appendKey(aggregator.key, arg.Value(int(row)))
				}
				if _, found := seen[string(aggregator.key)]; !found {
					seen[string(aggregator.key)] = struct{}{}
					kept = append(kept, row)
					added += int64(len(aggregator.key)) + 48
				}
			}
			rows, limited = kept, true
		}
		rowIDs := ids
		if limited {
			rowIDs = gatherSlice(ids, rows)
			for position, arg := range args {
				args[position] = arg.gather(rows)
			}
		}
		if err := aggregator.states[index].update(rowIDs, args); err != nil {
			return err
		}
	}
	return aggregator.charge(added)
}

func (aggregator *aggregator) result() *Batch {
	if len(aggregator.groups) == 0 {
		aggregator.count = 1
	}
	out := &Batch{N: aggregator.count}
	out.Cols = append(out.Cols, aggregator.keys...)
	for _, state := range aggregator.states {
		state.grow(aggregator.count)
		out.Cols = append(out.Cols, state.result())
	}
	return out
}

type aggregatePlan struct {
	child   plan
	groups  []expr
	calls   []aggCall
	columns []planColumn
}

func (aggregate *aggregatePlan) schema() []planColumn { return aggregate.columns }
func (aggregate *aggregatePlan) require([]bool) {
	needed := make([]bool, len(aggregate.child.schema()))
	needColumns(needed, aggregate.groups...)
	for index := range aggregate.calls {
		needColumns(needed, aggregate.calls[index].inputs()...)
		needColumns(needed, aggregate.calls[index].filter)
	}
	aggregate.child.require(needed)
}
func (aggregate *aggregatePlan) unordered() {}
func (aggregate *aggregatePlan) orderMatters() bool {
	for index := range aggregate.calls {
		if aggregate.calls[index].orderMatters() {
			return true
		}
	}
	return false
}
func (aggregate *aggregatePlan) run(rc *runContext, out func(*Batch) error) error {
	aggregator := newAggregator(aggregate.groups, aggregate.calls, rc.memory)
	defer aggregator.release()
	if err := aggregate.child.run(rc, aggregator.add); err != nil {
		return err
	}
	return emitChunks(aggregator.result(), out)
}

// mergeable aggregates can be worked out per worker and then combined.
var mergeable = map[string]string{"count": "count_merge", "sum": "sum", "min": "min", "max": "max", "bool_and": "bool_and", "bool_or": "bool_or"}

// split turns an aggregation into a step each reading worker runs and a final step that combines their results.
func (aggregate *aggregatePlan) split() (partial func(*runContext) stage, ok bool) {
	final := make([]aggCall, len(aggregate.calls))
	for index, call := range aggregate.calls {
		merged, canMerge := mergeable[call.kind]
		if !canMerge || call.distinct || len(call.orderBy) > 0 {
			return nil, false
		}
		final[index] = aggCall{kind: merged, t: call.t, args: []expr{&columnExpr{index: len(aggregate.groups) + index, t: call.t}}}
	}
	groups, calls := aggregate.groups, aggregate.calls
	partial = func(rc *runContext) stage {
		return &partialStage{groups: groups, calls: calls, memory: rc.memory}
	}
	keys := make([]expr, len(groups))
	for index, group := range groups {
		keys[index] = &columnExpr{index: index, t: group.typ()}
	}
	aggregate.groups, aggregate.calls = keys, final
	return partial, true
}

// partialGroups is how many groups a worker holds before handing them on.
const partialGroups = 1 << 16

type partialStage struct {
	groups  []expr
	calls   []aggCall
	memory  *memoryBudget
	current *aggregator
}

func (stage *partialStage) push(batch *Batch, out func(*Batch) error) error {
	if stage.current == nil {
		stage.current = newAggregator(stage.groups, stage.calls, stage.memory)
	}
	if err := stage.current.add(batch); err != nil || stage.current.count < partialGroups {
		return err
	}
	return stage.finish(out)
}
func (stage *partialStage) finish(out func(*Batch) error) error {
	if stage.current == nil {
		return nil
	}
	result := stage.current.result()
	stage.current.release()
	stage.current = nil
	return out(result)
}
