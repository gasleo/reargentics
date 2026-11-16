package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func jsonl(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func q(id string, size int, ended string) string {
	return fmt.Sprintf(`{"session":"%s","transcript":null,"cwd":null,"reason":null,"size":%d,"ended":"%s"}`, id, size, ended)
}

func oldQ(id string, size int, ended string) string {
	return fmt.Sprintf(`{"sesion":"%s","transcript":null,"cwd":null,"motivo":null,"tamano":%d,"fin":"%s"}`, id, size, ended)
}

func cand(status string) string { return fmt.Sprintf(`{"id":"x","status":"%s"}`, status) }

func TestHint(t *testing.T) {
	big := 400 * 1024
	three := jsonl(q("a", big, "2026-10-21T10:00:00.000Z"), q("b", big, "2026-10-22T10:00:00.000Z"), q("c", big, "2026-10-23T10:00:00.000Z"))
	cases := map[string]struct {
		files map[string]string
		want  []string
	}{
		"empty":       {map[string]string{}, nil},
		"two":         {map[string]string{"queue.jsonl": jsonl(q("a", big, "2026-10-21T10:00:00.000Z"), q("b", big, "2026-10-22T10:00:00.000Z"))}, nil},
		"three":       {map[string]string{"queue.jsonl": three}, []string{"3 sessions not processed by /learn (the oldest ended on 2026-10-21)", "/learn --last 3."}},
		"small ones":  {map[string]string{"queue.jsonl": jsonl(q("a", 100, "2026-10-21T10:00:00.000Z"), q("b", 100, "2026-10-22T10:00:00.000Z"), q("c", big, "2026-10-23T10:00:00.000Z"))}, nil},
		"old schema":  {map[string]string{"queue.jsonl": jsonl(oldQ("a", big, "2026-10-21T10:00:00.000Z"), oldQ("b", big, "2026-10-22T10:00:00.000Z"), oldQ("c", big, "2026-10-23T10:00:00.000Z"))}, []string{"3 sessions not processed"}},
		"processed":   {map[string]string{"queue.jsonl": three, "processed.jsonl": jsonl(`{"session":"a","size":409600}`, `{"sesion":"b","tamano":409600}`)}, nil},
		"grown":       {map[string]string{"queue.jsonl": three + q("a", big+10, "2026-10-24T10:00:00.000Z") + "\n", "processed.jsonl": jsonl(`{"session":"a","size":409600}`)}, []string{"3 sessions not processed"}},
		"only cands":  {map[string]string{"candidates.jsonl": strings.Repeat(cand("pending")+"\n", 10)}, []string{"10 pending candidates for /distill", "propose in one line running /distill."}},
		"old cands":   {map[string]string{"candidates.jsonl": strings.Repeat(`{"id":"x","estado":"pendiente"}`+"\n", 10)}, []string{"10 pending candidates"}},
		"applied":     {map[string]string{"candidates.jsonl": strings.Repeat(cand("applied")+"\n", 10)}, nil},
		"both":        {map[string]string{"queue.jsonl": three, "candidates.jsonl": strings.Repeat(cand("pending")+"\n", 12)}, []string{"/learn --last 3 and then /distill."}},
		"broken line": {map[string]string{"queue.jsonl": jsonl(q("a", big, "2026-10-21T10:00:00.000Z"), "{broken", q("c", big, "2026-10-23T10:00:00.000Z")), "candidates.jsonl": strings.Repeat(cand("pending")+"\n", 10)}, []string{"10 pending candidates"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := hint(newDir(t, c.files))
			if len(c.want) == 0 {
				if got != "" {
					t.Fatalf("want silence, got %s", got)
				}
				return
			}
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("missing %q in %s", w, got)
				}
			}
		})
	}
}

func TestHintBatch(t *testing.T) {
	var lines []string
	for i := 0; i < 6; i++ {
		lines = append(lines, q(fmt.Sprintf("s%d", i), 400*1024, "2026-10-21T10:00:00.000Z"))
	}
	got := hint(newDir(t, map[string]string{"queue.jsonl": jsonl(lines...)}))
	if !strings.Contains(got, "/learn --last 5 (5 at a time, most recent first)") {
		t.Errorf("got %s", got)
	}
}

func TestCapture(t *testing.T) {
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(transcript, []byte(strings.Repeat("x", 1234)), 0o644)
	dir := newDir(t, nil)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	capture(dir, []byte(fmt.Sprintf(`{"session_id":"s1","transcript_path":%q,"cwd":"C:\\w","reason":"other"}`, transcript)), now)
	capture(dir, []byte(`{"cwd":"x"}`), now)
	capture(dir, []byte(`{broken`), now)
	capture(dir, []byte(``), now)
	capture(dir, []byte(`{"session_id":"s2","cwd":"C:\\x <&>"}`), now)
	b, _ := os.ReadFile(filepath.Join(dir, "queue.jsonl"))
	want := fmt.Sprintf(`{"session":"s1","transcript":%q,"cwd":"C:\\w","reason":"other","size":1234,"ended":"2026-11-01T12:00:00.000Z"}`, transcript) + "\n" +
		`{"session":"s2","transcript":null,"cwd":"C:\\x <&>","reason":null,"size":0,"ended":"2026-11-01T12:00:00.000Z"}` + "\n"
	if string(b) != want {
		t.Errorf("got:\n%s\nwant:\n%s", b, want)
	}
}

