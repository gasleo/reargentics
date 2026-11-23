package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreflightBlocksStep(t *testing.T) {
	e := setup(t)
	var gotStep string
	preflight = func(tg *target, profile string) []string {
		gotStep = tg.step().ID
		return []string{"env API_EMAIL     missing  set it in .env", "env API_PASSWORD  missing  set it in .env", "l3", "l4", "l5", "l6", "l7"}
	}
	fakeContract = `{"gates":{}}`
	out, code, err := e.runStep(t, "01")
	if err != nil || code != 1 {
		t.Fatalf("code %d err %v out:\n%s", code, err, out)
	}
	if gotStep != "01" {
		t.Errorf("preflight ran for step %q", gotStep)
	}
	for _, s := range []string{"status: blocked", "API_EMAIL"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in:\n%s", s, out)
		}
	}
	if strings.Contains(out, "l7") {
		t.Errorf("more than %d preflight lines:\n%s", maxPreflight, out)
	}
	if len(launched) != 0 || hasEvent("step.start") {
		t.Errorf("launched %v events %v", launched, events)
	}
	var block []string
	for _, ev := range events {
		if len(ev) > 1 && ev[1] == "block" {
			block = ev
		}
	}
	if len(block) < 5 || !strings.Contains(block[5], `"cause":"environment"`) || !strings.Contains(block[5], `"detail":"preflight step 01: env API_EMAIL missing set it in .env"`) {
		t.Errorf("block event: %v", block)
	}
	if _, err := os.Stat(filepath.Join(e.root, "data", "p", "runs", "T-1", "01-plan.1.prompt.md")); err == nil {
		t.Error("an attempt was started")
	}
}

func TestPreflightNotRunOnDryRun(t *testing.T) {
	e := setup(t)
	preflight = func(*target, string) []string { t.Error("preflight ran on --dry-run"); return nil }
	if _, code, err := e.runStep(t, "01", "--dry-run"); err != nil || code != 0 {
		t.Fatal(code, err)
	}
}

func TestPreflightPassesProfileAndStep(t *testing.T) {
	e := setup(t)
	ran := false
	preflight = func(tg *target, profile string) []string {
		ran = profile == "p" && tg.ticket == "T-1"
		return nil
	}
	w(t, e.contract("01-plan"), `{"gates":{}}`)
	fakeContract = `{"gates":{}}`
	if _, code, err := e.runStep(t, "01"); err != nil || code != 0 || !ran {
		t.Fatalf("code %d err %v ran %v", code, err, ran)
	}
}

func TestRunPreflightUnavailable(t *testing.T) {
	e := setup(t)
	tg, err := resolve("p", "T-1", "01", e.root)
	if err != nil {
		t.Fatal(err)
	}
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if got := runPreflight(tg, ""); len(got) != 1 || got[0] != "preflight unavailable: node not found" {
		t.Errorf("no node: %v", got)
	}
	lookPath = func(string) (string, error) { return "node", nil }
	if got := runPreflight(tg, ""); len(got) != 1 || !strings.HasPrefix(got[0], "preflight unavailable: script not found") {
		t.Errorf("no script: %v", got)
	}
}
