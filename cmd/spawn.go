package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

var spawnCmd = &cobra.Command{
	Use:   "spawn <agent_type> [prompt]",
	Short: "Dispatch a new agent in a tmux pane",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		agentType := args[0]
		prompt := ""
		if len(args) > 1 {
			prompt = args[1]
		}
		fmt.Printf("t-agent: spawning %s", agentType)
		if prompt != "" {
			fmt.Printf(" with prompt: %s", prompt)
		}
		fmt.Println()
		// TODO: dispatch agent
		return nil
	},
}

func init() {
	rootCmd.AddCommand(spawnCmd)
}
