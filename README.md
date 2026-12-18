# ZTE2WRT – OpenWrt Flasher for ZTE Routers

**Install OpenWrt over your local network without opening the case, soldering, or connecting a UART adapter.**

[Deutsche Version](README.de.md) · [Download latest release](https://github.com/synistr/zte-openwrt-flasher/releases/latest) · [Compatibility](#compatibility) · [Get started](#download-and-run) · [Report an issue](https://github.com/synistr/zte-openwrt-flasher/issues)

ZTE2WRT is a single OpenWrt installer for the ZTE LTE router family. The **MF289F** and **MF286D** are the first two models with device profiles.

Both routers have the same 20 flash partitions, numbered differently on each model. Each profile maps those partitions and identifies the right OpenWrt images for that model. The [five installation steps](#migration-overview) stay the same.

## Compatibility

A check mark means OpenWrt was successfully installed on that variant. If your model or firmware is missing, you can [send a compatibility report](#help-add-support-for-another-zte-router) without flashing your router.

| Model and variant | Status | What we know |
|---|---|---|
| **MF289F Vodafone DE B08, Ver.A(T2)** | ✅ **Tested on hardware** | We installed OpenWrt 24.10.8 on `CR_VDFDEMF289FV1.0.0B08` using the original scripts. The same router later ran 25.12.6. |
| **MF286D** | ✅ **Supported**<br>[Submit report][device-report] | [User report #1 (Nordic B14)](https://github.com/synistr/zte-openwrt-flasher/issues/1#issuecomment-7711742005) confirms a successful OpenWrt installation and mentions a separate modem issue. |
| **MF289F Vodafone IT B01 and T-Mobile PL** | 🔍 **Firmware analyzed**<br>[Submit report][device-report] | Both builds use the same access method as Vodafone DE B08. |
| **MF289F Ver.A(T1)** | 📋 **[Submit report][device-report]** | The flasher distinguishes [T1 and T2](guides/01-hardware-mtd-and-backup.md) when it checks the backup. We’ve only tested the full installation on T2. |
| **Other regional MF289F builds** | 📋 **[Submit report][device-report]** | We compare the partition layout with Vodafone DE B08. |
| **MF289D, MF297D, MF287 Pro, MF286C, MF282+** | 📋 **[Submit report][device-report]** | These models have no installation profile yet. A read-only report helps us assess the firmware and partition layout. |
| **MF287+, MF286R, MF286A and MF286** | ⚠️ **Unsupported** | The firmware we checked supports version queries but lacks the root access method used by the flasher. |

[device-report]: https://github.com/synistr/zte-openwrt-flasher/issues/new?template=compatibility_report.yml

### Help add support for another ZTE router

We added the MF286D profile using the partition layout [shared by an owner](https://github.com/synistr/zte-openwrt-flasher/issues/1). A report from your router helps us see what we can reuse and where your model or firmware differs.

1. Download the [latest flasher](https://github.com/synistr/zte-openwrt-flasher/releases/latest). For v1.1.2 and earlier, replace `zte2wrt` with `mf289f-flasher` in the examples below.
2. Connect to the router through its stock LAN or Wi-Fi.
3. Run the read-only report:

   ```bash
   ./zte2wrt-* report
   ```

   On Windows:

   ```powershell
   .\zte2wrt-windows-amd64.exe report
   ```

   Add `--router 192.168.x.1` if the router is not at `192.168.0.1`.

   Or start ZTE2WRT without arguments. If the router check finds an unknown flash layout or gets no root access, the router screen offers **Report on GitHub** with the form already filled in. You can also create the report under **Details › Advanced options › Support report**. Routers without root access need the Web UI, because the `report` command needs the same access as the installer.
4. Paste the generated Markdown into the [compatibility report form][device-report].

> [!IMPORTANT]
> The `report` command is strictly read-only. It never writes to flash and automatically removes MAC addresses, IMEI data, credentials, and raw Wi-Fi calibration bytes.

## Download and run

Releases through v1.1.2 use the filename prefix `mf289f-flasher-`. Use the actual filename of your download in the commands below.

Download the executable for your operating system and `SHA256SUMS` from the [latest release](https://github.com/synistr/zte-openwrt-flasher/releases/latest). You don’t need the stock admin password or an SSH server on the router.

In the Web UI or with the wizard’s `--device` option, select the exact model printed on your router’s label. The same profile applies regardless of your carrier or SIM card.

### Windows

Double-click `zte2wrt-windows-amd64.exe`, or start the terminal wizard from PowerShell:

```powershell
.\zte2wrt-windows-amd64.exe wizard
```

### Linux and macOS

```bash
chmod +x zte2wrt-*
./zte2wrt-*          # Guided browser UI
./zte2wrt-* wizard   # Guided terminal workflow
```

<p align="center">
  <img src="assets/webui-en.png" alt="ZTE2WRT Web UI" width="760">
</p>

### What the flasher automates

- Stock firmware detection and factory-mode activation
- Temporary root access through the stock `chkSvr` service
- Backup and verification of all 20 flash partitions
- Offline FIT, SquashFS, and U-Boot compatibility checks
- Temporary OpenWrt installation with a stock kernel backup in RAM
- Permanent OpenWrt installation
- Optional four-core IRQ and RPS tuning on the MF289F

## Before flashing

> [!CAUTION]
> Keep the router powered on during installation. If it can no longer boot, recovery may require opening the case and using a 3.3 V UART adapter.

The reference firmware versions are Vodafone DE B08 for the MF289F and Nordic B14 for the MF286D. The flasher warns you about unfamiliar firmware and stops if it detects a different model.

- Internet access is needed during Step 1 to download and prepare the OpenWrt images.
- Use Ethernet after Stage 1 unless you prepared the optional [setup Wi-Fi image](scripts/prepare_initramfs_wifi_files.sh) for the MF289F.
- The flasher creates and verifies a backup of all 20 partitions before writing.
- Keep a separate backup folder for each physical router. If existing files cannot be verified against the manifest, keep them and choose a fresh folder. A model match alone cannot identify an individual router.
- The flasher checks the partition table, UBI attachment, backup, and images against the selected profile before writing. A matching partition table alone cannot establish bootloader compatibility.
- If the kernel volume resize fails or the write cannot be verified, Stage 1 attempts rollback from RAM and reports the result.

## Migration overview

```text
1. Prepare images
   Download and verify the official initramfs
   Prepare and verify the standard or custom sysupgrade image

2. Inspect and back up
   Enable factory mode
   Detect the firmware and partition layout
   Back up and verify all 20 flash partitions

3. Boot temporary OpenWrt
   Back up the stock kernel in RAM
   Write the temporary image and read it back to verify it
   Allow up to three write attempts

4. Install permanent OpenWrt
   Connect to 192.168.1.1
   Check Wi-Fi and the modem
   Install the prepared sysupgrade image

5. Finish setup
   Set the root password
   Configure QMI LTE
   Optionally apply four-core performance tuning on the MF289F
   Save an OpenWrt configuration backup
```

The [flasher guide](flasher/README.md) covers both profiles. The [manual installation guide](guides/02-openwrt-installation.md) uses MF289F images and partition numbers.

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
xattr -d com.apple.quarantine ./zte2wrt-*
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
  -o zte2wrt ./cmd/zte2wrt
```

All commands and development details are documented in the [flasher README](flasher/README.md).

</details>

## Recovery essentials

- Stage 1 confirms rollback with exit code 31 and the complete `ROLLBACK_VERIFIED_OK` message.
- If rollback is unconfirmed (32), the stock volume checks fail (33), or the final sync fails (34), keep the router powered on and follow the on-screen instructions before rebooting.
- There is currently no automated OpenWrt-to-stock restoration tool.
- Keep the entire backup private. It contains device-specific calibration, MAC addresses and credentials.
- The ART, MAC and configuration partitions are mtd9, mtd10 and mtd12 on the MF289F, and mtd1, mtd2 and mtd4 on the MF286D.

For serial recovery, see the OpenWrt UART and TFTP guides for the [MF289F](https://openwrt.org/toh/zte/mf289f) and [MF286D](https://openwrt.org/toh/zte/mf286d).

## Documentation

- [Hardware, partitions, and backup](guides/01-hardware-mtd-and-backup.md)
- [Manual OpenWrt installation for the MF289F](guides/02-openwrt-installation.md)
- [Wi-Fi, LTE, and post-installation setup](guides/03-wifi-lte-and-post-install.md)
- [Pitfalls and lessons learned](guides/04-pitfalls-and-lessons-learned.md)
- [Flasher commands and development](flasher/README.md)

Provided for educational use and for owners maintaining or migrating their own ZTE hardware.
