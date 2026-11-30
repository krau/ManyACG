package bilibili

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/krau/ManyACG/pkg/log"
)

const fakeDMPlatform = "ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero) (0x0000C0XX)), SwiftShader driver)Google Inc. (Google)"

var mixinKeyEncTab = [...]int{
	46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35, 27, 43, 5, 49,
	33, 9, 42, 19, 29, 28, 14, 39, 12, 38, 41, 13, 37, 48, 7, 16, 24, 55, 40,
	61, 26, 17, 0, 1, 60, 51, 30, 4, 22, 25, 54, 21, 56, 59, 6, 63, 57, 62, 11,
	36, 20, 34, 44, 52,
}

func (b *Bilibili) riskCookies(ctx context.Context, postURL string) ([]*http.Cookie, error) {
	b.riskMu.Lock()
	defer b.riskMu.Unlock()

	// Reuse one browser identity. Generating a fresh fingerprint for every
	// request is itself a strong bot signal.
	if len(b.cookies) > 0 && time.Since(b.cookiesAt) < riskSessionTTL {
		return cloneCookies(b.cookies), nil
	}

	cookies, err := b.newRiskCookies(ctx, postURL)
	if err != nil {
		return nil, err
	}
	b.cookies = cloneCookies(cookies)
	b.cookiesAt = time.Now()
	return cookies, nil
}

func (b *Bilibili) newRiskCookies(ctx context.Context, postURL string) ([]*http.Cookie, error) {
	uuid, err := randomUUID()
	if err != nil {
		return nil, fmt.Errorf("generate bilibili device id: %w", err)
	}

	cookies := map[string]string{
		"_uuid": uuid,
		"b_nut": strconv.FormatInt(time.Now().Unix(), 10),
	}
	if buvid3, buvid4, err := b.fetchBuvid(ctx, cookies); err != nil {
		log.Warn("bilibili: failed to fetch buvid cookies", "err", err)
	} else {
		cookies["buvid3"] = buvid3
		cookies["buvid4"] = buvid4
	}

	payload, err := buildActivationPayload(uuid, postURL, defaultSPMPrefix)
	if err != nil {
		return nil, fmt.Errorf("build bilibili fingerprint payload: %w", err)
	}
	cookies["buvid_fp"] = genBuvidFP(payload, 31)

	result := cookieSlice(cookies)
	if err := b.submitClimbWuzhi(ctx, result, payload); err != nil {
		log.Warn("bilibili: failed to activate buvid fingerprint", "err", err)
	}
	return result, nil
}

