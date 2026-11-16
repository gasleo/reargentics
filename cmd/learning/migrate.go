package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var keyMap = map[string]string{
	"sesion": "session", "motivo": "reason", "tamano": "size", "fin": "ended",
	"procesada": "processed", "candidatos": "candidates", "descartados": "discarded",
	"fecha": "date", "tipo": "type", "candidato": "candidate", "porque": "why",
	"destino": "target", "confianza": "confidence", "evidencia": "evidence",
	"hora": "time", "cita": "quote", "existe": "exists", "refina": "refines",
	"estado": "status", "resolucion": "resolution", "resuelto": "resolved",
}

var valueMap = map[string]map[string]string{
	"status":     {"pendiente": "pending", "aplicado": "applied", "reemplazado": "superseded", "descartado": "discarded"},
	"type":       {"correccion": "correction", "falla": "failure", "repeticion": "repetition", "friccion-skill": "skill-friction"},
	"confidence": {"alta": "high", "media": "medium", "baja": "low"},
}

// targetMap translates the destination by prefix: the value may carry a
// suffix (`claude-repo:<repo>`, `skill-nueva (note)`).
var targetMap = [][2]string{
	{"claude-global", "global"}, {"claude-repo", "repo"}, {"memoria", "memory"},
	{"skill-nueva", "new-skill"}, {"descartar", "discard"},
}

func mapTarget(s string) string {
	for _, m := range targetMap {
		if rest, ok := strings.CutPrefix(s, m[0]); ok && (rest == "" || rest[0] == ':' || rest[0] == ' ') {
			return m[1] + rest
		}
	}
	return s
}

// parse decodes a JSON value keeping object key order and numbers as written.
func parse(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	if d == '[' {
		arr := []any{}
		for dec.More() {
			v, err := parse(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token()
		return arr, err
	}
	obj := ordered{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		v, err := parse(dec)
		if err != nil {
			return nil, err
		}
		obj = append(obj, struct {
			k string
			v any
		}{kt.(string), v})
	}
	_, err = dec.Token()
	return obj, err
}

func rename(v any) any {
	switch x := v.(type) {
	case ordered:
		out := make(ordered, len(x))
		for i, kv := range x {
			k, val := kv.k, rename(kv.v)
			if nk, ok := keyMap[k]; ok {
				k = nk
			}
			if s, ok := val.(string); ok {
				if m, ok := valueMap[k]; ok {
					if nv, ok := m[s]; ok {
						val = nv
					}
				} else if k == "target" {
					val = mapTarget(s)
				}
			}
			out[i].k, out[i].v = k, val
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = rename(e)
		}
		return out
	}
	return v
}

func migrateLine(line string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	v, err := parse(dec)
	if err != nil {
		return "", err
	}
	if _, ok := v.(ordered); !ok {
		return line, nil
	}
	return string(encode(rename(v))), nil
}

// migrateFile rewrites path in place and returns the number of lines and of
// changed lines. The original is kept as path+".bak" the first time it changes.
func migrateFile(path string) (lines, changed int, err error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var out bytes.Buffer
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		lines++
		n, err := migrateLine(l)
		if err != nil {
			f.Close()
			return 0, 0, fmt.Errorf("line %d: %w", lines, err)
		}
		if n != l {
			changed++
		}
		out.WriteString(n + "\n")
	}
	f.Close()
	if sc.Err() != nil {
		return 0, 0, sc.Err()
	}
	if changed == 0 {
		return lines, 0, nil
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	if _, err := os.Stat(path + ".bak"); os.IsNotExist(err) {
		if err := os.WriteFile(path+".bak", orig, 0o644); err != nil {
			return 0, 0, err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out.Bytes(), 0o644); err != nil {
		return 0, 0, err
	}
	return lines, changed, os.Rename(tmp, path)
}

func migrate(dir string, w io.Writer) {
	for _, name := range []string{"queue.jsonl", "processed.jsonl", "candidates.jsonl"} {
		lines, changed, err := migrateFile(filepath.Join(dir, name))
		if err != nil {
			fmt.Fprintf(w, "%s: error: %v\n", name, err)
			continue
		}
		fmt.Fprintf(w, "%s: %d lines, %d migrated\n", name, lines, changed)
	}
}
