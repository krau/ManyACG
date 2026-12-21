package twitter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/krau/ManyACG/pkg/log"
)

var (
	twitterSourceURLRegexp *regexp.Regexp = regexp.MustCompile(`(?:twitter|x)\.com/([^/]+)/status/(\d+)`)
	trailingTCORegexp      *regexp.Regexp = regexp.MustCompile(`(?:^|\s+)https?://t\.co/[A-Za-z0-9]+\s*$`)
)

func stripTrailingTCO(text string) string {
	return strings.TrimSpace(trailingTCORegexp.ReplaceAllString(text, ""))
}

func (t *Twitter) reqApiResp(ctx context.Context, reqURL string) (*FxTwitterApiResp, error) {
	resp, err := t.reqClient.R().SetContext(ctx).Get(reqURL)
	if err != nil {
		return nil, ErrRequestFailed
	}
	var fxTwitterApiResp FxTwitterApiResp
	err = json.Unmarshal(resp.Bytes(), &fxTwitterApiResp)
	if err != nil {
		return nil, err
	}
	return &fxTwitterApiResp, nil
}

func (t *Twitter) reqVxApiResp(ctx context.Context, reqURL string) (*VxTwitterApiResp, error) {
	resp, err := t.reqClient.R().SetContext(ctx).Get(reqURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequestFailed, err)
	}
	if !resp.IsSuccessState() {
		return nil, fmt.Errorf("%w: vxtwitter status %d", ErrRequestFailed, resp.StatusCode)
	}
	var vxResp VxTwitterApiResp
	if err := json.Unmarshal(resp.Bytes(), &vxResp); err != nil {
		return nil, fmt.Errorf("%w: vxtwitter returned invalid response", ErrRequestFailed)
	}
	return &vxResp, nil
}

// resolveAuthorUID looks up the numeric Twitter user ID because vxtwitter's
// status endpoint omits it; falls back to lowercased screen_name for
// age-restricted accounts whose profiles are inaccessible without login.
func (t *Twitter) resolveAuthorUID(ctx context.Context, screenName string) string {
	escaped := url.PathEscape(screenName)

	if vxBase := t.vxAPIBaseURL(); vxBase != "" {
		resp, err := t.reqClient.R().SetContext(ctx).Get(fmt.Sprintf("%s/%s", vxBase, escaped))
		if err == nil && resp.IsSuccessState() {
			var user VxTwitterUserResp
			if json.Unmarshal(resp.Bytes(), &user) == nil && user.Error == "" {
				if id := strings.TrimSpace(user.ID.String()); id != "" && id != "0" {
					return id
				}
			}
		}
	}

	if fxBase := t.fxAPIBaseURL(); fxBase != "" {
		resp, err := t.reqClient.R().SetContext(ctx).Get(fmt.Sprintf("%s/%s", fxBase, escaped))
		if err == nil && resp.IsSuccessState() {
			var userResp FxTwitterUserResp
			if json.Unmarshal(resp.Bytes(), &userResp) == nil && userResp.Code == 200 && userResp.User != nil {
				if id := strings.TrimSpace(userResp.User.ID); id != "" {
					return id
				}
			}
		}
	}

	log.Warn("failed to resolve numeric twitter author uid, falling back to screen_name",
		"screen_name", screenName)
	return strings.ToLower(screenName)
}

func getTweetID(sourceURL string) string {
	matches := twitterSourceURLRegexp.FindStringSubmatch(sourceURL)
	if len(matches) < 3 {
		return ""
	}
	return matches[2]
}

func getTweetPath(sourceURL string) string {
	matches := twitterSourceURLRegexp.FindStringSubmatch(sourceURL)
	if len(matches) < 3 {
		return ""
	}
	return matches[1] + "/status/" + matches[2]
}
