# FileDO - Prüfen Sie Ihren Speicher, bevor Sie ihm vertrauen

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/SerZhyAle/FileDO)](https://goreportcard.com/report/github.com/SerZhyAle/FileDO)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Windows](https://img.shields.io/badge/Platform-Windows-lightgrey.svg)](https://github.com/SerZhyAle/FileDO)

**All-in-one-Speicherwerkzeug: Test auf gefälschte Kapazität • Geschwindigkeitstest • FileDO Commander • Duplikate finden • Ordner vergleichen • Freien Speicher löschen • Dateien mit Passwort schützen • Virtuelle Datenträger • Skripte & Agenten (JSON CLI)**

![Das FileDO-Fenster auf der Seite des Kapazitätstests](msix/screenshots/capacity-de.png)

![FileDO bei der Arbeit: ein Geschwindigkeitstest eines Laufwerks, dann die Suche nach doppelten Dateien in einem Fotoordner](docs/assets/demo.gif)

*Im Fenster: ein Geschwindigkeitstest eines Laufwerks, dann die doppelten Dateien eines Fotoordners ([MP4](docs/assets/demo.mp4)).*

</div>

---

## Schnellstart

### Häufigste Aufgaben

```bash
# USB/SD-Karte auf Fälschung prüfen
filedo E: test del

# Festplatten-Leistungstest
filedo C: speed 100

# Freien Speicherplatz überschreiben
filedo D: fill 1000 del

# Duplikate suchen und verwalten
filedo C: check-duplicates
filedo D:\Photos cd old del

# Kopieren mit Fortschrittsanzeige
filedo folder C:\Source copy D:\Backup
filedo device E: copy F:\Archive
# Erst den Baum zählen, für eine genaue Restzeit (sonst beginnt das Kopieren mit der ersten Datei)
filedo folder C:\Source copy D:\Backup --precount
# Lokale Prüfpunkte für große Dateien (ab 16 MB) 7 Tage behalten und unterbrochene Kopien fortsetzen
filedo copy D:\BigArchive.zip E:\Backup --resume

# Schnelle Ordnerreinigung
filedo folder C:\Temp wipe
filedo folder D:\Cache w

# Festplatten-Informationen anzeigen
filedo C: info
```

### Lese-Check (check)

`filedo check <Ordner>` liest die Dateien und markiert eine Datei als beschädigt, die langsam (> 2,0 s) oder mit einem Gerätefehler gelesen wird. Die Listen beschädigter und gut gelesener Dateien liegen in `%LOCALAPPDATA%\FileDO\state` und benennen eine Datei über Pfad, Größe, Änderungszeit sowie das Volume und die Datei, auf denen sie erfasst wurde: eine geänderte Datei oder eine Kopie unter demselben Pfad auf einer anderen Karte mit demselben Laufwerksbuchstaben wird erneut gelesen; Einträge älterer Versionen ohne Volume gelten nicht. Eine reine Online-Datei (ein Platzhalter von OneDrive oder einer anderen Cloud, oder eine Offline-Datei) wird nie geöffnet - weder beim Durchlauf noch wenn genau sie geprüft wird -, also wird nichts heruntergeladen. Sie zählt als `not-read(online-only)`, wird nie als beschädigt erfasst und macht den Lauf zu „konnte nicht prüfen“ (Code 2), sofern keine beschädigte Datei gefunden wurde (Code 1).

### CHECK: CLI-Flags (Flags haben Vorrang vor Umgebungsvariablen)

Flags entsprechen den Umgebungsvariablen `FILEDO_CHECK_*` und haben Vorrang. Verwenden Sie sie nach `check <path>`.

- Allgemein
	- `--threshold <sec>` (FILEDO_CHECK_THRESHOLD_SECONDS)
	- `--warmup <sec>` (FILEDO_CHECK_WARMUP_SECONDS)
	- `--warmup-idle <sec>` (FILEDO_CHECK_WARMUP_IDLE_RESET_SECONDS)
	- `--workers <int>` (FILEDO_CHECK_WORKERS)
	- `--buf-kb <int>` (FILEDO_CHECK_BUF_KB)
	- `--mode quick|balanced|deep` (FILEDO_CHECK_MODE)
	- `--balanced-min-mb <int>` (FILEDO_CHECK_BALANCED_MIN_MB)
	- `--min-mb <float>` / `--max-mb <float>` (FILEDO_CHECK_MIN_MB / FILEDO_CHECK_MAX_MB)
	- `--include-ext ".jpg,.png"` / `--exclude-ext ".bak,.tmp"` (FILEDO_CHECK_INCLUDE_EXT / FILEDO_CHECK_EXCLUDE_EXT)
- Grenzen
	- `--max-files <int>` (FILEDO_CHECK_MAX_FILES)
	- `--max-seconds <float>` (FILEDO_CHECK_MAX_DURATION_SEC)
	- `--max-duration <dur>` (FILEDO_CHECK_MAX_DURATION) - nach diesem Zeitbudget (500ms, 30s, 1h30m) anhalten und ehrlich mit „nicht bewiesen“ und den Teilzahlen enden
	- `--precount` / `--no-precount` (FILEDO_CHECK_PRECOUNT)
- Verhalten und Ausgabe
	- `--dry-run` (FILEDO_CHECK_DRYRUN)
	- `--verbose` (FILEDO_CHECK_VERBOSE)
	- `--quiet` (FILEDO_CHECK_QUIET)
	- `--resume` (FILEDO_CHECK_RESUME) - fortsetzen: Dateien überspringen, die ein früherer Lauf bereits fehlerfrei gelesen hat (Liste guter Dateien)
	- `--reset` (FILEDO_CHECK_RESET) - die Liste guter Dateien früherer Läufe verwerfen und alle Dateien neu lesen
- Berichte
	- `--report csv|json` (FILEDO_CHECK_REPORT)
	- `--report-file <path>` (FILEDO_CHECK_REPORT_FILE)
- Cache guter Dateien
	- `--good-list <path>` (FILEDO_CHECK_GOODLIST)
- HDD-freundliche Ein-/Ausgabe (ein Leser + adaptive Drosselung)
	- `--single-reader auto|on|off` (FILEDO_CHECK_SINGLE_READER)
	- `--ewma-alpha <float>` (FILEDO_CHECK_EWMA_ALPHA)
	- `--ewma-high-frac <float>` (FILEDO_CHECK_EWMA_HIGH_FRAC)
	- `--ewma-low-frac <float>` (FILEDO_CHECK_EWMA_LOW_FRAC)
	- `--max-sleep-ms <int>` (FILEDO_CHECK_MAX_SLEEP_MS)
	- `--sleep-step-ms <int>` (FILEDO_CHECK_SLEEP_STEP_MS)
	- `--hdd-sleep-ms <int>` (FILEDO_CHECK_HDD_SLEEP_MS) - feste Pause nach jeder Datei und für jeden Leser

Beispiele:

```bash
# Ausgewogener Modus, Leserzahl und Vorabzählung für die ETA
filedo check D:\Data --mode balanced --workers 6 --threshold 1.8 --precount

# Einen Leser und adaptive Drosselung für HDD/USB erzwingen
filedo check F:\Photos --single-reader on --ewma-alpha 0.2 --max-sleep-ms 250

# Nach Erweiterungen filtern, Dateien begrenzen und CSV-Bericht speichern
filedo check D:\Media --include-ext .jpg,.png --max-files 1000 --report csv --report-file D:\rep.csv

# Eigene Liste guter Dateien und stille Ausgabe verwenden
filedo check D:\Data --good-list D:\check_files.list --quiet
```

- Einmalige Aufwärmzeit bis zu 10.0 s vor dem ersten Lesevorgang (Anlauf des Laufwerks)
- Die Listen beschädigter und guter Dateien liegen in `%LOCALAPPDATA%\FileDO\state` (nie neben Ihren Dateien) und benennen jede Datei nach Pfad, Größe und Änderungszeit, sodass eine geänderte Datei erneut gelesen wird; copy hat eine eigene Ausschlussliste
- Eine Datei auf der Liste beschädigter Dateien wird ohne erneutes Lesen wieder als beschädigt gemeldet (Code 1); eine gesperrte oder unlesbare Datei oder ein Ordner bedeutet „konnte nicht prüfen“ (Code 2), nicht „beschädigt“; parallele Leser und Ctrl+C werden unterstützt
- Eine reine Online-Datei (OneDrive- oder anderer Cloud-Platzhalter oder eine Offline-Datei) wird nicht geöffnet oder heruntergeladen; `not-read(online-only)` bedeutet „konnte nicht prüfen“ (Code 2), sofern keine beschädigte Datei gefunden wurde (Code 1)

### Installation

#### Variante 1 - winget

```powershell
winget install SerZhyAle.FileDO
```

Installiert die Kommandozeilenwerkzeuge (`filedo`, `filedo_check`, `filedo_fill`, `filedo_test`) und das grafische Fenster `filedo_win` (eine Seite je Aufgabe) und nimmt sie in den `PATH` auf.

Auch im [Microsoft Store](https://apps.microsoft.com/detail/9PH1LPCMRG83) erhältlich - dieselben Werkzeuge, Installation und Updates übernimmt der Store.

Oder mit [Scoop](https://scoop.sh), aus dem eigenen Bucket des Autors:

```powershell
scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket
scoop install serzhyale/filedo
```

Scoop installiert dieselben Werkzeuge aus dem ZIP des Releases, nimmt alle fünf in seinen `PATH` auf und legt für das Fenster einen Startmenü-Eintrag **FileDO** an; `scoop update filedo` aktualisiert, `scoop uninstall filedo` entfernt es.

#### Variante 2 - Installationsprogramm (Setup-EXE)

`FileDO-<Version>-setup.exe` aus den [Releases](https://github.com/SerZhyAle/FileDO/releases/latest) herunterladen und ausführen. Erst damit wird FileDO ein gewöhnliches Windows-Programm und nicht bloß ein Ordner voller Programmdateien:

- legt die Dateien nach `C:\Program Files\FileDO` und nimmt `filedo` in den System-`PATH` auf;
- erstellt einen **Startmenü-Eintrag** und ein **Desktop-Symbol** für das FileDO-Fenster (`filedo_win.exe`) und einen zweiten Startmenü-Eintrag, **FileDO Disk Manager**, der die Datenträgerverwaltung gleich öffnet (`filedo_win.exe --disks`);
- registriert die **Explorer-Integration**: eine Gruppe `File DO..` im Kontextmenü von Dateien und Ordnern - Secure (Original behalten, löschen oder überschreiben, oder ein zufälliger Containername), Unsecure (optional den Container löschen oder die wiederhergestellte Datei sofort starten), Wipe this file, Check this file, Info - dazu den Dokumenttyp `.fd-sec` mit eigenem Symbol: der Doppelklick ist genau der Eintrag Unsecure and start: eine Konsole fragt dort das Kennwort ab, stellt das Original unter seinem echten Namen in `%LOCALAPPDATA%\FileDO\reveal` wieder her - einem Ordner, den nur dieses Konto und das System lesen können -, übergibt es dem Programm, dem seine echte Erweiterung gehört, und entfernt diese Kopie wieder, sobald das Konsolenfenster geschlossen wird. Unter Windows 11 registriert das Installationsprogramm das übersetzte Explorer-Menü auf oberster Ebene (Einträge zum Wiederherstellen erscheinen nur bei `.fd-sec`-Containern, und **Open in FileDO Commander** erscheint bei installiertem Commander für Ordner, Ordnerhintergrund und Laufwerke; bei Ordnern fasst Windows 11 beide Einträge unter `FileDO` zusammen), ohne Entwicklermodus und ohne benutzerdefiniertes Stammzertifikat; bei installierter Store-Version wird dies übersprungen, um Duplikate zu vermeiden, und bei eingeschränkten, nicht erhöhten oder `SYSTEM`-Installationen bleibt der klassische Rückfall unter *Weitere Optionen anzeigen* erhalten;
- registriert den **Dateityp `.fdd` der Datenträger-Container** (Feature *Disk container files (.fdd)*): ein eigenes Symbol, einen Doppelklick, der das FileDO-Fenster öffnet und den virtuellen Datenträger einbindet, und *Mount read-only* und *Unmount* im Kontextmenü - siehe den Abschnitt *Virtuelle Datenträger* weiter unten.

Das Installationsprogramm ist nicht code-signiert; deshalb zeigt Windows beim ersten Start möglicherweise *Der Computer wurde durch Windows geschützt* und fragt danach nach Administratorrechten. Die SHA256 vergleichen (die `.sha256`-Datei liegt neben dem Download; `certutil -hashfile FileDO-<Version>-setup.exe SHA256`) und dann *Weitere Informationen* und *Trotzdem ausführen* wählen. Warum die Warnung erscheint, wofür die Administratorrechte verwendet werden und was FileDO niemals tut: [Windows warned you about FileDO](https://serzhyale.github.io/FileDO/guides/install-trust.html) (Seite auf EN/RU/UA).

Die drei letzten Punkte sind Features, die sich auf der Seite „Choose what to install" abwählen und später über **Ändern** in „Apps & Features" ein- oder ausschalten lassen. Unbeaufsichtigt:

```powershell
FileDO-<Version>-setup.exe /quiet
FileDO-<Version>-setup.exe /uninstall
```

Dasselbe Release veröffentlicht auch die blanke `FileDO-<Version>-windows-x64.msi` - genau diese Datei steckt in der Setup-EXE - für Verteilwerkzeuge, die Paket und Feature-Namen direkt brauchen:

```powershell
msiexec /i FileDO-<Version>-windows-x64.msi /qn ADDLOCAL=Main,ExplorerIntegration,DiskContainerIntegration,DesktopShortcut
msiexec /i FileDO-<Version>-windows-x64.msi /qn ADDLOCAL=Main   # ohne Explorer-Einträge, ohne .fdd-Typ, ohne Desktop-Symbol
```

Das Deinstallieren entfernt alles, was das Installationsprogramm geschrieben hat, die Registrierungseinträge eingeschlossen.

#### Variante 3 - Microsoft Store (MSIX)

Ein Paket, drei Einstiege: die anklickbare Kachel **FileDO**, die Kachel des Dateimanagers **FileDO Commander** (auch `filedo_commander`) und der Befehl `filedo` im `PATH`. Unter Windows 11 bringt die Store-Version das Explorer-Kontextmenü auf oberster Ebene mit übersetzten Einträgen mit (über einen paketierten Explorer-Befehl in einem COM-Surrogat): `File DO..` für Dateien und Ordner (Einträge zum Wiederherstellen erscheinen nur bei `.fd-sec`-Containern) und **Open in FileDO Commander** für Ordner, Ordnerhintergrund und Laufwerke; bei Ordnern fasst Windows 11 beide Einträge unter `FileDO` zusammen. Den Dateityp `.fd-sec` beansprucht sie **auch**: ein Doppelklick auf einen Container öffnet das FileDO-Fenster auf der Seite *Geheime Datei öffnen* mit diesem Container bereits ausgewählt, und dort wird nach dem Passwort gefragt. Auch den Typ `.fdd` beansprucht sie, jedoch ohne Einbinde-Menüeinträge, da die Store-Version keine virtuellen Datenträger einbinden kann: ein Doppelklick öffnet das FileDO-Fenster auf diesem Container, wo er sich lesen, prüfen und exportieren lässt - siehe den Abschnitt *Virtuelle Datenträger* weiter unten.

#### Variante 4 - Manueller Download

1. **Herunterladen**: `FileDO-<Version>-windows-x64.zip` aus den Releases beziehen und beliebig entpacken. Lassen Sie alle entpackten Dateien zusammen: Das Fenster und Commander nutzen gemeinsam die .NET-Laufzeitdateien, die neben ihnen liegen.
2. **GUI**: `filedo_win.exe` liegt im Archiv - neben `filedo.exe` starten
3. **Ausführung**: Über Kommandozeile oder GUI starten

#### Explorer-Integration ohne Installationsprogramm

winget, Scoop, das portable Archiv und `go install` führen kein Installationsprogramm aus und registrieren deshalb nichts. Dieselbe Gruppe und derselbe Dokumenttyp lassen sich selbst anfordern - und ebenso zurücknehmen:

```powershell
filedo fdsec register              # für diesen Benutzer
filedo fdsec register -all-users   # für den ganzen Rechner (erhöhte Konsole nötig)
filedo fdsec unregister            # entfernt genau das Geschriebene
```

FileDO entfernt nur, was es selbst markiert hat: ein Dokumenttyp, der inzwischen einem anderen Programm gehört, bleibt unangetastet, und wer `.fd-sec` vor FileDO besaß, bekommt es zurück. Einträge über `fdsec register` bleiben klassisch und stehen unter Windows 11 unter *Weitere Optionen anzeigen*.

#### FileDO Service (optional)

`filedoserv` indiziert Ihre lokalen Datenträger, sodass `list` und `sizes` sofort antworten. Er ist ein eigenes `FileDOServ-<Version>-x64.msi` in den Releases auf GitHub (nur Windows x64, Administratorrechte nötig, ein zugelassenes Konto, nicht codesigniert) und gehört zu keinem FileDO-Paket, weder zu winget noch zum Store. [Anleitung](https://serzhyale.github.io/FileDO/de/guides/filedoserv.html).

---

## Hauptoperationen

<table>
<tr>
<td width="50%">

### Geräte-Tests

Anleitung: [Speicher prüfen](https://serzhyale.github.io/FileDO/de/guides/check-storage.html).

```bash
# Informationen
filedo C: info
filedo D: short

# Fake-Kapazität-Erkennung
filedo E: test
filedo F: test del

# Leistungstest
filedo C: speed 100
filedo D: speed max
```

</td>
<td width="50%">

### Datei- und Ordner-Operationen

Anleitungen: [Duplikate, Kopieren, Vergleichen](https://serzhyale.github.io/FileDO/de/guides/files-and-copies.html) und [Löschen und Überschreiben](https://serzhyale.github.io/FileDO/de/guides/erase.html).

```bash
# Ordner-Analyse
filedo C:\temp info
filedo . short

# Leistungstest
filedo C:\data speed 100
filedo folder . speed max

# Netzwerk-Operationen
filedo \\server\share test
filedo network \\nas\backup speed 100

# Stapelverarbeitung
filedo from commands.txt
filedo batch script.lst

# Bereinigung
filedo C:\temp clean
```

</td>
</tr>
</table>

---

## Geheime Dateien (`.fd-sec`)

Anleitung: [Geheime Dateien](https://serzhyale.github.io/FileDO/de/guides/fd-sec-containers.html).

Eine Datei - oder ein Ordner, sein ganzer Baum - geht in einen Container, hinter ein Passwort, und kommt
wieder heraus - von der Befehlszeile, aus dem Explorer-Menü oder von den Seiten der Gruppe **Schützen**
im Fenster. Der wahre Name des Originals, seine tatsächliche Größe und seine Zeitstempel sind darin
versiegelt, bei einem Ordner auch Pfad, Größe und Zeitstempel jedes Eintrags; der Container selbst
verrät nur seine eigene Größe, seinen sichtbaren Namen und seine Zeitstempel (`rename` erzeugt einen
namenlosen Datenblock). Auf der Platte ist ein Ordner-Container von einem Datei-Container nicht zu
unterscheiden.

```bash
# Einpacken (das Passwort wird zweimal abgefragt, ohne Anzeige)
filedo report.docx secure

# Einpacken und das Original loswerden - wiederherstellbar und die härtere Art
filedo report.docx secure del p:hunter2
filedo report.docx secure wipe p:hunter2

# Unter dem versiegelten Namen oder in diesen Ordner zurückholen
filedo report.fd-sec unsecure
filedo report.fd-sec unsecure here

# Im zugehörigen Programm öffnen, ohne auszupacken
filedo report.fd-sec reveal

# Ein Ordner wird genauso zu einer Datei und kommt als ganzer Baum zurück
filedo "Steuer 2025" secure
filedo "Steuer 2025.fd-sec" unsecure to D:\Restored

# Die leise Suite: ein härterer Schlüssel, keine Spur von Ausrichtung - aber nur FileDO öffnet sie
filedo report.docx secure suite2
```

Ein Ordner wird vollständig eingepackt - leere Unterordner eingeschlossen - und vollständig
wiederhergestellt: zuerst in einen frischen temporären Ordner, an seinen Platz verschoben erst, nachdem
jede Datei geprüft ist, und nie in oder über einen Ordner, der schon existiert (mit `-y` unter einem Namen
mit Zahlensuffix). Ein Ordner mit einer Junction, einer symbolischen Verknüpfung oder einem
Bereitstellungspunkt wird abgelehnt statt verfolgt. `del` und `wipe` entfernen den Originalbaum erst,
nachdem der Container zurückgelesen wurde, und nur, wenn sich der Ordner seit dem Einpacken nicht geändert
hat. `reveal` öffnet eine Datei, lehnt einen Ordner-Container also ab und verweist auf `unsecure`.

`suite2` versiegelt eine Datei (keinen Ordner) mit Suite 2 statt der Standard-Suite 1: ein mit Pepper
gefalteter Argon2id-Schlüssel mit 256 MiB und XChaCha20-Poly1305 in 64-KiB-Frames, sodass die Datei ab dem
ersten Byte Rauschen ist, ohne auch nur das 512-Byte-Clusterlängenmuster von Suite 1. Sie bewahrt den wahren
Namen, die tatsächliche Größe und den Zeitpunkt der Verschlüsselung, aber nicht die eigenen Zeitstempel des
Originals - die wiederhergestellte Datei erhält die aktuelle Zeit. Nur FileDO ab dieser Version öffnet sie:
ältere FileDO-Builds melden sie als beschädigt oder als falsches Passwort, und FastMediaSorter-Apps können
sie nicht öffnen, deshalb bleibt Suite 1 der Standard. `unsecure`, `reveal`, `fdsec info` und `fdsec verify`
erkennen die Suite selbst; sonst ändert sich nichts, und ein leeres Passwort bleibt reine Verschleierung.

Fünf Dinge klar gesagt, denn eine Sicherheitsfunktion, die sich überschätzt, ist schlimmer als gar keine:

- **Ein leeres Passwort ist nur Verschleierung - keine Geheimhaltung.** Es wird angenommen, und jede
  Oberfläche, die ein Passwort entgegennimmt, sagt schon beim Tippen, was es wert ist.
- **`wipe` senkt die Chancen auf Wiederherstellung und verspricht nichts.** Auf SSDs und auf
  Copy-on-Write- oder journalisierenden Dateisystemen garantiert das Überschreiben an Ort und Stelle
  nicht, dass die alten Blöcke weg sind.
- **`wipe` überschreibt nie eine Datei, die noch einen weiteren Hardlink hat.** Das Überschreiben an Ort
  und Stelle erreicht jeden Namen der Datei; deshalb bleibt das Original erhalten, und der Lauf sagt es.
  Entfernen Sie zuerst die überzähligen Links oder nehmen Sie `del`.
- **Eine geöffnete Kopie liegt in `%LOCALAPPDATA%\FileDO\reveal`**, schreibgeschützt und nur für dieses
  Konto und das System lesbar. Sie verschwindet, wenn Sie es sagen, oder wenn das öffnende Programm sie
  freigibt.
- **`unsecure start` - also der Doppelklick - legt seine Kopie in denselben geschützten Ordner**, nicht
  neben den Container, und entfernt sie beim Schließen des Konsolenfensters. Diese Kopie ist Ihre eigene
  Datei und keine schreibgeschützte Ansicht; hat das Programm sie in diesem Moment noch offen, räumt der
  nächste FileDO-Start sie weg. Dauerhaft zurück holt die Datei das schlichte `unsecure`.
- **Nach einem Stromausfall bleibt diese Kopie bis zum nächsten FileDO-Start liegen**, der sie entfernt.
  Sonst tut es nichts.

Es gibt keinen Wiederherstellungsschlüssel: ein vergessenes Passwort ist eine verlorene Datei. Das
Original bleibt erhalten, bis Sie es entfernen lassen, und nichts wird gelöscht, bevor der Container
geschrieben, zurückgelesen und geprüft ist. Programme und Skripte werden nie aus einem Container
gestartet - sie werden ausgepackt und ihr Ort wird angezeigt.

Im Fenster trägt die Gruppe **Schützen** dieselben drei Operationen als Seiten: das Passwort ist
verdeckt, wird beim Einpacken zweimal getippt und `filedo.exe` unsichtbar übergeben - es erreicht keine
Befehlszeile, keinen Laufbericht und keine Verlaufsdatei. Ein Doppelklick auf eine `.fd-sec` öffnet dieses
Fenster nicht - er führt **Unsecure and start** in der Konsole aus, genau wie der gleichnamige
Explorer-Menüeintrag.

---

## Sicherung und Wiederherstellung

Anleitung: [Ein Ordner in einer Sicherungsdatei](https://serzhyale.github.io/FileDO/de/guides/fd-sec-containers.html#backup).

Ein Ordner, ein ganzes Laufwerk oder eine Netzwerkfreigabe wandert in eine Datei - eine gewöhnliche
`.zip`, die jedes ZIP-Programm auf jedem Computer öffnet, oder diese ZIP-Datei, hinter einem Passwort in
einen `.fd-sec`-Container versiegelt - und kommt an ihre alte oder an eine neue Adresse zurück. Vor dem
Einpacken liest FileDO höchstens 10 Sekunden lang eine Stichprobe des Inhalts und wählt die
Kompressionsdichte selbst: Fotos und Videos werden unverändert abgelegt, Texte und Dokumente dichter
gepackt; die gewählte Stufe und die Dauer der Probe werden ausgegeben, und `level <0-9>` nennt die Dichte
stattdessen.

```bash
# D:\Photos-<yyMMddHHmm>.zip neben dem Ordner; jedes ZIP-Programm öffnet sie
filedo backup D:\Photos

# An einen anderen Ort, mit einer Dichte, die Sie nennen
filedo backup D:\Photos to E:\Bak level 9

# In Photos-<yyMMddHHmm>.fd-sec versiegelt (Passwort zweimal abgefragt); keep-zip behält die ZIP-Datei auch
filedo backup D:\Photos sec

# Ein Netzwerkordner genauso; ein ganzes Laufwerk braucht das Wort root und Ihr Ja nach der Größenschätzung
filedo backup \\nas\share\Docs
filedo backup E:\ root

# Ein nummerierter Satz der letzten 7 in E:\Bak: Photos_001.zip .. Photos_007.zip; stehen 7, ersetzt die neue die älteste
filedo backup D:\Photos to E:\Bak gen 7

# Der Satz unter dem Namen aus stem statt dem Ordnernamen, versiegelt: Docs_001.fd-sec ..
filedo backup D:\Photos to E:\Bak gen 7 stem Docs sec

# Aufbewahrung nach Tagen in E:\Bak: Dateien des Satzes älter als 7 Tage entfernen, sobald die neue Kopie geprüft und umbenannt ist
filedo backup D:\Photos to E:\Bak keep-days 7

# Erste Sicherung jedes Monats dauerhaft behalten, mit eigenem stem und versiegelt
filedo backup D:\Photos to E:\Bak stem Docs keep-days 7 keep-monthly sec

# Den Ordner neben dem Archiv oder unter einer anderen Adresse wiederherstellen
filedo restore Photos-2611101530.zip
filedo restore Photos-2611101530.fd-sec to D:\

# Eine gespeicherte Sicherung (normale ZIP oder versiegelt) prüfen, ohne sie zu entpacken oder zu ändern
filedo backup verify Photos-2611101530.zip
filedo backup verify Photos-2611101530.fd-sec

# Eine einfache ZIP-Datei darf einen Paketnamen tragen: lesen, hineinsehen, einen Eintrag entnehmen, Dateien in genannter Reihenfolge hinzufügen
filedo backup D:\Build to E:\Out\app.apks
filedo backup verify E:\Out\app.apks
filedo archive list E:\Out\app.apks
filedo archive extract E:\Out\app.apks --entry base.apk --out D:\Work\base.apk
filedo archive add E:\Out\app.apks D:\Work\extra.apk D:\Work\notes.txt
```

- **Das Ergebnis ist eine Datei namens `<Quelle>-<yyMMddHHmm>`**: der Name des gepackten Ordners (oder
  Laufwerks), ein Bindestrich, dann Jahr, Monat, Tag, Stunde und Minute der Sicherung und `.zip` - oder
  `.fd-sec`, wenn sie versiegelt ist. Die Sicherung von `D:\Photos` am 17. November 2026 um 16:52 heißt
  `Photos-2611171652.zip`. Ohne `to` liegt die Datei neben dem Ordner (die Sicherung eines Laufwerks im
  aktuellen Ordner); `to` nennt einen anderen Ordner oder einen neuen Dateinamen.
- **Die ZIP-Datei speichert den Namen des Ordners, nie seinen Pfad**, sodass eine gewöhnliche Sicherung,
  die Sie weitergeben, nicht zeigt, wie Ihr Datenträger aufgebaut ist. `restore` stellt den Ordner neben
  dem Archiv wieder her; `to <Ordner>` nennt jede andere Adresse, auch die ursprüngliche.
- **Nichts wird ergänzt oder ersetzt.** Ein Ordner, der am Ziel schon existiert, bleibt, wie er ist:
  `restore` bietet an, daneben als `<Name>-1` zu schreiben, und `suffix` antwortet in einem Stapellauf mit
  Ja. Auch ein vorhandener Archivname wird nie überschrieben.
- **Ein Archiv, dessen Eintragsnamen das Ziel verlassen würden** - `..`, ein absoluter Pfad, ein
  Laufwerksbuchstabe, ein Gerätename wie `CON` - wird als Ganzes abgelehnt, bevor etwas geschrieben wird.
- **Das Windows-Laufwerk selbst wird abgelehnt**; auf einem anderen ganzen Laufwerk werden die
  Auslagerungsdatei, die Ruhezustandsdatei und `System Volume Information` übersprungen, und der Lauf
  sagt das. Das Archiv wird nie in den Ordner geschrieben, den es einpackt.
- **Eine Verzweigung oder ein symbolischer Link in der Quelle lehnt die Sicherung ab** und nennt den
  Eintrag; `skip-links` lässt die Links weg und listet jeden einzelnen auf, sodass eine unvollständige
  Kopie nie unbemerkt bleibt.
- **Was mitkommt**: die Dateien, die leeren Ordner und die Änderungszeit jeder Datei. Berechtigungen,
  alternative Datenströme und Links nicht.
- **Ein angehaltener Lauf (Strg+C) hinterlässt kein Archiv** - nur fertige Dateien bekommen ihren
  endgültigen Namen. Eine versiegelte Sicherung mit falschem Passwort, eine Datei, die kein Container ist,
  und ein beschädigter Container enden in derselben Antwort, wie bei `unsecure`; `del` entfernt das Archiv
  nach einer gelungenen Wiederherstellung.
- **Ein nummerierter Satz behält die letzten N Sicherungen.** `gen <1-999>` nennt die Anzahl und schaltet
  den Satz ein; `to` nennt dann den Ordner, und `stem <Name>` nennt den Satz (ein einzelner Dateiname;
  standardmäßig der Name des Ordners, sodass zwei Ordner gleichen Namens zwei verschiedene `stem`
  bekommen). Die Dateien heißen `<stem>_001.zip` .. `<stem>_NNN.zip`, mit `sec` `.fd-sec`. Die Nummer wird
  allein aus dem Ordner gelesen - die neueste Datei des Satzes, nach Änderungszeit, gibt die nächste vor,
  nach der letzten Nummer kommt `001` -, sodass ein Neustart oder ein Update sie nicht verzweigen kann und
  eine fehlende Nummer den Lauf nicht aufhält. Ist der Satz voll, wird die neue Datei zuerst unter einem
  vorläufigen Namen gebaut und zurückgelesen; erst dann wird die älteste entfernt und die neue an ihre
  Stelle umbenannt - höchstens eine Datei pro Lauf, nur ein Name des Satzes, und ein fehlgeschlagener oder
  angehaltener Lauf entfernt nichts. Der Ordner braucht, solange der Lauf arbeitet, Platz für eine Datei
  mehr, als der Satz enthält. `keep-zip` passt nicht zu `gen`. Mit `--events` trägt das Ergebnis
  `generation`, `retiredGeneration` (0 = keine) und `keepCount`.
- **Aufbewahrung nach Tagen entfernt ältere Sicherungen und behält die erste jedes Monats.** `keep-days <1-999>`
  entfernt Dateien des Satzes `<stem>-<yyMMddHHmm>.zip` (`.fd-sec` mit `sec`), die nach der Ortszeit allein aus
  dem Dateinamen älter als N Tage sind - die Änderungszeit der Datei wird nicht gelesen, sodass Sync-Ordner die
  Auswahl nicht verschieben; `to` nennt einen Ordner, `stem <Name>` benennt den Satz. Mit `keep-monthly` bleibt
  die früheste Datei jedes Kalendermonats dauerhaft erhalten. Die neue Datei wird zuerst unter einem vorläufigen
  Namen gebaut, zurückgelesen und an ihren endgültigen Platz umbenannt; erst dann scheiden abgelaufene Dateien
  aus (in einem Lauf können mehrere ausscheiden; ein fehlgeschlagener oder angehaltener Lauf entfernt nichts).
  `keep-days` lässt sich nicht mit `gen` oder `keep-zip` kombinieren, und `keep-monthly` braucht `keep-days`. Mit
  `--events` trägt das Ergebnis `retiredCount`, `keptCount`, `keepDays` und (mit `keep-monthly`) `monthlyKept`.
- **Eine gespeicherte Sicherung auf Abruf prüfen, ohne sie zu entpacken.** `filedo backup verify <Archiv.zip|Archiv.fd-sec>`
  liest das Archiv von Anfang bis Ende, prüft alle Wiederherstellungspfade auf sichere Einträge und verifiziert
  die Prüfsumme jeder Datei, ohne etwas neben das Archiv zu schreiben oder es zu ändern; eine versiegelte
  Sicherung fragt nach dem Passwort, prüft zuerst den Container und prüft die ZIP-Datei darin in einer privaten
  temporären Sandbox, die bei Ende oder Abbruch entfernt wird. Sie meldet `Passed` (Code 0), `Failed` bei
  Beschädigung (Code 1 für ZIP; 20 oder 21 für einen versiegelten Container) oder `Not proven`, wenn Laufwerk,
  Freigabe, Rechte oder eine Dateisperre das Lesen verhinderten.
- **Eine einfache ZIP-Datei darf eine Paketendung tragen.** `backup` und `archive` schreiben die ZIP-Datei als `.zip`,
  `.apk`, `.apks`, `.aab`, `.jar`, `.msix` oder `.appx`, wenn `to` eine solche Datei nennt; die Antwortzeile nennt
  `ZIP format`, und mit `--json` ist `data.format` gleich `zip`. `restore`, `backup verify`, `archive list`,
  `archive extract` und `archive add` lesen eine solche Datei wie jede ZIP-Datei. Jede andere Endung wird abgelehnt
  (Code 10). Eine versiegelte Sicherung ist immer `.fd-sec`; die ZIP-Datei darin und die einfache ZIP-Datei, die
  `keep-zip` daneben liegen lässt, bleiben `.zip`, und ein versiegeltes Ziel namens `.apks` wird abgelehnt.
- **In eine ZIP-Datei hineinsehen und einen Eintrag entnehmen.** `filedo archive list <zip>` gibt jeden Eintrag mit
  Größen und CRC-32-Prüfsumme aus und ändert nichts (`--json` enthält `entryCount` und `entries`).
  `filedo archive extract <zip> --entry <Pfad> --out <Datei>` schreibt einen Eintrag unter einem Teilnamen in die
  Datei, prüft seine CRC-32 und gibt der Datei erst dann ihren Namen; eine vorhandene Datei bleibt unberührt, und der
  Befehl lehnt ab (Code 10), solange `--replace` fehlt; ein Ordnereintrag wird abgelehnt. Mit `--dry-run` zeigt
  `extract`, was es schreiben würde.
- **Dateien und Ordner zu einer vorhandenen ZIP-Datei hinzufügen.** `filedo archive add <zip> <Datei|Ordner>..
  [--name-in-archive <Pfad>] [--replace]` nimmt einen Ordner mit seinem ganzen Inhalt auf und mischt ihn in einen schon
  vorhandenen Ordner (eine Verzeichnisverbindung oder symbolische Verknüpfung darin wird abgelehnt). Der Befehl hängt in der genannten Reihenfolge an und lässt jeden anderen Eintrag Byte für Byte
  unverändert; ein Name, der schon in der ZIP-Datei steht, wird abgelehnt, solange nicht `--replace` die neue Datei an
  die Stelle dieses Eintrags setzt. Die neue ZIP-Datei wird neben der alten geschrieben, zurückgelesen, mit dem Plan
  verglichen und tritt erst dann an die Stelle der alten; ein Abbruch oder ein fehlgeschlagenes Zurücklesen lässt die
  alte unberührt. `--dry-run` zeigt den Plan. Ein versiegelter `.fd-sec`-Container wird von allen dreien abgelehnt;
  beim Hinzufügen zu einer signierten `.apk` entfällt deren APK-Signaturblock - signieren Sie das Paket danach.
  `list`, `extract` und `add` nach `archive` sind eigene Befehle; eine Quelle mit einem dieser Namen wird als `.\list`
  geschrieben.
- **Auch 7z und rar lesen.** `archive list`, `extract` und `test` öffnen auch `.7z`, `.rar` und `.cbr` (solide,
  selbstentpackende und mehrteilige) ohne 7-Zip oder WinRAR, und `archive extract` entpackt eine einzelne `.gz`.
  Diese Formate werden nur gelesen; 7z- und RAR-Archive mit Passwort werden abgelehnt.
- **Eine Sicherung ist eine ganze Kopie, angelegt, wenn Sie sie starten** - es gibt keinen Zeitplan, keine
  Liste früherer Sicherungen und keine inkrementellen Schichten; ein nummerierter Satz oder die Aufbewahrung nach
  Tagen ist nur eine begrenzte Rotation ganzer Kopien, und der Zeitplan bleibt Ihrer. Eine einzelne Datei kommt
  stattdessen mit `secure` in einen Container.

Im Fenster trägt die Gruppe **«Schützen»** alle drei Operationen als Seiten - **«Ordner sichern»**, **«Aus
Sicherung wiederherstellen»** und **«Sicherung prüfen»** -, und die Seite **«Befehl»** baut sie ebenfalls
(`backup`, `backup sec`, `restore`, `backup verify`). Das Passwort wird verdeckt getippt (für eine versiegelte Sicherung zweimal) und erreicht keine
Befehlszeile. In Schritt 3 der Seite **«Ordner sichern»** wird außerdem gefragt, wie viele Sicherungen im Satz
oder wie viele Tage datierte Sicherungen bleiben sollen (optional mit der ersten jedes Monats) und wie der Satz
heißen soll.

---

## Virtuelle Datenträger (`.fdd`)

Anleitung: [Virtuelle Datenträger](https://serzhyale.github.io/FileDO/de/guides/virtual-disks.html).

Ein Container ist eine gewöhnliche `.fdd`-Datei, die ein ganzes Volume enthält. Eingebunden ist er ein
Laufwerksbuchstabe wie jeder andere; nicht eingebunden ist er eine Datei, die Sie kopieren, sichern oder
allein mit FileDO lesen können, ohne ihn einzubinden. Das Format ist vollständig als Vertrag `FDD-FORMAT`
veröffentlicht, und was ein Programm tun muss, das ihn liest oder schreibt, als `FDD-BEHAVIOUR` - die Daten
hängen also nicht davon ab, dass es FileDO weiter gibt.

```bash
# Einen Container mit 20 GB anlegen (plain: die Datei wächst beim Schreiben) und einbinden
filedo vd new work.fdd 20G
filedo work.fdd mount

# Sichern, als sauber geschlossen markieren, trennen
filedo X: unmount

# Ein verschlüsselter: vault fragt immer nach einem Passwort (zweimal)
filedo vd new private.fdd 5G vault

# Ohne Einbinden lesen - ohne Administratorrechte, in den Container wird nichts geschrieben
filedo work.fdd info
filedo work.fdd verify
filedo work.fdd export D:\work.vhd vhd

# Ändern, solange er nicht eingebunden ist
filedo work.fdd grow 40G
filedo private.fdd pass
filedo private.fdd clone open-copy.fdd nopass
```

Vier Profile für `vd new`: `plain` wächst mit dem Inhalt, `fast` belegt sofort die ganze Größe, `ram` hält
das Volume im Speicher, solange es eingebunden ist, und sichert es alle paar Sekunden in die Datei (ein
Absturz verliert, was nach der letzten Sicherung geschrieben wurde), und `vault` ist immer verschlüsselt.
`seal` schreibt eine Kopie, die für immer schreibgeschützt ist, `clone` eine beschreibbare Kopie mit eigener
Identität, `compact` gibt den ungenutzten Platz der Datei zurück. `format` löscht das Volume (`fs ntfs` oder
`fs exfat`) und `destroy` entfernt die Containerdatei (`wipe` überschreibt sie vorher): beide fragen zuerst,
und beide lehnen einen eingebundenen Container ab - kein Schalter hebt diese Prüfung auf. `chkdsk` prüft das Volume in einem nicht eingebundenen Container und schreibt nichts, `chkdsk fix` führt dafür `chkdsk /f` aus - die Reparatur für einen Container, der nicht sauber geschlossen wurde - und fragt zuerst.
`vd add work.fdd as work` gibt ihm einen kurzen Namen, `vd list` und `vd status` zeigen, was bekannt und
was eingebunden ist, und `vd auto work logon` bindet einen verschleierten Container bei der Anmeldung ein.
`vd guard on` schaltet die Abschaltwache ein: Endet Ihre Sitzung - Herunterfahren, Neustart oder Abmelden, nie
der Energiesparmodus -, speichert sie zuerst `ram`-Datenträger und hebt dann jede Einbindung auf, sodass jeder
Container sauber geschlossen wird; `vd guard status` zeigt ihren letzten Lauf.
Eine `.vhd`, `.vhdx` oder `.iso` wird über die Bordmittel von Windows eingebunden: `filedo disk.vhdx mount`.

Zwei Wörter, zwei verschiedene Versprechen, und FileDO vertauscht sie nie:

- **Ohne Passwort ist ein Container verschleiert, nicht verschlüsselt.** Die Verschleierung verbirgt das
  Volume vor einem flüchtigen Blick und vor Werkzeugen, die nach Datenträgerabbildern suchen - und vor
  niemandem, der die Datei und FileDO hat. `info` sagt, welcher der beiden Fälle vorliegt.
- **Mit Passwort ist er verschlüsselt**: ohne das Passwort ist die Datei nicht lesbar. Es gibt keine
  Wiederherstellung - ein vergessenes Passwort ist ein verlorener Container. `pass` ändert das Passwort,
  ohne die Daten neu zu schreiben; früher erstellte Kopien der Datei öffnen sich daher weiter mit dem alten.
- **Ein Passwort wird nie an Ort und Stelle entfernt.** Ein leeres neues Passwort wird abgelehnt;
  stattdessen schreibt `clone <new.fdd> nopass` eine verschleierte Kopie, und das verschlüsselte Original
  bleibt, wie es war.
- **Verschlüsselung schützt die Datei, nicht ein eingebundenes Volume.** Solange es eingebunden ist, kann
  jedes Programm, das Sie starten, es lesen wie jedes andere Laufwerk. Ein `export` eines verschlüsselten
  Containers ist ebenfalls nicht verschlüsselt, und bei `ram` mit Passwort kann Windows unverschlüsselte
  Daten in die Auslagerungsdatei schreiben.
- **`verify` liest, es beweist nichts.** Es liest die Header, die Karte und jeden belegten Cluster und
  meldet Schäden (Code 21), aber Format 1.0 speichert keine Prüfsummen der Daten, daher werden die Daten
  gelesen, nicht verifiziert.

Was die Plattform braucht, offen gesagt:

- **Nur Windows.** Den Laufwerksbuchstaben liefert der in Windows eingebaute iSCSI-Initiator, der mit
  einem Blockserver in `filedo.exe` spricht; der Server lauscht nur auf 127.0.0.1 - nichts verlässt diesen
  Computer, und der Container gelangt nie in ein Netzwerk - es sei denn, Sie geben ihn selbst frei (siehe unten).
- **Einbinden braucht Administratorrechte.** `mount`, `unmount`, `save`, `format`, `chkdsk` und `vd auto` bitten Windows um
  die Zustimmung eines Administrators für den Schritt mit dem Initiator; das Passwort gelangt nie dorthin,
  und der Blockserver selbst läuft nie mit erhöhten Rechten. Ein Batch zeigt diese Abfrage nie - starten Sie
  ihn aus einer erhöhten Konsole. Lässt sich der Dienst Microsoft iSCSI-Initiator nicht nutzen, endet der
  Lauf mit Code 23, und nichts wird eingebunden.
- **Die Microsoft-Store-Version kann keine Container einbinden.** Eine paketierte App kann den
  iSCSI-Initiator weder konfigurieren noch Administratorrechte anfordern, deshalb enden dort `mount`,
  `unmount`, `save`, `format`, `chkdsk`, `vd auto`, `vd guard` und `vd register` mit Code 22. `info`, `verify`, `export`,
  `compact`, `grow`, `seal`, `clone`, `pass`, `destroy`, `vd new`, `vd list`, `vd status`, `vd add` und
  `vd forget` funktionieren auch dort; zum Einbinden nehmen Sie das Setup oder die portable Version von
  GitHub.
- **Eine Einbindung überdauert das Fenster.** Wird das FileDO-Fenster geschlossen, bleiben Laufwerk und
  Server bestehen, und ein neues Fenster listet sie wieder auf; trennen Sie in der Datenträgerverwaltung, auf den Seiten der Gruppe
  *Datenträger* oder mit `filedo X: unmount`.

Wählen Sie im **Disk Manager** einen registrierten dateibasierten Datenträger und **Über Fast Media Sorter & Sharing teilen..** im Detailbereich oder Mehr-Menü (`Ctrl+Shift+S`). Starten Sie zuerst Share Manager. Ist der Worker nicht erreichbar, bietet der Dialog Wiederholung und die [Installationsseite](https://serzhyale.github.io/FastMediaSorter_Lite/); das beweist keine fehlende Installation. Aktivieren Sie bei Bedarf die optionale FileDO-Komponente. Der Desktop-Installer ist unsigniert. Der Zugriff ist standardmäßig lesend und schreibend, Nur Lesezugriff wird per Kontrollkästchen gewählt; sealed-Datenträger bleiben nur lesend. Wählen Sie den Ordnernamen und optional das Öffnen für gekoppelte Geräte. Ein bereits von FileDO eingebundener Datenträger wird nach Bestätigung sauber getrennt; RAM wird dabei durch das normale Trennen gespeichert. Stimmen Sie dem Abschalten automatischer FileDO-Montage ausdrücklich zu; ein manueller `keep`-Wächter endet beim Trennen. FMS-Autostart ist separat zu aktivieren. **Freigegebenen Datenträger schließen** behält die Registrierung; **Freigabe beenden** entfernt sie und ihren gespeicherten Autostart-Schlüssel. Bei Fehlern bleiben erledigte Schritte bestehen: aktualisieren, verbleibende Aktion wiederholen oder die Freigabe beenden, bevor Sie lokales Einbinden und die vorherige automatische Richtlinie ausdrücklich wiederherstellen. Koppeln Sie Geräte über Share Manager. Dies gibt Dateien über SFTP frei, nicht über Windows-SMB. Der Sitzungsmodus erfordert Anmeldung; ein Dienst arbeitet ohne Anmeldung. Partitionsdatenträger und ungeprüfte externe Steuerung im Store-Build sind hier nicht verfügbar; verwenden Sie den Desktop-Build. Die Schritt-für-Schritt-Seite - Voraussetzungen, jeder Dialog und die Wiederherstellung - ist [FileDO-Datenträger mit Fast Media Sorter freigeben](https://serzhyale.github.io/FileDO/de/guides/fms-sharing.html).

**Freigabe eines Datenträgers über Fast Media Sorter for Windows (optional).** Ist Fast Media Sorter for
Windows installiert, bietet `vd share work.fdd on` einen Datenträger den Handys und Tablets an, die Sie damit
gekoppelt haben, als einen weiteren Ordner; `vd open`, `vd close` und `vd autostart` öffnen ihn für sie,
schließen ihn und öffnen ihn nach einem Neustart erneut. FileDO öffnet dafür keine Netzwerkverbindung - es
spricht über eine lokale Pipe mit diesem Programm, und dieses Programm liefert die Dateien aus. Ein
verschlüsselter Datenträger wird hier an diesem PC entsperrt, nie vom Handy aus; solange er offen ist, kann
jedes gekoppelte Gerät seine Dateien lesen, und `vd autostart` bewahrt sein Passwort auf diesem PC auf, für
dieses Programm geschützt, bis Sie den Autostart ausschalten, die Freigabe beenden oder das Passwort ändern.
Ein freigegebener Datenträger wird von diesem Programm gehalten, daher verweigert `mount` ihn, solange es ihn
hält; `vd status` nennt den Halter. Nur die Server-Edition von Fast Media Sorter for Windows hält freigegebene
Datenträger verfügbar, wenn niemand angemeldet ist.

Exit-Codes eines einzelnen Container-Befehls folgen der einheitlichen Tabelle: 0 erledigt (auch sauberes Schließen von `reveal`), 10 Aufruf falsch oder fehlende Bestätigung, 11 Ziel fehlt oder nicht bereit, 12 Berechtigung verweigert, 13 zu wenig Speicher, 14 E/A- oder Zielnamen-Fehler, 15 Netzwerkfehler, 16 gestoppt, 20 falsches Passwort oder Manipulation, 21 beschädigt, 22 nicht unterstützt, 23 Transport nicht verfügbar, 24 belegt (eingebunden, geöffnet oder gesperrt). Im Batch werden 20/21 zu 1 und alle anderen 20-24 zu 2 zusammengefasst.

Im Explorer gibt das Setup-Feature *Disk container files (.fdd)* (`DiskContainerIntegration`) dem Typ
`.fdd` sein Symbol und drei Einträge, die das FileDO-Fenster öffnen. Ein Doppelklick bindet ein: einen
sauber geschlossenen verschleierten Container sofort; ein verschlüsselter fragt im Fenster nach seinem
Passwort, nie auf einer Befehlszeile; einer, der nicht sauber geschlossen wurde, sagt das zuerst, mit der
Zeit seiner letzten vollständigen Sicherung, und wartet; ein bereits eingebundener öffnet sein Laufwerk.
Das Kontextmenü ergänzt *Mount read-only* und *Unmount* (unter Windows 11 unter *Weitere Optionen
anzeigen*). Ohne Installationsprogramm schreibt `filedo vd register` dasselbe (`-all-users` für den ganzen
Rechner), und `filedo vd unregister` nimmt es zurück. Im Fenster hat die Gruppe **Datenträger** eine Seite
je Operation und benennt beide Schutzarten genau wie die Konsole.

Die **Datenträgerverwaltung** (englisch *Disk manager*; nicht zu verwechseln mit der gleichnamigen Windows-Komponente) ist ein zweites Fenster derselben `filedo_win.exe` - kein neues Programm - mit einer Zeile je virtuellem Datenträger: die Datenträger Ihrer Liste, die gerade eingebundenen und die VHD-, VHDX- oder ISO-Abbilder, die FileDO eingebunden hat. Jede Zeile nennt ihren Zustand in Worten neben einem Symbol (*Eingebunden*, *Eingebunden, schreibgeschützt*, *Eingebunden, 180 MiB nicht gespeichert* bei einem `ram`-Datenträger, *Server weg - Volume offline*, *Abbild eingebunden*, *Datei fehlt*, *Unter diesem Pfad liegt ein anderer Container*, *Nicht lesbar*, *Nicht sauber geschlossen*, *Nicht eingebunden*), und die Liste hält sich ohne manuelles Aktualisieren aktuell. Darum herum liegen eine Werkzeugleiste (*Neuer Datenträger..*, *Hinzufügen..*, *Einbinden*, *Trennen*, *Öffnen*, *Speichern*, *Weitere Aktionen*, *Aktualisieren*, *Hilfe*, *Hauptfenster*), eine Filterzeile und ein Detailbereich mit den passenden Schaltflächen; eine nicht verfügbare Schaltfläche sagt in ihrem Tooltip und im Detailbereich, warum, und die Microsoft-Store-Version, die nie einbinden kann, blendet die Einbinde-Elemente aus, statt sie auszugrauen. Ein Doppelklick oder Enter bindet einen ruhenden Datenträger ein und öffnet das Laufwerk eines eingebundenen - er trennt nie; ziehen Sie `.fdd`-Dateien auf die Liste, um sie hinzuzufügen, oder eine `.vhd`, `.vhdx` oder `.iso`, um ein Abbild nach einer Bestätigung einzubinden. *Neuer Datenträger..* fragt zuerst, wo der Datenträger seine Daten ablegt: *Datei auf einem Laufwerk..* öffnet die Seite *Datenträger anlegen* im Hauptfenster, *Partition im freien Speicherplatz..* den eigenen Partitionsdialog der Datenträgerverwaltung - eine Karte des freien Speicherplatzes jedes GPT-Datenträgers, Größe, Profil, Bezeichnung und Name (die Microsoft-Store-Version bietet nur die Datei an). Bei einem Datei-Datenträger öffnen *Exportieren*, *Verkleinern*, *Vergrößern*, *Versiegelte Kopie*, *Klonen*, *Passwort ändern*, *Formatieren* und *Vernichten* ihre Aufgabenseite im Hauptfenster mit dem gewählten Container; *Formatieren* und *Vernichten* behalten dort die einzutippende Bestätigung. Die Zeile eines [Partitionsdatenträgers](#partitionsdatenträger) sagt *Partition nicht verbunden* oder *Partition geändert*, wenn er nicht dort ist, wo er registriert wurde, bietet *Abbild in Datei..* an, um ihn in eine neue `.fdd`-Datei zu kopieren, und gelöscht wird er in der Datenträgerverwaltung selbst: *Vernichten* verlangt seinen eingetippten Namen und kann die Partition vorher überschreiben. *Partition übernehmen..* (unter *Weitere Aktionen* oder per Rechtsklick auf eine leere Stelle) listet die FileDO-Partitionen auf den Datenträgern dieses Computers, die nicht in der Liste stehen, und fügt die gewählte unter einem Namen hinzu; die Store-Version blendet *Abbild in Datei* und *Partition übernehmen* aus.

Geöffnet wird sie über den Startmenü-Eintrag **FileDO Disk Manager** (das Installationsprogramm legt ihn an; er startet `filedo_win.exe --disks`), über die Schaltfläche **«Datenträgerverwaltung»** oben rechts im FileDO-Fenster oder die erste Zeile seiner Gruppe *Datenträger* (auch **Ctrl+Shift+D**) oder mit `filedo_win.exe --disks`; ihre Schaltfläche **«Hauptfenster»** holt das FileDO-Fenster nach vorn. **F1** öffnet die Hilfe - was eine Zeile sagt, die Tastentabelle, Links. Beim ersten Öffnen erklärt ein Willkommensfenster, was ein virtueller Datenträger ist, und sagt: *Verschleiert, nicht verschlüsselt: Jeder mit dieser Datei und FileDO kann sie lesen. Sie öffnet sich ohne Passwort.* *Verschlüsselt: Er öffnet sich nur mit seinem Passwort.* Außerdem steht dort, dass Windows bei jedem Einbinden und Trennen die Zustimmung eines Administrators verlangt - bei einem Partitionsdatenträger auch bei jedem Lesen; es bietet *Meinen ersten Datenträger anlegen..*, *Eine vorhandene .fdd-Datei hinzufügen..*, *Die Anleitung auf der Website lesen* und *Jetzt nicht* an. Tastentabelle und Bilder stehen in der [Anleitung zu virtuellen Datenträgern](https://serzhyale.github.io/FileDO/de/guides/virtual-disks.html#manager). Das Schließen der Datenträgerverwaltung trennt nie einen Datenträger.

### Partitionsdatenträger

Anleitung: [Partitionsdatenträger](https://serzhyale.github.io/FileDO/de/guides/virtual-disks.html#partition).

Ein virtueller Datenträger kann statt in einer Datei auch in einer Partition liegen. FileDO legt im nicht
zugeordneten Speicherplatz eines Datenträgers eine neue GPT-Partition an und füllt sie ganz mit einem
Container; außerhalb dieses freien Bereichs wird nichts verändert - FileDO wandelt eine vorhandene Partition
nie um, ändert nie ihre Größe und schreibt nie in sie. Nur GPT-Datenträger: MBR-Datenträger, dynamische
Datenträger, Speicherplätze (Storage Spaces), iSCSI-, Wechsel- und USB-Datenträger werden abgelehnt, und
`vd disks` nennt für jeden den Grund. Sie gewinnen einen Datenträger, den kein Host-Dateisystem trägt, dem
Windows keinen Laufwerksbuchstaben gibt und den es nicht zum Formatieren anbietet, mit fest reserviertem
Platz; was Sie nicht gewinnen, ist Geschwindigkeit.

```bash
# Alle Datenträger, ihre Partitionen und ihr freier Platz - jeder Bereich nutzbar oder nicht, und warum (ohne Administratorrechte)
filedo vd disks

# Ein Partitionsdatenträger über einen ganzen freien Bereich (die create-Zeile, die vd disks ausgibt), Name data
filedo vd new part disk:{GPT-GUID} size max at <offset> as data
filedo vd mount data

# In eine gewöhnliche .fdd-Datei kopieren, die ohne Administratorrechte lesbar ist
filedo vd image data to D:\data.fdd

# Eine FileDO-Partition registrieren, die dieser PC nicht kennt (ein Datenträger von einem anderen PC)
filedo vd adopt fdpart:{GUID} as data

# Die Partition löschen: zur Bestätigung den Namen des Datenträgers eintippen; der Platz wird wieder nicht zugeordnet
filedo vd destroy data
```

`<disk>` ist `disk:{GUID}` oder die Nummer, die `vd disks` ausgegeben hat; `size` ist `max` oder eine Größe
wie `40G` (abgerundet auf 1 MiB, mindestens 64 MiB). Das Standardprofil ist `fast`; `plain`, `vault` und
`ram` gehen auch. Das erste Einbinden formatiert das Volume mit NTFS. Ein Partitionsdatenträger wird über
seinen Namen oder seinen Locator `fdpart:{GUID}` angesprochen, nie über einen Pfad; `mount`, `unmount`,
`save`, `info`, `verify`, `export`, `pass`, `seal`, `clone`, `vd auto` und die Abschaltwache arbeiten wie bei
einer Datei, `compact` und `grow` nicht (seine Größe ist fest), und die Freigabe über Fast Media Sorter wird
vorerst abgelehnt. `vd forget` entfernt den Namen und lässt die Partition auf ihrem Datenträger;
`vd destroy .. wipe` überschreibt die Partition vor dem Löschen. Ein abgelehnter Datenträger endet mit
Code 22, eine verweigerte Zustimmung mit Code 23 und ein seit der Auflistung geändertes Layout mit Code 14 -
und nichts wurde verändert.

- **Administratorzustimmung für jedes Lesen, nicht nur zum Einbinden.** Eine Partition lässt sich ohne
  Administratorrechte nicht öffnen, daher bitten auch `info`, `verify`, `export`, `pass`, `seal`, `clone` und
  `vd image` Windows um Zustimmung. `vd image` hebt das auf: Die Datei, die es schreibt, ist eine gewöhnliche
  `.fdd`, die jeder Lesepfad ohne Administratorrechte öffnet.
- **Nicht schneller als ein Datei-Datenträger.** Von Anfang bis Ende auf einem NVMe-Laufwerk gemessen, war ein
  Partitionsdatenträger langsamer als eine `.fdd`-Datei auf NTFS. Wählen Sie ihn für den festen, getrennten
  Platz, nicht für Geschwindigkeit.
- **`fast` überschreibt den freien Platz, `plain` und `vault` nicht.** Was der freie Platz vorher enthielt,
  bleibt in den ungenutzten Clustern eines `plain`- oder `vault`-Partitionsdatenträgers, bis das Volume es
  überschreibt; `fast` überschreibt beim Anlegen die ganze Partition.
- **Die Datenträgerverwaltung von Windows (`diskmgmt.msc`) zeigt die Partition weiterhin an und kann sie
  löschen.** Dort zu löschen löscht den Datenträger darin, ohne nach seinem Inhalt zu fragen. Der sichere Weg
  ist FileDOs eigenes `vd destroy`: Es lehnt einen eingebundenen Datenträger ab, verlangt den eingetippten
  Namen des Datenträgers und löscht nur eine Partition, die es als FileDOs nachgewiesen hat.
- **Partitionsdatenträger sind in der Microsoft-Store-Version nicht verfügbar.** Dort sagt `vd disks` das,
  und jeder Partitionsbefehl endet mit Code 22; nutzen Sie das Setup oder den portablen Build von GitHub.

---

## Hauptfunktionen

### **Fake-Kapazität-Erkennung**
- **100-Dateien-Test** mit jeweils 1% Kapazität
- **Zufällige Positionsprüfung** - jede Datei wird an eindeutigen zufälligen Positionen überprüft
- **Schutz vor raffinierten Fälschungen** - schlägt Controller, die Daten an vorhersagbaren Positionen speichern
- **Lesbare Muster** - verwendet `ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789` für einfache Korruptionserkennung
- **Schnelles Raw-Sondieren** (`probe`) - 32 Marker per direktem LBA-Zugriff, fertig in ~1 Min (Admin erforderlich)

### **Leistungstest**
- Messung der tatsächlichen Lese-/Schreibgeschwindigkeit
- Optimiertes Streaming für große Dateien
- Fortschrittsverfolgung mit ETA-Berechnung
- Konfigurierbare Dateigrößen (1MB bis 10GB)

### **Datei-Duplikat-Verwaltung**
- **Integrierte Duplikat-Erkennung** - in die Hauptanwendung integriert
- **Mehrere Auswahlmodi** (älteste/neueste nach Erstellungszeit, alphabetisch)
- **Flexible Aktionen** (Duplikate löschen/verschieben) - jede Datei wird einzeln abgefragt, außer mit `-y` (oder `--yes`); ein Lauf ohne Konsole und ohne `-y` wird abgelehnt, bevor irgendetwas angefasst wird
- **Gruppierung per SHA-256 und ein Byte-für-Byte-Vergleich mit der behaltenen Kopie** unmittelbar vor jedem Löschen oder Verschieben; ein Hash, aus dem Cache oder frisch, ist nie der einzige Beweis, und Verschieben ersetzt nie eine vorhandene Datei, auch nicht auf ein anderes Laufwerk
- **Hardlinks und ein zweiter Name derselben Datei** gelten nie als Duplikate; das Stammverzeichnis eines Laufwerks oder einer Freigabe, Windows, Program Files und das System-TEMP verlangen auch mit `-y` eine getippte Bestätigung, und ein Scan überspringt Windows und Program Files, wenn er nicht darin beginnt
- **Hash-Caching** für schnellere Wiederholungsscans - der Cache (`hash_cache.json`) liegt in `%LOCALAPPDATA%\FileDO\state\`, und ein Hash daraus gilt nur, solange Größe, Änderungszeit, Datei-ID und Change Time der Datei übereinstimmen
- **Speichern/Laden von Duplikat-Listen** für Stapelverarbeitung
- **Modulare Architektur** mit dediziertem fileduplicates-Package

### **Kopierfunktionen**
- **Fortsetzbare große Übertragungen (`--resume`)** - optionale Funktion für Dateien ab 16 MB: speichert lokale Prüfpunkte und `.filedo-partial`-Teildaten 7 Tage lang, prüft die Quelle vor dem Fortsetzen und bewahrt den Überschreibschutz sowie atomares Umbenennen
- **Sofortkopien auf Dev Drive und ReFS** (Windows 11 24H2 und neuer): Eine Datei über 16 MB, die ein einfaches `copy`, `fastcopy` oder `maxcopy` innerhalb eines Volumes schreibt, teilt ihre Daten mit dem Original und belegt keinen zusätzlichen Platz. Sie ist keine Sicherheitskopie - bewahren Sie diese auf einem anderen Laufwerk auf.

### **Sicherheitsfunktionen**
- **Freien Speicherplatz und einzelne Dateien überschreiben**, damit sich nichts so leicht wiederherstellen lässt (auf SSDs und Copy-on-Write-Datenträgern ohne Garantie)
- **Fülloperationen** mit optimierter Puffer-Verwaltung
- **Stapelverarbeitung** für mehrere Ziele
- **Umfassende Operationshistorie** mit JSON-Protokollierung
- **Kontextabhängige Unterbrechung** - Unterstützung für elegante Abbrüche

---

## Befehlsreferenz

### Zieltypen (Automatische Erkennung)
| Muster | Typ | Beispiel |
|--------|-----|----------|
| `C:`, `D:` | Gerät | `filedo C: test` |
| `C:\folder` | Ordner | `filedo C:\temp speed 100` |
| `\\server\share` | Netzwerk | `filedo \\nas\backup test` |
| `file.txt` | Datei | `filedo document.pdf info` |

Bei `list`, `sizes`, `hash`, `text-info` und `wait` bezeichnet ein einzelner Buchstabe (`D`) ein Laufwerk (`D:\`), während `copy` und `compare` ihn als Ordnernamen deuten; für einen lokalen Ordner geben Sie `D:\Folder` oder `.\a` an.

### Operationen

<!-- BEGIN GENERATED: command-reference -->

_Aus der Befehlsdatenbank (`catalog/`) erzeugt; nach einer Änderung `packaging/write-readme-commands.ps1` ausführen._

**Prüfen und inspizieren**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `info` (auch `i`, `short`, `s`, `health`) | Zeigt Größe, freien Platz und Dateisystem eines Laufwerks, Ordners oder einer Datei. Ändert nichts. | Laufwerk, Ordner, Datei, Netzwerkfreigabe | `--items-from`; `--only`; `--allow-missing`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - Standard sha256; `--text`; `--acl`; `--also`; `short`; `health` | Nur Lesen | `filedo D: info` |
| `check` | Liest Teile jeder Datei, um unlesbare oder auffällig langsame zu finden. Markiert sie als beschädigt. | Ordner, Datei, Laufwerk, Netzwerkfreigabe | `--mode` (`quick`, `balanced`, `deep`, `full`) - Standard quick; `--threshold` (>= 1 s); `--max-seconds` (>= 1 s); `--workers` (1..64); `--buf-kb` (4..65536 KB); `--reset`; `--report` (`csv`, `json`); `--report-file` | Nur Lesen | `filedo check D:\Data --mode deep` |
| `list` (auch `ls`) | Listet Dateien nach Namensmuster, Alter und Größe samt Gesamtsumme auf. Ändert nichts. | Ordner, Laufwerk, Netzwerkfreigabe | `--items-from`; `--queries-from`; `--full-walk`; `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - Standard name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--type` (`file`, `dir`, `all`) - Standard file; `--dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--links`; `--exclude-path`; `--summary-only`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`); `--fingerprint`; `--exclude-hidden`; `--gitignore`; `--recursive` | Nur Lesen | `filedo list D:\Photos --newer 7d --sort size` |
| `sizes` (auch `size`, `du`) | Summiert Unterordnergrößen und Dateizahlen, größte zuerst, samt Gesamtsumme. Ändert nichts. | Ordner, Laufwerk, Netzwerkfreigabe | `--full-walk`; `--depth` (>= 1 levels); `--limit` (>= 1 items) | Nur Lesen | `filedo sizes D:\Data --depth 2 --limit 10` |
| `exists` | Sagen, ob Dateien und Ordner existieren. | Datei, Ordner | `--items-from`; `--resolve` | Nur Lesen | `filedo exists C:\Windows D:\Data\report.xlsx --json` |
| `holders` | Die Programme nennen, die eine Datei oder die Dateien eines Ordners festhalten. | Datei, Ordner |  | Nur Lesen | `filedo holders D:\Data\report.xlsx --json` |
| `hash` (auch `checksum`) | Berechnet SHA-256-, SHA-384-, SHA-512-, SHA-1-, MD5- oder CRC32-Prüfsummen, prüft gegen Wert oder Liste oder schreibt eine Liste. | Datei, Ordner, Netzwerkfreigabe | `--expect-from`; `--eol` (`lf`); `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - Standard sha256; `--expect`; `--write`; `--check`; `--exclude-dir`; `--exclude-file`; `--items-from`; `--skip-online-only` | Nur Lesen | `filedo hash --items-from items.txt --write checksums.sha256` |
| `text-info` (auch `textinfo`, `tinfo`) | Meldet Textkodierung, BOM, Zeilenenden und defekte Zeichen. Ändert nichts. | Datei, Ordner | `--name`; `--depth` (>= 1 levels); `--only-mixed`; `--only-issues`; `--include-binary`; `--include-git`; `--limit` (>= 1 items); `--encoding`; `--skip-online-only` | Nur Lesen | `filedo text-info D:\Work --only-issues` |
| `read-text` (auch `readtext`, `rtext`) | Liest eine Textdatei oder einen Zeilenbereich als UTF-8, nennt Kodierung, BOM und Zeilenenden und lehnt Binärdateien oder zu große Dateien ab (nur lesend). | Datei | `--lines`; `--head` (>= 1 lines); `--tail` (>= 1 lines); `--encoding`; `--offset`; `--length`; `--base64`; `--keep-eol`; `--only` (`text`, `lines`); `--items-from`; `--if-exists`; `--include-stat`; `--from-dir`; `--name`; `--exclude-dir`; `--exclude-file`; `--exclude-hidden`; `--depth` (>= 0 levels); `--max-file-bytes`; `--compact`; `--max-line-chars` (>= 1); `--include-line`; `--exclude-line`; `--regex`; `--ignore-case` | Nur Lesen | `filedo read-text notes.txt --lines 10-20 --json` |
| `find-text` (auch `search-text`, `findtext`, `ftext`) | Sucht literalen Text oder .NET-Regex in einem Ordnerbaum mit Kodierungserkennung, Filtern, Streaming-Ereignissen, Abbruch und Dateilisten-Export (nur lesend). | Ordner, Datei | `--pattern`; `--context` (0..1000 items); `--before` (0..1000 items); `--after` (0..1000 items); `--regex`; `--ignore-case`; `--multiline`; `--type`; `--name`; `--exclude`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--depth` (>= 0 levels); `--min-size`; `--max-size`; `--newer`; `--older`; `--encoding`; `--max-matches` (>= 0 items); `--compact`; `--max-line-chars` (>= 1); `--exclude-line`; `--max-file-bytes`; `--files-only`; `--count`; `--only-matching`; `--offset` (>= 0 items); `--binary`; `--in-archive`; `--gitignore`; `--include-git`; `--list-out`; `--overwrite`; `--skip-online-only` | Nur Lesen | `filedo find-text D:\Work --pattern "TODO" --name *.go --files-only --json` |
| `speed` | Misst, wie schnell ein Laufwerk oder Ordner schreibt und liest, mit einer temporären Datei, die danach gelöscht wird. | Laufwerk, Ordner, Netzwerkfreigabe | `size` (1MB..10GB MB) - Standard 100MB; `max`; `nodel`; `short` | Umkehrbar | `filedo E: speed 100` |
| `fill verify` (auch `f v`) | Prüft FileDO-Fülltestdateien auf einem Ziel. | Laufwerk, Ordner, Netzwerkfreigabe |  | Nur Lesen | `filedo E: fill verify` |
| `checkup` | Laufwerk in einem Durchlauf prüfen (Angaben und Zustandszähler, Geschwindigkeit, Test auf gefälschte Kapazität) mit einem Urteil: Trustworthy, Fake capacity, Worn or failing oder Could not verify. | Laufwerk | `quick\|full` (`quick`, `full`) - Standard quick; `report <file>` | Umkehrbar | `filedo checkup E:` |
| `test` | Prüft, ob ein Laufwerk wirklich fasst, was es angibt - so findet man gefälschte USB-Sticks und Karten. Mit del wird danach aufgeräumt. | Laufwerk, Ordner, Netzwerkfreigabe | `count` (1..1000000 files) - Standard 100; `del` | Umkehrbar | `filedo F: test del` |
| `probe` | Eine Ein-Minuten-Prüfung der echten Größe direkt auf dem Datenträger. Erfordert Administratorrechte. | Laufwerk | `fix` | Dauerhaft, Erfordert Administratorrechte, Bestätigung erforderlich | `filedo D: probe` |
| `recover` (auch `repair`) | Repariert ein Laufwerk, das Windows nicht richtig lesen kann (chkdsk, auf Wunsch danach Schnellformatierung). Erfordert Administratorrechte. | Laufwerk | `format` | Dauerhaft, Erfordert Administratorrechte, Bestätigung erforderlich | `filedo D: recover` |
| `data validate` | Eine JSON-, JSONL-, XML-, INI- oder CSV-Datei prüfen und zeilengenaue Syntaxfehler oder beschädigte JSONL-Zeilen melden (nur Lesen). | Datei | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Nur Lesen | `filedo data validate D:\Logs\events.jsonl --json` |
| `data get` | Ein Feld, Array-Element, XML-Attribut/Text oder einen INI-Schlüssel per Pfad lesen und vorhandene Geschwisterschlüssel bei Fehlern nennen (nur Lesen). | Datei | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Nur Lesen | `filedo data get D:\App\config.json app.ports[0] --json` |
| `data query` | Strukturierte Zeilen mit Filtern, Spaltenauswahl, Sortierung, Limit, Tail oder Anzahl abfragen und beschädigte JSONL-Zeilen überspringen (nur Lesen). | Datei | `--path`; `--where`; `--columns`; `--sort`; `--limit` (>= 0 items) - Standard 100; `--all`; `--tail` (>= 1 items); `--count`; `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Nur Lesen | `filedo data query D:\Logs\events.jsonl --where "level = error" --columns ts,msg --tail 20 --json` |

**Aufräumen**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `compare` (auch `cmp`) | Vergleicht zwei Ordner und zeigt, was fehlt oder abweicht. Eine Regel kann übereinstimmende Dateien löschen. | Datei, Ordner, Netzwerkfreigabe | `--strict`; `--by-hash`; `--skip-online-only`; `del` (`source`, `target`, `old`, `new`, `small`, `big`); `side` (`source`, `target`); `--allow-mismatch`; `--no-report`; `--sync-plan`; `--quick`; `--recurse` | Teilweise umkehrbar, Bestätigung erforderlich | `filedo compare D:\Source E:\Target --strict` |
| `check-duplicates` (auch `cd`, `duplicate`) | Findet identische Kopien von Dateien anhand ihres Inhalts. Kann eine behalten und die übrigen löschen oder verschieben. | Ordner, Laufwerk, Netzwerkfreigabe | `action` (`list`, `delete`, `move`, `archive-del`) - Standard list; `move-dir`; `from list`; `from plan`; `--require-unchanged`; `--skip-online-only`; `old\|new\|abc\|xyz` (`old`, `new`, `abc`, `xyz`) - Standard old | Teilweise umkehrbar, Bestätigung erforderlich | `filedo D:\Photos cd` |
| `delete` (auch `del`, `rm`) | Verschiebt Dateien, Ordner oder Muster mit Rückgängig-Nummer in den Papierkorb. | Datei, Ordner, Dateimaske | `--items-from`; `--empty-only`; `--allow-missing`; `--contents-only` | Umkehrbar, Bestätigung erforderlich | `filedo delete D:\Temp\old.log` |
| `prune` (auch `retention`) | Regeln für Alter, neueste Einträge und Größengrenze auf einen Ordner anzeigen und anwenden. | Ordner | `--older`; `--keep-newest` (>= 0 items); `--max-files` (>= 0 items); `--max-size`; `--sort` (`mtime`, `name`) - Standard mtime; `--units`; `--dated-only`; `--exclude`; `--pin`; `--depth` (>= 1 levels); `--apply` | Umkehrbar | `filedo prune D:\Cache --older 14d --keep-newest 10` |
| `mkdir` (auch `md`) | Erstellt Ordner samt fehlenden Elternordnern; endet mit 0, wenn vorhanden, und lehnt Dateien und geschützte Ziele ab. | Ordner | `--items-from` | Umkehrbar | `filedo mkdir .\a\b\c --json` |
| `link` | Eine Verzweigung oder symbolische Verknüpfung zu Ordner oder Datei anlegen; undo entfernt nur die Verknüpfung. | Ordner, Datei, Netzwerkfreigabe | `--symlink`; `--junction` | Umkehrbar | `filedo link .\shortcut D:\Projects --json` |
| `attrib` (auch `attr`) | Setzt oder entfernt die Attribute schreibgeschützt, versteckt, System und Archiv an Dateien, Ordnern und Masken; undo stellt die alten Attribute wieder her. | Datei, Ordner, Dateimaske | `--recurse` | Umkehrbar | `filedo attrib .\docs\*.txt +r --recurse --json` |
| `touch` | Setzt Änderungs-, Erstellungs- und Zugriffsdatum von Dateien und Ordnern auf ein Datum oder die Daten einer anderen Datei; undo stellt sie wieder her. | Datei, Ordner, Dateimaske | `--date`; `--from`; `--modified`; `--created`; `--accessed`; `--all`; `--recurse`; `--create` | Umkehrbar | `filedo touch .\report.pdf --date "2026-12-17 09:30" --json` |
| `unblock` | Entfernt die Markierung, die Windows an heruntergeladene Dateien setzt; Inhalt, Datumsangaben und Attribute bleiben, Rückgängig setzt sie wieder. | Datei, Ordner, Dateimaske | `--recurse` | Umkehrbar | `filedo unblock .\tools\*.exe --recurse --dry-run --json` |
| `undo` | Listet umkehrbare Vorgänge auf oder stellt einen Vorgang wieder her, ohne neuere Dateien zu überschreiben. | Kein Ziel | `list`; `--limit` (>= 1 runs) - Standard 20; `--all`; `run-id` (>= 1) | Umkehrbar | `filedo undo list` |
| `select` | Filtert Dateien nach Muster, Alter, Größe und Tiefe und führt --then aus. | Ordner, Laufwerk, Netzwerkfreigabe | `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - Standard name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--strict`; `--detail-file`; `--overwrite`; `--then` (`archive`, `copy`, `move`, `delete`, `hash`, `replace-text`, `read-text`, `text-info`) | Teilweise umkehrbar, Bestätigung erforderlich | `filedo select D:\Logs --older 30d --then delete --dry-run` |
| `clean` (auch `cln`, `c`) | Löscht die Testdateien, die FileDO hinterlassen hat (FILL_ und speedtest_). Fragt vorher. | Laufwerk, Ordner, Netzwerkfreigabe |  | Dauerhaft, Bestätigung erforderlich | `filedo E: clean` |

**Kopieren und verschieben**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `copy` (auch `cp`) | Kopiert Dateien und Ordner. Wählt das Tempo selbst und schaltet in einen schonenden Modus, wenn ein Laufwerk Fehler meldet. Eine Kopie vieler Elemente nennt eine Konfliktliste und eine Fehlerliste (clashList, failedList) zum erneuten Lauf mit --items-from. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root`; `--into`; `--to` | Umkehrbar | `filedo copy D:\Source E:\Target` |
| `fastcopy` (auch `fcopy`, `fc`) | Kopiert große Datenmengen schnell, viele Dateien gleichzeitig. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo fastcopy D:\Source E:\Target` |
| `synccopy` (auch `scopy`, `sc`) | Ein langsames, sorgfältiges Kopieren ohne Cache: zeigt, wie schnell die Laufwerke wirklich sind. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo synccopy D:\Source E:\Target` |
| `balanced` (auch `bcopy`, `bc`) | Kopiert zwischen Festplatten mit vier Threads und großen Puffern. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo balanced D:\Source E:\Target` |
| `maxcopy` (auch `mcopy`, `max`, `turbo`) | Das schnellste und anspruchsvollste Kopieren: 16 Threads, 128-MB-Puffer. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo maxcopy D:\Source E:\Target` |
| `smartcopy` (auch `smart`, `auto`) | Untersucht zuerst die Laufwerke und wählt dann die beste Art zu kopieren. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo smartcopy D:\Source E:\Target` |
| `safecopy` (auch `safe`, `rescue`, `damaged`) | Schonendes Kopieren von beschädigten Laufwerken. Überspringt unlesbare Dateien und listet sie auf. | Datei, Ordner, Netzwerkfreigabe | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Umkehrbar | `filedo safecopy D:\Source E:\Target` |
| `offload` | Kopiert oder führt zusammen, prüft per SHA-256 und recycelt geprüfte Quellen. | Datei, Ordner, Netzwerkfreigabe | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - Standard auto; `--reclaim`; `--keep-empty-dirs` | Umkehrbar, Bestätigung erforderlich | `filedo offload D:\Inbox E:\Archive --reclaim` |
| `mirror` | Spiegelt einen Quellordner zum Ziel mit Leerschutz, Verifizierung und umkehrbarem Bereinigen. | Ordner, Netzwerkfreigabe | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - Standard auto; `--prune`; `--verify`; `--by-hash`; `--allow-empty-source`; `--keep-empty-dirs` | Teilweise umkehrbar, Bestätigung erforderlich | `filedo mirror D:\Work E:\Mirror --verify` |
| `split` | Eine große Datei in nummerierte Teile gewählter Größe zerlegen, mit Prüfsummenliste; das Original bleibt unverändert. | Datei, Ordner, Netzwerkfreigabe | `--size`; `--no-checksum` | Umkehrbar | `filedo split D:\Video\movie.mkv E:\ --size fat32 --json` |
| `combine` | Nummerierte Teile wieder zur Originaldatei zusammensetzen, geprüft anhand der Prüfsummenliste; die Teile bleiben unverändert. | Datei, Ordner, Netzwerkfreigabe |  | Umkehrbar | `filedo combine E:\movie.mkv.001 D:\Video --json` |
| `move` (auch `mv`) | Verschiebt Dateien oder Ordner mit Rückgängig-Nummer und optionalem sicheren Ersetzen. | Datei, Ordner, Dateimaske | `--replace`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--exact` | Umkehrbar, Bestätigung erforderlich | `filedo move D:\Inbox\a.txt D:\Archive` |
| `rehash` (auch `re-hash`) | Überschreibt Dateien an Ort und Stelle mit neuem SHA-256 und kleiner Größenänderung; andere Typen bleiben. | Datei, Ordner |  | Teilweise umkehrbar | `filedo rehash D:\Photos` |

**Füllen und löschen**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `wipe` (auch `w`) | Überschreibt und löscht Dateien oder leert Ordner. Eine Auswahl wird einmal mit WIPE bestätigt. Geschützte Ziele werden abgelehnt. | Ordner, Datei, Netzwerkfreigabe | `--items-from` | Dauerhaft, Bestätigung erforderlich | `filedo wipe --items-from items.txt --dry-run` |
| `fill` (auch `f`) | Füllt den freien Platz bis zum Rand mit Testdateien. Mit del werden sie danach gelöscht, wodurch der freie Platz überschrieben ist. | Laufwerk, Ordner, Netzwerkfreigabe | `size` (1MB..10GB MB) - Standard 100MB; `del` | Umkehrbar | `filedo E: fill 1000 del` |

**Schützen und sichern**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `backup` (auch `-backup`) | Packt einen Ordner, ein Laufwerk oder eine Freigabe in eine Zip-Datei namens Quelle-Datum-Uhrzeit, etwa Photos-2611171652.zip; die Zip-Datei darf auch .apk, .apks, .aab, .jar, .msix oder .appx heißen. | Ordner, Laufwerk, Netzwerkfreigabe | `to`; `level` (0..9); `sec`; `root`; `--include-root`; `skip-links`; `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `--exclude-dir`; `--exclude-file`; `--hash` | Umkehrbar | `filedo backup D:\Photos to E:\Backups level 6` |
| `backup verify` | Prüft eine gespeicherte Sicherung (Zip oder versiegelt) auf Abruf, ohne sie zu entpacken oder zu verändern. | Datei, Sicherer Container (.fd-sec) |  | Nur Lesen | `filedo backup verify E:\Backups\Photos.zip` |
| `backup set` | Führt eine benannte Liste von Ordnern und Dateien aus mehreren Orten, packt sie in ein Archiv und legt sie wieder dorthin zurück. | Kein Ziel |  | Teilweise umkehrbar | `filedo backup set create work --add D:\Projects --add C:\Users\me\Documents --exclude-path state` |
| `archive` (auch `pack`) | Erstellt ein geprüftes Zip-Archiv (.zip, .apk, .apks, .aab, .jar, .msix oder .appx) oder .fd-sec-Archiv und entfernt Quellen optional nach Prüfung. | Datei, Ordner, Dateimaske | `to`; `mode`; `mtime`; `level` (0..9); `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `sec`; `keep-zip`; `verify`; `del`; `wipe`; `skip-links`; `--items-from`; `--hash` | Teilweise umkehrbar, Bestätigung erforderlich | `filedo archive D:\Logs to E:\Archives\logs.zip verify del` |
| `archive list` | Listet die Einträge eines Zip- (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z-, .rar-, .cbr- oder .tar.gz-Archivs mit Größen und Prüfsumme auf; das Archiv bleibt unverändert. | Datei | `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - Standard sha256; `--read-entry`; `--ignore-case`; `--encoding` | Nur Lesen | `filedo archive list E:\Builds\app.apks` |
| `archive extract` | Entpackt einen Eintrag, eine Auswahl oder ein ganzes Zip- (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z-, .rar-, .cbr- oder .tar.gz-Archiv und prüft jeden Eintrag. | Datei | `--reject-links`; `--max-ratio` (>= 1); `--ignore-case`; `--entry`; `--out`; `to`; `--entries-from`; `--replace`; `--text`; `--encoding`; `--base64` | Teilweise umkehrbar | `filedo archive extract E:\Builds\app.apks --entry base.apk --out D:\Work\base.apk` |
| `archive test` | Testet ein Zip- (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z-, .rar- oder .cbr-Archiv: liest jeden Eintrag und prüft Größe und Prüfsumme. | Datei |  | Nur Lesen | `filedo archive test E:\Builds\app.apks` |
| `archive add` | Fügt einem vorhandenen Zip-Archiv (auch .apk, .apks, .aab, .jar, .msix, .appx) Dateien und Ordner (mit ihrem ganzen Inhalt) in der angegebenen Reihenfolge hinzu; die übrigen Einträge behalten ihre gespeicherten Bytes. | Datei, Ordner | `--name-in-archive`; `--replace`; `--create`; `--names-from`; `--from`; `--entry`; `--entries-from`; `--stdin` | Dauerhaft | `filedo archive add E:\Builds\app.apks D:\Work\extra.apk D:\Work\notes.txt` |
| `restore` (auch `-restore`) | Entpackt eine FileDO-Sicherung (Zip oder versiegelt) und baut den Ordner wieder auf. | Datei, Sicherer Container (.fd-sec), Ordner | `to`; `suffix`; `del`; `into-existing` | Umkehrbar | `filedo restore E:\Backups\Photos.zip to D:\Restored` |
| `secure` | Packt Dateien oder Ordner in einzelne passwortgeschützte .fd-sec-Container. | Datei, Ordner, Dateimaske | `to`; `rename`; `suite2`; `del`; `wipe`; `--items-from` | Teilweise umkehrbar, Bestätigung erforderlich | `filedo secure --items-from items.txt pe:MY_PASS` |
| `unsecure` | Holt eine Datei oder einen Ordner nach Eingabe des Passworts aus einem .fd-sec-Container. | Sicherer Container (.fd-sec), Dateimaske, Ordner | `here`; `to`; `rename`; `start`; `del` | Umkehrbar | `filedo secret.txt.fd-sec unsecure pe:MY_PASS` |
| `reveal` | Öffnet eine Datei aus einem .fd-sec-Container in ihrem Programm - aus einer schreibgeschützten temporären Kopie, die danach entfernt wird. | Sicherer Container (.fd-sec) | `-rw` | Umkehrbar | `filedo holiday.fd-sec reveal` |
| `fdsec info` (auch `fds info`) | Zeigt die Kennwerte eines .fd-sec-Containers. Das Passwort wird gebraucht. | Sicherer Container (.fd-sec) |  | Nur Lesen | `filedo fdsec info c.fd-sec pe:MY_PASS` |
| `fdsec verify` (auch `fds verify`) | Prüft, ob ein .fd-sec-Container vollständig und unverändert ist. Das Passwort wird gebraucht. | Sicherer Container (.fd-sec) |  | Nur Lesen | `filedo fdsec verify c.fd-sec pe:MY_PASS` |
| `fdsec list` (auch `fds list`) | Einträge eines Containers mit Größe und Datum auflisten, ohne etwas zu schreiben. | Sicherer Container (.fd-sec) |  | Nur Lesen | `filedo fdsec list c.fd-sec pe:MY_PASS` |
| `fdsec extract` (auch `fds extract`) | Ausgewählte Einträge in einen Ordner oder in einen temporären Ordner entpacken, der danach entfernt wird. | Sicherer Container (.fd-sec), Ordner | `to`; `--temp`; `--entry`; `--entries-from` | Umkehrbar | `filedo fdsec extract c.fd-sec to D:\out --entry docs/a.txt pe:MY_PASS` |

**Virtuelle Datenträger**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `eject` | Ein USB-Laufwerk sicher entfernen; hält Windows es fest, werden die Programme genannt, die es noch benutzen. | Laufwerk |  | Umkehrbar | `filedo eject E: --retry-locked 30s --json` |
| `vd new` (auch `create`) | Erstellt einen neuen .fdd-Container oder eine Partition. | Virtueller Datenträger (.fdd), GPT-Partition | `size`; `profile` (`plain`, `fast`, `ram`, `vault`) - Standard plain | Umkehrbar | `filedo vd new` |
| `vd mount` (auch `mnt`, `attach`) | Hängt einen .fdd-Container als Laufwerksbuchstaben ein. | Virtueller Datenträger (.fdd) | `as`; `ro`; `norepair` | Umkehrbar, Erfordert Administratorrechte | `filedo vd mount` |
| `vd run` | Hängt einen .fdd-Container ein, führt Befehle mit {root}/{drive} aus, sichert und hängt aus. | Virtueller Datenträger (.fdd) | `as`; `ro`; `rw`; `nosave`; `verify`; `--unmount-retry` (>= 0s duration) - Standard 5s; `norepair` | Teilweise umkehrbar, Erfordert Administratorrechte | `filedo vd run` |
| `vd unmount` (auch `umount`, `detach`) | Hängt einen eingehängten virtuellen Datenträger aus. | Virtueller Datenträger (.fdd), Laufwerk | `nosave`; `force` | Umkehrbar, Erfordert Administratorrechte, Bestätigung erforderlich | `filedo vd unmount` |
| `vd info` (auch `i`) | Zeigt Kopfmetadaten eines .fdd-Containers oder einer Partition. | Virtueller Datenträger (.fdd) |  | Nur Lesen | `filedo vd info` |
| `vd verify` (auch `vfy`) | Prüft Struktur und Datenintegrität des Containers. | Virtueller Datenträger (.fdd) |  | Nur Lesen | `filedo vd verify` |
| `vd export` (auch `extract`, `ext`) | Exportiert das Rohabbild eines virtuellen Datenträgers. | Virtueller Datenträger (.fdd), Datei | `format` (`raw`, `vhd`) | Umkehrbar | `filedo vd export` |
| `vd save` | Schreibt geänderte RAM-Profil-Blöcke in den Container. | Virtueller Datenträger (.fdd), Laufwerk |  | Umkehrbar | `filedo vd save` |
| `vd compact` (auch `shrink`) | Gibt ungenutzten Speicherplatz in einem .fdd-Container frei. | Virtueller Datenträger (.fdd) |  | Umkehrbar | `filedo vd compact` |
| `vd grow` (auch `resize`) | Vergrößert die logische Größe eines .fdd-Containers. | Virtueller Datenträger (.fdd) | `size` | Umkehrbar | `filedo vd grow` |
| `vd format` | Formatiert das Volume in einem virtuellen Datenträger. | Virtueller Datenträger (.fdd) | `fs` (`ntfs`, `exfat`) - Standard ntfs; `force`; `label` | Dauerhaft, Erfordert Administratorrechte, Bestätigung erforderlich | `filedo vd format` |
| `vd chkdsk` | Prüft oder repariert das Dateisystem im virtuellen Datenträger. | Virtueller Datenträger (.fdd) | `fix`; `force` | Teilweise umkehrbar, Erfordert Administratorrechte | `filedo vd chkdsk` |
| `vd seal` | Versiegelt einen virtuellen Datenträger in eine geschützte Kopie. | Virtueller Datenträger (.fdd) | `nopass` | Umkehrbar | `filedo vd seal` |
| `vd clone` | Klont einen virtuellen Datenträger mit neuer Kennung. | Virtueller Datenträger (.fdd) | `nopass` | Umkehrbar | `filedo vd clone` |
| `vd pass` | Ändert Passwort oder Schlüssel eines virtuellen Datenträgers. | Virtueller Datenträger (.fdd) | `new` | Umkehrbar | `filedo vd pass` |
| `vd destroy` (auch `erase`) | Zerstört einen virtuellen Datenträger oder eine Partition endgültig. | Virtueller Datenträger (.fdd), GPT-Partition | `force`; `wipe` | Dauerhaft, Bestätigung erforderlich | `filedo vd destroy` |
| `vd list` (auch `ls`) | Listet registrierte virtuelle Datenträger auf. | Kein Ziel |  | Nur Lesen | `filedo vd list` |
| `vd status` | Zeigt eingehängte Datenträger, Transport und Herunterfahrschutz. | Kein Ziel |  | Nur Lesen | `filedo vd status` |
| `vd add` | Registriert einen vorhandenen .fdd-Container unter einem Namen. | Virtueller Datenträger (.fdd) | `as` | Umkehrbar | `filedo vd add` |
| `vd forget` | Entfernt einen Container aus der Liste ohne Dateilöschung. | Virtueller Datenträger (.fdd) |  | Umkehrbar | `filedo vd forget` |
| `vd auto` | Aktiviert oder deaktiviert automatisches Einhängen beim Anmelden. | Virtueller Datenträger (.fdd) | `trigger` (`logon`) | Umkehrbar | `filedo vd auto` |
| `vd share` | Konfiguriert die Freigabe über FMS für Windows. | Virtueller Datenträger (.fdd) | `state` (`on`, `off`); `ro`; `as` | Umkehrbar | `filedo vd share` |
| `vd open` | Öffnet einen freigegebenen Datenträger in FMS für Windows. | Virtueller Datenträger (.fdd) |  | Umkehrbar | `filedo vd open` |
| `vd close` | Schließt einen freigegebenen Datenträger in FMS für Windows. | Virtueller Datenträger (.fdd) | `force` | Umkehrbar | `filedo vd close` |
| `vd autostart` | Schaltet den Autostart freigegebener Datenträger in FMS um. | Virtueller Datenträger (.fdd) | `state` (`on`, `off`) | Umkehrbar | `filedo vd autostart` |
| `vd stop` | Stoppt ungenutzte Block-Server, wenn nichts eingehängt ist. | Kein Ziel |  | Umkehrbar | `filedo vd stop` |
| `vd autorepair` | Einstellungen der automatischen Reparatur virtueller Datenträger lesen oder setzen. | Kein Ziel | `status`; `mount` (`on`, `off`) - Standard on; `sight` (`on`, `off`) - Standard off | Umkehrbar | `filedo vd autorepair mount off` |
| `vd disks` | Listet physische Datenträger und freien GPT-Speicher auf. | Kein Ziel |  | Nur Lesen | `filedo vd disks` |
| `vd image` | Exportiert ein Rohabbild eines Partitionsdatenträgers. | Virtueller Datenträger (.fdd) |  | Umkehrbar | `filedo vd image` |
| `vd adopt` | Übernimmt eine vorhandene FileDO-GPT-Partition in die Liste. | GPT-Partition | `as` | Umkehrbar, Erfordert Administratorrechte | `filedo vd adopt` |
| `vd guard` | Schaltet den Schutz beim Herunterfahren ein oder aus oder prüft ihn. | Kein Ziel | `action` (`on`, `off`, `run`, `status`) | Umkehrbar, Erfordert Administratorrechte | `filedo vd guard` |
| `vd register` | Registriert die .fdd-Dateizuordnung und Explorer-Befehle. | Kein Ziel | `-all-users` | Umkehrbar | `filedo vd register` |
| `vd unregister` | Entfernt die .fdd-Dateizuordnung und Explorer-Befehle. | Kein Ziel | `-all-users` | Umkehrbar | `filedo vd unregister` |

**Werkzeuge und Automatisierung**

| Befehl | Was er tut | Gilt für | Parameter | Sicherheit | Beispiel |
|---|---|---|---|---|---|
| `assistant` | Öffnet einen vorhandenen Ordner in einem installierten KI-Assistenten; mit --list werden stattdessen die installierten Assistenten aufgelistet. | Ordner | `--use`; `--list` | Umkehrbar | `filedo assistant C:\Work\site --use claude` |
| `lock acquire` | Eine Koordinationssperre nehmen. | Datei | `--reason`; `--wait`; `--owner-pid` | Umkehrbar | `filedo lock acquire D:\Work\build.lock --reason "nightly build" --wait 5m --json` |
| `lock status` | Zustand und Inhaber einer Sperrdatei anzeigen. | Datei |  | Nur Lesen | `filedo lock status D:\Work\build.lock --json` |
| `lock release` | Eine Koordinationssperre freigeben. | Datei | `--token` | Umkehrbar | `filedo lock release D:\Work\build.lock --token 0123456789abcdef0123456789abcdef` |
| `watch` | Einen Ordner auf Änderungen beobachten. | Ordner | `--recursive`; `--include`; `--exclude`; `--debounce` - Standard 200ms; `--duration`; `--jsonl` | Nur Lesen | `filedo watch D:\Work\out --recursive --duration 10m --jsonl` |
| `tail` | Einer wachsenden Protokolldatei folgen. | Datei | `--contains`; `--pattern`; `--from-start`; `--duration`; `--jsonl` | Nur Lesen | `filedo tail D:\Work\build.log --contains ERROR --duration 5m` |
| `tempdir` | Anzeigen, wo der TEMP-Ordner liegt. | Kein Ziel |  | Nur Lesen | `filedo tempdir --json` |
| `tempdir set` | Den TEMP-Ordner verschieben. | Ordner |  | Umkehrbar | `filedo tempdir set D:\Temp --dry-run` |
| `tempdir restore` | Den TEMP-Ordner wiederherstellen. | Kein Ziel |  | Umkehrbar | `filedo tempdir restore --dry-run` |
| `process stop` | Einen oder mehrere geprüfte lokale Prozesse (oder ihre Prozessbäume mit --tree) nach Handle-Bindung, Identitäts- und Sicherheitsprüfung beenden. | Kein Ziel | `--pid` (>= 1 pid); `--name`; `--started`; `--path-under`; `--cmdline-contains`; `--tree`; `--force`; `--wait` - Standard 3s; `--settle`; `--allow-missing` | Dauerhaft, Bestätigung erforderlich | `filedo process stop --pid 1234 --name worker.exe --dry-run --json` |
| `process watch` | Einen lokalen Prozess oder seinen Baum eine Zeit lang messen und nach optionalen Budgets bewerten. | Kein Ziel | `--pid` (>= 1 pid); `--name`; `--tree`; `--interval` - Standard 1s; `--duration`; `--max-working-set`; `--max-private`; `--max-handles` (>= 1); `--max-growth`; `--samples` | Nur Lesen | `filedo process watch --pid 1234 --duration 30s --max-private 500MB --json` |
| `replace-text` (auch `text-replace`, `treplace`) | Ersetzt Klartext oder .NET-Regex-Muster (--regex) und fügt Zeilen ein, an oder entfernt sie atomar unter Erhalt von Kodierung und Zeilenenden. | Datei, Ordner | `--summary`; `--old-file`; `--new-file`; `--pairs`; `--plan`; `--regex`; `--insert-after`; `--insert-before`; `--append`; `--delete-lines`; `--expect`; `--allow-shrink`; `--max-shrink` (1..99 percent); `--allow-empty`; `--encoding`; `--literal-newlines`; `--line-endings` (`auto`, `crlf`, `lf`) | Umkehrbar | `filedo replace-text D:\Work\cfg.ini --old-file old.txt --new-file new.txt --dry-run` |
| `write-text` (auch `writetext`, `wtext`) | Schreibt exakten Text atomar aus --text oder --stdin in eine Datei oder fügt ihn mit --append am Ende an; eine bestehende Datei wird ohne --replace nicht geändert. | Datei | `--text`; `--stdin`; `--replace`; `--append`; `--at`; `--truncate`; `--encoding`; `--bom`; `--base64`; `--create-parents`; `--if-changed`; `--line-endings` (`auto`, `crlf`, `lf`); `--expect-version`; `--no-flush`; `--fill`; `--set-length`; `--writes-from` | Dauerhaft | `filedo write-text notes.txt --text "Hello UTF-8" --json` |
| `wait` (auch `wait-for`, `waitfor`) | Wartet innerhalb eines Zeitlimits auf eine Datei-, Ordner-, Protokoll-, Prozess- oder Gerätebedingung. | Datei, Ordner, Kein Ziel | `--exists`; `--absent`; `--stable` (>= 1ms duration) - Standard 2s; `--unlocked`; `--contains`; `--from-start`; `--pid` (>= 1 pid); `--any`; `--all`; `--allow-missing`; `--device`; `--timeout` (>= 1ms duration); `--for` (>= 0ms duration); `--poll` (>= 10ms duration) - Standard 200ms; `--name`; `--port`; `--closed`; `--probe-timeout` (>= 1ms duration) - Standard 1s; `--while-pid` (>= 1 pid); `--listen-pid` (>= 1 pid); `--url`; `--status`; `--method` (`HEAD`, `GET`) - Standard HEAD; `--no-follow`; `--request-timeout` (>= 1ms duration) - Standard 5s; `--message`; `--kind` (`stop`, `pause`, `attention`, `info`); `--agent-id`; `--project`; `--ticket` | Nur Lesen | `filedo wait D:\Build\out.zip --stable 2s --timeout 60s` |
| `run` | Ein beliebiges Programm mit Ausgabe in ein Protokoll starten, bei Zeit- oder Stillegrenze beenden oder im Hintergrund lassen und über die Laufnummer steuern. | Kein Ziel | `--timeout` (>= 1ms duration); `--silence-timeout` (>= 1ms duration); `--log`; `--err-log`; `--max-log-bytes` (>= 1 bytes) - Standard 50MB; `--tail` (>= 1) - Standard 20; `--max-errors` (>= 1) - Standard 20; `--error-pattern`; `--cwd`; `--keep-descendants`; `--echo`; `--detach`; `--lock`; `--lock-wait` (>= 1ms duration); `--lock-reason`; `--sandbox` (`none`, `light`, `strict`, `vm`) - Standard none; `--sandbox-ro`; `--sandbox-rw`; `--sandbox-net`; `--sandbox-max-memory` (>= 1 bytes); `--sandbox-max-processes` (>= 1); `--sandbox-cpu` (1..100); `--running`; `--limit` (>= 1) | Teilweise umkehrbar | `filedo run --timeout 10m --silence-timeout 2m -- go test ./...` |
| `probe-port` | Bis zu 64 TCP-Ziele host:port parallel prüfen und open, refused, timeout oder dns-error samt Laufzeit melden (nur lesend). | Kein Ziel | `--timeout` (>= 1ms duration) - Standard 3s; `--concurrency` (1..32) - Standard 16 | Nur Lesen | `filedo probe 127.0.0.1:8080 127.0.0.1:9222 --timeout 2s --json` |
| `ping` | Sendet ICMPv4- oder ICMPv6-Echo-Anfragen ohne Administratorrechte an einen Host und meldet Erreichbarkeit und Antwortzeit (nur lesend). | Kein Ziel | `--count` (1..100) - Standard 1; `--timeout` (1ms..60s duration) - Standard 3s | Nur Lesen | `filedo ping 127.0.0.1 --count 2 --timeout 2s --json` |
| `fetch check` | Webadresse prüfen: Status, Zieladresse, Weiterleitungen, Inhaltstyp und -länge, Antwortzeit und Ablauf des TLS-Zertifikats (nur Lesen). | Kein Ziel | `<url>`; `--method` (`HEAD`, `GET`) - Standard HEAD; `--fingerprint`; `--timeout` - Standard 15s; `--max-redirects` - Standard 10; `--no-follow` | Nur Lesen | `filedo fetch check https://example.com --json` |
| `fetch get` | Eine Datei über HTTP oder HTTPS atomar herunterladen, mit Prüfsummenvergleich und Fortsetzen. | Kein Ziel | `<url>`; `<dst>`; `--expect`; `--sha256`; `--sha384`; `--sha512`; `--sha1`; `--md5`; `--crc32`; `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - Standard sha256; `--header`; `--replace`; `--timeout`; `--max-redirects` - Standard 10 | Dauerhaft | `filedo fetch get https://example.com/file.zip file.zip --sha256 <hex> --json` |
| `from` (auch `batch`, `script`) | Führt eine Liste von FileDO-Befehlen aus einer Textdatei aus, einen pro Zeile. | Listen- oder Plandatei | `--reset`; `--stop-on-error` | Teilweise umkehrbar, Bestätigung erforderlich | `filedo from commands.lst` |
| `chain` | Führt FileDO-Schritte aus Argumenten, stdin oder Datei mit Vorabprüfung und Gates aus. | Listen- oder Plandatei, Kein Ziel | `--step`; `--as`; `--require`; `--stdin`; `--file`; `--detail-file`; `--overwrite`; `--with-data`; `--continue-on-error`; `--stop-on-error`; `--items-from`; `--jsonl`; `--max-step-data` (1B..64MB bytes) | Teilweise umkehrbar, Bestätigung erforderlich | `filedo chain --step "D:\Src info" --as info` |
| `apply` (auch `apply-plan`) | Wendet einen gespeicherten --plan-out-Plan an, nachdem Datei-Snapshots mit dem Datenträger abgeglichen wurden; jedes kollidierende Element folgt seinem eigenen Feld decision (keep, skip, replace in den Papierkorb, newer, rename). | Listen- oder Plandatei | `del` (`del`, `move`); `move-dir` | Umkehrbar, Bestätigung erforderlich | `filedo apply temp\plan.json --dry-run` |
| `receipt verify` | Prüft das SHA-256-Integritätssiegel einer Quittung und optional Dateigrößen und -Hashes auf dem Datenträger. | Listen- oder Plandatei | `--check-files` | Nur Lesen | `filedo receipt verify proof.json --check-files` |
| `hist` (auch `history`) | Zeigt, was FileDO zuletzt getan hat. | Kein Ziel | `count` (>= 1 entries) - Standard 10 | Nur Lesen | `filedo hist 10` |
| `fdsec register` (auch `fds register`) | Fügt dem Explorer das Menü File DO.. und den Dateityp .fd-sec hinzu. | Kein Ziel | `-all-users` | Umkehrbar | `filedo fdsec register` |
| `fdsec unregister` (auch `fds unregister`) | Entfernt aus dem Explorer genau das, was Register hinzugefügt hat. | Kein Ziel | `-all-users` | Umkehrbar | `filedo fdsec unregister` |
| `query system` | Zeigt Windows-Build, Architektur, Laufzeit, Kerne und Arbeitsspeicher. | Kein Ziel |  | Nur Lesen | `filedo query system --json` |
| `query cpu` | Misst die gesamte Windows-CPU-Auslastung über ein kurzes Intervall. | Kein Ziel |  | Nur Lesen | `filedo query cpu --json` |
| `query firmware` | Zeigt Hersteller und Modell des Mainboards, BIOS-Version und -Datum sowie die Mikrocode-Revision der CPU. | Kein Ziel |  | Nur Lesen | `filedo query firmware --json` |
| `query memory` | Physischen und zugesicherten Speicher, Auslagerungsdateien, Kernel-Pools und die größten Programme anzeigen. | Kein Ziel | `--limit` (1..500) - Standard 10; `--group` (`name`, `tree`, `none`) - Standard name | Nur Lesen | `filedo query memory --group tree --limit 5 --json` |
| `query processes` | Listet laufende Prozesse mit PID, Elternprozess, Pfad, Speicher und Startzeit auf, durchsucht Befehlszeilen, zeigt Prozessbäume oder Top-Verbraucher nach Speicher/CPU. | Kein Ziel | `--name`; `--pid` (>= 1 pid); `--details`; `--modules`; `--threads`; `--cmdline`; `--tree`; `--top` (`memory`, `cpu`); `--limit` (1..500); `--sample` - Standard 1s; `--no-group` | Nur Lesen | `filedo query processes --json` |
| `query ports` | TCP- und UDP-Ports mit Adressen, Status, PID, Programmname, Pfad und Befehlszeile auflisten oder einen freien lokalen Port liefern. | Kein Ziel | `--listen`; `--protocol` (`tcp`, `udp`, `all`); `--port` (1..65535); `--pid` (>= 1); `--name`; `--address`; `--free`; `--range`; `--host` - Standard 127.0.0.1 | Nur Lesen | `filedo query ports --listen --json` |
| `query adapters` | Netzwerkadapter mit Status, Typ, MAC, MTU, IPv4- und IPv6-Adressen, Gateways und DNS-Servern auflisten. | Kein Ziel | `--all`; `--match` | Nur Lesen | `filedo query adapters --json` |
| `query neighbors` | IPv4- und IPv6-Nachbartabelle (ARP/ND) des Betriebssystems auflisten: Adresse, MAC, Status und Schnittstelle, optional nach IP-Adresse gefiltert. | Kein Ziel | `<ip>` | Nur Lesen | `filedo query neighbors --json` |
| `query dns` | A-, AAAA-, CNAME-, MX-, NS-, TXT- und PTR-Einträge mit der Abfragedauer ermitteln. | Kein Ziel | `<host>`; `--type` (`a`, `aaaa`, `cname`, `mx`, `ns`, `txt`, `ptr`, `all`) - Standard all; `--timeout` - Standard 5s | Nur Lesen | `filedo query dns localhost --type a --json` |
| `query drives` | Listet lokale Laufwerke mit Bezeichnung, Dateisystem und freiem Speicher auf. | Kein Ziel |  | Nur Lesen | `filedo query drives --json` |
| `query devices` | Vorhandene Windows-Geräte mit Hardware- und Instanzkennung und Problemstatus auflisten oder nach Klasse oder Text filtern. | Kein Ziel | `--class`; `--match` | Nur Lesen | `filedo query devices --json` |
| `query git` | Liest Repository-Stamm, Branch, Status und Git-Commits zu einer Datei. | Datei | `--limit` (>= 1 commits) | Nur Lesen | `filedo query git --limit 5 -- README.md` |
| `query vm` | Listet die Hyper-V-Gäste dieses Computers mit Zustand, Laufzeit, Speicher, Prozessoren, Netzwerkadressen und Datenträgerdateien auf, oder einen Gast mit genauem Namen. | Kein Ziel | `--name` | Nur Lesen | `filedo query vm --json` |
| `query past` | Fragt aufgezeichnete Prozesse, Systemlast oder Ordneränderungen beim FileDO-Dienst ab; zeigt Lücken zuerst. | Kein Ziel | `<topic>` (`processes`, `load`, `folders`); `--last` - Standard 1h; `--from`; `--to`; `--name`; `--text`; `--path`; `--limit` (1..1000) - Standard 100 | Nur Lesen | `filedo query past processes --last 2h --json` |
| `query path` | Einen Programmnamen im Suchpfad auflösen: alle Treffer der Reihe nach, der gestartete, verdeckte Kopien und fehlerhafte Ordner. | Kein Ziel | `<program>` | Nur Lesen | `filedo query path git --json` |
| `query certificates` | Einen Zertifikatspeicher des Benutzers oder des Computers auflisten: Antragsteller, Aussteller, Fingerabdruck und Gültigkeit; nie einen privaten Schlüssel. | Kein Ziel | `--store` - Standard My; `--subject`; `--scope` (`user`, `machine`) - Standard user | Nur Lesen | `filedo query certificates --store My --subject "CN=" --json` |
| `query env` | Umgebungsvariablen dieses Prozesses, des Benutzers oder des Computers auflisten; was nach Geheimnis aussieht, wird verborgen. | Kein Ziel | `<name>`; `--match`; `--scope` (`process`, `user`, `machine`) - Standard process; `--reveal` | Nur Lesen | `filedo query env --match java --json` |
| `query apps` | Installierte Programme, Store-Pakete und Einträge von winget, Scoop und Chocolatey mit Version, Herausgeber und Geltungsbereich auflisten. | Kein Ziel | `--match`; `--source` (`desktop`, `store`, `winget`, `scoop`, `chocolatey`); `--all-entries` | Nur Lesen | `filedo query apps --match python --json` |
| `query registry` | Einen Registrierungsschlüssel lesen: Unterschlüssel und Werte mit Typ oder einen Wert; nicht vorhanden und Zugriff verweigert sind getrennte Antworten. | Kein Ziel | `<key>`; `--value`; `--limit` (1..5000) - Standard 200; `--reveal`; `--recurse` | Nur Lesen | `filedo query registry HKCU\Environment --json` |
| `query services` | Windows-Dienste mit Zustand, Startart, Prozessnummer, Konto und zugehörigem Programm auflisten oder filtern. | Kein Ziel | `--match`; `--state` (`running`, `stopped`, `paused`, `starting`, `stopping`, `resuming`, `pausing`) | Nur Lesen | `filedo query services --state running --json` |
| `query tasks` | Geplante Aufgaben aller Ordner mit Zustand, letztem Lauf und Ergebnis, nächstem Lauf und verpassten Läufen auflisten oder filtern. | Kein Ziel | `--match`; `--state` (`ready`, `running`, `queued`, `disabled`, `unknown`) | Nur Lesen | `filedo query tasks --match backup --json` |
| `query events` | Neueste Einträge der Ereignisprotokolle nach Protokoll, Quelle, Ebene, Ereignisnummer und Zeit lesen, nie mehr als die Grenze. | Kein Ziel | `--log`; `--source`; `--level`; `--id`; `--last` - Standard 24h; `--from`; `--to`; `--limit` (1..1000) - Standard 50 | Nur Lesen | `filedo query events --level error,critical --last 2h --json` |
| `task register` | Eine geplante Aufgabe registrieren, die ein Programm täglich oder bei der Anmeldung startet, mit Vorschau. | Kein Ziel | `name`; `--daily`; `--days`; `--logon`; `--start-in`; `--start-when-available`; `--time-limit` (>= 0s duration); `--priority` (0..10) - Standard 7; `--description`; `--run-level` (`limited`, `highest`) - Standard limited; `--run-only-if-idle`; `--idle-duration` (>= 1s duration); `--idle-wait` (>= 0s duration); `--stop-on-idle-end`; `--no-stop-on-idle-end`; `--restart-on-idle`; `--no-restart-on-idle`; `--replace`; `program`; `args` | Umkehrbar | `filedo task register NightlyCheck --daily 03:30 --dry-run -- cmd.exe /c exit 0` |
| `task remove` | Eine geplante Aufgabe entfernen, mit Vorschau und Rückgängig. | Kein Ziel | `name` | Umkehrbar | `filedo task remove NightlyCheck --dry-run` |
| `task show` | Eine geplante Aufgabe anzeigen: Status, letzter und nächster Lauf, Registrierungs-XML, Aktionen und Trigger. | Kein Ziel | `name` | Nur Lesen | `filedo task show \Microsoft\Windows\Defrag\ScheduledDefrag --json` |
| `power` | Einen Computer herunterfahren, neu starten, in den Energiesparmodus oder Ruhezustand versetzen, wecken oder seinen Bildschirm ausschalten. | Kein Ziel | `action` (`status`, `shutdown`, `restart`, `sleep`, `hibernate`, `screen-off`, `screen-on`, `wake`, `cancel`); `--delay` (0s..30d duration); `--wake-after` (30s..30d duration); `--mac`; `--reopen-apps`; `--force`; `--no-wait` | Teilweise umkehrbar | `filedo power status --json` |
| `vm start` | Startet einen Hyper-V-Gast nach Namen und wartet, bis er läuft. | Kein Ziel | `guest`; `--wait` (>= 1ms duration) - Standard 120s | Umkehrbar | `filedo vm start STAGING` |
| `vm stop` | Fährt einen Hyper-V-Gast über sein eigenes Herunterfahren aus und wartet, bis er aus ist. | Kein Ziel | `guest`; `--wait` (>= 1ms duration) - Standard 120s | Umkehrbar | `filedo vm stop STAGING` |
| `vm save` | Einen Hyper-V-Gast schlafen legen, indem sein Zustand gespeichert wird. | Kein Ziel | `guest`; `--wait` (>= 1ms duration) - Standard 120s | Umkehrbar | `filedo vm save STAGING` |
| `vm restart` | Einen Hyper-V-Gast neu starten. | Kein Ziel | `guest`; `--force`; `--wait` (>= 1ms duration) - Standard 120s | Umkehrbar | `filedo vm restart STAGING` |
| `vm resume` | Einen angehaltenen oder gespeicherten Hyper-V-Gast wecken. | Kein Ziel | `guest`; `--wait` (>= 1ms duration) - Standard 120s | Umkehrbar | `filedo vm resume STAGING` |
| `can` | Antworten, ob diese Kopie von FileDO einen Befehl und seine Optionen unterstützt. | Kein Ziel |  | Nur Lesen | `filedo can copy --keep-tree` |
| `copies` | Die Kopien von FileDO, ihre Versionen und die standardmäßig gestartete auflisten. | Kein Ziel |  | Nur Lesen | `filedo copies` |
| `mcp` | Startet den Model-Context-Protocol-Server, über den Agentenprogramme FileDO-Befehle aufrufen. | Kein Ziel |  | Teilweise umkehrbar | `filedo mcp` |
| `engine serve` | Startet eine bleibende NDJSON-Engine-Sitzung über private stdin- und stdout-Pipes. | Kein Ziel | `--idle-timeout` (>= 1ms duration) - Standard 60s | Teilweise umkehrbar | `filedo engine serve --idle-timeout 60s` |
| `commands` | Gibt die Liste aller unterstützten Befehle aus. | Kein Ziel | `--developer`; `--compact` | Nur Lesen | `filedo commands` |
| `version` (auch `--version`) | Gibt Produktname, Programmversion und Befehlssatzversion aus. | Kein Ziel |  | Nur Lesen | `filedo version` |
| `status` | Prüft, ob das FileDO-Fensterprogramm läuft und bereit ist. | Kein Ziel |  | Nur Lesen | `filedo status` |
| `show` (auch `ui`, `gui`, `-ui`, ``, ``, `--startup`, `--legacy-builder`) | Holt das Hauptfenster in den Vordergrund oder öffnet es. | Kein Ziel |  | Nur Lesen | `filedo show` |
| `quit` | Beendet das laufende FileDO-Fensterprogramm sauber. | Kein Ziel | `--stop-jobs` | Nur Lesen | `filedo quit` |
| `disk-manager show` (auch `dm`, `-dm`, `--disks`, `--startup --disks`) | Holt den Datenträger-Manager in den Vordergrund oder öffnet ihn. | Kein Ziel |  | Nur Lesen | `filedo disk-manager show` |
| `settings show` | Öffnet die Einstellungsseite im Hauptfenster. | Kein Ziel |  | Nur Lesen | `filedo settings show` |
| `tray start` (auch `--startup --tray`) | Startet das Fensterprogramm minimiert im Infobereich. | Kein Ziel |  | Nur Lesen | `filedo tray start` |
| `job list` | Listet laufende Vorgänge im Hauptfenster und Datenträger-Manager auf. | Kein Ziel | `--state` (`running`, `queued`, `done`, `all`) - Standard all | Nur Lesen | `filedo job list` |
| `job stop` | Stoppt laufende Vorgänge sauber und wartet auf den Abschluss. | Kein Ziel | `--id`; `--where` (`all`, `shell`, `manager`) - Standard all | Nur Lesen | `filedo job stop` |
| `job run` | Übergibt einen FileDO-Befehl an den Auftragshost im Infobereich und antwortet sofort mit seiner Lauf-ID. | Kein Ziel | `--place` (`now`, `line`, `queue`) - Standard now; `--queue`; `--origin` (`owner`, `schedule`, `agent`, `script`) - Standard script | Umkehrbar | `filedo job run --place line -- copy C:\Photos E:\Backup\Photos` |
| `job start` | Einen wartenden Auftrag des Auftragsdienstes jetzt starten, an seiner Reihe oder Warteschlange vorbei. | Kein Ziel | `--id` | Umkehrbar | `(filedo job start --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.outcome` |
| `job continue` | Einen angehaltenen Auftrag als neuen Lauf erneut ausführen und dort fortsetzen, wo der Befehl das kann. | Kein Ziel | `--id` | Umkehrbar | `(filedo job continue --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.runId` |
| `job move` | Einen wartenden Auftrag in eine benannte Warteschlange verschieben. | Kein Ziel | `--id`; `--queue` | Umkehrbar | `filedo job move --id j20261217120000-1a2b3c4d --queue NAS` |
| `job hold` | Eine benannte Warteschlange anhalten, sodass sie keinen Auftrag startet, oder mit --off freigeben. | Kein Ziel | `--queue`; `--off` | Umkehrbar | `filedo job hold --queue NAS` |
| `exchange status` | Status, Server und aktive Funktionen des Austauschkontos von FileDO Commander offline melden. | Kein Ziel | `--result` | Nur Lesen | `filedo exchange status` |
| `exchange sign-in` | FileDO Commander ohne Fenster an einem Austauschkonto anmelden oder eines registrieren. | Kein Ziel | `--server`; `--connection-file`; `--login`; `--secret-file`; `--code`; `--invitation-word-file`; `--fingerprint`; `--device-name`; `--replace`; `--result` | Umkehrbar | `filedo exchange sign-in --server exchange.example.org:443 --login anna --secret-file C:\temp\pass.txt` |
| `exchange sign-out` | Ordnerfreigaben aufheben, Berechtigungen löschen und FileDO Commander abmelden. | Kein Ziel | `--yes`; `--result` | Umkehrbar | `filedo exchange sign-out --yes` |
| `exchange link` | Diesen Computer und ein anderes Gerät über eine einmalige Verknüpfungsdatei verbinden. | Kein Ziel | `--out`; `--overwrite`; `--from`; `--device-name`; `--result` | Umkehrbar | `filedo exchange link --out device-link.fmslink` |
| `exchange devices` | Die Geräte des Austauschkontos auflisten und welche davon mit diesem Computer verknüpft sind. | Kein Ziel | `--result` | Nur Lesen | `filedo exchange devices` |
| `exchange device-remove` | Ein Gerät aus den verknüpften Geräten Ihres Kontos entfernen. | Kein Ziel | `--device`; `--yes`; `--result` | Umkehrbar | `filedo exchange device-remove --device <id> --yes` |
| `exchange mode` | Den lokalen Ziel-Zugriffsmodus dieses PCs zwischen personal und strict umschalten. | Kein Ziel | `personal\|strict` (`personal`, `strict`); `--yes`; `--result` | Umkehrbar | `filedo exchange mode strict --yes` |
| `antivirus status` | Melden, ob die eigenen Dateien von FileDO in den Ausschlüssen von Microsoft Defender stehen. | Kein Ziel |  | Nur Lesen | `filedo antivirus status` |
| `antivirus add` | Die eigenen Dateien und Prozesse von FileDO zu den Ausschlüssen von Microsoft Defender hinzufügen. | Kein Ziel | `--yes` | Umkehrbar, Erfordert Administratorrechte | `filedo antivirus add --yes` |
| `antivirus remove` | Die eigenen Dateien und Prozesse von FileDO aus den Ausschlüssen von Microsoft Defender entfernen. | Kein Ziel |  | Umkehrbar, Erfordert Administratorrechte | `filedo antivirus remove` |
| `open` (auch `{path}`, `--mount {path}`, `--mount-ro {path}`, `--unmount {path}`, `--info {path}`, `--verify {path}`, `--compact {path}`, `--password {path}`, `--seal {path}`, `--export {path}`) | Öffnet einen .fdd- oder .fd-sec-Container in einem eigenen Fenster. | Virtueller Datenträger (.fdd), Sicherer Container (.fd-sec), Datei | `--path`; `--mode` (`mount`, `mount-ro`, `unmount`, `info`, `verify`, `compact`, `password`, `seal`, `export`) - Standard mount | Nur Lesen | `filedo_win.exe open --path C:\a\secret.fd-sec` |
| `data append` | Kompakte JSON-Zeilen prüfen und unter exklusiver Windows-Dateisperre kodierungs- und zeilenendetreu an ein JSONL-Journal anhängen. | Datei | `--record`; `--stdin`; `--record-file`; `--lines`; `--format` (`jsonl`); `--encoding` | Dauerhaft | `filedo data append D:\Logs\events.jsonl --record "{\"event\":\"ok\"}" --json` |
| `data patch` | Gezielte Feldänderungen oder Löschungen atomar auf eine JSON-, XML-, INI- oder CSV-Datei anwenden, mit --dry-run-Vorschau und Undo-Journal. | Datei | `--set`; `--delete`; `--ops`; `--string`; `--create`; `--no-undo`; `--format` (`json`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Umkehrbar | `filedo data patch D:\Config\app.json --set server.port=8443 --dry-run --json` |
| `android log` | Liest Android-Logcat über adb mit Zeitlimit, App-, Tag- und Level-Filtern sowie Zeilenlimit oder wartet auf Text. Löscht logcat nie ohne --clear. | Kein Ziel | `--app`; `--tag`; `--level` (`V`, `D`, `I`, `W`, `E`, `F`, `verbose`, `debug`, `info`, `warn`, `error`, `fatal`); `--limit` (1..5000); `--timeout` - Standard 5s; `--contains`; `--from-start`; `--all`; `--clear` | Teilweise umkehrbar | `filedo android log --host adb --app com.example.app --level W --limit 100 --json` |
| `android packages` | Listet installierte Android-Pakete mit versionName und versionCode über adb auf oder installiert eine lokale .apk als datenerhaltendes Update. Deinstalliert nie und löscht keine App-Daten. | Kein Ziel | `--name`; `--third-party`; `--system`; `--limit` (>= 1); `--install` | Teilweise umkehrbar | `filedo android packages --host adb --third-party --json` |
| `agents list` | Agenten aller konfigurierten Projekte auflisten. | Kein Ziel | `--project`; `--state` (`alive`, `silent`) | Nur Lesen | `filedo agents list --json` |
| `agents send` | Gezielte Koordinationsnachricht senden. | Kein Ziel | `--kind` (`stop`, `pause`, `attention`, `info`); `--to-agent`; `--to-project`; `--to-ticket`; `--text`; `--ticket`; `--path`; `--ttl-minutes` (>= 1); `--expires-at`; `--msg-id`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Umkehrbar | `filedo agents send --kind attention --to-agent agent-2 --text "Check shared config" --json` |
| `agents read` | Gezielte Agentennachrichten lesen. | Kein Ziel | `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket`; `--kind`; `--target-type` (`agent`, `project`, `ticket`); `--target-value`; `--include-confirmed`; `--include-others`; `--include-expired`; `--sent-by-me`; `--no-delivery-ack` | Umkehrbar | `filedo agents read --agent-id agent-2 --project app --json` |
| `agents confirm` | Agentennachricht bestätigen. | Kein Ziel | `--msg-id`; `--note`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Umkehrbar | `filedo agents confirm msg-20261229-070000-abcdef123456 --agent-id agent-2 --json` |
| `agents ask` | Eine Frage in einem begrenzten Agenten-Q&A-Austausch stellen. | Kein Ziel | `--to-agent`; `--exchange`; `--ticket`; `--text`; `--max-rounds` (>= 1); `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Umkehrbar | `filedo agents ask --to-agent agent-2 --ticket T-42 --text "Which edge case applies?" --json` |
| `agents answer` | Eine Frage in einem offenen Agenten-Q&A-Austausch beantworten. | Kein Ziel | `--exchange`; `--text`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Umkehrbar | `filedo agents answer --exchange qa-20261229-070000-abcdef123456 --text "Handle empty input first." --agent-id agent-2 --json` |
| `agents exchanges` | Agenten-Q&A-Austausche auflisten. | Kein Ziel | `--id`; `--ticket`; `--status` (`open`, `closed`); `--project` | Nur Lesen | `filedo agents exchanges --ticket T-42 --status open --json` |
| `session start` | Eine verwaltete Sitzung anhand eines Profilnamens starten. | Kein Ziel | `--profile`; `--cwd`; `--prompt`; `--title`; `--model`; `--env`; `--slot`; `--wait` (>= 0); `--sender`; `--agent-id`; `--project`; `--ticket` | Umkehrbar | `filedo session start --profile worker --cwd C:\work --prompt "Run checks" --json` |
| `session list` | Verwaltete Sitzungen auflisten. | Kein Ziel | `--all` | Nur Lesen | `filedo session list --json` |
| `session status` | Status einer verwalteten Sitzung prüfen. | Kein Ziel | `<id>` | Nur Lesen | `filedo session status sess-0123456789abcdef --json` |
| `session output` | Sitzungsausgabe ab einem Byte-Offset lesen. | Kein Ziel | `<id>`; `--offset` (>= 0 bytes) - Standard 0; `--max-bytes` (>= 1 bytes); `--follow` (>= 0) | Nur Lesen | `filedo session output sess-0123456789abcdef --offset 0 --max-bytes 65536 --json` |
| `session message` | Nachricht an eine laufende Sitzung senden. | Kein Ziel | `<id>`; `--text`; `--sender` | Teilweise umkehrbar | `filedo session message sess-0123456789abcdef --text "Status update?" --json` |
| `session interrupt` | Einen Sitzungszug unterbrechen. | Kein Ziel | `<id>` | Umkehrbar | `filedo session interrupt sess-0123456789abcdef --json` |
| `session stop` | Verwaltete Sitzung stoppen. | Kein Ziel | `<id>`; `--grace` (>= 0) | Teilweise umkehrbar | `filedo session stop sess-0123456789abcdef --grace 2s --json` |
| `session resources` | Live-Host-Ressourcen, Sitzungs-Slots und Geräte anzeigen. | Kein Ziel |  | Nur Lesen | `filedo session resources --json` |
| `gateway status` | Zustand der gemeinsamen MCP-Engine anzeigen. | Kein Ziel |  | Nur Lesen | `filedo gateway status --json` |
| `gateway stop` | Gemeinsame MCP-Engine beenden. | Kein Ziel | `--force` | Teilweise umkehrbar | `filedo gateway stop --json` |
| `gateway enable` | Gemeinsames MCP-Gateway einschalten. | Kein Ziel |  | Umkehrbar | `filedo gateway enable --json` |
| `gateway disable` | Gemeinsames MCP-Gateway ausschalten. | Kein Ziel |  | Umkehrbar | `filedo gateway disable --json` |
| `devices` (auch `devices list`) | Konfigurierte Computer, Android-Geräte, aktuelle Erreichbarkeit und aktuellen Leasinginhaber anzeigen. | Kein Ziel | `--fresh`; `--kind` (`windows`, `android`); `--name`; `--timeout` (1ms..60s duration) | Nur Lesen | `filedo devices --json` |
| `devices claim` | Geräteleasing(s) exklusiv für diese Sitzung und Kennung belegen. | Kein Ziel | `<target>`; `--any`; `--reason`; `--holder`; `--session`; `--project`; `--owner-pid` (>= -1) - Standard 0; `--transcript` | Umkehrbar | `filedo devices claim node:box-a --reason "smoke test" --json` |
| `devices release` | Ein oder mehrere Geräteleasings nach Eigentümerprüfung freigeben. | Kein Ziel | `<target>`; `--all`; `--holder`; `--session`; `--owner-session` | Umkehrbar | `filedo devices release node:box-a --json` |
| `devices renew` | Aktivitätszeitstempel eigener Geräteleasings verlängern. | Kein Ziel | `<target>`; `--all`; `--holder`; `--session` | Umkehrbar | `filedo devices renew node:box-a --json` |
| `devices sweep` | Verwaiste oder abgelaufene Leasingdateien im konfigurierten Speicher bereinigen. | Kein Ziel |  | Umkehrbar | `filedo devices sweep --json` |
| `priv status` | Aktive privilegierte Kategorienschalter dieses Kontos anzeigen. | Kein Ziel |  | Nur Lesen | `filedo priv status --json` |
| `priv service` | Typisierte, protokollierte Windows-Dienstaktionen über den Hintergrunddienst ausführen. | Kein Ziel |  | Teilweise umkehrbar | `filedo priv service restart MyTestSvc --json` |
| `priv env` | Systemumgebungsvariablen umkehrbar über den Hintergrunddienst verwalten. | Kein Ziel | `--expand` | Umkehrbar | `filedo priv env set APP_MODE staging --json` |
| `priv firewall` | Mit FileDO markierte Windows-Firewallregeln über den Hintergrunddienst verwalten. | Kein Ziel | `--direction` (`in`, `out`) - Standard in; `--action` (`allow`, `block`) - Standard allow; `--protocol` (`tcp`, `udp`, `any`) - Standard tcp; `--local-ports`; `--remote-ports`; `--program`; `--profile` (`domain`, `private`, `public`, `any`) - Standard any | Umkehrbar | `filedo priv firewall list --json` |
| `priv hosts` | Einen verwalteten, umkehrbaren Block in der hosts-Datei bearbeiten. | Kein Ziel | `--entry` | Umkehrbar | `filedo priv hosts set dev-local --entry 127.0.0.1=app.local --json` |
| `priv installer` | Lokales Installationsprogramm nach verbindlicher SHA-256-Prüfung still starten. | Kein Ziel | `--sha256`; `--timeout`; `--arg` | Teilweise umkehrbar | `filedo priv installer run C:\Temp\setup.msi --sha256 <64-hex> --json` |
| `priv run` | Ein freigegebenes Programm unter dem separaten Schalter elevated-run starten. | Kein Ziel | `--cwd`; `--sha256`; `--timeout`; `--arg` | Teilweise umkehrbar | `filedo priv run C:\Tools\approved.exe --json -- --version` |
| `priv rollback` | Schnappschüsse privilegierter Operationen auflisten oder wiederherstellen. | Kein Ziel |  | Umkehrbar | `filedo priv rollback list --json` |
| `shell open` | Eine Datei, einen Ordner oder eine URL per ShellExecuteExW ohne Blockierung öffnen. | Kein Ziel | `target`; `--verb`; `--params`; `--working-dir`; `--show` (`normal`, `minimized`, `maximized`, `hidden`) - Standard normal | Teilweise umkehrbar | `filedo shell open https://example.com --dry-run --json` |
| `shell reveal` | Datei oder Ordner in FileDO Commander (Standard, falls installiert) oder Windows Explorer anzeigen. | Kein Ziel | `path`; `--app` (`auto`, `commander`, `explorer`) - Standard auto | Nur Lesen | `filedo shell reveal C:\work\note.txt --app explorer --dry-run --json` |
| `shell shortcut read` | Ziel, Argumente, Arbeitsordner, Beschreibung, Symbol und Fensterstil aus einer .lnk-Datei lesen. | Kein Ziel | `path` | Nur Lesen | `filedo shell shortcut read C:\work\app.lnk --json` |
| `shell shortcut create` | Eine .lnk-Verknüpfung mit Ziel, Argumenten, Arbeitsordner, Symbol und Fensterstil erstellen. | Kein Ziel | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0) - Standard 0; `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) - Standard normal; `--overwrite` | Umkehrbar | `filedo shell shortcut create C:\work\app.lnk --target C:\Windows\notepad.exe --dry-run --json` |
| `shell shortcut update` | Ziel, Argumente, Arbeitsordner, Beschreibung, Symbol oder Fensterstil einer .lnk-Datei teilweise ändern. | Kein Ziel | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0); `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) | Umkehrbar | `filedo shell shortcut update C:\work\app.lnk --description Notes --dry-run --json` |
| `shell recycle list` | Papierkorbelemente mit Originalpfad, Größe, Löschzeit und ID auflisten. | Kein Ziel | `--drive`; `--match`; `--limit` (>= 0) - Standard 0 | Nur Lesen | `filedo shell recycle list --limit 10 --json` |
| `shell recycle restore` | Ein bestimmtes Element per ID oder Originalpfad wiederherstellen. | Kein Ziel | `--id`; `--original-path`; `--target-dir`; `--drive` | Umkehrbar | `filedo shell recycle restore --id C:ABC123 --dry-run --json` |
| `shell recycle empty` | Papierkorb endgültig leeren; erfordert --confirm EMPTY. | Kein Ziel | `--drive`; `--confirm`; `--force`; `--yes` | Dauerhaft, Bestätigung erforderlich | `filedo shell recycle empty --dry-run --json` |
| `shell handler` | Schreibgeschützte Abfrage der Windows-Zuordnung für Erweiterung, Pfad oder URI-Schema. | Kein Ziel | `target`; `--verb` - Standard open | Nur Lesen | `filedo shell handler .txt --json` |
| `shell drive list` | Aktuelle und gespeicherte Windows-Netzlaufwerkszuordnungen anzeigen. | Kein Ziel |  | Nur Lesen | `filedo shell drive list --json` |
| `shell drive connect` | UNC-Freigabe per --password-env oder interaktivem --prompt verbinden. | Kein Ziel | `remote`; `--drive`; `--username`; `--password-env`; `--persistent`; `--prompt` | Umkehrbar | `filedo shell drive connect \\server\share --drive Z: --password-env SHARE_PW --dry-run --json` |
| `shell drive disconnect` | Laufwerksbuchstaben oder alle Zuordnungen einer UNC-Freigabe entfernen. | Kein Ziel | `target`; `--update-profile`; `--force` | Umkehrbar | `filedo shell drive disconnect Z: --dry-run --json` |
| `shell clipboard read` | Text oder CF_HDROP-Dateiliste mit Größenlimit und Geheimnisprüfung lesen. | Kein Ziel | `--format` (`auto`, `text`, `files`) - Standard auto; `--secret-mode` (`warn`, `refuse`, `mask`) - Standard warn | Nur Lesen | `filedo shell clipboard read --format auto --json` |
| `shell clipboard write` | Text oder CF_HDROP-Dateiliste mit Limit, Geheimnisprüfung und Datenschutz-Flags schreiben. | Kein Ziel | `--text`; `--file`; `--format` (`auto`, `text`, `files`) - Standard auto; `--secret-mode` (`warn`, `refuse`) - Standard warn; `--private` | Umkehrbar | `filedo shell clipboard write --text hello --dry-run --json` |
| `shell clipboard clear` | Lokale Zwischenablage mit begrenzten Wiederholungen leeren. | Kein Ziel |  | Dauerhaft | `filedo shell clipboard clear --dry-run --json` |

<!-- END GENERATED: command-reference -->

#### Kurzformen des fill-Befehls
| Befehl | Entspricht | Zweck |
|--------|------------|-------|
| `filedo D: fill` | `filedo D: fill 100` | Standardmäßig 100 MB füllen |
| `filedo D: f` | `filedo D: fill 100` | Kurzform |
| `filedo D: f del` | `filedo D: fill 100 del` | Mit automatischem Löschen |
| `filedo D: f d` | `filedo D: fill 100 delete` | Kurze Form mit automatischem Löschen |

#### Kurzformen für copy und wipe
| Befehl | Entspricht | Zweck |
|--------|------------|-------|
| `filedo copy A B` | `filedo folder A copy B` | Allgemeiner Kopierbefehl |
| `filedo A cp B` | `filedo A copy B` | Kurze copy-Form |
| `filedo A w` | `filedo A wipe` | Kurze wipe-Form |

### Modifikatoren
| Flag | Zweck | Beispiel |
|------|-------|----------|
| `del` | Automatisches Löschen nach Operation | `filedo E: test del` |
| `nodel` | Testdateien behalten | `filedo C: speed 100 nodel` |
| `short` | Nur kurze Ausgabe | `filedo D: speed 100 short` |
| `max` | Maximale Größe (10GB) | `filedo C: speed max` |
| `old` | Neueste als Original behalten (für cd) | `filedo D:\Photos cd old del` |
| `new` | Älteste als Original behalten (für cd) | `filedo E:\Photos cd new move F:\Dups` |
| `abc` | Alphabetisch letztes behalten (für cd) | `filedo C: cd abc` |
| `xyz` | Alphabetisch erstes behalten (für cd) | `filedo C: cd xyz list dups.lst` |
| `-y`, `--yes` | Rückfragen bei `cd`, `delete`, `move`, `compare del`, `clean` und `wipe` überspringen (bei `wipe` verlangen gefährliche Ziele weiter die Konsoleneingabe) | `filedo D:\Photos cd old del -y` |
| `--json` | Genau eine maschinenlesbare JSON-Zeile bei jedem Vorgang ausgeben (ohne Banner, ohne `compare`-Berichtsdatei; nennt bei Rückfragen das fehlende Flag) | `filedo copy D:\Src E:\Dst --json` |
| `replace`, `--replace` | Erlaubt `copy` (und Varianten) oder `move`, abweichende Dateien zu ersetzen und die vorherige Version mit Undo-Nummer in den Papierkorb zu verschieben | `filedo copy D:\Src E:\Dst replace` |
| `--permanent`, `--no-undo` | Erlaubt `delete`, `move`, `copy .. replace` (bzw. `replace-text` mit `--no-undo`), dauerhaft fortzufahren, wenn der Papierkorb nicht verfügbar oder zu klein ist | `filedo delete \\nas\share\old.tmp --yes --permanent` |
| `--turbo`, `--fastest` | Worker-Anzahl, Speicher und Puffer für höchsten Durchsatz maximieren (unvereinbar mit `--background`) | `filedo copy D:\Src E:\Dst --turbo` |
| `--background`, `--bg` | CPU-, E/A- und Speicherpriorität senken, um den PC reaktionsfähig zu halten (unvereinbar mit `--turbo`) | `filedo copy D:\Src E:\Dst --background` |
| `--verified`, `--verify-write` | Geschriebene Bytes auf das Medium leeren und am Windows-Cache vorbei (`FILE_FLAG_NO_BUFFERING`) per SHA-256 prüfen (getrennt von `hash --verify`) | `filedo copy D:\Src E:\Dst --verified` |

---

## Befehle für Skripte und Agenten

Mit `filedo query help` sehen Sie die lokalen Windows- und Git-Abfragen. `filedo query system --json` liefert die Windows-Buildnummer, die Betriebszeit, die Anzahl logischer Prozessoren und den verfügbaren physischen Arbeitsspeicher. Weitere Abfragen zeigen die Prozessorauslastung, laufende Prozesse, freien Speicherplatz auf lokalen Laufwerken, angeschlossene Geräte und die letzten Commits zu einer Datei. Der Dateiverlauf verwendet Git für Windows und verfolgt Umbenennungen im lokalen Arbeitsverzeichnis. `filedo <Datei> info` zeigt Dateidaten, `filedo sizes <Ordner>` die Gesamtgrößen von Ordnern.

Jede Konsolenoperation (`list`, `sizes`, `hash`, `delete`, `move`, `undo`, `copy .. replace`, `replace-text`, `text-info`, `wait` sowie `copy`, `compare`, `check`, `backup`, `restore`, `wipe`, `fdsec` und `vd`) akzeptiert ebenfalls `--json` für eine einheitliche Antwortzeile, und `filedo commands --json` listet sowohl die weitergeleiteten Fensterbefehle als auch alle Konsolenfamilien und -operationen auf.

Ein Skript, eine geplante Aufgabe, eine Verknüpfung oder ein Entwicklerwerkzeug kann das **bereits laufende** FileDO-Fenster mit `filedo <Befehl>` um etwas bitten. Die schon laufende Kopie erledigt die Arbeit, und der Befehl endet mit ihrer Antwort als Exitcode - eine zweite Kopie öffnet sich nicht. Die vollständige Liste steht in [`docs/CLI.md`](docs/CLI.md); sie wird aus dem Manifest erzeugt, das `filedo commands --json` ausgibt.

| Befehl | Was er tut | Wenn kein Fenster läuft |
|--------|------------|-------------------------|
| `filedo commands [--json]` | Alle Befehle auflisten; `--json` gibt das Manifest selbst aus | Funktioniert trotzdem |
| `filedo version [--json]` | Produktname, Version, Version des Befehlssatzes | Funktioniert trotzdem |
| `filedo status [--json]` | Läuft das Fensterprogramm und ist es bereit: Version, Prozess-ID, offene Fenster, laufende Läufe | Exit 11 |
| `filedo show` | Das Hauptfenster in den Vordergrund holen | Startet FileDO |
| `filedo quit [--stop-jobs]` | Das laufende FileDO schließen; ein laufender Lauf führt zur Ablehnung (Exit 11), außer `--stop-jobs` beendet die Läufe vorher | Nichts zu tun, Exit 0 |
| `filedo disk-manager show` | Die Datenträgerverwaltung in den Vordergrund holen | Startet FileDO nur mit der Datenträgerverwaltung |
| `filedo settings show` | Die Einstellungsseite öffnen | Startet FileDO |
| `filedo tray start` | FileDO verborgen mit Symbol im Infobereich starten | Startet es |
| `filedo job list [--json]` | Laufende Läufe und Vorgänge in der Warteschlange; ohne Dateinamen | Funktioniert trotzdem (aus den Laufprotokollen) |
| `filedo job stop [--where all\|shell\|manager]` | Die Läufe sanft anhalten, wie die Schaltfläche Stopp, und warten | Nichts anzuhalten, Exit 0 |
| `filedo job run [--place now\|line\|queue] -- <Befehl>` | Einen FileDO-Befehl an den Auftragshost des Infobereich-Programms übergeben und sofort mit der Lauf-ID antworten | Startet FileDO |
| `filedo job start --id <Lauf-ID>` | Einen wartenden Auftrag jetzt starten, an Reihe oder Warteschlange vorbei | Exit 11 |
| `filedo job continue --id <Lauf-ID>` | Einen gestoppten Auftrag als neuen Lauf erneut ausführen | Exit 11 |
| `filedo job move --id <Lauf-ID> --queue <Name>` | Einen wartenden Auftrag in eine benannte Warteschlange verschieben | Exit 11 |
| `filedo job hold --queue <Name> [--off]` | Eine benannte Warteschlange anhalten, damit sie keinen Auftrag startet, oder mit `--off` freigeben | Exit 11 |

Exitcodes (einheitlich für alle Befehle): 0 erledigt, 1 der Befehl lief, aber der Vorgang ist fehlgeschlagen, 2 nicht belegt (nicht klassifiziert, Zeitgrenze oder Absturz), 10 Aufruf falsch oder Bestätigung verweigert, 11 läuft nicht, Ziel fehlt oder ist beschäftigt, 12 keine Berechtigung oder Konsolen-Bestätigung nötig, 13 zu wenig Platz, 14 E/A- oder Zielnamen-Fehler, 15 Netzwerkfehler, 16 gestoppt, 20 falsches Passwort/Manipulation, 21 beschädigter Container, 22 nicht unterstützt, 23 Transport nicht verfügbar, 24 Container belegt. Mit `--json` antwortet jeder Vorgang in einer einheitlichen JSON-Zeile (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`); Textausgaben schließen mit `Result: <Befehl> | <Verdict> (exit <N>[, reason: <r>])`.

Jeder Befehl in der Tabelle oben ist *sicher* - er ändert nur die eigenen Fenster und Läufe von FileDO und liest keine Ihrer Dateien -, außer den fünf job-Befehlen (`job run`, `job start`, `job continue`, `job move` und `job hold`), die Arbeit an den Auftragshost übergeben und zur Klasse *verlässt den Rechner* gehören. Ein Befehl jeder anderen Klasse wird mit Exit 12 abgelehnt, bis Sie in den Einstellungen **Anderen Programmen erlauben, FileDO um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten** einschalten; sie ist aus, bis Sie sie einschalten, und kein Befehl ändert sie. Die Befehle laufen über eine lokale Pipe, die nur Ihr eigenes Windows-Konto in Ihrer eigenen Sitzung erreicht - nie über das Netzwerk.

Die sechs Schalter, die die Build-Skripte aufrufen - `filedo_win.exe selftest run`, `help-pages build --out <Ordner>`, `screens capture --out <Ordner>`, `menu-icons write --out <Ordner>`, `ui-drive run --out <Ordner>` und `ui-showcase capture --out <Ordner>` - sind ebenfalls Befehle und laufen in einem eigenen Prozess.

Entwicklerwerkzeuge und Agenten können `docs/CLI.md` lesen und `filedo commands --json` ausführen, um zu sehen, worum man FileDO bitten kann; den Zustand des Produkts liefern ohne Screenshot `filedo status`, `filedo job list` und `filedo vd status json`. Anleitung: [Befehle für Skripte und Agenten](https://serzhyale.github.io/FileDO/de/guides/commands.html).

`filedo run --sandbox light|strict|vm -- <Programm>` führt ein Programm, dem Sie nicht vertrauen, abgeschottet aus, mit den Ordnern, die Sie freigeben (`--sandbox-ro`, `--sandbox-rw`); `vm` benötigt Windows Sandbox.

### FileDO als MCP-Server für Agenten

`filedo mcp` startet FileDO als Server für das Model Context Protocol (MCP), sodass ein Agentenprogramm Datei- und Systemschritte über FileDO erledigen kann. Er spricht JSON-RPC über stdin und stdout und läuft nur unter Windows, mit den Protokollversionen 2026-07-28, 2025-11-25 und 2025-06-18. Der Client muss `filedo` finden: Das Microsoft-Store-Paket, das MSI und winget legen es in den `PATH`; beim ZIP geben Sie den vollständigen Pfad zu `filedo.exe` an.

In Claude Code oder Codex binden Sie ihn mit einem Befehl ein:

```
claude mcp add --scope user filedo -- filedo mcp
codex mcp add filedo -- filedo mcp
```

Andere Clients nehmen denselben Befehl in ihren JSON-Einstellungen:

```json
{ "mcpServers": { "filedo": { "command": "filedo", "args": ["mcp"] } } }
```

Bei vielen Agenten gleichzeitig lässt `filedo gateway enable` deren Server eine gemeinsame Hintergrund-Engine nutzen und nur etwa halb so viel Speicher belegen; standardmäßig ist das aus.

Der Agent erhält Funktionen für:

- Auflistungen und Ordnergrößen, Prüfsummen und Vergleichen;
- Suchen und Lesen von Text, auch in ZIP-Archiven, sowie Bearbeiten und Schreiben von Textdateien;
- Kopieren, Verschieben und Löschen (einzeln oder im Stapel), Rückgängigmachen und Warten auf eine Datei, einen Prozess oder einen Port;
- Dateidaten, laufende Prozesse und den vom Dienst FileDOServ aufgezeichneten Verlauf des Computers;
- Android-Protokolle und -Pakete, Energieaktionen, Geräte und Reservierungen (Leases);
- Hintergrundläufe, verwaltete Sitzungen und Nachrichten zwischen Agenten;
- Systemabfragen, Netzwerkprüfungen, Prozesssteuerung, Datendateien, Dateiwerkzeuge, Archive, geplante Aufgaben und virtuelle Maschinen;
- das Öffnen von Dateien und Links, Verknüpfungen, den Papierkorb, verbundene Netzlaufwerke und die Zwischenablage (`desktop`, standardmäßig an);
- nachdem ein Administrator sie eingeschaltet hat: externe Programme, mehrstufige Ketten und einige Administratoraufgaben über den FileDO Service (`privileged`).

Die Antworten sind JSON. Mit `host` laufen die Funktionen, die das unterstützen, auf einem eingerichteten Windows-Computer über SSH oder auf einem Android-Gerät über adb.

Vor dem Einbinden:

- **Löschen und Verschieben über MCP sind endgültig** - nichts landet im Papierkorb. Das gilt auch für Dateien, die `copy` oder `copy_batch` mit `replace` überschreiben, und für Text, den `replace_text` oder `write_text` ändern. `undo` macht Läufe aus der Befehlszeile rückgängig, die den Papierkorb benutzt haben; Befehle innerhalb einer Agentensitzung benutzen ihn nicht, solange `FILEDO_NO_RECYCLE=0` nicht gesetzt ist.
- **Die Zwischenablage steht dem Agenten ohne jede Einstellung offen:** `desktop` kann sie lesen, schreiben und leeren. Zum Leeren des Papierkorbs genügt das Bestätigungswort, das der Agent selbst übergibt.
- `delete`, `move` und `move_batch` verlangen `yes`, und der Agent übergibt es selbst: FileDO fragt keinen Menschen. Die Berechtigungsabfragen Ihres Agentenprogramms sind die Stelle, an der ein Mensch zustimmt.
- Das Ausführen externer Programme ist aus, bis ein Administrator es einschaltet; für das Registrieren einer geplanten Aufgabe gilt dasselbe.
- Energieaktionen und Änderungen an virtuellen Maschinen erfordern in den Einstellungen den Schalter **Anderen Programmen erlauben, FileDO um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten**, der standardmäßig aus ist.

---

## Andere Computer und Android-Geräte

Tragen Sie einen Computer in `%LOCALAPPDATA%\FileDO\state\cli-settings.json` ein (`hosts`: `name`, `ssh`, optionale Ordner `readOnly`) und geben Sie `--host <Name>` an, um dort zu lesen, zu suchen, zu schreiben, zu kopieren, zu verschieben, zu löschen und rückgängig zu machen. `--from-host` und `--to-host` kopieren, verschieben und vergleichen zwischen Computern; eine kopierte Datei wird per SHA-256 geprüft. Der andere Computer braucht FileDO und eine SSH-Anmeldung per Schlüssel; FileDO speichert kein Passwort und öffnet keinen Port. Als `readOnly` aufgeführte Ordner werden aus der Ferne nie geändert.

Ein Android-Gerät ist `--host adb:<Seriennummer>` mit Ihrem eigenen `adb`: Dateien, Prozesse, Gerätedaten, `android log`, `android packages` und APK-Updates über die vorhandene Installation - nie Deinstallieren oder Daten löschen.

---

## FileDO Commander

FileDO Commander ist ein Dateimanager mit zwei Dateilisten, der zu FileDO gehört, im Stil von Norton Commander und Total Commander: Sie wählen Dateien und Ordner in zwei Listen, und FileDO kopiert, verschiebt und löscht sie, mit Rückgängig (`Umschalt+Entf` löscht endgültig). Einstellungen aus Total Commander übernimmt er nach einer Vorschau und ändert in Total Commander nichts.

![Das Fenster von FileDO Commander mit zwei Dateilisten](msix/screenshots/commander-de.png)

**Tasten:** `F5` kopieren, `F6` verschieben, `F7` neuer Ordner, `F8` löschen, `Strg+Umschalt+P` Befehlsliste, `F1` Hilfe - im Schema von Total Commander oder Norton Commander.

**Ordnerverlauf und angeheftete Ordner:** Die Schaltfläche in der Pfadzeile (oder `Alt+Down`) zeigt die zuletzt geöffneten Ordner, *Ganzer Verlauf..* durchsucht die Ordner beider Listen. Ein im Menü `Strg+D`, im Tab-Menü oder im Verlaufsfenster angehefteter Ordner bleibt als Schaltfläche unter den Tabs.

**Aufträge:** Die Dialoge zum Kopieren und Verschieben (`F5`/`F6`) bieten *Starten*, *Hintergrund* (ein Schreibauftrag pro Laufwerk oder Freigabe) und *Warteschlange* (`F2`, benannte Warteschlangen); eine Auftragsleiste unter den Dateilisten verfolgt jeden Auftrag mit Stopp, später fortsetzen und Rückgängig nach Laufnummer (`Strg+Z`), und FileDO im Infobereich bewahrt laufende und wartende Aufträge nach dem Schließen von Commander auf der Festplatte auf. Ein mit *Starten* begonnenes Kopieren oder Verschieben, das länger als eine Sekunde dauert, öffnet ein Fortschrittsfenster mit einem Gesamtbalken und, bei den meisten Kopien, einer Zeile je Datei; Sie können es im Fenster oder in den Einstellungen unter *Aufträge und Warteschlangen* abschalten.

**Anzeigen und Suchen:** `F3` zeigt Dateien (auch gigabytegroße Protokolle), `Ctrl+Q` eine Vorschau neben den Feldern, `Ctrl+Shift+F1` Miniaturen, `Alt+F7` sucht nach Namen und Text, Arbeitsliste und Zweigansicht (`Ctrl+B`) sammeln Dateien aus vielen Ordnern - siehe [Anzeigen und Suchen](https://serzhyale.github.io/FileDO/de/commander/view-and-search.html).

**Installation:** Im Setup-Programm und in der MSI ist *FileDO Commander* ein eigener Eintrag, der vorausgewählt ist und abgewählt werden kann. Er hat einen eigenen Ordner, einen Startmenü-Eintrag und den Befehl `filedo_commander`; ein Desktopsymbol und *Open in FileDO Commander* im Ordnermenü sind Untereinträge. Auch die ZIP-, winget- und Microsoft-Store-Pakete enthalten ihn.

**Sortieren, synchronisieren und umbenennen:** `Strg+Umschalt+D`, dann verschiebt eine Ziffer die markierten Dateien in einen der zehn in FastMediaSorter festgelegten Zielordner (`Umschalt` + Ziffer kopiert, nichts wird ersetzt); `Strg+M` benennt Gruppen mit Live-Vorschau, sechs Vorlagen und optionaler CyrFlip-Layoutkorrektur um, **Ordner vergleichen** prüft standardmäßig den Inhalt und synchronisiert in beide Richtungen über den Papierkorb, und **Duplikate finden** prüft Gruppen im Hintergrund mit einem Rückgängig - siehe [Sortieren, synchronisieren und umbenennen](https://serzhyale.github.io/FileDO/de/commander/sort-and-rename.html).

**Archive, Container, Telefon und Netzwerk:** öffnen Sie Archive wie Ordner (zip direkt durch FileDO, 7z, rar, tar, gz und iso über 7-Zip oder 7z und rar ohne 7-Zip in FastMediaSorter für Windows), sehen Sie kennwortgeschützte geheime `.fd-sec`-Container und virtuelle `.fdd`-Datenträger durch, erreichen Sie Netzwerkordner und ein per Kabel angeschlossenes Android-Telefon und arbeiten Sie über den Austauschserver und Google Drive mit all Ihren Geräten - siehe [Archive, Container, Telefon und Netzwerk](https://serzhyale.github.io/FileDO/de/commander/archives-phone-network.html). Verknüpfen Sie Ihre eigenen PCs mit einem QR-Code, einer Verknüpfungsdatei oder einem 6-stelligen Code; jeder bekommt eine eigene Schaltfläche auf der Laufwerksleiste. Ein verknüpfter PC im Modus **Persönlich** öffnet seine Laufwerke für Ihre anderen verknüpften Geräte zum Lesen und Schreiben und führt deren Befehle ohne Rückfrage aus; der Modus **Streng** bringt die Nachfragen zurück.

**Erweiterungen:** Sie können eigene schreiben - einen neuen Ort, neue Spalten, einen Betrachter oder eine Aktion, als eigenes Programm in einer beliebigen Sprache, das nur Sie installieren: siehe [eine Erweiterung schreiben](https://serzhyale.github.io/FileDO/de/commander/add-ons.html).

**Mehr:** [FileDO Commander auf der Produktseite](https://serzhyale.github.io/FileDO/de/commander/) - erste Schritte, Tasten, Aufträge, Einstellungen, [eigene Funktionen](https://serzhyale.github.io/FileDO/de/commander/own-functions.html) und [Ihre Programme leuchten auf](https://serzhyale.github.io/FileDO/de/commander/your-programs.html).

---

## GUI-Anwendung

Anleitung: [FileDO-Fenster (GUI) verwenden](https://serzhyale.github.io/FileDO/de/guides/gui-command-builder.html).

**FileDO GUI** (`filedo_win.exe`) - ein WPF-Fenster, geschrieben in VB.NET: links eine Leiste mit den Aufgaben, je Aufgabe eine nummerierte Seite - was bearbeitet wird, welche Parameter, dann Prüfen und Ausführen - plus eine Seite **«Befehl»**, der Experten-Baukasten, der jeden FileDO-Befehl zusammenstellt und ausführt, und eine Seite **«Über die Vorgänge»**, die jeden Vorgang in einfachen Worten erklärt:

- **Visuelle Zielauswahl** mit Optionsfeldern (Gerät/Ordner/Netzwerk/Datei)
- **Operationen-Dropdown** auf der Seite «Befehl» (Info, Geschwindigkeit, Füllen, Test, Bereinigen, Duplikat-Prüfung); **«Befehle ansehen..»** neben der Liste öffnet ein Fenster, das alle Operationen in sechs Gruppen zeigt - «Prüfen», «Aufräumen», «Kopieren», «Löschen», «Schützen», «Werkzeuge und Explorer» - mit je einer Zeile Beschreibung; **«Befehl verwenden»** oder ein Doppelklick übernimmt die Operation in die Liste, **«Ausführliche Beschreibungen»** öffnet die Seite «Über die Vorgänge» bei dieser Operation
- **Das Fenster merkt sich, was Sie benutzt haben**, von Sitzung zu Sitzung: die Ordner, die Sie wählen und bearbeiten (das Ziel und der Ort für das Ergebnis, der neben seinem Feld eine eigene Ordnerauswahl hat), die Befehle, die Sie ausgeführt haben - **«Zuletzt..»** auf der Seite «Befehl» listet die letzten 12 und setzt einen in die Befehlszeile zurück - sowie Operation, Ziel und Ergebnisort, bei denen die Seite «Befehl» verlassen wurde; **«Letzte Befehle und Ordner vergessen»** in diesem Menü leert alles. Ein Lauf mit `nohist`, eine Zeile mit Passwort und jeder Lauf bei ausgeschaltetem Laufverlauf in den Einstellungen werden nie gemerkt, Schalter ebenfalls nicht
- **Seite «Über die Vorgänge»** in der Leiste, neben «Befehl»: jede Operation mit ihrem Namen und einer Zeile Beschreibung; ein Klick auf den Namen öffnet den vollständigen Text in einfachen Worten - was sie tut, wann man sie nutzt und was sie ändert - mit einer Beispiel-Befehlszeile, und das Suchfeld oben (Ctrl+F) schränkt die Liste nach Name oder nach beliebigen Wörtern der Beschreibungen ein; eine Operation, die löscht, überschreibt, formatiert oder Administratorrechte braucht, sagt das offen, und **«Befehl verwenden»** öffnet die Seite «Befehl» mit dieser Operation
- **Eine Seite je Aufgabe** im Standardfenster - Kapazität, Geschwindigkeit, Info, Prüfung auf beschädigte Dateien, direkte Kapazitätsprüfung, Wiederherstellung, Duplikate, Vergleich, Bereinigen, Kopieren, Füllen, Löschen, die drei Aufgaben für geheime Dateien und das Sicherungspaar (sichern, wiederherstellen) - jede mit allen Optionen, die die CLI dafür annimmt, einschließlich aller neunundzwanzig `check`-Schalter
- **Parameter-Eingabe** mit Validierung
- **Echtzeit-Befehlsvorschau** auf der Seite «Befehl» zeigt äquivalenten CLI-Befehl
- **Durchsuchen-Button** für einfache Pfad-Auswahl
- **Fortschrittsverfolgung** mit Echtzeit-Ausgabe
- **Ein-Klick-Ausführung** mit Ausgabe-Anzeige
- **Seite «Über»**: wofür FileDO da ist, Build, Autor und Links zur Hilfe, zum Verzeichnis aller Themen, zur Website, zu allen Versionen mit Downloads und Updates, zum Quellcode, zur Support-Seite, zum Issue-Tracker, zur Datenschutzseite, zum Lizenztext und zu den weiteren Programmen des Autors, dazu das verwandte Programm Fast Media Sorter and Sharing und wofür es da ist. Das eigene Einstellungsfenster der Datenträgerverwaltung hat dieselben Seiten «Einstellungen» und «Über», einen Klick voneinander entfernt
- **Logs an den Autor senden** - die eine Schaltfläche auf dieser Seite packt die auf diesem Rechner gefundenen FileDO-Logs in ein Zip, öffnet den Ordner mit markierter Datei, legt den Pfad in die Zwischenablage und öffnet Ihr Mailprogramm mit ausgefüllter Adresse und Betreff. Das Zip sehen Sie zuerst selbst, und gesendet wird nichts, bevor Sie die Mail selbst abschicken

```bash
# Neben filedo.exe im portablen Zip
filedo_win.exe          # Windows GUI Interface
```

Die Seiten unter **«Schützen»** behandeln geheime `.fd-sec`-Dateien - eine Datei geheim machen, das Original zurückholen oder sie ohne Entpacken öffnen. Das Passwort ist maskiert und gelangt nie in eine Kommandozeile. Wird dem Fenster ein `.fd-sec`-Pfad direkt übergeben, öffnet es sich auf der Seite dieses Containers (`filedo_win.exe C:\a\x.fd-sec`); ein Doppelklick im Explorer nutzt das Fenster gar nicht - er führt **Unsecure and start** in der Konsole aus, wie oben beschrieben. «Verlauf», «Einstellungen» und «Über» haben eigene Seiten; das ältere Befehlsbaukasten-Fenster ist außer Dienst gestellt, und eine von Hand geschriebene Befehlszeile gehört auf die Seite **«Befehl»**. Die **Datenträgerverwaltung** - ein zweites Fenster für die virtuellen Datenträger, geöffnet mit **Ctrl+Shift+D**, der Schaltfläche oben rechts oder `filedo_win.exe --disks` - steht im Abschnitt *Virtuelle Datenträger* weiter oben.

**Funktionen:**
- Als WPF-Fenster in VB.NET gebaut, für eine native Windows-Erfahrung
- Automatische Befehlsvalidierung und Parameter-Überprüfung
- Echtzeit-Ausgabe mit Farbcodierung
- Integration mit der Haupt-CLI-Anwendung

---

## Erweiterte Funktionen

### Stapelverarbeitung
`commands.txt` erstellen:
```text
# Mehrere Geräte prüfen
device C: info
device D: test del
device E: speed 100
folder C:\temp clean
```

Ausführen: `filedo from commands.txt`

Exit-Codes (alle Operationen): **0 bestanden oder erledigt (auch sauberes Schließen der Sandbox bei `reveal`), 1 Defekt gefunden oder fehlgeschlagen, 2 nicht prüfbar (keine genauere Klasse, Timeout, Absturz), 10 Aufruf falsch oder fehlende Bestätigung, 11 Ziel nicht gefunden oder nicht bereit, 12 Zugriff, Administratorrechte oder interaktive Konsolen-Bestätigung nötig, 13 zu wenig Platz oder Ressourcen, 14 Hardware-, E/A- oder Zielnamen-Fehler, 15 Netzwerk- oder Freigabefehler, 16 vor dem Ende gestoppt, 20 falsches Passwort oder Manipulation, 21 beschädigter Container, 22 nicht unterstütztes Format/Merkmal, 23 Transport für virtuelle Datenträger nicht verfügbar, 24 virtueller Datenträger belegt.** Ein vor dem Stopp gefundener Defekt bleibt 1; im Batch (`from`) werden Container-Codes `20`/`21` zu `1` und andere `20-24` zu `2` gefaltet. Jede Operation liefert mit `--json` ein einheitliches Objekt (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`) und schließt Textausgaben mit `Result: <Befehl> | <Verdict> (exit <N>[, reason: <r>])`.

### Historien-Verfolgung
```bash
filedo hist              # Letzte 10 Operationen mit Urteil, Exit-Code und Grund anzeigen
filedo history           # Befehlshistorie anzeigen
# history.json speichert command, targetKind, exitCode, verdict, reason und success für alle Operationen
```

### Unterbrechungsunterstützung
```bash
# Alle langen Operationen unterstützen Ctrl+C Unterbrechung
# Eleganter Abbruch mit Bereinigung
# Kontextabhängige Unterbrechung an optimalen Punkten
```

### Netzwerk-Operationen
```bash
# SMB-Freigaben und Netzwerklaufwerke
filedo \\server\backup speed 100
filedo \\nas\storage test del
filedo network \\pc\share info
```

### Ordnervergleich & Bereinigung

`compare <source> <target> --strict` prüft die Übereinstimmung der Verzeichnisbäume: gleiche relative Pfade, Größen und Änderungszeiten ergeben `Passed` (Code 0); ein Unterschied ergibt `Failed` (Code 1); ein unvollständiger Vergleich ergibt `Not proven` (Code 2). Mit `--by-hash` werden gleich große Dateipaare nach Inhalt statt nach Zeit verglichen. Einfaches `compare` meldet Unterschiede weiterhin mit `Done` (Code 0); `--strict` lässt sich nicht mit Löschen verbinden. Beide Modi liefern `onlyInSource`, `onlyInTarget`, `differentFiles`, `sameFiles`, `totalSource` und `totalTarget` im Ergebnis von `--events`. Bei `check` liest `--max-files N` höchstens N Dateien (0 bedeutet unbegrenzt); `--resume` endet mit `Passed` (Code 0), wenn jede passende Datei einen unveränderten Eintrag in der Liste gut gelesener Dateien hat: `checkedFiles = 0`, und `skippedGoodFiles` zählt die früher geprüften Dateien.

```bash
# Zwei Ordner vergleichen und Bericht speichern
filedo compare D:\Data E:\Backup

# Vergleichen und löschen (fragt zuerst; Gelöschtes kommt in den Papierkorb: filedo undo <Nummer>)
# Wo der Papierkorb nicht geht (USB-Stick, SD-Karte, Netzwerkfreigabe), --permanent ergänzen - ohne Zurück
filedo cmp D:\Data E:\Backup del source  # in Source löschen, wenn in Target vorhanden
filedo cmp D:\Data E:\Backup del target  # in Target löschen, wenn in Source vorhanden
filedo cmp D:\Data E:\Backup del old     # ältere Seite löschen (mtime), Gleichheit: überspringen
filedo cmp D:\Data E:\Backup del new     # neuere Seite löschen (mtime), Gleichheit: überspringen
filedo cmp D:\Data E:\Backup del small   # kleinere Seite löschen, Gleichheit: überspringen
filedo cmp D:\Data E:\Backup del big     # größere Seite löschen, Gleichheit: überspringen
 
# Optionale Seiten-Einschränkung
filedo cmp D:\Data E:\Backup del small source  # nur wenn kleiner auf Source
filedo cmp D:\Data E:\Backup del big target    # nur wenn größer auf Target
filedo cmp D:\Data E:\Backup del old target    # nur wenn älter auf Target
filedo cmp D:\Data E:\Backup del new source    # nur wenn neuer auf Source
filedo cmp D:\Data E:\Backup del source --yes  # ohne Frage (Skripte); die Prüfungen bleiben
```

Hinweise: Abgleich per relativem Pfad; `del source` und `del target` löschen ein Paar nur, wenn Größe und Änderungszeit übereinstimmen (`--by-hash`: gleicher Inhalt; `--allow-mismatch`: jedes Paar) - ein abweichendes Paar wird gemeldet und bleibt; zwei Schreibweisen desselben Ordners oder ein Ordner im anderen werden abgelehnt; jede Löschregel nennt zuerst die Anzahl der Dateien und den Modus und fragt `(y/N)` - `--yes` (oder `-y`) überspringt die Frage, nie eine Prüfung, und ohne Antwort (geschlossenes stdin, ein Skript) wird nichts gelöscht und der Lauf endet mit Exit-Code 10; mtime für old/new; Windows ohne Groß-/Kleinschreibung, gelöscht wird unter dem echten Dateinamen; was nicht gelesen oder gelöscht werden konnte, endet mit Exit-Code 2; Logs: compare_report_*.log, delete_report_<mode>_*.log.

### Maschinenlesbare Ausgabe (`--json`)

Hängen Sie `--json` an jede Konsolenoperation (`copy`, `compare`, `info`, `list`, `sizes`, `hash`, `delete`, `move`, `undo`, `replace-text`, `text-info`, `wait`, `check`, `backup`, `restore`, `wipe`, `fdsec`, `vd`, `query`), um auf stdout genau eine JSON-Zeile (`schemaVersion`, `command`, `status`, `verdict`, `exitCode`, `reason`, `message`, `numbers`, `items`, `moreItems`, `data`) ohne Banner oder Fortschrittszeilen zu erhalten. `compare --json` legt keine `compare_report_*.log`-Datei im aktuellen Ordner an, interaktive Rückfragen werden sauber mit Nennung des nötigen Flags abgelehnt (`needs-confirmation` oder `needs-person`), `reveal --json` verlangt `--stop-file`, und `filedo commands --json` gibt das vollständige Manifest mit allen Konsolenoperationen aus.

```bash
filedo copy D:\Src E:\Dst --json
filedo compare D:\Data E:\Backup --strict --json
filedo commands --json
```

### Dateien, Ordnergrößen und Prüfsummen prüfen

`list`, `sizes` und `hash` lesen Verzeichnisse und Dateibytes, ohne Benutzerdateien zu verändern (nur `hash --write <Datei>` schreibt die angeforderte Prüfsummenliste; zum Neuschreiben von Dateien an Ort und Stelle mit neuem SHA-256 dient `rehash`). Bei `list`, `sizes`, `hash`, `text-info` und `wait` steht ein einzelner Buchstabe (`D`) für ein Laufwerk (`D:\`), während `copy` und `compare` ihn als Ordnernamen behandeln. Unlesbare Unterordner oder Dateien werden in `data.unreadable` (`data.incomplete: true`) genannt und enden mit einem Exit-Code ungleich 0 statt einer scheinbar vollständigen Summe.

```bash
filedo list D:\Work --name "*.log" --newer 2h --min-size 1M --sort size --limit 20
filedo sizes D:\Work --depth 2 --limit 15
filedo hash D:\Release\app.zip --expect <sha256>
filedo hash D:\Release --algo sha1 --write D:\Release\SHA1SUMS.txt
filedo hash D:\Release --check D:\Release\SHA1SUMS.txt --json
```

### Löschen, Verschieben und Ersetzen mit Rückgängigmachen

In einer gewöhnlichen Konsole verschieben `delete`, `move` und `copy .. replace` (oder `--replace`) ersetzte oder gelöschte Dateien in den Windows-Papierkorb und liefern eine nummerierte Undo-ID mit absturzsicherem Journal unter `%LOCALAPPDATA%\FileDO\state\undo\`. Aufbewahrungszeit und Größenlimit richtet sich nach den Windows-Papierkorbeinstellungen; FileDO führt keinen eigenen Speicher. Kann der Papierkorb einen Lauf nicht aufnehmen (Netzwerkfreigabe, deaktivierter Papierkorb oder über dem Limit), bricht FileDO vor Änderungen ab, sofern nicht `--permanent` (oder `--no-undo`) angegeben wird. `undo list` listet letzte Läufe auf, und `undo <run-id>` stellt Dateien wieder her, ohne neuere Konfliktdateien zu überschreiben, und meldet aus dem Papierkorb entfernte Einträge (Exit 2). Laufwerkswurzeln, Freigabewurzeln, Windows, Program Files und Benutzerprofil bleiben geschützt; `wipe` bleibt endgültig. Innerhalb einer erkannten Sitzung eines KI-Agenten oder Roboters löschen und überschreiben diese Befehle endgültig, ohne Rückgängig; mit `FILEDO_NO_RECYCLE=0` oder `--origin owner` bleibt das Rückgängigmachen erhalten.

```bash
filedo copy D:\Src E:\Dst replace
filedo move D:\Inbox\report.pdf to D:\Archive --yes
filedo delete D:\Temp\old.log --yes
filedo undo list
filedo undo 14
```

### Exakte Textersetzung und Textprüfung

`replace-text` liest alten und neuen Text aus `--old-file`/`--new-file` oder `--pairs <json>` (ohne Quoting-Verluste in der Konsole), bewahrt Kodierung, BOM, Zeilenenden und abschließenden Zeilenumbruch, erwartet standardmäßig genau einen Treffer (`--expect <N|all>`), unterstützt `--dry-run`, lehnt Binärdateien, unerwartete Trefferzahlen, das Leeren nichtleerer Dateien (`--allow-empty`) sowie das Schrumpfen von Dateien >= 32 B um mehr als 50% (`--allow-shrink`/`--max-shrink`) ab und schreibt mehrere Dateien atomar alles-oder-nichts, in einer gewöhnlichen Konsole mit Papierkorb-Undo (`--no-undo` ohne Papierkorb). `text-info` meldet Kodierung, BOM, Zeilenenden, `--only-mixed` und `--only-issues` nur lesend.

```bash
filedo text-info D:\Repo --only-mixed --only-issues
filedo replace-text D:\Cfg\app.ini --old-file old.txt --new-file new.txt --dry-run
filedo replace-text D:\Repo\a.txt D:\Repo\b.txt --pairs D:\pairs.json --expect all --json
```

### Auf Dateien, Protokolle und Prozesse warten

`wait` verlangt `--timeout <dur>` und endet, sobald eine Bedingung erfüllt ist: `--exists`, `--absent`, `--stable [<dur>]` (Standard `2s`), `--unlocked` (nennt haltende Prozesse über Windows Restart Manager), wiederholbares `--contains <text>` (ODER-Verknüpfung; liest neu angehängte Zeilen oder ab Dateianfang mit `--from-start`) oder `--pid <N>` (liefert den Exit-Code des Prozesses; wiederholen Sie den Schalter, um auf alle von mehreren Prozessen zu warten, oder ergänzen Sie `--any`, um beim ersten Ende aufzuhören). Bei `--port` beendet `--while-pid <N>` das Warten, wenn dieser Prozess vorher endet, und `--listen-pid <N>` wartet, bis dieser Prozess an einem TCP-Port lauscht, und nennt ihn. Lokale Laufwerke nutzen OS-Änderungsbenachrichtigungen, Netzwerkfreigaben fragen jede Sekunde ab (`--poll <dur>`). Zeitüberschreitung endet mit Exit `2` (`Not proven`) und `lastState`; Ctrl+C oder `--stop-file` mit Exit `16`.

```bash
filedo wait D:\Out\installer.msi --stable 3s --unlocked --timeout 2m
filedo wait D:\Out\build.log --contains "BUILD SUCCEEDED" --contains "BUILD FAILED" --timeout 10m --json
filedo wait --pid 4812 --timeout 5m --json
```

---

## Wichtige Hinweise

> **Fake-Kapazität-Erkennung**: Erstellt 100 Dateien (jeweils 1% Kapazität) mit **kontextabhängiger Unterbrechungsunterstützung**. Verwendet moderne zufällige Prüfmuster und optimierte Puffer-Verwaltung für zuverlässige Erkennung.

> **Verbesserte Unterbrechung**: Alle langen Operationen unterstützen **eleganten Ctrl+C-Abbruch** mit automatischer Bereinigung. Kontextabhängige Unterbrechungsprüfungen an optimalen Punkten für sofortige Reaktionsfähigkeit.

> **Überschreiben**: `fill <größe> del` überschreibt freien Speicherplatz mit optimierter Puffer-Verwaltung und kontextabhängigem Schreiben, damit sich nichts so leicht wiederherstellen lässt.

> **Testdateien**: Erstellt `FILL_*.tmp` und `speedtest_*.txt` Dateien. `clean` entfernt nur die, die FileDO geschrieben hat - mit FileDO-Namen und FileDO-Inhalt, sonst nichts -, nachdem es sie aufgelistet und nachgefragt hat; `--yes` beantwortet die Frage.

> **Gemeinsame Packages**: `fileduplicates` (Duplikaterkennung), `fsx` (Pfadidentität und atomares Schreiben ohne Ersetzen) und `statedir` (das Zustandsverzeichnis, `%LOCALAPPDATA%\FileDO\state`).

---

## Anwendungsbeispiele

<details>
<summary><b>USB/SD-Karten Authentizitätsprüfung</b></summary>

```bash
# Schnelltest mit Bereinigung
filedo E: test del

# Detaillierter Test, Dateien für Analyse behalten
filedo F: test

# Zuerst Festplatten-Infos prüfen
filedo E: info
```
</details>

<details>
<summary><b>Leistungs-Benchmark</b></summary>

```bash
# Schneller 100MB Test
filedo C: speed 100 short

# Maximaler Leistungstest (10GB)
filedo D: speed max

# Netzwerk-Geschwindigkeitstest
filedo \\server\backup speed 500
```
</details>

<details>
<summary><b>Überschreiben</b></summary>

```bash
# Freien Speicher mit Testdateien zu je 5000 MB füllen, dann löschen
filedo C: fill 5000 del

# Vorhandene Testdateien bereinigen
filedo D: clean

# Vor Festplatten-Entsorgung: den ganzen freien Speicher mit Dateien zu je 1000 MB überschreiben, dann löschen
filedo E: fill 1000 del
```
</details>

<details>
<summary><b>Duplikat-Suche und Verwaltung</b></summary>

```bash
# Duplikate im aktuellen Verzeichnis finden
filedo . check-duplicates

# Alte Duplikate finden und löschen (mit Abfrage je Datei)
filedo D:\Photos cd old del

# Dasselbe ohne Abfrage je Datei
filedo D:\Photos cd old del -y

# Neue Duplikate finden und in Backup verschieben
filedo E:\Photos cd new move E:\Backup

# Duplikat-Liste für spätere Verarbeitung speichern
filedo D: cd list duplicates.lst

# Gespeicherte Liste mit spezifischer Aktion verarbeiten
filedo cd from list duplicates.lst xyz del
```
</details>

---

## Technische Details

### Architektur
- **Modulares Design**: Aufgeteilt in spezialisierte Packages für bessere Wartbarkeit
- **Kontextabhängige Operationen**: Alle langen Operationen unterstützen eleganten Abbruch
- **Einheitliches Interface**: Gemeinsames `Tester` Interface für alle Speichertypen
- **Speicher-Optimierung**: Streaming-Operationen mit optimierter Puffer-Verwaltung
- **Plattformübergreifend**: Hauptunterstützung für Windows mit portabler Go-Codebasis

### Package-Struktur
```
FileDO/
├── main.go                    # Anwendungs-Einstiegspunkt
├── fsx/                      # Pfadidentität und atomares Schreiben
├── statedir/                 # Ort der Zustandsdateien (%LOCALAPPDATA%\FileDO\state)
├── fileduplicates/           # Datei-Duplikat-Verwaltung
│   ├── types.go              # Duplikat-Erkennungs-Interfaces
│   ├── duplicates.go         # Haupt-Duplikat-Logik
│   ├── duplicates_impl.go    # Implementierungsdetails
│   └── worker.go             # Hintergrundverarbeitung
├── filedo_wpf/              # VB.NET GUI-Anwendung
│   ├── FileDOGUI.sln        # Visual Studio Solution
│   ├── Program.vb           # Einstiegspunkt; das Fenster ist ShellForm.vb
│   └── bin/                 # Kompilierte GUI-Ausführdatei
├── command_handlers.go       # Befehlsverarbeitung
├── device_windows.go         # Geräte-Operationen
├── folder.go                 # Ordner-Operationen
├── network_windows.go        # Netzwerk-Speicher-Operationen
├── interrupt.go              # Unterbrechungsbehandlung
├── progress.go               # Fortschrittsverfolgung
├── main_types.go             # Legacy-Typdefinitionen
├── history.json              # Operationshistorie
└── hash_cache.json           # Hash-Cache für Duplikate
```

### Schlüsselfunktionen
- **Verbesserter InterruptHandler**: Thread-sichere Unterbrechung mit Kontext-Unterstützung
- **Optimierte Puffer-Verwaltung**: Dynamische Puffergrößenanpassung für optimale Leistung
- **Umfassende Tests**: Fake-Kapazität-Erkennung mit zufälliger Verifikation
- **Duplikat-Erkennung**: SHA-256-basierter Dateivergleich mit Caching und Byte-für-Byte-Prüfung vor jedem Löschen oder Verschieben
- **Stapelverarbeitung**: Skriptausführung mit Fehlerbehandlung
- **Historienführung**: JSON-basierte Operationsverfolgung

---

## Versionshistorie

**v2612300330** (Aktuell)
- **Eigene Geräte in FileDO Commander**: ein weiterer Windows-PC wird mit einem QR-Code, einer einmaligen Verknüpfungsdatei oder einem 6-stelligen Code verknüpft, ohne Serveradresse und Kennwort (der Austauschserver muss das Verknüpfen unterstützen). Verknüpfte Computer stehen neben Ihren Laufwerken, mit Namen, Buchstaben und freiem Platz; **Meine Geräte** zeigt, wer online ist, und entfernt ein Gerät. Zwei verknüpfte Computer kopieren direkt untereinander, wenn beide es können, und eine von einem anderen Gerät kopierte Datei behält ihr Datum.
- **Was ein verknüpfter Computer darf**: ein verknüpfter PC beginnt im Modus **Persönlich**: solange FileDO Commander offen und angemeldet ist, führen Ihre eigenen verknüpften Geräte dort Befehle ohne Rückfrage aus und sehen die festen und austauschbaren Laufwerke; Kennwort- und Schlüsselspeicher bleiben verschlossen. Im Fenster der angebotenen Ordner lässt sich ein Laufwerk entfernen oder auf Nur-Lesen setzen, und **Streng** unter **Einstellungen** > **Laufwerke und Netzwerk** bringt die Berechtigungstabelle und die Rückfragen zurück.
- **FileDO Commander ist bequemer**: langes Kopieren zeigt ein Fortschrittsfenster; Menüs haben Symbole und gruppieren sich, wenn sie nicht passen; das Rechtsklickmenü enthält alle Dateibefehle mit ihren Tasten; Schaltflächen der Leiste bearbeiten Sie an Ort und Stelle; `Strg` + Mausrad ändert die Größe von Zeilen und Symbolen; Tastatur und Bildschirmleser erreichen die Laufwerksschaltflächen. Der erste Start fragt nur, ob die Einstellungen von Total Commander übernommen werden sollen; bei der Übernahme wählen Sie jetzt aus, was mitkommt, und können sie vollständig rückgängig machen.
- **FileDO Commander ist schneller**: er startet früher, und Namenssuche, Ordnergrößen, Sortieren, Filtern, Zweigansicht, Miniaturen, Mehrfach-Umbenennen und Archive reagieren in großen Ordnern schneller. Dateilisten mit Netzwerkordnern aktualisieren sich von selbst.
- **Andere Computer und Telefone in der Befehlszeile**: `--host <Name>` führt Dateibefehle über SSH auf einem anderen Windows-Computer aus, `--from-host` und `--to-host` kopieren, verschieben und vergleichen zwischen Computern mit SHA-256-Prüfung, und `--host adb:<Seriennummer>` arbeitet mit Dateien, Protokollen und Paketen eines Android-Geräts. Erreichbar ist nichts, bis Sie die Computer in `cli-settings.json` eintragen; ein dort als schreibgeschützt markierter Ordner lehnt jede Änderung aus der Ferne ab.
- **Archive ohne 7-Zip**: `archive list`, `extract` und `test` lesen 7z, rar und cbr, auch solide, mehrteilige und selbstentpackende, und entpacken eine einzelne `.gz`-Datei; Archive mit Kennwort werden abgelehnt. `find-text --in-archive` sucht in Zip-Dateien, und `archive extract --reject-links --max-ratio` lehnt ein gefährliches Zip ab, bevor etwas geschrieben wird.
- **Suche, Text und Listen**: `find-text` zeigt Zeilen um einen Treffer, sucht über Zeilenumbrüche hinweg, zählt, antwortet seitenweise, filtert nach Dateityp und beachtet `.gitignore`; `read-text` behält oder verwirft Zeilen; `write-text --expect-version` überschreibt keine Datei, die sich seit dem Lesen geändert hat; `list` ergänzt Prüfsummen oder einen Fingerabdruck des ganzen Baums; `copy --map-from` kopiert eine Liste von Dateien, jede an ihren eigenen Pfad, mit einem Rückgängig.
- **Neue Befehle**: `power` fährt einen Computer herunter, startet ihn neu, versetzt ihn in den Ruhezustand oder weckt ihn; `shell` arbeitet mit Verknüpfungen, Papierkorb, Netzlaufwerken und Zwischenablage; `ping`; `antivirus` zeigt und setzt die Microsoft-Defender-Ausschlüsse für FileDO selbst, auch in den **Einstellungen**; `exchange` verwaltet Ihre verknüpften Geräte; `run --sandbox` startet ein nicht vertrauenswürdiges Programm isoliert; `query neighbors` nennt die Geräte des lokalen Netzwerks, die dieser Computer kennt.
- **Für KI-Agenten**: `filedo mcp` gibt Agentenprogrammen die Befehle von FileDO als Funktionen statt einer Befehlszeile. Neu sind Arbeit im Hintergrund, Stapel, Lesen in Archiven, Arbeit mit einem anderen Computer oder Telefon, Nachrichten zwischen Agenten, Gerätereservierungen und die Weigerung, eine Datei zu überschreiben, die sich geändert hat, seit der Agent sie gelesen hat. Das Ausführen von Programmen, Skripten und Administratoraufgaben bleibt aus, bis ein Administrator es einschaltet.
- **FileDO-Dienst**: ein optionaler Windows-Dienst für x64 beantwortet Fragen zu großen Ordnern, früheren Prozessen und geänderten Ordnern sofort. Er ist ein eigener Download auf GitHub, `FileDOServ-<Version>-x64.msi`, und gehört nicht zu Setup-Programm, ZIP, winget oder Microsoft Store.
- **Geschwindigkeit**: eine Datei über 16 MB, innerhalb eines Dev Drive oder ReFS-Volumes kopiert, ist unter Windows 11 24H2 und neuer fast sofort da und belegt keinen zusätzlichen Platz; beide Dateien teilen sich die Blöcke, eine Sicherungskopie ist das also nicht. Kurze Befehle, Suchen, das Kopieren großer Ordner und das Packen von Zip sind schneller.
- **Sicherer**: `query git` startet keine Programme mehr, die in den Einstellungen eines Repositorys stehen; das endgültige Löschen eines Ordners lässt sich nicht mehr durch eine ausgetauschte Verknüpfung nach außen lenken; Rückgängig als Administrator lehnt ein gefälschtes Rückgängig-Journal ab; Bibliotheken und Go-Compiler sind wegen bekannter Schwachstellen aktualisiert.
- **Behoben**: `find-text` sagt, wenn es eine zu große Datei übersprungen hat, statt „keine Treffer“ zu melden; ein Programm, das die Zwischenablage festhält, friert FileDO Commander nicht mehr ein; abgebrochene Läufe von `touch` und `attrib` lassen sich rückgängig machen; `copy --resume` bemerkt eine an Ort und Stelle geänderte Quelle; Fenster passen auf kleine und stark skalierte Bildschirme; Dateien aus Zip haben dieselbe Zeit wie im Windows-Explorer.
- **Geändert - prüfen Sie Ihre Skripte**: in der Sitzung eines KI-Agenten oder Roboters und über `filedo mcp` umgehen gelöschte und überschriebene Dateien den Papierkorb und lassen sich nicht zurückholen (`FILEDO_NO_RECYCLE=0` schaltet Rückgängig für Läufe in der Befehlszeile wieder ein); Ihre eigene Befehlszeile und FileDO Commander arbeiten wie bisher. Ein Pfad mit ungültiger Schreibweise liefert den Exitcode 10 statt 11, und das Verschieben auf eine vorhandene Datei ohne `--replace` antwortet mit `conflict`.

**v2612260100** (Vorherige)
- **Neues Programm - FileDO Commander**: zu FileDO gehört jetzt ein Dateimanager mit zwei Dateilisten im Stil von Norton Commander und Total Commander. Kopieren, Verschieben und Löschen erledigt FileDO, mit Rückgängig, und die Tasten folgen dem Schema von Total Commander oder Norton Commander. Nach einer Vorschau kann er Ihre Einstellungen aus Total Commander übernehmen und ändert dort nichts. Im Setup-Programm ist er ein Punkt, den Sie abwählen können; auch die Pakete für ZIP, winget und den Microsoft Store enthalten ihn.
- **Spaltenansichten, Farben und Erweiterungen in FileDO Commander**: 14 Spaltenansichten (`Strg+1..0`, `Strg+Umschalt+1..4`), die sich im Hintergrund füllen, eine bearbeitbare geordnete Liste der Dateifarbregeln, Schema-Export mit Kontrastwarnungen und Far-Manager-Farben, eigene Erweiterungen in einem separaten Prozess, von Ihren Programmen erklärte Aktionen, optionale Anzeigen in der Titelleiste und erneutes Lesen der Total-Commander-Einstellungen, das nur die Änderungen zeigt.
- **Anzeigen und Suchen in FileDO Commander**: Betrachter mit `F3`, Schnellansicht, Miniaturen, Dateisuche, Arbeitsliste und Zweigansicht.
- **Sortieren und Ordnerbaum in FileDO Commander**: eine Leiste **Sortieren nach** zeigt die zehn Ziele von FastMediaSorter; `Strg+Umschalt+D` und dann eine Ziffer verschiebt (`Umschalt` + Ziffer kopiert), ohne etwas zu ersetzen; `Alt+F10` öffnet einen Ordnerbaum, und Dateien, die Sie aus einer Dateiliste auf einen Ordner oder ein Sortierziel darin ziehen, werden dorthin verschoben, nie über eine vorhandene Datei (`Strg+Z` macht es rückgängig).
- **Mehrfach-Umbenennen, Ordnervergleich und Duplikate in FileDO Commander**: `Strg+M` benennt mit Masken, Metadaten, sechs Vorlagen, optionaler CyrFlip-Layoutkorrektur und Live-Vorschau samt Konfliktprüfung um; **Ordner vergleichen** prüft standardmäßig nach Inhalt (oder schnell nach Größe und Datum) und synchronisiert in beide Richtungen über den Papierkorb als ein atomarer Auftrag; **Duplikate finden** sucht im Hintergrund und behält je Gruppe eine Kopie nach Datum, Ordner oder Handauswahl, während die übrigen Kopien mit einem Rückgängig (`Strg+Z`) in den Papierkorb gehen.
- **FileDO Commander - Aufträge, Hintergrund und Warteschlangen**: Die Dialoge zum Kopieren und Verschieben (`F5`/`F6`) starten Aufträge über **Starten**, **Hintergrund** (Schreibwarteschlangen je Datenträger) oder benannte **Warteschlange** (`F2`), mit Auftragsleiste unter den Dateilisten, Stoppen und später fortsetzen, Konfliktlisten am Laufende, FileDO-Werkzeugen für die Auswahl, Rückgängig nach Laufnummer (`Strg+Z`) sowie Speicherung der Warteschlange auf der Festplatte im FileDO-Infobereich, sodass laufende und wartende Aufträge das Schließen von Commander überdauern und bei Updates an einem sicheren Punkt anhalten (Administratoraufträge starten nie unbeaufsichtigt).
- **FileDO Commander - Archive, Container, Telefon und Netzwerk**: öffnen Sie Archive wie Ordner (zip direkt durch FileDO; 7z, rar, tar, gz und iso über 7-Zip oder 7z und rar ohne 7-Zip in FastMediaSorter für Windows), packen und entpacken Sie (`Alt+P`/`Alt+F5`, `Alt+U`, `Alt+F9`), sehen Sie kennwortgeschützte `.fd-sec`-Container durch (das Kennwort bleibt nur im Speicher, solange der Container offen ist) und binden oder öffnen Sie virtuelle `.fdd`-Datenträger über das Laufwerksmenü (die Microsoft-Store-Version bindet nicht ein), erreichen Sie Netzwerkfreigaben (samt Geräten aus IP Manager und dem Aufwecken schlafender Computer) sowie ein per Kabel angeschlossenes Android-Telefon mit **Empfangen**, und arbeiten Sie über den Austauschserver und Google Drive mit all Ihren Geräten (Geräteordner, Senden und Empfangen von Dateien, gemeinsame Zwischenablage, optionale Ordnerfreigabe und Fernbefehle - beides standardmäßig aus), wobei temporäre Kopien beim Schließen und Beenden entfernt werden.
- **FileDO Commander im Alltag**: die Ecken der unteren Leiste können die Last von Netzwerk, Datenträger, Prozessor und Speicher, zum Einfügen wartende Dateien oder eigene Schaltflächen zeigen; der Wechsel des Arbeitsbereichs (`Strg+Umschalt+E`) holt die unter einem Aufgabennamen gespeicherten Registerkarten beider Dateilisten zurück; **Speicherplatz analysieren** ordnet Ordner und Dateien nach Größe und zeigt, was seit dem letzten Mal gewachsen ist; dazu kommen Werkzeuge für Prüfsummen, zum Teilen und Zusammenfügen großer Dateien und zum Verlegen des TEMP-Ordners auf ein anderes Laufwerk. **Statistik und Protokolle** zählt Ihre Nutzung nur auf diesem Computer und lässt sich abschalten.
- **Neu im Fenster**: **Neues Laufwerk prüfen** fasst Angaben, Zustand, Geschwindigkeit und Kapazität eines neuen Laufwerks zu einem Urteil zusammen und speichert einen Bericht für den Verkäufer; **Sicherungssätze** halten eine benannte Liste von Ordnern und Dateien, packen sie in ein Zip oder ein versiegeltes `.fd-sec` und bringen die Dateien an alte oder neue Orte zurück; **Alte und überzählige Dateien entfernen** kürzt einen Cache- oder Protokollordner nach Alter, Anzahl oder Größe, erst nach einer Vorschau; die Dateiseite öffnet JSON, JSONL, XML und INI als Baum oder Tabelle. Eine Auftragsseite speichert ihre Einstellungen unter einem Namen, der **Verlauf** öffnet einen früheren Lauf und macht rückgängig, was sich rückgängig machen lässt, und ein USB-Laufwerk lässt sich sicher entfernen, wobei das Programm genannt wird, das es noch benutzt.
- **Explorer-Menü**: **File DO..** spricht jetzt die Sprache von Windows, bietet Unsecure nur bei `.fd-sec`-Dateien an und steht im ersten Rechtsklickmenü von Windows 11. Eine `.fdd`-Datei bekommt eigene Einträge: einbinden, schreibgeschützt einbinden, Informationen, prüfen, komprimieren, Kennwort ändern, versiegeln und exportieren; unter Windows 11 stehen sie unter *Weitere Optionen anzeigen*, und die Version aus dem Microsoft Store hat sie nicht.
- **Virtuelle Datenträger, Sicherungen und Archive**: ein virtueller Datenträger, der nicht sauber geschlossen wurde, wird beim Einbinden geprüft und repariert. `backup set` packt Ordner und Dateien von mehreren Orten und bringt sie zurück, auch für einen anderen Benutzer oder auf ein anderes Laufwerk; eine Wiederherstellung bringt genaue Daten und die Kennzeichen schreibgeschützt, versteckt und System zurück; eine Sicherung nennt, was sie auslassen musste. `archive` erstellt kennwortgeschützte 7z-Dateien über 7-Zip und kopiert Einträge ohne Entpacken von einem Zip in ein anderes.
- **Neue Befehle für Dateien und Text**: `exists`, `touch`, `attrib`, `link`, `split`, `combine`, `prune` und `unblock`; `holders` nennt die Programme, die eine Datei offen halten; `find-text` sucht in Dateien, `write-text` schreibt sie; `data` prüft, liest und ändert JSON-, JSONL-, XML-, INI- und CSV-Dateien mit Vorschau und Rückgängig; `tail` und `watch` verfolgen ein Protokoll oder einen Ordner; `info` zeigt Version, Signatur und Downloadkennzeichen eines Programms und die Pixelgröße eines Bildes.
- **Neue Befehle für Computer und Netzwerk**: `query` antwortet auch zu Netzwerkports, Adaptern, DNS, Speicher, installierten Programmen, Diensten, geplanten Aufgaben, Ereignisprotokoll, Registrierung, Zertifikaten und Umgebungsvariablen; `fetch` prüft eine Webadresse oder lädt eine Datei und legt sie erst ab, wenn sie vollständig ist; `probe-port` prüft, ob ein Port antwortet; `process stop` beendet genau den genannten Prozess; `task` legt eine geplante Aufgabe an oder entfernt sie, mit Rückgängig; `eject` gibt ein USB-Laufwerk frei; `checkup` prüft ein neues Laufwerk in einem Lauf.
- **Andere Programme ausführen**: `run` startet jeden langen Befehl, behält sein volles Protokoll, beendet ihn bei einem Zeit- oder Stillelimit und kann ihn unter einer Nummer im Hintergrund lassen; `lock` und `run --lock` verhindern, dass zwei Skripte gleichzeitig an derselben Sache arbeiten; `wait` wartet jetzt auch auf einen Port, eine Webadresse, ein Programm oder einfach eine Pause.
- **Klarere Antworten**: `filedo can` sagt, ob FileDO etwas kann, und `filedo copies` nennt die Kopien von FileDO auf diesem Computer; `filedo help reasons` und `filedo help exit-codes` erklären die Wörter und Zahlen einer Antwort; die Hilfe jedes Parameters sagt, was er tut, mit Einheit und Vorgabe; `--quiet` gibt nur das Ergebnis aus.
- **Geschwindigkeit**: das Kopieren über vorhandene Dateien, das Kopieren vieler kleiner Dateien, das Verschieben auf ein anderes Laufwerk, Löschen und Rückgängig bei vielen Dateien, das Auflisten großer Ordner und die Suche nach Namen sind um ein Mehrfaches schneller; jeder Befehl startet früher; das Fenster braucht weniger Speicher.
- **Schonender mit Ihren Dateien**: Dateien mit sehr langen Pfaden landen jetzt wirklich im Papierkorb, bisher löschte Windows sie endgültig; das Ersetzen und Bearbeiten einer Datei behält Zugriffsrechte, Erstellungszeit und Attribute; Rückgängig stellt die ursprünglichen Zugriffsrechte wieder her; Namen mit Punkt oder Leerzeichen am Ende werden nicht mehr übersprungen; ein unterbrochenes Verschieben, Wiederherstellen, `secure` oder Rückgängig wird beim nächsten Lauf beendet; ein gestopptes Kopieren hinterlässt nichts halb Geschriebenes.
- **Geändert - prüfen Sie Ihre Skripte**: ein Laufwerksbuchstabe wie `X:` meint immer das ganze Laufwerk (`X:.` ist sein aktueller Ordner); in einem Muster sind `[` und `]` gewöhnliche Zeichen, und Groß- und Kleinschreibung spielt keine Rolle; eine vertippte Option eines Kopierbefehls wird abgelehnt und nicht mehr zu einem Ordner; eine fehlende Datei, ein fehlender Ordner oder ein fehlendes Laufwerk wird auf der Fehlerausgabe gemeldet, getrennt von den Ergebnissen; eine in eine Datei oder Pipe geleitete Ausgabe enthält keine Fortschrittszeilen.

**v2612161400** (Vorherige)
- **Neues Fenster**: das Fensterprogramm, weiterhin `filedo_win.exe`, ist in WPF neu geschrieben, und ein Update behält Ihre Einstellungen, den Verlauf und die Dateizuordnungen. Es bringt seine eigene .NET-10-Laufzeit mit, sodass nichts weiter zu installieren ist, und die Downloads sind spürbar größer. Die Breite der Abschnittsliste stellen Sie ein, indem Sie ihren Rand ziehen; das Fenster merkt sie sich.
- **Neue Seiten im Fenster**: **Dateien, Größen und Prüfsummen** listet Dateien nach Name, Alter und Größe auf, summiert Ordnergrößen und berechnet oder prüft Prüfsummen; **Sicherung prüfen** liest eine gespeicherte Sicherung, ob Zip oder versiegelt, vollständig durch, ohne sie zu entpacken oder zu ändern.
- **Bereinigen, Kopieren und Laufwerksdaten im Fenster**: **Doppelte Dateien** zeigt, bevor Sie **Bereinigung anwenden** drücken, welche Dateien bleiben und welche verschwinden, und überspringt eine Datei, die sich inzwischen geändert hat; **Dateien kopieren** kann unterbrochene große Übertragungen fortsetzen; wo sie passen, bieten die Seiten die Laufarten **Maximal schnell**, **Im Hintergrund** und **Geprüftes Schreiben**; **Ziel-Informationen** zeigt die Zustandszähler eines Laufwerks, wie Windows sie meldet.
- **Befehlsliste im Fenster**: die Seiten **Befehl** und **Über die Vorgänge** enthalten jetzt die neuen Befehle samt Optionen, und **Über die Vorgänge** filtert sie danach, womit sie arbeiten und ob sie nur lesen, sich rückgängig machen lassen oder endgültig sind.
- **Disk-Manager**: eine Prüfung sagt jetzt, was geprüft wurde und was als Nächstes zu tun ist; ein nicht sauber geschlossener Datenträger bekommt die Schaltfläche **Reparieren**; ein automatisch eingebundener wird dann nur lesend eingebunden und nie ohne Ihren Klick repariert; und ein wieder angeschlossener Partitionsdatenträger wird von selbst erkannt.
- **Geänderte Exit-Codes - prüfen Sie Ihre Skripte**: alle Konsolenbefehle, `fdsec`, `vd` und Fensterbefehle nutzen jetzt eine Tabelle: `0`, `1`, `2`, `10-16`, `20-24`. Ein fehlendes Ziel ergibt `11`, ein Aufruffehler oder eine abgelehnte Bestätigung `10`, ein gefährliches Ziel, das unter `--json` einen Menschen braucht, `12`, ein angehaltener Container-Befehl `16` (sauberes Schließen von `reveal` bleibt `0`). `fdsec` und `vd` geben ihre alten Codes auf: falsches Passwort `20`, beschädigt `21`, nicht unterstützt `22`, kein Transport `23`, belegt `24`. Es gibt weder Kompatibilitätsmodus noch Übergangszeit.
- **Eine Antwortform und ein Verlauf**: `--json` antwortet bei jedem Befehl, auch bei Fensterbefehlen, mit einer Zeile mit `command`, `verdict`, `exitCode`, `status`, `reason` und `message`, dazu, wo passend, Laufzeit, erzeugte Dateien und die Nummer zum Rückgängigmachen. Textläufe enden mit einer `Result:`-Zeile, und `history.json` hält `command`, `targetKind`, `exitCode`, `verdict`, `reason` und `success` fest.
- **Papierkorb statt endgültigem Entfernen - prüfen Sie Ihre Skripte**: `compare .. del`, das Bereinigen von Duplikaten, `secure` und `unsecure` mit `del`, `restore .. del` und `rehash` behalten jetzt, was sie entfernen oder ersetzen, im Windows-Papierkorb und vergeben eine Nummer zum Rückgängigmachen. FileDO rechnet nur auf fest eingebauten lokalen Laufwerken mit einem Papierkorb; auf einem USB-Stick, einer SD-Karte oder einer Netzfreigabe halten diese Läufe daher an, bevor sie etwas ändern, sofern Sie nicht `--permanent` angeben. Speicherplatz wird erst beim Leeren des Papierkorbs frei, und bis dahin liegt das Original einer versiegelten Datei noch dort: Verwenden Sie `secure .. wipe` oder `--permanent`, wenn es nicht bleiben darf.
- **Kopieren lehnt unbekannte Optionen ab**: `copy` und seine Varianten lehnen eine unbekannte Option jetzt ab (Code `10`), statt sie zu übergehen - früher hat `copy --dry-run` die Dateien kopiert.
- **Löschen, Verschieben und Rückgängig**: neu sind `delete`, `move`, `mkdir` und `copy .. replace`; auch das normale `copy`, `restore` und Stapelläufe erhalten eine Nummer zum Rückgängigmachen; `undo list` zeigt die letzten Läufe, und `undo <Nummer>` stellt alles wieder her, ohne eine neuere Datei zu überschreiben.
- **Dateien ansehen**: neu sind `list`, `sizes`, `hash`, `read-text` und `text-info`; `info` kann eine Prüfsumme (`--hash`) oder eine Übersicht zur Kodierung (`--text`) hinzufügen und zeigt jetzt Linkziele und die Zustandszähler eines Laufwerks.
- **Text bearbeiten**: `replace-text` ersetzt exakten Text oder mit `--regex` ein Muster und fügt Zeilen ein, hängt sie an oder löscht sie. Kodierung und Zeilenenden bleiben erhalten, geändert werden alle Dateien oder keine, und der Befehl lehnt ab, wenn die Zahl der Treffer nicht die erwartete ist.
- **Warten**: `wait` endet, sobald eine Datei erscheint, verschwindet, nicht mehr wächst oder freigegeben wird, eine Zeile in einer Datei auftaucht oder ein Prozess endet; `--timeout` ist Pflicht.
- **Auskünfte über den Computer**: `query system`, `cpu`, `processes`, `drives`, `devices`, `git` und `vm` berichten über Windows, den Prozessor, laufende Programme, Laufwerke, Geräte, die lokale Git-Historie einer Datei und Hyper-V-Gäste. `vm start` und `vm stop` starten einen Gast oder fahren ihn herunter, und nur, solange in den Einstellungen die Option **Anderen Programmen erlauben, FileDO um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten** eingeschaltet ist - sie ist aus, bis Sie sie einschalten.
- **Mehrere Schritte in einem Befehl**: `offload` kopiert, prüft SHA-256 durch Zurücklesen und legt dann die Quellen in den Papierkorb; `mirror` gleicht einen Ordner an seine Quelle an und legt überzählige Dateien in den Papierkorb (`--no-prune` behält sie); `select` filtert Dateien und archiviert, kopiert, verschiebt, löscht, prüfsummiert oder bearbeitet sie dann; `chain` führt Schritte aus und hält beim ersten Fehlschlag an; `vd run` bindet einen virtuellen Datenträger ein, führt darauf einen Befehl aus und löst die Einbindung wieder.
- **Archive und Sicherungen**: `archive` packt Dateien, Masken oder Ordner in ein geprüftes Zip oder `.fd-sec` und kann danach die Quellen löschen oder sicher überschreiben; `archive list`, `archive extract` und `archive add` arbeiten im Zip; ein Zip darf `.apk`, `.apks`, `.aab`, `.jar`, `.msix` oder `.appx` heißen; neu sind auch `backup verify`, `backup .. --include-root` und `restore .. into-existing`.
- **Sicherheitsoptionen**: `--dry-run` zeigt eine Änderung, ohne sie auszuführen (`--plan-out` speichert sie für `apply`); `--max-files`, `--max-bytes` und `--max-duration` begrenzen einen Lauf; `--atomic` nimmt den Lauf zurück, wenn ein Element scheitert; `from --stop-on-error` hält einen Stapel bei der ersten gescheiterten Zeile an; `--on-conflict keep|replace|newer|rename|fail` entscheidet über vorhandene Dateien; `--retry-locked 5s` wartet eine kurze Sperre ab, und ein Fehlschlag nennt das Programm, das die Datei hält; `--receipt` schreibt eine Nachweisdatei, die `receipt verify` prüft; `--resume` setzt jetzt mehr Arten langer Läufe fort.
- **Tempo und Laufarten**: `--turbo` nutzt den Rechner stärker, `--background` hält sich im Hintergrund, und `--verified` liest das Geschriebene vom Laufwerk zurück und vergleicht es; mehr Vorgänge bearbeiten jetzt mehrere Dateien zugleich, und ihre Zahl richtet sich nach der Art des Laufwerks.
- **Filter beim Kopieren**: `--exclude-dir` und `--exclude-file` lassen Ordner und Dateien aus einer Kopie weg, und die Antwort zählt sie; `--no-keep-empty-dirs` überspringt leere Ordner.
- **Hilfe zu einem Befehl**: `filedo help <command>` gibt eine Karte mit Optionen, erlaubten Werten, Sicherheitshinweisen, Exit-Codes und Beispielen aus.

**v2612071149**
- **Explorer-Kontextmenü**: eine neue Gruppe der Einstellungen, **Windows-Explorer-Kontextmenü**, legt einen Eintrag **FileDO..** in das Rechtsklick-Menü von Dateien und Ordnern (unter Windows 11 unter *Weitere Optionen anzeigen*); sie bleibt aus, bis Sie sie einschalten, Sie haken an, welche der 9 Vorgänge für Dateien und 13 Vorgänge für Ordner sie anbietet - die Tests, das Füllen und die Vorgänge, die Dateien ändern oder löschen, sind zu Beginn nicht angehakt - und **Kontextmenü anwenden** schreibt es für Ihr eigenes Windows-Konto ohne Administratorrechte oder entfernt nur die eigenen Einträge von FileDO und sonst nichts; ein Eintrag öffnet FileDO in einem eigenen Fenster auf der Seite dieses Vorgangs, die Datei oder der Ordner schon eingetragen, sodass Sie Ziel und Optionen - bei einer Sicherung: wohin und wie - wählen, bevor etwas läuft; *Ziel-Informationen* liest sofort, und *Diese Datei sicher löschen* verlangt in einer Konsole die getippte Bestätigung WIPE; im Microsoft-Store-Build erklärt die Gruppe nur, dass das Explorer-Menü mit dem Paket kommt
- **Logs senden**: **Logs an den Autor senden** auf der Seite Über erstellt jetzt zuerst das Zip und zeigt es in einem Prüffenster, bevor sich ein Mailprogramm öffnet - Name und Größe des Archivs, jeden Eintrag mit seinem Zustand (enthalten, gekürzt, ausgelassen oder unlesbar) und eine Vorschau des bereits bereinigten Texts, mit **Archiv öffnen** und **Kopie speichern..**; ein Archiv über 20 MB lässt sich von dort nicht senden, aber weiterhin öffnen oder speichern; **Senden..** hängt das Zip an eine neue Nachricht, wenn Ihr Mailprogramm Simple MAPI unterstützt, und legt sonst die Archivdatei selbst in die Zwischenablage, damit Sie sie in eine Mail einfügen, markiert sie im Explorer und öffnet einen Mail-Link nur, wenn ein Mailprogramm registriert ist; Abbrechen oder Escape in der Prüfung oder das Verwerfen der Nachricht mit dem angehängten Zip löscht das temporäre Zip sofort
- **Über und Autor**: die Seite Über nennt den Autor Serhii Zhyhunenko, mit der Website `https://sza.od.ua` ausgeschrieben unter dem Namen, und hat keinen E-Mail-Link und keinen eigenen Link zu den anderen Werkzeugen des Autors mehr; die Zeile, die `filedo.exe` beim Start ausgibt, seine Hilfe und der Verwendungstext von `filedo_check.exe`, `filedo_fill.exe` und `filedo_test.exe` nennen statt einer E-Mail-Adresse den Autor und diese Website und geben die Adresse der Produktseite an
- **Namen und Hilfe**: ein Befehl hat überall, wo er angeboten wird, einen Namen - *FileDO öffnen* im Infobereich heißt jetzt **FileDO-Operationen**, wie die Schaltfläche der Datenträgerverwaltung für denselben Befehl, und der Eintrag im Infobereich sowie die Schaltfläche *In der Datenträgerverwaltung öffnen* der Datenträgerliste heißen **Disk-Manager**, wie die Zeile der Leiste; der Eintrag Disk-Manager im Infobereich holt das Fenster auf den Monitor, auf dem der Zeiger steht; in den Einstellungen hat die Option **Anderen Programmen erlauben, FileDO um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten** eine Schaltfläche **?** - Zeigen oder Fokus blendet eine kurze Erklärung ein, ein Klick hält die vollständige offen bis Escape oder Schließen - und die Schaltfläche schaltet die Option nie um
- **Website und Hilfeseiten**: die Website und die mit FileDO installierten Hilfeseiten nutzen einen gemeinsamen Satz von Seitenelementen, weiterhin ohne jede Anfrage an einen anderen Server und weiterhin funktionsfähig, wenn eine Hilfeseite direkt von der Festplatte geöffnet wird; die Design-Schaltfläche ist ein einzelnes Symbol, dessen Tooltip das Design nennt, zu dem sie wechselt; eine Kopierschaltfläche, die die Zwischenablage nicht erreicht, markiert den Befehl, sodass Strg+C ihn kopiert; die Support-Anleitung und die Datenschutzseite beschreiben den neuen Prüfschritt von *Logs senden*, und die Fußzeile der Startseite und der Datenschutzseite führt StreamsPlayer und Filler für Android und Wear OS auf

**v2611270100**
- **Neuer Hash**: `filedo rehash <path>` schreibt jede unterstützte Datei an Ort und Stelle neu: Sie erhält einen neuen SHA-256 und eine winzige, formatkonforme Größenänderung, Inhalt und Metadaten bleiben gleich, und sie öffnet sich weiter in ihrem gewohnten Programm - PNG, JPEG (auch Handyfotos mit Gain Map oder Bewegtbild), HEIC und AVIF, WebP, GIF89a, BMP, TIFF und RAW, PDF, ZIP, Office, OpenDocument und EPUB, RTF, Text- und Webdateien, JSON, XML und SVG, WAV, FLAC, MP3, AIFF, MP4, MOV und 3GP, MKV und WebM, AVI, MPEG-TS und MPG; das Original wird erst ersetzt, nachdem ein strenger Leser die neue Datei geprüft hat, nicht unterstützte, beschädigte, schreibgeschützte und signierte Dateien werden mit Grund übersprungen, Windows und Program Files werden abgelehnt, und dieselben Dateien lassen sich beliebig oft bearbeiten
- **Sicherung**: `keep-days <1-999>` behält datierte Sicherungen und entfernt die, die älter als so viele Tage sind, allein nach dem Datum im Dateinamen; `keep-monthly` behält außerdem die erste Sicherung jedes Monats dauerhaft; alte Dateien werden erst entfernt, nachdem die neue zurückgelesen wurde, und **Ordner sichern** bietet beides an
- **Anleitungen**: die Seiten des Hauptfensters und die Datenträgerverwaltung verlinken die Anleitung der Website zu dem, was Sie gerade tun, in Ihrer Sprache, wo die Website sie hat, sonst auf Englisch
- **Fenster**: eine Auftragsseite behält Ziel und Optionen, die Sie eingegeben haben, wenn Sie eine andere Seite ansehen und zurückkehren, während Kennwort- und Bestätigungsfelder weiterhin geleert werden; ein langsames oder getrenntes Netzlaufwerk friert das Fenster beim Auflisten der Laufwerke nicht mehr ein; die langen Beschriftungen der Vorgaben im Geschwindigkeitstest werden auf Bildschirmen mit hoher DPI nach einem Seitenwechsel nicht mehr abgeschnitten; die Datenträgerverwaltung öffnet sich auf dem Monitor des Fensters, das sie aufgerufen hat
- **Aussehen und Namen**: Programmsymbol, Store-Grafiken, Website und Vorschaubilder zeigen jetzt dasselbe Produktzeichen; die Zeile **Disk-Manager** der linken Leiste zeichnet ein Datenträgersymbol in der Farbe ihrer Gruppe, mit dem Hinweis, dass sie ein eigenes Fenster öffnet; der Dialog für alles, was von selbst startet, heißt jetzt **Mit Windows starten**; die Schaltfläche, die in einem schmalen Fenster die Leiste öffnet, heißt **Menü**
- **Installation und Doku**: FileDO lässt sich auch mit Scoop installieren (`scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket`, dann `scoop install serzhyale/filedo`); die Website hat eine Befehlsreferenz und eine kurze Demo des Fensters, und das README in jeder Sprache enthält dieselben Befehlstabellen

**v2611171800**
- **Befehle für Skripte und Agenten**: `filedo status`, `filedo show`, `filedo quit`, `filedo job list`, `filedo job stop`, `filedo disk-manager show`, `filedo settings show` und `filedo tray start` fragen das bereits laufende FileDO-Fenster und enden mit dessen Antwort als Exit-Code - es öffnet sich keine zweite Kopie; `filedo commands [--json]` listet alle Befehle auf und `filedo version [--json]` nennt die Version; `filedo_win.exe open --path <Datei>` öffnet einen `.fdd`- oder `.fd-sec`-Container in einem eigenen Fenster, die benannte Form des Starts, den der Explorer macht; ein Befehl, der mit Ihren Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk arbeiten würde, wird abgelehnt, bis Sie in den Einstellungen **Anderen Programmen erlauben, FileDO um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten** einschalten - die Option ist von Haus aus aus; die Befehle laufen über eine lokale Pipe, die nur Ihr eigenes Windows-Konto erreicht, nie über das Netzwerk
- **Sicherung**: das Ergebnis ist eine Datei namens `<Quelle>-<yyMMddHHmm>`, zum Beispiel `Photos-2611171652.zip`, bei einer versiegelten Sicherung `.fd-sec`; `gen 7` hält einen nummerierten Satz der letzten 7 Sicherungen (`Photos_001.zip` .. `Photos_007.zip`) in dem Ordner, den `to` nennt, und `stem <Name>` benennt den Satz; die neue Datei wird zurückgelesen, bevor die älteste ausscheidet, und ein fehlgeschlagener oder angehaltener Lauf löscht nichts; die Seite **«Ordner sichern»** fragt außerdem, wie viele Sicherungen bleiben sollen
- **Seite «Befehl»**: **Befehle ansehen..** listet jeden Vorgang in sechs Gruppen mit einer einzeiligen Beschreibung, und **Befehl verwenden** wählt ihn in der Auswahlliste aus; für den Ort des Ergebnisses gibt es eine eigene Ordnerauswahl, und das Fenster merkt sich die gewählten Ordner, die letzten 12 ausgeführten Befehle (**Zuletzt..** legt einen davon wieder in die Befehlszeile) sowie Vorgang, Ziel und Ergebnisort, bei denen die Seite verlassen wurde - ein mit `nohist` aus dem Verlauf gehaltener Lauf, eine Zeile mit Passwort und jeder Lauf bei ausgeschaltetem Verlauf werden nie gemerkt, Optionen nie, und **Letzte Befehle und Ordner vergessen** leert alles
- **Über die Vorgänge**: eine neue Seite in der Leiste erklärt jeden Vorgang - Name und einzeilige Beschreibung, und ein Klick auf den Namen öffnet den vollen Text in einfachen Worten mit einer Beispielzeile; das Suchfeld oben (**Strg+F**) grenzt die Liste nach Name oder nach jedem Wort der Beschreibungen ein
- **Füllen**: ein Lauf mit `del` nennt, wie viele seiner Dateien er gelöscht hat und wie viele nicht, und eine zurückbleibende Datei lässt den Lauf scheitern, statt ihn als Erfolg enden zu lassen
- **Fenster**: das Menü *Weitere Aktionen* der Datenträgerverwaltung zeigt an jedem Eintrag ein Symbol, und das Diagnosearchiv führt keine Nullzähler mehr für Medienbibliothek-Werte, die dieses Produkt nicht hat
- **Doku**: eine neue Anleitung auf der Website zu Befehlen für Skripte und Agenten, in fünf Sprachen, und `docs/CLI.md`, die aus `filedo commands --json` erzeugte Liste dieser Befehle; die Datenschutzseite nennt die Fenstereinstellungen, die unter Ihrem eigenen Benutzerschlüssel in der Registrierung liegen

**v2611110217**
- **Sicherung**: `filedo backup` packt einen Ordner, ein Laufwerk oder einen Netzwerkordner in eine ZIP-Datei, die jedes ZIP-Programm öffnet - die Kompressionsdichte wählt FileDO nach einem Blick von höchstens 10 Sekunden auf die Dateien, oder `level 0-9` legt sie fest -, und `sec` versiegelt die ZIP-Datei in einen `.fd-sec`-Container hinter einem Passwort; `filedo restore` baut den Ordner neben der Sicherung oder dort, wohin `to` zeigt, neu auf und führt nie mit einem Ordner zusammen oder ersetzt ihn; im Fenster hat die Gruppe **Schützen** die Seiten *Ordner sichern* und *Aus Sicherung wiederherstellen*
- **Exit-Codes**: ein Lauf, der nicht zu Ende kommt, nennt den Grund im Exit-Code: 10 ein Fehler im Befehl, 11 ein fehlendes oder nicht bereites Ziel, 12 fehlende Rechte, 13 zu wenig Platz, 14 ein E/A-Fehler, 15 ein Netzwerkfehler, 16 von Ihnen angehalten; 0, 1 und 2 behalten ihre Bedeutung
- **Gründe**: wenn ein Lauf nicht zu Ende kommt, nennt die Ergebniskarte den Grund in der Sprache des Fensters - ein volles Laufwerk, eine Datei, die ein anderes Programm geöffnet hat - statt nur eines Exit-Codes, und die Datenträgerverwaltung tut dasselbe; eine Kopie, der der Platz ausgeht, sagt, dass das Laufwerk voll ist; eine von einem anderen Programm geöffnete Datei wird mit diesem Programm genannt, und der Lauf lässt sich einfach wiederholen, sobald die Datei frei ist
- **Füllen**: die Seite Füllen löscht ihre Testdateien nach dem Lauf, solange das Häkchen gesetzt bleibt, und übrig gebliebene Testdateien eines früheren Laufs bietet das Fenster beim Start zum Aufräumen an
- **Fenster**: die Schaltfläche **?** öffnet ihre Hilfeseite am Anfang; ein zweiter Start von FileDO holt das offene Fenster nach vorn; Kontrollkästchen werden in den Farben des Designs gezeichnet, und ihre langen Beschriftungen werden umbrochen; die Symbole der linken Leiste erscheinen in der Farbe ihrer Gruppe
- **Datenträger**: ein Datenträger, dessen Freigabeeintrag einen Halter oder einen Zustand nennt, den diese Version nicht lesen kann, wird nicht eingebunden; eine Einbindung bei der Anmeldung wird als unter ihrer Einstellung erfolgt protokolliert
- **Website und Datenschutz**: die Datenschutzseite nennt die Datenträgerfreigabe und das gespeicherte Passwort der automatischen Einbindung; die Startseite hat eigene russische und ukrainische Adressen, zeigt Größe und SHA-256 der Setup-Datei direkt und trennt die Prüfungen, die nur lesen, von den Operationen, die schreiben; die Seiten der integrierten Hilfe werden von Suchmaschinen nicht indiziert

**v2610211540**
- **Hilfe**: **F1** oder die neue Schaltfläche **?** öffnet im Browser die Hilfeseite des Fensters, in dem Sie sich befinden - die Aufgabenseiten, die Befehlsseite, die Einstellungen, Info, den Verlauf und die Datenträgerverwaltung - auf Englisch, Russisch, Ukrainisch, Deutsch und Französisch, mit nummerierten Markierungen auf einem Bild des Fensters; das Menü des Tray-Symbols hat einen Eintrag *Hilfe*, und der erste Link von Info öffnet das Hilfeverzeichnis
- **Aussehen**: alle Schaltflächen haben dieselbe Höhe und abgerundete Ecken, und eine lange Beschriftung wird umbrochen, statt mit Auslassungspunkten abgeschnitten zu werden; die Antworten in Dialogen haben ein einheitlich neutrales Aussehen, Abbrechen steht zuerst und die ausführende Antwort zuletzt; die Gruppen in den Einstellungen öffnen und schließen sich über eine Kopfzeile mit Zustandsdreieck
- **Tastatur**: **F6** und **Umschalt+F6** verschieben den Fokus zum nächsten oder vorherigen Bereich des Fensters, im Hauptfenster und in der Datenträgerverwaltung; das Hilfemenü der Datenträgerverwaltung (Tastenübersicht, Einführung, Links) öffnet sich auch per Tastatur - **Menütaste** oder **Umschalt+F10** auf der Schaltfläche **?** - und steht in ihrem Menü *Weitere Aktionen*
- **Fenster**: ein Fenster, das aus der Datenträgerverwaltung oder dem Tray geöffnet wird, erscheint jetzt auf dem Monitor, an dem Sie arbeiten
- **Geheime Dateien (`.fd-sec`)**: ein von einem anderen Programm erstellter Container, dessen versiegelter Name `"`, `<`, `>` oder `|` enthält, gilt nicht mehr als beschädigt - er wird geprüft und gelesen; das Wiederherstellen hier stoppt, bevor etwas geschrieben wird, und meldet, dass sich der Name auf diesem PC nicht anlegen lässt; mit `to <Pfad>` oder `rename` wird die Datei unter einem anderen Namen wiederhergestellt; ein versiegelter Name, der kein gültiges UTF-8 ist, gilt in jeder Suite als beschädigt; Skripte erhalten den geschlossenen Grund `destination-name`
- **Symbole**: die Schaltflächen *Erneut versuchen* zeigen ein eigenes Wiederholen-Symbol, und die Wiederholung der ersten Schritte in der Datenträgerverwaltung heißt *Einführung* und zeigt ein eigenes Symbol
- **Korrekturen**: ein Aufgabenereignis mit einem leeren Wert unter seinen Zahlen löst im Fenster keinen Fehler mehr aus
- **Dokumentation**: neue Anleitungen auf der Website zum Löschen von Daten und zum Microsoft-Store-Build, in fünf Sprachen; Fußzeilen und Designschalter der Website-Seiten sind vereinheitlicht; die Spezifikationen für Format und Verhalten der `.fdd`-Container haben Version 1.0

**v2610102316**
- **Virtuelle Datenträger**: `mount noscan` ist abgeschafft - FileDO ändert keine Einstellungen von Microsoft Defender mehr; das Wort wird weiter angenommen und ignoriert, das Einbinden-Fenster hat kein Antiviren-Kästchen mehr, und die Containerdatei lässt sich in der Windows-Sicherheit von Hand ausnehmen
- **Sicherheitssoftware**: die Datenträgerschritte starten PowerShell nicht mehr als codierten Befehl und nicht mit abgeschalteter Ausführungsrichtlinie - beides wertet Sicherheitssoftware gegen ein Programm

**v2610091940**
- **Datenträger**: die Aktionen Erstellen, Verkleinern und Automatisch einbinden der Gruppe **Datenträger** sowie Abbild in Datei zeigen jetzt eigene Symbole aus dem gemeinsamen Symbolsatz statt Platzhaltersymbolen - in der Gruppe und in der Datenträgerverwaltung
- **Freigabe**: ein Datenträgerzustand, den das Freigabeprogramm mit einem dieser Version unbekannten Wort nennt, wird als unbekannt angezeigt, statt die ganze Antwort scheitern zu lassen; ein unbekannter Zustand gilt nie als geschlossen und erlaubt nie ein Einbinden
- **Beschreibung**: README, Website und Store-Eintrag beginnen jetzt mit "Know your storage before you trust it"; das Löschen wird als Erschwerung der Wiederherstellung beschrieben, ohne Garantie auf SSDs oder Copy-on-Write-Datenträgern

**v2610070412**
- **Virtuelle Datenträger (`.fdd`)**: ein ganzes Volume in einer Datei, eingebunden als Laufwerksbuchstabe - `filedo vd new`, `mount`, `unmount`, dazu `info`, `verify` und `export` (Rohabbild oder VHD) ohne Einbinden sowie `grow`, `compact`, `format`, `seal`, `clone`, `pass`, `destroy`; ohne Passwort verschleiert, mit Passwort verschlüsselt, und nie das eine als das andere bezeichnet
- **Partitionsdatenträger**: ein virtueller Datenträger kann statt in einer Datei in einer neuen GPT-Partition liegen, die aus dem freien Platz eines Datenträgers geschnitten wird - `filedo vd disks` listet jeden Datenträger, seinen freien Platz und warum ein Bereich nutzbar ist oder nicht; `vd new part`, `vd image` (Kopie in eine gewöhnliche `.fdd`) und `vd adopt`; außerhalb des freien Platzes wird nichts angerührt, Windows fragt bei jedem Lesen nach Administratorzustimmung, und die Microsoft-Store-Version bietet sie nicht an
- **Prüfung und Sicherheit**: `chkdsk` prüft das Volume in einem nicht eingebundenen Container und schreibt nichts, `chkdsk fix` repariert einen Container, der nicht sauber geschlossen wurde; `vd guard on` speichert `ram`-Datenträger und trennt jeden Container sauber, wenn Ihre Sitzung endet; `vd auto` bindet einen verschleierten Container bei der Anmeldung ein
- **Freigabe**: optional bietet `vd share` einen Datenträger den Handys und Tablets an, die mit Fast Media Sorter for Windows gekoppelt sind, als einen Ordner mehr (`vd open`, `vd close`, `vd autostart` oder *Über Fast Media Sorter & Sharing teilen..* in der Datenträgerverwaltung); dieses Programm liefert die Dateien über SFTP aus, FileDO öffnet selbst keine Netzwerkverbindung, und ein verschlüsselter Datenträger wird an diesem PC entsperrt, nie vom Handy aus
- **Explorer**: das neue Setup-Feature *Disk container files (.fdd)* (`DiskContainerIntegration`) gibt `.fdd` ein Symbol, einen Doppelklick zum Einbinden und *Mount read-only* / *Unmount*; ohne Installationsprogramm tut `filedo vd register` dasselbe
- **GUI**: eine neue Gruppe **Datenträger** - eine Seite je Operation - und die **Datenträgerverwaltung**, ein zweites Fenster mit einer Zeile je virtuellem Datenträger, seinem Zustand in Worten und Einbinden, Trennen, Öffnen und Speichern direkt aus der Zeile; eine Einbindung überdauert das Fenster, und das Installationsprogramm legt den Startmenü-Eintrag *FileDO Disk Manager* an, der sie gleich öffnet
- **Grenzen**: nur Windows; Einbinden fragt nach Administratorzustimmung; die Microsoft-Store-Version liest, prüft und exportiert Container, kann sie aber weder einbinden noch Partitionsdatenträger nutzen noch freigeben
- **Dokumentation**: neue Anleitungen - virtuelle Datenträger und Freigabe von Datenträgern über Fast Media Sorter; die Seiten der Website auf Deutsch und Französisch sowie eine Seite mit den Neuerungen

**v2609260512**
- **Geheime Dateien (`.fd-sec`)**: ein Container, den Windows FileDO nicht lesen lässt, wird als nicht lesbar gemeldet, nicht als beschädigt
- **Duplikate**: Dateien, deren Hash sich nicht berechnen lässt, erscheinen im Bericht, statt stillschweigend zu fehlen; lässt sich die Listendatei nicht schreiben, halten `del` und `move` an, bevor sie eine Datei anfassen
- **Kapazitätstest**: der Bericht nennt die Testdateien, die er behält

**v2609241700**
- **Installer**: neben dem blanken MSI und dem Zip erscheint die Setup-EXE - ein WiX-Bundle mit dem MSI darin
- **Geheime Dateien (`.fd-sec`)**: eine Datei wird in einen passwortgeschützten Container gepackt und wieder herausgeholt - `secure`, `unsecure`, `reveal` - per Kommandozeile, über das Explorer-Menü oder auf den Protect-Seiten des Fensters; Name, Größe und Zeitstempel des Originals sind darin versiegelt
- **Explorer-Integration**: das Setup fügt die Kontextmenügruppe `File DO..` (Secure, Unsecure, Wipe this file, Check this file, Info) und den Dokumenttyp `.fd-sec` hinzu; `filedo fdsec register` / `unregister` erledigt dasselbe ohne Installer
- **GUI**: ein neues Fenster - links die Aufgaben, pro Aufgabe eine Seite mit allen CLI-Optionen, dazu die Seiten Command, History, Settings und About; das alte Befehlsbaukasten-Fenster entfällt
- **Kopieren**: beginnt mit der ersten Datei; `--precount` zählt den Baum vorher für exakte Summen und Restzeit
- **CLI**: einheitliche Exit-Codes - 0 bestanden oder erledigt, 1 Defekt gefunden, 2 nicht prüfbar; Zugangsdaten werden entfernt, bevor etwas in den Verlauf gelangt
- **Vertrieb**: FileDO ist im Microsoft Store; `THIRD-PARTY-NOTICES.txt` liegt im Zip, im MSI und im Store-Paket
- **Dokumentation**: neue Anleitungen - geheime Dateien und "Windows warned you about FileDO"

**v2607301014**
- **GUI**: Oberfläche in 5 Sprachen (Englisch, Russisch, Ukrainisch, Deutsch, Französisch) mit Sprachwechsel zur Laufzeit und App-Symbol
- **GUI**: "Über"-Fenster mit Funktion zum Senden der Protokolle an den Autor
- **Datenschutz**: veröffentlichte Datenschutzseite, verlinkt von der Website und dem Store-Eintrag
- **CLI**: neuer Slogan "pleasantly paranoid" und klarerer Hilfetext
- **Dokumentation**: neu gestaltete Website mit neuen Schritt-für-Schritt-Anleitungen (Speicherprüfung, Dateien und Kopien, GUI-Befehlsgenerator)
- **Projekt**: Quellcode unter `cmd/` reorganisiert (filedo, filedo-check, filedo-fill, filedo-test); getrennte Build- und Release-Abläufe

**v2606120121**
- **Wipe**: verstärkte Sicherheitsprüfungen beim Löschen
- **Duplikate**: Korrektheit und Parallelität des Duplikat-Caches korrigiert
- **Kopieren**: Verzeichnisdurchläufe beim Kopieren reduziert

**v2605152056**
- **Veröffentlichung**: der Build von v2605152052, erneut veröffentlicht; keine Änderungen

**v2605152052**
- **Symbol**: das App-Symbol ist in alle EXEs und in den Eintrag des MSI in der Liste der installierten Programme eingebettet

**v2605152042**
- **Installer**: das erste MSI - FileDO installiert sich als Windows-Programm, das Zip bleibt daneben

**v2604272228**
- **Distribution**: erste winget-Veröffentlichung (SerZhyAle.FileDO)
- **Binärdateien**: PE-Versionsinformationen und Windows-Anwendungsmanifest in alle Binärdateien eingebettet

**v2604271301**
- **Distribution**: die erste Veröffentlichung auf GitHub - ein Zip, gebaut von der GitHub-Actions-Release-Pipeline
- **Dokumentation**: GitHub-Pages-Seiten neu gestaltet und vereinfacht

Vor den Veröffentlichungen auf GitHub:

**v2507112115**
- **Große Refaktorierung**: Kapazitätstest-Logik in dediziertes `capacitytest` Package extrahiert
- **Verbesserte Unterbrechung**: Kontextabhängige Abbrüche mit thread-sicherem `InterruptHandler` hinzugefügt
- **Verbesserte Leistung**: Optimierte Puffer-Verwaltung und Verifikations-Algorithmen
- **Bessere Architektur**: Modulares Design mit klarer Trennung der Verantwortlichkeiten
- **VB.NET GUI**: Aktualisierte Windows Forms Anwendung mit besserer Integration

**v2507082120**
- Datei-Duplikat-Erkennung und Verwaltung hinzugefügt
- Mehrere Duplikat-Auswahlmodi (old/new/abc/xyz)
- Hash-Caching für schnellere Duplikat-Scans
- Unterstützung für Speichern/Laden von Duplikat-Listen
- GUI-Anwendung mit Duplikat-Verwaltungsfunktionen

**v2507062220** (Frühere)
- Verbessertes Verifikationssystem mit Multi-Position-Prüfung
- Lesbare Textmuster für Korruptionserkennung
- Verbessertes Fortschritts-Display und Schutzmechanismen
- Fehlerbehebungen und Verbesserungen der Fehlerbehandlung

---

<div align="center">

**FileDO v2612300330** - Erweiterte Datei- und Speicher-Tools

Erstellt von **sza@ukr.net** | [MIT-Lizenz](LICENSE) | [GitHub-Repository](https://github.com/SerZhyAle/FileDO) | [Universal Agent Kit](https://serzhyale.github.io/universal-agent-kit/)

---

### Neueste Verbesserungen

- **Modulare Architektur**: Refaktoriert in spezialisierte Packages (`capacitytest`, `fileduplicates`)
- **Verbesserte Unterbrechung**: Kontextabhängige Abbrüche mit eleganter Bereinigung
- **Thread-sichere Operationen**: Verbesserter `InterruptHandler` mit Mutex-Schutz
- **Bessere Leistung**: Optimierte Puffer-Verwaltung und Verifikations-Algorithmen
- **Aktualisierte GUI**: VB.NET Windows Forms Anwendung mit verbesserter Integration

</div>
