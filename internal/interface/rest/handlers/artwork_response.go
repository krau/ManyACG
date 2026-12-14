package handlers

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/interface/rest/utils"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/unvgo/ouid"
)

type ResponseArtworkItem struct {
	ID          string            `json:"id"`
	CreatedAt   string            `json:"created_at"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	SourceURL   string            `json:"source_url"`
	R18         bool              `json:"r18"`
	LikeCount   uint              `json:"like_count"`
	Tags        []string          `json:"tags"`
	Artist      ResponseArtist    `json:"artist"`
	SourceType  shared.SourceType `json:"source_type"`
	Pictures    []ResponsePicture `json:"pictures"`
}

type ResponseArtist struct {
	ID       string            `json:"id" bson:"_id"`
	Name     string            `json:"name" bson:"name"`
	Type     shared.SourceType `json:"type" bson:"type"`
	UID      string            `json:"uid" bson:"uid"`
	Username string            `json:"username" bson:"username"`
}

type ResponsePicture struct {
	ID          string                     `json:"id"`
	Width       uint                       `json:"width"`
	Height      uint                       `json:"height"`
	Index       uint                       `json:"index"`
	Hash        string                     `json:"hash"`
	ThumbHash   string                     `json:"thumb_hash"`
	FileName    string                     `json:"file_name"`
	MessageID   int                        `json:"message_id"`
	Thumbnail   string                     `json:"thumbnail"`
	Regular     string                     `json:"regular"`
	Annotations ResponsePictureAnnotations `json:"annotations"`
}

type ResponsePictureAnnotations struct {
	SchemaVersion   string                   `json:"schema_version"`
	PipelineVersion string                   `json:"pipeline_version"`
	Status          string                   `json:"status"`
	CoordinateSpace string                   `json:"coordinate_space"`
	AnalyzedAt      *string                  `json:"analyzed_at"`
	Width           uint                     `json:"width"`
	Height          uint                     `json:"height"`
	Counts          ResponseAnnotationCounts `json:"counts"`
	ObjectsIncluded bool                     `json:"objects_included"`
	Objects         *[]ResponseObject        `json:"objects,omitempty"`
}

type ResponseAnnotationCounts struct {
	Total           int            `json:"total"`
	SubjectCount    int            `json:"subject_count"`
	UnassignedCount int            `json:"unassigned_count"`
	ByKind          map[string]int `json:"by_kind,omitempty"`
	ByLabel         map[string]int `json:"by_label,omitempty"`
	ByDetector      map[string]int `json:"by_detector,omitempty"`
}

type ResponseObject struct {
	ID           string             `json:"id"`
	Kind         string             `json:"kind"`
	Label        string             `json:"label"`
	DisplayName  string             `json:"display_name"`
	Detector     string             `json:"detector"`
	Model        string             `json:"model"`
	Side         string             `json:"side"`
	Exposure     string             `json:"exposure"`
	SubjectIndex int                `json:"subject_index"`
	Confidence   float64            `json:"confidence"`
	BBox         ResponseObjectBBox `json:"bbox"`
	Attributes   map[string]any     `json:"attributes"`
}

type ResponseObjectBBox struct {
	Normalized ResponseRectangle `json:"normalized"`
	Pixel      ResponseRectangle `json:"pixel"`
}

type ResponseRectangle struct {
	X1      float64 `json:"x1"`
	Y1      float64 `json:"y1"`
	X2      float64 `json:"x2"`
	Y2      float64 `json:"y2"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
	CenterX float64 `json:"center_x"`
	CenterY float64 `json:"center_y"`
}

func artworksResponseFromEntity(ctx fiber.Ctx, artworks []*entity.Artwork, cfg runtimecfg.RestConfig,
	serv *service.Service, includeObjects bool,
) ([]ResponseArtworkItem, error) {
	pictureIDs := make([]ouid.OUID, 0)
	for _, art := range artworks {
		for _, picture := range art.Pictures {
			pictureIDs = append(pictureIDs, picture.ID)
		}
	}
	objectSets := map[ouid.OUID]*dto.PictureObjectSet{}
	visionAvailable := true
	var err error
	objectSets, err = serv.GetPictureObjectSets(ctx.RequestCtx(), pictureIDs, includeObjects)
	if err != nil {
		log.Warn("load picture annotations failed; returning unavailable summaries", "err", err)
		visionAvailable = false
		objectSets = map[ouid.OUID]*dto.PictureObjectSet{}
	}
	resp := make([]ResponseArtworkItem, 0, len(artworks))
	for _, art := range artworks {
		if len(art.Pictures) == 0 {
			continue
		}
		pics := make([]ResponsePicture, 0, len(art.Pictures))
		for _, pic := range art.Pictures {
			thumb, regular := utils.PictureResponseUrl(ctx, pic, cfg)
			pics = append(pics, ResponsePicture{
				ID:        pic.ID.Hex(),
				Width:     pic.Width,
				Height:    pic.Height,
				Index:     pic.OrderIndex,
				Hash:      pic.Phash,
				ThumbHash: pic.ThumbHash,
				FileName:  serv.PrettyFileName(art, pic),
				MessageID: 0,
				Thumbnail: thumb,
				Regular:   regular,
				Annotations: pictureAnnotationsResponse(
					pic, objectSets[pic.ID], includeObjects, visionAvailable,
				),
			})
		}
		resp = append(resp, ResponseArtworkItem{
			ID:          art.ID.Hex(),
			CreatedAt:   art.CreatedAt.Format("2006-01-02 15:04:05"),
			Title:       art.Title,
			Description: art.Description,
			SourceURL:   art.SourceURL,
			R18:         art.R18,
			LikeCount:   art.LikeCount,
			Tags:        art.GetTags(),
			Artist: ResponseArtist{
				ID:       art.Artist.ID.Hex(),
				Name:     art.Artist.Name,
				Type:     art.Artist.Type,
				UID:      art.Artist.UID,
				Username: art.Artist.Username,
			},
			SourceType: art.SourceType,
			Pictures:   pics,
		})
	}
	return resp, nil
}

