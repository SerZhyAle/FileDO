# FileDO - Store listing (what is NOT in the CSV)

The listing copy - Title, short description, Description, Product features, search terms and
"What's new" - lives in `msix/listing/<code>.txt` (en, ru, uk, de, fr) and reaches Partner Center
through the export, merge, import round trip of `msix/build-store-listing-csv.ps1` (`msix/README.md`,
section 4). Edit it THERE and never in the console: the console is a render target, and two
sources of truth is how a corrected claim survives in a live listing.

What those fields say (SP-0166): the short description fits the 270 characters the Store shows in
every view and makes no network claim; the long description opens with the value for the reader, not
with a list of commands; there are at most seven search terms of at most 30 characters and 21 words in
all (WINDOWS-STORE 0.2; the builder refuses more), each relevant
to the product, none another product's title and none a pricing term (policy 10.1.3), and neither
"encryption" nor "file manager" among them. The closing "No accounts, no ads, no telemetry." is in
the English short description only: the ru, uk, de and fr texts are at 259-268 of 270 characters and
cannot hold it; the long description (PRIVATE BY DESIGN) and Feature10 carry the claim in every
locale. The capacity test is described as testing the free space and taking time on large media; a
folder wipe is a plain delete; wiping free space or one file is described as making recovery harder,
never as secure or unrecoverable. The builder fills only empty cells and `-Refresh` takes exact
field names, so a change to these fields is imported with
`-Refresh ShortDescription,Description,Feature1,Feature3,Feature5,SearchTerm1,SearchTerm2,SearchTerm3,SearchTerm4,SearchTerm5,SearchTerm6,SearchTerm7`.
Run the builder from a PowerShell session (`& .\msix\build-store-listing-csv.ps1 -Refresh a,b,c`),
not through `pwsh -File`, which passes the comma list as one string and refreshes nothing; a good
run prints a non-zero "refreshed N".

This file keeps only what the CSV does not carry and a person pastes or ticks by hand: the
Properties page, the `runFullTrust` justification, the export-compliance answer and the privacy
declaration. The justification has a ~1000-char limit: the short variant below (about 500
characters) fits; the long variant is about 1260 characters, so paste it only where the console
accepts that length and use the short one otherwise.

Repo: https://github.com/SerZhyAle/FileDO - Contact: sza@ukr.net - License: MIT

---
## Properties page (Partner Center > Product > Properties)

Every field of that page, in the order the console shows them. Nothing here is generated; a person
types it, which is why it is written down once instead of being decided again at each submission.

| Field | Value |
| --- | --- |
| Category | `Utilities + tools` |
| Subcategory | `Backup + manage` |
| Secondary category (optional) | `Security` |
| Does this product access, collect, or transmit personal information? | **Yes** |
| Privacy policy URL | `https://serzhyale.github.io/FileDO/privacy.html` |
| Support info > Website | `https://serzhyale.github.io/FileDO/` |
| Support info > Support contact info | `sza@ukr.net` |
| Support info > Phone, Address, Postal code, City, State, Country | leave empty (optional, and a private address is not listing material) |

**Category.** Keep [Utilities + tools / Backup + manage][cat] for M1. FileDO leads with storage
checking and also includes FileDO Commander, a two-panel file manager for browsing, organizing
and moving files. Wiping free space and files and password-protected .fd-sec containers support
the secondary category, Security.

**The personal-information answer is Yes, deliberately**, and it does not contradict the "no data
collected" declaration further down. The question asks what the product *accesses*, not what its
author receives: FileDO reads and writes raw device data on drives the user points it at, reads drive
serial numbers through Windows storage device queries, and writes `history.json`, which records full command lines and target
paths. FileDO Commander also reads local program-discovery sources (PATH, registered
program paths, uninstall entries and installed Microsoft Store packages) and reads Total
Commander settings files without writing to them when taking over settings. Panel paths
and tabs stay in its own local settings. It sends none of this information to the author; files, clipboard text and folder lists go to the user's own devices or Google Drive only through the optional features the user signs in to or links, and another computer or phone
receives only what a command that names it needs. Answering No would also make the privacy policy URL optional, and
that URL is a gate this repository checks before every submission (`msix\test-store-package.ps1`,
SP-0007 C6).

