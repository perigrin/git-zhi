// ABOUTME: Tests that verify runs each distinct command once and reuses its result for every criterion.
// ABOUTME: Counts real runs through a file the commands append to.
package verify_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perigrin/git-zhi/internal/cli"
	"github.com/perigrin/git-zhi/internal/milestone"
	"github.com/perigrin/git-zhi/internal/verify"
)

// setupReuse writes a milestone whose body and two issues all name cmd.
func setupReuse(t *testing.T, cmd string) (*cli.App, func(args ...string) (string, string, error)) {
	t.Helper()
	app, run := setupVerifyTest(t)
	body := "## Acceptance Criteria\n\n- [ ] it works (`" + cmd + "`)\n"
	writeMilestone(t, app.Store, &milestone.Milestone{
		Name: "v0.1", Created: time.Now(), State: "open", Body: body,
	})
	for range 2 {
		writeIssue(t, app.Store, newDoneIssueWithAC(t, "v0.1", body))
	}
	return app, run
}

// runCount returns how many times the command appended to the counter file.
func runCount(t *testing.T, app *cli.App) int {
	t.Helper()
	wt, err := app.Repo.Worktree()
	if err != nil {
		t.Fatalf("Worktree: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(wt.Filesystem.Root(), "count.txt"))
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	return strings.Count(string(data), "run\n")
}

func TestVerifyCLI_IdenticalCommandRunsOnce(t *testing.T) {
	app, run := setupReuse(t, "echo run >> count.txt")

	stdout, _, err := run("v0.1")
	if err != nil {
		t.Fatalf("verify failed: %v\n%s", err, stdout)
	}
	if got := runCount(t, app); got != 1 {
		t.Errorf("command ran %d times, want 1", got)
	}
	if !strings.Contains(stdout, "3/3 acceptance criteria passing") {
		t.Errorf("every criterion should still be counted, got:\n%s", stdout)
	}
	if got := strings.Count(stdout, "✓  (same command as milestone body)"); got != 2 {
		t.Errorf("%d criteria named the run they reuse, want 2, got:\n%s", got, stdout)
	}
}

// Issues created together share a short ID, so the title has to say which one.
func TestVerifyCLI_ReuseNamesTheIssueByTitle(t *testing.T) {
	app, run := setupVerifyTest(t)
	writeMilestone(t, app.Store, &milestone.Milestone{Name: "v0.1", Created: time.Now(), State: "open"})
	for _, title := range []string{"Alpha", "Beta"} {
		iss := newDoneIssueWithAC(t, "v0.1", "## Acceptance Criteria\n\n- [ ] it works (`true`)\n")
		iss.Title = title
		writeIssue(t, app.Store, iss)
	}

	stdout, _, err := run("v0.1")
	if err != nil {
		t.Fatalf("verify failed: %v\n%s", err, stdout)
	}
	_, reused, found := strings.Cut(stdout, "(same command as ")
	if !found || !(strings.Contains(reused, " Alpha)") || strings.Contains(reused, " Beta)")) {
		t.Errorf("the reused run should be named by title, got:\n%s", stdout)
	}
}

// A failure is reused too: running it again would only fail again, and each
// criterion that names it is still a regression.
func TestVerifyCLI_ReusedFailureFailsEveryCriterion(t *testing.T) {
	app, run := setupReuse(t, "echo run >> count.txt; exit 1")

	stdout, _, err := run("v0.1")
	if err == nil {
		t.Fatalf("expected an error, got none:\n%s", stdout)
	}
	if got := runCount(t, app); got != 1 {
		t.Errorf("command ran %d times, want 1", got)
	}
	if !strings.Contains(stdout, "3 regression(s) detected") {
		t.Errorf("want 3 regressions, got:\n%s", stdout)
	}
}

func TestVerifyCLI_NoReuseRunsEveryCriterion(t *testing.T) {
	app, run := setupReuse(t, "echo run >> count.txt")

	stdout, _, err := run("v0.1", "--no-reuse")
	if err != nil {
		t.Fatalf("verify --no-reuse failed: %v\n%s", err, stdout)
	}
	if got := runCount(t, app); got != 3 {
		t.Errorf("command ran %d times, want 3", got)
	}
	if strings.Contains(stdout, "same command as") {
		t.Errorf("nothing was reused, got:\n%s", stdout)
	}
}

func TestVerifyCLI_ReusedJSON(t *testing.T) {
	_, run := setupReuse(t, "echo run >> count.txt; echo output")

	stdout, _, err := run("v0.1", "--format", "json")
	if err != nil {
		t.Fatalf("verify failed: %v\n%s", err, stdout)
	}
	var report verify.JSONReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, stdout)
	}
	if report.Total != 3 || report.Passed != 3 || len(report.Results) != 3 {
		t.Fatalf("total %d, passed %d, results %d, want 3 of each", report.Total, report.Passed, len(report.Results))
	}
	for i, r := range report.Results {
		if want := i > 0; r.Reused != want {
			t.Errorf("result %d: reused = %v, want %v", i, r.Reused, want)
		}
		if r.Stdout != "output\n" {
			t.Errorf("result %d: stdout = %q, want the shared run's output", i, r.Stdout)
		}
	}
}
