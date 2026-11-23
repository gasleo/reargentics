// Command bash-guard stops, before they run, the shell commands that always
// fail on this machine. Each failure costs the agent a whole round trip with
// the context on top; a block with the reason costs one line.
//
// Rules (all conservative: a false positive stops every agent):
//
//   - Bash command over 7000 bytes. On Windows, Claude Code passes the
//     command to bash on the command line and long ones arrive truncated: in
//     the session journals, all 32 commands over 7000 characters failed
//     ("unexpected EOF while looking for matching") and none went through.
//   - rg with a wildcard in a path argument where the shell does not expand it
//     (PowerShell, or quoted in bash): rg does not expand globs on Windows.
//   - python/python3 that resolves to the Microsoft Store alias (WindowsApps).
//   - Absolute path to the main clone that does not exist there but does in
//     the cwd's worktree: the agent mixed up the checkout.
//   - Reading a big file whole: Read without offset/limit, or a shell command
//     that only dumps one file (cat, type, Get-Content, gc, with no pipe,
//     redirection or range flag). Measured in resolver step workers: 62% of
//     what entered the context of the implement step came from whole-file
//     reads, and every byte stays and is re-read on each later call. Limit:
//     40 KB when REARGENTICS_STEP_BUDGET is set (a step worker), 120 KB
//     otherwise; READ_GUARD_KB=<n> overrides it. Images and PDFs are exempt
//     (Read pages or renders them). READ_GUARD=off disables only this rule.
//
// It reads the PreToolUse payload from stdin (tool_name, tool_input, cwd). To
// block it prints a permissionDecision "deny" with the reason and exits 0,
// which Claude Code, Codex and agy-hook show to the model. On any error of its
// own it prints nothing and exits 0.
// BASH_GUARD=off disables it.
//
// Build:
//
//	go build -trimpath -ldflags="-s -w" -o ../bash-guard.exe .
package main

import (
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
)

const maxBashBytes = 7000

const (
	readLimitStepKB = 40
	readLimitKB     = 120
)

type payload struct {
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Cwd            string          `json:"cwd"`
	TranscriptPath string          `json:"transcript_path"`
	TurnID         string          `json:"turn_id"`
}

func main() {
	code := 0
	defer func() {
		if r := recover(); r != nil {
			hookerr.Record("bash-guard", fmt.Errorf("panic: %v", r))
			code = 0
		}
		os.Exit(code)
	}()
	if strings.EqualFold(os.Getenv("BASH_GUARD"), "off") {
		return
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		hookerr.Record("bash-guard", err)
		return
	}
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		hookerr.Record("bash-guard", err)
		return
	}
	if reason := check(p, env{lookPath: exec.LookPath, windows: runtime.GOOS == "windows"}); reason != "" {
		os.Stdout.Write(deny("bash-guard: " + reason + " (If this is a false positive: BASH_GUARD=off in the agent's environment.)"))
	}
}

// deny is the PreToolUse block that every agent honors. Exit code 2 is not:
// Codex runs hooks through `pwsh -Command`, which turns 2 into 1, and the
// tool runs anyway.
func deny(reason string) []byte {
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": reason,
	}})
	return append(b, '\n')
}

// env isolates what depends on the machine, for tests.
type env struct {
	lookPath func(string) (string, error)
	windows  bool
}

type shellKind int

const (
	bash shellKind = iota
	powershell
)

// check returns the reason for the block, or "" if the command passes.
func check(p payload, e env) string {
	var in struct {
		Command  json.RawMessage `json:"command"`
		Cmd      json.RawMessage `json:"cmd"`
		FilePath string          `json:"file_path"`
		Path     string          `json:"path"`
		Offset   json.RawMessage `json:"offset"`
		Limit    json.RawMessage `json:"limit"`
	}
	_ = json.Unmarshal(p.ToolInput, &in)
	switch p.ToolName {
	case "Read", "Glob", "Grep":
		for _, path := range []string{in.FilePath, in.Path} {
			if r := worktreeReason(path, p.Cwd); r != "" {
				return r
			}
		}
		if p.ToolName == "Read" && len(in.Offset) == 0 && len(in.Limit) == 0 {
			return bigFileReason(in.FilePath, p.Cwd)
		}
		return ""
	}
	cmd, ps := commandString(in.Command)
	if cmd == "" {
		cmd, ps = commandString(in.Cmd)
	}
	if cmd == "" {
		return ""
	}
	kind := bash
	if ps || p.ToolName == "PowerShell" || (e.windows && isCodex(p)) {
		kind = powershell // Codex runs the command with PowerShell on Windows
	}
	if kind == bash && e.windows && !isCodex(p) && len(cmd) > maxBashBytes {
		return "the command is " + itoa(len(cmd)) + " bytes and on Windows bash receives anything over ~7000 truncated (it fails with 'unexpected EOF while looking for matching'). Write the content or the script to a scratchpad file with the Write tool and run it from there."
	}
	segs := segments(cmd, kind)
	for _, s := range segs {
		if r := rgReason(s, kind); r != "" {
			return r
		}
	}
	if e.windows {
		for _, s := range segs {
			if r := pythonReason(s, e); r != "" {
				return r
			}
		}
	}
	for _, path := range accessPaths(segs) {
		if r := worktreeReason(path, p.Cwd); r != "" {
			return r
		}
	}
	if len(segs) == 1 {
		if file := dumpedFile(segs[0]); file != "" {
			return bigFileReason(file, p.Cwd)
		}
	}
	return ""
}

