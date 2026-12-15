# FileDO commands

> This file is generated from [cli-commands.json](cli-commands.json) by `packaging/write-cli-docs.ps1`. Do not edit it by hand: change the manifest and run the script.

FileDO answers commands from scripts, scheduled tasks, shortcuts and development tools. Type `filedo <command>` in cmd or PowerShell. Command set version **1.1**: 11 user commands (10 on `filedo.exe`, 1 on `filedo_win.exe`), 6 developer tools that `filedo_win.exe` runs in its own process, and 4 non-forwarded console families.

To see what a FileDO on a machine can be asked, run `filedo commands --json`. It prints the manifest as shipped, starts no window, and is the same list as this file.

## How a command is answered

- `filedo.exe` carries the command to the FileDO window program (`filedo_win.exe`: the main window, the Disk Manager and the tray icon) when it is running. The carrying is a local pipe that only your own Windows account, in your own session, can reach - never the network. The running copy does the work and answers; `filedo` prints the answer and exits with its exit code.
- With no window program running, each command's own rule decides, as the table says: start it and ask it, do the work on the spot, or refuse with exit 11.
- Add `--json` to get the answer as one JSON line with `command`, `verdict`, `exitCode`, `status`, `reason`, `message` and operation-specific `data` (plus `numbers`, `items`, `filesLeft`, `reports` on console operations). In text mode, console operations end with `Result: <command> | <Verdict> (exit <N>[, reason: <r>])`.
- A command waits for the answer for at most its time bound. If the bound passes, `filedo` exits 2 and the running copy may still be working; it never reports a command done that it did not see end.
- One command is answered at a time. A second caller meets exit 11 (busy) when the first has not finished.
- FileDO's console verbs - `filedo C: info`, `filedo copy`, `filedo vd mount` and the rest of `filedo -?` - are listed under Command families below and share this same unified exit-code table, `--json` shape and `history.json` outcome fields (`command`, `exitCode`, `verdict`, `reason`, `targetKind`, `success`).

## Commands

| Command | What it does | Risk | With no window program running | Time bound |
| --- | --- | --- | --- | --- |
| `filedo commands` | Print the list of commands this product accepts. | safe | does the work on the spot | 5 s |
| `filedo version` | Print the product name, its version and the version of its command set. | safe | does the work on the spot | 5 s |
| `filedo status` | Say whether the FileDO window program is running and ready to take commands. | safe | refuses: exit 11, reason `not-running` | 2 s |
| `filedo show` | Bring the main window forward, opening it when the program runs without one. | safe | starts FileDO, then asks it | 10 s |
| `filedo quit` | Close the running window program cleanly; with none running there is nothing to do. A run in progress makes it refuse, unless --stop-jobs stops the runs first. | safe | does the work on the spot | 30 s |
| `filedo disk-manager show` | Bring the Disk Manager window forward, opening it (alone, without the main window) when the program has none. | safe | starts FileDO, then asks it | 10 s |
| `filedo settings show` | Open the Settings page of the main window, on the screen the person is using. | safe | starts FileDO, then asks it | 10 s |
| `filedo tray start` | Start the window program hidden, with its tray icon and no window; with a copy already running nothing changes. | safe | starts FileDO, then asks it | 10 s |
| `filedo job list` | List the runs in progress in the main window and the Disk Manager, and the operations waiting in the Disk Manager's queue. | safe | refuses: exit 11, reason `not-running` | 3 s |
| `filedo job stop` | Ask the runs in progress to stop gracefully, as the Stop button does, empty the Disk Manager's queue and wait until no run of that window is left. | safe | does the work on the spot | 60 s |
| `filedo_win.exe open` | Open a .fdd disk container or .fd-sec secure container in its own FileDO window, or open an already-mounted virtual disk drive in Explorer. | safe | does the work on the spot | no bound |

### `filedo commands`

Print the list of commands this product accepts.

- **Synopsis:** `filedo commands [--developer] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 5 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--developer` | bool | no | false | Include developer tooling verbs in the readable list. |
| `--json` | bool | no | false | Print the manifest itself as JSON. |

| Exit code | Meaning |
| --- | --- |
| 0 | printed |
| 10 | an unknown option |

Example (powershell):

```powershell
filedo commands --json | ConvertFrom-Json
```

Expect: exit 0; an object with a commands array; no window opens.

Example (cmd):

```bat
filedo commands
```

Expect: exit 0; one line per user command with its summary and the console families.

Example (cmd):

```bat
filedo commands --developer
```

Expect: exit 0; user commands, developer tools and the console families.

### `filedo version`

Print the product name, its version and the version of its command set.

