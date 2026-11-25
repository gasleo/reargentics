package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Fake runner: the child is this test binary, which writes what the test says.
var (
	fakeContract string
	fakeState    string
	fakeStdout   string
	fakeEdit     string     // a file the fake worker overwrites
	launched    [][]string // name + args of every launch
	events       [][]string
)

func fakeCommand(name string, args ...string) *exec.Cmd {
	launched = append(launched, append([]string{name}, args...))
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
	cmd.Env = append(os.Environ(), "STEP_HELPER=1", "STEP_FAKE_CONTRACT="+fakeContract, "STEP_FAKE_STATE="+fakeState, "STEP_FAKE_STDOUT="+fakeStdout, "STEP_FAKE_EDIT="+fakeEdit)
	return cmd
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("STEP_HELPER") != "1" {
		return
	}
	if c := os.Getenv("STEP_FAKE_CONTRACT"); c != "" {
		os.WriteFile(os.Getenv("REARGENTICS_STEP_CONTRACT"), []byte(c), 0o666)
	}
	if s := os.Getenv("STEP_FAKE_STATE"); s != "" {
		os.WriteFile(os.Getenv("REARGENTICS_STEP_STATE"), []byte(s), 0o666)
	}
	if o := os.Getenv("STEP_FAKE_STDOUT"); o != "" {
		os.Stdout.WriteString(o)
	}
	if f := os.Getenv("STEP_FAKE_EDIT"); f != "" {
		os.WriteFile(f, []byte("edited by the worker\n"), 0o666)
	}
	os.Exit(0)
}

type env struct {
	root, wf, ticket string
}

func w(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o666); err != nil {
		t.Fatal(err)
	}
}

const schemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "Base <contract>",
  "type": "object",
  "required": ["step", "ticket"],
  "properties": {"step": {"type": "string"}, "global_confidence": {"type": "number", "minimum": 0, "maximum": 1}}
}`

const workflowJSON = `{"steps":[
{"id":"00","slug":"intake","name":"Intake","model":"fast","effort":"low","budget":{"context":50000,"calls":20}},
{"id":"01","slug":"plan","name":"Plan","model":"balanced","effort":"high","budget":{"context":200000,"calls":100}},
{"id":"02","slug":"code","name":"Code","model":"frontier","effort":"xhigh","budget":{"context":200000,"calls":100}}]}`

func setup(t *testing.T) *env {
	root := t.TempDir()
	slash := filepath.ToSlash
	t.Setenv("REARGENTICS_HOME", filepath.Join(root, "rg"))
	w(t, filepath.Join(root, "rg", "config.json"), `{"schema":1,"vault":{"root":"`+slash(filepath.Join(root, "vault"))+`"},"data":"`+
		slash(filepath.Join(root, "data"))+`","profiles":{"p":{"main":"pm","resolver":{"workflow":"`+slash(filepath.Join(root, "wf"))+`"}}},"active":["p"]}`)
	wf := filepath.Join(root, "wf")
	w(t, filepath.Join(wf, "workflow.json"), workflowJSON)
	w(t, filepath.Join(root, "schemas", "resolver", "contract.schema.json"), schemaJSON)
	w(t, filepath.Join(root, "schemas", "resolver", "contract.codex.schema.json"), "{}")
	w(t, filepath.Join(wf, "brief.md"), "BRIEF-TEXT\n")
	w(t, filepath.Join(wf, "contract.md"), "CONTRACT-TEXT\n")
	for _, s := range []string{"00-intake", "01-plan", "02-code"} {
		w(t, filepath.Join(wf, "steps", s+".md"), "NOTE "+s+"\n")
	}
	jh := filepath.Join(root, "jh")
	t.Setenv("JOURNAL_HOME", jh)
	t.Setenv("JOURNAL_POINTER", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	w(t, filepath.Join(jh, "active", "s1.json"), `{"run":"r","ticket":"T-1"}`)

	oldCmd, oldBin, oldEmit, oldValidate := newCommand, binDir, emit, validate
	newCommand = fakeCommand
	validate = func(*target) string { return "" }
	oldPre := preflight
	preflight = func(*target, string) []string { return nil }
	binDir = func() string { return filepath.Join(root, "bin") }
	emit = func(args ...string) error {
		events = append(events, args)
		return nil
	}
	launched, events, fakeContract, fakeState, fakeStdout, fakeEdit = nil, nil, "", "", "", ""
	t.Cleanup(func() { newCommand, binDir, emit, validate, preflight = oldCmd, oldBin, oldEmit, oldValidate, oldPre })

	e := &env{root: root, wf: wf}
	e.ticket = filepath.Join(root, "vault", "pm", "backlog", "T-1")
	return e
}

func (e *env) contract(id string) string {
	return filepath.Join(e.ticket, "resolver", id+".json")
}

