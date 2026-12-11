package cmd

import (
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var size,timeout,generation int
	var host,user,token,instance string
	var disposable,asJSON bool
	c:=&cobra.Command{
		Use:"raw-probe SESSION",Args:cobra.ExactArgs(1),
		Short:"Experimental raw PTY round trip; only for disposable guarded sessions",
		RunE:func(cmd *cobra.Command,args []string)error{
			if !disposable { return fmt.Errorf("--disposable required: this diagnostic can quarantine a session if a relay is not binary transparent") }
			for _,flag:=range []string{"expect-host","expect-user","expect-context","expect-instance"} {
				if cmd.Flags().Changed(flag) { v,_:=cmd.Flags().GetString(flag); if v=="" { return fmt.Errorf("--%s must not be empty",flag) } }
			}
			if cmd.Flags().Changed("expect-generation") && generation<1 { return fmt.Errorf("--expect-generation must be positive") }
			r,err:=daemon.NewClient().RawProbe(args[0],size,timeout,daemon.ShellGuard{Host:host,User:user,Context:token},instance,generation)
			if err!=nil { return err }
			// The client has checked all returned bytes. Only receipt
			// metadata is emitted; no binary data reaches the UI terminal.
			r.Data=nil
			if asJSON { return printTaskJSON(r) }
			fmt.Printf("Verified raw PTY round trip: %d bytes, SHA-256 %s; terminal restored (generation %d)\n",r.Size,r.SHA256,r.ContextGeneration)
			return nil
		},
	}
	c.Flags().BoolVar(&disposable,"disposable",false,"Acknowledge that this must be a disposable test session")
	c.Flags().IntVar(&size,"size",daemon.MaxRawProbe,"Synthetic raw packet size (0–65536 bytes)")
	c.Flags().IntVar(&timeout,"timeout",30,"Overall operation deadline (1–30 seconds)")
	c.Flags().StringVar(&host,"expect-host","","Require exact remote hostname")
	c.Flags().StringVar(&user,"expect-user","","Require exact remote effective user")
	c.Flags().StringVar(&token,"expect-context","","Require exact current context token")
	c.Flags().StringVar(&instance,"expect-instance","","Pin session instance with --expect-generation")
	c.Flags().IntVar(&generation,"expect-generation",0,"Pin context generation with --expect-instance")
	c.Flags().BoolVar(&asJSON,"json",false,"Return receipt metadata")
	machineCmd.AddCommand(c)
}
