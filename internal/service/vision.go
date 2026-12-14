package service

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/krau/ManyACG/internal/infra/visionqueue"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/pkg/osutil"
	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
	"gorm.io/datatypes"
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

	file, err := s.openPictureOriginal(ctx, picture)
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

	objects := make([]*entity.PictureObject, 0, len(detections))
	for _, detection := range detections {
		attributes := detection.Attributes
		if attributes == nil {
			attributes = map[string]any{}
		}
		objects = append(objects, &entity.PictureObject{
			PictureID:    attempt.PictureID,
			Detector:     detection.Detector,
			Model:        detection.Model,
			Label:        detection.Label,
			Kind:         detection.Kind,
			DisplayName:  detection.DisplayName,
			Side:         detection.Side,
			Exposure:     detection.Exposure,
			SubjectIndex: detection.SubjectIndex,
			Confidence:   float32(detection.Confidence),
			X1:           float32(detection.BBox.X1),
			Y1:           float32(detection.BBox.Y1),
			X2:           float32(detection.BBox.X2),
			Y2:           float32(detection.BBox.Y2),
			Attributes:   datatypes.NewJSONType(attributes),
		})
	}
	result := &entity.PictureVisionResult{
		ImageWidth:  uint(img.Bounds().Dx()),
		ImageHeight: uint(img.Bounds().Dy()),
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

func (s *Service) openPictureOriginal(ctx context.Context, picture *entity.Picture) (*osutil.File, error) {
	if detail := picture.StorageInfo.Data().Original; detail != nil {
		return s.StorageGetFile(ctx, *detail)
	}
	return s.DownloadOriginFile(ctx, picture.Original)
}

func (s *Service) GetPictureObjectSets(ctx context.Context, pictureIDs []ouid.OUID, includeObjects bool) (map[ouid.OUID]*dto.PictureObjectSet, error) {
	result := make(map[ouid.OUID]*dto.PictureObjectSet, len(pictureIDs))
	if len(pictureIDs) == 0 {
		return result, nil
	}
	results, err := s.repos.Vision().GetPictureVisionResultsByPictureIDs(ctx, pictureIDs)
	if err != nil {
		return nil, err
	}
	var objects []*entity.PictureObject
	if includeObjects {
		objects, err = s.repos.Vision().GetPictureObjectsByPictureIDs(ctx, pictureIDs)
		if err != nil {
			return nil, err
		}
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
	}
	for _, object := range objects {
		set := result[object.PictureID]
		if set == nil {
			set = &dto.PictureObjectSet{}
			result[object.PictureID] = set
		}
		set.Objects = append(set.Objects, object)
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

func (s *Service) VisionDetectors() []string {
	if s.vision == nil {
		return nil
	}
	if detectorSource, ok := s.vision.(interface{ LoadedDetectors() []string }); ok {
		return detectorSource.LoadedDetectors()
	}
	return nil
}
