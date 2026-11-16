package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type harness struct {
	t      *testing.T
	home   string
	runDir string
	clock  time.Time
}

func newHarness(t *testing.T) *harness {
	dir := t.TempDir()
	return &harness{t: t, home: filepath.Join(dir, "home"), runDir: filepath.Join(dir, "ACME-1", "flow"),
		clock: time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)}
}

func (h *harness) env(session, stdin string) env {
	return env{home: h.home, session: session, stdin: strings.NewReader(stdin), stdout: &bytes.Buffer{},
		now: func() time.Time { h.clock = h.clock.Add(time.Second); return h.clock }}
}

func (h *harness) cli(args ...string) {
	h.t.Helper()
	if err := cli(h.env("s1", ""), args); err != nil {
		h.t.Fatalf("%v: %v", args, err)
	}
}

func (h *harness) hook(payload map[string]any) {
	h.t.Helper()
	if err := hook(h.env("", string(mustJSON(payload)))); err != nil {
		h.t.Fatalf("hook %v: %v", payload["hook_event_name"], err)
	}
}

func (h *harness) events() []Event {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.runDir, "journal.jsonl"))
	if err != nil {
		h.t.Fatal(err)
	}
	var out []Event
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev Event
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			h.t.Fatalf("invalid line %q: %v", l, err)
		}
		out = append(out, ev)
	}
	return out
}

func types(evs []Event) string {
	var s []string
	for _, ev := range evs {
		s = append(s, ev.Type)
	}
	return strings.Join(s, " ")
}

func data(t *testing.T, ev Event) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(ev.Data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A response in two lines (two blocks, same id): the usage counts once.
const transcript = `{"type":"user","message":{"role":"user","content":"hello"}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"tool_use","name":"Read"}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"x"}]}}
{"type":"assistant","message":{"id":"m2","model":"claude-sonnet-5-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":1,"output_tokens":20,"cache_read_input_tokens":150,"cache_creation_input_tokens":0}}}
`

func TestFullFlow(t *testing.T) {
	h := newHarness(t)
	tr := filepath.Join(t.TempDir(), "agent-a1.jsonl")
	if err := os.WriteFile(tr, []byte(transcript), 0o666); err != nil {
		t.Fatal(err)
	}

	h.cli("start", "--ticket", "acme-1", "--dir", h.runDir)
	h.cli("emit", "step.start", "--step", "08", "--data", `{"reason":"initial"}`)
	h.hook(map[string]any{"hook_event_name": "SubagentStart", "session_id": "s1", "agent_id": "a1", "agent_type": "Explore"})
	h.hook(map[string]any{"hook_event_name": "PostToolUseFailure", "session_id": "s1", "agent_id": "a1",
		"tool_name": "Bash", "error": "Exit code 1\nError: Cannot find module 'express'", "duration_ms": 4187})
	h.hook(map[string]any{"hook_event_name": "PostToolUseFailure", "session_id": "s1",
		"tool_name": "Bash", "error": "Exit code 1\nother output", "duration_ms": 12})
	h.hook(map[string]any{"hook_event_name": "SubagentStop", "session_id": "s1", "agent_id": "a1", "agent_type": "Explore",
		"agent_transcript_path": tr, "last_assistant_message": "Found   3\nproblems"})
	h.hook(map[string]any{"hook_event_name": "SubagentStop", "session_id": "s1", "agent_id": "x", "agent_type": ""})
	h.cli("emit", "gate.wait", "--data", `{"type":"plan-08"}`)
	h.cli("emit", "gate.answer", "--data", `{"type":"plan-08","answer":"approved"}`)
	contract := filepath.Join(h.runDir, "08-implement.json")
	if err := os.WriteFile(contract, []byte(`{"step":"08-implement"}`), 0o666); err != nil {
		t.Fatal(err)
	}
	h.cli("emit", "contract.write", "--file", contract)
	h.cli("emit", "step.end")
	h.hook(map[string]any{"hook_event_name": "SessionEnd", "session_id": "s1"})

	evs := h.events()
	want := "run.start step.start agent.start tool.error tool.error agent.stop gate.wait gate.answer contract.write step.end session.end"
	if got := types(evs); got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	run := evs[0].Run
	for _, ev := range evs {
		if ev.Run != run || ev.Ticket != "ACME-1" || ev.Session != "s1" {
			t.Errorf("%s: run/ticket/session = %s/%s/%s", ev.Type, ev.Run, ev.Ticket, ev.Session)
		}
	}
	for i := 1; i <= 8; i++ { // agents and gates inherit the pointer's step
		if evs[i].Step != "08" {
			t.Errorf("%s: step = %q, want 08", evs[i].Type, evs[i].Step)
		}
	}

	stop := data(t, evs[5])
	if stop["model"] != "claude-sonnet-5-5" || stop["tool_calls"] != 1.0 || stop["last_message"] != "Found 3 problems" {
		t.Errorf("agent.stop = %v", stop)
	}
	tok := stop["tokens"].(map[string]any)
	if tok["input"] != 11.0 || tok["output"] != 25.0 || tok["cache_read"] != 250.0 || tok["cache_write"] != 50.0 {
		t.Errorf("tokens = %v", tok)
	}
	if evs[3].Agent != "a1" || evs[4].Agent != "" {
		t.Errorf("tool.error agent = %q, %q", evs[3].Agent, evs[4].Agent)
	}
	if fp1, fp2 := data(t, evs[3])["fingerprint"], data(t, evs[4])["fingerprint"]; fp1 == fp2 {
		t.Errorf("two different errors with the same Exit code gave the same fingerprint: %v", fp1)
	}
	if e := data(t, evs[3])["error"]; e != "Error: Cannot find module 'express'" {
		t.Errorf("error = %q", e)
	}
	if c := data(t, evs[8]); c["sha256"] == nil || !strings.HasSuffix(c["file"].(string), "08-implement.json") {
		t.Errorf("contract.write = %v", c)
	}
	if _, err := os.Stat(pointerPath(h.env("s1", ""))); !os.IsNotExist(err) {
		t.Errorf("SessionEnd should have removed the pointer: %v", err)
	}
}

func TestFingerprintIgnoresNumbers(t *testing.T) {
	a := fingerprint("Bash", "Exit code 1\nmain.go:12: undefined: x")
	b := fingerprint("Bash", "Exit code 2\nmain.go:40: undefined: x")
	if a != b {
		t.Errorf("same error with another number: %s != %s", a, b)
	}
	if a == fingerprint("Read", "Exit code 1\nmain.go:12: undefined: x") {
		t.Error("another tool must give another fingerprint")
	}
}

func TestResumesTheSameRun(t *testing.T) {
	h := newHarness(t)
	h.cli("start", "--ticket", "ACME-1", "--dir", h.runDir)
	h.cli("end")
	h.cli("start", "--ticket", "ACME-1", "--dir", h.runDir)
	evs := h.events()
	if got := types(evs); got != "run.start run.end run.resume" {
		t.Fatalf("events: %s", got)
	}
	if evs[2].Run != evs[0].Run {
		t.Errorf("run.resume with another run id")
	}
	if err := cli(h.env("s1", ""), []string{"start", "--ticket", "ACME-2", "--dir", h.runDir}); err == nil {
		t.Error("a journal of another ticket should have failed")
	}
}

func TestHookWithoutRunWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.hook(map[string]any{"hook_event_name": "SubagentStart", "session_id": "other", "agent_id": "a", "agent_type": "Explore"})
	if _, err := os.Stat(filepath.Join(h.runDir, "journal.jsonl")); !os.IsNotExist(err) {
		t.Errorf("wrote without an active run")
	}
}

