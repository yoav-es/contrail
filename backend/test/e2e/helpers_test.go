package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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

// str renders a nullable string for failure messages.
func str(p *string) string {
	if p == nil {
		return "<null>"
	}
	return *p
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
