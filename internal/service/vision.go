package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"time"

	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/krau/ManyACG/internal/infra/visionqueue"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/pkg/osutil"
	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
)

func (s *Service) VisionPipelineVersion() string {
	if s.vision == nil || !s.vision.Enabled() {
		return ""
	}
	return s.vision.PipelineVersion()
}

func (s *Service) VisionEnabled() bool {
	return s.vision != nil && s.vision.Enabled()
}

func (s *Service) VisionQueue() *visionqueue.Queue {
	return s.visionQueue
}

func (s *Service) AnalyzePicture(ctx context.Context, attempt visionqueue.Attempt) (int, error) {
	if s.vision == nil || !s.vision.Enabled() {
		return 0, vision.ErrNotEnabled
	}
	picture, err := s.repos.Picture().GetPictureByID(ctx, attempt.PictureID)
	if err != nil {
		return 0, err
	}
	currentFingerprint := repo.VisionSourceFingerprint(picture.Phash, picture.Original)
	if currentFingerprint != attempt.SourceFingerprint {
		if s.visionQueue != nil {
			s.visionQueue.Enqueue(visionqueue.Source{
				PictureID:         attempt.PictureID,
				PipelineVersion:   attempt.PipelineVersion,
				SourceFingerprint: currentFingerprint,
			})
		}
		return 0, repo.ErrVisionResultStale
	}

	file, err := s.openPictureForVision(ctx, picture)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	if _, err := file.Seek(0, 0); err != nil {
		return 0, err
	}
	imageConfig, _, err := image.DecodeConfig(file)
	if err != nil {
		return 0, fmt.Errorf("decode picture config: %w", err)
	}
	if s.visionMaxSourcePixels > 0 &&
		uint64(imageConfig.Width)*uint64(imageConfig.Height) > s.visionMaxSourcePixels {
		return 0, fmt.Errorf("picture is too large for object detection: %dx%d",
			imageConfig.Width, imageConfig.Height)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return 0, err
	}
	img, _, err := image.Decode(file)
	if err != nil {
		return 0, fmt.Errorf("decode picture: %w", err)
	}
	detections, err := s.vision.Analyze(ctx, img)
	if err != nil {
		return 0, err
	}

	objects := make([]entity.CompactVisionObject, 0, len(detections))
	model := ""
	for _, detection := range detections {
		if model == "" {
			model = detection.Model
		}
		objects = append(objects, entity.CompactVisionObject{
			ClassID:      detection.ClassID,
			SubjectIndex: int16(detection.SubjectIndex),
			Confidence:   float32(detection.Confidence),
			X1:           float32(detection.BBox.X1),
			Y1:           float32(detection.BBox.Y1),
			X2:           float32(detection.BBox.X2),
			Y2:           float32(detection.BBox.Y2),
		})
	}
	imgW, imgH := picture.Width, picture.Height
	if imgW == 0 || imgH == 0 {
		imgW = uint(img.Bounds().Dx())
		imgH = uint(img.Bounds().Dy())
	}
	result := &entity.PictureVisionResult{
		Model:       model,
		ImageWidth:  imgW,
		ImageHeight: imgH,
	}
	if err := s.repos.Vision().CompletePictureAnalysis(
		ctx, attempt.PictureID, attempt.PipelineVersion, attempt.SourceFingerprint, result, objects,
	); err != nil {
		if errors.Is(err, repo.ErrVisionResultStale) && s.visionQueue != nil {
			if latest, getErr := s.repos.Picture().GetPictureByID(ctx, attempt.PictureID); getErr == nil {
				latestFingerprint := repo.VisionSourceFingerprint(latest.Phash, latest.Original)
				if latestFingerprint != attempt.SourceFingerprint {
					s.visionQueue.Enqueue(visionqueue.Source{
						PictureID:         attempt.PictureID,
						PipelineVersion:   attempt.PipelineVersion,
						SourceFingerprint: latestFingerprint,
					})
				}
			}
		}
		return 0, err
	}
	return len(objects), nil
}

