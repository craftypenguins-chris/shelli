package cmd

import (
	"fmt"
	"io"
	"os"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var source,host,user,token,instance,operation string
	var timeout,generation,cancelAfter int
	var disposable,asJSON bool
	c:=&cobra.Command{Use:"stream-probe SESSION",Args:cobra.ExactArgs(1),Short:"Verify a bounded armored multi-packet transfer in a disposable session",
		RunE:func(cmd *cobra.Command,args []string)error{
			if !disposable || source=="" { return fmt.Errorf("--disposable and --from are required; use nonsensitive test data only") }
			for _,flag:=range []string{"expect-host","expect-user","expect-context","expect-instance"} {
				if cmd.Flags().Changed(flag) { v,_:=cmd.Flags().GetString(flag); if v=="" { return fmt.Errorf("--%s must not be empty",flag) } }
			}
			if cmd.Flags().Changed("expect-generation") && generation<1 { return fmt.Errorf("--expect-generation must be positive") }
			info,err:=os.Stat(source)
			if err!=nil { return err }
			if !info.Mode().IsRegular() || info.Size()>daemon.MaxStreamProbe { return fmt.Errorf("source must be a regular file of at most 256 KiB") }
			f,err:=os.Open(source)
			if err!=nil { return err }
			defer f.Close()
			info,err=f.Stat()
			if err!=nil { return err }
			if !info.Mode().IsRegular() { return fmt.Errorf("source must be regular") }
			data,err:=io.ReadAll(io.LimitReader(f,daemon.MaxStreamProbe+1))
			if err!=nil { return err }
			if len(data)>daemon.MaxStreamProbe { return fmt.Errorf("source exceeds 256 KiB") }
			var boundary *int
			if cmd.Flags().Changed("cancel-after") { boundary=&cancelAfter }
			r,err:=daemon.NewClient().StreamProbeWithOptions(args[0],data,timeout,daemon.ShellGuard{Host:host,User:user,Context:token},instance,generation,operation,boundary)
			if err!=nil { return err }
			r.Data=nil
			if asJSON { return printTaskJSON(r) }
			if r.Cancelled { fmt.Printf("Verified cancellation after %d bytes; terminal restored\n",r.Size); return nil }
			fmt.Printf("Verified armored stream: %d bytes, SHA-256 %s; terminal restored (generation %d)\n",r.Size,r.SHA256,r.ContextGeneration)
			return nil
		}}
	c.Flags().BoolVar(&disposable,"disposable",false,"Acknowledge this is a disposable test session")
	c.Flags().StringVar(&source,"from","","Nonsensitive local fixture (max 256 KiB)")
	c.Flags().IntVar(&timeout,"timeout",30,"Overall deadline in seconds (1–30)")
	c.Flags().StringVar(&host,"expect-host","","Require exact remote hostname")
	c.Flags().StringVar(&user,"expect-user","","Require exact effective remote user")
	c.Flags().StringVar(&token,"expect-context","","Require exact context token")
	c.Flags().StringVar(&instance,"expect-instance","","Pin instance with --expect-generation")
	c.Flags().IntVar(&generation,"expect-generation",0,"Pin generation with --expect-instance")
	c.Flags().StringVar(&operation,"operation","echo","Fixed operation: echo or hash")
	c.Flags().IntVar(&cancelAfter,"cancel-after",0,"Cancel at this acknowledged packet boundary (diagnostic)")
	c.Flags().BoolVar(&asJSON,"json",false,"Return receipt metadata")
	machineCmd.AddCommand(c)
}
