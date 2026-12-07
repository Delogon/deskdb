package kernel

// SizeClass is how DeskDB treats a table by its size. Large tables run in
// large-table mode (capped counts, built indexes, a full-text index). The
// table health service decides the class (tablehealth.ClassAfter).
type SizeClass int

const (
	SizeSmall SizeClass = iota
	SizeMedium
	SizeLarge
)

// String is the name used in the API: "small", "medium", "large".
func (c SizeClass) String() string {
	switch c {
	case SizeMedium:
		return "medium"
	case SizeLarge:
		return "large"
	default:
		return "small"
	}
}
