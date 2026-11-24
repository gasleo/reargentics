package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const loopWorkflowJSON = `{"steps":[
{"id":"00","slug":"intake","name":"Intake","model":"fast","effort":"low","budget":{"context":50000,"calls":20}},
{"id":"01","slug":"plan","name":"Plan","model":"balanced","effort":"high","budget":{"context":200000,"calls":100}},
{"id":"02","slug":"code","name":"Code","model":"frontier","effort":"xhigh","budget":{"context":200000,"calls":100}}],
"loops":[{"id":"build","implement":"01","review":["02"],"max_iterations":%d}]}`

// fakeStep is what the stubbed worker of one launch leaves.
type fakeStep struct{ status, contract string }

type loopEnv struct {
	*env
	steps    []fakeStep
	ran      []string // step ids, in order
	runners  []string // runner of each launch, in order
	prompts  []*loopPrompt
	checkQ   []bool // result of each check run, in order
	checkRun int
}

func loopSetup(t *testing.T, max int) *loopEnv {
	e := setup(t)
	w(t, filepath.Join(e.wf, "workflow.json"), fmt.Sprintf(loopWorkflowJSON, max))
	le := &loopEnv{env: e}
	oldRun, oldCheck, oldRev, oldFork := runStep, runCheck, revisionOf, forkPointOf
	runStep = func(o runOpts) (stepRun, error) {
		if len(le.steps) == 0 {
			t.Fatalf("unexpected launch of step %s", o.t.step().ID)
		}
		f := le.steps[0]
		le.steps = le.steps[1:]
		le.ran = append(le.ran, o.t.step().ID)
		le.runners = append(le.runners, o.runner)
		le.prompts = append(le.prompts, o.loop)
		if f.contract != "" {
			w(t, o.t.contract, f.contract)
		}
		r := stepRun{status: f.status, head: "step " + o.t.key(), brief: []string{"status: " + f.status}}
		if f.status == "fail" || f.status == "blocked" {
			r.code = 1
		}
		return r, nil
	}
	runCheck = func(c check, log string) (bool, string) {
		ok := true
		if le.checkRun < len(le.checkQ) {
			ok = le.checkQ[le.checkRun]
		}
		le.checkRun++
		os.WriteFile(log, []byte("OUTPUT of "+c.ID), 0o666)
		if ok {
			return true, ""
		}
		return false, "boom in " + c.ID
	}
	revisionOf = func(string) string { return "" }
	forkPointOf = func(string) string { return "" }
	t.Cleanup(func() { runStep, runCheck, revisionOf, forkPointOf = oldRun, oldCheck, oldRev, oldFork })
	return le
}

func (le *loopEnv) impl(checks bool, addressed ...string) fakeStep {
	c := map[string]any{"step": "01-plan", "ticket": "T-1", "addressed": addressed}
	if checks {
		c["checks"] = []check{{ID: "unit", Cwd: filepath.ToSlash(le.root), Run: "go test"}}
	}
	return fakeStep{"done", mustJSON(c)}
}

func reviewStep(findings ...map[string]any) fakeStep {
	return fakeStep{"done", mustJSON(map[string]any{"step": "02-code", "ticket": "T-1", "findings": findings})}
}

func (le *loopEnv) loop(t *testing.T, extra ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code, err := run(append([]string{"loop", "--profile", "p", "--ticket", "T-1", "--cwd", le.root}, extra...), &out)
	if err != nil {
		t.Fatalf("step loop: %v", err)
	}
	return out.String(), code
}

func (le *loopEnv) finding(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	_, err := run(append([]string{"finding"}, append(args, "--profile", "p", "--ticket", "T-1")...), &out)
	return out.String(), err
}

