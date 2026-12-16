package importer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// maxDownload caps one file (airports.csv is about 12 MB today).
const maxDownload = 512 << 20

// download fetches every source into dataDir, replacing existing files.
// Each file is written to a temp file and renamed at the end, so a failed
// download never leaves a half-written file behind.
func download(ctx context.Context, client *http.Client, dataDir string, sources []Source) error {
	for _, s := range sources {
		if err := downloadOne(ctx, client, filepath.Join(dataDir, filepath.FromSlash(s.Path)), s.URL); err != nil {
			return &FileError{Source: s.Path, Err: err}
		}
	}
	return nil
}

func downloadOne(ctx context.Context, client *http.Client, dest, url string) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "contrail-importer")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %s", url, resp.Status)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".download-*")
	if err != nil {
		return err
	}
	// On any failure below, remove the temp file. The named result err lets
	// this deferred function see how the function ended.
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	// io.Copy streams: the body goes to disk in 32 KB chunks, never fully
	// into memory. LimitReader guards against a runaway response.
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	if n > maxDownload {
		return fmt.Errorf("download %s: larger than %d bytes", url, maxDownload)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

// checksums returns the hex SHA-256 of every source file, keyed by path.
// A missing file is an error that wraps fs.ErrNotExist.
func checksums(dataDir string, sources []Source) (map[string]string, error) {
	sums := make(map[string]string, len(sources))
	for _, s := range sources {
		sum, err := fileSHA256(filepath.Join(dataDir, filepath.FromSlash(s.Path)))
		if err != nil {
			return nil, &FileError{Source: s.Path, Err: err}
		}
		sums[s.Path] = sum
	}
	return sums, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	// sha256.New() is an io.Writer, so io.Copy can stream the file into it.
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// openSource opens a source file for parsing.
func openSource(dataDir, path string) (*os.File, error) {
	f, err := os.Open(filepath.Join(dataDir, filepath.FromSlash(path)))
	if err != nil {
		return nil, &FileError{Source: path, Err: err}
	}
	return f, nil
}

// errMissingSources is returned when Options.Sources lacks a required path.
var errMissingSources = errors.New("sources list is missing a required path")
