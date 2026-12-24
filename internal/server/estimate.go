package server

import (
	"context"
	"errors"
	"net/http"

	"dbpad/internal/core"
)

type readEstimator interface {
	EstimateRead(ctx context.Context, profileID string, database string, statement string) ([]core.ReadEstimate, error)
}

// handleEstimate answers how many rows a query would read, without running it.
func (apiServer *server) handleEstimate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Database string `json:"database"`
		SQL      string `json:"sql"`
	}
	if !decodeBody(w, r, &request) {
		return
	}
	estimator, supported := apiServer.config.Schemas.(readEstimator)
	if !supported {
		writeError(w, http.StatusUnprocessableEntity, core.ErrEstimateNotSupported.Error())
		return
	}
	estimates, err := estimator.EstimateRead(r.Context(), r.PathValue("id"), request.Database, request.SQL)
	if errors.Is(err, core.ErrEstimateNotSupported) {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		writeSchemaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tables": estimates})
}
