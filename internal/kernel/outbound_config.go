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

// AutomationConfig bounds what automations may start and send.
type AutomationConfig struct {
	// ChainBudget is how many runs one chain of automations, started by a
	// change no automation made, may start in all.
	ChainBudget int
	// EmailHourly is how many e-mails to addresses outside the workspace
	// the automations of one workspace may send in an hour.
	EmailHourly int
}

// automationKeys are the settings readAutomationConfig reads.
var automationKeys = []string{"DESKDB_AUTOMATION_CHAIN_BUDGET", "DESKDB_AUTOMATION_EMAIL_HOURLY"}

func readAutomationConfig(cfg *Config, get func(string) (string, bool), bad func(string, string)) {
	cfg.Automations = AutomationConfig{ChainBudget: 1000, EmailHourly: 200}
	for key, target := range map[string]*int{
		"DESKDB_AUTOMATION_CHAIN_BUDGET": &cfg.Automations.ChainBudget,
		"DESKDB_AUTOMATION_EMAIL_HOURLY": &cfg.Automations.EmailHourly,
	} {
		if v, ok := get(key); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 10_000_000 {
				bad(key, "must be a number between 1 and 10000000")
				continue
			}
			*target = n
		}
	}
}
