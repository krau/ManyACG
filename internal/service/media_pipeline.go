package service

import (
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/gabriel-vasile/mimetype"
	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/pkg/mediatool"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/krau/ManyACG/pkg/osutil"
	"github.com/krau/ManyACG/pkg/strutil"
	"github.com/samber/oops"
	"github.com/unvgo/ouid"
	_ "golang.org/x/image/webp"
)

type pictureCacheLock struct {
	held chan struct{}
	refs int
}

var (
	pictureCacheMu    sync.Mutex
	pictureCacheLocks = make(map[string]*pictureCacheLock)
)

func acquirePictureCacheLock(ctx context.Context, url string) (*pictureCacheLock, error) {
	pictureCacheMu.Lock()
	lock := pictureCacheLocks[url]
	if lock == nil {
		lock = &pictureCacheLock{held: make(chan struct{}, 1)}
		pictureCacheLocks[url] = lock
	}
	lock.refs++
	pictureCacheMu.Unlock()

	select {
	case lock.held <- struct{}{}:
		if err := ctx.Err(); err != nil {
			releasePictureCacheLock(url, lock)
			return nil, err
		}
		return lock, nil
	case <-ctx.Done():
		forgetPictureCacheLock(url, lock)
		return nil, ctx.Err()
	}
}

func releasePictureCacheLock(url string, lock *pictureCacheLock) {
	<-lock.held
	forgetPictureCacheLock(url, lock)
}

func forgetPictureCacheLock(url string, lock *pictureCacheLock) {
	pictureCacheMu.Lock()
	defer pictureCacheMu.Unlock()
	lock.refs--
	if lock.refs == 0 {
		delete(pictureCacheLocks, url)
	}
}

// DownloadAndDecodePicture downloads a picture and decodes it.
// If the cached file cannot be decoded (e.g. truncated by a previous interruption),
// it removes the corrupt cache file and retries the download once.
func (s *Service) DownloadAndDecodePicture(ctx context.Context, url string) (*osutil.File, image.Image, error) {
	// Serialize decoding and cache invalidation for the same URL so a stale failure cannot evict a fresh download.
	lock, err := acquirePictureCacheLock(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	defer releasePictureCacheLock(url, lock)

	file, err := s.DownloadOriginFile(ctx, url)
	if err != nil {
		return nil, nil, oops.Wrapf(err, "failed to download")
	}
	img, _, err := image.Decode(file)
	if err == nil {
		return file, img, nil
	}
	log.Warn("cached picture is not decodable, downloading again", "url", url, "err", err)
	path := file.Name()
	file.Close()
	if rmErr := osutil.RemoveNow(path); rmErr != nil {
		log.Warn("failed to remove undecodable cache file", "path", path, "err", rmErr)
	}
	file, err = s.DownloadOriginFile(ctx, url)
	if err != nil {
		return nil, nil, oops.Wrapf(err, "failed to download")
	}
	img, _, err = image.Decode(file)
	if err != nil {
		file.Close()
		return nil, nil, oops.Wrapf(err, "failed to decode")
	}
	return file, img, nil
}

// GetCachedPicturePreviewFile returns an open reader for a cached picture at the requested size
// ("thumb", "regular", or "original") and its detected MIME type. Callers must close the returned reader.
func (s *Service) GetCachedPicturePreviewFile(ctx context.Context, pic *entity.CachedPicture, size string) (io.ReadCloser, string, error) {
	if pic == nil {
		return nil, "", oops.New("picture is nil")
	}
	switch size {
	case "thumb", "regular", "original":
	default:
		size = "regular"
	}

	var detail *shared.StorageDetail
	switch size {
	case "thumb":
		detail = pic.StorageInfo.Thumb
	case "regular":
		detail = pic.StorageInfo.Regular
	case "original":
		detail = pic.StorageInfo.Original
	}
	if detail != nil && !detail.IsZero() {
		f, err := s.StorageGetFile(ctx, *detail)
		if err == nil {
			mimeStr := detail.Mime
			if mimeStr == "" {
				if mtype, mErr := mimetype.DetectFile(f.Name()); mErr == nil && mtype != nil {
					mimeStr = mtype.String()
				}
			}
			return f, mimeStr, nil
		}
		log.Warn("failed to get cached picture from storage, falling back to download", "err", err)
	}

	// Coordinate with DownloadAndDecodePicture so a concurrent cache eviction cannot remove the file before it is opened.
	lock, err := acquirePictureCacheLock(ctx, pic.Original)
	if err != nil {
		return nil, "", err
	}
	defer releasePictureCacheLock(pic.Original, lock)

	origFile, err := s.DownloadOriginFile(ctx, pic.Original)
	if err != nil {
		return nil, "", oops.Wrapf(err, "download cached picture")
	}

	if size == "original" {
		mimeStr := ""
		if mtype, mErr := mimetype.DetectFile(origFile.Name()); mErr == nil && mtype != nil {
			mimeStr = mtype.String()
		}
		return origFile, mimeStr, nil
	}

	maxEdge := 1600
	if size == "thumb" {
		maxEdge = 500
	}
	cacheDir := s.storCfg.CacheDir
	if cacheDir == "" {
		cacheDir = os.TempDir()
	}
	previewDir := filepath.Join(cacheDir, "preview")
	if err := os.MkdirAll(previewDir, 0o755); err != nil {
		_ = origFile.Close()
		return nil, "", oops.Wrapf(err, "create preview dir")
	}
	targetBase := filepath.Join(previewDir, fmt.Sprintf("%s_%s_%s.tmp-preview.jpg", strutil.MD5Hash(pic.Original), size, ouid.New().Hex()))
	compressedPath, err := mediatool.CompressImg(origFile.Name(), targetBase, "jpg", maxEdge)
	if err != nil {
		// Fallback to original file if compression fails (e.g. animated or exotic format).
		log.Warn("failed to compress cached preview, serving original", "url", pic.Original, "err", err)
		mimeStr := ""
		if mtype, mErr := mimetype.DetectFile(origFile.Name()); mErr == nil && mtype != nil {
			mimeStr = mtype.String()
		}
		return origFile, mimeStr, nil
	}
	_ = origFile.Close()
	mimeStr := "image/jpeg"
	if mtype, mErr := mimetype.DetectFile(compressedPath); mErr == nil && mtype != nil {
		mimeStr = mtype.String()
	}
	tempFile, err := osutil.OpenTemp(compressedPath)
	if err != nil {
		_ = os.Remove(compressedPath)
		return nil, "", oops.Wrapf(err, "open compressed preview")
	}
	return tempFile, mimeStr, nil
}