- **Synopsis:** `filedo version [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 5 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the answer as one JSON line. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `product` | string | FileDO |
| `version` | string | the version of this filedo.exe |
| `cliVersion` | string | the version of the command set |

| Exit code | Meaning |
| --- | --- |
| 0 | printed |
| 10 | an unknown option |

Example (cmd):

```bat
filedo version
```

Expect: exit 0; one line with FileDO, its version and its cliVersion.

### `filedo status`

Say whether the FileDO window program is running and ready to take commands.

- **Synopsis:** `filedo status [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** done, at most 2 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `version` | string | the running copy's version |
| `pid` | int | its process id |
| `shellOpen` | bool | whether the main window exists |
| `managerOpen` | bool | whether the Disk Manager window is open |
| `trayHeld` | bool | whether the program stays alive for its tray icon with no window shown |
| `runningJobs` | int | runs in progress now, in the main window and the Disk Manager together |
| `acceptsRestrictedCommands` | bool | whether the Settings switch that lets other programs ask FileDO to work with files, the screen, the clipboard or the network is on |

| Exit code | Meaning |
| --- | --- |
| 0 | running and ready |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | not running, or busy |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo status
```

Expect: exit 0 while the window program runs and is ready, 11 otherwise.

Example (powershell):

```powershell
filedo status --json | ConvertFrom-Json
```

Expect: exit 0 and an object whose data holds version, pid and runningJobs, or exit 11 and reason not-running.

### `filedo show`

Bring the main window forward, opening it when the program runs without one.

- **Synopsis:** `filedo show [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** starts FileDO, then asks it
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Kept spellings:** `ui` (no answer, legacy), `gui` (no answer, legacy), `-ui` (no answer, legacy), (no arguments) (no answer, legacy), (no arguments) (filedo_win.exe, no answer, legacy), `--startup` (filedo_win.exe, no answer, legacy), `--legacy-builder` (filedo_win.exe, no answer, legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

| Exit code | Meaning |
| --- | --- |
| 0 | the main window is forward |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | busy, or filedo_win.exe is not beside filedo.exe |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo show
```

Expect: exit 0; one main window, the same program that was running.

### `filedo quit`

Close the running window program cleanly; with none running there is nothing to do. A run in progress makes it refuse, unless --stop-jobs stops the runs first.

- **Synopsis:** `filedo quit [--stop-jobs] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 30 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--stop-jobs` | bool | no | false | Stop the runs in progress gracefully, as the Stop button does, wait for them to end and then close. Without it a run in progress makes quit refuse, because the window's own Exit would ask the person. |
| `--json` | bool | no | false | Print the response line itself. |

| Exit code | Meaning |
| --- | --- |
| 0 | closed, or was not running |
| 1 | a window did not close |
| 2 | no answer within the bound, or with --stop-jobs a run did not end within it; the program is left open and the runs keep the stop that was asked |
| 10 | an unknown option |
| 11 | a run is in progress and --stop-jobs was not given, or the window program is busy |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo quit
```

Expect: exit 0 (errorlevel 0) when nothing runs.

Example (powershell):

```powershell
filedo quit; $LASTEXITCODE
```

Expect: 0 once the program closed, 11 while a run is in progress.

Example (powershell):

```powershell
filedo quit --stop-jobs; $LASTEXITCODE
```

Expect: 0 after the runs stopped and the program closed.

### `filedo disk-manager show`

Bring the Disk Manager window forward, opening it (alone, without the main window) when the program has none.

- **Synopsis:** `filedo disk-manager show [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** starts FileDO, then asks it
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Kept spellings:** `dm` (no answer, legacy), `-dm` (no answer, legacy), `--disks` (filedo_win.exe, no answer, legacy), `--startup --disks` (filedo_win.exe, no answer, legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

| Exit code | Meaning |
| --- | --- |
| 0 | the Disk Manager is forward |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | busy, or filedo_win.exe is not beside filedo.exe |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo disk-manager show
```

Expect: exit 0; the Disk Manager is in front; with no program running it is the only window that opens.

Example (powershell):

```powershell
filedo disk-manager show; $LASTEXITCODE
```

Expect: 0 once the Disk Manager is forward.

### `filedo settings show`

Open the Settings page of the main window, on the screen the person is using.

- **Synopsis:** `filedo settings show [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** starts FileDO, then asks it
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

| Exit code | Meaning |
| --- | --- |
| 0 | the Settings page is forward |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | busy, or filedo_win.exe is not beside filedo.exe |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo settings show
```

Expect: exit 0; the main window shows Settings, also when the program runs only as a tray icon.

Example (powershell):

```powershell
filedo settings show; $LASTEXITCODE
```

Expect: 0 once the Settings page is forward.

### `filedo tray start`

Start the window program hidden, with its tray icon and no window; with a copy already running nothing changes.

- **Synopsis:** `filedo tray start [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** starts FileDO, then asks it
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Kept spellings:** `--startup --tray` (filedo_win.exe, no answer, legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

| Exit code | Meaning |
| --- | --- |
| 0 | the program runs with its tray icon; a copy that was already running is left as it is |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | busy, or filedo_win.exe is not beside filedo.exe |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo tray start
```

Expect: exit 0; no window opens; the tray icon is the way back.

Example (powershell):

```powershell
filedo tray start; $LASTEXITCODE
```

Expect: 0 with the tray icon present and no window.

### `filedo job list`

List the runs in progress in the main window and the Disk Manager, and the operations waiting in the Disk Manager's queue.

- **Synopsis:** `filedo job list [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** done, at most 3 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `jobs` | array | one object per run: where (shell or manager), verb (the console verb of the run), state (running or queued), step (the name of the run's current step, empty when it has not named one) and percent (a whole number, null when the run has not said how much there is to do); no path and no name of the person's files; an empty array when nothing runs |

| Exit code | Meaning |
| --- | --- |
| 0 | listed (the array may be empty) |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | not running, or busy |
| 12 | the running copy is elevated and this caller is not |

Example (powershell):

```powershell
(filedo job list --json | ConvertFrom-Json).data.jobs.Count
```

Expect: the number of runs and queued operations; exit 11 when the window program is not running.

Example (cmd):

```bat
filedo job list
```

Expect: exit 0; one line per run with where, verb, state, step and percent, or a sentence saying nothing runs.

### `filedo job stop`

Ask the runs in progress to stop gracefully, as the Stop button does, empty the Disk Manager's queue and wait until no run of that window is left.

- **Synopsis:** `filedo job stop [--where <all|shell|manager>] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 60 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--where` | enum: all, shell, manager | no | all | Which window's runs to stop and wait for: shell is the main window (the Job page and the Command page), manager is the Disk Manager. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `stopped` | int | runs that were asked to stop; 0 when nothing ran |
| `cleared` | int | queued operations taken out of the Disk Manager's queue; 0 when the queue was empty |

| Exit code | Meaning |
| --- | --- |
| 0 | no run of that window is left, or none was running |
| 2 | a run did not end within the bound; the stop it was asked for stays requested and no run is ended by force |
| 10 | an unknown option or value |
| 11 | the window program is busy |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo job stop
```

Expect: exit 0 once no run is left.

Example (powershell):

```powershell
(filedo job stop --where manager --json | ConvertFrom-Json).data.stopped
```

Expect: the number of runs of the Disk Manager that were asked to stop.

### `filedo_win.exe open`

Open a .fdd disk container or .fd-sec secure container in its own FileDO window, or open an already-mounted virtual disk drive in Explorer.

- **Synopsis:** `filedo_win.exe open --path <file> [--mode <mount|mount-ro|unmount>]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, no bound of its own
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Default verb for:** `filedo_win.exe` (or just a path)
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Run by:** `filedo_win.exe` itself, in its own process (one window per target)
- **Kept spellings:** `{path}` (no answer, legacy), `--mount {path}` (implies `--mode=mount`, no answer, legacy), `--mount-ro {path}` (implies `--mode=mount-ro`, no answer, legacy), `--unmount {path}` (implies `--mode=unmount`, no answer, legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--path` | path | yes |  | The .fdd disk container, .fd-sec secure container, or file to open in its own window. |
| `--mode` | enum: mount, mount-ro, unmount | no | mount | For a .fdd virtual disk container: mount normally (or open its drive if already mounted), mount read-only, or unmount. |

| Exit code | Meaning |
| --- | --- |
| 0 | the container window opened and closed, or the already-mounted drive opened in Explorer |
| 10 | missing --path, an unknown option or mode, or an extra argument |
| 11 | the named file does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'open --path C:\v\work.fdd --mode mount-ro' -Wait -PassThru).ExitCode
```

Expect: 0 after the read-only mount window closes (or Explorer opens if already mounted); 11 when the file does not exist.

Example (cmd):

```bat
filedo_win.exe open --path C:\a\secret.fd-sec
```

Expect: opens its own window on the Reveal page without handing over to a running FileDO.

## Developer tools

Hidden from plain `filedo commands`; pass `filedo commands --developer` or `filedo commands --json` to list them.

| Command | What it does | Risk | With no window program running | Time bound |
| --- | --- | --- | --- | --- |
| `filedo_win.exe selftest run` | Developer tooling: run the window program's own gate and exit with its verdict, showing no window of its own. | safe | does the work on the spot | 600 s |
| `filedo_win.exe help-pages build` | Developer tooling: write the in-app help pages and their pictures, in every language and both themes, into a folder. | writes-user-data | does the work on the spot | 300 s |
| `filedo_win.exe screens capture` | Developer tooling: render the guide screenshots from the real windows into a folder. | writes-user-data | does the work on the spot | 300 s |
| `filedo_win.exe menu-icons write` | Developer tooling: write the Explorer menu icons into a folder and print each file written. | writes-user-data | does the work on the spot | 60 s |
| `filedo_win.exe ui-drive run` | Developer tooling: drive the real windows on the screen for the visual acceptance run and write its evidence into a folder; the person's own settings are restored afterwards. | writes-user-data | does the work on the spot | 600 s |
| `filedo_win.exe ui-showcase capture` | Developer tooling: render the showcase of the shared buttons, options, groups, navigation rows and a dialog at several sizes, palettes, languages and widths into a folder, with a geometry and contrast table. | writes-user-data | does the work on the spot | 300 s |

### `filedo_win.exe selftest run`

Developer tooling: run the window program's own gate and exit with its verdict, showing no window of its own.

- **Synopsis:** `filedo_win.exe selftest run`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 600 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--selftest` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Exit code | Meaning |
| --- | --- |
| 0 | every row passed |
| 1 | a row failed, or the gate crashed |
| 10 | an unknown option |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'selftest run' -Wait -PassThru).ExitCode
```

Expect: 0 when the gate passes (about 61 to 74 s).

### `filedo_win.exe help-pages build`

Developer tooling: write the in-app help pages and their pictures, in every language and both themes, into a folder.

- **Synopsis:** `filedo_win.exe help-pages build --out <folder>`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 300 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--build-help {out}` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | yes |  | The existing folder to write. The frozen spelling --build-help takes it as the next argument. |

| Exit code | Meaning |
| --- | --- |
| 0 | every file was written |
| 1 | a file could not be written |
| 10 | no folder given, or an unknown option |
| 11 | the named folder does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'help-pages build --out docs\help' -Wait -PassThru).ExitCode
```

Expect: 0 and the pages under docs\help.

### `filedo_win.exe screens capture`

Developer tooling: render the guide screenshots from the real windows into a folder.

- **Synopsis:** `filedo_win.exe screens capture --out <folder>`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 300 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--capture-screens {out}` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | yes |  | The existing folder to write. The frozen spelling --capture-screens takes it as the next argument. |

