# 01: Hardware Revision, MTD Partition Map, Backup & U-Boot Checks

## 1. Hardware platform and Ver.A(T1) vs. Ver.A(T2)

| Component | ZTE MF289F Ver.A(T2), Vodafone DE |
|---|---|
| SoC | Qualcomm IPQ4019, quad-core ARMv7, ipq40xx/generic, 256 MiB RAM |
| SPI-NOR flash | 2 MiB GD25Q16 for bootloaders and environment, mtd0 to mtd7 |
| SPI-NAND flash | 128 MiB Winbond W25N01GV, 128 KiB PEB, 126,976 B UBI LEB, 2 KiB page, mtd8 to mtd19 |
| Ethernet | 2x Gigabit Ethernet via QCA8072: Port 2 is WAN on eth0, Port 5 is LAN on eth1 |
| Internal modem | Qualcomm Snapdragon X24 Cat.20 on internal MiniPCIe-to-USB bus, USB ID 19d2:1432 |
| Wi-Fi on Ver.A(T1) | 2.4 GHz on IPQ4019 plus 5 GHz on discrete PCIe QCA9984, 4x4 MIMO |
| Wi-Fi on Ver.A(T2) | No QCA9984 PCIe chip; both 2.4 GHz with `bmi-board-id=20` and 5 GHz with `bmi-board-id=21` run on internal IPQ4019 radios, 2x2 MIMO |

### Native OpenWrt support for Ver.A(T2)

You do not need a custom board-2.bin or out-of-tree DTS patch for Ver.A(T2):

- Upstream qcom-ipq4019-mf289f.dts supports both Ver.A(T1) and Ver.A(T2) in the same official image: `&wifi0` reads ART+0x1000 with `bmi-board-id=20`, `&wifi1` reads ART+0x5000 with `bmi-board-id=21`, and `&pcie0` activates only if a QCA9984 is present.
- Upstream linux-firmware, specifically ath10k-board-qca4019 included since OpenWrt 24.10, already ships both board calibration entries:
  - `bus=ahb,bmi-chip-id=0,bmi-board-id=20,variant=zte,mf289f`
  - `bus=ahb,bmi-chip-id=0,bmi-board-id=21,variant=zte,mf289f`

## 2. Partition map and MF286D warning

> [!CAUTION]
> The Linux MTD numbering on the MF289F is inverted compared to the ZTE MF286D. On the MF286D, SPI-NAND is mtd0 to mtd11 with mtd9 as rootfs, and SPI-NOR is mtd12 to mtd19. On the MF289F, SPI-NOR is mtd0 to mtd7 and SPI-NAND is mtd8 to mtd19, so mtd9 holds 0:ART, the irreplaceable Wi-Fi calibration data, and mtd17 holds rootfs. Never copy MF286D MTD commands onto an MF289F. Always inspect `cat /proc/mtd` live first.

| Bus | MF289F MTD | /proc/mtd name | Offset | Size | Role and safety rule |
|---|---:|---|---:|---:|---|
| SPI-NOR | mtd0 | 0:SBL1 | 0x000000 | 256 KiB | Do not write, back up |
| SPI-NOR | mtd1 | 0:MIBIB | 0x040000 | 128 KiB | Do not write, back up |
| SPI-NOR | mtd2 | 0:QSEE | 0x060000 | 384 KiB | Do not write, back up |
| SPI-NOR | mtd3 | 0:CDT | 0x0c0000 | 64 KiB | Do not write, back up; identifies AP.DK04.1-C1 |
| SPI-NOR | mtd4 | 0:DDRPARAMS | 0x0d0000 | 64 KiB | Do not write, back up; all 0xff on stock DE B08 |
| SPI-NOR | mtd5 | 0:APPSBLENV | 0x0e0000 | 64 KiB | Do not write, back up; all 0xff on stock DE B08 |
| SPI-NOR | mtd6 | 0:APPSBL | 0x0f0000 | 768 KiB | Do not write, U-Boot 2012.07; mandatory backup |
| SPI-NOR | mtd7 | 0:reserved1 | 0x1b0000 | 320 KiB | Do not write, back up |
| SPI-NAND | mtd8 | fota-flag | 0x0000000 | 640 KiB | Back up |
| SPI-NAND | mtd9 | 0:ART, or ART on OpenWrt | 0x00a0000 | 512 KiB | Irreplaceable Wi-Fi calibration; do not write |
| SPI-NAND | mtd10 | mac | 0x0120000 | 512 KiB | Irreplaceable MAC addresses; do not write |
| SPI-NAND | mtd11 | reserved2 | 0x01a0000 | 768 KiB | Back up |
| SPI-NAND | mtd12 | cfg-param | 0x0260000 | 4 MiB | Irreplaceable stock NVRAM at /etc_rw/config, YAFFS2; do not write |
| SPI-NAND | mtd13 | log | 0x0660000 | 4 MiB | Stock logs at /etc_rw/log, YAFFS2 |
| SPI-NAND | mtd14 | oops | 0x0a60000 | 640 KiB | Crash logs |
| SPI-NAND | mtd15 | reserved3 | 0x0b00000 | 5 MiB | Reserved |
| SPI-NAND | mtd16 | web | 0x1000000 | 8 MiB | Stock web UI at /etc_ro/web, CramFS; required for stock rollback |
| SPI-NAND | mtd17 | rootfs | 0x1800000 | 29 MiB | OpenWrt target on ubi0; stock contains kernel and ubi_rootfs |
| SPI-NAND | mtd18 | data | 0x3500000 | 25 MiB | User data |
| SPI-NAND | mtd19 | fota | 0x4e00000 | 50 MiB | OTA staging at /etc_rw/fota, YAFFS2 |

