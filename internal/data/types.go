// Package data owns persistence and the complete caller-view permission boundary.
// Identities supplied here must already have a verified issuer and subject.
package data

import (
	"errors"
	"time"
)

var (
	ErrMissing              = errors.New("not found")
	ErrArchived             = errors.New("list is archived")
	ErrInvalid              = errors.New("invalid input")
	ErrConflict             = errors.New("already claimed")
	ErrProductImageCapacity = errors.New("product image storage is full")
)

type Identity struct {
	Issuer  string
	Subject string
}
type Config struct {
	Path                string
	Timezone            string
	Clock               func() time.Time
	Administrators      []Identity
	Issuer              string
	RequiredGroup       string
	AdministratorGroups []string
}
type User struct {
	ID                int64
	Identity          Identity
	Name              string
	Disabled          bool
	CanShareOwn       bool
	DefaultManagers   []int64
	OrphanedListCount int
}
type Request struct {
	Name     string
	Link     string
	Price    string
	Note     string
	Image    string
	Quantity int
	Priority int
}

// OwnerItem deliberately cannot represent coordination data.
type OwnerItem struct {
	ID int64
	Request
	CreatedAt string
	UpdatedAt string
	Revision  int64
	Deleted   bool
}
type ViewerItem struct {
	OwnerItem
	Rank           int `json:",omitempty"`
	CreatorID      int64
	BuyerName      string
	Surprise       bool
	BuyerID        *int64
	RemovedByOwner bool
}
type List struct {
	ID        int64
	OwnerID   int64
	Name      string
	Occasion  string
	Archived  bool
	CreatedAt string
	UpdatedAt string
	Revision  int64
}
type OwnerView struct {
	List   List
	Items  []OwnerItem
	Count  int
	Offset int
	Limit  int
}
type MemberView struct {
	List          List
	Items         []ViewerItem
	Count         int
	RankedCount   int
	BoughtCount   int
	MatchingCount int
	Offset        int
	Limit         int
}

// Exactly one branch is populated. Owner serialization contains no member fields.
type View struct {
	Owner  *OwnerView  `json:"owner,omitempty"`
	Member *MemberView `json:"member,omitempty"`
}
type Summary struct {
	List  List
	Count int
}
type Page struct {
	Offset int
	Limit  int
	Filter string
}

// Person exposes only picker metadata, never identities or content.
type Person struct {
	ID   int64
	Name string
}
type Access struct {
	UserID int64
	Role   string
}
type Sharing struct {
	Access            []Access
	CanEdit           bool
	HasEnabledManager bool
}
