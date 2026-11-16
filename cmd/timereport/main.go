// Command report computes the time spent per topic/ticket from events.jsonl
// + topics.jsonl (and the commit journal), ported from ../report.js so it
// does not depend on node in the PATH.
//
// It reads config.json, events.jsonl and topics.jsonl next to the executable,
// and the journal at ~/.reargentics/data/commits/journal.jsonl (or
// $COMMITS_JOURNAL, "off" turns it off; a relative path is resolved next to
// the executable, as in report.js). The output is that of report.js byte for
// byte, and for that it replicates JavaScript semantics where it matters:
// process.argv.indexOf, new Date(<value>), the local date, Math.round,
// toFixed, padEnd in UTF-16 units, es-AR localeCompare and JSON.stringify.
//
// Usage (identical to report.js):
//
//	report [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--topic X]
//	       [--by-day] [--csv output.csv] [--json] [--no-git]
//
// Known divergences:
//   - new Date(<string>) accepts the ISO forms (see parseDate) but not the
//     loose formats of V8's legacy parser: those events are discarded.
//   - localeCompare is approximated with a three-level collation that covers
//     ASCII, Latin-1 and combining accents like ICU es-AR; the rest of the
//     characters are ordered by code point.
//   - A broken JSON in config.json or a --csv that cannot be written exit
//     with exit 1 and one line on stderr, instead of node's stack.
//   - A lone escaped UTF-16 surrogate in a topic (\ud83d) is read as U+FFFD:
//     in --json that character comes out and not the escape.
//
// Build (the executable goes next to report.js, which stays as a fallback):
//
//	go build -trimpath -ldflags="-s -w" -o ../report.exe .
//
// Tests: `go test` compares against report.js with node.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/timedata"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const unclassified = "(unclassified)"

type event struct {
	t      float64
	git    bool
	ticket any
	event  any
	prompt any
}

type marker struct {
	t     float64
	topic string
}

type row struct {
	date, topic string
	minutes     float64
}

func main() {
	os.Exit(run())
}

