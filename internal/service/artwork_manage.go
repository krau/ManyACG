package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
	"gorm.io/datatypes"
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

type ArtworkDeleteResult struct {
	Warnings       []string
	Telegram       *TelegramDeleteResult
	ArtworkDeleted bool
}

func normalizeTelegramMessageIDs(ids []int) []int {
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func collectTelegramMessagesByChat(infos []shared.TelegramInfo, filterChatID int64) []TelegramChatDeleteResult {
	byChat := make(map[int64][]int)
	for _, info := range infos {
		if filterChatID != 0 {
			if mid := info.MessageID(filterChatID); mid > 0 {
				byChat[filterChatID] = append(byChat[filterChatID], mid)
			}
			continue
		}
		for chatID, msg := range info.Messages {
			if chatID != 0 && msg.MessageID > 0 {
				byChat[chatID] = append(byChat[chatID], msg.MessageID)
			}
		}
	}
	if len(byChat) == 0 {
		return nil
	}
	chatIDs := make([]int64, 0, len(byChat))
	for chatID := range byChat {
		chatIDs = append(chatIDs, chatID)
	}
	slices.Sort(chatIDs)

	out := make([]TelegramChatDeleteResult, 0, len(chatIDs))
	for _, chatID := range chatIDs {
		ids := normalizeTelegramMessageIDs(byChat[chatID])
		if len(ids) > 0 {
			out = append(out, TelegramChatDeleteResult{
				ChatID:            chatID,
				DeletedMessageIDs: ids,
			})
		}
	}
	return out
}

func collectArtworkTelegramMessages(aw *entity.Artwork, filterChatID int64) []TelegramChatDeleteResult {
	if aw == nil {
		return nil
	}
	infos := make([]shared.TelegramInfo, 0, len(aw.Pictures)+len(aw.UgoiraMetas)+len(aw.Videos))
	for _, pic := range aw.Pictures {
		infos = append(infos, pic.TelegramInfo.Data())
	}
	for _, u := range aw.UgoiraMetas {
		infos = append(infos, u.TelegramInfo.Data())
	}
	for _, v := range aw.Videos {
		infos = append(infos, v.TelegramInfo.Data())
	}
	return collectTelegramMessagesByChat(infos, filterChatID)
}

func collectArtworkFirstMediaChatIDs(aw *entity.Artwork, filterChatID int64) []int64 {
	if aw == nil {
		return nil
	}
	first := aw.FirstMedia()
	if first == nil {
		return nil
	}
	info := first.GetTelegramInfo()
	if filterChatID != 0 {
		if info.MessageID(filterChatID) > 0 {
			return []int64{filterChatID}
		}
		return nil
	}
	chatIDs := make([]int64, 0, len(info.Messages))
	for chatID, msg := range info.Messages {
		if chatID != 0 && msg.MessageID > 0 {
			chatIDs = append(chatIDs, chatID)
		}
	}
	slices.Sort(chatIDs)
	return chatIDs
}

func (s *Service) refreshArtworkCaptionsBestEffort(ctx context.Context, aw *entity.Artwork, targetChatIDs []int64) []string {
	pub := s.ChannelPublisher()
	if pub == nil || aw == nil {
		return nil
	}
	chatIDs := targetChatIDs
	if len(chatIDs) == 0 {
		chatIDs = collectArtworkFirstMediaChatIDs(aw, 0)
	}
	var warnings []string
	for _, chatID := range chatIDs {
		if err := pub.RefreshCaptionInChat(ctx, chatID, aw); err != nil && !errors.Is(err, errs.ErrArtworkNotInChannel) {
			log.Warn("failed to refresh telegram caption", "artwork_id", aw.ID, "chat_id", chatID, "err", err)
			warnings = append(warnings, fmt.Sprintf("refresh telegram caption in chat %d failed", chatID))
		}
	}
	return warnings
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
	if captionChanged {
		res.Warnings = append(res.Warnings, s.refreshArtworkCaptionsBestEffort(ctx, updated, nil)...)
	}
	return res, nil
}

// DeleteArtworkWithFiles deletes an artwork record (and optionally records DeletedRecord),
// optionally attempts best-effort deletion of its Telegram messages across all recorded chats
// (or a specific telegramChatID) first without blocking core deletion on Telegram failures,
// atomically resets cached artwork state, and cleans up stored files.
func (s *Service) DeleteArtworkWithFiles(ctx context.Context, id ouid.OUID, recordDeleted bool, deleteTelegramMessages bool, telegramChatID int64) (*ArtworkDeleteResult, error) {
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}

	res := &ArtworkDeleteResult{ArtworkDeleted: true}
	if deleteTelegramMessages {
		targets := collectArtworkTelegramMessages(aw, telegramChatID)
		pub := s.ChannelPublisher()
		if pub == nil {
			res.Warnings = append(res.Warnings, "telegram bot is not enabled on this node")
			var failedChats []TelegramChatError
			for _, target := range targets {
				failedChats = append(failedChats, TelegramChatError{
					ChatID:     target.ChatID,
					MessageIDs: target.DeletedMessageIDs,
					Error:      "telegram bot is not enabled on this node",
				})
			}
			res.Telegram = &TelegramDeleteResult{
				Deleted:     false,
				FailedChats: failedChats,
			}
		} else if len(targets) > 0 {
			deletedChats := make([]TelegramChatDeleteResult, 0, len(targets))
			var failedChats []TelegramChatError
			for _, target := range targets {
				if err := pub.DeleteMessages(ctx, target.ChatID, target.DeletedMessageIDs); err != nil {
					sanitized := SanitizeUpstreamError(fmt.Sprintf("delete telegram messages in chat %d failed", target.ChatID), err)
					log.Warn("best-effort telegram message deletion failed during artwork delete", "artwork_id", id.Hex(), "chat_id", target.ChatID, "reason", sanitized)
					failedChats = append(failedChats, TelegramChatError{
						ChatID:     target.ChatID,
						MessageIDs: target.DeletedMessageIDs,
						Error:      sanitized,
					})
					res.Warnings = append(res.Warnings, sanitized)
					continue
				}
				deletedChats = append(deletedChats, target)
				res.Warnings = append(res.Warnings, s.clearArtworkTelegramMessageRefsDetached(ctx, id, aw.SourceURL, target.ChatID)...)
			}
			res.Telegram = &TelegramDeleteResult{
				Deleted:     len(deletedChats) > 0,
				Chats:       deletedChats,
				FailedChats: failedChats,
			}
		} else {
			res.Telegram = &TelegramDeleteResult{
				Deleted: false,
			}
		}
	}

	// Once Telegram messages have been irreversibly deleted, detach DB deletion from client cancel
	// so a client timeout cannot leave the artwork orphaned in the database.
	dbCtx := ctx
	var dbCancel context.CancelFunc
	if res.Telegram != nil && res.Telegram.Deleted {
		dbCtx, dbCancel = context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer dbCancel()
	}

	if recordDeleted {
		if err := s.DeleteArtworkByID(dbCtx, id); err != nil {
			return nil, err
		}
	} else {
		err := s.repos.Transaction(dbCtx, func(repos repo.Repositories) error {
			if err := repos.Artwork().DeleteArtworkByID(dbCtx, id); err != nil {
				return err
			}
			return resetCachedArtworkOnDeleteTx(dbCtx, repos, aw.SourceURL)
		})
		if err != nil {
			return nil, err
		}
	}
	if err := s.StorageDeleteArtworkFiles(dbCtx, aw); err != nil {
		log.Warn("failed to delete artwork storage files", "artwork_id", id, "err", err)
		res.Warnings = append(res.Warnings, "delete artwork storage files failed")
	}
	return res, nil
}

