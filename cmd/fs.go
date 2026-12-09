package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var fsCmd=&cobra.Command{Use:"fs",Short:"Verified remote filesystem operations (writes require explicit grants)"}
var fsTimeout int
var fsHost,fsUser,fsContext,fsInstance,fsVersion string
var fsBackend string
var fsGeneration int

func filesystemRequest(op,path string) daemon.FSRequest {
	return daemon.FSRequest{Backend:fsBackend,Operation:op,Path:[]byte(path),ExpectedInstance:fsInstance,ExpectedGeneration:fsGeneration,ExpectedVersion:fsVersion}
}

func safeFSName(data []byte) string {
	return strings.NewReplacer("\n","\\x0a","\t","\\x09").Replace(safeTaskText(data))
}

func fsGuard() daemon.ShellGuard { return daemon.ShellGuard{Host:fsHost,User:fsUser,Context:fsContext} }

func checkFSFlags(cmd *cobra.Command) error {
	for _,flag:=range []string{"expect-host","expect-user","expect-context","expect-instance","expect-version"} {
		if cmd.Flags().Changed(flag) {
			v,_:=cmd.Flags().GetString(flag)
			if v=="" { return fmt.Errorf("--%s must not be empty",flag) }
		}
	}
	if cmd.Flags().Changed("expect-generation") && fsGeneration<1 { return fmt.Errorf("--expect-generation must be positive") }
	return nil
}

func newFSCommand(op string)*cobra.Command {
	var jsonOutput,raw bool
	var offset int64
	var length int
	args:=cobra.ExactArgs(2)
	use:=op+" SESSION PATH"
	if op=="capabilities" { args=cobra.ExactArgs(1); use=op+" SESSION" }
	c:=&cobra.Command{Use:use,Args:args,RunE:func(cmd *cobra.Command,args []string)error{
		if err:=checkFSFlags(cmd); err!=nil { return err }
		if raw && jsonOutput { return fmt.Errorf("--raw and --json are mutually exclusive") }
		path:=""
		if len(args)==2 { path=args[1] }
		req:=filesystemRequest(op,path)
		if op=="read" { req.Offset=offset; req.Length=length }
		r,err:=daemon.NewClient().Filesystem(args[0],req,fsTimeout,fsGuard())
		if err!=nil { return err }
		if raw {
			n,err:=os.Stdout.Write(r.Data)
			if err==nil && n!=len(r.Data) { return io.ErrShortWrite }
			return err
		}
		// Binary data and byte paths are represented as base64 in JSON.
		if jsonOutput || op=="read" || op=="capabilities" { return printTaskJSON(r) }
		switch op {
		case "stat":
			m:=r.Metadata
			fmt.Printf("%s\t%s\t%d bytes\tmode %04o\tuid %d\tgid %d\nVersion: %s\n",safeFSName(r.Path),m.Type,m.Size,m.Mode,m.UID,m.GID,m.Version)
		case "ls":
			for _,entry:=range r.Entries { fmt.Printf("%s\t%s\n",entry.Type,safeFSName(entry.Name)) }
		case "checksum":
			fmt.Println(r.SHA256)
		}
		return nil
	}}
	c.Flags().BoolVar(&jsonOutput,"json",false,"Return structured metadata and base64 byte fields")
	c.Flags().StringVar(&fsBackend,"backend",daemon.FSBackendInline,"Explicit read-only backend: inline-gnu or armored-pty-v2 (fail-stop on transport uncertainty)")
	if op=="read" {
		c.Flags().BoolVar(&raw,"raw",false,"Emit exact binary bytes; redirect to a file")
		c.Flags().Int64Var(&offset,"offset",0,"Byte offset")
		c.Flags().IntVar(&length,"length",daemon.MaxFSRead,"Maximum bytes to read")
	}
	return c
}

type downloadResult struct {
	Path string `json:"destination"`
	Size int64 `json:"size"`
	SHA256 string `json:"sha256"`
	InstanceID string `json:"instance_id"`
	ContextGeneration int `json:"context_generation"`
	Version string `json:"version"`
}

