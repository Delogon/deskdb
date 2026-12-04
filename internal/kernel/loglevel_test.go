package kernel

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestLogLevelsApplyGloballyAndPerModule(t *testing.T) {
	var buf bytes.Buffer
	levels := NewLogLevels(slog.LevelInfo)
	root := slog.New(levels.Wrap(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	jobs := Module(root, "jobs")
	mail := Module(root, "mail")

	jobs.Debug("jobs-debug")
	mail.Info("mail-info")
	if strings.Contains(buf.String(), "jobs-debug") || !strings.Contains(buf.String(), "mail-info") {
		t.Fatalf("at info: %s", buf.String())
	}
	if got := levels.Modules(); len(got) != 2 || got[0] != "jobs" || got[1] != "mail" {
		t.Fatalf("modules %v", got)
	}

	levels.SetModule("jobs", slog.LevelDebug)
	levels.SetGlobal(slog.LevelError)
	jobs.Debug("jobs-debug-2")
	mail.Warn("mail-warn")
	root.Info("root-info")
	out := buf.String()
	if !strings.Contains(out, "jobs-debug-2") || strings.Contains(out, "mail-warn") || strings.Contains(out, "root-info") {
		t.Fatalf("with an own level: %s", out)
	}

	levels.ClearModule("jobs")
	jobs.Debug("jobs-debug-3")
	if strings.Contains(buf.String(), "jobs-debug-3") {
		t.Fatal("a cleared module did not follow the global level")
	}
}

func TestParseLogLevel(t *testing.T) {
	for name, want := range map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError} {
		got, err := ParseLogLevel(name)
		if err != nil || got != want || LogLevelName(got) != name {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if _, err := ParseLogLevel("loud"); err == nil {
		t.Error("loud was accepted")
	}
}
