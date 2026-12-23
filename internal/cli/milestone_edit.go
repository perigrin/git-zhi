// ABOUTME: Implementation of the milestone edit command: due date, rename,
// ABOUTME: body/resolution/postmortem, tag/untag, --resolve and --state.
package cli

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/perigrin/git-zhi/internal/issue"
	"github.com/perigrin/git-zhi/internal/milestone"
)

// knownMilestoneEditFlags lists all flags that constitute a valid edit operation.
var knownMilestoneEditFlags = []string{"due", "name", "tag", "untag", "resolve", "state", "body", "resolution", "postmortem"}

// runMilestoneEdit loads a milestone, applies --due, --name, --tag, and/or
// --untag changes. On rename, the old ref is deleted and all issues'
// Milestone field is updated to the new name. --tag and --untag create and
// delete named tag refs pointing to the milestone ref.
func runMilestoneEdit(cmd *cobra.Command, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("milestone edit requires exactly one argument: <name>")
	}
	name := args[0]

	app := GetApp(cmd.Context())
	if app == nil {
		return fmt.Errorf("no git repository found")
	}

	// Require at least one known flag.
	anyFlagSet := false
	for _, f := range knownMilestoneEditFlags {
		if cmd.Flags().Changed(f) {
			anyFlagSet = true
			break
		}
	}
	if !anyFlagSet {
		return fmt.Errorf("no changes specified: use --due, --name, --body, --resolution, --postmortem, --state, --tag, --untag, or --resolve")
	}

	ms, err := milestone.LoadMilestone(app.Store, name)
	if err != nil {
		return fmt.Errorf("milestone %q not found: %w", name, err)
	}

	w := cmd.OutOrStdout()

	// Apply --body / --resolution / --postmortem before anything that can return
	// early. --state complete with a --postmortem is the natural way to close a
	// milestone out, and applying these afterwards would silently discard them.
	contentChanged, err := applyMilestoneWrites(cmd, ms, w)
	if err != nil {
		return err
	}
	// Persist now only when a path that returns early follows, and no rename
	// will rewrite the ref anyway. --resolve never persists, and --state's
	// gates can fail after the content flags have already reported success —
	// losing a postmortem to a gate failure is the routine case, since failing
	// is what gates are for. Everything else falls through to the single write
	// below, so --due combined with a content flag produces one commit rather
	// than two.
	earlyReturn := cmd.Flags().Changed("resolve") || cmd.Flags().Changed("state")
	if contentChanged && earlyReturn && !cmd.Flags().Changed("name") {
		data, marshalErr := milestone.MarshalMilestone(ms)
		if marshalErr != nil {
			return fmt.Errorf("marshal milestone: %w", marshalErr)
		}
		if writeErr := app.Store.WriteEntity(milestone.RefPrefix+name, "milestone.yaml", data, "Edit milestone: "+name); writeErr != nil {
			return fmt.Errorf("write milestone: %w", writeErr)
		}
		contentChanged = false
	}

	// Apply --resolve: execute the milestone's resolution command and report results.
	if cmd.Flags().Changed("resolve") {
		return runMilestoneResolve(app, ms, w)
	}

	// Apply --state: "complete" runs quality gates before transitioning,
	// "reopen" transitions a completed milestone back to open.
	if cmd.Flags().Changed("state") {
		stateVal, _ := cmd.Flags().GetString("state")
		switch stateVal {
		case "complete":
			verifyTimeout, _ := cmd.Flags().GetInt("timeout")
			if verifyTimeout < 0 {
				return fmt.Errorf("invalid --timeout %d: must be a positive number of seconds, or omit it for verify's default", verifyTimeout)
			}
			force, _ := cmd.Flags().GetBool("force")
			return runMilestoneComplete(app, ms, w, verifyTimeout, force)
		case "stop":
			return runMilestoneStop(app, ms, w)
		case "reopen":
			return runMilestoneReopen(app, ms, w)
		default:
			return fmt.Errorf("unsupported milestone state %q: use 'complete', 'stop' or 'reopen'", stateVal)
		}
	}

	// Apply --due change.
	if cmd.Flags().Changed("due") {
		dueStr, _ := cmd.Flags().GetString("due")
		if dueStr == "none" {
			fmt.Fprintf(w, "%s: due → (cleared)\n", ms.Name)
			ms.Due = nil
		} else {
			due, err := time.Parse("2006-01-02", dueStr)
			if err != nil {
				return fmt.Errorf("invalid --due date %q: use YYYY-MM-DD format", dueStr)
			}
			fmt.Fprintf(w, "%s: due → %s\n", ms.Name, due.Format("Jan 02 2006"))
			ms.Due = &due
		}
	}

	// Apply --name change (rename).
	newName, _ := cmd.Flags().GetString("name")
	if cmd.Flags().Changed("name") {
		if newName == name {
			return fmt.Errorf("new name is the same as the current name")
		}
		if err := milestone.ValidateMilestoneName(newName); err != nil {
			return err
		}
		newRef := milestone.RefPrefix + newName
		if app.Store.RefExists(newRef) {
			return fmt.Errorf("milestone %q already exists", newName)
		}

		fmt.Fprintf(w, "%s: name → %s\n", name, newName)
		ms.Name = newName

		// Write new ref with updated name.
		data, err := milestone.MarshalMilestone(ms)
		if err != nil {
			return fmt.Errorf("marshal milestone: %w", err)
		}
		if err := app.Store.WriteEntity(newRef, "milestone.yaml", data, "Rename milestone: "+name+" → "+newName); err != nil {
			return fmt.Errorf("write new milestone ref: %w", err)
		}

		// Delete old ref.
		oldRef := milestone.RefPrefix + name
		if err := app.Store.DeleteRef(oldRef); err != nil {
			return fmt.Errorf("delete old milestone ref: %w", err)
		}

		// Update all issues that belong to the old milestone.
		if err := updateIssuesMilestone(app, name, newName); err != nil {
			return fmt.Errorf("update issue milestones: %w", err)
		}

		// Tag/untag operations after rename use the new milestone name.
		name = newName
	} else if cmd.Flags().Changed("due") || contentChanged {
		// Persist field changes (no rename, so write to the existing ref).
		data, err := milestone.MarshalMilestone(ms)
		if err != nil {
			return fmt.Errorf("marshal milestone: %w", err)
		}
		refPath := milestone.RefPrefix + name
		if err := app.Store.WriteEntity(refPath, "milestone.yaml", data, "Edit milestone: "+name); err != nil {
			return fmt.Errorf("write milestone: %w", err)
		}
	}

	// Apply --tag: create a tag ref pointing to this milestone.
	if cmd.Flags().Changed("tag") {
		tagName, _ := cmd.Flags().GetString("tag")
		tagRef := "refs/zhi/_/tags/" + tagName
		refPath := milestone.RefPrefix + name
		if err := app.Store.WriteEntity(tagRef, "tag.txt", []byte(refPath), "Tag milestone: "+tagName); err != nil {
			return fmt.Errorf("write tag ref: %w", err)
		}
	}

	// Apply --untag: delete the named tag ref.
	if cmd.Flags().Changed("untag") {
		tagName, _ := cmd.Flags().GetString("untag")
		tagRef := "refs/zhi/_/tags/" + tagName
		if err := app.Store.DeleteRef(tagRef); err != nil {
			return fmt.Errorf("delete tag ref: %w", err)
		}
	}

	return nil
}

