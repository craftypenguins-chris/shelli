package cmd

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var enterSudo, enterShell, enterFresh, enterJSON, leaveJSON bool
var enterDocker string
var enterTimeout, leaveTimeout int
var enterTTL, enterIdle time.Duration

var enterCmd = &cobra.Command{
	Use:"enter <name>",
	Short:"Enter a verified child context in a guarded session",
	Args:cobra.ExactArgs(1),
	RunE:func(cmd *cobra.Command,args []string) error {
		count:=0
		kind:=""
		if enterSudo { count++; kind="sudo" }
		if enterShell { count++; kind="shell" }
		if enterDocker!="" { count++; kind="docker" }
		if count!=1 { return fmt.Errorf("specify exactly one of --sudo, --docker or --shell") }
		if enterFresh && !enterSudo { return fmt.Errorf("--fresh-auth requires --sudo") }
		client:=daemon.NewClient()
		if err:=client.EnsureDaemon(); err!=nil { return err }
		if enterSudo { fmt.Fprintln(cmd.ErrOrStderr(),"Requesting sudo; approve Duo externally if prompted. Shelli does not enter authentication responses.") }
		for _,d:=range []time.Duration{enterTTL,enterIdle} { if d<0 || d>24*time.Hour || d%time.Second!=0 { return fmt.Errorf("limits must be whole seconds, at most 24h") } }
		if (cmd.Flags().Changed("ttl") && enterTTL==0) || (cmd.Flags().Changed("idle-timeout") && enterIdle==0) { return fmt.Errorf("explicit privilege limits must be positive") }
		status,err:=client.EnterContextLimited(args[0],kind,enterDocker,enterFresh,enterTimeout,int(enterTTL/time.Second),int(enterIdle/time.Second))
		if err!=nil { return err }
		return printTransition(status,enterJSON)
	},
}

var leaveCmd = &cobra.Command{
	Use:"leave <name>",
	Short:"Leave the current child and verify its saved parent context",
	Args:cobra.ExactArgs(1),
	RunE:func(cmd *cobra.Command,args []string) error {
		client:=daemon.NewClient()
		if err:=client.EnsureDaemon(); err!=nil { return err }
		status,err:=client.LeaveContext(args[0],leaveTimeout)
		if err!=nil { return err }
		return printTransition(status,leaveJSON)
	},
}

func printTransition(status *daemon.ManagedStatus,jsonOutput bool) error {
	if status==nil { return fmt.Errorf("missing context transition result") }
	if jsonOutput {
		data,err:=json.MarshalIndent(status,"","  ")
		if err!=nil { return err }
		fmt.Println(string(data))
	} else {
		fmt.Printf("Context: %s@%s (uid %s, depth %d, generation %d)\n",status.User,status.Hostname,status.UID,status.Depth,status.Generation)
	}
	return nil
}

func init() {
	enterCmd.Flags().BoolVar(&enterSudo,"sudo",false,"Enter a root Bash shell via sudo (human authorization required)")
	enterCmd.Flags().StringVar(&enterDocker,"docker","","Enter a running Docker container by name or ID")
	enterCmd.Flags().BoolVar(&enterShell,"shell",false,"Enter a clean nested Bash with the same identity")
	enterCmd.Flags().BoolVar(&enterFresh,"fresh-auth",false,"Ask sudo to disregard cached credentials (PAM determines MFA)")
	enterCmd.Flags().DurationVar(&enterTTL,"ttl",0,"Maximum privilege lifetime (default 30m for sudo/Docker)")
	enterCmd.Flags().DurationVar(&enterIdle,"idle-timeout",0,"Privilege idle timeout (default 10m for sudo/Docker)")
	enterCmd.Flags().IntVar(&enterTimeout,"timeout",120,"Maximum seconds for the full transition")
	enterCmd.Flags().BoolVar(&enterJSON,"json",false,"Output structured context status")
	leaveCmd.Flags().IntVar(&leaveTimeout,"timeout",30,"Maximum seconds for the full transition")
	leaveCmd.Flags().BoolVar(&leaveJSON,"json",false,"Output structured context status")
}
