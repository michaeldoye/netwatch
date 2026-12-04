// Package buildinfo identifies the running binary: the product name and the
// version stamped in at link time.
package buildinfo

// Name is the product name shared by both binaries.
const Name = "netwatch"

const devVersion = "dev"

// version is written only by the linker and never at run time. Release builds
// set it with
//
//	go build -ldflags "-X github.com/michaeldoye/netwatch/internal/buildinfo.version=v1.2.3"
var version = devVersion

// Version returns the build version, or "dev" when the linker did not set one.
func Version() string {
	return normalise(version)
}

// String returns the name and version, for example "netwatch v1.2.3".
func String() string {
	return Name + " " + Version()
}

func normalise(v string) string {
	if v == "" {
		return devVersion
	}
	return v
}
