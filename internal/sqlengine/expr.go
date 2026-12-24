package sqlengine

import (
	"fmt"
	"regexp"
	"slices"
	"sync"
)

// expr is a typed expression over a batch. Expressions hold no per-run state: workers share them.
type expr interface {
	typ() Type
	eval(batch *Batch) (*Vector, error)
	children() []expr
	withChildren(children []expr) expr
	// safe: this operation itself can never fail, whatever its inputs.
	safe() bool
}

func isSafe(expression expr) bool {
	if !expression.safe() {
		return false
	}
	for _, child := range expression.children() {
		if !isSafe(child) {
			return false
		}
	}
	return true
}

func columnsOf(expression expr) []int {
	var columns []int
	var visit func(expr)
	visit = func(current expr) {
		if column, isColumn := current.(*columnExpr); isColumn && !slices.Contains(columns, column.index) {
			columns = append(columns, column.index)
		}
		for _, child := range current.children() {
			visit(child)
		}
	}
	visit(expression)
	return columns
}

// rewrite rebuilds an expression bottom-up.
func rewrite(expression expr, change func(expr) expr) expr {
	children := expression.children()
	if len(children) > 0 {
		changed := make([]expr, len(children))
		for index, child := range children {
			changed[index] = rewrite(child, change)
		}
		expression = expression.withChildren(changed)
	}
	return change(expression)
}

// subBatch keeps the given rows of the columns an expression reads.
func subBatch(batch *Batch, columns []int, rows []int32) *Batch {
	out := &Batch{Cols: make([]*Vector, len(batch.Cols)), N: len(rows)}
	for _, column := range columns {
		out.Cols[column] = batch.Cols[column].gather(rows)
	}
	return out
}

func scatter(out *Vector, rows []int32, values *Vector) {
	if values.T == Null {
		for _, row := range rows {
			out.SetNull(int(row))
		}
		return
	}
	switch out.T.store() {
	case intStore:
		for index, row := range rows {
			out.I[row] = values.I[index]
		}
	case floatStore:
		for index, row := range rows {
			out.F[row] = values.F[index]
		}
	case textStore:
		for index, row := range rows {
			out.S[row] = values.S[index]
		}
	case anyStore:
		for index, row := range rows {
			out.X[row] = values.X[index]
		}
	}
	if values.Null != nil {
		for index, row := range rows {
			if values.Null[index] {
				out.SetNull(int(row))
			}
		}
	}
	out.F32 = out.F32 || values.F32
}

func allRows(count int) []int32 {
	rows := make([]int32, count)
	for index := range rows {
		rows[index] = int32(index)
	}
	return rows
}

type constExpr struct {
	value Value
	t     Type
}

func (expression *constExpr) typ() Type { return expression.t }
func (expression *constExpr) eval(batch *Batch) (*Vector, error) {
	return constVector(expression.value, expression.t, batch.N), nil
}
func (expression *constExpr) children() []expr         { return nil }
func (expression *constExpr) withChildren([]expr) expr { return expression }
func (expression *constExpr) safe() bool               { return true }

type columnExpr struct {
	index int
	t     Type
}

func (expression *columnExpr) typ() Type { return expression.t }
func (expression *columnExpr) eval(batch *Batch) (*Vector, error) {
	if expression.index >= len(batch.Cols) || batch.Cols[expression.index] == nil {
		return nil, fmt.Errorf("internal error: column %d was not read", expression.index)
	}
	return batch.Cols[expression.index], nil
}
func (expression *columnExpr) children() []expr         { return nil }
func (expression *columnExpr) withChildren([]expr) expr { return expression }
func (expression *columnExpr) safe() bool               { return true }

// cmpExpr compares two sides of the same storage; a constant is always on the right.
type cmpExpr struct {
	op          cmpOp
	left, right expr
}