On stock Linux 3.14.77, gluebi also exposes the two UBI volumes inside mtd17 dynamically as mtd20 for kernel and mtd21 for ubi_rootfs. Both are already contained inside mtd17. The [OpenWrt device tree](https://github.com/openwrt/openwrt/blob/v24.10.8/target/linux/ipq40xx/files-6.6/arch/arm/boot/dts/qcom/qcom-ipq4019-mf289f.dts#L184-L210) keeps the measured DE B08 label for mtd7 and changes the mtd9 label from `0:ART` to `ART`. Both offsets and sizes stay unchanged.

## 3. Full read-only backup of mtd0 to mtd19, 130 MiB

Before modifying any flash partition, dump all 20 partitions and verify every single file. [mf289f-flasher](../flasher/README.md) automates this in Step 2 through the Web UI, the guided CLI wizard, or `mf289f-flasher backup`: if TCP 3535 is closed in normal mode, it enables factory mode automatically via the unauthenticated stock web API (`CHANGE_MODE`), reads `cr_version` through read-only chkSvr opcode 0xe6 (warning on untested builds instead of blocking), opens temporary root access through opcode 0xd1, and streams all 20 partitions to the PC. If you prefer minimal standalone tooling instead of the Go binary, use [scripts/mf289f_root.py](../scripts/mf289f_root.py) below (an already open root shell also works).

### Dump commands

- SPI-NOR, mtd0 to mtd7:
  ```sh
  cat /dev/mtdblockN
  ```
- SPI-NAND, mtd8 to mtd19:
  ```sh
  nanddump -q --bb=padbad /dev/mtdN
  ```
  Always pass `-q` (so progress/ECC status on stderr does not mix into binary output or hashes) and `--bb=padbad` instead of the default "skipbad" so bad blocks are padded with 0xff and partition offsets stay intact.

### Binary-safe transfer and dual-read verification

1. Stream binary data using [scripts/mf289f_root.py](../scripts/mf289f_root.py) (`-o`), raw HTTP PUT via `curl -T-`, scp, or nc. Never use `curl -d@file`, which strips newlines and corrupts binary dumps.
2. After saving each file to your PC, compute the MD5 a second time directly on the router using `cat /dev/mtdblockN | md5sum` or `nanddump -q --bb=padbad /dev/mtdN | md5sum`, and confirm it matches your local file and exact byte size. Total size across mtd0 to mtd19 is 136,314,880 bytes, or 130 MiB.
3. Run `ubinfo -a` and inspect `bad_peb_count` on ubi0. Zero bad PEBs is ideal; if a used NAND chip reports a small nonzero count of factory or worn bad blocks, UBI handles them automatically as long as free LEBs are sufficient (Stage 1 and Stage 2 will emit a warning and still let you continue).

### Manual full backup with `scripts/mf289f_root.py`

On stock MF289F firmware (which has no SSH server; live-verified on Vodafone DE B08), you can run the entire 20-partition backup and dual-read MD5 verification from your PC using only [scripts/mf289f_root.py](../scripts/mf289f_root.py). Pass `--timeout 600` (the default is 60 seconds, which can be too short for 50 MiB mtd19):

```bash
# 1. Read-only MTD and UBI sanity check first (verify mtd9="0:ART", mtd10="mac", mtd17="rootfs")
./scripts/mf289f_root.py 'cat /proc/mtd; echo ---; ubinfo -a'

# 2. Dump all 20 partitions with dual-read MD5 verification (130 MiB total)
mkdir -p backup-mtd00-mtd19

for i in $(seq 0 19); do
  out=$(printf 'backup-mtd00-mtd19/mtd%02d.bin' "$i")
  if [ "$i" -le 7 ]; then
    cmd="cat /dev/mtdblock${i}"
  else
    cmd="nanddump -q --bb=padbad /dev/mtd${i}"
  fi
  echo "=== Dumping mtd${i} -> ${out} ==="
  ./scripts/mf289f_root.py --timeout 600 "$cmd" -o "$out"
  local_md5=$(md5sum "$out" | awk '{print $1}')
  remote_md5=$(./scripts/mf289f_root.py --timeout 600 "${cmd} | md5sum" | awk '{print $1}')
  if [ "$local_md5" != "$remote_md5" ]; then
    echo "MISMATCH on mtd${i}: local=${local_md5} remote=${remote_md5} (retry this partition if it is a mounted YAFFS2 partition like mtd12/mtd13/mtd19)" >&2
    exit 1
  fi
  echo "VERIFIED ${out}: md5=${local_md5}"
done

sha256sum backup-mtd00-mtd19/mtd*.bin > backup-mtd00-mtd19/SHA256SUMS
```

On macOS, replace `md5sum "$out" | awk '{print $1}'` with `md5 -q "$out"` and `sha256sum` with `shasum -a 256`. If your PC has multiple network interfaces or an active VPN, pass `--local-ip <your-192.168.0.x-ip>` to `mf289f_root.py`.

### Backup notes

- Running `nanddump -q --bb=padbad` without `-o` captures ECC-corrected data areas rather than raw NAND OOB bytes.
- On running stock firmware, mtd12, mtd13, and mtd19 are mounted YAFFS2 filesystems. Once booted into OpenWrt initramfs, you can optionally capture a quiescent second copy of those partitions or raw OOB dumps with `nanddump -o`.
- Keep mtd09.bin for 0:ART, mtd10.bin for mac, and mtd12.bin for cfg-param strictly private. They contain device-unique identifiers, MAC addresses, and stock credentials.

## 4. Offline U-Boot 2012.07 and stock boot-format verification

Before flashing anything, verify these four items offline from mtd06.bin and mtd17.bin, which `mf289f-flasher audit-backup` automates:

1. U-Boot build identity in mtd06.bin:
   Vodafone DE B08 runs:
   ```text
   U-Boot 2012.07 [Chaos Calmer 15.05.1,IPQ4019.ILQ.6.1.0.r2-00006-P-1] (Jun 17 2022 - 14:11:13)
   jenkins-Soft4_MF289F1_VDFDE_CPE-115
   ```
   Because mtd05, 0:APPSBLENV, is empty 0xff, U-Boot falls back to its compiled default environment:
   `bootcmd=bootipq`, `bootdelay=2`, `baudrate=115200`, `ipaddr=192.168.0.1`, `serverip=192.168.0.22`.

2. Stock kernel format in mtd17.bin:
   - When Qualcomm Secure Boot is enabled, DE B08 U-Boot's `do_boot_signedimg()` requires a 40-byte (0x28) MBN header ahead of the FIT image for `bootm 0x84000028` and panics if `scm_call(1, 19, ...)` fails.
   - The verified DE B08 stock kernel volume begins at offset 0x00 with raw FIT magic 0xd00dfeed. This establishes the expected boot format, not the SoC fuse or enforcement state by itself.
   - Confirm the same raw-FIT format on your own backup. If your unit has a different header, stop because the Stage 1 boot-format assumption does not match.

3. FIT hash restriction in U-Boot 2012.07:
   The `fit_image_check_hashes()` routine only supports crc32, sha1, and md5. Any FIT image containing a sha256 hash node fails with an unsupported-hash error and will not boot. Always verify every initramfs and sysupgrade kernel image offline using mf289f-flasher, [scripts/verify_initramfs.sh](../scripts/verify_initramfs.sh), or [scripts/verify_sysupgrade.py](../scripts/verify_sysupgrade.py).

4. ART calibration check in mtd09.bin:
   Confirm mtd09.bin is populated at precal@1000 and precal@5000, with ART+0x9000 filled with 0xff on Ver.A(T2).

Next step: [02-openwrt-installation.md](02-openwrt-installation.md).
