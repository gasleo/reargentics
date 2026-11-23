package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// fakeEnv simulates this machine: real python in Programs, python3 only as the Store alias.
var fakeEnv = env{windows: true, lookPath: func(name string) (string, error) {
	switch name {
	case "python":
		return `C:\Users\u\AppData\Local\Programs\Python\Python312\python.exe`, nil
	case "python3":
		return `C:\Users\u\AppData\Local\Microsoft\WindowsApps\python3.exe`, nil
	}
	return "", errors.New("not found")
}}

func run(tool, cmd string) string {
	in, _ := json.Marshal(map[string]string{"command": cmd})
	return check(payload{ToolName: tool, ToolInput: in, Cwd: `C:\x`}, fakeEnv)
}

func runCodex(cmd string) string {
	in, _ := json.Marshal(map[string]string{"command": cmd})
	return check(payload{ToolName: "Bash", ToolInput: in, Cwd: `C:\x`, TurnID: "t1"}, fakeEnv)
}

func TestBlocks(t *testing.T) {
	long := "cat > a.ts <<'EOF'\n" + strings.Repeat("const x = 'y';\n", 600) + "EOF"
	cases := []struct{ tool, cmd, want string }{
		{"Bash", long, "bytes"},
		{"PowerShell", "rg -n 'getByRole' src/__test__/pages/Detail*.test.tsx", "-g 'Detail*.test.tsx'"},
		{"PowerShell", "rg -o -- '--c-color-[a-z-]+' node_modules/lib/LModal/*.css | Select-Object -First 5", "-g"},
		{"PowerShell", "rg -n 'CONFIG_API|config' src/pages/List src/i18n playwright*", "playwright*"},
		{"Bash", "rg -n foo 'src/*.ts'", "-g"},
		{"Bash", `rg -n foo "e2e/*.spec.ts"`, "-g"},
		{"Bash", `cd repo && rg -l -e foo -e bar 'src/**/x*.ts'`, "-g"},
		{"Bash", "python3 - <<'PY'\nprint(1)\nPY", "Microsoft Store"},
		{"Bash", "cd a && python3 script.py", "'python'"},
		{"PowerShell", "python3 -c 'print(1)'", "Microsoft Store"},
	}
	for _, c := range cases {
		got := run(c.tool, c.cmd)
		if got == "" || !strings.Contains(got, c.want) {
			t.Errorf("%s %q\n  got %q, want contains %q", c.tool, trunc(c.cmd), got, c.want)
		}
	}
	if runCodex("rg -n 'x' e2e/*.spec.ts") == "" {
		t.Error("Codex runs in PowerShell: the bare wildcard reaches rg literally")
	}
}

