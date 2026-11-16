// Command journal records the state of a /resolver run in
// <ticket folder>/journal.jsonl: one line per event, append-only. The state
// (current step, agents, tokens, waits) is computed by the reader (flow, --status).
//
// Two writers:
//
//   - The skill, through the CLI: start, emit and end. It is the only one that
//     knows which step it is in, which gate it waits on and which action is
//     left pending.
//   - The agent's hooks: in Claude Code SubagentStart, SubagentStop,
//     PostToolUseFailure and SessionEnd; in Codex the same, with PostToolUse
//     instead of PostToolUseFailure; in Antigravity, through agy-hook
//     (bin/agy-hook), which translates its events to these. All with
//     `journal hook`. This way the agent log does not depend on the model
//     remembering.
//
// They are tied together by a per-session pointer, active/<session_id>.json
// next to the executable, which `start` creates. A hook without a pointer
// writes nothing: sessions that do not run the resolver pay no more than a stat.
//
// Like the time-tracking logger, `hook` prints nothing, swallows any error and
// exits 0. The CLI, instead, fails with a message and a non-zero code: the
// skill has to find out.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../journal.exe .
package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/hookerr"
	"regexp"
	"slices"
	"strings"
	"time"
)

const maxText = 300

// eventTypes is the closed catalog. Types not listed here are rejected so a
// typo in the skill does not become a new type nobody reads.
var eventTypes = []string{
	"run.start", "run.resume", "run.end", "session.end",
	"step.start", "step.end", "step.reopen",
	"agent.start", "agent.stop", "tool.error",
	"gate.wait", "gate.answer",
	"action.pending", "action.ok", "action.done", "action.discard",
	"contract.write", "checkpoint", "block", "unblock", "note",
}

// cliTypes are the ones the skill can emit with `emit`; the rest are written
// by start, end or the hooks.
var cliTypes = []string{
	"step.start", "step.end", "step.reopen",
	"gate.wait", "gate.answer",
	"action.pending", "action.ok", "action.done", "action.discard",
	"contract.write", "checkpoint", "block", "unblock", "note",
}

type Event struct {
	TS      string          `json:"ts"`
	Run     string          `json:"run"`
	Ticket  string          `json:"ticket"`
	Session string          `json:"session"`
	Type    string          `json:"type"`
	Step    string          `json:"step,omitempty"`
	Agent   string          `json:"agent,omitempty"`
	Source  string          `json:"source"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Pointer is the active run of a session. Dir (the ticket folder) is relative
// to <vault>/<profile main> when it is inside; Journal is the old format, with
// the absolute path of the journal, and is still read.
type Pointer struct {
	Run     string `json:"run"`
	Ticket  string `json:"ticket"`
	Profile string `json:"profile,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Journal string `json:"journal,omitempty"`
	Step    string `json:"step,omitempty"`
}

type env struct {
	home    string // active/ folder
	data    string // data folder: diagnostics go there
	cfg     *config.Config
	session string
	pointer string // JOURNAL_POINTER: the run of the coordinator, for a step worker
	now     func() time.Time
	stdin   io.Reader
	stdout  io.Writer
}

func main() {
	e, err := defaultEnv()
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		func() {
			defer func() {
				if r := recover(); r != nil { // deliberate silence
					hookerr.Record("journal", fmt.Errorf("panic: %v", r))
				}
			}()
			if err != nil {
				hookerr.Record("journal", err)
				return
			}
			if herr := hook(e); herr != nil {
				hookerr.Record("journal", herr)
			}
		}()
		os.Exit(0)
	}
	if err == nil {
		err = cli(e, os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "journal:", err)
		os.Exit(1)
	}
}

func defaultEnv() (env, error) {
	home := os.Getenv("JOURNAL_HOME")
	c, err := config.Load()
	if err != nil && home == "" {
		return env{}, err
	}
	data := ""
	if c != nil {
		data = c.DataDir()
		if home == "" {
			home = filepath.Join(c.StateDir(), "journal")
		}
	}
	return env{
		home:    home,
		data:    data,
		cfg:     c,
		session: sessionFromEnv(),
		pointer: os.Getenv("JOURNAL_POINTER"),
		now:     time.Now,
		stdin:   os.Stdin,
		stdout:  os.Stdout,
	}, nil
}