func isCodex(p payload) bool {
	t := strings.ToLower(filepath.ToSlash(p.TranscriptPath))
	return p.TurnID != "" || strings.Contains(t, "/.codex/")
}

// commandString accepts the command as a string or as argv (["pwsh","-Command","..."]).
// The second value says whether the argv launches PowerShell.
func commandString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var argv []string
	if json.Unmarshal(raw, &argv) == nil && len(argv) > 0 {
		b := baseName(argv[0])
		ps := b == "pwsh" || b == "powershell"
		for i, a := range argv {
			if (a == "-c" || a == "-Command" || a == "-lc") && i+1 < len(argv) {
				return argv[i+1], ps
			}
		}
		return strings.Join(argv, " "), ps
	}
	return "", false
}

// ---------- tokenization ----------

type token struct {
	val        string
	quotedGlob bool // has a * quoted or escaped: the shell does not expand it
	bareGlob   bool // has a bare *
}

var heredocStart = regexp.MustCompile(`<<(-?)\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z_][A-Za-z0-9_]*))`)

// stripBodies removes the bodies of heredocs (bash) and here-strings (PowerShell):
// they are data, not commands.
func stripBodies(cmd string, kind shellKind) string {
	lines := strings.Split(strings.ReplaceAll(cmd, "\r\n", "\n"), "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		out = append(out, l)
		if kind == powershell {
			t := strings.TrimSpace(l)
			if strings.HasSuffix(t, "@'") || strings.HasSuffix(t, `@"`) {
				end := "'@"
				if strings.HasSuffix(t, `@"`) {
					end = `"@`
				}
				for i++; i < len(lines) && !strings.HasPrefix(lines[i], end); i++ {
				}
				if i < len(lines) {
					out = append(out, strings.TrimPrefix(lines[i], end))
				}
			}
			continue
		}
		for _, m := range heredocStart.FindAllStringSubmatch(l, -1) {
			delim := m[2] + m[3] + m[4]
			for i++; i < len(lines); i++ {
				t := lines[i]
				if m[1] == "-" {
					t = strings.TrimLeft(t, "\t")
				}
				if t == delim {
					break
				}
			}
		}
	}
	return strings.Join(out, "\n")
}

// segments splits the command into simple commands (at |, ;, &, newlines
// and parentheses outside quotes) and each one into tokens.
func segments(cmd string, kind shellKind) [][]token {
	cmd = stripBodies(cmd, kind)
	var segs [][]token
	var cur []token
	var b strings.Builder
	var tk token
	inTok := false
	flushTok := func() {
		if inTok {
			tk.val = b.String()
			cur = append(cur, tk)
		}
		b.Reset()
		tk = token{}
		inTok = false
	}
	flushSeg := func() {
		flushTok()
		if len(cur) > 0 {
			segs = append(segs, cur)
		}
		cur = nil
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			inTok = true
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				if rs[i] == '*' {
					tk.quotedGlob = true
				}
				b.WriteRune(rs[i])
			}
		case c == '"':
			inTok = true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				if (kind == bash && rs[i] == '\\' || kind == powershell && rs[i] == '`') && i+1 < len(rs) {
					i++
				}
				if rs[i] == '*' {
					tk.quotedGlob = true
				}
				b.WriteRune(rs[i])
			}
		case kind == bash && c == '\\' && i+1 < len(rs):
			i++
			if rs[i] == '\n' {
				continue
			}
			inTok = true
			if rs[i] == '*' {
				tk.quotedGlob = true
			}
			b.WriteRune(rs[i])
		case kind == powershell && c == '`' && i+1 < len(rs):
			i++
			if rs[i] == '\n' {
				continue
			}
			inTok = true
			b.WriteRune(rs[i])
		case c == ' ' || c == '\t':
			flushTok()
		case c == '\n' || c == ';' || c == '|' || c == '&' || c == '(' || c == ')':
			flushSeg()
		default:
			inTok = true
			if c == '*' {
				tk.bareGlob = true
			}
			b.WriteRune(c)
		}
	}
	flushSeg()
	return segs
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// commandWord returns the index of the segment's executable, skipping
// assignments and prefixes (env, sudo, time, exec, &, !, {).
func commandWord(seg []token) int {
	for i, t := range seg {
		switch {
		case assignment.MatchString(t.val) && !t.quotedGlob:
		case t.val == "env" || t.val == "sudo" || t.val == "time" || t.val == "exec" || t.val == "command" || t.val == "!" || t.val == "{" || t.val == "then" || t.val == "do" || t.val == "else":
		default:
			return i
		}
	}
	return -1
}

