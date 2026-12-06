package app

// wirePersonal installs what personal data (docs/PERMISSIONS.md, "Personal
// data") needs outside the services that own the data: the trash shows no
// personal label and no personal field to a member who may not see them.
func (a *App) wirePersonal() {
	a.Trash.SetListNarrower(a.Tables.NarrowTrash)
}