func (e *env) runStep(t *testing.T, step string, extra ...string) (string, int, error) {
	t.Helper()
	var out bytes.Buffer
	args := append([]string{"run", "--profile", "p", "--ticket", "T-1", "--step", step, "--cwd", e.root}, extra...)
	code, err := run(args, &out)
	return out.String(), code, err
}

func hasEvent(typ string) bool {
	for _, e := range events {
		if len(e) > 1 && e[1] == typ {
			return true
		}
	}
	return false
}

func TestPromptParts(t *testing.T) {
	e := setup(t)
	w(t, e.contract("00-intake"), `{"step":"00-intake","marker":"PREV"}`)
	w(t, e.contract("01-plan"), `{"step":"01-plan","marker":"MINE"}`)
	w(t, e.contract("02-code"), `{"marker":"AFTER"}`)
	fakeContract = `{"step":"01-plan","gates":{}}`
	if _, code, err := e.runStep(t, "01"); err != nil || code != 0 {
		t.Fatalf("code %d err %v", code, err)
	}
	b, err := os.ReadFile(filepath.Join(e.root, "data", "p", "runs", "T-1", "01-plan.1.prompt.md"))
	if err != nil {
		t.Fatal(err)
	}
	p := string(b)
	last := -1
	for _, s := range []string{"You run step 01 Plan of ticket T-1", "BRIEF-TEXT", "CONTRACT-TEXT", "NOTE 01-plan", "MINE", "PREV", "02-code.json"} {
		i := strings.Index(p, s)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order (at %d, after %d):\n%s", s, i, last, p)
		}
		last = i
	}
	if strings.Contains(p, `"marker":"AFTER"`) {
		t.Error("other contracts must be listed by path, not inlined")
	}
	if !strings.Contains(p, filepath.ToSlash(e.contract("02-code"))) {
		t.Error("other contract path not listed")
	}
	if !strings.Contains(p, "budget (context 200000, calls 100)") {
		t.Error("budget not in header")
	}
}

func TestContext(t *testing.T) {
	e := setup(t)
	w(t, e.contract("00-intake"), `{"step":"00-intake","marker":"PREV"}`)
	w(t, e.contract("01-plan"), `{"step":"01-plan","marker":"MINE"}`)
	ctx := filepath.Join(e.root, "ctx.md")
	w(t, ctx, "\nDECISION-X: read qa/matrix.md\n\n")
	fakeContract = `{"step":"01-plan","gates":{}}`
	if _, code, err := e.runStep(t, "01", "--context", ctx); err != nil || code != 0 {
		t.Fatalf("code %d err %v", code, err)
	}
	b, _ := os.ReadFile(filepath.Join(e.root, "data", "p", "runs", "T-1", "01-plan.1.prompt.md"))
	p := string(b)
	mine, sec, dec, prev := strings.Index(p, "MINE"), strings.Index(p, "## New context from the coordinator"), strings.Index(p, "DECISION-X: read qa/matrix.md"), strings.Index(p, "PREV")
	if !(mine >= 0 && mine < sec && sec < dec && dec < prev) {
		t.Fatalf("context missing or out of order (mine %d, section %d, text %d, prev %d):\n%s", mine, sec, dec, prev, p)
	}
	logged := false
	for _, ev := range events {
		if len(ev) > 5 && ev[1] == "note" && strings.Contains(ev[5], `"step.context"`) && strings.Contains(ev[5], "DECISION-X") {
			logged = true
		}
	}
	if !logged {
		t.Errorf("context not journaled: %v", events)
	}

	launched = nil
	if _, _, err := e.runStep(t, "01", "--context", filepath.Join(e.root, "missing.md")); err == nil || !strings.Contains(err.Error(), "--context") {
		t.Errorf("missing file: got %v", err)
	}
	w(t, ctx, " \r\n")
	if _, _, err := e.runStep(t, "01", "--context", ctx); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("empty file: got %v", err)
	}
	if len(launched) != 0 {
		t.Error("launched with a bad --context")
	}
}

func TestPromptWithoutContext(t *testing.T) {
	e := setup(t)
	fakeContract = `{"step":"01-plan","gates":{}}`
	if _, _, err := e.runStep(t, "01"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(e.root, "data", "p", "runs", "T-1", "01-plan.1.prompt.md"))
	if strings.Contains(string(b), "New context from the coordinator") {
		t.Error("context section without --context")
	}
}

func TestMissingBudget(t *testing.T) {
	e := setup(t)
	w(t, filepath.Join(e.wf, "workflow.json"), `{"steps":[{"id":"00","slug":"intake","name":"I","model":"fast","effort":"low"}]}`)
	_, _, err := e.runStep(t, "00")
	if err == nil || !strings.Contains(err.Error(), "step 00 lacks model, effort or budget") {
		t.Fatalf("got %v", err)
	}
	if len(launched) != 0 {
		t.Error("launched anyway")
	}
}

