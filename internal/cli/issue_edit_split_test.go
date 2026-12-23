// ABOUTME: Tests for the 'issue edit --split' command: splitting an issue into
// ABOUTME: multiple via stdin with --- separators, with downstream dep transfer.
package cli_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/cli"
	"github.com/perigrin/git-zhi/internal/issue"
)

// setupSplitTest creates a temporary repo with an initial commit and returns
// an App plus a run function that accepts an optional stdin string.
func setupSplitTest(t *testing.T) (*cli.App, func(stdin string, args ...string) (*strings.Builder, *strings.Builder, error)) {
	t.Helper()
	app, _ := setupEditTest(t)

	run := func(stdin string, args ...string) (*strings.Builder, *strings.Builder, error) {
		stdout := new(strings.Builder)
		stderr := new(strings.Builder)
		cmd := cli.NewRootCommand()
		cmd.SetOut(stdout)
		cmd.SetErr(stderr)
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetArgs(args)
		cmd.SetContext(cli.WithApp(context.Background(), app))
		err := cmd.Execute()
		return stdout, stderr, err
	}
	return app, run
}

// createSplitTestIssueWithDownstream creates an issue with a downstream dependent.
// Returns the UUID string of the original issue and the UUID string of the downstream dep.
func createSplitTestIssueWithDownstream(t *testing.T, app *cli.App, title string) (origUUID string, downUUID string) {
	t.Helper()

	origID, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7 (orig): %v", err)
	}
	downID, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7 (down): %v", err)
	}

	now := time.Now()

	// Original issue blocks the downstream one.
	orig := &issue.Issue{
		ID:        origID,
		Title:     title,
		State:     issue.StatePending,
		Milestone: "v0.1",
		Created:   now,
		Updated:   now,
		Blocks:    []uuid.UUID{downID},
	}
	down := &issue.Issue{
		ID:        downID,
		Title:     "downstream dep",
		State:     issue.StatePending,
		Milestone: "v0.1",
		Created:   now,
		Updated:   now,
		BlockedBy: []uuid.UUID{origID},
	}

	for _, iss := range []*issue.Issue{orig, down} {
		data, err := issue.Marshal(iss)
		if err != nil {
			t.Fatalf("issue.Marshal: %v", err)
		}
		refPath := fmt.Sprintf("refs/zhi/_/issues/%s", iss.ID.String())
		if err := app.Store.WriteEntity(refPath, "issue.md", data, "Add test issue: "+iss.Title); err != nil {
			t.Fatalf("WriteEntity: %v", err)
		}
	}

	return origID.String(), downID.String()
}

