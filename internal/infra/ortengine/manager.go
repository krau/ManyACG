package ortengine

import (
	"fmt"
	"strings"
	"sync"

	ort "github.com/getcharzp/onnxruntime_purego"
)

// onnxruntime_purego tracks a package-global defaultEngine used by ort.NewTensor.
// Multiple subsystems (e.g. vision and imseek) must share a single *ort.Engine
// via reference counting so one subsystem's idle unload never tears down the
// C environment while another subsystem is still running.
var (
	mu          sync.Mutex
	shared      *ort.Engine
	sharedPath  string
	refCount    int
)

// Acquire returns the shared *ort.Engine for runtimePath along with an idempotent
// release function. When the last holder releases, the engine is closed.
func Acquire(runtimePath string) (*ort.Engine, func(), error) {
	path := strings.TrimSpace(runtimePath)
	if path == "" {
		path = ort.DefaultLibraryPath()
	}

	mu.Lock()
	defer mu.Unlock()

	if shared != nil {
		if sharedPath != path {
			return nil, nil, fmt.Errorf("ONNX Runtime already initialized from %s (cannot also load %s)", sharedPath, path)
		}
		refCount++
		return shared, makeReleaser(shared), nil
	}

	eng, err := ort.NewEngine(path)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize ONNX Runtime from %s: %w", path, err)
	}
	shared = eng
	sharedPath = path
	refCount = 1
	return shared, makeReleaser(shared), nil
}

func makeReleaser(target *ort.Engine) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			if shared == target {
				refCount--
				if refCount <= 0 {
					// Close synchronously under mu so a concurrent Acquire cannot
					// initialize a new global OrtEnv while the old one is still tearing down.
					shared.Close()
					shared = nil
					sharedPath = ""
					refCount = 0
				}
			}
		})
	}
}
