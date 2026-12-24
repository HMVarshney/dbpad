package core

import (
	"context"
	"errors"
)

// ErrEstimateNotSupported means the source cannot tell how much a query would read.
var ErrEstimateNotSupported = errors.New("read estimates are not supported for this connection")

// ReadEstimate is how many rows a query would read from one table.
type ReadEstimate struct {
	Database string `json:"database"`
	Table    string `json:"table"`
	Rows     uint64 `json:"rows"`
}

// ReadEstimator is implemented by sources that can estimate a query without running it (ClickHouse).
type ReadEstimator interface {
	EstimateRead(ctx context.Context, statement string) ([]ReadEstimate, error)
}

// EstimateRead asks the tab's database, so unqualified table names resolve as they will when the query runs.
func (manager *Manager) EstimateRead(ctx context.Context, profileID string, database string, statement string) ([]ReadEstimate, error) {
	source, err := manager.Source(ctx, profileID, database)
	if err != nil {
		return nil, err
	}
	estimator, supported := source.(ReadEstimator)
	if !supported {
		return nil, ErrEstimateNotSupported
	}
	return estimator.EstimateRead(ctx, statement)
}