func TestNoActiveRun(t *testing.T) {
	e := setup(t)
	os.Remove(filepath.Join(e.root, "jh", "active", "s1.json"))
	_, _, err := e.runStep(t, "00")
	if err == nil || !strings.Contains(err.Error(), "no active run in this session") {
		t.Fatalf("got %v", err)
	}
}

func TestHistoryNumbering(t *testing.T) {
	e := setup(t)
	w(t, e.contract("00-intake"), `{"v":1}`)
	w(t, filepath.Join(e.ticket, "resolver", "history", "00-intake.1.json"), `{"v":0}`)
	fakeContract = `{"v":2,"gates":{}}`
	if _, _, err := e.runStep(t, "00"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.ticket, "resolver", "history", "00-intake.2.json"))
	if err != nil || string(b) != `{"v":1}` {
		t.Fatalf("history 2: %q %v", b, err)
	}
	if _, err := os.Stat(e.contract("00-intake")); err != nil {
		t.Error("contract must be copied, not moved")
	}
	// second attempt numbers the prompt
	if _, _, err := e.runStep(t, "00"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "data", "p", "runs", "T-1", "00-intake.2.prompt.md")); err != nil {
		t.Error("attempt 2 prompt missing")
	}
}

func TestStatuses(t *testing.T) {
	cases := []struct {
		name, contract, state, status string
		code                          int
		want                          []string
		events                        []string
	}{
		{"done", `{"gates":{"a":{"status":"answered"}},"pending":[]}`, `{"calls":87,"max_context":143000}`, "done", 0,
			[]string{"usage: 87 calls · max context 143k of 200k"}, []string{"contract.write", "step.end"}},
		{"partial", `{"gates":{"a":{"status":"answered"}},"pending":["push svc"]}`, `{"calls":87,"max_context":143000}`, "partial", 0,
			[]string{"usage: 87 calls · max context 143k of 200k", "pending: push svc"}, []string{"contract.write", "step.end"}},
		{"waiting", `{"gates":{"plan":{"status":"waiting","question":"Approve?","options":["yes","no"]}}}`, "", "waiting", 0,
			[]string{"gate plan: Approve? [yes, no]", "usage: unknown"}, []string{"gate.wait"}},
		{"budget", `{"gates":{}}`, `{"calls":100,"max_context":199000,"exceeded":true}`, "budget", 0, nil, []string{"step.end"}},
		{"nocontract", "", "", "fail", 1, []string{"cause: no structured output and no contract written"}, []string{"note"}},
		{"badjson", `{nope`, "", "fail", 1, []string{"cause: invalid JSON"}, []string{"note"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			// a stale contract must not count as written
			w(t, e.contract("01-plan"), `{"gates":{}}`)
			old := time.Now().Add(-time.Hour)
			os.Chtimes(e.contract("01-plan"), old, old)
			fakeContract, fakeState = c.contract, c.state
			out, code, err := e.runStep(t, "01")
			if err != nil {
				t.Fatal(err)
			}
			if code != c.code || !strings.Contains(out, "status: "+c.status) {
				t.Fatalf("code %d, out:\n%s", code, out)
			}
			for _, s := range c.want {
				if !strings.Contains(out, s) {
					t.Errorf("missing %q in:\n%s", s, out)
				}
			}
			for _, ev := range c.events {
				if !hasEvent(ev) {
					t.Errorf("missing event %s in %v", ev, events)
				}
			}
			if !hasEvent("step.start") {
				t.Error("no step.start")
			}
			if c.status == "waiting" && (hasEvent("step.end") || hasEvent("contract.write")) {
				t.Error("waiting must not end the step")
			}
			if n := strings.Count(out, "\n"); n > maxLines {
				t.Errorf("%d lines", n)
			}
		})
	}
}

