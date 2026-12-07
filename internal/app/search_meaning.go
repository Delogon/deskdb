package app

// M7-D16: search by meaning and hybrid search. The search module asks the
// embeddings service for the vectors; the limits on searches by meaning are
// instance settings.

import (
	"github.com/Delogon/deskdb/internal/search"
)

func (a *App) wireMeaningSearch() {
	search.DefineMeaningSettings(a.Settings)
	a.Search.SetMeaning(search.NewMeaning(search.MeaningOptions{Embeddings: a.Embeddings, Settings: a.Settings}))
}
