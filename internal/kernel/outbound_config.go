package kernel

import (
	"strconv"
	"strings"
	"time"
)

func readSecretAndOutboundConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	cfg.SecretKey, _ = get("DESKDB_SECRET_KEY")
	cfg.SecretKeyFile, _ = get("DESKDB_SECRET_KEY_FILE")
	if cfg.SecretKey != "" && cfg.SecretKeyFile != "" {
		bad("DESKDB_SECRET_KEY", "must not be set together with DESKDB_SECRET_KEY_FILE")
	}

	if v, ok := get("DESKDB_OUTBOUND_ALLOWED_NETWORKS"); ok {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			prefix, err := parsePrefix(part)
			if err != nil {
				bad("DESKDB_OUTBOUND_ALLOWED_NETWORKS", "entries must be IP addresses or CIDR ranges such as 192.168.1.0/24")
				continue
			}
			cfg.Outbound.AllowedNetworks = append(cfg.Outbound.AllowedNetworks, prefix.Masked())
		}
	}
	cfg.Outbound.Timeout = duration(get, bad, "DESKDB_OUTBOUND_TIMEOUT", cfg.Outbound.Timeout)
	if cfg.Outbound.Timeout > 5*time.Minute {
		bad("DESKDB_OUTBOUND_TIMEOUT", "must be at most 5m")
	}
	if v, ok := get("DESKDB_OUTBOUND_MAX_BYTES"); ok {
		size, err := strconv.ParseInt(v, 10, 64)
		if err != nil || size < 1 || size > 1<<30 {
			bad("DESKDB_OUTBOUND_MAX_BYTES", "must be between 1 byte and 1 GiB")
		} else {
			cfg.Outbound.MaxBytes = size
		}
	}
}
