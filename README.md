<p align="center"><img src="assets/icon.png" alt="FileDO" width="128" height="128" /></p>

# FileDO - Know your storage before you trust it

<div align="center">

[![Go Report Card](https://goreportcard.com/badge/github.com/SerZhyAle/FileDO)](https://goreportcard.com/report/github.com/SerZhyAle/FileDO)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Version](https://img.shields.io/badge/Version-v2611270100-blue.svg)](https://github.com/SerZhyAle/FileDO)
[![Windows](https://img.shields.io/badge/Platform-Windows-lightgrey.svg)](https://github.com/SerZhyAle/FileDO)

**Fake-Capacity Check • Speed Test • Duplicate Finder • Folder Compare • Wipe Free Space • Password-Protected Files • Virtual Disks**

*Test USB sticks and SD cards for fake capacity, check drive speed, find duplicate files and wipe free space to make recovery harder - on Windows, with a window and a command line. For anyone who bought a stick or card and wants to know it is real.*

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

# Fast wipe folder contents
filedo folder C:\Temp wipe
filedo folder D:\Cache w

# Show device info
filedo C: info
```

### Compare & Cleanup

`compare <source> <target> --strict` judges the trees: matching relative paths, sizes and modification times give `Passed` (exit 0); a difference gives `Failed` (exit 1); an incomplete comparison gives `Not proven` (exit 2). Add `--by-hash` to compare equal-size pairs by content instead of time. Plain `compare` still reports differences with `Done` (exit 0); `--strict` cannot be combined with deletion. Both modes publish `onlyInSource`, `onlyInTarget`, `differentFiles`, `sameFiles`, `totalSource` and `totalTarget` in the `--events` result. For `check`, `--max-files N` reads at most N files (0 means unlimited); `--resume` ends `Passed` (exit 0) when every eligible file has an unchanged entry in the good list, with `checkedFiles = 0` and `skippedGoodFiles` showing the earlier proof.

```bash
# Compare two folders and show summary + save report
filedo compare D:\Data E:\Backup

# Compare and delete (permanent, no confirmation)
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

Notes: matching by relative path; `del source` and `del target` delete a pair only when size and modification time match (`--by-hash`: equal content; `--allow-mismatch`: any pair) - a pair that differs is reported and kept; two spellings of one folder, or a folder inside the other, are refused; every delete rule first lists how many files it will delete and by which mode and asks `(y/N)` - `--yes` (or `-y`) skips the question, never a check, and with no answer (a closed stdin, a script) nothing is deleted and the run ends with exit 2; optional side qualifier for old/new/small/big; mtime used for old/new; Windows compare is case-insensitive and deletes use each file's real name; an entry that cannot be read or deleted ends the run with exit 2; logs: compare_report_*.log, delete_report_<mode>_*.log.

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
	- `--precount` / `--no-precount` (FILEDO_CHECK_PRECOUNT)
- Behavior & output
	- `--dry-run` (FILEDO_CHECK_DRYRUN)
	- `--verbose` (FILEDO_CHECK_VERBOSE)
	- `--quiet` (FILEDO_CHECK_QUIET)
	- `--resume` (FILEDO_CHECK_RESUME) - carry on: skip the files an earlier run already read cleanly (the good list)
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
- registers the **Explorer integration**: a `File DO..` group in the right-click menu of every file - Secure (keeping, deleting or wiping the original, or under a random name), Unsecure (optionally deleting the container or starting the restored file), Wipe this file, Check this file, Info - plus the `.fd-sec` document type with its own icon, whose double-click is exactly the Unsecure-and-start entry: a console asks for the password there, restores the original under its true name into `%LOCALAPPDATA%\FileDO\reveal` - readable by this account and the system only - hands it to whatever program owns its real extension, and takes that copy away again when the console window closes. On Windows 11 the group lives under *Show more options*;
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

One package, two entries: a clickable **FileDO** tile - a GUI with a page per job, whose Command page builds and runs any command - and the `filedo` command exposed on `PATH` for any terminal. Best when you want the graphical window and the CLI together. The Store build does **not** carry the Explorer entries: a packaged build can only get them through a signed shell handler, which is separate work. It **does** claim the `.fd-sec` file type: a double-click on a container opens the FileDO window on its *Open a secret file* page with that container already chosen, and the password is asked there. It claims the `.fdd` type too, but the Store build cannot mount a virtual disk: a double-click opens the FileDO window on that container, where it can be read, verified and exported - see [Virtual Disks](#virtual-disks-fdd).

#### Option 4 - Manual download

1. **Download**: Grab the latest `FileDO-<version>-windows-x64.zip` from [Releases](https://github.com/SerZhyAle/FileDO/releases/latest)
2. **Extract** anywhere (e.g. `C:\Tools\FileDO`)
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

FileDO removes only what it marked as its own: a document type that meanwhile belongs to another program is left alone, and whoever owned `.fd-sec` before FileDO did gets it back. A machine that already has the installer's registration is left alone too - the per-user copy would show every entry twice.

#### Option 5 - Build from source

```powershell
git clone https://github.com/SerZhyAle/FileDO.git
cd FileDO
.\build.ps1   # or build.bat
```

Requires Go 1.24+. Builds all four executables into `exe_to_download/`.

Build only the main CLI:

```powershell
go build -o filedo.exe .\cmd\filedo
```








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
- **A backup is one whole copy, made when you run it** - there is no schedule, no history of earlier
  backups and no incremental layer; a numbered set or dated retention is only a bounded rotation of whole
  copies, and the schedule is yours. A single file goes into a container with `secure` instead.

In the window, the **Protect** group carries both operations as pages - **Back up a folder** and
**Restore from a backup** - and the **Command** page builds them too (`backup`, `backup sec`, `restore`).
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
  reports damage (exit 4), but format 1.0 keeps no checksums of the data, so the data is read, not
  verified.

What the platform needs, said plainly:

- **Windows only.** The drive letter comes from the iSCSI initiator built into Windows, talking to a block
  server inside `filedo.exe` that listens on 127.0.0.1 only - nothing leaves this computer, and the
  container never goes to any network - unless you choose to share it (below).
- **Mounting needs administrator rights.** `mount`, `unmount`, `save`, `format`, `chkdsk` and `vd auto` ask Windows for
  administrator consent for the initiator step; the password never goes there, and the block server itself
  never runs elevated. A batch never raises that prompt - run it from an elevated console. When the
  Microsoft iSCSI Initiator service cannot be used, the run ends with exit 7 and nothing is mounted.
- **The Microsoft Store build cannot mount.** A packaged app can neither configure the iSCSI initiator nor
  ask for administrator rights, so there `mount`, `unmount`, `save`, `format`, `chkdsk`, `vd auto`, `vd guard` and `vd register`
  end with exit 6. `info`, `verify`, `export`, `compact`, `grow`, `seal`, `clone`, `pass`, `destroy`,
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

Exit codes of one container command: 0 done, 2 usage, 3 wrong credential, 4 damaged, 5 I/O, 6 unsupported,
7 transport unavailable, 8 busy (mounted, open or locked). A batch keeps 0/1/2.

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
with exit 6, a declined consent with exit 7, and a layout that changed since it was listed with exit 5 -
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
  partition command ends with exit 6; use the setup or the portable build from GitHub.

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
- **Progress tracking** with detailed ETA calculations
- **Timeout protection** for corrupted/slow filesystems (3-second timeout)
- **Preserves metadata** - file permissions and timestamps
- **Robust error handling** - continues copying even if individual files fail
- **Universal support** - works with devices, folders, network shares, and individual files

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

### Operations
| Command | Purpose | Example |
|---------|---------|---------|
| `info` | Show detailed information | `filedo C: info` |
| `short` | Brief summary | `filedo D: short` |
| `test` | Fake capacity detection | `filedo E: test del` |
| `test N` | Test with N files (default 100) | `filedo D: test 1000` |
| `probe` | Fast raw-I/O probe (~1 min, needs Admin) | `filedo D: probe` |
| `speed <size>` | Performance testing | `filedo C: speed 500` |
| `fill [size]` | Fill with test data | `filedo D: fill 1000` |
| `clean` | Remove test files | `filedo C: clean` |
| `check-duplicates` | Find duplicate files | `filedo C: check-duplicates` |
| `cd [mode] [action]` | Check duplicates (short) | `filedo D:\Photos cd old del -y` |
| `copy <target>` | Copy files with progress | `filedo C: copy D:\backup` |
| `rehash <path>` | Rewrite files in place with a new SHA-256, repeatable (PNG, JPEG incl. phone photos, HEIC/AVIF, WebP, GIF89a, BMP, TIFF/RAW, PDF, ZIP/Office/ODF/EPUB, RTF, TXT/Markdown/HTML/CSS/JS/INI, JSON, XML/SVG, WAV, FLAC, MP3, AIFF, MP4/MOV/3GP, MKV/WebM, AVI, MPEG-TS, MPG/VOB) | `filedo rehash D:\Photos` |
| `wipe` | Delete everything inside a folder | `filedo folder C:\temp wipe` |
| `from <file>` | Execute batch commands | `filedo from script.txt` |
| `hist` | Show operation history | `filedo hist` |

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
| `-y`, `--yes` | Delete/move duplicates without asking per file (for cd; required with no console) | `filedo D:\Photos cd old del -y` |

---

## Commands for Scripts and Agents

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
| `filedo job list [--json]` | Runs in progress and queued operations; no file names | Exit 11 |
| `filedo job stop [--where all\|shell\|manager]` | Stop the runs gracefully, as the Stop button does, and wait | Nothing to stop, exit 0 |

Exit codes: 0 done, 1 the command ran and the operation failed, 2 not proven (the time bound passed, the running copy may still be working), 10 usage error, 11 not running or busy, 12 permission (the risk class is switched off, or the running FileDO is elevated and the caller is not).

Every command the running window answers is *safe*: it changes only FileDO’s own windows and runs and reads none of your files. A command of any other class is refused with exit 12 until you turn on **Let other programs ask FileDO to work with my files, screen, clipboard or the network** in Settings; it is off until you turn it on and no command can change it. The commands travel over a local pipe that only your own Windows account, in your own session, can reach - never the network.

The six switches the build scripts call - `filedo_win.exe selftest run`, `help-pages build --out <folder>`, `screens capture --out <folder>`, `menu-icons write --out <folder>`, `ui-drive run --out <folder>` and `ui-showcase capture --out <folder>` - are commands too and run in their own process.

Development tools and agents can read `docs/CLI.md` and run `filedo commands --json` to see what FileDO can be asked to do; `filedo status`, `filedo job list` and `filedo vd status json` give the product’s state without a screenshot. Guide: [commands for scripts and agents](https://serzhyale.github.io/FileDO/guides/commands.html).

---

## GUI Application

Guide: [Work through a window](https://serzhyale.github.io/FileDO/guides/gui-command-builder.html).

**FileDO GUI** (`filedo_win.exe`) - a VB.NET Windows Forms shell: a rail of jobs on the left and one numbered page per job - what to work on, which parameters, then check and run - plus a **Command** page, the expert builder that can assemble **any** FileDO command and run it, and an **About operations** page that explains every operation in plain words. What the window holds:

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

Exit codes (all non-container verbs): **0 passed or done, 1 ran and found a defect, 2 could not be verified (no more specific class), 10 usage error, 11 target not found or not ready, 12 permission or elevation refused, 13 not enough space or resources, 14 hardware or low-level I/O failure, 15 network or share failure, 16 stopped before the end.** A defect found before a stop stays 1, and a script that tests for exactly 2 should test for 2 or higher. The container verbs and `vd` keep their own classes, listed with them.

### History Tracking
```bash
filedo hist              # Show last 10 operations
filedo history           # Show command history
# History automatically logged for all operations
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
├── filedo_win_vb/           # VB.NET GUI application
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

**v2612071149** (Current)
- **Explorer context menu**: a new Settings group, **Windows Explorer context menu**, puts a **FileDO..** entry on the right-click menu of files and folders (under *Show more options* on Windows 11); it stays off until you switch it on, you tick which of the 9 file operations and 13 folder operations it offers - the tests, the fill and the operations that change or delete files start unticked - and **Apply context menu** writes it for your own Windows account with no administrator rights, or removes FileDO's own entries and nothing else; an entry opens FileDO in a window of its own on that operation's page with the file or folder already filled in, so you choose the destination and options - for a backup, where and how - before anything runs; *Target info* reads at once, and *Wipe this file* asks for the typed WIPE confirmation in a console; in the Microsoft Store build the group only explains that the Explorer menu comes with the package
- **Send logs**: **Send logs to the author** on the About page now builds the zip first and shows it in a review window before any mail program opens - the archive's name and size, every entry with its state (included, shortened, left out or unreadable) and a preview of the already-redacted text, with **Open archive** and **Save copy..**; an archive over 20 MB cannot be sent from there but can still be opened or saved; **Send..** attaches the zip to a new message where your mail program supports Simple MAPI, and otherwise puts the archive file itself on the clipboard to paste into a mail, selects it in Explorer and opens a mail link only when a mail program is registered; Cancel or Escape in the review, or discarding the message with the zip attached, deletes the temporary zip at once
- **About and author**: the About page names the author as Serhii Zhyhunenko with the site `https://sza.od.ua` written out under the name, and no longer carries an e-mail link or a separate link to the author's other tools; the line `filedo.exe` prints when it starts, its help and the usage text of `filedo_check.exe`, `filedo_fill.exe` and `filedo_test.exe` name the author and that site instead of an e-mail address and give the address of the product site
- **Names and help**: a command has one name wherever it is offered - the tray's *Open FileDO* now reads **FileDO operations**, like the Disk manager's button for the same command, and the tray item and the disk list's *Open in Disk manager* button read **Disk manager**, like the rail row; the tray's Disk manager item brings the window forward on the monitor the pointer is on; in Settings the option **Let other programs ask FileDO to work with my files, screen, clipboard or the network** has a **?** button - pointing at it or focusing it shows a short explanation, a click keeps the full one open until Escape or Close - and the button never switches the option
- **Site and help pages**: the site and the help pages installed with FileDO use one shared set of page controls, still with no request to any other server and still working when a help page is opened straight from disk; the theme button is a single icon whose tooltip names the theme it switches to; a copy button that cannot reach the clipboard selects the command so that Ctrl+C copies it; the support guide and the privacy page describe the new review step of *Send logs*, and the footer of the start and privacy pages lists StreamsPlayer and Filler for Android and Wear OS

**v2611270100** (Previous)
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

**FileDO v2612071149** - Advanced File & Storage Operations Tool

Created by **sza@ukr.net** | [MIT License](LICENSE) | [GitHub Repository](https://github.com/SerZhyAle/FileDO) | [Universal Agent Kit](https://serzhyale.github.io/universal-agent-kit/)

---

### Recent Improvements

- **Modular Architecture**: Refactored into specialized packages (`capacitytest`, `fileduplicates`)
- **Enhanced Interruption**: Context-aware cancellation with graceful cleanup
- **Thread-Safe Operations**: Improved `InterruptHandler` with mutex protection
- **Better Performance**: Optimized buffer management and verification algorithms
- **Updated GUI**: VB.NET Windows Forms application with improved integration

</div>




