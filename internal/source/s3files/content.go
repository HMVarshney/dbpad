package s3files

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/klauspost/compress/zstd"

	"dbpad/internal/core"
)

const (
	// maxTextBytes is how much of a text file a preview fetches, and how much text it shows of a compressed one.
	maxTextBytes = 1 << 20
	// maxImageBytes is the largest image shown: it is sent whole.
	maxImageBytes = 20 << 20
	// maxZstdWindow bounds what a .zst file can make the decoder allocate.
	maxZstdWindow = 32 << 20
)

var errNotText = errors.New("this is not a text file")

// ReadFile returns a whole image, or the start of any other file as text. The path is one key, never a pattern.
func (source *Source) ReadFile(ctx context.Context, filePath string) (core.FileContent, error) {
	if filePath == "" || strings.HasSuffix(filePath, "/") {
		return core.FileContent{}, errors.New("name a file, not a folder")
	}
	key := source.prefix + filePath
	if !source.allows(source.bucket, key) {
		return core.FileContent{}, errOutsideFolder
	}
	head, err := source.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &source.bucket, Key: &key})
	if err != nil {
		// a HEAD has no body, so a missing file looks like a missing bucket
		var apiError smithy.APIError
		if errors.As(err, &apiError) && apiError.ErrorCode() == "NotFound" {
			return core.FileContent{}, errors.New("the file does not exist (anymore)")
		}
		return core.FileContent{}, source.explain(err)
	}
	if head.StorageClass == types.StorageClassGlacier || head.StorageClass == types.StorageClassDeepArchive {
		return core.FileContent{}, errors.New(archivedMessage)
	}
	content := core.FileContent{Path: filePath, Kind: core.ContentText}
	if head.ContentLength != nil {
		content.Size = *head.ContentLength
	}
	kind := kindOf(filePath)

	if kind.view == core.FileViewImage {
		if content.Size > maxImageBytes {
			return core.FileContent{}, fmt.Errorf("the image is %.1f MB: images over %d MB are not shown", float64(content.Size)/(1<<20), maxImageBytes>>20)
		}
		data, err := source.objectStart(ctx, key, content.Size)
		if err != nil {
			return core.FileContent{}, err
		}
		content.Kind, content.Mime = core.ContentImage, imageTypes[strings.ToLower(path.Ext(filePath))]
		content.Base64 = base64.StdEncoding.EncodeToString(data)
		return content, nil
	}

	data, err := source.objectStart(ctx, key, min(content.Size, maxTextBytes))
	if err != nil {
		return core.FileContent{}, err
	}
	content.Truncated = content.Size > int64(len(data))
	if kind.compressed && len(data) > 0 {
		data, content.Truncated, err = decompress(filePath, data, content.Truncated)
		if err != nil {
			return core.FileContent{}, err
		}
	}
	text, err := decodeText(data, content.Truncated)
	if err != nil {
		return core.FileContent{}, err
	}
	content.Text = &text
	return content, nil
}

// objectStart reads the first length bytes of an object; S3 refuses a range of an empty one, so 0 asks for nothing.
func (source *Source) objectStart(ctx context.Context, key string, length int64) ([]byte, error) {
	if length == 0 {
		return nil, nil
	}
	return bucketStore{source: source, bucket: source.bucket}.ReadRange(ctx, key, 0, length)
}

// decompress unpacks the start of a .gz or .zst file, up to maxTextBytes. cutShort: data is not the whole file, so
// running out of it is expected; in a whole file it means the file is damaged.
func decompress(filePath string, data []byte, cutShort bool) (unpacked []byte, truncated bool, err error) {
	var reader io.Reader
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		reader, err = gzip.NewReader(bytes.NewReader(data))
	} else {
		var decoder *zstd.Decoder
		if decoder, err = zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxZstdWindow)); err == nil {
			defer decoder.Close()
			reader = decoder
		}
	}
	if err == nil {
		// one byte past the cap tells whether there was more
		unpacked, err = io.ReadAll(io.LimitReader(reader, maxTextBytes+1))
	}
	if len(unpacked) > maxTextBytes {
		return unpacked[:maxTextBytes], true, nil
	}
	if err != nil && !(cutShort && errors.Is(err, io.ErrUnexpectedEOF)) {
		return nil, false, fmt.Errorf("the file could not be decompressed: %w", err)
	}
	return unpacked, cutShort, nil
}

// decodeText reads bytes as UTF-16 (by its mark), UTF-8 or else Latin-1. truncated: the end may be half a character.
func decodeText(data []byte, truncated bool) (string, error) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	}
	if order != nil {
		units := make([]uint16, len(data)/2-1)
		for index := range units {
			units[index] = order.Uint16(data[2+2*index:])
		}
		// the first half of a pair whose second was cut off
		if count := len(units); truncated && count > 0 && units[count-1] >= 0xd800 && units[count-1] < 0xdc00 {
			units = units[:count-1]
		}
		return string(utf16.Decode(units)), nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", errNotText
	}
	if truncated {
		// drop a last character the cap cut in half
		for start := len(data) - 1; start >= 0 && start >= len(data)-utf8.UTFMax; start-- {
			if utf8.RuneStart(data[start]) {
				if !utf8.FullRune(data[start:]) {
					data = data[:start]
				}
				break
			}
		}
	}
	if utf8.Valid(data) {
		return string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})), nil
	}
	runes := make([]rune, len(data)) // Latin-1: every byte is the character of its number
	for index, value := range data {
		runes[index] = rune(value)
	}
	return string(runes), nil
}
