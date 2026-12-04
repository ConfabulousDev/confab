package hookconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// makeHook creates a hook map with type and command
func makeHook(hookType, command string) map[string]any {
	return map[string]any{
		"type":    hookType,
		"command": command,
	}
}

// makeMatcher creates a matcher with the given matcher string and hooks
func makeMatcher(matcher string, hooks ...map[string]any) map[string]any {
	hooksList := make([]any, len(hooks))
	for i, h := range hooks {
		hooksList[i] = h
	}
	return map[string]any{
		"matcher": matcher,
		"hooks":   hooksList,
	}
}

// setTestHook sets a hook for an event in the settings using raw map manipulation.
// Panics on error since this is a test helper that should never fail in normal conditions.
func setTestHook(settings *claudeSettings, eventName string, matchers ...map[string]any) {
	matchersList := make([]any, len(matchers))
	for i, m := range matchers {
		matchersList[i] = m
	}
	if err := settings.SetEventHooks(eventName, matchersList); err != nil {
		panic("setTestHook: " + err.Error())
	}
}

// A missing settings.json reads as empty settings, not an error, and the
// read creates nothing.
func TestReadClaudeSettingsMissingFileIsEmpty(t *testing.T) {
	path := tempSettingsPath(t)
	settings := readSettingsAt(t, path)
	if hooks := settings.GetEventHooks("SessionStart"); hooks != nil {
		t.Errorf("missing file must read as empty settings, got SessionStart hooks %v", hooks)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("reading a missing settings.json must not create it (stat err = %v)", err)
	}
}

// A settings.json that exists but cannot be read is an error, never
// mistaken for an empty file (which a later write would then clobber).
func TestReadClaudeSettingsUnreadableFileIsError(t *testing.T) {
	dir := t.TempDir()
	// A directory at the settings path cannot be read as a file.
	path := filepath.Join(dir, "settings.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := readClaudeSettings(path); err == nil {
		t.Fatal("readClaudeSettings on an unreadable path returned nil error")
	}
}

func TestAtomicUpdateClaudeSettings_Success(t *testing.T) {
	path := tempSettingsPath(t)

	err := atomicUpdateClaudeSettings(path, func(settings *claudeSettings) error {
		setTestHook(settings, "TestHook",
			makeMatcher("*", makeHook("command", "test")),
		)
		return nil
	})
	if err != nil {
		t.Fatalf("atomicUpdateClaudeSettings failed: %v", err)
	}

	eventHooks := readSettingsAt(t, path).GetEventHooks("TestHook")
	if len(eventHooks) != 1 {
		t.Errorf("Expected 1 TestHook matcher, got %d", len(eventHooks))
	}
}

func TestAtomicUpdateClaudeSettings_SequentialUpdatesPreserveEachOther(t *testing.T) {
	path := tempSettingsPath(t)

	// Sequential updates must each preserve the previous data (true
	// concurrent updates with optimistic locking can legitimately fail after
	// max retries).
	const numUpdates = 5
	for i := 0; i < numUpdates; i++ {
		hookName := "Hook" + string(rune('A'+i))
		err := atomicUpdateClaudeSettings(path, func(settings *claudeSettings) error {
			setTestHook(settings, hookName,
				makeMatcher("*", makeHook("command", hookName)),
			)
			return nil
		})
		if err != nil {
			t.Errorf("Update for %s failed: %v", hookName, err)
		}
	}

	hooksMap, _ := readSettingsAt(t, path).GetHooksMap()
	if len(hooksMap) != numUpdates {
		t.Errorf("Expected %d hooks, got %d. Hooks present: %v", numUpdates, len(hooksMap), getHookNames(hooksMap))
	}
}

// Helper to get hook names for debugging
func getHookNames(hooksMap map[string]any) []string {
	var names []string
	for name := range hooksMap {
		names = append(names, name)
	}
	return names
}

func TestAtomicUpdateClaudeSettings_UpdateFunctionError(t *testing.T) {
	path := tempSettingsPath(t)

	testErr := "test error"
	err := atomicUpdateClaudeSettings(path, func(settings *claudeSettings) error {
		return &customError{msg: testErr}
	})
	if err == nil {
		t.Fatal("Expected error, got nil")
	}
	if err.Error() != "update function failed: "+testErr {
		t.Errorf("Expected error message to contain %q, got %q", testErr, err.Error())
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("a failed update must not create settings.json (stat err = %v)", statErr)
	}
}

