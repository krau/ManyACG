package bilibili

import (
	"errors"
	"fmt"
	"regexp"
)

const (
	bilibiliAPIBaseURL = "https://api.bilibili.com"

	webDynamicAPIPath     = "/x/polymer/web-dynamic/v1/detail"
	desktopDynamicAPIPath = "/x/polymer/web-dynamic/desktop/v1/detail"
	buvidSPIPath          = "/x/frontend/finger/spi"
	climbWuzhiPath        = "/x/internal/gaia-gateway/ExClimbWuzhi"
	wbiNavPath            = "/x/web-interface/nav"

	defaultSPMPrefix  = "333.1387"
	dynamicItemSource = "https://t.bilibili.com/"
)

var dynamicURLRegexp = regexp.MustCompile(`t.bilibili.com/(\d+)|bilibili.com/opus/(\d+)`)

var (
	ErrRequestFailed  = errors.New("request bilibili dynamic url failed")
	ErrRiskControl    = errors.New("bilibili risk control rejected request")
	ErrRateLimited    = errors.New("bilibili rate limited request")
	ErrIndexOOB       = errors.New("index out of artwork pictures bounds")
	ErrInvalidURL     = errors.New("invalid bilibili dynamic url")
	ErrInvalidArtwork = errors.New("invalid artwork")
)

func apiResponseError(code int, message string) error {
	switch code {
	case -352, -403:
		return fmt.Errorf("%w: code %d: %s", ErrRiskControl, code, message)
	case -412:
		return fmt.Errorf("%w: code %d: %s", ErrRateLimited, code, message)
	default:
		return fmt.Errorf("bilibili api error: code %d: %s", code, message)
	}
}
