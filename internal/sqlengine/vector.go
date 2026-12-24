package sqlengine

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type storage uint8

const (
	noStore storage = iota
	intStore
	floatStore
	textStore
	anyStore
)

func (typ Type) store() storage {
	switch typ {
	case Null:
		return noStore
	case Float:
		return floatStore
	case Text, Bytes:
		return textStore
	case Decimal, Interval, JSON:
		return anyStore
	}
	return intStore
}

// Vector is one column of a batch; it is never changed once the code that built it handed it on.
type Vector struct {
	T    Type
	N    int
	I    []int64 // booleans (0/1), integers, dates (days), timestamps and times (microseconds)
	F    []float64
	S    []string
	X    []any
	Null []bool // nil = no NULLs
	F32  bool   // values came from 32-bit floats: shown with their shortest text
}

// Batch is a run of rows, column by column. A column nothing needs is nil.
type Batch struct {
	Cols []*Vector
	N    int
}

// BatchRows is how many rows sources should put in a batch.
const BatchRows = 8192

func NewVector(typ Type, rows int) *Vector {
	vector := &Vector{T: typ, N: rows}
	switch typ.store() {
	case intStore:
		vector.I = make([]int64, rows)
	case floatStore:
		vector.F = make([]float64, rows)
	case textStore:
		vector.S = make([]string, rows)
	case anyStore:
		vector.X = make([]any, rows)
	}
	return vector
}

func nullVector(typ Type, rows int) *Vector {
	vector := NewVector(typ, rows)
	if typ != Null {
		vector.Null = make([]bool, rows)
		for index := range vector.Null {
			vector.Null[index] = true
		}
	}
	return vector
}

func constVector(value Value, typ Type, rows int) *Vector {
	if value.K == Null {
		return nullVector(typ, rows)
	}
	vector := NewVector(typ, rows)
	switch typ.store() {
	case intStore:
		for index := range vector.I {
			vector.I[index] = value.N
		}
	case floatStore:
		number := value.Float()
		for index := range vector.F {
			vector.F[index] = number
		}
	case textStore:
		for index := range vector.S {
			vector.S[index] = value.S
		}
	case anyStore:
		for index := range vector.X {
			vector.X[index] = value.X
		}
	}
	return vector
}

func (vector *Vector) IsNull(row int) bool {
	return vector.T == Null || vector.Null != nil && vector.Null[row]
}

func (vector *Vector) SetNull(row int) {
	if vector.T == Null {
		return
	}
	if vector.Null == nil {
		vector.Null = make([]bool, vector.N)
	}
	vector.Null[row] = true
}

// Set stores a value whose type is the vector's (or NULL).
func (vector *Vector) Set(row int, value Value) {
	if value.K == Null {
		vector.SetNull(row)
		return
	}
	switch vector.T.store() {
	case intStore:
		vector.I[row] = value.N
	case floatStore:
		vector.F[row] = value.Float()
	case textStore:
		vector.S[row] = value.S
	case anyStore:
		vector.X[row] = value.X
	}
}

func (vector *Vector) Value(row int) Value {
	if vector.IsNull(row) {
		return Value{}
	}
	switch vector.T.store() {
	case intStore:
		return Value{K: vector.T, N: vector.I[row]}
	case floatStore:
		return NewFloat(vector.F[row])
	case textStore:
		return Value{K: vector.T, S: vector.S[row]}
	}
	return Value{K: vector.T, X: vector.X[row]}
}

func (vector *Vector) hasNulls() bool {
	if vector.T == Null {
		return vector.N > 0
	}
	for _, isNull := range vector.Null {
		if isNull {
			return true
		}
	}
	return false
}

func gatherSlice[Element any](values []Element, selection []int32) []Element {
	out := make([]Element, len(selection))
	for index, row := range selection {
		if row >= 0 {
			out[index] = values[row]
		}
	}
	return out
}

