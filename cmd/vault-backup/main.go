// Command vault-backup commits every change in the vault repo and pushes it
// to its remote, so the notes survive the machine. It runs daily from the
// task scheduler and by hand after an important event.
//
// Usage:
//
//	vault-backup [--repo <path>] [-m "<message>"] [--no-push]
//
// The repo defaults to the vault root of ~/.reargentics/config.json. Without
// -m the commit is "backup: <YYYY-MM-DD HH:MM>". With nothing to commit it
// still pushes, so a backup whose push failed goes out on the next run. Each
// run appends one line to <data>/vault-backup/log.jsonl.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reargentics/internal/config"
	"strings"
	"time"
)

type entry struct {
	TS        string `json:"ts"`
	Repo      string `json:"repo"`
	Committed bool   `json:"committed"`
	Files     int    `json:"files"`
	Pushed    bool   `json:"pushed"`
	Error     string `json:"error,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("vault-backup", flag.ContinueOnError)
	repo := fs.String("repo", "", "vault repo (default: vault root of config.json)")
	msg := fs.String("m", "", "commit message")
	noPush := fs.Bool("no-push", false, "commit only")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, cfgErr := config.Load()
	if *repo == "" {
		if cfgErr != nil {
			fmt.Fprintln(os.Stderr, "vault-backup:", cfgErr)
			return 1
		}
		*repo = cfg.Expand(cfg.Vault.Root)
	}

	now := time.Now()
	e := backup(*repo, *msg, !*noPush, now)
	if cfgErr == nil {
		record(filepath.Join(cfg.DataDir(), "vault-backup", "log.jsonl"), e)
	}
	if e.Error != "" {
		fmt.Fprintln(os.Stderr, "vault-backup:", e.Error)
		return 1
	}
	switch {
	case e.Committed && e.Pushed:
		fmt.Printf("%d files committed and pushed\n", e.Files)
	case e.Committed:
		fmt.Printf("%d files committed\n", e.Files)
	case e.Pushed:
		fmt.Println("no changes; remote up to date")
	default:
		fmt.Println("no changes")
	}
	return 0
}

func backup(repo, msg string, push bool, now time.Time) entry {
	e := entry{TS: now.Format(time.RFC3339), Repo: repo}
	if _, err := git(repo, "add", "-A"); err != nil {
		e.Error = err.Error()
		return e
	}
	staged, err := git(repo, "diff", "--cached", "--name-only")
	if err != nil {
		e.Error = err.Error()
		return e
	}
	if staged != "" {
		e.Files = len(strings.Split(staged, "\n"))
		if msg == "" {
			msg = "backup: " + now.Format("2006-01-02 15:04")
		}
		if _, err := git(repo, "commit", "-q", "-m", msg); err != nil {
			e.Error = err.Error()
			return e
		}
		e.Committed = true
	}
	if push {
		if _, err := git(repo, "push", "-q", "origin", "HEAD"); err != nil {
			e.Error = err.Error()
			return e
		}
		e.Pushed = true
	}
	return e
}

func git(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && s != "" {
			return s, fmt.Errorf("git %s: %s", args[0], s)
		}
		return s, fmt.Errorf("git %s: %w", args[0], err)
	}
	return s, nil
}

func record(path string, e entry) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(e)
	f.Write(append(b, '\n'))
}