func TestLetsPass(t *testing.T) {
	commit := "git commit -m \"$(cat <<'EOF'\nfeat(ABC-1): something\n\nCo-Authored-By: x <y@z>\nEOF\n)\""
	cases := []struct{ tool, cmd string }{
		{"Bash", "git status --short"},
		{"Bash", "git log --oneline -5 && git diff --stat"},
		{"Bash", commit},
		{"Bash", "go test ./... && go vet ./..."},
		{"Bash", "cd C:/Users/u/repo && pnpm test -- --runInBand"},
		{"Bash", "node script.mjs --flag 'a b'"},
		{"Bash", "node -e \"console.log(require('./package.json').version)\""},
		{"Bash", "python file.py"},
		{"Bash", "PYTHONUTF8=1 python - <<'PY'\nprint('hello')\nPY"},
		{"Bash", "py -3 tool.py"},
		{"Bash", "/c/Python312/python3 x.py"},
		{"Bash", "echo python3 is not executed"},
		{"Bash", "rg -n 'foo.*bar' src"},
		{"Bash", "rg -n 'a|b' . --glob '!node_modules' -g '*.ts'"},
		{"Bash", "rg --files -g '*8044*' -g 'CLAUDE.md' ."},
		{"Bash", "rg -n foo src/*.ts"}, // bash expands the bare wildcard
		{"Bash", "rg 'x*y' src | head"},
		{"Bash", "git diff | rg '^\\+.*TODO'"},
		{"Bash", "ls *.md; grep -rn 'x' src/*.ts"},
		{"Bash", "cat > notes.md <<'EOF'\nrg -n x 'src/*.ts'\npython3 y.py\nEOF"},
		{"PowerShell", "rg -n 'detail\\.|actions\\.' src/i18n/es.ts | Select-Object -First 100"},
		{"PowerShell", "rg --files src | rg 'standalone|main|App.tsx'"},
		{"PowerShell", "Get-ChildItem -Filter *.md; rg -n foo src -g '*.tsx'"},
		{"PowerShell", "$x = @'\nrg -n a b/*.ts\n'@\nWrite-Output $x"},
		{"Bash", strings.Repeat("a", 6900)},
	}
	for _, c := range cases {
		if got := run(c.tool, c.cmd); got != "" {
			t.Errorf("%s %q blocked: %s", c.tool, trunc(c.cmd), got)
		}
	}
	long := strings.Repeat("echo hello; ", 900)
	if got := run("PowerShell", long); got != "" {
		t.Errorf("the length limit is bash's: %s", got)
	}
	if got := runCodex(long); got != "" {
		t.Errorf("the length limit is bash's in Claude Code: %s", got)
	}
	nonWin := fakeEnv
	nonWin.windows = false
	in, _ := json.Marshal(map[string]string{"command": "python3 x.py"})
	if got := check(payload{ToolName: "Bash", ToolInput: in}, nonWin); got != "" {
		t.Errorf("outside Windows python3 is python3: %s", got)
	}
}

func TestArgvAndOddPayloads(t *testing.T) {
	in := json.RawMessage(`{"command":["pwsh.exe","-Command","rg -n x e2e/*.spec.ts"]}`)
	if check(payload{ToolName: "shell", ToolInput: in}, fakeEnv) == "" {
		t.Error("Codex argv not analyzed")
	}
	for _, raw := range []string{`{}`, `{"command":42}`, `null`, `{"command":""}`} {
		if got := check(payload{ToolName: "Bash", ToolInput: json.RawMessage(raw)}, fakeEnv); got != "" {
			t.Errorf("%s: %s", raw, got)
		}
	}
}

func TestWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, _ := filepath.EvalSymlinks(t.TempDir())
	main := filepath.Join(base, "main")
	wt := filepath.Join(base, "wt")
	gitRun := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	os.MkdirAll(main, 0o755)
	gitRun(main, "init", "-q")
	os.WriteFile(filepath.Join(main, "README.md"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(main, ".env"), []byte("x"), 0o644)
	gitRun(main, "add", "README.md")
	gitRun(main, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-qm", "init")
	gitRun(main, "worktree", "add", "-q", wt)
	os.MkdirAll(filepath.Join(wt, "fresh"), 0o755)
	os.WriteFile(filepath.Join(wt, "fresh", "plan.md"), []byte("x"), 0o644)

	slash := filepath.ToSlash
	bad := slash(filepath.Join(main, "fresh", "plan.md"))
	cmd := func(c string) string {
		in, _ := json.Marshal(map[string]string{"command": c})
		return check(payload{ToolName: "Bash", ToolInput: in, Cwd: wt}, fakeEnv)
	}
	if r := cmd("cat '" + bad + "'"); !strings.Contains(r, "worktree") {
		t.Errorf("nonexistent main-clone path not blocked: %q", r)
	}
	msys := "/" + strings.ToLower(bad[:1]) + bad[2:]
	if r := cmd("sed -n 1,5p " + msys); r == "" {
		t.Errorf("/c/ form not detected: %s", msys)
	}
	in, _ := json.Marshal(map[string]string{"file_path": filepath.Join(main, "fresh", "plan.md")})
	if check(payload{ToolName: "Read", ToolInput: in, Cwd: wt}, fakeEnv) == "" {
		t.Error("Read to the main clone not blocked")
	}
	for _, ok := range []string{
		"cat " + slash(filepath.Join(main, ".env")),       // exists in the main one: on purpose
		"cd " + slash(main) + " && git worktree list",     // the main one itself
		"cat " + slash(filepath.Join(main, "no", "such")), // exists in neither
		"cat " + slash(filepath.Join(wt, "nuevo", "plan.md")),
	} {
		if r := cmd(ok); r != "" {
			t.Errorf("%q blocked: %s", ok, r)
		}
	}
	// In access position it still blocks.
	for _, c := range []string{
		"cd " + slash(filepath.Join(main, "fresh")),
		"Get-Content -Path '" + bad + "'",
		"git -C " + slash(filepath.Join(main, "fresh")) + " status",
		"node " + bad,
		"echo hello > " + bad,
		"echo hello >" + bad,
		"wc -l < '" + bad + "'",
		"ls && rg -n x " + bad,
	} {
		if r := cmd(c); r == "" {
			t.Errorf("%q not blocked", c)
		}
	}
	// Text, not access: it does not block (reported false positive and similar ones).
	for _, c := range []string{
		"Write-Output '" + bad + "'",
		"echo \"ver " + bad + "\"",
		"printf '%s\\n' " + bad,
		"git commit -m \"docs: " + bad + "\"",
		"git add -A && git commit -m '" + bad + "'",
		"git commit -F - <<'EOF'\nnote " + bad + "\nEOF",
		"$m = @'\n" + bad + "\n'@\nWrite-Output $m",
	} {
		if r := cmd(c); r != "" {
			t.Errorf("%q blocked: %s", c, r)
		}
	}
	in2, _ := json.Marshal(map[string]string{"command": "cat '" + bad + "'"})
	if r := check(payload{ToolName: "Bash", ToolInput: in2, Cwd: main}, fakeEnv); r != "" {
		t.Errorf("does not apply from the main clone: %s", r)
	}
}

func TestBinaryFailOpen(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	exe := filepath.Join(t.TempDir(), "bg.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	call := func(stdin string, envs ...string) (int, string, string) {
		cmd := exec.Command(exe)
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), envs...)
		var so, se strings.Builder
		cmd.Stdout, cmd.Stderr = &so, &se
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return code, so.String(), se.String()
	}
	block := `{"tool_name":"PowerShell","tool_input":{"command":"rg -n x e2e/*.spec.ts"},"cwd":"C:/"}`
	c, so, se := call(block)
	var out struct {
		HookSpecificOutput struct {
			HookEventName, PermissionDecision, PermissionDecisionReason string
		}
	}
	if err := json.Unmarshal([]byte(so), &out); c != 0 || se != "" || err != nil {
		t.Errorf("block: code=%d stdout=%q stderr=%q err=%v", c, so, se, err)
	}
	if h := out.HookSpecificOutput; h.HookEventName != "PreToolUse" || h.PermissionDecision != "deny" || !strings.HasPrefix(h.PermissionDecisionReason, "bash-guard: rg") {
		t.Errorf("block: unexpected decision %+v", h)
	}
	if c, so, se := call(block, "BASH_GUARD=off"); c != 0 || so != "" || se != "" {
		t.Errorf("BASH_GUARD=off: code=%d stdout=%q stderr=%q", c, so, se)
	}
	for _, in := range []string{"", "not json", `{"tool_name":"Bash","tool_input":{"command":"git status"}}`} {
		if c, so, se := call(in); c != 0 || so != "" || se != "" {
			t.Errorf("%q: code=%d stdout=%q stderr=%q", in, c, so, se)
		}
	}
}

