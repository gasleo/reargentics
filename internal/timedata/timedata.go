// Package timedata resolves where the events and topics of the time log
// live, partitioned by profile:
//
//	<base>/<profile>/time/events-YYYY-MM.jsonl  (UTC month of the event)
//	<base>/<profile>/time/topics.jsonl
//	<base>/time/config.json                     (global settings)
//
// The base is $TIME_HOME (tests) or the config's data directory.
package timedata

import (
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"sort"
	"strings"
	"time"
)

// Unassigned is the profile of whatever matches none and there is no defaultProfile.
const Unassigned = "_unassigned"

// Base is the folder that contains the profiles.
func Base() (string, error) {
	if d := os.Getenv("TIME_HOME"); d != "" {
		return d, nil
	}
	c, err := config.Load()
	if err != nil {
		return "", err
	}
	return c.DataDir(), nil
}

// ProfileFor returns the profile of a cwd: the one whose repos match it, else
// the config's defaultProfile, else _unassigned. Without a readable config,
// _unassigned.
func ProfileFor(cwd string) string {
	c, err := config.Load()
	if err != nil {
		return Unassigned
	}
	return profileFor(c, cwd)
}

func profileFor(c *config.Config, cwd string) string {
	if id, ok := c.ProfileForCwd(cwd); ok {
		return id
	}
	if c.DefaultProfile != "" {
		return c.DefaultProfile
	}
	return Unassigned
}

// Resolver resolves profiles for several cwds with a single read of the config.
func Resolver() func(cwd string) string {
	c, err := config.Load()
	if err != nil {
		return func(string) string { return Unassigned }
	}
	return func(cwd string) string { return profileFor(c, cwd) }
}

// Dir is the time/ folder of a profile.
func Dir(base, profile string) string { return filepath.Join(base, profile, "time") }

// EventsFile is the events file of the UTC month of ts.
func EventsFile(base, profile string, ts time.Time) string {
	return filepath.Join(Dir(base, profile), "events-"+ts.UTC().Format("2006-01")+".jsonl")
}

// TopicsFile is the topics file of a profile.
func TopicsFile(base, profile string) string {
	return filepath.Join(Dir(base, profile), "topics.jsonl")
}

// SettingsDir is the folder of the global config.json.
func SettingsDir(base string) string { return filepath.Join(base, "time") }

// Profiles lists the profiles with time data under base, sorted.
// With only != "" it returns just that one (whether it exists or not).
func Profiles(base, only string) []string {
	if only != "" {
		return []string{only}
	}
	ents, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || e.Name() == "time" {
			continue
		}
		if st, err := os.Stat(Dir(base, e.Name())); err == nil && st.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// EventFiles lists the profiles' events-*.jsonl, sorted by profile and month.
func EventFiles(base, only string) []string {
	var out []string
	for _, p := range Profiles(base, only) {
		m, _ := filepath.Glob(filepath.Join(Dir(base, p), "events-*.jsonl"))
		sort.Strings(m)
		out = append(out, m...)
	}
	return out
}

// TopicFiles lists the topics.jsonl of the profiles that have one.
func TopicFiles(base, only string) []string {
	var out []string
	for _, p := range Profiles(base, only) {
		f := TopicsFile(base, p)
		if st, err := os.Stat(f); err == nil && !st.IsDir() && !strings.HasSuffix(f, ".legacy.jsonl") {
			out = append(out, f)
		}
	}
	return out
}
