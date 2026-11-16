package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REARGENTICS_HOME", dir)
	t.Setenv("USERPROFILE", "/home/u")
	t.Setenv("HOME", "/home/u")
	return dir
}

const sample = `{"vault":{"root":"~/notes"},"data":"~/d",
"profiles":{"a":{"main":"ma","ticketPattern":"ABC-\\d+","repos":["~/code/a/**"]},
"b":{"main":"mb","repos":["~/code/**"],"vault":{"root":"/v"}}},
"active":["a","b"],"commitsJournal":"~/j.jsonl"}`

func TestMissing(t *testing.T) {
	t.Setenv("REARGENTICS_HOME", t.TempDir())
	if _, err := Load(); err == nil {
		t.Fatal("expected an error without config")
	}
}

func TestInvalid(t *testing.T) {
	write(t, "{no")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error with invalid JSON")
	}
}

func TestPaths(t *testing.T) {
	dir := write(t, sample)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.DataDir(), filepath.Join("/home/u", "d"); got != want {
		t.Errorf("DataDir %q != %q", got, want)
	}
	if got, want := c.StateDir(), filepath.Join(dir, "state"); got != want {
		t.Errorf("StateDir %q != %q", got, want)
	}
	if got, want := c.CommitsJournal(), filepath.Join("/home/u", "j.jsonl"); got != want {
		t.Errorf("CommitsJournal %q != %q", got, want)
	}
	if got, want := c.VaultDir("a", "backlog"), filepath.Join("/home/u", "notes", "ma", "backlog"); got != want {
		t.Errorf("VaultDir %q != %q", got, want)
	}
	if got, want := c.VaultDir("b", "x"), filepath.Join("/v", "mb", "x"); got != want {
		t.Errorf("VaultDir b %q != %q", got, want)
	}
	if re := c.TicketPattern("a"); re == nil || !re.MatchString("ABC-12") {
		t.Error("TicketPattern a")
	}
	if c.TicketPattern("b") != nil {
		t.Error("b has no ticketPattern")
	}
}

func TestDefaultData(t *testing.T) {
	dir := write(t, `{}`)
	c, _ := Load()
	if got, want := c.DataDir(), filepath.Join(dir, "data"); got != want {
		t.Errorf("DataDir %q != %q", got, want)
	}
}

func TestProfileForCwd(t *testing.T) {
	write(t, sample)
	c, _ := Load()
	cases := []struct {
		cwd string
		id  string
		ok  bool
	}{
		{"/home/u/code/a/x/y", "a", true},
		{"/home/u/code/a", "a", true},
		{"/home/u/code/other/z", "b", true},
		{"\\home\\u\\code\\a\\x", "a", true},
		{"/elsewhere", "", false},
	}
	for _, tc := range cases {
		id, ok := c.ProfileForCwd(tc.cwd)
		if id != tc.id || ok != tc.ok {
			t.Errorf("%q: got %q,%v", tc.cwd, id, ok)
		}
	}
	if runtime.GOOS == "windows" {
		if id, ok := c.ProfileForCwd("/HOME/U/Code/A/x"); id != "a" || !ok {
			t.Errorf("case-insensitive: %q,%v", id, ok)
		}
	}
}

func TestGlob(t *testing.T) {
	cases := []struct {
		p, t string
		ok   bool
	}{
		{"a/**/c", "a/c", true},
		{"a/**/c", "a/x/y/c", true},
		{"a/**/c", "a/x/y", false},
		{"a/*/c", "a/x/y/c", false},
		{"a/*/c", "a/x/c", true},
		{"a/**", "a", true},
		{"a/b*", "a/bcd", true},
	}
	for _, tc := range cases {
		if match(tc.p, tc.t) != tc.ok {
			t.Errorf("match(%q,%q) != %v", tc.p, tc.t, tc.ok)
		}
	}
}

func TestExpand(t *testing.T) {
	write(t, `{}`)
	c, _ := Load()
	if got := c.Expand("~"); got != "/home/u" {
		t.Errorf("~ -> %q", got)
	}
	if got := c.Expand("/abs"); got != "/abs" {
		t.Errorf("abs -> %q", got)
	}
}

func TestResolver(t *testing.T) {
	write(t, `{"profiles":{"w":{"main":"w","resolver":{"workflow":"~/wf","runner":"codex","models":{"codex":{"fast":"m1"}}}}},"active":["w"]}`)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	r := c.Profiles["w"].Resolver
	if got, want := c.Expand(r.Workflow), filepath.Join("/home/u", "wf"); got != want {
		t.Errorf("workflow %q != %q", got, want)
	}
	if r.Runner != "codex" || r.Models["codex"]["fast"] != "m1" {
		t.Errorf("resolver not parsed: %+v", r)
	}
}
