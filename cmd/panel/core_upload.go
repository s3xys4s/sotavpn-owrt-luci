package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"sota-gateway/internal/coreupdate"
)

type coreUploadResult struct {
	p   coreupdate.Prepared
	err error
}
type coreUpload struct {
	token   string
	offset  int
	writer  *io.PipeWriter
	result  chan coreUploadResult
	expiry  *time.Timer
	expires time.Time
	ready   coreupdate.Prepared
}

// Uploads share the LuCI/standalone RPC interface. Only one bounded chunk is
// held by the transport while the DEB and its SHA-256 are consumed in order.
func (a *app) corePart(q rpcRequest) (any, error) {
	if a.router == nil {
		return nil, errors.New("OpenWrt required")
	}
	data, err := base64.StdEncoding.DecodeString(q.Params.Chunk)
	if err != nil || len(data) == 0 || len(data) > 192<<10 {
		return nil, errors.New("invalid upload chunk")
	}
	u := a.router.coreUpload
	if q.Params.Transfer == "" && q.Params.Offset == 0 {
		if u != nil {
			return nil, errors.New("Core upload already in progress")
		}
		if err := coreupdate.CheckRAM(ramUpdateDir); err != nil {
			return nil, err
		}
		var id [16]byte
		if _, err = rand.Read(id[:]); err != nil {
			return nil, err
		}
		reader, writer := io.Pipe()
		u = &coreUpload{token: hex.EncodeToString(id[:]), writer: writer, result: make(chan coreUploadResult, 1)}
		a.router.coreUpload = u
		go func() {
			pin, _ := os.ReadFile(routerConfig + "trusted-package-sha256")
			p, e := coreupdate.Import(context.Background(), "arm64", ramUpdateDir, reader, string(pin))
			reader.CloseWithError(e)
			u.result <- coreUploadResult{p, e}
		}()
		u.expiry = time.AfterFunc(3*time.Minute, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.router.coreUpload != u {
				return
			}
			if delay := time.Until(u.expires); delay > 0 {
				u.expiry.Reset(delay)
				return
			}
			a.discardCoreUpload(u)
		})
	} else if u == nil || q.Params.Transfer != u.token {
		return nil, errors.New("upload expired")
	}
	if u.writer == nil || q.Params.Offset != u.offset || u.offset+len(data) > 128<<20 {
		return nil, errors.New("invalid upload offset or size")
	}
	u.expires = time.Now().Add(3 * time.Minute)
	_, err = u.writer.Write(data)
	u.offset += len(data)
	if q.Params.Final || err != nil {
		u.writer.Close()
		u.writer = nil
		v := <-u.result
		if v.err != nil {
			a.discardCoreUpload(u)
			return nil, v.err
		}
		u.ready = v.p
	}
	return map[string]any{"transfer": u.token, "version": u.ready.Release.Version}, nil
}

func (a *app) cancelUpload(token string) (any, error) {
	if a.router != nil && a.router.coreUpload != nil && a.router.coreUpload.token == token {
		a.discardCoreUpload(a.router.coreUpload)
	}
	return true, nil
}

func (a *app) discardCoreUpload(u *coreUpload) {
	u.expiry.Stop()
	if u.writer != nil {
		u.writer.CloseWithError(errors.New("upload cancelled"))
		result := <-u.result
		os.Remove(result.p.Path)
	}
	if u.ready.Path != "" {
		os.Remove(u.ready.Path)
	}
	a.router.coreUpload = nil
}

func (a *app) applyUpload(q rpcRequest) (any, error) {
	if a.router == nil || a.router.coreUpload == nil {
		return nil, errors.New("Upload a verified package first")
	}
	u := a.router.coreUpload
	if u.token != q.Params.Transfer || u.ready.Path == "" || a.router.update.Running {
		return nil, errors.New("upload unavailable")
	}
	p := u.ready
	defer a.discardCoreUpload(u)
	old, err := coreupdate.HashFile(coreExecutable)
	if err != nil {
		return nil, err
	}
	if b, e := os.ReadFile(filepath.Join(ramUpdateDir, old+".json")); e == nil {
		var r coreupdate.Release
		if json.Unmarshal(b, &r) != nil || r.Build > p.Release.Build || r.Build == p.Release.Build && r.CoreHash != p.Release.CoreHash {
			return nil, errors.New("invalid version or downgrade")
		}
	}
	p.Previous = old
	if old == p.Release.CoreHash {
		p.Path = ""
	}
	msg, err := a.applyPrepared(p)
	if err == nil {
		a.router.update.Message = msg
		a.record("info", fmt.Sprintf("%s (%s)", msg, p.Release.Version))
	}
	return msg, err
}
