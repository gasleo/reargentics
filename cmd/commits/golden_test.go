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
	"time"
)

// Compares the binary against goldens in testdata/: each case is a directory
// with case.json (arguments, journal mode, expected exit code),
// in/journal.jsonl if the case has a journal and want/ (expected stdout and
// stderr, byte for byte). The goldens were generated with commits.js while it
// existed, validated by parity; -update regenerates them from the binary (or
// with -js ../commits.js, from node).
//
// The journal is isolated with COMMITS_JOURNAL pointing to a temporary file,
// or, for the default path (~/.reargentics/data/commits/journal.jsonl), with
// USERPROFILE/HOME pointing to a temporary home. Since the default filter is
// "today", the journal stores {{TODAY}} and it is replaced when running by
// the local date of the day; in the output, that date and the temporary paths
// are masked again ({{TODAY}}, {{JOURNAL}}, {{HOME}}) before comparing.

var (
	update = flag.Bool("update", false, "regenerates the goldens in testdata/ from the binary")
	fromJS = flag.String("js", "", "with -update, generates the goldens with node and this script instead of the binary")
)

const todayMark = "{{TODAY}}"

type tc struct {
	name       string
	args       []string
	journal    []byte
	journalEnv string // "" in the temporary home, "file" via COMMITS_JOURNAL, any other value as is
}

type caseMeta struct {
	Name       string   `json:"name"`
	Args       []string `json:"args"`
	JournalEnv string   `json:"journalEnv"`
	Code       int      `json:"code"`
}

type result struct {
	stdout, stderr string
	code           int
}

type runner struct {
	t                     *testing.T
	bin, home, journalTmp string
}

