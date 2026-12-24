package sqlengine

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

type cmpOp uint8

const (
	opEq cmpOp = iota
	opNe
	opLt
	opLe
	opGt
	opGe
)

var cmpOps = map[string]cmpOp{"=": opEq, "<>": opNe, "<": opLt, "<=": opLe, ">": opGt, ">=": opGe}

// flipped is the operator with its sides swapped.
func (op cmpOp) flipped() cmpOp {
	switch op {
	case opLt:
		return opGt
	case opLe:
		return opGe
	case opGt:
		return opLt
	case opGe:
		return opLe
	}
	return op
}

func (op cmpOp) holds(order int) bool {
	switch op {
	case opEq:
		return order == 0
	case opNe:
		return order != 0
	case opLt:
		return order < 0
	case opLe:
		return order <= 0
	case opGt:
		return order > 0
	}
	return order >= 0
}

func b2i(condition bool) int64 {
	if condition {
		return 1
	}
	return 0
}

func cmpConst[Element cmp.Ordered](op cmpOp, values []Element, constant Element) []int64 {
	out := make([]int64, len(values))
	switch op {
	case opEq:
		for index, value := range values {
			out[index] = b2i(value == constant)
		}
	case opNe:
		for index, value := range values {
			out[index] = b2i(value != constant)
		}
	case opLt:
		for index, value := range values {
			out[index] = b2i(value < constant)
		}
	case opLe:
		for index, value := range values {
			out[index] = b2i(value <= constant)
		}
	case opGt:
		for index, value := range values {
			out[index] = b2i(value > constant)
		}
	case opGe:
		for index, value := range values {
			out[index] = b2i(value >= constant)
		}
	}
	return out
}

func cmpVectors[Element cmp.Ordered](op cmpOp, left, right []Element) []int64 {
	out := make([]int64, len(left))
	right = right[:len(left)]
	switch op {
	case opEq:
		for index, value := range left {
			out[index] = b2i(value == right[index])
		}
	case opNe:
		for index, value := range left {
			out[index] = b2i(value != right[index])
		}
	case opLt:
		for index, value := range left {
			out[index] = b2i(value < right[index])
		}
	case opLe:
		for index, value := range left {
			out[index] = b2i(value <= right[index])
		}
	case opGt:
		for index, value := range left {
			out[index] = b2i(value > right[index])
		}
	case opGe:
		for index, value := range left {
			out[index] = b2i(value >= right[index])
		}
	}
	return out
}

func orNulls(left, right []bool) []bool {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	out := make([]bool, len(left))
	for index := range out {
		out[index] = left[index] || right[index]
	}
	return out
}

// compareConst compares a column with one value of the same storage; NaN follows IEEE here, not Postgres.
func compareConst(op cmpOp, vector *Vector, constant Value) *Vector {
	out := &Vector{T: Bool, N: vector.N, Null: vector.Null}
	switch vector.T.store() {
	case intStore:
		out.I = cmpConst(op, vector.I, constant.N)
	case floatStore:
		out.I = cmpConst(op, vector.F, constant.Float())
	case textStore:
		out.I = cmpConst(op, vector.S, constant.S)
	case anyStore:
		out.I = make([]int64, vector.N)
		for row := range out.I {
			if !vector.IsNull(row) {
				out.I[row] = b2i(op.holds(Compare(vector.Value(row), constant)))
			}
		}
	default:
		return nullVector(Bool, vector.N)
	}
	return out
}

func compareVectors(op cmpOp, left, right *Vector) *Vector {
	if left.T == Null || right.T == Null {
		return nullVector(Bool, left.N)
	}
	out := &Vector{T: Bool, N: left.N, Null: orNulls(left.Null, right.Null)}
	switch left.T.store() {
	case intStore:
		out.I = cmpVectors(op, left.I, right.I)
	case floatStore:
		out.I = cmpVectors(op, left.F, right.F)
	case textStore:
		out.I = cmpVectors(op, left.S, right.S)
	default:
		out.I = make([]int64, left.N)
		for row := range out.I {
			if out.Null == nil || !out.Null[row] {
				out.I[row] = b2i(op.holds(Compare(left.Value(row), right.Value(row))))
			}
		}
	}
	return out
}

var errDivisionByZero = fmt.Errorf("division by zero")
var errIntRange = fmt.Errorf("bigint out of range")

