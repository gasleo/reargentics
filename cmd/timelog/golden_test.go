package main

import (
	"bytes"
	"encoding/json"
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
// with case.json (arguments and cwd), in/stdin (the hook payload) and
// want/events.jsonl (the expected line, byte for byte except the ts, which is
// validated by format and stays "*"). The goldens were generated with log.js
// while it existed, validated by parity; -update regenerates them from the
// binary (or with -js ../log.js, from node).
//
// The test repos (normal branch, detached, worktrees with absolute, relative
// and odd gitdir, HEADs with invalid bytes) are built on each run in a
// temporary directory, because worktree .git files carry absolute paths. That
// root appears in the payloads and in the output as {{ROOT}} (with the JSON
// escaped backslashes), {{ROOT_SLASH}} (with /) or {{ROOT_LOWER}} (with the
// drive letter in lowercase), and it is replaced when running and masked when
// comparing. The binary writes to its own temporary events.jsonl, never the
// real one.

var (
	update = flag.Bool("update", false, "regenerates the goldens in testdata/ from the binary")
	fromJS = flag.String("js", "", "with -update, generates the goldens with node and this script instead of the binary")
)

const (
	rootMark  = "{{ROOT}}"
	rootSlash = "{{ROOT_SLASH}}"
	rootLower = "{{ROOT_LOWER}}"
)

var tsRe = regexp.MustCompile(`^\{"ts":"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z",`)

type tc struct {
	name  string
	args  []string
	stdin string
	dir   string // "" the root of the test repos
}

type caseMeta struct {
	Name string   `json:"name"`
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
}

type runner struct {
	t         *testing.T
	bin, root string
}

func newRunner(t *testing.T) *runner {
	tmp := t.TempDir()
	r := &runner{t: t, bin: filepath.Join(tmp, "go", "log.exe"), root: filepath.Join(tmp, "repos")}
	buildRepos(t, r.root)
	build := exec.Command("go", "build", "-o", r.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return r
}

// run executes the logger and returns what it appended to its events.jsonl,
// with the ts and the root masked.
func (r *runner) run(c tc) string {
	t := r.t
	t.Helper()
	esc := jsonPath(r.root)
	lower := strings.ToLower(r.root[:1]) + r.root[1:]
	stdin := strings.NewReplacer(rootSlash, filepath.ToSlash(r.root), rootMark, esc).Replace(c.stdin)
	dir := r.root
	if c.dir != "" {
		dir = strings.NewReplacer(rootLower, lower, rootMark, r.root).Replace(c.dir)
	}
	cmd := exec.Command(r.bin, c.args...)
	cmd.Env = append(os.Environ(), "TIME_HOME="+filepath.Dir(r.bin), "REARGENTICS_HOME="+filepath.Join(filepath.Dir(r.bin), "rg"))
	partition := filepath.Join(filepath.Dir(r.bin), timedata.Unassigned)
	events := ""
	if *update && *fromJS != "" {
		js := filepath.Join(t.TempDir(), "log.js")
		mustWrite(t, js, mustRead(t, *fromJS))
		cmd = exec.Command("node", append([]string{js}, c.args...)...)
		cmd.Env = os.Environ()
		events = filepath.Join(filepath.Dir(js), "events.jsonl")
	}
	_ = os.RemoveAll(partition)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Errorf("%s: exited with error: %v", c.name, err)
	}
	if stdout.Len()+stderr.Len() > 0 {
		t.Errorf("%s: printed something: stdout=%q stderr=%q", c.name, stdout.String(), stderr.String())
	}
	if events == "" {
		m, _ := filepath.Glob(filepath.Join(partition, "time", "events-*.jsonl"))
		if len(m) > 0 {
			events = m[0]
		}
	}
	data, _ := os.ReadFile(events)
	got := string(data)
	if got != "" && !tsRe.MatchString(got) {
		t.Errorf("%s: ts with unexpected format: %s", c.name, got)
	}
	got = tsRe.ReplaceAllString(got, `{"ts":"*",`)
	return strings.NewReplacer(jsonPath(lower), rootLower, esc, rootMark,
		filepath.ToSlash(r.root), rootSlash).Replace(got)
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
		c := tc{name: meta.Name, args: meta.Args, dir: meta.Dir, stdin: string(mustRead(t, filepath.Join(d, "in", "stdin")))}
		want := string(mustRead(t, filepath.Join(d, "want", "events.jsonl")))
		if got := r.run(c); got != want {
			t.Errorf("%s: differs from the golden\nwant: %q\ngot:  %q", meta.Name, want, got)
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
		got := r.run(c)
		meta, _ := json.MarshalIndent(caseMeta{c.name, c.args, c.dir}, "", "  ")
		mustWrite(t, filepath.Join(d, "case.json"), append(meta, '\n'))
		mustWrite(t, filepath.Join(d, "in", "stdin"), []byte(c.stdin))
		mustWrite(t, filepath.Join(d, "want", "events.jsonl"), []byte(got))
	}
}

// buildRepos builds the test repos: normal branch, detached, worktrees and
// odd HEADs.
func buildRepos(t *testing.T, root string) {
	p := func(rel string) string { return filepath.Join(root, rel) }
	head := func(repo, content string) { mustWrite(t, p(repo+"/.git/HEAD"), []byte(content)) }

	head("plain", "ref: refs/heads/acme-1234-fix\n")
	mustWrite(t, p("plain/sub/deeper/x.txt"), nil)
	head("detached", "0123456789abcdef0123456789abcdef01234567\n")
	head("unicode", "ref: refs/heads/feature/ñandú-🚀\n")
	head("crlf", "ref: refs/heads/crlf\r\n")
	head("nospace", "ref:refs/heads/nospace")
	head("tabs", "ref: \t refs/heads/tabs\n")
	head("innernl", "ref: refs/heads/a\nb\n")
	head("emoji12", "0123456789a🚀xyz\n") // slice(0,12) splits the surrogate pair
	head("empty", "")
	head("badutf8", "ref: refs/heads/bad\xE2\x82x\xFF\n")
	head("bom", "\xEF\xBB\xBFref: refs/heads/bom\n")
	head("nbsp", "\u00a0ref: refs/heads/nbsp\u3000\n")
	head("tag", "ref: refs/tags/v1\n")
	mustWrite(t, p("nohead/.git/config"), nil)
	mainGit := p("main/.git")
	head("main", "ref: refs/heads/main\n")
	mustWrite(t, filepath.Join(mainGit, "worktrees/wt1/HEAD"), []byte("ref: refs/heads/wt-abs\n"))
	mustWrite(t, filepath.Join(mainGit, "worktrees/wt2/HEAD"), []byte("ref: refs/heads/wt-rel\n"))
	mustWrite(t, filepath.Join(mainGit, "worktrees/wt3/HEAD"), []byte("deadbeefcafe0000\n"))
	mustWrite(t, p("wt-abs/.git"), []byte("gitdir: "+filepath.Join(mainGit, "worktrees/wt1")+"\n"))
	mustWrite(t, p("wt-fwd/.git"), []byte("gitdir: "+filepath.ToSlash(filepath.Join(mainGit, "worktrees/wt1"))))
	mustWrite(t, p("wt-rel/.git"), []byte("gitdir: ../main/.git/worktrees/wt2\n"))
	mustWrite(t, p("wt-nl/.git"), []byte("gitdir:\n   ../main/.git/worktrees/wt3  \n"))
	rooted := filepath.Join(mainGit, "worktrees/wt2")
	mustWrite(t, p("wt-rooted/.git"), []byte("gitdir: "+rooted[len(filepath.VolumeName(rooted)):]))
	mustWrite(t, p("wt-blank/.git"), []byte("gitdir: \n")) // .+ captures " " -> resolves to its own dir
	mustWrite(t, p("wt-blank/HEAD"), []byte("ref: refs/heads/blank\n"))
	mustWrite(t, p("wt-none/.git"), []byte("nada que ver\n"))
	mustWrite(t, p("wt-missing/.git"), []byte("gitdir: ./no/such\n"))
	mustWrite(t, p("norepo/x.txt"), nil)

}

// cases is the list the goldens come from; paths go with {{ROOT}}.
func cases() []tc {
	p := func(rel string) string { return filepath.Join(rootMark, rel) }
	repos := []string{"plain", "plain/sub/deeper", "plain/nope/x", "detached", "unicode", "crlf",
		"nospace", "tabs", "innernl", "emoji12", "empty", "badutf8", "bom", "nbsp", "tag", "nohead",
		"main", "wt-abs", "wt-fwd", "wt-rel", "wt-nl", "wt-rooted", "wt-blank", "wt-none",
		"wt-missing", "norepo"}

	cwd := jstr(p("plain"))
	long := strings.Repeat("palabra  \t", 120)
	ups := []string{"--event", "UserPromptSubmit"}
	cases := []tc{
		{"basic prompt", ups, `{"session_id":"abc","cwd":` + cwd + `,"prompt":"hola mundo"}`, ""},
		{"session start", []string{"--event", "SessionStart"}, `{"session_id":"abc","cwd":` + cwd + `,"source":"startup"}`, ""},
		{"session end", []string{"--event", "SessionEnd"}, `{"session_id":"abc","cwd":` + cwd + `,"reason":"prompt_input_exit"}`, ""},
		{"long prompt", ups, `{"cwd":` + cwd + `,"prompt":` + jstr(long) + `}`, ""},
		{"emoji at the cut", ups, `{"cwd":` + cwd + `,"prompt":"` + strings.Repeat("a", 299) + `😀 resto"}`, ""},
		{"escaped emoji at the cut", ups, `{"cwd":` + cwd + `,"prompt":"` + strings.Repeat("a", 299) + `\ud83d\ude00"}`, ""},
		{"space at the cut", ups, `{"cwd":` + cwd + `,"prompt":"` + strings.Repeat("b", 299) + `    c"}`, ""},
		{"exactly 300", ups, `{"cwd":` + cwd + `,"prompt":"` + strings.Repeat("c", 300) + `"}`, ""},
		{"JS whitespace", ups, `{"cwd":` + cwd + `,"prompt":"a\t\n\r\u000b\f b\u00a0c\u0085d\u2028e\u2029f\ufeffg\u3000h\u180ei\u200bj\u1680k\u205fl  "}`, ""},
		{"raw JS whitespace", ups, "{\"cwd\":" + cwd + ",\"prompt\":\"a\u00a0\u00a0b\u2028c\u0085d\ufeff\"}", ""},
		{"controls and escapes", ups, `{"cwd":` + cwd + `,"prompt":"\u0000\u0001\u001f\b\"\\\/<>&\u007f\u2028x\u0019"}`, ""},
		{"lone surrogates", ups, `{"cwd":` + cwd + `,"prompt":"x\ud800y\udc00z\ud83d\ude00w\udbff"}`, ""},
		{"invalid utf8", ups, "{\"cwd\":" + cwd + ",\"prompt\":\"a\xE2\x82Ab\xED\xA0\x80c\xF0\x9F\x98\xC0\xAF\xFF\xF4\x90\x80\x80\xE0\x80z\"}", ""},
		{"raw unicode", ups, `{"cwd":` + cwd + `,"prompt":"¿Qué tal? ñandú 日本語 🚀🚀 é"}`, ""},
		{"bom", ups, "\xEF\xBB\xBF{\"cwd\":" + cwd + ",\"prompt\":\"x\"}", p("plain/sub")},
		{"empty stdin", ups, "", p("plain/sub")},
		{"only whitespace", ups, " \n\t ", p("plain")},
		{"invalid json", ups, `{not json`, p("detached")},
		{"null", ups, `null`, p("plain")},
		{"number", ups, `5`, p("plain")},
		{"zero", ups, `0`, p("plain")},
		{"array", ups, `[1,2]`, p("plain")},
		{"string", ups, `"hola"`, p("plain")},
		{"true", ups, `true`, p("plain")},
		{"no --event", nil, `{"cwd":` + cwd + `}`, ""},
		{"--event at the end", []string{"--event"}, `{"cwd":` + cwd + `}`, ""},
		{"--event empty", []string{"--event", ""}, `{"cwd":` + cwd + `}`, ""},
		{"odd event", []string{"x", "--event", `Ev"ñ\x`, "--event", "Otro"}, `{"cwd":` + cwd + `}`, ""},
		{"empty session", ups, `{"session_id":"","cwd":` + cwd + `}`, ""},
		{"session zero", ups, `{"session_id":0,"cwd":` + cwd + `}`, ""},
		{"session number", ups, `{"session_id":123,"cwd":` + cwd + `}`, ""},
		{"session null", ups, `{"session_id":null,"cwd":` + cwd + `}`, ""},
		{"source and reason not string", ups, `{"cwd":` + cwd + `,"source":true,"reason":false}`, ""},
		{"source empty", ups, `{"cwd":` + cwd + `,"source":"","reason":null}`, ""},
		{"cwd absent", ups, `{"session_id":"s"}`, p("plain/sub/deeper")},
		{"cwd empty", ups, `{"cwd":""}`, p("detached")},
		{"cwd relative", ups, `{"cwd":"sub/deeper"}`, p("plain")},
		{"cwd with slashes", ups, `{"cwd":"` + rootSlash + `/plain/sub"}`, ""},
		{"cwd with trailing slash", ups, `{"cwd":` + jstr(p("plain")+`\`) + `}`, ""},
		{"cwd number", ups, `{"cwd":42}`, p("plain")},
		{"lowercase drive", ups, `{}`, rootLower + `\plain`},
		{"duplicate keys", ups, `{"prompt":"primero","cwd":` + cwd + `,"prompt":"segundo"}`, ""},
		{"escaped key", ups, `{"pr\u006fmpt":"clave escapada","cwd":` + cwd + `}`, ""},
		{"key with uppercase", ups, `{"Prompt":"no cuenta","CWD":"x","cwd":` + cwd + `}`, ""},
		{"prompt not string", ups, `{"prompt":5,"cwd":` + cwd + `}`, ""},
		{"empty prompt", ups, `{"prompt":"","cwd":` + cwd + `}`, ""},
		{"payload real", ups, "{\r\n  \"session_id\": \"f4a3efb0-4054-4652-9fe0-6e9ce2015be0\",\r\n  \"transcript_path\": \"C:\\\\x.jsonl\",\r\n  \"cwd\": " + cwd + ",\r\n  \"permission_mode\": \"auto\",\r\n  \"hook_event_name\": \"UserPromptSubmit\",\r\n  \"prompt\": \"Replace the `log.js` <task-notification> & \\\"quotes\\\"\\n\\nnext\",\r\n  \"extra\": {\"a\": [1, 2, {\"b\": null}]}\r\n}\r\n", ""},
	}

	var out []tc
	for _, r := range repos {
		out = append(out, tc{"repo " + r, []string{"--event", "Stop"},
			`{"session_id":"s-1","cwd":` + jstr(p(r)) + `,"hook_event_name":"Stop"}`, ""})
	}
	return append(out, cases...)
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

// jstr builds a JSON string literal for the payloads.
func jstr(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

// harness is used by latency_windows_test.go, which compares against log.js
// with node while it exists (only with LATENCY=1).
type harness struct {
	t             *testing.T
	node, js, bin string // node, copied log.js, compiled binary
}

func newHarness(t *testing.T) *harness {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not in the PATH")
	}
	src, err := os.ReadFile(filepath.Join("..", "log.js"))
	if err != nil {
		t.Skip("../log.js is missing")
	}
	tmp := t.TempDir()
	h := &harness{t: t, node: node,
		js:  filepath.Join(tmp, "js", "log.js"),
		bin: filepath.Join(tmp, "go", "log.exe")}
	t.Setenv("TIME_HOME", filepath.Dir(h.bin))
	mustWrite(t, h.js, src)
	build := exec.Command("go", "build", "-o", h.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return h
}
