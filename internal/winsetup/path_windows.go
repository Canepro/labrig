//go:build windows

package winsetup

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ApplyUserPath reads ONLY the Windows User PATH (never Machine PATH), merges
// dirsToAdd via MergeUserPath, and writes back the User PATH once if changed.
func ApplyUserPath(dirsToAdd []string) ([]string, error) {
	psBin := "powershell.exe"
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		psBin = p
	}

	getCmd := exec.Command(psBin, "-NoProfile", "-NonInteractive", "-Command",
		`[Environment]::GetEnvironmentVariable('Path', 'User')`)
	var out, errBuf bytes.Buffer
	getCmd.Stdout = &out
	getCmd.Stderr = &errBuf
	if err := getCmd.Run(); err != nil {
		return nil, fmt.Errorf("read User PATH: %w (%s)", err, strings.TrimSpace(errBuf.String()))
	}

	merged, added := MergeUserPath(strings.TrimRight(out.String(), "\r\n"), dirsToAdd)
	if len(added) == 0 {
		return nil, nil
	}

	// Pass the merged User PATH via environment variable to avoid quoting/injection
	// and to avoid setx's 1024-character truncation limit.
	setCmd := exec.Command(psBin, "-NoProfile", "-NonInteractive", "-Command",
		`[Environment]::SetEnvironmentVariable('Path', $env:LABRIG_NEW_USER_PATH, 'User')`)
	setCmd.Env = append(os.Environ(), "LABRIG_NEW_USER_PATH="+merged)
	errBuf.Reset()
	setCmd.Stderr = &errBuf
	if err := setCmd.Run(); err != nil {
		return nil, fmt.Errorf("write User PATH: %w (%s)", err, strings.TrimSpace(errBuf.String()))
	}
	return added, nil
}
