package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

const (
	maxInput       = 300
	maxFallback    = 200
	maxOutputChars = 20000
)

// Event is one thing the worker did: a text it wrote or a tool call with its
// result. Output is nil while the result has not arrived (JSON null).
type Event struct {
	TS        string  `json:"ts,omitempty"`
	Kind      string  `json:"kind"` // "text" or "tool"
	Text      string  `json:"text,omitempty"`
	Tool      string  `json:"tool,omitempty"`
	Input     string  `json:"input,omitempty"` // one-line summary of the input
	Output    *string `json:"output"`
	Error     bool    `json:"error,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
}

// MarshalJSON keeps the "output" key (null while pending) for tools only: a
// text event has no output to wait for.
func (e Event) MarshalJSON() ([]byte, error) {
	if e.Kind == "text" {
		return json.Marshal(struct {
			TS   string `json:"ts,omitempty"`
			Kind string `json:"kind"`
			Text string `json:"text,omitempty"`
		}{e.TS, e.Kind, e.Text})
	}
	type plain Event
	return json.Marshal(plain(e))
}

// Events reads a Claude Code transcript or a Codex rollout and returns what
// the worker did, in order. A call and its result are one event, at the
// position of the call. It is a plain pass over the file, so a transcript still
// being written is read as far as it goes (a half-written last line is skipped).
func Events(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b := &eventBuilder{calls: map[string]int{}, seen: map[string]bool{}}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			b.line(line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return b.events, nil
}

type eventBuilder struct {
	events []Event
	calls  map[string]int  // call id -> index in events
	seen   map[string]bool // tool_use ids and text keys already emitted
}

type rawBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (b *eventBuilder) line(line []byte) {
	var l struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Payload   json.RawMessage `json:"payload"`
		Message   *struct {
			ID      string          `json:"id"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch l.Type {
	case "assistant", "user":
		if l.Message == nil {
			return
		}
		var blocks []rawBlock
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return // user text is a plain string
		}
		for _, bl := range blocks {
			switch bl.Type {
			case "text":
				// one line per block repeats the message id, so the text is the key
				key := "t:" + l.Message.ID + ":" + bl.Text
				if l.Type != "assistant" || strings.TrimSpace(bl.Text) == "" || b.seen[key] {
					continue
				}
				b.seen[key] = true
				b.events = append(b.events, Event{TS: l.Timestamp, Kind: "text", Text: bl.Text})
			case "tool_use":
				if b.seen["u:"+bl.ID] {
					continue
				}
				b.seen["u:"+bl.ID] = true
				b.calls[bl.ID] = len(b.events)
				b.events = append(b.events, Event{TS: l.Timestamp, Kind: "tool", Tool: bl.Name, Input: summarize(bl.Name, bl.Input)})
			case "tool_result":
				b.result(bl.ToolUseID, claudeContent(bl.Content), bl.IsError)
			}
		}
	case "response_item":
		b.codex(l.Timestamp, l.Payload)
	}
}

func (b *eventBuilder) codex(ts string, raw json.RawMessage) {
	var p struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		CallID    string          `json:"call_id"`
		Output    json.RawMessage `json:"output"`
		Content   []rawBlock      `json:"content"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	switch p.Type {
	case "function_call":
		b.calls[p.CallID] = len(b.events)
		b.events = append(b.events, Event{TS: ts, Kind: "tool", Tool: p.Name, Input: summarize(p.Name, json.RawMessage(p.Arguments))})
	case "custom_tool_call":
		b.calls[p.CallID] = len(b.events)
		b.events = append(b.events, Event{TS: ts, Kind: "tool", Tool: p.Name, Input: oneLine(firstLine(p.Input), maxInput)})
	case "function_call_output", "custom_tool_call_output":
		b.result(p.CallID, codexOutput(p.Output), false)
	case "message":
		if p.Role != "assistant" {
			return
		}
		var sb strings.Builder
		for _, c := range p.Content {
			if c.Type == "output_text" {
				sb.WriteString(c.Text)
			}
		}
		if strings.TrimSpace(sb.String()) != "" {
			b.events = append(b.events, Event{TS: ts, Kind: "text", Text: sb.String()})
		}
	}
}

// result fills the output of the call with that id; an unknown id is ignored.
func (b *eventBuilder) result(id, out string, isErr bool) {
	i, ok := b.calls[id]
	if !ok {
		return
	}
	e := &b.events[i]
	if r := []rune(out); len(r) > maxOutputChars {
		out, e.Truncated = string(r[:maxOutputChars]), true
	}
	e.Output = &out
	e.Error = isErr
}

// claudeContent flattens a tool_result content: a string or text/image blocks.
func claudeContent(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []rawBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, bl := range blocks {
		switch bl.Type {
		case "text":
			parts = append(parts, bl.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// codexOutput flattens a Codex output: a string or input_text items.
func codexOutput(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var items []rawBlock
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	var parts []string
	for _, it := range items {
		if it.Text != "" {
			parts = append(parts, it.Text)
		}
	}
	return strings.Join(parts, "")
}

// summarize is the one-line view of a tool's input: the command for shells,
// the path or pattern for file tools, compact JSON for the rest.
func summarize(name string, raw json.RawMessage) string {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return oneLine(strings.TrimSpace(string(raw)), maxFallback)
	}
	str := func(k string) string {
		var s string
		if json.Unmarshal(in[k], &s) == nil {
			return s
		}
		return ""
	}
	switch name {
	case "Bash", "PowerShell", "exec_command", "shell", "local_shell":
		for _, k := range []string{"command", "cmd"} {
			if s := str(k); s != "" {
				return oneLine(s, maxInput)
			}
			var arr []string
			if json.Unmarshal(in[k], &arr) == nil && len(arr) > 0 {
				return oneLine(strings.Join(arr, " "), maxInput)
			}
		}
	case "Grep", "Glob":
		if s := strings.TrimSpace(str("pattern") + " " + str("path")); s != "" {
			return oneLine(s, maxInput)
		}
	default:
		for _, k := range []string{"file_path", "path", "pattern"} {
			if s := str(k); s != "" {
				return oneLine(s, maxInput)
			}
		}
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return ""
	}
	return oneLine(buf.String(), maxFallback)
}

func firstLine(s string) string {
	s = strings.TrimLeft(s, "\r\n")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// oneLine collapses newlines to spaces and cuts to n characters.
func oneLine(s string, n int) string {
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