func baseName(s string) string {
	s = strings.ToLower(filepath.Base(filepath.FromSlash(s)))
	return strings.TrimSuffix(s, ".exe")
}

// ---------- rg ----------

// rg flags that consume the next argument.
var rgValueFlags = map[string]bool{
	"-g": true, "--glob": true, "--iglob": true, "-t": true, "--type": true, "-T": true, "--type-not": true,
	"-e": true, "--regexp": true, "-f": true, "--file": true, "-A": true, "-B": true, "-C": true,
	"--after-context": true, "--before-context": true, "--context": true, "-m": true, "--max-count": true,
	"-M": true, "--max-columns": true, "-d": true, "--max-depth": true, "-j": true, "--threads": true,
	"-r": true, "--replace": true, "-E": true, "--encoding": true, "--type-add": true, "--type-clear": true,
	"--pre": true, "--pre-glob": true, "--sort": true, "--sortr": true, "--color": true, "--colors": true,
	"--context-separator": true, "--field-match-separator": true, "--field-context-separator": true,
	"--path-separator": true, "--max-filesize": true, "--engine": true, "--ignore-file": true, "--dfa-size-limit": true,
	"--regex-size-limit": true, "--hostname-bin": true, "--hyperlink-format": true, "--generate": true,
}

func rgReason(seg []token, kind shellKind) string {
	w := commandWord(seg)
	if w < 0 || baseName(seg[w].val) != "rg" {
		return ""
	}
	patternGiven, files, endFlags := false, false, false
	var positional []token
	args := seg[w+1:]
	for i := 0; i < len(args); i++ {
		a := args[i].val
		switch {
		case endFlags || !strings.HasPrefix(a, "-") || a == "-":
			positional = append(positional, args[i])
		case a == "--":
			endFlags = true
		case a == "--files":
			files = true
		case strings.HasPrefix(a, "--") && strings.Contains(a, "="):
			if strings.HasPrefix(a, "--regexp=") || strings.HasPrefix(a, "--file=") {
				patternGiven = true
			}
		case rgValueFlags[a]:
			if a == "-e" || a == "--regexp" || a == "-f" || a == "--file" {
				patternGiven = true
			}
			i++
		case len(a) > 2 && a[1] != '-' && strings.ContainsAny(a[1:], "eftgTABCmMdjrE"):
			// grouped short flags: -ng, -ie; if the last one takes a value and it is not attached, skip the next
			last := a[len(a)-1:]
			if strings.ContainsAny(a[1:], "ef") {
				patternGiven = true
			}
			if rgValueFlags["-"+last] {
				i++
			}
		}
	}
	paths := positional
	if !patternGiven && !files && len(paths) > 0 {
		paths = paths[1:]
	}
	for _, p := range paths {
		if p.quotedGlob || (kind == powershell && p.bareGlob) {
			return "rg does not expand wildcards on Windows and '" + p.val + "' arrives literally (os error 123). Pass the directory as the path and the file pattern with -g, for example: rg -n 'pattern' " + globDir(p.val) + " -g '" + globFile(p.val) + "'."
		}
	}
	return ""
}

func globDir(p string) string {
	p = filepath.ToSlash(p)
	i := strings.Index(p, "*")
	j := strings.LastIndex(p[:i], "/")
	if j < 0 {
		return "."
	}
	return p[:j]
}

