// ABOUTME: Tests for ShortID: issues minted in the same millisecond window get
// ABOUTME: distinct short IDs, and non-UUID input degrades to a prefix.
package issue_test

import (
	"testing"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/issue"
)

func TestShortID_DistinctWithinTimestampWindow(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		id := uuid.Must(uuid.NewV7())
		s := issue.ShortID(id)
		if len(s) != issue.ShortIDLen || s != id.String()[36-issue.ShortIDLen:] {
			t.Fatalf("ShortID(%s) = %q, want its last %d characters", id, s, issue.ShortIDLen)
		}
		if seen[s] {
			t.Fatalf("short ID %s repeated among 50 issues minted together", s)
		}
		seen[s] = true
	}
}

func TestShort_NonUUID(t *testing.T) {
	for in, want := range map[string]string{"abc": "abc", "0123456789": "01234567", "": ""} {
		if got := issue.Short(in); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}
