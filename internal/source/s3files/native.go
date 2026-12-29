package s3files

import (
	"context"
	"strings"

	"dbpad/internal/core"
	"dbpad/internal/sqlengine"
)

// nativeEngine is dbpad's own SQL engine (experimental): it reads Parquet files itself, and no other format.
type nativeEngine struct{ source *Source }

// Table makes the engine the SQL engine's catalog: a table is a path under the connection's folder.
func (engine nativeEngine) Table(ctx context.Context, path []string) (sqlengine.Table, error) {
	return engine.source.table(ctx, strings.Join(path, "/"))
}

func (engine nativeEngine) close() error { return nil }

func (engine nativeEngine) columns(ctx context.Context, path string) ([]core.ColumnDescription, error) {
	table, err := engine.source.table(ctx, path)
	if err != nil {
		return nil, err
	}
	columns := []core.ColumnDescription{}
	for index, column := range table.Columns() {
		columns = append(columns, core.ColumnDescription{Name: column.Name, Type: column.Type.String(), Nullable: true, Ordinal: index + 1})
	}
	return columns, nil
}

func (engine nativeEngine) query(ctx context.Context, statement string, rowCap int, sink core.ResultSink) (core.QuerySummary, error) {
	query, err := sqlengine.Prepare(ctx, engine, statement, sqlengine.Options{MaxRows: int64(rowCap) + 1})
	if err != nil {
		return core.QuerySummary{}, err
	}
	columns := make([]core.Column, len(query.Columns))
	for index, column := range query.Columns {
		columns[index] = core.Column{Name: column.Name, Type: column.Type.String()}
	}
	summary := core.QuerySummary{HasResultSet: true}
	if err := sink.Columns(columns); err != nil {
		return summary, err
	}
	err = query.Run(func(batch *sqlengine.Batch) error {
		for from := 0; from < batch.N && !summary.Truncated; from += core.RowBatchSize {
			to := min(from+core.RowBatchSize, batch.N)
			if left := rowCap - summary.RowsReturned; to-from > left {
				to, summary.Truncated = from+left, true
			}
			rows := make([][]any, to-from)
			for row := range rows {
				cells := make([]any, len(batch.Cols))
				for index, vector := range batch.Cols {
					cells[index] = vector.Output(from + row)
				}
				rows[row] = cells
			}
			summary.RowsReturned += len(rows)
			if len(rows) > 0 {
				if err := sink.Rows(rows); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return summary, err
}
