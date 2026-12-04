package cmd

import (
	"fmt"

	"github.com/schovi/shelli/internal/daemon"

	"github.com/spf13/cobra"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

var versionJSON bool

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version information",
	Args:cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if versionJSON { return printTaskJSON(daemon.CurrentBuild(version,commit,date)) }
		fmt.Printf("shelli %s (%s) built %s\n", version, commit, date)
		return nil
	},
}

func init(){ versionCmd.Flags().BoolVar(&versionJSON,"json",false,"Show resolved build identity and binary SHA-256") }