// runMilestoneResolve executes the milestone's resolution command via `sh -c`
// in the repository working directory. Stdout and stderr from the command are
// written to w. Returns an error wrapping the command's exit status when the
// command exits non-zero, or an error if no resolution command is configured.
func runMilestoneResolve(app *App, ms *milestone.Milestone, w io.Writer) error {
	if ms.Resolution == "" {
		return fmt.Errorf("no resolution command configured for milestone %s", ms.Name)
	}

	// Determine the repository working directory for subprocess execution.
	wt, err := app.Repo.Worktree()
	if err != nil {
		return fmt.Errorf("get repo worktree: %w", err)
	}
	repoRoot := wt.Filesystem.Root()

	cmd := exec.Command("sh", "-c", ms.Resolution)
	cmd.Dir = repoRoot
	cmd.Stdout = w
	cmd.Stderr = w

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("resolution command failed: %w", err)
	}
	return nil
}

// VerifyGateArgs builds the argument vector for the verify gate subprocess.
// A zero timeout means "leave it to verify's own default" so the gate does not
// hardcode a second copy of it.
func VerifyGateArgs(milestoneName string, timeout int) []string {
	args := []string{"verify", milestoneName}
	if timeout > 0 {
		args = append(args, "--timeout", strconv.Itoa(timeout))
	}
	return args
}

