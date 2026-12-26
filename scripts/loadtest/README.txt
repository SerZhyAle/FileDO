FileDO Multi-Target Long-Duration Load Test Package
====================================================

What this package is
--------------------
A portable, self-contained Windows PowerShell harness that runs a bounded,
repeatable sequence of non-destructive load test operations across FileDO CLI
(filedo.exe), FileDO Win (filedo_win.exe), and FileDO Commander
(filedo_commander.exe) against harness-owned synthetic data. It requires no
installation and works with built-in Windows PowerShell 5.1 or PowerShell 7.

Files in this package
---------------------
  filedo.exe            Pinned FileDO CLI binary (cli target)
  filedo_win.exe        Pinned FileDO Win companion binary (win target)
  filedo_commander.exe  Pinned FileDO Commander binary (commander target)
  schemes\              Commander colour schemes (bundled when present)
  run-loadtest.ps1      Main multi-target harness (metrics, guards, report)
  compare-runs.ps1      Compares two run result folders side by side
  workload.json         Fixed workload definition (schema v2, 3 targets)
  START.cmd             Convenience launcher for run-loadtest.ps1
  COMPARE.cmd           Convenience launcher for compare-runs.ps1
  manifest.json         Per-binary versions and SHA-256 hashes
  README.txt            These instructions

Targets
-------
  cli        Non-destructive CLI operations (info, list, sizes, hash,
             text-info, find-text, read-only duplicate scan cd, copy,
             fastcopy, compare --by-hash, archive, archive test).
  win        FileDO Win isolated automated checks:
               win-selftest   filedo_win.exe --selftest (headless)
               win-ui-drive   filedo_win.exe --ui-drive <dir> (interactive)
  commander  FileDO Commander automated checks and list benchmarks:
               commander-commands       commands --json (headless)
               commander-selftest       --selftest (headless)
               commander-measure-start  --measure-start <json> (interactive)
               commander-measure        --measure <json> --items <N>
                                        --folder <src> (interactive)

Commander benchmark item counts scale with -Profile:
  smoke=5000, standard=50000, heavy=100000.

Default -Targets is "all", which runs every bundled/available target and skips
absent binaries cleanly. Passing an explicit target (for example -Targets win)
exits with code 2 if that executable is missing.

Headless vs interactive modes
-----------------------------
- Headless (default): runs only non-windowed operations (all cli operations,
  win-selftest, commander-commands, commander-selftest). No GUI windows open
  and no real user settings are touched.
- Interactive (-IncludeInteractiveGui): additionally runs windowed operations
  (win-ui-drive, commander-measure-start, commander-measure). Use only on an
  interactive desktop. If run in a non-interactive session (such as Session 0),
  interactive operations are cleanly skipped and recorded as
  Skipped(non-interactive) in events.jsonl and summary.json.

Safety guarantees
-----------------
- Destructive CLI verbs (wipe, fill, clean, delete, del, move, recover, probe,
  format, destroy, reclaim, --prune, secure, unsecure, vd) are explicitly
  forbidden and rejected with exit code 2.
- Default working directory is under %TEMP%\FileDO_LoadTest_<timestamp>.
  Real data volumes, drive roots, system folders, network shares, and links/
  reparse points are refused.
- Runtime state (undo records, caches, history) is isolated into
  FILEDO_STATE_DIR inside the working folder with FILEDO_STATE_LEGACY=0 and
  FILEDO_CALL_STATISTICS=0. Desktop app data and logs are isolated into the
  appdata folder inside the working folder via FILEDO_APP_DATA_DIR, with
  companion overrides FILEDO_COMMANDER_SETTINGS (appdata\Commander\settings),
  FILEDO_COMMANDER_RUNS (appdata\Commander\runs), and FILEDO_FDSEC_REVEAL_ROOT
  (appdata\reveal), leaving %LOCALAPPDATA%\FileDO untouched on the host
  computer. The filedo_win_selftest.log backup/restore fallback uses that
  isolated appdata folder instead of %LOCALAPPDATA%\FileDO.
- Pre-existing selftest logs (filedo_win_selftest.log and
  filedo_commander_selftest.log) are backed up and restored after each run;
  harness-created logs are deleted automatically. When win-selftest or
  commander-selftest fails, a full copy of that run's log is preserved under
  results\run-<timestamp>\selftest-logs\ before cleanup; passing runs copy
  nothing.
- Disk usage stays bounded by rotating staging slots and stopping cleanly if
  free disk space drops below MinFreeDiskMB (default 1024 MB).
