# Engineering notes

The detail behind the one-line traps in `AGENTS.md` (present on maintainer checkouts, local-only), split out of it so the rules file stays short
(SP-0122). `AGENTS.md` (when present) is the single source of truth for an agent or contributor; this file is the
reference an edit in the named area reads first: the installer and its registry shape, the code map of
`cmd/filedo`, the build and release scripts, the Store channel, the test gate in full, the GUI shell and the
site mechanics. Nothing here restates the canon.

## What the installer does (and who else writes the same keys)
FileDO's core is a CLI, but what it *installs* is a Windows program: a window opened from a shortcut, a
document type, and two Explorer verbs. The MSI (`packaging/wix/FileDO.wxs`) is where that happens, and it
is built by a plain `.\build.ps1` locally and by the release workflow on the runner - one wxs, one shape.

**Two artifacts, one package.** `FileDO-<version>-setup.exe` is a WiX Burn bundle
(`packaging/wix/FileDO-bundle.wxs`) that carries `FileDO-<version>-windows-x64.msi` inside it; both ship on
every release and the EXE is the one a person downloads. The bundle defines **no install behaviour of its
own** - its UI is the MSI's feature tree (`bal:WixInternalUIBootstrapperApplication` shows the primary
MSI's own UI and draws no wizard of its own), so a change to what is installed is a change to the wxs
and never to the bundle. It is the one FileDO entry in Apps and features, and `DisableModify="button"`
makes that entry's Uninstall/Change run the bundle in maintenance mode, where the same bootstrapper opens
the MSI's maintenance page - Change is the feature tree (SP-0030 PKG-02; the standard bootstrapper it
replaced planned nothing for an installed MSI, which is why Modify used to be disabled). `.\build.ps1 -Install` builds both and then runs the EXE on this machine - the
only switch in either script that changes the machine it runs on, which is why it is a switch and not the
default that building them is.

**What the wizard says lives in two files, not in the wxs.** `packaging/wix/FileDO.en-us.wxl` replaces
WixUI's stock sentences (which describe nothing) with text that says what FileDO is and what the install
does; `packaging/wix/banner.bmp` and `dialog.bmp` are its artwork, composed from the product's mark by
`assets/make-product-icons.ps1` with every other picture of FileDO (PRODUCT-IDENTITY; "The product's pictures"
below) and committed. Both the local build and the release workflow must pass
`-loc` and the two `-d ...Bmp` defines - a build that forgets them still succeeds and quietly ships the
stock blue dialogs. A wrong string id in the wxl is silent in the same way: the stock sentence simply
stays, so a change there is checked by reading the built MSI's `Control` table, never by trusting the
build to fail. The feature **descriptions** are in the wxs, because the Customize page shows the
description of whatever the user clicks - that is where "what is this and why would I want it" is
answered.

Five features, and the user chooses: **Main** (binaries, `PATH`, Start menu entry - `AllowAbsent="no"`),
**ExplorerIntegration**, **DiskContainerIntegration** (the `.fdd` type of SP-0004 - its icon and the Mount,
Mount read-only and Unmount verbs, all opening `filedo_win.exe`; `filedo vd register` is its second writer,
held to it by `TestRegistryParity_TheMSIAndVdRegisterWriteTheSameDiskContainerType`), **DesktopShortcut**.
Main also carries a second Start menu entry, **FileDO Disk Manager** (`filedo_win.exe --disks`): a component
of its own with its own GUID, always installed with Main and never tied to `DiskContainerIntegration`, its icon
the Disk Manager's plated one, `icons\app.disk-manager.ico` - the `content.disk-container` glyph on an accent plate,
the same picture the window and its taskbar button show - embedded in the MSI
(`TestMSIDiskManagerShortcut_HoldsItsContract` pins it; the generic mono `content.disk-container.ico` stays the
`.fdd` type's). The shell rail's row that opens the window draws the plain vocabulary glyph, like every rail row.
**FileDO Commander** (FILEDO-0508) is a fifth feature, `Commander`, a child of Main, on by default, with two
children of its own: `CommanderDesktopShortcut` (its desktop icon; an upgrade from a FileDO whose own desktop
icon was dropped does not add it) and `CommanderFolderMenu` ("Open in FileDO Commander" on `Directory`,
`Directory\Background` and `Drive`, a named verb `FileDOCommander` that is never the default, so a folder's
double-click stays Explorer's). Commander goes into a folder of its own - `ConfigurableDirectory="COMMANDERFOLDER"`
is the Customize page's Browse button, default `Program Files\FileDO Commander`, a synced folder works - with its
`schemes\`; that folder goes on the system PATH (the `filedo_commander` command) and into
`HKLM\Software\FileDO\CommanderPath`, which an upgrade or a Change reads back (AppSearch) so the choice of folder
survives, which FileDO's window reads to show its Commander rail entry and About line (`filedo_wpf/CommanderLink.vb`;
absent value and no exe beside `filedo_win.exe` = no button), and which Commander itself does not need: it finds
`filedo.exe` through `HKLM\Software\FileDO\InstallPath`. The Start menu entry **FileDO Commander** sits beside
FileDO and Disk Manager, and both shortcuts show the exe's own two-blue-panels icon; no installer pins anything.
`COMMANDER=0` (msiexec, or `setup.exe /quiet COMMANDER=0` - the bundle's one overridable variable, passed as an
`MsiProperty`) raises the three features over `INSTALLLEVEL`, so a quiet install leaves Commander out and Change can
still add it; `ADDLOCAL=Main` leaves it out as well. The finish page's **Start FileDO Commander now** (ticked,
there only on a fresh install when Install was pressed with Commander chosen; never on a major upgrade where
Restart Manager handles a running Commander, never on Change, Repair or Remove, never on a quiet install) runs `Wix4UnelevatedShellExec` of `WixToolset.Util.wixext`, pinned to the WiX tool version in
`build.ps1` and `release.yml` like the other two extensions: the setup EXE shows the MSI's wizard from Burn's
elevated process, and the stock `WixShellExec` would start Commander as administrator (research 11 section 5.1).
An update closes a running Commander through the Restart Manager; Commander saves every window's panels on the
session-ending message and registers for restart after an update only (`RegisterApplicationRestart`, no crash,
hang or reboot restart), so it comes back with the same panels and lists any FileDO run the update cut off. Each add-on
process of the same exe (`--addon-phone`) holds a never-shown top-level window that answers those messages and ends
it (`AddonCloseWindow.vb`, FILEDO-1431): a windowless process cannot be closed by the Restart Manager, which then
closes no Commander at all. The
new ids are frozen from the first release that ships them: features `Commander`, `CommanderDesktopShortcut`,
`CommanderFolderMenu`; components `CommanderEnvPath` `1db8b390-48e6-4852-a096-86ea771c3b10`,
`CommanderStartMenuShortcut` `5a093e45-dcce-419b-9e00-ca488918788f`, `CommanderDesktopShortcut`
`566648c8-3b74-448f-9489-54c9dc7d9c5d`, `CommanderFolderVerb` `71aa798c-793f-4fa7-be55-e61f20b8c783`; the
`HKLM\Software\FileDO` values `CommanderPath`, `CommanderShortcut`, `CommanderDesktopShortcut`; the verb key
`FileDOCommander` with its `FileDO.RegisteredBy` mark; the property `COMMANDER`.

The checkboxes come from `WixUI_FeatureTree`, so there is no
hand-written dialog to maintain; silent installs pick with `ADDLOCAL`. `MigrateFeatures="yes"` is what
keeps a user's choice across an upgrade, and `ARPNOMODIFY`/`ARPNOREPAIR` are deliberately *gone* - Change
and Repair are the supported way to turn the integration on and off later.

**The registry shape has two writers and they must not drift**: `packaging/wix/FileDO.wxs` (HKLM, for the
MSI) and `cmd/filedo/fdsec_register*.go` (`filedo fdsec register`, HKCU or HKLM, for the channels where no
installer runs - the portable zip, winget's `zip`+`portable` package, `go install`). Key names, labels,
command lines and the `FileDO.RegisteredBy` mark are one contract; change one file and the other changes in
the same commit. `TestRegistryParity_TheMSIAndFdsecRegisterWriteTheSameShellIntegration`
(`cmd/filedo/registry_parity_test.go`) holds them together value for value: it parses the wxs's
`ShellIntegration` group, runs the real `fdsec register -all-users` into a scratch key, and compares every
key, value name, type and data in both directions. Two things are registered and nothing else (SP-0005 9.1, as amended 2026-09-20): the
cascading `File DO..` group on all files - `*\shell\FileDO`, `SubCommands` an **empty** string, entries in
the `shell` subkey named `10Secure` .. `90Info` so the digits fix the order - and the `.fd-sec` document
type with its icon, whose open verb is exactly the group's `65UnsecureStart` entry. The document type
carries **no** verb of its own: everything a container needs is in the group, which is on every file. Every
entry ends in `--pause`, or Explorer closes the console before its output can be read. `register` also
deletes the retired `FileDO.Secure` verb and the retired `Unsecure here` verb when FileDO's mark is on
them, so an upgrade never shows both shapes.

**The per-user install record** (SIBLING-INVOCATION 0.2 rule 1, FILEDO-0567) is a separate, much smaller key:
`HKCU\Software\SZA\Programs\SerZhyAle.FileDO` with the string values `Exe` (absolute `filedo.exe`), `Channel`,
`Version` (what `filedo version` prints) and `ManifestVersion` (the commands manifest `cliVersion`). Two writers:
the MSI (component `SiblingInstallRecord`, GUID `62bd906a-c9bb-49d1-973a-18b0304c79db`, in the `FileDOFiles` group
so it is part of Main; `Channel` is the property `SIBLINGCHANNEL`, `msi` by default and `installer` from the setup
EXE's `MsiProperty`; `ForceDeleteOnUninstall` takes it back) and the first start of `filedo.exe`
(`cmd/filedo/sibling_record_windows.go`, called early in `main`, skipped for the `commands` probe and for a
development build). The first start writes `copy` (or `winget` under `Microsoft\WinGet\Packages`) for an unpackaged
copy and `msix` with the execution alias as `Exe` for a Store build; a Store build whose alias is not on disk writes
nothing. A live record naming another file is never taken over; an absent, incomplete, relative or stale one (its
`Exe` is gone) is replaced. The MSI refuses to build without `-d AppVersion=` and `-d ManifestVersion=`, which
`build.ps1` and `release.yml` pass (the second read from `docs/cli-commands.json`). The record is written for the
account that runs the install: another account's uninstall cannot reach it, which the contract accepts. Commander's
finder (`filedo_commander/ProgramFinder.vb`) is the reader: pinned path, record, `Applications\<exe>` open command,
then its older sources, and among several callable copies of a program with a verb function the highest answering
`cliVersion` wins. Section 4 of the contract (install, read, uninstall; two copies, pin) is proven at the release.

Four rules that are not style:
- **HKLM wins.** A per-user `fdsec register` stands down when the machine-wide copy is there, because both
  merge into one Explorer menu and the user would see every entry twice.
- **Removal is by mark, never by guessing.** `unregister` deletes only keys carrying `FileDO.RegisteredBy`
  and hands `.fd-sec` back to whoever owned it before. Recognising our own command line instead looks
  equivalent and is not: rename the exe and the tool either refuses to clean up after itself or deletes a
  file type somebody else owns.
- **Every menu verb, including the double-click, points at `filedo.exe`.** Each one is a single operation
  chosen before anything happens, so a console is the honest place for the password it then asks for. The
  `.fd-sec` open verb pointed at `filedo_win.exe` from SP-0005 S6 (spec 9.4) until 2026-09-22: a
  double-click opened the GUI's reveal page - a target card, a parameters card, a plan card - waiting to be
  filled in, which is not what "double-click, type the password" promises. It now runs the identical
  command line `fdsecMenuCommand` builds for `65UnsecureStart` (`fdsecOpenCommand` in fdsec_register.go),
  so the two can never drift apart on their own. Both writers still move together.
- **`DefaultIcon` needs a file on disk** - `FileDO.ico` beside the exe, staged from `assets/icon.ico` by
  both the workflow and `build.ps1`. The icon embedded in the MSI is gone once the installer is.

**The Store (MSIX) build carries the group as a packaged Explorer command, not as registry keys** (SP-0020 /
FILEDO-0873, enabled by default in FILEDO-0875 after live Windows 11 verification in FILEDO-0874). Only
`build-msix.ps1 -ExplorerCommand:$false` omits the manifest extensions and `FileDOShell.dll` for local tests;
the default build (and `release.ps1`) ships all three COM classes and five verbs (`*`, `Directory` x2,
`Directory\Background`, and `Drive` via `desktop10:ItemType`), and the packed-manifest check asserts whichever
shape was built. `shellext/FileDOShell.cpp` is the product's **third codebase**: a native C++
`IExplorerCommand`, one COM class, static CRT, importing `kernel32` and `ole32` only (`shellext/build-shellext.ps1`
fails the build on any other import), declared in `msix/AppxManifest.xml` through
`desktop4:FileExplorerContextMenus` on `Type="*"` and hosted by a COM surrogate (`com:SurrogateServer`), so it runs
in a `dllhost.exe` and a fault in it never takes Explorer down. It is the only way to the Windows 11 first-level
menu. Four rules that are not style:
- **It does nothing but hand a path to `filedo.exe`**, the one beside it in the package - no file I/O, no state,
  `GetState` always enabled. It is called on every right-click.
- **Its menu is `fdsecMenuItems`, entry for entry.** The table between `BEGIN/END MENU TABLE` in the .cpp is read
  by `TestShellExtMenuMatchesClassic` (`cmd/filedo/shellext_contract_test.go`): key, label, arguments, separators,
  the `--pause --no-history` suffix and the group label. That makes **three writers** of the one menu - the wxs,
  `fdsec_register*.go`, and the .cpp - and all three change in the same commit.
- **The CLSID `7B369FE8-B2BC-41EA-AA71-5427ACAD6E8E` is an anchor** and lives in three places (the verb, the COM
  class, the .cpp); `TestShellExtClsidAgrees` and `build-msix.ps1`'s packed-manifest check both hold them together.
- **The classic copy yields to the package** (SP-0020 D3): a per-user `fdsec register` stands down when
  `GetPackagesByPackageFamily` finds either FileDO family (`fdsecPackagedMenuFamilies` - the Store PFN and the
  local-test one, both derived from their identities by `TestPackagedMenuFamiliesMatchTheIdentities`);
  `-all-users` still writes, because the package is per-user, and says this account sees both. Tests pin the
  answer with `FILEDO_FDSEC_PACKAGED_MENU=0|1`, because a sideloaded test package on the developer's machine
  would otherwise make every registration test stand down.

Both the Store MSIX (`SZA.FileDO`) and the desktop MSI / setup EXE (`FileDOShellSparse.msix`, identity
`SZA.FileDO.DesktopShell`, unsigned sparse package with elevated per-user registration and classic HKLM
fallback) ship `FileDOShell.dll` (FILEDO-0880..FILEDO-0882); winget and the portable zip keep classic
registration only, which on Windows 11 lives under "Show more options". `.fdd` mount verbs stay classic on
the MSI/setup EXE as well. Building the MSIX or the desktop installer therefore needs the Visual Studio C++
x64 tools (`Microsoft.VisualStudio.Component.VC.Tools.x86.x64`).

### The installer rule in short (moved from `AGENTS.md`)
- **Installer and Explorer menu** ("What the installer does"): the `File DO..` menu has **three writers** -
  `packaging/wix/FileDO.wxs`, `cmd/filedo/fdsec_register*.go`, `shellext/FileDOShell.cpp` - and they change in
  one commit; `registry_parity_test.go` and `shellext_contract_test.go` hold them together. Component GUIDs,
  the CLSID, the bundle `UpgradeCode`, `FileDO.RegisteredBy`-marked removal and HKLM-wins are anchors.

## Code map (`cmd/filedo`)
The main CLI has **two dispatch layers**, and they are the thing that costs an hour to rediscover.

1. **Verb dispatch** - `dispatchLine` (`dispatch.go`) is the **one** verb switch, and both entry points
   call it: `main()` with the command line, and the `from`/`batch` path (`batch.go`) with each line of a
   `.lst` through the thin `executeInternalCommand`. `verbOf` maps an alias of the `list_of_flags_for_*`
   slices (`copy`/`cp`, `cd`/`check-duplicates`, ..) to its canonical verb; when the first word is not a
   verb, `classifyTarget` decides `device`/`folder`/`file`/`network` (only an ASCII letter with an
   optional `:`, `:\` or `:/` is a device; `\\` and `//` are shares; `\\?\X:\..` and `\\.\X:` name the
   local path; `.` is a folder). A new verb is **two edits**: its alias slice (plus `list_of_flags_for_all`)
   and its entry in `verbOf` with a case in `dispatchLine`. Until SP-0024 (CLI-30) there were two copies of
   the switch and they drifted; there is nothing left to drift. A batch line is never run as an external
   program, a batch file that includes itself is refused, and no line starts after a stop.
2. **Target dispatch** - only the four target verbs go on to `runGenericCommand` (`command_handlers.go`),
   which picks `DeviceHandler`/`FolderHandler`/`NetworkHandler`/`FileHandler` behind the `CommandHandler`
   interface. Sub-operations there are matched by **positional string compare** on `cmd.Arg(1)` (`speed`,
   `fill`, `test`, `clean`, `cd`, ..); the `flag.FlagSet` defines no options and is parsed after a `--`, so
   a target starting with a dash is a target. `copy`/`compare`/`check` never reach this layer - they are
   two-path verbs of `dispatchLine`.

`effectiveTarget` (`sysdrive_windows.go`) is the single choke point for the system drive: `speed`/`fill`/
`test` on the root of the volume holding Windows - in any spelling, resolved by the filesystem, never by
comparing text - go through the confirming redirect to `%TEMP%\FileDO_Operations`, and `clean` there
cleans that folder. A folder below the root is the user's explicit choice and is not redirected.

**The MCP server** (FILEDO-1001, `mcp_server.go`, `mcp_run_windows.go`) is a third entry, not a verb: `main()`
takes exactly `filedo mcp` before the banner, history and events (a folder of that name is `.\mcp` or `mcp info`).
It speaks JSON-RPC on stdin/stdout, one message per line, in the `initialize` form (2025-11-25) and the current
one (2026-07-28, version in `params._meta`). An answer goes twice, as `structuredContent` and as its text in `content`; a script client sets
`_meta["filedo/answerOnce"]: true` on a call and gets a one-line text instead (FILEDO-1637), except with `isError`.
`initialize` and `server/discover` name the key in `capabilities.experimental`; `engine serve` sends one frame and needs
no such key. `engine serve` NDJSON call frames deliberately carry no per-call secret environment variables
(FILEDO-1800): password operations (`pe:<VAR>`) stay on Tier A one-shot child processes so secrets never enter
resident pipes, JSON buffers, or long-lived heap. A call is a child `filedo --json --stop-file <tmp> ..` with no
stdin and at most 8 at once, because the run state belongs to one process; only the pure reads `exists` and
`processes` (not its `modules` and `threads`) are answered inside the server, and so is a clean `list` of one
local folder at depth 1 (FILEDO-1634, `list_session.go`, also in `engine serve`): a fixed drive, no reparse point
on the way, at most 1,000 entries; anything else, every error included, is a child. The same rule holds for
`read_text`, `file_info` and `checksum` of a small file (FILEDO-1604, FILEDO-1636, `session_file.go`, one code for
`filedo mcp` and `engine serve`): at most 1 MiB read of a file and 4 MiB of a call; programs, folders, `--expect`
and `--write` are a child, and a panic is left to one too. `archive extract` of named entries with `--text` or `--base64`
(`read_archive` in `filedo mcp`, FILEDO-1662, `archive_session.go`) has the same limits for the bytes it unpacks, and an
archive over 4 MiB is a child, because opening reads the whole list of entries; `read_archive` always carries one of the
two flags, so it cannot write. Such a call leaves no history entry. Children are started ahead
(`mcp_spare_windows.go`): two while working, one after 90 s without a child at work, none after 15 minutes
(FILEDO-1556). The server joins a kill-on-close job
object first, so no child outlives it. Its functions are the allow list `mcpFuncs` (`mcp_tools.go`,
FILEDO-1002): command, path targets and parameter ids; types and texts come from `command-help.json`, and a
parameter outside the row is -32602. A path is made absolute and every other value is glued to its flag
(`--name=<v>`), so no value becomes an option, and a raw device path is refused;
`permanent`, `no-undo`, wiping and disk operations are never in a row. `list` takes `links` and `exclude-hidden` as
the command does (FILEDO-1635); a caller finds them in its schema. Not in `catalog/commands.json` on purpose
until it has proved itself.

**`run_script`** (FILEDO-1905, `mcp_script.go`) is the one MCP function that starts a program that is not FileDO: a
project script by the action name the owner approved. The list and its switch are under
`HKLM\Software\FileDO\McpScripts`; `scripts/mcp-scripts.ps1` edits them elevated, and Go code must only read them.
It is not in `mcpFuncs`: `tools/list` shows it only while the switch is on, `tools/call` always knows it, so a call with
the switch off gets `switch-off`. Every refusal is made in `mcpScriptPlan`, before a process exists; arguments go to
`pwsh -File` as an array. Each start is in the history, also with `filedo mcp nohist`. Never add a parameter that takes
a path, a program or a command text: `run` stays out of MCP. The canon's lease and lock scripts take the caller for
another session when the server has no session id; pass the `-Handoff` file they print.

**Call statistics** (`callstat/`, `scripts/call-statistics.ps1`) show where the time of a call goes: one local JSON
line per `filedo` call and per `filedoserv` question, stages, waits and stack samples included. Off unless the PC
switched it on with `call-statistics.ps1 on`. Mark a new stage with `callstat.Start`, flush with `callstat.Sync`;
a word the command catalog does not know is never recorded, because it can be a name or a password. A hosted
call is measured too, on purpose (FILEDO-1645): `FILEDO_STATE_DIR` does not move the lines, so one switch shows
every call of the PC and `report` reads one folder. A host opts its child out with `FILEDO_CALL_STATISTICS=0` or
moves the lines with `FILEDO_CALL_STATISTICS_DIR`.

**The start of `filedo.exe` is paid by every call**, and scripts make thousands (FILEDO-1182). So nothing at package level
compiles a pattern (`newLazyRegexp`), reads a file or loads a library; a value of the registry that every start needs is
read with `regread/`, not with the registry package, which loads `advapi32.dll` (about 1 ms); a state file read at every
start is plain lines, not JSON.

**How long a small call takes is gated** (FILEDO-1638): `tests\check-speed-budget.ps1` times one-shot `exists`,
`read-text` and `list` beside `cmd /c exit`, and the reads, lists, facts, hash, processes and small write of one
`filedo mcp` and one `filedo engine serve` session beside their native equivalents, in alternating order
(`tests\speedgate`, budgets in `tests\speed-budget.json`). A session limit grows with the control of the same run;
unstable control rows give `INCONCLUSIVE` (exit 2). `-Short` takes a few seconds, on the real host only; the full
form runs in `release.ps1` before the tag. `-ProveFailure` shows that a 20 ms delay in the session read (build tag
`speedproof`) is refused. A new in-process answer lowers its row's budget to what it now measures.

**FileDO as the engine of other programs** (FILEDO-1568, `WINDOWS-FILE-ENGINE`) is held by two checks.
`tests\prove-engine-serve.ps1` drives a real `filedo.exe` through `engineclient` (1,000 calls in one session, a stopped
copy, a busy file, undo, a killed child, the person's history untouched); run it when `engine serve` or `engineclient`
changes, and `release.ps1` runs it on the shipped file before the tag. `cmd/filedo/engine_compat_test.go` refuses a
published command, option, answer key or exit code that is gone within one `cliVersion` MAJOR; its baseline takes the
new names at step 9 of a release, so an unreleased name may still be renamed and a released one may not.

**Shared mechanisms every verb uses** (SP-0023 themes; build on them, never beside them):
- **Stop** - `interrupt.go`. State is read through atomics, cleanups run outside the lock after the
  context is cancelled, and `AddCleanup` returns the function that unregisters it: a per-item
  registration is removed when its item completes. A graceful stop is observed by the operation itself
  (`runStopRequested()`, the context, `fdsec.WithStop`); interrupt cleanups that touch files act only on a
  forced exit (`IsForceExit()`), so they never race an operation that still owns the handle.
- **Path identity** - root package `fsx/` (`fsx.IdentityOf`, `SameFile`, `Resolve`, `Overlap`,
  `IsVolumeRoot`): final path, volume, volume serial + file ID. "Same file", "inside", "a root" and "the
  system drive" are decided here and never on strings.
- **Atomic writes** - `fsx.CreatePartial`/`Commit` and `fsx.RenameNoReplace`: `<name>.filedo-partial`,
  flushed, timed, renamed with **no replace**. Go's `os.Rename` on Windows replaces its target, so it is
  never the final step for user data.
- **Error classes** - `errclass_windows.go`: environmental errors (access denied, write-protected, not
  ready, disk full, sharing violation, network gone) are "could not verify"; only device-level I/O errors
  may become a defect (`ioJudgement`).
- **Listing rules** - root package `inspectrule/` (no Windows call, no output): what counts, name match,
  filters and order of `list` and `sizes`; a second source of their answer uses it, never a copy.
- **Index client** - `cmd/filedo/index_client_windows.go`: `list` and `sizes` ask filedoserv over `servwire/`
  and walk on anything else (no service, failed server check, refusal, cut answer, 10 s), saying nothing.
  Only the gathering differs; `--full-walk` never asks, `list --exclude-*` always walks. A new test of these two
  commands never reaches the installed service (the test `init` replaces `askIndexService`).
- **Volume index** - root package `diskindex/` (no Windows call): folders with totals and files in memory,
  changed folder by folder, answers `sizes` and `list` by `inspectrule`, saved with a checksum; the caller
  locks (filedoserv, FILEDO-0983).
- **Volume access** - root package `diskvolume/`: which volumes are indexed, listing by ID with a table of
  security descriptors, the change journal (also without administrator rights), a stoppable walker and
  `AccessCheck` for a caller's token. No volume handle outlives a call; `RaiseJournal` is never called by a
  test. An input buffer of `DeviceIoControl` is made of `uint64`: an unaligned one is refused (FILEDO-1006).
- **Volume follower** - root package `diskfollow/`: keeps one volume's index true (`filling`, `ready`, `behind`,
  `failed`). An answer first reads the journal to its end; a change it cannot account for means a new walk. A listing
  can hold a stale size (open file, hard link), so such files are read by ID and laid over every listing. It reaches
  the disk through an interface, so its tests run on a volume in memory (FILEDO-1007).
- **Service channel** - root package `servwire/`: request and answer types, protocol number, pipe server and
  client of `filedoserv`. One line each way, a closed list of operations - all reads but `vm-change`, a Hyper-V
  guest's state (FILEDO-1440) - and no command line. The client sends
  nothing until the pipe's server process is the `FileDOServ` service's, and dials with identification level: the
  `go-winio` default is anonymous, which gives the server no caller token (FILEDO-1008).
- **Process watch** - root package `syswatch/`: process starts and ends from a private system-logger session,
  masked by `cmdmask/` before a line is made; lost events and a session ended from outside are reported as lost
  time. Its live test skips without administrator rights: run it elevated (FILEDO-1024).
- **History store** - root package `histstore/` (no Windows call, the clock passed in): the lines of the service's
  history, segments `<stream>-<start ms>.jsonl[.gz]` whose file time is their latest line, coverage and gaps,
  14 days and 500 MB (FILEDO-1023; design in `PLAN/FILEDO-0984_filedoserv-event-history/design.md`).
- **Service program** - `cmd/filedoserv/` (root module), see "filedoserv" below (FILEDO-1009).
- **Size looks** - root package `sizehist/`: what `filedo sizes` kept of earlier looks (folders to three levels
  and their sizes, no file names; the last 10 and one a month, one folder of looks per root and volume serial
  under `statedir`) and the comparison of two of them. A folder the two looks did not read alike is never
  reported as shrunk or grown by that difference (FILEDO-0954).
- **Runtime state** - root package `statedir/`: everything the CLI writes for itself (history.json, the
  copy skip list, check's lists and state, the hash cache) lives in `%LOCALAPPDATA%\FileDO\state\`, with a
  one-time import of a legacy copy from the current directory or beside the exe (copied, never moved).
  `FILEDO_STATE_DIR` moves it and is the tests' seam (an overridden state root imports nothing unless
  `FILEDO_STATE_LEGACY=1` is set); the black-box harness points it at each test's
  working directory. history.json is written under a lock, atomically, only by a run that did something,
  and a file that does not parse is kept as `history.json.corrupt-<time>`. A run with an undo id writes it at
  once; any other run only appends a line to `history.pending.jsonl` beside it, without a flush, and a later run
  folds the lines in once they are 10 s old or 512 KiB. Read the history through `readMergedHistory`, and make
  a check of what a run recorded look in both files.
- **Shared install folder** - copy and mkdir can use the directory FileDO runs from. Their
  creation guards keep the executable, deployed companions and install-side runtime files
  protected. Delete, wipe and mirror still use the existing protection for the whole folder.
- **Windows state queries** (FILEDO-0959) - `query path|env|apps|registry|services|tasks|events`, the richer `query devices`
  and `wait --device`, one file per subject (`query_*_windows.go`) over native interfaces, never PowerShell. The shared
  convention is `query_args_windows.go`: `--match` is a part of a name; nothing found is exit 0 with an empty list, while
  "not there" is 11 and "denied" is 12, never an empty list; a value whose name or shape announces a secret is masked
  (`cmdmask`, plus "key" as its own word) unless `--reveal` is given. A new option that takes a value goes into
  `queryValueOptions`, or `nohist` after it is swallowed. The registry's Store package list keeps old versions, so
  `GetPackagesByPackageFamily` decides what is installed. A partial device list never proves an absence.
- **Supervised run** (FILEDO-1077) - `run_cmd.go` over the `supervise` package: `run -- <program>` keeps a log, time
  and silence limits and the whole process tree in a job object; `--detach` (never `--background`, which is a run
  mode) gives a run number for `run status|wait|cancel|list`. Local only: not an app command, not an MCP tool, not
  queueable. Records and FileDO-owned logs expire after 14 days.
- **Hyper-V guests** (FILEDO-0362) - `vm_hyperv_windows.go`: `query vm` and `vm start|stop|save|restart|resume` go through the Hyper-V
  PowerShell module over `vdPowerShellCtx`; a guest name travels only as `psDataExpr`, matched with `-ieq`, never
  `-Name` (it takes wildcards). The state changes are refused (exit 12, reason `switch-off`) before any script runs unless
  the owner's Settings switch (`HKCU\Software\FileDO`, `ShellCommandsRestricted` = 1) is on: the CLI only reads it, an
  agent never turns it on. When Hyper-V refuses `query vm` for lack of rights, the list comes from `filedoserv`
  (operation `vms`, FILEDO-1107: an administrator question, noted and switched off with the others; `hvguests.Read`
  asks Hyper-V's WMI classes, about 0.1 s against over 3 s for the script (FILEDO-1558), and runs the script when
  WMI fails or the order of disks or addresses is not certain; nothing is kept between questions; no name travels to
  the service for the list). A state change Hyper-V refuses goes to it as `vm-change`
  (FILEDO-1440): guest name, change and wait; the script is `hvguests.ChangeScript`, the one the client runs. The
  service reads the switch of the calling account itself (`HKU\<sid>`, refusal `not-allowed`) - the client's check can
  be skipped by writing to the pipe - is off with `--no-admin-queries`, writes `vm-<change> asked` before it acts (no
  line, no change) and `answered|failed` after, never the guest's name. A request that was sent and got no answer is
  exit 2 "may have changed", never "permission". `Restart-VM` cuts power, so only `vm restart --force` runs it. A stop is the guest's own shutdown (`Stop-VM` with no `-Force` or `-TurnOff`), never a power cut.

**The verdict and the exit code have one site, and it is `outcome.go`.** A verb never writes an exit code
and never emits a `result`: it *records* - `beginRun` when it starts, `runStep` per phase, `runDefect`
when it judges its target and finds it wanting, `runFailure` when it could not judge at all, `runNumber`
for a measurement. `finishRun`, deferred once in `main()` ahead of the history flush, turns what was
recorded into exactly one `result` event and exactly one code: **0** passed or done, **1** ran and found a
defect, **2** unclassified failure, **10** usage, **11** unavailable target, **12** permission, **13** insufficient resources, **14** hardware I/O, **15** network failure, **16** caller stop (CLI-EVENT-STREAM rule 11). The container verbs keep the separate
classes of `FDSEC-BEHAVIOUR` 7.1 - `finishRun` leaves `fdsecExitCode` alone and only maps it to a verdict,
which is the seam rule 12 bridges. The class of a failure is read from the error's **type** (`failureExitCode`:
errno, `os.ErrNotExist`, `fileduplicates.UsageError`, `errFdsecUsage`) and never from its wording; where no type
says it, the producer marks it - `exitClassf(10, ..)` for the words of the command line, `preRunError` for the
look for the target (a device-level errno met there is 11, the same errno inside an I/O stays 14), and
`causeKeeper` for a sweep that ends in one summary sentence (`check`, `compare`, the copy stats): the first
specific class of the errors behind it wins over a plain 2. Two consequences bind an edit here: an error that is a *judgement*
about the target must be wrapped with `defectf` or it reports as "could not judge", and a branch that
prints an error and returns must reach `reportOpError`/`reportRunError` or the run silently exits 0 -
which is exactly what every branch did before SP-0010.

