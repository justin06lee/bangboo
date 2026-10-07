//go:build hollow

package provision

import (
	_ "embed"
	"strings"
)

// Put here by make carry-hollow, and not in git: see carried.go.
var (
	//go:embed carried/hollow-linux-amd64
	carriedBin []byte
	//go:embed carried/version
	carriedVersion string
)

// Carried is the hollow this bangboo was built with, to send to a machine:
// linux/amd64, and its version.
func Carried() (bin []byte, version string) { return carriedBin, strings.TrimSpace(carriedVersion) }
