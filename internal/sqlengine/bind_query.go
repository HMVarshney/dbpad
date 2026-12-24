package sqlengine

import (
	"fmt"
	"slices"
	"strings"
)

func splitAnd(condition expr) []expr {
	if both, isBool := condition.(*boolExpr); isBool && both.and {
		var parts []expr
		for _, arg := range both.args {
			parts = append(parts, splitAnd(arg)...)
		}
		return parts
	}
	if constant, isConst := condition.(*constExpr); isConst && constant.value.isTrue() {
		return nil
	}
	return []expr{condition}
}

func shift(expression expr, by int) expr {
	return rewrite(expression, func(current expr) expr {
		if column, isColumn := current.(*columnExpr); isColumn {
			return &columnExpr{index: column.index + by, t: column.t}
		}
		return current
	})
}

// repeatable: evaluating the expression again, or on fewer rows, gives the same values.
func repeatable(expression expr) bool {
	if call, isCall := expression.(*callExpr); isCall && call.function.volatile {
		return false
	}
	for _, child := range expression.children() {
		if !repeatable(child) {
			return false
		}
	}
	return true
}

// addCondition takes an ON (on) or WHERE condition into the join; false = it has to stay above the join.
func (join *joinPlan) addCondition(condition expr, on bool) bool {
	width := len(join.left.schema())
	const none, leftSide, rightSide, mixed = 0, 1, 2, 3
	side := func(expression expr) int {
		result := none
		for _, column := range columnsOf(expression) {
			if column < width {
				result |= leftSide
			} else {
				result |= rightSide
			}
		}
		return result
	}
	inner := join.kind == "inner"
	if comparison, isComparison := condition.(*cmpExpr); isComparison && comparison.op == opEq && (on || inner) {
		switch left, right := side(comparison.left), side(comparison.right); {
		case left == leftSide && right == rightSide:
			join.leftKeys, join.rightKeys = append(join.leftKeys, comparison.left), append(join.rightKeys, shift(comparison.right, -width))
			return true
		case left == rightSide && right == leftSide:
			join.leftKeys, join.rightKeys = append(join.leftKeys, comparison.right), append(join.rightKeys, shift(comparison.left, -width))
			return true
		}
	}
	switch which := side(condition); {
	case which == leftSide && (inner || join.kind == "right" && on || join.kind == "left" && !on):
		join.left = pushFilter(join.left, []expr{condition})
	case which == rightSide && (inner || join.kind == "left" && on || join.kind == "right" && !on):
		join.right = pushFilter(join.right, []expr{shift(condition, -width)})
	case on || inner:
		join.residual = append(join.residual, condition)
	default:
		return false
	}
	return true
}

// pushFilter puts conditions as close to the table as they can go, so files can be skipped.
func pushFilter(source plan, conditions []expr) plan {
	if len(conditions) == 0 {
		return source
	}
	switch typed := source.(type) {
	case *scanPlan:
		typed.conditions = append(typed.conditions, conditions...)
		return typed
	case *filterPlan:
		return pushFilter(typed.child, append(typed.conditions, conditions...))
	case *projectPlan:
		var above, below []expr
		for _, condition := range conditions {
			movable := true
			moved := rewrite(condition, func(current expr) expr {
				column, isColumn := current.(*columnExpr)
				if !isColumn {
					return current
				}
				movable = movable && repeatable(typed.expressions[column.index])
				return typed.expressions[column.index]
			})
			if movable {
				below = append(below, fold(moved))
			} else {
				above = append(above, condition)
			}
		}
		typed.child = pushFilter(typed.child, below)
		if len(above) > 0 {
			return &filterPlan{child: typed, conditions: above}
		}
		return typed
	case *joinPlan:
		var above []expr
		for _, condition := range conditions {
			if !typed.addCondition(condition, false) {
				above = append(above, condition)
			}
		}
		if len(above) > 0 {
			return &filterPlan{child: typed, conditions: above}
		}
		return typed
	}
	return &filterPlan{child: source, conditions: conditions}
}

func (binder *binder) subplan(query *selectNode, outer *scope) (plan, error) {
	planned, err := binder.planQuery(query, outer)
	if err != nil {
		return nil, err
	}
	return finish(planned), nil
}