- Synthetic files exist only inside the marked working folder and are removed
  on exit unless -KeepWorkData is supplied.

Quick start
-----------
1. Copy the ZIP to the external Windows PC and extract it to a normal folder
   (for example: C:\Tests\FileDO-LoadTest).
2. Open cmd or PowerShell in that folder and run:

     START.cmd

   Default run: 4 hours, profile "standard", all bundled targets in headless
   mode, output in .\results\run-<stamp>.

Common examples
---------------
Run CLI only for 8 hours with a label:
  START.cmd -Targets cli -DurationHours 8 -Label baseline

Run CLI and FileDO Win headless for 1 hour:
  START.cmd -Targets cli,win -DurationHours 1 -Label cli-win

Run Commander including startup and list benchmarks on an interactive desktop:
  START.cmd -Targets commander -Profile smoke -MaxCycles 1 -IncludeInteractiveGui -Label cmd-bench

Run all targets with explicit executable paths (outside the ZIP):
  START.cmd -Targets all -Exe C:\bin\filedo.exe -WinExe C:\bin\filedo_win.exe -CommanderExe C:\bin\filedo_commander.exe -Profile smoke -MaxCycles 1

Quick 1-cycle sanity check before a long run:
  START.cmd -Profile smoke -MaxCycles 1 -Label sanity

Use a custom empty folder on another local drive (still rejects drive roots,
system folders, network shares, links, and non-empty unmarked folders):
  START.cmd -DurationHours 6 -WorkDir D:\Scratch\FileDO_LT -AllowNonTempWorkDir

Keep the synthetic files after completion:
  START.cmd -DurationHours 4 -KeepWorkData

How to stop cleanly
-------------------
- Press Ctrl+C in the console window, OR
- Create an empty file named STOP inside the run output folder.

In both cases the harness stops cleanly after the current operation, writes
summary.json and report.txt, and records stopReason.

Output files (inside results\run-<timestamp>\)
----------------------------------------------
  report.txt     Human-readable summary, per-target table, memory/disk trends,
                 per-operation metrics, Commander benchmark table, and any
                 preserved failing selftest log paths
  summary.json   Machine-readable aggregate metrics (perTarget, perOperation,
                 memoryStats, and commanderMetrics when Commander ran)
  events.jsonl   One JSON record per executed or skipped operation (failing
                 selftest records include details.selftestLog when preserved)
  memory.csv     Periodic process/system memory, handle, CPU, disk, target,
                 and operation samples
  run-meta.json  Host hardware, OS, target versions, hashes, and run settings
  selftest-logs\ Created only when win-selftest or commander-selftest fails;
                 stores full cycle<N>-step<M>-<opName>.log copies so every
                 FAIL row beyond errorSnippet's 3-line/300-char preview is kept

Comparing two runs
------------------
After running a second test (for example with a newer FileDO version using the
same workload, profile, and targets), compare both result folders side by side:

  COMPARE.cmd results\run-<baseline> results\run-<candidate>

Optionally write compare files to a separate folder:
  COMPARE.cmd results\run-<baseline> results\run-<candidate> -OutDir results\compare-out

This prints a side-by-side comparison of:
- per-target operations, failures, working set, private memory, and handles
- overall memory peaks and FILEDO_STATE_DIR growth per hour
- per-operation latency (p50/p95/max), failure counts, and status
- Commander startup and list benchmark metrics (startToFirstFrameMs, frameMs,
  renderMs, pageMs, folderReadMs, folderShowMs p50/p95/max) when present

Output is written to compare.json and compare-report.txt. Legacy v1 CLI-only
run folders remain supported without conversion.

Packaging from source
---------------------
From a repository checkout:
  pwsh -NoProfile -File scripts\loadtest\build-loadtest-zip.ps1 -Targets all

Select specific targets, supply explicit binary paths, or build a scripts-only
package:
  pwsh -NoProfile -File scripts\loadtest\build-loadtest-zip.ps1 -Targets cli,win
  pwsh -NoProfile -File scripts\loadtest\build-loadtest-zip.ps1 -Exe dist\bin\filedo.exe -WinExe dist\bin\filedo_win.exe -CommanderExe dist\commander\filedo_commander.exe
  pwsh -NoProfile -File scripts\loadtest\build-loadtest-zip.ps1 -SkipExe -OutZip temp\loadtest\scripts-only.zip

Sharing feedback
----------------
Zip or send back the run output folder (especially report.txt, summary.json,
memory.csv, and events.jsonl; include run-meta.json for hardware context and
selftest-logs\ if present).
No personal files are scanned or recorded by this harness.