func TestAnswer(t *testing.T) {
	e := setup(t)
	w(t, e.contract("01-plan"), `{"gates":{"plan":{"status":"waiting","question":"Approve?","options":["yes"]},"x":{"status":"answered","value":"v"}},"n":1}`)
	answer := func(gate string) error {
		return cmdAnswer([]string{"--profile", "p", "--ticket", "T-1", "--step", "01", "--gate", gate, "--value", "yes"}, &bytes.Buffer{})
	}
	if err := answer("x"); err == nil {
		t.Fatal("answered a non-waiting gate")
	}
	if err := answer("nope"); err == nil {
		t.Fatal("answered a missing gate")
	}
	if err := answer("plan"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(e.contract("01-plan"))
	var doc struct {
		Gates map[string]map[string]any
		N     int
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	g := doc.Gates["plan"]
	if g["status"] != "answered" || g["value"] != "yes" || g["origin"] != "user" || g["question"] != "Approve?" || doc.N != 1 {
		t.Errorf("gate: %v", doc)
	}
	h, err := os.ReadFile(filepath.Join(e.ticket, "resolver", "history", "01-plan.1.json"))
	if err != nil || !strings.Contains(string(h), `"waiting"`) {
		t.Errorf("history: %q %v", h, err)
	}
	if !hasEvent("gate.answer") || !hasEvent("contract.write") {
		t.Errorf("events: %v", events)
	}
}

func TestDryRun(t *testing.T) {
	e := setup(t)
	os.Remove(filepath.Join(e.root, "jh", "active", "s1.json"))
	out, code, err := e.runStep(t, "01", "--dry-run")
	if err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if len(launched) != 0 || len(events) != 0 {
		t.Errorf("dry-run launched %v emitted %v", launched, events)
	}
	for _, s := range []string{"command: claude -p --model sonnet --effort high", "REARGENTICS_STEP_BUDGET=200000,100", "01-plan.dry-run.prompt.md"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in:\n%s", s, out)
		}
	}
	runs := filepath.Join(e.root, "data", "p", "runs", "T-1")
	if _, err := os.Stat(filepath.Join(runs, "01-plan.dry-run.prompt.md")); err != nil {
		t.Error("prompt not written")
	}
	// A dry run is not an attempt: the next real run is still the first.
	if _, err := os.Stat(filepath.Join(runs, "01-plan.1.prompt.md")); err == nil {
		t.Error("dry-run took attempt 1")
	}
}

func TestRunnerAndModels(t *testing.T) {
	e := setup(t)
	fakeContract = `{"gates":{}}`
	if _, _, err := e.runStep(t, "00"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(launched[0], " "); !strings.HasPrefix(got, "claude -p --model haiku --effort low --permission-mode bypassPermissions --add-dir "+e.ticket) || !strings.Contains(got, "--output-format json --json-schema {") || strings.Contains(got, "$schema") {
		t.Errorf("claude: %s", got)
	}
	if _, _, err := e.runStep(t, "02", "--runner", "codex"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(launched[1], " ")
	for _, s := range []string{"codex exec -m gpt-6-astra", `-c model_reasoning_effort="xhigh"`, "--sandbox workspace-write", "--json --output-schema ", "contract.codex.schema.json -o ", ".1.final.json -C ", " -"} {
		if !strings.Contains(got, s) {
			t.Errorf("codex missing %q: %s", s, got)
		}
	}
	// config: runner and model override
	w(t, filepath.Join(e.root, "rg", "config.json"), `{"vault":{"root":"`+filepath.ToSlash(filepath.Join(e.root, "vault"))+`"},"data":"`+
		filepath.ToSlash(filepath.Join(e.root, "data"))+`","profiles":{"p":{"main":"pm","resolver":{"workflow":"`+filepath.ToSlash(e.wf)+
		`","runner":"codex","models":{"codex":{"balanced":"custom-m"}}}}},"active":["p"]}`)
	if _, _, err := e.runStep(t, "01"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(launched[2], " "); !strings.HasPrefix(got, "codex exec -m custom-m") {
		t.Errorf("override: %s", got)
	}
	if _, _, err := e.runStep(t, "01", "--runner", "bogus"); err == nil {
		t.Error("unknown runner accepted")
	}
}

func TestChildEnv(t *testing.T) {
	got := childEnv([]string{"PATH=x", "BUN_INSPECT=ws://127.0.0.1:9220/a", "BUN_INSPECT_NOTIFY=unix://b", "BUN_INSPECT_CONNECT_TO=c", "BUN_CONFIG=1"})
	if strings.Join(got, " ") != "PATH=x BUN_CONFIG=1" {
		t.Errorf("got %v", got)
	}
}

func TestValidatorUnavailable(t *testing.T) {
	setup(t)
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if got := validateContract(&target{}); got != "validator unavailable: node not found" {
		t.Errorf("no node: %q", got)
	}
	lookPath = func(string) (string, error) { return "node", nil }
	if got := validateContract(&target{}); !strings.HasPrefix(got, "validator unavailable: script not found") {
		t.Errorf("no script: %q", got)
	}
}

func TestUnavailableValidatorFailsStep(t *testing.T) {
	e := setup(t)
	validate = validateContract
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	w(t, e.contract("01-plan"), `{"gates":{}}`)
	fakeContract = `{"gates":{}}`
	out, code, err := e.runStep(t, "01")
	if err != nil || code != 1 || !strings.Contains(out, "cause: validator unavailable: node not found") {
		t.Fatalf("code %d err %v out:\n%s", code, err, out)
	}
}
