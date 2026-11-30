package bilibili

import (
	"net/url"
	"testing"
	"time"
)

func TestWBIRequestSignature(t *testing.T) {
	const key = "ea1db124af3c7062474693fa704f4ff8"
	params := url.Values{
		"features": {"itemOpusStyle"},
		"id":       {"1276360385150058504"},
		"platform": {"web"},
	}
	fixedTime := time.Unix(1796015516, 0)
	signed := signWBI(params, key, fixedTime)

	if got := signed.Get("wts"); got != "1796015516" {
		t.Fatalf("wts = %q", got)
	}
	if got := signed.Get("w_rid"); got != "b2827acbc565c0338495122c146877e1" {
		t.Fatalf("w_rid = %q", got)
	}
	if params.Has("w_rid") {
		t.Fatal("signWBI mutated its input")
	}
}

func TestMixinKey(t *testing.T) {
	const (
		imgKey = "7cd084941338484aae1ad9425b84077c"
		subKey = "4932caff0ff746eab6f01bf08b70ac45"
	)
	if got, want := mixinKey(imgKey, subKey), "ea1db124af3c7062474693fa704f4ff8"; got != want {
		t.Fatalf("mixinKey() = %q, want %q", got, want)
	}
}
