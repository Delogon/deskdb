package traverse

import (
	"context"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/settings"
)

// Keys of the instance settings (contracts section 14).
const (
	KeyMaxDepth = "traverse.max_depth"
	KeyMaxNodes = "traverse.max_nodes"
)

// IntSettings reads integer instance settings; *settings.Store is the real one.
type IntSettings interface {
	Int(ctx context.Context, key string) (int64, error)
}

// DefineSettings declares the instance settings of the walks.
func DefineSettings(s *settings.Store) {
	s.Define(settings.Def{
		Key: KeyMaxDepth, Kind: settings.KindInt, Default: int64(fieldtypes.DefaultMaxDepth), Min: 1, Max: 12,
		Description: "How many links a walk over the links of a base (hierarchies and networks) may follow. " +
			"A walk along a hierarchy field may go twice as deep.",
	})
	s.Define(settings.Def{
		Key: KeyMaxNodes, Kind: settings.KindInt, Default: int64(fieldtypes.DefaultMaxNodes), Min: 10, Max: 20000,
		Description: "How many records one walk may return over the API. A walk through MCP returns at most 200.",
	})
}

func (s *Service) setting(ctx context.Context, key string, fallback int) int {
	if s.settings == nil {
		return fallback
	}
	v, err := s.settings.Int(ctx, key)
	if err != nil || v < 1 {
		return fallback
	}
	return int(v)
}
