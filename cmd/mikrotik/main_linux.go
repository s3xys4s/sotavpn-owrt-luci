// Sota's env-configured RouterOS container entrypoint.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sota-gateway/internal/core"
	"sota-gateway/internal/profile"
	"sota-gateway/internal/provider"
)

const stateDir = "/dev/shm/sota"
const table = "21519"

type config struct {
	client   provider.Client
	server   int64
	protocol string
	fixture  json.RawMessage
}

func environment() (config, error) {
	c := config{client: provider.Client{Origin: provider.Origin, Key: os.Getenv("SOTA_ACCESS_KEY"), HWID: os.Getenv("SOTA_HWID")}, protocol: os.Getenv("SOTA_PROTOCOL")}
	if c.protocol == "" {
		c.protocol = profile.Auto
	}
	if c.protocol != profile.Auto && c.protocol != "vless" && c.protocol != "hysteria2" {
		return c, errors.New("unsupported SOTA_PROTOCOL")
	}
	if data := os.Getenv("SOTA_PROFILE_JSON"); data != "" {
		if c.client.Key != "" {
			return c, errors.New("choose a subscription or a fixture profile")
		}
		p, err := provider.TunnelProfile([]byte(data), c.protocol)
		c.fixture = p
		return c, err
	}
	hw, err := hex.DecodeString(c.client.HWID)
	if err != nil || len(hw) != 32 || c.client.Key == "" {
		return c, errors.New("SOTA_ACCESS_KEY and a stable 64-hex SOTA_HWID required")
	}
	c.server, err = strconv.ParseInt(os.Getenv("SOTA_SERVER_ID"), 10, 64)
	if err != nil || c.server < 0 {
		return c, errors.New("invalid SOTA_SERVER_ID")
	}
	return c, nil
}
func ip(args ...string) error {
	b, err := exec.Command("/sbin/ip", append([]string{"-4"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %s", strings.Join(args, " "), strings.TrimSpace(string(b)))
	}
	return nil
}
func network() error {
	out, err := exec.Command("/sbin/ip", "-4", "route", "show", "default").Output()
	if err != nil {
		return err
	}
	fields := strings.Fields(string(out))
	nic := ""
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "dev" {
			nic = fields[i+1]
			break
		}
	}
	if nic == "" {
		return errors.New("missing veth default route")
	}
	if err = ip("route", "replace", "blackhole", "default", "metric", "32000", "table", table); err != nil {
		return err
	}
	// The container owns this network namespace. Match forwarded packets on ingress;
	// API, DNS bootstrap and the core's transport sockets use the ordinary WAN.
	_, lan, err := net.ParseCIDR(os.Getenv("SOTA_LAN_CIDR"))
	if err != nil || lan.IP.To4() == nil {
		return errors.New("set SOTA_LAN_CIDR to the client IPv4 subnet")
	}
	rules := [][]string{{"pref", "50", "table", "local"}, {"pref", "100", "from", lan.String(), "iif", nic, "table", table}, {"pref", "110", "table", "main"}}
	for _, r := range rules {
		_ = ip(append([]string{"rule", "del"}, r...)...)
		if err = ip(append([]string{"rule", "add"}, r...)...); err != nil {
			return err
		}
	}
	f := "/proc/sys/net/ipv4/ip_forward"
	v, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(v)) != "1" {
		return os.WriteFile(f, []byte("1\n"), 0644)
	}
	return nil
}
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func writeState(name, v string) {
	_ = os.WriteFile(stateDir+"/"+name+".tmp", []byte(v+"\n"), 0600)
	_ = os.Rename(stateDir+"/"+name+".tmp", stateDir+"/"+name)
}
func session(ctx context.Context, c config, executable string) error {
	work, err := os.MkdirTemp(stateDir, "core-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	a := core.Adapter{Endpoint: filepath.Join(work, "ipc"), Interface: "sota0"}
	child := exec.Command(executable, "--state-dir", work, "--endpoint", a.Endpoint)
	child.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + work, "TMPDIR=" + work}
	if err = child.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _ = child.Wait(); close(done) }()
	defer func() {
		_ = child.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = child.Process.Kill()
			<-done
		}
	}()
	deadline := time.Now().Add(12 * time.Second)
	for {
		if _, err = a.Status(); err == nil {
			break
		}
		select {
		case <-done:
			return errors.New("core exited before IPC")
		default:
		}
		if time.Now().After(deadline) {
			return errors.New("core IPC unavailable")
		}
		if err = sleep(ctx, 150*time.Millisecond); err != nil {
			return err
		}
	}
	data := c.fixture
	if len(data) == 0 {
		defer func() {
			end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = c.client.Disconnect(end)
		}()
		data, err = c.client.Connect(ctx, c.server, c.protocol)
		if err != nil {
			return err
		}
	}
	if err = a.Start(data); err != nil {
		return err
	}
	defer a.Stop()
	deadline = time.Now().Add(15 * time.Second)
	for {
		s, e := a.Status()
		if e != nil {
			return e
		}
		if *s.State == 4 {
			return errors.New("core rejected tunnel")
		}
		if *s.State == 2 {
			if _, e = net.InterfaceByName(a.Interface); e == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			return errors.New("TUN did not become ready")
		}
		if err = sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	if err = ip("route", "replace", "default", "dev", a.Interface, "metric", "10", "table", table); err != nil {
		return err
	}
	writeState("status", "connected")
	log.Print("tunnel ready")
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errors.New("core exited")
		case <-time.After(3 * time.Second):
			st, e := a.Status()
			_, link := net.InterfaceByName(a.Interface)
			if e != nil || *st.State != 2 || link != nil {
				return errors.New("tunnel unavailable")
			}
		}
	}
}
func run(ctx context.Context) error {
	c, err := environment()
	if err != nil {
		return err
	}
	var sf syscall.Statfs_t
	if err = syscall.Statfs("/dev/shm", &sf); err != nil || sf.Type != 0x01021994 {
		return errors.New("enable shm-size for a RAM-backed /dev/shm")
	}
	if err = os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	if err = network(); err != nil {
		return err
	}
	writeState("status", "checking-core")
	candidate, err := waitForCore(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer os.Remove(candidate.Path)
	delay := time.Second
	for ctx.Err() == nil {
		writeState("status", "connecting")
		started := time.Now()
		err = session(ctx, c, candidate.Path)
		writeState("status", "disconnected")
		if ctx.Err() != nil {
			break
		}
		log.Printf("reconnecting: %v", err)
		if time.Since(started) > time.Minute {
			delay = time.Second
		}
		_ = sleep(ctx, delay)
		delay = min(30*time.Second, delay*2)
	}
	return nil
}
func main() {
	if len(os.Args) == 2 && (os.Args[1] == "status" || os.Args[1] == "core-status") {
		b, e := os.ReadFile(stateDir + "/" + os.Args[1])
		if e != nil {
			os.Exit(1)
		}
		fmt.Print(string(b))
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