// openPictureForVision prefers the locally stored Regular rendition (typically
// ~1200-2500px WebP, well above the 640px model input) to avoid downloading
// multi-megabyte originals from Telegram/remote storage, falling back to
// Original only when Regular is unavailable.
func (s *Service) openPictureForVision(ctx context.Context, picture *entity.Picture) (*osutil.File, error) {
	storageInfo := picture.StorageInfo.Data()
	if detail := storageInfo.Regular; detail != nil {
		if f, err := s.StorageGetFile(ctx, *detail); err == nil {
			return f, nil
		}
	}
	if detail := storageInfo.Original; detail != nil {
		return s.StorageGetFile(ctx, *detail)
	}
	return s.DownloadOriginFile(ctx, picture.Original)
}

func (s *Service) GetPictureObjectSets(ctx context.Context, pictureIDs []ouid.OUID, includeObjects bool) (map[ouid.OUID]*dto.PictureObjectSet, error) {
	result := make(map[ouid.OUID]*dto.PictureObjectSet, len(pictureIDs))
	if len(pictureIDs) == 0 {
		return result, nil
	}
	results, err := s.repos.Vision().GetPictureVisionResultsByPictureIDs(ctx, pictureIDs, includeObjects)
	if err != nil {
		return nil, err
	}
	var tasks map[ouid.OUID]visionqueue.Snapshot
	if s.visionQueue != nil {
		tasks = s.visionQueue.Snapshots(pictureIDs)
	}
	for pictureID, snapshot := range tasks {
		result[pictureID] = &dto.PictureObjectSet{
			Task: &dto.VisionTaskStatus{
				Status:    string(snapshot.Status),
				Attempts:  snapshot.Attempts,
				LastError: snapshot.LastError,
			},
		}
	}
	for _, visionResult := range results {
		set := result[visionResult.PictureID]
		if set == nil {
			set = &dto.PictureObjectSet{}
			result[visionResult.PictureID] = set
		}
		set.Result = visionResult
		if includeObjects && len(visionResult.Objects) > 0 {
			decoded, err := entity.DecodeCompactObjects(visionResult.Objects)
			if err != nil {
				return nil, err
			}
			set.Objects = decoded
		}
	}
	return result, nil
}

func (s *Service) EnqueueVisionArtworkPictures(_ context.Context, pictures []dto.PictureEventItem) error {
	if s.visionQueue == nil || !s.VisionEnabled() || len(pictures) == 0 {
		return nil
	}
	sources := make([]visionqueue.Source, 0, len(pictures))
	for _, picture := range pictures {
		sources = append(sources, visionqueue.Source{
			PictureID:         picture.ID,
			PipelineVersion:   s.VisionPipelineVersion(),
			SourceFingerprint: repo.VisionSourceFingerprint(picture.Phash, picture.Original),
		})
	}
	s.visionQueue.EnqueueMany(sources)
	return nil
}

func (s *Service) CancelVisionPictures(pictureIDs []ouid.OUID) {
	if s.visionQueue == nil {
		return
	}
	for _, pictureID := range pictureIDs {
		s.visionQueue.Cancel(pictureID)
	}
}

func (s *Service) BackfillVisionPictures(ctx context.Context, after ouid.OUID, limit int) (int, ouid.OUID, error) {
	if !s.VisionEnabled() || s.visionQueue == nil {
		return 0, ouid.OUID{}, nil
	}
	sources, next, err := s.repos.Vision().GetVisionPictureSources(
		ctx, s.VisionPipelineVersion(), after, limit,
	)
	if err != nil {
		return 0, ouid.OUID{}, err
	}
	queueSources := make([]visionqueue.Source, 0, len(sources))
	for _, source := range sources {
		queueSources = append(queueSources, visionqueue.Source{
			PictureID:         source.PictureID,
			PipelineVersion:   s.VisionPipelineVersion(),
			SourceFingerprint: source.SourceFingerprint,
		})
	}
	s.visionQueue.EnqueueMany(queueSources)
	return len(sources), next, nil
}

