// Package parquetscan reads Parquet files from a remote store as tables of the SQL engine, fetching only the bytes a query needs.
package parquetscan

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
)

// Store reads byte ranges of files (S3, or a local folder in tests).
type Store interface {
	ReadRange(ctx context.Context, key string, offset, length int64) ([]byte, error)
}

// Stats counts what scans did, for the user and for tests.
type Stats struct {
	Requests, Bytes, Files, FilesSkipped, RowGroups, RowGroupsSkipped atomic.Int64
}

const (
	// previewFetch and scanFetch are a column's first request; later ones double up to maxFetch.
	previewFetch = 128 << 10
	scanFetch    = 1 << 20
	maxFetch     = 8 << 20
	// mergeGap and mergeLimit: column chunks this close are fetched in one request, up to this size.
	mergeGap      = 256 << 10
	mergeLimit    = 8 << 20
	fetchParallel = 16
)

type buffer struct {
	offset int64
	data   []byte
}

func (held buffer) covers(offset int64) bool {
	return offset >= held.offset && offset < held.offset+int64(len(held.data))
}

// span is a byte range that is read front to back (a column chunk): requests grow as the read goes on.
type span struct {
	start, end int64
	next       int64
	buffers    [2]buffer
	turn       int
}

// rangeReader is one file for one row group read: reads inside a known span are served from few large requests.
type rangeReader struct {
	ctx   context.Context
	store Store
	key   string
	size  int64
	stats *Stats
	first int64
	mutex sync.Mutex
	spans []*span
}

func (reader *rangeReader) addSpan(start, end int64) *span {
	added := &span{start: start, end: max(min(end, reader.size), start), next: reader.first}
	reader.spans = append(reader.spans, added)
	return added
}

// DirStore reads files of a local folder.
type DirStore struct{ Root string }

func (store DirStore) ReadRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	file, err := os.Open(filepath.Join(store.Root, filepath.FromSlash(key)))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data := make([]byte, length)
	read, err := file.ReadAt(data, offset)
	if err != nil && !(err == io.EOF && int64(read) == length) {
		return data[:read], err
	}
	return data, nil
}

func (reader *rangeReader) fetch(offset, length int64) ([]byte, error) {
	if reader.stats != nil {
		reader.stats.Requests.Add(1)
		reader.stats.Bytes.Add(length)
	}
	data, err := reader.store.ReadRange(reader.ctx, reader.key, offset, length)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", reader.key, err)
	}
	if int64(len(data)) != length {
		return nil, fmt.Errorf("reading %s: got %d bytes instead of %d (did the file change?)", reader.key, len(data), length)
	}
	return data, nil
}

// prefetch gets the start of every span at once: one request per group of neighbours when they are small.
func (reader *rangeReader) prefetch(spans []*span) error {
	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(left, right int) bool { return spans[left].start < spans[right].start })
	type request struct {
		offset, length int64
		spans          []*span
	}
	var requests []request
	whole := true
	for _, current := range spans {
		if current.end == current.start {
			continue
		}
		last := len(requests) - 1
		if last >= 0 && current.start-(requests[last].offset+requests[last].length) <= mergeGap && current.end-requests[last].offset <= mergeLimit {
			requests[last].length = max(requests[last].length, current.end-requests[last].offset)
			requests[last].spans = append(requests[last].spans, current)
			continue
		}
		whole = whole && current.end-current.start <= mergeLimit
		requests = append(requests, request{current.start, current.end - current.start, []*span{current}})
	}
	if !whole || reader.first == previewFetch && len(requests) > 0 && requests[0].length > 2*previewFetch*int64(len(requests[0].spans)) {
		// too big to take whole: only the start of each column
		requests = requests[:0]
		for _, current := range spans {
			requests = append(requests, request{current.start, min(reader.first, current.end-current.start), []*span{current}})
		}
	}
	errors := make([]error, len(requests))
	var group sync.WaitGroup
	slots := make(chan struct{}, fetchParallel)
	for index, wanted := range requests {
		group.Add(1)
		slots <- struct{}{}
		go func() {
			defer group.Done()
			defer func() { <-slots }()
			data, err := reader.fetch(wanted.offset, wanted.length)
			if err != nil {
				errors[index] = err
				return
			}
			for _, current := range wanted.spans {
				from := current.start - wanted.offset
				to := min(current.end-wanted.offset, int64(len(data)))
				current.buffers[0] = buffer{current.start, data[from:to]}
				current.next = min(2*reader.first, maxFetch)
			}
		}()
	}
	group.Wait()
	for _, err := range errors {
		if err != nil {
			return err
		}
	}
	return nil
}

func (reader *rangeReader) ReadAt(target []byte, offset int64) (int, error) {
	if offset >= reader.size {
		return 0, io.EOF
	}
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	want := int(min(int64(len(target)), reader.size-offset))
	var within *span
	for _, current := range reader.spans {
		if offset >= current.start && offset < current.end {
			within = current
			break
		}
	}
	done := 0
	for done < want {
		at := offset + int64(done)
		if within == nil || at >= within.end {
			data, err := reader.fetch(at, int64(want-done))
			if err != nil {
				return done, err
			}
			done += copy(target[done:want], data)
			break
		}
		held := -1
		for index := range within.buffers {
			if within.buffers[index].covers(at) {
				held = index
			}
		}
		if held < 0 {
			length := min(max(within.next, int64(want-done)), within.end-at)
			data, err := reader.fetch(at, length)
			if err != nil {
				return done, err
			}
			within.turn = 1 - within.turn
			held = within.turn
			within.buffers[held] = buffer{at, data}
			within.next = min(2*within.next, maxFetch)
		}
		done += copy(target[done:want], within.buffers[held].data[at-within.buffers[held].offset:])
	}
	if done < len(target) {
		return done, io.EOF
	}
	return done, nil
}
