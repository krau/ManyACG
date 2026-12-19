//go:build linux

package imseek

import (
	"runtime/debug"
	"sync"

	"github.com/ebitengine/purego"
)

var (
	mallocTrimOnce sync.Once
	mallocTrimFn   func(uintptr) int32
)

func trimProcessMemory() {
	debug.FreeOSMemory()
	mallocTrimOnce.Do(func() {
		libc, err := purego.Dlopen("libc.so.6", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&mallocTrimFn, libc, "malloc_trim")
	})
	if mallocTrimFn != nil {
		mallocTrimFn(0)
	}
}
