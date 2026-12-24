package core

import (
	"context"
	"errors"
	"time"
)

// FileSource is implemented by kinds with files to browse (S3); paths are relative to the connection's folder.
type FileSource interface {
	Source
	// ListFiles lists one folder, a page at a time (pageToken "" = the first page).
	ListFiles(ctx context.Context, folder string, pageToken string) (FilePage, error)
	// DescribeFiles reads the columns of a Parquet file, or of the Parquet files under a folder.
	DescribeFiles(ctx context.Context, path string) (FileDescription, error)
	// RefreshFiles forgets cached listings and file indexes (the user's manual refresh).
	RefreshFiles()
}

// EngineExperimental is Profile.Engine for dbpad's own SQL engine.
const EngineExperimental = "dbpad"

// ErrFilesNotSupported is returned for a profile whose kind has no files capability.
var ErrFilesNotSupported = errors.New("this connection does not have files")

// FileEntry is a folder or a file of a listing.
type FileEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Folder bool   `json:"folder"`
	Size   int64  `json:"size"`
	// Archived: the file is in cold storage (Glacier) and cannot be read until it is restored in AWS.
	Archived   bool       `json:"archived,omitempty"`
	ModifiedAt *time.Time `json:"modifiedAt,omitempty"`
}

// FilePage is one page of a folder.
type FilePage struct {
	Entries   []FileEntry `json:"entries"`
	NextToken string      `json:"nextToken,omitempty"`
}

// FileDescription is what a file or a folder of files holds.
type FileDescription struct {
	Path    string              `json:"path"`
	Columns []ColumnDescription `json:"columns"`
	Files   int                 `json:"files"`
	Bytes   int64               `json:"bytes"`
	// Rows is known for a single file only (from its index).
	Rows *int64 `json:"rows,omitempty"`
}

// FileSource returns the open files source (S3) of a profile.
func (manager *Manager) FileSource(ctx context.Context, profileID string) (FileSource, error) {
	openedSource, err := manager.Source(ctx, profileID, "")
	if err != nil {
		return nil, err
	}
	fileSource, supported := openedSource.(FileSource)
	if !supported {
		return nil, ErrFilesNotSupported
	}
	return fileSource, nil
}
