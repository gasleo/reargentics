// Claude Code statusLine in the style of a Winamp display: green LCD text, small
// dimmed labels and the context as the volume bar (green → yellow → red).
// Port of statusline.js: it runs on every session event, so it cannot depend on node.
package main

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reargentics/internal/config"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	esc   = "\x1b["
	reset = esc + "0m"
	bold  = esc + "1m"

	lcdColor = "00E400"
	dim      = "6B7280"
	off      = "374151"
	// Status palette (dark mode): the percentage always accompanies the color.
	ok   = "4ADE80"
	warn = "FBBF24"
	errC = "F87171"
)

func fg(hex string) string {
	r, _ := strconv.ParseUint(hex[0:2], 16, 8)
	g, _ := strconv.ParseUint(hex[2:4], 16, 8)
	b, _ := strconv.ParseUint(hex[4:6], 16, 8)
	return fmt.Sprintf("%s38;2;%d;%d;%dm", esc, r, g, b)
}

func lcd(text string) string   { return fg(lcdColor) + text + reset }
func label(text string) string { return fg(dim) + " " + text + reset }

func level(p float64) string {
	switch {
	case p >= 90:
		return errC
	case p >= 70:
		return warn
	}
	return ok
}

type input struct {
	Cwd       string `json:"cwd"`
	Workspace struct {
		CurrentDir string `json:"current_dir"`
	} `json:"workspace"`
	Model struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"model"`
	Cost struct {
		TotalDurationMs float64  `json:"total_duration_ms"`
		TotalCostUSD    *float64 `json:"total_cost_usd"`
	} `json:"cost"`
	ContextWindow struct {
		UsedPercentage *float64 `json:"used_percentage"`
	} `json:"context_window"`
	RateLimits struct {
		FiveHour *struct {
			UsedPercentage *float64 `json:"used_percentage"`
			ResetsAt       *float64 `json:"resets_at"`
		} `json:"five_hour"`
	} `json:"rate_limits"`
}

type repo struct {
	Branch string `json:"branch"`
	Shown  string `json:"shown"`
	Marks  string `json:"marks"`
}

// git is queried at most every 5 s.
func cachedGit(cwd string) *repo {
	sum := md5.Sum([]byte(cwd))
	file := filepath.Join(os.TempDir(), "claude-statusline-git-"+hex.EncodeToString(sum[:])[:12]+".json")
	if st, err := os.Stat(file); err == nil && time.Since(st.ModTime()) < 5*time.Second {
		if b, err := os.ReadFile(file); err == nil {
			var r *repo
			if json.Unmarshal(b, &r) == nil {
				return r
			}
		}
	}
	r := git(cwd)
	if b, err := json.Marshal(r); err == nil {
		_ = os.WriteFile(file, b, 0o644)
	}
	return r
}

func run(cwd string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	return string(out), err
}

func git(cwd string) *repo {
	out, err := run(cwd, "rev-parse", "--abbrev-ref", "HEAD")
	branch := strings.TrimSpace(out)
	if err != nil || branch == "" {
		return nil
	}
	status, err := run(cwd, "status", "--porcelain")
	if err != nil {
		return nil
	}
	added, modified, deleted := 0, 0, 0
	for _, line := range strings.Split(status, "\n") {
		if line == "" {
			continue
		}
		code := line
		if len(code) > 2 {
			code = code[:2]
		}
		switch {
		case strings.ContainsAny(code, "A?"):
			added++
		case strings.Contains(code, "M"):
			modified++
		case strings.Contains(code, "D"):
			deleted++
		}
	}
	var marks string
	if added > 0 {
		marks += fmt.Sprintf("+%d", added)
	}
	if modified > 0 {
		marks += fmt.Sprintf("~%d", modified)
	}
	if deleted > 0 {
		marks += fmt.Sprintf("-%d", deleted)
	}
	shown := branch
	if r := []rune(branch); len(r) > 20 {
		shown = string(r[:19]) + "…"
	}
	return &repo{Branch: branch, Shown: shown, Marks: marks}
}

func clock(ms float64) string {
	s := int(ms / 1000)
	mmss := fmt.Sprintf("%02d:%02d", (s/60)%60, s%60)
	if s >= 3600 {
		return fmt.Sprintf("%d:%s", s/3600, mmss)
	}
	return mmss
}

// Volume bar: 8-step ramp, each step with the color of its range.
func volume(pct float64) string {
	ramp := []rune("▁▂▃▄▅▆▇█")
	p := math.Max(0, math.Min(100, math.Floor(pct)))
	filled := int(math.Floor(p/12.5 + 0.5))
	var b strings.Builder
	for i, r := range ramp {
		if i < filled {
			b.WriteString(fg(level(float64(i+1)*12.5-0.1)) + string(r))
		} else {
			b.WriteString(fg(off) + string(r))
		}
	}
	return fmt.Sprintf("%s%s %s%d%%%s%s", b.String(), reset, fg(level(p)), int(p), reset, label("ctx"))
}

func countdown(epochSeconds float64) string {
	m := int(math.Max(0, math.Ceil((epochSeconds*1000-float64(time.Now().UnixMilli()))/60000)))
	if m >= 60 {
		return fmt.Sprintf("%dh%02dm", m/60, m%60)
	}
	return fmt.Sprintf("%dm", m)
}

var (
	sgrRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	oscRe = regexp.MustCompile(`\x1b\]8;;[^\x07]*\x07`)
)

// ticketSegment builds the branch ticket with the pattern of the cwd's profile;
// the link (OSC 8: Ctrl+click) comes from ticketUrl. Without a profile or pattern, nothing.
func ticketSegment(cwd, branch string) string {
	c, err := config.Load()
	if err != nil {
		return ""
	}
	id, ok := c.ProfileForCwd(cwd)
	if !ok {
		return ""
	}
	re := c.TicketPattern(id)
	if re == nil {
		return ""
	}
	re, err = regexp.Compile("(?i)" + re.String())
	if err != nil {
		return ""
	}
	tk := strings.ToUpper(re.FindString(branch))
	if tk == "" {
		return ""
	}
	seg := fg(dim) + "pl " + reset + lcd(tk)
	if url := c.Profiles[id].TicketURL; url != "" {
		return "\x1b]8;;" + url + tk + "\x07" + seg + "\x1b]8;;\x07"
	}
	return seg
}

func main() {
	var in input
	if b, err := io.ReadAll(os.Stdin); err == nil {
		_ = json.Unmarshal(b, &in)
	}
	cwd := in.Workspace.CurrentDir
	if cwd == "" {
		cwd = in.Cwd
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	model := in.Model.DisplayName
	if model == "" {
		model = in.Model.ID
	}
	r := cachedGit(cwd)

	// "Title" as in the playlist: 1. ARTIST - track
	title := filepath.Base(cwd)
	if r != nil {
		title += " - " + r.Shown
	}

	parts := []string{bold + lcd(clock(in.Cost.TotalDurationMs))}
	parts[0] = lcd("▶") + " " + parts[0]
	t := lcd(title)
	if r != nil && r.Marks != "" {
		t += label(r.Marks)
	}
	parts = append(parts, t)
	if p := in.ContextWindow.UsedPercentage; p != nil {
		parts = append(parts, volume(*p))
	}
	if model != "" {
		parts = append(parts, lcd(strings.ToLower(model)))
	}
	if c := in.Cost.TotalCostUSD; c != nil {
		parts = append(parts, lcd(fmt.Sprintf("%.2f", *c))+label("usd"))
	}
	if f := in.RateLimits.FiveHour; f != nil && f.UsedPercentage != nil {
		s := fmt.Sprintf("%s%d%%%s%s", fg(level(*f.UsedPercentage)), int(math.Floor(*f.UsedPercentage)), reset, label("5h"))
		if f.ResetsAt != nil && *f.ResetsAt != 0 {
			s += fg(dim) + " ↻" + reset + lcd(countdown(*f.ResetsAt))
		}
		parts = append(parts, s)
	}
	if r != nil {
		if seg := ticketSegment(cwd, r.Branch); seg != "" {
			parts = append(parts, seg)
		}
	}

	// Right-aligned: Claude Code passes the terminal width in COLUMNS.
	line := strings.Join(parts, "  ")
	visible := utf8.RuneCountInString(oscRe.ReplaceAllString(sgrRe.ReplaceAllString(line, ""), ""))
	cols, _ := strconv.Atoi(os.Getenv("COLUMNS"))
	pad := cols - visible - 1
	if pad < 0 {
		pad = 0
	}
	fmt.Print(strings.Repeat(" ", pad) + line + "\n")
}
