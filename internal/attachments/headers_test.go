package attachments

import (
	"strings"
	"testing"
)

func TestAttachmentHeadersByType(t *testing.T) {
	cases := []struct {
		contentType string
		want        string // effective disposition
	}{
		{"image/png", "inline"},
		{"image/jpeg", "inline"},
		{"image/webp", "inline"},
		{"audio/mpeg", "inline"},
		{"video/mp4", "inline"},
		{"application/pdf", "inline"},
		// Never rendered in our origin.
		{"image/svg+xml", "attachment"},
		{"text/html", "attachment"},
		{"application/xhtml+xml", "attachment"},
		{"text/xml", "attachment"},
		{"application/javascript", "attachment"},
		{"application/zip", "attachment"},
		{"application/octet-stream", "attachment"},
	}
	for _, c := range cases {
		headers, got := attachmentHeaders("file.bin", c.contentType, "inline")
		if got != c.want {
			t.Errorf("%s: disposition %q, want %q", c.contentType, got, c.want)
		}
		if !strings.HasPrefix(headers["Content-Disposition"], c.want+";") {
			t.Errorf("%s: Content-Disposition = %q", c.contentType, headers["Content-Disposition"])
		}
		if headers["X-Content-Type-Options"] != "nosniff" || headers["Cross-Origin-Resource-Policy"] != "same-origin" {
			t.Errorf("%s: headers = %v", c.contentType, headers)
		}
		if headers["Cache-Control"] != "private, no-store" || headers["Content-Type"] != c.contentType {
			t.Errorf("%s: headers = %v", c.contentType, headers)
		}
		csp := headers["Content-Security-Policy"]
		if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP = %q", c.contentType, csp)
		}
		if !strings.Contains(csp, "sandbox") && c.contentType != "application/pdf" {
			t.Errorf("%s: CSP %q has no sandbox", c.contentType, csp)
		}
	}

	// A download is an attachment whatever the type.
	headers, got := attachmentHeaders("a.png", "image/png", "attachment")
	if got != "attachment" || !strings.HasPrefix(headers["Content-Disposition"], "attachment;") ||
		!strings.HasPrefix(headers["Content-Security-Policy"], "sandbox; default-src 'none'") {
		t.Errorf("download headers = %v", headers)
	}
	if csp, _ := attachmentHeaders("a.png", "image/png", "inline"); !strings.Contains(csp["Content-Security-Policy"], "img-src 'self'") {
		t.Errorf("inline image CSP = %q", csp["Content-Security-Policy"])
	}
	if csp, _ := attachmentHeaders("a.mp4", "video/mp4", "inline"); !strings.Contains(csp["Content-Security-Policy"], "media-src 'self'") {
		t.Errorf("inline video CSP = %q", csp["Content-Security-Policy"])
	}
}

func TestSVGIsNeverPreviewable(t *testing.T) {
	for _, contentType := range []string{"image/svg+xml", "text/html", "text/plain"} {
		if isPreviewable(contentType) {
			t.Errorf("%s is previewable", contentType)
		}
	}
	for _, contentType := range []string{"image/png", "application/pdf", "audio/mpeg", "video/webm"} {
		if !isPreviewable(contentType) {
			t.Errorf("%s is not previewable", contentType)
		}
	}
}
