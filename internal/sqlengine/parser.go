package sqlengine

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// node is one expression of the syntax tree.
type node interface{}

type (
	literalNode struct{ value Value } // K == Null with S set: quoted text whose type the context decides
	untypedNode struct{ text string }
	columnNode  struct {
		table, name string
		at          int
	}
	starNode  struct{ table string }
	unaryNode struct {
		operator string
		operand  node
	}
	binaryNode struct {
		operator    string
		left, right node
	}
	callNode struct {
		name      string
		arguments []node
		star      bool
		distinct  bool
		orderBy   []orderItem
		filter    node
		window    *windowSpec
		at        int
	}
	caseNode struct {
		operand   node
		whens     []whenClause
		otherwise node
	}
	castNode struct {
		operand node
		to      Type
		scale   int // numeric(p,s); -1 = none
		try     bool
	}
	inNode struct {
		operand node
		values  []node
		query   *selectNode
		negated bool
	}
	isNode struct {
		operand node
		what    string // null, true, false, distinct
		other   node
		negated bool
	}
	subqueryNode struct {
		query  *selectNode
		exists bool
	}
	indexNode struct{ operand, index node }
)

type whenClause struct{ condition, result node }

type windowSpec struct {
	partitionBy []node
	orderBy     []orderItem
}

type orderItem struct {
	expression node
	descending bool
	nullsFirst bool
}

type selectItem struct {
	expression node
	alias      string
}

type fromNode struct {
	// one of: table, query, join
	path    []string
	query   *selectNode
	join    *joinNode
	alias   string
	inner   string // the name a merged subquery used for the same table
	columns []string
	at      int
}

type joinNode struct {
	kind        string // inner, left, right, full, cross
	left, right *fromNode
	on          node
	using       []string
}

type namedQuery struct {
	name    string
	columns []string
	query   *selectNode
}

type selectNode struct {
	with     []namedQuery
	distinct bool
	items    []selectItem
	from     *fromNode
	where    node
	groupBy  []node
	having   node
	values   [][]node

	// set operation: left and right are set instead of the fields above
	operator    string
	all         bool
	left, right *selectNode

	orderBy       []orderItem
	limit, offset node
}

type parser struct {
	source string
	tokens []token
	next   int
	depth  int
}

// maxDepth keeps a hostile statement from overflowing the stack.
const maxDepth = 200

func parse(source string) (query *selectNode, err error) {
	tokens, err := tokenize(source)
	if err != nil {
		return nil, err
	}
	statement := &parser{source: source, tokens: tokens}
	defer func() {
		if panicValue := recover(); panicValue != nil {
			failure, isFailure := panicValue.(parseFailure)
			if !isFailure {
				panic(panicValue)
			}
			query, err = nil, failure.err
		}
	}()
	first := statement.peek()
	if !statement.isWord("select", "with", "values", "table") && !statement.isSymbol("(") {
		if first.kind == endToken {
			return nil, syntaxErrorAt(source, 0, "the statement is empty")
		}
		return nil, syntaxErrorAt(source, first.at, "files are read-only here: a statement must start with SELECT or WITH, not %q", first.text)
	}
	query = statement.query()
	statement.takeSymbol(";")
	if rest := statement.peek(); rest.kind != endToken {
		statement.fail(rest, "unexpected %q", rest.text)
	}
	return query, nil
}

type parseFailure struct{ err error }

func (parser *parser) fail(at token, format string, arguments ...any) {
	if at.kind == endToken {
		format, arguments = "the statement ends too early", nil
	}
	panic(parseFailure{syntaxErrorAt(parser.source, at.at, format, arguments...)})
}

func (parser *parser) enter() {
	parser.depth++
	if parser.depth > maxDepth {
		parser.fail(parser.peek(), "the statement is nested too deeply")
	}
}

func (parser *parser) peek() token { return parser.tokens[parser.next] }

func (parser *parser) peekAt(offset int) token {
	return parser.tokens[min(parser.next+offset, len(parser.tokens)-1)]
}

func (parser *parser) take() token {
	taken := parser.tokens[parser.next]
	if taken.kind != endToken {
		parser.next++
	}
	return taken
}

func (parser *parser) isWord(words ...string) bool {
	current := parser.peek()
	return current.kind == wordToken && slices.Contains(words, current.text)
}

func (parser *parser) isSymbol(symbol string) bool {
	current := parser.peek()
	return current.kind == symbolToken && current.text == symbol
}

