package cmd

import (
	"fmt"
	"io"
	"os"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var source,oldHash,backend string
	var create,asJSON bool
	c:=&cobra.Command{Use:"write SESSION REMOTE_PATH",Args:cobra.ExactArgs(2),Short:"Publish a small verified remote file under an explicit context grant",
		RunE:func(cmd *cobra.Command,args []string)error{
			if err:=checkFSFlags(cmd); err!=nil { return err }
			if source=="" || fsInstance=="" || fsGeneration<1 || fsContext=="" { return fmt.Errorf("--from and exact instance, generation and context pins required") }
			if create && (fsVersion!="" || oldHash!="") || !create && (fsVersion=="" || oldHash=="") { return fmt.Errorf("choose --create or both --expect-version and --expect-sha256") }
			limit:=daemon.FSWriteLimit(backend)
			info,err:=os.Stat(source)
			if err!=nil { return err }
			if !info.Mode().IsRegular() || info.Size()>int64(limit) { return fmt.Errorf("source must be a regular local file of at most %d bytes",limit) }
			f,err:=os.Open(source)
			if err!=nil { return err }
			defer f.Close()
			info,err=f.Stat()
			if err!=nil { return err }
			if !info.Mode().IsRegular() { return fmt.Errorf("source must be regular") }
			data,err:=io.ReadAll(io.LimitReader(f,int64(limit)+1))
			if err!=nil { return err }
			if len(data)>limit { return fmt.Errorf("source exceeds %d bytes",limit) }
			timeout:=fsTimeout
			if backend==daemon.FSBackendArmored && len(data)>daemon.MaxFSWriteBytes && !cmd.Flags().Changed("timeout") { timeout=120 }
			r,err:=daemon.NewClient().FilesystemWrite(args[0],daemon.FSWriteRequest{Backend:backend,Path:[]byte(args[1]),Data:data,Create:create,ExpectedVersion:fsVersion,ExpectedSHA256:oldHash},timeout,fsGuard(),fsInstance,fsGeneration)
			if err!=nil { return err }
			if asJSON { return printTaskJSON(r) }
			fmt.Printf("Published %d bytes, SHA-256 %s (operation %s)\n",r.Size,r.SHA256,r.OperationID)
			return nil
		}}
	c.Flags().StringVar(&source,"from","","Local regular file (inline 4 KiB; armored 1 MiB)")
	c.Flags().StringVar(&backend,"backend",daemon.FSBackendInline,"Explicit write backend: inline-gnu or armored-pty-v2")
	c.Flags().BoolVar(&create,"create",false,"Create only; never overwrite an existing destination")
	c.Flags().StringVar(&oldHash,"expect-sha256","","Required previous content digest for replacement")
	c.Flags().BoolVar(&asJSON,"json",false,"Return verified write receipt")
	fsCmd.AddCommand(c)
}
