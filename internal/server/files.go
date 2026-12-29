package server

import (
	"context"
	"errors"
	"net/http"

	"dbpad/internal/core"
)

// FileProvider is the part of *core.Manager the file endpoints use (S3).
type FileProvider interface {
	FileSource(ctx context.Context, profileID string) (core.FileSource, error)
}

// fileSourceFor resolves the profile's file source, writing the error response itself when it cannot.
func (apiServer *server) fileSourceFor(w http.ResponseWriter, r *http.Request) (core.FileSource, bool) {
	if _, found := apiServer.config.ProfileByID(r.PathValue("id")); !found {
		writeError(w, http.StatusNotFound, "unknown profile")
		return nil, false
	}
	if apiServer.config.Files == nil {
		writeError(w, http.StatusUnprocessableEntity, core.ErrFilesNotSupported.Error())
		return nil, false
	}
	fileSource, err := apiServer.config.Files.FileSource(r.Context(), r.PathValue("id"))
	if err != nil {
		writeFileError(w, r, err)
		return nil, false
	}
	return fileSource, true
}

func writeFileError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, core.ErrFilesNotSupported):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, core.ErrUnknownProfile):
		writeError(w, http.StatusNotFound, err.Error())
	case r.Context().Err() != nil:
		writeError(w, 499, "request cancelled")
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

// GET /api/profiles/{id}/files?path=<folder>&token=<next page>
func (apiServer *server) handleFiles(w http.ResponseWriter, r *http.Request) {
	fileSource, ok := apiServer.fileSourceFor(w, r)
	if !ok {
		return
	}
	page, err := fileSource.ListFiles(r.Context(), r.URL.Query().Get("path"), r.URL.Query().Get("token"))
	if err != nil {
		writeFileError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// GET /api/profiles/{id}/files/describe?path=<file or folder>
func (apiServer *server) handleFilesDescribe(w http.ResponseWriter, r *http.Request) {
	fileSource, ok := apiServer.fileSourceFor(w, r)
	if !ok {
		return
	}
	description, err := fileSource.DescribeFiles(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, description)
}

// GET /api/profiles/{id}/files/content?path=<file>
func (apiServer *server) handleFilesContent(w http.ResponseWriter, r *http.Request) {
	fileSource, ok := apiServer.fileSourceFor(w, r)
	if !ok {
		return
	}
	content, err := fileSource.ReadFile(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, content)
}

// POST /api/profiles/{id}/files/refresh forgets cached listings and file indexes.
func (apiServer *server) handleFilesRefresh(w http.ResponseWriter, r *http.Request) {
	fileSource, ok := apiServer.fileSourceFor(w, r)
	if !ok {
		return
	}
	fileSource.RefreshFiles()
	w.WriteHeader(http.StatusNoContent)
}
