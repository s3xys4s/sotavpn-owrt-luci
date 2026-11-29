package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"sota-gateway/internal/provider"
)

const providerOrigin = provider.Origin

type location = provider.Location

type settings struct {
	Key             string `json:"key,omitempty"`
	Device          string `json:"device"`
	Selected        *int64 `json:"selected,omitempty"`
	Protocol        string `json:"protocol,omitempty"`
	ProviderSession bool   `json:"provider_session,omitempty"`
	WantTunnel      *bool  `json:"want_tunnel,omitempty"`
}

func atomicFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func (a *app) save(next settings) error {
	return a.saveSettings(next, next.ProviderSession)
}

func (a *app) saveSettings(next settings, reservationPossible bool) error {
	disk := next
	disk.ProviderSession = reservationPossible
	data, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	if a.sessionClosedFile != "" {
		// Remove the marker before opening a new provider reservation.
		if reservationPossible && !next.ProviderSession {
			err = atomicFile(a.sessionClosedFile, nil)
		} else {
			err = os.Remove(a.sessionClosedFile)
			if os.IsNotExist(err) {
				err = nil
			}
		}
		if err != nil {
			return err
		}
	}
	if !bytes.Equal(data, a.savedSettings) {
		if err := atomicFile(a.file, data); err != nil {
			return errors.New("Не удалось сохранить настройки")
		}
		a.savedSettings = data
	}
	a.cfg = next
	return nil
}
func (a *app) load() error {
	b, e := os.ReadFile(a.file)
	if os.IsNotExist(e) {
		hwid, err := newDeviceHWID()
		if err != nil {
			return err
		}
		return a.save(settings{Device: hwid})
	}
	if e != nil || json.Unmarshal(b, &a.cfg) != nil {
		return errors.New("Не удалось прочитать настройки")
	}
	v, e := hex.DecodeString(a.cfg.Device)
	if e != nil || len(v) != 32 {
		return errors.New("Повреждён идентификатор устройства")
	}
	a.savedSettings, _ = json.Marshal(a.cfg)
	if a.sessionClosedFile != "" && a.cfg.ProviderSession {
		if _, err := os.Stat(a.sessionClosedFile); err == nil {
			a.cfg.ProviderSession = false
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func (a *app) key() string {
	if a.envKey != "" {
		return a.envKey
	}
	return a.cfg.Key
}

func (a *app) client(key string) provider.Client {
	return provider.Client{Origin: a.origin, Key: key, HWID: a.cfg.Device}
}
func (a *app) provider(ctx context.Context, path, key string) (json.RawMessage, error) {
	return a.client(key).Request(ctx, path)
}
func (a *app) locations(ctx context.Context, key string) ([]location, error) {
	return a.client(key).Locations(ctx)
}
func tunnelProfile(b json.RawMessage, mode string) (json.RawMessage, error) {
	return provider.TunnelProfile(b, mode)
}
func (a *app) profile(ctx context.Context, id int64, mode string) (json.RawMessage, error) {
	return a.client(a.key()).Connect(ctx, id, mode)
}
func validSecret(s string) bool {
	return len(s) > 0 && len(s) <= 512 && strings.IndexFunc(s, func(r rune) bool { return r < 33 || r > 126 }) < 0
}
func readSecret(path string) (string, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	return string(bytes.TrimSpace(b)), nil
}
