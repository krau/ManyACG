package bilibili

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/strutil"
)

type bilibiliInt int64

func (value *bilibiliInt) UnmarshalJSON(data []byte) error {
	raw := strings.Trim(string(data), `"`)
	if raw == "" || raw == "null" {
		*value = 0
		return nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err == nil {
		*value = bilibiliInt(parsed)
		return nil
	}
	asFloat, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return err
	}
	*value = bilibiliInt(asFloat)
	return nil
}

type BilibiliWebDynamicApiResp struct {
	Data    *BilibiliWebDynamicApiData `json:"data"`
	Message string                     `json:"message"`
	Code    int                        `json:"code"`
	TTL     int                        `json:"ttl"`
}

type BilibiliWebDynamicApiData struct {
	Item *BilibiliWebDynamicApiItem `json:"item"`
}

type BilibiliWebDynamicApiItem struct {
	Modules *struct {
		ModuleAuthor  *BilibiliWebDynamicApiModuleAuthor  `json:"module_author"`
		ModuleDynamic *BilibiliWebDynamicApiModuleDynamic `json:"module_dynamic"`
	} `json:"modules"`
	Type  string `json:"type"`
	IdStr string `json:"id_str"`
}

type BilibiliWebDynamicApiModuleAuthor struct {
	Name string      `json:"name"`
	Mid  bilibiliInt `json:"mid"`
}

type BilibiliWebDynamicApiModuleDynamic struct {
	Major *BilibiliWebDynamicApiMajor `json:"major"`
}

type BilibiliWebDynamicApiMajor struct {
	Opus *BilibiliWebDynamicApiOpus `json:"opus"`
	Draw *BilibiliWebDynamicApiDraw `json:"draw"`
	Type string                     `json:"type"`
}

type BilibiliWebDynamicApiOpus struct {
	Summary *BilibiliWebDynamicApiSummary `json:"summary"`
	Title   string                        `json:"title"`
	Pics    []*BilibiliWebDynamicApiPic   `json:"pics"`
}

type BilibiliWebDynamicApiDraw struct {
	Items []*BilibiliWebDynamicApiPic `json:"items"`
}

type BilibiliWebDynamicApiPic struct {
	Url    string      `json:"url"`
	Src    string      `json:"src"`
	Height bilibiliInt `json:"height"`
	Width  bilibiliInt `json:"width"`
	Size   float64     `json:"size"`
}

type BilibiliWebDynamicApiSummary struct {
	Text string `json:"text"`
}

func (resp *BilibiliWebDynamicApiResp) ToArtwork() (*dto.FetchedArtwork, error) {
	if resp.Code != 0 {
		return nil, apiResponseError(resp.Code, resp.Message)
	}
	if resp.Data == nil || resp.Data.Item == nil {
		return nil, ErrInvalidURL
	}
	item := resp.Data.Item
	if item.IdStr == "" || item.Modules == nil || item.Modules.ModuleAuthor == nil || item.Modules.ModuleDynamic == nil {
		return nil, ErrInvalidURL
	}
	author := item.Modules.ModuleAuthor
	dynamic := item.Modules.ModuleDynamic
	if author.Name == "" || author.Mid == 0 || dynamic.Major == nil {
		return nil, ErrInvalidURL
	}

	var (
		title       string
		description string
		pictures    []*dto.FetchedPicture
	)
	if opus := dynamic.Major.Opus; opus != nil {
		title = opus.Title
		if opus.Summary != nil {
			description = opus.Summary.Text
		}
		pictures = webPictures(opus.Pics)
	}
	if len(pictures) == 0 && dynamic.Major.Draw != nil {
		pictures = webPictures(dynamic.Major.Draw.Items)
	}
	if len(pictures) == 0 {
		return nil, ErrInvalidURL
	}
	if title == "" {
		title = "bilibili/" + item.IdStr
	}

	artwork := &dto.FetchedArtwork{
		Title:       title,
		Description: description,
		SourceType:  shared.SourceTypeBilibili,
		SourceURL:   dynamicItemSource + item.IdStr,
		R18:         false,
		Artist: &dto.FetchedArtist{
			Name:     author.Name,
			Username: author.Name,
			Type:     shared.SourceTypeBilibili,
			UID:      strconv.Itoa(int(author.Mid)),
		},
		Pictures: pictures,
		Tags:     strutil.ExtractTagsFromText(description),
	}
	if err := checkArtworkField(artwork); err != nil {
		return nil, err
	}
	return artwork, nil
}

