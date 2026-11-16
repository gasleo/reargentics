//go:build !windows

package main

import "os"

func symlinkDir(target, link string) error {
	return os.Symlink(target, link)
}
