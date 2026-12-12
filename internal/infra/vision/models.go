package vision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

type ModelInfo struct {
	Detector     string   `json:"detector"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Path         string   `json:"path"`
	License      string   `json:"license"`
	Kind         string   `json:"kind"`
	Labels       []string `json:"labels"`
	InputSize    int      `json:"input_size"`
	Threshold    float64  `json:"threshold"`
	IoUThreshold float64  `json:"iou_threshold"`
	SHA256       string   `json:"sha256,omitempty"`
	Size         int64    `json:"size,omitempty"`
	Downloaded   bool     `json:"downloaded"`
}

func Models(cfg runtimecfg.VisionConfig) ([]ModelInfo, error) {
	specs, err := specsForConfig(cfg)
	if err != nil {
		return nil, err
	}
	models := make([]ModelInfo, 0, len(specs))
	for _, spec := range specs {
		path := spec.LocalPath(cfg.ModelDir)
		info, err := os.Stat(path)
		ready := err == nil && info.Mode().IsRegular() &&
			(spec.Size <= 0 || info.Size() == spec.Size)
		if ready && spec.SHA256 != "" {
			ready = verifySHA256(path, spec.SHA256) == nil
		}
		models = append(models, ModelInfo{
			Detector:     spec.Detector,
			Name:         spec.Name,
			Version:      spec.Version(),
			Path:         path,
			License:      spec.License,
			Kind:         string(spec.Kind),
			Labels:       append([]string(nil), spec.Labels...),
			InputSize:    spec.InputSize,
			Threshold:    spec.Threshold,
			IoUThreshold: spec.IoUThreshold,
			SHA256:       spec.SHA256,
			Size:         spec.Size,
			Downloaded:   ready,
		})
	}
	return models, nil
}

func PullModels(ctx context.Context, cfg runtimecfg.VisionConfig) ([]ModelInfo, error) {
	specs, err := specsForConfig(cfg)
	if err != nil {
		return nil, err
	}
	for _, spec := range specs {
		if err := ensureModel(ctx, cfg.ModelDir, spec); err != nil {
			return nil, err
		}
	}
	return Models(cfg)
}

func ensureModel(ctx context.Context, modelDir string, spec modelSpec) error {
	path := spec.LocalPath(modelDir)
	if spec.LocalFile != "" {
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("object model %s is not accessible at %s: %w", spec.Detector, path, err)
		}
		return nil
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		if spec.Size <= 0 || info.Size() == spec.Size {
			if spec.SHA256 == "" || verifySHA256(path, spec.SHA256) == nil {
				return nil
			}
		}
	}
	if spec.URL == "" {
		return fmt.Errorf("object model %s is not available at %s; place the file there or configure its path", spec.Detector, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".download-*.onnx")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() {
		temp.Close()
		_ = os.Remove(tempPath)
	}()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "ManyACG/object-detection")
	client := &http.Client{Timeout: 30 * time.Minute}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("download %s: %w", spec.Detector, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: unexpected HTTP status %s", spec.Detector, response.Status)
	}
	written, err := io.Copy(temp, response.Body)
	if err != nil {
		return fmt.Errorf("download %s: %w", spec.Detector, err)
	}
	if spec.Size > 0 && written != spec.Size {
		return fmt.Errorf("download %s: got %d bytes, expected %d", spec.Detector, written, spec.Size)
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if spec.SHA256 != "" {
		if err := verifySHA256(tempPath, spec.SHA256); err != nil {
			return fmt.Errorf("download %s: %w", spec.Detector, err)
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	return nil
}

func verifySHA256(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		return fmt.Errorf("sha256 mismatch: got %s, expected %s", actual, expected)
	}
	return nil
}
