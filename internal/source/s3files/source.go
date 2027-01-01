// Package s3files is the S3 module: it browses a bucket, runs SQL over its Parquet, CSV, TSV and JSON files in place,
// and previews text and images.
package s3files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"dbpad/internal/core"
	"dbpad/internal/parquetscan"
)

const (
	// listingLife is how long a folder's file list is reused; a refresh drops it at once.
	listingLife = time.Minute
	// maxTableFiles bounds the files one table may span.
	maxTableFiles = 50000
	// maxTextTableFiles bounds a CSV, TSV or JSON table: DuckDB has to open every one of its files to line up the columns.
	maxTextTableFiles = 1000
	// indexCacheFiles is how many file indexes stay in memory.
	indexCacheFiles = 4096
	// confinedPageSize is how many entries of a folder an AI tool gets at a time.
	confinedPageSize = 200
)

// Source is one bucket (or a folder of it).
type Source struct {
	client *s3.Client
	bucket string
	prefix string // "" or ends with "/"
	region string
	cache  *parquetscan.Cache
	// credentials, endpoint and plainHTTP are what DuckDB needs to reach the same bucket
	credentials aws.CredentialsProvider
	endpoint    string
	plainHTTP   bool
	engine      engine
	// confined: see OpenConfined
	confined bool

	mutex    sync.Mutex
	listings map[string]listing
}

// engine runs statements over the source's files.
type engine interface {
	query(ctx context.Context, statement string, rowCap int, sink core.ResultSink) (core.QuerySummary, error)
	columns(ctx context.Context, path string) ([]core.ColumnDescription, error)
	close() error
}

type listing struct {
	files  []parquetscan.File
	root   string // the folder partition folders are counted from
	format tableFormat
	at     time.Time
}

var (
	_ core.SQLSource       = (*Source)(nil)
	_ core.FileSource      = (*Source)(nil)
	_ core.VersionedSource = (*Source)(nil)
)

// Open is the core.Opener for S3: database = "bucket[/folder]", user/password = an access key (else the AWS login).
func Open(ctx context.Context, profile core.Profile, password string, _ string) (core.Source, error) {
	bucket, prefix, _ := strings.Cut(strings.Trim(strings.TrimPrefix(strings.TrimSpace(profile.Database), "s3://"), "/"), "/")
	if bucket == "" {
		return nil, errors.New("the connection has no bucket")
	}
	if prefix != "" {
		prefix += "/"
	}
	source := &Source{bucket: bucket, prefix: prefix, cache: parquetscan.NewCache(indexCacheFiles), listings: map[string]listing{}}
	connect := func(region string) error {
		options := []func(*config.LoadOptions) error{config.WithRegion(region)}
		if profile.AWSProfile != "" {
			options = append(options, config.WithSharedConfigProfile(profile.AWSProfile))
		}
		if profile.User != "" {
			options = append(options, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(profile.User, password, "")))
		}
		settings, err := config.LoadDefaultConfig(ctx, options...)
		if err != nil {
			return err
		}
		source.region, source.credentials = region, settings.Credentials
		source.client = s3.NewFromConfig(settings, func(clientOptions *s3.Options) {
			// ranged reads carry no whole-file checksum to check
			clientOptions.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
			if profile.Host == "" {
				return
			}
			// another S3-compatible store (MinIO, R2)
			scheme, host := "http", profile.Host
			if profile.TLS {
				scheme = "https"
			}
			if profile.Port > 0 {
				host = net.JoinHostPort(host, strconv.Itoa(profile.Port))
			}
			source.endpoint, source.plainHTTP = host, !profile.TLS
			clientOptions.BaseEndpoint = aws.String(scheme + "://" + host)
			clientOptions.UsePathStyle = true
		})
		_, err = source.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket, Prefix: &prefix, MaxKeys: aws.Int32(1)})
		return err
	}
	region := profile.Region
	if region == "" {
		region = "us-east-1"
	}
	err := connect(region)
	// a bucket of another region answers with where it lives
	var response *awshttp.ResponseError
	if errors.As(err, &response) && response.Response != nil {
		if actual := response.Response.Header.Get("x-amz-bucket-region"); actual != "" && actual != region {
			err = connect(actual)
		}
	}
	if err != nil {
		return nil, source.explain(err)
	}
	if profile.Engine == core.EngineExperimental {
		source.engine = nativeEngine{source}
	} else {
		source.engine = &duckEngine{source: source}
	}
	return source, nil
}