func pictureAnnotationsResponse(picture *entity.Picture, set *dto.PictureObjectSet,
	includeObjects, available bool,
) ResponsePictureAnnotations {
	response := ResponsePictureAnnotations{
		SchemaVersion:   entity.VisionObjectsSchemaVersion,
		CoordinateSpace: "normalized-0-1",
		Status:          "unavailable",
		Width:           picture.Width,
		Height:          picture.Height,
	}
	if !available {
		return response
	}
	response.Status = "unprocessed"
	if set == nil {
		if includeObjects {
			objects := []ResponseObject{}
			response.ObjectsIncluded = true
			response.Objects = &objects
			response.Counts.ByKind = map[string]int{}
			response.Counts.ByLabel = map[string]int{}
			response.Counts.ByDetector = map[string]int{}
		}
		return response
	}
	if set.Result != nil {
		response.PipelineVersion = set.Result.PipelineVersion
		if set.Result.ImageWidth > 0 && set.Result.ImageHeight > 0 {
			response.Width = set.Result.ImageWidth
			response.Height = set.Result.ImageHeight
		}
		if !set.Result.AnalyzedAt.IsZero() {
			analyzedAt := set.Result.AnalyzedAt.Format(time.RFC3339)
			response.AnalyzedAt = &analyzedAt
		}
		response.Counts.Total = int(set.Result.ObjectCount)
		response.Counts.SubjectCount = int(set.Result.SubjectCount)
		response.Counts.UnassignedCount = int(set.Result.UnassignedCount)
	}
	switch {
	case set.Task != nil:
		response.Status = set.Task.Status
	case set.Result != nil:
		response.Status = "succeeded"
	}
	if !includeObjects {
		return response
	}
	response.ObjectsIncluded = true
	response.Counts.Total = 0
	response.Counts.SubjectCount = 0
	response.Counts.UnassignedCount = 0
	response.Counts.ByKind = map[string]int{}
	response.Counts.ByLabel = map[string]int{}
	response.Counts.ByDetector = map[string]int{}
	objects := slices.Clone(set.Objects)
	slices.SortStableFunc(objects, func(a, b *entity.PictureObject) int {
		if a.SubjectIndex != b.SubjectIndex {
			return a.SubjectIndex - b.SubjectIndex
		}
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		if a.Confidence != b.Confidence {
			if a.Confidence > b.Confidence {
				return -1
			}
			return 1
		}
		return 0
	})
	subjects := map[int]struct{}{}
	responseObjects := make([]ResponseObject, 0, len(objects))
	for _, object := range objects {
		if object.SubjectIndex >= 0 {
			subjects[object.SubjectIndex] = struct{}{}
		} else {
			response.Counts.UnassignedCount++
		}
		normalized := ResponseRectangle{
			X1: float64(object.X1),
			Y1: float64(object.Y1),
			X2: float64(object.X2),
			Y2: float64(object.Y2),
		}
		normalized = completeRectangle(normalized)
		pixel := ResponseRectangle{
			X1: normalized.X1 * float64(response.Width),
			Y1: normalized.Y1 * float64(response.Height),
			X2: normalized.X2 * float64(response.Width),
			Y2: normalized.Y2 * float64(response.Height),
		}
		pixel = completeRectangle(pixel)
		attributes := object.Attributes.Data()
		if attributes == nil {
			attributes = map[string]any{}
		}
		responseObjects = append(responseObjects, ResponseObject{
			ID:           object.ID.Hex(),
			Kind:         object.Kind,
			Label:        object.Label,
			DisplayName:  object.DisplayName,
			Detector:     object.Detector,
			Model:        object.Model,
			Side:         object.Side,
			Exposure:     object.Exposure,
			SubjectIndex: object.SubjectIndex,
			Confidence:   roundResponseNumber(float64(object.Confidence), 1e6),
			BBox: ResponseObjectBBox{
				Normalized: normalized,
				Pixel:      pixel,
			},
			Attributes: attributes,
		})
		response.Counts.ByKind[object.Kind]++
		response.Counts.ByLabel[object.Label]++
		response.Counts.ByDetector[object.Detector]++
	}
	response.Objects = &responseObjects
	response.Counts.Total = len(objects)
	response.Counts.SubjectCount = len(subjects)
	return response
}

func completeRectangle(rect ResponseRectangle) ResponseRectangle {
	rect.X = rect.X1
	rect.Y = rect.Y1
	rect.Width = math.Max(0, roundResponseNumber(rect.X2-rect.X1, 1e6))
	rect.Height = math.Max(0, roundResponseNumber(rect.Y2-rect.Y1, 1e6))
	rect.CenterX = roundResponseNumber(rect.X1+rect.Width/2, 1e6)
	rect.CenterY = roundResponseNumber(rect.Y1+rect.Height/2, 1e6)
	rect.X1 = roundResponseNumber(rect.X1, 1e6)
	rect.Y1 = roundResponseNumber(rect.Y1, 1e6)
	rect.X2 = roundResponseNumber(rect.X2, 1e6)
	rect.Y2 = roundResponseNumber(rect.Y2, 1e6)
	rect.X = rect.X1
	rect.Y = rect.Y1
	return rect
}

func roundResponseNumber(value float64, scale float64) float64 {
	return math.Round(value*scale) / scale
}
