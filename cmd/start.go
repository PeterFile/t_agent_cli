package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Launch the orchestrator and TUI dashboard",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println("t-agent: orchestrator starting...")
		// TODO: initialize orchestrator + TUI
		return nil
	},
}

func init() {
	rootCmd.AddCommand(startCmd)
}
