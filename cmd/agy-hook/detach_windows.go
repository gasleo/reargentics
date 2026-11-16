package main

import (
	"os/exec"
	"syscall"
)

// No console of its own and outside the agent's group, so it neither stops the agent nor dies with the hook.
func setDetached(cmd *exec.Cmd) {
	const detachedProcess, newProcessGroup = 0x00000008, 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | newProcessGroup, HideWindow: true}
}