// OpenConfined is the core.Opener for AI tools: a source that reads nothing outside the connection's folder, always in
// DuckDB, and lists files in pages small enough for a model.
func OpenConfined(ctx context.Context, profile core.Profile, password string, databaseOverride string) (core.Source, error) {
	profile.Engine = ""
	openedSource, err := Open(ctx, profile, password, databaseOverride)
	if err != nil {
		return nil, err
	}
	openedSource.(*Source).confined = true
	return openedSource, nil
}

// allows reports whether a key may be read: a confined source stays inside its folder.
func (source *Source) allows(bucket, key string) bool {
	if !source.confined {
		return true
	}
	return bucket == source.bucket && strings.HasPrefix(key, source.prefix) && !slices.Contains(strings.Split(key, "/"), "..")
}

// explain turns the AWS errors people actually meet into a sentence that says what to do.
func (source *Source) explain(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	where := "s3://" + source.bucket + "/" + source.prefix
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "AccessDenied", "Forbidden":
			return fmt.Errorf("AWS denied access to %s: the credentials need s3:ListBucket and s3:GetObject there", where)
		case "NoSuchBucket", "NotFound":
			return fmt.Errorf("%s does not exist", where)
		case "NoSuchKey":
			return errors.New("the file does not exist (anymore)")
		case "InvalidObjectState":
			return errors.New(archivedMessage)
		case "ExpiredToken", "ExpiredTokenException", "InvalidToken", "InvalidClientTokenId", "InvalidAccessKeyId", "SignatureDoesNotMatch":
			return fmt.Errorf("AWS rejected the credentials (%s): log in to AWS again, or check the access key", api.ErrorCode())
		}
	}
	text := err.Error()
	if strings.Contains(text, "failed to retrieve credentials") || strings.Contains(text, "failed to refresh cached credentials") ||
		strings.Contains(text, "no EC2 IMDS role found") || strings.Contains(text, "failed to get shared config profile") {
		return fmt.Errorf("no usable AWS credentials: log in to AWS (for example `aws sso login`), pick an AWS profile, or enter an access key (%s)", firstLine(text))
	}
	return err
}

const archivedMessage = "the file is archived in Glacier: it has to be restored in AWS before it can be read"

// archived: S3 keeps the object in a class that needs a restore before any read.
func archived(class types.ObjectStorageClass) bool {
	return class == types.ObjectStorageClassGlacier || class == types.ObjectStorageClassDeepArchive
}

func firstLine(text string) string {
	if cut := strings.IndexByte(text, '\n'); cut >= 0 {
		text = text[:cut]
	}
	if len(text) > 200 {
		text = text[:200] + "…"
	}
	return text
}

func (source *Source) Kind() core.Kind { return core.KindS3 }
func (source *Source) Capabilities() []core.Capability {
	return []core.Capability{core.CapabilitySQL, core.CapabilityFiles}
}
func (source *Source) Close() error { return source.engine.close() }

// ServerVersion is shown by the connection test.
func (source *Source) ServerVersion() string {
	return "s3://" + source.bucket + "/" + source.prefix + " · " + source.region
}
func (source *Source) VersionSupported() bool { return true }

// bucketStore reads byte ranges of one bucket's objects.
type bucketStore struct {
	source *Source
	bucket string
}

func (store bucketStore) ReadRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	byteRange := fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
	object, err := store.source.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &store.bucket, Key: &key, Range: &byteRange})
	if err != nil {
		return nil, store.source.explain(err)
	}
	defer object.Body.Close()
	data := make([]byte, length)
	read, err := io.ReadFull(object.Body, data)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return data[:read], nil
}

// objects lists every readable object under a prefix (no folders), up to limit+1, and counts the archived ones.
func (source *Source) objects(ctx context.Context, bucket, prefix string, limit int) (files []parquetscan.File, inGlacier int, err error) {
	var token *string
	for {
		page, err := source.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket, Prefix: &prefix, ContinuationToken: token})
		if err != nil {
			return nil, 0, source.explain(err)
		}
		for _, object := range page.Contents {
			if archived(object.StorageClass) {
				inGlacier++
				continue
			}
			files = append(files, parquetscan.File{Key: aws.ToString(object.Key), Size: aws.ToInt64(object.Size), Version: aws.ToString(object.ETag)})
		}
		if !aws.ToBool(page.IsTruncated) || len(files) > limit {
			return files, inGlacier, nil
		}
		token = page.NextContinuationToken
	}
}

