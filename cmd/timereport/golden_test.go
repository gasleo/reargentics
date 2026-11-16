package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Compares the binary against goldens in testdata/: each case is a directory
// with case.json (arguments, journal mode, expected exit code), in/ (the input
// config.json, events.jsonl, topics.jsonl and journal.jsonl) and want/
// (expected stdout, stderr and out.csv, byte for byte). The goldens were
// generated with report.js while it existed, validated by parity; -update
// regenerates them from the binary (or with -js ../report.js, from node).
//
// The binary runs in a temporary directory with its copy of the inputs (it
// resolves them next to the executable, so it never touches the real ones)
// and with that directory as cwd, so a relative --csv lands there. The journal
// is isolated with COMMITS_JOURNAL pointing to a temporary file, and
// USERPROFILE/HOME point to a temporary home for the default path case.

var (
	update = flag.Bool("update", false, "regenerates the goldens in testdata/ from the binary")
	fromJS = flag.String("js", "", "with -update, generates the goldens with node and this script instead of the binary")
)

var inputNames = []string{"config.json", "events.jsonl", "topics.jsonl", "journal.jsonl"}

// fixture are the files of a case; nil is "no file".
type fixture struct {
	config, events, topics, journal []byte
	journalEnv                      string // "" uses the temporary home; "file" the case's journal; any other value as is
}

func (f fixture) files() map[string][]byte {
	return map[string][]byte{"config.json": f.config, "events.jsonl": f.events, "topics.jsonl": f.topics, "journal.jsonl": f.journal}
}

type tc struct {
	name string
	args []string
	f    fixture
}

type caseMeta struct {
	Name       string   `json:"name"`
	Args       []string `json:"args"`
	JournalEnv string   `json:"journalEnv"`
	Code       int      `json:"code"`
}

type result struct {
	stdout, stderr, csv string
	code                int
}

func buildBinary(t *testing.T) (bin, home string) {
	tmp := t.TempDir()
	bin = filepath.Join(tmp, "go", "report.exe")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin, filepath.Join(tmp, "home")
}

func runCase(t *testing.T, bin, home string, args []string, f fixture) result {
	t.Helper()
	dir := filepath.Dir(bin)
	_ = os.RemoveAll(filepath.Join(dir, "time"))
	_ = os.RemoveAll(filepath.Join(dir, "p"))
	for name, data := range map[string][]byte{"time/config.json": f.config, "p/time/events-2026-01.jsonl": f.events, "p/time/topics.jsonl": f.topics} {
		if data != nil {
			mustWrite(t, filepath.Join(dir, filepath.FromSlash(name)), data)
		}
	}
	_ = os.Remove(filepath.Join(dir, "out.csv"))
	_ = os.RemoveAll(home)
	journal := filepath.Join(home, ".reargentics", "data", "commits", "journal.jsonl")
	if f.journal != nil {
		mustWrite(t, journal, f.journal)
	}
	env := []string{"USERPROFILE=" + home, "HOME=" + home, "TIME_HOME=" + dir, "REARGENTICS_HOME=" + filepath.Join(home, "rg")}
	switch f.journalEnv {
	case "":
		env = append(env, "COMMITS_JOURNAL=")
	case "file":
		env = append(env, "COMMITS_JOURNAL="+journal)
	default:
		env = append(env, "COMMITS_JOURNAL="+f.journalEnv)
	}
	cmd := exec.Command(bin, args...)
	if *update && *fromJS != "" {
		js := filepath.Join(dir, filepath.Base(*fromJS))
		mustWrite(t, js, mustRead(t, *fromJS))
		cmd = exec.Command("node", append([]string{js}, args...)...)
	}
	cmd.Env = append(filteredEnv(), env...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	r := result{}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		r.code = ee.ExitCode()
	}
	data, _ := os.ReadFile(filepath.Join(dir, "out.csv"))
	r.stdout, r.stderr, r.csv = stdout.String(), stderr.String(), string(data)
	return r
}

func filteredEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "USERPROFILE", "HOME", "COMMITS_JOURNAL":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestGolden(t *testing.T) {
	bin, home := buildBinary(t)
	if *update {
		writeGoldens(t, bin, home)
	}
	dirs, err := filepath.Glob(filepath.Join("testdata", "cases", "*"))
	if err != nil || len(dirs) == 0 {
		t.Fatal("no goldens in testdata/cases (go test -update generates them)")
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		var meta caseMeta
		if err := json.Unmarshal(mustRead(t, filepath.Join(d, "case.json")), &meta); err != nil {
			t.Fatal(err)
		}
		f := fixture{journalEnv: meta.JournalEnv}
		in := map[string]*[]byte{"config.json": &f.config, "events.jsonl": &f.events, "topics.jsonl": &f.topics, "journal.jsonl": &f.journal}
		for _, name := range inputNames {
			if data, err := os.ReadFile(filepath.Join(d, "in", name)); err == nil {
				*in[name] = data
			}
		}
		want := result{code: meta.Code,
			stdout: string(mustRead(t, filepath.Join(d, "want", "stdout"))),
			stderr: string(mustRead(t, filepath.Join(d, "want", "stderr"))),
			csv:    string(mustRead(t, filepath.Join(d, "want", "out.csv")))}
		if got := runCase(t, bin, home, meta.Args, f); got != want {
			t.Errorf("%s: differs from the golden\nwant: %+v\ngot:  %+v", meta.Name, want, got)
		}
	}
}

