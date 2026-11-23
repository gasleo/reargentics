package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// codexSchemaPath is the strict envelope schema codex returns the contract in
// (`codex exec --output-schema`): the open base contract cannot be strict.
func codexSchemaPath() string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(binDir()), "schemas", "resolver", "contract.codex.schema.json"))
}

// finalPath is where codex writes its last message for an attempt.
func finalPath(base string) string { return base + ".final.json" }

type envelope struct {
	Step    string `json:"step"`
	Ticket  string `json:"ticket"`
	Answers []struct {
		ID          string   `json:"id"`
		Value       string   `json:"value"`
		Confidence  *float64 `json:"confidence"`
		Origin      *string  `json:"origin"`
		Resolved    *string  `json:"resolved"`
		DerivedFrom *string  `json:"derived_from"`
	} `json:"answers"`
	Gates []struct {
		ID       string    `json:"id"`
		Status   string    `json:"status"`
		Question *string   `json:"question"`
		Options  *[]string `json:"options"`
		Value    *string   `json:"value"`
	} `json:"gates"`
	Actions []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"actions"`
	Deviations       []string `json:"deviations"`
	LowConfidence    []string `json:"low_confidence"`
	AddedSteps       []string `json:"added_steps"`
	Pending          []string `json:"pending"`
	Addressed        []string `json:"addressed"`
	Guardrails       []string `json:"guardrails"`
	GlobalConfidence *float64 `json:"global_confidence"`
	Checks           []struct {
		ID  string `json:"id"`
		Cwd string `json:"cwd"`
		Run string `json:"run"`
	} `json:"checks"`
	Findings []struct {
		ID       *string `json:"id"`
		Severity string  `json:"severity"`
		Where    *string `json:"where"`
		Issue    string  `json:"issue"`
		Status   *string `json:"status"`
	} `json:"findings"`
	EntitiesJSON *string `json:"entities_json"`
	EvidenceJSON *string `json:"evidence_json"`
	ArtifactJSON *string `json:"artifact_json"`
}

// envelopeToContract converts the codex envelope to the canonical contract:
// arrays back to maps keyed by id, the *_json texts parsed, nulls dropped. A
// text that does not parse is kept as {"unparsed": text} with a deviation, so
// the step's contract is never lost.
func envelopeToContract(raw []byte) ([]byte, error) {
	var e envelope
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&e); err != nil {
		return nil, err
	}
	c := map[string]any{"step": e.Step, "ticket": e.Ticket}

	answers := map[string]any{}
	for _, a := range e.Answers {
		m := map[string]any{"value": a.Value}
		if a.Confidence != nil {
			m["confidence"] = *a.Confidence
		}
		if a.Origin != nil {
			m["origin"] = *a.Origin
		}
		if a.Resolved != nil {
			m["resolved"] = *a.Resolved
		}
		if a.DerivedFrom != nil {
			m["derived_from"] = *a.DerivedFrom
		}
		answers[a.ID] = m
	}
	c["answers"] = answers

	gates := map[string]any{}
	for _, g := range e.Gates {
		m := map[string]any{"status": g.Status}
		if g.Question != nil {
			m["question"] = *g.Question
		}
		if g.Options != nil {
			m["options"] = *g.Options
		}
		if g.Value != nil {
			m["value"] = *g.Value
		}
		gates[g.ID] = m
	}
	c["gates"] = gates

	actions := map[string]string{}
	for _, a := range e.Actions {
		actions[a.Name] = a.Status
	}
	c["actions"] = actions

	deviations := append([]string{}, e.Deviations...)
	for _, f := range []struct {
		name string
		text *string
	}{{"entities", e.EntitiesJSON}, {"evidence", e.EvidenceJSON}, {"artifact", e.ArtifactJSON}} {
		if f.text == nil || strings.TrimSpace(*f.text) == "" {
			continue
		}
		if json.Valid([]byte(*f.text)) {
			c[f.name] = json.RawMessage(*f.text)
			continue
		}
		c[f.name] = map[string]string{"unparsed": *f.text}
		deviations = append(deviations, fmt.Sprintf("%s_json was not valid JSON; kept as {\"unparsed\": ...}", f.name))
	}
	c["deviations"] = deviations
	c["low_confidence"] = nonNil(e.LowConfidence)
	c["added_steps"] = nonNil(e.AddedSteps)
	c["pending"] = nonNil(e.Pending)
	if len(e.Addressed) > 0 {
		c["addressed"] = e.Addressed
	}
	if len(e.Guardrails) > 0 {
		c["guardrails"] = e.Guardrails
	}
	if e.GlobalConfidence != nil {
		c["global_confidence"] = *e.GlobalConfidence
	}
	if len(e.Checks) > 0 {
		c["checks"] = e.Checks
	}
	if len(e.Findings) > 0 {
		fs := make([]map[string]any, 0, len(e.Findings))
		for _, f := range e.Findings {
			m := map[string]any{"severity": f.Severity, "issue": f.Issue}
			if f.ID != nil {
				m["id"] = *f.ID
			}
			if f.Where != nil {
				m["where"] = *f.Where
			}
			if f.Status != nil {
				m["status"] = *f.Status
			}
			fs = append(fs, m)
		}
		c["findings"] = fs
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
