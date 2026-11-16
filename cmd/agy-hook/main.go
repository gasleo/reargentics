// Command agy-hook adapts Antigravity hooks to the Claude Code and Codex hook
// contract, so that time-tracking, learning and journal work without knowing
// which agent the event comes from.
//
//	agy-hook <Event> [--first] [--if-error] -- <command> [args...]
//
// It reads the Antigravity payload from stdin (camelCase: conversationId,
// transcriptPath, workspacePaths, lastUserInput, toolCall, stepIdx), builds the
// equivalent with the Claude/Codex names (session_id, transcript_path, cwd,
// prompt, tool_name, error, hook_event_name=<Event>), passes it to the command
// on stdin and translates the response to the format Antigravity expects.
//
//   - --first: only on the first invocation of the turn (invocationNum 0).
//     PreInvocation runs before each model call; the user's prompt is a single
//     one per turn.
//   - --if-error: only if the tool failed. Antigravity leaves `error` empty when
//     a command exits with a non-zero code; the code is in the transcript.
//   - PreToolUse: run_command arrives as tool_name Bash (PowerShell on Windows,
//     which is what Antigravity runs there) with tool_input.command; the other
//     tools pass with their name and args. The command exits 2 to block (reason
//     on stderr) and that is answered {"decision":"deny"}; anything else is
//     {"decision":"allow"}. In PreToolUse a {} blocks the tool, so on any error
//     allow is answered.
//
// Like the other local hooks, it never fails toward the agent: it swallows
// errors, always prints valid JSON and exits 0.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../agy-hook.exe .
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reargentics/internal/hookerr"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const timeout = 10 * time.Second

type agyPayload struct {
	ConversationID    string    `json:"conversationId"`
	TranscriptPath    string    `json:"transcriptPath"`
	WorkspacePaths    []string  `json:"workspacePaths"`
	LastUserInput     string    `json:"lastUserInput"`
	ModelName         string    `json:"modelName"`
	InvocationNum     *int      `json:"invocationNum"`
	StepIdx           *int      `json:"stepIdx"`
	Error             string    `json:"error"`
	TerminationReason string    `json:"terminationReason"`
	Cwd               string    `json:"cwd"`
	ToolCall          *toolCall `json:"toolCall"`
}

type toolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

const allowJSON = `{"decision":"allow"}`

// shellTool is the Claude tool name that corresponds to run_command.
var shellTool = func() string {
	if runtime.GOOS == "windows" {
		return "PowerShell"
	}
	return "Bash"
}

type options struct {
	event   string
	first   bool
	ifError bool
	command []string
}

func main() {
	out := "{}"
	defer func() {
		if r := recover(); r != nil {
			hookerr.Record("agy-hook", fmt.Errorf("panic: %v", r))
		}
		os.Stdout.WriteString(out)
		os.Exit(0)
	}()
	args := os.Args[1:]
	background := len(args) > 1 && args[0] == bgFlag
	var raw []byte
	if background {
		// Detached copy: the payload arrives in a temporary file.
		raw, _ = os.ReadFile(args[1])
		os.Remove(args[1])
		args = args[2:]
	} else {
		raw, _ = io.ReadAll(os.Stdin)
	}
	if len(args) > 0 && args[0] == "PreToolUse" {
		out = allowJSON
	}
	opts, ok := parseArgs(args)
	if !ok {
		return
	}
	var p agyPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		hookerr.Record("agy-hook", fmt.Errorf("invalid payload: %w", err))
		trace("invalid payload", raw)
		return
	}
	// Antigravity writes the tool result to the transcript only when the model
	// responds again, and the hook blocks the agent: --if-error is resolved in a
	// detached copy that waits for the transcript without stopping anyone.
	if opts.ifError && !background {
		detach(raw)
		return
	}
	payload, run := translate(opts, p, transcriptStep)
	trace(opts.event+" run="+strconv.FormatBool(run), raw)
	if !run {
		return
	}
	stdout, stderr, code := execute(opts.command, payload)
	if opts.event == "PreToolUse" {
		out = preToolDecision(code, stdout, stderr)
		return
	}
	out = translateOutput(opts.event, stdout)
}

const bgFlag = "--background-payload"

