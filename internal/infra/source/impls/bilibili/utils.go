package bilibili

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/imroc/req/v3"
	"github.com/krau/ManyACG/pkg/reutil"
)

func getDynamicID(url string) string {
	id, ok := reutil.GetLatestNumberFromString(dynamicURLRegexp.FindString(url))
	if !ok {
		return ""
	}
	return id
}

func (b *Bilibili) reqWebDynamicApiResp(ctx context.Context, dynamicID string) (*BilibiliWebDynamicApiResp, error) {
	cookies, err := b.riskCookies(ctx, dynamicItemSource+dynamicID)
	if err != nil {
		return nil, err
	}

	params := b.dynamicQueryParams(ctx, cookies, dynamicID)
	apiURL := b.apiURL(webDynamicAPIPath) + "?" + params.Encode()
	resp, err := b.apiRequest(ctx, cookies).Get(apiURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequestFailed, err)
	}
	if status := resp.GetStatusCode(); status == http.StatusTooManyRequests || status == http.StatusPreconditionFailed {
		return nil, fmt.Errorf("%w: http %d", ErrRateLimited, status)
	} else if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: http %d", ErrRequestFailed, status)
	}

	var parsed BilibiliWebDynamicApiResp
	if err := json.Unmarshal(resp.Bytes(), &parsed); err != nil {
		return nil, fmt.Errorf("decode bilibili dynamic response: %w", err)
	}
	return &parsed, nil
}

func (b *Bilibili) reqDesktopDynamicApiResp(ctx context.Context, dynamicID string) (*BilibiliDesktopDynamicApiResp, error) {
	cookies, err := b.riskCookies(ctx, dynamicItemSource+dynamicID)
	if err != nil {
		return nil, err
	}

	params := url.Values{"id": {dynamicID}}
	apiURL := b.apiURL(desktopDynamicAPIPath) + "?" + params.Encode()
	resp, err := b.apiRequest(ctx, cookies).Get(apiURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequestFailed, err)
	}
	if status := resp.GetStatusCode(); status == http.StatusTooManyRequests || status == http.StatusPreconditionFailed {
		return nil, fmt.Errorf("%w: http %d", ErrRateLimited, status)
	} else if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: http %d", ErrRequestFailed, status)
	}

	var parsed BilibiliDesktopDynamicApiResp
	if err := json.Unmarshal(resp.Bytes(), &parsed); err != nil {
		return nil, fmt.Errorf("decode bilibili desktop dynamic response: %w", err)
	}
	return &parsed, nil
}

func (b *Bilibili) apiRequest(ctx context.Context, cookies []*http.Cookie) *req.Request {
	return b.reqClient.R().
		SetContext(ctx).
		SetCookies(cookies...).
		SetHeader("Accept", "application/json, text/plain, */*").
		SetHeader("Referer", dynamicItemSource).
		SetHeader("Sec-Fetch-Site", "same-site").
		SetHeader("Sec-Fetch-Mode", "cors").
		SetHeader("Sec-Fetch-Dest", "empty")
}

func (b *Bilibili) dynamicQueryParams(ctx context.Context, cookies []*http.Cookie, dynamicID string) url.Values {
	// itemOpusStyle makes the web API return the Opus structure used by the
	// current client; the parser still accepts the legacy draw structure.
	params := url.Values{
		"id":                     {dynamicID},
		"timezone_offset":        {"-480"},
		"platform":               {"web"},
		"gaia_source":            {"main_web"},
		"x-bili-device-req-json": {`{"platform":"web","device":"pc"}`},
		"x-bili-web-req-json":    {fmt.Sprintf(`{"spm_id":"%s"}`, defaultSPMPrefix)},
		"features":               {"itemOpusStyle"},
		"dm_img_list":            {"[]"},
		"dm_img_str":             {""},
		"dm_cover_img_str":       {fakeDMCoverImgStr()},
		"dm_img_inter":           {`{"ds":[],"wh":[0,0,0],"of":[0,0,0]}`},
	}
	key, err := b.wbiMixinKey(ctx, cookies)
	if err != nil {
		return params
	}
	return signWBI(params, key, time.Now())
}

func (b *Bilibili) apiURL(path string) string {
	base := strings.TrimRight(b.apiBaseURL, "/")
	if base == "" {
		base = bilibiliAPIBaseURL
	}
	return base + path
}

func (b *Bilibili) invalidateWBIKey() {
	b.wbiMu.Lock()
	b.wbiKey = ""
	b.wbiKeyExpire = time.Time{}
	b.wbiMu.Unlock()
}

func (b *Bilibili) invalidateRiskSession() {
	b.riskMu.Lock()
	b.cookies = nil
	b.cookiesAt = time.Time{}
	b.riskMu.Unlock()
	b.invalidateWBIKey()
}
