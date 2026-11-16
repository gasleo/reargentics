// Command log is the event logger of Claude Code's time tracking, ported from
// ../log.js so as not to pay node's startup on every hook.
//
// It writes to events.jsonl, next to the executable, the same lines as log.js,
// byte for byte: report.js and topic.js read them and the format cannot
// change. For that it replicates JavaScript semantics where it matters:
// strings as UTF-16 units (the prompt trim can split a surrogate pair), the
// \s class of JS regexes, String.prototype.trim, Node's UTF-8 decoder (WHATWG)
// and JSON.stringify escaping.
//
// Same as log.js: it prints nothing (the stdout of a UserPromptSubmit hook is
// injected into the model's context), swallows any error and exits with 0.
//
// Known divergence: if session_id, cwd, source or reason arrive as a JSON
// value that is not a string (Claude Code always sends strings), they are
// written compacted as they came, not re-serialized as JS would.
//
// Build (the executable goes next to log.js, which stays as a fallback):
//
//	go build -trimpath -ldflags="-s -w" -o ../log.exe .
//
// Tests: `go test` compares against log.js with node; `LATENCY=1 go test -run
// Latency -v` measures latency and memory of both.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reargentics/internal/hookerr"
	"reargentics/internal/timedata"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const maxPromptChars = 300 // UTF-16 units, like String.prototype.slice

func main() {
	func() {
		defer func() {
			if r := recover(); r != nil { // deliberate silence
				hookerr.Record("timelog", fmt.Errorf("panic: %v", r))
			}
		}()
		if err := run(); err != nil {
			hookerr.Record("timelog", err)
		}
	}()
	os.Exit(0)
}

func run() error {
	base, err := timedata.Base()
	if err != nil {
		return err
	}

	event := "Unknown"
	if v, ok := arg("--event"); ok && v != "" {
		event = v
	}

	payload, isNull := parsePayload(readStdin())
	if isNull {
		return nil // log.js throws TypeError reading null.cwd and writes nothing
	}

	var cwd []byte // already serialized value
	cwdPath := ""  // the cwd as a path, to resolve the profile
	var branch []uint16
	hasBranch := false
	if raw, ok := payload["cwd"]; ok && truthy(raw) {
		cwd = appendValue(nil, raw)
		if s, isStr := jsonString(raw); isStr {
			cwdPath = string(utf16.Decode(s))
			branch, hasBranch = gitBranch(cwdPath)
		} // other type: path.resolve throws and gitBranch returns null
	} else {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		cwdPath = wd
		cwd = appendJSString(nil, toUTF16(wd))
		branch, hasBranch = gitBranch(wd)
	}

	now := time.Now().UTC()
	b := []byte(`{"ts":`)
	b = appendJSString(b, toUTF16(now.Format("2006-01-02T15:04:05.000Z")))
	b = append(b, `,"event":`...)
	b = appendJSString(b, toUTF16(event))
	b = append(b, `,"session":`...)
	b = appendOrNull(b, payload["session_id"])
	b = append(b, `,"cwd":`...)
	b = append(b, cwd...)
	b = append(b, `,"branch":`...)
	if hasBranch {
		b = appendJSString(b, branch)
	} else {
		b = append(b, "null"...)
	}

	// Only UserPromptSubmit carries the prompt text; we store it trimmed
	// because it is the best signal to reconstruct which ticket the stretch
	// belongs to.
	if s, ok := jsonString(payload["prompt"]); ok && len(s) > 0 {
		if len(s) > maxPromptChars {
			s = s[:maxPromptChars]
		}
		b = append(b, `,"prompt":`...)
		b = appendJSString(b, collapseSpace(s))
	}
	for _, k := range []string{"source", "reason"} {
		if raw, ok := payload[k]; ok && truthy(raw) {
			b = append(b, `,"`+k+`":`...)
			b = appendValue(b, raw)
		}
	}
	b = append(b, "}\n"...)

	path := timedata.EventsFile(base, timedata.ProfileFor(cwdPath), now)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// arg replicates process.argv.indexOf(name) + 1.
func arg(name string) (string, bool) {
	for i, a := range os.Args {
		if a == name {
			if i+1 < len(os.Args) {
				return os.Args[i+1], true
			}
			return "", false
		}
	}
	return "", false
}

func readStdin() string {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return ""
	}
	return decodeUTF8(data)
}

