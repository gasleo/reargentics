// Command doctor checks that the reargentics installation is healthy: the
// config loads, the vaults of the active profiles have their folders, the
// data and state directories are writable, all 14 binaries are present and
// how many errors the hooks swallowed in the last week.
//
// One line per check (OK / WARN / FAIL); exits non-zero if there is any
// FAIL.
//
// Build: scripts/build.sh
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/hookerr"
	"sort"
	"strings"
	"time"
)

// binaries are the executables that scripts/build.sh builds, one per cmd/.
var binaries = []string{
	"agy-hook", "bash-guard", "budget", "commits", "doctor", "journal", "learning",
	"memory-context", "statusline", "step", "timelog", "timereport", "topic", "usage",
}

// vaultFolders: every profile needs the first three; the rest are
// optional and only reported.
var (
	requiredFolders = []string{"backlog", "config", "timetracker"}
	optionalFolders = []string{"bugs", "review", "notes"}
)

type report struct {
	w    io.Writer
	fail bool
}

func (r *report) line(level, format string, args ...any) {
	if level == "FAIL" {
		r.fail = true
	}
	fmt.Fprintf(r.w, "%-4s %s\n", level, fmt.Sprintf(format, args...))
}

func main() {
	r := &report{w: os.Stdout}
	exe, _ := os.Executable()
	run(r, filepath.Dir(exe), time.Now())
	if r.fail {
		os.Exit(1)
	}
}

func run(r *report, binDir string, now time.Time) {
	c, err := config.Load()
	if err != nil {
		r.line("FAIL", "config: %v", err)
	} else {
		r.line("OK", "config: %s", filepath.Join(config.Dir(), "config.json"))
		checkProfiles(r, c)
		checkDir(r, "data", c.DataDir())
		checkDir(r, "state", c.StateDir())
	}
	checkBinaries(r, binDir)
	checkHookErrors(r, now)
}

func checkProfiles(r *report, c *config.Config) {
	for _, id := range c.Active {
		if _, ok := c.Profiles[id]; !ok {
			r.line("FAIL", "profile %s: active but not defined in profiles", id)
			continue
		}
		root := c.VaultDir(id, "")
		if !isDir(root) {
			r.line("FAIL", "profile %s: vault %s is missing", id, root)
			continue
		}
		r.line("OK", "profile %s: vault %s", id, root)
		for _, f := range requiredFolders {
			if p := c.VaultDir(id, f); isDir(p) {
				r.line("OK", "profile %s: %s", id, f)
			} else {
				r.line("FAIL", "profile %s: %s is missing", id, p)
			}
		}
		for _, f := range optionalFolders {
			if isDir(c.VaultDir(id, f)) {
				r.line("OK", "profile %s: %s (optional)", id, f)
			} else {
				r.line("WARN", "profile %s: %s (optional) does not exist yet", id, f)
			}
		}
	}
}

func checkDir(r *report, name, dir string) {
	if !isDir(dir) {
		r.line("FAIL", "%s: %s does not exist", name, dir)
		return
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		r.line("FAIL", "%s: %s is not writable (%v)", name, dir, err)
		return
	}
	f.Close()
	os.Remove(f.Name())
	r.line("OK", "%s: %s writable", name, dir)
}

func checkBinaries(r *report, dir string) {
	var missing []string
	for _, b := range binaries {
		if _, err := os.Stat(filepath.Join(dir, b+".exe")); err != nil {
			missing = append(missing, b)
		}
	}
	if len(missing) > 0 {
		r.line("FAIL", "binaries: %v missing in %s", missing, dir)
		return
	}
	r.line("OK", "binaries: %d in %s", len(binaries), dir)
	checkPath(r, dir, os.Getenv("PATH"))
}

// checkPath: hooks call the binaries by full path, but a person runs
// `step log` from any directory, which needs bin on PATH.
func checkPath(r *report, dir, path string) {
	for _, p := range filepath.SplitList(path) {
		if p != "" && strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) {
			r.line("OK", "PATH: includes %s", dir)
			return
		}
	}
	r.line("WARN", "PATH: %s is missing, so `step log` and the other tools need their full path (see README, Install)", dir)
}

// checkHookErrors counts the errors of the last week per tool.
func checkHookErrors(r *report, now time.Time) {
	f, err := os.Open(filepath.Join(config.StatePath(), hookerr.File))
	if err != nil {
		r.line("OK", "hook errors (7 days): none recorded")
		return
	}
	defer f.Close()
	cutoff := now.AddDate(0, 0, -7)
	counts := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		var e hookerr.Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, e.TS); err == nil && ts.After(cutoff) {
			counts[e.Tool]++
		}
	}
	if len(counts) == 0 {
		r.line("OK", "hook errors (7 days): none")
		return
	}
	tools := make([]string, 0, len(counts))
	for t := range counts {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	for _, t := range tools {
		r.line("WARN", "hook errors (7 days): %s %d", t, counts[t])
	}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