func TestCLIRejectsInvalid(t *testing.T) {
	h := newHarness(t)
	if err := cli(h.env("s1", ""), []string{"emit", "step.start", "--step", "01"}); err == nil {
		t.Error("emit without start should have failed")
	}
	h.cli("start", "--ticket", "ACME-1", "--dir", h.runDir)
	for _, args := range [][]string{
		{"emit", "agent.start"},                // written by the hooks
		{"emit", "step.strat", "--step", "01"}, // typo
		{"emit", "step.start"},                 // without step
		{"emit", "note", "--data", "not json"}, // invalid data
		{"emit", "contract.write"},             // without file
		{"start", "--ticket", "1234", "--dir", h.runDir},
	} {
		if err := cli(h.env("s1", ""), args); err == nil {
			t.Errorf("%v should have failed", args)
		}
	}
	if err := cli(h.env("", ""), []string{"end"}); err == nil {
		t.Error("without CLAUDE_CODE_SESSION_ID it should have failed")
	}
}

// Codex rollout trimmed to what journal uses: the token total is cumulative
// (the last one counts) and tool items carry exit_code and status.
const codexRollout = `{"timestamp":"2026-11-04T13:00:00Z","type":"session_meta","payload":{"id":"t1","cwd":"C:/x"}}
{"timestamp":"2026-11-04T13:00:01Z","type":"turn_context","payload":{"model":"gpt-6.1-sol"}}
{"timestamp":"2026-11-04T13:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1"}}}
{"timestamp":"2026-11-04T13:00:03Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-ok","status":"completed","exit_code":0,"aggregated_output":"fine"}}}
{"timestamp":"2026-11-04T13:00:04Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":40,"cache_write_input_tokens":5,"output_tokens":10}}}}
{"timestamp":"2026-11-04T13:00:05Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-mal","status":"failed","exit_code":128,"aggregated_output":"fatal: ambiguous argument 'x'"}}}
{"timestamp":"2026-11-04T13:00:06Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m1"}}}
{"timestamp":"2026-11-04T13:00:07Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":300,"cached_input_tokens":200,"cache_write_input_tokens":7,"output_tokens":30}}}}
`

