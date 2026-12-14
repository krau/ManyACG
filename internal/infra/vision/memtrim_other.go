//go:build !linux

package vision

import "runtime/debug"

func trimProcessMemory() {
	debug.FreeOSMemory()
}
