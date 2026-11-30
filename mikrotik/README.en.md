# MikroTik development SDK

[Русский](README.md)

The SDK builds an OCI image containing an env-configured Go supervisor. A local RouterOS CHR 7.24.6 VM routes one IPv4 LAN client through the container. QEMU user networking provides WAN. A separate bridge and a Linux network namespace provide the client LAN. This runs alongside the OpenWrt lab.

## Install with WinBox

Open the [MikroTik configurator](https://s3xys4s.github.io/sotavpn-router/) or save the [offline HTML](../docs/mikrotik-configurator.html). Enter the subscription key, choose the LAN and WAN interfaces, and generate **Install**. The default source downloads the verified OCI from the project site into the router’s RAM disk over HTTPS. Paste the script into New Terminal, or upload just `sota-install.rsc` and run `/import file-name=sota-install.rsc`. The installer checks the router and creates `sota-start`, `sota-stop`, `sota-status`, `sota-servers`, `sota-reconfigure`, `sota-update-core`, `sota-import-core` and `sota-remove` under **System → Scripts**. You can also choose an editable Docker Hub image or a local .tar. Automatic subnet detection uses the network prefix of the selected LAN interface. If it has several IPv4 networks, turn off detection and enter the desired IP or CIDR manually.

Select **Only listed destinations** to combine manual rules, imported TXT and any of the six service domain/IPv4 pairs or Telegram IPv4 networks. Add **Russian sites** under **Direct exceptions** to use the Sota Connect bypass list. The page carries the same snapshots as LuCI. Generate a new installation script to use newer snapshots. For large lists, download the script and run `/import file-name=sota-install.rsc` in WinBox. The theme follows the system until you choose one in the header.

### Interface only

Choose **Routing mode → Interface only (manual routing)** to select VPN traffic yourself. The container connects to the `sota-link` bridge through `sota-veth0`. The configurator and `sota-status` show the container IP. Use it as the gateway for your own IPv4 routes. The default subnet `172.29.63.0/30` gives the container `172.29.63.2`.

RouterOS creates a connected /30 when it assigns the interface address. You manage static routes, routing tables, packet marks, firewall, NAT and DNS. The container needs Internet access through the existing WAN, with a suitable masquerade rule or a return route. Start and Stop control the container. Your routes remain configured after stopping or uninstalling the VPN.

### Find server IDs and edit settings

Enter `auto` in **Server ID** to select a location at connection time, or a numeric ID to pin a location. Automatic mode chooses the Sota-recommended location with the lowest measured latency. If none of the recommended locations replies, it chooses the fastest responder from the rest. If there are no measurements, it tries recommended IDs first. A connection failure advances to another location. Run `sota-status` to see the selected ID.

With the configurator you can install with an empty Server ID. Start the container to enter catalog-only mode. LAN uses ordinary WAN and the VPN engine stays unloaded. Run the installed controls from WinBox **New Terminal**.

```routeros
/system/script/run sota-servers
/system/script/run sota-reconfigure
```

The first script prints the live subscription catalog with ID, country, name, provider recommendation and the lowest measured latency to each location’s gateways. `ICMP` means ping, `TCP` is the time to connect to port 443 when ICMP does not reply, and a dash means no measurement. It also works while a tunnel is connected. The second asks for server ID, protocol (`auto`, `vless`, `hysteria2`), boot setting (`0` or `1`) and subscription key. Enter keeps each value. The confirmation shows that the key will change without displaying either key. Review the changes and enter `y` to save. To apply connection changes, use the existing Stop and Start controls when ready. You can also edit the `sota-vpn-env` list under **Container → Envs**.

To update just the dialog on an existing installation, upload [sota-reconfigure.rsc](https://s3xys4s.github.io/sotavpn-router/sota-reconfigure.rsc) to the top level of **Files** and run this command once in WinBox.

```routeros
/system/script/set [find where name="sota-reconfigure" and comment="sota-configurator-v1"] source=[/file/get "sota-reconfigure.rsc" contents]
```

Start and Stop record your current choice on the RouterOS RAM disk. If RouterOS restarts its management services and reruns the startup script, it restores that choice. Rebooting the router clears the RAM disk and applies `SOTA_AUTOSTART` again.

New installations pass the RouterBOARD serial number or CHR system ID as the Linux machine-id input to the same SHA-256 routine as OpenWrt. **Status** shows the effective HWID. An explicit `SOTA_HWID` preserves the identity of a previously registered device. Opening the configurator or changing servers has no effect on this ID.

The generator targets one installation on ARM64 RouterOS 7.24.x or newer in the 7.x series, with the Container package and container and scheduler device modes enabled.

Built-in domain presets group service subdomains by default. Thousands of YouTube hosts under `googlevideo.com`, for example, become one rule that also covers new hosts. Shared domains such as `google.com` keep their individual entries. Clear the grouping checkbox to use the exact snapshot. The DNS FWD count includes direct exceptions. Manual and imported rules retain their specified names and wildcards.

Domain routing requires clients to query this MikroTik for DNS. The installer sets `forward-to` on every FWD entry, including direct exceptions. By default it creates `sota-dns` and copies the router’s DoH URL and certificate verification setting at installation. With no DoH configured, it uses the static DNS servers or, if empty, the dynamic ones. If your ISP changes its DNS servers, update `sota-dns` under **IP → DNS → Forwarders**. You can also enter a DNS server IPv4 address or the name of an existing forwarder in the configurator. For an older installation, select an existing forwarder such as `my-dns` and apply it to the Sota entries without reinstalling:

```routeros
/ip/dns/static/set [find where type=FWD and comment="sota-configurator-v1"] forward-to="my-dns"
/ip/dns/cache/flush
```

Direct exceptions take priority. Domains sharing an IP can share a route. Use fresh DNS queries and new connections to check changes. IPv6 follows existing router policy. Review custom firewalls, VRFs and L3 hardware offload for compatibility. The downloaded Install script contains the key. Delete it immediately after import, or leave the generated file under its original name in the Files root for Uninstall to remove. Uninstall checks the file header before deleting it. After an interrupted installation, run Uninstall before retrying. Uninstall removes the 0.3.0 layer directory, RAM disk, env, DNS entries and routing objects. Select **Delete the uploaded .tar after a successful import** to also consume your installation archive. For an installation made before 0.3.0, use the checkbox on the Uninstall tab to delete its old `sota-image-layers` directory as well. Confirm that it contains only the old installation. The script checks for other containers using that layer store.

Installing domain rules flushes the RouterOS DNS cache once. The next client lookup then populates the new address lists even for names resolved before installation. If an application still has its own cached address, refresh that client cache or wait for expiry.

On a factory CHR, the 0.3.0 installer fetched its own image, installed six commands and detected the LAN subnet. The regression also checked manual client selection, the live server catalog and restoration of ordinary WAN after uninstall. [0.3.0 results](benchmarks/chr-arm64-0.3.0.json) · [Earlier five-service and disk-write measurements](benchmarks/chr-arm64-clean-install.json)

## Core recovery

**MikroTik.** A running VPN container checks every 24 hours. Run `/system/script/run sota-update-core` to check immediately. If WAN and the active VPN both fail, upload the official package for your architecture in WinBox to **Files → sota-work/import/sota.deb** and run `/system/script/run sota-import-core`. The container must be running in VPN mode. Run `/system/script/run sota-status` for the result. You can remove the archive from the RAM disk after import.

For offline startup after a reboot, extract `kittend` and `release.json` on your computer. Upload both to a persistent directory you own and enter its path in the installer. The container reads the fallback and runs a verified copy in tmpfs. For an unknown version enter an independently verified SHA-256 for the package or fallback executable in the corresponding configurator field. [Extract the engine in your browser](https://s3xys4s.github.io/sotavpn-router/core-extractor.html)

When a fallback directory is configured, RouterOS checks the backup every Monday at 03:00 router time. Run `/system/script/run sota-weekly-fallback` to check immediately. The scheduler copies the connected engine to the older of two files, `sota-weekly-a` and `sota-weekly-b`, then reads it back and checks SHA-256. The previous slot survives a failed or interrupted write. A matching version and digest skips the write. A stopped container stays stopped. Allow about 104 MiB of persistent space for the two current ARM64 copies, plus space for your own optional `kittend`. Uninstall removes the scheduler and its two files.

`python3 tools/extract_fallback.py sota-connect-linux-arm64.deb --output fallback`

## Download the engine into RAM

On each container start with a selected server or fixture profile the supervisor downloads the official Linux package for its CPU into an executable tmpfs at `/run/sota-core`. It extracts only `kittend`, deletes the package, verifies the executable and checks its IPC handshake before connecting. The same process reuses this executable on VPN reconnects. A CDN failure triggers retries. The Stop script restores ordinary WAN.

Every 24 hours in VPN mode, the container checks the package metadata on Sota’s CDN. When the engine changes, it downloads and verifies the replacement in RAM, then reconnects the tunnel. If the first connection attempt with the new engine fails, the container restores the previous engine and reconnects. An unchanged engine or a download error leaves the active session running. Run `/system/script/run sota-status` to see the last check. Catalog-only mode skips these checks.

The generator sets `tmpfs=/run/sota-core:256M:0700` and `logging=no`. The tmpfs limit is 256 MiB. For ARM64 release `1.9.2+2228`, the download was 47,897,796 bytes and the single executable retained in tmpfs was 54,132,920 bytes. Allow additional memory for processes and network buffers. Disk-backed swap can page tmpfs data to storage. With Docker use `--read-only --tmpfs /run/sota-core:rw,exec,nosuid,nodev,size=256m --shm-size=16m --log-driver=none` alongside your TUN and networking options. Use the generator’s Status script or run `/sota core-status` in the container to see the release or retry reason.

Run `make package` to build the OCI image, verify its layers and generate the installer and source ZIPs in `build/mikrotik/`. On a running lab, `sudo make test-core-boot` measures CHR system disk writes across a cold download and checks client TCP/UDP egress.

On CHR 7.24.6, the first measured cold start after image replacement took 531 s through the LAN probe and recorded three system-disk writes (20 KiB). A second cold start took 634 s and recorded zero writes over 679 s. Both connected using the engine in RAM. These guest-wide counters cannot identify the writer. [Cold-start measurements](benchmarks/chr-arm64-cdn-boot.json)

The OCI image ships the supervisor, system networking utilities, libraries and CA certificates. After `skopeo login docker.io`, publish your ARM64 archive with `skopeo copy oci-archive:build/mikrotik/sota-routeros-arm64.tar docker://docker.io/USER/REPO:arm64`. Substitute your own repository. To upgrade an existing configurator installation, use its Uninstall script and then install the new image with the new Install script.

## Run the development lab

Build on native ARM64 or x86-64 Linux using Go 1.23+, Python 3.9+, make, iproute2, iputils-ping, nftables and the distribution Mozilla CA certificates. For the lab install KVM/QEMU, python3-pexpect, OpenSSH, curl, unzip and util-linux. ARM64 needs the AArch64 EFI firmware (Debian/Ubuntu: qemu-efi-aarch64), x86-64 uses the default QEMU PC firmware. If ARM firmware is installed outside the distribution path, pass `CHR_EFI=/path/to/QEMU_EFI.fd` using `sudo env` when running `make lab-up`. The ARM64 image and data path have been exercised on CHR. Hardware performance and flash writes require a physical device.

```sh
make build
sudo make lab-up
# Edit ~/sota-lab.json as the current user with the JSON below, then secure it.
chmod 600 ~/sota-lab.json
```

```json
{"SOTA_ACCESS_KEY":"<subscription key>","SOTA_SERVER_ID":"auto","SOTA_PROTOCOL":"auto","SOTA_AUTOSTART":"1"}
```

```sh
sudo env SOTA_ENV_FILE="$HOME/sota-lab.json" make deploy
sudo make test
sudo make stop
sudo make start
sudo make status
sudo make lab-down
```

The OCI archive is `build/mikrotik/sota-routeros-<arch>.tar`. State for the lab lives outside the checkout under `/var/lib/sota-chr-sdk`. SSH management is bound to localhost on port 22361. First boot provisions the official Container package and confirms device mode by power-cycling the VM. The SDK targets its own isolated VM.

RouterOS selects the client by source and incoming interface. The container's `SOTA_LAN_CIDR` matches that source subnet. The lab sets it to `192.0.2.10/32`. Upstream API and transport connections use ordinary WAN. Runtime socket, status and upstream state live in `/dev/shm`. RouterOS stores the image and env configuration. Router administrators can see the configured env values.

RouterOS keeps the image layers in `sota-sdk-layers`. The container's writable layer, archive staging area and temporary env import use the `sota-sdk-ram` RAM disk, capped at 32 MiB. RouterOS recreates the writable filesystem from the local layers after reboot. On boot, `sota-sdk-boot` reads `SOTA_AUTOSTART` from the container env. The default `1` starts the VPN. With `0`, the client uses ordinary WAN and the container stays stopped. Start and Stop switch a dynamic RouterOS address-list entry in RAM and control the container process. A reboot clears the manual selection. Loss of a running VPN gateway leaves the selected client without external connectivity until recovery. Redeploying the same settings preserves the runtime selection. When the scheduler is unavailable, deploy applies the env default to native container autostart and the initial routing policy. Run deploy again after editing the env in that mode.

Run `sudo make measure-writes` with the lab VPN active to compare the RouterOS sector counter with QEMU writes to the system disk. The SDK reuses its SSH transport for up to ten idle minutes. A separate observer stays connected for the whole measurement to avoid recording a login at each sample boundary. The benchmark exercises 12 MiB of HTTPS traffic, repeated commands, real mode changes and five minutes of idle time. Supplying the same `SOTA_ENV_FILE` also measures a no-change deploy. The command fails if either counter source reports a write in any measured interval. All seven intervals recorded zero write operations on CHR 7.24.6. [Recorded disk counters](benchmarks/chr-arm64-runtime.json)

`SOTA_HWID` can be supplied as a 64-character hex ID; new labs use the CHR system ID and existing labs keep their saved identity. `SOTA_PROTOCOL` accepts `auto`, `vless` and `hysteria2`. To use a controlled encrypted test endpoint, supply `SOTA_PROFILE_JSON` in place of subscription credentials. `SOTA_DEBUG=1` enables RouterOS container output on deploy. The default is `logging=no`.

The regression requires a real, distinguishable VPN exit: it compares client HTTPS and UDP/STUN, exercises DNS, checks independent outage probes, and reboots CHR with Start and Stop selected. An optional `SOTA_EXPECT_EGRESS` narrows the acceptable VPN IP range. The test leaves the VPN active. The lab tests IPv4 and ordinary forwarded client DNS. Domain lists and production RouterOS IPv6 policy are separate from this prototype.
