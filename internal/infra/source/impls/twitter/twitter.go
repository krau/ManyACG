package twitter

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/imroc/req/v3"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
)

type Namer struct{}

type Twitter struct {
	Namer
	reqClient *req.Client
	cfg       runtimecfg.SourceTwitterConfig
	fxBaseURL string
	vxBaseURL string
}

func Init() {
	cfg := runtimecfg.Get().Source.Twitter
	if cfg.Disable {
		return
	}
	client := req.C().SetCommonRetryCount(3)
	if runtimecfg.Get().Source.Proxy != "" {
		client.SetProxyURL(runtimecfg.Get().Source.Proxy)
	}
	source.Register(shared.SourceTypeTwitter, func() source.ArtworkSource {
		return &Twitter{
			cfg:       runtimecfg.Get().Source.Twitter,
			reqClient: client,
		}
	})
}

func (t *Twitter) GetArtworkInfo(ctx context.Context, sourceURL string) (*dto.FetchedArtwork, error) {
	tweetID := getTweetID(sourceURL)
	if tweetID == "" {
		return nil, ErrInvalidURL
	}

	var fxErr error
	if fxBase := t.fxAPIBaseURL(); fxBase != "" {
		fxTwitterApiURL := fmt.Sprintf("%s/_/status/%s", fxBase, tweetID)
		resp, err := t.reqApiResp(ctx, fxTwitterApiURL)
		if err != nil {
			fxErr = err
		} else {
			artwork, convErr := resp.ToArtwork()
			if convErr == nil {
				return artwork, nil
			}
			// Tweet was found on FxTwitter, just without usable media.
			if resp.Code == 200 && resp.Tweet != nil {
				return nil, convErr
			}
			fxErr = convErr
		}
	}

	if vxBase := t.vxAPIBaseURL(); vxBase != "" {
		if fxErr != nil {
			log.Warn("fxtwitter fetch failed, falling back to vxtwitter",
				"tweet_id", tweetID, "err", fxErr)
		}
		vxTwitterApiURL := fmt.Sprintf("%s/_/status/%s", vxBase, tweetID)
		vxResp, vxErr := t.reqVxApiResp(ctx, vxTwitterApiURL)
		if vxErr == nil {
			artwork, convErr := vxResp.ToArtwork("")
			if convErr == nil {
				artwork.Artist.UID = t.resolveAuthorUID(ctx, vxResp.UserScreenName)
				return artwork, nil
			}
			vxErr = convErr
		}
		if fxErr != nil {
			return nil, fmt.Errorf("%w (vxtwitter fallback: %v)", fxErr, vxErr)
		}
		return nil, vxErr
	}

	if fxErr != nil {
		return nil, fxErr
	}
	return nil, ErrRequestFailed
}

func (t *Twitter) fxAPIBaseURL() string {
	if t.fxBaseURL != "" {
		return strings.TrimRight(t.fxBaseURL, "/")
	}
	domain := strings.TrimSpace(t.cfg.FxTwitterDomain)
	if domain == "" {
		return ""
	}
	return "https://api." + domain
}

func (t *Twitter) vxAPIBaseURL() string {
	if t.vxBaseURL != "" {
		return strings.TrimRight(t.vxBaseURL, "/")
	}
	domain := strings.TrimSpace(t.cfg.VxTwitterDomain)
	if domain == "" {
		return ""
	}
	return "https://api." + domain
}

func (Namer) MatchesSourceURL(text string) (string, bool) {
	matches := twitterSourceURLRegexp.FindString(text)
	if len(matches) == 0 {
		return "", false
	}
	tweet := getTweetPath(text)
	if tweet == "" {
		return "", false
	}
	commonUrl, err := url.JoinPath("https://x.com", tweet)
	if err != nil {
		return "", false
	}
	return commonUrl, true
}

func (Namer) PrettyFileName(artwork shared.ArtworkLike, picture shared.PictureLike) string {
	original := picture.GetOriginal()
	urlSplit := strings.Split(original, "?")
	if len(urlSplit) > 1 {
		original = strings.Join(urlSplit[:len(urlSplit)-1], "?")
	}
	tweetID := strings.Split(artwork.GetSourceURL(), "/")[len(strings.Split(artwork.GetSourceURL(), "/"))-1]
	return "twitter_" + tweetID + "_" + strconv.Itoa(int(picture.GetIndex())) + path.Ext(original)
}
