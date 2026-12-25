package handlers

import (
	"math"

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

// ResponsePictureAnnotations is embedded inside ResponsePicture only when
// objects are explicitly requested (e.g. GET /artwork/:id?include_objects=true).
type ResponsePictureAnnotations struct {
	Total    int              `json:"total"`
	Subjects int              `json:"subjects"`
	Labels   []string         `json:"labels"`
	Objects  []ResponseObject `json:"objects"`
}

// ResponsePictureObjects is returned by the standalone GET /picture/objects/:id
// endpoint, including canonical image dimensions.
type ResponsePictureObjects struct {
	Width    uint             `json:"width"`
	Height   uint             `json:"height"`
	Total    int              `json:"total"`
	Subjects int              `json:"subjects"`
	Labels   []string         `json:"labels"`
	Objects  []ResponseObject `json:"objects"`
}

// ResponseObject is the public REST representation of a detected object.
// BBox is [x1, y1, x2, y2] normalized to [0, 1].
type ResponseObject struct {
	Label      string     `json:"label"`
	Subject    *int       `json:"subject,omitempty"`
	Confidence float32    `json:"confidence"`
	BBox       [4]float32 `json:"bbox"`
}

func artworksResponseFromEntity(ctx fiber.Ctx, artworks []*entity.Artwork, cfg runtimecfg.RestConfig,
	serv *service.Service, includeObjects bool,
) ([]ResponseArtworkItem, error) {
	var objectSets map[ouid.OUID]*dto.PictureObjectSet
	if includeObjects {
		pictureIDs := make([]ouid.OUID, 0)
		for _, art := range artworks {
			for _, picture := range art.Pictures {
				pictureIDs = append(pictureIDs, picture.ID)
			}
		}
		var err error
		objectSets, err = serv.GetPictureObjectSets(ctx.RequestCtx(), pictureIDs, true)
		if err != nil {
			log.Warn("load picture annotations failed; omitting annotations", "err", err)
			objectSets = nil
		}
	}
	resp := make([]ResponseArtworkItem, 0, len(artworks))
	for _, art := range artworks {
		if len(art.Pictures) == 0 {
			continue
		}
		pics := make([]ResponsePicture, 0, len(art.Pictures))
		for _, pic := range art.Pictures {
			thumb, regular := utils.PictureResponseUrl(ctx, pic, cfg)
			var annotations *ResponsePictureAnnotations
			if includeObjects && objectSets != nil {
				annotations = pictureAnnotationsResponse(objectSets[pic.ID])
			}
			pics = append(pics, ResponsePicture{
				ID:          pic.ID.Hex(),
				Width:       pic.Width,
				Height:      pic.Height,
				Index:       pic.OrderIndex,
				Hash:        pic.Phash,
				ThumbHash:   pic.ThumbHash,
				FileName:    serv.PrettyFileName(art, pic),
				MessageID:   0,
				Thumbnail:   thumb,
				Regular:     regular,
				Annotations: annotations,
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

// artworkResponseFromEntity converts a single artwork for admin responses without omitting
// video/ugoira-only artworks that have zero pictures.
func artworkResponseFromEntity(ctx fiber.Ctx, art *entity.Artwork, cfg runtimecfg.RestConfig,
	serv *service.Service, includeObjects bool,
) *ResponseArtworkItem {
	if art == nil {
		return nil
	}
	var objectSets map[ouid.OUID]*dto.PictureObjectSet
	if includeObjects && len(art.Pictures) > 0 {
		pictureIDs := make([]ouid.OUID, 0, len(art.Pictures))
		for _, picture := range art.Pictures {
			pictureIDs = append(pictureIDs, picture.ID)
		}
		var err error
		objectSets, err = serv.GetPictureObjectSets(ctx.RequestCtx(), pictureIDs, true)
		if err != nil {
			log.Warn("load picture annotations failed; omitting annotations", "err", err)
			objectSets = nil
		}
	}
	pics := make([]ResponsePicture, 0, len(art.Pictures))
	for _, pic := range art.Pictures {
		thumb, regular := utils.PictureResponseUrl(ctx, pic, cfg)
		var annotations *ResponsePictureAnnotations
		if includeObjects && objectSets != nil {
			annotations = pictureAnnotationsResponse(objectSets[pic.ID])
		}
		pics = append(pics, ResponsePicture{
			ID:          pic.ID.Hex(),
			Width:       pic.Width,
			Height:      pic.Height,
			Index:       pic.OrderIndex,
			Hash:        pic.Phash,
			ThumbHash:   pic.ThumbHash,
			FileName:    serv.PrettyFileName(art, pic),
			MessageID:   0,
			Thumbnail:   thumb,
			Regular:     regular,
			Annotations: annotations,
		})
	}
	var artist ResponseArtist
	if art.Artist != nil {
		artist = ResponseArtist{
			ID:       art.Artist.ID.Hex(),
			Name:     art.Artist.Name,
			Type:     art.Artist.Type,
			UID:      art.Artist.UID,
			Username: art.Artist.Username,
		}
	}
	return &ResponseArtworkItem{
		ID:          art.ID.Hex(),
		CreatedAt:   art.CreatedAt.Format("2006-01-02 15:04:05"),
		Title:       art.Title,
		Description: art.Description,
		SourceURL:   art.SourceURL,
		R18:         art.R18,
		LikeCount:   art.LikeCount,
		Tags:        art.GetTags(),
		Artist:      artist,
		SourceType:  art.SourceType,
		Pictures:    pics,
	}
}

func pictureAnnotationsResponse(set *dto.PictureObjectSet) *ResponsePictureAnnotations {
	if set == nil || set.Result == nil {
		return nil
	}
	objects, labels := buildResponseObjects(set.Result, set.Objects)
	return &ResponsePictureAnnotations{
		Total:    int(set.Result.ObjectCount),
		Subjects: int(set.Result.SubjectCount),
		Labels:   labels,
		Objects:  objects,
	}
}

func pictureObjectsResponse(picture *entity.Picture, set *dto.PictureObjectSet) ResponsePictureObjects {
	response := ResponsePictureObjects{
		Width:   picture.Width,
		Height:  picture.Height,
		Labels:  []string{},
		Objects: []ResponseObject{},
	}
	if set == nil || set.Result == nil {
		return response
	}
	if set.Result.ImageWidth > 0 && set.Result.ImageHeight > 0 {
		response.Width = set.Result.ImageWidth
		response.Height = set.Result.ImageHeight
	}
	objects, labels := buildResponseObjects(set.Result, set.Objects)
	response.Total = int(set.Result.ObjectCount)
	response.Subjects = int(set.Result.SubjectCount)
	response.Labels = labels
	response.Objects = objects
	return response
}

func buildResponseObjects(result *entity.PictureVisionResult, objects []entity.CompactVisionObject) ([]ResponseObject, []string) {
	mask := result.ClassMask
	if mask == 0 && len(objects) > 0 {
		mask = entity.ComputeClassMask(objects)
	}
	labels := vision.LabelsForClassMask(mask)
	responseObjects := make([]ResponseObject, len(objects))
	for i, object := range objects {
		label, _ := vision.ClassMeta(object.ClassID)
		var subject *int
		if object.SubjectIndex >= 0 {
			s := int(object.SubjectIndex)
			subject = &s
		}
		responseObjects[i] = ResponseObject{
			Label:      label,
			Subject:    subject,
			Confidence: roundFloat32(object.Confidence, 1e4),
			BBox: [4]float32{
				roundFloat32(object.X1, 1e4),
				roundFloat32(object.Y1, 1e4),
				roundFloat32(object.X2, 1e4),
				roundFloat32(object.Y2, 1e4),
			},
		}
	}
	return responseObjects, labels
}

func roundFloat32(value float32, scale float64) float32 {
	return float32(math.Round(float64(value)*scale) / scale)
}
