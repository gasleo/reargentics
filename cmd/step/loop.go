package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The implement -> check -> review loop. The launcher owns every transition:
// workers only return contracts, and the state lives in
// <ticket>/resolver/loop-<id>.json, written only here.

const (
	defaultMaxIterations = 3
	checkTimeout         = 15 * time.Minute
	issueLine            = 300 // chars of one finding in a prompt
	checkTail            = 1500
	promptTail           = 600
	maxPromptFindings    = 40
	maxBlockerLines      = 4
)

type loopDef struct {
	ID            string   `json:"id"`
	Implement     string   `json:"implement"`
	Review        []string `json:"review"`
	MaxIterations int      `json:"max_iterations"`
	// ReviewRunners runs review steps on another provider than the one that
	// implemented (whoever codes does not review), by step id: a code review
	// fits another provider, a QA that drives a browser may not.
	ReviewRunners map[string]string `json:"review_runners"`
}

type check struct {
	ID  string `json:"id"`
	Cwd string `json:"cwd"`
	Run string `json:"run"`
}

type finding struct {
	ID       string `json:"id"`
	Source   string `json:"source"` // check:<id> | review:<step> | user
	Severity string `json:"severity"`
	Where    string `json:"where"`
	Issue    string `json:"issue"`
	Status   string `json:"status"` // open | addressed | closed | disputed | waived
	Opened   int    `json:"opened"`
	Closed   int    `json:"closed"`
	Reason   string `json:"reason,omitempty"`
}

type checkResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Log    string `json:"log"`
}

type iterationLog struct {
	Iteration    int               `json:"iteration"`
	Revision     map[string]string `json:"revision"`
	Checks       []checkResult     `json:"checks"`
	OpenBlockers []string          `json:"open_blockers"`
}

type loopState struct {
	Loop          string            `json:"loop"`
	Iteration     int               `json:"iteration"`
	Phase         string            `json:"phase"` // implement | check | review | accepted | escalated
	MaxIterations int               `json:"max_iterations"`
	ReviewNext    int               `json:"review_next"`  // index of the review step to run next
	CompareFrom   int               `json:"compare_from"` // no-progress compares only with iterations from here
	Base          map[string]string `json:"base"`
	Checks        []check           `json:"checks"`
	Findings      []finding         `json:"findings"`
	Guardrails    []string          `json:"guardrails"`
	History       []iterationLog    `json:"history"`
	Escalation    string            `json:"escalation"`
}

// loopPrompt is what a loop adds to a worker's prompt.
type loopPrompt struct {
	section  string
	pathOnly bool // from iteration 2 the step's own contract goes by path
}

// Replaceable in tests.
var (
	// runCheck runs one check, writing its full output to log. It returns
	// whether it passed and the last checkTail characters of the output.
	runCheck = execCheck
	// revisionOf is the revision of a repo: sha, plus +dirty:<hash> if the
	// tree has uncommitted changes; "" if dir is not a git repo.
	revisionOf = gitRevision
	// forkPointOf is where a repo's branch left its upstream.
	forkPointOf = gitForkPoint
)

func loopPath(t *target, id string) string {
	return filepath.Join(t.ticketD, "resolver", "loop-"+id+".json")
}

// pickLoop finds the loop by id, or the only one.
func pickLoop(t *target, id string) (loopDef, error) {
	if len(t.loops) == 0 {
		return loopDef{}, errors.New("workflow.json has no loops")
	}
	if id == "" {
		if len(t.loops) > 1 {
			var ids []string
			for _, l := range t.loops {
				ids = append(ids, l.ID)
			}
			return loopDef{}, fmt.Errorf("--loop is required (%s)", strings.Join(ids, ", "))
		}
		return t.loops[0], nil
	}
	for _, l := range t.loops {
		if l.ID == id {
			return l, nil
		}
	}
	return loopDef{}, fmt.Errorf("workflow.json: no loop %s", id)
}

