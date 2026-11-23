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

func (e *env) runs() string { return filepath.Join(e.root, "data", "p", "runs", "T-1") }

func (e *env) runLog(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := cmdLog(append([]string{"--profile", "p", "--ticket", "T-1"}, args...), &out)
	return out.String(), err
}

const (
	callLine   = `{"type":"assistant","timestamp":"2026-11-18T14:23:04Z","message":{"id":"m1","content":[{"type":"tool_use","id":"u1","name":"Bash","input":{"command":"git status"}}]}}`
	resultLine = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u1","content":"a\nb\nc\nd\ne\nf\ng\nh\ni\nj"}]}}`
	pendLine   = `{"type":"assistant","timestamp":"2026-11-18T14:23:09Z","message":{"id":"m2","content":[{"type":"tool_use","id":"u2","name":"Bash","input":{"command":"sleep 9"}}]}}`
	textLine   = `{"type":"assistant","timestamp":"2026-11-18T14:23:15Z","message":{"id":"m3","content":[{"type":"text","text":"done here"}]}}`
)

// attempt fakes the files of one launch; transcript lines are optional.
func (e *env) attempt(t *testing.T, key string, n int, lines ...string) string {
	t.Helper()
	base := filepath.Join(e.runs(), key+"."+string(rune('0'+n)))
	w(t, base+".prompt.md", "prompt")
	if lines != nil {
		tr := filepath.Join(e.root, key+"."+string(rune('0'+n))+".jsonl")
		w(t, tr, strings.Join(lines, "\n")+"\n")
		w(t, base+".state.json", `{"transcript":`+mustJSON(filepath.ToSlash(tr))+`}`)
	}
	return base
}

func TestLogSelection(t *testing.T) {
	e := setup(t)
	if _, err := e.runLog(t); err == nil || !strings.Contains(err.Error(), "no worker runs for T-1") {
		t.Fatalf("got %v", err)
	}
	a := e.attempt(t, "00-intake", 1)
	b := e.attempt(t, "01-plan", 1)
	c := e.attempt(t, "01-plan", 2)
	w(t, filepath.Join(e.runs(), "02-code.dry-run.prompt.md"), "x")
	now := time.Now()
	for i, p := range []string{a, b, c} {
		ts := now.Add(time.Duration(i-5) * time.Minute)
		os.Chtimes(p+".prompt.md", ts, ts)
	}
	// the dry run is the newest file but is not an attempt
	out, err := e.runLog(t)
	if err != nil || !strings.HasPrefix(out, "01-plan · attempt 2 · running · T-1\n") {
		t.Fatalf("latest: %q %v", out, err)
	}
	if out, _ = e.runLog(t, "--step", "01", "--attempt", "1"); !strings.HasPrefix(out, "01-plan · attempt 1 · ended") { // attempt 2 exists
		t.Errorf("--attempt: %q", out)
	}
	if out, _ = e.runLog(t, "--step", "00"); !strings.HasPrefix(out, "00-intake · attempt 1") {
		t.Errorf("--step: %q", out)
	}
	if _, err = e.runLog(t, "--step", "01", "--attempt", "7"); err == nil {
		t.Error("missing attempt accepted")
	}
	if _, err = e.runLog(t, "--step", "02"); err == nil {
		t.Error("dry run counted as a run")
	}
}

func TestLogText(t *testing.T) {
	e := setup(t)
	base := e.attempt(t, "01-plan", 1, callLine, resultLine, pendLine, textLine)
	w(t, base+".err.txt", "boom\n")
	out, err := e.runLog(t, "--step", "01")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"transcript: ", "Bash   git status", "│ a\n", "│ c\n", "… 4 more lines …", "│ h\n", "│ j\n", "sleep 9", "│ (running)", "› done here", "stderr:\nboom"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in:\n%s", s, out)
		}
	}
	if strings.Contains(out, "│ d\n") {
		t.Errorf("middle lines shown:\n%s", out)
	}
	full, _ := e.runLog(t, "--step", "01", "--full")
	if strings.Contains(full, "more lines") || !strings.Contains(full, "│ d\n") {
		t.Errorf("--full:\n%s", full)
	}
	w(t, base+".result.json", `{"status":"fail","cause":"no contract written","ended":"x"}`)
	if out, _ = e.runLog(t, "--step", "01"); !strings.HasPrefix(out, "01-plan · attempt 1 · fail: no contract written · T-1\n") {
		t.Errorf("finished header: %q", out)
	}
}

