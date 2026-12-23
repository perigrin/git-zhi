// ABOUTME: Tests for milestone edit --state stop (#38): a terminal state for a
// ABOUTME: milestone halted on purpose, gated on a postmortem but not on verify.
package cli_test

import (
	"strings"
	"testing"

	"github.com/perigrin/git-zhi/internal/issue"
	"github.com/perigrin/git-zhi/internal/milestone"
)

func TestMilestoneEdit_Stop(t *testing.T) {
	app, run := setupMilestoneTest(t)
	makeTestCommit(t, app, "initial commit") // issue transitions record the repo HEAD
	// A failing resolution makes complete refuse; stop must not run complete's gates, since unmet criteria are the point.
	createMilestoneWithResolution(t, app, "spike", "false")
	createTestIssueInMilestoneWithState(t, app, "Built", issue.StateDone, "spike")
	pending := createTestIssueInMilestoneWithState(t, app, "Never built", issue.StatePending, "spike")

	if _, err := run("milestone", "edit", "spike", "--state", "stop"); err == nil || !strings.Contains(err.Error(), "postmortem") {
		t.Fatalf("stop without a postmortem: want a postmortem error, got %v", err)
	}
	_, err := run("milestone", "edit", "spike", "--state", "stop", "--postmortem", "Kill criterion met.")
	if err == nil || !strings.Contains(err.Error(), "Never built") {
		t.Fatalf("stop with a pending issue: want it named as blocking, got %v", err)
	}
	if ms, _ := milestone.LoadMilestone(app.Store, "spike"); ms.State == "stopped" {
		t.Fatal("refused stop still changed the state")
	}

	if _, err := run("issue", "edit", issue.ShortID(pending), "--state", "cancel"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	out, err := run("milestone", "edit", "spike", "--state", "stop")
	if err != nil {
		t.Fatalf("stop with postmortem attached and all issues closed: %v", err)
	}
	if !strings.Contains(out.String(), "stopped") {
		t.Errorf("expected the transition reported, got %q", out)
	}
	ms, err := milestone.LoadMilestone(app.Store, "spike")
	if err != nil {
		t.Fatalf("LoadMilestone: %v", err)
	}
	if ms.State != "stopped" || ms.Completed == nil || ms.Postmortem != "Kill criterion met." {
		t.Errorf("want stopped with an end time and the postmortem kept, got state %q completed %v postmortem %q", ms.State, ms.Completed, ms.Postmortem)
	}

	list, _ := run("milestone", "list")
	if !strings.Contains(list.String(), "stopped") {
		t.Errorf("milestone list does not report stopped:\n%s", list)
	}
	show, _ := run("milestone", "show", "spike")
	if !strings.Contains(show.String(), "State:     stopped") {
		t.Errorf("milestone show does not report stopped:\n%s", show)
	}

	other := createTestIssueInMilestoneWithState(t, app, "Elsewhere", issue.StatePending, "v0.1")
	if _, err := run("issue", "edit", issue.ShortID(other), "--milestone", "spike"); err == nil {
		t.Error("issue moved into a stopped milestone")
	}

	if _, err := run("milestone", "edit", "spike", "--state", "reopen"); err != nil {
		t.Fatalf("reopen a stopped milestone: %v", err)
	}
	if ms, _ := milestone.LoadMilestone(app.Store, "spike"); ms.State != "open" || ms.Completed != nil {
		t.Errorf("reopen: want open with no end time, got %q %v", ms.State, ms.Completed)
	}
}
