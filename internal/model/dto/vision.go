package dto

import (
	"github.com/krau/ManyACG/internal/model/entity"
)

type PictureObjectSet struct {
	Task    *VisionTaskStatus
	Result  *entity.PictureVisionResult
	Objects []entity.CompactVisionObject
}

type VisionTaskStatus struct {
	Status    string
	Attempts  uint
	LastError string
}
