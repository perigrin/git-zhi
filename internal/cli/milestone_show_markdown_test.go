// ABOUTME: Tests for milestone show --format markdown: one document holding the
// ABOUTME: milestone and its issues in dependency order, parseable back losslessly.
package cli_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/cli"
	"github.com/perigrin/git-zhi/internal/issue"
)

func writeIssue(t *testing.T, app *cli.App, iss *issue.Issue) {
	t.Helper()
	data, err := issue.Marshal(iss)
	if err != nil {
		t.Fatalf("issue.Marshal: %v", err)
	}
	if err := app.Store.WriteEntity(fmt.Sprintf("%s%s", issue.RefPrefix, iss.ID), "issue.md", data, "Add test issue: "+iss.Title); err != nil {
		t.Fatalf("WriteEntity: %v", err)
	}
}

var sectionRE = regexp.MustCompile("(?s)\\A([0-9a-f-]{36}) -->\n## [^\n]*\n\n```yaml\n(.*?)```\n(.*)\\z")

func TestMilestoneShow_Markdown(t *testing.T) {
	app, run := setupMilestoneTest(t)

	now := time.Now().UTC().Truncate(time.Second)
	// The dependent's ID is minted first and its creation time is earlier, so
	// neither the store's ID order nor creation order puts the blocker first.
	depID := uuid.Must(uuid.NewV7())
	blocker := &issue.Issue{ID: uuid.Must(uuid.NewV7()), Title: "Rate limit exports", State: issue.StateDone,
		Milestone: "v0.1", Created: now.Add(time.Hour), Updated: now, Labels: []string{"api"},
		Body: "Limit it.\n\n## Acceptance Criteria\n- [ ] three per hour (`go test -run TestLimit`)"}
	dependent := &issue.Issue{ID: depID, Title: "Add export endpoint", State: issue.StatePending,
		Milestone: "v0.1", Created: now, Updated: now, BlockedBy: []uuid.UUID{blocker.ID},
		Body: "Return CSV.\n\n```sh\ncurl /export\n```"}
	other := &issue.Issue{ID: uuid.Must(uuid.NewV7()), Title: "Elsewhere", State: issue.StatePending,
		Milestone: "v0.2", Created: now, Updated: now}
	for _, iss := range []*issue.Issue{dependent, blocker, other} {
		writeIssue(t, app, iss)
	}

	stdout, err := run("milestone", "show", "--format", "markdown", "v0.1")
	if err != nil {
		t.Fatalf("milestone show --format markdown failed: %v", err)
	}
	out := stdout.String()

	if !strings.HasPrefix(out, "<!-- zhi:milestone v0.1 -->\n# Milestone: v0.1\n") {
		t.Fatalf("expected the milestone marker and heading first, got:\n%s", out)
	}
	if strings.Contains(out, "Elsewhere") {
		t.Errorf("an issue of another milestone was rendered:\n%s", out)
	}
	bi, di := strings.Index(out, blocker.ID.String()), strings.Index(out, dependent.ID.String()+" -->")
	if bi < 0 || di < 0 || bi > di {
		t.Errorf("expected the blocker's section before its dependent's (blocker at %d, dependent at %d):\n%s", bi, di, out)
	}

	// Each section must parse back, through the store's own parser, into the issue that was written.
	var matches [][]string
	for _, sec := range strings.Split(out, "\n<!-- zhi:issue ")[1:] {
		m := sectionRE.FindStringSubmatch(sec)
		if m == nil {
			t.Fatalf("section is not marker, heading, yaml fence, body:\n%s", sec)
		}
		matches = append(matches, m)
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 issue sections, found %d:\n%s", len(matches), out)
	}
	want := map[string]*issue.Issue{blocker.ID.String(): blocker, dependent.ID.String(): dependent}
	for _, m := range matches {
		w := want[m[1]]
		if w == nil {
			t.Fatalf("section for unknown id %s", m[1])
		}
		got, err := issue.Parse([]byte("---\n" + m[2] + "---\n\n" + strings.TrimSpace(m[3]) + "\n"))
		if err != nil {
			t.Fatalf("section %s does not parse: %v\n%s", m[1], err, m[0])
		}
		if got.Title != w.Title || got.State != w.State || got.Milestone != w.Milestone ||
			!slices.Equal(got.BlockedBy, w.BlockedBy) || !slices.Equal(got.Labels, w.Labels) ||
			!got.Created.Equal(w.Created) || strings.TrimSpace(got.Body) != strings.TrimSpace(w.Body) {
			t.Errorf("section %s did not round-trip:\n got  %+v\n want %+v", m[1], got, w)
		}
	}
}
