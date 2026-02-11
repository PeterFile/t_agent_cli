package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/user/t-agent/internal/tmux"
)

var killCmd = &cobra.Command{
	Use:   "kill <pane_id>",
	Short: "Kill a tmux pane",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		paneID := strings.TrimSpace(args[0])
		if paneID == "" {
			return fmt.Errorf("kill: pane ID is empty")
		}
		client := tmux.New()
		if err := client.KillPane(paneID); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "t-agent: killed pane %s\n", paneID)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(killCmd)
}