// DeleteArtworkPictureWithFiles deletes a single picture belonging to artworkID,
// optionally attempts best-effort deletion of its Telegram message(s) across recorded chats
// (or a specific telegramChatID) first without blocking core deletion on Telegram failures,
// and removes its storage files.
// When deleting the last picture deletes the whole artwork, all associated media storage files are cleaned up.
func (s *Service) DeleteArtworkPictureWithFiles(ctx context.Context, artworkID, pictureID ouid.OUID, deleteTelegramMessages bool, telegramChatID int64) (*ArtworkDeleteResult, error) {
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
	deletesWholeArtwork := len(aw.Pictures) == 1 && len(aw.Videos) == 0 && len(aw.UgoiraMetas) == 0
	isFirstPicture := len(aw.Pictures) > 0 && aw.Pictures[0].ID == pic.ID

	res := &ArtworkDeleteResult{ArtworkDeleted: deletesWholeArtwork}
	var deletedChatIDs []int64
	if deleteTelegramMessages {
		var targets []TelegramChatDeleteResult
		if deletesWholeArtwork {
			targets = collectArtworkTelegramMessages(aw, telegramChatID)
		} else {
			targets = collectTelegramMessagesByChat([]shared.TelegramInfo{pic.TelegramInfo.Data()}, telegramChatID)
		}
		pub := s.ChannelPublisher()
		if pub == nil {
			res.Warnings = append(res.Warnings, "telegram bot is not enabled on this node")
			var failedChats []TelegramChatError
			for _, target := range targets {
				failedChats = append(failedChats, TelegramChatError{
					ChatID:     target.ChatID,
					MessageIDs: target.DeletedMessageIDs,
					Error:      "telegram bot is not enabled on this node",
				})
			}
			res.Telegram = &TelegramDeleteResult{
				Deleted:     false,
				FailedChats: failedChats,
			}
		} else if len(targets) > 0 {
			deletedChats := make([]TelegramChatDeleteResult, 0, len(targets))
			var failedChats []TelegramChatError
			for _, target := range targets {
				if err := pub.DeleteMessages(ctx, target.ChatID, target.DeletedMessageIDs); err != nil {
					sanitized := SanitizeUpstreamError(fmt.Sprintf("delete telegram messages in chat %d failed", target.ChatID), err)
					log.Warn("best-effort telegram message deletion failed during picture delete", "artwork_id", artworkID.Hex(), "picture_id", pictureID.Hex(), "chat_id", target.ChatID, "reason", sanitized)
					failedChats = append(failedChats, TelegramChatError{
						ChatID:     target.ChatID,
						MessageIDs: target.DeletedMessageIDs,
						Error:      sanitized,
					})
					res.Warnings = append(res.Warnings, sanitized)
					continue
				}
				deletedChats = append(deletedChats, target)
				deletedChatIDs = append(deletedChatIDs, target.ChatID)
				if deletesWholeArtwork {
					res.Warnings = append(res.Warnings, s.clearArtworkTelegramMessageRefsDetached(ctx, artworkID, aw.SourceURL, target.ChatID)...)
				} else {
					res.Warnings = append(res.Warnings, s.clearPictureTelegramMessageRefDetached(ctx, pictureID, aw.SourceURL, pic.Original, target.ChatID)...)
				}
			}
			res.Telegram = &TelegramDeleteResult{
				Deleted:     len(deletedChats) > 0,
				Chats:       deletedChats,
				FailedChats: failedChats,
			}
		} else {
			res.Telegram = &TelegramDeleteResult{
				Deleted: false,
			}
		}
	}

	dbCtx := ctx
	var dbCancel context.CancelFunc
	if res.Telegram != nil && res.Telegram.Deleted {
		dbCtx, dbCancel = context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer dbCancel()
	}

	if err := s.DeletePictureByID(dbCtx, pictureID); err != nil {
		return nil, err
	}
	if deletesWholeArtwork {
		if err := s.StorageDeleteArtworkFiles(dbCtx, aw); err != nil {
			log.Warn("failed to delete artwork storage files after removing last picture", "artwork_id", artworkID, "err", err)
			res.Warnings = append(res.Warnings, "delete artwork storage files failed")
		}
		return res, nil
	}
	if err := s.StorageDeleteByInfo(dbCtx, pic.StorageInfo.Data()); err != nil {
		log.Warn("failed to delete picture storage files", "picture_id", pictureID, "err", err)
		res.Warnings = append(res.Warnings, "delete picture storage files failed")
	}
	// If the caption-bearing first picture was removed from Telegram, restore caption on the new first media
	// in each chat where its message was deleted.
	if deleteTelegramMessages && isFirstPicture && len(deletedChatIDs) > 0 {
		updated, getErr := s.GetArtworkByID(dbCtx, artworkID)
		if getErr != nil {
			log.Warn("failed to reload artwork to refresh telegram caption after deleting first picture", "artwork_id", artworkID, "err", getErr)
			res.Warnings = append(res.Warnings, "reload artwork for telegram caption refresh failed")
		} else {
			res.Warnings = append(res.Warnings, s.refreshArtworkCaptionsBestEffort(dbCtx, updated, deletedChatIDs)...)
		}
	}
	return res, nil
}

