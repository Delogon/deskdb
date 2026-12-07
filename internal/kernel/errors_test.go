package kernel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRefusal(t *testing.T) {
	wrapped := func(err error) error { return fmt.Errorf("wrapped: %w", err) }
	for _, tc := range []struct {
		err  error
		want string
		ok   bool
	}{
		{NotFound("table"), "table not found", true},
		{Invalid("Too long."), "Too long.", true},
		{wrapped(Forbidden("No.")), "No.", true},
		{Conflict("Taken."), "Taken.", true},
		{Rejected("Bad key."), "Bad key.", true},
		{TooMany(time.Second), "Too many requests. Wait a little and try again.", true},
		{Unauthorized(), "", false},
		{errors.New("database down"), "", false},
		{nil, "", false},
	} {
		got, ok := Refusal(tc.err)
		if got != tc.want || ok != tc.ok || IsRefusal(tc.err) != tc.ok {
			t.Errorf("Refusal(%v) = %q, %v; want %q, %v", tc.err, got, ok, tc.want, tc.ok)
		}
	}
}

func TestNewTokenDigest(t *testing.T) {
	token, digest, err := NewToken("tok_")
	if err != nil {
		t.Fatal(err)
	}
	// 256 bits are 43 characters of unpadded base64.
	if !strings.HasPrefix(token, "tok_") || len(token) != len("tok_")+43 {
		t.Fatalf("token = %q", token)
	}
	// Stored hashes of existing tokens are SHA-256 of the whole token text.
	want := sha256.Sum256([]byte(token))
	if string(digest) != string(want[:]) || string(TokenDigest(token)) != string(want[:]) {
		t.Fatal("digest is not the SHA-256 of the token text")
	}
	other, _, _ := NewToken("tok_")
	if other == token {
		t.Fatal("two tokens are equal")
	}
}