func arithInts(op byte, left, right *Vector) (*Vector, error) {
	out := &Vector{T: Int, N: left.N, I: make([]int64, left.N), Null: orNulls(left.Null, right.Null)}
	isNull := func(row int) bool { return out.Null != nil && out.Null[row] }
	a, b, result := left.I, right.I[:left.N], out.I
	switch op {
	case '+':
		for row, x := range a {
			sum := x + b[row]
			if (sum > x) != (b[row] > 0) && !isNull(row) {
				return nil, errIntRange
			}
			result[row] = sum
		}
	case '-':
		for row, x := range a {
			difference := x - b[row]
			if (difference < x) != (b[row] > 0) && !isNull(row) {
				return nil, errIntRange
			}
			result[row] = difference
		}
	case '*':
		for row, x := range a {
			y := b[row]
			product := x * y
			if x != 0 && (product/x != y || x == -1 && y == math.MinInt64) && !isNull(row) {
				return nil, errIntRange
			}
			result[row] = product
		}
	case '/', '%':
		for row, x := range a {
			y := b[row]
			switch {
			case isNull(row):
			case y == 0:
				return nil, errDivisionByZero
			case y == -1:
				if op == '/' {
					if x == math.MinInt64 {
						return nil, errIntRange
					}
					result[row] = -x
				}
			case op == '/':
				result[row] = x / y
			default:
				result[row] = x % y
			}
		}
	}
	return out, nil
}

func arithFloats(op byte, left, right *Vector) (*Vector, error) {
	out := &Vector{T: Float, N: left.N, F: make([]float64, left.N), Null: orNulls(left.Null, right.Null)}
	a, b, result := left.F, right.F[:left.N], out.F
	switch op {
	case '+':
		for row, x := range a {
			result[row] = x + b[row]
		}
	case '-':
		for row, x := range a {
			result[row] = x - b[row]
		}
	case '*':
		for row, x := range a {
			result[row] = x * b[row]
		}
	case '/', '%':
		for row, x := range a {
			y := b[row]
			if y == 0 {
				if out.Null != nil && out.Null[row] {
					continue
				}
				return nil, errDivisionByZero
			}
			if op == '/' {
				result[row] = x / y
			} else {
				result[row] = math.Mod(x, y)
			}
		}
	}
	return out, nil
}

// arithValues does the arithmetic the typed loops above do not cover (decimals, dates, intervals).
func arithValues(op byte, left, right Value) (Value, error) {
	switch {
	case left.K == Decimal && right.K == Decimal:
		a, b := left.dec(), right.dec()
		switch op {
		case '+':
			return NewDecimal(a.Add(b)), nil
		case '-':
			return NewDecimal(a.Sub(b)), nil
		case '*':
			return NewDecimal(a.Mul(b)), nil
		}
		if b.IsZero() {
			return Value{}, errDivisionByZero
		}
		if op == '/' {
			// 16 digits after the point, without the zeros a division pads with
			quotient, _ := decimal.NewFromString(a.Div(b).String())
			return NewDecimal(quotient), nil
		}
		return NewDecimal(a.Mod(b)), nil
	case left.K == Date && right.K == Int:
		if op == '-' {
			return Value{K: Date, N: left.N - right.N}, nil
		}
		return Value{K: Date, N: left.N + right.N}, nil
	case left.K == Int && right.K == Date:
		return Value{K: Date, N: left.N + right.N}, nil
	case left.K == Date && right.K == Date:
		return NewInt(left.N - right.N), nil
	case left.K.temporal() && right.K.temporal():
		difference := left.micros() - right.micros()
		return Value{K: Interval, X: Span{Days: difference / microsPerDay, Micros: difference % microsPerDay}}, nil
	case left.K.temporal() && right.K == Interval:
		sign := int64(1)
		if op == '-' {
			sign = -1
		}
		kind := left.K
		if kind == Date {
			kind = Timestamp
		}
		return Value{K: kind, N: addSpan(left.micros(), right.span(), sign)}, nil
	case left.K == Interval && right.K.temporal():
		return arithValues(op, right, left)
	case left.K == Interval && right.K == Interval:
		a, b := left.span(), right.span()
		if op == '-' {
			b = Span{-b.Months, -b.Days, -b.Micros}
		}
		return Value{K: Interval, X: Span{a.Months + b.Months, a.Days + b.Days, a.Micros + b.Micros}}, nil
	case left.K == Interval && right.K.numeric():
		factor := right.asFloat()
		if op == '/' {
			if factor == 0 {
				return Value{}, errDivisionByZero
			}
			factor = 1 / factor
		}
		span := left.span()
		months := float64(span.Months) * factor
		days := float64(span.Days)*factor + (months-math.Trunc(months))*30
		micros := float64(span.Micros)*factor + (days-math.Trunc(days))*microsPerDay
		return Value{K: Interval, X: Span{int64(months), int64(days), int64(math.Round(micros))}}, nil
	case left.K.numeric() && right.K == Interval:
		return arithValues(op, right, left)
	}
	return Value{}, fmt.Errorf("cannot calculate %s %c %s", left.K, op, right.K)
}

