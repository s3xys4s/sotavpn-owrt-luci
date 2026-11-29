package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"sota-gateway/internal/coreupdate"
	"time"
)

const coreControlSocket = stateDir + "/core-control"

func coreCommands(ctx context.Context) (<-chan string, func(), error) {
	os.Remove(coreControlSocket)
	sock, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: coreControlSocket, Net: "unixgram"})
	if err != nil {
		return nil, nil, err
	}
	actions := make(chan string, 1)
	go func() {
		var buf [32]byte
		for {
			n, _, err := sock.ReadFromUnix(buf[:])
			if err != nil {
				return
			}
			action := string(buf[:n])
			if action == "update-core" || action == "import-core" {
				select {
				case actions <- action:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return actions, func() { sock.Close(); os.Remove(coreControlSocket) }, nil
}

func requestCore(action string) error {
	c, err := net.DialTimeout("unixgram", coreControlSocket, 2*time.Second)
	if err != nil {
		return errors.New("start the container in VPN mode first")
	}
	defer c.Close()
	c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err = c.Write([]byte(action))
	if err == nil {
		fmt.Println("Request queued. Run sota-status to see the result.")
	}
	return err
}

func importDeb(ctx context.Context) (coreupdate.Prepared, error) {
	f, err := os.Open("/import/sota.deb")
	if err != nil {
		return coreupdate.Prepared{}, errors.New("upload sota.deb to sota-work/import first")
	}
	defer f.Close()
	return coreupdate.Import(ctx, runtime.GOARCH, updateMount, f, os.Getenv("SOTA_TRUSTED_PACKAGE_SHA256"))
}
