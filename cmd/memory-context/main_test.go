package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyLikeClaude(t *testing.T) {
	cases := map[string]string{
		`C:\Users\alice\code\source\acme-docs`: "C--Users-alice-code-source-acme-docs",
		`C:\Users\alice\projects\sim-plant`:    "C--Users-alice-projects-sim-plant",
	}
	for in, want := range cases {
		if got := claudeKey(in); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}

func TestWorktreeResolvesToMainRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	// EvalSymlinks expands the 8.3 short name of the Windows temp, as git does.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(base, "main")
	wt := filepath.Join(base, "wt")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	os.MkdirAll(main, 0o755)
	run(main, "init", "-q")
	run(main, "commit", "-q", "--allow-empty", "-m", "x")
	run(main, "worktree", "add", "-q", wt)
	for _, dir := range []string{main, wt, filepath.Join(main)} {
		if got := projectRoot(dir); !strings.EqualFold(filepath.Clean(got), filepath.Clean(main)) {
			t.Errorf("projectRoot(%s) = %s, want %s", dir, got, main)
		}
	}
	plain := filepath.Join(base, "loose")
	os.MkdirAll(plain, 0o755)
	if got := projectRoot(plain); got != filepath.Clean(plain) {
		t.Errorf("outside git = %s", got)
	}
}

func TestCreatesAndLinksMemory(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "repos", "fresh")
	dir, err := ensureMemory(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("- [x](x.md) — done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// What is written through Claude's path must be in ~/.agents/memory/fresh.
	if _, err := os.Stat(filepath.Join(home, ".agents", "memory", "fresh", "MEMORY.md")); err != nil {
		t.Errorf("did not end up in ~/.agents: %v", err)
	}
	// Second time: same folder, no new one is created.
	again, _ := ensureMemory(home, root)
	if again != dir {
		t.Errorf("second time %s, first %s", again, dir)
	}
	var out struct {
		H struct {
			Ctx string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(render(dir, readIndex(dir))), &out); err != nil || !strings.Contains(out.H.Ctx, "- [x](x.md) — done") {
		t.Errorf("render: %v %q", err, out.H.Ctx)
	}
}

func TestExistingNameUsesTheKey(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".agents", "memory", "fresh"), 0o755)
	if got := memoryName(home, filepath.Join(home, "other", "fresh")); got == "fresh" {
		t.Errorf("collision not resolved: %s", got)
	}
}
