package handlers

import (
	"math"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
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
	ID          string                      `json:"id"`
	Width       uint                        `json:"width"`
	Height      uint                        `json:"height"`
	Index       uint                        `json:"index"`
	Hash        string                      `json:"hash"`
	ThumbHash   string                      `json:"thumb_hash"`
	FileName    string                      `json:"file_name"`
	MessageID   int                         `json:"message_id"`
	Thumbnail   string                      `json:"thumbnail"`
	Regular     string                      `json:"regular"`
	Annotations *ResponsePictureAnnotations `json:"annotations,omitempty"`
}

type ResponsePictureAnnotations struct {
	PipelineVersion string                   `json:"pipeline_version,omitempty"`
	Model           string                   `json:"model,omitempty"`
	Status          string                   `json:"status"`
	AnalyzedAt      *string                  `json:"analyzed_at,omitempty"`
	Width           uint                     `json:"width,omitempty"`
	Height          uint                     `json:"height,omitempty"`
	Counts          ResponseAnnotationCounts `json:"counts"`
	ObjectsIncluded bool                     `json:"objects_included"`
	Objects         *[]ResponseObject        `json:"objects,omitempty"`
}

type ResponseAnnotationCounts struct {
	Total           int            `json:"total"`
	SubjectCount    int            `json:"subject_count"`
	UnassignedCount int            `json:"unassigned_count"`
	ByLabel         map[string]int `json:"by_label,omitempty"`
}

// ResponseObject is the compact REST representation of a detected object.
// BBox is [x1, y1, x2, y2] normalized to [0, 1].
type ResponseObject struct {
	ClassID      uint8      `json:"class_id"`
	Label        string     `json:"label"`
	DisplayName  string     `json:"display_name"`
	SubjectIndex int        `json:"subject_index"`
	Confidence   float32    `json:"confidence"`
	BBox         [4]float32 `json:"bbox"`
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
	visionAvailable := true
	objectSets, err := serv.GetPictureObjectSets(ctx.RequestCtx(), pictureIDs, includeObjects)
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
) *ResponsePictureAnnotations {
	if !available {
		return &ResponsePictureAnnotations{
			Status: "unavailable",
			Width:  picture.Width,
			Height: picture.Height,
		}
	}
	if set == nil {
		if !includeObjects {
			return nil
		}
		empty := []ResponseObject{}
		return &ResponsePictureAnnotations{
			Status:          "unprocessed",
			Width:           picture.Width,
			Height:          picture.Height,
			ObjectsIncluded: true,
			Objects:         &empty,
			Counts: ResponseAnnotationCounts{
				ByLabel: map[string]int{},
			},
		}
	}
	response := &ResponsePictureAnnotations{
		Status: "unprocessed",
		Width:  picture.Width,
		Height: picture.Height,
	}
	if set.Result != nil {
		response.PipelineVersion = set.Result.PipelineVersion
		response.Model = set.Result.Model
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
	byLabel := make(map[string]int, 8)
	responseObjects := make([]ResponseObject, len(set.Objects))
	for i, object := range set.Objects {
		label, displayName := vision.ClassMeta(object.ClassID)
		responseObjects[i] = ResponseObject{
			ClassID:      object.ClassID,
			Label:        label,
			DisplayName:  displayName,
			SubjectIndex: int(object.SubjectIndex),
			Confidence:   roundFloat32(object.Confidence, 1e4),
			BBox: [4]float32{
				roundFloat32(object.X1, 1e4),
				roundFloat32(object.Y1, 1e4),
				roundFloat32(object.X2, 1e4),
				roundFloat32(object.Y2, 1e4),
			},
		}
		byLabel[label]++
	}
	response.Objects = &responseObjects
	response.Counts.ByLabel = byLabel
	return response
}

func roundFloat32(value float32, scale float64) float32 {
	return float32(math.Round(float64(value)*scale) / scale)
}