// detach relaunches this same binary with the same arguments and the payload in a
// temporary file, without waiting for it.
func detach(raw []byte) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	f, err := os.CreateTemp("", "agy-hook-*.json")
	if err != nil {
		return
	}
	f.Write(raw)
	f.Close()
	cmd := exec.Command(exe, append([]string{bgFlag, f.Name()}, os.Args[1:]...)...)
	setDetached(cmd)
	if cmd.Start() != nil {
		os.Remove(f.Name())
		return
	}
	cmd.Process.Release()
	trace("detached", raw)
}

// trace leaves a line in debug.log, next to the binary, only if a file named
// "debug" exists right there. It is for diagnosis; in normal use it writes nothing.
func trace(what string, raw []byte) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "debug")); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "debug.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if len(raw) > 600 {
		raw = raw[:600]
	}
	f.WriteString(time.Now().Format(time.RFC3339Nano) + " " + what + " " + string(raw) + "\n")
}

func parseArgs(args []string) (options, bool) {
	var o options
	if len(args) == 0 {
		return o, false
	}
	o.event = args[0]
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--first":
			o.first = true
		case "--if-error":
			o.ifError = true
		case "--":
			o.command = args[i+1:]
			return o, len(o.command) > 0
		}
	}
	return o, false
}

// stepLookup returns (failed, message) of step stepIdx of the transcript.
type stepLookup func(path string, idx int) (bool, string)

// translate builds the Claude/Codex style payload. The second value says whether
// the command must run.
func translate(o options, p agyPayload, lookup stepLookup) ([]byte, bool) {
	if o.first && (p.InvocationNum == nil || *p.InvocationNum != 0) {
		return nil, false
	}
	errMsg := p.Error
	if o.ifError {
		failed := errMsg != ""
		if !failed && p.StepIdx != nil {
			failed, errMsg = lookup(p.TranscriptPath, *p.StepIdx)
		}
		if !failed {
			return nil, false
		}
	}
	var args struct {
		CommandLine string `json:"CommandLine"`
		Cwd         string `json:"Cwd"`
	}
	if p.ToolCall != nil {
		_ = json.Unmarshal(p.ToolCall.Args, &args)
	}
	// Antigravity sends the cwd at the top; run_command may ask for another in Cwd.
	cwd := args.Cwd
	if cwd == "" {
		cwd = p.Cwd
	}
	if cwd == "" && len(p.WorkspacePaths) > 0 {
		cwd = p.WorkspacePaths[0]
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	m := map[string]any{
		"hook_event_name": o.event,
		"session_id":      p.ConversationID,
		"transcript_path": p.TranscriptPath,
		"cwd":             cwd,
		"model":           p.ModelName,
		"agent":           "antigravity",
	}
	if o.event == "UserPromptSubmit" {
		m["prompt"] = stripRequest(p.LastUserInput)
	}
	if p.ToolCall != nil {
		m["tool_name"] = p.ToolCall.Name
		if o.event == "PreToolUse" {
			if p.ToolCall.Name == "run_command" {
				m["tool_name"] = shellTool()
				m["tool_input"] = map[string]any{"command": args.CommandLine}
			} else if len(p.ToolCall.Args) > 0 {
				m["tool_input"] = p.ToolCall.Args
			}
		}
	}
	if errMsg != "" {
		m["error"] = errMsg
	}
	if p.TerminationReason != "" {
		m["reason"] = p.TerminationReason
	}
	b, err := json.Marshal(m)
	return b, err == nil
}

// After </USER_REQUEST> Antigravity adds its own metadata (time, model changes).
var requestTag = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)

