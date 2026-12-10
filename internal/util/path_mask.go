package util

import "strings"

// MaskSensitivePath hides credentials carried in URL paths before logging.
// The Antigravity native pass-through uses /ag/<api-key>/v1internal:*.
func MaskSensitivePath(path string) string {
	const prefix = "/ag/"
	if !strings.HasPrefix(path, prefix) {
		return path
	}
	rest := path[len(prefix):]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return prefix + "<key>" + rest[i:]
	}
	return prefix + "<key>"
}
