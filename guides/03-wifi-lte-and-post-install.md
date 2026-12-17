# 03: Post-Install Setup, QMI LTE, Wi-Fi & 4-Core Speed Tuning

This guide covers the MF289F Ver.A(T2) with the Snapdragon X24 modem. The modem settings and four-core tuning are specific to this hardware. For the MF286D, use the [matching flasher profile](../flasher/README.md).

## 1. First login and LED status

### LED indicators

Power solid, Network solid, and Wi-Fi LED off is the normal idle ready state on OpenWrt. OpenWrt binds the Wi-Fi LED to the phy0tpt traffic trigger, so it stays off until Wi-Fi traffic flows.

### First LuCI login and root password

1. Open https://192.168.1.1 and accept the local self-signed certificate warning.
2. Leave the password field empty and click Log in.
3. Go to System > Administration and set a strong root password right away.

## 2. Internal Snapdragon X24 LTE modem with QMI Dual-Stack

The internal Qualcomm Snapdragon X24, USB ID 19d2:1432, appears as `/dev/cdc-wdm0` and wwan0, along with AT and DIAG serial ports `/dev/ttyUSB0` to `/dev/ttyUSB2`.

Leave lan, wan, and wan6 untouched, since wan and wan6 belong to the Ethernet WAN port, and add a new lte interface in LuCI:

1. Open Network > Interfaces > Add new interface:
   - Name: "lte"
   - Protocol: QMI Cellular
   - Click Create interface
2. General Settings tab:
   - Modem device: `/dev/cdc-wdm0`
   - APN: your carrier APN, such as "web.vodafone.de" for Vodafone DE, "internet" for O2 DE, or "internet.v6.telekom" for Telekom DE
   - IPv6 APN: leave blank unless your carrier requires a separate IPv6 APN
   - PIN: leave blank unless SIM PIN lock is enabled
   - PAP/CHAP username and password: leave blank unless required by your carrier
   - PDP Type: "IPv4/IPv6"
3. Firewall Settings tab:
   - Assign firewall-zone: "wan"
4. Click Save, then Save & Apply.

### Verifying Dual-Stack with IPv4 and IPv6-PD

Wait 10 to 20 seconds after applying. In Network > Interfaces, OpenWrt creates lte_4 and lte_6 on wwan0:

- IPv6: if supported by your carrier, you receive a native IPv6 address plus an IPv6-PD /64 prefix delegated to lan.
- IPv4: verify an IPv4-only address loads, such as https://ipv4.icanhazip.com. If IPv6 works with lte_6 up while IPv4 hangs, open lte > Edit > Advanced Settings and verify DHCP client creation is enabled so lte_4 comes up. If your carrier rejects dual-stack PDP contexts, switch PDP Type to IPv4 only, or install 464xlat on IPv6-only networks.

## 3. Wi-Fi configuration

With a custom image built using [templates/99-asu-defaults.sh](../templates/99-asu-defaults.sh), both Ver.A(T2) radios start automatically on first boot:

- radio0 on 2.4 GHz, IPQ4019 2x2: 20 MHz, Channel 1, 20 dBm
- radio1 on 5 GHz, IPQ4019 2x2: 80 MHz, Channel 36 non-DFS, 23 dBm

You can rename SSIDs, change channels, or update passwords in Network > Wireless at any time. The first-boot script only touches unmodified defaults where `ssid == 'OpenWrt'` and `disabled == '1'`, and never overwrites user settings.

### Multi-SSID and legacy client notes

- Hardware and firmware limit for ath10k-ct on QCA4019: up to 16 SSIDs per radio, reported as "vdevs: 16".
- Practical limit: keep it to 3 or 4 SSIDs per radio so 2.4 GHz management beacons do not waste airtime.
- For older 2.4 GHz devices that refuse to connect, use WPA2-PSK instead of WPA3/SAE and set 802.11w Management Frame Protection, PMF, to Disabled.

## 4. Recommended post-install improvements and backups

### A. Save a configuration backup

