// Command commits queries the journal of commits and pushes written by the
// git hooks (~/.reargentics/data/commits/journal.jsonl, or $COMMITS_JOURNAL),
// ported from ../commits.js so it does not depend on node in the PATH.
// Meant for the daily.
//
// An amend or a rebase records the same work again under another hash: they
// are collapsed by (repo, author date) and the last version of the commit
// stays. `pushed` says whether that version traveled in some push. The day of
// a commit is that of its author date, in local time. The output is that of
// commits.js byte for byte; for that it replicates process.argv.indexOf,
// new Date(<value>), the local date, padEnd and slice in UTF-16 units,
// es-AR localeCompare and JSON.stringify.
//
// Usage (identical to commits.js):
//
//	commits                          today
//	commits --date 2026-10-13
//	commits --since 2026-10-06 --until 2026-10-10
//	commits --ticket ABC-123         (combinable with dates)
//	commits --repo acm-tenants-api
//	commits --all                    the whole history
//	commits --merges                 includes the "Merge ..." commits
//	commits --json
//
// Known divergences:
//   - new Date(<string>) accepts the ISO forms (see parseDate) but not the
//     loose formats of V8's legacy parser: those commits fall on the day
//     "NaN-NaN-NaN".
//   - localeCompare is approximated with a three-level collation that covers
//     ASCII, Latin-1 and combining accents like ICU es-AR.
//   - Where commits.js dies with a TypeError (repo, hash, ticket or authored
//     that are not strings, hashes that is not iterable) String() of the
//     value is used here.
//   - In --json, nested objects come out with sorted keys (integer ones
//     first) and not in insertion order; a lone escaped UTF-16 surrogate is
//     read as U+FFFD.
//
// Build (the executable goes next to commits.js, which stays as a fallback):
//
//	go build -trimpath -ldflags="-s -w" -o ../commits.exe .
//
// Tests: `go test` compares against commits.js with node.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"reargentics/internal/config"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type commitRow struct {
	date, ticketStr, authoredStr string
	ticket, repo, path, branch   any
	hash, subject, authored      any
	pushed                       bool
}

func main() {
	os.Exit(run())
}

func run() int {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	journal := config.JournalPath("COMMITS_JOURNAL")
	data, err := os.ReadFile(journal)
	if journal == "off" || err != nil {
		fmt.Fprintf(os.Stderr, "No journal at %s.\n", journal)
		return 1
	}
	var entries []any
	for _, l := range strings.Split(decodeUTF8(data), "\n") {
		if l == "" {
			continue
		}
		if v, ok := parseJSON(l); ok && truthy(v) {
			entries = append(entries, v)
		}
	}

	pushed := map[string]bool{}
	for _, e := range entries {
		if field(e, "event") != "push" {
			continue
		}
		switch hs := field(e, "hashes").(type) {
		case []any:
			for _, h := range hs {
				pushed[setKey(h)] = true
			}
		case string: // for...of over a string walks its characters
			for _, c := range hs {
				pushed[setKey(string(c))] = true
			}
		}
	}

	// The journal is append-only and ordered in time: the last line of each
	// key is the current version of the commit (Map.set keeps the position of
	// the first one).
	var keys []string
	byKey := map[string]any{}
	for _, e := range entries {
		if field(e, "event") != "commit" {
			continue
		}
		// The merges of a pull or of syncing branches are not work to report.
		subject := field(e, "subject")
		if !truthy(subject) {
			subject = ""
		}
		if !hasArg("--merges") && strings.HasPrefix(jsString(subject), "Merge ") {
			continue
		}
		key := jsString(field(e, "repo")) + "\t" + jsString(or(field(e, "authored"), field(e, "ts")))
		if _, ok := byKey[key]; !ok {
			keys = append(keys, key)
		}
		byKey[key] = e
	}

	today := dayKey(float64(time.Now().UnixMilli()))
	date, _ := arg("--date")
	sinceArg, _ := arg("--since")
	untilArg, _ := arg("--until")
	since, until := date, date
	if since == "" {
		since = sinceArg
	}
	if since == "" {
		since = today
		if hasArg("--all") {
			since = ""
		}
	}
	if until == "" {
		until = untilArg
	}
	if until == "" {
		until = today
		if hasArg("--all") || sinceArg != "" {
			until = "9999"
		}
	}
	ticket, _ := arg("--ticket")
	repo, _ := arg("--repo")

	var rows []commitRow
	for _, k := range keys {
		e := byKey[k]
		authored := or(field(e, "authored"), field(e, "ts"))
		t := field(e, "ticket")
		if !truthy(t) {
			t = ""
		}
		r := commitRow{date: dayKey(jsDate(authored)), ticket: t, ticketStr: jsString(t),
			repo: field(e, "repo"), path: field(e, "path"), branch: field(e, "branch"),
			hash: field(e, "hash"), subject: field(e, "subject"), authored: authored,
			authoredStr: jsString(authored), pushed: pushed[setKey(field(e, "hash"))]}
		if compareUTF16(r.date, since) < 0 || compareUTF16(r.date, until) > 0 ||
			ticket != "" && strings.ToLower(r.ticketStr) != strings.ToLower(ticket) ||
			repo != "" && !strings.Contains(strings.ToLower(jsString(r.repo)), strings.ToLower(repo)) {
			continue
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return localeCompare(rows[i].authoredStr, rows[j].authoredStr) < 0 })

	if hasArg("--json") {
		vals := make([]any, len(rows))
		for i, r := range rows {
			vals[i] = orderedObject{
				{"date", r.date}, {"ticket", r.ticket}, {"repo", r.repo}, {"path", r.path},
				{"branch", r.branch}, {"hash", r.hash}, {"subject", r.subject},
				{"authored", r.authored}, {"pushed", r.pushed}}
		}
		out.Write(appendJSON(nil, vals, ""))
		out.WriteString("\n")
		return 0
	}

	if len(rows) == 0 {
		fmt.Fprintln(out, "No commits for the requested filter.")
		return 0
	}

	day := ""
	for i, r := range rows {
		if i == 0 || r.date != day {
			day = r.date
			fmt.Fprintf(out, "\n%s\n", day)
		}
		t := r.ticketStr
		if !truthy(r.ticket) {
			t = "(ticketless)"
		}
		mark := " "
		if r.pushed {
			mark = "↑"
		}
		fmt.Fprintf(out, "  %s  %s %s %s  %s %s\n", sliceUTF16(r.authoredStr, 11, 16), padEnd(t, 12, " "),
			padEnd(jsString(r.repo), 28, " "), sliceUTF16(jsString(r.hash), 0, 8), mark, jsString(r.subject))
	}
	fmt.Fprintln(out, "\n↑ = pushed")
	return 0
}

