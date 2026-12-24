package parquetscan

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/deprecated"
	"github.com/parquet-go/parquet-go/format"

	"dbpad/internal/sqlengine"
)

// loadedPage is a decoded page, copied out of the library's reused buffers.
type loadedPage struct {
	rows  int
	index []int32           // where each row's value is; -1 = NULL; nil = every row has one, in order
	codes []int32           // a dictionary page: one dictionary position per value
	vals  *sqlengine.Vector // any other page: the values, without NULLs
}

// sources gives, for rows from..to (or the listed rows, shifted), the position of each value in vals or in the dictionary.
func (page *loadedPage) sources(listed []int32, shift, from, to int) []int32 {
	out := make([]int32, 0, max(to-from, len(listed)))
	position := func(row int) int32 {
		at := int32(row)
		if page.index != nil {
			at = page.index[row]
		}
		if at >= 0 && page.codes != nil {
			at = page.codes[at]
		}
		return at
	}
	if listed != nil {
		for _, row := range listed {
			out = append(out, position(int(row)+shift))
		}
		return out
	}
	for row := from; row < to; row++ {
		out = append(out, position(row))
	}
	return out
}

func place(out *sqlengine.Vector, at int, source *sqlengine.Vector, positions []int32) {
	switch {
	case out.I != nil:
		for index, position := range positions {
			if position >= 0 {
				out.I[at+index] = source.I[position]
			}
		}
	case out.F != nil:
		for index, position := range positions {
			if position >= 0 {
				out.F[at+index] = source.F[position]
			}
		}
	case out.S != nil:
		for index, position := range positions {
			if position >= 0 {
				out.S[at+index] = source.S[position]
			}
		}
	case out.X != nil:
		for index, position := range positions {
			if position >= 0 {
				out.X[at+index] = source.X[position]
			}
		}
	}
	for index, position := range positions {
		if position < 0 {
			out.SetNull(at + index)
		}
	}
}

// columnData is one batch of one column: values, or dictionary positions when every page had a dictionary.
type columnData struct {
	vector *sqlengine.Vector
	dict   *sqlengine.Vector
	codes  []int32
}

func (data *columnData) materialize() *sqlengine.Vector {
	if data.vector == nil {
		data.vector = data.dict.Gather(data.codes)
	}
	return data.vector
}

// columnReader reads one flat column of one row group, front to back.
type columnReader struct {
	spec    *columnSpec
	target  sqlengine.Type
	pages   *parquet.FilePages
	indexed bool // the page offsets are known, so skipped pages are not even fetched
	maxDef  byte
	current *loadedPage
	offset  int
	row     int64
	pending int64 // rows to pass over before the next page is used
	dict    *sqlengine.Vector
	dictOf  parquet.Dictionary
}

func (reader *columnReader) skip(rows int64) {
	reader.row += rows
	if reader.current != nil {
		left := int64(reader.current.rows - reader.offset)
		if rows <= left {
			reader.offset += int(rows)
			return
		}
		rows -= left
		reader.current = nil
	}
	reader.pending += rows
}

func (reader *columnReader) advance() error {
	if reader.pending > 0 && reader.indexed {
		if err := reader.pages.SeekToRow(reader.row); err != nil {
			return err
		}
		reader.pending = 0
	}
	for {
		page, err := reader.pages.ReadPage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("column %q ends before its row group does", reader.spec.name)
			}
			return err
		}
		rows := page.NumRows()
		if rows <= reader.pending {
			reader.pending -= rows
			parquet.Release(page)
			continue
		}
		loaded, err := reader.load(page)
		parquet.Release(page)
		if err != nil {
			return err
		}
		reader.current, reader.offset, reader.pending = loaded, int(reader.pending), 0
		return nil
	}
}