// Download uses a bounded overall time budget. Every chunk independently
// verifies the same session, generation and metadata version. No local
// destination is published until the final remote checksum matches.
func runFSDownload(session,remote,destination string)(downloadResult,error){
	var result downloadResult
	if fsTimeout<1 || fsTimeout>30 { return result,fmt.Errorf("timeout must be 1–30 seconds") }
	// The per-RPC timeout remains configurable, with a finite total budget.
	deadline:=time.Now().Add(120*time.Second)
	client:=daemon.NewClient()
	req:=filesystemRequest("stat",remote)
	call:=func(r daemon.FSRequest)(daemon.FSResult,error){
		left:=int(time.Until(deadline).Seconds())
		if left<1 { return daemon.FSResult{},fmt.Errorf("download deadline exceeded") }
		return client.Filesystem(session,r,min(fsTimeout,left),fsGuard())
	}
	initial,err:=call(req)
	if err!=nil { return result,err }
	if initial.Metadata.Type!="file" || initial.Metadata.Size>daemon.MaxFSInlineFile { return result,fmt.Errorf("download requires a regular file of at most 1 MiB") }
	req.ExpectedInstance=initial.InstanceID
	req.ExpectedGeneration=initial.ContextGeneration
	req.ExpectedVersion=initial.Metadata.Version
	dest,err:=filepath.Abs(destination)
	if err!=nil { return result,err }
	if _,err=os.Lstat(dest); err==nil { return result,fmt.Errorf("destination exists; refusing overwrite") } else if !os.IsNotExist(err) { return result,err }
	f,err:=os.CreateTemp(filepath.Dir(dest),".shelli-download-")
	if err!=nil { return result,err }
	defer os.Remove(f.Name())
	defer f.Close()
	h:=sha256.New()
	if fsBackend==daemon.FSBackendArmored {
		left:=int(time.Until(deadline).Seconds())
		if left<1 { return result,fmt.Errorf("download deadline exceeded") }
		bulk,e:=client.FilesystemDownload(session,req,int(initial.Metadata.Size),left,fsGuard())
		if e!=nil { return result,e }
		if bulk.Metadata==nil || *bulk.Metadata!=*initial.Metadata { return result,fmt.Errorf("CONFLICT: download metadata changed") }
		if _,e=io.MultiWriter(f,h).Write(bulk.Data); e!=nil { return result,e }
		if bulk.SHA256!=hex.EncodeToString(h.Sum(nil)) { return result,fmt.Errorf("INTEGRITY: download checksum mismatch") }
	} else {
	for offset:=int64(0); offset<initial.Metadata.Size; {
		req.Operation="read"
		req.Offset=offset
		req.Length=int(min(int64(daemon.MaxFSRead),initial.Metadata.Size-offset))
		part,err:=call(req)
		if err!=nil { return result,err }
		if len(part.Data)!=req.Length { return result,fmt.Errorf("INTEGRITY: short download chunk") }
		if _,err=io.MultiWriter(f,h).Write(part.Data); err!=nil { return result,err }
		offset+=int64(len(part.Data))
	}
	req.Operation="checksum"; req.Offset=0; req.Length=0
	final,err:=call(req)
	if err!=nil { return result,err }
	if final.SHA256!=hex.EncodeToString(h.Sum(nil)) { return result,fmt.Errorf("CONFLICT: remote checksum differs from download") }
	}
	digest:=hex.EncodeToString(h.Sum(nil))
	if err=f.Sync(); err!=nil { return result,err }
	if err=f.Close(); err!=nil { return result,err }
	// Same-directory hard link provides atomic no-replace publication,
	// even if another process creates the destination after Lstat.
	if err=os.Link(f.Name(),dest); err!=nil { return result,fmt.Errorf("publish download (no overwrite): %w",err) }
	return downloadResult{Path:dest,Size:initial.Metadata.Size,SHA256:digest,InstanceID:initial.InstanceID,ContextGeneration:initial.ContextGeneration,Version:req.ExpectedVersion},nil
}

func init(){
	rootCmd.AddCommand(fsCmd)
	fsCmd.PersistentFlags().IntVar(&fsTimeout,"timeout",30,"Per-operation timeout in seconds (1–30)")
	fsCmd.PersistentFlags().StringVar(&fsHost,"expect-host","","Require exact hostname")
	fsCmd.PersistentFlags().StringVar(&fsUser,"expect-user","","Require exact effective user")
	fsCmd.PersistentFlags().StringVar(&fsContext,"expect-context","","Require exact context token")
	fsCmd.PersistentFlags().StringVar(&fsInstance,"expect-instance","","Pin session instance with --expect-generation")
	fsCmd.PersistentFlags().IntVar(&fsGeneration,"expect-generation",0,"Pin context generation with --expect-instance")
	fsCmd.PersistentFlags().StringVar(&fsVersion,"expect-version","","Require exact metadata version")
	for _,op:=range []string{"capabilities","stat","ls","read","checksum"} { fsCmd.AddCommand(newFSCommand(op)) }
	var downloadJSON bool
	d:=&cobra.Command{Use:"download SESSION REMOTE_PATH LOCAL_PATH",Args:cobra.ExactArgs(3),Short:"Verify and publish a small file locally without overwriting",
		RunE:func(cmd *cobra.Command,args []string)error{
			if err:=checkFSFlags(cmd); err!=nil { return err }
			r,err:=runFSDownload(args[0],args[1],args[2])
			if err!=nil { return err }
			if downloadJSON { return printTaskJSON(r) }
			fmt.Printf("Downloaded %d bytes; SHA-256 %s\n",r.Size,r.SHA256)
			return nil
		}}
	d.Flags().BoolVar(&downloadJSON,"json",false,"Return verified download metadata")
	d.Flags().StringVar(&fsBackend,"backend",daemon.FSBackendInline,"Explicit read-only backend: inline-gnu or armored-pty-v2 (fail-stop on transport uncertainty)")
	fsCmd.AddCommand(d)
}
