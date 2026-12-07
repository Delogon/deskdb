package app

// wirePersonal installs what personal data (docs/PERMISSIONS.md, "Personal
// data") and the reduced forms need outside the services that own the data:
//   - the trash shows no personal label and no personal field to a member who
//     may not see them;
//   - the AI layer knows which fields are personal, so their values reach a
//     provider only where the workspace allows it, and it tells the owners of a
//     workspace when "Personal data may be sent to the AI provider" goes off
//     because the instance's provider changed;
//   - the tables service has the instance key that pseudonym codes derive
//     from (without a key a field whose handling is "pseudonym" stays hidden).
func (a *App) wirePersonal() {
	a.Trash.SetListNarrower(a.Tables.NarrowTrash)
	a.AI.SetPersonalFields(a.Tables)
	a.Tables.SetPseudonyms(a.Secrets)
	a.AI.SetNotifier(a.Notifications)
}