func (b *Bilibili) fetchBuvid(ctx context.Context, cookies map[string]string) (string, string, error) {
	resp, err := b.apiRequest(ctx, cookieSlice(cookies)).Get(b.apiURL(buvidSPIPath))
	if err != nil {
		return "", "", err
	}
	if resp.GetStatusCode() != http.StatusOK {
		return "", "", fmt.Errorf("http %d", resp.GetStatusCode())
	}
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Buvid3 string `json:"b_3"`
			Buvid4 string `json:"b_4"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Bytes(), &parsed); err != nil {
		return "", "", err
	}
	if parsed.Code != 0 {
		return "", "", apiResponseError(parsed.Code, "buvid spi")
	}
	if parsed.Data.Buvid3 == "" || parsed.Data.Buvid4 == "" {
		return "", "", fmt.Errorf("buvid spi returned empty cookies")
	}
	return parsed.Data.Buvid3, parsed.Data.Buvid4, nil
}

func (b *Bilibili) submitClimbWuzhi(ctx context.Context, cookies []*http.Cookie, payload []byte) error {
	body := struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)}
	resp, err := b.apiRequest(ctx, cookies).
		SetHeader("Origin", dynamicItemSource).
		SetBodyJsonMarshal(body).
		Post(b.apiURL(climbWuzhiPath))
	if err != nil {
		return err
	}
	if resp.GetStatusCode() != http.StatusOK {
		return fmt.Errorf("http %d", resp.GetStatusCode())
	}
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(resp.Bytes(), &parsed); err != nil {
		return err
	}
	if parsed.Code != 0 {
		return apiResponseError(parsed.Code, parsed.Message)
	}
	return nil
}

func (b *Bilibili) wbiMixinKey(ctx context.Context, cookies []*http.Cookie) (string, error) {
	b.wbiMu.Lock()
	defer b.wbiMu.Unlock()

	if b.wbiKey != "" && time.Now().Before(b.wbiKeyExpire) {
		return b.wbiKey, nil
	}

	resp, err := b.apiRequest(ctx, cookies).Get(b.apiURL(wbiNavPath))
	if err != nil {
		return "", err
	}
	if resp.GetStatusCode() != http.StatusOK {
		return "", fmt.Errorf("http %d", resp.GetStatusCode())
	}
	var parsed struct {
		Data *struct {
			WbiImg *struct {
				ImgURL string `json:"img_url"`
				SubURL string `json:"sub_url"`
			} `json:"wbi_img"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Bytes(), &parsed); err != nil {
		return "", err
	}
	if parsed.Data == nil || parsed.Data.WbiImg == nil {
		return "", fmt.Errorf("wbi keys missing from nav response")
	}
	imgKey := urlFileStem(parsed.Data.WbiImg.ImgURL)
	subKey := urlFileStem(parsed.Data.WbiImg.SubURL)
	if imgKey == "" || subKey == "" {
		return "", fmt.Errorf("wbi keys are empty")
	}

	key := mixinKey(imgKey, subKey)
	if key == "" {
		return "", fmt.Errorf("wbi keys have an unexpected format")
	}
	b.wbiKey = key
	b.wbiKeyExpire = time.Now().Add(wbiKeyTTL)
	return b.wbiKey, nil
}

func mixinKey(imgKey, subKey string) string {
	raw := imgKey + subKey
	if len(raw) < 64 {
		return ""
	}
	var builder strings.Builder
	builder.Grow(32)
	for _, index := range mixinKeyEncTab {
		builder.WriteByte(raw[index])
	}
	return builder.String()[:32]
}

func signWBI(params url.Values, key string, now time.Time) url.Values {
	signed := make(url.Values, len(params)+2)
	for name, values := range params {
		signed[name] = append([]string(nil), values...)
	}
	signed.Set("wts", strconv.FormatInt(now.Unix(), 10))
	signed.Set("w_rid", wbiRID(signed, key))
	return signed
}

func wbiRID(params url.Values, key string) string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)

	var query strings.Builder
	for i, name := range names {
		if i > 0 {
			query.WriteByte('&')
		}
		value := strings.NewReplacer("!", "", "'", "", "(", "", ")", "", "*", "").Replace(params.Get(name))
		query.WriteString(url.QueryEscape(name))
		query.WriteByte('=')
		query.WriteString(strings.ReplaceAll(url.QueryEscape(value), "+", "%20"))
	}
	sum := md5.Sum([]byte(query.String() + key))
	return hex.EncodeToString(sum[:])
}

func fakeDMCoverImgStr() string {
	encoded := base64.StdEncoding.EncodeToString([]byte(fakeDMPlatform))
	if len(encoded) < 2 {
		return encoded
	}
	return encoded[:len(encoded)-2]
}

func urlFileStem(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	name := path.Base(parsed.Path)
	return strings.TrimSuffix(name, path.Ext(name))
}

func randomUUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:], nil
}

func cookieSlice(cookies map[string]string) []*http.Cookie {
	result := make([]*http.Cookie, 0, len(cookies))
	for name, value := range cookies {
		result = append(result, &http.Cookie{Name: name, Value: value})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}

func cloneCookies(cookies []*http.Cookie) []*http.Cookie {
	result := make([]*http.Cookie, 0, len(cookies))
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}
		cloned := *cookie
		result = append(result, &cloned)
	}
	return result
}
