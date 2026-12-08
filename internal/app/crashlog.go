package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

const (
	crashLogFilename = "crash.log"
	diagLogFilename  = "koma.log"
	maxLogFileBytes  = 256 << 10 // 256 KiB cap per log file before single-generation rotation
)

// SetLogDir overrides where Koma writes crash and diagnostic logs (used by tests).
func (a *App) SetLogDir(dir string) {
	a.mu.Lock()
	a.logDir = dir
	a.mu.Unlock()
}

// LogDir returns the directory used for Koma's local crash and diagnostic logs.
func (a *App) LogDir() string {
	a.mu.Lock()
	override := a.logDir
	settingsPath := a.settingsPath
	a.mu.Unlock()

	if override != "" {
		return override
	}
	if settingsPath != "" {
		return filepath.Join(filepath.Dir(settingsPath), "logs")
	}
	if mygo.App.IsReady() {
		if dir, err := mygo.App.Path(mygo.PathUserData); err == nil && dir != "" {
			return filepath.Join(dir, "logs")
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "Koma", "logs")
	}
	return filepath.Join(os.TempDir(), "Koma", "logs")
}

// CrashLogPath returns the full path to Koma's panic/runtime crash log file.
func (a *App) CrashLogPath() string {
	return filepath.Join(a.LogDir(), crashLogFilename)
}

// DiagLogPath returns the full path to Koma's lightweight lifecycle log file.
func (a *App) DiagLogPath() string {
	return filepath.Join(a.LogDir(), diagLogFilename)
}

// HasCrashLog reports whether a non-empty crash log file exists on disk.
func (a *App) HasCrashLog() bool {
	fi, err := os.Stat(a.CrashLogPath())
	return err == nil && !fi.IsDir() && fi.Size() > 0
}

// InitDiagnosticLogs configures Go's runtime crash output (debug.SetCrashOutput)
// to persist unhandled panics and fatal errors to crash.log even in -H windowsgui
// builds, and enables lightweight rotating lifecycle logging in koma.log.
func (a *App) InitDiagnosticLogs() error {
	dir := a.LogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	crashPath := filepath.Join(dir, crashLogFilename)
	// Release any previous runtime crash FD before rotating so Windows allows renaming crash.log.
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	rotateLogIfNeeded(crashPath, maxLogFileBytes)
	cf, err := os.OpenFile(crashPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	crashErr := debug.SetCrashOutput(cf, debug.CrashOptions{})
	_ = cf.Close()
	if crashErr != nil {
		return crashErr
	}

	a.logMu.Lock()
	a.diagLogEnabled = true
	a.logMu.Unlock()

	a.LogEvent("startup", "version=v%s os=%s/%s go=%s", a.AppVersion(), runtime.GOOS, runtime.GOARCH, runtime.Version())
	return nil
}

// LogEvent appends one privacy-safe diagnostic line to koma.log when diagnostic
// logging is active. Never pass user clipboard contents, OCR text, or file names.
func (a *App) LogEvent(category, format string, args ...any) {
	if a == nil {
		return
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if !a.diagLogEnabled {
		return
	}
	dir := a.LogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	logPath := filepath.Join(dir, diagLogFilename)
	rotateLogIfNeeded(logPath, maxLogFileBytes)

	msg := fmt.Sprintf(format, args...)
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format(time.RFC3339), category, msg)

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
}

// OpenLogDir reveals crash.log (when present) or opens the diagnostic logs folder
// in the system file manager so users can attach logs to bug reports.
func (a *App) OpenLogDir() {
	dir := a.LogDir()
	_ = os.MkdirAll(dir, 0o755)
	if a.HasCrashLog() {
		mygo.Shell.ShowItemInFolder(a.CrashLogPath())
		return
	}
	diagPath := a.DiagLogPath()
	if fi, err := os.Stat(diagPath); err == nil && !fi.IsDir() && fi.Size() > 0 {
		mygo.Shell.ShowItemInFolder(diagPath)
		return
	}
	_ = mygo.Shell.OpenPath(dir)
}

func rotateLogIfNeeded(path string, maxBytes int64) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() < maxBytes {
		return
	}
	prev := path + ".prev"
	_ = os.Remove(prev)
	_ = os.Rename(path, prev)
}
