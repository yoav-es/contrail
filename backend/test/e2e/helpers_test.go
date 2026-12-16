package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yoav-es/contrail/backend/internal/testdb"
)

// startDB starts a migrated PostGIS and returns its pool and connection
// string. testdb has no connection-string accessor, so the string is taken
// from the pool's config (it is the one testdb parsed).
func startDB(t *testing.T, opts ...testdb.Option) (*pgxpool.Pool, string) {
	t.Helper()
	pool := testdb.Start(t, opts...)
	return pool, pool.Config().ConnString()
}

// freeAddr returns a 127.0.0.1 address with a port that was free a moment ago.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("free port: %v", err)
	}
	return addr
}

// syncBuffer is a bytes.Buffer safe for a child process writing while a test
// reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startAPI runs the api binary against dsn and waits until /api/v1/healthz
// answers 200. The process is killed when the test ends; its output is
// logged if the test failed.
func startAPI(t *testing.T, dsn string) string {
	t.Helper()
	bin := requireBinary(t, "api")
	addr := freeAddr(t)

	var out syncBuffer
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"HTTP_ADDR="+addr,
		"LOG_LEVEL=warn",
	)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start api: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case err := <-exited:
			_ = err // killed on purpose; the exit status is expected to be non-zero
		case <-time.After(10 * time.Second):
			t.Errorf("api process did not exit after kill")
		}
		if t.Failed() {
			t.Logf("api output:\n%s", out.String())
		}
	})

	base := "http://" + addr
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case err := <-exited:
			t.Fatalf("api exited before becoming healthy: %v\n%s", err, out.String())
		default:
		}
		resp, err := client.Get(base + "/api/v1/healthz")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("api not healthy within 30s (last error: %v)\n%s", err, out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// runResult is what an operator sees from one importer run.
type runResult struct {
	code   int
	stdout string
	stderr string
}

func (r runResult) String() string {
	return fmt.Sprintf("exit=%d\n--- stdout ---\n%s\n--- stderr ---\n%s", r.code, r.stdout, r.stderr)
}

// runImporter runs the importer binary with the given env and args and waits
// (at most 3 minutes) for it to exit.
func runImporter(t *testing.T, env []string, args ...string) runResult {
	t.Helper()
	bin := requireBinary(t, "importer")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := runResult{stdout: stdout.String(), stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.code = exitErr.ExitCode()
	default:
		t.Fatalf("run importer: %v\n%s", err, res)
	}
	if ctx.Err() != nil {
		t.Fatalf("importer did not finish within 3 minutes\n%s", res)
	}
	return res
}

// copyDir copies the testdata case src into a fresh temp dir and returns it,
// so tests can change files without touching the repository.
func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}
	return dst
}
