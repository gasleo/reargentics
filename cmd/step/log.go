package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/transcript"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// pollEvery is how often `step log --follow` re-reads the transcript.
var pollEvery = time.Second

const (
	stderrLines = 20
	edgeLines   = 3
)

var promptName = regexp.MustCompile(`^(.+)\.(\d+)\.prompt\.md$`)

// attemptRef is one launch of a step: <runs>/<ticket>/<key>.<n>.*
type attemptRef struct {
	key      string
	n        int
	attempts int // highest attempt of the step
	base     string
}

// runsDir finds the ticket's run folder, from any directory: the profile comes
// from --profile, the cwd, or the active profile whose ticket pattern matches
// the key. Without a ticket, the most recent run of any ticket. It needs no
// workflow.
func runsDir(profile, ticket string) (dir, key string, err error) {
	c, err := config.Load()
	if err != nil {
		return "", "", err
	}
	if ticket == "" {
		return latestRun(c, profile)
	}
	if profile == "" {
		cwd, _ := os.Getwd()
		cwd, _ = filepath.Abs(cwd)
		profile, _ = c.ProfileForCwd(cwd)
	}
	if profile == "" {
		for _, id := range c.Active {
			if re := c.TicketPattern(id); re != nil && re.FindString(ticket) == ticket {
				profile = id
				break
			}
		}
	}
	if profile == "" {
		return "", "", fmt.Errorf("no profile for %s: use --profile", ticket)
	}
	if _, ok := c.Profiles[profile]; !ok {
		return "", "", fmt.Errorf("profile %s is not defined", profile)
	}
	return filepath.Join(c.DataDir(), profile, "runs", ticket), ticket, nil
}

// latestRun is the ticket folder holding the most recently written prompt,
// across the active profiles (or only the given one).
func latestRun(c *config.Config, profile string) (dir, key string, err error) {
	profiles := c.Active
	if profile != "" {
		profiles = []string{profile}
	}
	var newest time.Time
	for _, id := range profiles {
		prompts, _ := filepath.Glob(filepath.Join(c.DataDir(), id, "runs", "*", "*.prompt.md"))
		for _, p := range prompts {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().After(newest) {
				newest, dir = fi.ModTime(), filepath.Dir(p)
			}
		}
	}
	if dir == "" {
		return "", "", errors.New("no worker runs yet")
	}
	return dir, filepath.Base(dir), nil
}

// pickAttempt chooses the run to show: with a step, its highest attempt (or
// the given one); without, the most recently modified prompt of the ticket.
func pickAttempt(dir, ticket, stepID string, attempt int) (attemptRef, error) {
	prompts, _ := filepath.Glob(filepath.Join(dir, "*.prompt.md"))
	type run struct {
		key string
		n   int
		mod time.Time
	}
	var runs []run
	for _, p := range prompts {
		m := promptName.FindStringSubmatch(filepath.Base(p))
		if m == nil || strings.HasSuffix(m[1], ".dry-run") {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		runs = append(runs, run{m[1], n, fi.ModTime()})
	}
	key := ""
	if stepID != "" {
		for _, r := range runs {
			if strings.HasPrefix(r.key, stepID+"-") {
				key = r.key
			}
		}
	} else {
		var latest run
		for _, r := range runs {
			if key == "" || r.mod.After(latest.mod) {
				key, latest = r.key, r
			}
		}
		if key != "" && attempt == 0 {
			attempt = latest.n
		}
	}
	if key == "" {
		return attemptRef{}, fmt.Errorf("no worker runs for %s", ticket)
	}
	ref := attemptRef{key: key}
	found := false
	for _, r := range runs {
		if r.key != key {
			continue
		}
		ref.attempts = max(ref.attempts, r.n)
		if r.n == attempt {
			found = true
		}
	}
	if attempt == 0 {
		attempt, found = ref.attempts, true
	}
	if !found {
		return attemptRef{}, fmt.Errorf("no attempt %d of step %s for %s", attempt, key, ticket)
	}
	ref.n = attempt
	ref.base = filepath.Join(dir, fmt.Sprintf("%s.%d", key, attempt))
	return ref, nil
}

// runResult is <base>.result.json, written when `step run` has evaluated the
// attempt: its presence tells `step log` the attempt finished.
type runResult struct {
	Status string `json:"status"`
	Cause  string `json:"cause"`
	Ended  string `json:"ended"`
}

// snapshot is what `step log` knows about an attempt at one moment.
type snapshot struct {
	transcript string
	events     []transcript.Event
	finished   bool
	status     string
	cause      string
	stderr     string
}

func (r attemptRef) snapshot() (snapshot, error) {
	var s snapshot
	if b, err := os.ReadFile(r.base + ".state.json"); err == nil {
		var st struct {
			Transcript string `json:"transcript"`
		}
		if json.Unmarshal(b, &st) == nil {
			s.transcript = st.Transcript
		}
	}
	if s.transcript != "" {
		ev, err := transcript.Events(s.transcript)
		if err != nil && !os.IsNotExist(err) {
			return s, err
		}
		s.events = ev
	}
	if b, err := os.ReadFile(r.base + ".result.json"); err == nil {
		var res runResult
		if json.Unmarshal(b, &res) == nil {
			s.finished, s.status, s.cause = true, res.Status, res.Cause
		}
	}
	// Runs from before result.json, or whose launcher died: the worker's own
	// final output, or a later attempt of the step, says it is over.
	if !s.finished && (r.n < r.attempts || workerEnded(r.base+".out.jsonl")) {
		s.finished, s.status = true, "ended"
	}
	if b, err := os.ReadFile(r.base + ".err.txt"); err == nil {
		s.stderr = lastLines(string(b), stderrLines)
	}
	return s, nil
}

// workerEnded: Claude writes its single result object at the end; Codex
// streams events and closes the turn with turn.completed or turn.failed.
func workerEnded(out string) bool {
	b, err := os.ReadFile(out)
	if err != nil {
		return false
	}
	return bytes.Contains(b, []byte(`"type":"result"`)) || bytes.Contains(b, []byte(`"type":"turn.completed"`)) || bytes.Contains(b, []byte(`"type":"turn.failed"`))
}

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\r\n \t")
	if s == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s snapshot) label() string {
	switch {
	case !s.finished:
		return "running"
	case s.status == "fail":
		return "fail: " + s.cause
	}
	return s.status
}

