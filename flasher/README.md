# mf289f-flasher

Cross-platform Go application for migrating the ZTE MF289F to OpenWrt (live-verified on Vodafone DE B08 Ver.A(T2)). It compiles to a single static binary for Linux, macOS, and Windows with zero external runtime dependencies: no Python, no dumpimage, and no external SSH client.

The embedded local Web UI automatically switches between German and English based on the browser language, with a manual "DE / EN" toggle in the header. For terminal-only use, `./mf289f-flasher wizard` provides the same guided 5-step workflow and safety gates directly in the CLI. It auto-detects German or English from your locale, and you can override that with `--lang en` or `--lang de`.

## Safety checks and workflow

- **Automatic stock root access:** Implements the discovered ZTE MF289F factory-mode and chkSvr root transport directly in Go. If TCP 3535 is closed in normal mode (`fac_mode=0`), it enables factory mode automatically via the unauthenticated stock web API (`CHANGE_MODE`) without rebooting and waits for chkSvr to start. A read-only 0xe6 request reads `cr_version`: Vodafone DE "CR_VDFDEMF289FV1.0.0B08" is live-verified, while untested builds warn instead of blocking so the user can choose to continue (with an explicit confirmation prompt in `wizard` and an untested badge in the Web UI). Opcode 0xd1 then runs a temporary root command and returns output through a short-lived random-token HTTP callback on the PC. No admin password, SSH server, Python, helper file, or persistent service is required on the router.
- **MTD layout checks** protect against the inverted MF286D partition numbering. Stage 2 and post-install verification check all 20 MF289F partition names and sizes. OpenWrt may label mtd7 `0:reserved1` and mtd9 `ART` where stock uses `reserved1` and `0:ART`. The flasher requires ubi0 on mtd17 (`rootfs`, 0x01d00000 bytes). It never modifies SPI-NOR partitions mtd0 to mtd7, mtd9, mtd10, mtd12, or the Snapdragon X24 modem.
- **DE B08 U-Boot 2012.07 FIT verifier:** Requires raw FIT magic 0xd00dfeed, configuration `config@ap.dk04.1-c1`, load and entry address 0x80208000, and only crc32, sha1, or md5 hashes. It rejects sha256 hashes and external ramdisk-1 overlays, and supports both OpenWrt 25.12.x and 24.10.x.
- **Device support report for GitHub Issues:** If root access succeeds on an untested firmware or related ZTE model and a read-only partition or Stage 1 preflight guard rejects the layout, the Web UI, CLI wizard, and single-step commands automatically gather a sanitized, read-only Markdown report (saved as `device-support-report.md` in the workspace) with a one-click Copy button and GitHub issue link. It includes firmware, kernel, `/proc/mtd`, `ubinfo -a`, U-Boot banner, kernel FIT magic, hardware IDs, and available tools while excluding MAC addresses, IMEI, NVRAM, credentials, and raw ART calibration bytes. You can also generate one anytime via `mf289f-flasher report` or the **Create support report** button in Step 2.
- **Step 1, Images:** Lets you choose the OpenWrt version, download the official initramfs-zImage.itb with upstream sha256sums verification, build a custom squashfs-sysupgrade.bin via OpenWrt ASU with race-free Wi-Fi and 4-core speed tuning enabled by default, or upload and verify local files.
- **Step 2, Full backup:** Automatically opens root access through chkSvr, dumps and double-checks all 20 partitions from mtd00 to mtd19 totaling 130 MiB, verifies existing backup folders, and runs an offline audit of mtd06, mtd09, and mtd17. Manual root-shell relay and SSH remain available as advanced alternatives.
- **Step 3, Temporary system:** Uses the same automatic chkSvr root transport and embeds the exact [router_stage1_initramfs.sh](../scripts/router_stage1_initramfs.sh) script, verified byte-for-byte by Go tests. Before writing ubi0_0, it requires verified images, a verified backup, and a passing read-only preflight, then performs a RAM backup, 3x MD5 read-back, automatic rollback with exit code 31, a strict do-not-reboot lock on rollback failure with exit code 32, and no automatic reboot. The flash script writes to a local RAM log so a network drop cannot interrupt it through a broken output pipe.
- **Step 4, Permanent install** checks the MF289F board, initramfs, partitions and UBI volumes over SSH. It reports Wi-Fi and modem status and warns about bad blocks. Before removing the stock `ubi_rootfs`, it verifies the upload MD5, checks the image against OpenWrt's signature policy and device metadata, and calculates whether the installation will fit. It rechecks UBI space after removal and requires `sysupgrade -T -n` to pass before starting `sysupgrade -n`. A kernel-only retry skips removal. Unexpected volumes, including `ubi_rootfs_data`, stop the install.
- **Step 5, Finish:** Verifies permanent overlay storage, the UBI layout of kernel, rootfs, and rootfs_data — warning on any nonzero `bad_peb_count` — plus Wi-Fi status, the X24 modem, 4-core tuning status, and dmesg health, with one-click installers for [mf289f-tune-irq.sh](../templates/mf289f-tune-irq.sh) and [lte-reconnect.sh](../templates/lte-reconnect.sh).