func writeGoldens(t *testing.T, bin, home string) {
	root := filepath.Join("testdata", "cases")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases() {
		d := filepath.Join(root, fmt.Sprintf("%03d-%s", i, slug(c.name)))
		r := runCase(t, bin, home, c.args, c.f)
		for name, data := range c.f.files() {
			if data != nil {
				mustWrite(t, filepath.Join(d, "in", name), data)
			}
		}
		meta, _ := json.MarshalIndent(caseMeta{c.name, c.args, c.f.journalEnv, r.code}, "", "  ")
		mustWrite(t, filepath.Join(d, "case.json"), append(meta, '\n'))
		mustWrite(t, filepath.Join(d, "want", "stdout"), []byte(r.stdout))
		mustWrite(t, filepath.Join(d, "want", "stderr"), []byte(r.stderr))
		mustWrite(t, filepath.Join(d, "want", "out.csv"), []byte(r.csv))
	}
}

func slug(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		} else if !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o666); err != nil {
		t.Fatal(err)
	}
}

func lines(ls ...string) []byte {
	return []byte(strings.Join(ls, "\n") + "\n")
}

// ev builds a line of events.jsonl; a ts without a zone is local time for both.
func ev(ts, event string) string {
	return `{"ts":"` + ts + `","event":"` + event + `","session":"s"}`
}

