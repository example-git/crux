package cmd

import (
	"github.com/example-git/crux/internal/credprompt"
	"github.com/spf13/cobra"
)

var sshAskpassCmd = &cobra.Command{
	Use:                "__ssh-askpass [PROMPT...]",
	Hidden:             true,
	DisableFlagParsing: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return credprompt.RunAskpass(args, cmd.OutOrStdout())
	},
}

var pinentryGPGCmd = &cobra.Command{
	Use:    "__pinentry-gpg",
	Hidden: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return credprompt.RunPinentry(cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func init() {
	rootCmd.AddCommand(sshAskpassCmd, pinentryGPGCmd)
}