func (reader *columnReader) load(page parquet.Page) (*loadedPage, error) {
	loaded := &loadedPage{rows: int(page.NumRows())}
	values := loaded.rows
	if levels := page.DefinitionLevels(); len(levels) > 0 {
		index := make([]int32, len(levels))
		position := int32(0)
		for row, level := range levels {
			if level == reader.maxDef {
				index[row] = position
				position++
			} else {
				index[row] = -1
			}
		}
		if int(position) < len(levels) {
			loaded.index = index
		}
		loaded.rows, values = len(levels), int(position)
	}
	if dictionary := page.Dictionary(); dictionary != nil {
		if dictionary != reader.dictOf {
			converted := &sqlengine.Vector{T: reader.spec.typ, F32: reader.spec.kind == kindFloat}
			for position := 0; position < dictionary.Len(); position++ {
				converted.Append(reader.spec.value(dictionary.Index(int32(position))))
			}
			reader.dict, reader.dictOf = converted, dictionary
		}
		data := page.Data()
		codes := data.Int32()
		if len(codes) < values {
			return nil, fmt.Errorf("column %q: a dictionary page holds %d values instead of %d", reader.spec.name, len(codes), values)
		}
		loaded.codes = slices.Clone(codes[:values])
		for _, code := range loaded.codes {
			if code < 0 || int(code) >= reader.dict.N {
				return nil, fmt.Errorf("column %q: a value points outside its dictionary", reader.spec.name)
			}
		}
		return loaded, nil
	}
	loaded.vals = reader.spec.convert(page, values)
	if loaded.vals.N != values {
		return nil, fmt.Errorf("column %q: a page holds %d values instead of %d", reader.spec.name, loaded.vals.N, values)
	}
	return loaded, nil
}

// convert copies a page's values (NULLs are not among them) into an engine column.
func (spec *columnSpec) convert(page parquet.Page, values int) *sqlengine.Vector {
	data := page.Data()
	out := &sqlengine.Vector{T: spec.typ, N: values}
	physical := spec.column.Type().Kind()
	switch {
	case (spec.kind == kindInt32 || spec.kind == kindDate || spec.kind == kindUint32) && physical == parquet.Int32:
		if stored := data.Int32(); len(stored) >= values {
			out.I = make([]int64, values)
			if spec.kind == kindUint32 {
				for index, number := range stored[:values] {
					out.I[index] = int64(uint32(number))
				}
			} else {
				for index, number := range stored[:values] {
					out.I[index] = int64(number)
				}
			}
			return out
		}
	case spec.kind == kindInt64 && physical == parquet.Int64:
		if stored := data.Int64(); len(stored) >= values {
			out.I = slices.Clone(stored[:values])
			return out
		}
	case (spec.kind == kindTimestamp || spec.kind == kindTime) && physical == parquet.Int64:
		if stored := data.Int64(); len(stored) >= values {
			out.I = make([]int64, values)
			for index, number := range stored[:values] {
				out.I[index] = spec.micros(number)
			}
			return out
		}
	case spec.kind == kindFloat:
		if stored := data.Float(); len(stored) >= values {
			out.F, out.F32 = make([]float64, values), true
			for index, number := range stored[:values] {
				out.F[index] = float64(number)
			}
			return out
		}
	case spec.kind == kindDouble:
		if stored := data.Double(); len(stored) >= values {
			out.F = slices.Clone(stored[:values])
			return out
		}
	case spec.kind == kindText:
		// one copy of the page's text, shared by all its values
		if bytes, offsets := data.ByteArray(); len(offsets) == values+1 {
			base := offsets[0]
			whole := string(bytes[base:offsets[values]])
			out.S = make([]string, values)
			for index := range out.S {
				out.S[index] = whole[offsets[index]-base : offsets[index+1]-base]
			}
			return out
		}
	}
	// the slow way works for every type
	out = &sqlengine.Vector{T: spec.typ, F32: spec.kind == kindFloat}
	reader := page.Values()
	buffer := make([]parquet.Value, 1024)
	for {
		count, err := reader.ReadValues(buffer)
		for _, stored := range buffer[:count] {
			if !stored.IsNull() {
				out.Append(spec.value(stored))
			}
		}
		if err != nil || count == 0 {
			return out
		}
	}
}

type segment struct {
	page     *loadedPage
	from, to int
}

