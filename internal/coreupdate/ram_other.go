//go:build !linux

package coreupdate

import "errors"

func CheckRAM(dir string) error { return errors.New("engine staging requires Linux tmpfs") }
