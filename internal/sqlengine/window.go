package sqlengine

import (
	"fmt"
	"slices"

	"github.com/shopspring/decimal"
)

// windowCall is one function OVER (PARTITION BY … ORDER BY …).
type windowCall struct {
	kind      string
	args      []expr
	partition []expr
	order     []orderExpr
	star      bool
	t         Type
}

func (call *windowCall) inputs() []expr {
	inputs := append(slices.Clone(call.args), call.partition...)
	for _, key := range call.order {
		inputs = append(inputs, key.expression)
	}
	return inputs
}

// windowPlan adds one column per window function to its child's rows. It holds every row.
type windowPlan struct {
	child   plan
	calls   []windowCall
	columns []planColumn
}

func (window *windowPlan) schema() []planColumn { return window.columns }
func (window *windowPlan) require(needed []bool) {
	below := slices.Clone(needed[:len(window.child.schema())])
	for index := range window.calls {
		needColumns(below, window.calls[index].inputs()...)
	}
	window.child.require(below)
}
func (window *windowPlan) unordered() {}
func (window *windowPlan) run(rc *runContext, out func(*Batch) error) error {
	var store rowStore
	charged := int64(0)
	defer func() { _ = rc.memory.add(-charged) }()
	err := window.child.run(rc, func(batch *Batch) error {
		before := store.bytes
		store.add(batch)
		charged += store.bytes - before
		return rc.memory.add(store.bytes - before)
	})
	if err != nil {
		return err
	}
	rows := store.batch(len(window.child.schema()))
	result := &Batch{Cols: slices.Clone(rows.Cols), N: rows.N}
	for index := range window.calls {
		column, err := window.calls[index].compute(rows)
		if err != nil {
			return err
		}
		result.Cols = append(result.Cols, column)
	}
	return emitChunks(result, out)
}

func addValues(sum, value Value) (Value, error) {
	switch {
	case sum.IsNull():
		return value, nil
	case value.K == Int:
		total := sum.N + value.N
		if (total > sum.N) != (value.N > 0) {
			return Value{}, errIntRange
		}
		return NewInt(total), nil
	case value.K == Float:
		return NewFloat(sum.Float() + value.Float()), nil
	}
	return NewDecimal(sum.dec().Add(value.dec())), nil
}

func (call *windowCall) compute(rows *Batch) (*Vector, error) {
	args, err := evalAll(call.args, rows)
	if err != nil {
		return nil, err
	}
	partition, err := evalAll(call.partition, rows)
	if err != nil {
		return nil, err
	}
	// sorted is the rows by partition, then by the ORDER BY keys
	ordering := &Batch{N: rows.N, Cols: []*Vector{NewVector(Int, rows.N)}}
	keys := []sortKey{{column: 0}}
	if len(partition) > 0 {
		numbers := map[string]int64{}
		var key []byte
		for row := 0; row < rows.N; row++ {
			key = key[:0]
			for _, vector := range partition {
				key = appendKey(key, vector.Value(row))
			}
			number, found := numbers[string(key)]
			if !found {
				number = int64(len(numbers))
				numbers[string(key)] = number
			}
			ordering.Cols[0].I[row] = number
		}
	}
	for _, key := range call.order {
		vector, err := key.expression.eval(rows)
		if err != nil {
			return nil, err
		}
		ordering.Cols = append(ordering.Cols, vector)
		keys = append(keys, sortKey{column: len(ordering.Cols) - 1, descending: key.descending, nullsFirst: key.nullsFirst})
	}
	sorted := allRows(rows.N)
	slices.SortStableFunc(sorted, comparator(ordering, keys))
	samePartition := comparator(ordering, keys[:1])
	samePeers := comparator(ordering, keys)

	out := NewVector(call.t, rows.N)
	argument := func(position int) Value {
		if len(args) == 0 {
			return Value{}
		}
		return args[0].Value(int(sorted[position]))
	}
	for start := 0; start < len(sorted); {
		end := start + 1
		for end < len(sorted) && samePartition(sorted[start], sorted[end]) == 0 {
			end++
		}
		if err := call.fill(out, sorted, start, end, args, argument, samePeers); err != nil {
			return nil, err
		}
		start = end
	}
	return out, nil
}