func loadLoop(t *target, def loopDef) (*loopState, error) {
	b, err := os.ReadFile(loopPath(t, def.ID))
	if os.IsNotExist(err) {
		max := def.MaxIterations
		if max == 0 {
			max = defaultMaxIterations
		}
		return &loopState{Loop: def.ID, Iteration: 1, Phase: "implement", MaxIterations: max, Base: map[string]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var st loopState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", loopPath(t, def.ID), err)
	}
	if st.Base == nil {
		st.Base = map[string]string{}
	}
	return &st, nil
}

func saveLoop(t *target, st *loopState) error {
	p := loopPath(t, st.Loop)
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(p, append(b, '\n'))
}

// loopRun is one `step loop` invocation.
type loopRun struct {
	t            *target
	def          loopDef
	st           *loopState
	profile      string
	runner       string
	reviewRunner string // --review-runner: every review step; else review_runners, else runner
	timeout      time.Duration
	last         *stepRun
	lastID       string
	notes        []string
}

func (lr *loopRun) event(typ string, data map[string]any) {
	data["type"] = typ
	if err := emit("emit", "note", "--data", mustJSON(data)); err != nil {
		lr.notes = append(lr.notes, err.Error())
	}
}

func (lr *loopRun) setPhase(phase string) {
	lr.st.Phase = phase
	lr.event("loop.phase", map[string]any{"loop": lr.st.Loop, "iteration": lr.st.Iteration, "phase": phase})
}

func cmdLoop(args []string, out io.Writer) (int, error) {
	fs := flag.NewFlagSet("loop", flag.ContinueOnError)
	profile := fs.String("profile", "", "")
	ticket := fs.String("ticket", "", "")
	loopID := fs.String("loop", "", "")
	runner := fs.String("runner", "", "")
	reviewRunner := fs.String("review-runner", "", "")
	cwd := fs.String("cwd", "", "")
	timeout := fs.Duration("timeout", 90*time.Minute, "")
	extend := fs.Int("extend", 0, "")
	if err := fs.Parse(args); err != nil {
		return 1, errors.New(usage)
	}
	t, err := resolveWorkflow(*profile, *ticket, *cwd)
	if err != nil {
		return 1, err
	}
	def, err := pickLoop(t, *loopID)
	if err != nil {
		return 1, err
	}
	st, err := loadLoop(t, def)
	if err != nil {
		return 1, err
	}
	lr := &loopRun{t: t, def: def, st: st, profile: *profile, runner: *runner, reviewRunner: *reviewRunner, timeout: *timeout}
	if *extend != 0 {
		if *extend < 0 || st.Phase != "escalated" {
			return 1, errors.New("--extend needs a positive number and an escalated loop")
		}
		st.MaxIterations += *extend
		st.Escalation = ""
		st.Iteration++
		st.CompareFrom = st.Iteration
		st.ReviewNext = 0
		lr.setPhase("implement")
		if err := saveLoop(t, st); err != nil {
			return 1, err
		}
	}
	code, err := lr.drive()
	if err != nil {
		return 1, err
	}
	fmt.Fprintln(out, strings.Join(lr.summary(), "\n"))
	return code, nil
}

// drive runs phases until the loop is accepted, escalated or a step needs the
// coordinator. The exit code is 1 only for a failed or blocked step.
func (lr *loopRun) drive() (int, error) {
	for {
		var stop bool
		var err error
		switch lr.st.Phase {
		case "implement":
			stop, err = lr.implement()
		case "check":
			err = lr.check()
		case "review":
			stop, err = lr.review()
		default:
			return 0, nil
		}
		if err != nil {
			return 1, err
		}
		if stop {
			if lr.last != nil && lr.last.code != 0 {
				return 1, nil
			}
			return 0, nil
		}
	}
}

func (lr *loopRun) run(stepID string, role string) (stepRun, *target, error) {
	t, err := lr.t.forStep(stepID)
	if err != nil {
		return stepRun{}, nil, err
	}
	var section string
	runner := lr.runner
	if role == "implement" {
		section = implementSection(lr.st, t)
	} else {
		section = reviewSection(lr.st, t)
		if runner, err = lr.reviewerRunner(t); err != nil {
			return stepRun{}, nil, err
		}
	}
	r, err := runStep(runOpts{t: t, profile: lr.profile, runner: runner, timeout: lr.timeout,
		loop: &loopPrompt{section: section, pathOnly: lr.st.Iteration > 1}})
	if err == nil {
		lr.last, lr.lastID = &r, stepID
	}
	return r, t, err
}

// reviewerCandidates is the order in which a reviewer of another provider is looked for.
var reviewerCandidates = []string{"claude", "codex", "antigravity"}

// reviewerRunner picks the runner of review step t. Whoever codes does not
// review: an explicit runner (--review-runner, review_runners) is kept, and a
// reviewer role without one goes to the first installed runner whose model
// comes from another provider than the implementer's. With none installed it
// stays on the implementer's runner, always in a fresh session; both cases of
// a shared provider are recorded in the journal.
func (lr *loopRun) reviewerRunner(t *target) (string, error) {
	explicit := lr.reviewRunner
	if explicit == "" {
		explicit = lr.def.ReviewRunners[t.step().ID]
	}
	if explicit == "" && !t.step().readOnly() {
		return lr.runner, nil
	}
	rp := lr.t.cfg.Profiles[lr.t.profile].Resolver
	impl, err := lr.t.forStep(lr.def.Implement)
	if err != nil {
		return "", err
	}
	implRunner := resolveRunner(rp, lr.runner)
	implModel, err := modelFor(rp, implRunner, impl.step().Model)
	if err != nil {
		return "", err
	}
	implProvider := providerOf(implRunner, implModel)
	same := func(runner string) bool {
		m, err := modelFor(rp, runner, t.step().Model)
		return err == nil && providerOf(runner, m) == implProvider
	}
	data := map[string]any{"step": t.step().ID, "implementer": implRunner + " " + implModel, "provider": implProvider}
	if explicit != "" {
		if same(explicit) {
			data["runner"], data["reason"] = explicit, "configured"
			lr.event("review.same-provider", data)
		}
		return explicit, nil
	}
	for _, c := range reviewerCandidates {
		if _, err := lookPath(runnerBinary[c]); err == nil && !same(c) {
			return c, nil
		}
	}
	data["runner"], data["reason"] = implRunner, "no runner of another provider installed"
	lr.event("review.same-provider", data)
	return lr.runner, nil
}

// implement returns stop=true if the step needs the coordinator.
func (lr *loopRun) implement() (bool, error) {
	st := lr.st
	if st.Iteration == 1 && len(st.Base) == 0 {
		if rev := revisionOf(lr.t.cwd); rev != "" {
			st.Base[repoKey(lr.t.cwd)] = baseSHA(rev)
		}
	}
	r, t, err := lr.run(lr.def.Implement, "implement")
	if err != nil {
		return false, err
	}
	c := readLoopContract(t.contract)
	// A partial implement that addressed every open blocker and declared its
	// checks goes on: the checks and the review judge it, and its leftover
	// pending (a push, another step's work) is not a reason to rerun it.
	if r.status != "done" && !(r.status == "partial" && len(c.Checks) > 0 && st.coversBlockers(c.Addressed)) {
		return true, saveLoop(lr.t, st)
	}
	st.upsertChecks(c.Checks)
	for _, id := range c.Addressed {
		if f := st.find(id); f != nil && f.Status == "open" {
			f.Status = "addressed"
		}
	}
	st.mergeGuardrails(c.Guardrails)
	h := st.iterationLog()
	h.Revision = map[string]string{}
	for _, ck := range st.Checks {
		key := repoKey(ck.Cwd)
		if _, ok := h.Revision[key]; ok {
			continue
		}
		if rev := revisionOf(ck.Cwd); rev != "" {
			h.Revision[key] = rev
			if st.Iteration == 1 && st.Base[key] == "" {
				if fp := forkPointOf(ck.Cwd); fp != "" {
					st.Base[key] = fp
				}
			}
		}
	}
	lr.setPhase("check")
	return false, saveLoop(lr.t, st)
}

func (lr *loopRun) check() error {
	st := lr.st
	runDir := runsPath(lr.t)
	if err := os.MkdirAll(runDir, 0o777); err != nil {
		return err
	}
	if len(st.Checks) == 0 {
		st.failFinding("check:none", "declare deterministic checks in `checks`")
	} else {
		st.passFinding("check:none")
	}
	var results []checkResult
	for _, c := range st.Checks {
		log := filepath.Join(runDir, fmt.Sprintf("loop-%s.%d.%s.log", st.Loop, st.Iteration, c.ID))
		pass, tail := runCheck(c, log)
		res := checkResult{ID: c.ID, Status: "pass", Log: log}
		if pass {
			st.passFinding("check:" + c.ID)
		} else {
			res.Status = "fail"
			st.failFinding("check:"+c.ID, tail)
		}
		results = append(results, res)
	}
	st.iterationLog().Checks = results
	if st.openChecks() {
		lr.nextIteration()
	} else {
		st.ReviewNext = 0
		lr.setPhase("review")
	}
	return saveLoop(lr.t, st)
}

func (lr *loopRun) review() (bool, error) {
	st := lr.st
	for st.ReviewNext < len(lr.def.Review) {
		r, t, err := lr.run(lr.def.Review[st.ReviewNext], "review")
		if err != nil {
			return false, err
		}
		c := readLoopContract(t.contract)
		// A review that stops partial because a blocker must be fixed first
		// has done its part: the fix is the implementer's, not a reason to
		// rerun the same review.
		if r.status != "done" && !(r.status == "partial" && c.hasOpenBlocker()) {
			return true, saveLoop(lr.t, st)
		}
		for _, f := range c.Findings {
			if f.ID == "" {
				st.add(finding{Source: "review:" + lr.def.Review[st.ReviewNext], Severity: f.Severity, Where: f.Where, Issue: f.Issue})
			} else if old := st.find(f.ID); old != nil {
				st.verdict(old, f.Status)
			}
		}
		st.upsertChecks(c.Checks)
		st.mergeGuardrails(c.Guardrails)
		st.ReviewNext++
		if err := saveLoop(lr.t, st); err != nil {
			return false, err
		}
	}
	// A finding the review did not confirm is not verified.
	for i := range st.Findings {
		if st.Findings[i].Status == "addressed" {
			st.Findings[i].Status = "open"
		}
	}
	if len(st.blockers()) == 0 {
		st.iterationLog().OpenBlockers = []string{}
		lr.setPhase("accepted")
		lr.event("loop.accepted", map[string]any{"loop": st.Loop, "iteration": st.Iteration})
	} else {
		lr.nextIteration()
	}
	return false, saveLoop(lr.t, st)
}

// nextIteration closes the iteration's record and either escalates or starts
// the next implement.
func (lr *loopRun) nextIteration() {
	st := lr.st
	open := st.blockers()
	st.iterationLog().OpenBlockers = open
	reason := ""
	if d := st.disputed(); len(d) > 0 && len(d) == len(open) {
		// Another implement round cannot settle a disagreement: the user does.
		reason = "disputed: " + strings.Join(d, ", ")
	} else if st.Iteration >= st.MaxIterations {
		reason = "max iterations"
	} else if prev := st.prevLog(); prev != nil && len(open) > 0 && prev.Iteration >= st.CompareFrom &&
		strings.Join(prev.OpenBlockers, ",") == strings.Join(open, ",") {
		reason = "no progress: same blockers " + strings.Join(open, ", ")
	}
	if reason != "" {
		st.Escalation = reason
		lr.setPhase("escalated")
		lr.event("loop.escalated", map[string]any{"loop": st.Loop, "reason": reason, "open_blockers": open})
		return
	}
	st.Iteration++
	st.ReviewNext = 0
	lr.setPhase("implement")
}

func baseSHA(rev string) string { return strings.SplitN(rev, "+", 2)[0] }

// iterationLog is the current iteration's record, created on demand.
func (st *loopState) iterationLog() *iterationLog {
	for i := range st.History {
		if st.History[i].Iteration == st.Iteration {
			return &st.History[i]
		}
	}
	st.History = append(st.History, iterationLog{Iteration: st.Iteration, Revision: map[string]string{}, OpenBlockers: []string{}})
	return &st.History[len(st.History)-1]
}

func (st *loopState) prevLog() *iterationLog {
	for i := range st.History {
		if st.History[i].Iteration == st.Iteration-1 {
			return &st.History[i]
		}
	}
	return nil
}

func (st *loopState) find(id string) *finding {
	for i := range st.Findings {
		if st.Findings[i].ID == id {
			return &st.Findings[i]
		}
	}
	return nil
}

// bySource is the latest finding a source raised.
func (st *loopState) bySource(source string) *finding {
	for i := len(st.Findings) - 1; i >= 0; i-- {
		if st.Findings[i].Source == source {
			return &st.Findings[i]
		}
	}
	return nil
}

func (st *loopState) add(f finding) *finding {
	n := 0
	for _, o := range st.Findings {
		if v, err := strconv.Atoi(strings.TrimPrefix(o.ID, "F")); err == nil && v > n {
			n = v
		}
	}
	f.ID = fmt.Sprintf("F%d", n+1)
	f.Status, f.Opened = "open", st.Iteration
	if f.Severity == "" {
		f.Severity = "blocker"
	}
	st.Findings = append(st.Findings, f)
	return &st.Findings[len(st.Findings)-1]
}

// failFinding opens (or reopens) the finding of a failed check; a waived one
// stays waived.
func (st *loopState) failFinding(source, issue string) {
	if len(issue) > checkTail {
		issue = issue[len(issue)-checkTail:]
	}
	f := st.bySource(source)
	switch {
	case f == nil || f.Status == "closed":
		st.add(finding{Source: source, Severity: "blocker", Issue: issue})
	case f.Status != "waived":
		f.Status, f.Issue, f.Closed = "open", issue, 0
	}
}

func (st *loopState) passFinding(source string) {
	if f := st.bySource(source); f != nil && f.Status != "closed" && f.Status != "waived" {
		f.Status, f.Closed = "closed", st.Iteration
	}
}

func (st *loopState) verdict(f *finding, status string) {
	switch status {
	case "closed":
		f.Status, f.Closed = "closed", st.Iteration
	case "disputed":
		f.Status = "disputed"
	default:
		f.Status = "open"
	}
}

func (st *loopState) upsertChecks(cs []check) {
	for _, c := range cs {
		replaced := false
		for i := range st.Checks {
			if st.Checks[i].ID == c.ID {
				st.Checks[i], replaced = c, true
			}
		}
		if !replaced {
			st.Checks = append(st.Checks, c)
		}
	}
}

func (st *loopState) mergeGuardrails(gs []string) {
	for _, g := range gs {
		g = strings.TrimSpace(g)
		dup := g == ""
		for _, o := range st.Guardrails {
			dup = dup || o == g
		}
		if !dup {
			st.Guardrails = append(st.Guardrails, g)
		}
	}
}

// openChecks reports an open finding raised by a check.
func (st *loopState) openChecks() bool {
	for _, f := range st.Findings {
		if strings.HasPrefix(f.Source, "check:") && f.Status == "open" {
			return true
		}
	}
	return false
}

// blockers are the ids of blocker findings still open; one addressed but not
// verified, or disputed, counts as open.
func (st *loopState) blockers() []string {
	return st.blockersIn("open", "addressed", "disputed")
}

func (st *loopState) disputed() []string { return st.blockersIn("disputed") }

// coversBlockers reports whether addressed names every open blocker.
func (st *loopState) coversBlockers(addressed []string) bool {
	for _, id := range st.blockersIn("open") {
		if !slices.Contains(addressed, id) {
			return false
		}
	}
	return true
}

func (st *loopState) blockersIn(status ...string) []string {
	ids := []string{}
	for _, f := range st.Findings {
		if f.Severity == "blocker" && slices.Contains(status, f.Status) {
			ids = append(ids, f.ID)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.TrimPrefix(ids[i], "F"))
		b, _ := strconv.Atoi(strings.TrimPrefix(ids[j], "F"))
		return a < b
	})
	return ids
}