// or replicates a || b.
func or(a, b any) any {
	if truthy(a) {
		return a
	}
	return b
}

// setKey replicates the SameValueZero equality of JS's Set for primitives;
// objects never match.
func setKey(v any) string {
	switch x := v.(type) {
	case string:
		return "s" + x
	case json.Number:
		return "n" + jsNumberString(numberValue(x))
	case bool, nil, undefined:
		return "p" + jsString(x)
	}
	return fmt.Sprintf("o%p", &v)
}

// sliceUTF16 replicates String.prototype.slice(start, end).
func sliceUTF16(s string, start, end int) string {
	u := toUTF16(s)
	start, end = min(start, len(u)), min(end, len(u))
	if start >= end {
		return ""
	}
	return string(utf16.Decode(u[start:end]))
}

// orderedObject is a JS object with its keys in insertion order.
type orderedObject []struct {
	k string
	v any
}

// appendJSON replicates JSON.stringify(v, null, 2) at indentation ind.
// undefined properties are omitted.
func appendJSON(b []byte, v any, ind string) []byte {
	inner := ind + "  "
	switch x := v.(type) {
	case nil, undefined:
		return append(b, "null"...)
	case bool:
		return strconv.AppendBool(b, x)
	case string:
		return appendJSString(b, toUTF16(x))
	case json.Number:
		return append(b, jsonNumber(numberValue(x))...)
	case []any:
		if len(x) == 0 {
			return append(b, "[]"...)
		}
		b = append(b, "[\n"...)
		for i, e := range x {
			b = append(b, inner...)
			b = appendJSON(b, e, inner)
			if i < len(x)-1 {
				b = append(b, ',')
			}
			b = append(b, '\n')
		}
		return append(append(b, ind...), ']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { // integer ones first, in numeric order
			ai, ae := arrayIndex(keys[i])
			bi, be := arrayIndex(keys[j])
			if ae != be {
				return ae
			}
			if ae {
				return ai < bi
			}
			return keys[i] < keys[j]
		})
		var o orderedObject
		for _, k := range keys {
			o = append(o, struct {
				k string
				v any
			}{k, x[k]})
		}
		return appendJSON(b, o, ind)
	case orderedObject:
		var present orderedObject
		for _, p := range x {
			if _, u := p.v.(undefined); !u {
				present = append(present, p)
			}
		}
		if len(present) == 0 {
			return append(b, "{}"...)
		}
		b = append(b, "{\n"...)
		for i, p := range present {
			b = append(b, inner...)
			b = appendJSString(b, toUTF16(p.k))
			b = append(b, ": "...)
			b = appendJSON(b, p.v, inner)
			if i < len(present)-1 {
				b = append(b, ',')
			}
			b = append(b, '\n')
		}
		return append(append(b, ind...), '}')
	}
	return append(b, "null"...)
}

