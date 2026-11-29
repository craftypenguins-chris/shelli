package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var contextBind bool
var contextTree bool
var contextJSON bool
var contextTimeout int

var contextCmd = &cobra.Command{
	Use: "context <name>",
	Short: "Inspect the active Linux Bash execution context",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if contextTree && contextBind { return fmt.Errorf("--tree and --bind are mutually exclusive") }
		client := daemon.NewClient()
		if err := client.EnsureDaemon(); err != nil {
			return err
		}
		var status *daemon.ManagedStatus
		var err error
		if contextBind { status, err = client.BindContext(args[0], contextTimeout) } else { status, err = client.ManagedContext(args[0]) }
		if err != nil { return err }
		if status != nil {
			if contextJSON {
				data, err := json.MarshalIndent(status, "", "  ")
				if err != nil { return err }; fmt.Println(string(data)); return nil
			}
			if contextTree {
				fmt.Printf("Session %s: %s (generation %d)\n",args[0],status.State,status.Generation)
				for i,f := range status.Stack { fmt.Printf("  %d  %s  %s@%s (uid %s) %s\n",i,f.Kind,f.User,f.Hostname,f.UID,f.Target) }
				return nil
			}
			if status.State != "ready" { return fmt.Errorf("guarded context is %s; inspect with --json", status.State) }
			fmt.Println(status.Token)
			return nil
		}
		if contextTree { return fmt.Errorf("--tree requires a guarded session") }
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
	contextCmd.Flags().BoolVar(&contextTree, "tree", false, "Show verified managed context stack")
	contextCmd.Flags().BoolVar(&contextBind, "bind", false, "Verify and bind the initial guarded Bash context after authentication")
	contextCmd.Flags().BoolVar(&contextJSON, "json", false, "Show context fields and token")
	contextCmd.Flags().IntVar(&contextTimeout, "timeout", 15, "Maximum seconds to wait for context")
}