func (parser *parser) takeWord(word string) bool {
	if parser.isWord(word) {
		parser.next++
		return true
	}
	return false
}

func (parser *parser) takeSymbol(symbol string) bool {
	if parser.isSymbol(symbol) {
		parser.next++
		return true
	}
	return false
}

func (parser *parser) needWord(word string) {
	if !parser.takeWord(word) {
		parser.fail(parser.peek(), "expected %s, found %q", strings.ToUpper(word), parser.peek().text)
	}
}

func (parser *parser) needSymbol(symbol string) {
	if !parser.takeSymbol(symbol) {
		parser.fail(parser.peek(), "expected %q, found %q", symbol, parser.peek().text)
	}
}

// reserved words cannot be an alias without AS, or a column name without quotes.
var reserved = map[string]bool{}

func init() {
	for _, word := range strings.Fields(`select from where group by having order limit offset union intersect except on using join inner left right full
		outer cross natural as and or not in is null like ilike between case when then else end distinct all with values asc desc fetch window table cast exists true false`) {
		reserved[word] = true
	}
}

func (parser *parser) name() string {
	current := parser.take()
	if current.kind == quotedToken || current.kind == wordToken && !reserved[current.text] {
		return current.text
	}
	parser.fail(current, "expected a name, found %q", current.text)
	return ""
}

func (parser *parser) optionalAlias() string {
	if parser.takeWord("as") {
		current := parser.take()
		if current.kind != quotedToken && current.kind != wordToken {
			parser.fail(current, "expected a name after AS, found %q", current.text)
		}
		return current.text
	}
	current := parser.peek()
	if current.kind == quotedToken || current.kind == wordToken && !reserved[current.text] {
		parser.next++
		return current.text
	}
	return ""
}

func (parser *parser) nameList() []string {
	var names []string
	parser.needSymbol("(")
	for {
		names = append(names, parser.name())
		if !parser.takeSymbol(",") {
			break
		}
	}
	parser.needSymbol(")")
	return names
}

func (parser *parser) query() *selectNode {
	parser.enter()
	defer func() { parser.depth-- }()
	var with []namedQuery
	if parser.takeWord("with") {
		if parser.isWord("recursive") {
			parser.fail(parser.peek(), "WITH RECURSIVE is not supported")
		}
		for {
			named := namedQuery{name: parser.name()}
			if parser.isSymbol("(") {
				named.columns = parser.nameList()
			}
			parser.needWord("as")
			if parser.takeWord("not") {
				parser.needWord("materialized")
			} else {
				parser.takeWord("materialized")
			}
			parser.needSymbol("(")
			named.query = parser.query()
			parser.needSymbol(")")
			with = append(with, named)
			if !parser.takeSymbol(",") {
				break
			}
		}
	}
	result := parser.setOperation(0)
	if with != nil {
		if result.with != nil {
			result = wrapQuery(result)
		}
		result.with = with
	}
	if parser.takeWord("order") {
		if result.orderBy != nil || result.limit != nil || result.offset != nil {
			result = wrapQuery(result)
		}
		parser.needWord("by")
		result.orderBy = parser.orderItems()
	}
	for {
		switch {
		case parser.takeWord("limit"):
			if !parser.takeWord("all") {
				result.limit = parser.expression(0)
			}
		case parser.takeWord("offset"):
			result.offset = parser.expression(0)
			if !parser.takeWord("rows") {
				parser.takeWord("row")
			}
		case parser.takeWord("fetch"):
			if !parser.takeWord("first") {
				parser.needWord("next")
			}
			result.limit = literalNode{NewInt(1)}
			if !parser.isWord("row", "rows") {
				result.limit = parser.expression(0)
			}
			if !parser.takeWord("rows") {
				parser.needWord("row")
			}
			parser.needWord("only")
		default:
			return result
		}
	}
}

func wrapQuery(inner *selectNode) *selectNode {
	return &selectNode{items: []selectItem{{expression: starNode{}}}, from: &fromNode{query: inner}}
}

func (parser *parser) setOperation(minimum int) *selectNode {
	left := parser.simpleSelect()
	for parser.isWord("union", "intersect", "except") {
		operator := parser.peek().text
		precedence := 1
		if operator == "intersect" {
			precedence = 2
		}
		if precedence <= minimum {
			break
		}
		parser.next++
		all := parser.takeWord("all")
		if !all {
			parser.takeWord("distinct")
		}
		right := parser.setOperation(precedence)
		left = &selectNode{operator: operator, all: all, left: left, right: right}
	}
	return left
}