func globFile(p string) string {
	p = filepath.ToSlash(p)
	i := strings.Index(p, "*")
	j := strings.LastIndex(p[:i], "/")
	return p[j+1:]
}

// ---------- Store python ----------

func pythonReason(seg []token, e env) string {
	w := commandWord(seg)
	if w < 0 {
		return ""
	}
	name := seg[w].val
	if strings.ContainsAny(name, `/\`) {
		return "" // explicit path: the agent already chose the interpreter
	}
	if b := baseName(name); b != "python" && b != "python3" {
		return ""
	}
	resolved, err := e.lookPath(name)
	if err != nil || !strings.Contains(strings.ToLower(filepath.ToSlash(resolved)), "/windowsapps/") {
		return ""
	}
	alt := "py -3"
	if baseName(name) != "python" {
		if p, err := e.lookPath("python"); err == nil && !strings.Contains(strings.ToLower(filepath.ToSlash(p)), "/windowsapps/") {
			alt = "python"
		}
	}
	return "'" + name + "' resolves to the Microsoft Store alias (" + filepath.ToSlash(resolved) + "), which runs nothing and exits with 'Python was not found'. Use '" + alt + "' (with PYTHONUTF8=1)."
}

// ---------- big files read whole ----------

// dumpedFile returns the file when the segment's whole purpose is dumping it
// (cat, type, Get-Content, gc with a single path and nothing else), or "".
func dumpedFile(seg []token) string {
	w := commandWord(seg)
	if w < 0 {
		return ""
	}
	name := baseName(seg[w].val)
	if strings.ContainsAny(seg[w].val, `/\`) && name != "cat" {
		return ""
	}
	args := seg[w+1:]
	switch name {
	case "cat", "type":
	case "get-content", "gc":
		if len(args) == 2 && (strings.EqualFold(args[0].val, "-path") || strings.EqualFold(args[0].val, "-literalpath")) {
			args = args[1:]
		}
	default:
		return ""
	}
	if len(args) != 1 || args[0].quotedGlob || args[0].bareGlob {
		return ""
	}
	f := args[0].val
	if f == "" || strings.HasPrefix(f, "-") || strings.ContainsAny(f, "<>$`%") {
		return ""
	}
	return f
}

var readExempt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true, ".pdf": true,
}

func readLimitBytes() int64 {
	kb := int64(readLimitKB)
	if os.Getenv("REARGENTICS_STEP_BUDGET") != "" {
		kb = readLimitStepKB
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("READ_GUARD_KB")), 10, 64); err == nil && v > 0 {
		kb = v
	}
	return kb * 1024
}