// clearSentinel is the value that clears a text field, matching --due none.
const clearSentinel = "none"

// readTextArg resolves a text-valued flag: "-" reads stdin, anything else is
// used literally. Mirrors issue edit --body, so multi-line markdown never has
// to survive shell quoting.
//
// ok is false when "-" produced nothing, which the caller must treat as "leave
// the field alone". A generator that fails and emits an empty stream should not
// erase the field it was meant to fill.
func readTextArg(cmd *cobra.Command, flagName, value string) (text string, ok bool, err error) {
	if value != "-" {
		return strings.TrimSpace(value), true, nil
	}
	if ttyErr := rejectInteractiveStdin(cmd, flagName); ttyErr != nil {
		return "", false, ttyErr
	}
	raw, readErr := io.ReadAll(cmd.InOrStdin())
	if readErr != nil {
		return "", false, fmt.Errorf("read from stdin: %w", readErr)
	}
	trimmed := strings.TrimSpace(string(raw))
	return trimmed, trimmed != "", nil
}

// stdinFlagCount reports how many of the named flags asked to read stdin.
// Only one can: the first consumes the stream and the rest see EOF, which
// combined with the empty-stdin rule would silently leave fields unset.
func stdinFlagCount(cmd *cobra.Command, names ...string) int {
	n := 0
	for _, name := range names {
		if v, _ := cmd.Flags().GetString(name); cmd.Flags().Changed(name) && v == "-" {
			n++
		}
	}
	return n
}

// applyMilestoneWrites applies --body, --resolution and --postmortem to ms,
// reporting whether anything changed.
func applyMilestoneWrites(cmd *cobra.Command, ms *milestone.Milestone, w io.Writer) (bool, error) {
	if n := stdinFlagCount(cmd, "body", "resolution", "postmortem"); n > 1 {
		return false, fmt.Errorf("only one flag can read stdin with '-'; %d asked for it", n)
	}

	changed := false

	if cmd.Flags().Changed("body") {
		value, _ := cmd.Flags().GetString("body")
		if value == "" {
			// Empty value opens $EDITOR on the current body, matching issue edit.
			edited, err := editBodyInEditor(ms.Body)
			if err != nil {
				return false, fmt.Errorf("--body: editor: %w", err)
			}
			if edited != ms.Body {
				ms.Body = edited
				fmt.Fprintf(w, "%s: body updated\n", ms.Name)
				changed = true
			}
		} else {
			body, ok, err := readTextArg(cmd, "body", value)
			if err != nil {
				return false, fmt.Errorf("--body: %w", err)
			}
			if ok {
				ms.Body = body
				fmt.Fprintf(w, "%s: body updated\n", ms.Name)
				changed = true
			} else {
				return false, fmt.Errorf("%s: --body - read empty input; body left unchanged", ms.Name)
			}
		}
	}

	if cmd.Flags().Changed("resolution") {
		value, _ := cmd.Flags().GetString("resolution")
		if value == clearSentinel {
			ms.Resolution = ""
			fmt.Fprintf(w, "%s: resolution → (cleared)\n", ms.Name)
			changed = true
		} else {
			resolution, ok, err := readTextArg(cmd, "resolution", value)
			if err != nil {
				return false, fmt.Errorf("--resolution: %w", err)
			}
			if ok {
				ms.Resolution = resolution
				fmt.Fprintf(w, "%s: resolution → %s\n", ms.Name, resolution)
				changed = true
			} else {
				return false, fmt.Errorf("%s: --resolution - read empty input; resolution left unchanged", ms.Name)
			}
		}
	}

	if cmd.Flags().Changed("postmortem") {
		value, _ := cmd.Flags().GetString("postmortem")
		postmortem, ok, err := readTextArg(cmd, "postmortem", value)
		if err != nil {
			return false, fmt.Errorf("--postmortem: %w", err)
		}
		if ok {
			ms.Postmortem = postmortem
			fmt.Fprintf(w, "%s: postmortem attached\n", ms.Name)
			changed = true
		} else {
			return false, fmt.Errorf("%s: --postmortem - read empty input; postmortem left unchanged", ms.Name)
		}
	}

	return changed, nil
}

