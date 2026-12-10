package diagnostics

import "golang.org/x/sys/unix"

func osVersion() string {
	version, _ := unix.Sysctl("kern.osproductversion")
	build, _ := unix.Sysctl("kern.osversion")
	if version == "" {
		return build
	}
	if build == "" {
		return version
	}
	return version + " (Build " + build + ")"
}

func platformNetworkError(error) string { return "" }
