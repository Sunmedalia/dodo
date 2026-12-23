//go:build !windows

package config

import "os"

func renameAtomic(src, dst string) error {
	return os.Rename(src, dst)
}
