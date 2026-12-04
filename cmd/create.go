package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/schovi/shelli/internal/daemon"
	"github.com/spf13/cobra"
)

var createCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a new interactive session",
	Args:  cobra.ExactArgs(1),
	RunE:  runCreate,
}

var (
	createGuarded bool
	createReplaceStopped bool
	createExpectedInstance string
	createReadyTimeout int
	createExpectHost string
	createExpectUser string
	createCmdFlag         string
	createJsonFlag        bool
	createEnvFlag         []string
	createCwdFlag         string
	createColsFlag        int
	createRowsFlag        int
	createTUIFlag         bool
	createIfNotExistsFlag bool
)

func init() {
	createCmd.Flags().BoolVar(&createReplaceStopped,"replace-stopped",false,"Archive and replace a stopped guarded session; never replace a running session")
	createCmd.Flags().StringVar(&createExpectedInstance,"expect-instance","","Require exact stopped session instance for replacement")
	createCmd.Flags().IntVar(&createReadyTimeout,"ready-timeout",0,"Initial guarded prompt deadline, seconds (default 120; range 1–900)")
	createCmd.Flags().BoolVar(&createGuarded, "guarded", false, "Create an unbound managed Bash session")
	createCmd.Flags().StringVar(&createExpectHost, "expect-host", "", "Exact initial remote hostname (guarded)")
	createCmd.Flags().StringVar(&createExpectUser, "expect-user", "", "Exact initial remote username (guarded)")
	createCmd.Flags().StringVar(&createCmdFlag, "cmd", "", "Command to run (default: $SHELL)")
	createCmd.Flags().BoolVar(&createJsonFlag, "json", false, "Output as JSON")
	createCmd.Flags().StringArrayVar(&createEnvFlag, "env", nil, "Set environment variable (KEY=VALUE), can be repeated")
	createCmd.Flags().StringVar(&createCwdFlag, "cwd", "", "Set working directory")
	createCmd.Flags().IntVar(&createColsFlag, "cols", 80, "Terminal columns")
	createCmd.Flags().IntVar(&createRowsFlag, "rows", 24, "Terminal rows")
	createCmd.Flags().BoolVar(&createTUIFlag, "tui", false, "Enable TUI mode (auto-truncate buffer on frame boundaries)")
	createCmd.Flags().BoolVar(&createIfNotExistsFlag, "if-not-exists", false, "Return existing session if already running instead of error")
}

func runCreate(cmd *cobra.Command, args []string) error {
	name := args[0]
	if createReplaceStopped && (!createGuarded || createIfNotExistsFlag) { return fmt.Errorf("--replace-stopped requires --guarded and forbids --if-not-exists") }
	if cmd.Flags().Changed("expect-instance") && (!createReplaceStopped || createExpectedInstance=="") { return fmt.Errorf("--expect-instance requires --replace-stopped and a nonempty value") }
	if cmd.Flags().Changed("ready-timeout") && (!createGuarded || createReadyTimeout<1 || createReadyTimeout>900) { return fmt.Errorf("--ready-timeout requires --guarded and 1–900 seconds") }

	client := daemon.NewClient()
	if err := client.EnsureDaemon(); err != nil {
		return fmt.Errorf("daemon: %w", err)
	}

	data, err := client.Create(name, daemon.CreateOptions{
		Guarded: createGuarded,
		ReplaceStopped:createReplaceStopped,
		ExpectedInstance:createExpectedInstance,
		ReadyTimeout: createReadyTimeout,
		ExpectHost: createExpectHost,
		ExpectUser: createExpectUser,
		Command:     createCmdFlag,
		Env:         createEnvFlag,
		Cwd:         createCwdFlag,
		Cols:        createColsFlag,
		Rows:        createRowsFlag,
		TUIMode:     createTUIFlag,
		IfNotExists: createIfNotExistsFlag,
	})
	if err != nil {
		return err
	}

	if createJsonFlag {
		out, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal output: %w", err)
		}
		fmt.Println(string(out))
	} else {
		fmt.Printf("Created session %q (pid: %.0f, cmd: %s)\n",
			data["name"], data["pid"], data["command"])
		if archive,ok:=data["archive_path"].(string); ok && archive!="" { fmt.Printf("Previous history archived: %s\n",archive) }
		if createGuarded { fmt.Printf("After external authentication, run: shelli context %s --wait-ready --bind\n", name) }
	}

	return nil
}