// zeroExtractionMarker is the substring unique to verify's own error for
// extracting zero commands (internal/verify/cmd.go's "no acceptance criteria
// extracted from %d done issue(s)"). It is what --force is allowed to
// exempt: a milestone whose criteria ran and failed produces a different
// message (naming a regression, unverifiable item, or vacuous pass) and is
// never exempted, no matter what force is set to.
const zeroExtractionMarker = "no acceptance criteria extracted from"

// runMilestoneComplete enforces quality gates before marking a milestone as
// completed. Gates are applied in this order:
//  1. Issue gate: all issues in the milestone must be done or cancelled.
//  2. Resolution gate: the milestone's resolution command (if any) must pass.
//  3. Verify gate: if git-zhi is on PATH, run `git-zhi verify`, forwarding
//     verifyTimeout when non-zero; if not on PATH, warn
//     and skip. The gate runs as a subprocess because internal/verify imports
//     this package, so it cannot be called in-process.
//
// force exempts only the verify gate's zero-extraction failure — a
// milestone whose issues carried no runnable criteria — so a deliberately
// criteria-free milestone can still close. It does not skip the issue or
// resolution gates, and it does not exempt a verify failure that ran
// criteria and found a regression, an unverifiable item, or a vacuous pass.
//
// If all gates pass, the milestone State is set to "completed", the Completed
// timestamp is recorded, and the milestone is written back to storage.
func runMilestoneComplete(app *App, ms *milestone.Milestone, w io.Writer, verifyTimeout int, force bool) error {
	// Gate 1: all issues in the milestone must be done or cancelled.
	allIssues, err := issue.LoadAllIssues(app.Store)
	if err != nil {
		return fmt.Errorf("load issues: %w", err)
	}
	var blocking []string
	for _, iss := range allIssues {
		if iss.Milestone != ms.Name {
			continue
		}
		if iss.State != issue.StateDone && iss.State != issue.StateCancelled {
			blocking = append(blocking, fmt.Sprintf("  %s  %s (%s)", issue.ShortID(iss.ID), iss.Title, iss.State))
		}
	}
	if len(blocking) > 0 {
		return fmt.Errorf("cannot complete milestone %s: %d issue(s) are not done or cancelled:\n%s",
			ms.Name, len(blocking), strings.Join(blocking, "\n"))
	}

	// Gate 2: run the resolution command if configured.
	if ms.Resolution != "" {
		if err := runMilestoneResolve(app, ms, w); err != nil {
			return err
		}
	}

	// Gate 3: run `git-zhi verify` if git-zhi is on PATH; warn and skip if not.
	zhiPath, lookErr := exec.LookPath("git-zhi")
	if lookErr != nil {
		fmt.Fprintf(w, "warning: git-zhi not found on PATH; skipping verify gate\n")
	} else {
		wt, wtErr := app.Repo.Worktree()
		if wtErr != nil {
			return fmt.Errorf("get repo worktree: %w", wtErr)
		}
		repoRoot := wt.Filesystem.Root()

		limit := "verify's default"
		if verifyTimeout > 0 {
			limit = fmt.Sprintf("%ds", verifyTimeout)
		}
		fmt.Fprintf(w, "Running verify gate over %s (per-criterion timeout: %s; every acceptance criterion re-runs, so this can take a while)...\n", ms.Name, limit)

		// Captured alongside the live stream to w so a zero-extraction failure
		// can be told apart from a genuine one: the two produce different
		// error text, and only the capture lets --force distinguish them
		// without re-running verify a second time.
		var captured bytes.Buffer
		teed := io.MultiWriter(w, &captured)

		verifyCmd := exec.Command(zhiPath, VerifyGateArgs(ms.Name, verifyTimeout)...)
		verifyCmd.Dir = repoRoot
		verifyCmd.Stdout = teed
		verifyCmd.Stderr = teed
		if runErr := verifyCmd.Run(); runErr != nil {
			if force && strings.Contains(captured.String(), zeroExtractionMarker) {
				fmt.Fprintf(w, "%s: --force exempts the empty-criteria verify failure; a genuine regression still refuses to close\n", ms.Name)
			} else {
				return fmt.Errorf("verify gate failed: %w", runErr)
			}
		}
	}

	// All gates passed: transition to completed.
	now := time.Now()
	ms.State = "completed"
	ms.Completed = &now

	data, err := milestone.MarshalMilestone(ms)
	if err != nil {
		return fmt.Errorf("marshal milestone: %w", err)
	}
	refPath := milestone.RefPrefix + ms.Name
	if err := app.Store.WriteEntity(refPath, "milestone.yaml", data, "Complete milestone: "+ms.Name); err != nil {
		return fmt.Errorf("write milestone: %w", err)
	}

	fmt.Fprintf(w, "%s: state → completed\n", ms.Name)
	return nil
}

