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
	// DescribeFiles reads the columns of a table file, or of the table files under a folder.
	DescribeFiles(ctx context.Context, path string) (FileDescription, error)
	// ReadFile returns the start of a text file, or a whole image, to look at.
	ReadFile(ctx context.Context, path string) (FileContent, error)
	// RefreshFiles forgets cached listings and file indexes (the user's manual refresh).
	RefreshFiles()
}

// EngineExperimental is Profile.Engine for dbpad's own SQL engine.
const EngineExperimental = "dbpad"

// ErrFilesNotSupported is returned for a profile whose kind has no files capability.
var ErrFilesNotSupported = errors.New("this connection does not have files")

// FileView is how a file can be opened.
type FileView string

const (
	FileViewNone  FileView = ""      // no known way; it can still be tried as text
	FileViewTable FileView = "table" // Parquet, CSV, TSV or JSON: SQL runs over it
	FileViewText  FileView = "text"
	FileViewImage FileView = "image"
)

// ContentKind is what a FileContent carries.
type ContentKind string

const (
	ContentText  ContentKind = "text"
	ContentImage ContentKind = "image"
)

// FileContent is a file's content, for a read-only preview.
type FileContent struct {
	Path string      `json:"path"`
	Kind ContentKind `json:"kind"`
	// Text is set for text, also when the file is empty; Mime and Base64 for an image.
	Text   *string `json:"text,omitempty"`
	Mime   string  `json:"mime,omitempty"`
	Base64 string  `json:"base64,omitempty"`
	// Size is what the file takes in the bucket (compressed, if it is).
	Size      int64 `json:"size"`
	Truncated bool  `json:"truncated"`
}

// FileEntry is a folder or a file of a listing.
type FileEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Folder bool   `json:"folder"`
	Size   int64  `json:"size"`
	// Archived: the file is in cold storage (Glacier) and cannot be read until it is restored in AWS.
	Archived   bool       `json:"archived,omitempty"`
	ModifiedAt *time.Time `json:"modifiedAt,omitempty"`
	// View is set for files only.
	View FileView `json:"view,omitempty"`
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
