//go:build !linux

package imseek

import "runtime/debug"

func trimProcessMemory() {
	debug.FreeOSMemory()
}
