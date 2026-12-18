# ZTE2WRT – OpenWrt-Flasher für ZTE-Router

**Installiere OpenWrt über das lokale Netzwerk, ohne das Gehäuse zu öffnen, zu löten oder einen UART-Adapter anzuschließen.**

[English version](README.md) · [Neueste Version herunterladen](https://github.com/synistr/zte-openwrt-flasher/releases/latest) · [Kompatibilität](#kompatibilität) · [Erste Schritte](#herunterladen-und-starten) · [Problem melden](https://github.com/synistr/zte-openwrt-flasher/issues)

Mit ZTE2WRT wollen wir möglichst viele LTE-Router von ZTE unterstützen. Die ersten beiden Geräteprofile gibt es für den **MF289F** und den **MF286D**.

Beide Router haben dieselben 20 Flash-Partitionen, die Firmware nummeriert sie aber unterschiedlich. Das Geräteprofil ordnet die Partitionen zu und legt fest, welche OpenWrt-Images zum Modell passen. Die [fünf Installationsschritte](#ablauf-im-überblick) bleiben gleich.

## Kompatibilität

Ein Häkchen steht für eine erfolgreiche OpenWrt-Installation auf der jeweiligen Variante. Fehlt dein Modell oder deine Firmware, kannst du uns einen [Kompatibilitätsbericht schicken](#weitere-zte-modelle-unterstützen), ohne deinen Router zu flashen.

| Modell und Variante | Status | Was wir wissen |
|---|---|---|
| **MF289F Vodafone DE B08, Ver.A(T2)** | ✅ **Am Gerät getestet** | Wir haben OpenWrt 24.10.8 mit den ursprünglichen Skripten auf `CR_VDFDEMF289FV1.0.0B08` installiert. Später lief auf demselben Router auch 25.12.6. |
| **MF286D** | ✅ **Unterstützt**<br>[Bericht einreichen][device-report] | [Nutzerbericht #1 (Nordic B14)](https://github.com/synistr/zte-openwrt-flasher/issues/1#issuecomment-7711742005) bestätigt die erfolgreiche OpenWrt-Installation und nennt ein separates Modemproblem. |
| **MF289F Vodafone IT B01 und T-Mobile PL** | 🔍 **Firmware analysiert**<br>[Bericht einreichen][device-report] | Beide Firmwareversionen verwenden denselben Zugriffsweg wie Vodafone DE B08. |
| **MF289F Ver.A(T1)** | 📋 **[Bericht einreichen][device-report]** | Bei der Backup-Prüfung unterscheidet der Flasher [T1 und T2](guides/01-hardware-mtd-and-backup.md). Die vollständige Installation haben wir nur auf T2 getestet. |
| **Andere regionale MF289F-Versionen** | 📋 **[Bericht einreichen][device-report]** | Wir vergleichen die Partitionstabelle mit der von Vodafone DE B08. |
| **MF289D, MF297D, MF287 Pro, MF286C, MF282+** | 📋 **[Bericht einreichen][device-report]** | Für diese Modelle gibt es noch kein Installationsprofil. Ein rein lesender Gerätebericht hilft uns, Firmware und Partitionstabelle zu prüfen. |
| **MF287+, MF286R, MF286A und MF286** | ⚠️ **Nicht unterstützt** | Die geprüfte Firmware unterstützt die Versionsabfrage. Ihr fehlt jedoch die Methode, die der Flasher für den Root-Zugriff verwendet. |

[device-report]: https://github.com/synistr/zte-openwrt-flasher/issues/new?template=compatibility_report.yml

### Weitere ZTE-Modelle unterstützen

Die Partitionstabelle für das MF286D-Profil stammt aus dem [Bericht eines Nutzers](https://github.com/synistr/zte-openwrt-flasher/issues/1). Dein Bericht zeigt uns, was wir übernehmen können und wo sich dein Modell oder deine Firmware unterscheidet.

1. Lade den [neuesten Flasher](https://github.com/synistr/zte-openwrt-flasher/releases/latest) herunter. Bis einschließlich v1.1.2 ersetzt du in den Beispielen `zte2wrt` durch `mf289f-flasher`.
2. Verbinde dich über das Original-LAN oder -WLAN mit dem Router.
3. Erzeuge den rein lesenden Bericht:

   ```bash
   ./zte2wrt-* report
   ```

   Unter Windows:

   ```powershell
   .\zte2wrt-windows-amd64.exe report
   ```

   Falls der Router nicht unter `192.168.0.1` erreichbar ist, hänge `--router 192.168.x.1` an.

   Oder starte ZTE2WRT ohne Argumente. Findet die Router-Prüfung eine unbekannte Flash-Aufteilung oder keinen Root-Zugriff, bietet der Router-Schritt **Auf GitHub melden** mit bereits ausgefülltem Formular an. Den Bericht kannst du auch unter **Details › Erweiterte Optionen › Support-Bericht** erstellen. Router ohne Root-Zugriff brauchen die Web-UI, weil der Befehl `report` denselben Zugriff wie die Installation benötigt.
4. Füge das erzeugte Markdown in das [Formular für den Kompatibilitätsbericht][device-report] ein.

> [!IMPORTANT]
> Der Befehl `report` arbeitet ausschließlich lesend. Er schreibt niemals in den Flash und entfernt automatisch MAC-Adressen, IMEI, Zugangsdaten und rohe WLAN-Kalibrierungsdaten.

## Herunterladen und starten

Bis einschließlich v1.1.2 beginnen die Dateinamen mit `mf289f-flasher-`. Verwende in den folgenden Befehlen den Dateinamen deines Downloads.

Lade die passende Programmdatei und `SHA256SUMS` von der [neuesten Version](https://github.com/synistr/zte-openwrt-flasher/releases/latest) herunter. Du brauchst weder das Admin-Passwort der Originalfirmware noch einen SSH-Server auf dem Router.

Wähle in der Weboberfläche oder mit der Option `--device` im Assistenten das genaue Modell vom Typenschild deines Routers. Die Profilwahl ist unabhängig von Mobilfunkanbieter und SIM-Karte.

### Windows

Starte `zte2wrt-windows-amd64.exe` per Doppelklick oder öffne den Terminal-Wizard in PowerShell:

```powershell
.\zte2wrt-windows-amd64.exe wizard
```

### Linux und macOS

```bash
chmod +x zte2wrt-*
./zte2wrt-*          # Geführte Browser-Oberfläche
./zte2wrt-* wizard   # Geführter Terminal-Ablauf
```

<p align="center">
  <img src="assets/webui-de.png" alt="ZTE2WRT Web-UI" width="760">
</p>

### Was der Flasher übernimmt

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

Als Referenz dienen Vodafone DE B08 beim MF289F und Nordic B14 beim MF286D. Bei unbekannter Firmware warnt der Flasher. Erkennt er ein anderes Modell, bricht er die Installation ab.

- In Schritt 1 wird Internetzugang benötigt, um die OpenWrt-Images herunterzuladen und vorzubereiten.
- Verwende nach Stage 1 Ethernet, sofern du für den MF289F kein [Image mit Setup-WLAN](scripts/prepare_initramfs_wifi_files.sh) vorbereitet hast.
- Der Flasher sichert und prüft alle 20 Partitionen vor dem ersten Schreibzugriff.
- Verwende für jeden einzelnen Router einen eigenen Sicherungsordner. Lassen sich vorhandene Dateien nicht anhand des Manifests prüfen, bewahre sie auf und wähle einen neuen Ordner. Die Modellbezeichnung allein identifiziert kein einzelnes Gerät.
- Vor dem Schreiben prüft der Flasher, ob Partitionstabelle, UBI-Zuordnung, Sicherung und Images zum gewählten Profil passen. Die Partitionstabelle allein belegt keine Kompatibilität des Bootloaders.
- Scheitert die Größenänderung des Kernel-Volumes oder lässt sich der Schreibvorgang nicht bestätigen, versucht der Flasher in Stage 1 einen Rollback aus dem RAM und meldet das Ergebnis.

## Ablauf im Überblick

```text
1. Images vorbereiten
   Offizielles initramfs herunterladen und prüfen
   Standard- oder angepasstes sysupgrade-Image vorbereiten und prüfen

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

Die [Flasher-Dokumentation](flasher/README.md) beschreibt beide Profile. Die [manuelle Installationsanleitung](guides/02-openwrt-installation.md) verwendet die Images und Partitionsnummern des MF289F.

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
xattr -d com.apple.quarantine ./zte2wrt-*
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
  -o zte2wrt ./cmd/zte2wrt
```

Alle Befehle und Entwicklungsdetails stehen in der [Flasher-Dokumentation](flasher/README.md).

</details>

## Wiederherstellung

- Stage 1 bestätigt den Rollback mit Exit-Code 31 und der vollständigen Meldung `ROLLBACK_VERIFIED_OK`.
- Bleibt der Rollback unbestätigt (32), schlägt die Prüfung der Stock-Volumes fehl (33) oder scheitert die abschließende Synchronisierung (34), lass den Router eingeschaltet und folge vor einem Neustart den Hinweisen auf dem Bildschirm.
- Eine automatische Rückkehr von OpenWrt zur Originalfirmware ist derzeit nicht verfügbar.
- Bewahre das gesamte Backup privat auf. Es enthält gerätespezifische Kalibrierungsdaten, MAC-Adressen und Zugangsdaten.
- ART, MAC und Konfiguration liegen beim MF289F auf mtd9, mtd10 und mtd12, beim MF286D auf mtd1, mtd2 und mtd4.

Für die serielle Wiederherstellung gibt es die OpenWrt-Anleitungen für UART und TFTP zum [MF289F](https://openwrt.org/toh/zte/mf289f) und [MF286D](https://openwrt.org/toh/zte/mf286d).

## Dokumentation

- [Hardware, Partitionen und Backup](guides/01-hardware-mtd-and-backup.md)
- [Manuelle OpenWrt-Installation für den MF289F](guides/02-openwrt-installation.md)
- [WLAN, LTE und Einrichtung nach der Installation](guides/03-wifi-lte-and-post-install.md)
- [Fallstricke und Erkenntnisse](guides/04-pitfalls-and-lessons-learned.md)
- [Flasher-Befehle und Entwicklung](flasher/README.md)

Bereitgestellt für Bildungszwecke und für Besitzer, die ihre eigene ZTE-Hardware warten oder migrieren.
