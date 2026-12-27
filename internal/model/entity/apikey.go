package entity

import (
	"slices"

	"github.com/krau/ManyACG/internal/shared"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type ApiKey struct {
	Key         string                                 `gorm:"type:text;not null;uniqueIndex" json:"key"`
	Description string                                 `gorm:"type:text" json:"description"`
	Permissions datatypes.JSONSlice[shared.Permission] `gorm:"type:json" json:"permissions"`
	ID          ouid.OUID                              `gorm:"primaryKey;type:uuid" json:"id"`
}

func (a *ApiKey) BeforeCreate(tx *gorm.DB) (err error) {
	if a.ID.IsZero() {
		a.ID = ouid.New()
	}
	return nil
}

func (a *ApiKey) HasPermission(p shared.Permission) bool {
	if slices.Contains(a.Permissions, shared.PermissionSudo) {
		return true
	}
	return slices.Contains(a.Permissions, p)
}