func (le *loopEnv) state(t *testing.T) loopState {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(le.ticket, "resolver", "loop-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st loopState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func (le *loopEnv) wantRan(t *testing.T, want ...string) {
	t.Helper()
	if strings.Join(le.ran, ",") != strings.Join(want, ",") {
		t.Fatalf("steps ran %v, want %v", le.ran, want)
	}
}

func finding1(sev, issue string) map[string]any {
	return map[string]any{"severity": sev, "issue": issue, "where": "a.go:3"}
}

func TestLoopToAccepted(t *testing.T) {
	le := loopSetup(t, 3)
	revisionOf = func(string) string { return "abc123+dirty:ff" }
	forkPointOf = func(string) string { return "fork999" }
	le.steps = []fakeStep{
		le.impl(true),       // it 1: check fails
		le.impl(true, "F1"), // it 2: check passes, review finds a blocker
		reviewStep(finding1("blocker", "nil deref")),
		le.impl(true, "F2"), // it 3: check passes, review closes it
		reviewStep(map[string]any{"id": "F2", "severity": "blocker", "issue": "nil deref", "status": "closed"}),
	}
	le.checkQ = []bool{false, true, true}
	out, code := le.loop(t)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	le.wantRan(t, "01", "01", "02", "01", "02")
	st := le.state(t)
	if st.Phase != "accepted" || st.Iteration != 3 {
		t.Fatalf("phase %s iteration %d", st.Phase, st.Iteration)
	}
	for _, f := range st.Findings {
		if f.Status != "closed" {
			t.Errorf("finding %s is %s", f.ID, f.Status)
		}
	}
	if len(st.Findings) != 2 || st.Findings[0].Source != "check:unit" || st.Findings[1].Source != "review:02" || st.Findings[1].Closed != 3 {
		t.Errorf("findings: %+v", st.Findings)
	}
	if got := st.History[0].OpenBlockers; len(got) != 1 || got[0] != "F1" {
		t.Errorf("history 1 open blockers %v", got)
	}
	if st.History[0].Checks[0].Status != "fail" || st.History[1].Checks[0].Status != "pass" {
		t.Errorf("check history: %+v", st.History)
	}
	if len(st.Base) == 0 {
		t.Error("no base recorded")
	}
	for _, v := range st.Base {
		if v != "abc123" && v != "fork999" {
			t.Errorf("base %v", st.Base)
		}
	}
	for _, v := range st.History[0].Revision {
		if v != "abc123+dirty:ff" {
			t.Errorf("revision %v", st.History[0].Revision)
		}
	}
	if !strings.Contains(out, "loop build · iteration 3 · phase accepted") || !strings.Contains(out, "continue with the next step") {
		t.Errorf("summary:\n%s", out)
	}
	if n := strings.Count(out, "\n"); n > maxLines {
		t.Errorf("%d lines", n)
	}
	// The iteration-2 implement prompt carries the check finding and its output.
	if p := le.prompts[1]; !p.pathOnly || !strings.Contains(p.section, "Iteration 2 of 3") || !strings.Contains(p.section, "F1 [blocker]") || !strings.Contains(p.section, "boom in unit") {
		t.Errorf("implement 2 section:\n%s", p.section)
	}
	if p := le.prompts[0]; p.pathOnly {
		t.Error("iteration 1 must inline the step's contract")
	}
	// The last review verifies what was addressed, against the base.
	if s := le.prompts[4].section; !strings.Contains(s, "Addressed, to verify") || !strings.Contains(s, "F2") || !strings.Contains(s, "abc123") {
		t.Errorf("review section:\n%s", s)
	}
	for _, typ := range []string{`"loop.phase"`, `"loop.accepted"`} {
		found := false
		for _, ev := range events {
			if len(ev) > 3 && ev[1] == "note" && strings.Contains(ev[len(ev)-1], typ) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %s event", typ)
		}
	}
}

func TestLoopMaxIterations(t *testing.T) {
	le := loopSetup(t, 2)
	le.steps = []fakeStep{le.impl(true), le.impl(true)}
	le.checkQ = []bool{false, false}
	out, code := le.loop(t)
	st := le.state(t)
	if code != 0 || st.Phase != "escalated" || st.Escalation != "max iterations" || st.Iteration != 2 {
		t.Fatalf("code %d, %+v\n%s", code, st, out)
	}
	if !strings.Contains(out, "escalated: max iterations") || !strings.Contains(out, "blocker F1: boom in unit") || !strings.Contains(out, "ask the user") {
		t.Errorf("summary:\n%s", out)
	}
	// An escalated loop does nothing until the user decides.
	if _, code := le.loop(t); code != 0 || len(le.ran) != 2 {
		t.Errorf("rerun launched steps: %v", le.ran)
	}
}

func TestLoopNoProgressAndExtend(t *testing.T) {
	le := loopSetup(t, 5)
	le.steps = []fakeStep{le.impl(true), le.impl(true)}
	le.checkQ = []bool{false, false}
	le.loop(t)
	st := le.state(t)
	if st.Phase != "escalated" || st.Escalation != "no progress: same blockers F1" || st.Iteration != 2 {
		t.Fatalf("%+v", st)
	}

	// After --extend the same blocker does not escalate right away: the
	// iteration that follows compares only with its own successor.
	le.steps = []fakeStep{le.impl(true), le.impl(true)}
	le.checkQ, le.checkRun = []bool{false, false}, 0
	le.loop(t, "--extend", "2")
	st = le.state(t)
	if st.MaxIterations != 7 || st.Iteration != 4 || st.Phase != "escalated" || !strings.HasPrefix(st.Escalation, "no progress") || len(le.ran) != 4 {
		t.Fatalf("after extend: %+v (ran %v)", st, le.ran)
	}

	if _, err := run([]string{"loop", "--profile", "p", "--ticket", "T-1", "--cwd", le.root, "--extend", "1", "--loop", "nope"}, &bytes.Buffer{}); err == nil {
		t.Error("unknown loop")
	}
}

func TestLoopExtendNeedsEscalation(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{{"waiting", ""}}
	le.loop(t)
	if _, err := run([]string{"loop", "--profile", "p", "--ticket", "T-1", "--cwd", le.root, "--extend", "1"}, &bytes.Buffer{}); err == nil {
		t.Error("extend of a loop that is not escalated must fail")
	}
}

func TestLoopNoChecksIsABlocker(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(false), le.impl(true), reviewStep()}
	out, code := le.loop(t)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	le.wantRan(t, "01", "01", "02")
	st := le.state(t)
	if st.Phase != "accepted" || st.Findings[0].Source != "check:none" || st.Findings[0].Status != "closed" {
		t.Fatalf("%+v", st)
	}
	if !strings.Contains(le.prompts[1].section, "declare deterministic checks") {
		t.Errorf("section:\n%s", le.prompts[1].section)
	}
}

