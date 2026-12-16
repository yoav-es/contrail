package e2e

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Harness for the API tests: run the api binary and wait until it is healthy.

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
