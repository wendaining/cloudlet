package siteartifact

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// ReadIndex verifies the immutable archive before reading a single page.
// No other entry is extracted or passed to a local executor.
func ReadIndex(reader io.Reader, expectedDigest string) ([]byte, error) {
	return readIndex(reader, expectedDigest, true)
}

// ReadHomepage returns only the root page of a verified site archive. An
// archived acceptance check can refer to a site containing other assets.
func ReadHomepage(reader io.Reader, expectedDigest string) ([]byte, error) {
	return readIndex(reader, expectedDigest, false)
}

func readIndex(reader io.Reader, expectedDigest string, singleFile bool) ([]byte, error) {
	const maxArchive = 64 << 20
	const maxPage = 2 << 20
	data, err := io.ReadAll(io.LimitReader(reader, maxArchive+1))
	if err != nil {
		return nil, fmt.Errorf("read site archive: %w", err)
	}
	if len(data) > maxArchive || fmt.Sprintf("%x", sha256.Sum256(data)) != expectedDigest {
		return nil, errors.New("site archive digest mismatch")
	}
	files, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open ZIP: %w", err)
	}
	if singleFile && len(files.File) != 1 {
		return nil, errors.New("a single regular index.html is required")
	}
	var index *zip.File
	for _, entry := range files.File {
		if entry.Name != "index.html" {
			continue
		}
		if index != nil || !entry.Mode().IsRegular() {
			return nil, errors.New("expected one regular index.html")
		}
		index = entry
	}
	if index == nil {
		return nil, errors.New("missing index.html")
	}
	f, err := index.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	page, err := io.ReadAll(io.LimitReader(f, maxPage+1))
	if err != nil {
		return nil, fmt.Errorf("read index.html: %w", err)
	}
	if len(page) == 0 || len(page) > maxPage || !utf8.Valid(page) {
		return nil, errors.New("index.html must be nonempty UTF-8 up to 2 MiB")
	}
	return page, nil
}
