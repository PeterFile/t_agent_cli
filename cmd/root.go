package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "t-agent",
	Short: "Intelligent monitoring layer for tmux-based agent workflows",
	Long:  `T-Agent turns tmux into an agent runtime — auto-discovering panes, capturing clean logs, tracking state, dispatching agents, and enabling mutual discovery.`,
}

// Execute runs the root command.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
