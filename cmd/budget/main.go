// Command budget keeps a step worker inside its budget. The launcher of a
// step sets REARGENTICS_STEP_BUDGET ("<context>,<calls>"), REARGENTICS_STEP_STATE
// (a JSON file) and REARGENTICS_STEP_CONTRACT (the contract the step must
// write); without the budget variable the hook does nothing, so it can sit on
// every session.
//
// After each tool call it reads the transcript and keeps the usage in the
// state file. At 80 % of either limit it tells the model to close the step;
// at 100 % it announces that only the contract (written or returned as the
// structured output) and `journal emit` are still allowed, and from then on PreToolUse denies everything else. Blocking is by
// permissionDecision, never by exit code: exit 2 does not work in Codex on
// Windows. The step ends with its contract written instead of with the
// context cut in the middle of a change.
//
// On any error of its own it prints nothing, records it with hookerr and exits 0.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../budget.exe .
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/hookerr"
	"reargentics/internal/transcript"
	"strconv"
	"strings"
)

type payload struct {
	Event          string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	TranscriptPath string          `json:"transcript_path"`
}

type state struct {
	Calls      int    `json:"calls"`
	Context    int    `json:"context"`
	MaxContext int    `json:"max_context"`
	Transcript string `json:"transcript"`
	Warned     bool   `json:"warned"`
	Exceeded   bool   `json:"exceeded"`
}

func main() {
	defer func() {
		if r := recover(); r != nil {
			hookerr.Record("budget", fmt.Errorf("panic: %v", r))
		}
		os.Exit(0)
	}()
	if err := run(os.Stdin, os.Stdout, os.Getenv); err != nil {
		hookerr.Record("budget", err)
	}
}

func run(stdin io.Reader, stdout io.Writer, getenv func(string) string) error {
	spec := getenv("REARGENTICS_STEP_BUDGET")
	if spec == "" {
		return nil
	}
	maxCtx, maxCalls, err := parseBudget(spec)
	if err != nil {
		return err
	}
	statePath, contract := getenv("REARGENTICS_STEP_STATE"), getenv("REARGENTICS_STEP_CONTRACT")
	if statePath == "" {
		return fmt.Errorf("REARGENTICS_STEP_STATE is empty")
	}
	body, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	var in payload
	if err := json.Unmarshal(body, &in); err != nil {
		return err
	}
	st := readState(statePath)
	switch in.Event {
	case "PostToolUse":
		u, err := transcript.Read(in.TranscriptPath)
		if err != nil {
			return err
		}
		st.Calls, st.Context, st.Transcript = u.Calls, u.Context, in.TranscriptPath
		st.MaxContext = max(st.MaxContext, u.Context)
		ratio := max(float64(st.MaxContext)/float64(maxCtx), float64(st.Calls)/float64(maxCalls))
		msg := ""
		switch {
		case ratio >= 1 && !st.Exceeded:
			st.Exceeded, st.Warned = true, true
			msg = fmt.Sprintf("Step budget exhausted (%s). Only writing the contract at %s and journal emit are allowed. Write it with what is done and what is left in \"pending\", then end.", usageText(st, maxCtx, maxCalls), contract)
		case ratio >= 0.8 && !st.Warned:
			st.Warned = true
			msg = fmt.Sprintf("Step budget at 80%% (%s). Close the step now: write the contract at %s with what is done and what is left in \"pending\", then end.", usageText(st, maxCtx, maxCalls), contract)
		}
		if err := writeState(statePath, st); err != nil {
			return err
		}
		if msg != "" {
			return printJSON(stdout, map[string]any{"hookSpecificOutput": map[string]any{
				"hookEventName": "PostToolUse", "additionalContext": msg}})
		}
	case "PreToolUse":
		if !st.Exceeded || allowed(in.ToolName, in.ToolInput, contract) {
			return nil
		}
		msg := fmt.Sprintf("This call was denied: step budget exhausted (%s). Only writing the contract at %s and journal emit are allowed.", usageText(st, maxCtx, maxCalls), contract)
		return printJSON(stdout, map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": msg}})
	}
	return nil
}

func parseBudget(s string) (ctx, calls int, err error) {
	a, b, ok := strings.Cut(s, ",")
	if ok {
		ctx, err = strconv.Atoi(strings.TrimSpace(a))
		if err == nil {
			calls, err = strconv.Atoi(strings.TrimSpace(b))
		}
	}
	if !ok || err != nil || ctx <= 0 || calls <= 0 {
		return 0, 0, fmt.Errorf("invalid REARGENTICS_STEP_BUDGET %q: want \"<context>,<calls>\"", s)
	}
	return ctx, calls, nil
}

// allowed: the call writes the contract (Write, Edit, apply_patch or a shell
// command all carry its name in the input), is a journal emit, or is the
// StructuredOutput tool through which a claude worker returns the contract.
func allowed(tool string, input json.RawMessage, contract string) bool {
	if tool == "StructuredOutput" {
		return true
	}
	s := string(input)
	if contract != "" && strings.Contains(s, filepath.Base(contract)) {
		return true
	}
	return strings.Contains(s, "journal") && strings.Contains(s, "emit")
}

func usageText(st state, maxCtx, maxCalls int) string {
	return fmt.Sprintf("context %dk of %dk, %d calls of %d", k(st.MaxContext), k(maxCtx), st.Calls, maxCalls)
}

func k(n int) int { return (n + 500) / 1000 }

func printJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

// readState returns the zero state if the file is missing or unreadable.
func readState(path string) state {
	var st state
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// writeState replaces the file atomically: two hooks of the same step may overlap.
func writeState(path string, st state) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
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