func TestCodex(t *testing.T) {
	h := newHarness(t)
	tr := filepath.Join(t.TempDir(), "rollout-t1.jsonl")
	if err := os.WriteFile(tr, []byte(codexRollout), 0o666); err != nil {
		t.Fatal(err)
	}

	h.cli("start", "--ticket", "acme-1", "--dir", h.runDir)
	h.hook(map[string]any{"hook_event_name": "SubagentStart", "session_id": "s1", "agent_id": "t2", "agent_type": "qa-web"})
	// Codex has no PostToolUseFailure: PostToolUse only writes if the rollout says it failed.
	h.hook(map[string]any{"hook_event_name": "PostToolUse", "session_id": "s1", "tool_name": "Bash", "tool_use_id": "exec-ok", "transcript_path": tr, "tool_response": "fine"})
	h.hook(map[string]any{"hook_event_name": "PostToolUse", "session_id": "s1", "tool_name": "Bash", "tool_use_id": "exec-mal", "transcript_path": tr, "tool_response": "fatal"})
	h.hook(map[string]any{"hook_event_name": "PostToolUse", "session_id": "s1", "tool_name": "Bash", "tool_use_id": "not-there", "transcript_path": tr})
	h.hook(map[string]any{"hook_event_name": "SubagentStop", "session_id": "s1", "agent_id": "t2", "agent_type": "qa-web",
		"agent_transcript_path": tr, "last_assistant_message": "OK"})

	evs := h.events()
	if got, want := types(evs), "run.start agent.start tool.error agent.stop"; got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
	if d := data(t, evs[2]); d["tool"] != "Bash" || !strings.HasPrefix(d["error"].(string), "fatal: ambiguous") {
		t.Errorf("tool.error = %v", d)
	}
	d := data(t, evs[3])
	tok := d["tokens"].(map[string]any)
	if d["model"] != "gpt-6.1-sol" || d["tool_calls"] != 2.0 || tok["input"] != 100.0 || tok["cache_read"] != 200.0 || tok["output"] != 30.0 || tok["cache_write"] != 7.0 {
		t.Errorf("agent.stop = %v", d)
	}
}

func TestSessionCodexFirst(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "claude-parent")
	t.Setenv("CODEX_THREAD_ID", "")
	if got := sessionFromEnv(); got != "claude-parent" {
		t.Errorf("Claude only: %q", got)
	}
	t.Setenv("CODEX_THREAD_ID", "codex-child")
	if got := sessionFromEnv(); got != "codex-child" {
		t.Errorf("Codex launched from Claude: %q", got)
	}
}

func TestSessionAntigravity(t *testing.T) {
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "claude-parent")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "agy-child")
	if got := sessionFromEnv(); got != "agy-child" {
		t.Errorf("Antigravity launched from Claude: %q", got)
	}
}

// A step worker is its own session but writes to the coordinator's run.
func TestStepWorkerUsesTheCoordinatorPointer(t *testing.T) {
	h := newHarness(t)
	h.cli("start", "--ticket", "acme-1", "--dir", h.runDir) // coordinator, session s1
	ptr := pointerPath(h.env("s1", ""))

	worker := func(stdin string) env {
		e := h.env("w1", stdin)
		e.pointer = ptr
		return e
	}
	if err := cli(worker(""), []string{"emit", "note", "--data", `{"text":"from worker"}`}); err != nil {
		t.Fatal(err)
	}
	evs := h.events()
	last := evs[len(evs)-1]
	if last.Type != "note" || last.Session != "w1" || last.Run != evs[0].Run {
		t.Errorf("event = %+v, want a note of session w1 in run %s", last, evs[0].Run)
	}

	for _, cmd := range []string{"start", "end", "detach"} {
		args := []string{cmd}
		if cmd == "start" {
			args = append(args, "--ticket", "acme-2")
		}
		err := cli(worker(""), args)
		if err == nil || !strings.Contains(err.Error(), "belongs to the coordinator") {
			t.Errorf("%s: err = %v, want refusal", cmd, err)
		}
	}

	payload := string(mustJSON(map[string]any{"hook_event_name": "SessionEnd", "session_id": "w1"}))
	if err := hook(worker(payload)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ptr); err != nil {
		t.Errorf("SessionEnd of a worker removed the coordinator's pointer: %v", err)
	}
	evs = h.events()
	if got := evs[len(evs)-1].Type; got != "session.end" {
		t.Errorf("last event = %s, want session.end", got)
	}
}
