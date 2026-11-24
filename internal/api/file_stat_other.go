//go:build !linux

package api

import "os"

// statTimes: portable fallback, modification time only.
func statTimes(_ string, fi os.FileInfo) fileTimes {
	m := float64(fi.ModTime().UnixNano()) / 1e9
	return fileTimes{Modify: &m}
}
