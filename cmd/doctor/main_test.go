package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reargentics/internal/hookerr"
)

func setup(t *testing.T) (root string) {
	root = t.TempDir()
	t.Setenv("REARGENTICS_HOME", filepath.Join(root, "rg"))
	for _, d := range []string{"rg/data", "rg/state", "vault/pm/backlog", "vault/pm/config"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	cfg := `{"schema":1,"vault":{"root":"` + filepath.ToSlash(filepath.Join(root, "vault")) + `"},"data":"` +
		filepath.ToSlash(filepath.Join(root, "rg", "data")) + `","profiles":{"p":{"main":"pm"}},"active":["p"]}`
	if err := os.WriteFile(filepath.Join(root, "rg", "config.json"), []byte(cfg), 0o666); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestDoctorFailsWithoutTimetrackerOrBinaries(t *testing.T) {
	root := setup(t)
	hookerr.Record("journal", os.ErrClosed)
	var out bytes.Buffer
	r := &report{w: &out}
	run(r, filepath.Join(root, "bin"), time.Now())
	got := out.String()
	for _, want := range []string{"FAIL profile p:", "FAIL binaries:", "WARN hook errors (7 days): journal 1", "OK   data:", "OK   state:"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if !r.fail {
		t.Error("expected a FAIL")
	}
}

func TestDoctorHealthy(t *testing.T) {
	root := setup(t)
	if err := os.MkdirAll(filepath.Join(root, "vault", "pm", "timetracker"), 0o777); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o777); err != nil {
		t.Fatal(err)
	}
	for _, b := range binaries {
		if err := os.WriteFile(filepath.Join(bin, b+".exe"), nil, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	r := &report{w: &out}
	run(r, bin, time.Now())
	if r.fail {
		t.Errorf("should not have failed:\n%s", out.String())
	}
}

func TestDoctorWithoutConfig(t *testing.T) {
	t.Setenv("REARGENTICS_HOME", t.TempDir())
	var out bytes.Buffer
	r := &report{w: &out}
	run(r, t.TempDir(), time.Now())
	if !r.fail || !strings.Contains(out.String(), "FAIL config") {
		t.Errorf("should have failed without config:\n%s", out.String())
	}
}

func TestDoctorPath(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	for _, c := range []struct{ path, want string }{
		{strings.Join([]string{"x", bin + string(filepath.Separator)}, string(filepath.ListSeparator)), "OK   PATH: includes"},
		{"x", "WARN PATH:"},
	} {
		var out bytes.Buffer
		checkPath(&report{w: &out}, bin, c.path)
		if !strings.HasPrefix(out.String(), c.want) {
			t.Errorf("%q: got %q", c.path, out.String())
		}
	}
}
