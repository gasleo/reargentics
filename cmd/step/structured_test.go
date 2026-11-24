package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerCommandSchemaArg(t *testing.T) {
	_, args := runnerCommand("claude", "sonnet", "high", "/t", "/c", `{"type":"object"}`, "/f", "/p.md")
	n := len(args)
	if args[n-2] != "--json-schema" || args[n-1] != `{"type":"object"}` {
		t.Errorf("args: %v", args)
	}
	name, args := runnerCommand("antigravity", "gemini-4-argon-high", "high", "/t", "/c", `{"type":"object"}`, "/f", "/r/x.prompt.md")
	got := strings.Join(args, " ")
	if name != "agy" || !strings.Contains(got, `--json-schema {"type":"object"}`) || !strings.HasPrefix(args[len(args)-1], "-p=Read /r/x.prompt.md ") {
		t.Errorf("antigravity: %s %v", name, args)
	}
	_, args = runnerCommand("codex", "m", "high", "/t", "/c", "/s/contract.codex.schema.json", "/f/x.final.json", "/p.md")
	got = strings.Join(args, " ")
	if strings.Contains(got, "--json-schema") || !strings.Contains(got, "--output-schema /s/contract.codex.schema.json -o /f/x.final.json -C /c -") {
		t.Errorf("codex args: %v", args)
	}
}

func TestContractSchemaMinified(t *testing.T) {
	setup(t)
	s, err := contractSchema()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "$schema") || strings.ContainsAny(s, "\n\t") || strings.Contains(s, ": ") {
		t.Errorf("not minified or has $schema: %s", s)
	}
	if !strings.Contains(s, `"title":"Base <contract>"`) {
		t.Errorf("html escaped or content lost: %s", s)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		t.Fatal(err)
	}
}

func TestMissingSchemaFailsBeforeLaunch(t *testing.T) {
	e := setup(t)
	os.Remove(filepath.Join(e.root, "schemas", "resolver", "contract.schema.json"))
	if _, _, err := e.runStep(t, "01"); err == nil || !strings.Contains(err.Error(), "contract schema") {
		t.Fatalf("got %v", err)
	}
	if len(launched) != 0 || len(events) != 0 {
		t.Errorf("launched %v emitted %v", launched, events)
	}
	// codex does not need it
	fakeContract = `{"gates":{}}`
	w(t, e.contract("01-plan"), `{"gates":{}}`)
	if _, code, err := e.runStep(t, "01", "--runner", "codex"); err != nil || code != 0 {
		t.Errorf("codex: code %d err %v", code, err)
	}
}

func TestHeaderPerRunner(t *testing.T) {
	e := setup(t)
	tg, err := resolve("p", "T-1", "01", e.root)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := buildPrompt(tg, tg.step(), "", "claude")
	x, _ := buildPrompt(tg, tg.step(), "", "codex")
	slash := filepath.ToSlash(e.contract("01-plan"))
	if !strings.Contains(c, "returning the contract as your final structured output") || !strings.Contains(c, "saves it to `"+slash+"`") || strings.Contains(c, "Write the contract as JSON") {
		t.Errorf("claude header:\n%s", c)
	}
	if !strings.Contains(x, "returning the contract as your final answer in the envelope") || !strings.Contains(x, "saves it to `"+slash+"`") || !strings.Contains(x, "artifact_json") || strings.Contains(x, "Write the contract as JSON") {
		t.Errorf("codex header:\n%s", x)
	}
	if strings.Contains(c, "{{") || strings.Contains(x, "{{") {
		t.Error("placeholder left")
	}
}

func evalWith(t *testing.T, e *env, stdout string) result {
	t.Helper()
	tg, err := resolve("p", "T-1", "01", e.root)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(e.root, "x.out.jsonl")
	w(t, out, stdout)
	return evaluate(tg, time.Now().Add(-time.Minute), "", filepath.Join(e.root, "none.state.json"), "claude", out)
}

func TestEvaluateStructuredOutput(t *testing.T) {
	e := setup(t)
	so := `{"step":"01-plan","ticket":"T-1","gates":{},"pending":[],"deviations":["said \"hi\" and a\\b"]}`
	r := evalWith(t, e, `{"type":"result","is_error":false,"result":"","structured_output":`+so+`,"usage":{}}`+"\n")
	if r.status != "done" {
		t.Fatalf("status %s cause %s", r.status, r.cause)
	}
	b, err := os.ReadFile(e.contract("01-plan"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), "{\n  \"step\"") || !strings.HasSuffix(string(b), "}\n") {
		t.Errorf("not indented by 2: %q", b)
	}
	var doc struct{ Deviations []string }
	if err := json.Unmarshal(b, &doc); err != nil || len(doc.Deviations) != 1 || doc.Deviations[0] != `said "hi" and a\b` {
		t.Errorf("round trip: %v %v", doc, err)
	}
}

func TestEvaluateStructuredOutputPending(t *testing.T) {
	e := setup(t)
	r := evalWith(t, e, `{"structured_output":{"step":"01-plan","gates":{},"pending":["x"]}}`)
	if r.status != "partial" || len(r.pending) != 1 {
		t.Errorf("status %s pending %v", r.status, r.pending)
	}
}

func TestEvaluateLastJSONLine(t *testing.T) {
	e := setup(t)
	r := evalWith(t, e, "{\"type\":\"system\"}\nnot json\n{\"structured_output\":{\"step\":\"01-plan\",\"gates\":{}}}\n")
	if r.status != "done" {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
}

func TestEvaluateWithoutStructuredOutput(t *testing.T) {
	e := setup(t)
	r := evalWith(t, e, `{"type":"result","result":"done"}`)
	if r.status != "fail" || r.cause != "no structured output and no contract written" {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
	// a contract written after launch still counts
	w(t, e.contract("01-plan"), `{"gates":{}}`)
	r = evalWith(t, e, `{"type":"result","structured_output":null}`)
	if r.status != "done" {
		t.Errorf("fallback: status %s cause %s", r.status, r.cause)
	}
}

func TestEvaluateCodexIgnoresClaudeStructuredOutput(t *testing.T) {
	e := setup(t)
	tg, _ := resolve("p", "T-1", "01", e.root)
	out := filepath.Join(e.root, "x.out.jsonl")
	w(t, out, `{"structured_output":{"step":"01-plan"}}`)
	r := evaluate(tg, time.Now().Add(-time.Minute), "", filepath.Join(e.root, "none.state.json"), "codex", out)
	if r.status != "fail" || r.cause != "no structured output and no contract written" {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
}

func TestRunClaudeStructuredEndToEnd(t *testing.T) {
	e := setup(t)
	fakeStdout = `{"type":"result","structured_output":{"step":"01-plan","ticket":"T-1","gates":{},"pending":[]}}`
	out, code, err := e.runStep(t, "01")
	if err != nil || code != 0 || !strings.Contains(out, "status: done") {
		t.Fatalf("code %d err %v out:\n%s", code, err, out)
	}
	if !hasEvent("contract.write") || !hasEvent("step.end") {
		t.Errorf("events %v", events)
	}
}
