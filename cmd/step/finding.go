package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// `step finding`: the user's findings on a loop.

func cmdFinding(args []string, out io.Writer) error {
	if len(args) == 0 || (args[0] != "add" && args[0] != "close") {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("finding "+args[0], flag.ContinueOnError)
	profile := fs.String("profile", "", "")
	ticket := fs.String("ticket", "", "")
	loopID := fs.String("loop", "", "")
	text := fs.String("text", "", "")
	severity := fs.String("severity", "blocker", "")
	where := fs.String("where", "", "")
	id := fs.String("id", "", "")
	reason := fs.String("reason", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return errors.New(usage)
	}
	t, err := resolveWorkflow(*profile, *ticket, "")
	if err != nil {
		return err
	}
	def, err := pickLoop(t, *loopID)
	if err != nil {
		return err
	}
	st, err := loadLoop(t, def)
	if err != nil {
		return err
	}
	lr := &loopRun{t: t, def: def, st: st}
	switch args[0] {
	case "add":
		if strings.TrimSpace(*text) == "" {
			return errors.New("--text is required")
		}
		if *severity != "blocker" && *severity != "major" && *severity != "minor" {
			return fmt.Errorf("--severity %q: blocker, major or minor", *severity)
		}
		f := st.add(finding{Source: "user", Severity: *severity, Where: *where, Issue: strings.TrimSpace(*text)})
		msg := f.ID + " added to loop " + st.Loop
		if st.Phase == "accepted" || st.Phase == "escalated" {
			st.Iteration++
			st.Escalation, st.ReviewNext, st.CompareFrom = "", 0, st.Iteration
			if st.Iteration > st.MaxIterations {
				st.MaxIterations = st.Iteration
			}
			lr.setPhase("implement")
			msg += fmt.Sprintf(": reopened at iteration %d", st.Iteration)
		}
		if err := saveLoop(t, st); err != nil {
			return err
		}
		fmt.Fprintln(out, msg)
	case "close":
		f := st.find(*id)
		if f == nil {
			return fmt.Errorf("loop %s has no finding %q", st.Loop, *id)
		}
		if strings.TrimSpace(*reason) == "" {
			return errors.New("--reason is required")
		}
		f.Status, f.Reason, f.Closed = "waived", strings.TrimSpace(*reason), st.Iteration
		msg := f.ID + " waived"
		// The user accepted the last thing that stopped the loop.
		if st.Phase == "escalated" && len(st.blockers()) == 0 {
			st.Escalation = ""
			lr.setPhase("accepted")
			lr.event("loop.accepted", map[string]any{"loop": st.Loop, "iteration": st.Iteration, "waived": f.ID})
			msg += ": no blockers left, loop accepted"
		}
		if err := saveLoop(t, st); err != nil {
			return err
		}
		fmt.Fprintln(out, msg)
	}
	for _, n := range lr.notes {
		fmt.Fprintln(out, "journal: "+n)
	}
	return nil
}
