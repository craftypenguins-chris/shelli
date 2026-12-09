package cmd

import (
	"fmt"
	"io"
	"os"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var source,host,user,token,instance string
	var generation,timeout int
	var jsonOutput bool
	c:=&cobra.Command{Use:"upload-probe SESSION",Args:cobra.ExactArgs(1),Short:"Verify a bounded local binary payload through the private remote decoder (no remote file)",
		RunE:func(cmd *cobra.Command,args []string) error {
			if source=="" { return fmt.Errorf("--from is required") }
			for _,flag:=range []string{"expect-host","expect-user","expect-context","expect-instance"} {
				if cmd.Flags().Changed(flag) { v,_:=cmd.Flags().GetString(flag); if v=="" { return fmt.Errorf("--%s must not be empty",flag) } }
			}
			if cmd.Flags().Changed("expect-generation") && generation<1 { return fmt.Errorf("--expect-generation must be positive") }
			info,err:=os.Stat(source)
			if err!=nil { return err }
			if !info.Mode().IsRegular() || info.Size()>daemon.MaxUploadProbe { return fmt.Errorf("upload probe requires a regular local file of at most 4096 bytes") }
			f,err:=os.Open(source)
			if err!=nil { return err }
			defer f.Close()
			info,err=f.Stat()
			if err!=nil { return err }
			if !info.Mode().IsRegular() { return fmt.Errorf("source is not a regular file") }
			data,err:=io.ReadAll(io.LimitReader(f,daemon.MaxUploadProbe+1))
			if err!=nil { return err }
			if len(data)>daemon.MaxUploadProbe { return fmt.Errorf("upload probe source exceeds 4096 bytes") }
			r,err:=daemon.NewClient().UploadProbe(args[0],data,timeout,daemon.ShellGuard{Host:host,User:user,Context:token},instance,generation)
			if err!=nil { return err }
			// Do not print or duplicate the file payload in CLI diagnostics.
			r.Data=nil
			if jsonOutput { return printTaskJSON(r) }
			fmt.Printf("Verified upload round trip: %d bytes, SHA-256 %s (context generation %d)\n",r.Size,r.SHA256,r.ContextGeneration)
			return nil
		}}
	c.Flags().StringVar(&source,"from","","Local binary fixture (max 4096 bytes)")
	c.Flags().StringVar(&host,"expect-host","","Require exact remote hostname")
	c.Flags().StringVar(&user,"expect-user","","Require exact remote effective user")
	c.Flags().StringVar(&token,"expect-context","","Require exact current context token")
	c.Flags().StringVar(&instance,"expect-instance","","Pin session instance with --expect-generation")
	c.Flags().IntVar(&generation,"expect-generation",0,"Pin context generation with --expect-instance")
	c.Flags().IntVar(&timeout,"timeout",30,"Total operation timeout in seconds")
	c.Flags().BoolVar(&jsonOutput,"json",false,"Return verified metadata, not file contents")
	machineCmd.AddCommand(c)

	for _,revoke:=range []bool{false,true} {
		var ttl int
		var asJSON bool
		op:="grant-write"
		if revoke { op="revoke-write" }
		grantCmd:=&cobra.Command{Use:op+" SESSION",Args:cobra.ExactArgs(1),Short:"Manage a temporary filesystem API write grant for an exact context",
			RunE:func(cmd *cobra.Command,args []string)error {
				if err:=checkFSFlags(cmd); err!=nil { return err }
				if fsHost!="" || fsUser!="" || fsVersion!="" || cmd.Flags().Changed("timeout") { return fmt.Errorf("grant/revoke requires instance, generation and context token; other filesystem flags are not supported") }
				r,err:=daemon.NewClient().FilesystemWriteGrant(args[0],fsInstance,fsGeneration,fsContext,ttl,revoke)
				if err!=nil { return err }
				if asJSON { return printTaskJSON(r) }
				if r.FilesystemWriteGranted { fmt.Printf("Write grant active until %s (generation %d); filesystem mutation API not yet implemented\n",r.FilesystemWriteGrantUntil.UTC().Format("2006-01-02T15:04:05Z"),r.Generation) } else { fmt.Println("Filesystem write grant inactive") }
				return nil
			}}
		if !revoke { grantCmd.Flags().IntVar(&ttl,"ttl",300,"Grant lifetime in seconds (1–900)") }
		grantCmd.Flags().BoolVar(&asJSON,"json",false,"Return managed context status")
		fsCmd.AddCommand(grantCmd)
	}
}
