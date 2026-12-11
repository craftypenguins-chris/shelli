package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/schovi/shelli/internal/daemon"
)

// safeStream preserves printable UTF-8 and LF/TAB, escaping everything
// else rather than executing terminal instructions. It deliberately does
// not emulate a terminal or interpret escape sequences. Incomplete UTF-8
// is carried between pages, and flushed as escaped bytes on loss or EOF.
type safeStream struct {
	pending []byte
}

func (s *safeStream) render(data []byte, final bool) []byte {
	buf:=append(s.pending,data...)
	s.pending=nil
	out:=make([]byte,0,len(buf))
	for len(buf)>0 {
		if !final && !utf8.FullRune(buf) {
			s.pending=append([]byte(nil),buf...)
			break
		}
		r,n:=utf8.DecodeRune(buf)
		if r==utf8.RuneError && n==1 {
			out=fmt.Appendf(out,"\\x%02x",buf[0])
		} else if r=='\n' || r=='\t' || (unicode.IsPrint(r) && !unicode.Is(unicode.Cf,r)) {
			out=append(out,buf[:n]...)
		} else if r<128 {
			out=fmt.Appendf(out,"\\x%02x",r)
		} else {
			out=fmt.Appendf(out,"\\u{%x}",r)
		}
		buf=buf[n:]
	}
	return out
}

// Normalize PTY CRLF to LF for ordinary text output; never emit standalone
// carriage returns, escape sequences, C1 controls or Unicode format controls.
// JSON responses keep the existing machine-readable string representation.
func safeTerminalText(value string) string {
	return safeTaskText([]byte(strings.ReplaceAll(value,"\r\n","\n")))
}

func safeTaskText(data []byte) string {
	var s safeStream
	return string(s.render(data,true))
}

func taskIsActive(t daemon.TaskStatus) bool {
	return t.State=="starting" || t.State=="running"
}

type taskObserveOptions struct {
	offset int64
	follow,raw bool
	poll time.Duration
}

// Each observer has a private offset. Reads are bounded pages, not a
// subscription that can block the PTY reader. A gap is explicitly reported
// and the observer continues at the oldest retained byte.
func observeTask(ctx context.Context, client *daemon.Client,id string,opts taskObserveOptions,out,diagnostics io.Writer) (status daemon.TaskStatus,err error) {
	var display safeStream
	write:=func(data []byte,final bool) error {
		if !opts.raw { data=display.render(data,final) }
		if len(data)==0 { return nil }
		n,err:=out.Write(data)
		if err==nil && n!=len(data) { return io.ErrShortWrite }
		return err
	}
	defer func(){
		if flushErr:=write(nil,true); err==nil && flushErr!=nil { err=flushErr }
	}()
	offset:=opts.offset
	var snapshotEnd int64
	first:=true
	for {
		if err:=ctx.Err(); err!=nil { return status,err }
		page,err:=client.TaskOutput(id,offset)
		if err!=nil { return status,err }
		status=page.Status
		if status.OutputEnd-status.OutputStart!=status.OutputBytes || page.NextOffset>status.OutputEnd {
			return status,fmt.Errorf("incompatible task output protocol; restart daemon with the updated binary")
		}
		if page.StartOffset<offset || page.LostBytes!=page.StartOffset-offset || page.NextOffset-page.StartOffset!=int64(len(page.Data)) {
			return status,fmt.Errorf("invalid task output page")
		}
		if first { snapshotEnd=status.OutputEnd; first=false }
		if page.LostBytes>0 {
			if err:=write(nil,true); err!=nil { return status,err }
			lost:=page.LostBytes
			if !opts.follow { lost=min(lost,max(0,snapshotEnd-offset)) }
			if lost>0 { fmt.Fprintf(diagnostics,"shelli: observer missed %d bytes at offset %d; output was evicted\n",lost,offset) }
		}
		offset=page.StartOffset
		data:=page.Data
		if !opts.follow {
			if offset>=snapshotEnd { return status,nil }
			data=data[:min(int64(len(data)),snapshotEnd-offset)]
		}
		if err:=write(data,false); err!=nil { return status,err }
		offset+=int64(len(data))
		if !opts.follow && offset>=snapshotEnd { return status,nil }
		if opts.follow && !taskIsActive(status) && offset>=status.OutputEnd { return status,nil }
		if len(data)>0 { continue }
		if !opts.follow { return status,fmt.Errorf("task output ended before snapshot boundary") }
		select {
		case <-ctx.Done(): return status,ctx.Err()
		case <-time.After(opts.poll):
		}
	}
}

func followTask(client *daemon.Client,id string,offset int64,raw bool,poll time.Duration) (daemon.TaskStatus,error) {
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM)
	defer stop()
	status,err:=observeTask(ctx,client,id,taskObserveOptions{offset:offset,follow:true,raw:raw,poll:poll},os.Stdout,os.Stderr)
	if ctx.Err()!=nil {
		return status,fmt.Errorf("observer detached from task %s; task was not cancelled",id)
	}
	return status,err
}
