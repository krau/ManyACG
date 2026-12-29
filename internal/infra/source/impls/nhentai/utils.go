package nhentai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
)

var (
	nhentaiSourceURLRegexp  = regexp.MustCompile(`nhentai\.net/g/\d+`)
	sourceURLPrefix         = "https://nhentai.net/g/"
	defaultAPIBaseURL       = "https://nhentai.net"
	ErrorInvalidNhentaiURL  = errors.New("invalid nhentai url")
	ErrNhentaiResponseError = errors.New("nhentai response error")
	numberRegexp            = regexp.MustCompile(`\d+`)
	imageServers            = []string{
		"https://i1.nhentai.net",
		"https://i2.nhentai.net",
		"https://i3.nhentai.net",
		"https://i4.nhentai.net",
	}
	thumbServers = []string{
		"https://t1.nhentai.net",
		"https://t2.nhentai.net",
		"https://t3.nhentai.net",
		"https://t4.nhentai.net",
	}
)

func GetGalleryID(url string) string {
	matchUrl := nhentaiSourceURLRegexp.FindString(url)
	if matchUrl == "" {
		return ""
	}
	return numberRegexp.FindString(strings.Split(matchUrl, "/")[len(strings.Split(matchUrl, "/"))-1])
}

type nhentaiApiResp struct {
	Title struct {
		English  string `json:"english"`
		Japanese string `json:"japanese"`
		Pretty   string `json:"pretty"`
	} `json:"title"`
	MediaID string           `json:"media_id"`
	Pages   []nhentaiApiPage `json:"pages"`
	Tags    []nhentaiApiTag  `json:"tags"`
}

type nhentaiApiPage struct {
	Path      string `json:"path"`
	Thumbnail string `json:"thumbnail"`
	Number    int    `json:"number"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

type nhentaiApiTag struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

func (n *Nhentai) crawlGallery(ctx context.Context, galleryID string) (*dto.FetchedArtwork, error) {
	url := sourceURLPrefix + galleryID
	baseURL := n.apiBaseURL
	if baseURL == "" {
		baseURL = defaultAPIBaseURL
	}
	apiURL := strings.TrimRight(baseURL, "/") + "/api/v2/galleries/" + galleryID

	apiResp, err := n.reqClient.R().SetContext(ctx).Get(apiURL)
	if err != nil {
		return nil, err
	}
	if apiResp.IsErrorState() {
		return nil, fmt.Errorf("%w: %s", ErrNhentaiResponseError, apiResp.Status)
	}

	var apiData nhentaiApiResp
	if err := json.Unmarshal(apiResp.Bytes(), &apiData); err != nil {
		return nil, fmt.Errorf("failed to parse api response: %w", err)
	}

	if len(apiData.Pages) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNhentaiResponseError, "failed to parse gallery pictures")
	}

	slices.SortStableFunc(apiData.Pages, func(a, b nhentaiApiPage) int {
		return cmp.Compare(a.Number, b.Number)
	})

	title := strings.TrimSpace(apiData.Title.Pretty)
	description := strings.TrimSpace(strings.TrimSpace(apiData.Title.English) + " " + strings.TrimSpace(apiData.Title.Japanese))
	if title == "" {
		title = description
	}

	tags := make([]string, 0)
	var artistName, artistUid string
	for _, tag := range apiData.Tags {
		if artistName == "" && tag.Type == "artist" {
			artistName = tag.Name
			artistUid = normalizeArtistUID(tag.Name)
			continue
		}
		if tag.Type == "tag" {
			tags = append(tags, tag.Name)
		}
	}
	if artistName == "" {
		artistName = "Nhentai"
		artistUid = "1"
	}

	pictures := make([]*dto.FetchedPicture, 0, len(apiData.Pages))
	for i, page := range apiData.Pages {
		originalURL := buildMediaURL(imageServers, page.Path)
		if originalURL == "" {
			return nil, fmt.Errorf("%w: %s", ErrNhentaiResponseError, "empty gallery picture path")
		}
		thumbURL := buildMediaURL(thumbServers, page.Thumbnail)
		if thumbURL == "" {
			thumbURL = originalURL
		}
		pictures = append(pictures, &dto.FetchedPicture{
			Index:     uint(i),
			Thumbnail: thumbURL,
			Original:  originalURL,
			Width:     uint(max(page.Width, 0)),
			Height:    uint(max(page.Height, 0)),
		})
	}

	return &dto.FetchedArtwork{
		Title:       title,
		Description: description,
		Artist: &dto.FetchedArtist{
			Name:     artistName,
			UID:      artistUid,
			Username: artistName,
			Type:     shared.SourceTypeNhentai,
		},
		Tags:       tags,
		SourceURL:  url,
		Pictures:   pictures,
		R18:        true,
		SourceType: shared.SourceTypeNhentai,
	}, nil
}

func buildMediaURL(servers []string, rawPath string) string {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return ""
	}
	if strings.HasPrefix(rawPath, "http://") || strings.HasPrefix(rawPath, "https://") {
		return rawPath
	}
	if strings.HasPrefix(rawPath, "//") {
		return "https:" + rawPath
	}
	server := servers[rand.Intn(len(servers))]
	return strings.TrimRight(server, "/") + "/" + strings.TrimLeft(rawPath, "/")
}

// normalizeArtistUID keeps free-form artist tags usable as cross-node identifiers.
func normalizeArtistUID(name string) string {
	uid := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == '/' || r == '\\' || r == ':' {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	if strings.Trim(uid, ".") == "" {
		return "nhentai"
	}
	return uid
}
