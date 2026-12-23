// ABOUTME: Cobra command group for milestone subcommands (add, list, show, edit).
// ABOUTME: Each subcommand is a factory function returning a *cobra.Command.
package cli

import "github.com/spf13/cobra"

// NewMilestoneCommand creates the 'milestone' command group.
func NewMilestoneCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "milestone",
		Short: "Manage milestones",
		// NoArgs turns a mistyped subcommand into an error naming it,
		// instead of help text and a zero exit that a script reads as success.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	cmd.AddCommand(
		newMilestoneAddCommand(),
		newMilestoneImportCommand(),
		newMilestoneListCommand(),
		newMilestoneShowCommand(),
		newMilestoneEditCommand(),
		newMilestonePruneCommand(),
	)

	return cmd
}

func newMilestoneAddCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Create a new milestone",
		Args:  cobra.ExactArgs(1),
		RunE:  runMilestoneAdd,
	}
	cmd.Flags().String("due", "", "due date in YYYY-MM-DD format")
	cmd.Flags().String("body", "", "milestone body markdown ('-' reads stdin)")
	cmd.Flags().String("resolution", "", "command run by --resolve and the completion gate")
	return cmd
}

func newMilestoneListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all milestones with issue counts",
		RunE:  runMilestoneList,
	}
}

func newMilestoneShowCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [name]",
		Short: "Show milestone detail with issues and progress",
		Long: `Show milestone detail with issues and progress.

--format markdown writes the milestone and its issues as one markdown document,
issues in dependency order (each after its blockers), so a review tool that
reads files can take the chain as one. Each entity appears as the frontmatter
and body the store holds, under a <!-- zhi:issue <id> --> marker, so a section
parses back into the issue it came from, and 'milestone import' rebuilds
the chain from it. Telemetry is not included.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runMilestoneShow,
	}
	cmd.Flags().Int("workers", 0, "show forecast for up to N parallel workers (0 = no forecast)")
	cmd.Flags().String("label", "", "scope issue list and telemetry to issues with this label")
	return cmd
}

func newMilestoneEditCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Modify a milestone",
		Args:  cobra.ExactArgs(1),
		RunE:  runMilestoneEdit,
	}
	cmd.Flags().String("due", "", "set due date (YYYY-MM-DD) or 'none' to clear")
	cmd.Flags().String("name", "", "rename the milestone")
	cmd.Flags().String("tag", "", "create a named tag pointing to this milestone")
	cmd.Flags().String("untag", "", "delete a named tag")
	cmd.Flags().Bool("resolve", false, "execute the milestone's resolution command")
	cmd.Flags().String("state", "", "transition milestone state: complete (runs the verify gate), stop (halted on purpose; needs a postmortem and every issue done or cancelled), or reopen")
	cmd.Flags().Int("timeout", 0, "per-criterion timeout in seconds for the --state complete verify gate (0 = verify's default)")
	cmd.Flags().Bool("force", false, "with --state complete, close a milestone whose issues extracted zero acceptance criteria (does not skip the issue or resolution gates, and does not override a genuine regression)")
	cmd.Flags().String("body", "", "replace the body: inline text, '-' for stdin, or '' to open $EDITOR")
	cmd.Flags().String("resolution", "", "set the resolution command ('none' clears it)")
	cmd.Flags().String("postmortem", "", "attach a retrospective: inline text or '-' for stdin")
	return cmd
}
