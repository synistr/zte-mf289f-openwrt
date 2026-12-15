# ZTE MF289F / MF286D: No-UART OpenWrt Flasher

**The flasher has separate hardware profiles for the MF289F and MF286D. Other ZTE LTE routers can generate a read-only compatibility report.**

[Deutsche Version](README.de.md) · [Download latest release](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) · [Installation guide](guides/02-openwrt-installation.md) · [Report an issue](https://github.com/synistr/zte-mf289f-openwrt/issues)

Install OpenWrt on the Vodafone DE MF289F entirely through its network connection. The process requires no case opening, soldering, UART adapter, stock admin password, or stock SSH server.

The complete migration has been tested on the **ZTE MF289F with Vodafone DE B08, Ver.A(T2)** using OpenWrt 25.12.6 and 24.10.8.

**Live verification marks the completed end-to-end hardware test. Firmware decompilation confirms the exact same `CHANGE_MODE` → `chkSvr` → `0xe6`/`0xd1` root path in other regional MF289F firmware builds and the examined MF286D builds, showing that the method is shared across multiple ZTE models. Other ZTE LTE routers from this factory-firmware family are highly likely to be affected by the same root-access path. The read-only report identifies the exact handler and partition compatibility needed to add full support.**

## Choose your path

### Install OpenWrt on a supported MF289F or MF286D

Choose the model printed on the router. Vodafone DE B08 and Nordic B14 are reference firmware builds. The carrier and SIM do not determine the profile.

[Download the latest flasher](https://github.com/synistr/zte-mf289f-openwrt/releases/latest). Select the model in the Web UI or use the wizard’s `--device` option. The MF286D profile remains experimental. See [Compatibility](#compatibility) for the Nordic B14 modem issue.

An unfamiliar firmware version triggers a warning. A recognized different model blocks installation. The partition layout, UBI attachment, backup and images must match the selected device. Matching partitions alone cannot establish bootloader compatibility.

### Help add support for another ZTE router

Have an **MF289D, MF297D, MF287 Pro, MF286C, MF282+**, an untested MF286D or MF289F firmware, or another ZTE LTE router?

You can help add support in about one minute:

1. Download the [latest flasher](https://github.com/synistr/zte-mf289f-openwrt/releases/latest).
2. Connect to the router through its stock LAN or Wi-Fi.
3. Run the read-only report:

   ```bash
   ./mf289f-flasher-* report
   ```

   On Windows:

   ```powershell
   .\mf289f-flasher-windows-amd64.exe report
   ```

   You can also open the Web UI and select **Create support report** in Step 2. Add `--router 192.168.x.1` if the router is not at `192.168.0.1`.
4. Paste the generated Markdown into a [new compatibility-report issue](https://github.com/synistr/zte-mf289f-openwrt/issues/new?template=compatibility_report.yml).

> [!IMPORTANT]
> The `report` command is strictly read-only. It never writes to flash and automatically removes MAC addresses, IMEI data, credentials, and raw Wi-Fi calibration bytes. Even a previously untested router produces useful information about its firmware and partition layout.

## Compatibility

| Model and firmware | Support status | Evidence |
|---|---|---|
| **MF289F Vodafone DE B08, Ver.A(T2)** | ✅ **Live verified** | Complete backup, temporary boot, and permanent OpenWrt installation tested end to end. |
| **MF289F Vodafone IT B01 and T-Mobile PL** | ✅ **Exact root path confirmed in firmware** | Decompilation confirms the same factory-mode activation, `chkSvr` service, version-read command, and `0xd1` root command handler. Live installation reports are wanted. |
| **Other MF289F regional builds and Ver.A(T1)** | ⚡ **Highly likely compatible — report wanted** | The analyzed regional builds share the exact path. The flasher permits installation after a warning while retaining all exact device-profile, MTD, UBI, and stock-FIT guards. |
| **MF286D Nordic B14** | ✅ **Successful installation reported** ([#1](https://github.com/synistr/zte-mf289f-openwrt/issues/1#issuecomment-7711742005)) | The user also reported a problem with the B14 modem firmware under OpenWrt. Official OpenWrt 24.10.8 and 25.12.6 images passed offline checks. |
| **MF286D T-Mobile PL and other regional builds** | **Untested installation** | The same MF286D profile applies across carriers. Each build needs its own compatibility evidence. Reports welcome. |
| **MF289D, MF297D, MF287 Pro, MF286C, MF282+**, and other ZTE routers | ⚡ **Highly likely affected — report wanted** | The factory stack is shared across this ZTE router family. The read-only report checks whether each firmware has the same handler and maps its partition layout. |
| **MF287+, MF286R, MF286A, and MF286** | ⚠️ **Current method unsupported** | Factory mode and version reading are present, while the required `0xd1` command handler is absent. |

## Download and run

Download the executable for your operating system and `SHA256SUMS` from the [latest release](https://github.com/synistr/zte-mf289f-openwrt/releases/latest).

### Windows

Double-click `mf289f-flasher-windows-amd64.exe`, or start the terminal wizard from PowerShell:

```powershell
.\mf289f-flasher-windows-amd64.exe wizard
```

### Linux and macOS

```bash
chmod +x mf289f-flasher-*
./mf289f-flasher-*          # Guided browser UI
./mf289f-flasher-* wizard   # Guided terminal workflow
```

<p align="center">
  <img src="assets/webui-en.png" alt="mf289f-flasher Web UI" width="760">
</p>

The flasher handles:

- Stock firmware detection and factory-mode activation
- Temporary root access through the stock `chkSvr` service
- Backup and verification of all 20 flash partitions
- Offline FIT, SquashFS, and U-Boot compatibility checks
- Temporary OpenWrt installation with automatic rollback
- Permanent OpenWrt installation
- Post-installation four-core IRQ and RPS tuning

## Before flashing

> [!CAUTION]
> Flashing router firmware always carries a risk of making the device unbootable. Manual recovery requires opening the router and using a 3.3 V UART adapter.

Important requirements:

- The fully verified target is **Vodafone DE B08 `CR_VDFDEMF289FV1.0.0B08` on MF289F Ver.A(T2)**.
- Internet access is needed during Step 1 to download and prepare the OpenWrt images.
- An Ethernet connection is required after the temporary OpenWrt image boots in Stage 1.
- The flasher creates and verifies a backup of all 20 partitions before writing.
- Keep a separate backup folder for each physical router. If existing files cannot be verified against the manifest, keep them and choose a fresh folder. A model match alone cannot identify an individual router.
- The MF289F partition layout is inverted relative to the MF286D. The flasher checks the actual partition table before allowing any write.
- If Stage 1 verification fails, the original stock kernel is restored from RAM and verified automatically.

Computers without Ethernet can use the optional [setup-Wi-Fi initramfs workflow](scripts/prepare_initramfs_wifi_files.sh).

## Migration overview

```text
1. Prepare images
   Download and verify the official initramfs
   Build and verify the custom sysupgrade image

2. Inspect and back up
   Enable factory mode
   Detect the firmware and partition layout
   Back up and verify all 20 flash partitions

3. Boot temporary OpenWrt
   Write only the temporary initramfs volume
   Verify it three times
   Restore the stock kernel automatically if verification fails

4. Install permanent OpenWrt
   Connect through Ethernet at 192.168.1.1
   Verify Wi-Fi and the X24 modem
   Install the prepared sysupgrade image

5. Finish setup
   Set the root password
   Configure QMI LTE
   Apply four-core performance tuning
   Save an OpenWrt configuration backup
```

See the [complete installation guide](guides/02-openwrt-installation.md) for detailed instructions and manual verification steps.

## How stock root access works

The flasher uses functionality already present in the stock ZTE firmware.

1. It enables factory mode through the stock `CHANGE_MODE` Web API.
2. It reads the firmware version through `chkSvr` on TCP port 3535.
3. It uses the stock `0xd1` command handler to fetch and execute a temporary script as root.
4. A short-lived HTTP listener returns the output and closes immediately afterward.
5. Nothing is installed persistently on the stock firmware.

Firmware decompilation confirms this chain in Vodafone IT B01, T-Mobile PL, and the examined MF286D builds. The complete process has also been verified on live Vodafone DE B08 hardware.

Technical details are documented in the [installation guide](guides/02-openwrt-installation.md).

<details>
<summary><strong>First-run operating-system notes</strong></summary>

### Windows

Verify `SHA256SUMS`, then select **More info → Run anyway** if SmartScreen appears.

Allow the flasher on the **Private** network when Windows Firewall asks. The router must be able to reach the temporary callback listener on the computer.

### macOS

Verify `SHA256SUMS`, then remove the downloaded-file quarantine flag:

```bash
xattr -d com.apple.quarantine ./mf289f-flasher-*
```

### Linux

Temporarily allow callbacks from the router if a firewall is active:

```bash
sudo ufw allow from 192.168.0.1
```

Remove the rule after installation:

```bash
sudo ufw delete allow from 192.168.0.1
```

</details>

<details>
<summary><strong>Build from source</strong></summary>

Go 1.26 or newer is required.

```bash
cd flasher
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o mf289f-flasher ./cmd/mf289f-flasher
```

All commands and development details are documented in the [flasher README](flasher/README.md).

</details>

## Recovery essentials

- If Stage 1 returns exit code 31, the stock kernel was restored and verified successfully.
- If Stage 1 returns exit code 32, **do not reboot or disconnect power**. Follow the on-screen recovery instructions while the router is still running.
- There is currently no automated OpenWrt-to-stock restoration tool.
- Keep the complete 20-partition backup in a safe location.
- Never publish `mtd09.bin`, `mtd10.bin`, or `mtd12.bin`. They contain device-specific calibration, MAC, and credential data.

For serial recovery, see the [OpenWrt MF289F UART and TFTP guide](https://openwrt.org/toh/zte/mf289f).

## Documentation

- [Hardware, partitions, and backup](guides/01-hardware-mtd-and-backup.md)
- [OpenWrt installation](guides/02-openwrt-installation.md)
- [Wi-Fi, LTE, and post-installation setup](guides/03-wifi-lte-and-post-install.md)
- [Pitfalls and lessons learned](guides/04-pitfalls-and-lessons-learned.md)
- [Flasher commands and development](flasher/README.md)

Provided for educational use and for owners maintaining or migrating their own ZTE hardware.
