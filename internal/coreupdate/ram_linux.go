package coreupdate

import (
	"errors"
	"syscall"
)

func CheckRAM(dir string) error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return err
	}
	if fs.Type != 0x01021994 || fs.Flags&8 != 0 {
		return errors.New("engine staging requires executable tmpfs")
	}
	return nil
}
