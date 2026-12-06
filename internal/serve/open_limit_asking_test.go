package serve

import (
	"context"
	"strings"
	"testing"
	"time"
)

// While slskd has not answered for the source (asking), the records are an
// earlier attempt's: a reader that has had no byte within OpenLimit gives up
// with "slskd did not answer". The branch used to be reached only by timing in
// slower tests, so this pins it.
func TestCopyGrowingAskingPastOpenLimit(t *testing.T) {
	s, _, _, _, _ := tsetup(t)
	s.OpenLimit = 80 * time.Millisecond
	s.mu.Lock()
	s.state("a", zfile).asking = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.copyGrowing(ctx, "a", zfile, 0, zfile.Size-1, func([]byte) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "slskd did not answer") {
		t.Fatalf("copyGrowing = %v, want slskd did not answer", err)
	}
}