// cases is the list the goldens come from.
func cases() []tc {
	cfg30 := []byte(`{"idleMinutes":30,"wrapupMinutes":2,"roundToMinutes":1,"taskNotificationCapMinutes":90}`)

	topics := lines(
		`{"ts":"2026-11-02T08:00:00","topic":"DEMO-1000","note":"uno","cwd":"C:\\x"}`,
		`{"ts":"2026-11-02T10:00:00","topic":"configuración ñandú","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T09:00:00","topic":"DEMO-2000 \"comillas\"","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T12:00:00","topic":"Árbol 🚀 emoji","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T13:00:00","topic":"nexus","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T14:00:00","topic":"Nexus","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T15:00:00","topic":"_raro","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T16:00:00","topic":"10 tema","cwd":"C:\\x"}`,
		`{"ts":"2026-11-03T17:00:00","topic":"a\tb con tab","cwd":"C:\\x"}`,
	)
	var evs []string
	// Day 1: before the first marker (unclassified), topic change in the middle
	// of a stretch, pauses of 10, 29, 30 and 31 minutes.
	for _, ts := range []string{"07:30:00", "07:50:00", "08:05:00", "08:15:00", "08:44:00", "09:14:00",
		"09:45:00", "09:55:30", "10:20:00", "10:35:12.345"} {
		evs = append(evs, ev("2026-11-02T"+ts, "UserPromptSubmit"))
	}
	// Day 2: one event per topic.
	for _, hh := range []string{"09", "12", "13", "14", "15", "16", "17"} {
		evs = append(evs, ev("2026-11-03T"+hh+":10:00", "UserPromptSubmit"), ev("2026-11-03T"+hh+":25:00", "Stop"))
	}
	// Local midnight crossing: the stretch is split between the two days.
	evs = append(evs, ev("2026-11-04T23:50:00", "UserPromptSubmit"), ev("2026-11-05T00:10:00", "Stop"),
		ev("2026-11-05T00:20:00", "Stop"))
	// task-notification after a long pause (counted up to the cap).
	evs = append(evs, ev("2026-11-06T09:00:00", "Stop"),
		`{"ts":"2026-11-06T10:00:00","event":"UserPromptSubmit","prompt":"  <task-notification> listo"}`,
		ev("2026-11-06T14:00:00", "Stop"),
		`{"ts":"2026-11-06T17:00:00","event":"UserPromptSubmit","prompt":"<task-notification>"}`)
	// Explicit zone, UTC and ms.
	evs = append(evs, `{"ts":"2026-11-07T12:00:00.000Z","event":"Stop"}`, `{"ts":"2026-11-07T09:10:00-03:00","event":"Stop"}`)
	// Broken or odd lines: they are ignored the same in both.
	evs = append(evs, `not json`, ``, `{"ts":"2026-11-07T09:20:00",`, `null`, `0`, `"loose"`, `[1,2]`,
		`{"event":"no ts"}`, `{"ts":"yesterday","event":"x"}`, `{"ts":"2026-11-07T09:25:00","event":"Stop"} garbage`,
		`{"ts":"2026-11-07T09:30:00","event":"Stop"}`+"\r", "{\"ts\":\"2026-11-07T09:35:00\",\"event\":\"bad\xffutf8\"}")
	events := lines(evs...)

	journal := lines(
		`{"ts":"2026-11-08T10:00:00-03:00","event":"commit","repo":"r1","ticket":"DEMO-1111","hash":"aaa","subject":"x"}`,
		`{"ts":"2026-11-08T10:20:00-03:00","event":"commit","repo":"r1","ticket":"DEMO-2222","hash":"bbb","subject":"y"}`,
		`{"ts":"2026-11-08T10:25:00-03:00","event":"push","repo":"r1","hashes":["aaa","bbb"]}`,
		`{"ts":"2026-11-08T11:30:00-03:00","event":"commit","repo":"r2","hash":"ccc","subject":"sin ticket"}`,
		`{"ts":"2026-11-08T11:40:00-03:00","event":"checkout","repo":"r2"}`,
		`{"ts":"2026-11-02T08:20:00","event":"commit","repo":"r3","ticket":"DEMO-3333","hash":"ddd"}`,
		`broken line {`,
		`{"ts":"2026-11-08T11:45:00-03:00","event":"commit","repo":"r2","ticket":"DEMO-ñ","hash":"eee"}`,
	)

	full := fixture{config: cfg30, events: events, topics: topics, journal: journal, journalEnv: "file"}
	noJournal := fixture{config: cfg30, events: events, topics: topics, journalEnv: "file"}

	cases := []tc{
		{"empty", nil, fixture{}},
		{"empty by-day", []string{"--by-day"}, fixture{}},
		{"empty json", []string{"--json"}, fixture{}},
		{"empty csv", []string{"--csv", "out.csv"}, fixture{}},
		{"only topics", nil, fixture{topics: topics}},
		{"default idle 15 no config", nil, fixture{events: events, topics: topics}},
		{"journal in the default home", nil, fixture{config: cfg30, events: events, topics: topics, journal: journal}},
		{"journal off", nil, fixture{config: cfg30, events: events, topics: topics, journal: journal, journalEnv: "off"}},
		{"journal missing", nil, noJournal},
		{"journal relative (next to the script)", nil, fixture{config: cfg30, events: events, topics: topics, journalEnv: "no-such.jsonl"}},
		{"partial config", nil, fixture{config: []byte(`{"idleMinutes":10}`), events: events, topics: topics}},
		{"config not an object", nil, fixture{config: []byte(`[5]`), events: events, topics: topics}},
		{"rounding to 5 and fractional wrapup", []string{"--by-day"},
			fixture{config: []byte(`{"idleMinutes":"30","wrapupMinutes":0.5,"roundToMinutes":5,"taskNotificationCapMinutes":0}`), events: events, topics: topics}},
		{"fractional rounding", nil, fixture{config: []byte(`{"roundToMinutes":0.7}`), events: events, topics: topics, journal: journal, journalEnv: "file"}},
	}
	for _, args := range [][]string{
		nil, {"--by-day"}, {"--json"}, {"--no-git"}, {"--no-git", "--by-day"},
		{"--since", "2026-11-03"}, {"--until", "2026-11-03"}, {"--since", "2026-11-03", "--until", "2026-11-03", "--by-day"},
		{"--since", "2026-11-04", "--until", "2026-11-05", "--by-day"}, {"--since", "2026-11-09"}, {"--until", "2026-11-01"},
		{"--since", "2026-11-05", "--until", "2026-11-04"}, {"--since"}, {"--since", "--by-day"},
		{"--topic", "demo"}, {"--topic", "DEMO-2222", "--by-day"}, {"--topic", "ÑANDÚ"}, {"--topic", "no-such"},
		{"--topic", "no-such", "--by-day"}, {"--topic", "nexus", "--json"}, {"--topic", ""},
		{"--csv", "out.csv"}, {"--csv", "out.csv", "--since", "2026-11-03", "--until", "2026-11-05"},
		{"--csv", "out.csv", "--topic", "no-such"}, {"--csv"}, {"--json", "--csv", "out.csv"}, {"--by-day", "--csv", "out.csv"},
		{"--unknown-flag"},
	} {
		cases = append(cases, tc{"full " + strings.Join(args, " "), args, full})
	}

	return cases
}

// localeCompare is compared against node's Intl.Collator table (es-AR) saved
// in testdata/locale_compare.json: sign of a.localeCompare(b) for each pair of
// words.
func TestLocaleCompareGolden(t *testing.T) {
	var golden struct {
		Words []string `json:"words"`
		Signs []int    `json:"signs"`
	}
	if err := json.Unmarshal(mustRead(t, filepath.Join("testdata", "locale_compare.json")), &golden); err != nil {
		t.Fatal(err)
	}
	i := 0
	for _, a := range golden.Words {
		for _, b := range golden.Words {
			if got := localeCompare(a, b); got != golden.Signs[i] {
				t.Errorf("localeCompare(%q, %q) = %d, node %d", a, b, got, golden.Signs[i])
			}
			i++
		}
	}
}