func (parser *parser) simpleSelect() *selectNode {
	if parser.takeSymbol("(") {
		inner := parser.query()
		parser.needSymbol(")")
		return inner
	}
	if parser.takeWord("values") {
		result := &selectNode{}
		for {
			parser.needSymbol("(")
			result.values = append(result.values, parser.expressionList())
			parser.needSymbol(")")
			if !parser.takeSymbol(",") {
				return result
			}
		}
	}
	if parser.takeWord("table") {
		return &selectNode{items: []selectItem{{expression: starNode{}}}, from: parser.tableName()}
	}
	parser.needWord("select")
	result := &selectNode{}
	if parser.takeWord("distinct") {
		result.distinct = true
		if parser.isWord("on") {
			parser.fail(parser.peek(), "DISTINCT ON is not supported: use row_number() OVER (PARTITION BY …) = 1")
		}
	} else {
		parser.takeWord("all")
	}
	for !parser.isWord("from") {
		if parser.takeSymbol("*") {
			result.items = append(result.items, selectItem{expression: starNode{}})
		} else if first := parser.peek(); (first.kind == wordToken || first.kind == quotedToken) && parser.peekAt(1).text == "." && parser.peekAt(2).text == "*" && parser.peekAt(2).kind == symbolToken {
			parser.next += 3
			result.items = append(result.items, selectItem{expression: starNode{table: first.text}})
		} else {
			item := selectItem{expression: parser.expression(0)}
			item.alias = parser.optionalAlias()
			result.items = append(result.items, item)
		}
		if !parser.takeSymbol(",") {
			break
		}
	}
	if parser.takeWord("from") {
		result.from = parser.fromList()
	}
	if parser.isWord("into") {
		parser.fail(parser.peek(), "SELECT INTO is not supported: files are read-only here")
	}
	if parser.takeWord("where") {
		result.where = parser.expression(0)
	}
	if parser.takeWord("group") {
		parser.needWord("by")
		if parser.isWord("rollup", "cube", "grouping") {
			parser.fail(parser.peek(), "GROUP BY %s is not supported", strings.ToUpper(parser.peek().text))
		}
		result.groupBy = parser.expressionList()
	}
	if parser.takeWord("having") {
		result.having = parser.expression(0)
	}
	if len(result.items) == 0 {
		parser.fail(parser.peek(), "SELECT needs at least one column")
	}
	return result
}

func (parser *parser) fromList() *fromNode {
	left := parser.fromItem()
	for parser.takeSymbol(",") {
		left = &fromNode{join: &joinNode{kind: "cross", left: left, right: parser.fromItem()}}
	}
	return left
}

func (parser *parser) fromItem() *fromNode {
	left := parser.tableOrQuery()
	for {
		kind := ""
		switch {
		case parser.takeWord("join"):
			kind = "inner"
		case parser.isWord("inner", "cross"):
			kind = parser.take().text
			parser.needWord("join")
		case parser.isWord("left", "right", "full"):
			kind = parser.take().text
			parser.takeWord("outer")
			parser.needWord("join")
		case parser.isWord("natural"):
			parser.fail(parser.peek(), "NATURAL JOIN is not supported: use JOIN … USING (…)")
		default:
			return left
		}
		join := &joinNode{kind: kind, left: left, right: parser.tableOrQuery()}
		if kind != "cross" {
			if parser.takeWord("using") {
				join.using = parser.nameList()
			} else {
				parser.needWord("on")
				join.on = parser.expression(0)
			}
		}
		left = &fromNode{join: join}
	}
}

func (parser *parser) tableOrQuery() *fromNode {
	parser.enter()
	defer func() { parser.depth-- }()
	if parser.isWord("lateral") {
		parser.fail(parser.peek(), "LATERAL is not supported")
	}
	if parser.isSymbol("(") {
		inner := parser.peekAt(1)
		if inner.kind == wordToken && (inner.text == "select" || inner.text == "with" || inner.text == "values" || inner.text == "table") || inner.text == "(" && inner.kind == symbolToken {
			opening := parser.take()
			item := &fromNode{query: parser.query(), at: opening.at}
			parser.needSymbol(")")
			parser.tableAlias(item)
			return item
		}
		parser.next++
		item := parser.fromItem()
		parser.needSymbol(")")
		return item
	}
	item := parser.tableName()
	parser.tableAlias(item)
	return item
}

