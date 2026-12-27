package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
)

type ArtworkPatchRequest struct {
	Title       *string
	Description *string
	R18         *bool
	Tags        *[]string // replaces existing tags when non-nil
	AddTags     []string
	RemoveTags  []string
}

type ArtworkManageResult struct {
	Artwork  *entity.Artwork
	Warnings []string
}

// PatchArtwork updates an existing artwork's metadata and refreshes the channel caption when available.
func (s *Service) PatchArtwork(ctx context.Context, id ouid.OUID, req ArtworkPatchRequest) (*ArtworkManageResult, error) {
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}

	patchMap := make(map[string]any)
	captionChanged := false

	if req.Title != nil {
		patchMap["title"] = strings.TrimSpace(*req.Title)
		captionChanged = true
	}
	if req.Description != nil {
		patchMap["description"] = *req.Description
		captionChanged = true
	}
	if req.R18 != nil {
		patchMap["r18"] = *req.R18
	}
	updateTags := req.Tags != nil || len(req.AddTags) > 0 || len(req.RemoveTags) > 0
	var finalTags []string
	if updateTags {
		var baseTags []string
		if req.Tags != nil {
			baseTags = append(baseTags, (*req.Tags)...)
		} else {
			for _, t := range aw.Tags {
				baseTags = append(baseTags, t.Name)
			}
		}
		baseTags = append(baseTags, req.AddTags...)
		removeSet := make(map[string]struct{}, len(req.RemoveTags))
		for _, t := range req.RemoveTags {
			cleaned := strings.TrimPrefix(strings.TrimSpace(t), "#")
			if cleaned != "" {
				removeSet[cleaned] = struct{}{}
			}
		}
		seen := make(map[string]struct{}, len(baseTags))
		finalTags = make([]string, 0, len(baseTags))
		for _, raw := range baseTags {
			tag := strings.TrimPrefix(strings.TrimSpace(raw), "#")
			if tag == "" {
				continue
			}
			if _, drop := removeSet[tag]; drop {
				continue
			}
			if _, dup := seen[tag]; dup {
				continue
			}
			seen[tag] = struct{}{}
			finalTags = append(finalTags, tag)
		}
		captionChanged = true
	}

	if len(patchMap) > 0 || updateTags {
		if err := s.repos.Transaction(ctx, func(repos repo.Repositories) error {
			if len(patchMap) > 0 {
				if err := repos.Artwork().UpdateArtworkByMap(ctx, id, patchMap); err != nil {
					return oops.Wrapf(err, "update artwork fields")
				}
			}
			if updateTags {
				if err := updateArtworkTagsTx(ctx, repos, id, finalTags); err != nil {
					return oops.Wrapf(err, "update artwork tags")
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	updated, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &ArtworkManageResult{Artwork: updated}
	if captionChanged && s.ChannelPublisherAvailable() {
		if err := s.ChannelPublisher().RefreshCaption(ctx, updated); err != nil && !errors.Is(err, errs.ErrArtworkNotInChannel) {
			log.Warn("failed to refresh channel caption after patch", "artwork_id", id, "err", err)
			res.Warnings = append(res.Warnings, "refresh channel caption failed")
		}
	}
	return res, nil
}

// DeleteArtworkWithFiles deletes an artwork record (and optionally records DeletedRecord),
// atomically resets cached artwork state, and cleans up stored files.
func (s *Service) DeleteArtworkWithFiles(ctx context.Context, id ouid.OUID, recordDeleted bool) ([]string, error) {
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if recordDeleted {
		if err := s.DeleteArtworkByID(ctx, id); err != nil {
			return nil, err
		}
	} else {
		err := s.repos.Transaction(ctx, func(repos repo.Repositories) error {
			if err := repos.Artwork().DeleteArtworkByID(ctx, id); err != nil {
				return err
			}
			return resetCachedArtworkOnDeleteTx(ctx, repos, aw.SourceURL)
		})
		if err != nil {
			return nil, err
		}
	}
	var warnings []string
	if err := s.StorageDeleteArtworkFiles(ctx, aw); err != nil {
		log.Warn("failed to delete artwork storage files", "artwork_id", id, "err", err)
		warnings = append(warnings, "delete artwork storage files failed")
	}
	return warnings, nil
}

// DeleteArtworkPictureWithFiles deletes a single picture belonging to artworkID and removes its storage files.
// When deleting the last picture deletes the whole artwork, all associated media storage files are cleaned up.
func (s *Service) DeleteArtworkPictureWithFiles(ctx context.Context, artworkID, pictureID ouid.OUID) ([]string, error) {
	pic, err := s.GetPictureByID(ctx, pictureID)
	if err != nil {
		return nil, err
	}
	if pic.ArtworkID != artworkID {
		return nil, errs.ErrRecordNotFound
	}
	aw, err := s.GetArtworkByID(ctx, artworkID)
	if err != nil {
		return nil, err
	}
	deletesWholeArtwork := len(aw.Pictures) == 1
	if err := s.DeletePictureByID(ctx, pictureID); err != nil {
		return nil, err
	}
	var warnings []string
	if deletesWholeArtwork {
		if err := s.StorageDeleteArtworkFiles(ctx, aw); err != nil {
			log.Warn("failed to delete artwork storage files after removing last picture", "artwork_id", artworkID, "err", err)
			warnings = append(warnings, "delete artwork storage files failed")
		}
		return warnings, nil
	}
	if err := s.StorageDeleteByInfo(ctx, pic.StorageInfo.Data()); err != nil {
		log.Warn("failed to delete picture storage files", "picture_id", pictureID, "err", err)
		warnings = append(warnings, "delete picture storage files failed")
	}
	return warnings, nil
}

// AutoTagArtworkAndSync runs AI tag prediction on an existing artwork and refreshes its channel caption.
func (s *Service) AutoTagArtworkAndSync(ctx context.Context, id ouid.OUID) (*ArtworkManageResult, error) {
	if err := s.PredictAndUpdateArtworkTags(ctx, id); err != nil {
		return nil, err
	}
	updated, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &ArtworkManageResult{Artwork: updated}
	if s.ChannelPublisherAvailable() {
		if err := s.ChannelPublisher().RefreshCaption(ctx, updated); err != nil && !errors.Is(err, errs.ErrArtworkNotInChannel) {
			log.Warn("failed to refresh channel caption after autotag", "artwork_id", id, "err", err)
			res.Warnings = append(res.Warnings, "refresh channel caption failed")
		}
	}
	return res, nil
}

// RecaptionArtwork refreshes the Telegram channel caption for an existing artwork.
func (s *Service) RecaptionArtwork(ctx context.Context, id ouid.OUID) error {
	if !s.ChannelPublisherAvailable() {
		return errs.ErrChannelUnavailable
	}
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.ChannelPublisher().RefreshCaption(ctx, aw); err != nil {
		if errors.Is(err, errs.ErrChannelUnavailable) || errors.Is(err, errs.ErrArtworkNotInChannel) {
			return err
		}
		return &PublishStageError{
			Stage:   PublishStageTelegramRecaptioning,
			Code:    "telegram_api_failed",
			Message: SanitizeUpstreamError("recaption channel message failed", err),
			Cause:   err,
		}
	}
	return nil
}

// RefreshArtworkCache deletes CachedArtwork for the URL (refusing if currently posting)
// and optionally clears Telegram FileIDs on the posted artwork.
func (s *Service) RefreshArtworkCache(ctx context.Context, rawURL string, clearFileIDs bool) error {
	sourceURL := s.FindSourceURL(rawURL)
	if sourceURL == "" {
		return errs.ErrUnsupportedSource
	}
	if err := s.DeleteCachedArtworkByURL(ctx, sourceURL); err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
		return err
	}
	if !clearFileIDs {
		return nil
	}
	aw, err := s.GetArtworkByURL(ctx, sourceURL)
	if errors.Is(err, errs.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, pic := range aw.Pictures {
		info := pic.TelegramInfo.Data()
		info.ClearFileIDs()
		if err := s.UpdatePictureTelegramInfo(ctx, pic.ID, &info); err != nil {
			return fmt.Errorf("clear telegram file ids for picture %s: %w", pic.ID.Hex(), err)
		}
	}
	for _, u := range aw.UgoiraMetas {
		info := u.TelegramInfo.Data()
		info.ClearFileIDs()
		if err := s.UpdateUgoiraTelegramInfo(ctx, u.ID, &info); err != nil {
			return fmt.Errorf("clear telegram file ids for ugoira %s: %w", u.ID.Hex(), err)
		}
	}
	for _, v := range aw.Videos {
		info := v.TelegramInfo.Data()
		info.ClearFileIDs()
		if err := s.UpdateVideoTelegramInfo(ctx, v.ID, &info); err != nil {
			return fmt.Errorf("clear telegram file ids for video %s: %w", v.ID.Hex(), err)
		}
	}
	return nil
}