## Download or build and run

Pre-built static executables for Windows x64 and ARM64, macOS Apple Silicon and Intel, and Linux x86_64 and ARM64 are available alongside SHA256SUMS on the [GitHub Releases](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) page. Because the release binaries are unsigned, Windows SmartScreen and Windows Defender Firewall may prompt on first run — allow access on your **Private** network so the router's temporary HTTP callback can reach your PC. On macOS, run `xattr -d com.apple.quarantine ./mf289f-flasher-*` after verifying SHA256SUMS.

To build from source, Go 1.26 or newer is required:

```bash
cd flasher
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o mf289f-flasher ./cmd/mf289f-flasher

# Browser workflow
./mf289f-flasher

# Guided terminal workflow with the same steps and safety gates
./mf289f-flasher wizard
```

The `wizard` subcommand runs the same guided steps and safety gates as the Web UI directly in the terminal, covering image selection, automatic stock root access, the 20-partition backup, Stage 1, reboot handoff with SSH wait and retry, Stage 2, and post-install checks. Individual subcommands such as `root`, `backup`, `stage1`, `stage2`, and the offline verifiers are also available for scripting.

Useful wizard options:

```bash
# Reuse local images and an existing verified backup
./mf289f-flasher wizard \
  --initramfs ./openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb \
  --sysupgrade ./openwrt-25.12.6-custom-squashfs-sysupgrade.bin \
  --backup-dir ./backup-mtd00-mtd19

# Use a Buildroot initramfs with temporary setup Wi-Fi instead of Ethernet for Stage 2
./mf289f-flasher wizard --initramfs ./openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-wifi-setup.itb

# Resume directly at Stage 2 (already booted in initramfs) or Step 5 (permanent OpenWrt)
./mf289f-flasher wizard --from stage2 --sysupgrade ./openwrt-25.12.6-custom-squashfs-sysupgrade.bin
./mf289f-flasher wizard --from postinstall

# Override stock callback and OpenWrt SSH settings when needed
./mf289f-flasher wizard --router 192.168.0.1 --local-ip 192.168.0.2 --ssh-host 192.168.1.1
```

For PCs without an Ethernet port, you can build a temporary setup-Wi-Fi initramfs using [prepare_initramfs_wifi_files.sh](../scripts/prepare_initramfs_wifi_files.sh) and [build-wifi-initramfs.yml](../.github/workflows/build-wifi-initramfs.yml) and pass it via `--initramfs`. The wizard verifies the local .itb image before use, including rejecting external ramdisk-1 overlays.

The server binds to loopback only at http://127.0.0.1:18289 by default, protects state-changing endpoints with a per-launch CSRF token and Origin check, and opens the Web UI in your browser.

### CLI options and commands

