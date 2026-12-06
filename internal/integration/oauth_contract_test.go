package integration

// M6 wave 3 contract: the OAuth request and connection endpoints act on the
// caller's own requests and connected apps, in no workspace. M6-A13 tests
// them in its own files.
func init() {
	for op, why := range map[string]string{
		"getOAuthRequest":      "the caller's own pending authorization request; tested in the OAuth tests",
		"approveOAuthRequest":  "grants are checked against the caller's memberships; tested in the OAuth tests",
		"denyOAuthRequest":     "the caller's own pending authorization request; tested in the OAuth tests",
		"listOAuthConnections": "lists the caller's own connected apps",
		"endOAuthConnection":   "ends the caller's own connected app; tested in the OAuth tests",
	} {
		notInTheMatrix[op] = why
	}
}
