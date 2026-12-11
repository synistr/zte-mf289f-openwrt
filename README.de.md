# ZTE MF289F / MF286D / MF289D / MF297D: OpenWrt-Flasher & Anleitung ohne UART

English version & full technical guides: [README.md](README.md)

Software-Umstieg von der ZTE-Originalfirmware zu dauerhaftem OpenWrt — ohne UART-Adapter, ohne Löten und ohne Öffnen des Gehäuses. Live geprüft auf dem **ZTE MF289F** (Vodafone DE B08, Ver.A(T2)), mit einsatzbereiten Read-only-Geräteberichten für den **ZTE MF286D** und aktiver Erweiterung auf **MF289D**, **MF297D** sowie weitere ZTE-LTE-Router.

## Unterstützte Modelle & weitere ZTE-Router

| Modell / Firmware | Status | Hinweis |
|---|---|---|
| **ZTE MF289F** — Vodafone DE `CR_VDFDEMF289FV1.0.0B08` (Ver.A(T2)) | **Getestet** | Live Ende-zu-Ende geprüft mit OpenWrt 25.12.6 und 24.10.8. |
| **ZTE MF289F** — Ver.A(T1) & andere Länder-Builds (Vodafone IT, T-Mobile PL, Elisa, Three usw.) | **Flashen erlaubt (live ungetestet)** | Derselbe Factory-Modus- + `chkSvr`-Weg wurde offline in Vodafone IT B01 und T-Mobile PL bestätigt. Warnt statt hart zu blockieren; MTD-, UBI-, FIT- und Secure-Boot-Prüfungen bleiben aktiv. |
| **ZTE MF286D** — Three UK, Nordic, T-Mobile PL usw. | **Read-only-`report` bereit** | Derselbe Factory-Modus- + `chkSvr`-Weg wurde offline in Nordic B14 und T-Mobile PL bestätigt. Das Flashen wird vom MF289F-Partitionsschutz sicher geblockt, bis ein eigenes MF286D-Profil fertig ist. |
| **ZTE MF289D, MF297D, MF287 Pro, MF286C, MF282+** & weitere ZTE-LTE-Router | **Hilf beim Testen (`report`)** | Bisher ungeprüft — starte den Read-only-Befehl `report` unten, damit wir dein Layout prüfen und ggf. Support ergänzen können. |
| **ZTE MF287+, MF286R, MF286A, MF286** | **Offline geprüft (noch nicht unterstützt)** | Nutzen zwar Factory-Modus und `chkSvr` (`0xe6`), haben aber keinen Handler `0xd1`; bräuchten einen eigenen Weg. |