func (expression *cmpExpr) typ() Type { return Bool }
func (expression *cmpExpr) eval(batch *Batch) (*Vector, error) {
	left, err := expression.left.eval(batch)
	if err != nil {
		return nil, err
	}
	if constant, isConst := expression.right.(*constExpr); isConst {
		if constant.value.IsNull() {
			return nullVector(Bool, batch.N), nil
		}
		return compareConst(expression.op, left, constant.value), nil
	}
	right, err := expression.right.eval(batch)
	if err != nil {
		return nil, err
	}
	return compareVectors(expression.op, left, right), nil
}
func (expression *cmpExpr) children() []expr { return []expr{expression.left, expression.right} }
func (expression *cmpExpr) withChildren(children []expr) expr {
	return &cmpExpr{expression.op, children[0], children[1]}
}
func (expression *cmpExpr) safe() bool { return true }

type arithExpr struct {
	op          byte
	left, right expr
	t           Type
}

func (expression *arithExpr) typ() Type { return expression.t }
func (expression *arithExpr) eval(batch *Batch) (*Vector, error) {
	left, err := expression.left.eval(batch)
	if err != nil {
		return nil, err
	}
	right, err := expression.right.eval(batch)
	if err != nil {
		return nil, err
	}
	switch {
	case left.T == Null || right.T == Null:
		return nullVector(expression.t, batch.N), nil
	case left.T == Int && right.T == Int:
		return arithInts(expression.op, left, right)
	case left.T == Float && right.T == Float:
		return arithFloats(expression.op, left, right)
	}
	out := NewVector(expression.t, batch.N)
	for row := 0; row < batch.N; row++ {
		a, b := left.Value(row), right.Value(row)
		if a.IsNull() || b.IsNull() {
			out.SetNull(row)
			continue
		}
		value, err := arithValues(expression.op, a, b)
		if err != nil {
			return nil, err
		}
		out.Set(row, value)
	}
	return out, nil
}
func (expression *arithExpr) children() []expr { return []expr{expression.left, expression.right} }
func (expression *arithExpr) withChildren(children []expr) expr {
	return &arithExpr{expression.op, children[0], children[1], expression.t}
}
func (expression *arithExpr) safe() bool {
	return expression.t == Float && expression.op != '/' && expression.op != '%'
}

// boolExpr is AND or OR over two or more sides.
type boolExpr struct {
	and     bool
	args    []expr
	columns [][]int
	safeArg []bool
}

func newBoolExpr(and bool, args []expr) *boolExpr {
	expression := &boolExpr{and: and, args: args}
	for _, arg := range args {
		expression.columns = append(expression.columns, columnsOf(arg))
		expression.safeArg = append(expression.safeArg, isSafe(arg))
	}
	return expression
}

func (expression *boolExpr) typ() Type { return Bool }
func (expression *boolExpr) eval(batch *Batch) (*Vector, error) {
	result, err := expression.args[0].eval(batch)
	if err != nil {
		return nil, err
	}
	decided := b2i(!expression.and)
	for index := 1; index < len(expression.args); index++ {
		arg := expression.args[index]
		// a side that can fail only sees the rows the sides before it left open
		var open []int32
		if !expression.safeArg[index] {
			for row := 0; row < batch.N; row++ {
				if result.IsNull(row) || result.I[row] != decided {
					open = append(open, int32(row))
				}
			}
			if len(open) == 0 {
				continue
			}
		}
		var next *Vector
		if len(open) == 0 || len(open) == batch.N {
			if next, err = arg.eval(batch); err != nil {
				return nil, err
			}
		} else {
			part, err := arg.eval(subBatch(batch, expression.columns[index], open))
			if err != nil {
				return nil, err
			}
			next = constVector(NewBool(expression.and), Bool, batch.N)
			scatter(next, open, part)
		}
		result = combineBool(expression.and, result, next)
	}
	if result.T == Null {
		return nullVector(Bool, batch.N), nil
	}
	return result, nil
}
func (expression *boolExpr) children() []expr { return expression.args }
func (expression *boolExpr) withChildren(children []expr) expr {
	return newBoolExpr(expression.and, children)
}
func (expression *boolExpr) safe() bool { return true }