func TestIssueEdit_Split(t *testing.T) {
	app, run := setupSplitTest(t)

	origUUID, downUUID := createSplitTestIssueWithDownstream(t, app, "Parse basic signatures")

	stdin := `---
title: Parse basic signatures
---

First block body.
---
title: Parse complex signatures
---

Second block body.
`

	stdout, _, err := run(stdin, "issue", "edit", origUUID, "--split")
	if err != nil {
		t.Fatalf("issue edit --split failed: %v", err)
	}

	output := stdout.String()
	if !strings.Contains(output, "Split") {
		t.Fatalf("expected 'Split' in output, got: %s", output)
	}
	if !strings.Contains(output, issue.Short(origUUID)) {
		t.Fatalf("expected original UUID prefix in output, got: %s", output)
	}

	// Original issue keeps its UUID and gets the first block's content.
	origRef := issue.RefPrefix + origUUID
	origData, err := app.Store.ReadEntity(origRef, "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity original: %v", err)
	}
	origIss, err := issue.Parse(origData)
	if err != nil {
		t.Fatalf("Parse original: %v", err)
	}
	if origIss.Title != "Parse basic signatures" {
		t.Fatalf("expected original title preserved, got %q", origIss.Title)
	}

	// Original should now block the new issue (not the downstream dep anymore at orig level).
	if len(origIss.Blocks) == 0 {
		t.Fatalf("expected original to block the new issue, got empty Blocks")
	}
	// The original should NOT block the downstream dep directly anymore
	// (downstream dep is transferred to the last new issue).
	downUUIDParsed, err := uuid.FromString(downUUID)
	if err != nil {
		t.Fatalf("parse downUUID: %v", err)
	}
	for _, u := range origIss.Blocks {
		if u == downUUIDParsed {
			t.Fatalf("original should not block downstream dep directly; that should be transferred to last new issue")
		}
	}

	// Find the new issue UUID from the Blocks of the original.
	if len(origIss.Blocks) != 1 {
		t.Fatalf("expected original to block exactly 1 issue (the new one), got %d", len(origIss.Blocks))
	}
	newIssUUID := origIss.Blocks[0]
	newIssRef := issue.RefPrefix + newIssUUID.String()

	newIssData, err := app.Store.ReadEntity(newIssRef, "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity new issue: %v", err)
	}
	newIss, err := issue.Parse(newIssData)
	if err != nil {
		t.Fatalf("Parse new issue: %v", err)
	}

	if newIss.Title != "Parse complex signatures" {
		t.Fatalf("expected new issue title 'Parse complex signatures', got %q", newIss.Title)
	}

	// The new (last) issue should now block the downstream dep.
	foundDownstream := false
	for _, u := range newIss.Blocks {
		if u == downUUIDParsed {
			foundDownstream = true
			break
		}
	}
	if !foundDownstream {
		t.Fatalf("expected last new issue to block downstream dep, got Blocks: %v", newIss.Blocks)
	}

	// The downstream dep should now be blocked_by the last new issue (not original).
	downRef := issue.RefPrefix + downUUID
	downData, err := app.Store.ReadEntity(downRef, "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity downstream: %v", err)
	}
	downIss, err := issue.Parse(downData)
	if err != nil {
		t.Fatalf("Parse downstream: %v", err)
	}

	origUUIDParsed, err := uuid.FromString(origUUID)
	if err != nil {
		t.Fatalf("parse origUUID: %v", err)
	}
	for _, u := range downIss.BlockedBy {
		if u == origUUIDParsed {
			t.Fatalf("downstream dep should not have original in BlockedBy after split, got BlockedBy: %v", downIss.BlockedBy)
		}
	}
	foundNewInDown := false
	for _, u := range downIss.BlockedBy {
		if u == newIssUUID {
			foundNewInDown = true
			break
		}
	}
	if !foundNewInDown {
		t.Fatalf("downstream dep should be blocked_by the last new issue, got BlockedBy: %v", downIss.BlockedBy)
	}
}

func TestIssueEdit_Split_SingleBlock(t *testing.T) {
	app, run := setupSplitTest(t)

	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7: %v", err)
	}
	now := time.Now()
	iss := &issue.Issue{
		ID:        id,
		Title:     "Original title",
		State:     issue.StatePending,
		Milestone: "v0.1",
		Created:   now,
		Updated:   now,
		Body:      "Original body.",
	}
	data, err := issue.Marshal(iss)
	if err != nil {
		t.Fatalf("issue.Marshal: %v", err)
	}
	refPath := issue.RefPrefix + id.String()
	if err := app.Store.WriteEntity(refPath, "issue.md", data, "Add test issue"); err != nil {
		t.Fatalf("WriteEntity: %v", err)
	}

	stdin := `---
title: Replaced title
---

Replaced body.
`

	_, _, err = run(stdin, "issue", "edit", id.String(), "--split")
	if err != nil {
		t.Fatalf("issue edit --split (single block) failed: %v", err)
	}

	// Verify the issue was updated in place (same UUID, new content).
	updData, readErr := app.Store.ReadEntity(refPath, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity after single-block split: %v", readErr)
	}
	updIss, parseErr := issue.Parse(updData)
	if parseErr != nil {
		t.Fatalf("Parse after single-block split: %v", parseErr)
	}

	if updIss.Title != "Replaced title" {
		t.Fatalf("expected title 'Replaced title', got %q", updIss.Title)
	}
	if !strings.Contains(updIss.Body, "Replaced body") {
		t.Fatalf("expected body to contain 'Replaced body', got %q", updIss.Body)
	}
	// No new issues chained — Blocks should be empty.
	if len(updIss.Blocks) != 0 {
		t.Fatalf("expected no Blocks after single-block split, got %v", updIss.Blocks)
	}
}

