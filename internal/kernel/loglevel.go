package kernel

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
)

// LogLevels changes log levels while the server runs: one for the whole
// server and one per module. Nothing is stored; a restart starts again from
// DESKDB_LOG_LEVEL (docs/OPERATIONS.md).
//
// A module is a name a logger carries in its "module" attribute (see
// Module). A module without a level of its own follows the global one.
type LogLevels struct {
	mu      sync.RWMutex
	global  slog.Level
	modules map[string]slog.Level
	known   map[string]bool
}

// ParseLogLevel reads debug, info, warn or error.
func ParseLogLevel(s string) (slog.Level, error) {
	switch s {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("log level %q: use debug, info, warn or error", s)
}

// LogLevelName is the name ParseLogLevel reads back.
func LogLevelName(l slog.Level) string {
	switch {
	case l <= slog.LevelDebug:
		return "debug"
	case l <= slog.LevelInfo:
		return "info"
	case l <= slog.LevelWarn:
		return "warn"
	}
	return "error"
}

// NewLogLevels starts with the given global level.
func NewLogLevels(initial slog.Level) *LogLevels {
	return &LogLevels{global: initial, modules: map[string]slog.Level{}, known: map[string]bool{}}
}

// Global is the level of every module without its own.
func (l *LogLevels) Global() slog.Level {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.global
}

// SetGlobal changes the level of every module without its own.
func (l *LogLevels) SetGlobal(level slog.Level) {
	l.mu.Lock()
	l.global = level
	l.mu.Unlock()
}

// SetModule gives one module its own level.
func (l *LogLevels) SetModule(name string, level slog.Level) {
	l.mu.Lock()
	l.modules[name] = level
	l.known[name] = true
	l.mu.Unlock()
}

// ClearModule makes a module follow the global level again.
func (l *LogLevels) ClearModule(name string) {
	l.mu.Lock()
	delete(l.modules, name)
	l.mu.Unlock()
}

// Overrides returns the modules that have a level of their own.
func (l *LogLevels) Overrides() map[string]slog.Level {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return maps.Clone(l.modules)
}

// Modules lists every module that has a logger made by Module or a level of
// its own, sorted.
func (l *LogLevels) Modules() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Sorted(maps.Keys(l.known))
}

// Knows reports whether a module name is one of Modules.
func (l *LogLevels) Knows(name string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.known[name]
}

// Level is the effective level of a module ("" for the unnamed rest).
func (l *LogLevels) Level(module string) slog.Level {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if lv, ok := l.modules[module]; ok {
		return lv
	}
	return l.global
}

// Register makes a module known, so its level can be set.
func (l *LogLevels) Register(module string) {
	l.mu.Lock()
	l.known[module] = true
	l.mu.Unlock()
}

// Wrap returns a handler that passes to inner whatever the current levels
// allow. inner must accept every level (a handler made with slog.LevelDebug).
func (l *LogLevels) Wrap(inner slog.Handler) slog.Handler {
	return &levelHandler{levels: l, inner: inner}
}

// Module returns a logger for a named module. Its records carry
// module=<name>, and its level can be set on its own.
func Module(log *slog.Logger, name string) *slog.Logger {
	return log.With("module", name)
}

type levelHandler struct {
	levels *LogLevels
	inner  slog.Handler
	module string
}

func (h *levelHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.levels.Level(h.module)
}

func (h *levelHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.inner.Handle(ctx, r)
}

func (h *levelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	module := h.module
	for _, a := range attrs {
		if a.Key == "module" && a.Value.Kind() == slog.KindString {
			module = a.Value.String()
			h.levels.Register(module)
		}
	}
	return &levelHandler{levels: h.levels, inner: h.inner.WithAttrs(attrs), module: module}
}

func (h *levelHandler) WithGroup(name string) slog.Handler {
	return &levelHandler{levels: h.levels, inner: h.inner.WithGroup(name), module: h.module}
}

// NewControlledLogger is NewLogger with levels that can be changed while the
// server runs.
func NewControlledLogger(format, level string) (*slog.Logger, *LogLevels, error) {
	lvl, err := ParseLogLevel(level)
	if err != nil {
		return nil, nil, err
	}
	levels := NewLogLevels(lvl)
	return slog.New(levels.Wrap(newHandler(format, slog.LevelDebug))), levels, nil
}