type notExpr struct{ arg expr }

func (expression *notExpr) typ() Type { return Bool }
func (expression *notExpr) eval(batch *Batch) (*Vector, error) {
	value, err := expression.arg.eval(batch)
	if err != nil || value.T == Null {
		return nullVector(Bool, batch.N), err
	}
	out := &Vector{T: Bool, N: value.N, I: make([]int64, value.N), Null: value.Null}
	for row, flag := range value.I {
		out.I[row] = flag ^ 1
	}
	return out, nil
}
func (expression *notExpr) children() []expr                  { return []expr{expression.arg} }
func (expression *notExpr) withChildren(children []expr) expr { return &notExpr{children[0]} }
func (expression *notExpr) safe() bool                        { return true }

// isExpr is IS [NOT] NULL / TRUE / FALSE.
type isExpr struct {
	arg     expr
	what    string
	negated bool
}

func (expression *isExpr) typ() Type { return Bool }
func (expression *isExpr) eval(batch *Batch) (*Vector, error) {
	value, err := expression.arg.eval(batch)
	if err != nil {
		return nil, err
	}
	out := NewVector(Bool, batch.N)
	want := int64(1)
	if expression.what == "false" {
		want = 0
	}
	for row := range out.I {
		isNull := value.IsNull(row)
		holds := isNull
		if expression.what != "null" {
			holds = !isNull && value.I[row] == want
		}
		out.I[row] = b2i(holds != expression.negated)
	}
	return out, nil
}
func (expression *isExpr) children() []expr { return []expr{expression.arg} }
func (expression *isExpr) withChildren(children []expr) expr {
	return &isExpr{children[0], expression.what, expression.negated}
}
func (expression *isExpr) safe() bool { return true }

// distinctExpr is IS [NOT] DISTINCT FROM: a comparison where NULL equals NULL.
type distinctExpr struct {
	left, right expr
	negated     bool
}

func (expression *distinctExpr) typ() Type { return Bool }
func (expression *distinctExpr) eval(batch *Batch) (*Vector, error) {
	left, err := expression.left.eval(batch)
	if err != nil {
		return nil, err
	}
	right, err := expression.right.eval(batch)
	if err != nil {
		return nil, err
	}
	out := NewVector(Bool, batch.N)
	for row := range out.I {
		a, b := left.Value(row), right.Value(row)
		differs := a.IsNull() != b.IsNull() || !a.IsNull() && Compare(a, b) != 0
		out.I[row] = b2i(differs != expression.negated)
	}
	return out, nil
}
func (expression *distinctExpr) children() []expr { return []expr{expression.left, expression.right} }
func (expression *distinctExpr) withChildren(children []expr) expr {
	return &distinctExpr{children[0], children[1], expression.negated}
}
func (expression *distinctExpr) safe() bool { return true }

// valueSet is the right side of IN.
type valueSet struct {
	ints    map[int64]struct{}
	texts   map[string]struct{}
	keys    map[string]struct{}
	hasNull bool
	values  []Value
}

func newValueSet(typ Type, values []Value) *valueSet {
	set := &valueSet{}
	for _, value := range values {
		set.add(typ, value)
	}
	return set
}

func (set *valueSet) add(typ Type, value Value) {
	if value.IsNull() {
		set.hasNull = true
		return
	}
	set.values = append(set.values, value)
	switch typ.store() {
	case intStore:
		if set.ints == nil {
			set.ints = map[int64]struct{}{}
		}
		set.ints[value.N] = struct{}{}
	case textStore:
		if set.texts == nil {
			set.texts = map[string]struct{}{}
		}
		set.texts[value.S] = struct{}{}
	default:
		if set.keys == nil {
			set.keys = map[string]struct{}{}
		}
		set.keys[string(appendKey(nil, value))] = struct{}{}
	}
}

