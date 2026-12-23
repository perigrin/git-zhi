// ABOUTME: Tests that issues created together get distinct short IDs in text
// ABOUTME: output (#37) and that each short ID resolves to its own issue.
package cli_test

import (
	"strings"
	"testing"

	"github.com/perigrin/git-zhi/internal/issue"
)

func TestShortID_DistinctAndResolvable(t *testing.T) {
	app, run := setupEditTest(t)
	titles := []string{"first together", "second together", "third together"}
	for _, ti := range titles {
		createTestIssueWithMilestone(t, app, ti, issue.StatePending, "", "")
	}

	stdout, _, err := run("issue", "list")
	if err != nil {
		t.Fatalf("issue list: %v", err)
	}
	shorts := map[string]string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		for _, ti := range titles {
			if strings.Contains(line, ti) {
				shorts[strings.Fields(line)[0]] = ti
			}
		}
	}
	if len(shorts) != len(titles) {
		t.Fatalf("expected %d distinct short IDs, got %v from:\n%s", len(titles), shorts, stdout)
	}
	for short, ti := range shorts {
		out, _, err := run("issue", "show", short)
		if err != nil {
			t.Fatalf("issue show %s: %v", short, err)
		}
		if !strings.Contains(out.String(), ti) {
			t.Errorf("short ID %s resolved to the wrong issue, want %q:\n%s", short, ti, out)
		}
	}
}
