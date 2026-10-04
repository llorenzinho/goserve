package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"goserve/internal/config"
)

func TestNewWritesJSON(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "json", slog.LevelInfo)
	log.Info("test", "key", "value")

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, buf.String())
	}
	if line["msg"] != "test" || line["key"] != "value" {
		t.Errorf("line = %v", line)
	}
}

func TestNewTextFormat(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "text", slog.LevelDebug)
	log.Debug("dbg")
	if !bytes.Contains(buf.Bytes(), []byte("msg=dbg")) {
		t.Errorf("text output = %q", buf.String())
	}
}

func TestLogLevelRespected(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "json", slog.LevelWarn)
	log.Info("hidden")
	log.Warn("visible")
	if bytes.Contains(buf.Bytes(), []byte("hidden")) {
		t.Error("info line logged at warn level")
	}
	if !bytes.Contains(buf.Bytes(), []byte("visible")) {
		t.Error("warn line missing")
	}
}

func TestNewFromConfigLevels(t *testing.T) {
	for _, lvl := range []string{"debug", "info", "warn", "error"} {
		log := New(config.LoggerConfig{Level: lvl, Format: "json"})
		if log == nil {
			t.Fatalf("New(%q) returned nil", lvl)
		}
	}
	// Unknown levels fall back to info instead of panicking.
	if log := New(config.LoggerConfig{Level: "bogus"}); log == nil {
		t.Fatal("New(bogus) returned nil")
	}
}
