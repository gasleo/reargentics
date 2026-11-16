package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type codexLine struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Reasoning  int64 `json:"reasoning_output_tokens"`
}

// readCodex walks ~/.codex/sessions. Each rollout is a session; subagents
// are rollouts of their own with parent_thread_id in session_meta.
func readCodex(root string) []*Task {
	var tasks []*Task
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		if t := parseCodex(p); t != nil && len(t.Calls) > 0 {
			tasks = append(tasks, t)
		}
		return nil
	})
	return tasks
}

func parseCodex(path string) *Task {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	t := &Task{Agent: "codex"}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var model, effort string
	var prev codexUsage
	for sc.Scan() {
		var l codexLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		json.Unmarshal(l.Payload, &head)
		switch {
		case l.Type == "session_meta":
			var m struct {
				ID     string `json:"id"`
				Cwd    string `json:"cwd"`
				Parent string `json:"parent_thread_id"`
				Path   string `json:"agent_path"`
			}
			json.Unmarshal(l.Payload, &m)
			if t.ID == "" {
				t.ID, t.Cwd, t.Parent = m.ID, m.Cwd, m.Parent
				if m.Parent != "" {
					t.AgentType = "codex:" + filepath.Base(m.Path)
				}
			}
		case l.Type == "turn_context":
			var c struct {
				Model  string `json:"model"`
				Effort string `json:"effort"`
			}
			json.Unmarshal(l.Payload, &c)
			model, effort = c.Model, c.Effort
		case head.Type == "message" && t.Desc == "":
			var m struct {
				Role    string `json:"role"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			json.Unmarshal(l.Payload, &m)
			if m.Role != "user" {
				continue
			}
			for _, c := range m.Content {
				if isTaskPrompt(c.Text) {
					t.Desc = strings.TrimSpace(c.Text)
					break
				}
			}
		case head.Type == "token_count":
			var tc struct {
				Info *struct {
					Total codexUsage `json:"total_token_usage"`
				} `json:"info"`
			}
			json.Unmarshal(l.Payload, &tc)
			if tc.Info == nil {
				continue
			}
			// total_token_usage is cumulative and the event repeats: the
			// delta is taken and attributed to the model current in that turn.
			cur := tc.Info.Total
			d := codexUsage{cur.Input - prev.Input, cur.Cached - prev.Cached, cur.CacheWrite - prev.CacheWrite,
				cur.Output - prev.Output, cur.Reasoning - prev.Reasoning}
			if d.Input <= 0 && d.Output <= 0 {
				continue
			}
			prev = cur
			// In Codex input_tokens includes what was read from and written to cache.
			t.Calls = append(t.Calls, Call{Model: model, Effort: effort, TS: l.Timestamp,
				In: d.Input - d.Cached - d.CacheWrite, CacheRead: d.Cached, CacheWrite: d.CacheWrite,
				Out: d.Output, Reasoning: d.Reasoning})
		}
	}
	return t
}
