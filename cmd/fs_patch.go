package cmd

import (
	"fmt"
	"os"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

func init() {
	var source, backend string
	var asJSON bool
	c := &cobra.Command{
		Use: "patch SESSION REMOTE_PATH", Args: cobra.ExactArgs(2),
		Short: "Apply a unified diff when the remote file is still the expected version",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkFSFlags(cmd); err != nil { return err }
			if source == "" || fsVersion == "" || fsInstance == "" || fsGeneration < 1 || fsContext == "" {
				return fmt.Errorf("--from, --expect-version, and exact instance, generation and context pins required")
			}
			diff, err := os.ReadFile(source)
			if err != nil { return err }
			meta, err := daemon.NewClient().FilesystemPatch(args[0], []byte(args[1]), diff, backend, fsTimeout, fsGuard(), fsInstance, fsGeneration, fsVersion)
			if err != nil { return err }
			if asJSON { return printTaskJSON(meta) }
			fmt.Printf("Patched %s\nVersion: %s\n", args[1], meta.Version)
			return nil
		},
	}
	c.Flags().StringVar(&source, "from", "", "Unified diff to apply")
	c.Flags().StringVar(&backend, "backend", daemon.FSBackendInline, "Explicit backend: inline-gnu or armored-pty-v2")
	c.Flags().BoolVar(&asJSON, "json", false, "Return the published file metadata")
	fsCmd.AddCommand(c)
}
