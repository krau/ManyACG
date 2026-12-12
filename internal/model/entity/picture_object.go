package entity

import (
	"time"

	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const VisionObjectsSchemaVersion = "manyacg.objects.v1"

// PictureObject stores a model-agnostic detection. Coordinates are normalized
// to the picture's displayed image orientation and are always within [0, 1].
type PictureObject struct {
	CreatedAt time.Time `gorm:"autoCreateTime" json:"created_at"`

	ID          ouid.OUID `gorm:"primaryKey;type:uuid" json:"id"`
	PictureID   ouid.OUID `gorm:"type:uuid;not null;index" json:"picture_id"`
	Detector    string    `gorm:"type:varchar(64);not null" json:"detector"`
	Model       string    `gorm:"type:varchar(128);not null" json:"model"`
	Label       string    `gorm:"type:varchar(128);not null" json:"label"`
	Kind        string    `gorm:"type:varchar(64);not null" json:"kind"`
	DisplayName string    `gorm:"type:varchar(128)" json:"display_name"`
	Side        string    `gorm:"type:varchar(16)" json:"side,omitempty"`
	Exposure    string    `gorm:"type:varchar(16)" json:"exposure,omitempty"`

	SubjectIndex int     `gorm:"not null" json:"subject_index"`
	Confidence   float32 `gorm:"not null" json:"confidence"`
	X1           float32 `gorm:"not null" json:"x1"`
	Y1           float32 `gorm:"not null" json:"y1"`
	X2           float32 `gorm:"not null" json:"x2"`
	Y2           float32 `gorm:"not null" json:"y2"`

	Attributes datatypes.JSONType[map[string]any] `json:"attributes,omitempty"`

	Picture *Picture `gorm:"foreignKey:PictureID;references:ID;constraint:OnDelete:CASCADE" json:"-"`
}

func (o *PictureObject) BeforeCreate(tx *gorm.DB) error {
	if o.ID.IsZero() {
		o.ID = ouid.New()
	}
	return nil
}
