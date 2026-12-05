// Package buildinfo reports the version of the running Famo build.
package buildinfo

import "runtime/debug"

// version can be set at link time with -ldflags "-X famo/internal/buildinfo.version=1.2.3".
var version string

// Version returns the release version when one was linked in, otherwise the
// VCS revision recorded by the Go toolchain, otherwise "dev".
func Version() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && len(setting.Value) >= 7 {
				return setting.Value[:7]
			}
		}
	}
	return "dev"
}
