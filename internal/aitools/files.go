package aitools

import (
	"context"
	"errors"
	"strconv"
	"time"

	"dbpad/internal/core"
	"dbpad/internal/store"
)

// FilesInput is one folder to list.
type FilesInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Folder     string `json:"folder,omitempty" jsonschema:"folder path under the connection's own folder; empty = that folder itself"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"next from the previous answer"`
}

// Files lists one page of a folder. A file's path is the folder's path, a slash and its name.
func (service *Service) Files(ctx context.Context, input FilesInput) (QueryResult, error) {
	source, profile, release, err := service.fileSource(ctx, input.Connection)
	if err != nil {
		return QueryResult{}, err
	}
	defer release()
	startedAt := time.Now()
	page, err := source.ListFiles(ctx, input.Folder, input.Cursor)
	if err != nil {
		return QueryResult{}, err
	}
	rows := make([][]any, len(page.Entries))
	for index, entry := range page.Entries {
		rows[index] = []any{entry.Name, entry.Size, entry.ModifiedAt, entry.View == core.FileViewTable, entry.Archived}
		if entry.Folder {
			rows[index] = []any{entry.Name + "/", nil, nil, nil, nil}
		}
	}
	columns := []core.Column{{Name: "name", Type: "string"}, {Name: "bytes", Type: "number"}, {Name: "modifiedAt", Type: "time"},
		{Name: "canQueryWithSQL", Type: "boolean"}, {Name: "archived", Type: "boolean"}}
	result, err := service.page(columns, rows, page.NextToken, "list a folder further down")
	result.Connection, result.DurationMs = profile.Name, time.Since(startedAt).Milliseconds()
	return result, err
}

// FileInput names one file.
type FileInput struct {
	Connection string `json:"connection" jsonschema:"connection ID or name from list_connections"`
	Path       string `json:"path" jsonschema:"path under the connection's own folder"`
}

// DescribeFile returns the columns of a table file, or of a folder or pattern of them.
func (service *Service) DescribeFile(ctx context.Context, input FileInput) (core.FileDescription, error) {
	source, _, release, err := service.fileSource(ctx, input.Connection)
	if err != nil {
		return core.FileDescription{}, err
	}
	defer release()
	describeCtx, cancelDescribe := context.WithTimeout(ctx, statementTimeout)
	defer cancelDescribe()
	return source.DescribeFiles(describeCtx, input.Path)
}

// FileText is the answer to ReadFile.
type FileText struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Text  string `json:"text"`
	// Incomplete says that the file is longer than the text.
	Incomplete string `json:"incomplete,omitempty"`
}

// ReadFile returns the start of a text file.
func (service *Service) ReadFile(ctx context.Context, input FileInput) (FileText, error) {
	entry := store.HistoryEntry{ProfileID: input.Connection, Statement: "-- read the file " + strconv.Quote(input.Path)}
	var answer FileText
	err := service.recorded(ctx, &entry, func() error {
		source, profile, release, err := service.fileSource(ctx, input.Connection)
		if err != nil {
			return err
		}
		defer release()
		entry.ProfileID, entry.Database = profile.ID, profile.Database
		readCtx, cancelRead := context.WithTimeout(ctx, statementTimeout)
		defer cancelRead()
		content, err := source.ReadFile(readCtx, input.Path)
		if err != nil {
			return err
		}
		if content.Text == nil {
			return errors.New("this file is an image; only text can be read")
		}
		shortText, wasCut := shortenCell(*content.Text, service.longCellBytes(1))
		answer = FileText{Path: input.Path, Bytes: content.Size, Text: shortText.(string)}
		if wasCut || content.Truncated {
			answer.Incomplete = "this is only the start of the file"
		}
		return nil
	})
	return answer, err
}

func (service *Service) fileSource(ctx context.Context, connection string) (source core.FileSource, profile core.Profile, release func(), err error) {
	profile, release, err = service.use(ctx, connection, core.KindS3)
	if err != nil {
		return nil, core.Profile{}, nil, err
	}
	if source, err = service.manager.FileSource(ctx, profile.ID); err != nil {
		release()
		return nil, core.Profile{}, nil, err
	}
	return source, profile, release, nil
}
