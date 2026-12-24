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

	"dbpad/internal/parquetscan"
)

var parquetSuffixes = []string{".parquet", ".parq", ".pq"}

func isParquetName(key string) bool {
	return slices.ContainsFunc(parquetSuffixes, func(suffix string) bool { return strings.HasSuffix(strings.ToLower(key), suffix) })
}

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

// resolved is what a table name stands for.
type resolved struct {
	bucket     string
	files      []parquetscan.File
	partitions []string
}

// files resolves a name (under the connection's folder, or s3://…) to Parquet files: a file, a folder or a * pattern.
func (source *Source) files(ctx context.Context, name string) (resolved, error) {
	bucket, key := source.bucket, source.prefix+name
	if rest, absolute := strings.CutPrefix(name, "s3://"); absolute {
		bucket, key, _ = strings.Cut(rest, "/")
	}
	cacheKey := bucket + "\x00" + key
	source.mutex.Lock()
	cached, found := source.listings[cacheKey]
	source.mutex.Unlock()
	if !found || time.Since(cached.at) > listingLife {
		files, root, err := source.resolve(ctx, bucket, key, name)
		if err != nil {
			return resolved{}, err
		}
		cached = listing{files: files, root: root, at: time.Now()}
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
	return resolved{bucket: bucket, files: files, partitions: names}, nil
}

// table opens the files of a name for dbpad's own engine.
func (source *Source) table(ctx context.Context, name string) (*parquetscan.Table, error) {
	found, err := source.files(ctx, name)
	if err != nil {
		return nil, err
	}
	table, err := parquetscan.Open(ctx, bucketStore{source: source, bucket: found.bucket}, source.cache, found.files, found.partitions)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return table, nil
}

func (source *Source) resolve(ctx context.Context, bucket, key, name string) (files []parquetscan.File, root string, err error) {
	if matcher, literal, isGlob := globPattern(key); isGlob {
		listed, inGlacier, err := source.objects(ctx, bucket, literal, maxTableFiles)
		if err != nil {
			return nil, "", err
		}
		if inGlacier > 0 {
			return nil, "", archivedError(name, inGlacier)
		}
		for _, file := range listed {
			if matcher.MatchString(file.Key) && file.Size > 0 {
				files = append(files, file)
			}
		}
		if len(files) == 0 {
			return nil, "", fmt.Errorf("no files match %q", name)
		}
		return checked(files, literal, name)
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
	if asFile && isParquetName(key) {
		files, err := single()
		if err == nil {
			return files, path.Dir(key) + "/", nil
		}
		if errors.Is(err, errArchived) {
			return nil, "", err
		}
	}
	folder := key
	if asFile {
		folder += "/"
	}
	listed, inGlacier, err := source.objects(ctx, bucket, folder, maxTableFiles)
	if err != nil {
		return nil, "", err
	}
	if inGlacier > 0 {
		return nil, "", archivedError(name, inGlacier)
	}
	var others []parquetscan.File
	for _, file := range listed {
		switch {
		case file.Size == 0 || hidden(folder, file.Key):
		case isParquetName(file.Key):
			files = append(files, file)
		case path.Ext(file.Key) == "":
			others = append(others, file)
		}
	}
	if len(files) == 0 {
		files = others // some writers give their Parquet files no extension
	}
	if len(files) == 0 && asFile {
		files, err := single()
		if err == nil {
			return files, path.Dir(key) + "/", nil
		}
		if errors.Is(err, errArchived) {
			return nil, "", err
		}
	}
	if len(files) == 0 {
		return nil, "", fmt.Errorf("there are no Parquet files at %q", name)
	}
	return checked(files, folder, name)
}

var errArchived = errors.New("archived in Glacier")

// archivedError: reading part of a table would silently leave rows out, so it is refused.
func archivedError(name string, count int) error {
	return fmt.Errorf("%q cannot be read: %d of its files are %w and have to be restored in AWS first", name, count, errArchived)
}

func checked(files []parquetscan.File, root, name string) ([]parquetscan.File, string, error) {
	if len(files) > maxTableFiles {
		return nil, "", fmt.Errorf("%q has more than %d files: name a narrower folder or a pattern", name, maxTableFiles)
	}
	return files, root, nil
}