func TestAtomicUpdateClaudeSettings_Retry(t *testing.T) {
	path := tempSettingsPath(t)

	err := atomicUpdateClaudeSettings(path, func(settings *claudeSettings) error {
		setTestHook(settings, "Initial",
			makeMatcher("*", makeHook("command", "initial")),
		)
		return nil
	})
	if err != nil {
		t.Fatalf("Failed to create initial settings: %v", err)
	}

	// Simulate a concurrent modification that gets retried
	attemptCount := 0
	err = atomicUpdateClaudeSettings(path, func(settings *claudeSettings) error {
		attemptCount++

		// On first attempt, modify the file externally to trigger retry
		if attemptCount == 1 {
			// Sleep briefly to ensure we're past the mtime read
			time.Sleep(5 * time.Millisecond)

			err := atomicUpdateClaudeSettings(path, func(s *claudeSettings) error {
				setTestHook(s, "External",
					makeMatcher("*", makeHook("command", "external")),
				)
				return nil
			})
			if err != nil {
				t.Logf("External update failed: %v", err)
			}
		}

		setTestHook(settings, "Test",
			makeMatcher("*", makeHook("command", "test")),
		)
		return nil
	})
	if err != nil {
		t.Fatalf("atomicUpdateClaudeSettings failed: %v", err)
	}

	if attemptCount < 2 {
		t.Errorf("Expected at least 2 attempts (with retry), got %d", attemptCount)
	}

	hooksMap, _ := readSettingsAt(t, path).GetHooksMap()
	if _, ok := hooksMap["Test"]; !ok {
		t.Error("Test hook not found after retry")
	}
	if _, ok := hooksMap["External"]; !ok {
		t.Error("External hook not found")
	}
}

// customError is a helper for testing error propagation
type customError struct {
	msg string
}

func (e *customError) Error() string {
	return e.msg
}

func TestAtomicUpdateClaudeSettings_PreservesUnknownFields(t *testing.T) {
	// This test ensures we don't lose data when updating settings.
	// Previously, the code only preserved the "hooks" field and dropped
	// everything else - this was a critical data loss bug.
	settingsPath := tempSettingsPath(t)

	initialSettings := `{
  "hooks": {
    "PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "echo pre"}]}]
  },
  "permissions": {
    "allow": ["Read", "Write"],
    "deny": ["Bash"]
  },
  "apiKeys": {
    "anthropic": "sk-test-key"
  },
  "customField": "custom-value",
  "nestedObject": {
    "level1": {
      "level2": "deep-value"
    }
  },
  "arrayField": ["item1", "item2", "item3"]
}`
	if err := os.WriteFile(settingsPath, []byte(initialSettings), 0644); err != nil {
		t.Fatalf("Failed to write initial settings: %v", err)
	}

	err := atomicUpdateClaudeSettings(settingsPath, func(settings *claudeSettings) error {
		setTestHook(settings, "SessionStart",
			makeMatcher("*", makeHook("command", "confab sync start")),
		)
		return nil
	})
	if err != nil {
		t.Fatalf("atomicUpdateClaudeSettings failed: %v", err)
	}

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("Failed to read settings file: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Failed to unmarshal settings: %v", err)
	}

	hooks, ok := raw["hooks"].(map[string]any)
	if !ok {
		t.Fatal("hooks field missing or wrong type")
	}
	if _, ok := hooks["SessionStart"]; !ok {
		t.Error("SessionStart hook was not added")
	}
	if _, ok := hooks["PreToolUse"]; !ok {
		t.Error("PreToolUse hook was lost")
	}

	if _, ok := raw["permissions"]; !ok {
		t.Error("permissions field was lost - DATA LOSS BUG!")
	}
	if _, ok := raw["apiKeys"]; !ok {
		t.Error("apiKeys field was lost - DATA LOSS BUG!")
	}
	if raw["customField"] != "custom-value" {
		t.Errorf("customField was lost or changed - DATA LOSS BUG! got: %v", raw["customField"])
	}
	if _, ok := raw["arrayField"]; !ok {
		t.Error("arrayField was lost - DATA LOSS BUG!")
	}

	nested, ok := raw["nestedObject"].(map[string]any)
	if !ok {
		t.Fatal("nestedObject field was lost or has the wrong type - DATA LOSS BUG!")
	}
	level1, ok := nested["level1"].(map[string]any)
	if !ok {
		t.Fatal("nestedObject.level1 wrong type")
	}
	if level1["level2"] != "deep-value" {
		t.Errorf("nestedObject.level1.level2 was lost or changed, got: %v", level1["level2"])
	}

	arr, ok := raw["arrayField"].([]any)
	if !ok {
		t.Fatal("arrayField wrong type")
	}
	if len(arr) != 3 {
		t.Errorf("arrayField length changed, expected 3, got %d", len(arr))
	}
}

func TestGetEventHooks_MalformedSettings(t *testing.T) {
	t.Run("hooks is not a map", func(t *testing.T) {
		settings := &claudeSettings{raw: map[string]any{"hooks": "not a map"}}
		if result := settings.GetEventHooks("SessionStart"); result != nil {
			t.Errorf("Expected nil for malformed hooks, got %v", result)
		}
	})

	t.Run("event hooks is not an array", func(t *testing.T) {
		settings := &claudeSettings{raw: map[string]any{
			"hooks": map[string]any{"SessionStart": "not an array"},
		}}
		if result := settings.GetEventHooks("SessionStart"); result != nil {
			t.Errorf("Expected nil for malformed event hooks, got %v", result)
		}
	})

	t.Run("hooks does not exist", func(t *testing.T) {
		settings := &claudeSettings{raw: map[string]any{}}
		if result := settings.GetEventHooks("SessionStart"); result != nil {
			t.Errorf("Expected nil for missing hooks, got %v", result)
		}
	})

	t.Run("event does not exist", func(t *testing.T) {
		settings := &claudeSettings{raw: map[string]any{"hooks": map[string]any{}}}
		if result := settings.GetEventHooks("SessionStart"); result != nil {
			t.Errorf("Expected nil for missing event, got %v", result)
		}
	})
}
