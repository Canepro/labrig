//go:build !windows

package winsetup

import "errors"

// ApplyUserPath is only supported on Windows.
func ApplyUserPath(_ []string) ([]string, error) {
	return nil, errors.New("Windows User PATH updates are only available on Windows")
}
