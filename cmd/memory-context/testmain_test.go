package main

import (
	"os"
	"testing"
)

// TestMain isolates the hook error counter: nothing is written to the
// real ~/.reargentics.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "rg-test-")
	if err != nil {
		os.Exit(1)
	}
	os.Setenv("REARGENTICS_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