func webPictures(items []*BilibiliWebDynamicApiPic) []*dto.FetchedPicture {
	pictures := make([]*dto.FetchedPicture, 0, len(items))
	for i, pic := range items {
		if pic == nil {
			continue
		}
		original := normalizeBilibiliImageURL(pic.Url)
		if original == "" {
			original = normalizeBilibiliImageURL(pic.Src)
		}
		if original == "" {
			continue
		}
		pictures = append(pictures, &dto.FetchedPicture{
			Index:     uint(i),
			Original:  original,
			Width:     uint(max(int(pic.Width), 0)),
			Height:    uint(max(int(pic.Height), 0)),
			Thumbnail: original + "@1024w_1024h.jpg",
		})
	}
	return pictures
}

type BilibiliDesktopDynamicApiResp struct {
	Data *struct {
		Item *BilibiliDesktopDynamicApiItem `json:"item"`
	} `json:"data"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

type BilibiliDesktopDynamicApiItem struct {
	IdStr   string                             `json:"id_str"`
	Type    string                             `json:"type"`
	Modules []*BilibiliDesktopDynamicApiModule `json:"modules"`
}

type BilibiliDesktopDynamicApiModule struct {
	ModuleAuthor  *BilibiliDesktopDynamicApiAuthor  `json:"module_author,omitempty"`
	ModuleDesc    *BilibiliDesktopDynamicApiDesc    `json:"module_desc,omitempty"`
	ModuleDynamic *BilibiliDesktopDynamicApiDynamic `json:"module_dynamic,omitempty"`
	ModuleType    string                            `json:"module_type"`
}

type BilibiliDesktopDynamicApiAuthor struct {
	User *struct {
		Name string      `json:"name"`
		Mid  bilibiliInt `json:"mid"`
	} `json:"user"`
}

type BilibiliDesktopDynamicApiDesc struct {
	Text          string                                   `json:"text"`
	RichTextNodes []*BilibiliDesktopDynamicApiRichTextNode `json:"rich_text_nodes"`
}

type BilibiliDesktopDynamicApiRichTextNode struct {
	Emoji    *BilibiliDesktopDynamicApiEmoji `json:"emoji,omitempty"`
	Type     string                          `json:"type"`
	OrigText string                          `json:"orig_text"`
	Text     string                          `json:"text"`
}

type BilibiliDesktopDynamicApiEmoji struct {
	IconUrl string `json:"icon_url"`
	Text    string `json:"text"`
	Size    int    `json:"size"`
	Type    int    `json:"type"`
}

type BilibiliDesktopDynamicApiDynamic struct {
	DynDraw *struct {
		Items []*BilibiliDesktopDynamicApiDrawItem `json:"items"`
		Id    int                                  `json:"id"`
	} `json:"dyn_draw"`
	Type string `json:"type"`
}

type BilibiliDesktopDynamicApiDrawItem struct {
	Src    string      `json:"src"`
	Tags   []string    `json:"tags"`
	Height bilibiliInt `json:"height"`
	Width  bilibiliInt `json:"width"`
	Size   float64     `json:"size"`
}

func (resp *BilibiliDesktopDynamicApiResp) ToArtwork() (*dto.FetchedArtwork, error) {
	if resp.Code != 0 {
		return nil, apiResponseError(resp.Code, resp.Message)
	}
	if resp.Data == nil || resp.Data.Item == nil {
		return nil, ErrInvalidURL
	}
	item := resp.Data.Item
	if item.Type != "DYNAMIC_TYPE_DRAW" {
		return nil, ErrInvalidURL
	}
	modules := item.Modules
	if len(modules) == 0 {
		return nil, ErrInvalidURL
	}

	artwork := &dto.FetchedArtwork{
		SourceType: shared.SourceTypeBilibili,
		Title:      "bilibili/" + item.IdStr,
		SourceURL:  dynamicItemSource + item.IdStr,
	}
	for _, module := range modules {
		if module == nil {
			continue
		}
		switch module.ModuleType {
		case "MODULE_TYPE_AUTHOR":
			if module.ModuleAuthor == nil || module.ModuleAuthor.User == nil {
				return nil, ErrInvalidURL
			}
			author := module.ModuleAuthor.User
			if author.Name == "" || author.Mid == 0 {
				return nil, ErrInvalidURL
			}
			artwork.Artist = &dto.FetchedArtist{
				Name:     author.Name,
				Username: author.Name,
				Type:     shared.SourceTypeBilibili,
				UID:      strconv.Itoa(int(author.Mid)),
			}
		case "MODULE_TYPE_DESC":
			if module.ModuleDesc == nil {
				return nil, ErrInvalidURL
			}
			artwork.Description = module.ModuleDesc.Text
			artwork.Tags = strutil.ExtractTagsFromText(module.ModuleDesc.Text)
		case "MODULE_TYPE_DYNAMIC":
			if module.ModuleDynamic == nil || module.ModuleDynamic.DynDraw == nil {
				return nil, ErrInvalidURL
			}
			draw := module.ModuleDynamic.DynDraw
			pictures := make([]*dto.FetchedPicture, 0, len(draw.Items))
			for i, pic := range draw.Items {
				if pic == nil {
					continue
				}
				original := normalizeBilibiliImageURL(pic.Src)
				if original == "" {
					continue
				}
				pictures = append(pictures, &dto.FetchedPicture{
					Index:     uint(i),
					Original:  original,
					Width:     uint(max(int(pic.Width), 0)),
					Height:    uint(max(int(pic.Height), 0)),
					Thumbnail: original + "@1024w_1024h.jpg",
				})
			}
			artwork.Pictures = pictures
		}
	}
	if err := checkArtworkField(artwork); err != nil {
		return nil, err
	}
	return artwork, nil
}

func normalizeBilibiliImageURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	switch {
	case strings.HasPrefix(rawURL, "//"):
		return "https:" + rawURL
	case strings.HasPrefix(rawURL, "http://"):
		return "https://" + strings.TrimPrefix(rawURL, "http://")
	default:
		return rawURL
	}
}

func checkArtworkField(artwork *dto.FetchedArtwork) error {
	if artwork.SourceType != shared.SourceTypeBilibili {
		return fmt.Errorf("%w: %v", ErrInvalidArtwork, artwork.SourceType)
	}
	if artwork.SourceURL == "" || artwork.Title == "" {
		return fmt.Errorf("%w: %v", ErrInvalidArtwork, artwork.SourceURL)
	}
	if artwork.Artist == nil || artwork.Artist.Name == "" || artwork.Artist.UID == "" {
		return fmt.Errorf("%w: %v", ErrInvalidArtwork, artwork.SourceURL)
	}
	if len(artwork.Pictures) == 0 {
		return fmt.Errorf("%w: %v", ErrInvalidArtwork, artwork.SourceURL)
	}
	for _, picture := range artwork.Pictures {
		if picture == nil || picture.Original == "" || picture.Thumbnail == "" {
			return fmt.Errorf("%w: %v", ErrInvalidArtwork, artwork.SourceURL)
		}
	}
	return nil
}
