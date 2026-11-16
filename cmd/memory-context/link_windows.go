package main

import "os/exec"

// On Windows without developer mode there are no symlinks; a junction needs no permissions.
func symlinkDir(target, link string) error {
	return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
}
