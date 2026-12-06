package settings

import (
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// M5-S15: one switch per class of outbound destination, "require hybrid".
// The database link's switch is DESKDB_DATABASE_REQUIRE_HYBRID instead.

// DefineEncryption declares the require-hybrid settings. They belong to the
// Encryption section of the admin panel.
func DefineEncryption(s *Store) {
	for _, class := range tlsseen.Classes {
		if class == tlsseen.ClassDatabase {
			continue
		}
		s.Define(Def{
			Key: tlsseen.SettingKey(class), Kind: KindBool, Default: false, Owner: "encryption",
			Description: "Refuse connections to " + class + " destinations that do not negotiate a post-quantum hybrid key exchange group " +
				"(such as X25519MLKEM768). Off by default, because many servers do not offer one yet.",
		})
	}
}
