package attachments

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestS3CompatibleStorageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_ACCESS_KEY_ID", "integration-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "integration-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	var mu sync.Mutex
	var stored []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files/workspace/photo" || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read body", http.StatusBadRequest)
				return
			}
			stored = payload
		case http.MethodGet:
			if stored == nil {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			_, _ = w.Write(stored)
		case http.MethodDelete:
			stored = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)

	adapter, err := newS3(t.Context(), "files", server.URL, "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("attachment contents")
	const key = "workspace/photo"
	if err := adapter.put(t.Context(), key, "text/plain", bytes.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	file, err := adapter.open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(file)
	_ = file.Close()
	if readErr != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read returned %q, %v", got, readErr)
	}
	if err := adapter.delete(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.open(t.Context(), key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected a missing object after deletion, got %v", err)
	}
}