[cat]: https://learn.microsoft.com/en-us/windows/apps/publish/publish-your-app/msix/categories-and-subcategories

---
## runFullTrust justification (short variant fits ~1000 chars; long variant is about 1260)

```
FileDO is a full-trust Win32 desktop application, not a UWP app: a Go command-line engine (filedo.exe) and a .NET window (filedo_win.exe) that starts it. runFullTrust is required to run as a normal desktop process and to call the Win32 storage APIs its core features depend on:
- Direct device/volume access (CreateFile on \\.\PhysicalDrive and volume handles, SetFilePointer, raw read/write): needed to measure true disk speed and to detect fake-capacity drives by writing data into the free space and reading it back. It accesses storage the user explicitly targets; it does not scan the system or read personal files on its own.
- High-throughput file I/O for wipe and fill: fills free space or overwrites one file to make recovery harder; a folder wipe is a plain delete. Destructive actions confirm first and never auto-force drive roots, reparse points, or system TEMP.
These APIs are available only to full-trust desktop apps. FileDO collects no user data. It uses the network only when the user asks: a network folder, a web address named in a command, another computer or device named or set up for a command, or the optional sign-in to the user's own devices or Google Drive in FileDO Commander. Open source: https://github.com/SerZhyAle/FileDO
```

### Short variant (if a brief reason is also requested)

```
Full-trust Win32 desktop app (Go command-line engine plus a .NET window). Needs runFullTrust for raw disk/volume access (CreateFile on \\.\PhysicalDrive, raw read/write) used for speed testing, fake-capacity detection, and wiping - APIs only available to full-trust desktop apps. Runs locally, no telemetry, no data collection; the network is used only for optional features the user turns on, or an address, computer or device the user names or sets up. https://github.com/SerZhyAle/FileDO
```

## Export compliance - encryption (answer this BEFORE the first submission carrying secret files)

Partner Center asks, under Product declarations, whether the product calls, supports, contains
or uses cryptography. Until the `.fd-sec` feature shipped, the honest answer was no. It is now
**yes**, and the answer below is what goes in. This is an engineer's reading of the question,
not legal advice: the owner confirms it before pressing Submit, and this section is why the
submission cannot be the first place the question is read.

```
Yes. FileDO uses cryptography for two features: packing a single user-chosen file into a
password-protected .fd-sec container and opening it again, and keeping a .fdd virtual disk
container (one file holding a whole volume) encrypted under a password - or, without one,
obfuscated with a key kept in the file itself, which is not encryption - and reading it again.

It uses standard published algorithms only, from permissively licensed, widely distributed
libraries (the Go standard library and the Go project's golang.org/x/crypto). It implements no
cryptographic algorithm of its own, and provides no cryptographic service to other programs. The optional network features (a web address named in a command, another of the user's own computers reached through the OpenSSH client of Windows, device exchange and Google Drive in FileDO Commander) use standard TLS or SSH and published algorithms from the same kind of libraries and from Windows.
Both container formats are published in full, with test vectors, so the data can be read
without FileDO.

This is the ordinary ancillary use of published algorithms in a mass-market tool, not a
cryptographic product.
```

**Reach must not shrink.** The canon forbids a release that takes countries, an age rating or
a platform floor away from the previous one (INVARIANTS 2). The declaration above is made on
the way in, so it changes no country in the current listing; if Partner Center answers it by
restricting availability anywhere, the submission is stopped and the question comes back to
the owner rather than being resolved by accepting a smaller reach.