func combineBool(and bool, left, right *Vector) *Vector {
	out := &Vector{T: Bool, N: left.N, I: make([]int64, left.N)}
	if left.Null == nil && right.Null == nil && left.T == Bool && right.T == Bool {
		a, b := left.I, right.I[:left.N]
		if and {
			for row, x := range a {
				out.I[row] = x & b[row]
			}
		} else {
			for row, x := range a {
				out.I[row] = x | b[row]
			}
		}
		return out
	}
	// decided is the value that settles the result whatever the other side is
	decided := b2i(!and)
	for row := range out.I {
		leftNull, rightNull := left.IsNull(row), right.IsNull(row)
		switch {
		case !leftNull && left.I[row] == decided, !rightNull && right.I[row] == decided:
			out.I[row] = decided
		case leftNull || rightNull:
			out.SetNull(row)
		default:
			out.I[row] = 1 - decided
		}
	}
	return out
}

// selectTrue lists the rows where a boolean vector is true.
func selectTrue(vector *Vector) []int32 {
	selection := make([]int32, 0, vector.N)
	if vector.T != Bool {
		return selection
	}
	if vector.Null == nil {
		for row, value := range vector.I {
			if value != 0 {
				selection = append(selection, int32(row))
			}
		}
		return selection
	}
	for row, value := range vector.I {
		if value != 0 && !vector.Null[row] {
			selection = append(selection, int32(row))
		}
	}
	return selection
}

func isASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}

func lowerASCII(character byte) byte {
	if character >= 'A' && character <= 'Z' {
		return character + 'a' - 'A'
	}
	return character
}

func equalFoldASCII(text, lowered string) bool {
	if len(text) != len(lowered) {
		return false
	}
	for index := 0; index < len(lowered); index++ {
		if lowerASCII(text[index]) != lowered[index] {
			return false
		}
	}
	return true
}

// containsFoldASCII finds a lower-case ASCII needle whatever the case of the text.
func containsFoldASCII(text, lowered string) bool {
	if len(lowered) == 0 {
		return true
	}
	first := lowered[0]
	for start := 0; start+len(lowered) <= len(text); start++ {
		if lowerASCII(text[start]) == first && equalFoldASCII(text[start:start+len(lowered)], lowered) {
			return true
		}
	}
	return false
}

// likeMatcher compiles a LIKE pattern; plain shapes (abc, abc%, %abc, %abc%) skip the regular expression.
func likeMatcher(pattern string, fold bool) (match func(string) bool, prefix string, err error) {
	var parts []string // literal runs between % wildcards
	var literal strings.Builder
	plain := true
	for index := 0; index < len(pattern); index++ {
		switch character := pattern[index]; character {
		case '\\':
			if index+1 < len(pattern) {
				index++
			}
			literal.WriteByte(pattern[index])
		case '%':
			parts = append(parts, literal.String())
			literal.Reset()
		case '_':
			plain = false
			literal.WriteByte(character)
		default:
			literal.WriteByte(character)
		}
	}
	parts = append(parts, literal.String())
	if !fold && plain {
		prefix = parts[0]
	}
	foldable := !fold || isASCII(pattern)
	if plain && foldable && len(parts) <= 3 && (len(parts) < 3 || parts[0] == "" && parts[2] == "") {
		lowered := func(text string) string {
			if fold {
				return strings.ToLower(text)
			}
			return text
		}
		switch {
		case len(parts) == 1:
			want := lowered(parts[0])
			if fold {
				return func(text string) bool { return equalFoldASCII(text, want) }, prefix, nil
			}
			return func(text string) bool { return text == want }, prefix, nil
		case len(parts) == 3:
			want := lowered(parts[1])
			if fold {
				return func(text string) bool { return containsFoldASCII(text, want) }, prefix, nil
			}
			return func(text string) bool { return strings.Contains(text, want) }, prefix, nil
		default:
			head, tail := lowered(parts[0]), lowered(parts[1])
			if fold {
				return func(text string) bool {
					return len(text) >= len(head)+len(tail) && equalFoldASCII(text[:len(head)], head) && equalFoldASCII(text[len(text)-len(tail):], tail)
				}, prefix, nil
			}
			return func(text string) bool {
				return len(text) >= len(head)+len(tail) && strings.HasPrefix(text, head) && strings.HasSuffix(text, tail)
			}, prefix, nil
		}
	}
	var expression strings.Builder
	expression.WriteString("(?s)^")
	if fold {
		expression.WriteString("(?i)")
	}
	for index := 0; index < len(pattern); index++ {
		switch character := pattern[index]; character {
		case '\\':
			if index+1 < len(pattern) {
				index++
			}
			expression.WriteString(regexp.QuoteMeta(pattern[index : index+1]))
		case '%':
			expression.WriteString(".*")
		case '_':
			expression.WriteString(".")
		default:
			expression.WriteString(regexp.QuoteMeta(pattern[index : index+1]))
		}
	}
	expression.WriteString("$")
	compiled, err := regexp.Compile(expression.String())
	if err != nil {
		return nil, "", fmt.Errorf("invalid LIKE pattern: %v", err)
	}
	return compiled.MatchString, prefix, nil
}
