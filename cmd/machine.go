package cmd

import (
	"fmt"
	"os"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var machineCmd=&cobra.Command{Use:"machine",Short:"Experimental private machine protocol diagnostics"}
var machineSize,machineTimeout int
var machineJSON,machineRaw bool
var machineHost,machineUser,machineContext string

var machineProbeCmd=&cobra.Command{
	Use:"probe SESSION",Args:cobra.ExactArgs(1),Short:"Verify a bounded synthetic binary payload in a guarded session",
	RunE:func(cmd *cobra.Command,args []string)error{
		if machineJSON && machineRaw { return fmt.Errorf("--json and --raw are mutually exclusive") }
		if machineSize<0 || machineSize>daemon.MaxMachinePayload || machineTimeout<1 || machineTimeout>30 { return fmt.Errorf("size must be 0–65536 and timeout 1–30 seconds") }
		for _,flag:=range []string{"expect-host","expect-user","expect-context"} {
			if cmd.Flags().Changed(flag) { value,_:=cmd.Flags().GetString(flag); if value=="" { return fmt.Errorf("--%s must not be empty",flag) } }
		}
		r,err:=daemon.NewClient().MachineProbe(args[0],machineSize,machineTimeout,daemon.ShellGuard{Host:machineHost,User:machineUser,Context:machineContext})
		if err!=nil { return err }
		if machineJSON { return printTaskJSON(r) }
		if machineRaw { n,err:=os.Stdout.Write(r.Data); if err==nil && n!=len(r.Data) { return fmt.Errorf("short payload write") }; return err }
		fmt.Printf("Verified %d bytes, SHA-256 %s (context generation %d)\n",r.Size,r.SHA256,r.ContextGeneration)
		return nil
	},
}

func init(){
	rootCmd.AddCommand(machineCmd)
	machineCmd.AddCommand(machineProbeCmd)
	machineProbeCmd.Flags().IntVar(&machineSize,"size",65536,"Synthetic payload size in bytes (0–65536)")
	machineProbeCmd.Flags().IntVar(&machineTimeout,"timeout",30,"Operation deadline in seconds (1–30)")
	machineProbeCmd.Flags().BoolVar(&machineJSON,"json",false,"Return verified metadata and base64 payload")
	machineProbeCmd.Flags().BoolVar(&machineRaw,"raw",false,"Write exact synthetic binary bytes (redirect to a file)")
	machineProbeCmd.Flags().StringVar(&machineHost,"expect-host","","Require exact remote hostname")
	machineProbeCmd.Flags().StringVar(&machineUser,"expect-user","","Require exact effective remote user")
	machineProbeCmd.Flags().StringVar(&machineContext,"expect-context","","Require exact current context token")
}
