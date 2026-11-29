# Sota Connect 1.9.1+2205 on ARM64

The Linux download served on 29 November 2026 contained Debian version `1.9.1+2205` for `arm64`. The latest public GitHub tag checked at the same time was `v1.8.11`. Package builds keep the reproducible GitHub asset as their base. The optional router update uses the website package. [Official Linux instructions](https://sotavpn.com/en/instructions/linux) · [Public releases](https://github.com/sotavpn/sotavpn-app/releases) · [Reviewed SHA-256 digests](../internal/coreupdate/core-release.json)

## Provider API

On a clean launch of the official client in an isolated network, a local DNS recorder observed `lteswag.com`, `ltemeow.com`, `5gpurr.com` and `wifikitten.com`. An HTTPS request to `/api/v1/public/connection/list` on each host produced the expected missing-key response. From the OpenWrt lab the old `meowcon.net` endpoint timed out during TLS. The same subscription and device ID returned 41 servers from `lteswag.com` at the existing v1 endpoint. This verifies server discovery with an existing subscription. The Flutter app also contains v2 paths.

The gateway tries the four observed origins and remembers the last successful origin in RAM. It stops on an HTTP rejection. If a session-changing request may have reached the server, it reports the error so a second host cannot duplicate the operation. The provider hosts belong to the gateway controller. A core-only update changes the tunnel engine.

## Engine and compatibility

| | Bundled engine | Website engine |
| --- | --- | --- |
| Sota Connect | 1.8.11+1892 | 1.9.1+2205 |
| Engine hello | `kittencore/0.8.8 sing-box/v1.13.21-catconnect.3` | `kittencore/0.10.11 sing-box/v1.14.4-catconnect.9` |
| IPC protocol | 1 | 1 |

The package layout and some Go wire types changed. The new engine passed the isolated ARM64 SOCKS and TUN tests, including forwarded TCP, UDP, DNS and loss of the engine process. The updater requests hello and status from a separate candidate process before it replaces the installed file.

## Direct website updates

Enabling automatic updates checks immediately, then daily while the controller is running. After a controller restart the first scheduled check takes place within two minutes. A failed check retries after an hour. The preference persists in the router configuration directory. Check timers and results live in RAM.

The router makes a bounded HTTPS range request to the official Linux ARM64 download. It checks the Debian package name, architecture, version/build and the vendor's `md5sums` entry for the engine. An unchanged engine skips the full download. During installation the router reads the metadata again from the full package to detect a release change between requests, extracts one regular file, and checks its checksum, static AArch64 ELF and IPC hello/status. The reviewed 1.9.1 release has additional pinned SHA-256 digests. For subsequent releases HTTPS authenticates the source. The Debian file list checks integrity within that download. The router records the engine SHA-256 and package build to identify subsequent upgrades and prevent downgrades. It only extracts the engine executable.
