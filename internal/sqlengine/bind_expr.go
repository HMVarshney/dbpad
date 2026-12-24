package sqlengine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

type scope struct {
	columns []planColumn
	outer   *scope
}

func (scope *scope) find(table, name string) (int, error) {
	for _, fold := range []bool{false, true} {
		same := func(left, right string) bool {
			if fold {
				return strings.EqualFold(left, right)
			}
			return left == right
		}
		var found []int
		for index, column := range scope.columns {
			if same(column.name, name) && (table == "" && !column.hidden || table != "" && same(column.table, table)) {
				found = append(found, index)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			return 0, fmt.Errorf("column %q is ambiguous: write it as table.column", name)
		}
	}
	for outer := scope.outer; outer != nil; outer = outer.outer {
		if _, err := (&scopeOnly{outer}).find(table, name); err == nil {
			return 0, fmt.Errorf("column %q belongs to the outer query: subqueries that use outer columns are not supported, use a JOIN", name)
		}
	}
	if table != "" {
		known := false
		for _, column := range scope.columns {
			known = known || strings.EqualFold(column.table, table)
		}
		if !known {
			return 0, fmt.Errorf("table %q is not in the FROM clause", table)
		}
	}
	var names []string
	for _, column := range scope.columns {
		if !column.hidden && len(names) < 12 {
			names = append(names, column.name)
		}
	}
	if len(names) == 0 {
		return 0, fmt.Errorf("column %q does not exist", name)
	}
	return 0, fmt.Errorf("column %q does not exist; columns here: %s", name, strings.Join(names, ", "))
}

// scopeOnly looks a name up without walking further out.
type scopeOnly struct{ scope *scope }

func (only *scopeOnly) find(table, name string) (int, error) {
	return (&scope{columns: only.scope.columns}).find(table, name)
}

type aggContext struct {
	input  *scope
	groups map[string]int
	types  []Type
	calls  []aggCall
	index  map[string]int
}

type windowContext struct{ calls []windowCall }

// windowBase marks a window function's column until the plan below it has its final width.
const windowBase = 1 << 24

// bindContext says where an expression stands and so what it may contain.
type bindContext struct {
	scope       *scope
	agg         *aggContext
	windows     *windowContext
	clause      string
	inAggregate bool
}

type cteScope struct {
	query  *namedQuery
	parent *cteScope
}

type binder struct {
	ctx     context.Context
	catalog Catalog
	rc      *runContext
	now     int64 // microseconds
	ctes    *cteScope
	depth   int
}

// boundNode is an already bound expression standing in the syntax tree (an expanded `*`).
type boundNode struct{ expression expr }

// untypedExpr is a quoted literal that takes its type from what it is used with; alone it is text.
type untypedExpr struct{ text string }

func (expression *untypedExpr) typ() Type { return Text }
func (expression *untypedExpr) eval(batch *Batch) (*Vector, error) {
	return constVector(NewText(expression.text), Text, batch.N), nil
}
func (expression *untypedExpr) children() []expr         { return nil }
func (expression *untypedExpr) withChildren([]expr) expr { return expression }
func (expression *untypedExpr) safe() bool               { return true }

func untypedText(expression expr) (string, bool) {
	untyped, isUntyped := expression.(*untypedExpr)
	if !isUntyped {
		return "", false
	}
	return untyped.text, true
}

func isNullConst(expression expr) bool {
	constant, isConst := expression.(*constExpr)
	return isConst && constant.value.IsNull() && constant.t == Null
}

// settle makes a literal nothing gave a type plain text.
func settle(expression expr) expr {
	if text, isUntyped := untypedText(expression); isUntyped {
		return &constExpr{value: NewText(text), t: Text}
	}
	return expression
}

func castTo(expression expr, to Type) (expr, error) {
	if text, isUntyped := untypedText(expression); isUntyped {
		value, err := Cast(NewText(text), to)
		if err != nil {
			return nil, err
		}
		return &constExpr{value: value, t: to}, nil
	}
	from := expression.typ()
	switch {
	case from == to:
		return expression, nil
	case isNullConst(expression):
		return &constExpr{t: to}, nil
	case !canCast(from, to):
		return nil, fmt.Errorf("cannot cast %s to %s", from, to)
	}
	return fold(&castExpr{arg: expression, to: to, scale: -1}), nil
}

func commonType(left, right Type) (Type, bool) {
	textLike := func(typ Type) bool { return typ == Text || typ == Bytes }
	switch {
	case left == right, right == Null:
		return left, true
	case left == Null:
		return right, true
	case left.numeric() && right.numeric():
		if left == Float || right == Float {
			return Float, true
		}
		return Decimal, true
	case left.temporal() && right.temporal():
		if left == TimestampTZ || right == TimestampTZ {
			return TimestampTZ, true
		}
		return Timestamp, true
	case textLike(left) && textLike(right):
		return Text, true
	}
	return Null, false
}

// unify gives several expressions one type: literals and NULLs follow the typed ones.
func unify(expressions []expr, what string) ([]expr, Type, error) {
	common, anyUntyped := Null, false
	for _, expression := range expressions {
		if _, isUntyped := untypedText(expression); isUntyped {
			anyUntyped = true
			continue
		}
		merged, ok := commonType(common, expression.typ())
		if !ok {
			return nil, Null, fmt.Errorf("cannot use %s and %s together in %s: cast one of them, for example with ::%s",
				common, expression.typ(), what, castName(common))
		}
		common = merged
	}
	if common == Null {
		if !anyUntyped {
			return expressions, Null, nil
		}
		common = Text
	}
	unified := make([]expr, len(expressions))
	for index, expression := range expressions {
		converted, err := castTo(expression, common)
		if err != nil {
			return nil, Null, err
		}
		unified[index] = converted
	}
	return unified, common, nil
}

func castName(typ Type) string {
	for _, name := range []string{"text", "bigint", "numeric", "float8", "boolean", "date", "timestamp", "timestamptz", "time", "interval", "jsonb", "bytea"} {
		if typesByName[name] == typ {
			return name
		}
	}
	return "text"
}

func coerceBool(expression expr, clause string) (expr, error) {
	if _, isUntyped := untypedText(expression); isUntyped || isNullConst(expression) {
		return castTo(expression, Bool)
	}
	if expression.typ() != Bool && expression.typ() != Null {
		return nil, fmt.Errorf("%s needs a true/false condition, not a value of type %s", clause, expression.typ())
	}
	return expression, nil
}

func (binder *binder) compare(op cmpOp, left, right expr) (expr, error) {
	sides, common, err := unify([]expr{left, right}, "a comparison")
	if err != nil {
		return nil, err
	}
	if common == Null {
		return &constExpr{t: Bool}, nil
	}
	left, right = sides[0], sides[1]
	if _, leftConst := left.(*constExpr); leftConst {
		left, right, op = right, left, op.flipped()
	}
	return fold(&cmpExpr{op: op, left: left, right: right}), nil
}

func (binder *binder) arith(op byte, left, right expr) (expr, error) {
	// a literal takes the type of the other side; next to a date it is an interval when it reads as one
	adopt := func(literal, other expr) (expr, error) {
		text, _ := untypedText(literal)
		target := other.typ()
		_, otherUntyped := untypedText(other)
		_, readsAsInterval := parseInterval(text)
		switch {
		case otherUntyped || isNullConst(other):
			target = Decimal
		case target.temporal() && readsAsInterval:
			target = Interval
		case target == Interval && (op == '*' || op == '/'):
			target = Float
		case target == Int:
			if _, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err != nil {
				target = Decimal
			}
		}
		return castTo(literal, target)
	}
	var err error
	if _, isUntyped := untypedText(left); isUntyped {
		if left, err = adopt(left, right); err != nil {
			return nil, err
		}
	}
	if _, isUntyped := untypedText(right); isUntyped {
		if right, err = adopt(right, left); err != nil {
			return nil, err
		}
	}
	leftType, rightType := left.typ(), right.typ()
	result := Null
	switch {
	case leftType == Null || rightType == Null:
		if result = leftType; result == Null {
			result = rightType
		}
	case leftType.numeric() && rightType.numeric():
		sides, common, err := unify([]expr{left, right}, "a calculation")
		if err != nil {
			return nil, err
		}
		left, right, result = sides[0], sides[1], common
	case leftType == Date && rightType == Int && (op == '+' || op == '-'), leftType == Int && rightType == Date && op == '+':
		result = Date
	case leftType == Date && rightType == Date && op == '-':
		result = Int
	case leftType.temporal() && rightType.temporal() && op == '-':
		result = Interval
	case leftType.temporal() && rightType == Interval && (op == '+' || op == '-'), leftType == Interval && rightType.temporal() && op == '+':
		if result = leftType; result == Interval {
			result = rightType
		}
		if result == Date {
			result = Timestamp
		}
	case leftType == Interval && rightType == Interval && (op == '+' || op == '-'):
		result = Interval
	case leftType == Interval && rightType.numeric() && (op == '*' || op == '/'), leftType.numeric() && rightType == Interval && op == '*':
		result = Interval
	default:
		return nil, fmt.Errorf("cannot calculate %s %c %s: cast one side, for example with ::numeric", leftType, op, rightType)
	}
	return fold(&arithExpr{op: op, left: left, right: right, t: result}), nil
}

func (binder *binder) bindAll(nodes []node, bc *bindContext) ([]expr, error) {
	bound := make([]expr, len(nodes))
	for index, child := range nodes {
		expression, err := binder.bind(child, bc)
		if err != nil {
			return nil, err
		}
		bound[index] = expression
	}
	return bound, nil
}

func (binder *binder) bind(syntax node, bc *bindContext) (expr, error) {
	if bc.agg != nil {
		if index, found := bc.agg.groups[binder.format(syntax, bc.agg.input)]; found {
			return &columnExpr{index: index, t: bc.agg.types[index]}, nil
		}
	}
	switch typed := syntax.(type) {
	case literalNode:
		return &constExpr{value: typed.value, t: typed.value.K}, nil
	case untypedNode:
		return &untypedExpr{text: typed.text}, nil
	case boundNode:
		if bc.agg != nil {
			return nil, fmt.Errorf("with GROUP BY, list the columns instead of *")
		}
		return typed.expression, nil
	case columnNode:
		if bc.agg != nil {
			return nil, fmt.Errorf("column %q must be in GROUP BY or inside an aggregate such as count() or max()", typed.name)
		}
		index, err := bc.scope.find(typed.table, typed.name)
		if err != nil {
			return nil, syntaxErrorAt(binder.rc.source, typed.at, "%s", err.Error())
		}
		return &columnExpr{index: index, t: bc.scope.columns[index].typ}, nil
	case starNode:
		return nil, fmt.Errorf("* can only stand alone in the SELECT list or inside count(*)")
	case unaryNode:
		operand, err := binder.bind(typed.operand, bc)
		if err != nil {
			return nil, err
		}
		if typed.operator == "not" {
			if operand, err = coerceBool(operand, "NOT"); err != nil {
				return nil, err
			}
			return fold(&notExpr{arg: operand}), nil
		}
		if operand.typ() == Interval {
			return binder.arith('*', operand, &constExpr{value: NewInt(-1), t: Int})
		}
		return binder.arith('-', &constExpr{value: NewInt(0), t: Int}, operand)
	case binaryNode:
		return binder.binary(typed, bc)
	case isNode:
		operand, err := binder.bind(typed.operand, bc)
		if err != nil {
			return nil, err
		}
		if typed.what == "distinct" {
			other, err := binder.bind(typed.other, bc)
			if err != nil {
				return nil, err
			}
			sides, _, err := unify([]expr{operand, other}, "IS DISTINCT FROM")
			if err != nil {
				return nil, err
			}
			return fold(&distinctExpr{left: sides[0], right: sides[1], negated: typed.negated}), nil
		}
		if typed.what != "null" {
			if operand, err = coerceBool(operand, "IS "+strings.ToUpper(typed.what)); err != nil {
				return nil, err
			}
		}
		return fold(&isExpr{arg: settle(operand), what: typed.what, negated: typed.negated}), nil
	case inNode:
		return binder.in(typed, bc)
	case caseNode:
		var conditions, results []expr
		for _, when := range typed.whens {
			condition := when.condition
			if typed.operand != nil {
				condition = binaryNode{"=", typed.operand, when.condition}
			}
			bound, err := binder.bind(condition, bc)
			if err != nil {
				return nil, err
			}
			if bound, err = coerceBool(bound, "CASE WHEN"); err != nil {
				return nil, err
			}
			result, err := binder.bind(when.result, bc)
			if err != nil {
				return nil, err
			}
			conditions, results = append(conditions, bound), append(results, result)
		}
		if typed.otherwise != nil {
			otherwise, err := binder.bind(typed.otherwise, bc)
			if err != nil {
				return nil, err
			}
			results = append(results, otherwise)
		}
		results, common, err := unify(results, "CASE")
		if err != nil {
			return nil, err
		}
		return fold(newBranchExpr(conditions, results, common)), nil
	case castNode:
		operand, err := binder.bind(typed.operand, bc)
		if err != nil {
			return nil, err
		}
		if text, isUntyped := untypedText(operand); isUntyped {
			operand = &constExpr{value: NewText(text), t: Text}
		}
		if !canCast(operand.typ(), typed.to) {
			return nil, fmt.Errorf("cannot cast %s to %s", operand.typ(), typed.to)
		}
		return fold(&castExpr{arg: operand, to: typed.to, scale: typed.scale, try: typed.try}), nil
	case callNode:
		return binder.call(typed, bc)
	case indexNode:
		return binder.call(callNode{name: "json_get", arguments: []node{typed.operand, typed.index}}, bc)
	case subqueryNode:
		return binder.subquery(typed, bc)
	}
	return nil, fmt.Errorf("internal error: unexpected %T", syntax)
}

func (binder *binder) binary(typed binaryNode, bc *bindContext) (expr, error) {
	if typed.operator == "and" || typed.operator == "or" {
		// a chain of ANDs is one node, however long
		var sides []expr
		var collect func(node) error
		collect = func(current node) error {
			if inner, isBinary := current.(binaryNode); isBinary && inner.operator == typed.operator {
				if err := collect(inner.left); err != nil {
					return err
				}
				return collect(inner.right)
			}
			bound, err := binder.bind(current, bc)
			if err != nil {
				return err
			}
			if bound, err = coerceBool(bound, strings.ToUpper(typed.operator)); err != nil {
				return err
			}
			sides = append(sides, bound)
			return nil
		}
		if err := collect(typed); err != nil {
			return nil, err
		}
		return fold(newBoolExpr(typed.operator == "and", sides)), nil
	}
	left, err := binder.bind(typed.left, bc)
	if err != nil {
		return nil, err
	}
	right, err := binder.bind(typed.right, bc)
	if err != nil {
		return nil, err
	}
	if op, isComparison := cmpOps[typed.operator]; isComparison {
		return binder.compare(op, left, right)
	}
	switch typed.operator {
	case "+", "-", "*", "/", "%":
		return binder.arith(typed.operator[0], left, right)
	case "||":
		return binder.function("||", []expr{left, right})
	case "->":
		return binder.function("json_get", []expr{left, right})
	case "->>":
		return binder.function("json_get_text", []expr{left, right})
	}
	// LIKE, ILIKE and the regular expression operators
	if left, err = coerceArg(left, 't', typed.operator, 1); err != nil {
		return nil, err
	}
	if right, err = coerceArg(right, 't', typed.operator, 2); err != nil {
		return nil, err
	}
	regex := strings.Contains(typed.operator, "~")
	fold_ := typed.operator == "ilike" || strings.HasSuffix(typed.operator, "*")
	match, err := newMatchExpr(left, right, fold_, regex)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(typed.operator, "!") {
		return fold(&notExpr{arg: match}), nil
	}
	return fold(match), nil
}

func (binder *binder) in(typed inNode, bc *bindContext) (expr, error) {
	operand, err := binder.bind(typed.operand, bc)
	if err != nil {
		return nil, err
	}
	if typed.query != nil {
		query, err := binder.subplan(typed.query, bc.scope)
		if err != nil {
			return nil, err
		}
		if len(query.schema()) != 1 {
			return nil, fmt.Errorf("a subquery after IN must return one column")
		}
		sides, common, err := unify([]expr{operand, &columnExpr{t: query.schema()[0].typ}}, "IN")
		if err != nil {
			return nil, err
		}
		rc := binder.rc
		load := sync.OnceValues(func() (*valueSet, error) {
			set := &valueSet{}
			err := query.run(rc, func(batch *Batch) error {
				for row := 0; row < batch.N; row++ {
					value, err := Cast(batch.Cols[0].Value(row), common)
					if err != nil {
						return err
					}
					set.add(common, detached(value))
				}
				return rc.memory.add(int64(batch.N) * 64)
			})
			return set, err
		})
		return &inExpr{arg: sides[0], set: load, negated: typed.negated}, nil
	}
	values, err := binder.bindAll(typed.values, bc)
	if err != nil {
		return nil, err
	}
	all, common, err := unify(append([]expr{operand}, values...), "IN")
	if err != nil {
		return nil, err
	}
	if common == Null {
		return &constExpr{t: Bool}, nil
	}
	operand, values = all[0], all[1:]
	set := &valueSet{}
	for _, value := range values {
		constant, isConst := value.(*constExpr)
		if !isConst {
			set = nil
			break
		}
		set.add(common, constant.value)
	}
	if set != nil {
		return fold(&inExpr{arg: operand, set: func() (*valueSet, error) { return set, nil }, negated: typed.negated, values: set}), nil
	}
	// a list with columns in it is a chain of comparisons
	comparisons := make([]expr, len(values))
	for index, value := range values {
		if comparisons[index], err = binder.compare(opEq, operand, value); err != nil {
			return nil, err
		}
	}
	var any expr = comparisons[0]
	if len(comparisons) > 1 {
		any = newBoolExpr(false, comparisons)
	}
	if typed.negated {
		any = &notExpr{arg: any}
	}
	return fold(any), nil
}

func (binder *binder) subquery(typed subqueryNode, bc *bindContext) (expr, error) {
	query, err := binder.subplan(typed.query, bc.scope)
	if err != nil {
		return nil, err
	}
	rc := binder.rc
	if typed.exists {
		return newLazyExpr(Bool, func() (Value, error) {
			found := false
			err := (&limitPlan{child: query, limit: 1}).run(rc, func(batch *Batch) error {
				found = found || batch.N > 0
				return nil
			})
			return NewBool(found), err
		}), nil
	}
	if len(query.schema()) != 1 {
		return nil, fmt.Errorf("a subquery used as a value must return one column")
	}
	return newLazyExpr(query.schema()[0].typ, func() (Value, error) {
		var values []Value
		err := (&limitPlan{child: query, limit: 2}).run(rc, func(batch *Batch) error {
			for row := 0; row < batch.N; row++ {
				values = append(values, detached(batch.Cols[0].Value(row)))
			}
			return nil
		})
		switch {
		case err != nil:
			return Value{}, err
		case len(values) > 1:
			return Value{}, fmt.Errorf("a subquery used as a value returned more than one row")
		case len(values) == 0:
			return Value{}, nil
		}
		return values[0], nil
	}), nil
}

var letterNames = map[byte]string{'t': "text", 'i': "a whole number", 'f': "a number", 'n': "a number", 'd': "a date or timestamp", 'j': "JSON", 'b': "true or false"}
var letterCasts = map[byte]string{'i': "bigint", 'f': "float8", 'n': "numeric", 'd': "timestamp"}

func coerceArg(expression expr, letter byte, name string, position int) (expr, error) {
	typ := expression.typ()
	_, isUntyped := untypedText(expression)
	loose := isUntyped || isNullConst(expression)
	switch letter {
	case 't':
		if !isUntyped && (typ == Text || typ == Bytes) {
			return expression, nil
		}
		return castTo(expression, Text)
	case 'i':
		if loose || typ.numeric() {
			return castTo(expression, Int)
		}
	case 'f':
		if loose || typ.numeric() {
			return castTo(expression, Float)
		}
	case 'n':
		if typ.numeric() && !isUntyped {
			return expression, nil
		}
		if loose {
			if whole, err := castTo(expression, Int); err == nil {
				return whole, nil
			}
			return castTo(expression, Decimal)
		}
	case 'd':
		if typ.temporal() && !isUntyped {
			return expression, nil
		}
		if loose {
			return castTo(expression, Timestamp)
		}
	case 'j':
		return castTo(expression, JSON)
	case 'b':
		return coerceBool(expression, name)
	default:
		return settle(expression), nil
	}
	return nil, fmt.Errorf("%s: argument %d must be %s, not %s: cast it, for example with ::%s", name, position, letterNames[letter], typ, letterCasts[letter])
}

// function calls a built-in function with already bound arguments.
func (binder *binder) function(name string, args []expr) (expr, error) {
	function, known := scalarFuncs[name]
	if !known {
		return nil, fmt.Errorf("function %s() does not exist", name)
	}
	if len(args) < function.min || len(args) > len(function.params) && !function.variadic {
		return nil, fmt.Errorf("%s() takes %s, not %d", name, argumentCount(function), len(args))
	}
	var shared []int
	for index, arg := range args {
		letter := function.params[min(index, len(function.params)-1)]
		if letter == 'u' {
			shared = append(shared, index)
			continue
		}
		coerced, err := coerceArg(arg, letter, name, index+1)
		if err != nil {
			return nil, err
		}
		args[index] = coerced
	}
	unified := Null
	if len(shared) > 0 {
		same, common, err := unify(args, name)
		if err != nil {
			return nil, err
		}
		args, unified = same, common
	}
	result := Null
	switch function.result {
	case 't':
		result = Text
	case 'i':
		result = Int
	case 'f':
		result = Float
	case 'b':
		result = Bool
	case 'j':
		result = JSON
	case 'D':
		result = Date
	case 'Z':
		result = TimestampTZ
	case '0':
		result = args[0].typ()
	case '1':
		result = args[1].typ()
	case 'u':
		result = unified
	}
	return fold(&callExpr{name: name, function: function, args: args, t: result}), nil
}

func argumentCount(function *scalarFunc) string {
	switch {
	case function.variadic:
		return fmt.Sprintf("%d or more arguments", function.min)
	case function.min == len(function.params):
		return fmt.Sprintf("%d argument(s)", function.min)
	}
	return fmt.Sprintf("%d to %d arguments", function.min, len(function.params))
}

func (binder *binder) call(typed callNode, bc *bindContext) (expr, error) {
	name := typed.name
	if typed.window != nil {
		return binder.windowCall(typed, bc)
	}
	if aggregateNames[name] {
		return binder.aggregateCall(typed, bc)
	}
	if typed.distinct || typed.star || typed.filter != nil || len(typed.orderBy) > 0 {
		return nil, syntaxErrorAt(binder.rc.source, typed.at, "%s() is not an aggregate function", name)
	}
	switch name {
	case "nullif":
		if len(typed.arguments) != 2 {
			return nil, fmt.Errorf("nullif() takes 2 arguments")
		}
		return binder.bind(caseNode{
			whens:     []whenClause{{binaryNode{"=", typed.arguments[0], typed.arguments[1]}, literalNode{}}},
			otherwise: typed.arguments[0],
		}, bc)
	case "mod":
		if len(typed.arguments) != 2 {
			return nil, fmt.Errorf("mod() takes 2 arguments")
		}
		return binder.bind(binaryNode{"%", typed.arguments[0], typed.arguments[1]}, bc)
	case "now", "current_timestamp", "transaction_timestamp":
		return &constExpr{value: Value{K: TimestampTZ, N: binder.now}, t: TimestampTZ}, nil
	}
	args, err := binder.bindAll(typed.arguments, bc)
	if err != nil {
		return nil, err
	}
	switch name {
	case "coalesce", "ifnull":
		if len(args) == 0 {
			return nil, fmt.Errorf("coalesce() needs at least one argument")
		}
		args, common, err := unify(args, "COALESCE")
		if err != nil {
			return nil, err
		}
		return fold(newBranchExpr(nil, args, common)), nil
	case "typeof", "pg_typeof":
		if len(args) != 1 {
			return nil, fmt.Errorf("typeof() takes 1 argument")
		}
		return &constExpr{value: NewText(args[0].typ().String()), t: Text}, nil
	}
	bound, err := binder.function(name, args)
	if err != nil {
		return nil, syntaxErrorAt(binder.rc.source, typed.at, "%s", err.Error())
	}
	return bound, nil
}

var aggregateNames = map[string]bool{}
var aggregateAliases = map[string]string{
	"every": "bool_and", "first": "any_value", "stddev": "stddev_samp", "variance": "var_samp", "quantile_cont": "quantile", "approx_count_distinct": "count",
}

func init() {
	for _, name := range strings.Fields("count sum avg min max bool_and bool_or any_value string_agg array_agg median quantile stddev_samp stddev_pop var_samp var_pop") {
		aggregateNames[name] = true
	}
	for alias := range aggregateAliases {
		aggregateNames[alias] = true
	}
}

func (binder *binder) aggregateCall(typed callNode, bc *bindContext) (expr, error) {
	fail := func(format string, arguments ...any) (expr, error) {
		return nil, syntaxErrorAt(binder.rc.source, typed.at, format, arguments...)
	}
	agg := bc.agg
	if agg == nil {
		if bc.inAggregate {
			return fail("an aggregate cannot be inside another aggregate")
		}
		return fail("%s() is an aggregate and cannot be used in %s", typed.name, bc.clause)
	}
	key := binder.format(typed, agg.input)
	if index, found := agg.index[key]; found {
		return &columnExpr{index: len(agg.types) + index, t: agg.calls[index].t}, nil
	}
	inner := &bindContext{scope: agg.input, clause: typed.name + "()", inAggregate: true}
	kind := typed.name
	if typed.name == "approx_count_distinct" {
		typed.distinct = true
	}
	if alias, isAlias := aggregateAliases[kind]; isAlias {
		kind = alias
	}
	if kind == "avg" {
		// avg is sum / count, so workers can each do part of it
		if len(typed.arguments) != 1 {
			return fail("avg() takes 1 argument")
		}
		argument, err := binder.bind(typed.arguments[0], inner)
		if err != nil {
			return nil, err
		}
		target := Float
		if argument.typ() == Decimal {
			target = Decimal
		}
		sum, count := typed, typed
		sum.name, count.name = "sum", "count"
		sum.arguments = []node{castNode{operand: typed.arguments[0], to: target, scale: -1}}
		return binder.bind(binaryNode{"/", sum, castNode{operand: count, to: target, scale: -1}}, bc)
	}
	call := aggCall{kind: kind, star: typed.star, distinct: typed.distinct, t: Int, fraction: 0.5}
	args, err := binder.bindAll(typed.arguments, inner)
	if err != nil {
		return nil, err
	}
	want := 1
	switch kind {
	case "count":
		if typed.star {
			want = 0
		}
	case "string_agg", "quantile":
		want = 2
	}
	if len(args) != want {
		return fail("%s() takes %d argument(s), not %d", typed.name, want, len(args))
	}
	for index := range args {
		args[index] = settle(args[index])
	}
	switch kind {
	case "count":
	case "sum", "stddev_samp", "stddev_pop", "var_samp", "var_pop", "median", "quantile":
		if args[0], err = coerceArg(args[0], 'n', typed.name, 1); err != nil {
			return fail("%s", err.Error())
		}
		if call.t = args[0].typ(); kind != "sum" {
			call.t = Float
		}
		if kind == "median" {
			call.kind = "quantile"
		}
		if kind == "quantile" {
			fraction, err := castTo(args[1], Float)
			constant, isConst := fraction.(*constExpr)
			if err != nil || !isConst || constant.value.IsNull() || constant.value.Float() < 0 || constant.value.Float() > 1 {
				return fail("quantile() needs a fraction between 0 and 1 as its second argument")
			}
			call.fraction, args = constant.value.Float(), args[:1]
		}
	case "bool_and", "bool_or":
		if args[0], err = coerceBool(args[0], typed.name); err != nil {
			return fail("%s", err.Error())
		}
		call.t = Bool
	case "string_agg":
		for index := range args {
			if args[index], err = coerceArg(args[index], 't', typed.name, index+1); err != nil {
				return nil, err
			}
		}
		call.t = Text
	case "array_agg":
		call.t = JSON
	default:
		call.t = args[0].typ()
	}
	call.args = args
	if typed.filter != nil {
		filter, err := binder.bind(typed.filter, inner)
		if err != nil {
			return nil, err
		}
		if call.filter, err = coerceBool(filter, "FILTER"); err != nil {
			return nil, err
		}
	}
	if call.orderBy, err = binder.orderExprs(typed.orderBy, inner); err != nil {
		return nil, err
	}
	agg.calls = append(agg.calls, call)
	agg.index[key] = len(agg.calls) - 1
	return &columnExpr{index: len(agg.types) + len(agg.calls) - 1, t: call.t}, nil
}

func (binder *binder) orderExprs(items []orderItem, bc *bindContext) ([]orderExpr, error) {
	var keys []orderExpr
	for _, item := range items {
		expression, err := binder.bind(item.expression, bc)
		if err != nil {
			return nil, err
		}
		keys = append(keys, orderExpr{settle(expression), item.descending, item.nullsFirst})
	}
	return keys, nil
}

var windowKinds = map[string]int{ // the most arguments each takes
	"row_number": 0, "rank": 0, "dense_rank": 0, "percent_rank": 0, "cume_dist": 0, "ntile": 1, "lag": 3, "lead": 3,
	"first_value": 1, "last_value": 1, "count": 1, "sum": 1, "avg": 1, "min": 1, "max": 1,
}

func (binder *binder) windowCall(typed callNode, bc *bindContext) (expr, error) {
	fail := func(format string, arguments ...any) (expr, error) {
		return nil, syntaxErrorAt(binder.rc.source, typed.at, format, arguments...)
	}
	most, known := windowKinds[typed.name]
	switch {
	case bc.windows == nil:
		return fail("window functions cannot be used in %s", bc.clause)
	case !known:
		return fail("%s() cannot be used with OVER", typed.name)
	case typed.distinct || typed.filter != nil || len(typed.orderBy) > 0:
		return fail("DISTINCT, FILTER and ORDER BY inside a window function are not supported")
	case len(typed.arguments) > most:
		return fail("%s() takes at most %d argument(s) here", typed.name, most)
	}
	inner := *bc
	inner.windows, inner.clause = nil, typed.name+"() OVER"
	args, err := binder.bindAll(typed.arguments, &inner)
	if err != nil {
		return nil, err
	}
	for index := range args {
		args[index] = settle(args[index])
	}
	call := windowCall{kind: typed.name, star: typed.star, t: Int}
	needsArgument := most > 0 && typed.name != "count" || typed.name == "count" && !typed.star
	if needsArgument && len(args) == 0 {
		return fail("%s() needs an argument", typed.name)
	}
	switch typed.name {
	case "percent_rank", "cume_dist":
		call.t = Float
	case "ntile":
		if args[0], err = castTo(args[0], Int); err != nil {
			return nil, err
		}
	case "lag", "lead":
		call.t = args[0].typ()
		if len(args) > 1 {
			if args[1], err = castTo(args[1], Int); err != nil {
				return nil, err
			}
		}
		if len(args) > 2 {
			if args[2], err = castTo(args[2], call.t); err != nil {
				return nil, err
			}
		}
	case "sum", "avg":
		if args[0], err = coerceArg(args[0], 'n', typed.name, 1); err != nil {
			return nil, err
		}
		if call.t = args[0].typ(); typed.name == "avg" && call.t != Decimal {
			call.t = Float
		}
	case "first_value", "last_value", "min", "max":
		call.t = args[0].typ()
	}
	call.args = args
	if call.partition, err = binder.bindAll(typed.window.partitionBy, &inner); err != nil {
		return nil, err
	}
	for index := range call.partition {
		call.partition[index] = settle(call.partition[index])
	}
	if call.order, err = binder.orderExprs(typed.window.orderBy, &inner); err != nil {
		return nil, err
	}
	bc.windows.calls = append(bc.windows.calls, call)
	return &columnExpr{index: windowBase + len(bc.windows.calls) - 1, t: call.t}, nil
}

// format writes syntax in a canonical way, so equal expressions (GROUP BY and SELECT) are found equal.
func (binder *binder) format(syntax node, scope *scope) string {
	var out strings.Builder
	var write func(node)
	list := func(nodes []node) {
		for index, child := range nodes {
			if index > 0 {
				out.WriteByte(',')
			}
			write(child)
		}
	}
	order := func(items []orderItem) {
		for _, item := range items {
			write(item.expression)
			fmt.Fprintf(&out, " %v %v,", item.descending, item.nullsFirst)
		}
	}
	write = func(current node) {
		switch typed := current.(type) {
		case nil:
		case literalNode:
			fmt.Fprintf(&out, "%d:%s", typed.value.K, typed.value.String())
		case untypedNode:
			out.WriteString(strconv.Quote(typed.text))
		case boundNode:
			if column, isColumn := typed.expression.(*columnExpr); isColumn {
				fmt.Fprintf(&out, "#%d", column.index)
			} else {
				fmt.Fprintf(&out, "%p", typed.expression)
			}
		case columnNode:
			if index, err := scope.find(typed.table, typed.name); err == nil {
				fmt.Fprintf(&out, "#%d", index)
			} else {
				fmt.Fprintf(&out, "%s.%s", typed.table, typed.name)
			}
		case starNode:
			out.WriteString(typed.table + ".*")
		case unaryNode:
			out.WriteString(typed.operator + "(")
			write(typed.operand)
			out.WriteByte(')')
		case binaryNode:
			out.WriteByte('(')
			write(typed.left)
			out.WriteString(" " + typed.operator + " ")
			write(typed.right)
			out.WriteByte(')')
		case callNode:
			fmt.Fprintf(&out, "%s(%v %v ", typed.name, typed.star, typed.distinct)
			list(typed.arguments)
			out.WriteString(" order ")
			order(typed.orderBy)
			out.WriteString(" filter ")
			write(typed.filter)
			if typed.window != nil {
				out.WriteString(" over ")
				list(typed.window.partitionBy)
				out.WriteString(" order ")
				order(typed.window.orderBy)
			}
			out.WriteByte(')')
		case caseNode:
			out.WriteString("case ")
			write(typed.operand)
			for _, when := range typed.whens {
				out.WriteString(" when ")
				write(when.condition)
				out.WriteString(" then ")
				write(when.result)
			}
			out.WriteString(" else ")
			write(typed.otherwise)
		case castNode:
			fmt.Fprintf(&out, "cast(%d %d %v ", typed.to, typed.scale, typed.try)
			write(typed.operand)
			out.WriteByte(')')
		case inNode:
			write(typed.operand)
			fmt.Fprintf(&out, " in %v %p (", typed.negated, typed.query)
			list(typed.values)
			out.WriteByte(')')
		case isNode:
			write(typed.operand)
			fmt.Fprintf(&out, " is %v %s ", typed.negated, typed.what)
			write(typed.other)
		case indexNode:
			write(typed.operand)
			out.WriteByte('[')
			write(typed.index)
			out.WriteByte(']')
		case subqueryNode:
			fmt.Fprintf(&out, "subquery %p %v", typed.query, typed.exists)
		}
	}
	write(syntax)
	return out.String()
}

// containsAggregate reports an aggregate call outside any subquery and outside OVER.
func containsAggregate(syntax node) bool {
	found := false
	var visit func(node)
	visitAll := func(nodes []node) {
		for _, child := range nodes {
			visit(child)
		}
	}
	visit = func(current node) {
		switch typed := current.(type) {
		case unaryNode:
			visit(typed.operand)
		case binaryNode:
			visit(typed.left)
			visit(typed.right)
		case callNode:
			if aggregateNames[typed.name] && typed.window == nil {
				found = true
			}
			visitAll(typed.arguments)
			if typed.window != nil {
				visitAll(typed.window.partitionBy)
				for _, item := range typed.window.orderBy {
					visit(item.expression)
				}
			}
		case caseNode:
			visit(typed.operand)
			for _, when := range typed.whens {
				visit(when.condition)
				visit(when.result)
			}
			visit(typed.otherwise)
		case castNode:
			visit(typed.operand)
		case inNode:
			visit(typed.operand)
			visitAll(typed.values)
		case isNode:
			visit(typed.operand)
			visit(typed.other)
		case indexNode:
			visit(typed.operand)
			visit(typed.index)
		}
	}
	visit(syntax)
	return found
}
