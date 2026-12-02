# Working on Sota Gateway

Start with [README.md](README.md) or [README.ru.md](README.ru.md). Both contain the full build from a clean checkout. This repository ships the OpenWrt packages `sota-gateway` and `luci-app-sota`, the MikroTik ARM64 OCI archive, its installer, the CHR SDK and the ARM64 Entware IPK for Netcraze. Make changes in the source tree and rebuild the packages. The SDK package staging area and the output under `build/` are generated.

## Where to change things

- For connection state, recovery, profiles or HWID, start in `cmd/panel/`. `cmd/panel/router.go` connects the controller to the OpenWrt core. `internal/core/` implements the IPC adapter and `internal/profile/` handles transport profiles.
- For the MikroTik container, edit `cmd/mikrotik/` and the Linux/CHR SDK under `mikrotik/`. The panel and this supervisor share `internal/provider/` for API calls and `internal/coreupdate/` for CDN downloads, archive validation and IPC checks. Ship the MikroTik image without the vendor package or engine. Follow [the SDK guide](mikrotik/README.en.md) to run `make test` against its separate LAN client. For storage changes, `make measure-writes` measures RouterOS sectors and QEMU write requests during traffic, redundant commands and runtime Start/Stop. Verify both boot defaults with `SOTA_AUTOSTART=0` and `1`.
- For routing lists, inspect `cmd/panel/route_*.go`, `cmd/panel/routing.go` and `cmd/panel/presets/`. For changes to the form, edit `cmd/panel/web/routing.js`; the package recipe installs the same file into LuCI. The English strings live in `cmd/panel/web/messages.json`, and the menu translation lives in `openwrt/luci-app-sota/po/ru/sota.po`.
- For router lifecycle, inspect `openwrt/sota-gateway/files/etc/init.d/sota` and `files/usr/libexec/sota-policy` under that package. For a new LuCI RPC method, update the Go handler, the rpcd adapter, the LuCI ACL and its caller together.
- For standalone UI controls, edit `cmd/panel/web/`. The LuCI views and toolbar are under `openwrt/luci-app-sota/files/www/luci-static/resources/`. Keep both interfaces consistent when changing shared features. Router controllers are built with `-tags=luci_only`.
- The original engine comes from the pinned Sota Connect release. Its compatibility contract is in `research/contract-v1.json`. The extractor and the package script check the upstream artifact. Changes to the supported upstream version need matching compatibility evidence.

## Verify a change

Run the Go suite on Linux. Local tests use loopback HTTP fixtures. Format changed Go files with `gofmt`.

```sh
go test ./cmd/... ./internal/...
go test -tags=luci_only ./cmd/... ./internal/...
```

Choose integration tests to match the change. The OpenWrt lab scripts operate on a dedicated router/client VM pair and temporarily modify its settings. The service test actually reboots the guests. Paths, expected starting state and prerequisites are documented in the scripts and the [regression report](openwrt/REGRESSION.md).

| Change | Verification |
| --- | --- |
| Transport, routing, lists or exceptions | `tools/openwrt_regression.py` measures client TCP/UDP egress and DNS. Exact and wildcard domains, overlapping CIDR and HTTP refresh are distinct cases. |
| Service startup or cleanup | `tools/openwrt_service_regression.py` checks automatic restoration after boot and a persistent manual Stop. Compare client egress and the router's rules with the expected state. |
| DNS or DoH | `tools/openwrt_dns_regression.py` and `tools/openwrt_doh_regression.py` run against installed router filesystems in private network and mount namespaces. |
| UI or localization | Run `tools/openwrt_luci_regression.mjs` with the lab's LuCI URL. Run `tools/standalone_regression.mjs` with the standalone URL and the LuCI Sota directory URL. These require Node 22+ and Chrome/Chromium. Set `CHROME` for a custom executable. |
| Router packaging | Use the README build for each affected release. Inspect the IPK/APK and APK signature. For a release bump, keep both package recipes, install notes and archive names consistent. |

