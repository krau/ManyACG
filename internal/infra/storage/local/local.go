package local

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	config "github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/pkg/osutil"
)

type Local struct {
	basePath string
}

func Init() {
	if !config.Get().Storage.Local.Enable {
		return
	}
	storage.Register(shared.StorageTypeLocal, func() storage.Storage {
		return &Local{
			basePath: strings.TrimSuffix(config.Get().Storage.Local.Path, "/"),
		}
	})
}

func (l *Local) Init(ctx context.Context) error {
	if err := os.MkdirAll(l.basePath, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}
	return nil
}

func (l *Local) Save(ctx context.Context, r io.Reader, storagePath string) (*shared.StorageDetail, error) {
	storagePath = filepath.Join(l.basePath, storagePath)
	dir := filepath.Dir(storagePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create storage directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".save-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		_ = tmp.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("failed to close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, storagePath); err != nil {
		return nil, fmt.Errorf("failed to commit file: %w", err)
	}
	committed = true
	return &shared.StorageDetail{
		Type: shared.StorageTypeLocal,
		Path: storagePath,
	}, nil
}

func (l *Local) GetFile(ctx context.Context, detail shared.StorageDetail) (io.ReadCloser, error) {
	return os.Open(detail.Path)
}

func (l *Local) Delete(ctx context.Context, detail shared.StorageDetail) error {
	return osutil.PurgeFile(detail.Path)
}
