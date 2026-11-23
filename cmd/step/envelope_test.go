package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fullEnvelope = `{"step":"00-intake","ticket":"ABC-1","answers":[
{"id":"kind","value":"bug","confidence":0.9,"origin":"classified","resolved":null,"derived_from":null},
{"id":"area","value":"x","confidence":null,"origin":null,"resolved":"conservative","derived_from":"kind"}],
"gates":[{"id":"g1","status":"waiting","question":"which?","options":["a","b"],"value":null},
{"id":"g2","status":"answered","question":null,"options":null,"value":"yes"}],
"actions":[{"name":"push","status":"pending-ok"}],
"deviations":[],"low_confidence":["area"],"added_steps":[],"pending":[],"addressed":["F1"],"guardrails":[],
"global_confidence":0.8,"checks":[{"id":"unit","cwd":"C:/r","run":"go test"}],
"findings":[{"id":null,"severity":"major","where":null,"issue":"bad","status":null},{"id":"F2","severity":"minor","where":"a.go:1","issue":"nit","status":"closed"}],
"entities_json":"[{\"id\":\"e1\"}]","evidence_json":null,"artifact_json":"{\"q\":\"he said \\\"hi\\\"\"}"}`

func TestEnvelopeToContract(t *testing.T) {
	out, err := envelopeToContract([]byte(fullEnvelope))
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(out, &c); err != nil {
		t.Fatal(err)
	}
	ans := c["answers"].(map[string]any)
	kind := ans["kind"].(map[string]any)
	if kind["value"] != "bug" || kind["confidence"] != 0.9 || kind["origin"] != "classified" {
		t.Errorf("kind: %v", kind)
	}
	if _, ok := kind["resolved"]; ok {
		t.Errorf("null resolved kept: %v", kind)
	}
	area := ans["area"].(map[string]any)
	if _, ok := area["confidence"]; ok || area["resolved"] != "conservative" || area["derived_from"] != "kind" {
		t.Errorf("area: %v", area)
	}
	g := c["gates"].(map[string]any)
	g1, g2 := g["g1"].(map[string]any), g["g2"].(map[string]any)
	if g1["status"] != "waiting" || g1["question"] != "which?" || len(g1["options"].([]any)) != 2 || g1["value"] != nil {
		t.Errorf("g1: %v", g1)
	}
	if _, ok := g1["value"]; ok {
		t.Errorf("null value kept: %v", g1)
	}
	if _, ok := g2["options"]; ok || g2["value"] != "yes" {
		t.Errorf("g2: %v", g2)
	}
	if c["actions"].(map[string]any)["push"] != "pending-ok" {
		t.Errorf("actions: %v", c["actions"])
	}
	if c["global_confidence"] != 0.8 || c["low_confidence"].([]any)[0] != "area" || c["addressed"].([]any)[0] != "F1" {
		t.Errorf("scalars: %v", c)
	}
	if _, ok := c["guardrails"]; ok {
		t.Error("empty guardrails kept")
	}
	if c["checks"].([]any)[0].(map[string]any)["run"] != "go test" {
		t.Errorf("checks: %v", c["checks"])
	}
	fs := c["findings"].([]any)
	f0, f1 := fs[0].(map[string]any), fs[1].(map[string]any)
	if _, ok := f0["id"]; ok || f0["severity"] != "major" || f1["id"] != "F2" || f1["status"] != "closed" {
		t.Errorf("findings: %v", fs)
	}
	if c["entities"].([]any)[0].(map[string]any)["id"] != "e1" {
		t.Errorf("entities: %v", c["entities"])
	}
	if _, ok := c["evidence"]; ok {
		t.Error("null evidence kept")
	}
	if c["artifact"].(map[string]any)["q"] != `he said "hi"` {
		t.Errorf("artifact: %v", c["artifact"])
	}
	if len(c["deviations"].([]any)) != 0 {
		t.Errorf("deviations: %v", c["deviations"])
	}
}

