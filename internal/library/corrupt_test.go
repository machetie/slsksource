package library

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACorruptStateFileIsKeptAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "releases.json")
	bad := []byte(`[{"id":"a","name":`) // a truncated write
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	s := NewStore(path)
	if len(s.byID) != 0 {
		t.Errorf("starts empty, got %d", len(s.byID))
	}
	kept, _ := filepath.Glob(path + ".corrupt-*")
	if len(kept) != 1 {
		t.Fatalf("the bad file is kept as releases.json.corrupt-<time>: %v", kept)
	}
	if got, _ := os.ReadFile(kept[0]); !bytes.Equal(got, bad) {
		t.Errorf("the kept file holds %q", got)
	}
	if !strings.Contains(logged.String(), "ERROR") {
		t.Errorf("no ERROR line: %q", logged.String())
	}
	// A missing file is not corrupt.
	NewStore(filepath.Join(dir, "none.json"))
	if m, _ := filepath.Glob(filepath.Join(dir, "none.json.corrupt-*")); len(m) != 0 {
		t.Errorf("a missing file is not corrupt: %v", m)
	}
}
