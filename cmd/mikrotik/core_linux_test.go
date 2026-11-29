package main

import (
	"context"
	"testing"
)

func TestCoreRefusesDiskBeforeDownloading(t *testing.T) {
	if _, err := prepareRAMCore(context.Background(), "/proc"); err == nil || err.Error() != "executable tmpfs required at /proc" {
		t.Fatal("bootstrap must refuse a non-tmpfs filesystem", err)
	}
}
