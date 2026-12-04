package provider

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ConfabulousDev/confab/pkg/types"
)

// claudeUUIDLength is the length of a Claude session UUID (with hyphens).
// Files in ~/.claude/projects with names not exactly this length are
// silently skipped — this is how session JSONLs are distinguished from
// agent sidechain files and stray non-transcript content.
const claudeUUIDLength = 36

var htmlTagRegex = regexp.MustCompile(`<[^>]*>`)

// ScanSessions walks ~/.claude/projects/ and returns all user sessions
// sorted oldest first. Permission errors per path are reported to stderr
// and don't fail the scan.
func (p ClaudeCode) ScanSessions() ([]SessionInfo, error) {
	projectsDir, err := p.ProjectsDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get projects directory: %w", err)
	}

	var sessions []SessionInfo
	for _, f := range walkSessionFiles(projectsDir, "scan", claudeSessionID) {
		info, err := f.d.Info()
		if err != nil {
			continue
		}
		relPath, _ := filepath.Rel(projectsDir, filepath.Dir(f.path))
		meta := headMetadata(f.path, extractClaudeMetadata)
		sessions = append(sessions, SessionInfo{
			SessionID:        f.id,
			TranscriptPath:   f.path,
			ProjectPath:      relPath,
			ModTime:          info.ModTime(),
			SizeBytes:        info.Size(),
			Summary:          meta.Summary,
			FirstUserMessage: meta.FirstUserMessage,
		})
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].ModTime.Before(sessions[j].ModTime)
	})

	return sessions, nil
}

// FindSessionByID resolves a full or partial Claude session ID to its
// full ID and transcript path, matching on filenames only. Walk-up is
// identity for Claude (no thread tree). Returns an error on no-match or
// ambiguous prefix.
func (p ClaudeCode) FindSessionByID(partialID string) (string, string, error) {
	projectsDir, err := p.ProjectsDir()
	if err != nil {
		return "", "", err
	}
	return findSessionFile(projectsDir, partialID, claudeSessionID)
}

// claudeSessionID reports whether path is a Claude session transcript and,
// if so, its session ID: a *.jsonl file, not an agent-* sidechain, whose
// stem is a full UUID.
func claudeSessionID(path string, d os.DirEntry) (string, bool) {
	name := d.Name()
	if d.IsDir() || !strings.HasSuffix(path, ".jsonl") || strings.HasPrefix(name, "agent-") {
		return "", false
	}
	sessionID := strings.TrimSuffix(name, ".jsonl")
	if len(sessionID) != claudeUUIDLength {
		return "", false
	}
	return sessionID, true
}

// ExtractMetadata parses summary, first user message, and summary links
// from in-memory Claude transcript lines. Lines beyond
// maxLinesForExtraction are ignored.
//
// For summaries:
//   - Entries with a leafUuid go to SummaryLinks (links to previous sessions).
//   - Entries without leafUuid become the local Summary (last one wins).
//
// For user messages: the first one encountered sets FirstUserMessage.
func (p ClaudeCode) ExtractMetadata(lines []string) SessionMetadata {
	if len(lines) > maxLinesForExtraction {
		lines = lines[:maxLinesForExtraction]
	}
	return extractClaudeMetadata(lines)
}

// extractClaudeMetadata is the in-memory extraction primitive shared by
// ExtractMetadata (chunk-time) and ScanSessions (scan-time, via
// headMetadata).
func extractClaudeMetadata(lines []string) SessionMetadata {
	var result SessionMetadata

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}

		var entry map[string]interface{}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}

		msgType, _ := entry["type"].(string)

		if result.FirstUserMessage == "" && msgType == "user" {
			if text := extractTextFromMessage(entry); text != "" {
				result.FirstUserMessage = TruncateUTF8(sanitizeText(text), types.MaxMetadataFieldLength/2)
			}
		}

		if msgType == "summary" {
			summary, _ := entry["summary"].(string)
			leafUUID, _ := entry["leafUuid"].(string)

			if summary != "" {
				if leafUUID != "" {
					result.SummaryLinks = append(result.SummaryLinks, SummaryLink{
						Summary:  sanitizeText(summary),
						LeafUUID: leafUUID,
					})
				} else {
					result.Summary = sanitizeText(summary)
				}
			}
		}
	}

	return result
}

// extractTextFromMessage extracts the first text content from a message
// entry. Handles both string content and array content (multimodal
// messages with images + text).
func extractTextFromMessage(entry map[string]interface{}) string {
	message, ok := entry["message"].(map[string]interface{})
	if !ok {
		return ""
	}

	content := message["content"]
	if content == nil {
		return ""
	}

	if str, ok := content.(string); ok {
		return str
	}

	if arr, ok := content.([]interface{}); ok {
		for _, block := range arr {
			if blockMap, ok := block.(map[string]interface{}); ok {
				if blockType, _ := blockMap["type"].(string); blockType == "text" {
					if text, ok := blockMap["text"].(string); ok && text != "" {
						return text
					}
				}
			}
		}
	}

	return ""
}

// sanitizeText removes HTML tags, decodes HTML entities, and normalizes whitespace.
func sanitizeText(input string) string {
	cleaned := htmlTagRegex.ReplaceAllString(input, "")
	decoded := html.UnescapeString(cleaned)
	decoded = strings.Join(strings.Fields(decoded), " ")
	return strings.TrimSpace(decoded)
}
