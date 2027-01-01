package s3files

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"dbpad/internal/core"
	"dbpad/internal/parquetscan"
)

// hidden: bookkeeping files writers leave next to the data (_SUCCESS, .crc, _delta_log/…).
func hidden(root, key string) bool {
	for _, part := range strings.Split(strings.TrimPrefix(key, root), "/") {
		if strings.HasPrefix(part, "_") || strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// globPattern compiles a path with * ? and ** into a matcher; ok is false when the path has none of them.
func globPattern(name string) (matcher *regexp.Regexp, literal string, ok bool) {
	first := strings.IndexAny(name, "*?[")
	if first < 0 {
		return nil, name, false
	}
	var expression strings.Builder
	expression.WriteString("^")
	for index := 0; index < len(name); index++ {
		switch character := name[index]; {
		case character == '*' && strings.HasPrefix(name[index:], "**"):
			expression.WriteString(".*")
			index++
		case character == '*':
			expression.WriteString("[^/]*")
		case character == '?':
			expression.WriteString("[^/]")
		default:
			expression.WriteString(regexp.QuoteMeta(name[index : index+1]))
		}
	}
	expression.WriteString("$")
	return regexp.MustCompile(expression.String()), name[:first], true
}

// tableFormat is how the files of a table are read; a table has one. The zero value: no known table format.
type tableFormat string

const (
	formatParquet tableFormat = "parquet"
	formatCSV     tableFormat = "csv"
	formatTSV     tableFormat = "tsv"
	formatJSON    tableFormat = "json"
)

// formatPrecedence: in a folder or a pattern the first of these that is there is the table; the rest is ignored.
var formatPrecedence = []tableFormat{formatParquet, formatCSV, formatTSV, formatJSON}

type fileKind struct {
	format     tableFormat
	view       core.FileView
	compressed bool // .gz or .zst
}

var (
	compressionSuffixes = []string{".gz", ".zst"}
	tableExtensions     = map[string]tableFormat{".parquet": formatParquet, ".parq": formatParquet, ".pq": formatParquet,
		".csv": formatCSV, ".tsv": formatTSV, ".tab": formatTSV, ".json": formatJSON, ".jsonl": formatJSON, ".ndjson": formatJSON}
	// imageTypes are the images a preview shows, with their media types. SVG is not one: it is only ever shown as text.
	imageTypes     = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}
	textExtensions = map[string]bool{".txt": true, ".log": true, ".md": true, ".sql": true, ".xml": true, ".yaml": true, ".yml": true, ".toml": true,
		".ini": true, ".conf": true, ".cfg": true, ".properties": true, ".env": true, ".html": true, ".htm": true, ".css": true, ".js": true,
		".ts": true, ".py": true, ".sh": true, ".svg": true}
)

// kindOf is the one place that decides what a file's name says it is.
func kindOf(key string) fileKind {
	name := strings.ToLower(key)
	compressed := false
	for _, suffix := range compressionSuffixes {
		if trimmed, found := strings.CutSuffix(name, suffix); found {
			name, compressed = trimmed, true
			break
		}
	}
	extension := path.Ext(name)
	format, isTable := tableExtensions[extension]
	switch {
	case isTable && !(compressed && format == formatParquet):
		return fileKind{format: format, view: core.FileViewTable, compressed: compressed}
	case imageTypes[extension] != "" && !compressed:
		return fileKind{view: core.FileViewImage}
	case textExtensions[extension]:
		return fileKind{view: core.FileViewText, compressed: compressed}
	}
	return fileKind{compressed: compressed}
}

// oneFormat keeps the files of the table's format; found is false when none of them has a known one.
func oneFormat(candidates []parquetscan.File) (files []parquetscan.File, format tableFormat, found bool) {
	byFormat := map[tableFormat][]parquetscan.File{}
	for _, file := range candidates {
		byFormat[kindOf(file.Key).format] = append(byFormat[kindOf(file.Key).format], file)
	}
	for _, format := range formatPrecedence {
		if len(byFormat[format]) > 0 {
			return byFormat[format], format, true
		}
	}
	return nil, "", false
}

// resolved is what a table name stands for.
type resolved struct {
	bucket     string
	files      []parquetscan.File
	partitions []string
	format     tableFormat
}

// files resolves a name (under the connection's folder, or s3://…) to the files of a table: a file, a folder or a * pattern.
func (source *Source) files(ctx context.Context, name string) (resolved, error) {
	bucket, key := source.bucket, source.prefix+name
	if rest, absolute := strings.CutPrefix(name, "s3://"); absolute {
		bucket, key, _ = strings.Cut(rest, "/")
	}
	if !source.allows(bucket, key) {
		return resolved{}, errOutsideFolder
	}
	cacheKey := bucket + "\x00" + key
	source.mutex.Lock()
	cached, found := source.listings[cacheKey]
	source.mutex.Unlock()
	if !found || time.Since(cached.at) > listingLife {
		files, root, format, err := source.resolve(ctx, bucket, key, name)
		if err != nil {
			return resolved{}, err
		}
		for _, file := range files {
			if !source.allows(bucket, file.Key) {
				return resolved{}, errOutsideFolder
			}
		}
		cached = listing{files: files, root: root, format: format, at: time.Now()}
		source.mutex.Lock()
		source.listings[cacheKey] = cached
		source.mutex.Unlock()
	}
	// folders like dt=2026-01-01 anywhere in the path become columns when every file has the same ones (as DuckDB does)
	names, _ := parquetscan.PartitionsOf("", cached.files[0].Key)
	files := slices.Clone(cached.files)
	for index := range files {
		own, values := parquetscan.PartitionsOf("", files[index].Key)
		if !slices.Equal(own, names) {
			names = nil
			break
		}
		files[index].Partition = values
	}
	return resolved{bucket: bucket, files: files, partitions: names, format: cached.format}, nil
}

// table opens the files of a name for dbpad's own engine.
func (source *Source) table(ctx context.Context, name string) (*parquetscan.Table, error) {
	found, err := source.files(ctx, name)
	if err != nil {
		return nil, err
	}
	if found.format != formatParquet {
		return nil, errParquetOnly
	}
	table, err := parquetscan.Open(ctx, bucketStore{source: source, bucket: found.bucket}, source.cache, found.files, found.partitions)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return table, nil
}

func (source *Source) resolve(ctx context.Context, bucket, key, name string) (files []parquetscan.File, root string, format tableFormat, err error) {
	if matcher, literal, isGlob := globPattern(key); isGlob {
		listed, inGlacier, err := source.objects(ctx, bucket, literal, maxTableFiles)
		if err != nil {
			return nil, "", "", err
		}
		if inGlacier > 0 {
			return nil, "", "", archivedError(name, inGlacier)
		}
		// a listing cut short would silently leave files out of the table
		if len(listed) > maxTableFiles {
			return nil, "", "", tooManyFiles(name, maxTableFiles)
		}
		var matched []parquetscan.File
		for _, file := range listed {
			if matcher.MatchString(file.Key) && file.Size > 0 {
				matched = append(matched, file)
			}
		}
		if len(matched) == 0 {
			return nil, "", "", fmt.Errorf("no files match %q", name)
		}
		files, format, found := oneFormat(matched)
		if !found {
			files, format = matched, formatParquet
		}
		return checked(files, literal, name, format)
	}
	single := func() ([]parquetscan.File, error) {
		head, err := source.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &bucket, Key: &key})
		if err != nil {
			return nil, err
		}
		if head.StorageClass == types.StorageClassGlacier || head.StorageClass == types.StorageClassDeepArchive {
			return nil, archivedError(name, 1)
		}
		return []parquetscan.File{{Key: key, Size: aws.ToInt64(head.ContentLength), Version: aws.ToString(head.ETag)}}, nil
	}
	// a name that ends with "/" is a folder as written; any other is a file or a folder
	asFile := key != "" && !strings.HasSuffix(key, "/")
	if named := kindOf(key).format; asFile && named != "" {
		files, err := single()
		if err == nil {
			return files, path.Dir(key) + "/", named, nil
		}
		if errors.Is(err, errArchived) {
			return nil, "", "", err
		}
	}
	folder := key
	if asFile {
		folder += "/"
	}
	listed, inGlacier, err := source.objects(ctx, bucket, folder, maxTableFiles)
	if err != nil {
		return nil, "", "", err
	}
	if inGlacier > 0 {
		return nil, "", "", archivedError(name, inGlacier)
	}
	if len(listed) > maxTableFiles {
		return nil, "", "", tooManyFiles(name, maxTableFiles)
	}
	var visible, others []parquetscan.File
	for _, file := range listed {
		if file.Size == 0 || hidden(folder, file.Key) {
			continue
		}
		visible = append(visible, file)
		if path.Ext(file.Key) == "" {
			others = append(others, file)
		}
	}
	files, format, found := oneFormat(visible)
	if !found {
		files, format = others, formatParquet // some writers give their Parquet files no extension
	}
	if len(files) == 0 && asFile {
		files, err := single()
		if err == nil {
			return files, path.Dir(key) + "/", formatParquet, nil
		}
		if errors.Is(err, errArchived) {
			return nil, "", "", err
		}
	}
	if len(files) == 0 {
		return nil, "", "", fmt.Errorf("there are no table files (Parquet, CSV, TSV or JSON) at %q", name)
	}
	return checked(files, folder, name, format)
}

var errArchived = errors.New("archived in Glacier")

var errOutsideFolder = errors.New("only files in the connection's own folder can be read")

// archivedError: reading part of a table would silently leave rows out, so it is refused.
func archivedError(name string, count int) error {
	return fmt.Errorf("%q cannot be read: %d of its files are %w and have to be restored in AWS first", name, count, errArchived)
}

// errParquetOnly: dbpad's own engine has no readers for the other formats.
var errParquetOnly = errors.New("dbpad's experimental engine reads Parquet only: switch this connection to DuckDB to open CSV, TSV or JSON files")

func tooManyFiles(name string, limit int) error {
	return fmt.Errorf("%q has more than %d files: name a narrower folder or a pattern", name, limit)
}

func checked(files []parquetscan.File, root, name string, format tableFormat) ([]parquetscan.File, string, tableFormat, error) {
	limit := maxTableFiles
	if format != formatParquet {
		limit = maxTextTableFiles
	}
	if len(files) > limit {
		return nil, "", "", tooManyFiles(name, limit)
	}
	return files, root, format, nil
}
