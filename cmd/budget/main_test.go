package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	t        *testing.T
	state    string
	contract string
	tr       string
	budget   string
}

func newFixture(t *testing.T, budget string) *fixture {
	dir := t.TempDir()
	return &fixture{t: t, state: filepath.Join(dir, "sub", "state.json"), contract: filepath.Join(dir, "08-implement.json"),
		tr: filepath.Join(dir, "t.jsonl"), budget: budget}
}

// transcript writes one Claude call per context value.
func (f *fixture) transcript(contexts ...int) {
	var b strings.Builder
	for i, c := range contexts {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"id":"m%d","model":"m","usage":{"input_tokens":%d}}}`+"\n", i, c)
	}
	if err := os.WriteFile(f.tr, []byte(b.String()), 0o666); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) run(event, toolInput string) string {
	f.t.Helper()
	return f.runTool(event, "X", toolInput)
}

func (f *fixture) runTool(event, tool, toolInput string) string {
	f.t.Helper()
	if toolInput == "" {
		toolInput = "{}"
	}
	in, _ := json.Marshal(map[string]any{"hook_event_name": event, "tool_name": tool,
		"tool_input": json.RawMessage(toolInput), "transcript_path": f.tr})
	var out bytes.Buffer
	env := map[string]string{"REARGENTICS_STEP_BUDGET": f.budget, "REARGENTICS_STEP_STATE": f.state,
		"REARGENTICS_STEP_CONTRACT": f.contract}
	if err := run(bytes.NewReader(in), &out, func(k string) string { return env[k] }); err != nil {
		f.t.Fatalf("run: %v", err)
	}
	return out.String()
}

func (f *fixture) readState() state {
	return readState(f.state)
}

func TestNoopWithoutEnv(t *testing.T) {
	var out bytes.Buffer
	if err := run(strings.NewReader(`{"hook_event_name":"PostToolUse"}`), &out, func(string) string { return "" }); err != nil || out.Len() != 0 {
		t.Errorf("out=%q err=%v", out.String(), err)
	}
}

func TestUnparsableBudget(t *testing.T) {
	var out bytes.Buffer
	err := run(strings.NewReader(`{}`), &out, func(k string) string { return map[string]string{"REARGENTICS_STEP_BUDGET": "lots"}[k] })
	if err == nil || out.Len() != 0 {
		t.Errorf("out=%q err=%v, want an error and no output", out.String(), err)
	}
}

func TestWarnsOnceAt80(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.transcript(162000)
	out := f.run("PostToolUse", "")
	want := `{"hookSpecificOutput":{"additionalContext":"Step budget at 80% (context 162k of 200k, 1 calls of 150). Close the step now: write the contract at ` + strings.ReplaceAll(f.contract, `\`, `\\`) + ` with what is done and what is left in \"pending\", then end.","hookEventName":"PostToolUse"}}` + "\n"
	if out != want {
		t.Errorf("out:\n%s\nwant:\n%s", out, want)
	}
	if st := f.readState(); !st.Warned || st.Exceeded || st.MaxContext != 162000 || st.Calls != 1 {
		t.Errorf("state = %+v", st)
	}
	if out := f.run("PostToolUse", ""); out != "" {
		t.Errorf("second call should be silent: %s", out)
	}
}

func TestWarnsOnCallsRatio(t *testing.T) {
	f := newFixture(t, "200000,10")
	f.transcript(1, 1, 1, 1, 1, 1, 1, 1)
	if out := f.run("PostToolUse", ""); !strings.Contains(out, "at 80%") {
		t.Errorf("out = %s", out)
	}
}

func TestExhaustedThenDeny(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.transcript(205000)
	out := f.run("PostToolUse", "")
	if !strings.Contains(out, "Step budget exhausted (context 205k of 200k, 1 calls of 150)") || !strings.Contains(out, `"PostToolUse"`) {
		t.Errorf("out = %s", out)
	}
	if st := f.readState(); !st.Exceeded || !st.Warned {
		t.Errorf("state = %+v", st)
	}
	if out := f.run("PostToolUse", ""); out != "" {
		t.Errorf("exhausted message repeats: %s", out)
	}

	deny := f.run("PreToolUse", `{"command":"rg foo"}`)
	var raw map[string]map[string]string
	if err := json.Unmarshal([]byte(deny), &raw); err != nil {
		t.Fatalf("deny = %q: %v", deny, err)
	}
	h := raw["hookSpecificOutput"]
	if h["hookEventName"] != "PreToolUse" || h["permissionDecision"] != "deny" || !strings.HasPrefix(h["permissionDecisionReason"], "This call was denied: step budget exhausted (") {
		t.Errorf("deny = %v", h)
	}
}

func TestAllowedWhileExceeded(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.transcript(205000)
	f.run("PostToolUse", "")
	for name, input := range map[string]string{
		"write":   `{"file_path":"` + strings.ReplaceAll(f.contract, `\`, `\\`) + `","content":"{}"}`,
		"shell":   `{"command":"echo {} > /x/08-implement.json"}`,
		"patch":   `{"input":"*** Update File: 08-implement.json"}`,
		"journal": `{"command":"journal.exe emit step.end --step 08"}`,
	} {
		if out := f.run("PreToolUse", input); out != "" {
			t.Errorf("%s denied: %s", name, out)
		}
	}
}

func TestStructuredOutputAllowedWhileExceeded(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.transcript(205000)
	f.run("PostToolUse", "")
	if out := f.runTool("PreToolUse", "StructuredOutput", `{"step":"08-implement","ticket":"T-1"}`); out != "" {
		t.Errorf("StructuredOutput denied: %s", out)
	}
	if out := f.runTool("PreToolUse", "Bash", `{"command":"rg foo"}`); !strings.Contains(out, `"deny"`) {
		t.Errorf("other tool not denied: %s", out)
	}
}

func TestAllowsEverythingWhenNotExceeded(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.transcript(100000)
	f.run("PostToolUse", "")
	if out := f.run("PreToolUse", `{"command":"rg foo"}`); out != "" {
		t.Errorf("denied: %s", out)
	}
}

func TestBadTranscriptPrintsNothing(t *testing.T) {
	f := newFixture(t, "200000,150")
	f.tr = filepath.Join(filepath.Dir(f.tr), "missing.jsonl")
	in := `{"hook_event_name":"PostToolUse","transcript_path":` + string(mustJSON(f.tr)) + `}`
	var out bytes.Buffer
	env := map[string]string{"REARGENTICS_STEP_BUDGET": f.budget, "REARGENTICS_STEP_STATE": f.state}
	err := run(strings.NewReader(in), &out, func(k string) string { return env[k] })
	if err == nil || out.Len() != 0 {
		t.Errorf("out=%q err=%v, want an error and no output", out.String(), err)
	}
	if _, serr := os.Stat(f.state); !os.IsNotExist(serr) {
		t.Errorf("state written on error: %v", serr)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
