package cmd

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/foundation/blacksite"
	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/config"
	"github.com/spf13/cobra"
)

var dirsCmd = &cobra.Command{
	Use:   "dirs",
	Short: "Show config and data directories",
	Long: `Show where Crux stores its configuration and data,
including any project-level config files discovered
from the current directory up to the project root.`,
	Example: `
# Show all directories
crux dirs
  `,
	Run: func(cmd *cobra.Command, args []string) {
		entries := collectDirs(cmd)
		if outpost.IsTerminal(os.Stdout.Fd()) {
			printDirs(cmd, entries)
			return
		}
		for _, e := range entries {
			cmd.Println(e)
		}
	},
}

func collectDirs(cmd *cobra.Command) []string {
	var dirs []string

	dirs = append(dirs, filepath.Dir(config.GlobalConfig()))
	dirs = append(dirs, filepath.Dir(config.GlobalConfigData()))

	cwd, err := ResolveCwd(cmd)
	if err != nil {
		return dirs
	}

	for _, p := range config.ProjectConfigs(cwd) {
		d := filepath.Dir(p)
		// Skip global paths, already shown.
		if d == filepath.Dir(config.GlobalConfig()) || d == filepath.Dir(config.GlobalConfigData()) {
			continue
		}
		dirs = append(dirs, d)
	}

	return dirs
}

func printDirs(cmd *cobra.Command, dirs []string) {
	labelStyle := termstyle.NewStyle().Bold(true).Foreground(blacksite.Charple)

	labels := make([]string, len(dirs))
	longest := 0
	for i := range dirs {
		l := dirLabel(i)
		labels[i] = l + ":"
		if len(labels[i]) > longest {
			longest = len(labels[i])
		}
	}

	for i, d := range dirs {
		termstyle.Println(labelStyle.Render(labels[i]) +
			strings.Repeat(" ", longest-len(labels[i])) +
			" " + d)
	}

	termstyle.Println(termstyle.NewStyle().Foreground(blacksite.Squid).Render("Configs merge from top to bottom"))
}

func dirLabel(i int) string {
	switch i {
	case 0:
		return "Config"
	case 1:
		return "Data"
	default:
		return "Project"
	}
}
