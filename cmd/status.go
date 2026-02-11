package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var statusRegistryPath string

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Print current registry state as JSON",
	RunE: func(cmd *cobra.Command, args []string) error {
		registryPath, err := resolveRegistryPath(statusRegistryPath)
		if err != nil {
			return err
		}

		doc, err := loadRegistryDocument(registryPath)
		if err != nil {
			return fmt.Errorf("status: read registry %s: %w", registryPath, err)
		}

		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return fmt.Errorf("status: marshal registry: %w", err)
		}
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), strings.TrimSpace(string(raw))); err != nil {
			return err
		}
		return nil
	},
}

func init() {
	statusCmd.Flags().StringVar(&statusRegistryPath, "registry", "", "registry file path (default ~/.t-agent/registry.json)")
	rootCmd.AddCommand(statusCmd)
}
