package main

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

// Call is a model call with its usage, normalized across agents. Out
// includes reasoning in all three agents; Reasoning is the part that is.
type Call struct {
	Model      string
	Effort     string
	TS         time.Time
	In         int64 // uncached input
	CacheRead  int64
	CacheWrite int64
	Out        int64
	Reasoning  int64
}

// Task is a session or a subagent: the unit that is classified and measured.
type Task struct {
	Agent     string // claude | codex | antigravity
	ID        string
	Parent    string // parent session, if it is a subagent
	AgentType string // subagent type, if any
	Desc      string // subagent description or first prompt
	Cwd       string
	Calls     []Call
	Class     string
	Topic     string
}

func (t *Task) Start() time.Time {
	var s time.Time
	for _, c := range t.Calls {
		if !c.TS.IsZero() && (s.IsZero() || c.TS.Before(s)) {
			s = c.TS
		}
	}
	return s
}

// MainModel is the model that made the most calls in the task.
func (t *Task) MainModel() string {
	n := map[string]int{}
	best, max := "", 0
	for _, c := range t.Calls {
		n[c.Model]++
		if n[c.Model] > max {
			best, max = c.Model, n[c.Model]
		}
	}
	return best
}

func (t *Task) Totals() Totals {
	var s Totals
	for _, c := range t.Calls {
		s.add(c)
	}
	return s
}

type Totals struct{ Calls, In, CacheRead, CacheWrite, Out, Reasoning int64 }

func (t *Totals) add(c Call) {
	t.Calls++
	t.In += c.In
	t.CacheRead += c.CacheRead
	t.CacheWrite += c.CacheWrite
	t.Out += c.Out
	t.Reasoning += c.Reasoning
}

func (t *Totals) merge(o Totals) {
	t.Calls += o.Calls
	t.In += o.In
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Out += o.Out
	t.Reasoning += o.Reasoning
}

// Fresh is the tokens the model processes without cache: the measure that is
// compared across agents. Cache reads are kept apart because they cost a
// fraction and dominate any ranking by volume.
func (t Totals) Fresh() int64 { return t.In + t.CacheWrite + t.Out }

// Catalog maps models from any agent to a common tier. It lives in
// models.json, next to the executable, so models can be added without recompiling.
type Catalog struct {
	Tiers  []string `json:"tiers"`
	Models []struct {
		Match string `json:"match"`
		Tier  string `json:"tier"`
	} `json:"models"`
	Prices map[string]Price `json:"prices"`
}

// Price in USD per million tokens. Optional: without a price, the report stays in tokens.
type Price struct {
	In         float64 `json:"in"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Out        float64 `json:"out"`
}

const unclassified = "unclassified"

func loadCatalog(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Catalog
	return &c, json.Unmarshal(b, &c)
}

func (c *Catalog) Tier(model string) string {
	m := strings.ToLower(model)
	for _, e := range c.Models {
		if strings.Contains(m, strings.ToLower(e.Match)) {
			return e.Tier
		}
	}
	return unclassified
}

// Cost returns the cost in USD and whether the model had a price loaded.
func (c *Catalog) Cost(model string, t Totals) (float64, bool) {
	p, ok := c.Prices[model]
	if !ok {
		return 0, false
	}
	return (float64(t.In)*p.In + float64(t.CacheRead)*p.CacheRead +
		float64(t.CacheWrite)*p.CacheWrite + float64(t.Out)*p.Out) / 1e6, true
}
