package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/schovi/shelli/internal/bulk"
	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	bulkCmd := &cobra.Command{
		Use:   "bulk",
		Short: "Copy a large file with scp as the normal login, not through a guarded session",
	}
	download := &cobra.Command{
		Use:   "download REMOTE_PATH LOCAL_PATH",
		Args:  cobra.ExactArgs(2),
		Short: "Download a large file without using the guarded shell",
		RunE: func(cmd *cobra.Command, args []string) error {
			tr, err := bulkTransfer(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return tr.Download(ctx, args[0], args[1])
		},
	}
	upload := &cobra.Command{
		Use:   "upload LOCAL_PATH REMOTE_PATH",
		Args:  cobra.ExactArgs(2),
		Short: "Upload a large file without using the guarded shell",
		RunE: func(cmd *cobra.Command, args []string) error {
			tr, err := bulkTransfer(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return tr.Upload(ctx, args[0], args[1])
		},
	}
	for _, c := range []*cobra.Command{download, upload} {
		c.Flags().String("transport", "", "ssh or teleport")
		c.Flags().String("target", "", "Host or user@host for the normal login")
		c.Flags().String("profile", "", "Connection profile that names the transport and target")
	}
	bulkCmd.AddCommand(download, upload)
	rootCmd.AddCommand(bulkCmd)
}

func bulkTransfer(cmd *cobra.Command) (bulk.Transfer, error) {
	transport, _ := cmd.Flags().GetString("transport")
	target, _ := cmd.Flags().GetString("target")
	profile, _ := cmd.Flags().GetString("profile")
	if profile != "" && (transport != "" || target != "") {
		return bulk.Transfer{}, fmt.Errorf("pass a profile or a transport and target, not both")
	}
	if profile != "" {
		cfg, err := daemon.LoadProfiles(profilesFile)
		if err != nil {
			return bulk.Transfer{}, err
		}
		p, ok := cfg.Profiles[profile]
		if !ok {
			return bulk.Transfer{}, fmt.Errorf("profile %q not found", profile)
		}
		if p.Transport == "local" {
			return bulk.Transfer{}, fmt.Errorf("bulk transfer requires ssh or teleport")
		}
		transport, target = p.Transport, p.Target
	}
	if transport == "" || target == "" {
		return bulk.Transfer{}, fmt.Errorf("transport and target are required")
	}
	return bulk.Transfer{Transport: transport, Target: target, Progress: os.Stderr}, nil
}
