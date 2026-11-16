package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func intp(n int) *int { return &n }

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

var noLookup = func(string, int) (bool, string) { return false, "" }

func TestTranslatesToCommonContract(t *testing.T) {
	p := agyPayload{ConversationID: "c1", TranscriptPath: "t.jsonl", WorkspacePaths: []string{"C:/repo"},
		LastUserInput: "<USER_REQUEST>\nhello\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\ntime\n</ADDITIONAL_METADATA>", InvocationNum: intp(0)}
	b, run := translate(options{event: "UserPromptSubmit", first: true}, p, noLookup)
	if !run {
		t.Fatal("the first invocation must run")
	}
	m := decode(t, b)
	if m["session_id"] != "c1" || m["cwd"] != "C:/repo" || m["prompt"] != "hello" || m["hook_event_name"] != "UserPromptSubmit" || m["transcript_path"] != "t.jsonl" {
		t.Errorf("payload = %v", m)
	}
	p.InvocationNum = intp(3)
	if _, run := translate(options{event: "UserPromptSubmit", first: true}, p, noLookup); run {
		t.Error("--first must not run on invocation 3")
	}
}

func TestIfErrorUsesTheTranscript(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	lines := []string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE"}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"Created At: x\nCommand exited with code 1.\n\nCommand output:\nfatal: ambiguous argument"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"Command exited with code 0.\n\nCommand output:\nok"}`,
		`{"step_index":4,"type":"GENERIC","status":"ERROR","error":"tool call denied by pre-tool hook"}`,
	}
	if err := os.WriteFile(tr, []byte(strings.Join(lines, "\n")+"\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	o := options{event: "PostToolUseFailure", ifError: true}
	base := agyPayload{ConversationID: "c1", TranscriptPath: tr}
	base.ToolCall = &toolCall{Name: "run_command"}

	cases := []struct {
		step    int
		run     bool
		errText string
	}{{2, true, "fatal: ambiguous argument"}, {3, false, ""}, {4, true, "tool call denied by pre-tool hook"}, {9, false, ""}}
	for _, c := range cases {
		p := base
		p.StepIdx = intp(c.step)
		b, run := translate(o, p, transcriptStep)
		if run != c.run {
			t.Errorf("step %d: run = %v", c.step, run)
			continue
		}
		if run {
			if m := decode(t, b); m["error"] != c.errText || m["tool_name"] != "run_command" {
				t.Errorf("step %d: %v", c.step, m)
			}
		}
	}
}

func TestOutput(t *testing.T) {
	hint := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"suggest /learn"}}`
	got := decode(t, []byte(translateOutput("SessionStart", []byte(hint))))
	steps := got["injectSteps"].([]any)
	msg := steps[0].(map[string]any)["systemMessage"].(map[string]any)["systemMessage"]
	if msg != "suggest /learn" {
		t.Errorf("SessionStart = %v", got)
	}
	for _, c := range []struct{ ev, out string }{{"SessionStart", ""}, {"Stop", hint}, {"SessionStart", "{broken"}} {
		if s := translateOutput(c.ev, []byte(c.out)); s != "{}" {
			t.Errorf("%s %q = %s", c.ev, c.out, s)
		}
	}
}

func TestArgs(t *testing.T) {
	o, ok := parseArgs([]string{"PostToolUseFailure", "--if-error", "--", "journal.exe", "hook"})
	if !ok || !o.ifError || o.first || o.event != "PostToolUseFailure" || strings.Join(o.command, " ") != "journal.exe hook" {
		t.Errorf("%+v %v", o, ok)
	}
	if _, ok := parseArgs([]string{"Stop"}); ok {
		t.Error("without a command it must not run")
	}
}

func TestWaitsForTheStepToAppear(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	if err := os.WriteFile(tr, []byte(`{"step_index":1,"status":"DONE"}`+"\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		f, _ := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o666)
		f.WriteString(`{"step_index":2,"status":"DONE","content":"Command exited with code 2.\n\nCommand output:\nboom"}` + "\n")
		f.Close()
	}()
	failed, msg := transcriptStep(tr, 2)
	if !failed || msg != "boom" {
		t.Errorf("failed=%v msg=%q", failed, msg)
	}
}

func TestUnfinishedRunningIsAwaited(t *testing.T) {
	tr := filepath.Join(t.TempDir(), "transcript_full.jsonl")
	write := func(s string) {
		if err := os.WriteFile(tr, []byte(s+"\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"step_index":5,"status":"RUNNING","content":"Created At: x"}`)
	go func() {
		time.Sleep(400 * time.Millisecond)
		write(`{"step_index":5,"status":"DONE","content":"Command exited with code 3.\n\nCommand output:\nfailure"}`)
	}()
	if failed, msg := transcriptStep(tr, 5); !failed || msg != "failure" {
		t.Errorf("failed=%v msg=%q", failed, msg)
	}
	write(`{"step_index":6,"status":"RUNNING","content":"Tool is running as a background task with task id: x"}`)
	start := time.Now()
	if failed, _ := transcriptStep(tr, 6); failed || time.Since(start) > time.Second {
		t.Errorf("background: failed=%v in %v", failed, time.Since(start))
	}
}

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "rg-test-") // the error counter does not touch the real one
	os.Setenv("REARGENTICS_HOME", dir)
	if os.Getenv("AGY_HOOK_HELPER") != "" {
		helperHook()
	}
	stepWait = 2 * time.Second
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestPlainTextInSessionStart(t *testing.T) {
	got := decode(t, []byte(translateOutput("SessionStart", []byte("nexus: you have 2 pending messages\n"))))
	msg := got["injectSteps"].([]any)[0].(map[string]any)["systemMessage"].(map[string]any)["systemMessage"]
	if msg != "nexus: you have 2 pending messages" {
		t.Errorf("plain text = %v", got)
	}
}

