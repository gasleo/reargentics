// Package hookerr counts the errors that hooks swallow: each one leaves a
// line in <state>/hook-errors.jsonl and `doctor` summarizes them. A hook still
// prints nothing and never fails; this only keeps losses from going unnoticed.
package hookerr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reargentics/internal/config"
	"time"
)

// File is the counter file inside the state folder.
const File = "hook-errors.jsonl"

type Entry struct {
	TS    string `json:"ts"`
	Tool  string `json:"tool"`
	Error string `json:"error"`
}

// Record logs an error swallowed by the tool named tool. It never fails.
func Record(tool string, err error) {
	if err == nil {
		return
	}
	defer func() { _ = recover() }()
	dir := config.StatePath()
	if os.MkdirAll(dir, 0o777) != nil {
		return
	}
	b, merr := json.Marshal(Entry{TS: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Tool: tool, Error: err.Error()})
	if merr != nil {
		return
	}
	f, oerr := os.OpenFile(filepath.Join(dir, File), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if oerr != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}
