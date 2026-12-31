package testutil

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
)

type WarningRecorder struct {
	mu       sync.Mutex
	level    core.LogLevel
	warnings []string
}

func (r *WarningRecorder) Debug(string, ...interface{}) {}
func (r *WarningRecorder) Info(string, ...interface{})  {}
func (r *WarningRecorder) Error(string, ...interface{}) {}

func (r *WarningRecorder) Warn(message string, args ...interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warnings = append(r.warnings, fmt.Sprintf(message, args...))
}

func (r *WarningRecorder) SetLevel(level core.LogLevel) { r.level = level }
func (r *WarningRecorder) GetLevel() core.LogLevel      { return r.level }

func (r *WarningRecorder) Warnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warnings...)
}

func (r *WarningRecorder) Joined() string {
	return strings.Join(r.Warnings(), "\n")
}

func RecordWarnings(t testing.TB) *WarningRecorder {
	t.Helper()
	previous := core.GetLogger()
	recorder := &WarningRecorder{level: core.LogLevelDebug}
	core.SetLogger(recorder)
	t.Cleanup(func() { core.SetLogger(previous) })
	return recorder
}