func TestEnvelopeUnparsableArtifactKeepsStep(t *testing.T) {
	in := strings.Replace(fullEnvelope, `"artifact_json":"{\"q\":\"he said \\\"hi\\\"\"}"`, `"artifact_json":"{not json"`, 1)
	out, err := envelopeToContract([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(out, &c); err != nil {
		t.Fatal(err)
	}
	if c["artifact"].(map[string]any)["unparsed"] != "{not json" {
		t.Errorf("artifact: %v", c["artifact"])
	}
	d := c["deviations"].([]any)
	if len(d) != 1 || !strings.Contains(d[0].(string), "artifact_json") {
		t.Errorf("deviations: %v", d)
	}
	if c["step"] != "00-intake" {
		t.Errorf("step lost: %v", c)
	}
}

func TestEnvelopeInvalid(t *testing.T) {
	if _, err := envelopeToContract([]byte("not json")); err == nil {
		t.Error("accepted")
	}
}

func evalCodex(t *testing.T, e *env, final string) result {
	t.Helper()
	tg, err := resolve("p", "T-1", "01", e.root)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(e.root, "x.1")
	if final != "" {
		w(t, base+".final.json", final)
	}
	return evaluate(tg, time.Now().Add(-time.Minute), "", filepath.Join(e.root, "none.state.json"), "codex", base+".out.jsonl")
}

func TestEvaluateCodexFinalFile(t *testing.T) {
	e := setup(t)
	r := evalCodex(t, e, `{"step":"01-plan","ticket":"T-1","answers":[],"gates":[],"actions":[],"deviations":[],"low_confidence":[],"added_steps":[],"pending":["x"],"addressed":[],"guardrails":[],"global_confidence":null,"checks":[],"findings":[],"entities_json":null,"evidence_json":null,"artifact_json":"{\"a\":1}"}`)
	if r.status != "partial" || len(r.pending) != 1 {
		t.Fatalf("status %s cause %s", r.status, r.cause)
	}
	b, err := os.ReadFile(e.contract("01-plan"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Artifact map[string]int
		Gates    map[string]any
	}
	if err := json.Unmarshal(b, &c); err != nil || c.Artifact["a"] != 1 || c.Gates == nil {
		t.Errorf("contract %s: %v %v", b, c, err)
	}
}

func TestEvaluateCodexFinalWaiting(t *testing.T) {
	e := setup(t)
	r := evalCodex(t, e, `{"step":"01-plan","ticket":"T-1","gates":[{"id":"g","status":"waiting","question":"q","options":null,"value":null}]}`)
	if r.status != "waiting" {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
}

func TestEvaluateCodexFinalInvalid(t *testing.T) {
	e := setup(t)
	r := evalCodex(t, e, `not json`)
	if r.status != "fail" || !strings.HasPrefix(r.cause, "invalid structured output") {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
}

func TestEvaluateCodexFallsBackToWrittenContract(t *testing.T) {
	e := setup(t)
	r := evalCodex(t, e, "")
	if r.status != "fail" || r.cause != "no structured output and no contract written" {
		t.Errorf("status %s cause %s", r.status, r.cause)
	}
	w(t, e.contract("01-plan"), `{"gates":{}}`)
	if r = evalCodex(t, e, ""); r.status != "done" {
		t.Errorf("fallback: status %s cause %s", r.status, r.cause)
	}
}

func TestCodexSchemaStrict(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "schemas", "resolver", "contract.codex.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	objects := 0
	var walk func(path string, n any)
	walk = func(path string, n any) {
		switch v := n.(type) {
		case map[string]any:
			if props, ok := v["properties"].(map[string]any); ok {
				objects++
				if v["additionalProperties"] != false {
					t.Errorf("%s: additionalProperties is not false", path)
				}
				req, _ := v["required"].([]any)
				if len(req) != len(props) {
					t.Errorf("%s: required has %d of %d properties", path, len(req), len(props))
				}
				for _, r := range req {
					if _, ok := props[r.(string)]; !ok {
						t.Errorf("%s: required %v is not a property", path, r)
					}
				}
			}
			for k, c := range v {
				walk(path+"/"+k, c)
			}
		case []any:
			for i, c := range v {
				walk(path+"/"+string(rune('0'+i)), c)
			}
		}
	}
	walk("#", doc)
	if objects < 6 {
		t.Errorf("walked %d objects", objects)
	}
}

// Output of a real `codex exec --output-schema` run (codex-cli 0.171.0).
func TestEnvelopeRealCodexOutput(t *testing.T) {
	real := `{"step":"00-intake","ticket":"ABC-1","answers":[{"id":"kind","value":"bug","confidence":null,"origin":"classified","resolved":null,"derived_from":null}],"gates":[],"actions":[],"deviations":[],"low_confidence":[],"added_steps":[],"pending":[],"addressed":[],"guardrails":[],"global_confidence":null,"checks":[],"findings":[],"entities_json":null,"evidence_json":null,"artifact_json":"{\"text\":\"She said \\\"hello\\\".\"}"}`
	out, err := envelopeToContract([]byte(real))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Answers  map[string]map[string]any
		Artifact map[string]string
	}
	if err := json.Unmarshal(out, &c); err != nil || c.Answers["kind"]["origin"] != "classified" || c.Artifact["text"] != `She said "hello".` {
		t.Errorf("%s %v", out, err)
	}
}
