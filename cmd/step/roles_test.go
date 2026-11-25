package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderOf(t *testing.T) {
	cases := []struct{ runner, model, want string }{
		{"claude", "opus", "anthropic"},
		{"codex", "gpt-6-sol", "openai"},
		{"antigravity", "gemini-4-argon-high", "google"},
		{"antigravity", "claude-opus-5-5-high", "anthropic"},
		{"antigravity", "gpt-oss-120b-medium", "openai"},
	}
	for _, c := range cases {
		if got := providerOf(c.runner, c.model); got != c.want {
			t.Errorf("providerOf(%s, %s) = %s, want %s", c.runner, c.model, got, c.want)
		}
	}
}

func TestRole(t *testing.T) {
	cases := []struct {
		agent, role string
		readOnly    bool
	}{
		{"", "worker", false},
		{"worker + agentes de QA", "worker", false},
		{"explorer + clasificador", "explorer", true},
		{"Researcher", "researcher", true},
	}
	for _, c := range cases {
		s := stepDef{Agent: c.agent}
		if s.role() != c.role || s.readOnly() != c.readOnly {
			t.Errorf("%q: role %s readOnly %v", c.agent, s.role(), s.readOnly())
		}
	}
}

const rolesWorkflowJSON = `{"steps":[
{"id":"00","slug":"intake","name":"Intake","model":"fast","effort":"low","budget":{"context":50000,"calls":20}},
{"id":"01","slug":"plan","name":"Plan","agent":"explorer","model":"balanced","effort":"high","budget":{"context":200000,"calls":100}},
{"id":"02","slug":"code","name":"Code","agent":"worker","model":"frontier","effort":"xhigh","budget":{"context":200000,"calls":100}}]}`

func TestReadOnlyRoleMustNotChangeTheRepo(t *testing.T) {
	cases := []struct {
		name, step string
		revs       []string
		status     string
		calls      int
	}{
		{"explorer leaves the repo alone", "01", []string{"abc", "abc"}, "done", 2},
		{"explorer edits a file", "01", []string{"abc", "abc+dirty:1234"}, "fail", 2},
		{"explorer commits", "01", []string{"abc", "def"}, "fail", 2},
		{"worker is not checked", "02", []string{"abc", "def"}, "done", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			w(t, filepath.Join(e.wf, "workflow.json"), rolesWorkflowJSON)
			calls := 0
			old := revisionOf
			revisionOf = func(string) string {
				r := c.revs[calls%len(c.revs)]
				calls++
				return r
			}
			t.Cleanup(func() { revisionOf = old })
			fakeContract = `{"gates":{}}`
			os.MkdirAll(filepath.Join(e.ticket, "resolver"), 0o777) // the fake worker writes the contract there
			out, _, err := e.runStep(t, c.step)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "status: "+c.status) || calls != c.calls {
				t.Fatalf("calls %d, out:\n%s", calls, out)
			}
			if c.status == "fail" && !strings.Contains(out, "role explorer changed the repo") {
				t.Errorf("no role cause in:\n%s", out)
			}
		})
	}
}

// The guard on a real repo: the worker overwrites a tracked file.
func TestReadOnlyRoleOnARealRepo(t *testing.T) {
	for _, c := range []struct {
		step, status string
	}{{"01", "fail"}, {"02", "done"}} {
		e := setup(t)
		w(t, filepath.Join(e.wf, "workflow.json"), rolesWorkflowJSON)
		w(t, filepath.Join(e.root, "README.md"), "original\n")
		for _, args := range [][]string{{"init", "-q"}, {"add", "README.md"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init"}} {
			if _, err := git(e.root, args...); err != nil {
				t.Fatalf("git %v: %v", args, err)
			}
		}
		os.MkdirAll(filepath.Join(e.ticket, "resolver"), 0o777)
		fakeContract, fakeEdit = `{"gates":{}}`, filepath.Join(e.root, "README.md")
		out, _, err := e.runStep(t, c.step)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "status: "+c.status) {
			t.Errorf("step %s: want %s, out:\n%s", c.step, c.status, out)
		}
	}
}

func TestReadOnlyRolePrompt(t *testing.T) {
	e := setup(t)
	w(t, filepath.Join(e.wf, "workflow.json"), rolesWorkflowJSON)
	for step, want := range map[string]bool{"01": true, "02": false} {
		out, _, err := e.runStep(t, step, "--dry-run")
		if err != nil {
			t.Fatal(err)
		}
		i := strings.Index(out, "prompt: ")
		b, err := os.ReadFile(strings.TrimSpace(out[i+len("prompt: "):]))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), "## Role\n\nYou are the explorer"); got != want {
			t.Errorf("step %s: role section %v, want %v", step, got, want)
		}
	}
}

func TestReviewerOfAnotherProvider(t *testing.T) {
	cases := []struct {
		name      string
		installed []string
		args      []string
		want      string // runners of implement and review
		samePrv   bool
	}{
		{"claude codes, codex reviews", []string{"claude", "codex", "agy"}, []string{"--runner", "claude"}, "claude,codex", false},
		{"default runner is claude", []string{"claude", "codex", "agy"}, nil, ",codex", false},
		{"codex codes, claude reviews", []string{"claude", "codex", "agy"}, []string{"--runner", "codex"}, "codex,claude", false},
		{"only antigravity left", []string{"claude", "agy"}, []string{"--runner", "claude"}, "claude,antigravity", false},
		{"no other provider installed", []string{"claude"}, []string{"--runner", "claude"}, "claude,claude", true},
		{"explicit same provider is kept", []string{"claude", "codex", "agy"}, []string{"--runner", "claude", "--review-runner", "claude"}, "claude,claude", true},
		{"explicit other provider", []string{"claude", "codex", "agy"}, []string{"--runner", "claude", "--review-runner", "antigravity"}, "claude,antigravity", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			le := loopSetup(t, 3)
			wf := strings.Replace(fmt.Sprintf(loopWorkflowJSON, 3), `"name":"Code",`, `"name":"Code","agent":"explorer",`, 1)
			w(t, filepath.Join(le.wf, "workflow.json"), wf)
			old := lookPath
			lookPath = func(bin string) (string, error) {
				for _, b := range c.installed {
					if b == bin {
						return bin, nil
					}
				}
				return "", errors.New("not found")
			}
			t.Cleanup(func() { lookPath = old })
			le.steps = []fakeStep{le.impl(true), reviewStep()}
			le.loop(t, c.args...)
			if got := strings.Join(le.runners, ","); got != c.want {
				t.Fatalf("runners %q, want %q", got, c.want)
			}
			same := false
			for _, ev := range events {
				if len(ev) > 3 && strings.Contains(ev[3], "review.same-provider") {
					same = true
				}
			}
			if same != c.samePrv {
				t.Errorf("review.same-provider event %v, want %v", same, c.samePrv)
			}
		})
	}
}

func TestWorkerReviewKeepsTheRunner(t *testing.T) {
	le := loopSetup(t, 3)
	old := lookPath
	lookPath = func(bin string) (string, error) { return bin, nil }
	t.Cleanup(func() { lookPath = old })
	le.steps = []fakeStep{le.impl(true), reviewStep()}
	le.loop(t, "--runner", "claude")
	if got := strings.Join(le.runners, ","); got != "claude,claude" {
		t.Fatalf("runners %q: a review without the reviewer role (a QA that drives a browser) stays on the runner", got)
	}
}
