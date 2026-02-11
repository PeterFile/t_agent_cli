package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	agentctx "github.com/user/t-agent/internal/context"
	"github.com/user/t-agent/internal/tmux"
)

var (
	sendRegistryPath string
	sendExtractLines int
)

var sendCmd = &cobra.Command{
	Use:   "send <from_pane> <to_pane>",
	Short: "Send recent context from one pane to another",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		fromPaneID := strings.TrimSpace(args[0])
		toPaneID := strings.TrimSpace(args[1])
		if fromPaneID == "" || toPaneID == "" {
			return fmt.Errorf("send: pane IDs must be non-empty")
		}

		registryPath, err := resolveRegistryPath(sendRegistryPath)
		if err != nil {
			return err
		}
		source := registryStateSource{path: registryPath}

		fromLogPath, ok := source.PaneLogPath(fromPaneID)
		if !ok {
			return fmt.Errorf("send: source pane %s log path not found in registry", fromPaneID)
		}
		if _, ok := source.PaneState(toPaneID); !ok {
			return fmt.Errorf("send: target pane %s not found in registry", toPaneID)
		}

		sender, err := agentctx.NewSender(tmux.New(), source, agentctx.Config{})
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		_, err = sender.Send(ctx, agentctx.SendRequest{
			FromPaneID:  fromPaneID,
			FromLogPath: fromLogPath,
			ToPaneID:    toPaneID,
			Lines:       sendExtractLines,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "t-agent: sent context %s -> %s\n", fromPaneID, toPaneID)
		return nil
	},
}

func init() {
	sendCmd.Flags().StringVar(&sendRegistryPath, "registry", "", "registry file path (default ~/.t-agent/registry.json)")
	sendCmd.Flags().IntVarP(&sendExtractLines, "lines", "n", 80, "number of source log lines to extract")
	rootCmd.AddCommand(sendCmd)
}