func (parser *parser) tableAlias(item *fromNode) {
	item.alias = parser.optionalAlias()
	if item.alias != "" && parser.isSymbol("(") {
		item.columns = parser.nameList()
	}
}

func (parser *parser) tableName() *fromNode {
	first := parser.peek()
	if first.kind == stringToken {
		parser.next++
		return &fromNode{path: []string{first.text}, at: first.at}
	}
	path := []string{parser.name()}
	for parser.takeSymbol(".") {
		path = append(path, parser.name())
	}
	if parser.isSymbol("(") {
		parser.fail(first, "%s(…) in FROM is not supported", path[0])
	}
	return &fromNode{path: path, at: first.at}
}

func (parser *parser) orderItems() []orderItem {
	var items []orderItem
	for {
		item := orderItem{expression: parser.expression(0)}
		if parser.takeWord("desc") {
			item.descending, item.nullsFirst = true, true
		} else {
			parser.takeWord("asc")
		}
		if parser.takeWord("nulls") {
			item.nullsFirst = parser.takeWord("first")
			if !item.nullsFirst {
				parser.needWord("last")
			}
		}
		items = append(items, item)
		if !parser.takeSymbol(",") {
			return items
		}
	}
}

func (parser *parser) expressionList() []node {
	items := []node{parser.expression(0)}
	for parser.takeSymbol(",") {
		items = append(items, parser.expression(0))
	}
	return items
}

const (
	orPrecedence = iota + 1
	andPrecedence
	notPrecedence
	isPrecedence
	comparisonPrecedence
	likePrecedence
	otherPrecedence
	addPrecedence
	multiplyPrecedence
	unaryPrecedence
)

func binaryPrecedence(current token) int {
	if current.kind == symbolToken {
		switch current.text {
		case "=", "<", ">", "<=", ">=", "<>", "!=":
			return comparisonPrecedence
		case "||", "->", "->>", "~", "~*", "!~", "!~*":
			return otherPrecedence
		case "+", "-":
			return addPrecedence
		case "*", "/", "%":
			return multiplyPrecedence
		}
	}
	if current.kind == wordToken {
		switch current.text {
		case "or":
			return orPrecedence
		case "and":
			return andPrecedence
		case "is":
			return isPrecedence
		case "in", "between", "like", "ilike", "not":
			return likePrecedence
		}
	}
	return 0
}

func (parser *parser) expression(minimum int) node {
	parser.enter()
	defer func() { parser.depth-- }()
	left := parser.prefix()
	for {
		operator := parser.peek()
		precedence := binaryPrecedence(operator)
		if precedence == 0 || precedence <= minimum {
			return left
		}
		if operator.kind == wordToken && operator.text != "and" && operator.text != "or" {
			if operator.text == "not" {
				if following := parser.peekAt(1); following.kind != wordToken || !slices.Contains([]string{"in", "between", "like", "ilike"}, following.text) {
					return left
				}
			}
			left = parser.wordOperator(left)
			continue
		}
		parser.next++
		if operator.text == "!=" {
			operator.text = "<>"
		}
		left = binaryNode{operator.text, left, parser.expression(precedence)}
	}
}

func (parser *parser) wordOperator(left node) node {
	if parser.takeWord("is") {
		negated := parser.takeWord("not")
		switch {
		case parser.takeWord("distinct"):
			parser.needWord("from")
			return isNode{operand: left, what: "distinct", other: parser.expression(isPrecedence), negated: negated}
		case parser.isWord("null", "true", "false"):
			return isNode{operand: left, what: parser.take().text, negated: negated}
		}
		parser.fail(parser.peek(), "expected NULL, TRUE, FALSE or DISTINCT FROM after IS")
	}
	negated := parser.takeWord("not")
	switch operator := parser.take().text; operator {
	case "in":
		parser.needSymbol("(")
		result := inNode{operand: left, negated: negated}
		if parser.isWord("select", "with", "values") {
			result.query = parser.query()
		} else {
			result.values = parser.expressionList()
		}
		parser.needSymbol(")")
		return result
	case "between":
		low := parser.expression(likePrecedence)
		parser.needWord("and")
		high := parser.expression(likePrecedence)
		var result node = binaryNode{"and", binaryNode{">=", left, low}, binaryNode{"<=", left, high}}
		if negated {
			result = unaryNode{"not", result}
		}
		return result
	default:
		pattern := parser.expression(likePrecedence)
		if parser.isWord("escape") {
			parser.fail(parser.peek(), "LIKE … ESCAPE is not supported: a backslash escapes % and _")
		}
		var result node = binaryNode{operator, left, pattern}
		if negated {
			result = unaryNode{"not", result}
		}
		return result
	}
}