func (source *Source) RefreshFiles() {
	source.mutex.Lock()
	source.listings = map[string]listing{}
	source.mutex.Unlock()
	source.cache.Forget()
}

func (source *Source) ListFiles(ctx context.Context, folder string, pageToken string) (core.FilePage, error) {
	// a folder's path ends with "/", so a folder literally named "" (keys that start with "/") stays reachable
	prefix := source.prefix + folder
	if folder != "" && !strings.HasSuffix(folder, "/") {
		prefix += "/"
	}
	input := &s3.ListObjectsV2Input{Bucket: &source.bucket, Prefix: &prefix, Delimiter: aws.String("/")}
	if source.confined {
		input.MaxKeys = aws.Int32(confinedPageSize)
	}
	if pageToken != "" {
		input.ContinuationToken = &pageToken
	}
	listed, err := source.client.ListObjectsV2(ctx, input)
	if err != nil {
		return core.FilePage{}, source.explain(err)
	}
	page := core.FilePage{Entries: []core.FileEntry{}}
	relative := func(key string) string { return strings.TrimPrefix(key, source.prefix) }
	for _, common := range listed.CommonPrefixes {
		path := relative(aws.ToString(common.Prefix))
		name := strings.TrimSuffix(path, "/")
		if name = name[strings.LastIndexByte(name, '/')+1:]; name == "" {
			name = "/"
		}
		page.Entries = append(page.Entries, core.FileEntry{Name: name, Path: path, Folder: true})
	}
	for _, object := range listed.Contents {
		key := aws.ToString(object.Key)
		if key == prefix {
			continue // the folder's own placeholder object
		}
		path := relative(key)
		page.Entries = append(page.Entries, core.FileEntry{
			Name: path[strings.LastIndexByte(path, '/')+1:], Path: path, Size: aws.ToInt64(object.Size), ModifiedAt: object.LastModified,
			Archived: archived(object.StorageClass), View: kindOf(path).view,
		})
	}
	if aws.ToBool(listed.IsTruncated) {
		page.NextToken = aws.ToString(listed.NextContinuationToken)
	}
	return page, nil
}

func (source *Source) DescribeFiles(ctx context.Context, path string) (core.FileDescription, error) {
	found, err := source.files(ctx, path)
	if err != nil {
		return core.FileDescription{}, err
	}
	description := core.FileDescription{Path: path, Files: len(found.files)}
	for _, file := range found.files {
		description.Bytes += file.Size
	}
	if description.Columns, err = source.engine.columns(ctx, path); err != nil {
		return core.FileDescription{}, err
	}
	return description, nil
}

// OpenSession gives a tab its own cancel; there is no server-side session.
func (source *Source) OpenSession(context.Context) (core.SQLSession, error) {
	return &session{source: source}, nil
}

type session struct {
	source *Source
	mutex  sync.Mutex
	cancel context.CancelFunc
}

func (session *session) Close() error { return session.Cancel(context.Background()) }

func (session *session) Cancel(context.Context) error {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	if session.cancel != nil {
		session.cancel()
	}
	return nil
}

func (session *session) Query(ctx context.Context, request core.QueryRequest, sink core.ResultSink) (core.QuerySummary, error) {
	if len(request.Params) > 0 {
		return core.QuerySummary{}, errors.New("parameters are not supported on S3 connections: write the values into the statement")
	}
	queryContext, cancel := context.WithCancel(ctx)
	defer cancel()
	session.mutex.Lock()
	session.cancel = cancel
	session.mutex.Unlock()
	statement := request.SQL
	if guard := request.Guard; guard != nil {
		var cancelGuarded context.CancelFunc
		queryContext, cancelGuarded = context.WithTimeout(queryContext, guard.Timeout)
		defer cancelGuarded()
		if guard.Explain {
			// checked before the prefix hides what it starts with
			if _, err := checkReadOnly(statement); err != nil {
				return core.QuerySummary{}, err
			}
			statement = "EXPLAIN " + statement
		}
	}
	summary, err := session.source.engine.query(queryContext, statement, request.RowCap, sink)
	if err != nil && errors.Is(queryContext.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return summary, fmt.Errorf("stopped after %s: read fewer files or columns", request.Guard.Timeout)
	}
	if err != nil && queryContext.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("cancelled: %w", err)
	}
	return summary, err
}
