//go:build !linux

package main

import "errors"

// Заглушка, чтобы проект собирался и проверялся на машине разработчика.
func hardReboot() error {
	return errors.New("hardReboot поддерживается только на linux")
}