// fill computes one partition: positions start..end of sorted.
func (call *windowCall) fill(out *Vector, sorted []int32, start, end int, args []*Vector, argument func(int) Value, samePeers func(a, b int32) int) error {
	size := end - start
	// peerEnd is the position after the last row that sorts equal to the row at position
	peerEnd := func(position int) int {
		last := position + 1
		for last < end && samePeers(sorted[position], sorted[last]) == 0 {
			last++
		}
		return last
	}
	set := func(position int, value Value) { out.Set(int(sorted[position]), value) }
	switch call.kind {
	case "row_number":
		for position := start; position < end; position++ {
			set(position, NewInt(int64(position-start+1)))
		}
	case "rank", "dense_rank", "percent_rank", "cume_dist":
		dense := int64(0)
		for position := start; position < end; {
			last := peerEnd(position)
			dense++
			value := NewInt(int64(position - start + 1))
			switch call.kind {
			case "dense_rank":
				value = NewInt(dense)
			case "percent_rank":
				value = NewFloat(0)
				if size > 1 {
					value = NewFloat(float64(position-start) / float64(size-1))
				}
			case "cume_dist":
				value = NewFloat(float64(last-start) / float64(size))
			}
			for ; position < last; position++ {
				set(position, value)
			}
		}
	case "ntile":
		buckets := int64(1)
		if len(args) > 0 && !args[0].IsNull(int(sorted[start])) {
			buckets = args[0].I[sorted[start]]
		}
		if buckets < 1 {
			return fmt.Errorf("ntile needs a number above zero")
		}
		for position := start; position < end; position++ {
			set(position, NewInt(int64(position-start)*buckets/int64(size)+1))
		}
	case "lag", "lead":
		for position := start; position < end; position++ {
			row := int(sorted[position])
			offset := int64(1)
			if len(args) > 1 && !args[1].IsNull(row) {
				offset = args[1].I[row]
			}
			if call.kind == "lag" {
				offset = -offset
			}
			value := Value{}
			if len(args) > 2 {
				value = args[2].Value(row)
			}
			if target := int64(position) + offset; target >= int64(start) && target < int64(end) {
				value = argument(int(target))
			}
			set(position, value)
		}
	case "first_value":
		for position := start; position < end; position++ {
			set(position, argument(start))
		}
	case "last_value":
		for position := start; position < end; {
			last := peerEnd(position)
			for ; position < last; position++ {
				set(position, argument(last-1))
			}
		}
	default:
		// aggregates run from the partition's start to the current row and the rows that sort equal to it
		var sum, best Value
		count := int64(0)
		for position := start; position < end; {
			last := peerEnd(position)
			if len(call.order) == 0 {
				last = end
			}
			for at := position; at < last; at++ {
				value := argument(at)
				if call.star {
					count++
					continue
				}
				if value.IsNull() {
					continue
				}
				count++
				switch call.kind {
				case "sum", "avg":
					var err error
					if sum, err = addValues(sum, value); err != nil {
						return err
					}
				case "min":
					if best.IsNull() || Compare(value, best) < 0 {
						best = value
					}
				case "max":
					if best.IsNull() || Compare(value, best) > 0 {
						best = value
					}
				}
			}
			result := best
			switch {
			case call.kind == "count":
				result = NewInt(count)
			case call.kind == "sum":
				result = sum
			case call.kind == "avg" && count > 0 && sum.K == Decimal:
				result = NewDecimal(sum.dec().Div(decimal.NewFromInt(count)))
			case call.kind == "avg" && count > 0:
				result = NewFloat(sum.asFloat() / float64(count))
			}
			for ; position < last; position++ {
				set(position, result)
			}
		}
	}
	return nil
}
