//go:build linux

package main

import "syscall"

// hardReboot — последний шанс, если svc power reboot и reboot не сработали.
func hardReboot() error {
	syscall.Sync()
	return syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART)
}
