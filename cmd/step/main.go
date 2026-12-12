// Command step runs one step of a /resolver run in a fresh headless worker.
//
// The coordinator (the user's chat) never does a step's work: it calls
// `step run`, which composes the worker's prompt (header, brief, contract
// extensions, step note, contracts), launches `claude -p` or `codex exec` with
// the step's model, effort and budget from workflow.json, waits, checks the
// contract the worker wrote and prints a short summary. The worker cannot ask
// the user: a question goes into the contract as a waiting gate and the worker
// ends; the coordinator asks, records the answer with `step answer` and runs
// the step again.
//
// Flow events go through journal.exe (next to this executable), with the
// coordinator's environment, so they land in the coordinator's run. Run files
// (prompt, budget state, raw output) live in data, not in the vault.
//
// Before launching, the viewer's preflight checks what this step needs; if it
// fails the status is blocked and no worker runs.
//
// Exit codes: 0 done, waiting, budget and partial; 1 fail, blocked or any error.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../step.exe .
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reargentics/internal/config"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const usage = `usage:
  step run    --ticket T --step NN [--profile P] [--runner claude|codex|antigravity] [--cwd DIR] [--timeout 90m] [--context FILE] [--dry-run]
  step loop   --ticket T [--loop ID] [--profile P] [--runner claude|codex|antigravity] [--review-runner R] [--cwd DIR] [--timeout 90m] [--extend N]
  step finding add   --ticket T [--loop ID] --text TEXT [--severity blocker|major|minor] [--where FILE:LINE] [--profile P]
  step finding close --ticket T [--loop ID] --id F3 --reason TEXT [--profile P]
  step answer --ticket T --step NN --gate G --value V [--profile P]
  step log    [T | --ticket T] [--step NN] [--attempt N] [--profile P] [--follow] [--full] [--json] [--since K]
              without a ticket: the latest worker run of any ticket`

const maxLines = 15

// maxPreflight caps the preflight lines `step run` prints when it blocks.
const maxPreflight = 6

// workerHeader opens every worker prompt. Placeholders are {{...}}.
const workerHeader = `You run step {{id}} {{name}} of ticket {{ticket}} and only that step.