**The fake-capacity engine exists once** (SP-0026 retired the `capacitytest/` near-copy, whose writer the
verifier could not read). The driver is `main_types.go`: interface `FakeCapacityTester`,
`runGenericFakeCapacityTest` and the `verify*` family; `DeviceTester` (`device_windows.go`),
`FolderTester` (`folder.go`) and `NetworkTester` (`network_windows.go`) implement it and differ only in how
they reach the target. The test-file format is `capacity_format.go`, the one writer and the unbuffered
read-back `capacity_io_windows.go`, the plan arithmetic `capacity_plan.go`, and `fill` / `fill verify` /
`clean` for all three target kinds `capacity_fill_windows.go`. Every tester and every fill writes through
the same writer, so the verifier always reads what it was written for. The companion `filedo_test.exe`
still carries an old copy (SP-0028 COMP-02).

Detection rests on three independent signals - keep all three: header == footer (`FILEDO_TEST2 <name>
<run nonce> <size> <ts>`); a body that names its file, its run and its offset - every 4 KiB block starts
`F<seq>_<nonce>_<block>` and the rest is xorshift output keyed by the same three - so a controller that
aliases block ranges, returns another address's data or an earlier run's leftovers is caught at any
offset, and a compressing or deduplicating target cannot shrink the body; and write speed staying within
0.1x..10x of the 3-file baseline. Every read-back opens with `FILE_FLAG_NO_BUFFERING` (`openForVerify`),
file 1 is re-verified after *every* write, and a final pass re-reads every file before a PASS. A speed
anomaly alone is never a verdict: it re-reads every file written so far, and only data that does not read
back - or a device-class I/O error from the shared classifier - is a defect; an environmental error
(access denied, write protection, a vanished device or share, a full disk) is "could not verify". On a
defect the test files are deliberately **kept, never cleaned up** - they are the evidence for the
estimated-real-capacity report - and a stop removes them whenever it comes. `clean` removes only files
with a FileDO name *and* FileDO content, lists them and asks (`--yes` skips the question); `fill verify`
still reads the old `FILEDO_TEST_<name>_<ts>` header for one release and names it as the weaker check.
The in-process tests stub the volume through `diskSpaceQuery` and `capacityVolumeFacts`; the black-box
ones cap the free space the capacity verbs believe in with `FILEDO_TEST_FREE_BYTES`, which can only ever
make a run write less.

**Secret files (`fdsec`) are a third shape.** The format core is the root package `fdsec/` (pack, unpack,
KDF, AEAD, the sealed metadata; `FDSEC-FORMAT.md`, in the shared contracts folder outside git, is its
on-disk contract - see "External contracts" below). The
command surface is `cmd/filedo/fdsec_cmd.go`, and it does **not** go through `runGenericCommand`: that
function probes the target with `os.Stat` first, and a mask target (`*.txt secure`) never passes the
probe. Instead `fdsecDispatchTarget` runs ahead of the probe, called from both `main()` and
`executeInternalCommand()` - one function, so the interactive and the batch paths cannot drift. The
verb-first `fdsec info|verify` command did take the four edits of layer 1. Two rules here are not style:
every credential-bearing surface passes through `redactCredentialArgs` (`fdsec_redact.go`) before it is
written or echoed, and nothing is removed before `PackFile`/`Unpack` has verified the bytes end to end.

**A folder is a target too** (SP-0009, FDSEC-FORMAT suite 3): `secure` on a folder packs the whole tree
into one container (`fdsec.ScanTree` + `PackTreeFile`), and `unsecure` restores it through
`cmd/filedo/fdsec_tree.go`. `fdsec.Open` is the one key derivation that learns which suite a container
holds; `Unpack` refuses a folder container with `ErrTreeContainer`, which is how `reveal` and `unsecure
start` refuse it. Three rules there are not style: the walk refuses a reparse point anywhere in the tree
(the caller passes `hasReparsePoint`, so there is one classification); a restore goes into a fresh
`.fdsec-restore-*` folder beside the destination and is renamed into place only when every file verified,
never merged into an existing folder; and `del`/`wipe` of the original tree re-walk it first and touch
nothing if it changed since the pack, then remove entry by entry from the manifest - never a recursive
delete.

**Suite 2, the quiet suite** (SP-0019, FDSEC-FORMAT section 18), is the third shape and the only one
chosen by an option: `secure suite2` writes it, the default stays suite 1 (`fdsec/suite2.go`,
`PackFileSuite2`). It has no head at all - salt, nonce, then XChaCha20-Poly1305 frames of 64 KiB under a
pepper-folded Argon2id key - so `fdsec.Open` finds it by opening in a fixed order: the suite-1/3 head
first, suite 2's try-list only when that head does not authenticate. Three rules there are not style: a
refusal from an authenticated suite-1 head (damaged, unsupported) never falls through to suite 2; the
pepper and every pinned try-list entry are frozen for the life of every file written under them
(`TestVectors_Suite2` fails if either drifts, and a new profile is appended, never swapped in); and
`ScreenLength` must accept any length a suite-2 file can have, because suite 2 has no cluster rule. The
tests lower the try-list through the `suite2Profiles` seam, the same kind as `activeProfile`.

A container carries **no marker of any kind** - no magic, no version in the clear, nothing a scanner can
read (`FDSEC-FORMAT.md` sections 4, 13.4). Three consequences bind every edit here. The password is
needed before anything can be read, so `fdsec info` takes one like every other verb. Screening a file
without the password can only ever be the length test of `fdsec.ScreenLength`, never a look at its bytes.
And "wrong password", "not a container" and "damaged head" are one outcome: a message that names only one
of the three is a bug, not a wording choice. The KDF work factor lives in the format version, not in the
file, for the same reason - the mask has to be derived before the head can be read; `fdsec`'s tests lower
it through the `activeProfile` seam, and `TestVectors_Suite1` puts the real one back. A wrong password
therefore pays suite 1's derivation and suite 2's - about 0.3 s on the owner's machine, 1.2 s on one core
(the SP-0019 D3 measurement: `FDSEC_MEASURE_SUITE2=1 go test ./fdsec -run TestMeasure_Suite2Profile -v`).

