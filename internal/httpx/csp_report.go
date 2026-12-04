package httpx

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Delogon/deskdb/internal/csp"
	"github.com/Delogon/deskdb/internal/ratelimit"
)

const (
	// maxCSPReport bounds a report body; real reports are well under 2 KiB.
	maxCSPReport = 8 << 10
	// cspReportsPerMinute and cspReportBurst limit reports per client address,
	// so a page that violates its policy in a loop cannot flood the log.
	cspReportsPerMinute = 30
	cspReportBurst      = 10
	// maxLoggedField bounds each value copied into the log line.
	maxLoggedField = 200
)

// cspReportHandler receives Content-Security-Policy violation reports. It
// takes the legacy report-uri format ({"csp-report": {...}}) and the Reporting
// API format (a list of reports), logs the useful fields at warn level and
// answers 204. Reports are never stored, and a client that sends too many gets
// 429.
func cspReportHandler(log *slog.Logger) http.Handler {
	limiter := ratelimit.New(cspReportsPerMinute, cspReportBurst)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		key := "unknown"
		if info := Info(r); info != nil {
			key = info.ClientIP
		}
		if ok, retryAfter := limiter.Allow(key); !ok {
			seconds := max(1, int(retryAfter.Round(time.Second)/time.Second))
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCSPReport))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		fields, ok := parseCSPReport(body)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		attrs := []any{"client_ip", key}
		for _, name := range []string{"document-uri", "violated-directive", "effective-directive", "blocked-uri", "source-file", "disposition"} {
			if v, ok := fields[name]; ok {
				attrs = append(attrs, name, v)
			}
		}
		log.Warn("content security policy violation", attrs...)
		w.WriteHeader(http.StatusNoContent)
	})
}

// parseCSPReport reads the first report of body into its string fields, keyed
// by their legacy names (documentURL becomes document-uri and so on).
func parseCSPReport(body []byte) (map[string]string, bool) {
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, false
	}
	var report map[string]any
	switch v := raw.(type) {
	case map[string]any:
		report, _ = v["csp-report"].(map[string]any)
	case []any:
		if len(v) > 0 {
			first, _ := v[0].(map[string]any)
			report, _ = first["body"].(map[string]any)
		}
	}
	if report == nil {
		return nil, false
	}
	aliases := map[string]string{
		"documentURL": "document-uri", "effectiveDirective": "effective-directive",
		"blockedURL": "blocked-uri", "sourceFile": "source-file",
	}
	out := map[string]string{}
	for key, value := range report {
		s, ok := value.(string)
		if !ok {
			continue
		}
		if alias, ok := aliases[key]; ok {
			key = alias
		}
		if len(s) > maxLoggedField {
			s = s[:maxLoggedField]
		}
		out[key] = s
	}
	return out, true
}

func (s *Server) registerCSPReport() {
	s.Handle(csp.ReportPath, cspReportHandler(s.log))
}
