package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func setup(t *testing.T) (repo, remote string) {
	t.Helper()
	dir := t.TempDir()
	remote = filepath.Join(dir, "remote.git")
	repo = filepath.Join(dir, "vault")
	mustGit(t, dir, "init", "-q", "--bare", remote)
	mustGit(t, dir, "init", "-q", repo)
	mustGit(t, repo, "config", "user.name", "test")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "remote", "add", "origin", remote)
	return repo, remote
}

func mustGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := git(repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCommitsAndPushesChanges(t *testing.T) {
	repo, remote := setup(t)
	write(t, filepath.Join(repo, "a.md"), "a")
	write(t, filepath.Join(repo, "b", "c.md"), "c")
	now := time.Date(2026, 12, 9, 19, 0, 0, 0, time.Local)

	e := backup(repo, "", true, now)

	if e.Error != "" || !e.Committed || !e.Pushed || e.Files != 2 {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if got := mustGit(t, remote, "log", "-1", "--format=%s"); got != "backup: 2026-12-09 19:00" {
		t.Fatalf("remote head message = %q", got)
	}
}

func TestNoChangesStillPushesPendingCommits(t *testing.T) {
	repo, remote := setup(t)
	write(t, filepath.Join(repo, "a.md"), "a")
	if e := backup(repo, "first", false, time.Now()); !e.Committed || e.Pushed {
		t.Fatalf("unexpected entry: %+v", e)
	}

	e := backup(repo, "", true, time.Now())

	if e.Error != "" || e.Committed || !e.Pushed {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if got := mustGit(t, remote, "log", "-1", "--format=%s"); got != "first" {
		t.Fatalf("remote head message = %q", got)
	}
}

func TestPushFailureIsReported(t *testing.T) {
	repo, _ := setup(t)
	mustGit(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	write(t, filepath.Join(repo, "a.md"), "a")

	e := backup(repo, "", true, time.Now())

	if !e.Committed || e.Pushed || e.Error == "" {
		t.Fatalf("unexpected entry: %+v", e)
	}
}
