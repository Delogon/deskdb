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

func TestDecodeHashRejectsOutOfRangeParameters(t *testing.T) {
	const tail = "$c2FsdHNhbHRzYWx0$a2V5a2V5a2V5a2V5a2V5a2V5"
	for name, params := range map[string]string{
		"memory above uint32":     "m=4294967297,t=2,p=1",
		"iterations above uint32": "m=65536,t=4294967298,p=1",
		"lanes above uint8":       "m=65536,t=2,p=256",
		"zero memory":             "m=0,t=2,p=1",
		"negative":                "m=-1,t=2,p=1",
	} {
		if _, err := decodeHash("$argon2id$v=19$" + params + tail); err != errMalformedHash {
			t.Errorf("%s: err = %v, want errMalformedHash", name, err)
		}
	}
	if _, err := decodeHash("$argon2id$v=19$m=1024,t=2,p=1" + tail); err != nil {
		t.Errorf("valid hash rejected: %v", err)
	}
}