**What the Store build carries and what it does NOT carry.** Starting with FILEDO-0875 (after live Windows 11 verification in FILEDO-0874), the default Store package carries the packaged Windows 11 Explorer command (`FileDOShell.dll` under `com:SurrogateServer`): localized `File DO..` on files and folders (Unsecure entries shown only for `.fd-sec` containers) and `Open in FileDO Commander` on folders, folder backgrounds and drives (Windows 11 groups both folder verbs under `FileDO`). It **also** declares the `.fd-sec` association, so double-clicking a container opens FileDO. The verbs work from the terminal in the Store build exactly as everywhere else. It declares `.fdd` for the window only, with no mount verb, and it **cannot mount** a `.fdd` virtual disk: a packaged app can neither configure the Windows iSCSI initiator nor ask for administrator rights, so `mount`, `unmount`, `save`, `format`, `vd auto`, `vd guard` and `vd register` return class 6 there. The read path - info, verify, export, and the file-level changes - works. The listing states both the Windows 11 Explorer menu and the no-mounting limit accurately.

## Privacy policy

**Privacy policy URL** (paste into Partner Center ▸ Properties ▸ Privacy policy URL):

```
https://serzhyale.github.io/FileDO/privacy.html
```

The hosted page (`docs/privacy.html`) is the single source of truth. The Partner Center
data-collection form and the summary below are *rendered from it* - if the page changes,
re-derive them; never edit the summary on its own.

