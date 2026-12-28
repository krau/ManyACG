package utils

import (
	"context"

	"github.com/krau/ManyACG/internal/interface/telegram/metautil"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
)

func UpdateCachedArtworkFileID(ctx context.Context,
	results []MediaGroupResultMessage,
	serv *service.Service,
	meta *metautil.MetaData,
	artwork *entity.CachedArtworkData) error {
	for _, msg := range results {
		switch msg.Type {
		case MediaResultTypePhoto:
			if len(artwork.Pictures) <= msg.Index {
				log.Warnf("picture index out of range: %d/%d", msg.Index, len(artwork.Pictures))
				continue
			}
			artwork.Pictures[msg.Index].TelegramInfo.SetFileID(meta.BotID(), shared.TelegramMediaTypePhoto, msg.FileID)
		case MediaResultTypeUgoira:
			if len(artwork.UgoiraMetas) <= msg.Index {
				log.Warnf("ugoira index out of range: %d/%d", msg.Index, len(artwork.UgoiraMetas))
				continue
			}
			artwork.UgoiraMetas[msg.Index].TelegramInfo.SetFileID(meta.BotID(), shared.TelegramMediaTypeVideo, msg.FileID)
		case MediaResultTypeVideo:
			if len(artwork.Videos) <= msg.Index {
				log.Warnf("video index out of range: %d/%d", msg.Index, len(artwork.Videos))
				continue
			}
			artwork.Videos[msg.Index].TelegramInfo.SetFileID(meta.BotID(), shared.TelegramMediaTypeVideo, msg.FileID)
		default:
			log.Errorf("unknown media result type: %d", msg.Type)
		}
	}
	return serv.UpdateCachedArtwork(ctx, artwork)
}

func UpdateArtworkFileID(ctx context.Context,
	results []MediaGroupResultMessage,
	serv *service.Service,
	meta *metautil.MetaData,
	artwork *entity.Artwork) error {
	for _, msg := range results {
		if msg.FileID == "" {
			continue
		}
		switch msg.Type {
		case MediaResultTypePhoto:
			if msg.Index < 0 || len(artwork.Pictures) <= msg.Index {
				log.Warnf("picture index out of range: %d/%d", msg.Index, len(artwork.Pictures))
				continue
			}
			pic := artwork.Pictures[msg.Index]
			tginfo := pic.TelegramInfo.Data()
			tginfo.SetFileID(meta.BotID(), shared.TelegramMediaTypePhoto, msg.FileID)
			if err := serv.UpdatePictureTelegramInfo(ctx, pic.ID, &tginfo); err != nil {
				return err
			}
		case MediaResultTypeUgoira:
			if msg.Index < 0 || len(artwork.UgoiraMetas) <= msg.Index {
				log.Warnf("ugoira index out of range: %d/%d", msg.Index, len(artwork.UgoiraMetas))
				continue
			}
			ugo := artwork.UgoiraMetas[msg.Index]
			tginfo := ugo.TelegramInfo.Data()
			tginfo.SetFileID(meta.BotID(), shared.TelegramMediaTypeVideo, msg.FileID)
			if err := serv.UpdateUgoiraTelegramInfo(ctx, ugo.ID, &tginfo); err != nil {
				return err
			}
		case MediaResultTypeVideo:
			if msg.Index < 0 || len(artwork.Videos) <= msg.Index {
				log.Warnf("video index out of range: %d/%d", msg.Index, len(artwork.Videos))
				continue
			}
			vid := artwork.Videos[msg.Index]
			tginfo := vid.TelegramInfo.Data()
			tginfo.SetFileID(meta.BotID(), shared.TelegramMediaTypeVideo, msg.FileID)
			if err := serv.UpdateVideoTelegramInfo(ctx, vid.ID, &tginfo); err != nil {
				return err
			}
		default:
			log.Errorf("unknown media result type: %d", msg.Type)
		}
	}
	return nil
}
