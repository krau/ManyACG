package service

import (
	"context"
	"strings"
	"testing"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
)

type stubSourceArtRepo struct {
	repo.Artwork
	byURL map[string]*entity.Artwork
	calls int
}

func (r *stubSourceArtRepo) GetArtworkByURL(_ context.Context, url string) (*entity.Artwork, error) {
	r.calls++
	if aw, ok := r.byURL[url]; ok {
		return aw, nil
	}
	return nil, errs.ErrRecordNotFound
}

type stubSourceRepos struct {
	repo.Repositories
	art *stubSourceArtRepo
}

func (r *stubSourceRepos) Artwork() repo.Artwork { return r.art }

type pixivTestNamer struct{}

func (pixivTestNamer) MatchesSourceURL(text string) (string, bool) {
	const prefix = "https://www.pixiv.net/artworks/"
	idx := strings.Index(text, prefix)
	if idx < 0 {
		return "", false
	}
	rest := text[idx:]
	if sp := strings.IndexAny(rest, " \t\r\n"); sp > 0 {
		rest = rest[:sp]
	}
	return rest, true
}

func (pixivTestNamer) PrettyFileName(_ shared.ArtworkLike, pic shared.PictureLike) string {
	return pic.GetOriginal()
}

func TestFindSourceURLInText(t *testing.T) {
	ctx := context.Background()
	fanboxURL := "https://creator.fanbox.cc/posts/12345"
	fantiaSlashURL := "https://fantia.jp/posts/99999/"
	manualURL := "manyacg://manual/678901234567890123456789"

	artRepo := &stubSourceArtRepo{
		byURL: map[string]*entity.Artwork{
			fanboxURL:      {SourceURL: fanboxURL, SourceType: shared.SourceTypeFanbox},
			fantiaSlashURL: {SourceURL: fantiaSlashURL, SourceType: shared.SourceTypeFantia},
			manualURL:      {SourceURL: manualURL, SourceType: shared.SourceTypeManual},
		},
	}
	namers := map[shared.SourceType]source.ArtworkNamer{
		shared.SourceTypePixiv: pixivTestNamer{},
	}
	serv := NewService(&stubSourceRepos{art: artRepo}, nil, nil, nil, namers, runtimecfg.StorageConfig{})

	t.Run("plain chat message makes zero DB calls", func(t *testing.T) {
		artRepo.calls = 0
		if got := serv.FindSourceURLInText(ctx, "hello world 没有链接"); got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
		if artRepo.calls != 0 {
			t.Fatalf("expected 0 DB calls, got %d", artRepo.calls)
		}
	})

	t.Run("registered crawler URL matches without DB call", func(t *testing.T) {
		artRepo.calls = 0
		if got := serv.FindSourceURLInText(ctx, "check https://www.pixiv.net/artworks/42"); got != "https://www.pixiv.net/artworks/42" {
			t.Fatalf("unexpected crawler URL: %q", got)
		}
		if artRepo.calls != 0 {
			t.Fatalf("expected 0 DB calls for crawler match, got %d", artRepo.calls)
		}
	})

	t.Run("stored imported URL matches directly", func(t *testing.T) {
		if got := serv.FindSourceURLInText(ctx, fanboxURL); got != fanboxURL {
			t.Fatalf("got %q, want %q", got, fanboxURL)
		}
	})

	t.Run("stored imported URL matches after normalization and punctuation trimming", func(t *testing.T) {
		text := "看这张（HTTPS://Creator.Fanbox.CC:443/posts/12345#top），太好看了！"
		if got := serv.FindSourceURLInText(ctx, text); got != fanboxURL {
			t.Fatalf("got %q, want %q", got, fanboxURL)
		}
	})

	t.Run("trailing slash mismatch resolves to stored URL", func(t *testing.T) {
		if got := serv.FindSourceURLInText(ctx, fanboxURL+"/"); got != fanboxURL {
			t.Fatalf("got %q, want %q", got, fanboxURL)
		}
		if got := serv.FindSourceURLInText(ctx, "https://fantia.jp/posts/99999"); got != fantiaSlashURL {
			t.Fatalf("got %q, want %q", got, fantiaSlashURL)
		}
	})

	t.Run("multiple URLs skips unknown and returns stored URL", func(t *testing.T) {
		text := "https://example.com/nope " + fanboxURL
		if got := serv.FindSourceURLInText(ctx, text); got != fanboxURL {
			t.Fatalf("got %q, want %q", got, fanboxURL)
		}
	})

	t.Run("unknown external URL returns empty", func(t *testing.T) {
		if got := serv.FindSourceURLInText(ctx, "https://google.com/search?q=test"); got != "" {
			t.Fatalf("expected empty for unknown URL, got %q", got)
		}
	})

	t.Run("stored manual URI matches", func(t *testing.T) {
		if got := serv.FindSourceURLInText(ctx, "/files "+manualURL); got != manualURL {
			t.Fatalf("got %q, want %q", got, manualURL)
		}
		if got := serv.FindSourceURLInText(ctx, "manyacg://manual/000000000000000000000000"); got != "" {
			t.Fatalf("expected empty for unknown manual URI, got %q", got)
		}
	})
}
