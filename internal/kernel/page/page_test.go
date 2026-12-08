package page

import (
	"errors"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

type sample struct {
	N  int64  `json:"n"`
	ID string `json:"id"`
}

func TestRoundTrip(t *testing.T) {
	in := sample{N: 42, ID: "x"}
	out, err := Decode[sample](Encode(in))
	if err != nil || out != in {
		t.Fatalf("got %+v, %v", out, err)
	}
	if n, err := Decode[int64](Encode(int64(7))); err != nil || n != 7 {
		t.Fatalf("int64: %d, %v", n, err)
	}
}

func TestDecodeRejects(t *testing.T) {
	for _, s := range []string{"!!", "bm90IGpzb24", strings.Repeat("A", maxCursorBytes+1)} {
		_, err := Decode[sample](s)
		var inv *kernel.InvalidError
		if err == nil || !errors.As(err, &inv) {
			t.Errorf("%.12q: want kernel error, got %v", s, err)
		}
	}
}

func TestLimit(t *testing.T) {
	for _, c := range []struct{ n, want int }{{0, 50}, {-3, 50}, {1, 1}, {100, 100}, {101, 100}} {
		if got := Limit(c.n, 50, 100); got != c.want {
			t.Errorf("Limit(%d) = %d, want %d", c.n, got, c.want)
		}
	}
}
