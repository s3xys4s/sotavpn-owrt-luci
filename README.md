# Sota Gateway

[![Router builds and regression tests](https://github.com/s3xys4s/sotavpn-router/actions/workflows/openwrt-release.yml/badge.svg?branch=master)](https://github.com/s3xys4s/sotavpn-router/actions/workflows/openwrt-release.yml)
[![Latest release](https://img.shields.io/github/v/release/s3xys4s/sotavpn-router)](https://github.com/s3xys4s/sotavpn-router/releases/latest)
[![OpenWrt ARM64](https://img.shields.io/badge/OpenWrt-ARM64-00B5E2?logo=openwrt&logoColor=white)](#build-the-openwrt-packages)

[Русский](README.ru.md) · [Agent guide](AGENTS.md)

Sota Gateway runs Sota Connect on ARM64 routers. Choose the installation for your router.

- **OpenWrt** ships gateway packages and a LuCI interface. [Install on OpenWrt](#install-on-openwrt)
- **MikroTik RouterOS** runs an ARM64 container configured with a web tool. [Install on MikroTik](#install-on-mikrotik)
- **Entware on Keenetic and Netcraze (experimental)** provides an IPK and a web panel for stock firmware. [Install with Entware](#install-with-entware)

Sota Gateway is an **AI-generated project** built with OpenAI Codex around Sota Connect’s original `kittend` VPN engine.

## Install on MikroTik

Open the [MikroTik configurator](https://s3xys4s.github.io/sotavpn-router/), enter the subscription key and check the LAN and WAN interfaces. By default the installer detects the IPv4 subnet on the selected LAN, downloads the tested ARM64 image from the project site into RAM and installs the management commands under **System → Scripts**. Turn off subnet detection to enter a client IP or CIDR. Run **Install** in WinBox, or upload just `sota-install.rsc` and run `/import file-name=sota-install.rsc`. Under **Router and image**, Docker Hub uses the editable repository `s3xys4s/sotavpn-routeros:latest`. A local archive is also supported. [Offline HTML](https://github.com/s3xys4s/sotavpn-router/raw/refs/heads/master/docs/mikrotik-configurator.html) · [MikroTik guide](mikrotik/README.en.md)

**Uninstall** removes the container, env, route and DNS rules, RAM disk, image layers and recognized installer scripts. For local image import, you can also select automatic removal of the uploaded archive.

Choose **Interface only** to manage IPv4 routes yourself. The configurator shows the container IP to use as your gateway. [Manual routing on MikroTik](mikrotik/README.en.md#interface-only)

Set **Server ID** to `auto` to choose a recommended server by latency, or enter a numeric ID to pin it. **Server IDs** shows the live catalog with latency measured from the router. You can install with an empty server ID and keep clients on WAN while you choose. **Settings** prompts for the ID, protocol and startup mode. Enter keeps the displayed value. Connection changes take effect on the next container start.

## Install with Entware

**Experimental support for Keenetic and Netcraze.** The `sota-entware` package targets routers with the `aarch64-3.10` Entware architecture. For example, the Keenetic Hopper **KN-3811** and Netcraze Hopper **NC-3811** both use ARM64 Entware. [Keenetic setup guide](https://support.keenetic.com/hopper/kn-3811/en/20980-installing-the-entware-repository-on-a-usb-drive.html) · [Netcraze setup guide](https://support.netcraze.ru/hopper/nc-3811/en/20980-installing-the-entware-repository-on-a-usb-drive.html)

1. **Install the package.** Open a successful **Router builds** run and download **Artifacts → entware-arm64**. Unzip it, copy the IPK to the router's `/tmp` directory and run the following in the Entware shell. [Download builds](https://github.com/s3xys4s/sotavpn-router/actions/workflows/openwrt-release.yml?query=branch%3Amaster+is%3Asuccess)

   ```sh
   opkg update
   opkg install /tmp/sota-entware_*_aarch64-3.10.ipk
   ```

2. **Open the web panel** at `http://<router-LAN-IP>:8088/`. Select the LAN interface and a test client's IP, save your subscription key and click **Start**. Click **Check IP** to see the WAN and VPN exit addresses. The panel also lets you select a protocol and configure domain and CIDR lists, exceptions and DNS over HTTPS.

**Test coverage.** The ARM64 lab verified VLESS and Hysteria2 with TCP and UDP traffic, selective routing, tunnel recovery after a crash and a return to WAN after Stop. Testing on physical Keenetic and Netcraze routers, including their firmware firewalls and hardware acceleration, is pending. [Requirements, service management and removal](entware/README.en.md)

## Install on OpenWrt

**1. Choose the bundle for your OpenWrt version.** The prebuilt packages use the `aarch64_cortex-a53` architecture. Check the firmware version in LuCI under **Status → Overview**, or run `grep -E '^DISTRIB_(RELEASE|ARCH)=' /etc/openwrt_release` over SSH to see both the version and package architecture. If both match, choose the corresponding ZIP under **Assets**. [Download the release bundles](https://github.com/s3xys4s/sotavpn-router/releases/latest)

| OpenWrt version | ZIP filename ends in | Package manager |
| --- | --- | --- |
| 24.10.8 | `OpenWrt-24.10.8.zip` | `opkg` (IPK) |
| 25.12.6 | `OpenWrt-25.12.6.zip` | `apk` (APK) |

For another ARM64 package architecture, build the packages with the OpenWrt SDK for your target and firmware version. [Build instructions](#build-the-openwrt-packages)

**2. Copy the files to the router.** On your computer, extract the entire ZIP into an empty folder named `sota-install`. Open a terminal in its parent directory and replace `192.168.1.1` with your router's IP. The first command shows the board, firmware and free space. Allow room in `/tmp` for the extracted ZIP and about 42 MiB in `/overlay` for the executables, plus space for dependencies.

```sh
ssh root@192.168.1.1 "ubus call system board && df -h /tmp /overlay"
scp -O -r sota-install root@192.168.1.1:/tmp/
ssh root@192.168.1.1
```

**3. Install the packages.** In the SSH session, run the block for your firmware. The router needs access to its firmware's package feeds to download dependencies, including the matching `kmod-tun` kernel module.

**OpenWrt 24.10.8**

```sh
cd /tmp/sota-install &&
sha256sum -c SHA256SUMS &&
opkg update &&
opkg install ./sota-gateway_*_aarch64_cortex-a53.ipk ./luci-app-sota_*_all.ipk
```

**OpenWrt 25.12.6**

```sh
cd /tmp/sota-install &&
sha256sum -c SHA256SUMS &&
cp ./sota-lab.pem /etc/apk/keys/sota-lab.pem &&
apk update &&
apk verify ./sota-gateway-*.apk ./luci-app-sota-*.apk &&
apk add ./sota-gateway-*.apk ./luci-app-sota-*.apk
```

**4. Start the service.** After installation succeeds, run these commands on the router for either OpenWrt version.

```sh
/etc/init.d/sota enable &&
/etc/init.d/sota start &&
/etc/init.d/firewall reload &&
/etc/init.d/rpcd restart
```

**5. Verify the connection in LuCI.** Refresh the page and open **Services → Sota Gateway**. Under **Network and DNS**, select the client LAN interface (usually `br-lan`) and apply the settings. If software or hardware flow offloading is enabled in the firewall settings, turn it off before starting the VPN. Under **VPN connection → Subscription key**, save your Sota key, choose a server and press **Start**. Click **Check IP** to see the WAN and tunnel exit addresses.

## Features

- **Connection.** Auto follows the provider profile. VLESS and Hysteria2 select a transport explicitly. Start remembers the connection across reboots. Stop restores normal routing and DNS and persists across reboots. Restart reconnects the selected server. OpenWrt's `procd` supervises the service.
- **Routing and DNS.** Enter one IPv4/CIDR, exact domain or wildcard per line. Combine manual rules, uploaded TXT files and periodically refreshed HTTP(S) lists. Exceptions take priority and go through WAN. Set a DNS resolver or a DNS over HTTPS endpoint with bootstrap DNS. Domain rules use IPv4 answers from the gateway's resolver. The active policy blocks IPv6 forwarding on the selected LAN interface.
- **Management.** LuCI follows the OpenWrt language and includes IP diagnostics, recent logs and a read-only HWID field. The OpenWrt packages use LuCI. The repository also contains the optional standalone HTTP panel for a trusted Linux lab, with its own language selector.
- **Live controls.** The status page measures HTTPS latency through the active tunnel. Select another server and click **Switch server** to reconnect while the gateway and routing policy stay active. Matching IPv4 traffic uses the VPN, exceptions and other destinations use WAN. **Refresh URL lists** checks all saved routes and exceptions, including the official Telegram CIDR feed and separate ChatGPT domain and IPv4/CIDR lists from OpenCCK.
- **Flash storage.** OpenWrt keeps downloaded lists in RAM. After a reboot, manual rules, uploaded files and bundled lists apply immediately. Custom URL rules take effect once their source is reachable. A service restart keeps the RAM cache.

The server picker shows latency from the gateway. For a location with several addresses, it displays the lowest reply time. A TCP label identifies a TCP handshake on port 443 when ICMP receives no reply. Measurements are cached in RAM for five minutes.

## Updating the VPN core

**OpenWrt.** In LuCI, open **Services → Sota Gateway → Connection → Update core**. In the standalone panel select OpenWrt first. Enable daily updates to check after startup and every 24 hours. Both actions contact the official CDN over WAN first. If the request fails, the updater retries over the running Sota VPN, including DNS. If both attempts fail, open **Debug**, choose the official ARM64 `.deb`, click **Upload and verify**, then **Apply core**. An active tunnel switches to the verified engine on its next connection.

The archive, staged executable and rollback file use RAM. A reboot starts the packaged engine. For 1.9.2 allow roughly 46 MiB for the archive and another 52 MiB for the executable, plus the previous version on subsequent upgrades. Check available space with `df -h /tmp`. To import an unknown release, first put an independently verified **package** SHA-256 in `/etc/sota/trusted-package-sha256`. Subscription API addresses belong to the gateway controller. Changing them requires a controller update.

**MikroTik.** A running VPN container checks every 24 hours. Run `/system/script/run sota-update-core` to check immediately. If WAN and the active VPN both fail, upload the official package for your architecture in WinBox to **Files → sota-work/import/sota.deb** and run `/system/script/run sota-import-core`. The container must be running in VPN mode. Run `/system/script/run sota-status` for the result. You can remove the archive from the RAM disk after import.

For offline startup after a reboot, extract `kittend` and `release.json` on your computer. Upload both to a persistent directory you own and enter its path in the installer. The container reads the fallback and runs a verified copy in tmpfs. For an unknown version enter an independently verified SHA-256 for the package or fallback executable in the corresponding configurator field. [Extract the engine in your browser](https://s3xys4s.github.io/sotavpn-router/core-extractor.html)

When a fallback directory is configured, RouterOS checks the backup every Monday at 03:00 router time. Run `/system/script/run sota-weekly-fallback` to check immediately. The scheduler copies the connected engine to the older of two files, `sota-weekly-a` and `sota-weekly-b`, then reads it back and checks SHA-256. The previous slot survives a failed or interrupted write. A matching version and digest skips the write. A stopped container stays stopped. Allow about 104 MiB of persistent space for the two current ARM64 copies, plus space for your own optional `kittend`. Uninstall removes the scheduler and its two files.

**Entware.** Click **Update core** in the web panel or enable daily checks. The service contacts the CDN over WAN first and retries through the active tunnel if needed. To install an official ARM64 DEB manually, upload it on the **Debug** tab. The updated engine stays in RAM until reboot, when the service starts the engine bundled in the IPK.

## Build the OpenWrt packages

The release bundles are built with the `mediatek/filogic` SDK for the `aarch64_cortex-a53` package architecture. Choose the release matching the router's **Status → Overview**. 24.10.8 produces IPK packages. 25.12.6 produces signed APK packages and the public key. [24.10.8 SDK](https://downloads.openwrt.org/releases/24.10.8/targets/mediatek/filogic/) · [25.12.6 SDK](https://downloads.openwrt.org/releases/25.12.6/targets/mediatek/filogic/)

Use an x86-64 Linux build machine or WSL2, a case-sensitive Linux filesystem, Go 1.23 or newer and Python 3.9 or newer. Install the OpenWrt SDK host prerequisites. On Debian/Ubuntu a typical setup is shown below. Run the build commands as a regular user from the repository root.

```sh
sudo apt-get update
sudo apt-get install build-essential clang flex bison g++ gawk gettext git libncurses-dev libssl-dev python3 python3-setuptools rsync unzip zlib1g-dev file curl ca-certificates openssl tar zstd xz-utils perl time
go version
```

**1. Obtain the upstream VPN engine.** The project implements the controller, web interfaces, routing, packaging and test tooling. The original `kittend` engine is distributed as a binary in Sota Connect. The extraction tool verifies the release asset digest, version, architecture and IPC contract, then writes to a new `build/arm64` directory. It does not require a subscription key. [Sota Connect v1.8.11 release](https://github.com/sotavpn/sotavpn-app/releases/tag/v1.8.11)

```sh
python3 tools/candidate.py v1.8.11 '1.8.11+1892' arm64 build/arm64
```

If you already have the official ARM64 Debian package, use the offline command instead of step 1. It checks the pinned package SHA-256.

```sh
python3 tools/extract.py /path/to/sotaconnect_arm64.deb build/arm64 \
  --source https://github.com/sotavpn/sotavpn-app/releases/download/v1.8.11/sotaconnect_arm64.deb \
  --sha256 44ec209c690ed718879486341529dd89e01b3783790b306c2b5cfe7681ecedbd \
  --version '1.8.11+1892' --arch arm64
```

**2. Build the controller and packages.** Choose `24.10.8` or `25.12.6` for `version`. The SDK helper verifies the downloaded archives, builds the matching LuCI translation tool and reuses the SDK on subsequent runs. For APK it creates or reuses a signing key pair in that SDK. Keep the private key there for future updates.

```sh
set -e
version=25.12.6
sdk=$(sh tools/prepare_filogic_sdk.sh "$version")
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags=luci_only -trimpath \
  -ldflags='-s -w' -o build/openwrt-controller-arm64 ./cmd/panel
sh tools/build_openwrt.sh "$sdk" "build/candidate-filogic-$version"
ls "build/candidate-filogic-$version"
```

For an already prepared AArch64 SDK, pass its absolute path to `tools/build_openwrt.sh`. The packaging script checks the engine SHA-256 and the controller build tag. To produce both OpenWrt ZIPs with install notes and SHA-256 manifests after building both versions, run `pwsh -File tools/bundle-openwrt.ps1` (PowerShell 7.2+).

## GitHub releases

**Router builds** builds the OpenWrt packages, the MikroTik ARM64 OCI archive and the Entware ARM64 IPK in parallel. Branches and pull requests produce downloadable artifacts. CI boots a factory ARM64 CHR, exercises full, selective and interface-only installations from the browser configurator and checks routing and removal. Tagged releases publish the verified Entware IPK, MikroTik OCI and both OpenWrt builds even while the separate Docker Hub account is being set up. The workflow reports a skipped registry push until both credentials are configured. Publishing uses a separate Docker ID with collaborator access to the image repository. Configure the Actions variable `DOCKERHUB_USERNAME` and secret `DOCKERHUB_TOKEN` for that ID. The default branch publishes `latest` and `sha-<commit>`. Release tags publish the matching Docker tag when valid and a commit tag. GitHub Releases include the MikroTik install ZIP, source SDK and OCI archive.

Push a Git tag on the commit you want to release, from any branch. The example below tags the current commit.

```sh
git tag v0.3.0
git push origin v0.3.0
```

GitHub Actions runs the Go tests, builds both OpenWrt targets and publishes the IPKs, signed APKs, public key, two OpenWrt install ZIPs and `SHA256SUMS` on the tag's GitHub Release. Package versions come from the two OpenWrt Makefiles. Bump the relevant `PKG_RELEASE` when shipping changed package contents so the router can recognize an upgrade.

For a fork, set the repository Actions secret `SOTA_APK_SIGNING_KEY` to the PEM private key used for APK releases. Keep using the same key for updates. To test a build before tagging, select **Actions → Router builds → Run workflow**. The manual run produces downloadable build artifacts.

Every branch push and pull request runs regression tests. Chrome checks that both ChatGPT lists can be removed and restored. Two native ARM64 jobs install the built IPKs/APKs into clean OpenWrt root filesystems. They exercise LuCI and rpcd, real LAN packet classification and CIDR exceptions, domain and wildcard DNS rules, authenticated DoH, tunnel traffic and core failure using local fixtures. Both jobs must pass before tag publication. A pull request uses a temporary APK key. The live subscription and full VM reboot checks are documented in [the lab regression report](openwrt/REGRESSION.md).

A Chrome test opens the compiled standalone panel at mobile width with fixture RPC responses. It exercises both languages, Start/Stop/Restart, transport selection, IP diagnostics, log filtering, DoH, routing exceptions, and uploading a TXT file across multiple RPC chunks.

## Development and tests

```sh
go test ./cmd/... ./internal/...
go test -tags=luci_only ./cmd/... ./internal/...
# Optional Linux lab binaries, built on Linux for the host architecture
mkdir -p build
go build -o build/panel ./cmd/panel
go build -o build/gateway ./cmd/gateway
```

| Path | Contents |
| --- | --- |
| `cmd/panel/`, `cmd/panel/web/`, `cmd/panel/presets/` | Controller, standalone UI, shared routing editor, translations and built-in lists |
| `cmd/gateway/`, `internal/`, `deploy/linux/` | Linux lab gateway, IPC and profile handling, systemd units |
| `cmd/mikrotik/`, `mikrotik/`, `docs/mikrotik-configurator.html` | RouterOS supervisor, CHR lab, OCI builder and offline configurator |
| `openwrt/` | Package recipes, LuCI views, UCI defaults, rpcd access, procd and nftables rules |
| `tools/`, `research/` | Build and regression tools, upstream compatibility contract and lab reports |

**Test coverage.** Installation and LuCI were tested in the official OpenWrt 24.10.8 and 25.12.6 root filesystems for the **Routerich AX3000**. End-to-end VPN traffic was tested on an ARM64 OpenWrt VM with a separate LAN client. A physical AX3000 test is still pending. The reports and Linux lab notes are in Russian. [Regression report](openwrt/REGRESSION.md) · [OpenWrt install guide](openwrt/INSTALL.md) · [Linux lab](docs/linux-lab.ru.md)