**The reveal (`cmd/filedo/fdsec_reveal*.go`) is where the plaintext lives, so it has rules of its own.**
It copies the original into `%LOCALAPPDATA%\FileDO\reveal\<random>\`, a directory created with an access
list naming this user and SYSTEM only and inheritance off - the repository's only security-descriptor
code. Three things there are load-bearing and each has a test that fails loudly if it is undone:
- **A sweep runs at the top of `main()`, before argument dispatch**, and removes leftover sandboxes; a
  live reveal holds `<sandbox>.lock` open exclusively and is stepped around. The lock is taken *before*
  the sandbox directory exists, or a concurrently starting FileDO would delete a reveal about to be used.
- **The sealed true name is never trusted and never logged, and two questions about it stay apart**
  (FDSEC-FORMAT 1.6 sections 20, 22 and 23, FDSEC-BEHAVIOUR 1.8 sections 18 to 20). *Does the format accept it?*
  `fdsec.ValidateName`, called by every reader of every suite and again by `fdsecSandboxName`: bytes that
  are not UTF-8 (the reader never turns one into U+FFFD and creates a file), a name that is not in NFC (the
  writers normalise before they seal, a reader never does), a path
  separator, a colon, a wildcard, a control character, a reserved device name (by its stem, so `nul.txt`
  too), or a trailing dot or space
  is damage - that last one because Windows drops it, so `invoice.exe ` would land as `invoice.exe` while
  the extension check saw something that is on no list. Refused, never sanitised. *Can this destination
  create it?* The four characters `"` `<` `>` `|` are **valid** in an authenticated name - in no suite
  are they damage - and Windows cannot create them, nor a name over 255 UTF-16 units. That is a destination
  failure, decided where the name becomes a file name: `fdsecDestinationNameCheck`, reached before the
  first byte is written through `fdsec.WithNameCheck` (unsecure, reveal, `unsecure start`, a folder
  container's root and every component of its entries), ends the restore with exit 5, one sentence that
  names the rule and never the name, nothing written and the container untouched. It must never be a
  class-4 error: calling a readable container damaged is the mistake this split exists to prevent. The
  refusal also carries the closed token `destination-name` (`fdsecReasonDestinationName`): one stderr line
  `reason=destination-name` after the error line (`reportFdsecError`) and `details.reason` on the error
  finding (`runFailure`), so a wrapper or a window with no console says why without parsing a sentence;
  nothing else may write it, and a format refusal (class 4) never does.
  `rename` and an exact `to <path>` do not use the sealed name and are the way out; a name inside a
  folder container has none. And the name goes to the screen only: `history.json` records the sandbox
  directory, because the name is the thing the format exists to hide. The tests that hold this:
  `fdsec_reveal_name_test.go` (what the format refuses), `fdsec_destname_test.go` and
  `fdsec_destname_cli_test.go` (the destination, per verb and suite), `fdsec/names_test.go` (the three
  suites) and `TestVectors_Names` (the generated boundary set in `fdsec/testdata/vectors/names/`).
- **Executable and script types are extracted and never handed to the shell** (safety invariant 7), and a
  reveal takes exactly one container - never a mask, because a batch of plaintext copies is the shape of
  malware staging.

**`fdsec list` and `fdsec extract`** (FILEDO-0442, `fdsec_entries.go`, `fdsec/entries.go`) read the manifest
and single entry streams without a format change. Neither takes `p:` or a bare password, `--entry` values are
redacted like passwords (an entry path is sealed metadata), and `--temp` extracts into a third prefix under
the same root, `ex-`, held until the stop file or Enter, removed recursively, and swept at the next start. The
run announces the folder with a `note` event, `Temporary folder ready: <dir>`.

**`unsecure start` borrows that same sandbox** (SP-0008, 2026-09-22) - the "Unsecure and start" menu entry
and the `.fd-sec` double-click. It restores into `%LOCALAPPDATA%\FileDO\reveal\us-<random>\` instead of
beside the container, screens the sealed name through the same `fdsecSandboxName`, logs the directory and
never the name, and makes **one** best-effort removal when the `--pause` wait ends (`fdsec_start.go`, and
`addAfterConsoleHold` in `main.go`; with no console to hold, the attempt follows the launch call). Four
things there are load-bearing:
- **Two prefixes now live under that root and the startup sweep knows both**: `rv-` is reveal's read-only,
  untrusted-marked, never-executable copy; `us-` is the user's own file with none of those protections, so
  a leftover says which contract it was made under without being opened.
- **The removal is allowed to fail.** A handler still holding the file refuses the unlink, the failure goes
  to stderr, the lock is released anyway, and the next start's sweep is what reclaims it. There is no
  polling loop and no prompt - that is the trade the owner chose over reveal's three mechanisms.
- **A named destination keeps the old behaviour.** `here` and `to` are the user asking for a permanent file
  where they said, so those restore exactly as before; only the default location moved.
- **`start del` is refused** as a usage error: a copy the end of the run takes away plus a deleted container
  is neither, and the refusal names `to <dest> start del`, which is the form that keeps the file.

**The reveal's second lifetime mechanism has two shapes, and which one exists depends on the caller.** A
console gets the Enter prompt. A caller that passed `--stop-file` - the GUI always does - gets the same
mechanism over a machine channel: the page's "remove the copy now" button writes the stop file, the global
interrupt handler notices it, and the caller's cleanup removes the sandbox. `machineStopChannel` in
`main.go` is what tells a reveal that such a window exists, and it matters more than it looks: without it
`fdsecAwaitDone` falls into the branch where hold-and-watch decides alone, which for a handler that never
locks the file (the packaged Notepad, Explorer's zip view) means deleting a copy that is open on screen
ten seconds after it opened.

**Nothing this feature adds may be spelled `secret`.** `.gitignore` carries `*secret*` as a secrets guard,
so a file with that word in its path is written, built, rendered - and silently never committed. It has
caught a site page once already. Every path here is spelled `fdsec` or `fd-sec`, source and docs alike;
check a new one with `git check-ignore -v <path>` rather than with a `git status` that says nothing.

**The shell's password never reaches a command line.** `JobView` passes `pe:FILEDO_SHELL_CRED` and sets
that variable on the child process alone, so the process list, the run report and `history.json` see a
variable name. `filedo.exe` removes the variable from its own environment the moment it reads it, so the
program a reveal or `unsecure start` launches never inherits the password, and a `pe:` naming an unset or
empty variable is a usage error - never an empty password (SP-0025 FDSEC-07, FDSEC-19).
Four more rules from SP-0025 bind the container verbs: a final rename never replaces what it finds
(`fdsec.ErrExists` sends the collision rule round again); "overwrite" replaces the old destination only
through that final rename, after the new bytes verified (`fdsec.AllowReplace`); a stop ends a pack or an
unpack at a chunk boundary (`fdsec.WithStop`) and nothing is deleted, wiped or launched after one; and
the original is compared with its pre-pack snapshot (size, time, file ID) immediately before it is
removed. `cmd/filedo/fdsec_surfaces_test.go` asserts the credential rule structurally, along with the rest of the
ship-together surface set - the four claims in every README locale, the site guide in all three authored
locales plus its sitemap row, and all of the shell's fdsec strings in all five locale tables.

Tests use three seams, all honest about what they suppress: `FILEDO_FDSEC_NO_LAUNCH=1` skips only the
hand-off to the real registered handler, `FILEDO_FDSEC_REVEAL_ROOT` moves the sandbox root out of the
developer's profile, and `FILEDO_FDSEC_REG_ROOT` points `fdsec register` at a scratch key under HKCU
instead of `Software\Classes`, so the registration tests exercise the shipped code path without touching
the machine's own shell. None of them weakens what it moves: the access list is applied wherever the
sandbox root is, and the key names, labels and ownership checks are the real ones wherever they are written.
The `fdsec` package adds two of its own, in code rather than in the environment: `randSource` for fixed
randomness and `activeProfile` for the KDF work factor. Both are test-only by convention, and a container
written under a lowered profile opens only under that same profile - which is why no shipped path assigns
either one.

**Shared packages are main-module only.** `fileduplicates/`, `helpers/`, `fsx/` and `statedir/` are
imported as `filedo/...` and are reachable only from the root module (`cmd/filedo` and each other). The
three companion binaries are separate
modules (`filedo_check`, `filedo_fill`, `filedo_test`) with no `replace` back to the root, so whatever
they need is copy-pasted into their own directory - that duplication is structural, not an oversight.
Since SP-0028 (option A) they are **thin launchers** and carry no engine: each maps its own command
line onto `filedo.exe`'s (`filedo_fill D: 500` runs `filedo D: fill 500`) and runs the `filedo.exe` in
its own folder - its path resolved through symlinks for winget's `Links`, never the current folder or
`PATH` - with the console inherited, ending with that exit code. A fill, test or check fix therefore
lands in `cmd/filedo` only. What the three share is `launcher.go` and its two test files, identical in
every module and held together by `TestSharedFilesMatchTheOtherCompanions`.

### Saved chains (`chain_cmd.go`, `chain_saved.go`, FILEDO-0427)
A saved chain is an ordinary `chain --file` definition (text lines or JSON). `chain --items-from <list>` hands
it a selection: `{items}` in a step is the list file's path (`archive --items-from {items} to D:\Packs`).
Before step 1 the chain names every step its undo cannot reverse (`data.notUndoable`, one `note` event each);
`chainStepUndoGap` names any verb it does not know, so **a new undoable verb needs a case there**. A plain
`archive` step records the zip it made (`archive-create` run) only when every later step is undoable, and undo
keeps that zip when one of its sources is gone. A step that moves or deletes carries its own `--yes`.

### Process search, tree, top consumers and safe stop (FILEDO-0951 / FILEDO-1102..1104)
- `query processes` (`cmd/filedo/query_inventory_windows.go`, `cmd/filedo/query_cmd_windows.go`) builds on
  `procinfo` (`Snapshot`, `BuildTree`, `TopProcesses`): keeps existing `--name`, `--pid`, `--details`, `--json`
  and `mcp_tools.go` two-word invocation unchanged, adds additive `parentName`, and supports `--cmdline <text>`
  (with `cmdmask.Mask` and `filedoserv` backfill via `askProcessDetails`), `--tree`, `--top <memory|cpu>`,
  `--limit <1..500>`, `--sample <100ms..30s>`, and `--no-group` (both `--opt val` and `--opt=val`).
  `TopProcesses` reads the system process list only (no `OpenProcess`, so services and other users are
  ranked unelevated) and ranks memory by the private working set, the Task Manager figure
  (`privateWorkingSetBytes`; `workingSetBytes` stays the full set).
- `process stop` (alias `proc`, `cmd/filedo/process_stop_cmd.go`) calls `procstop.Stop` on an already-open
  process handle: refuses name-only calls (exit 10, lists matches), requires `--pid` plus `--name` and/or
  `--started`, refuses self/system/Session-0/critical/protected/other-user targets (exit 12), maps missing PID
  to exit 11, a failed `--name` / `--started` guard to a refusal (exit 12, `name-mismatch` /
  `start-time-mismatch`), still-running / partial tree refusal to exit 1 (`defectf`), reads global
  `isDryRun()` for `--dry-run`, posts `WM_CLOSE` before optional `--force` termination, and stays strictly local
  (`jobRunNotQueueable`, never in `appcmd.go`, `mcpTools`, or remote control).
- `query memory` (`cmd/filedo/query_memory_windows.go`, FILEDO-1247) is `procinfo.HostMemory` plus the
  `TopProcesses` memory list: `--limit <1..500>`, `--group <name|tree|none>`. A failed reading leaves its figures
  out, sets `incomplete` and takes the exit class of the cause. `query processes --details` adds
  `peakWorkingSetBytes`, `peakPrivateBytes`, `gdiObjects` and `userObjects`.
- `process watch` (`cmd/filedo/process_watch_cmd.go`) drives `procwatch.Run`: `--pid` or `--name` (exactly one
  match), `--tree`, `--interval`, `--duration`, `--max-working-set`, `--max-private`, `--max-handles`,
  `--max-growth <size>/<time>`, `--samples <.csv|.jsonl>` (never replaces). It is a judging run: exit 0 held,
  1 exceeded, 2 not judged, 10 usage. Strictly local, like `process stop`.

### Live console streams: `watch` and `tail` (FILEDO-1253)
- `cmd/filedo/stream_cmd.go` over the root packages `dirwatch/` (folder changes) and `logtail/` (growing log).
  Strictly local: not in `appcmd.go`, remote control or `mcpFuncs`.
- `--jsonl` turns machine mode on in `main` (`wantsStreamJSONL`), so the only writers of standard output are
  the events (`jsonAnswerOut`, one unbuffered write each) and the ordinary answer as the last line. `--json`
  alone holds the totals. A batch line refuses `--jsonl` (10). The `--events` channel is not involved.
- A `--duration` that ran out is exit 0, a stop by the caller 16, a watched folder that went away 2.

### The code rules in short (moved from `AGENTS.md`)
- **Two dispatch layers** ("Code map"): `dispatchLine` is the one verb switch; `runGenericCommand` handles
  the four target verbs only and probes with `os.Stat` first, so a mask target goes through
  `fdsecDispatchTarget` ahead of it.
- **One verdict and one exit code** ("Code map"): `outcome.go` alone; a verb records, never exits. A judgement
  about the target must be wrapped with `defectf`, or it reports as "could not judge".
- **Shared mechanisms** ("Code map"): stop (`interrupt.go`), path identity (`fsx`), atomic no-replace writes,
  environmental errors are "could not verify", runtime state in `statedir`. Build on them, never beside them.
- **The fake-capacity engine exists once** (`main_types.go`, `capacity_*.go`); a defect keeps its test files as
  evidence; a speed anomaly alone is never a verdict.
- **`fdsec` containers carry no marker**, so "wrong password", "not a container" and "damaged head" are one
  outcome; the reveal sandbox, the sealed-name screening and the password-by-environment rules are in "Code map".
  Never spell a path `secret` (`.gitignore` swallows it silently); use `fdsec` or `fd-sec`.
- **`lock acquire|status|release`** (`cmd/filedo/lock_cmd.go` over `coordlock/`, FILEDO-1249): the owner of a new lock is
  the parent process or `--owner-pid`, never `filedo` itself; a release needs the token or a parent that is the owner;
  a held lock is exit 2 with reason `timeout`, a stopped wait 16 with no lock left. Local only: not in `appcmd.go`,
  remote control or the MCP tools.
- **Companions are thin launchers** over `filedo.exe`; a fill, test or check fix lands in `cmd/filedo` only.
  Shared packages are main-module only, so the launcher files are copied and held by a test.

## filedoserv

The resident service that keeps one `diskfollow` follower per indexed volume and answers over `servwire`. Shipped only
as the separate GitHub Release installer `FileDOServ-<version>-x64.msi` (and `.sha256` sidecar, built from
`packaging/filedoserv/FileDOServ.wxs` by `scripts/build-filedoserv-installer.ps1`, UpgradeCode
`2443e439-e2cd-4caa-898c-748881eb2a14`); never part of `dist/bin/`, the main MSI, setup EXE, portable ZIP, winget,
Microsoft Store, Chocolatey, or Scoop (`packaging/check-no-filedoserv.ps1`). Words: `install [--account <name>] [--history | --no-history]
[--admin-queries | --no-admin-queries]`, `uninstall`, `erase-history`, `status [--json]`, `questions [--json]`,
`version`; any other exits 10, `install`, `uninstall`, `erase-history` and `questions` without administrator rights
exit 12.

- Two fixed folders only: `%ProgramFiles%\FileDO Service\` (the program; the service never runs the copy `install` was
  started from) and `%ProgramData%\FileDO Service\` (config, saved indexes, `service.log`, `history\`; SYSTEM and
  Administrators). A link in place of either (or of `history\`) is refused, and so is a data folder that no
  administrator made.
- `install` again updates in place and keeps what `config.json` holds (history, administrator queries, the allowed
  account) unless the command line says otherwise (FILEDO-1079). A first install has both on and allows the caller;
  `--no-history` / `--no-admin-queries` switch a piece off, `--history` / `--admin-queries` switch it on again (an old
  `config.json` without `noHistory` or `noAdminQueries` means on). A saved config that cannot be read stops the update
  before the service is touched, unless all of `--account` and one word of each pair are said. It raises change journals
  to 128 MB, never lowers one, and `uninstall` leaves them.
- History is kept in `%ProgramData%\FileDO Service\history\` (SYSTEM and Administrators only) in three streams: `proc`
  (process starts, ends and running list with masked command lines), `load` (system CPU/memory and heaviest processes),
  and `folder` (per-folder minute sums of changes, excluding the service's own data folder), plus `cover` and `gap`
  lines. Segments are flushed every 10 s and on stop, and pruned to 14 days and 500 MB across the whole folder (oldest
  first).
- A collector that fails is logged without names, retried every minute, and its downtime is written as a gap; it never
  stops the index or the pipe. `erase-history` (administrator) stops the service if running, refuses a link in place of
  the folder, removes `history\`, records the erased span as a gap `erased`, and restarts the service if it was running.
- `status` and `status --json` report history `keptFrom`, `sizeBytes` and each collector's state (protocol stays 1).
- The log is at most 5 MB and holds no program name, command line, folder or file name: keep names out of errors of
  `diskindex`, `diskvolume`, `diskfollow`, `syswatch` and `history_windows.go`.
- Never install it on the owner's PC outside FILEDO-1012; the live proof runs on the stage machine first.

## Build / release (which script is which)
<!-- canon-ok: the canon owns "a build is not a release"; what is repo-specific is which of the two
     scripts holds the tag, and that is the fact an agent has to get right here. -->
`build.ps1` and `release.ps1` are the two halves, and the wall between them is **structural**:

For manual testing, double-click `run.bat` or run `.\run.ps1`: it calls the existing build with
`-SkipInstaller`, disables deployment, and opens the freshly built GUI from `dist/bin/`
only after a successful build. It requests a normal close of the previous test window before
rebuilding and stops if that window stays open; it never forces a process to stop. An instance
outside this output directory must be closed manually. `-Test` adds the existing build gate
before launch; `run.bat` keeps the console open on failure.

- **`.\build.ps1`** = BUILD ("сборка"): compile all five exes into `dist/bin/` **and build both
  installer artifacts into `dist/`** (git-ignored) - a plain run needs no switch to produce what is
  distributable. It optionally tests (`-Test`) and commits (`-Commit`), and contains **no `git tag` call
  at all** - that is the enforcement, not a convention. **`-Fast`** builds nothing and runs only the gate
  steps of 5 s or less - the check between releases (SP-0173; the measured list is "The measured list" under
  "Testing - the gate in full"); `-Test` is the release tier. The other switches only subtract or demand:
  **`-SkipInstaller`** drops the installer for a fast loop, **`-Msi`** turns a missing WiX from a skip
  into exit 2 (what `release.ps1` wants before it tags), **`-Install`** implies `-Msi` and then runs the
  setup EXE here. Missing WiX on a plain run is a **printed skip, not a failure**: a packaging tool that
  is absent says nothing about the code that just compiled. The step adds `WixToolset.UI.wixext` and
  `WixToolset.BootstrapperApplications.wixext` **pinned to the tool's own version**: unpinned they resolve
  to the newest release (7.x), which a WiX 5 build refuses with *"Could not find expected package root
  folder wixext5"*; the skip matches name **and** version, so a 7.x copy in the cache does not count.
  `dist/` keeps only the current build's pair - every run stamps a new version, and a folder of
  near-identical 20 MB pairs is a folder nobody reads.
  **What it builds is what ships** (SP-0030 REL-04): the Go exes exactly as `release.yml` builds them -
  `windows/amd64`, CGO off, the pinned toolchain, `goversioninfo -64` (PE version + `app.manifest`),
  `-trimpath` - and the gate's `go test` runs as amd64 too. So `dist/bin/` holds **amd64** exes
  (they were 386 before), and a host that cannot run amd64, a different local Go, or a goversioninfo other
  than `v1.4.1` is exit 2 before anything is built. It works from any directory. **Deploying goes to the owner's tools folder**:
  `-DeployTo <folder>`, else `FILEDO_DEPLOY_DIR`, else `C:\GD\tc\SZA\_APP` when that folder exists
  (`-DeployTo ''` turns it off; `run.ps1` does). It runs last, after the gate and the installer, copying
  only `*.exe`, `*.bat` and `*.config`; a file in use is reported and skipped, never a failed build. On a
  machine without that folder a plain run writes nowhere outside the repository.
- **`.\release.ps1`** = RELEASE ("релиз"): the **only** thing that tags `v*` and triggers GitHub CI, then
  fans out to winget (`wingetcreate submit`) and an MSIX build; the Microsoft Store step is a manual
  Partner Center upload. Its preflight refuses a tree with anything uncommitted or untracked outside
  `packaging/release-binaries.sha256`, a stamp that is not a real date or not newer than every `v*` tag, and an MSI
  version not greater than the one the latest release's MSI carries. Its gate first runs CI parity
  (`packaging/check-ci-parity.ps1`: `release.yml`'s build and packaging steps, read from the file, on a clean
  clone of the commit to be tagged), then `build.ps1 -Test -FailFast -HelpFreshness`, plus `-Msi` when WiX is
  present (a wxs that does not compile must fail before the tag, not inside the tagged run), then the full
  fdsec run, `govulncheck -mode=binary` over the four Go exes (the workflow repeats that scan after the tag,
  so it must pass before) and the operations run, and it aborts on any non-zero exit. Each long step that
  passed is recorded with a fingerprint of its inputs (`packaging/release-steps.ps1`,
  `temp/release-steps/<stamp>/`), so a rerun of the same stamp - the default after a failure before the tag -
  repeats only what changed and prints what it reused; `-Fresh` ignores the records (FILEDO-0375). It writes and commits
  `packaging/release-binaries.sha256` (via `packaging/release-binary-manifest.ps1`) and nothing else -
  compiled binaries in `dist/bin/` stay local-only via `.gitignore` (FILEDO-0271, REL-01). After the tag a failed channel (winget sync, push, submit, the
  MSIX) is reported `[ ]` with its reason and makes the exit code 1; **`-Resume -Version <stamp>`**
  continues a release whose tag is already on origin, from the wait for the GitHub Release on - never cut
  a new version to repair one.

**Channel pre-publication checks** (`packaging/`, run by the two flows above - never by hand at release time):
- **`packaging/check-winget-manifests.ps1`** gates `winget/`. `release.ps1` runs it **twice**: in the
  preflight with `-NoNetwork` (frozen anchors, while there is still no tag) and in step 6 against the
  *synced* manifests with `-Version` (schema via `winget validate`, the version in every URL, and
  `InstallerSha256` against the `.sha256` the release published) - **before** the commit and the
  winget-pkgs PR, because microsoft/winget-pkgs re-validates only after the tag is already out.
  `-Install` adds the end-to-end install/run/uninstall cycle; it writes to the operator's profile,
  so it is opt-in (`release.ps1 -WingetInstallTest`) and refuses outright if that package is already
  installed. winget's own output is localized - only its exit code is read (`0`, or `-1978335192` for
  warnings, which winget-pkgs accepts). The installer manifest carries `ArchiveBinariesDependOnPath: true`
  (checked here): winget puts the package folder on PATH instead of a symlink per alias, keeping the
  package folder layout consistent with direct CLI and GUI launches (SP-0030 PKG-04).
- **`packaging/verify-sha256-sidecars.ps1`** is called by `release.yml` after the four artifacts are
  built: it re-reads every `.sha256` and re-hashes the asset it names. That file is the download page's
  integrity contract *and* the source `InstallerSha256` is synced from, so a drifted sidecar is wrong in
  two channels at once.
- **`packaging/check-third-party-notices.ps1`** is a `build.ps1 -Test` step: every Go module each shipped
  executable links (`go list -deps`, windows/amd64) must have a section in `THIRD-PARTY-NOTICES.txt` at
  that version, and every module section must still be linked by something. The file is written by hand;
  this is what notices a dependency added or bumped without its license (SP-0030 REL-18).
- **`release.yml` validates before it publishes** (SP-0030 CI-01..03): the tag reaches its scripts only
  through `env:`, must be `v` + a real `yyMMddHHmm` date whose commit is on `origin/main`, and there is no
  `0.0.0.0` fallback; the release becomes Latest only when its stamp is newer than the current Latest's.
  Every action is pinned by commit SHA (version in a comment), checkout does not persist the token, WiX is
  `5.0.2`, Go is `1.27.5` with `GOTOOLCHAIN=local` and checked against `go.mod`, `govulncheck
  -mode=binary` reads every Go exe, and the Windows build job has `contents: read` - only a separate
  publish job, which runs no project code, may write the release. Bumping Go means `go.mod`'s toolchain
  line and the workflow's `go-version` together; the gate fails when they differ.
- **`msix/test-store-package.ps1`** is the Store-submission path, not the release gate: WACK
  (`appcert.exe`, its own kit directory - **not** the SDK `bin\<ver>\x64` that `Find-SdkTool` searches)
  against the `-SelfSign` package, and a GET on the published privacy-policy URL. It needs an **elevated**
  session (appcert refuses even `/?` without one) and the local-test certificate trusted (`-TrustTestCert`).
  The verdict is read from the report's `OVERALL_RESULT`, never from the exit code: appcert returns 0 for
  a session that ran and found failures.
- Single-target builds: `go build -o filedo.exe .\cmd\filedo` (main CLI); each companion tool builds from
  its own `cmd\filedo-*` directory. The GUI is .NET 10 WPF (`filedo_wpf\FileDOWpf.vbproj`), published as
  self-contained single-file for the portable zip (`dist/bin\`) and loose self-contained runtime for
  the MSI/Store installers; `.\build.ps1 -SkipGui` drops it when the .NET 10 SDK is absent.

Both are PowerShell and both must be invoked through the PowerShell tool, or from Bash as
`pwsh -NoProfile -File ./build.ps1 -Test` (between releases `-Fast` instead). Prefer the in-repo skills `/build` and `/release`;
[`RELEASE.md`](RELEASE.md) is the long-form manual for both flows.

### The build, release and ledger rules in short (moved from `AGENTS.md`)
- **Build is not release** ("Build / release"): `build.ps1` contains no `git tag`; `release.ps1` is the only
  thing that tags `v*`. Build output is amd64 exactly as CI builds it; `-Resume` never cuts a new version.
- **Release ledger** ("The release ledger" in `RELEASE.md`): `dev/releases/` (contract `RELEASE-LEDGER` 0.6, SP-0229) is local-only and
  gitignored, written only through `packaging/release-ledger.ps1` (`channels.json` by hand, `builds.json` and
  `history.jsonl` by machine, `RELEASES.md` rendered). Every successful build and every release channel step
  records itself on disk without committing or pushing the folder, and a ledger failure never fails the caller.

## Store channel (`msix/`)
[`msix/README.md`](msix/README.md) is the runbook; this section keeps only what must not be got wrong.
- **No Store package is ever built from placeholders.** `msix/build-msix.ps1` refuses without a reserved
  identity (`-IdentityName`, or `msix/identity.json`) and without a `CN=<GUID>` Publisher. The Publisher
  (`CN=F98ACEDB-1E22-4C39-AF63-F9FCFE807DCD`) and `PublisherDisplayName` (`SZA`) are account-wide; only
  `Package/Identity/Name` is per product. FileDO's is **reserved: `SZA.FileDO`** (Store ID `9PH1LPCMRG83`,
  family `SZA.FileDO_fdk7e19xt9z9j`), recorded in `msix/identity.json` as read from Partner Center's
  *Product identity* page, and live since 2026-09-23 - so it is a **frozen anchor** (listed with the others
  in "Project shape"): a package under another name is a different app, and every install of this one is
  orphaned. `identity.json` changes only if that page says something else.
- **The Store GUI carries the release stamp** (SP-0030 PKG-03): `build-msix.ps1` builds `filedo_win.exe` with
  `/p:BuildStamp` and `/p:AssemblyVersion` exactly as `build.ps1` does and reads its FileVersion back from the
  stage, and it refuses a local Go other than `go.mod`'s toolchain pin.
- **A test build cannot pass for a Store build**: `-SelfSign` and `-Register` carry `SZA.FileDO.LocalTest` and
  write `_LOCALTEST` files. `-Register` (Developer Mode) is the only switch that changes the machine.
- **The console application is visible.** The Store rejects a hidden (`AppListEntry="none"`) application as
  headless - measured on this account by doc-html-translate. `-Cli hidden|none` are the escape hatches.
- **`msix/listing/<code>.txt` is the one source of listing copy** (en ru uk de fr - the GUI's languages, kept in
  step with the manifest `Resources` and the builder's locale map). The Partner Center console is a render
  target and `store-listing.md` carries only what the CSV cannot. `msix/test-store-tools.ps1` gates both.
- **The listing builder refuses, it does not warn** (WINDOWS-STORE rules 7 and 9, the 0.2 amendment):
  `msix/build-store-listing-csv.ps1` exits 1 and writes nothing (no file, no folder) when a cell is over its cap
  (counted after CRLF normalisation), when a language's seven search terms hold more than **21 words** in all (a
  word is a non-whitespace run), when a term repeats, or when a shipped language has no column in the export or no
  `msix/listing/<code>.txt`; its `-FillNothing` round trip refuses a missing column too. `msix/test-store-tools.ps1`
  holds each with a negative case and counts the same 21 words on the sources; `msix/build-msix.ps1` asserts the
  packed Store file has no `AppxSignature.p7x`; the committed export fixture is `-text`. That Partner Center
  accepted a built file is shown only by re-exporting the draft and comparing bytes with the uploaded file, which
  needs the owner's session and which nothing in `msix/` does.
- **`msix/make-screenshots.ps1` runs on the stage machine** via `windows-stage.ps1 run` (never on the
  owner's desktop), because it takes the foreground per shot. It chooses rail rows through UI Automation
  (each row is named `rail:<key>` and has a default action; the rail is an accordion, so it first folds every
  group but the page's own), captures either theme (`-Theme light|dark`), and refuses to save a shot in which
  a control painted as a WinForms red-cross placeholder rather than ship it.
- **`msix/make-demo.ps1` also runs on the stage machine** via `windows-stage.ps1 run` (needs `Gyan.FFmpeg`
  on stage: `windows-stage.ps1 setup -Package Gyan.FFmpeg`). It presses rows and buttons through their default
  action, types into a box with `WM_CHAR` to its edit control and scrolls with wheel messages, and records the
  window's own `PrintWindow` image. It restores `HKCU\Software\FileDO` and deletes what the run wrote under
  `%LOCALAPPDATA%\FileDO`; record on the primary display (section 5a of `msix/README.md`).
- **Nothing in `msix/` publishes.** The upload, the listing import and the submission are the owner's.

### The Store rule in short (moved from `AGENTS.md`)
- **Store channel** ("Store channel"): no package from placeholders, `SZA.FileDO` is frozen, a test build cannot
  pass for a Store build, and nothing in `msix/` publishes.

## Testing - the gate in full
- Root **`go test ./...` is known-broken** (existing `fmt`/vet debt) - do **not** treat it as the gate. This
  known-red is tracked on purpose so a real regression is not masked.
- Between releases only `build.ps1 -Fast` runs - `check-placement`, `command-catalog`, `build-inputs`,
  `service-excluded`, `lazy-init`, `help-pages` and `commander-stage`, the steps measured at 5 s or less, with
  nothing built (`fast-gate: PASS|FAIL|COULD NOT VERIFY`, exit 0/1/2). `internal-docs` moved to the release tier
  (FILEDO-1801) and runs in `build.ps1 -Test` step 1d with everything below, run whole by `release.ps1`.
- The real gate is `build.ps1 -Test`, in fourteen recorded steps - the `Record-GateStep` names, in the order they run:
  `smoke`, then the cheap ones `third-party-notices`, `release-pins`, `internal-docs`, `external-docs`,
  `build-inputs`, `help-pages` and `command-catalog` (plus `help-freshness` with
  `-HelpFreshness`), then `compile-test-module`, `fdsec`, `vdisk`, `filedo-cli-and-vet`, `gui-selftest` and
  `commander-selftest` (a green run prints `build-gate <stamp>: PASS (ran 14, skipped 0)`; `-SkipGui` counts
  `gui-selftest` and `commander-selftest` as skipped, `ran 12, skipped 2`).
- FileDO Commander (`filedo_commander/`, `filedo_commander.exe`, FILEDO-0381) is built by every `build.ps1` run
  into `dist\bin` with its `schemes\` folder, so the stage, the ZIP, the installer's Commander feature and the
  deploy copy carry it (FILEDO-0508, which retired the `commander-unpackaged` step); `smoke` checks its PE version
  and `commander-selftest` runs its self-test. It
  shares `filedo_wpf/SharedPrefs.vb` (FileDO's language and light/dark value, one for both windows),
  `ThemePalette.vb` and `ArgQuoting.vb` as linked source, so a change there is a change to both programs.
  `-FailFast` ends the gate after the cheap ones when one of them did not pass; `-ChecksOnly` builds nothing and
  ends there on the executables already in `dist\bin` (release.ps1's reuse of a recorded gate, FILEDO-0375):
  smoke every shipped executable for its stamped version
  and its release build shape (amd64, `-trimpath`, the pinned Go, PE version, manifest); run the tests of the three
  companion modules `cmd\filedo-test`, `cmd\filedo-check` and `cmd\filedo-fill` (each its own module), validate
  `packaging/check-placement.jsonl` and run `packaging/check-gated-packages.ps1` (a Go package with tests that
  no gate runs fails it unless it is exempt there with a reason) - the step always runs all of them and names every
  failure, none hides another; `go test ./fdsec/ -count=1 -short`;
  `go test ./vdisk/ -count=1` and `go test ./fmsworker/ -count=1` (the FMS worker client linked into `filedo.exe`), `go test ./backupzip/ -count=1` (the archive half of `backup` and `restore`), `go test ./inspectrule/ -count=1` (the rules `list` and `sizes` answer by), `go test ./diskindex/ -count=1` (the volume index), `go test ./diskvolume/ -count=1` (volume access, on a temporary folder) and `go test ./rehash/ -count=1` (in-place native-format hash change, FILEDO-0242), `go test ./histstore/ -count=1` (the history store of filedoserv), `go test ./cmdmask/ -count=1` (passwords, tokens and keys removed from a command line of any program) `go test ./procinfo/ -count=1` (the reader of one process, shared by `query processes` and filedoserv), `go test ./procwatch/ -count=1` (timed watch of one process or its tree: statistics, budgets, sample file), `go test ./fileholders/ -count=1` (who holds a file, shared by `holders`, `wait`, the lock retry and `vd run`) `go test ./shadowcopy/ -count=1` (volume shadow copies over WMI; its live test is skipped unless `FILEDO_SHADOW_DRIVE` names a drive) and `go test ./cmd/filedoserv/ -count=1`; `go test ./cmd/filedo/ -count=1 -vet=off` plus the shrink-only `cmd/filedo/vet-baseline.txt` (FileDO holds two set baselines, both shrink-only: this one and `docs/help/help-baseline.txt`, which `help-pages` reads);
  `filedo_win.exe --selftest` (skipped only with `-SkipGui`; its old log is deleted first, and a missing log
  is exit 2); `packaging/check-third-party-notices.ps1`; `release.yml`'s Go pin against `go.mod`'s; and
  `packaging/check-internal-docs.ps1` - every document declared in `dev/DOCUMENT_REGISTRY.jsonl` (a new
  `.md`/`.html` needs a record there, or the gate fails), every relative link and anchor resolving, and
  the internal corpus in house style with no remote embeds, and `docs/CLI.md` against the command manifest
  (`packaging/write-cli-docs.ps1 -Check`, SP-0220: a stale render, a manifest that differs from the copy
  `filedo.exe` embeds, a commands guide page that leaves a command out); and packaging/check-external-docs.ps1 - the
  published site and the READMEs against `DOC-EXTERNAL-QUALITY`: glossary and subject index, `sitemap.xml`
  against the page set, the full SEO block, every `data-l` group in ru/en/ua (the standalone `docs/de/` and `docs/fr/` trees mirror the runtime pages group for group, one language each - SP-0154), translation freshness against
  `docs/translation-fingerprints.json`, the `docs/termbase.json` forbidden synonyms, screenshots, the site addresses held outside it
  (`packaging/site-held-addresses.json`: every one resolves to a page and anchor, every holder still carries it,
  none is missing from the list - SP-0153), the product's pillars in the order of `packaging/positioning-source.json` on every surface that lists them (SP-0157), the tag and claim deny-lists (`tagDenyList` and `claimDenyList` in the same file, owned by the feature-to-site flow: a winget tag, a Store search term or a description wording is held against them and against `docs/termbase.json`), the README H1 and the winget `ShortDescription` against the lead and tagline (SP-0166), the share image's declared size and alt text against the PNG, the absence of any tracker or analytics script, and prose hygiene. **An EN edit on the site or in `README.md` fails it** until the translations are updated and
  `check-external-docs.ps1 -Record` re-records the fingerprints; and `packaging/check-build-inputs.ps1` - no
  build input (a glyph, an icon, a source, project or installer file) is on disk yet git-ignored, because
  `git add -A` and the clean-tree check skip such a file silently and the tagged run builds from a checkout
  that lacks it (SP-0049 AUD-18-F1); and `packaging/check-help.ps1`, the last step, which holds the in-app help
  set (see "The GUI shell"). Every gated `go test` runs as `go test -json` and ends in a test verdict line,
  `go test <package>: PASS (run=N skipped=M)` (CHECK-VERDICT 0.13): `run` counts the tests that passed or failed,
  `skipped` the tests that skipped, a subtest counts as a test, each skipped test is named above the line, and a
  package that discovers no test - or whose tests all skip - is `COULD NOT VERIFY` and never a pass (the
  `release.yml` mirror of these runs still reads only the exit code). The
  `build-gate` line itself keeps the aggregator form. When `wix` is present, the installer step reads the version
  back from the MSI (`ProductVersion`) and the setup EXE (its version resource) and compares both with the
  remapped stamp (`installer-version <stamp>: PASS|FAIL`, exit 1 on a mismatch; the reader is shared with
  `release.ps1` in `packaging/wix/installer-version.ps1`). The
  Go builds and tests all run as windows/amd64 - the shipped target; CI rebuilds the published binaries from the
  tag and re-runs the same `go test` gate before packaging - and the `cmd/filedo` suite's own
  exe is linked with the same version resource and manifest. Its last line is `build-gate <stamp>: PASS`,
  `FAIL`, or `COULD NOT VERIFY`. Its exit codes are **0 = pass**, **1 = a defect was found**, and **2 = the gate
  could not verify** (a missing prerequisite - Go other than the pin, goversioninfo, .NET 10 SDK without
  `-SkipGui` - is 2 as well). Exit 2 is not a pass and not a defect report; treat it as "nothing was proven".
- `cmd/filedo-test` is **its own module**, so the compile-check must run from inside it
  (`cd cmd\filedo-test; go test ./...`). Addressing that module from the repository root fails with
  *main module (filedo) does not contain package* - a trap worth knowing, because the console line
  `build.ps1` used to print that failing form. Since the launcher conversion (SP-0028) that run is a real
  test and not only a compile: each companion's `main_test.go` pins every documented command line to the
  exact `filedo.exe` argv, and the shared `launcher_test.go` builds the launcher beside a stub `filedo.exe`
  and proves exit-code and argv forwarding, exit 2 with no `filedo.exe`, no current-folder/`PATH` lookup,
  the symlink case and Ctrl+Break. `cmd\filedo-check` and `cmd\filedo-fill` carry the same suite, and the gate runs
  all three the same way from inside each module (`release.yml` mirrors it).
- **Three packages carry real tests** and all are part of the gate:
  - `fdsec/` - the container format, its boundary corpus, every tampering class and the committed vectors.
    It is vet-clean, so it runs plainly. `-short` drops the >4 GiB round trip; `release.ps1`
    runs it without `-short` before tagging.
  - `vdisk/` - the disk container (SP-0004): a naive reference it is compared with byte for byte after
    every step of seeded operation sequences, abrupt-failure sweeps over every write and flush of the
    commit, extend and shrink orders, and the `FDD-FORMAT` vectors, checked by an independent reader.
    Vet-clean; `FDD_CATALOG_VECTORS` adds the byte comparison with the catalog, as `fdsec`'s does.
  - `cmd/filedo/` - the black-box acceptance suite for the fdsec command surface. It builds its own exe and
    asserts exit codes, `history.json` redaction, the batch `.lst` path and the destructive rules. It needs
    **`-vet=off`**, because package main carries the pre-existing vet debt recorded, never suppressed, in
    `cmd/filedo/vet-baseline.txt`; without the flag `go test` fails at the vet step before a test even runs.
    `outcome_cli_test.go` is the exit-code table - one verb of each kind, its code and the verdict its
    `result` event must carry - and `fdsec_surfaces_test.go` is the cross-surface gate, which now also
    holds the install-trust page to its contract.
- **The operations run is the other half of the pre-release gate**: `tests\prove-operations.ps1` runs every
  kind of `filedo` operation on small data with the shipped `dist\bin\filedo.exe`, times each step and
  judges each result - by the `--events` verdict and numbers, and by a SHA-256 manifest wherever data moved
  or was sealed. `release.ps1` runs it before the tag; run it by hand with no arguments. A folder tier needs
  no elevation; a mounted-disk tier (a 160 MB `.fdd`, an encrypted vault, a ram disk) carries `test`, `fill`,
  `clean`, `probe`, `recover` and the size checks, because those are sized by their volume's free space and a
  folder on the system drive would give them all of it (it asks for one UAC prompt, or is dropped by
  `-SkipMount` and reported as skipped). It is not in `build.ps1 -Test`: the build gate stays free of
  elevation. The run also **compares itself with the last passing runs** - a vanished step, a changed exit
  code, verdict or count fails it, a confirmed loss of speed in its load section fails it, an intended change
  is accepted with `-Rebaseline` - and **enforces coverage**: every verb the exe's help lists needs a step,
  a `vd_batch.lst` line or an exemption with a reason in its inventory. The detail is in `RELEASE.md`, "The
  operations run". A new verb or a changed result number belongs in it in the same change.
- **The shell has its own gate and it is not `go test`**: `filedo_win.exe --selftest` builds every job
  page, then runs the consumer half of `CLI-EVENT-STREAM` - the `verdict:` rows (every verdict/exit-code/
  stop-file/schema-version combination `Runner.Judge` can meet) and the `tailer:` rows (a line written in
  two halves, an unparseable timestamp, a newer MAJOR) - and the `APP-BEHAVIOUR`/`APP-STYLE` rungs:
  `palette:`, `theme:`, `rail-paint:`, `rail-label:` (every label in five languages), `progress:`,
  `format:`, `a11y:`, `placement:`, `wipe:`, `command:` and `dialog:` rows (every destructive confirmation defaults to the safe answer, APP-BEHAVIOUR rule 5) - and the iconography ones: `icons:`
  (every vendored drawing hashed against `PROVENANCE.txt`, mapped, on its grid, painting), `rail-glyph:`
  (the rail's glyph map, with a shrink-only count of Segoe stand-ins), `rail-hue:`, `rail-group:`,
  `rail-accordion:` and `rail-band:` (the group icons' hues, no group of one job, one group open, the checker of
  bands), `glyph:` (the verdicts),
  `state-tone:` (the shared `state.*` tones), `contrast:` (every glyph against its surface), `state-fill:` (the APP-STYLE 0.13 status fill roles and their one ink: the ink against every fill at 4.5:1, every fill against the card, window and rail at 3:1, the verdict badge read back as drawn - light, dark and the high-contrast mapping), `settings-follow:` (APP-SETTINGS 0.7 rule 1: the pure choice of the monitor to bring the settings window to, over invented screens), `result-numbers:` (CLI-EVENT-STREAM: a null in a result's `numbers` is absent and the card still draws), `diagnostic-016` (`DIAGNOSTIC-REPORT` 0.16 pre-send review, 20 MB ceiling guard, Simple MAPI / mail-handler ladder and cancel cleanup) and `hit-target:` (the 28 logical px floor of ICON-RENDER rule 5 under a mouse or a pen, on the glyph buttons at every tier, the Disk Manager's list rows, the check boxes after `Ui.HitTargetFloor` and the plain dialog buttons). Its palette switch goes through
  `Theme.UsePaletteForTest`, never through HKCU. It writes `filedo_win_selftest.log` beside the exe,
  ends it with a test verdict line (`selftest: PASS (run=N skipped=0)`, CHECK-VERDICT 0.14), and exits 0, 1, or 2
  (the last means its log could not be written, or a `FILEDO_SELFTEST_ONLY` subset ran: `COULD NOT VERIFY (.., only <groups>)`). It is a GUI-subsystem process, so run it as
  `filedo run --json -- .\filedo_win.exe --selftest` (`filedo` exits 0 or 1, the gate's own code is
  `data.exitCode`); without FileDO, `Start-Process .\filedo_win.exe --selftest -Wait -PassThru`.
- A change to a companion's command line is tested in that companion's `main_test.go`; the companions
  cannot reach the main CLI's code, so a fill, test or check behaviour is tested in `cmd/filedo`. Note
  any disk, drive-letter, or admin requirement in the PR. List-driven scenarios (`tests\*.lst`) fill,
  wipe and scan what they name, so they name placeholders (`<TARGET_DRIVE>`, `<TARGET_DIR>`) and run only
  through `tests\run-test-list.ps1`, which takes the target from `FILEDO_TEST_TARGET` and refuses anything
  but a mounted VHD's drive letter or a folder under `%TEMP%` (`tests\prepare_test_env.cmd` = its
  `-PrepareOnly`). Never point them at a real data volume.
- **A verb's acceptance test is still a batch run**, even though `main()` and the batch now share one
  dispatch (`dispatchLine`): the batch adds its own tokenizer (BOM, UTF-16, quotes, a `filedo.exe`
  prefix), its stop rule and its per-line history, and a regression there is only seen from a `.lst`.
  Note that `runGenericCommand` probes the target with `os.Stat` before dispatching, so anything taking a
  mask target has to be dispatched ahead of it (`fdsecDispatchTarget` is the worked example).
- **Destructive-tool safety is the pass/fail line, not friction.** For `wipe`/`fill` the persona test
  inverts: `wipe` must demand typing `WIPE`; `--force`/`-y` skips only the *prompt*, never the safety
  checks on drive/share roots, reparse points, and system TEMP; writes at `C:` redirect to
  `%TEMP%\FileDO_Operations`. The duplicate-finder hash cache must key on path + size + **modtime** (size
  alone once let an edited file be deleted as a false duplicate - now a permanent invariant).

### Testing between releases (moved from `AGENTS.md`)
- **Between releases nothing slower than 5 s runs** (canon `TESTING_AND_QA` section 2): no full build, no
  `go test`, no `--selftest`, no gate step above 5 s, unless the owner names that run (`/build`, `run.bat`) or a
  release runs it. The fast command is **`build.ps1 -Fast`**: it builds nothing and runs the gate steps of
  5 s or less, ending in `fast-gate: PASS|FAIL|COULD NOT VERIFY` with the exit codes below; add static
  inspection and a direct call of what changed. The release command is **`release.ps1`**, whose gate is
  CI parity, `build.ps1 -Test` (all fourteen steps and help freshness) plus the full fdsec run, `govulncheck`
  and the operations run, each long step reused from a record when its inputs did not change. A slower
  check skipped during a ticket is a `RELEASE` item in its audit naming that command, and the report says
  "not built, not tested until the release".

### Visual checks on the stage machine
Anything that opens a FileDO window, injects input or takes a screenshot runs in the stage machine's console
session through `tools/harness/devices/windows-stage.ps1` of the `sza` plugin (canon `TESTING_AND_QA` section 4,
skill `windows-stage`), never on the owner's desktop. Builds, unit tests, `--selftest` and pure offscreen
rendering stay on the development PC; the built program and scripts are pushed keeping repository layout. If the
stage is busy or unreachable, defer a between-release visual check - at release, a failing check or an unreachable
or busy stage (`COULD NOT VERIFY`) blocks the release tag rather than moving to the owner's desktop (desktop runs
are reserved for explicit exceptions the stage cannot satisfy, such as multi-monitor mixed-DPI drag proofs).

- **Extra stage runtimes** (beyond Windows 11, PowerShell 7, Windows PowerShell 5.1 and .NET Framework 4.8):
  ```powershell
  pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" setup -Package Microsoft.DotNet.DesktopRuntime.10,Gyan.FFmpeg
  ```
  `Microsoft.DotNet.DesktopRuntime.10` runs framework-dependent builds (`filedo_wpf\bin\Release\net10.0-windows`)
  and PowerShell 7 UI Automation (self-contained `dist\bin\filedo_win.exe` and `msix\stage\filedo_win.exe`
  bundle `.NET 10`). `Gyan.FFmpeg` is required by `msix/make-demo.ps1`.
- **Stage commands** (build locally first, push layout from repo root, pull outputs back):
  ```powershell
  # Guide screenshots (pass -SkipMsi if no MSI is built; pull docs\assets\guides)
  pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
      -Push "dist\bin,packaging\capture-guide-screens.ps1" `
      -Command "& .\packaging\capture-guide-screens.ps1 -Gui .\dist\bin\filedo_win.exe -SkipMsi -OutDir out" `
      -Pull "out" -Out "temp\evidence\guide-screens"

  # Store screenshots (needs filedo.exe beside filedo_win.exe, filedo-cli.ps1 and Localization.vb)
  pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
      -Push "dist\bin,msix\make-screenshots.ps1,scripts\filedo-cli.ps1,filedo_wpf\Localization.vb" `
      -Command "& .\msix\make-screenshots.ps1 -Exe .\dist\bin\filedo_win.exe -Language en -Page capacity -OutDir out" `
      -Pull "out" -Out "msix\screenshots"

  # Demo video/GIF (needs Gyan.FFmpeg on stage)
  pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
      -Push "dist\bin,msix\make-demo.ps1,scripts\filedo-cli.ps1,filedo_wpf\Localization.vb" `
      -Command "& .\msix\make-demo.ps1 -Exe .\dist\bin\filedo_win.exe -OutDir out" `
      -Pull "out" -Out "docs\assets"

  # Single-display DPI screenshot (omit -Monitor on single-display stage)
  pwsh -NoProfile -File "<sza-plugin-root>/tools/harness/devices/windows-stage.ps1" run -Base . `
      -Push "dist\bin\filedo_win.exe,tests\capture-dpi.ps1" `
      -Command "& .\tests\capture-dpi.ps1 -Exe .\dist\bin\filedo_win.exe -Theme dark -OutDir out" `
      -Pull "out" -Out "temp\evidence\dpi-stage"
  ```

### FileDO Commander on the stage machine (FILEDO-0651)
The Commander suite is three files in `tests\` plus its inventory, and it runs before every release tag
(`release.ps1`; a rerun of the same version reuses its passing run while the suite, its library, inventory and
Commander's schemes, key, action and text sources are unchanged):

- **`check-commander-stage-coverage.ps1`** - the static half, about 1 s, step `commander-stage` of
  `build.ps1 -Fast`. Growth failures fail both tiers; regression findings (missing selftest rows, raw text keys,
  light title bars, long paths, menu families, access-key collisions, unreachable actions) warn in `-Fast` and fail
  in the release tier. `-ShowBaselines` lists the two shrink-only baselines; `-Json` gives the findings.
- **`run-commander-stage.ps1 -Version <v> [-Phase <list>] [-Quick] [-WithInstaller]`** - pushes `dist\bin` (never
  its `settings` or `history.json`) and the suite to the stage, runs `prove-commander-stage.ps1` phase by phase
  (`setup`, `selftests`, `engine`, `live`, `sweep`, `leaks`, `lifecycle`, `dpi` at 150 %, `installer`, `report`)
  and pulls `temp\evidence\commander-stage-<v>\out`. `-Quick` divides the loads by ten for a debugging pass.
  `prove-commander-stage.ps1 -SelfTest` (well under 1 s) checks the suite's own parsing and tables on this PC.
- **`out\findings.md`** maps every audit finding of `commander-stage-inventory.json` to its detectors:
  `DETECTED` (a detector failed - the defect is there), `CLEAN` (every detector ran and passed) or `INCOMPLETE`
  (a detector did not run). Before a fix lands its finding must be `DETECTED`; after, `CLEAN`.

**Pictures of every colour theme** (on demand, not a release gate): `tests\run-commander-themes.ps1 -BinDir <folder>
[-TcIni <wincmd.ini>]` shows each built-in scheme under both window themes and Windows high contrast on the stage,
runs the colour lab, and pulls four pictures a case into `temp\evidence\commander-themes-<v>\out`. With `-TcIni` it
also takes over from a cut-down copy (colour, font and layout keys only) through the product's own screens. The
pictures are judged by eye; the script reports only that every case was pictured.

The suite judges no I/O speed on the stage: only ratios to a plain copy loop on the same disk and hang limits
(`thresholds` in the inventory). Its jobs go to `C:\FdStage` with `FILEDO_STATE_DIR` and
`FILEDO_COMMANDER_RUNS` pointed there, so the stage profile's own history is not touched. The job host refuses a
write from a foreign caller unless the owner's switch "allow other programs" is on, and the suite never turns it
on: it proves that refusal (`engine:job-host-gate`) and drives the places (background line, queue) through
Commander's own F5/F6 dialog, which the host accepts as the owner's.

**The suite grows with Commander** - the gate fails until the matching line is added:

| Change in Commander | Add to the suite |
| --- | --- |
| a new `RunKind` | a `runKinds` row in the inventory and a scenario in the engine phase that writes `Add-StageResult 'runkind:<Kind>'`, judged by the files on disk and undone where Commander offers Ctrl+Z |
| a new verb handed by `JobPlanner` or `RunPlan` | a `plannerVerbs` row and a `verb:<verb>` result, or an exemption with its reason when the verb cannot run on the stage |
| a new action | a selftest row that names it, an `# [Action:<id>]` marker beside the check that exercises it, or a key or menu entry the sweep reaches; the `actionBaseline` and `orphanBaseline` only shrink |
| a new colour scheme | its file stem in `schemes`; the live matrix and the sweep run every scheme listed |
| a fixed defect | a `regressions` row (finding id, ticket, summary) whose `detectors` name a stage result (`stage:<id>`), a selftest row (`selftest:<row>`) or a static guard (`static:<guard>`); the gate checks each named detector exists |

Real equivalents only: an archive is made, tested and opened by FileDO, attributes and dates are set by FileDO,
so a scenario never stands in `Compress-Archive`, `Expand-Archive`, `IO.Compression` or attribute setters for the
program under test (the gate refuses them).

### The measured list
- **The measured list** (one direct call each on 2026-10-29 by SP-0173 unless another record is named; a check
  with no recorded time is release tier until a release measures it):

  | Check | Seconds | Tier |
  | --- | --- | --- |
  | `packaging/check-placement.ps1` | 0.31 | fast (`-Fast`) |
  | `packaging/check-command-catalog.ps1` | 1.96 (2026-12-27, FILEDO-1801: 7.44 s before optimizing `catalogWordList` and text checks; 4.34 s under load) | fast (`-Fast`, step `command-catalog`) |
  | `packaging/check-internal-docs.ps1` | 11.38 (2026-12-27, FILEDO-1801: 4.51 s even with zero generators; 24.41 s under load in FILEDO-1632; 2.59 s on 2026-11-20) | release (`build.ps1 -Test` step 1d) |
  | `packaging/check-help.ps1` (static half) | 1.62 (2026-12-27, FILEDO-1801; 0.50 s on 2026-10-29; 2.99 s under moderate load; 5.28 s under heavy load in FILEDO-1632) | fast (`-Fast`) |
  | `packaging/check-build-inputs.ps1` | 0.33 | fast (`-Fast`) |
  | `tests/prove-operations-selftest.ps1` | 0.39 | fast, run directly when the operations-run thresholds change |
  | `tests/check-commander-stage-coverage.ps1 -Fast` | 1.62 (2026-12-27, FILEDO-1801; 0.63 s on 2026-12-20; 3.33 s under moderate load; 5.50 s under heavy load in FILEDO-1632) | fast (`-Fast`, step `commander-stage`) |
  | `tests/prove-commander-stage.ps1 -SelfTest` | 0.16 (2026-12-20, FILEDO-0651) | fast, run directly when the suite or its inventory changes |
  | `tests/run-commander-stage.ps1` (stage machine) | engine phase 235 with `-Quick` (2026-12-20) | release |
  | `packaging/check-third-party-notices.ps1` | 5.74 | release |
  | `packaging/check-gated-packages.ps1` | 10.06 | release |
  | `packaging/check-external-docs.ps1` | 13.41 | release (its `-Record` stays part of an EN edit) |
  | `go test ./vdisk/` | 16.55 (2026-09-30) | release |
  | `go test ./fdsec/` | 31-33 (2026-09, amd64) | release |
  | `FDSEC_WRITE_VECTORS=1 go test ./fdsec -run "TestVectors_Names$"` (the `names/` generator) | 36.6 (2026-11-08, 386, SP-0171) | release |
  | `tests/prove-operations.ps1` | 52 (2026-10) | release |
  | `tests/mcp-taskset.ps1 -Action SelfTest` | 0.51 (2026-12-23, FILEDO-1099) | fast, run directly when the task set changes; `-Action Run` is by hand (claude -p on the subscription) |
  | `filedo_win.exe --selftest` | 61-74 (2026-10-21) | release |
  | `go test ./cmd/filedo/ -vet=off` | 88-268 (2026-09 to 2026-10-09) | release |
  | build, `smoke`, `release-pins`, `govulncheck`, the installer | not recorded | release |

### Further testing rules (moved from `AGENTS.md`)
- Root **`go test ./...` is known-broken** (existing `fmt`/vet debt) - do **not** treat it as the gate. The
  full gate - the release tier - is **`build.ps1 -Test`**, fourteen steps (the list is in "Testing - the gate in full"; a green run prints `ran 14`); its last line is
  `build-gate <stamp>: PASS`, `FAIL` or `COULD NOT VERIFY`, and its exit codes are **0 = pass**, **1 = a defect was
  found**, **2 = it could not verify** (a missing prerequisite). Exit 2 is "nothing was proven".
- `go test ./cmd/filedo/` needs **`-vet=off`**: package main carries recorded vet debt
  (`cmd/filedo/vet-baseline.txt`, shrink-only). `cmd/filedo-test` is its own module - run its tests from
  inside it. `go test ./fdsec/` and `./vdisk/` are vet-clean and run plainly.
- **Every operation, run on small data, is the other pre-release step**: `tests\prove-operations.ps1`
  (called by `release.ps1` before the tag; "The operations run" in `RELEASE.md`). Its mounted-disk tier needs
  elevation (one UAC prompt, or `release.ps1 -SkipOpsMount`). It compares itself with the last passing runs
  (a vanished step or a changed result fails; a confirmed loss of speed in its load section fails;
  `release.ps1 -OpsRebaseline` accepts an intended change) and fails on a verb in `filedo -?` that its
  inventory does not know: a new verb or result number is added to it with the change.
- **The shell has its own gate**: `filedo_win.exe --selftest` (rows named in "The GUI shell"), run with
  `filedo run --json -- .\filedo_win.exe --selftest` (`data.exitCode`) because it is a GUI-subsystem process.
- **An EN edit on the site or in `README.md` fails `packaging/check-external-docs.ps1`** until the translations
  are updated and `-Record` re-records the fingerprints; a new `.md`/`.html` needs a record in
  `dev/DOCUMENT_REGISTRY.jsonl` or the internal-docs step fails.
- A verb's acceptance test is still a batch run (`.lst`): the batch adds its own tokenizer and stop rule.
  List-driven scenarios (`tests\*.lst`) name placeholders and run only through `tests\run-test-list.ps1`;
  never point them at a real data volume.
- **Destructive-tool safety is the pass/fail line, not friction.** `wipe` must demand typing `WIPE`;
  `--force` / `-y` skips only the *prompt*, never the safety checks on drive or share roots, reparse points and
  system TEMP; writes at `C:` redirect to `%TEMP%\FileDO_Operations`. The duplicate-finder hash cache keys on
  path + size + **modtime**.

## The GUI shell (`filedo_wpf/`)
The WPF project builds on `Sza.UiKit` (`FileDOWpf.vbproj`, target `net10.0-windows`, assembly name `filedo_win`)
and `Program.Main` is its entry point. The command builder that shipped before it (`MainForm`, `AboutForm`)
was **retired**; `--legacy-builder` is still accepted and opens the shell so an old shortcut keeps working.
The shell's Command page is where a hand-written command line lives. `filedo_win.exe` is a frozen anchor
(one name, one winget alias, one MSIX `Application Id`).

**One process, one shell window, plus the Disk manager** (SP-0063, which amends SP-0006 D15's "never a
second window"). `DiskManagerWindowSpec` (`DiskManagerWindowSpec.vb`, with `DiskPageDialogs.vb`, `DiskSmallDialogs.vb`,
`DiskStates.vb`, `DiskSnapshot.vb`, `DiskDialogs.vb`) is a companion window of the **same** `filedo_win.exe`,
hosted with the shell by `AppHost` (`--disks` starts it alone; the MSI's *FileDO Disk Manager* Start menu
entry runs exactly that). The two open each other - the first row of the shell's Disks group and `Ctrl+Shift+D`, the
manager's *FileDO operations* button and `Ctrl+Shift+O`. Its rules: it learns state **only** from
`filedo vd status json` (schema `filedo.vd-status` v1, one snapshot child, coalesced, killed at 8 s, the last
good state kept and marked stale on a failed read - never an empty list); every quick action's command line
comes from `DiskCommands.Build`, the one function the Disks job pages use, and anything with parameters or no
way back (new, export, compact, grow, seal, clone, pass, format, destroy) opens its **job page** in the shell
with the container chosen, so the page that holds a typed confirmation stays the only one; the rail's Disks
rows and the window's toolbar, menus and buttons draw their meanings from the one table in `DiskGlyphs.vb`;
the keyboard map is the data table `DiskShortcuts.All` that the key handler, every tooltip and the help
window all read (F6 / Shift+F6 go between the window's areas, the shell's too, through `PaneCycle.vb`; Menu /
Shift+F10 on the focused Help button open its menu, which is also the Help entry of the More menu); a control the build can never run (the Store build cannot mount) is **hidden**, not greyed
(`DiskStates.HiddenInBuild`, APP-BEHAVIOUR rule 11). Its gate is `--selftest` (`disk-snap:`, `disk-state:`,
`disk-matrix:`, `disk-quick:`, `disk-mgr:`, `disk-host:`, `disk-ui:`); `--capture-screens` also renders its
three guide pictures; `tests/vd_manual.md` sections 5b and 7 are what only a screen can prove.

**Sharing from Disk Manager** (SP-0149): `DiskSharing.vb` uses the existing command builder and Runner,
in the same serial mutation lane. The private `vd status json` snapshot adds `fms` with `availability`
(`ready`, `unavailable`, `not-capable`, `untrusted`, `communication`, `unsupported`) and `mode`
(`session`, `service`, `unknown`), plus per-disk `share_read_only`. Discovery is bounded and read-only;
an unavailable pipe never proves an absent installation. The dialog offers manual Share Manager launch
instructions, retry and an explicit installation link. No polling action launches or installs FMS.
Registration starts read-only, sealed stays read-only, and optional opening is separate from FMS
autostart consent. A registered mounted file disk transfers through explicitly approved local auto-off,
then clean unmount (which saves RAM), registration, and optional opening. Every step re-reads the live
snapshot and stops on failure, without remounting or restoring a policy when ownership is uncertain.
`DiskSharingTests.vb` adds `disk-share-manager:` self-test rows, including each injected failure in the
real step driver. Unregistered disks must first be added to the list; partition and unverified Store
worker controls are refused. Cross-project release evidence remains required by DISK-SHARE.

**Partition disks add one field pair and one more wire** (SP-0148 9.3; both local to FileDO and its GUI,
documented in their Go source). In `vd status json` every container row gains `carrier` (`file` or
`partition`); a partition row has `path` `""` and `locator` `fdpart:{GUID}` (a file row omits `locator`), so
the window keys it by name or locator, never by path; its `file` is `ok`, `missing` (not connected),
`different` (changed, or on two disks) or `unreadable`, and `clean` and `last_good_save` are null, because its
header needs consent to read. The disks themselves come from **`filedo vd disks json`**, schema
**`filedo.vd-disks` v1** (`vdisk_disks_windows.go`, read by `VdDisksDoc` in `DiskPartition.vb`; no elevation;
read when a partition row first appears, when a partition dialog opens and after a layout change, never polled):

- top level: `schema`, `version`, `available` (false only in the Store build), `reason` (omitted when empty;
  `store-build` there, with `disks` `[]`), `disks`.
- a disk: `number`, `model`, `bus` (token), `size`, `style` (`gpt`, `mbr`, `raw`, `unknown`),
  `logical_sector`, `physical_sector`, `online`, `read_only`, `removable`, `serial_present`, `usable`,
  `partitions` (an array, `[]` when none), `free`; omitted when empty or false: `guid` (the GPT disk id),
  `vendor`, `system`, `reason` (the refusal token), `warning` (set for a VHD/VHDX-backed disk).
- `free` is `[]` for a disk that is not GPT and **`null`** for a GPT disk with no free space of 64 MiB or
  more; a reader treats both as none. An extent: `offset` and `length` (bytes, 1 MiB-aligned; `offset` is what
  `vd new part .. at <offset>` takes), `usable`; omitted when empty: `reason`, `before`, `after` (the
  neighbours' names for a person).
- a partition: `number`, `guid`, `offset`, `length`, `type` (the GPT type GUID, or `MBR:xx`), `kind` (token),
  `fileDO`; omitted when empty: `name`, `attributes`, `letters`, `registered` (the name it is registered
  under here). A `fileDO` partition without `registered` is one this machine can `vd adopt fdpart:{guid}`.

Both readers ignore a field they do not know and refuse a version above 1; a new field is additive inside v1.

**The program can be started on a file.** `Program.StartupTarget` takes the first argument that is not a
switch and is a file on disk, and hands it to `ShellForm`, which opens the reveal page for a `.fd-sec` and
the secure page for anything else (SP-0005 9.4). Two consequences are load-bearing: a copy started on a
file does **not** stand down for the single-instance check - focusing another window would drop the file
the start was about - and each double-clicked container therefore gets its own window, which is what makes
"remove the copy now" belong to one reveal rather than to whichever ran last.

**A second plain start is the focus-only profile of `APP-ACTIVATION`** (0.13): no scheme, no pipe, no payload.
The session-local mutex `Local\FileDO.Shell` and the registered messages `FileDO.Shell.ShowShell` and
`FileDO.Shell.ShowDiskManager` are frozen anchors. `Program.WantsHandOver` decides who hands over (a start with
no file, after the first copy); `AppHost.AskWindow` sends the empty signal with `SendMessageTimeout` and
`SMTO_ABORTIFHUNG` inside `HandOverSendMs`; the fallback for a first copy that does not listen,
`Program.FocusWindow`, never waits on the other process (`ShowWindowAsync`) and does not claim a window the system
calls hung - the start then opens its own window after its 5 s wait, so a second launch never vanishes. The
`activation:` self-test rows hold the hung receiver, the empty signal and the file target; another account's
session and an elevated first copy are manual checks (the mutex is per session, a second account cannot open it).

**The shell consumes `APP-BEHAVIOUR` and `APP-STYLE`** (see "External contracts"). What that means in
code, each held by a gate:
- **No exception text on screen.** A caught exception goes to `ShellLog` (`%LOCALAPPDATA%\FileDO\
  filedo_win.session-*.log`, which Send logs sanitizes and packs), and the user gets `ShellDialog.Problem` - a cause named from the
  exception's *type* (`Problems.CauseKey`) and actions. `Program.Main` handles every exception nothing else
  caught the same way.
- **No system message box and no owner-less dialog.** Every question is a `ShellDialog` (owned, themed,
  Escape and the close box give the no-action answer); every common dialog gets `FindForm()`. A destructive question is a `DestructiveDialogs` definition: the safe answer holds the default focus and the acting button takes the `danger` role (APP-BEHAVIOUR rule 5, APP-STYLE section 4).
- **No `String.Format` on a translation** - `Localization.Format`, which never throws.
- **A running job is never lost.** A job row clicked mid-run keeps the running page; closing mid-run asks.

**The user sets the rail's width** (`SETTINGS-NAVIGATION` section 2 rule 8). The handle, its keys, its limits and the
narrow-layout behaviour are `Sza.UiKit`'s (0.12.0 and later), so every window of kind `Shell` has one. FileDO owes two
things: the handle's accessible name (`FileDoKitStrings` implements `IKitRailStrings`, string `rail_resize`) and the kept
width (`FileDoKitHost.LoadNavState` / `SaveNavState` carry `NavState.RailWidthUnits`). The width is kept per window in
design units: `ShellRailWidth` for the shell, the name it had before the kit owned the handle, and
`ShellRailWidth:<context key>` for any other window. Its gate is `--selftest` `rail-resize:*` (name, kept value per window,
and the handle on the live shell window driven by keyboard); a drag needs a screen. Never add a second handle beside the
kit's.

**The user sets the split of a list and its details** (the Disk Manager). The border is `Sza.UiKit`'s (0.13.0 and
later): height when the details stand below the list, width when a wide window puts them beside it; a double click or
Home gives the automatic size back. FileDO owes the handle's accessible name (`IKitDetailsStrings`, string
`details_resize`); the size is kept in the list's stored state (`ListState.DetailsHeightUnits` / `DetailsWidthUnits`).
Its gate is `--selftest` `details-resize:*` on the live window, the drag included (the thumb's events are raised).

**The child-process contract** (SP-0023 theme T7; `Runner.vb`): the child's stdin is redirected and closed
right after `Start()`, so every CLI prompt reads end-of-input and takes its safe branch (the system-drive
redirect's default is "redirect"; a delete, a wipe or an overwrite is "no"); a page that needs a "yes"
confirms it itself and passes the explicit token (`-y`, typed `WIPE`/`DELETE`/`MOVE`). Output is read as
UTF-8, batched into the pane every 100 ms with a bounded tail, and spooled to the report rather than held
whole. Non-elevated children run in a Job Object with kill-on-close, so a GUI that dies takes its
filedo.exe with it (programs a reveal opens break away and stay). The run report's `Command:` line goes
through the same redaction as history.json - `cmd/filedo/testdata/redaction/vectors.tsv` is read by both
the Go test and `--selftest` - and a reveal, `fdsec info|verify` or `unsecure .. start` report keeps the
verdict and the exit code only, never the output that names a sealed file. An empty password on a
Protect page travels as the visible `p:`; a real one only as `pe:FILEDO_SHELL_CRED`.

Five rules a change here must not break:
- **`Theme.vb` is the only file allowed to name a colour.** No `Color.`, `FromArgb` or `RGB(` anywhere
  else in the shell - and mixing two tokens counts as naming one, which is why `Theme.Blend` is private to
  it and a mix a view needs becomes a named palette role. `cmd/filedo/shell_contract_test.go` makes the
  search on every build. A mix is done in `Integer`: a `Byte` minus a larger `Byte` throws in VB, which is
  what once painted the light theme's selected rail row as a red cross.
- **No stock WPF control on a page.** A stock template paints its own light-theme colours, so its text is lost
  on the dark theme. Build controls through `WpfControlKit` (`WpfCheckOptions.vb`): it gives each one its
  `Kit.*` style, or one of FileDO's own three in `ControlStyles.xaml` (the filled button, the editable combo box, the password box).
  Status text takes the `*Ink` roles (`WpfControlKit.TextInk`); `Success`, `Info`, `Warning` and `Danger` are
  mark and fill tones. `--selftest` proves the controls (`control-ink:`).
- **The colour lab** (`SelfTestColourLab.vb`, FILEDO-0587; the Commander has its own) measures what is rendered,
  not the palette file: seven shell pages, a destructive dialog and a bench of control states are laid out
  unshown under light, dark and Windows high contrast. Rows are `colour-lab:gui:shell:<mode>:<element>`; the
  elements and floors (text 4.5:1, disabled and non-text marks 3:1) are `ColourElement.Shell` in the shared
  `filedo_commander/ColourInventory.vb`. A rendered element with no row there fails `unlisted`, a listed one
  that was not rendered fails `coverage`, so a new kind of element takes its row in the same change. Alone:
  `filedo_win.exe --selftest colour-lab` (about 3 s; no window, no registry write). Not covered: the Disk
  Manager window and its drawn disk map. Context menus stay Windows menus, as in the Commander.
- **The contact sheet** (`ContactSheet.vb`, FILEDO-0588) is the same lab picturing what it measures: one PNG per
  Commander scheme and mode and per GUI mode, for the owner's eye, never a gate. After a build, on the stage
  machine: `tests/colour-sheet.ps1 -Out <folder>` (it sets `FILEDO_COLOUR_SHEET` and runs both labs).
- **No fixed coordinates.** Layout comes from `TableLayoutPanel`, `FlowLayoutPanel`, docking and
  anchoring - a `System.Drawing.Point(..)` is exactly what a per-monitor-DPI window must not have.
- **A glyph is the vocabulary's drawing, and the drawing is the catalog's file.** The shell's icons are
  the `ICON-SET` Material filled paths vendored under `assets/glyphs/` by `assets/sync-icon-glyphs.ps1`
  and embedded in the exe; `Glyphs.vb` hashes each against `PROVENANCE.txt` before drawing it. A control
  names its meaning - `GlyphRef.Vocabulary("<id>")`, or `GlyphRef.Waiting("<proposed id>", ..)` with a
  Segoe stand-in while the catalog has no record - never a codepoint of its own. Mapping a new meaning is
  three edits: the id in the sync script's list, the import, and the control (the `icons:used` rows read the
  sources, so they prove a use only for an exe run from `bin\Release` or `dist\bin`; elsewhere they say
  "not proven" for every meaning only a button draws); never hand-edit the folder,
  and never drop `.gitattributes`' `-text` on it, or a checkout's line endings change every hash. The
  Explorer entries' and the `.fd-sec` type's icons are the same drawings as `.ico` files in
  `assets/menu-icons/`, written by `filedo_win.exe --write-menu-icons assets\menu-icons` (`MenuIcons.vb`)
  and never by hand; `--selftest` redraws each and fails on a stale one. The MSI, `fdsec register` and the
  packaged `FileDOShell.dll` all name them as `icons\<id>.ico` beside the exe. The same folder holds one
  **plated** icon, `app.disk-manager.ico` (the `content.disk-container` glyph, white on a rounded accent plate,
  colours `Theme.AppIconPlate` / `AppIconInk`): the Disk Manager window's and its Start menu shortcut's one picture
  (`DiskManagerIcon.vb` reads the embedded copy; the shell's rail row draws the plain glyph instead), told apart from the
  generic mono icon of the `.fdd` type by `--selftest` (`menu-icon:app.disk-manager:*`) and
  `TestMenuIcons_TheDiskManagerIconIsAPlateNotTheGenericGlyph`; `MenuIcons.AllIds` is the
  set that is written, embedded and counted (`msix/build-msix.ps1` asserts 9).
- **The DPI declaration is embedded in `app.manifest`.** `app.manifest` is linked directly into `filedo_win.exe`
  (`.NET 10` WPF); no separate `filedo_win.exe.config` file is needed or shipped.

Every user-visible string goes through `Localization.vb` in all five languages (`en`, `ru`, `uk`, `de`,
`fr`), in its `key|value` format - no `|` inside a value, `\n` for a line break, English as the fallback.
Two traps: VB rejects a **comment line inside an array initializer**, and a key added to English alone
will silently fall back rather than fail.

**In-app help (SP-0168, contract `CONTEXT-HELP`).** F1 and the `?` button (the `app.help` glyph, trailing
control of the first content row) call one resolver, `Help.vb`; both answer with the page of the surface on
screen, opened in the system browser from `help\<language>\<page>.html` beside the exe (the site's copy only when
that folder is missing; a Store run copies the folder to `%TEMP%\FileDO-help\<stamp>` first, because the browser
may not read the package folder). F1 is the window's own key - `RegisterHotKey` and keyboard hooks are refused by
`TestHelp_F1IsNeverAGlobalHotkey`. **The help map** is `docs/help/help-map.json`: one row per rail destination
and per window class, each with its form (`layer`, `page`, `both`, `inherit` or `none`), its help id, and a reason for
`inherit` and `none`; the `help:` rows of `--selftest` enumerate `RailRow.All` and the `Form` classes of the
assembly and fail a surface with no row, a row with no surface, a missing reason or a stale baseline line.
**Pages are a render target**: `HelpContent.vb` says which parts a page explains (names of the controls the
views give as `help:<id>`, `setting:<id>`), the words are the `help_*` keys of `HelpStrings{En,Ru,Uk,De,Fr}.vb`
(one `Partial Module`, merged into every language table by `Localization.GetDict`, so the usual locale parity
rows cover them), and `filedo_win.exe --build-help docs\help` writes `<language>\<page>.html` plus
`img\<page>.<language>.<theme>.png` from the real windows, with every numbered marker placed from the control
tree (`HelpCapture.vb`); it writes no setting of the user's. `FILEDO_HELP_ONLY=<page id>,<page id>` captures only
those pages again. A picture shows demo data only: a surface that reads this PC (the Sort to destinations, the
program paths) gets its demo value in `HelpCaptureScene.vb`. Never edit a generated page; edit the content or
the strings and regenerate. **Commander's pictures from reviewed stage output (FILEDO-0489):** on the stage machine
`scripts\check-commander-help-capture.ps1 -Exe <commander> -Out <folder> -Lang <one> -Theme <one>` writes the
pictures, their data and a manifest with the build's SHA-256; after the review,
`FILEDO_HELP_STAGE=<folder>` + `filedo_win.exe --build-help docs\help` writes Commander's pages (and the indices) from
those files byte for byte, captures nothing, and refuses a set short of any page, language or theme or whose data does
not match. The page set is copied into every channel (`build.ps1` MSI stage, `release.yml`
stage for the zip and MSI, `msix/build-msix.ps1`; the MSI harvests `help\**` with `<Files>`).
`packaging/check-help.ps1` (gate step `help-pages`, the twelfth) checks the set on disk - a page per surface in every language, the
anatomy, no request, links, pictures - and, given `-Exe`, regenerates it and compares (rung 2). Debt is
`docs/help/help-baseline.txt` (`page <help id>`, `ask <surface id>`), which may only fall: a line whose debt is
paid fails as stale. Traps: control names are shared by the views of one window ("help:run" is on the job page
and on Command), so a picture takes the visible one; VB is case-insensitive, so a local named `file`, `theme` or
`pageFile` hides `File`, `Theme` or `PageFile`; and a Friend function in a Module is visible in every file, so
helper names in the help modules stay Private unless they are an API.

**The command guide (SP-0204, FILEDO-0343).** Since FILEDO-0343 the window reads the command database
(`catalog/commands.json` plus `catalog/i18n/<lang>.json`, embedded by `FileDOWpf.vbproj` and parsed once by
`CommandCatalog.vb`). The Command page's operation list stays a plain `ComboBox`: `WpfCommandPageView.Operations` is the
database's Command page commands in its group order (the Disks group stays the Disk Manager's), then the page's own words
it has no row for (`help`). The original words (`BespokeOps`) keep their hand-built lines; every other command - `archive`,
`offload`, `mirror`, `select`, `chain`, `apply`, `receipt verify` and any new row - is built from its record: target,
source and destination captions from its object roles, one generated field per option (check box, value list or text
box with its range hint and tooltip), conflicting options greyed out, a value out of range, a clash or a missing required
option stopping Run with the reason under the fields. For every operation the target browse buttons follow the record's
object kinds, the hint under the list is the record's one line and the fixed check boxes take their tooltips from it;
a verb-first line whose words match one of the record's `destructiveWhen` sets asks for its `confirmationWord`, and a
`chain` line asks for the strongest word of its steps. Beside the list *Browse commands..* opens
`OperationPickerDialogSpec` (the database's commands the page builds, with their objects and safety level as columns and
as searched text); the rail's *About operations* row (`OperationGuidePageSpec`; the key stays `rail_job_commands`) lists
every user command of the database with an object filter (Drive, Folder, File, Network share, Container) and a safety
filter (Read-only, Undoable, Permanent), and shows the safety badges, the object kinds, the three paragraphs (what it
does, when to use it, what it changes), the option table with ranges and defaults and the example. *Use this command*
appears only for a command the page builds. The page's own captions live in `OperationStrings.vb`; no command text does.
The `--selftest` rows `catalog:loaded`, `i18n:phase2-<lang>` (every row's one line and three paragraphs in each
language), `opguide:matches-command-ops` and `catalog:jobs-agree` (every rail job of the database is registered, names
the same command and asks for Administrator when the database does) hold it together; `JobCatalogue.Register` takes
the database's elevation, while the pages keep their own per-answer destructiveness and reversibility. A new operation
is a catalog row and its five i18n entries (`packaging/check-command-catalog.ps1`); the help map has a row for the page
(`inherit` from Command) and for the dialog (`none`). A backup's result is named `<source>-<yyMMddHHmm>.zip`
(`.fd-sec` when sealed; `backup_cmd.go` `zipName`), and the catalog's `backup` texts, `op_backup`, `shell_bk_note`, the
five READMEs and the site's fd-sec guide all say so: a change to the name changes all of them.

**Remembered input (the Command and job pages).** `ShellSettings.vb` keeps, under the same `HKCU\Software\FileDO` key,
two path lists by role (`Recent_target`, `Recent_dest`), `RecentCommands` (REG_MULTI_SZ, newest first, 12 entries, a
repeat moves up) and the Command page's `CommandPage_Op`, `_Target` and `_Dest`. `Ui.ChooseFolder` is the one folder
dialog: it opens on the typed folder, else the newest remembered one for its role (a UNC path or a mapped network drive
is never probed), and remembers the pick; `JobView` and `CommandView` both use it, so the lists are shared. The rules
are in `ShellSettings.MayRemember`: nothing is remembered while run history is off, from a run with `nohist` or
`no_history`, or from a line that carries a literal password (`Runner.IsCredentialToken`); flags, the password and a
confirmation word are never stored, so a restored page can only ever show a line, never arm one. *Recent..* on the
Command page lists the commands and puts one back through `SetCommand` (the same path as *Open in Command*); its last
entry calls `ForgetRemembered`. The `memory` group of `--selftest` holds the lists, the gate and the page round trip.

**The drive list of a job page (`JobViewDrives.vb`).** Choosing a drive job lists the letters at once and reads each
drive's label, file system and sizes on a thread of its own (`SETTINGS-NAVIGATION` section 5 rule 2), at most one read
per drive at a time. A row gains its facts when its drive answers; the target box follows only while it shows a row
the page listed or the person picked, never a typed, dropped, browsed or delegated text. A kept row is restored by its
letter. Never read a drive on the window's thread here. The self-test turns the reads off
(`JobView.DriveReadsEnabled`) and hands the page the facts; the `page:drive-*` rows hold the rules.

**The unified UI contracts (SP-0169; `UI-SIZING`, `BUTTONS`, `BOOLEAN-OPTION`, `COLLAPSIBLE-GROUP`,
`SETTINGS-NAVIGATION`) - migration in progress, not conformant yet.** What is built and what a change here must
keep, each held by the `ui-contracts` group of `--selftest`:
- **The product's size profile.** `UiTokens.vb` is the one resolver of the ordinary-size tokens (pointer target 32,
  button padding 12, caption glyph 16, glyph gap 8, radius 4, group marker 16, option box 20); a covered component
  reads a token and turns it into device pixels with `Ui.Px`, never a literal, and the interface scale is composed
  once with the monitor's DPI. The input profile is the pointer one - an approved permanent variant, declared by the
  owner on 2026-10-02 and never changed by an input event; there is no touch profile in the shell. The supported
  scale range is 0.875 (compact) to 2.0, the declared smallest target 28 logical px; no size selector is exposed (a
  product decision not taken). Native combo, edit and list controls keep platform sizing.
