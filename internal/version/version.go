// Package version identifies the build and its matching runner images.
package version

// Version is set by the distribution build through -ldflags.
var Version = "0.1.0-dev"

func Runner(major string) string {
	tag := Version
	if tag == "0.1.0-dev" {
		tag = "0.1.0"
	}
	return "ghcr.io/madonnaz/restora-runner-postgres:" + major + "-" + tag
}
