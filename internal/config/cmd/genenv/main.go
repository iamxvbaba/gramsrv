// Command genenv writes .env.example from the Config Registry. It is invoked by
//
//	go generate ./internal/config
//
// and its output MUST be committed. The registry test fails when the committed
// file drifts from this output (CFG-006).
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"telesrv/internal/config"
)

func main() {
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "genenv:", err)
		os.Exit(1)
	}
	out := config.GenerateEnvExample()
	path := filepath.Join(root, ".env.example")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "genenv:", err)
		os.Exit(1)
	}
	fmt.Printf("genenv: wrote %s (%d bytes)\n", path, len(out))
}

// repoRoot walks up from the working directory until it finds go.mod.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above the working directory")
		}
		dir = parent
	}
}
