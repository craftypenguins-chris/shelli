package cmd

import (
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var taskCancelJSON,taskInputJSON,taskInputCtrlC bool
var taskInputSequence int64

var taskCancelCmd=&cobra.Command{
	Use:"cancel TASK_ID",Args:cobra.ExactArgs(1),Short:"Request a task-bound terminal interrupt",
	RunE:func(cmd *cobra.Command,args []string)error{
		status,err:=daemon.NewClient().CancelTask(args[0])
		if err!=nil { return err }
		return printTaskStatus(status,taskCancelJSON)
	},
}

var taskInputCmd=&cobra.Command{
	Use:"input TASK_ID [TEXT]",Args:cobra.RangeArgs(1,2),
	Short:"Reply to an explicit shelli_read input request (not a password prompt)",
	RunE:func(cmd *cobra.Command,args []string)error{
		client:=daemon.NewClient()
		if taskInputCtrlC {
			if len(args)!=1 || cmd.Flags().Changed("sequence") { return fmt.Errorf("--ctrl-c is cancellation and takes no text or sequence") }
			status,err:=client.CancelTask(args[0])
			if err!=nil { return err }
			return printTaskStatus(status,taskInputJSON)
		}
		if len(args)!=2 || taskInputSequence<1 { return fmt.Errorf("provide text and --sequence from task status --json") }
		status,err:=client.InputTask(args[0],taskInputSequence,args[1])
		if err!=nil { return err }
		return printTaskStatus(status,taskInputJSON)
	},
}

func init(){
	taskCmd.AddCommand(taskCancelCmd,taskInputCmd)
	taskCancelCmd.Flags().BoolVar(&taskCancelJSON,"json",false,"Output JSON")
	taskInputCmd.Flags().Int64Var(&taskInputSequence,"sequence",0,"Required pending cooperative request sequence")
	taskInputCmd.Flags().BoolVar(&taskInputCtrlC,"ctrl-c",false,"Request cancellation instead of supplying text")
	taskInputCmd.Flags().BoolVar(&taskInputJSON,"json",false,"Output JSON")
}