func newRunner(t *testing.T) *runner {
	tmp := t.TempDir()
	r := &runner{t: t, bin: filepath.Join(tmp, "go", "commits.exe"), home: filepath.Join(tmp, "home"),
		journalTmp: filepath.Join(tmp, "journal", "journal.jsonl")}
	build := exec.Command("go", "build", "-o", r.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return r
}

func (r *runner) run(c tc) result {
	t := r.t
	t.Helper()
	today := time.Now().Format("2006-01-02")
	_ = os.RemoveAll(r.home)
	_ = os.Remove(r.journalTmp)
	journal := bytes.ReplaceAll(c.journal, []byte(todayMark), []byte(today))
	vars := []string{"USERPROFILE=" + r.home, "HOME=" + r.home}
	switch c.journalEnv {
	case "":
		if c.journal != nil {
			mustWrite(t, filepath.Join(r.home, ".reargentics", "data", "commits", "journal.jsonl"), journal)
		}
		vars = append(vars, "COMMITS_JOURNAL=")
	case "file":
		if c.journal != nil {
			mustWrite(t, r.journalTmp, journal)
		}
		vars = append(vars, "COMMITS_JOURNAL="+r.journalTmp)
	default:
		vars = append(vars, "COMMITS_JOURNAL="+c.journalEnv)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "USERPROFILE", "HOME", "COMMITS_JOURNAL":
			continue
		}
		env = append(env, kv)
	}
	cmd := exec.Command(r.bin, c.args...)
	if *update && *fromJS != "" {
		cmd = exec.Command("node", append([]string{*fromJS}, c.args...)...)
	}
	cmd.Env = append(env, vars...)
	cmd.Dir = filepath.Dir(r.bin)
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
	mask := strings.NewReplacer(r.journalTmp, "{{JOURNAL}}", r.home, "{{HOME}}", today, todayMark)
	res.stdout, res.stderr = mask.Replace(stdout.String()), mask.Replace(stderr.String())
	return res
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
		c := tc{name: meta.Name, args: meta.Args, journalEnv: meta.JournalEnv}
		if data, err := os.ReadFile(filepath.Join(d, "in", "journal.jsonl")); err == nil {
			c.journal = data
		}
		want := result{code: meta.Code,
			stdout: string(mustRead(t, filepath.Join(d, "want", "stdout"))),
			stderr: string(mustRead(t, filepath.Join(d, "want", "stderr")))}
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
		if c.journal != nil {
			mustWrite(t, filepath.Join(d, "in", "journal.jsonl"), c.journal)
		}
		meta, _ := json.MarshalIndent(caseMeta{c.name, c.args, c.journalEnv, res.code}, "", "  ")
		mustWrite(t, filepath.Join(d, "case.json"), append(meta, '\n'))
		mustWrite(t, filepath.Join(d, "want", "stdout"), []byte(res.stdout))
		mustWrite(t, filepath.Join(d, "want", "stderr"), []byte(res.stderr))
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

// cases is the list the goldens come from.
func cases() []tc {
	today := todayMark
	journal := []byte(strings.Join([]string{
		`{"ts":"2026-10-13T09:00:00-03:00","event":"commit","repo":"acm-tenants-api","path":"C:/r/a","branch":"acme-1111-x","ticket":"ACME-1111","hash":"1111111111aaaa","subject":"feat(ACME-1111): primero","authored":"2026-10-13T09:00:00-03:00"}`,
		// amend of the previous one: same author date, another hash; this one stays.
		`{"ts":"2026-10-13T09:05:00-03:00","event":"commit","repo":"acm-tenants-api","path":"C:/r/a","branch":"acme-1111-x","ticket":"ACME-1111","hash":"2222222222bbbb","subject":"feat(ACME-1111): primero (amend)","authored":"2026-10-13T09:00:00-03:00"}`,
		`{"ts":"2026-10-13T10:00:00-03:00","event":"commit","repo":"acmeco-mobile","path":"C:/r/b","branch":"acme-2222-y","ticket":"ACME-2222","hash":"3333333333cccc","subject":"fix: corrección de tildes ñandú 🚀","authored":"2026-10-13T08:30:00-03:00"}`,
		`{"ts":"2026-10-13T10:10:00-03:00","event":"push","repo":"acmeco-mobile","hashes":["3333333333cccc","2222222222bbbb"]}`,
		`{"ts":"2026-10-13T11:00:00-03:00","event":"commit","repo":"acmeco-mobile","hash":"4444444444dddd","subject":"Merge branch 'develop'","authored":"2026-10-13T11:00:00-03:00"}`,
		`{"ts":"2026-10-13T23:30:00-03:00","event":"commit","repo":"r-medianoche","ticket":"acme-3333","hash":"5555555555eeee","subject":"tarde","authored":"2026-10-13T23:30:00-03:00"}`,
		`{"ts":"2026-10-14T02:30:00Z","event":"commit","repo":"r-utc","ticket":"ACME-3333","hash":"6666666666ffff","subject":"en UTC, 23:30 local del 13"}`,
		`{"ts":"2026-10-14T09:00:00-03:00","event":"commit","repo":"r-sin-ticket","hash":"7777777777","subject":"sin ticket","authored":"2026-10-14T09:00:00-03:00"}`,
		`not json`,
		``,
		`{"ts":"2026-10-14T09:10:00-03:00","event":"commit",`,
		`null`,
		`"loose"`,
		`{"ts":"2026-10-14T09:20:00-03:00","event":"checkout","repo":"x"}`,
		`{"ts":"2026-10-14T09:30:00-03:00","event":"commit","repo":"r-crlf","ticket":"ACME-4444","hash":"8888888888","subject":"crlf","authored":"2026-10-14T09:30:00-03:00"}` + "\r",
		`{"ts":"2026-10-15T09:00:00-03:00","event":"commit","repo":"r-campos","hash":"9999999999","authored":"2026-10-15T09:00:00-03:00","extra":{"b":1,"a":[1,"x",null]}}`,
		`{"ts":"` + today + `T08:00:00","event":"commit","repo":"r-hoy","ticket":"ACME-5555","hash":"aaaaaaaaaa","subject":"de hoy","authored":"` + today + `T08:00:00"}`,
		`{"ts":"` + today + `T09:00:00","event":"commit","repo":"r-hoy","ticket":"ACME-5555","hash":"bbbbbbbbbb","subject":"Merge pull request #1","authored":"` + today + `T09:00:00"}`,
	}, "\n") + "\n")
	empty := []byte{}

	cases := []tc{
		{"no journal", nil, nil, "file"},
		{"no journal in the home", nil, nil, ""},
		{"journal off", nil, journal, "off"},
		{"empty journal", []string{"--all"}, empty, "file"},
		{"empty journal json", []string{"--all", "--json"}, empty, "file"},
		{"journal in the default home", []string{"--all"}, journal, ""},
	}
	for _, args := range [][]string{
		nil, {"--json"}, {"--merges"}, {"--all"}, {"--all", "--merges"}, {"--all", "--json"}, {"--all", "--merges", "--json"},
		{"--date", "2026-10-13"}, {"--date", "2026-10-14"}, {"--date", "2026-10-12"}, {"--date", "2026-10-13", "--json"},
		{"--since", "2026-10-14"}, {"--until", "2026-10-13"}, {"--since", "2026-10-13", "--until", "2026-10-14"},
		{"--since", "2026-10-14", "--until", "2026-10-14"}, {"--since", "2026-10-15", "--until", "2026-10-13"},
		{"--date", "2026-10-13", "--since", "2026-10-15"}, {"--date", ""}, {"--since"}, {"--since", "--all"},
		{"--ticket", "ACME-3333", "--all"}, {"--ticket", "acme-1111", "--all"}, {"--ticket", "ACME-9999", "--all"},
		{"--ticket", "ACME-2222"}, {"--ticket", "ACME-3333", "--date", "2026-10-13"},
		{"--repo", "MOBILE", "--all"}, {"--repo", "acmeco", "--all", "--merges"}, {"--repo", "no-such-repo", "--all"},
		{"--all", "--unknown-flag"},
	} {
		cases = append(cases, tc{"journal " + strings.Join(args, " "), args, journal, "file"})
	}
	return cases
}
