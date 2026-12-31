package kvm

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/134ARG/xkvm/internal/diagnostics"
)

// Read newest entries first so a large stack trace cannot push the reason
// for the latest failure out of the bounded download. No journal is required.
func recentServiceLog() string {
	const maxBytes = 32 << 10
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", "--unit=xkvm.service", "--no-pager", "--output=short-iso", "--lines=300", "--reverse")
	cmd.WaitDelay = 250 * time.Millisecond
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Sprintf("Journal unavailable: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("Journal unavailable: %v", err)
	}
	defer context.AfterFunc(ctx, func() { _ = stdout.Close() })()
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	if len(data) > maxBytes {
		cancel()
		_ = cmd.Wait()
		return string(data[:maxBytes]) + "\n... (truncated)"
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return "Journal unavailable: timed out"
	}
	if readErr != nil {
		return fmt.Sprintf("Journal unavailable: %v", readErr)
	}
	if err != nil {
		return fmt.Sprintf("Journal unavailable: %v", err)
	}
	return string(data)
}

func rpcGetDiagnostics() (string, error) {
	var sb strings.Builder
	sb.WriteString("=== XKVM SERVICE LOG (newest first) ===\n")
	sb.WriteString(recentServiceLog())
	sb.WriteString("\n\n=== SYSTEM DIAGNOSTICS ===\n")
	diagnostics.Write(&sb, sessionDiagnostics())
	sb.WriteString("\n=== CONFIGURATION ===\n")
	if data, err := os.ReadFile(configPath); err == nil {
		sb.Write(data)
	} else {
		fmt.Fprintf(&sb, "Error reading config: %v\n", err)
	}
	return sb.String(), nil
}
