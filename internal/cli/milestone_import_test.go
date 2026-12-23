// ABOUTME: Tests for milestone import: a --format markdown document rebuilds the
// ABOUTME: chain it came from, re-imports are no-ops, and conflicts write nothing.
package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/issue"
)

// exportedChain builds a milestone in a scratch repo and returns its document.
func exportedChain(t *testing.T) (doc string, blocker, dependent *issue.Issue) {
	t.Helper()
	app, run := setupMilestoneTest(t)
	if _, err := run("milestone", "add", "spike", "--body", "Spec: export CSV.\n\n## Acceptance Criteria\n- [ ] works (`true`)"); err != nil {
		t.Fatalf("milestone add: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	depID := uuid.Must(uuid.NewV7())
	blocker = &issue.Issue{ID: uuid.Must(uuid.NewV7()), Title: "Rate limit", State: issue.StateDone, Milestone: "spike",
		Created: now, Updated: now, Labels: []string{"api"}, Blocks: []uuid.UUID{depID},
		Transitions: []issue.Transition{{State: "in-progress", Actor: "agent:w1", Timestamp: now}},
		Body:        "Limit it.\n\n```sh\ncurl /x\n```"}
	dependent = &issue.Issue{ID: depID, Title: "Export endpoint", State: issue.StatePending, Milestone: "spike",
		Created: now, Updated: now, BlockedBy: []uuid.UUID{blocker.ID}, Assigned: "agent:w2", Body: "Return CSV."}
	writeIssue(t, app, blocker)
	writeIssue(t, app, dependent)
	out, err := run("milestone", "show", "spike", "--format", "markdown")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return out.String(), blocker, dependent
}

func writeDoc(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "chain.md")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	return p
}

func TestMilestoneImport_RoundTrip(t *testing.T) {
	doc, blocker, _ := exportedChain(t)
	path := writeDoc(t, doc)

	app, run := setupMilestoneTest(t)
	out, err := run("milestone", "import", path)
	if err != nil {
		t.Fatalf("import into a fresh repo: %v", err)
	}
	if !strings.Contains(out.String(), "created 2") {
		t.Errorf("expected 2 issues reported created, got %q", out)
	}
	again, err := run("milestone", "show", "spike", "--format", "markdown")
	if err != nil {
		t.Fatalf("re-export: %v", err)
	}
	if again.String() != doc {
		t.Errorf("re-export differs from the imported document:\n--- imported\n%s\n--- re-exported\n%s", doc, again)
	}
	if ids, err := issue.LoadLabelIndex(app.Store, "api"); err != nil || len(ids) != 1 || ids[0] != blocker.ID {
		t.Errorf("label index not rebuilt: %v %v", ids, err)
	}

	// Importing the same document again changes nothing.
	ref := issue.RefPrefix + blocker.ID.String()
	before, _ := app.Store.ReadEntity(ref, "issue.md")
	out, err = run("milestone", "import", path)
	if err != nil || !strings.Contains(out.String(), "unchanged 2") {
		t.Fatalf("re-import: want unchanged 2, got %q, %v", out, err)
	}
	if after, _ := app.Store.ReadEntity(ref, "issue.md"); string(after) != string(before) {
		t.Error("re-import rewrote an identical issue")
	}
}

func TestMilestoneImport_ConflictWritesNothingUnlessReplace(t *testing.T) {
	doc, _, dependent := exportedChain(t)
	app, run := setupMilestoneTest(t)
	if _, err := run("milestone", "import", writeDoc(t, doc)); err != nil {
		t.Fatalf("first import: %v", err)
	}

	// The document has moved on: the dependent was started elsewhere.
	newer := strings.Replace(doc, "title: Export endpoint\nstate: pending", "title: Export endpoint\nstate: in-progress", 1)
	if newer == doc {
		t.Fatal("test setup: could not edit the document")
	}
	newerPath := writeDoc(t, newer)
	_, err := run("milestone", "import", newerPath)
	if err == nil || !strings.Contains(err.Error(), issue.ShortID(dependent.ID)) || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("differing issue: want a refusal naming it and --replace, got %v", err)
	}
	if got := loadIssue(t, app, dependent.ID); got.State != issue.StatePending {
		t.Errorf("refused import changed the issue: state %s", got.State)
	}

	out, err := run("milestone", "import", newerPath, "--replace")
	if err != nil || !strings.Contains(out.String(), "replaced 1") {
		t.Fatalf("--replace: want replaced 1, got %q, %v", out, err)
	}
	if got := loadIssue(t, app, dependent.ID); got.State != issue.StateInProgress {
		t.Errorf("--replace did not apply the document: state %s", got.State)
	}
}

func TestMilestoneImport_RefusesBadDocuments(t *testing.T) {
	doc, blocker, _ := exportedChain(t)
	cases := map[string]string{
		// The dependent's blocker is missing from the document and the repository.
		"unknown blocker":            dropSection(doc, blocker.ID),
		"issue of another milestone": strings.Replace(doc, "\nmilestone: spike\n", "\nmilestone: other\n", 1),
		"not a chain document":       "# Just notes\n",
		"bad marker id":              strings.Replace(doc, "<!-- zhi:issue "+blocker.ID.String(), "<!-- zhi:issue not-a-uuid", 1),
	}
	want := map[string]string{
		"unknown blocker":            "not in the document or the repository",
		"issue of another milestone": "belongs to milestone",
		"not a chain document":       "zhi:milestone",
		"bad marker id":              "not-a-uuid",
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			if d == doc {
				t.Fatal("test setup: the case did not change the document")
			}
			app, run := setupMilestoneTest(t)
			_, err := run("milestone", "import", writeDoc(t, d))
			if err == nil || !strings.Contains(err.Error(), want[name]) {
				t.Fatalf("want an error containing %q, got %v", want[name], err)
			}
			if refs, _ := app.Store.ListRefs(issue.RefPrefix); len(refs) != 0 {
				t.Errorf("a refused import wrote %d issues", len(refs))
			}
		})
	}
}

// dropSection removes one issue's section from a chain document.
func dropSection(doc string, id uuid.UUID) string {
	start := strings.Index(doc, "\n<!-- zhi:issue "+id.String())
	end := strings.Index(doc[start+1:], "\n<!-- zhi:issue ")
	if end < 0 {
		return doc[:start] + "\n"
	}
	return doc[:start] + doc[start+1+end:]
}
