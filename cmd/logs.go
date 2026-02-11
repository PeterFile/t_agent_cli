package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

var (
	logsRegistryPath string
	logsTailLines    int
	logsPathOnly     bool
)

var logsCmd = &cobra.Command{
	Use:   "logs <pane_id>",
	Short: "Print or locate clean logs for a pane",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		paneID := strings.TrimSpace(args[0])
		if paneID == "" {
			return fmt.Errorf("logs: pane ID is empty")
		}
		registryPath, err := resolveRegistryPath(logsRegistryPath)
		if err != nil {
			return err
		}
		doc, err := loadRegistryDocument(registryPath)
		if err != nil {
			return fmt.Errorf("logs: read registry %s: %w", registryPath, err)
		}
		record, ok := doc.Panes[paneID]
		if !ok {
			return fmt.Errorf("logs: pane %s not found in registry", paneID)
		}
		logPath := strings.TrimSpace(record.LogPath)
		if logPath == "" {
			return fmt.Errorf("logs: pane %s has empty log path", paneID)
		}
		if logsPathOnly {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), logPath)
			return err
		}

		lines, err := tailLines(logPath, logsTailLines)
		if err != nil {
			return fmt.Errorf("logs: read %s: %w", logPath, err)
		}
		for _, line := range lines {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
				return err
			}
		}
		return nil
	},
}

func init() {
	logsCmd.Flags().StringVar(&logsRegistryPath, "registry", "", "registry file path (default ~/.t-agent/registry.json)")
	logsCmd.Flags().IntVarP(&logsTailLines, "tail", "n", 80, "number of last lines to print")
	logsCmd.Flags().BoolVar(&logsPathOnly, "path", false, "print log path only")
	rootCmd.AddCommand(logsCmd)
}

func tailLines(path string, maxLines int) ([]string, error) {
	if maxLines <= 0 {
		return nil, fmt.Errorf("tail lines must be > 0")
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lines := make([]string, 0, maxLines)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) > maxLines {
			lines = lines[1:]
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}
