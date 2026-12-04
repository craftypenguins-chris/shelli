package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var contextBind bool
var contextWaitReady bool
var contextRecover bool
var contextRecoverToken string
var contextTree bool
var contextJSON bool
var contextTimeout int

var contextCmd = &cobra.Command{
	Use: "context <name>",
	Short: "Inspect the active Linux Bash execution context",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if (contextBind && contextRecover) || (contextTree && (contextBind || contextRecover)) { return fmt.Errorf("--tree, --bind and --recover are mutually exclusive") }
		if contextWaitReady && (contextTree || contextRecover) { return fmt.Errorf("--wait-ready cannot be combined with --tree or --recover") }
		if contextRecover != (contextRecoverToken!="") { return fmt.Errorf("--recover requires --expect-context with a saved ancestor token") }
		client := daemon.NewClient()
		if !contextWaitReady { if err := client.EnsureDaemon(); err != nil { return err } }
		var status *daemon.ManagedStatus
		var err error
		if contextWaitReady {
			timeout:=contextTimeout
			if !cmd.Flags().Changed("timeout") { timeout=90 }
			ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM)
			defer stop()
			status,err=client.WaitReady(ctx,args[0],timeout,contextBind)
			if err!=nil {
				if contextJSON && status!=nil { if data,e:=json.MarshalIndent(status,"","  "); e==nil { fmt.Println(string(data)) } }
				return err
			}
			if !contextBind && !contextJSON { fmt.Printf("Session %s: %s\n",args[0],status.Readiness); return nil }
		} else if contextRecover { status,err=client.RecoverContext(args[0],contextRecoverToken,contextTimeout) } else if contextBind { status, err = client.BindContext(args[0], contextTimeout) } else { status, err = client.ManagedContext(args[0]) }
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
			if contextRecover && status.State=="expired" { return fmt.Errorf("parent verified but privilege expired; inspect --json and leave") }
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
	contextCmd.Flags().BoolVar(&contextRecover,"recover",false,"Explicitly recover a verified saved ancestor after observed idle child exit")
	contextCmd.Flags().StringVar(&contextRecoverToken,"expect-context","","Exact saved ancestor token for recovery")
	contextCmd.Flags().BoolVar(&contextTree, "tree", false, "Show verified managed context stack")
	contextCmd.Flags().BoolVar(&contextWaitReady,"wait-ready",false,"Wait for the exact guarded prompt; add --bind to verify and bind the same instance")
	contextCmd.Flags().BoolVar(&contextBind, "bind", false, "Verify and bind the initial guarded Bash context after authentication")
	contextCmd.Flags().BoolVar(&contextJSON, "json", false, "Show context fields and token")
	contextCmd.Flags().IntVar(&contextTimeout, "timeout", 15, "Maximum seconds to wait for context")
}
