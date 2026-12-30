<p align="center"><img src="assets/icon.png" alt="FileDO" width="128" height="128" /></p>

# FileDO - Know your storage before you trust it

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/SerZhyAle/FileDO)](https://goreportcard.com/report/github.com/SerZhyAle/FileDO)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Windows](https://img.shields.io/badge/Platform-Windows-lightgrey.svg)](https://github.com/SerZhyAle/FileDO)

**Fake-Capacity Check • Speed Test • FileDO Commander • Duplicate Finder • Folder Compare • Wipe Free Space • Password-Protected Files • Virtual Disks • Scripts & Agents (JSON CLI)**

*All-in-one storage toolkit: test USB sticks and SD cards for fake capacity, check drive speed, browse and move files in the two-panel FileDO Commander window, find duplicate files, wipe free space to make recovery harder, seal .fd-sec containers, manage .fdd virtual disks, and automate file, text, archive, wait and system tasks with one-line JSON CLI answers and undoable operations - on Windows, with a window and a command line.*

![The FileDO window on the capacity test page](msix/screenshots/capacity-en-us.png)

![FileDO in action: a speed test of a drive, then a search for duplicate files in a photo folder](docs/assets/demo.gif)

*In the window: a speed test of a drive, then the duplicate files of a photo folder ([MP4](docs/assets/demo.mp4)).*

</div>

---

## Quick Start

### Most Common Tasks

```bash
# Check if USB/SD card is fake
filedo E: test del

# Test drive performance
filedo C: speed 100

# Wipe free space
filedo D: fill 1000 del

# Find and manage duplicate files
filedo C: check-duplicates
filedo D:\Photos cd old del

# Copy files with progress tracking
filedo folder C:\Source copy D:\Backup
filedo device E: copy F:\Archive
# Count the tree first for an exact time left (otherwise copying starts at the first file)
filedo folder C:\Source copy D:\Backup --precount
# Keep durable checkpoints on large files (16 MB+) for 7 days and resume if interrupted
filedo copy D:\BigArchive.zip E:\Backup --resume

# Fast wipe folder contents
filedo folder C:\Temp wipe
filedo folder D:\Cache w

# Show device info
filedo C: info
```

### Health CHECK (fast read check)

```bash
# Check folder by reading files; mark as damaged if initial read delay > 2.0s
filedo check F:\Mov
```

- The damaged and good lists name a file by path, size, modification time and the volume and file it was recorded on: a changed file, or a copy at the same path on another card at the same drive letter, is read again. Entries written by older versions carry no volume and are not trusted
- An online-only file (a OneDrive or other cloud placeholder, or an offline file) is never opened - not in a sweep and not when it is the one file you check - so nothing is downloaded. It is counted as `not-read(online-only)`, is never recorded as damaged, and makes the run "could not verify" (exit 2) unless a damaged file was found (exit 1)

### CHECK: CLI flags (flags override env)

Flags mirror FILEDO_CHECK_* environment variables and have precedence. Use them after `check <path>`.

- General
	- `--threshold <sec>` (FILEDO_CHECK_THRESHOLD_SECONDS)
	- `--warmup <sec>` (FILEDO_CHECK_WARMUP_SECONDS)
	- `--warmup-idle <sec>` (FILEDO_CHECK_WARMUP_IDLE_RESET_SECONDS)
	- `--workers <int>` (FILEDO_CHECK_WORKERS)
	- `--buf-kb <int>` (FILEDO_CHECK_BUF_KB)
	- `--mode quick|balanced|deep` (FILEDO_CHECK_MODE)
	- `--balanced-min-mb <int>` (FILEDO_CHECK_BALANCED_MIN_MB)
	- `--min-mb <float>` / `--max-mb <float>` (FILEDO_CHECK_MIN_MB / FILEDO_CHECK_MAX_MB)
	- `--include-ext ".jpg,.png"` / `--exclude-ext ".bak,.tmp"` (FILEDO_CHECK_INCLUDE_EXT / FILEDO_CHECK_EXCLUDE_EXT)
- Limits
	- `--max-files <int>` (FILEDO_CHECK_MAX_FILES)
	- `--max-seconds <float>` (FILEDO_CHECK_MAX_DURATION_SEC)
	- `--max-duration <dur>` (FILEDO_CHECK_MAX_DURATION) - stop at this time budget (500ms, 30s, 1h30m) and end honestly, not proven, with the partial counts
	- `--precount` / `--no-precount` (FILEDO_CHECK_PRECOUNT)
- Behavior & output
	- `--dry-run` (FILEDO_CHECK_DRYRUN)
	- `--verbose` (FILEDO_CHECK_VERBOSE)
	- `--quiet` (FILEDO_CHECK_QUIET)
	- `--resume` (FILEDO_CHECK_RESUME) - carry on: skip the files an earlier run already read cleanly (the good list)
	- `--reset` (FILEDO_CHECK_RESET) - forget the good list of earlier runs and read every file again
- Reporting
	- `--report csv|json` (FILEDO_CHECK_REPORT)
	- `--report-file <path>` (FILEDO_CHECK_REPORT_FILE)
- Good files cache
	- `--good-list <path>` (FILEDO_CHECK_GOODLIST)
- HDD‑friendly I/O (single-reader + adaptive throttling)
	- `--single-reader auto|on|off` (FILEDO_CHECK_SINGLE_READER)
	- `--ewma-alpha <float>` (FILEDO_CHECK_EWMA_ALPHA)
	- `--ewma-high-frac <float>` (FILEDO_CHECK_EWMA_HIGH_FRAC)
	- `--ewma-low-frac <float>` (FILEDO_CHECK_EWMA_LOW_FRAC)
	- `--max-sleep-ms <int>` (FILEDO_CHECK_MAX_SLEEP_MS)
	- `--sleep-step-ms <int>` (FILEDO_CHECK_SLEEP_STEP_MS)
	- `--hdd-sleep-ms <int>` (FILEDO_CHECK_HDD_SLEEP_MS) - a fixed pause after each file, per reader

Examples:

```bash
# Balanced mode, worker override, ETA precount
filedo check D:\Data --mode balanced --workers 6 --threshold 1.8 --precount

# Force single-reader for HDD/USB with adaptive throttling
filedo check F:\Photos --single-reader on --ewma-alpha 0.2 --max-sleep-ms 250

# Filter by extensions, cap files, save CSV report
filedo check D:\Media --include-ext .jpg,.png --max-files 1000 --report csv --report-file D:\rep.csv

# Use custom good files cache list and quiet output
filedo check D:\Data --good-list D:\check_files.list --quiet
```

- One-time warm-up allowance up to 10.0s before the first read (spin-up)
- The damaged and good lists live in `%LOCALAPPDATA%\FileDO\state` (never beside your files) and name each file by path, size and modification time, so a changed file is read again; copy keeps its own skip list
- A file already on the damaged list is reported again without being read (exit 1); a locked or unreadable file or folder is *could not verify* (exit 2), never *damaged*; parallel workers; Ctrl+C supported

### Installation

#### Option 1 - winget (recommended)

```powershell
winget install SerZhyAle.FileDO
# short form (works once Microsoft indexes the moniker):
winget install filedo
```

This installs the CLI tools (`filedo`, `filedo_check`, `filedo_fill`, `filedo_test`) plus the `filedo_win` GUI (a window with a page per job), and adds them all to your `PATH`. To upgrade later:

```powershell
winget upgrade SerZhyAle.FileDO
```

To uninstall:

```powershell
winget uninstall SerZhyAle.FileDO
```

Also available in the [Microsoft Store](https://apps.microsoft.com/detail/9PH1LPCMRG83) - the same tools, installed and updated by the Store.

Or with [Scoop](https://scoop.sh), from the author's own bucket:

```powershell
scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket
scoop install serzhyale/filedo
```

Scoop installs the same tools from the release zip, puts all five on its `PATH` and adds a **FileDO** entry for the window to the Start menu; `scoop update filedo` upgrades it, `scoop uninstall filedo` removes it.

#### Option 2 - Installer (setup EXE)

Download `FileDO-<version>-setup.exe` from [Releases](https://github.com/SerZhyAle/FileDO/releases/latest) and run it. This is the option that makes FileDO an ordinary Windows program rather than a folder of executables:

- installs the binaries into `C:\Program Files\FileDO` and puts `filedo` on the system `PATH`;
- creates a **Start menu entry** and a **desktop icon** for the FileDO window (`filedo_win.exe`), and a second Start menu entry, **FileDO Disk Manager**, that opens the Disk manager straight (`filedo_win.exe --disks`);
- registers the **Explorer integration**: a `File DO..` group in the right-click menu of files and folders - Secure (keeping, deleting or wiping the original, or under a random name), Unsecure (optionally deleting the container or starting the restored file), Wipe this file, Check this file, Info - plus the `.fd-sec` document type with its own icon, whose double-click is exactly the Unsecure-and-start entry: a console asks for the password there, restores the original under its true name into `%LOCALAPPDATA%\FileDO\reveal` - readable by this account and the system only - hands it to whatever program owns its real extension, and takes that copy away again when the console window closes. On Windows 11 the installer registers a localized top-level Explorer menu (with Unsecure entries shown only for `.fd-sec` containers, and **Open in FileDO Commander** on folders, folder backgrounds and drives when Commander is installed; Windows 11 groups both folder entries under `FileDO`) without Developer Mode or any custom Root CA certificate, skipping it when the Store build is installed to avoid duplicates, and keeping the classic fallback under *Show more options* for restricted, non-elevated or `SYSTEM` installs;
- registers the **`.fdd` disk container type** (feature *Disk container files (.fdd)*): its icon, a double-click that opens the FileDO window and mounts the virtual disk, and *Mount read-only* and *Unmount* in the right-click menu - see [Virtual Disks](#virtual-disks-fdd).

The installer is not code-signed, so on first run Windows may show *Windows protected your PC* and then ask for administrator permission. Compare the SHA256 (the `.sha256` file published next to the download; `certutil -hashfile FileDO-<version>-setup.exe SHA256`), then choose *More info* and *Run anyway*. Why the warning appears, what the administrator prompt is used for, and what FileDO never does: [Windows warned you about FileDO](https://serzhyale.github.io/FileDO/guides/install-trust.html).

The last three are features you can deselect on the installer's "Choose what to install" page, and turn on or off later with **Change** in Apps & features. For an unattended rollout:

```powershell
# everything, no questions asked
FileDO-<version>-setup.exe /quiet
# ..with a log, if it has to be explained afterwards
FileDO-<version>-setup.exe /quiet /log install.log
# remove it again
FileDO-<version>-setup.exe /uninstall
```

The same release also publishes the bare `FileDO-<version>-windows-x64.msi` - the setup EXE carries exactly that file inside it - for deployment tools that want the package and the feature names directly:

```powershell
msiexec /i FileDO-<version>-windows-x64.msi /qn ADDLOCAL=Main,ExplorerIntegration,DiskContainerIntegration,DesktopShortcut
msiexec /i FileDO-<version>-windows-x64.msi /qn ADDLOCAL=Main   # no Explorer entries, no .fdd type, no desktop icon
```

Uninstalling removes everything the installer wrote, the registry entries included.

#### Option 3 - Microsoft Store (MSIX)

One package, three entries: a clickable **FileDO** tile - a GUI with a page per job, whose Command page builds and runs any command - the **FileDO Commander** two-panel file manager tile (also `filedo_commander`), and the `filedo` command exposed on `PATH` for any terminal. Best when you want the graphical window, Commander and the CLI together. On Windows 11 the Store build includes the top-level Explorer right-click menu with localized labels (via a packaged Explorer command hosted in a COM surrogate): `File DO..` on files and folders (with Unsecure entries shown only for `.fd-sec` containers) and **Open in FileDO Commander** on folders, folder backgrounds and drives; on folders Windows 11 groups both entries under `FileDO`. It **does** claim the `.fd-sec` file type: a double-click on a container opens the FileDO window on its *Open a secret file* page with that container already chosen, and the password is asked there. It claims the `.fdd` type too, without mount menu entries, because the Store build cannot mount a virtual disk: a double-click opens the FileDO window on that container, where it can be read, verified and exported - see [Virtual Disks](#virtual-disks-fdd).

#### Option 4 - Manual download

1. **Download**: Grab the latest `FileDO-<version>-windows-x64.zip` from [Releases](https://github.com/SerZhyAle/FileDO/releases/latest)
2. **Extract** anywhere (e.g. `C:\Tools\FileDO`). Keep all the extracted files together: the window and Commander share the .NET runtime files that lie beside them.
3. **Optional**: add the folder to your `PATH` so you can call `filedo` from any directory
4. **GUI**: the zip includes `filedo_win.exe` - run it next to `filedo.exe` for the graphical window (a page per job, plus a Command page)
5. **Run**: execute from command line or GUI

#### Explorer integration without an installer

winget, Scoop, the portable zip and `go install` never run an installer, so they register nothing at all. Ask for the same group and document type yourself, and take them back the same way:

```powershell
filedo fdsec register              # for this user
filedo fdsec register -all-users   # machine-wide (needs an elevated console)
filedo fdsec unregister            # removes exactly what was written
```

FileDO removes only what it marked as its own: a document type that meanwhile belongs to another program is left alone, and whoever owned `.fd-sec` before FileDO did gets it back. A machine that already has the installer's registration is left alone too - the per-user copy would show every entry twice. Entries registered with `fdsec register` stay classic and live under *Show more options* on Windows 11.

#### Option 5 - Build from source

```powershell
git clone https://github.com/SerZhyAle/FileDO.git
cd FileDO
.\build.ps1   # or build.bat
```

Requires Go 1.24+. Builds all four executables into `dist/bin/`.

Build only the main CLI:

```powershell
go build -o filedo.exe .\cmd\filedo
```

#### FileDO Service (optional)

`filedoserv` indexes your local disks so `list` and `sizes` answer at once. It is a separate `FileDOServ-<version>-x64.msi` on GitHub Releases (Windows x64, administrator rights, one allowed account, not code-signed) and is not part of any FileDO package, winget or the Store. [Guide](https://serzhyale.github.io/FileDO/guides/filedoserv.html).








---

## Core Operations

<table>
<tr>
<td width="50%">

### Device Testing

Guide: [Check storage](https://serzhyale.github.io/FileDO/guides/check-storage.html).

```bash
# Information
filedo C: info
filedo D: short

# Fake capacity detection
filedo E: test
filedo F: test del

# Performance testing  
filedo C: speed 100
filedo D: speed max
```

</td>
<td width="50%">

### File & Folder Operations

Guides: [Duplicates, copy, and compare](https://serzhyale.github.io/FileDO/guides/files-and-copies.html) and [Erase and wipe](https://serzhyale.github.io/FileDO/guides/erase.html).

```bash
# Folder analysis
filedo C:\temp info
filedo . short

# Performance testing
filedo C:\data speed 100
filedo folder . speed max

# Network operations
filedo \\server\share test
filedo network \\nas\backup speed 100

# Batch operations
filedo from commands.txt
filedo batch script.lst

# Cleanup
filedo C:\temp clean
```

</td>
</tr>
</table>

---

## Secret Files (`.fd-sec`)

Guide: [Secret files](https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html).

One file - or one folder, its whole tree - goes into one container, behind a password, and comes back
out - from the command line, from the Explorer menu, or from the **Protect** pages in the window. The
original's true name, its real size and its timestamps are sealed inside, and for a folder every entry's
path, size and timestamps too; the container itself reveals only its own size, its visible name, and its
timestamps (`rename` writes a nameless blob). Nothing on disk tells a folder container from a file one.

```bash
# Pack it (asks for the password twice, with no echo)
filedo report.docx secure

# Pack it and get rid of the original - the recoverable way, and the harder one
filedo report.docx secure del p:hunter2
filedo report.docx secure wipe p:hunter2

# Get it back under its sealed name, or into this folder
filedo report.fd-sec unsecure
filedo report.fd-sec unsecure here

# Open it in the program it belongs to, without unpacking it
filedo report.fd-sec reveal

# A folder packs to one file the same way, and comes back as the whole tree
filedo "Tax 2025" secure
filedo "Tax 2025.fd-sec" unsecure to D:\Restored

# The quiet suite: a harder key, no trace of alignment - but only FileDO opens it
filedo report.docx secure suite2
```

A folder is packed whole - empty subfolders included - and restored whole: into a fresh temporary folder
first, moved into place only after every file has verified, and never into or over a folder that already
exists (`-y` restores under a suffixed name instead). A folder holding a junction, a symbolic link or a
mount point is refused rather than followed. `del` and `wipe` remove the original tree only after the
container has been read back, and only if the folder has not changed since it was packed. `reveal` opens
one file, so it refuses a folder container and points at `unsecure`.

`suite2` seals one file (not a folder) with suite 2 instead of the default suite 1: a pepper-folded
Argon2id key at 256 MiB and XChaCha20-Poly1305 in 64 KiB frames, so the file is noise from its first byte,
without even the 512-byte cluster length pattern suite 1 has. It keeps the true name, the real size and
the time of encryption, but not the original's own timestamps - the restored file gets the current time.
Only FileDO from this version on opens it: older FileDO builds report it as damaged or as a wrong password,
and FastMediaSorter apps cannot open it, so suite 1 stays the default. `unsecure`, `reveal`, `fdsec info`
and `fdsec verify` find the suite themselves; nothing else changes, and an empty password is still
obfuscation only.

Five things said plainly, because a security feature that oversells itself is worse than none:

- **An empty password is obfuscation only - no secrecy.** It is accepted, and every surface that takes a
  password says what it is worth while it is being typed.
- **`wipe` lowers the odds of recovery and promises nothing.** On SSDs and on copy-on-write or journaled
  file systems, overwriting a file in place does not guarantee the old blocks are gone.
- **`wipe` never overwrites a file that has another hard link.** The overwrite reaches every name of the
  file, so the original is kept and the run says so; remove the extra links first, or use `del`.
- **A revealed copy lives in `%LOCALAPPDATA%\FileDO\reveal`**, read-only, readable by this account and the
  system only. It goes when you say so, or when the program that opened it lets go of it.
- **`unsecure start` - the double-click - puts its copy in that same protected folder**, not beside
  the container, and removes it when the console window closes. That copy is your own file rather
  than a read-only view, and if the program still has it open when the window closes, the next
  FileDO start sweeps it. Plain `unsecure` is the one that brings the file back for good.
- **A power loss leaves that copy on disk until the next FileDO start**, which sweeps it. Nothing else
  will.

There is no recovery key: a forgotten password is a lost file. The original is kept unless you ask for it
to go, and nothing is removed before the container has been written, read back and verified. Executables
and scripts are never launched out of a container - they are extracted and their location shown.

In the window, the **Protect** group carries the same three operations as pages: the password is masked,
typed twice when packing, and handed to `filedo.exe` out of sight - it reaches no command line, no run
report and no history file. A double-click on a `.fd-sec` does not open that window; it runs
**Unsecure and start** on the console, exactly as the Explorer menu entry of the same name does.

---

## Backup and Restore

Guide: [A folder in one backup file](https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html#backup).

A folder, a whole drive or a network share goes into one file - a plain `.zip` that any zip tool opens on
any computer, or that zip sealed into a `.fd-sec` container behind a password - and comes back to its old
address or a new one. Before packing, FileDO reads a sample of the content for at most 10 seconds and
picks the compression density itself: photos and videos are stored as they are, text and documents are
packed tighter; the chosen level and the probe time are printed, and `level <0-9>` names the density
instead.

```bash
# D:\Photos-<yyMMddHHmm>.zip beside the folder; any zip tool opens it
filedo backup D:\Photos

# Somewhere else, at a density you name
filedo backup D:\Photos to E:\Bak level 9

# Sealed into Photos-<yyMMddHHmm>.fd-sec (password asked twice); keep-zip keeps the plain zip too
filedo backup D:\Photos sec

# A network folder the same way; a whole drive needs the word root and your yes after the size estimate
filedo backup \\nas\share\Docs
filedo backup E:\ root

# A numbered set of the last 7 in E:\Bak: Photos_001.zip .. Photos_007.zip; once 7 stand, the new one replaces the oldest
filedo backup D:\Photos to E:\Bak gen 7

# The set named by stem instead of the folder's name, and sealed: Docs_001.fd-sec ..
filedo backup D:\Photos to E:\Bak gen 7 stem Docs sec

# Dated retention in E:\Bak: retire set files older than 7 days after the new copy is verified and renamed
filedo backup D:\Photos to E:\Bak keep-days 7

# Keep the first backup of each calendar month forever, named by stem and sealed
filedo backup D:\Photos to E:\Bak stem Docs keep-days 7 keep-monthly sec

# Rebuild the folder beside the archive, or under another address
filedo restore Photos-2611101530.zip
filedo restore Photos-2611101530.fd-sec to D:\

# Verify a saved backup on demand (plain zip or sealed) without unpacking or changing it
filedo backup verify Photos-2611101530.zip
filedo backup verify Photos-2611101530.fd-sec

# A plain zip may take a package name: read it, look inside, take one entry out, add files in the order named
filedo backup D:\Build to E:\Out\app.apks
filedo backup verify E:\Out\app.apks
filedo archive list E:\Out\app.apks
filedo archive extract E:\Out\app.apks --entry base.apk --out D:\Work\base.apk
filedo archive add E:\Out\app.apks D:\Work\extra.apk D:\Work\notes.txt
```

- **The result is one file named `<source>-<yyMMddHHmm>`**: the name of the folder (or drive) that was
  packed, a dash, then the year, month, day, hour and minute of the backup, and `.zip` - or `.fd-sec`
  when sealed. `D:\Photos` backed up on 17 November 2026 at 16:52 gives `Photos-2611171652.zip`.
  Without `to` it is written beside the folder (a drive's backup goes to the current folder); `to` names
  another folder, or a new file name.
- **The zip records the folder's name, never its path**, so a plain backup handed to someone else does
  not show how your disk is organised. `restore` rebuilds the folder beside the archive; `to <dir>`
  names any other address, the original one included.
- **Nothing is merged or replaced.** A folder that already exists at the destination is left as it is:
  `restore` asks to write beside it as `<name>-1`, and `suffix` answers yes in a batch. An existing
  archive name is never overwritten either.
- **An archive whose entry names would leave the destination** - `..`, an absolute path, a drive
  letter, a device name such as `CON` - is refused whole, before anything is written.
- **The Windows drive itself is refused**; on another whole drive the page file, the hibernation file and
  `System Volume Information` are skipped, and the run says so. The archive is never written inside the
  folder it packs.
- **A junction or symbolic link in the source refuses the backup** and names the entry; `skip-links`
  leaves the links out and lists every one of them, so an incomplete copy is never silent.
- **What is carried**: the files, the empty folders and each file's modification time. Permissions,
  alternate data streams and links are not.
- **A stopped run (Ctrl+C) leaves no archive behind** - only finished files ever get their final name.
  A sealed restore with a wrong password, a file that is not a container and a damaged container end in
  the same answer, as they do for `unsecure`; `del` removes the archive after a successful restore.
- **A numbered set keeps the last N backups.** `gen <1-999>` names the keep-count and switches the set on;
  `to` then names a folder, and `stem <name>` names the set (one file-name part; the folder's name by
  default, so two folders of one name get two stems). The files are `<stem>_001.zip` .. `<stem>_NNN.zip`,
  `.fd-sec` with `sec`. The number is read from the folder alone - the newest file of the set, by
  modification time, gives the one after it, `001` after the keep-count - so a restart or an upgrade cannot
  fork it, and a deleted number does not stop a run. Once the set is full, the new file is built under a
  partial name and read back first; only then is the oldest one removed and the new one renamed into its
  place - at most one file per run, only a name of the set, and a failed or stopped run removes nothing.
  The folder needs room for one file more than the set holds while the run works. `keep-zip` does not go
  with `gen`. With `--events` the result carries `generation`, `retiredGeneration` (0 = none) and
  `keepCount`.
- **Dated retention prunes older backups while keeping the first of each month.** `keep-days <1-999>`
  retires set files `<stem>-<yyMMddHHmm>.zip` (`.fd-sec` with `sec`) older than N days by local wall-clock
  time read from the file name alone - never modification time, so sync folders do not alter retention; `to`
  names a folder, and `stem <name>` names the set. Add `keep-monthly` so the earliest file of each calendar
  month stays forever. The new file is built under a partial name, read back, renamed into place, and only
  then are expired files retired (several may retire in one run; a failed or stopped run removes nothing).
  `keep-days` does not combine with `gen` or `keep-zip`, and `keep-monthly` needs `keep-days`. With
  `--events` the result carries `retiredCount`, `keptCount`, `keepDays`, and (with `keep-monthly`)
  `monthlyKept`.
- **Verify a saved backup on demand without unpacking.** `filedo backup verify <archive.zip|archive.fd-sec>`
  reads the archive from start to finish, screens every restore path for unsafe entries, and checks every
  file's checksum without writing beside the archive or changing it; a sealed backup asks for its password,
  authenticates the container first, and checks the zip inside in a private temporary sandbox removed on
  exit or cancel. It reports `Passed` (exit 0), `Failed` when damaged (exit 1 for a zip; 20 or 21 for a
  sealed container), or `Not proven` when the drive, share, permissions or a file lock prevented reading.
- **A plain zip may carry a package extension.** `backup` and `archive` write the zip as `.zip`, `.apk`, `.apks`,
  `.aab`, `.jar`, `.msix` or `.appx` when `to` names such a file; the answer line says `ZIP format` and, with
  `--json`, `data.format` is `zip`. `restore`, `backup verify`, `archive list`, `archive extract` and `archive add`
  read such a file like any zip. Any other extension is refused (exit 10). A sealed backup is always `.fd-sec`; the zip
  inside it and the plain zip that `keep-zip` leaves beside it stay `.zip`, and a sealed destination named `.apks` is
  refused.
- **Look inside a zip and take one entry out.** `filedo archive list <zip>` prints every entry with its sizes and
  CRC-32 checksum and changes nothing (`--json` carries `entryCount` and `entries`). `filedo archive extract <zip>
  --entry <path> --out <file>` writes one entry to the file under a partial name, checks its CRC-32 and only then gives
  the file its name; an existing file is left alone and the command refuses (exit 10) unless `--replace` is given, and a
  folder entry is refused. With `--dry-run`, `extract` shows what it would write.
- **Add files and folders to a zip that exists.** `filedo archive add <zip> <file|folder>.. [--name-in-archive <path>]
  [--replace]` stores a folder with everything below it, merging into a folder the zip already holds (a junction or
  symbolic link inside it is refused). It
  appends in the order given and leaves every other entry byte for byte as it was; a name already in the zip
  is refused unless `--replace` puts the new file in that entry's place. The new zip is written beside the old one,
  read back and compared with the plan, and only then takes the old one's place, so a stop or a failed read-back leaves
  the old zip untouched. `--dry-run` shows the plan. A sealed `.fd-sec` container is refused by all three commands, and
  adding to a signed `.apk` removes its APK signing block - sign the package afterwards. `list`, `extract` and `add`
  after `archive` are commands of their own; a source with one of those names is written `.\list`.
- **Read 7z and rar too.** `archive list`, `extract` and `test` also open `.7z`, `.rar` and `.cbr` (solid,
  self-extracting and multi-volume) without 7-Zip or WinRAR, and `archive extract` unpacks a single `.gz`. These
  formats are read only; password-protected 7z and RAR archives are refused.
- **A backup is one whole copy, made when you run it** - there is no schedule, no history of earlier
  backups and no incremental layer; a numbered set or dated retention is only a bounded rotation of whole
  copies, and the schedule is yours. A single file goes into a container with `secure` instead.

In the window, the **Protect** group carries all three operations as pages - **Back up a folder**,
**Restore from a backup** and **Verify a backup** - and the **Command** page builds them too (`backup`,
`backup sec`, `restore`, `backup verify`).
The password is typed out of sight (twice for a sealed backup) and reaches no command line.
Step 3 of **Back up a folder** also asks how many backups to keep in a numbered set, or how many days to
keep dated backups (with the choice to keep the first backup of each month), and what to call the set.

---

## Virtual Disks (`.fdd`)

Guide: [Virtual disks](https://serzhyale.github.io/FileDO/guides/virtual-disks.html).

A container is one ordinary `.fdd` file that holds a whole volume. Mounted, it is a drive letter like any
other; unmounted, it is a file you can copy, back up, or read with FileDO alone, without mounting it. The
format is published in full as the `FDD-FORMAT` contract, and what a program that reads or writes one must
do as `FDD-BEHAVIOUR`, so the data does not depend on FileDO staying around.

```bash
# Create a 20 GB container (plain: the file grows as data is written), then mount it
filedo vd new work.fdd 20G
filedo work.fdd mount

# Save, mark it closed cleanly, detach
filedo X: unmount

# An encrypted one: vault always asks for a password (twice)
filedo vd new private.fdd 5G vault

# Read it without mounting - no administrator rights, nothing written to the container
filedo work.fdd info
filedo work.fdd verify
filedo work.fdd export D:\work.vhd vhd

# Change it while it is not mounted
filedo work.fdd grow 40G
filedo private.fdd pass
filedo private.fdd clone open-copy.fdd nopass
```

Four profiles for `vd new`: `plain` grows as it fills, `fast` reserves the whole size now, `ram` keeps the
volume in memory while it is mounted and saves it to the file every few seconds (a crash loses what came
after the last save), and `vault` is always encrypted. `seal` writes a copy that is read-only for good,
`clone` a writable copy with its own identity, `compact` gives the file's unused space back. `format` erases
the volume (`fs ntfs` or `fs exfat`) and `destroy` removes the container file (`wipe` overwrites it first):
both ask first, and both refuse a mounted container - no flag skips that check. `chkdsk` scans the volume inside an unmounted container and writes nothing, and `chkdsk fix` runs `chkdsk /f` on it - the repair for a container that was not closed cleanly - and asks first. `vd add work.fdd as work`
gives it a short name, `vd list` and `vd status` show what is known and what is mounted, and
`vd auto work logon` mounts an obfuscated container when you sign in. `vd guard on` adds the shutdown guard:
when your session ends - a shutdown, a restart or a sign-out, never sleep - it saves `ram` disks first and then
unmounts every mounted container, so each one is closed cleanly; `vd guard status` shows its last run. A `.vhd`,
`.vhdx` or `.iso` mounts through Windows' own image support: `filedo disk.vhdx mount`.

Two words, two different promises, and FileDO never swaps them:

- **Without a password a container is obfuscated, not encrypted.** Obfuscation keeps the volume from a
  casual look and from tools that scan for disk images - and from nobody who has the file and FileDO.
  `info` says which of the two a container is.
- **With a password it is encrypted**: the file cannot be read without it. There is no recovery - a
  forgotten password is a lost container. `pass` changes the password without rewriting the data, so
  copies of the file made earlier still open with the old one.
- **A password is never removed in place.** An empty new password is refused; `clone <new.fdd> nopass`
  writes an obfuscated copy instead, and the encrypted original stays as it was.
- **Encryption protects the file, not a mounted volume.** While it is mounted, every program you run can
  read it, like any other drive. An `export` of an encrypted container is not encrypted either, and `ram`
  with a password may let Windows page unencrypted data out to the page file.
- **`verify` reads, it does not prove.** It reads the headers, the map and every allocated cluster and
  reports damage (exit 21), but format 1.0 keeps no checksums of the data, so the data is read, not
  verified.

What the platform needs, said plainly:

- **Windows only.** The drive letter comes from the iSCSI initiator built into Windows, talking to a block
  server inside `filedo.exe` that listens on 127.0.0.1 only - nothing leaves this computer, and the
  container never goes to any network - unless you choose to share it (below).
- **Mounting needs administrator rights.** `mount`, `unmount`, `save`, `format`, `chkdsk` and `vd auto` ask Windows for
  administrator consent for the initiator step; the password never goes there, and the block server itself
  never runs elevated. A batch never raises that prompt - run it from an elevated console. When the
  Microsoft iSCSI Initiator service cannot be used, the run ends with exit 23 and nothing is mounted.
- **The Microsoft Store build cannot mount.** A packaged app can neither configure the iSCSI initiator nor
  ask for administrator rights, so there `mount`, `unmount`, `save`, `format`, `chkdsk`, `vd auto`, `vd guard` and `vd register`
  end with exit 22. `info`, `verify`, `export`, `compact`, `grow`, `seal`, `clone`, `pass`, `destroy`,
  `vd new`, `vd list`, `vd status`, `vd add` and `vd forget` work there too; to mount, use the setup or the
  portable build from GitHub.
- **A mount outlives the window.** Closing the FileDO window leaves the drive and its server in place, and a
  new window lists them again; unmount in the Disk manager, on the Disks pages, or with `filedo X: unmount`.

In the **Disk Manager**, select a registered file-backed disk and choose **Share with Fast Media Sorter & Sharing..** in its detail pane or More menu (`Ctrl+Shift+S`). Start that program's Share Manager first. If its worker cannot be reached, the dialog offers retry and the [installation page](https://serzhyale.github.io/FastMediaSorter_Lite/); an unavailable worker does not prove the program is absent. Enable the optional FileDO disk component if needed. Its desktop installer is unsigned. Access is read and write by default; tick Read-only access to change that, and sealed disks stay read-only. Enter the folder name and optionally open it for paired devices. A disk already mounted by FileDO is disconnected cleanly after confirmation, saving RAM first through the normal unmount. If FileDO automatic mounting is enabled, explicitly agree to disable it; a manual `keep` watcher ends with the unmount. FMS autostart remains a separate opt-in. **Close shared disk** keeps registration; **Stop sharing** removes it and its saved FMS autostart key. If a step fails, completed steps remain: refresh, retry the remaining action, or stop sharing before explicitly restoring local mounting and its prior automatic policy. Pair clients through Share Manager. This publishes files over SFTP, not a Windows SMB share. Session sharing requires sign-in; a service host stays available without sign-in. Partition disks and external-worker controls from the unverified Store build are unavailable here; use the desktop build for this workflow. The step-by-step page - prerequisites, every dialog and recovery - is [Sharing FileDO disks with Fast Media Sorter](https://serzhyale.github.io/FileDO/guides/fms-sharing.html).

**Sharing a disk with Fast Media Sorter for Windows (optional).** If Fast Media Sorter for Windows is
installed, `vd share work.fdd on` offers a disk to the phones and tablets you paired with it, as one more
folder; `vd open`, `vd close` and `vd autostart` open it for them, close it, and open it again after a
restart. FileDO opens no network connection for this - it talks to that program over a local pipe, and that
program serves the files. An encrypted disk is unlocked here, on this PC, never from the phone; while it is
open, every paired device can read its files, and `vd autostart` keeps its password on this PC, protected for
that program, until you turn autostart off, stop sharing or change the password. A shared disk is held by that
program, so `mount` refuses it while it does; `vd status` says who holds it. Only the Server edition of Fast
Media Sorter for Windows keeps shared disks available with nobody signed in.

Exit codes of one container command follow the unified table: 0 done (also clean `reveal` close), 10 usage or declined confirmation, 11 missing target, 12 permission, 13 storage full, 14 I/O or destination-name refusal, 15 network failure, 16 stopped, 20 wrong credential or tamper, 21 damaged, 22 unsupported, 23 transport unavailable, 24 busy (mounted, open or locked). A batch aggregates 20/21 to 1 and other 20-24 codes to 2.

In Explorer, the setup EXE's *Disk container files (.fdd)* feature (`DiskContainerIntegration`) gives `.fdd`
its icon and three entries that open the FileDO window. A double-click mounts: a clean obfuscated container
at once; an encrypted one asks for its password in the window, never on a command line; one that was not
closed cleanly says so first, with the time of its last complete save, and waits; one already mounted opens
its drive. The right-click menu adds *Mount read-only* and *Unmount* (on Windows 11 under *Show more
options*). Without the installer, `filedo vd register` (add `-all-users` for the whole machine) writes the
same and `filedo vd unregister` takes it back. In the window, the **Disks** group has a page for each
operation, and it words both protections exactly as the console does.

The **Disk manager** is a second window of the same `filedo_win.exe` - not a new program - with one row per virtual disk: the disks in your list, the ones mounted now, and the VHD, VHDX or ISO images FileDO mounted. Each row shows its state in words beside a glyph (*Mounted*, *Mounted, read-only*, *Mounted, 180 MiB not saved* for a `ram` disk, *Server gone - volume offline*, *Image mounted*, *File missing*, *A different container is at this path*, *Unreadable*, *Not closed cleanly*, *Not mounted*), and the list keeps itself true without a manual refresh. Around it sit a toolbar (*New disk..*, *Add..*, *Mount*, *Unmount*, *Open*, *Save*, *More actions*, *Refresh*, *Help*, *Main window*), a filter row and a detail pane with the buttons that apply; a button that cannot be used says why in its tooltip and in the pane, and the Microsoft Store build, which can never mount, hides the mount controls instead of greying them. A double-click or Enter mounts a disk at rest and opens the drive of a mounted one - it never unmounts; drag `.fdd` files onto the list to add them, or a `.vhd`, `.vhdx` or `.iso` to mount an image after one confirmation. *New disk..* first asks where the disk keeps its data: *File on a drive..* opens the *Create a disk* page in the main window, *Partition on free disk space..* opens the manager's own partition dialog - a map of each GPT disk's free space, the size, profile, label and name (the Microsoft Store build offers the file only). For a file disk, *Export*, *Compact*, *Grow*, *Seal copy*, *Clone*, *Change password*, *Format* and *Destroy* open their job page in the main window with the container chosen; *Format* and *Destroy* keep their typed confirmation there. A [partition disk](#partition-disks)'s row says *Partition not connected* or *Partition changed* when it is not where it was registered, offers *Image to file..* to copy it into a new `.fdd` file, and is deleted in the manager itself: *Destroy* asks for its name typed and can overwrite the partition first. *Adopt partition..* (under *More actions*, or a right-click on empty space) lists the FileDO partitions on this computer's disks that are not in the list and adds the chosen one under a name; the Store build hides *Image to file* and *Adopt*.

Open it from the **FileDO Disk Manager** Start menu entry the installer adds (it runs `filedo_win.exe --disks`), from the **Disk manager** button at the top right of the FileDO window or the first row of its Disks group (**Ctrl+Shift+D** too), or with `filedo_win.exe --disks`; its **Main window** button brings the FileDO window forward. **F1** opens its help - what a row says, the keyboard table, links. The first time the manager opens, a welcome explains what a virtual disk is and says: *Obfuscated, not encrypted: anyone with this file and FileDO can read it. It opens without a password.* *Encrypted: it opens only with its password.* It adds that Windows asks for administrator consent at every mount and unmount - and, for a partition disk, at every read too - and it offers *Create my first disk..*, *Add a .fdd file I already have..*, *Read the guide on the website* and *Not now*. The keyboard table and pictures are in the [virtual disks guide](https://serzhyale.github.io/FileDO/guides/virtual-disks.html#manager). Closing the manager never unmounts a disk.

### Partition disks

Guide: [Partition disks](https://serzhyale.github.io/FileDO/guides/virtual-disks.html#partition).

A virtual disk can also live in a partition instead of a file. FileDO creates a new GPT partition in the
unallocated space of a disk and fills it, whole, with one container; nothing outside that free space is
changed - FileDO never converts, resizes or writes into an existing partition. GPT disks only: MBR, dynamic,
Storage Spaces, iSCSI, removable and USB disks are refused, and `vd disks` names the reason for each. What
you gain is a disk that no host file system holds, which Windows does not give a letter or offer to format,
with its space reserved; what you do not gain is speed.

```bash
# Every disk, its partitions and its free space - each extent usable or not, and why (no administrator rights)
filedo vd disks

# A partition disk across one whole free extent (the create line vd disks prints), named data
filedo vd new part disk:{GPT-GUID} size max at <offset> as data
filedo vd mount data

# Copy it into an ordinary .fdd file, which reads without administrator rights
filedo vd image data to D:\data.fdd

# Register a FileDO partition this PC does not know (a disk moved here from another PC)
filedo vd adopt fdpart:{GUID} as data

# Delete the partition: type the disk's name to confirm; the space returns to unallocated
filedo vd destroy data
```

`<disk>` is `disk:{GUID}` or the number `vd disks` printed; `size` is `max` or a size such as `40G` (rounded
down to 1 MiB, at least 64 MiB). The default profile is `fast`; `plain`, `vault` and `ram` work too. The
first mount formats the volume NTFS. A partition disk is addressed by its name or its locator
`fdpart:{GUID}`, never by a path; `mount`, `unmount`, `save`, `info`, `verify`, `export`, `pass`, `seal`,
`clone`, `vd auto` and the shutdown guard work as they do on a file, `compact` and `grow` do not (its size is
fixed), and sharing it through Fast Media Sorter is refused for now. `vd forget` drops the name and leaves the
partition on its disk; `vd destroy .. wipe` overwrites the partition before deleting it. A refused disk ends
with exit 22, a declined consent with exit 23, and a layout that changed since it was listed with exit 14 -
with nothing changed.

- **Administrator consent for every read, not only to mount.** A partition cannot be opened without
  administrator rights, so `info`, `verify`, `export`, `pass`, `seal`, `clone` and `vd image` ask Windows for
  consent too. `vd image` removes that need: the file it writes is an ordinary `.fdd` that every read path
  opens without administrator rights.
- **Not faster than a file disk.** Measured end to end on an NVMe drive, a partition disk was slower than a
  `.fdd` file on NTFS. Choose it for the fixed, separate space, not for speed.
- **`fast` overwrites the free space; `plain` and `vault` do not.** Whatever the free space held before stays
  in the unused clusters of a `plain` or `vault` partition disk until the volume writes over it; `fast`
  overwrites the whole partition when it is created.
- **Windows' Disk Management (`diskmgmt.msc`) still shows the partition and can delete it.** Deleting it
  there deletes the disk inside, with no question about its contents. FileDO's own `vd destroy` is the safe
  way: it refuses a mounted disk, asks you to type the disk's name, and deletes only a partition it has
  proven to be FileDO's.
- **Partition disks are not available in the Microsoft Store version.** There `vd disks` says so and every
  partition command ends with exit 22; use the setup or the portable build from GitHub.

---

## Key Features

### **Fake Capacity Detection**
- **100-file verification** with 1% capacity each
- **Random position verification** - each file checked at unique random positions every time
- **Anti-sophisticated fake protection** - defeats controllers that preserve predictable data positions  
- **Readable patterns** - uses `ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789` for easy corruption detection
- **Fast raw probe** (`probe`) - writes 32 markers via direct LBA access, completes in ~1 min (requires Admin)

### **Performance Testing**
- Real-world read/write speed measurement
- Memory-optimized streaming for large files
- Progress tracking with ETA calculations
- Configurable file sizes (1MB to 10GB)

### **Duplicate File Management**
- Multiple selection modes (oldest/newest by creation time, alphabetical)
- Flexible actions (delete/move duplicates) - each file is asked about unless `-y` (or `--yes`) is given,
  and a run with no console and no `-y` is refused before it touches anything
- SHA-256 grouping, and a byte-for-byte comparison with the kept copy right before every delete or move -
  a hash, cached or fresh, is never the only proof; a move never replaces a file, across drives too
- Hard links and a second name of the same file never count as duplicates; a drive or share root, Windows,
  Program Files and the system TEMP ask for a typed confirmation even with `-y`, and a scan skips Windows
  and Program Files unless it starts inside them
- Hash caching for faster repeated scans - the cache (`hash_cache.json`) lives in
  `%LOCALAPPDATA%\FileDO\state\`, and a cached hash is reused only while the file's size, modification
  time, file ID and change time still match, so an edited file never counts as a duplicate
- Support for saving/loading duplicate lists

### **Copy Operations**
- **Starts at the first file** - a plain copy walks the tree once and copies as it goes; add
  `--precount` to count the tree first for exact totals and an ETA from the start
- **Restartable large transfers (`--resume`)** - opt-in mode for files of 16 MB or more that keeps local checkpoints and staged `.filedo-partial` data for 7 days, verifies the source identity before continuing from the last checkpoint, and preserves the no-replace and atomic final-name rules
- **Progress tracking** with detailed ETA calculations
- **Timeout protection** for corrupted/slow filesystems (3-second timeout)
- **Preserves metadata** - file permissions and timestamps
- **Robust error handling** - continues copying even if individual files fail
- **Universal support** - works with devices, folders, network shares, and individual files
- **Instant copies on Dev Drive and ReFS** (Windows 11 24H2 and later): a file over 16 MB that a plain `copy`, `fastcopy` or `maxcopy` writes within one volume shares its data with the original and takes no extra space. It is not a safety copy - keep that on another drive.

### **Wipe Operations**
- **Contents only** - every entry inside the folder is deleted; the folder itself stays, with its access list, owner, encryption, compression and attributes
- **Honest result** - an entry that cannot be deleted (in use, locked, access denied) is listed and the run exits 2
- **Universal compatibility** - supports devices (`device D: wipe` always means `D:\`), folders, and network shares
- **Confirmation guardrails** - `wipe` always asks `Type WIPE to continue` before
  deleting. Add `--force` (or `-y`) to skip the prompt in automation. Dangerous
  targets - drive/share roots in any spelling, and the TEMP, profile, Windows,
  Program Files and FileDO folders together with every folder above them - always
  require interactive confirmation and are never bypassed by `--force`. A junction
  or symlink target is refused outright: wipe the folder it points to by its own path.

### **Security Features**
- Wipe free space and single files to make recovery harder (no guarantee on SSDs or copy-on-write disks)
- Fill operations with parallel writing and automatic cleanup
- Secret files: one file or one whole folder per `.fd-sec` container behind a password, with a bounded plaintext window when
  one is opened - see [Secret Files](#secret-files-fd-sec) for what each choice does and does not promise
- Batch processing for multiple targets
- Comprehensive operation history, with credentials redacted before anything is written to it
- **Context-aware interruption** - a graceful cancellation that still cleans up after itself

---

## Command Reference

### Target Types (Auto-detected)
| Pattern | Type | Example |
|---------|------|---------|
| `C:`, `D:` | Device | `filedo C: test` |
| `C:\folder` | Folder | `filedo C:\temp speed 100` |
| `\\server\share` | Network | `filedo \\nas\backup test` |
| `file.txt` | File | `filedo document.pdf info` |

For `list`, `sizes`, `hash`, `text-info` and `wait`, a bare single-letter argument (`D`) means a drive (`D:\`), whereas `copy` and `compare` treat it as a folder name; pass `D:\Folder` or `.\a` when you mean a local folder.

### Operations

<!-- BEGIN GENERATED: command-reference -->

_Generated from the command database (`catalog/`); run `packaging/write-readme-commands.ps1` after changing it._

**Check and inspect**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `info` (also `i`, `short`, `s`, `health`) | Show device, folder, file or share information (with drive health counters on devices, link targets on symlinks/junctions, and optional --hash/--text probes on files). | Drive, Folder, File, Network share | `--items-from`; `--only`; `--allow-missing`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - default sha256; `--text`; `--acl`; `--also`; `short`; `health` | Read-only | `filedo D: info` |
| `check` | Read-sweep files to detect slow or unreadable media sectors. | Folder, File, Drive, Network share | `--mode` (`quick`, `balanced`, `deep`, `full`) - default quick; `--threshold` (>= 1 s); `--max-seconds` (>= 1 s); `--workers` (1..64); `--buf-kb` (4..65536 KB); `--reset`; `--report` (`csv`, `json`); `--report-file` | Read-only | `filedo check D:\Data --mode deep` |
| `list` (also `ls`) | List files by name pattern, modification age and size with sorting, limits and full totals. | Folder, Drive, Network share | `--items-from`; `--queries-from`; `--full-walk`; `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - default name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--type` (`file`, `dir`, `all`) - default file; `--dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--links`; `--exclude-path`; `--summary-only`; `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`); `--fingerprint`; `--exclude-hidden`; `--gitignore`; `--recursive` | Read-only | `filedo list D:\Photos --newer 7d --sort size` |
| `sizes` (also `size`, `du`) | Sum subfolder sizes and file counts, sorted largest first, with grand totals. | Folder, Drive, Network share | `--full-walk`; `--depth` (>= 1 levels); `--limit` (>= 1 items) | Read-only | `filedo sizes D:\Data --depth 2 --limit 10` |
| `exists` | Say whether files and folders exist. | File, Folder | `--items-from`; `--resolve` | Read-only | `filedo exists C:\Windows D:\Data\report.xlsx --json` |
| `holders` | Name the programs that hold a file or the files of a folder. | File, Folder |  | Read-only | `filedo holders D:\Data\report.xlsx --json` |
| `hash` (also `checksum`) | Compute SHA-256, SHA-384, SHA-512, SHA-1, MD5 or CRC32 checksums, compare with an expected value, or write (--verified supported with --write) and verify saved checksum lists (read-only; to rewrite files with a new SHA-256 in place, use rehash). | File, Folder, Network share | `--expect-from`; `--eol` (`lf`); `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - default sha256; `--expect`; `--write`; `--check`; `--exclude-dir`; `--exclude-file`; `--items-from`; `--skip-online-only` | Read-only | `filedo hash --items-from items.txt --write checksums.sha256` |
| `text-info` (also `textinfo`, `tinfo`) | Report file or folder text encoding, BOM, line endings, mixed line endings and broken/unexpected characters (read-only). | File, Folder | `--name`; `--depth` (>= 1 levels); `--only-mixed`; `--only-issues`; `--include-binary`; `--include-git`; `--limit` (>= 1 items); `--encoding`; `--skip-online-only` | Read-only | `filedo text-info D:\Work --only-issues` |
| `read-text` (also `readtext`, `rtext`) | Read a text file or line range as UTF-8, reporting its encoding, BOM and line endings while refusing binary or oversized files (read-only). | File | `--lines`; `--head` (>= 1 lines); `--tail` (>= 1 lines); `--encoding`; `--offset`; `--length`; `--base64`; `--keep-eol`; `--only` (`text`, `lines`); `--items-from`; `--if-exists`; `--include-stat`; `--from-dir`; `--name`; `--exclude-dir`; `--exclude-file`; `--exclude-hidden`; `--depth` (>= 0 levels); `--max-file-bytes`; `--compact`; `--max-line-chars` (>= 1); `--include-line`; `--exclude-line`; `--regex`; `--ignore-case` | Read-only | `filedo read-text notes.txt --lines 10-20 --json` |
| `find-text` (also `search-text`, `findtext`, `ftext`) | Search literal text or .NET regex across a folder tree with encoding detection, filters, streaming events, cooperative stop and optional found-files list export (read-only). | Folder, File | `--pattern`; `--context` (0..1000 items); `--before` (0..1000 items); `--after` (0..1000 items); `--regex`; `--ignore-case`; `--multiline`; `--type`; `--name`; `--exclude`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--depth` (>= 0 levels); `--min-size`; `--max-size`; `--newer`; `--older`; `--encoding`; `--max-matches` (>= 0 items); `--compact`; `--max-line-chars` (>= 1); `--exclude-line`; `--max-file-bytes`; `--files-only`; `--count`; `--only-matching`; `--offset` (>= 0 items); `--binary`; `--in-archive`; `--gitignore`; `--include-git`; `--list-out`; `--overwrite`; `--skip-online-only` | Read-only | `filedo find-text D:\Work --pattern "TODO" --name *.go --files-only --json` |
| `speed` | Measure sequential write and read speed on a drive, folder or share. | Drive, Folder, Network share | `size` (1MB..10GB MB) - default 100MB; `max`; `nodel`; `short` | Undoable or safe | `filedo E: speed 100` |
| `fill verify` (also `f v`) | Verify FileDO fill test files on a target. | Drive, Folder, Network share |  | Read-only | `filedo E: fill verify` |
| `checkup` | Check a drive in one run (drive information and health counters, speed, fake-capacity test) and answer with one verdict: Trustworthy, Fake capacity, Worn or failing, or Could not verify. | Drive | `quick\|full` (`quick`, `full`) - default quick; `report <file>` | Undoable or safe | `filedo checkup E:` |
| `test` | Run the fake-capacity detection test on a drive, folder or share. | Drive, Folder, Network share | `count` (1..1000000 files) - default 100; `del` | Undoable or safe | `filedo F: test del` |
| `probe` | Fast raw-sector fake-capacity probe on a local drive (requires administrator). | Drive | `fix` | Permanent, Requires Administrator, Destructive confirmation | `filedo D: probe` |
| `recover` (also `repair`) | Attempt chkdsk and optional quick format recovery on a local drive (requires administrator). | Drive | `format` | Permanent, Requires Administrator, Destructive confirmation | `filedo D: recover` |
| `data validate` | Validate a JSON, JSONL, XML, INI or CSV file and report line-numbered syntax errors or damaged JSONL lines (read-only). | File | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Read-only | `filedo data validate D:\Logs\events.jsonl --json` |
| `data get` | Read a field, array item, XML attribute/text or INI key by path, listing sibling keys when missing (read-only). | File | `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Read-only | `filedo data get D:\App\config.json app.ports[0] --json` |
| `data query` | Query structured rows with filters, column projection, sorting, limit, tail or count, tolerating damaged JSONL lines (read-only). | File | `--path`; `--where`; `--columns`; `--sort`; `--limit` (>= 0 items) - default 100; `--all`; `--tail` (>= 1 items); `--count`; `--format` (`json`, `jsonl`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Read-only | `filedo data query D:\Logs\events.jsonl --where "level = error" --columns ts,msg --tail 20 --json` |

**Tidy and clean**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `compare` (also `cmp`) | Compare two directory trees and optionally delete one side; --strict exits 1 on differences; --json leaves no report file. | File, Folder, Network share | `--strict`; `--by-hash`; `--skip-online-only`; `del` (`source`, `target`, `old`, `new`, `small`, `big`); `side` (`source`, `target`); `--allow-mismatch`; `--no-report`; `--sync-plan`; `--quick`; `--recurse` | Partly undoable, Destructive confirmation | `filedo compare D:\Source E:\Target --strict` |
| `check-duplicates` (also `cd`, `duplicate`) | Find duplicate files and optionally delete or move them. | Folder, Drive, Network share | `action` (`list`, `delete`, `move`, `archive-del`) - default list; `move-dir`; `from list`; `from plan`; `--require-unchanged`; `--skip-online-only`; `old\|new\|abc\|xyz` (`old`, `new`, `abc`, `xyz`) - default old | Partly undoable, Destructive confirmation | `filedo D:\Photos cd` |
| `delete` (also `del`, `rm`) | Move files, folders or patterns to the Windows Recycle Bin and return a numbered undo run. | File, Folder, File mask | `--items-from`; `--empty-only`; `--allow-missing`; `--contents-only` | Undoable or safe, Destructive confirmation | `filedo delete D:\Temp\old.log` |
| `prune` (also `retention`) | Preview and apply age, keep-newest and size-cap retention rules to one folder. | Folder | `--older`; `--keep-newest` (>= 0 items); `--max-files` (>= 0 items); `--max-size`; `--sort` (`mtime`, `name`) - default mtime; `--units`; `--dated-only`; `--exclude`; `--pin`; `--depth` (>= 1 levels); `--apply` | Undoable or safe | `filedo prune D:\Cache --older 14d --keep-newest 10` |
| `mkdir` (also `md`) | Create one or several folders with missing parents; exits 0 when already there, refuses files and protected targets. | Folder | `--items-from` | Undoable or safe | `filedo mkdir .\a\b\c --json` |
| `link` | Make a junction or a symbolic link to a folder or file; undo removes the link only. | Folder, File, Network share | `--symlink`; `--junction` | Undoable or safe | `filedo link .\shortcut D:\Projects --json` |
| `attrib` (also `attr`) | Set or clear read-only, hidden, system and archive attributes on files, folders and masks; undo restores the old attributes. | File, Folder, File mask | `--recurse` | Undoable or safe | `filedo attrib .\docs\*.txt +r --recurse --json` |
| `touch` | Set the modified, created and accessed dates of files and folders to a date or to another file's dates; undo restores them. | File, Folder, File mask | `--date`; `--from`; `--modified`; `--created`; `--accessed`; `--all`; `--recurse`; `--create` | Undoable or safe | `filedo touch .\report.pdf --date "2026-12-17 09:30" --json` |
| `unblock` | Remove the mark Windows puts on downloaded files; content, dates and attributes stay, and undo puts the mark back. | File, Folder, File mask | `--recurse` | Undoable or safe | `filedo unblock .\tools\*.exe --recurse --dry-run --json` |
| `undo` | List recent undoable runs or restore a run by its number without overwriting newer conflicting files. | No target | `list`; `--limit` (>= 1 runs) - default 20; `--all`; `run-id` (>= 1) | Undoable or safe | `filedo undo list` |
| `select` | Filter files under a root folder by pattern, age, size and depth, then run --then action (archive, copy, move, delete, hash, replace-text, read-text, text-info). | Folder, Drive, Network share | `--name`; `--newer`; `--older`; `--min-size` (>= 0B bytes); `--max-size` (>= 1B bytes); `--sort` (`name`, `size`, `mtime`) - default name; `--asc`; `--desc`; `--limit` (>= 1 items); `--depth` (>= 1 levels); `--strict`; `--detail-file`; `--overwrite`; `--then` (`archive`, `copy`, `move`, `delete`, `hash`, `replace-text`, `read-text`, `text-info`) | Partly undoable, Destructive confirmation | `filedo select D:\Logs --older 30d --then delete --dry-run` |
| `clean` (also `cln`, `c`) | Delete FileDO test files (FILL_*.tmp, speedtest_*.txt) verified by name and content. | Drive, Folder, Network share |  | Permanent, Destructive confirmation | `filedo E: clean` |

**Copy and move**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `copy` (also `cp`) | Copy files or folders with automatic strategy selection and safe no-replace writes (add replace to move overwritten versions to the Recycle Bin). A copy of many items names a clash list and a failed-items list (clashList, failedList) to run again with --items-from. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root`; `--into`; `--to` | Undoable or safe | `filedo copy D:\Source E:\Target` |
| `fastcopy` (also `fcopy`, `fc`) | Copy files or folders using the fast multi-threaded strategy. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo fastcopy D:\Source E:\Target` |
| `synccopy` (also `scopy`, `sc`) | Copy files or folders with synchronized I/O. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo synccopy D:\Source E:\Target` |
| `balanced` (also `bcopy`, `bc`) | Copy files or folders with balanced HDD-to-HDD I/O. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo balanced D:\Source E:\Target` |
| `maxcopy` (also `mcopy`, `max`, `turbo`) | Copy files or folders with maximum parallel workers. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo maxcopy D:\Source E:\Target` |
| `smartcopy` (also `smart`, `auto`) | Analyze source and target drives and run the selected copy strategy. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo smartcopy D:\Source E:\Target` |
| `safecopy` (also `safe`, `rescue`, `damaged`) | Copy from failing or damaged media with stalled-file skipping and retry. | File, Folder, Network share | `replace`; `--precount`; `--keep-empty-dirs`; `--exclude-dir`; `--exclude-file`; `--keep-dir`; `--items-from`; `--keep-folder-dates`; `--keep-tree`; `--base-root` | Undoable or safe | `filedo safecopy D:\Source E:\Target` |
| `offload` | Copy or merge a file or folder into a destination, verify SHA-256 read-back, and recycle verified sources. | File, Folder, Network share | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - default auto; `--reclaim`; `--keep-empty-dirs` | Undoable or safe, Destructive confirmation | `filedo offload D:\Inbox E:\Archive --reclaim` |
| `mirror` | Mirror a source folder to a destination with empty-source protection, optional SHA-256 verification and undoable pruning. | Folder, Network share | `to`; `--strategy` (`auto`, `balanced`, `fast`, `sync`, `max`, `safe`, `rescue`) - default auto; `--prune`; `--verify`; `--by-hash`; `--allow-empty-source`; `--keep-empty-dirs` | Partly undoable, Destructive confirmation | `filedo mirror D:\Work E:\Mirror --verify` |
| `split` | Split a large file into numbered parts of a chosen size with a checksum list; the original stays as it is. | File, Folder, Network share | `--size`; `--no-checksum` | Undoable or safe | `filedo split D:\Video\movie.mkv E:\ --size fat32 --json` |
| `combine` | Combine numbered parts into the original file, checked against the checksum list; the parts stay as they are. | File, Folder, Network share |  | Undoable or safe | `filedo combine E:\movie.mkv.001 D:\Video --json` |
| `move` (also `mv`) | Move files or folders with an undo run number; --replace moves overwritten targets to the Recycle Bin. | File, Folder, File mask | `--replace`; `--map-from`; `--create-parents`; `--verify-sha256`; `--items-from`; `--keep-folder-dates`; `--exact` | Undoable or safe, Destructive confirmation | `filedo move D:\Inbox\a.txt D:\Archive` |
| `rehash` (also `re-hash`) | Rewrite eligible files in place with a new SHA-256 and bounded size delta (to compute or verify checksums without modifying files, use hash). | File, Folder |  | Partly undoable | `filedo rehash D:\Photos` |

**Fill and wipe**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `wipe` (also `w`) | Overwrite and remove files or empty folders. A selection uses one typed WIPE confirmation and refuses protected targets. | Folder, File, Network share | `--items-from` | Permanent, Destructive confirmation | `filedo wipe --items-from items.txt --dry-run` |
| `fill` (also `f`) | Fill free space with verifiable FileDO test files. | Drive, Folder, Network share | `size` (1MB..10GB MB) - default 100MB; `del` | Undoable or safe | `filedo E: fill 1000 del` |

**Protect and back up**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `backup` (also `-backup`) | Pack a folder, drive or share into a zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or sealed .fd-sec archive, or verify an existing backup. | Folder, Drive, Network share | `to`; `level` (0..9); `sec`; `root`; `--include-root`; `skip-links`; `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `--exclude-dir`; `--exclude-file`; `--hash` | Undoable or safe | `filedo backup D:\Photos to E:\Backups level 6` |
| `backup verify` | Verifies a saved backup zip or sealed backup on demand without unpacking or changing it. | File, Secure container (.fd-sec) |  | Read-only | `filedo backup verify E:\Backups\Photos.zip` |
| `backup set` | Keeps a named list of folders and files from several places, packs them into one archive and puts them back where they came from. | No target |  | Partly undoable | `filedo backup set create work --add D:\Projects --add C:\Users\me\Documents --exclude-path state` |
| `archive` (also `pack`) | Create a verified zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or .fd-sec archive and optionally delete or wipe sources after proof. | File, Folder, File mask | `to`; `mode`; `mtime`; `level` (0..9); `gen` (1..999 generations); `keep-days` (1..999 days); `keep-monthly`; `stem`; `sec`; `keep-zip`; `verify`; `del`; `wipe`; `skip-links`; `--items-from`; `--hash` | Partly undoable, Destructive confirmation | `filedo archive D:\Logs to E:\Archives\logs.zip verify del` |
| `archive list` | Lists the entries of a zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr or .tar.gz archive with their sizes and checksum; the archive is not changed. | File | `--hash` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - default sha256; `--read-entry`; `--ignore-case`; `--encoding` | Read-only | `filedo archive list E:\Builds\app.apks` |
| `archive extract` | Extracts one entry, a selection or a whole zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr or .tar.gz archive and verifies every entry. | File | `--reject-links`; `--max-ratio` (>= 1); `--ignore-case`; `--entry`; `--out`; `to`; `--entries-from`; `--replace`; `--text`; `--encoding`; `--base64` | Partly undoable | `filedo archive extract E:\Builds\app.apks --entry base.apk --out D:\Work\base.apk` |
| `archive test` | Tests a zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar or .cbr archive: reads every entry and verifies its size and checksum. | File |  | Read-only | `filedo archive test E:\Builds\app.apks` |
| `archive add` | Adds files to an existing zip archive (also .apk, .apks, .aab, .jar, .msix, .appx) in the order given, a folder with everything below it; every other entry keeps its stored bytes. | File, Folder | `--name-in-archive`; `--replace`; `--create`; `--names-from`; `--from`; `--entry`; `--entries-from`; `--stdin` | Permanent | `filedo archive add E:\Builds\app.apks D:\Work\extra.apk D:\Work\notes.txt` |
| `restore` (also `-restore`) | Unpack a backup zip or sealed backup into a fresh folder without overwriting existing files. | File, Secure container (.fd-sec), Folder | `to`; `suffix`; `del`; `into-existing` | Undoable or safe | `filedo restore E:\Backups\Photos.zip to D:\Restored` |
| `secure` | Pack files or folders into individual password-protected .fd-sec containers. | File, Folder, File mask | `to`; `rename`; `suite2`; `del`; `wipe`; `--items-from` | Partly undoable, Destructive confirmation | `filedo secure --items-from items.txt pe:MY_PASS` |
| `unsecure` | Restore the original file or folder from a .fd-sec container. | Secure container (.fd-sec), File mask, Folder | `here`; `to`; `rename`; `start`; `del` | Undoable or safe | `filedo secret.txt.fd-sec unsecure pe:MY_PASS` |
| `reveal` | Open one .fd-sec container in its app inside a swept sandbox (requires --stop-file with --json). | Secure container (.fd-sec) | `-rw` | Undoable or safe | `filedo holiday.fd-sec reveal` |
| `fdsec info` (also `fds info`) | Read authenticated container suite, format version and size metadata. | Secure container (.fd-sec) |  | Read-only | `filedo fdsec info c.fd-sec pe:MY_PASS` |
| `fdsec verify` (also `fds verify`) | Verify every chunk and digest of a .fd-sec container without writing plaintext. | Secure container (.fd-sec) |  | Read-only | `filedo fdsec verify c.fd-sec pe:MY_PASS` |
| `fdsec list` (also `fds list`) | List a container's entries with sizes and dates without writing anything. | Secure container (.fd-sec) |  | Read-only | `filedo fdsec list c.fd-sec pe:MY_PASS` |
| `fdsec extract` (also `fds extract`) | Extract chosen entries into a folder or a temporary folder that is removed afterwards. | Secure container (.fd-sec), Folder | `to`; `--temp`; `--entry`; `--entries-from` | Undoable or safe | `filedo fdsec extract c.fd-sec to D:\out --entry docs/a.txt pe:MY_PASS` |

**Virtual disks**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `eject` | Safely remove a USB drive; when Windows keeps it, name the programs that still use it. | Drive |  | Undoable or safe | `filedo eject E: --retry-locked 30s --json` |
| `vd new` (also `create`) | Create a new .fdd virtual disk container or partition disk. | Virtual disk (.fdd), GPT partition | `size`; `profile` (`plain`, `fast`, `ram`, `vault`) - default plain | Undoable or safe | `filedo vd new` |
| `vd mount` (also `mnt`, `attach`) | Mount a .fdd container or registered disk as a drive letter. | Virtual disk (.fdd) | `as`; `ro`; `norepair` | Undoable or safe, Requires Administrator | `filedo vd mount` |
| `vd run` | Mount a .fdd virtual disk container, run one FileDO command or chain with {root}/{drive} placeholders, save on success and unmount. | Virtual disk (.fdd) | `as`; `ro`; `rw`; `nosave`; `verify`; `--unmount-retry` (>= 0s duration) - default 5s; `norepair` | Partly undoable, Requires Administrator | `filedo vd run` |
| `vd unmount` (also `umount`, `detach`) | Unmount a mounted virtual disk. | Virtual disk (.fdd), Drive | `nosave`; `force` | Undoable or safe, Requires Administrator, Destructive confirmation | `filedo vd unmount` |
| `vd info` (also `i`) | Show header metadata for a .fdd container or partition disk. | Virtual disk (.fdd) |  | Read-only | `filedo vd info` |
| `vd verify` (also `vfy`) | Verify container structure and data integrity. | Virtual disk (.fdd) |  | Read-only | `filedo vd verify` |
| `vd export` (also `extract`, `ext`) | Export a virtual disk's raw volume image. | Virtual disk (.fdd), File | `format` (`raw`, `vhd`) | Undoable or safe | `filedo vd export` |
| `vd save` | Flush and save dirty RAM-profile disk blocks to its container. | Virtual disk (.fdd), Drive |  | Undoable or safe | `filedo vd save` |
| `vd compact` (also `shrink`) | Reclaim unused space inside a .fdd container. | Virtual disk (.fdd) |  | Undoable or safe | `filedo vd compact` |
| `vd grow` (also `resize`) | Increase the logical size of a .fdd container. | Virtual disk (.fdd) | `size` | Undoable or safe | `filedo vd grow` |
| `vd format` | Format the volume inside a virtual disk container. | Virtual disk (.fdd) | `fs` (`ntfs`, `exfat`) - default ntfs; `force`; `label` | Permanent, Requires Administrator, Destructive confirmation | `filedo vd format` |
| `vd chkdsk` | Check or repair the filesystem inside a virtual disk. | Virtual disk (.fdd) | `fix`; `force` | Partly undoable, Requires Administrator | `filedo vd chkdsk` |
| `vd seal` | Seal a virtual disk into an encrypted copy. | Virtual disk (.fdd) | `nopass` | Undoable or safe | `filedo vd seal` |
| `vd clone` | Clone a virtual disk into a new container with a fresh id. | Virtual disk (.fdd) | `nopass` | Undoable or safe | `filedo vd clone` |
| `vd pass` | Change the password or key of a virtual disk. | Virtual disk (.fdd) | `new` | Undoable or safe | `filedo vd pass` |
| `vd destroy` (also `erase`) | Permanently destroy a virtual disk container or partition. | Virtual disk (.fdd), GPT partition | `force`; `wipe` | Permanent, Destructive confirmation | `filedo vd destroy` |
| `vd list` (also `ls`) | List registered virtual disk containers. | No target |  | Read-only | `filedo vd list` |
| `vd status` | Show mounted virtual disks, transport state and shutdown guard status. | No target |  | Read-only | `filedo vd status` |
| `vd add` | Register an existing .fdd container by name. | Virtual disk (.fdd) | `as` | Undoable or safe | `filedo vd add` |
| `vd forget` | Remove a container from the registry without deleting its file. | Virtual disk (.fdd) |  | Undoable or safe | `filedo vd forget` |
| `vd auto` | Enable or disable automatic mount at logon for a registered disk. | Virtual disk (.fdd) | `trigger` (`logon`) | Undoable or safe | `filedo vd auto` |
| `vd share` | Configure sharing of a virtual disk through FMS for Windows. | Virtual disk (.fdd) | `state` (`on`, `off`); `ro`; `as` | Undoable or safe | `filedo vd share` |
| `vd open` | Open a shared virtual disk in FMS for Windows. | Virtual disk (.fdd) |  | Undoable or safe | `filedo vd open` |
| `vd close` | Close a shared virtual disk in FMS for Windows. | Virtual disk (.fdd) | `force` | Undoable or safe | `filedo vd close` |
| `vd autostart` | Toggle shared-disk autostart in FMS for Windows. | Virtual disk (.fdd) | `state` (`on`, `off`) | Undoable or safe | `filedo vd autostart` |
| `vd stop` | Stop idle virtual disk block servers when nothing is mounted. | No target |  | Undoable or safe | `filedo vd stop` |
| `vd autorepair` | Read or set the automatic repair settings of virtual disks. | No target | `status`; `mount` (`on`, `off`) - default on; `sight` (`on`, `off`) - default off | Undoable or safe | `filedo vd autorepair mount off` |
| `vd disks` | List physical disks and free GPT space for partition containers. | No target |  | Read-only | `filedo vd disks` |
| `vd image` | Export a raw image of a partition virtual disk. | Virtual disk (.fdd) |  | Undoable or safe | `filedo vd image` |
| `vd adopt` | Adopt an existing FileDO GPT partition into the registry. | GPT partition | `as` | Undoable or safe, Requires Administrator | `filedo vd adopt` |
| `vd guard` | Turn on, turn off or inspect the shutdown save guard. | No target | `action` (`on`, `off`, `run`, `status`) | Undoable or safe, Requires Administrator | `filedo vd guard` |
| `vd register` | Register the .fdd file association and Explorer verbs. | No target | `-all-users` | Undoable or safe | `filedo vd register` |
| `vd unregister` | Remove the .fdd file association and Explorer verbs. | No target | `-all-users` | Undoable or safe | `filedo vd unregister` |

**Tools and automation**

| Command | What it does | Applies to | Parameters | Safety | Example |
|---|---|---|---|---|---|
| `assistant` | Open an existing folder in an installed AI assistant; with --list, list the installed assistants instead. | Folder | `--use`; `--list` | Undoable or safe | `filedo assistant C:\Work\site --use claude` |
| `lock acquire` | Take a coordination lock file. | File | `--reason`; `--wait`; `--owner-pid` | Undoable or safe | `filedo lock acquire D:\Work\build.lock --reason "nightly build" --wait 5m --json` |
| `lock status` | Show the state and the holder of a lock file. | File |  | Read-only | `filedo lock status D:\Work\build.lock --json` |
| `lock release` | Release a coordination lock file. | File | `--token` | Undoable or safe | `filedo lock release D:\Work\build.lock --token 0123456789abcdef0123456789abcdef` |
| `watch` | Watch a folder for changes. | Folder | `--recursive`; `--include`; `--exclude`; `--debounce` - default 200ms; `--duration`; `--jsonl` | Read-only | `filedo watch D:\Work\out --recursive --duration 10m --jsonl` |
| `tail` | Follow a growing log file. | File | `--contains`; `--pattern`; `--from-start`; `--duration`; `--jsonl` | Read-only | `filedo tail D:\Work\build.log --contains ERROR --duration 5m` |
| `tempdir` | Show where the TEMP folder is. | No target |  | Read-only | `filedo tempdir --json` |
| `tempdir set` | Move the TEMP folder. | Folder |  | Undoable or safe | `filedo tempdir set D:\Temp --dry-run` |
| `tempdir restore` | Restore the TEMP folder. | No target |  | Undoable or safe | `filedo tempdir restore --dry-run` |
| `process stop` | Stop one or more verified local processes (or their descendant trees with --tree) after pinning each handle and checking identity and safety guards. | No target | `--pid` (>= 1 pid); `--name`; `--started`; `--path-under`; `--cmdline-contains`; `--tree`; `--force`; `--wait` - default 3s; `--settle`; `--allow-missing` | Permanent, Destructive confirmation | `filedo process stop --pid 1234 --name worker.exe --dry-run --json` |
| `process watch` | Sample one local process or its tree for a while and give a pass or fail verdict against optional budgets. | No target | `--pid` (>= 1 pid); `--name`; `--tree`; `--interval` - default 1s; `--duration`; `--max-working-set`; `--max-private`; `--max-handles` (>= 1); `--max-growth`; `--samples` | Read-only | `filedo process watch --pid 1234 --duration 30s --max-private 500MB --json` |
| `replace-text` (also `text-replace`, `treplace`) | Replace plain text or .NET regex patterns (--regex) and insert, append or delete lines, preserving encoding, BOM, line endings and trailing newline with count, shrink, empty and binary refusals and atomic all-or-nothing writes. | File, Folder | `--summary`; `--old-file`; `--new-file`; `--pairs`; `--plan`; `--regex`; `--insert-after`; `--insert-before`; `--append`; `--delete-lines`; `--expect`; `--allow-shrink`; `--max-shrink` (1..99 percent); `--allow-empty`; `--encoding`; `--literal-newlines`; `--line-endings` (`auto`, `crlf`, `lf`) | Undoable or safe | `filedo replace-text D:\Work\cfg.ini --old-file old.txt --new-file new.txt --dry-run` |
| `write-text` (also `writetext`, `wtext`) | Write exact text to a single file atomically from --text or --stdin, or add to its end with --append, refusing an existing file unless --replace allows changing it. | File | `--text`; `--stdin`; `--replace`; `--append`; `--at`; `--truncate`; `--encoding`; `--bom`; `--base64`; `--create-parents`; `--if-changed`; `--line-endings` (`auto`, `crlf`, `lf`); `--expect-version`; `--no-flush`; `--fill`; `--set-length`; `--writes-from` | Permanent | `filedo write-text notes.txt --text "Hello UTF-8" --json` |
| `wait` (also `wait-for`, `waitfor`) | Wait until a file, folder, log line, process or device meets a condition, with a mandatory timeout and last-state reporting (read-only). | File, Folder, No target | `--exists`; `--absent`; `--stable` (>= 1ms duration) - default 2s; `--unlocked`; `--contains`; `--from-start`; `--pid` (>= 1 pid); `--any`; `--all`; `--allow-missing`; `--device`; `--timeout` (>= 1ms duration); `--for` (>= 0ms duration); `--poll` (>= 10ms duration) - default 200ms; `--name`; `--port`; `--closed`; `--probe-timeout` (>= 1ms duration) - default 1s; `--while-pid` (>= 1 pid); `--listen-pid` (>= 1 pid); `--url`; `--status`; `--method` (`HEAD`, `GET`) - default HEAD; `--no-follow`; `--request-timeout` (>= 1ms duration) - default 5s; `--message`; `--kind` (`stop`, `pause`, `attention`, `info`); `--agent-id`; `--project`; `--ticket` | Read-only | `filedo wait D:\Build\out.zip --stable 2s --timeout 60s` |
| `run` | Run any program with its output saved to a log, stop it on a time or silence limit, or leave it running in the background and control it by run number. | No target | `--timeout` (>= 1ms duration); `--silence-timeout` (>= 1ms duration); `--log`; `--err-log`; `--max-log-bytes` (>= 1 bytes) - default 50MB; `--tail` (>= 1) - default 20; `--max-errors` (>= 1) - default 20; `--error-pattern`; `--cwd`; `--keep-descendants`; `--echo`; `--detach`; `--lock`; `--lock-wait` (>= 1ms duration); `--lock-reason`; `--sandbox` (`none`, `light`, `strict`, `vm`) - default none; `--sandbox-ro`; `--sandbox-rw`; `--sandbox-net`; `--sandbox-max-memory` (>= 1 bytes); `--sandbox-max-processes` (>= 1); `--sandbox-cpu` (1..100); `--running`; `--limit` (>= 1) | Partly undoable | `filedo run --timeout 10m --silence-timeout 2m -- go test ./...` |
| `probe-port` | Probe up to 64 TCP host:port targets in parallel and report open, refused, timeout or dns-error with timings (read-only). | No target | `--timeout` (>= 1ms duration) - default 3s; `--concurrency` (1..32) - default 16 | Read-only | `filedo probe 127.0.0.1:8080 127.0.0.1:9222 --timeout 2s --json` |
| `ping` | Send ICMPv4 or ICMPv6 echo requests to one host without elevation and report reachable or not reachable with round-trip time (read-only). | No target | `--count` (1..100) - default 1; `--timeout` (1ms..60s duration) - default 3s | Read-only | `filedo ping 127.0.0.1 --count 2 --timeout 2s --json` |
| `fetch check` | Check a web address: status, final URL, redirects, content type and length, response time and TLS certificate expiry (read-only). | No target | `<url>`; `--method` (`HEAD`, `GET`) - default HEAD; `--fingerprint`; `--timeout` - default 15s; `--max-redirects` - default 10; `--no-follow` | Read-only | `filedo fetch check https://example.com --json` |
| `fetch get` | Download one file over HTTP or HTTPS, atomically, with checksum verification and resume. | No target | `<url>`; `<dst>`; `--expect`; `--sha256`; `--sha384`; `--sha512`; `--sha1`; `--md5`; `--crc32`; `--algo` (`sha256`, `sha384`, `sha512`, `sha1`, `md5`, `crc32`) - default sha256; `--header`; `--replace`; `--timeout`; `--max-redirects` - default 10 | Permanent | `filedo fetch get https://example.com/file.zip file.zip --sha256 <hex> --json` |
| `from` (also `batch`, `script`) | Run a .lst batch file of FileDO commands in sequence. | List or plan file | `--reset`; `--stop-on-error` | Partly undoable, Destructive confirmation | `filedo from commands.lst` |
| `chain` | Run inline, stdin or file-defined sequences of FileDO steps with pre-flight checks, placeholders and result gates. | List or plan file, No target | `--step`; `--as`; `--require`; `--stdin`; `--file`; `--detail-file`; `--overwrite`; `--with-data`; `--continue-on-error`; `--stop-on-error`; `--items-from`; `--jsonl`; `--max-step-data` (1B..64MB bytes) | Partly undoable, Destructive confirmation | `filedo chain --step "D:\Src info" --as info` |
| `apply` (also `apply-plan`) | Apply a previously saved --plan-out JSON plan after verifying pre-apply file identity snapshots match disk; each clashing item follows its own decision field (keep, skip, replace to the Recycle Bin, newer, rename). | List or plan file | `del` (`del`, `move`); `move-dir` | Undoable or safe, Destructive confirmation | `filedo apply temp\plan.json --dry-run` |
| `receipt verify` | Validate a --receipt JSON integrity seal and optionally verify recorded output file sizes and SHA-256 digests on disk. | List or plan file | `--check-files` | Read-only | `filedo receipt verify proof.json --check-files` |
| `hist` (also `history`) | Show recent FileDO command history entries. | No target | `count` (>= 1 entries) - default 10 | Read-only | `filedo hist 10` |
| `fdsec register` (also `fds register`) | Register the File DO.. Explorer menu and .fd-sec file type. | No target | `-all-users` | Undoable or safe | `filedo fdsec register` |
| `fdsec unregister` (also `fds unregister`) | Remove FileDO-marked Explorer menu entries and .fd-sec file association. | No target | `-all-users` | Undoable or safe | `filedo fdsec unregister` |
| `query system` | Show the Windows build, native architecture, uptime, logical processor count and physical memory. | No target |  | Read-only | `filedo query system --json` |
| `query cpu` | Sample overall Windows CPU utilization over a short interval. | No target |  | Read-only | `filedo query cpu --json` |
| `query firmware` | Show the motherboard vendor and model, BIOS version and release date, and CPU microcode revision. | No target |  | Read-only | `filedo query firmware --json` |
| `query memory` | Show physical and commit memory, page files, kernel pools and the heaviest programs. | No target | `--limit` (1..500) - default 10; `--group` (`name`, `tree`, `none`) - default name | Read-only | `filedo query memory --group tree --limit 5 --json` |
| `query processes` | List running executables with PID, parent PID/name, path, memory and start time, search command lines, show process trees, or rank top memory/CPU consumers. | No target | `--name`; `--pid` (>= 1 pid); `--details`; `--modules`; `--threads`; `--cmdline`; `--tree`; `--top` (`memory`, `cpu`); `--limit` (1..500); `--sample` - default 1s; `--no-group` | Read-only | `filedo query processes --json` |
| `query ports` | List TCP and UDP ports with addresses, state, PID, program name, path and command line, or return one unused local port. | No target | `--listen`; `--protocol` (`tcp`, `udp`, `all`); `--port` (1..65535); `--pid` (>= 1); `--name`; `--address`; `--free`; `--range`; `--host` - default 127.0.0.1 | Read-only | `filedo query ports --listen --json` |
| `query adapters` | List network adapters with status, type, MAC, MTU, IPv4 and IPv6 addresses, gateways and DNS servers. | No target | `--all`; `--match` | Read-only | `filedo query adapters --json` |
| `query neighbors` | List the operating system's IPv4 and IPv6 neighbor (ARP/ND) table: address, MAC, state and interface, optionally filtered by IP address. | No target | `<ip>` | Read-only | `filedo query neighbors --json` |
| `query dns` | Resolve A, AAAA, CNAME, MX, NS, TXT and PTR records with the time the lookup took. | No target | `<host>`; `--type` (`a`, `aaaa`, `cname`, `mx`, `ns`, `txt`, `ptr`, `all`) - default all; `--timeout` - default 5s | Read-only | `filedo query dns localhost --type a --json` |
| `query drives` | List local drive letters with volume label, filesystem, total/free/available bytes and usage percentage. | No target |  | Read-only | `filedo query drives --json` |
| `query devices` | List present Windows devices with hardware and instance identifiers and problem status, or filter by setup class or by text. | No target | `--class`; `--match` | Read-only | `filedo query devices --json` |
| `query git` | Read repository root, branch, dirty status and recent local Git commits affecting one file, following renames. | File | `--limit` (>= 1 commits) | Read-only | `filedo query git --limit 5 -- README.md` |
| `query vm` | List the Hyper-V guests of this computer with state, uptime, memory, processors, network addresses and disk files, or one guest by exact name. | No target | `--name` | Read-only | `filedo query vm --json` |
| `query past` | Query recorded processes, load or folder changes from the FileDO service; shows gaps first. | No target | `<topic>` (`processes`, `load`, `folders`); `--last` - default 1h; `--from`; `--to`; `--name`; `--text`; `--path`; `--limit` (1..1000) - default 100 | Read-only | `filedo query past processes --last 2h --json` |
| `query path` | Resolve a program name over the search path: every match in order, the one that runs, shadowed copies and broken folders. | No target | `<program>` | Read-only | `filedo query path git --json` |
| `query certificates` | List a certificate store of this user or the computer: subject, issuer, thumbprint and validity; never a private key. | No target | `--store` - default My; `--subject`; `--scope` (`user`, `machine`) - default user | Read-only | `filedo query certificates --store My --subject "CN=" --json` |
| `query env` | List environment variables of this process, the user or the computer; values that look like secrets are masked. | No target | `<name>`; `--match`; `--scope` (`process`, `user`, `machine`) - default process; `--reveal` | Read-only | `filedo query env --match java --json` |
| `query apps` | List installed desktop programs, Store packages and winget, Scoop and Chocolatey entries with version, publisher and scope. | No target | `--match`; `--source` (`desktop`, `store`, `winget`, `scoop`, `chocolatey`); `--all-entries` | Read-only | `filedo query apps --match python --json` |
| `query registry` | Read one registry key: its subkeys and values with their types, or one value; missing and access denied are told apart. | No target | `<key>`; `--value`; `--limit` (1..5000) - default 200; `--reveal`; `--recurse` | Read-only | `filedo query registry HKCU\Environment --json` |
| `query services` | List Windows services with state, startup mode, process id, account and owning executable, or filter them. | No target | `--match`; `--state` (`running`, `stopped`, `paused`, `starting`, `stopping`, `resuming`, `pausing`) | Read-only | `filedo query services --state running --json` |
| `query tasks` | List scheduled tasks of every folder with state, last run time and result, next run time and missed runs, or filter them. | No target | `--match`; `--state` (`ready`, `running`, `queued`, `disabled`, `unknown`) | Read-only | `filedo query tasks --match backup --json` |
| `query events` | Read recent Windows event log entries by log, source, level, event id and time, newest first and never more than the limit. | No target | `--log`; `--source`; `--level`; `--id`; `--last` - default 24h; `--from`; `--to`; `--limit` (1..1000) - default 50 | Read-only | `filedo query events --level error,critical --last 2h --json` |
| `task register` | Register a scheduled task that starts a program daily or at your logon, with a preview. | No target | `name`; `--daily`; `--days`; `--logon`; `--start-in`; `--start-when-available`; `--time-limit` (>= 0s duration); `--priority` (0..10) - default 7; `--description`; `--run-level` (`limited`, `highest`) - default limited; `--run-only-if-idle`; `--idle-duration` (>= 1s duration); `--idle-wait` (>= 0s duration); `--stop-on-idle-end`; `--no-stop-on-idle-end`; `--restart-on-idle`; `--no-restart-on-idle`; `--replace`; `program`; `args` | Undoable or safe | `filedo task register NightlyCheck --daily 03:30 --dry-run -- cmd.exe /c exit 0` |
| `task remove` | Remove one scheduled task, with a preview and undo. | No target | `name` | Undoable or safe | `filedo task remove NightlyCheck --dry-run` |
| `task show` | Show one scheduled task: state, last and next run, registration XML, actions and triggers. | No target | `name` | Read-only | `filedo task show \Microsoft\Windows\Defrag\ScheduledDefrag --json` |
| `power` | Shut down, restart, put to sleep, hibernate or wake a computer, or switch its screen off. | No target | `action` (`status`, `shutdown`, `restart`, `sleep`, `hibernate`, `screen-off`, `screen-on`, `wake`, `cancel`); `--delay` (0s..30d duration); `--wake-after` (30s..30d duration); `--mac`; `--reopen-apps`; `--force`; `--no-wait` | Partly undoable | `filedo power status --json` |
| `vm start` | Start one Hyper-V guest by name and wait for it to run. | No target | `guest`; `--wait` (>= 1ms duration) - default 120s | Undoable or safe | `filedo vm start STAGING` |
| `vm stop` | Shut one Hyper-V guest down through its own shutdown and wait for it to be off. | No target | `guest`; `--wait` (>= 1ms duration) - default 120s | Undoable or safe | `filedo vm stop STAGING` |
| `vm save` | Put one Hyper-V guest to sleep by saving its state. | No target | `guest`; `--wait` (>= 1ms duration) - default 120s | Undoable or safe | `filedo vm save STAGING` |
| `vm restart` | Restart one Hyper-V guest. | No target | `guest`; `--force`; `--wait` (>= 1ms duration) - default 120s | Undoable or safe | `filedo vm restart STAGING` |
| `vm resume` | Wake one paused or saved Hyper-V guest. | No target | `guest`; `--wait` (>= 1ms duration) - default 120s | Undoable or safe | `filedo vm resume STAGING` |
| `can` | Answer whether this copy of FileDO supports a command and its options. | No target |  | Read-only | `filedo can copy --keep-tree` |
| `copies` | List the copies of FileDO, their versions and the one started by default. | No target |  | Read-only | `filedo copies` |
| `mcp` | Start the Model Context Protocol server that lets agent programs call FileDO commands. | No target |  | Partly undoable | `filedo mcp` |
| `engine serve` | Start a resident NDJSON engine session over private stdin and stdout pipes. | No target | `--idle-timeout` (>= 1ms duration) - default 60s | Partly undoable | `filedo engine serve --idle-timeout 60s` |
| `commands` | Print the list of commands this product accepts. | No target | `--developer`; `--compact` | Read-only | `filedo commands` |
| `version` (also `--version`) | Print the product name, its version and the version of its command set. | No target |  | Read-only | `filedo version` |
| `status` | Say whether the FileDO window program is running and ready to take commands. | No target |  | Read-only | `filedo status` |
| `show` (also `ui`, `gui`, `-ui`, ``, ``, `--startup`, `--legacy-builder`) | Bring the main window forward, opening it when the program runs without one. | No target |  | Read-only | `filedo show` |
| `quit` | Close the running window program cleanly; with none running there is nothing to do. A run in progress makes it refuse, unless --stop-jobs stops the runs first. | No target | `--stop-jobs` | Read-only | `filedo quit` |
| `disk-manager show` (also `dm`, `-dm`, `--disks`, `--startup --disks`) | Bring the Disk Manager window forward, opening it (alone, without the main window) when the program has none. | No target |  | Read-only | `filedo disk-manager show` |
| `settings show` | Open the Settings page of the main window, on the screen the person is using. | No target |  | Read-only | `filedo settings show` |
| `tray start` (also `--startup --tray`) | Start the window program hidden, with its tray icon and no window; with a copy already running nothing changes. | No target |  | Read-only | `filedo tray start` |
| `job list` | List the runs in progress in the main window and the Disk Manager, and the operations waiting in the Disk Manager's queue. | No target | `--state` (`running`, `queued`, `done`, `all`) - default all | Read-only | `filedo job list` |
| `job stop` | Ask the runs in progress to stop gracefully, as the Stop button does, empty the Disk Manager's queue and wait until no run of that window is left. | No target | `--id`; `--where` (`all`, `shell`, `manager`) - default all | Read-only | `filedo job stop` |
| `job run` | Hand one FileDO command to the job host of the tray program and answer at once with its run id. | No target | `--place` (`now`, `line`, `queue`) - default now; `--queue`; `--origin` (`owner`, `schedule`, `agent`, `script`) - default script | Undoable or safe | `filedo job run --place line -- copy C:\Photos E:\Backup\Photos` |
| `job start` | Start a waiting job of the job host now, past its line or queue. | No target | `--id` | Undoable or safe | `(filedo job start --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.outcome` |
| `job continue` | Run a stopped job again as a new run, continuing where the command can. | No target | `--id` | Undoable or safe | `(filedo job continue --id j20261217120000-1a2b3c4d --json \| ConvertFrom-Json).data.runId` |
| `job move` | Move a waiting job into a named queue. | No target | `--id`; `--queue` | Undoable or safe | `filedo job move --id j20261217120000-1a2b3c4d --queue NAS` |
| `job hold` | Hold a named queue so it starts no job, or release it with --off. | No target | `--queue`; `--off` | Undoable or safe | `filedo job hold --queue NAS` |
| `exchange status` | Report FileDO Commander's exchange account state, configured server and active functions offline. | No target | `--result` | Read-only | `filedo exchange status` |
| `exchange sign-in` | Sign FileDO Commander in to an exchange account, or register a new one, without opening a window. | No target | `--server`; `--connection-file`; `--login`; `--secret-file`; `--code`; `--invitation-word-file`; `--fingerprint`; `--device-name`; `--replace`; `--result` | Undoable or safe | `filedo exchange sign-in --server exchange.example.org:443 --login anna --secret-file C:\temp\pass.txt` |
| `exchange sign-out` | Unpublish folders, clear grants and sign FileDO Commander out of its exchange account. | No target | `--yes`; `--result` | Undoable or safe | `filedo exchange sign-out --yes` |
| `exchange link` | Link this computer and another device through a one-time link file. | No target | `--out`; `--overwrite`; `--from`; `--device-name`; `--result` | Undoable or safe | `filedo exchange link --out device-link.fmslink` |
| `exchange devices` | List the devices of the exchange account and which of them are linked to this computer. | No target | `--result` | Read-only | `filedo exchange devices` |
| `exchange device-remove` | Remove one device from the linked devices of your account. | No target | `--device`; `--yes`; `--result` | Undoable or safe | `filedo exchange device-remove --device <id> --yes` |
| `exchange mode` | Switch this PC's local target access mode between personal and strict. | No target | `personal\|strict` (`personal`, `strict`); `--yes`; `--result` | Undoable or safe | `filedo exchange mode strict --yes` |
| `antivirus status` | Say whether FileDO's own files are in the Microsoft Defender exclusions. | No target |  | Read-only | `filedo antivirus status` |
| `antivirus add` | Add FileDO's own files and processes to the Microsoft Defender exclusions. | No target | `--yes` | Undoable or safe, Requires Administrator | `filedo antivirus add --yes` |
| `antivirus remove` | Remove FileDO's own files and processes from the Microsoft Defender exclusions. | No target |  | Undoable or safe, Requires Administrator | `filedo antivirus remove` |
| `open` (also `{path}`, `--mount {path}`, `--mount-ro {path}`, `--unmount {path}`, `--info {path}`, `--verify {path}`, `--compact {path}`, `--password {path}`, `--seal {path}`, `--export {path}`) | Open a .fdd disk container or .fd-sec secure container in its own FileDO window, or open an already-mounted virtual disk drive in Explorer. | Virtual disk (.fdd), Secure container (.fd-sec), File | `--path`; `--mode` (`mount`, `mount-ro`, `unmount`, `info`, `verify`, `compact`, `password`, `seal`, `export`) - default mount | Read-only | `filedo_win.exe open --path C:\a\secret.fd-sec` |
| `data append` | Validate and append compact JSON lines to a JSONL journal under an exclusive Windows file lock, preserving encoding and line endings. | File | `--record`; `--stdin`; `--record-file`; `--lines`; `--format` (`jsonl`); `--encoding` | Permanent | `filedo data append D:\Logs\events.jsonl --record "{\"event\":\"ok\"}" --json` |
| `data patch` | Apply targeted field updates or deletions to a JSON, XML, INI or CSV file atomically, with --dry-run diff preview and undo journal restore. | File | `--set`; `--delete`; `--ops`; `--string`; `--create`; `--no-undo`; `--format` (`json`, `xml`, `ini`, `csv`); `--encoding`; `--delimiter`; `--no-header` | Undoable or safe | `filedo data patch D:\Config\app.json --set server.port=8443 --dry-run --json` |
| `android log` | Read Android logcat over adb with a time limit, app, tag and level filters, and a line cap, or wait until text appears. Never clears logcat unless --clear is passed. | No target | `--app`; `--tag`; `--level` (`V`, `D`, `I`, `W`, `E`, `F`, `verbose`, `debug`, `info`, `warn`, `error`, `fatal`); `--limit` (1..5000); `--timeout` - default 5s; `--contains`; `--from-start`; `--all`; `--clear` | Partly undoable | `filedo android log --host adb --app com.example.app --level W --limit 100 --json` |
| `android packages` | List installed Android packages with versionName and versionCode over adb, or install a local .apk as an update that keeps app data. Never uninstalls or clears data. | No target | `--name`; `--third-party`; `--system`; `--limit` (>= 1); `--install` | Partly undoable | `filedo android packages --host adb --third-party --json` |
| `agents list` | List agents across all configured projects. | No target | `--project`; `--state` (`alive`, `silent`) | Read-only | `filedo agents list --json` |
| `agents send` | Send a targeted agent coordination message. | No target | `--kind` (`stop`, `pause`, `attention`, `info`); `--to-agent`; `--to-project`; `--to-ticket`; `--text`; `--ticket`; `--path`; `--ttl-minutes` (>= 1); `--expires-at`; `--msg-id`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Undoable or safe | `filedo agents send --kind attention --to-agent agent-2 --text "Check shared config" --json` |
| `agents read` | Read targeted agent coordination messages. | No target | `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket`; `--kind`; `--target-type` (`agent`, `project`, `ticket`); `--target-value`; `--include-confirmed`; `--include-others`; `--include-expired`; `--sent-by-me`; `--no-delivery-ack` | Undoable or safe | `filedo agents read --agent-id agent-2 --project app --json` |
| `agents confirm` | Confirm a coordination message. | No target | `--msg-id`; `--note`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Undoable or safe | `filedo agents confirm msg-20261229-070000-abcdef123456 --agent-id agent-2 --json` |
| `agents ask` | Ask a question in a bounded agent Q&A exchange. | No target | `--to-agent`; `--exchange`; `--ticket`; `--text`; `--max-rounds` (>= 1); `--agent-id`; `--agent-name`; `--program`; `--project`; `--sender-ticket` | Undoable or safe | `filedo agents ask --to-agent agent-2 --ticket T-42 --text "Which edge case applies?" --json` |
| `agents answer` | Answer a question in an open agent Q&A exchange. | No target | `--exchange`; `--text`; `--agent-id`; `--agent-name`; `--program`; `--project`; `--ticket` | Undoable or safe | `filedo agents answer --exchange qa-20261229-070000-abcdef123456 --text "Handle empty input first." --agent-id agent-2 --json` |
| `agents exchanges` | List agent Q&A exchanges. | No target | `--id`; `--ticket`; `--status` (`open`, `closed`); `--project` | Read-only | `filedo agents exchanges --ticket T-42 --status open --json` |
| `session start` | Start a managed session from a named profile. | No target | `--profile`; `--cwd`; `--prompt`; `--title`; `--model`; `--env`; `--slot`; `--wait` (>= 0); `--sender`; `--agent-id`; `--project`; `--ticket` | Undoable or safe | `filedo session start --profile worker --cwd C:\work --prompt "Run checks" --json` |
| `session list` | List managed sessions. | No target | `--all` | Read-only | `filedo session list --json` |
| `session status` | Inspect status of one managed session. | No target | `<id>` | Read-only | `filedo session status sess-0123456789abcdef --json` |
| `session output` | Read session output from a byte offset. | No target | `<id>`; `--offset` (>= 0 bytes) - default 0; `--max-bytes` (>= 1 bytes); `--follow` (>= 0) | Read-only | `filedo session output sess-0123456789abcdef --offset 0 --max-bytes 65536 --json` |
| `session message` | Send a message to a running session. | No target | `<id>`; `--text`; `--sender` | Partly undoable | `filedo session message sess-0123456789abcdef --text "Status update?" --json` |
| `session interrupt` | Interrupt a session turn. | No target | `<id>` | Undoable or safe | `filedo session interrupt sess-0123456789abcdef --json` |
| `session stop` | Stop a managed session. | No target | `<id>`; `--grace` (>= 0) | Partly undoable | `filedo session stop sess-0123456789abcdef --grace 2s --json` |
| `session resources` | Show live host resources, session slots, and devices. | No target |  | Read-only | `filedo session resources --json` |
| `gateway status` | Show the state of the shared MCP engine. | No target |  | Read-only | `filedo gateway status --json` |
| `gateway stop` | Stop the shared MCP engine. | No target | `--force` | Partly undoable | `filedo gateway stop --json` |
| `gateway enable` | Enable the shared MCP gateway. | No target |  | Undoable or safe | `filedo gateway enable --json` |
| `gateway disable` | Disable the shared MCP gateway. | No target |  | Undoable or safe | `filedo gateway disable --json` |
| `devices` (also `devices list`) | Show configured computers, Android devices, live reachability, and current lease holder. | No target | `--fresh`; `--kind` (`windows`, `android`); `--name`; `--timeout` (1ms..60s duration) | Read-only | `filedo devices --json` |
| `devices claim` | Claim device lease(s) exclusively for this session and holder. | No target | `<target>`; `--any`; `--reason`; `--holder`; `--session`; `--project`; `--owner-pid` (>= -1) - default 0; `--transcript` | Undoable or safe | `filedo devices claim node:box-a --reason "smoke test" --json` |
| `devices release` | Release one or more device leases after verifying ownership. | No target | `<target>`; `--all`; `--holder`; `--session`; `--owner-session` | Undoable or safe | `filedo devices release node:box-a --json` |
| `devices renew` | Renew heartbeat timestamps on one or more owned device leases. | No target | `<target>`; `--all`; `--holder`; `--session` | Undoable or safe | `filedo devices renew node:box-a --json` |
| `devices sweep` | Clean up expired or dead-owner lease files in the configured lease store. | No target |  | Undoable or safe | `filedo devices sweep --json` |
| `priv status` | Show effective privileged operation switches for this account. | No target |  | Read-only | `filedo priv status --json` |
| `priv service` | Perform typed, audited Windows service actions through the background service. | No target |  | Partly undoable | `filedo priv service restart MyTestSvc --json` |
| `priv env` | Manage typed, reversible machine environment variables through the background service. | No target | `--expand` | Undoable or safe | `filedo priv env set APP_MODE staging --json` |
| `priv firewall` | Manage ownership-tagged Windows Firewall rules through the background service. | No target | `--direction` (`in`, `out`) - default in; `--action` (`allow`, `block`) - default allow; `--protocol` (`tcp`, `udp`, `any`) - default tcp; `--local-ports`; `--remote-ports`; `--program`; `--profile` (`domain`, `private`, `public`, `any`) - default any | Undoable or safe | `filedo priv firewall list --json` |
| `priv hosts` | Edit a managed, reversible hosts-file block through the background service. | No target | `--entry` | Undoable or safe | `filedo priv hosts set dev-local --entry 127.0.0.1=app.local --json` |
| `priv installer` | Execute a local installer silently after mandatory SHA-256 verification. | No target | `--sha256`; `--timeout`; `--arg` | Partly undoable | `filedo priv installer run C:\Temp\setup.msi --sha256 <64-hex> --json` |
| `priv run` | Execute an approved executable under the separate elevated-run switch. | No target | `--cwd`; `--sha256`; `--timeout`; `--arg` | Partly undoable | `filedo priv run C:\Tools\approved.exe --json -- --version` |
| `priv rollback` | List or restore reversal snapshots created by privileged service operations. | No target |  | Undoable or safe | `filedo priv rollback list --json` |
| `shell open` | Open a file, folder, or URL via Windows ShellExecuteExW without blocking. | No target | `target`; `--verb`; `--params`; `--working-dir`; `--show` (`normal`, `minimized`, `maximized`, `hidden`) - default normal | Partly undoable | `filedo shell open https://example.com --dry-run --json` |
| `shell reveal` | Reveal a file or folder in FileDO Commander (default when installed) or Windows File Explorer. | No target | `path`; `--app` (`auto`, `commander`, `explorer`) - default auto | Read-only | `filedo shell reveal C:\work\note.txt --app explorer --dry-run --json` |
| `shell shortcut read` | Read target, arguments, working folder, description, icon, and window style from a .lnk file. | No target | `path` | Read-only | `filedo shell shortcut read C:\work\app.lnk --json` |
| `shell shortcut create` | Create a .lnk shortcut file with target, arguments, working folder, icon, and window style. | No target | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0) - default 0; `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) - default normal; `--overwrite` | Undoable or safe | `filedo shell shortcut create C:\work\app.lnk --target C:\Windows\notepad.exe --dry-run --json` |
| `shell shortcut update` | Partially update target, arguments, working folder, description, icon, or window style of a .lnk file. | No target | `path`; `--target`; `--args`; `--working-dir`; `--description`; `--icon`; `--icon-index` (>= 0); `--window-style` (`normal`, `minimized`, `maximized`, `hidden`) | Undoable or safe | `filedo shell shortcut update C:\work\app.lnk --description Notes --dry-run --json` |
| `shell recycle list` | List Recycle Bin items with original path, size, deletion time, and ID. | No target | `--drive`; `--match`; `--limit` (>= 0) - default 0 | Read-only | `filedo shell recycle list --limit 10 --json` |
| `shell recycle restore` | Selectively restore one Recycle Bin item by ID or original path. | No target | `--id`; `--original-path`; `--target-dir`; `--drive` | Undoable or safe | `filedo shell recycle restore --id C:ABC123 --dry-run --json` |
| `shell recycle empty` | Permanently empty the Recycle Bin; requires --confirm EMPTY. | No target | `--drive`; `--confirm`; `--force`; `--yes` | Permanent, Destructive confirmation | `filedo shell recycle empty --dry-run --json` |
| `shell handler` | Read-only lookup of the Windows app associated with an extension, path, or URI scheme. | No target | `target`; `--verb` - default open | Read-only | `filedo shell handler .txt --json` |
| `shell drive list` | List current and saved Windows network drive mappings. | No target |  | Read-only | `filedo shell drive list --json` |
| `shell drive connect` | Connect a UNC share to a drive letter using --password-env or interactive --prompt. | No target | `remote`; `--drive`; `--username`; `--password-env`; `--persistent`; `--prompt` | Undoable or safe | `filedo shell drive connect \\server\share --drive Z: --password-env SHARE_PW --dry-run --json` |
| `shell drive disconnect` | Remove a mapped drive letter or every mapping for a UNC share. | No target | `target`; `--update-profile`; `--force` | Undoable or safe | `filedo shell drive disconnect Z: --dry-run --json` |
| `shell clipboard read` | Read local clipboard text or CF_HDROP file list with size limits and secret detection. | No target | `--format` (`auto`, `text`, `files`) - default auto; `--secret-mode` (`warn`, `refuse`, `mask`) - default warn | Read-only | `filedo shell clipboard read --format auto --json` |
| `shell clipboard write` | Write text or CF_HDROP file list with size cap, secret check, and optional privacy flags. | No target | `--text`; `--file`; `--format` (`auto`, `text`, `files`) - default auto; `--secret-mode` (`warn`, `refuse`) - default warn; `--private` | Undoable or safe | `filedo shell clipboard write --text hello --dry-run --json` |
| `shell clipboard clear` | Empty the local Windows clipboard with bounded retry. | No target |  | Permanent | `filedo shell clipboard clear --dry-run --json` |

<!-- END GENERATED: command-reference -->

#### Fill Command Shortcuts
| Command | Equivalent | Purpose |
|---------|------------|---------|
| `filedo D: fill` | `filedo D: fill 100` | Fill with 100MB default |
| `filedo D: f` | `filedo D: fill 100` | Short form |
| `filedo D: f del` | `filedo D: fill 100 del` | With auto-delete |
| `filedo D: f d` | `filedo D: fill 100 delete` | Short auto-delete |

#### Copy & Wipe Shortcuts
| Command | Equivalent | Purpose |
|---------|------------|---------|
| `filedo copy A B` | `filedo folder A copy B` | Generic copy command |
| `filedo A cp B` | `filedo A copy B` | Short copy form |
| `filedo A w` | `filedo A wipe` | Short wipe form |



### Modifiers
| Flag | Purpose | Example |
|------|---------|---------|
| `del` | Auto-delete after operation | `filedo E: test del` |
| `nodel` | Keep test files | `filedo C: speed 100 nodel` |
| `short` | Brief output only | `filedo D: speed 100 short` |
| `max` | Maximum size (10GB) | `filedo C: speed max` |
| `old` | Keep newest as original (for cd) | `filedo D:\Photos cd old del` |
| `new` | Keep oldest as original (for cd) | `filedo E:\Photos cd new move F:\Dups` |
| `abc` | Keep alphabetically last (for cd) | `filedo C: cd abc` |
| `xyz` | Keep alphabetically first (for cd) | `filedo C: cd xyz list dups.lst` |
| `-y`, `--yes` | Skip confirmation prompts on `cd`, `delete`, `move`, `compare del`, `clean`, and `wipe` (for `wipe`, dangerous targets still demand interactive console confirmation) | `filedo D:\Photos cd old del -y` |
| `--json` | Emit one machine-readable JSON answer line on any operation (no banner; no `compare` report file; refuses prompts naming the required flag) | `filedo copy D:\Src E:\Dst --json` |
| `replace`, `--replace` | Allow `copy` (and its variants) or `move` to replace differing files by moving displaced versions to the Recycle Bin with an undo run number | `filedo copy D:\Src E:\Dst replace` |
| `--permanent`, `--no-undo` | Allow `delete`, `move`, `copy .. replace` (or `replace-text` with `--no-undo`) to proceed permanently when the Recycle Bin cannot take the run | `filedo delete \\nas\share\old.tmp --yes --permanent` |
| `--turbo`, `--fastest` | Maximize workers, memory and buffers for fastest throughput (incompatible with `--background`) | `filedo copy D:\Src E:\Dst --turbo` |
| `--background`, `--bg` | Lower CPU, I/O and memory priority so the PC stays responsive (incompatible with `--turbo`) | `filedo copy D:\Src E:\Dst --background` |
| `--verified`, `--verify-write` | Flush written bytes and read back past OS cache (`FILE_FLAG_NO_BUFFERING`) to check SHA-256 (separate from `hash --verify`) | `filedo copy D:\Src E:\Dst --verified` |

---

## Commands for Scripts and Agents

Use `filedo query help` to see the local Windows and Git queries. `filedo query system --json` reports the Windows build, uptime, logical processors and available physical memory. The other queries show CPU load, running processes, local drive space, present devices and a file's recent commits. Git history uses Git for Windows and follows renames in the local checkout. Use `filedo <file> info` for file facts and `filedo sizes <folder>` for directory totals.

Every console operation (`list`, `sizes`, `hash`, `delete`, `move`, `undo`, `copy .. replace`, `replace-text`, `text-info`, `wait`, plus `copy`, `compare`, `check`, `backup`, `restore`, `wipe`, `fdsec` and `vd`) also accepts `--json` for one unified machine-readable answer line, and `filedo commands --json` discovers both the forwarded window commands and every console family operation.

A script, a scheduled task, a shortcut or a development tool can ask the **already running** FileDO window program to do something with `filedo <command>`. The copy that is already running does the work and the command ends with its answer as an exit code - no second copy opens. [`docs/CLI.md`](docs/CLI.md) is the full list, generated from the manifest that `filedo commands --json` prints.

| Command | What it does | With no window program running |
|---------|--------------|--------------------------------|
| `filedo commands [--json]` | List every command; `--json` prints the manifest itself | Works anyway |
| `filedo version [--json]` | Product name, version, version of the command set | Works anyway |
| `filedo status [--json]` | Is the window program running and ready: version, process id, open windows, runs in progress | Exit 11 |
| `filedo show` | Bring the main window forward | Starts FileDO |
| `filedo quit [--stop-jobs]` | Close the running FileDO; a run in progress makes it refuse (exit 11) unless `--stop-jobs` stops the runs first | Nothing to do, exit 0 |
| `filedo disk-manager show` | Bring the Disk Manager forward | Starts FileDO with only the Disk Manager |
| `filedo settings show` | Open the Settings page | Starts FileDO |
| `filedo tray start` | Start FileDO hidden, with its tray icon | Starts it |
| `filedo job list [--json]` | Runs in progress and queued operations; no file names | Works anyway (read from the run records) |
| `filedo job stop [--where all\|shell\|manager]` | Stop the runs gracefully, as the Stop button does, and wait | Nothing to stop, exit 0 |
| `filedo job run [--place now\|line\|queue] -- <command>` | Hand one FileDO command to the job host of the tray program and answer at once with its run id | Starts FileDO |
| `filedo job start --id <runId>` | Start a waiting job now, past its line or queue | Exit 11 |
| `filedo job continue --id <runId>` | Run a stopped job again as a new run | Exit 11 |
| `filedo job move --id <runId> --queue <name>` | Move a waiting job into a named queue | Exit 11 |
| `filedo job hold --queue <name> [--off]` | Hold a named queue so it starts no job, or release it with `--off` | Exit 11 |

Exit codes (unified across all commands): 0 done, 1 the command ran and the operation failed, 2 not proven (unclassified, timeout or panic), 10 usage error or declined confirmation, 11 not running, missing target or busy, 12 permission or console confirmation required (risk class off, elevated target window, or dangerous target in --json), 13 not enough space, 14 hardware I/O or destination-name failure, 15 network failure, 16 stopped, 20 wrong credential/tamper, 21 damaged container, 22 unsupported, 23 transport unavailable, 24 container busy. Add `--json` to any operation for one unified JSON line (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`); text runs end with `Result: <command> | <Verdict> (exit <N>[, reason: <r>])`.

Every command in the table above is *safe* - it changes only FileDO’s own windows and runs and reads none of your files - except the five job commands (`job run`, `job start`, `job continue`, `job move` and `job hold`), which hand work to the job host and are in the class *leaves the machine*. A command of any other class is refused with exit 12 until you turn on **Let other programs ask FileDO to work with my files, screen, clipboard or the network** in Settings; it is off until you turn it on and no command can change it. The commands travel over a local pipe that only your own Windows account, in your own session, can reach - never the network.

The six switches the build scripts call - `filedo_win.exe selftest run`, `help-pages build --out <folder>`, `screens capture --out <folder>`, `menu-icons write --out <folder>`, `ui-drive run --out <folder>` and `ui-showcase capture --out <folder>` - are commands too and run in their own process.

Development tools and agents can read `docs/CLI.md` and run `filedo commands --json` to see what FileDO can be asked to do; `filedo status`, `filedo job list` and `filedo vd status json` give the product’s state without a screenshot. Guide: [commands for scripts and agents](https://serzhyale.github.io/FileDO/guides/commands.html).

`filedo run --sandbox light|strict|vm -- <program>` runs an untrusted program isolated, with the folders you grant (`--sandbox-ro`, `--sandbox-rw`); `vm` needs Windows Sandbox.

### FileDO as an MCP Server for Agents

`filedo mcp` runs FileDO as a Model Context Protocol (MCP) server, so an agent program can do file and system steps through FileDO. It talks JSON-RPC over stdin and stdout and runs on Windows only, with protocol versions 2026-07-28, 2025-11-25 and 2025-06-18. The client has to find `filedo`: the Microsoft Store package, the MSI and winget put it on `PATH`; with the ZIP, give the full path to `filedo.exe`.

Connect it to Claude Code or Codex with one command:

```
claude mcp add --scope user filedo -- filedo mcp
codex mcp add filedo -- filedo mcp
```

Other clients take the same command in their JSON settings:

```json
{ "mcpServers": { "filedo": { "command": "filedo", "args": ["mcp"] } } }
```

With many agents at once, `filedo gateway enable` lets their servers share one background engine and use about half the memory; it is off by default.

The agent gets functions for:

- listings and folder sizes, checksums and comparing;
- searching and reading text, also inside zip archives, and editing or writing text files;
- copy, move and delete (single or in batches), undo, and waiting for a file, a process or a port;
- file facts, running processes and the computer's history recorded by the FileDOServ service;
- Android logs and packages, power actions, devices and leases;
- background runs, managed sessions and messages between agents;
- system queries, network checks, process control, data files, file tools, archives, scheduled tasks and virtual machines;
- opening files and links, shortcuts, the Recycle Bin, mapped drives and the clipboard (`desktop`, on by default);
- once an administrator switches them on: external programs, multi-step chains and a few administrator tasks through the FileDO Service (`privileged`).

Answers are JSON. With `host`, the functions that support it run on a configured Windows computer over SSH or on an Android device over adb.

Before you connect it:

- **Delete and move through MCP are permanent** - nothing goes to the Recycle Bin. The same is true for files that `copy` or `copy_batch` overwrite with `replace`, and for text changed by `replace_text` or `write_text`. `undo` reverts command-line runs that used the Recycle Bin; commands run inside an agent session do not use it unless `FILEDO_NO_RECYCLE=0` is set.
- **The clipboard is open to the agent without any setting:** `desktop` can read, write and clear it. Emptying the Recycle Bin needs only the confirmation word that the agent passes itself.
- `delete`, `move` and `move_batch` require `yes`, and the agent passes it itself: FileDO does not ask a person. The permission prompts of your agent program are where a human approves.
- Running external programs is off until an administrator turns it on; registering a scheduled task follows the same rule.
- Power actions and virtual machine changes need the Settings switch **Let other programs ask FileDO to work with my files, screen, clipboard or the network**, which is off by default.

---

## Other Computers and Android Devices

Add a computer to `%LOCALAPPDATA%\FileDO\state\cli-settings.json` (`hosts`: `name`, `ssh`, optional `readOnly` folders) and use `--host <name>` to read, search, write, copy, move, delete and undo there. `--from-host` and `--to-host` copy, move and compare between computers; a copied file is checked by SHA-256. The other computer needs FileDO and an SSH sign-in by key; FileDO stores no password and opens no port. Folders listed as `readOnly` are never changed remotely.

An Android device is `--host adb:<serial>` with your own `adb`: files, processes, device facts, `android log`, `android packages` and in-place APK updates - never uninstall or clear data.

---

## FileDO Commander

FileDO Commander is a two-panel file manager that comes with FileDO, in the style of Norton Commander and Total Commander: you pick files and folders in two panels, and FileDO copies, moves and deletes them, with undo (`Shift+Delete` removes permanently). It takes over Total Commander settings after a preview and changes nothing in Total Commander.

![The FileDO Commander window with two file panels](msix/screenshots/commander-en-us.png)

**Keys:** `F5` copy, `F6` move, `F7` new folder, `F8` delete, `Ctrl+Shift+P` command list, `F1` help - in the Total Commander or the Norton Commander scheme.

**Folder history and pins:** the button on a panel's path line (or `Alt+Down`) lists recent folders, and *All history..* searches the folders of both panels. A folder pinned from the `Ctrl+D` menu, a tab's menu or the history window stays as a button under the tabs.

**Jobs:** copy and move dialogs (`F5`/`F6`) offer *Start*, *Background* (one writer per disk or share) and *Queue* (`F2`, named queues); a jobs strip under the panels tracks each job with stop, continue later and undo by run number (`Ctrl+Z`), and FileDO in the tray keeps running and waiting jobs on disk after Commander closes. A copy or move started with *Start* that runs longer than a second opens a progress window with a total bar and, for most copies, one row per file; you can switch it off in the window or in Settings, *Jobs and queues*.

**View and find:** `F3` views files (also gigabyte logs), `Ctrl+Q` previews beside the panels, `Ctrl+Shift+F1` shows thumbnails, `Alt+F7` searches names and text, a working list and branch view (`Ctrl+B`) gather files from many folders - see [view and find](https://serzhyale.github.io/FileDO/commander/view-and-search.html).

**Setup:** in the setup program and the MSI, *FileDO Commander* is an item that is selected by default and can be left out. It has its own folder, a Start menu entry and the `filedo_commander` command; a desktop icon and *Open in FileDO Commander* in the folder menu are items under it. The ZIP, winget and Microsoft Store packages carry it too.

**Sorting, sync and multi-rename:** `Ctrl+Shift+D`, then a digit moves the selected files to one of the ten destinations set in FastMediaSorter (`Shift` + digit copies, nothing is replaced); `Ctrl+M` batch-renames with live preview, six presets and optional CyrFlip layout fix, **Compare folders** checks content by default and synchronizes both ways to the Recycle Bin, and **Find duplicates** reviews grouped copies in the background with one undo - see [sort, sync and rename](https://serzhyale.github.io/FileDO/commander/sort-and-rename.html).

**Archives, containers, phone and network:** open archives as folders (zip by FileDO, and 7z, rar, tar, gz and iso via 7-Zip, or 7z and rar in FastMediaSorter for Windows without 7-Zip), browse password-protected `.fd-sec` secret containers and `.fdd` virtual disks, reach network places and a cabled Android phone, and work with all your devices through the exchange server and Google Drive - see [archives, containers, phone and network](https://serzhyale.github.io/FileDO/commander/archives-phone-network.html). Link your own PCs with a QR code, a link file or a 6-digit code; each gets a button on the drive bar. A linked PC in **Personal** mode opens its drives to your other linked devices, to read and write, and runs their commands without asking; **Strict** mode brings the prompts back.

**Add-ons:** you can write your own - a new place, new columns, a viewer or an action, as a separate program in any language that only you install: see [write an add-on](https://serzhyale.github.io/FileDO/commander/add-ons.html).

**More:** [FileDO Commander on the product site](https://serzhyale.github.io/FileDO/commander/) - first steps, keys, jobs, settings, [add your own functions](https://serzhyale.github.io/FileDO/commander/own-functions.html), and [your programs light up](https://serzhyale.github.io/FileDO/commander/your-programs.html).

---

## GUI Application

Guide: [Work through a window](https://serzhyale.github.io/FileDO/guides/gui-command-builder.html).

**FileDO GUI** (`filedo_win.exe`) - a WPF window written in VB.NET: a rail of jobs on the left and one numbered page per job - what to work on, which parameters, then check and run - plus a **Command** page, the expert builder that can assemble **any** FileDO command and run it, and an **About operations** page that explains every operation in plain words. What the window holds:

- **5-language UI** (EN / RU / UA / DE / FR, remembered) with an **inline help panel**: what the selected operation and flags do, the expected result, and an example for the target
- **Target selection** (device / folder / network / file); for **device** the path becomes a **drive-letter picker**, and choosing the system drive explains the `%TEMP%\FileDO_Operations` redirect
- **Every operation** on the Command page, in one dropdown: info, speed, test, fill, clean, cd (duplicates), the full copy family (copy / fastcopy / synccopy / balanced / maxcopy / smartcopy / safecopy), wipe, compare, check, probe, recover, from, hist; **Browse commands..** beside the dropdown opens a dialog that lists every operation in six groups - Check, Tidy, Copying, Erase, Protect, Tools and Explorer - with a one-line description of each; **Use this command**, or a double-click, sets the dropdown, and **Full descriptions** opens the About operations page on that operation
- **The window remembers what you used** between sessions: the folders you pick and run on (the target, and the place for the result, which has a folder picker of its own beside its box), the commands you ran - **Recent..** on the Command page lists the last 12 and puts one back on the command line - and the operation, target and destination the Command page was left on; **Forget recent commands and folders** in that menu empties it all. A run kept out of history with `nohist`, a line that carries a password, and every run while run history is off in Settings are never remembered, and flags never are
- **An About operations page** in the rail, beside Command: every operation with its name and a one-line description; a click on the name opens the full text in plain words - what it does, when to use it and what it changes - with an example command line, and the search box on top (Ctrl+F) narrows the list by name or by any word of the descriptions; an operation that deletes, overwrites, formats or needs Administrator says so, and **Use this command** opens the Command page with that operation chosen
- **Source + destination** fields for copy and compare
- **Context-aware flags** (max, del, nodel, short, hist, `--force` for wipe) and duplicate/compare delete rules
- **A page per job** in the default window - capacity, speed, info, damaged-files check, raw probe, recover, duplicates, compare, clean, copy, fill, wipe, the three secret-file jobs and the backup pair (back up, restore) - each carrying every option the CLI takes for it, including all twenty-nine `check` flags
- **Live command preview** in an editable box on the Command page - tweak by hand for anything the builder doesn't cover
- **Browse** buttons for paths, **Copy command** to clipboard, and **RUN** in a console window
- Finds `filedo.exe` next to itself or on `PATH` (works under the Store package and portable zip alike)
- **About page**: what FileDO is for, build stamp, author, and links to the help, the index of all topics, the site, every version with its downloads and updates, the source, the support page, the issue tracker, the privacy page, the license text and the author's other tools, plus the related program Fast Media Sorter and Sharing with what it is for. The Disk manager's own settings window has the same Settings and About pages, one click apart
- **Send logs to the author** - the one button on that page packs the FileDO logs found on this machine into a single zip, opens the folder with it selected, puts its path on the clipboard, and opens your default mail program already addressed and titled. You see the zip first, and nothing is sent until you press Send yourself

```powershell
filedo_win              # if installed via winget / Store (on PATH)
filedo_win.exe          # next to filedo.exe in the portable zip
```

The **Protect** pages handle `.fd-sec` secret files - make a file secret, get the original back, or open it without unpacking. The password is masked and never enters a command line. Handing the window a `.fd-sec` path directly opens it on that container's page (`filedo_win.exe C:\a\x.fd-sec`); a double-click in Explorer does not go through the window at all - it runs **Unsecure and start** on the console, as described above. History, Settings and About have pages of their own; the older command-builder window is retired, and a hand-written command line goes on the **Command** page. The **Disk manager** - a second window for the virtual disks, opened with **Ctrl+Shift+D**, the button at the top right or `filedo_win.exe --disks` - is described under [Virtual Disks](#virtual-disks-fdd).

**Ships everywhere:** the GUI is included in the winget package, the portable zip, the MSI, and is the clickable tile of the Microsoft Store (MSIX) package.

---

## Advanced Features

### Batch Processing
Create `commands.txt`:
```text
# Multiple device check
device C: info
device D: test del
device E: speed 100
folder C:\temp clean
```

Run: `filedo from commands.txt`

Exit codes (all operations): **0 passed or done (also reveal clean sandbox close on stop), 1 ran and found a defect or failed, 2 could not be verified (unclassified, timeout, panic), 10 usage error or declined confirmation, 11 target not found or not ready, 12 permission, elevation refused, or dangerous target needing console confirmation, 13 not enough space or resources, 14 hardware or low-level I/O failure (or uncreatable destination name), 15 network or share failure, 16 stopped before the end, 20 wrong credential or tamper, 21 damaged container, 22 unsupported container or feature, 23 virtual disk transport unavailable, 24 virtual disk container busy.** A defect found before a stop stays 1; in a batch (`from`), container codes `20`/`21` fold to `1` and other `20-24` codes fold to `2`. Every operation accepts `--json` for one unified answer object (`command`, `verdict`, `exitCode`, `status`, `reason`, `message`), and console text output ends with `Result: <command> | <Verdict> (exit <N>[, reason: <r>])`.

### History Tracking
```bash
filedo hist              # Show last 10 operations with verdict, exit code and reason
filedo history           # Show command history
# history.json records command, targetKind, exitCode, verdict, reason and success for all operations
```

### Interruption Support
```bash
# All long-running operations support Ctrl+C interruption
# Graceful cancellation with cleanup
# Context-aware interruption at optimal points
```

### Network Operations
```bash
# SMB shares and network drives
filedo \\server\backup speed 100
filedo \\nas\storage test del
filedo network \\pc\share info
```

### Compare & Cleanup

`compare <source> <target> --strict` judges the trees: matching relative paths, sizes and modification times give `Passed` (exit 0); a difference gives `Failed` (exit 1); an incomplete comparison gives `Not proven` (exit 2). Add `--by-hash` to compare equal-size pairs by content instead of time. Plain `compare` still reports differences with `Done` (exit 0); `--strict` cannot be combined with deletion. Both modes publish `onlyInSource`, `onlyInTarget`, `differentFiles`, `sameFiles`, `totalSource` and `totalTarget` in the `--events` result. For `check`, `--max-files N` reads at most N files (0 means unlimited); `--resume` ends `Passed` (exit 0) when every eligible file has an unchanged entry in the good list, with `checkedFiles = 0` and `skippedGoodFiles` showing the earlier proof.

```bash
# Compare two folders and show summary + save report
filedo compare D:\Data E:\Backup

# Compare and delete (asks first; removed files go to the Recycle Bin: filedo undo <number>)
# Where the bin cannot take them (USB stick, SD card, network share) add --permanent - no undo
filedo cmp D:\Data E:\Backup del source  # delete in Source if also exists in Target
filedo cmp D:\Data E:\Backup del target  # delete in Target if also exists in Source
filedo cmp D:\Data E:\Backup del old     # delete older side (by mtime), equal time: skip
filedo cmp D:\Data E:\Backup del new     # delete newer side (by mtime), equal time: skip
filedo cmp D:\Data E:\Backup del small   # delete smaller side, equal size: skip
filedo cmp D:\Data E:\Backup del big     # delete bigger side, equal size: skip

# Optional side qualifier (only apply when that side matches)
filedo cmp D:\Data E:\Backup del small source  # only if smaller is on Source
filedo cmp D:\Data E:\Backup del big target    # only if bigger is on Target
filedo cmp D:\Data E:\Backup del old target    # only if older is on Target
filedo cmp D:\Data E:\Backup del new source    # only if newer is on Source
filedo cmp D:\Data E:\Backup del source --yes  # no question (scripts); the checks still apply
```

Notes: matching by relative path; `del source` and `del target` delete a pair only when size and modification time match (`--by-hash`: equal content; `--allow-mismatch`: any pair) - a pair that differs is reported and kept; two spellings of one folder, or a folder inside the other, are refused; every delete rule first lists how many files it will delete and by which mode and asks `(y/N)` - `--yes` (or `-y`) skips the question, never a check, and with no answer (a closed stdin, a script) nothing is deleted and the run ends with exit 10; optional side qualifier for old/new/small/big; mtime used for old/new; Windows compare is case-insensitive and deletes use each file's real name; an entry that cannot be read or deleted ends the run with exit 2; logs: compare_report_*.log, delete_report_<mode>_*.log.

### Machine-Readable Output (`--json`)

Add `--json` to any console operation (`copy`, `compare`, `info`, `list`, `sizes`, `hash`, `delete`, `move`, `undo`, `replace-text`, `text-info`, `wait`, `check`, `backup`, `restore`, `wipe`, `fdsec`, `vd`, `query`) to print exactly one JSON line on stdout (`schemaVersion`, `command`, `status`, `verdict`, `exitCode`, `reason`, `message`, `numbers`, `items`, `moreItems`, `data`) with no banner or progress lines. `compare --json` writes no `compare_report_*.log` file into the current directory, interactive prompts refuse cleanly naming the required flag (`needs-confirmation` or `needs-person`), `reveal --json` requires `--stop-file`, and `filedo commands --json` prints the full manifest including every console family operation.

```bash
filedo copy D:\Src E:\Dst --json
filedo compare D:\Data E:\Backup --strict --json
filedo commands --json
```

### Inspecting Files, Folder Sizes and Checksums

`list`, `sizes` and `hash` read directories and file bytes without modifying user files (only `hash --write <file>` writes the checksum list you ask for; to rewrite files in place with a new SHA-256, use `rehash`). For `list`, `sizes`, `hash`, `text-info` and `wait`, a bare one-letter argument (`D`) means a drive (`D:\`), whereas `copy` and `compare` treat it as a folder name. Any unreadable subfolder or file is named in `data.unreadable` (`data.incomplete: true`) and exits non-zero instead of pretending the total is whole.

```bash
filedo list D:\Work --name "*.log" --newer 2h --min-size 1M --sort size --limit 20
filedo sizes D:\Work --depth 2 --limit 15
filedo hash D:\Release\app.zip --expect <sha256>
filedo hash D:\Release --algo sha1 --write D:\Release\SHA1SUMS.txt
filedo hash D:\Release --check D:\Release\SHA1SUMS.txt --json
```

### Undoable Delete, Move and Replace

In an ordinary shell, `delete`, `move` and `copy .. replace` (or `--replace`) move displaced files to the Windows Recycle Bin and return a numbered undo run backed by a crash-safe journal in `%LOCALAPPDATA%\FileDO\state\undo\`. Retention follows your Windows Recycle Bin settings; FileDO keeps no separate copy store. When the Recycle Bin cannot accept a run (network shares, disabled Recycle Bin, or size over the Windows limit), FileDO stops before changing anything unless `--permanent` (or `--no-undo`) is passed. `undo list` shows recent runs, and `undo <run-id>` restores files without overwriting newer conflicting files, reporting any items emptied from the Recycle Bin (exit 2). Drive roots, share roots, Windows, Program Files and the user profile stay protected; `wipe` stays final. Inside a detected AI agent or robot session these commands delete and overwrite permanently, with no undo; set `FILEDO_NO_RECYCLE=0` or pass `--origin owner` to keep undo.

```bash
filedo copy D:\Src E:\Dst replace
filedo move D:\Inbox\report.pdf to D:\Archive --yes
filedo delete D:\Temp\old.log --yes
filedo undo list
filedo undo 14
```

### Exact Text Replacement and Text Inspection

`replace-text` reads exact old and new text from `--old-file`/`--new-file` or `--pairs <json>` (avoiding console quoting loss), preserves encoding, BOM, line endings and trailing newline, defaults to `--expect 1` (`--expect <N|all>`), supports `--dry-run`, refuses binary files and unexpected match counts, refuses emptying a non-empty file (`--allow-empty`) or shrinking >= 32-byte files by over 50% (`--allow-shrink`/`--max-shrink`), and commits multi-file edits atomically all-or-nothing, in an ordinary shell with Recycle Bin undo (`--no-undo` skips the Recycle Bin). `text-info` reports encoding, BOM, line endings, `--only-mixed` and `--only-issues` without modifying files.

```bash
filedo text-info D:\Repo --only-mixed --only-issues
filedo replace-text D:\Cfg\app.ini --old-file old.txt --new-file new.txt --dry-run
filedo replace-text D:\Repo\a.txt D:\Repo\b.txt --pairs D:\pairs.json --expect all --json
```

### Waiting for Files, Logs and Processes

`wait` requires `--timeout <dur>` and stops as soon as any condition is met: `--exists`, `--absent`, `--stable [<dur>]` (default `2s`), `--unlocked` (names holding processes via Windows Restart Manager), repeatable `--contains <text>` (OR match; reads newly appended lines unless `--from-start` is set), or `--pid <N>` (reports the process exit code; repeat it to wait for all of several processes, or add `--any` to stop at the first exit). With `--port`, `--while-pid <N>` ends the wait when that process exits first, and `--listen-pid <N>` waits until that process listens on a TCP port and says which one. Local drives use OS change notifications and network shares poll every second (`--poll <dur>` overrides). Timeout exits `2` (`Not proven`) with `lastState`; Ctrl+C or `--stop-file` exits `16`.

```bash
filedo wait D:\Out\installer.msi --stable 3s --unlocked --timeout 2m
filedo wait D:\Out\build.log --contains "BUILD SUCCEEDED" --contains "BUILD FAILED" --timeout 10m --json
filedo wait --pid 4812 --timeout 5m --json
```

---

## Important Notes

> **Fake Capacity Detection**: Creates 100 files (1% capacity each) with **context-aware interruption support**. Uses modern random verification patterns and optimized buffer management for reliable detection.

> **Enhanced Interruption**: All long-running operations support **Ctrl+C graceful cancellation** with automatic cleanup. Context-aware interruption checks at optimal points for immediate responsiveness.

> **Wiping**: `fill <size> del` overwrites free space with optimized buffer management and context-aware writing to make recovery harder.

> **Test Files**: Creates `FILL_*.tmp` and `speedtest_*.txt` files. `clean` removes the ones FileDO wrote - its own names and its own content, nothing else - after listing them and asking; `--yes` answers the question.

> **Shared packages**: `fileduplicates` (duplicate detection), `fsx` (path identity and atomic, non-replacing writes) and `statedir` (the runtime state root, `%LOCALAPPDATA%\FileDO\state`).

> **CHECK Command**: Marks a file as damaged if initial read delay exceeds 2.0s. Allows a one-time warm-up up to 10.0s. Records damaged files at once in its own list under `%LOCALAPPDATA%\FileDO\state` and reports them again on the next sweep without re-reading them. No `damaged_files.log`.

---

## Examples by Use Case

<details>
<summary><b>Verify USB/SD Card Authenticity</b></summary>

```bash
# Quick test with cleanup
filedo E: test del

# Detailed test, keep files for analysis  
filedo F: test

# Check drive info first
filedo E: info
```
</details>

<details>
<summary><b>Performance Benchmarking</b></summary>

```bash
# Quick 100MB test
filedo C: speed 100 short

# Maximum performance test (10GB)
filedo D: speed max

# Network speed test
filedo \\server\backup speed 500
```
</details>

<details>
<summary><b>Wiping</b></summary>

```bash
# Fill the free space with 5000 MB test files, then delete them
filedo C: fill 5000 del

# Clean existing test files
filedo D: clean

# Before disposing drive: overwrite all free space with 1000 MB files, then delete them
filedo E: fill 1000 del
```
</details>

<details>
<summary><b>Find & Manage Duplicates</b></summary>

```bash
# Find duplicates in current directory
filedo . check-duplicates

# Find and delete older duplicates (asks before each file)
filedo D:\Photos cd old del

# The same without a question per file
filedo D:\Photos cd old del -y

# Find and move newer duplicates to backup
filedo E:\Photos cd new move E:\Backup

# Save duplicates list for later processing
filedo D: cd list duplicates.lst

# Process saved list with specific action
filedo cd from list duplicates.lst xyz del
```
</details>

---

## Technical Details

### Architecture
- **Modular Design**: Separated into specialized packages for better maintainability
- **Context-Aware Operations**: All long-running operations support graceful cancellation
- **Unified Interface**: Common `Tester` interface for all storage types
- **Memory Optimization**: Streaming operations with optimized buffer management
- **Cross-Platform**: Primary Windows support with portable Go codebase

### Package Structure
```
FileDO/
├── main.go                    # Application entry point
├── fsx/                      # Path identity and atomic writes
├── statedir/                 # Where state files live (%LOCALAPPDATA%\FileDO\state)
├── fileduplicates/           # Duplicate file management
│   ├── types.go              # Duplicate detection interfaces
│   ├── duplicates.go         # Core duplicate logic
│   ├── duplicates_impl.go    # Implementation details
│   └── worker.go             # Background processing
├── filedo_wpf/              # VB.NET GUI application
│   ├── FileDOGUI.sln        # Visual Studio solution
│   ├── Program.vb           # Entry point; the window is ShellForm.vb
│   └── bin/                 # Compiled GUI executable
├── cmd/
│   ├── filedo/              # Main CLI sources
│   ├── filedo-check/        # Standalone health check utility
│   ├── filedo-fill/         # Standalone fill utility
│   └── filedo-test/         # Standalone test utility
├── fileduplicates/           # Duplicate detection logic
└── helpers/                  # Shared helpers
```

### Key Features
- **Enhanced InterruptHandler**: Thread-safe interruption with context support
- **Optimized Buffer Management**: Dynamic buffer sizing for optimal performance
- **Comprehensive Testing**: Fake capacity detection with random verification
- **Duplicate Detection**: SHA-256 file comparison with caching, and a byte-for-byte check before any delete or move
- **Batch Processing**: Script execution with error handling
- **History Logging**: JSON-based operation tracking

---

## Version History

**v2612300330** (Current)
- **Your own devices in FileDO Commander**: link another Windows PC with a QR code, a one-time link file or a 6-digit code, with no server address or password to type (the exchange server has to support linking). Linked computers stand beside your drives with their names, letters and free space; **My devices** shows who is online and removes a device. Two linked computers copy straight to each other when both can, and a file copied from another device keeps its date.
- **What a linked computer may do**: a linked PC starts in the **Personal** mode: while FileDO Commander is open and signed in, your own linked devices run commands on it without a question and see its fixed and removable drives, with password and key stores closed. The window of offered folders removes a drive or makes it read only, and **Strict** in **Settings** > **Drives and network** brings back the permission table and the questions.
- **FileDO Commander is easier to use**: a long copy shows a progress window; menus have icons and group themselves when they do not fit; the right-click menu has every file command with its key; toolbar buttons are edited in place; `Ctrl` + mouse wheel changes the size of rows and icons; screen readers and the keyboard reach the drive buttons. The first start asks only about taking over Total Commander settings, and that import now lets you pick what to take and undoes fully.
- **FileDO Commander is faster**: it starts sooner, and name search, folder sizes, sorting, filtering, branch view, thumbnails, multi-rename and archives respond faster in large folders. Panels on network folders refresh by themselves.
- **Other computers and phones from the command line**: `--host <name>` runs file commands on another Windows computer over SSH, `--from-host` and `--to-host` copy, move and compare between computers with a SHA-256 check, and `--host adb:<serial>` works with files, logs and packages of an Android device. Nothing is reachable until you list the computers in `cli-settings.json`; a folder marked read only there refuses every remote change.
- **Archives without 7-Zip**: `archive list`, `extract` and `test` read 7z, rar and cbr, also solid, multi-volume and self-extracting ones, and unpack a single `.gz`; password-protected ones are refused. `find-text --in-archive` searches inside zip files, and `archive extract --reject-links --max-ratio` refuses a dangerous zip before anything is written.
- **Search, text and lists**: `find-text` shows lines around a match, searches across line breaks, counts, pages, filters by file type and honours `.gitignore`; `read-text` keeps or drops lines; `write-text --expect-version` refuses to overwrite a file that changed after you read it; `list` adds checksums or one fingerprint of a whole tree; `copy --map-from` copies a list of files, each to its own path, under one undo.
- **New commands**: `power` shuts down, restarts, puts to sleep or wakes a computer; `shell` works with shortcuts, the Recycle Bin, mapped drives and the clipboard; `ping`; `antivirus` shows and sets FileDO's own Microsoft Defender exclusions, also in **Settings**; `exchange` manages your linked devices; `run --sandbox` starts an untrusted program isolated; `query neighbors` lists the devices of the local network that this computer knows.
- **For AI agents**: `filedo mcp` gives agent programs FileDO's commands as functions instead of a shell. New are background work, batches, reading inside archives, work with another computer or phone, messages between agents, device reservations and a refusal to overwrite a file that changed since the agent read it. Running programs, scripts and administrator tasks stays off until an administrator turns it on.
- **FileDO Service**: an optional Windows service for x64 answers about large folders, past processes and changed folders at once. It is a separate download on GitHub, `FileDOServ-<version>-x64.msi`, and is not part of the setup program, the ZIP, winget or the Microsoft Store.
- **Speed**: a file over 16 MB copied within one Dev Drive or ReFS volume is almost instant and takes no extra space on Windows 11 24H2 and later; the two files share their blocks, so it is not a safety copy. Short commands, searches, large folder copies and zip packing are faster.
- **Safer**: `query git` no longer starts programs named in a repository's settings; a permanent folder delete cannot be led outside the folder by a swapped link; undo run as administrator refuses a forged undo journal; libraries and the Go compiler are updated for known vulnerabilities.
- **Fixed**: `find-text` says so when it skipped a file as too large instead of answering "no matches"; a program that holds the clipboard no longer freezes FileDO Commander; interrupted `touch` and `attrib` runs can be undone; `copy --resume` notices a source edited in place; windows fit small and heavily scaled screens; zip files keep the same file times as in Windows Explorer.
- **Changed - check your scripts**: inside an AI agent or robot session and through `filedo mcp`, deleted and overwritten files skip the Recycle Bin and cannot be undone (`FILEDO_NO_RECYCLE=0` turns undo back on for command-line runs); your own command line and FileDO Commander work as before. A path with invalid syntax answers exit code 10 instead of 11, and moving onto an existing file without `--replace` answers `conflict`.

**v2612260100** (Previous)
- **New program - FileDO Commander**: a two-panel file manager in the style of Norton Commander and Total Commander now comes with FileDO. Copying, moving and deleting are done by FileDO, with undo, and the keys follow the Total Commander or the Norton Commander scheme. It can take over your Total Commander settings after a preview and changes nothing in Total Commander. In the setup program it is an item you can leave out; the ZIP, winget and Microsoft Store packages carry it too.
- **FileDO Commander column views, colours and add-ons**: 14 column views (`Ctrl+1..0`, `Ctrl+Shift+1..4`) that fill in the background, an editable ordered list of file colour rules, scheme export with contrast warnings and Far Manager colours, add-ons of your own in a separate process, actions your programs declare, optional title-bar readouts, and repeated reading of Total Commander settings that shows only what changed.
- **FileDO Commander viewing and search**: `F3` viewer, quick view, thumbnails, search across files, working list and branch view.
- **FileDO Commander sorting and folder tree**: a **Sort to** bar shows FastMediaSorter's ten destinations; `Ctrl+Shift+D`, then a digit moves (`Shift` + digit copies) without replacing anything; `Alt+F10` opens a folder tree, and files dragged from a panel onto a folder or a Sort to destination in it are moved there, never over an existing file (`Ctrl+Z` takes it back).
- **FileDO Commander multi-rename, folder compare and duplicate review**: `Ctrl+M` batch-renames with masks, metadata facts, six presets, optional CyrFlip layout correction and a live clash-checked preview; **Compare folders** compares by content by default (or quick size and date) and synchronizes both ways into the Recycle Bin as one atomic job; **Find duplicates** scans in the background and keeps one copy per group by date, folder or manual choice, sending the rest to the Recycle Bin with one undo (`Ctrl+Z`).
- **FileDO Commander jobs, background and queues**: copy and move dialogs (`F5`/`F6`) run jobs via **Start**, **Background** (per-disk write lines) or named **Queue** (`F2`), with a jobs strip under the panels, stop and continue later, end-of-run clash lists, FileDO tools on the selection, undo by run number (`Ctrl+Z`), and tray persistence on disk so running and waiting jobs survive closing Commander and stop at a safe point on updates (administrator jobs never start unattended).
- **FileDO Commander archives, containers, phone and network**: open archives as folders (zip by FileDO; 7z, rar, tar, gz and iso via 7-Zip, or 7z and rar in FastMediaSorter for Windows without 7-Zip), pack and unpack (`Alt+P`/`Alt+F5`, `Alt+U`, `Alt+F9`), browse password-protected `.fd-sec` containers (password kept in memory only while open) and mount or open `.fdd` virtual disks from the drive menu (Store build omits mounting), reach network shares (including IP Manager devices and waking sleeping computers) and a cabled Android phone with **Received**, and work with all your devices through the exchange server and Google Drive (device folders, file send/receive, shared clipboard, optional folder publishing and remote commands - both off by default), with temporary copies cleaned up on close and exit.
- **FileDO Commander for every day**: the corners of the bottom bar can show network, disk, processor and memory load, waiting copied files, or your own buttons; **Switch workspace** (`Ctrl+Shift+E`) brings back the tabs of both panels saved under a task name; **Analyze disk space** ranks folders and files by size and shows what grew since the last look; there are tools for checksums, for splitting and joining large files, and for moving the TEMP folder to another drive. **Statistics and logs** counts your use on this computer only and can be switched off.
- **New in the window**: **Check a new drive** gives one verdict on a new drive from its facts, health, speed and capacity, and saves a report for the seller; **Backup sets** keeps a named list of folders and files, packs it into one zip or a sealed `.fd-sec` and returns the files to their old places or to new ones; **Prune old & excess files** trims a cache or log folder by age, number or size after a preview; the files page opens JSON, JSONL, XML and INI as a tree or a table. A job page can save its settings under a name, **History** reopens a past run and undoes one that can be undone, and a USB drive can be removed safely, with the program that still uses it named.
- **Explorer menu**: **File DO..** now speaks the language of Windows, offers Unsecure only on `.fd-sec` files and stands in the first right-click menu of Windows 11. A `.fdd` file gets its own entries: mount, mount read-only, information, verify, compact, change password, seal and export; on Windows 11 they are under *Show more options*, and the Microsoft Store build does not have them.
- **Virtual disks, backups and archives**: a virtual disk that was not closed cleanly is checked and repaired when you mount it. `backup set` packs folders and files from several places and puts them back, also for another user or on another drive; a restored backup brings back exact dates and the read-only, hidden and system marks; a backup names what it had to leave out. `archive` makes password-protected 7z files through 7-Zip and copies entries from one zip into another without unpacking.
- **New commands for files and text**: `exists`, `touch`, `attrib`, `link`, `split`, `combine`, `prune` and `unblock`; `holders` names the programs that keep a file open; `find-text` searches inside files and `write-text` writes them; `data` checks, reads and changes JSON, JSONL, XML, INI and CSV files with a preview and undo; `tail` and `watch` follow a log or a folder; `info` shows the version, signature and download mark of a program and the pixel size of a picture.
- **New commands for the computer and the network**: `query` also answers about network ports, adapters, DNS, memory, installed programs, services, scheduled tasks, the event log, the registry, certificates and environment variables; `fetch` checks a web address or downloads one file and publishes it only when it is complete; `probe-port` checks whether a port answers; `process stop` ends exactly the process you named; `task` adds and removes a scheduled task with undo; `eject` lets a USB drive go; `checkup` checks a new drive in one run.
- **Running other programs**: `run` starts any long command, keeps its full log, stops it at a time or silence limit and can leave it in the background under a number; `lock` and `run --lock` keep two scripts from working on the same thing at once; `wait` now also waits for a port, a web address, a program or a plain pause.
- **Clearer answers**: `filedo can` says whether FileDO can do something and `filedo copies` lists the copies of FileDO on this computer; `filedo help reasons` and `filedo help exit-codes` explain the words and numbers of an answer; the help of every parameter says what it does, with its unit and default; `--quiet` prints only the result.
- **Speed**: copying over existing files, copying many small files, moving to another drive, deleting and undoing many files, listing large folders and searching by name are several times faster; every command starts sooner; the window needs less memory.
- **Safer with your files**: files with very long paths now really go to the Recycle Bin, where Windows used to delete them for good; replacing or editing a file keeps its access rights, creation time and attributes; undo returns the original access rights; names that end in a dot or a space are no longer skipped; an interrupted move, restore, `secure` or undo is finished when you run it again; a stopped copy leaves nothing half-written.
- **Changed - check your scripts**: a drive letter such as `X:` always means the whole drive (`X:.` is its current folder); in a pattern `[` and `]` are ordinary characters and letter case does not matter; a mistyped option of a copy command is refused instead of becoming a folder; a missing file, folder or drive is reported on the error output, apart from the results; output sent to a file or a pipe has no progress lines.

**v2612161400** (Previous)
- **New window**: the window program, still `filedo_win.exe`, is rewritten in WPF, and an update keeps your settings, history and file associations. It carries its own .NET 10 runtime, so there is nothing else to install and the downloads are noticeably larger. Drag the edge of the section list to set its width; the window remembers it.
- **New pages in the window**: **Files, sizes & checksums** lists files by name, age and size, adds up folder sizes and computes or checks checksums; **Verify a backup** reads a saved zip or sealed backup through without unpacking or changing it.
- **Cleanup, copy and drive facts in the window**: **Duplicate files** shows which files will be kept and which will go before you press **Apply cleanup**, and skips a file that changed in between; **Copy files** can resume interrupted large transfers; pages offer the **Fastest**, **Background** and **Verified write** run modes where they apply; **Target info** shows a drive's health counters as Windows reports them.
- **Command list in the window**: the **Command** page and **About operations** now cover the new commands and their options, and **About operations** filters them by what they work on and by whether they are read-only, undoable or permanent.
- **Disk manager**: a disk check now says what was checked and what to do next; a disk that was not closed cleanly gets a **Repair** button; an auto-mounted one comes up read-only and is never repaired without your click; and a partition disk that is plugged back in is noticed.
- **Exit codes changed - check your scripts**: every console command, `fdsec`, `vd` and window command now uses one table: `0`, `1`, `2`, `10-16`, `20-24`. A missing target exits `11`, a usage error or a declined confirmation `10`, a dangerous target that needs a person under `--json` `12`, a stopped container command `16` (a clean `reveal` close stays `0`). `fdsec` and `vd` leave their old codes: a wrong password is `20`, damage `21`, unsupported `22`, no transport `23`, busy `24`. There is no compatibility mode and no transition period.
- **One answer and history shape**: `--json` on any command, window commands included, answers with one line holding `command`, `verdict`, `exitCode`, `status`, `reason` and `message`, plus elapsed time, created files and the undo number where they apply. Text runs end with a `Result:` line, and `history.json` keeps `command`, `targetKind`, `exitCode`, `verdict`, `reason` and `success`.
- **Recycle Bin instead of permanent removal - check your scripts**: `compare .. del`, duplicate cleanup, `secure` and `unsecure` with `del`, `restore .. del` and `rehash` now keep what they remove or replace in the Windows Recycle Bin, with an undo number. FileDO relies on a Recycle Bin on fixed local drives only, so on a USB stick, SD card or network share these runs stop before changing anything unless you add `--permanent`. Disk space is freed only when the bin is emptied, and until then the original of a sealed file is still there: use `secure .. wipe` or `--permanent` when it must not stay.
- **Copy refuses unknown options**: `copy` and its variants now refuse an option they do not know (exit `10`) instead of ignoring it - before, `copy --dry-run` copied the files.
- **Delete, move and undo**: new `delete`, `move`, `mkdir` and `copy .. replace`; a plain `copy`, `restore` and batch runs get an undo number too; `undo list` shows recent runs and `undo <number>` puts things back without overwriting a newer file.
- **Looking at files**: new `list`, `sizes`, `hash`, `read-text` and `text-info`; `info` can add a checksum (`--hash`) or an encoding summary (`--text`) and now shows link targets and drive health counters.
- **Editing text**: `replace-text` replaces exact text, or a pattern with `--regex`, and inserts, appends or deletes lines. It keeps the encoding and line endings, changes all the files or none, and refuses when the number of matches is not the one you expected.
- **Waiting**: `wait` ends as soon as a file appears, disappears, stops growing or is released, a line shows up in a file, or a process exits; a `--timeout` is required.
- **Facts about the computer**: `query system`, `cpu`, `processes`, `drives`, `devices`, `git` and `vm` report on Windows, the processor, running programs, drives, devices, a file's local git history and Hyper-V guests. `vm start` and `vm stop` start a guest or shut it down, and only while the Settings switch **Let other programs ask FileDO to work with my files, screen, clipboard or the network** is on - it is off until you turn it on.
- **Several steps in one command**: `offload` copies, checks SHA-256 by reading back and then recycles the sources; `mirror` makes a folder match its source, sending the extra files to the Recycle Bin (`--no-prune` keeps them); `select` filters files and then archives, copies, moves, deletes, hashes or edits them; `chain` runs steps and stops at the first failure; `vd run` mounts a virtual disk, runs a command in it and unmounts it.
- **Archives and backups**: `archive` packs files, masks or folders into a verified zip or `.fd-sec` and can then delete or wipe the sources; `archive list`, `archive extract` and `archive add` work inside a zip; a zip may be named `.apk`, `.apks`, `.aab`, `.jar`, `.msix` or `.appx`; also new are `backup verify`, `backup .. --include-root` and `restore .. into-existing`.
- **Safety options**: `--dry-run` shows a change without making it (`--plan-out` saves it for `apply`); `--max-files`, `--max-bytes` and `--max-duration` cap a run; `--atomic` rolls the run back when one item fails; `from --stop-on-error` stops a batch at the first failed line; `--on-conflict keep|replace|newer|rename|fail` decides about existing files; `--retry-locked 5s` waits out a short lock, and a failure names the program that holds the file; `--receipt` writes a proof file that `receipt verify` checks; `--resume` now continues more kinds of long run.
- **Speed and run modes**: `--turbo` uses more of the machine, `--background` stays out of your way, and `--verified` reads what was written back from the drive and compares it; more operations now work on several files at once, with the number chosen by the kind of drive.
- **Copy filters**: `--exclude-dir` and `--exclude-file` leave folders and files out of a copy, and the answer counts them; `--no-keep-empty-dirs` skips empty folders.
- **Help for one command**: `filedo help <command>` prints a card with its options, allowed values, safety notes, exit codes and examples.

**v2612071149**
- **Explorer context menu**: a new Settings group, **Windows Explorer context menu**, puts a **FileDO..** entry on the right-click menu of files and folders (under *Show more options* on Windows 11); it stays off until you switch it on, you tick which of the 9 file operations and 13 folder operations it offers - the tests, the fill and the operations that change or delete files start unticked - and **Apply context menu** writes it for your own Windows account with no administrator rights, or removes FileDO's own entries and nothing else; an entry opens FileDO in a window of its own on that operation's page with the file or folder already filled in, so you choose the destination and options - for a backup, where and how - before anything runs; *Target info* reads at once, and *Wipe this file* asks for the typed WIPE confirmation in a console; in the Microsoft Store build the group only explains that the Explorer menu comes with the package
- **Send logs**: **Send logs to the author** on the About page now builds the zip first and shows it in a review window before any mail program opens - the archive's name and size, every entry with its state (included, shortened, left out or unreadable) and a preview of the already-redacted text, with **Open archive** and **Save copy..**; an archive over 20 MB cannot be sent from there but can still be opened or saved; **Send..** attaches the zip to a new message where your mail program supports Simple MAPI, and otherwise puts the archive file itself on the clipboard to paste into a mail, selects it in Explorer and opens a mail link only when a mail program is registered; Cancel or Escape in the review, or discarding the message with the zip attached, deletes the temporary zip at once
- **About and author**: the About page names the author as Serhii Zhyhunenko with the site `https://sza.od.ua` written out under the name, and no longer carries an e-mail link or a separate link to the author's other tools; the line `filedo.exe` prints when it starts, its help and the usage text of `filedo_check.exe`, `filedo_fill.exe` and `filedo_test.exe` name the author and that site instead of an e-mail address and give the address of the product site
- **Names and help**: a command has one name wherever it is offered - the tray's *Open FileDO* now reads **FileDO operations**, like the Disk manager's button for the same command, and the tray item and the disk list's *Open in Disk manager* button read **Disk manager**, like the rail row; the tray's Disk manager item brings the window forward on the monitor the pointer is on; in Settings the option **Let other programs ask FileDO to work with my files, screen, clipboard or the network** has a **?** button - pointing at it or focusing it shows a short explanation, a click keeps the full one open until Escape or Close - and the button never switches the option
- **Site and help pages**: the site and the help pages installed with FileDO use one shared set of page controls, still with no request to any other server and still working when a help page is opened straight from disk; the theme button is a single icon whose tooltip names the theme it switches to; a copy button that cannot reach the clipboard selects the command so that Ctrl+C copies it; the support guide and the privacy page describe the new review step of *Send logs*, and the footer of the start and privacy pages lists StreamsPlayer and Filler for Android and Wear OS

**v2611270100**
- **Rehash**: `filedo rehash <path>` rewrites each supported file in place so that it gets a new SHA-256 and a tiny, format-valid change of size, while its content and metadata stay the same and it still opens in its usual program - PNG, JPEG (phone photos with a gain map or a motion photo included), HEIC and AVIF, WebP, GIF89a, BMP, TIFF and RAW, PDF, ZIP, Office, OpenDocument and EPUB, RTF, text and web files, JSON, XML and SVG, WAV, FLAC, MP3, AIFF, MP4, MOV and 3GP, MKV and WebM, AVI, MPEG-TS and MPG; the original is replaced only after a strict reader has checked the new file, unsupported, damaged, read-only and signed files are skipped with a reason, Windows and Program Files are refused, and the same files can be processed again any number of times
- **Backup**: `keep-days <1-999>` keeps dated backups and removes those older than that many days, judged by the date in the file name only; `keep-monthly` also keeps the first backup of every month for good; old files are removed only after the new one has been read back, and **Back up a folder** offers both
- **Guides**: the pages of the main window and the Disk manager link to the site guide of what you are doing, in your language where the site has it and in English otherwise
- **Window**: a job page keeps the target and options you typed when you look at another page and come back, while password and confirmation fields are still cleared; a slow or disconnected network drive no longer freezes the window while the drives are listed; the long preset captions of the speed test are no longer cut off after a page switch on high-DPI screens; the Disk manager opens on the monitor of the window that asked for it
- **Look and names**: the program icon, the Store art, the site and the share pictures now draw the same product mark; the **Disk manager** row of the left rail draws a disk icon in the colour of its group, with a mark that it opens its own window; the dialog of what runs by itself is now called **Start with Windows**; the button that opens the rail in a narrow window reads **Menu**
- **Install and docs**: FileDO can also be installed with Scoop (`scoop bucket add serzhyale https://github.com/SerZhyAle/scoop-bucket`, then `scoop install serzhyale/filedo`); the site gains a command reference and a short demo of the window, and the README in every language carries the same command tables

**v2611171800**
- **Commands for scripts and agents**: `filedo status`, `filedo show`, `filedo quit`, `filedo job list`, `filedo job stop`, `filedo disk-manager show`, `filedo settings show` and `filedo tray start` ask the FileDO window program that is already running and end with its answer as an exit code - no second copy opens; `filedo commands [--json]` lists every command and `filedo version [--json]` names the version; `filedo_win.exe open --path <file>` opens a `.fdd` or `.fd-sec` container in its own window, the named form of the start that Explorer makes; a command that would work with your files, the screen, the clipboard or the network is refused until you switch on **Let other programs ask FileDO to work with my files, screen, clipboard or the network** in Settings, which is off until you turn it on; the commands travel over a local pipe that only your own Windows account can reach, never the network
- **Backup**: the result is one file named `<folder>-<yyMMddHHmm>`, for example `Photos-2611171652.zip`, or `.fd-sec` when sealed; `gen 7` keeps a numbered set of the last 7 backups (`Photos_001.zip` .. `Photos_007.zip`) in the folder that `to` names, and `stem <name>` names the set; the new file is read back before the oldest one is retired, and a failed or stopped run removes nothing; **Back up a folder** also asks how many backups to keep
- **Command page**: **Browse commands..** lists every operation in six groups with a one-line description, and **Use this command** selects it in the dropdown; the place for the result has a folder picker of its own, and the window remembers the folders you picked, the last 12 commands you ran (**Recent..** puts one back on the command line) and the operation, target and destination the page was left on - a run kept out of history with `nohist`, a line that carries a password and every run while run history is off are never remembered, flags never are, and **Forget recent commands and folders** empties it all
- **About operations**: a new page in the rail explains every operation - its name and a one-line description, and a click on the name opens the full text in plain words with an example command line; the search box on top (**Ctrl+F**) narrows the list by name or by any word of the descriptions
- **Fill**: a fill with `del` says how many of its files it deleted and how many it could not, and a file left behind makes the run fail instead of ending as a success
- **Window**: the *More actions* menu of the Disk manager draws an icon on every item, and the diagnostic archive no longer lists zero counts for media-library figures this product does not have
- **Docs**: a new site guide on commands for scripts and agents, in five languages, and `docs/CLI.md`, the list of those commands generated from `filedo commands --json`; the privacy page names the window settings kept under your own user key in the registry

**v2611110217**
- **Backup and restore**: `filedo backup` packs a folder, a drive or a network folder into one zip that any zip tool opens - FileDO picks the compression density after a look of at most 10 seconds at the files, or `level 0-9` names it - and `sec` seals the zip into a `.fd-sec` container behind a password; `filedo restore` rebuilds the folder beside the backup or wherever `to` names, and never merges into or replaces a folder; in the window, the **Protect** group has the pages *Back up a folder* and *Restore from a backup*
- **Exit codes**: a run that cannot finish says why in its exit code: 10 a usage error, 11 a target that is missing or not ready, 12 missing permissions, 13 not enough space, 14 an I/O failure, 15 a network failure, 16 stopped by you; 0, 1 and 2 keep their meaning
- **Reasons**: when a run cannot finish, the result card says why in the language of the window - a full drive, a file another program has open - instead of an exit code alone, and the Disk manager does the same; a copy that runs out of room says the drive is full; a file held open by another program is named with the program that holds it, and the run can simply be repeated once the file is free
- **Fill**: the Fill page deletes its test files after the run unless you untick it, and leftover test files from an earlier run are offered for cleanup when the window starts
- **Window**: the **?** button opens its help page at the top; starting FileDO a second time brings the open window to the front; checkboxes are drawn in the colours of the theme and their long captions wrap; the icons of the left rail are drawn in the colour of their group
- **Disks**: a disk whose sharing record names a holder or a state this version cannot read is not mounted; a mount made at logon is logged as made under its setting
- **Site and privacy**: the privacy page names disk sharing and the stored auto-mount password; the start page has its own Russian and Ukrainian addresses, shows the setup file's size and SHA-256 directly, and separates the checks that only read from the operations that write; the in-app help pages are kept out of search engines

**v2610211540**
- **Help**: **F1** or the new **?** button opens the help page of the window you are in, in your browser - the job pages, Command, Settings, About, History and the Disk manager, in English, Russian, Ukrainian, German and French, with numbered markers over a picture of the window; the tray menu has a *Help* entry, and the first link of About opens the help index
- **Look**: all buttons share one height and rounded corners, and a long caption wraps instead of being cut off with an ellipsis; dialog answers have one neutral face, with Cancel first and the acting answer last; the groups in Settings open and close from a header with a state triangle
- **Keyboard**: **F6** and **Shift+F6** move the focus to the next or the previous area of the window, in the main window and in the Disk manager; the Disk manager's help menu (keyboard map, welcome tour, links) opens from the keyboard too - **Menu** or **Shift+F10** on the **?** button - and is listed in its *More actions* menu
- **Windows**: a window opened from the Disk manager or the tray now appears on the monitor you are working on
- **Secret files (`.fd-sec`)**: a container made by another program whose sealed name holds `"`, `<`, `>` or `|` is no longer called damaged - it verifies and reads; restoring it here stops before anything is written and says the name cannot be created on this PC, and `to <path>` or `rename` restores the file under another name; a sealed name that is not valid UTF-8 is damaged in every suite; scripts get the closed reason `destination-name`
- **Icons**: the *Retry* buttons draw their own retry icon, and the Disk manager's replay of the first steps is called *Welcome tour* and draws its own icon
- **Fixes**: a job event with an empty value among its numbers no longer makes the window throw an error
- **Docs**: new site guides on erasing data and on the Microsoft Store build, in five languages; the footers and the theme control of the site pages are aligned; the specifications of the `.fdd` container format and behaviour are version 1.0

**v2610102316**
- **Virtual disks**: `mount noscan` is retired - FileDO no longer changes Microsoft Defender settings; the word is still accepted and ignored, the mount window has no antivirus box any more, and a container file can be excluded by hand in Windows Security
- **Security software**: the disk steps no longer run PowerShell as an encoded command or with an execution-policy override - both are signs that security software weighs against a program

**v2610091940**
- **Disks**: the create, compact and auto-mount actions of the **Disks** group, and Image to file, now draw their own icons from the shared icon set instead of stand-in symbols - in the group and in the Disk manager
- **Sharing**: a disk state that the sharing program names with a word this build does not know is shown as unknown instead of failing the whole answer; an unknown state never counts as closed and never allows a mount
- **Description**: the README, the site and the Store listing now open with "Know your storage before you trust it"; wiping is described as making recovery harder, with no guarantee on SSDs or copy-on-write disks

**v2610070412**
- **Virtual disks (`.fdd`)**: a whole volume in one file, mounted as a drive letter - `filedo vd new`, `mount`, `unmount`, plus `info`, `verify` and `export` (raw image or VHD) without mounting, and `grow`, `compact`, `format`, `seal`, `clone`, `pass`, `destroy`; obfuscated without a password, encrypted with one, and never called the other
- **Partition disks**: a virtual disk can live in a new GPT partition cut from a disk's free space instead of a file - `filedo vd disks` lists every disk, its free space and why an extent is usable or not; `vd new part`, `vd image` (copy it into an ordinary `.fdd`) and `vd adopt`; nothing outside the free space is touched, Windows asks for administrator consent on every read, and the Microsoft Store build does not offer them
- **Check and safety**: `chkdsk` scans the volume inside an unmounted container and writes nothing, `chkdsk fix` repairs one that was not closed cleanly; `vd guard on` saves `ram` disks and unmounts every container cleanly when your session ends; `vd auto` mounts an obfuscated container when you sign in
- **Sharing**: optionally, `vd share` offers a disk to the phones and tablets paired with Fast Media Sorter for Windows as one more folder (`vd open`, `vd close`, `vd autostart`, or *Share with Fast Media Sorter & Sharing..* in the Disk manager); that program serves the files over SFTP, FileDO opens no network connection of its own, and an encrypted disk is unlocked on this PC, never from the phone
- **Explorer**: the setup EXE's new *Disk container files (.fdd)* feature (`DiskContainerIntegration`) gives `.fdd` its icon, a double-click that mounts, and *Mount read-only* / *Unmount*; `filedo vd register` does the same without an installer
- **GUI**: a new **Disks** group - one page per operation - and the **Disk manager**, a second window with one row per virtual disk, its state in words, and mount, unmount, open and save from the row; a mount outlives the window, and the installer adds a *FileDO Disk Manager* Start menu entry that opens it straight
- **Limits**: Windows only; mounting asks for administrator consent; the Microsoft Store build reads, verifies and exports containers but cannot mount them, use partition disks or share
- **Docs**: new guides - virtual disks and sharing disks with Fast Media Sorter; the site pages in German and French, and a release notes page

**v2609260512**
- **Secret files (`.fd-sec`)**: a container that Windows does not let FileDO read is reported as unreadable, not as damaged
- **Duplicates**: files that cannot be hashed are reported instead of being left out silently; if the list file cannot be written, `del` and `move` stop before touching a file
- **Capacity test**: the report names the test files it keeps

**v2609241700**
- **Installer**: the setup EXE - a WiX bundle carrying the MSI - is published beside the bare MSI and the zip
- **Secret files (`.fd-sec`)**: pack one file into a password-protected container and get it back - `secure`, `unsecure`, `reveal` - from the command line, the Explorer menu or the window's Protect pages; the original's name, size and timestamps are sealed inside
- **Explorer integration**: the setup EXE adds a `File DO..` right-click group (Secure, Unsecure, Wipe this file, Check this file, Info) and the `.fd-sec` document type; `filedo fdsec register` / `unregister` does the same without an installer
- **GUI**: a new window - a rail of jobs with one page per job, each carrying every CLI option, plus Command, History, Settings and About pages; the old command-builder window is retired
- **Copy**: copying starts at the first file; `--precount` counts the tree first for exact totals and an ETA
- **CLI**: one set of exit codes - 0 passed or done, 1 found a defect, 2 could not be verified; credentials are redacted before anything reaches the history
- **Distribution**: FileDO is on the Microsoft Store; `THIRD-PARTY-NOTICES.txt` ships in the zip, the MSI and the Store package
- **Docs**: new guides - secret files and "Windows warned you about FileDO"

**v2607301014**
- **GUI**: 5-language interface (English, Russian, Ukrainian, German, French) with runtime language switching and an app icon
- **GUI**: About window with a send-logs-to-the-author action
- **Privacy**: hosted privacy page, linked from the site and the Store listing
- **CLI**: new "pleasantly paranoid" tagline and clearer usage text
- **Docs**: redesigned site with new step-by-step guides (storage check, files and copies, GUI command builder)
- **Project**: sources reorganized under `cmd/` (filedo, filedo-check, filedo-fill, filedo-test); separate build and release flows

**v2606120121**
- **Wipe**: hardened wipe safety checks
- **Duplicates**: fixed duplicate-cache correctness and parallelism
- **Copy**: trimmed copy directory walks

**v2605152056**
- **Release**: the build of v2605152052, published again; nothing changed

**v2605152052**
- **Icon**: the application icon is embedded in every EXE and in the installed-programs entry of the MSI

**v2605152042**
- **Installer**: the first MSI - FileDO installs as a Windows program, with the zip beside it

**v2604272228**
- **Distribution**: first winget release (SerZhyAle.FileDO)
- **Binaries**: PE version info and Windows application manifest embedded in all binaries

**v2604271301**
- **Distribution**: the first release on GitHub - a zip built by the GitHub Actions release workflow
- **Docs**: GitHub Pages redesigned and simplified

Before the releases on GitHub:

**v2507112115**
- **Major Refactoring**: Extracted capacity testing logic into dedicated `capacitytest` package
- **Enhanced Interruption**: Added context-aware cancellation with thread-safe `InterruptHandler`
- **Improved Performance**: Optimized buffer management and verification algorithms
- **Better Architecture**: Modular design with clear separation of concerns
- **VB.NET GUI**: Updated Windows Forms GUI application with better integration

**v2507082120**
- Added duplicate file detection and management
- Multiple duplicate selection modes (old/new/abc/xyz)
- Hash caching for faster duplicate scanning
- Support for saving/loading duplicate lists
- GUI application with duplicate management features

**v2507062220** (Earlier)
- Enhanced verification system with multi-position checking
- Readable text patterns for corruption detection
- Improved progress display and protection mechanisms
- Bug fixes and error handling improvements

---

<div align="center">

**FileDO v2612300330** - Advanced File & Storage Operations Tool

Created by **sza@ukr.net** | [MIT License](LICENSE) | [GitHub Repository](https://github.com/SerZhyAle/FileDO) | [Universal Agent Kit](https://serzhyale.github.io/universal-agent-kit/)

---

### Recent Improvements

- **Modular Architecture**: Refactored into specialized packages (`capacitytest`, `fileduplicates`)
- **Enhanced Interruption**: Context-aware cancellation with graceful cleanup
- **Thread-Safe Operations**: Improved `InterruptHandler` with mutex protection
- **Better Performance**: Optimized buffer management and verification algorithms
- **Updated GUI**: VB.NET Windows Forms application with improved integration

</div>




