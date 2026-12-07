package admin

import (
	"time"

	"github.com/Delogon/deskdb/internal/settings"
)

// The settings an administrator changes from the scorecard.
const (
	// KeyUpdateCheck turns the check for a newer release on. Off by default:
	// the server makes no network call of its own to find out.
	KeyUpdateCheck = "scorecard.update_check"
)

// DefineScorecard declares the scorecard's settings.
func DefineScorecard(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyUpdateCheck, Kind: settings.KindBool, Default: false,
		Description: "Look up the latest release on GitHub once a day. Off by default: DeskDB sends no telemetry.",
	})
}

// The scorecard's machine state (settings.ReadState).
const (
	stateEmailTest = "scorecard.state.email_test"
	stateUpdate    = "scorecard.state.update"
)

// emailTestState is the last test message and what came of it.
type emailTestState struct {
	OK    bool      `json:"ok"`
	At    time.Time `json:"at"`
	Host  string    `json:"host"`
	Error string    `json:"error,omitempty"`
}

// updateState is what the last update check found.
type updateState struct {
	Latest    string    `json:"latest"`
	CheckedAt time.Time `json:"checkedAt"`
	Error     string    `json:"error,omitempty"`
}