// TestCorpus measures the rules against real commands from the journals.
// BASH_GUARD_CORPUS points to a jsonl with {tool, cmd, cwd, error, result}.
func TestCorpus(t *testing.T) {
	path := os.Getenv("BASH_GUARD_CORPUS")
	if path == "" {
		t.Skip("no BASH_GUARD_CORPUS")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	causes := []struct {
		name string
		re   *regexp.Regexp
	}{
		{"heredoc/quotes (unexpected EOF)", regexp.MustCompile(`unexpected EOF while looking for matching`)},
		{"rg with wildcard (os error 123)", regexp.MustCompile(`rg: [^\n]*\*[^\n]*os error 123`)},
		{"Store python", regexp.MustCompile(`Python was not found`)},
	}
	e := env{lookPath: exec.LookPath, windows: runtime.GOOS == "windows"}
	failed := map[string][2]int{}
	okTotal, okBlocked, errOther, errOtherBlocked := 0, 0, 0, 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var r struct {
			Tool, Cmd, Cwd, Result string
			Error                  bool
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		in, _ := json.Marshal(map[string]string{"command": r.Cmd})
		p := payload{ToolName: r.Tool, ToolInput: in, Cwd: r.Cwd}
		if r.Tool == "codex" {
			p.ToolName, p.TurnID = "Bash", "corpus"
		}
		reason := check(p, e)
		if !r.Error {
			okTotal++
			if reason != "" {
				okBlocked++
				t.Logf("FALSE POSITIVE %s: %s\n    %s", r.Tool, trunc(r.Cmd), reason)
			}
			continue
		}
		matched := false
		for _, c := range causes {
			if c.re.MatchString(r.Result) {
				v := failed[c.name]
				v[0]++
				if reason != "" {
					v[1]++
				} else {
					t.Logf("NOT BLOCKED (%s): %s", c.name, trunc(r.Cmd))
				}
				failed[c.name] = v
				matched = true
				break
			}
		}
		if !matched {
			errOther++
			if reason != "" {
				errOtherBlocked++
				t.Logf("blocks another failure: %s\n    %s", trunc(r.Cmd), reason)
			}
		}
	}
	for _, c := range causes {
		v := failed[c.name]
		t.Logf("%-36s blocks %d of %d", c.name, v[1], v[0])
	}
	t.Logf("other failures: blocks %d of %d", errOtherBlocked, errOther)
	t.Logf("successful commands: blocks %d of %d", okBlocked, okTotal)
}

func TestReadGuard(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, kb int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(strings.Repeat("x", kb*1024)), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	big, mid, small := mk("big.ts", 150), mk("mid.ts", 60), mk("small.ts", 10)
	img, pdf := mk("shot.png", 150), mk("doc.PDF", 150)
	read := func(in map[string]any) string {
		b, _ := json.Marshal(in)
		return check(payload{ToolName: "Read", ToolInput: b, Cwd: dir}, fakeEnv)
	}
	shell := func(tool, cmd string) string {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return check(payload{ToolName: tool, ToolInput: b, Cwd: dir}, fakeEnv)
	}
	slash := filepath.ToSlash
	// default limit 120 KB, no step budget
	t.Setenv("REARGENTICS_STEP_BUDGET", "")
	t.Setenv("READ_GUARD_KB", "")
	t.Setenv("READ_GUARD", "")
	for _, c := range []struct {
		name, got, want string
	}{
		{"Read big whole", read(map[string]any{"file_path": big}), "150 KB: read a range"},
		{"cat big", shell("Bash", "cat '"+slash(big)+"'"), "150 KB"},
		{"cat relative", shell("Bash", "cat big.ts"), "150 KB"},
		{"type big", shell("PowerShell", "type big.ts"), "150 KB"},
		{"Get-Content big", shell("PowerShell", "Get-Content big.ts"), "150 KB"},
		{"Get-Content -Path big", shell("PowerShell", "Get-Content -Path big.ts"), "150 KB"},
		{"gc big", shell("PowerShell", "gc "+slash(big)), "150 KB"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("%s: got %q, want contains %q", c.name, c.got, c.want)
		}
	}
	for _, c := range []struct{ name, got string }{
		{"Read with offset", read(map[string]any{"file_path": big, "offset": 10})},
		{"Read with limit", read(map[string]any{"file_path": big, "limit": 100})},
		{"Read offset 0", read(map[string]any{"file_path": big, "offset": 0, "limit": 50})},
		{"Read small", read(map[string]any{"file_path": small})},
		{"Read mid under 120", read(map[string]any{"file_path": mid})},
		{"Read missing", read(map[string]any{"file_path": filepath.Join(dir, "nope.ts")})},
		{"Read image", read(map[string]any{"file_path": img})},
		{"Read pdf", read(map[string]any{"file_path": pdf})},
		{"cat small", shell("Bash", "cat small.ts")},
		{"cat missing", shell("Bash", "cat nope.ts")},
		{"cat piped", shell("Bash", "cat big.ts | head -20")},
		{"cat redirect", shell("Bash", "cat big.ts > out.txt")},
		{"cat two files", shell("Bash", "cat big.ts small.ts")},
		{"cat -n", shell("Bash", "cat -n big.ts")},
		{"cat and more", shell("Bash", "cat big.ts && echo done")},
		{"cat stderr redirect", shell("Bash", "cat big.ts 2>&1")},
		{"cat glob", shell("Bash", "cat *.ts")},
		{"cat image", shell("Bash", "cat shot.png")},
		{"head", shell("Bash", "head -50 big.ts")},
		{"Get-Content TotalCount", shell("PowerShell", "Get-Content big.ts -TotalCount 50")},
		{"Get-Content Tail", shell("PowerShell", "Get-Content -Tail 50 big.ts")},
		{"Get-Content piped", shell("PowerShell", "Get-Content big.ts | Select-Object -First 5")},
		{"cat heredoc write", shell("Bash", "cat > big.ts <<'EOF'\nx\nEOF")},
	} {
		if c.got != "" {
			t.Errorf("%s blocked: %s", c.name, c.got)
		}
	}

	// step worker: 40 KB
	t.Setenv("REARGENTICS_STEP_BUDGET", "1000")
	if r := read(map[string]any{"file_path": mid}); !strings.Contains(r, "60 KB") {
		t.Errorf("step budget: 60 KB file not blocked: %q", r)
	}
	if r := shell("Bash", "cat mid.ts"); r == "" {
		t.Error("step budget: cat of 60 KB file not blocked")
	}
	if r := read(map[string]any{"file_path": small}); r != "" {
		t.Errorf("step budget: 10 KB file blocked: %s", r)
	}
	if r := read(map[string]any{"file_path": mid, "limit": 80}); r != "" {
		t.Errorf("step budget: ranged read blocked: %s", r)
	}

	// override beats the budget in both directions
	t.Setenv("READ_GUARD_KB", "200")
	if r := read(map[string]any{"file_path": big}); r != "" {
		t.Errorf("READ_GUARD_KB=200: 150 KB blocked: %s", r)
	}
	t.Setenv("READ_GUARD_KB", "5")
	if r := read(map[string]any{"file_path": small}); !strings.Contains(r, "10 KB") {
		t.Errorf("READ_GUARD_KB=5: 10 KB not blocked: %q", r)
	}
	t.Setenv("READ_GUARD_KB", "junk")
	if r := read(map[string]any{"file_path": small}); r != "" {
		t.Errorf("invalid READ_GUARD_KB falls back to the step limit: %s", r)
	}

	// READ_GUARD=off disables only these rules
	t.Setenv("READ_GUARD_KB", "")
	t.Setenv("READ_GUARD", "off")
	if r := read(map[string]any{"file_path": big}); r != "" {
		t.Errorf("READ_GUARD=off: Read blocked: %s", r)
	}
	if r := shell("Bash", "cat big.ts"); r != "" {
		t.Errorf("READ_GUARD=off: cat blocked: %s", r)
	}
	if r := shell("PowerShell", "rg -n x e2e/*.spec.ts"); r == "" {
		t.Error("READ_GUARD=off must not disable the existing rules")
	}
}

func trunc(s string) string {
	s = strings.ReplaceAll(s, "\n", `\n`)
	if len(s) > 140 {
		return s[:140] + "…"
	}
	return s
}
