package sqlengine

import "slices"

// joinPlan is a hash join. ponytail: the right side is always the one held in memory; pick the smaller by row count if big joins matter.
type joinPlan struct {
	kind                string // inner, left, right, full, cross
	left, right         plan
	leftKeys, rightKeys []expr // over the left / right schema
	residual            []expr // over left columns followed by right columns
	columns             []planColumn
	needed              []bool
}

func (join *joinPlan) schema() []planColumn { return join.columns }
func (join *joinPlan) require(needed []bool) {
	needed = slices.Clone(needed)
	needColumns(needed, join.residual...)
	width := len(join.left.schema())
	left, right := slices.Clone(needed[:width]), slices.Clone(needed[width:])
	needColumns(left, join.leftKeys...)
	needColumns(right, join.rightKeys...)
	join.needed = needed
	join.left.require(left)
	join.right.require(right)
}
func (join *joinPlan) unordered() { join.left.unordered() }

func evalAll(expressions []expr, batch *Batch) ([]*Vector, error) {
	vectors := make([]*Vector, len(expressions))
	for index, expression := range expressions {
		vector, err := expression.eval(batch)
		if err != nil {
			return nil, err
		}
		vectors[index] = vector
	}
	return vectors, nil
}

// joinKey is the row's key bytes; ok is false when a key column is NULL (NULL joins nothing).
func joinKey(key []byte, keys []*Vector, row int) ([]byte, bool) {
	for _, vector := range keys {
		if vector.IsNull(row) {
			return key, false
		}
		key = appendKey(key, vector.Value(row))
	}
	return key, true
}

// maxJoinPairs bounds the row pairs checked for one batch of the left side.
const maxJoinPairs = 1 << 16

func (join *joinPlan) run(rc *runContext, out func(*Batch) error) error {
	leftWidth, rightWidth := len(join.left.schema()), len(join.right.schema())
	var build rowStore
	charged := int64(0)
	defer func() { _ = rc.memory.add(-charged) }()
	err := join.right.run(rc, func(batch *Batch) error {
		before := build.bytes
		build.add(batch)
		charged += build.bytes - before
		return rc.memory.add(build.bytes - before)
	})
	if err != nil {
		return err
	}
	right := build.batch(rightWidth)
	// rows with the same key are chained: heads has the first, next the following one
	heads := map[string]int32{}
	next := make([]int32, right.N)
	if len(join.rightKeys) > 0 {
		keys, err := evalAll(join.rightKeys, right)
		if err != nil {
			return err
		}
		var key []byte
		indexBytes := int64(4 * right.N)
		for row := right.N - 1; row >= 0; row-- {
			next[row] = -1
			var usable bool
			if key, usable = joinKey(key[:0], keys, row); !usable {
				continue
			}
			if head, found := heads[string(key)]; found {
				next[row] = head
			} else {
				indexBytes += int64(len(key)) + 48
			}
			heads[string(key)] = int32(row)
		}
		charged += indexBytes
		if err := rc.memory.add(indexBytes); err != nil {
			return err
		}
	}
	residual := newFilter(join.residual)
	keepLeft := join.kind == "left" || join.kind == "full"
	keepRight := join.kind == "right" || join.kind == "full"
	rightMatched := make([]bool, right.N)

	combine := func(left *Batch, leftRows, rightRows []int32) *Batch {
		combined := &Batch{Cols: make([]*Vector, leftWidth+rightWidth), N: len(leftRows)}
		for index := 0; index < leftWidth; index++ {
			if join.needed == nil || join.needed[index] {
				combined.Cols[index] = left.Cols[index].gather(leftRows)
			}
		}
		for index := 0; index < rightWidth; index++ {
			if join.needed == nil || join.needed[leftWidth+index] {
				combined.Cols[leftWidth+index] = right.Cols[index].gather(rightRows)
			}
		}
		return combined
	}
	err = join.left.run(rc, func(left *Batch) error {
		leftMatched := make([]bool, left.N)
		var leftRows, rightRows []int32
		flush := func() error {
			if len(leftRows) == 0 {
				return nil
			}
			pairs := combine(left, leftRows, rightRows)
			if residual != nil {
				keep := make([]bool, pairs.N)
				for row := range keep {
					keep[row] = true
				}
				if err := residual.Apply(pairs, nil, keep); err != nil {
					return err
				}
				kept := make([]int32, 0, pairs.N)
				for row, isKept := range keep {
					if isKept {
						kept = append(kept, int32(row))
					}
				}
				if len(kept) < pairs.N {
					leftRows, rightRows = gatherSlice(leftRows, kept), gatherSlice(rightRows, kept)
					pairs = pairs.gather(kept)
				}
			}
			for index, row := range leftRows {
				leftMatched[row] = true
				rightMatched[rightRows[index]] = true
			}
			leftRows, rightRows = leftRows[:0], rightRows[:0]
			if pairs.N == 0 {
				return nil
			}
			return out(pairs)
		}
		add := func(leftRow, rightRow int32) error {
			leftRows, rightRows = append(leftRows, leftRow), append(rightRows, rightRow)
			if len(leftRows) >= maxJoinPairs {
				return flush()
			}
			return nil
		}
		if len(join.leftKeys) == 0 {
			for leftRow := 0; leftRow < left.N; leftRow++ {
				for rightRow := 0; rightRow < right.N; rightRow++ {
					if err := add(int32(leftRow), int32(rightRow)); err != nil {
						return err
					}
				}
				if err := rc.ctx.Err(); err != nil {
					return err
				}
			}
		} else {
			keys, err := evalAll(join.leftKeys, left)
			if err != nil {
				return err
			}
			var key []byte
			for leftRow := 0; leftRow < left.N; leftRow++ {
				var usable bool
				if key, usable = joinKey(key[:0], keys, leftRow); !usable {
					continue
				}
				head, found := heads[string(key)]
				for rightRow := head; found && rightRow >= 0; rightRow = next[rightRow] {
					if err := add(int32(leftRow), rightRow); err != nil {
						return err
					}
				}
			}
		}
		if err := flush(); err != nil || !keepLeft {
			return err
		}
		for row, matched := range leftMatched {
			if !matched {
				leftRows, rightRows = append(leftRows, int32(row)), append(rightRows, -1)
			}
		}
		if len(leftRows) == 0 {
			return nil
		}
		return out(combine(left, leftRows, rightRows))
	})
	if err != nil || !keepRight {
		return err
	}
	var leftRows, rightRows []int32
	for row, matched := range rightMatched {
		if !matched {
			leftRows, rightRows = append(leftRows, -1), append(rightRows, int32(row))
		}
	}
	empty := &Batch{Cols: make([]*Vector, leftWidth)}
	for index, column := range join.left.schema() {
		empty.Cols[index] = NewVector(column.typ, 0)
	}
	for from := 0; from < len(leftRows); from += BatchRows {
		to := min(from+BatchRows, len(leftRows))
		if err := out(combine(empty, leftRows[from:to], rightRows[from:to])); err != nil {
			return err
		}
	}
	return nil
}
