package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var statusJSON bool
	status := &cobra.Command{
		Use: "status", Short: "Show daemon and session status without starting it",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := daemon.NewClient().DaemonStatus()
			if err != nil { return err }
			if statusJSON {
				data, err := json.MarshalIndent(s, "", "  ")
				if err != nil { return err }
				fmt.Println(string(data))
			} else if !s.Running {
				fmt.Println("Daemon stopped")
			} else {
				fmt.Printf("Daemon running (PID: %d, active: %d, stopped: %d)\n", s.PID, s.ActiveSessions, s.StoppedSessions)
				if s.Build!=nil { fmt.Printf("Build: %s (%s), protocol %d\n",s.Build.Version,s.Build.Commit,s.Protocol) }
				if s.Configuration!=nil { fmt.Printf("Storage: %s; active operations: %d; uncertain sessions: %d\n",s.Configuration.Settings.Backend,s.ActiveOperations,s.UncertainSessions) }
				if s.Legacy { fmt.Println("Legacy daemon; use daemon restart --force to upgrade") }
				if s.Stopping { fmt.Println("Shutdown in progress") }
			}
			return nil
		},
	}
	status.Flags().BoolVar(&statusJSON, "json", false, "Output as JSON")
	daemonCmd.AddCommand(status)
	daemonCmd.AddCommand(&cobra.Command{
		Use:"start", Short:"Start the background daemon if stopped", Args:cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return startDaemon()
		},
	})
	for _, action := range []string{"stop","restart"} {
		action := action
		var force,applyConfig bool
		control := &cobra.Command{
			Use: action, Short: action+" the background daemon", Args:cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				client:=daemon.NewClient()
				if action=="restart" {
					cfg,err:=daemon.LoadDaemonConfiguration()
					if err!=nil { return fmt.Errorf("restart refused before stopping: %w",err) }
					if err=cfg.CheckPaths(); err!=nil { return fmt.Errorf("restart refused before stopping: %w",err) }
					status,err:=client.DaemonStatus()
					if err!=nil { return err }
					if status.Running && status.Configuration!=nil && status.Configuration.Settings!=cfg.Settings && !applyConfig {
						return fmt.Errorf("restart would change effective daemon settings; review daemon doctor and explicitly use --apply-config")
					}
				}
				if err := client.StopDaemon(force); err != nil { return err }
				fmt.Println("Daemon stopped")
				if action == "restart" { return startDaemon() }
				return nil
			},
		}
		control.Flags().BoolVar(&force,"force",false,"Allow disconnecting active sessions (required for legacy daemons)")
		if action=="restart" { control.Flags().BoolVar(&applyConfig,"apply-config",false,"Allow restart with changed effective startup settings") }
		daemonCmd.AddCommand(control)
	}
}

func startDaemon() error {
	client := daemon.NewClient()
	status, err := client.DaemonStatus()
	if err != nil { return err }
	if status.Running {
		if status.Stopping { return fmt.Errorf("daemon is shutting down; retry when stopped") }
		fmt.Println("Daemon already running")
		return nil
	}
	if err := client.EnsureDaemon(); err != nil { return err }
	fmt.Println("Daemon started")
	return nil
}
