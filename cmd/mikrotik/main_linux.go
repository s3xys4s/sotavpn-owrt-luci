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
	"sota-gateway/internal/coreupdate"
	"sota-gateway/internal/deviceid"
	"sota-gateway/internal/profile"
	"sota-gateway/internal/provider"
)

const stateDir = "/dev/shm/sota"
const table = "21519"
const catalogServer int64 = -1
const autoServer int64 = -2

type config struct {
	client   provider.Client
	server   int64
	protocol string
	fixture  json.RawMessage
}

func routerHWID() (string, error) {
	if override := os.Getenv("SOTA_HWID"); override != "" {
		if b, err := hex.DecodeString(override); err != nil || len(b) != 32 {
			return "", errors.New("invalid SOTA_HWID")
		}
		return override, nil
	}
	if machine := os.Getenv("SOTA_MACHINE_ID"); machine != "" {
		return deviceid.MachineID(machine)
	}
	return "", errors.New("set SOTA_MACHINE_ID to the router's stable identifier or supply an existing SOTA_HWID")
}

func subscription() (provider.Client, error) {
	hwid, err := routerHWID()
	client := provider.Client{Origin: provider.Origin, Key: os.Getenv("SOTA_ACCESS_KEY"), HWID: hwid}
	if client.Key == "" {
		return client, errors.New("SOTA_ACCESS_KEY required for the server list and subscription")
	}
	return client, err
}