type loopContract struct {
	Checks   []check `json:"checks"`
	Findings []struct {
		ID       string `json:"id"`
		Severity string `json:"severity"`
		Where    string `json:"where"`
		Issue    string `json:"issue"`
		Status   string `json:"status"`
	} `json:"findings"`
	Addressed  []string `json:"addressed"`
	Guardrails []string `json:"guardrails"`
}

func readLoopContract(p string) loopContract {
	var c loopContract
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// hasOpenBlocker reports whether the review left a blocker not closed.
func (c loopContract) hasOpenBlocker() bool {
	for _, f := range c.Findings {
		if f.Severity == "blocker" && f.Status != "closed" && f.Status != "waived" {
			return true
		}
	}
	return false
}

// oneLine collapses a finding to one line of at most n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-3]) + "..."
	}
	return s
}

func (f finding) line() string {
	l := f.ID + " [" + f.Severity + "]"
	if f.Where != "" {
		l += " " + f.Where
	}
	return l + ": " + oneLine(f.Issue, issueLine)
}

func findingLines(fs []finding) string {
	var sb strings.Builder
	for i, f := range fs {
		if i == maxPromptFindings {
			fmt.Fprintf(&sb, "- ... and %d more\n", len(fs)-i)
			break
		}
		sb.WriteString("- " + f.line() + "\n")
	}
	return sb.String()
}

