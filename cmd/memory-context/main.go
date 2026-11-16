// Command memory-context gives any agent the project's persistent memory,
// as Claude Code does on its own: on SessionStart it resolves the cwd's
// project, ensures its memory folder and injects the index.
//
// The project is resolved the same way as in Claude: the main repo (for a
// worktree, the one of its common .git) or, outside git, the cwd; the key is
// that path with everything non-alphanumeric replaced by "-". The folder is
// Claude's, ~/.claude/projects/<key>/memory, and points to ~/.agents/memory/<name>:
// if it does not exist it is created in ~/.agents and linked, so the three
// agents read and write the same place.
//
// It reads the hook payload from stdin (session_id, cwd) and prints the
// Claude/Codex contract (hookSpecificOutput.additionalContext); in Antigravity
// it goes through agy-hook. It never fails toward the agent: it exits 0 and,
// on any error, prints nothing.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../memory-context.exe .
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reargentics/internal/hookerr"
	"regexp"
	"strings"
)

const maxIndex = 20000 // a typical index runs around 14 KB; anything larger is not injected whole

func main() {
	defer func() {
		if r := recover(); r != nil {
			hookerr.Record("memory-context", fmt.Errorf("panic: %v", r))
		}
		os.Exit(0)
	}()
	raw, _ := io.ReadAll(os.Stdin)
	var p struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Cwd == "" {
		p.Cwd, _ = os.Getwd()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		hookerr.Record("memory-context", err)
		return
	}
	root := projectRoot(p.Cwd)
	dir, err := ensureMemory(home, root)
	if err != nil {
		hookerr.Record("memory-context", err)
		return
	}
	os.Stdout.WriteString(render(dir, readIndex(dir)))
}

// projectRoot returns the cwd's main repo, or the cwd if it is not git.
func projectRoot(cwd string) string {
	cmd := exec.Command("git", "-C", cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")
	out, err := cmd.Output()
	if err != nil {
		return filepath.Clean(cwd)
	}
	common := filepath.Clean(strings.TrimSpace(string(out)))
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return filepath.Clean(cwd) // bare repo or some other odd form: the cwd
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeKey reproduces the folder name Claude Code uses for a project.
func claudeKey(root string) string {
	return nonAlnum.ReplaceAllString(filepath.FromSlash(root), "-")
}

// ensureMemory returns the project's memory folder and creates it if missing.
func ensureMemory(home, root string) (string, error) {
	link := filepath.Join(home, ".claude", "projects", claudeKey(root), "memory")
	if st, err := os.Stat(link); err == nil && st.IsDir() {
		return link, nil // already exists: linked to ~/.agents or still Claude's own
	}
	target := filepath.Join(home, ".agents", "memory", memoryName(home, root))
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return "", err
	}
	if err := symlinkDir(target, link); err != nil {
		return target, nil // without the link it still serves the other agents
	}
	return link, nil
}

// memoryName uses the repo name; if another project already uses it, the whole key.
func memoryName(home, root string) string {
	name := filepath.Base(root)
	if _, err := os.Stat(filepath.Join(home, ".agents", "memory", name)); err == nil {
		return claudeKey(root)
	}
	return name
}

func readIndex(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "MEMORY.md"))
	if err != nil {
		return ""
	}
	if len(b) > maxIndex {
		b = append(b[:maxIndex], []byte("\n…(index truncated: read the full file)")...)
	}
	return string(b)
}

func render(dir, index string) string {
	var b strings.Builder
	b.WriteString("Persistent memory for this project: " + filepath.ToSlash(dir) + "\n")
	b.WriteString("It is the same folder for Claude Code, Codex and Antigravity. One file per fact with frontmatter (name, description, metadata.type: user | feedback | project | reference) and one line per memory in MEMORY.md. Before creating one, look for an existing one that covers it and update it. Do not store what is already in the code or in git. What a memory says reflects when it was written: verify files, branches or flags before recommending them.\n")
	if strings.TrimSpace(index) == "" {
		b.WriteString("\nNo memories saved yet.\n")
	} else {
		b.WriteString("\nIndex (MEMORY.md); open the memories that apply:\n\n" + index + "\n")
	}
	out, err := json.Marshal(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": "SessionStart", "additionalContext": b.String()},
	})
	if err != nil {
		return ""
	}
	return string(bytes.TrimSpace(out))
}
