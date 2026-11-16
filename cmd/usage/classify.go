package main

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"time"
)

// Provisional keyword classification. Good enough for the first table; the
// plan is to replace it with the decide MCP once there is a labeled set.
var byAgentType = map[string]string{
	"Explore": "research", "Plan": "design", "claude-code-guide": "research",
	"jira-atlassian": "operations", "statusline-setup": "operations",
}

var classKeywords = []struct {
	class string
	words []string
}{
	{"review", []string{"review", "revis", "audit", "verific", "valid", "chequ", "control", "verify", "inspect", "check"}},
	{"qa", []string{"qa", "test", "prueba", "playwright", "e2e", "regresi", "smoke", "certific", "regression", "certify"}},
	{"design", []string{"prd", "plan", "diseñ", "arquitect", "propuest", "spec", "contrato", "brief", "tarjeta", "design", "architect", "proposal", "contract", "card"}},
	{"implementation", []string{"implement", "agreg", "crea", "fix", "arregl", "corrig", "refactor", "migr", "build", "codig", "código", "commit", "escrib", "cambi", "port", "endpoint", "feature", "create", "write", "change", "migrat", "code",
		"add ", "wire", "unify", "cleanup", "mock", "layout", "gate ", "editor", "script", "integration", "start ", "update", "remove", "rename", "apply"}},
	{"docs", []string{"doc", "readme", "deck", "slide", "nota", "redact", "resum", "explic", "present", "diagram", "note", "draft", "summar", "explain"}},
	{"operations", []string{"push", " pr ", "pull request", "deploy", "rancher", "jira", "rama", "branch", "merge", "horas", "daily", "pod", "log", "hours"}},
	{"research", []string{"investig", "analiz", "anális", "research", "relev", "entend", "por qué", "porque", "cómo", "como funciona", "busc", "find", "search", "explor", "qué", "que pasa", "?", "analy", "why", "how ", "what", "understand", "survey"}},
}

func classify(t *Task) string {
	if c, ok := byAgentType[t.AgentType]; ok {
		return c
	}
	if strings.HasPrefix(t.AgentType, "qa-") {
		return "qa"
	}
	text := " " + strings.ToLower(t.AgentType+" "+t.Desc) + " "
	if strings.TrimSpace(text) == "" {
		return "no-text"
	}
	for _, k := range classKeywords {
		for _, w := range k.words {
			if strings.Contains(text, w) {
				return k.class
			}
		}
	}
	return "other"
}

type topicMark struct {
	TS    time.Time `json:"ts"`
	Topic string    `json:"topic"`
}

// loadTopics reads the time-tracking marks; a task takes the last mark
// before its start.
func loadTopics(paths ...string) []topicMark {
	var ms []topicMark
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var m topicMark
			if json.Unmarshal(sc.Bytes(), &m) == nil && m.Topic != "" {
				ms = append(ms, m)
			}
		}
		f.Close()
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].TS.Before(ms[j].TS) })
	return ms
}

func topicAt(ms []topicMark, ts time.Time) string {
	i := sort.Search(len(ms), func(i int) bool { return ms[i].TS.After(ts) })
	if i == 0 {
		return ""
	}
	return ms[i-1].Topic
}
