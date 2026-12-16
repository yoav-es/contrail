package e2e

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// backendRoot is the module root, relative to this package's directory
// (go test runs each package in its own source directory).
const backendRoot = "../.."

// binaries maps a command name ("api", "importer", "poller") to the built binary path,
// or records why it could not be built.
var binaries = map[string]*binary{}

type binary struct {
	path string
	err  error
}

// TestMain builds the real binaries once, before any test runs. A build
// failure is recorded, not fatal: tests that need the missing binary fail
// with a clear message, the others still run.
func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}

	dir, err := os.MkdirTemp("", "contrail-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: temp dir:", err)
		os.Exit(1)
	}
	for _, name := range []string{"api", "importer", "poller"} {
		binaries[name] = build(dir, name)
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func build(dir, name string) *binary {
	src := filepath.Join(backendRoot, "cmd", name)
	if _, err := os.Stat(src); err != nil {
		return &binary{err: fmt.Errorf("cmd/%s not found: implementation not merged yet", name)}
	}
	out := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./cmd/"+name)
	cmd.Dir = backendRoot
	if msg, err := cmd.CombinedOutput(); err != nil {
		return &binary{err: fmt.Errorf("go build ./cmd/%s failed: %v\n%s", name, err, msg)}
	}
	return &binary{path: out}
}

// requireBinary returns the path of a built binary or fails the test.
func requireBinary(t testing.TB, name string) string {
	t.Helper()
	b, ok := binaries[name]
	if !ok {
		t.Fatalf("binary %q was not built (is TestMain running?)", name)
	}
	if b.err != nil {
		t.Fatal(b.err)
	}
	return b.path
}