func run() int {
	base, err := timedata.Base()
	if err != nil {
		return fail(err)
	}
	if i, ok := argIndexOf("--migrate"); ok {
		if i+2 >= len(os.Args) {
			fmt.Fprintln(os.Stderr, "usage: timereport --migrate <events.jsonl> <topics.jsonl>")
			return 1
		}
		return migrate(base, os.Args[i+1], os.Args[i+2])
	}
	dir := timedata.SettingsDir(base)
	only, _ := arg("--profile")
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	cfg := map[string]any{"idleMinutes": json.Number("15"), "wrapupMinutes": json.Number("2"), "roundToMinutes": json.Number("1")}
	if data, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		v, ok := parseJSON(decodeUTF8(data))
		if !ok {
			fmt.Fprintln(os.Stderr, "SyntaxError: config.json is not valid JSON")
			return 1
		}
		if m, ok := v.(map[string]any); ok { // Object.assign ignores what is not an object
			for k, x := range m {
				cfg[k] = x
			}
		}
	}

	journal := config.JournalPath("COMMITS_JOURNAL")
	var events []event
	var eventRows []any
	for _, f := range timedata.EventFiles(base, only) {
		eventRows = append(eventRows, readJsonl(dir, f)...)
	}
	for _, v := range eventRows {
		m, ok := v.(map[string]any)
		if !ok { // the spread of something that is not an object leaves no ts
			continue
		}
		events = append(events, event{t: jsDate(field(m, "ts")), git: truthy(field(m, "git")),
			ticket: field(m, "ticket"), event: field(m, "event"), prompt: field(m, "prompt")})
	}
	if !hasArg("--no-git") && journal != "off" {
		for _, v := range readJsonl(dir, journal) {
			ev := field(v, "event")
			if ev != "commit" && ev != "push" {
				continue
			}
			ticket := field(v, "ticket")
			if !truthy(ticket) {
				ticket = nil
			}
			events = append(events, event{t: jsDate(field(v, "ts")), git: true, ticket: ticket, event: "git:" + ev.(string)})
		}
	}
	events = filterFinite(events)
	sort.SliceStable(events, func(i, j int) bool { return events[i].t < events[j].t })

	var topics []marker
	var topicRows []any
	for _, f := range timedata.TopicFiles(base, only) {
		topicRows = append(topicRows, readJsonl(dir, f)...)
	}
	for _, v := range topicRows {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if t := jsDate(field(m, "ts")); !math.IsNaN(t) {
			topics = append(topics, marker{t, jsString(field(m, "topic"))})
		}
	}
	sort.SliceStable(topics, func(i, j int) bool { return topics[i].t < topics[j].t })

	// Topic in effect at instant t: the last marker with ts <= t.
	topicAt := func(t float64) string {
		cur := unclassified
		for _, m := range topics {
			if m.t > t {
				break
			}
			cur = m.topic
		}
		return cur
	}

	var keys []string // insertion order of report.js's Map
	buckets := map[string]float64{}
	// fixed: forced topic (a commit's ticket); otherwise the marker in effect rules.
	credit := func(from, to float64, fixed any) {
		if to <= from {
			return
		}
		for a := from; a < to; {
			b := math.Min(to, nextMidnight(a))
			if !truthy(fixed) {
				for _, m := range topics {
					if m.t > a {
						b = math.Min(b, m.t)
						break
					}
				}
			}
			topic := ""
			if truthy(fixed) {
				topic = jsString(fixed)
			} else {
				topic = topicAt(a)
			}
			key := dayKey(a) + "\t" + topic
			if _, ok := buckets[key]; !ok {
				keys = append(keys, key)
			}
			buckets[key] += b - a
			a = b
		}
	}

	idle := toNumber(cfg["idleMinutes"]) * 60000
	wrapup := toNumber(cfg["wrapupMinutes"]) * 60000
	taskCap := 90.0
	if c := field(cfg, "taskNotificationCapMinutes"); truthy(c) {
		taskCap = toNumber(c)
	}
	taskCap *= 60000

	for i, cur := range events {
		var next *event
		gap := math.Inf(1)
		if i+1 < len(events) {
			next = &events[i+1]
			gap = next.t - cur.t
		}
		var gitTicket any
		if cur.git && next != nil && next.git {
			gitTicket = next.ticket
		}
		switch {
		case gap <= idle:
			credit(cur.t, next.t, gitTicket)
		case isTaskNotification(next):
			credit(cur.t, cur.t+math.Min(gap, taskCap), nil)
		default:
			var fixed any
			if cur.git {
				fixed = cur.ticket
			}
			credit(cur.t, cur.t+wrapup, fixed)
		}
	}

	// ---- filters and output -------------------------------------------------

	since, _ := arg("--since")
	until, _ := arg("--until")
	onlyTopic, _ := arg("--topic")

	var rows []row
	for _, k := range keys {
		parts := strings.Split(k, "\t") // const [date, topic] = key.split('\t')
		r := row{date: parts[0], topic: parts[1], minutes: buckets[k] / 60000}
		if since != "" && compareUTF16(r.date, since) < 0 ||
			until != "" && compareUTF16(r.date, until) > 0 ||
			onlyTopic != "" && !strings.Contains(strings.ToLower(r.topic), strings.ToLower(onlyTopic)) {
			continue
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].date == rows[j].date {
			return localeCompare(rows[i].topic, rows[j].topic) < 0
		}
		return compareUTF16(rows[i].date, rows[j].date) < 0
	})

	step := 1.0
	if s := field(cfg, "roundToMinutes"); truthy(s) {
		step = toNumber(s)
	}
	round := func(m float64) float64 { return jsRound(m/step) * step }
	format := func(m float64) string {
		t := round(m)
		h := math.Floor(t / 60)
		min := jsRound(math.Mod(t, 60))
		if h > 0 {
			return jsNumberString(h) + "h " + jsNumberString(min) + "m"
		}
		return jsNumberString(min) + "m"
	}

	if hasArg("--json") {
		if len(rows) == 0 {
			fmt.Fprintln(out, "[]")
			return 0
		}
		b := []byte("[\n")
		for i, r := range rows {
			b = append(b, "  {\n    \"date\": "...)
			b = appendJSString(b, toUTF16(r.date))
			b = append(b, ",\n    \"topic\": "...)
			b = appendJSString(b, toUTF16(r.topic))
			b = append(b, ",\n    \"minutes\": "...)
			b = append(b, jsonNumber(round(r.minutes))...)
			b = append(b, "\n  }"...)
			if i < len(rows)-1 {
				b = append(b, ',')
			}
			b = append(b, '\n')
		}
		b = append(b, "]\n"...)
		out.Write(b)
		return 0
	}

	if csvPath, _ := arg("--csv"); csvPath != "" {
		var sb strings.Builder
		sb.WriteString("date,topic,minutes,hours\n")
		for _, r := range rows {
			min := round(r.minutes)
			fmt.Fprintf(&sb, "%s,\"%s\",%s,%s\n", r.date, strings.ReplaceAll(r.topic, `"`, `""`),
				jsNumberString(min), toFixed(min/60, 2))
		}
		if err := os.WriteFile(csvPath, []byte(sb.String()), 0o666); err != nil {
			return fail(err)
		}
		fmt.Fprintf(out, "CSV written: %s (%d rows)\n", csvPath, len(rows))
		return 0
	}

	if len(rows) == 0 {
		fmt.Fprintln(out, "No data for the requested range.")
		return 0
	}

	if hasArg("--by-day") {
		day := ""
		for i, r := range rows {
			if i == 0 || r.date != day {
				day = r.date
				fmt.Fprintf(out, "\n%s\n", day)
			}
			fmt.Fprintf(out, "  %s %s\n", padEnd(r.topic, 34, " "), padStart(format(r.minutes), 8))
		}
	} else {
		var order []string
		byTopic := map[string]float64{}
		for _, r := range rows {
			if _, ok := byTopic[r.topic]; !ok {
				order = append(order, r.topic)
			}
			byTopic[r.topic] += r.minutes
		}
		sort.SliceStable(order, func(i, j int) bool { return byTopic[order[i]] > byTopic[order[j]] })
		for _, topic := range order {
			fmt.Fprintf(out, "%s %s\n", padEnd(topic, 34, " "), padStart(format(byTopic[topic]), 8))
		}
	}

	total := 0.0
	for _, r := range rows {
		total += r.minutes
	}
	fmt.Fprintf(out, "%s --------\n", padEnd("", 34, "-"))
	fmt.Fprintf(out, "%s %s\n", padEnd("TOTAL", 34, " "), padStart(format(total), 8))
	return 0
}

