(() => {
  "use strict";

  const SESSION_TOKEN =
    document.querySelector('meta[name="session-token"]')?.getAttribute("content") || "";

  const CHECK_SVG =
    '<svg class="check-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.2 8.5 6.4 11.6 12.8 4.6"/></svg>';
  const CIRCLE_SVG =
    '<svg class="check-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><circle cx="8" cy="8" r="5"/></svg>';
  const CRUMB_SVG =
    '<svg class="crumb-svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3.5 10.5 8 6 12.5"/></svg>';
  const CHEVRON_SVG =
    '<svg class="details-chevron" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3.5 10.5 8 6 12.5"/></svg>';

  const I18N = {
    de: {
      "app.title": "ZTE2WRT – OpenWrt-Flasher für ZTE-Router",
      "app.subtitle": "Wähle das Router-Modell unabhängig vom Mobilfunkanbieter.",
      "conn.connecting": "Starte…",
      "conn.connected": "App bereit",
      "conn.disconnected": "App getrennt…",

      "critical.title": "Wichtig: Rücksicherung fehlgeschlagen, Router jetzt nicht neu starten!",
      "critical.body":
        "Lass den Router unbedingt <strong>eingeschaltet</strong> und trenne nicht den Strom. Das Original-Kernel-Backup liegt noch im Arbeitsspeicher unter <code>/tmp/stock_kernel_backup.bin</code> und geht bei einem Neustart verloren. Stelle es sofort über ein Terminal auf diesem PC wieder her (oder führe den inneren Befehl direkt in deiner offenen Root-Shell aus):",
      "critical.verify":
        'Die ursprüngliche LEB-Zahl, Backup-MD5, <code>upd_marker=0</code>, <code>corrupted=0</code> und der unveränderte <code>ubi_rootfs</code>-Zustand müssen bestätigt sein. Schlägt die manuelle Rücksicherung fehl, lass den Router eingeschaltet, sichere das Log und hol dir Hilfe über ein <a href="https://github.com/synistr/zte-openwrt-flasher/issues" target="_blank" rel="noopener">GitHub-Issue</a> oder das <a href="https://forum.openwrt.org/" target="_blank" rel="noopener">OpenWrt-Forum</a>.',
      "critical.missingAllocation":
        "Die ursprüngliche Kernel-LEB-Zahl fehlt im gespeicherten Ergebnis. Schreibe das Backup nicht blind. Ermittle zuerst <code>kernel(&lt;N&gt; LEBs)</code> aus der <code>PREFLIGHT_OK</code>-Zeile im vollständigen Log.",
      "critical.confirm": "Ich habe Kernel-LEBs, Originaldaten und den vollständigen UBI-Zustand wiederhergestellt und geprüft.",
      "critical.ubiTitle": "Kritischer UBI-Zustand, Router jetzt nicht neu starten!",
      "critical.ubiBody":
        "Lass den Router <strong>eingeschaltet</strong>. Der Zustand nach dem Schreibversuch ist ungeklärt. Schreibe den Stock-Kernel nicht blind zurück. Sichere zuerst Router-Ausgabe, <code>ubinfo -a</code> und <code>dmesg</code>.",
      "critical.ubiVerify":
        "Prüfe und behebe den UBI-Zustand bei laufendem Router. Starte erst nach einer eindeutigen Diagnose neu. Wenn du unsicher bist, lass den Router eingeschaltet und hole dir mit dem vollständigen Log Hilfe.",
      "critical.ubiConfirm": "Ich habe den kritischen UBI-Zustand geprüft und behoben.",
      "critical.btn": "Sperre aufheben",

      "busy.working": "Arbeite…",
      "busy.cancel": "Abbrechen",
      "busy.cancelTip": "Aktive Aufgabe abbrechen",
      "busy.noCancelTip": "Kritischer Flash-Vorgang darf nicht abgebrochen werden",

      "step.1.title": "Images",
      "step.2.title": "Vollbackup",
      "step.3.title": "Zwischensystem",
      "step.4.title": "Installation",
      "step.5.title": "Abschluss",

      "status.open": "Offen",
      "status.missing": "Fehlt",
      "status.done": "Fertig",
      "status.verified": "Geprüft",
      "status.ready": "Bereit",
      "status.running": "Läuft",
      "status.connected": "Verbunden",
      "status.connectedUntested": "Verbunden (ungetestet)",
      "status.oneOfTwo": "1 von 2 bereit",
      "status.backupDone": "20 von 20 fertig",
      "status.backupVerified": "20 von 20 geprüft",
      "status.backupCount": "{n} von 20",
      "status.backupSavedCount": "{n} von 20 gesichert",
      "status.rollbackFailed": "Rücksicherung fehlgeschlagen",
      "status.criticalHold": "Kritischer UBI-Zustand",
      "status.rolledBack": "Zurückgesetzt (Stock OK)",
      "status.preflightOK": "Prüfung OK",
      "status.preflightBadgeOK": "Sicherheitsprüfung OK",
      "status.readyToCheck": "Bereit zum Prüfen",
      "status.modelMismatch": "Erkanntes Modell {model} stimmt nicht mit der Auswahl überein.",
      "status.needImagesAndBackup": "Erst Images & Backup",
      "status.needBackup": "Erst Vollbackup",
      "status.needImages": "Erst Images prüfen",
      "status.afterReboot": "Nach Neustart",
      "status.afterInstall": "Nach Installation",
      "status.stage1Done": "Aufgespielt & geprüft",
      "status.stage2Started": "Installation gestartet",
      "status.bootVerified": "Permanentes OpenWrt geprüft",
      "rep.bootReview": "Permanentes OpenWrt antwortet. Bitte das Ergebnis in Schritt 5 prüfen.",
      "rep.bootVerified": "Permanentes OpenWrt läuft. Modell und Version stimmen mit der Auswahl überein.",
      "status.allHealthy": "Alles gesund",
      "status.unconfirmed": "Status unbestätigt",
      "rep.cleanupUnconfirmed": "Entfernen des Stock-Volumes unbestätigt. Strom angeschlossen lassen und die UBI-Volumes erneut prüfen.",
      "status.withWarnings": "Mit Hinweisen geprüft",
      "rep.unconfirmed": "Installationsstatus unbestätigt. Strom angeschlossen lassen und den Router vor einem erneuten Versuch prüfen.",
      "status.pending": "Ersteinrichtung läuft",
      "status.checkNeeded": "Bitte prüfen",

      "common.moreDetails": "Weitere Details",
      "common.pickFile": "Datei vom PC auswählen",
      "common.browseFile": "Auswählen",
      "common.noFileChosen": "Keine Datei ausgewählt",
      "common.upload": "Hochladen",
      "common.enterPath": "Oder Pfad direkt eingeben",
      "common.verify": "Prüfen",
      "common.workspace": "Arbeitsordner:",
      "common.tabSSHAdvanced": "Erweitert: SSH",
      "common.tabShellAdvanced": "Erweitert: Root-Shell",
      "common.routerIP": "IP-Adresse des Routers",
      "common.localIP": "IP-Adresse dieses PCs, leer für Automatik",
      "common.autoDetect": "Wird automatisch erkannt",
      "common.detect": "Erkennen",
      "common.runInShell": "Diesen Befehl in der Root-Shell des Routers ausführen:",
      "common.copy": "Kopieren",
      "common.stop": "Stoppen",
      "common.routerHost": "Router-Adresse",
      "common.port": "Port",
      "common.sshPort": "SSH-Port",
      "common.user": "Benutzer",
      "common.pass": "Passwort",
      "common.passOptional": "Passwort, falls gesetzt",
      "common.yes": "Ja",
      "common.no": "Nein",
      "common.none": "Keine",
      "common.unknown": "unbekannt",

      "nav.back": "Zurück",
      "nav.toStep2": "Weiter zu Schritt 2",
      "nav.toStep3": "Weiter zu Schritt 3",
      "nav.toStep4": "Weiter zu Schritt 4",
      "nav.toStep5": "Weiter zu Schritt 5",

      "s1.alert":
        "Jede Firmware-Datei wird vor dem Aufspielen automatisch geprüft, damit nur zum gewählten ZTE MF289F oder MF286D passende OpenWrt-Images verwendet werden.",
      "s1.alert.detail1":
        "U-Boot 2012.07: prüft FIT-Magic <code>0xd00dfeed</code>, <code>config@ap.dk04.1-c1</code>, Load/Entry <code>0x80208000</code>, nur <code>crc32</code>, <code>sha1</code> oder <code>md5</code> ohne <code>sha256</code> und lehnt externe <code>ramdisk-1</code>-Overlays ab.",
      "s1.alert.detail2":
        "Strikte MTD-Prüfung: alle 20 statischen Namen, Größen und Löschblockgrößen müssen exakt zum gewählten Modell passen. MF289F nutzt ART/rootfs auf <code>mtd9/mtd17</code>, MF286D auf <code>mtd1/mtd9</code>.",
      "s1.alert.detail3":
        "Speicherreserve: das dauerhafte Image muss mindestens 10 MiB freien Platz in der 29-MiB-rootfs-Partition lassen.",
      "s1.device.label": "Router-Modell:",
      "s1.mf286dModemNote":
        'Hinweis zum MF286D-Modem: ZTE2WRT lässt die interne Modemfirmware unverändert. Mit Nordic B14 ist unter OpenWrt ein QMI-Problem bekannt; empfohlen wird Nordic B12. Siehe <a href="https://openwrt.org/toh/zte/mf286d#internal_modem" target="_blank" rel="noopener">OpenWrt-Wiki</a>.',
      "s1.version.label": "OpenWrt-Version:",
      "s1.version.hint": "Empfohlen ist das aktuelle Release oder 24.10.8.",

      "s1a.title": "1A) Erstes Image: Zwischensystem",
      "s1a.desc":
        "Wird zuerst kurz gestartet, damit der Router danach sauber auf das fertige OpenWrt umgestellt werden kann.",
      "s1a.downloadBtn": "Offizielles Zwischensystem laden",
      "s1a.divider": "oder eigene Datei verwenden",
      "s1a.pathPlaceholder": "/pfad/zu/openwrt-...-initramfs-zImage.itb",
      "s1a.details":
        "Lädt das unveränderte offizielle <code>initramfs-zImage.itb</code> von <code>downloads.openwrt.org</code>, prüft die Prüfsumme gegen <code>sha256sums</code> und verifiziert die FIT-Struktur offline.",

      "s1b.title": "1B) Zweites Image: Dauerhaftes OpenWrt",
      "s1b.desc":
        "Das fertige System für den Alltag mit Web-Oberfläche, LTE-Unterstützung, eigenem WLAN und vollem 4-Kern-Tempo.",
      "s1b.tab.asu": "Eigene WLAN-Daten",
      "s1b.tab.local": "Eigene Datei",
      "s1b.tab.stock": "Standard-Image",
      "s1b.hostname": "Router-Name",
      "s1b.country": "Land",
      "s1b.ssid2g": "WLAN-Name 2,4 GHz",
      "s1b.ssid5g": "WLAN-Name 5 GHz",
      "s1b.password": "WLAN-Passwort, mindestens 8 Zeichen",
      "s1b.passwordPlaceholder": "Eigenes sicheres Passwort eingeben",
      "s1b.multicore":
        "Volle Geschwindigkeit auf allen 4 Kernen direkt aktivieren. Ohne diese Einstellung bremst ein einzelner Prozessorkern LTE und WLAN oft bei etwa 100 Mbit/s aus.",
      "s1b.buildBtn": "Fertiges Image erstellen & prüfen",
      "s1b.renderBtn": "Skript & Paketliste anzeigen",
      "s1b.pathPlaceholder": "/pfad/zu/openwrt-...-squashfs-sysupgrade.bin",
      "s1b.stockDesc":
        "Lädt das unveränderte Standard-Image von OpenWrt. Darin fehlen zunächst LTE-Protokolle, voraktiviertes WLAN und der 4-Kern-Geschwindigkeits-Fix. Du kannst den 4-Kern-Fix später in Schritt 5 mit einem Klick nachrüsten.",
      "s1b.stockBtn": "Standard-Image laden",
      "s1b.details":
        "Erstellt über den offiziellen OpenWrt-Build-Server ein <code>squashfs-sysupgrade.bin</code>: Zusatzpakete werden im additiven Modus angefordert; die vollständige, prüfsummenverifizierte Profil-Paketliste wird anschließend im Ergebnis verlangt. Danach werden Geräteidentität, installierte Pakete und kritische Dateien, FIT-Hashes und rootfs-Reserve geprüft.",
      "s1b.renderOpen": "Öffne",
      "s1b.renderPackages": "1. Pakete:",
      "s1b.renderPackagesAppend": "1. Zusatzpakete (WICHTIG: vorausgefüllte Standardpakete im Firmware Selector stehen lassen und diese Liste nur anhängen!):",
      "s1b.renderPackagesReplace": "1. Komplette Paketliste (im Firmware Selector einfügen):",
      "s1b.renderScript": "2. First-Boot-Skript:",

      "s2.alert":
        "Es wird sehr empfohlen, vor jeder Änderung zuerst das komplette Backup zu erstellen. Dabei werden alle 20 Speicherbereiche des Routers von mtd00 bis mtd19 mit insgesamt 130 MiB auf diesem PC gesichert. Bootloader, WLAN-Kalibrierung und Werkseinstellungen bleiben während der gesamten Installation unangetastet.",
      "s2.title": "2) Vollbackup sichern: 20 Dateien von mtd00 bis mtd19",
      "s2.desc":
        "Jede einzelne Datei wird automatisch doppelt geprüft. Nach dem Kopieren kontrolliert das Tool Bootloader und WLAN-Kalibrierung offline.",
      "s2.dirLabel": "Speicherordner auf diesem PC",
      "s2.tabAuto": "Automatisch",
      "s2.tabExisting": "Vorhandenes Backup prüfen",
      "s2.autoNote":
        "Verbinde diesen PC mit dem WLAN oder LAN des Routers. Das Tool prüft die Originalfirmware und den Root-Zugriff und erstellt danach das komplette Backup ohne manuelle Befehle.",
      "s2.probeBtn": "Router und Root-Zugriff prüfen",
      "s2.autoStart": "Backup automatisch erstellen",
      "s2.supportBtn": "Support-Bericht erstellen",
      "s2.autoDetails":
        "Falls TCP 3535 im Normalmodus (<code>fac_mode=0</code>) noch geschlossen ist, aktiviert das Tool zuerst den Factory-Modus über die Stock-Web-API. Danach liest <code>chkSvr</code> die Firmwarekennung und führt den temporären Backup-Befehl als root aus. Ausgaben laufen über einen HTTP-Rückkanal mit zufälligem Token; exakte MTD-, UBI- und Stock-FIT-Prüfungen bleiben aktiv und es wird kein dauerhafter Dienst installiert.",
      "s2.relayNote":
        "Nur falls du bereits eine Root-Shell auf dem Router geöffnet hast: Starte den Backup-Empfänger und führe den angezeigten Befehl dort aus. Alle 20 Dateien werden automatisch auf diesen PC übertragen und geprüft.",
      "s2.relayStart": "Backup-Empfänger starten",
      "s2.relayStop": "Empfänger stoppen",
      "s2.sshNote":
        "Die Original-Software hat keinen SSH-Server. Diesen Tab brauchst du nur, wenn du selbst einen SSH-Server auf dem Router gestartet hast oder bereits OpenWrt läuft.",
      "s2.sshStart": "Backup per SSH starten",
      "s2.existingDesc":
        "Du hast bereits alle 20 Sicherungsdateien von mtd00.bin bis mtd19.bin auf diesem PC? Gib oben den Ordner an und lass sie hier komplett prüfen.",
      "s2.existingBtn": "Vorhandenes Backup prüfen",
      "s2.details":
        "SPI-NOR <code>mtd00</code> bis <code>mtd07</code> werden per <code>cat /dev/mtdblockN</code> gelesen, SPI-NAND <code>mtd08</code> bis <code>mtd19</code> per <code>nanddump -q --bb=padbad /dev/mtdN</code> und binärsicher via <code>curl -T-</code> gestreamt. Jede Datei wird gegen eine unabhängige On-Device-MD5 verifiziert, in <code>manifest.json</code> und <code>SHA256SUMS</code> protokolliert und offline auf U-Boot 2012.07, <code>0:ART</code> und UBI/FIT geprüft.",
      "s2.gridTitle": "Fortschritt der 20 Dateien: mtd00 bis mtd19",

      "s3.title": "3) Zwischensystem auf den Router laden",
      "s3.desc":
        "Hier wird nur der Start-Bereich des Routers gegen das OpenWrt-Zwischensystem getauscht. Vorher prüft das Tool alles im Nur-Lesen-Modus und sichert den Original-Startbereich im Arbeitsspeicher. Der Router startet nicht von selbst neu.",
      "s3.prereqImages": "Beide Images geprüft",
      "s3.prereqBackup": "Vollbackup fertig",
      "s3.prereqPreflight": "Sicherheitsprüfung bestanden",
      "s3.tabAuto": "Automatisch",
      "s3.autoNote":
        "Das Tool verbindet sich selbst mit der Originalfirmware. Zuerst läuft die Sicherheitsprüfung ohne Änderungen. Erst wenn sie bestanden ist, kannst du das Zwischensystem aufspielen.",
      "s3.autoPreflightBtn": "Sicherheitsprüfung starten",
      "s3.relayNote":
        "Nur falls du bereits eine Root-Shell geöffnet hast: Starte Schritt A und führe den angezeigten Befehl dort aus. Das Ergebnis erscheint automatisch hier. Erst danach folgt Schritt B.",
      "s3.stepA.title": "Schritt A: Sicherheitsprüfung ohne Änderungen",
      "s3.stepA.desc":
        "Kontrolliert nur lesend, ob Modell, Speicheraufteilung, freier Platz und Original-System passen. Hier wird noch nichts geschrieben.",
      "s3.stepA.btn": "Sicherheitsprüfung vorbereiten",
      "s3.stepB.title": "Schritt B: Zwischensystem aufspielen",
      "s3.stepB.desc":
        "Sichert den Originalkernel im RAM. Der Flasher hat bis zu drei Schreibversuche und prüft das Ergebnis durch Zurücklesen. Scheitert die Größenänderung oder bleibt die Prüfung erfolglos, versucht er einen Rollback und meldet das Ergebnis.",
      "s3.stepB.confirm": "Backup und Sicherheitsprüfung passen, ich möchte jetzt weitermachen.",
      "s3.stepB.btn": "OK, Zwischensystem aufspielen",
      "s3.relayPreflightTitle": "Vorabprüfung in der Root-Shell des Routers ausführen:",
      "s3.relayExecuteTitle": "Stage-1-Befehl in der Root-Shell des Routers ausführen:",
      "s3.sshNote":
        "Die Original-Software hat keinen SSH-Server. Diesen Tab brauchst du nur, wenn du selbst einen SSH-Server auf dem Router gestartet hast.",
      "s3.sshPreflightBtn": "Schritt A: Sicherheitsprüfung per SSH",
      "s3.sshExecuteBtn": "OK, Zwischensystem per SSH aufspielen",
      "s3.details":
        "Führt das eingebettete <code>router_stage1_initramfs.sh</code> aus. Es prüft das vollständige MTD-Profil, die rootfs-Anbindung von <code>ubi0</code>, freie LEBs, <code>bad_peb_count</code> und die rohe Stock-FIT-Magic <code>0xd00dfeed</code>. Beschrieben wird nur <code>ubi0_0</code> nach RAM-Backup in <code>/tmp/stock_kernel_backup.bin</code> mit 3× MD5-Read-Back und 3× verifiziertem Auto-Rollback. Das Stock-Rootfs <code>ubi0_1</code> bleibt unberührt.",
      "s3.reboot.title": "Das Zwischensystem ist erfolgreich geprüft. Starte den Router jetzt neu:",
      "s3.reboot.desc":
        "Der Neustart kann einige Minuten dauern. Danach leuchten Power und Network dauerhaft, während die WLAN-Lampe aus bleibt. Das ist normal. Verbinde deinen PC jetzt per LAN-Kabel mit dem Router und geh weiter zu Schritt 4.",
      "s3.reboot.autoBtn": "Router jetzt neu starten",
      "s3.reboot.sshBtn": "Erweitert: Neustart über SSH",
      "s3.reboot.manual": "Alternativ kannst du in einer bereits geöffneten Root-Shell selbst neu starten:",
      "s3.rebootConfirm": "Jetzt wirklich 'sync && reboot' über Stock-SSH auslösen?",
      "s3.autoRebootConfirm": "Router jetzt wirklich neu starten? Danach geht es mit Schritt 4 über ein LAN-Kabel weiter.",

      "s4.alert":
        "Verbinde deinen PC jetzt per Ethernet-Kabel am LAN-Anschluss. Im Zwischensystem ist der Router nur über den LAN-Anschluss unter <code>192.168.1.1</code> erreichbar. Falls keine Verbindung zustande kommt, stecke das Kabel hinten am Router einfach in die andere Netzwerkbuchse.",
      "s4.title": "4) OpenWrt dauerhaft installieren",
      "s4.desc":
        "Zuerst prüft das Tool kurz, ob der Router sauber im Zwischensystem läuft und WLAN sowie LTE-Modem erkannt werden. Danach wird dein fertiges OpenWrt fest installiert.",
      "s4.passLabel": "Passwort, anfangs leer lassen",
      "s4.passPlaceholder": "Leer lassen",
      "s4.stepA.title": "Schritt A: Router im Zwischensystem prüfen",
      "s4.stepA.desc":
        "Prüft Verbindung, Hardware, WLAN-Chips und Mobilfunk-Modem, ohne etwas zu verändern.",
      "s4.stepA.btn": "Verbinden & prüfen",
      "s4.stepB.title": "Schritt B: OpenWrt dauerhaft installieren",
      "s4.stepB.desc":
        "Den Router während der Installation und beim Neustart <strong>nicht vom Strom trennen</strong>. Das kann einige Minuten dauern.",
      "s4.stepB.confirm": "Der Router bleibt am Strom, ich möchte OpenWrt jetzt dauerhaft installieren.",
      "s4.stepB.flashBtn": "OK, jetzt installieren",
      "s4.stepB.waitBtn": "Auf Neustart warten",
      "s4.details":
        "Der Flasher prüft per SSH das Gerät, die MD5-Prüfsumme der Übertragung, die Image-Metadaten, die OpenWrt-Signaturvorgaben und den UBI-Speicherplatz. Dann entfernt er das Stock-Volume <code>ubi_rootfs</code>, falls vorhanden, und prüft den Platz erneut. Erst wenn <code>sysupgrade -T -n</code> erfolgreich ist, startet die Installation mit <code>sysupgrade -n</code>.",

      "s5.title": "5) Abschluss & volle Geschwindigkeit",
      "s5.desc":
        "Prüft nach dem Neustart, ob OpenWrt dauerhaft läuft, ob WLAN und LTE-Modem bereit sind und ob alle 4 Prozessorkerne genutzt werden.",
      "s5.verifyBtn": "Installation prüfen",
      "s5.improvements": "Wichtige Verbesserungen",
      "s5.irq.title": "Volle Geschwindigkeit auf allen 4 Kernen",
      "s5.irq.desc":
        "Ohne diese Einstellung bremst ein einzelner Prozessorkern LTE und WLAN oft bei etwa 100 Mbit/s aus. Mit einem Klick verteilt der Router die Last dauerhaft auf alle 4 Kerne.",
      "s5.irq.details":
        "Aktiviert Software Flow Offloading, setzt <code>packet_steering=2</code> und installiert <code>/usr/sbin/mf289f-tune-irq.sh</code> samt Net-Hotplug upgrade-sicher in <code>/etc/sysupgrade.conf</code>.",
      "s5.irq.btn": "4-Kern-Fix aktivieren",
      "s5.watchcat.title": "Automatische LTE-Wiederverbindung",
      "s5.watchcat.desc":
        "Falls die Mobilfunkverbindung einmal abreißt, baut dieses Skript nur die LTE-Verbindung sauber neu auf, ohne dein WLAN oder lokale Geräte zu unterbrechen.",
      "s5.watchcat.details":
        "Richte die Watchcat-Regeln anschließend in LuCI ein. Installiert <code>/usr/sbin/lte-reconnect.sh</code> für Watchcat im Modus <code>run_script</code>, damit <code>ifdown lte</code> und <code>ifup lte</code> statt bloßem Link-Neustart laufen, persistent in <code>/etc/sysupgrade.conf</code>.",
      "s5.watchcat.btn": "LTE-Reconnect installieren",
      "s5.checklist.title": "Die wichtigsten letzten Schritte",
      "s5.checklist.1":
        `Öffne <a href="https://192.168.1.1" target="_blank" rel="noopener">https://192.168.1.1</a>, melde dich beim ersten Mal ohne Passwort an und vergib unter <em>System ${CRUMB_SVG} Administration</em> ein starkes Passwort.`,
      "s5.checklist.2":
        `Lege unter <em>Network ${CRUMB_SVG} Interfaces ${CRUMB_SVG} Add new interface</em> eine neue Verbindung namens <code>lte</code> an, mit Protokoll <em>QMI Cellular</em>, Gerät <code>/dev/cdc-wdm0</code>, deinem Anbieter-APN wie <code>web.vodafone.de</code>, PDP <em>IPv4/IPv6</em> und der Firewall-Zone <code>wan</code>.`,
      "s5.checklist.3":
        "Prüfe oben, ob der 4-Kern-Geschwindigkeits-Fix durch dein eigenes Image bereits aktiv ist, oder aktiviere ihn mit einem Klick.",
      "s5.checklist.4":
        `Speichere unter <em>System ${CRUMB_SVG} Backup / Flash Firmware ${CRUMB_SVG} Generate archive</em> eine Sicherung und bewahre sie zusammen mit dem Vollbackup sicher auf.`,
      "s5.ledNote": "Power und Network leuchten dauerhaft, die WLAN-Lampe blinkt erst bei Datenverkehr.",

      "log.title": "Live-Protokoll",
      "log.autoScroll": "Auto-Scroll",
      "log.collapse": "Einklappen",
      "log.expand": "Ausklappen",
      "support.title": "Gerätebericht für GitHub-Issue",
      "support.desc":
        "Nur lesend gesammelt. Es wurde nichts auf den Flash geschrieben, und MAC-Adressen, IMEI, Passwörter sowie ART-Kalibrierungsdaten sind ausgeschlossen.",
      "support.copyBtn": "Für GitHub kopieren",
      "support.openIssue": "GitHub-Issue öffnen",
      "support.savedAs": "Gespeichert unter: {path}",

      "rep.file": "Datei",
      "rep.firmware": "Originalfirmware",
      "rep.untestedFirmwareWarn":
        "Ungetestete Firmware. Du kannst Backup und Preflight versuchen; exakte Geräteprofil-, MTD-, UBI- und Stock-FIT-Prüfungen bleiben aktiv.",
      "rep.modemNote": "Modem-Hinweis",
      "rep.nordicB14Note":
        'Nordic B14 erkannt. ZTE2WRT ändert die Modemfirmware nicht; mit B14 ist unter OpenWrt ein QMI-Problem bekannt. Siehe <a href="https://openwrt.org/toh/zte/mf286d#internal_modem" target="_blank" rel="noopener">OpenWrt-Wiki</a>.',
      "rep.rootAccess": "Root-Zugriff",
      "rep.rootConfirmed": "Bestätigt, uid 0",
      "rep.transport": "Verbindung",
      "rep.size": "Größe",
      "rep.kernel": "Kernel",
      "rep.kernelVersion": "Kernel-Version",
      "rep.fitConfig": "FIT Config",
      "rep.fitConfigLoad": "FIT Config & Load",
      "rep.loadEntry": "Load / Entry",
      "rep.fitHashes": "FIT Hashes",
      "rep.extRamdisk": "Externes ramdisk-1",
      "rep.present": "Vorhanden",
      "rep.noneSingle": "Keines",
      "rep.boardSize": "Board & Größe",
      "rep.kernelRoot": "Kernel / Root",
      "rep.mtd17Headroom": "Freier Platz rootfs",
      "rep.freeMiB": "{mib} MiB frei",
      "rep.auditTitle": "Offline-Backup-Audit",
      "rep.ubootBanner": "U-Boot Banner",
      "rep.ubootCheck": "U-Boot Check",
      "rep.artValid": "Gültig, 2,4 GHz und 5 GHz Kalibrierung vorhanden",
      "rep.artInvalid": "Ungültig",
      "rep.hwVariant": "Hardware-Variante",
      "rep.mtd17UbiFit": "rootfs UBI & FIT",
      "rep.rawFit": "rohes d00dfeed",
      "rep.warnings": "Hinweise",
      "rep.errors": "Fehler",
      "rep.blockers": "Blocker",
      "rep.preflightResult": "Ergebnis der Vorabprüfung",
      "rep.stage1Result": "Ergebnis Stage 1",
      "rep.status": "Status",
      "rep.stockMagic": "Stock ubi0_0 Magic",
      "rep.stockFitFormat": "Raw-FIT-Format bestätigt",
      "rep.ramBackupMd5": "RAM-Backup MD5",
      "rep.readbackMd5": "Read-Back MD5",
      "rep.routerOutput": "Komplette Router-Ausgabe",
      "rep.rollbackOkTitle": "Was jetzt zu tun ist (Originalfirmware wurde wiederhergestellt)",
      "rep.rollbackOkSteps":
        '<ol><li><strong>Originalzustand wiederhergestellt:</strong> Der Stock-Kernel (<code>ubi0_0</code>) wurde Byte für Byte aus dem RAM zurückgeschrieben und verifiziert (<code>upd_marker=0</code>, <code>corrupted=0</code>). Das Stock-Rootfs (<code>ubi0_1</code>) wurde nicht verändert.</li><li><strong>Ursache vor einem neuen Versuch prüfen:</strong> Öffne unten die Router-Ausgabe und prüfe den Speicherstatus per <code>./zte2wrt root \'ubinfo -a; dmesg | tail -n 40\'</code>, um NAND-Fehler oder steigende Bad PEBs auszuschließen.</li><li>Die RAM-Sicherung blockiert einen zweiten Versuch bis zum nächsten Start (Exit 35). Lösche sie nicht.</li><li>Du kannst die Originalfirmware weiterverwenden. Für einen neuen Versuch nach diesem bestätigten Rollback zuerst die Ursache klären, sauber in die Originalfirmware neu starten und dann in Schritt A den Flash-Status und die freien LEBs prüfen. Tritt der Rollback erneut auf, brich ab und hol dir mit dem Log Hilfe über ein <a href="https://github.com/synistr/zte-openwrt-flasher/issues" target="_blank" rel="noopener">GitHub-Issue</a>, im <a href="https://forum.openwrt.org/" target="_blank" rel="noopener">OpenWrt-Forum</a> oder im <a href="https://openwrt.org/contact" target="_blank" rel="noopener">OpenWrt-Live-Chat (Matrix/IRC)</a>. Gib das erkannte Geräteprofil an und prüfe jeden Schreibbefehl selbst.</li></ol>',
      "rep.rollbackFailTitle": "Sofortmaßnahme (Router nicht neu starten)",
      "rep.rollbackFailSteps":
        "Folge dem roten Hinweisbanner ganz oben auf dieser Seite, um <code>/tmp/stock_kernel_backup.bin</code> manuell wiederherzustellen, bevor du den Router neu startest.",
      "rep.ubiCriticalTitle": "Sofortmaßnahme (Router nicht neu starten)",
      "rep.ubiCriticalSteps":
        "Schreibe den Stock-Kernel nicht blind zurück. Lass den Router eingeschaltet und prüfe die vollständige Router-Ausgabe, <code>ubinfo -a</code> und <code>dmesg</code>.",
      "rep.mode": "Modus",
      "rep.modeInitramfs": "initramfs, bereit für Stage 2",
      "rep.modePermanent": "Bereits permanentes OpenWrt",
      "rep.modeUnknown": "Unbekannt",
      "rep.mtdGuard": "MTD-Schutz",
      "rep.mtdGuardOK": "OK: exaktes Geräteprofil",
      "rep.error": "Fehler",
      "rep.free": "frei",
      "rep.volumes": "Volumes",
      "rep.radios": "WLAN-Radios",
      "rep.noneDetected": "keine erkannt",
      "rep.tmpFree": "Freier RAM /tmp",
      "rep.started": "Gestartet",
      "rep.aborted": "Abgebrochen",
      "rep.imageMd5": "Image MD5",
      "rep.ubiRootfsRemoved": "Entfernung von ubi_rootfs in diesem Durchlauf bestätigt",
      "rep.notRun": "Nicht ausgeführt",
      "rep.freeLebs": "Freie LEBs",
      "rep.passed": "Bestanden",
      "rep.failed": "Fehlgeschlagen",
      "rep.permOverlay": "Permanentes /overlay",
      "rep.active": "Aktiv",
      "rep.notMounted": "Nicht gemountet",
      "rep.ubiLayout": "UBI Layout",
      "rep.multicoreFix": "4-Kern-Fix",
      "rep.multicoreNotActive": "Aktivität nicht bestätigt",
      "rep.notActive": "nicht aktiv",
      "rep.channel": "Kanal",
      "rep.up": "aktiv",
      "rep.empty": "leer",
      "rep.kernelCrashes": "Kernel-Crashes",
      "rep.foundCount": "{n} gefunden",

      "toast.copied": "In die Zwischenablage kopiert.",
      "toast.copyFailed": "Kopieren fehlgeschlagen. Bitte Text manuell markieren.",
      "toast.pickItb": "Bitte zuerst eine .itb-Datei auswählen.",
      "toast.pickSysupgrade": "Bitte zuerst eine squashfs-sysupgrade.bin-Datei auswählen.",
      "toast.detectFailed": "IP-Erkennung fehlgeschlagen",
      "toast.detectedIP": "Erkannte LAN-IP: {ip}",
      "toast.logsCopied": "Protokoll kopiert.",
      "toast.logsCopyFailed": "Kopieren fehlgeschlagen.",
      "toast.initFailed": "Initialer Status konnte nicht geladen werden.",
    },

    en: {
      "app.title": "ZTE2WRT – OpenWrt Flasher for ZTE Routers",
      "app.subtitle": "Choose the router model regardless of carrier.",
      "conn.connecting": "Starting…",
      "conn.connected": "App ready",
      "conn.disconnected": "App disconnected…",

      "critical.title": "Critical: Rollback failed, do not reboot the router!",
      "critical.body":
        "Keep the router <strong>powered on</strong> and do not unplug power. The stock kernel backup is still in RAM at <code>/tmp/stock_kernel_backup.bin</code> and will be lost on reboot. Restore it immediately from a terminal on this PC (or run the inner command directly if you have an open root shell):",
      "critical.verify":
        'The original LEB count, backup MD5, <code>upd_marker=0</code>, <code>corrupted=0</code>, and unchanged <code>ubi_rootfs</code> state must all be confirmed. If manual restore fails, keep the router powered on, save the log, and get help through a <a href="https://github.com/synistr/zte-openwrt-flasher/issues" target="_blank" rel="noopener">GitHub issue</a> or the <a href="https://forum.openwrt.org/" target="_blank" rel="noopener">OpenWrt Forum</a>.',
      "critical.missingAllocation":
        "The original kernel LEB count is missing from the saved result. Do not write the backup blindly. First recover <code>kernel(&lt;N&gt; LEBs)</code> from the <code>PREFLIGHT_OK</code> line in the complete log.",
      "critical.confirm": "I restored and verified the kernel LEB allocation, original bytes, and complete UBI state.",
      "critical.ubiTitle": "Critical UBI state, do not reboot the router!",
      "critical.ubiBody":
        "Keep the router <strong>powered on</strong>. The state after the write attempt is unconfirmed. Do not blindly restore the stock kernel. First capture the router output, <code>ubinfo -a</code>, and <code>dmesg</code>.",
      "critical.ubiVerify":
        "Inspect and resolve the UBI state while the router remains running. Reboot only after a conclusive diagnosis. If unsure, keep it powered on and get help with the complete log.",
      "critical.ubiConfirm": "I inspected and resolved the critical UBI state.",
      "critical.btn": "Clear hold",

      "busy.working": "Working…",
      "busy.cancel": "Cancel",
      "busy.cancelTip": "Cancel active task",
      "busy.noCancelTip": "Critical flash operation cannot be cancelled",

      "step.1.title": "Images",
      "step.2.title": "Full backup",
      "step.3.title": "Temp system",
      "step.4.title": "Install",
      "step.5.title": "Finish",

      "status.open": "Pending",
      "status.missing": "Missing",
      "status.done": "Done",
      "status.verified": "Verified",
      "status.ready": "Ready",
      "status.running": "Running",
      "status.connected": "Connected",
      "status.connectedUntested": "Connected (untested)",
      "status.oneOfTwo": "1 of 2 ready",
      "status.backupDone": "20 of 20 done",
      "status.backupVerified": "20 of 20 verified",
      "status.backupCount": "{n} of 20",
      "status.backupSavedCount": "{n} of 20 saved",
      "status.rollbackFailed": "Rollback failed",
      "status.criticalHold": "Critical UBI state",
      "status.rolledBack": "Rolled back (stock OK)",
      "status.preflightOK": "Preflight OK",
      "status.preflightBadgeOK": "Safety check OK",
      "status.readyToCheck": "Ready to check",
      "status.modelMismatch": "Detected model {model} differs from your selection.",
      "status.needImagesAndBackup": "Images & backup first",
      "status.needBackup": "Full backup first",
      "status.needImages": "Check images first",
      "status.afterReboot": "After reboot",
      "status.afterInstall": "After install",
      "status.stage1Done": "Flashed & verified",
      "status.stage2Started": "Install started",
      "status.bootVerified": "Permanent OpenWrt verified",
      "rep.bootReview": "Permanent OpenWrt is responding. Review the result in Step 5.",
      "rep.bootVerified": "Permanent OpenWrt is running. Board and version match the selection.",
      "status.allHealthy": "All healthy",
      "status.unconfirmed": "Status unconfirmed",
      "rep.cleanupUnconfirmed": "Stock volume removal unconfirmed. Keep power connected and inspect the UBI volumes again.",
      "status.withWarnings": "Verified with warnings",
      "rep.unconfirmed": "Upgrade status unconfirmed. Keep power connected and inspect the router before retrying.",
      "status.pending": "First boot in progress",
      "status.checkNeeded": "Needs attention",

      "common.moreDetails": "More details",
      "common.pickFile": "Choose file from this PC",
      "common.browseFile": "Choose file",
      "common.noFileChosen": "No file chosen",
      "common.upload": "Upload",
      "common.enterPath": "Or enter path directly",
      "common.verify": "Verify",
      "common.workspace": "Workspace:",
      "common.tabSSHAdvanced": "Advanced: SSH",
      "common.tabShellAdvanced": "Advanced: root shell",
      "common.routerIP": "Router IP address",
      "common.localIP": "This PC's IP address, leave empty for auto",
      "common.autoDetect": "Detected automatically",
      "common.detect": "Detect",
      "common.runInShell": "Run this command in the router's root shell:",
      "common.copy": "Copy",
      "common.stop": "Stop",
      "common.routerHost": "Router address",
      "common.port": "Port",
      "common.sshPort": "SSH port",
      "common.user": "Username",
      "common.pass": "Password",
      "common.passOptional": "Password, if set",
      "common.yes": "Yes",
      "common.no": "No",
      "common.none": "None",
      "common.unknown": "unknown",

      "nav.back": "Back",
      "nav.toStep2": "Continue to Step 2",
      "nav.toStep3": "Continue to Step 3",
      "nav.toStep4": "Continue to Step 4",
      "nav.toStep5": "Continue to Step 5",

      "s1.alert":
        "Every firmware file is verified before flashing so only OpenWrt images matching the selected ZTE MF289F or MF286D can be used.",
      "s1.alert.detail1":
        "U-Boot 2012.07: verifies FIT magic <code>0xd00dfeed</code>, <code>config@ap.dk04.1-c1</code>, load/entry <code>0x80208000</code>, only <code>crc32</code>, <code>sha1</code>, or <code>md5</code> without <code>sha256</code>, and rejects external <code>ramdisk-1</code> overlays.",
      "s1.alert.detail2":
        "Strict MTD validation: all 20 static names, sizes, and erase sizes must exactly match the selected model. MF289F uses ART/rootfs on <code>mtd9/mtd17</code>; MF286D uses <code>mtd1/mtd9</code>.",
      "s1.alert.detail3":
        "Flash headroom: the permanent image must leave at least 10 MiB free inside the 29 MiB rootfs partition.",
      "s1.device.label": "Router model:",
      "s1.mf286dModemNote":
        'MF286D modem note: ZTE2WRT leaves the internal modem firmware unchanged. Nordic B14 has a known QMI issue under OpenWrt; Nordic B12 is recommended instead. See the <a href="https://openwrt.org/toh/zte/mf286d#internal_modem" target="_blank" rel="noopener">OpenWrt Wiki</a>.',
      "s1.version.label": "OpenWrt version:",
      "s1.version.hint": "Recommended is the latest release or 24.10.8.",

      "s1a.title": "1A) First image: Temporary system",
      "s1a.desc":
        "Booted briefly first so the router can cleanly switch over to permanent OpenWrt.",
      "s1a.downloadBtn": "Download official temporary system",
      "s1a.divider": "or use your own file",
      "s1a.pathPlaceholder": "/path/to/openwrt-...-initramfs-zImage.itb",
      "s1a.details":
        "Downloads the unmodified official <code>initramfs-zImage.itb</code> from <code>downloads.openwrt.org</code>, checks its checksum against <code>sha256sums</code>, and validates the FIT structure offline.",

      "s1b.title": "1B) Second image: Permanent OpenWrt",
      "s1b.desc":
        "The finished daily system with web interface, LTE modem support, your own Wi-Fi, and full 4-core speed.",
      "s1b.tab.asu": "Custom Wi-Fi",
      "s1b.tab.local": "Local file",
      "s1b.tab.stock": "Standard image",
      "s1b.hostname": "Router name",
      "s1b.country": "Country",
      "s1b.ssid2g": "2.4 GHz Wi-Fi name",
      "s1b.ssid5g": "5 GHz Wi-Fi name",
      "s1b.password": "Wi-Fi password, at least 8 characters",
      "s1b.passwordPlaceholder": "Enter your own strong password",
      "s1b.multicore":
        "Enable full speed across all 4 cores right away. Without this setting, a single CPU core often bottlenecks LTE and Wi-Fi around 100 Mbps.",
      "s1b.buildBtn": "Build & verify custom image",
      "s1b.renderBtn": "Show script & package list",
      "s1b.pathPlaceholder": "/path/to/openwrt-...-squashfs-sysupgrade.bin",
      "s1b.stockDesc":
        "Downloads the unmodified standard OpenWrt image. It does not include LTE protocols, pre-enabled Wi-Fi, or the 4-core speed fix out of the box. You can still apply the 4-core fix with one click in Step 5.",
      "s1b.stockBtn": "Download standard image",
      "s1b.details":
        "Uses the official OpenWrt build server to create a <code>squashfs-sysupgrade.bin</code>: add-on packages are requested in additive mode, and the complete checksum-verified profile package set is then required in the result. Device identity, installed packages and critical files, FIT digests, and rootfs headroom are verified.",
      "s1b.renderOpen": "Open",
      "s1b.renderPackages": "1. Packages:",
      "s1b.renderPackagesAppend": "1. Add-on packages (IMPORTANT: keep the pre-populated default packages in Firmware Selector and APPEND this list — do not overwrite them!):",
      "s1b.renderPackagesReplace": "1. Complete package list (paste into Firmware Selector):",
      "s1b.renderScript": "2. First-boot script:",

      "s2.alert":
        "It is strongly recommended to create a full backup before making any changes. All 20 router partitions from mtd00 to mtd19, totaling 130 MiB, are saved on this PC. Bootloader, Wi-Fi calibration, and factory settings remain untouched throughout the installation.",
      "s2.title": "2) Full backup: 20 files from mtd00 to mtd19",
      "s2.desc":
        "Each file is double-checked automatically. Afterward, the tool audits bootloader and Wi-Fi calibration offline.",
      "s2.dirLabel": "Backup folder on this PC",
      "s2.tabAuto": "Automatic",
      "s2.tabExisting": "Verify existing backup",
      "s2.autoNote":
        "Connect this PC to the router over Wi-Fi or LAN. The tool checks the stock firmware and root access, then creates the full backup without manual commands.",
      "s2.probeBtn": "Check router and root access",
      "s2.autoStart": "Create backup automatically",
      "s2.supportBtn": "Create support report",
      "s2.autoDetails":
        "If TCP 3535 is closed in normal mode (<code>fac_mode=0</code>), the tool first enables factory mode through the stock web API. It then reads the firmware identity through <code>chkSvr</code> and runs the temporary backup command as root. Output returns through a token-protected HTTP listener; exact MTD, UBI, and stock-FIT checks remain enforced and no persistent service is installed.",
      "s2.relayNote":
        "Only if you already have a root shell open on the router: start the backup receiver and run the generated command there. All 20 files are transferred to this PC and verified automatically.",
      "s2.relayStart": "Start backup receiver",
      "s2.relayStop": "Stop receiver",
      "s2.sshNote":
        "Stock firmware does not include an SSH server. Only use this tab if you manually started your own SSH server on the router or OpenWrt is already running.",
      "s2.sshStart": "Start backup via SSH",
      "s2.existingDesc":
        "Already have all 20 backup files from mtd00.bin to mtd19.bin on this PC? Enter the folder above and verify them completely here.",
      "s2.existingBtn": "Verify existing backup",
      "s2.details":
        "SPI-NOR <code>mtd00</code> to <code>mtd07</code> are read with <code>cat /dev/mtdblockN</code>, SPI-NAND <code>mtd08</code> to <code>mtd19</code> with <code>nanddump -q --bb=padbad /dev/mtdN</code>, and streamed binary-safe via <code>curl -T-</code>. Every file is checked against an independent on-device MD5, recorded in <code>manifest.json</code> and <code>SHA256SUMS</code>, and audited offline for U-Boot 2012.07, <code>0:ART</code>, and UBI/FIT.",
      "s2.gridTitle": "Progress of all 20 files: mtd00 to mtd19",

      "s3.title": "3) Load temporary system onto the router",
      "s3.desc":
        "Only the router's boot kernel volume is replaced with the OpenWrt temporary system. First, the tool runs a read-only check and backs up the stock kernel in RAM. The router does not reboot automatically.",
      "s3.prereqImages": "Both images verified",
      "s3.prereqBackup": "Full backup complete",
      "s3.prereqPreflight": "Safety check passed",
      "s3.tabAuto": "Automatic",
      "s3.autoNote":
        "The tool connects to the stock firmware itself. The safety check runs first without changing anything. Only after it passes can you write the temporary system.",
      "s3.autoPreflightBtn": "Start safety check",
      "s3.relayNote":
        "Only if you already have a root shell open: start Step A and run the generated command there. The result appears here automatically. Continue to Step B afterward.",
      "s3.stepA.title": "Step A: Read-only safety check",
      "s3.stepA.desc":
        "Checks model, partition layout, free space, and stock boot data without writing anything yet.",
      "s3.stepA.btn": "Prepare safety check",
      "s3.stepB.title": "Step B: Write temporary system",
      "s3.stepB.desc":
        "Saves the stock kernel in RAM. The flasher can try writing the temporary image up to three times and verifies the result by reading it back. If resizing fails or the write remains unverified, it attempts rollback and reports the result.",
      "s3.stepB.confirm": "Backup and safety check look good, I want to continue now.",
      "s3.stepB.btn": "OK, write temporary system",
      "s3.relayPreflightTitle": "Run this safety check command in the router's root shell:",
      "s3.relayExecuteTitle": "Run this Stage 1 command in the router's root shell:",
      "s3.sshNote":
        "Stock firmware does not include an SSH server. Only use this tab if you manually started your own SSH server on the router.",
      "s3.sshPreflightBtn": "Step A: Safety check via SSH",
      "s3.sshExecuteBtn": "OK, write temporary system via SSH",
      "s3.details":
        "Runs the embedded <code>router_stage1_initramfs.sh</code>. It verifies the complete MTD profile, the rootfs attachment of <code>ubi0</code>, free LEBs, <code>bad_peb_count</code>, and raw stock-FIT magic <code>0xd00dfeed</code>. Only <code>ubi0_0</code> is written after a RAM backup to <code>/tmp/stock_kernel_backup.bin</code> with 3× MD5 read-back and 3× verified auto-rollback. Stock rootfs <code>ubi0_1</code> stays untouched.",
      "s3.reboot.title": "The temporary system is verified. Reboot the router now:",
      "s3.reboot.desc":
        "Rebooting may take several minutes. Power and Network LEDs will stay solid while the Wi-Fi LED stays off. That is normal. Connect your PC to the router with an Ethernet cable and continue to Step 4.",
      "s3.reboot.autoBtn": "Reboot router now",
      "s3.reboot.sshBtn": "Advanced: Reboot over SSH",
      "s3.reboot.manual": "Alternatively, reboot yourself in a root shell that is already open:",
      "s3.rebootConfirm": "Really run 'sync && reboot' over stock SSH now?",
      "s3.autoRebootConfirm": "Really reboot the router now? Continue with Step 4 over an Ethernet cable afterward.",

      "s4.alert":
        "Connect your PC to the router LAN port with an Ethernet cable now. In the temporary system, the router is only reachable over LAN at <code>192.168.1.1</code>. If it does not connect, move the cable to the other Ethernet port on the back of the router.",
      "s4.title": "4) Install OpenWrt permanently",
      "s4.desc":
        "First, the tool checks that the router booted cleanly into the temporary system and detects Wi-Fi and the LTE modem. Then it installs permanent OpenWrt.",
      "s4.passLabel": "Password, leave empty initially",
      "s4.passPlaceholder": "Leave empty",
      "s4.stepA.title": "Step A: Inspect temporary system",
      "s4.stepA.desc":
        "Checks connection, hardware, Wi-Fi radios, and cellular modem without changing anything.",
      "s4.stepA.btn": "Connect & inspect",
      "s4.stepB.title": "Step B: Install OpenWrt permanently",
      "s4.stepB.desc":
        "<strong>Keep power connected</strong> during installation and reboot. This can take several minutes.",
      "s4.stepB.confirm": "Power will stay connected, install OpenWrt permanently now.",
      "s4.stepB.flashBtn": "OK, install now",
      "s4.stepB.waitBtn": "Wait for reboot",
      "s4.details":
        "Over SSH, the flasher checks the device, upload MD5, image metadata, OpenWrt signature policy and UBI space. It then removes the stock <code>ubi_rootfs</code> volume if present and checks space again. Installation with <code>sysupgrade -n</code> starts only if <code>sysupgrade -T -n</code> passes.",

      "s5.title": "5) Finish & full speed",
      "s5.desc":
        "Checks after reboot that permanent OpenWrt is running, Wi-Fi and the LTE modem are ready, and all 4 CPU cores are active.",
      "s5.verifyBtn": "Verify installation",
      "s5.improvements": "Recommended improvements",
      "s5.irq.title": "Full speed across all 4 CPU cores",
      "s5.irq.desc":
        "Without this setting, a single CPU core often bottlenecks LTE and Wi-Fi around 100 Mbps. One click spreads network load permanently across all 4 cores.",
      "s5.irq.details":
        "Enables Software Flow Offloading, sets <code>packet_steering=2</code>, and installs <code>/usr/sbin/mf289f-tune-irq.sh</code> with a net hotplug script persisted in <code>/etc/sysupgrade.conf</code>.",
      "s5.irq.btn": "Enable 4-core fix",
      "s5.watchcat.title": "Automatic LTE reconnect",
      "s5.watchcat.desc":
        "If cellular drops, this script cleanly reconnects only LTE without interrupting your Wi-Fi or local devices.",
      "s5.watchcat.details":
        "Configure Watchcat rules in LuCI afterwards. Installs <code>/usr/sbin/lte-reconnect.sh</code> for Watchcat in <code>run_script</code> mode so <code>ifdown lte</code> and <code>ifup lte</code> run instead of a plain link restart, persisted in <code>/etc/sysupgrade.conf</code>.",
      "s5.watchcat.btn": "Install LTE reconnect",
      "s5.checklist.title": "Final steps",
      "s5.checklist.1":
        `Open <a href="https://192.168.1.1" target="_blank" rel="noopener">https://192.168.1.1</a>, sign in without a password the first time, and set a strong password under <em>System ${CRUMB_SVG} Administration</em>.`,
      "s5.checklist.2":
        `Under <em>Network ${CRUMB_SVG} Interfaces ${CRUMB_SVG} Add new interface</em>, create an interface named <code>lte</code> using protocol <em>QMI Cellular</em>, device <code>/dev/cdc-wdm0</code>, your carrier APN such as <code>web.vodafone.de</code>, PDP <em>IPv4/IPv6</em>, and firewall zone <code>wan</code>.`,
      "s5.checklist.3":
        "Check above whether the 4-core speed fix is already active from your custom image, or enable it with one click.",
      "s5.checklist.4":
        `Save a settings backup under <em>System ${CRUMB_SVG} Backup / Flash Firmware ${CRUMB_SVG} Generate archive</em> and keep it safely alongside your full backup.`,
      "s5.ledNote": "Power and Network LEDs stay solid; the Wi-Fi LED blinks on data traffic.",

      "log.title": "Live log",
      "log.autoScroll": "Auto-scroll",
      "log.collapse": "Collapse",
      "log.expand": "Expand",
      "support.title": "Device Support Report for GitHub Issue",
      "support.desc":
        "Collected read-only. Nothing was written to flash, and MAC addresses, IMEI, passwords, and raw ART calibration data are excluded.",
      "support.copyBtn": "Copy for GitHub",
      "support.openIssue": "Open GitHub Issue",
      "support.savedAs": "Saved to: {path}",

      "rep.file": "File",
      "rep.firmware": "Stock firmware",
      "rep.untestedFirmwareWarn":
        "Untested firmware. You can attempt backup and preflight; exact device-profile, MTD, UBI, and stock-FIT checks remain enforced.",
      "rep.modemNote": "Modem note",
      "rep.nordicB14Note":
        'Nordic B14 detected. ZTE2WRT does not modify modem firmware, and B14 has a known QMI issue under OpenWrt. See the <a href="https://openwrt.org/toh/zte/mf286d#internal_modem" target="_blank" rel="noopener">OpenWrt Wiki</a>.',
      "rep.rootAccess": "Root access",
      "rep.rootConfirmed": "Confirmed, uid 0",
      "rep.transport": "Transport",
      "rep.size": "Size",
      "rep.kernel": "Kernel",
      "rep.kernelVersion": "Kernel version",
      "rep.fitConfig": "FIT config",
      "rep.fitConfigLoad": "FIT config & load",
      "rep.loadEntry": "Load / Entry",
      "rep.fitHashes": "FIT hashes",
      "rep.extRamdisk": "External ramdisk-1",
      "rep.present": "Present",
      "rep.noneSingle": "None",
      "rep.boardSize": "Board & size",
      "rep.kernelRoot": "Kernel / Root",
      "rep.mtd17Headroom": "rootfs headroom",
      "rep.freeMiB": "{mib} MiB free",
      "rep.auditTitle": "Offline backup audit",
      "rep.ubootBanner": "U-Boot banner",
      "rep.ubootCheck": "U-Boot check",
      "rep.artValid": "Valid, 2.4 GHz and 5 GHz calibration present",
      "rep.artInvalid": "Invalid",
      "rep.hwVariant": "Hardware variant",
      "rep.mtd17UbiFit": "rootfs UBI & FIT",
      "rep.rawFit": "raw d00dfeed",
      "rep.warnings": "Warnings",
      "rep.errors": "Errors",
      "rep.blockers": "Blockers",
      "rep.preflightResult": "Safety check result",
      "rep.stage1Result": "Stage 1 result",
      "rep.status": "Status",
      "rep.stockMagic": "Stock ubi0_0 magic",
      "rep.stockFitFormat": "raw FIT format confirmed",
      "rep.ramBackupMd5": "RAM backup MD5",
      "rep.readbackMd5": "Read-back MD5",
      "rep.routerOutput": "Full router output",
      "rep.rollbackOkTitle": "What to do now (stock firmware was restored)",
      "rep.rollbackOkSteps":
        '<ol><li><strong>Stock state restored:</strong> The stock kernel (<code>ubi0_0</code>) was restored byte-for-byte from RAM and verified (<code>upd_marker=0</code>, <code>corrupted=0</code>). Stock rootfs (<code>ubi0_1</code>) was not modified.</li><li><strong>Investigate before retrying:</strong> Expand the router output below and inspect flash health via <code>./zte2wrt root \'ubinfo -a; dmesg | tail -n 40\'</code> to check for NAND errors or growing bad PEBs.</li><li>The RAM backup blocks a second attempt during this boot (exit 35). Do not delete it.</li><li>You can keep using the stock firmware. To retry after this verified rollback, first resolve the cause, reboot cleanly into stock firmware, then repeat Step A to check flash health and free LEBs. If it rolls back again, stop retrying and get help with the log through a <a href="https://github.com/synistr/zte-openwrt-flasher/issues" target="_blank" rel="noopener">GitHub issue</a>, the <a href="https://forum.openwrt.org/" target="_blank" rel="noopener">OpenWrt Forum</a>, or <a href="https://openwrt.org/contact" target="_blank" rel="noopener">OpenWrt Matrix/IRC</a>. Include the detected device profile and verify every write command yourself.</li></ol>',
      "rep.rollbackFailTitle": "Immediate action required (do not reboot)",
      "rep.rollbackFailSteps":
        "Follow the red recovery banner at the top of this page to restore <code>/tmp/stock_kernel_backup.bin</code> manually before rebooting the router.",
      "rep.ubiCriticalTitle": "Immediate action required (do not reboot)",
      "rep.ubiCriticalSteps":
        "Do not blindly restore the stock kernel. Keep the router powered on and inspect the complete router output, <code>ubinfo -a</code>, and <code>dmesg</code>.",
      "rep.mode": "Mode",
      "rep.modeInitramfs": "initramfs, ready for Stage 2",
      "rep.modePermanent": "Already running permanent OpenWrt",
      "rep.modeUnknown": "Unknown",
      "rep.mtdGuard": "MTD guard",
      "rep.mtdGuardOK": "OK: exact device profile",
      "rep.error": "Error",
      "rep.free": "free",
      "rep.volumes": "Volumes",
      "rep.radios": "Wi-Fi radios",
      "rep.noneDetected": "none detected",
      "rep.tmpFree": "Free RAM /tmp",
      "rep.started": "Started",
      "rep.aborted": "Aborted",
      "rep.imageMd5": "Image MD5",
      "rep.ubiRootfsRemoved": "ubi_rootfs removal confirmed this run",
      "rep.notRun": "Not run",
      "rep.freeLebs": "Free LEBs",
      "rep.passed": "Passed",
      "rep.failed": "Failed",
      "rep.permOverlay": "Permanent /overlay",
      "rep.active": "Active",
      "rep.notMounted": "Not mounted",
      "rep.ubiLayout": "UBI layout",
      "rep.multicoreFix": "4-core fix",
      "rep.multicoreNotActive": "Activity not confirmed",
      "rep.notActive": "not active",
      "rep.channel": "ch",
      "rep.up": "up",
      "rep.empty": "empty",
      "rep.kernelCrashes": "Kernel crashes",
      "rep.foundCount": "{n} found",

      "toast.copied": "Copied to clipboard.",
      "toast.copyFailed": "Copy failed. Please select and copy manually.",
      "toast.pickItb": "Please select a .itb file first.",
      "toast.pickSysupgrade": "Please select a squashfs-sysupgrade.bin file first.",
      "toast.detectFailed": "IP detection failed",
      "toast.detectedIP": "Detected LAN IP: {ip}",
      "toast.logsCopied": "Log copied.",
      "toast.logsCopyFailed": "Copy failed.",
      "toast.initFailed": "Failed to load initial state.",
    },
  };

  function detectInitialLang() {
    const urlLang = new URLSearchParams(window.location.search).get("lang");
    if (urlLang === "de" || urlLang === "en") return urlLang;
    try {
      const saved = localStorage.getItem("mf289f_lang");
      if (saved === "de" || saved === "en") return saved;
    } catch {}
    const langs =
      Array.isArray(navigator.languages) && navigator.languages.length
        ? navigator.languages
        : [navigator.language || "en"];
    for (const raw of langs) {
      const lower = String(raw || "").toLowerCase();
      if (lower.startsWith("de")) return "de";
      if (lower.startsWith("en")) return "en";
    }
    return "en";
  }

  let currentLang = detectInitialLang();
  let connState = "connecting";
  let currentState = null;
  let renderedDefaultsData = null;
  let partitionSpecs = [];
  let deviceProfiles = [];
  let logEntries = [];
  let activeStep = 1;
  let eventSource = null;

  const $ = (id) => document.getElementById(id);

  function t(key, vars) {
    const dict = I18N[currentLang] || I18N.en;
    let str = dict[key] ?? I18N.en[key] ?? key;
    if (vars) {
      for (const [k, v] of Object.entries(vars)) {
        str = str.replaceAll(`{${k}}`, String(v));
      }
    }
    return str;
  }

  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  const selectedDevice = () => $("deviceProfileSelect").value;
  const deviceProfile = (id) => deviceProfiles.find((p) => (p.id || p.ID) === id);

  // Only initialization and a user change may set the model or its defaults.
  function selectDevice(id) {
    const profile = deviceProfile(id);
    if (!profile) return;
    $("deviceProfileSelect").value = id;
    partitionSpecs = profile.partitions || profile.Partitions;
    const mf286d = id === "mf286d";
    const hostname = mf286d ? "MF286D-OpenWrt" : "MF289F-OpenWrt";
    $("wifiHostname").value = hostname;
    $("wifiSSID2G").value = hostname + "-2G";
    $("wifiSSID5G").value = hostname + "-5G";
    $("wifiMultiCoreChk").checked = !mf286d;
    $("wifiMultiCoreChk").disabled = mf286d;
    $("irqTuningCard").classList.toggle("hidden", mf286d);
    const modemNote = $("mf286dModemNote");
    if (modemNote) modemNote.classList.toggle("hidden", !mf286d);
    renderedDefaultsData = null;
    $("renderedDefaultsBox").classList.add("hidden");
    for (const checkbox of ["s1AutoConfirmChk", "s1RelayConfirmChk", "s1SSHConfirmChk", "s2ConfirmChk"]) {
      $(checkbox).checked = false;
    }
  }

  // Filter a copy so switching back can still show the original verified results.
  // A rollback hold always applies, including while another model is selected.
  function stateForDevice(state, id) {
    const gates = { ...state.gates };
    const st = { ...state, gates };
    for (const key of ["initramfs", "sysupgrade", "backup", "stage1_preflight", "stage1_execute", "post_install"]) {
      if (st[key] && (st[key].device_id || "mf289f") !== id) {
        if (key === "stage1_execute" && gates.critical_rollback_hold) continue;
        st[key] = null;
      }
    }
    if (st.stock_root?.device_id && st.stock_root.device_id !== id) {
      gates.stage1_preflight_ready = false;
      gates.stage1_complete = false;
    }
    if (!st.initramfs || !st.sysupgrade) gates.images_ready = false;
    if (!st.initramfs || !st.backup) gates.backup_ready = false;
    if (!gates.backup_ready) gates.stage1_preflight_ready = false;
    if (!gates.stage1_preflight_ready || !gates.images_ready) gates.stage1_execute_ready = false;
    if (!st.initramfs || !st.stage1_execute) gates.stage1_complete = false;
    if (st.stage2_inspect?.device_id && st.stage2_inspect.device_id !== id) {
      const i = st.stage2_inspect;
      st.stage2_inspect = {
        ...i,
        ready_for_stage2: false,
        errors: [...(i.errors || []), t("status.modelMismatch", { model: i.device_id })],
      };
    }
    if (!st.sysupgrade || !st.stage2_inspect?.ready_for_stage2) gates.stage2_flash_ready = false;
    // An installation in progress belongs to the router, even if the user
    // replaces the image or its download fails.
    const run = st.stage2_result;
    if (run && !run.flash_initiated && !run.flash_unconfirmed && !run.cleanup_unconfirmed &&
        (!st.sysupgrade || run.image_md5 !== st.sysupgrade.md5)) {
      st.stage2_result = null;
    }
    return st;
  }

  function fmtBytes(n) {
    if (!Number.isFinite(n) || n <= 0) return "0 B";
    if (n >= 1048576) return `${(n / 1048576).toFixed(2)} MiB`;
    if (n >= 1024) return `${(n / 1024).toFixed(1)} KiB`;
    return `${n} B`;
  }

  function updateLogToggleText() {
    const s = $("logStream");
    const btn = $("btnToggleLogs");
    if (!s || !btn) return;
    btn.textContent = s.classList.contains("collapsed") ? t("log.expand") : t("log.collapse");
  }

  function renderConnStatus() {
    const el = $("sseStatus");
    if (!el) return;
    if (connState === "connected") {
      el.className = "conn-status text-ok";
      el.innerHTML = `${CHECK_SVG}<span>${esc(t("conn.connected"))}</span>`;
    } else if (connState === "disconnected") {
      el.className = "conn-status text-warn";
      el.textContent = t("conn.disconnected");
    } else {
      el.className = "conn-status muted";
      el.textContent = t("conn.connecting");
    }
  }

  function renderDefaultsBox() {
    const box = $("renderedDefaultsBox");
    if (!renderedDefaultsData || !box) return;
    const res = renderedDefaultsData;
    const ver = res.version || ($("openwrtVersionInput")?.value || "").trim() || "25.12.6";
    const isAppend = res.packages_mode ? res.packages_mode === "append" : !ver.startsWith("24.10.");
    const pkgLabel = isAppend ? t("s1b.renderPackagesAppend") : t("s1b.renderPackagesReplace");
    box.className = "report-box ok";
    box.innerHTML = `
      <p class="small">${esc(t("s1b.renderOpen"))} <a href="${esc(res.firmware_selector_url)}" target="_blank" rel="noopener">OpenWrt ${esc(ver)} Firmware Selector</a>:</p>
      <p class="small report-title">${esc(pkgLabel)}</p>
      <pre class="codebox">${esc(res.packages)}</pre>
      <p class="small report-title" style="margin-top:8px;">${esc(t("s1b.renderScript"))}</p>
      <pre class="codebox">${esc(res.script)}</pre>`;
    box.classList.remove("hidden");
  }

  function updateFilePickerLabel(inputId, labelId) {
    const input = $(inputId);
    const label = $(labelId);
    if (!input || !label) return;
    const f = input.files?.[0];
    if (f) {
      label.textContent = f.name;
      label.classList.remove("muted");
    } else {
      label.textContent = t("common.noFileChosen");
      label.classList.add("muted");
    }
  }

  function updateFilePickerLabels() {
    updateFilePickerLabel("uploadInitramfsInput", "uploadInitramfsName");
    updateFilePickerLabel("uploadSysupgradeInput", "uploadSysupgradeName");
  }

  function applyI18n() {
    document.documentElement.lang = currentLang;
    document.title = t("app.title");

    document.querySelectorAll("[data-i18n]").forEach((el) => {
      el.textContent = t(el.dataset.i18n);
    });
    document.querySelectorAll("[data-i18n-html]").forEach((el) => {
      el.innerHTML = t(el.dataset.i18nHtml);
    });
    document.querySelectorAll("[data-i18n-placeholder]").forEach((el) => {
      el.setAttribute("placeholder", t(el.dataset.i18nPlaceholder));
    });
    document.querySelectorAll(".lang-btn").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.lang === currentLang);
    });

    renderConnStatus();
    updateFilePickerLabels();
    updateLogToggleText();
    if (renderedDefaultsData) renderDefaultsBox();
    if (currentState) renderState(currentState);
  }

  function setLanguage(lang) {
    if (lang !== "de" && lang !== "en") return;
    currentLang = lang;
    try {
      localStorage.setItem("mf289f_lang", lang);
    } catch {}
    applyI18n();
  }

  function showToast(msg, kind = "info") {
    const box = $("toastBox");
    const el = document.createElement("div");
    el.className = `toast ${kind}`;
    el.textContent = msg;
    box.appendChild(el);
    setTimeout(() => el.remove(), kind === "error" ? 7000 : 4000);
  }

  async function apiPost(path, body = {}) {
    const resp = await fetch(path, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Session-Token": SESSION_TOKEN,
        "X-UI-Lang": currentLang,
      },
      body: JSON.stringify(body),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const msg = data.error || `HTTP ${resp.status}`;
      showToast(msg, "error");
      throw new Error(msg);
    }
    return data;
  }

  async function apiUpload(path, file) {
    const fd = new FormData();
    fd.append("file", file);
    const resp = await fetch(path, {
      method: "POST",
      headers: {
        "X-Session-Token": SESSION_TOKEN,
        "X-UI-Lang": currentLang,
      },
      body: fd,
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      const msg = data.error || `HTTP ${resp.status}`;
      showToast(msg, "error");
      throw new Error(msg);
    }
    return data;
  }

  function setStep(num) {
    activeStep = Number(num);
    document.querySelectorAll(".step-btn").forEach((b) => {
      b.classList.toggle("active", Number(b.dataset.step) === activeStep);
    });
    document.querySelectorAll(".step-panel").forEach((p) => {
      p.classList.toggle("active", p.id === `panel-${activeStep}`);
    });
  }

  function setStatus(el, text, cls, withCheck = false) {
    if (!el) return;
    el.className = `status-text ${cls}`;
    el.innerHTML = withCheck ? `${CHECK_SVG}<span>${esc(text)}</span>` : esc(text);
  }

  function renderKV(rows) {
    return `<div class="kv-grid">${rows
      .map(([k, v]) => `<div class="kv-k">${esc(k)}</div><div class="kv-v">${v}</div>`)
      .join("")}</div>`;
  }

  function renderLogs() {
    const stream = $("logStream");
    $("logCount").textContent = String(logEntries.length);
    stream.innerHTML = logEntries
      .map(
        (e) =>
          `<div class="log-line log-${esc(e.level)}"><span class="log-ts">${esc(
            e.time
          )}</span><span class="log-step">[${esc(e.step)}]</span><span class="log-msg">${esc(
            e.message
          )}</span></div>`
      )
      .join("");
    if ($("autoScrollChk").checked) {
      stream.scrollTop = stream.scrollHeight;
    }
  }

  function appendLog(entry) {
    if (logEntries.length > 0 && logEntries[logEntries.length - 1].id >= entry.id) {
      return;
    }
    logEntries.push(entry);
    if (logEntries.length > 2000) {
      logEntries = logEntries.slice(-2000);
    }
    const stream = $("logStream");
    $("logCount").textContent = String(logEntries.length);
    const div = document.createElement("div");
    div.className = `log-line log-${entry.level}`;
    div.innerHTML = `<span class="log-ts">${esc(entry.time)}</span><span class="log-step">[${esc(
      entry.step
    )}]</span><span class="log-msg">${esc(entry.message)}</span>`;
    stream.appendChild(div);
    if ($("autoScrollChk").checked) {
      stream.scrollTop = stream.scrollHeight;
    }
  }

  function yn(val) {
    return val ? t("common.yes") : t("common.no");
  }

  function clearStage1Confirmation() {
    for (const id of ["s1AutoConfirmChk", "s1RelayConfirmChk", "s1SSHConfirmChk"]) $(id).checked = false;
  }

  function renderState(state) {
    if (currentState?.initramfs?.sha256 !== state.initramfs?.sha256) clearStage1Confirmation();
    if (currentState?.sysupgrade?.sha256 !== state.sysupgrade?.sha256) {
      clearStage1Confirmation();
      $("s2ConfirmChk").checked = false;
    }
    currentState = state;
    const activeDeviceID = selectedDevice();
    const st = stateForDevice(state, activeDeviceID);
    const g = st.gates;
    const run = st.stage2_result;
    const verifiedBoot = Boolean(
      (run?.flash_initiated || run?.flash_unconfirmed) && st.post_install?.all_healthy &&
      run.device_id && run.device_id === st.post_install.device_id &&
      run.openwrt_release && run.openwrt_release === st.post_install.openwrt_release
    );
    const pendingInstall = !verifiedBoot && (run?.flash_unconfirmed || run?.cleanup_unconfirmed);
    const bootNeedsCheck = run?.flash_initiated && st.post_install?.is_permanent && !verifiedBoot;
    const postWarnings = st.post_install?.all_healthy && st.post_install.warnings?.length > 0;

    $("workspacePath").textContent = st.workspace_dir || "";
    if (!$("backupDirInput").value && st.backup_dir) {
      $("backupDirInput").value = st.backup_dir;
    }

    $("criticalBanner").classList.toggle("hidden", !g.critical_rollback_hold);
    const criticalUBIState = st.stage1_execute?.status === "critical_ubi_state";
    const originalKernelLEBs = Number(st.stage1_execute?.original_kernel_lebs || 0);
    const hasRollbackAllocation = Number.isInteger(originalKernelLEBs) && originalKernelLEBs > 0;
    $("criticalTitle").textContent = t(criticalUBIState ? "critical.ubiTitle" : "critical.title");
    $("criticalBody").innerHTML = t(criticalUBIState ? "critical.ubiBody" : "critical.body");
    $("criticalVerifyNote").innerHTML = t(criticalUBIState ? "critical.ubiVerify" : hasRollbackAllocation ? "critical.verify" : "critical.missingAllocation");
    $("criticalConfirmText").textContent = t(criticalUBIState ? "critical.ubiConfirm" : "critical.confirm");
    if (hasRollbackAllocation) {
      $("criticalRestoreCommand").textContent = `./zte2wrt root 'ubirsvol /dev/ubi0 -N kernel -S ${originalKernelLEBs} && ubiupdatevol /dev/ubi0_0 /tmp/stock_kernel_backup.bin && sync && printf "LEBs=" && cat /sys/class/ubi/ubi0_0/reserved_ebs && printf "upd_marker/corrupted=" && cat /sys/class/ubi/ubi0_0/upd_marker /sys/class/ubi/ubi0_0/corrupted && head -c "$(wc -c < /tmp/stock_kernel_backup.bin)" /dev/ubi0_0 | md5sum && ubinfo -a'`;
    }
    $("criticalRestoreCommand").classList.toggle("hidden", criticalUBIState || !hasRollbackAllocation);

    $("busyBar").classList.toggle("hidden", !st.busy);
    if (st.busy) {
      $("busyTitle").textContent = st.active_task || t("busy.working");
      $("busyLabel").textContent = st.progress?.label || "";
      $("cancelTaskBtn").disabled = !st.can_cancel;
      $("cancelTaskBtn").title = st.can_cancel ? t("busy.cancelTip") : t("busy.noCancelTip");
      if (st.progress && st.progress.total > 0) {
        const pct = Math.min(100, Math.round((st.progress.current * 100) / st.progress.total));
        $("busyFill").style.width = `${pct}%`;
        $("busyPct").textContent = `${pct}%`;
      } else {
        $("busyFill").style.width = "35%";
        $("busyPct").textContent = "";
      }
    }

    const markStep = (n, done, text) => {
      const btn = document.querySelector(`.step-btn[data-step="${n}"]`);
      if (btn) btn.classList.toggle("done", Boolean(done));
      const lbl = $(`step${n}Status`);
      if (lbl) lbl.textContent = text;
    };
    markStep(
      1,
      g.images_ready,
      g.images_ready ? t("status.done") : st.initramfs || st.sysupgrade ? t("status.oneOfTwo") : t("status.open")
    );
    const bCount = Object.values(st.backup?.partitions || st.backup_relay?.partitions || {}).filter(
      (p) => p.verified
    ).length;
    markStep(
      2,
      g.backup_ready,
      g.backup_ready ? t("status.backupDone") : bCount > 0 ? t("status.backupCount", { n: bCount }) : t("status.open")
    );
    const s1RolledBack = st.stage1_execute?.status === "rollback_verified_ok";
    const s3Text = g.critical_rollback_hold
      ? t(criticalUBIState ? "status.criticalHold" : "status.rollbackFailed")
      : g.stage1_complete
      ? t("status.done")
      : s1RolledBack
      ? t("status.rolledBack")
      : g.stage1_execute_ready
      ? t("status.preflightOK")
      : g.stage1_preflight_ready
      ? t("status.readyToCheck")
      : !g.images_ready && !g.backup_ready
      ? t("status.needImagesAndBackup")
      : !g.backup_ready
      ? t("status.needBackup")
      : t("status.needImages");
    markStep(3, g.stage1_complete, s3Text);
    const installStarted = Boolean(run?.flash_initiated && !bootNeedsCheck);
    const installStatus = verifiedBoot ? t("status.bootVerified")
      : bootNeedsCheck ? t("status.checkNeeded")
      : pendingInstall ? t("status.unconfirmed")
      : installStarted ? t("status.running")
      : st.stage2_inspect?.ready_for_stage2 ? t("status.connected")
      : t("status.afterReboot");
    markStep(4, verifiedBoot || installStarted, installStatus);
    markStep(
      5,
      Boolean(st.post_install?.all_healthy),
      postWarnings ? t("status.withWarnings") : st.post_install?.all_healthy ? t("status.done") : t("status.afterInstall")
    );

    // --- Step 1: Images ---
    if (st.initramfs) {
      setStatus($("initramfsBadge"), t("status.verified"), "text-ok", true);
      const r = st.initramfs;
      const el = $("initramfsReport");
      el.className = "report-box ok";
      el.innerHTML = renderKV([
        [t("rep.file"), esc(r.path)],
        [t("rep.size"), esc(`${fmtBytes(r.size)}, ${r.needed_lebs} UBI LEBs`)],
        [t("rep.kernel"), esc(r.fit.kernel_description || "OpenWrt Linux")],
        [t("rep.fitConfig"), esc(r.fit.default_config)],
        [t("rep.loadEntry"), esc(`${(r.fit.kernel_loads || []).join(", ")} / ${(r.fit.kernel_entries || []).join(", ")}`)],
        [t("rep.fitHashes"), esc((r.fit.hash_algos || []).join(", "))],
        [
          t("rep.extRamdisk"),
          r.fit.has_ramdisk
            ? `<span class="text-danger">${esc(t("rep.present"))}</span>`
            : esc(t("rep.noneSingle")),
        ],
        ["MD5", esc(r.md5)],
        ["SHA-256", esc(r.sha256)],
        ...(r.openwrt_release ? [["OpenWrt", esc(r.openwrt_release)]] : []),
      ]);
      el.classList.remove("hidden");
    } else {
      setStatus($("initramfsBadge"), t("status.missing"), "muted");
      $("initramfsReport").classList.add("hidden");
    }

    if (st.sysupgrade) {
      setStatus($("sysupgradeBadge"), t("status.verified"), "text-ok", true);
      const r = st.sysupgrade;
      const el = $("sysupgradeReport");
      el.className = "report-box ok";
      el.innerHTML = renderKV([
        [t("rep.file"), esc(r.path)],
        [t("rep.boardSize"), esc(`${r.board}, ${fmtBytes(r.size)}`)],
        [t("rep.kernelRoot"), esc(`${fmtBytes(r.kernel_size)} / ${fmtBytes(r.root_size)}`)],
        [t("rep.mtd17Headroom"), esc(t("rep.freeMiB", { mib: (r.headroom_bytes / 1048576).toFixed(2) }))],
        [t("rep.kernelVersion"), esc(r.fit.kernel_description || "OpenWrt Linux")],
        [t("rep.fitConfigLoad"), esc(`${r.fit.default_config}, ${(r.fit.kernel_loads || []).join(", ")}`)],
        [t("rep.fitHashes"), esc((r.fit.hash_algos || []).join(", "))],
        ["MD5", esc(r.md5)],
        ["SHA-256", esc(r.sha256)],
        ...(r.openwrt_release ? [["OpenWrt", esc(r.openwrt_release)]] : []),
      ]);
      el.classList.remove("hidden");
    } else {
      setStatus($("sysupgradeBadge"), t("status.missing"), "muted");
      $("sysupgradeReport").classList.add("hidden");
    }

    // --- Step 2: Backup ---
    if (g.backup_ready) {
      setStatus($("backupBadge"), t("status.backupVerified"), "text-ok", true);
    } else if (bCount > 0) {
      setStatus($("backupBadge"), t("status.backupSavedCount", { n: bCount }), "text-info");
    } else {
      setStatus($("backupBadge"), t("status.open"), "muted");
    }

    if (st.stock_root) {
      const r = st.stock_root;
      const conflict = r.device_id && r.device_id !== activeDeviceID;
      const untested = r.verified_firmware === false;
      const nordicB14 = (r.firmware || "").trim() === "Nordic_MF286D_B14";
      setStatus(
        $("stockRootBadge"),
        conflict ? t("status.modelMismatch", { model: r.device_id }) : untested ? t("status.connectedUntested") : t("status.connected"),
        conflict || untested ? "text-warn" : "text-ok",
        !conflict && !untested
      );
      const box = $("stockRootReport");
      box.className = conflict || untested ? "report-box warn" : "report-box ok";
      box.innerHTML = renderKV([
        [t("rep.firmware"), esc(r.firmware || t("common.unknown"))],
        [t("rep.rootAccess"), esc(r.root ? `${t("rep.rootConfirmed")}: ${r.identity}` : t("common.no"))],
        [t("rep.transport"), esc(`${r.transport}, ${r.router_ip}`)],
        ...(untested ? [[t("rep.warnings"), esc(t("rep.untestedFirmwareWarn"))]] : []),
        ...(nordicB14 ? [[t("rep.modemNote"), t("rep.nordicB14Note")]] : []),
      ]);
      box.classList.remove("hidden");
    } else {
      setStatus($("stockRootBadge"), t("status.open"), "muted");
      $("stockRootReport").classList.add("hidden");
    }
    $("btnSupportReport").disabled = st.busy;

    if (st.support_report && st.support_report.markdown) {
      const sr = st.support_report;
      $("supportReportText").textContent = sr.markdown;
      if (sr.issue_url) {
        $("supportReportIssueLink").href = sr.issue_url;
      }
      if (sr.saved_path) {
        $("supportReportSaved").textContent = t("support.savedAs", { path: sr.saved_path });
        $("supportReportSaved").classList.remove("hidden");
      } else {
        $("supportReportSaved").classList.add("hidden");
      }
      $("supportReportCard").classList.remove("hidden");
    } else {
      $("supportReportCard").classList.add("hidden");
    }

    if (st.backup_relay) {
      $("backupRelayBox").classList.remove("hidden");
      $("btnBackupRelayStop").classList.remove("hidden");
      $("backupRelayCmd").textContent = st.backup_relay.shell_cmd;
    } else {
      $("backupRelayBox").classList.add("hidden");
      $("btnBackupRelayStop").classList.add("hidden");
    }

    const audit = st.backup?.audit || st.backup_relay?.audit;
    if (audit) {
      const profile = deviceProfile(audit.device_id || st.backup?.device_id || activeDeviceID);
      const artMTD = profile?.ARTMTD ?? profile?.art_mtd ?? "?";
      const rootfsMTD = audit.rootfs_mtd ?? profile?.RootfsMTD ?? profile?.rootfs_mtd ?? "?";
      const rootfsHasUBI = audit.rootfs_has_ubi ?? audit.mtd17_has_ubi;
      const rootfsHasRawFIT = audit.rootfs_has_raw_fit ?? audit.mtd17_has_raw_fit;
      const ab = $("backupAuditBox");
      ab.className = `report-box ${audit.art_valid && rootfsHasUBI ? "ok" : "warn"}`;
      ab.innerHTML =
        `<div class="report-title">${esc(t("rep.auditTitle"))}</div>` +
        renderKV([
          [t("rep.ubootBanner"), esc(audit.uboot_banner || t("common.unknown"))],
          [
            t("rep.ubootCheck"),
            esc(
              `2012.07: ${yn(audit.is_uboot_2012_07)}, VDFDE_CPE: ${yn(audit.is_vodafone_de)}, bootipq: ${yn(audit.has_bootipq)}`
            ),
          ],
          [`0:ART mtd${artMTD}`, esc(audit.art_valid ? t("rep.artValid") : t("rep.artInvalid"))],
          [t("rep.hwVariant"), esc(audit.hardware_variant)],
          [
            `mtd${rootfsMTD} rootfs`,
            esc(`UBI#: ${yn(rootfsHasUBI)}, ${t("rep.rawFit")}: ${yn(rootfsHasRawFIT)}`),
          ],
          ...(audit.warnings?.length ? [[t("rep.warnings"), esc(audit.warnings.join(" | "))]] : []),
        ]);
      ab.classList.remove("hidden");
    } else {
      $("backupAuditBox").classList.add("hidden");
    }

    renderPartitionGrid(st.backup?.partitions || st.backup_relay?.partitions || {});

    // --- Step 3: Stage 1 ---
    if (g.critical_rollback_hold) {
      setStatus($("stage1Badge"), t(criticalUBIState ? "status.criticalHold" : "status.rollbackFailed"), "text-danger");
    } else if (g.stage1_complete) {
      setStatus($("stage1Badge"), t("status.stage1Done"), "text-ok", true);
    } else if (s1RolledBack) {
      setStatus($("stage1Badge"), t("status.rolledBack"), "text-warn");
    } else if (g.stage1_execute_ready) {
      setStatus($("stage1Badge"), t("status.preflightBadgeOK"), "text-info", true);
    } else {
      setStatus($("stage1Badge"), t("status.open"), "muted");
    }

    $("stage1Prereqs").innerHTML = [
      [g.images_ready, t("s3.prereqImages")],
      [g.backup_ready, t("s3.prereqBackup")],
      [g.stage1_execute_ready, t("s3.prereqPreflight")],
    ]
      .map(
        ([ok, txt]) =>
          `<span class="prereq-item ${ok ? "text-ok" : "muted"}">${ok ? CHECK_SVG : CIRCLE_SVG}<span>${esc(txt)}</span></span>`
      )
      .join("");

    $("btnS1AutoPreflight").disabled = !g.stage1_preflight_ready || st.busy;
    $("btnS1RelayPreflight").disabled = !g.stage1_preflight_ready;
    $("btnS1SSHPreflight").disabled = !g.stage1_preflight_ready || st.busy;
    $("btnS1AutoExecute").disabled = !g.stage1_execute_ready || st.busy;
    $("btnS1RelayExecute").disabled = !g.stage1_execute_ready || st.busy;
    $("btnS1SSHExecute").disabled = !g.stage1_execute_ready || st.busy;
    const rebootReady = g.stage1_complete && g.stage1_reboot_ready && !g.critical_rollback_hold && !st.busy;
    $("btnS1AutoReboot").disabled = !rebootReady;
    $("btnS1SSHReboot").disabled = !rebootReady;

    if (!g.stage1_execute_ready) clearStage1Confirmation();
    if (st.stage1_relay && !st.stage1_relay.done) {
      $("stage1RelayBox").classList.remove("hidden");
      $("stage1RelayTitle").textContent =
        st.stage1_relay.mode === "execute" ? t("s3.relayExecuteTitle") : t("s3.relayPreflightTitle");
      $("stage1RelayCmd").textContent = st.stage1_relay.shell_cmd;
      $("btnS1RelayStop").disabled = st.stage1_relay.mode === "execute" && st.stage1_relay.started;
    } else {
      $("stage1RelayBox").classList.add("hidden");
    }

    renderStage1Box($("stage1PreflightReport"), st.stage1_preflight, t("rep.preflightResult"));
    renderStage1Box($("stage1ExecuteReport"), st.stage1_execute, t("rep.stage1Result"));
    $("stage1RebootCard").classList.toggle("hidden", !rebootReady);

    // --- Step 4: Stage 2 ---
    if (verifiedBoot || pendingInstall || bootNeedsCheck) {
      setStatus($("stage2Badge"), installStatus, verifiedBoot ? "text-ok" : "text-warn", verifiedBoot);
    } else if (st.stage2_result?.flash_initiated) {
      setStatus($("stage2Badge"), t("status.stage2Started"), "text-ok", true);
    } else if (st.stage2_inspect?.ready_for_stage2) {
      setStatus($("stage2Badge"), t("status.ready"), "text-info", true);
    } else {
      setStatus($("stage2Badge"), t("status.open"), "muted");
    }
    $("btnS2Flash").disabled = !g.stage2_flash_ready || st.busy;

    if (!g.stage2_flash_ready) $("s2ConfirmChk").checked = false;

    if (st.stage2_inspect) {
      const i = st.stage2_inspect;
      const box = $("stage2InspectReport");
      box.className = `report-box ${i.ready_for_stage2 ? (i.warnings?.length ? "warn" : "ok") : i.errors?.length ? "danger" : "warn"}`;
      const vols = (i.volumes || [])
        .map((v) => `${v.device}=${v.name} ${v.reserved_ebs} LEBs`)
        .join(", ");
      box.innerHTML = renderKV([
        ["OpenWrt", esc(`${i.openwrt_release || "?"} ${i.openwrt_revision || ""}, ${i.uname}`)],
        [
          t("rep.mode"),
          esc(
            i.is_initramfs
              ? t("rep.modeInitramfs")
              : i.has_overlay
              ? t("rep.modePermanent")
              : t("rep.modeUnknown")
          ),
        ],
        [t("rep.mtdGuard"), esc(i.mtd_valid ? t("rep.mtdGuardOK") : i.mtd_error || t("rep.error"))],
        [
          "UBI0",
          esc(
            `mtd${i.ubi0_mtd_num}, Bad PEBs: ${i.bad_pebs}, ${t("rep.free")}: ${i.avail_lebs} LEBs, ${t("rep.volumes")}: ${vols}`
          ),
        ],
        [t("rep.radios"), esc((i.radios || []).join(", ") || t("rep.noneDetected"))],
        [
          "Snapdragon X24",
          esc(
            `cdc-wdm0: ${yn(i.has_modem_wdm)}, USB ${
              deviceProfile(i.device_id)?.expected_modem_usb || "?"
            }: ${yn(i.modem_usb_match)}`
          ),
        ],
        [t("rep.tmpFree"), esc(`${i.tmp_free_kib} KiB`)],
        ...(i.errors?.length ? [[t("rep.blockers"), esc(i.errors.join(" | "))]] : []),
        ...(i.warnings?.length ? [[t("rep.warnings"), esc(i.warnings.join(" | "))]] : []),
      ]);
      box.classList.remove("hidden");
    } else {
      $("stage2InspectReport").classList.add("hidden");
    }

    if (st.stage2_result) {
      const r = st.stage2_result;
      const box = $("stage2FlashReport");
      const status = verifiedBoot ? t("rep.bootVerified")
        : bootNeedsCheck ? t("rep.bootReview")
        : pendingInstall ? t(r.cleanup_unconfirmed ? "rep.cleanupUnconfirmed" : "rep.unconfirmed")
        : r.message || (r.flash_initiated ? t("rep.started") : t("rep.aborted"));
      box.className = `report-box ${verifiedBoot || installStarted ? "ok" : "danger"}`;
      box.innerHTML = renderKV([
        [t("rep.status"), esc(status)],
        ...(r.openwrt_release ? [["OpenWrt", esc(r.openwrt_release)]] : []),
        [t("rep.imageMd5"), esc(r.image_md5)],
        [t("rep.ubiRootfsRemoved"), esc(r.cleanup_unconfirmed ? t("status.unconfirmed") : yn(r.removed_stock_ubi_rootfs))],
        ...(r.sysupgrade_test_attempted || r.sysupgrade_test_passed
          ? [[t("rep.freeLebs"), esc(String(r.avail_lebs_after_rm))]]
          : []),
        [
          "sysupgrade -T -n",
          esc(r.sysupgrade_test_passed ? t("rep.passed") : r.sysupgrade_test_attempted ? t("rep.failed") : t("rep.notRun")),
        ],
      ]);
      box.classList.remove("hidden");
    } else {
      $("stage2FlashReport").classList.add("hidden");
    }

    // --- Step 5: Post-Install ---
    if (st.post_install) {
      const p = st.post_install;
      setStatus(
        $("postInstallBadge"),
        p.first_boot_pending ? t("status.pending") : postWarnings ? t("status.withWarnings") : p.all_healthy ? t("status.allHealthy") : t("status.checkNeeded"),
        p.all_healthy && !postWarnings ? "text-ok" : "text-warn",
        Boolean(p.all_healthy && !postWarnings)
      );
      const box = $("postInstallReport");
      box.className = `report-box ${p.all_healthy && !p.warnings?.length ? "ok" : "warn"}`;
      const vols = (p.volumes || [])
        .map((v) => `${v.device}=${v.name} ${v.reserved_ebs} LEBs`)
        .join(", ");
      const radios = (p.radios || [])
        .map(
          (r) =>
            `${r.name}: ${r.band || "?"} ${t("rep.channel")} ${r.channel || "?"}, ${t("rep.up")}=${yn(r.up)}, SSID ${(r.ssids || []).join("/") || t("rep.empty")}`
        )
        .join(" | ");
      box.innerHTML = renderKV([
        ["OpenWrt", esc(`${p.openwrt_release || "?"} ${p.openwrt_revision || ""}`)],
        [t("rep.kernel"), esc(p.uname)],
        [t("rep.permOverlay"), esc(p.is_permanent ? p.overlay_summary || t("rep.active") : t("rep.notMounted"))],
        [
          t("rep.ubiLayout"),
          esc(`${p.ubi_layout_ok ? "OK" : t("rep.error")}, Bad PEBs: ${p.bad_pebs}, ${t("rep.volumes")}: ${vols}`),
        ],
        ...(p.device_id !== "mf286d"
          ? [[
              t("rep.multicoreFix"),
              p.multicore_tuning_active
                ? `<span class="text-ok">${esc(t("rep.active"))}</span>`
                : `<span class="text-warn">${esc(t("rep.multicoreNotActive"))}</span>`,
            ]]
          : []),
        [t("rep.radios"), esc(radios || t("rep.notActive"))],
        ["Snapdragon X24", esc(`cdc-wdm0: ${yn(p.has_modem_wdm)}`)],
        [
          t("rep.kernelCrashes"),
          esc(p.dmesg_crashes?.length ? t("rep.foundCount", { n: p.dmesg_crashes.length }) : t("common.none")),
        ],
        ...(p.errors?.length ? [[t("rep.errors"), esc(p.errors.join(" | "))]] : []),
        ...(p.warnings?.length ? [[t("rep.warnings"), esc(p.warnings.join(" | "))]] : []),
      ]);
      box.classList.remove("hidden");
    } else {
      setStatus($("postInstallBadge"), t("status.open"), "muted");
      $("postInstallReport").classList.add("hidden");
    }

    const busyDis = [
      "deviceProfileSelect",
      "btnDownloadInitramfs",
      "btnDownloadSysupgrade",
      "btnBuildASU",
      "btnUploadSysupgrade",
      "btnPathSysupgrade",
      "btnUploadInitramfs",
      "btnPathInitramfs",
      "btnStockProbe",
      "btnBackupAutoStart",
      "btnBackupSSHStart",
      "btnBackupVerifyExisting",
      "btnS2Inspect",
      "btnS2WaitReboot",
      "btnPostVerify",
    ];
    busyDis.forEach((id) => {
      const el = $(id);
      if (el) el.disabled = Boolean(st.busy);
    });
    const changesBlocked = Boolean(st.busy || (st.post_install && !st.post_install.all_healthy) ||
      ((run?.flash_initiated || pendingInstall) && !verifiedBoot));
    $("btnInstallIRQ").disabled = changesBlocked || activeDeviceID === "mf286d";
    $("btnInstallWatchcat").disabled = changesBlocked;
  }

  function renderStage1Box(el, res, title) {
    if (!res) {
      el.classList.add("hidden");
      return;
    }
    const cls =
      res.status === "preflight_ok" || res.status === "stage1_verified_ok"
        ? res.warnings?.length
          ? "warn"
          : "ok"
        : res.status === "rollback_verified_ok"
        ? "warn"
        : "danger";
    el.className = `report-box ${cls}`;
    let guidanceHTML = "";
    if (res.status === "rollback_verified_ok") {
      guidanceHTML =
        `<div class="report-guidance">` +
        `<div class="report-guidance-title">${esc(t("rep.rollbackOkTitle"))}</div>` +
        `${t("rep.rollbackOkSteps")}` +
        `</div>`;
    } else if (res.status === "critical_rollback_failed") {
      guidanceHTML =
        `<div class="report-guidance">` +
        `<div class="report-guidance-title">${esc(t("rep.rollbackFailTitle"))}</div>` +
        `<div>${t("rep.rollbackFailSteps")}</div>` +
        `</div>`;
    } else if (res.status === "critical_ubi_state") {
      guidanceHTML =
        `<div class="report-guidance">` +
        `<div class="report-guidance-title">${esc(t("rep.ubiCriticalTitle"))}</div>` +
        `<div>${t("rep.ubiCriticalSteps")}</div>` +
        `</div>`;
    }
    el.innerHTML =
      `<div class="report-title">${esc(title)}, Exit ${esc(res.exit_code)}</div>` +
      renderKV([
        [t("rep.status"), esc(res.status === "stage1_verified_ok" ? t("status.stage1Done") : res.summary)],
        ...(res.warnings?.length ? [[t("rep.warnings"), esc(res.warnings.join(" | "))]] : []),
        ...(res.stock_fit_magic
          ? [[t("rep.stockMagic"), esc(`${res.stock_fit_magic}, ${t("rep.stockFitFormat")}`)]]
          : []),
        ...(res.stock_backup_md5 ? [[t("rep.ramBackupMd5"), esc(res.stock_backup_md5)]] : []),
        ...(res.verified_md5 ? [[t("rep.readbackMd5"), esc(res.verified_md5)]] : []),
        ...(res.preflight_line ? [["PREFLIGHT_OK", esc(res.preflight_line)]] : []),
        ...(res.verified_line ? [["STAGE1_VERIFIED_OK", esc(res.verified_line)]] : []),
      ]) +
      guidanceHTML +
      (res.raw_output
        ? `<details class="tech-details"><summary>${CHEVRON_SVG}<span>${esc(
            t("rep.routerOutput")
          )}</span></summary><pre class="codebox">${esc(res.raw_output)}</pre></details>`
        : "");
    el.classList.remove("hidden");
  }

  function renderPartitionGrid(partMap) {
    const grid = $("partitionGrid");
    if (!partitionSpecs.length) return;
    grid.innerHTML = partitionSpecs
      .map((spec) => {
        const rec = partMap[spec.partition];
        const ok = Boolean(rec && rec.verified);
        const cls = [
          "part-tile",
          ok ? "verified" : "",
          spec.critical ? "critical" : "",
          spec.expected_name === "rootfs" ? "target" : "",
        ].join(" ");
        const sizeLabel =
          spec.expected_size >= 1048576
            ? `${(spec.expected_size / 1048576).toFixed(0)} MiB`
            : `${Math.round(spec.expected_size / 1024)} KiB`;
        return `<div class="${cls}">
          <div class="p-top"><span>${esc(spec.file.replace(".bin", ""))} · ${esc(spec.expected_name)}</span><span>${ok ? CHECK_SVG : sizeLabel}</span></div>
          <div class="p-sub">${ok ? esc(rec.md5.slice(0, 12) + "…") : esc(spec.is_nand ? "SPI-NAND" : "SPI-NOR")}</div>
        </div>`;
      })
      .join("");
  }

  function getS2SSH() {
    return {
      host: $("s2Host").value.trim() || "192.168.1.1",
      port: Number($("s2Port").value) || 22,
      user: $("s2User").value.trim() || "root",
      password: $("s2Pass").value,
    };
  }

  function connectSSE() {
    if (eventSource) eventSource.close();
    eventSource = new EventSource("/api/events");
    eventSource.addEventListener("open", () => {
      connState = "connected";
      renderConnStatus();
    });
    eventSource.addEventListener("init", (ev) => {
      const data = JSON.parse(ev.data);
      logEntries = data.logs || [];
      renderLogs();
      renderState(data.state);
    });
    eventSource.addEventListener("state", (ev) => {
      renderState(JSON.parse(ev.data));
    });
    eventSource.addEventListener("log", (ev) => {
      appendLog(JSON.parse(ev.data));
    });
    eventSource.addEventListener("error", () => {
      connState = "disconnected";
      renderConnStatus();
    });
  }

  function bindUI() {
    document.querySelectorAll(".lang-btn").forEach((btn) =>
      btn.addEventListener("click", () => setLanguage(btn.dataset.lang))
    );

    document.querySelectorAll(".step-btn").forEach((b) =>
      b.addEventListener("click", () => setStep(b.dataset.step))
    );
    document.querySelectorAll(".next-step-btn").forEach((b) =>
      b.addEventListener("click", () => setStep(b.dataset.goto))
    );

    document.querySelectorAll(".tabs").forEach((tabBar) => {
      tabBar.querySelectorAll(".tab-btn").forEach((btn) => {
        btn.addEventListener("click", () => {
          const target = btn.dataset.tab;
          const card = tabBar.parentElement;
          tabBar.querySelectorAll(".tab-btn").forEach((b) => b.classList.toggle("active", b === btn));
          card.querySelectorAll(":scope > .tab-pane").forEach((pane) => {
            pane.classList.toggle("active", pane.dataset.pane === target);
          });
        });
      });
    });

    document.querySelectorAll(".copy-btn").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const el = $(btn.dataset.copyTarget);
        if (!el) return;
        try {
          await navigator.clipboard.writeText(el.textContent);
          showToast(t("toast.copied"), "ok");
        } catch {
          showToast(t("toast.copyFailed"), "error");
        }
      });
    });

    $("cancelTaskBtn").addEventListener("click", () => apiPost("/api/task/cancel").catch(() => {}));

    $("criticalResetBtn").addEventListener("click", async () => {
      await apiPost("/api/stage1/ack-critical-reset", {
        confirm: $("criticalResetChk").checked,
      }).catch(() => {});
      $("criticalResetChk").checked = false;
    });

    const selectedVersion = () => ($("openwrtVersionInput")?.value || "").trim() || "25.12.6";
    $("deviceProfileSelect").addEventListener("change", () => {
      selectDevice(selectedDevice());
      if (currentState) renderState(currentState);
    });

    // Clear the approval even if validation fails before a new state arrives.
    for (const id of ["btnDownloadSysupgrade", "btnUploadSysupgrade", "btnPathSysupgrade", "btnBuildASU"]) {
      $(id).addEventListener("click", () => {
        clearStage1Confirmation();
        $("s2ConfirmChk").checked = false;
      });
    }
    for (const id of ["btnDownloadInitramfs", "btnUploadInitramfs", "btnPathInitramfs"]) {
      $(id).addEventListener("click", clearStage1Confirmation);
    }
    $("openwrtVersionInput").addEventListener("change", () => {
      clearStage1Confirmation();
      $("s2ConfirmChk").checked = false;
    });

    // Step 1
    $("btnDownloadInitramfs").addEventListener("click", () =>
      apiPost("/api/images/download-initramfs", { version: selectedVersion(), device_id: selectedDevice() }).catch(() => {})
    );
    $("btnDownloadSysupgrade").addEventListener("click", () =>
      apiPost("/api/images/download-sysupgrade", { version: selectedVersion(), device_id: selectedDevice() }).catch(() => {})
    );
    $("uploadInitramfsInput").addEventListener("change", () =>
      updateFilePickerLabel("uploadInitramfsInput", "uploadInitramfsName")
    );
    $("btnUploadInitramfs").addEventListener("click", async () => {
      const f = $("uploadInitramfsInput").files?.[0];
      if (!f) return showToast(t("toast.pickItb"), "error");
      await apiUpload("/api/images/upload?kind=initramfs&device_id=" + selectedDevice(), f).catch(() => {});
    });
    $("btnPathInitramfs").addEventListener("click", () =>
      apiPost("/api/images/select-path", {
        device_id: selectedDevice(),
        kind: "initramfs",
        path: $("pathInitramfsInput").value,
      }).catch(() => {})
    );
    $("uploadSysupgradeInput").addEventListener("change", () =>
      updateFilePickerLabel("uploadSysupgradeInput", "uploadSysupgradeName")
    );
    $("btnUploadSysupgrade").addEventListener("click", async () => {
      const f = $("uploadSysupgradeInput").files?.[0];
      if (!f) return showToast(t("toast.pickSysupgrade"), "error");
      await apiUpload("/api/images/upload?kind=sysupgrade&device_id=" + selectedDevice(), f).catch(() => {});
    });
    $("btnPathSysupgrade").addEventListener("click", () =>
      apiPost("/api/images/select-path", {
        device_id: selectedDevice(),
        kind: "sysupgrade",
        path: $("pathSysupgradeInput").value,
      }).catch(() => {})
    );

    const readWifiCfg = () => ({
      hostname: $("wifiHostname").value,
      country: $("wifiCountry").value,
      ssid_2g: $("wifiSSID2G").value,
      ssid_5g: $("wifiSSID5G").value,
      wpa2_key: $("wifiWPA2Key").value,
      enable_multicore_tuning: $("wifiMultiCoreChk").checked,
    });
    $("btnBuildASU").addEventListener("click", () =>
      apiPost("/api/images/build-asu", { version: selectedVersion(), device_id: selectedDevice(), wifi: readWifiCfg() }).catch(() => {})
    );
    $("btnRenderDefaults").addEventListener("click", async () => {
      try {
        const id = selectedDevice();
        const defaults = await apiPost("/api/images/render-defaults", {
          ...readWifiCfg(),
          version: selectedVersion(),
          device_id: id,
        });
        if (id !== selectedDevice()) return;
        renderedDefaultsData = defaults;
        renderDefaultsBox();
      } catch {}
    });

    // Step 2
    const detectIP = async (routerInputId, localInputId) => {
      const target = $(routerInputId).value.trim() || "192.168.0.1";
      const r = await fetch(`/api/network/detect-ip?target=${encodeURIComponent(target)}`, {
        headers: { "X-UI-Lang": currentLang },
      });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) return showToast(d.error || t("toast.detectFailed"), "error");
      $(localInputId).value = d.local_ip;
      showToast(t("toast.detectedIP", { ip: d.local_ip }), "ok");
    };
    const getStockConn = (routerId, localId) => ({
      router_ip: $(routerId).value.trim() || "192.168.0.1",
      local_ip: $(localId).value.trim(),
    });
    $("btnStockProbe").addEventListener("click", () =>
      apiPost("/api/stock/probe", getStockConn("backupRouterIP", "backupLocalIP")).catch(() => {})
    );
    $("btnSupportReport").addEventListener("click", () =>
      apiPost("/api/stock/support-report", getStockConn("backupRouterIP", "backupLocalIP")).catch(() => {})
    );
    $("btnBackupAutoStart").addEventListener("click", () =>
      apiPost("/api/backup/auto/start", {
        ...getStockConn("backupRouterIP", "backupLocalIP"),
        dir: $("backupDirInput").value.trim(),
        device_id: selectedDevice(),
      }).catch(() => {})
    );
    $("btnDetectBackupIP").addEventListener("click", () => detectIP("backupRouterIP", "backupLocalIP"));
    $("btnBackupRelayStart").addEventListener("click", () =>
      apiPost("/api/backup/relay/start", {
        local_ip: $("backupLocalIP").value.trim(),
        router_ip: $("backupRouterIP").value.trim() || "192.168.0.1",
        dir: $("backupDirInput").value.trim(),
        device_id: selectedDevice(),
      }).catch(() => {})
    );
    $("btnBackupRelayStop").addEventListener("click", () => apiPost("/api/backup/relay/stop").catch(() => {}));
    $("btnBackupSSHStart").addEventListener("click", () =>
      apiPost("/api/backup/ssh/start", {
        host: $("backupSSHHost").value.trim() || "192.168.0.1",
        port: Number($("backupSSHPort").value) || 22,
        user: $("backupSSHUser").value.trim() || "root",
        password: $("backupSSHPass").value,
        dir: $("backupDirInput").value.trim(),
      }).catch(() => {})
    );
    $("btnBackupVerifyExisting").addEventListener("click", () =>
      apiPost("/api/backup/verify-existing", { device_id: selectedDevice(), dir: $("backupDirInput").value.trim() }).catch(() => {})
    );

    // Step 3
    $("btnDetectS1IP").addEventListener("click", () => detectIP("s1RouterIP", "s1LocalIP"));
    $("btnS1AutoPreflight").addEventListener("click", () =>
      apiPost("/api/stage1/auto/run", {
        device_id: selectedDevice(),
        ...getStockConn("s1RouterIP", "s1LocalIP"),
        mode: "preflight",
      }).catch(() => {})
    );
    $("btnS1AutoExecute").addEventListener("click", () =>
      apiPost("/api/stage1/auto/run", {
        device_id: selectedDevice(),
        ...getStockConn("s1RouterIP", "s1LocalIP"),
        mode: "execute",
        image_sha256: currentState?.initramfs?.sha256,
        sysupgrade_sha256: currentState?.sysupgrade?.sha256,
        confirm: $("s1AutoConfirmChk").checked,
      }).catch(() => {})
    );
    $("btnS1RelayPreflight").addEventListener("click", () =>
      apiPost("/api/stage1/relay/start", {
        device_id: selectedDevice(),
        mode: "preflight",
        local_ip: $("s1LocalIP").value.trim(),
        router_ip: $("s1RouterIP").value.trim() || "192.168.0.1",
      }).catch(() => {})
    );
    $("btnS1RelayExecute").addEventListener("click", () =>
      apiPost("/api/stage1/relay/start", {
        device_id: selectedDevice(),
        mode: "execute",
        image_sha256: currentState?.initramfs?.sha256,
        sysupgrade_sha256: currentState?.sysupgrade?.sha256,
        local_ip: $("s1LocalIP").value.trim(),
        router_ip: $("s1RouterIP").value.trim() || "192.168.0.1",
        confirm: $("s1RelayConfirmChk").checked,
      }).catch(() => {})
    );
    $("btnS1RelayStop").addEventListener("click", () => apiPost("/api/stage1/relay/stop").catch(() => {}));

    const getS1SSH = () => ({
      host: $("s1SSHHost").value.trim() || "192.168.0.1",
      port: Number($("s1SSHPort").value) || 22,
      user: $("s1SSHUser").value.trim() || "root",
      password: $("s1SSHPass").value,
    });
    $("btnS1SSHPreflight").addEventListener("click", () =>
      apiPost("/api/stage1/ssh/run", { ...getS1SSH(), device_id: selectedDevice(), mode: "preflight" }).catch(() => {})
    );
    $("btnS1SSHExecute").addEventListener("click", () =>
      apiPost("/api/stage1/ssh/run", {
        device_id: selectedDevice(),
        ...getS1SSH(),
        mode: "execute",
        image_sha256: currentState?.initramfs?.sha256,
        sysupgrade_sha256: currentState?.sysupgrade?.sha256,
        confirm: $("s1SSHConfirmChk").checked,
      }).catch(() => {})
    );
    $("btnS1AutoReboot").addEventListener("click", async () => {
      if (!confirm(t("s3.autoRebootConfirm"))) return;
      await apiPost("/api/stage1/auto/reboot", {
        ...getStockConn("s1RouterIP", "s1LocalIP"),
        confirm_reboot: true,
      }).catch(() => {});
    });
    $("btnS1SSHReboot").addEventListener("click", async () => {
      if (!confirm(t("s3.rebootConfirm"))) return;
      await apiPost("/api/stage1/ssh/reboot", { ...getS1SSH(), confirm_reboot: true }).catch(() => {});
    });

    // Step 4
    $("btnS2Inspect").addEventListener("click", () =>
      apiPost("/api/stage2/inspect", getS2SSH()).catch(() => {})
    );
    $("btnS2Flash").addEventListener("click", () =>
      apiPost("/api/stage2/flash", {
        device_id: selectedDevice(),
        ...getS2SSH(),
        image_sha256: currentState?.sysupgrade?.sha256,
        confirm: $("s2ConfirmChk").checked,
      }).catch(() => {})
    );
    $("btnS2WaitReboot").addEventListener("click", () =>
      apiPost("/api/stage2/wait-reboot", {
        ...getS2SSH(),
        initial_delay_s: 30,
        timeout_s: 180,
      }).catch(() => {})
    );

    // Step 5
    $("btnPostVerify").addEventListener("click", () =>
      apiPost("/api/postinstall/verify", getS2SSH()).catch(() => {})
    );
    $("btnInstallIRQ").addEventListener("click", () =>
      apiPost("/api/postinstall/install-irq-tuning", getS2SSH()).catch(() => {})
    );
    $("btnInstallWatchcat").addEventListener("click", () =>
      apiPost("/api/postinstall/install-watchcat-helper", getS2SSH()).catch(() => {})
    );

    $("btnToggleLogs").addEventListener("click", () => {
      $("logStream").classList.toggle("collapsed");
      updateLogToggleText();
    });
    $("btnCopyLogs").addEventListener("click", async () => {
      const txt = logEntries.map((e) => `${e.time} [${e.level}] [${e.step}] ${e.message}`).join("\n");
      try {
        await navigator.clipboard.writeText(txt);
        showToast(t("toast.logsCopied"), "ok");
      } catch {
        showToast(t("toast.logsCopyFailed"), "error");
      }
    });
  }

  async function init() {
    applyI18n();
    bindUI();
    try {
      const r = await fetch("/api/state");
      const data = await r.json();
      deviceProfiles = data.device_profiles || [];
      partitionSpecs = data.partitions || [];
      const st = data.state;
      selectDevice(
        st.initramfs?.device_id ||
        st.sysupgrade?.device_id ||
        st.backup?.device_id ||
        st.stage2_inspect?.device_id ||
        st.post_install?.device_id ||
        st.stock_root?.device_id ||
        "mf289f"
      );
      logEntries = data.logs || [];
      renderLogs();
      renderState(data.state);
    } catch (e) {
      showToast(t("toast.initFailed"), "error");
    }
    connectSSE();
  }

  init();
})();
