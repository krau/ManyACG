package entity

import (
	"time"

	"github.com/unvgo/ouid"
)

// PictureVisionResult is the latest successfully committed analysis for a
// picture. PictureObjects are replaced together with this row.
type PictureVisionResult struct {
	PictureID         ouid.OUID `gorm:"primaryKey;type:uuid" json:"picture_id"`
	PipelineVersion   string    `gorm:"type:varchar(128);not null" json:"pipeline_version"`
	SourceFingerprint string    `gorm:"type:text;not null" json:"source_fingerprint"`
	ImageWidth        uint      `gorm:"not null;default:0" json:"image_width"`
	ImageHeight       uint      `gorm:"not null;default:0" json:"image_height"`
	ObjectCount       uint      `gorm:"not null;default:0" json:"object_count"`
	SubjectCount      uint      `gorm:"not null;default:0" json:"subject_count"`
	UnassignedCount   uint      `gorm:"not null;default:0" json:"unassigned_count"`
	AnalyzedAt        time.Time `gorm:"not null" json:"analyzed_at"`

	Picture *Picture `gorm:"foreignKey:PictureID;references:ID;constraint:OnDelete:CASCADE" json:"-"`
}
