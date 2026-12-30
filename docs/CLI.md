# FileDO commands

> This file is generated from [cli-commands.json](cli-commands.json) by `packaging/write-cli-docs.ps1`. Do not edit it by hand: change the manifest and run the script.

FileDO answers commands from scripts, scheduled tasks, shortcuts and development tools. Type `filedo <command>` in cmd or PowerShell. Command set version **1.3**: 26 user commands (25 on `filedo.exe`, 1 on `filedo_win.exe`), 6 developer tools that `filedo_win.exe` runs in its own process, and 5 non-forwarded console families.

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
| `filedo job list` | List the runs in progress in the main window and the Disk Manager, and the operations waiting in the Disk Manager's queue. | safe | does the work on the spot | 3 s |
| `filedo job stop` | Ask the runs in progress to stop gracefully, as the Stop button does, empty the Disk Manager's queue and wait until no run of that window is left. | safe | does the work on the spot | 60 s |
| `filedo job run` | Hand one FileDO command to the job host of the tray program and answer at once with its run id. | leaves-machine | starts FileDO, then asks it | 15 s |
| `filedo job start` | Start a waiting job of the job host now, past its line or queue. | leaves-machine | refuses: exit 11, reason `not-running` | 15 s |
| `filedo job continue` | Run a stopped job again as a new run, continuing where the command can. | leaves-machine | refuses: exit 11, reason `not-running` | 15 s |
| `filedo job move` | Move a waiting job into a named queue. | leaves-machine | refuses: exit 11, reason `not-running` | 10 s |
| `filedo job hold` | Hold a named queue so it starts no job, or release it with --off. | leaves-machine | refuses: exit 11, reason `not-running` | 10 s |
| `filedo exchange status` | Report FileDO Commander's exchange account state, configured server and active functions offline. | safe | does the work on the spot | 5 s |
| `filedo exchange sign-in` | Sign FileDO Commander in to an exchange account, or register a new one, without opening a window. | leaves-machine | does the work on the spot | 30 s |
| `filedo exchange sign-out` | Unpublish folders, clear grants and sign FileDO Commander out of its exchange account. | leaves-machine | does the work on the spot | 30 s |
| `filedo exchange link` | Link this computer and another device through a one-time link file. | leaves-machine | does the work on the spot | 600 s |
| `filedo exchange devices` | List the devices of the exchange account and which of them are linked to this computer. | reads-user-data | does the work on the spot | 30 s |
| `filedo exchange device-remove` | Remove one device from the linked devices of your account. | leaves-machine | does the work on the spot | 30 s |
| `filedo exchange mode` | Switch this PC's local target access mode between personal and strict. | leaves-machine | does the work on the spot | 15 s |
| `filedo antivirus status` | Say whether FileDO's own files are in the Microsoft Defender exclusions. | safe | does the work on the spot | 120 s |
| `filedo antivirus add` | Add FileDO's own files and processes to the Microsoft Defender exclusions. | writes-user-data | does the work on the spot | 120 s |
| `filedo antivirus remove` | Remove FileDO's own files and processes from the Microsoft Defender exclusions. | writes-user-data | does the work on the spot | 120 s |
| `filedo_win.exe open` | Open a .fdd disk container or .fd-sec secure container in its own FileDO window, or open an already-mounted virtual disk drive in Explorer. | safe | does the work on the spot | no bound |

### `filedo commands`

Print the list of commands this product accepts.

- **Synopsis:** `filedo commands [--developer] [--compact] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 5 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--developer` | bool | no | false | Include developer tooling verbs in the readable list. |
| `--compact` | bool | no | false | Print only the names and the options of the commands. |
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

Example (powershell):

```powershell
filedo commands --compact --json | ConvertFrom-Json
```

Expect: exit 0; the names and options in the shape of the full list, about a sixth of its size.

### `filedo version`

Print the product name, its version and the version of its command set.

- **Synopsis:** `filedo version [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 5 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Aliases:** `--version`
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

- **Synopsis:** `filedo job list [--state <running|queued|done|all>] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 3 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--state` | enum: running, queued, done, all | no | all | Which jobs to list: running, queued, done or all. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `jobs` | array | one object per run of the window program: where (shell or manager), verb (the console verb of the run), state (running or queued), step (the name of the run's current step, empty when it has not named one) and percent (a whole number, null when the run has not said how much there is to do), with no path and no name of the person's files; then one object per run card (every run started with an events file leaves one, also when the window program does not run): where (run), runId, state (running or done), origin (owner, schedule, agent or script), verb, startedAt (RFC 3339 with offset), eventsPath, secondsLeft (the run's own last estimate, absent when unknown) and, when done, verdict and reason (a run cut off without a result is done, Not proven, reason no-result); an empty array when nothing runs |
| `queues` | array | the named queues of the job host, one object per queue: name, held, clashRule (empty when the queue has no fixed rule) |

| Exit code | Meaning |
| --- | --- |
| 0 | listed (the array may be empty) |
| 2 | no answer within the bound |
| 10 | an unknown option |
| 11 | the window program is busy |
| 12 | the running copy is elevated and this caller is not |

Example (powershell):

```powershell
(filedo job list --json | ConvertFrom-Json).data.jobs.Count
```

Expect: the number of runs and queued operations, read from the run cards when the window program is not running.

Example (powershell):

```powershell
(filedo job list --state running --json | ConvertFrom-Json).data.jobs | Select-Object runId, verb, origin, secondsLeft
```

Expect: exit 0; the runs going on now, each with its run id, who ran it and the time left when the run reports it.

Example (cmd):

```bat
filedo job list
```

Expect: exit 0; one line per run with where, verb, state, step and percent, or a sentence saying nothing runs.

### `filedo job stop`

Ask the runs in progress to stop gracefully, as the Stop button does, empty the Disk Manager's queue and wait until no run of that window is left.

- **Synopsis:** `filedo job stop [--where <all|shell|manager> | --id <runId>] [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 60 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--id` | string | no |  | Stop only the run with this run id (from job list), through its stop file; works without the window program. |
| `--where` | enum: all, shell, manager | no | all | Which window's runs to stop and wait for: shell is the main window (the Job page and the Command page), manager is the Disk Manager. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `stopped` | int | runs that were asked to stop; 0 when nothing ran |
| `cleared` | int | queued operations taken out of the Disk Manager's queue; 0 when the queue was empty |
| `outcome` | string | with --id only: stop-requested (the run's stop file was made; the run ends Stopped, or Failed when a defect was already recorded), already-finished (with verdict) or unknown-run; the command does not wait for the end |

| Exit code | Meaning |
| --- | --- |
| 0 | no run of that window is left, or none was running |
| 2 | a run did not end within the bound; the stop it was asked for stays requested and no run is ended by force |
| 10 | an unknown option or value |
| 11 | the window program is busy, or no run card has the run id given with --id (reason unknown-run) |
| 12 | the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo job stop
```

Expect: exit 0 once no run is left.

Example (powershell):

```powershell
(filedo job stop --id nightly-copy-1 --json | ConvertFrom-Json).data.outcome
```

Expect: stop-requested, or already-finished; exit 11 with reason unknown-run when no run has that id.

Example (powershell):

```powershell
(filedo job stop --where manager --json | ConvertFrom-Json).data.stopped
```

Expect: the number of runs of the Disk Manager that were asked to stop.

### `filedo job run`

Hand one FileDO command to the job host of the tray program and answer at once with its run id.

- **Synopsis:** `filedo job run [--place <now|line|queue>] [--queue <name>] [--origin <owner|schedule|agent|script>] [--json] -- <command> [arguments]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** starts FileDO, then asks it
- **Waits for:** accepted, at most 15 s
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Since:** command set 1.1

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--place` | enum: now, line, queue | no | now | Where the job goes: now starts it at once, line waits for the line of the disk it writes to, queue puts it into the queue named with --queue. |
| `--queue` | string | no |  | The named queue for --place queue (1 to 32 letters, digits, spaces, - or _), such as NAS or USB; a new name makes a new queue. |
| `--origin` | enum: owner, schedule, agent, script | no | script | Who ran it, written into the run event and the history line; it grants nothing. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `runId` | string | the name the job host chose for this run; the run event carries it |
| `eventsPath` | string | the events file of the run (CLI-EVENT-STREAM), written once the job starts |
| `state` | string | started, or queued when the job waits for its line, its queue or the owner |
| `place` | string | now, line or queue |
| `origin` | string | who ran it, as given with --origin (script when absent); it grants nothing |
| `queue` | string | with --place queue: the name of the queue |

| Exit code | Meaning |
| --- | --- |
| 0 | accepted: the job runs or waits; data carries runId, eventsPath, state, place and origin |
| 2 | no answer within the bound |
| 10 | an unknown option or value (bad-argument), a command that cannot be a job (not-queueable) or a place this program does not have (place-unsupported) |
| 11 | the window program is busy, or it could not be started |
| 12 | the handed command changes things and the owner has not allowed such commands, or the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo job run --place line -- copy C:\Photos E:\Backup\Photos
```

Expect: exit 0 at once; the copy runs when no other job writes to the disk of E:.

Example (powershell):

```powershell
(filedo job run --place queue --queue NAS --json -- copy C:\Docs \\nas\backup\Docs | ConvertFrom-Json).data.runId
```

Expect: the run id of the job waiting in the queue NAS; follow it with filedo job list or stop it with filedo job stop --id.

Example (cmd):

```bat
filedo job run -- hash D:\Archive
```

Expect: exit 0 at once; the job starts now.

### `filedo job start`

Start a waiting job of the job host now, past its line or queue.

- **Synopsis:** `filedo job start --id <runId> [--json]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** done, at most 15 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.1

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--id` | string | yes |  | The run id of the job (from job list). |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `runId` | string | the job asked for |
| `outcome` | string | started, already-running or already-finished |
| `verdict` | string | with already-finished: how the job ended |

| Exit code | Meaning |
| --- | --- |
| 0 | the job started; data.outcome is started, already-running or already-finished |
| 2 | no answer within the bound |
| 10 | an unknown option or value, or a job or queue that cannot take this change (bad-argument) |
| 11 | no job has that run id (unknown-run), FileDO is not running (not-running) or it is busy |
| 12 | switch-off, elevation, or a job that waits for the owner and may only be started in FileDO Commander (needs-person) |

Example (powershell):

```powershell
(filedo job start --id j20261217120000-1a2b3c4d --json | ConvertFrom-Json).data.outcome
```

Expect: started; exit 11 with reason unknown-run when the host holds no job with that id.

### `filedo job continue`

Run a stopped job again as a new run, continuing where the command can.

- **Synopsis:** `filedo job continue --id <runId> [--json]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** accepted, at most 15 s
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Since:** command set 1.1

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--id` | string | yes |  | The run id of the job (from job list). |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `runId` | string | the name of the new run |
| `eventsPath` | string | the events file of the new run |
| `state` | string | started, or queued when the job waits for its line, its queue or the owner |
| `place` | string | now, line or queue, as the stopped job had it |
| `origin` | string | who ran it |
| `queue` | string | with a queued place: the name of the queue |
| `continuedRunId` | string | the stopped run that was continued |

| Exit code | Meaning |
| --- | --- |
| 0 | accepted: the stopped job runs again as a new run; data carries runId, eventsPath and state |
| 2 | no answer within the bound |
| 10 | an unknown option or value, or a job or queue that cannot take this change (bad-argument) |
| 11 | no job has that run id (unknown-run), FileDO is not running (not-running) or it is busy |
| 12 | the owner has not allowed such commands (switch-off), or the running copy is elevated and this caller is not |

Example (powershell):

```powershell
(filedo job continue --id j20261217120000-1a2b3c4d --json | ConvertFrom-Json).data.runId
```

Expect: the run id of the new run; exit 10 with reason bad-argument when the job was not stopped.

### `filedo job move`

Move a waiting job into a named queue.

- **Synopsis:** `filedo job move --id <runId> --queue <name> [--json]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.1

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--id` | string | yes |  | The run id of the job (from job list). |
| `--queue` | string | yes |  | The named queue (1 to 32 letters, digits, spaces, - or _); a new name makes a new queue. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `runId` | string | the job moved |
| `queue` | string | the queue it is in |
| `state` | string | queued, or started when the queue was free |

| Exit code | Meaning |
| --- | --- |
| 0 | the waiting job is in the named queue |
| 2 | no answer within the bound |
| 10 | an unknown option or value, or a job or queue that cannot take this change (bad-argument) |
| 11 | no job has that run id (unknown-run), FileDO is not running (not-running) or it is busy |
| 12 | the owner has not allowed such commands (switch-off), or the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo job move --id j20261217120000-1a2b3c4d --queue NAS
```

Expect: exit 0; the job waits in the queue NAS, or starts when that queue is free.

### `filedo job hold`

Hold a named queue so it starts no job, or release it with --off.

- **Synopsis:** `filedo job hold --queue <name> [--off] [--json]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** refuses: exit 11, reason `not-running`
- **Waits for:** done, at most 10 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Since:** command set 1.1

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--queue` | string | yes |  | The named queue (1 to 32 letters, digits, spaces, - or _). |
| `--off` | bool | no | false | Release the hold instead of setting it. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `queue` | string | the name of the queue |
| `held` | bool | true when the queue is held |

| Exit code | Meaning |
| --- | --- |
| 0 | the queue is held, or with --off runs again |
| 2 | no answer within the bound |
| 10 | an unknown option or value, or a bad queue name (bad-argument) |
| 11 | FileDO is not running (not-running) or it is busy |
| 12 | the owner has not allowed such commands (switch-off), or the running copy is elevated and this caller is not |

Example (cmd):

```bat
filedo job hold --queue NAS
```

Expect: exit 0; the queue NAS starts no more jobs.

Example (cmd):

```bat
filedo job hold --queue NAS --off
```

Expect: exit 0; the next job of NAS starts.

### `filedo exchange status`

Report FileDO Commander's exchange account state, configured server and active functions offline.

- **Synopsis:** `filedo exchange status [--json] [--result <path>]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 5 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `accountConfigured` | bool | whether an exchange account entry is configured in FileDO Commander |
| `state` | string | not-configured, stopped or sign-in-again; never includes account name, login, device id, key, token or certificate fingerprint |
| `connected` | bool | whether a live exchange control stream is open (false in offline CLI mode) |
| `server` | string | configured server endpoint as <host>:<port> (IPv6 in square brackets), or empty when none |
| `since` | string | UTC ISO 8601 session start ending in Z, or empty while disconnected |
| `functions` | string | comma-separated active function tokens without spaces (such as commands, clipboard), or empty when none |

| Exit code | Meaning |
| --- | --- |
| 0 | answered |
| 10 | unknown or invalid option |
| 11 | filedo_commander.exe was not found or --result file could not be written |

Example (cmd):

```bat
filedo exchange status
```

Expect: exit 0 and one sentence reporting whether FileDO Commander has an exchange account configured.

Example (powershell):

```powershell
(filedo exchange status --json | ConvertFrom-Json).data
```

Expect: exit 0 and an object holding accountConfigured, state, connected, server, since and functions.

### `filedo exchange sign-in`

Sign FileDO Commander in to an exchange account, or register a new one, without opening a window.

- **Synopsis:** `filedo exchange sign-in (--server <host:port> | --connection-file <path>) [--login <name>] --secret-file <path> [--code | --invitation-word-file <path>] [--fingerprint <SHA256:..>] [--device-name <text>] [--replace] [--json] [--result <path>]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 30 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--server` | string | no |  | Address of the exchange server, host:port; requires --login. |
| `--connection-file` | path | no |  | UTF-8 file holding one connection string; an invitation registers a new account. |
| `--login` | string | no |  | Account login; may be omitted when the connection string carries it. |
| `--secret-file` | path | yes |  | UTF-8 file holding the password or one-time pairing code (with --code); read once, never logged or returned. |
| `--code` | bool | no | false | Treat --secret-file as a one-time pairing code instead of a password. |
| `--invitation-word-file` | path | no |  | UTF-8 file holding the shared invitation word for registering a new account; read once, never logged or returned. |
| `--fingerprint` | string | no |  | Expected server certificate fingerprint (SHA256:..). |
| `--device-name` | string | no |  | Display name of this device in the exchange account. |
| `--replace` | bool | no | false | Sign out of a different existing account before signing in. |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `outcome` | string | signed-in, registered, already (already signed in to the same server and login without --replace; nothing was sent) or untrusted (refused before credentials were sent) |
| `fingerprint` | string | only with untrusted: the SHA256 certificate fingerprint presented by the server, to verify and pass via --fingerprint |

| Exit code | Meaning |
| --- | --- |
| 0 | signed in, registered, or already signed in to that account |
| 1 | the exchange server refused the sign-in |
| 2 | timed out before an answer arrived |
| 10 | invalid, missing or conflicting option, another account exists without --replace, weak registration password, or untrusted certificate (needs --fingerprint or pin mismatch) |
| 11 | filedo_commander.exe was not found, or a named secret, connection, invitation or result file cannot be read or written |
| 15 | the exchange server could not be reached or TLS handshake failed |

Example (cmd):

```bat
filedo exchange sign-in --server exchange.example.org:443 --login anna --secret-file C:\temp\pass.txt
```

Expect: exit 0 when FileDO Commander signs in or is already signed in to that account.

Example (powershell):

```powershell
(filedo exchange sign-in --connection-file C:\temp\conn.txt --secret-file C:\temp\pass.txt --json | ConvertFrom-Json).data.outcome
```

Expect: signed-in, registered, already, or exit 10 with outcome untrusted and data.fingerprint.

### `filedo exchange sign-out`

Unpublish folders, clear grants and sign FileDO Commander out of its exchange account.

- **Synopsis:** `filedo exchange sign-out --yes [--json] [--result <path>]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 30 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--yes` | bool | yes | false | Confirm sign-out; signing in again needs the password or pairing code. |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `outcome` | string | signed-out or none (no exchange account was configured) |
| `serverTold` | bool | true when the server acknowledged device revocation (or when no account was configured); false when signed out locally because the server could not be reached |

| Exit code | Meaning |
| --- | --- |
| 0 | signed out, or no exchange account was configured |
| 2 | timed out before sign-out completed |
| 10 | unknown or invalid option, or --yes was not given |
| 11 | filedo_commander.exe was not found or --result file could not be written |

Example (cmd):

```bat
filedo exchange sign-out --yes
```

Expect: exit 0 after FileDO Commander unpublishes folders, clears grants and signs out (or when no account was configured).

Example (powershell):

```powershell
(filedo exchange sign-out --yes --json | ConvertFrom-Json).data
```

Expect: exit 0 and an object holding outcome (signed-out or none) and serverTold.

### `filedo exchange link`

Link this computer and another device through a one-time link file.

- **Synopsis:** `filedo exchange link (--out <file> [--overwrite] | --from <file> [--device-name <text>]) [--json] [--result <path>]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 600 s
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--out` | path | no |  | Make a one-time link file for another device and wait until it joins. |
| `--overwrite` | bool | no | false | Replace an existing --out file. |
| `--from` | path | no |  | Link this computer with a link file or a picture of its QR code. |
| `--device-name` | string | no |  | Device name shown to the other devices (--from). |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `outcome` | string | joined, or why not: expired, bad-link, untrusted or another refusal token |
| `fingerprint` | string | the server certificate fingerprint when it is not trusted |

| Exit code | Meaning |
| --- | --- |
| 0 | the other device joined (--out) or this computer is linked (--from) |
| 1 | the exchange server or the device linking refused the operation |
| 2 | the link expired or the server did not answer in time |
| 10 | unknown or invalid option, or the link is expired, malformed or untrusted |
| 11 | filedo_commander.exe was not found, the --out file exists without --overwrite, no account or linked devices exist, a file could not be read or written, or the account connection is busy |
| 15 | the exchange server could not be reached |

Example (cmd):

```bat
filedo exchange link --out device-link.fmslink
```

Expect: waits until the other device joins or the link expires; exit 0 after it joined.

Example (powershell):

```powershell
filedo exchange link --from device-link.fmslink --json | ConvertFrom-Json
```

Expect: exit 0 and data.outcome joined after this computer is linked.

### `filedo exchange devices`

List the devices of the exchange account and which of them are linked to this computer.

- **Synopsis:** `filedo exchange devices [--json] [--result <path>]`
- **Risk:** reads-user-data - puts something of yours - screen content, the clipboard, file contents or file names - into its answer or into a file the caller names
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 30 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `state` | string | signed-in or signed-out |
| `streamOnline` | bool | false: this one-shot run holds no live stream |
| `linked` | bool | true when this computer is linked |
| `serverSupportsLinking` | bool | false when the server does not offer device linking |
| `devices` | array | deviceId, name, product, online, thisDevice, linked, circleEpoch and category (this-device, linked, unlinked, update-needed or key-changed) |

| Exit code | Meaning |
| --- | --- |
| 0 | the device list was returned (empty when not signed in) |
| 1 | the exchange server or the device linking refused the operation |
| 10 | unknown or invalid option |
| 11 | filedo_commander.exe was not found, no account or linked devices exist, a file could not be read or written, or the account connection is busy |
| 15 | the exchange server could not be reached |

Example (cmd):

```bat
filedo exchange devices
```

Expect: one line per device: id, category and name.

Example (powershell):

```powershell
(filedo exchange devices --json | ConvertFrom-Json).data.devices
```

Expect: exit 0 and an array of devices with deviceId, name, online and linked.

### `filedo exchange device-remove`

Remove one device from the linked devices of your account.

- **Synopsis:** `filedo exchange device-remove --device <id> --yes [--json] [--result <path>]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 30 s
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--device` | string | yes |  | Device id, as exchange devices lists it. |
| `--yes` | bool | yes | false | Confirm removing the device from the linked devices. |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `outcome` | string | removed, or the refusal token |

| Exit code | Meaning |
| --- | --- |
| 0 | the device was removed |
| 1 | the exchange server or the device linking refused the operation |
| 2 | timed out before the removal completed |
| 10 | unknown or invalid option, or --device or --yes was not given |
| 11 | filedo_commander.exe was not found, no account or linked devices exist, a file could not be read or written, or the account connection is busy |
| 15 | the exchange server could not be reached |

Example (cmd):

```bat
filedo exchange device-remove --device <id> --yes
```

Expect: exit 0 after the device is no longer linked; take the id from exchange devices.

Example (powershell):

```powershell
(filedo exchange device-remove --device <id> --yes --json | ConvertFrom-Json).data
```

Expect: exit 0 and outcome removed.

### `filedo exchange mode`

Switch this PC's local target access mode between personal and strict.

- **Synopsis:** `filedo exchange mode personal|strict [--yes] [--json] [--result <path>]`
- **Risk:** leaves-machine - sends anything off this computer
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 15 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.2

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--mode` | string | yes |  | Target access mode: personal or strict. |
| `--yes` | bool | no | false | Required when widening to personal. |
| `--json` | bool | no | false | Print the response line itself. |
| `--result` | path | no |  | Write the returned data object to this UTF-8 JSON file atomically. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `mode` | string | personal or strict |
| `changed` | bool | true when the stored mode changed |

| Exit code | Meaning |
| --- | --- |
| 0 | the access mode was changed or was already set |
| 1 | the access mode could not be saved |
| 10 | unknown or invalid option, invalid mode value, or personal was asked without --yes |
| 11 | filedo_commander.exe was not found, no signed-in account or linked devices exist, or --result could not be written |

Example (cmd):

```bat
filedo exchange mode strict --yes
```

Expect: exit 0 after switching back to Strict mode and restoring stored permissions.

Example (powershell):

```powershell
(filedo exchange mode personal --yes --json | ConvertFrom-Json).data
```

Expect: exit 0 with mode personal and changed true or false.

### `filedo antivirus status`

Say whether FileDO's own files are in the Microsoft Defender exclusions.

- **Synopsis:** `filedo antivirus status [--json]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 120 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.3

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `state` | string | excluded, partial, not-excluded or unknown (Windows shows the list to administrators only) |
| `paths` | array | the path exclusions FileDO chooses from its own installation |
| `processes` | array | the process exclusions: FileDO's own executables that are present |

| Exit code | Meaning |
| --- | --- |
| 0 | answered; the state is unknown for a caller that is not an administrator |
| 1 | Defender could not be asked |
| 10 | unknown option |
| 11 | Microsoft Defender Antivirus is not the active antivirus |

Example (cmd):

```bat
filedo antivirus status
```

Expect: exit 0; the state, or unknown without administrator rights.

Example (cmd):

```bat
filedo antivirus status --json
```

Expect: exit 0; data holds state, paths and processes.

### `filedo antivirus add`

Add FileDO's own files and processes to the Microsoft Defender exclusions.

- **Synopsis:** `filedo antivirus add --yes [--json]`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 120 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.3

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--yes` | bool | yes | false | Confirm the change of the Microsoft Defender exclusions. |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `state` | string | excluded, partial, not-excluded or unknown (Windows shows the list to administrators only) |
| `paths` | array | the path exclusions FileDO chooses from its own installation |
| `processes` | array | the process exclusions: FileDO's own executables that are present |

| Exit code | Meaning |
| --- | --- |
| 0 | every target is in Defender's list |
| 1 | Defender does not show the change, or could not be asked |
| 10 | unknown option, or --yes was not given |
| 11 | Microsoft Defender Antivirus is not the active antivirus |
| 12 | the caller is not an administrator; no elevation prompt is shown |

Example (cmd):

```bat
filedo antivirus add --yes
```

Expect: as administrator: exit 0 and state excluded; otherwise exit 12.

### `filedo antivirus remove`

Remove FileDO's own files and processes from the Microsoft Defender exclusions.

- **Synopsis:** `filedo antivirus remove [--json]`
- **Risk:** writes-user-data - creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program
- **With no window program running:** does the work on the spot
- **Waits for:** done, at most 120 s
- **Repeat after exit 2:** safe, a second run leaves the same state as one
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Since:** command set 1.3

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--json` | bool | no | false | Print the response line itself. |

Answer (`data`):

| Key | Kind | Meaning |
| --- | --- | --- |
| `state` | string | excluded, partial, not-excluded or unknown (Windows shows the list to administrators only) |
| `paths` | array | the path exclusions FileDO chooses from its own installation |
| `processes` | array | the process exclusions: FileDO's own executables that are present |

| Exit code | Meaning |
| --- | --- |
| 0 | none of the targets is in Defender's list |
| 1 | Defender does not show the change, or could not be asked |
| 10 | unknown option |
| 11 | Microsoft Defender Antivirus is not the active antivirus |
| 12 | the caller is not an administrator; no elevation prompt is shown |

Example (cmd):

```bat
filedo antivirus remove
```

Expect: as administrator: exit 0 and state not-excluded; otherwise exit 12.

### `filedo_win.exe open`

Open a .fdd disk container or .fd-sec secure container in its own FileDO window, or open an already-mounted virtual disk drive in Explorer.

- **Synopsis:** `filedo_win.exe open --path <file> [--mode <mount|mount-ro|unmount|info|verify|compact|password|seal|export>]`
- **Risk:** safe - changes only FileDO's own windows and runs and reads nothing of yours
- **With no window program running:** does the work on the spot
- **Waits for:** done, no bound of its own
- **Repeat after exit 2:** not safe, a second run may repeat the work
- **Default verb for:** `filedo_win.exe` (or just a path)
- **Process:** runs in the receiving process (`forward: never`), never through the running window
- **Run by:** `filedo_win.exe` itself, in its own process (one window per target)
- **Kept spellings:** `{path}` (no answer, legacy), `--mount {path}` (implies `--mode=mount`, no answer, legacy), `--mount-ro {path}` (implies `--mode=mount-ro`, no answer, legacy), `--unmount {path}` (implies `--mode=unmount`, no answer, legacy), `--info {path}` (implies `--mode=info`, no answer, legacy), `--verify {path}` (implies `--mode=verify`, no answer, legacy), `--compact {path}` (implies `--mode=compact`, no answer, legacy), `--password {path}` (implies `--mode=password`, no answer, legacy), `--seal {path}` (implies `--mode=seal`, no answer, legacy), `--export {path}` (implies `--mode=export`, no answer, legacy) - older forms that still start the same thing
- **Since:** command set 1.0

| Option | Kind | Required | Default | Meaning |
| --- | --- | --- | --- | --- |
| `--path` | path | yes |  | The .fdd disk container, .fd-sec secure container, or file to open in its own window. |
| `--mode` | enum: mount, mount-ro, unmount, info, verify, compact, password, seal, export | no | mount | For a .fdd virtual disk container: mount normally (or open its drive if already mounted), mount read-only, unmount, show its information, verify it, compact it, change its password, seal it, or export it. |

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

Target-first and read-only console operations (info, list, sizes, hash, replace-text, text-info, read-text, write-text, wait, speed, test, fill, clean, cd, copy, compare, check, mkdir, delete, move, undo, wipe, backup, archive, offload, mirror, restore, rehash, select, chain, apply, receipt verify, from, hist). Every operation accepts --json for a single machine-readable answer line, and applicable operations accept run-mode modifiers --turbo/--fastest, --background/--bg and --verified/--verify-write.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** CLI-EVENT-STREAM
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does | Exit codes |
| --- | --- | --- | --- | --- |
| `info` | `filedo <target> [info\|short\|health] [--hash[=<algo>]] [--text] [--acl [--also <path>..]] [--stop-file <path>] [--json] \| filedo info (<path>.. \| --items-from <file\|->) [--hash[=<algo>]] [--text] [--only <fields>] [--allow-missing] [--stop-file <path>] [--json]` | `--hash`, `--checksum`, `--text`, `--text-info`, `--acl`, `--also`, `--stop-file`, `--json`, `short`, `health`, `json`, `nohist` | Show device, folder, file or share information (with drive health counters on devices, link targets on symlinks/junctions, and optional --hash/--text probes on files). | 0, 2, 10-12, 14-16 |
| `copy` | `filedo copy (<src>.. \| --items-from <file\|->) <dst> [--into\|--to] [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--into`, `--to`, `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--map-from`, `--pairs-from`, `--create-parents`, `--verify-sha256`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist`, `--dry-run`, `--plan-out` | Copy files or folders with automatic strategy selection and safe no-replace writes (add replace to move overwritten versions to the Recycle Bin). A copy of many items names a clash list and a failed-items list (clashList, failedList) to run again with --items-from. | 0-2, 10-16 |
| `fastcopy` | `filedo fastcopy (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Copy files or folders using the fast multi-threaded strategy. | 0-2, 10-16 |
| `synccopy` | `filedo synccopy (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Copy files or folders with synchronized I/O. | 0-2, 10-16 |
| `balanced` | `filedo balanced (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Copy files or folders with balanced HDD-to-HDD I/O. | 0-2, 10-16 |
| `maxcopy` | `filedo maxcopy (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Copy files or folders with maximum parallel workers. | 0-2, 10-16 |
| `smartcopy` | `filedo smartcopy (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Analyze source and target drives and run the selected copy strategy. | 0-2, 10-16 |
| `safecopy` | `filedo safecopy (<src>.. \| --items-from <file\|->) <dst> [replace] [--keep-empty-dirs\|--no-keep-empty-dirs] [--keep-folder-dates] [--keep-tree [--base-root <dir>]] [--exclude-dir <name>] [--exclude-file <glob>] [--keep-dir <glob>] [--permanent] [--precount] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `replace`, `--replace`, `--keep-empty-dirs`, `--no-keep-empty-dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--permanent`, `--precount`, `--resume`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--keep-folder-dates`, `--keep-tree`, `--base-root`, `--stop-file`, `--json`, `nohist` | Copy from failing or damaged media with stalled-file skipping and retry. | 0-2, 10-16 |
| `compare` | `filedo compare <src> <dst> [--strict] [--by-hash [--skip-online-only]] [--no-report] [del <mode> [source\|target] [--allow-mismatch] [--yes]] [--sync-plan [--quick] [--recurse] --plan-out <file>] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `--strict`, `--by-hash`, `--skip-online-only`, `--no-report`, `del`, `--allow-mismatch`, `--sync-plan`, `--quick`, `--recurse`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Compare two directory trees and optionally delete one side; --strict exits 1 on differences; --json leaves no report file. | 0-2, 10-16 |
| `check` | `filedo check <path> [--resume] [--reset] [--dry-run] [--max-files <N>] [--max-duration <dur>] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `--resume`, `--reset`, `--dry-run`, `--max-files`, `--max-duration`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Read-sweep files to detect slow or unreadable media sectors. | 0-2, 10-16 |
| `check-duplicates` | `filedo <target> cd [delete\|move <dir>] [-y] [--skip-online-only] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `delete`, `move`, `-y`, `from list`, `from plan`, `--require-unchanged`, `--skip-online-only`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Find duplicate files and optionally delete or move them. | 0-2, 10-16 |
| `backup` | `filedo backup <src> [to <dst>] [level <0-9>] [sec] [root] [--include-root] [skip-links] [gen <N>] [keep-days <N>] [keep-monthly] [--exclude-dir <name>] [--exclude-file <glob>] [y] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--hash] [--stop-file <path>] [--json]` | `to`, `level`, `sec`, `root`, `--include-root`, `skip-links`, `gen`, `keep-days`, `keep-monthly`, `--exclude-dir`, `--exclude-file`, `verify`, `y`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--hash`, `--stop-file`, `--json`, `nohist` | Pack a folder, drive or share into a zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or sealed .fd-sec archive, or verify an existing backup. | 0-2, 10-16, 20-22 |
| `backup verify` | `filedo backup verify <backup.zip\|backup.fd-sec> [pe:<VAR>\|pf:<file>\|k:<keyfile>] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Verifies a saved backup zip or sealed backup on demand without unpacking or changing it. | 0-2, 10-16, 20-22 |
| `backup set` | `filedo backup set <create\|add\|remove\|exclude\|include-secret\|show\|delete\|plan\|run> <name> [..] \| list \| <map\|restore> <archive.zip\|archive.fd-sec> [--remap <from>=<to>] [--remap-drive <X>=<Y>] [--remap-user [<user>]] [--on-conflict keep\|replace\|newer\|rename\|fail] [--dry-run] [--events <path>] [--stop-file <path>] [--no-ui] [--json]` | `create`, `add`, `remove`, `exclude`, `include-secret`, `list`, `show`, `delete`, `plan`, `run`, `map`, `restore`, `--add`, `--exclude-path`, `--exclude-dir`, `--exclude-file`, `--include-secret`, `--path`, `--dir`, `--file`, `--remove`, `to`, `level`, `gen`, `keep-days`, `keep-monthly`, `stem`, `sec`, `keep-zip`, `skip-links`, `--remap`, `--remap-drive`, `--remap-user`, `--only`, `--on-conflict`, `--dry-run`, `--permanent`, `y`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--events`, `--stop-file`, `--no-ui`, `--json`, `nohist` | Keeps a named list of folders and files from several places, packs them into one archive and puts them back where they came from. | 0-2, 10-16, 20-22 |
| `archive` | `filedo archive (<source>.. \| --items-from <file\|->) [to <dir-or-file>\|<file>.tar.gz [mode <glob>=<octal>]..] [mtime <rfc3339>] [level <0-9>] [gen <1-999> [stem <name>] \| keep-days <1-999> [keep-monthly] [stem <name>]] [sec] [keep-zip] [verify] [del\|wipe] [--permanent] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--hash] [--stop-file <path>] [--json]` | `to`, `mtime`, `level`, `sec`, `keep-zip`, `gen`, `keep-days`, `keep-monthly`, `stem`, `verify`, `del`, `wipe`, `skip-links`, `--permanent`, `--yes`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--hash`, `--items-from`, `--stop-file`, `--json`, `nohist` | Create a verified zip (.zip, .apk, .apks, .aab, .jar, .msix or .appx) or .fd-sec archive and optionally delete or wipe sources after proof. | 0-2, 10-16, 20-22 |
| `archive list` | `filedo archive list <zip\|7z\|rar\|cbr> [--hash[=<algo>]] [--read-entry <name-or-glob>].. [--ignore-case] [--encoding <name>] [--max-bytes <size>] [--stop-file <path>] [--json] \| filedo archive list <file>.tar.gz [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `--hash`, `--read-entry`, `--ignore-case`, `--encoding`, `--max-bytes`, `nohist` | Lists the entries of a zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr or .tar.gz archive with their sizes and checksum; the archive is not changed. | 0-2, 10-12, 14-16 |
| `archive extract` | `filedo archive extract <file>.gz to <folder-or-file> [--replace] \| filedo archive extract <zip\|7z\|rar\|cbr> --entry <path> --out <file> [--replace] [--reject-links] [--max-ratio <N>] [--permanent\|--no-undo] [--max-files <N>] [--max-bytes <size>] [--dry-run] [--stop-file <path>] [--json] \| filedo archive extract <zip\|7z\|rar\|cbr> to <dir> [--entry <path>].. [--entries-from <list>] [--replace] [--reject-links] [--max-ratio <N>] [--permanent\|--no-undo] [--max-files <N>] [--max-bytes <size>] [--dry-run] [--stop-file <path>] [--json] \| filedo archive extract <zip\|7z\|rar\|cbr> --ignore-case (with --entry or --entries-from, any zip, 7z, RAR or CBR form) \| filedo archive extract <zip\|7z\|rar\|cbr> (--entry <path>.. \| --entries-from <list>) --text [--encoding <name>] [--max-bytes <size>] [--stop-file <path>] [--json] \| filedo archive extract <zip\|7z\|rar\|cbr> (--entry <path>.. \| --entries-from <list>) --base64 [--max-bytes <size>] [--stop-file <path>] [--json] \| filedo archive extract <file>.tar.gz to <dir> [--replace] [--permanent\|--no-undo] [--stop-file <path>]` | `--reject-links`, `--max-ratio`, `--ignore-case`, `--entry`, `--entries-from`, `--out`, `to`, `--replace`, `--text`, `--encoding`, `--base64`, `--permanent`, `--no-undo`, `--dry-run`, `--max-files`, `--max-bytes`, `--stop-file`, `--json`, `nohist` | Extracts one entry, a selection or a whole zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar, .cbr or .tar.gz archive and verifies every entry. | 0-2, 10-16 |
| `archive test` | `filedo archive test <zip\|7z\|rar\|cbr> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Tests a zip-family (.zip, .apk, .apks, .aab, .jar, .msix, .appx), .7z, .rar or .cbr archive: reads every entry and verifies its size and checksum. | 0-2, 10-16 |
| `archive add` | `filedo archive add <zip> (<file\|folder>.. [--name-in-archive <path>] \| --names-from <list> \| --from <other.zip> (--entry <path>.. \| --entries-from <list>) [--name-in-archive <path>] \| --stdin --name-in-archive <path>) [--create] [--replace] [--dry-run] [--stop-file <path>] [--json]` | `--name-in-archive`, `--replace`, `--create`, `--names-from`, `--from`, `--entry`, `--entries-from`, `--stdin`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Adds files to an existing zip archive (also .apk, .apks, .aab, .jar, .msix, .appx) in the order given, a folder with everything below it; every other entry keeps its stored bytes. | 0-2, 10-16 |
| `offload` | `filedo offload <source> [to] <destination> [--strategy <auto\|balanced\|fast\|sync\|max\|safe\|rescue>] [--reclaim] [--keep-empty-dirs] [--permanent] [--yes] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `to`, `--strategy`, `--reclaim`, `--per-file`, `--keep-empty-dirs`, `--permanent`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Copy or merge a file or folder into a destination, verify SHA-256 read-back, and recycle verified sources. | 0-2, 10-16 |
| `mirror` | `filedo mirror <source> [to] <destination> [--strategy <auto\|balanced\|fast\|sync\|max\|safe\|rescue>] [--prune\|--no-prune] [--verify] [--by-hash] [--allow-empty-source] [--keep-empty-dirs] [--yes] [--permanent] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `to`, `--strategy`, `--prune`, `--no-prune`, `--verify`, `--by-hash`, `--allow-empty-source`, `--keep-empty-dirs`, `--permanent`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Mirror a source folder to a destination with empty-source protection, optional SHA-256 verification and undoable pruning. | 0-2, 10-16 |
| `restore` | `filedo restore <archive> [to <dst> [into-existing]] [suffix] [del] [--permanent] [y] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `to`, `suffix`, `del`, `into-existing`, `y`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--permanent`, `--no-undo`, `--stop-file`, `--json`, `nohist` | Unpack a backup zip or sealed backup into a fresh folder without overwriting existing files. | 0-2, 10-16, 20-22 |
| `wipe` | `filedo (<target> wipe \| wipe --items-from <file\|->) [--yes] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--yes`, `--force`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--stop-file`, `--json`, `nohist` | Overwrite and remove files or empty folders. A selection uses one typed WIPE confirmation and refuses protected targets. | 0-2, 10-16 |
| `delete` | `filedo delete (<target>.. \| --items-from <file\|->) [--empty-only] [--allow-missing] [--contents-only] [--yes] [--permanent] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `--yes`, `--force`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--items-from`, `--empty-only`, `--allow-missing`, `--if-exists`, `--ignore-missing`, `--contents-only`, `--stop-file`, `--json`, `nohist` | Move files, folders or patterns to the Windows Recycle Bin and return a numbered undo run. | 0, 2, 10-16 |
| `prune` | `filedo prune <folder> [--older <dur>] [--keep-newest <N>] [--max-files <N>] [--max-size <size>] [--sort <name\|mtime>] [--units] [--dated-only] [--exclude <glob>].. [--pin <name>].. [--depth <N>] [--apply] [--permanent] [--yes] [--stop-file <path>] [--json]` | `--older`, `--keep-newest`, `--max-files`, `--max-size`, `--sort`, `--units`, `--dated-only`, `--exclude`, `--pin`, `--depth`, `--apply`, `--dry-run`, `--permanent`, `--yes`, `--force`, `--stop-file`, `--json`, `nohist` | Preview and apply age, keep-newest and size-cap retention rules to one folder. | 0, 2, 10-16 |
| `mkdir` | `filedo mkdir (<path>.. \| --items-from <file\|->) [--dry-run] [--plan-out <plan.json>] [--atomic] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `--dry-run`, `--plan-out`, `--atomic`, `--permanent`, `--no-undo`, `--items-from`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Create one or several folders with missing parents; exits 0 when already there, refuses files and protected targets. | 0, 2, 10-16 |
| `link` | `filedo link <new-link> <target> [--symlink\|--junction] [--dry-run] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `--symlink`, `--junction`, `--dry-run`, `--permanent`, `--no-undo`, `--stop-file`, `--json`, `nohist` | Make a junction or a symbolic link to a folder or file; undo removes the link only. | 0, 2, 10-16 |
| `split` | `filedo split <file> [<folder>] --size <fat32\|dvd\|100MB\|2GB\|..> [--no-checksum] [--verified] [--dry-run] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `--size`, `--no-checksum`, `--verified`, `--verify-write`, `--dry-run`, `--permanent`, `--no-undo`, `--stop-file`, `--json`, `nohist` | Split a large file into numbered parts of a chosen size with a checksum list; the original stays as it is. | 0-2, 10-16 |
| `combine` | `filedo combine <first part or checksum list> [<folder or file>] [--verified] [--dry-run] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `--verified`, `--verify-write`, `--dry-run`, `--permanent`, `--no-undo`, `--stop-file`, `--json`, `nohist` | Combine numbered parts into the original file, checked against the checksum list; the parts stay as they are. | 0-2, 10-16 |
| `eject` | `filedo eject <drive> [--retry-locked <duration>] [--dry-run] [--stop-file <path>] [--json]` | `--retry-locked`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Safely remove a USB drive; when Windows keeps it, name the programs that still use it. | 0, 2, 10-12, 14 |
| `attrib` | `filedo attrib <path\|mask>.. +r\|-r +h\|-h +s\|-s +a\|-a [--recurse] [--dry-run] [--max-files <N>] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `+r`, `-r`, `+h`, `-h`, `+s`, `-s`, `+a`, `-a`, `--recurse`, `--dry-run`, `--max-files`, `--max-duration`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Set or clear read-only, hidden, system and archive attributes on files, folders and masks; undo restores the old attributes. | 0, 2, 10-16 |
| `touch` | `filedo touch <path\|mask>.. [--create] [--date <YYYY-MM-DD[ HH:MM[:SS[.frac]]]\|YYYY-MM-DDTHH:MM:SS[.frac](Z\|+-HH:MM)>\|--from <file>] [--modified] [--created] [--accessed] [--all] [--recurse] [--dry-run] [--max-files <N>] [--permanent\|--no-undo] [--stop-file <path>] [--json]` | `--date`, `--from`, `--modified`, `--created`, `--accessed`, `--all`, `--recurse`, `--dry-run`, `--max-files`, `--max-duration`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--create`, `--stop-file`, `--json`, `nohist` | Set the modified, created and accessed dates of files and folders to a date or to another file's dates; undo restores them. | 0, 2, 10-16 |
| `unblock` | `filedo unblock <file\|mask>.. [--recurse] [--dry-run] [--max-files <N>] [--no-undo] [--yes] [--stop-file <path>] [--json]` | `--recurse`, `--dry-run`, `--max-files`, `--max-duration`, `--permanent`, `--no-undo`, `--yes`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Remove the mark Windows puts on downloaded files; content, dates and attributes stay, and undo puts the mark back. | 0, 2, 10-16 |
| `assistant` | `filedo assistant <folder> [--use <key>] [--list] [--stop-file <path>]` | `--use`, `-use`, `--list`, `-list`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Open an existing folder in an installed AI assistant; with --list, list the installed assistants instead. | 0, 2, 10-16 |
| `move` | `filedo move (<src>.. \| --items-from <file\|->) [to] <dst> [--replace] [--exact\|--no-nest] [--yes] [--permanent] [--keep-folder-dates] [--resume] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--replace`, `replace`, `--yes`, `--force`, `--permanent`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--map-from`, `--pairs-from`, `--create-parents`, `--verify-sha256`, `--items-from`, `--resume`, `--keep-folder-dates`, `--exact`, `--no-nest`, `--stop-file`, `--json`, `nohist` | Move files or folders with an undo run number; --replace moves overwritten targets to the Recycle Bin. | 0-2, 10-16 |
| `undo` | `filedo undo [list [--limit <N>] [--all] \| <run-id>] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `list`, `--limit`, `--all`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | List recent undoable runs or restore a run by its number without overwriting newer conflicting files. | 0, 2, 10-16 |
| `rehash` | `filedo rehash <path> [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Rewrite eligible files in place with a new SHA-256 and bounded size delta (to compute or verify checksums without modifying files, use hash). | 0-2, 10-16 |
| `list` | `filedo list (<path>.. \| --items-from <file\|-> \| --queries-from <manifest.json\|->) [--name <glob>] [--newer <age\|date>] [--older <age\|date>] [--min-size <size>] [--max-size <size>] [--sort <name\|size\|mtime>] [--asc\|--desc] [--limit <N>] [--depth <N>] [--type <file\|dir\|all>\|--dirs] [--exclude-dir <glob>] [--exclude-file <glob>] [--keep-dir <glob>] [--exclude-path <glob>] [--summary-only] [--hash[=<algo>]] [--fingerprint] [--links] [--exclude-hidden] [--gitignore] [--turbo\|--fastest\|--background\|--bg] [--full-walk] [--stop-file <path>] [--json]` | `--items-from`, `--queries-from`, `--full-walk`, `--name`, `--newer`, `--older`, `--min-size`, `--max-size`, `--sort`, `--asc`, `--desc`, `--limit`, `--depth`, `--type`, `--dirs`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--links`, `--exclude-path`, `--summary-only`, `--hash`, `--fingerprint`, `--exclude-hidden`, `--gitignore`, `--recursive`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | List files by name pattern, modification age and size with sorting, limits and full totals. | 0, 2, 10-12, 14-16 |
| `select` | `filedo select <root> [<list-filters..>] [--strict] [--detail-file <path> [--overwrite]] [--yes] --then <archive\|copy\|move\|delete\|hash\|replace-text\|read-text\|text-info> [<action-args..>] [--stop-file <path>]` | `--name`, `--newer`, `--older`, `--min-size`, `--max-size`, `--sort`, `--asc`, `--desc`, `--limit`, `--depth`, `--strict`, `--detail-file`, `--overwrite`, `--yes`, `--then`, `--dry-run`, `--atomic`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Filter files under a root folder by pattern, age, size and depth, then run --then action (archive, copy, move, delete, hash, replace-text, read-text, text-info). | 0-2, 10-16 |
| `sizes` | `filedo sizes <path> [--depth <N>] [--limit <N>] [--turbo\|--fastest\|--background\|--bg] [--full-walk] [--stop-file <path>] [--json]` | `--full-walk`, `--depth`, `--limit`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Sum subfolder sizes and file counts, sorted largest first, with grand totals. | 0, 2, 10-12, 14-16 |
| `exists` | `filedo exists (<path>.. \| --items-from <file\|->) [--resolve] [--stop-file <path>] [--json]` | `--items-from`, `--resolve`, `--stop-file`, `--json`, `nohist` | Say whether files and folders exist. | 0, 2, 10-12, 14-16 |
| `lock acquire` | `filedo lock acquire <file> [--reason <text>] [--wait <dur>] [--owner-pid <N>] [--stop-file <path>] [--json]` | `--reason`, `--wait`, `--owner-pid`, `--stop-file`, `--json`, `nohist` | Take a coordination lock file. | 0, 2, 10-16 |
| `lock status` | `filedo lock status <file> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show the state and the holder of a lock file. | 0, 2, 10-12, 14-16 |
| `lock release` | `filedo lock release <file> [--token <t>] [--stop-file <path>] [--json]` | `--token`, `--stop-file`, `--json`, `nohist` | Release a coordination lock file. | 0, 2, 10-16 |
| `watch` | `filedo watch <folder> [--recursive] [--include <mask>].. [--exclude <mask>].. [--debounce <dur>] [--duration <dur>] [--jsonl] [--stop-file <path>] [--json]` | `--recursive`, `--include`, `--exclude`, `--debounce`, `--duration`, `--jsonl`, `--stop-file`, `--json`, `nohist` | Watch a folder for changes. | 0, 2, 10-12, 14-16 |
| `tail` | `filedo tail <file> [--contains <text>].. [--pattern <regex>].. [--from-start] [--duration <dur>] [--jsonl] [--stop-file <path>] [--json]` | `--contains`, `--pattern`, `--from-start`, `--duration`, `--jsonl`, `--stop-file`, `--json`, `nohist` | Follow a growing log file. | 0, 2, 10-12, 14-16 |
| `tempdir` | `filedo tempdir [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show where the TEMP folder is. | 0, 2, 10 |
| `tempdir set` | `filedo tempdir set <folder> [--yes] [--dry-run] [--stop-file <path>] [--json]` | `--yes`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Move the TEMP folder. | 0, 2, 10-16 |
| `tempdir restore` | `filedo tempdir restore [--yes] [--dry-run] [--stop-file <path>] [--json]` | `--yes`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Restore the TEMP folder. | 0, 2, 10-12 |
| `holders` | `filedo holders <file\|folder> [--max-files <N>] [--stop-file <path>] [--json]` | `--max-files`, `--stop-file`, `--json`, `nohist` | Name the programs that hold a file or the files of a folder. | 0, 2, 10-12, 14-16 |
| `process stop` | `filedo process stop --pid <N>.. (--name <exe>.. \| --started <rfc3339>) [--path-under <dir>..] [--cmdline-contains <text>] [--tree] [--force] [--wait [<dur>]] [--settle <dur>] [--allow-missing] [--dry-run] [--stop-file <path>] [--json]` | `--pid`, `--name`, `--started`, `--path-under`, `--cmdline-contains`, `--tree`, `--force`, `--wait`, `--settle`, `--allow-missing`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Stop one or more verified local processes (or their descendant trees with --tree) after pinning each handle and checking identity and safety guards. | 0-2, 10-12, 16 |
| `process watch` | `filedo process watch (--pid <N> \| --name <exe>) [--tree] [--interval <dur>] [--duration <dur>] [--max-working-set <size>] [--max-private <size>] [--max-handles <N>] [--max-growth <size>/<time>] [--samples <file.csv\|file.jsonl>] [--stop-file <path>] [--json]` | `--pid`, `--name`, `--tree`, `--interval`, `--duration`, `--max-working-set`, `--max-private`, `--max-handles`, `--max-growth`, `--samples`, `--stop-file`, `--json`, `nohist` | Sample one local process or its tree for a while and give a pass or fail verdict against optional budgets. | 0-2, 10, 16 |
| `hash` | `filedo hash (<path>.. \| --items-from <file\|->) [--algo <sha256\|sha384\|sha512\|sha1\|md5\|crc32>] [--sha256\|--sha384\|--sha512\|--sha1\|--md5\|--crc32] [--expect <hex> \| --expect-from <file\|-> \| --write <file> [--force] [--verified] \| --check <file>] [--exclude-dir <glob>] [--exclude-file <glob>] [--eol lf] [--skip-online-only] [--turbo\|--fastest\|--background\|--bg] [--resume] [--stop-file <path>] [--json]` | `--algo`, `--sha256`, `--sha384`, `--sha512`, `--sha1`, `--md5`, `--crc32`, `--expect`, `--write`, `--check`, `--exclude-dir`, `--exclude-file`, `--force`, `--skip-online-only`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--resume`, `--stop-file`, `--json`, `nohist` | Compute SHA-256, SHA-384, SHA-512, SHA-1, MD5 or CRC32 checksums, compare with an expected value, or write (--verified supported with --write) and verify saved checksum lists (read-only; to rewrite files with a new SHA-256 in place, use rehash). | 0-2, 10-16 |
| `replace-text` | `filedo replace-text <target>.. (--old-file <path> --new-file <path> \| --pairs <file.json> \| --insert-after <text\|line> --new-file <path> \| --insert-before <text\|line> --new-file <path> \| --append --new-file <path> \| --delete-lines <from>-<to> \| --line-endings <auto\|crlf\|lf>) [--regex] [--expect <N\|all>] [--dry-run] [--summary\|--no-hunks] [--allow-shrink] [--allow-empty] [--encoding <name>] [--literal-newlines] [--line-endings <auto\|crlf\|lf>] [--no-undo] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json] \| filedo replace-text --plan <file\|-> [--line-endings <auto\|crlf\|lf>] [--dry-run] [--no-undo] [--stop-file <path>] [--json]` | `--old-file`, `--new-file`, `--pairs`, `--plan`, `--regex`, `--insert-after`, `--insert-before`, `--append`, `--delete-lines`, `--expect`, `--all`, `--dry-run`, `--allow-shrink`, `--max-shrink`, `--allow-empty`, `--encoding`, `--literal-newlines`, `--line-endings`, `--no-undo`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Replace plain text or .NET regex patterns (--regex) and insert, append or delete lines, preserving encoding, BOM, line endings and trailing newline with count, shrink, empty and binary refusals and atomic all-or-nothing writes. | 0-2, 10-16 |
| `text-info` | `filedo text-info <path>.. [--name <glob>] [--depth <N>] [--only-mixed] [--only-issues] [--include-binary] [--include-git] [--limit <N>] [--encoding <name>] [--skip-online-only] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `--name`, `--depth`, `--only-mixed`, `--only-issues`, `--include-binary`, `--include-git`, `--limit`, `--encoding`, `--skip-online-only`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Report file or folder text encoding, BOM, line endings, mixed line endings and broken/unexpected characters (read-only). | 0, 2, 10-12, 14-16 |
| `read-text` | `filedo read-text (<file>.. \| --items-from <file\|->) [--lines <from>-<to>[,<from>-<to>] \| --head <N> \| --tail <N> \| --offset <N> [--length <size>]] [--base64] [--keep-eol] [--only text\|lines] [--max-bytes <size>] [--encoding <name>] [--if-exists] [--include-stat] [--max-line-chars <N>] [--include-line <pattern>].. [--exclude-line <pattern>].. [--regex] [--ignore-case] [--ranges-stdin] [--from-dir <dir>.. [--name <glob>].. [--exclude-dir <glob>].. [--exclude-file <glob>].. [--exclude-hidden] [--depth <N>] [--max-file-bytes <size>] [--max-files <N>]] [--stop-file <path>] [--json]` | `--items-from`, `--lines`, `--head`, `--tail`, `--offset`, `--length`, `--base64`, `--keep-eol`, `--only`, `--if-exists`, `--include-stat`, `--max-line-chars`, `--include-line`, `--exclude-line`, `--regex`, `--ignore-case`, `--ranges-stdin`, `--from-dir`, `--name`, `--exclude-dir`, `--exclude-file`, `--exclude-hidden`, `--depth`, `--max-file-bytes`, `--max-files`, `--max-bytes`, `--encoding`, `--stop-file`, `--json`, `nohist` | Read a text file or line range as UTF-8, reporting its encoding, BOM and line endings while refusing binary or oversized files (read-only). | 0, 2, 10-12, 14-16 |
| `write-text` | `filedo write-text <file>[:<stream>] (--text <string> \| --stdin) [--replace \| --append] [--at <offset> [--truncate]] [--encoding <name>] [--bom] [--base64] [--create-parents] [--if-changed] [--expect-version <token>] [--line-endings <auto\|crlf\|lf>] [--fill <size> \| --set-length <size>] [--no-flush] [--max-bytes <size>] [--stop-file <path>] [--json] \| filedo write-text --writes-from <manifest\|-> [--replace] [--encoding <name>] [--bom] [--line-endings <auto\|crlf\|lf>] [--no-flush] [--stop-file <path>] [--json]` | `--text`, `--stdin`, `--replace`, `--append`, `--at`, `--truncate`, `--encoding`, `--bom`, `--base64`, `--writes-from`, `--create-parents`, `--if-changed`, `--expect-version`, `--line-endings`, `--fill`, `--set-length`, `--max-bytes`, `--retry-locked`, `--stop-file`, `--json`, `nohist` | Write exact text to a single file atomically from --text or --stdin, or add to its end with --append, refusing an existing file unless --replace allows changing it. | 0, 2, 10-16 |
| `find-text` | `filedo find-text <path>.. --pattern <text>.. [--context <N>] [--before <N>] [--after <N>] [--regex] [--ignore-case] [--multiline] [--type <name>] [--name <glob>] [--exclude <glob>] [--exclude-dir <glob>] [--exclude-file <glob>] [--keep-dir <glob>] [--depth <N>] [--min-size <size>] [--max-size <size>] [--newer <dur\|date>] [--older <dur\|date>] [--encoding <name>] [--max-matches <N>] [--offset <N>] [--max-file-bytes <size>] [--files-only] [--count] [--only-matching] [--max-line-chars <N>] [--exclude-line <pattern>].. [--binary] [--in-archive] [--gitignore] [--include-git] [--list-out <path>] [--overwrite] [--skip-online-only] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `--pattern`, `--context`, `--before`, `--after`, `--regex`, `--ignore-case`, `--multiline`, `--type`, `--name`, `--exclude`, `--exclude-dir`, `--exclude-file`, `--keep-dir`, `--depth`, `--min-size`, `--max-size`, `--newer`, `--older`, `--encoding`, `--max-matches`, `--offset`, `--max-file-bytes`, `--files-only`, `--count`, `--only-matching`, `--binary`, `--in-archive`, `--gitignore`, `--include-git`, `--list-out`, `--overwrite`, `--skip-online-only`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Search literal text or .NET regex across a folder tree with encoding detection, filters, streaming events, cooperative stop and optional found-files list export (read-only). | 0, 2, 10-12, 14-16 |
| `wait` | `filedo wait [<path>] (--exists \| --absent \| --stable [<dur>] \| --unlocked \| --contains <text>.. [--from-start] \| --pid <N>.. [--any \| --all] [--allow-missing] \| --name <program> [--absent] \| --device <text> [--absent] \| --port <host:port\|port> [--closed\|--absent] [--probe-timeout <dur>] [--while-pid <N>] \| --listen-pid <N> \| --url <http(s)://..> [--status <codes>] [--method <HEAD\|GET>] [--no-follow] [--request-timeout <dur>] \| --message [--kind <stop\|pause\|attention\|info>..] [--agent-id <id>] [--project <key>] [--ticket <id>]) --timeout <dur> [--poll <dur>] [--stop-file <path>] [--json] \| filedo wait --for <dur> [--stop-file <path>] [--json]` | `--exists`, `--absent`, `--stable`, `--stable-for`, `--unlocked`, `--contains`, `--from-start`, `--pid`, `--any`, `--all`, `--allow-missing`, `--name`, `--device`, `--port`, `--closed`, `--probe-timeout`, `--while-pid`, `--listen-pid`, `--url`, `--status`, `--method`, `--no-follow`, `--request-timeout`, `--message`, `--kind`, `--agent-id`, `--project`, `--ticket`, `--timeout`, `--poll`, `--for`, `--stop-file`, `--json`, `nohist` | Wait until a file, folder, log line, process or device meets a condition, with a mandatory timeout and last-state reporting (read-only). | 0, 2, 10-16 |
| `run` | `filedo run [--timeout <dur>] [--silence-timeout <dur>] [--log <path>] [--err-log <path>] [--max-log-bytes <size>] [--tail <N>] [--max-errors <N>] [--error-pattern <regex>].. [--cwd <dir>] [--keep-descendants] [--echo] [--detach] [--lock <file> [--lock-wait <dur>] [--lock-reason <text>]] [--sandbox <none\|light\|strict\|vm> [--sandbox-ro <path>].. [--sandbox-rw <path>].. [--sandbox-net] [--sandbox-max-memory <size>] [--sandbox-max-processes <N>] [--sandbox-cpu <1-100>]] [--stop-file <path>] [--json] -- <program> [args..] \| filedo run (status <id> \| wait <id> [--timeout <dur>] \| cancel <id> \| list [--running] [--limit <N>]) [--stop-file <path>] [--json]` | `--timeout`, `--silence-timeout`, `--log`, `--err-log`, `--max-log-bytes`, `--tail`, `--max-errors`, `--error-pattern`, `--cwd`, `--keep-descendants`, `--echo`, `--detach`, `--lock`, `--lock-wait`, `--lock-reason`, `--sandbox`, `--sandbox-ro`, `--sandbox-rw`, `--sandbox-net`, `--sandbox-max-memory`, `--sandbox-max-processes`, `--sandbox-cpu`, `--running`, `--limit`, `--stop-file`, `--json`, `nohist` | Run any program with its output saved to a log, stop it on a time or silence limit, or leave it running in the background and control it by run number. | 0-2, 10-12, 16 |
| `speed` | `filedo <target> speed [size\|max] [nodel] [short] [--stop-file <path>] [--json]` | `size`, `max`, `nodel`, `short`, `--stop-file`, `--json`, `nohist` | Measure sequential write and read speed on a drive, folder or share. | 0, 2, 10-16 |
| `fill` | `filedo <target> fill [size] [del] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `size`, `del`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Fill free space with verifiable FileDO test files. | 0-2, 10-16 |
| `fill verify` | `filedo <target> fill verify [--background\|--bg] [--stop-file <path>] [--json]` | `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Verify FileDO fill test files on a target. | 0-2, 10-16 |
| `clean` | `filedo <target> clean [--yes] [--background\|--bg] [--stop-file <path>] [--json]` | `--yes`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Delete FileDO test files (FILL_*.tmp, speedtest_*.txt) verified by name and content. | 0, 2, 10-16 |
| `checkup` | `filedo checkup <drive> [quick\|full] [report <file>] [--stop-file <path>] [--json]` | `quick`, `full`, `report`, `--stop-file`, `--json`, `nohist` | Check a drive in one run (drive information and health counters, speed, fake-capacity test) and answer with one verdict: Trustworthy, Fake capacity, Worn or failing, or Could not verify. | 0-2, 10-14, 16 |
| `test` | `filedo <target> test [count] [del] [--background\|--bg] [--stop-file <path>] [--json]` | `count`, `del`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Run the fake-capacity detection test on a drive, folder or share. | 0-2, 10-16 |
| `probe` | `filedo <drive> probe [yes] [fix] [--stop-file <path>] [--json]` | `yes`, `fix`, `--stop-file`, `--json`, `nohist` | Fast raw-sector fake-capacity probe on a local drive (requires administrator). | 0-2, 10-16 |
| `probe-port` | `filedo probe <host:port>.. [--timeout <dur>] [--concurrency <N>] [--stop-file <path>] [--json]` | `--timeout`, `--concurrency`, `--stop-file`, `--json`, `nohist` | Probe up to 64 TCP host:port targets in parallel and report open, refused, timeout or dns-error with timings (read-only). | 0-2, 10, 15, 16 |
| `ping` | `filedo ping <host> [--count <N>] [--timeout <dur>] [--stop-file <path>] [--json]` | `--count`, `--timeout`, `--stop-file`, `--json`, `nohist` | Send ICMPv4 or ICMPv6 echo requests to one host without elevation and report reachable or not reachable with round-trip time (read-only). | 0-2, 10, 15, 16 |
| `fetch check` | `filedo fetch check <url> [--method <HEAD\|GET>] [--fingerprint <pin>] [--timeout <dur>] [--max-redirects <N>] [--no-follow] [--stop-file <path>] [--json]` | `--method`, `--fingerprint`, `--timeout`, `--max-redirects`, `--no-follow`, `--stop-file`, `--json`, `nohist` | Check a web address: status, final URL, redirects, content type and length, response time and TLS certificate expiry (read-only). | 0-2, 10, 15, 16 |
| `fetch get` | `filedo fetch get <url> <dst> [--expect <hex>\|--sha256 <hex>\|--sha384 <hex>\|--sha512 <hex>\|--sha1 <hex>\|--md5 <hex>\|--crc32 <hex>] [--algo <name>] [--header "<Name>: <Value>"].. [--resume] [--replace] [--timeout <dur>] [--max-redirects <N>] [--max-bytes <size>] [--stop-file <path>] [--json]` | `--expect`, `--sha256`, `--sha384`, `--sha512`, `--sha1`, `--md5`, `--crc32`, `--algo`, `--header`, `--resume`, `--replace`, `--timeout`, `--max-redirects`, `--max-bytes`, `--stop-file`, `--json`, `nohist` | Download one file over HTTP or HTTPS, atomically, with checksum verification and resume. | 0-2, 10-16 |
| `recover` | `filedo <drive> recover [yes] [format] [--stop-file <path>] [--json]` | `yes`, `format`, `--stop-file`, `--json`, `nohist` | Attempt chkdsk and optional quick format recovery on a local drive (requires administrator). | 0, 2, 10-16 |
| `from` | `filedo from <list.lst> [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Run a .lst batch file of FileDO commands in sequence. | 0-2, 10-16 |
| `chain` | `filedo chain (<step-cmd>.. \| --step <cmd> [--as <name>] [--require <gate>] \| - \| --stdin \| --file <path> \| --jsonl <file\|->) [--items-from <file>] [--detail-file <path> [--overwrite]] [--with-data] [--max-step-data <size>] [--continue-on-error\|--stop-on-error] [--no-undo] [--dry-run] [--atomic] [--max-duration <dur>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--step`, `--as`, `--require`, `--stdin`, `--file`, `--jsonl`, `--detail-file`, `--overwrite`, `--with-data`, `--max-step-data`, `--continue-on-error`, `--stop-on-error`, `--no-undo`, `--dry-run`, `--atomic`, `--max-duration`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Run inline, stdin or file-defined sequences of FileDO steps with pre-flight checks, placeholders and result gates. | 0-2, 10-16 |
| `apply` | `filedo apply <plan.json> [del\|move <dir>] [--on-conflict <keep\|replace\|newer\|rename\|fail>] [--yes] [--permanent] [--dry-run] [--atomic] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--on-conflict`, `del`, `move`, `--yes`, `--permanent`, `--dry-run`, `--atomic`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Apply a previously saved --plan-out JSON plan after verifying pre-apply file identity snapshots match disk; each clashing item follows its own decision field (keep, skip, replace to the Recycle Bin, newer, rename). | 0-2, 10-16 |
| `receipt verify` | `filedo receipt verify <proof.json> [--check-files] [--background\|--bg] [--stop-file <path>] [--json]` | `--check-files`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Validate a --receipt JSON integrity seal and optionally verify recorded output file sizes and SHA-256 digests on disk. | 0-2, 10-16 |
| `hist` | `filedo hist [count] [--stop-file <path>] [--json]` | `count`, `--stop-file`, `--json` | Show recent FileDO command history entries. | 0, 2, 10-12, 14-16 |
| `task register` | `filedo task register <name> (--daily <HH:mm> [--days <day>[,<day>..]] \| --logon) [--start-in <folder>] [--start-when-available] [--time-limit <dur>] [--priority <0-10>] [--description <text>] [--run-level <limited\|highest>] [--run-only-if-idle] [--idle-duration <dur>] [--idle-wait <dur>] [--stop-on-idle-end \| --no-stop-on-idle-end] [--restart-on-idle \| --no-restart-on-idle] [--replace] [--permanent] [--dry-run] [--stop-file <path>] [--json] -- <program> [args..]` | `--daily`, `--days`, `--logon`, `--start-in`, `--start-when-available`, `--time-limit`, `--priority`, `--description`, `--run-level`, `--run-only-if-idle`, `--idle-duration`, `--idle-wait`, `--stop-on-idle-end`, `--no-stop-on-idle-end`, `--restart-on-idle`, `--no-restart-on-idle`, `--replace`, `--permanent`, `--no-undo`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Register a scheduled task that starts a program daily or at your logon, with a preview. | 0, 2, 10, 12, 16 |
| `task remove` | `filedo task remove <name> [--yes] [--dry-run] [--permanent] [--stop-file <path>] [--json]` | `--yes`, `--force`, `--permanent`, `--no-undo`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Remove one scheduled task, with a preview and undo. | 0, 2, 10-12, 16 |
| `task show` | `filedo task show <name> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show one scheduled task: state, last and next run, registration XML, actions and triggers. | 0, 2, 10-12, 16 |
| `power` | `filedo power status\|shutdown\|restart\|sleep\|hibernate\|screen-off\|screen-on\|wake\|cancel [--delay <dur>] [--force] [--reopen-apps] [--wake-after <dur>] [--no-wait] [--mac <address>] [--yes] [--host <name>] [--stop-file <path>] [--json]` | `--delay`, `--wake-after`, `--mac`, `--reopen-apps`, `--force`, `--no-wait`, `--yes`, `--host`, `--stop-file`, `--json`, `nohist` | Shut down, restart, put to sleep, hibernate or wake a computer, or switch its screen off. | 0, 2, 10, 12, 15, 16 |
| `vm start` | `filedo vm start <guest> [--wait <dur>] [--stop-file <path>] [--json]` | `--wait`, `--stop-file`, `--json`, `nohist` | Start one Hyper-V guest by name and wait for it to run. | 0, 2, 10-12, 16 |
| `vm stop` | `filedo vm stop <guest> [--wait <dur>] [--stop-file <path>] [--json]` | `--wait`, `--stop-file`, `--json`, `nohist` | Shut one Hyper-V guest down through its own shutdown and wait for it to be off. | 0, 2, 10-12, 16 |
| `vm save` | `filedo vm save <guest> [--wait <dur>] [--stop-file <path>] [--json]` | `--wait`, `--stop-file`, `--json`, `nohist` | Put one Hyper-V guest to sleep by saving its state. | 0, 2, 10-12, 16 |
| `vm restart` | `filedo vm restart <guest> [--force] [--wait <dur>] [--stop-file <path>] [--json]` | `--force`, `--wait`, `--stop-file`, `--json`, `nohist` | Restart one Hyper-V guest. | 0, 2, 10-12, 16 |
| `vm resume` | `filedo vm resume <guest> [--wait <dur>] [--stop-file <path>] [--json]` | `--wait`, `--stop-file`, `--json`, `nohist` | Wake one paused or saved Hyper-V guest. | 0, 2, 10-12, 16 |
| `can` | `filedo can <command> [<option>..] [--help] [--json]` | `--help`, `--json` | Answer whether this copy of FileDO supports a command and its options. | 0, 1, 10 |
| `copies` | `filedo copies [--json]` | `--json` | List the copies of FileDO, their versions and the one started by default. | 0, 10 |
| `mcp` | `filedo mcp` | - | Start the Model Context Protocol server that lets agent programs call FileDO commands. | 0, 2 |
| `engine serve` | `filedo engine serve [--idle-timeout <duration>]` | `--idle-timeout` | Start a resident NDJSON engine session over private stdin and stdout pipes. | 0, 2, 10 |
| `data validate` | `filedo data validate <file> [--format json\|jsonl\|xml\|ini\|csv] [--encoding <name>] [--delimiter <char\|tab>] [--no-header] [--stop-file <path>] [--json] [nohist]` | `--format`, `--encoding`, `--delimiter`, `--no-header`, `--stop-file`, `--json`, `nohist` | Validate a JSON, JSONL, XML, INI or CSV file and report line-numbered syntax errors or damaged JSONL lines (read-only). | 0-2, 10-12, 14-16 |
| `data get` | `filedo data get <file> <path> [--format json\|jsonl\|xml\|ini\|csv] [--encoding <name>] [--delimiter <char\|tab>] [--no-header] [--stop-file <path>] [--json] [nohist]` | `--format`, `--encoding`, `--delimiter`, `--no-header`, `--stop-file`, `--json`, `nohist` | Read a field, array item, XML attribute/text or INI key by path, listing sibling keys when missing (read-only). | 0, 2, 10-12, 14-16 |
| `data query` | `filedo data query <file> [--path <path>] [--where "<field> <op> <value>"].. [--columns <f1,f2>] [--sort <field[:asc\|:desc]>] [--limit <N>\|--all] [--tail <N>] [--count] [--format json\|jsonl\|xml\|ini\|csv] [--encoding <name>] [--delimiter <char\|tab>] [--no-header] [--stop-file <path>] [--json] [nohist]` | `--path`, `--where`, `--columns`, `--sort`, `--limit`, `--all`, `--tail`, `--count`, `--format`, `--encoding`, `--delimiter`, `--no-header`, `--stop-file`, `--json`, `nohist` | Query structured rows with filters, column projection, sorting, limit, tail or count, tolerating damaged JSONL lines (read-only). | 0, 2, 10-12, 14-16 |
| `data append` | `filedo data append <file.jsonl> (--record <json> \| --stdin \| --record-file <path>) [--lines] [--retry-locked <dur>] [--encoding <name>] [--stop-file <path>] [--json] [nohist]` | `--record`, `--stdin`, `--record-file`, `--lines`, `--format`, `--encoding`, `--retry-locked`, `--stop-file`, `--json`, `nohist` | Validate and append compact JSON lines to a JSONL journal under an exclusive Windows file lock, preserving encoding and line endings. | 0, 2, 10-16 |
| `data patch` | `filedo data patch <file> (--set <path>=<value> \| --delete <path> \| --ops <json\|@file>).. [--string] [--create] [--dry-run] [--no-undo] [--format json\|xml\|ini\|csv] [--encoding <name>] [--delimiter <char\|tab>] [--no-header] [--retry-locked <dur>] [--stop-file <path>] [--json] [nohist]` | `--set`, `--delete`, `--ops`, `--string`, `--create`, `--dry-run`, `--no-undo`, `--format`, `--encoding`, `--delimiter`, `--no-header`, `--retry-locked`, `--stop-file`, `--json`, `nohist` | Apply targeted field updates or deletions to a JSON, XML, INI or CSV file atomically, with --dry-run diff preview and undo journal restore. | 0, 2, 10-16 |
| `agents list` | `filedo agents list [--project <key>] [--state alive\|silent] [--stop-file <path>] [--json]` | `--project`, `--state`, `--stop-file`, `--json`, `nohist` | List agents across all configured projects. | 0, 2, 10, 16 |
| `agents send` | `filedo agents send --kind stop\|pause\|attention\|info (--to-agent <id>\|--to-project <key>\|--to-ticket <id>) --text <msg> [--ticket <id>] [--path <p>] [--ttl-minutes <N>\|--expires-at <ts>] [--msg-id <id>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--sender-ticket <id>] [--stop-file <path>] [--json]` | `--kind`, `--to-agent`, `--to-project`, `--to-ticket`, `--text`, `--ticket`, `--path`, `--ttl-minutes`, `--expires-at`, `--msg-id`, `--agent-id`, `--agent-name`, `--program`, `--project`, `--sender-ticket`, `--stop-file`, `--json`, `nohist` | Send a targeted agent coordination message. | 0, 2, 10, 16 |
| `agents read` | `filedo agents read [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--kind <k>] [--target-type agent\|project\|ticket] [--target-value <v>] [--include-confirmed] [--include-others] [--include-expired] [--sent-by-me] [--no-delivery-ack] [--stop-file <path>] [--json]` | `--agent-id`, `--agent-name`, `--program`, `--project`, `--ticket`, `--kind`, `--target-type`, `--target-value`, `--include-confirmed`, `--include-others`, `--include-expired`, `--sent-by-me`, `--no-delivery-ack`, `--stop-file`, `--json`, `nohist` | Read targeted agent coordination messages. | 0, 2, 10, 16 |
| `agents confirm` | `filedo agents confirm (--msg-id <id> \| <msg-id>) [--note <text>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--stop-file <path>] [--json]` | `--msg-id`, `--note`, `--agent-id`, `--agent-name`, `--program`, `--project`, `--ticket`, `--stop-file`, `--json`, `nohist` | Confirm a coordination message. | 0, 2, 10, 16 |
| `agents ask` | `filedo agents ask (--to-agent <id> \| --exchange <id>) --ticket <id> --text <question> [--max-rounds <n>] [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--sender-ticket <id>] [--stop-file <path>] [--json]` | `--to-agent`, `--exchange`, `--ticket`, `--text`, `--max-rounds`, `--agent-id`, `--agent-name`, `--program`, `--project`, `--sender-ticket`, `--stop-file`, `--json`, `nohist` | Ask a question in a bounded agent Q&A exchange. | 0, 2, 10, 16 |
| `agents answer` | `filedo agents answer --exchange <id> --text <answer> [--agent-id <id>] [--agent-name <name>] [--program <prog>] [--project <key>] [--ticket <id>] [--stop-file <path>] [--json]` | `--exchange`, `--text`, `--agent-id`, `--agent-name`, `--program`, `--project`, `--ticket`, `--stop-file`, `--json`, `nohist` | Answer a question in an open agent Q&A exchange. | 0, 2, 10, 16 |
| `agents exchanges` | `filedo agents exchanges [--id <id>] [--ticket <id>] [--status open\|closed] [--project <key>] [--stop-file <path>] [--json]` | `--id`, `--ticket`, `--status`, `--project`, `--stop-file`, `--json`, `nohist` | List agent Q&A exchanges. | 0, 2, 10, 16 |
| `session start` | `filedo session start --profile <name> [--cwd <dir>] [--prompt <text>] [--title <text>] [--model <name>] [--env K=V] [--slot <name>] [--wait <dur>] [--sender <id>] [--agent-id <id>] [--project <key>] [--ticket <id>] [--stop-file <path>] [--json]` | `--profile`, `--cwd`, `--prompt`, `--title`, `--model`, `--env`, `--slot`, `--wait`, `--sender`, `--agent-id`, `--project`, `--ticket`, `--stop-file`, `--json`, `nohist` | Start a managed session from a named profile. | 0, 2, 10, 12, 16 |
| `session list` | `filedo session list [--all] [--stop-file <path>] [--json]` | `--all`, `--stop-file`, `--json`, `nohist` | List managed sessions. | 0, 2, 10, 12, 16 |
| `session status` | `filedo session status <id> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Inspect status of one managed session. | 0, 2, 10-12, 16 |
| `session output` | `filedo session output <id> [--offset <bytes>] [--max-bytes <n>] [--follow <dur>] [--stop-file <path>] [--json]` | `--offset`, `--max-bytes`, `--follow`, `--stop-file`, `--json`, `nohist` | Read session output from a byte offset. | 0, 2, 10-12, 16 |
| `session message` | `filedo session message <id> --text <text> [--sender <id>] [--stop-file <path>] [--json]` | `--text`, `--sender`, `--stop-file`, `--json`, `nohist` | Send a message to a running session. | 0, 2, 10-12, 16 |
| `session interrupt` | `filedo session interrupt <id> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Interrupt a session turn. | 0, 2, 10-12, 16 |
| `session stop` | `filedo session stop <id> [--grace <dur>] [--stop-file <path>] [--json]` | `--grace`, `--stop-file`, `--json`, `nohist` | Stop a managed session. | 0, 2, 10-12, 16 |
| `session resources` | `filedo session resources [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show live host resources, session slots, and devices. | 0, 2, 10, 16 |
| `gateway status` | `filedo gateway status [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show the state of the shared MCP engine. | 0, 2, 10, 16 |
| `gateway stop` | `filedo gateway stop [--force] [--stop-file <path>] [--json]` | `--force`, `--stop-file`, `--json`, `nohist` | Stop the shared MCP engine. | 0, 2, 10, 16 |
| `gateway enable` | `filedo gateway enable [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Enable the shared MCP gateway. | 0, 2, 10, 16 |
| `gateway disable` | `filedo gateway disable [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Disable the shared MCP gateway. | 0, 2, 10, 16 |
| `devices` | `filedo devices [list] [--fresh] [--kind <windows\|android>] [--name <name-or-serial>] [--timeout <dur>] [--stop-file <path>] [--json]` | `--fresh`, `--kind`, `--name`, `--timeout`, `--stop-file`, `--json`, `nohist` | Show configured computers, Android devices, live reachability, and current lease holder. | 0, 2, 10, 15, 16 |
| `devices claim` | `filedo devices claim <target>.. [--any] [--reason <text>] [--holder <label>] [--session <id>] [--project <name>] [--owner-pid <pid>] [--transcript <path>] [--stop-file <path>] [--json]` | `--any`, `--reason`, `--holder`, `--session`, `--project`, `--owner-pid`, `--transcript`, `--stop-file`, `--json`, `nohist` | Claim device lease(s) exclusively for this session and holder. | 0, 2, 10, 15, 16 |
| `devices release` | `filedo devices release [<target>..] [--all] [--holder <label>] [--session <id>] [--owner-session <id>] [--stop-file <path>] [--json]` | `--all`, `--holder`, `--session`, `--owner-session`, `--stop-file`, `--json`, `nohist` | Release one or more device leases after verifying ownership. | 0, 2, 10, 15, 16 |
| `devices renew` | `filedo devices renew [<target>..] [--all] [--holder <label>] [--session <id>] [--stop-file <path>] [--json]` | `--all`, `--holder`, `--session`, `--stop-file`, `--json`, `nohist` | Renew heartbeat timestamps on one or more owned device leases. | 0, 2, 10, 15, 16 |
| `devices sweep` | `filedo devices sweep [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Clean up expired or dead-owner lease files in the configured lease store. | 0, 2, 10, 15, 16 |
| `priv status` | `filedo priv status [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show effective privileged operation switches for this account. | 0, 2, 10-12, 16 |
| `priv service` | `filedo priv service start\|stop\|restart <name> \| startup <name> <automatic\|manual\|disabled> \| restore <snapshot-id> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Perform typed, audited Windows service actions through the background service. | 0, 2, 10-12, 16 |
| `priv env` | `filedo priv env set <name> <value> [--expand] \| remove <name> \| restore <snapshot-id> [--stop-file <path>] [--json]` | `--expand`, `--stop-file`, `--json`, `nohist` | Manage typed, reversible machine environment variables through the background service. | 0, 2, 10-12, 16 |
| `priv firewall` | `filedo priv firewall add <name> [--direction in\|out] [--action allow\|block] [--protocol tcp\|udp\|any] [--local-ports <ports>] [--remote-ports <ports>] [--program <path>] [--profile domain\|private\|public\|any] \| remove <name> \| list [--stop-file <path>] [--json]` | `--direction`, `--action`, `--protocol`, `--local-ports`, `--remote-ports`, `--program`, `--profile`, `--stop-file`, `--json`, `nohist` | Manage ownership-tagged Windows Firewall rules through the background service. | 0, 2, 10-12, 16 |
| `priv hosts` | `filedo priv hosts set <block-id> (--entry <ip=hosts>).. \| remove <block-id> \| restore <snapshot-id> [--stop-file <path>] [--json]` | `--entry`, `--stop-file`, `--json`, `nohist` | Edit a managed, reversible hosts-file block through the background service. | 0, 2, 10-12, 16 |
| `priv installer` | `filedo priv installer run <path> --sha256 <hex> [--timeout <sec\|dur>] [--arg <val>].. [-- <arg>..] [--stop-file <path>] [--json]` | `--sha256`, `--timeout`, `--arg`, `--stop-file`, `--json`, `nohist` | Execute a local installer silently after mandatory SHA-256 verification. | 0-2, 10-12, 16 |
| `priv run` | `filedo priv run <program> [--cwd <dir>] [--sha256 <hex>] [--timeout <sec\|dur>] [--arg <val>].. [-- <arg>..] [--stop-file <path>] [--json]` | `--cwd`, `--sha256`, `--timeout`, `--arg`, `--stop-file`, `--json`, `nohist` | Execute an approved executable under the separate elevated-run switch. | 0-2, 10-12, 16 |
| `priv rollback` | `filedo priv rollback list \| [restore] <snapshot-id> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | List or restore reversal snapshots created by privileged service operations. | 0, 2, 10-12, 16 |
| `shell open` | `filedo shell open <target> [--verb <v>] [--params <p>] [--working-dir <d>] [--show <normal\|minimized\|maximized\|hidden>] [--dry-run] [--stop-file <path>] [--json]` | `--verb`, `--params`, `--working-dir`, `--show`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Open a file, folder, or URL via Windows ShellExecuteExW without blocking. | 0, 2, 10-12, 16 |
| `shell reveal` | `filedo shell reveal <path> [--app <auto\|commander\|explorer>] [--dry-run] [--stop-file <path>] [--json]` | `--app`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Reveal a file or folder in FileDO Commander (default when installed) or Windows File Explorer. | 0, 2, 10-12, 16 |
| `shell shortcut read` | `filedo shell shortcut read <path> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Read target, arguments, working folder, description, icon, and window style from a .lnk file. | 0, 2, 10-12, 16 |
| `shell shortcut create` | `filedo shell shortcut create <path> --target <p> [--args <a>] [--working-dir <d>] [--description <desc>] [--icon <p>] [--icon-index <n>] [--window-style <normal\|minimized\|maximized\|hidden>] [--overwrite] [--dry-run] [--stop-file <path>] [--json]` | `--target`, `--args`, `--working-dir`, `--description`, `--icon`, `--icon-index`, `--window-style`, `--overwrite`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Create a .lnk shortcut file with target, arguments, working folder, icon, and window style. | 0, 2, 10-12, 16 |
| `shell shortcut update` | `filedo shell shortcut update <path> [--target <p>] [--args <a>] [--working-dir <d>] [--description <desc>] [--icon <p>] [--icon-index <n>] [--window-style <normal\|minimized\|maximized\|hidden>] [--dry-run] [--stop-file <path>] [--json]` | `--target`, `--args`, `--working-dir`, `--description`, `--icon`, `--icon-index`, `--window-style`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Partially update target, arguments, working folder, description, icon, or window style of a .lnk file. | 0, 2, 10-12, 16 |
| `shell recycle list` | `filedo shell recycle list [--drive <X:>] [--match <pat>] [--limit <n>] [--stop-file <path>] [--json]` | `--drive`, `--match`, `--limit`, `--stop-file`, `--json`, `nohist` | List Recycle Bin items with original path, size, deletion time, and ID. | 0, 2, 10-12, 16 |
| `shell recycle restore` | `filedo shell recycle restore [--id <id>] [--original-path <path>] [--target-dir <dir>] [--drive <X:>] [--dry-run] [--stop-file <path>] [--json]` | `--id`, `--original-path`, `--target-dir`, `--drive`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Selectively restore one Recycle Bin item by ID or original path. | 0, 2, 10-12, 16 |
| `shell recycle empty` | `filedo shell recycle empty [--drive <X:>] [--confirm <EMPTY>] [--force] [--yes] [--dry-run] [--stop-file <path>] [--json]` | `--drive`, `--confirm`, `--force`, `--yes`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Permanently empty the Recycle Bin; requires --confirm EMPTY. | 0, 2, 10-12, 16 |
| `shell handler` | `filedo shell handler <target> [--verb <v>] [--stop-file <path>] [--json]` | `--verb`, `--stop-file`, `--json`, `nohist` | Read-only lookup of the Windows app associated with an extension, path, or URI scheme. | 0, 2, 10-12, 16 |
| `shell drive list` | `filedo shell drive list [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | List current and saved Windows network drive mappings. | 0, 2, 10-12, 16 |
| `shell drive connect` | `filedo shell drive connect <remote> [--drive <X:\|*>] [--username <u>] [--password-env <VAR>] [--persistent] [--prompt] [--dry-run] [--stop-file <path>] [--json]` | `--drive`, `--username`, `--password-env`, `--persistent`, `--prompt`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Connect a UNC share to a drive letter using --password-env or interactive --prompt. | 0, 2, 10-12, 16 |
| `shell drive disconnect` | `filedo shell drive disconnect <target> [--update-profile] [--force] [--dry-run] [--stop-file <path>] [--json]` | `--update-profile`, `--force`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Remove a mapped drive letter or every mapping for a UNC share. | 0, 2, 10-12, 16 |
| `shell clipboard read` | `filedo shell clipboard read [--format <auto\|text\|files>] [--max-bytes <size>] [--max-files <n>] [--secret-mode <warn\|refuse\|mask>] [--stop-file <path>] [--json]` | `--format`, `--max-bytes`, `--max-files`, `--secret-mode`, `--stop-file`, `--json`, `nohist` | Read local clipboard text or CF_HDROP file list with size limits and secret detection. | 0, 2, 10-12, 16 |
| `shell clipboard write` | `filedo shell clipboard write [--text <text>] [--file <path>] [--format <auto\|text\|files>] [--max-bytes <size>] [--max-files <n>] [--secret-mode <warn\|refuse>] [--private] [--dry-run] [--stop-file <path>] [--json]` | `--text`, `--file`, `--format`, `--max-bytes`, `--max-files`, `--secret-mode`, `--private`, `--dry-run`, `--stop-file`, `--json`, `nohist` | Write text or CF_HDROP file list with size cap, secret check, and optional privacy flags. | 0, 2, 10-12, 16 |
| `shell clipboard clear` | `filedo shell clipboard clear [--dry-run] [--stop-file <path>] [--json]` | `--dry-run`, `--stop-file`, `--json`, `nohist` | Empty the local Windows clipboard with bounded retry. | 0, 2, 10-12, 16 |

What a code means for one operation. Every other code has the meaning of the table under Exit codes.

| Operation | Exit code | Meaning |
| --- | --- | --- |
| `copy` | 1 | With --verified: data read back from the target differs from the source |
| `fastcopy` | 1 | With --verified: data read back from the target differs from the source |
| `synccopy` | 1 | With --verified: data read back from the target differs from the source |
| `balanced` | 1 | With --verified: data read back from the target differs from the source |
| `maxcopy` | 1 | With --verified: data read back from the target differs from the source |
| `smartcopy` | 1 | With --verified: data read back from the target differs from the source |
| `safecopy` | 1 | With --verified: data read back from the target differs from the source |
| `compare` | 1 | With --strict: the two sides differ |
| `check` | 1 | Damaged or unreadable files were found |
| `check-duplicates` | 1 | The archive of the duplicates did not read back as it was written; no duplicate was deleted |
| `backup` | 1 | The new backup did not read back as it was written; it did not get its final name |
| `backup verify` | 1 | The backup is damaged, or it is not a backup archive that can be read |
| `backup set` | 1 | An archive of the set is damaged or did not read back as it was written |
| `archive` | 1 | The new archive did not pass its check; it was discarded and the sources were not touched |
| `archive list` | 1 | The file is not a zip, 7z, RAR or CBR archive that can be read, or it is damaged |
| `archive extract` | 1 | An entry is broken and was not written, or the file is not a zip, 7z, RAR or CBR archive that can be read |
| `archive test` | 1 | An entry is broken, or the file is not a zip, 7z, RAR or CBR archive that can be read |
| `archive add` | 1 | The file is not a zip archive that can be read, or the new archive did not read back as planned; the old one is not touched |
| `offload` | 1 | Data read back from the target differs from the source; that source file is kept |
| `mirror` | 1 | With --verified: data read back from the mirror differs from the source |
| `restore` | 1 | The archive is damaged or is not an archive that can be read, or a restored file did not read back as it was written |
| `wipe` | 1 | With --verified: items are still in the folder after the wipe |
| `split` | 1 | With --verified: a part did not read back as it was written |
| `combine` | 1 | A part is damaged or incomplete, or the result does not match the checksum list; no file was left behind |
| `move` | 1 | With --verified: data read back from the target differs from the source |
| `undo` | 11 | There is no run with this number, or a file to restore is missing |
| `rehash` | 1 | With --verified: a file did not read back as it was written |
| `select` | 1 | With --verified: data read back from the target differs from the source |
| `lock acquire` | 2 | Another process holds the lock, or the run could not judge |
| `lock release` | 2 | The lock belongs to another process and its --token was not given, or the run could not judge |
| `process stop` | 1 | A process of the tree was refused, or a process still runs |
| `process stop` | 11 | There is no such process, it has already ended, or none matches --path-under and --cmdline-contains |
| `process stop` | 12 | The process belongs to the system, to another user or to FileDO itself, or does not match --name or --started |
| `process watch` | 1 | The process went over a limit that was given |
| `hash` | 1 | A checksum differs from the expected one, or a listed file is missing or new |
| `replace-text` | 1 | With --verified: a changed file did not read back as it was written |
| `wait` | 2 | The condition was not met in the time of --timeout, or the run could not judge |
| `run` | 1 | The program failed, reached its time limit or printed nothing for too long |
| `run` | 11 | The program or its folder was not found, or there is no run with this number |
| `run` | 12 | Windows refused the access the run needs, or the sandbox asked for cannot be used; nothing was started |
| `fill` | 1 | With del: a test file could not be deleted. With --verified: a test file did not read back as it was written |
| `fill verify` | 1 | Test files do not hold the data written to them: the real capacity is smaller than the drive claims |
| `checkup` | 1 | The check judged the drive faulty |
| `test` | 1 | Written data did not read back: the drive is faulty or its real capacity is smaller than it claims |
| `probe` | 1 | The drive does not keep data at its full size: the real capacity is smaller than it claims |
| `probe-port` | 1 | At least one of the ports is not open |
| `ping` | 1 | Host did not answer |
| `fetch check` | 1 | The certificate has expired, is not valid, or does not match --fingerprint |
| `fetch get` | 1 | The checksum of the download differs from the expected one; nothing was written |
| `from` | 1 | A line of the list found a defect, or a container line of a longer list ended with 20 or 21 |
| `chain` | 1 | A step of the chain found a defect, or a container step ended with 20 or 21 |
| `apply` | 1 | With --verified: data read back from the target differs from the source |
| `receipt verify` | 1 | The receipt was changed or damaged, or a file no longer matches it |
| `task register` | 10 | Usage error, or a task of that name exists already and --replace was not given |
| `can` | 0 | yes: the command takes every option asked about |
| `can` | 1 | no: an unknown command, option or value; the answer names the nearest |
| `can` | 10 | no command was named |
| `copies` | 0 | listed |
| `copies` | 10 | an unknown option |
| `mcp` | 0 | the server read its input to the end and stopped |
| `mcp` | 2 | the server could not start, or reading its input failed |
| `engine serve` | 0 | the session ended cleanly on stdin EOF or idle timeout |
| `engine serve` | 2 | the session could not start, or reading stdin failed |
| `engine serve` | 10 | an argument or option passed to engine serve was refused |
| `data validate` | 1 | The file is not valid in its format |
| `priv installer` | 1 | The installer ended with a code other than 0 |
| `priv run` | 1 | The program ended with a code other than 0 |

### `fdsec`

Password-protected .fd-sec secure containers (secure, unsecure, reveal, fdsec info/verify/register/unregister). Every verb accepts --json for a single machine-readable answer line.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** FDSEC-BEHAVIOUR
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does | Exit codes |
| --- | --- | --- | --- | --- |
| `secure` | `filedo (<target> secure \| secure --items-from <file\|->) [to <dst>] [rename] [suite2] [del\|wipe] [-y] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `to`, `rename`, `suite2`, `del`, `wipe`, `-y`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--items-from`, `--stop-file`, `--json`, `nohist` | Pack files or folders into individual password-protected .fd-sec containers. | 0-2, 10-16, 20-22 |
| `unsecure` | `filedo <container> unsecure [here\|to <dst>] [rename] [start] [del] [-y] [pe:<VAR>\|pf:<file>\|k:<key>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `here`, `to`, `rename`, `start`, `del`, `-y`, `pe:`, `pf:`, `k:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Restore the original file or folder from a .fd-sec container. | 0-2, 10-16, 20-22 |
| `reveal` | `filedo <container> reveal [-rw] [--stop-file <path>] [pe:<VAR>\|pf:<file>\|k:<key>] [--background\|--bg] [--json]` | `-rw`, `--stop-file`, `pe:`, `pf:`, `k:`, `--background`, `--bg`, `--json`, `nohist` | Open one .fd-sec container in its app inside a swept sandbox (requires --stop-file with --json). | 0, 2, 10-16, 20-22 |
| `fdsec info` | `filedo fdsec info <container> [pe:<VAR>\|pf:<file>\|k:<key>] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `k:`, `--stop-file`, `--json`, `nohist` | Read authenticated container suite, format version and size metadata. | 0, 2, 10-16, 20-22 |
| `fdsec verify` | `filedo fdsec verify <container> [pe:<VAR>\|pf:<file>\|k:<key>] [--background\|--bg] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `k:`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Verify every chunk and digest of a .fd-sec container without writing plaintext. | 0, 2, 10-16, 20-22 |
| `fdsec list` | `filedo fdsec list <container> [pe:<VAR>\|pf:<file>\|k:<key>] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `k:`, `--stop-file`, `--json`, `nohist` | List a container's entries with sizes and dates without writing anything. | 0, 2, 10-16, 20-22 |
| `fdsec extract` | `filedo fdsec extract <container> (to <dir> \| --temp) [--entry <path>].. [--entries-from <list>] [--on-conflict <keep\|rename\|newer\|replace\|fail>] [-y] [--permanent] [--stop-file <path>] [pe:<VAR>\|pf:<file>\|k:<key>] [--json]` | `to`, `--temp`, `--entry`, `--entries-from`, `--on-conflict`, `-y`, `--permanent`, `--stop-file`, `pe:`, `pf:`, `k:`, `--json`, `nohist` | Extract chosen entries into a folder or a temporary folder that is removed afterwards. | 0, 2, 10-16, 20-22 |
| `fdsec register` | `filedo fdsec register [-all-users] [--stop-file <path>] [--json]` | `-all-users`, `--stop-file`, `--json` | Register the File DO.. Explorer menu and .fd-sec file type. | 0, 2, 10-12, 14-16 |
| `fdsec unregister` | `filedo fdsec unregister [-all-users] [--stop-file <path>] [--json]` | `-all-users`, `--stop-file`, `--json` | Remove FileDO-marked Explorer menu entries and .fd-sec file association. | 0, 2, 10-12, 14-16 |

What a code means for one operation. Every other code has the meaning of the table under Exit codes.

| Operation | Exit code | Meaning |
| --- | --- | --- |
| `secure` | 1 | With --verified: a written file did not read back as it was written |
| `unsecure` | 1 | With --verified: a written file did not read back as it was written |

### `vd`

Virtual disks (.fdd containers and FileDO GPT partitions, 32 verbs). Every verb accepts --json for a single machine-readable answer line.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** FDD-BEHAVIOUR
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does | Exit codes |
| --- | --- | --- | --- | --- |
| `vd new` | `filedo vd new <file.fdd> <size> [plain\|fast\|ram\|vault] [label <text>] [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json] \| filedo vd new part <disk> size <N\|max> [at <offset>] [plain\|fast\|ram\|vault] [as <name>] [label <text>] [force] [--stop-file <path>] [--json]` | `label`, `part`, `profile`, `pe:`, `pf:`, `force`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Create a new .fdd virtual disk container or partition disk. | 0-2, 10-16, 20-24 |
| `vd mount` | `filedo vd mount <container\|name> [as <X:>] [ro] [norepair] [pe:<VAR>\|pf:<file>] [--stop-file <path>] [--json]` | `letter`, `ro`, `pe:`, `pf:`, `norepair`, `--stop-file`, `--json`, `nohist` | Mount a .fdd container or registered disk as a drive letter. | 0, 2, 10-16, 20-24 |
| `vd run` | `filedo vd run <container\|name> (<step-cmd>.. \| --step <cmd> \| - \| --file <path>) [as <X:>] [ro\|rw] [nosave] [verify] [norepair] [--unmount-retry <dur>] [pe:<VAR>\|pf:<file>] [--dry-run] [--atomic] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `letter`, `ro`, `rw`, `nosave`, `verify`, `--unmount-retry`, `--dry-run`, `--atomic`, `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `norepair`, `--stop-file`, `--json`, `nohist` | Mount a .fdd virtual disk container, run one FileDO command or chain with {root}/{drive} placeholders, save on success and unmount. | 0-2, 10-16, 20-24 |
| `vd unmount` | `filedo vd unmount <container\|name\|letter> [nosave] [force] [--stop-file <path>] [--json]` | `nosave`, `force`, `--stop-file`, `--json`, `nohist` | Unmount a mounted virtual disk. | 0, 2, 10-16, 20-24 |
| `vd info` | `filedo vd info <container\|name> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show header metadata for a .fdd container or partition disk. | 0, 2, 10-16, 20-24 |
| `vd verify` | `filedo vd verify <container\|name> [pe:<VAR>\|pf:<file>] [--background\|--bg] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Verify container structure and data integrity. | 0, 2, 10-16, 20-24 |
| `vd export` | `filedo vd export <container\|name> <out.img> [raw\|vhd] [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `raw`, `vhd`, `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Export a virtual disk's raw volume image. | 0-2, 10-16, 20-24 |
| `vd save` | `filedo vd save <container\|name\|letter> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Flush and save dirty RAM-profile disk blocks to its container. | 0, 2, 10-16, 20-24 |
| `vd compact` | `filedo vd compact <container\|name> [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Reclaim unused space inside a .fdd container. | 0, 2, 10-16, 20-24 |
| `vd grow` | `filedo vd grow <container\|name> <size> [pe:<VAR>\|pf:<file>] [--background\|--bg] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `--background`, `--bg`, `--stop-file`, `--json`, `nohist` | Increase the logical size of a .fdd container. | 0, 2, 10-16, 20-24 |
| `vd format` | `filedo vd format <container\|name> [fs ntfs\|exfat] [label <text>] [force] [pe:<VAR>\|pf:<file>] [--stop-file <path>] [--json]` | `label`, `fs`, `force`, `pe:`, `pf:`, `--stop-file`, `--json`, `nohist` | Format the volume inside a virtual disk container. | 0, 2, 10-16, 20-24 |
| `vd chkdsk` | `filedo vd chkdsk <container\|name> [fix] [force] [pe:<VAR>\|pf:<file>] [--stop-file <path>] [--json]` | `fix`, `force`, `pe:`, `pf:`, `--stop-file`, `--json`, `nohist` | Check or repair the filesystem inside a virtual disk. | 0, 2, 10-16, 20-24 |
| `vd seal` | `filedo vd seal <container\|name> <out.fdd> [nopass] [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `nopass`, `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Seal a virtual disk into an encrypted copy. | 0-2, 10-16, 20-24 |
| `vd clone` | `filedo vd clone <container\|name> <out.fdd> [nopass] [pe:<VAR>\|pf:<file>] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `nopass`, `pe:`, `pf:`, `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Clone a virtual disk into a new container with a fresh id. | 0-2, 10-16, 20-24 |
| `vd pass` | `filedo vd pass <container\|name> [pe:<VAR>\|pf:<file>] [new pe:<VAR>\|pf:<file>] [--stop-file <path>] [--json]` | `new`, `pe:`, `pf:`, `--stop-file`, `--json`, `nohist` | Change the password or key of a virtual disk. | 0, 2, 10-16, 20-24 |
| `vd destroy` | `filedo vd destroy <container\|name> [wipe] [force] [--stop-file <path>] [--json]` | `wipe`, `force`, `--stop-file`, `--json`, `nohist` | Permanently destroy a virtual disk container or partition. | 0, 2, 10-16, 20-24 |
| `vd list` | `filedo vd list [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | List registered virtual disk containers. | 0, 2, 10-16, 20-24 |
| `vd status` | `filedo vd status [--stop-file <path>] [json\|--json]` | `json`, `--stop-file`, `--json`, `nohist` | Show mounted virtual disks, transport state and shutdown guard status. | 0, 2, 10-16, 20-24 |
| `vd add` | `filedo vd add <file.fdd> [as <name>] [--stop-file <path>] [--json]` | `as`, `--stop-file`, `--json`, `nohist` | Register an existing .fdd container by name. | 0, 2, 10-16, 20-24 |
| `vd forget` | `filedo vd forget <name\|file.fdd> [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Remove a container from the registry without deleting its file. | 0, 2, 10-16, 20-24 |
| `vd auto` | `filedo vd auto <name> logon [--stop-file <path>] [--json] \| filedo vd auto off <name> [--stop-file <path>] [--json]` | `logon`, `off`, `--stop-file`, `--json`, `nohist` | Enable or disable automatic mount at logon for a registered disk. | 0, 2, 10-16, 20-24 |
| `vd share` | `filedo vd share <name> <on\|off> [ro] [as <name>] [--stop-file <path>] [--json]` | `as`, `on`, `off`, `ro`, `--stop-file`, `--json`, `nohist` | Configure sharing of a virtual disk through FMS for Windows. | 0, 2, 10-16, 20-24 |
| `vd open` | `filedo vd open <name> [pe:<VAR>\|pf:<file>] [--stop-file <path>] [--json]` | `pe:`, `pf:`, `--stop-file`, `--json`, `nohist` | Open a shared virtual disk in FMS for Windows. | 0, 2, 10-16, 20-24 |
| `vd close` | `filedo vd close <name> [force] [--stop-file <path>] [--json]` | `force`, `--stop-file`, `--json`, `nohist` | Close a shared virtual disk in FMS for Windows. | 0, 2, 10-16, 20-24 |
| `vd autostart` | `filedo vd autostart <name> <on\|off> [--stop-file <path>] [--json]` | `on`, `off`, `--stop-file`, `--json`, `nohist` | Toggle shared-disk autostart in FMS for Windows. | 0, 2, 10-16, 20-24 |
| `vd stop` | `filedo vd stop [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Stop idle virtual disk block servers when nothing is mounted. | 0, 2, 10-16, 20-24 |
| `vd autorepair` | `filedo vd autorepair [status] [mount on\|off] [sight on\|off] [--stop-file <path>] [--json]` | `status`, `mount`, `sight`, `--stop-file`, `--json`, `nohist` | Read or set the automatic repair settings of virtual disks. | 0, 2, 10-16, 20-24 |
| `vd disks` | `filedo vd disks [--stop-file <path>] [json\|--json]` | `json`, `--stop-file`, `--json`, `nohist` | List physical disks and free GPT space for partition containers. | 0, 2, 10-16, 20-24 |
| `vd image` | `filedo vd image <name> [to] <new.fdd> [force] [--turbo\|--fastest\|--background\|--bg] [--verified\|--verify-write] [--stop-file <path>] [--json]` | `--turbo`, `--fastest`, `--background`, `--bg`, `--verified`, `--verify-write`, `--stop-file`, `--json`, `nohist` | Export a raw image of a partition virtual disk. | 0-2, 10-16, 20-24 |
| `vd adopt` | `filedo vd adopt fdpart:{GUID} [as <name>] [--stop-file <path>] [--json]` | `as`, `--stop-file`, `--json`, `nohist` | Adopt an existing FileDO GPT partition into the registry. | 0, 2, 10-16, 20-24 |
| `vd guard` | `filedo vd guard <on\|off\|run\|status> [--stop-file <path>] [--json]` | `on`, `off`, `run`, `status`, `--stop-file`, `--json`, `nohist` | Turn on, turn off or inspect the shutdown save guard. | 0, 2, 10-16, 20-24 |
| `vd register` | `filedo vd register [-all-users] [--stop-file <path>] [--json]` | `-all-users`, `--stop-file`, `--json`, `nohist` | Register the .fdd file association and Explorer verbs. | 0, 2, 10-16, 20-24 |
| `vd unregister` | `filedo vd unregister [-all-users] [--stop-file <path>] [--json]` | `-all-users`, `--stop-file`, `--json`, `nohist` | Remove the .fdd file association and Explorer verbs. | 0, 2, 10-16, 20-24 |

What a code means for one operation. Every other code has the meaning of the table under Exit codes.

| Operation | Exit code | Meaning |
| --- | --- | --- |
| `vd new` | 1 | With --verified: a written file did not read back as it was written |
| `vd run` | 1 | A step found a defect. With --verified: a written file did not read back as it was written |
| `vd export` | 1 | With --verified: a written file did not read back as it was written |
| `vd seal` | 1 | With --verified: a written file did not read back as it was written |
| `vd clone` | 1 | With --verified: a written file did not read back as it was written |
| `vd image` | 1 | With --verified: a written file did not read back as it was written |

### `query`

Read live Windows facts and local file history without opening the FileDO window.

- **Executable:** `filedo.exe`
- **Usage:** `filedo query help`
- **Exit contract:** CLI-EVENT-STREAM
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does | Exit codes |
| --- | --- | --- | --- | --- |
| `query system` | `filedo query system [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show the Windows build, native architecture, uptime, logical processor count and physical memory. | 0, 2, 10-12, 14-16 |
| `query cpu` | `filedo query cpu [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Sample overall Windows CPU utilization over a short interval. | 0, 2, 10-12, 14-16 |
| `query firmware` | `filedo query firmware [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Show the motherboard vendor and model, BIOS version and release date, and CPU microcode revision. | 0, 2, 10-12, 14-16 |
| `query memory` | `filedo query memory [--limit <N>] [--group <name\|tree\|none>] [--stop-file <path>] [--json]` | `--limit`, `--group`, `--stop-file`, `--json`, `nohist` | Show physical and commit memory, page files, kernel pools and the heaviest programs. | 0, 2, 10-12, 14-16 |
| `query processes` | `filedo query processes [--name <exe>].. [--pid <N>].. [--details] [--cmdline <text>] [--tree] [--top <memory\|cpu>] [--limit <N>] [--sample <dur>] [--no-group] [--modules] [--threads] [--stop-file <path>] [--json]` | `--name`, `--pid`, `--details`, `--cmdline`, `--tree`, `--top`, `--limit`, `--sample`, `--no-group`, `--modules`, `--threads`, `--stop-file`, `--json`, `nohist` | List running executables with PID, parent PID/name, path, memory and start time, search command lines, show process trees, or rank top memory/CPU consumers. | 0, 2, 10-12, 14-16 |
| `query ports` | `filedo query ports [--listen] [--protocol <tcp\|udp\|all>] [--port <N>] [--pid <N>] [--name <exe>] [--address <ip>] [--free [--range <min-max>] [--host <ip>]] [--stop-file <path>] [--json]` | `--listen`, `--protocol`, `--port`, `--pid`, `--name`, `--address`, `--free`, `--range`, `--host`, `--stop-file`, `--json`, `nohist` | List TCP and UDP ports with addresses, state, PID, program name, path and command line, or return one unused local port. | 0, 2, 10-12, 14-16 |
| `query adapters` | `filedo query adapters [--all] [--match <text>] [--stop-file <path>] [--json]` | `--all`, `--match`, `--stop-file`, `--json`, `nohist` | List network adapters with status, type, MAC, MTU, IPv4 and IPv6 addresses, gateways and DNS servers. | 0, 2, 10-12, 14-16 |
| `query neighbors` | `filedo query neighbors [<ip>..] [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | List the operating system's IPv4 and IPv6 neighbor (ARP/ND) table: address, MAC, state and interface, optionally filtered by IP address. | 0, 2, 10-12, 14-16 |
| `query dns` | `filedo query dns <host> [--type <a\|aaaa\|cname\|mx\|ns\|txt\|ptr\|all>] [--timeout <dur>] [--stop-file <path>] [--json]` | `--type`, `--timeout`, `--stop-file`, `--json`, `nohist` | Resolve A, AAAA, CNAME, MX, NS, TXT and PTR records with the time the lookup took. | 0, 2, 10-12, 14-16 |
| `query drives` | `filedo query drives [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | List local drive letters with volume label, filesystem, total/free/available bytes and usage percentage. | 0, 2, 10-12, 14-16 |
| `query devices` | `filedo query devices [--class <name>] [--match <text>] [--stop-file <path>] [--json]` | `--class`, `--match`, `--stop-file`, `--json`, `nohist` | List present Windows devices with hardware and instance identifiers and problem status, or filter by setup class or by text. | 0, 2, 10-12, 14-16 |
| `query git` | `filedo query git [--limit <N>] [--stop-file <path>] [--json] [--] <file>` | `--limit`, `--stop-file`, `--json`, `nohist` | Read repository root, branch, dirty status and recent local Git commits affecting one file, following renames. | 0, 2, 10-12, 14-16 |
| `query vm` | `filedo query vm [--name <guest>] [--stop-file <path>] [--json]` | `--name`, `--stop-file`, `--json`, `nohist` | List the Hyper-V guests of this computer with state, uptime, memory, processors, network addresses and disk files, or one guest by exact name. | 0, 2, 10-12, 16 |
| `query past` | `filedo query past processes\|load\|folders [--last <time>] [--from <time>] [--to <time>] [--name <exe>] [--text <part>] [--path <folder>] [--limit <n>] [--stop-file <path>] [--json]` | `--last`, `--from`, `--to`, `--name`, `--text`, `--path`, `--limit`, `--stop-file`, `--json`, `nohist` | Query recorded processes, load or folder changes from the FileDO service; shows gaps first. | 0, 2, 10, 11, 16 |
| `query path` | `filedo query path [<program>..] [--stop-file <path>] [--json]` | `--stop-file`, `--json`, `nohist` | Resolve a program name over the search path: every match in order, the one that runs, shadowed copies and broken folders. | 0, 2, 10-12, 14-16 |
| `query certificates` | `filedo query certificates [--store <name>] [--subject <text>] [--scope user\|machine] [--stop-file <path>] [--json]` | `--store`, `--subject`, `--scope`, `--stop-file`, `--json`, `nohist` | List a certificate store of this user or the computer: subject, issuer, thumbprint and validity; never a private key. | 0, 2, 10-12, 14-16 |
| `query env` | `filedo query env [<name>] [--match <text>] [--scope process\|user\|machine] [--reveal] [--stop-file <path>] [--json]` | `--match`, `--scope`, `--reveal`, `--stop-file`, `--json`, `nohist` | List environment variables of this process, the user or the computer; values that look like secrets are masked. | 0, 2, 10-12, 14-16 |
| `query apps` | `filedo query apps [--match <text>] [--source desktop\|store\|winget\|scoop\|chocolatey] [--all-entries] [--stop-file <path>] [--json]` | `--match`, `--source`, `--all-entries`, `--stop-file`, `--json`, `nohist` | List installed desktop programs, Store packages and winget, Scoop and Chocolatey entries with version, publisher and scope. | 0, 2, 10-12, 14-16 |
| `query registry` | `filedo query registry <key> [--value <name>] [--limit <n>] [--reveal] [--recurse] [--stop-file <path>] [--json]` | `--value`, `--limit`, `--reveal`, `--recurse`, `--stop-file`, `--json`, `nohist` | Read one registry key: its subkeys and values with their types, or one value; missing and access denied are told apart. | 0, 2, 10-12, 14-16 |
| `query services` | `filedo query services [--match <text>] [--state <state>] [--stop-file <path>] [--json]` | `--match`, `--state`, `--stop-file`, `--json`, `nohist` | List Windows services with state, startup mode, process id, account and owning executable, or filter them. | 0, 2, 10-12, 14-16 |
| `query tasks` | `filedo query tasks [--match <text>] [--state <state>] [--stop-file <path>] [--json]` | `--match`, `--state`, `--stop-file`, `--json`, `nohist` | List scheduled tasks of every folder with state, last run time and result, next run time and missed runs, or filter them. | 0, 2, 10-12, 14-16 |
| `query events` | `filedo query events [--log <name>] [--source <name>] [--level <levels>] [--id <numbers>] [--last <time>] [--from <time>] [--to <time>] [--limit <n>] [--stop-file <path>] [--json]` | `--log`, `--source`, `--level`, `--id`, `--last`, `--from`, `--to`, `--limit`, `--stop-file`, `--json`, `nohist` | Read recent Windows event log entries by log, source, level, event id and time, newest first and never more than the limit. | 0, 2, 10-12, 14-16 |

### `android`

Android device logcat and package operations over the system adb client (android log, android packages). Requires --host naming an Android device; never kills or restarts the shared adb server.

- **Executable:** `filedo.exe`
- **Usage:** `filedo help`
- **Exit contract:** CLI-EVENT-STREAM
- **Event contract:** CLI-EVENT-STREAM

| Operation | Synopsis | Options | What it does | Exit codes |
| --- | --- | --- | --- | --- |
| `android log` | `filedo android log --host <android> [--app <pkg>] [--tag <tag>].. [--level <lvl>] [--limit <N>] [--timeout <dur>] [--contains <text>].. [--from-start] [--all] [--clear] [--stop-file <path>] [--json]` | `--app`, `--tag`, `--level`, `--limit`, `--timeout`, `--contains`, `--from-start`, `--all`, `--clear`, `--host`, `--stop-file`, `--json`, `--quiet`, `--events`, `nohist` | Read Android logcat over adb with a time limit, app, tag and level filters, and a line cap, or wait until text appears. Never clears logcat unless --clear is passed. | 0, 2, 10-12, 14-16 |
| `android packages` | `filedo android packages --host <android> [--name <text>] [--third-party\|--system] [--limit <N>] [--stop-file <path>] [--json] \| filedo android packages --host <android> --install <apk-path> [--stop-file <path>] [--json]` | `--name`, `--third-party`, `--system`, `--limit`, `--install`, `--host`, `--stop-file`, `--json`, `--quiet`, `--events`, `nohist` | List installed Android packages with versionName and versionCode over adb, or install a local .apk as an update that keeps app data. Never uninstalls or clears data. | 0-2, 10-16 |

What a code means for one operation. Every other code has the meaning of the table under Exit codes.

| Operation | Exit code | Meaning |
| --- | --- | --- |
| `android packages` | 1 | APK update refused because of signature mismatch or version downgrade; no app is uninstalled or cleared |

## Shared options

Switches that more than one command accepts. `filedo -?` and `filedo help` list all of them; a command's own help card lists the ones it takes.

| Switch | Kind | Meaning |
| --- | --- | --- |
| `--json` | bool | Print one machine-readable JSON result line. |
| `nohist` | bool | Do not record this run in history.json. |
| `--quiet` | bool | Print only the result: no header, hints, progress or closing lines. |
| `--turbo` | bool | Maximize memory buffers and parallel workers (conflicts with --background). |
| `--background` | bool | Lower CPU, I/O and memory priority (conflicts with --turbo). |
| `--verified` | bool | Flush and re-read written bytes unbuffered to verify SHA-256 (conflicts with --dry-run). |
| `--dry-run` | bool | Simulate and preview changes without modifying files (conflicts with --verified). |
| `--plan-out` | path | Write a reviewable JSON plan file for filedo apply. |
| `--record-history` | bool | Allow dry-run to still append a record to history.json (requires --dry-run). |
| `--max-files` | int | Cap or refuse when matched files exceed N (integer >= 1). |
| `--max-bytes` | size | Cap or refuse when matched bytes exceed size (e.g. 50MB, 2GB; >= 1B). |
| `--max-duration` | duration | Stop gracefully after duration (e.g. 30s, 5m; >= 1ms). |
| `--retry-locked` | duration | Retry transient file locks up to duration (0s or e.g. 5s). |
| `--atomic` | bool | Roll back all changes if any item fails (conflicts with --permanent). |
| `--on-conflict` | enum | Choose conflict handling: keep, replace, newer, rename, or fail. |
| `--receipt` | path | Write a SHA-256 sealed JSON proof receipt to the given path. |
| `--yes` | bool | Skip confirmation prompt (safety checks still run). |
| `--permanent` | bool | Delete directly instead of moving to Recycle Bin (conflicts with --atomic). |
| `--resume` | bool | Continue from saved checkpoint or partial transfer state. |
| `pe:<VAR>\|pf:<file>\|k:<keyfile>\|p:<pw>` | credential | Read password from env var (pe:), file (pf:), or keyfile (k:). |
| `--stop-file` | path | Path watched to trigger a graceful stop. |
| `--events` | path | Path of the JSON Lines event stream of a supervised run. |
| `--host` | string | Run this command on a configured SSH computer or an Android device over adb. |
| `--from-host` | string | Source computer for copy, move or compare (local or a configured SSH host). |
| `--to-host` | string | Destination computer for copy, move or compare (local or a configured SSH host). |

## Exit codes

Every FileDO command - forwarded window commands, target-first operations, `fdsec` and `vd` - returns a code from one unified vocabulary:

`filedo help exit-codes` prints this table, with `--json` too.

| Code | Verdict | Meaning |
| --- | --- | --- |
| 0 | Passed/Done | Passed or done |
| 1 | Failed | Command ran and found a defect or failed |
| 2 | Not proven | Not proven (unclassified failure or time limit reached) |
| 10 | Not proven | Usage error, declined prompt, or unknown option |
| 11 | Not proven | Target missing, not ready, or busy |
| 12 | Not proven | Permission denied or elevation mismatch |
| 13 | Not proven | Insufficient space or resources |
| 14 | Not proven | Hardware I/O error or invalid target name |
| 15 | Not proven | Network or share failure |
| 16 | Stopped | Stopped by the caller before completion |
| 20 | Failed | Wrong credential or tampered container |
| 21 | Failed | Damaged or truncated container |
| 22 | Not proven | Unsupported container format or feature |
| 23 | Not proven | Virtual disk transport unavailable |
| 24 | Not proven | Virtual disk container is busy or locked |

- The verdict word goes with the code: Passed (a question was answered and nothing is wrong), Done (the work was carried out), Failed (a defect was found or a container answered no), Stopped (stopped by the caller) and Not proven (the run could not judge).
- Codes 20-24 are container outcomes, reported as they are by one container command.
- In a batch of more than one line, a container code 20 or 21 ends the whole run with 1 (Failed), and the codes 22, 23 and 24 end it with 2 (Not proven).

## Answers and console behaviour

- A read-only question such as `vd status` answers `Passed` while a holder or a state in its answer is `unknown`: the verdict word is about the question asked, not about the disk.
- A second Ctrl+C within 3 seconds ends the program at once with 2, `Not proven`, not 16: a forced exit proves nothing. A defect the run had already found is kept, and the run then ends with 1, `Failed`.
- App commands print their answer without a header and without a `Result:` line. `hist` and `help` print no `Result:` line either, but keep the usual header and `Finish:` line, which `--quiet` removes.
- `--quiet` is the common switch that shortens console text. Some verbs also keep their older words: `quiet`, `q`, `short`, `s` and `--summary`, each only on the verbs that list it. `nohist` is the word spelling of `--no-history`: it keeps a run out of the history and does not change the text. There is no common `--verbose`.
- `check` has its own `--quiet`, `--verbose` and `--precount` switches. Each option of `check` can also be set by a `FILEDO_CHECK_*` environment variable, such as `FILEDO_CHECK_QUIET=1`, `FILEDO_CHECK_VERBOSE=1` and `FILEDO_CHECK_PRECOUNT=0`; an option on the command line wins over the variable.

A `--json` answer has one of three shapes:

| Shape | Who gives it | Members |
| --- | --- | --- |
| A run | console operations, `vd`, `fdsec`, `query`, `hist`, `help` | `schemaVersion`, `command`, `status`, `verdict`, `exitCode`, `elapsedMs`, and when they apply `reason`, `message`, `startedAt`, `finishedAt`, `numbers`, `artifacts`, `undo`, `next`, `items`, `moreItems`, `data`, `filesLeft`, `reports`, `detailFile` |
| An app command | the commands of the table above, such as `status` or `version` | `schemaVersion`, `requestId`, `command`, `status`, `verdict`, `exitCode`, and when they apply `reason`, `message`, `data` |
| The command list | `commands --json` | `schemaVersion`, `product`, `exe`, `cliVersion`, `families`, `commands` |

A value in `numbers` is not always a number: it may hold words, such as the file system or the volume name in the answer of `info`.

## Answer fields

The members of `data`, `numbers` and `items[]` of a `--json` answer. A member is present only when it applies to the run. A name with `[]` is a member of each element of a list. The common members can stand in the answer of any command below.

### Common members

| Member | Meaning |
| --- | --- |
| `numbers.itemsMissing` | Selected items (--items-from) that do not exist. |
| `numbers.itemsRefused` | Selected items refused by a safety check. |
| `numbers.itemsResumed` | Selected items left alone because an earlier run had finished them. |
| `numbers.lockRetries` | Retries made on files another program held. |
| `numbers.lockWaitedMs` | Time spent waiting for held files, in milliseconds. |
| `numbers.locksCleared` | Held files that became free during the retries. |
| `data.receiptPath` | Where the proof receipt was written. |
| `data.runModes` | The run modes in effect, when any were asked. |
| `data.note` | A remark about the run, such as why a locked file was not read. |
| `data.shadowRead.count` | Locked files read from a shadow copy. |
| `data.shadowRead.files[].path` | A file read from a shadow copy. |
| `data.shadowRead.files[].takenAt` | When the shadow copy of that file was taken. |
| `data.lockRetry.budgetMs` | The --retry-locked time allowed, in milliseconds. |
| `data.lockRetry.retries` | Retries made. |
| `data.lockRetry.waitedMs` | Time spent waiting, in milliseconds. |
| `data.lockRetry.cleared` | True when every held file became free. |
| `data.lockRetry.clearedCount` | Held files that became free. |
| `data.lockRetry.failedCount` | Files that stayed held. |
| `data.lockRetry.holders[].pid` | Process id of a program holding a file. |
| `data.lockRetry.holders[].name` | Name of that program. |
| `data.lockRetry.holders[].service` | Its Windows service name, when it is a service. |
| `data.replaceWait.count` | Replacements that Windows held for a second or longer. |
| `data.replaceWait.waitedMs` | Time spent in those replacements, in milliseconds. |
| `data.replaceWait.files[].path` | The file that was being replaced. |
| `data.replaceWait.files[].waitedMs` | How long its replacement took, in milliseconds. |
| `data.replaceWait.files[].replaced` | False when the replacement was given up or refused. |
| `data.replaceWait.files[].reason` | What it waited for. |
| `data.replaceWait.files[].holders[].pid` | Process id of a program holding the file. |
| `data.replaceWait.files[].holders[].name` | Name of that program. |
| `data.replaceWait.files[].holders[].service` | Its Windows service name, when it is a service. |
| `items[].kind` | What happened to the entry, such as failed, skipped, kept, locked or differed. |
| `items[].path` | The file or folder the entry is about. |
| `items[].newPath` | The new name, when a conflict rule renamed the destination. |
| `items[].policy` | The conflict rule that was applied. |
| `items[].reason` | Why the entry has this kind. |
| `items[].reasonCode` | Closed reason token for why the entry has this kind. |
| `items[].holders[].pid` | Process id of a program holding the file. |
| `items[].holders[].name` | Name of that program. |
| `items[].holders[].service` | Its Windows service name, when it is a service. |
| `items[].retries` | Retries made on this file. |

### Answer of `filedo list`

| Member | Meaning |
| --- | --- |
| `numbers.queries` | Queries in the manifest, when --queries-from is used. |
| `numbers.queriesOk` | Queries that finished without error or unreadable entries. |
| `numbers.queriesFailed` | Queries that failed or ended incomplete. |
| `numbers.matchedFiles` | Files that pass the filters. |
| `numbers.matchedBytes` | Their total size in bytes. |
| `numbers.shownFiles` | Entries listed in the answer, after --limit. |
| `numbers.scannedFiles` | Files looked at. |
| `numbers.scannedFolders` | Folders looked at. |
| `numbers.unreadableEntries` | Files and folders that could not be read. |
| `numbers.skippedLinks` | Links seen and not entered; absent when the answer cannot say. |
| `data.root` | The folder that was listed, when one was asked. |
| `data.roots[].path` | One asked folder, when several were asked. |
| `data.roots[].status` | Whether that folder was listed or unreadable. |
| `data.roots[].reason` | Why that folder was unreadable. |
| `data.roots[].reasonCode` | Closed reason token for why that folder was unreadable. |
| `data.roots[].matchedFiles` | Matching files under that folder. |
| `data.roots[].matchedBytes` | Their total size in bytes. |
| `data.roots[].answeredBy` | index or walk, for that folder. |
| `data.roots[].index.asOf` | How current the index answer for that folder is. |
| `data.roots[].index.filledAt` | When that index was built. |
| `data.answeredBy` | index or walk: where the listing came from. |
| `data.index.asOf` | How current the index answer is. |
| `data.index.filledAt` | When the index was built. |
| `data.type` | What was listed: file, or files and folders. |
| `data.sort` | The sort key: name, size or mtime. |
| `data.descending` | True when the order is descending. |
| `data.limit` | The --limit in force, 0 for none. |
| `data.truncated` | True when more entries matched than are listed. |
| `data.incomplete` | True when something could not be read. |
| `data.rootUnreadable` | True when an asked root folder itself could not be read. |
| `data.unreadable[].path` | A file or folder that could not be read. |
| `data.unreadable[].reason` | Why it could not be read. |
| `data.unreadable[].reasonCode` | Closed reason token for why it could not be read. |
| `data.files[].root` | The asked folder it was found in, when several were asked. |
| `data.files[].path` | Path relative to that folder. |
| `data.files[].name` | File or folder name, when the entry carries it. |
| `data.files[].isDir` | True for a folder. |
| `data.files[].sizeBytes` | Size in bytes. |
| `data.files[].modTime` | Last change time. |
| `data.files[].link` | junction, symlink or other, for a link. |
| `data.files[].target` | Where the link leads, when it says so. |
| `data.entries[].root` | As files[].root, when folders are listed too. |
| `data.entries[].path` | Path relative to the asked folder. |
| `data.entries[].name` | File or folder name, when the entry carries it. |
| `data.entries[].isDir` | True for a folder. |
| `data.entries[].sizeBytes` | Size in bytes. |
| `data.entries[].modTime` | Last change time. |
| `data.entries[].link` | junction, symlink or other, for a link. |
| `data.entries[].target` | Where the link leads, when it says so. |
| `data.manifest` | The manifest path (or -) when --queries-from is used. |
| `data.queries[].queryIndex` | 1-based position of the query in the manifest. |
| `data.queries[].id` | Caller-supplied query label, when given. |
| `data.queries[].status` | Outcome of this query: listed, incomplete, missing, not-a-folder, unreadable or refused. |
| `data.queries[].exitCode` | Exit code for this query alone (0 when listed cleanly). |
| `data.queries[].reason` | Why this query failed or ended incomplete. |
| `data.queries[].reasonCode` | Closed reason token for why this query failed or ended incomplete. |
| `data.queries[].matchedFiles` | Files that pass this query's filters. |
| `data.queries[].matchedBytes` | Their total size in bytes for this query. |
| `data.queries[].shownFiles` | Entries listed in this query's answer, after --limit. |
| `data.queries[].scannedFiles` | Files looked at for this query. |
| `data.queries[].scannedFolders` | Folders looked at for this query. |
| `data.queries[].unreadableEntries` | Files and folders that could not be read for this query. |
| `data.queries[].skippedLinks` | Links seen and not entered for this query; absent when the answer cannot say. |
| `data.queries[].hashedFiles` | Files hashed for this query, when --hash is used. |
| `data.queries[].hashedBytes` | Bytes hashed for this query, when --hash is used. |

Each element of `data.queries[]` also carries the `data` members above that describe one part.

### Answer of `filedo read-text`

| Member | Meaning |
| --- | --- |
| `numbers.sizeBytes` | Size of the file in bytes. |
| `numbers.totalLines` | Lines in the file, or in the window that was read. |
| `numbers.selectedLines` | Lines in the answer. |
| `numbers.filteredLines` | Lines the line filters dropped. |
| `numbers.linesTruncated` | Lines cut by --max-line-chars. |
| `numbers.startLine` | First selected line. |
| `numbers.endLine` | Last selected line. |
| `numbers.outputBytes` | Bytes of text the answer carries. |
| `numbers.crlfCount` | CRLF line ends. |
| `numbers.lfCount` | LF line ends. |
| `numbers.crCount` | CR line ends. |
| `numbers.parts` | Parts asked, when there is more than one. |
| `numbers.partsRead` | Parts read. |
| `numbers.partsFailed` | Parts not read. |
| `numbers.partsMissing` | Files not there, with --if-exists. |
| `data.path` | The file. |
| `data.exists` | False for a file that is not there, with --if-exists. |
| `data.status` | missing, for such a file. |
| `data.modTime` | Last change time, with --include-stat. |
| `data.kind` | file, with --include-stat. |
| `data.sizeBytes` | Its size in bytes. |
| `data.version` | Content version token (sha256:<64-hex>, or missing with --if-exists); omitted for partial byte windows. |
| `data.encoding.name` | The encoding used to read it. |
| `data.encoding.bom` | True when the file starts with a byte order mark. |
| `data.encodingDetected` | How that encoding was chosen. |
| `data.outputEncoding` | Encoding of the text in the answer. |
| `data.lineEndings` | The kind of line ends of the file. |
| `data.mixed` | True when more than one kind of line end is present. |
| `data.trailingNewline` | True when the file ends with a line end. |
| `data.totalLines` | Lines in the file, or in the window that was read. |
| `data.startLine` | First selected line. |
| `data.endLine` | Last selected line. |
| `data.selectedLines` | Lines in the answer. |
| `data.filteredLines` | Lines the line filters dropped. |
| `data.linesTruncated` | Lines cut by --max-line-chars. |
| `data.truncated` | True when the byte limit cut the selection. |
| `data.hasBroken` | True when the text has damaged or unusual characters. |
| `data.text` | The selected text in one string. |
| `data.lines` | The selected lines, one string each. |
| `data.base64` | The bytes read, with --base64. |
| `data.offset` | Byte offset where the window starts. |
| `data.nextOffset` | Byte offset where the next window would start. |
| `data.endOfFile` | True when the window reaches the end of the file. |
| `data.broken.invalidUtf8Count` | Bytes that are not valid UTF-8. |
| `data.broken.invalidUtf8Lines` | Lines where they are. |
| `data.broken.replacementCount` | Replacement characters. |
| `data.broken.replacementLines` | Lines where they are. |
| `data.broken.strayBomCount` | Byte order marks inside the text. |
| `data.broken.strayBomLines` | Lines where they are. |
| `data.broken.controlCharCount` | Control characters. |
| `data.broken.controlCharLines` | Lines where they are. |
| `data.broken.loneSurrogateCount` | Unpaired UTF-16 surrogates. |
| `data.broken.loneSurrogateLines` | Lines where they are. |
| `data.broken.oddUtf16Bytes` | True when a UTF-16 file has an odd number of bytes. |
| `data.broken.c1Count` | C1 control characters. |
| `data.broken.c1Lines` | Lines where they are. |
| `data.broken.nulCount` | NUL bytes of a file refused as binary. |
| `data.broken.nulLines` | Lines where they are. |
| `data.parts[].error` | Why a part was not read. |
| `data.parts[].exitCode` | The exit code of that failure. |
| `data.parts[].reason` | Its reason token. |
| `data.parts[].requestedFrom` | First line asked, for a part that was not read. |
| `data.parts[].requestedTo` | Last line asked, for a part that was not read. |

Each element of `data.parts[]` also carries the `data` members above that describe one part.

### Answer of `filedo move`

| Member | Meaning |
| --- | --- |
| `numbers.movedFiles` | Files moved. |
| `numbers.movedBytes` | Their size in bytes. |
| `numbers.movedFolders` | Folders moved. |
| `numbers.replacedFiles` | Destination files that were replaced. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.plannedFiles` | In a preview: files the run would move. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Bytes that would have to be copied between volumes. |
| `numbers.plannedReplaceFiles` | Destination files that would be replaced. |
| `numbers.alreadyThereFiles` | Files already at the destination. |
| `numbers.conflicts` | Files whose destination name is taken. |
| `numbers.skippedFiles` | Files left out. |
| `numbers.unreadableFiles` | Files that could not be read. |
| `numbers.copiedFiles` | Zero in a preview. |
| `numbers.copiedBytes` | Zero in a preview. |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.verb` | The command that was previewed. |
| `data.source` | The source path. |
| `data.destination` | The destination path. |
| `data.replace` | True when existing destination files may be replaced. |
| `data.keepEmptyDirs` | True when empty folders are carried over. |
| `data.conflictPolicy` | The --on-conflict rule in force. |
| `data.conflicts` | Destination names already taken. |
| `data.planPath` | The plan file written by --plan-out. |
| `data.artifactsRemaining` | True when a part of the source was left behind. |
| `data.preview[].source` | In a dry run: the source file or folder. |
| `data.preview[].destination` | In a dry run: the final path it would land at. |
| `data.preview[].action` | In a dry run: what would happen (move, replace, rename, keep, skip, conflict). |
| `data.preview[].policy` | In a dry run: the conflict rule applied to this entry. |
| `data.previewTotal` | In a dry run: entries in the full preview. |
| `data.previewTruncated` | In a dry run: true when preview lists only the first entries. |

### Answer of `filedo mkdir`

| Member | Meaning |
| --- | --- |
| `numbers.targets` | Folders asked for. |
| `numbers.plannedFolders` | In a preview or a plan: folders to be created. |
| `numbers.createdFolders` | Folders created. |
| `numbers.existingFolders` | Folders that were already there. |
| `numbers.staleSkipped` | Plan entries skipped because the disk has changed. |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.targets` | The full paths asked for. |
| `data.planned` | Folders that would be created. |
| `data.created` | Folders created. |
| `data.existing` | Folders that were already there. |
| `data.summary` | The result in words. |
| `data.operation` | The operation of the applied plan. |
| `data.planPath` | The plan file. |
| `data.skippedItems[].Path` | A skipped plan entry. |
| `data.skippedItems[].Destination` | Its destination, when it has one. |
| `data.skippedItems[].Policy` | The conflict rule applied. |
| `data.skippedItems[].Reason` | Why it was skipped. |

### Answer of `filedo undo`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | Number of the run taken back. |
| `numbers.restoredCount` | Items restored. |
| `numbers.conflictCount` | Items not restored because something else is in their place. |
| `numbers.lostCount` | Items that can no longer be restored. |
| `numbers.failedCount` | Items that failed to restore. |
| `numbers.runCount` | In the list: runs listed. |
| `numbers.totalHeldBytes` | In the list: bytes held for undo. |
| `numbers.plannedFiles` | In a preview: files that would be restored. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.conflicts` | In a preview: items with a conflict. |
| `data.runId` | Number of the run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.alreadyUndone` | True when the run had been undone before. |
| `data.operation` | In a preview: the command of the run. |
| `data.undoFeasible` | In a preview: false, taking back an undo is not offered. |
| `data.undoStorage` | In a preview: none. |
| `data.affectedPaths` | In a preview: distinct filesystem paths the undo would touch. |
| `data.conflicts` | Paths left alone because something else is there. |
| `data.lost` | Paths that can no longer be restored. |
| `data.runs[].runId` | Number of the run. |
| `data.runs[].createdAt` | When it ran. |
| `data.runs[].operation` | The command that ran. |
| `data.runs[].summary` | What it did. |
| `data.runs[].status` | State of the run. |
| `data.runs[].availability` | Whether it can still be undone. |
| `data.runs[].undoable` | True when it was recorded as undoable. |
| `data.runs[].storage` | Where its undo is kept. |
| `data.runs[].files` | Files in the run. |
| `data.runs[].bytes` | Their size in bytes. |
| `data.runs[].heldBytes` | Bytes held for undo. |
| `data.runs[].availableItems` | Items that can still be restored. |
| `data.runs[].lostItems` | Items that cannot. |

### Answer of `filedo link`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.kind` | What was made, such as a junction, symbolic link or hard link. |
| `data.link` | Path of the link. |
| `data.target` | Where it leads. |
| `data.summary` | The result in words. |

### Answer of `filedo offload`

| Member | Meaning |
| --- | --- |
| `numbers.copiedFiles` | Files copied. |
| `numbers.conflictFiles` | Files whose destination differs. |
| `numbers.failedFiles` | Files that failed. |
| `numbers.skippedFiles` | Files left out. |
| `numbers.verifiedFiles` | Files whose copy was verified. |
| `numbers.bytesCopied` | Bytes copied. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.bytesFreed` | The same value as freedBytes. |
| `numbers.runId` | Number of the undo run. |
| `numbers.alreadyMatchingFiles` | Files already identical at the destination. |
| `numbers.deletedSourceFiles` | Source files removed. |
| `numbers.keptSourceFiles` | Source files kept. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.plannedFiles` | In a preview: source files found. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedCopyFiles` | Files that would be copied. |
| `numbers.plannedCopyBytes` | Their size in bytes. |
| `numbers.plannedAlreadyMatchingFiles` | Files already identical at the destination. |
| `numbers.plannedConflictFiles` | Files with a different destination file. |
| `numbers.plannedSkippedFiles` | Files that would be left out. |
| `numbers.plannedFreeBytes` | Bytes that would be freed. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.copiedFiles` | Files copied. |
| `data.conflictFiles` | Files whose destination differs. |
| `data.failedFiles` | Files that failed. |
| `data.skippedFiles` | Files left out. |
| `data.verifiedFiles` | Files whose copy was verified. |
| `data.bytesCopied` | Bytes copied. |
| `data.freedBytes` | Bytes freed. |
| `data.bytesFreed` | The same value as freedBytes. |
| `data.steps[].step` | Name of the stage. |
| `data.steps[].status` | How the stage ended. |
| `data.steps[].elapsedMs` | Time the stage took, in milliseconds. |
| `data.steps[].message` | Details of the stage. |
| `data.source` | The source folder. |
| `data.destination` | The destination folder. |
| `data.strategy` | The offload strategy. |
| `data.pruneMode` | batch or per-file removal of the source. |
| `data.deleteMode` | recycle-bin or permanent. |
| `data.alreadyMatchingFiles` | Files already identical at the destination. |
| `data.deletedSourceFiles` | Source files removed. |
| `data.keptSourceFiles` | Source files kept. |
| `data.resumed` | True when an earlier run was continued. |
| `data.resumedFiles` | Files that run had finished. |
| `data.removedEmptyDirs` | Empty source folders removed. |

### Answer of `filedo mirror`

| Member | Meaning |
| --- | --- |
| `numbers.copiedFiles` | Files copied. |
| `numbers.conflictFiles` | Files whose destination differs. |
| `numbers.failedFiles` | Files that failed. |
| `numbers.skippedFiles` | Files left out. |
| `numbers.verifiedFiles` | Files whose copy was verified. |
| `numbers.bytesCopied` | Bytes copied. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.bytesFreed` | The same value as freedBytes. |
| `numbers.runId` | Number of the undo run. |
| `numbers.updatedFiles` | Destination files updated. |
| `numbers.unchangedFiles` | Files already identical. |
| `numbers.prunedFiles` | Destination files removed because the source lacks them. |
| `numbers.prunedDirs` | Destination folders removed. |
| `numbers.displacedBytes` | Size of the replaced destination files. |
| `numbers.plannedCopiedFiles` | In a preview: files that would be copied. |
| `numbers.plannedUpdatedFiles` | Files that would be updated. |
| `numbers.plannedUnchangedFiles` | Files already identical. |
| `numbers.plannedPrunedFiles` | Files that would be removed. |
| `numbers.plannedPrunedDirs` | Folders that would be removed. |
| `numbers.plannedPrunedBytes` | Size of the files that would be removed. |
| `numbers.plannedCopyBytes` | Bytes that would be copied. |
| `numbers.plannedFreeBytes` | Bytes that would be freed. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.copiedFiles` | Files copied. |
| `data.conflictFiles` | Files whose destination differs. |
| `data.failedFiles` | Files that failed. |
| `data.skippedFiles` | Files left out. |
| `data.verifiedFiles` | Files whose copy was verified. |
| `data.bytesCopied` | Bytes copied. |
| `data.freedBytes` | Bytes freed. |
| `data.bytesFreed` | The same value as freedBytes. |
| `data.steps[].step` | Name of the stage. |
| `data.steps[].status` | How the stage ended. |
| `data.steps[].elapsedMs` | Time the stage took, in milliseconds. |
| `data.steps[].message` | Details of the stage. |
| `data.source` | The source folder. |
| `data.destination` | The destination folder. |
| `data.strategy` | The mirror strategy. |
| `data.prune` | True when extra destination files are removed. |
| `data.verify` | True when written files are verified. |
| `data.byHash` | True when files are compared by content. |
| `data.deleteMode` | recycle-bin or permanent. |
| `data.updatedFiles` | Destination files updated. |
| `data.unchangedFiles` | Files already identical. |
| `data.prunedFiles` | Destination files removed. |
| `data.prunedDirs` | Destination folders removed. |
| `data.displacedBytes` | Size of the replaced destination files. |
| `data.emptySourceBlocked` | True when an empty source was refused. |
| `data.pruneSkipped` | True when removal was left out. |
| `data.pruneSkippedReason` | Why it was left out. |

### Answer of `filedo select`

| Member | Meaning |
| --- | --- |
| `numbers.scannedFiles` | Files looked at. |
| `numbers.scannedFolders` | Folders looked at. |
| `numbers.matchedFiles` | Files that pass the filters. |
| `numbers.matchedBytes` | Their size in bytes. |
| `numbers.selectedFiles` | Files selected for the action. |
| `numbers.selectedBytes` | Their size in bytes. |
| `numbers.unreadableEntries` | Files and folders that could not be read. |
| `numbers.skippedLinks` | Links seen and not entered. |
| `numbers.plannedFiles` | In a preview: files the action would touch. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedFreeBytes` | Bytes that would be freed. |
| `numbers.plannedReplaceFiles` | Destination files that would be replaced. |
| `numbers.plannedTransferBytes` | Bytes that would be copied. |
| `numbers.conflicts` | Destination names already taken. |
| `numbers.deletedFiles` | Files deleted. |
| `numbers.deletedBytes` | Their size in bytes. |
| `numbers.copiedFiles` | Files copied. |
| `numbers.copiedBytes` | Their size in bytes. |
| `numbers.movedFiles` | Files moved. |
| `numbers.movedBytes` | Their size in bytes. |
| `numbers.replacedFiles` | Destination files replaced. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.failedFiles` | Files that failed. |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.root` | The folder that was searched. |
| `data.action` | The action asked with --then. |
| `data.strict` | True when an unreadable entry stops the run. |
| `data.truncated` | True when the search was cut short. |
| `data.incomplete` | True when something could not be read. |
| `data.unreadable` | The files and folders that could not be read. |
| `data.destination` | The destination of a copy or move. |
| `data.conflictPolicy` | The --on-conflict rule in force. |
| `data.preview[].path` | A file the action would touch. |
| `data.preview[].relativePath` | Its path below the searched folder. |
| `data.preview[].destination` | Where it would go. |
| `data.preview[].sizeBytes` | Its size in bytes. |
| `data.preview[].modTime` | Its last change time. |
| `data.preview[].action` | What would be done with it. |
| `data.preview[].policy` | The conflict rule applied to it. |
| `data.previewTotal` | Entries in the full preview. |
| `data.previewTruncated` | True when the answer lists only a part of it. |
| `data.outputPath` | The file the listing was written to. |
| `data.filesTotal` | Files in the full listing. |
| `data.filesTruncated` | True when the answer lists only a part of them. |
| `data.artifactsRemaining` | True when some selected files were left behind. |

### Answer of `filedo apply`

| Member | Meaning |
| --- | --- |
| `numbers.plannedFiles` | Plan files still valid, in a preview. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedFreeBytes` | Bytes that would be freed. |
| `numbers.plannedTransferBytes` | Bytes that would be copied. |
| `numbers.plannedItems` | Plan entries. |
| `numbers.plannedDirs` | Folders that would be made. |
| `numbers.plannedFolders` | Folders that would be made or moved. |
| `numbers.plannedCopyFiles` | Files that would be copied. |
| `numbers.plannedReplaceFiles` | Destination files that would be replaced. |
| `numbers.plannedDeleteFiles` | Files that would be deleted. |
| `numbers.alreadyThereFiles` | Files already at the destination. |
| `numbers.conflicts` | Destination names already taken. |
| `numbers.unreadableFiles` | Files that could not be read. |
| `numbers.copiedFiles` | Files copied. |
| `numbers.copiedBytes` | Their size in bytes. |
| `numbers.replacedFiles` | Destination files replaced. |
| `numbers.movedFolders` | Folders moved. |
| `numbers.movedFiles` | Files moved. |
| `numbers.movedBytes` | Their size in bytes. |
| `numbers.deletedFiles` | Files deleted. |
| `numbers.deletedBytes` | Their size in bytes. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.createdFolders` | Folders created. |
| `numbers.existingFolders` | Folders that were already there. |
| `numbers.staleSkipped` | Entries skipped because the disk has changed since the plan. |
| `numbers.skippedFiles` | Entries left out. |
| `numbers.decisionKeptFiles` | Entries left alone by their own keep or skip decision. |
| `numbers.failedFiles` | Entries that failed. |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.operation` | The operation of the plan, such as copy, move, delete, mkdir or restore. |
| `data.planPath` | The plan file. |
| `data.verb` | The command that made the plan. |
| `data.source` | The source path. |
| `data.destination` | The destination path. |
| `data.replace` | True when existing destination files may be replaced. |
| `data.keepEmptyDirs` | True when empty folders are carried over. |
| `data.conflictPolicy` | The --on-conflict rule in force. |
| `data.created` | Folders created. |
| `data.existing` | Folders that were already there. |
| `data.actedItems[].Action` | What was done with the entry. |
| `data.actedItems[].Path` | The file or folder. |
| `data.actedItems[].Destination` | Where it went. |
| `data.actedItems[].OriginalDestination` | The planned destination, when a conflict rule changed it. |
| `data.actedItems[].Policy` | The conflict rule applied. |
| `data.actedItems[].Size` | Size in bytes. |
| `data.skippedItems[].Path` | A skipped entry. |
| `data.skippedItems[].Destination` | Its destination. |
| `data.skippedItems[].Policy` | The conflict rule applied. |
| `data.skippedItems[].Reason` | Why it was skipped. |

### Answer of `filedo from`

| Member | Meaning |
| --- | --- |
| `numbers.totalCommands` | Commands in the run. |
| `numbers.successfulCommands` | Commands that passed. |
| `numbers.failedCommands` | Commands that failed. |
| `numbers.skippedCommands` | Commands not run. |
| `numbers.stoppedCommands` | Commands stopped. |
| `numbers.resumedSteps` | Steps an earlier run had finished. |
| `numbers.atomicRevertedItems` | Items taken back by an --atomic rollback. |
| `numbers.runId` | Number of the undo run. |
| `data.steps[].step` | Number of the step. |
| `data.steps[].command` | The command of the step. |
| `data.steps[].verb` | Its command word. |
| `data.steps[].status` | How the step ended. |
| `data.steps[].verdict` | Verdict word of the step. |
| `data.steps[].exitCode` | Exit code of the step. |
| `data.steps[].reason` | Reason token. |
| `data.steps[].message` | Details. |
| `data.steps[].elapsedMs` | Time the step took, in milliseconds. |
| `data.steps[].numbers` | The numbers of the step's own command. |
| `data.steps[].artifacts` | The files and folders the step's command named. |
| `data.steps[].undo.available` | True when the step can be undone. |
| `data.steps[].undo.storage` | Where its undo is kept. |
| `data.steps[].undo.runId` | Number of its undo run. |
| `data.steps[].undo.command` | The command that undoes it. |
| `data.steps[].next.retryable` | True when running again can help. |
| `data.steps[].next.resumable` | True when the step can be continued. |
| `data.steps[].next.allowOption` | The option that would let it run. |
| `data.steps[].next.suggestedCommand` | A command to try. |
| `data.steps[].next.suggestedMode` | A mode to try. |
| `data.steps[].next.hint` | Advice in words. |
| `data.steps[].items` | Entries the step reported, in the shape of items[]. |
| `data.steps[].moreItems` | Entries not listed. |
| `data.steps[].data` | The data of the step's own command. |
| `data.totalSteps` | Steps in the run. |
| `data.truncated` | True when only a part of the steps is listed. |
| `data.moreSteps` | Steps not listed. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.stoppedOnError` | True when an error stopped the run. |
| `data.failedStep` | Number of that step. |
| `data.atomic.enabled` | True for an --atomic run. |
| `data.atomic.dryRun` | True when it was a preview. |
| `data.atomic.preflightFailed` | True when the check before the run refused it. |
| `data.atomic.rolledBack` | True when the changes were taken back. |
| `data.atomic.rollbackClean` | True when nothing was left behind. |
| `data.atomic.revertedItems` | Items taken back. |
| `data.atomic.unrevertedCount` | Items that could not be taken back. |
| `data.atomic.unreverted[].path` | Such an item. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when a rollback left something behind. |
| `data.runId` | Number of the undo run of the whole run. |
| `data.childUndoRunIds` | The undo runs of the steps. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo is kept. |
| `data.partialUndo` | True when some step cannot be undone. |
| `data.batchFile` | The list of commands. |
| `data.resumed` | True when an earlier run was continued. |

The member names below `data.steps[].numbers` come from the run itself.

The member names below `data.steps[].artifacts` come from the run itself.

The member names below `data.steps[].data` come from the run itself.

The member names below `data.steps[].items` come from the run itself.

### Answer of `filedo chain`

| Member | Meaning |
| --- | --- |
| `numbers.totalSteps` | Steps in the chain. |
| `numbers.succeededSteps` | Steps that passed. |
| `numbers.failedSteps` | Steps that failed. |
| `numbers.skippedSteps` | Steps not run. |
| `numbers.stoppedSteps` | Steps stopped. |
| `numbers.atomicRevertedItems` | Items taken back by an --atomic rollback. |
| `numbers.runId` | Number of the undo run. |
| `data.steps[].step` | Number of the step. |
| `data.steps[].command` | The command of the step. |
| `data.steps[].verb` | Its command word. |
| `data.steps[].status` | How the step ended. |
| `data.steps[].verdict` | Verdict word of the step. |
| `data.steps[].exitCode` | Exit code of the step. |
| `data.steps[].reason` | Reason token. |
| `data.steps[].message` | Details. |
| `data.steps[].elapsedMs` | Time the step took, in milliseconds. |
| `data.steps[].numbers` | The numbers of the step's own command. |
| `data.steps[].artifacts` | The files and folders the step's command named. |
| `data.steps[].undo.available` | True when the step can be undone. |
| `data.steps[].undo.storage` | Where its undo is kept. |
| `data.steps[].undo.runId` | Number of its undo run. |
| `data.steps[].undo.command` | The command that undoes it. |
| `data.steps[].next.retryable` | True when running again can help. |
| `data.steps[].next.resumable` | True when the step can be continued. |
| `data.steps[].next.allowOption` | The option that would let it run. |
| `data.steps[].next.suggestedCommand` | A command to try. |
| `data.steps[].next.suggestedMode` | A mode to try. |
| `data.steps[].next.hint` | Advice in words. |
| `data.steps[].items` | Entries the step reported, in the shape of items[]. |
| `data.steps[].moreItems` | Entries not listed. |
| `data.steps[].data` | The data of the step's own command. |
| `data.totalSteps` | Steps in the run. |
| `data.truncated` | True when only a part of the steps is listed. |
| `data.moreSteps` | Steps not listed. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.stoppedOnError` | True when an error stopped the run. |
| `data.failedStep` | Number of that step. |
| `data.atomic.enabled` | True for an --atomic run. |
| `data.atomic.dryRun` | True when it was a preview. |
| `data.atomic.preflightFailed` | True when the check before the run refused it. |
| `data.atomic.rolledBack` | True when the changes were taken back. |
| `data.atomic.rollbackClean` | True when nothing was left behind. |
| `data.atomic.revertedItems` | Items taken back. |
| `data.atomic.unrevertedCount` | Items that could not be taken back. |
| `data.atomic.unreverted[].path` | Such an item. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when a rollback left something behind. |
| `data.runId` | Number of the undo run of the whole run. |
| `data.childUndoRunIds` | The undo runs of the steps. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo is kept. |
| `data.partialUndo` | True when some step cannot be undone. |
| `data.steps[].name` | Name given with --as. |
| `data.steps[].gates` | The conditions set on the step. |
| `data.inputMode` | How the steps were given. |
| `data.stopOnError` | True when a failed step stops the chain. |
| `data.chainFile` | The chain file. |
| `data.itemsFile` | The --items-from file. |
| `data.notUndoable` | What in the run cannot be undone. |
| `data.outputs` | Named results of the steps, by step name. |
| `data.undoRuns[].step` | Number of the step. |
| `data.undoRuns[].name` | Its name. |
| `data.undoRuns[].command` | Its command. |
| `data.undoRuns[].runId` | Its undo run. |
| `data.undoRuns[].storage` | Where that undo is kept. |
| `data.stoppedOnGate` | True when a condition stopped the chain. |
| `data.gateFailedStep` | Number of that step. |
| `data.dataTruncated` | True when step data was cut to the size limit. |
| `data.dataLimitBytes` | That limit in bytes. |

The member names below `data.steps[].numbers` come from the run itself.

The member names below `data.steps[].artifacts` come from the run itself.

The member names below `data.steps[].data` come from the run itself.

The member names below `data.steps[].items` come from the run itself.

The member names below `data.outputs` come from the run itself.

### Answer of `filedo wipe`

| Member | Meaning |
| --- | --- |
| `numbers.targets` | Targets of an --items-from run. |
| `numbers.wipedTargets` | Targets wiped. |
| `numbers.failedTargets` | Targets that failed or were refused. |
| `numbers.topLevelEntries` | Entries directly inside the folder. |
| `numbers.plannedFiles` | In a preview: files that would be wiped. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedFreeBytes` | Bytes that would be freed. |
| `numbers.wipedFiles` | Files wiped. |
| `numbers.wipedBytes` | Their size in bytes. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.totalEntries` | Folder entries to remove. |
| `numbers.deletedEntries` | Entries removed. |
| `numbers.failedEntries` | Entries that could not be removed. |
| `numbers.remainingEntries` | Entries left. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.target` | The file or folder. |
| `data.undoFeasible` | Always false: wiped data cannot be restored. |
| `data.undoStorage` | Always none. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.artifactsRemaining` | True when something was left behind. |

### Answer of `filedo prune`

| Member | Meaning |
| --- | --- |
| `numbers.scannedItems` | Items looked at. |
| `numbers.candidateCount` | Items the rules select for removal. |
| `numbers.keptCount` | Items kept. |
| `numbers.removedCount` | Items removed. |
| `numbers.skippedLocked` | Items left because a program holds them. |
| `numbers.skippedLinks` | Links seen and left alone. |
| `numbers.reclaimBytes` | Size of the selected items. |
| `numbers.removedBytes` | Size of the removed items. |
| `numbers.keptBytes` | Size of the kept items. |
| `numbers.failedCount` | Items that failed. |
| `numbers.keptProjects` | Project folders left alone. |
| `numbers.unreadableEntries` | Entries that could not be read. |
| `numbers.runId` | Number of the undo run. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.root` | The pruned folder. |
| `data.dryRun` | True for a preview that removed nothing. |
| `data.units` | What is judged as one item. |
| `data.sort` | How items were ordered: mtime or name. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | recycle-bin or none. |
| `data.budgetWarning` | True when protected or locked items exceed a size or file-count cap. |
| `data.candidates[].path` | An item selected for removal. |
| `data.candidates[].relativePath` | Its path below the folder. |
| `data.candidates[].isDir` | True for a folder. |
| `data.candidates[].sizeBytes` | Size in bytes. |
| `data.candidates[].fileCount` | Files in it. |
| `data.candidates[].effectiveTime` | The time the rules judged it by. |
| `data.candidates[].reason` | Why it is listed. |
| `data.kept` | Kept items, in the shape of candidates[]. |
| `data.skippedLocked` | Locked items, in the shape of candidates[]. |
| `data.candidatesTotal` | All selected items, also those not listed. |
| `data.keptTotal` | All kept items. |
| `data.projects` | Project folders left alone. |
| `data.unreadable` | Entries that could not be read. |
| `data.truncated` | True when a list was cut. |
| `data.summary` | The result in words. |

The member names below `data.kept` come from the run itself.

The member names below `data.skippedLocked` come from the run itself.

The member names below `data.projects` come from the run itself.

The member names below `data.unreadable` come from the run itself.

### Answer of `filedo fastcopy`

The same members as the answer of `filedo copy`.

### Answer of `filedo synccopy`

The same members as the answer of `filedo copy`.

### Answer of `filedo balanced`

The same members as the answer of `filedo copy`.

### Answer of `filedo maxcopy`

The same members as the answer of `filedo copy`.

### Answer of `filedo smartcopy`

The same members as the answer of `filedo copy`.

### Answer of `filedo safecopy`

The same members as the answer of `filedo copy`.

### Answer of `filedo copy`

| Member | Meaning |
| --- | --- |
| `numbers.items` | Sources given, when there is more than one. |
| `numbers.itemsCopied` | Sources copied. |
| `numbers.itemsFailed` | Sources that failed. |
| `numbers.runId` | Undo run number. |
| `numbers.copiedFiles` | Files copied. |
| `numbers.copiedBytes` | Bytes copied. |
| `numbers.replacedFiles` | Destination files replaced. |
| `numbers.renamedFiles` | Files written under a new name by the conflict rule. |
| `numbers.alreadyThereFiles` | Files already at the destination. |
| `numbers.keptFiles` | Destination files left as they were. |
| `numbers.uncheckedFiles` | Files taken as present without a content check. |
| `numbers.failedFiles` | Files that failed. |
| `numbers.damagedSkippedFiles` | Files skipped because they are on the damaged-file list. |
| `numbers.nameCollisions` | Names that differ only by letter case. |
| `numbers.notRegularFiles` | Links and other non-regular entries skipped. |
| `numbers.resumedFiles` | Files finished from an earlier partial copy. |
| `numbers.verifiedFiles` | Files whose copy was verified. |
| `numbers.verifyFailedFiles` | Files whose verification failed. |
| `numbers.excludedEntries` | Entries left out by --exclude-dir and --exclude-file. |
| `numbers.excludedDirs` | Folders left out. |
| `numbers.excludedFiles` | Files left out. |
| `numbers.folderDatesSet` | Folders whose dates were carried over. |
| `numbers.folderDatesFailed` | Folders whose dates could not be set. |
| `numbers.skippedOlderFiles` | Files skipped by the newer-wins rule. |
| `numbers.skippedTieFiles` | Files skipped because neither side is newer. |
| `numbers.skippedFiles` | Dry run: files that would be skipped. |
| `numbers.unreadableFiles` | Dry run: files that could not be read. |
| `numbers.conflicts` | Dry run: destinations that already exist. |
| `numbers.matchedFiles` | Files counted by a safety limit that refused the run. |
| `numbers.matchedBytes` | Their size in bytes. |
| `numbers.plannedFiles` | Dry run: files that would be written. |
| `numbers.plannedCopyFiles` | Dry run: files that would be created. |
| `numbers.plannedReplaceFiles` | Dry run: files that would be replaced. |
| `numbers.plannedRenameFiles` | Dry run: files that would get a new name. |
| `numbers.plannedDirs` | Dry run: folders that would be created. |
| `numbers.plannedBytes` | Dry run: bytes of the planned files. |
| `numbers.plannedTransferBytes` | Dry run: bytes that would be written. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.planPath` | Where --plan-out wrote the operation plan. |
| `data.runId` | Undo run number. |
| `data.undoable` | True when the run can be undone. |
| `data.storage` | Where undo data is held: in-place, recycle-bin or none. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: the run could be undone. |
| `data.undoStorage` | Dry run: where undo data would be held. |
| `data.undoReason` | Why it could not be undone. |
| `data.requiresConfirmation` | Dry run: the real run would ask for confirmation. |
| `data.artifactsRemaining` | True when unfinished or leftover files remain. |
| `data.conflictPolicy` | The conflict rule in force. |
| `data.destination` | The destination. |
| `data.resumed` | True when the run continued an earlier one. |
| `data.excludedByRule[].kind` | Exclude rule kind: folder or file. |
| `data.excludedByRule[].rule` | The rule as given. |
| `data.excludedByRule[].matched` | Entries it left out. |
| `data.verb` | The verb the plan is for. |
| `data.source` | The source. |
| `data.replace` | True when existing files would be replaced. |
| `data.keepEmptyDirs` | True when empty folders are copied. |
| `data.preview[].source` | In a dry run: the source file. |
| `data.preview[].destination` | In a dry run: the final path it would land at. |
| `data.preview[].action` | In a dry run: what would happen (copy, replace, rename, already-there, skip, conflict). |
| `data.preview[].policy` | In a dry run: the conflict rule applied to this entry. |
| `data.previewTotal` | In a dry run: entries in the full preview. |
| `data.previewTruncated` | In a dry run: true when preview lists only the first entries. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.sha256` | SHA-256 of the single file copied with --verified. |
| `data.algorithm` | The checksum algorithm (sha256), for a single file copied with --verified. |
| `data.sizeBytes` | Size in bytes of the single file copied with --verified. |

### Answer of `filedo delete`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | Undo run number. |
| `numbers.plannedItems` | Dry run: targets that would be deleted. |
| `numbers.plannedFiles` | Dry run: files that would be deleted. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.plannedFreeBytes` | Dry run: space that would be freed. |
| `numbers.deletedFiles` | Files deleted. |
| `numbers.deletedBytes` | Their size in bytes. |
| `numbers.freedBytes` | Space freed. |
| `numbers.deletedFolders` | Empty folders removed (--empty-only). |
| `numbers.keptFolders` | Folders kept because they are not empty (--empty-only). |
| `numbers.matchedFiles` | Files counted by a safety limit that refused the run. |
| `numbers.matchedBytes` | Their size in bytes. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.planPath` | Where --plan-out wrote the operation plan. |
| `data.runId` | Undo run number. |
| `data.undoable` | True when the run can be undone. |
| `data.storage` | Where undo data is held: in-place, recycle-bin or none. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: the run could be undone. |
| `data.undoStorage` | Dry run: where undo data would be held. |
| `data.undoReason` | Why it could not be undone. |
| `data.requiresConfirmation` | Dry run: the real run would ask for confirmation. |
| `data.artifactsRemaining` | True when some targets remain. |
| `data.emptyFolders` | Dry run with --empty-only: the folders that are empty. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |

### Answer of `filedo gateway status`

| Member | Meaning |
| --- | --- |
| `numbers.connectedAgents` | Agent servers connected to the gateway. |
| `numbers.activeOperations` | Calls in progress. |
| `numbers.activeSessions` | Sessions the gateway manages. |
| `numbers.privateMB` | Private memory of the gateway process in MiB. |
| `data.running` | True when the shared engine is running. |
| `data.enabled` | True when the settings allow the gateway to start. |
| `data.elevated` | True when the process runs with administrator rights. |
| `data.budgetMB` | Memory budget in MiB from the local settings. |
| `data.configError` | Why FileDO could not load the settings. |
| `data.pid` | Process ID of the running gateway. |
| `data.version` | Version of the running gateway. |
| `data.pipePath` | Named pipe used to reach the gateway. |
| `data.unifiedSessionHost` | True when the gateway also hosts managed sessions. |
| `data.uptimeMs` | Milliseconds since the gateway started. |
| `data.connectedAgents` | Agent servers connected to the gateway. |
| `data.activeOperations` | Calls in progress. |
| `data.idleSpares` | Standby workers ready to take a call. |
| `data.activeSessions` | Sessions the gateway manages. |
| `data.memory.workingSetMB` | Physical memory in use by the process in MiB. |
| `data.memory.privateMB` | Private memory of the process in MiB. |
| `data.memory.heapAllocMB` | Memory allocated to heap objects in MiB. |
| `data.memory.budgetMB` | Memory budget of the running gateway in MiB. |
| `data.memory.pressureLevel` | Memory use relative to the budget: normal, elevated or pressure. |
| `data.memory.trimCount` | Times the gateway ran its cache trimmers. |
| `data.memory.elevatedCount` | Memory samples at the elevated level. |
| `data.memory.pressureCount` | Memory samples at the pressure level. |
| `data.memory.totalEvicted` | Entries removed by the trimmers. |
| `data.memory.memoryLimitBytes` | Memory limit applied to the Go runtime in bytes. |
| `data.caches.workers.idle` | Workers standing by. |
| `data.caches.workers.max` | Maximum number of standby workers. |
| `data.caches.workers.warmStarts` | Calls that used a standby worker. |
| `data.caches.workers.coldStarts` | Calls that started a new worker. |
| `data.caches.sshPool.knownHosts` | Hosts tracked by the SSH connection pool. |
| `data.caches.sshPool.activeSessions` | Open SSH sessions. |
| `data.caches.sshPool.busySessions` | SSH sessions handling calls. |
| `data.caches.sshPool.idleSessions` | SSH sessions waiting for a call. |
| `data.caches.sshPool.inFlightCalls` | SSH calls in progress. |
| `data.caches.sshPool.dials` | SSH connection attempts. |
| `data.caches.sshPool.reuses` | Times a call reused an SSH connection. |
| `data.caches.sshPool.totalCalls` | Calls through the SSH pool. |
| `data.caches.sshPool.reconnects` | Times the pool reconnected to a host. |
| `data.caches.sshPool.idleTimeouts` | Sessions closed after the idle timeout. |
| `data.caches.sshPool.idleTrims` | Idle sessions closed to free memory. |
| `data.caches.sshPool.closed` | True when the SSH pool has closed. |
| `data.config.enabled` | True when the running configuration enables the gateway. |
| `data.config.memoryBudgetMB` | Configured memory budget in MiB. |
| `data.config.maxCacheEntries` | Maximum number of shared cache entries. |
| `data.config.maxIdleSpares` | Maximum number of workers to keep on standby. |
| `data.config.maxConcurrentCalls` | Maximum number of calls at once. |
| `data.config.idleShutdownSeconds` | Seconds of inactivity before shutdown. Zero disables automatic shutdown. |

### Answer of `filedo gateway stop`

| Member | Meaning |
| --- | --- |
| `numbers.activeSessions` | Managed sessions at the time of the stop request. |
| `data.running` | False after a successful stop, even if sessions keep the process alive. |
| `data.stopped` | True when this request stopped the gateway. False when it was already stopped. |
| `data.pid` | Process ID of the gateway that received the request. |
| `data.processExited` | True when FileDO confirmed that the process ended. |
| `data.activeSessions` | Managed sessions at the time of the stop request. |
| `data.connectedAgents` | Connected agent servers that now work independently. |
| `data.forced` | True when the caller supplied --force to end managed sessions. |

### Answer of `filedo gateway enable`

| Member | Meaning |
| --- | --- |
| `data.enabled` | True after gateway enable, false after gateway disable. |
| `data.previous` | Value of gateway.enabled before this command ran. |
| `data.changed` | True when cli-settings.json was updated; false when it already matched. |
| `data.settingsPath` | Path to the cli-settings.json file that was read or updated. |
| `data.note` | Explains that MCP servers already open pick up the change after a reconnect. |

### Answer of `filedo gateway disable`

The same members as the answer of `filedo gateway enable`.

### Answer of `filedo hash`

| Member | Meaning |
| --- | --- |
| `numbers.hashedFiles` | Files hashed. |
| `numbers.hashedBytes` | Bytes hashed. |
| `numbers.matchedFiles` | Files whose checksum matches. |
| `numbers.differedFiles` | Files whose checksum differs. |
| `numbers.missingFiles` | Files listed in the checksum file and absent (--check). |
| `numbers.newFiles` | Files present and not listed in the checksum file (--check). |
| `numbers.unreadableEntries` | Files and folders that could not be read. |
| `numbers.resumedFiles` | Files taken from an earlier, stopped run. |
| `numbers.plannedFiles` | Dry run: files that would be hashed. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.unreadableFiles` | Dry run: files that could not be read. |
| `numbers.onlineOnlyRead` | Online-only files that were read, and so downloaded. |
| `numbers.onlineOnlyFiles` | Online-only files left unopened by --skip-online-only; the run is incomplete. |
| `data.target` | The file or folder asked about. |
| `data.algorithm` | The checksum algorithm. |
| `data.expected` | The checksum given with --expect. |
| `data.actual` | The computed checksum, with --expect on one file. |
| `data.match` | True when it matches, with --expect on one file. |
| `data.sizeBytes` | Size in bytes, for one file. |
| `data.hash` | The checksum, for one file. |
| `data.files[].path` | A hashed file, relative to the target. |
| `data.files[].hash` | Its checksum. |
| `data.files[].sizeBytes` | Its size in bytes. |
| `data.files[].fullPath` | Its full path, in an --items-from answer. |
| `data.incomplete` | True when something could not be read. |
| `data.resumed` | True when the run continued an earlier one. |
| `data.manifest` | The checksum file written or checked. |
| `data.matched` | Files that match (--check). |
| `data.differed[].path` | A file that differs (--check). |
| `data.differed[].expected` | The checksum listed for it. |
| `data.differed[].actual` | The checksum it has. |
| `data.missing` | Files listed and absent (--check). |
| `data.new` | Files present and not listed (--check). |
| `data.unreadable[].path` | A file or folder that could not be read. |
| `data.unreadable[].reason` | Why it could not be read. |
| `data.dryRun` | True for a dry run. |
| `data.outputPath` | Dry run: the checksum file that would be written. |
| `data.algo` | Dry run: the checksum algorithm. |
| `data.undoFeasible` | Dry run: the run could be undone. |
| `data.undoStorage` | Dry run: where undo data would be held. |
| `data.onlineOnly[].path` | A file left unopened by --skip-online-only. |
| `data.onlineOnly[].reason` | Always online-only. |

### Answer of `filedo write-text`

| Member | Meaning |
| --- | --- |
| `numbers.bytesWritten` | Bytes written. |
| `numbers.files` | Files written, with --writes-from. |
| `numbers.skippedFiles` | Files left alone by --if-changed. |
| `numbers.createdFolders` | Folders made by --create-parents or a dir row. |
| `numbers.lines` | Lines of the written text; absent with --base64. |
| `data.path` | The file written to. |
| `data.bytesWritten` | Bytes written. |
| `data.encoding` | Encoding of the written bytes; bytes with --base64. |
| `data.bom` | True when a byte order mark is used. |
| `data.source` | Where the text came from: text or stdin. |
| `data.created` | True when the file was not there before. |
| `data.replaced` | True when an existing file was overwritten. |
| `data.appended` | True when the text was added to an existing file. |
| `data.sizeBytes` | Size of the file afterwards. |
| `data.version` | Content version token after the write (sha256:<64-hex>). |
| `data.expectedVersion` | Expected version token supplied on a refused stale write. |
| `data.actualVersion` | Actual version token found on disk on a refused stale write (sha256:<64-hex> or missing). |
| `data.actualSizeBytes` | Actual file size in bytes found on disk on a refused stale write. |
| `data.actualModTime` | Actual modification time (RFC3339Nano) found on disk on a refused stale write. |
| `data.changeKind` | What changed on disk on a refused stale write: modified, deleted or created. |
| `data.lineEndings` | The kind of line ends of the written text. |
| `data.trailingNewline` | True when the written text ends with a line end. |
| `data.lines` | Lines of the written text. |
| `data.sparse` | With --set-length: true when the file is sparse. |
| `data.sha256` | SHA-256 of the written bytes. |
| `data.files` | With --writes-from: the files written, and the one that failed. |
| `data.files[].path` | The file written to. |
| `data.files[].status` | written, skipped-unchanged, created-dir or failed. |
| `data.files[].appended` | True when the text was added to an existing file; mode append only. |
| `data.createdFolders` | The folders that were made, top down. |
| `data.status` | written or skipped-unchanged, with --if-changed. |
| `data.files[].bytesWritten` | Bytes written to it. |
| `data.files[].sha256` | SHA-256 of its bytes. |
| `data.files[].version` | Content version token after the write (sha256:<64-hex>). |
| `data.files[].created` | True when it was not there before. |
| `data.files[].replaced` | True when it was overwritten. |
| `data.files[].error` | Why it could not be written; absent for a written file. |

### Answer of `filedo find-text`

| Member | Meaning |
| --- | --- |
| `numbers.scannedFiles` | Files looked at. |
| `numbers.searchedFiles` | Files whose text was searched. |
| `numbers.scannedBytes` | Bytes read. |
| `numbers.matchedFiles` | Files with a match. |
| `numbers.matchCount` | Matches. |
| `numbers.skippedBinary` | Binary files left out. |
| `numbers.skippedEncoding` | Files that could not be decoded. |
| `numbers.skippedTooLarge` | Files over --max-file-bytes, not searched; the answer is incomplete. |
| `numbers.unreadableCount` | Files and folders that could not be read. |
| `numbers.onlineOnlyRead` | Online-only files that were read, and so downloaded. |
| `numbers.onlineOnlyFiles` | Online-only files left unopened by --skip-online-only; the run is incomplete. |
| `data.target` | What was searched. |
| `data.pattern` | The pattern, when one was asked. |
| `data.patterns` | The patterns, when several were asked. |
| `data.regex` | True with --regex. |
| `data.ignoreCase` | True with --ignore-case. |
| `data.filesOnly` | True with --files-only. |
| `data.truncated` | True when --max-matches cut the answer. |
| `data.stopped` | True when the run was stopped. |
| `data.incomplete` | True when something could not be read or was over the size limit. |
| `data.files` | Files with a match; with --in-archive, archive!entry. With --compact, one entry per file with its hits or blocks. |
| `data.contextTruncated` | True when blocks were cut at the size limit. |
| `data.listOut` | The list file written by --list-out. |
| `data.unreadable[].path` | A file or folder that could not be read. |
| `data.unreadable[].reason` | Why it could not be read. |
| `data.matches[].path` | File with the match. |
| `data.matches[].relative` | Path relative to the searched folder. |
| `data.matches[].line` | Line number. |
| `data.matches[].column` | Column number, in characters. |
| `data.matches[].entry` | Entry of the archive holding an --in-archive match. |
| `data.matches[].offset` | Byte offset of a --binary or --in-archive match (in the unpacked entry); line and column are 0 there. |
| `data.matches[].match` | The text that matched. |
| `data.matches[].snippet` | The line it was found in, cut when long. |
| `data.matches[].encoding` | Encoding used to read the file. |
| `data.blocks[].path` | File of the block. |
| `data.blocks[].relative` | Path relative to the searched folder. |
| `data.blocks[].startLine` | First line of the block. |
| `data.blocks[].endLine` | Last line of the block. |
| `data.blocks[].matchLines` | Numbers of the lines that matched. |
| `data.blocks[].lines` | The lines of the block. |
| `data.blocks[].cut` | True when the block was shortened to the size limit. |
| `data.results[].pattern` | One pattern, when several were asked. |
| `data.results[].matchCount` | Its matches. |
| `data.results[].matchedFiles` | Files where it was found. |
| `data.results[].truncated` | True when --max-matches cut its matches. |
| `data.results[].files` | Those files. |
| `data.results[].matches[].path` | File with the match. |
| `data.results[].matches[].entry` | Entry of the archive holding an --in-archive match. |
| `data.results[].matches[].relative` | Path relative to the searched folder. |
| `data.results[].matches[].line` | Line number. |
| `data.results[].matches[].column` | Column number, in characters. |
| `data.results[].matches[].offset` | Byte offset of a --binary or --in-archive match (in the unpacked entry). |
| `data.results[].matches[].match` | The text that matched. |
| `data.results[].matches[].snippet` | The line it was found in, cut when long. |
| `data.results[].matches[].encoding` | Encoding used to read the file. |
| `data.results[].blocks[].path` | File of the block. |
| `data.results[].blocks[].relative` | Path relative to the searched folder. |
| `data.results[].blocks[].startLine` | First line of the block. |
| `data.results[].blocks[].endLine` | Last line of the block. |
| `data.results[].blocks[].matchLines` | Numbers of the lines that matched. |
| `data.results[].blocks[].lines` | The lines of the block. |
| `data.results[].blocks[].cut` | True when the block was shortened to the size limit. |
| `data.onlineOnly[].path` | A file left unopened by --skip-online-only. |
| `data.onlineOnly[].reason` | Always online-only. |
| `data.tooLarge[].path` | A file or archive entry over the size limit, not searched. Every file named in the call, and the first 20 others. |
| `data.tooLarge[].sizeBytes` | Its size in bytes. |
| `data.maxFileBytes` | The size limit; present when a file was over it. |

### Answer of `filedo sizes`

| Member | Meaning |
| --- | --- |
| `numbers.totalBytes` | Size of all files. |
| `numbers.totalFiles` | Files. |
| `numbers.totalFolders` | Folders. |
| `numbers.subfolderCount` | Folders at the shown depth, before --limit. |
| `numbers.shownFolders` | Folders listed in the answer. |
| `numbers.rootFilesCount` | Files directly in the folder. |
| `numbers.rootFilesBytes` | Their size in bytes. |
| `numbers.unreadableEntries` | Files and folders that could not be read. |
| `numbers.skippedLinks` | Links seen and not counted; absent when the answer cannot say. |
| `data.root` | The measured folder. |
| `data.depth` | The --depth shown. |
| `data.limit` | The --limit in force, 0 for none. |
| `data.truncated` | True when --limit left folders out. |
| `data.incomplete` | True when something could not be read. |
| `data.folders[].path` | Folder path relative to root. |
| `data.folders[].depth` | Level below root, from 1. |
| `data.folders[].sizeBytes` | Total size of the files in it, in bytes. |
| `data.folders[].fileCount` | Files in it, at any depth. |
| `data.folders[].folderCount` | Folders in it, at any depth. |
| `data.folders[].incomplete` | True when something in it could not be read. |
| `data.folders[].change` | How it differs from the look before, when there is one. |
| `data.folders[].previousBytes` | Its size at the look before. |
| `data.folders[].changeBytes` | Difference in bytes. |
| `data.rootFiles.fileCount` | Files directly in root. |
| `data.rootFiles.sizeBytes` | Their size in bytes. |
| `data.unreadable[].path` | A file or folder that could not be read. |
| `data.unreadable[].reason` | Why it could not be read. |
| `data.unreadable[].reasonCode` | Closed reason token for why it could not be read. |
| `data.answeredBy` | index or walk: where the sizes came from. |
| `data.index.asOf` | How current the index answer is. |
| `data.index.filledAt` | When the index was built. |
| `data.growth.available` | True when there is an earlier look to compare with. |
| `data.growth.keptAt` | When this look was kept, on a first look. |
| `data.growth.since` | When the earlier look was taken. |
| `data.growth.comparedDepth` | Depth the two looks were compared to. |
| `data.growth.grown[].path` | Folder path relative to root. |
| `data.growth.grown[].change` | What happened to it, such as new or removed. |
| `data.growth.grown[].sizeBytes` | Size now. |
| `data.growth.grown[].previousBytes` | Size at the look before. |
| `data.growth.grown[].changeBytes` | Difference in bytes. |
| `data.growth.grown[].incomplete` | True when it could not be read whole. |
| `data.growth.grown[].atLeast` | True when the difference is a lower bound. |
| `data.growth.shrunk[].path` | Folder path relative to root. |
| `data.growth.shrunk[].change` | What happened to it, such as new or removed. |
| `data.growth.shrunk[].sizeBytes` | Size now. |
| `data.growth.shrunk[].previousBytes` | Size at the look before. |
| `data.growth.shrunk[].changeBytes` | Difference in bytes. |
| `data.growth.shrunk[].incomplete` | True when it could not be read whole. |
| `data.growth.shrunk[].atLeast` | True when the difference is a lower bound. |
| `data.growth.grownCount` | Folders that grew. |
| `data.growth.shrunkCount` | Folders that shrank. |
| `data.growth.notCompared` | Folders read differently this time, so not compared. |
| `data.growth.totalChange` | How the whole folder differs. |
| `data.growth.totalChangeBytes` | Difference of the whole folder in bytes. |

### Answer of `filedo data validate`

| Member | Meaning |
| --- | --- |
| `numbers.totalLines` | JSONL: lines read. |
| `numbers.validLines` | JSONL: valid lines. |
| `numbers.damagedCount` | JSONL: damaged lines. |
| `data.path` | The file read. |
| `data.format` | json, jsonl, xml, ini or csv. |
| `data.encoding` | Encoding of the file. |
| `data.delimiter` | CSV: the delimiter used, given or detected. |
| `data.header` | CSV: true when the first record names the columns. |
| `data.bom` | True when the file has a byte order mark. |
| `data.valid` | True when no defect was found. |
| `data.line` | Line of the syntax error. |
| `data.column` | Column of the syntax error. |
| `data.error` | The syntax error in words. |
| `data.totalLines` | JSONL: lines read. |
| `data.validLines` | JSONL: valid lines. |
| `data.damagedCount` | JSONL: damaged lines. |
| `data.damagedLines` | JSONL: line numbers of damaged lines. |

### Answer of `filedo data get`

| Member | Meaning |
| --- | --- |
| `numbers.found` | 1 when the path was found. |
| `data.path` | The file read. |
| `data.format` | json, jsonl, xml, ini or csv. |
| `data.encoding` | Encoding of the file. |
| `data.delimiter` | CSV: the delimiter used, given or detected. |
| `data.header` | CSV: true when the first record names the columns. |
| `data.queryPath` | The field path asked. |
| `data.kind` | Kind of the value found. |
| `data.value` | The value. |
| `data.raw` | The value as written in the file. |
| `data.section` | INI: the section. |
| `data.key` | INI: the key. |
| `data.missingSegment` | The part of the path that was not found. |
| `data.available` | What exists at that level. |

The member names below `data.value` come from the run itself.

### Answer of `filedo data query`

| Member | Meaning |
| --- | --- |
| `numbers.totalMatched` | Rows that matched. |
| `numbers.returned` | Rows returned. |
| `numbers.damagedCount` | JSONL: damaged lines skipped. |
| `data.path` | The file read. |
| `data.format` | json, jsonl, xml, ini or csv. |
| `data.encoding` | Encoding of the file. |
| `data.delimiter` | CSV: the delimiter used, given or detected. |
| `data.header` | CSV: true when the first record names the columns. |
| `data.totalMatched` | Rows that matched. |
| `data.returned` | Rows returned. |
| `data.truncated` | True when the limit cut the rows. |
| `data.damagedCount` | JSONL: damaged lines skipped. |
| `data.damagedLines` | JSONL: line numbers of damaged lines. |
| `data.availableKeys` | Field names seen. |
| `data.count` | Matching rows, with --count. |
| `data.rows` | The matching rows. |
| `data.missingFields[].field` | A field no row has. |
| `data.missingFields[].segment` | The part not found. |
| `data.missingFields[].available` | What exists at that level. |

The member names below `data.rows` come from the run itself.

### Answer of `filedo wait`

| Member | Meaning |
| --- | --- |
| `numbers.elapsedMs` | Time waited, in milliseconds. |
| `numbers.timeoutMs` | The --timeout, in milliseconds. |
| `numbers.checks` | Checks made. |
| `numbers.size` | File size at the last check. |
| `numbers.processExitCode` | Exit code of the watched process. |
| `data.condition` | What was waited for. |
| `data.elapsedMs` | Time waited, in milliseconds. |
| `data.delayMs` | The --for time, for a plain pause. |
| `data.satisfied` | True when the condition was met. |
| `data.timeoutMs` | The --timeout, in milliseconds. |
| `data.watchMode` | How it watched: native, poll, process or hybrid. |
| `data.path` | The watched path. |
| `data.pid` | The watched process. |
| `data.matchedCondition` | The condition that ended the wait. |
| `data.matched` | The --contains text that was found. |
| `data.matchedLine` | The line it was found in. |
| `data.processExitCode` | Exit code of the watched process. |
| `data.holders[].pid` | Process id of a program that held the file. |
| `data.holders[].name` | Name of that program. |
| `data.holders[].service` | Its Windows service name, when it is a service. |
| `data.lastState.exists` | Whether the thing waited for was there at the last check. |
| `data.lastState.isDir` | True when it is a folder. |
| `data.lastState.size` | File size in bytes. |
| `data.lastState.modTime` | Last change time. |
| `data.lastState.stableForMs` | How long the file had not changed, in milliseconds. |
| `data.lastState.locked` | True when another program held it. |
| `data.lastState.holders[].pid` | Process id of a program holding the file. |
| `data.lastState.holders[].name` | Name of that program. |
| `data.lastState.holders[].service` | Its Windows service name, when it is a service. |
| `data.lastState.bytesScanned` | Bytes read while looking for the text. |
| `data.lastState.processRunning` | Whether the process ran at the last check. |
| `data.lastState.summary` | The last state in words. |
| `data.name` | The program name waited for by --name. |
| `data.processes[].pid` | Process id of a running match. |
| `data.processes[].status` | With --pid: running, exited, already-gone or error. |
| `data.processes[].exitCode` | With --pid: exit code of an ended process. |
| `data.processes[].error` | With --pid: why this process could not be watched. |
| `data.processes[].name` | Its program name. |
| `data.processes[].path` | Its file path. |
| `data.processes[].startedAt` | When it started. |
| `data.device` | The device text waited for by --device. |
| `data.devices[].name` | Name of a matching device. |
| `data.devices[].class` | Its device class. |
| `data.devices[].instanceId` | Its instance id. |
| `data.devices[].hardwareIds` | Its hardware ids. |
| `data.devices[].location` | Where it is connected. |
| `data.devices[].status` | ok, problem or unknown. |
| `data.devices[].problemCode` | Device Manager problem code. |
| `data.devices[].problem` | That problem in words. |
| `data.port` | The --port as asked; with --listen-pid, the first listening port as a number. |
| `data.localAddress` | With --listen-pid: the address of that port. |
| `data.ports[].protocol` | With --listen-pid: tcp. |
| `data.ports[].localAddress` | Address the process listens on. |
| `data.ports[].localPort` | Port the process listens on. |
| `data.ports[].state` | Socket state. |
| `data.ports[].pid` | Process id that owns the socket. |
| `data.host` | Its host. |
| `data.portNum` | Its port number. |
| `data.url` | The --url as asked. |
| `data.probe.target` | Port probe: the target asked. |
| `data.probe.host` | Port probe: the host. |
| `data.probe.port` | Port probe: the port. |
| `data.probe.verdict` | Port probe: open, refused, timeout, dns-error or error. |
| `data.probe.url` | URL probe: the address asked. |
| `data.probe.finalUrl` | URL probe: the address after redirects. |
| `data.probe.method` | URL probe: the request method. |
| `data.probe.statusCode` | URL probe: the HTTP status. |
| `data.probe.matched` | URL probe: true when the status is the expected one. |
| `data.probe.elapsedMs` | Time of the last probe. |
| `data.probe.error` | What the last probe failed with. |
| `data.status` | With --message: ok, not-configured, or unknown. |
| `data.message.id` | With --message: unique identifier of the new matching message. |
| `data.message.kind` | With --message: stop, pause, attention, or info. |
| `data.message.sender.id` | With --message: sender agent identifier. |
| `data.message.sender.name` | With --message: sender display name. |
| `data.message.sender.program` | With --message: sender program name. |
| `data.message.sender.project` | With --message: sender project key. |
| `data.message.sender.ticket` | With --message: sender ticket identifier. |
| `data.message.at` | With --message: UTC send timestamp. |
| `data.message.target.type` | With --message: target scope (agent, project, or ticket). |
| `data.message.target.value` | With --message: target identifier. |
| `data.message.readWith` | With --message: command name that reads the full message (agents). |

### Answer of `filedo info`

| Member | Meaning |
| --- | --- |
| `numbers.volumeName` | Label of the volume. |
| `numbers.fileSystem` | File system of the volume. |
| `numbers.diskModel` | Model of the physical disk, for a drive. |
| `numbers.substTarget` | The folder a SUBST drive letter stands for. |
| `numbers.totalBytes` | Size of the volume in bytes. |
| `numbers.freeBytes` | Free bytes on the volume. |
| `numbers.availableBytes` | Free bytes available to this user. |
| `numbers.usagePercent` | Used part of the volume, in percent. |
| `numbers.sizeBytes` | Size of the file, or of the folder or share contents, in bytes. |
| `numbers.fileCount` | Files inside. |
| `numbers.folderCount` | Folders inside. |
| `data.type` | What was asked about: device, folder, file or network. |
| `data.path` | The drive, folder, file or share. |
| `data.volumeName` | Label of the volume. |
| `data.serialNumber` | Serial number of the volume. |
| `data.fileSystem` | File system of the volume. |
| `data.substTarget` | The folder a SUBST drive letter stands for. |
| `data.diskModel` | Model of the physical disk. |
| `data.diskSerialNumber` | Serial number of the physical disk. |
| `data.diskInterface` | Interface of the physical disk. |
| `data.totalBytes` | Size of the volume in bytes. |
| `data.freeBytes` | Free bytes on the volume. |
| `data.availableBytes` | Free bytes available to this user. |
| `data.usagePercent` | Used part of the volume, in percent. |
| `data.readOnlyVolume` | True when the volume is read-only. |
| `data.canRead` | True when the target can be read. |
| `data.canWrite` | True when the target can be written. |
| `data.sizeBytes` | Size in bytes. |
| `data.fileCount` | Files inside. |
| `data.folderCount` | Folders inside. |
| `data.fullScan` | True when the whole tree was read. |
| `data.accessErrors` | True when some entries could not be read. |
| `data.extension` | Extension of the file. |
| `data.mimeType` | Media type of the file. |
| `data.image.width` | Width in pixels of a PNG, JPEG, ICO (its largest picture) or BMP file, read from its header. |
| `data.image.height` | Height in pixels of that picture. |
| `data.isExecutable` | True for an executable file. |
| `data.isHidden` | The hidden attribute. |
| `data.isReadOnly` | The read-only attribute. |
| `data.isSystem` | The system attribute. |
| `data.isArchive` | The archive attribute. |
| `data.isCompressed` | True for a file Windows stores compressed. |
| `data.isEncrypted` | True for a file Windows stores encrypted. |
| `data.modTime` | When it was last modified. |
| `data.creationTime` | When it was created. |
| `data.isLink` | True when the target is a link. |
| `data.linkKind` | The kind of link. |
| `data.linkTarget` | Where the link points. |
| `data.checksum.algorithm` | Checksum algorithm, when a checksum was asked for. |
| `data.checksum.value` | The checksum. |
| `data.checksum.sizeBytes` | Bytes it was computed from. |
| `data.downloadMark.present` | True when the file carries a download mark. |
| `data.downloadMark.zoneId` | Number of the security zone in the mark. |
| `data.downloadMark.zone` | Name of that zone. |
| `data.downloadMark.couldNotVerify` | Why the mark could not be read. |
| `data.access.read[]` | Accounts that can read the file. |
| `data.access.readMore` | Further accounts that can read, not listed. |
| `data.access.change[]` | Accounts that can change the file. |
| `data.access.changeMore` | Further accounts that can change, not listed. |
| `data.access.couldNotVerify` | Why access could not be read. |
| `data.acl[].path` | With --acl: the file or folder these permissions belong to. |
| `data.acl[].owner.sid` | With --acl: SID of the owner. |
| `data.acl[].owner.name` | With --acl: name of the owner, or the SID when this computer does not know it. |
| `data.acl[].entries[].sid` | With --acl: SID the entry is for. |
| `data.acl[].entries[].name` | With --acl: name of that account, or the SID. |
| `data.acl[].entries[].type` | With --acl: allow or deny. |
| `data.acl[].entries[].rights[]` | With --acl: full, or read, write, execute, delete, changePermissions, takeOwnership. |
| `data.acl[].entries[].mask` | With --acl: the access mask as written. |
| `data.acl[].entries[].inherited` | With --acl: true when the entry comes from a parent folder. |
| `data.acl[].entries[].inheritOnly` | With --acl: true when the entry applies to children only. |
| `data.acl[].noDacl` | With --acl: true when there is no permission list at all. |
| `data.acl[].protected` | With --acl: true when this item blocks permission inheritance from its parent. |
| `data.acl[].sddl` | With --acl: the permissions as a Windows SDDL string. |
| `data.acl[].couldNotVerify` | With --acl: why the permissions of this path could not be read. |
| `data.signature.state` | Whether the file is signed and the signature is valid. |
| `data.signature.signer` | Who signed it. |
| `data.signature.source` | Where the signature was found. |
| `data.signature.revocation` | What is known about revocation. |
| `data.signature.reason` | Why the state could not be verified. |
| `data.binary.kind` | Kind of program file. |
| `data.binary.architecture` | Processor architecture it is built for. |
| `data.binary.fileVersion` | File version. |
| `data.binary.productVersion` | Product version. |
| `data.binary.fileVersionText` | File version as its maker wrote it. |
| `data.binary.productVersionText` | Product version as its maker wrote it. |
| `data.binary.couldNotVerify` | Facts that could not be read, each with the reason. |
| `data.text` | Text facts of the file (encoding, line endings, damaged characters), as in one element of files[] of text-info. |
| `data.health.status` | State of the drive health reading. |
| `data.health.source` | Where the health counters came from. |
| `data.health.physicalDriveNumber` | Number of the physical drive. |
| `data.health.temperatureC` | Temperature in degrees Celsius. |
| `data.health.wearPercent` | Wear of the drive, in percent. |
| `data.health.readErrorsTotal` | Read errors counted. |
| `data.health.readErrorsUncorrected` | Read errors that were not corrected. |
| `data.health.writeErrorsTotal` | Write errors counted. |
| `data.health.writeErrorsUncorrected` | Write errors that were not corrected. |
| `data.health.mediaErrors` | Media errors counted. |
| `data.health.powerOnHours` | Hours the drive has been powered. |
| `data.health.message` | What the health reading reported. |
| `data.health.note` | How to read the health values. |

### Answer of `filedo exists`

| Member | Meaning |
| --- | --- |
| `numbers.existingPaths` | Paths that are there. |
| `numbers.missingPaths` | Paths that are not there. |
| `numbers.unknownPaths` | Paths Windows would not tell about. |
| `data.allExist` | True when every path is there. |
| `data.paths[].path` | The path asked about. |
| `data.paths[].exists` | True or false; null when Windows would not tell. |
| `data.paths[].kind` | file, folder, link (leads nowhere), other, none or unknown. |
| `data.paths[].sizeBytes` | Size in bytes, for a file. |
| `data.paths[].modTime` | When it was last modified. |
| `data.paths[].finalPath` | The real path (--resolve). |
| `data.paths[].reason` | Why the answer is incomplete. |

### Answer of `filedo compare`

| Member | Meaning |
| --- | --- |
| `numbers.totalSource` | Files in the source. |
| `numbers.totalTarget` | Files in the target. |
| `numbers.onlyInSource` | Files only in the source. |
| `numbers.onlyInTarget` | Files only in the target. |
| `numbers.differentFiles` | Files present in both that differ. |
| `numbers.sameFiles` | Files present in both that are the same. |
| `numbers.plannedFiles` | Delete dry run: files that would be deleted. |
| `numbers.plannedDeleteFiles` | Delete dry run: files that would be deleted. |
| `numbers.plannedBytes` | Delete dry run: their size in bytes. |
| `numbers.plannedFreeBytes` | Delete dry run: bytes that would be freed. |
| `numbers.deletedFiles` | Delete phase: files deleted. |
| `numbers.freedBytes` | Delete phase: bytes freed. |
| `numbers.runId` | The undo run of the delete phase. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `numbers.onlineOnlyRead` | Online-only files that were read, and so downloaded. |
| `numbers.onlineOnlyFiles` | Online-only files left unopened by --skip-online-only; the run is incomplete. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.planPath` | Where the sync plan was written (--sync-plan). |
| `data.deleteMode` | The delete mode asked for: source, target, old, new, small or big. |
| `data.sideOnly` | The only side files are deleted from, when one was given. |
| `data.undoStorage` | Dry run: where undo would keep what it needs. |
| `data.undoReason` | Dry run: why undo would not be possible. |
| `data.requiresConfirmation` | Dry run: true when the real run would ask first. |
| `data.artifactsRemaining` | True when a file could not be deleted. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.onlineOnly[].path` | A file left unopened by --skip-online-only. |
| `data.onlineOnly[].reason` | Always online-only. |

### Answer of `filedo check`

| Member | Meaning |
| --- | --- |
| `numbers.totalFiles` | Files found. |
| `numbers.checkedFiles` | Files read and checked. |
| `numbers.skippedGoodFiles` | Files skipped because they are recorded as good. |
| `numbers.damagedFiles` | Damaged files, new and known. |
| `numbers.newlyDamagedFiles` | Files found damaged by this run. |
| `numbers.knownDamagedFiles` | Files already recorded as damaged. |
| `numbers.unverifiedFiles` | Files that could not be verified. |
| `numbers.onlineOnlyFiles` | Online-only files that were not downloaded. |
| `numbers.unreadableEntries` | Folders and files that could not be listed. |
| `data.dryRun` | True for a dry run. |

### Answer of `filedo check-duplicates`

| Member | Meaning |
| --- | --- |
| `numbers.filesScanned` | Files looked at. |
| `numbers.minFileSizeBytes` | Smallest file size considered. |
| `numbers.filesTooSmall` | Files left out as too small. |
| `numbers.unreadable` | Files that could not be read. |
| `numbers.duplicateGroups` | Groups of files with the same content. |
| `numbers.duplicateFiles` | Files beyond the first of each group. |
| `numbers.duplicateBytes` | Size of those files in bytes. |
| `numbers.keptOriginals` | Files kept, one per group. |
| `numbers.plannedFiles` | Dry run: files the action would take. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.plannedFreeBytes` | Dry run: bytes that would be freed. |
| `numbers.plannedTransferBytes` | Dry run: bytes that would be moved or archived. |
| `numbers.deleted` | Files deleted. |
| `numbers.moved` | Files moved. |
| `numbers.replacedFiles` | Files replaced at the destination. |
| `numbers.renamedFiles` | Files moved under a new name. |
| `numbers.keptFiles` | Files kept at the destination. |
| `numbers.skippedOlderFiles` | Files skipped as older than the destination. |
| `numbers.skippedTieFiles` | Files skipped because neither side won. |
| `numbers.skipped` | Files skipped. |
| `numbers.refused` | Files refused by a safety check. |
| `numbers.failed` | Files the action failed on. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.remainingFiles` | Duplicates still in place. |
| `numbers.emptyDirsRemoved` | Empty folders removed. |
| `numbers.archivedFiles` | Files put into the archive. |
| `numbers.archivedBytes` | Their size in bytes. |
| `numbers.archiveBytes` | Size of the archive in bytes. |
| `numbers.staleSkipped` | Plan run: files skipped because they changed since the plan. |
| `numbers.runId` | The undo run of the action. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `numbers.onlineOnlyRead` | Online-only files that were read, and so downloaded. |
| `numbers.onlineOnlyFiles` | Online-only files left unopened by --skip-online-only; the run is incomplete. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.action` | scan, delete, move or archive-delete. |
| `data.selectionMode` | The rule that picks the file to keep. |
| `data.minFileSizeBytes` | Smallest file size considered. |
| `data.totalGroups` | Groups found. |
| `data.truncated` | True when not every group is listed. |
| `data.keptOriginals[]` | The kept file of each listed group. |
| `data.groups[].sizeBytes` | Size of one file of the group. |
| `data.groups[].hash` | Content hash of the group. |
| `data.groups[].keptPath` | The file kept. |
| `data.groups[].duplicatePaths[]` | The other files of the group. |
| `data.rootPath` | The folder scanned. |
| `data.rootPaths[]` | The folders scanned, when several were given. |
| `data.preferDirs[]` | Folders preferred when picking the file to keep. |
| `data.pruneEmptyDirs` | True when empty folders are removed. |
| `data.targetDir` | Where duplicates are moved to. |
| `data.conflictPolicy` | What happens when the destination name is taken. |
| `data.undoStorage` | Dry run: where undo would keep what it needs. |
| `data.undoReason` | Dry run: why undo would not be possible. |
| `data.requiresConfirmation` | Dry run: true when the real run would ask first. |
| `data.sealed` | True when the archive is sealed. |
| `data.archiveVerified` | True when the archive was read back and verified. |
| `data.archivePath` | The archive written. |
| `data.archivedFiles` | Files put into the archive. |
| `data.archivedBytes` | Their size in bytes. |
| `data.archiveBytes` | Size of the archive in bytes. |
| `data.keptZipPath` | A zip left on disk. |
| `data.artifactsRemaining` | True when duplicates are still in place. |
| `data.emptyDirsRemoved` | Empty folders removed. |
| `data.removedEmptyDirs[]` | The folders removed. |
| `data.remainingDuplicates[]` | Duplicates still in place. |
| `data.actedItems[].action` | What was done, such as delete or move. |
| `data.actedItems[].path` | The file. |
| `data.actedItems[].destination` | Where it went. |
| `data.actedItems[].originalDestination` | The destination before a name clash. |
| `data.actedItems[].policy` | The conflict rule that was applied. |
| `data.actedItems[].sizeBytes` | Its size in bytes. |
| `data.skippedItems[].path` | A skipped file. |
| `data.skippedItems[].destination` | Where it would have gone. |
| `data.skippedItems[].policy` | The conflict rule that was applied. |
| `data.skippedItems[].reason` | Why it was skipped. |
| `data.failedItems[].path` | A file the action failed on. |
| `data.failedItems[].reason` | Why it failed. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.onlineOnly[].path` | A file left unopened by --skip-online-only. |
| `data.onlineOnly[].reason` | Always online-only. |

### Answer of `filedo split`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | The undo run of the split. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.source` | The file split. |
| `data.destination` | The folder the parts go to. |
| `data.totalBytes` | Size of the file in bytes. |
| `data.partSizeBytes` | Size of one part in bytes. |
| `data.partCount` | Number of parts. |
| `data.parts[].name` | Name of a part. |
| `data.parts[].sizeBytes` | Its size in bytes. |
| `data.parts[].hash` | Its checksum. |
| `data.sha256` | SHA-256 of the whole file. |
| `data.checksumList` | The checksum list written beside the parts. |
| `data.summary` | One line saying what happened. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when something was left behind. |

### Answer of `filedo combine`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | The undo run of the combine. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.source` | The folder the parts are in. |
| `data.destination` | The file written. |
| `data.totalBytes` | Size of the file in bytes. |
| `data.partCount` | Number of parts. |
| `data.parts[]` | Names of the parts. |
| `data.checkedAgainstList` | True when the parts were checked against a checksum list. |
| `data.checksumList` | That checksum list. |
| `data.warning` | Why damage or a missing part could not be noticed. |
| `data.sha256` | SHA-256 of the combined file. |
| `data.sha384` | SHA-384 of the combined file, when the list uses it. |
| `data.sha512` | SHA-512 of the combined file, when the list uses it. |
| `data.sha1` | SHA-1 of the combined file, when the list uses it. |
| `data.md5` | MD5 of the combined file, when the list uses it. |
| `data.crc32` | CRC32 of the combined file, when the list uses it. |
| `data.summary` | One line saying what happened. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when something was left behind. |

### Answer of `filedo attrib`

| Member | Meaning |
| --- | --- |
| `numbers.targets` | Paths and matches of masks taken up. |
| `numbers.plannedItems` | Entries that need a change. |
| `numbers.unchangedItems` | Entries already as asked. |
| `numbers.changedItems` | Entries changed. |
| `numbers.failedItems` | Entries that could not be changed. |
| `numbers.runId` | The undo run of the change. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.planned[]` | Dry run: the entries that would change. |
| `data.summary` | One line saying what happened. |

### Answer of `filedo touch`

| Member | Meaning |
| --- | --- |
| `numbers.targets` | Paths and matches of masks taken up. |
| `numbers.plannedItems` | Entries that need a change. |
| `numbers.unchangedItems` | Entries already as asked. |
| `numbers.changedItems` | Entries changed. |
| `numbers.failedItems` | Entries that could not be changed. |
| `numbers.runId` | The undo run of the change. |
| `numbers.createdFiles` | Files created (--create). |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.planned[]` | Dry run: the entries that would change. |
| `data.summary` | One line saying what happened. |

### Answer of `filedo unblock`

| Member | Meaning |
| --- | --- |
| `numbers.plannedItems` | Files that carry a download mark. |
| `numbers.unchangedItems` | Files without one. |
| `numbers.changedItems` | Files the mark was removed from. |
| `numbers.failedItems` | Files the mark could not be removed from. |
| `numbers.runId` | The undo run of the change. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.planned[]` | Dry run: the entries that would change. |
| `data.summary` | One line saying what happened. |

### Answer of `filedo rehash`

| Member | Meaning |
| --- | --- |
| `numbers.processedFiles` | Files rewritten. |
| `numbers.skippedFiles` | Files left as they are. |
| `numbers.skippedUnsupported` | Files skipped because their format is not supported. |
| `numbers.skippedOther` | Files skipped for another reason. |
| `numbers.failedFiles` | Files that failed. |
| `numbers.bytesRead` | Bytes read. |
| `numbers.bytesWritten` | Bytes written. |
| `numbers.plannedFiles` | Dry run: files that would be rewritten. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.runId` | The undo run of the change. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.dryRun` | True for a dry run. |
| `data.undoFeasible` | Dry run: true when the change could be undone. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.format` | Dry run: the media format of the one file. |
| `data.undoStorage` | Dry run: where undo would keep what it needs. |
| `data.undoReason` | Dry run: why undo would not be possible. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when something was left behind. |

### Answer of `filedo replace-text`

| Member | Meaning |
| --- | --- |
| `numbers.filesScanned` | Files looked at. |
| `numbers.filesChanged` | Files changed, or that would be changed. |
| `numbers.unchangedFiles` | Files with nothing to change. |
| `numbers.replacements` | Replacements made or planned. |
| `numbers.alreadyThere` | Edits of an edit plan that were already in place. |
| `numbers.lineEndingsChanged` | Line endings that --line-endings gave another form. |
| `numbers.runId` | The undo run of the change. |
| `numbers.atomicRevertedItems` | Changes undone by --atomic after a failure. |
| `numbers.atomicUnrevertedItems` | Changes --atomic could not undo. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.dryRun` | True for a dry run. |
| `data.files[].path` | A file. |
| `data.files[].encoding.name` | Its text encoding. |
| `data.files[].encoding.bom` | True when it starts with a byte order mark. |
| `data.files[].lineEndings` | Its line endings. |
| `data.files[].trailingNewline` | Its final line ending. |
| `data.files[].changed` | True when the file changes. |
| `data.files[].replacements` | Replacements in this file. |
| `data.files[].origBytes` | Size before, in bytes. |
| `data.files[].newBytes` | Size after, in bytes. |
| `data.files[].hunks[].beforeStartLine` | First line of a changed block, before. |
| `data.files[].hunks[].afterStartLine` | First line of that block, after. |
| `data.files[].hunks[].beforeLines[]` | The lines before. |
| `data.files[].hunks[].afterLines[]` | The lines after. |
| `data.files[].previewTruncated` | True when not every changed block is listed. |
| `data.files[].alreadyThere[]` | Numbers of the edits that were already in place. |
| `data.files[].lineEndingsChanged` | Line endings of this file that --line-endings gave another form. |
| `data.mismatches[].path` | A file where the number of matches is not the expected one. |
| `data.mismatches[].pair` | Which old and new pair, or edit, it is. |
| `data.mismatches[].expected` | Matches expected. |
| `data.mismatches[].found` | Matches found. |
| `data.mismatches[].lines[]` | Lines of the matches. |
| `data.mismatches[].note` | Why the pattern cannot match as written. |
| `data.mismatches[].closest.line` | Edit plan: line of the nearest text when the old text is not found. |
| `data.mismatches[].closest.similarityPercent` | How alike that text is, in percent. |
| `data.mismatches[].closest.text[]` | That text. |
| `data.mismatches[].closest.differsAtLine` | The first line that differs. |
| `data.mismatches[].closest.expected` | The line looked for. |
| `data.mismatches[].closest.found` | The line found. |
| `data.refusals[].path` | A file refused by a safety check. |
| `data.refusals[].reason` | The kind of refusal. |
| `data.refusals[].detail` | What exactly was refused. |
| `data.atomic.enabled` | True when --atomic was in force. |
| `data.atomic.preflightFailed` | True when --atomic refused before changing anything. |
| `data.atomic.rolledBack` | True when changes were rolled back. |
| `data.atomic.rollbackClean` | True when no partial change remains. |
| `data.atomic.revertedItems` | Changes undone. |
| `data.atomic.unrevertedCount` | Changes that could not be undone. |
| `data.atomic.unreverted[].path` | A change left in place. |
| `data.atomic.unreverted[].status` | Its state. |
| `data.atomic.unreverted[].reason` | Why it stayed. |
| `data.artifactsRemaining` | True when something was left behind. |

### Answer of `filedo text-info`

| Member | Meaning |
| --- | --- |
| `numbers.scannedFiles` | Files looked at. |
| `numbers.textFiles` | Files that are text. |
| `numbers.binaryFiles` | Files that are not text. |
| `numbers.mixedFiles` | Files with mixed line endings. |
| `numbers.brokenFiles` | Files with damaged characters. |
| `numbers.issueFiles` | Files with any issue. |
| `numbers.crlfFiles` | Files with CRLF line endings. |
| `numbers.lfFiles` | Files with LF line endings. |
| `numbers.crFiles` | Files with CR line endings. |
| `numbers.noneEolFiles` | Files without a line ending. |
| `numbers.bomFiles` | Files that start with a byte order mark. |
| `numbers.unreadableCount` | Files and folders that could not be read. |
| `numbers.onlineOnlyRead` | Online-only files that were read, and so downloaded. |
| `numbers.onlineOnlyFiles` | Online-only files left unopened by --skip-online-only; the run is incomplete. |
| `data.target` | The file or folder asked about. |
| `data.isDir` | True when a folder was asked about. |
| `data.incomplete` | True when something could not be read. |
| `data.encodings` | Number of files by encoding name; binary counts the files that are not text. |
| `data.files[].path` | A file. |
| `data.files[].sizeBytes` | Its size in bytes. |
| `data.files[].binary` | True when it is not text. |
| `data.files[].binaryReason` | Why it is taken as not text. |
| `data.files[].encoding.name` | Its text encoding. |
| `data.files[].encoding.bom` | True when it starts with a byte order mark. |
| `data.files[].lineEndings` | crlf, lf, cr, mixed, none or binary. |
| `data.files[].mixed` | True when line endings are mixed. |
| `data.files[].trailingNewline` | The final line ending: crlf, lf, cr or none. |
| `data.files[].crlfCount` | CRLF line endings. |
| `data.files[].lfCount` | LF line endings. |
| `data.files[].crCount` | CR line endings. |
| `data.files[].lineCount` | Lines. |
| `data.files[].hasBroken` | True when it has damaged characters. |
| `data.totalListed` | Files that qualify for the list. |
| `data.truncated` | True when the list is cut by --limit. |
| `data.mixedPaths[]` | Files with mixed line endings. |
| `data.brokenPaths[]` | Files with damaged characters. |
| `data.unreadable[]` | Files and folders that could not be read. |
| `data.files[].broken.invalidUtf8Count` | Invalid UTF-8 sequences. |
| `data.files[].broken.invalidUtf8Lines[]` | Their lines. |
| `data.files[].broken.replacementCount` | Replacement characters. |
| `data.files[].broken.replacementLines[]` | Their lines. |
| `data.files[].broken.strayBomCount` | Byte order marks inside the text. |
| `data.files[].broken.strayBomLines[]` | Their lines. |
| `data.files[].broken.controlCharCount` | Unexpected control characters. |
| `data.files[].broken.controlCharLines[]` | Their lines. |
| `data.files[].broken.loneSurrogateCount` | Unpaired UTF-16 surrogates. |
| `data.files[].broken.loneSurrogateLines[]` | Their lines. |
| `data.files[].broken.oddUtf16Bytes` | True for an odd number of bytes in UTF-16 text. |
| `data.files[].broken.c1Count` | C1 control characters. |
| `data.files[].broken.c1Lines[]` | Their lines. |
| `data.files[].broken.nulCount` | NUL characters. |
| `data.files[].broken.nulLines[]` | Their lines. |
| `data.onlineOnly[].path` | A file left unopened by --skip-online-only. |
| `data.onlineOnly[].reason` | Always online-only. |

The member names below `data.encodings` come from the run itself.

### Answer of `filedo holders`

| Member | Meaning |
| --- | --- |
| `numbers.holderCount` | Programs holding a file. |
| `numbers.checkedFiles` | Files that were asked about. |
| `data.target` | The file or folder asked about. |
| `data.holders[].pid` | Process id of a program holding a file. |
| `data.holders[].name` | Name of that program. |
| `data.holders[].service` | Its Windows service name, when it is a service. |
| `data.holders[].path` | Path of the program, when Windows tells it. |
| `data.holders[].session` | Its desktop session, when Windows tells it. |
| `data.files` | Files found to ask about. |
| `data.truncated` | True when --max-files cut the list. |
| `data.incomplete` | True when not every file could be answered for. |
| `data.refused[]` | Files Windows would not answer about. |
| `data.unreadable[]` | Folders and files that could not be listed. |
| `data.limitation` | What the answer for a folder does not cover. |

### Answer of `filedo lock acquire`

| Member | Meaning |
| --- | --- |
| `data.path` | The lock file. |
| `data.state` | free, held or not a lock file. |
| `data.ownerState` | Whether the owning process still runs. |
| `data.token` | The token needed to release the lock. |
| `data.holder.pid` | Process id of the owner of the lock. |
| `data.holder.startedAt` | When that process started. |
| `data.holder.computer` | The computer the lock was taken on. |
| `data.holder.program` | The program that owns the lock. |
| `data.holder.acquiredAt` | When the lock was taken. |
| `data.holder.ageSeconds` | Age of the lock in seconds. |
| `data.holder.reason` | The --reason text given when it was taken. |
| `data.recoveredFrom.pid` | Process id of the owner of the lock. |
| `data.recoveredFrom.startedAt` | When that process started. |
| `data.recoveredFrom.computer` | The computer the lock was taken on. |
| `data.recoveredFrom.program` | The program that owns the lock. |
| `data.recoveredFrom.acquiredAt` | When the lock was taken. |
| `data.recoveredFrom.ageSeconds` | Age of the lock in seconds. |
| `data.recoveredFrom.reason` | The --reason text given when it was taken. |

### Answer of `filedo lock status`

| Member | Meaning |
| --- | --- |
| `data.path` | The lock file. |
| `data.state` | free, held or not a lock file. |
| `data.ownerState` | Whether the owning process still runs. |
| `data.holder.pid` | Process id of the owner of the lock. |
| `data.holder.startedAt` | When that process started. |
| `data.holder.computer` | The computer the lock was taken on. |
| `data.holder.program` | The program that owns the lock. |
| `data.holder.acquiredAt` | When the lock was taken. |
| `data.holder.ageSeconds` | Age of the lock in seconds. |
| `data.holder.reason` | The --reason text given when it was taken. |

### Answer of `filedo lock release`

| Member | Meaning |
| --- | --- |
| `data.path` | The lock file. |
| `data.state` | free, held or not a lock file. |
| `data.ownerState` | Whether the owning process still runs. |
| `data.released.pid` | Process id of the owner of the lock. |
| `data.released.startedAt` | When that process started. |
| `data.released.computer` | The computer the lock was taken on. |
| `data.released.program` | The program that owns the lock. |
| `data.released.acquiredAt` | When the lock was taken. |
| `data.released.ageSeconds` | Age of the lock in seconds. |
| `data.released.reason` | The --reason text given when it was taken. |
| `data.holder.pid` | Process id of the owner of the lock. |
| `data.holder.startedAt` | When that process started. |
| `data.holder.computer` | The computer the lock was taken on. |
| `data.holder.program` | The program that owns the lock. |
| `data.holder.acquiredAt` | When the lock was taken. |
| `data.holder.ageSeconds` | Age of the lock in seconds. |
| `data.holder.reason` | The --reason text given when it was taken. |

### Answer of `filedo agents list`

| Member | Meaning |
| --- | --- |
| `numbers.agentCount` | Number of agents returned after applying filters. |
| `numbers.unknownRoots` | Number of configured activity roots that could not be read. |
| `data.status` | ok, not-configured, or unknown. |
| `data.silentMinutes` | Age threshold in minutes after which an agent is marked silent. |
| `data.retentionMinutes` | Maximum age in minutes for listed activity records. |
| `data.unknownRoots` | Number of configured activity roots that could not be read. |
| `data.agents[].name` | Display name of the agent. |
| `data.agents[].id` | Identifier of the agent. |
| `data.agents[].program` | Runtime or program name reported by the agent. |
| `data.agents[].model` | Model name reported by the agent, when present. |
| `data.agents[].instance` | Instance label reported by the agent, when present. |
| `data.agents[].project` | Project key for the activity root. |
| `data.agents[].ticket` | Active ticket identifier, when present. |
| `data.agents[].activity.kind` | Activity record kind. |
| `data.agents[].activity.phase` | Current phase name, when present. |
| `data.agents[].activity.note` | Short activity note, when present. |
| `data.agents[].activity.domains` | Active domain labels, when present. |
| `data.agents[].at` | UTC timestamp of the newest activity record. |
| `data.agents[].ageSeconds` | Age of the newest activity record in seconds. |
| `data.agents[].ageMinutes` | Age of the newest activity record in minutes. |
| `data.agents[].state` | alive or silent. |
| `data.roots[].project` | Project key for the root status entry. |
| `data.roots[].path` | Configured or discovered activity root path. |
| `data.roots[].status` | ok or unknown. |
| `data.roots[].agentCount` | Number of agents found in this root. |
| `data.roots[].skippedFiles` | Number of unreadable or invalid activity files skipped. |
| `data.roots[].error` | Error detail when the root status is unknown. |

### Answer of `filedo agents send`

| Member | Meaning |
| --- | --- |
| `data.status` | ok, not-configured, invalid, or unknown. |
| `data.authority` | Literal message authority label (always agent, never owner). |
| `data.caller.id` | Resolved sender agent identifier. |
| `data.caller.source` | How the caller identifier was resolved. |
| `data.caller.hostWalk` | Outcome of the ancestor-process identity walk. |
| `data.caller.program` | Resolved caller program name. |
| `data.caller.clientName` | Optional client name from handshake. |
| `data.caller.clientVersion` | Optional client version from handshake. |
| `data.caller.project` | Resolved caller project key. |
| `data.caller.ticket` | Resolved caller ticket identifier. |
| `data.caller.name` | Resolved caller display name. |
| `data.path` | Path to the written message JSON file. |
| `data.sent.schema` | Message schema version. |
| `data.sent.id` | Unique message identifier. |
| `data.sent.at` | UTC send timestamp. |
| `data.sent.kind` | Message kind: stop, pause, attention, or info. |
| `data.sent.target.type` | Target scope: agent, project, or ticket. |
| `data.sent.target.value` | Target identifier. |
| `data.sent.sender.id` | Sender agent identifier. |
| `data.sent.sender.name` | Sender display name. |
| `data.sent.sender.program` | Sender program name. |
| `data.sent.sender.project` | Sender project key. |
| `data.sent.sender.ticket` | Sender ticket identifier. |
| `data.sent.authority` | Literal message authority label (always agent). |
| `data.sent.text` | Redacted message text. |
| `data.sent.ticket` | Optional ticket identifier the message refers to. |
| `data.sent.paths` | Optional paths the message refers to. |
| `data.sent.expiresAt` | Optional UTC expiry timestamp (required for pause). |
| `data.delivery[].receiverId` | Target agent identifier or target label for the delivery outcome. |
| `data.delivery[].sessionId` | Managed session identifier that received a live push, when matched. |
| `data.delivery[].channel` | Delivery channel: session-host or store-pending. |
| `data.delivery[].status` | Delivery outcome status: delivered, already-delivered, failed, or store-pending. |
| `data.delivery[].via` | Channel recorded on the delivery receipt, when available. |
| `data.delivery[].deliveryMode` | Session delivery mode: immediate, mid_turn, or next_turn, when pushed. |
| `data.delivery[].interrupted` | Whether the live push interrupted an active turn for a stop message. |
| `data.delivery[].paused` | Whether the session entered a timed pause for a pause message. |
| `data.delivery[].pausedUntil` | UTC timestamp when the timed pause expires, when paused. |
| `data.delivery[].error` | Redacted error detail when live delivery failed or fell back to store-pending. |

### Answer of `filedo agents read`

| Member | Meaning |
| --- | --- |
| `numbers.messageCount` | Number of matching messages returned. |
| `numbers.skippedFiles` | Number of unreadable or invalid message or ack files skipped. |
| `data.status` | ok, not-configured, invalid, or unknown. |
| `data.skippedFiles` | Number of unreadable or invalid message or ack files skipped. |
| `data.caller.id` | Resolved caller agent identifier. |
| `data.caller.source` | How the caller identifier was resolved. |
| `data.caller.hostWalk` | Outcome of the ancestor-process identity walk. |
| `data.caller.program` | Resolved caller program name. |
| `data.caller.clientName` | Optional client name from handshake. |
| `data.caller.clientVersion` | Optional client version from handshake. |
| `data.caller.project` | Resolved caller project key. |
| `data.caller.ticket` | Resolved caller ticket identifier. |
| `data.caller.name` | Resolved caller display name. |
| `data.messages[].schema` | Message schema version. |
| `data.messages[].id` | Unique message identifier. |
| `data.messages[].at` | UTC send timestamp. |
| `data.messages[].kind` | Message kind: stop, pause, attention, or info. |
| `data.messages[].target.type` | Target scope: agent, project, or ticket. |
| `data.messages[].target.value` | Target identifier. |
| `data.messages[].sender.id` | Sender agent identifier. |
| `data.messages[].sender.name` | Sender display name. |
| `data.messages[].sender.program` | Sender program name. |
| `data.messages[].sender.project` | Sender project key. |
| `data.messages[].sender.ticket` | Sender ticket identifier. |
| `data.messages[].authority` | Literal message authority label (always agent). |
| `data.messages[].text` | Redacted message text. |
| `data.messages[].ticket` | Optional ticket identifier the message refers to. |
| `data.messages[].paths` | Optional paths the message refers to. |
| `data.messages[].expiresAt` | Optional UTC expiry timestamp. |
| `data.messages[].deliveredTo[].receiverId` | Agent identifier that received the message. |
| `data.messages[].deliveredTo[].receiverName` | Display name of the receiver. |
| `data.messages[].deliveredTo[].at` | UTC delivery receipt timestamp. |
| `data.messages[].deliveredTo[].via` | Delivery channel that recorded the receipt: session-host, hook, mcp-note, or read. |
| `data.messages[].deliveredTo[].note` | Optional receipt note. |
| `data.messages[].confirmedBy[].receiverId` | Agent identifier that confirmed the message. |
| `data.messages[].confirmedBy[].receiverName` | Display name of the confirming agent. |
| `data.messages[].confirmedBy[].at` | UTC confirmation timestamp. |
| `data.messages[].confirmedBy[].via` | Optional delivery channel recorded on the ack. |
| `data.messages[].confirmedBy[].note` | Optional redacted confirmation note. |

### Answer of `filedo agents confirm`

| Member | Meaning |
| --- | --- |
| `data.status` | ok, not-configured, invalid, or unknown. |
| `data.alreadyConfirmed` | Whether this receiver had already confirmed the message. |
| `data.path` | Path to the confirmation ack JSON file. |
| `data.caller.id` | Resolved caller agent identifier. |
| `data.caller.source` | How the caller identifier was resolved. |
| `data.caller.hostWalk` | Outcome of the ancestor-process identity walk. |
| `data.caller.program` | Resolved caller program name. |
| `data.caller.clientName` | Optional client name from handshake. |
| `data.caller.clientVersion` | Optional client version from handshake. |
| `data.caller.project` | Resolved caller project key. |
| `data.caller.ticket` | Resolved caller ticket identifier. |
| `data.caller.name` | Resolved caller display name. |
| `data.ack.schema` | Ack schema version. |
| `data.ack.msgId` | Confirmed message identifier. |
| `data.ack.receiverId` | Confirming agent identifier. |
| `data.ack.receiverName` | Confirming agent display name. |
| `data.ack.state` | Ack state (confirmed). |
| `data.ack.at` | UTC confirmation timestamp. |
| `data.ack.via` | Optional delivery channel recorded on the ack. |
| `data.ack.note` | Optional redacted confirmation note. |

### Answer of `filedo agents ask`

| Member | Meaning |
| --- | --- |
| `data.status` | ok, not-configured, invalid, or unknown. |
| `data.authority` | Literal message authority label (always agent, never owner). |
| `data.caller.id` | Resolved sender agent identifier. |
| `data.caller.source` | How the caller identifier was resolved. |
| `data.caller.hostWalk` | Outcome of the ancestor-process identity walk. |
| `data.caller.program` | Resolved caller program name. |
| `data.caller.clientName` | Optional client name from handshake. |
| `data.caller.clientVersion` | Optional client version from handshake. |
| `data.caller.project` | Resolved caller project key. |
| `data.caller.ticket` | Resolved caller ticket identifier. |
| `data.caller.name` | Resolved caller display name. |
| `data.path` | Path to the exchange JSON transcript file. |
| `data.exchange.schema` | Exchange schema version. |
| `data.exchange.id` | Unique Q&A exchange identifier. |
| `data.exchange.ticket` | Ticket identifier the exchange is scoped to. |
| `data.exchange.initiator.id` | Initiating agent identifier. |
| `data.exchange.initiator.name` | Initiating agent display name. |
| `data.exchange.initiator.program` | Initiating agent program name. |
| `data.exchange.initiator.project` | Initiating agent project key. |
| `data.exchange.initiator.ticket` | Initiating agent ticket identifier. |
| `data.exchange.responderId` | Responding agent identifier. |
| `data.exchange.authority` | Literal exchange authority label (always agent). |
| `data.exchange.status` | Exchange state: open or closed. |
| `data.exchange.closeReason` | Reason the exchange closed (such as round-limit), when closed. |
| `data.exchange.maxRounds` | Maximum question/answer rounds allowed for this exchange. |
| `data.exchange.roundsUsed` | Number of completed question/answer rounds so far. |
| `data.exchange.createdAt` | UTC timestamp when the exchange started. |
| `data.exchange.updatedAt` | UTC timestamp of the latest exchange update. |
| `data.exchange.closedAt` | UTC timestamp when the exchange closed, when closed. |
| `data.exchange.turns[].round` | 1-based round number for this turn. |
| `data.exchange.turns[].role` | Turn role: question or answer. |
| `data.exchange.turns[].at` | UTC timestamp of this turn. |
| `data.exchange.turns[].sender.id` | Turn sender agent identifier. |
| `data.exchange.turns[].sender.name` | Turn sender display name. |
| `data.exchange.turns[].sender.program` | Turn sender program name. |
| `data.exchange.turns[].sender.project` | Turn sender project key. |
| `data.exchange.turns[].sender.ticket` | Turn sender ticket identifier. |
| `data.exchange.turns[].authority` | Literal turn authority label (always agent). |
| `data.exchange.turns[].text` | Redacted turn text. |
| `data.exchange.turns[].messageId` | Message identifier dispatched for this turn. |
| `data.sent.schema` | Message schema version. |
| `data.sent.id` | Unique message identifier. |
| `data.sent.at` | UTC send timestamp. |
| `data.sent.kind` | Message kind (attention). |
| `data.sent.target.type` | Target scope (agent). |
| `data.sent.target.value` | Target agent identifier. |
| `data.sent.sender.id` | Sender agent identifier. |
| `data.sent.sender.name` | Sender display name. |
| `data.sent.sender.program` | Sender program name. |
| `data.sent.sender.project` | Sender project key. |
| `data.sent.sender.ticket` | Sender ticket identifier. |
| `data.sent.authority` | Literal message authority label (always agent). |
| `data.sent.text` | Redacted dispatched message text. |
| `data.sent.ticket` | Ticket identifier the message refers to. |
| `data.sent.paths` | Optional paths the message refers to. |
| `data.sent.expiresAt` | Optional UTC expiry timestamp. |
| `data.delivery[].receiverId` | Target agent identifier or target label for the delivery outcome. |
| `data.delivery[].sessionId` | Managed session identifier that received a live push, when matched. |
| `data.delivery[].channel` | Delivery channel: session-host or store-pending. |
| `data.delivery[].status` | Delivery outcome status: delivered, already-delivered, failed, or store-pending. |
| `data.delivery[].via` | Channel recorded on the delivery receipt, when available. |
| `data.delivery[].deliveryMode` | Session delivery mode: immediate, mid_turn, or next_turn, when pushed. |
| `data.delivery[].interrupted` | Whether the live push interrupted an active turn. |
| `data.delivery[].paused` | Whether the session entered a timed pause. |
| `data.delivery[].pausedUntil` | UTC timestamp when the timed pause expires, when paused. |
| `data.delivery[].error` | Redacted error detail when live delivery failed or fell back to store-pending. |

### Answer of `filedo agents answer`

The same members as the answer of `filedo agents ask`.

### Answer of `filedo agents exchanges`

| Member | Meaning |
| --- | --- |
| `numbers.exchangeCount` | Number of matching Q&A exchanges returned. |
| `numbers.skippedFiles` | Number of unreadable or invalid exchange files skipped. |
| `data.status` | ok, not-configured, invalid, or unknown. |
| `data.skippedFiles` | Number of unreadable or invalid exchange files skipped. |
| `data.exchanges[].schema` | Exchange schema version. |
| `data.exchanges[].id` | Unique Q&A exchange identifier. |
| `data.exchanges[].ticket` | Ticket identifier the exchange is scoped to. |
| `data.exchanges[].initiator.id` | Initiating agent identifier. |
| `data.exchanges[].initiator.name` | Initiating agent display name. |
| `data.exchanges[].initiator.program` | Initiating agent program name. |
| `data.exchanges[].initiator.project` | Initiating agent project key. |
| `data.exchanges[].initiator.ticket` | Initiating agent ticket identifier. |
| `data.exchanges[].responderId` | Responding agent identifier. |
| `data.exchanges[].authority` | Literal exchange authority label (always agent). |
| `data.exchanges[].status` | Exchange state: open or closed. |
| `data.exchanges[].closeReason` | Reason the exchange closed (such as round-limit), when closed. |
| `data.exchanges[].maxRounds` | Maximum question/answer rounds allowed for this exchange. |
| `data.exchanges[].roundsUsed` | Number of completed question/answer rounds so far. |
| `data.exchanges[].createdAt` | UTC timestamp when the exchange started. |
| `data.exchanges[].updatedAt` | UTC timestamp of the latest exchange update. |
| `data.exchanges[].closedAt` | UTC timestamp when the exchange closed, when closed. |
| `data.exchanges[].turns[].round` | 1-based round number for this turn. |
| `data.exchanges[].turns[].role` | Turn role: question or answer. |
| `data.exchanges[].turns[].at` | UTC timestamp of this turn. |
| `data.exchanges[].turns[].sender.id` | Turn sender agent identifier. |
| `data.exchanges[].turns[].sender.name` | Turn sender display name. |
| `data.exchanges[].turns[].sender.program` | Turn sender program name. |
| `data.exchanges[].turns[].sender.project` | Turn sender project key. |
| `data.exchanges[].turns[].sender.ticket` | Turn sender ticket identifier. |
| `data.exchanges[].turns[].authority` | Literal turn authority label (always agent). |
| `data.exchanges[].turns[].text` | Redacted turn text. |
| `data.exchanges[].turns[].messageId` | Message identifier dispatched for this turn. |

### Answer of `filedo session start`

| Member | Meaning |
| --- | --- |
| `numbers.availableMB` | Available physical memory in MiB when a memory-floor refusal occurred. |
| `numbers.totalMB` | Total physical memory in MiB when a memory-floor refusal occurred. |
| `numbers.minFreeMemoryMB` | Configured minimum free physical memory floor in MiB when a memory-floor refusal occurred. |
| `data.status` | Outcome token: started when launched, or slot-full when a requested slot was at capacity. |
| `data.session.id` | Unique identifier of the started session. |
| `data.session.profile` | Name of the configured profile used to start the session. |
| `data.session.program` | Executable launched for the session. |
| `data.session.model` | Selected model name, when configured or overridden. |
| `data.session.cwd` | Working folder of the session process, when set. |
| `data.session.title` | Redacted display title of the session, when set. |
| `data.session.startedAt` | UTC start timestamp. |
| `data.session.lastOutputAt` | UTC timestamp of the most recent output, when present. |
| `data.session.lastOutputAgeSeconds` | Seconds since last output or start. |
| `data.session.state` | Session state: working, waiting_input, ended, or failed. |
| `data.session.exitCode` | Process exit code once ended, when available. |
| `data.session.stopReason` | Stop or exit reason token once ended, when available. |
| `data.session.parentSessionId` | Parent session identifier when started from another session. |
| `data.session.depth` | Nesting depth of the session (0 for top-level). |
| `data.session.slots` | Named slots held by the session, when any. |
| `data.session.logPath` | Path to the saved session output log file. |
| `data.session.agentId` | Optional agent identity attached to the session. |
| `data.session.project` | Optional project key attached to the session. |
| `data.session.ticket` | Optional ticket identifier attached to the session. |
| `data.session.paused` | Whether the session is currently paused by a timed pause signal. |
| `data.session.pausedUntil` | UTC timestamp when the active pause expires, when paused. |
| `data.session.pauseMsgId` | Message identifier that caused the active pause, when paused. |
| `data.session.pauseSender` | Sender label of the active pause message, when paused. |
| `data.slotFull.fullSlots[].name` | Name of a slot that prevented starting the session. |
| `data.slotFull.fullSlots[].limit` | Configured capacity limit of the full slot. |
| `data.slotFull.fullSlots[].used` | Number of units currently held in the full slot. |
| `data.slotFull.fullSlots[].holders[].sessionId` | Session identifier holding the full slot. |
| `data.slotFull.fullSlots[].holders[].profile` | Profile name of the holder session. |
| `data.slotFull.fullSlots[].holders[].title` | Redacted title of the holder session, when set. |
| `data.slotFull.fullSlots[].holders[].startedAt` | UTC start timestamp of the holder session. |
| `data.slotFull.waitedMs` | Milliseconds spent waiting for a free slot before timing out, when waited. |
| `data.slotFull.timedOut` | Whether the bounded wait expired while the slot stayed full. |
| `data.memoryFloor.status` | Memory floor check result: below-floor or unknown. |
| `data.memoryFloor.availableMB` | Available physical memory in MiB, when readable. |
| `data.memoryFloor.totalMB` | Total physical memory in MiB, when readable. |
| `data.memoryFloor.minFreeMemoryMB` | Configured minimum free physical memory floor in MiB. |
| `data.memoryFloor.reason` | Human-readable explanation of the memory-floor refusal. |

### Answer of `filedo session list`

| Member | Meaning |
| --- | --- |
| `numbers.sessionCount` | Number of sessions returned. |
| `data.hostRunning` | Whether the per-user resident session host is currently running. |
| `data.hostPid` | Process id of the running session host, when running. |
| `data.sessions[].id` | Unique identifier of the session. |
| `data.sessions[].profile` | Configured profile name. |
| `data.sessions[].program` | Executable launched for the session. |
| `data.sessions[].model` | Selected model name, when present. |
| `data.sessions[].cwd` | Working folder of the session, when present. |
| `data.sessions[].title` | Redacted display title, when present. |
| `data.sessions[].startedAt` | UTC start timestamp. |
| `data.sessions[].lastOutputAt` | UTC timestamp of the most recent output, when present. |
| `data.sessions[].lastOutputAgeSeconds` | Seconds since last output or start. |
| `data.sessions[].state` | Session state: working, waiting_input, ended, or failed. |
| `data.sessions[].exitCode` | Process exit code once ended, when available. |
| `data.sessions[].stopReason` | Stop or exit reason token once ended, when available. |
| `data.sessions[].parentSessionId` | Parent session identifier when nested. |
| `data.sessions[].depth` | Nesting depth of the session. |
| `data.sessions[].slots` | Named slots held by the session, when any. |
| `data.sessions[].logPath` | Path to the saved session output log file. |
| `data.sessions[].agentId` | Optional agent identity attached to the session. |
| `data.sessions[].project` | Optional project key attached to the session. |
| `data.sessions[].ticket` | Optional ticket identifier attached to the session. |
| `data.sessions[].paused` | Whether the session is currently paused by a timed pause signal. |
| `data.sessions[].pausedUntil` | UTC timestamp when the active pause expires, when paused. |
| `data.sessions[].pauseMsgId` | Message identifier that caused the active pause, when paused. |
| `data.sessions[].pauseSender` | Sender label of the active pause message, when paused. |

### Answer of `filedo session status`

| Member | Meaning |
| --- | --- |
| `numbers.messageCount` | Number of sender-attributed message records recorded for this session. |
| `data.session.id` | Unique identifier of the session. |
| `data.session.profile` | Configured profile name. |
| `data.session.program` | Executable launched for the session. |
| `data.session.model` | Selected model name, when present. |
| `data.session.cwd` | Working folder of the session, when present. |
| `data.session.title` | Redacted display title, when present. |
| `data.session.startedAt` | UTC start timestamp. |
| `data.session.lastOutputAt` | UTC timestamp of the most recent output, when present. |
| `data.session.lastOutputAgeSeconds` | Seconds since last output or start. |
| `data.session.state` | Session state: working, waiting_input, ended, or failed. |
| `data.session.exitCode` | Process exit code once ended, when available. |
| `data.session.stopReason` | Stop or exit reason token once ended, when available. |
| `data.session.parentSessionId` | Parent session identifier when nested. |
| `data.session.depth` | Nesting depth of the session. |
| `data.session.slots` | Named slots held by the session, when any. |
| `data.session.logPath` | Path to the saved session output log file. |
| `data.session.agentId` | Optional agent identity attached to the session. |
| `data.session.project` | Optional project key attached to the session. |
| `data.session.ticket` | Optional ticket identifier attached to the session. |
| `data.session.paused` | Whether the session is currently paused by a timed pause signal. |
| `data.session.pausedUntil` | UTC timestamp when the active pause expires, when paused. |
| `data.session.pauseMsgId` | Message identifier that caused the active pause, when paused. |
| `data.session.pauseSender` | Sender label of the active pause message, when paused. |
| `data.providerSessionId` | Redacted provider-reported session identifier, when available. |
| `data.messages[].sender` | Redacted sender label. |
| `data.messages[].senderRole` | Sender role: owner or agent. |
| `data.messages[].deliveryMode` | How the message was delivered: immediate, mid_turn, or next_turn. |
| `data.messages[].sentAt` | UTC timestamp when the message was sent. |

### Answer of `filedo session output`

| Member | Meaning |
| --- | --- |
| `numbers.bytes` | Number of bytes returned in this chunk. |
| `numbers.offset` | Starting byte offset of the read. |
| `numbers.nextOffset` | Byte offset to pass on the next read. |
| `numbers.totalSize` | Total saved output log size in bytes. |
| `data.id` | Session identifier. |
| `data.data` | Redacted output text chunk. |
| `data.offset` | Starting byte offset of the read. |
| `data.nextOffset` | Byte offset to pass on the next read. |
| `data.totalSize` | Total saved output log size in bytes. |
| `data.eof` | Whether the read reached the current end of the output log. |
| `data.done` | Whether the session has ended and all saved output has been read. |
| `data.state` | Session state when the host holds this session. |
| `data.logPath` | Path to the saved session output log file. |

### Answer of `filedo session message`

| Member | Meaning |
| --- | --- |
| `data.id` | Session identifier. |
| `data.state` | Session state after sending the message. |
| `data.record.sender` | Redacted sender label. |
| `data.record.senderRole` | Sender role: owner or agent (forced to agent inside agent sessions). |
| `data.record.deliveryMode` | How the message was delivered: immediate, mid_turn, or next_turn. |
| `data.record.sentAt` | UTC timestamp when the message was sent. |

### Answer of `filedo session interrupt`

| Member | Meaning |
| --- | --- |
| `data.id` | Session identifier. |
| `data.supported` | Whether the session protocol supports turn interruption. |
| `data.state` | Session state after the interrupt request. |

### Answer of `filedo session stop`

| Member | Meaning |
| --- | --- |
| `data.session.id` | Unique identifier of the stopped session. |
| `data.session.profile` | Configured profile name. |
| `data.session.program` | Executable launched for the session. |
| `data.session.model` | Selected model name, when present. |
| `data.session.cwd` | Working folder of the session, when present. |
| `data.session.title` | Redacted display title, when present. |
| `data.session.startedAt` | UTC start timestamp. |
| `data.session.lastOutputAt` | UTC timestamp of the most recent output, when present. |
| `data.session.lastOutputAgeSeconds` | Seconds since last output or start. |
| `data.session.state` | Final session state (ended or failed). |
| `data.session.exitCode` | Process exit code once ended, when available. |
| `data.session.stopReason` | Stop or exit reason token. |
| `data.session.parentSessionId` | Parent session identifier when nested. |
| `data.session.depth` | Nesting depth of the session. |
| `data.session.slots` | Named slots held by the session, when any. |
| `data.session.logPath` | Path to the saved session output log file. |
| `data.session.agentId` | Optional agent identity attached to the session. |
| `data.session.project` | Optional project key attached to the session. |
| `data.session.ticket` | Optional ticket identifier attached to the session. |
| `data.session.paused` | Whether the session is currently paused by a timed pause signal. |
| `data.session.pausedUntil` | UTC timestamp when the active pause expires, when paused. |
| `data.session.pauseMsgId` | Message identifier that caused the active pause, when paused. |
| `data.session.pauseSender` | Sender label of the active pause message, when paused. |

### Answer of `filedo session resources`

| Member | Meaning |
| --- | --- |
| `numbers.slotCount` | Number of configured named slots reported. |
| `numbers.slotsUsed` | Total number of slot units currently held across reported slots. |
| `numbers.deviceCount` | Number of devices returned. |
| `numbers.devicesConnected` | Number of devices currently connected. |
| `numbers.devicesInUse` | Number of devices currently marked in-use by a lease. |
| `data.hostRunning` | Whether the per-user resident session host is currently running. |
| `data.hostStatus` | Session host state: running, stopped, or unknown. |
| `data.hostPid` | Process id of the running session host, when running. |
| `data.hostError` | Redacted error message when session host state could not be read. |
| `data.memory.status` | Physical memory reading status: ok or unknown. |
| `data.memory.availableMB` | Available physical memory in MiB, when readable. |
| `data.memory.totalMB` | Total physical memory in MiB, when readable. |
| `data.memory.availableBytes` | Available physical memory in bytes, when readable. |
| `data.memory.totalBytes` | Total physical memory in bytes, when readable. |
| `data.memory.minFreeMemoryMB` | Configured minimum free physical memory floor in MiB. |
| `data.memory.error` | Redacted error message when physical memory could not be read. |
| `data.cpu.status` | CPU load reading status: ok or unknown. |
| `data.cpu.percent` | Host CPU utilization percentage, when readable. |
| `data.cpu.sampleMs` | Duration of the CPU sample window in milliseconds, when readable. |
| `data.cpu.error` | Redacted error message when CPU load could not be read. |
| `data.slotsStatus` | Slot snapshot status: ok or unknown. |
| `data.slotsError` | Redacted error message when slot settings or host slot state could not be read. |
| `data.slots[].name` | Configured slot name. |
| `data.slots[].limit` | Configured capacity limit of the slot. |
| `data.slots[].used` | Number of units currently held in the slot. |
| `data.slots[].free` | Number of units currently free in the slot. |
| `data.slots[].holders[].sessionId` | Session identifier holding the slot. |
| `data.slots[].holders[].profile` | Profile name of the holder session. |
| `data.slots[].holders[].title` | Redacted title of the holder session, when set. |
| `data.slots[].holders[].startedAt` | UTC start timestamp of the holder session. |
| `data.devicesStatus` | Device snapshot status: ok or unknown. |
| `data.devicesError` | Redacted error message when device status could not be read. |
| `data.leasesStatus` | Lease store read status: ok, not-configured, or unknown. |
| `data.adbStatus` | Android adb probe status: ok, not-found, timeout, error, skipped, or unknown. |
| `data.probeCached` | Whether device connectivity results were served from the short-lived shared cache. |
| `data.probeAgeMs` | Age of the device connectivity probe result in milliseconds. |
| `data.checkedAt` | UTC timestamp when device connectivity was last probed. |
| `data.devices[].name` | Device name or serial identifier. |
| `data.devices[].kind` | Device kind: windows or android. |
| `data.devices[].configured` | Whether the device is configured in cli-settings.json. |
| `data.devices[].ssh` | Configured SSH target for a windows device, when set. |
| `data.devices[].serial` | Android adb serial, when present. |
| `data.devices[].avd` | Configured Android virtual device name, when set. |
| `data.devices[].model` | Reported Android device model, when available. |
| `data.devices[].product` | Reported Android product name, when available. |
| `data.devices[].leaseKey` | Key used to match a read-only lease file, when present. |
| `data.devices[].connected` | Whether the device is currently connected. |
| `data.devices[].connectionState` | Connection state: connected, disconnected, offline, unauthorized, or unknown. |
| `data.devices[].checkedAt` | UTC timestamp when this device was probed. |
| `data.devices[].probeAgeMs` | Age of this device probe result in milliseconds. |
| `data.devices[].probeCached` | Whether this device connectivity state came from cache. |
| `data.devices[].use` | Read-only lease occupancy: free, in-use, or unknown. |
| `data.devices[].lease.id` | Lease file identifier. |
| `data.devices[].lease.sessionId` | Session identifier holding the lease, when recorded. |
| `data.devices[].lease.holder` | Holder label recorded in the lease, when present. |
| `data.devices[].lease.project` | Project key recorded in the lease, when present. |
| `data.devices[].lease.host` | Host recorded in the lease, when present. |
| `data.devices[].lease.pid` | Owner process id recorded in the lease, when present. |
| `data.devices[].lease.reason` | Reason recorded in the lease, when present. |
| `data.devices[].lease.claimedAt` | UTC timestamp when the lease was claimed. |
| `data.devices[].lease.lastSeenAt` | UTC timestamp when the lease was last refreshed. |
| `data.devices[].lease.lastActivityAt` | UTC timestamp of the latest recorded activity. |
| `data.devices[].lease.lastActivityAgeSeconds` | Seconds since the latest recorded activity. |
| `data.devices[].lease.ownerProcessAlive` | Read-only owner process liveness: yes, no, or unknown. |

### Answer of `filedo devices`

| Member | Meaning |
| --- | --- |
| `numbers.devices` | Number of devices returned. |
| `numbers.connected` | Number of devices currently connected. |
| `numbers.inUse` | Number of devices currently marked in-use by a lease. |
| `numbers.probeAgeMs` | Age of the device connectivity probe result in milliseconds. |
| `data.leasesStatus` | Lease store read status: ok, not-configured, or unknown. |
| `data.adbStatus` | Android adb probe status: ok, not-found, timeout, error, skipped, or unknown. |
| `data.probeCached` | Whether device connectivity results were served from the short-lived shared cache. |
| `data.probeAgeMs` | Age of the device connectivity probe result in milliseconds. |
| `data.checkedAt` | UTC timestamp when device connectivity was last probed. |
| `data.devices[].name` | Device name or serial identifier. |
| `data.devices[].kind` | Device kind: windows or android. |
| `data.devices[].configured` | Whether the device is configured in cli-settings.json. |
| `data.devices[].ssh` | Configured SSH target for a windows device, when set. |
| `data.devices[].serial` | Android adb serial, when present. |
| `data.devices[].avd` | Configured Android virtual device name, when set. |
| `data.devices[].model` | Reported Android device model, when available. |
| `data.devices[].product` | Reported Android product name, when available. |
| `data.devices[].leaseKey` | Key used to match a read-only lease file, when present. |
| `data.devices[].connected` | Whether the device is currently connected. |
| `data.devices[].connectionState` | Connection state: connected, disconnected, offline, unauthorized, or unknown. |
| `data.devices[].checkedAt` | UTC timestamp when this device was probed. |
| `data.devices[].probeAgeMs` | Age of this device probe result in milliseconds. |
| `data.devices[].probeCached` | Whether this device connectivity state came from cache. |
| `data.devices[].use` | Read-only lease occupancy: free, in-use, or unknown. |
| `data.devices[].lease.id` | Lease file identifier. |
| `data.devices[].lease.sessionId` | Session identifier holding the lease, when recorded. |
| `data.devices[].lease.holder` | Holder label recorded in the lease, when present. |
| `data.devices[].lease.project` | Project key recorded in the lease, when present. |
| `data.devices[].lease.host` | Host recorded in the lease, when present. |
| `data.devices[].lease.pid` | Owner process id recorded in the lease, when present. |
| `data.devices[].lease.reason` | Reason recorded in the lease, when present. |
| `data.devices[].lease.claimedAt` | UTC timestamp when the lease was claimed. |
| `data.devices[].lease.lastSeenAt` | UTC timestamp when the lease was last refreshed. |
| `data.devices[].lease.lastActivityAt` | UTC timestamp of the latest recorded activity. |
| `data.devices[].lease.lastActivityAgeSeconds` | Seconds since the latest recorded activity. |
| `data.devices[].lease.ownerProcessAlive` | Read-only owner process liveness: yes, no, or unknown. |

### Answer of `filedo devices claim`

| Member | Meaning |
| --- | --- |
| `numbers.claimed` | Number of target keys held by the caller after the claim. |
| `numbers.created` | Number of new lease files created by this call. |
| `numbers.alreadyMine` | Number of requested keys already owned by the caller. |
| `numbers.busy` | Number of busy holders reported when the claim did not win. |
| `numbers.swept` | Number of dead or stale leases removed before claiming. |
| `data.outcome` | Claim outcome: claimed, already-mine, or busy. |
| `data.claimed` | Whether the caller holds the requested lease(s) after the call. |
| `data.identity.sessionId` | Resolved owning session identifier. |
| `data.identity.holder` | Optional sub-owner holder label. |
| `data.identity.project` | Project key recorded on created leases. |
| `data.identity.host` | Machine hostname recorded on created leases. |
| `data.identity.pid` | Writer process identifier. |
| `data.identity.ownerPid` | Persistent owning process identifier, when resolved or supplied. |
| `data.identity.ownerPidStartTicks` | Windows FILETIME start ticks for ownerPid, when available. |
| `data.identity.transcriptPath` | Optional transcript path recorded on created leases. |
| `data.identity.reason` | Reason recorded on created leases. |
| `data.keys` | Lease keys claimed or already owned by the caller. |
| `data.created` | Lease keys newly created by this call. |
| `data.alreadyMine` | Requested keys already owned by the caller. |
| `data.busy[].key` | Requested lease key that could not be claimed. |
| `data.busy[].existingId` | Existing lease identifier stored in the blocking file. |
| `data.busy[].sessionId` | Owning session identifier of the blocking lease. |
| `data.busy[].holder` | Holder label of the blocking lease, when present. |
| `data.busy[].project` | Project key of the blocking lease, when present. |
| `data.busy[].host` | Host name of the blocking lease, when present. |
| `data.busy[].reason` | Reason text recorded in the blocking lease, when present. |
| `data.busy[].claimedAt` | Claim creation time in Unix epoch milliseconds. |
| `data.busy[].lastSeenAt` | Last heartbeat time in Unix epoch milliseconds. |
| `data.busy[].lastActivityAgeSeconds` | Seconds since the last recorded activity. |
| `data.busy[].message` | Human-readable description of the blocking holder. |
| `data.swept` | Identifiers or filenames removed by the pre-claim sweep. |

### Answer of `filedo devices release`

| Member | Meaning |
| --- | --- |
| `numbers.released` | Number of leases released. |
| `numbers.absent` | Number of requested leases that were already absent. |
| `numbers.refused` | Number of requested leases refused due to ownership mismatch or owner-hold. |
| `data.outcome` | Release outcome: released, absent, or refused. |
| `data.released` | Lease keys released by this call. |
| `data.absent` | Requested lease keys that were not present. |
| `data.refused[].key` | Requested lease key whose release was refused. |
| `data.refused[].existingId` | Existing lease identifier stored in the blocking file. |
| `data.refused[].sessionId` | Owning session identifier of the blocking lease. |
| `data.refused[].holder` | Holder label of the blocking lease, when present. |
| `data.refused[].project` | Project key of the blocking lease, when present. |
| `data.refused[].host` | Host name of the blocking lease, when present. |
| `data.refused[].reason` | Reason text recorded in the blocking lease, when present. |
| `data.refused[].claimedAt` | Claim creation time in Unix epoch milliseconds. |
| `data.refused[].lastSeenAt` | Last heartbeat time in Unix epoch milliseconds. |
| `data.refused[].lastActivityAgeSeconds` | Seconds since the last recorded activity. |
| `data.refused[].message` | Human-readable reason why release was refused. |

### Answer of `filedo devices renew`

| Member | Meaning |
| --- | --- |
| `numbers.renewed` | Number of owned leases whose lastSeenAt was refreshed. |
| `numbers.absent` | Number of requested leases that were absent. |
| `numbers.refused` | Number of requested leases refused due to ownership mismatch or owner-hold. |
| `data.outcome` | Renew outcome: renewed, absent, or refused. |
| `data.renewed` | Lease keys refreshed by this call. |
| `data.absent` | Requested lease keys that were not present. |
| `data.refused[].key` | Requested lease key whose renewal was refused. |
| `data.refused[].existingId` | Existing lease identifier stored in the blocking file. |
| `data.refused[].sessionId` | Owning session identifier of the blocking lease. |
| `data.refused[].holder` | Holder label of the blocking lease, when present. |
| `data.refused[].project` | Project key of the blocking lease, when present. |
| `data.refused[].host` | Host name of the blocking lease, when present. |
| `data.refused[].reason` | Reason text recorded in the blocking lease, when present. |
| `data.refused[].claimedAt` | Claim creation time in Unix epoch milliseconds. |
| `data.refused[].lastSeenAt` | Last heartbeat time in Unix epoch milliseconds. |
| `data.refused[].lastActivityAgeSeconds` | Seconds since the last recorded activity. |
| `data.refused[].message` | Human-readable reason why renewal was refused. |

### Answer of `filedo devices sweep`

| Member | Meaning |
| --- | --- |
| `numbers.removed` | Number of dead, stale, or old corrupt lease files removed. |
| `numbers.kept` | Number of lease files preserved. |
| `numbers.skippedUnknown` | Number of unknown-schema lease files skipped untouched. |
| `data.outcome` | Sweep outcome token: swept. |
| `data.removed[].file` | Filename removed from the lease directory. |
| `data.removed[].id` | Lease identifier removed, when parsed. |
| `data.removed[].reason` | Why the file was removed (owner-dead, owner-pid-reused, legacy-dead-owner, session-stale, lease-ceiling, or corrupt). |
| `data.kept` | Number of lease files preserved. |
| `data.skippedUnknown` | Number of unknown-schema lease files skipped untouched. |

### Answer of `filedo receipt verify`

| Member | Meaning |
| --- | --- |
| `numbers.totalItems` | Items listed in the receipt. |
| `numbers.checkedFiles` | Files checked on disk (--check-files). |
| `numbers.matchedFiles` | Files that match the receipt. |
| `numbers.mismatchedFiles` | Files that differ from it. |
| `numbers.missingFiles` | Files that are gone. |
| `numbers.skippedDeleted` | Items the run deleted, not checked. |
| `numbers.skippedHidden` | Items with a hidden path, not checked. |
| `numbers.skippedNonOk` | Items that did not succeed, not checked. |
| `data.receiptPath` | The receipt file. |
| `data.checkFiles` | True when files on disk were to be checked. |
| `data.integrityValid` | True when the receipt's seal matches its content. |
| `data.expectedDigest` | The digest written in the receipt, when it does not match. |
| `data.actualDigest` | The digest of its content, when it does not match. |
| `data.receiptDigest` | The digest of the receipt. |
| `data.receiptCommand` | The command the receipt records. |
| `data.receiptVerdict` | Its verdict. |
| `data.receiptExitCode` | Its exit code. |
| `data.receiptFiledoVersion` | The FileDO version that wrote it. |
| `data.receiptStartedAt` | When that run started. |
| `data.receiptFinishedAt` | When it finished. |
| `data.mismatches[].path` | A file that differs or is missing. |
| `data.mismatches[].kind` | missing or mismatch. |
| `data.mismatches[].reason` | What differs. |
| `data.mismatches[].expectedSize` | Size in the receipt. |
| `data.mismatches[].actualSize` | Size on disk. |
| `data.mismatches[].expectedSha256` | SHA-256 in the receipt. |
| `data.mismatches[].actualSha256` | SHA-256 on disk. |

### Answer of `filedo hist`

| Member | Meaning |
| --- | --- |
| `numbers.count` | Runs in the answer. |
| `numbers.total` | Runs recorded. |
| `data.entries[].timestamp` | When the run started. |
| `data.entries[].command` | The command. |
| `data.entries[].target` | What it worked on. |
| `data.entries[].operation` | The operation. |
| `data.entries[].targetKind` | Kind of the target. |
| `data.entries[].fullCommand` | The full command line. |
| `data.entries[].parameters` | Parameters of the run; the names depend on the command. |
| `data.entries[].results` | Results of the run; the names depend on the command. |
| `data.entries[].resultSummary` | One line saying what happened. |
| `data.entries[].duration` | How long it took. |
| `data.entries[].elapsedMs` | The same in milliseconds. |
| `data.entries[].artifacts` | Files the run wrote, by name. |
| `data.entries[].undo` | How to undo the run. |
| `data.entries[].detailFile` | A file with the full details. |

The member names below `data.entries[].parameters` come from the run itself.

The member names below `data.entries[].results` come from the run itself.

The member names below `data.entries[].artifacts` come from the run itself.

The member names below `data.entries[].undo` come from the run itself.

### Answer of `filedo data append`

| Member | Meaning |
| --- | --- |
| `numbers.appended` | Records appended. |
| `numbers.bytesWritten` | Size of the appended records in bytes, without line ends. |
| `data.path` | The JSONL file. |
| `data.format` | The format, jsonl. |
| `data.appended` | Records appended. |
| `data.source` | Where the records came from. |
| `data.bytesWritten` | Size of the appended records in bytes, without line ends. |

### Answer of `filedo data patch`

| Member | Meaning |
| --- | --- |
| `numbers.opsApplied` | Operations applied. |
| `numbers.origBytes` | Size before, in bytes. |
| `numbers.newBytes` | Size after, in bytes. |
| `numbers.changed` | 1 when the file changes, else 0. |
| `numbers.runId` | The undo run of the change. |
| `data.runId` | The undo run of this change. |
| `data.undoable` | True when the change can be undone. |
| `data.storage` | Where undo keeps what it needs: in-place, recycle-bin or none. |
| `data.path` | The file. |
| `data.format` | Its format. |
| `data.encoding` | Its text encoding. |
| `data.bom` | True when it starts with a byte order mark. |
| `data.opsApplied` | Operations applied. |
| `data.origBytes` | Size before, in bytes. |
| `data.newBytes` | Size after, in bytes. |
| `data.dryRun` | True for a dry run. |
| `data.changed` | True when the file changes. |
| `data.diff` | The change as a unified diff. |
| `data.hunks[].OrigStart` | Dry run: first line of a changed block, before. |
| `data.hunks[].OrigCount` | Lines of that block, before. |
| `data.hunks[].NewStart` | First line of that block, after. |
| `data.hunks[].NewCount` | Lines of that block, after. |
| `data.hunks[].Lines[]` | The lines, each starting with a space, - or +. |
| `data.missingSegment` | The part of the field path that does not exist. |
| `data.available[]` | Names that do exist at that place. |

### Answer of `filedo query system`

| Member | Meaning |
| --- | --- |
| `data.osVersion` | Windows version and build number. |
| `data.osCaption` | Product name of Windows. |
| `data.editionId` | Windows edition identifier, such as Professional. |
| `data.installationType` | Windows installation type, such as Client or Server Core. |
| `data.ubr` | Windows update build revision (UBR). |
| `data.logicalProcessors` | Logical processors. |
| `data.uptimeSeconds` | Time since start, in seconds. |
| `data.architecture` | Native processor architecture, such as x64 or arm64. |
| `data.totalPhysicalBytes` | Physical memory, in bytes. |
| `data.availablePhysicalBytes` | Physical memory available, in bytes. |
| `data.processorName` | Processor name. |
| `data.physicalCores` | Physical processor cores. |
| `data.baseClockMHz` | Base clock of the processor, in MHz. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query cpu`

| Member | Meaning |
| --- | --- |
| `data.percent` | Processor use in percent. |
| `data.sampleMs` | The sample time, in milliseconds. |
| `data.processorName` | Processor name. |
| `data.physicalCores` | Physical processor cores. |
| `data.baseClockMHz` | Base clock of the processor, in MHz. |

### Answer of `filedo query firmware`

| Member | Meaning |
| --- | --- |
| `data.boardVendor` | Motherboard vendor. |
| `data.boardModel` | Motherboard model. |
| `data.boardVersion` | Motherboard version. |
| `data.biosVendor` | BIOS vendor. |
| `data.biosVersion` | BIOS version. |
| `data.biosReleaseDate` | BIOS release date, as yyyy-mm-dd when Windows gives a date. |
| `data.microcodeRevision` | Processor microcode revision, in hex. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query memory`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Processes running. |
| `numbers.matched` | Entries in the ranking. |
| `data.memory.totalPhysicalBytes` | Physical memory, in bytes. |
| `data.memory.availablePhysicalBytes` | Physical memory available, in bytes. |
| `data.memory.loadPercent` | Physical memory in use, in percent. |
| `data.memory.commitTotalBytes` | Committed memory, in bytes. |
| `data.memory.commitLimitBytes` | The commit limit, in bytes. |
| `data.memory.commitAvailableBytes` | Memory that can still be committed, in bytes. |
| `data.memory.commitPeakBytes` | Highest committed memory, in bytes. |
| `data.memory.kernelPagedBytes` | Paged kernel pool, in bytes. |
| `data.memory.kernelNonPagedBytes` | Non-paged kernel pool, in bytes. |
| `data.memory.systemCacheBytes` | System cache, in bytes. |
| `data.memory.processCount` | Processes running. |
| `data.memory.threadCount` | Threads. |
| `data.memory.handleCount` | Open handles. |
| `data.memory.pageFiles[].path` | Path of the page file. |
| `data.memory.pageFiles[].sizeBytes` | Its size, in bytes. |
| `data.memory.pageFiles[].inUseBytes` | Its part in use, in bytes. |
| `data.memory.pageFiles[].peakBytes` | Its highest use, in bytes. |
| `data.memory.pageFileTotals.sizeBytes` | Size of all page files, in bytes. |
| `data.memory.pageFileTotals.inUseBytes` | Use of all page files, in bytes. |
| `data.memory.pageFileTotals.peakBytes` | Highest use of all page files, in bytes. |
| `data.top.metric` | What the ranking goes by, with --top. |
| `data.top.grouped` | True when processes of one name are summed. |
| `data.top.tree` | True when a process tree is summed. |
| `data.top.sampleMs` | The processor sample time. |
| `data.top.totalProcesses` | Processes seen. |
| `data.top.entries[].name` | Program name. |
| `data.top.entries[].count` | Processes in the entry. |
| `data.top.entries[].pid` | Process id, for one process. |
| `data.top.entries[].pids` | Their process ids. |
| `data.top.entries[].workingSetBytes` | Working set. |
| `data.top.entries[].privateWorkingSetBytes` | Private working set, as Task Manager shows memory. |
| `data.top.entries[].cpuPercent` | Processor use in percent. |
| `data.top.entries[].startedAt` | When it started. |
| `data.top.entries[].startTicks` | Exact start time, in .NET UTC ticks. |
| `data.top.entries[].parentPid` | Parent process id. |
| `data.top.entries[].parentName` | Parent name. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query ports`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Sockets found before --name. |
| `numbers.matched` | Entries in the answer. |
| `data.ports[].protocol` | tcp or udp. |
| `data.ports[].localAddress` | Local address. |
| `data.ports[].localPort` | Local port. |
| `data.ports[].remoteAddress` | Address of the other end. |
| `data.ports[].remotePort` | Port of the other end. |
| `data.ports[].state` | TCP state: LISTEN, ESTABLISHED, CLOSE_WAIT, BOUND and so on (PowerShell's Listen, Established, CloseWait, Bound). |
| `data.ports[].pid` | Process id of the owner. |
| `data.ports[].name` | Program name of the owner. |
| `data.ports[].path` | Path of its program file. |
| `data.ports[].commandLine` | Its command line. |
| `data.ports[].detailsRefused` | True when Windows refused the details. |
| `data.freePort` | The free port found, with --free. |
| `data.protocol` | Protocol of the free port, with --free. |
| `data.host` | Address the free port was checked on, with --free. |

### Answer of `filedo query adapters`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Adapters in the answer. |
| `numbers.matched` | Adapters in the answer. |
| `data.adapters[].name` | Adapter name. |
| `data.adapters[].description` | Adapter description. |
| `data.adapters[].status` | Whether it is up, down or in another state. |
| `data.adapters[].type` | Kind of adapter. |
| `data.adapters[].mac` | Hardware address. |
| `data.adapters[].mtu` | Largest packet size, in bytes. |
| `data.adapters[].ipv4` | IPv4 addresses. |
| `data.adapters[].ipv6` | IPv6 addresses. |
| `data.adapters[].gateways` | Gateway addresses. |
| `data.adapters[].dnsServers` | DNS server addresses. |
| `data.adapters[].isLoopback` | True for the loopback adapter. |
| `data.adapters[].isUp` | True when the adapter is up. |

### Answer of `filedo query neighbors`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Entries in the operating system neighbor table. |
| `numbers.matched` | Entries in the answer after any IP filter. |
| `data.neighbors[].address` | IPv4 or IPv6 neighbor address. |
| `data.neighbors[].family` | Address family, ipv4 or ipv6. |
| `data.neighbors[].mac` | Hardware (MAC) address, when known. |
| `data.neighbors[].state` | Neighbor state such as reachable, stale, incomplete or permanent. |
| `data.neighbors[].interface` | Network interface alias or description. |
| `data.neighbors[].interfaceIndex` | Numeric interface index. |
| `data.neighbors[].isRouter` | True when the neighbor is flagged as a router. |
| `data.neighbors[].isUnreachable` | True when the neighbor is flagged as unreachable. |

### Answer of `filedo query dns`

| Member | Meaning |
| --- | --- |
| `data.dns.host` | The host or address asked. |
| `data.dns.recordType` | The record type asked. |
| `data.dns.a` | IPv4 addresses. |
| `data.dns.aaaa` | IPv6 addresses. |
| `data.dns.cname` | Canonical name. |
| `data.dns.mx` | Mail servers. |
| `data.dns.ns` | Name servers. |
| `data.dns.txt` | Text records. |
| `data.dns.ptr` | Names of the address. |
| `data.dns.primaryPtr` | Primary name returned by the system reverse lookup. |
| `data.dns.unanswered[]` | Record types of `all` for which no answer came in time. |
| `data.dns.elapsedMs` | How long the lookup took, in milliseconds. |
| `data.dns.error` | Why the lookup failed. |

### Answer of `filedo query drives`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Drives listed. |
| `numbers.matched` | Drives listed. |
| `numbers.ready` | Drives that are ready. |
| `data.drives[].root` | Drive root, such as C:\. |
| `data.drives[].type` | fixed, removable, optical, ramdisk or unknown. |
| `data.drives[].status` | ready, no-media or unavailable. |
| `data.drives[].volumeName` | Volume label. |
| `data.drives[].fileSystem` | File system. |
| `data.drives[].totalBytes` | Size of the volume, in bytes. |
| `data.drives[].freeBytes` | Free space, in bytes. |
| `data.drives[].availableBytes` | Free space this user may use, in bytes. |
| `data.drives[].usagePercent` | Space in use, in percent. |
| `data.drives[].message` | Why the drive could not be read. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query devices`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Devices present. |
| `numbers.matched` | Devices in the answer. |
| `numbers.problems` | Listed devices with a problem. |
| `data.devices[].name` | Device name. |
| `data.devices[].class` | Device class. |
| `data.devices[].instanceId` | Device instance id. |
| `data.devices[].hardwareIds` | Hardware ids. |
| `data.devices[].location` | Where it is connected. |
| `data.devices[].status` | ok, problem or unknown. |
| `data.devices[].problemCode` | Device Manager problem code. |
| `data.devices[].problem` | What the problem code means. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query git`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Commits in the answer. |
| `numbers.matched` | Commits in the answer. |
| `data.gitStatus` | history, no-history, missing-git or not-worktree. |
| `data.path` | Full path of the file. |
| `data.repoRoot` | Top folder of the worktree. |
| `data.branch` | Checked-out branch. |
| `data.dirty` | True when the file has uncommitted changes. Omitted when unknown. |
| `data.dirtyReason` | When dirty is unknown: repository-filter, config-unavailable or status-failed. |
| `data.commits[].hash` | Commit id. |
| `data.commits[].committedAt` | When it was committed. |
| `data.commits[].subject` | First line of the message. |

### Answer of `filedo query vm`

| Member | Meaning |
| --- | --- |
| `numbers.guests` | Guests in the answer. |
| `data.guests[].name` | Guest name. |
| `data.guests[].id` | Guest id. |
| `data.guests[].state` | State as Hyper-V names it. |
| `data.guests[].uptimeSeconds` | Running time, in seconds. |
| `data.guests[].memoryBytes` | Assigned memory, in bytes. |
| `data.guests[].processorCount` | Virtual processors. |
| `data.guests[].generation` | Guest generation. |
| `data.guests[].addresses` | Network addresses. |
| `data.guests[].disks` | Disk files the guest uses. |

### Answer of `filedo query past`

| Member | Meaning |
| --- | --- |
| `numbers.matched` | Entries that matched, before --limit. |
| `numbers.gaps` | Periods that were not watched. |
| `numbers.damaged` | Damaged history lines skipped. |
| `data.topic` | processes, load or folders. |
| `data.from` | Start of the asked period. |
| `data.to` | End of the asked period. |
| `data.asOf` | How fresh the history is. |
| `data.keptFrom` | The oldest time history is kept from. |
| `data.matched` | Entries that matched, before --limit. |
| `data.damaged` | Damaged history lines skipped. |
| `data.gaps[].from` | Start of the unwatched period. |
| `data.gaps[].to` | Its end. |
| `data.gaps[].reason` | Token of why it was not watched. |
| `data.gaps[].description` | The reason in words. |
| `data.gaps[].vol` | The volume concerned. |
| `data.rows[].pid` | processes: process id. |
| `data.rows[].start` | processes: when it started. |
| `data.rows[].end` | processes: when it ended. |
| `data.rows[].ppid` | processes: parent process id. |
| `data.rows[].pname` | processes: parent name. |
| `data.rows[].pstart` | processes: when the parent started. |
| `data.rows[].name` | processes: program name. |
| `data.rows[].cmd` | processes: command line, secrets masked. |
| `data.rows[].cut` | processes: true when the command line was cut. |
| `data.rows[].code` | processes: exit code. |
| `data.rows[].state` | processes: whether it still runs or has ended. |
| `data.rows[].path` | folders: folder path. |
| `data.rows[].created` | folders: entries created. |
| `data.rows[].deleted` | folders: entries deleted. |
| `data.rows[].changed` | folders: entries changed. |
| `data.rows[].movedIn` | folders: entries moved in. |
| `data.rows[].movedOut` | folders: entries moved out. |
| `data.rows[].bytes` | folders: change of size, in bytes. |
| `data.stepSeconds` | load: length of one step, in seconds. |
| `data.memTotal` | load: physical memory, in bytes. |
| `data.commitLimit` | load: commit limit, in bytes. |
| `data.hidden` | folders: rows left out by --limit. |
| `data.steps[].from` | load: start of the step. |
| `data.steps[].to` | load: end of the step. |
| `data.steps[].samples` | load: samples in the step. |
| `data.steps[].cpuMean` | load: average processor use in percent. |
| `data.steps[].cpuHigh` | load: highest processor use in percent. |
| `data.steps[].memAvailMin` | load: lowest available memory, in bytes. |
| `data.steps[].commitHigh` | load: highest commit, in bytes. |
| `data.steps[].topMemory[].pid` | load: process id. |
| `data.steps[].topMemory[].start` | load: when it started. |
| `data.steps[].topMemory[].name` | load: program name. |
| `data.steps[].topMemory[].private` | load: private memory, in bytes. |
| `data.steps[].topMemory[].ws` | load: working set, in bytes. |
| `data.steps[].topMemory[].cpu` | load: processor use in percent. |
| `data.steps[].topCPU[].pid` | load: process id. |
| `data.steps[].topCPU[].start` | load: when it started. |
| `data.steps[].topCPU[].name` | load: program name. |
| `data.steps[].topCPU[].private` | load: private memory, in bytes. |
| `data.steps[].topCPU[].ws` | load: working set, in bytes. |
| `data.steps[].topCPU[].cpu` | load: processor use in percent. |
| `data.peak[].pid` | load: process id. |
| `data.peak[].start` | load: when it started. |
| `data.peak[].name` | load: program name. |
| `data.peak[].private` | load: highest private memory, in bytes. |
| `data.peak[].ws` | load: working set, in bytes. |
| `data.peak[].at` | load: when the peak was. |
| `data.grew[].pid` | load: process id. |
| `data.grew[].start` | load: when it started. |
| `data.grew[].name` | load: program name. |
| `data.grew[].startMem` | load: memory at the start, in bytes. |
| `data.grew[].peakMem` | load: highest memory, in bytes. |
| `data.grew[].grewBytes` | load: growth, in bytes. |
| `data.grew[].at` | load: when the peak was. |
| `data.total.created` | folders: entries created, all folders. |
| `data.total.deleted` | folders: entries deleted. |
| `data.total.changed` | folders: entries changed. |
| `data.total.movedIn` | folders: entries moved in. |
| `data.total.movedOut` | folders: entries moved out. |
| `data.total.bytes` | folders: change of size, in bytes. |

### Answer of `filedo query path`

| Member | Meaning |
| --- | --- |
| `numbers.matched` | Files found for the program name. |
| `numbers.folders` | Folders on the search path. |
| `numbers.broken` | Folders that are not usable. |
| `data.folders[].position` | Place on the search path, from 1. |
| `data.folders[].folder` | The folder as the search path names it. |
| `data.folders[].state` | ok, missing, not-a-folder or unreadable. |
| `data.folders[].source` | machine, user or process. |
| `data.folders[].duplicateOf` | Position of the same folder earlier on the path. |
| `data.folders[].message` | Why the folder could not be read. |
| `data.brokenFolders[].position` | Place on the search path, from 1. |
| `data.brokenFolders[].folder` | The folder as the search path names it. |
| `data.brokenFolders[].state` | ok, missing, not-a-folder or unreadable. |
| `data.brokenFolders[].source` | machine, user or process. |
| `data.brokenFolders[].duplicateOf` | Position of the same folder earlier on the path. |
| `data.brokenFolders[].message` | Why the folder could not be read. |
| `data.name` | The program name asked. |
| `data.matches[].path` | Full path of the file. |
| `data.matches[].position` | Position of its folder. |
| `data.matches[].wins` | True for the file that runs. |
| `data.matches[].sizeBytes` | File size, in bytes. |
| `data.matches[].modifiedAt` | When it was changed. |
| `data.matches[].appAlias` | True for a Store app alias. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query certificates`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Certificates in the store. |
| `numbers.matched` | Certificates in the answer. |
| `data.scope` | user or machine. |
| `data.store` | The store that was read. |
| `data.certificates[].subject` | Who the certificate names. |
| `data.certificates[].issuer` | Who signed it. |
| `data.certificates[].thumbprint` | SHA-1 of the certificate, as Windows shows it. |
| `data.certificates[].notBefore` | Valid from (UTC). |
| `data.certificates[].notAfter` | Valid until (UTC). |
| `data.certificates[].expired` | True when the validity has ended. |
| `data.certificates[].message` | Why the certificate could not be decoded. |

### Answer of `filedo query env`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Variables in the scope. |
| `numbers.matched` | Variables in the answer. |
| `numbers.masked` | Values hidden as secrets. |
| `data.scope` | process, user or machine. |
| `data.variables[].name` | Variable name. |
| `data.variables[].value` | Its value, *** when masked. |
| `data.variables[].masked` | True when the value was hidden. |

### Answer of `filedo query apps`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Apps read. |
| `numbers.matched` | Apps in the answer. |
| `data.apps[].name` | App name. |
| `data.apps[].version` | Version. |
| `data.apps[].publisher` | Publisher. |
| `data.apps[].scope` | machine or user. |
| `data.apps[].source` | desktop, store, winget, scoop or chocolatey. |
| `data.apps[].id` | Identifier in its source. |
| `data.apps[].installedOn` | Install date. |
| `data.apps[].location` | Install folder. |
| `data.apps[].productCode` | MSI product code, with --all-entries. |
| `data.apps[].hidden` | True for an entry that is left out without --all-entries. |
| `data.sources[].source` | The list read. |
| `data.sources[].status` | read, absent or unreadable. |
| `data.sources[].found` | Apps found in it. |
| `data.sources[].message` | Why it could not be read. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query registry`

| Member | Meaning |
| --- | --- |
| `numbers.values` | Values of the key. |
| `numbers.subkeys` | Subkeys of the key. |
| `data.key` | The key asked. |
| `data.status` | found, not-found, access-denied or unreadable. |
| `data.subkeys` | Names of the subkeys. |
| `data.truncated` | True when --limit cut a list. |
| `data.values[].name` | Value name, (Default) for the unnamed one. |
| `data.values[].type` | Registry type. |
| `data.values[].value` | Text, number, list of texts or bytes in hex. |
| `data.values[].masked` | True when a secret was hidden. |
| `data.values[].sizeBytes` | Size of the stored value, in bytes. |
| `data.values[].truncated` | True when the value was cut. |
| `data.values[].error` | Why the value could not be read. |
| `data.tree[].key` | With --recurse, a key below the asked one. |
| `data.tree[].values` | Values of that key. |
| `data.tree[].values[].name` | Value name, (Default) for the unnamed one. |
| `data.tree[].values[].type` | Registry type. |
| `data.tree[].values[].value` | Text, number, list of texts or bytes in hex. |
| `data.tree[].values[].masked` | True when a secret was hidden. |
| `data.tree[].values[].sizeBytes` | Size of the stored value, in bytes. |
| `data.tree[].values[].truncated` | True when the value was cut. |
| `data.tree[].values[].error` | Why the value could not be read. |
| `data.tree[].error` | Why the key could not be read. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo query services`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Services on this computer. |
| `numbers.matched` | Services in the answer. |
| `numbers.refused` | Listed services whose details were refused. |
| `data.services[].name` | Service name. |
| `data.services[].displayName` | Display name. |
| `data.services[].state` | Current state. |
| `data.services[].startup` | automatic, automatic-delayed, manual or disabled. |
| `data.services[].pid` | Process id when it runs. |
| `data.services[].win32ExitCode` | Last Win32 exit code (0 when running or stopped cleanly, 1066 when service-specific). |
| `data.services[].serviceSpecificExitCode` | Service-specific exit code when win32ExitCode is 1066. |
| `data.services[].executable` | Program it starts. |
| `data.services[].account` | Account it runs as. |
| `data.services[].detailsRefused` | True when Windows refused the details. |
| `data.services[].error` | Why the details could not be read. |

### Answer of `filedo query tasks`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Tasks seen. |
| `numbers.matched` | Tasks in the answer. |
| `data.tasks[].name` | Task name. |
| `data.tasks[].path` | Folder and name. |
| `data.tasks[].state` | unknown, disabled, queued, ready or running. |
| `data.tasks[].enabled` | True when the task is enabled. |
| `data.tasks[].lastRunAt` | Last run; absent when it never ran. |
| `data.tasks[].lastResult` | Result code of the last run. |
| `data.tasks[].lastResultCode` | The same code in hex. |
| `data.tasks[].nextRunAt` | Next planned run. |
| `data.tasks[].missedRuns` | Missed runs. |
| `data.tasks[].error` | Why some facts could not be read. |
| `data.elevated` | True when run with administrator rights. |
| `data.unreadableFolders` | Task folders that could not be read. |
| `data.incomplete` | True when something could not be read. |

### Answer of `filedo task register`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview; only path, name, xml and, with --replace, replaces come with it. |
| `data.path` | Folder and name. |
| `data.name` | Task name. |
| `data.replaces` | True when an existing task was, or would be, replaced. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.state` | unknown, disabled, queued, ready or running. |
| `data.enabled` | True when the task is enabled. |
| `data.lastRunAt` | Last run; absent when it never ran. |
| `data.lastResult` | Result code of the last run; a task that never ran reports the Windows never-run code (267011). |
| `data.lastResultCode` | The same code in hex (0x00041303 when it never ran). |
| `data.nextRunAt` | Next planned run. |
| `data.missedRuns` | Missed runs. |
| `data.xml` | Registration XML, from the Task element. |
| `data.actions[].kind` | program, com, email or message. |
| `data.actions[].program` | Program it starts. |
| `data.actions[].arguments` | Arguments of the program. |
| `data.actions[].workingFolder` | Folder it starts in. |
| `data.triggers[].kind` | once, daily, weekly, monthly, monthly-weekday, logon, boot, event, idle, registration, session-change or custom. |
| `data.triggers[].start` | Start boundary as the task holds it. |
| `data.triggers[].days` | Weekdays of a weekly trigger, such as sunday. |

### Answer of `filedo task remove`

| Member | Meaning |
| --- | --- |
| `numbers.runId` | Number of the undo run. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.path` | Folder and name. |
| `data.name` | Task name. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.xml` | In a preview: the registration XML, from the Task element. |
| `data.actions[].kind` | program, com, email or message. |
| `data.actions[].program` | Program it starts. |
| `data.actions[].arguments` | Arguments of the program. |
| `data.actions[].workingFolder` | Folder it starts in. |
| `data.triggers[].kind` | once, daily, weekly, monthly, monthly-weekday, logon, boot, event, idle, registration, session-change or custom. |
| `data.triggers[].start` | Start boundary as the task holds it. |
| `data.triggers[].days` | Weekdays of a weekly trigger, such as sunday. |

### Answer of `filedo task show`

| Member | Meaning |
| --- | --- |
| `data.path` | Folder and name. |
| `data.name` | Task name. |
| `data.state` | unknown, disabled, queued, ready or running. |
| `data.enabled` | True when the task is enabled. |
| `data.lastRunAt` | Last run; absent when it never ran. |
| `data.lastResult` | Result code of the last run; a task that never ran reports the Windows never-run code (267011). |
| `data.lastResultCode` | The same code in hex (0x00041303 when it never ran). |
| `data.nextRunAt` | Next planned run. |
| `data.missedRuns` | Missed runs. |
| `data.xml` | Registration XML, from the Task element. |
| `data.actions[].kind` | program, com, email or message. |
| `data.actions[].program` | Program it starts. |
| `data.actions[].arguments` | Arguments of the program. |
| `data.actions[].workingFolder` | Folder it starts in. |
| `data.triggers[].kind` | once, daily, weekly, monthly, monthly-weekday, logon, boot, event, idle, registration, session-change or custom. |
| `data.triggers[].start` | Start boundary as the task holds it. |
| `data.triggers[].days` | Weekdays of a weekly trigger, such as sunday. |

### Answer of `filedo query events`

| Member | Meaning |
| --- | --- |
| `numbers.matched` | Events in the answer. |
| `data.logs` | The logs read. |
| `data.from` | Start of the period. |
| `data.to` | End of the period. |
| `data.truncated` | True when older matches were left out. |
| `data.events[].log` | Log of the event. |
| `data.events[].recordId` | Record number in the log. |
| `data.events[].time` | When it was written. |
| `data.events[].level` | Level of the event. |
| `data.events[].source` | Source that wrote it. |
| `data.events[].id` | Event number. |
| `data.events[].pid` | Process id. |
| `data.events[].message` | Message text. |
| `data.events[].messageTruncated` | True when the message was cut. |

### Answer of `filedo query processes`

| Member | Meaning |
| --- | --- |
| `numbers.total` | Processes running. |
| `numbers.matched` | Entries in the answer. |
| `data.processes[].pid` | Process id. |
| `data.processes[].parentPid` | Process id of the parent. |
| `data.processes[].name` | Program name. |
| `data.processes[].parentName` | Name of the parent. |
| `data.processes[].path` | Path of the program file. |
| `data.processes[].workingSetBytes` | Memory in the working set. |
| `data.processes[].startedAt` | When it started. |
| `data.processes[].startTicks` | Exact start time, in .NET UTC ticks. |
| `data.processes[].sessionId` | Windows session number. |
| `data.processes[].commandLine` | Command line, with --details or --cmdline. |
| `data.processes[].cpuSeconds` | Processor time used. |
| `data.processes[].handleCount` | Open handles. |
| `data.processes[].threadCount` | Threads. |
| `data.processes[].privateBytes` | Committed memory that is not shared. |
| `data.processes[].detailsRefused` | True when Windows refused the details. |
| `data.processes[].peakWorkingSetBytes` | Highest working set. |
| `data.processes[].peakPrivateBytes` | Highest private memory. |
| `data.processes[].gdiObjects` | GDI objects, with --details. |
| `data.processes[].userObjects` | USER objects, with --details. |
| `data.processes[].threads[].id` | Thread id, with --threads. |
| `data.processes[].threads[].cpuSeconds` | Cumulative kernel and user processor seconds, with --threads. |
| `data.processes[].threads[].state` | Thread state, with --threads. |
| `data.processes[].threads[].waitReason` | Wait reason when state is wait, with --threads. |
| `data.processes[].threads[].startAddress` | Start address in hexadecimal, with --threads. |
| `data.processes[].threads[].contextSwitches` | Cumulative context switches, with --threads. |
| `data.note` | Why some details are missing. |
| `data.tree[].process.pid` | Process id. |
| `data.tree[].process.parentPid` | Process id of the parent. |
| `data.tree[].process.name` | Program name. |
| `data.tree[].process.parentName` | Name of the parent. |
| `data.tree[].process.path` | Path of the program file. |
| `data.tree[].process.workingSetBytes` | Memory in the working set. |
| `data.tree[].process.startedAt` | When it started. |
| `data.tree[].process.startTicks` | Exact start time, in .NET UTC ticks. |
| `data.tree[].process.sessionId` | Windows session number. |
| `data.tree[].process.commandLine` | Command line, with --details or --cmdline. |
| `data.tree[].process.cpuSeconds` | Processor time used. |
| `data.tree[].process.handleCount` | Open handles. |
| `data.tree[].process.threadCount` | Threads. |
| `data.tree[].process.privateBytes` | Committed memory that is not shared. |
| `data.tree[].process.detailsRefused` | True when Windows refused the details. |
| `data.tree[].process.peakWorkingSetBytes` | Highest working set. |
| `data.tree[].process.peakPrivateBytes` | Highest private memory. |
| `data.tree[].process.createdUnixNano` | Start time as Unix nanoseconds. |
| `data.tree[].depth` | Level in the tree. |
| `data.tree[].children` | Child processes, each a node like tree[]. |
| `data.top.metric` | What the ranking goes by, with --top. |
| `data.top.grouped` | True when processes of one name are summed. |
| `data.top.tree` | True when a process tree is summed. |
| `data.top.sampleMs` | The processor sample time. |
| `data.top.totalProcesses` | Processes seen. |
| `data.top.entries[].name` | Program name. |
| `data.top.entries[].count` | Processes in the entry. |
| `data.top.entries[].pid` | Process id, for one process. |
| `data.top.entries[].pids` | Their process ids. |
| `data.top.entries[].workingSetBytes` | Working set. |
| `data.top.entries[].privateWorkingSetBytes` | Private working set, as Task Manager shows memory. |
| `data.top.entries[].cpuPercent` | Processor use in percent. |
| `data.top.entries[].startedAt` | When it started. |
| `data.top.entries[].startTicks` | Exact start time, in .NET UTC ticks. |
| `data.top.entries[].parentPid` | Parent process id. |
| `data.top.entries[].parentName` | Parent name. |

Each element of `data.tree[].children[]` is a node of the same shape as the list it stands in.

### Answer of `filedo backup`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files packed; 0 in a preview. |
| `numbers.bytes` | Their size in bytes; 0 in a preview. |
| `numbers.level` | Compression level used, 0 to 9. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.archiveBytes` | Size of the archive in bytes. |
| `numbers.plannedFiles` | In a preview: files the run would pack. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Estimated bytes the run would write. |
| `numbers.skippedLinks` | Links seen and left out. |
| `numbers.skippedSystem` | System entries left out. |
| `numbers.generation` | Number of the generation written, with gen. |
| `numbers.retiredGeneration` | Number of the old generation that was retired. |
| `numbers.keepCount` | Generations kept, the N of gen. |
| `numbers.retiredCount` | Dated archives retired by keep-days. |
| `numbers.keptCount` | Dated archives kept. |
| `numbers.keepDays` | The keep-days window in days. |
| `numbers.monthlyKept` | Archives kept as the monthly ones. |
| `numbers.clearedPartials` | Unfinished files of earlier runs that were removed. |
| `numbers.leftOutFiles` | Files left out of the archive. |
| `numbers.probeSeconds` | Length of the speed probe that chose the level, in seconds. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.source` | The folder or file being backed up. |
| `data.destination` | The archive that would be written. |
| `data.requestedPath` | The destination as asked, when the name written differs. |
| `data.sealed` | True when the archive is sealed (fd-sec). |
| `data.keepZip` | True when the plain zip is kept beside the sealed one. |
| `data.includeRoot` | True when the source folder itself is an entry of the zip. |
| `data.level` | Compression level, 0 to 9. |
| `data.resumed` | True when an earlier unfinished run was continued. |
| `data.format` | Format of the archive: zip. |

### Answer of `filedo backup verify`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files verified. |
| `numbers.bytes` | Their size in bytes. |
| `numbers.archiveBytes` | Size of the archive in bytes. |

### Answer of `filedo backup set`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files packed; 0 in a preview. |
| `numbers.bytes` | Their size in bytes; 0 in a preview. |
| `numbers.level` | Compression level used, 0 to 9. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.archiveBytes` | Size of the archive in bytes. |
| `numbers.plannedFiles` | In a preview: files the run would pack. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Estimated bytes the run would write. |
| `numbers.skippedLinks` | Links seen and left out. |
| `numbers.skippedSystem` | System entries left out. |
| `numbers.generation` | Number of the generation written, with gen. |
| `numbers.retiredGeneration` | Number of the old generation that was retired. |
| `numbers.keepCount` | Generations kept, the N of gen. |
| `numbers.retiredCount` | Dated archives retired by keep-days. |
| `numbers.keptCount` | Dated archives kept. |
| `numbers.keepDays` | The keep-days window in days. |
| `numbers.monthlyKept` | Archives kept as the monthly ones. |
| `numbers.clearedPartials` | Unfinished files of earlier runs that were removed. |
| `numbers.leftOutFiles` | Files left out of the archive. |
| `numbers.probeSeconds` | Length of the speed probe that chose the level, in seconds. |
| `numbers.count` | Backup sets listed. |
| `numbers.excluded` | Entries left out by the set's rules. |
| `numbers.secretExcluded` | Secret-looking files left out. |
| `numbers.conflictFiles` | Files on disk that differ from the archive. |
| `numbers.identicalFiles` | Files already the same on disk. |
| `numbers.createdFiles` | Files created by the restore. |
| `numbers.replacedFiles` | Files replaced. |
| `numbers.renamedFiles` | Files restored under a numbered name. |
| `numbers.keptFiles` | Differing files left as they were. |
| `data.set.schemaVersion` | Version of the set file. |
| `data.set.name` | Name of the set. |
| `data.set.createdAt` | When the set was made. |
| `data.set.updatedAt` | When it was last changed. |
| `data.set.items[].kind` | dir or file. |
| `data.set.items[].path` | Full path of the item. |
| `data.set.items[].label` | Its optional label. |
| `data.set.excludes[].kind` | path, dir or file. |
| `data.set.excludes[].pattern` | The excluded path or pattern. |
| `data.set.excludes[].item` | The one item the rule applies to. |
| `data.set.secretIncludes` | Secret-looking paths the owner asked to include. |
| `data.sets[].schemaVersion` | Version of the set file. |
| `data.sets[].name` | Name of the set. |
| `data.sets[].createdAt` | When the set was made. |
| `data.sets[].updatedAt` | When it was last changed. |
| `data.sets[].items[].kind` | dir or file. |
| `data.sets[].items[].path` | Full path of the item. |
| `data.sets[].items[].label` | Its optional label. |
| `data.sets[].excludes[].kind` | path, dir or file. |
| `data.sets[].excludes[].pattern` | The excluded path or pattern. |
| `data.sets[].excludes[].item` | The one item the rule applies to. |
| `data.sets[].secretIncludes` | Secret-looking paths the owner asked to include. |
| `data.plan.set.schemaVersion` | Version of the set file. |
| `data.plan.set.name` | Name of the set. |
| `data.plan.set.createdAt` | When the set was made. |
| `data.plan.set.updatedAt` | When it was last changed. |
| `data.plan.set.items[].kind` | dir or file. |
| `data.plan.set.items[].path` | Full path of the item. |
| `data.plan.set.items[].label` | Its optional label. |
| `data.plan.set.excludes[].kind` | path, dir or file. |
| `data.plan.set.excludes[].pattern` | The excluded path or pattern. |
| `data.plan.set.excludes[].item` | The one item the rule applies to. |
| `data.plan.set.secretIncludes` | Secret-looking paths the owner asked to include. |
| `data.plan.items[].id` | Id of the item inside the archive. |
| `data.plan.items[].kind` | dir or file. |
| `data.plan.items[].path` | Full path of the item. |
| `data.plan.items[].label` | Its optional label. |
| `data.plan.items[].files` | Files the item would pack. |
| `data.plan.items[].bytes` | Their size in bytes. |
| `data.plan.files` | Files in all items. |
| `data.plan.bytes` | Their size in bytes. |
| `data.plan.excluded` | Entries left out by the set's rules. |
| `data.plan.excludedByRule[].kind` | Kind of one rule. |
| `data.plan.excludedByRule[].pattern` | Its pattern. |
| `data.plan.excludedByRule[].item` | The item it applies to. |
| `data.plan.excludedByRule[].matched` | Entries the rule left out. |
| `data.plan.skippedLinks` | Links seen and left out. |
| `data.plan.secretExcluded[].itemId` | Id of the item the file belongs to. |
| `data.plan.secretExcluded[].path` | The secret-looking file. |
| `data.plan.secretExcluded[].rel` | Its path inside the item. |
| `data.plan.secretExcluded[].rule` | The rule that matched. |
| `data.plan.secretExcluded[].reason` | Why the rule treats it as secret. |
| `data.plan.secretIncluded[].itemId` | Id of the item the file belongs to. |
| `data.plan.secretIncluded[].path` | The secret-looking file. |
| `data.plan.secretIncluded[].rel` | Its path inside the item. |
| `data.plan.secretIncluded[].rule` | The rule that matched. |
| `data.plan.secretIncluded[].reason` | Why the rule treats it as secret. |
| `data.manifest.schemaVersion` | Version of the manifest. |
| `data.manifest.format` | Format mark of a backup set archive. |
| `data.manifest.setName` | Name of the set. |
| `data.manifest.createdAt` | When the archive was made. |
| `data.manifest.sourceHost` | Computer it was made on. |
| `data.manifest.sourceUser` | User who made it. |
| `data.manifest.sourceUserProfile` | That user's profile folder. |
| `data.manifest.items[].id` | Id of an item. |
| `data.manifest.items[].kind` | dir or file. |
| `data.manifest.items[].originalPath` | Path the item had. |
| `data.manifest.items[].portablePath` | The same path written relative to well-known folders. |
| `data.manifest.items[].zipPrefix` | Folder of the item inside the zip. |
| `data.manifest.items[].files` | Files of the item. |
| `data.manifest.items[].bytes` | Their size in bytes. |
| `data.manifest.excludedSummary.userExcluded` | Entries left out by the set's rules. |
| `data.manifest.excludedSummary.secretExcluded` | Secret-looking files left out. |
| `data.manifest.excludedSummary.secretIncluded` | Secret-looking files included. |
| `data.manifest.excludedSummary.skippedLinks` | Links left out. |
| `data.targets[].id` | Id of an item. |
| `data.targets[].kind` | dir or file. |
| `data.targets[].originalPath` | Path the item had. |
| `data.targets[].targetPath` | Where it goes on this computer. |
| `data.targets[].remapped` | True when the target differs from the original path. |
| `data.targets[].reason` | Why the target was chosen. |
| `data.targets[].files` | Files of the item. |
| `data.targets[].bytes` | Their size in bytes. |
| `data.conflicts[].itemId` | Id of the item. |
| `data.conflicts[].archivePath` | Entry inside the archive. |
| `data.conflicts[].targetPath` | File on disk that differs. |
| `data.conflicts[].dir` | True for a folder. |
| `data.conflicts[].action` | create, identical or conflict. |
| `data.conflicts[].reason` | How the two differ. |
| `data.conflicts[].size` | Size of the entry in bytes. |
| `data.conflicts[].archiveTime` | Time of the archived copy. |
| `data.conflicts[].diskTime` | Time of the file on disk. |
| `data.deleted` | Name of the deleted set. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.destination` | The archive that would be written. |
| `data.sealed` | True when the archive is sealed (fd-sec). |
| `data.keepZip` | True when the plain zip is kept beside the sealed one. |
| `data.format` | Format of the archive: zip. |
| `data.sourceArchive` | The archive restored from. |
| `data.conflictPolicy` | The --on-conflict decision in force. |
| `data.resumed` | True when an earlier unfinished run was continued. |

### Answer of `filedo archive`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files packed. |
| `numbers.bytes` | Their size in bytes. |
| `numbers.archivedFiles` | Files that are in the archive. |
| `numbers.archivedBytes` | Their size in bytes. |
| `numbers.archiveBytes` | Size of the archive in bytes. |
| `numbers.level` | Compression level used, 0 to 9. |
| `numbers.deletedFiles` | Source files removed, with del or wipe. |
| `numbers.freedBytes` | Bytes freed by removing them. |
| `numbers.keptFiles` | Source files left in place. |
| `numbers.skippedLinks` | Links seen and left out. |
| `numbers.plannedFiles` | In a preview: files the run would pack. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Estimated bytes the run would write. |
| `numbers.plannedFreeBytes` | Bytes the run would free. |
| `numbers.runId` | Number of the undo run. |
| `numbers.entryCount` | For a tar.gz: entries in the archive. |
| `numbers.fileCount` | For a tar.gz: files among them. |
| `numbers.generation` | Number of the generation written, with gen. |
| `numbers.retiredGeneration` | Number of the old generation that was retired. |
| `numbers.keepCount` | Generations kept, the N of gen. |
| `numbers.retiredCount` | Dated archives retired by keep-days. |
| `numbers.keptCount` | Dated archives kept. |
| `numbers.keepDays` | The keep-days window in days. |
| `numbers.monthlyKept` | Archives kept as the monthly ones. |
| `numbers.clearedPartials` | Unfinished files of earlier runs that were removed. |
| `numbers.leftOutFiles` | Files left out of the archive. |
| `numbers.probeSeconds` | Length of the speed probe that chose the level, in seconds. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.steps[].step` | Name of a step of the run. |
| `data.steps[].status` | How the step ended. |
| `data.steps[].elapsedMs` | Its duration in milliseconds. |
| `data.steps[].message` | A remark about the step. |
| `data.archive` | For a tar.gz: the archive written. |
| `data.archivePath` | The archive. |
| `data.sealed` | True when the archive is sealed (fd-sec). |
| `data.keepZip` | True when the plain zip is kept beside the sealed one. |
| `data.verifyRequired` | True when the run verifies the archive before it removes anything. |
| `data.verified` | True when the archive was verified. |
| `data.deleteMode` | What happens to the sources: none, recycle-bin, permanent or wipe. |
| `data.level` | Compression level, 0 to 9. |
| `data.skippedLinks` | Links seen and left out. |
| `data.archivedFiles` | Files that are in the archive. |
| `data.archivedBytes` | Their size in bytes. |
| `data.archiveBytes` | Size of the archive in bytes. |
| `data.deletedFiles` | Source files removed. |
| `data.freedBytes` | Bytes freed by removing them. |
| `data.keptFiles` | Source files left in place. |
| `data.keptZipPath` | The plain zip kept beside the sealed one. |
| `data.format` | zip, when a plain zip was kept. |
| `data.artifactsRemaining` | True when sources are still on disk after removal was asked. |
| `data.removedSources` | Sources that were removed. |
| `data.remainingSources` | Sources still on disk. |

### Answer of `filedo archive list`

| Member | Meaning |
| --- | --- |
| `numbers.hashedEntries` | With --hash: entries whose checksum was made. |
| `numbers.filesRead` | With --read-entry: entries read in memory. |
| `numbers.filesFailed` | With --read-entry: asked entries that could not be read. |
| `numbers.outputBytes` | With --read-entry: bytes of text the answer carries. |
| `numbers.entryCount` | Entries in the archive. |
| `data.hashAlgorithm` | With --hash: the checksum type used. |
| `data.entries[].hash` | With --hash: checksum of the content. |
| `data.entries[].sha256` | With --hash of type sha256: the same checksum. |
| `data.entries[].error` | With --hash: why an entry was not hashed. |
| `data.entries[].reason` | With --hash: the token of that failure. |
| `data.entries[].exitCode` | With --hash: the exit code of that failure. |
| `data.files[].entry` | With --read-entry: the entry or pattern asked, or the entry matched. |
| `data.files[].sizeBytes` | With --read-entry: uncompressed size in bytes. |
| `data.files[].encoding.name` | With --read-entry: the encoding used to read it. |
| `data.files[].encoding.bom` | With --read-entry: true when it starts with a byte order mark. |
| `data.files[].encodingDetected` | With --read-entry: true when the encoding was detected automatically. |
| `data.files[].outputEncoding` | With --read-entry: encoding of the text in the answer. |
| `data.files[].hasBroken` | With --read-entry: true when the text has damaged characters. |
| `data.files[].broken.invalidUtf8Count` | With --read-entry: bytes that are not valid UTF-8. |
| `data.files[].broken.invalidUtf8Lines` | With --read-entry: lines where they are. |
| `data.files[].broken.replacementCount` | With --read-entry: replacement characters. |
| `data.files[].broken.replacementLines` | With --read-entry: lines where they are. |
| `data.files[].broken.strayBomCount` | With --read-entry: byte order marks inside the text. |
| `data.files[].broken.strayBomLines` | With --read-entry: lines where they are. |
| `data.files[].broken.controlCharCount` | With --read-entry: control characters. |
| `data.files[].broken.controlCharLines` | With --read-entry: lines where they are. |
| `data.files[].broken.loneSurrogateCount` | With --read-entry: unpaired UTF-16 surrogates. |
| `data.files[].broken.loneSurrogateLines` | With --read-entry: lines where they are. |
| `data.files[].broken.oddUtf16Bytes` | With --read-entry: true when a UTF-16 entry has an odd number of bytes. |
| `data.files[].broken.c1Count` | With --read-entry: C1 control characters. |
| `data.files[].broken.c1Lines` | With --read-entry: lines where they are. |
| `data.files[].broken.nulCount` | With --read-entry: NUL bytes of an entry refused as binary. |
| `data.files[].broken.nulLines` | With --read-entry: lines where they are. |
| `data.files[].text` | With --read-entry: the decoded UTF-8 text of the entry. |
| `data.files[].error` | With --read-entry: why an entry was not read. |
| `data.files[].exitCode` | With --read-entry: the exit code of that failure. |
| `data.files[].reason` | With --read-entry: the token of that failure. |
| `data.archive` | The archive listed. |
| `data.entries[].path` | Name of the entry. |
| `data.entries[].dir` | True for a folder. |
| `data.entries[].uncompressedSize` | Its size in bytes. |
| `data.entries[].compressedSize` | Its size inside the archive (0 when a solid 7z stream has no per-entry packed size). |
| `data.entries[].crc32` | CRC-32 of the content (empty for RAR entries, which verify checksums internally on read, or 7z entries without a stored CRC-32). |
| `data.entries[].modified` | Time of the entry. |
| `data.entries[].isLink` | For a zip, 7z, RAR or CBR archive: true when the entry is a symbolic link or a reparse point. |
| `data.entries[].externalAttributes` | For a zip, 7z, RAR or CBR archive: the external attributes as stored. |
| `data.entries[].encrypted` | For a zip, 7z, RAR or CBR archive: true when the entry is encrypted. |
| `data.entries[].split` | For a zip, 7z, RAR or CBR archive: true when the archive is one volume of a split set. |
| `data.entries[].type` | For a tar.gz: kind of the entry. |
| `data.entries[].mode` | For a tar.gz: its permission bits. |
| `data.entries[].size` | For a tar.gz: its size in bytes. |
| `data.entries[].link` | For a tar.gz: target of a link. |

### Answer of `filedo archive extract`

| Member | Meaning |
| --- | --- |
| `numbers.entryCount` | Entries picked from the archive. |
| `numbers.size` | With --entry and --out: size of that entry in bytes. |
| `numbers.plannedFiles` | In a preview: files the run would write. |
| `numbers.bytes` | Bytes written, or in a preview the bytes to write. |
| `numbers.writtenFiles` | Files written. |
| `numbers.createdFolders` | Folders created. |
| `numbers.replacedFiles` | Existing files replaced. |
| `numbers.skippedFiles` | Entries left out because something is in the way. |
| `numbers.refusedEntries` | Entries refused as unsafe. |
| `numbers.brokenEntries` | Entries that could not be decompressed correctly. |
| `numbers.fileCount` | For a tar.gz or a single .gz: files written. |
| `numbers.runId` | Number of the undo run. |
| `numbers.filesRead` | With --text or --base64: entries read in memory. |
| `numbers.filesFailed` | With --text or --base64: entries that could not be read. |
| `numbers.outputBytes` | With --text or --base64: bytes of text or base64 data the answer carries. |
| `data.archive` | The archive read. |
| `data.out` | The file or folder written. |
| `data.entry` | With --entry and --out: the entry taken. |
| `data.runId` | Number of the undo run. |
| `data.storage` | Where the undo keeps the replaced files. |
| `data.files[].entry` | With --text or --base64: the entry requested or matched in the archive. |
| `data.files[].sizeBytes` | With --text or --base64: uncompressed size of the entry in bytes. |
| `data.files[].crc32` | With --base64: verified CRC-32 of the entry in lowercase hex. |
| `data.files[].sha256` | With --base64: SHA-256 digest of the raw entry bytes in lowercase hex. |
| `data.files[].base64` | With --base64: standard base64 encoding of the raw entry bytes. |
| `data.files[].encoding.name` | With --text: the encoding used to read it. |
| `data.files[].encoding.bom` | With --text: true when the entry starts with a byte order mark. |
| `data.files[].encodingDetected` | With --text: true when the encoding was detected automatically. |
| `data.files[].outputEncoding` | With --text: encoding of the text in the answer. |
| `data.files[].hasBroken` | With --text: true when the text has damaged or unusual characters. |
| `data.files[].broken.invalidUtf8Count` | With --text: bytes that are not valid UTF-8. |
| `data.files[].broken.invalidUtf8Lines` | With --text: lines where they are. |
| `data.files[].broken.replacementCount` | With --text: replacement characters. |
| `data.files[].broken.replacementLines` | With --text: lines where they are. |
| `data.files[].broken.strayBomCount` | With --text: byte order marks inside the text. |
| `data.files[].broken.strayBomLines` | With --text: lines where they are. |
| `data.files[].broken.controlCharCount` | With --text: control characters. |
| `data.files[].broken.controlCharLines` | With --text: lines where they are. |
| `data.files[].broken.loneSurrogateCount` | With --text: unpaired UTF-16 surrogates. |
| `data.files[].broken.loneSurrogateLines` | With --text: lines where they are. |
| `data.files[].broken.oddUtf16Bytes` | With --text: true when a UTF-16 entry has an odd number of bytes. |
| `data.files[].broken.c1Count` | With --text: C1 control characters. |
| `data.files[].broken.c1Lines` | With --text: lines where they are. |
| `data.files[].broken.nulCount` | With --text: NUL bytes of an entry refused as binary. |
| `data.files[].broken.nulLines` | With --text: lines where they are. |
| `data.files[].text` | With --text: the decoded UTF-8 text of the entry. |
| `data.files[].error` | With --text: why an entry was not read. |
| `data.files[].exitCode` | With --text: the exit code of that failure. |
| `data.files[].reason` | With --text: its reason token. |

### Answer of `filedo archive test`

| Member | Meaning |
| --- | --- |
| `numbers.entryCount` | Entries in the archive. |
| `numbers.testedEntries` | Entries read and checked. |
| `numbers.brokenEntries` | Entries that are damaged. |
| `numbers.unreadableEntries` | Entries that could not be read. |
| `data.archive` | The archive tested. |

### Answer of `filedo archive add`

| Member | Meaning |
| --- | --- |
| `numbers.addedFiles` | Files added. |
| `numbers.replacedFiles` | Entries replaced. |
| `numbers.addedFolders` | Folders added. |
| `numbers.entryCount` | Entries in the archive after the run. |
| `numbers.bytes` | Bytes of new data. |
| `numbers.archiveBytes` | Size of the archive in bytes. |
| `data.archive` | The archive. |
| `data.format` | Format of the archive: zip. |
| `data.created` | True when the archive did not exist before. |
| `data.added` | Names of the entries added. |
| `data.replaced` | Names of the entries replaced. |
| `data.verified` | True when the new archive was verified. |

### Answer of `filedo restore`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files restored. |
| `numbers.bytes` | Their size in bytes. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.renamedFiles` | Set when the restored file got a numbered name. |
| `numbers.replacedFiles` | Set when an existing destination was replaced. |
| `numbers.keptFiles` | Set when the existing destination was kept. |
| `numbers.skippedOlderFiles` | Set when the archived copy was older and was skipped. |
| `numbers.skippedTieFiles` | Set when both copies had the same time and nothing was replaced. |
| `numbers.freedBytes` | Bytes freed by removing the archive, with del. |
| `numbers.runId` | Number of the undo run. |
| `numbers.plannedFiles` | In a preview: files the run would restore. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Bytes the run would write. |
| `numbers.conflicts` | In a preview: names that are already taken. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.restored` | Where the file or folder was restored. |
| `data.destination` | The destination path. |
| `data.destinationParent` | In a preview of a sealed archive: the folder to restore into. |
| `data.sourceArchive` | The archive read. |
| `data.sourceArchiveDisposition` | kept or removed. |
| `data.sourceArchiveRemoved` | True when the archive was removed. |
| `data.artifactsRemaining` | True when the archive is still on disk. |
| `data.conflictPolicy` | What was done with a taken name: keep, replace, newer, rename or fail. |
| `data.conflictReason` | Why the conflict was decided that way. |
| `data.conflicts` | In a preview: names that are already taken. |
| `data.intoExisting` | True when files were restored into an existing folder. |
| `data.resumed` | True when an earlier unfinished run was continued. |
| `data.sealed` | True when the archive is sealed (fd-sec). |
| `data.credentialRequired` | True when a preview needs the password to say more. |
| `data.deleteArchiveAfter` | True when del was asked. |

### Answer of `filedo secure`

| Member | Meaning |
| --- | --- |
| `numbers.containerBytes` | Size of the container, or of all containers. |
| `numbers.sourceBytes` | Size of the content in bytes. |
| `numbers.chunks` | Encrypted chunks written. |
| `numbers.suite` | Number of the cipher suite. |
| `numbers.formatVersion` | Version of the container format. |
| `numbers.entries` | Entries packed. |
| `numbers.files` | Files packed from a folder. |
| `numbers.folders` | Folders packed. |
| `numbers.packed` | With many targets: containers written. |
| `numbers.skipped` | With many targets: targets skipped. |
| `numbers.failed` | With many targets: targets that failed. |
| `numbers.freedBytes` | Bytes freed by removing the original. |
| `numbers.resumedFiles` | Targets an earlier run had finished. |
| `numbers.runId` | Number of the undo run. |
| `numbers.plannedFiles` | In a preview: files the run would pack. |
| `numbers.plannedBytes` | Their size in bytes. |
| `numbers.plannedTransferBytes` | Bytes the run would write. |
| `numbers.skippedFiles` | In a preview: targets that would be skipped. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.container` | The container written. |
| `data.containerBytes` | Its size in bytes. |
| `data.sourceBytes` | Size of the content in bytes. |
| `data.chunks` | Encrypted chunks written. |
| `data.suite` | Number of the cipher suite. |
| `data.formatVersion` | Version of the container format. |
| `data.isTree` | True when the container holds a folder. |
| `data.entries` | Entries packed. |
| `data.files` | Files packed from a folder. |
| `data.folders` | Folders packed. |
| `data.originalDisposition` | What happened to the original: kept, deleted, wiped or not-asked. |
| `data.containers[].container` | The container written. |
| `data.containers[].containerBytes` | Its size in bytes. |
| `data.containers[].sourceBytes` | Size of the content in bytes. |
| `data.containers[].chunks` | Encrypted chunks written. |
| `data.containers[].suite` | Number of the cipher suite. |
| `data.containers[].formatVersion` | Version of the container format. |
| `data.containers[].isTree` | True when the container holds a folder. |
| `data.containers[].entries` | Entries packed. |
| `data.containers[].files` | Files packed from a folder. |
| `data.containers[].folders` | Folders packed. |
| `data.containers[].originalDisposition` | What happened to the original: kept, deleted, wiped or not-asked. |
| `data.packed` | With many targets: containers written. |
| `data.skipped` | With many targets: targets skipped. |
| `data.failed` | With many targets: targets that failed. |
| `data.containers` | With many targets: one element per container. |
| `data.targets` | In a preview: number of targets. |
| `data.suite2` | True when the suite2 cipher was asked. |
| `data.deleteOriginal` | True when del was asked. |
| `data.wipeOriginal` | True when wipe was asked. |
| `data.conflictPolicy` | The decision for a taken name. |
| `data.artifactsRemaining` | True when the original is still on disk. |
| `data.resumed` | True when an earlier unfinished run was continued. |

### Answer of `filedo unsecure`

| Member | Meaning |
| --- | --- |
| `numbers.restoredBytes` | Bytes restored. |
| `numbers.containerBytes` | Size of the container in bytes. |
| `numbers.suite` | Number of the cipher suite. |
| `numbers.formatVersion` | Version of the container format. |
| `numbers.entries` | Entries restored. |
| `numbers.files` | Files restored from a folder container. |
| `numbers.folders` | Folders restored. |
| `numbers.keptFiles` | Set when the existing destination was kept. |
| `numbers.skippedOlderFiles` | Set when the contained copy was older and was skipped. |
| `numbers.skippedTieFiles` | Set when both copies had the same time. |
| `numbers.renamedFiles` | Set when the restored entry got a numbered name. |
| `numbers.replacedFiles` | Set when an existing destination was replaced. |
| `numbers.resumedFiles` | Files an earlier run had finished. |
| `numbers.freedBytes` | Bytes freed by removing the container. |
| `numbers.runId` | Number of the undo run. |
| `numbers.plannedFiles` | In a preview: files the run would restore. |
| `numbers.plannedBytes` | Their size in bytes. |
| `data.undoFeasible` | In a preview: true when the real run could be undone. |
| `data.undoStorage` | In a preview: where the real run would keep its undo. |
| `data.undoReason` | Why the real run could not be undone. |
| `data.undoable` | True when the run can be taken back with `undo`. |
| `data.storage` | Where the undo keeps what it needs: recycle-bin, in-place or none. |
| `data.runId` | Number of the undo run. |
| `data.requiresConfirmation` | True when the real run asks for confirmation. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.restored` | Where the content was restored. |
| `data.isTree` | True when the container holds a folder. |
| `data.entries` | Entries restored. |
| `data.files` | Files restored from a folder container. |
| `data.folders` | Folders restored. |
| `data.suite` | Number of the cipher suite. |
| `data.formatVersion` | Version of the container format. |
| `data.restoredBytes` | Bytes restored. |
| `data.containerBytes` | Size of the container in bytes. |
| `data.containerDisposition` | kept, removed or not-asked. |
| `data.sourceContainerRemoved` | True when the container was removed. |
| `data.artifactsRemaining` | True when the container is still on disk. |
| `data.conflictPolicy` | What was done with a taken name. |
| `data.skipped` | True when nothing was restored because of the taken name. |
| `data.resumed` | True when an earlier unfinished run was continued. |
| `data.sandboxPath` | With start: the temporary folder used. |
| `data.launched` | With start: true when the restored file was opened. |
| `data.container` | In a preview: the container. |
| `data.credentialRequired` | In a preview: true when no password was given. |
| `data.deleteContainer` | In a preview: true when del was asked. |

### Answer of `filedo reveal`

| Member | Meaning |
| --- | --- |
| `numbers.containerBytes` | Size of the container in bytes. |
| `numbers.revealedBytes` | Size of the revealed copy in bytes. |
| `numbers.plannedFiles` | In a preview: files the run would reveal. |
| `data.dryRun` | True for a preview that changed nothing. |
| `data.container` | In a preview: the container. |
| `data.keep` | True when the revealed copy is left in place. |
| `data.undoFeasible` | In a preview: false, there is nothing to undo. |
| `data.undoStorage` | In a preview: none. |
| `data.sandboxPath` | Temporary folder of the revealed copy. |
| `data.sandboxStatus` | open, closed, kept, launch-failed, refused-executable or refused-unmarked. |
| `data.launched` | True when the copy was opened in its program. |
| `data.containerBytes` | Size of the container in bytes. |
| `data.revealedBytes` | Size of the revealed copy in bytes. |
| `data.closeReason` | Why the revealed copy was removed. |

### Answer of `filedo fdsec info`

| Member | Meaning |
| --- | --- |
| `numbers.suite` | Number of the cipher suite. |
| `numbers.formatVersion` | Version of the container format. |
| `numbers.containerBytes` | Size of the container in bytes. |
| `numbers.treeEntries` | Entries of a folder container. |
| `numbers.treeBytes` | Size of its content in bytes. |
| `data.suite` | Number of the cipher suite. |
| `data.formatVersion` | Version of the container format. |
| `data.containerBytes` | Size of the container in bytes. |
| `data.isTree` | True when the container holds a folder. |
| `data.chunkSize` | Size of one encrypted chunk in bytes. |

### Answer of `filedo fdsec verify`

| Member | Meaning |
| --- | --- |
| `numbers.suite` | Number of the cipher suite. |
| `numbers.formatVersion` | Version of the container format. |
| `numbers.containerBytes` | Size of the container in bytes. |
| `numbers.chunksVerified` | Encrypted chunks that passed. |
| `numbers.entries` | Entries in the container. |
| `numbers.files` | Files in a folder container. |
| `numbers.folders` | Folders in it. |
| `numbers.payloadBytes` | Size of the content in bytes. |
| `data.suite` | Number of the cipher suite. |
| `data.formatVersion` | Version of the container format. |
| `data.containerBytes` | Size of the container in bytes. |
| `data.chunksVerified` | Encrypted chunks that passed. |
| `data.entries` | Entries in the container. |
| `data.files` | Files in a folder container. |
| `data.folders` | Folders in it. |
| `data.payloadBytes` | Size of the content in bytes. |
| `data.verified` | True when the whole container passed. |
| `data.isTree` | True when the container holds a folder. |

### Answer of `filedo fdsec list`

| Member | Meaning |
| --- | --- |
| `numbers.entryCount` | Entries listed. |
| `numbers.files` | Files among them. |
| `numbers.folders` | Folders among them. |
| `numbers.totalBytes` | Size of the content in bytes. |
| `data.isTree` | True when the container holds a folder. |
| `data.name` | The original name sealed in the container. |
| `data.entries[].path` | Path of the entry. |
| `data.entries[].dir` | True for a folder. |
| `data.entries[].size` | Its size in bytes. |
| `data.entries[].created` | Creation time. |
| `data.entries[].modified` | Change time. |
| `data.entries[].accessed` | Access time. |

### Answer of `filedo fdsec extract`

| Member | Meaning |
| --- | --- |
| `numbers.files` | Files written. |
| `numbers.folders` | Folders written. |
| `numbers.writtenBytes` | Bytes written. |
| `numbers.skippedFiles` | Files left out because of a taken name. |
| `numbers.replacedFiles` | Existing files replaced. |
| `numbers.damagedEntries` | Entries that failed verification. |
| `numbers.runId` | Number of the undo run. |
| `data.destination` | The folder written into. |
| `data.sandboxPath` | With --temp: the temporary folder. |
| `data.damaged[].path` | A damaged entry. |
| `data.damaged[].reason` | What is wrong with it. |

### Answer of `filedo fdsec register`

| Member | Meaning |
| --- | --- |
| `numbers.entriesAffected` | Registry entries written. |
| `numbers.menuEntries` | Explorer menu entries written. |
| `data.scope` | For whom: current-user or all-users. |
| `data.entriesAffected` | Registry entries written or removed. |
| `data.progId` | The file type id registered for .fd-sec. |
| `data.extension` | The extension, .fd-sec. |
| `data.menuEntries` | Explorer menu entries written. |
| `data.stoodDown` | True when nothing was written because another registration serves this user. |
| `data.stoodDownReason` | packaged-menu-installed or all-users-registered. |

### Answer of `filedo fdsec unregister`

| Member | Meaning |
| --- | --- |
| `numbers.entriesAffected` | Registry entries removed. |
| `data.scope` | For whom: current-user or all-users. |
| `data.entriesAffected` | Registry entries written or removed. |
| `data.progId` | The file type id registered for .fd-sec. |
| `data.extension` | The extension, .fd-sec. |

### Answer of `filedo speed`

| Member | Meaning |
| --- | --- |
| `numbers.fileSizeMB` | Size of the test file, in MB. |
| `numbers.uploadMBps` | Write speed to the target, in MB per second. |
| `numbers.downloadMBps` | Read speed from the target, in MB per second. |
| `numbers.uploadMs` | Time to write the file, in milliseconds. |
| `numbers.downloadMs` | Time to read it back, in milliseconds. |
| `data.artifactsRemaining` | True when test files of this run are still on the target. |

### Answer of `filedo fill`

| Member | Meaning |
| --- | --- |
| `numbers.plannedFiles` | Dry run: files that would be written. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.plannedTransferBytes` | Dry run: bytes that would be written to the target. |
| `numbers.filesCreated` | Files written. |
| `numbers.bytesWritten` | Bytes written. |
| `numbers.filesDeleted` | With del: files deleted again. |
| `numbers.filesNotDeleted` | With del: files that could not be deleted. |
| `numbers.freedBytes` | With del: bytes freed. |
| `numbers.filesLeftTotal` | Test files left on the target. |
| `data.dryRun` | True with --dry-run: nothing was changed. |
| `data.target` | The drive or folder asked about. |
| `data.autoDelete` | Dry run: true when del was given. |
| `data.undoFeasible` | Dry run: false, the run could not be undone. |
| `data.undoStorage` | Dry run: none. |
| `data.artifactsRemaining` | True when test files of this run are still on the target. |

### Answer of `filedo fill verify`

| Member | Meaning |
| --- | --- |
| `numbers.filesChecked` | Test files found and checked. |
| `numbers.headersOK` | Files that read back intact. |
| `numbers.headersWrong` | Files that do not hold the data written to them. |
| `numbers.unreadable` | Files that could not be read. |
| `numbers.notFileDO` | Files with no FileDO header. |
| `numbers.oldFormatFiles` | Intact files of the old format, checked less strictly. |
| `numbers.uncoveredGB` | Free space no test file covers, when the capacity is not proven. |

### Answer of `filedo clean`

| Member | Meaning |
| --- | --- |
| `numbers.plannedFiles` | Dry run: test files that would be removed. |
| `numbers.plannedBytes` | Dry run: their size in bytes. |
| `numbers.plannedFreeBytes` | Dry run: bytes that would be freed. |
| `numbers.skippedFiles` | Files with a test file name whose content is not FileDO's, left alone. |
| `numbers.filesDeleted` | Files deleted. |
| `numbers.freedBytes` | Bytes freed. |
| `numbers.remainingFiles` | Test files that could not be deleted. |
| `data.dryRun` | True with --dry-run: nothing was changed. |
| `data.target` | The drive or folder asked about. |
| `data.undoFeasible` | Dry run: false, the run could not be undone. |
| `data.undoStorage` | Dry run: none. |
| `data.requiresConfirmation` | Dry run: true when the real run would ask first. |
| `data.artifactsRemaining` | True when test files of this run are still on the target. |

### Answer of `filedo checkup`

| Member | Meaning |
| --- | --- |
| `numbers.advertisedBytes` | Capacity the drive claims. |
| `numbers.verifiedBytes` | Bytes written and read back intact. |
| `numbers.writeMBps` | Write speed, in MB per second. |
| `numbers.readMBps` | Read speed, in MB per second. |
| `numbers.fileSizeMB` | Size of the test file, in MB. |
| `numbers.uploadMBps` | Write speed to the target, in MB per second. |
| `numbers.downloadMBps` | Read speed from the target, in MB per second. |
| `numbers.uploadMs` | Time to write the file, in milliseconds. |
| `numbers.downloadMs` | Time to read it back, in milliseconds. |
| `numbers.filesWritten` | Test files written. |
| `numbers.bytesWritten` | Bytes written. |
| `numbers.averageSpeedMBps` | Average write speed, in MB per second. |
| `numbers.baselineSpeedMBps` | Speed of the first files, the measure for the later ones. |
| `numbers.speedAnomalies` | Files written far from that speed. |
| `numbers.cachedReads` | Read-backs that may have come from a cache. |
| `numbers.estimatedRealCapacityGB` | Capacity the drive really holds, when it proved smaller. |
| `numbers.filesDeleted` | Test files deleted. |
| `numbers.filesNotDeleted` | Test files that could not be deleted. |
| `numbers.filesLeftTotal` | Test files left on the target; the answer names at most 1000 of them in filesLeft. |
| `data.checkup.date` | When the checkup ran. |
| `data.checkup.driveLetter` | The checked drive. |
| `data.checkup.volumeLabel` | Its volume label. |
| `data.checkup.verdict` | The verdict of the checkup. |
| `data.checkup.reason` | Why that verdict. |
| `data.checkup.mode` | quick or full. |
| `data.checkup.model` | Drive model. |
| `data.checkup.serialNumber` | Drive serial number. |
| `data.checkup.advertisedBytes` | Capacity the drive claims. |
| `data.checkup.verifiedBytes` | Bytes written and read back intact. |
| `data.checkup.writeMBps` | Write speed, in MB per second. |
| `data.checkup.readMBps` | Read speed, in MB per second. |
| `data.checkup.healthSummary` | The health counters in words. |
| `data.checkup.health.status` | Whether the health counters were read. |
| `data.checkup.health.source` | Where they were read from. |
| `data.checkup.health.physicalDriveNumber` | Number of the physical drive. |
| `data.checkup.health.temperatureC` | Temperature, in degrees Celsius. |
| `data.checkup.health.wearPercent` | Wear used, in percent. |
| `data.checkup.health.readErrorsTotal` | Read errors counted. |
| `data.checkup.health.readErrorsUncorrected` | Read errors that could not be corrected. |
| `data.checkup.health.writeErrorsTotal` | Write errors counted. |
| `data.checkup.health.writeErrorsUncorrected` | Write errors that could not be corrected. |
| `data.checkup.health.mediaErrors` | Media errors counted. |
| `data.checkup.health.powerOnHours` | Hours powered on. |
| `data.checkup.health.message` | Why counters are missing. |
| `data.checkup.health.note` | What the counters can and cannot tell. |
| `data.artifactsRemaining` | True when test files of this run are still on the target. |

### Answer of `filedo test`

| Member | Meaning |
| --- | --- |
| `numbers.plannedFiles` | Dry run: most test files the run would write. |
| `numbers.filesWritten` | Test files written. |
| `numbers.bytesWritten` | Bytes written. |
| `numbers.averageSpeedMBps` | Average write speed, in MB per second. |
| `numbers.baselineSpeedMBps` | Speed of the first files, the measure for the later ones. |
| `numbers.speedAnomalies` | Files written far from that speed. |
| `numbers.cachedReads` | Read-backs that may have come from a cache. |
| `numbers.estimatedRealCapacityGB` | Capacity the drive really holds, when it proved smaller. |
| `numbers.filesDeleted` | Test files deleted. |
| `numbers.filesNotDeleted` | Test files that could not be deleted. |
| `numbers.filesLeftTotal` | Test files left on the target; the answer names at most 1000 of them in filesLeft. |
| `data.dryRun` | True with --dry-run: nothing was changed. |
| `data.target` | The drive or folder asked about. |
| `data.autoDelete` | Dry run: true when del was given. |
| `data.undoFeasible` | Dry run: false, the run could not be undone. |
| `data.undoStorage` | Dry run: none. |
| `data.artifactsRemaining` | True when test files of this run are still on the target. |

### Answer of `filedo probe`

| Member | Meaning |
| --- | --- |
| `data.dryRun` | True with --dry-run: nothing was changed. |
| `data.target` | The drive or folder asked about. |
| `data.autoRepair` | Dry run: true, fix was given. |
| `data.undoFeasible` | Dry run: false, the run could not be undone. |
| `data.undoStorage` | Dry run: none. |
| `data.requiresConfirmation` | Dry run: true when the real run would ask first. |

### Answer of `filedo recover`

| Member | Meaning |
| --- | --- |
| `data.dryRun` | True with --dry-run: nothing was changed. |
| `data.target` | The drive or folder asked about. |
| `data.forceFormat` | Dry run: true when format was given. |
| `data.undoFeasible` | Dry run: false, the run could not be undone. |
| `data.undoStorage` | Dry run: none. |
| `data.requiresConfirmation` | Dry run: true when the real run would ask first. |

### Answer of `filedo eject`

| Member | Meaning |
| --- | --- |
| `data.drive` | The drive letter asked about. |
| `data.drives` | Every letter of the same device. |
| `data.device` | Name of the device. |
| `data.dryRun` | True with --dry-run: nothing was removed. |
| `data.removed` | True when the device was removed. |
| `data.summary` | One line saying what happened. |
| `data.refusedBy` | What Windows named as keeping the device. |
| `data.holders[].pid` | Process id of a program holding a file on the drive. |
| `data.holders[].name` | Name of that program. |
| `data.holders[].service` | Its Windows service name, when it is a service. |
| `data.holders[].path` | Path of its program file. |
| `data.holders[].session` | Its Windows session number. |
| `data.jobs[].pid` | Process id of a FileDO job still working on the drive. |
| `data.jobs[].commandLine` | Command line of that job. |

### Answer of `filedo run`

| Member | Meaning |
| --- | --- |
| `data.id` | Number of a detached run. |
| `data.program` | The program of a detached run. |
| `data.status` | State of the run, such as running or completed. |
| `data.error` | What went wrong with a detached run. |
| `data.exitCode` | Exit code of the program. |
| `data.durationMs` | How long it ran, in milliseconds. |
| `data.cpuMs` | Processor time used, in milliseconds. |
| `data.peakMemoryBytes` | Highest memory use. |
| `data.tail` | Last lines of the output. |
| `data.errors[].line` | Line number of an error line in the output. |
| `data.errors[].text` | That line. |
| `data.errorCount` | Error lines found. |
| `data.logPath` | The log of the output. |
| `data.logTruncated` | True when the log was cut at its size limit. |
| `data.killedCount` | Processes FileDO ended. |
| `data.killedDescendants` | True when processes the program had started were ended. |
| `data.lock.path` | With --lock: the lock file. |
| `data.lock.recoveredFrom.pid` | Process id of the earlier holder. |
| `data.lock.recoveredFrom.startedAt` | When that process started. |
| `data.lock.recoveredFrom.computer` | Computer of the holder. |
| `data.lock.recoveredFrom.program` | Program of the holder. |
| `data.lock.recoveredFrom.acquiredAt` | When the lock was taken. |
| `data.lock.recoveredFrom.ageSeconds` | Age of the lock in seconds. |
| `data.lock.recoveredFrom.reason` | Why it was taken. |
| `data.runs[].id` | Number of a detached run. |
| `data.runs[].program` | The program of a detached run. |
| `data.runs[].status` | State of the run, such as running or completed. |
| `data.runs[].error` | What went wrong with a detached run. |
| `data.runs[].exitCode` | Exit code of the program. |
| `data.runs[].durationMs` | How long it ran, in milliseconds. |
| `data.runs[].cpuMs` | Processor time used, in milliseconds. |
| `data.runs[].peakMemoryBytes` | Highest memory use. |
| `data.runs[].tail` | Last lines of the output. |
| `data.runs[].errors[].line` | Line number of an error line in the output. |
| `data.runs[].errors[].text` | That line. |
| `data.runs[].errorCount` | Error lines found. |
| `data.runs[].logPath` | The log of the output. |
| `data.runs[].logTruncated` | True when the log was cut at its size limit. |
| `data.runs[].killedCount` | Processes FileDO ended. |
| `data.runs[].killedDescendants` | True when processes the program had started were ended. |

### Answer of `filedo process stop`

| Member | Meaning |
| --- | --- |
| `numbers.matches` | Processes of the name, when stopping by name alone is refused. |
| `numbers.planned` | Processes that were to be stopped. |
| `numbers.stopped` | Processes stopped. |
| `numbers.alreadyGone` | Processes that had ended already. |
| `numbers.stillRunning` | Processes still running. |
| `numbers.refused` | Processes FileDO refused to stop. |
| `data.dryRun` | True with --dry-run: nothing was stopped. |
| `data.snapshotError` | Why the processes of that name could not be listed. |
| `data.matches[].pid` | Process id. |
| `data.matches[].parentPid` | Process id of the parent. |
| `data.matches[].name` | Program name. |
| `data.matches[].parentName` | Name of the parent. |
| `data.matches[].path` | Path of the program file. |
| `data.matches[].workingSetBytes` | Memory in the working set. |
| `data.matches[].startedAt` | When it started. |
| `data.matches[].startTicks` | Exact start time, in .NET UTC ticks. |
| `data.matches[].sessionId` | Windows session number. |
| `data.matches[].commandLine` | Command line. |
| `data.matches[].cpuSeconds` | Processor time used. |
| `data.matches[].handleCount` | Open handles. |
| `data.matches[].threadCount` | Threads. |
| `data.matches[].privateBytes` | Committed memory that is not shared. |
| `data.matches[].detailsRefused` | True when Windows refused the details. |
| `data.matches[].peakWorkingSetBytes` | Highest working set. |
| `data.matches[].peakPrivateBytes` | Highest private memory. |
| `data.matches[].gdiObjects` | GDI objects. |
| `data.matches[].userObjects` | USER objects. |
| `data.target.pid` | Process id. |
| `data.target.parentPid` | Process id of the parent. |
| `data.target.name` | Program name. |
| `data.target.path` | Path of the program file. |
| `data.target.startedAt` | When it started. |
| `data.target.createdUnixNano` | Exact start time, in Unix nanoseconds. |
| `data.target.sessionId` | Windows session number. |
| `data.target.hasWindow` | True when it has a window. |
| `data.planned[].pid` | Process id. |
| `data.planned[].parentPid` | Process id of the parent. |
| `data.planned[].name` | Program name. |
| `data.planned[].startedAt` | When it started. |
| `data.planned[].hasWindow` | True when it has a window. |
| `data.planned[].method` | How it was stopped. |
| `data.planned[].reason` | Why it has this state. |
| `data.stopped[].pid` | Process id. |
| `data.stopped[].parentPid` | Process id of the parent. |
| `data.stopped[].name` | Program name. |
| `data.stopped[].startedAt` | When it started. |
| `data.stopped[].hasWindow` | True when it has a window. |
| `data.stopped[].method` | How it was stopped. |
| `data.stopped[].reason` | Why it has this state. |
| `data.alreadyGone[].pid` | Process id. |
| `data.alreadyGone[].parentPid` | Process id of the parent. |
| `data.alreadyGone[].name` | Program name. |
| `data.alreadyGone[].startedAt` | When it started. |
| `data.alreadyGone[].hasWindow` | True when it has a window. |
| `data.alreadyGone[].method` | How it was stopped. |
| `data.alreadyGone[].reason` | Why it has this state. |
| `data.stillRunning[].pid` | Process id. |
| `data.stillRunning[].parentPid` | Process id of the parent. |
| `data.stillRunning[].name` | Program name. |
| `data.stillRunning[].startedAt` | When it started. |
| `data.stillRunning[].hasWindow` | True when it has a window. |
| `data.stillRunning[].method` | How it was stopped. |
| `data.stillRunning[].reason` | Why it has this state. |
| `data.refused[].pid` | Process id. |
| `data.refused[].parentPid` | Process id of the parent. |
| `data.refused[].name` | Program name. |
| `data.refused[].startedAt` | When it started. |
| `data.refused[].hasWindow` | True when it has a window. |
| `data.refused[].method` | How it was stopped. |
| `data.refused[].reason` | Why it has this state. |
| `data.results[].pid` | Process id. |
| `data.results[].name` | Program name. |
| `data.results[].path` | Path of the program file. |
| `data.results[].status` | Outcome for this PID: stopped, already-gone, refused, failed or planned. |
| `data.results[].method` | How it was stopped or planned. |
| `data.results[].error` | Why it failed, was refused or was missing. |
| `data.settleMs` | Milliseconds spent in the post-stop settle wait. |

### Answer of `filedo process watch`

| Member | Meaning |
| --- | --- |
| `numbers.samples` | Samples taken. |
| `numbers.matches` | Processes of the name, when there are several and none is watched. |
| `data.watch.pid` | The watched process. |
| `data.watch.name` | Its program name. |
| `data.watch.tree` | True with --tree. |
| `data.watch.samples` | Samples taken. |
| `data.watch.end` | Why the watch ended: duration, processEnded, stopped or sampleLimit. |
| `data.watch.verdict` | Verdict over all limits. |
| `data.watch.budgets[].metric` | A measure with a limit. |
| `data.watch.budgets[].limit` | The limit. |
| `data.watch.budgets[].verdict` | Verdict for that limit. |
| `data.watch.budgets[].observed` | The value judged. |
| `data.watch.budgets[].reason` | Why it could not be judged or was exceeded. |
| `data.samplesFile` | The file written by --samples. |
| `data.matches[].pid` | Process id. |
| `data.matches[].parentPid` | Process id of the parent. |
| `data.matches[].name` | Program name. |
| `data.matches[].startedAt` | When it started. |
| `data.watch.summary.workingSetBytes.samples` | Samples that have this measure. |
| `data.watch.summary.workingSetBytes.available` | False when Windows gave no value. |
| `data.watch.summary.workingSetBytes.min` | Lowest value. |
| `data.watch.summary.workingSetBytes.median` | Middle value. |
| `data.watch.summary.workingSetBytes.p95` | 95th percentile. |
| `data.watch.summary.workingSetBytes.peak` | Highest value. |
| `data.watch.summary.workingSetBytes.delta` | Last value minus first. |
| `data.watch.summary.workingSetBytes.slopePerSecond` | Trend per second. |
| `data.watch.summary.privateBytes.samples` | Samples that have this measure. |
| `data.watch.summary.privateBytes.available` | False when Windows gave no value. |
| `data.watch.summary.privateBytes.min` | Lowest value. |
| `data.watch.summary.privateBytes.median` | Middle value. |
| `data.watch.summary.privateBytes.p95` | 95th percentile. |
| `data.watch.summary.privateBytes.peak` | Highest value. |
| `data.watch.summary.privateBytes.delta` | Last value minus first. |
| `data.watch.summary.privateBytes.slopePerSecond` | Trend per second. |
| `data.watch.summary.handles.samples` | Samples that have this measure. |
| `data.watch.summary.handles.available` | False when Windows gave no value. |
| `data.watch.summary.handles.min` | Lowest value. |
| `data.watch.summary.handles.median` | Middle value. |
| `data.watch.summary.handles.p95` | 95th percentile. |
| `data.watch.summary.handles.peak` | Highest value. |
| `data.watch.summary.handles.delta` | Last value minus first. |
| `data.watch.summary.handles.slopePerSecond` | Trend per second. |
| `data.watch.summary.threads.samples` | Samples that have this measure. |
| `data.watch.summary.threads.available` | False when Windows gave no value. |
| `data.watch.summary.threads.min` | Lowest value. |
| `data.watch.summary.threads.median` | Middle value. |
| `data.watch.summary.threads.p95` | 95th percentile. |
| `data.watch.summary.threads.peak` | Highest value. |
| `data.watch.summary.threads.delta` | Last value minus first. |
| `data.watch.summary.threads.slopePerSecond` | Trend per second. |
| `data.watch.summary.gdiObjects.samples` | Samples that have this measure. |
| `data.watch.summary.gdiObjects.available` | False when Windows gave no value. |
| `data.watch.summary.gdiObjects.min` | Lowest value. |
| `data.watch.summary.gdiObjects.median` | Middle value. |
| `data.watch.summary.gdiObjects.p95` | 95th percentile. |
| `data.watch.summary.gdiObjects.peak` | Highest value. |
| `data.watch.summary.gdiObjects.delta` | Last value minus first. |
| `data.watch.summary.gdiObjects.slopePerSecond` | Trend per second. |
| `data.watch.summary.userObjects.samples` | Samples that have this measure. |
| `data.watch.summary.userObjects.available` | False when Windows gave no value. |
| `data.watch.summary.userObjects.min` | Lowest value. |
| `data.watch.summary.userObjects.median` | Middle value. |
| `data.watch.summary.userObjects.p95` | 95th percentile. |
| `data.watch.summary.userObjects.peak` | Highest value. |
| `data.watch.summary.userObjects.delta` | Last value minus first. |
| `data.watch.summary.userObjects.slopePerSecond` | Trend per second. |

### Answer of `filedo watch`

| Member | Meaning |
| --- | --- |
| `data.path` | The watched folder or file. |
| `data.mode` | How it watched. |
| `data.events` | Changes seen. |
| `data.created` | Entries created. |
| `data.modified` | Entries modified. |
| `data.deleted` | Entries deleted. |
| `data.renamed` | Entries renamed. |
| `data.overflow` | Times changes came too fast to be listed. |

### Answer of `filedo tail`

| Member | Meaning |
| --- | --- |
| `data.path` | The followed file. |
| `data.lines` | Lines read. |
| `data.truncated` | Lines cut because they were too long. |

### Answer of `filedo tempdir`

| Member | Meaning |
| --- | --- |
| `data.user.TEMP.present` | True when the value is stored. |
| `data.user.TEMP.raw` | The value as stored. |
| `data.user.TEMP.expanded` | The value with variables expanded. |
| `data.user.TEMP.type` | Registry type of the value. |
| `data.user.TEMP.reason` | Why it could not be read. |
| `data.user.TEMP.folder.exists` | True when the folder exists. |
| `data.user.TEMP.folder.writable` | True when it can be written. |
| `data.user.TEMP.folder.driveRoot` | Root of its drive. |
| `data.user.TEMP.folder.driveKind` | Kind of that drive. |
| `data.user.TEMP.folder.freeBytes` | Free space there. |
| `data.machine.TEMP.present` | True when the value is stored. |
| `data.machine.TEMP.raw` | The value as stored. |
| `data.machine.TEMP.expanded` | The value with variables expanded. |
| `data.machine.TEMP.type` | Registry type of the value. |
| `data.machine.TEMP.reason` | Why it could not be read. |
| `data.process.TEMP.value` | TEMP of this process. |
| `data.process.TEMP.matchesUser` | True when it equals the stored user value; null when there is none. |
| `data.user.TMP.present` | True when the value is stored. |
| `data.user.TMP.raw` | The value as stored. |
| `data.user.TMP.expanded` | The value with variables expanded. |
| `data.user.TMP.type` | Registry type of the value. |
| `data.user.TMP.reason` | Why it could not be read. |
| `data.user.TMP.folder.exists` | True when the folder exists. |
| `data.user.TMP.folder.writable` | True when it can be written. |
| `data.user.TMP.folder.driveRoot` | Root of its drive. |
| `data.user.TMP.folder.driveKind` | Kind of that drive. |
| `data.user.TMP.folder.freeBytes` | Free space there. |
| `data.machine.TMP.present` | True when the value is stored. |
| `data.machine.TMP.raw` | The value as stored. |
| `data.machine.TMP.expanded` | The value with variables expanded. |
| `data.machine.TMP.type` | Registry type of the value. |
| `data.machine.TMP.reason` | Why it could not be read. |
| `data.process.TMP.value` | TMP of this process. |
| `data.process.TMP.matchesUser` | True when it equals the stored user value; null when there is none. |
| `data.candidates[].root` | A drive that could hold TEMP. |
| `data.candidates[].kind` | Kind of the drive. |
| `data.candidates[].freeBytes` | Free space. |
| `data.candidates[].totalBytes` | Size. |

### Answer of `filedo tempdir set`

| Member | Meaning |
| --- | --- |
| `data.action` | set or restore. |
| `data.dryRun` | True with --dry-run: nothing was written. |
| `data.note` | When the change takes effect. |
| `data.values.TEMP.present` | New TEMP: true when the value is stored. |
| `data.values.TEMP.type` | New TEMP: registry type of the value. |
| `data.values.TEMP.raw` | New TEMP: the value as stored. |
| `data.values.TMP.present` | New TMP: true when the value is stored. |
| `data.values.TMP.type` | New TMP: registry type of the value. |
| `data.values.TMP.raw` | New TMP: the value as stored. |
| `data.previous.TEMP.present` | Earlier TEMP: true when the value is stored. |
| `data.previous.TEMP.type` | Earlier TEMP: registry type of the value. |
| `data.previous.TEMP.raw` | Earlier TEMP: the value as stored. |
| `data.previous.TMP.present` | Earlier TMP: true when the value is stored. |
| `data.previous.TMP.type` | Earlier TMP: registry type of the value. |
| `data.previous.TMP.raw` | Earlier TMP: the value as stored. |
| `data.folder` | The folder TEMP and TMP are set to. |

### Answer of `filedo tempdir restore`

| Member | Meaning |
| --- | --- |
| `data.action` | set or restore. |
| `data.dryRun` | True with --dry-run: nothing was written. |
| `data.note` | When the change takes effect. |
| `data.values.TEMP.present` | New TEMP: true when the value is stored. |
| `data.values.TEMP.type` | New TEMP: registry type of the value. |
| `data.values.TEMP.raw` | New TEMP: the value as stored. |
| `data.values.TMP.present` | New TMP: true when the value is stored. |
| `data.values.TMP.type` | New TMP: registry type of the value. |
| `data.values.TMP.raw` | New TMP: the value as stored. |
| `data.previous.TEMP.present` | Earlier TEMP: true when the value is stored. |
| `data.previous.TEMP.type` | Earlier TEMP: registry type of the value. |
| `data.previous.TEMP.raw` | Earlier TEMP: the value as stored. |
| `data.previous.TMP.present` | Earlier TMP: true when the value is stored. |
| `data.previous.TMP.type` | Earlier TMP: registry type of the value. |
| `data.previous.TMP.raw` | Earlier TMP: the value as stored. |
| `data.fromSavedRecord` | True when the saved earlier values were used. |

### Answer of `filedo assistant`

The answer has no `data`, `numbers` or `items` members of its own.

### Answer of `filedo probe-port`

| Member | Meaning |
| --- | --- |
| `numbers.targets` | Addresses probed. |
| `numbers.open` | Addresses that are open. |
| `numbers.failed` | Addresses that are not open. |
| `numbers.elapsedMs` | Time taken, in milliseconds. |
| `data.targets[].target` | The address as asked. |
| `data.targets[].host` | Host. |
| `data.targets[].port` | Port. |
| `data.targets[].verdict` | open, refused, timeout, dns-error or error. |
| `data.targets[].elapsedMs` | Time taken, in milliseconds. |
| `data.targets[].error` | Why it is not open. |
| `data.targetCount` | Addresses probed. |
| `data.openCount` | Open ones. |
| `data.failedCount` | Ones not open. |
| `data.timeoutMs` | The --timeout, in milliseconds. |
| `data.concurrency` | Probes made at once. |
| `data.elapsedMs` | Time taken, in milliseconds. |
| `data.allOpen` | True when every address is open. |

### Answer of `filedo ping`

| Member | Meaning |
| --- | --- |
| `numbers.sent` | Echo requests sent. |
| `numbers.received` | Echo replies received. |
| `numbers.lost` | Echo requests with no reply. |
| `numbers.rttMs` | Average round-trip time, in milliseconds. |
| `numbers.elapsedMs` | Total time taken, in milliseconds. |
| `data.host` | The host or IP address as asked. |
| `data.address` | Resolved IPv4 or IPv6 address. |
| `data.family` | Address family, ipv4 or ipv6. |
| `data.reachable` | True when at least one echo reply was received. |
| `data.verdict` | reachable, timeout, unreachable, ttl-expired, dns-error or error. |
| `data.sent` | Echo requests sent. |
| `data.received` | Echo replies received. |
| `data.lost` | Echo requests with no reply. |
| `data.count` | Requested echo count. |
| `data.timeoutMs` | Per-request --timeout, in milliseconds. |
| `data.minRttMs` | Shortest reply round-trip time, in milliseconds. |
| `data.avgRttMs` | Average reply round-trip time, in milliseconds. |
| `data.maxRttMs` | Longest reply round-trip time, in milliseconds. |
| `data.elapsedMs` | Total time taken, in milliseconds. |
| `data.error` | Why the host did not answer. |
| `data.replies[].sequence` | 1-based echo sequence number. |
| `data.replies[].verdict` | reply, timeout, unreachable, ttl-expired or error. |
| `data.replies[].address` | Replying IP address. |
| `data.replies[].rttMs` | Round-trip or elapsed time, in milliseconds. |
| `data.replies[].ttl` | Reply TTL on IPv4. |
| `data.replies[].error` | Why this echo request did not get a reply. |

### Answer of `filedo fetch check`

| Member | Meaning |
| --- | --- |
| `numbers.elapsedMs` | Response time, in milliseconds. |
| `numbers.statusCode` | HTTP status code. |
| `data.url` | The address asked. |
| `data.finalUrl` | The address after redirects. |
| `data.method` | HTTP method used. |
| `data.statusCode` | HTTP status code. |
| `data.status` | HTTP status line. |
| `data.contentType` | Content type. |
| `data.contentLength` | Content length in bytes; -1 when the server did not say. |
| `data.lastModified` | Last-Modified response header. |
| `data.etag` | ETag response header. |
| `data.elapsedMs` | Response time, in milliseconds. |
| `data.healthy` | True for a status of 200 to 299. |
| `data.redirects[].statusCode` | Status of a redirect. |
| `data.redirects[].url` | Address that redirected. |
| `data.redirects[].location` | Where it pointed. |
| `data.tls.version` | TLS version. |
| `data.tls.subject` | Certificate subject. |
| `data.tls.issuer` | Certificate issuer. |
| `data.tls.dnsNames` | Names the certificate covers. |
| `data.tls.notBefore` | Start of validity. |
| `data.tls.notAfter` | End of validity. |
| `data.tls.daysRemaining` | Days left. |
| `data.tls.valid` | True when the certificate is valid. |
| `data.tls.expired` | True when it expired. |
| `data.tls.expiredOn` | Date it expired. |
| `data.tls.verifyError` | Why it is not valid. |
| `data.tls.fingerprint` | SHA-256 fingerprint of the leaf certificate, lowercase hex. |
| `data.tls.fingerprintPin` | SHA-256 fingerprint of the leaf certificate as SHA256:<base64> without padding. |
| `data.tls.fingerprintMatched` | True when the certificate matched --fingerprint, false when it did not. |
| `data.tls.expectedFingerprint` | Expected SHA-256 fingerprint in lowercase hex, when --fingerprint did not match. |

### Answer of `filedo fetch get`

| Member | Meaning |
| --- | --- |
| `numbers.bytesWritten` | Size of the saved file in bytes. |
| `numbers.elapsedMs` | Time taken, in milliseconds. |
| `data.url` | The address asked. |
| `data.finalUrl` | The address after redirects. |
| `data.destination` | The file written. |
| `data.bytesWritten` | Size of the saved file in bytes. |
| `data.resumed` | True when an earlier download was continued. |
| `data.resumedFrom` | Bytes already there. |
| `data.algo` | Checksum algorithm. |
| `data.checksum` | Checksum of the download. |
| `data.verified` | True when the expected checksum was given and matched. |
| `data.expected` | The expected checksum, when the download did not match it. |
| `data.lastModified` | Last-Modified response header. |
| `data.etag` | ETag response header. |
| `data.elapsedMs` | Time taken, in milliseconds. |
| `data.sha256` | SHA-256 of the downloaded file. |
| `data.algorithm` | The checksum algorithm (sha256). |
| `data.sizeBytes` | Size in bytes of the downloaded file. |

### Answer of `filedo power`

| Member | Meaning |
| --- | --- |
| `data.action` | The action asked for. |
| `data.sleep` | status: true when the computer has a sleep state. |
| `data.hibernate` | status: true when hibernation is available. |
| `data.modernStandby` | status: true when the computer has Modern Standby in place of the usual sleep. |
| `data.wakeTimers` | status: allowed, blocked or unknown: whether --wake-after can wake this computer. |
| `data.screen` | status: false when this copy runs in a background session, which has no screen. |
| `data.switchOn` | status: true when the Settings switch lets other programs change the power state. |
| `data.accepted` | True when Windows took the request, or the packet was sent. It does not say that the change happened. |
| `data.delayMs` | Waiting time before the change, in milliseconds. |
| `data.forced` | shutdown, restart: true when programs are closed by force. |
| `data.reopenApps` | restart: true when Windows signs in again and reopens programs. |
| `data.note` | What can still stop the change, or how to check it. |
| `data.sleptMs` | sleep, hibernate: how long the computer slept, in milliseconds. |
| `data.startedAt` | sleep, hibernate: when it went to sleep (UTC). |
| `data.wokeAt` | sleep, hibernate: when it woke (UTC). |
| `data.wakeAt` | sleep, hibernate: the time asked for with --wake-after (UTC). |
| `data.mac` | wake: the adapter address the packet was sent for. |
| `data.networks` | wake: number of networks the packet was sent into. |
| `data.cancelled` | cancel: true when something was waiting and was stopped. |
| `data.id` | --no-wait: number of the run that carries out the change. |
| `data.status` | --no-wait: state of that run. |
| `data.logPath` | --no-wait: log of that run. |
| `data.program` | --no-wait: the program of that run. |

### Answer of `filedo vm start`

| Member | Meaning |
| --- | --- |
| `data.name` | Name of the guest. |
| `data.id` | Id of the guest. |
| `data.state` | State after the command. |
| `data.changed` | True when the state was changed. |
| `data.was` | State before the command. |

### Answer of `filedo vm stop`

The same members as the answer of `filedo vm start`.

### Answer of `filedo vm save`

The same members as the answer of `filedo vm start`.

### Answer of `filedo vm restart`

The same members as the answer of `filedo vm start`.

### Answer of `filedo vm resume`

The same members as the answer of `filedo vm start`.

### Answer of `filedo can`

| Member | Meaning |
| --- | --- |
| `data.supported` | True when this copy has what was asked. |
| `data.command` | The command recognised. |
| `data.asked` | The options and words asked. |
| `data.missing[].word` | A word this copy does not have. |
| `data.missing[].nearest` | The closest word it has. |
| `data.missing[].values` | The values it takes there. |
| `data.newerCopy.path` | A newer FileDO on this PC. |
| `data.newerCopy.version` | Its version. |

### Answer of `filedo copies`

| Member | Meaning |
| --- | --- |
| `data.copies[].path` | A FileDO program found. |
| `data.copies[].version` | Its version. |
| `data.copies[].default` | True for the one a bare filedo starts. |
| `data.copies[].self` | True for the one answering. |
| `data.copies[].carried` | True when another product carries it. |
| `data.copies[].host` | Product whose folder it lies in. |
| `data.copies[].older` | True when a newer copy exists. |
| `data.newest.path` | The newest copy. |
| `data.newest.version` | Its version. |

### Answer of `filedo mcp`

The answer has no `data`, `numbers` or `items` members of its own.

### Answer of `filedo engine serve`

The answer has no `data`, `numbers` or `items` members of its own.

### Answer of `filedo vd new`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the container file or partition in bytes. |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.encrypted` | True when a credential is needed to open it. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the container file or partition in bytes. |
| `data.label` | Volume label. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.diskGuid` | GUID of the physical disk, for a partition disk. |

### Answer of `filedo vd mount`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.driveLetter` | Drive letter of the volume. |
| `data.mountPath` | Where the volume is mounted. |
| `data.volumeGuid` | Windows GUID path of the volume. |
| `data.readOnly` | True when the volume is read-only. |
| `data.formatted` | True when this mount formatted a new volume. |
| `data.transport` | How the disk is attached: iscsi. |
| `data.ramDirty` | True for a writable ram container, whose changes are in memory until saved. |
| `data.autoRepair` | Outcome of the automatic check: clean, repaired or failed; absent when no check ran. |

### Answer of `filedo vd run`

| Member | Meaning |
| --- | --- |
| `numbers.plannedSteps` | Steps a dry run would run. |
| `numbers.totalSteps` | Steps given. |
| `numbers.succeededSteps` | Steps that succeeded. |
| `numbers.failedSteps` | Steps that failed. |
| `numbers.skippedSteps` | Steps not run. |
| `numbers.stoppedSteps` | Steps that were stopped. |
| `numbers.unmountRetries` | Retries the unmount needed. |
| `numbers.dirtyBytesFlushed` | Changed bytes of a ram container saved to its file. |
| `data.dryRun` | True for a dry run. |
| `data.verb` | vd run, in a dry run. |
| `data.container` | Path of the container. |
| `data.containerId` | Id of the container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.encrypted` | True when a credential is needed to open it. |
| `data.driveLetter` | Drive letter used, or asked for in a dry run. |
| `data.mountPath` | Where the volume is mounted. |
| `data.readOnly` | True when the volume is read-only. |
| `data.formatted` | True when the mount formatted a new volume. |
| `data.verifyRequested` | True when --verify was asked. |
| `data.nosave` | True when a dry run was asked not to save. |
| `data.inputMode` | How the steps were given. |
| `data.stopOnError` | True when a failed step stops the rest. |
| `data.undoFeasible` | False in a dry run: there is nothing to undo. |
| `data.undoStorage` | none in a dry run. |
| `data.totalSteps` | Steps given. |
| `data.steps[].step` | Number of the step. |
| `data.steps[].name` | Name of the step, when it has one. |
| `data.steps[].command` | The command of the step, passwords hidden. |
| `data.steps[].gates` | Conditions the step waits on. |
| `data.steps[].verb` | Command word of the step. |
| `data.steps[].status` | How the step ended. |
| `data.steps[].verdict` | Verdict of the step. |
| `data.steps[].exitCode` | Exit code of the step. |
| `data.steps[].reason` | Why it ended so. |
| `data.steps[].message` | Message of the step. |
| `data.steps[].elapsedMs` | Time the step took, in milliseconds. |
| `data.steps[].numbers` | The numbers that step answered with. |
| `data.steps[].artifacts` | Files that step made, by role. |
| `data.steps[].undo.available` | True when the step can be undone. |
| `data.steps[].undo.storage` | Where its undo record is kept. |
| `data.steps[].undo.runId` | History run id to undo it. |
| `data.steps[].undo.command` | Command that undoes it. |
| `data.steps[].moreItems` | Entries of the step left out. |
| `data.steps[].filesLeft` | Files the step left behind. |
| `data.steps[].reports` | Report files of the step. |
| `data.steps[].detailFile` | Detail file of the step. |
| `data.truncated` | True when not every step is listed. |
| `data.moreSteps` | Steps left out of the list. |
| `data.outputs` | Files and undo ids of the steps, by step name. |
| `data.undoRuns[].step` | Step that can be undone. |
| `data.undoRuns[].name` | Its name. |
| `data.undoRuns[].command` | Its command. |
| `data.undoRuns[].runId` | History run id to undo it. |
| `data.undoRuns[].storage` | Where the undo record is kept. |
| `data.saved` | True when the changes are in the container file. |
| `data.unmounted` | True when the volume was unmounted. |
| `data.verified` | True when --verify ran and found no damage. |
| `data.elapsedMs` | Time of the whole session, in milliseconds. |
| `data.stoppedOnError` | True when a failed step stopped the run. |
| `data.failedStep` | Number of that step. |
| `data.stoppedOnGate` | True when a condition that was not met stopped the run. |
| `data.gateFailedStep` | Number of that step. |
| `data.saveSkipped` | True when a ram container was not saved. |
| `data.saveSkipReason` | Why it was not saved. |
| `data.cacheFlushed` | True when the Windows cache was flushed before the save. |
| `data.dirtyBytesFlushed` | Changed bytes saved to the file. |
| `data.ramRollback` | True when the changes in memory were dropped. |
| `data.saveError` | Why the save failed. |
| `data.unmountCloseMode` | clean, unclean or nosave. |
| `data.unmountRetries` | Retries the unmount needed. |
| `data.unmountWaitedMs` | Time spent on those retries, in milliseconds. |
| `data.unmountHolders[].pid` | Process id of a program holding the volume. |
| `data.unmountHolders[].name` | Name of that program. |
| `data.unmountHolders[].service` | Its Windows service name, when it is a service. |
| `data.unmountDeviceHolder` | What Windows says holds the device. |
| `data.unmountError` | Why the unmount failed. |
| `data.verifySkipped` | True when the asked verify did not run. |
| `data.verifySkipReason` | Why it did not run. |
| `data.verifyResult.verified` | True when no damage was found. |
| `data.verifyResult.clean` | True when the container was closed cleanly. |
| `data.verifyResult.fromBackup` | True when only the backup header opened. |
| `data.verifyResult.backupStatus` | State of the backup header. |
| `data.verifyResult.clustersAllocated` | Clusters that hold data. |
| `data.verifyResult.clustersRead` | Clusters read. |
| `data.verifyResult.problems` | Damage found. |
| `data.verifyResult.notes` | Remarks of the check. |

The member names below `data.outputs` come from the run itself.

The member names below `data.steps[].numbers` come from the run itself.

The member names below `data.steps[].artifacts` come from the run itself.

### Answer of `filedo vd unmount`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.driveLetter` | Drive letter of the volume. |
| `data.mountPath` | Where the volume is mounted. |
| `data.closeMode` | clean, unclean or nosave. |
| `data.clean` | True when it was closed cleanly. |
| `data.dirty` | The opposite of clean. |
| `data.serverAlive` | False when its block server had already gone. |
| `data.nosave` | True when the final save was asked to be left out. |
| `data.forced` | True when force was asked. |

### Answer of `filedo vd info`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the container file or partition in bytes. |
| `numbers.clustersAllocated` | Clusters that hold data. |
| `numbers.clusterCount` | Clusters the volume can hold. |
| `numbers.mountCount` | Times it was mounted. |
| `numbers.count` | Containers answered for, when several were asked. |
| `data.path` | Path of the container, or the locator of a partition disk. |
| `data.containerId` | Id of the container. |
| `data.formatVersion` | Container format version, major.minor. |
| `data.versionMajor` | Major number of the format version. |
| `data.versionMinor` | Minor number of the format version. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.encrypted` | True when a credential is needed to open it. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the container file or partition in bytes. |
| `data.clustersAllocated` | Clusters that hold data. |
| `data.clusterCount` | Clusters the volume can hold. |
| `data.clean` | True when it was closed cleanly. |
| `data.dirty` | The opposite of clean. |
| `data.saveInProgress` | True when a save of a ram container was cut short. |
| `data.mountCount` | Times it was mounted. |
| `data.mounted` | True when it is mounted now. |
| `data.driveLetter` | Drive letter of the volume. Only when mounted. |
| `data.mountPath` | Where the volume is mounted. Only when mounted. |
| `data.readOnly` | True when it is mounted read-only. Only when mounted. |
| `data.lastGoodSave` | Time of the last complete save, when there was one. |
| `data.createdAt` | When the container was created, when recorded. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.count` | Containers answered for, when several were asked. |
| `data.disks[]` | One entry per container, with the members above, when several were asked. |

Each element of `data.disks[]` also carries the `data` members above that describe one part.

### Answer of `filedo vd verify`

| Member | Meaning |
| --- | --- |
| `numbers.clustersAllocated` | Clusters that hold data. |
| `numbers.clustersRead` | Clusters read. |
| `numbers.resumedClusters` | Clusters taken over from an interrupted run. |
| `numbers.problems` | Number of problems found. |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the container file or partition in bytes. |
| `numbers.count` | Containers checked, when several were asked. |
| `data.path` | Path of the container, or the locator of a partition disk. |
| `data.containerId` | Id of the container. |
| `data.verified` | True when no damage was found. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.clean` | True when it was closed cleanly. |
| `data.dirty` | The opposite of clean. |
| `data.fromBackup` | True when only the backup header opened. |
| `data.backupStatus` | State of the backup header. |
| `data.saveInProgress` | True when a save of a ram container was cut short. |
| `data.clustersAllocated` | Clusters that hold data. |
| `data.clustersRead` | Clusters read. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the container file or partition in bytes. |
| `data.problems` | Damage found. |
| `data.notes` | Remarks of the check. |
| `data.resumed` | True when an interrupted run was continued. |
| `data.resumedClusters` | Clusters taken over from it. |
| `data.count` | Containers checked, when several were asked. |
| `data.disks[]` | One entry per container, with the members above, when several were asked. |

Each element of `data.disks[]` also carries the `data` members above that describe one part.

### Answer of `filedo vd export`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.bytesWritten` | Bytes written to the output. |
| `numbers.resumedBytes` | Bytes taken over from an interrupted run. |
| `data.source` | The container exported. |
| `data.output` | The file or folder written. |
| `data.format` | Format of the output. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.bytesWritten` | Bytes written to the output. |
| `data.encrypted` | False: an export is not encrypted. |
| `data.sourceEncrypted` | True when the source needs a credential. |
| `data.resumed` | True when an interrupted run was continued. |
| `data.resumedBytes` | Bytes taken over from it. |

### Answer of `filedo vd save`

| Member | Meaning |
| --- | --- |
| `numbers.dirtyBytesFlushed` | Changed bytes saved to the file. |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.driveLetter` | Drive letter of the volume. |
| `data.mountPath` | Where the volume is mounted. |
| `data.saved` | True when the container file holds the changes. |
| `data.cacheFlushed` | True when the Windows cache was flushed first. |
| `data.dirtyBytesFlushed` | Changed bytes saved to the file. |

### Answer of `filedo vd compact`

| Member | Meaning |
| --- | --- |
| `numbers.bytesBefore` | File size before, in bytes. |
| `numbers.bytesAfter` | File size after, in bytes. |
| `numbers.freedBytes` | Bytes freed. |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.bytesBefore` | File size before, in bytes. |
| `data.bytesAfter` | File size after, in bytes. |
| `data.freedBytes` | Bytes freed. |

### Answer of `filedo vd grow`

| Member | Meaning |
| --- | --- |
| `numbers.previousVolumeBytes` | Volume size before, in bytes. |
| `numbers.volumeBytes` | Volume size after, in bytes. |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.previousVolumeBytes` | Volume size before, in bytes. |
| `data.volumeBytes` | Volume size after, in bytes. |

### Answer of `filedo vd format`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.filesystem` | File system written. |
| `data.label` | Volume label. |
| `data.formatted` | True when the volume was formatted. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |

### Answer of `filedo vd chkdsk`

| Member | Meaning |
| --- | --- |
| `numbers.chkdskExit` | Exit code of chkdsk. |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.mode` | Which check ran. |
| `data.fix` | True when a repair was asked. |
| `data.chkdskExit` | Exit code of chkdsk. |
| `data.ok` | True when the outcome is good. |
| `data.clean` | True when the container is now marked closed cleanly. |
| `data.dirty` | The opposite of clean. |
| `data.summary` | What the check found, in words. |

### Answer of `filedo vd seal`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the new container file in bytes. |
| `numbers.resumedClusters` | Clusters taken over from an interrupted run. |
| `data.action` | seal or clone. |
| `data.source` | The container or partition copied from. |
| `data.output` | The new container file. |
| `data.containerId` | Id of the new container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.encrypted` | True when a credential is needed to open it. |
| `data.readOnly` | True for a sealed container, which stays read-only. |
| `data.nopass` | True when the copy was asked to have no password. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the new container file in bytes. |
| `data.resumed` | True when an interrupted run was continued. |

### Answer of `filedo vd clone`

The same members as the answer of `filedo vd seal`.

### Answer of `filedo vd pass`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.credentialChanged` | True when the credential was changed. |
| `data.keyfile` | True when the new credential is a keyfile. |

### Answer of `filedo vd destroy`

| Member | Meaning |
| --- | --- |
| `numbers.freedBytes` | Bytes freed. |
| `data.path` | Path of the container file. Absent for a partition disk. |
| `data.containerId` | Id of the container. |
| `data.name` | Registered name, for a partition disk. |
| `data.locator` | Locator of the partition, for a partition disk. |
| `data.carrier` | partition, for a partition disk; absent for a container file. |
| `data.wiped` | True when the content was overwritten before removal. |
| `data.freedBytes` | Bytes freed. |
| `data.forgottenNames` | Registered names removed with a container file. |
| `data.artifactsRemaining` | False: nothing of the container is left. |

### Answer of `filedo vd list`

| Member | Meaning |
| --- | --- |
| `numbers.count` | Registered containers. |
| `numbers.mounted` | How many of them are mounted. |
| `data.count` | Registered containers. |
| `data.mounted` | How many of them are mounted. |
| `data.disks[].name` | Registered name of the container. |
| `data.disks[].path` | Path of the container file; empty for a partition disk. |
| `data.disks[].locator` | Locator of the partition, for a partition disk. |
| `data.disks[].carrier` | file or partition. |
| `data.disks[].containerId` | Id of the container. |
| `data.disks[].profile` | Container profile: plain, fast, ram or vault. |
| `data.disks[].protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.disks[].logicalBytes` | Size of the volume inside, in bytes. |
| `data.disks[].fileBytes` | Size of the container file or partition in bytes. |
| `data.disks[].state` | ok, missing, unreadable or different for a file; for a partition disk, whether its partition is there. |
| `data.disks[].mounted` | True when it is mounted now. |
| `data.disks[].driveLetter` | Drive letter of the volume. Only when mounted. |
| `data.disks[].mountPath` | Where the volume is mounted. Only when mounted. |
| `data.disks[].readOnly` | True when it is mounted read-only; absent otherwise. |
| `data.disks[].autoMount` | True when a logon task mounts it. |
| `data.disks[].shared` | True when it is shared with FMS for Windows. |
| `data.disks[].rootName` | Name of the shared folder. Only when shared. |
| `data.disks[].holder` | Who holds the shared disk: none, file-do, fms-service, fms-session or unknown. |
| `data.disks[].sharedState` | closed, opening, open, closing, failed, locked or unknown. Only when shared. |

### Answer of `filedo vd status`

| Member | Meaning |
| --- | --- |
| `numbers.disks` | Rows of the snapshot. |
| `data.snapshot.schema` | filedo.vd-status. |
| `data.snapshot.version` | Major version of the snapshot. |
| `data.snapshot.at` | When the snapshot was taken. |
| `data.snapshot.packaged` | True in the Microsoft Store build. |
| `data.snapshot.transport.ready` | True when this computer can mount. |
| `data.snapshot.transport.initiator_service` | State of the Windows iSCSI initiator service. |
| `data.snapshot.transport.reason` | Why it cannot mount; empty when it can. |
| `data.snapshot.disks[].kind` | container or image. |
| `data.snapshot.disks[].name` | Registered name; empty for an unregistered container. |
| `data.snapshot.disks[].path` | Path of the file; empty for a partition disk. |
| `data.snapshot.disks[].container_id` | Id of the container. |
| `data.snapshot.disks[].carrier` | file or partition. |
| `data.snapshot.disks[].locator` | Locator of the partition, for a partition disk. |
| `data.snapshot.disks[].registered` | True when the registry names it. |
| `data.snapshot.disks[].file` | ok, missing, different or unreadable. |
| `data.snapshot.disks[].file_error` | Why the file is unreadable. |
| `data.snapshot.disks[].profile` | Container profile: plain, fast, ram, sealed or vault. |
| `data.snapshot.disks[].protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.snapshot.disks[].logical_size` | Size of the volume inside, in bytes. |
| `data.snapshot.disks[].clean` | True when it was closed cleanly; null when not known. |
| `data.snapshot.disks[].last_good_save` | Time of the last complete save, or null. |
| `data.snapshot.disks[].auto` | True when a logon task mounts it. |
| `data.snapshot.disks[].letter` | Drive letter of a mounted image. |
| `data.snapshot.disks[].mounted_at` | When an image was mounted. |
| `data.snapshot.disks[].mount` | The mount, or null when not mounted. |
| `data.snapshot.disks[].mount.letter` | Drive letter of the volume. |
| `data.snapshot.disks[].mount.mount_path` | Where the volume is mounted. |
| `data.snapshot.disks[].mount.volume_guid` | Windows GUID path of the volume. |
| `data.snapshot.disks[].mount.read_only` | True when the volume is read-only. |
| `data.snapshot.disks[].mount.mounted_at` | When it was mounted. |
| `data.snapshot.disks[].mount.server_alive` | False when its block server has gone. |
| `data.snapshot.disks[].mount.ram` | State of a ram buffer, or null. |
| `data.snapshot.disks[].mount.ram.dirty_bytes` | Changed bytes not saved yet. |
| `data.snapshot.disks[].mount.ram.saving` | True while a save is running. |
| `data.snapshot.disks[].mount.ram.last_good_save` | Time of the last complete save, or null. |
| `data.snapshot.disks[].mount.ram.save_error` | Error of the last save, while saving fails. |
| `data.snapshot.disks[].shared` | True when it is shared with FMS for Windows. |
| `data.snapshot.disks[].root_name` | Name of the shared folder. |
| `data.snapshot.disks[].holder` | Who holds the shared disk: none, file-do, fms-service, fms-session or unknown. |
| `data.snapshot.disks[].shared_state` | closed, opening, open, closing, failed, locked or unknown. |
| `data.snapshot.disks[].autostart` | True when the holder opens it at startup. |
| `data.snapshot.disks[].has_stored_key` | True when the holder stores its credential. |
| `data.snapshot.disks[].save_in_progress` | True when a save of a ram disk was interrupted. |
| `data.snapshot.disks[].open_handles` | Files the paired devices hold open. |
| `data.snapshot.disks[].share_read_only` | True when it is shared read-only. |
| `data.snapshot.disks[].recovery.kind` | Kind of the latest automatic recovery. |
| `data.snapshot.disks[].recovery.state` | State of that recovery. |
| `data.snapshot.disks[].recovery.check` | Result of the check made by it. |
| `data.snapshot.disks[].recovery.at` | When it happened. |
| `data.snapshot.disks[].recovery.attempts` | Attempts made. |
| `data.snapshot.disks[].recovery.reason` | Why it ended this way. |
| `data.snapshot.guard.installed` | True when the shutdown guard task exists. |
| `data.snapshot.guard.running` | True when its watcher is running. |
| `data.snapshot.guard.last_run` | When the guard last ran, or null. |
| `data.snapshot.guard.ended` | How the last session ended. |
| `data.snapshot.guard.containers[].name` | Name of a container of the last run. |
| `data.snapshot.guard.containers[].path` | Its path. |
| `data.snapshot.guard.containers[].action` | save or unmount. |
| `data.snapshot.guard.containers[].outcome` | saved, unmounted, skipped or unfinished. |
| `data.snapshot.guard.containers[].reason` | Why it ended this way. |
| `data.snapshot.guard.containers[].bytes_saved` | Bytes the save wrote. |
| `data.snapshot.sharing.known` | False when the shared disks could not be listed; the block is absent otherwise. |
| `data.snapshot.sharing.reason` | Why they could not be listed. |
| `data.snapshot.fms.availability` | Whether FMS for Windows can be reached. |
| `data.snapshot.fms.mode` | service, session or unknown. |

### Answer of `filedo vd add`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the container file or partition in bytes. |
| `data.name` | Registered name of the container. |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the container file or partition in bytes. |

### Answer of `filedo vd forget`

| Member | Meaning |
| --- | --- |
| `data.name` | Registered name of the container. |
| `data.path` | Path of the file, or the locator of a partition disk. |
| `data.containerId` | Id of the container. |
| `data.carrier` | file or partition. |

### Answer of `filedo vd auto`

| Member | Meaning |
| --- | --- |
| `data.name` | Registered name of the container. |
| `data.path` | Path of the container. Only when turned on. |
| `data.autoMount` | True when a logon task mounts it from now on. |
| `data.trigger` | When the task mounts: logon. |
| `data.taskName` | Name of the scheduled task. |
| `data.taskRemoved` | True when auto off removed a task. |

### Answer of `filedo vd share`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.shared` | True after on, false after off. |
| `data.rootName` | Name of the shared folder. |
| `data.readOnly` | True when shared read-only. |
| `data.alreadyUnshared` | True when off found it not shared. |

### Answer of `filedo vd open`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. |
| `data.containerId` | Id of the container. |
| `data.rootName` | Name of the shared folder. |
| `data.state` | open. |
| `data.alreadyOpen` | True when it was open before. |

### Answer of `filedo vd close`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. |
| `data.state` | closed. |
| `data.alreadyClosed` | True when it was closed before. |
| `data.forced` | True when it was closed with files still open. |

### Answer of `filedo vd autostart`

| Member | Meaning |
| --- | --- |
| `data.path` | Path of the container file. |
| `data.autostart` | True when the holder opens it at startup. |
| `data.hasStoredKey` | True when the holder stores its credential. |
| `data.credentialVerified` | True when the credential was proved on the container before it was stored. |

### Answer of `filedo vd stop`

| Member | Meaning |
| --- | --- |
| `numbers.mounted` | Mounted containers: 0. |
| `data.running` | False: no block server is running. |
| `data.mounted` | Mounted containers: 0. |

### Answer of `filedo vd autorepair`

| Member | Meaning |
| --- | --- |
| `data.repairOnMount` | True when a disk is checked while it is mounted. |
| `data.repairOnSight` | True when disks are repaired as soon as FileDO sees them. |

### Answer of `filedo vd disks`

| Member | Meaning |
| --- | --- |
| `numbers.count` | Physical disks listed. |
| `data.available` | False in the Microsoft Store build. |
| `data.reason` | store-build, when not available. |
| `data.count` | Physical disks listed. |
| `data.disks[].number` | Number of the physical disk. |
| `data.disks[].guid` | GUID of the disk. |
| `data.disks[].model` | Model of the disk. |
| `data.disks[].vendor` | Vendor of the disk. |
| `data.disks[].bus` | Bus the disk is attached by. |
| `data.disks[].size` | Size of the disk in bytes. |
| `data.disks[].style` | Partition style. |
| `data.disks[].logical_sector` | Logical sector size in bytes. |
| `data.disks[].physical_sector` | Physical sector size in bytes. |
| `data.disks[].online` | True when the disk is online. |
| `data.disks[].read_only` | True when the disk is read-only. |
| `data.disks[].removable` | True for removable media. |
| `data.disks[].serial_present` | True when the disk reports a serial number. |
| `data.disks[].system` | True for the system disk. |
| `data.disks[].usable` | True when a partition disk can be made on it. |
| `data.disks[].reason` | Why it cannot be used. |
| `data.disks[].warning` | What to know before using it. |
| `data.disks[].partitions[].number` | Number of the partition. |
| `data.disks[].partitions[].guid` | GUID of the partition. |
| `data.disks[].partitions[].offset` | Start of the partition in bytes. |
| `data.disks[].partitions[].length` | Length of the partition in bytes. |
| `data.disks[].partitions[].type` | Partition type GUID. |
| `data.disks[].partitions[].kind` | What the partition type means. |
| `data.disks[].partitions[].name` | Name of the partition. |
| `data.disks[].partitions[].attributes` | Attribute bits of the partition. |
| `data.disks[].partitions[].fileDO` | True for a partition of the FileDO type. |
| `data.disks[].partitions[].letters` | Drive letters on it. |
| `data.disks[].partitions[].registered` | Registered name of the partition disk on it. |
| `data.disks[].free[].offset` | Start of the free extent in bytes. |
| `data.disks[].free[].length` | Length of the free extent in bytes. |
| `data.disks[].free[].usable` | True when a partition disk can be made there. |
| `data.disks[].free[].reason` | Why it cannot be used. |
| `data.disks[].free[].before` | What stands before the extent. |
| `data.disks[].free[].after` | What stands after the extent. |

### Answer of `filedo vd image`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Size of the container file or partition in bytes. |
| `data.source` | Locator of the partition copied. |
| `data.output` | The container file written. |
| `data.containerId` | Id of the container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Size of the container file or partition in bytes. |

### Answer of `filedo vd adopt`

| Member | Meaning |
| --- | --- |
| `numbers.logicalBytes` | Size of the volume inside, in bytes. |
| `numbers.fileBytes` | Length of the partition in bytes. |
| `data.name` | Registered name of the container. |
| `data.locator` | Locator of the partition. |
| `data.carrier` | partition. |
| `data.containerId` | Id of the container. |
| `data.profile` | Container profile: plain, fast, ram or vault. |
| `data.protection` | How the container is protected, such as obfuscated or encrypted. |
| `data.logicalBytes` | Size of the volume inside, in bytes. |
| `data.fileBytes` | Length of the partition in bytes. |
| `data.unfinished` | True when the partition holds no container because its creation never finished. |
| `data.diskGuid` | GUID of the physical disk. |

### Answer of `filedo vd guard`

| Member | Meaning |
| --- | --- |
| `numbers.leftBehind` | Containers the last run did not save or unmount. |
| `data.installed` | True when the guard task exists. |
| `data.running` | True when its watcher is running. |
| `data.taskName` | Name of the scheduled task. |
| `data.watcherStopRequested` | True when off asked a running watcher to stop. |
| `data.lastRun` | When the guard last ran. |
| `data.summary` | What the last run did. |
| `data.leftBehind` | Containers the last run did not save or unmount. |

### Answer of `filedo vd register`

| Member | Meaning |
| --- | --- |
| `numbers.entriesAffected` | Shell entries written. |
| `numbers.verbCount` | Menu verbs registered. |
| `data.scope` | Whose registry was written: the current user or all users. |
| `data.entriesAffected` | Shell entries written or removed. |
| `data.progId` | File type id of .fdd. |
| `data.extension` | The file extension, .fdd. |
| `data.verbCount` | Menu verbs registered. |
| `data.stoodDown` | True when nothing was written because another copy holds .fdd. |
| `data.stoodDownReason` | packaged-menu-installed or all-users-registered. |

### Answer of `filedo vd unregister`

| Member | Meaning |
| --- | --- |
| `numbers.entriesAffected` | Shell entries removed. |
| `data.scope` | Whose registry was written: the current user or all users. |
| `data.entriesAffected` | Shell entries written or removed. |
| `data.progId` | File type id of .fdd. |
| `data.extension` | The file extension, .fdd. |

### Answer of `filedo android log`

| Member | Meaning |
| --- | --- |
| `numbers.lines` | Logcat lines returned. |
| `numbers.totalMatched` | Matching logcat lines seen before the line limit. |
| `numbers.scanned` | Logcat lines scanned during a dump read. |
| `numbers.cleared` | 1 when the logcat buffer was cleared before reading. |
| `numbers.elapsedMs` | Time spent reading or waiting on logcat, in milliseconds. |
| `numbers.attempts` | Logcat wait attempts made when --contains is used. |
| `numbers.linesScanned` | Logcat lines scanned while waiting for --contains. |
| `data.cleared` | True when the logcat buffer was cleared. |
| `data.lines` | Returned logcat lines, kept up to the limit in chronological order. |
| `data.count` | Number of logcat lines returned. |
| `data.totalMatched` | Matching logcat lines seen before the line limit. |
| `data.scanned` | Logcat lines scanned during a dump read. |
| `data.limit` | Effective line limit applied to the read. |
| `data.effectiveLimit` | Line limit after capping to the maximum. |
| `data.limitCapped` | True when the requested limit exceeded the maximum and was capped. |
| `data.truncated` | True when matching lines were dropped, the read timed out, or the limit was capped. |
| `data.dropped` | Matching logcat lines dropped because of the line limit. |
| `data.timedOut` | True when the logcat dump read hit the timeout. |
| `data.timeoutMs` | Timeout applied to the read or wait, in milliseconds. |
| `data.elapsedMs` | Time spent reading or waiting on logcat, in milliseconds. |
| `data.filters.app` | Android package filter applied. |
| `data.filters.tag` | Logcat tag filters applied. |
| `data.filters.level` | Minimum logcat level filter applied. |
| `data.pids` | Resolved running PIDs for the filtered Android package. |
| `data.condition` | Wait condition name (logcat-contains) when --contains is used. |
| `data.satisfied` | True when the --contains wait matched before timeout. |
| `data.matched` | The last --contains pattern that matched. |
| `data.matchedLine` | The last logcat line that matched a --contains pattern. |
| `data.matchedPatterns` | Patterns matched while waiting for --contains. |
| `data.matchedLines` | Logcat lines that matched --contains patterns. |
| `data.missingPatterns` | Patterns still unmatched when a --contains wait timed out. |
| `data.fromStart` | True when --from-start searched buffered lines. |
| `data.all` | True when --all required every --contains pattern to match. |
| `data.attempts` | Logcat wait attempts made when --contains is used. |
| `data.linesScanned` | Logcat lines scanned while waiting for --contains. |
| `data.lastError` | Last transient adb error seen before a --contains wait timed out. |

### Answer of `filedo android packages`

| Member | Meaning |
| --- | --- |
| `numbers.count` | Packages returned after filters and limit. |
| `numbers.totalMatched` | Installed packages matching the filters before limit. |
| `numbers.dropped` | Matching packages omitted because of limit. |
| `numbers.installed` | 1 when the APK update succeeded. |
| `data.host` | Android host name addressed. |
| `data.scope` | Package list scope: all, third-party, or system. |
| `data.packages[].package` | Android package name. |
| `data.packages[].versionName` | Installed versionName, when known. |
| `data.packages[].versionCode` | Installed versionCode, when known. |
| `data.packages[].system` | True for a system package, when known. |
| `data.count` | Packages returned after filters and limit. |
| `data.totalMatched` | Installed packages matching the filters before limit. |
| `data.name` | Substring filter applied to package names. |
| `data.limit` | Limit applied to the returned package list. |
| `data.truncated` | True when matching packages exceeded limit. |
| `data.dropped` | Matching packages omitted because of limit. |
| `data.apk` | Local APK path passed to --install. |
| `data.mode` | Install mode; always update. |
| `data.installed` | True when the APK update succeeded. |
| `data.dataPreserved` | True when an in-place update preserved app data. |
| `data.uninstalled` | False; FileDO never uninstalls Android packages. |
| `data.clearedData` | False; FileDO never clears app data. |
| `data.retried` | False; FileDO never auto-retries a mutating install. |
| `data.remoteState` | unknown when the connection dropped mid-install. |
| `data.errorCode` | INSTALL_FAILED_* or INSTALL_PARSE_FAILED_* code on install failure. |
| `data.rawOutput` | Bounded adb install output, with credentials redacted. |

### Answer of `filedo priv status`

| Member | Meaning |
| --- | --- |
| `data.masterNoAdmin` | True when the FileDO service master switch NoAdminQueries disables all administrator queries and privileged operations. |
| `data.callerSid` | Windows security identifier (SID) of the calling account. |
| `data.categories.services` | True when the services privileged category is enabled for the caller. |
| `data.categories.env` | True when the machine environment privileged category is enabled for the caller. |
| `data.categories.firewall` | True when the firewall privileged category is enabled for the caller. |
| `data.categories.hosts` | True when the hosts-file privileged category is enabled for the caller. |
| `data.categories.installer` | True when the silent installer privileged category is enabled for the caller. |
| `data.categories.elevated-run` | True when the allow-listed elevated-run category is enabled for the caller. |
| `data.elevatedAllowList[].name` | Owner-configured allow-list entry name. |
| `data.elevatedAllowList[].program` | Absolute path of the allow-listed executable. |
| `data.elevatedAllowList[].sha256` | Pinned lowercase SHA-256 hex digest required for the executable, when set. |
| `data.elevatedAllowList[].allowArgs` | True when the caller may pass arguments to this executable. |
| `data.elevatedAllowList[].folders` | Allowed working directory roots for this executable, when restricted. |
| `data.elevatedAllowList[].timeoutSeconds` | Per-entry maximum execution timeout in seconds, when set. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv service`

| Member | Meaning |
| --- | --- |
| `data.action` | Service action performed: start, stop, restart, set-startup, or restore. |
| `data.name` | Windows service name acted on. |
| `data.previousMode` | Service startup mode before the change, when set-startup or restore changed it. |
| `data.mode` | Service startup mode after the change: automatic, manual, or disabled. |
| `data.state` | Observed Windows service state after the operation (such as running or stopped). |
| `data.rollbackId` | Reversal snapshot identifier created before mutating the service, when applicable. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv env`

| Member | Meaning |
| --- | --- |
| `data.action` | Machine environment action performed: set, remove, or restore. |
| `data.name` | Machine environment variable name acted on. |
| `data.existed` | True when the variable existed before the operation. |
| `data.rollbackId` | Reversal snapshot identifier created before mutating the variable, when applicable. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv firewall`

| Member | Meaning |
| --- | --- |
| `data.action` | Firewall action performed: add, remove, or list. |
| `data.name` | Firewall rule name added or removed. |
| `data.rules[].name` | Full Windows Firewall rule name (for list). |
| `data.rules[].shortName` | Unprefixed rule name without the FileDO ownership prefix, when present. |
| `data.rules[].direction` | Traffic direction: in or out. |
| `data.rules[].action` | Rule action: allow or block. |
| `data.rules[].protocol` | Protocol matched by the rule: tcp, udp, or any. |
| `data.rules[].localPorts` | Local port list or range matched by the rule, when set. |
| `data.rules[].remotePorts` | Remote port list or range matched by the rule, when set. |
| `data.rules[].program` | Executable path matched by the rule, when set. |
| `data.rules[].profile` | Firewall profile scope: domain, private, public, or any. |
| `data.rules[].group` | Windows Firewall rule group name, when set. |
| `data.rules[].owned` | True when the rule is owned and managed by FileDO. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv hosts`

| Member | Meaning |
| --- | --- |
| `data.action` | Hosts-file action performed: set, remove, or restore. |
| `data.blockId` | Managed hosts block identifier acted on. |
| `data.entries` | Number of host mapping entries written in the block. |
| `data.rollbackId` | Reversal snapshot identifier created before editing the hosts file, when applicable. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv installer`

| Member | Meaning |
| --- | --- |
| `data.path` | Absolute path of the verified installer that ran. |
| `data.sha256` | Verified lowercase SHA-256 hex digest of the installer file. |
| `data.exitCode` | Process exit code returned by the installer. |
| `data.timedOut` | True when the installer exceeded its timeout and was terminated. |
| `data.stdout` | Captured standard output of the installer. |
| `data.stderr` | Captured standard error of the installer. |
| `data.truncated` | True when captured stdout or stderr was truncated at the output byte limit. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv run`

| Member | Meaning |
| --- | --- |
| `data.matchedName` | Allow-list entry name that authorized the executable. |
| `data.program` | Absolute path of the allow-listed executable that ran. |
| `data.sha256` | Verified lowercase SHA-256 hex digest of the executable. |
| `data.exitCode` | Process exit code returned by the executable. |
| `data.timedOut` | True when the executable exceeded its timeout and was terminated. |
| `data.stdout` | Captured standard output of the executable. |
| `data.stderr` | Captured standard error of the executable. |
| `data.truncated` | True when captured stdout or stderr was truncated at the output byte limit. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo priv rollback`

| Member | Meaning |
| --- | --- |
| `data.action` | Rollback action performed: list or restore. |
| `data.restored.id` | Identifier of the restored snapshot (for restore). |
| `data.restored.category` | Privileged category of the restored snapshot. |
| `data.restored.action` | Original privileged action reversed by the snapshot. |
| `data.restored.target` | Target resource (service, variable, or hosts block) restored. |
| `data.restored.restored` | True when the snapshot was restored. |
| `data.snapshots[].id` | Saved reversal snapshot identifier (for list). |
| `data.snapshots[].createdAt` | UTC timestamp when the snapshot was created. |
| `data.snapshots[].category` | Privileged category that created the snapshot. |
| `data.snapshots[].action` | Original privileged action captured in the snapshot. |
| `data.snapshots[].target` | Target resource recorded in the snapshot. |
| `data.snapshots[].restored` | True when this snapshot has already been restored. |
| `data.snapshots[].restoredAt` | UTC timestamp when this snapshot was restored, when applicable. |
| `data.privRefusal.code` | Closed refusal code returned by the FileDO service or local switch check. |
| `data.privRefusal.detail` | Human-readable explanation of why the privileged operation was refused. |
| `data.privRefusal.adminScript` | Owner administrator helper script path used to enable or configure privileged switches. |
| `data.privRefusal.category` | Privileged operation category that was refused, when a single category applies. |
| `data.privRefusal.switchName` | Registry DWORD or configuration switch name that blocked the operation, when refused by a switch. |
| `data.privRefusal.switchPath` | Registry key or configuration path holding the controlling switch, when refused by a switch. |

### Answer of `filedo shell open`

| Member | Meaning |
| --- | --- |
| `data.target` | Target as given: a file, a folder or a URL. |
| `data.resolved` | Target after resolution: the absolute path or the URL that is opened. |
| `data.targetKind` | What the target is: file, dir or url. |
| `data.verb` | Shell verb used, when one was given. |
| `data.parameters` | Parameters passed to the handling program, when given. |
| `data.workingDir` | Working folder of the launched program, when given. |
| `data.dryRun` | True when nothing was launched because of --dry-run. |
| `data.launched` | True when Windows accepted the launch. |
| `data.session.sessionId` | Windows session id of this process. |
| `data.session.activeConsoleSessionId` | Id of the session attached to the physical console. |
| `data.session.interactiveDesktop` | True when this process runs in the session that shows on the console. |
| `data.session.headlessWarning` | Why a launched window may not be seen, when that is the case. |
| `data.commandLine` | Preview of the open command: verb, target and parameters. |

### Answer of `filedo shell reveal`

| Member | Meaning |
| --- | --- |
| `data.path` | Path as given. |
| `data.resolved` | Absolute path that is revealed. |
| `data.isDir` | True when the path is a folder. |
| `data.requestedApp` | Application asked for: auto, commander or explorer. |
| `data.usedApp` | Application chosen: commander or explorer. |
| `data.executable` | Program that was, or would be, started. |
| `data.args` | Arguments of that program. |
| `data.dryRun` | True when nothing was launched because of --dry-run. |
| `data.launched` | True when the program was started. |
| `data.session.sessionId` | Windows session id of this process. |
| `data.session.activeConsoleSessionId` | Id of the session attached to the physical console. |
| `data.session.interactiveDesktop` | True when this process runs in the session that shows on the console. |
| `data.session.headlessWarning` | Why a launched window may not be seen, when that is the case. |

### Answer of `filedo shell handler`

| Member | Meaning |
| --- | --- |
| `data.target` | Extension, protocol or file as given. |
| `data.queryKey` | Extension or protocol that was looked up. |
| `data.queryKind` | What was looked up: an extension or a protocol. |
| `data.verb` | Shell verb that was looked up. |
| `data.friendlyAppName` | Display name of the handling application, when Windows has one. |
| `data.executable` | Program registered for the verb, when Windows names one. |
| `data.command` | Registered command line, when Windows names one. |
| `data.progId` | Registered program id, when there is one. |
| `data.readOnly` | True: the lookup changes nothing. |

### Answer of `filedo shell shortcut read`

| Member | Meaning |
| --- | --- |
| `data.path` | Shortcut file that was read. |
| `data.targetPath` | Target of the shortcut. |
| `data.arguments` | Arguments passed to the target, when set; credentials are masked in the history. |
| `data.workingDir` | Working folder, when set. |
| `data.description` | Description, when set. |
| `data.iconPath` | Icon file, when set. |
| `data.iconIndex` | Index of the icon inside the icon file. |
| `data.windowStyle` | Window style: normal, minimized, maximized or hidden. |
| `data.showCmd` | Windows show command number behind the window style. |
| `data.summary` | One line that names the shortcut and its target. |

### Answer of `filedo shell shortcut create`

| Member | Meaning |
| --- | --- |
| `data.path` | Shortcut file that is written. |
| `data.targetPath` | Target of the shortcut. |
| `data.arguments` | Arguments passed to the target, when set. |
| `data.workingDir` | Working folder, when set. |
| `data.description` | Description, when set. |
| `data.iconPath` | Icon file, when set. |
| `data.iconIndex` | Index of the icon inside the icon file. |
| `data.windowStyle` | Window style: normal, minimized, maximized or hidden. |
| `data.showCmd` | Windows show command number behind the window style. |
| `data.summary` | One line that says what was, or would be, written. |
| `data.dryRun` | True when nothing was written because of --dry-run. |
| `data.written` | True when the shortcut file was written. |
| `data.overwrote` | True when an existing shortcut file is replaced, or would be in a dry run. |
| `data.changedFields` | Names of the members that an update changes. |

### Answer of `filedo shell shortcut update`

The same members as the answer of `filedo shell shortcut create`.

### Answer of `filedo shell recycle list`

| Member | Meaning |
| --- | --- |
| `numbers.totalCount` | Items in the Recycle Bin that match, before --limit. |
| `numbers.totalBytes` | Size of those items in bytes. |
| `data.items[].id` | Identifier of the item, the value for restore --id. |
| `data.items[].originalPath` | Path the item was deleted from. |
| `data.items[].sizeBytes` | Size of the item in bytes. |
| `data.items[].deletedAt` | Time the item was deleted. |
| `data.items[].volumeRoot` | Drive whose Recycle Bin holds the item. |
| `data.items[].payloadExists` | True when the deleted content is still there. |
| `data.items[].isDir` | True when the item is a folder. |
| `data.items[].infoVersion` | Version of the Recycle Bin record of the item. |
| `data.totalCount` | Items that match, before --limit. |
| `data.totalBytes` | Size of those items in bytes. |
| `data.truncated` | True when --limit cut the list. |
| `data.drive` | Drive filter, when one was given. |

### Answer of `filedo shell recycle restore`

| Member | Meaning |
| --- | --- |
| `data.item.id` | Identifier of the restored item. |
| `data.item.originalPath` | Path the item was deleted from. |
| `data.item.sizeBytes` | Size of the item in bytes. |
| `data.item.deletedAt` | Time the item was deleted. |
| `data.item.volumeRoot` | Drive whose Recycle Bin held the item. |
| `data.item.payloadExists` | True when the deleted content was there. |
| `data.item.isDir` | True when the item is a folder. |
| `data.item.infoVersion` | Version of the Recycle Bin record of the item. |
| `data.destinationPath` | Path the item is restored to. |
| `data.dryRun` | True when nothing was restored because of --dry-run. |
| `data.restored` | True when the item was restored. |
| `data.createdParents` | True when missing parent folders were created. |
| `data.infoRemoved` | True when the Recycle Bin record of the item was removed. |

### Answer of `filedo shell recycle empty`

| Member | Meaning |
| --- | --- |
| `numbers.itemCount` | Items that were, or would be, removed for good. |
| `numbers.totalBytes` | Size of those items in bytes. |
| `data.drive` | Drive filter, when one was given. |
| `data.itemCount` | Items that were, or would be, removed for good. |
| `data.totalBytes` | Size of those items in bytes. |
| `data.dryRun` | True when nothing was removed because of --dry-run. |
| `data.emptied` | True when the Recycle Bin was emptied. |

### Answer of `filedo shell drive list`

| Member | Meaning |
| --- | --- |
| `numbers.count` | Mapped network drives found. |
| `data.count` | Mapped network drives found. |
| `data.drives[].drive` | Drive letter, when the connection has one. |
| `data.drives[].remote` | Network path of the connection. |
| `data.drives[].provider` | Network provider, when Windows names one. |
| `data.drives[].scope` | connected for a live connection, remembered for a saved one that is not connected. |
| `data.drives[].persistent` | True when the connection is restored at sign-in. |

### Answer of `filedo shell drive connect`

| Member | Meaning |
| --- | --- |
| `data.drive` | Drive letter of the connection, empty when it has none. |
| `data.remote` | Network path that is connected. |
| `data.persistent` | True when the connection is restored at sign-in. |
| `data.dryRun` | True when nothing was connected because of --dry-run. |
| `data.connected` | True when the connection was made. |
| `data.summary` | One line that says what was, or would be, connected; it never holds a password. |

### Answer of `filedo shell drive disconnect`

| Member | Meaning |
| --- | --- |
| `data.target` | Drive letter or network path as resolved. |
| `data.names` | Connection names that are cancelled. |
| `data.dryRun` | True when nothing was disconnected because of --dry-run. |
| `data.disconnected` | True when the connection was cancelled. |
| `data.summary` | One line that says what was, or would be, disconnected. |

### Answer of `filedo shell clipboard read`

| Member | Meaning |
| --- | --- |
| `numbers.byteCount` | Size of the clipboard content in bytes. |
| `numbers.fileCount` | Files on the clipboard. |
| `data.format` | Content kind: text, files or empty. |
| `data.empty` | True when the clipboard holds neither text nor files. |
| `data.text` | Clipboard text, masked when --secret-mode mask found a secret. |
| `data.files` | Paths of the files on the clipboard. |
| `data.byteCount` | Size of the content in bytes. |
| `data.fileCount` | Files on the clipboard. |
| `data.maxBytes` | Byte limit that applied. |
| `data.maxFiles` | File limit that applied. |
| `data.secretMode` | Secret handling: refuse or mask. |
| `data.secretWarning` | True when a possible secret was detected. |
| `data.secretCategory` | First category of the detected secret. |
| `data.secretCategories` | All categories of the detected secrets. |
| `data.masked` | True when the text in this answer is masked. |
| `data.openAttempts` | Attempts it took to open the clipboard. |

### Answer of `filedo shell clipboard write`

| Member | Meaning |
| --- | --- |
| `numbers.byteCount` | Size of the content in bytes. |
| `numbers.fileCount` | Files in the content. |
| `data.format` | Content kind: text or files. |
| `data.byteCount` | Size of the content in bytes. |
| `data.fileCount` | Files in the content. |
| `data.maxBytes` | Byte limit that applied. |
| `data.maxFiles` | File limit that applied. |
| `data.secretMode` | Secret handling: refuse or mask. |
| `data.secretWarning` | True when a possible secret was detected. |
| `data.secretCategory` | First category of the detected secret. |
| `data.secretCategories` | All categories of the detected secrets. |
| `data.private` | True when the content is kept out of clipboard history and cloud sync. |
| `data.privacyFormats` | Privacy format names set on the clipboard. |
| `data.dryRun` | True when nothing was written because of --dry-run. |
| `data.written` | True when the content was put on the clipboard. |
| `data.openAttempts` | Attempts it took to open the clipboard. |

### Answer of `filedo shell clipboard clear`

| Member | Meaning |
| --- | --- |
| `data.dryRun` | True when nothing was cleared because of --dry-run. |
| `data.cleared` | True when the clipboard was emptied. |
| `data.openAttempts` | Attempts it took to open the clipboard. |

## Reason tokens

The short fixed words FileDO writes where an answer, an event or a report says why. `filedo help reasons` prints the same list, with `--json` too. The list is kept in `catalog/commands.json`.

| Token | Meaning |
| --- | --- |
| `all-users-registered` | Explorer integration was not written for this user because it is already registered for all users. |
| `already-completed` | A batch or chain step was skipped because an earlier run already completed it. |
| `already_exists` | An item of a plan was skipped because it already exists. |
| `ambiguous` | More than one object answers to the given name, so none was chosen. |
| `archive-missing` | The archive to extract from is not there. |
| `audit-failed` | An administrator task was refused because its audit record could not be written. |
| `backup-destination-refused` | The backup destination as named is not allowed, such as a place inside the packed folder or a name that already exists. |
| `backup-incomplete` | The backup was published without files that stayed in use or kept changing. |
| `backup-source-refused` | The source cannot be packed as named. |
| `bad-argument` | The command line or the request holds an argument, option or combination that is not accepted. |
| `bench-knobs-active` | Automatic tuning was left off because benchmark settings are active. |
| `binary-file` | A text command was given a file that holds binary content. |
| `bus` | The disk sits on a bus that partition disks do not support. |
| `busy` | FileDO is busy with another command. |
| `cannot-undo` | The requested change or run cannot be undone, so the operation was refused. |
| `changed` | The item changed after it was planned or recorded, so it was left as it is. |
| `checksum-mismatch` | A file's checksum differs from the recorded one. |
| `checksum-missing` | An expected checksum names a file that was not hashed, so it cannot be compared. |
| `checksum-unexpected` | A file was hashed but has no expected checksum to compare it with. |
| `compare-differs` | The compared files or folders differ, and --strict turns that into a failure. |
| `config-unavailable` | The Git configuration could not be read, so the file status was not asked. |
| `conflict` | Something already stands where the result would be written and the chosen policy does not allow replacing it. |
| `connection-lost` | The connection to the remote computer dropped during a change, so the remote state is unknown and the change was not retried. |
| `container-busy` | The virtual disk container is mounted, open or locked. |
| `container-insufficient-space` | The volume has no room for the virtual disk container. |
| `corrupt` | The record is damaged and cannot be read. |
| `corrupt-entry` | An entry of an archive is damaged and could not be read correctly. |
| `count-mismatch` | The number of matches differs from the number the caller expected. |
| `created` | A restored item was created because nothing stood in its place. |
| `credential-or-tamper` | The password or key is wrong, or the container was altered. |
| `custom-command` | A session start was refused because caller-supplied command lines are not allowed. |
| `damaged` | The container is damaged or truncated. |
| `damaged-files` | The check found files that cannot be read correctly. |
| `declined` | The person declined the change for this item. |
| `defect` | The command ran and found a defect that has no more specific token. |
| `depth-limit` | A session start was refused because the nesting depth exceeds the configured limit. |
| `destination-name` | A name stored in the container cannot safely be used as a destination name. |
| `destination_exists` | An item of a plan was skipped because something already stands at its destination. |
| `did-not-start` | The program did not start. |
| `direct-file` | A sensitive file was packed because it was named as a source itself. |
| `disabled` | Managed sessions are disabled in cli-settings.json. |
| `duplicate-guid` | Another disk carries the same GPT disk id, so the two cannot be told apart. |
| `dynamic` | The disk is a dynamic disk. |
| `elevation` | The running FileDO window program is elevated and the caller is not. |
| `empty-result-refused` | The change would leave a file empty and was refused. |
| `empty-source-refused` | The source is empty and the change was refused. |
| `encoding-refused` | The text encoding of the input cannot be read or written safely. |
| `entry-missing` | The archive holds no entry with the asked name. |
| `env-invalid` | An environment variable name or value for a session start is malformed. |
| `env-not-allowed` | An environment variable override is not allowed by the selected session profile. |
| `exceeds-keep-newest` | The item is removed because it is beyond the number of newest items to keep. |
| `excluded` | The item is kept because it matches an exclusion. |
| `excluded-default` | A sensitive file was left out of the backup by the default rule. |
| `exited` | The managed session process exited normally with code zero. |
| `exited-nonzero` | The managed session process exited with a non-zero exit code. |
| `failed` | An administrator task failed in the FileDO service, and no more specific token applies. |
| `fake-capacity` | The drive holds less data than it reports. |
| `file-changed` | A file kept changing while it was being read. |
| `file-in-use` | A file is held open by another program. |
| `file-mismatch` | A file differs from what the receipt records. |
| `file-too-large` | The file is larger than the size limit of the command. |
| `fill-insufficient-space` | The free space is not enough for the requested fill. |
| `gate-not-met` | A condition required before a chain step was not met. |
| `history-unavailable` | The history that the query needs cannot be read. |
| `identical` | The item was skipped because the destination already holds the same content. |
| `include-secret` | A sensitive file was packed because an include-secret option named it. |
| `incomplete` | The command ended with skipped or failed items. |
| `initiator_disabled` | The Microsoft iSCSI Initiator service is disabled. |
| `initiator_missing` | The Microsoft iSCSI Initiator service is not installed. |
| `inner-step-failed` | Saving or verifying was skipped because the command run on the mounted disk failed. |
| `install-failed` | The package could not be installed on the Android device. |
| `install-unconfirmed` | The install was sent but its result could not be confirmed, so the package state on the device is not known. |
| `interrupted` | The run ended without recording a result because it was interrupted. |
| `invalid-input` | A session request carried an invalid identifier, offset, or text input. |
| `io-error` | Reading or writing the hardware failed. |
| `iscsi` | The disk is an iSCSI disk. |
| `keep-newest` | The item is kept because it is one of the newest items to keep. |
| `keeper_changed` | A duplicate was left alone because the copy to be kept has changed. |
| `keeper_missing` | A duplicate was left alone because the copy to be kept is gone. |
| `kept` | The item was kept in place by the duplicate policy. |
| `lease-ceiling` | The device lease was older than the longest lifetime allowed. |
| `legacy-dead-owner` | The process that held a device lease of the old format has ended. |
| `line-endings-refused` | The line endings of the input do not allow the change to be made safely. |
| `link-entry` | An archive entry was refused because it is a link and --reject-links was given. |
| `locked` | The item is kept because another program holds it. |
| `mbr` | The disk uses MBR partitioning, and partition disks need GPT. |
| `memory-floor` | A session start was refused because available physical memory is below the configured floor or could not be read. |
| `metadata-only` | Automatic tuning does not apply to a comparison that reads no file content. |
| `missing` | The item is no longer where it was expected. |
| `missing-binding` | A chain step refers to a value that no earlier step provides. |
| `missing-file` | A file listed in the checksum list is not there. |
| `name-mismatch` | The process with the given number has another executable name than the one expected, so it was not stopped. |
| `name-unsupported` | A file or empty folder was left out of the backup because a name on its path ends in a dot or a space. |
| `needs-confirmation` | The command needs a confirmation that an option on the command line can give. |
| `needs-person` | Only a person at the console can confirm this, and no option replaces that. |
| `network` | A network or share operation failed. |
| `new-file` | A file is present that the checksum list does not name. |
| `no-entry-slot` | The disk's partition table has no free entry. |
| `no-hyper-v` | Hyper-V is not available on this computer. |
| `no-result` | The run left no recorded result. |
| `no-space` | There is not enough space or another resource to finish. |
| `non-ram-profile` | Saving was skipped because the disk profile is not a RAM disk. |
| `nosave-requested` | Saving was skipped because the caller asked for no save. |
| `nosave-rollback` | Verification was skipped because the changes were discarded on request. |
| `not-allowed` | An administrator task names something protected or outside what its rules permit. |
| `not-configured` | The required FileDO settings for this command are not configured. |
| `not-dated` | The item is kept because no date can be read for it. |
| `not-found` | The item, shortcut or drive that the command names was not found. |
| `not-initialized` | The disk is not initialized. |
| `not-listed` | The action is not on the list the owner approved. |
| `not-owned` | The firewall rule was not created by FileDO, so it is left alone. |
| `not-proven` | The command could not prove its result and no more specific token applies. |
| `not-queueable` | The command cannot be run as a job and has to be run directly. |
| `not-running` | The FileDO window program or the service the command needs is not running. |
| `not-unit` | The entry is not a unit that pruning works on. |
| `not-unmounted` | Verification was skipped because the disk was not unmounted. |
| `nvme-small-no-winner` | Automatic tuning kept the defaults because no setting was measured to be better for this delete. |
| `offline` | The disk is offline. |
| `older-than` | The item is removed because it is older than the age limit. |
| `online-only` | The file is online-only (its data is not on this disk), so it was skipped and not downloaded. |
| `original` | The restore target is the original path, because no remap rule applied. |
| `outside-folder` | The working folder is outside the folders the owner allows. |
| `outside-project` | The approved script is not a PowerShell script inside its project folder. |
| `over-file-cap` | The item is removed because the total number of items is over the cap. |
| `over-size-cap` | The item is removed because the total size is over the cap. |
| `owner-dead` | The process that held the device lease has ended. |
| `owner-pid-reused` | The process that held the device lease has ended and another process has its number. |
| `packaged` | The function is not available in the packaged build of FileDO. |
| `packaged-menu-installed` | Explorer integration was not written because the installed package already provides it. |
| `partial-cleared` | The unfinished output of a failed backup was removed. |
| `partial-not-cleared` | The unfinished output of a failed backup could not be removed. |
| `permanent-delete` | Automatic tuning does not apply to a permanent delete. |
| `permission` | Windows denied the access the command needs. |
| `permission-denied` | Windows refused access. |
| `pinned` | The item is kept because it is pinned. |
| `policy-denied` | The program policy of the owner does not allow this program or its arguments. |
| `prior-step-failed` | A chain step was skipped because an earlier step failed. |
| `probe-budget-exceeded` | Automatic tuning kept the defaults because measuring the files took too long. |
| `process-exited` | The process the wait depends on exited before the condition was met. |
| `project` | The folder is kept because it looks like a project. |
| `protected-target` | The target is protected and FileDO does not change it. |
| `ratio-exceeded` | An archive was refused because it expands more than --max-ratio allows. |
| `read-only` | The disk or the mount is read-only. |
| `receipt-tampered` | The receipt itself was altered. |
| `removable` | The disk is removable. |
| `reparse-link` | The entry is a link or junction and is not followed. |
| `replaced-newer` | An existing item was replaced because the restored one is newer. |
| `repository-filter` | The repository configures a filter program, so the file status was not asked. |
| `round-limit` | The question and answer exchange reached the number of rounds allowed. |
| `run-cancelled` | The program was stopped before it finished. |
| `run-failed` | The program ended with a failure. |
| `same-volume-move` | Automatic tuning does not apply to a move within one volume. |
| `same_file` | The source and the destination are the same file. |
| `sandbox-unavailable` | The sandbox asked for cannot be used, so the program was not started. |
| `save-failed` | Verification was skipped because saving failed. |
| `secret-detected` | The text looks like it holds a password or key, and the command was told to refuse it. |
| `service-unavailable` | The FileDO service that does administrator tasks is not installed or does not answer. |
| `service_manager` | The Windows service manager could not be asked about the iSCSI service. |
| `session-limit` | A session start was refused because the configured maximum active session count is reached. |
| `session-stale` | The session that held the device lease did not renew it for too long. |
| `shrink-refused` | The change would shrink the file more than allowed and was refused. |
| `shutdown-pending` | A shutdown, restart or sleep is already waiting. |
| `signature-mismatch` | The APK is signed with a different key than the installed app, so the install was refused and nothing was changed. |
| `skipped-after-error` | A batch line was skipped because an earlier line failed. |
| `skipped-links` | Links were skipped, so the result does not cover them. |
| `skipped-older` | The item was skipped because the destination is newer. |
| `skipped-tie` | The item was skipped because neither side is newer. |
| `skipped-type-mismatch` | The item was skipped because a file and a folder stand in each other's place. |
| `source-changed` | The source changed while the command was working on it. |
| `spaces` | The disk is a Storage Spaces disk. |
| `spaces-member` | The disk belongs to a Storage Spaces pool. |
| `start-time-mismatch` | The process with the given number started at another time than the one expected, so it was not stopped. |
| `status-failed` | Git could not report the status of the file. |
| `stopped` | The caller stopped the command before it finished. |
| `store-build` | The Microsoft Store build does not offer this function. |
| `switch-off` | The setting that allows this command is turned off. |
| `target-missing` | The target is not there or is not ready. |
| `terminated` | The managed session process tree was terminated after stop grace elapsed. |
| `test-insufficient-space` | The free space is not enough for the capacity test. |
| `timeout` | The time limit passed before the work was done or an answer came. |
| `too-large` | The request is larger than FileDO accepts. |
| `too-small` | The free space on the disk is too small for a partition disk. |
| `transport-unavailable` | The virtual disk transport is not available. |
| `unclean-unmount` | Verification was skipped because the disk was not unmounted cleanly. |
| `unknown-profile` | The requested session profile is not defined in cli-settings.json. |
| `unknown-run` | No run is recorded with the given id. |
| `unknown-slot` | A session start requested a named slot that is not defined in cli-settings.json. |
| `unknown-verb` | The window program does not take this command. |
| `unlisted` | The program is not on the list of programs the administrator allowed. |
| `unmeasured-high-count` | Automatic tuning kept the defaults because this many files were never measured. |
| `unmeasured-media` | Automatic tuning kept the defaults because this kind of drive was never measured. |
| `unreadable` | The disk's partition table could not be read. |
| `unsupported` | This build or this system does not support what was asked. |
| `unsupported-json` | The command does not answer with JSON. |
| `unsupported-verb` | Automatic tuning does not apply to this command. |
| `usb` | The disk is on USB. |
| `users-signed-in` | Somebody is signed in in another session, so the computer was not shut down or restarted. |
| `verify-mismatch` | The data read back differs from the data written. |
| `version-downgrade` | The APK is older than the installed app, so the install was refused and nothing was changed. |
| `volume-full` | The destination volume ran out of space. |
| `went-silent` | The program was stopped after it printed nothing for the silence limit. |
| `within-age` | The item is kept because it is not older than the age limit. |
| `within-file-cap` | The item is kept because the total number of items is within the cap. |
| `within-rules` | The item is kept because no removal rule reaches it. |
| `within-size-cap` | The item is kept because the total size is within the cap. |
| `wrong-owner` | The FileDO command pipe belongs to another account, so the command was not sent. |

## Risk classes and the one setting

Every command declares one risk class, and the class decides who may ask.

| Risk | What a command of this class does | Commands in this set |
| --- | --- | --- |
| safe | changes only FileDO's own windows and runs and reads nothing of yours | `filedo commands`, `filedo version`, `filedo status`, `filedo show`, `filedo quit`, `filedo disk-manager show`, `filedo settings show`, `filedo tray start`, `filedo job list`, `filedo job stop`, `filedo exchange status`, `filedo antivirus status`, `filedo_win.exe open`, `filedo_win.exe selftest run` |
| reads-user-data | puts something of yours - screen content, the clipboard, file contents or file names - into its answer or into a file the caller names | `filedo exchange devices` |
| writes-user-data | creates, changes or deletes your files or settings outside FileDO's own data folder, or acts inside another program | `filedo antivirus add`, `filedo antivirus remove`, `filedo_win.exe help-pages build`, `filedo_win.exe screens capture`, `filedo_win.exe menu-icons write`, `filedo_win.exe ui-drive run`, `filedo_win.exe ui-showcase capture` |
| leaves-machine | sends anything off this computer | `filedo job run`, `filedo job start`, `filedo job continue`, `filedo job move`, `filedo job hold`, `filedo exchange sign-in`, `filedo exchange sign-out`, `filedo exchange link`, `filedo exchange device-remove`, `filedo exchange mode` |

A `safe` command is always accepted. A command of any other class that goes through the running window program is refused with exit 12 until the person turns on one setting: **Let other programs ask FileDO to work with my files, screen, clipboard or the network**, in Settings under "Windows and window positions". The setting is off until the person turns it on, and no command can change it. `filedo status` reports whether it is on.

