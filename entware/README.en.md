# Entware for Keenetic and Netcraze (experimental)

[Русский](README.md)

`sota-entware` packages the original Sota Connect ARM64 engine for stock router firmware. Its bilingual web panel includes server and protocol selection, latency, HWID, WAN/tunnel IP diagnostics, logs, CIDR and domain rules, file imports, remote lists, exceptions and DoH.

## Compatibility

The package targets the `aarch64-3.10` Entware architecture used by the Keenetic Hopper **KN-3811** and Netcraze Hopper **NC-3811**. The ARM64 lab verified installation with `opkg`, VPN traffic and WAN restoration. Testing with the firmware firewall and hardware acceleration on physical routers is pending. [Keenetic setup guide](https://support.keenetic.com/hopper/kn-3811/en/20980-installing-the-entware-repository-on-a-usb-drive.html) · [Netcraze setup guide](https://support.netcraze.ru/hopper/nc-3811/en/20980-installing-the-entware-repository-on-a-usb-drive.html)

## Install

1. Install ARM64 Entware on the router. A USB drive can hold the package and settings. The firmware must provide TUN, IPv4 policy routing, IPv4/IPv6 Netfilter, ipset, MARK and REDIRECT. Use software forwarding during initial testing and verify egress from both wired and Wi-Fi clients.
2. Get `sota-entware_0.3.0-1_aarch64-3.10.ipk` from the **entware-arm64** artifact of a passing run or a release containing the package. Upload the IPK to `/tmp` and run the following in the Entware shell. [Builds](https://github.com/s3xys4s/sotavpn-router/actions/workflows/openwrt-release.yml)

```sh
opkg update
opkg install /tmp/sota-entware_0.3.0-1_aarch64-3.10.ipk
```

3. Open `http://<router-LAN-IP>:8088/`. The default binds to the IPv4 address of `br0`. To override it, write a local IPv4 address and port to `/opt/etc/sota/listen` and restart the service. Bind to a trusted management network. Anyone with access to the panel can manage the VPN.
4. Choose the ingress Linux interface and a test client's address. Enter your key, choose a server and press **Start**. Compare WAN and tunnel IPs in Diagnostics. **Stop** restores normal forwarding and DNS and persists across reboot. A running connection resumes on boot and recovers after an engine crash.

## Operate

```sh
/opt/etc/init.d/S90sota status
/opt/etc/init.d/S90sota restart
opkg remove sota-entware
```

Persistent settings and subscription data are in `/opt/etc/sota`. Back up this directory for reinstallation. Removing the package stops its processes and removes its policy. The running engine, cached list contents and update files use executable tmpfs under `/tmp/sota-entware`. A cold boot starts with the packaged engine. Manual and automatic updates try the CDN directly, then through an active VPN. Offline DEB upload is available on the Debug tab. For a new offline build, store its independently verified SHA-256 in `/opt/etc/sota/trusted-package-sha256`.

The service uses routing table 21519, mark `0x534f`, rule priorities 79 and 8999, `SOTA_*` chains and `sota_*` IP sets. Private SmartDNS instances handle selected clients and direct exceptions. The active policy blocks IPv6 forwarding on the selected LAN interface. The Entware netfilter hook reapplies the policy following an NDMS firewall rebuild. [OPKG hooks](https://support.netcraze.ru/hopper/nc-3811/en/42407-opkg-component-description.html)

## Build and test

Extract the verified engine to `build/arm64/kittend` using the [main build instructions](../README.md), then run from the repository root:

```sh
go test -tags entware ./cmd/... ./internal/...
sh entware/build.sh build/entware
sudo bash tools/ci/test-entware.sh build/entware
```

Building requires Linux, Go, curl and GNU tar. The install regression needs ARM64 Linux with root, iproute2, legacy xtables, kernel ipset and TUN support, Python 3, OpenSSL, wget, curl and util-linux. It installs with real Entware opkg and runs a separate LAN client, router and VPN peer. Hardware acceleration and firmware events need a physical Hopper running the target NDMS version.

The package includes SmartDNS 46.1 from the pinned Entware ARM64 package and runs it with private configuration and ports. [SmartDNS source](https://github.com/pymumu/smartdns) · [Entware package recipes](https://github.com/Entware/entware-packages)
