package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reargentics/internal/timedata"
	"sort"
	"strings"
	"time"
)

// migrate splits the old events.jsonl and topics.jsonl (a single file each)
// into the partition by profile and month. It is idempotent: a line is only
// added if the destination has fewer exact copies of it than the source.
func migrate(base, eventsPath, topicsPath string) int {
	profileOf := timedata.Resolver()
	events := map[string]int{} // profile/YYYY-MM -> lines added
	topics := map[string]int{}
	skipped := 0

	type target struct {
		have map[string]int
		seen map[string]int
		out  []string
	}
	targets := map[string]*target{}
	load := func(path string) *target {
		if t, ok := targets[path]; ok {
			return t
		}
		t := &target{have: map[string]int{}, seen: map[string]int{}}
		for _, l := range readLines(path) {
			t.have[l]++
		}
		targets[path] = t
		return t
	}
	route := func(src string, dest func(m map[string]any, ts time.Time) (string, string), counts map[string]int) {
		for _, l := range readLines(src) {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) != nil {
				skipped++
				continue
			}
			ts, err := time.Parse(time.RFC3339Nano, fmt.Sprint(m["ts"]))
			if err != nil {
				skipped++
				continue
			}
			path, label := dest(m, ts)
			t := load(path)
			t.seen[l]++
			if t.seen[l] > t.have[l] {
				t.out = append(t.out, l)
				counts[label]++
			}
		}
	}
	cwdOf := func(m map[string]any) string {
		s, _ := m["cwd"].(string)
		return s
	}
	route(eventsPath, func(m map[string]any, ts time.Time) (string, string) {
		p := profileOf(cwdOf(m))
		return timedata.EventsFile(base, p, ts), p + "/" + ts.UTC().Format("2006-01")
	}, events)
	route(topicsPath, func(m map[string]any, ts time.Time) (string, string) {
		p := profileOf(cwdOf(m))
		return timedata.TopicsFile(base, p), p
	}, topics)

	for path, t := range targets {
		if len(t.out) == 0 {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			return fail(err)
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
		if err != nil {
			return fail(err)
		}
		_, werr := f.WriteString(strings.Join(t.out, "\n") + "\n")
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return fail(werr)
		}
	}
	print := func(title string, counts map[string]int) {
		fmt.Println(title)
		keys := make([]string, 0, len(counts))
		total := 0
		for k, n := range counts {
			keys = append(keys, k)
			total += n
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("  %-28s %d\n", k, counts[k])
		}
		fmt.Printf("  %-28s %d\n", "total", total)
	}
	print("events (profile/month):", events)
	print("topics (profile):", topics)
	if skipped > 0 {
		fmt.Printf("lines ignored (invalid JSON or ts): %d\n", skipped)
	}
	return 0
}

func readLines(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		l, err := r.ReadString('\n')
		if l = strings.TrimRight(l, "\r\n"); l != "" {
			out = append(out, l)
		}
		if err != nil {
			return out
		}
	}
}