You are headless: never ask the user. A question goes into the contract as ` + "`gates.<gate id> = {\"status\":\"waiting\",\"question\":\"...\",\"options\":[\"...\"]}`" + ` and then you end. Answered gates arrive as ` + "`{\"status\":\"answered\",\"value\":\"...\",\"origin\":\"user\"}`" + ` in this step's contract below.

Outbound actions (push, pull request, issue tracker writes, messages) are never executed: record them in ` + "`actions`" + ` as ` + "`pending-ok`" + `.

{{deliver}} following the base contract (step, ticket, answers, entities, deviations, low_confidence, global_confidence, evidence, gates, actions, added_steps, artifact) and the package extensions below, and add ` + "`\"pending\": [...]`" + ` for anything left undone.

The journal run is already open: record events with ` + "`{{journal}} emit <type> --step {{id}} [--data '<JSON object>']`" + `, for example ` + "`{{journal}} emit note --step {{id}} --data '{\"text\":\"...\"}'`" + `. The only types are gate.wait, gate.answer, action.pending, action.ok, action.done, action.discard, checkpoint, block, unblock and note, and the only flags are --step and --data (single quotes keep the JSON intact in bash and PowerShell); there is no --note, --message or --summary. Emit action.done only after the command it records exited 0. Never ` + "`journal start`" + `, and never step.start, step.end or contract.write: the launcher records those.

Paths inside the contract use forward slashes: a Windows backslash breaks the JSON.

A hook enforces the step budget (context {{context}}, calls {{calls}}): when it warns, close the step. Finish when the contract is delivered. Leave no background processes.`

// deliver is the runner-dependent sentence of the header. codex keeps writing
// the final answer in a strict envelope (--output-schema requires strict
// schemas and the open contract cannot meet them); the launcher converts it.
var deliver = map[string]string{
	"claude":      "End the step by returning the contract as your final structured output instead of writing a file (the launcher saves it to `{{contract}}`),",
	"antigravity": "End the step by returning the contract as your final structured output instead of writing a file (the launcher saves it to `{{contract}}`),",
	"codex":       "End the step by returning the contract as your final answer in the envelope of the output schema, not by writing a file (answers, gates and actions are arrays of objects with an id or name; entities, evidence and artifact go as JSON text in `entities_json`, `evidence_json` and `artifact_json`; unused optional fields are null; the launcher saves it to `{{contract}}`),",
}

// Replaceable in tests.
var (
	newCommand = exec.Command
	lookPath   = exec.LookPath
	binDir     = func() string {
		exe, _ := os.Executable()
		return filepath.Dir(exe)
	}
	// emit runs journal.exe with the coordinator's environment.
	emit = func(args ...string) error {
		cmd := exec.Command(filepath.Join(binDir(), "journal.exe"), args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("journal %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
)

var defaultModels = map[string]map[string]string{
	"claude": {"fast": "haiku", "balanced": "sonnet", "frontier": "opus"},
	"codex":  {"fast": "gpt-6-luna", "balanced": "gpt-6-sol", "frontier": "gpt-6-astra"},
	// antigravity (agy) runs Gemini; the effort goes in --effort.
	"antigravity": {"fast": "gemini-3.8-flash-medium", "balanced": "gemini-4-argon-medium", "frontier": "gemini-4-argon-high"},
}

type stepDef struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Agent  string `json:"agent"` // role: "explorer", "researcher", "worker", or "<role> + <helper>"
	Budget *struct {
		Context *int `json:"context"`
		Calls   *int `json:"calls"`
	} `json:"budget"`
}

// role is the step's main role, the first word of agent; "worker" if unset.
func (s stepDef) role() string {
	if f := strings.Fields(strings.ToLower(s.Agent)); len(f) > 0 {
		return f[0]
	}
	return "worker"
}

// readOnly roles read the repo and never change it: they run tests and builds,
// but an edit, a commit or a checkout fails the step.
func (s stepDef) readOnly() bool {
	r := s.role()
	return r == "explorer" || r == "researcher"
}

// resolveRunner is the runner of a launch: the flag, else the profile's, else claude.
func resolveRunner(rp config.Resolver, runner string) string {
	if runner == "" {
		runner = rp.Runner
	}
	if runner == "" {
		runner = "claude"
	}
	return runner
}

// runnerBinary is the CLI each runner launches.
var runnerBinary = map[string]string{"claude": "claude", "codex": "codex", "antigravity": "agy"}

// providerOf is who trained the model. It is the runner's provider, except in
// antigravity, which also serves Claude and GPT models: there the model says.
func providerOf(runner, model string) string {
	m := strings.ToLower(model)
	switch {
	case runner == "claude":
		return "anthropic"
	case runner == "codex":
		return "openai"
	case strings.HasPrefix(m, "claude"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt"):
		return "openai"
	case runner == "antigravity":
		return "google"
	}
	return runner
}

type gate struct {
	Status   string   `json:"status"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

type contract struct {
	Gates   map[string]gate   `json:"gates"`
	Pending []json.RawMessage `json:"pending"`
}

type state struct {
	Calls      *int `json:"calls"`
	MaxContext *int `json:"max_context"`
	Exceeded   bool `json:"exceeded"`
}

// target is everything resolved from the flags and the config for one step.
type target struct {
	cfg      *config.Config
	profile  string
	ticket   string
	workflow string
	steps    []stepDef
	loops    []loopDef
	idx      int
	cwd      string
	ticketD  string // ticket folder
	contract string // this step's contract
}

func (t *target) step() stepDef { return t.steps[t.idx] }
func (t *target) key() string   { return t.step().ID + "-" + t.step().Slug }

func main() {
	code, err := run(os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "step:", err)
		code = 1
	}
	os.Exit(code)
}

func run(args []string, out io.Writer) (int, error) {
	if len(args) == 0 {
		return 1, errors.New(usage)
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:], out)
	case "loop":
		return cmdLoop(args[1:], out)
	case "finding":
		return 0, cmdFinding(args[1:], out)
	case "answer":
		return 0, cmdAnswer(args[1:], out)
	case "log":
		return 0, cmdLog(args[1:], out)
	}
	return 1, errors.New(usage)
}

// resolve loads the config, the profile and the step's definition and paths.
func resolve(profile, ticket, stepID, cwd string) (*target, error) {
	if ticket == "" || stepID == "" {
		return nil, errors.New("--ticket and --step are required")
	}
	t, err := resolveWorkflow(profile, ticket, cwd)
	if err != nil {
		return nil, err
	}
	return t.forStep(stepID)
}

// resolveWorkflow loads the config, the profile and the workflow, no step yet.
func resolveWorkflow(profile, ticket, cwd string) (*target, error) {
	if ticket == "" {
		return nil, errors.New("--ticket is required")
	}
	c, err := config.Load()
	if err != nil {
		return nil, err
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cwd, _ = filepath.Abs(cwd)
	if profile == "" {
		p, ok := c.ProfileForCwd(cwd)
		if !ok {
			return nil, fmt.Errorf("no profile for %s: use --profile", cwd)
		}
		profile = p
	}
	p, ok := c.Profiles[profile]
	if !ok {
		return nil, fmt.Errorf("profile %s is not defined", profile)
	}
	if p.Resolver.Workflow == "" {
		return nil, fmt.Errorf("profile %s has no resolver.workflow", profile)
	}
	t := &target{cfg: c, profile: profile, ticket: ticket, cwd: cwd, workflow: c.Expand(p.Resolver.Workflow), idx: -1}
	b, err := os.ReadFile(filepath.Join(t.workflow, "workflow.json"))
	if err != nil {
		return nil, err
	}
	var wf struct {
		Steps []stepDef `json:"steps"`
		Loops []loopDef `json:"loops"`
	}
	if err := json.Unmarshal(b, &wf); err != nil {
		return nil, fmt.Errorf("workflow.json: %w", err)
	}
	t.steps, t.loops = wf.Steps, wf.Loops
	t.ticketD = filepath.Join(c.VaultDir(profile, "backlog"), ticket)
	return t, nil
}

// forStep is a copy of the target pointing at one step.
func (t *target) forStep(stepID string) (*target, error) {
	c := *t
	c.idx = -1
	for i, s := range c.steps {
		if s.ID == stepID {
			c.idx = i
		}
	}
	if c.idx < 0 {
		return nil, fmt.Errorf("workflow.json: no step %s", stepID)
	}
	c.contract = filepath.Join(c.ticketD, "resolver", c.key()+".json")
	return &c, nil
}

func cmdRun(args []string, out io.Writer) (int, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	profile := fs.String("profile", "", "")
	ticket := fs.String("ticket", "", "")
	stepID := fs.String("step", "", "")
	runner := fs.String("runner", "", "")
	cwd := fs.String("cwd", "", "")
	timeout := fs.Duration("timeout", 90*time.Minute, "")
	contextFile := fs.String("context", "", "")
	dry := fs.Bool("dry-run", false, "")
	if err := fs.Parse(args); err != nil {
		return 1, errors.New(usage)
	}
	t, err := resolve(*profile, *ticket, *stepID, *cwd)
	if err != nil {
		return 1, err
	}
	extra := ""
	if *contextFile != "" {
		b, err := os.ReadFile(*contextFile)
		if err != nil {
			return 1, fmt.Errorf("--context: %w", err)
		}
		if extra = strings.TrimSpace(string(b)); extra == "" {
			return 1, fmt.Errorf("--context: %s is empty", *contextFile)
		}
	}
	r, err := runStep(runOpts{t: t, profile: *profile, runner: *runner, timeout: *timeout, extra: extra, dry: *dry})
	if err != nil {
		return 1, err
	}
	fmt.Fprintln(out, strings.Join(r.lines, "\n"))
	return r.code, nil
}

// runOpts is one launch of a step, from `step run` or from a loop.
type runOpts struct {
	t       *target
	profile string // the --profile flag as given, for the preflight
	runner  string
	timeout time.Duration
	extra   string // the coordinator's --context text
	dry     bool
	loop    *loopPrompt
}

// stepRun is what a launch leaves: the status, what to print and the exit code.
// head and brief are the part of lines a loop repeats.
type stepRun struct {
	status string
	head   string
	brief  []string
	lines  []string
	code   int
}

// runStep launches the step in a fresh worker and evaluates its contract.
// Replaceable in tests.
var runStep = launchStep

func launchStep(o runOpts) (stepRun, error) {
	t, runner := o.t, o.runner
	s := t.step()
	if s.Model == "" || s.Effort == "" || s.Budget == nil || s.Budget.Context == nil || s.Budget.Calls == nil {
		return stepRun{}, fmt.Errorf("workflow.json: step %s lacks model, effort or budget (validate with scripts/validate-workflow.mjs)", s.ID)
	}
	rp := t.cfg.Profiles[t.profile].Resolver
	runner = resolveRunner(rp, runner)
	model, err := modelFor(rp, runner, s.Model)
	if err != nil {
		return stepRun{}, err
	}

	schema := ""
	switch runner {
	case "claude", "antigravity":
		if schema, err = contractSchema(); err != nil {
			return stepRun{}, err
		}
	case "codex":
		schema = codexSchemaPath()
		if _, err := os.Stat(schema); err != nil {
			return stepRun{}, fmt.Errorf("codex contract schema: %w", err)
		}
	}

	pointer := pointerPath(t.cfg)
	if !o.dry {
		if _, err := os.Stat(pointer); err != nil {
			return stepRun{}, fmt.Errorf("no active run in this session: run journal start --ticket %s first", t.ticket)
		}
	}

	if !o.dry {
		if lines := preflight(t, o.profile); len(lines) > 0 {
			detail := strings.Join(strings.Fields(lines[0]), " ")
			note := emit("emit", "block", "--step", s.ID, "--data", mustJSON(map[string]any{
				"cause": "environment", "detail": "preflight step " + s.ID + ": " + detail}))
			if len(lines) > maxPreflight {
				lines = lines[:maxPreflight]
			}
			msg := fmt.Sprintf("step %s\nstatus: blocked\ncause: preflight failed\n%s", t.key(), strings.Join(lines, "\n"))
			if note != nil {
				msg += "\njournal: " + note.Error()
			}
			all := strings.Split(msg, "\n")
			return stepRun{status: "blocked", head: all[0], brief: all[1:], lines: all, code: 1}, nil
		}
	}

	runDir := runsPath(t)
	if err := os.MkdirAll(runDir, 0o777); err != nil {
		return stepRun{}, err
	}
	prior, _ := filepath.Glob(filepath.Join(runDir, t.key()+".[0-9]*.prompt.md"))
	attempt := len(prior) + 1
	base := filepath.Join(runDir, fmt.Sprintf("%s.%d", t.key(), attempt))
	promptFile, stateFile := base+".prompt.md", base+".state.json"
	if o.dry {
		promptFile = filepath.Join(runDir, t.key()+".dry-run.prompt.md") // not an attempt
	}

	if !o.dry {
		if err := copyToHistory(t.contract, t.key()); err != nil {
			return stepRun{}, err
		}
	}
	prompt, err := buildPromptLoop(t, s, o.extra, runner, o.loop)
	if err != nil {
		return stepRun{}, err
	}
	if err := os.WriteFile(promptFile, []byte(prompt), 0o666); err != nil {
		return stepRun{}, err
	}

	name, cargs := runnerCommand(runner, model, s.Effort, t.ticketD, t.cwd, schema, finalPath(base), promptFile)
	added := []string{
		fmt.Sprintf("REARGENTICS_STEP_BUDGET=%d,%d", *s.Budget.Context, *s.Budget.Calls),
		"REARGENTICS_STEP_STATE=" + stateFile,
		"REARGENTICS_STEP_CONTRACT=" + t.contract,
		"JOURNAL_POINTER=" + pointer,
	}
	if runner == "codex" {
		added = append(added, codexGitEnv...)
	}
	if o.dry {
		return stepRun{status: "dry", lines: []string{
			fmt.Sprintf("command: %s %s", name, strings.Join(cargs, " ")),
			fmt.Sprintf("env: %s", strings.Join(added, " ")),
			fmt.Sprintf("prompt: %s", promptFile)}}, nil
	}

	var notes []string
	note := func(err error) {
		if err != nil {
			notes = append(notes, err.Error())
		}
	}
	note(emit("emit", "step.start", "--step", s.ID, "--data", mustJSON(map[string]any{
		"attempt": attempt, "runner": runner, "model": model, "effort": s.Effort})))
	if o.extra != "" {
		note(emit("emit", "note", "--step", s.ID, "--data", mustJSON(map[string]any{
			"type": "step.context", "attempt": attempt, "text": o.extra})))
	}

	before := ""
	if s.readOnly() {
		before = revisionOf(t.cwd)
	}
	launch := time.Now()
	cause := launchChild(name, cargs, added, t.cwd, prompt, base, o.timeout)
	st := evaluate(t, launch, cause, stateFile, runner, base+".out.jsonl")
	if before != "" {
		if after := revisionOf(t.cwd); after != before {
			st.status, st.cause = "fail", fmt.Sprintf("role %s changed the repo (%s → %s): it only reads", s.role(), before, after)
		}
	}
	// Tells `step log` the attempt is over.
	note(writeAtomic(base+".result.json", []byte(mustJSON(map[string]string{
		"status": st.status, "cause": st.cause, "ended": time.Now().UTC().Format(time.RFC3339)})+"\n")))

	head := fmt.Sprintf("step %s · attempt %d · %s %s %s", t.key(), attempt, runner, model, s.Effort)
	r := stepRun{status: st.status, head: head}
	lines := []string{head, "status: " + st.status}
	r.brief = append(r.brief, "status: "+st.status)
	if st.status == "fail" {
		lines = append(lines, "cause: "+st.cause)
		r.brief = append(r.brief, "cause: "+st.cause)
		note(emit("emit", "note", "--step", s.ID, "--data", mustJSON(map[string]any{"type": "step.fail", "cause": st.cause})))
	} else {
		lines = append(lines, "contract: "+t.contract)
	}
	lines = append(lines, fmt.Sprintf("log: step log --ticket %s --step %s --attempt %d", t.ticket, s.ID, attempt))
	lines = append(lines, usageLine(st.state, *s.Budget.Context))
	ids := make([]string, 0, len(st.gates))
	for id := range st.gates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := st.gates[id]
		if g.Status != "waiting" {
			continue
		}
		l := fmt.Sprintf("gate %s: %s", id, g.Question)
		if len(g.Options) > 0 {
			l += " [" + strings.Join(g.Options, ", ") + "]"
		}
		lines = append(lines, l)
		r.brief = append(r.brief, l)
		if st.status == "waiting" {
			note(emit("emit", "gate.wait", "--step", s.ID, "--data", mustJSON(map[string]any{"gate": id, "question": g.Question})))
		}
	}
	for _, p := range st.pending {
		lines = append(lines, "pending: "+p)
		r.brief = append(r.brief, "pending: "+p)
	}
	if st.status == "done" || st.status == "budget" || st.status == "partial" {
		note(emit("emit", "contract.write", "--step", s.ID, "--file", t.contract))
		end := map[string]any{"status": st.status}
		if st.state != nil && st.state.Calls != nil {
			end["calls"] = *st.state.Calls
		}
		if st.state != nil && st.state.MaxContext != nil {
			end["max_context"] = *st.state.MaxContext
		}
		note(emit("emit", "step.end", "--step", s.ID, "--data", mustJSON(end)))
	}
	for _, n := range notes {
		lines = append(lines, "journal: "+n)
	}
	if len(lines) > maxLines {
		lines = append(lines[:maxLines-1], "...")
	}
	r.lines = lines
	if st.status == "fail" {
		r.code = 1
	}
	return r, nil
}

// runsPath is the ticket's run folder: prompts, budget state, raw output and loop logs.
func runsPath(t *target) string {
	return filepath.Join(t.cfg.DataDir(), t.profile, "runs", t.ticket)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// modelFor maps a tier to a model: config override first, then the defaults.
func modelFor(rp config.Resolver, runner, tier string) (string, error) {
	if _, ok := defaultModels[runner]; !ok {
		known := make([]string, 0, len(defaultModels))
		for r := range defaultModels {
			known = append(known, r)
		}
		sort.Strings(known)
		return "", fmt.Errorf("unknown runner %q (known: %s)", runner, strings.Join(known, ", "))
	}
	if m := rp.Models[runner][tier]; m != "" {
		return m, nil
	}
	if m := defaultModels[runner][tier]; m != "" {
		return m, nil
	}
	return "", fmt.Errorf("unknown model tier %q (fast, balanced or frontier)", tier)
}

// codexGitEnv trusts every repo for git inside codex's sandbox, whose user is
// not the owner of the product worktrees: without it git refuses them as
// "dubious ownership". It goes by environment so the user's global git config
// is left alone.
var codexGitEnv = []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}

// runnerCommand builds the worker command. schema is the literal contract
// schema for claude and the envelope schema file for codex, which writes its
// final answer to final. agy does not read the prompt from stdin, so it gets
// a one-line pointer to promptFile.
func runnerCommand(runner, model, effort, ticketDir, cwd, schema, final, promptFile string) (string, []string) {
	if runner == "antigravity" {
		return "agy", []string{"--model", model, "--effort", effort, "--dangerously-skip-permissions",
			"--add-dir", ticketDir, "--output-format", "json", "--json-schema", schema,
			"-p=Read " + filepath.ToSlash(promptFile) + " and follow it: it is your whole task."}
	}
	if runner == "codex" {
		return "codex", []string{"exec", "-m", model, "-c", `model_reasoning_effort="` + effort + `"`,
			"--sandbox", "workspace-write", "--add-dir", ticketDir, "--skip-git-repo-check", "--json",
			"--output-schema", schema, "-o", final, "-C", cwd, "-"}
	}
	return "claude", []string{"-p", "--model", model, "--effort", effort,
		"--permission-mode", "bypassPermissions", "--add-dir", ticketDir, "--output-format", "json", "--json-schema", schema}
}

// contractSchema is the base contract schema as literal text for
// `claude --json-schema`: minified, and without $schema, which the CLI
// rejects ("no schema with key or ref").
func contractSchema() (string, error) {
	p := filepath.Join(filepath.Dir(binDir()), "schemas", "resolver", "contract.schema.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("contract schema: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("contract schema %s: %w", p, err)
	}
	delete(doc, "$schema")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// pointerPath is the coordinator's journal pointer, by the same rule as
// cmd/journal.
func pointerPath(c *config.Config) string {
	if p := os.Getenv("JOURNAL_POINTER"); p != "" {
		return p
	}
	home := os.Getenv("JOURNAL_HOME")
	if home == "" {
		home = filepath.Join(c.StateDir(), "journal")
	}
	session := ""
	for _, k := range []string{"CODEX_THREAD_ID", "ANTIGRAVITY_CONVERSATION_ID", "CLAUDE_CODE_SESSION_ID"} {
		if session = os.Getenv(k); session != "" {
			break
		}
	}
	return filepath.Join(home, "active", session+".json")
}

// copyToHistory copies (never moves) an existing contract to
// resolver/history/<key>.<k>.json, k the next free integer.
func copyToHistory(contractPath, key string) error {
	b, err := os.ReadFile(contractPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(filepath.Dir(contractPath), "history")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	for k := 1; ; k++ {
		p := filepath.Join(dir, fmt.Sprintf("%s.%d.json", key, k))
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return os.WriteFile(p, b, 0o666)
		}
	}
}

func readOpt(p string) (string, bool) {
	b, err := os.ReadFile(p)
	return string(b), err == nil
}

func fenced(b string) string { return "```json\n" + strings.TrimSpace(b) + "\n```\n" }

// buildPrompt composes the worker prompt: header, brief, contract extensions,
// step note, this step's contract, the coordinator's new context, the previous
// contract, the others by path.
func buildPrompt(t *target, s stepDef, extra, runner string) (string, error) {
	return buildPromptLoop(t, s, extra, runner, nil)
}

// buildPromptLoop is buildPrompt for a step a loop drives: the Loop section
// takes the place of the coordinator's context, and from iteration 2 the
// step's own contract goes by path only.
func buildPromptLoop(t *target, s stepDef, extra, runner string, lp *loopPrompt) (string, error) {
	var sb strings.Builder
	abs, _ := filepath.Abs(t.contract)
	header := strings.NewReplacer(
		"{{deliver}}", strings.ReplaceAll(deliver[runner], "{{contract}}", filepath.ToSlash(abs)), "{{id}}", s.ID, "{{name}}", s.Name, "{{ticket}}", t.ticket,
		"{{contract}}", filepath.ToSlash(abs),
		"{{journal}}", filepath.ToSlash(filepath.Join(binDir(), "journal.exe")),
		"{{context}}", strconv.Itoa(*s.Budget.Context), "{{calls}}", strconv.Itoa(*s.Budget.Calls),
	).Replace(workerHeader)
	sb.WriteString("## Worker\n\n" + header + "\n\n")
	if s.readOnly() {
		sb.WriteString("## Role\n\nYou are the " + s.role() + ": you read the repo under your cwd and never change it. Run tests and builds if the step needs them, but do not edit, create or delete tracked files, commit, stash or check out. The launcher compares the repo before and after and fails the step if it changed. A fix you find goes into the contract, not into the code.\n\n")
	}
	if schema, ok := readOpt(filepath.Join(filepath.Dir(binDir()), "schemas", "resolver", "contract.schema.json")); ok {
		sb.WriteString("## Base contract schema\n\nThe launcher validates the contract against it.\n\n" + fenced(schema) + "\n")
	}
	for _, f := range []struct{ title, path string }{
		{"Brief", filepath.Join(t.workflow, "brief.md")},
		{"Contract extensions", filepath.Join(t.workflow, "contract.md")},
		{"Step note", filepath.Join(t.workflow, "steps", t.key()+".md")},
	} {
		body, ok := readOpt(f.path)
		if !ok {
			return "", fmt.Errorf("missing %s", f.path)
		}
		sb.WriteString("## " + f.title + "\n\n" + strings.TrimRight(body, "\r\n") + "\n\n")
	}
	if body, ok := readOpt(t.contract); ok {
		if lp != nil && lp.pathOnly {
			sb.WriteString("## This step's contract\n\n" + filepath.ToSlash(abs) + "\n\nRead it only if you need it.\n\n")
		} else {
			sb.WriteString("## This step's contract\n\n" + fenced(body) + "\n")
		}
	}
	if lp != nil {
		sb.WriteString("## Loop\n\n" + lp.section + "\n\n")
	}
	// A rerun otherwise only revisits the repo: what the user brought after the
	// contract was written (decisions, evidence, files in the ticket folder)
	// reaches the worker only through here.
	if extra != "" && lp == nil {
		sb.WriteString("## New context from the coordinator\n\nThe user brought this after this step's contract was written. It overrides the contract where they disagree: read the files it names, incorporate it into the contract (evidence, artifact, pending) and drop the pending items it resolves. Do not end the step without reflecting it.\n\n" + extra + "\n\n")
	}
	prev := ""
	for _, s2 := range t.steps[:t.idx] {
		p := filepath.Join(t.ticketD, "resolver", s2.ID+"-"+s2.Slug+".json")
		if _, err := os.Stat(p); err == nil {
			prev = p
		}
	}
	if prev != "" {
		body, _ := readOpt(prev)
		sb.WriteString("## Previous contract\n\n" + filepath.ToSlash(prev) + "\n\n" + fenced(body) + "\n")
	}
	all, _ := filepath.Glob(filepath.Join(t.ticketD, "resolver", "*.json"))
	var others []string
	for _, p := range all {
		if p != t.contract && p != prev {
			others = append(others, "- "+filepath.ToSlash(p))
		}
	}
	if len(others) > 0 {
		sort.Strings(others)
		sb.WriteString("## Other contracts\n\nRead one only if the step note requires it.\n\n" + strings.Join(others, "\n") + "\n")
	}
	return sb.String(), nil
}

// launchChild runs the worker with the prompt on stdin and returns a cause if
// it could not run or timed out. Only that child is killed on timeout.
func launchChild(name string, args, env []string, cwd, prompt, base string, timeout time.Duration) string {
	outF, err := os.Create(base + ".out.jsonl")
	if err != nil {
		return err.Error()
	}
	defer outF.Close()
	errF, err := os.Create(base + ".err.txt")
	if err != nil {
		return err.Error()
	}
	defer errF.Close()
	cmd := newCommand(name, args...)
	cmd.Dir = cwd
	cmd.Env = append(childEnv(cmd.Environ()), env...)
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout, cmd.Stderr = outF, errF
	if err := cmd.Start(); err != nil {
		return "cannot launch " + name + ": " + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		return ""
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return "timeout after " + timeout.String()
	}
}

// childEnv drops the coordinator's Bun inspector variables: a worker that
// inherits them tries to bind the same port and dies with EADDRINUSE.
func childEnv(env []string) []string {
	var kept []string
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), "BUN_INSPECT") {
			kept = append(kept, kv)
		}
	}
	return kept
}

type result struct {
	status  string
	cause   string
	gates   map[string]gate
	pending []string
	state   *state
}

// evaluate decides the status from the contract and the budget state file.
// cause is non-empty when the child did not run to its end.
func evaluate(t *target, launch time.Time, cause, stateFile, runner, outFile string) result {
	r := result{}
	if b, err := os.ReadFile(stateFile); err == nil {
		var s state
		if json.Unmarshal(b, &s) == nil {
			r.state = &s
		}
	}
	fail := func(c string) result {
		r.status, r.cause = "fail", c
		return r
	}
	if cause != "" {
		return fail(cause)
	}
	missing := "no contract written"
	if runner == "codex" {
		missing = "no structured output and no contract written"
		if b, err := os.ReadFile(finalPath(strings.TrimSuffix(outFile, ".out.jsonl"))); err == nil && len(bytes.TrimSpace(b)) > 0 {
			out, err := envelopeToContract(b)
			if err != nil {
				return fail("invalid structured output: " + err.Error())
			}
			if err := os.MkdirAll(filepath.Dir(t.contract), 0o777); err != nil {
				return fail(err.Error())
			}
			if err := writeAtomic(t.contract, out); err != nil {
				return fail(err.Error())
			}
		}
	}
	if runner == "claude" || runner == "antigravity" {
		missing = "no structured output and no contract written"
		if so := structuredOutput(outFile); so != nil {
			var buf bytes.Buffer
			if err := json.Indent(&buf, so, "", "  "); err != nil {
				return fail("invalid structured output: " + err.Error())
			}
			buf.WriteByte('\n')
			if err := os.MkdirAll(filepath.Dir(t.contract), 0o777); err != nil {
				return fail(err.Error())
			}
			if err := writeAtomic(t.contract, buf.Bytes()); err != nil {
				return fail(err.Error())
			}
		}
	}
	fi, err := os.Stat(t.contract)
	if err != nil || fi.ModTime().Before(launch) {
		return fail(missing)
	}
	b, err := os.ReadFile(t.contract)
	if err != nil {
		return fail(err.Error())
	}
	var c contract
	if err := json.Unmarshal(b, &c); err != nil {
		return fail("invalid JSON: " + err.Error())
	}
	if msg := validate(t); msg != "" {
		return fail(msg)
	}
	r.gates = c.Gates
	for _, p := range c.Pending {
		var s string
		if json.Unmarshal(p, &s) != nil {
			s = string(p)
		}
		r.pending = append(r.pending, s)
	}
	for _, g := range c.Gates {
		if g.Status == "waiting" {
			r.status = "waiting"
			return r
		}
	}
	if r.state != nil && r.state.Exceeded {
		r.status = "budget"
		return r
	}
	if len(r.pending) > 0 {
		r.status = "partial"
		return r
	}
	r.status = "done"
	return r
}

// preflight is replaceable in tests.
var preflight = runPreflight

// runPreflight checks what this one step needs (the viewer's preflight with
// --step) and returns the lines that explain a failure, none if it passes.
func runPreflight(t *target, profile string) []string {
	script := filepath.Join(filepath.Dir(binDir()), "tools", "resolver-view", "src", "cli.js")
	node, err := lookPath("node")
	if err != nil {
		return []string{"preflight unavailable: node not found"}
	}
	if _, err := os.Stat(script); err != nil {
		return []string{"preflight unavailable: script not found (" + script + ")"}
	}
	args := []string{script, "preflight", t.ticket, "--step", t.step().ID}
	if profile != "" {
		args = append(args, "--profile", profile)
	}
	var buf bytes.Buffer
	cmd := exec.Command(node, args...)
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err = cmd.Run()
	if err == nil {
		return nil
	}
	var all, missing []string
	for _, l := range strings.Split(buf.String(), "\n") {
		if l = strings.TrimRight(l, "\r "); strings.TrimSpace(l) == "" {
			continue
		}
		all = append(all, l)
		if missingRow.MatchString(l) {
			missing = append(missing, l)
		}
	}
	if len(missing) > 0 {
		return missing
	}
	if len(all) == 0 {
		return []string{"preflight failed: " + err.Error()}
	}
	return all
}

// missingRow matches a blocking row of the preflight table.
var missingRow = regexp.MustCompile(`\s{2,}missing\s`)

// structuredOutput returns the `structured_output` of the last JSON object in
// the child's stdout (`claude --output-format json`), nil if there is none.
func structuredOutput(outFile string) json.RawMessage {
	b, err := os.ReadFile(outFile)
	if err != nil {
		return nil
	}
	whole := bytes.TrimSpace(b)
	cands := [][]byte{whole}
	lines := bytes.Split(whole, []byte{10})
	for i := len(lines) - 1; i >= 0; i-- {
		cands = append(cands, bytes.TrimSpace(lines[i]))
	}
	for _, c := range cands {
		var o struct {
			SO json.RawMessage `json:"structured_output"`
		}
		if json.Unmarshal(c, &o) != nil {
			continue
		}
		if len(o.SO) == 0 || string(o.SO) == "null" {
			return nil
		}
		return o.SO
	}
	return nil
}

// validate is replaceable in tests.
var validate = validateContract

// validateContract runs the package validator on the contract; "" if it
// passes. A validator that cannot run is a failure: an unchecked contract
// must not pass.
func validateContract(t *target) string {
	script := filepath.Join(filepath.Dir(binDir()), "scripts", "validate-workflow.mjs")
	node, err := lookPath("node")
	if err != nil {
		return "validator unavailable: node not found"
	}
	if _, err := os.Stat(script); err != nil {
		return "validator unavailable: script not found (" + script + ")"
	}
	var buf bytes.Buffer
	cmd := exec.Command(node, script, t.workflow, t.contract)
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if cmd.Run() == nil {
		return ""
	}
	var errs []string
	for _, l := range strings.Split(buf.String(), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "INVALID") {
			continue
		}
		if errs = append(errs, l); len(errs) == 3 {
			break
		}
	}
	if len(errs) == 0 {
		errs = []string{"validator failed"}
	}
	return strings.Join(errs, "; ")
}

func usageLine(s *state, ctx int) string {
	if s == nil || s.Calls == nil {
		return "usage: unknown"
	}
	l := fmt.Sprintf("usage: %d calls", *s.Calls)
	if s.MaxContext != nil {
		l += fmt.Sprintf(" · max context %s of %s", kilo(*s.MaxContext), kilo(ctx))
	}
	return l
}

func kilo(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}

func cmdAnswer(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	profile := fs.String("profile", "", "")
	ticket := fs.String("ticket", "", "")
	stepID := fs.String("step", "", "")
	gateID := fs.String("gate", "", "")
	value := fs.String("value", "", "")
	if err := fs.Parse(args); err != nil {
		return errors.New(usage)
	}
	if *gateID == "" {
		return errors.New("--gate is required")
	}
	t, err := resolve(*profile, *ticket, *stepID, "")
	if err != nil {
		return err
	}
	b, err := os.ReadFile(t.contract)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("%s: %w", t.contract, err)
	}
	gates, _ := doc["gates"].(map[string]any)
	g, _ := gates[*gateID].(map[string]any)
	if g == nil || g["status"] != "waiting" {
		return fmt.Errorf("gate %s of step %s is not waiting", *gateID, t.key())
	}
	if err := copyToHistory(t.contract, t.key()); err != nil {
		return err
	}
	ans := map[string]any{"status": "answered", "value": *value, "origin": "user"}
	if q, ok := g["question"]; ok {
		ans["question"] = q
	}
	gates[*gateID] = ans
	nb, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(t.contract, append(nb, '\n')); err != nil {
		return err
	}
	msg := fmt.Sprintf("answered gate %s of step %s", *gateID, t.key())
	var fails []string
	for _, a := range [][]string{
		{"emit", "gate.answer", "--step", t.step().ID, "--data", mustJSON(map[string]any{"gate": *gateID, "value": *value})},
		{"emit", "contract.write", "--step", t.step().ID, "--file", t.contract},
	} {
		if err := emit(a...); err != nil {
			fails = append(fails, err.Error())
		}
	}
	if len(fails) > 0 {
		msg += " (journal: " + strings.Join(fails, "; ") + ")"
	}
	fmt.Fprintln(out, msg)
	return nil
}

// writeAtomic writes through a temp file in the same folder and renames it.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