func TestLoopReviewDoesNotRunOnRedBuild(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), le.impl(true)}
	le.checkQ = []bool{false, false, false}
	le.loop(t)
	for _, id := range le.ran {
		if id == "02" {
			t.Fatal("the review ran on a failing check")
		}
	}
}

func TestLoopUnverifiedAddressedStaysOpen(t *testing.T) {
	le := loopSetup(t, 4)
	le.steps = []fakeStep{
		le.impl(true), reviewStep(finding1("blocker", "x")),
		le.impl(true, "F1"), reviewStep(finding1("blocker", "y")), // no verdict on F1
		le.impl(true, "F1", "F2"), reviewStep(
			map[string]any{"id": "F1", "severity": "blocker", "issue": "x", "status": "closed"},
			map[string]any{"id": "F2", "severity": "blocker", "issue": "y", "status": "closed"}),
	}
	le.loop(t)
	st := le.state(t)
	if st.Phase != "accepted" || st.Iteration != 3 {
		t.Fatalf("phase %s iteration %d", st.Phase, st.Iteration)
	}
	if got := st.History[1].OpenBlockers; strings.Join(got, ",") != "F1,F2" {
		t.Errorf("an unverified fix must stay a blocker: %v", got)
	}
}

func TestLoopDisputedEscalates(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{
		le.impl(true), reviewStep(finding1("blocker", "x")),
		le.impl(true), reviewStep(map[string]any{"id": "F1", "severity": "blocker", "issue": "x", "status": "disputed"}),
	}
	le.loop(t)
	if st := le.state(t); st.Phase != "escalated" || st.Escalation != "disputed: F1" {
		t.Fatalf("phase %s escalation %q", st.Phase, st.Escalation)
	}
}

