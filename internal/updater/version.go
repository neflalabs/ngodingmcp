// Package updater checks GitHub Releases for newer CalVer binaries, verifies
// checksums and Ed25519 signatures, replaces the running executable atomically
// in its own directory, and optionally schedules a systemd user service restart.
package updater

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"ngodingmcp/internal/buildinfo"
)

// DefaultRepo is the canonical GitHub repository publishing NgodingMCP releases.
const DefaultRepo = "neflalabs/ngodingmcp"

var releaseTagRE = regexp.MustCompile(`^v(20\d{2})\.(\d{2})\.(\d+)$`)

// CalVer represents a parsed vYYYY.MM.N release tag.
type CalVer struct {
	Year  int
	Month int
	Patch int
}

// String formats CalVer back into a canonical vYYYY.MM.N tag.
func (v CalVer) String() string {
	return fmt.Sprintf("v%04d.%02d.%d", v.Year, v.Month, v.Patch)
}

// ParseReleaseTag parses a strict CalVer release tag (vYYYY.MM.N).
// It strips build metadata (+commit) if present, and rejects -dev or .dirty tags.
func ParseReleaseTag(raw string) (CalVer, bool) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, ".dirty") {
		return CalVer{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	m := releaseTagRE.FindStringSubmatch(s)
	if m == nil {
		return CalVer{}, false
	}
	year, err1 := strconv.Atoi(m[1])
	month, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil || month < 1 || month > 12 {
		return CalVer{}, false
	}
	return CalVer{Year: year, Month: month, Patch: patch}, true
}

// Compare returns -1 if a < b, 0 if a == b, or +1 if a > b.
func Compare(a, b CalVer) int {
	switch {
	case a.Year != b.Year:
		if a.Year < b.Year {
			return -1
		}
		return 1
	case a.Month != b.Month:
		if a.Month < b.Month {
			return -1
		}
		return 1
	case a.Patch != b.Patch:
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	default:
		return 0
	}
}

// Classify inspects buildinfo.Info and reports whether the running binary is a
// clean official CalVer release or a local dev/dirty build.
func Classify(info buildinfo.Info) (ver CalVer, isDev bool) {
	base := strings.TrimSpace(info.Base)
	if info.Dirty || base == "" || base == "v0.0.0" || strings.HasSuffix(base, "-dev") {
		return CalVer{}, true
	}
	v, ok := ParseReleaseTag(base)
	if !ok {
		return CalVer{}, true
	}
	return v, false
}

// ReleaseAssetNames returns every published release asset name used by the
// updater when reconstructing asset URLs from the Atom fallback.
func ReleaseAssetNames() []string {
	var out []string
	for _, p := range []struct{ goos, goarch string }{
		{"linux", "amd64"},
		{"linux", "arm64"},
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"windows", "amd64"},
	} {
		if name, ok := AssetName(p.goos, p.goarch); ok {
			out = append(out, name)
		}
	}
	return append(out, ChecksumsAsset, SignatureAsset)
}

// AssetName returns the GitHub Release binary filename for goos/goarch.
// It matches Makefile: macOS releases use "apple" instead of "darwin".
func AssetName(goos, goarch string) (string, bool) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "ngodingmcp-linux-amd64", true
	case "linux/arm64":
		return "ngodingmcp-linux-arm64", true
	case "darwin/amd64":
		return "ngodingmcp-apple-amd64", true
	case "darwin/arm64":
		return "ngodingmcp-apple-arm64", true
	case "windows/amd64":
		return "ngodingmcp-windows-amd64.exe", true
	default:
		return "", false
	}
}