func (st *loopState) with(status ...string) []finding {
	var out []finding
	for _, f := range st.Findings {
		for _, s := range status {
			if f.Status == s {
				out = append(out, f)
			}
		}
	}
	return out
}

func tailOf(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}

// lastChecks is the check section of the latest iteration: failing ones with
// the tail of their log, the rest as log paths.
func (st *loopState) lastChecks() string {
	var sb strings.Builder
	for i := len(st.History) - 1; i >= 0; i-- {
		h := st.History[i]
		if len(h.Checks) == 0 {
			continue
		}
		sb.WriteString("\nChecks of iteration " + strconv.Itoa(h.Iteration) + ":\n")
		for _, c := range h.Checks {
			sb.WriteString("- " + c.ID + ": " + c.Status + ", log " + filepath.ToSlash(c.Log) + "\n")
			if c.Status == "fail" {
				sb.WriteString("```\n" + tailOf(c.Log, promptTail) + "\n```\n")
			}
		}
		break
	}
	return sb.String()
}

func (st *loopState) guardrailLines() string {
	if len(st.Guardrails) == 0 {
		return ""
	}
	return "\nGuardrails (do not repeat these):\n- " + strings.Join(st.Guardrails, "\n- ") + "\n"
}

// answeredGates carries the user's answers to a path-only contract.
func answeredGates(contractPath string) string {
	var c struct {
		Gates map[string]struct {
			Status string `json:"status"`
			Value  string `json:"value"`
		} `json:"gates"`
	}
	b, err := os.ReadFile(contractPath)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return ""
	}
	var ids []string
	for id, g := range c.Gates {
		if g.Status == "answered" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var sb strings.Builder
	for _, id := range ids {
		sb.WriteString("- gate " + id + ": " + oneLine(c.Gates[id].Value, issueLine) + "\n")
	}
	if sb.Len() == 0 {
		return ""
	}
	return "\nGates the user answered:\n" + sb.String()
}

