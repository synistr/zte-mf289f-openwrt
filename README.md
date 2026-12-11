# ZTE MF289F / MF286D / MF289D / MF297D: No-UART OpenWrt Flasher & Guide

Deutsche Version: [README.de.md](README.de.md)

Software-only OpenWrt migration from stock ZTE firmware — no UART adapter, no soldering, and no opening the case. Live-verified on the **ZTE MF289F** (Vodafone DE B08, Ver.A(T2)), with read-only device reports ready for the **ZTE MF286D** and actively expanding to **MF289D**, **MF297D**, and other ZTE LTE routers.

## Supported models & other ZTE routers

| Model / Firmware | Status | Notes |
|---|---|---|
| **ZTE MF289F** — Vodafone DE `CR_VDFDEMF289FV1.0.0B08` (Ver.A(T2)) | **Verified** | Live-tested end-to-end with OpenWrt 25.12.6 and 24.10.8. |
| **ZTE MF289F** — Ver.A(T1) & other regional builds (Vodafone IT, T-Mobile PL, Elisa, Three, etc.) | **Flashing allowed (untested live)** | Same factory-mode + `chkSvr` path confirmed offline in Vodafone IT B01 and T-Mobile PL. Warns instead of blocking; MTD, UBI, FIT, and Secure Boot guards stay active. |
| **ZTE MF286D** — Three UK, Nordic, T-Mobile PL, etc. | **Read-only `report` ready** | Same factory-mode + `chkSvr` path confirmed offline in Nordic B14 and T-Mobile PL. Flashing is safely blocked by the MF289F partition guard until a dedicated MF286D profile is added. |
| **ZTE MF289D, MF297D, MF287 Pro, MF286C, MF282+** & other ZTE LTE routers | **Help test (`report`)** | Unchecked so far — run the read-only `report` command below so we can inspect your layout and see if support can be added. |
| **ZTE MF287+, MF286R, MF286A, MF286** | **Checked offline (not yet)** | Share factory mode and `chkSvr` (`0xe6`), but lack opcode `0xd1`; would need a separate method. |