// runMilestoneStop ends a milestone halted on purpose, for example by a kill
// criterion (#38). It does not run the verify gate, since criteria not being
// met is the point. It requires a postmortem, which may be attached by the
// same command, and requires every issue to be done or cancelled, so a stopped
// milestone has no work left in flight.
func runMilestoneStop(app *App, ms *milestone.Milestone, w io.Writer) error {
	if ms.Ended() {
		return fmt.Errorf("cannot stop milestone %s: it is already %s", ms.Name, ms.State)
	}
	if strings.TrimSpace(ms.Postmortem) == "" {
		return fmt.Errorf("cannot stop milestone %s: attach a postmortem saying why (--postmortem)", ms.Name)
	}
	allIssues, err := issue.LoadAllIssues(app.Store)
	if err != nil {
		return fmt.Errorf("load issues: %w", err)
	}
	var open []string
	for _, iss := range allIssues {
		if iss.Milestone == ms.Name && iss.State != issue.StateDone && iss.State != issue.StateCancelled {
			open = append(open, fmt.Sprintf("  %s  %s (%s)", issue.ShortID(iss.ID), iss.Title, iss.State))
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("cannot stop milestone %s: %d issue(s) are not done or cancelled; cancel the unbuilt ones first:\n%s",
			ms.Name, len(open), strings.Join(open, "\n"))
	}

	now := time.Now()
	ms.State = "stopped"
	ms.Completed = &now
	data, err := milestone.MarshalMilestone(ms)
	if err != nil {
		return fmt.Errorf("marshal milestone: %w", err)
	}
	if err := app.Store.WriteEntity(milestone.RefPrefix+ms.Name, "milestone.yaml", data, "Stop milestone: "+ms.Name); err != nil {
		return fmt.Errorf("write milestone: %w", err)
	}
	fmt.Fprintf(w, "%s: state → stopped\n", ms.Name)
	return nil
}

// runMilestoneReopen transitions an ended milestone back to open state.
// No quality gates are enforced on reopen. Issues in the milestone retain
// their current state.
func runMilestoneReopen(app *App, ms *milestone.Milestone, w io.Writer) error {
	state := ms.State
	if state == "" {
		state = "open"
	}
	if !ms.Ended() {
		return fmt.Errorf("cannot reopen: milestone is %s, expected completed or stopped", state)
	}

	ms.State = "open"
	ms.Completed = nil

	data, err := milestone.MarshalMilestone(ms)
	if err != nil {
		return fmt.Errorf("marshal milestone: %w", err)
	}
	refPath := milestone.RefPrefix + ms.Name
	if err := app.Store.WriteEntity(refPath, "milestone.yaml", data, "Reopen milestone: "+ms.Name); err != nil {
		return fmt.Errorf("write milestone: %w", err)
	}

	fmt.Fprintf(w, "%s: state → open (reopened)\n", ms.Name)
	return nil
}

// updateIssuesMilestone loads all issues, updates the Milestone field for any
// issue that belonged to oldName, and persists each updated issue.
func updateIssuesMilestone(app *App, oldName, newName string) error {
	issues, err := issue.LoadAllIssues(app.Store)
	if err != nil {
		return fmt.Errorf("load issues: %w", err)
	}
	for _, iss := range issues {
		if iss.Milestone != oldName {
			continue
		}
		iss.Milestone = newName
		data, err := issue.Marshal(iss)
		if err != nil {
			return fmt.Errorf("marshal issue %s: %w", iss.ID, err)
		}
		refPath := issue.RefPrefix + iss.ID.String()
		if err := app.Store.WriteEntity(refPath, "issue.md", data, "Update milestone reference: "+oldName+" → "+newName); err != nil {
			return fmt.Errorf("write issue %s: %w", iss.ID, err)
		}
	}
	return nil
}