func stripRequest(s string) string {
	if m := requestTag.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

var exitCode = regexp.MustCompile(`Command exited with code (-?\d+)`)

// Antigravity fires PostToolUse before writing the step to the transcript (it
// writes it when the model responds again). This runs in the detached copy:
// it waits for the step to appear finished.
var stepWait = 60 * time.Second // a variable so tests can shorten it

const (
	stepPoll  = 200 * time.Millisecond
	stepFinal = "DONE ERROR CANCELED CANCELLED"
)

// transcriptStep looks up the step in the Antigravity transcript. A command that
// exits with a non-zero code ends up with status DONE and the code in the text.
func transcriptStep(path string, idx int) (bool, string) {
	deadline := time.Now().Add(stepWait)
	for {
		found, failed, msg := readStep(path, idx)
		if found || time.Now().After(deadline) {
			trace("step "+strconv.Itoa(idx)+" found="+strconv.FormatBool(found)+" failed="+strconv.FormatBool(failed), []byte(path))
			return failed, msg
		}
		time.Sleep(stepPoll)
	}
}

// readStep says whether the step is already written and finished, and whether it failed.
func readStep(path string, idx int) (found, failed bool, msg string) {
	f, err := os.Open(path)
	if err != nil {
		return false, false, ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		var s struct {
			StepIndex int    `json:"step_index"`
			Status    string `json:"status"`
			Error     string `json:"error"`
			Content   string `json:"content"`
		}
		if json.Unmarshal(sc.Bytes(), &s) != nil || s.StepIndex != idx {
			continue
		}
		if !strings.Contains(stepFinal, s.Status) || s.Status == "" {
			// A command that went to background stays RUNNING and its result arrives
			// later as a message, without PostToolUse: there is nothing to wait for.
			// Any other RUNNING is not finished being written yet.
			if strings.Contains(s.Content, "running as a background task") {
				return true, false, ""
			}
			return false, false, ""
		}
		if s.Status == "ERROR" {
			if s.Error != "" {
				return true, true, s.Error
			}
			return true, true, s.Content
		}
		if m := exitCode.FindStringSubmatch(s.Content); m != nil {
			if n, _ := strconv.Atoi(m[1]); n != 0 {
				return true, true, commandOutput(s.Content)
			}
		}
		return true, false, ""
	}
	return false, false, ""
}

// commandOutput leaves the command output without the timing header.
func commandOutput(content string) string {
	if _, after, ok := strings.Cut(content, "Command output:"); ok {
		return strings.TrimSpace(after)
	}
	return content
}

// execute returns stdout, stderr and the exit code (-1 if it did not get to
// finish: it did not start, timeout).
func execute(command []string, stdin []byte) ([]byte, []byte, int) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	code := -1
	if err := cmd.Run(); err == nil {
		code = 0
	} else if ee, ok := err.(*exec.ExitError); ok && ctx.Err() == nil {
		code = ee.ExitCode()
	}
	return out.Bytes(), errb.Bytes(), code
}

// preToolDecision translates the Claude/Codex blocking contract (exit 2 with the
// reason on stderr, or permissionDecision "deny" in the JSON) to Antigravity's
// decision. Anything else allows.
func preToolDecision(code int, stdout, stderr []byte) string {
	reason := ""
	switch {
	case code == 2:
		reason = strings.TrimSpace(string(stderr))
		if reason == "" {
			reason = "blocked by a PreToolUse hook"
		}
	case code == 0:
		var o struct {
			HookSpecificOutput struct {
				PermissionDecision       string `json:"permissionDecision"`
				PermissionDecisionReason string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if json.Unmarshal(bytes.TrimSpace(stdout), &o) != nil || o.HookSpecificOutput.PermissionDecision != "deny" {
			return allowJSON
		}
		reason = o.HookSpecificOutput.PermissionDecisionReason
	default:
		return allowJSON
	}
	b, err := json.Marshal(map[string]string{"decision": "deny", "reason": reason})
	if err != nil {
		return allowJSON
	}
	return string(b)
}

// translateOutput passes the Claude/Codex additionalContext (what learning hint
// prints) to an injected systemMessage. The rest has no equivalent and is
// answered empty: for Stop, anything other than "continue" lets it finish.
func translateOutput(event string, stdout []byte) string {
	if event != "SessionStart" {
		return "{}"
	}
	trimmed := bytes.TrimSpace(stdout)
	var o struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	ctx := ""
	switch {
	case json.Unmarshal(trimmed, &o) == nil:
		ctx = o.HookSpecificOutput.AdditionalContext
	case len(trimmed) > 0 && trimmed[0] != '{':
		// Claude and Codex take plain SessionStart text as context (nexus
		// inbox-hint prints that way).
		ctx = string(trimmed)
	}
	if ctx == "" {
		return "{}"
	}
	b, err := json.Marshal(map[string]any{
		"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": ctx}}},
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}