func TestLoopMinorDoesNotBlock(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), reviewStep(finding1("minor", "naming"), finding1("major", "dup"))}
	le.loop(t)
	if st := le.state(t); st.Phase != "accepted" || len(st.Findings) != 2 {
		t.Fatalf("%+v", st)
	}
}

func TestLoopReviewRunner(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), reviewStep()}
	le.loop(t, "--runner", "claude", "--review-runner", "codex")
	if got := strings.Join(le.runners, ","); got != "claude,codex" {
		t.Fatalf("runners %s, want claude,codex", got)
	}

	le = loopSetup(t, 3)
	w(t, filepath.Join(le.wf, "workflow.json"), strings.Replace(fmt.Sprintf(loopWorkflowJSON, 3), `"max_iterations"`, `"review_runners":{"02":"codex"},"max_iterations"`, 1))
	le.steps = []fakeStep{le.impl(true), reviewStep()}
	le.loop(t)
	if got := strings.Join(le.runners, ","); got != ",codex" {
		t.Fatalf("runners %q, want the default for implement and codex from review_runners for 02", got)
	}
}

func TestLoopPartialReviewWithBlockerGoesToImplement(t *testing.T) {
	le := loopSetup(t, 3)
	partial := reviewStep(finding1("blocker", "plural lost"))
	partial.status = "partial"
	le.steps = []fakeStep{le.impl(true), partial, le.impl(true, "F1"),
		reviewStep(map[string]any{"id": "F1", "severity": "blocker", "issue": "plural lost", "status": "closed"})}
	le.checkQ = []bool{true, true}
	out, code := le.loop(t)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	le.wantRan(t, "01", "02", "01", "02")
	if st := le.state(t); st.Phase != "accepted" {
		t.Fatalf("phase %s", st.Phase)
	}

	le = loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), {"partial", mustJSON(map[string]any{"step": "02-code", "ticket": "T-1"})}}
	le.loop(t)
	if st := le.state(t); st.Phase != "review" {
		t.Fatalf("a partial review without blockers must stop to resume, phase %s", st.Phase)
	}
}

func TestLoopPartialImplementThatCoversBlockersGoesOn(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), reviewStep(finding1("blocker", "nil deref")), {"waiting", `{"step":"01-plan","ticket":"T-1"}`}}
	le.checkQ = []bool{true, true}
	le.loop(t)
	partial := le.impl(true, "F1")
	partial.status = "partial"
	le.steps = []fakeStep{partial, reviewStep(map[string]any{"id": "F1", "severity": "blocker", "issue": "nil deref", "status": "closed"})}
	out, code := le.loop(t)
	if code != 0 || le.state(t).Phase != "accepted" {
		t.Fatalf("code %d phase %s\n%s", code, le.state(t).Phase, out)
	}

	le = loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), reviewStep(finding1("blocker", "nil deref")), {"waiting", `{"step":"01-plan","ticket":"T-1"}`}}
	le.checkQ = []bool{true}
	le.loop(t)
	partial = le.impl(true)
	partial.status = "partial"
	le.steps = []fakeStep{partial}
	le.loop(t)
	if st := le.state(t); st.Phase != "implement" {
		t.Fatalf("a partial implement that leaves a blocker unaddressed must stop, phase %s", st.Phase)
	}
}