type inExpr struct {
	arg     expr
	set     func() (*valueSet, error)
	negated bool
	values  *valueSet // set when the list is constant
}

func (expression *inExpr) typ() Type { return Bool }
func (expression *inExpr) eval(batch *Batch) (*Vector, error) {
	value, err := expression.arg.eval(batch)
	if err != nil {
		return nil, err
	}
	set, err := expression.set()
	if err != nil {
		return nil, err
	}
	out := NewVector(Bool, batch.N)
	found := func(row int) bool { return false }
	switch value.T.store() {
	case intStore:
		found = func(row int) bool { _, ok := set.ints[value.I[row]]; return ok }
	case textStore:
		found = func(row int) bool { _, ok := set.texts[value.S[row]]; return ok }
	case floatStore, anyStore:
		var key []byte
		found = func(row int) bool {
			key = appendKey(key[:0], value.Value(row))
			_, ok := set.keys[string(key)]
			return ok
		}
	}
	for row := range out.I {
		switch {
		case value.IsNull(row):
			out.SetNull(row)
		case found(row):
			out.I[row] = b2i(!expression.negated)
		case set.hasNull:
			out.SetNull(row)
		default:
			out.I[row] = b2i(expression.negated)
		}
	}
	return out, nil
}
func (expression *inExpr) children() []expr { return []expr{expression.arg} }
func (expression *inExpr) withChildren(children []expr) expr {
	return &inExpr{children[0], expression.set, expression.negated, expression.values}
}
func (expression *inExpr) safe() bool { return expression.values != nil }

// matchExpr is LIKE, ILIKE and the regular expression operators.
type matchExpr struct {
	arg, pattern expr
	fold, regex  bool
	match        func(string) bool // set when the pattern is a constant
	prefix       string
}

func compileMatch(pattern string, fold, regex bool) (func(string) bool, string, error) {
	if !regex {
		return likeMatcher(pattern, fold)
	}
	if fold {
		pattern = "(?i)" + pattern
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, "", fmt.Errorf("invalid regular expression: %v", err)
	}
	return compiled.MatchString, "", nil
}

func newMatchExpr(arg, pattern expr, fold, regex bool) (*matchExpr, error) {
	expression := &matchExpr{arg: arg, pattern: pattern, fold: fold, regex: regex}
	if constant, isConst := pattern.(*constExpr); isConst && !constant.value.IsNull() {
		var err error
		if expression.match, expression.prefix, err = compileMatch(constant.value.S, fold, regex); err != nil {
			return nil, err
		}
	}
	return expression, nil
}

func (expression *matchExpr) typ() Type { return Bool }
func (expression *matchExpr) eval(batch *Batch) (*Vector, error) {
	value, err := expression.arg.eval(batch)
	if err != nil {
		return nil, err
	}
	if value.T == Null {
		return nullVector(Bool, batch.N), nil
	}
	out := &Vector{T: Bool, N: batch.N, I: make([]int64, batch.N), Null: value.Null}
	if match := expression.match; match != nil {
		for row, text := range value.S {
			out.I[row] = b2i(match(text))
		}
		return out, nil
	}
	patterns, err := expression.pattern.eval(batch)
	if err != nil {
		return nil, err
	}
	out.Null = nil
	var match func(string) bool
	last := ""
	for row := 0; row < batch.N; row++ {
		if value.IsNull(row) || patterns.IsNull(row) {
			out.SetNull(row)
			continue
		}
		if match == nil || patterns.S[row] != last {
			last = patterns.S[row]
			if match, _, err = compileMatch(last, expression.fold, expression.regex); err != nil {
				return nil, err
			}
		}
		out.I[row] = b2i(match(value.S[row]))
	}
	return out, nil
}
func (expression *matchExpr) children() []expr { return []expr{expression.arg, expression.pattern} }
func (expression *matchExpr) withChildren(children []expr) expr {
	changed := *expression
	changed.arg, changed.pattern = children[0], children[1]
	return &changed
}
func (expression *matchExpr) safe() bool { return expression.match != nil }

