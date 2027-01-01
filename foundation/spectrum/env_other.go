//go:build !windows
// +build !windows

package spectrum

func windowsColorProfile(map[string]string) (Profile, bool) {
	return 0, false
}