func TestLoopStopsAndResumes(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{{"waiting", `{"step":"01-plan","ticket":"T-1"}`}}
	out, code := le.loop(t)
	if code != 0 || !strings.Contains(out, "next: answer the gate") || le.state(t).Phase != "implement" {
		t.Fatalf("waiting: code %d\n%s", code, out)
	}
	le.steps = []fakeStep{{"fail", ""}}
	if out, code = le.loop(t); code != 1 || !strings.Contains(out, "next: fix the cause") {
		t.Fatalf("fail: code %d\n%s", code, out)
	}
	// Rerunning resumes the same phase, then goes on.
	le.steps = []fakeStep{le.impl(true), {"partial", ""}}
	out, code = le.loop(t)
	le.wantRan(t, "01", "01", "01", "02")
	if st := le.state(t); code != 0 || st.Phase != "review" || !strings.Contains(out, "resumes this phase") {
		t.Fatalf("partial review: code %d, phase %s\n%s", code, st.Phase, out)
	}
	le.steps = []fakeStep{reviewStep()}
	le.loop(t)
	if st := le.state(t); st.Phase != "accepted" || st.Iteration != 1 {
		t.Fatalf("%+v", st)
	}
}

func TestLoopGuardrailsAndChecksUpsert(t *testing.T) {
	le := loopSetup(t, 3)
	g := func(c string) fakeStep {
		return fakeStep{"done", `{"step":"01-plan","ticket":"T-1","guardrails":["never retry the migration","` + c + `"],"checks":[{"id":"unit","cwd":"` + filepath.ToSlash(le.root) + `","run":"` + c + `"}]}`}
	}
	le.steps = []fakeStep{g("run-a"), g("run-b"), reviewStep()}
	le.checkQ = []bool{false, true}
	le.loop(t)
	st := le.state(t)
	if len(st.Checks) != 1 || st.Checks[0].Run != "run-b" {
		t.Errorf("checks upserted by id: %+v", st.Checks)
	}
	if len(st.Guardrails) != 3 {
		t.Errorf("guardrails deduplicated: %v", st.Guardrails)
	}
	if s := le.prompts[2].section; !strings.Contains(s, "never retry the migration") {
		t.Errorf("review section lacks the guardrails:\n%s", s)
	}
}

func TestLoopSections(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", 500)
	log := filepath.Join(dir, "unit.log")
	os.WriteFile(log, []byte(strings.Repeat("a", 2000)+"THE-END"), 0o666)
	st := &loopState{Loop: "build", Iteration: 2, MaxIterations: 3, Base: map[string]string{"r": "sha1"},
		History:    []iterationLog{{Iteration: 1, Checks: []checkResult{{ID: "unit", Status: "fail", Log: log}}}},
		Guardrails: []string{"no retries"}}
	for i := 0; i < 50; i++ {
		st.add(finding{Source: "user", Severity: "blocker", Issue: long})
	}
	tg := &target{contract: filepath.Join(dir, "none.json")}
	s := implementSection(st, tg)
	if n := strings.Count(s, "\n- F"); n != maxPromptFindings {
		t.Errorf("%d findings listed", n)
	}
	for _, want := range []string{"Iteration 2 of 3", "and 10 more", "THE-END", "no retries", "unit: fail, log "} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(s, strings.Repeat("x", issueLine)) {
		t.Error("a finding is not bounded")
	}
	if strings.Contains(s, strings.Repeat("a", promptTail+1)) {
		t.Error("log tail over the limit")
	}
	for i := 0; i < 3; i++ {
		st.Findings[i].Status = "addressed"
	}
	r := reviewSection(st, tg)
	if !strings.Contains(r, "since base `sha1`") || !strings.Contains(r, "Do not modify code") || !strings.Contains(r, "Addressed, to verify:\n- F1") || !strings.Contains(r, "Other open findings:\n- F4") {
		t.Errorf("review section:\n%s", r)
	}
}

