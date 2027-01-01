package aitools

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"dbpad/internal/core"
)

// limitedSink keeps a result up to maxResultBytes, with long cells cut.
type limitedSink struct {
	maxResultBytes int
	// maxCellBytes is where a long cell is cut; 0 = the default.
	maxCellBytes int
	columns      []ResultColumn
	rows         [][]any
	resultBytes  int
	cutCells     int
	full         bool
}

func (sink *limitedSink) Columns(columns []core.Column) error {
	sink.columns = make([]ResultColumn, len(columns))
	for index, column := range columns {
		sink.columns[index] = ResultColumn{Name: column.Name, Type: column.Type}
	}
	return nil
}

func (sink *limitedSink) Rows(rowBatch [][]any) error {
	cellLimit := cmp.Or(sink.maxCellBytes, maxCellBytes)
	for _, row := range rowBatch {
		if sink.full {
			return nil
		}
		shortRow := make([]any, len(row))
		for index, cell := range row {
			shortCell, wasCut := shortenCell(cell, cellLimit)
			if wasCut {
				sink.cutCells++
			}
			shortRow[index] = shortCell
		}
		encodedRow, err := json.Marshal(shortRow)
		if err != nil {
			return err
		}
		if sink.resultBytes+len(encodedRow) > sink.maxResultBytes {
			sink.full = true
			return nil
		}
		sink.resultBytes += len(encodedRow)
		sink.rows = append(sink.rows, shortRow)
	}
	return nil
}

// shortenCell cuts a long text, or a long array or object written as JSON text.
func shortenCell(cell any, cellLimit int) (any, bool) {
	text, isText := cell.(string)
	if !isText {
		encodedCell, err := json.Marshal(cell)
		if err != nil || len(encodedCell) <= cellLimit {
			return cell, false
		}
		text = string(encodedCell)
	}
	if len(text) <= cellLimit {
		return cell, false
	}
	return strings.ToValidUTF8(text[:cellLimit], "") + fmt.Sprintf("… (cut, %d bytes in all)", len(text)), true
}

func (sink *limitedSink) incomplete(hitRowCap bool, rowCap int) string {
	var reasons []string
	switch {
	case sink.full:
		reasons = append(reasons, fmt.Sprintf("only the first %d rows fit; select fewer columns or aggregate", len(sink.rows)))
	case hitRowCap:
		reasons = append(reasons, fmt.Sprintf("there are more than %d rows", rowCap))
	}
	if sink.cutCells > 0 {
		reasons = append(reasons, fmt.Sprintf("%d long values were cut", sink.cutCells))
	}
	return strings.Join(reasons, "; ")
}

// longCellBytes lets few rows have longer cells: half of what an answer may take, because escaping can make text longer.
func (service *Service) longCellBytes(rowCount int) int {
	return max(maxCellBytes, service.config.MaxResultBytes/2/max(rowCount, 1))
}

// page is one page of keys, values or files. When it does not fit whole, next is left out: continuing after it would
// silently skip what was cut.
func (service *Service) page(columns []core.Column, rows [][]any, next string, advice string) (QueryResult, error) {
	sink := &limitedSink{rows: [][]any{}, maxResultBytes: service.config.MaxResultBytes, maxCellBytes: service.longCellBytes(len(rows))}
	if err := sink.Columns(columns); err != nil {
		return QueryResult{}, err
	}
	if err := sink.Rows(rows); err != nil {
		return QueryResult{}, err
	}
	result := QueryResult{Columns: sink.columns, Rows: sink.rows, Incomplete: sink.incomplete(false, 0), Next: next}
	if sink.full {
		result.Next, result.Incomplete = "", fmt.Sprintf("only the first %d of %d rows of this page fit; %s", len(sink.rows), len(rows), advice)
	} else if next != "" && result.Incomplete == "" {
		result.Incomplete = "there is more: continue with next"
	}
	return result, nil
}