func (binder *binder) planQuery(query *selectNode, outer *scope) (plan, error) {
	if binder.depth++; binder.depth > maxDepth {
		return nil, fmt.Errorf("the statement is nested too deeply")
	}
	saved := binder.ctes
	defer func() { binder.ctes, binder.depth = saved, binder.depth-1 }()
	for index := range query.with {
		binder.ctes = &cteScope{query: &query.with[index], parent: binder.ctes}
	}
	if query.operator == "" && query.values == nil {
		return binder.planSelect(query, outer)
	}
	var result plan
	var err error
	if query.values != nil {
		result, err = binder.planValues(query.values)
	} else {
		result, err = binder.planSet(query, outer)
	}
	if err != nil {
		return nil, err
	}
	// a UNION or VALUES can only be ordered by its output columns
	var sort *sortPlan
	if len(query.orderBy) > 0 {
		sort = &sortPlan{child: result, limit: -1}
		for _, item := range query.orderBy {
			column := -1
			switch typed := item.expression.(type) {
			case literalNode:
				if typed.value.K == Int && typed.value.N >= 1 && typed.value.N <= int64(len(result.schema())) {
					column = int(typed.value.N) - 1
				}
			case columnNode:
				if index, err := (&scope{columns: result.schema()}).find(typed.table, typed.name); err == nil {
					column = index
				}
			}
			if column < 0 {
				return nil, fmt.Errorf("ORDER BY after UNION or VALUES must name an output column or its position")
			}
			sort.keys = append(sort.keys, sortKey{column, item.descending, item.nullsFirst})
		}
		result = sort
	}
	return binder.bounded(result, sort, query)
}

// bounded applies LIMIT and OFFSET; a sort below only keeps that many rows.
func (binder *binder) bounded(source plan, sort *sortPlan, query *selectNode) (plan, error) {
	constant := func(syntax node, clause string) (int64, error) {
		if syntax == nil {
			return -1, nil
		}
		bound, err := binder.bind(syntax, &bindContext{scope: &scope{}, clause: clause})
		if err == nil {
			bound, err = castTo(bound, Int)
		}
		value, isConst := bound.(*constExpr)
		if err != nil || !isConst || value.value.N < 0 {
			return 0, fmt.Errorf("%s needs a number that is not negative", clause)
		}
		if value.value.IsNull() {
			return -1, nil
		}
		return value.value.N, nil
	}
	limit, err := constant(query.limit, "LIMIT")
	if err != nil {
		return nil, err
	}
	offset, err := constant(query.offset, "OFFSET")
	if err != nil {
		return nil, err
	}
	offset = max(offset, 0)
	if limit < 0 && offset == 0 {
		return source, nil
	}
	if sort != nil && limit >= 0 {
		sort.limit = limit + offset
	}
	return &limitPlan{child: source, limit: limit, offset: offset}, nil
}

func (binder *binder) planValues(rows [][]node) (plan, error) {
	width := len(rows[0])
	cells := make([][]expr, width)
	bc := &bindContext{scope: &scope{}, clause: "VALUES"}
	for _, row := range rows {
		if len(row) != width {
			return nil, fmt.Errorf("every VALUES row needs the same number of values")
		}
		bound, err := binder.bindAll(row, bc)
		if err != nil {
			return nil, err
		}
		for column, cell := range bound {
			cells[column] = append(cells[column], cell)
		}
	}
	values := &valuesPlan{batch: &Batch{N: len(rows)}}
	for column := range cells {
		unified, common, err := unify(cells[column], "VALUES")
		if err != nil {
			return nil, err
		}
		vector := &Vector{T: common}
		for _, cell := range unified {
			result, err := cell.eval(&Batch{N: 1})
			if err != nil {
				return nil, err
			}
			vector.appendValue(result.Value(0))
		}
		values.batch.Cols = append(values.batch.Cols, vector)
		values.columns = append(values.columns, planColumn{name: fmt.Sprintf("column%d", column+1), typ: common})
	}
	return values, nil
}