- **Buttons.** `GlyphButton` draws a 4-radius rectangle of content width, never ellipsizes a caption (it wraps and
  the button grows) and honours `MinimumSize`, which is how `Ui.EqualizeRowHeights` gives one visual row one height.
  A dialog answer sits on the ordinary face with its hue on the glyph alone (state.ok affirmative, state.warning
  caution; Cancel and Close mono); only an irreversible confirmation's acting button is danger-filled.
  `ShellDialog.AnswerOrder` lays the answers out Cancel first and the acting answer last and sets the Tab order; the
  indices callers pass are unchanged, so the Go sweep over `ShellDialog.Ask` still reads them positionally.
  A button whose caption changes with its state (Stop / Remove copy / End run now, Show / Hide output) names its
  other states in `ReservedCaptionKeys` and is always as wide as the widest; the keys are resolved at measure
  time, so the reservation follows a language switch.
- **Boolean options.** Every boolean option is a `BooleanOption` (`BooleanOption.vb`), never a native `CheckBox`:
  it is a `CheckBox` subclass, so `Checked`, `CheckedChanged`, Space and the one named checkbox are unchanged, and
  it draws the rest itself - a vector box (20 units) at the reading start on the first heading line, the optional
  glyph, the name, an optional `app.help` `?` button (`OptionHelpSource`), and under them `Explanation` in the caption
  role, wrapping in `MaximumSize.Width` (or the width a dock layout proposes), never cut. Only the heading band - box,
  glyph, name - toggles a pointer click; the `?` button, the explanation and the background do not, and a disabled
  option toggles from no path and shows `DisabledReason`. When `HelpSource` is set, hover or focus on `?` opens a
  non-modal summary popup (kept open while the pointer traverses into it; dismissed on Escape), and activation opens a
  non-modal persistent full-explanation popup with a Close button and Escape dismissal returning focus to `?`; both derive
  from one source (`HelpContent` or literal text), and `LiveLanguage` updates both the accessible name and open popup
  text. Under D6, `SettingsPanel` wires `setting:commands` (`commandsCheck`) to `OptionHelpSource.FromHelpElement("settings", "setting-commands")`;
  self-explanatory options keep no `?` slot. A Settings row hands its description to the option as the explanation. A
  caller may still colour the caption through `ForeColor` (a destructive option that is on).
