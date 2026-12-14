package entity

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/unvgo/ouid"
)

const (
	VisionObjectsBinaryVersion uint8 = 1
	visionCompactObjectBytes         = 13 // 1(classID) + 2(subjectIndex) + 2(conf) + 8(bbox)
)

// CompactVisionObject is the decoded in-memory representation of a single
// detected object stored inside PictureVisionResult.Objects.
type CompactVisionObject struct {
	ClassID      uint8
	SubjectIndex int16
	Confidence   float32
	X1           float32
	Y1           float32
	X2           float32
	Y2           float32
}

// PictureVisionResult stores the latest committed object-detection analysis for
// a picture, with all detected objects packed in a compact binary blob.
type PictureVisionResult struct {
	PictureID         ouid.OUID `gorm:"primaryKey;type:uuid" json:"picture_id"`
	PipelineVersion   string    `gorm:"type:varchar(64);not null" json:"pipeline_version"`
	Model             string    `gorm:"type:varchar(64);not null;default:''" json:"model"`
	SourceFingerprint string    `gorm:"type:text;not null" json:"source_fingerprint"`
	ImageWidth        uint      `gorm:"not null;default:0" json:"image_width"`
	ImageHeight       uint      `gorm:"not null;default:0" json:"image_height"`
	ObjectCount       uint16    `gorm:"not null;default:0" json:"object_count"`
	SubjectCount      uint16    `gorm:"not null;default:0" json:"subject_count"`
	UnassignedCount   uint16    `gorm:"not null;default:0" json:"unassigned_count"`
	ClassMask         uint32    `gorm:"not null;default:0;index:idx_picture_vision_class_mask" json:"class_mask"`
	AnalyzedAt        time.Time `gorm:"not null" json:"analyzed_at"`
	Objects           []byte    `gorm:"type:bytea" json:"-"`

	Picture *Picture `gorm:"foreignKey:PictureID;references:ID;constraint:OnDelete:CASCADE" json:"-"`
}

// ComputeClassMask returns a 32-bit bitmask with bit ClassID set for each
// detected object present in objects.
func ComputeClassMask(objects []CompactVisionObject) uint32 {
	var mask uint32
	for _, obj := range objects {
		if obj.ClassID < 32 {
			mask |= 1 << obj.ClassID
		}
	}
	return mask
}

// ClassMaskForIDs builds a 32-bit bitmask from one or more class IDs.
func ClassMaskForIDs(classIDs ...uint8) uint32 {
	var mask uint32
	for _, id := range classIDs {
		if id < 32 {
			mask |= 1 << id
		}
	}
	return mask
}

func quantizeUnit(v float32) uint16 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return math.MaxUint16
	}
	return uint16(math.Round(float64(v) * math.MaxUint16))
}

func dequantizeUnit(v uint16) float32 {
	return float32(v) / math.MaxUint16
}

// EncodeCompactObjects packs sorted objects into a compact versioned byte slice
// (1-byte header + 13 bytes per object).
func EncodeCompactObjects(objects []CompactVisionObject) []byte {
	if len(objects) == 0 {
		return nil
	}
	buf := make([]byte, 1+len(objects)*visionCompactObjectBytes)
	buf[0] = VisionObjectsBinaryVersion
	offset := 1
	for _, obj := range objects {
		buf[offset] = obj.ClassID
		binary.LittleEndian.PutUint16(buf[offset+1:offset+3], uint16(obj.SubjectIndex))
		binary.LittleEndian.PutUint16(buf[offset+3:offset+5], quantizeUnit(obj.Confidence))
		binary.LittleEndian.PutUint16(buf[offset+5:offset+7], quantizeUnit(obj.X1))
		binary.LittleEndian.PutUint16(buf[offset+7:offset+9], quantizeUnit(obj.Y1))
		binary.LittleEndian.PutUint16(buf[offset+9:offset+11], quantizeUnit(obj.X2))
		binary.LittleEndian.PutUint16(buf[offset+11:offset+13], quantizeUnit(obj.Y2))
		offset += visionCompactObjectBytes
	}
	return buf
}

// DecodeCompactObjects unpacks the binary blob stored in PictureVisionResult.Objects.
func DecodeCompactObjects(data []byte) ([]CompactVisionObject, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if data[0] != VisionObjectsBinaryVersion {
		return nil, fmt.Errorf("unsupported vision objects binary version %d", data[0])
	}
	payload := data[1:]
	if len(payload)%visionCompactObjectBytes != 0 {
		return nil, fmt.Errorf("corrupted vision objects payload length %d", len(payload))
	}
	count := len(payload) / visionCompactObjectBytes
	out := make([]CompactVisionObject, count)
	offset := 0
	for i := range count {
		out[i] = CompactVisionObject{
			ClassID:      payload[offset],
			SubjectIndex: int16(binary.LittleEndian.Uint16(payload[offset+1 : offset+3])),
			Confidence:   dequantizeUnit(binary.LittleEndian.Uint16(payload[offset+3 : offset+5])),
			X1:           dequantizeUnit(binary.LittleEndian.Uint16(payload[offset+5 : offset+7])),
			Y1:           dequantizeUnit(binary.LittleEndian.Uint16(payload[offset+7 : offset+9])),
			X2:           dequantizeUnit(binary.LittleEndian.Uint16(payload[offset+9 : offset+11])),
			Y2:           dequantizeUnit(binary.LittleEndian.Uint16(payload[offset+11 : offset+13])),
		}
		offset += visionCompactObjectBytes
	}
	return out, nil
}
