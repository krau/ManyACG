//go:build linux && cgo

package imseek

/*
#include <malloc.h>
*/
import "C"

func trimProcessMemory() {
	C.malloc_trim(0)
}