> [!TIP]
> **Have an MF286D, an untested MF289F build, or another ZTE LTE router?**
> Help add full support in under a minute with zero writes to your router:
> 1. Download the latest binary from [GitHub Releases](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) and connect to your router's LAN or Wi-Fi.
> 2. Run `./mf289f-flasher-* report` (Windows: `.\mf289f-flasher-windows-amd64.exe report`), or open the Web UI and click **Create support report** in Step 2. Add `--router 192.168.x.1` if your router is not at `192.168.0.1`.
> 3. Paste the generated Markdown into a new [GitHub issue](https://github.com/synistr/zte-mf289f-openwrt/issues).
>
> `report` is **strictly read-only** and automatically strips MAC addresses, IMEI, credentials, and raw Wi-Fi calibration bytes. If a backup or flash check hits a different partition layout, built-in guards stop before writing anything and generate the same report for you.

## Before you flash

> [!CAUTION]
> Flashing router firmware can brick your device, and without a 3.3 V UART adapter you cannot recover manually if a flash fails.
>
> The MF289F MTD layout is inverted relative to the MF286D (`mtd9` is `0:ART` Wi-Fi calibration, `mtd17` is `rootfs`) — never apply MF286D manual commands to an MF289F. The flasher checks the partition table automatically, backs up all 20 partitions before writing, and automatically rolls Stage 1 back if verification fails.

- **Internet for Step 1 only:** Download the official initramfs and build your sysupgrade image while online; Steps 2–4 only need a direct connection to the router.
- **Ethernet cable for Stage 2:** Needed for the LAN port after Stage 1. No Ethernet port? See the optional setup-Wi-Fi initramfs workflow in [prepare_initramfs_wifi_files.sh](scripts/prepare_initramfs_wifi_files.sh) and [build-wifi-initramfs.yml](.github/workflows/build-wifi-initramfs.yml).
- **OpenWrt version & fallback:** Defaults to OpenWrt 25.12.6, with 24.10.8 available as a fallback. If your firmware lacks the factory API or you need serial recovery, use the [OpenWrt Wiki 3.3 V UART/TFTP guide](https://openwrt.org/toh/zte/mf289f).

## Quick start

`mf289f-flasher` ([flasher/README.md](flasher/README.md)) is a single static Go binary for Windows, macOS, and Linux with both a local browser UI and a terminal wizard (English & German). It handles factory mode, temporary root access, offline FIT/SquashFS checks, the 20-partition backup and audit, Stage 1 and Stage 2 flashing, and the 4-core speed fix — no stock admin password or SSH server needed.

![mf289f-flasher Web UI](assets/webui-en.png)

### Download (recommended)

Grab the latest pre-built executable and `SHA256SUMS` from [GitHub Releases](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) (or browse [all releases](https://github.com/synistr/zte-mf289f-openwrt/releases)):

```bash
# macOS / Linux
chmod +x mf289f-flasher-*
./mf289f-flasher-*          # Guided browser UI (default)
./mf289f-flasher-* wizard   # Guided terminal workflow
./mf289f-flasher-* report   # Read-only device report for GitHub Issues
```

On Windows, double-click `mf289f-flasher-windows-amd64.exe`, or run `.\mf289f-flasher-windows-amd64.exe wizard` / `report` in PowerShell.

**First-run OS notes** (live-verified from Linux; Windows and macOS binaries are cross-compiled and CI-tested from the same Go code):
- **Windows SmartScreen:** Verify `SHA256SUMS`, then click **More info** → **Run anyway**.
- **Windows Firewall:** Allow access on your **Private** network so the router's temporary HTTP callback can reach your PC (switch the connection profile from Public to Private if needed).
- **macOS Gatekeeper:** Verify `SHA256SUMS`, then run `xattr -d com.apple.quarantine ./mf289f-flasher-*`.
- **Linux firewall:** Temporarily allow traffic from the router during Steps 2–3, e.g. `sudo ufw allow from 192.168.0.1` (and remove with `sudo ufw delete allow from 192.168.0.1` afterward).

### Build from source or use standalone scripts

Requires Go 1.26+:

```bash
cd flasher
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o mf289f-flasher ./cmd/mf289f-flasher
```

All CLI subcommands (`wizard`, `report`, `root`, `backup`, `stage1`, `stage2`, `verify-initramfs`, `verify-sysupgrade`, `audit-backup`) are documented in [flasher/README.md](flasher/README.md).

Prefer auditable standalone scripts instead of a compiled binary? Four scripts (~850 lines total, Python stdlib + POSIX `sh` + `u-boot-tools`) run the entire migration manually: [verify_initramfs.sh](scripts/verify_initramfs.sh), [verify_sysupgrade.py](scripts/verify_sysupgrade.py), [mf289f_root.py](scripts/mf289f_root.py), and [router_stage1_initramfs.sh](scripts/router_stage1_initramfs.sh) — see [01-hardware-mtd-and-backup.md](guides/01-hardware-mtd-and-backup.md) and [02-openwrt-installation.md](guides/02-openwrt-installation.md).

## How root access works on stock firmware

Both `mf289f-flasher` and [mf289f_root.py](scripts/mf289f_root.py) obtain temporary local root on stock ZTE firmware without a router password or SSH server:

1. **Enable factory mode (`CHANGE_MODE`):** `chkSvr` only listens on TCP 3535 while factory mode (`fac_mode=1`) is enabled. If port 3535 is closed, the tool queries `/goform/goform_get_cmd_process` for `wa_inner_version`, `cr_version`, and `RD`, computes `AD = md5(md5(wa_inner_version + cr_version) + RD)`, and posts `goformId=CHANGE_MODE&change_mode=1&AD=<AD>` to `/goform/goform_set_cmd_process`. This runs `mode_change 1` and starts `chkSvr` in place without rebooting (verified live on MF289F DE B08 and offline on MF289F IT B01 / T-Mobile PL and MF286D Nordic B14 / T-Mobile PL).
2. **Read firmware version (`0xe6`):** Queries `cr_version` on TCP 3535 without authentication. Untested firmware strings trigger a warning rather than a hard block while all hardware and Secure Boot guards stay active.
3. **Run temporary script (`0xd1`):** Opcode `0xd1` passes a short parameter into a shell command that fetches and runs a temporary script from a short-lived, random-token HTTP listener on your PC in `chkSvr`'s root context (`uid=0`), returning binary-safe output with MD5 and SHA-256 verification. The listener closes immediately afterward and nothing is installed persistently on the router.

Because `CHANGE_MODE`, `mode_test`/`mode_change`, and `chkSvr` are part of ZTE's shared stock userland, the same mechanism applies across multiple MF289F regions, the MF286D, and potentially additional ZTE routers. Full protocol details live in [02-openwrt-installation.md](guides/02-openwrt-installation.md) and [stockroot.go](flasher/internal/stockroot/stockroot.go).

## Migration overview

```text
1. Offline prep          Download & verify initramfs-zImage.itb; build & verify custom sysupgrade.bin
2. Root & full backup    Enable factory mode if needed -> read cr_version -> verify mtd9=0:ART / mtd17=rootfs
                         Dump all 20 partitions (130 MiB) & verify raw FIT magic 0xd00dfeed (Secure Boot OFF)
3. Stage 1 (temporary)   Update only ubi0_0 with initramfs after preflight & RAM backup
                         3x MD5 read-back and automatic rollback on error; stock ubi_rootfs stays untouched
4. Stage 2 (permanent)   Over LAN at 192.168.1.1: verify Wi-Fi & X24 modem -> ubirmvol ubi_rootfs -> sysupgrade -n
5. Post-install          Set root password, configure QMI LTE, enable 4-core IRQ/RPS tuning, save config backup
```

After flashing OpenWrt, the **Power** and **Network** LEDs stay solid while the **Wi-Fi** LED stays off at idle and blinks on traffic.

## Verified hardware (MF289F Ver.A(T2))

| Item | Verified value |
|---|---|
| Hardware | ZTE MF289F Ver.A(T2), IPQ4019, 256 MiB RAM, 2 MiB SPI-NOR + 128 MiB SPI-NAND |
| Wi-Fi & modem | Dual-band 2x2 IPQ4019 (`bmi-board-id` 20 / 21), Snapdragon X24 (`19d2:1432`, `/dev/cdc-wdm0`, `wwan0`) |
| Stock baseline | Vodafone DE `CR_VDFDEMF289FV1.0.0B08`, Linux 3.14.77, U-Boot 2012.07 |
| OpenWrt releases | 25.12.6 (default) and 24.10.8 (fallback) |
| Final `mtd17` UBI | `ubi0_0` kernel 3.2 MiB, `ubi0_1` rootfs 5.4 MiB, `ubi0_2` rootfs_data 16.4 MiB (~12.6 MiB free) |
| Verified features | Dual-band Wi-Fi on first boot, QMI Dual-Stack LTE, LuCI HTTPS, SSH, `owut`, Watchcat, 4-core IRQ/RPS (~100 → 369 Mbps) |

## Troubleshooting & recovery

- **Probe or backup hangs / times out:** Disconnect any VPN and allow the router's temporary HTTP callback through your firewall (Windows **Private** network; Linux `sudo ufw allow from 192.168.0.1`), or pass `--local-ip <pc-ip>` explicitly.
- **Cannot reach `192.168.1.1` after Stage 1:** Wait 60–90 seconds and check that Ethernet is plugged into the **LAN** port (try the other port if unsure).
- **Factory mode or `chkSvr` unreachable:** Your firmware may not expose `CHANGE_MODE` or `0xd1`. Use the [OpenWrt Wiki 3.3 V UART/TFTP guide](https://openwrt.org/toh/zte/mf289f) instead.
- **Stage 1 exit code 31 (safe auto-rollback):** The stock kernel was restored byte-for-byte from RAM and verified, so your router is safely back on stock firmware. Check flash health with `./mf289f-flasher root 'ubinfo -a; dmesg | tail -n 40'` before retrying or rebooting.
- **Stage 1 exit code 32 (rollback failed):** **Do not reboot or unplug power.** Follow the on-screen instructions to restore `/tmp/stock_kernel_backup.bin` via `./mf289f-flasher root` while the router is still running, or share `ubinfo -a`, `dmesg`, and `/proc/mtd` in a [GitHub issue](https://github.com/synistr/zte-mf289f-openwrt/issues), on the [OpenWrt Forum](https://forum.openwrt.org/), or on [OpenWrt Matrix/IRC](https://openwrt.org/contact).
- **Returning to stock & unbricking:** There is no automated return-to-stock tool (OpenWrt has no `chkSvr`), but your 20-partition backup keeps the bootloader, calibration, MAC, and config intact. Unbricking requires a 3.3 V UART adapter via the [OpenWrt Wiki guide](https://openwrt.org/toh/zte/mf289f).
- **Opening an issue:** Attach your `report` output or log excerpt to a [GitHub issue](https://github.com/synistr/zte-mf289f-openwrt/issues). **Never upload `mtd09.bin`, `mtd10.bin`, or `mtd12.bin`** (device-unique calibration, MAC, and credentials).

## Repository contents

### Guides

1. [01-hardware-mtd-and-backup.md](guides/01-hardware-mtd-and-backup.md) — Hardware revisions, full `mtd0`–`mtd19` layout, read-only backup, and U-Boot/Secure Boot checks.
2. [02-openwrt-installation.md](guides/02-openwrt-installation.md) — Image verification, why two-stage flashing is needed on Linux 3.14.77, and manual installation steps.
3. [03-wifi-lte-and-post-install.md](guides/03-wifi-lte-and-post-install.md) — First login, LEDs, QMI Dual-Stack LTE, Wi-Fi, Watchcat reconnect, 4-core tuning, and backups.
4. [04-pitfalls-and-lessons-learned.md](guides/04-pitfalls-and-lessons-learned.md) — Root causes and guards for every issue found during testing.

### Tools, scripts & templates

| Path | Purpose |
|---|---|
| [flasher/](flasher/README.md) | Pure-Go `mf289f-flasher` app (Web UI, CLI wizard, `report`, backup, Stage 1/2, offline verifiers) |
| [scripts/mf289f_root.py](scripts/mf289f_root.py) | Standalone binary-safe stock root helper (direct LAN or SSH relay) |
| [scripts/router_stage1_initramfs.sh](scripts/router_stage1_initramfs.sh) | On-router Stage 1 `ubi0_0` flasher with preflight, RAM backup, 3x MD5, and auto-rollback |
| [scripts/verify_initramfs.sh](scripts/verify_initramfs.sh) / [verify_sysupgrade.py](scripts/verify_sysupgrade.py) | Offline U-Boot 2012.07 FIT and SquashFS verifiers |
| [scripts/prepare_initramfs_wifi_files.sh](scripts/prepare_initramfs_wifi_files.sh) / [build-wifi-initramfs.yml](.github/workflows/build-wifi-initramfs.yml) | Optional Buildroot setup-Wi-Fi initramfs workflow (for PCs without Ethernet) |
| [templates/](templates/) | Package lists (`25.12` / `24.10.8`), `99-asu-defaults.sh`, `mf289f-tune-irq.sh` (4-core tuning), `lte-reconnect.sh` |
| [.github/workflows/ci.yml](.github/workflows/ci.yml) / [release-flasher.yml](.github/workflows/release-flasher.yml) | CI tests and cross-platform release builds |
| [LICENSE](LICENSE) | MIT license |

Provided for educational use and for owners maintaining or migrating their own ZTE hardware.
