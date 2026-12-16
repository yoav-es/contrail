package importer

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// serveTestdata serves testdata/base over HTTP and returns sources pointing at it.
func serveTestdata(t *testing.T) []Source {
	t.Helper()
	srv := httptest.NewServer(http.FileServer(http.Dir("testdata/base")))
	t.Cleanup(srv.Close)
	var sources []Source
	for _, s := range DefaultSources() {
		sources = append(sources, Source{Path: s.Path, URL: srv.URL + "/" + s.Path})
	}
	return sources
}

func TestDownloadReplacesFiles(t *testing.T) {
	dir := t.TempDir()
	sources := serveTestdata(t)

	// A stale file must be overwritten.
	stale := filepath.Join(dir, "openflights", "routes.dat")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := download(context.Background(), http.DefaultClient, dir, sources); err != nil {
		t.Fatalf("download: %v", err)
	}
	got, err := checksums(dir, sources)
	if err != nil {
		t.Fatal(err)
	}
	want, err := checksums("testdata/base", sources)
	if err != nil {
		t.Fatal(err)
	}
	for path, sum := range want {
		if got[path] != sum {
			t.Errorf("%s: checksum %s, want %s", path, got[path], sum)
		}
	}
}

func TestDownloadHTTPErrorKeepsOldFile(t *testing.T) {
	dir := t.TempDir()
	sources := serveTestdata(t)
	sources[0].URL += ".missing" // 404

	old := filepath.Join(dir, filepath.FromSlash(sources[0].Path))
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := download(context.Background(), http.DefaultClient, dir, sources)
	var fe *FileError
	if !errors.As(err, &fe) || fe.Source != sources[0].Path {
		t.Fatalf("want *FileError for %s, got %v", sources[0].Path, err)
	}
	if b, _ := os.ReadFile(old); string(b) != "old" {
		t.Errorf("old file was clobbered: %q", b)
	}
	entries, _ := os.ReadDir(filepath.Dir(old))
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestChecksumsMissingFile(t *testing.T) {
	_, err := checksums(t.TempDir(), DefaultSources())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("want fs.ErrNotExist, got %v", err)
	}
}

// Run with -offline and a missing file fails before touching the database,
// so a nil pool is fine here.
func TestRunOfflineMissingFile(t *testing.T) {
	_, err := Run(context.Background(), nil, Options{DataDir: t.TempDir(), Offline: true})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("want fs.ErrNotExist, got %v", err)
	}
}

func TestRunRejectsIncompleteSources(t *testing.T) {
	_, err := Run(context.Background(), nil, Options{Offline: true, Sources: DefaultSources()[:2]})
	if !errors.Is(err, errMissingSources) {
		t.Fatalf("want errMissingSources, got %v", err)
	}
}
