package cmd

import (
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var statusJSON bool
	status:=&cobra.Command{
		Use:"stream-status SESSION [OPERATION_ID]",Args:cobra.RangeArgs(1,2),
		Short:"Inspect the latest in-memory armored stream operation and acknowledged progress",
		RunE:func(cmd *cobra.Command,args []string)error{
			id:=""
			if len(args)==2 { id=args[1] }
			r,err:=daemon.NewClient().StreamStatus(args[0],id)
			if err!=nil { return err }
			if statusJSON { return printTaskJSON(r) }
			fmt.Printf("%s %s %s: %d/%d acknowledged bytes (%d packets), generation %d\n",r.OperationID,r.State,r.Operation,r.AcknowledgedBytes,r.TotalBytes,r.AcknowledgedPackets,r.ContextGeneration)
			fmt.Printf("Instance: %s; cancel requested: %t; terminal restored: %t; launcher stop requested: %t; launcher cleanup pending: %t\n",r.InstanceID,r.CancelRequested,r.TerminalRestored,r.LauncherStopRequested,r.LauncherCleanupPending)
			return nil
		},
	}
	status.Flags().BoolVar(&statusJSON,"json",false,"Return operation metadata as JSON")
	var instance string
	var generation int
	var cancelJSON bool
	cancel:=&cobra.Command{
		Use:"stream-cancel SESSION OPERATION_ID",Args:cobra.ExactArgs(2),
		Short:"Request live cancellation at the next acknowledged packet boundary",
		RunE:func(cmd *cobra.Command,args []string)error{
			r,err:=daemon.NewClient().CancelStream(args[0],args[1],instance,generation)
			if err!=nil { return err }
			if cancelJSON { return printTaskJSON(r) }
			fmt.Printf("Cancellation requested for %s; %d bytes acknowledged at admission. Inspect stream-status for verified completion.\n",r.OperationID,r.AcknowledgedBytes)
			return nil
		},
	}
	cancel.Flags().StringVar(&instance,"expect-instance","","Exact stream session instance")
	cancel.Flags().IntVar(&generation,"expect-generation",0,"Exact stream context generation")
	cancel.Flags().BoolVar(&cancelJSON,"json",false,"Return cancellation admission metadata")
	_ = cancel.MarkFlagRequired("expect-instance")
	_ = cancel.MarkFlagRequired("expect-generation")
	machineCmd.AddCommand(status,cancel)
}
