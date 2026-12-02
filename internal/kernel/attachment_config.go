package kernel

import (
	"mime"
	"net/url"
	"strconv"
	"strings"
)

func readAttachmentConfig(cfg *AttachmentConfig, get func(string) (string, bool), bad func(string, string)) {
	if value, ok := get("DATENBANK_ATTACHMENT_BACKEND"); ok {
		switch value {
		case "local", "s3":
			cfg.Backend = value
		default:
			bad("DATENBANK_ATTACHMENT_BACKEND", "must be local or s3")
		}
	}
	if value, ok := get("DATENBANK_ATTACHMENT_MAX_BYTES"); ok {
		size, err := strconv.ParseInt(value, 10, 64)
		if err != nil || size < 1 || size > 1<<30 {
			bad("DATENBANK_ATTACHMENT_MAX_BYTES", "must be between 1 byte and 1 GiB")
		} else {
			cfg.MaxBytes = size
		}
	}
	readTypes := func(key string, target *[]string) {
		value, ok := get(key)
		if !ok {
			return
		}
		types := strings.Split(value, ",")
		for i, entry := range types {
			kind, params, err := mime.ParseMediaType(strings.TrimSpace(entry))
			if err != nil || len(params) != 0 || !strings.Contains(kind, "/") {
				bad(key, "must contain comma-separated MIME types, such as image/png or audio/*")
				return
			}
			types[i] = kind
		}
		*target = types
	}
	readTypes("DATENBANK_ATTACHMENT_ALLOWED_TYPES", &cfg.AllowTypes)
	readTypes("DATENBANK_ATTACHMENT_BLOCKED_TYPES", &cfg.BlockTypes)
	cfg.S3Bucket, _ = get("DATENBANK_S3_BUCKET")
	cfg.S3Region, _ = get("DATENBANK_S3_REGION")
	if value, ok := get("DATENBANK_S3_ENDPOINT"); ok {
		p, err := url.Parse(value)
		if err != nil || !p.IsAbs() || p.Host == "" ||
			(p.Scheme != "https" && p.Scheme != "http") || p.User != nil || p.RawQuery != "" || p.Fragment != "" {
			bad("DATENBANK_S3_ENDPOINT", "must be an HTTP or HTTPS URL without credentials or query parameters")
		} else {
			cfg.S3Endpoint = value
		}
	}
	if cfg.Backend == "s3" && cfg.S3Bucket == "" {
		bad("DATENBANK_S3_BUCKET", "is required with the s3 attachment backend")
	}
}
