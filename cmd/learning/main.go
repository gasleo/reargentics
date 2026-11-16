// Command learning is the LLM-free part of the learning loop (capture →
// learn → distill → approve). Claude Code hooks call it:
//
//   - `learning capture` (SessionEnd, async): appends the session that ended to
//     queue.jsonl, with its transcript, cwd and size. /learn picks it up from there.
//   - `learning hint` (SessionStart, startup): if there is accumulated material
//     it gives Claude an additionalContext so it proposes /learn or /distill
//     when the current task ends. With no material it prints nothing.
//   - `learning migrate`: rewrites queue.jsonl, processed.jsonl and
//     candidates.jsonl in place from the old Spanish keys and values to the
//     English schema (backup *.bak first, idempotent).
//
// The data lives in <data>/learning (LEARNING_HOME overrides it). Like the
// time-tracking and journal loggers, the hooks never fail toward the harness:
// they swallow any error and exit 0.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../learning.exe .
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/hookerr"
	"strings"
	"time"
)

const (
	minBytes      = 300 * 1024
	minSessions   = 3
	minCandidates = 10
	batch         = 5
)

func main() {
	defer func() {
		if r := recover(); r != nil {
			hookerr.Record("learning", fmt.Errorf("panic: %v", r))
		}
	}()
	if len(os.Args) < 2 {
		return
	}
	dir := learningDir()
	if dir == "" {
		hookerr.Record("learning", errors.New("no learning folder: unreadable config"))
		return
	}
	switch os.Args[1] {
	case "capture":
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			hookerr.Record("learning", err)
		}
		capture(dir, raw, time.Now())
	case "hint":
		os.Stdout.WriteString(hint(dir))
	case "migrate":
		migrate(dir, os.Stdout)
	}
}

func learningDir() string {
	if d := os.Getenv("LEARNING_HOME"); d != "" {
		return d
	}
	c, err := config.Load()
	if err != nil {
		return ""
	}
	return filepath.Join(c.DataDir(), "learning")
}

// truthy mirrors JS's `x || null` over JSON values.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func orNull(v any) any {
	if truthy(v) {
		return v
	}
	return nil
}

func capture(dir string, raw []byte, now time.Time) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil || !truthy(p["session_id"]) {
		return
	}
	var size int64
	if t, ok := p["transcript_path"].(string); ok && t != "" {
		if st, err := os.Stat(t); err == nil {
			size = st.Size()
		}
	}
	line := ordered{
		{"session", p["session_id"]},
		{"transcript", orNull(p["transcript_path"])},
		{"cwd", orNull(p["cwd"])},
		{"reason", orNull(p["reason"])},
		{"size", size},
		{"ended", now.UTC().Format("2006-01-02T15:04:05.000Z")},
	}
	f, err := os.OpenFile(filepath.Join(dir, "queue.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(line.json(), '\n'))
}

// entry reads a line of any of the three files, accepting the English keys
// and the legacy Spanish ones.
type entry struct {
	Session   string   `json:"session"`
	OldSes    string   `json:"sesion"`
	Size      *float64 `json:"size"`
	OldSize   *float64 `json:"tamano"`
	Ended     *string  `json:"ended"`
	OldEnded  *string  `json:"fin"`
	Status    any      `json:"status"`
	OldStatus any      `json:"estado"`
}

func (e entry) session() string {
	if e.Session != "" {
		return e.Session
	}
	return e.OldSes
}

func (e entry) size() *float64 {
	if e.Size != nil {
		return e.Size
	}
	return e.OldSize
}

func (e entry) ended() *string {
	if e.Ended != nil {
		return e.Ended
	}
	return e.OldEnded
}

func (e entry) pending() bool {
	return e.Status == "pending" || e.OldStatus == "pendiente"
}

// read returns the lines of a .jsonl; a missing file or an invalid line leave
// the file empty, like hint.js's try/catch.
func read(dir, name string) []entry {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		var e entry
		if json.Unmarshal([]byte(l), &e) != nil {
			return nil
		}
		out = append(out, e)
	}
	if sc.Err() != nil {
		return nil
	}
	return out
}

func hint(dir string) string {
	processed := map[string]float64{}
	for _, p := range read(dir, "processed.jsonl") {
		t := 0.0
		if s := p.size(); s != nil {
			t = *s
		}
		processed[p.session()] = t
	}
	// Last line per session, in the order of its first appearance (JS Map).
	var order []string
	last := map[string]entry{}
	for _, q := range read(dir, "queue.jsonl") {
		if _, ok := last[q.session()]; !ok {
			order = append(order, q.session())
		}
		last[q.session()] = q
	}
	var unprocessed []entry
	for _, id := range order {
		q := last[id]
		if q.size() == nil || *q.size() < minBytes {
			continue
		}
		prev, ok := processed[id]
		if !ok {
			prev = -1
		}
		if prev < *q.size() {
			unprocessed = append(unprocessed, q)
		}
	}
	pending := 0
	for _, c := range read(dir, "candidates.jsonl") {
		if c.pending() {
			pending++
		}
	}

	learn, distill := len(unprocessed) >= minSessions, pending >= minCandidates
	if !learn && !distill {
		return ""
	}
	var parts []string
	if learn {
		if e := unprocessed[0].ended(); e == nil || len(*e) < 10 {
			return ""
		}
		parts = append(parts, fmt.Sprintf("%d sessions not processed by /learn (the oldest ended on %s)", len(unprocessed), (*unprocessed[0].ended())[:10]))
	}
	if distill {
		parts = append(parts, fmt.Sprintf("%d pending candidates for /distill", pending))
	}
	proposal := ""
	if learn {
		proposal = fmt.Sprintf("/learn --last %d", min(len(unprocessed), batch))
		if len(unprocessed) > batch {
			proposal += fmt.Sprintf(" (%d at a time, most recent first)", batch)
		}
	}
	if learn && distill {
		proposal += " and then "
	}
	if distill {
		proposal += "/distill"
	}
	text := fmt.Sprintf("Learning loop: %s. Do not interrupt the user's task: when the current task ends (or when a ticket closes), propose in one line running %s. If the user declines, do not insist in this session.", strings.Join(parts, "; "), proposal)
	out := ordered{{"hookSpecificOutput", ordered{{"hookEventName", "SessionStart"}, {"additionalContext", text}}}}
	return string(out.json())
}

// ordered serializes a JSON object keeping key order and without escaping
// <, > or &, like JSON.stringify.
type ordered []struct {
	k string
	v any
}

func (o ordered) json() []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, kv := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(enc(kv.k))
		b.WriteByte(':')
		b.Write(encode(kv.v))
	}
	b.WriteByte('}')
	return b.Bytes()
}

func encode(v any) []byte {
	switch x := v.(type) {
	case ordered:
		return x.json()
	case []any:
		var b bytes.Buffer
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(encode(e))
		}
		b.WriteByte(']')
		return b.Bytes()
	}
	return enc(v)
}

func enc(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return []byte("null")
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}
