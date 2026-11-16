package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"strings"
	"sync"
	"testing"
	"time"
)

// splitEnv builds a temporary config with profile p and returns an env that uses it.
func splitEnv(t *testing.T, session string) (env, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("REARGENTICS_HOME", filepath.Join(root, "rg"))
	t.Setenv("JOURNAL_HOME", filepath.Join(root, "state"))
	cfgJSON := `{"schema":1,"vault":{"root":` + jsonStr(filepath.ToSlash(filepath.Join(root, "vault"))) + `},"data":` +
		jsonStr(filepath.ToSlash(filepath.Join(root, "data"))) + `,"profiles":{"p":{"main":"pm"}},"active":["p"]}`
	if err := os.MkdirAll(filepath.Join(root, "rg"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "rg", "config.json"), []byte(cfgJSON), 0o666); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return env{home: filepath.Join(root, "state"), data: c.DataDir(), cfg: c, session: session,
		stdin: strings.NewReader(""), stdout: &bytes.Buffer{}, now: time.Now}, root
}

func jsonStr(s string) string { return string(mustJSON(s)) }

func lines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func readPtr(t *testing.T, e env) Pointer {
	t.Helper()
	raw, err := os.ReadFile(pointerPath(e))
	if err != nil {
		t.Fatal(err)
	}
	var p Pointer
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSplitFlowAndDiagnostics(t *testing.T) {
	e, root := splitEnv(t, "s1")
	if err := cli(e, []string{"start", "--ticket", "abc-1", "--profile", "p"}); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(root, "vault", "pm", "backlog", "ABC-1", "resolver")
	p := readPtr(t, e)
	if p.Profile != "p" || p.Dir != "backlog/ABC-1/resolver" || p.Journal != "" {
		t.Errorf("pointer = %+v", p)
	}

	hk := e
	hk.stdin = strings.NewReader(`{"hook_event_name":"PostToolUseFailure","session_id":"s1","tool_name":"Bash","error":"x"}`)
	if err := hook(hk); err != nil {
		t.Fatal(err)
	}
	if err := cli(e, []string{"emit", "note", "--data", `{"x":1}`}); err != nil {
		t.Fatal(err)
	}
	hk.stdin = strings.NewReader(`{"hook_event_name":"SessionEnd","session_id":"s1"}`)
	if err := hook(hk); err != nil {
		t.Fatal(err)
	}

	flow := lines(t, filepath.Join(runDir, "journal.jsonl"))
	if len(flow) != 2 || !strings.Contains(flow[0], `"run.start"`) || !strings.Contains(flow[1], `"note"`) {
		t.Errorf("flow = %q", flow)
	}
	diag, err := filepath.Glob(filepath.Join(root, "data", "p", "diagnostics", "*.jsonl"))
	if err != nil || len(diag) != 1 {
		t.Fatalf("diagnostics = %v %v", diag, err)
	}
	d := lines(t, diag[0])
	if len(d) != 2 || !strings.Contains(d[0], `"tool.error"`) || !strings.Contains(d[1], `"session.end"`) {
		t.Errorf("diagnostics = %q", d)
	}
}

func TestStartWithoutDirRequiresProfile(t *testing.T) {
	e, _ := splitEnv(t, "s1")
	t.Chdir(t.TempDir())
	err := cli(e, []string{"start", "--ticket", "ABC-1"})
	if err == nil || !strings.Contains(err.Error(), "profile") {
		t.Errorf("without a profile it should have failed with a clear message: %v", err)
	}
	if err := cli(e, []string{"start", "--ticket", "ABC-1", "--profile", "nope"}); err == nil {
		t.Error("unknown profile should have failed")
	}
}

func TestOldPointerWithAbsolutePath(t *testing.T) {
	e, root := splitEnv(t, "s1")
	runDir := filepath.Join(root, "old", "flow")
	if err := os.MkdirAll(runDir, 0o777); err != nil {
		t.Fatal(err)
	}
	old := Pointer{Run: "r1", Ticket: "ABC-1", Journal: filepath.Join(runDir, "journal.jsonl")}
	if err := os.MkdirAll(filepath.Dir(pointerPath(e)), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pointerPath(e), mustJSON(old), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := cli(e, []string{"emit", "note"}); err != nil {
		t.Fatal(err)
	}
	if got := lines(t, old.Journal); len(got) != 1 {
		t.Errorf("the old pointer should have written to its journal: %q", got)
	}
}

func TestContractRelativeToTheTicketFolder(t *testing.T) {
	e, root := splitEnv(t, "s1")
	if err := cli(e, []string{"start", "--ticket", "ABC-1", "--profile", "p"}); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(root, "vault", "pm", "backlog", "ABC-1", "resolver")
	contract := filepath.Join(runDir, "08.json")
	if err := os.WriteFile(contract, []byte(`{}`), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := cli(e, []string{"emit", "contract.write", "--file", contract}); err != nil {
		t.Fatal(err)
	}
	evs := readEvents(filepath.Join(runDir, "journal.jsonl"))
	var d map[string]any
	if err := json.Unmarshal(evs[len(evs)-1].Data, &d); err != nil {
		t.Fatal(err)
	}
	if d["file"] != "08.json" {
		t.Errorf("file = %v, wanted 08.json", d["file"])
	}
	if got := absUnder(runDir, d["file"].(string)); got != contract {
		t.Errorf("absUnder = %s", got)
	}
	outside := filepath.Join(root, "other.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := cli(e, []string{"emit", "contract.write", "--file", outside}); err != nil {
		t.Fatal(err)
	}
	evs = readEvents(filepath.Join(runDir, "journal.jsonl"))
	_ = json.Unmarshal(evs[len(evs)-1].Data, &d)
	if d["file"] != outside {
		t.Errorf("file outside the ticket folder = %v", d["file"])
	}
}

func TestEscrituraConcurrente(t *testing.T) {
	e, root := splitEnv(t, "s1")
	if err := cli(e, []string{"start", "--ticket", "ABC-1", "--profile", "p"}); err != nil {
		t.Fatal(err)
	}
	p := readPtr(t, e)
	const workers, each = 8, 200
	var wg sync.WaitGroup
	errs := make(chan error, workers*each)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				typ := "note"
				if i%2 == 1 {
					typ = "tool.error"
				}
				data := mustJSON(map[string]any{"w": w, "i": i, "pad": strings.Repeat("x", 200)})
				if err := appendEvent(e, p, Event{Type: typ, Source: "test", Data: data}); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	flow := filepath.Join(root, "vault", "pm", "backlog", "ABC-1", "resolver", "journal.jsonl")
	diag := filepath.Join(root, "data", "p", "diagnostics", p.Run+".jsonl")
	for path, want := range map[string]int{flow: 1 + workers*each/2, diag: workers * each / 2} {
		ls := lines(t, path)
		if len(ls) != want {
			t.Errorf("%s: %d lines, wanted %d", filepath.Base(path), len(ls), want)
		}
		for _, l := range ls {
			var ev Event
			if err := json.Unmarshal([]byte(l), &ev); err != nil {
				t.Fatalf("%s: invalid line %q: %v", filepath.Base(path), l, err)
			}
		}
	}
}

func TestReaderSkipsCutLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	good := `{"ts":"2026-11-01T00:00:00.000Z","run":"r1","ticket":"ABC-1","session":"s","type":"note","source":"cli"}`
	if err := os.WriteFile(path, []byte(good+"\n"+good+"\n"+good[:40]), 0o666); err != nil {
		t.Fatal(err)
	}
	if evs := readEvents(path); len(evs) != 2 {
		t.Fatalf("events = %d, wanted 2", len(evs))
	}
	if last, ok := lastEvent(path); !ok || last.Run != "r1" {
		t.Errorf("lastEvent = %+v %v", last, ok)
	}
}
