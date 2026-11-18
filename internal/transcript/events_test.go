package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLines(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	return p
}

func events(t *testing.T, lines ...string) []Event {
	t.Helper()
	ev, err := Events(writeLines(t, lines...))
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestEventsClaude(t *testing.T) {
	ev := events(t,
		`{"type":"assistant","timestamp":"T1","message":{"id":"m1","content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"hello"}]}}`,
		`{"type":"assistant","timestamp":"T1","message":{"id":"m1","content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"assistant","timestamp":"T2","message":{"id":"m1","content":[{"type":"tool_use","id":"u1","name":"Bash","input":{"command":"git status\n--short"}}]}}`,
		`{"type":"assistant","timestamp":"T2","message":{"id":"m1","content":[{"type":"tool_use","id":"u1","name":"Bash","input":{"command":"git status\n--short"}}]}}`,
		`{"type":"assistant","timestamp":"T3","message":{"id":"m2","content":[{"type":"tool_use","id":"u2","name":"Read","input":{"file_path":"C:/x/a.ts"}},{"type":"tool_use","id":"u3","name":"Grep","input":{"pattern":"foo","path":"src"}},{"type":"tool_use","id":"u4","name":"Task","input":{"a":1}}]}}`,
		`{"type":"user","message":{"content":"plain user text"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u1","content":" M a.ts","is_error":false}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u2","content":[{"type":"text","text":"line"},{"type":"image","source":{}}],"is_error":true}]}}`,
	)
	if len(ev) != 5 {
		t.Fatalf("got %d events: %+v", len(ev), ev)
	}
	if ev[0].Kind != "text" || ev[0].Text != "hello" || ev[0].TS != "T1" {
		t.Errorf("text: %+v", ev[0])
	}
	if e := ev[1]; e.Tool != "Bash" || e.Input != "git status --short" || e.Output == nil || *e.Output != " M a.ts" || e.Error {
		t.Errorf("bash: %+v", e)
	}
	if e := ev[2]; e.Input != "C:/x/a.ts" || e.Output == nil || *e.Output != "line\n[image]" || !e.Error {
		t.Errorf("read: %+v", e)
	}
	if ev[3].Input != "foo src" || ev[3].Output != nil {
		t.Errorf("grep pending: %+v", ev[3])
	}
	if ev[4].Input != `{"a":1}` {
		t.Errorf("fallback: %q", ev[4].Input)
	}
}

func TestEventsJSONShape(t *testing.T) {
	ev := events(t,
		`{"type":"assistant","timestamp":"T","message":{"id":"m","content":[{"type":"text","text":"hi"},{"type":"tool_use","id":"u","name":"Bash","input":{"command":"ls"}}]}}`)
	b, _ := json.Marshal(ev)
	if got := string(b); !strings.Contains(got, `"output":null`) || strings.Count(got, `"output"`) != 1 {
		t.Errorf("json: %s", got)
	}
}

func TestEventsCodex(t *testing.T) {
	ev := events(t,
		`{"timestamp":"T0","type":"session_meta","payload":{}}`,
		`{"timestamp":"T1","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]}}`,
		`{"timestamp":"T1","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"on it"}]}}`,
		`{"timestamp":"T2","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"ls -la\"}","call_id":"c1"}}`,
		`{"timestamp":"T2","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"total 0"}}`,
		`{"timestamp":"T3","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"text(await tools.exec_command({}));\nmore","call_id":"c2"}}`,
		`{"timestamp":"T3","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"a"},{"type":"input_text","text":"b"}]}}`,
		`{"timestamp":"T4","type":"response_item","payload":{"type":"reasoning"}}`,
	)
	if len(ev) != 3 {
		t.Fatalf("got %d events: %+v", len(ev), ev)
	}
	if ev[0].Kind != "text" || ev[0].Text != "on it" {
		t.Errorf("text: %+v", ev[0])
	}
	if e := ev[1]; e.Tool != "exec_command" || e.Input != "ls -la" || e.Output == nil || *e.Output != "total 0" {
		t.Errorf("function_call: %+v", e)
	}
	if e := ev[2]; e.Tool != "exec" || e.Input != "text(await tools.exec_command({}));" || e.Output == nil || *e.Output != "ab" {
		t.Errorf("custom: %+v", e)
	}
}

func TestEventsTruncation(t *testing.T) {
	long := strings.Repeat("x", maxOutputChars+5)
	cmd := strings.Repeat("y", 400)
	ev := events(t,
		`{"type":"assistant","message":{"id":"m","content":[{"type":"tool_use","id":"u","name":"Bash","input":{"command":"`+cmd+`"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u","content":"`+long+`"}]}}`)
	if len(*ev[0].Output) != maxOutputChars || !ev[0].Truncated {
		t.Errorf("output %d truncated %v", len(*ev[0].Output), ev[0].Truncated)
	}
	if len(ev[0].Input) != maxInput {
		t.Errorf("input %d", len(ev[0].Input))
	}
}
