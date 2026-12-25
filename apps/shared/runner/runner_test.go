package runner

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"grain_game/apps/shared/config"
)

func TestDynamicLogLevelAndConfiguredLogger(t *testing.T) {
	t.Cleanup(func() { _ = SetLogLevel("info") })

	if err := SetLogLevel("debug"); err != nil || LogLevel() != "debug" {
		t.Fatalf("expected debug level, got %q err=%v", LogLevel(), err)
	}
	if err := SetLogLevel("invalid_level"); err == nil {
		t.Fatal("expected error for invalid log level")
	}

	// Container stdout JSON mode
	logger, closer, err := NewConfiguredLogger(config.LogSettings{
		Level:  "warn",
		Format: LogFormatJSON,
		Output: LogOutputStdout,
	})
	if err != nil || logger == nil || closer != nil {
		t.Fatalf("unexpected stdout logger result: logger=%v closer=%v err=%v", logger, closer, err)
	}
	if logger.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("expected Info disabled when level=warn")
	}
	if err := SetLogLevel("debug"); err != nil {
		t.Fatal(err)
	}
	if !logger.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("expected dynamic SetLogLevel(debug) to take effect immediately on existing logger")
	}

	// Rotated file mode into temp dir
	dir := t.TempDir()
	fLogger, fCloser, err := NewConfiguredLogger(config.LogSettings{
		Level:  "info",
		Format: LogFormatText,
		Output: LogOutputFile,
		Dir:    dir,
	})
	if err != nil || fLogger == nil || fCloser == nil {
		t.Fatalf("unexpected file logger result: err=%v", err)
	}
	fLogger.Info("runner file log smoke")
	_ = fCloser.Close()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected log file created in %s, entries=%v err=%v", dir, entries, err)
	}
}