// gather picks rows; a negative row gives NULL (the missing side of an outer join).
func (vector *Vector) gather(selection []int32) *Vector {
	if vector == nil {
		return nil
	}
	out := &Vector{T: vector.T, N: len(selection), F32: vector.F32}
	switch vector.T.store() {
	case intStore:
		out.I = gatherSlice(vector.I, selection)
	case floatStore:
		out.F = gatherSlice(vector.F, selection)
	case textStore:
		out.S = gatherSlice(vector.S, selection)
	case anyStore:
		out.X = gatherSlice(vector.X, selection)
	}
	if vector.T == Null {
		return out
	}
	for index, row := range selection {
		if row < 0 || vector.Null != nil && vector.Null[row] {
			if out.Null == nil {
				out.Null = make([]bool, len(selection))
			}
			out.Null[index] = true
		}
	}
	return out
}

func (vector *Vector) slice(from, to int) *Vector {
	if vector == nil {
		return nil
	}
	out := &Vector{T: vector.T, N: to - from, F32: vector.F32}
	switch vector.T.store() {
	case intStore:
		out.I = vector.I[from:to]
	case floatStore:
		out.F = vector.F[from:to]
	case textStore:
		out.S = vector.S[from:to]
	case anyStore:
		out.X = vector.X[from:to]
	}
	if vector.Null != nil {
		out.Null = vector.Null[from:to]
	}
	return out
}

// appendVector grows a vector the caller owns.
func (vector *Vector) appendVector(source *Vector) {
	sourceNulls := source.Null
	if source.T == Null && vector.T != Null {
		source = nullVector(vector.T, source.N)
		sourceNulls = source.Null
	}
	switch vector.T.store() {
	case intStore:
		vector.I = append(vector.I, source.I...)
	case floatStore:
		vector.F = append(vector.F, source.F...)
	case textStore:
		vector.S = append(vector.S, source.S...)
	case anyStore:
		vector.X = append(vector.X, source.X...)
	}
	if sourceNulls != nil && vector.Null == nil {
		vector.Null = make([]bool, vector.N, vector.N+source.N)
	}
	if vector.Null != nil {
		if sourceNulls == nil {
			sourceNulls = make([]bool, source.N)
		}
		vector.Null = append(vector.Null, sourceNulls...)
	}
	vector.F32 = vector.F32 || source.F32
	vector.N += source.N
}

// size is roughly the memory the vector's own values take.
func (vector *Vector) size() int64 {
	if vector == nil {
		return 0
	}
	size := int64(vector.N)
	switch vector.T.store() {
	case intStore, floatStore:
		size += 8 * int64(vector.N)
	case textStore:
		size += 16 * int64(vector.N)
		for _, text := range vector.S {
			size += int64(len(text))
		}
	case anyStore:
		for row := range vector.X {
			size += vector.Value(row).size()
		}
	}
	return size
}

func (batch *Batch) size() int64 {
	size := int64(0)
	for _, column := range batch.Cols {
		size += column.size()
	}
	return size
}

func (batch *Batch) gather(selection []int32) *Batch {
	out := &Batch{Cols: make([]*Vector, len(batch.Cols)), N: len(selection)}
	for index, column := range batch.Cols {
		out.Cols[index] = column.gather(selection)
	}
	return out
}

func (batch *Batch) slice(from, to int) *Batch {
	out := &Batch{Cols: make([]*Vector, len(batch.Cols)), N: to - from}
	for index, column := range batch.Cols {
		out.Cols[index] = column.slice(from, to)
	}
	return out
}

// rowStore collects batches into one long batch (sort, join build, window).
type rowStore struct {
	cols  []*Vector
	rows  int
	bytes int64
}

func (store *rowStore) add(batch *Batch) {
	if store.cols == nil {
		store.cols = make([]*Vector, len(batch.Cols))
	}
	for index, column := range batch.Cols {
		if column == nil {
			continue
		}
		if store.cols[index] == nil {
			store.cols[index] = &Vector{T: column.T}
			if store.rows > 0 {
				store.cols[index].appendVector(nullVector(column.T, store.rows))
			}
		}
		store.cols[index].appendVector(column)
	}
	store.rows += batch.N
	store.bytes += batch.size()
}

