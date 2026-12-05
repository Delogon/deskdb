package auth

import (
	"errors"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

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

func TestCommonPasswordsAreRefusedInAnyCapitalisation(t *testing.T) {
	for _, p := range []string{"password1234", "Password1234", " PASSWORD1234 ", "qwertyuiop123456", "iloveyou123456"} {
		err := ValidatePassword(p)
		var invalid *kernel.InvalidError
		if !errors.As(err, &invalid) || invalid.Code != kernel.CodeCommonPassword || invalid.Field != "body.password" {
			t.Errorf("ValidatePassword(%q) = %v, want the common-password refusal", p, err)
		}
	}
	for _, p := range []string{"correct horse battery staple", "tr0ub4dor&3-and-more", "zebra-lantern-quartz"} {
		if err := ValidatePassword(p); err != nil {
			t.Errorf("ValidatePassword(%q) = %v, want it accepted", p, err)
		}
	}
	// Length is checked first, so a short common password says so.
	if err := ValidatePassword("password"); err == nil || !strings.Contains(err.Error(), "at least 12") {
		t.Errorf("a short common password: %v", err)
	}
}

func TestTheBlockListIsEmbeddedCompressed(t *testing.T) {
	if n := len(commonPasswordsGz); n < 50_000 || n > 400_000 {
		t.Fatalf("the block list is %d bytes compressed; the binary budget assumed about 160 KB", n)
	}
	if !IsCommonPassword("iloveyou123456") || IsCommonPassword("") {
		t.Fatal("the block list does not behave")
	}
}