> [!TIP]
> **Du hast einen MF286D, einen ungetesteten MF289F-Build oder einen anderen ZTE-LTE-Router?**
> In unter einer Minute hilfst du ganz ohne Schreibzugriffe dabei, weitere Modelle zu unterstützen:
> 1. Lade die neueste Version von [GitHub Releases](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) und verbinde dich per LAN oder WLAN mit dem Router.
> 2. Starte `./mf289f-flasher-* report` (Windows: `.\mf289f-flasher-windows-amd64.exe report`), oder öffne die Web-UI und klicke in Schritt 2 auf **Support-Bericht erstellen**. Falls dein Router nicht unter `192.168.0.1` liegt, hänge `--router 192.168.x.1` an.
> 3. Füge den erzeugten Markdown-Bericht in ein neues [GitHub-Issue](https://github.com/synistr/zte-mf289f-openwrt/issues) ein.
>
> `report` arbeitet **rein lesend** und entfernt automatisch MAC-Adressen, IMEI, Zugangsdaten und rohe WLAN-Kalibrierungsdaten. Stößt eine Backup- oder Flash-Prüfung auf ein abweichendes Partitionslayout, stoppen die eingebauten Schutzprüfungen vor jedem Schreibvorgang und erzeugen denselben Bericht.

## Vor dem Flashen

> [!CAUTION]
> Das Flashen von Router-Firmware kann das Gerät unbrauchbar machen. Ohne einen 3,3-V-UART-Adapter kannst du es nach einem fehlgeschlagenen Flash nicht selbst wiederherstellen.
>
> Die MTD-Nummerierung des MF289F ist gegenüber dem MF286D invertiert (`mtd9` ist die WLAN-Kalibrierung `0:ART`, `mtd17` ist `rootfs`) — übertrage niemals manuelle MF286D-Befehle auf einen MF289F. Der Flasher prüft die Partitionstabelle automatisch, sichert vor jedem Schreibvorgang alle 20 Partitionen und rollt Stage 1 bei Prüffehlern automatisch zurück.

- **Internet nur für Schritt 1:** Lade das offizielle initramfs und baue dein sysupgrade-Image online; Schritt 2–4 brauchen nur noch eine direkte Verbindung zum Router.
- **Ethernet-Kabel für Schritt 4:** Wird nach Stage 1 am LAN-Port benötigt. Kein LAN-Anschluss am PC? Nutze den optionalen Setup-WLAN-Workflow in [prepare_initramfs_wifi_files.sh](scripts/prepare_initramfs_wifi_files.sh) und [build-wifi-initramfs.yml](.github/workflows/build-wifi-initramfs.yml).
- **OpenWrt-Version & Alternative:** Standard ist OpenWrt 25.12.6, als Alternative ist 24.10.8 wählbar. Fehlt die Factory-API oder ist eine serielle Wiederherstellung nötig, nutze die [OpenWrt-Wiki-Anleitung per 3,3-V-UART und TFTP](https://openwrt.org/toh/zte/mf289f).

## Schnellstart

`mf289f-flasher` ([flasher/README.md](flasher/README.md)) ist eine einzelne statische Go-Datei für Windows, macOS und Linux mit lokaler Browser-Oberfläche und Terminal-Wizard (Deutsch & Englisch). Sie übernimmt Factory-Modus, temporären Root-Zugriff, Offline-FIT-/SquashFS-Prüfungen, das 20-Partitionen-Backup samt Audit, Stage 1 und Stage 2 sowie den 4-Kern-Geschwindigkeits-Fix — ganz ohne Router-Passwort oder SSH-Server auf der Originalfirmware.

![mf289f-flasher Web-UI](assets/webui-de.png)

### Herunterladen (empfohlen)

Lade die fertige Datei samt `SHA256SUMS` von [GitHub Releases](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) (oder zeige [alle Releases](https://github.com/synistr/zte-mf289f-openwrt/releases)):

```bash
# macOS / Linux
chmod +x mf289f-flasher-*
./mf289f-flasher-*          # Geführte Browser-Oberfläche (Standard)
./mf289f-flasher-* wizard   # Geführter Terminal-Ablauf
./mf289f-flasher-* report   # Read-only-Gerätebericht für GitHub-Issues
```

Unter Windows einfach `mf289f-flasher-windows-amd64.exe` per Doppelklick starten, oder `.\mf289f-flasher-windows-amd64.exe wizard` bzw. `report` in PowerShell ausführen.

**Hinweise zum ersten Start** (live getestet unter Linux; Windows- und macOS-Builds entstehen per CI aus derselben Go-Codebasis):
- **Windows SmartScreen:** Zuerst `SHA256SUMS` prüfen, dann **Weitere Informationen** → **Trotzdem ausführen**.
- **Windows-Firewall:** Zugriff im **Privaten Netzwerk** erlauben, damit der temporäre HTTP-Rückkanal des Routers ankommt (Profil ggf. von Öffentlich auf Privat umstellen).
- **macOS Gatekeeper:** Nach Prüfung von `SHA256SUMS` ausführen: `xattr -d com.apple.quarantine ./mf289f-flasher-*`.
- **Linux-Firewall:** Während Schritt 2–3 Verkehr vom Router zulassen, z. B. `sudo ufw allow from 192.168.0.1` (danach wieder entfernen mit `sudo ufw delete allow from 192.168.0.1`).

### Selbst bauen oder eigene Skripte nutzen

Benötigt Go 1.26+:

```bash
cd flasher
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o mf289f-flasher ./cmd/mf289f-flasher
```

Alle CLI-Unterbefehle (`wizard`, `report`, `root`, `backup`, `stage1`, `stage2`, `verify-initramfs`, `verify-sysupgrade`, `audit-backup`) stehen in [flasher/README.md](flasher/README.md).

Lieber minimale, schnell prüfbare Skripte statt einer fertigen Datei? Vier Skripte (ca. 850 Zeilen insgesamt, Python-Standardbibliothek + POSIX `sh` + `u-boot-tools`) erledigen den gesamten Umstieg manuell: [verify_initramfs.sh](scripts/verify_initramfs.sh), [verify_sysupgrade.py](scripts/verify_sysupgrade.py), [mf289f_root.py](scripts/mf289f_root.py) und [router_stage1_initramfs.sh](scripts/router_stage1_initramfs.sh) — siehe [01-hardware-mtd-and-backup.md](guides/01-hardware-mtd-and-backup.md) und [02-openwrt-installation.md](guides/02-openwrt-installation.md).

## So funktioniert der Root-Zugriff auf der Originalfirmware

Sowohl `mf289f-flasher` als auch [mf289f_root.py](scripts/mf289f_root.py) erhalten temporären lokalen Root-Zugriff auf der ZTE-Originalfirmware — ohne Router-Passwort und ohne SSH-Server:

1. **Factory-Modus aktivieren (`CHANGE_MODE`):** `chkSvr` lauscht nur auf TCP 3535, solange der Factory-Modus (`fac_mode=1`) aktiv ist. Ist Port 3535 geschlossen, fragt das Tool über `/goform/goform_get_cmd_process` die Felder `wa_inner_version`, `cr_version` und `RD` ab, berechnet `AD = md5(md5(wa_inner_version + cr_version) + RD)` und sendet `goformId=CHANGE_MODE&change_mode=1&AD=<AD>` per POST an `/goform/goform_set_cmd_process`. Das führt `mode_change 1` aus und startet `chkSvr` im laufenden System ohne Neustart (live bestätigt auf MF289F DE B08 sowie offline auf MF289F IT B01 / T-Mobile PL und MF286D Nordic B14 / T-Mobile PL).
2. **Firmware-Version prüfen (`0xe6`):** Liest `cr_version` unauthentifiziert über TCP 3535 aus. Ungetestete Builds lösen eine Warnung statt eines harten Abbruchs aus; alle Hardware- und Secure-Boot-Prüfungen bleiben aktiv.
3. **Temporäres Skript ausführen (`0xd1`):** Opcode `0xd1` übergibt einen kurzen Parameter an einen Shell-Befehl, der ein temporäres Skript von einem kurzlebigen lokalen HTTP-Listener mit zufälligem Token auf dem PC lädt und im `chkSvr`-Root-Kontext (`uid=0`) ausführt. Ausgabe und Exit-Code kommen binärsicher mit MD5- und SHA-256-Prüfung zurück. Danach wird der Listener geschlossen; auf dem Router bleibt nichts installiert.

Da `CHANGE_MODE`, `mode_test`/`mode_change` und `chkSvr` Teil des gemeinsamen ZTE-Userlands sind, greift derselbe Weg über mehrere MF289F-Regionen, den MF286D und potenziell weitere ZTE-Router hinweg. Alle Protokolldetails stehen in [02-openwrt-installation.md](guides/02-openwrt-installation.md) und [stockroot.go](flasher/internal/stockroot/stockroot.go).

## Ablauf im Überblick

```text
1. Offline-Vorbereitung  initramfs-zImage.itb laden & prüfen; eigenes sysupgrade.bin bauen & prüfen
2. Root & Vollbackup     Factory-Modus aktivieren -> cr_version lesen -> mtd9=0:ART / mtd17=rootfs prüfen
                         Alle 20 Partitionen (130 MiB) sichern & rohes FIT-Magic 0xd00dfeed prüfen (Secure Boot AUS)
3. Stage 1 (temporär)    Nach Preflight & RAM-Backup nur ubi0_0 mit initramfs aktualisieren
                         3x MD5-Prüfung und automatischer Rollback bei Fehlern; stock ubi_rootfs bleibt unberührt
4. Stage 2 (dauerhaft)   Per LAN an 192.168.1.1: WLAN & X24-Modem prüfen -> ubirmvol ubi_rootfs -> sysupgrade -n
5. Abschluss             Root-Passwort setzen, QMI-LTE einrichten, 4-Kern-IRQ/RPS-Tuning aktivieren, Backup sichern
```

Nach dem Flash leuchten **Power** und **Network** dauerhaft, während die **WLAN**-LED im Leerlauf aus bleibt und erst bei Datenverkehr blinkt.

## Geprüfte Hardware (MF289F Ver.A(T2))

| Punkt | Geprüfter Stand |
|---|---|
| Hardware | ZTE MF289F Ver.A(T2), IPQ4019, 256 MiB RAM, 2 MiB SPI-NOR + 128 MiB SPI-NAND |
| WLAN & Modem | Dualband-2x2-IPQ4019 (`bmi-board-id` 20 / 21), Snapdragon X24 (`19d2:1432`, `/dev/cdc-wdm0`, `wwan0`) |
| Stock-Basis | Vodafone DE `CR_VDFDEMF289FV1.0.0B08`, Linux 3.14.77, U-Boot 2012.07 |
| OpenWrt-Releases | 25.12.6 (Standard) und 24.10.8 (Alternative) |
| Finales `mtd17`-UBI | `ubi0_0` kernel 3,2 MiB, `ubi0_1` rootfs 5,4 MiB, `ubi0_2` rootfs_data 16,4 MiB (ca. 12,6 MiB frei) |
| Geprüfte Funktionen | Dualband-WLAN ab erstem Start, QMI-Dual-Stack-LTE, LuCI HTTPS, SSH, `owut`, Watchcat, 4-Kern-IRQ/RPS (~100 → 369 Mbit/s) |

## Fehlerbehebung & Wiederherstellung

- **Prüfung oder Backup hängt / Timeout:** VPN trennen und den temporären HTTP-Rückkanal in der Firewall zulassen (Windows **Privates Netzwerk**; Linux `sudo ufw allow from 192.168.0.1`), oder `--local-ip <pc-ip>` explizit angeben.
- **`192.168.1.1` nach Stage 1 nicht erreichbar:** 60–90 Sekunden warten und prüfen, ob das Kabel im **LAN**-Port steckt (im Zweifel die andere Buchse testen).
- **Factory-Modus oder `chkSvr` nicht erreichbar:** Deine Firmware bietet `CHANGE_MODE` oder `0xd1` eventuell nicht an. Nutze stattdessen die [OpenWrt-Wiki-Anleitung per 3,3-V-UART und TFTP](https://openwrt.org/toh/zte/mf289f).
- **Stage 1 Exit-Code 31 (sicherer Auto-Rollback):** Der Original-Kernel wurde Byte-für-Byte aus dem RAM wiederhergestellt und geprüft; der Router ist sicher zurück auf Stock. Speicherstatus vor erneutem Versuch oder Neustart prüfen mit `./mf289f-flasher root 'ubinfo -a; dmesg | tail -n 40'`.
- **Stage 1 Exit-Code 32 (Rollback fehlgeschlagen):** **Nicht neu starten und nicht vom Strom trennen.** Folge den Anweisungen auf dem Bildschirm, um `/tmp/stock_kernel_backup.bin` im laufenden System per `./mf289f-flasher root` zurückzuspielen, oder teile `ubinfo -a`, `dmesg` und `/proc/mtd` in einem [GitHub-Issue](https://github.com/synistr/zte-mf289f-openwrt/issues), im [OpenWrt-Forum](https://forum.openwrt.org/) oder im [OpenWrt-Matrix/IRC-Chat](https://openwrt.org/contact).
- **Zurück auf Stock & Unbricking:** Einen automatischen Rückweg gibt es nicht (unter OpenWrt fehlt `chkSvr`), aber dein 20-Partitionen-Backup enthält Bootloader, Kalibrierung, MAC und Konfiguration unverändert. Ein Unbrick erfordert einen 3,3-V-UART-Adapter nach der [OpenWrt-Wiki-Anleitung](https://openwrt.org/toh/zte/mf289f).
- **Issue eröffnen:** Hänge deinen `report`-Bericht oder Log-Auszug an ein [GitHub-Issue](https://github.com/synistr/zte-mf289f-openwrt/issues) an. **Lade niemals `mtd09.bin`, `mtd10.bin` oder `mtd12.bin` hoch** (gerätespezifische Kalibrierung, MAC und Zugangsdaten).

## Übersicht aller Dateien

### Anleitungen

1. [01-hardware-mtd-and-backup.md](guides/01-hardware-mtd-and-backup.md) — Hardware-Revisionen, komplettes `mtd0`–`mtd19`-Layout, Read-only-Backup und U-Boot-/Secure-Boot-Prüfungen.
2. [02-openwrt-installation.md](guides/02-openwrt-installation.md) — Image-Prüfung, warum auf Linux 3.14.77 zwei Stufen nötig sind, und manueller Ablauf.
3. [03-wifi-lte-and-post-install.md](guides/03-wifi-lte-and-post-install.md) — Erstlogin, LEDs, QMI-Dual-Stack-LTE, WLAN, Watchcat-Reconnect, 4-Kern-Tuning und Backups.
4. [04-pitfalls-and-lessons-learned.md](guides/04-pitfalls-and-lessons-learned.md) — Ursachen und Schutzprüfungen für alle beim Test gefundenen Stolperfallen.

### Tools, Skripte & Vorlagen

| Pfad | Zweck |
|---|---|
| [flasher/](flasher/README.md) | Pure-Go-App `mf289f-flasher` (Web-UI, CLI-Wizard, `report`, Backup, Stage 1/2, Offline-Prüfer) |
| [scripts/mf289f_root.py](scripts/mf289f_root.py) | Eigenständiger binärsicherer Root-Befehlshelfer (Direkt-LAN oder SSH-Relay) |
| [scripts/router_stage1_initramfs.sh](scripts/router_stage1_initramfs.sh) | Stage-1-Skript für `ubi0_0` mit Preflight, RAM-Backup, 3x MD5 und Auto-Rollback |
| [scripts/verify_initramfs.sh](scripts/verify_initramfs.sh) / [verify_sysupgrade.py](scripts/verify_sysupgrade.py) | Offline-Prüfer für U-Boot-2012.07-FIT und SquashFS |
| [scripts/prepare_initramfs_wifi_files.sh](scripts/prepare_initramfs_wifi_files.sh) / [build-wifi-initramfs.yml](.github/workflows/build-wifi-initramfs.yml) | Optionaler Buildroot-Setup-WLAN-Workflow (für PCs ohne Ethernet) |
| [templates/](templates/) | Paketlisten (`25.12` / `24.10.8`), `99-asu-defaults.sh`, `mf289f-tune-irq.sh` (4-Kern-Tuning), `lte-reconnect.sh` |
| [.github/workflows/ci.yml](.github/workflows/ci.yml) / [release-flasher.yml](.github/workflows/release-flasher.yml) | CI-Tests und Cross-Platform-Release-Builds |
| [LICENSE](LICENSE) | MIT-Lizenz |

Bereitgestellt zu Lernzwecken und für Eigentümer, die ihre eigene ZTE-Hardware warten oder auf OpenWrt umstellen möchten.