// DeleteTelegramMessages deletes arbitrary Telegram messages by chat_id and message_ids.
func (s *Service) DeleteTelegramMessages(ctx context.Context, chatID int64, messageIDs []int) (*TelegramChatDeleteResult, error) {
	pub := s.ChannelPublisher()
	if pub == nil {
		return nil, errs.ErrChannelUnavailable
	}
	ids := normalizeTelegramMessageIDs(messageIDs)
	if chatID == 0 || len(ids) == 0 {
		return nil, oops.New("chat_id and non-empty positive message_ids are required")
	}
	if err := pub.DeleteMessages(ctx, chatID, ids); err != nil {
		if errors.Is(err, errs.ErrChannelUnavailable) {
			return nil, err
		}
		return nil, &PublishStageError{
			Stage:   PublishStageTelegramDeleting,
			Code:    "telegram_api_failed",
			Message: SanitizeUpstreamError("delete telegram messages failed", err),
			Cause:   err,
		}
	}
	return &TelegramChatDeleteResult{
		ChatID:            chatID,
		DeletedMessageIDs: ids,
	}, nil
}

// clearArtworkTelegramMessageRefsDetached reloads the latest artwork & cached artwork state inside a
// detached-context transaction and removes only chatID from TelegramInfo.Messages so concurrent FileID
// or other-chat updates are never clobbered.
func (s *Service) clearArtworkTelegramMessageRefsDetached(ctx context.Context, artworkID ouid.OUID, sourceURL string, chatID int64) []string {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	var warnings []string
	err := s.repos.Transaction(persistCtx, func(repos repo.Repositories) error {
		latest, err := repos.Artwork().GetArtworkByID(persistCtx, artworkID)
		if err != nil {
			if errors.Is(err, errs.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		for _, pic := range latest.Pictures {
			info := pic.TelegramInfo.Data()
			if info.MessageID(chatID) == 0 {
				continue
			}
			info.ClearMessage(chatID)
			if _, err := repos.Picture().UpdatePictureTelegramInfoByID(persistCtx, pic.ID, &info); err != nil {
				log.Warn("failed to clear telegram message id on picture", "picture_id", pic.ID.Hex(), "chat_id", chatID, "err", err)
				warnings = append(warnings, fmt.Sprintf("clear telegram message reference on picture %s failed", pic.ID.Hex()))
			}
		}
		for _, u := range latest.UgoiraMetas {
			info := u.TelegramInfo.Data()
			if info.MessageID(chatID) == 0 {
				continue
			}
			info.ClearMessage(chatID)
			if _, err := repos.Ugoira().UpdateUgoiraTelegramInfoByID(persistCtx, u.ID, &info); err != nil {
				log.Warn("failed to clear telegram message id on ugoira", "ugoira_id", u.ID.Hex(), "chat_id", chatID, "err", err)
				warnings = append(warnings, fmt.Sprintf("clear telegram message reference on ugoira %s failed", u.ID.Hex()))
			}
		}
		for _, v := range latest.Videos {
			info := v.TelegramInfo.Data()
			if info.MessageID(chatID) == 0 {
				continue
			}
			info.ClearMessage(chatID)
			if _, err := repos.Video().UpdateVideoTelegramInfoByID(persistCtx, v.ID, &info); err != nil {
				log.Warn("failed to clear telegram message id on video", "video_id", v.ID.Hex(), "chat_id", chatID, "err", err)
				warnings = append(warnings, fmt.Sprintf("clear telegram message reference on video %s failed", v.ID.Hex()))
			}
		}
		if sourceURL != "" {
			if err := clearCachedArtworkChatMessagesTx(persistCtx, repos, sourceURL, "", chatID); err != nil {
				log.Warn("failed to clear cached artwork telegram message refs", "url", sourceURL, "chat_id", chatID, "err", err)
				warnings = append(warnings, "clear cached artwork telegram message references failed")
			}
		}
		return nil
	})
	if err != nil {
		log.Warn("failed to persist cleared telegram message refs", "artwork_id", artworkID.Hex(), "chat_id", chatID, "err", err)
		warnings = append(warnings, fmt.Sprintf("clear telegram message references in chat %d failed", chatID))
	}
	return warnings
}

func (s *Service) clearPictureTelegramMessageRefDetached(ctx context.Context, pictureID ouid.OUID, sourceURL, pictureOriginal string, chatID int64) []string {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	var warnings []string
	err := s.repos.Transaction(persistCtx, func(repos repo.Repositories) error {
		latestPic, err := repos.Picture().GetPictureByID(persistCtx, pictureID)
		if err != nil && !errors.Is(err, errs.ErrRecordNotFound) {
			return err
		}
		if latestPic != nil {
			info := latestPic.TelegramInfo.Data()
			if info.MessageID(chatID) != 0 {
				info.ClearMessage(chatID)
				if _, err := repos.Picture().UpdatePictureTelegramInfoByID(persistCtx, latestPic.ID, &info); err != nil {
					log.Warn("failed to clear telegram message id on picture", "picture_id", pictureID.Hex(), "chat_id", chatID, "err", err)
					warnings = append(warnings, fmt.Sprintf("clear telegram message reference on picture %s failed", pictureID.Hex()))
				}
			}
		}
		if sourceURL != "" {
			if err := clearCachedArtworkChatMessagesTx(persistCtx, repos, sourceURL, pictureOriginal, chatID); err != nil {
				log.Warn("failed to clear cached picture telegram message ref", "url", sourceURL, "chat_id", chatID, "err", err)
				warnings = append(warnings, "clear cached artwork telegram message reference failed")
			}
		}
		return nil
	})
	if err != nil {
		log.Warn("failed to persist cleared picture telegram message ref", "picture_id", pictureID.Hex(), "chat_id", chatID, "err", err)
		warnings = append(warnings, fmt.Sprintf("clear telegram message reference on picture %s failed", pictureID.Hex()))
	}
	return warnings
}

// clearCachedArtworkChatMessagesTx clears chatID message references and ChannelPublishFingerprint
// from CachedArtwork so republishing never reuses deleted Telegram message IDs.
// When onlyPictureOriginal is non-empty, only that cached picture's message ref is cleared.
func clearCachedArtworkChatMessagesTx(ctx context.Context, repos repo.Repositories, sourceURL, onlyPictureOriginal string, chatID int64) error {
	cached, err := repos.CachedArtwork().GetCachedArtworkByURL(ctx, sourceURL)
	if err != nil {
		if errors.Is(err, errs.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	data := cached.Artwork.Data()
	if data == nil {
		return nil
	}
	modified := false
	for _, p := range data.Pictures {
		if p == nil {
			continue
		}
		if onlyPictureOriginal != "" && p.Original != onlyPictureOriginal {
			continue
		}
		if p.TelegramInfo.MessageID(chatID) != 0 {
			p.TelegramInfo.ClearMessage(chatID)
			modified = true
		}
	}
	if onlyPictureOriginal == "" {
		for _, u := range data.UgoiraMetas {
			if u != nil && u.TelegramInfo.MessageID(chatID) != 0 {
				u.TelegramInfo.ClearMessage(chatID)
				modified = true
			}
		}
		for _, v := range data.Videos {
			if v != nil && v.TelegramInfo.MessageID(chatID) != 0 {
				v.TelegramInfo.ClearMessage(chatID)
				modified = true
			}
		}
	}
	if data.ChannelPublishFingerprint != "" {
		data.ChannelPublishFingerprint = ""
		modified = true
	}
	if !modified {
		return nil
	}
	cached.Artwork = datatypes.NewJSONType(data)
	_, err = repos.CachedArtwork().SaveCachedArtwork(ctx, cached)
	return err
}

// DeleteArtworkTelegramMessages deletes all Telegram messages recorded for an artwork
// across all recorded chats (or only filterChatID when non-zero) and clears those message references.
// When multiple chats are recorded, a failure on one chat (e.g. >48h limit) does not block deleting remaining chats.
func (s *Service) DeleteArtworkTelegramMessages(ctx context.Context, id ouid.OUID, filterChatID int64) (*TelegramDeleteResult, []string, error) {
	pub := s.ChannelPublisher()
	if pub == nil {
		return nil, nil, errs.ErrChannelUnavailable
	}
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	targets := collectArtworkTelegramMessages(aw, filterChatID)
	if len(targets) == 0 {
		return nil, nil, errs.ErrArtworkNotInChannel
	}

	deletedChats := make([]TelegramChatDeleteResult, 0, len(targets))
	var failedChats []TelegramChatError
	var firstCause error
	var warnings []string
	for _, target := range targets {
		if err := pub.DeleteMessages(ctx, target.ChatID, target.DeletedMessageIDs); err != nil {
			if errors.Is(err, errs.ErrChannelUnavailable) {
				return nil, warnings, err
			}
			sanitized := SanitizeUpstreamError(fmt.Sprintf("delete telegram messages in chat %d failed", target.ChatID), err)
			failedChats = append(failedChats, TelegramChatError{
				ChatID:     target.ChatID,
				MessageIDs: target.DeletedMessageIDs,
				Error:      sanitized,
			})
			warnings = append(warnings, sanitized)
			if firstCause == nil {
				firstCause = err
			}
			continue
		}
		deletedChats = append(deletedChats, target)
		warnings = append(warnings, s.clearArtworkTelegramMessageRefsDetached(ctx, id, aw.SourceURL, target.ChatID)...)
	}
	if len(deletedChats) == 0 {
		msg := "delete telegram messages failed"
		if len(failedChats) > 0 {
			msg = failedChats[0].Error
		}
		details := map[string]any{}
		if len(failedChats) > 0 {
			details["failed_chats"] = failedChats
		}
		return nil, nil, &PublishStageError{
			Stage:   PublishStageTelegramDeleting,
			Code:    "telegram_api_failed",
			Message: msg,
			Cause:   firstCause,
			Details: details,
		}
	}
	return &TelegramDeleteResult{
		Deleted:     true,
		Chats:       deletedChats,
		FailedChats: failedChats,
	}, warnings, nil
}

// AutoTagArtworkAndSync runs AI tag prediction on an existing artwork and refreshes its Telegram captions.
func (s *Service) AutoTagArtworkAndSync(ctx context.Context, id ouid.OUID) (*ArtworkManageResult, error) {
	if err := s.PredictAndUpdateArtworkTags(ctx, id); err != nil {
		return nil, err
	}
	updated, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &ArtworkManageResult{Artwork: updated}
	res.Warnings = append(res.Warnings, s.refreshArtworkCaptionsBestEffort(ctx, updated, nil)...)
	return res, nil
}

// RecaptionArtwork refreshes the Telegram caption for an existing artwork across all recorded chats
// (or only filterChatID when non-zero). When multiple chats are recorded, a failure on one historical
// chat does not block refreshing remaining active chats.
func (s *Service) RecaptionArtwork(ctx context.Context, id ouid.OUID, filterChatID int64) (*TelegramRecaptionResult, []string, error) {
	pub := s.ChannelPublisher()
	if pub == nil {
		return nil, nil, errs.ErrChannelUnavailable
	}
	aw, err := s.GetArtworkByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	chatIDs := collectArtworkFirstMediaChatIDs(aw, filterChatID)
	if len(chatIDs) == 0 {
		return nil, nil, errs.ErrArtworkNotInChannel
	}
	var succeeded []int64
	var failed []TelegramChatError
	var firstCause error
	var warnings []string
	for _, chatID := range chatIDs {
		if err := pub.RefreshCaptionInChat(ctx, chatID, aw); err != nil {
			if errors.Is(err, errs.ErrChannelUnavailable) {
				return nil, nil, err
			}
			if errors.Is(err, errs.ErrArtworkNotInChannel) && len(chatIDs) == 1 {
				return nil, nil, err
			}
			sanitized := SanitizeUpstreamError(fmt.Sprintf("recaption telegram message in chat %d failed", chatID), err)
			failed = append(failed, TelegramChatError{ChatID: chatID, Error: sanitized})
			warnings = append(warnings, sanitized)
			if firstCause == nil {
				firstCause = err
			}
			continue
		}
		succeeded = append(succeeded, chatID)
	}
	if len(succeeded) == 0 {
		msg := "recaption telegram message failed"
		if len(failed) > 0 {
			msg = failed[0].Error
		}
		details := map[string]any{}
		if len(failed) > 0 {
			details["failed_chats"] = failed
		}
		return nil, nil, &PublishStageError{
			Stage:   PublishStageTelegramRecaptioning,
			Code:    "telegram_api_failed",
			Message: msg,
			Cause:   firstCause,
			Details: details,
		}
	}
	return &TelegramRecaptionResult{
		Recaptioned: true,
		ChatIDs:     succeeded,
		FailedChats: failed,
	}, warnings, nil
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