In LuCI, go to System > Backup / Flash Firmware > Generate archive and store the backup-*.tar.gz file safely alongside your mtd00 to mtd19 backup.

### B. 4-core performance tuning to fix the ~100 Mbps bottleneck

On stock OpenWrt defaults, LTE over 5 GHz Wi-Fi often plateaus around ~100 Mbps despite a strong 4CA signal and a 5000 Mbps USB 3 link. All high-rate IRQs, including xhci-hcd:usb1 and both ath10k_ahb radios, plus wwan0 RPS land on CPU0 while Software Flow Offloading is disabled.

ZTE2WRT custom builds for the MF289F already include this tuning by default. If you installed the standard image or already run OpenWrt, you can enable it in one step with ZTE2WRT without editing files by hand:

#### Option 1: Web UI

1. Connect to your OpenWrt router and start ZTE2WRT.
2. If you already set a root password in LuCI or changed the router IP from `192.168.1.1`, open Step 4 first and enter your router address and password there.
3. Open Step 5, Finish, and click Enable 4-core fix. If the button is locked from an earlier session in the same workspace, click Verify installation first.

#### Option 2: Terminal wizard

On Windows in PowerShell:

```powershell
.\zte2wrt-windows-amd64.exe wizard --from postinstall
```

On Linux and macOS:

```sh
./zte2wrt-* wizard --from postinstall
```

Add `--ssh-password 'YOUR_PASSWORD'` if you already set a root password, and `--ssh-host 192.168.x.1` if the router is not at `192.168.1.1`. For releases through v1.1.2, use your downloaded `mf289f-flasher-*` filename instead. Confirm the prompt to enable 4-core IRQ/RPS speed tuning.

Live test result on 4CA 70 MHz LTE at -106 dBm RSRP and +14.4 dB SINR over 5 GHz 80 MHz Wi-Fi:

- Before: ~100 Mbps down, with CPU0 saturated and CPU1 to CPU3 idle at 0 IRQs.
- After: up to 368.9 Mbps down with balanced load across all 4 cores: CPU0 at ~30%, CPU1 handling the USB 3 modem at ~56%, CPU2 at ~58%, and CPU3 handling 5 GHz Wi-Fi at ~60%.

<details>
<summary>Manual installation over SSH</summary>

1. Enable Software Flow Offloading and multi-CPU packet steering:
   ```sh
   uci set firewall.@defaults[0].flow_offloading='1'
   uci set firewall.@defaults[0].flow_offloading_hw='0'
   uci commit firewall && /etc/init.d/firewall reload

   uci set network.globals.packet_steering='2'
   uci commit network
   /etc/init.d/packet_steering reload
   ```
2. Spread IRQs and RPS across all 4 IPQ4019 cores:
   Copy [templates/mf289f-tune-irq.sh](../templates/mf289f-tune-irq.sh) to `/usr/sbin/mf289f-tune-irq.sh` with `chmod 755`, invoke it from `/etc/rc.local` before `exit 0` and from a net hotplug hook `/etc/hotplug.d/net/30-mf289f-tune-irq`, and list both paths in `/etc/sysupgrade.conf`:
   ```sh
   cat > /etc/hotplug.d/net/30-mf289f-tune-irq <<'EOF'
   #!/bin/sh
   [ "$ACTION" = "add" ] && case "$INTERFACE" in wwan0|phy1-ap*) /usr/sbin/mf289f-tune-irq.sh ;; esac
   EOF
   chmod 755 /etc/hotplug.d/net/30-mf289f-tune-irq
   /usr/sbin/mf289f-tune-irq.sh
   ```
3. Keep RPS masks after network or firewall reloads:
   OpenWrt can reset RPS masks after network and firewall changes. Run the [platform hook installer](../flasher/internal/tuning/install-packet-steering.sh) on the MF289F after installing the tuner so OpenWrt runs steering first and reapplies the tuner in mode 2 while preserving any existing custom hook. To undo the hook, remove only the copy marked `Managed by mf289f-flasher` and its entry in `/etc/sysupgrade.conf`.

</details>

