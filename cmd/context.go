package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var contextJSON bool
var contextTimeout int

var contextCmd = &cobra.Command{
	Use: "context <name>",
	Short: "Inspect the active Linux Bash execution context",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := daemon.NewClient()
		if err := client.EnsureDaemon(); err != nil {
			return err
		}
		result, err := client.ShellExec(args[0], daemon.ContextProbe, contextTimeout)
		if err != nil {
			return err
		}
		token := strings.TrimSpace(result.Output)
		fields := strings.Split(token, "|")
		if result.ExitCode != 0 || len(fields) != 7 || strings.ContainsAny(token, "\r\n") {
			return fmt.Errorf("unable to identify active Bash context")
		}
		for _, field := range fields {
			if field == "" {
				return fmt.Errorf("incomplete Bash context")
			}
		}
		if contextJSON {
			data, err := json.MarshalIndent(map[string]string{
				"token": token, "hostname": fields[0], "user": fields[1],
				"uid": fields[2], "shell_pid": fields[3], "boot_id": fields[4],
				"pid_namespace": fields[5], "mount_namespace": fields[6],
			}, "", "  ")
			if err != nil {
				return err
			}
			fmt.Println(string(data))
		} else {
			fmt.Println(token)
		}
		return nil
	},
}

func init() {
	contextCmd.Flags().BoolVar(&contextJSON, "json", false, "Show context fields and token")
	contextCmd.Flags().IntVar(&contextTimeout, "timeout", 15, "Maximum seconds to wait for context")
}