- **Groups.** A settings group's header is a `GroupHeader`: a filled state triangle at the reading start, a face that
  differs from the body, a bold caption, 32-unit height, the whole header toggling once. The shell rail's job groups
  are navigation parents and stay `RailEntry` rows.
- **The rail (settings navigation).** A rail row is the navigation token set: a 32 row, a 16 glyph, 8 from glyph to
  caption, a child row standing in 12 together with its glyph (`ShellForm.RailTargetHeight` reads
  `UiTokens.NavRow`; `RailEntry` turns every token into device pixels by the row's own scale). One glyph treatment
  for the whole rail, identity-coloured: a row inside a group draws in its group's hue (`RailRow.InheritGroupInk`),
  so no row is mono by its level. A group header is a parent with its own disclosure (the chevron at the trailing
  edge), never a destination; one child level. The shell rail is a work window's rail (SETTINGS-NAVIGATION 2.5 item
  J): its work pages are bound by sections 2, 4 and 5 too, the product's own settings are the Settings destination
  (theme and language its first group), About stays last, and a work page never holds an editor of a Settings value.
  The Disk manager row opens a window, so it is an **action row** (`RailEntry.IsAction`): the `nav.open-external`
  mark at the trailing edge, "Open in new window" as its spoken verb, never the selected page. The row, its shortcut
  and the pages' buttons open or raise the manager on the monitor of the shell window that asked
  (`AppHost.OpenDiskManager`, `WindowPlacement.BringTo`): a remembered placement on another screen gives way,
  keeping its size; one already on that screen stays as it was.
