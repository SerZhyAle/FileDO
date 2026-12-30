# FileDO - Build & Release

Two flows, deliberately separated so a routine local build can never publish
anything or spend a CI run.

| | **BUILD** ("сборка") | **RELEASE** ("релиз") |
| --- | --- | --- |
| Goal | compile, test locally, commit | publish: GitHub, winget, Store |
| Script | `.\build.ps1` | `.\release.ps1` |
| Runs CI? | **No** | Yes (tag `v*` triggers it) |
| Creates a tag? | **Never** | Yes - the only place that does |
| Cost | free, local only | a CI run + public artifacts |

The dividing line is the **`v*` git tag**. Pushing it is the single action that
starts `.github/workflows/release.yml`. Only `release.ps1` ever does that, so
you can build and commit all day without releasing anything.

> Note: this repo is **public**, so GitHub Actions minutes are free. The cost of
> a release is not money - it is the irreversibility of a public tag + GitHub
> Release (awkward to retract), plus the downstream winget/Store fan-out.

## Version scheme

One stamp everywhere: `yyMMddHHmm` (e.g. `2606271600` = 2026-06-27 16:00).
The git tag is `v` + that stamp, and the stamp must be a real date. Three
numeric version fields are derived from it mechanically, because they cannot
hold it verbatim:

| Where | Mapping | 2609241700 becomes |
| --- | --- | --- |
| PE `VS_VERSIONINFO` of every exe | `yy.M.d.HHmm` | `26.9.24.1700` |
| MSI `ProductVersion` and the setup EXE | `yy.M.((d-1)*1440 + H*60 + m)` | `26.9.34140` |
| MSIX `Identity/Version` | `yy.(M*100+d).HHmm.0` | `26.924.1700.0` |

The MSI mapping carries the minute of the month in its third field because
Windows Installer compares only the first three: under the old `yy.M.d.HHmm`
two releases on one day were the same version, and the older MSI stayed
installed beside the newer one. The new third field is at least `(d-1)*1440`,
so every release after `v2609241700` compares greater than it, and
`release.ps1` still reads the last published MSI and refuses a triple that is
not greater (SP-0030 PKG-01). The MSIX mapping is in `msix/build-msix.ps1`
(the Store requires 4 parts, each <= 65535).

The version is read back from what the build produced, not trusted from the
argument that was meant to put it there: after `wix build`, `build.ps1` reads
the MSI's `ProductVersion` (its Property table) and the setup EXE's file and
product version (its version resource) and compares both with the mapping of
the stamp. A mismatch ends the build with exit 1 (`installer-version <stamp>:
FAIL`, and under `-Test` the `build-gate` line after it); a file that cannot be
read is exit 2. The reader is `Get-MsiProductVersion`, shared by `build.ps1` and
`release.ps1` through `packaging\wix\installer-version.ps1`.

---

## BUILD - `build.ps1`