func (parser *parser) prefix() node {
	switch {
	case parser.takeWord("not"):
		return unaryNode{"not", parser.expression(notPrecedence)}
	case parser.isSymbol("-") && parser.peekAt(1).kind == numberToken:
		parser.next++
		return parser.postfix(numberLiteral("-" + parser.take().text))
	case parser.takeSymbol("-"):
		return unaryNode{"-", parser.expression(unaryPrecedence)}
	case parser.takeSymbol("+"):
		return parser.expression(unaryPrecedence)
	}
	return parser.postfix(parser.primary())
}

func (parser *parser) postfix(operand node) node {
	for {
		switch {
		case parser.takeSymbol("::"):
			to, scale := parser.typeName()
			operand = castNode{operand: operand, to: to, scale: scale}
		case parser.takeSymbol("["):
			index := parser.expression(0)
			parser.needSymbol("]")
			operand = indexNode{operand, index}
		default:
			return operand
		}
	}
}

func numberLiteral(text string) node {
	if whole, err := strconv.ParseInt(text, 10, 64); err == nil {
		return literalNode{NewInt(whole)}
	}
	if number, err := decimal.NewFromString(text); err == nil && number.Exponent() > -1000 && number.Exponent() < 400 {
		return literalNode{NewDecimal(number)}
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		number = math.Inf(1)
	}
	return literalNode{NewFloat(number)}
}

var typesByName = map[string]Type{
	"text": Text, "varchar": Text, "char": Text, "string": Text, "bpchar": Text, "uuid": Text,
	"int": Int, "integer": Int, "bigint": Int, "smallint": Int, "int2": Int, "int4": Int, "int8": Int,
	"float": Float, "real": Float, "double": Float, "float4": Float, "float8": Float, "numeric": Decimal, "decimal": Decimal,
	"bool": Bool, "boolean": Bool, "date": Date, "timestamp": Timestamp, "timestamptz": TimestampTZ, "datetime": Timestamp,
	"time": Time, "interval": Interval, "json": JSON, "jsonb": JSON, "bytea": Bytes,
}

func (parser *parser) typeName() (to Type, scale int) {
	current := parser.take()
	to, known := typesByName[current.text]
	if !known {
		parser.fail(current, "unknown type %q", current.text)
	}
	if current.text == "double" {
		parser.takeWord("precision")
	}
	scale = -1
	if parser.takeSymbol("(") {
		var sizes []int
		for {
			size := parser.take()
			number, err := strconv.Atoi(size.text)
			if err != nil || number > 1000 {
				parser.fail(size, "expected a size, found %q", size.text)
			}
			sizes = append(sizes, number)
			if !parser.takeSymbol(",") {
				break
			}
		}
		parser.needSymbol(")")
		if to == Decimal {
			scale = 0
			if len(sizes) > 1 {
				scale = sizes[1]
			}
		}
	}
	if to == Timestamp && (parser.isWord("with") || parser.isWord("without")) && parser.peekAt(1).text == "time" {
		if parser.take().text == "with" {
			to = TimestampTZ
		}
		parser.next++
		parser.needWord("zone")
	}
	return to, scale
}