type VisionInspectObject struct {
	ClassID      uint8      `json:"class_id"`
	Label        string     `json:"label"`
	DisplayName  string     `json:"display_name"`
	SubjectIndex int        `json:"subject_index"`
	Confidence   float32    `json:"confidence"`
	BBox         [4]float32 `json:"bbox"`
}

type VisionInspectResult struct {
	PipelineVersion string                `json:"pipeline_version"`
	Model           string                `json:"model,omitempty"`
	Width           int                   `json:"width"`
	Height          int                   `json:"height"`
	DurationMS      int64                 `json:"duration_ms"`
	Total           int                   `json:"total"`
	Subjects        int                   `json:"subjects"`
	ByLabel         map[string]int        `json:"by_label"`
	Objects         []VisionInspectObject `json:"objects"`
	VisualJPEG      []byte                `json:"-"`
}

// InspectVisionImage runs object detection and renders a visualization JPEG
// using the given vision engine without writing anything to the database.
func InspectVisionImage(ctx context.Context, engine vision.Engine, img image.Image) (*VisionInspectResult, error) {
	if engine == nil || !engine.Enabled() {
		return nil, vision.ErrNotEnabled
	}
	started := time.Now()
	detections, err := engine.Analyze(ctx, img)
	if err != nil {
		return nil, err
	}
	durationMS := time.Since(started).Milliseconds()

	visualJPEG, err := vision.EncodeVisualizationJPEG(img, detections)
	if err != nil {
		return nil, fmt.Errorf("render visualization: %w", err)
	}

	subjects := make(map[int]struct{}, 4)
	byLabel := make(map[string]int, 8)
	objects := make([]VisionInspectObject, 0, len(detections))
	model := ""
	round4 := func(v float64) float32 {
		return float32(math.Round(v*1e4) / 1e4)
	}
	for _, d := range detections {
		if model == "" {
			model = d.Model
		}
		if d.SubjectIndex >= 0 {
			subjects[d.SubjectIndex] = struct{}{}
		}
		byLabel[d.Label]++
		objects = append(objects, VisionInspectObject{
			ClassID:      d.ClassID,
			Label:        d.Label,
			DisplayName:  d.DisplayName,
			SubjectIndex: d.SubjectIndex,
			Confidence:   round4(d.Confidence),
			BBox: [4]float32{
				round4(d.BBox.X1),
				round4(d.BBox.Y1),
				round4(d.BBox.X2),
				round4(d.BBox.Y2),
			},
		})
	}
	bounds := img.Bounds()
	return &VisionInspectResult{
		PipelineVersion: engine.PipelineVersion(),
		Model:           model,
		Width:           bounds.Dx(),
		Height:          bounds.Dy(),
		DurationMS:      durationMS,
		Total:           len(objects),
		Subjects:        len(subjects),
		ByLabel:         byLabel,
		Objects:         objects,
		VisualJPEG:      visualJPEG,
	}, nil
}

// InspectVisionImageBytes decodes raw image bytes, runs inference, and renders
// a bounding-box visualization JPEG.
func (s *Service) InspectVisionImageBytes(ctx context.Context, data []byte) (*VisionInspectResult, error) {
	if s.vision == nil || !s.vision.Enabled() {
		return nil, vision.ErrNotEnabled
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image config: %w", err)
	}
	if s.visionMaxSourcePixels > 0 &&
		uint64(cfg.Width)*uint64(cfg.Height) > s.visionMaxSourcePixels {
		return nil, fmt.Errorf("image is too large for object detection: %dx%d", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return InspectVisionImage(ctx, s.vision, img)
}
