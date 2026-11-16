// Package config reads the machine configuration of reargentics
// (~/.reargentics/config.json) and resolves from it the data and state
// directories, the active profile of a cwd and the vault paths.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

type Vault struct {
	Root   string `json:"root"`
	Format string `json:"format"`
}

type Profile struct {
	Main          string   `json:"main"`
	TicketPattern string   `json:"ticketPattern"`
	TicketURL     string   `json:"ticketUrl"`
	Repos         []string `json:"repos"`
	Vault         Vault    `json:"vault"`
	Resolver      Resolver `json:"resolver"`
}

// Resolver is the profile's resolver setup: where its workflow package lives,
// the default runner for step workers and per-runner model overrides.
type Resolver struct {
	Workflow string                       `json:"workflow"` // workflow package folder, may start with ~
	Runner   string                       `json:"runner"`   // claude (default) or codex
	Models   map[string]map[string]string `json:"models"`   // runner -> tier -> model, overrides the defaults
}

type Config struct {
	Schema            int                `json:"schema"`
	Vault             Vault              `json:"vault"`
	Data              string             `json:"data"`
	CommitsJournalKey string             `json:"commitsJournal"`
	DefaultProfile    string             `json:"defaultProfile"`
	Profiles          map[string]Profile `json:"profiles"`
	Active            []string           `json:"active"`

	home, dir string
}

// Home is the home directory: USERPROFILE, else HOME.
func Home() string {
	if h := os.Getenv("USERPROFILE"); h != "" {
		return h
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// Dir is the reargentics folder: $REARGENTICS_HOME or ~/.reargentics.
func Dir() string {
	if d := os.Getenv("REARGENTICS_HOME"); d != "" {
		return d
	}
	return filepath.Join(Home(), ".reargentics")
}

// Load reads config.json. It fails if the file is missing or not valid JSON.
func Load() (*Config, error) {
	b, err := os.ReadFile(filepath.Join(Dir(), "config.json"))
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("invalid config.json: %w", err)
	}
	c.home = Home()
	c.dir = Dir()
	return &c, nil
}

func expand(home, p string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// Expand resolves the ~ of a config path.
func (c *Config) Expand(p string) string { return expand(c.home, p) }

// DataDir is the data folder (key data; defaults to ~/.reargentics/data).
func (c *Config) DataDir() string {
	if c.Data != "" {
		return c.Expand(c.Data)
	}
	return filepath.Join(c.dir, "data")
}

// StateDir is the state folder (~/.reargentics/state).
func (c *Config) StateDir() string { return filepath.Join(c.dir, "state") }

// StatePath is StateDir without loading the config: used by the paths that
// cannot fail (the hooks' error counter).
func StatePath() string { return filepath.Join(Dir(), "state") }

// CommitsJournal is the configured path of the git hooks journal, or "".
func (c *Config) CommitsJournal() string {
	if c.CommitsJournalKey == "" {
		return ""
	}
	return c.Expand(c.CommitsJournalKey)
}

// ProfileForCwd returns the first active profile whose repos match cwd.
func (c *Config) ProfileForCwd(cwd string) (string, bool) {
	target := normalize(cwd)
	for _, id := range c.Active {
		p, ok := c.Profiles[id]
		if !ok {
			continue
		}
		for _, g := range p.Repos {
			if match(normalize(c.Expand(g)), target) {
				return id, true
			}
		}
	}
	return "", false
}

// VaultDir is <vault root>/<main>/<sub>.
func (c *Config) VaultDir(profile, sub string) string {
	p := c.Profiles[profile]
	root := c.Vault.Root
	if p.Vault.Root != "" {
		root = p.Vault.Root
	}
	return filepath.Join(c.Expand(root), p.Main, filepath.FromSlash(sub))
}

// TicketPattern compiles the profile's ticketPattern; nil if it has none or it does not compile.
func (c *Config) TicketPattern(profile string) *regexp.Regexp {
	p := c.Profiles[profile].TicketPattern
	if p == "" {
		return nil
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil
	}
	return re
}

func normalize(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimRight(p, "/")
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// match: glob with / as separator; ** crosses any depth.
// A pattern ending in /** also matches the folder itself.
func match(pattern, target string) bool {
	return matchParts(strings.Split(pattern, "/"), strings.Split(target, "/"))
}

func matchParts(pat, tgt []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(tgt); i++ {
				if matchParts(pat[1:], tgt[i:]) {
					return true
				}
			}
			return false
		}
		if len(tgt) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], tgt[0])
		if err != nil || !ok {
			return false
		}
		pat, tgt = pat[1:], tgt[1:]
	}
	return len(tgt) == 0
}

// DataSub resolves a data subfolder: the environment override if set,
// else <data>/<sub> according to the config.
func DataSub(envVar, sub string) (string, error) {
	if d := os.Getenv(envVar); d != "" {
		return d, nil
	}
	c, err := Load()
	if err != nil {
		return "", err
	}
	return filepath.Join(c.DataDir(), sub), nil
}

// JournalPath is the git hooks journal: environment override (envVar), the
// config's commitsJournal key and, lastly, ~/.reargentics/data/commits/journal.jsonl.
func JournalPath(envVar string) string {
	if j := os.Getenv(envVar); j != "" {
		return j
	}
	if c, err := Load(); err == nil && c.CommitsJournal() != "" {
		return c.CommitsJournal()
	}
	return filepath.Join(Home(), ".reargentics", "data", "commits", "journal.jsonl")
}