- **The narrow layout.** Below a client width of rail plus 480 (`ShellForm.NarrowContentWidth`, 720 design pixels)
  the rail becomes a navigation view of its own: the page fills the window, a button above the header (captioned
  Menu, the `nav.menu` meaning's name and drawing; `shell:pages`) opens the list in its place, and a chosen row or
  Escape brings back the page as it was left - nothing is rebuilt, a run goes on. The design minimum (760 outer)
  never reaches the breakpoint; only a screen whose working area is narrower than that at its scaling does.
- **The Disk manager's settings window** (`DiskSettingsDialog`) keeps page navigation too: the shell's own Settings
  and About rows on the start side, the shared settings panel or the About page beside them. A page switch never
  resizes the window or commits a value; About is built on its first visit.
- **About** carries the complete set: the product description (the store listing's lead sentence), the running
  build, the help index, the site's subject index, the site, every version with its downloads and updates (GitHub
  Releases), the source, the support page, the issue tracker, the privacy page, the licence text, the author's
  other tools and mail address, the related programs from the one inventory `Links.Related` (name and purpose line,
  two keys each, so a live language switch translates both), and the log export. Opening it contacts nothing.
- **Overflow policy (BUTTONS 4.3).** The shell's pages (every job page, Command, Settings, About, the Disk panel)
  have no More menu: every command stays on the page, and a command row is a wrapping flow that moves whole buttons
  to the next line. The flows that never wrap are not command rows but small units that must not come apart - a
  field with its own Browse button, the duplicate-move and list-file fields, the operation picker with its Browse
  commands button, the verdict glyph with its word, the Disk Manager's filter with its clear cross, the one-button
  bar that brings the detail pane back; each must fit the narrowest content width, which the narrow and
  large-text captures check. The Disk Manager's toolbar is the one panel with a More menu: New, Add, Mount, Unmount,
  Open, Save, More, Refresh, Settings, the FileDO window and Help stay visible and wrap, and More lists every action
  the selection allows in four groups - use, maintenance, sharing, destructive last - plus the window-wide items
  (mount an image, adopt, the shutdown guard, the Path and Since columns, the detail pane). The selection's actions
  are the row's context menu too, and the window-wide items have no other place than More, which never leaves the
  toolbar. Dialog answers are never in a More menu.
- **One id, one name, one path per command** (BUTTONS 2.1): a command the main window or the tray offers in more
  than one place is a row of `ShellCommands.vb` - stable id (`app.show`, `disks.manager` and the rest), the one label key
  its button, rail row and tray item read, its key in the main window, and `ShellCommands.Run`, the one path. The
  tray menu is a list of those ids; the Disk Manager's own commands are `DiskAction` and `DiskShortcuts.All`.
  A new tray item, main-window key or second place for a command is a table row first (`buttons:command-id:*`).
- **All agent-doable S1-S7 components and harnesses are built.** Remaining work is the release-tier gate, captures,
  timings and the owner's physical pass.
- **Complete-frame page timings** (slice S5, the last step of `filedo_win.exe ui-drive run --out <folder>`,
  `PageTiming.vb`): on the real screen, one sample per page change from the rail row's own click path to the frame
  the compositor presented (posted work run, pending paints painted, `DwmFlush`), with the handler's return kept
  beside it. First visits come from 20 fresh windows per page (each opened on About, pages in a rotated order, and
  20 more opened on Command for About), the window's own opening is a sample too, and warm visits are 20 rounds
  through every page in one window. `page-timings.csv` holds every raw sample, `page-timings.txt` the machine,
  system, runtime, build, language, DPI and scale and per page the count, nearest-rank p95, median and maximum. A
  page fails at warm p95 of 150 ms or more, first-visit p95 of 500 ms or more, two or more samples over its budget,
  a sample that never settled, or window objects growing across the warm rounds. Settings stay in process.
- **The component showcase** (slice S4, `filedo_win.exe ui-showcase capture --out <folder>`, `Showcase.vb`) builds the
  shared buttons (every rank and state, a stateful one, a capped caption), the boolean option's shapes (checked,
  unchecked, glyph, no explanation, disabled with reason, long translation, and local option help), an open and a
  shut group, the rail's row kinds and a destructive dialog in 18 combinations - every language at the ordinary size,
  light, dark and the high-contrast system colours, interface scale 0.875 to 2, text enlargement 1.5 on its own, the
  narrow width, and risky mixes (German at 2 with enlarged text in the narrow width) - and writes one picture per
  page and dialog, `geometry.csv` (targets, clipping, overlap, row heights, column width, dialog answers inside the
  dialog, contrast) and `summary.txt`; it exits 1 on any failed row. The interface scale is the resolver's and the
  monitor's DPI stays what it is; nothing is written to HKCU. Fonts do not follow the interface scale in the shell
  itself (D1, no size selector), so the showcase sets each component's font at scale times enlargement. The
  site's page layer took slice S6's kit re-vendor route instead of a local adapter (2026-11-17, working tree,
  uncommitted; recorded on the `PAGE-STYLE` registry row). Slices S1-S3 are shipped (`v2611110217`, `v2611171800`);
  both release gates ran their `ui-contracts` selftest rows all-or-nothing green, so the written gate rows are
  measured on the release builds. The registry migration entry carries the milestones and the final deadline
  (2026-12-31).

