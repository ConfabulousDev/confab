package cmd

import (
	"fmt"
	"io"
	"os"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "confab",
	Short: "Archive and query your AI coding sessions",
	Long: `Confabulous Code automatically captures session transcripts and agent
sidechains from Claude Code, Codex, OpenCode, and Cursor, and uploads them to
the backend for retrieval, search, and analytics.`,
	// run prints every error exactly once; cobra printing it too doubled each
	// message (kata 408z). Silencing at the root covers all subcommands. Usage
	// is unaffected: flag/arg errors still show it unless a command sets
	// SilenceUsage.
	SilenceErrors: true,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Initialize logger for all commands (except --help which doesn't run this)
		logger.Init()
		applyLogLevel()
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		// Close logger after all commands
		logger.Close()
	},
}

// applyLogLevel reads log_level from the upload config and applies it to the
// logger. It does nothing if the config can't be read, and logs a warning and
// keeps the default level if log_level is unrecognized.
func applyLogLevel() {
	cfg, err := config.GetUploadConfig()
	if err != nil {
		return
	}
	level, err := config.ParseLogLevel(cfg.LogLevel)
	if err != nil {
		logger.Warn("Invalid log_level in config: %v", err)
		return
	}
	logger.Get().SetLevel(level)
}

func Execute() {
	if code := run(os.Args[1:], os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// run executes the root command with args and returns the process exit code.
// It is the single place a command's error is printed, as one "Error: " line.
func run(args []string, stderr io.Writer) int {
	rootCmd.SetArgs(args)
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}