func arrayIndex(k string) (uint64, bool) {
	n, err := strconv.ParseUint(k, 10, 32)
	return n, err == nil && n < math.MaxUint32 && strconv.FormatUint(n, 10) == k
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

func parseJSON(s string) (any, bool) {
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF { // garbage after the value
		return nil, false
	}
	return v, true
}

// ---- JavaScript semantics (same in ../report/main.go) ---------------------

// undefined is the value of an absent property.
type undefined struct{}

// field replicates r.key over a JSON.parse value.
func field(v any, key string) any {
	if m, ok := v.(map[string]any); ok {
		if x, ok := m[key]; ok {
			return x
		}
	}
	return undefined{}
}

// truthy replicates the boolean coercion of JS.
func truthy(v any) bool {
	switch x := v.(type) {
	case undefined, nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		n := numberValue(x)
		return n != 0 && !math.IsNaN(n)
	}
	return true
}

func numberValue(n json.Number) float64 {
	f, _ := strconv.ParseFloat(string(n), 64) // out of range: +-Inf or 0, like JS
	return f
}

// jsString replicates String(v) for the values JSON.parse can give.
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
	case math.IsNaN(f):
		return "NaN"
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

// jsonNumber replicates JSON.stringify of a number: non-finite is null.
func jsonNumber(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	return jsNumberString(f)
}

var decimalRe = regexp.MustCompile(`^[+-]?(?:Infinity|(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)$`)

// jsNumber replicates Number(s).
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
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// jsDate replicates new Date(v).getTime() for the JSON.parse values.
func jsDate(v any) float64 {
	var ms float64
	switch x := v.(type) {
	case undefined:
		return math.NaN()
	case nil:
		ms = 0
	case bool:
		if x {
			ms = 1
		}
	case json.Number:
		ms = numberValue(x)
	default:
		t, ok := parseDate(jsString(x))
		if !ok {
			return math.NaN()
		}
		ms = float64(t.Unix())*1000 + float64(t.Nanosecond()/1e6)
	}
	if math.IsNaN(ms) || math.Abs(ms) > 8.64e15 { // TimeClip
		return math.NaN()
	}
	return math.Trunc(ms) + 0
}

func localTime(ms float64) time.Time {
	return time.UnixMilli(int64(ms)).In(time.Local)
}

// dayKey: local date YYYY-MM-DD; an invalid date gives "NaN-NaN-NaN".
func dayKey(ms float64) string {
	if math.IsNaN(ms) {
		return "NaN-NaN-NaN"
	}
	return localTime(ms).Format("2006-01-02")
}

var isoRe = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d\d)(?:-(\d\d))?)?(?:[Tt ](\d\d):(\d\d)(?::(\d\d)(?:\.(\d+))?)?([Zz]|[+-]\d\d:?\d\d)?)?$`)

// parseDate replicates new Date(s) for the ISO forms V8 accepts. Copied from
// ../topic/main.go.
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

func toUTF16(s string) []uint16 {
	return utf16.Encode([]rune(s))
}

// compareUTF16 replicates the string comparison of JS (< and >), which goes
// by UTF-16 units and not by bytes.
func compareUTF16(a, b string) int {
	x, y := toUTF16(a), toUTF16(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1
			}
			return 1
		}
	}
	return len(x) - len(y)
}

// padEnd replicates JS's: the length is measured in UTF-16 units.
func padEnd(s string, n int, pad string) string {
	if l := len(toUTF16(s)); l < n {
		return s + strings.Repeat(pad, n-l)
	}
	return s
}

// appendJSString writes s like JSON.stringify. Copied from ../logger/main.go.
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

// decodeUTF8 replicates Node's UTF-8 decoder (WHATWG). Copied from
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

// ---- localeCompare (ICU, es-AR) ---------------------------------------------

// collElem is a collation element: primary weight (base letter or symbol),
// secondary (accent) and tertiary (uppercase). Primary 0 with secondary 0 is
// completely ignorable (controls).
type collElem struct{ p, s, t int }

// ICU order for whitespace, punctuation and symbols, before the digits.
const punctOrder = "\t\n\v\f\r _-,;:!¡?¿.·'\"«»()[]{}@*/\\&#%`´^¨°+<=>|~$"