// branchExpr is CASE (conditions, then results, then ELSE) and COALESCE (no conditions): a branch only sees its rows.
type branchExpr struct {
	conditions []expr
	results    []expr
	t          Type
	columns    [][]int
}

func newBranchExpr(conditions, results []expr, typ Type) *branchExpr {
	expression := &branchExpr{conditions: conditions, results: results, t: typ}
	for _, child := range expression.children() {
		expression.columns = append(expression.columns, columnsOf(child))
	}
	return expression
}

func (expression *branchExpr) typ() Type { return expression.t }
func (expression *branchExpr) evalOn(batch *Batch, child int, rows []int32) (*Vector, error) {
	part := batch
	if len(rows) != batch.N {
		part = subBatch(batch, expression.columns[child], rows)
	}
	return expression.children()[child].eval(part)
}

func (expression *branchExpr) eval(batch *Batch) (*Vector, error) {
	out := NewVector(expression.t, batch.N)
	open := allRows(batch.N)
	coalesce := len(expression.conditions) == 0
	for index, result := range expression.results {
		if len(open) == 0 {
			break
		}
		taken, rest := open, []int32(nil)
		if !coalesce && index < len(expression.conditions) {
			condition, err := expression.evalOn(batch, index, open)
			if err != nil {
				return nil, err
			}
			taken = taken[:0:0]
			for position, row := range open {
				if !condition.IsNull(position) && condition.I[position] != 0 {
					taken = append(taken, row)
				} else {
					rest = append(rest, row)
				}
			}
		}
		if len(taken) > 0 {
			values, err := result.eval(batchFor(batch, expression.columns[len(expression.conditions)+index], taken))
			if err != nil {
				return nil, err
			}
			if coalesce {
				var kept, keptAt []int32
				for position, row := range taken {
					if values.IsNull(position) {
						rest = append(rest, row)
					} else {
						kept, keptAt = append(kept, row), append(keptAt, int32(position))
					}
				}
				if len(rest) > 0 {
					values, taken = values.gather(keptAt), kept
				}
			}
			scatter(out, taken, values)
		}
		open = rest
	}
	for _, row := range open {
		out.SetNull(int(row))
	}
	return out, nil
}

func batchFor(batch *Batch, columns []int, rows []int32) *Batch {
	if len(rows) == batch.N {
		return batch
	}
	return subBatch(batch, columns, rows)
}

func (expression *branchExpr) children() []expr {
	return append(append([]expr{}, expression.conditions...), expression.results...)
}
func (expression *branchExpr) withChildren(children []expr) expr {
	count := len(expression.conditions)
	return newBranchExpr(children[:count:count], children[count:], expression.t)
}
func (expression *branchExpr) safe() bool { return true }

type castExpr struct {
	arg   expr
	to    Type
	scale int
	try   bool
}

