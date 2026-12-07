package utils

import (
	"os"
	"path/filepath"
)

const (
	logoRel         = "imgs/Logob.png"
	reversedLogoRel = "imgs/Logob-reversed.png"
)

// GetLogoPath returns the path to imgs/Logob.png, the GoLC logo as supplied,
// for drawing on a light background. It is resolved relative to the running
// executable so the binary finds the asset regardless of the caller's working
// directory, falling back to the CWD-relative path when the executable path
// cannot be determined. It returns "" when the file is absent.
func GetLogoPath() string {
	return resolveAssetPath(logoRel)
}

// GetReversedLogoPath returns the path to imgs/Logob-reversed.png, the logo with
// a white "Go" for drawing on a dark background, where the standard logo's dark
// purple would not show. It resolves the same way as GetLogoPath.
func GetReversedLogoPath() string {
	return resolveAssetPath(reversedLogoRel)
}

func resolveAssetPath(rel string) string {
	if exePath, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exePath), rel)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if _, err := os.Stat(rel); err == nil {
		return rel
	}
	return ""
}