// TestIssueEdit_Split_RejectsEmptyTitleSingleBlock verifies that a single-block
// split with no title in the stdin frontmatter is rejected and the original
// issue's title is preserved. Regression test for the silent title-wipe bug
// where callers piped body-only content and saw the title replaced with "".
func TestIssueEdit_Split_RejectsEmptyTitleSingleBlock(t *testing.T) {
	app, run := setupSplitTest(t)

	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7: %v", err)
	}
	now := time.Now()
	orig := &issue.Issue{
		ID:        id,
		Title:     "Original title must survive",
		State:     issue.StatePending,
		Milestone: "v0.1",
		Created:   now,
		Updated:   now,
		Body:      "Original body.",
	}
	data, err := issue.Marshal(orig)
	if err != nil {
		t.Fatalf("issue.Marshal: %v", err)
	}
	refPath := issue.RefPrefix + id.String()
	if err := app.Store.WriteEntity(refPath, "issue.md", data, "Add test issue"); err != nil {
		t.Fatalf("WriteEntity: %v", err)
	}

	// Body-only stdin with frontmatter that has no title field.
	stdin := `---
---

Only a body, no title.
`

	_, _, err = run(stdin, "issue", "edit", id.String(), "--split")
	if err == nil {
		t.Fatal("expected error for missing title, got nil")
	}
	if !strings.Contains(err.Error(), "title is required") {
		t.Errorf("expected 'title is required' in error, got: %v", err)
	}

	// Original issue must be unchanged.
	updData, readErr := app.Store.ReadEntity(refPath, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity: %v", readErr)
	}
	updIss, parseErr := issue.Parse(updData)
	if parseErr != nil {
		t.Fatalf("Parse: %v", parseErr)
	}
	if updIss.Title != "Original title must survive" {
		t.Errorf("title should be unchanged after rejected split, got %q", updIss.Title)
	}
	if !strings.Contains(updIss.Body, "Original body") {
		t.Errorf("body should be unchanged after rejected split, got %q", updIss.Body)
	}
}

// TestIssueEdit_Split_RejectsEmptyTitleMultiBlock verifies that a multi-block
// split is rejected if any block lacks a title, and the original issue plus
// any to-be-created blocks remain unwritten (atomic reject).
func TestIssueEdit_Split_RejectsEmptyTitleMultiBlock(t *testing.T) {
	app, run := setupSplitTest(t)

	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid.NewV7: %v", err)
	}
	now := time.Now()
	orig := &issue.Issue{
		ID:        id,
		Title:     "Original title",
		State:     issue.StatePending,
		Milestone: "v0.1",
		Created:   now,
		Updated:   now,
		Body:      "Original body.",
	}
	data, err := issue.Marshal(orig)
	if err != nil {
		t.Fatalf("issue.Marshal: %v", err)
	}
	refPath := issue.RefPrefix + id.String()
	if err := app.Store.WriteEntity(refPath, "issue.md", data, "Add test issue"); err != nil {
		t.Fatalf("WriteEntity: %v", err)
	}

	// Block 0 has a title; block 1 has title: "" (empty string).
	// SplitBatch only recognizes block boundaries when the next line starts
	// with "title:", so we use an explicit but empty title to trigger the
	// split and then exercise the missing-title validation on block 1.
	stdin := `---
title: First block has a title
---

First body.

---
title:
---

Second block's title is the empty string.
`

	_, _, err = run(stdin, "issue", "edit", id.String(), "--split")
	if err == nil {
		t.Fatal("expected error for missing title in block 2, got nil")
	}
	if !strings.Contains(err.Error(), "title is required") {
		t.Errorf("expected 'title is required' in error, got: %v", err)
	}

	// Original issue must be unchanged.
	updData, readErr := app.Store.ReadEntity(refPath, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity: %v", readErr)
	}
	updIss, parseErr := issue.Parse(updData)
	if parseErr != nil {
		t.Fatalf("Parse: %v", parseErr)
	}
	if updIss.Title != "Original title" {
		t.Errorf("original title should be unchanged after rejected split, got %q", updIss.Title)
	}
}

// TestIssueEdit_DestructiveFlagsMutuallyExclusive verifies that cobra rejects
// any two of --split, --merge and --purge in the same invocation.
func TestIssueEdit_DestructiveFlagsMutuallyExclusive(t *testing.T) {
	_, run := setupSplitTest(t)

	pairs := [][]string{
		{"--split", "--purge"},
		{"--split", "--merge", "other"},
		{"--purge", "--merge", "other"},
	}
	for _, flags := range pairs {
		args := append([]string{"issue", "edit", "HEAD"}, flags...)
		_, _, err := run("", args...)
		if err == nil {
			t.Errorf("expected error for %v, got nil", flags)
			continue
		}
		if !strings.Contains(err.Error(), "none of the others can be") {
			t.Errorf("expected mutual-exclusion error for %v, got: %v", flags, err)
		}
	}
}

// TestIssueEditSplit_SingleBlockPreservesOutgoingEdges verifies that replacing
// an issue's content with a single-block --split keeps its outgoing blocks
// edges. A single block is the body-replacement case; dropping the edges there
// is silent data loss, and it cannot be undone once a downstream issue is done
// or cancelled, because addBlockEdge refuses to give a done target new
// dependencies.
func TestIssueEditSplit_SingleBlockPreservesOutgoingEdges(t *testing.T) {
	app, run := setupSplitTest(t)

	origUUID, downUUID := createSplitTestIssueWithDownstream(t, app, "upstream")

	stdin := `---
title: upstream
---
replacement body
`
	if _, _, err := run(stdin, "issue", "edit", origUUID, "--split"); err != nil {
		t.Fatalf("--split: %v", err)
	}

	data, err := app.Store.ReadEntity(issue.RefPrefix+origUUID, "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity: %v", err)
	}
	after, err := issue.Parse(data)
	if err != nil {
		t.Fatalf("issue.Parse: %v", err)
	}

	if !strings.Contains(after.Body, "replacement body") {
		t.Errorf("body not replaced: %q", after.Body)
	}
	if len(after.Blocks) != 1 || after.Blocks[0].String() != downUUID {
		t.Errorf("split dropped the outgoing edge: Blocks = %v, want [%s]", after.Blocks, downUUID)
	}

	// The downstream's reverse edge is deliberately not rewritten on this path,
	// because the original keeps its identity. Assert it, so a future change
	// that "helpfully" cleans up downstream issues here cannot pass silently
	// while leaving the graph asymmetric.
	downData, err := app.Store.ReadEntity(issue.RefPrefix+downUUID, "issue.md")
	if err != nil {
		t.Fatalf("ReadEntity downstream: %v", err)
	}
	downIss, err := issue.Parse(downData)
	if err != nil {
		t.Fatalf("Parse downstream: %v", err)
	}
	if len(downIss.BlockedBy) != 1 || downIss.BlockedBy[0].String() != origUUID {
		t.Errorf("downstream reverse edge broken: BlockedBy = %v, want [%s]", downIss.BlockedBy, origUUID)
	}
}
