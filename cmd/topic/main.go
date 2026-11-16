// Command topic marks a topic/ticket change in the time-tracking timeline,
// ported from ../topic.js so it does not depend on node being in the PATH.
//
// It writes to topics.jsonl, next to the executable, the same lines as
// topic.js, byte for byte: report.js reads them and the format cannot change.
// To do that it replicates the JavaScript semantics where they matter:
// process.argv.indexOf, the Number() coercion in --list, the parsing of
// new Date(<ISO>) and the escaping of JSON.stringify.
//
// Usage (identical to topic.js):
//
//	topic "ABC-123" [--note "description"] [--at <ISO>]
//	topic --list [N]
//
// Known divergences:
//   - --at accepts the ISO forms of new Date (date alone in UTC, date and time
//     without offset in local time, T or space, Z or offset with or without
//     ":", hour 24, day that overflows the month) but not the loose formats of
//     V8's legacy parser ("Nov 10 2026", "2026/11/10"): those exit with an
//     error and exit 1.
//   - With an invalid --at topic.js dies with the RangeError stack; here only
//     "RangeError: Invalid time value" is printed, also with exit 1.
//   - In --list, a ts, topic or note that is not a string is converted like
//     JS String() for whatever JSON.parse can produce (numbers, null,
//     booleans, objects, arrays).
//
// Build (the executable goes next to topic.js, which stays as a fallback):
//
//	go build -trimpath -ldflags="-s -w" -o ../topic.exe .
//
// Tests: `go test` compares against topic.js with node.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reargentics/internal/timedata"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const usage = `usage: node topic.js "<ticket-or-topic>" [--note "..."] [--at <ISO>]`

func main() {
	os.Exit(run())
}

func run() int {
	base, err := timedata.Base()
	if err != nil {
		return fail(err)
	}

	if hasArg("--list") {
		v, _ := arg("--list")
		n := jsNumber(v)
		if math.IsNaN(n) || n == 0 { // Number(...) || 20
			n = 20
		}
		var all []any
		files := timedata.TopicFiles(base, "")
		for _, f := range files {
			all = append(all, readTopics(f)...)
		}
		if len(files) > 1 { // several profiles: interleaved by ts
			sort.SliceStable(all, func(i, j int) bool { return jsString(field(all[i], "ts")) < jsString(field(all[j], "ts")) })
		}
		for _, r := range sliceFrom(all, -n) {
			line := jsString(field(r, "ts")) + "  " + jsString(field(r, "topic"))
			if note := field(r, "note"); truthy(note) {
				line += "  — " + jsString(note)
			}
			fmt.Println(line)
		}
		return 0
	}

	if len(os.Args) < 2 || os.Args[1] == "" || strings.HasPrefix(os.Args[1], "--") {
		fmt.Fprintln(os.Stderr, usage)
		return 1
	}
	topic := os.Args[1]

	ts := time.Now()
	if at, _ := arg("--at"); at != "" {
		t, ok := parseDate(at)
		if !ok {
			fmt.Fprintln(os.Stderr, "RangeError: Invalid time value")
			return 1
		}
		ts = t
	}
	tsStr := isoString(ts)
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err)
	}

	b := []byte(`{"ts":`)
	b = appendJSString(b, toUTF16(tsStr))
	b = append(b, `,"topic":`...)
	b = appendJSString(b, toUTF16(topic))
	if note, _ := arg("--note"); note != "" { // || undefined: JSON.stringify omits it
		b = append(b, `,"note":`...)
		b = appendJSString(b, toUTF16(note))
	}
	b = append(b, `,"cwd":`...)
	b = appendJSString(b, toUTF16(cwd))
	b = append(b, "}\n"...)

	topics := timedata.TopicsFile(base, timedata.ProfileFor(cwd))
	if err := os.MkdirAll(filepath.Dir(topics), 0o777); err != nil {
		return fail(err)
	}
	f, err := os.OpenFile(topics, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return fail(err)
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}
	fmt.Printf("topic: %s @ %s\n", topic, tsStr)
	return 0
}

// fail stands in for node's uncaught exception: message and exit 1.
func fail(err error) int {
	fmt.Fprintln(os.Stderr, "Error:", err)
	return 1
}

func hasArg(name string) bool {
	_, found := argIndex(name)
	return found
}

func argIndex(name string) (int, bool) {
	for i, a := range os.Args {
		if a == name {
			return i, true
		}
	}
	return 0, false
}

// arg replicates process.argv[process.argv.indexOf(name) + 1].
func arg(name string) (string, bool) {
	i, found := argIndex(name)
	if !found || i+1 >= len(os.Args) {
		return "", false
	}
	return os.Args[i+1], true
}

// readTopics replicates split('\n').filter(Boolean), JSON.parse with a
// fallback to null and .filter(Boolean).
func readTopics(path string) []any {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []any
	for _, l := range strings.Split(decodeUTF8(data), "\n") {
		if l == "" {
			continue
		}
		d := json.NewDecoder(strings.NewReader(l))
		d.UseNumber()
		var v any
		if d.Decode(&v) != nil {
			continue
		}
		if _, err := d.Token(); err != io.EOF { // garbage after the value
			continue
		}
		if truthy(v) {
			out = append(out, v)
		}
	}
	return out
}

