// Package version holds build metadata injected at link time.
package version

// Set via -ldflags "-X github.com/xerobi/time/internal/version.Version=...".
var (
	Version = "dev"
	Commit  = "none"
)
