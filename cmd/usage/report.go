package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

type group struct {
	key    string
	tasks  int
	tot    Totals
	fresh  []int64 // new tokens per task, for medians
	cost   float64
	priced bool
}

func groupBy(tasks []*Task, cat *Catalog, key func(*Task) string) []*group {
	m := map[string]*group{}
	for _, t := range tasks {
		k := key(t)
		g := m[k]
		if g == nil {
			g = &group{key: k}
			m[k] = g
		}
		tot := t.Totals()
		g.tasks++
		g.tot.merge(tot)
		g.fresh = append(g.fresh, tot.Fresh())
		if c, ok := cat.Cost(t.MainModel(), tot); ok {
			g.cost += c
			g.priced = true
		}
	}
	out := make([]*group, 0, len(m))
	for _, g := range m {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].tot.Fresh() > out[j].tot.Fresh() })
	return out
}

func pct(xs []int64, p float64) int64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[int(float64(len(s)-1)*p)]
}

func human(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1fG", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// cacheHit is the fraction of input that was read from cache.
func cacheHit(t Totals) string {
	in := t.In + t.CacheRead + t.CacheWrite
	if in == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(t.CacheRead)/float64(in))
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func report(w io.Writer, tasks []*Task, cat *Catalog) {
	var all Totals
	for _, t := range tasks {
		all.merge(t.Totals())
	}
	fmt.Fprintf(w, "# Token usage by agent, model and task type\n\n")
	fmt.Fprintf(w, "%d tasks (sessions and subagents), %d calls. New tokens: %s. Cache reads: %s.\n\n",
		len(tasks), all.Calls, human(all.Fresh()), human(all.CacheRead))
	fmt.Fprintf(w, "*New tokens* = uncached input + cache writes + output (reasoning included).\n\n")

	fmt.Fprintf(w, "## Por agente y modelo\n\n")
	fmt.Fprintf(w, "| Agent | Model | Tier | Tasks | Calls | New tokens | Median/task | p90/task | Output | Reasoning | Cache read | Cache hit |\n|---|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|\n")
	for _, g := range groupBy(tasks, cat, func(t *Task) string { return t.Agent + "\x00" + t.MainModel() }) {
		p := strings.SplitN(g.key, "\x00", 2)
		fmt.Fprintf(w, "| %s | %s | %s | %d | %d | %s | %s | %s | %s | %s | %s | %s |\n",
			p[0], p[1], cat.Tier(p[1]), g.tasks, g.tot.Calls, human(g.tot.Fresh()),
			human(pct(g.fresh, .5)), human(pct(g.fresh, .9)), human(g.tot.Out), human(g.tot.Reasoning),
			human(g.tot.CacheRead), cacheHit(g.tot))
	}

	var subs []*Task
	for _, t := range tasks {
		if t.Parent != "" {
			subs = append(subs, t)
		}
	}
	fmt.Fprintf(w, "\n## Subagents by task type and tier\n\nThe subagent is the unit an orchestrator dispatches: one brief, one task. The key column is the median per task.\n\n")
	classTierTable(w, subs, cat)
	fmt.Fprintf(w, "\n## All tasks by type and tier\n\nIncludes main sessions, which mix several tasks: their type comes from the first prompt and is less reliable.\n\n")
	classTierTable(w, tasks, cat)

	fmt.Fprintf(w, "\n## Main session vs subagent\n\n| Agent | Role | Tier | Tasks | New tokens | Median/task |\n|---|---|---|--:|--:|--:|\n")
	gs := groupBy(tasks, cat, func(t *Task) string {
		role := "main"
		if t.Parent != "" {
			role = "subagent"
		}
		return t.Agent + "\x00" + role + "\x00" + cat.Tier(t.MainModel())
	})
	sort.Slice(gs, func(i, j int) bool { return gs[i].key < gs[j].key })
	for _, g := range gs {
		p := strings.SplitN(g.key, "\x00", 3)
		fmt.Fprintf(w, "| %s | %s | %s | %d | %s | %s |\n", p[0], p[1], p[2], g.tasks, human(g.tot.Fresh()), human(pct(g.fresh, .5)))
	}

	fmt.Fprintf(w, "\n## Time-tracking topics with the most tokens\n\n| Topic | Tasks | New tokens | Dominant tier |\n|---|--:|--:|---|\n")
	gs = groupBy(tasks, cat, func(t *Task) string { return t.Topic })
	for i, g := range gs {
		if i == 15 {
			break
		}
		name := g.key
		if name == "" {
			name = "(no topic)"
		}
		fmt.Fprintf(w, "| %s | %d | %s | %s |\n", name, g.tasks, human(g.tot.Fresh()), dominantTier(tasks, cat, g.key))
	}

	fmt.Fprintf(w, "\n## The 15 most expensive tasks\n\n| Agent | Model | Type | New tokens | Calls | Description |\n|---|---|---|--:|--:|---|\n")
	sorted := append([]*Task(nil), tasks...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Totals().Fresh() > sorted[j].Totals().Fresh() })
	for i, t := range sorted {
		if i == 15 {
			break
		}
		tot := t.Totals()
		desc := t.Desc
		if t.AgentType != "" {
			desc = "[" + t.AgentType + "] " + desc
		}
		fmt.Fprintf(w, "| %s | %s | %s | %s | %d | %s |\n", t.Agent, t.MainModel(), t.Class,
			human(tot.Fresh()), tot.Calls, strings.ReplaceAll(clip(desc, 90), "|", "/"))
	}

	var unknown []string
	seen := map[string]bool{}
	for _, t := range tasks {
		for _, c := range t.Calls {
			if !seen[c.Model] && cat.Tier(c.Model) == unclassified {
				seen[c.Model] = true
				unknown = append(unknown, c.Model)
			}
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		fmt.Fprintf(w, "\nModels without a tier in models.json: %s\n", strings.Join(unknown, ", "))
	}
}

func classTierTable(w io.Writer, tasks []*Task, cat *Catalog) {
	fmt.Fprintf(w, "| Type | Tier | Tasks | New tokens | Median/task | p90/task | Cache hit |\n|---|---|--:|--:|--:|--:|--:|\n")
	gs := groupBy(tasks, cat, func(t *Task) string { return t.Class + "\x00" + cat.Tier(t.MainModel()) })
	sort.Slice(gs, func(i, j int) bool { return gs[i].key < gs[j].key })
	for _, g := range gs {
		p := strings.SplitN(g.key, "\x00", 2)
		fmt.Fprintf(w, "| %s | %s | %d | %s | %s | %s | %s |\n", p[0], p[1], g.tasks,
			human(g.tot.Fresh()), human(pct(g.fresh, .5)), human(pct(g.fresh, .9)), cacheHit(g.tot))
	}
}

func dominantTier(tasks []*Task, cat *Catalog, topic string) string {
	n := map[string]int64{}
	for _, t := range tasks {
		if t.Topic == topic {
			n[cat.Tier(t.MainModel())] += t.Totals().Fresh()
		}
	}
	best, max := "", int64(-1)
	for k, v := range n {
		if v > max {
			best, max = k, v
		}
	}
	return best
}