// sliceFrom replicates Array.prototype.slice(start).
func sliceFrom(rows []any, start float64) []any {
	n := float64(len(rows))
	start = math.Trunc(start)
	if start < 0 {
		start = math.Max(n+start, 0)
	} else {
		start = math.Min(start, n)
	}
	return rows[int(start):]
}

// undefined is the value of a missing property.
type undefined struct{}

// field replicates r.key on a JSON.parse value: only objects have own
// fields (a string has .length, but none of these keys).
func field(v any, key string) any {
	if m, ok := v.(map[string]any); ok {
		if x, ok := m[key]; ok {
			return x
		}
	}
	return undefined{}
}

// truthy replicates JS boolean coercion.
func truthy(v any) bool {
	switch x := v.(type) {
	case undefined, nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		return numberValue(x) != 0
	}
	return true
}

func numberValue(n json.Number) float64 {
	f, _ := strconv.ParseFloat(string(n), 64) // out of range: +-Inf or 0, as in JS
	return f
}

// jsString replicates String(v) for the values JSON.parse can produce.
func jsString(v any) string {
	switch x := v.(type) {
	case undefined:
		return "undefined"
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case string:
		return x
	case json.Number:
		return jsNumberString(numberValue(x))
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// jsNumberString replicates Number.prototype.toString() in base 10.
func jsNumberString(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	if a := math.Abs(f); a >= 1e-6 && a < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	mant, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	return mant + "e" + exp[:1] + strings.TrimLeft(exp[1:], "0") // e-07 -> e-7
}

var decimalRe = regexp.MustCompile(`^[+-]?(?:Infinity|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)$`)

// jsNumber replicates Number(s): JS whitespace around, "" is 0, unsigned
// 0x/0o/0b prefixes, signed Infinity and decimals; the rest is NaN.
func jsNumber(s string) float64 {
	s = strings.TrimFunc(s, isJSSpace)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[s[1]]
		if base != 0 {
			f := 0.0
			for _, c := range s[2:] {
				d, err := strconv.ParseUint(string(c), base, 8)
				if err != nil {
					return math.NaN()
				}
				f = f*float64(base) + float64(d)
			}
			return f
		}
	}
	if !decimalRe.MatchString(s) {
		return math.NaN()
	}
	if strings.HasSuffix(s, "Infinity") {
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	f, _ := strconv.ParseFloat(s, 64) // out of range: +-Inf or 0, as in JS
	return f
}

var isoRe = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d\d)(?:-(\d\d))?)?(?:[Tt ](\d\d):(\d\d)(?::(\d\d)(?:\.(\d+))?)?([Zz]|[+-]\d\d:?\d\d)?)?$`)

// parseDate replicates new Date(s) for the ISO forms V8 accepts: date alone
// in UTC (except with whitespace around it, which sends it to the legacy
// parser and leaves it in local time), date and time without offset in local
// time, fraction of any length truncated to milliseconds, day up to 31 even if
// it overflows the month, and 24:00 as midnight of the next day.
func parseDate(s string) (time.Time, bool) {
	trimmed := strings.TrimFunc(s, isJSSpace)
	m := isoRe.FindStringSubmatch(trimmed)
	if m == nil || m[1] == "-000000" {
		return time.Time{}, false
	}
	num := func(x string, def int) int {
		if x == "" {
			return def
		}
		n, _ := strconv.Atoi(x)
		return n
	}
	year := num(strings.TrimPrefix(m[1], "+"), 0)
	month, day := num(m[2], 1), num(m[3], 1)
	hour, min, sec := num(m[4], 0), num(m[5], 0), num(m[6], 0)
	ms := 0
	if m[7] != "" {
		ms = num((m[7] + "00")[:3], 0)
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || min > 59 || sec > 59 ||
		hour > 24 || hour == 24 && (min != 0 || sec != 0 || ms != 0) {
		return time.Time{}, false
	}
	loc := time.UTC
	switch zone := m[8]; {
	case zone == "Z" || zone == "z":
	case zone != "":
		off := strings.ReplaceAll(zone[1:], ":", "")
		oh, om := num(off[:2], 0), num(off[2:], 0)
		if oh > 23 || om > 59 {
			return time.Time{}, false
		}
		secs := oh*3600 + om*60
		if zone[0] == '-' {
			secs = -secs
		}
		loc = time.FixedZone("", secs)
	case m[4] != "" || trimmed != s:
		loc = time.Local
	}
	return time.Date(year, time.Month(month), day, hour, min, sec, ms*1e6, loc), true
}

// isoString replicates Date.prototype.toISOString().
func isoString(t time.Time) string {
	t = t.UTC()
	y := t.Year()
	year := fmt.Sprintf("%04d", y)
	if y < 0 || y > 9999 {
		sign := "+"
		if y < 0 {
			sign, y = "-", -y
		}
		year = fmt.Sprintf("%s%06d", sign, y)
	}
	return year + t.Format("-01-02T15:04:05.000Z")
}

func toUTF16(s string) []uint16 {
	return utf16.Encode([]rune(s))
}

// appendJSString writes s like JSON.stringify: short escapes for \b \f \n
// \r \t, \u00xx for the rest of the controls, \udxxx for lone surrogates,
// and everything else (U+2028, U+2029 and <>& included) unescaped.
// Copied from ../logger/main.go.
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
// invalid maximal subpart, and the BOM is kept. Copied from
// ../logger/main.go.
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