**Windows AutoPlay is separate from disk automounting.** The shared settings panel in the shell and
Disk Manager has a *Disable Windows AutoPlay* button. Only its click writes the current user's
`AutoplayHandlers\DisableAutoplay` DWORD to `1`, with a read-back before showing success
(`WindowsAutoPlay.vb`). This suppresses media arrival actions for all that user's drives and memory
cards, including USB drives; FileDO's scheduled mount tasks are unaffected. The adjacent button opens
`ms-settings:autoplay` so the user can inspect or reverse the Windows setting. Opening the panel and
running the GUI self-test never change AutoPlay. The Store build offers the Windows settings button
only, to keep this system preference outside package registry virtualization.

### The shell and help rules in short (moved from `AGENTS.md`)
- **GUI shell** ("The GUI shell"): `Theme.vb` alone names a colour; no fixed coordinates; every glyph is a
  vendored catalog drawing; both DPI files ship; every string goes through `Localization.vb` in five languages;
  no exception text on screen; every question is a `ShellDialog` whose safe answer is the default.
- **In-app help** ("The GUI shell"): the help map is **`docs/help/help-map.json`** (contract `CONTEXT-HELP`,
  SP-0168). F1 and the `?` button go through `Help.vb` only; `docs/help/<language>/*.html` and `img/` are
  **generated** by `filedo_win.exe --build-help docs\help` - edit `HelpContent.vb` or the `help_*` strings, never a
  page; a new window or rail destination needs a map row, and unwritten pages live in
  `docs/help/help-baseline.txt`, which only falls.

## App commands (`docs/cli-commands.json`, contract `APP-COMMANDS`)
`filedo <command>` asks the running `filedo_win.exe` to do something and ends with its answer as an exit code
(SP-0215 research; SP-0216 to SP-0219 build; SP-0220 documents). The pieces, so the next verb is one pass:

- **The manifest is the source.** `docs/cli-commands.json` lists every command with its risk class, cold start,
  time bound, options, exit codes and examples. `cmd/filedo/cli-commands.json` is its byte copy; `filedo.exe`
  embeds the gzip copy beside it (`cli-commands.json.gz`, and `command-help.json.gz` for the help catalogue,
  FILEDO-1643), written by `packaging/build-command-artifacts.ps1` and unpacked on first use
  (`embedded_catalogs.go`). `filedo_win.exe` embeds the docs file itself (`FileDOWpf.vbproj`); case C1 and the `internal-docs` step
  hold the copies equal. A new command is a manifest row first.
- **The front is Go** (`appcmd.go`, `appcmd_pipe_windows.go`): `main()` hands the command line to
  `appCommandMain` before anything loads; the manifest's verbs are reserved first words and win over a path
  probe, a batch line that carries one is refused (exit 10), every other first word keeps the target-first
  grammar. `commands`, `version` and the cold start are answered locally; the rest is forwarded with the raw
  arguments.
- **The first instance is VB** (`AppCommands.vb` for the parser, the risk gate and the verbs, `CommandListener.vb`
  for the pipe `FileDO_Commands_<userSid>_<sessionId>`, `RunSnapshot.vb` for the read-only job list,
  `SelfTestAppCommands.vb` for the self-test group `appcmd`). One command at a time, the current user only, never
  the network; busy (11) while a modal window is open, the program is closing, or the window thread does not
  take the command within 800 ms. The pipe name is a frozen anchor once shipped.
- **The six developer verbs** (`selftest run`, `help-pages build`, `screens capture`, `menu-icons write`,
  `ui-drive run`, `ui-showcase capture`) carry `exe: filedo_win.exe` and their old switches as aliases; the window program starts them
  from its own command line before it claims the first-instance mutex, never through the pipe, and
  `filedo.exe` neither reserves nor forwards them.
- **The one setting** (`ShellCommandsRestricted`, Settings, group *Windows and window positions*) is off until the
  person turns it on and is written by the Settings page only; every verb that goes through the pipe and is not
  `safe` (today the five job-host verbs `job run`, `job start`, `job continue`, `job move` and `job hold`, class
  `leaves-machine`) is refused with exit 12 until it is on, and `status` reports it.
- **The documents are renders or follow the manifest.** `docs/CLI.md` is written by `packaging/write-cli-docs.ps1`
  and never by hand. The commands guide (`docs/guides/commands.html` and its de and fr pages), the README
  section *Commands for Scripts and Agents* in the five languages, the privacy page's commands item and the
  Store listing's privacy summary are hand-written; `write-cli-docs.ps1 -Check` fails when a guide page leaves
  a manifest command out, and a new command is a row in each of the three pages and the five READMEs. The
  in-app help gains a related link on the Command and Settings pages and the Settings element
  `setting-commands`; the generated `docs/help` pages regenerate with `filedo_win.exe --build-help docs\help`.
