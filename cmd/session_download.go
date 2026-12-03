// ABOUTME: CLI command to download raw JSONL transcript files from the backend.
// ABOUTME: Streams main transcript to stdout by default, or downloads all files to a directory with --output-dir.
package cmd

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"

	confabhttp "github.com/ConfabulousDev/confab/pkg/http"
	"github.com/spf13/cobra"
)

var sessionDownloadOutputDir string

var sessionDownloadCmd = &cobra.Command{
	Use:   "download <id>",
	Short: "Download raw JSONL transcript files",
	Long: `Download raw JSONL transcript files from the backend.

By default, streams the main transcript file to stdout.
With --output-dir, downloads all files (transcript + agent) to a directory.

Examples:
  # Stream main transcript to stdout
  confab session download abc123-uuid-here

  # Download all files to a directory
  confab session download --output-dir ./transcripts abc123-uuid-here

  # Pipe to jq for analysis
  confab session download abc123-uuid-here | jq '.type'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Flag/arg errors happen before RunE and still show usage. A runtime
		// failure is printed once by run, without the usage dump (kata 3gjw).
		cmd.SilenceUsage = true
		defer NotifyIfUpdateAvailable()
		return runSessionDownload(args[0], sessionDownloadOutputDir)
	},
}

func init() {
	sessionDownloadCmd.Flags().StringVar(&sessionDownloadOutputDir, "output-dir", "", "Download all files (transcript + agents) to this directory")
	sessionCmd.AddCommand(sessionDownloadCmd)
}

// sessionFile represents a file in the session files list response.
type sessionFile struct {
	FileName       string    `json:"file_name"`
	FileType       string    `json:"file_type"`
	LastSyncedLine int       `json:"last_synced_line"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// sessionFilesResponse is the response from the session files list endpoint.
type sessionFilesResponse struct {
	Files []sessionFile `json:"files"`
}

// buildSessionFilesPath constructs the API path for the session files list endpoint.
func buildSessionFilesPath(id string) string {
	return "/api/v1/sessions/" + url.PathEscape(id) + "/files"
}

// buildSessionFileDownloadPath constructs the API path for downloading a single file.
func buildSessionFileDownloadPath(id string, fileName string) string {
	params := url.Values{}
	params.Set("file_name", fileName)
	return "/api/v1/sessions/" + url.PathEscape(id) + "/files/download?" + params.Encode()
}

func runSessionDownload(id string, outputDir string) error {
	client, err := clientForFlags(sessionProviderName, sessionConfigDir)
	if err != nil {
		return err
	}

	// Fetch file list
	var filesResp sessionFilesResponse
	if err := client.Get(buildSessionFilesPath(id), &filesResp); err != nil {
		return translateSessionErr(err, "list session files")
	}

	if len(filesResp.Files) == 0 {
		return fmt.Errorf("no files found for session")
	}

	if outputDir != "" {
		return downloadAllFiles(client, id, outputDir, filesResp.Files)
	}
	return downloadMainTranscript(client, id, filesResp.Files)
}

// downloadMainTranscript finds the main transcript file and streams it to stdout.
func downloadMainTranscript(client *confabhttp.Client, id string, files []sessionFile) error {
	// Find first transcript file
	var transcriptFile *sessionFile
	for i := range files {
		if files[i].FileType == "transcript" {
			transcriptFile = &files[i]
			break
		}
	}
	if transcriptFile == nil {
		return fmt.Errorf("no transcript file found for session")
	}

	urlPath := buildSessionFileDownloadPath(id, transcriptFile.FileName)
	return client.GetRawToWriter(urlPath, os.Stdout)
}

// downloadAllFiles downloads every file to the output directory, keeping the
// backend's relative subpath (e.g. opencode/<id>/messages.jsonl) so files
// that share a basename don't overwrite each other. Writes go through an
// os.Root, so no name or pre-existing symlink can reach outside outputDir.
func downloadAllFiles(client *confabhttp.Client, id string, outputDir string, files []sessionFile) error {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return fmt.Errorf("failed to open output directory: %w", err)
	}
	defer root.Close()

	var failedFiles []string
	for _, f := range files {
		rel, ok := localFileName(f.FileName)
		if !ok {
			failedFiles = append(failedFiles, f.FileName)
			continue
		}
		if err := downloadFileTo(client, root, buildSessionFileDownloadPath(id, f.FileName), rel); err != nil {
			failedFiles = append(failedFiles, f.FileName)
			continue
		}
		fmt.Fprintf(os.Stderr, "%s (%s)\n", filepath.Join(outputDir, rel), f.FileType)
	}

	if len(failedFiles) > 0 {
		return fmt.Errorf("failed to download: %q", failedFiles)
	}

	fmt.Fprintf(os.Stderr, "Downloaded %d files to %s\n", len(files), outputDir)
	return nil
}

// localFileName maps a backend file name (slash-separated, chosen by the
// uploader, so untrusted) to a relative local path. It rejects names that
// are absolute, escape the directory, or are not in clean form ("./x",
// "a//b", "a/../b"), so two backend names never map to one local path.
func localFileName(name string) (string, bool) {
	if path.Clean(name) != name {
		return "", false
	}
	rel := filepath.FromSlash(name)
	return rel, filepath.IsLocal(rel)
}

// downloadFileTo streams one file to rel under root, creating parent
// directories. On failure it removes the file so no partial download is
// left behind.
func downloadFileTo(client *confabhttp.Client, root *os.Root, urlPath, rel string) error {
	if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
		return err
	}
	out, err := root.Create(rel)
	if err != nil {
		return err
	}
	err = client.GetRawToWriter(urlPath, out)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		root.Remove(rel)
	}
	return err
}