The offline MikroTik generator lives in `docs/mikrotik-configurator.html`. GitHub Pages publishes that same file as the [online configurator](https://s3xys4s.github.io/sotavpn-router/). Keep it usable offline. After editing LuCI’s snapshots run `node tools/sync-mikrotik-presets.mjs` and commit the regenerated catalog. Test a factory CHR installation both with lists and with full IPv4 routing. After uninstall, compare routing, DNS, env, RAM disk and the private image layer directory against the baseline. Run `node tools/mikrotik_configurator_test.mjs` for offline generation, localization and script downloads. Exercise generated RouterOS changes on the dedicated CHR with a separate LAN client.

For MikroTik management, keep the server catalog read-only and preserve the current tunnel while editing envs. Blank answers and cancelled changes must leave all envs intact. Run `mikrotik/test_reconfigure.py` on a fixture installation to verify hidden subscription key input, confirmation and cancellation. Verify these behaviors in an interactive CHR terminal. The one generated installer creates the named RouterOS scripts, including `sota-update-core` and `sota-import-core`. The two management sources in the optional offline ZIP must match the controls installed under System → Scripts. Check automatic LAN detection against one and multiple active subnets, plus manual /32 selection. Test running the installed Uninstall script, including cleanup of itself. Pages deploys the verified ARM64 OCI beside the generator so RouterOS can fetch it over HTTPS straight to tmpfs. Share machine-id normalization and hashing with OpenWrt in `internal/deviceid`. Keep existing explicit HWIDs during upgrades.

For interface-only installs, compare RouterOS routes, routing tables, firewall and DNS to their baseline. Test forwarding to the container with an administrator-added route and verify that the route survives Stop and Uninstall. The connected /30 is created by RouterOS when the installer assigns the interface address.

When changing MikroTik Start or Stop, exercise the startup scheduler after clearing RouterOS script globals while the guest is still running. Check both manual modes against the opposite boot default, then reboot and verify that the RAM override is gone. This reproduces a management-service restart observed with all routing presets installed.

On core recovery changes, exercise WAN failure with an active VPN, verify DNS and HTTPS reach the upstream through that tunnel, import an official Debian package with both routes down, and boot with the read-only fallback. Verify SHA-256, ELF and IPC before activation. OpenWrt stages, backs up and activates files in executable tmpfs. For weekly backups, test both slots, repeat the job with an unchanged release, interrupt an inactive-slot write, and boot offline. Keep the persistent directory read-only in the container. RouterOS advances the slot pin only after SHA-256 readback. Keep the browser extractor offline and compare its output to `tools/extract_fallback.py`.

## CI and publishing

The Entware target for Netcraze Hopper NC-3811 uses the shared panel with the `entware` build tag. Its package recipe, daemontools service, NDMS netfilter hook and legacy xtables/ipset policy live under `entware/`. Test with `go test -tags entware ./cmd/... ./internal/...`, `sh entware/build.sh` and `sudo bash tools/ci/test-entware.sh build/entware` on ARM64 Linux. The IPK regression uses an actual opkg installation and an independent LAN client and VPN server. Record physical NDMS testing separately. Keep the Entware IPK in the release checksums and require its regression before publishing a release.

The `Router builds` workflow builds OpenWrt, MikroTik and Entware in parallel. Keep `s3xys4s/sotavpn-routeros:latest` editable in the offline generator and test both registry and file imports. Use `make package` for an engine-free OCI and verify cold starts with `make test-core-boot`. Docker Hub credentials belong only to the publishing job. The registry settings check sees only presence booleans. If credentials are missing, report the skipped Docker Hub push separately from the GitHub Release assets. The subscription-free factory test runs on QEMU TCG in CI; use the independent LAN probes in `mikrotik/test_clean_install.py` to verify real VPN egress in the dedicated lab. Set `DOCKERHUB_USERNAME` as a repository variable and `DOCKERHUB_TOKEN` as an encrypted Actions secret. Use the dedicated collaborator identity. Never include registry credentials in the OCI, ZIP or RouterOS scripts.

## State and repository hygiene

Preserve existing keys, HWIDs, UCI settings and user lists across upgrades. Start and Restart use the selected server and transport. Manual Stop restores ordinary WAN and DNS. OpenWrt preserves manual Stop after reboot. MikroTik reads `SOTA_AUTOSTART` at boot and keeps button presses in RAM. A process crash with an active tunnel calls for reconnection. Report which of those paths you tested.

Use fixture credentials in tests. Keep subscription keys, provider profiles, real device state, APK private keys, browser profiles and raw diagnostic logs outside Git. A package build needs no subscription. Check the staged file list before committing. `tools/lab/history/` holds older one-off browser probes; the maintained regression entry points are in the table above.