// sessionFromEnv returns the session id of the agent running the command.
// Claude goes last: a Codex or Antigravity launched from Claude inherits
// CLAUDE_CODE_SESSION_ID from the parent, but its own variable is always its own.
func sessionFromEnv() string {
	for _, k := range []string{"CODEX_THREAD_ID", "ANTIGRAVITY_CONVERSATION_ID", "CLAUDE_CODE_SESSION_ID"} {
		if s := os.Getenv(k); s != "" {
			return s
		}
	}
	return ""
}

var errStepWorker = errors.New("inside a step worker the run belongs to the coordinator: start, end and detach are not allowed")

const usage = `usage:
  journal start --ticket ABC-123 [--profile P] [--dir <ticket folder>] [--data JSON]
  journal emit <type> [--step NN] [--data JSON] [--file <contract>]
  journal end [--data JSON]
  journal detach
  journal hook            (from settings.json; reads the payload from stdin)

types for emit: ` + "step.start step.end step.reopen gate.wait gate.answer action.pending action.ok action.done action.discard contract.write checkpoint block unblock note"

func cli(e env, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if e.session == "" {
		return errors.New("missing CODEX_THREAD_ID, ANTIGRAVITY_CONVERSATION_ID or CLAUDE_CODE_SESSION_ID: run the command from the agent session")
	}
	if e.pointer != "" && (args[0] == "start" || args[0] == "end" || args[0] == "detach") {
		return errStepWorker
	}
	switch args[0] {
	case "start":
		return cmdStart(e, args[1:])
	case "emit":
		return cmdEmit(e, args[1:])
	case "end":
		return cmdEnd(e, args[1:])
	case "detach":
		return os.Remove(pointerPath(e))
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

// startProfile resolves the profile of `start`: --profile or, failing that,
// the cwd's. Empty if neither resolves (with --dir the run still starts).
func startProfile(e env, flagValue string) (string, error) {
	if flagValue != "" {
		if e.cfg == nil {
			return "", errors.New("--profile needs the reargentics config")
		}
		if _, ok := e.cfg.Profiles[flagValue]; !ok {
			return "", fmt.Errorf("unknown profile: %q", flagValue)
		}
		return flagValue, nil
	}
	if e.cfg == nil {
		return "", nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil
	}
	id, _ := e.cfg.ProfileForCwd(cwd)
	return id, nil
}

// vaultRoot is the profile's <vault>/<main>, or "" if it cannot be resolved.
func vaultRoot(e env, profile string) string {
	if e.cfg == nil || profile == "" {
		return ""
	}
	return e.cfg.VaultDir(profile, "")
}

// relTo returns abs relative to root (with /) if it is inside; otherwise abs.
func relTo(root, abs string) string {
	if root == "" {
		return abs
	}
	r, err := filepath.Rel(root, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return abs
	}
	return filepath.ToSlash(r)
}

// absUnder resolves a stored path: absolute ones (old format or --dir outside
// the vault) stay as they are; relative ones hang from base.
func absUnder(base, p string) string {
	if p == "" || filepath.IsAbs(p) || base == "" {
		return p
	}
	return filepath.Join(base, filepath.FromSlash(p))
}

// ticketDir is the run's ticket folder.
func ticketDir(e env, p Pointer) (string, error) {
	if p.Dir == "" {
		return filepath.Dir(p.Journal), nil
	}
	if !filepath.IsAbs(p.Dir) && vaultRoot(e, p.Profile) == "" {
		return "", fmt.Errorf("cannot resolve %q: missing config for profile %q", p.Dir, p.Profile)
	}
	return absUnder(vaultRoot(e, p.Profile), p.Dir), nil
}

// cmdStart opens or resumes the ticket's run. A run is the whole resolution of
// the ticket, which spans sessions: if the journal already has events, its run
// id is reused and run.resume is recorded.
func cmdStart(e env, args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	ticket := fs.String("ticket", "", "")
	dir := fs.String("dir", "", "")
	profile := fs.String("profile", "", "")
	data := fs.String("data", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key := strings.ToUpper(strings.TrimSpace(*ticket))
	if !ticketKey.MatchString(key) {
		return fmt.Errorf("invalid ticket: %q", *ticket)
	}
	prof, err := startProfile(e, *profile)
	if err != nil {
		return err
	}
	if *dir == "" {
		if prof == "" {
			return errors.New("could not resolve the profile: pass --profile, run from a repo of an active profile or give --dir")
		}
		*dir = filepath.Join(e.cfg.VaultDir(prof, "backlog"), key, "resolver")
	}
	raw, err := dataArg(*data)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o777); err != nil {
		return err
	}
	journal := filepath.Join(abs, "journal.jsonl")
	p := Pointer{Ticket: key, Profile: prof, Dir: relTo(vaultRoot(e, prof), abs)}
	typ := "run.start"
	if last, ok := lastEvent(journal); ok {
		if last.Ticket != key {
			return fmt.Errorf("%s belongs to ticket %s, not %s", journal, last.Ticket, key)
		}
		p.Run, typ = last.Run, "run.resume"
	} else {
		p.Run = newID()
	}
	if err := writePointer(e, p); err != nil {
		return err
	}
	if err := appendEvent(e, p, Event{Type: typ, Source: "cli", Data: raw}); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "%s %s %s\n", typ, key, p.Run)
	return nil
}

func cmdEmit(e env, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("missing event type\n" + usage)
	}
	typ := args[0]
	if !slices.Contains(cliTypes, typ) {
		return fmt.Errorf("type %q is not emitted by CLI\n%s", typ, usage)
	}
	fs := flag.NewFlagSet("emit", flag.ContinueOnError)
	step := fs.String("step", "", "")
	data := fs.String("data", "", "")
	file := fs.String("file", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	p, err := readPointer(e)
	if err != nil {
		return err
	}
	raw, err := dataArg(*data)
	if err != nil {
		return err
	}
	if typ == "contract.write" {
		if *file == "" {
			return errors.New("contract.write needs --file with the written contract")
		}
		dir, derr := ticketDir(e, p)
		if derr != nil {
			return derr
		}
		if raw, err = withHash(raw, *file, dir); err != nil {
			return err
		}
	}
	s := *step
	if s == "" {
		s = p.Step
	}
	if strings.HasPrefix(typ, "step.") && s == "" {
		return fmt.Errorf("%s needs --step", typ)
	}
	// The pointer's step is the one inherited by the agents the hooks launch.
	prev := p.Step
	switch typ {
	case "step.start", "step.reopen":
		p.Step = s
	case "step.end":
		p.Step = ""
	}
	if p.Step != prev {
		if err := writePointer(e, p); err != nil {
			return err
		}
	}
	return appendEvent(e, p, Event{Type: typ, Step: s, Source: "cli", Data: raw})
}

func cmdEnd(e env, args []string) error {
	fs := flag.NewFlagSet("end", flag.ContinueOnError)
	data := fs.String("data", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, err := readPointer(e)
	if err != nil {
		return err
	}
	raw, err := dataArg(*data)
	if err != nil {
		return err
	}
	if err := appendEvent(e, p, Event{Type: "run.end", Source: "cli", Data: raw}); err != nil {
		return err
	}
	return os.Remove(pointerPath(e))
}

// hookInput are the fields we use from the Claude Code and Codex payloads,
// which use the same names.
type hookInput struct {
	Event           string `json:"hook_event_name"`
	Session         string `json:"session_id"`
	Transcript      string `json:"transcript_path"`
	ToolUseID       string `json:"tool_use_id"`
	AgentID         string `json:"agent_id"`
	AgentType       string `json:"agent_type"`
	AgentTranscript string `json:"agent_transcript_path"`
	LastMessage     string `json:"last_assistant_message"`
	ToolName        string `json:"tool_name"`
	Error           string `json:"error"`
	IsInterrupt     bool   `json:"is_interrupt"`
	DurationMs      *int64 `json:"duration_ms"`
}

func hook(e env) error {
	body, err := io.ReadAll(e.stdin)
	if err != nil {
		return err
	}
	var in hookInput
	if err := json.Unmarshal(body, &in); err != nil {
		return err
	}
	if in.Session != "" {
		e.session = in.Session
	}
	p, err := readPointer(e)
	if err != nil {
		return nil // the session is not running the resolver
	}
	ev := Event{Agent: in.AgentID, Step: p.Step, Source: "hook"}
	switch in.Event {
	case "SubagentStart":
		if in.AgentType == "" {
			return nil
		}
		ev.Type = "agent.start"
		ev.Data = mustJSON(map[string]any{"agent_type": in.AgentType})
	case "SubagentStop":
		// Claude Code also fires SubagentStop for internal agents
		// (prompt suggestions, /btw), with an empty agent_type.
		if in.AgentType == "" {
			return nil
		}
		ev.Type = "agent.stop"
		d := map[string]any{"agent_type": in.AgentType, "last_message": clip(in.LastMessage)}
		if s, err := summarize(expandHome(in.AgentTranscript)); err == nil {
			d["model"], d["tokens"], d["tool_calls"] = s.Model, s.Tokens, s.ToolCalls
		}
		ev.Data = mustJSON(d)
	case "PostToolUseFailure":
		ev.Type = "tool.error"
		d := map[string]any{
			"tool":        in.ToolName,
			"fingerprint": fingerprint(in.ToolName, in.Error),
			"error":       clip(errorHead(in.Error)),
			"interrupt":   in.IsInterrupt,
		}
		if in.DurationMs != nil {
			d["duration_ms"] = *in.DurationMs
		}
		ev.Data = mustJSON(d)
	case "PostToolUse":
		// Codex has no PostToolUseFailure and its tool_response is text without
		// an exit code: the real result is in the rollout, with the same id.
		// Claude does not register this hook for journal.
		failed, msg := codexToolFailure(expandHome(in.Transcript), in.ToolUseID)
		if !failed {
			return nil
		}
		ev.Type = "tool.error"
		ev.Data = mustJSON(map[string]any{
			"tool":        in.ToolName,
			"fingerprint": fingerprint(in.ToolName, msg),
			"error":       clip(errorHead(msg)),
			"interrupt":   false,
		})
	case "SessionEnd":
		ev.Type = "session.end"
		if err := appendEvent(e, p, ev); err != nil {
			return err
		}
		if e.pointer != "" {
			return nil // the pointer is the coordinator's
		}
		return os.Remove(pointerPath(e)) // the run goes on; the session does not
	default:
		return nil
	}
	return appendEvent(e, p, ev)
}

type Tokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type summary struct {
	Model     string
	Tokens    Tokens
	ToolCalls int
}

// summarize adds up the usage of a subagent's transcript. A single response
// takes several lines (one per block) that repeat message.id and usage: it is
// counted once per id, with the last usage seen.
func summarize(path string) (summary, error) {
	if isCodexRollout(path) {
		return summarizeCodex(path)
	}
	var s summary
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	type usage struct {
		Input      int64 `json:"input_tokens"`
		Output     int64 `json:"output_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
	}
	type line struct {
		Type    string `json:"type"`
		Message struct {
			ID      string          `json:"id"`
			Model   string          `json:"model"`
			Usage   *usage          `json:"usage"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	byID := map[string]usage{}
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			var l line
			if json.Unmarshal(b, &l) == nil && l.Type == "assistant" {
				if l.Message.Model != "" && !strings.HasPrefix(l.Message.Model, "<") {
					s.Model = l.Message.Model
				}
				if l.Message.Usage != nil && l.Message.ID != "" {
					byID[l.Message.ID] = *l.Message.Usage
				}
				var blocks []struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(l.Message.Content, &blocks) == nil {
					for _, bl := range blocks {
						if bl.Type == "tool_use" {
							s.ToolCalls++
						}
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return s, err
		}
	}
	for _, u := range byID {
		s.Tokens.Input += u.Input
		s.Tokens.Output += u.Output
		s.Tokens.CacheRead += u.CacheRead
		s.Tokens.CacheWrite += u.CacheWrite
	}
	return s, nil
}

// codexLine is what we use from a Codex rollout line.
type codexLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type  string `json:"type"`
		Model string `json:"model"`
		Info  *struct {
			Total struct {
				Input      int64 `json:"input_tokens"`
				Cached     int64 `json:"cached_input_tokens"`
				CacheWrite int64 `json:"cache_write_input_tokens"`
				Output     int64 `json:"output_tokens"`
			} `json:"total_token_usage"`
		} `json:"info"`
		Item *struct {
			Type     string `json:"type"`
			ID       string `json:"id"`
			Status   string `json:"status"`
			ExitCode *int   `json:"exit_code"`
			Output   string `json:"aggregated_output"`
			Stderr   string `json:"stderr"`
		} `json:"item"`
	} `json:"payload"`
}

// isCodexRollout looks only at the first line: a Codex rollout starts with
// session_meta. That line can weigh tens of KB (it carries the instructions).
func isCodexRollout(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(f, 1<<16).ReadString('\n')
	if err != nil && err != io.EOF {
		return false
	}
	var l codexLine
	return json.Unmarshal([]byte(line), &l) == nil && l.Type == "session_meta"
}

// summarizeCodex takes the last token total of the rollout (Codex keeps it
// cumulative), the model of the last turn_context and counts the tool calls.
func summarizeCodex(path string) (summary, error) {
	var s summary
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			var l codexLine
			if json.Unmarshal(b, &l) == nil {
				switch {
				case l.Type == "turn_context" && l.Payload.Model != "":
					s.Model = l.Payload.Model
				case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
					t := l.Payload.Info.Total
					s.Tokens = Tokens{Input: t.Input - t.Cached, Output: t.Output, CacheRead: t.Cached, CacheWrite: t.CacheWrite}
				case l.Type == "event_msg" && l.Payload.Type == "item_completed" && l.Payload.Item != nil:
					switch l.Payload.Item.Type {
					case "UserMessage", "AgentMessage", "Reasoning", "SubAgentActivity":
					default:
						s.ToolCalls++
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

// codexToolFailure looks for the item with that id in the tail of the rollout
// (Codex writes it before firing PostToolUse) and says whether it failed, with
// its output.
func codexToolFailure(path, id string) (bool, string) {
	if path == "" || id == "" {
		return false, ""
	}
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	const tail = 1 << 20
	st, err := f.Stat()
	if err != nil {
		return false, ""
	}
	off := max(st.Size()-tail, 0)
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return false, ""
	}
	needle := `"id":"` + id + `"`
	lines := strings.Split(string(buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], needle) || !strings.Contains(lines[i], `"item_completed"`) {
			continue
		}
		var l codexLine
		if json.Unmarshal([]byte(lines[i]), &l) != nil || l.Payload.Item == nil || l.Payload.Item.ID != id {
			continue
		}
		it := l.Payload.Item
		failed := it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0)
		msg := it.Output
		if msg == "" {
			msg = it.Stderr
		}
		return failed, msg
	}
	return false, ""
}

var (
	digits    = regexp.MustCompile(`\d+`)
	ticketKey = regexp.MustCompile(`^[A-Z][A-Z0-9]+-\d+$`)
)

// fingerprint groups repeated errors: same tool and same error line, without
// numbers (lines, ports, durations change between attempts).
func fingerprint(tool, msg string) string {
	h := sha256.Sum256([]byte(tool + "\n" + digits.ReplaceAllString(errorHead(msg), "#")))
	return hex.EncodeToString(h[:6])
}

var exitCode = regexp.MustCompile(`^Exit code -?\d+$`)

// errorHead is the first line with content. Bash and PowerShell prepend
// "Exit code N", which is the same for any failure: it is skipped.
func errorHead(msg string) string {
	for _, l := range strings.Split(msg, "\n") {
		if l = strings.TrimSpace(l); l != "" && !exitCode.MatchString(l) {
			return l
		}
	}
	return strings.TrimSpace(msg)
}

func clip(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > maxText {
		return string(r[:maxText]) + "…"
	}
	return string(r)
}

// isDiagnostic says whether the event is machine-level (agents, tools,
// session) and not part of the ticket flow.
func isDiagnostic(typ string) bool {
	return strings.HasPrefix(typ, "agent.") || strings.HasPrefix(typ, "tool.") || strings.HasPrefix(typ, "session.")
}

// eventPath is the file of an event: flow events go to the ticket's journal;
// diagnostics to <data>/<profile>/diagnostics/<run>.jsonl. A run without a
// profile (--dir outside the config) leaves them in the journal.
func eventPath(e env, p Pointer, typ string) (string, error) {
	if isDiagnostic(typ) && p.Profile != "" && e.data != "" && p.Run != "" {
		return filepath.Join(e.data, p.Profile, "diagnostics", p.Run+".jsonl"), nil
	}
	dir, err := ticketDir(e, p)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "journal.jsonl"), nil
}

func appendEvent(e env, p Pointer, ev Event) error {
	ev.TS = e.now().UTC().Format("2006-01-02T15:04:05.000Z")
	ev.Run, ev.Ticket, ev.Session = p.Run, p.Ticket, e.session
	if !slices.Contains(eventTypes, ev.Type) {
		return fmt.Errorf("unknown type %q", ev.Type)
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ev); err != nil {
		return err
	}
	path, err := eventPath(e, p, ev.Type)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	// A single Write per line: with O_APPEND, two parallel hooks do not interleave.
	_, werr := f.WriteString(buf.String())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// readEvents reads the valid lines of a journal; a cut-off line (a writer that
// died halfway) is skipped without invalidating the rest.
func readEvents(path string) []Event {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Event
	for _, l := range strings.Split(string(data), "\n") {
		var ev Event
		if strings.TrimSpace(l) != "" && json.Unmarshal([]byte(l), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out
}

// lastEvent returns the last valid line of the journal, if any.
func lastEvent(path string) (Event, bool) {
	evs := readEvents(path)
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Run != "" {
			return evs[i], true
		}
	}
	return Event{}, false
}

func pointerPath(e env) string {
	if e.pointer != "" {
		return e.pointer
	}
	return filepath.Join(e.home, "active", e.session+".json")
}

func readPointer(e env) (Pointer, error) {
	var p Pointer
	data, err := os.ReadFile(pointerPath(e))
	if errors.Is(err, os.ErrNotExist) {
		return p, errors.New("no active run in this session: `journal start` is missing")
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(data, &p)
}

func writePointer(e env, p Pointer) error {
	path := pointerPath(e)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), e.session+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(mustJSON(p))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return werr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

func dataArg(s string) (json.RawMessage, error) {
	if s == "" {
		return nil, nil
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, fmt.Errorf("--data must be a JSON object: %w", err)
	}
	return mustJSON(v), nil
}

// withHash adds the contract's hash; the file is relative to base (the ticket
// folder) when it is inside.
func withHash(raw json.RawMessage, file, base string) (json.RawMessage, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	v := map[string]any{}
	if raw != nil {
		_ = json.Unmarshal(raw, &v)
	}
	sum := sha256.Sum256(content)
	v["file"], v["sha256"] = relTo(base, abs), hex.EncodeToString(sum[:])
	return mustJSON(v), nil
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~"); ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, rest)
		}
	}
	return p
}

func mustJSON(v any) []byte {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return []byte(strings.TrimSuffix(buf.String(), "\n"))
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
