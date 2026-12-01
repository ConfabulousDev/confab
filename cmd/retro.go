// ABOUTME: CLI command for fetching session transcripts for the /retro skill.
// ABOUTME: Fetches condensed transcript from backend; prints it to stdout, or with --output-dir writes JSON + transcript XML to files instead.
package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

var (
	retroMaxChars     int
	retroOutputDir    string
	retroProviderName string
	retroConfigDir    string
)

var retroCmd = &cobra.Command{
	Use:   "retro <id>",
	Short: "Fetch a session transcript for retrospective",
	Long: `Fetch a condensed session transcript from the backend for review.

This command is typically invoked by the /retro skill, not directly by users.
By default it outputs the full JSON response (metadata + transcript) to stdout.

With --output-dir, it writes two files instead and prints nothing to stdout
(the written paths are reported on stderr):
  <dir>/response.json    — full JSON response (metadata + transcript)
  <dir>/transcript.xml   — just the condensed transcript XML

Examples:
  confab retro abc123-uuid-here
  confab retro --output-dir /tmp/retro abc123-uuid-here`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Flag/arg errors happen before RunE and still show usage. A runtime
		// failure is printed once by run, without the usage dump (kata 3gjw).
		cmd.SilenceUsage = true
		defer NotifyIfUpdateAvailable()
		return runRetro(args[0], retroMaxChars, retroOutputDir)
	},
}

func init() {
	retroCmd.Flags().IntVar(&retroMaxChars, "max-chars", 0, "Truncate transcript to last N characters")
	retroCmd.Flags().StringVar(&retroOutputDir, "output-dir", "", "Write response.json and transcript.xml to this directory instead of stdout")
	retroCmd.Flags().StringVar(&retroProviderName, "provider", "", "Target the backend bound to this provider (default: top-level backend)")
	retroCmd.Flags().StringVar(&retroConfigDir, "config-dir", "", "Target the backend bound to this provider's config dir (requires --provider)")
	rootCmd.AddCommand(retroCmd)
}

func runRetro(id string, maxChars int, outputDir string) error {
	client, err := clientForFlags(retroProviderName, retroConfigDir)
	if err != nil {
		return err
	}

	raw, pretty, err := fetchCondensedTranscript(client, id, maxChars)
	if err != nil {
		return err
	}

	// With --output-dir the response goes to files only. Echoing it to stdout
	// as well would put the whole transcript into the /retro skill's Bash tool
	// output, defeating the point of reading the files piecemeal.
	if outputDir != "" {
		return writeRetroFiles(outputDir, pretty.Bytes(), raw)
	}

	fmt.Println(pretty.String())
	return nil
}

// writeRetroFiles writes response.json and transcript.xml to outputDir.
func writeRetroFiles(outputDir string, prettyJSON []byte, raw json.RawMessage) error {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	jsonPath := filepath.Join(outputDir, "response.json")
	if err := os.WriteFile(jsonPath, prettyJSON, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", jsonPath, err)
	}

	var parsed struct {
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("failed to parse transcript from response: %w", err)
	}

	xmlPath := filepath.Join(outputDir, "transcript.xml")
	if err := os.WriteFile(xmlPath, []byte(parsed.Transcript), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", xmlPath, err)
	}

	fmt.Fprintf(os.Stderr, "Wrote %s\n", jsonPath)
	fmt.Fprintf(os.Stderr, "Wrote %s\n", xmlPath)
	return nil
}