// castColumns converts a plan's columns to the given types.
func castColumns(source plan, types []Type) (plan, error) {
	schema := source.schema()
	project := &projectPlan{child: source, columns: slices.Clone(schema)}
	changed := false
	for index, column := range schema {
		converted, err := castTo(&columnExpr{index: index, t: column.typ}, types[index])
		if err != nil {
			return nil, err
		}
		changed = changed || column.typ != types[index]
		project.expressions = append(project.expressions, converted)
		project.columns[index].typ = types[index]
	}
	if !changed {
		return source, nil
	}
	return project, nil
}

func (binder *binder) planSet(query *selectNode, outer *scope) (plan, error) {
	left, err := binder.planQuery(query.left, outer)
	if err != nil {
		return nil, err
	}
	right, err := binder.planQuery(query.right, outer)
	if err != nil {
		return nil, err
	}
	name := strings.ToUpper(query.operator)
	if len(left.schema()) != len(right.schema()) {
		return nil, fmt.Errorf("both sides of %s need the same number of columns (%d and %d)", name, len(left.schema()), len(right.schema()))
	}
	types := make([]Type, len(left.schema()))
	for index, column := range left.schema() {
		common, ok := commonType(column.typ, right.schema()[index].typ)
		if !ok {
			return nil, fmt.Errorf("%s: column %d is %s on one side and %s on the other", name, index+1, column.typ, right.schema()[index].typ)
		}
		types[index] = common
	}
	if left, err = castColumns(left, types); err != nil {
		return nil, err
	}
	if right, err = castColumns(right, types); err != nil {
		return nil, err
	}
	var result plan = &setPlan{operator: query.operator, all: query.all, left: left, right: right}
	if query.operator == "union" && !query.all {
		result = &distinctPlan{child: result}
	}
	return result, nil
}

func renamed(source plan, alias string, names []string) (plan, error) {
	schema := source.schema()
	if len(names) > len(schema) {
		return nil, fmt.Errorf("%q has %d columns, but %d names were given", alias, len(schema), len(names))
	}
	project := &projectPlan{child: source}
	for index, column := range schema {
		renamedColumn := planColumn{table: alias, name: column.name, typ: column.typ}
		if alias == "" {
			renamedColumn.table = column.table
		}
		if index < len(names) {
			renamedColumn.name = names[index]
		}
		project.columns = append(project.columns, renamedColumn)
		project.expressions = append(project.expressions, &columnExpr{index: index, t: column.typ})
	}
	return project, nil
}

func (binder *binder) planFrom(from *fromNode, outer *scope) (plan, error) {
	switch {
	case from.join != nil:
		return binder.planJoin(from.join, outer)
	case from.query != nil:
		inner, err := binder.planQuery(from.query, outer)
		if err != nil {
			return nil, err
		}
		return renamed(inner, from.alias, from.columns)
	}
	if len(from.path) == 1 {
		for cte := binder.ctes; cte != nil; cte = cte.parent {
			if !strings.EqualFold(cte.query.name, from.path[0]) {
				continue
			}
			// the body sees only what was defined before it
			saved := binder.ctes
			binder.ctes = cte.parent
			inner, err := binder.planQuery(cte.query.query, nil)
			binder.ctes = saved
			if err != nil {
				return nil, err
			}
			if inner, err = renamed(inner, cte.query.name, cte.query.columns); err != nil || from.alias == "" && from.columns == nil {
				return inner, err
			}
			return renamed(inner, cmpOr(from.alias, cte.query.name), from.columns)
		}
	}
	table, err := binder.catalog.Table(binder.ctx, from.path)
	if err != nil {
		return nil, syntaxErrorAt(binder.rc.source, from.at, "%s", err.Error())
	}
	alias := cmpOr(from.alias, from.path[len(from.path)-1])
	scan := &scanPlan{table: table, limit: -1}
	for index, column := range table.Columns() {
		name := column.Name
		if index < len(from.columns) {
			name = from.columns[index]
		}
		scan.columns = append(scan.columns, planColumn{table: alias, name: name, typ: column.Type})
	}
	return scan, nil
}

func cmpOr(first, second string) string {
	if first != "" {
		return first
	}
	return second
}

