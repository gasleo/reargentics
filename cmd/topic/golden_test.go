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
	"reargentics/internal/timedata"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Compares the binary against goldens in testdata/: each case is a directory
// with case.json (arguments, cwd, expected exit code), in/topics.jsonl if the
// case starts with a file, and want/ (stdout, stderr and the resulting
// topics.jsonl, byte for byte). The goldens were generated with topic.exe
// after validating it for parity against topic.js (54/54); -update
// regenerates them from the binary.
//
// The binary runs next to its own topics.jsonl in a temporary directory
// (it resolves it next to the executable, so it never touches the real one).
// What depends on the run is masked before comparing: without --at the ts is
// the current time (validated by format and left as "*"), and the cwd written
// to the file becomes {{ROOT}} or {{CWD_TILDE}}.

var update = flag.Bool("update", false, "regenerates the testdata/ goldens from the binary")

var tsRe = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)

type tc struct {
	name string
	args []string
	seed []byte
	dir  string // "" the temporary directory, "tilde" one with accents in the name
}

type caseMeta struct {
	Name string   `json:"name"`
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
	Code int      `json:"code"`
}

type result struct {
	stdout, stderr, file string
	code                 int
}

type runner struct {
	t                   *testing.T
	bin, root, cwdTilde string
}

func newRunner(t *testing.T) *runner {
	tmp := t.TempDir()
	r := &runner{t: t, bin: filepath.Join(tmp, "go", "topic.exe"), root: filepath.Join(tmp, "cwd")}
	r.cwdTilde = filepath.Join(r.root, "año ñandú")
	mustWrite(t, filepath.Join(r.cwdTilde, "x"), nil)
	build := exec.Command("go", "build", "-o", r.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return r
}

func (r *runner) run(c tc) result {
	t := r.t
	t.Helper()
	topics := filepath.Join(filepath.Dir(r.bin), timedata.Unassigned, "time", "topics.jsonl")
	_ = os.RemoveAll(filepath.Dir(filepath.Dir(topics)))
	if c.seed != nil {
		mustWrite(t, topics, c.seed)
	}
	cmd := exec.Command(r.bin, c.args...)
	cmd.Env = append(os.Environ(), "TIME_HOME="+filepath.Dir(r.bin), "REARGENTICS_HOME="+filepath.Join(filepath.Dir(r.bin), "rg"))
	cmd.Dir = r.root
	if c.dir == "tilde" {
		cmd.Dir = r.cwdTilde
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := result{}
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		res.code = ee.ExitCode()
	}
	data, _ := os.ReadFile(topics)
	res.stdout, res.stderr, res.file = stdout.String(), stderr.String(), string(data)

	if atValue(c.args) == "" && !argIn(c.args, "--list") { // ts = hora actual
		if res.code == 0 && !tsRe.MatchString(res.stdout) {
			t.Errorf("%s: ts with unexpected format: %q", c.name, res.stdout)
		}
		res.stdout = tsRe.ReplaceAllString(res.stdout, "*")
		res.file = tsRe.ReplaceAllString(res.file, "*")
	}
	res.file = strings.NewReplacer(jsonPath(r.cwdTilde), "{{CWD_TILDE}}", jsonPath(r.root), "{{ROOT}}").Replace(res.file)
	return res
}

// jsonPath is the path as it ends up inside a JSON string, without the quotes.
func jsonPath(p string) string {
	b, _ := json.Marshal(p)
	return string(b[1 : len(b)-1])
}

func TestGolden(t *testing.T) {
	r := newRunner(t)
	if *update {
		writeGoldens(t, r)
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
		c := tc{name: meta.Name, args: meta.Args, dir: meta.Dir}
		if data, err := os.ReadFile(filepath.Join(d, "in", "topics.jsonl")); err == nil {
			c.seed = data
		}
		want := result{code: meta.Code,
			stdout: string(mustRead(t, filepath.Join(d, "want", "stdout"))),
			stderr: string(mustRead(t, filepath.Join(d, "want", "stderr"))),
			file:   string(mustRead(t, filepath.Join(d, "want", "topics.jsonl")))}
		if got := r.run(c); got != want {
			t.Errorf("%s: differs from the golden\nwant: %+v\ngot:  %+v", meta.Name, want, got)
		}
	}
}

func writeGoldens(t *testing.T, r *runner) {
	root := filepath.Join("testdata", "cases")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases() {
		d := filepath.Join(root, fmt.Sprintf("%03d-%s", i, slug(c.name)))
		res := r.run(c)
		if c.seed != nil {
			mustWrite(t, filepath.Join(d, "in", "topics.jsonl"), c.seed)
		}
		meta, _ := json.MarshalIndent(caseMeta{c.name, c.args, c.dir, res.code}, "", "  ")
		mustWrite(t, filepath.Join(d, "case.json"), append(meta, '\n'))
		mustWrite(t, filepath.Join(d, "want", "stdout"), []byte(res.stdout))
		mustWrite(t, filepath.Join(d, "want", "stderr"), []byte(res.stderr))
		mustWrite(t, filepath.Join(d, "want", "topics.jsonl"), []byte(res.file))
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

func argIn(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

// atValue is the value of --at as topic.js sees it; "" if missing.
func atValue(args []string) string {
	for i, a := range args {
		if a == "--at" && i+1 < len(args) {
			return args[i+1]
		}
		if a == "--at" {
			return ""
		}
	}
	return ""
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

// cases is the list the goldens come from.
func cases() []tc {
	existing := []byte(`{"ts":"2026-11-01T10:00:00.000Z","topic":"viejo","cwd":"C:\\x"}` + "\n")

	cases := []tc{
		{"basic", []string{"ACME-1234"}, nil, ""},
		{"with note", []string{"ACME-1234", "--note", "descripcion corta"}, nil, ""},
		{"appends to existing", []string{"ACME-1234", "--note", "x"}, existing, ""},
		{"accents and ñ", []string{"configuración", "--note", "señal ñandú ¿qué? 日本語 🚀"}, nil, ""},
		{"quotes and slashes", []string{`tema "raro"`, "--note", `dijo "hola" \ C:\ruta\ 'simple'`}, nil, ""},
		{"controls", []string{"a\tb", "--note", "linea1\nlinea2\r\u0001\u2028"}, nil, ""},
		{"cwd with accents", []string{"x"}, nil, "tilde"},
		{"empty note", []string{"x", "--note", ""}, nil, ""},
		{"--note at the end", []string{"x", "--note"}, nil, ""},
		{"--note repeated", []string{"x", "--note", "uno", "--note", "dos"}, nil, ""},
		{"--at Z", []string{"ACME-1", "--at", "2026-11-10T09:30:00Z"}, nil, ""},
		{"--at ms", []string{"ACME-1", "--at", "2026-11-10T09:30:00.123Z", "--note", "n"}, nil, ""},
		{"--at offset", []string{"ACME-1", "--at", "2026-11-10T09:30:00-03:00"}, nil, ""},
		{"--at offset without colon", []string{"ACME-1", "--at", "2026-11-10T09:30:00+0530"}, nil, ""},
		{"--at without zone (local)", []string{"ACME-1", "--at", "2026-11-10T09:30"}, nil, ""},
		{"--at with space", []string{"ACME-1", "--at", "2026-11-10 09:30:15"}, nil, ""},
		{"--at date only", []string{"ACME-1", "--at", "2026-11-10"}, nil, ""},
		{"--at date with whitespace", []string{"ACME-1", "--at", " 2026-11-10 "}, nil, ""},
		{"--at year and month", []string{"ACME-1", "--at", "2026-11"}, nil, ""},
		{"--at year", []string{"ACME-1", "--at", "2026"}, nil, ""},
		{"--at long fraction", []string{"ACME-1", "--at", "2026-11-10T10:00:00.987654Z"}, nil, ""},
		{"--at lowercase", []string{"ACME-1", "--at", "2026-11-10t10:00z"}, nil, ""},
		{"--at 24:00", []string{"ACME-1", "--at", "2026-11-10T24:00:00Z"}, nil, ""},
		{"--at overflowing day", []string{"ACME-1", "--at", "2026-02-30"}, nil, ""},
		{"--at extended year", []string{"ACME-1", "--at", "+002026-11-10"}, nil, ""},
		{"--at empty", []string{"ACME-1", "--at", ""}, nil, ""},
		{"--at at the end", []string{"ACME-1", "--at"}, nil, ""},
		{"--at invalid", []string{"ACME-1", "--at", "ayer"}, existing, ""},
		{"--at month 13", []string{"ACME-1", "--at", "2026-13-01"}, nil, ""},
		{"--at second 60", []string{"ACME-1", "--at", "2026-11-10T10:00:60Z"}, nil, ""},
		{"--at hour without minutes", []string{"ACME-1", "--at", "2026-11-10T10Z"}, nil, ""},
		{"--at epoch", []string{"ACME-1", "--at", "1700000000000"}, nil, ""},
		{"no arguments", nil, nil, ""},
		{"flag only", []string{"--note", "x"}, nil, ""},
		{"unknown flag first", []string{"--foo", "ACME-1"}, nil, ""},
		{"empty topic", []string{""}, nil, ""},
		{"single dash", []string{"-x"}, nil, ""},
		{"unknown flag after", []string{"ACME-1", "--foo", "bar"}, nil, ""},
	}

	listSeed := []byte(strings.Join([]string{
		`{"ts":"2026-11-01T10:00:00.000Z","topic":"uno","cwd":"C:\\x"}`,
		`{"ts":"2026-11-02T10:00:00.000Z","topic":"dos","note":"con nota ñ","cwd":"C:\\x"}`,
		`not json`,
		``,
		`{"ts":"2026-11-03T10:00:00.000Z","topic":"tres","note":"","cwd":"C:\\x"}` + "\r",
		`null`,
		`0`,
		`"string suelto"`,
		`{"ts":5,"topic":null,"note":1e-7}`,
		`{"ts":[1,null,"a"],"topic":{"a":1},"note":true}`,
		`{"ts":"2026-11-04T10:00:00.000Z","topic":"\u00e9 \ud83d\ude80 \"q\"","note":"x\ny"} basura`,
		`{"ts":"2026-11-05T10:00:00.000Z","topic":"cinco","note":"\"comillas\" y \\"}`,
		"{\"ts\":\"2026-11-06T10:00:00.000Z\",\"topic\":\"bad\xffutf8\"}",
		`{"ts":1e21,"topic":123.5,"note":0}`,
	}, "\n") + "\n")
	for _, n := range [][]string{nil, {"3"}, {"1"}, {"-2"}, {"0"}, {"abc"}, {""}, {" 2 "}, {"0x2"},
		{"1.9"}, {"Infinity"}, {"1e1"}, {"100"}} {
		cases = append(cases, tc{"--list " + strings.Join(n, ""), append([]string{"--list"}, n...), listSeed, ""})
	}
	cases = append(cases,
		tc{"--list without file", []string{"--list"}, nil, ""},
		tc{"--list after the topic", []string{"ACME-1", "--list", "2"}, listSeed, ""},
		tc{"--list with real", []string{"--list"}, existing, ""},
	)

	return cases
}
