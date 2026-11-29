package main

import (
	"os"
	"sota-gateway/internal/deviceid"
)

func newDeviceHWID() (string, error) { return deviceid.Linux(os.DirFS("/"), os.Hostname) }
