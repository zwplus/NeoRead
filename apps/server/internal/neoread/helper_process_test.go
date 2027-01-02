package neoread

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var piTestNode, piTestNodeErr = exec.LookPath("node")
var buildPiTestWorker func() (string, error)

func TestMain(m *testing.M) {
	if os.Getenv("NEOREAD_CORPUS_TEST_CHILD") == "1" {
		runMissingPageCorpusProcess()
		os.Exit(0)
	}
	var bundleDir string
	if piTestNodeErr == nil {
		// Go-only suites never request a Pi worker and can run without pnpm install.
		// The first test requesting the shared build may have changed its environment.
		baseEnv := os.Environ()
		buildPiTestWorker = sync.OnceValues(func() (string, error) {
			root, err := filepath.Abs("../../../agent")
			if err != nil {
				return "", err
			}
			// Use a private output even when a CLI or Vitest is building concurrently.
			parent, script := filepath.Join(root, "node_modules"), "build.mjs"
			if runtime.GOOS == "windows" {
				// Inline dependencies once per test binary for the many fresh workers.
				parent, script = "", "build-test-worker.mjs"
			}
			bundleDir, err = os.MkdirTemp(parent, ".go-test-agent-")
			if err != nil {
				return "", err
			}
			worker := filepath.Join(bundleDir, "main.mjs")
			args := []string{script, worker}
			build := exec.Command(piTestNode, args...)
			build.Dir = root
			build.Env = baseEnv
			if output, err := build.CombinedOutput(); err != nil {
				return "", fmt.Errorf("build test Pi worker: %w\n%s", err, output)
			}
			return worker, nil
		})
		piRuntimePaths = func() (string, string, error) {
			if worker := os.Getenv("NEOREAD_AGENT"); worker != "" {
				return piTestNode, worker, nil
			}
			worker, err := buildPiTestWorker()
			return piTestNode, worker, err
		}
	}
	// New sessions prepare the default workspace; keep it out of the user's Documents.
	documents, err := os.MkdirTemp("", "neoread-documents-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("NEOREAD_DOCUMENTS_DIRECTORY", documents); err != nil {
		panic(err)
	}
	// Default skill discovery must never inspect the developer's home.
	home, err := os.MkdirTemp("", "neoread-skill-home-")
	if err != nil {
		panic(err)
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(key, home); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	if bundleDir != "" {
		if err := os.RemoveAll(bundleDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	os.RemoveAll(documents)
	os.Exit(code)
}
