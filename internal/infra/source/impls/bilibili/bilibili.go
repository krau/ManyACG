package bilibili

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/model/dto"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/krau/ManyACG/pkg/strutil"

	"github.com/imroc/req/v3"
)

const (
	riskSessionTTL = 30 * time.Minute
	wbiKeyTTL      = time.Hour
	fetchAttempts  = 3
)

type Namer struct{}

type Bilibili struct {
	Namer
	reqClient    *req.Client
	cfg          runtimecfg.SourceBilibiliConfig
	apiBaseURL   string
	retryDelay   time.Duration
	riskMu       sync.Mutex
	cookies      []*http.Cookie
	cookiesAt    time.Time
	wbiMu        sync.Mutex
	wbiKey       string
	wbiKeyExpire time.Time
}

func Init() {
	cfg := runtimecfg.Get().Source.Bilibili
	if cfg.Disable {
		return
	}
	// Cookies are managed explicitly so a refresh cannot leave a stale cookie
	// in req's automatic jar.
	client := req.C().SetCommonRetryCount(5).ImpersonateChrome().SetCookieJar(nil)
	if runtimecfg.Get().Source.Proxy != "" {
		client.SetProxyURL(runtimecfg.Get().Source.Proxy)
	}
	source.Register(shared.SourceTypeBilibili, func() source.ArtworkSource {
		return &Bilibili{
			cfg:        runtimecfg.Get().Source.Bilibili,
			reqClient:  client,
			apiBaseURL: bilibiliAPIBaseURL,
			retryDelay: 500 * time.Millisecond,
		}
	})
}

func (b *Bilibili) GetArtworkInfo(ctx context.Context, sourceURL string) (*dto.FetchedArtwork, error) {
	dynamicID := getDynamicID(sourceURL)
	if dynamicID == "" {
		return nil, ErrInvalidURL
	}

	var lastErr error
	for attempt := range fetchAttempts {
		webResp, err := b.reqWebDynamicApiResp(ctx, dynamicID)
		if err == nil {
			artwork, err := webResp.ToArtwork()
			if err == nil {
				return artwork, nil
			}
			if errors.Is(err, ErrInvalidURL) || errors.Is(err, ErrInvalidArtwork) {
				return nil, err
			}
			lastErr = err
		} else {
			lastErr = err
		}

		if !errors.Is(lastErr, ErrRiskControl) || attempt == fetchAttempts-1 {
			break
		}

		b.invalidateWBIKey()
		if attempt > 0 {
			b.invalidateRiskSession()
		}
		log.Warn("bilibili detail request hit risk control, retrying",
			"dynamic_id", dynamicID, "attempt", attempt+1)
		timer := time.NewTimer(b.retryDelay * time.Duration(attempt+1))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if lastErr == nil {
		lastErr = ErrRequestFailed
	}
	return nil, fmt.Errorf("fetch bilibili dynamic %s: %w", dynamicID, lastErr)
}

func (Namer) MatchesSourceURL(text string) (string, bool) {
	dynamicID := getDynamicID(text)
	if dynamicID == "" {
		return "", false
	}
	return "https://t.bilibili.com/" + dynamicID, true
}

func (Namer) PrettyFileName(artwork shared.ArtworkLike, picture shared.PictureLike) string {
	id := getDynamicID(artwork.GetSourceURL())
	ext, _ := strutil.GetFileExtFromURL(picture.GetOriginal())
	if id == "" {
		return fmt.Sprintf("bilibili_%s%s", strutil.MD5Hash(picture.GetOriginal()), ext)
	}
	return fmt.Sprintf("bilibili_%s_%d%s", id, picture.GetIndex(), ext)
}
