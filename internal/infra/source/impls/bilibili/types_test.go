package bilibili

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestWebDynamicDrawFallback(t *testing.T) {
	const raw = `{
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
							"type": "MAJOR_TYPE_DRAW",
							"opus": null,
							"draw": {
								"items": [{
									"src": "http://i0.hdslb.com/bfs/new_dyn/example.png",
									"width": "4187",
									"height": "5436"
								}]
							}
						}
					}
				}
			}
		}
	}`

	var response BilibiliWebDynamicApiResp
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatal(err)
	}
	artwork, err := response.ToArtwork()
	if err != nil {
		t.Fatal(err)
	}
	if artwork.SourceURL != "https://t.bilibili.com/1276360385150058504" {
		t.Fatalf("source url = %q", artwork.SourceURL)
	}
	if len(artwork.Pictures) != 1 {
		t.Fatalf("picture count = %d", len(artwork.Pictures))
	}
	picture := artwork.Pictures[0]
	if picture.Original != "https://i0.hdslb.com/bfs/new_dyn/example.png" {
		t.Fatalf("original url = %q", picture.Original)
	}
	if picture.Width != 4187 || picture.Height != 5436 {
		t.Fatalf("dimensions = %dx%d", picture.Width, picture.Height)
	}
}

func TestWebDynamicRiskControlError(t *testing.T) {
	response := BilibiliWebDynamicApiResp{Code: -352, Message: "-352"}
	if _, err := response.ToArtwork(); !errors.Is(err, ErrRiskControl) {
		t.Fatalf("error = %v, want ErrRiskControl", err)
	}
}