// Real PreToolUse payload captured with agy 2026-11-11 (paths shortened).
const realPre = `{"artifactDirectoryPath":"C:/Users/u/.gemini/antigravity-cli/brain/51c0","conversationId":"51c0","cwd":"C:\\ws","hookEventName":"PreToolUse","lastUserInput":"Run the shell command","modelName":"m","stepIdx":4,"toolCall":{"args":{"CommandLine":"echo hello-capture","WaitMsBeforeAsync":5000,"toolSummary":"Echo command"},"id":"toolu_1","name":"run_command"},"transcriptPath":"C:/t/transcript_full.jsonl","workspacePaths":["C:/ws"]}`

func TestPreToolUseTranslatesRunCommand(t *testing.T) {
	var p agyPayload
	if err := json.Unmarshal([]byte(realPre), &p); err != nil {
		t.Fatal(err)
	}
	b, run := translate(options{event: "PreToolUse"}, p, noLookup)
	if !run {
		t.Fatal("PreToolUse must run")
	}
	m := decode(t, b)
	in, _ := m["tool_input"].(map[string]any)
	if m["tool_name"] != shellTool() || in["command"] != "echo hello-capture" || m["cwd"] != `C:\ws` || m["hook_event_name"] != "PreToolUse" {
		t.Errorf("payload = %v", m)
	}

	p.ToolCall.Args = json.RawMessage(`{"CommandLine":"ls","Cwd":"C:/other"}`)
	if m := decode(t, mustTranslate(t, p)); m["cwd"] != "C:/other" {
		t.Errorf("run_command Cwd: %v", m["cwd"])
	}
	p.ToolCall = &toolCall{Name: "view_file", Args: json.RawMessage(`{"AbsolutePath":"C:/x"}`)}
	m = decode(t, mustTranslate(t, p))
	if in, _ := m["tool_input"].(map[string]any); m["tool_name"] != "view_file" || in["AbsolutePath"] != "C:/x" {
		t.Errorf("another tool: %v", m)
	}
}

func mustTranslate(t *testing.T, p agyPayload) []byte {
	t.Helper()
	b, run := translate(options{event: "PreToolUse"}, p, noLookup)
	if !run {
		t.Fatal("did not run")
	}
	return b
}

func TestPreToolUseDecision(t *testing.T) {
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}`
	cases := []struct {
		code           int
		stdout, stderr string
		want           string
	}{
		{0, "", "", allowJSON},
		{2, "", "rg does not expand globs\n", `{"decision":"deny","reason":"rg does not expand globs"}`},
		{2, "", "", `{"decision":"deny","reason":"blocked by a PreToolUse hook"}`},
		{1, "", "panic", allowJSON},
		{-1, "", "", allowJSON},
		{0, deny, "", `{"decision":"deny","reason":"no"}`},
		{0, "{broken", "", allowJSON},
	}
	for _, c := range cases {
		if got := preToolDecision(c.code, []byte(c.stdout), []byte(c.stderr)); got != c.want {
			t.Errorf("code=%d stdout=%q stderr=%q: %s", c.code, c.stdout, c.stderr, got)
		}
	}
}

// The test binary acts as the target hook when AGY_HOOK_HELPER is set.
func helperHook() {
	raw, _ := io.ReadAll(os.Stdin)
	if strings.Contains(string(raw), "rm -rf") {
		os.Stderr.WriteString("dangerous command")
		os.Exit(2)
	}
	os.Exit(0)
}

func TestExecuteReturnsCodeAndStderr(t *testing.T) {
	t.Setenv("AGY_HOOK_HELPER", "1")
	self := []string{os.Args[0]}
	if out, errb, code := execute(self, []byte(`{"tool_input":{"command":"rm -rf /"}}`)); preToolDecision(code, out, errb) != `{"decision":"deny","reason":"dangerous command"}` {
		t.Errorf("block: code=%d stderr=%q", code, errb)
	}
	if out, errb, code := execute(self, []byte(`{"tool_input":{"command":"ls"}}`)); preToolDecision(code, out, errb) != allowJSON {
		t.Errorf("allow: code=%d", code)
	}
	if out, errb, code := execute([]string{"no-such-agy-hook.exe"}, nil); preToolDecision(code, out, errb) != allowJSON {
		t.Errorf("no binary: code=%d", code)
	}
}