func TestLoopPromptOwnContract(t *testing.T) {
	e := setup(t)
	w(t, e.contract("01-plan"), `{"step":"01-plan","marker":"MINE","gates":{"scope":{"status":"answered","value":"narrow"}}}`)
	tg, err := resolve("p", "T-1", "01", e.root)
	if err != nil {
		t.Fatal(err)
	}
	st := &loopState{Iteration: 2, MaxIterations: 3}
	sec := implementSection(st, tg)
	p, err := buildPromptLoop(tg, tg.step(), "COORDINATOR-TEXT", "claude", &loopPrompt{section: sec, pathOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p, "MINE") || !strings.Contains(p, filepath.ToSlash(e.contract("01-plan"))) || !strings.Contains(p, "Read it only if you need it") {
		t.Errorf("own contract not replaced by its path:\n%s", p)
	}
	if strings.Contains(p, "COORDINATOR-TEXT") || !strings.Contains(p, "## Loop\n\nIteration 2 of 3") || !strings.Contains(p, "gate scope: narrow") {
		t.Errorf("loop section:\n%s", p)
	}
	first, _ := buildPromptLoop(tg, tg.step(), "", "claude", &loopPrompt{section: sec})
	if !strings.Contains(first, "MINE") || !strings.Contains(first, "## Loop") {
		t.Error("iteration 1 inlines the contract and adds the Loop section")
	}
	plain, _ := buildPrompt(tg, tg.step(), "", "claude")
	if strings.Contains(plain, "## Loop") {
		t.Error("step run has no Loop section")
	}
}

// The loop through the real launcher: the fake runner writes the contract.
func TestLoopThroughLauncher(t *testing.T) {
	le := loopSetup(t, 3)
	runStep = launchStep
	os.MkdirAll(filepath.Join(le.ticket, "resolver"), 0o777) // the fake worker writes the file itself
	fakeContract = mustJSON(map[string]any{"step": "01-plan", "ticket": "T-1",
		"checks": []check{{ID: "unit", Cwd: filepath.ToSlash(le.root), Run: "go test"}}})
	out, code := le.loop(t)
	if code != 0 || !strings.Contains(out, "phase accepted") {
		t.Fatalf("code %d\n%s", code, out)
	}
	b, err := os.ReadFile(filepath.Join(le.root, "data", "p", "runs", "T-1", "01-plan.1.prompt.md"))
	if err != nil || !strings.Contains(string(b), "## Loop") || strings.Contains(string(b), "## New context") {
		t.Errorf("implement prompt: %v\n%s", err, b)
	}
	if len(launched) != 2 || !hasEvent("step.start") {
		t.Errorf("launches %d", len(launched))
	}
}

func TestExecCheck(t *testing.T) {
	if _, err := lookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "c.log")
	if ok, _ := execCheck(check{ID: "a", Cwd: dir, Run: "echo fine"}, log); !ok {
		t.Error("exit 0 must pass")
	}
	ok, tail := execCheck(check{ID: "b", Cwd: dir, Run: "echo boom; exit 3"}, log)
	if ok || !strings.Contains(tail, "boom") {
		t.Errorf("ok %v tail %q", ok, tail)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "boom") {
		t.Error("full output not in the log")
	}
}

func TestPickLoop(t *testing.T) {
	tg := &target{}
	if _, err := pickLoop(tg, ""); err == nil {
		t.Error("no loops")
	}
	tg.loops = []loopDef{{ID: "a"}, {ID: "b"}}
	if _, err := pickLoop(tg, ""); err == nil || !strings.Contains(err.Error(), "a, b") {
		t.Errorf("ambiguous: %v", err)
	}
	if l, err := pickLoop(tg, "b"); err != nil || l.ID != "b" {
		t.Errorf("%v", err)
	}
}

func TestRepoKeyIgnoresSpelling(t *testing.T) {
	dir := t.TempDir()
	if exec.Command("git", "-C", dir, "init", "-q").Run() != nil {
		t.Skip("git not available")
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o777); err != nil {
		t.Fatal(err)
	}
	a, b := repoKey(dir), repoKey(filepath.ToSlash(sub)+"/")
	if a != b {
		t.Errorf("same repo, different keys: %q %q", a, b)
	}
}