func environment() (config, error) {
	c := config{server: catalogServer, protocol: os.Getenv("SOTA_PROTOCOL")}
	if c.protocol == "" {
		c.protocol = profile.Auto
	}
	if c.protocol != profile.Auto && c.protocol != "vless" && c.protocol != "hysteria2" {
		return c, errors.New("unsupported SOTA_PROTOCOL")
	}
	if data := os.Getenv("SOTA_PROFILE_JSON"); data != "" {
		if os.Getenv("SOTA_ACCESS_KEY") != "" {
			return c, errors.New("choose a subscription or a fixture profile")
		}
		p, err := provider.TunnelProfile([]byte(data), c.protocol)
		c.fixture = p
		return c, err
	}
	var err error
	c.client, err = subscription()
	raw := os.Getenv("SOTA_SERVER_ID")
	if err != nil || raw == "" {
		return c, err
	}
	if raw == "auto" {
		c.server = autoServer
		return c, nil
	}
	c.server, err = strconv.ParseInt(raw, 10, 64)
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
	rules := [][]string{{"pref", "50", "table", "local"}, {"pref", "79", "fwmark", "0x534f", "table", table}, {"pref", "100", "from", lan.String(), "iif", nic, "table", table}, {"pref", "110", "table", "main"}}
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
func session(ctx context.Context, c config, executable string, tried map[int64]bool, ready func()) error {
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
		id := c.server
		if id == autoServer {
			id, err = automaticServer(ctx, c.client, tried)
			if err != nil {
				return err
			}
			tried[id] = true
		}
		writeState("server-id", strconv.FormatInt(id, 10))
		defer os.Remove(stateDir + "/server-id")
		defer func() {
			end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = c.client.Disconnect(end)
		}()
		data, err = c.client.Connect(ctx, id, c.protocol)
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
	ready()
	clear(tried)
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
	catalogOnly := c.server == catalogServer && len(c.fixture) == 0
	// In interface-only mode an administrator can route traffic to the container
	// before choosing a server. Keep those packets off its upstream default route.
	if !catalogOnly || os.Getenv("SOTA_ROUTE_MODE") == "interface" {
		if err = network(); err != nil {
			return err
		}
	}
	if catalogOnly {
		writeState("status", "waiting-for-server")
		writeState("core-status", "waiting-for-server")
		<-ctx.Done()
		return nil
	}
	writeState("status", "checking-core")
	ctlCtx, closeCtl := context.WithCancel(ctx)
	requests, closeSocket, err := coreCommands(ctlCtx)
	if err != nil {
		closeCtl()
		return err
	}
	defer closeSocket()
	defer closeCtl()
	candidate, err := waitForCore(ctx, requests)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	tried := make(map[int64]bool)
	checkOnConnect := candidate.FromFallback
	connect := func(ctx context.Context, path string, ready func()) error {
		writeState("status", "connecting")
		err := session(ctx, c, path, tried, func() {
			ready()
			if checkOnConnect {
				checkOnConnect = false
				_ = requestCore("update-core")
			}
		})
		writeState("status", "disconnected")
		return err
	}
	var pending coreupdate.Prepared
	defer func() {
		if pending.Path != "" {
			os.Remove(pending.Path)
		}
	}()
	check := func(ctx context.Context, installed coreupdate.Release, action string) (coreupdate.Prepared, error) {
		var p coreupdate.Prepared
		var err error
		switch {
		case action == "import-core":
			p, err = importDeb(ctx)
		case pending.Path != "":
			p = pending
		default:
			p, err = prepareRAMCore(ctx, updateMount, installed)
		}
		if err != nil {
			return p, err
		}
		if p.Path != "" && (p.Release.Build < installed.Build || p.Release.Build == installed.Build && p.Release.CoreHash != installed.CoreHash) {
			os.Remove(p.Path)
			return coreupdate.Prepared{}, errors.New("rejected engine downgrade or conflicting build")
		}
		if p.Path != "" && p.Release.CoreHash == installed.CoreHash {
			os.Remove(p.Path)
			p.Path = ""
		}
		if pending.Path != "" && pending.Path != p.Path {
			os.Remove(pending.Path)
		}
		pending = coreupdate.Prepared{}
		if p.Path != "" && len(c.fixture) == 0 {
			if _, err = c.client.Locations(ctx); err != nil {
				pending = p
				return coreupdate.Prepared{}, errors.New("engine verified in RAM; activation deferred until the WAN subscription API is reachable")
			}
		}
		return p, nil
	}
	daily := time.NewTicker(24 * time.Hour)
	defer daily.Stop()
	superviseCore(ctx, candidate, daily.C, requests, check, connect, writeState)
	return nil
}
func command(ctx context.Context, args []string) error {
	if len(args) == 0 {
		if filepath.Base(os.Args[0]) == "sota-ctl" {
			return errors.New("specify a management command")
		}
		return run(ctx)
	}
	if len(args) == 2 && args[0] == "verify-weekly" {
		return verifyWeekly(args[1])
	}
	if len(args) != 1 {
		return errors.New("usage: /sota [status|core-status|hwid|servers]")
	}
	switch args[0] {
	case "export-weekly":
		return weeklyExport()
	case "import-core", "update-core":
		return requestCore(args[0])
	case "details":
		for _, name := range []string{"status", "core-status"} {
			b, err := os.ReadFile(stateDir + "/" + name)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			fmt.Printf("%s: %s\n", name, strings.TrimSpace(string(b)))
		}
		if b, err := os.ReadFile(stateDir + "/core-update"); err == nil {
			fmt.Printf("core-update: %s", b)
		}
		if id, err := os.ReadFile(stateDir + "/server-id"); err == nil {
			fmt.Printf("Selected server ID: %s", id)
		}
		if id, err := routerHWID(); err == nil {
			fmt.Println("HWID:", id)
		}
		return nil
	case "status", "core-status":
		b, err := os.ReadFile(stateDir + "/" + args[0])
		if err == nil {
			fmt.Print(string(b))
		}
		return err
	case "hwid":
		id, err := routerHWID()
		if err == nil {
			fmt.Println(id)
		}
		return err
	case "servers":
		client, err := subscription()
		if err != nil {
			return err
		}
		rows, err := client.Locations(ctx)
		if err != nil {
			return err
		}
		rtt := serverLatencies(ctx, rows, provider.MeasureGateway)
		if err := ctx.Err(); err != nil {
			return err
		}
		return printServers(os.Stdout, rows, rtt)
	default:
		return errors.New("unknown /sota command")
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := command(ctx, os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