func (parser *parser) primary() node {
	current := parser.take()
	switch current.kind {
	case numberToken:
		return numberLiteral(current.text)
	case stringToken:
		return untypedNode{current.text}
	case symbolToken:
		if current.text == "(" {
			if parser.isWord("select", "with", "values") {
				query := parser.query()
				parser.needSymbol(")")
				return subqueryNode{query: query}
			}
			inner := parser.expression(0)
			if parser.isSymbol(",") {
				parser.fail(parser.peek(), "row values like (a, b) are not supported")
			}
			parser.needSymbol(")")
			return inner
		}
		parser.fail(current, "unexpected %q", current.text)
	case endToken:
		parser.fail(current, "")
	}
	if current.kind == wordToken {
		switch current.text {
		case "null":
			return literalNode{}
		case "true", "false":
			return literalNode{NewBool(current.text == "true")}
		case "case":
			return parser.caseExpression()
		case "cast", "try_cast":
			parser.needSymbol("(")
			operand := parser.expression(0)
			parser.needWord("as")
			to, scale := parser.typeName()
			parser.needSymbol(")")
			return castNode{operand: operand, to: to, scale: scale, try: current.text == "try_cast"}
		case "exists":
			parser.needSymbol("(")
			query := parser.query()
			parser.needSymbol(")")
			return subqueryNode{query: query, exists: true}
		case "current_date":
			return castNode{operand: callNode{name: "now"}, to: Date, scale: -1}
		case "current_timestamp":
			return callNode{name: "now", at: current.at}
		case "date", "timestamp", "timestamptz", "time", "interval":
			if literal := parser.peek(); literal.kind == stringToken {
				parser.next++
				return castNode{operand: untypedNode{literal.text}, to: typesByName[current.text], scale: -1}
			}
		case "extract":
			if parser.takeSymbol("(") {
				field := parser.take()
				parser.needWord("from")
				from := parser.expression(0)
				parser.needSymbol(")")
				return callNode{name: "date_part", arguments: []node{untypedNode{field.text}, from}, at: current.at}
			}
		case "position":
			if parser.takeSymbol("(") {
				needle := parser.expression(likePrecedence)
				parser.needWord("in")
				haystack := parser.expression(0)
				parser.needSymbol(")")
				return callNode{name: "strpos", arguments: []node{haystack, needle}, at: current.at}
			}
		}
		if parser.isSymbol("(") && (!reserved[current.text] || current.text == "left" || current.text == "right") {
			return parser.call(current)
		}
		if reserved[current.text] {
			parser.fail(current, "unexpected %q", current.text)
		}
	}
	if parser.isSymbol(".") {
		parser.next++
		following := parser.take()
		if following.kind != wordToken && following.kind != quotedToken {
			parser.fail(following, "expected a column name, found %q", following.text)
		}
		return columnNode{table: current.text, name: following.text, at: current.at}
	}
	return columnNode{name: current.text, at: current.at}
}

func (parser *parser) caseExpression() node {
	result := caseNode{}
	if !parser.isWord("when") {
		result.operand = parser.expression(0)
	}
	for parser.takeWord("when") {
		condition := parser.expression(0)
		parser.needWord("then")
		result.whens = append(result.whens, whenClause{condition, parser.expression(0)})
	}
	if len(result.whens) == 0 {
		parser.fail(parser.peek(), "CASE needs at least one WHEN")
	}
	if parser.takeWord("else") {
		result.otherwise = parser.expression(0)
	}
	parser.needWord("end")
	return result
}

func (parser *parser) call(name token) node {
	call := callNode{name: name.text, at: name.at}
	parser.needSymbol("(")
	switch {
	case parser.takeSymbol("*"):
		call.star = true
	case parser.isSymbol(")"):
	default:
		if parser.takeWord("distinct") {
			call.distinct = true
		} else {
			parser.takeWord("all")
		}
		call.arguments = append(call.arguments, parser.expression(0))
		// substring(text FROM 2 FOR 3), trim(BOTH FROM text) stay out: the comma forms do the same
		for parser.takeSymbol(",") {
			call.arguments = append(call.arguments, parser.expression(0))
		}
		if parser.takeWord("order") {
			parser.needWord("by")
			call.orderBy = parser.orderItems()
		}
	}
	parser.needSymbol(")")
	if parser.isWord("filter") && parser.peekAt(1).text == "(" {
		parser.next += 2
		parser.needWord("where")
		call.filter = parser.expression(0)
		parser.needSymbol(")")
	}
	if parser.isWord("over") {
		parser.next++
		if !parser.isSymbol("(") {
			parser.fail(parser.peek(), "named windows are not supported: write OVER (…)")
		}
		parser.next++
		call.window = &windowSpec{}
		if parser.takeWord("partition") {
			parser.needWord("by")
			call.window.partitionBy = parser.expressionList()
		}
		if parser.takeWord("order") {
			parser.needWord("by")
			call.window.orderBy = parser.orderItems()
		}
		if parser.isWord("rows", "range", "groups") {
			parser.fail(parser.peek(), "window frames (ROWS, RANGE) are not supported")
		}
		parser.needSymbol(")")
	}
	return call
}
