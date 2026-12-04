package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/schovi/shelli/internal/vterm"
	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var execCmd = &cobra.Command{
	Use:   "exec <name> <input>",
	Short: "Send command and wait for result",
	Long: `Send a command to a session and wait for the result.

Sends the input as literal text with a newline appended, then waits for output
to settle. Escape sequences like \n are NOT interpreted - they're passed to
the shell as-is (the shell may interpret them, e.g., echo -e).

For precise control over escape sequences, use 'send' instead.

By default waits for 500ms of silence. Use --wait for pattern matching.`,
	Args: cobra.MinimumNArgs(2),
	RunE: runExec,
}

var (
	execWaitFlag      string
	execSettleFlag    int
	execTimeoutFlag   int
	execStripAnsiFlag bool
	execJsonFlag      bool
	execShellFlag bool
	execRawFlag bool
	execDetachFlag bool
	execFollowFlag bool
	execInteractiveFlag bool
	execExpectHost string
	execExpectUser string
	execExpectContext string
)

func init() {
	execCmd.Flags().BoolVar(&execRawFlag,"raw",false,"Emit unsanitized output (unsafe for terminals)")
	execCmd.Flags().StringVar(&execExpectHost, "expect-host", "", "Require exact remote hostname")
	execCmd.Flags().StringVar(&execExpectUser, "expect-user", "", "Require exact effective remote username")
	execCmd.Flags().StringVar(&execExpectContext, "expect-context", "", "Require exact shelli context token")
	execCmd.Flags().BoolVar(&execInteractiveFlag,"interactive",false,"Enable cooperative shelli_read input in an isolated task subshell")
	execCmd.Flags().BoolVar(&execFollowFlag,"follow",false,"Start a guarded task and follow its output until completion")
	execCmd.Flags().BoolVar(&execDetachFlag,"detach",false,"Start a daemon-owned task in a bound guarded session")
	execCmd.Flags().BoolVar(&execShellFlag, "shell", false, "Wait for Bash completion and propagate remote exit status")
	execCmd.Flags().StringVar(&execWaitFlag, "wait", "", "Wait for regex pattern match")
	execCmd.Flags().IntVar(&execSettleFlag, "settle", 500, "Wait for N ms of silence (default 500)")
	execCmd.Flags().IntVar(&execTimeoutFlag, "timeout", 10, "Max wait time in seconds")
	execCmd.Flags().BoolVar(&execStripAnsiFlag, "strip-ansi", false, "Strip ANSI escape codes")
	execCmd.Flags().BoolVar(&execJsonFlag, "json", false, "Output as JSON")
}

func runExec(cmd *cobra.Command, args []string) error {
	if execRawFlag && (execJsonFlag || execStripAnsiFlag || execDetachFlag) { return fmt.Errorf("--raw cannot be combined with --json, --strip-ansi or --detach") }
	if execInteractiveFlag && (!execShellFlag || (!execDetachFlag && !execFollowFlag)) { return fmt.Errorf("--interactive requires --shell with --detach or --follow") }
	if (execDetachFlag || execFollowFlag) && !execShellFlag { return fmt.Errorf("--detach and --follow require --shell") }
	if execFollowFlag && (execDetachFlag || execJsonFlag || execStripAnsiFlag) { return fmt.Errorf("--follow cannot be combined with --detach, --json or --strip-ansi; safe output is automatic") }
	if execDetachFlag && execStripAnsiFlag { return fmt.Errorf("use task output for output formatting") }
	name := args[0]
	input := strings.Join(args[1:], " ")

	guard := daemon.ShellGuard{Host: execExpectHost, User: execExpectUser, Context: execExpectContext}
	for _, flag := range []string{"expect-host", "expect-user", "expect-context"} {
		if cmd.Flags().Changed(flag) {
			value, _ := cmd.Flags().GetString(flag)
			if !execShellFlag || value == "" {
				return fmt.Errorf("--%s requires --shell and a nonempty value", flag)
			}
		}
	}
	hasWait := execWaitFlag != ""
	hasSettle := cmd.Flags().Changed("settle")

	if hasWait && hasSettle {
		return fmt.Errorf("--wait and --settle are mutually exclusive")
	}

	client := daemon.NewClient()
	if err := client.EnsureDaemon(); err != nil {
		return fmt.Errorf("daemon: %w", err)
	}

	if execShellFlag {
		if hasWait || hasSettle {
			return fmt.Errorf("--shell cannot be combined with --wait or --settle")
		}
		timeout := execTimeoutFlag
		if !cmd.Flags().Changed("timeout") {
			timeout = 0 // daemon resolves the snapshot default under the operation lock
		} else if timeout<1 { return fmt.Errorf("--timeout must be positive") }
		if execDetachFlag || execFollowFlag {
			var status daemon.TaskStatus
			var err error
			if execInteractiveFlag { status,err=client.StartInteractiveTask(name,input,timeout,guard) } else { status,err=client.StartTask(name,input,timeout,guard) }
			if err!=nil { return err }
			if execFollowFlag {
				fmt.Fprintf(os.Stderr,"shelli: task %s\n",status.ID)
				final,err:=followTask(client,status.ID,0,execRawFlag,100*time.Millisecond)
				if err!=nil { return err }
				if final.ExitCode==nil || (final.State!="completed" && final.State!="rejected") { return fmt.Errorf("task %s ended in state %s; no verified exit code",status.ID,final.State) }
				if *final.ExitCode!=0 { os.Exit(*final.ExitCode) }
				return nil
			}
			if execJsonFlag { return printTaskJSON(status) }
			fmt.Println(status.ID)
			return nil
		}
		result, err := client.ShellExecGuarded(name, input, timeout, guard)
		if result != nil {
			if execStripAnsiFlag {
				result.Output = vterm.StripDefault(result.Output)
			}
			if execJsonFlag {
				data, marshalErr := json.MarshalIndent(result, "", "  ")
				if marshalErr != nil { return marshalErr }
				fmt.Println(string(data))
			} else {
				if execRawFlag { fmt.Print(result.Output) } else { fmt.Print(safeTerminalText(result.Output)) }
			}
		}
		if err != nil {
			return err
		}
		if result.OutputTruncated && !execJsonFlag { fmt.Fprintf(os.Stderr,"shelli: command output truncated; %d bytes omitted (terminal history may contain more)\n",result.DroppedBytes) }
		if result.GuardRejected {
			fmt.Fprintln(os.Stderr, "shelli: execution context mismatch or unavailable; command not executed")
			os.Exit(125)
		}
		if result.ExitCode != 0 {
			os.Exit(result.ExitCode)
		}
		return nil
	}

	var pattern string
	var settleMs int

	if hasWait {
		pattern = execWaitFlag
	} else {
		settleMs = execSettleFlag
	}

	result, err := client.Exec(name, daemon.ExecOptions{
		Input:       input,
		SettleMs:    settleMs,
		WaitPattern: pattern,
		TimeoutSec:  execTimeoutFlag,
	})
	if err != nil {
		if result == nil || result.Output == "" {
			return err
		}
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}

	output := result.Output
	if execStripAnsiFlag {
		output = vterm.StripDefault(output)
	}

	if execJsonFlag {
		out := map[string]interface{}{
			"input":    result.Input,
			"output":   output,
			"position": result.Position,
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal output: %w", err)
		}
		fmt.Println(string(data))
	} else {
		if execRawFlag { fmt.Print(output) } else { fmt.Print(safeTerminalText(output)) }
	}

	return nil
}
