// ABOUTME: Implementation of the issue list command: loads all issues, applies
// ABOUTME: filters (--all, --milestone, --state), and renders in human or JSON format.
package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/gofrs/uuid/v5"
	"github.com/spf13/cobra"

	"github.com/perigrin/git-zhi/internal/graph"
	"github.com/perigrin/git-zhi/internal/issue"
)

// stateIcon maps issue states to single-character display icons.
var stateIcon = map[issue.State]string{
	issue.StateInProgress: "●",
	issue.StatePending:    "○",
	issue.StateDone:       "✓",
	issue.StateCancelled:  "✗",
	issue.StateReopened:   "↻",
}

// filterReady narrows issues to those in the chain-wide ready set: pending or
// reopened, with every blocker done or cancelled. Readiness is a property of
// the whole graph, so it is computed over all issues and then intersected with
// the caller's filtered selection.
func filterReady(app *App, issues []*issue.Issue) ([]*issue.Issue, error) {
	all, err := issue.LoadAllIssues(app.Store)
	if err != nil {
		return nil, fmt.Errorf("load issues for --ready: %w", err)
	}
	g, err := graph.Build(all)
	if err != nil {
		return nil, fmt.Errorf("build graph for --ready: %w", err)
	}

	ready := make(map[uuid.UUID]bool)
	for _, iss := range g.ReadySet() {
		ready[iss.ID] = true
	}

	filtered := issues[:0:0]
	for _, iss := range issues {
		if ready[iss.ID] {
			filtered = append(filtered, iss)
		}
	}
	return filtered, nil
}

// runIssueList loads all issues from storage, applies the active filters, and
// renders the result in human-readable table format or as a JSON array.
func runIssueList(cmd *cobra.Command, args []string) error {
	app := GetApp(cmd.Context())
	if app == nil {
		return fmt.Errorf("no git repository found")
	}

	includeAll, _ := cmd.Flags().GetBool("all")
	milestoneFilter, _ := cmd.Flags().GetString("milestone")
	stateFilter, _ := cmd.Flags().GetString("state")
	labelFilter, _ := cmd.Flags().GetString("label")
	assignedFilter, _ := cmd.Flags().GetString("assigned")
	readyOnly, _ := cmd.Flags().GetBool("ready")

	// Treat --state all as equivalent to --all.
	if stateFilter == "all" {
		includeAll = true
		stateFilter = ""
	}

	// Validate --state flag against known states.
	validStates := []string{
		string(issue.StatePending),
		string(issue.StateInProgress),
		string(issue.StateDone),
		string(issue.StateCancelled),
	}
	if stateFilter != "" {
		valid := false
		for _, s := range validStates {
			if stateFilter == s {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid --state %q: valid states are %s, all", stateFilter, strings.Join(validStates, ", "))
		}
	}

	refs, err := app.Store.ListRefs(issue.RefPrefix)
	if err != nil {
		return fmt.Errorf("list issue refs: %w", err)
	}

	// Sort lexicographically — UUIDv7 encodes creation time, so this
	// gives chronological order without loading issue content.
	sort.Strings(refs)

	var issues []*issue.Issue

	for _, refPath := range refs {
		raw, err := app.Store.ReadEntity(refPath, "issue.md")
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: skipping %s: %v\n", refPath, err)
			continue
		}

		iss, err := issue.Parse(raw)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: skipping %s: %v\n", refPath, err)
			continue
		}

		// Extract UUID from the ref path — not stored in frontmatter.
		uuidStr := strings.TrimPrefix(refPath, issue.RefPrefix)
		id, err := uuid.FromString(uuidStr)
		if err != nil {
			return fmt.Errorf("extract uuid from ref path %q: %w", refPath, err)
		}
		iss.ID = id

		// Apply --state filter first (overrides --all for state selection).
		if stateFilter != "" {
			if string(iss.State) != stateFilter {
				continue
			}
		} else if !includeAll && !readyOnly {
			// Default: show only active states. Skipped under --ready, which
			// has its own notion of what counts (pending or reopened, all
			// blockers resolved) — applying this first dropped reopened issues
			// before the ready filter could consider them.
			if iss.State != issue.StatePending && iss.State != issue.StateInProgress {
				continue
			}
		}

		// Apply --milestone filter.
		if milestoneFilter != "" && iss.Milestone != milestoneFilter {
			continue
		}

		// Apply --label filter.
		if labelFilter != "" {
			found := false
			for _, l := range iss.Labels {
				if l == labelFilter {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		// Apply --assigned filter.
		if assignedFilter != "" && iss.Assigned != assignedFilter {
			continue
		}

		issues = append(issues, iss)
	}

	// Apply --ready: keep only issues whose blockers are all resolved. The
	// graph is built from every issue, not the filtered set, so a blocker
	// excluded by --milestone or --state still counts against readiness.
	if readyOnly {
		issues, err = filterReady(app, issues)
		if err != nil {
			return err
		}
	}

	format, _ := cmd.Root().PersistentFlags().GetString("format")
	if format == "json" {
		// list returns the Issue struct directly (summary view) while show
		// returns IssueJSON with parsed sections (detail view). This is
		// intentional — list is for scanning, show is for deep inspection.
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if issues == nil {
			issues = []*issue.Issue{}
		}
		return enc.Encode(issues)
	}

	return listHuman(cmd, issues, readyOnly)
}

// listHuman renders the issue list as a human-readable table with state icons.
func listHuman(cmd *cobra.Command, issues []*issue.Issue, readyOnly bool) error {
	w := cmd.OutOrStdout()
	for _, iss := range issues {
		icon := stateIcon[iss.State]
		if icon == "" {
			icon = "?"
		}
		line := fmt.Sprintf("  %s  %-40s %s %s",
			issue.ShortID(iss.ID),
			iss.Title,
			icon,
			string(iss.State),
		)
		// Under --ready every blocker is done or cancelled, so the annotation
		// would contradict the flag on every line.
		if len(iss.BlockedBy) > 0 && !readyOnly {
			prefixes := make([]string, len(iss.BlockedBy))
			for i, id := range iss.BlockedBy {
				prefixes[i] = issue.ShortID(id)
			}
			line += fmt.Sprintf(" (blocked by %s)", strings.Join(prefixes, ", "))
		}
		fmt.Fprintln(w, line)
	}
	return nil
}
