// Package transcript reads how much a session has used so far from its
// transcript: model calls and the context of the last one. The step budget
// hook needs it on every tool call, so it is a plain pass over the file with
// no per-model accounting (that is `usage`'s job).
//
// It reads Claude Code transcripts and Codex rollouts, told apart by content.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// Usage of a session so far, read from its transcript.
type Usage struct {
	Calls   int // model calls
	Context int // context of the last call: input + cache read + cache write
}

// Read reads a Claude Code transcript or a Codex rollout (detected by content) and returns its usage.
func Read(path string) (Usage, error) {
	f, err := os.Open(path)
	if err != nil {
		return Usage{}, err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 1<<20)
	var claude claudeState
	var codex codexState
	isCodex := false
	for {
		// ReadBytes has no line limit, unlike bufio.Scanner.
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var l struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
				Message *struct {
					ID    string `json:"id"`
					Model string `json:"model"`
					Usage *struct {
						Input      int `json:"input_tokens"`
						CacheRead  int `json:"cache_read_input_tokens"`
						CacheWrite int `json:"cache_creation_input_tokens"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &l) == nil {
				switch l.Type {
				case "session_meta":
					isCodex = true
				case "assistant":
					if m := l.Message; m != nil && m.Usage != nil {
						claude.add(m.ID, m.Model, m.Usage.Input+m.Usage.CacheRead+m.Usage.CacheWrite)
					}
				case "event_msg":
					if codex.add(l.Payload) {
						isCodex = true
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Usage{}, err
		}
	}
	if isCodex {
		return Usage{Calls: codex.calls, Context: codex.context}, nil
	}
	return Usage{Calls: claude.calls, Context: claude.context}, nil
}

type claudeState struct {
	seen           map[string]bool
	calls, context int
}

// add counts a call once per message id: Claude Code writes one line per
// content block, all with the same usage.
func (s *claudeState) add(id, model string, context int) {
	if model == "" || model == "<synthetic>" || s.seen[id] {
		return
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[id] = true
	s.calls++
	s.context = context
}

type codexState struct {
	prevIn, prevOut int
	calls, context  int
}

// add reports whether the payload was a token_count. total_token_usage is
// cumulative and the event repeats: a call is one that moved it.
func (s *codexState) add(raw json.RawMessage) bool {
	var p struct {
		Type string `json:"type"`
		Info *struct {
			Total struct {
				Input  int `json:"input_tokens"`
				Output int `json:"output_tokens"`
			} `json:"total_token_usage"`
		} `json:"info"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Type != "token_count" {
		return false
	}
	if p.Info == nil {
		return true
	}
	dIn, dOut := p.Info.Total.Input-s.prevIn, p.Info.Total.Output-s.prevOut
	if dIn <= 0 && dOut <= 0 {
		return true
	}
	s.prevIn, s.prevOut = p.Info.Total.Input, p.Info.Total.Output
	s.calls++
	s.context = dIn // in Codex input_tokens already includes the cache
	return true
}
