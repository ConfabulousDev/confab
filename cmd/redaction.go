package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ConfabulousDev/confab/pkg/config"
	"github.com/ConfabulousDev/confab/pkg/logger"
	"github.com/ConfabulousDev/confab/pkg/redactor"
	"github.com/spf13/cobra"
)

var redactionTestCmd = &cobra.Command{
	Use:   "redaction-test <file>",
	Short: "Test redaction rules against a JSONL file",
	Long: `Test your redaction configuration against a JSONL file.

This command reads the specified JSONL file, applies the redaction rules
from ~/.confab/config.json, and outputs the redacted content to stdout.

Use this to verify your custom redaction patterns are working correctly
before they're applied to real uploads.

Example:
  confab redaction-test transcript.jsonl
  confab redaction-test transcript.jsonl > redacted.jsonl`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		filePath := args[0]
		logger.Info("Running redaction-test command on %s", filePath)

		// Load config
		cfg, err := config.GetUploadConfig()
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}

		// Check if redaction is configured
		if cfg.Redaction == nil {
			return fmt.Errorf("redaction is not configured in ~/.confab/config.json")
		}

		// Create redactor (works even if disabled, for testing purposes)
		r, err := redactor.NewFromConfig(cfg.Redaction)
		if err != nil {
			return fmt.Errorf("failed to create redactor: %w", err)
		}
		if r == nil {
			return fmt.Errorf("no redaction patterns configured")
		}

		f, err := os.Open(filePath)
		if err != nil {
			return fmt.Errorf("failed to read file: %w", err)
		}
		defer f.Close()

		if err := redactJSONLStream(r, f, cmd.OutOrStdout()); err != nil {
			return fmt.Errorf("failed to redact file: %w", err)
		}
		return nil
	},
}

// redactJSONLStream copies in to out one line at a time, passing each line
// through r.RedactJSONLine. Lines have no length cap, and each keeps its own
// ending ("\n", "\r\n", or none on a final unterminated line).
func redactJSONLStream(r *redactor.Redactor, in io.Reader, out io.Writer) error {
	br := bufio.NewReader(in)
	bw := bufio.NewWriter(out)
	for {
		line, readErr := br.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if line != "" {
			body, ending := splitLineEnding(line)
			if _, err := bw.WriteString(r.RedactJSONLine(body) + ending); err != nil {
				return err
			}
		}
		if readErr != nil { // io.EOF
			return bw.Flush()
		}
	}
}

// splitLineEnding splits line into its content and its "\r\n", "\n" or empty
// ending.
func splitLineEnding(line string) (body, ending string) {
	if body, ok := strings.CutSuffix(line, "\r\n"); ok {
		return body, "\r\n"
	}
	if body, ok := strings.CutSuffix(line, "\n"); ok {
		return body, "\n"
	}
	return line, ""
}

func init() {
	rootCmd.AddCommand(redactionTestCmd)
}
