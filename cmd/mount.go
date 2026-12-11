package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var instance, context string
	var generation int
	c := &cobra.Command{
		Use: "mount SESSION REMOTE_DIR LOCAL_DIR", Args: cobra.ExactArgs(3),
		Short: "Mount one remote directory read only, pinned to the current execution context",
		RunE: func(cmd *cobra.Command, args []string) error {
			if instance == "" || generation < 1 || context == "" {
				return fmt.Errorf("exact --expect-instance, --expect-generation and --expect-context are required")
			}
			server, err := daemon.MountReadOnly(daemon.NewClient(), args[0], args[1], args[2], daemon.ShellGuard{Context: context}, instance, generation)
			if err != nil { return err }
			fmt.Fprintf(os.Stderr, "Mounted %s at %s (read only). Interrupt to unmount.\n", args[1], args[2])
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
			<-sig
			return server.Unmount()
		},
	}
	c.Flags().StringVar(&instance, "expect-instance", "", "Pinned session instance")
	c.Flags().IntVar(&generation, "expect-generation", 0, "Pinned context generation")
	c.Flags().StringVar(&context, "expect-context", "", "Pinned context token")
	rootCmd.AddCommand(c)
}
