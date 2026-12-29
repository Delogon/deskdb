package pages

import (
	"time"

	"github.com/google/uuid"
)

// Who a page appears for. It never widens what its blocks show.
const (
	AccessBase  = "base"  // everybody who may read the base
	AccessRoles = "roles" // chosen roles of the base
	AccessDraft = "draft" // its creator
)

// Page is a page as the API returns it.
type Page struct {
	ID       uuid.UUID `json:"id"`
	BaseID   uuid.UUID `json:"baseId"`
	Name     string    `json:"name"`
	Icon     string    `json:"icon"`
	Position int       `json:"position"`
	Access   string    `json:"access" enum:"base,roles,draft"`
	// Version counts the saved versions of the document.
	Version  int      `json:"version"`
	Document Document `json:"document"`
	// CanEdit says whether the person asking may change the page.
	CanEdit bool `json:"canEdit"`
	// Problems are what no longer fits the base, such as a field that was
	// removed. Only people who may change the page get them.
	Problems  []Problem  `json:"problems,omitempty"`
	CreatedBy *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}