// read returns the next rows (only the selected ones, if given), as dictionary positions when asked and possible.
func (reader *columnReader) read(rows int, selection []int32, wantCodes bool) (columnData, error) {
	var segments []segment
	for remaining := rows; remaining > 0; {
		if reader.current == nil || reader.offset >= reader.current.rows {
			if err := reader.advance(); err != nil {
				return columnData{}, err
			}
		}
		take := min(remaining, reader.current.rows-reader.offset)
		segments = append(segments, segment{reader.current, reader.offset, reader.offset + take})
		reader.offset += take
		remaining -= take
	}
	reader.row += int64(rows)

	count := rows
	if selection != nil {
		count = len(selection)
	}
	wantCodes = wantCodes && reader.target == reader.spec.typ
	for _, part := range segments {
		wantCodes = wantCodes && part.page.codes != nil
	}
	if !wantCodes && selection == nil && len(segments) == 1 && segments[0].page.index == nil && segments[0].page.vals != nil {
		return reader.finish(segments[0].page.vals.Slice(segments[0].from, segments[0].to))
	}
	var codes []int32
	var out *sqlengine.Vector
	if wantCodes {
		codes = make([]int32, 0, count)
	} else {
		out = sqlengine.NewVector(reader.spec.typ, count)
		out.F32 = reader.spec.kind == kindFloat
	}
	base, selected, written := 0, 0, 0
	for _, part := range segments {
		length := part.to - part.from
		var positions []int32
		if selection == nil {
			positions = part.page.sources(nil, 0, part.from, part.to)
		} else {
			start := selected
			for selected < len(selection) && int(selection[selected]) < base+length {
				selected++
			}
			positions = part.page.sources(selection[start:selected], part.from-base, 0, 0)
		}
		if wantCodes {
			codes = append(codes, positions...)
		} else {
			source := part.page.vals
			if part.page.codes != nil {
				source = reader.dict
			}
			place(out, written, source, positions)
		}
		written += len(positions)
		base += length
	}
	if wantCodes {
		return columnData{dict: reader.dict, codes: codes}, nil
	}
	return reader.finish(out)
}

func (reader *columnReader) finish(vector *sqlengine.Vector) (columnData, error) {
	if reader.target != reader.spec.typ {
		converted, err := sqlengine.CastVector(vector, reader.target)
		if err != nil {
			return columnData{}, fmt.Errorf("column %q: %w", reader.spec.name, err)
		}
		vector = converted
	}
	return columnData{vector: vector}, nil
}

// nestedNode is a node of a nested column: a list, a map, a struct or a value.
type nestedNode struct {
	column         *parquet.Column
	spec           columnSpec
	children       []*nestedNode
	leafLo, leafHi int
	list, mapped   bool
}

func annotation(column *parquet.Column) (list, mapped bool) {
	defer func() { _ = recover() }() // group types of some files have no type information
	typ := column.Type()
	if logical := typ.LogicalType(); logical != nil {
		_, list = logical.Value.(*format.ListType)
		_, mapped = logical.Value.(*format.MapType)
	}
	if converted := typ.ConvertedType(); converted != nil {
		list = list || *converted == deprecated.List
		mapped = mapped || *converted == deprecated.Map || *converted == deprecated.MapKeyValue
	}
	return list, mapped
}

func nestedTree(column *parquet.Column, leaves *[]*parquet.Column) *nestedNode {
	node := &nestedNode{column: column, leafLo: len(*leaves)}
	if column.Leaf() {
		leaf := specOf(column)
		if leaf.kind == kindNested {
			// a repeated value: convert it as the plain value it holds
			leaf = specOfLeaf(column)
		}
		node.spec = leaf
		*leaves = append(*leaves, column)
	} else {
		node.list, node.mapped = annotation(column)
		for _, child := range column.Columns() {
			node.children = append(node.children, nestedTree(child, leaves))
		}
	}
	node.leafHi = len(*leaves)
	return node
}

// build assembles the node's value from each leaf's values for it (Dremel record assembly).
func (node *nestedNode) build(values [][]parquet.Value) any {
	first := values[node.leafLo]
	present := len(first) > 0 && first[0].DefinitionLevel() >= node.column.MaxDefinitionLevel()
	if node.column.Repeated() {
		elements := []any{}
		if !present {
			return elements
		}
		level := node.column.MaxRepetitionLevel()
		// starts[leaf] are the positions where a new element begins
		starts := make([][]int, node.leafHi-node.leafLo)
		for leaf := node.leafLo; leaf < node.leafHi; leaf++ {
			for position, value := range values[leaf] {
				if position == 0 || value.RepetitionLevel() <= level {
					starts[leaf-node.leafLo] = append(starts[leaf-node.leafLo], position)
				}
			}
		}
		element := make([][]parquet.Value, len(values))
		for index := range starts[0] {
			for leaf := node.leafLo; leaf < node.leafHi; leaf++ {
				from := starts[leaf-node.leafLo]
				if index >= len(from) {
					element[leaf] = nil
					continue
				}
				to := len(values[leaf])
				if index+1 < len(from) {
					to = from[index+1]
				}
				element[leaf] = values[leaf][from[index]:to]
			}
			elements = append(elements, node.content(element))
		}
		return elements
	}
	if !present && node.column.Optional() {
		return nil
	}
	return node.content(values)
}