| Exit code | Meaning |
| --- | --- |
| 0 | every file was written |
| 1 | a file could not be written |
| 10 | no folder given, or an unknown option |
| 11 | the named folder does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'screens capture --out temp\shots' -Wait -PassThru).ExitCode
```

Expect: 0 and the pictures under temp\shots.

### `filedo_win.exe menu-icons write`

Developer tooling: write the Explorer menu icons into a folder and print each file written.

- **Synopsis:** `filedo_win.exe menu-icons write --out <folder>`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 60 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--write-menu-icons {out}` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | yes |  | The existing folder to write. The frozen spelling --write-menu-icons takes it as the next argument. |

| Exit code | Meaning |
| --- | --- |
| 0 | every file was written |
| 1 | a file could not be written, or the glyph catalog has a problem |
| 10 | no folder given, or an unknown option |
| 11 | the named folder does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'menu-icons write --out assets\menu-icons' -Wait -PassThru).ExitCode
```

Expect: 0 and the .ico files under assets\menu-icons.

### `filedo_win.exe ui-drive run`

Developer tooling: drive the real windows on the screen for the visual acceptance run and write its evidence into a folder; the person's own settings are restored afterwards.

- **Synopsis:** `filedo_win.exe ui-drive run --out <folder>`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 600 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--ui-drive {out}` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | yes |  | The existing folder to write. The frozen spelling --ui-drive takes it as the next argument. |