```bash
# Start Web UI on custom loopback address or workspace directory
./mf289f-flasher --addr 127.0.0.1:18289 --workdir ./mf289f-workspace --no-browser

# Run a root command directly on stock firmware through chkSvr (default command: id)
./mf289f-flasher root
./mf289f-flasher root 'uname -a; cat /proc/mtd'
./mf289f-flasher root --output mtd06.bin 'cat /dev/mtdblock6'

# Collect a read-only device support report for GitHub Issues
./mf289f-flasher report
./mf289f-flasher report --output device-support-report.md

# Create the complete backup automatically
./mf289f-flasher backup --dir ./backup-mtd00-mtd19

# Run the read-only Stage 1 check, or check and then execute with confirmation
./mf289f-flasher stage1 --image ./openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb --backup-dir ./backup-mtd00-mtd19
./mf289f-flasher stage1 --mode execute --confirm --image ./openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb --backup-dir ./backup-mtd00-mtd19

# Run the read-only Stage 2 initramfs check over SSH, or flash permanent OpenWrt with confirmation
./mf289f-flasher stage2 --image ./openwrt-25.12.6-custom-squashfs-sysupgrade.bin
./mf289f-flasher stage2 --mode execute --confirm --image ./openwrt-25.12.6-custom-squashfs-sysupgrade.bin

# Pure-Go offline verification commands
./mf289f-flasher verify-initramfs openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb
./mf289f-flasher verify-sysupgrade openwrt-25.12.6-ipq40xx-generic-zte_mf289f-squashfs-sysupgrade.bin
./mf289f-flasher audit-backup ./backup-mtd00-mtd19
```

Flag summary:

- **All stock live commands:** Accept `--router`, `--local-ip`, `--chk-port`, and `--timeout`.
- **`wizard` command:** Also accepts `--workdir`, `--from` with "images", "backup", "stage1", "stage2", or "postinstall", `--lang` with "auto", "en", or "de", plus `--initramfs`, `--sysupgrade`, `--backup-dir`, `--ssh-host`, `--ssh-port`, `--ssh-user`, and `--ssh-password`.
- **`stage2` command:** Accepts `--mode`, `--image`, `--confirm`, `--ssh-host`, `--ssh-port`, `--ssh-user`, `--ssh-password`, and `--timeout`.
- **Language and networking:** Single-step CLI commands follow your system locale or `MF289F_LANG=en|de`. Your PC and router must be able to reach each other over the stock LAN. The `--local-ip` address is auto-detected normally, so set it explicitly only if multiple interfaces or a VPN are active, and make sure your firewall allows the temporary callback from the router. Stage 1 never reboots automatically.

The standalone Python helper [mf289f_root.py](../scripts/mf289f_root.py) offers the same auto-factory activation, non-blocking firmware warning, single-command transport, and source-IP/token callback checks for users who prefer a script. It connects directly by default and supports `--local-ip` plus an optional SSH relay via `--relay <ssh-host>`.

### Cross-compile binaries

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-windows-amd64.exe ./cmd/mf289f-flasher
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-windows-arm64.exe ./cmd/mf289f-flasher
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-darwin-arm64 ./cmd/mf289f-flasher
CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-darwin-amd64 ./cmd/mf289f-flasher
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-linux-amd64 ./cmd/mf289f-flasher
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/mf289f-flasher-linux-arm64 ./cmd/mf289f-flasher
```

### Tests

```bash
go vet ./...
go test -race -v ./...
```

Test coverage across packages:

- **Stock root transport in internal/stockroot:** Emulates the exact 2049-byte request and 1025-byte response protocol, auto-enables factory mode via `CHANGE_MODE` when TCP 3535 is closed, flags untested builds with `VerifiedFirmware=false` instead of blocking, verifies binary output and hashes, and executes a real shell script with chunked curl output.
- **CLI and wizard in cmd/mf289f-flasher:** Covers the guided wizard flow, untested-firmware warning and confirmation prompt (decline-to-abort and confirm-to-continue), local Buildroot Wi-Fi initramfs selection, Stage 1 to Stage 2 wait and retry handoff, post-install settle retries, `--from` resume paths, safe abort before any Stage 1 write without confirmation, and `stage1` and `stage2` flag safety gates.
- **Device support report in internal/support:** Covers MAC and secret redaction, section parsing, Markdown formatting, prefilled GitHub issue URLs, and workspace file saving.
- **Stage 2 in internal/stage2** covers the order of OpenWrt image and platform checks, preflight failures that preserve stock, space before and after removal, and retry after a failed platform test.
- **Web UI API in internal/webui:** Covers the automatic root probe, manual and auto-triggered support reports on MTD mismatches, Stage 1 gates, execution results, and reboot authorization.
