package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(content), 0o666); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaude(t *testing.T) {
	p := write(t, `{"type":"user","message":{"role":"user","content":"hi"}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}
{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}
{"type":"assistant","message":{"id":"m2","model":"<synthetic>","usage":{"input_tokens":999}}}
{"type":"assistant","message":{"id":"m3","model":"claude-sonnet-5-5","usage":{"input_tokens":1,"cache_read_input_tokens":150,"cache_creation_input_tokens":0}}}
`)
	got, err := Read(p)
	if err != nil || got != (Usage{Calls: 2, Context: 151}) {
		t.Errorf("got %+v, %v; want 2 calls, context 151", got, err)
	}
}

func TestCodex(t *testing.T) {
	p := write(t, `{"type":"session_meta","payload":{"id":"x"}}
{"type":"event_msg","payload":{"type":"token_count","info":null}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":50}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":50}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2500,"cached_input_tokens":2000,"output_tokens":80}}}}
`)
	got, err := Read(p)
	if err != nil || got != (Usage{Calls: 2, Context: 1500}) {
		t.Errorf("got %+v, %v; want 2 calls, context 1500", got, err)
	}
}

func TestCodexDetectedByTokenCount(t *testing.T) {
	p := write(t, `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":7,"output_tokens":1}}}}
`)
	if got, _ := Read(p); got != (Usage{Calls: 1, Context: 7}) {
		t.Errorf("got %+v", got)
	}
}

func TestEmptyAndMissing(t *testing.T) {
	if got, err := Read(write(t, "")); err != nil || got != (Usage{}) {
		t.Errorf("empty: got %+v, %v", got, err)
	}
	if _, err := Read(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Error("missing file: want an error")
	}
}

func TestLongLine(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	p := write(t, `{"type":"user","message":{"content":"`+big+`"}}
{"type":"assistant","message":{"id":"m1","model":"m","usage":{"input_tokens":5}}}
`)
	if got, err := Read(p); err != nil || got != (Usage{Calls: 1, Context: 5}) {
		t.Errorf("got %+v, %v", got, err)
	}
}
