package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Codex's running total repeats across events: only what grew counts, and it
// is attributed to the model of the current turn.
func TestCodexDeltas(t *testing.T) {
	rollout := `{"timestamp":"2026-11-04T10:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"C:\\x","parent_thread_id":"p1","agent_path":"/root/worker_a"}}
{"timestamp":"2026-11-04T10:00:01Z","type":"turn_context","payload":{"model":"gpt-6-sol","effort":"low"}}
{"timestamp":"2026-11-04T10:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"},{"type":"input_text","text":"Implementá el endpoint de turnos"}]}}
{"timestamp":"2026-11-04T10:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50,"reasoning_output_tokens":10}}}}
{"timestamp":"2026-11-04T10:00:04Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50,"reasoning_output_tokens":10}}}}
{"timestamp":"2026-11-04T10:00:05Z","type":"turn_context","payload":{"model":"gpt-6-astra","effort":"high"}}
{"timestamp":"2026-11-04T10:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":2500,"output_tokens":80,"reasoning_output_tokens":20}}}}
`
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	os.WriteFile(p, []byte(rollout), 0o644)
	task := parseCodex(p)
	if task.ID != "s1" || task.Parent != "p1" || task.AgentType != "codex:worker_a" {
		t.Fatalf("meta: %+v", task)
	}
	if task.Desc != "Implementá el endpoint de turnos" {
		t.Fatalf("desc: %q", task.Desc)
	}
	if len(task.Calls) != 2 {
		t.Fatalf("calls: %d, want 2 (the repeated event adds nothing)", len(task.Calls))
	}
	a, b := task.Calls[0], task.Calls[1]
	if a.Model != "gpt-6-sol" || a.In != 400 || a.CacheRead != 600 || a.Out != 50 {
		t.Fatalf("first call: %+v", a)
	}
	if b.Model != "gpt-6-astra" || b.In != 100 || b.CacheRead != 1900 || b.Out != 30 || b.Reasoning != 10 {
		t.Fatalf("second call: %+v", b)
	}
}

func TestProtobufUsage(t *testing.T) {
	// 1 { 4 { 2: 300, 3: 40, 5: 1000, 10: 15 }, 19: "gemini-x" }
	usage := []byte{0x10, 0xac, 0x02, 0x18, 0x28, 0x28, 0xe8, 0x07, 0x50, 0x0f}
	model := append([]byte{0x9a, 0x01, 0x08}, "gemini-x"...)
	inner := append(append([]byte{0x22, byte(len(usage))}, usage...), model...)
	msg := append([]byte{0x0a, byte(len(inner))}, inner...)
	m := pbBytes(msg, 1)
	u := pbInts(pbBytes(m, 4))
	if string(pbBytes(m, 19)) != "gemini-x" || u[2] != 300 || u[3] != 40 || u[5] != 1000 || u[10] != 15 {
		t.Fatalf("model=%q usage=%v", pbBytes(m, 19), u)
	}
}

func TestTierAndPrompt(t *testing.T) {
	c := &Catalog{}
	c.Models = append(c.Models, struct {
		Match string `json:"match"`
		Tier  string `json:"tier"`
	}{"-luna", "fast"})
	if c.Tier("gpt-6-luna") != "fast" || c.Tier("otro-modelo") != unclassified {
		t.Fatal("tier")
	}
	for _, s := range []string{"OK", "[Request interrupted by user]", "<command-name>/clear</command-name>"} {
		if isTaskPrompt(s) {
			t.Fatalf("%q does not describe a task", s)
		}
	}
}
