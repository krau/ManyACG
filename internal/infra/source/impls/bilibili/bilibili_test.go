package bilibili

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imroc/req/v3"
)

func TestGetArtworkInfoRetriesRiskControl(t *testing.T) {
	var (
		detailRequests atomic.Int32
		spiRequests    atomic.Int32
		gatewayPosts   atomic.Int32
	)

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case buvidSPIPath:
			spiRequests.Add(1)
			fmt.Fprint(response, `{"code":0,"data":{"b_3":"test-buvid3","b_4":"test-buvid4"}}`)
		case climbWuzhiPath:
			gatewayPosts.Add(1)
			var body struct {
				Payload string `json:"payload"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body.Payload == "" {
				http.Error(response, "invalid fingerprint payload", http.StatusBadRequest)
				return
			}
			fmt.Fprint(response, `{"code":0,"message":"0"}`)
		case wbiNavPath:
			fmt.Fprint(response, `{"code":-101,"data":{"wbi_img":{
				"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png",
				"sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"
			}}}`)
		case webDynamicAPIPath:
			attempt := detailRequests.Add(1)
			query := request.URL.Query()
			if query.Get("features") != "itemOpusStyle" {
				t.Errorf("features = %q", query.Get("features"))
			}
			if request.Header.Get("Referer") == "" {
				t.Error("missing referer")
			}
			cookie, err := request.Cookie("buvid_fp")
			if err != nil || cookie.Value == "" {
				t.Errorf("missing buvid_fp cookie: %v", err)
			}
			if attempt < 3 {
				fmt.Fprint(response, `{"code":-352,"message":"-352"}`)
				return
			}
			fmt.Fprint(response, successfulDynamicFixture)
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()

	source := &Bilibili{
		reqClient:  req.C().ImpersonateChrome().SetCommonRetryCount(0).SetCookieJar(nil),
		apiBaseURL: server.URL,
		retryDelay: time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	artwork, err := source.GetArtworkInfo(ctx, "https://t.bilibili.com/1276360385150058504")
	if err != nil {
		t.Fatal(err)
	}
	if artwork.Title != "bilibili/1276360385150058504" {
		t.Fatalf("title = %q", artwork.Title)
	}
	if detailRequests.Load() != 3 {
		t.Fatalf("detail requests = %d, want 3", detailRequests.Load())
	}
	if spiRequests.Load() != 2 || gatewayPosts.Load() != 2 {
		t.Fatalf("risk session refreshes = spi:%d gateway:%d, want 2 each", spiRequests.Load(), gatewayPosts.Load())
	}
	if len(artwork.Pictures) != 1 || !strings.HasPrefix(artwork.Pictures[0].Original, "https://") {
		t.Fatalf("unexpected pictures: %+v", artwork.Pictures)
	}
}

const successfulDynamicFixture = `{
	"code": 0,
	"message": "0",
	"data": {
		"item": {
			"id_str": "1276360385150058504",
			"type": "DYNAMIC_TYPE_DRAW",
			"modules": {
				"module_author": {"name": "test-artist", "mid": 24894709},
				"module_dynamic": {
					"major": {
						"type": "MAJOR_TYPE_OPUS",
						"opus": {
							"title": "",
							"summary": {"text": "test artwork"},
							"pics": [{
								"url": "http://i0.hdslb.com/bfs/new_dyn/example.png",
								"width": 4187,
								"height": 5436
							}]
						}
					}
				}
			}
		}
	}
}`