### C. Automatic QMI LTE reconnect with Watchcat

OpenWrt's qmi.sh disables `--autoconnect` on Dual-Stack ipv4v6 sessions, and uqmi has no monitor daemon. When a carrier drops the PDP session, wwan0 stays up with stale IPs.

> [!IMPORTANT]
> Do not use Watchcat's built-in "Restart Interface" mode for QMI. It only toggles `ip link set wwan0 down/up`, which does not rebuild a dead QMI PDP session. Use Watchcat's "Run Script" mode, configured as `run_script`, instead so `ifdown lte && sleep 3 && ifup lte` runs cleanly without touching Wi-Fi or LAN.

1. Copy [templates/lte-reconnect.sh](../templates/lte-reconnect.sh) to `/usr/sbin/lte-reconnect.sh` with `chmod 755` and add it to `/etc/sysupgrade.conf`, or install it in Step 5 of ZTE2WRT via the Web UI or wizard.
2. Configure Watchcat under Services > Watchcat:
   - Rule 1 for IPv4: Mode = Run Script, Period = 2m, Ping Period = 30s, Ping Hosts = "1.1.1.1 9.9.9.9", Interface = wwan0, Address Family = IPv4, Script = `/usr/sbin/lte-reconnect.sh`.
   - Rule 2 for IPv6: Mode = Run Script, Period = 3m, Ping Period = 60s, Ping Hosts = "2606:4700:4700::1111 2620:fe::fe", Interface = wwan0, Address Family = IPv6, Script = `/usr/sbin/lte-reconnect.sh`. A 60-second cooldown lock inside the script prevents duplicate reconnects.
   - Rule 3 fallback: Mode = Ping Reboot, Period = 20m, Ping Period = 60s, Ping Hosts = "1.1.1.1 9.9.9.9", Force Delay = 30.

### D. Optional: custom DNS

OpenWrt forwards DNS queries to your carrier's DNS servers by default. To use a custom DNS provider, such as AdGuard DNS at 94.140.14.14, 94.140.15.15, 2a10:50c0::ad1:ff, and 2a10:50c0::ad2:ff:

- Set `peerdns='0'` and your `dns` list on `network.lte`.
- Set `noresolv='1'` and your `server` list on `dhcp.@dnsmasq[0]`, then run `/etc/init.d/dnsmasq restart`.

### E. Optional: SMS Web UI with luci-app-sms-tool-js

The sms-tool utility is already included in the package profile, for example `sms_tool -d /dev/ttyUSB1 recv`. For a LuCI SMS and USSD interface, install [4IceG/luci-app-sms-tool-js](https://github.com/4IceG/luci-app-sms-tool-js/releases) and select serial port `/dev/ttyUSB1`:

- **OpenWrt 25.12.x (apk):** install the latest `.apk` release from the releases page.
- **OpenWrt 24.10.x (opkg):** install the `.ipk` release [2.0.41](https://github.com/4IceG/luci-app-sms-tool-js/releases/tag/2.0.41-r20260705), since newer releases ship `.apk` packages for 25.12+.

### F. Future OpenWrt upgrades, backups, and recovery

- Use System > Attended Sysupgrade, or owut over SSH, to upgrade while keeping all packages.
- Keep your mtd00.bin to mtd19.bin backup safe. OpenWrt never writes to SPI-NOR partitions mtd0 to mtd7, 0:ART on mtd9, mac on mtd10, cfg-param on mtd12, or web on mtd16, so every factory bootloader, calibration, and web UI partition stays intact.
- There is no automated return-to-stock tool. The stock chkSvr entry point only exists on stock ZTE firmware, not on OpenWrt. If you ever want to go back to stock manually, your full 20-partition backup gives you the exact images needed to restore it. If a flash fails and the router stops booting, recovery requires a 3.3 V UART adapter via the [OpenWrt Wiki serial/TFTP guide](https://openwrt.org/toh/zte/mf289f), and at that point flashing OpenWrt directly is usually simpler than restoring stock firmware. If you run into an edge case, open a GitHub issue for support.