func (binder *binder) planJoin(syntax *joinNode, outer *scope) (plan, error) {
	left, err := binder.planFrom(syntax.left, outer)
	if err != nil {
		return nil, err
	}
	right, err := binder.planFrom(syntax.right, outer)
	if err != nil {
		return nil, err
	}
	join := &joinPlan{kind: syntax.kind, left: left, right: right}
	if join.kind == "cross" {
		join.kind = "inner"
	}
	join.columns = append(slices.Clone(left.schema()), right.schema()...)
	width := len(left.schema())
	for _, name := range syntax.using {
		if join.kind == "full" {
			return nil, fmt.Errorf("FULL JOIN … USING is not supported: use ON")
		}
		leftIndex, err := (&scope{columns: left.schema()}).find("", name)
		if err != nil {
			return nil, err
		}
		rightIndex, err := (&scope{columns: right.schema()}).find("", name)
		if err != nil {
			return nil, err
		}
		condition, err := binder.compare(opEq, &columnExpr{index: leftIndex, t: left.schema()[leftIndex].typ},
			&columnExpr{index: width + rightIndex, t: right.schema()[rightIndex].typ})
		if err != nil {
			return nil, err
		}
		join.addCondition(condition, true)
		// the column shows once: the side that always has a value
		if join.kind == "right" {
			join.columns[leftIndex].hidden = true
		} else {
			join.columns[width+rightIndex].hidden = true
		}
	}
	if syntax.on != nil {
		condition, err := binder.bind(syntax.on, &bindContext{scope: &scope{columns: join.columns, outer: outer}, clause: "JOIN … ON"})
		if err != nil {
			return nil, err
		}
		if condition, err = coerceBool(condition, "JOIN … ON"); err != nil {
			return nil, err
		}
		for _, part := range splitAnd(condition) {
			join.addCondition(part, true)
		}
	}
	return join, nil
}

func outputName(syntax node) string {
	switch typed := syntax.(type) {
	case columnNode:
		return typed.name
	case callNode:
		return typed.name
	case castNode:
		if name := outputName(typed.operand); name != "?column?" {
			return name
		}
		return castName(typed.to)
	case caseNode:
		return "case"
	}
	return "?column?"
}

// outputRef resolves GROUP BY 2 and GROUP BY alias to the select item they mean.
func outputRef(syntax node, items []selectItem, input *scope) node {
	switch typed := syntax.(type) {
	case literalNode:
		if typed.value.K == Int && typed.value.N >= 1 && typed.value.N <= int64(len(items)) {
			return items[typed.value.N-1].expression
		}
	case columnNode:
		if _, err := input.find(typed.table, typed.name); err != nil && typed.table == "" {
			for _, item := range items {
				if item.alias == typed.name {
					return item.expression
				}
			}
		}
	}
	return syntax
}

