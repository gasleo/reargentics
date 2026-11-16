package hookerr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REARGENTICS_HOME", dir)
	Record("journal", nil)
	Record("journal", errors.New("boom"))
	Record("timelog", errors.New("other"))
	data, err := os.ReadFile(filepath.Join(dir, "state", File))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"tool":"journal"`) || !strings.Contains(lines[0], `"error":"boom"`) {
		t.Errorf("lines: %q", lines)
	}
}