func (node *nestedNode) content(values [][]parquet.Value) any {
	if len(node.children) == 0 {
		first := values[node.leafLo]
		if len(first) == 0 || first[0].IsNull() || first[0].DefinitionLevel() < node.column.MaxDefinitionLevel() {
			return nil
		}
		return node.spec.jsonValue(first[0])
	}
	if (node.list || node.mapped) && len(node.children) == 1 && node.children[0].column.Repeated() {
		items, _ := node.children[0].build(values).([]any)
		inner := node.children[0]
		if node.list {
			// the standard layout wraps each element in a one-field group
			if len(inner.children) == 1 {
				for index, item := range items {
					if wrapped, isObject := item.(map[string]any); isObject {
						items[index] = wrapped[inner.children[0].column.Name()]
					}
				}
			}
			return items
		}
		object := map[string]any{}
		for _, item := range items {
			pair, isObject := item.(map[string]any)
			if !isObject || len(inner.children) != 2 {
				return items
			}
			object[fmt.Sprint(pair[inner.children[0].column.Name()])] = pair[inner.children[1].column.Name()]
		}
		return object
	}
	object := make(map[string]any, len(node.children))
	for _, child := range node.children {
		object[child.column.Name()] = child.build(values)
	}
	return object
}

// leafStream hands out one leaf column's values row by row.
type leafStream struct {
	pages  *parquet.FilePages
	page   parquet.Page
	values parquet.ValueReader
	buffer []parquet.Value
	at     int
	filled int
	ended  bool
}

func (stream *leafStream) peek() (parquet.Value, bool, error) {
	for stream.at >= stream.filled && !stream.ended {
		if stream.values == nil {
			if stream.page != nil {
				parquet.Release(stream.page)
				stream.page = nil
			}
			page, err := stream.pages.ReadPage()
			if errors.Is(err, io.EOF) {
				stream.ended = true
				break
			}
			if err != nil {
				return parquet.Value{}, false, err
			}
			stream.page, stream.values = page, page.Values()
		}
		count, err := stream.values.ReadValues(stream.buffer)
		stream.at, stream.filled = 0, count
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return parquet.Value{}, false, err
			}
			stream.values = nil
		}
	}
	if stream.at >= stream.filled {
		return parquet.Value{}, false, nil
	}
	return stream.buffer[stream.at], true, nil
}

// row returns the values of the next row: the first has repetition level 0, the rest continue it.
func (stream *leafStream) row() ([]parquet.Value, error) {
	var values []parquet.Value
	for {
		value, found, err := stream.peek()
		if err != nil {
			return nil, err
		}
		if !found || len(values) > 0 && value.RepetitionLevel() == 0 {
			return values, nil
		}
		values = append(values, value.Clone())
		stream.at++
	}
}

// nestedReader reads a list, map or struct column as JSON values, one row at a time.
type nestedReader struct {
	name    string
	root    *nestedNode
	streams []*leafStream
}

func (reader *nestedReader) next() (any, error) {
	values := make([][]parquet.Value, len(reader.streams))
	for index, stream := range reader.streams {
		row, err := stream.row()
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", reader.name, err)
		}
		if len(row) == 0 {
			return nil, fmt.Errorf("column %q ends before its row group does", reader.name)
		}
		values[index] = row
	}
	return reader.root.build(values), nil
}

func (reader *nestedReader) skip(rows int64) error {
	for ; rows > 0; rows-- {
		for _, stream := range reader.streams {
			if _, err := stream.row(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (reader *nestedReader) read(rows int, selection []int32) (*sqlengine.Vector, error) {
	out := &sqlengine.Vector{T: sqlengine.JSON}
	selected := 0
	for row := 0; row < rows; row++ {
		wanted := selection == nil
		if !wanted && selected < len(selection) && int(selection[selected]) == row {
			wanted, selected = true, selected+1
		}
		if !wanted {
			if err := reader.skip(1); err != nil {
				return nil, err
			}
			continue
		}
		value, err := reader.next()
		if err != nil {
			return nil, err
		}
		if value == nil {
			out.Append(sqlengine.Value{})
		} else {
			out.Append(sqlengine.NewJSON(value))
		}
	}
	return out, nil
}