const oldCandidate = `{"id":"20261009-04dfd778-8","fecha":"2026-10-09T18:12:36Z","tipo":"friccion-skill","candidato":"usar /pr <ñandú>","porque":"p","destino":"claude-repo:docs/x","confianza":"alta","evidencia":[{"sesion":"s1","hora":"17:32","cita":"q"}],"existe":null,"refina":"~/x.md","estado":"aplicado","resolucion":"aplicado: skill pr","resuelto":"2026-11-02"}`

const newCandidate = `{"id":"20261009-04dfd778-8","date":"2026-10-09T18:12:36Z","type":"skill-friction","candidate":"usar /pr <ñandú>","why":"p","target":"repo:docs/x","confidence":"high","evidence":[{"session":"s1","time":"17:32","quote":"q"}],"exists":null,"refines":"~/x.md","status":"applied","resolution":"aplicado: skill pr","resolved":"2026-11-02"}`

func TestMigrate(t *testing.T) {
	files := map[string]string{
		"queue.jsonl":      jsonl(oldQ("a", 3078597, "2026-10-21T02:22:42.468Z"), q("b", 5, "2026-10-22T10:00:00.000Z")),
		"processed.jsonl":  jsonl(`{"sesion":"a","procesada":"2026-10-09T18:12:36Z","tamano":3996638,"candidatos":2,"descartados":10}`),
		"candidates.jsonl": jsonl(oldCandidate, `{"id":"y","estado":"pendiente","destino":"skill-nueva (nota)","tipo":"falla","confianza":"baja"}`, `{"id":"z","estado":"backlog","destino":"skill:pr","tipo":"repeticion","confianza":"media"}`),
	}
	dir := newDir(t, files)
	var out bytes.Buffer
	migrate(dir, &out)
	want := "queue.jsonl: 2 lines, 1 migrated\nprocessed.jsonl: 1 lines, 1 migrated\ncandidates.jsonl: 3 lines, 3 migrated\n"
	if out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(dir, n)); return string(b) }
	if got := read("queue.jsonl"); got != jsonl(q("a", 3078597, "2026-10-21T02:22:42.468Z"), q("b", 5, "2026-10-22T10:00:00.000Z")) {
		t.Errorf("queue:\n%s", got)
	}
	if got := read("processed.jsonl"); got != jsonl(`{"session":"a","processed":"2026-10-09T18:12:36Z","size":3996638,"candidates":2,"discarded":10}`) {
		t.Errorf("processed:\n%s", got)
	}
	got := strings.Split(strings.TrimSpace(read("candidates.jsonl")), "\n")
	if got[0] != newCandidate {
		t.Errorf("candidate:\n%s\nwant:\n%s", got[0], newCandidate)
	}
	if got[1] != `{"id":"y","status":"pending","target":"new-skill (nota)","type":"failure","confidence":"low"}` {
		t.Errorf("candidate 2: %s", got[1])
	}
	if got[2] != `{"id":"z","status":"backlog","target":"skill:pr","type":"repetition","confidence":"medium"}` {
		t.Errorf("candidate 3: %s", got[2])
	}
	for n, c := range files {
		if read(n+".bak") != c {
			t.Errorf("%s.bak is not the original", n)
		}
	}

	before := map[string]string{}
	for n := range files {
		before[n] = read(n)
	}
	out.Reset()
	migrate(dir, &out)
	if want := "queue.jsonl: 2 lines, 0 migrated\nprocessed.jsonl: 1 lines, 0 migrated\ncandidates.jsonl: 3 lines, 0 migrated\n"; out.String() != want {
		t.Errorf("second run: %q", out.String())
	}
	for n := range files {
		if read(n) != before[n] || read(n+".bak") != files[n] {
			t.Errorf("%s changed on the second run", n)
		}
	}
}

func TestMigrateMissingAndBroken(t *testing.T) {
	dir := newDir(t, map[string]string{"queue.jsonl": "{broken\n"})
	var out bytes.Buffer
	migrate(dir, &out)
	if !strings.Contains(out.String(), "queue.jsonl: error: line 1") || !strings.Contains(out.String(), "processed.jsonl: 0 lines, 0 migrated") {
		t.Errorf("got %q", out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "queue.jsonl")); string(b) != "{broken\n" {
		t.Errorf("broken file was modified: %q", b)
	}
}
