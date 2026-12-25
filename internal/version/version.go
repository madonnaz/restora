// Package version identifies the build and its matching runner images.
package version

// Version is set by the distribution build through -ldflags.
var Version = "0.2.0"

func Runner(major string) string {
	return "ghcr.io/madonnaz/restora-runner-postgres:" + major + "-" + Version
}
