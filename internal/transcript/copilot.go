package transcript

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// copilotEvent is the part of one Copilot CLI session event that names a
// model. tool.execution_start and tool.execution_complete carry the tool
// call ID and the model that requested it; assistant.message carries the
// model of each response.
type copilotEvent struct {
	Type string `json:"type"`
	Data struct {
		ToolCallID string `json:"toolCallId"`
		Model      string `json:"model"`
	} `json:"data"`
}

// copilotModelEvents are the session events whose model is the concrete
// model that ran, never a selector such as auto.
var copilotModelEvents = map[string]bool{
	"tool.execution_start":    true,
	"tool.execution_complete": true,
	"assistant.message":       true,
}

// CopilotHome returns the Copilot CLI state directory: COPILOT_HOME when it
// is an absolute path, otherwise .copilot under the user's home directory.
func CopilotHome() (string, error) {
	if value := os.Getenv("COPILOT_HOME"); filepath.IsAbs(value) {
		return value, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".copilot"), nil
}

// CopilotSessionLog returns the events log Copilot CLI keeps for one
// session under copilotHome. The session ID must be one path element.
func CopilotSessionLog(copilotHome, sessionID string) (string, error) {
	if !filepath.IsAbs(copilotHome) {
		return "", fmt.Errorf("copilot home %q is not absolute", copilotHome)
	}
	if sessionID == "" || sessionID == "." || sessionID == ".." ||
		filepath.Base(sessionID) != sessionID || filepath.IsAbs(sessionID) {
		return "", fmt.Errorf("copilot session ID %q is not a single path element", sessionID)
	}
	return filepath.Join(copilotHome, "session-state", sessionID, "events.jsonl"), nil
}

// ResolveCopilotModel returns the model that made one Copilot CLI tool call.
// Copilot records the tool call, with its model, before it runs the tool's
// hooks, so the matching tool.execution_start names the model. Without a
// match it returns the newest model the session recorded. An empty result
// with a nil error means the log names no model.
func ResolveCopilotModel(eventsPath, toolCallID string) (string, error) {
	if !filepath.IsAbs(eventsPath) {
		return "", fmt.Errorf("copilot session log %q is not absolute", eventsPath)
	}
	file, info, err := openVerifiedSessionFile(eventsPath)
	if err != nil {
		return "", fmt.Errorf("open copilot session log %s: %w", eventsPath, err)
	}
	defer file.Close()
	var reader io.Reader = io.LimitReader(file, maxTranscriptBytes+1)
	if size := info.Size(); size > tailWindowBytes {
		if _, err := file.Seek(size-tailWindowBytes, io.SeekStart); err != nil {
			return "", fmt.Errorf("seek copilot session log %s: %w", eventsPath, err)
		}
		reader = io.LimitReader(file, tailWindowBytes)
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	var matched, latest string
	for scanner.Scan() {
		var event copilotEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		if !copilotModelEvents[event.Type] || event.Data.Model == "" {
			continue
		}
		latest = event.Data.Model
		if toolCallID != "" && event.Data.ToolCallID == toolCallID {
			matched = event.Data.Model
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan copilot session log %s: %w", eventsPath, err)
	}
	if matched != "" {
		return matched, nil
	}
	return latest, nil
}