Local only. A plain run builds **everything that is distributable**: the five
executables into `dist\bin\` (local-only via `.gitignore`), and both installer artifacts into `dist\`.
No switch is needed for that - the switches below only subtract work, demand
the installer, or add the test gate.

```powershell
.\build.ps1 -Fast                 # between releases: checks of 5 s or less, nothing built
.\build.ps1                       # exes + installer (the normal case)
.\build.ps1 -Test                 # ..and run the smoke-run + go test gate
.\build.ps1 -Test -Commit "msg"   # ..and commit, ONLY if both pass
.\build.ps1 -SkipGui              # Go variants only (no .NET 10 SDK needed)
.\build.ps1 -SkipInstaller        # no dist\ artifacts (fast inner loop)
.\build.ps1 -Install              # build, then RUN the installer here
.\build.ps1 -DeployTo C:\Tools    # ..and copy the programs there, last (default: C:\GD\tc\SZA\_APP if present)
```

It works from any directory, and `build.bat` passes its arguments to it
unchanged for a `cmd.exe` prompt.

- **The build is the release build.** The four Go executables are built
  exactly as `release.yml` builds them: `windows/amd64`, CGO off,
  `goversioninfo -64` (PE version plus `app.manifest`), `-trimpath`, and the Go
  that `go.mod`'s `toolchain` line pins (`go1.27.5`). The gate's `go test`
  runs are amd64 too, so what `-Test` proves is a build of the same source,
  toolchain and flags as the one that ships - not the shipped bytes: the
  workflow rebuilds every executable on its runner, re-runs the gate's go
  tests on the tagged source first and smoke-checks its own build, and the
  GUI selftest and the PE-shape checks run only here (AUD-68-F1).
  `dist\bin\` holds amd64 executables. Any installed Go will do: the
  script runs every go command under `GOTOOLCHAIN=go1.27.5`, so go starts the
  pinned toolchain from the module cache (fetching it once) even when a newer
  Go is on PATH - `GOTOOLCHAIN=auto` alone would only ever switch up to the pin.
  Prerequisites that are missing or different end the run with exit 2 before
  anything is built: a pinned toolchain go cannot start (no network on its
  first fetch), goversioninfo other than `v1.4.1`
  (`go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.1`),
  or a Windows that cannot run amd64 programs. A missing .NET 10 SDK is exit 2 as
  well, unless `-SkipGui` said so.
- `-Test` runs fourteen gate steps, recorded under these names in this order
  (a failing run prints the names; a green one prints
  `build-gate <stamp>: PASS (ran 14, skipped 0)`, and `-SkipGui` counts
  `gui-selftest` and `commander-selftest` as skipped: `ran 12, skipped 2`): `smoke` - stamped-executable
  smoke tests, which also read each exe's build info (amd64, `-trimpath`, the
  pinned Go, the PE version, the manifest); then the cheap steps, seconds each:
  `third-party-notices` -
  `THIRD-PARTY-NOTICES.txt` against the Go modules each shipped executable links
  (`packaging\check-third-party-notices.ps1`); `release-pins` - `release.yml`'s
  Go pin against `go.mod`'s; `internal-docs` - the documentation corpus:
  registry, links and anchors, house style, and `docs\CLI.md` against the command manifest (`packaging\check-internal-docs.ps1`);
  `external-docs` - the published site and READMEs: sitemap, SEO block, locales
  and translation freshness, termbase, screenshots
  (`packaging\check-external-docs.ps1`); `build-inputs` - no build input is
  git-ignored (`packaging\check-build-inputs.ps1`); `help-pages` - the
  in-app help set, its map and its baseline (`packaging\check-help.ps1`;
  missing or stale pages and pictures are counted as documentation debt and pass,
  and fail with `-ReleaseDocs`, which `release.ps1` passes);
  `command-catalog` - the command metadata database (`packaging\check-command-catalog.ps1`;
  release preparation writes the README command tables and the site command pages from it with
  `packaging\build-command-artifacts.ps1 -Published`, which the script leaves alone without that switch);
  and with `-HelpFreshness` `help-freshness` - the help set regenerated from the
  built GUI and compared (`packaging\check-help.ps1 -Exe`, an interactive desktop
  session). Then the long steps: `compile-test-module` - the tests of
  the three companion modules (`cmd\filedo-test`, `cmd\filedo-check`,
  `cmd\filedo-fill`, each its own module), the placement registry and the
  gated-packages check, all three always run so one run names every failure;
  `fdsec` - the fdsec short tests; `vdisk` - the vdisk, fmsworker and backupzip tests;
  `filedo-cli-and-vet` - the fdsec command-surface tests plus its vet baseline;
  `gui-selftest` - the GUI self-test (its log is deleted first, so a missing log
  is `COULD NOT VERIFY`, never the previous run's); `commander-selftest` - FileDO
  Commander's self-test (`dist\bin\filedo_commander.exe --selftest`: settings
  round-trip, FileDO's language and theme, the window's rows). `-FailFast` ends the gate
  after the cheap steps when one of them did not pass; `-ChecksOnly` builds
  nothing and ends there, judging the executables already in `dist\bin`
  (release.ps1 passes it when it reuses a recorded gate, FILEDO-0375). Every
  gated `go test` run ends in its own test verdict line,
  `go test <package>: PASS (run=N skipped=M)`, with each skipped test named above
  it; a package that discovers no test, or whose tests all skip, is
  `COULD NOT VERIFY`, never a pass. Its final `build-gate <stamp>:` line is `PASS`, `FAIL`,
  or `COULD NOT VERIFY`; exit codes are 0, 1, and 2 respectively. (Root
  `go test ./...` is known-broken per `AGENTS.md`, so it is intentionally not
  run.)
- `-Fast` is the check between releases (SP-0173): it builds nothing and runs
  only the gate steps measured at 5 s or less - `check-placement`,
  `command-catalog`, `build-inputs`, `service-excluded`, `lazy-init`,
  `help-pages` and `commander-stage` - ending in `fast-gate: PASS`, `FAIL` or
  `COULD NOT VERIFY` (exit 0, 1, 2). `internal-docs` moved to the release tier
  (FILEDO-1801) and runs in `-Test`. It refuses
  `-Test`, `-Commit`, `-Msi` and `-Install` (exit 2). The full build and every
  slower step stay in `-Test`, which the release gate runs whole; the measured
  list is in `ENGINEERING.md` "The measured list".
- `-Commit` implies `-Test` and commits the working tree only after the gate
  passes. It never tags and never pushes.
- **Deploying goes to the tools folder** - `-DeployTo <folder>`, else the
  `FILEDO_DEPLOY_DIR` environment variable, else `C:\GD\tc\SZA\_APP` when that
  folder exists; `-DeployTo ''` turns it off. It runs last, after the gate, the
  installer and `-Install` all passed, and copies only the `*.exe`, `*.bat` and
  `*.config` files. A file that is in use is reported and skipped. Without that
  folder a plain run copies nothing anywhere.
- The **installer step runs by default** and builds all three artifacts from the
  same wxs files the release workflow uses, so an installer defect is found
  here rather than inside a tagged CI run:

  | Artifact | What it is |
  | --- | --- |
  | `dist\FileDO-<version>-setup.exe` | the setup EXE people download - a Burn bundle carrying the MSI |
  | `dist\FileDO-<version>-windows-x64.msi` | the package itself, for deployment tools |
  | `dist\FileDOServ-<version>-x64.msi` | the separate index service installer, with its `.sha256`; GitHub Release only |

  `dist\` is git-ignored and holds only the current build's set, so nothing
  is published and nothing accumulates. Without the WiX tool the step prints a
  skip and the build still succeeds - a missing packaging tool says nothing
  about the code that just compiled. `-Msi` makes it strict instead (exit 2),
  and `-SkipInstaller` drops it. WiX and its two extensions:

  ```powershell
  dotnet tool install --global wix --version 5.0.2   # the version release.yml pins
  # build.ps1 then runs, pinned to the tool's own version:
  #   wix extension add --global WixToolset.UI.wixext/<wix version>
  #   wix extension add --global WixToolset.BootstrapperApplications.wixext/<wix version>
  ```

  Pinning matters: unpinned, an extension resolves to its newest release
  (7.x), which a WiX 5 build refuses with *"Could not find expected package
  root folder wixext5"*. The check that skips the add matches the extension's
  name *and* the tool's version, so a 7.x copy in the global cache does not
  count as installed.
- `-Install` implies `-Msi` and then starts the setup EXE with its window, so
  Windows asks for elevation the usual way and the feature checkboxes are
  there to be seen. It reports the installer's exit code and reads it: `0`
  done, `3010` done-and-wants-a-restart, `1602` the user cancelled (an answer,
  not a defect), `1603` failed - and then names the `/log` command that says
  why. **This is the only switch in either script that changes the machine it
  runs on** (`-DeployTo` only copies files into a folder you named).
- `build.bat` is `build.ps1` for a `cmd.exe` prompt, with the same arguments
  and exit codes. It no longer builds a separate `-race` binary.

**This script must never tag or push.** That rule is what keeps a build free.

---

## RELEASE - `release.ps1`

Full pipeline. Cuts from `main` only, with a clean/committed tree.

```powershell
.\release.ps1                 # version = now (yyMMddHHmm), or the stamp of an earlier run that failed before the tag
.\release.ps1 -Version 2606271600
.\release.ps1 -DryRun         # everything EXCEPT push tag / submit / Store; records the gate's verdicts
.\release.ps1 -Fresh          # ignore every recorded verdict: a new stamp, every pre-tag step runs
.\release.ps1 -SkipStore      # CLI + winget only
.\release.ps1 -SkipWinget     # skip winget sync + submit
.\release.ps1 -SkipScoop      # leave the own Scoop bucket at the release it carries
.\release.ps1 -Resume -Version <stamp> -ChocolateyPush   # submit after the version-specific approval
.\release.ps1 -SkipOpsMount   # operations run without its mounted-disk tier (no UAC prompt)
.\release.ps1 -OpsRebaseline  # accept this operations run as the new baseline (an intended change)
.\release.ps1 -WingetInstallTest   # also install the synced manifest here, then uninstall
.\release.ps1 -Resume -Version 2606271600 [-SkipStore]   # continue a release whose tag is out
```

What it does, in order:

1. **Preflight** - first runs the shared contract catch-up check (unless
   `-Resume`): calls the `sza` plugin's `tools/contract-lag.ps1` and
   `tools/check-contracts.ps1` against the contracts catalog and stops
   before anything is tagged if any row of the repository key `filedo` (the
   registry's Product cell starts with it) is `behind`, `pending`,
   `unparsed`, `ahead`, `partial` without an active Section 3 dated reason,
   or carries a FileDO error, then runs the catalog's
   `product-identity/reference/Test-ProductIdentity.ps1 -RepoRoot . -Release`
   (`PRODUCT-IDENTITY` 0.4 rung 2 / rule 10, FILEDO-0243) so a rendition whose
   `renderedFrom` differs from `master.sha256` (a `NOTE` between releases) stops
   the release before the tag. Next checks tools present (`git`, `gh`, `go`, `wingetcreate`), `gh`
   authenticated, an interactive desktop session (required for the pre-release
   in-app help freshness check unless `-Resume`), on `main`, and **the tree clean**:
   `git status --porcelain --untracked-files=all` may list nothing outside
   `packaging/release-binaries.sha256`, or the release stops (exit 1) - an uncommitted edit or
   an unignored file (a key at the root, a runtime list) never rides into the
   public commit. The stamp must be a real `yyMMddHHmm` date and newer than
   every `v\d{10}` tag, and its MSI version must be greater than the
   `ProductVersion` read from the latest release's MSI. Then
   `packaging\check-winget-manifests.ps1 -NoNetwork` over `winget\` - the
   frozen anchors, checked while there is still no tag.
2. **Gate** - first **CI parity**, `packaging\check-ci-parity.ps1`: the build and
   packaging steps of `release.yml`, read from the file itself, run on a clean clone
   of the commit to be tagged with the step environment the workflow sets (about 1.5 min;
   a CI-only breaker stops the release here, not after the tag; `-ListOnly` prints what
   it would run). Then `build.ps1 -Test -FailFast -HelpFreshness`, plus `-Msi` when WiX
   is installed here: the smoke check, the cheap checks and the **in-app help freshness
   (rung 2)** run right after the build and stop the gate there on a miss, before the
   go tests and the GUI selftest. Then the full fdsec run (amd64), then
   `govulncheck -mode=binary` over the four Go executables and `filedoserv.exe` - the scan the
   workflow repeats after the tag, so it has to pass before it
   (`go install golang.org/x/vuln/cmd/govulncheck@v1.8.0`), then the
   **operations run**, `tests\prove-operations.ps1`: every kind of filedo
   operation on small data with the freshly built `dist\bin\filedo.exe`,
   each step timed and each result checked, the whole run compared with the last
   passing runs for a loss of function or of speed (see "The operations run" below);
   it removes from the Recycle Bin the files its own undoable steps put there, so runs
   do not slow each other down. Then the speed budget and the **engine session run**
   (`tests\prove-engine-serve.ps1`, about ten seconds): the shipped `filedo.exe` driven
   the way other programs drive it, cases E7-E13 of `WINDOWS-FILE-ENGINE`. Help
   freshness is `packaging\check-help.ps1 -Exe` against `dist\bin\filedo_win.exe` (guarded by an interactive desktop
   session check, failing closed with exit 2 when non-interactive); it ignores the
   capture line's stamp and date in every language.
   The gate's build records itself in the release ledger as a release build.
   Fails *before* anything is tagged, and so does a gate that changed any file
   outside `packaging/release-binaries.sha256`.

   **Step records (FILEDO-0375).** Each long step that passed - CI parity, the
   gate's long half, help freshness, the full fdsec run, govulncheck, the
   operations run - is recorded in `temp\release-steps\<stamp>\<step>.json`
   with a fingerprint of what it judges: the git blob ids of the tracked files it
   reads (the preflight proved the tree clean), the stamp, the tool versions, and for
   the steps that judge binaries the SHA-256 of `dist\bin\*.exe`. A rerun of the same
   stamp reuses a verdict whose fingerprint is unchanged and prints the list of reused
   steps with the run each came from; without `-Version` it takes the newest untagged
   stamp whose gate record still matches the tree. The cheap checks are never reused:
   on a reused gate `build.ps1 -Test -ChecksOnly` runs them on the binaries already
   in `dist\bin`. govulncheck is reused on its day only (its database changes),
   `-OpsRebaseline` always runs the operations run, `-Fresh` ignores every record.
   `-QuickGate` (the owner's word only) builds every package and runs the short checks
   alone; the log names each long check it leaves out.
   The gate's inputs are every tracked file except `packaging\release-steps.ps1`'s
   list of paths no long gate step reads (`tests\`, `release.ps1`, this file, ..);
   the go tests read `docs\`, `msix\`, `winget\` and `release.yml`, so a change
   there runs the gate again. Prove early: `.\release.ps1 -DryRun` any day records
   the same verdicts, and the release later only checks them. After a change to
   `packaging\release-steps.ps1` or its list run `tests\release-steps-selftest.ps1`
   (about two seconds, a scratch repository).
3. **Commit** - writes `packaging\release-binaries.sha256` (via
   `packaging\release-binary-manifest.ps1 -Mode Write`, recording the stamp, PE
   version and SHA-256 of the six freshly built outputs while keeping the
   binaries themselves gitignored in `dist\bin\`; `dev\releases\` stays local-only per
   `RELEASE-LEDGER` 0.6) and commits it as `Build v<version>` if it changed. A
   dry run validates and prints the manifest without touching disk or the index.
4. **Push** - `git push origin main`, then create + push `v<version>`.
   **This is the point of no return** - it triggers the GitHub release.
5. **Wait** - polls until the GitHub Release carries all eight assets (setup
   EXE, zip, MSI and the separate `FileDOServ` MSI, each with its `.sha256`).
6. **winget** - downloads the SHA256, rewrites `winget/*.yaml`
   (`PackageVersion`, `InstallerUrl`, `InstallerSha256`, `ReleaseDate`,
   `ReleaseNotesUrl`), **checks them**, commits `Sync winget/ to v<version>`,
   pushes. The check is `packaging\check-winget-manifests.ps1 -Version
   <version>`: `winget validate` for the schema, the frozen
   `PackageIdentifier` and the five `PortableCommandAlias` names, the version
   in every URL, and `InstallerSha256` against the `.sha256` the release just
   published. It runs **before the commit**, because `microsoft/winget-pkgs`
   re-validates the PR in its own CI - which is after the tag is already out.
   A failure commits nothing and is recorded; the tag stands, and the
   checklist says how to resume.
   `-WingetInstallTest` adds the end-to-end proof: install from the manifest,
   run the installed `filedo`, uninstall. It writes into the profile of
   whoever runs the release, which is why it is opt-in, and it refuses if
   FileDO is already installed from winget on that machine. The manifest sets
   `ArchiveBinariesDependOnPath: true`: winget puts the package folder on PATH
   instead of a symlink per alias, keeping the package layout uniform with direct launches.
7. **Submit** - `wingetcreate submit` opens the PR to `microsoft/winget-pkgs`.
   The GitHub token reaches it in `WINGET_CREATE_GITHUB_TOKEN`, set for that
   one call - never on a command line, where the process list sees it. The
   exit codes of the winget commit, push and submit are all read. Right after
   the submit, `packaging\set-winget-pr-checklist.ps1` ticks the template
   boxes of the PR and fills its Description - each box only on evidence (CLA
   status, `winget validate`, schema, one manifest, no other open PR; the
   install box only under `-WingetInstallTest`). A box left empty is named in
   the output and is not fatal; run the script again, or tick it by hand.

   **7b. Scoop** - `packaging\update-scoop-bucket.ps1 -Version <version>` brings
   `bucket/filedo.json` in the own bucket `SerZhyAle/scoop-bucket` to the release:
   the zip's SHA256 is read from its `.sha256` and from GitHub's digest of the
   asset and must agree, exactly `version` and the `64bit` `url` and `hash` are
   rewritten (one commit `filedo: Update to version <version>` through the
   contents API), and the manifest is read back. A manifest that already carries
   the version is left alone, a newer one is never rolled back, and a failure is
   recorded like the winget step's. The bucket's own Excavator schedule (from
   the template) is not what keeps it current: GitHub never registered it.

   **7c. Chocolatey** - `packaging\update-chocolatey-package.ps1 -Version <stamp>`
   reads the portable x64 release ZIP's SHA256 from the GitHub asset digest and
   its `.sha256` sidecar. When they agree, it renders the source into a fresh
   directory under `temp\chocolatey\<stamp>\` and runs `choco pack`. The NuGet
   version is `YY.int(MMDD).int(HHmm)`, for example `26.1216.1400` for `2612161400`.
   The command prints the local package path for verification on STAGING.

   Before submission, record the candidate's passing STAGING install and uninstall
   results and obtain the owner's approval for that stamp. Register the version
   mapping under PACKAGE-VERSIONING W2 before the first publication. The owner
   configures the API key in Chocolatey for `https://push.chocolatey.org/` after
   the first STAGING check. Use `-ChocolateyPush` only for the approved stamp.
   The final checklist distinguishes a local package from a submission awaiting
   moderation. A failed requested submission returns exit 1 after the other
   channels finish. After moderation, verify the live package with
   `choco info filedo --source https://community.chocolatey.org/api/v2/`.
8. **Store** - builds the unsigned MSIX into `msix\out\`, **pinned to this
   release's stamp** (`filedo.exe` prints it; `filedo_win.exe` carries it as
   its PE version and `BuildStamp`), and **only from sources equal to the
   tag** (T3-F2): it refuses, and records the Store channel as failed, unless
   `git diff --quiet v<stamp> HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases'` succeeds and
   nothing is changed or untracked outside `winget\`, `docs\releases\`, and `dev\releases\`. In the normal flow HEAD is the tag
   plus the winget commit; under `-Resume` `main` may have moved on, and a
   package built from that would carry, under the tag's version, code no gate
   judged. `-Resume` fetches the tag from origin for this check, and
   `build-msix.ps1 -Stamp <stamp>` run by hand applies the same rule.
   The identity comes from `msix\identity.json` - `SZA.FileDO`, reserved in Partner Center and a
   frozen anchor - or from `-StoreIdentityName`. There is no placeholder
   default: without a reserved identity the step refuses. The package carries
   **no Explorer command**: the packaged `File DO..` group of SP-0020
   (`FileDOShell.dll` and its manifest verb) is opt-in through
   `build-msix.ps1 -ExplorerCommand`, which `release.ps1` never passes, and
   the packed-manifest check fails a default package that carries it
   (AUD-17-F1). That is what keeps the listing's "no Explorer entries" true;
   a Store build with the switch waits for SP-0020's exit criterion, SP-0005
   G3, and a listing/README edit (`msix/README.md` section 7).
9. **Site** - runs `packaging\set-release-manifest.ps1 -Tag v<stamp>` (reads the
   published release and its `.sha256` sidecars into
   `packaging\release-manifest.json`), renders all five landing pages
   (`docs/index.html`, `de`, `fr`, `ru`, `uk`) and the copy commands of the
   install guide (`docs/guides/install-and-explorer.html`, `de`, `fr`) with
   `packaging\render-site-release.ps1`, verifies `packaging\check-external-docs.ps1`,
   adds the names this version published to the compatibility baseline
   (`cmd\filedo\testdata\engine_compat_baseline.json`, FILEDO-1568),
   commits `Sync site to v<stamp>` and pushes `main`. Runs after Store MSIX so
   `Get-TagSourceDrift` continues checking exact tag equality outside `winget\`
   (plus `:!docs/releases` and `:!dev/releases` for historical tags and scratch tests); the
   release ledger under `dev\releases\` stays local-only and gitignored.
10. **Checklist** - prints what is done, what failed and why, and the one
    manual step left. A channel that failed after the tag (winget sync, push,
    submit, the MSIX, or site sync) does not stop the ones after it, is shown
    as `[ ]` with its reason, and makes the script exit 1;
    `release <stamp>: PASS` is printed only when every channel that ran succeeded.

### The operations run

`tests\prove-operations.ps1` is the part of the gate that uses the product the way a person does: every kind
of operation, on small data, each timed, each result checked. `release.ps1` runs it after `govulncheck`,
against `dist\bin\filedo.exe` (the binary the release ships); it is also run by hand, from the repo
root, with no arguments. Its last line is `operations-run <stamp>: PASS`, `FAIL` or `COULD NOT VERIFY`, with the
same exit codes as the build gate (0, 1, 2).

- **Judged by the result, not by the console.** Each step is a `filedo` run with `--events`: its exit
  code, the `result` event's verdict and the numbers in it (files and bytes copied, speeds, files checked)
  are the verdict. Data that was moved, sealed or restored is judged by a SHA-256 manifest of the source
  compared with the result (names, sizes, content, modification times) - never by filedo's own account of it.
  `compare` is informational by design (exit 0 on a difference), so its summary is read and the trees are
  judged by the manifest. A step with no `result` event, one that outlives `-BudgetSeconds` (90 s, then it is
  killed) and a prompt that cannot be answered (stdin is closed) are failures.
- **Tier 1, a folder under `%TEMP%`, no elevation:** help, the usage errors (an unknown command, a missing
  target and path: exit 2, "Not proven"), info, speed, clean, the seven copy modes (each manifest-checked),
  `--precount`, a `--stop-file` asked before the start (Stopped, nothing half-written), a repeated copy, a copy
  that must keep a different file, compare, `cmp .. del`, `cd` (report, `del old`, `move new`, the `abc` /
  `xyz` name rules), `check` (default, `--mode deep`, `--include-ext`, `--report json`, `--resume`) and its
  companion launcher, history (a run leaves an entry, its password never), `secure` / `unsecure` /
  `fdsec info` / `fdsec verify` in suites 1, 2 and 3 with the refusals (wrong password, a flipped byte, a cut
  container), `del` after a verified seal, `reveal -rw`, `wipe` (refused without the typed word, then
  `--force`), a batch run, the network target (this machine's own admin share, `\\localhost\C$\..`; skipped
  and said so when the account cannot reach it), and the virtual-disk verbs that need no elevation (`vd new`,
  `info`, `verify`, `export`, `add` / `list` / `forget`, a vault's wrong password, and every line of
  `tests\vd_batch.lst`). A password given as `p:<word>` must not reach the event stream or the output. A
  private `FILEDO_STATE_DIR` keeps the run out of your own state.
- **The load section, still no elevation:** the same operations on data sized so that each runs for seconds.
  On a few kilobytes every step is process start-up and no loss of speed could show; at seconds a step's
  noise is a few percent of it. Every size is one number in the `$Load` block of the script, with the
  measurement behind it: 2400 small files for the seven copy modes (about 1 ms a file; `safecopy` and
  `synccopy` 2.1-2.4), `cmp .. del` over 1000 pairs, two trees of 4500 tiny files for `check` and
  `check --mode deep` (a first run over a tree costs about 1 ms a file), `cd` and `wipe` over both, 768 MiB
  in six files for `secure` / `fdsec verify` / `unsecure`, a 640 MiB suite 2 file, a 1.5 GB `speed`, and a
  1.5 GiB virtual-disk container (`vd new .. fast`, `verify`, `clone`, `export raw`). The fixtures are read
  once before anything is timed, so Defender's first scan of a fresh file is not in a figure. Each step
  prints its time, its MB/s and its milliseconds a file. Two operations cannot be made to last seconds with a
  sane amount of data - `compare` reads metadata only (0.01 ms a file) and a big-file copy runs at 2 GB/s -
  so they are timed and never gate. The section needs about 4.5 GiB free on the temp drive and says
  `COULD NOT VERIFY` below 8 GiB. A load step that runs under 1.5 s is reported ("too noisy to compare well,
  raise its size"), so a plan gone stale - an operation got faster - says so itself.
- **Tier 2, mounted virtual disks:** `test` and `fill` are sized by the free space of their volume, so on a
  folder of the system drive they would take all of it; on a small virtual disk they are small. A 320 MB
  `.fdd`, carrying a third of its size in data (2000 small files and a 96 MiB one), is mounted, its reported size checked, then `device info`, `speed`, the capacity test, `fill` /
  `fill verify` / `clean` (free space back to where it started), a copy and its manifest, `check`, `cd`,
  `compare`, `probe` (refused without the typed word, then `probe yes`) and `recover` - the data must be
  byte for byte the same after both - a folder `wipe` and the drive-root `wipe` that must be refused (a
  canary file survives it), unmount, `vd verify` and "closed clean", a read-only remount that holds the data
  and refuses a write, `vd format` (the volume empty and the same size), a second capacity test, unmount and
  `destroy`. Then an encrypted **vault** (mount, a copy, unmount, a mount under a wrong password refused with
  no drive letter, the data back under the right one) and a **ram** disk (copy, `save`, unmount, "closed
  clean", remount, the saved data back). The drive letter is read from `vd status json` for each scratch
  container and refused unless it is new and not the system drive; a disk of yours that was mounted before
  the run is never a target.
- **Elevation.** Mounting needs administrator rights. From a console that is not elevated the script asks
  once (one UAC prompt) and runs tier 2 in an elevated child; declined or timed out is `COULD NOT VERIFY` (exit
  2), which stops the release. `-SkipMount` (`release.ps1 -SkipOpsMount`) drops tier 2 and the closing line
  names it as skipped.
- **Coverage is enforced.** The script keeps an inventory of every verb: a step, a line of `vd_batch.lst`, or
  an exemption with its reason. The verbs the exe's own help lists (`filedo -?`) are read at run time, and one
  with no inventory entry fails the run - a verb added later cannot go unexercised. The closing summary
  counts what ran, what is exempt and what was not run here (tier 2 under `-SkipMount`).
- **Compared with the last passing runs.** Every pass writes `timings.json` (step, tier, time, exit code,
  verdict and the counts of its result event). The baseline is up to eight earlier *passing* runs of this
  machine in `temp\evidence\ops-*\` (a run that did not pass is never one; after a `-Rebaseline` run the older
  ones stop counting). Against it:
  - **function:** a step that used to run and is gone, or one whose exit code, verdict or counts changed,
    fails the run. A change you meant is accepted with `-Rebaseline` (`release.ps1 -OpsRebaseline`), which
    prints it and makes this run the baseline.
  - **speed:** the reference is the median of the baseline. In the load section a step that normally runs
    1.5 s or more trips the gate at 1.5x its median and 500 ms over it, a shorter one at twice and 300 ms;
    so does the process start-up figure (the best of seven `filedo -?` runs, at twice its median and 20 ms
    more - the best of seven is the figure noise cannot inflate). A tripped gate measures the load section
    once more on fresh data and fails only if the best of the two passes still trips - noise is added time,
    one slow second is not a regression. A load step at 1.25x and 250 ms, any tier 1 or tier 2 step at twice
    its median (150 ms over; 500 ms in tier 2), and a median step ratio of 1.5 across tier 1, are listed as
    advisory. The gates apply from three passing runs; before that the run says so and only records. The
    closing summary shows the spread of the load steps over the baseline, so how comparable the figures are
    is itself on the page. The thresholds are pinned by `tests\prove-operations-selftest.ps1` (a second, no
    filedo run); change one and that file in the same edit.
  - **budget:** a step over `-BudgetSeconds` (90 s) is killed and fails, whatever the baseline says.
- **Not covered, on purpose:** `ui` / `dm` (`filedo_win.exe --selftest` covers the shell), `vd auto` and
  `vd stop` (they change the machine or drop every mounted disk), `fdsec register` / `unregister` (the
  Explorer registration, proven by its own tests), `reveal` without `-rw` (it launches an application), and
  the `filedo_fill` / `filedo_test` companions (they fill). `device C: info` is not run either: it walks the
  whole drive (over a minute on a system drive), so a device's info is checked on the small disk of tier 2.
- **Evidence** - per-step output, event streams and `timings.json` - goes to `temp\evidence\ops-<run-id>\`
  (git-ignored, private; the last dozen runs are kept); the scratch data is removed after a pass and kept
  after a failure.

### The release ledger

`dev\releases\` is the local, gitignored repository ledger of what was built, what each channel carries and what was published
before (`RELEASE-LEDGER` 0.6, canon `RELEASE_AND_DISTRIBUTION` section 10): `channels.json` (declared by hand: the
packages and the channels), `builds.json` (the last build of each package, flavor and kind), `history.jsonl`
(every publication event, append-only) and `RELEASES.md` (rendered after every write, never edited). There are
two packages - `filedo` (the zip, the MSI and the setup installer, one `yyMMddHHmm` stamp) and `filedo-msix` (the
Store package, `yy.MMdd.HHmm.0`) - and four channels: `github`, `winget`, `installer` (the setup EXE, read from
the latest GitHub Release) and `msstore`. The writer is the canon's, reached through `packaging\release-ledger.ps1`,
which finds the installed sza plugin's copy:

```powershell
.\packaging\release-ledger.ps1 show       # the last builds, the live version and what is in flight per channel
.\packaging\release-ledger.ps1 probe      # read-only: GitHub, winget, the Store; writes only what changed
.\packaging\release-ledger.ps1 history    # every publication, newest first
.\packaging\release-ledger.ps1 confirm -Key msstore -Version <yy.MMdd.HHmm.0> -State submitted -Url <the page that shows it>
```

Who writes what: `build.ps1` and `msix\build-msix.ps1` record the build as their last step (a `test` build, except
the gate build of `release.ps1` and a Store package built with `-Stamp`, which are `release` builds); `release.ps1`
records each channel step as it happens (step 5 GitHub and the installer `live`, step 7 winget `submitted` - or
`pending` when the submit failed - and step 8 the MSIX `pending`) locally in `dev\releases\` without
committing or pushing the ledger (`RELEASE-LEDGER` 0.6). A ledger failure is one yellow line and never fails a build or a release. What no script
sees - the Store submission, a merged winget pull request - is the owner's moment: run `probe` after it, or
`confirm` it with the page that shows it. Two edges of the writer: its winget probe cannot see an open pull
request whose version has no dot (a FileDO stamp), so `release.ps1` records the pull request itself (or `publish`
by hand), and `import` stamps the merged winget versions with the import time.

The three hooks are proven on a scratch repository, in about twelve seconds and with no build, by
`tests\test-ledger-hooks.ps1` (exit 0 passed, 1 a defect, 2 no writer to try); run it when a hook changes. The first real
build and the next release that write through them prove the wiring itself.

### The release notes on the site

The site's release notes (`docs/guides/release-notes.html`, with its `docs/de/` and `docs/fr/` pages; the
address is a published one - SITE-STRUCTURE rule 8) are the same list as the Version History in `README.md`,
written by hand in the same edit as that entry: one `<section class="section" id="v<stamp>">` per shipped
release, newest first, ru/en/ua in the runtime page and one language per locale page. `Unreleased` is not a
release and does not appear. `packaging\check-external-docs.ps1` (step `releasenotes`) fails when the three
pages and the README disagree on which releases exist or in what order; the translation fingerprints are
re-recorded with `-Record` after the translations are read.
### The one manual step

**Microsoft Store upload.** The Store has a submission API and the Store
Developer CLI (`msstore`), but FileDO makes no write call through either, so
the last leg is manual (Microsoft re-signs the unsigned package during
certification - no paid cert needed): upload `msix\out\FileDO_<ver>.msix`; write this release's
"What's new" into `msix\listing\<code>.txt` (`@@ReleaseNotes`), export the
listing and run `.\msix\build-store-listing-csv.ps1 -Refresh ReleaseNotes`,
import `msix\out\store-import`; submit. When `assets\make-product-icons.ps1 -Check` prints a `NOTE` for
`store.ms.logo` (the Store logo set was rendered from another drawing than the master - true after FILEDO-0236
until the first release re-renders it), run `.\assets\make-product-icons.ps1 -StoreLogos` (headless Edge, about a
minute) before the submission, commit the set and the manifest, and upload the larger file of each pair from
`msix\store-logos\<locale>\` in the listing's Store logos section (PRODUCT-IDENTITY rule 10: the listing changes in
the same release as the picture). When `assets\social-preview.png` changed since the previous release (as after
FILEDO-0240), upload it in the GitHub repository's **Settings > General > Social preview** at the release too. Then update over a **real prior
install** and check the version and the notes. The full path - identity, build,
listing, screenshots, click path - is `msix/README.md`. The read-only Store preflight
runs before the tag (`release.ps1`). It checks, read-only, for a pending submission, a version not greater than the live one, a price that is not Free, a missing identity file and no live submission (rules 23 (a), (b), (d), 25). It does not test rule 22, rule 23 (c), (e) and (f), or the credential expiry unless `-StoreCredentialExpiry yyyy-MM-dd` is given. A refusal stops the release before the tag; an unavailable channel prints one manual line and the release goes on. Evidence: `temp\evidence\store-preflight.log`. It never writes to the
Store.

**Before that upload**, from an **ADMIN** PowerShell:

```powershell
.\msix\build-msix.ps1 -SelfSign                        # the only installable shape
.\msix\test-store-package.ps1 -TrustTestCert           # WACK + the privacy-policy URL
```

The Windows App Certification Kit runs the test families the Store runs at
certification, against the local-test package; the same script checks that the
privacy-policy URL the listing carries answers 200 (Store policy 10.5). It
proves nothing about the reserved identity or Microsoft's re-signing - the
local-test package has neither - and it never uploads anything. A test that is
not `PASS` is printed with the Store's own wording, including the optional ones:
required failures block the check, while optional findings are reported as advisories under Microsoft's
Desktop Bridge test policy. The raw overall verdict remains visible, including `WARNING`.

The release workflow does its own last check before it publishes: every
`.sha256` sidecar is re-read and its asset re-hashed
(`packaging/verify-sha256-sidecars.ps1`). That file is what the download page
tells people to compare against, and what step 6 above syncs
`InstallerSha256` from.

The workflow itself (`.github/workflows/release.yml`) guards the other end of
the tag:

- **Only a real release tag builds.** The tag reaches the scripts through the
  environment, never spliced into a script, and must be `v` + a real
  `yyMMddHHmm` date whose commit is on `origin/main`; anything else stops in
  "Resolve version", before an artifact exists. A dispatched run checks out
  `refs/tags/<input>`, never a branch of the same name.
- **The tag is bound to a gate verdict** (AUD-68-F1, REL-01). "Bind the tag to
  the release gate" runs `packaging\release-binary-manifest.ps1 -Mode Verify`
  against the tagged tree's `packaging\release-binaries.sha256` and fails
  unless the manifest records the tag's stamp, its PE version, and valid SHA-256
  hashes for all five release-gate outputs (`filedo.exe`, `filedo_check.exe`,
  `filedo_fill.exe`, `filedo_test.exe`, `filedo_win.exe`). Only `release.ps1` puts that there: its gate builds
  and verifies the local binaries with the stamp and step 3 commits the manifest
  as `Build v<stamp>`, while the compiled binaries themselves stay local-only. A
  `v*` tag pushed by hand on another commit stops here.
- **The gate's go tests run before anything is built** (AUD-68-F1, owner
  decision 2026-10-01). "Go test gate (as build.ps1)" runs, with the pinned
  Go and `windows/amd64`, the same `go test` calls as `build.ps1 -Test`: the
  `cmd\filedo-test` module compile check, `./fdsec/ -short`, `./vdisk/`, and
  `./cmd/filedo/ -vet=off` with its version resource and
  `FILEDO_FDSEC_REQUIRE_REPO_ROOT=1`. A failing test stops the job. Not
  repeated there: the vet baseline, the placement check, the GUI selftest and
  the PE-shape checks - those run only in the local gate.
- **Latest only moves forward.** The release is marked Latest - what the
  site's download button serves - only when its stamp is greater than the
  current Latest's.
- **A published release is never overwritten** (AUD-20-F1). The build is not
  reproducible (zip mtimes, MSI and bundle codes and timestamps), and
  winget-pkgs and every user who compared a SHA256 hold the first run's
  hashes. So the publish job reads `gh release view <tag> --json assets`
  first and fails - "Refuse to overwrite a published release" - if the
  release already carries any of the eight asset names; the upload step also
  runs with `overwrite_files: false`. There is no override input. A run that
  failed before publishing (no release, or a release with none of the eight)
  still goes through.
- **Least privilege.** Every action is pinned to a commit SHA, checkout does
  not persist the token, WiX is pinned to `5.0.2`, and the Go is `1.27.5`
  (`GOTOOLCHAIN=local`, checked against `go.mod`). The Windows build job can
  only read the repository; a separate job that runs no project code takes
  the eight verified files and is the only one allowed to write the release.
- **No known-vulnerable code ships.** `govulncheck -mode=binary` reads every
  Go executable before anything is published.

### Prerequisites for a release

- `gh` authenticated (`gh auth login`) - used for push, release polling,
  asset download, and the winget submit token.
- `wingetcreate` - `winget install Microsoft.WingetCreate`.
- Go `1.27.5` (the `go.mod` toolchain pin) and goversioninfo `v1.4.1` - the
  gate refuses any other, because it must build what the workflow builds.
- govulncheck - `go install golang.org/x/vuln/cmd/govulncheck@v1.8.0`.
- For the operations run's mounted-disk tier: the ability to accept one UAC prompt, and the Windows iSCSI
  initiator service (the same the Disk Manager needs). Without them pass `-SkipOpsMount`.
- For the MSIX: Windows SDK (`makeappx`) + .NET 10 SDK (`dotnet`) - see
  `msix/README.md`. Skip with `-SkipStore` if unavailable.

### The installer, and what has to be proven about it

Two artifacts ship, and the EXE is the one to point people at:
`FileDO-<version>-setup.exe` is a Burn bundle that carries
`FileDO-<version>-windows-x64.msi` inside it, shows the MSI's own wizard, and
supports `/quiet`, `/passive`, `/uninstall` and `/log <file>`. The bare MSI
stays published for deployment tools. The bundle adds no install behaviour of
its own - what gets installed is decided by `packaging\wix\FileDO.wxs` alone.

**The asset names are a contract with the site.** The landing page
(`docs/index.html`) asks the `releases/latest` API for the release and picks its
download links by suffix: `-setup.exe`, `-windows-x64.zip`, `-windows-x64.msi`,
and `<name>.sha256` for the hash link. Rename an asset in `release.yml` and the
button quietly falls back to the plain Releases page - the page still works,
but nothing downloads from it. The site therefore never needs an edit for a
release, and a release never breaks it, as long as those suffixes hold. The
installer is also **not code-signed**, and the landing page, the release body,
the trust page, the install guide and every README say so next to the download;
the day that changes, those lines change in the same edit.

The MSI is what makes FileDO a Windows program rather than a folder of
executables, so it carries the operations an install is expected to perform:
`PATH`, a Start menu entry, a desktop icon, and the Explorer integration - the
`.fd-sec` document type and the cascading `File DO..` group on every file
(secure and its three dispositions, unsecure and its delete, wipe, check,
info). Those are one feature the user can deselect
(`WixUI_FeatureTree`, or `ADDLOCAL` for a silent install), and `MigrateFeatures`
carries that choice into the next version.

Before shipping a release whose installer changed, run these by hand and paste
the result into the PR - a fresh install alone does not prove an upgrade:

1. **Update over a real prior install.** Install the previous setup EXE, then
   the new one. `C:\Program Files\FileDO` holds one copy, Apps and features
   lists **one** FileDO, the shortcuts still work, and the feature selection
   made the first time is still in force. Do it once more with two builds
   stamped the same day (one at 12:00, one at 17:00): still one FileDO, and
   `Get-CimInstance Win32_Product -Filter "Name='FileDO'"` returns one row
   (native: `filedo query apps` hides system components and merges equal entries,
   so it cannot count MSI registrations).
2. **Change.** Apps and features > FileDO > Modify (Uninstall/Change in the
   classic Control Panel) opens the MSI's maintenance page; Change shows the
   feature tree, and turning Explorer integration off and on there takes the
   `File DO..` group away and puts it back. The setup EXE uses
   `WixInternalUIBootstrapperApplication` with `DisableModify="button"` for
   exactly this.
3. **The wizard reads like a product, not a template.** The Welcome page says
   what FileDO is, the Customize page describes each feature as you click it,
   and the artwork is FileDO's. If any page shows WiX's stock blue graphic or
   "The Setup Wizard will install [ProductName] on your computer", the build
   lost `-loc packaging\wix\FileDO.en-us.wxl` or the two `-d ...Bmp` defines.
4. **The group.** Right-click any file -> `File DO..` (under *Show more
   options* on Windows 11) and the sub-menu opens with ten entries in this
   order: Secure, Secure and delete original, Secure and wipe original, Secure
   with a random name, [separator], Unsecure, Unsecure and delete container,
   Unsecure and start, [separator], Wipe this file, Check this file, Info.
   Click `Info`: the console must still be on screen afterwards with `Press
   Enter to close this window..`, which is what proves the pause flag
   survived into the registry.
   A `.fd-sec` file shows the FileDO icon, and a double-click asks for the
   password and then opens the original in whatever program owns its real
   extension. Nothing named `Secure with FileDO` or `Unsecure here` is left.
5. **Deselecting works.** `msiexec /i <msi> /qn ADDLOCAL=Main` leaves no
   Explorer entries, no `.fdd` type and no desktop icon. The `.fdd` feature
   (`DiskContainerIntegration`) has its own checklist - install, deselect,
   the double-click routes, uninstall with `reg query` before and after (native:
   the walk reads the keys on a machine with no FileDO installed) - in
   `tests/vd_manual.md`, sections 1 to 3.
6. **Uninstall leaves nothing.** After a removal, `HKLM\Software\Classes\.fd-sec`
   and `...\FileDO.SecureContainer` are gone, and so is the `PATH` entry.
7. **The portable path still works.** From the unzipped build,
   `filedo fdsec register` then `filedo fdsec unregister` - the same group and
   document type, written per user and taken back.
8. **The site button.** Once the release is public, open the landing page:
   *Download for Windows (setup.exe)* points at the new file, shows its name
   and size, and the *SHA256* link opens the `.sha256` asset. Downloading it
   from the browser and running it shows the SmartScreen prompt the page warns
   about - if it does not, the signing status changed and the copy is stale.

The registry shape has two writers - `packaging\wix\FileDO.wxs` and
`cmd\filedo\fdsec_register*.go`. They are one contract; a change to either one
is a change to both, in the same commit.
`TestRegistryParity_TheMSIAndFdsecRegisterWriteTheSameShellIntegration`
(`cmd\filedo\registry_parity_test.go`, part of the gate) runs the real
`fdsec register -all-users` into a scratch key and compares every key, value,
label and command line with what the wxs writes, in both directions.

### If something fails mid-release

- **Failed before the tag** - fix the cause, commit, and run `.\release.ps1` again
  without `-Version`: it takes the stamp of the failed run and repeats only the
  steps whose inputs changed (the list of reused steps is printed). `-Fresh`
  starts over with a new stamp.

A release whose tag is out and whose CI failed before publishing is resumed,
not re-cut. A release that was **published** and is broken is never repaired
in place: it is fixed by a new stamp (a new release), because its hashes are
already in winget-pkgs and on users' screens, and the workflow refuses to
overwrite it anyway.

- **Tag pushed, CI still running** - wait for the run. Do not re-dispatch
  it: the duplicate queues behind the first (the workflow serializes per
  tag) and, once the first has published, fails at "Refuse to overwrite a
  published release". `.\release.ps1 -Resume -Version <stamp>` covers a wait
  that timed out.
- **Tag pushed, CI failed before publishing** (the build job failed, or the
  publish job failed before "Create GitHub Release") - fix what failed,
  re-dispatch the workflow from the Actions tab for the same tag, and
  continue with `.\release.ps1 -Resume -Version <stamp>`: it checks that
  `v<stamp>` is on origin, skips steps 1-4, waits for the release to carry
  all eight assets, and goes on with winget and the Store. A failure in "Bind
  the tag to the release gate" or "Go test gate" is in the tagged sources
  themselves, so a re-dispatch fails the same way: fix it and cut a new
  stamp.
- **Store step failed** - fix the cause, then `.\msix\build-msix.ps1 -Stamp
  <stamp>` (or `.\release.ps1 -Resume -Version <stamp> -SkipWinget`). Both
  build only from sources equal to `v<stamp>`: HEAD's tree must equal the
  tag's outside `winget\`, `docs\releases\`, and `dev\releases\` and nothing may be changed or
  untracked outside them. When `main` has moved on since the tag, build from a worktree of
  the tag instead: `git worktree add ..\FileDO-v<stamp> v<stamp>`, run
  `.\msix\build-msix.ps1 -Stamp <stamp>` there, copy `msix\out\` out, then
  `git worktree remove ..\FileDO-v<stamp>`. The build records itself in the
  worktree's copy of the release ledger, which goes with it, so record it from
  the main tree: `.\packaging\release-ledger.ps1 build -Package filedo-msix -Kind release -Version <yy.MMdd.HHmm.0> -Artifact msix/out/FileDO_<version>.msix`.
- **A partial release exists** (the run failed mid-upload, so the release
  carries some of the eight assets) - the re-dispatch is refused until that
  release is gone. Delete the **release, not the tag**, by hand
  (`gh release delete v<stamp> --repo SerZhyAle/FileDO`, no `--cleanup-tag`),
  then re-dispatch and resume as above. Only while nothing of it has reached
  winget: if `winget\` was already synced or submitted from it, cut a new
  stamp instead.
- **winget step failed** (sync check, commit, push, or submit) -
  `.\release.ps1 -Resume -Version <stamp> -SkipStore`. It re-syncs `winget\`,
  checks it, commits and pushes if needed, and submits. When `wingetcreate
  submit` fails (a gh token without the workflow scope cannot sync the fork),
  `packaging\submit-winget-pr-api.ps1` opens the same pull request by the API;
  an open one for the version is never doubled.
- **Where `-Resume` runs** - in its own clone of origin's `main` under
  `temp\release-resume\<stamp>\`, so uncommitted work in this checkout neither
  stops it nor enters it. The local-only files come from here, `dev\releases\`
  is a junction to this checkout's ledger, and the built MSIX is copied to
  `msix\out\`. A passed run removes the clone, a failed one keeps it. `tests\test-release-resume.ps1` checks this copy, the API route and the Chocolatey lookup with no network; run it by hand when one of those scripts changes. Commit
  and push a fix to `release.ps1` before resuming with it, and `git pull
  --ff-only` here afterwards.
- **Scoop step failed** - `pwsh -NoProfile -File .\packaging\update-scoop-bucket.ps1
  -Version <stamp>` (add `-DryRun` to see the three lines it would change first).
  It reads the bucket again, so a run after a partial one is safe.
- **By hand**, when the script cannot run (steps 6-8):
  ```powershell
  $v = '<stamp>'; $tag = "v$v"; $zip = "FileDO-$v-windows-x64.zip"
  gh release download $tag --repo SerZhyAle/FileDO --pattern "$zip.sha256" --dir $env:TEMP --clobber
  # edit winget\*.yaml: PackageVersion "$v", InstallerUrl .../$tag/$zip,
  # InstallerSha256 (the first word of $env:TEMP\$zip.sha256, upper case),
  # ReleaseDate, ReleaseNotesUrl .../releases/tag/$tag - then check them:
  .\packaging\check-winget-manifests.ps1 -Version $v
  git add -- winget; git commit -m "Sync winget/ to $tag"; git push origin main
  $env:WINGET_CREATE_GITHUB_TOKEN = gh auth token
  wingetcreate submit winget
  Remove-Item Env:WINGET_CREATE_GITHUB_TOKEN
  .\msix\build-msix.ps1 -Stamp $v        # step 8, from sources equal to $tag; the upload stays manual
  ```
- **Verify after merge** - `winget show SerZhyAle.FileDO`.
