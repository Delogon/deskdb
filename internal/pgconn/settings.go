package pgconn

import (
	"net"
	"regexp"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// The instance settings of PostgreSQL connections.
const (
	KeyEnabled             = "pgconn.enabled"
	KeyReadConnectionLimit = "pgconn.read_connection_limit"
	KeyAppConnectionLimit  = "pgconn.appdb_connection_limit"
	KeyAppMax              = "pgconn.appdb_max"
	KeyPublicHost          = "pgconn.public_host"
	KeyPublicPort          = "pgconn.public_port"
	KeySSLModeHint         = "pgconn.sslmode_hint"
)

// maxConnLimit bounds the connection limit of one login.
const maxConnLimit = 100

var hostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// Locks are the settings the environment forces: DESKDB_POSTGRES_PORT is the
// port that connection strings show.
func Locks(cfg *kernel.Config) map[string]settings.Lock {
	if cfg.PostgresPort == 0 {
		return nil
	}
	return map[string]settings.Lock{KeyPublicPort: {Env: "DESKDB_POSTGRES_PORT", Value: int64(cfg.PostgresPort)}}
}

// DefineSettings declares the settings.
func DefineSettings(s *settings.Store, profile kernel.Profile) {
	appMax := int64(5)
	if profile == kernel.ProfilePi {
		appMax = 2
	}
	s.Define(settings.Def{
		Key: KeyEnabled, Kind: settings.KindBool, Default: false,
		Description: "Whether people may get PostgreSQL logins of their own: read connections to a base and app databases. " +
			"Off, no login is made or brought back; the ones that exist keep working until they are disabled.",
	})
	s.Define(settings.Def{
		Key: KeyReadConnectionLimit, Kind: settings.KindInt, Default: int64(3), Min: 1, Max: maxConnLimit,
		Description: "How many sessions one read connection may have open at once. Applies to connections made from now on.",
	})
	s.Define(settings.Def{
		Key: KeyAppConnectionLimit, Kind: settings.KindInt, Default: int64(10), Min: 1, Max: maxConnLimit,
		Description: "How many sessions the login of an app database may have open at once. Applies to databases made from now on.",
	})
	s.Define(settings.Def{
		Key: KeyAppMax, Kind: settings.KindInt, Default: appMax, Min: 0, Max: 1000,
		Description: "How many app databases this instance may have. Each one costs disk space and memory. 0 is unlimited.",
	})
	s.Define(settings.Def{
		Key: KeyPublicHost, Kind: settings.KindString, Default: "",
		Check: func(v any) (any, error) {
			if h, _ := v.(string); h != "" && !hostRE.MatchString(h) && net.ParseIP(h) == nil {
				return nil, kernel.Invalid("Enter a host name or an IP address, without a port.")
			}
			return v, nil
		},
		Description: "The host name other machines reach PostgreSQL at, shown in connection strings. DeskDB does not open the port itself.",
	})
	s.Define(settings.Def{
		Key: KeyPublicPort, Kind: settings.KindInt, Default: int64(5432), Min: 1, Max: 65535,
		Description: "The port other machines reach PostgreSQL at, shown in connection strings.",
	})
	s.Define(settings.Def{
		Key: KeySSLModeHint, Kind: settings.KindEnum, Default: "verify-full", Choices: []string{"verify-full", "verify-ca", "require"},
		Description: "The sslmode shown in connection strings. verify-full checks the server's certificate and name; use a weaker one only when a client cannot.",
	})
}