// Combining accents in ICU's secondary order.
var accents = map[rune]int{0x301: 2, 0x300: 3, 0x302: 4, 0x30A: 5, 0x308: 6, 0x303: 7, 0x327: 8}

// Precomposed Latin-1 letters: base and combining accent.
var precomposed = map[rune][2]rune{}

func init() {
	add := func(chars string, base rune, mark rune) {
		for _, c := range chars {
			b := base
			if unicode.IsUpper(c) {
				b = unicode.ToUpper(base)
			}
			precomposed[c] = [2]rune{b, mark}
		}
	}
	add("áÁ", 'a', 0x301)
	add("àÀ", 'a', 0x300)
	add("âÂ", 'a', 0x302)
	add("åÅ", 'a', 0x30A)
	add("äÄ", 'a', 0x308)
	add("ãÃ", 'a', 0x303)
	add("éÉ", 'e', 0x301)
	add("èÈ", 'e', 0x300)
	add("êÊ", 'e', 0x302)
	add("ëË", 'e', 0x308)
	add("íÍ", 'i', 0x301)
	add("ìÌ", 'i', 0x300)
	add("îÎ", 'i', 0x302)
	add("ïÏ", 'i', 0x308)
	add("óÓ", 'o', 0x301)
	add("òÒ", 'o', 0x300)
	add("ôÔ", 'o', 0x302)
	add("öÖ", 'o', 0x308)
	add("õÕ", 'o', 0x303)
	add("úÚ", 'u', 0x301)
	add("ùÙ", 'u', 0x300)
	add("ûÛ", 'u', 0x302)
	add("üÜ", 'u', 0x308)
	add("ýÝ", 'y', 0x301)
	add("ÿ", 'y', 0x308)
	add("çÇ", 'c', 0x327)
}

func collElems(s string) []collElem {
	var out []collElem
	letter := func(c rune) collElem {
		t := 1
		if unicode.IsUpper(c) {
			t = 2
		}
		l := unicode.ToLower(c)
		p := 3000000 + int(l-'a')*2
		if l > 'n' {
			p += 2
		}
		if l == 'ñ' { // in es the ñ is its own letter, after n
			p = 3000000 + int('n'-'a')*2 + 2
		}
		return collElem{p, 1, t}
	}
	for _, c := range s {
		switch {
		case c < 0x20 && !strings.ContainsRune("\t\n\v\f\r", c), c >= 0x7F && c <= 0x9F:
			// completely ignorable
		case accents[c] != 0:
			out = append(out, collElem{0, accents[c], 1})
		case strings.ContainsRune(punctOrder, c):
			out = append(out, collElem{100 + strings.IndexRune(punctOrder, c), 1, 1})
		case c == 0xA0:
			out = append(out, collElem{100 + strings.IndexRune(punctOrder, ' '), 1, 2})
		case c >= '0' && c <= '9':
			out = append(out, collElem{2000000 + int(c-'0'), 1, 1})
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == 'ñ', c == 'Ñ':
			out = append(out, letter(c))
		case c == 'ª':
			out = append(out, collElem{letter('a').p, 1, 3})
		case c == 'º':
			out = append(out, collElem{letter('o').p, 1, 3})
		case precomposed[c] != [2]rune{}:
			pc := precomposed[c]
			out = append(out, letter(pc[0]), collElem{0, accents[pc[1]], 1})
		case unicode.IsPunct(c) || unicode.IsSymbol(c) || unicode.IsSpace(c):
			out = append(out, collElem{1000 + int(c), 1, 1}) // approximate: after the known ones, before the digits
		default:
			out = append(out, collElem{4000000 + int(c), 1, 1})
		}
	}
	return out
}

// localeCompare compares by level: all the primaries first, then the
// secondaries and finally the tertiaries, like ICU.
func localeCompare(a, b string) int {
	ea, eb := collElems(a), collElems(b)
	for level := 0; level < 3; level++ {
		wa, wb := weights(ea, level), weights(eb, level)
		for i := 0; i < len(wa) && i < len(wb); i++ {
			if wa[i] != wb[i] {
				if wa[i] < wb[i] {
					return -1
				}
				return 1
			}
		}
		if len(wa) != len(wb) {
			if len(wa) < len(wb) {
				return -1
			}
			return 1
		}
	}
	return 0
}

func weights(es []collElem, level int) []int {
	var w []int
	for _, e := range es {
		switch {
		case level == 0 && e.p != 0:
			w = append(w, e.p)
		case level == 1 && e.s != 0:
			w = append(w, e.s)
		case level == 2 && e.s != 0:
			w = append(w, e.t)
		}
	}
	return w
}
