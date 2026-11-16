package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// readAntigravity reads ~/.gemini/antigravity-cli. Usage lives in
// conversations/<id>.db, table gen_metadata: one protobuf per model call,
// with no published schema. The fields were deduced by comparing successive
// calls of the same conversation:
//
//	1.19        model
//	1.4.2       new input (uncached)
//	1.4.5       input read from cache (absent in the first call; grows with context)
//	1.4.3       output, reasoning included (= 1.4.9 visible + 1.4.10 reasoning)
//	1.4.10      reasoning
//
// 1.4.1 is constant across all calls (1418) and is not summed: what it measures is unknown.
// The prompt and the date come from brain/<id>/.system_generated/logs/transcript_full.jsonl.
func readAntigravity(root string) []*Task {
	var tasks []*Task
	dbs, _ := filepath.Glob(filepath.Join(root, "conversations", "*.db"))
	for _, db := range dbs {
		id := strings.TrimSuffix(filepath.Base(db), ".db")
		t := &Task{Agent: "antigravity", ID: id}
		start, prompt := agyTranscript(filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript_full.jsonl"))
		t.Desc = prompt
		for _, c := range agyCalls(db) {
			c.TS = start
			t.Calls = append(t.Calls, c)
		}
		if len(t.Calls) > 0 {
			tasks = append(tasks, t)
		}
	}
	return tasks
}

func agyCalls(path string) []Call {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query("select data from gen_metadata order by idx")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var calls []Call
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		m := pbBytes(b, 1)
		u := pbInts(pbBytes(m, 4))
		if u == nil {
			continue
		}
		calls = append(calls, Call{Model: string(pbBytes(m, 19)),
			In: u[2], CacheRead: u[5], Out: u[3], Reasoning: u[10]})
	}
	return calls
}

var agyTags = regexp.MustCompile(`(?s)<(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>|</?USER_REQUEST>`)

func agyTranscript(path string) (time.Time, string) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var start time.Time
	for sc.Scan() {
		var s struct {
			Type      string    `json:"type"`
			CreatedAt time.Time `json:"created_at"`
			Content   string    `json:"content"`
		}
		if json.Unmarshal(sc.Bytes(), &s) != nil {
			continue
		}
		if start.IsZero() {
			start = s.CreatedAt
		}
		if s.Type == "USER_INPUT" {
			return start, strings.TrimSpace(agyTags.ReplaceAllString(s.Content, ""))
		}
	}
	return start, ""
}

// Minimal protobuf reading in wire format, without a schema.

func pbVarint(b []byte, i int) (uint64, int) {
	var r uint64
	for s := uint(0); i < len(b); s += 7 {
		x := b[i]
		i++
		r |= uint64(x&0x7f) << s
		if x < 0x80 {
			return r, i
		}
	}
	return r, -1
}

// pbWalk calls fn for each field; v is the value if it is a varint, raw if it is bytes.
func pbWalk(b []byte, fn func(field int, v uint64, raw []byte)) {
	for i := 0; i >= 0 && i < len(b); {
		k, n := pbVarint(b, i)
		if n < 0 {
			return
		}
		i = n
		field, wire := int(k>>3), k&7
		switch wire {
		case 0:
			v, n := pbVarint(b, i)
			if n < 0 {
				return
			}
			i = n
			fn(field, v, nil)
		case 2:
			l, n := pbVarint(b, i)
			if n < 0 || n+int(l) > len(b) {
				return
			}
			fn(field, 0, b[n:n+int(l)])
			i = n + int(l)
		case 1:
			i += 8
		case 5:
			i += 4
		default:
			return
		}
	}
}

func pbBytes(b []byte, field int) []byte {
	var out []byte
	pbWalk(b, func(f int, _ uint64, raw []byte) {
		if f == field && raw != nil && out == nil {
			out = raw
		}
	})
	return out
}

func pbInts(b []byte) map[int]int64 {
	if b == nil {
		return nil
	}
	m := map[int]int64{}
	pbWalk(b, func(f int, v uint64, raw []byte) {
		if raw == nil {
			m[f] = int64(v)
		}
	})
	return m
}
