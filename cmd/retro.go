// ABOUTME: CLI command for fetching session transcripts for the /retro skill.
// ABOUTME: Fetches the condensed transcript and writes response.json (metadata) + transcript.xml; never prints data to stdout.
package cmd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	confabhttp "github.com/ConfabulousDev/confab/pkg/http"
	"github.com/ConfabulousDev/confab/pkg/provider"
	"github.com/spf13/cobra"
)

var (
	retroOutputDir    string
	retroProviderName string
	retroConfigDir    string
)

var retroCmd = &cobra.Command{
	Use:   "retro <id>",
	Short: "Fetch a session transcript for retrospective",
	Long: `Fetch a condensed session transcript from the backend for review.

This command is typically invoked by the /retro skill, not directly by users.
It writes two files and prints their paths on stderr; nothing is printed on
stdout:
  <dir>/response.json    — the session metadata
  <dir>/transcript.xml   — the condensed transcript XML

<dir> is a new temporary directory unless --output-dir is given.

The condensed transcript has the user and assistant messages in full,
including thinking, but tools only by name and result status. For tool inputs
and outputs, use 'confab session download'.

Examples:
  confab retro abc123-uuid-here
  confab retro --output-dir ./retro abc123-uuid-here`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Flag/arg errors happen before RunE and still show usage. A runtime
		// failure is printed once by run, without the usage dump (kata 3gjw).
		cmd.SilenceUsage = true
		defer NotifyIfUpdateAvailable()
		return runRetro(args[0], retroOutputDir)
	},
}

func init() {
	retroCmd.Flags().StringVar(&retroOutputDir, "output-dir", "", "Write the files to this directory (default: a new temporary directory)")
	retroCmd.Flags().StringVar(&retroProviderName, "provider", "", "Target the backend bound to this provider ("+provider.NamesHelp()+"); default: top-level backend")
	retroCmd.Flags().StringVar(&retroConfigDir, "config-dir", "", "Target the backend bound to this provider's config dir (requires --provider)")
	rootCmd.AddCommand(retroCmd)
}

// condensedTranscriptResponse is the condensed-transcript endpoint's body.
// Metadata stays raw so response.json carries every field the backend sends.
type condensedTranscriptResponse struct {
	Metadata   json.RawMessage `json:"metadata"`
	Transcript string          `json:"transcript"`
}

// runRetro fetches session id's condensed transcript and writes it to
// outputDir, or to a new temporary directory when outputDir is empty. The data
// never goes to stdout: the transcript can be large, and the /retro skill
// reads the files piecemeal instead of taking it all into its context.
func runRetro(id, outputDir string) error {
	client, err := clientForFlags(retroProviderName, retroConfigDir)
	if err != nil {
		return err
	}

	// Fetch before creating any directory, so a failed fetch leaves nothing behind.
	resp, err := fetchCondensedTranscript(client, id)
	if err != nil {
		return err
	}

	if outputDir == "" {
		dir, err := os.MkdirTemp("", "confab-retro-*")
		if err != nil {
			return fmt.Errorf("failed to create output directory: %w", err)
		}
		if err := writeRetroFiles(dir, resp); err != nil {
			_ = os.RemoveAll(dir)
			return err
		}
		return nil
	}

	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}
	return writeRetroFiles(outputDir, resp)
}

// condensedTranscriptPath is the API path of session id's condensed transcript.
func condensedTranscriptPath(id string) string {
	return "/api/v1/sessions/" + url.PathEscape(id) + "/condensed-transcript"
}

// fetchCondensedTranscript fetches session id's full condensed transcript.
func fetchCondensedTranscript(client *confabhttp.Client, id string) (condensedTranscriptResponse, error) {
	var resp condensedTranscriptResponse
	if err := client.Get(condensedTranscriptPath(id), &resp); err != nil {
		return condensedTranscriptResponse{}, translateSessionErr(err, "fetch session")
	}
	return resp, nil
}

// writeRetroFiles writes response.json (the metadata only; the transcript is
// not duplicated there) and transcript.xml to the existing dir outputDir, and
// reports both paths on stderr.
func writeRetroFiles(outputDir string, resp condensedTranscriptResponse) error {
	metadata, err := json.MarshalIndent(struct {
		Metadata json.RawMessage `json:"metadata"`
	}{resp.Metadata}, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to format metadata: %w", err)
	}

	jsonPath := filepath.Join(outputDir, "response.json")
	if err := os.WriteFile(jsonPath, append(metadata, '\n'), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", jsonPath, err)
	}

	xmlPath := filepath.Join(outputDir, "transcript.xml")
	if err := os.WriteFile(xmlPath, []byte(resp.Transcript), 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", xmlPath, err)
	}

	fmt.Fprintf(os.Stderr, "Wrote %s\n", jsonPath)
	fmt.Fprintf(os.Stderr, "Wrote %s\n", xmlPath)
	return nil
}
