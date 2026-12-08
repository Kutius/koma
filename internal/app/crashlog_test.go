package app

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestDiagnosticLogsAndRotation(t *testing.T) {
	a := New()
	dir := t.TempDir()
	a.SetLogDir(dir)
	t.Cleanup(func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	})

	if a.HasCrashLog() {
		t.Fatalf("expected HasCrashLog=false before any crash output")
	}

	if err := a.InitDiagnosticLogs(); err != nil {
		t.Fatalf("InitDiagnosticLogs failed: %v", err)
	}
	if a.HasCrashLog() {
		t.Fatalf("expected empty crash.log created by InitDiagnosticLogs not to report HasCrashLog=true")
	}

	a.LogEvent("overlay", "open mode=%d displays=%d", 0, 2)
	data, err := os.ReadFile(a.DiagLogPath())
	if err != nil {
		t.Fatalf("read koma.log: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "[startup]") || !strings.Contains(text, "[overlay] open mode=0 displays=2") {
		t.Fatalf("unexpected koma.log contents: %q", text)
	}

	// Simulate non-empty crash log and verify detection + rotation.
	big := strings.Repeat("panic: sample stack\n", (maxLogFileBytes/20)+16)
	if err := os.WriteFile(a.CrashLogPath(), []byte(big), 0o600); err != nil {
		t.Fatalf("write fake crash.log: %v", err)
	}
	if !a.HasCrashLog() {
		t.Fatalf("expected HasCrashLog=true when crash.log is non-empty")
	}

	if err := a.InitDiagnosticLogs(); err != nil {
		t.Fatalf("second InitDiagnosticLogs failed: %v", err)
	}
	prevPath := filepath.Join(dir, crashLogFilename+".prev")
	if fi, err := os.Stat(prevPath); err != nil || fi.Size() == 0 {
		t.Fatalf("expected oversized crash.log to rotate to %s, stat err=%v", prevPath, err)
	}
}
