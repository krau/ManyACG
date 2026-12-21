package twitter

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/strutil"
)

type FxTwitterApiResp struct {
	Tweet   *Tweet `json:"tweet"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

type FxTwitterUserResp struct {
	User    *Author `json:"user"`
	Message string  `json:"message"`
	Code    int     `json:"code"`
}

type Tweet struct {
	Media             *Media `json:"media"`
	Author            Author `json:"author"`
	URL               string `json:"url"`
	ID                string `json:"id"`
	Text              string `json:"text"`
	PossiblySensitive bool   `json:"possibly_sensitive"`
}

type Author struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"screen_name"` // Twitter username
}

type Media struct {
	Photos []MediaItem `json:"photos"`
	Videos []MediaItem `json:"videos"`
}

type MediaItem struct {
	Type         string  `json:"type"`
	URL          string  `json:"url"`                     // Direct link to the media
	Format       string  `json:"format,omitempty"`        // video's mime type or format, e.g. "video/mp4", "gif"
	ThumbnailUrl string  `json:"thumbnail_url,omitempty"` // for videos poster image
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	Duration     float64 `json:"duration,omitempty"` // in seconds, for videos only
}

type VxTwitterApiResp struct {
	Error             string           `json:"error"`
	TweetID           string           `json:"tweetID"`
	TweetURL          string           `json:"tweetURL"`
	Text              string           `json:"text"`
	UserName          string           `json:"user_name"`
	UserScreenName    string           `json:"user_screen_name"`
	MediaExtended     []VxTwitterMedia `json:"media_extended"`
	PossiblySensitive bool             `json:"possibly_sensitive"`
}

type VxTwitterMedia struct {
	Type           string             `json:"type"`
	URL            string             `json:"url"`
	ThumbnailURL   string             `json:"thumbnail_url"`
	Size           VxTwitterMediaSize `json:"size"`
	DurationMillis int                `json:"duration_millis"`
}

type VxTwitterMediaSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type VxTwitterUserResp struct {
	ID    json.Number `json:"id"`
	Error string      `json:"error"`
}

var (
	ErrInvalidURL    = errors.New("invalid tweet URL")
	ErrIndexOOB      = errors.New("index out of bounds")
	ErrRequestFailed = errors.New("request twitter url failed")
)

func (resp *FxTwitterApiResp) ToArtwork() (*dto.FetchedArtwork, error) {
	if resp.Code != 200 {
		return nil, fmt.Errorf("%w: %s (code: %d)", ErrRequestFailed, resp.Message, resp.Code)
	}
	if resp.Tweet == nil {
		return nil, ErrInvalidURL
	}
	tweet := resp.Tweet
	if tweet.Media == nil {
		return nil, ErrInvalidURL
	}
	media := tweet.Media
	if media == nil || (len(media.Photos) == 0 && len(media.Videos) == 0) {
		return nil, ErrInvalidURL
	}

	pictures := make([]*dto.FetchedPicture, 0, len(media.Photos))
	for i, photo := range media.Photos {
		picUrl, _, _ := strings.Cut(photo.URL, "?")
		pictures = append(pictures, &dto.FetchedPicture{
			Index:     uint(i),
			Thumbnail: picUrl + "?name=medium",
			Original:  picUrl + "?name=orig",
			Width:     nonNegativeUint(photo.Width),
			Height:    nonNegativeUint(photo.Height),
		})
	}
	videos := make([]*dto.FetchedVideo, 0, len(media.Videos))
	for i, video := range media.Videos {
		videoUrl, _, _ := strings.Cut(video.URL, "?")
		posterUrl := ""
		if video.ThumbnailUrl != "" {
			posterUrl, _, _ = strings.Cut(video.ThumbnailUrl, "?")
		}
		mime := video.Format
		if video.Format == "gif" {
			mime = "image/gif"
		}
		duration := uint(0)
		if video.Duration > 0 {
			duration = uint(video.Duration * 1000)
		}
		videos = append(videos, &dto.FetchedVideo{
			Index:    uint(i),
			URL:      videoUrl,
			Width:    nonNegativeUint(video.Width),
			Height:   nonNegativeUint(video.Height),
			Duration: duration, // convert to milliseconds
			Poster:   posterUrl,
			MimeType: mime,
		})
	}

	return buildFetchedArtwork(
		tweet.ID,
		tweet.Text,
		tweet.PossiblySensitive,
		tweet.Author.ID,
		tweet.Author.Name,
		tweet.Author.Username,
		pictures,
		videos,
	), nil
}

