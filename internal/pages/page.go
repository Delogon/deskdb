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
	// Roles are those a page of access roles is shown to, besides owners,
	// admins and its creator.
	Roles []string `json:"roles,omitempty" enum:"editor,commenter,viewer" nullable:"false"`
	// Version counts the saved versions of the page's name, icon and document.
	Version int `json:"version"`
	// Document leaves out what names a table, field or view that is hidden
	// from the person asking; nobody who may change the page is missing
	// anything.
	Document Document `json:"document"`
	// CanEdit says whether the person asking may change the page.
	CanEdit bool `json:"canEdit"`
	// Problems are what no longer fits the base, such as a field that was
	// removed. Only people who may change the page get them.
	Problems  []Problem  `json:"problems,omitempty" nullable:"false"`
	CreatedBy *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}