// parsePayload replicates JSON.parse(stdin || '{}') with fallback to {}. It
// returns the top-level fields (the last one wins on repeated keys) and says
// whether the payload is null. A map and not a struct: encoding/json structs
// match keys case-insensitively and JS does not.
func parsePayload(data string) (fields map[string]json.RawMessage, isNull bool) {
	if data == "" {
		data = "{}"
	}
	if !json.Valid([]byte(data)) {
		return nil, false
	}
	switch strings.TrimLeft(data, " \t\r\n")[0] {
	case 'n':
		return nil, true
	case '{':
		_ = json.Unmarshal([]byte(data), &fields)
	}
	return fields, false
}

// truthy replicates the boolean coercion of JS over a JSON value.
func truthy(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false // absent property: undefined
	}
	switch raw[0] {
	case 'n', 'f':
		return false
	case '"':
		return string(raw) != `""`
	case '{', '[', 't':
		return true
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	return err != nil || f != 0 // err: out of range, i.e. +-Infinity
}

func appendOrNull(b []byte, raw json.RawMessage) []byte {
	if !truthy(raw) {
		return append(b, "null"...)
	}
	return appendValue(b, raw)
}

// appendValue serializes a payload value: strings exactly like
// JSON.stringify, the rest compacted (see the divergence in the doc).
func appendValue(b []byte, raw json.RawMessage) []byte {
	if s, ok := jsonString(raw); ok {
		return appendJSString(b, s)
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return append(b, "null"...)
	}
	return append(b, buf.Bytes()...)
}

// jsonString decodes a JSON string literal to UTF-16 units, keeping the lone
// surrogates of \uXXXX escapes as JSON.parse does.
func jsonString(raw json.RawMessage) ([]uint16, bool) {
	if len(raw) < 2 || raw[0] != '"' {
		return nil, false
	}
	s := string(raw[1 : len(raw)-1])
	out := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c != '\\' {
			r, size := utf8.DecodeRuneInString(s[i:])
			out = utf16.AppendRune(out, r)
			i += size
			continue
		}
		switch s[i+1] {
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			u, _ := strconv.ParseUint(s[i+2:i+6], 16, 16)
			out = append(out, uint16(u))
			i += 6
			continue
		default: // " \ /
			out = append(out, uint16(s[i+1]))
		}
		i += 2
	}
	return out, true
}

// appendJSString writes s like JSON.stringify: short escapes for \b \f \n
// \r \t, \u00xx for the rest of the controls, \udxxx for lone surrogates,
// and everything else (U+2028, U+2029 and <>& included) unescaped.
func appendJSString(b []byte, s []uint16) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b = append(b, `\"`...)
		case c == '\\':
			b = append(b, `\\`...)
		case c == '\b':
			b = append(b, `\b`...)
		case c == '\f':
			b = append(b, `\f`...)
		case c == '\n':
			b = append(b, `\n`...)
		case c == '\r':
			b = append(b, `\r`...)
		case c == '\t':
			b = append(b, `\t`...)
		case c < 0x20:
			b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
		case utf16.IsSurrogate(rune(c)):
			if c < 0xDC00 && i+1 < len(s) && s[i+1] >= 0xDC00 && s[i+1] <= 0xDFFF {
				b = utf8.AppendRune(b, utf16.DecodeRune(rune(c), rune(s[i+1])))
				i++
			} else {
				b = append(b, '\\', 'u', hex[c>>12], hex[c>>8&0xF], hex[c>>4&0xF], hex[c&0xF])
			}
		default:
			b = utf8.AppendRune(b, rune(c))
		}
	}
	return append(b, '"')
}

// decodeUTF8 replicates Node's UTF-8 decoder (WHATWG): one U+FFFD per
// maximal invalid subpart, and the BOM is kept.
func decodeUTF8(p []byte) string {
	if utf8.Valid(p) {
		return string(p)
	}
	var sb strings.Builder
	for i := 0; i < len(p); {
		c := p[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		need, lower, upper := 0, byte(0x80), byte(0xBF)
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c >= 0xE0 && c <= 0xEF:
			need = 2
			if c == 0xE0 {
				lower = 0xA0
			} else if c == 0xED {
				upper = 0x9F
			}
		case c >= 0xF0 && c <= 0xF4:
			need = 3
			if c == 0xF0 {
				lower = 0x90
			} else if c == 0xF4 {
				upper = 0x8F
			}
		default:
			sb.WriteRune(utf8.RuneError)
			i++
			continue
		}
		j := i + 1
		for ; need > 0; need-- {
			if j >= len(p) || p[j] < lower || p[j] > upper {
				break
			}
			lower, upper = 0x80, 0xBF
			j++
		}
		if need > 0 {
			sb.WriteRune(utf8.RuneError) // the byte at j is reprocessed
		} else {
			sb.Write(p[i:j])
		}
		i = j
	}
	return sb.String()
}