func (resp *VxTwitterApiResp) ToArtwork(authorUID string) (*dto.FetchedArtwork, error) {
	if resp.Error != "" {
		return nil, fmt.Errorf("%w: %s", ErrRequestFailed, resp.Error)
	}
	if resp.TweetID == "" || resp.UserScreenName == "" {
		return nil, ErrInvalidURL
	}

	pictures := make([]*dto.FetchedPicture, 0)
	videos := make([]*dto.FetchedVideo, 0)
	for _, item := range resp.MediaExtended {
		switch item.Type {
		case "image":
			if item.URL == "" {
				continue
			}
			picUrl, _, _ := strings.Cut(item.URL, "?")
			pictures = append(pictures, &dto.FetchedPicture{
				Index:     uint(len(pictures)),
				Thumbnail: picUrl + "?name=medium",
				Original:  picUrl + "?name=orig",
				Width:     nonNegativeUint(item.Size.Width),
				Height:    nonNegativeUint(item.Size.Height),
			})
		case "video", "gif":
			if item.URL == "" {
				continue
			}
			videoUrl, _, _ := strings.Cut(item.URL, "?")
			posterUrl := ""
			if item.ThumbnailURL != "" {
				posterUrl, _, _ = strings.Cut(item.ThumbnailURL, "?")
			}
			mime := "video/mp4"
			if item.Type == "gif" {
				mime = "image/gif"
			}
			videos = append(videos, &dto.FetchedVideo{
				Index:    uint(len(videos)),
				URL:      videoUrl,
				Width:    nonNegativeUint(item.Size.Width),
				Height:   nonNegativeUint(item.Size.Height),
				Duration: nonNegativeUint(item.DurationMillis),
				Poster:   posterUrl,
				MimeType: mime,
			})
		}
	}

	if len(pictures) == 0 && len(videos) == 0 {
		return nil, ErrInvalidURL
	}

	authorName := resp.UserName
	if authorName == "" {
		authorName = resp.UserScreenName
	}
	uid := strings.TrimSpace(authorUID)
	if uid == "" {
		uid = strings.ToLower(resp.UserScreenName)
	}

	return buildFetchedArtwork(
		resp.TweetID,
		stripTrailingTCO(resp.Text),
		resp.PossiblySensitive,
		uid,
		authorName,
		resp.UserScreenName,
		pictures,
		videos,
	), nil
}

func buildFetchedArtwork(
	tweetID, text string,
	possiblySensitive bool,
	authorID, authorName, authorUsername string,
	pictures []*dto.FetchedPicture,
	videos []*dto.FetchedVideo,
) *dto.FetchedArtwork {
	title := fmt.Sprintf("%s/%s", authorUsername, tweetID)
	tags := strutil.ExtractTagsFromText(text)
	desc := text

	if text != "" {
		textLines := strings.Split(text, "\n")
		firstLine := textLines[0]
		if len(firstLine) <= 114 {
			title = firstLine
		}
	}

	return &dto.FetchedArtwork{
		Title:       title,
		Description: desc,
		SourceType:  shared.SourceTypeTwitter,
		SourceURL:   fmt.Sprintf("https://x.com/%s/status/%s", authorUsername, tweetID),
		R18:         possiblySensitive,
		Artist: &dto.FetchedArtist{
			Name:     authorName,
			Username: authorUsername,
			Type:     shared.SourceTypeTwitter,
			UID:      authorID,
		},
		Pictures: pictures,
		Videos:   videos,
		Tags:     tags,
	}
}

func nonNegativeUint(v int) uint {
	if v <= 0 {
		return 0
	}
	return uint(v)
}
