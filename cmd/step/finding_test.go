package main

import (
	"strings"
	"testing"
)

func TestFindingAddReopensAcceptedLoop(t *testing.T) {
	le := loopSetup(t, 3)
	le.steps = []fakeStep{le.impl(true), reviewStep()}
	le.loop(t)
	out, err := le.finding(t, "add", "--text", "button misaligned", "--where", "ui.go:9", "--severity", "major")
	if err != nil || !strings.Contains(out, "F1") || !strings.Contains(out, "reopened at iteration 2") {
		t.Fatalf("%v\n%s", err, out)
	}
	st := le.state(t)
	f := st.Findings[0]
	if st.Phase != "implement" || st.Iteration != 2 || f.Source != "user" || f.Status != "open" || f.Severity != "major" || f.Where != "ui.go:9" {
		t.Fatalf("%+v", st)
	}
	// A user finding that is not a blocker still goes to the implementer.
	le.steps = []fakeStep{le.impl(true, "F1"), reviewStep()}
	le.loop(t)
	if s := le.prompts[2].section; !strings.Contains(s, "button misaligned") {
		t.Errorf("implement section:\n%s", s)
	}
	if le.state(t).Phase != "accepted" {
		t.Error("loop did not finish")
	}
	// Reopening an exhausted loop grants the iteration.
	le2 := loopSetup(t, 1)
	le2.steps = []fakeStep{le2.impl(true), reviewStep()}
	le2.loop(t)
	if _, err := le2.finding(t, "add", "--text", "fix it"); err != nil {
		t.Fatal(err)
	}
	if st := le2.state(t); st.Iteration != 2 || st.MaxIterations != 2 {
		t.Errorf("%+v", st)
	}
}

func TestFindingAddWithoutState(t *testing.T) {
	le := loopSetup(t, 3)
	if _, err := le.finding(t, "add", "--text", "seen by hand"); err != nil {
		t.Fatal(err)
	}
	if st := le.state(t); st.Phase != "implement" || st.Iteration != 1 || len(st.Findings) != 1 || st.Findings[0].Severity != "blocker" {
		t.Fatalf("%+v", st)
	}
	if _, err := le.finding(t, "add"); err == nil {
		t.Error("--text is required")
	}
	if _, err := le.finding(t, "add", "--text", "x", "--severity", "huge"); err == nil {
		t.Error("severity is validated")
	}
}

func TestFindingClose(t *testing.T) {
	le := loopSetup(t, 2)
	le.steps = []fakeStep{le.impl(true), reviewStep(finding1("blocker", "a")), le.impl(true), reviewStep(finding1("blocker", "b"))}
	le.loop(t)
	if st := le.state(t); st.Phase != "escalated" || len(st.blockers()) != 2 {
		t.Fatalf("%+v", st)
	}
	out, err := le.finding(t, "close", "--id", "F1", "--reason", "known and accepted")
	if err != nil || strings.Contains(out, "accepted") {
		t.Fatalf("%v\n%s", err, out)
	}
	st := le.state(t)
	if st.Findings[0].Status != "waived" || st.Findings[0].Reason != "known and accepted" || st.Phase != "escalated" {
		t.Fatalf("%+v", st)
	}
	// Waiving the last blocker of an escalated loop accepts it.
	out, err = le.finding(t, "close", "--id", "F2", "--reason", "ok")
	if err != nil || !strings.Contains(out, "loop accepted") {
		t.Fatalf("%v\n%s", err, out)
	}
	if st = le.state(t); st.Phase != "accepted" || st.Escalation != "" {
		t.Fatalf("%+v", st)
	}
	if _, err := le.finding(t, "close", "--id", "F9", "--reason", "x"); err == nil {
		t.Error("unknown finding")
	}
	if _, err := le.finding(t, "close", "--id", "F1"); err == nil {
		t.Error("--reason is required")
	}
}

func TestWaivedCheckStaysWaived(t *testing.T) {
	st := &loopState{Iteration: 2}
	st.failFinding("check:unit", "boom")
	st.Findings[0].Status = "waived"
	st.failFinding("check:unit", "boom again")
	if len(st.Findings) != 1 || st.Findings[0].Status != "waived" || st.openChecks() {
		t.Errorf("%+v", st.Findings)
	}
}