func (binder *binder) planSelect(query *selectNode, outer *scope) (plan, error) {
	var source plan = &valuesPlan{batch: &Batch{N: 1}}
	var err error
	if query.from != nil {
		if source, err = binder.planFrom(query.from, outer); err != nil {
			return nil, err
		}
	}
	input := &scope{columns: source.schema(), outer: outer}
	if query.where != nil {
		condition, err := binder.bind(query.where, &bindContext{scope: input, clause: "WHERE"})
		if err != nil {
			return nil, err
		}
		if condition, err = coerceBool(condition, "WHERE"); err != nil {
			return nil, err
		}
		source = pushFilter(source, splitAnd(condition))
	}

	var items []selectItem
	for _, item := range query.items {
		star, isStar := item.expression.(starNode)
		if !isStar {
			items = append(items, item)
			continue
		}
		matched := false
		for index, column := range input.columns {
			if star.table == "" && column.hidden || star.table != "" && !strings.EqualFold(column.table, star.table) {
				continue
			}
			matched = true
			items = append(items, selectItem{expression: boundNode{&columnExpr{index: index, t: column.typ}}, alias: column.name})
		}
		switch {
		case !matched && star.table != "":
			return nil, fmt.Errorf("table %q is not in the FROM clause", star.table)
		case !matched:
			return nil, fmt.Errorf("SELECT * needs a FROM clause")
		}
	}

	grouped := len(query.groupBy) > 0 || query.having != nil
	for _, item := range items {
		grouped = grouped || containsAggregate(item.expression)
	}
	for _, item := range query.orderBy {
		grouped = grouped || containsAggregate(item.expression)
	}
	bc := &bindContext{scope: input, clause: "SELECT", windows: &windowContext{}}
	var groups []expr
	if grouped {
		agg := &aggContext{input: input, groups: map[string]int{}, index: map[string]int{}}
		for _, group := range query.groupBy {
			group = outputRef(group, items, input)
			expression, err := binder.bind(group, &bindContext{scope: input, clause: "GROUP BY"})
			if err != nil {
				return nil, err
			}
			key := binder.format(group, input)
			if _, repeated := agg.groups[key]; repeated {
				continue
			}
			agg.groups[key] = len(groups)
			groups = append(groups, settle(expression))
			agg.types = append(agg.types, expression.typ())
		}
		bc.agg = agg
	}

	var expressions []expr
	var outputs []planColumn
	for _, item := range items {
		expression, err := binder.bind(item.expression, bc)
		if err != nil {
			return nil, err
		}
		expression = settle(expression)
		expressions = append(expressions, expression)
		outputs = append(outputs, planColumn{name: cmpOr(item.alias, outputName(item.expression)), typ: expression.typ()})
	}
	visible := len(expressions)

	var having []expr
	if query.having != nil {
		condition, err := binder.bind(query.having, &bindContext{scope: input, agg: bc.agg, clause: "HAVING"})
		if err != nil {
			return nil, err
		}
		if condition, err = coerceBool(condition, "HAVING"); err != nil {
			return nil, err
		}
		having = splitAnd(condition)
	}

	var keys []sortKey
	for _, item := range query.orderBy {
		column := -1
		switch typed := item.expression.(type) {
		case literalNode:
			if typed.value.K == Int {
				if typed.value.N < 1 || typed.value.N > int64(visible) {
					return nil, fmt.Errorf("ORDER BY position %d is not in the select list", typed.value.N)
				}
				column = int(typed.value.N) - 1
			}
		case columnNode:
			// an output name wins over an input column of the same name
			for index := 0; index < visible && typed.table == "" && column < 0; index++ {
				if outputs[index].name == typed.name {
					column = index
				}
			}
		}
		if column < 0 {
			key := binder.format(item.expression, input)
			for index, selected := range items {
				if binder.format(selected.expression, input) == key {
					column = index
					break
				}
			}
		}
		if column < 0 {
			if query.distinct {
				return nil, fmt.Errorf("with SELECT DISTINCT, ORDER BY can only use columns of the select list")
			}
			expression, err := binder.bind(item.expression, bc)
			if err != nil {
				return nil, err
			}
			expressions = append(expressions, settle(expression))
			outputs = append(outputs, planColumn{typ: expression.typ()})
			column = len(expressions) - 1
		}
		keys = append(keys, sortKey{column, item.descending, item.nullsFirst})
	}

	if grouped {
		aggregate := &aggregatePlan{child: source, groups: groups, calls: bc.agg.calls}
		for _, typ := range bc.agg.types {
			aggregate.columns = append(aggregate.columns, planColumn{typ: typ})
		}
		for _, call := range bc.agg.calls {
			aggregate.columns = append(aggregate.columns, planColumn{typ: call.t})
		}
		source = pushFilter(aggregate, having)
	}
	if calls := bc.windows.calls; len(calls) > 0 {
		base := len(source.schema())
		window := &windowPlan{child: source, calls: calls, columns: slices.Clone(source.schema())}
		for _, call := range calls {
			window.columns = append(window.columns, planColumn{typ: call.t})
		}
		source = window
		for index := range expressions {
			expressions[index] = rewrite(expressions[index], func(current expr) expr {
				if column, isColumn := current.(*columnExpr); isColumn && column.index >= windowBase {
					return &columnExpr{index: base + column.index - windowBase, t: column.t}
				}
				return current
			})
		}
	}
	var result plan = &projectPlan{child: source, expressions: expressions, columns: outputs}
	if query.distinct {
		result = &distinctPlan{child: result}
	}
	var sort *sortPlan
	if len(keys) > 0 {
		sort = &sortPlan{child: result, keys: keys, limit: -1}
		result = sort
	}
	if result, err = binder.bounded(result, sort, query); err != nil {
		return nil, err
	}
	if visible < len(expressions) {
		trimmed := &projectPlan{child: result, columns: outputs[:visible]}
		for index := 0; index < visible; index++ {
			trimmed.expressions = append(trimmed.expressions, &columnExpr{index: index, t: outputs[index].typ})
		}
		result = trimmed
	}
	return result, nil
}