func implementSection(st *loopState, t *target) string {
	s := fmt.Sprintf("Iteration %d of %d. Fix the open findings below; list the ids you fixed in `addressed`. Declare or update deterministic `checks` (the launcher runs them after you; the review only runs if they pass). Do not mark a finding closed.\n", st.Iteration, st.MaxIterations)
	if open := st.with("open"); len(open) > 0 {
		s += "\nOpen findings:\n" + findingLines(open)
	} else {
		s += "\nNo open findings.\n"
	}
	return s + st.lastChecks() + st.guardrailLines() + answeredGates(t.contract)
}

func reviewSection(st *loopState, t *target) string {
	s := fmt.Sprintf("Iteration %d of %d. Review the change since base `%s` (`git diff <base>` per repo). Do not modify code. Return `findings`: new problems without id; for each id listed as addressed, a verdict `closed` or `open`. Only blockers keep the loop going.\n", st.Iteration, st.MaxIterations, baseLine(st.Base))
	if ad := st.with("addressed"); len(ad) > 0 {
		s += "\nAddressed, to verify:\n" + findingLines(ad)
	}
	if open := st.with("open"); len(open) > 0 {
		s += "\nOther open findings:\n" + findingLines(open)
	}
	return s + st.lastChecks() + st.guardrailLines() + answeredGates(t.contract)
}

