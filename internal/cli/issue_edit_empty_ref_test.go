// ABOUTME: Tests that issue edit refuses an explicitly empty ref (#36) instead of
// ABOUTME: resolving it to HEAD, so an unset shell variable cannot edit the wrong issue.
package cli_test

import (
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/cli"
	"github.com/perigrin/git-zhi/internal/issue"
)

func TestIssueEdit_EmptyRefRefused(t *testing.T) {
	for _, ref := range []string{"", "  "} {
		app, run := setupEditTest(t)
		id := createTestIssueWithMilestone(t, app, "Would be HEAD", issue.StatePending, "", "")

		_, _, err := run("issue", "edit", ref, "--state", "start")
		if err == nil || !strings.Contains(err.Error(), "empty issue ref") {
			t.Fatalf("ref %q: expected an empty-ref error, got %v", ref, err)
		}
		if got := loadIssue(t, app, id); got.State != issue.StatePending || len(got.Transitions) != 0 {
			t.Errorf("ref %q: HEAD issue was changed: state %s, %d transitions", ref, got.State, len(got.Transitions))
		}
	}
}

// A missing ref still means HEAD; only an explicit empty one is refused.
func TestIssueEdit_MissingRefStillHead(t *testing.T) {
	app, run := setupEditTest(t)
	id := createTestIssueWithMilestone(t, app, "HEAD issue", issue.StatePending, "", "")
	if _, _, err := run("issue", "edit", "--state", "start"); err != nil {
		t.Fatalf("issue edit with no ref: %v", err)
	}
	if got := loadIssue(t, app, id); got.State != issue.StateInProgress {
		t.Errorf("expected HEAD issue started, state %s", got.State)
	}
}

func loadIssue(t *testing.T, app *cli.App, id uuid.UUID) *issue.Issue {
	t.Helper()
	data, err := app.Store.ReadEntity(issue.RefPrefix+id.String(), "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity %s: %v", id, err)
	}
	iss, err := issue.Parse(data)
	if err != nil {
		t.Fatalf("Parse %s: %v", id, err)
	}
	return iss
}
