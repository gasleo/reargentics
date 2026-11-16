// Command usage measures token usage of Claude Code, Codex and Antigravity
// with a single data model, to compare models by task type regardless of
// which agent they come from.
//
// Each model is placed in a common tier (frontier / balanced / fast) according
// to models.json (<data>/usage, or next to the executable). Prices are optional: without them the
// report compares new tokens (uncached input + cache writes +
// output) and shows cache reads separately.
//
//	usage                      Markdown report on stdout
//	usage -since 2026-10-01    from a date
//	usage -ledger out.jsonl    also, one line per task for later analysis
//
// Build: go build -trimpath -ldflags="-s -w" -o ../usage.exe .
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"reargentics/internal/timedata"
	"time"
)

// modelsPath is <data>/usage/models.json; if it is missing (or there is no
// config), the one next to the executable.
func modelsPath(exe string) string {
	if c, err := config.Load(); err == nil {
		p := filepath.Join(c.DataDir(), "usage", "models.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join(filepath.Dir(exe), "models.json")
}

func main() {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	since := flag.String("since", "", "only tasks since this date (YYYY-MM-DD)")
	until := flag.String("until", "", "only tasks up to this date, inclusive")
	ledger := flag.String("ledger", "", "write one JSON line per task to this file")
	catalog := flag.String("models", modelsPath(exe), "model and tier catalog")
	flag.Parse()

	cat, err := loadCatalog(*catalog)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not read the catalog:", err)
		os.Exit(1)
	}
	var from, to time.Time
	if *since != "" {
		from, _ = time.ParseInLocation("2006-01-02", *since, time.Local)
	}
	if *until != "" {
		to, _ = time.ParseInLocation("2006-01-02", *until, time.Local)
		to = to.AddDate(0, 0, 1)
	}

	var all []*Task
	all = append(all, readClaude(filepath.Join(home, ".claude", "projects"))...)
	all = append(all, readCodex(filepath.Join(home, ".codex", "sessions"))...)
	all = append(all, readAntigravity(filepath.Join(home, ".gemini", "antigravity-cli"))...)

	var topics []topicMark
	if base, err := timedata.Base(); err == nil {
		topics = loadTopics(timedata.TopicFiles(base, "")...)
	}
	var tasks []*Task
	for _, t := range all {
		s := t.Start()
		if (!from.IsZero() && s.Before(from)) || (!to.IsZero() && !s.Before(to)) {
			continue
		}
		t.Class = classify(t)
		t.Topic = topicAt(topics, s)
		tasks = append(tasks, t)
	}

	if *ledger != "" {
		if err := writeLedger(*ledger, tasks, cat); err != nil {
			fmt.Fprintln(os.Stderr, "ledger:", err)
		}
	}
	report(os.Stdout, tasks, cat)
}

func writeLedger(path string, tasks []*Task, cat *Catalog) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, t := range tasks {
		tot := t.Totals()
		m := t.MainModel()
		enc.Encode(map[string]any{
			"agent": t.Agent, "id": t.ID, "parent": t.Parent, "agentType": t.AgentType,
			"start": t.Start(), "cwd": t.Cwd, "topic": t.Topic, "class": t.Class,
			"model": m, "tier": cat.Tier(m), "desc": clip(t.Desc, 300),
			"calls": tot.Calls, "in": tot.In, "cacheRead": tot.CacheRead,
			"cacheWrite": tot.CacheWrite, "out": tot.Out, "reasoning": tot.Reasoning,
		})
	}
	return nil
}