// bigFileReason returns the reason for the block if the file exists and is
// over the read limit.
func bigFileReason(file, cwd string) string {
	if file == "" || strings.EqualFold(os.Getenv("READ_GUARD"), "off") || readExempt[strings.ToLower(filepath.Ext(file))] {
		return ""
	}
	path := filepath.FromSlash(file)
	if !filepath.IsAbs(path) {
		if cwd == "" {
			return ""
		}
		path = filepath.Join(filepath.FromSlash(cwd), path)
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= readLimitBytes() {
		return ""
	}
	return "'" + filepath.ToSlash(file) + "' is " + itoa(int((st.Size()+1023)/1024)) + " KB: read a range (offset/limit), grep it, or delegate the reading to a subagent that returns a summary. (READ_GUARD=off disables this check.)"
}

// ---------- main-clone paths from a worktree ----------

var absPath = regexp.MustCompile(`(?i)(?:\b[a-z]:[\\/]|(?:^|[\s'"=(])/[a-z]/)[^\s'"|;&<>()*?$` + "`" + `]*`)

func absPaths(s string) []string {
	var out []string
	for _, m := range absPath.FindAllString(s, -1) {
		out = append(out, strings.TrimLeft(m, " \t\n'\"=("))
	}
	return out
}

// Commands whose arguments are paths that are read, written, executed or entered.
// The rest (echo, Write-Output, printf, git commit -m) receives text: a path there is not an access.
var accessCmds = map[string]bool{
	"cd": true, "set-location": true, "sl": true, "pushd": true, "chdir": true,
	"cat": true, "get-content": true, "gc": true, "type": true, "less": true, "more": true,
	"ls": true, "dir": true, "get-childitem": true, "gci": true, "test-path": true, "get-item": true, "gi": true, "stat": true,
	"cp": true, "copy": true, "copy-item": true, "cpi": true, "mv": true, "move": true, "move-item": true, "mi": true,
	"rm": true, "del": true, "remove-item": true, "ri": true, "rmdir": true, "mkdir": true, "new-item": true, "ni": true, "touch": true,
	"set-content": true, "add-content": true, "out-file": true, "select-string": true, "sls": true,
	"rg": true, "grep": true, "sed": true, "head": true, "tail": true, "wc": true, "find": true, "diff": true,
	"node": true, "python": true, "python3": true, "py": true, "go": true, "bash": true, "sh": true, "pwsh": true, "powershell": true,
}

// accessPaths returns the absolute paths in access position: arguments of accessCmds,
// the value of git -C, the executable itself if it is a path, and targets of > and < redirections.
// When in doubt it lets it pass: the cost of a false positive is stopping a correct command.
func accessPaths(segs [][]token) []string {
	var out []string
	add := func(v string) { out = append(out, absPaths(v)...) }
	for _, seg := range segs {
		for i, t := range seg {
			v := strings.TrimLeft(t.val, "0123456789")
			if strings.HasPrefix(v, ">") || strings.HasPrefix(v, "<") {
				if r := strings.TrimLeft(v, "<>"); r != "" {
					add(r)
				} else if i+1 < len(seg) {
					add(seg[i+1].val)
				}
			}
		}
		w := commandWord(seg)
		if w < 0 {
			continue
		}
		name := baseName(seg[w].val)
		if strings.ContainsAny(seg[w].val, `/\`) {
			add(seg[w].val)
		}
		if name == "git" {
			for i := w + 1; i+1 < len(seg); i++ {
				if seg[i].val == "-C" {
					add(seg[i+1].val)
				}
			}
			continue
		}
		if !accessCmds[name] {
			continue
		}
		for i := w + 1; i < len(seg); i++ {
			if a := seg[i].val; a == "-m" || a == "--message" {
				i++
				continue
			}
			add(seg[i].val)
		}
	}
	return out
}

// normalize brings a path to the lowercase C:/x/y form for comparison.
func normalize(p string) string {
	p = filepath.ToSlash(p)
	if len(p) >= 3 && p[0] == '/' && p[2] == '/' {
		p = p[1:2] + ":" + p[2:]
	}
	return strings.TrimRight(strings.ToLower(p), "/")
}

// worktree returns the root of the cwd's worktree and that of its main clone,
// if the cwd is inside a linked worktree.
func worktree(cwd string) (wt, main string, ok bool) {
	if cwd == "" {
		return "", "", false
	}
	dir := filepath.Clean(filepath.FromSlash(cwd))
	for {
		gitPath := filepath.Join(dir, ".git")
		st, err := os.Stat(gitPath)
		if err == nil {
			if st.IsDir() {
				return "", "", false
			}
			b, err := os.ReadFile(gitPath)
			if err != nil {
				return "", "", false
			}
			s := strings.TrimSpace(string(b))
			if !strings.HasPrefix(s, "gitdir:") {
				return "", "", false
			}
			gd := filepath.ToSlash(strings.TrimSpace(strings.TrimPrefix(s, "gitdir:")))
			i := strings.LastIndex(gd, "/worktrees/")
			if i < 0 {
				return "", "", false // submodule or something else
			}
			common := gd[:i]
			if filepath.Base(common) != ".git" {
				return "", "", false
			}
			return dir, filepath.Dir(filepath.FromSlash(common)), true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

func worktreeReason(path, cwd string) string {
	if path == "" {
		return ""
	}
	np := normalize(path)
	if len(np) < 3 || np[1] != ':' {
		return ""
	}
	wt, main, ok := worktree(cwd)
	if !ok {
		return ""
	}
	nm, nw := normalize(main), normalize(wt)
	if np == nm || !strings.HasPrefix(np, nm+"/") || strings.HasPrefix(np, nw+"/") || np == nw {
		return ""
	}
	osPath := filepath.FromSlash(np)
	if _, err := os.Stat(osPath); err == nil {
		return "" // exists in the main clone: it may be on purpose (.env, another checkout)
	}
	rel := np[len(nm)+1:]
	counterpart := filepath.Join(wt, filepath.FromSlash(rel))
	if _, err := os.Stat(counterpart); err != nil {
		return ""
	}
	return "'" + path + "' points to the main clone (" + filepath.ToSlash(main) + "), where it does not exist, but you are in the worktree " + filepath.ToSlash(wt) + ". Use the worktree path: " + filepath.ToSlash(counterpart) + "."
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