Partner Center data collection: declare **no** data collection (the author receives nothing: there is no telemetry, analytics or update check. The network is used only for a network folder, a web address named in a command, another computer or device named or set up for a command, or the optional sign-in to the user's own devices or Google Drive in FileDO Commander; the package declares no `internetClient` capability, which a full-trust app does not need).

```
FileDO collects no personal data for the author. Operational files and settings stay on
your device. It works on your device and contains no telemetry, analytics or ads. It uses the network only for what you ask or set up: to open a network folder, to check or download from an address you name in a command, to work with another computer or device you set up, and for your own linked devices or Google Drive in FileDO Commander, both optional.

What it accesses and why:
- Raw disk/device data (read and write) on the drives, folders, or shares you target -
  used only for speed testing, fake-capacity detection, wiping, and copying.
- Drive model, serial number, and interface type, read through Windows storage device queries for the `info` command and
  shown on screen only - never logged to file, never transmitted.
- The wipe and fill features intentionally overwrite/destroy data you point them at; they
  confirm before acting and never silently force drive roots, junctions, or system TEMP.
- FileDO Commander reads PATH, registered program paths, uninstall entries and installed
  Microsoft Store packages to find programs. It reads Total Commander settings files
  without writing to them when taking over settings. Commander keeps panel paths and tabs
  locally in its own settings. None of this information is sent off the PC.
- Another computer or phone you name - `--host`, `--from-host` and `--to-host` run your command
  on another computer over the Windows `ssh` client, or on an Android device over your own `adb`.
  Only what the command needs is sent, only to the machine you named, and nothing until you list a
  computer in `cli-settings.json` or connect a phone. The other computer keeps its own FileDO
  history and undo journal. FileDO stores no password.
- FileDO Commander's linked devices - linking this PC to your own devices starts Personal mode.
  Commander also joins them by itself when another of your linked programs (FileDO or Fast Media
  Sorter) runs on this PC under the same Windows account, and shows a notice with Undo. In Personal
  mode your own devices' commands run without a question and, unless Share Manager is installed,
  Commander offers all ready fixed and removable drives to your linked devices for reading AND
  writing, with secret stores blocked, until you edit that list. The listening port is open only
  while Commander is open. Strict mode, editing the list or unlinking stops it. Every incoming
  request is logged to `remote-commands.log` without argument values.

Local files it writes (they stay on your device unless you mail them yourself - see the last
item below):
- history.json and history.pending.jsonl (recent lines not yet merged into it) - a log of
  operations (time, command, target path, full command line, parameters, results), written to
  %LOCALAPPDATA%\FileDO\state\ (inside the package's own per-user storage in the Store build),
  last 1000 entries. Help and the history listing write nothing. Disable per run with the
  `nohist` (or `no_history`) flag; programs that an agent runs through FileDO (off until an
  administrator enables them) are always recorded, with recognised secrets masked.
- Written only when you use the feature, and yours to delete: %LOCALAPPDATA%\FileDO\crash.log
  (a redacted record after a window error); cli-settings.json (the computers and devices you set
  up, no passwords) and devices-probe-cache.json in the state folder; the output of agent
  sessions and background runs; and, after linking, Commander's list of offered folders, its
  access mode and the names of your linked devices.
- hash_cache.json - cached file paths, sizes, timestamps, file IDs and SHA-256 hashes that
  speed up duplicate scans, in the same %LOCALAPPDATA%\FileDO\state\ folder. No file
  contents are stored.
- The copy and check lists (skipped and damaged files, a check's resume state) - in the same
  folder, never in the folder a command was started from.
- %LOCALAPPDATA%\FileDO\runs and \reports - GUI event stream files for live UI tracking
  (kept 7 days) and structured JSON run reports (kept 30 days), swept on start.
- A revealed copy - when you open a .fd-sec container without unpacking it, its contents are
  written read-only into %LOCALAPPDATA%\FileDO\reveal, in a folder whose access list names
  your account and the system only. It is removed when you say so or when the program that
  opened it lets go; after a power loss the next FileDO start removes it. Passwords are never
  written to any of these files, and neither is the name sealed inside a container.
- vdisk-state.json and vdisk.log - the short names you gave .fdd virtual disks, their paths, what
  is mounted and a log of mounts, in the same %LOCALAPPDATA%\FileDO\state\ folder. No container
  password is written there. Outside the Store build, the block server of a mounted disk listens
  on 127.0.0.1 only: nothing leaves the device, and the container never goes to any network.
- vdisk-shared.json - the .fdd virtual disks you shared with Fast Media Sorter for Windows (the
  container path, the folder name it is shared under, the read-only and autostart marks), in the same
  state folder. No password is written there. FileDO opens no network connection for sharing: it asks
  that separate program over a local pipe, and that program - not FileDO - serves the files of an open
  disk to the devices you paired with it. An encrypted disk is unlocked on this device only; if you turn
  on autostart for one, its password is kept on the device, protected for that program, until you turn
  autostart off, stop sharing or change the password.

Commands from other programs: a script, a scheduled task or a development tool can ask the running
FileDO window to do things (for example `filedo status` or `filedo job stop`) over a local pipe that
only your own Windows account, in your own session, can reach - never the network. Every command has
one risk class: safe (changes only FileDO's own windows and runs), reads-user-data (screen content,
the clipboard, file contents or names), writes-user-data (creates, changes or deletes your files or
settings, or acts inside another program) and leaves-machine (sends anything off this computer).
Every command the running window answers is safe, except the five job commands that hand work to the
job host (job run, job start, job continue, job move and job hold): they are leaves-machine. The five
developer switches of filedo_win.exe that
write a folder you name are writes-user-data and run in their own process when you start them. A
request to the running window of any class other than safe is refused until you turn on one setting in
Settings, "Let other programs ask FileDO to work with my files, screen, clipboard or the network"; it
is off until you turn it on, and no command can change it. Console commands that a program runs itself
are not covered: an agent connected through `filedo mcp` acts with your rights, can read and write the
clipboard without that setting, and deletes and overwrites permanently.

Sending logs to the author is entirely yours to start: the About window of the GUI has a
button that packs those local log files into a zip in your TEMP folder, shows it to you in
Explorer, and opens your own mail program addressed to the author. The app never uploads
these logs, never sends mail itself, and never does this automatically - you attach the file and
press Send, or you delete the zip and nothing happens.

Data sharing: none with the author - the author receives only a mail you compose and send yourself.
Data leaves your device only when you name a network place, another computer or a device in a
command, use Commander's device or Google Drive features (on a linked PC in Personal mode your own
linked devices can reach its drives), connect an agent program (it receives what it asks for), or
send that mail. Children: no data collected.
Open source: https://github.com/SerZhyAle/FileDO
Contact: sza@ukr.net
```
