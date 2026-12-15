# ZTE MF289F / MF286D: OpenWrt-Flasher ohne UART

**Der Flasher hat eigene Hardwareprofile für den MF289F und den MF286D. Für weitere ZTE-LTE-Router ist ein rein lesender Kompatibilitätsbericht verfügbar.**

[English version](README.md) · [Neueste Version herunterladen](https://github.com/synistr/zte-mf289f-openwrt/releases/latest) · [Installationsanleitung](guides/02-openwrt-installation.md) · [Problem melden](https://github.com/synistr/zte-mf289f-openwrt/issues)

Installiere OpenWrt auf dem Vodafone-DE-MF289F vollständig über die Netzwerkverbindung. Das Gehäuse bleibt geschlossen, und weder Löten, UART-Adapter, Admin-Passwort noch ein SSH-Server auf der Originalfirmware werden benötigt.

Schau in der [Kompatibilitätstabelle](#kompatibilität) nach deiner Hardwareversion und Originalfirmware. Ein Häkchen steht für eine erfolgreiche OpenWrt-Installation.

## Wähle deinen Weg

### OpenWrt auf einem unterstützten MF289F oder MF286D installieren

Wähle das Modell vom Typenschild des Routers. Vodafone DE B08 und Nordic B14 sind Referenzversionen. Die Wahl des Profils ist unabhängig von Mobilfunkanbieter und SIM-Karte.

[Lade den neuesten Flasher herunter](https://github.com/synistr/zte-mf289f-openwrt/releases/latest). Wähle das Modell in der Weboberfläche oder über die Option `--device` im Assistenten. Das MF286D-Profil bleibt experimentell. Ein Nutzer meldete bei Nordic B14 ein separates Modemproblem.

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
4. Füge das erzeugte Markdown in das [Formular für den Kompatibilitätsbericht][device-report] ein.

> [!IMPORTANT]
> Der Befehl `report` arbeitet ausschließlich lesend. Er schreibt niemals in den Flash und entfernt automatisch MAC-Adressen, IMEI, Zugangsdaten und rohe WLAN-Kalibrierungsdaten. Auch ein bisher ungetesteter Router liefert nützliche Informationen über Firmware und Partitionslayout.

## Kompatibilität

Den [Gerätebericht](#support-für-einen-weiteren-zte-router-ermöglichen) kannst du direkt mit der Originalfirmware erstellen. Dafür musst du nichts flashen.

| Modell und Variante | Status | Was wir wissen |
|---|---|---|
| **MF289F Vodafone DE B08, Ver.A(T2)** | ✅ **Am Gerät getestet** | Wir haben OpenWrt 24.10.8 mit den ursprünglichen Skripten installiert. Später lief auf demselben Router auch 25.12.6. |
| **MF286D** | ✅ **Nordic B14** ([Nutzerbericht #1](https://github.com/synistr/zte-mf289f-openwrt/issues/1#issuecomment-7711742005)) | Die Firmware anderer Anbieter kann abweichen. Schick uns bitte einen [Gerätebericht][device-report], damit wir bei Bedarf Unterstützung für deine Variante nachreichen können. |
| **MF289F Vodafone IT B01 und T-Mobile PL** | 🔍 **Firmware analysiert**<br>[Gerätebericht gesucht][device-report] | Beide Firmwareversionen verwenden denselben Zugriffsweg wie Vodafone DE B08. |
| **MF289F Ver.A(T1)** | 📋 **[Gerätebericht gesucht][device-report]** | Bei der Backup-Prüfung unterscheidet der Flasher [T1 und T2](guides/01-hardware-mtd-and-backup.md). Die vollständige Installation haben wir nur auf T2 getestet. |
| **Andere regionale MF289F-Versionen** | 📋 **[Gerätebericht gesucht][device-report]** | Wir vergleichen die Partitionstabelle mit der von Vodafone DE B08. |
| **MF289D, MF297D, MF287 Pro, MF286C, MF282+** | 📋 **[Gerätebericht gesucht][device-report]** | Für diese Modelle gibt es noch kein Installationsprofil. Ein rein lesender Gerätebericht hilft uns, Firmware und Partitionstabelle zu prüfen. |
| **MF287+, MF286R, MF286A und MF286** | ⚠️ **Nicht unterstützt** | Die geprüfte Firmware unterstützt die Versionsabfrage. Ihr fehlt aber die Funktion, mit der der Flasher die Installation startet. |

[device-report]: https://github.com/synistr/zte-mf289f-openwrt/issues/new?template=compatibility_report.yml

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
- Temporäre OpenWrt-Installation mit Sicherung des Originalkernels im RAM
- Dauerhafte OpenWrt-Installation
- Optionale Vier-Kern-IRQ- und RPS-Optimierung beim MF289F

## Vor dem Flashen

> [!CAUTION]
> Lass den Router während der Installation eingeschaltet. Falls er nicht mehr startet, kann die Wiederherstellung das Öffnen des Gehäuses und einen 3,3-V-UART-Adapter erfordern.

Wichtige Voraussetzungen:

- Unser Testgerät war ein **MF289F Ver.A(T2) mit Vodafone DE B08 `CR_VDFDEMF289FV1.0.0B08`**.
- In Schritt 1 wird Internetzugang benötigt, um die OpenWrt-Images herunterzuladen und vorzubereiten.
- Verwende nach Stage 1 Ethernet, sofern du für den MF289F kein [Image mit Setup-WLAN](scripts/prepare_initramfs_wifi_files.sh) vorbereitet hast.
- Der Flasher sichert und prüft alle 20 Partitionen vor dem ersten Schreibzugriff.
- Verwende für jeden einzelnen Router einen eigenen Sicherungsordner. Lassen sich vorhandene Dateien nicht anhand des Manifests prüfen, bewahre sie auf und wähle einen neuen Ordner. Die Modellbezeichnung allein identifiziert kein einzelnes Gerät.
- Das MF289F-Partitionslayout ist gegenüber dem MF286D invertiert. Der Flasher prüft die tatsächliche Partitionstabelle, bevor ein Schreibzugriff erlaubt wird.
- Scheitert die Größenänderung des Kernel-Volumes oder lässt sich der Schreibvorgang nicht bestätigen, versucht der Flasher in Stage 1 einen Rollback aus dem RAM und meldet das Ergebnis.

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
   Originalkernel im RAM sichern
   Temporäres Image schreiben und durch Zurücklesen prüfen
   Bis zu drei Schreibversuche

4. Dauerhaftes OpenWrt installieren
   Mit 192.168.1.1 verbinden
   WLAN und Modem prüfen
   Das vorbereitete sysupgrade-Image installieren

5. Einrichtung abschließen
   Root-Passwort setzen
   QMI-LTE konfigurieren
   Beim MF289F optional die Vier-Kern-Leistungsoptimierung aktivieren
   OpenWrt-Konfigurationsbackup speichern
```

Die [manuelle Installationsanleitung](guides/02-openwrt-installation.md) beschreibt den MF289F. Verwende für den MF286D das [zugehörige Flasher-Profil](flasher/README.md).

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

- Stage 1 bestätigt den Rollback mit Exit-Code 31 und der vollständigen Meldung `ROLLBACK_VERIFIED_OK`.
- Bleibt der Rollback unbestätigt (32), schlägt die Prüfung der Stock-Volumes fehl (33) oder scheitert die abschließende Synchronisierung (34), lass den Router eingeschaltet und folge vor einem Neustart den Hinweisen auf dem Bildschirm.
- Eine automatische Rückkehr von OpenWrt zur Originalfirmware ist derzeit nicht verfügbar.
- Bewahre das gesamte Backup privat auf. Es enthält gerätespezifische Kalibrierungsdaten, MAC-Adressen und Zugangsdaten.
- ART, MAC und Konfiguration liegen beim MF289F auf mtd9, mtd10 und mtd12, beim MF286D auf mtd1, mtd2 und mtd4.

Für die serielle Wiederherstellung gibt es die [OpenWrt-Anleitung für UART und TFTP](https://openwrt.org/toh/zte/mf289f).

## Dokumentation

- [Hardware, Partitionen und Backup](guides/01-hardware-mtd-and-backup.md)
- [OpenWrt-Installation](guides/02-openwrt-installation.md)
- [WLAN, LTE und Einrichtung nach der Installation](guides/03-wifi-lte-and-post-install.md)
- [Fallstricke und Erkenntnisse](guides/04-pitfalls-and-lessons-learned.md)
- [Flasher-Befehle und Entwicklung](flasher/README.md)

Bereitgestellt für Bildungszwecke und für Besitzer, die ihre eigene ZTE-Hardware warten oder migrieren.
