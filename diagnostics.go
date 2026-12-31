package kvm

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/134ARG/xkvm/internal/diagnostics"
	"github.com/134ARG/xkvm/internal/supervisor"
)

// ansiRegex matches ANSI escape sequences for stripping from log output
var ansiRegex = regexp.MustCompile(`[\x1b\x9b][[\]()#;?]*(?:(?:(?:[a-zA-Z\d]*(?:;[a-zA-Z\d]*)*)?\x07)|(?:(?:\d{1,4}(?:;\d{0,4})*)?[\dA-PRZcf-ntqry=><~]))`)

// cleanLogOutput strips ANSI codes and unescapes newlines/tabs for readable output
func cleanLogOutput(s string) string {
	s = ansiRegex.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\\n", "\n")
	s = strings.ReplaceAll(s, "\\t", "\t")
	return s
}

func rpcGetDiagnostics() (string, error) {
	var sb strings.Builder

	// Section 1: Application log (last.log) - last 500 lines
	sb.WriteString("=== APPLICATION LOG ===\n")
	if data, err := os.ReadFile(supervisor.AppLogPath); err == nil {
		content := cleanLogOutput(string(data))
		lines := strings.Split(content, "\n")
		if len(lines) > 500 {
			content = "... (truncated, showing last 500 lines)\n" + strings.Join(lines[len(lines)-500:], "\n")
		}
		sb.WriteString(content)
	} else {
		fmt.Fprintf(&sb, "Error reading log: %v\n", err)
	}
	sb.WriteString("\n\n")

	// Collect diagnostics to a buffer (not to last.log)
	var diagBuf strings.Builder
	diag := diagnostics.New(diagnostics.Options{
		Writer:         &diagBuf,
		GetSessionInfo: sessionDiagnostics,
	})
	diag.LogAll("download")

	// Section 2: System diagnostics
	sb.WriteString("=== SYSTEM DIAGNOSTICS ===\n")
	sb.WriteString(diagBuf.String())
	sb.WriteString("\n")

	// Section 3: Last crash log
	lastCrashPath := filepath.Join(supervisor.ErrorDumpDir, supervisor.ErrorDumpLastFile)
	sb.WriteString("=== LAST CRASH LOG ===\n")
	if data, err := os.ReadFile(lastCrashPath); err == nil {
		sb.WriteString(cleanLogOutput(string(data)))
	} else {
		fmt.Fprintf(&sb, "No crash log found: %v\n", err)
	}
	sb.WriteString("\n\n")

	// Section 4: Recent crash dumps (excluding last-crash.log)
	sb.WriteString("=== RECENT CRASH DUMPS ===\n")
	if entries, err := os.ReadDir(supervisor.ErrorDumpDir); err == nil {
		type fileInfo struct {
			name    string
			modTime time.Time
		}
		var crashFiles []fileInfo
		for _, entry := range entries {
			if entry.IsDir() || entry.Name() == supervisor.ErrorDumpLastFile {
				continue
			}
			// Match xkvm-*.log pattern
			if !strings.HasPrefix(entry.Name(), "xkvm-") || !strings.HasSuffix(entry.Name(), ".log") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			crashFiles = append(crashFiles, fileInfo{name: entry.Name(), modTime: info.ModTime()})
		}
		// Sort by modification time (newest first)
		sort.Slice(crashFiles, func(i, j int) bool {
			return crashFiles[i].modTime.After(crashFiles[j].modTime)
		})

		// Take 12 most recent crash dumps
		if len(crashFiles) > 12 {
			crashFiles = crashFiles[:12]
		}

		for i, cf := range crashFiles {
			fmt.Fprintf(&sb, "--- %s ---\n", cf.name)
			crashPath := filepath.Join(supervisor.ErrorDumpDir, cf.name)
			if data, err := os.ReadFile(crashPath); err == nil {
				content := cleanLogOutput(string(data))
				// First file is full, rest are last 50 lines
				if i > 0 {
					lines := strings.Split(content, "\n")
					if len(lines) > 100 {
						content = "... (truncated)\n" + strings.Join(lines[len(lines)-50:], "\n")
					}
				}
				sb.WriteString(content)
			} else {
				fmt.Fprintf(&sb, "Error reading: %v\n", err)
			}
			sb.WriteString("\n")
		}
		if len(crashFiles) == 0 {
			sb.WriteString("No crash dumps found\n")
		}
	} else {
		fmt.Fprintf(&sb, "Error reading crash directory: %v\n", err)
	}
	sb.WriteString("\n")

	// Section 5: Configuration
	sb.WriteString("=== CONFIGURATION ===\n")
	if data, err := os.ReadFile(configPath); err == nil {
		sb.WriteString(string(data))
	} else {
		fmt.Fprintf(&sb, "Error reading config: %v\n", err)
	}
	sb.WriteString("\n")

	return sb.String(), nil
}
