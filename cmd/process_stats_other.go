//go:build !linux

package cmd

func processPeakRSSKB() int64 {
	return 0
}
