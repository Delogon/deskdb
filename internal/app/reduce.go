package app

// wireReduce gives the tables service the instance key that pseudonym codes
// derive from (M6-A20, docs/PERMISSIONS.md "Reduced forms"). Without a key a
// field whose handling is "pseudonym" stays hidden.
func (a *App) wireReduce() {
	a.Tables.SetPseudonyms(a.Secrets)
}
