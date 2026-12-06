package pgext

import (
	"context"

	"github.com/Delogon/deskdb/internal/settings"
)

// KeyVectorMode is the instance setting extensions.vector: auto creates the
// extension where the server has it, off never does (contracts section 14).
const KeyVectorMode = "extensions.vector"

// Values of KeyVectorMode.
const (
	ModeAuto = "auto"
	ModeOff  = "off"
)

// DefineSettings declares the setting.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyVectorMode, Kind: settings.KindEnum, Default: ModeAuto, Choices: []string{ModeAuto, ModeOff},
		Description: "Whether DeskDB creates the pgvector extension (search by meaning) where the PostgreSQL server has it: " +
			"auto creates it, off never does. A database administrator can still create it by hand.",
	})
}

// ModeFrom reads the setting for a Service.
func ModeFrom(s *settings.Store) func(ctx context.Context) string {
	return func(ctx context.Context) string {
		m, err := s.String(ctx, KeyVectorMode)
		if err != nil {
			return ModeAuto
		}
		return m
	}
}
