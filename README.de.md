# ZTE MF289F / MF286D: OpenWrt-Flasher ohne UART

**Der Flasher hat eigene Hardwareprofile für den MF289F und den MF286D. Für weitere ZTE-LTE-Router ist ein rein lesender Kompatibilitätsbericht verfügbar.**

[English version](README.md) · [Neueste Version herunterladen](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) · [Installationsanleitung](guides/02-openwrt-installation.md) · [Problem melden](https://github.com/synistr/zte-mf289f-openwrt/issues)

Installiere OpenWrt auf dem Vodafone-DE-MF289F vollständig über die Netzwerkverbindung. Das Gehäuse bleibt geschlossen, und weder Löten, UART-Adapter, Admin-Passwort noch ein SSH-Server auf der Originalfirmware werden benötigt.

Der vollständige Umstieg wurde auf dem **ZTE MF289F mit Vodafone DE B08, Ver.A(T2)** und OpenWrt 25.12.6 sowie 24.10.8 getestet.

**„Live geprüft“ kennzeichnet den vollständig durchgeführten Ende-zu-Ende-Hardwaretest. Die Firmware-Decompilierung bestätigt denselben `CHANGE_MODE`- → `chkSvr`- → `0xe6`/`0xd1`-Root-Weg in anderen MF289F-Länder-Firmwares und den untersuchten MF286D-Builds. Damit ist belegt, dass der Weg über mehrere ZTE-Modelle hinweg geteilt wird. Weitere ZTE-LTE-Router aus dieser Factory-Firmware-Familie sind mit hoher Wahrscheinlichkeit vom selben Root-Zugriffsweg betroffen. Der rein lesende Bericht ermittelt den genauen Handler und das Partitionslayout, die für vollständigen Support benötigt werden.**

## Wähle deinen Weg

### OpenWrt auf einem unterstützten MF289F oder MF286D installieren

Wähle das Modell vom Typenschild des Routers. Vodafone DE B08 und Nordic B14 sind Referenzversionen. Die Wahl des Profils ist unabhängig von Mobilfunkanbieter und SIM-Karte.

[Lade den neuesten Flasher herunter](https://github.com/synistr/zte-mf289f-openwrt/releases/latest). Wähle das Modell in der Weboberfläche oder über die Option `--device` im Assistenten. Das MF286D-Profil bleibt experimentell. Hinweise zum Modemproblem bei Nordic B14 findest du unter [Kompatibilität](#kompatibilität).

Bei unbekannter Firmware erscheint eine Warnung. Erkennt der Flasher ein anderes Modell, bricht er die Installation ab. Partitionstabelle, UBI-Zuordnung, Sicherung und Images müssen zum gewählten Gerät passen. Die Partitionstabelle allein belegt keine Kompatibilität des Bootloaders.

### Support für einen weiteren ZTE-Router ermöglichen

Du hast einen **MF289D, MF297D, MF287 Pro, MF286C, MF282+**, eine ungetestete MF286D- oder MF289F-Firmware oder einen anderen ZTE-LTE-Router?

Mit etwa einer Minute Aufwand kannst du helfen, weitere Modelle zu unterstützen:

1. Lade den [neuesten Flasher](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) herunter.
2. Verbinde dich über das Original-LAN oder -WLAN mit dem Router.
3. Erzeuge den rein lesenden Bericht:

   ```bash
   ./mf289f-flasher-* report
   ```

   Unter Windows:

   ```powershell
   .\mf289f-flasher-windows-amd64.exe report
   ```

   Alternativ öffnest du die Web-UI und wählst in Schritt 2 **Support-Bericht erstellen**. Falls der Router nicht unter `192.168.0.1` erreichbar ist, hänge `--router 192.168.x.1` an.
4. Füge das erzeugte Markdown in ein [neues Kompatibilitätsbericht-Issue](https://github.com/synistr/zte-mf289f-openwrt/issues/new?template=compatibility_report.yml) ein.

> [!IMPORTANT]
> Der Befehl `report` arbeitet ausschließlich lesend. Er schreibt niemals in den Flash und entfernt automatisch MAC-Adressen, IMEI, Zugangsdaten und rohe WLAN-Kalibrierungsdaten. Auch ein bisher ungetesteter Router liefert nützliche Informationen über Firmware und Partitionslayout.

## Kompatibilität

| Modell und Firmware | Support-Status | Nachweis |
|---|---|---|
| **MF289F Vodafone DE B08, Ver.A(T2)** | ✅ **Live geprüft** | Vollbackup, temporärer Start und dauerhafte OpenWrt-Installation wurden Ende zu Ende getestet. |
| **MF289F Vodafone IT B01 und T-Mobile PL** | ✅ **Exakter Root-Weg in der Firmware bestätigt** | Die Decompilierung bestätigt dieselbe Factory-Modus-Aktivierung, denselben `chkSvr`-Dienst, Versionsbefehl und `0xd1`-Root-Befehlshandler. Live-Installationsberichte sind gesucht. |
| **Andere MF289F-Länder-Builds und Ver.A(T1)** | ⚡ **Sehr wahrscheinlich kompatibel — Bericht gesucht** | Die analysierten Länder-Builds teilen den exakten Weg. Der Flasher erlaubt die Installation nach einer Warnung. Alle exakten Geräteprofil-, MTD-, UBI- und Stock-FIT-Prüfungen bleiben aktiv. |
| **MF286D Nordic B14** | ✅ **Erfolgreiche Installation gemeldet** ([#1](https://github.com/synistr/zte-mf289f-openwrt/issues/1#issuecomment-7711742005)) | Der Nutzer berichtete auch von einem Problem mit der Modemfirmware B14 unter OpenWrt. Die offiziellen OpenWrt-Images für 24.10.8 und 25.12.6 bestanden die Offline-Prüfungen. |
| **MF286D T-Mobile PL und andere regionale Versionen** | **Installation ungetestet** | Unabhängig vom Anbieter gilt dasselbe MF286D-Profil. Für jede Firmwareversion benötigen wir eigene Kompatibilitätsnachweise. Berichte sind willkommen. |
| **MF289D, MF297D, MF287 Pro, MF286C, MF282+** und weitere ZTE-Router | ⚡ **Sehr wahrscheinlich betroffen — Bericht gesucht** | Der Factory-Stack wird in dieser ZTE-Routerfamilie geteilt. Der rein lesende Bericht prüft den Handler der jeweiligen Firmware und ermittelt ihr Partitionslayout. |
| **MF287+, MF286R, MF286A und MF286** | ⚠️ **Aktueller Weg nicht unterstützt** | Factory-Modus und Versionsabfrage sind vorhanden, der benötigte `0xd1`-Befehlshandler fehlt jedoch. |

## Herunterladen und starten

Lade die passende Programmdatei und `SHA256SUMS` von der [neuesten Version](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) herunter.

### Windows

Starte `mf289f-flasher-windows-amd64.exe` per Doppelklick oder öffne den Terminal-Wizard in PowerShell:

```powershell
.\mf289f-flasher-windows-amd64.exe wizard
```

### Linux und macOS

```bash
chmod +x mf289f-flasher-*
./mf289f-flasher-*          # Geführte Browser-Oberfläche
./mf289f-flasher-* wizard   # Geführter Terminal-Ablauf
```

<p align="center">
  <img src="assets/webui-de.png" alt="mf289f-flasher Web-UI" width="760">
</p>

Der Flasher übernimmt:

- Erkennung der Originalfirmware und Aktivierung des Factory-Modus
- Temporären Root-Zugriff über den vorhandenen `chkSvr`-Dienst
- Sicherung und Prüfung aller 20 Flash-Partitionen
- Offline-Prüfungen für FIT, SquashFS und U-Boot
- Temporäre OpenWrt-Installation mit automatischem Rollback
- Dauerhafte OpenWrt-Installation
- Vier-Kern-IRQ- und RPS-Optimierung nach der Installation

## Vor dem Flashen

> [!CAUTION]
> Beim Flashen von Router-Firmware besteht immer das Risiko, dass das Gerät nicht mehr startet. Die manuelle Wiederherstellung erfordert das Öffnen des Routers und einen 3,3-V-UART-Adapter.

Wichtige Voraussetzungen:

- Das vollständig geprüfte Ziel ist **Vodafone DE B08 `CR_VDFDEMF289FV1.0.0B08` auf MF289F Ver.A(T2)**.
- In Schritt 1 wird Internetzugang benötigt, um die OpenWrt-Images herunterzuladen und vorzubereiten.
- Nach dem Start des temporären OpenWrt in Stage 1 ist eine Ethernet-Verbindung erforderlich.
- Der Flasher sichert und prüft alle 20 Partitionen vor dem ersten Schreibzugriff.
- Verwende für jeden einzelnen Router einen eigenen Sicherungsordner. Lassen sich vorhandene Dateien nicht anhand des Manifests prüfen, bewahre sie auf und wähle einen neuen Ordner. Die Modellbezeichnung allein identifiziert kein einzelnes Gerät.
- Das MF289F-Partitionslayout ist gegenüber dem MF286D invertiert. Der Flasher prüft die tatsächliche Partitionstabelle, bevor ein Schreibzugriff erlaubt wird.
- Schlägt die Prüfung in Stage 1 fehl, wird der ursprüngliche Stock-Kernel aus dem RAM wiederhergestellt und geprüft.

Computer ohne Ethernet können den optionalen [Setup-WLAN-initramfs-Workflow](scripts/prepare_initramfs_wifi_files.sh) verwenden.

## Ablauf im Überblick

```text
1. Images vorbereiten
   Offizielles initramfs herunterladen und prüfen
   Eigenes sysupgrade-Image bauen und prüfen

2. Prüfen und sichern
   Factory-Modus aktivieren
   Firmware und Partitionslayout erkennen
   Alle 20 Flash-Partitionen sichern und prüfen

3. Temporäres OpenWrt starten
   Nur das temporäre initramfs-Volume schreiben
   Dreimal prüfen
   Bei einem Fehler den Stock-Kernel automatisch wiederherstellen

4. Dauerhaftes OpenWrt installieren
   Per Ethernet mit 192.168.1.1 verbinden
   WLAN und X24-Modem prüfen
   Das vorbereitete sysupgrade-Image installieren

5. Einrichtung abschließen
   Root-Passwort setzen
   QMI-LTE konfigurieren
   Vier-Kern-Leistungsoptimierung aktivieren
   OpenWrt-Konfigurationsbackup speichern
```

Die [vollständige Installationsanleitung](guides/02-openwrt-installation.md) enthält detaillierte Schritte und manuelle Prüfungen.

## So funktioniert der Root-Zugriff auf der Originalfirmware

Der Flasher verwendet Funktionen, die bereits in der ZTE-Originalfirmware vorhanden sind.

1. Er aktiviert den Factory-Modus über die vorhandene `CHANGE_MODE`-Web-API.
2. Er liest die Firmware-Version über `chkSvr` auf TCP-Port 3535.
3. Er verwendet den vorhandenen `0xd1`-Befehlshandler, um ein temporäres Skript als Root zu laden und auszuführen.
4. Ein kurzlebiger HTTP-Listener gibt die Ausgabe zurück und wird anschließend geschlossen.
5. Auf der Originalfirmware wird nichts dauerhaft installiert.

Die Firmware-Decompilierung bestätigt diesen Weg in Vodafone IT B01, T-Mobile PL und den untersuchten MF286D-Builds. Der vollständige Ablauf wurde zusätzlich auf echter Vodafone-DE-B08-Hardware geprüft.

Technische Details stehen in der [Installationsanleitung](guides/02-openwrt-installation.md).

<details>
<summary><strong>Hinweise zum ersten Start</strong></summary>

### Windows

Prüfe `SHA256SUMS` und wähle bei einer SmartScreen-Meldung **Weitere Informationen → Trotzdem ausführen**.

Erlaube den Flasher in der Windows-Firewall im **Privaten Netzwerk**. Der Router muss den temporären Rückkanal auf dem Computer erreichen können.

### macOS

Prüfe `SHA256SUMS` und entferne anschließend das Quarantäne-Attribut der heruntergeladenen Datei:

```bash
xattr -d com.apple.quarantine ./mf289f-flasher-*
```

### Linux

Erlaube bei aktiver Firewall vorübergehend Rückverbindungen vom Router:

```bash
sudo ufw allow from 192.168.0.1
```

Entferne die Regel nach der Installation:

```bash
sudo ufw delete allow from 192.168.0.1
```

</details>

<details>
<summary><strong>Selbst bauen</strong></summary>

Go 1.26 oder neuer wird benötigt.

```bash
cd flasher
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o mf289f-flasher ./cmd/mf289f-flasher
```

Alle Befehle und Entwicklungsdetails stehen in der [Flasher-Dokumentation](flasher/README.md).

</details>

## Wiederherstellung

- Bei Stage-1-Exit-Code 31 wurde der Stock-Kernel erfolgreich wiederhergestellt und geprüft.
- Bei Stage-1-Exit-Code 32 **nicht neu starten und nicht vom Strom trennen**. Folge den Anweisungen auf dem Bildschirm, solange der Router noch läuft.
- Eine automatische Rückkehr von OpenWrt zur Originalfirmware ist derzeit nicht verfügbar.
- Bewahre das vollständige Backup aller 20 Partitionen sicher auf.
- Veröffentliche niemals `mtd09.bin`, `mtd10.bin` oder `mtd12.bin`. Sie enthalten gerätespezifische Kalibrierungs-, MAC- und Zugangsdaten.

Für die serielle Wiederherstellung gibt es die [OpenWrt-Anleitung für UART und TFTP](https://openwrt.org/toh/zte/mf289f).

## Dokumentation

- [Hardware, Partitionen und Backup](guides/01-hardware-mtd-and-backup.md)
- [OpenWrt-Installation](guides/02-openwrt-installation.md)
- [WLAN, LTE und Einrichtung nach der Installation](guides/03-wifi-lte-and-post-install.md)
- [Fallstricke und Erkenntnisse](guides/04-pitfalls-and-lessons-learned.md)
- [Flasher-Befehle und Entwicklung](flasher/README.md)

Bereitgestellt für Bildungszwecke und für Besitzer, die ihre eigene ZTE-Hardware warten oder migrieren.
