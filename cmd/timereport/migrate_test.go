package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
}

func TestMigrateSplitsAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "data")
	t.Setenv("TIME_HOME", base)
	t.Setenv("REARGENTICS_HOME", filepath.Join(root, "rg"))
	if err := os.MkdirAll(filepath.Join(root, "rg"), 0o777); err != nil {
		t.Fatal(err)
	}
	repo := filepath.ToSlash(filepath.Join(root, "repos"))
	cfg := `{"schema":1,"vault":{"root":"` + filepath.ToSlash(root) + `"},"profiles":{"p":{"main":"p","repos":["` + repo + `/**"]}},"active":["p"]}`
	if err := os.WriteFile(filepath.Join(root, "rg", "config.json"), []byte(cfg), 0o666); err != nil {
		t.Fatal(err)
	}
	inside := jsonEsc(filepath.Join(root, "repos", "x"))
	outside := jsonEsc(filepath.Join(root, "other"))
	events := `{"ts":"2026-10-31T23:59:59.000Z","event":"Stop","cwd":"` + inside + `"}
{"ts":"2026-11-01T00:00:01.000Z","event":"Stop","cwd":"` + inside + `"}
{"ts":"2026-11-01T00:00:01.000Z","event":"Stop","cwd":"` + inside + `"}
{"ts":"2026-11-02T10:00:00.000Z","event":"Stop","cwd":"` + outside + `"}
not json
`
	topics := `{"ts":"2026-11-01T09:00:00.000Z","topic":"T-1","cwd":"` + inside + `"}
`
	ev, tp := filepath.Join(root, "events.jsonl"), filepath.Join(root, "topics.jsonl")
	if err := os.WriteFile(ev, []byte(events), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tp, []byte(topics), 0o666); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ { // the second run adds nothing
		if code := migrate(base, ev, tp); code != 0 {
			t.Fatalf("migrate = %d", code)
		}
		for path, want := range map[string]int{
			filepath.Join(base, "p", "time", "events-2026-10.jsonl"):           1,
			filepath.Join(base, "p", "time", "events-2026-11.jsonl"):           2,
			filepath.Join(base, "_unassigned", "time", "events-2026-11.jsonl"): 1,
			filepath.Join(base, "p", "time", "topics.jsonl"):                   1,
		} {
			if got := countLines(t, path); got != want {
				t.Errorf("run %d: %s has %d lines, wanted %d", i+1, filepath.Base(path), got, want)
			}
		}
	}
}

func jsonEsc(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }
