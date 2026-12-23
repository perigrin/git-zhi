// ABOUTME: Tests for 'issue edit --body': stdin body replacement, editor
// ABOUTME: integration, combined with other flags, and YAML-like body content handling.
package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/perigrin/git-zhi/internal/cli"
	"github.com/perigrin/git-zhi/internal/issue"
)

func TestIssueEditBody_StdinReplace(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue with body to replace")
	prefix := issue.Short(uuidStr)

	newBody := "Updated acceptance criteria\n\n- [ ] New criterion"
	_, _, err := runWithStdin(app, newBody, "issue", "edit", prefix, "--body", "-")
	if err != nil {
		t.Fatalf("issue edit --body failed: %v", err)
	}

	// Verify body was replaced
	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "Updated acceptance criteria") {
		t.Fatalf("expected body to contain new content, got: %q", iss.Body)
	}
	if !strings.Contains(iss.Body, "New criterion") {
		t.Fatalf("expected body to contain checkbox, got: %q", iss.Body)
	}
}

func TestIssueEditBody_CombinedWithState(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue for combined edit")
	prefix := issue.Short(uuidStr)

	newBody := "New body after state change"
	_, _, err := runWithStdin(app, newBody, "issue", "edit", prefix, "--body", "-", "--state", "start")
	if err != nil {
		t.Fatalf("issue edit --body --state start failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if iss.State != issue.StateInProgress {
		t.Fatalf("expected state %q, got %q", issue.StateInProgress, iss.State)
	}
	if !strings.Contains(iss.Body, "New body after state change") {
		t.Fatalf("expected new body content, got: %q", iss.Body)
	}
}

func TestIssueEditBody_YAMLLikeContent(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue with tricky body")
	prefix := issue.Short(uuidStr)

	// Body contains YAML frontmatter markers — should be stored as body, not parsed
	newBody := "---\ntitle: \"This is NOT a new issue\"\n---\n\nJust some markdown with dashes."
	_, _, err := runWithStdin(app, newBody, "issue", "edit", prefix, "--body", "-")
	if err != nil {
		t.Fatalf("issue edit --body failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	// The YAML-like content should be in the body, not interpreted as frontmatter
	if !strings.Contains(iss.Body, "This is NOT a new issue") {
		t.Fatalf("expected YAML-like content in body, got: %q", iss.Body)
	}
	// Title should be unchanged
	if iss.Title != "Issue with tricky body" {
		t.Fatalf("expected original title, got: %q", iss.Title)
	}
}

func TestIssueEditBody_EmptyStdin(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue should keep body")

	// Set an initial body
	ref := issue.RefPrefix + uuidStr
	content, _ := app.Store.ReadEntity(ref, "issue.md")
	iss, _ := issue.Parse(content)
	originalBody := iss.Body

	prefix := issue.Short(uuidStr)
	// Empty stdin triggers the editor path. Set GIT_EDITOR to a no-op so
	// the test doesn't hang waiting for a TTY (e.g., vi in CI).
	t.Setenv("GIT_EDITOR", "true")
	// Empty value (editor path) — body should not change (or error gracefully)
	_, _, err := runWithStdin(app, "", "issue", "edit", prefix, "--body", "")
	// Either succeeds with no change or errors — both acceptable
	if err == nil {
		content2, _ := app.Store.ReadEntity(ref, "issue.md")
		iss2, _ := issue.Parse(content2)
		if iss2.Body != originalBody {
			t.Fatalf("empty stdin should not change body, was %q, now %q", originalBody, iss2.Body)
		}
	}
	_ = fmt.Sprintf("error case also acceptable: %v", err)
}

func TestIssueEditBody_EditorIntegration(t *testing.T) {
	app, _ := setupEditTest(t)

	// Create an issue with a known body
	id := createEditTestIssue(t, app, "Editor test issue")
	ref := issue.RefPrefix + id
	// Set an initial body via stdin sentinel
	_, _, err := runWithStdin(app, "Original body content", "issue", "edit", issue.Short(id), "--body", "-")
	if err != nil {
		t.Fatalf("setup body failed: %v", err)
	}

	// Create a script that acts as $EDITOR — appends a line to the file
	editorScript := filepath.Join(t.TempDir(), "test-editor.sh")
	if writeErr := os.WriteFile(editorScript, []byte("#!/bin/sh\necho 'Added by editor' >> \"$1\"\n"), 0755); writeErr != nil {
		t.Fatalf("write editor script: %v", writeErr)
	}

	// Run --body "" (empty string triggers editor path). We need to simulate
	// a TTY-like scenario. Since we can't easily make stdin a TTY in tests,
	// we invoke the editor function directly. For now, set GIT_EDITOR env and
	// use a custom run that doesn't pipe stdin.
	stdout := new(bytes.Buffer)
	stderr := new(bytes.Buffer)
	cmd := cli.NewRootCommand()
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	// Empty value triggers editor path
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"issue", "edit", issue.Short(id), "--body", ""})
	cmd.SetContext(cli.WithApp(context.Background(), app))
	t.Setenv("GIT_EDITOR", editorScript)
	err = cmd.Execute()
	if err != nil {
		t.Fatalf("issue edit --body (editor) failed: %v", err)
	}

	// Verify the body was modified by the editor
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "Added by editor") {
		t.Fatalf("expected editor modification in body, got: %q", iss.Body)
	}
	if !strings.Contains(iss.Body, "Original body content") {
		t.Fatalf("expected original content preserved, got: %q", iss.Body)
	}
}

func TestIssueEditBody_EditorNonZeroExit(t *testing.T) {
	app, _ := setupEditTest(t)
	id := createEditTestIssue(t, app, "Editor abort test")

	// Set an initial body
	_, _, err := runWithStdin(app, "Should not change", "issue", "edit", issue.Short(id), "--body", "-")
	if err != nil {
		t.Fatalf("setup body failed: %v", err)
	}

	// Editor that exits non-zero
	editorScript := filepath.Join(t.TempDir(), "fail-editor.sh")
	if writeErr := os.WriteFile(editorScript, []byte("#!/bin/sh\nexit 1\n"), 0755); writeErr != nil {
		t.Fatalf("write editor script: %v", writeErr)
	}

	stdout := new(bytes.Buffer)
	stderr := new(bytes.Buffer)
	cmd := cli.NewRootCommand()
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"issue", "edit", issue.Short(id), "--body", ""})
	cmd.SetContext(cli.WithApp(context.Background(), app))
	t.Setenv("GIT_EDITOR", editorScript)
	err = cmd.Execute()
	// Should error or leave body unchanged
	if err == nil {
		ref := issue.RefPrefix + id
		content, _ := app.Store.ReadEntity(ref, "issue.md")
		iss, _ := issue.Parse(content)
		if !strings.Contains(iss.Body, "Should not change") {
			t.Fatalf("expected body unchanged after editor abort, got: %q", iss.Body)
		}
	}
}

// TestIssueEditBody_InlineValue verifies that --body "text" stores the inline
// value without reading from stdin.
func TestIssueEditBody_InlineValue(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue for inline body")
	prefix := issue.Short(uuidStr)

	_, _, err := runWithStdin(app, "", "issue", "edit", prefix, "--body", "Line one.\n\nLine two.")
	if err != nil {
		t.Fatalf("issue edit --body <value> failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "Line one.") {
		t.Fatalf("expected body to contain 'Line one.', got: %q", iss.Body)
	}
	if !strings.Contains(iss.Body, "Line two.") {
		t.Fatalf("expected body to contain 'Line two.', got: %q", iss.Body)
	}
}

// TestIssueEditBody_SingleToken verifies that --body "single token" persists correctly.
func TestIssueEditBody_SingleToken(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue for single token body")
	prefix := issue.Short(uuidStr)

	_, _, err := runWithStdin(app, "", "issue", "edit", prefix, "--body", "single token")
	if err != nil {
		t.Fatalf("issue edit --body 'single token' failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "single token") {
		t.Fatalf("expected body to contain 'single token', got: %q", iss.Body)
	}
}

// TestIssueEditBody_StdinSentinel verifies that --body - reads from stdin.
func TestIssueEditBody_StdinSentinel(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue for stdin sentinel")
	prefix := issue.Short(uuidStr)

	_, _, err := runWithStdin(app, "piped content", "issue", "edit", prefix, "--body", "-")
	if err != nil {
		t.Fatalf("issue edit --body - failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "piped content") {
		t.Fatalf("expected body to contain 'piped content', got: %q", iss.Body)
	}
}

// TestIssueEditBody_InlineVsStdinPrecedence verifies that inline value takes
// precedence over stdin when both are provided.
func TestIssueEditBody_InlineVsStdinPrecedence(t *testing.T) {
	app, _ := setupEditTest(t)
	uuidStr := createEditTestIssue(t, app, "Issue for precedence test")
	prefix := issue.Short(uuidStr)

	// Inline value + stdin content: inline should win
	_, _, err := runWithStdin(app, "stdin content (should be ignored)", "issue", "edit", prefix, "--body", "inline wins")
	if err != nil {
		t.Fatalf("issue edit --body <value> with stdin failed: %v", err)
	}

	ref := issue.RefPrefix + uuidStr
	content, readErr := app.Store.ReadEntity(ref, "issue.md")
	if readErr != nil {
		t.Fatalf("ReadEntity failed: %v", readErr)
	}
	iss, parseErr := issue.Parse(content)
	if parseErr != nil {
		t.Fatalf("Parse failed: %v", parseErr)
	}
	if !strings.Contains(iss.Body, "inline wins") {
		t.Fatalf("expected inline value to win, got: %q", iss.Body)
	}
	if strings.Contains(iss.Body, "stdin content") {
		t.Fatalf("expected stdin content to be ignored, got: %q", iss.Body)
	}
}
