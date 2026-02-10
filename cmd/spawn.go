package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/user/t-agent/internal/dispatch"
	"github.com/user/t-agent/internal/tmux"
)

var (
	spawnTarget string
	spawnCWD    string
)

var spawnCmd = &cobra.Command{
	Use:   "spawn <agent_type> [prompt]",
	Short: "Dispatch a new agent in a tmux pane",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		agentType := args[0]
		prompt := ""
		if len(args) > 1 {
			prompt = strings.Join(args[1:], " ")
		}

		dispatcher, err := dispatch.New(tmux.New(), dispatch.Config{
			Target: spawnTarget,
			CWD:    spawnCWD,
		})
		if err != nil {
			return err
		}

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		res, err := dispatcher.Spawn(ctx, dispatch.SpawnRequest{
			AgentType: agentType,
			Prompt:    prompt,
		})
		if err != nil {
			return err
		}

		fmt.Printf("t-agent: spawned %s in pane %s\n", res.AgentType, res.PaneID)
		return nil
	},
}

func init() {
	spawnCmd.Flags().StringVarP(&spawnTarget, "target", "t", ".", "tmux target pane/session used for split-window")
	spawnCmd.Flags().StringVar(&spawnCWD, "cwd", "", "working directory for the new pane")
	rootCmd.AddCommand(spawnCmd)
}
