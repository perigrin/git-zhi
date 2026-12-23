// ABOUTME: milestone import: rebuilds a milestone and its issues from a document
// ABOUTME: written by milestone show --format markdown, keeping every issue's ID.
package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/gofrs/uuid/v5"
	"github.com/spf13/cobra"

	"github.com/perigrin/git-zhi/internal/graph"
	"github.com/perigrin/git-zhi/internal/issue"
	"github.com/perigrin/git-zhi/internal/milestone"
)

func newMilestoneImportCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <file|->",
		Short: "Rebuild a milestone and its issues from a --format markdown document",
		Long: `Reads a document written by 'milestone show <m> --format markdown' and writes
the milestone and its issues into this repository, each issue under its own
ID, so a chain can travel as a file where refs/zhi cannot be pushed.

An entity that is absent is created and one that is identical is left alone.
One that differs refuses the whole import, writing nothing, unless --replace
says the document is the newer copy. Every blocker an issue names must be in
the document or already in the repository. Label indexes are rebuilt after.
The document carries entity content, not each ref's commit history.`,
		Args: cobra.ExactArgs(1),
		RunE: runMilestoneImport,
	}
	cmd.Flags().Bool("replace", false, "overwrite entities that differ from the document")
	return cmd
}

func runMilestoneImport(cmd *cobra.Command, args []string) error {
	app := GetApp(cmd.Context())
	if app == nil {
		return fmt.Errorf("no git repository found")
	}
	var data []byte
	var err error
	if args[0] == "-" {
		if ttyErr := rejectInteractiveStdin(cmd, "import"); ttyErr != nil {
			return ttyErr
		}
		data, err = io.ReadAll(cmd.InOrStdin())
	} else {
		data, err = os.ReadFile(args[0])
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", args[0], err)
	}
	ms, issues, err := parseMilestoneMarkdown(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", args[0], err)
	}
	replace, _ := cmd.Flags().GetBool("replace")

	existing, err := issue.LoadAllIssues(app.Store)
	if err != nil {
		return fmt.Errorf("load issues: %w", err)
	}
	byID := make(map[uuid.UUID]*issue.Issue, len(existing)+len(issues))
	for _, iss := range existing {
		byID[iss.ID] = iss
	}

	// Classify every entity before writing any, so a refusal writes nothing.
	type write struct {
		ref, file, msg string
		data           []byte
	}
	var writes, conflicts []string
	var pending []write
	var created, replaced, unchanged int
	msData, err := milestone.MarshalMilestone(ms)
	if err != nil {
		return fmt.Errorf("marshal milestone: %w", err)
	}
	msRef := milestone.RefPrefix + ms.Name
	if cur, readErr := app.Store.ReadEntity(msRef, "milestone.yaml"); readErr != nil {
		pending = append(pending, write{msRef, "milestone.yaml", "Import milestone: " + ms.Name, msData})
	} else if curMs, parseErr := milestone.Parse(cur); parseErr != nil {
		return fmt.Errorf("parse existing milestone %s: %w", ms.Name, parseErr)
	} else if curData, _ := milestone.MarshalMilestone(curMs); !bytes.Equal(curData, msData) {
		conflicts = append(conflicts, "  milestone "+ms.Name)
		pending = append(pending, write{msRef, "milestone.yaml", "Import milestone (replace): " + ms.Name, msData})
	}
	for _, iss := range issues {
		data, err := issue.Marshal(iss)
		if err != nil {
			return fmt.Errorf("marshal issue %s: %w", iss.ID, err)
		}
		ref := issue.RefPrefix + iss.ID.String()
		cur, ok := byID[iss.ID]
		switch {
		case !ok:
			created++
			pending = append(pending, write{ref, "issue.md", "Import issue: " + iss.Title, data})
		default:
			curData, err := issue.Marshal(cur)
			if err != nil {
				return fmt.Errorf("marshal issue %s: %w", cur.ID, err)
			}
			if bytes.Equal(curData, data) {
				unchanged++
				continue
			}
			replaced++
			conflicts = append(conflicts, fmt.Sprintf("  %s  %s", issue.ShortID(iss.ID), iss.Title))
			pending = append(pending, write{ref, "issue.md", "Import issue (replace): " + iss.Title, data})
		}
		byID[iss.ID] = iss
	}
	if len(conflicts) > 0 && !replace {
		return fmt.Errorf("%d entit(ies) differ from the document; nothing was written. Pass --replace if the document is the newer copy:\n%s",
			len(conflicts), strings.Join(conflicts, "\n"))
	}

	// The chain as it would stand: every blocker known, and no cycle.
	all := make([]*issue.Issue, 0, len(byID))
	for _, iss := range byID {
		all = append(all, iss)
	}
	for _, iss := range issues {
		for _, dep := range slices.Concat(iss.BlockedBy, iss.Blocks) {
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("issue %s %q names %s, which is not in the document or the repository; nothing was written",
					issue.ShortID(iss.ID), iss.Title, dep)
			}
		}
	}
	if _, err := graph.Build(all); err != nil {
		return fmt.Errorf("imported chain is not a valid graph; nothing was written: %w", err)
	}

	for _, wr := range pending {
		if err := app.Store.WriteEntity(wr.ref, wr.file, wr.data, wr.msg); err != nil {
			return fmt.Errorf("write %s: %w", wr.ref, err)
		}
		writes = append(writes, wr.ref)
	}
	if len(writes) > 0 {
		if err := issue.BuildLabelIndexes(app.Store, all); err != nil {
			return fmt.Errorf("rebuild label indexes: %w", err)
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s: created %d, replaced %d, unchanged %d\n", ms.Name, created, replaced, unchanged)
	return nil
}

const (
	milestoneMarker = "<!-- zhi:milestone "
	issueMarker     = "<!-- zhi:issue "
)

// parseMilestoneMarkdown reads a document written by writeMilestoneMarkdown.
// shortcut: a body line beginning "<!-- zhi:issue " would split a section; the
// exporter does not escape it, so such a document fails to parse rather than
// importing wrongly. Escape on export if that ever matters.
func parseMilestoneMarkdown(data []byte) (*milestone.Milestone, []*issue.Issue, error) {
	doc := string(data)
	if !strings.HasPrefix(doc, milestoneMarker) {
		return nil, nil, fmt.Errorf("not a chain document: it does not open with %s<name> -->", milestoneMarker)
	}
	sections := strings.Split(doc, "\n"+issueMarker)
	msName, front, body, err := splitSection(strings.TrimPrefix(sections[0], milestoneMarker))
	if err != nil {
		return nil, nil, fmt.Errorf("milestone section: %w", err)
	}
	ms, err := milestone.Parse([]byte(front + "---\n\n" + body + "\n"))
	if err != nil {
		return nil, nil, fmt.Errorf("milestone section: %w", err)
	}
	if ms.Name != msName {
		return nil, nil, fmt.Errorf("milestone marker names %q but its frontmatter names %q", msName, ms.Name)
	}
	var issues []*issue.Issue
	seen := map[uuid.UUID]bool{}
	for _, sec := range sections[1:] {
		idText, front, body, err := splitSection(sec)
		if err != nil {
			return nil, nil, fmt.Errorf("issue section %q: %w", idText, err)
		}
		id, err := uuid.FromString(idText)
		if err != nil {
			return nil, nil, fmt.Errorf("issue marker %q is not a UUID", idText)
		}
		if seen[id] {
			return nil, nil, fmt.Errorf("issue %s appears twice", id)
		}
		seen[id] = true
		iss, err := issue.Parse([]byte("---\n" + front + "---\n\n" + body + "\n"))
		if err != nil {
			return nil, nil, fmt.Errorf("issue %s: %w", id, err)
		}
		iss.ID = id
		if iss.Milestone != ms.Name {
			return nil, nil, fmt.Errorf("issue %s belongs to milestone %q, not %q", issue.ShortID(id), iss.Milestone, ms.Name)
		}
		issues = append(issues, iss)
	}
	return ms, issues, nil
}

// splitSection takes the text after a marker's opening ("<id> -->\n## ...") and
// returns the marker's value, the frontmatter inside the yaml fence, and the body.
func splitSection(sec string) (value, front, body string, err error) {
	header, rest, ok := strings.Cut(sec, " -->\n")
	if !ok {
		return "", "", "", fmt.Errorf("marker is not closed with -->")
	}
	_, rest, _ = strings.Cut(rest, "\n") // the heading line
	rest, ok = strings.CutPrefix(rest, "\n```yaml\n")
	if !ok {
		return header, "", "", fmt.Errorf("no yaml fence after the heading")
	}
	front, body, ok = strings.Cut(rest, "\n```\n")
	if !ok {
		return header, "", "", fmt.Errorf("yaml fence is not closed")
	}
	return header, front + "\n", strings.TrimSpace(body), nil
}