func (store *rowStore) batch(width int) *Batch {
	cols := store.cols
	if cols == nil {
		cols = make([]*Vector, width)
	}
	return &Batch{Cols: cols, N: store.rows}
}

// maxSafeInteger is the largest integer a JavaScript number holds exactly.
const maxSafeInteger = 1<<53 - 1

// Output is a value as dbpad sends it to the grid: numbers that JSON would damage become text.
func (vector *Vector) Output(row int) any {
	if vector.IsNull(row) {
		return nil
	}
	switch vector.T {
	case Bool:
		return vector.I[row] != 0
	case Int:
		if number := vector.I[row]; number > maxSafeInteger || number < -maxSafeInteger {
			return strconv.FormatInt(number, 10)
		}
		return vector.I[row]
	case Float:
		number := vector.F[row]
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return formatFloat(number)
		}
		if vector.F32 {
			number, _ = strconv.ParseFloat(strconv.FormatFloat(number, 'g', -1, 32), 64)
		}
		return number
	case Text, Bytes:
		if text := vector.S[row]; utf8.ValidString(text) {
			return text
		}
		return Value{K: Bytes, S: vector.S[row]}.String()
	case TimestampTZ:
		return vector.Value(row).Time().Format("2006-01-02T15:04:05.999999Z")
	case JSON:
		return vector.X[row]
	}
	return vector.Value(row).String()
}

// appendValue grows a vector the caller owns by one value of its type (or NULL).
func (vector *Vector) appendValue(value Value) {
	switch vector.T.store() {
	case intStore:
		vector.I = append(vector.I, value.N)
	case floatStore:
		vector.F = append(vector.F, math.Float64frombits(uint64(value.N)))
	case textStore:
		vector.S = append(vector.S, value.S)
	case anyStore:
		vector.X = append(vector.X, value.X)
	}
	if value.K == Null && vector.Null == nil && vector.T != Null {
		vector.Null = make([]bool, vector.N, vector.N+1)
	}
	if vector.Null != nil {
		vector.Null = append(vector.Null, value.K == Null)
	}
	vector.N++
}

// detached copies a text value out of the file page it points into, so keeping it does not keep the page.
func detached(value Value) Value {
	if value.K == Text || value.K == Bytes {
		value.S = strings.Clone(value.S)
	}
	return value
}

// detach does the same for every text of a batch that is kept for long.
func (batch *Batch) detach() {
	for _, column := range batch.Cols {
		if column != nil && column.T.store() == textStore {
			for row, text := range column.S {
				column.S[row] = strings.Clone(text)
			}
		}
	}
}

// Gather picks rows of a vector; a negative row gives NULL.
func (vector *Vector) Gather(rows []int32) *Vector { return vector.gather(rows) }

// Slice is the rows from..to of a vector, sharing its memory.
func (vector *Vector) Slice(from, to int) *Vector { return vector.slice(from, to) }

// CastVector converts a column to another type; values that do not convert are an error.
func CastVector(vector *Vector, to Type) (*Vector, error) {
	if vector.T == to {
		return vector, nil
	}
	if !canCast(vector.T, to) {
		return nil, fmt.Errorf("cannot read %s as %s", vector.T, to)
	}
	cast := &castExpr{arg: &columnExpr{index: 0, t: vector.T}, to: to, scale: -1}
	return cast.eval(&Batch{Cols: []*Vector{vector}, N: vector.N})
}

// Append grows a vector the caller owns by one value of its type (or NULL).
func (vector *Vector) Append(value Value) { vector.appendValue(value) }

// NullVector is a column of NULLs.
func NullVector(typ Type, rows int) *Vector { return nullVector(typ, rows) }
