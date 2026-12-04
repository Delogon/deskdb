package auth

import "testing"

func TestHashingSchedulesTheMemoryRelease(t *testing.T) {
	if _, err := hashPassword("a long enough password"); err != nil {
		t.Fatal(err)
	}
	argonMu.Lock()
	defer argonMu.Unlock()
	if argonTimer == nil {
		t.Fatal("hashing did not schedule handing its memory back")
	}
}