func baseLine(base map[string]string) string {
	if len(base) == 0 {
		return "unknown"
	}
	var keys []string
	for k := range base {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 1 {
		return base[keys[0]]
	}
	var parts []string
	for _, k := range keys {
		parts = append(parts, filepath.ToSlash(k)+" "+base[k])
	}
	return strings.Join(parts, "`, `")
}

// summary is what `step loop` prints: at most maxLines lines.
func (lr *loopRun) summary() []string {
	st := lr.st
	lines := []string{fmt.Sprintf("loop %s · iteration %d · phase %s", st.Loop, st.Iteration, st.Phase)}
	next := ""
	if lr.last != nil {
		lines = append(lines, lr.last.head)
		b := lr.last.brief
		if len(b) > 4 {
			b = append(b[:3:3], "...")
		}
		lines = append(lines, b...)
		switch lr.last.status {
		case "waiting":
			next = fmt.Sprintf("answer the gate (step answer --step %s), then rerun step loop", lr.lastID)
		case "fail", "blocked":
			next = "fix the cause, then rerun step loop"
		case "budget", "partial":
			next = "rerun step loop: it resumes this phase"
		}
	}
	if n := len(st.History); n > 0 && len(st.History[n-1].Checks) > 0 {
		var cs []string
		for _, c := range st.History[n-1].Checks {
			cs = append(cs, c.ID+" "+c.Status)
		}
		lines = append(lines, "checks: "+strings.Join(cs, ", "))
	}
	if st.Escalation != "" {
		lines = append(lines, "escalated: "+st.Escalation)
	}
	ids := st.blockers()
	for i, id := range ids {
		if i == maxBlockerLines {
			lines = append(lines, fmt.Sprintf("... and %d more blockers", len(ids)-i))
			break
		}
		f := st.find(id)
		lines = append(lines, "blocker "+id+": "+oneLine(f.Issue, 80))
	}
	switch st.Phase {
	case "accepted":
		next = "loop accepted: continue with the next step"
	case "escalated":
		next = "ask the user: step loop --extend N, step finding close (waive) or stop"
	}
	if next != "" {
		lines = append(lines, "next: "+next)
	}
	for _, n := range lr.notes {
		lines = append(lines, "journal: "+n)
	}
	if len(lines) > maxLines {
		lines = append(lines[:maxLines-1], "...")
	}
	return lines
}

// execCheck runs a check through bash, or cmd without it, with stdin closed
// and the workers' environment.
func execCheck(c check, log string) (bool, string) {
	f, err := os.Create(log)
	if err != nil {
		return false, err.Error()
	}
	name, args := "cmd", []string{"/c", c.Run}
	if p, err := lookPath("bash"); err == nil {
		name, args = p, []string{"-c", c.Run}
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = c.Cwd
	cmd.Env = childEnv(os.Environ())
	cmd.Stdout, cmd.Stderr = f, f
	pass := false
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(f, "cannot run check: "+err.Error())
	} else {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			pass = err == nil
		case <-time.After(checkTimeout):
			_ = cmd.Process.Kill()
			<-done
			fmt.Fprintln(f, "timeout after "+checkTimeout.String())
		}
	}
	f.Close()
	return pass, tailOf(log, checkTail)
}

func git(dir string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
}

// repoKey names a repo the same way however its path was spelled (slashes,
// case, a subfolder): the base captured from --cwd must match the cwd of the
// checks, or the review diffs against the worker's own commit.
func repoKey(dir string) string {
	if b, err := git(dir, "rev-parse", "--show-toplevel"); err == nil {
		dir = strings.TrimSpace(string(b))
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	dir = filepath.ToSlash(filepath.Clean(dir))
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dir
}

func gitRevision(dir string) string {
	b, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	sha := strings.TrimSpace(string(b))
	if d, err := git(dir, "diff", "HEAD"); err == nil && len(d) > 0 {
		sum := sha256.Sum256(d)
		sha += "+dirty:" + hex.EncodeToString(sum[:4])
	}
	return sha
}

func gitForkPoint(dir string) string {
	if b, err := git(dir, "merge-base", "HEAD", "@{upstream}"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return baseSHA(gitRevision(dir))
}
