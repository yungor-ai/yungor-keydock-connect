//go:build !windows

package atomicfile

import "os"

func replace(old, new string) error { return os.Rename(old, new) }
