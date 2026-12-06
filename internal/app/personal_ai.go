package app

// wirePersonalAI lets the AI layer tell the owners of a workspace when
// "Personal data may be sent to the AI provider" goes off because the
// instance's provider changed (M6-A21).
func (a *App) wirePersonalAI() {
	if a.AI != nil && a.Notifications != nil {
		a.AI.SetNotifier(a.Notifications)
	}
}