// isJSSpace is the \s class of JS regexes, which trim() also uses.
func isJSSpace(c rune) bool {
	switch c {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return c >= 0x2000 && c <= 0x200A
}

// isLineTerminator are the characters the . of JS regexes does not match.
func isLineTerminator(c rune) bool {
	return c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029
}

func jsTrim(s string) string {
	return strings.TrimFunc(s, isJSSpace)
}

// collapseSpace replicates .replace(/\s+/g, ' ').
func collapseSpace(s []uint16) []uint16 {
	out := make([]uint16, 0, len(s))
	for i := 0; i < len(s); i++ {
		if !isJSSpace(rune(s[i])) {
			out = append(out, s[i])
			continue
		}
		out = append(out, ' ')
		for i+1 < len(s) && isJSSpace(rune(s[i+1])) {
			i++
		}
	}
	return out
}

func toUTF16(s string) []uint16 {
	return utf16.Encode([]rune(s))
}

// gitBranch is the current git branch, reading .git/HEAD by hand instead of
// spawning `git`. It supports worktrees, where .git is a file with
// "gitdir: <path>". ok=false is equivalent to log.js's null.
func gitBranch(cwd string) (branch []uint16, ok bool) {
	dir, err := filepath.Abs(cwd)
	if err != nil {
		return nil, false
	}
	for {
		dotGit := filepath.Join(dir, ".git")
		if fi, err := os.Stat(dotGit); err == nil {
			gitDir := dotGit
			if fi.Mode().IsRegular() {
				data, err := os.ReadFile(dotGit)
				if err != nil {
					return nil, false
				}
				m, ok := matchGitdir([]rune(decodeUTF8(data)))
				if !ok {
					return nil, false
				}
				gitDir = resolveFrom(dir, jsTrim(m))
			}
			data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			if err != nil {
				return nil, false
			}
			head := jsTrim(decodeUTF8(data))
			if ref, ok := matchHeadRef(head); ok {
				return toUTF16(ref), true
			}
			u := toUTF16(head) // detached HEAD -> short sha
			if len(u) > 12 {
				u = u[:12]
			}
			return u, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, false
		}
		dir = parent
	}
}

// matchGitdir replicates /gitdir:\s*(.+)/ with its backtracking: \s* can cross
// line breaks and, if .+ finds nothing after, it gives back spaces.
func matchGitdir(r []rune) (string, bool) {
	pat := []rune("gitdir:")
	for i := 0; i+len(pat) <= len(r); i++ {
		if string(r[i:i+len(pat)]) != string(pat) {
			continue
		}
		p := i + len(pat)
		k := p
		for k < len(r) && isJSSpace(r[k]) {
			k++
		}
		for j := k; j >= p; j-- {
			e := j
			for e < len(r) && !isLineTerminator(r[e]) {
				e++
			}
			if e > j {
				return string(r[j:e]), true
			}
		}
	}
	return "", false
}

// matchHeadRef replicates /^ref:\s*refs\/heads\/(.+)$/ (no m flag).
func matchHeadRef(s string) (string, bool) {
	if !strings.HasPrefix(s, "ref:") {
		return "", false
	}
	rest := strings.TrimLeftFunc(s[len("ref:"):], isJSSpace)
	name, ok := strings.CutPrefix(rest, "refs/heads/")
	if !ok || name == "" || strings.IndexFunc(name, isLineTerminator) >= 0 {
		return "", false
	}
	return name, true
}

// resolveFrom replicates Node's path.resolve(dir, p) on Windows.
func resolveFrom(dir, p string) string {
	switch {
	case p == "":
		return dir
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	case p[0] == '/' || p[0] == '\\': // root without a drive: dir's
		return filepath.Clean(filepath.VolumeName(dir) + p)
	}
	if vol := filepath.VolumeName(p); vol != "" { // "C:rel"
		if strings.EqualFold(vol, filepath.VolumeName(dir)) {
			return filepath.Join(dir, p[len(vol):])
		}
		abs, _ := filepath.Abs(p)
		return abs
	}
	return filepath.Join(dir, p)
}