| Exit code | Meaning |
| --- | --- |
| 0 | the run passed |
| 1 | the run failed |
| 10 | no folder given, or an unknown option |
| 11 | the named folder does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'ui-drive run --out temp\evidence\run1' -Wait -PassThru).ExitCode
```

Expect: 0 when the driven run passes; it uses the screen while it runs.

### `filedo_win.exe ui-showcase capture`

Developer tooling: render the showcase of the shared buttons, options, groups, navigation rows and a dialog at several sizes, palettes, languages and widths into a folder, with a geometry and contrast table.

- **Synopsis:** `filedo_win.exe ui-showcase capture --out <folder>`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 300 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)
- **Run by:** `filedo_win.exe` itself, in its own process and never through the running window; developer tooling
- **Kept spellings:** `--capture-ui-showcase {out}` (legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | yes |  | The existing folder to write. The frozen spelling --capture-ui-showcase takes it as the next argument. |

| Exit code | Meaning |
| --- | --- |
| 0 | every file was written and every measurement passed |
| 1 | a file could not be written or a measurement failed |
| 10 | no folder given, or an unknown option |
| 11 | the named folder does not exist |

Example (powershell):

```powershell
(Start-Process .\filedo_win.exe -ArgumentList 'ui-showcase capture --out temp\evidence\showcase' -Wait -PassThru).ExitCode
```

Expect: 0, the pictures, geometry.csv and summary.txt under temp\evidence\showcase.

## Command families

These grammars are not forwarded through the running window program; each runs in `filedo.exe` and shares the unified exit-code vocabulary, `--json` answer shape and `history.json` outcome schema.

### `target-first`

Target-first and read-only console operations (info, list, sizes, hash, replace-text, text-info, wait, speed, test, fill, clean, cd, copy, compare, check, mkdir, delete, move, undo, wipe, backup, archive, offload, mirror, restore, rehash, select, chain, apply, receipt verify, from, hist). Every operation accepts --json for a single machine-readable answer line, and applicable operations accept run-mode modifiers --turbo/--fastest, --background/--bg and --verified/--verify-write.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** CLI-EVENT-STREAM
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does |
| --- | --- | --- | --- |
| `info` | `filedo <target> [info\|short] [--hash[=<algo>]] [--text] [--json]` | `--hash`, `--checksum`, `--text`, `--text-info`, `--json`, `short`, `json`, `nohist` | Show device, folder, file or share information (with drive health counters on devices, link targets on symlinks/junctions, and optional --hash/--text probes on files). |
| `copy` | `filedo copy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy files or folders with automatic strategy selection and safe no-replace writes (add replace to move overwritten versions to the Recycle Bin). |
| `fastcopy` | `filedo fastcopy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy files or folders using the fast multi-threaded strategy. |
| `synccopy` | `filedo synccopy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy files or folders with synchronized I/O. |
| `balanced` | `filedo balanced <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy files or folders with balanced HDD-to-HDD I/O. |
| `maxcopy` | `filedo maxcopy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy files or folders with maximum parallel workers. |
| `smartcopy` | `filedo smartcopy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Analyze source and target drives and run the selected copy strategy. |
| `safecopy` | `filedo safecopy <src> <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--exclude-dir <name>] [--exclude-file <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy from failing or damaged media with stalled-file skipping and retry. |
| `compare` | `filedo compare <src> <dst> [--strict] [--by-hash] [del <mode> [source\|target] [--allow-mismatch] [--yes]] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--strict`, `--by-hash`, `del`, `--allow-mismatch`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Compare two directory trees and optionally delete one side; --strict exits 1 on differences; --json leaves no report file. |
| `check` | `filedo check <path> [--resume] [--reset] [--dry-run] [--max-files <N>] [--max-duration <dur>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--resume`, `--reset`, `--dry-run`, `--max-files`, `--max-duration`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Read-sweep files to detect slow or unreadable media sectors. |
| `check-duplicates` | `filedo <target> cd [delete\|move <dir>] [-y] [--turbo\|--fastest\|--background\|--bg] [--json]` | `delete`, `move`, `-y`, `from list`, `from plan`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Find duplicate files and optionally delete or move them. |
| `backup` | `filedo backup <src> [to <dst>] [level <0-9>] [sec] [root] [--include-root] [skip-links] [gen <N>] [keep-days <N>] [keep-monthly] [y] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `level`, `sec`, `root`, `--include-root`, `skip-links`, `gen`, `keep-days`, `keep-monthly`, `verify`, `y`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Pack a folder, drive or share into a zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or sealed .fd-sec archive, or verify an existing backup. |
| `backup verify` | `filedo backup verify <backup.zip\|backup.fd-sec> [pe:<VAR>\|pf:<file>\|k:<keyfile>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Verifies a saved backup zip or sealed backup on demand without unpacking or changing it. |
| `archive` | `filedo archive <source>.. [to <dir-or-file>] [level <0-9>] [gen <1-999> [stem <name>] \| keep-days <1-999> [keep-monthly] [stem <name>]] [sec] [keep-zip] [verify] [del\|wipe] [--permanent] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `level`, `sec`, `keep-zip`, `gen`, `keep-days`, `keep-monthly`, `stem`, `verify`, `del`, `wipe`, `skip-links`, `--permanent`, `--yes`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Create a verified zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or .fd-sec archive and optionally delete or wipe sources after proof. |
| `archive list` | `filedo archive list <zip> [--json]` | `--json`, `nohist` | Lists the entries of a zip archive (also .apk, .apks, .aab, .jar, .msix, .appx) with their sizes and CRC-32; the archive is not changed. |
| `archive extract` | `filedo archive extract <zip> --entry <path> --out <file> [--replace] [--dry-run] [--json]` | `--entry`, `--out`, `--replace`, `--dry-run`, `--json`, `nohist` | Extracts one entry of a zip archive (also .apk, .apks, .aab, .jar, .msix, .appx) to a file and verifies its CRC-32. |
| `archive add` | `filedo archive add <zip> <file>.. [--name-in-archive <path>] [--replace] [--dry-run] [--json]` | `--name-in-archive`, `--replace`, `--dry-run`, `--json`, `nohist` | Adds files to an existing zip archive (also .apk, .apks, .aab, .jar, .msix, .appx) in the order given; every other entry keeps its stored bytes. |
| `offload` | `filedo offload <source> [to] <destination> [--strategy <auto\|balanced\|fast\|sync\|max\|safe\|rescue>] [--reclaim] [--keep-empty-dirs] [--permanent] [--yes] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `--strategy`, `--reclaim`, `--per-file`, `--keep-empty-dirs`, `--permanent`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Copy or merge a file or folder into a destination, verify SHA-256 read-back, and recycle verified sources. |
| `mirror` | `filedo mirror <source> [to] <destination> [--strategy <auto\|balanced\|fast\|sync\|max\|safe\|rescue>] [--prune\|--no-prune] [--verify] [--by-hash] [--allow-empty-source] [--keep-empty-dirs] [--yes] [--permanent] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `--strategy`, `--prune`, `--no-prune`, `--verify`, `--by-hash`, `--allow-empty-source`, `--keep-empty-dirs`, `--permanent`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Mirror a source folder to a destination with empty-source protection, optional SHA-256 verification and undoable pruning. |
| `restore` | `filedo restore <archive> [to <dst>] [suffix] [del] [y] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `suffix`, `del`, `y`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Unpack a backup zip or sealed backup into a fresh folder without overwriting existing files. |
| `wipe` | `filedo <target> wipe [--yes] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--yes`, `--force`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Empty a folder or overwrite and remove one file; dangerous targets always require interactive console confirmation. |
| `delete` | `filedo delete <target>.. [--yes] [--permanent] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--yes`, `--force`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Move files, folders or patterns to the Windows Recycle Bin and return a numbered undo run. |
| `mkdir` | `filedo mkdir <path>.. [--dry-run] [--plan-out <plan.json>] [--atomic] [--permanent\|--no-undo] [--json]` | `--dry-run`, `--plan-out`, `--atomic`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Create one or several folders with missing parents; exits 0 when already there, refuses files and protected targets. |
| `move` | `filedo move <src>.. [to] <dst> [--replace] [--yes] [--permanent] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--replace`, `replace`, `--yes`, `--force`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Move files or folders with an undo run number; --replace moves overwritten targets to the Recycle Bin. |
| `undo` | `filedo undo [list [--limit <N>] [--all] \| <run-id>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `list`, `--limit`, `--all`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | List recent undoable runs or restore a run by its number without overwriting newer conflicting files. |
| `rehash` | `filedo rehash <path> [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Rewrite eligible files in place with a new SHA-256 and bounded size delta (to compute or verify checksums without modifying files, use hash). |
| `list` | `filedo list <path> [--name <glob>] [--newer <age\|date>] [--older <age\|date>] [--min-size <size>] [--max-size <size>] [--sort <name\|size\|mtime>] [--asc\|--desc] [--limit <N>] [--depth <N>] [--type <file\|dir\|all>\|--dirs] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--name`, `--newer`, `--older`, `--min-size`, `--max-size`, `--sort`, `--asc`, `--desc`, `--limit`, `--depth`, `--type`, `--dirs`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | List files by name pattern, modification age and size with sorting, limits and full totals. |
| `select` | `filedo select <root> [<list-filters..>] [--strict] [--detail-file <path> [--overwrite]] [--yes] --then <archive\|copy\|move\|delete\|hash\|replace-text> [<action-args..>]` | `--name`, `--newer`, `--older`, `--min-size`, `--max-size`, `--sort`, `--asc`, `--desc`, `--limit`, `--depth`, `--strict`, `--detail-file`, `--overwrite`, `--yes`, `--then`, `--dry-run`, `--atomic`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Filter files under a root folder by pattern, age, size and depth, then run --then action (archive, copy, move, delete, hash, replace-text). |
| `sizes` | `filedo sizes <path> [--depth <N>] [--limit <N>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--depth`, `--limit`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Sum subfolder sizes and file counts, sorted largest first, with grand totals. |
| `hash` | `filedo hash <path> [--algo <sha256\|sha1\|md5>] [--sha256\|--sha1\|--md5] [--expect <hex> \| --write <file> [--force] [--verified] \| --check <file>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--algo`, `--sha256`, `--sha1`, `--md5`, `--expect`, `--write`, `--check`, `--force`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Compute SHA-256, SHA-1 or MD5 checksums, compare with an expected value, or write (--verified supported with --write) and verify saved checksum lists (read-only; to rewrite files with a new SHA-256 in place, use rehash). |
| `replace-text` | `filedo replace-text <target>.. (--old-file <path> --new-file <path> \| --pairs <json> \| --insert-after <text\|line> --new-file <path> \| --insert-before <text\|line> --new-file <path> \| --append --new-file <path> \| --delete-lines <from>-<to>) [--regex] [--expect <N\|all>] [--dry-run] [--allow-shrink] [--allow-empty] [--encoding <name>] [--no-undo] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--old-file`, `--new-file`, `--pairs`, `--regex`, `--insert-after`, `--insert-before`, `--append`, `--delete-lines`, `--expect`, `--all`, `--dry-run`, `--allow-shrink`, `--max-shrink`, `--allow-empty`, `--encoding`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Replace plain text or .NET regex patterns (--regex) and insert, append or delete lines, preserving encoding, BOM, line endings and trailing newline with count, shrink, empty and binary refusals and atomic all-or-nothing writes. |
| `text-info` | `filedo text-info <path>.. [--name <glob>] [--depth <N>] [--only-mixed] [--only-issues] [--include-binary] [--include-git] [--limit <N>] [--encoding <name>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `--name`, `--depth`, `--only-mixed`, `--only-issues`, `--include-binary`, `--include-git`, `--limit`, `--encoding`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Report file or folder text encoding, BOM, line endings, mixed line endings and broken/unexpected characters (read-only). |
| `read-text` | `filedo read-text <file> [--lines <from>-<to>] [--head <N>] [--tail <N>] [--max-bytes <size>] [--encoding <name>] [--json]` | `--lines`, `--head`, `--tail`, `--max-bytes`, `--encoding`, `--json`, `nohist` | Read a text file or line range as UTF-8, reporting its encoding, BOM and line endings while refusing binary or oversized files (read-only). |
| `wait` | `filedo wait [<path>] (--exists \| --absent \| --stable [<dur>] \| --unlocked \| --contains <text>.. [--from-start] \| --pid <N>) --timeout <dur> [--poll <dur>] [--json]` | `--exists`, `--absent`, `--stable`, `--stable-for`, `--unlocked`, `--contains`, `--from-start`, `--pid`, `--timeout`, `--poll`, `--json`, `nohist` | Wait until a file, folder, log line or process meets a condition, with a mandatory timeout and last-state reporting (read-only). |
| `speed` | `filedo <target> speed [size\|max] [nodel] [short] [--json]` | `size`, `max`, `nodel`, `short`, `--json`, `nohist` | Measure sequential write and read speed on a drive, folder or share. |
| `fill` | `filedo <target> fill [size] [del] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `size`, `del`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Fill free space with verifiable FileDO test files. |
| `fill verify` | `filedo <target> fill verify [--background\|--bg] [--json]` | `--background`, `--bg`, `--json`, `nohist` | Verify FileDO fill test files on a target. |
| `clean` | `filedo <target> clean [--yes] [--background\|--bg] [--json]` | `--yes`, `--background`, `--bg`, `--json`, `nohist` | Delete FileDO test files (FILL_*.tmp, speedtest_*.txt) verified by name and content. |
| `test` | `filedo <target> test [count] [del] [--background\|--bg] [--json]` | `count`, `del`, `--background`, `--bg`, `--json`, `nohist` | Run the fake-capacity detection test on a drive, folder or share. |
| `probe` | `filedo <drive> probe [yes] [fix] [--json]` | `yes`, `fix`, `--json`, `nohist` | Fast raw-sector fake-capacity probe on a local drive (requires administrator). |
| `recover` | `filedo <drive> recover [yes] [format] [--json]` | `yes`, `format`, `--json`, `nohist` | Attempt chkdsk and optional quick format recovery on a local drive (requires administrator). |
| `from` | `filedo from <list.lst> [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Run a .lst batch file of FileDO commands in sequence. |
| `chain` | `filedo chain (<step-cmd>.. \| --step <cmd> [--as <name>] [--require <gate>] \| - \| --stdin \| --file <path>) [--detail-file <path> [--overwrite]] [--continue-on-error\|--stop-on-error] [--no-undo] [--dry-run] [--atomic] [--max-duration <dur>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--step`, `--as`, `--require`, `--stdin`, `--file`, `--detail-file`, `--overwrite`, `--continue-on-error`, `--stop-on-error`, `--no-undo`, `--dry-run`, `--atomic`, `--max-duration`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Run inline, stdin or file-defined sequences of FileDO steps with pre-flight checks, placeholders and result gates. |
| `apply` | `filedo apply <plan.json> [--on-conflict <keep\|replace\|newer\|rename\|fail>] [--yes] [--permanent] [--dry-run] [--atomic] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `--on-conflict`, `del`, `move`, `--yes`, `--permanent`, `--dry-run`, `--atomic`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Apply a previously saved --plan-out JSON plan after verifying pre-apply file identity snapshots match disk. |
| `receipt verify` | `filedo receipt verify <proof.json> [--check-files] [--background\|--bg] [--json]` | `--check-files`, `--background`, `--bg`, `--json`, `nohist` | Validate a --receipt JSON integrity seal and optionally verify recorded output file sizes and SHA-256 digests on disk. |
| `hist` | `filedo hist [count] [--json]` | `count`, `--json` | Show recent FileDO command history entries. |
| `vm start` | `filedo vm start <guest> [--wait <dur>] [--json]` | `--wait`, `--json`, `nohist` | Start one Hyper-V guest by name and wait for it to run. |
| `vm stop` | `filedo vm stop <guest> [--wait <dur>] [--json]` | `--wait`, `--json`, `nohist` | Shut one Hyper-V guest down through its own shutdown and wait for it to be off. |

### `fdsec`

Password-protected .fd-sec secure containers (secure, unsecure, reveal, fdsec info/verify/register/unregister). Every verb accepts --json for a single machine-readable answer line.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** FDSEC-BEHAVIOUR
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does |
| --- | --- | --- | --- |
| `secure` | `filedo <target> secure [to <dst>] [rename] [suite2] [del\|wipe] [-y] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `to`, `rename`, `suite2`, `del`, `wipe`, `-y`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Pack a file, mask or folder into a password-protected .fd-sec container. |
| `unsecure` | `filedo <container> unsecure [here\|to <dst>] [rename] [start] [del] [-y] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `here`, `to`, `rename`, `start`, `del`, `-y`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Restore the original file or folder from a .fd-sec container. |
| `reveal` | `filedo <container> reveal [-rw] [--stop-file <path>] [pe:<VAR>\|pf:<file>\|k:<key>] [--background\|--bg] [--json]` | `-rw`, `--stop-file`, `pe:`, `pf:`, `k:`, `--background`, `--bg`, `--json`, `nohist` | Open one .fd-sec container in its app inside a swept sandbox (requires --stop-file with --json). |
| `fdsec info` | `filedo fdsec info <container> [pe:<VAR>\|pf:<file>\|k:<key>] [--json]` | `pe:`, `pf:`, `k:`, `--json`, `nohist` | Read authenticated container suite, format version and size metadata. |
| `fdsec verify` | `filedo fdsec verify <container> [pe:<VAR>\|pf:<file>\|k:<key>] [--background\|--bg] [--json]` | `pe:`, `pf:`, `k:`, `--background`, `--bg`, `--json`, `nohist` | Verify every chunk and digest of a .fd-sec container without writing plaintext. |
| `fdsec register` | `filedo fdsec register [-all-users] [--json]` | `-all-users`, `--json` | Register the File DO.. Explorer menu and .fd-sec file type. |
| `fdsec unregister` | `filedo fdsec unregister [-all-users] [--json]` | `-all-users`, `--json` | Remove FileDO-marked Explorer menu entries and .fd-sec file association. |

### `vd`

Virtual disks (.fdd containers and FileDO GPT partitions, 32 verbs). Every verb accepts --json for a single machine-readable answer line.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** FDD-BEHAVIOUR
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does |
| --- | --- | --- | --- |
| `vd new` | `filedo vd new <file.fdd\|part> <size> [profile] [fs] [pe:<VAR>\|pf:<file>] [force] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `part`, `profile`, `fs`, `pe:`, `pf:`, `force`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Create a new .fdd virtual disk container or partition disk. |
| `vd mount` | `filedo vd mount <container\|name> [letter] [ro] [pe:<VAR>\|pf:<file>] [--json]` | `letter`, `ro`, `pe:`, `pf:`, `--json`, `nohist` | Mount a .fdd container or registered disk as a drive letter. |
| `vd run` | `filedo vd run <container\|name> (<step-cmd>.. \| --step <cmd> \| - \| --file <path>) [letter] [ro\|rw] [nosave] [verify] [--unmount-retry <dur>] [pe:<VAR>\|pf:<file>] [--dry-run] [--atomic] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `letter`, `ro`, `rw`, `nosave`, `verify`, `--unmount-retry`, `--dry-run`, `--atomic`, `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Mount a .fdd virtual disk container, run one FileDO command or chain with {root}/{drive} placeholders, save on success and unmount. |
| `vd unmount` | `filedo vd unmount <container\|name\|letter> [nosave] [force] [--json]` | `nosave`, `force`, `--json`, `nohist` | Unmount a mounted virtual disk. |
| `vd info` | `filedo vd info <container\|name> [--json]` | `--json`, `nohist` | Show header metadata for a .fdd container or partition disk. |
| `vd verify` | `filedo vd verify <container\|name> [pe:<VAR>\|pf:<file>] [--background\|--bg] [--json]` | `pe:`, `pf:`, `--background`, `--bg`, `--json`, `nohist` | Verify container structure and data integrity. |
| `vd export` | `filedo vd export <container\|name> <out.img> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Export a virtual disk's raw volume image. |
| `vd save` | `filedo vd save <container\|name\|letter> [--json]` | `--json`, `nohist` | Flush and save dirty RAM-profile disk blocks to its container. |
| `vd compact` | `filedo vd compact <container\|name> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--json`, `nohist` | Reclaim unused space inside a .fdd container. |
| `vd grow` | `filedo vd grow <container\|name> <size> [pe:<VAR>\|pf:<file>] [--background\|--bg] [--json]` | `pe:`, `pf:`, `--background`, `--bg`, `--json`, `nohist` | Increase the logical size of a .fdd container. |
| `vd format` | `filedo vd format <container\|name> [fs] [force] [pe:<VAR>\|pf:<file>] [--json]` | `fs`, `force`, `pe:`, `pf:`, `--json`, `nohist` | Format the volume inside a virtual disk container. |
| `vd chkdsk` | `filedo vd chkdsk <container\|name> [fix] [force] [pe:<VAR>\|pf:<file>] [--json]` | `fix`, `force`, `pe:`, `pf:`, `--json`, `nohist` | Check or repair the filesystem inside a virtual disk. |
| `vd seal` | `filedo vd seal <container\|name> <out.fdd> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Seal a virtual disk into an encrypted copy. |
| `vd clone` | `filedo vd clone <container\|name> <out.fdd> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Clone a virtual disk into a new container with a fresh id. |
| `vd pass` | `filedo vd pass <container\|name> [pe:<VAR>\|pf:<file>] [--json]` | `pe:`, `pf:`, `--json`, `nohist` | Change the password or key of a virtual disk. |
| `vd destroy` | `filedo vd destroy <container\|name> [force] [--json]` | `force`, `--json`, `nohist` | Permanently destroy a virtual disk container or partition. |
| `vd list` | `filedo vd list [--json]` | `--json`, `nohist` | List registered virtual disk containers. |
| `vd status` | `filedo vd status [json\|--json]` | `json`, `--json`, `nohist` | Show mounted virtual disks, transport state and shutdown guard status. |
| `vd add` | `filedo vd add <file.fdd> [name] [--json]` | `--json`, `nohist` | Register an existing .fdd container by name. |
| `vd forget` | `filedo vd forget <name\|file.fdd> [--json]` | `--json`, `nohist` | Remove a container from the registry without deleting its file. |
| `vd auto` | `filedo vd auto <name> <on\|off> [--json]` | `on`, `off`, `--json`, `nohist` | Enable or disable automatic mount at logon for a registered disk. |
| `vd share` | `filedo vd share <name> [options] [--json]` | `on`, `off`, `ro`, `--json`, `nohist` | Configure sharing of a virtual disk through FMS for Windows. |
| `vd open` | `filedo vd open <name> [pe:<VAR>\|pf:<file>] [--json]` | `pe:`, `pf:`, `--json`, `nohist` | Open a shared virtual disk in FMS for Windows. |
| `vd close` | `filedo vd close <name> [force] [--json]` | `force`, `--json`, `nohist` | Close a shared virtual disk in FMS for Windows. |
| `vd autostart` | `filedo vd autostart <name> <on\|off> [--json]` | `on`, `off`, `--json`, `nohist` | Toggle shared-disk autostart in FMS for Windows. |
| `vd stop` | `filedo vd stop [--json]` | `--json`, `nohist` | Stop idle virtual disk block servers when nothing is mounted. |
| `vd disks` | `filedo vd disks [json\|--json]` | `json`, `--json`, `nohist` | List physical disks and free GPT space for partition containers. |
| `vd image` | `filedo vd image <container\|name> <out.img> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--json`, `nohist` | Export a raw image of a partition virtual disk. |
| `vd adopt` | `filedo vd adopt <locator> [name] [--json]` | `--json`, `nohist` | Adopt an existing FileDO GPT partition into the registry. |
| `vd guard` | `filedo vd guard <status\|install\|remove> [--json]` | `status`, `install`, `remove`, `--json`, `nohist` | Inspect, install or remove the shutdown save guard. |
| `vd register` | `filedo vd register [-all-users] [--json]` | `-all-users`, `--json`, `nohist` | Register the .fdd file association and Explorer verbs. |
| `vd unregister` | `filedo vd unregister [-all-users] [--json]` | `-all-users`, `--json`, `nohist` | Remove the .fdd file association and Explorer verbs. |

### `query`

Read live Windows facts and local file history without opening the FileDO window.

- **Executable:** `filedo.exe`
- **Usage:** `filedo query help`
- **Exit contract:** CLI-EVENT-STREAM
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does |
| --- | --- | --- | --- |
| `query system` | `filedo query system [--json]` | `--json`, `nohist` | Show the Windows build, native architecture, uptime, logical processor count and physical memory. |
| `query cpu` | `filedo query cpu [--json]` | `--json`, `nohist` | Sample overall Windows CPU utilization over a short interval. |
| `query processes` | `filedo query processes [--name <exe>] [--json]` | `--name`, `--json`, `nohist` | List running executables with PID, parent PID, path, working-set memory and start time, or filter by exact executable name. |
| `query drives` | `filedo query drives [--json]` | `--json`, `nohist` | List local drive letters with volume label, filesystem, total/free/available bytes and usage percentage. |
| `query devices` | `filedo query devices [--class <name>] [--json]` | `--class`, `--json`, `nohist` | List present Windows devices or filter by setup class. |
| `query git` | `filedo query git [--limit <N>] [--json] [--] <file>` | `--limit`, `--json`, `nohist` | Read repository root, branch, dirty status and recent local Git commits affecting one file, following renames. |
| `query vm` | `filedo query vm [--name <guest>] [--json]` | `--name`, `--json`, `nohist` | List the Hyper-V guests of this computer with state, uptime, memory, processors, network addresses and disk files, or one guest by exact name. |

## Exit codes

Every FileDO command - forwarded window commands, target-first operations, `fdsec` and `vd` - returns a code from one unified vocabulary:

| Code | Meaning here |
| --- | --- |
| 0 | passed or done (also reveal clean sandbox removal on stop) |
| 1 | the command ran and found a defect or failed |
| 2 | not proven (unclassified failure, time bound passed, or panic) |
| 10 | usage, declined confirmation, unknown command or option, missing required option, or request too large |
| 11 | target missing or not ready, no window program running, or busy |
| 12 | permission denied, running FileDO elevated vs non-elevated caller, risk setting switched off, or dangerous target needing console confirmation |
| 13 | not enough space or resources |
| 14 | hardware I/O failure or uncreatable destination name |
| 15 | network or share failure |
| 16 | stopped by the caller before completion |
| 20 | wrong password/credential or tampered container |
| 21 | damaged or truncated container |
| 22 | unsupported container format or feature on this build |
| 23 | virtual disk transport unavailable (Microsoft iSCSI Initiator unavailable) |
| 24 | virtual disk container busy (mounted, open, or locked) |

## Risk classes and the one setting

Every command declares one risk class, and the class decides who may ask.

| Risk | What a command of this class does | Commands in this set |
| --- | --- | --- |
| safe | changes only FileDO's own windows and runs and reads nothing of yours | `filedo commands`, `filedo version`, `filedo status`, `filedo show`, `filedo quit`, `filedo disk-manager show`, `filedo settings show`, `filedo tray start`, `filedo job list`, `filedo job stop`, `filedo_win.exe open`, `filedo_win.exe selftest run` |
| reads-user-data | puts something of yours - screen content, the clipboard, file contents or file names - into its answer or into a file the caller names | none |
| writes-user-data | creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program | `filedo_win.exe help-pages build`, `filedo_win.exe screens capture`, `filedo_win.exe menu-icons write`, `filedo_win.exe ui-drive run`, `filedo_win.exe ui-showcase capture` |
| leaves-machine | sends anything off this computer | none |

A `safe` command is always accepted. A command of any other class that goes through the running window program is refused with exit 12 until the person turns on one setting: **Let other programs ask FileDO to work with my files, screen, clipboard or the network**, in Settings under "Windows and window positions". The setting is off until the person turns it on, and no command can change it. `filedo status` reports whether it is on.