// fail stands in for node's uncaught exception: message and exit 1.
func fail(err error) int {
	fmt.Fprintln(os.Stderr, "Error:", err)
	return 1
}

func filterFinite(events []event) []event {
	out := events[:0]
	for _, e := range events {
		if !math.IsNaN(e.t) && !math.IsInf(e.t, 0) {
			out = append(out, e)
		}
	}
	return out
}

// isTaskNotification: a prompt that starts with <task-notification> proves
// the user was in session waiting for a long agent/tool, and the previous gap
// is counted whole even if it exceeds idleMinutes.
func isTaskNotification(e *event) bool {
	if e == nil || e.event != "UserPromptSubmit" {
		return false
	}
	p, ok := e.prompt.(string)
	return ok && strings.HasPrefix(strings.TrimLeftFunc(p, isJSSpace), "<task-notification>")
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

// readJsonl replicates report.js's readJsonl: relative path next to the script,
// split('\n').filter(Boolean), JSON.parse with fallback to null and
// .filter(Boolean).
func readJsonl(dir, file string) []any {
	p := file
	if !filepath.IsAbs(p) && !strings.HasPrefix(p, `\`) && !strings.HasPrefix(p, "/") { // win32 path.isAbsolute
		p = filepath.Join(dir, file)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []any
	for _, l := range strings.Split(decodeUTF8(data), "\n") {
		if l == "" {
			continue
		}
		if v, ok := parseJSON(l); ok && truthy(v) {
			out = append(out, v)
		}
	}
	return out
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

// ---- JavaScript semantics (same in ../commits/main.go) ---------------------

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

// toNumber replicates the numeric coercion of JS (ToNumber).
func toNumber(v any) float64 {
	switch x := v.(type) {
	case undefined:
		return math.NaN()
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		return jsNumber(x)
	case json.Number:
		return numberValue(x)
	case []any:
		return jsNumber(jsString(x))
	}
	return math.NaN()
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

// jsRound replicates Math.round: the nearest integer, ties toward +Inf.
func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	f := math.Floor(x)
	if x-f >= 0.5 {
		return f + 1
	}
	return f
}

// toFixed replicates Number.prototype.toFixed: rounding over the exact decimal
// value of the double, with ties going up (Go rounds to even).
func toFixed(x float64, digits int) string {
	if math.IsNaN(x) {
		return "NaN"
	}
	if math.Abs(x) >= 1e21 || math.IsInf(x, 0) {
		return jsNumberString(x)
	}
	neg := x < 0
	exact := new(big.Float).SetFloat64(math.Abs(x)).Text('f', 1100)
	intPart, frac, _ := strings.Cut(exact, ".")
	frac += strings.Repeat("0", digits+1)
	n := new(big.Int)
	n.SetString(intPart+frac[:digits], 10)
	if frac[digits] >= '5' {
		n.Add(n, big.NewInt(1))
	}
	s := n.String()
	if len(s) <= digits {
		s = strings.Repeat("0", digits-len(s)+1) + s
	}
	s = s[:len(s)-digits] + "." + s[len(s)-digits:]
	if neg && strings.Trim(s, "0.") != "" {
		s = "-" + s
	}
	return s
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

// dayKey: local date YYYY-MM-DD (not UTC: hours are charged to the local
// working day).
func dayKey(ms float64) string {
	return localTime(ms).Format("2006-01-02")
}

// nextMidnight replicates d.setHours(24, 0, 0, 0).
func nextMidnight(ms float64) float64 {
	d := localTime(ms)
	return float64(time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, time.Local).UnixMilli())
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

// padEnd and padStart replicate JS's: the length is measured in UTF-16 units.
func padEnd(s string, n int, pad string) string {
	if l := len(toUTF16(s)); l < n {
		return s + strings.Repeat(pad, n-l)
	}
	return s
}

func padStart(s string, n int) string {
	if l := len(toUTF16(s)); l < n {
		return strings.Repeat(" ", n-l) + s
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

func argIndexOf(name string) (int, bool) {
	for i, a := range os.Args {
		if a == name {
			return i, true
		}
	}
	return 0, false
}
