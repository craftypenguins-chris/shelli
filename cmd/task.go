package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var taskCmd=&cobra.Command{Use:"task",Short:"Inspect daemon-owned execution tasks"}
var taskSession string
var taskListJSON,taskStatusJSON,taskWaitJSON,taskOutputJSON,taskRaw bool
var taskWaitTimeout int
var taskOffset int64

func printTaskJSON(value any) error {
	data,err:=json.MarshalIndent(value,"","  ")
	if err!=nil { return err }
	_,err=fmt.Println(string(data))
	return err
}

func printTaskStatus(t daemon.TaskStatus,jsonOutput bool) error {
	if jsonOutput { return printTaskJSON(t) }
	exit:="-"
	if t.ExitCode!=nil { exit=fmt.Sprint(*t.ExitCode) }
	fmt.Printf("%s\t%s\t%s\t%s@%s\tgeneration=%d\texit=%s\tbytes=%d\tdropped=%d\n",
		t.ID,safeTaskText([]byte(t.Session)),t.State,safeTaskText([]byte(t.User)),safeTaskText([]byte(t.Hostname)),t.ContextGeneration,exit,t.OutputBytes,t.DroppedBytes)
	if t.Error!="" { fmt.Fprintln(os.Stderr,safeTaskText([]byte(t.Error))) }
	if t.PersistenceFailed { fmt.Fprintln(os.Stderr,"warning: task metadata persistence failed") }
	return nil
}

// Do not send terminal control bytes from an untrusted task to the local
// terminal. This conservative display mode is byte-oriented, not a full
// terminal emulator. Raw output is explicitly opt-in.
func safeTaskText(data []byte) string {
	var b strings.Builder
	for _,c:=range data {
		if c=='\n' || c=='\t' || (c>=32 && c<=126) { b.WriteByte(c) } else { fmt.Fprintf(&b,"\\x%02x",c) }
	}
	return b.String()
}

var taskListCmd=&cobra.Command{
	Use:"list",Args:cobra.NoArgs,Short:"List retained tasks",
	RunE:func(cmd *cobra.Command,args []string)error{
		items,err:=daemon.NewClient().ListTasks(taskSession)
		if err!=nil { return err }
		if taskListJSON { return printTaskJSON(items) }
		for _,t:=range items { if err:=printTaskStatus(t,false); err!=nil { return err } }
		return nil
	},
}
var taskStatusCmd=&cobra.Command{
	Use:"status TASK_ID",Args:cobra.ExactArgs(1),Short:"Inspect a task without waiting",
	RunE:func(cmd *cobra.Command,args []string)error{
		t,err:=daemon.NewClient().TaskStatus(args[0])
		if err!=nil { return err }
		return printTaskStatus(t,taskStatusJSON)
	},
}
var taskOutputCmd=&cobra.Command{
	Use:"output TASK_ID",Args:cobra.ExactArgs(1),Short:"Read a snapshot of captured task output",
	RunE:func(cmd *cobra.Command,args []string)error{
		if taskOffset<0 || (taskOutputJSON && taskRaw) { return fmt.Errorf("invalid output options") }
		client:=daemon.NewClient()
		chunk,err:=client.TaskOutput(args[0],taskOffset)
		if err!=nil { return err }
		if taskOutputJSON { return printTaskJSON(chunk) }
		// The first snapshot defines the upper bound even if more arrives.
		end:=chunk.Status.OutputBytes
		offset:=taskOffset
		for {
			n:=min(int64(len(chunk.Data)),end-offset)
			if n<0 { return fmt.Errorf("invalid task output response") }
			data:=chunk.Data[:n]
			if taskRaw { _,err=os.Stdout.Write(data) } else { _,err=fmt.Print(safeTaskText(data)) }
			if err!=nil { return err }
			offset+=n
			if offset>=end { break }
			if n==0 { return fmt.Errorf("task output ended before snapshot boundary") }
			chunk,err=client.TaskOutput(args[0],offset)
			if err!=nil { return err }
		}
		if chunk.Status.DroppedBytes>0 { fmt.Fprintf(os.Stderr,"shelli: task output truncated; %d bytes omitted\n",chunk.Status.DroppedBytes) }
		return nil
	},
}
var taskWaitCmd=&cobra.Command{
	Use:"wait TASK_ID",Args:cobra.ExactArgs(1),Short:"Wait for task outcome and propagate known exit code",
	RunE:func(cmd *cobra.Command,args []string)error{
		if taskWaitTimeout<0 || taskWaitTimeout>86400 { return fmt.Errorf("invalid observer timeout") }
		client:=daemon.NewClient()
		deadline:=time.Now().Add(time.Duration(taskWaitTimeout)*time.Second)
		for {
			t,err:=client.TaskStatus(args[0])
			if err!=nil { return err }
			if t.State!="starting" && t.State!="running" {
				if err=printTaskStatus(t,taskWaitJSON); err!=nil { return err }
				if t.ExitCode!=nil && (t.State=="completed" || t.State=="rejected") {
					if *t.ExitCode!=0 { os.Exit(*t.ExitCode) }
					return nil
				}
				return fmt.Errorf("task ended with state %s; no verified exit code",t.State)
			}
			if taskWaitTimeout>0 && !time.Now().Before(deadline) { return fmt.Errorf("observer timeout; task remains owned by daemon") }
			time.Sleep(200*time.Millisecond)
		}
	},
}
func init(){
	taskCmd.AddCommand(taskListCmd,taskStatusCmd,taskOutputCmd,taskWaitCmd)
	taskListCmd.Flags().StringVar(&taskSession,"session","","Filter by session name")
	taskListCmd.Flags().BoolVar(&taskListJSON,"json",false,"Output JSON")
	taskStatusCmd.Flags().BoolVar(&taskStatusJSON,"json",false,"Output JSON")
	taskWaitCmd.Flags().BoolVar(&taskWaitJSON,"json",false,"Output JSON")
	taskWaitCmd.Flags().IntVar(&taskWaitTimeout,"timeout",0,"Observer timeout in seconds (0 waits indefinitely; never cancels task)")
	taskOutputCmd.Flags().Int64Var(&taskOffset,"offset",0,"Start at captured byte offset")
	taskOutputCmd.Flags().BoolVar(&taskOutputJSON,"json",false,"Return one page with base64 data and next_offset")
	taskOutputCmd.Flags().BoolVar(&taskRaw,"raw",false,"Write unfiltered bytes (may contain unsafe terminal controls)")
}