func (expression *castExpr) typ() Type { return expression.to }
func (expression *castExpr) eval(batch *Batch) (*Vector, error) {
	value, err := expression.arg.eval(batch)
	if err != nil {
		return nil, err
	}
	from, to := value.T, expression.to
	switch {
	case from == Null:
		return nullVector(to, batch.N), nil
	case from == to && expression.scale < 0:
		return value, nil
	case from == Int && to == Float:
		out := &Vector{T: Float, N: value.N, F: make([]float64, value.N), Null: value.Null}
		for row, number := range value.I {
			out.F[row] = float64(number)
		}
		return out, nil
	case from == Date && (to == Timestamp || to == TimestampTZ):
		out := &Vector{T: to, N: value.N, I: make([]int64, value.N), Null: value.Null}
		for row, days := range value.I {
			out.I[row] = days * microsPerDay
		}
		return out, nil
	case from.temporal() && to.temporal() && from != Date && to != Date:
		return &Vector{T: to, N: value.N, I: value.I, Null: value.Null}, nil
	}
	out := NewVector(to, batch.N)
	for row := 0; row < batch.N; row++ {
		if value.IsNull(row) {
			out.SetNull(row)
			continue
		}
		converted, err := Cast(value.Value(row), to)
		if err == nil && expression.scale >= 0 && converted.K == Decimal {
			converted = NewDecimal(converted.dec().Round(int32(expression.scale)))
		}
		if err != nil {
			if !expression.try {
				return nil, err
			}
			converted = Value{}
		}
		out.Set(row, converted)
	}
	return out, nil
}
func (expression *castExpr) children() []expr { return []expr{expression.arg} }
func (expression *castExpr) withChildren(children []expr) expr {
	return &castExpr{children[0], expression.to, expression.scale, expression.try}
}
func (expression *castExpr) safe() bool {
	from, to := expression.arg.typ(), expression.to
	return expression.try || from == Null || from == to || to == Text || from == Int && (to == Float || to == Decimal) ||
		from.temporal() && to.temporal()
}

type callExpr struct {
	name     string
	function *scalarFunc
	args     []expr
	t        Type
}

func (expression *callExpr) typ() Type { return expression.t }
func (expression *callExpr) eval(batch *Batch) (*Vector, error) {
	vectors := make([]*Vector, len(expression.args))
	for index, arg := range expression.args {
		vector, err := arg.eval(batch)
		if err != nil {
			return nil, err
		}
		vectors[index] = vector
	}
	out := NewVector(expression.t, batch.N)
	values := make([]Value, len(vectors))
rows:
	for row := 0; row < batch.N; row++ {
		for index, vector := range vectors {
			values[index] = vector.Value(row)
			if values[index].IsNull() && !expression.function.nullSafe {
				out.SetNull(row)
				continue rows
			}
		}
		result, err := expression.function.call(values)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", expression.name, err)
		}
		if result.K != expression.t && !result.IsNull() {
			if result, err = Cast(result, expression.t); err != nil {
				return nil, err
			}
		}
		out.Set(row, result)
	}
	return out, nil
}
func (expression *callExpr) children() []expr { return expression.args }
func (expression *callExpr) withChildren(children []expr) expr {
	return &callExpr{expression.name, expression.function, children, expression.t}
}
func (expression *callExpr) safe() bool { return false }

// lazyExpr is a value worked out once, on first use (a subquery).
type lazyExpr struct {
	t     Type
	once  *sync.Once
	load  func() (Value, error)
	value *Value
	err   *error
}

func newLazyExpr(typ Type, load func() (Value, error)) *lazyExpr {
	return &lazyExpr{t: typ, once: &sync.Once{}, load: load, value: new(Value), err: new(error)}
}

func (expression *lazyExpr) typ() Type { return expression.t }
func (expression *lazyExpr) eval(batch *Batch) (*Vector, error) {
	expression.once.Do(func() { *expression.value, *expression.err = expression.load() })
	if *expression.err != nil {
		return nil, *expression.err
	}
	return constVector(*expression.value, expression.t, batch.N), nil
}
func (expression *lazyExpr) children() []expr         { return nil }
func (expression *lazyExpr) withChildren([]expr) expr { return expression }
func (expression *lazyExpr) safe() bool               { return false }

// fold replaces an expression of constants by its value; one that fails stays, and fails only if rows reach it.
func fold(expression expr) expr {
	switch typed := expression.(type) {
	case *constExpr, *columnExpr, *lazyExpr:
		return expression
	case *callExpr:
		if typed.function.volatile {
			return expression
		}
	}
	children := expression.children()
	if len(children) == 0 {
		return expression
	}
	for _, child := range children {
		if _, isConst := child.(*constExpr); !isConst {
			return expression
		}
	}
	result, err := expression.eval(&Batch{N: 1})
	if err != nil {
		return expression
	}
	return &constExpr{value: result.Value(0), t: expression.typ()}
}
