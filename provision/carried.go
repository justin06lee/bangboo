//go:build !hollow

package provision

// Carried is the hollow this bangboo was built with, to send to a machine:
// linux/amd64, and its version. One built with go build or go get carries
// none — hollow is a 17 MB binary built by its own Makefile, so it is not in
// this module's source — and then Host wants Options.Hollow. Release builds,
// and make build next to a hollow checkout, carry one (the hollow build tag).
func Carried() (bin []byte, version string) { return nil, "" }
