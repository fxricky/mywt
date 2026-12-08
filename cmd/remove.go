package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/fxricky/mywt/internal/session"
)

var (
	removeForce          bool
	removeDeleteBranches bool
)

var removeCmd = &cobra.Command{
	Use:   "remove <session> [project]",
	Short: "Remove a session, or one project from a session",
	Long: `With only a session, remove the session and all its project worktrees.

With a project subfolder, remove only that project's worktree and drop it from
the session. The session and its other projects are kept.

Branches are kept unless --delete-branches is set.

Examples:
  mywt remove auth-refactor
  mywt remove auth-refactor fe
  mywt remove auth-refactor fe --delete-branches`,
	Args: cobra.RangeArgs(1, 2),
	Run: func(cmd *cobra.Command, args []string) {
		m := loadManager()
		s, err := m.Resolve(args[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		opts := session.RemoveOptions{
			Force:          removeForce,
			DeleteBranches: removeDeleteBranches,
		}
		if len(args) == 2 {
			if _, err := m.RemoveProject(s, args[1], opts); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "removed project %s from session %s\n", args[1], s.ID)
			return
		}
		if err := m.Remove(s, opts); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "removed session %s\n", s.ID)
	},
}

func init() {
	removeCmd.Flags().BoolVar(&removeForce, "force", false, "force-remove worktrees with modifications")
	removeCmd.Flags().BoolVar(&removeDeleteBranches, "delete-branches", false, "also delete the branch of each removed project")
	rootCmd.AddCommand(removeCmd)
}
