package ch

import (
	"context"

	"dbpad/internal/core"
)

const estimateSeconds = 3

// EstimateRead uses the index only; tables behind a Distributed table are not counted.
func (source *Source) EstimateRead(ctx context.Context, statement string) ([]core.ReadEstimate, error) {
	rows, err := source.connection.Query(source.explorerContext(ctx, nil, estimateSeconds), "EXPLAIN ESTIMATE "+statement)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	estimates := []core.ReadEstimate{}
	for rows.Next() {
		var estimate core.ReadEstimate
		var parts, marks uint64
		if err := rows.Scan(&estimate.Database, &estimate.Table, &parts, &estimate.Rows, &marks); err != nil {
			return nil, err
		}
		estimates = append(estimates, estimate)
	}
	return estimates, rows.Err()
}