func cmdLog(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	profile := fs.String("profile", "", "")
	ticket := fs.String("ticket", "", "")
	stepID := fs.String("step", "", "")
	attempt := fs.Int("attempt", 0, "")
	follow := fs.Bool("follow", false, "")
	full := fs.Bool("full", false, "")
	asJSON := fs.Bool("json", false, "")
	since := fs.Int("since", 0, "")
	// `step log JMS2-1 --follow`: the key may come first, before the flags.
	var key string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		key, args = strings.ToUpper(args[0]), args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return errors.New(usage)
	}
	if *ticket == "" {
		*ticket = key
	}
	dir, tk, err := runsDir(*profile, *ticket)
	if err != nil {
		return err
	}
	ref, err := pickAttempt(dir, tk, *stepID, *attempt)
	if err != nil {
		return err
	}
	snap, err := ref.snapshot()
	if err != nil {
		return err
	}
	if *asJSON {
		return writeLogJSON(out, ref, snap, *since)
	}
	fmt.Fprintf(out, "%s · attempt %d · %s · %s\n", ref.key, ref.n, snap.label(), tk)
	if snap.transcript == "" {
		fmt.Fprintln(out, "transcript: (none yet)")
	} else {
		fmt.Fprintln(out, "transcript: "+snap.transcript)
	}
	if !*follow {
		for _, e := range snap.events {
			renderEvent(out, e, *full)
		}
		renderStderr(out, snap.stderr)
		return nil
	}
	done := 0
	for {
		// An event is printed once its output is known; a pending one holds
		// the rest back until it completes.
		printed := false
		for done < len(snap.events) && (snap.events[done].Kind == "text" || snap.events[done].Output != nil) {
			renderEvent(out, snap.events[done], *full)
			done++
			printed = true
		}
		if snap.finished && !printed {
			for ; done < len(snap.events); done++ {
				renderEvent(out, snap.events[done], *full)
			}
			renderStderr(out, snap.stderr)
			fmt.Fprintf(out, "%s · attempt %d · %s\n", ref.key, ref.n, snap.label())
			return nil
		}
		time.Sleep(pollEvery)
		if snap, err = ref.snapshot(); err != nil {
			return err
		}
	}
}

// writeLogJSON prints the snapshot for the web viewer. The caller asks again
// with --since <total>; the first pending tool comes back too, so its output
// is delivered once it completes.
func writeLogJSON(out io.Writer, ref attemptRef, s snapshot, since int) error {
	start := since
	for i, e := range s.events {
		if e.Kind == "tool" && e.Output == nil {
			start = min(start, i)
			break
		}
	}
	start = max(0, min(start, len(s.events)))
	evs := s.events[start:]
	if evs == nil {
		evs = []transcript.Event{}
	}
	b, err := json.Marshal(struct {
		Step       string             `json:"step"`
		Attempt    int                `json:"attempt"`
		Attempts   int                `json:"attempts"`
		Transcript string             `json:"transcript"`
		Finished   bool               `json:"finished"`
		Status     string             `json:"status"`
		Cause      string             `json:"cause"`
		Events     []transcript.Event `json:"events"`
		Total      int                `json:"total"`
		Stderr     string             `json:"stderr"`
	}{ref.key, ref.n, ref.attempts, s.transcript, s.finished, s.status, s.cause, evs, len(s.events), s.stderr})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}

const pad = "          " // under the HH:MM:SS column

func clock(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "        "
	}
	return t.Local().Format("15:04:05")
}

func renderEvent(out io.Writer, e transcript.Event, full bool) {
	if e.Kind == "text" {
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(e.Text, "\r\n", "\n")), "\n")
		for i, l := range lines {
			if i == edgeLines {
				break
			}
			if i == 0 {
				fmt.Fprintf(out, "%s  › %s\n", clock(e.TS), l)
			} else {
				fmt.Fprintf(out, "%s› %s\n", pad, l)
			}
		}
		return
	}
	name := e.Tool
	if e.Error {
		name = "✗ " + name
	}
	fmt.Fprintf(out, "%s  %-6s %s\n", clock(e.TS), name, e.Input)
	if e.Output == nil {
		fmt.Fprintf(out, "%s│ (running)\n", pad)
		return
	}
	body := strings.TrimRight(strings.ReplaceAll(*e.Output, "\r\n", "\n"), "\n")
	if body == "" {
		return
	}
	lines := strings.Split(body, "\n")
	if !full && len(lines) > 2*edgeLines {
		hidden := len(lines) - 2*edgeLines
		lines = append(append(lines[:edgeLines:edgeLines], fmt.Sprintf("… %d more lines …", hidden)), lines[len(lines)-edgeLines:]...)
	}
	for _, l := range lines {
		fmt.Fprintf(out, "%s│ %s\n", pad, l)
	}
	if e.Truncated {
		fmt.Fprintf(out, "%s│ … output cut at 20000 characters …\n", pad)
	}
}

func renderStderr(out io.Writer, s string) {
	if s != "" {
		fmt.Fprintf(out, "stderr:\n%s\n", s)
	}
}