func TestLogJSON(t *testing.T) {
	e := setup(t)
	base := e.attempt(t, "01-plan", 2, callLine, resultLine, pendLine, textLine)
	e.attempt(t, "01-plan", 1)
	type reply struct {
		Step     string
		Attempt  int
		Attempts int
		Finished bool
		Status   string
		Events   []map[string]any
		Total    int
		Stderr   string
	}
	get := func(args ...string) reply {
		out, err := e.runLog(t, append([]string{"--step", "01", "--json"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var r reply
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return r
	}
	r := get()
	if r.Step != "01-plan" || r.Attempt != 2 || r.Attempts != 2 || r.Finished || r.Total != 3 || len(r.Events) != 3 {
		t.Fatalf("shape: %+v", r)
	}
	if v, ok := r.Events[1]["output"]; !ok || v != nil {
		t.Errorf("pending output must be null: %v", r.Events[1])
	}
	// since 3 = total: the pending event at 1 still comes back
	if r = get("--since", "3"); len(r.Events) != 2 || r.Events[0]["input"] != "sleep 9" {
		t.Errorf("pending rule: %+v", r.Events)
	}
	if r = get("--since", "2"); len(r.Events) != 2 {
		t.Errorf("since 2: %+v", r.Events)
	}
	// nothing pending: since total returns no events, as [] not null
	w(t, filepath.Join(e.root, "01-plan.2.jsonl"), strings.Join([]string{callLine, resultLine, textLine}, "\n")+"\n")
	w(t, base+".result.json", `{"status":"done","cause":"","ended":"x"}`)
	out, _ := e.runLog(t, "--step", "01", "--json", "--since", "2")
	if !strings.Contains(out, `"events":[]`) || !strings.Contains(out, `"finished":true`) || !strings.Contains(out, `"status":"done"`) || !strings.Contains(out, `"total":2`) {
		t.Errorf("finished: %s", out)
	}
}

func TestLogFollowStops(t *testing.T) {
	e := setup(t)
	old := pollEvery
	pollEvery = 10 * time.Millisecond
	t.Cleanup(func() { pollEvery = old })
	base := e.attempt(t, "01-plan", 1, callLine, resultLine)
	tr := filepath.Join(e.root, "01-plan.1.jsonl")
	go func() {
		time.Sleep(50 * time.Millisecond)
		w(t, tr, strings.Join([]string{callLine, resultLine, pendLine, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u2","content":"late"}]}}`, textLine}, "\n")+"\n")
		time.Sleep(50 * time.Millisecond)
		w(t, base+".result.json", `{"status":"done","cause":"","ended":"x"}`)
	}()
	var out bytes.Buffer
	finished := make(chan error, 1)
	go func() {
		finished <- cmdLog([]string{"--profile", "p", "--ticket", "T-1", "--step", "01", "--follow"}, &out)
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("follow did not stop")
	}
	s := out.String()
	if strings.Count(s, "git status") != 1 || strings.Count(s, "sleep 9") != 1 || !strings.Contains(s, "│ late") || !strings.Contains(s, "› done here") {
		t.Errorf("follow output:\n%s", s)
	}
	if strings.Contains(s, "(running)") || !strings.HasSuffix(s, "01-plan · attempt 1 · done\n") {
		t.Errorf("follow end:\n%s", s)
	}
}

func TestRunWritesResultAndLogLine(t *testing.T) {
	e := setup(t)
	w(t, e.contract("01-plan"), `{"gates":{}}`) // the fake worker needs the folder
	old := time.Now().Add(-time.Hour)
	os.Chtimes(e.contract("01-plan"), old, old)
	fakeContract = `{"gates":{}}`
	out, _, err := e.runStep(t, "01")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "log: step log --ticket T-1 --step 01 --attempt 1") || strings.Contains(out, "output:") {
		t.Errorf("summary:\n%s", out)
	}
	b, err := os.ReadFile(filepath.Join(e.runs(), "01-plan.1.result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r struct{ Status, Cause, Ended string }
	if json.Unmarshal(b, &r) != nil || r.Status != "done" {
		t.Fatalf("result: %s", b)
	}
	if _, err := time.Parse(time.RFC3339, r.Ended); err != nil {
		t.Errorf("ended: %v", err)
	}
	os.Chtimes(e.contract("01-plan"), old, old)
	fakeContract = ""
	if _, _, err = e.runStep(t, "01"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(e.runs(), "01-plan.2.result.json"))
	if !strings.Contains(string(b), `"cause":"no structured output and no contract written"`) {
		t.Errorf("fail result: %s", b)
	}
}

// Runs from before result.json: the worker's final output or a later attempt
// ends them, so the viewer stops polling.
func TestLogEndedWithoutResult(t *testing.T) {
	e := setup(t)
	e.attempt(t, "01-plan", 1, callLine)
	e.attempt(t, "01-plan", 2, callLine)
	base := e.attempt(t, "01-plan", 3, callLine)
	for _, c := range []struct{ args, want string }{{"1", "· ended"}, {"3", "· running"}} {
		out, err := e.runLog(t, "--step", "01", "--attempt", c.args)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("attempt %s: want %q, got %v\n%s", c.args, c.want, err, out)
		}
	}
	for _, final := range []string{`{"type":"result","subtype":"success"}`, `{"type":"turn.completed"}`} {
		w(t, base+".out.jsonl", final+"\n")
		if out, _ := e.runLog(t, "--step", "01"); !strings.Contains(out, "· ended") {
			t.Errorf("%s: not ended\n%s", final, out)
		}
	}
}

// From any directory: the key alone finds its profile by ticket pattern, and
// no key at all shows the latest run of any ticket.
func TestLogFromAnywhere(t *testing.T) {
	e := setup(t)
	slash := filepath.ToSlash
	w(t, filepath.Join(e.root, "rg", "config.json"), `{"schema":1,"vault":{"root":"`+slash(filepath.Join(e.root, "vault"))+`"},"data":"`+
		slash(filepath.Join(e.root, "data"))+`","profiles":{"p":{"main":"pm","ticketPattern":"T-[0-9]+"}},"active":["p"]}`)
	t.Chdir(t.TempDir())
	e.attempt(t, "01-plan", 1, callLine)
	old := filepath.Join(e.root, "data", "p", "runs", "T-2", "00-intake.1.prompt.md")
	w(t, old, "prompt")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cmdLog([]string{"t-1", "--step", "01"}, &out); err != nil || !strings.HasPrefix(out.String(), "01-plan · attempt 1") {
		t.Errorf("positional key: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := cmdLog(nil, &out); err != nil || !strings.HasPrefix(out.String(), "01-plan · attempt 1") {
		t.Errorf("latest of any ticket: %v\n%s", err, out.String())
	}
	if err := cmdLog([]string{"OTHER-1"}, &out); err == nil || !strings.Contains(err.Error(), "no profile for OTHER-1") {
		t.Errorf("unknown key: %v", err)
	}
}