- **Words passed from PowerShell** (FILEDO-0488): a string variable splatted with `@name` reaches `filedo` one argument per character, so `$h = 'nohist'` followed by `@h` arrives as the letters `n o h i s t`, and a drive-letter reading then fails on `N:\`. `replace-text` refuses that shape with exit 10 and names the letters; `list` and folder targets refuse the same splat with exit 10 and a plainer message. Pass the word bare (`nohist`) or splat an array (`$h = @('nohist')`, then `@h`).

### The command-line rule in short (moved from `AGENTS.md`)
- **The product's own command line** (`docs/CLI.md`): development agents read `docs/CLI.md` and run
  `filedo commands --json` to see what FileDO can be asked to do, and prefer `filedo status`, `filedo job list`
  and `filedo vd status json` to a screenshot when they need the product's state. `catalog/commands.json` and
  `catalog/i18n/{en,ru,uk,de,fr}.json` are the central command metadata database (`FILEDO-0341`): `packaging/build-command-artifacts.ps1`
  projects `docs/cli-commands.json` and `cmd/filedo/cli-commands.json` from them and chains `packaging/write-cli-docs.ps1`
  to regenerate `docs/CLI.md`, which is never edited by hand. That run writes code artifacts only: the README command
  tables and the site command pages are published documentation, written by the same script's `-Published` switch in
  release preparation (`FILEDO-1294`). `packaging/check-command-catalog.ps1` runs in
  `build.ps1 -Fast` and `-Test` to enforce schema integrity, 5-language key parity, house style, Go dispatcher/capability
  parity, and manifest projection freshness; `internal-docs` fails when `docs/CLI.md` is stale, when the manifest and the
  copy `filedo.exe` embeds differ, or when a commands guide page (en, de, fr) leaves a command out. A new command is a
  database entry in `catalog/commands.json` + `catalog/i18n/*.json` first (`APP-COMMANDS`), then re-projected.

## The product's pictures (`assets/identity/`, contract `PRODUCT-IDENTITY`)
FileDO's mark - the dark rounded plate, the "F", the speed bar and the squared "D" - is drawn once, as data, in
`assets/make-product-icons.ps1` (`Get-MarkShapes`). That drawing is the master (PRODUCT-IDENTITY rule 33): one run
replays it through GDI+ for every raster and writes it, path for path, as SVG in its three declared forms -
`assets/identity/master/filedo-mark.svg` (full, 64 px and up), `filedo-mark-medium.svg` (33-63 px, no track
accents) and `filedo-mark-small.svg` (32 px and below, the plate fills the square). Change the shapes, never an
output: every file below is a render target.

- **Renditions**, each listed with its SHA-256 in `assets/identity/identity-manifest.json` (written by the same
  run): `assets/icon.ico` (the exes, installer, window, taskbar, tray, Start menu, Explorer entry as `FileDO.ico`),
  `assets/icon.png` (README head), `docs/assets/filedo.png` (site favicon, guide header, hub card),
  `docs/assets/filedo.svg` and `docs/help/filedo-mark.svg` (byte copies of the medium form: the landing header and
  the help pages' title picture), `docs/help/favicon.png` (the help pages' icon), the two share images,
  `assets/identity/renditions/msix/` (the 19 package logos `msix/build-msix.ps1` copies) and
  `packaging/wix/banner.bmp` and `dialog.bmp` (the installer wizard's art).
- **The Store logo set** (`msix/store-logos/`) is rendered from the master SVG by `msix/make-store-logos.ps1`
  (headless Edge, about a minute: `assets/make-product-icons.ps1 -StoreLogos`, a release step); the manifest lists
  it with the hash of the drawing it was rendered from, and a set rendered from another drawing is a `NOTE`.
- **The checks:** `assets/make-product-icons.ps1 -Check` (about 1 s) writes nothing, redraws everything into a
  scratch folder and fails on a file that differs or on a retired second drawing (`assets/icon.svg`,
  `assets/icon-branded-512.png`, `packaging/wix/make-art.ps1`); `check-internal-docs.ps1` runs it, so the release gate (`internal-docs`)
  fails on a hand-edited or stale picture. The `PRODUCT-IDENTITY` checker in the catalog,
  `product-identity/reference/Test-ProductIdentity.ps1 -RepoRoot .`, holds the manifest (rung 2, run with
  `-Release` by `release.ps1` in the pre-flight so a stale `renderedFrom` row blocks a release before the tag);
  `-Sheet <file>.html` lays every rendition out side by side.
- **Help pages** (CONTEXT-HELP 0.6 items Q and R): `HelpPages.vb` writes the product picture before every page and
  index title and the favicon link; an element entry whose control is a `GlyphButton` with a vocabulary glyph shows
  that glyph's vendored SVG inline before its name (`HelpCapture.vb` reads the glyph off the window).
- **Not the product mark:** the Disk Manager's picture (`app.disk-manager`), the file-type icons and the menu icons
  are ICON-SET meanings, governed by ICON-SET and ICON-RENDER. The screenshots and the demo are captured from the
  real build by their own scripts. No diagram is drawn as a picture; the READMEs' layout tree is text.

### The picture rule in short (moved from `AGENTS.md`)
- **The product's pictures** ("The product's pictures"; contract `PRODUCT-IDENTITY`): the mark is drawn once, as data,
  in `assets/make-product-icons.ps1`; one run writes the master SVGs, every rendition (ICO, PNGs, site and help
  copies, share images, MSIX logos, installer art) and `assets/identity/identity-manifest.json`. Never edit or add a
  picture of the product by hand - change the drawing and rerun; `-Check` fails the release gate (`internal-docs`) on a stale or hand-made one.

## Site (`docs/`)
Hand-authored pages, **generated files** - the pages are edited in place and are not render targets;
`docs/sitemap.xml` is a render target of `packaging/write-sitemap.ps1` (each lastmod is the page file's last
commit date) and is never edited by hand; the two share images (`docs/assets/social-card.png`, 1200x630, and `social-preview.png`, 1280x640) are render targets of `assets/make-product-icons.ps1` ("The product's pictures" above). The component and channel table under "Choose how to install" in `docs/guides/install-and-explorer.html` and its de and fr pages (between the `install-matrix` markers) is a render target of `packaging/write-install-matrix.ps1`: each cell is read from `packaging/wix/FileDO.wxs` (setup EXE and MSI - the bundle shows the MSI's own feature tree), the winget installer manifest (winget and the ZIP) and `msix/AppxManifest.xml` as `New-FileDOManifest` stages the default Store build, and its row and cell words are in the script in five languages; `check-internal-docs.ps1` runs its `-Check`, so a packaging change fails the release gate (`internal-docs`) until the table is re-rendered. The command reference `docs/guides/cli-reference.html` and its de and fr pages show, between the `cli-reference` markers, Operations rendered directly from `catalog/commands.json` + `catalog/i18n` as collapsible full-width command blocks (shared with `packaging/write-site-commands.ps1`), plus the README grammar tables, read check subsections and Advanced Features rendered from Markdown by `packaging/write-cli-reference.ps1` (the English page carries the en, ru and ua blocks); their head, hero and footer are hand-written. The commands guide `docs/guides/commands.html` and its de and fr pages render their app, query, container-open and developer command blocks between `BEGIN/END GENERATED` markers directly from `catalog/commands.json` + `catalog/i18n` via `packaging/write-site-commands.ps1` (chained by `packaging/build-command-artifacts.ps1 -Published` alongside `packaging/write-readme-commands.ps1` and `packaging/write-cli-reference.ps1`). `check-internal-docs.ps1` runs `-Check` on all three generators: between releases a stale page is listed as documentation debt, and with `-Release` it fails until the pages are re-rendered. Commander's key reference `docs/commander/keys.html` and its de and fr pages show, between the `commander-keys` markers, both key schemes as tables that `packaging/write-site-keys.ps1` renders from `filedo_commander` source (`KeySchemes.vb`, the action table, the attached handlers and the `*Texts.vb` names), without building Commander; `check-internal-docs.ps1` runs its `-Check`, so a key map, handler or name change fails the release gate (`internal-docs`) until the pages are re-rendered (FILEDO-0531). A key on an action with no handler fails it too, unless the script lists that action as unwired. Its settings reference `docs/commander/settings.html` and the de and fr pages show, between the `commander-settings` markers, one section per page of the Settings window (rail order, groups, each row's name, hint, default and range in the program's words) that `packaging/write-site-settings.ps1` renders from `filedo_commander` source (`SettingsWindow.vb`, `SettingsPage*.vb` read through their row helpers, the `*Texts.vb` words, constants and `schemes\*.json`); a default computed at run time is a fixed phrase tied to its source expression, and an unknown row form fails; `check-internal-docs.ps1` runs its `-Check` (FILEDO-0532). `packaging/write-promo-checkpoint.ps1 -OutDir <folder>` writes the free-promotion metrics checkpoint by hand (at most fourteen days apart while outreach is active); no gate runs it. The tree index, the canonical page list and the redirect-stub rule
are in [`docs/README.md`](docs/README.md); adding a public page means running `packaging/write-sitemap.ps1`
in the same commit (the external-docs gate fails until the sitemap lists the page).

**The download buttons are rendered from the release manifest and refined at runtime (`PAGE-STYLE` 3.10, `SITE-EXPERIENCE` 0.6).**
`packaging/set-release-manifest.ps1` reads the published GitHub release (`gh release view`, refusing drafts,
pre-releases, or missing assets) and writes `packaging/release-manifest.json`.
`packaging/render-site-release.ps1` renders the release version (`#releaseVersion` / `#releaseTagLink`), release
date (`#releaseDate`), unhidden `#setupFile` (`#setupName`, `#setupMb`, `#setupHash`), and versioned
`#heroSetupLink`, `#setupLink`, `#zipLink`, and `#msiLink` into all five landing pages (`docs/index.html`,
`docs/de/index.html`, `docs/fr/index.html`, `docs/ru/index.html`, `docs/uk/index.html`), while `#releaseLink`
keeps the durable `releases/latest` URL beside them. The same run renders the asset names in the copy commands
of the install guide (every `FileDO-<stamp>-setup.exe` and `-windows-x64.msi` inside a `<div class="copybox">` of
`docs/guides/install-and-explorer.html` and its de and fr pages, SP-0166 F8); the prose in `data-l` spans keeps
the `FileDO-<version>` pattern, because a span is a translation unit a release must not change. The browser
`api.github.com` fetch stays only as a non-destructive runtime refinement (never overwriting `#releaseLink`).
`packaging/check-external-docs.ps1` (step `releasemanifest`) holds the manifest to `README.md` Version History
(newest or previous release) and holds all five landing pages and those copy commands to the manifest;
`release.ps1` runs the sync and commits `Sync site to v<stamp>`
after Store MSIX so `Get-TagSourceDrift` keeps verifying exact tag equality. Renaming an asset in
`release.yml` breaks manifest capture (`-setup.exe`, `-windows-x64.zip`, `-windows-x64.msi`). The installer is
**not code-signed**, and the landing page, the install guide and every README say so next to the download; if
that ever changes, those lines change in the same edit. The install band is compact by design: CSS hides
`.quickstart`, `.install-example` and any `.note` placed directly in `.install-panel`, so a caveat that
has to be seen goes inside `.download-block`.

**A reference page may be declared English only** (`SITE-STRUCTURE` rule 10): a row with its reason in
`$englishOnly` of `packaging/check-external-docs.ps1`. Such a page has no `data-l` spans, no de/fr mirror or
hreflang and no per-locale title, carries `data-page-lang="en"`, and is linked as "(in English)" from the other
languages. Today: `docs/commander/add-on-reference.html`. A change to `addon.json` or the add-on channel
(`filedo_commander/AddonManifest.vb`, `AddonHost.vb`, `AddonWiring.vb`) is documented there.

### The site rules in short (moved from `AGENTS.md`)
- **Site** ("Site"): hand-authored pages; the generated files (`docs/sitemap.xml`, written by
  `packaging/write-sitemap.ps1`, the two share images, drawn by `assets/make-product-icons.ps1`, and the
  install guide's component and channel table, written by `packaging/write-install-matrix.ps1` from the packaging files,
  and the command reference pages' rendered README parts, written by `packaging/write-cli-reference.ps1` from the five
  READMEs - re-run it after editing a README's Command Reference, read check or Advanced Features) are never edited by hand; release asset names are the download buttons' contract, and
  the installer is **not code-signed**, which every download surface says.
- **Every site page uses the full device width - never a centred column** (owner rule, `PAGE-STYLE` section 1
  "Use the available width"; the kit stays byte-identical, the override lives in `guides/guide.css` and the
  trailing block of each inline `<style>`; no px `max-width` caps on hero, lead, intro or sections). The
  landing's header carries the mark, the full name, Guides/Documentation, one language group; its footer the
  author and the other SZA tools. Pinned by `TestSurfaces_ThePagesUseTheFullWidth` and
  `TestSurfaces_TheFrontPageCarriesItsIdentity`; read the contract before touching page CSS.
- **A site address written outside the site** (README, Store listing source, workflow, `Links.vb`) goes in
  `packaging/site-held-addresses.json` too, or `check-external-docs.ps1` fails; a page that moves leaves a forwarder.
- **What the product is for is written once, in order**: `packaging/positioning-source.json` (check, tidy and move,
  erase, protect, virtual disks). The landing and its de/fr pages, the guides hub, the five READMEs, the Store listing
  source and the winget manifest list those pillars in that order or name the first ones; `check-external-docs.ps1`
  (step `positioning`) fails on a surface out of order. Change the order in the source first, then in every surface.
  The tag deny-list, the claim deny-list and the lead and tagline live in the same file (steps `tags`, `claims`, `lead`);
  add a word there in the same edit that introduces a channel's tag or description.

## Project shape and frozen anchors (full text)
Windows-first Go **CLI** (storage speed test, fake-capacity/counterfeit-flash detection, secure wipe,
fill, duplicate management) plus a co-shipped **WPF GUI** (`filedo_wpf/`, `filedo_win.exe`) - one
release, one tag, a companion binary, *not* a separate edition. Distributed on the desktop channels
(GitHub Release + winget + Microsoft Store) plus a direct-download setup EXE (and its bare MSI), and the own Scoop bucket `SerZhyAle/scoop-bucket`, whose `bucket/filedo.json` release step 7b brings to each release (`packaging/update-scoop-bucket.ps1`).

- **Source root.** Four `cmd/<binary>/` mains (`filedo`, `filedo-check`, `filedo-fill`, `filedo-test`) +
  shared top-level packages `fileduplicates/`, `helpers/`, `fsx/`, `statedir/`. **Multi-module**: 4
  separate `go.mod`/`go.sum`, mixed `go` language lines (1.25.0 / 1.21) but **one toolchain**: the root
  `go.mod`'s `toolchain go1.27.5` is what every channel builds with - `release.yml` installs it,
  `build.ps1` and `msix/build-msix.ps1` run go under `GOTOOLCHAIN=<pin>` (whatever Go is installed) and
  refuse to go on unless `go env GOVERSION` then reports the pin. Module path `filedo` (a frozen anchor).
- **Version shape.** Separator-less `yyMMddHHmm` (e.g. `2606120121`) - a sortable 10-digit integer. Git
  tag `v<stamp>`, validated by `release.ps1` as a real date newer than every `v\d{10}` tag before it
  prefixes the `v`, and stamped into the binaries via `-ldflags "-X main.version="`. Remapped
  mechanically for the PE `VS_VERSIONINFO` (`yy.M.d.HHmm`), the MSI and setup EXE
  (`yy.M.<minute of the month>` - Windows Installer compares three fields) and MSIX only; the table is
  in [`RELEASE.md`](RELEASE.md) "Version scheme".
- **Release-mechanics and automation** (`winget/`, `msix/`, `packaging/wix/`, `packaging/release-binaries.sha256`,
  and `scripts/bat/` for the five `.bat` helpers, while compiled binaries stay local-only in `dist/bin/` via `.gitignore`). `winget/` holds the three manifests and **nothing else**:
  `winget validate` is pointed at the directory and parses every file in it as YAML, which is why the
  manifest checker lives in `packaging/` (below) and not beside what it checks.
- **Frozen anchors** (reserve once; changing orphans installs): winget `PackageIdentifier
  SerZhyAle.FileDO`; WiX MSI `UpgradeCode 4d6b3b1f-7c8e-4a25-9f1d-8e3b2c5a7d91` (+ `HKLM\Software\FileDO`);
  the MSIX Identity `Name` **`SZA.FileDO`** and `Publisher` **`CN=F98ACEDB-1E22-4C39-AF63-F9FCFE807DCD`**
  (Store ID `9PH1LPCMRG83`, family `SZA.FileDO_fdk7e19xt9z9j`; reserved in Partner Center and recorded in
  `msix/identity.json`, live in the Store since 2026-09-23); Go module `filedo`; the 5 winget `PortableCommandAlias` names
  and the sixth, `filedo_commander`; the MSIX Application ids `FileDOGui`, `FileDOCommander` and `FileDO` (a renamed id
  orphans pins and launch targets); FileDO Commander's setup names (frozen from the first release that carries them):
  MSI features `Commander`, `CommanderDesktopShortcut`, `CommanderFolderMenu`, the public property `COMMANDER`, the
  `HKLM\Software\FileDO` values `CommanderPath`, `CommanderShortcut`, `CommanderDesktopShortcut`, and the folder verb
  key `FileDOCommander` with its `FileDO.RegisteredBy` mark; the
  document type id **`FileDO.SecureContainer`**; the disk container's extension **`.fdd`**, its ProgId
  **`FileDO.DiskContainer`** and its MSI feature id **`DiskContainerIntegration`** (SP-0004 spec 6.2: an
  association in users' registries outlives any rename, and a renamed feature drops the user's choice
  across an upgrade); the **FileDO GPT partition type GUID `6AFB315B-8976-4841-84EC-D30AFA89A33D`**
  ("FileDO disk container", FDD-FORMAT section 3.1: every partition carrier on a user's disk carries it, so a
  changed value would orphan them); and the fixed component GUIDs in `FileDO.wxs` (an MSI
  component keeps its GUID for the product's life, or an upgrade leaves the old copy installed); the
  **bundle `UpgradeCode 033d2348-b26c-477f-8885-c68d9cfff47f`** in `FileDO-bundle.wxs` - a separate
  identity from the MSI's, and what lets a setup EXE replace the previously installed one instead of
  adding a second entry to Apps and features.

## Canon hooks and recorded divergences (full text)
The plugin also **ships the enforcement hooks** described in canon `GITHUB_INTERACTION.md` section 6 and
`AI_USAGE.md` section 5 - the `find` guard, the `.ps1`- and cmdlet-in-Bash command-head guards, the
missing-interpreter and slash-argument checks, and the fire-and-forget guard. This repo registers **no
hooks of its own** (`.claude/settings.json` carries a permission entry only), so there is nothing here to
disarm and nothing to duplicate. Do not hand-wire a local copy of a canon hook.

**Recorded divergences** (canon `AI_USAGE.md`):
- The only agent-rules file with content is **`AGENTS.md`**; `CLAUDE.md` exists but is a bare pointer to
  this file and must never grow guidance of its own.
- The in-repo skills under `.claude/skills/{build,release}/` are **git-ignored** (`.gitignore` carries
  `.claude/` under its "Claude Code local config" comment) - local-only, never team-shared through git. An edit to
  a skill therefore cannot be committed; say so rather than reporting it as landed.

## Private verification artifacts (full text)
Screenshots of this machine, desktop or Explorer captures, raw test logs, dumps, recordings and
one-off capture scripts are local working material. Store them in this project's git-ignored
`temp/evidence/<run-id>/` directory (a dated, unique run id), relative to the repository root.
Never create or accumulate them in `tests/evidence/`,
`tests/`, the repository root, or another tracked directory. `tests/` is for reusable tests,
fixtures and checklists. Pass the project's temporary output directory explicitly to capture tools;
for example, `windows-stage.ps1 run -Base . -Push "dist\bin,msix\make-screenshots.ps1,scripts\filedo-cli.ps1,filedo_wpf\Localization.vb" -Command "& .\msix\make-screenshots.ps1 -Live -OutDir out" -Pull "out" -Out temp/evidence/<run-id>` for manual proof.

Raw evidence stays private: never stage it, force-add an ignored artifact, attach it to a PR/issue,
or upload it as a release asset. A tracked verification summary may record the build, commands,
exit codes, findings and a run id, after removing personal data; do not link to local evidence
from tracked documents or register it in `dev/DOCUMENT_REGISTRY.jsonl`. Before publishing any
image, inspect it for personal paths, filenames, account/device names, other windows and credentials.
Only deliberate product assets for the site or Store, captured with synthetic data and checked
for privacy, belong in their established asset directories. Do not use those directories for
manual verification output. `.gitignore` excludes `temp/`, plus `tests/evidence/` and `tmp/` as fallbacks;
ignore rules do not remove files already tracked by Git or erase prior commits.

## Working documents (`PLAN/`) (full text)
Specs, implementation plans, questionnaires and research notes live in `PLAN/` at the repository root,
which `.gitignore` keeps out of git. What the repository carries is documentation of the finished
product, written for an experienced user - the site, the READMEs, the listing sources. Never
`git add -f` a working document, and never link to one from a tracked file (this section included):
`PLAN/` is local to this machine, so whoever clones the repository does not have it.

**The id scheme** - this repo's answer to "ticket system and id scheme". A top-level specification is
`PLAN/FILEDO-XXXX_name.md`; everything downstream of it - work plan, tactical documents, questionnaires,
research and measurement output - lives in `PLAN/FILEDO-XXXX_name/`; an implemented and proven specification
moves, with its folder and its id, to `PLAN/DONE/`. Ids are `FILEDO-` plus four digits, assigned once, never
reused and never renumbered - the next one is one past the highest number anywhere under `PLAN/`, `DONE/`
included. The prefix was `SP-` until 2026-11-19 (names then had a space after the id): a ticket closed before
that day keeps its `SP-####` id, an open one kept its number under the new prefix, and the old id stays a name
of it (ledger field `formerIds`).
State is the `Status:` line inside each specification plus which of the two folders it sits in: the index
at `PLAN/README.md` carries ids, titles and links and deliberately no status. Material with no
specification behind it goes to `PLAN/notes/` and gets no id.

## External contracts: pointers and vectors (full text)
What this repository produces or consumes - each contract's id, version, role and what we owe it - is the
table in `dev/contracts/README.md` (local-only on maintainer checkouts), one pointer file per contract beside it;
the versions live in the pointers and nowhere else. The universal law (the contract changes before the code,
comply or amend, never deviate in silence) is the canon's `CONTRACTS.md`. Two rules are this repository's:

- **Cite by id, point in one place.** The comments in `fdsec/*.go` say "(FDSEC-FORMAT.md section 8)" and
  nothing more; elsewhere it is "(CLI-EVENT-STREAM rule 10)". Tracked files may cite a contract; they must not
  link to it or name its path - whoever clones this repository does not have that drive. A contract read against
  this repository and found not to bind it is listed, dated, at the end of the `dev/contracts/README.md`.
- **The vectors are the arbiter, and they are generated.** `fdsec/testdata/vectors/` is this repository's
  test fixture, produced by `FDSEC_WRITE_VECTORS=1 go test ./fdsec -run "TestVectors_Suite1|TestVectors_Suite2|TestVectors_Suite3"`
  (suite 2 in its `suite2/` subfolder, suite 3 in `suite3/`); the sealed-name boundary set of FDSEC-FORMAT 1.6
  sections 20 to 23 is a fourth folder, `names/`, written by `-run "TestVectors_Names$"` alone so the three older sets are
  never rewritten by it. The copy in the catalog's `secure-container/vectors/` is what an outside
  implementation checks itself against. Regenerate the fixture, then copy it across - never hand-edit either one.
