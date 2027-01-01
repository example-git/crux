package cmd

import (
	"github.com/example-git/crux/internal/selfupdate"
	"github.com/spf13/cobra"
)

func RegisterUpdateCommand() {
	var check, auto bool
	command := &cobra.Command{
		Use:   "update",
		Short: "Verify and install the latest stable Crux release on exit",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var message string
			var err error
			if cmd.Flags().Changed("auto") {
				message, err = selfupdate.Native.SetAutomatic(auto)
			} else {
				message, err = selfupdate.Native.Run(cmd.Context(), false, check)
			}
			if err != nil {
				return err
			}
			cmd.Println(message)
			return nil
		},
	}
	command.Flags().BoolVar(&check, "check", false, "Only check for a newer release")
	command.Flags().BoolVar(&auto, "auto", false, "Set automatic startup updates (--auto=true or --auto=false)")
	command.MarkFlagsMutuallyExclusive("check", "auto")
	rootCmd.AddCommand(command)
}
