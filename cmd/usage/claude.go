package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type claudeLine struct {
	Type      string    `json:"type"`
	IsMeta    bool      `json:"isMeta"`
	Timestamp time.Time `json:"timestamp"`
	Cwd       string    `json:"cwd"`
	Message   struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input      int64 `json:"input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			Output     int64 `json:"output_tokens"`
			Detail     struct {
				Thinking int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	} `json:"message"`
}

// readClaude walks ~/.claude/projects. Each .jsonl is a session; those under
// <session>/subagents/ are subagents and carry type and description in .meta.json.
func readClaude(root string) []*Task {
	var tasks []*Task
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		t := &Task{Agent: "claude", ID: strings.TrimSuffix(filepath.Base(p), ".jsonl")}
		if filepath.Base(filepath.Dir(p)) == "subagents" {
			t.Parent = filepath.Base(filepath.Dir(filepath.Dir(p)))
			var meta struct {
				AgentType   string `json:"agentType"`
				Description string `json:"description"`
			}
			if b, err := os.ReadFile(strings.TrimSuffix(p, ".jsonl") + ".meta.json"); err == nil {
				json.Unmarshal(b, &meta)
			}
			t.AgentType, t.Desc = meta.AgentType, meta.Description
		}
		parseClaude(p, t)
		if len(t.Calls) > 0 {
			tasks = append(tasks, t)
		}
		return nil
	})
	return tasks
}

func parseClaude(path string, t *Task) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	// Claude Code writes one line per content block, all with the same
	// usage: it is counted once per message id.
	seen := map[string]bool{}
	for sc.Scan() {
		var l claudeLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if t.Cwd == "" && l.Cwd != "" {
			t.Cwd = l.Cwd
		}
		switch l.Type {
		case "user":
			if t.Desc == "" && !l.IsMeta {
				t.Desc = promptText(l.Message.Content)
			}
		case "assistant":
			u := l.Message.Usage
			if u == nil || l.Message.Model == "" || l.Message.Model == "<synthetic>" || seen[l.Message.ID] {
				continue
			}
			seen[l.Message.ID] = true
			t.Calls = append(t.Calls, Call{
				Model: l.Message.Model, TS: l.Timestamp,
				In: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
				Out: u.Output, Reasoning: u.Detail.Thinking,
			})
		}
	}
}

// promptText extracts the text the user wrote, skipping what the harness
// injects (commands, reminders, tool outputs).
func promptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var blocks []struct{ Type, Text string }
		if json.Unmarshal(raw, &blocks) != nil {
			return ""
		}
		for _, b := range blocks {
			if b.Type == "text" {
				s = b.Text
				break
			}
		}
	}
	if !isTaskPrompt(s) {
		return ""
	}
	return strings.TrimSpace(s)
}

// isTaskPrompt discards what does not describe the task: text injected by the
// harness, resumptions and short replies such as "OK" in resumed sessions.
func isTaskPrompt(s string) bool {
	s = strings.TrimSpace(s)
	for _, p := range []string{"<", "Caveat:", "[Request interrupted", "[auto-continue]", "# AGENTS.md"} {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	return utf8.RuneCountInString(s) >= 15
}
