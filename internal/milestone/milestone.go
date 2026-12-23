// ABOUTME: Milestone domain model for git-zhi. Defines the Milestone struct
// ABOUTME: with frontmatter+markdown body format and YAML frontmatter serialization.
package milestone

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// ForecastEntry records a single point-in-time forecast alongside its outcome.
// Used to track forecast accuracy over the life of a milestone.
type ForecastEntry struct {
	PredictedWeeks float64   `yaml:"predicted_weeks" json:"predicted_weeks"`
	ActualWeeks    float64   `yaml:"actual_weeks" json:"actual_weeks"`
	Workers        int       `yaml:"workers" json:"workers"`
	RecordedAt     time.Time `yaml:"recorded_at" json:"recorded_at"`
}

// Milestone represents a delivery grouping of issues with an optional due date.
type Milestone struct {
	Name        string     `yaml:"name" json:"name"`
	Due         *time.Time `yaml:"due,omitempty" json:"due,omitempty"`
	Description string     `yaml:"description,omitempty" json:"description,omitempty"`
	Resolution  string     `yaml:"resolution,omitempty" json:"resolution,omitempty"`
	Created     time.Time  `yaml:"created" json:"created"`
	// State is the lifecycle state of the milestone. Valid values: "open",
	// "completed" (its criteria verified) and "stopped" (halted on purpose,
	// with a postmortem saying why). The last two are terminal; see Ended.
	// Defaults to "open" for backward compatibility with v0.1 milestones.
	State string `yaml:"state,omitempty" json:"state,omitempty"`
	// Completed is set to the timestamp when the milestone ends, as
	// "completed" or "stopped". Null for milestones that are still open.
	Completed *time.Time `yaml:"completed,omitempty" json:"completed,omitempty"`
	// Postmortem is the retrospective attached after completion. Kept out of
	// Body so a milestone's plan and its retrospective stay distinguishable.
	Postmortem string `yaml:"postmortem,omitempty" json:"postmortem,omitempty"`
	// Body is the raw markdown content below the YAML frontmatter separator.
	// Not stored in YAML; handled separately during Parse and Marshal.
	Body string `yaml:"-" json:"body,omitempty"`
	// ForecastHistory is the ordered log of forecast-vs-actual entries for this
	// milestone. Each entry captures a predicted duration, the eventual actual
	// duration (0 while still in flight), the worker count, and when the entry
	// was recorded. Defaults to an empty slice for backward compatibility.
	ForecastHistory []ForecastEntry `yaml:"forecast_history,omitempty" json:"forecast_history,omitempty"`
}

// Parse reads a milestone from either frontmatter+body format (v0.2) or pure
// YAML (v0.1 backward compatibility). The format is detected by checking for a
// "---" separator: if a "---" line appears after the initial YAML content, the
// content before it is treated as frontmatter and the rest as the markdown body.
// If no such separator exists, the entire input is treated as pure YAML.
func Parse(raw []byte) (*Milestone, error) {
	text := string(raw)

	// Detect frontmatter+body format: a "---" line ends the YAML block. In v0.2
	// format the YAML is not wrapped in "---" delimiters; the content starts
	// with YAML keys and a single "---" line separates it from the markdown.
	//
	// The match is anchored at column zero. A multi-line frontmatter value is
	// emitted as an indented block scalar, so a markdown horizontal rule inside
	// a postmortem or description arrives here as "  ---" — trimming leading
	// space would treat it as the terminator, truncating the value and
	// overwriting the body with its tail. Trailing whitespace is still
	// tolerated, since existing milestones may carry it.
	lines := strings.Split(text, "\n")
	separatorIdx := -1
	for i, line := range lines {
		if strings.TrimRight(line, " \t\r") == "---" {
			separatorIdx = i
			break
		}
	}

	var ms Milestone
	if separatorIdx >= 0 {
		// frontmatter+body format: YAML is above the separator, markdown below.
		frontmatterText := strings.Join(lines[:separatorIdx], "\n")
		bodyLines := lines[separatorIdx+1:]
		body := strings.TrimSpace(strings.Join(bodyLines, "\n"))

		if err := yaml.Unmarshal([]byte(frontmatterText), &ms); err != nil {
			return nil, fmt.Errorf("parse milestone frontmatter: %w", err)
		}
		ms.Body = body
	} else {
		// Pure YAML format (v0.1 backward compatibility): no separator found.
		if err := yaml.Unmarshal(raw, &ms); err != nil {
			return nil, fmt.Errorf("parse milestone yaml: %w", err)
		}
	}

	// Default state to "open" for backward compatibility with v0.1 milestones
	// that predate the state field.
	if ms.State == "" {
		ms.State = "open"
	}

	// Default ForecastHistory to an empty slice so callers can range over it
	// without a nil check.
	if ms.ForecastHistory == nil {
		ms.ForecastHistory = []ForecastEntry{}
	}

	return &ms, nil
}

// MarshalMilestone serializes a Milestone to frontmatter+body format.
// The YAML fields are written first, followed by a "---" separator and
// the markdown body (if any). This is consistent with the issue format.
func MarshalMilestone(ms *Milestone) ([]byte, error) {
	frontmatterBytes, err := yaml.Marshal(ms)
	if err != nil {
		return nil, fmt.Errorf("marshal milestone: %w", err)
	}
	var buf bytes.Buffer
	buf.Write(frontmatterBytes)
	buf.WriteString("---\n")
	if ms.Body != "" {
		buf.WriteString("\n")
		buf.WriteString(ms.Body)
		buf.WriteString("\n")
	}
	return buf.Bytes(), nil
}

// Ended reports whether the milestone is in a terminal state: completed, or
// stopped on purpose.
func (ms *Milestone) Ended() bool {
	return ms.State == "completed" || ms.State == "stopped"
}
