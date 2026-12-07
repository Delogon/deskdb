package kernel

// Storage settings that depend on the profile (M7, contracts section 14).
//
// storage.large_rows is an instance setting an admin can change at run time
// (tablehealth.DefineSettings declares it); only its starting value depends
// on the profile, and that is decided here.

// Estimated rows from which a table counts as large, by profile.
const (
	// LargeRowsStandard is the default on the standard profile.
	LargeRowsStandard int64 = 1_000_000
	// LargeRowsMini is the default on the mini profile: between the two.
	LargeRowsMini int64 = 500_000
	// LargeRowsPi is the default on the pi profile, where memory and an SD
	// card or a small SSD make scans and sorts of a big table hurt sooner.
	LargeRowsPi int64 = 250_000
)

// LargeRows is the row count from which a table is large (storage.large_rows)
// while the setting has no stored value, for a profile. An unknown profile
// gets the standard value.
func LargeRows(p Profile) int64 {
	switch p {
	case ProfilePi:
		return LargeRowsPi
	case ProfileMini:
		return LargeRowsMini
	default:
		return LargeRowsStandard
	}
}

// TestedStandardRows is the size up to which standard tables are verified on
// a profile (the M7 verified sizes, docs/SCALE.md): 10 million records on
// standard, 1 million on pi. mini was not measured on its own and gets the
// lower number.
func TestedStandardRows(p Profile) int64 {
	if p == ProfileStandard {
		return 10_000_000
	}
	return 1_000_000
}