// finish prepares a plan to run: drops unread columns, frees row order where nothing needs it, moves work into the readers.
func finish(root plan) plan {
	root.require(allNeeded(len(root.schema())))
	relax(root)
	return fuse(root)
}

func relax(current plan) {
	switch typed := current.(type) {
	case *filterPlan:
		relax(typed.child)
	case *projectPlan:
		relax(typed.child)
	case *limitPlan:
		relax(typed.child)
	case *distinctPlan:
		relax(typed.child)
	case *windowPlan:
		relax(typed.child)
	case *sortPlan:
		typed.child.unordered()
		relax(typed.child)
	case *aggregatePlan:
		if !typed.orderMatters() {
			typed.child.unordered()
		}
		relax(typed.child)
	case *joinPlan:
		typed.right.unordered()
		relax(typed.left)
		relax(typed.right)
	case *setPlan:
		if typed.operator != "union" {
			typed.right.unordered()
		}
		relax(typed.left)
		relax(typed.right)
	}
}

// pushLimit tells the plan below a LIMIT how many rows are wanted.
func pushLimit(current plan, rows int64) {
	switch typed := current.(type) {
	case *scanPlan:
		typed.limit = rows
	case *projectPlan:
		pushLimit(typed.child, rows)
	case *sortPlan:
		if typed.limit < 0 || rows < typed.limit {
			typed.limit = rows
		}
	case *limitPlan:
		if typed.limit >= 0 {
			rows = min(rows, typed.limit)
		}
		pushLimit(typed.child, rows+typed.offset)
	}
}

func fuse(current plan) plan {
	switch typed := current.(type) {
	case *filterPlan:
		typed.child = fuse(typed.child)
		if scan, isScan := typed.child.(*scanPlan); isScan {
			apply := typed.stage()
			scan.stages = append(scan.stages, func(*runContext) stage { return apply })
			return scan
		}
	case *projectPlan:
		typed.child = fuse(typed.child)
		if scan, isScan := typed.child.(*scanPlan); isScan {
			apply := typed.stage()
			scan.stages = append(scan.stages, func(*runContext) stage { return apply })
			scan.staged = typed.columns
			return scan
		}
	case *limitPlan:
		if typed.limit >= 0 {
			pushLimit(typed.child, typed.limit+typed.offset)
		}
		typed.child = fuse(typed.child)
	case *distinctPlan:
		typed.child = fuse(typed.child)
	case *windowPlan:
		typed.child = fuse(typed.child)
	case *sortPlan:
		typed.child = fuse(typed.child)
		if scan, isScan := typed.child.(*scanPlan); isScan && typed.limit >= 0 && scan.anyOrder {
			keys, limit, width := typed.keys, typed.limit, len(typed.schema())
			scan.stages = append(scan.stages, func(rc *runContext) stage {
				return &topStage{&sorter{keys: keys, limit: limit, width: width, memory: rc.memory}}
			})
		}
	case *aggregatePlan:
		typed.child = fuse(typed.child)
		if scan, isScan := typed.child.(*scanPlan); isScan && scan.anyOrder {
			if partial, ok := typed.split(); ok {
				scan.stages = append(scan.stages, partial)
				scan.staged = typed.columns
			}
		}
	case *joinPlan:
		typed.left, typed.right = fuse(typed.left), fuse(typed.right)
	case *setPlan:
		typed.left, typed.right = fuse(typed.left), fuse(typed.right)
	}
	return current
}
