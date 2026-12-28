// Package memorustest starts a disposable loopback server for integration tests.
package memorustest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A starter owns one temporary store across multiple server configurations.
// Stop each process before launching the next one on the same database.
func Starter(t *testing.T, key string) func(run, extra string) (string, func()) {
	t.Helper()
	binary := os.Getenv("TALLY_TEST_MEMORUS_SERVER")
	if binary == "" {
		t.Skip("set TALLY_TEST_MEMORUS_SERVER to the absolute server path")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")

	return func(run, extra string) (string, func()) {
		t.Helper()
		if err := os.WriteFile(cfg, []byte(`[memory.vector_store]
provider="sqlite"
path="./memories.db"
[memory.history]
enabled=true
db_path="./history.db"
[memory.lexical]
enabled=true
`+extra), 0600); err != nil {
			t.Fatal(err)
		}
		portFile := filepath.Join(dir, run+".port")
		cmd := exec.Command(binary, "serve", "--bind", "127.0.0.1", "--port", "0", "--port-file", portFile, "--config", cfg)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "MEMORUS_API_KEY="+key)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}
		t.Cleanup(stop)
		var port int
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			raw, _ := os.ReadFile(portFile)
			port, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			if port > 0 {
				break
			}
		}
		if port <= 0 {
			t.Fatal("server did not publish a port")
		}
		return fmt.Sprintf("http://127.0.0.1:%d/api/v1", port), stop
	}
}
