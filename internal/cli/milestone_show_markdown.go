// ABOUTME: Renders milestone show --format markdown: the milestone and its issues
// ABOUTME: in dependency order, each as its stored frontmatter and body plus its ID.
package cli

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/gofrs/uuid/v5"

	"github.com/perigrin/git-zhi/internal/issue"
	"github.com/perigrin/git-zhi/internal/milestone"
)

// writeMilestoneMarkdown writes one document a reader or a review tool can take
// as a file. Each entity is the text the store holds (frontmatter in a yaml
// fence, then the body) under a marker carrying its ID, which the store keeps
// out of the frontmatter, so a section parses back with issue.Parse.
func writeMilestoneMarkdown(w io.Writer, ms *milestone.Milestone, issues []*issue.Issue) error {
	front, body, err := splitStored(milestone.MarshalMilestone(ms))
	if err != nil {
		return fmt.Errorf("marshal milestone %s: %w", ms.Name, err)
	}
	fmt.Fprintf(w, "<!-- zhi:milestone %s -->\n# Milestone: %s\n\n```yaml\n%s```\n", ms.Name, ms.Name, front)
	if body != "" {
		fmt.Fprintf(w, "\n%s\n", body)
	}
	for _, iss := range dependencyOrder(issues) {
		front, body, err := splitStored(issue.Marshal(iss))
		if err != nil {
			return fmt.Errorf("marshal issue %s: %w", iss.ID, err)
		}
		fmt.Fprintf(w, "\n<!-- zhi:issue %s -->\n## %s\n\n```yaml\n%s```\n", iss.ID, iss.Title, front)
		if body != "" {
			fmt.Fprintf(w, "\n%s\n", body)
		}
	}
	return nil
}

// splitStored separates a marshalled entity into its frontmatter and its body.
// Issues open with a "---" line and milestones do not; both close with one.
func splitStored(data []byte, err error) (string, string, error) {
	if err != nil {
		return "", "", err
	}
	data = bytes.TrimPrefix(data, []byte("---\n"))
	front, body, ok := bytes.Cut(data, []byte("---\n"))
	if !ok {
		return "", "", fmt.Errorf("no frontmatter separator")
	}
	return string(front), strings.TrimSpace(string(body)), nil
}

// dependencyOrder lists issues so each comes after every blocker in the same
// set, done issues included, breaking ties by creation time and then ID.
// Blockers outside the set are ignored; a cycle's members follow the rest.
func dependencyOrder(issues []*issue.Issue) []*issue.Issue {
	byTime := slices.Clone(issues)
	slices.SortStableFunc(byTime, func(a, b *issue.Issue) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	in := make(map[uuid.UUID]bool, len(byTime))
	for _, iss := range byTime {
		in[iss.ID] = true
	}
	placed := make(map[uuid.UUID]bool, len(byTime))
	out := make([]*issue.Issue, 0, len(byTime))
	for len(out) < len(byTime) {
		progressed := false
		for _, iss := range byTime {
			if placed[iss.ID] || slices.ContainsFunc(iss.BlockedBy, func(b uuid.UUID) bool { return in[b] && !placed[b] }) {
				continue
			}
			placed[iss.ID], progressed = true, true
			out = append(out, iss)
			break
		}
		if !progressed {
			for _, iss := range byTime {
				if !placed[iss.ID] {
					placed[iss.ID] = true
					out = append(out, iss)
				}
			}
		}
	}
	return out
}
