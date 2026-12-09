package cmd

import (
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

type daemonDiagnostic struct {
	Client daemon.BuildIdentity `json:"client"`
	Daemon daemon.DaemonStatus `json:"daemon"`
	Desired *daemon.DaemonConfiguration `json:"desired,omitempty"`
	BuildMatch string `json:"build_match"`
	ConfigMatch string `json:"config_match"`
	Warnings []string `json:"warnings"`
}

func diagnoseDaemon() (daemonDiagnostic,error) {
	r:=daemonDiagnostic{Client:daemon.CurrentBuild(version,commit,date),BuildMatch:"unknown",ConfigMatch:"unknown",Warnings:[]string{}}
	cfg,err:=daemon.LoadDaemonConfiguration()
	if err!=nil { r.Warnings=append(r.Warnings,"desired configuration invalid: "+err.Error()) } else { r.Desired=&cfg; if err=cfg.CheckPaths(); err!=nil { r.Warnings=append(r.Warnings,"desired startup paths invalid: "+err.Error()) } }
	s,err:=daemon.NewClient().DaemonStatus()
	if err!=nil { return r,err }
	r.Daemon=s
	if !s.Running {
		r.BuildMatch="not_running"
		r.ConfigMatch="not_running"
		r.Warnings=append(r.Warnings,"daemon is stopped; diagnostics did not start it")
		return r,nil
	}
	if s.Build!=nil && s.Build.SHA256!="" && r.Client.SHA256!="" {
		r.BuildMatch="same"
		if s.Build.SHA256!=r.Client.SHA256 {
			r.BuildMatch="different"
			r.Warnings=append(r.Warnings,"client and daemon binaries differ; review active sessions before explicit restart")
		}
	} else { r.Warnings=append(r.Warnings,"daemon build identity unavailable; compatibility not established") }
	if s.Configuration!=nil && r.Desired!=nil {
		r.ConfigMatch="same"
		if s.Configuration.Settings!=r.Desired.Settings {
			r.ConfigMatch="different"
			r.Warnings=append(r.Warnings,"running settings differ from desired settings; restart --apply-config is required")
		}
	}
	if s.Protocol!=0 && s.Protocol!=daemon.ProtocolVersion { r.Warnings=append(r.Warnings,"protocol version differs") }
	if s.HistoryFailedSessions>0 { r.Warnings=append(r.Warnings,"history storage failed for one or more sessions; transcript may be incomplete") }
	if s.AuditFailed { r.Warnings=append(r.Warnings,"daemon reported an audit failure"); if s.AuditRequired { r.Warnings=append(r.Warnings,"strict admission audit is latched; new work denied until reviewed restart") } }
	if s.UncertainSessions>0 { r.Warnings=append(r.Warnings,"one or more sessions are quarantined; inspect context status") }
	if s.PendingLauncherCleanup>0 { r.Warnings=append(r.Warnings,"launcher cleanup is pending") }
	return r,nil
}

func init(){
	var configJSON,doctorJSON bool
	config:=&cobra.Command{Use:"config",Short:"Show resolved desired daemon settings without starting it",Args:cobra.NoArgs,
		RunE:func(cmd *cobra.Command,args []string)error{
			cfg,err:=daemon.LoadDaemonConfiguration()
			if err!=nil { return err }
			if configJSON { return printTaskJSON(cfg) }
			s:=cfg.Settings
			fmt.Printf("Configuration: %s (present: %t)\nBackend: %s\nData directory: %s\nMemory output limit: %d bytes\nStopped TTL: %ds\nLog file: %s\n",cfg.Path,cfg.Present,s.Backend,s.DataDir,s.MaxOutputBytes,s.StoppedTTLSeconds,s.LogFile)
			return nil
		}}
	config.Flags().BoolVar(&configJSON,"json",false,"Output JSON")
	doctor:=&cobra.Command{Use:"doctor",Short:"Compare client, live daemon and desired configuration without mutation",Args:cobra.NoArgs,
		RunE:func(cmd *cobra.Command,args []string)error{
			r,err:=diagnoseDaemon()
			if err!=nil { return err }
			if doctorJSON { return printTaskJSON(r) }
			fmt.Printf("Client: %s (%s)\nDaemon running: %t\nBinary match: %s\nSettings match: %s\n",r.Client.Version,r.Client.Commit,r.Daemon.Running,r.BuildMatch,r.ConfigMatch)
			for _,w:=range r.Warnings { fmt.Println("Warning:",safeTaskText([]byte(w))) }
			return nil
		}}
	doctor.Flags().BoolVar(&doctorJSON,"json",false,"Output JSON")
	daemonCmd.AddCommand(config,doctor)
}
