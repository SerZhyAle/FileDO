#Requires -Version 7.0
# ============================================================================
#  FileDO - "SBORKA" (BUILD): the local, zero-CI flow.
#
#  Build every distributable executable into dist\bin\, optionally test
#  locally, optionally commit. This script is the BUILD half of the project's
#  two-flow model (see RELEASE.md):
#
#    BUILD  (this script) -> compile, test locally, commit. Never touches CI.
#    RELEASE (release.ps1) -> the ONLY thing that tags v* and triggers GitHub.
#
#  HARD RULE: build.ps1 must never create or push a `v*` tag. Tagging is what
#  starts the public GitHub release, so it lives exclusively in release.ps1.
#  That separation is what lets you "just build" without spending a CI run or
#  publishing anything.
#
#  Variants produced (all of them, every run):
#    1. filedo.exe        - main all-in-one CLI (version stamped from build time)
#    2. filedo_fill.exe   - standalone "fill" tool   (cmd\filedo-fill)
#    3. filedo_check.exe  - standalone "check" tool  (cmd\filedo-check)
#    4. filedo_test.exe   - standalone "test" tool   (cmd\filedo-test)
#    5. filedo_win.exe    - Windows GUI front-end    (filedo_wpf, WPF / .NET 10)
#    6. filedo_commander.exe - FileDO Commander (filedo_commander, WPF / .NET 10), with its
#       schemes\ folder beside it; staged with the others into the ZIP and the installer's own
#       Commander feature (FILEDO-0508)
#    7. FileDOShell.dll  - 5-locale Win32 MUI string resource DLL & Explorer command
#       (shellext\build-shellext.ps1, FILEDO-0868); staged beside filedo.exe in the MSI
#    8. filedo_thin.exe  - opt-in native C++17 Win32 console thin client
#       (thinclient\build-thinclient.ps1, FILEDO-1982 / FILEDO-2014); staged beside filedo.exe
#
#  Requirements: Go toolchain on PATH - exactly the version go.mod's `toolchain`
#  line pins - plus goversioninfo v1.4.1 (Go variants), and MSBuild / VS Build
#  Tools (the Windows GUI). The host must be able to run amd64 executables.
#
#  The Go executables are built exactly as .github/workflows/release.yml builds
#  them (SP-0030 REL-04, CI-03): windows/amd64, CGO off, the pinned toolchain,
#  goversioninfo -64 (PE version + app.manifest), -trimpath. The gate therefore
#  tests a build of the same source, toolchain and flags as the one that ships -
#  not a 386 build - and its go test runs are amd64 as well. It does NOT test the
#  shipped bytes: release.yml rebuilds every executable on the runner, re-runs this
#  gate's go tests on the tagged source before it builds anything, and smoke-checks
#  its own build (-?, PE version, govulncheck); the GUI selftest and the PE-shape
#  checks below run only here (AUD-68-F1). The Store MSIX is likewise rebuilt by
#  msix\build-msix.ps1, from sources equal to the tag.
#
#  A plain `.\build.ps1` produces EVERYTHING that is distributable - the five
#  executables AND both installer artifacts. No switch is needed for the normal
#  case; the switches below only subtract work or add the test gate.
#
#  Usage (from the repo root):
#    .\build.ps1 -Fast                 # between releases: only the checks of 5 s or less, nothing built
#    .\build.ps1                       # exes + installer (the normal case)
#    .\build.ps1 -Test                 # ..and run the smoke-test + go test gate (the release tier)
#    .\build.ps1 -Test -Commit "msg"   # ..and commit, only if both pass
#    .\build.ps1 -Test -FailFast -HelpFreshness   # release.ps1: cheap checks + help freshness first, stop there on a miss
#    .\build.ps1 -Test -ChecksOnly     # build nothing: smoke + cheap checks on dist\bin as it is (release.ps1 reuse)
#    .\build.ps1 -SkipGui              # Go variants only (no MSBuild needed)
#    .\build.ps1 -SkipInstaller        # no dist\ artifacts (fast inner loop)
#    .\build.ps1 -Install              # build, then RUN the installer here
#    .\build.ps1 -DeployTo C:\Tools    # ..and copy the exes there once all passed
#
#  Deploying goes to -DeployTo <folder>, else the FILEDO_DEPLOY_DIR environment
#  variable, else the tools folder C:\GD\tc\SZA\_APP when it exists (-DeployTo ''
#  turns it off). It runs last - after the gate and the installer - and copies only
#  the *.exe and *.bat files, so a build that failed never overwrites
#  working tools and no log or history file travels along (REL-07). A file that is
#  in use is reported and skipped; it never fails a build that passed.
#
#  The installer is built from the same wxs files the release workflow uses and
#  from the same staged files, so an installer defect is found here rather than
#  in a tagged run. Two artifacts land in dist\, which .gitignore keeps out of
#  the repository:
#
#    FileDO-<version>-windows-x64.msi  - the package itself
#    FileDO-<version>-setup.exe        - the setup EXE that carries that MSI
#                                        inside it; this is what a person
#                                        downloads and double-clicks
#
#  Without the WiX tool installed, the installer step says so and is skipped -
#  a missing packaging tool must not fail a build of the code. `-Msi` demands
#  it instead: with that switch a missing WiX is exit 2 ("nothing was proven"),
#  which is what release.ps1 wants before it tags anything.
#
#  -Install runs that setup EXE on THIS machine (Windows will ask for
#  elevation) and waits for it. It is the only switch here that changes the
#  machine; everything else is still local, publishes nothing and tags nothing.
#
#  -Fast is the check between releases (SP-0173): it builds nothing and runs only the
#  gate steps whose recorded time is 5 s or less, ending in `fast-gate: PASS|FAIL|COULD
#  NOT VERIFY`. The full build and every slower step run in -Test, which release.ps1 runs.
#
#  Exit codes (with -Fast, the fast tier's verdict on the same scale):
#    0  build (and, with -Test, the gate) succeeded
#    1  a defect was found - a build error, or a gate that failed
#    2  the gate could not verify: a prerequisite is missing, so nothing was
#       proven. Not a pass and not a defect report.
# ============================================================================
[CmdletBinding()]
param(
    # Run the local test gate after a successful build (smoke-run + go test).
    # This is the release tier: every step, whatever it costs.
    [switch]$Test,
    # Run only the fast tier - the gate steps whose recorded time is 5 s or less - and
    # build nothing. The check between releases (SP-0173, canon TESTING_AND_QA section 2).
    [switch]$Fast,
    # Explicit user restriction: do not invoke Git, and report the Git-dependent step as unverified.
    [switch]$NoGit,
    # Use this exact yyMMddHHmm stamp instead of the current time. release.ps1
    # passes the tag's stamp so the gate, binary manifest and tag agree.
    [ValidatePattern('^\d{10}$')]
    [string]$Version,
    # Commit message. When set, stages everything and commits ONLY if the build
    # (and the test gate, which is forced on) succeeded. Never tags, never pushes.
    [string]$Commit,
    # Skip the VB.NET GUI build (handy when MSBuild/VS Build Tools are absent).
    [switch]$SkipGui,
    # Skip the installer entirely - no dist\ artifacts. For a fast inner loop.
    [switch]$SkipInstaller,
    # Require the installer: a missing WiX becomes exit 2 instead of a skip.
    # The installer itself is built either way; this only says how hard a
    # missing packaging tool is. release.ps1 passes it before it tags.
    [switch]$Msi,
    # With -Test: build nothing and judge the executables already in dist\bin - the smoke check and the
    # cheap checks only, then the verdict (FILEDO-0375). release.ps1 passes it when its record says the
    # long steps of the gate already passed on the same inputs; a plain run has no use for it.
    [switch]$ChecksOnly,
    # With -Test: the smoke check and the cheap checks run first; when one of them fails or could not
    # verify, the gate ends there, before the go tests and the GUI selftest (FILEDO-0375).
    [switch]$FailFast,
    # With -Test: add the in-app help freshness check (packaging\check-help.ps1 -Exe: regenerate the help
    # set from the built filedo_win.exe and compare it with docs\help) to the cheap checks. It needs an
    # interactive desktop session; release.ps1 passes it.
    [switch]$HelpFreshness,
    # With -HelpFreshness and -ReleaseDocs: save temp\release-steps\<version>\help-freshness.json as soon
    # as step 1i passes, before Go tests, GUI selftest and MSI run (FILEDO-1773).
    [switch]$RecordHelpFreshness,
    # With -HelpFreshness and -ReleaseDocs: reuse a matching temp\release-steps\<version>\help-freshness.json
    # computed against the built filedo_win.exe instead of repeating the capture (FILEDO-1773).
    [switch]$ReuseHelpFreshness,
    # Release mode of the help and internal-docs checks (FILEDO-0988, FILEDO-1016): documentation debt fails
    # instead of being counted. release.ps1 passes it on every gate run; without it the debt is printed and passes.
    [switch]$ReleaseDocs,
    # Build the installer and RUN it - the setup EXE starts, Windows asks for
    # elevation, and this script waits for it and reports how it ended. This
    # is the only switch that changes the machine it runs on.
    [switch]$Install,
    # Copy the built executables into this folder after everything else passed.
    # Default: the FILEDO_DEPLOY_DIR environment variable, else the owner's tools
    # folder C:\GD\tc\SZA\_APP when it exists on this machine, else nothing is
    # copied anywhere. -DeployTo '' switches deployment off (run.ps1 does).
    [string]$DeployTo = $(if ($env:FILEDO_DEPLOY_DIR) { $env:FILEDO_DEPLOY_DIR } elseif (Test-Path -LiteralPath 'C:\GD\tc\SZA\_APP' -PathType Container) { 'C:\GD\tc\SZA\_APP' } else { '' })
)

if ($NoGit -and $Commit) { throw '-NoGit cannot be combined with -Commit.' }
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
# StrictMode refuses to read an automatic variable no native command has set yet.
# Global, never script-scoped: a script-scoped copy would shadow every later exit code.
$global:LASTEXITCODE = 0
$root = $PSScriptRoot
# FILEDO-1138: file steps go through the installed filedo, never dist\bin (the program under test);
# the helper falls back to native PowerShell without it (CI, bootstrap, FILEDO_CLI_DISABLE=1).
. (Join-Path $root 'scripts\filedo-cli.ps1')

# A file wildcard copy: Copy-Item "<Folder>\<Name>" <Destination> -Force.
function Copy-BuildFile([string]$Folder, [string]$Name, [string]$Destination) {
    foreach ($file in @(Get-FileDoListing -Path $Folder -Name $Name)) {
        Copy-FileDoItem -Source $file -Destination (Join-Path $Destination (Split-Path $file -Leaf)) -Replace -Permanent
    }
}

# REL-06: every relative path below (`go test ./fdsec/`, `go vet ./cmd/filedo/`) means
# the repository, whatever directory the caller stands in. The try below has no body
# indentation of its own; it exists so that every `exit` - there are many - leaves
# through the finally at the end, which puts the caller's location and Go environment back.
Push-Location $root
$savedGoEnv = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED; GOTOOLCHAIN = $env:GOTOOLCHAIN }
try {

# CHECK-VERDICT rule 11: an exit that sets a verdict code ends in the verdict line, the early ones too.
# Under -Fast it is the fast gate's line, under -Test the build gate's, naming the step that stopped the
# run (FAIL) or what could not be checked (COULD NOT VERIFY). A plain build is a build, not a check, and
# keeps its prose. The prose reason is printed by the caller, before this.
function Exit-Gate([int]$Code, [string]$Step) {
    $subject = if ($Fast) { 'fast-gate' } elseif ($Test) { "build-gate $(if ($version) { $version } else { 'unknown' })" } else { '' }
    if ($subject -and $Code -eq 1) { Write-Host "${subject}: FAIL (1 step(s): $Step)" -ForegroundColor Red }
    elseif ($subject) { Write-Host "${subject}: COULD NOT VERIFY ($Step)" -ForegroundColor Yellow }
    exit $Code
}

# CHECK-VERDICT 0.16 rule 14 (FILEDO-0337): an aggregator quotes each child's own verdict line before
# its own - a passing child step too, not a bare OK. A child check's verdict line is its last
# non-empty stdout line (rule 5; verified: every gated check script ends with it before `exit 0`).
# '' when the child printed nothing, so the step keeps its bare OK.
function Get-ChildVerdict([string]$childOut) {
    $last = ''
    if ($childOut) {
        $nonEmpty = @(($childOut.Trim() -split "`r?`n") | Where-Object { $_.Trim() })
        if ($nonEmpty.Count) { $last = $nonEmpty[-1] }
    }
    $last
}

# ---- Fast tier (-Fast) ------------------------------------------------------
# Between releases nothing that takes more than 5 seconds runs: no build, no go test, no GUI
# selftest. -Fast runs the gate steps whose recorded time is 5 s or less (the measured list is
# in ENGINEERING.md "The measured list") with the same scripts -Test calls, and builds nothing. Every step stays
# in -Test, which release.ps1 runs whole before it tags.
if ($Fast) {
    $contradicting = @(
        if ($Test) { '-Test' }
        if ($Commit) { '-Commit' }
        if ($Msi) { '-Msi' }
        if ($Install) { '-Install' }
    )
    if ($contradicting.Count) {
        Write-Host "-Fast builds nothing, so it cannot be combined with $($contradicting -join ', ')." -ForegroundColor Yellow
        Exit-Gate 2 "-Fast with $($contradicting -join ', ')"
    }
    Write-Host "== Fast tier (nothing is built; the release tier is -Test) =="
    $fastSteps = [ordered]@{
        'check-placement' = 'check-placement.ps1'
        'command-catalog' = 'check-command-catalog.ps1'
        # internal-docs moved to the release tier (-Test step 1d): 11.38 s with its 8 generators and 4.51 s even
        # without them (FILEDO-1801).
        'build-inputs'    = 'check-build-inputs.ps1'
        'service-excluded' = 'check-no-filedoserv.ps1'
        'lazy-init'       = 'check-lazy-init.ps1'
        'help-pages'      = @{ Path = 'packaging\check-help.ps1'; Args = @{ Release = $ReleaseDocs } }
        # FileDO Commander's STAGING suite must grow with Commander (new run kind, planner verb, action, scheme or
        # fixed finding): the static half of tests\run-commander-stage.ps1, about 2 s. Its regression findings warn
        # here and fail only in the release tier (release.ps1).
        'commander-stage' = @{ Path = 'tests\check-commander-stage-coverage.ps1'; Args = @{ Fast = $true } }
    }
    $fastFailures = [System.Collections.Generic.List[string]]::new()
    $fastUnverified = [System.Collections.Generic.List[string]]::new()
    $fastClock = [System.Diagnostics.Stopwatch]::StartNew()
    foreach ($name in $fastSteps.Keys) {
        Write-Host "$name ..." -NoNewline
        $stepClock = [System.Diagnostics.Stopwatch]::StartNew()
        if ($NoGit -and $name -eq 'build-inputs') {
            $stepOut = "${name}: COULD NOT VERIFY (Git prohibited for this run)"
            $stepCode = 2
        } else {
            # a step is a script in packaging\, or @{ Path = <repo-relative script>; Args = @{ <switch> = $true } }
            $step = $fastSteps[$name]
            $stepArgs = @{}
            if ($step -is [System.Collections.IDictionary]) { $stepScript = Join-Path $root $step.Path; if ($step.Args) { $stepArgs = $step.Args } }
            else { $stepScript = "$root\packaging\$step" }
            $stepOut = & $stepScript @stepArgs *>&1 | Out-String
            $stepCode = $LASTEXITCODE
        }
        $seconds = $stepClock.Elapsed.TotalSeconds
        if ($stepCode -eq 0) {
            $childVerdict = Get-ChildVerdict $stepOut
            if ($childVerdict) { Write-Host (" OK ({0:N2} s)  {1}" -f $seconds, $childVerdict) }
            else { Write-Host (" OK ({0:N2} s)" -f $seconds) }
        } elseif ($stepCode -eq 2) {
            $fastUnverified.Add($name)
            Write-Host (" COULD NOT VERIFY ({0:N2} s): {1}" -f $seconds, ($stepOut.Trim() -split "`r?`n")[-1]) -ForegroundColor Yellow
        } else {
            $fastFailures.Add($name)
            Write-Host (" FAILED ({0:N2} s)" -f $seconds) -ForegroundColor Red
            Write-Host $stepOut
        }
        if ($seconds -gt 5) {
            Write-Host "  $name took more than 5 s: it belongs to the release tier (AGENTS.md, Testing)." -ForegroundColor Yellow
        }
    }
    $fastSummary = "ran {0} in {1:N2} s" -f $fastSteps.Count, $fastClock.Elapsed.TotalSeconds
    if ($fastFailures.Count) {
        Write-Host "fast-gate: FAIL ($($fastFailures.Count) step(s): $($fastFailures -join ', '); $fastSummary)" -ForegroundColor Red
        exit 1
    }
    if ($fastUnverified.Count) {
        Write-Host "fast-gate: COULD NOT VERIFY ($($fastUnverified -join ', '); $fastSummary)" -ForegroundColor Yellow
        exit 2
    }
    Write-Host "fast-gate: PASS ($fastSummary)" -ForegroundColor Green
    exit 0
}

# A commit implies the test gate: we never commit an untested build.
if ($Commit) { $Test = $true }
# The installer is part of a normal build. Two switches bend that: -SkipInstaller
# drops it, and -Install (or -Msi) demands it - with either of those, a missing
# WiX is a verdict of "could not verify" rather than a line of prose.
if ($Install) { $Msi = $true }
$buildInstaller  = -not $SkipInstaller
$installerNeeded = $Msi -and -not $SkipInstaller
if ($Msi -and $SkipInstaller) {
    Write-Host "-Msi and -SkipInstaller contradict each other: one demands the installer, the other drops it." -ForegroundColor Yellow
    Exit-Gate 2 '-Msi with -SkipInstaller'
}
if ($ChecksOnly) {
    $contradicting = @(
        if (-not $Test) { 'no -Test' }
        if ($Commit) { '-Commit' }
        if ($Install) { '-Install' }
    )
    if ($contradicting.Count) {
        Write-Host "-ChecksOnly judges the built executables inside the -Test gate, so it cannot run with $($contradicting -join ', ')." -ForegroundColor Yellow
        Exit-Gate 2 "-ChecksOnly with $($contradicting -join ', ')"
    }
}

# Version = current build date/time in yyMMddHHmm format unless a release pins it.
if (-not $Version) { $Version = Get-Date -Format "yyMMddHHmm" }
$version = $Version
# REL-05: ten digits are not yet a stamp - month 13 or day 32 must not reach a binary.
try {
    $stampDate = [datetime]::ParseExact($version, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture)
} catch {
    Write-Host "Cannot verify: version '$version' is not a real yyMMddHHmm date." -ForegroundColor Yellow
    Exit-Gate 2 'version stamp'
}

# The installer's version (PKG-01). Windows Installer compares only the first three fields
# of ProductVersion, so the old yy.MM.dd.HHmm mapping made two releases of one day the same
# version and the older MSI stayed installed beside the newer one. The minute of the month
# goes into field 3 instead: yy . M . ((d-1)*1440 + H*60 + m) - at most 99, 12 and 44 639,
# inside MSI's 255 / 255 / 65 535. The setup EXE carries the same version (Burn compares
# four fields and reads a missing fourth as 0). release.yml derives the identical triple,
# and release.ps1 asserts it is greater than the last published MSI's before it tags.
# Only this derived mapping changed; the stamp and the PE version below did not.
function Get-InstallerVersion([datetime]$when) {
    "{0}.{1}.{2}" -f ($when.Year % 100), $when.Month, (($when.Day - 1) * 1440 + $when.Hour * 60 + $when.Minute)
}
$installerVersion = Get-InstallerVersion $stampDate
# The PE VS_VERSIONINFO keeps yy.M.d.HHmm - the mapping release.yml, the GUI build and
# msix\build-msix.ps1 all use, and what About and the smoke test read back.
$vMaj = $stampDate.Year % 100; $vMin = $stampDate.Month; $vPat = $stampDate.Day
$vBld = $stampDate.Hour * 100 + $stampDate.Minute
$peVersion = "$vMaj.$vMin.$vPat.$vBld"
# Reading the installer's version back from the files wix produces (PACKAGE-VERSIONING P5 / W4) uses the
# one reader release.ps1 also uses. The file holds functions only: dot-sourcing it runs nothing.
. "$root\packaging\wix\installer-version.ps1"

Write-Host "Version: $version   (PE $peVersion, installer $installerVersion)"
Write-Host ""

$out = "$root\dist\bin"
New-FileDoDirectory -Path $out
# FileDO Commander is built into dist\bin with the others, its schemes\ folder beside it (FILEDO-0508).
$commanderDir = $out
$commanderExe = Join-Path $commanderDir 'filedo_commander.exe'

function Write-BuildSummary {
    Write-Host ""
    Write-Host "== Built =="
    Write-Host "  Executables : $out"
    $setupBuilt = "$root\dist\FileDO-$version-setup.exe"
    $msiBuilt   = "$root\dist\FileDO-$version-windows-x64.msi"
    if (Test-FileDoPath -Path $setupBuilt) {
        Write-Host "  INSTALLER   : $setupBuilt" -ForegroundColor Green
        Write-Host "  MSI inside  : $msiBuilt"
        if (-not $Install) { Write-Host "  Run it with a double-click, or: .\build.ps1 -Install" }
    } elseif ($SkipInstaller) {
        Write-Host "  Installer   : not built (-SkipInstaller)." -ForegroundColor Yellow
    } else {
        Write-Host "  Installer   : NOT built - see the Installer section above." -ForegroundColor Yellow
    }
}

# RELEASE-LEDGER 0.5 (RELEASE_AND_DISTRIBUTION section 10): the last step of a successful build records it in
# dev\releases\builds.json through packaging\release-ledger.ps1. release.ps1 sets FILEDO_BUILD_KIND=release around
# its gate build; every other build is a test build - nothing a local build makes is published, the release workflow
# builds what ships. The installer is the artifact when one was built, else the GUI. The ledger never fails a build:
# a non-zero exit is one yellow line, and the exit code this script is carrying is left as it was.
function Write-BuildLedger {
    $kind = if ($env:FILEDO_BUILD_KIND -ceq 'release') { 'release' } else { 'test' }
    $artifact = "dist/FileDO-$version-setup.exe"
    if (-not (Test-FileDoPath -Path (Join-Path $root $artifact))) { $artifact = 'dist/bin/filedo_win.exe' }
    $savedExit = if (Test-Path variable:global:LASTEXITCODE) { $global:LASTEXITCODE } else { 0 }
    try {
        $ledgerOut = @(& pwsh -NoProfile -File "$root\packaging\release-ledger.ps1" build -Package filedo -Kind $kind -Version $version -Artifact $artifact 2>&1)
        if ($LASTEXITCODE -eq 0) { Write-Host "  release ledger: $kind build $version recorded (dev\releases)" }
        else { Write-Host "  release ledger: not recorded (exit $LASTEXITCODE): $($ledgerOut | Select-Object -Last 1)" -ForegroundColor Yellow }
    } catch {
        Write-Host "  release ledger: not recorded ($($_.Exception.Message))" -ForegroundColor Yellow
    } finally {
        $global:LASTEXITCODE = $savedExit
    }
}
# REL-16: a native command whose failure means "stop" goes through here, so no exit
# code is left unread. The calls that judge their own exit code - the gate's go test
# and go vet runs, wix extension list, git symbolic-ref - read it right after the call.
function Invoke-Checked([string]$Label, [scriptblock]$Block, [int]$FailCode = 1) {
    $nativeOut = & $Block
    if ($LASTEXITCODE -ne 0) {
        Write-Host "$Label failed (exit $LASTEXITCODE)." -ForegroundColor Red
        if ($nativeOut) { Write-Host ($nativeOut | Out-String) }
        Exit-Gate $FailCode $Label
    }
    # No output is no output: emitting $null would make @(...) a one-element array.
    if ($null -ne $nativeOut) { $nativeOut }
}

function Write-GateVerdict([int]$code, [string[]]$failures, [string[]]$unverified, [int]$ran, [int]$skipped) {
    if ($code -eq 0) {
        Write-Host "build-gate ${version}: PASS (ran $ran, skipped $skipped)" -ForegroundColor Green
    } elseif ($code -eq 1) {
        Write-Host "build-gate ${version}: FAIL ($($failures.Count) step(s): $($failures -join ', '))" -ForegroundColor Red
    } else {
        Write-Host "build-gate ${version}: COULD NOT VERIFY ($($unverified -join '; '))" -ForegroundColor Yellow
    }
}

# CHECK-VERDICT 0.13 rules 12 and 13 (SP-0171 W5). `go test` exits 0 over a package whose every test skipped and
# over one that discovered no test, so its exit code alone says nothing about what ran. Every gated go test run
# goes through here: it runs `go test -json`, counts the tests from the event stream itself and ends in a test
# verdict line
#     go test ./fdsec/: PASS (run=N skipped=M)
# `run` is the tests that executed to a pass or a fail, `skipped` the tests that skipped; a subtest is a test and
# is counted once. A FAIL or COULD NOT VERIFY line carries the same two tokens (the deciding tests are above it).
#   Code 0  go test passed and at least one test ran
#   Code 1  go test failed
#   Code 2  could not verify: no test executed, or a package passed without running a test (rule 12: undetermined,
#           never the empty-set pass), or $UnverifiedMarker (the caller's declared input) appeared on a failing run
# A skip stays code 0 and is named above the verdict line, one per line (rule 13); the one declared input of this
# gate, the repository root of the cmd\filedo surfaces test, is a failure that carries the marker, not a skip.
# Returns the result object; Write-GoTestReport prints it, Record-GateStep takes Code and Detail.
#
# The packages of one step run at the same time and cmd\filedo runs in parts (FILEDO-1376): Start-GateGoPackages and
# Start-GateGoParts run the tests first and keep the event stream under the arguments of the call that judges it.
# A call without a kept stream runs go test itself, so the order of the calls decides nothing but the time.
$script:goTestStreams = @{}

# Runs several packages in one go test, which works on them in parallel, and keeps each package's events.
function Start-GateGoPackages([string[]]$Packages) {
    $kept = @{}
    foreach ($p in $Packages) { $kept["filedo/$($p.Trim('.', '/'))"] = @{ Lines = [System.Collections.Generic.List[string]]::new(); Code = 1; Expected = @() } }
    $common = [System.Collections.Generic.List[string]]::new()
    & go test -json -count=1 @Packages 2>&1 | ForEach-Object {
        $raw = [string]$_
        $entry = $null
        if ($raw -match '"(?:Package|ImportPath)":"([^" ]+)') { $entry = $kept[($Matches[1] -replace '(_test|\.test)$', '')] }
        if ($null -eq $entry) { $common.Add($raw); return }
        $entry.Lines.Add($raw)
        # The event that ends a package names no test; a package that never ends keeps its code 1.
        if ($raw -match '"Action":"(?:pass|skip)"' -and $raw -notmatch '"Test":') { $entry.Code = 0 }
    }
    foreach ($p in $Packages) {
        $entry = $kept["filedo/$($p.Trim('.', '/'))"]
        if ($entry.Code -ne 0) { $entry.Lines.AddRange($common) }
        $script:goTestStreams["$p -count=1"] = $entry
    }
}

# Runs one package's tests in several processes at the same time and keeps their events as one stream. Expected
# names every test the package has, so that a test no part ran is seen.
function Start-GateGoParts([string]$Package, [string[]]$GoArgs, [int]$Parts) {
    $entry = @{ Lines = [System.Collections.Generic.List[string]]::new(); Code = 1; Expected = @() }
    $script:goTestStreams[$GoArgs -join ' '] = $entry
    $work = Join-Path ([IO.Path]::GetTempPath()) "filedo-gate-parts-$PID"
    New-FileDoDirectory -Path $work
    $dir = Join-Path $root $Package.Trim('.', '/').Replace('/', '\')
    $exe = Join-Path $work 'part.test.exe'
    $oldStatistics = $env:FILEDO_CALL_STATISTICS
    try {
        & go test -c -vet=off -o $exe $Package 2>&1 | ForEach-Object { $entry.Lines.Add([string]$_) }
        if ($LASTEXITCODE -ne 0) { return }
        $env:FILEDO_CALL_STATISTICS = '0'      # test runs are no calls of the person at this PC
        Push-Location $dir
        try { $names = @(& $exe '-test.list' '.*' 2>&1 | ForEach-Object { ([string]$_).Trim() } | Where-Object { $_ -match '^(Test|Example|Fuzz)' }) }
        finally { Pop-Location }
        $entry.Expected = $names
        if ($names.Count -eq 0) { $entry.Code = 0; return }
        $running = @(foreach ($i in 0..([Math]::Min($Parts, $names.Count) - 1)) {
            $mine = @(for ($n = $i; $n -lt $names.Count; $n += $Parts) { $names[$n] })
            $process = Start-Process go -PassThru -NoNewWindow -WorkingDirectory $dir -RedirectStandardOutput "$work\$i.out" -RedirectStandardError "$work\$i.err" -ArgumentList @(
                'tool', 'test2json', '-t', '-p', "filedo/$($Package.Trim('.', '/'))", "`"$exe`"", '-test.v=test2json', '-test.paniconexit0', '-test.timeout=10m0s', '-test.count=1', "-test.run=^($($mine -join '|'))$")
            $null = $process.Handle            # without it ExitCode is empty after the process has ended
            $process
        })
        foreach ($process in $running) { $process.WaitForExit() }
        $entry.Code = 0
        foreach ($process in $running) { if ($process.ExitCode -ne 0) { $entry.Code = 1 } }
        foreach ($i in 0..($running.Count - 1)) {
            foreach ($file in "$work\$i.out", "$work\$i.err") { $entry.Lines.AddRange([IO.File]::ReadAllLines($file)) }
        }
    } finally {
        if ($null -eq $oldStatistics) { Remove-Item Env:FILEDO_CALL_STATISTICS -ErrorAction SilentlyContinue } else { $env:FILEDO_CALL_STATISTICS = $oldStatistics }
        Remove-FileDoItem -Path $work -Permanent -IgnoreErrors
    }
}

function Invoke-GateGoTest([string]$Subject, [string[]]$GoArgs, [string]$UnverifiedMarker = '') {
    $stream = $script:goTestStreams[$GoArgs -join ' ']
    $script:goTestStreams.Remove($GoArgs -join ' ')      # judged once: a second call runs the tests again
    $done = [System.Collections.Generic.HashSet[string]]::new()
    $run = 0; $skipped = 0; $sawMarker = $false
    $skipLines = [System.Collections.Generic.List[string]]::new()
    $failedText = [System.Collections.Generic.List[string]]::new()
    $loose = [System.Text.StringBuilder]::new()     # output that belongs to no test, and lines that are no event
    $perTest = @{}                                  # "package|test" -> its output, until the test has a result
    $resultsIn = @{}                                # package -> tests that reached a result
    $emptyPackages = [System.Collections.Generic.List[string]]::new()
    & { if ($stream) { $stream.Lines } else { & go test -json @GoArgs 2>&1 } } | ForEach-Object {
        $raw = [string]$_
        $ev = $null
        if ($raw.StartsWith('{')) { try { $ev = $raw | ConvertFrom-Json } catch { $ev = $null } }
        if ($null -eq $ev -or $null -eq $ev.PSObject.Properties['Action']) {
            [void]$loose.AppendLine($raw)
            if ($UnverifiedMarker -and $raw.Contains($UnverifiedMarker)) { $sawMarker = $true }
            return
        }
        $action = [string]$ev.Action
        $pkg = if ($ev.PSObject.Properties['Package']) { [string]$ev.Package } elseif ($ev.PSObject.Properties['ImportPath']) { [string]$ev.ImportPath } else { '' }
        $test = if ($ev.PSObject.Properties['Test']) { [string]$ev.Test } else { '' }
        $out = if ($ev.PSObject.Properties['Output']) { [string]$ev.Output } else { '' }
        if ($UnverifiedMarker -and $out.Contains($UnverifiedMarker)) { $sawMarker = $true }
        $key = "$pkg|$test"
        if ($action -eq 'output' -or $action -eq 'build-output') {
            if ($test) {
                if (-not $perTest.ContainsKey($key)) { $perTest[$key] = [System.Text.StringBuilder]::new() }
                [void]$perTest[$key].Append($out)
            } else {
                [void]$loose.Append($out)
            }
        } elseif ($test -and ($action -eq 'pass' -or $action -eq 'fail' -or $action -eq 'skip')) {
            $buffer = if ($perTest.ContainsKey($key)) { $perTest[$key].ToString() } else { '' }
            $perTest.Remove($key)
            $resultsIn[$pkg] = 1 + [int]$resultsIn[$pkg]
            [void]$done.Add($test)
            if ($action -eq 'pass') {
                $run++
            } elseif ($action -eq 'fail') {
                $run++
                $failedText.Add("--- FAIL: $test ($pkg)`n$($buffer.TrimEnd())")
            } else {
                $skipped++
                # The reason is the last "file_test.go:NN: text" line the test printed before it skipped.
                $why = [regex]::Matches($buffer, '(?m)^\s*(\S+_test\.go:\d+):\s*(.+?)\s*$') | Select-Object -Last 1
                $skipLines.Add($(if ($why) { "  skipped: $test ($($why.Groups[1].Value): $($why.Groups[2].Value.Substring(0, [Math]::Min(100, $why.Groups[2].Value.Length))))" } else { "  skipped: $test" }))
            }
        } elseif (-not $test -and $action -eq 'pass') {
            # A package-level pass with no test result in it: the package has test files and discovered no test.
            if (-not $resultsIn.ContainsKey($pkg)) { $emptyPackages.Add($pkg) }
        }
    }
    $nativeCode = if ($stream) { $stream.Code } else { $LASTEXITCODE }

    $problems = [System.Collections.Generic.List[string]]::new()
    if ($nativeCode -eq 0) {
        if ($run -eq 0) { $problems.Add($(if ($skipped) { "every test skipped ($skipped), none ran" } else { 'no test was discovered, none ran' })) }
        else { foreach ($p in $emptyPackages) { $problems.Add("package $p passed without running a test") } }
        $unrun = @(if ($stream) { $stream.Expected | Where-Object { -not $done.Contains($_) } })
        if ($unrun.Count) { $problems.Add("no result from $($unrun.Count) test(s): $(($unrun | Select-Object -First 10) -join ', ')") }
    }
    $code = if ($nativeCode -ne 0) { if ($sawMarker) { 2 } else { 1 } } elseif ($problems.Count) { 2 } else { 0 }

    $detail = ''
    if ($code -ne 0 -and $nativeCode -eq 0) {
        # go test passed; what is wrong is what it did not run, and the reasons say all of it.
        $detail = ($problems | ForEach-Object { "${Subject}: $_" }) -join "`n"
    } elseif ($code -ne 0) {
        $parts = [System.Collections.Generic.List[string]]::new()
        foreach ($t in $failedText) { $parts.Add($t) }
        # A test that never reached a result (a panic, a timeout) still has its output.
        foreach ($k in $perTest.Keys) { $parts.Add("--- no result: $($k.Replace('|', ' '))`n$($perTest[$k].ToString().TrimEnd())") }
        if ($loose.Length) { $parts.Add($loose.ToString().TrimEnd()) }
        $detail = ($parts | Where-Object { $_ }) -join "`n"
    }
    $word = if ($code -eq 0) { 'PASS' } elseif ($code -eq 1) { 'FAIL' } else { 'COULD NOT VERIFY' }
    [pscustomobject]@{
        Subject = $Subject; Code = $code; Run = $run; Skipped = $skipped; Detail = $detail
        SkipLines = $skipLines.ToArray(); Line = "${Subject}: $word (run=$run skipped=$skipped)"
    }
}

# The skipped tests, one per line, then the test verdict line (rule 13: the names come before the line).
function Write-GoTestReport($result) {
    foreach ($l in $result.SkipLines) { Write-Host $l -ForegroundColor DarkYellow }
    $color = if ($result.Code -eq 0) { 'Green' } elseif ($result.Code -eq 1) { 'Red' } else { 'Yellow' }
    Write-Host $result.Line -ForegroundColor $color
}

# The code of several results: a defect outranks "could not verify", which outranks a pass (rule 14's precedence).
function Get-WorstGateCode([int[]]$codes) {
    if (@($codes | Where-Object { $_ -ne 0 -and $_ -ne 2 }).Count) { return 1 }
    if (@($codes | Where-Object { $_ -eq 2 }).Count) { return 2 }
    return 0
}

# Environment before work, not after: a missing toolchain means this run can
# prove nothing, which is exit 2 ("could not verify") and not exit 1 ("found a
# defect"). Checking it here rather than inside the gate is the point - by the
# time the gate runs, a missing Go would already have surfaced as build errors.
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Host "Cannot verify: 'go' is not on PATH - nothing was built or checked." -ForegroundColor Yellow
    Exit-Gate 2 'no go on PATH'
}

# REL-04: the release ships windows/amd64, so that is what is built and tested here. A host
# that cannot run an amd64 executable could only test some other build - which proves nothing
# about the one that ships, so it is "could not verify", never a quiet fall-back to 386.
$osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
$runsAmd64 = ($osArch -eq 'X64') -or ($osArch -eq 'Arm64' -and [Environment]::OSVersion.Version.Build -ge 22000)
if (-not $runsAmd64) {
    Write-Host "Cannot verify: this $osArch Windows cannot run the amd64 executables the release ships." -ForegroundColor Yellow
    Exit-Gate 2 "no amd64 on $osArch"
}

# CI-03: one toolchain for every channel. go.mod's `toolchain` line is the pin (the `go` line
# stays the language floor); release.yml installs the same version and the gate checks that
# it does. A different local Go would compile a different binary from the one the tag ships.
# GOTOOLCHAIN=auto only ever switches UP to the pin, so a newer installed Go (go1.27 on PATH
# against a go1.26 pin) would silently build with itself. Every go command of this process
# therefore runs under GOTOOLCHAIN=<pin>: go starts that exact toolchain from the module cache
# (fetching it once), whatever Go is installed, and the check below proves it did. The finally
# at the end of the script restores the caller's value.
$goModText = Get-Content "$root\go.mod" -Raw
if ($goModText -notmatch '(?m)^toolchain\s+(go\d+\.\d+(?:\.\d+)?)\s*$') {
    Write-Host "go.mod has no 'toolchain goX.Y.Z' line - the release toolchain is not pinned." -ForegroundColor Red
    Exit-Gate 1 'toolchain-pin'
}
$pinnedToolchain = $Matches[1]
$env:GOTOOLCHAIN = $pinnedToolchain
$localToolchain = (& go env GOVERSION | Out-String).Trim()
if ($LASTEXITCODE -ne 0) {
    Write-Host "Cannot verify: go could not start the pinned $pinnedToolchain ('go env GOVERSION' exit $LASTEXITCODE)." -ForegroundColor Yellow
    Write-Host "  go fetches it into the module cache on first use - check the network and GOPROXY, or install $pinnedToolchain." -ForegroundColor Yellow
    Exit-Gate 2 'go env GOVERSION failed'
}
if ($localToolchain -ne $pinnedToolchain) {
    Write-Host "Cannot verify: GOTOOLCHAIN=$pinnedToolchain still runs $localToolchain, the release builds with $pinnedToolchain (go.mod toolchain)." -ForegroundColor Yellow
    Write-Host "  Install $pinnedToolchain, or move the pin (go.mod 'toolchain' and release.yml 'go-version') to the new version together." -ForegroundColor Yellow
    Exit-Gate 2 "local $localToolchain is not the pinned $pinnedToolchain"
}

# goversioninfo writes the PE version and links app.manifest (long paths, UTF-8 code page).
# Pinned to the version release.yml and msix\build-msix.ps1 install.
$goversioninfoPin = 'v1.4.1'
$gvi = Get-Command goversioninfo -ErrorAction SilentlyContinue
$gviVersion = $null
if ($gvi) {
    foreach ($line in ((& go version -m $gvi.Source | Out-String) -split "`r?`n")) {
        if ($line -match '^\s*mod\s+github\.com/josephspurrier/goversioninfo\s+(\S+)') { $gviVersion = $Matches[1]; break }
    }
}
if ($gviVersion -ne $goversioninfoPin) {
    $found = if ($gvi) { "goversioninfo $gviVersion at $($gvi.Source)" } else { "no goversioninfo on PATH" }
    Write-Host "Cannot verify: $found; the release embeds its resources with goversioninfo $goversioninfoPin." -ForegroundColor Yellow
    Write-Host "  go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@$goversioninfoPin" -ForegroundColor Yellow
    Exit-Gate 2 "no goversioninfo $goversioninfoPin"
}

# From here on every go command in this process - builds, go test, go vet - targets what
# ships (GOTOOLCHAIN is already the pin, set above). The finally at the end of the script
# restores the caller's values.
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'

# goversioninfo -64 into resource.syso, which `go build` links from the package directory:
# the PE version fields and app.manifest, exactly the release.yml invocation. The file is
# removed again right after each use - a stale amd64 .syso would break any later 386 build.
function New-VersionResource([string]$dir) {
    Push-Location $dir
    try {
        $gviOut = & goversioninfo -64 -ver-major $vMaj -ver-minor $vMin -ver-patch $vPat -ver-build $vBld `
            -product-ver-major $vMaj -product-ver-minor $vMin -product-ver-patch $vPat -product-ver-build $vBld `
            -file-version $peVersion -product-version $peVersion -o resource.syso versioninfo.json 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { throw "goversioninfo exit $LASTEXITCODE in ${dir}: $gviOut" }
    } finally {
        Pop-Location
    }
}
function Remove-VersionResource([string]$dir) {
    Remove-FileDoItem -Path (Join-Path $dir 'resource.syso') -Permanent -IgnoreErrors
}

$builds = @(
    @{ Name = "filedo";       Dir = "$root\cmd\filedo";       Out = "$out\filedo.exe"; Strip = '-s -w ' },
    @{ Name = "filedo_fill";  Dir = "$root\cmd\filedo-fill";  Out = "$out\filedo_fill.exe" },
    @{ Name = "filedo_check"; Dir = "$root\cmd\filedo-check"; Out = "$out\filedo_check.exe" },
    @{ Name = "filedo_test";  Dir = "$root\cmd\filedo-test";  Out = "$out\filedo_test.exe" }
)

# -ChecksOnly (FILEDO-0375): nothing is built; the gate judges dist\bin as it is.
if ($ChecksOnly) {
    Write-Host "Building... SKIPPED (-ChecksOnly: the gate judges the executables already in $out)"
} else {
    $failed = @()

    # ---- Go variants -----------------------------------------------------------
    foreach ($b in $builds) {
        $name = $b.Name
        Write-Host "Building $name..." -NoNewline

        Push-Location $b.Dir
        try {
            # The release.yml build line, flag for flag: the version resource, -trimpath, the
            # stamp. -s -w for the engine only (FILEDO-1643, size); the variants keep their symbols -
            # stripped Go binaries draw more antivirus false positives.
            New-VersionResource $b.Dir
            $goOut = go build -trimpath -ldflags "$($b['Strip'])-X main.version=$version" -o $b.Out . 2>&1 | Out-String
            if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE`n$goOut" }
            Write-Host " OK"
        } catch {
            Write-Host " FAILED: $_"
            $failed += $name
        } finally {
            Remove-VersionResource $b.Dir
            Pop-Location
        }
    }

    # MSBuild missing is a prerequisite, not a defect (REL-06): the GUI could not be built, so
    # nothing about it was proven - exit 2 after the Go results, unless -SkipGui asked for that.
    $guiUnverified = $null

    # ---- Windows GUI variant (filedo_win.exe) ----------------------------------
    # Built every run as a self-contained single-file .NET 10 win-x64 publish.
    # FILEDO-1416: no bundle compression (as Commander, FILEDO-1413). A compressed bundle unpacks
    # every assembly into private memory (+63 MB private, +107 MB working set at start).
    if ($SkipGui) {
        Write-Host "Building filedo_win (GUI)... SKIPPED (-SkipGui)"
    } else {
        Write-Host "Building filedo_win (GUI)..." -NoNewline
        $dotnet = Get-Command dotnet -ErrorAction SilentlyContinue
        if ($dotnet) {
            $guiVersion = $peVersion
            $guiPubDir = Join-Path $env:TEMP ("filedo_wpf_pub_" + [guid]::NewGuid().ToString("N").Substring(0, 8))
            New-FileDoDirectory -Path $guiPubDir
            try {
                $pubOut = & $dotnet.Source publish "$root\filedo_wpf\FileDOWpf.vbproj" `
                    -c Release -r win-x64 --self-contained true `
                    --configfile "$root\filedo_wpf\nuget.config" `
                    -p:PublishSingleFile=true `
                    -p:EnableCompressionInSingleFile=false `
                    -p:IncludeNativeLibrariesForSelfExtract=true `
                    "-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr" `
                    -p:DebugType=None -p:DebugSymbols=false `
                    "-p:BuildStamp=$version" "-p:AssemblyVersion=$guiVersion" `
                    -o $guiPubDir 2>&1
                if ($LASTEXITCODE -ne 0) {
                    Write-Host " FAILED: dotnet publish exit code $LASTEXITCODE"
                    $pubOut | ForEach-Object { Write-Host "  $_" }
                    $failed += "filedo_win"
                } else {
                    Copy-FileDoItem -Source (Join-Path $guiPubDir "filedo_win.exe") -Destination "$out\filedo_win.exe" -Replace -Permanent
                    Remove-FileDoItem -Path "$out\filedo_win.exe.config" -Permanent -IgnoreErrors
                    Remove-FileDoItem -Path "$out\filedo_win.pdb" -Permanent -IgnoreErrors
                    Write-Host " OK"
                }
            } finally {
                Remove-FileDoItem -Path $guiPubDir -Permanent -IgnoreErrors
            }
        } else {
            Write-Host " NOT BUILT: .NET SDK (dotnet) not found (install .NET 10 SDK, or pass -SkipGui)" -ForegroundColor Yellow
            $guiUnverified = "dotnet SDK not found - filedo_win.exe was not built"
        }
    }

    # ---- FileDO Commander (filedo_commander.exe, FILEDO-0399) -------------------
    # Built like filedo_win.exe into dist\bin, where the stage, ZIP, installer and deploy copy take
    # it from (FILEDO-0508). -SkipGui skips it with the GUI.
    if ($SkipGui) {
        Write-Host "Building filedo_commander... SKIPPED (-SkipGui)"
    } elseif (-not $dotnet) {
        Write-Host "Building filedo_commander... NOT BUILT: .NET SDK (dotnet) not found" -ForegroundColor Yellow
    } else {
        Write-Host "Building filedo_commander..." -NoNewline
        Remove-FileDoItem -Path $commanderExe -Permanent -IgnoreErrors
        $cmdPubDir = Join-Path $env:TEMP ("filedo_commander_pub_" + [guid]::NewGuid().ToString("N").Substring(0, 8))
        New-FileDoDirectory -Path $cmdPubDir
        # FILEDO-0570: the Google Drive sign-in client (Desktop app) of the Drive channel, as FMS_Win passes its
        # own: FILEDO_COMMANDER_DRIVE_CLIENT_ID + _SECRET from the shell, else the client JSON outside git. MSBuild
        # reads the two CommanderDriveClient* environment variables as properties, set for this publish only and
        # never printed. Without a pair the Commander is built with the Drive channel hidden.
        $cmdDriveId = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_ID; $cmdDriveSecret = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_SECRET
        if (-not $cmdDriveId -or -not $cmdDriveSecret) {
            $cmdDriveId = ''; $cmdDriveSecret = ''
            $cmdDriveJson = Join-Path $env:USERPROFILE '.sza\secrets\filedo-commander-drive-client.json'
            if (Test-FileDoPath -Path $cmdDriveJson) {
                try {
                    $cmdDriveInstalled = (Get-Content -LiteralPath $cmdDriveJson -Raw -Encoding utf8 | ConvertFrom-Json).installed
                    if ($cmdDriveInstalled) { $cmdDriveId = [string]$cmdDriveInstalled.client_id; $cmdDriveSecret = [string]$cmdDriveInstalled.client_secret }
                } catch { $cmdDriveId = ''; $cmdDriveSecret = '' }
            }
        }
        $cmdDriveWord = if ($cmdDriveId -and $cmdDriveSecret) { 'Drive client: set' } else { 'Drive client: none, Drive channel hidden' }
        $priorCmdDriveId = $env:CommanderDriveClientId; $priorCmdDriveSecret = $env:CommanderDriveClientSecret
        if ($cmdDriveId -and $cmdDriveSecret) { $env:CommanderDriveClientId = $cmdDriveId; $env:CommanderDriveClientSecret = $cmdDriveSecret }
        else { Remove-Item Env:CommanderDriveClientId, Env:CommanderDriveClientSecret -ErrorAction SilentlyContinue }
        try {
            # FILEDO-1413: no bundle compression. A compressed bundle unpacks every assembly into private
            # memory (+67 MB at start); uncompressed ones are mapped from the exe.
            # FILEDO-1987: PublishReadyToRun cuts Commander start time and first-5s UI stalls.
            $cmdPubOut = & $dotnet.Source publish "$root\filedo_commander\FileDOCommander.vbproj" `
                -c Release -r win-x64 --self-contained true `
                --configfile "$root\filedo_commander\nuget.config" `
                -p:PublishSingleFile=true `
                -p:EnableCompressionInSingleFile=false `
                -p:IncludeNativeLibrariesForSelfExtract=true `
                -p:PublishReadyToRun=true `
                "-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr" `
                -p:DebugType=None -p:DebugSymbols=false `
                "-p:BuildStamp=$version" "-p:AssemblyVersion=$peVersion" `
                -o $cmdPubDir 2>&1
            if ($LASTEXITCODE -ne 0) {
                Write-Host " FAILED: dotnet publish exit code $LASTEXITCODE"
                $cmdPubOut | ForEach-Object { Write-Host "  $_" }
                $failed += "filedo_commander"
            } else {
                New-FileDoDirectory -Path $commanderDir
                Copy-FileDoItem -Source (Join-Path $cmdPubDir 'filedo_commander.exe') -Destination $commanderExe -Replace -Permanent
                # FILEDO-0403: the built-in colour schemes are readable JSON files beside the exe.
                $cmdSchemes = Join-Path $commanderDir 'schemes'
                Remove-FileDoItem -Path $cmdSchemes -Permanent -IgnoreErrors
                Copy-FileDoItem -Source (Join-Path $cmdPubDir 'schemes') -Destination $cmdSchemes -Replace -Permanent
                # FILEDO-1534: starter out-of-process column add-on manifests beside the exe.
                $cmdAddons = Join-Path $commanderDir 'addons'
                Remove-FileDoItem -Path $cmdAddons -Permanent -IgnoreErrors
                Copy-FileDoItem -Source (Join-Path $cmdPubDir 'addons') -Destination $cmdAddons -Replace -Permanent
                # FILEDO-1432: the exchange kit's share worker and its .sha256, beside the exe (WORKER-LAUNCH).
                $cmdWorker = Join-Path $commanderDir 'fms-share-worker'
                Remove-FileDoItem -Path $cmdWorker -Permanent -IgnoreErrors
                Copy-FileDoItem -Source (Join-Path $cmdPubDir 'fms-share-worker') -Destination $cmdWorker -Replace -Permanent
                Write-Host " OK ($cmdDriveWord)"
            }
        } finally {
            Remove-FileDoItem -Path $cmdPubDir -Permanent -IgnoreErrors
            # the shell gets back exactly what it had (usually nothing)
            $env:CommanderDriveClientId = $priorCmdDriveId; $env:CommanderDriveClientSecret = $priorCmdDriveSecret
            $cmdDriveId = $null; $cmdDriveSecret = $null; $priorCmdDriveId = $null; $priorCmdDriveSecret = $null
        }
    }

    # ---- FileDOShell.dll (5-locale MUI resource DLL & Explorer command, FILEDO-0868) ---
    # Built into dist\bin so the MSI stages it beside filedo.exe for classic MUI indirect
    # strings. Missing MSVC x64 tools is exit 2 when -Msi/-Install demands the installer,
    # otherwise a skipped warning so Go-only checkouts still build.
    $shellUnverified = $null
    $vswherePath = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
    $hasMsvcX64 = $false
    if (Test-FileDoPath -Path $vswherePath) {
        $hasMsvcX64 = [bool](& $vswherePath -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | Select-Object -First 1)
    }
    if (-not $hasMsvcX64) {
        Write-Host "Building FileDOShell.dll... NOT BUILT: MSVC x64 tools not found" -ForegroundColor Yellow
        if ($installerNeeded) { $shellUnverified = "MSVC x64 tools not found - FileDOShell.dll was not built" }
    } else {
        Write-Host "Building FileDOShell.dll..." -NoNewline
        $shellOutDir = Join-Path $env:TEMP ("filedo_shellext_" + [guid]::NewGuid().ToString("N").Substring(0, 8))
        try {
            & "$root\shellext\build-shellext.ps1" -OutDir $shellOutDir -FileVersion $peVersion | Out-Null
            Copy-FileDoItem -Source (Join-Path $shellOutDir 'FileDOShell.dll') -Destination "$out\FileDOShell.dll" -Replace -Permanent
            Write-Host " OK"
        } catch {
            Write-Host " FAILED: $_"
            $failed += "FileDOShell.dll"
        } finally {
            Remove-FileDoItem -Path $shellOutDir -Permanent -IgnoreErrors
        }
    }

    # ---- filedo_thin.exe (native C++17 Win32 console thin client, FILEDO-1982 / FILEDO-2014) ---
    # Opt-in fast front executable staged beside filedo.exe in dist\bin (and copied to -DeployTo
    # alongside the other built exes). Missing MSVC x64 tools skips with a warning so Go-only
    # checkouts still build; when MSVC is present, a build error fails the build.
    if (-not $hasMsvcX64) {
        Write-Host "Building filedo_thin.exe... NOT BUILT: MSVC x64 tools not found" -ForegroundColor Yellow
    } else {
        Write-Host "Building filedo_thin.exe..." -NoNewline
        $thinOutDir = Join-Path $env:TEMP ("filedo_thin_" + [guid]::NewGuid().ToString("N").Substring(0, 8))
        try {
            & "$root\thinclient\build-thinclient.ps1" -OutDir $thinOutDir -FileVersion $peVersion -FileDoVersion $version | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "build-thinclient.ps1 exited $LASTEXITCODE" }
            Copy-FileDoItem -Source (Join-Path $thinOutDir 'filedo_thin.exe') -Destination "$out\filedo_thin.exe" -Replace -Permanent
            Write-Host " OK"
        } catch {
            Write-Host " FAILED: $_"
            $failed += "filedo_thin.exe"
        } finally {
            Remove-FileDoItem -Path $thinOutDir -Permanent -IgnoreErrors
        }
    }

    Write-Host ""
    if ($failed.Count -ne 0) {
        # A build error outranks a missing tool: exit 1 even when MSBuild was absent too.
        Write-Host "Failed: $($failed -join ', ')"
        Exit-Gate 1 "build: $($failed -join ', ')"
    }
    if ($guiUnverified) {
        Write-Host "Cannot verify: $guiUnverified." -ForegroundColor Yellow
        Exit-Gate 2 $guiUnverified
    }
    if ($shellUnverified) {
        Write-Host "Cannot verify: $shellUnverified." -ForegroundColor Yellow
        Exit-Gate 2 $shellUnverified
    }
    Write-Host "All builds successful."
}

# FILEDO-2014: verify filedo_thin.exe carries the expected PE version, targets x64 PE32+,
# imports only system DLLs (kernel32.dll, advapi32.dll, api-ms-win-*) with no delay imports,
# and sets LOAD_LIBRARY_SEARCH_SYSTEM32 (0x800) in IMAGE_LOAD_CONFIG_DIRECTORY64.DependentLoadFlags.
function Test-ThinClientPe([string]$Path, [string]$ExpectedPeVersion) {
    $problems = [System.Collections.Generic.List[string]]::new()
    $actualVer = Get-FileDoFileVersion -Path $Path
    if ($actualVer -ne $ExpectedPeVersion) {
        $problems.Add("filedo_thin.exe PE version is '$actualVer', want '$ExpectedPeVersion'")
    }
    $bytes = [IO.File]::ReadAllBytes($Path)
    $ms = [IO.MemoryStream]::new($bytes)
    $pe = $null
    try {
        $pe = [System.Reflection.PortableExecutable.PEReader]::new($ms)
        $hdr = $pe.PEHeaders
        if ($null -eq $hdr -or $null -eq $hdr.PEHeader) {
            $problems.Add('filedo_thin.exe has no PE header')
            return $problems.ToArray()
        }
        if ($hdr.CoffHeader.Machine -ne [System.Reflection.PortableExecutable.Machine]::Amd64 -or
            $hdr.PEHeader.Magic -ne [System.Reflection.PortableExecutable.PEMagic]::PE32Plus) {
            $problems.Add("filedo_thin.exe is not x64 PE32+ ($($hdr.CoffHeader.Machine)/$($hdr.PEHeader.Magic))")
        }
        $impDir = $hdr.PEHeader.ImportTableDirectory
        $impOff = 0
        if ($impDir.Size -le 0 -or -not $hdr.TryGetDirectoryOffset($impDir, [ref]$impOff)) {
            $problems.Add('filedo_thin.exe has no readable import directory')
        } else {
            $deps = [System.Collections.Generic.List[string]]::new()
            for ($p = $impOff; $p + 20 -le $bytes.Length; $p += 20) {
                $origFirstThunk = [BitConverter]::ToInt32($bytes, $p)
                $nameRva = [BitConverter]::ToInt32($bytes, $p + 12)
                $firstThunk = [BitConverter]::ToInt32($bytes, $p + 16)
                if ($origFirstThunk -eq 0 -and $nameRva -eq 0 -and $firstThunk -eq 0) { break }
                if ($nameRva -le 0) { continue }
                $secIdx = $hdr.GetContainingSectionIndex($nameRva)
                if ($secIdx -lt 0) {
                    $problems.Add("filedo_thin.exe import name RVA 0x$($nameRva.ToString('X')) is outside sections")
                    continue
                }
                $sec = $hdr.SectionHeaders[$secIdx]
                $strOff = $sec.PointerToRawData + ($nameRva - $sec.VirtualAddress)
                if ($strOff -lt 0 -or $strOff -ge $bytes.Length) {
                    $problems.Add("filedo_thin.exe import name offset $strOff is out of range")
                    continue
                }
                $end = $strOff
                while ($end -lt $bytes.Length -and $bytes[$end] -ne 0) { $end++ }
                $deps.Add([Text.Encoding]::ASCII.GetString($bytes, $strOff, $end - $strOff).ToLowerInvariant())
            }
            if ($deps.Count -eq 0) {
                $problems.Add('filedo_thin.exe import table is empty')
            } else {
                $allowed = @('kernel32.dll', 'advapi32.dll')
                $extra = @($deps | Where-Object { $allowed -notcontains $_ -and $_ -notlike 'api-ms-win-*' })
                if ($extra.Count -gt 0) {
                    $problems.Add("filedo_thin.exe imports disallowed DLL(s): $($extra -join ', ')")
                }
            }
        }
        $delayDir = $hdr.PEHeader.DelayImportTableDirectory
        if ($delayDir.Size -gt 0) {
            $problems.Add('filedo_thin.exe has delay-load imports (disallowed)')
        }
        $lcDir = $hdr.PEHeader.LoadConfigTableDirectory
        $lcOff = 0
        if ($lcDir.Size -le 0 -or -not $hdr.TryGetDirectoryOffset($lcDir, [ref]$lcOff) -or $lcOff + 0x50 -gt $bytes.Length) {
            $problems.Add('filedo_thin.exe has no readable load config directory')
        } else {
            $lcStructSize = [BitConverter]::ToUInt32($bytes, $lcOff)
            $depLoadFlags = if ($lcStructSize -ge 0x50) { [BitConverter]::ToUInt16($bytes, $lcOff + 0x4E) } else { 0 }
            if (($depLoadFlags -band 0x0800) -ne 0x0800) {
                $problems.Add("filedo_thin.exe is missing DependentLoadFlags 0x800 (got 0x$($depLoadFlags.ToString('X4')))")
            }
        }
    } finally {
        if ($null -ne $pe) { $pe.Dispose() }
        $ms.Dispose()
    }
    return $problems.ToArray()
}

# ---- Local test gate (-Test / implied by -Commit) ---------------------------
# Cheap, deterministic checks that the freshly built artifacts actually run.
# This is the "test locally" step of the BUILD flow - it does NOT touch CI.
if ($Test) {
    Write-Host ""
    Write-Host "== Test gate =="

    $gateFailures = [System.Collections.Generic.List[string]]::new()
    $gateUnverified = [System.Collections.Generic.List[string]]::new()
    $gateRan = 0
    $gateSkipped = 0
    # A window self-test that never ends (a deadlock) must end the gate with a finding, not hold it for ever.
    function Invoke-WindowSelfTest([string]$Exe, [int]$LimitMinutes, [string]$StdLog = "") {
        $startArgs = @{ FilePath = $Exe; ArgumentList = '--selftest'; PassThru = $true; WindowStyle = 'Hidden' }
        if ($StdLog) { $startArgs['RedirectStandardOutput'] = $StdLog }
        $p = Start-Process @startArgs
        $null = $p.Handle # without it ExitCode stays empty after the exit
        $ended = $p.WaitForExit($LimitMinutes * 60000)
        if (-not $ended) { $p.Kill($true); $null = $p.WaitForExit(10000) }
        return [pscustomobject]@{ ExitCode = $p.ExitCode; TimedOut = -not $ended; LimitMinutes = $LimitMinutes }
    }
    function Record-GateStep([string]$name, [int]$code, [string]$detail = "", [string]$childVerdict = "") {
        if ($code -eq 0) {
            $script:gateRan++
            # Rule 14: the passing step line quotes the child's own verdict line beside its OK.
            if ($childVerdict) { Write-Host " OK  $childVerdict" }
            else { Write-Host " OK" }
        } elseif ($code -eq 2) {
            $script:gateRan++
            $script:gateUnverified.Add($name)
            Write-Host " COULD NOT VERIFY: $detail" -ForegroundColor Yellow
        } else {
            $script:gateRan++
            $script:gateFailures.Add($name)
            Write-Host " FAILED" -ForegroundColor Red
            if ($detail) { Write-Host $detail }
        }
    }

    # 0) The artifact the gate is about to smoke-run must exist. If a build
    #    reported OK and the exe is still absent, the gate has proven nothing -
    #    exit 2 ("could not verify"), never exit 1 ("found a defect").
    if (-not (Test-FileDoPath -Path "$out\filedo.exe")) {
        Write-Host "Cannot verify: $out\filedo.exe is missing." -ForegroundColor Yellow
        Write-BuildSummary
        Write-GateVerdict 2 @() @('filedo.exe is missing') 0 0
        exit 2
    }

    # 1) Each Go executable says the stamp it was built with, and is the shape
    # the release ships (REL-04): amd64, -trimpath, the pinned toolchain, and the
    # goversioninfo resource - the PE version and app.manifest. The GUI is a
    # WinExe, so its stamped PE FileVersion is the smoke surface instead.
    Write-Host "Smoke: all shipped executables carry $version and the release build shape ..." -NoNewline
    $smokeProblems = [System.Collections.Generic.List[string]]::new()
    foreach ($exe in @('filedo.exe', 'filedo_fill.exe', 'filedo_check.exe', 'filedo_test.exe')) {
        $path = Join-Path $out $exe
        if (-not (Test-FileDoPath -Path $path)) { $smokeProblems.Add("$exe is missing"); continue }
        $smoke = & $path '-?' 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { $smokeProblems.Add("$exe -? exited $LASTEXITCODE") }
        if ($smoke -notmatch [regex]::Escape($version)) { $smokeProblems.Add("$exe does not print $version") }
        $buildInfo = & go version -m $path 2>&1 | Out-String
        if ($buildInfo -notmatch "(?m):\s+$([regex]::Escape($pinnedToolchain))\s*$") { $smokeProblems.Add("$exe was not built with $pinnedToolchain") }
        if ($buildInfo -notmatch '(?m)^\s*build\s+GOARCH=amd64\s*$') { $smokeProblems.Add("$exe is not an amd64 build") }
        if ($buildInfo -notmatch '(?m)^\s*build\s+-trimpath=true\s*$') { $smokeProblems.Add("$exe was built without -trimpath") }
        $fileVersion = Get-FileDoFileVersion -Path $path
        if ($fileVersion -ne $peVersion) { $smokeProblems.Add("$exe PE version is '$fileVersion', want '$peVersion'") }
        # The manifest is stored as plain XML in the PE's resources.
        $manifestRaw = & (Join-Path $out 'filedo.exe') find-text $path --binary --pattern longPathAware --files-only --json nohist | Out-String
        if ($LASTEXITCODE -ne 0) {
            $smokeProblems.Add("$exe app.manifest search exited $LASTEXITCODE")
        } elseif (($manifestRaw | ConvertFrom-Json).numbers.matchedFiles -ne 1) {
            $smokeProblems.Add("$exe carries no app.manifest")
        }
    }
    if (-not $SkipGui) {
        $guiPath = Join-Path $out 'filedo_win.exe'
        if (-not (Test-FileDoPath -Path $guiPath)) {
            $smokeProblems.Add('filedo_win.exe is missing')
        } else {
            $guiStamp = Get-FileDoFileVersion -Path $guiPath
            if ($guiStamp -ne $peVersion) { $smokeProblems.Add("filedo_win.exe PE version is '$guiStamp', want '$peVersion'") }
        }
        # FILEDO-0508: Commander ships in the packages, so it carries the stamp too.
        if (-not (Test-FileDoPath -Path $commanderExe)) {
            $smokeProblems.Add('filedo_commander.exe is missing')
        } else {
            $cmdStamp = Get-FileDoFileVersion -Path $commanderExe
            if ($cmdStamp -ne $peVersion) { $smokeProblems.Add("filedo_commander.exe PE version is '$cmdStamp', want '$peVersion'") }
        }
        # FILEDO-1432: the share worker is a vendored prebuilt, so its own .sha256 is what it is held to.
        $workerExe = Join-Path $commanderDir 'fms-share-worker\fms-share-worker.exe'
        if (@(Get-FileDoMissingPath -Path $workerExe, "$workerExe.sha256").Count -gt 0) {
            $smokeProblems.Add('fms-share-worker\fms-share-worker.exe or its .sha256 is missing')
        } else {
            $workerWant = ((Get-Content -LiteralPath "$workerExe.sha256" -Raw).Trim() -split '\s+')[0]
            if ((Get-FileDoSha256 -Path $workerExe -Upper) -ne $workerWant) { $smokeProblems.Add('fms-share-worker.exe does not match its .sha256') }
        }
    }
    if ($installerNeeded -or (Test-FileDoPath -Path (Join-Path $out 'FileDOShell.dll'))) {
        $shellDllPath = Join-Path $out 'FileDOShell.dll'
        if (-not (Test-FileDoPath -Path $shellDllPath)) {
            $smokeProblems.Add('FileDOShell.dll is missing')
        } else {
            $shellStamp = Get-FileDoFileVersion -Path $shellDllPath
            if ($shellStamp -ne $peVersion) { $smokeProblems.Add("FileDOShell.dll PE version is '$shellStamp', want '$peVersion'") }
        }
    }
    if ($installerNeeded -or (Test-FileDoPath -Path (Join-Path $out 'filedo_thin.exe'))) {
        $thinExePath = Join-Path $out 'filedo_thin.exe'
        if (-not (Test-FileDoPath -Path $thinExePath)) {
            $smokeProblems.Add('filedo_thin.exe is missing')
        } else {
            foreach ($thinProblem in @(Test-ThinClientPe -Path $thinExePath -ExpectedPeVersion $peVersion | Where-Object { $_ })) {
                $smokeProblems.Add($thinProblem)
            }
        }
    }
    if ($smokeProblems.Count) {
        Record-GateStep 'smoke' 1 ($smokeProblems -join '; ')
    } else {
        Record-GateStep 'smoke' 0
    }

    # ---- The cheap steps (FILEDO-0375): seconds each, so they run before the long ones and a docs,
    #      notices or catalog slip is named minutes earlier. Each reads only files, so the order of the
    #      gate's steps does not change what any of them judges.
    # 1b) THIRD-PARTY-NOTICES.txt against the Go modules each shipped executable links
    #    (REL-18). The file is edited by hand; a dependency added or bumped without its
    #    license section would otherwise ship without one (canon invariant 12).
    Write-Host "third-party notices vs linked modules ..." -NoNewline
    $noticesOut = & "$root\packaging\check-third-party-notices.ps1" *>&1 | Out-String
    $noticesCode = $LASTEXITCODE
    Record-GateStep 'third-party-notices' $noticesCode $(if ($noticesCode -eq 2) { ($noticesOut.Trim() -split "`r?`n")[-1] } else { $noticesOut }) (Get-ChildVerdict $noticesOut)

    # 1c) The pins that make this gate's binary the release's binary (CI-03): the Go the
    #    workflow installs is go.mod's toolchain line, which the local Go was checked
    #    against before the build. Drift between the two files would only surface inside the
    #    tagged run - one irreversible step too late.
    Write-Host "release.yml pins the same Go ($pinnedToolchain) ..." -NoNewline
    $workflow = "$root\.github\workflows\release.yml"
    if (-not (Test-FileDoPath -Path $workflow)) {
        Record-GateStep 'release-pins' 2 "could not verify: $workflow is missing"
    } else {
        $workflowGo = @([regex]::Matches((Get-Content $workflow -Raw), "(?m)^\s*go-version:\s*'?`"?([0-9.]+)'?`"?\s*$") | ForEach-Object { "go$($_.Groups[1].Value)" })
        $pinProblems = @()
        if ($workflowGo.Count -eq 0) { $pinProblems += "release.yml sets no go-version" }
        foreach ($w in $workflowGo) { if ($w -ne $pinnedToolchain) { $pinProblems += "release.yml installs $w, go.mod pins $pinnedToolchain" } }
        Record-GateStep 'release-pins' ([int]($pinProblems.Count -gt 0)) ($pinProblems -join '; ')
    }

    # 1d) The documentation corpus against DOC-INTERNAL-QUALITY (SP-0061): every document
    #    declared in dev/DOCUMENT_REGISTRY.jsonl and every declared one on disk, every
    #    relative link and anchor resolving, and the internal corpus in house style with no
    #    remote embeds. The flag tables are held to the parser by go test (step 4).
    Write-Host "documentation registry, links and style ..." -NoNewline
    if ($NoGit) {
        $docsOut = 'internal-docs: COULD NOT VERIFY (Git prohibited for this run)'
        $docsCode = 2
    } else {
        $docsOut = & "$root\packaging\check-internal-docs.ps1" -Release:$ReleaseDocs *>&1 | Out-String
        $docsCode = $LASTEXITCODE
    }
    Record-GateStep 'internal-docs' $docsCode $(if ($docsCode -eq 2) { ($docsOut.Trim() -split "`r?`n")[-1] } else { $docsOut }) (Get-ChildVerdict $docsOut)

    # 1e) The published site and the READMEs against DOC-EXTERNAL-QUALITY (SP-0062): glossary
    #    and subject index, the sitemap against the page set, the SEO block, every locale
    #    present and its translation not older than the English, the termbase, screenshots,
    #    and prose hygiene. An EN edit fails here until check-external-docs.ps1 -Record.
    Write-Host "published site and READMEs ..." -NoNewline
    $siteOut = & "$root\packaging\check-external-docs.ps1" *>&1 | Out-String
    $siteCode = $LASTEXITCODE
    Record-GateStep 'external-docs' $siteCode $(if ($siteCode -eq 2) { ($siteOut.Trim() -split "`r?`n")[-1] } else { $siteOut }) (Get-ChildVerdict $siteOut)

    # 1f) No build input is git-ignored (SP-0049 AUD-18-F1). Every step above passes on the
    #     files on this disk; `git add -A` and the clean-tree check skip an ignored one without a
    #     word, so the tagged run - which builds from a checkout - would be the first to miss it.
    Write-Host "no build input is git-ignored ..." -NoNewline
    if ($NoGit) {
        $inputsOut = 'build-inputs: COULD NOT VERIFY (Git prohibited for this run)'
        $inputsCode = 2
    } else {
        $inputsOut = & "$root\packaging\check-build-inputs.ps1" *>&1 | Out-String
        $inputsCode = $LASTEXITCODE
    }
    Record-GateStep 'build-inputs' $inputsCode $(if ($inputsCode -eq 2) { ($inputsOut.Trim() -split "`r?`n")[-1] } else { $inputsOut }) (Get-ChildVerdict $inputsOut)

    # 1g) The in-app help set against CONTEXT-HELP (SP-0168): the map, a page per surface in every shipped
    #     language, the anatomy, no request, every link and picture. The surfaces of the source against
    #     the map are the `help:` rows of the GUI selftest; the regenerated-and-compared half (rung 2) is
    #     `packaging\check-help.ps1 -Exe`, which needs an interactive desktop session: step 1i with
    #     -HelpFreshness, which `release.ps1` passes (SP-0227, FILEDO-0375).
    Write-Host "in-app help pages, map and links ..." -NoNewline
    $helpOut = & "$root\packaging\check-help.ps1" -Release:$ReleaseDocs *>&1 | Out-String
    $helpCode = $LASTEXITCODE
    Record-GateStep 'help-pages' $helpCode $(if ($helpCode -eq 2) { ($helpOut.Trim() -split "`r?`n")[-1] } else { $helpOut }) (Get-ChildVerdict $helpOut)

    # 1h) Central command metadata database parity (FILEDO-0341): schema, 5-language
    #     completeness, house style, termbase, Go dispatchers & capabilities, and
    #     manifest projection freshness.
    Write-Host "command metadata database parity ..." -NoNewline
    $catalogOut = & "$root\packaging\check-command-catalog.ps1" *>&1 | Out-String
    $catalogCode = $LASTEXITCODE
    Record-GateStep 'command-catalog' $catalogCode $(if ($catalogCode -eq 2) { ($catalogOut.Trim() -split "`r?`n")[-1] } else { $catalogOut }) (Get-ChildVerdict $catalogOut)

    # 1i) The in-app help regenerated from the built GUI and compared with docs\help (CONTEXT-HELP 0.5 section 7
    #     item D rung 2) - only with -HelpFreshness, which release.ps1 passes: it needs an interactive desktop
    #     session and takes about a minute, which still beats finding a stale page after the go tests.
    if ($HelpFreshness) {
        Write-Host "in-app help freshness (check-help.ps1 -Exe) ..." -NoNewline
        if ($SkipGui -or -not (Test-FileDoPath -Path "$out\filedo_win.exe")) {
            Record-GateStep 'help-freshness' 2 'could not verify: filedo_win.exe is not in this build'
        } else {
            $helpFp = $null
            $helpRec = $null
            if (-not $NoGit -and $ReleaseDocs -and ($RecordHelpFreshness -or $ReuseHelpFreshness)) {
                . (Join-Path $root 'packaging\release-steps.ps1')
                try {
                    $helpBins = @{ 'filedo_win.exe' = (Get-FileDoSha256 -Path "$out\filedo_win.exe") }
                    $helpFp = Get-HelpStepFingerprint $root $version $helpBins
                } catch {
                    Write-Host " (fingerprint error: $($_.Exception.Message))" -NoNewline -ForegroundColor Yellow
                }
            }
            if ($ReuseHelpFreshness -and $helpFp) {
                $helpRec = Read-ReleaseStep $root $version 'help-freshness' $helpFp
            }
            if ($helpRec) {
                $head = [string]$helpRec.head
                $headShort = $head.Substring(0, [Math]::Min(7, $head.Length))
                Record-GateStep 'help-freshness' 0 '' "reused PASS $($helpRec.passedAt) at $headShort (temp\release-steps\$version\help-freshness.json)"
            } else {
                # FILEDO-1774: pages already proven on the same inputs are not captured again; without
                # -ReuseHelpFreshness (release.ps1 -Fresh) the page records are dropped first.
                $pageCache = @()
                if ($helpFp) {
                    $pageFile = Join-Path $root 'temp\release-steps\help-pages.json'
                    if (-not $ReuseHelpFreshness) { Remove-FileDoItem -Path $pageFile -Permanent -IgnoreErrors }
                    $pageCache = @('-Cache', $pageFile)
                }
                $freshOut = & pwsh -NoProfile -File "$root\packaging\check-help.ps1" -Exe "$out\filedo_win.exe" "-Release:`$$ReleaseDocs" @pageCache *>&1 | Out-String
                $freshCode = $LASTEXITCODE
                Record-GateStep 'help-freshness' $freshCode $(if ($freshCode -eq 2) { ($freshOut.Trim() -split "`r?`n")[-1] } else { $freshOut }) (Get-ChildVerdict $freshOut)
                if ($freshCode -eq 0 -and $RecordHelpFreshness -and $ReleaseDocs -and $helpFp) {
                    Save-ReleaseStep $root $version 'help-freshness' $helpFp
                }
            }
        }
    }

    # Two checks of the long step compile-test-module read files a reused gate does not fingerprint (the
    # placement registry reads every script under packaging\ and tests\ and the runner files it names; the
    # gated-packages check walks every Go package, tests\ included), so -ChecksOnly runs them here again.
    if ($ChecksOnly) {
        Write-Host "placement registry and gated packages (-ChecksOnly) ..." -NoNewline
        $placementOut = & "$root\packaging\check-placement.ps1" 2>&1 | Out-String
        $placementCode = $LASTEXITCODE
        $gatedOut = & "$root\packaging\check-gated-packages.ps1" 2>&1 | Out-String
        $gatedCode = $LASTEXITCODE
        $pgDetails = @(if ($placementCode -ne 0) { $placementOut.TrimEnd() }; if ($gatedCode -ne 0) { $gatedOut.TrimEnd() })
        $pgVerdicts = @((Get-ChildVerdict $placementOut), (Get-ChildVerdict $gatedOut)) | Where-Object { $_ }
        Record-GateStep 'placement-and-gated' (Get-WorstGateCode @($placementCode, $gatedCode)) ($pgDetails -join "`n") ($pgVerdicts -join '; ')
    }

    # -ChecksOnly ends the gate here; -FailFast ends it here when a cheap step did not pass, before the long steps.
    if ($ChecksOnly -or ($FailFast -and ($gateFailures.Count -or $gateUnverified.Count))) {
        if ($ChecksOnly) {
            Write-Host "go tests, GUI selftest and installer ... NOT RUN (-ChecksOnly: judged by an earlier run of the same inputs)" -ForegroundColor Yellow
        } else {
            Write-Host "go tests and GUI selftest ... NOT RUN (-FailFast: a cheap step did not pass)" -ForegroundColor Yellow
        }
        $gateExit = if ($gateFailures.Count) { 1 } elseif ($gateUnverified.Count) { 2 } else { 0 }
        Write-BuildSummary
        Write-GateVerdict $gateExit $gateFailures.ToArray() $gateUnverified.ToArray() $gateRan $gateSkipped
        exit $gateExit
    }

    # 2) Compile-check the companion test modules (root `go test ./...` is known-broken per
    #    AGENTS.md, so we only run the modules that are expected to pass).
    #    cmd\filedo-test, cmd\filedo-check and cmd\filedo-fill are each their own module: the
    #    run must happen from inside it. `go test ./cmd/filedo-test` from the root fails with
    #    "main module (filedo) does not contain package", so do not print that form here -
    #    a console line naming a command that cannot work gets copy-pasted. Since SP-0171 W6
    #    all three run (no gate ran the check and fill modules before): each carries the shared
    #    launcher suite and a main_test.go that pins its documented command lines to the argv
    #    of filedo.exe.
    #    CHECK-VERDICT rule 9: the step runs every one of its checks - the three module tests,
    #    the placement registry and the gated-packages check - and names all the failures,
    #    where it used to stop at the first.
    Write-Host "go test ./... (in cmd\filedo-test, cmd\filedo-check, cmd\filedo-fill), placement registry, gated packages ..." -NoNewline
    $compileCodes = [System.Collections.Generic.List[int]]::new()
    $compileDetails = [System.Collections.Generic.List[string]]::new()
    $moduleResults = [System.Collections.Generic.List[object]]::new()
    foreach ($module in @('filedo-test', 'filedo-check', 'filedo-fill')) {
        Push-Location "$root\cmd\$module"
        try {
            $moduleResult = Invoke-GateGoTest "go test ./... (in cmd\$module)" @('./...', '-count=1')
        } finally {
            Pop-Location
        }
        $moduleResults.Add($moduleResult)
        $compileCodes.Add($moduleResult.Code)
        if ($moduleResult.Code -ne 0) { $compileDetails.Add("cmd\${module}:`n$($moduleResult.Detail)") }
    }
    $placementOut = & "$root\packaging\check-placement.ps1" 2>&1 | Out-String
    $placementCode = $LASTEXITCODE
    $compileCodes.Add($placementCode)
    if ($placementCode -ne 0) { $compileDetails.Add($placementOut.TrimEnd()) }
    # A Go package with tests that no gate runs is a regression that ships green (AUD-92-F1).
    $gatedOut = & "$root\packaging\check-gated-packages.ps1" 2>&1 | Out-String
    $gatedCode = $LASTEXITCODE
    $compileCodes.Add($gatedCode)
    if ($gatedCode -ne 0) { $compileDetails.Add($gatedOut.TrimEnd()) }
    $compileChildVerdicts = @((Get-ChildVerdict $placementOut), (Get-ChildVerdict $gatedOut)) | Where-Object { $_ }
    Record-GateStep 'compile-test-module' (Get-WorstGateCode $compileCodes.ToArray()) ($compileDetails -join "`n") ($compileChildVerdicts -join '; ')
    foreach ($moduleResult in $moduleResults) { Write-GoTestReport $moduleResult }

    # 3) The real tests. Three packages carry `func Test*` today and all must be
    #    green: fdsec (the container format and its vectors), vdisk (the disk
    #    container and its vectors) and cmd\filedo
    #    (the black-box fdsec command surface, which builds its own exe and
    #    asserts exit codes, history redaction and the destructive paths).
    #    -short drops the >4 GiB round trip, which belongs to a full run, not
    #    to a per-build gate. -vet=off is required for cmd\filedo only because
    #    package main carries pre-existing vet debt (AGENTS.md "Testing");
    #    fdsec is vet-clean and is checked without it.
    Write-Host "go test ./fdsec/ ..." -NoNewline
    $fdsecResult = Invoke-GateGoTest 'go test ./fdsec/' @('./fdsec/', '-count=1', '-short')
    Record-GateStep 'fdsec' $fdsecResult.Code $fdsecResult.Detail
    Write-GoTestReport $fdsecResult

    # vdisk (SP-0004): the disk container, its abrupt-failure cases and the
    # FDD-FORMAT vectors. Vet-clean like fdsec, so it runs plainly. fmsworker
    # (SP-0121), the FMS worker client linked into filedo.exe, runs in the same
    # step: its tests were in no gate until AUD-92-F1, and a regression there
    # (a password sent to a foreign pipe server, a drain that forces by itself)
    # would have shipped green.
    # backupzip (SP-0198), the archive half of backup and restore - the hostile-name
    # screening of restore above all - rides in the same step, alongside rehash
    # (FILEDO-0242), the native-format hash-change engine.
    Write-Host "go test ./vdisk/, ./fmsworker/, ./backupzip/, ./inspectrule/, ./diskindex/, ./diskvolume/, ./diskfollow/, ./rehash/, ./servwire/, ./histstore/, ./cmdmask/, ./syswatch/, ./drivehealth/, ./procinfo/, ./procwatch/, ./fileholders/, ./shadowcopy/, ./callstat/, ./regread/, ./backupset/, ./fileident/, ./procstop/, ./supervise/, ./sizehist/, ./coordlock/, ./dirwatch/, ./logtail/, ./netdiag/, ./prune/, ./structdata/, ./hvguests/, ./engineclient/, ./lazyre/, ./sysfolders/, ./sessionhost/, ./sandbox/, ./gateway/, ./privops/, ./shellops/ and ./cmd/filedoserv/ ..." -NoNewline
    Start-GateGoPackages @('./vdisk/', './fmsworker/', './backupzip/', './inspectrule/', './diskindex/', './diskvolume/', './diskfollow/', './rehash/', './servwire/', './histstore/', './cmdmask/', './syswatch/', './drivehealth/', './procinfo/', './procwatch/', './fileholders/', './shadowcopy/', './callstat/', './regread/', './backupset/', './fileident/', './procstop/', './supervise/', './sizehist/', './coordlock/', './dirwatch/', './logtail/', './netdiag/', './prune/', './structdata/', './hvguests/', './engineclient/', './lazyre/', './sysfolders/', './sessionhost/', './sandbox/', './gateway/', './privops/', './shellops/')
    $vdiskResult = Invoke-GateGoTest 'go test ./vdisk/' @('./vdisk/', '-count=1')
    $fmsworkerResult = Invoke-GateGoTest 'go test ./fmsworker/' @('./fmsworker/', '-count=1')
    $backupzipResult = Invoke-GateGoTest 'go test ./backupzip/' @('./backupzip/', '-count=1')
    $inspectruleResult = Invoke-GateGoTest 'go test ./inspectrule/' @('./inspectrule/', '-count=1')
    $diskindexResult = Invoke-GateGoTest 'go test ./diskindex/' @('./diskindex/', '-count=1')
    $diskvolumeResult = Invoke-GateGoTest 'go test ./diskvolume/' @('./diskvolume/', '-count=1')
    $diskfollowResult = Invoke-GateGoTest 'go test ./diskfollow/' @('./diskfollow/', '-count=1')
    $rehashResult = Invoke-GateGoTest 'go test ./rehash/' @('./rehash/', '-count=1')
    $servwireResult = Invoke-GateGoTest 'go test ./servwire/' @('./servwire/', '-count=1')
    $histstoreResult = Invoke-GateGoTest 'go test ./histstore/' @('./histstore/', '-count=1')
    $cmdmaskResult = Invoke-GateGoTest 'go test ./cmdmask/' @('./cmdmask/', '-count=1')
    $syswatchResult = Invoke-GateGoTest 'go test ./syswatch/' @('./syswatch/', '-count=1')
    $drivehealthResult = Invoke-GateGoTest 'go test ./drivehealth/' @('./drivehealth/', '-count=1')
    $procinfoResult = Invoke-GateGoTest 'go test ./procinfo/' @('./procinfo/', '-count=1')
    $procwatchResult = Invoke-GateGoTest 'go test ./procwatch/' @('./procwatch/', '-count=1')
    $fileholdersResult = Invoke-GateGoTest 'go test ./fileholders/' @('./fileholders/', '-count=1')
    $shadowcopyResult = Invoke-GateGoTest 'go test ./shadowcopy/' @('./shadowcopy/', '-count=1')
    $callstatResult = Invoke-GateGoTest 'go test ./callstat/' @('./callstat/', '-count=1')
    $regreadResult = Invoke-GateGoTest 'go test ./regread/' @('./regread/', '-count=1')
    $backupsetResult = Invoke-GateGoTest 'go test ./backupset/' @('./backupset/', '-count=1')
    $fileidentResult = Invoke-GateGoTest 'go test ./fileident/' @('./fileident/', '-count=1')
    $procstopResult = Invoke-GateGoTest 'go test ./procstop/' @('./procstop/', '-count=1')
    $superviseResult = Invoke-GateGoTest 'go test ./supervise/' @('./supervise/', '-count=1')
    $sizehistResult = Invoke-GateGoTest 'go test ./sizehist/' @('./sizehist/', '-count=1')
    $coordlockResult = Invoke-GateGoTest 'go test ./coordlock/' @('./coordlock/', '-count=1')
    $dirwatchResult = Invoke-GateGoTest 'go test ./dirwatch/' @('./dirwatch/', '-count=1')
    $logtailResult = Invoke-GateGoTest 'go test ./logtail/' @('./logtail/', '-count=1')
    $netdiagResult = Invoke-GateGoTest 'go test ./netdiag/' @('./netdiag/', '-count=1')
    $pruneResult = Invoke-GateGoTest 'go test ./prune/' @('./prune/', '-count=1')
    $structdataResult = Invoke-GateGoTest 'go test ./structdata/' @('./structdata/', '-count=1')
    $hvguestsResult = Invoke-GateGoTest 'go test ./hvguests/' @('./hvguests/', '-count=1')
    $engineclientResult = Invoke-GateGoTest 'go test ./engineclient/' @('./engineclient/', '-count=1')
    $lazyreResult = Invoke-GateGoTest 'go test ./lazyre/' @('./lazyre/', '-count=1')
    $sysfoldersResult = Invoke-GateGoTest 'go test ./sysfolders/' @('./sysfolders/', '-count=1')
    $sessionhostResult = Invoke-GateGoTest 'go test ./sessionhost/' @('./sessionhost/', '-count=1')
    $sandboxResult = Invoke-GateGoTest 'go test ./sandbox/' @('./sandbox/', '-count=1')
    $gatewayResult = Invoke-GateGoTest 'go test ./gateway/' @('./gateway/', '-count=1')
    $privopsResult = Invoke-GateGoTest 'go test ./privops/' @('./privops/', '-count=1')
    $shellopsResult = Invoke-GateGoTest 'go test ./shellops/' @('./shellops/', '-count=1')
    $filedoservResult = Invoke-GateGoTest 'go test ./cmd/filedoserv/' @('./cmd/filedoserv/', '-count=1')
    $vdiskDetails = @(@($vdiskResult, $fmsworkerResult, $backupzipResult, $inspectruleResult, $diskindexResult, $diskvolumeResult, $diskfollowResult, $rehashResult, $servwireResult, $histstoreResult, $cmdmaskResult, $syswatchResult, $drivehealthResult, $procinfoResult, $procwatchResult, $fileholdersResult, $shadowcopyResult, $callstatResult, $regreadResult, $backupsetResult, $fileidentResult, $procstopResult, $superviseResult, $sizehistResult, $coordlockResult, $dirwatchResult, $logtailResult, $netdiagResult, $pruneResult, $structdataResult, $hvguestsResult, $engineclientResult, $lazyreResult, $sysfoldersResult, $sessionhostResult, $sandboxResult, $gatewayResult, $privopsResult, $shellopsResult, $filedoservResult) | Where-Object { $_.Code -ne 0 } | ForEach-Object { $_.Detail })
    Record-GateStep 'vdisk' (Get-WorstGateCode @($vdiskResult.Code, $fmsworkerResult.Code, $backupzipResult.Code, $inspectruleResult.Code, $diskindexResult.Code, $diskvolumeResult.Code, $diskfollowResult.Code, $rehashResult.Code, $servwireResult.Code, $histstoreResult.Code, $cmdmaskResult.Code, $syswatchResult.Code, $drivehealthResult.Code, $procinfoResult.Code, $procwatchResult.Code, $fileholdersResult.Code, $shadowcopyResult.Code, $callstatResult.Code, $regreadResult.Code, $backupsetResult.Code, $fileidentResult.Code, $procstopResult.Code, $superviseResult.Code, $sizehistResult.Code, $coordlockResult.Code, $dirwatchResult.Code, $logtailResult.Code, $netdiagResult.Code, $pruneResult.Code, $structdataResult.Code, $hvguestsResult.Code, $engineclientResult.Code, $lazyreResult.Code, $sysfoldersResult.Code, $sessionhostResult.Code, $sandboxResult.Code, $gatewayResult.Code, $privopsResult.Code, $shellopsResult.Code, $filedoservResult.Code)) ($vdiskDetails -join "`n")
    Write-GoTestReport $vdiskResult
    Write-GoTestReport $fmsworkerResult
    Write-GoTestReport $backupzipResult
    Write-GoTestReport $inspectruleResult
    Write-GoTestReport $diskindexResult
    Write-GoTestReport $diskvolumeResult
    Write-GoTestReport $diskfollowResult
    Write-GoTestReport $rehashResult
    Write-GoTestReport $servwireResult
    Write-GoTestReport $histstoreResult
    Write-GoTestReport $cmdmaskResult
    Write-GoTestReport $syswatchResult
    Write-GoTestReport $drivehealthResult
    Write-GoTestReport $procinfoResult
    Write-GoTestReport $procwatchResult
    Write-GoTestReport $fileholdersResult
    Write-GoTestReport $shadowcopyResult
    Write-GoTestReport $callstatResult
    Write-GoTestReport $regreadResult
    Write-GoTestReport $backupsetResult
    Write-GoTestReport $fileidentResult
    Write-GoTestReport $procstopResult
    Write-GoTestReport $superviseResult
    Write-GoTestReport $sizehistResult
    Write-GoTestReport $coordlockResult
    Write-GoTestReport $dirwatchResult
    Write-GoTestReport $logtailResult
    Write-GoTestReport $netdiagResult
    Write-GoTestReport $pruneResult
    Write-GoTestReport $structdataResult
    Write-GoTestReport $hvguestsResult
    Write-GoTestReport $engineclientResult
    Write-GoTestReport $sessionhostResult
    Write-GoTestReport $sandboxResult
    Write-GoTestReport $gatewayResult
    Write-GoTestReport $privopsResult
    Write-GoTestReport $shellopsResult
    Write-GoTestReport $filedoservResult

    # The suite builds its own filedo.exe from this package directory. The version resource
    # is put back for the length of the run, so that exe carries the same app.manifest (UTF-8
    # code page, long paths) as the one that ships - a manifest-dependent defect fails here.
    Write-Host "go test ./cmd/filedo/ and vet baseline ..." -NoNewline
    $oldRootRequirement = $env:FILEDO_FDSEC_REQUIRE_REPO_ROOT
    $env:FILEDO_FDSEC_REQUIRE_REPO_ROOT = '1'
    try {
        $resourceError = $null
        try { New-VersionResource "$root\cmd\filedo" } catch { $resourceError = "$_" }
        if ($resourceError) {
            $cliResult = [pscustomobject]@{
                Subject = 'go test ./cmd/filedo/'; Code = 1; Run = 0; Skipped = 0; SkipLines = @()
                Detail = "could not prepare the version resource: $resourceError"
                Line = 'go test ./cmd/filedo/: FAIL (run=0 skipped=0)'
            }
        } else {
            # The marker is the one declared input of this gate: the surfaces test fails with it, under the
            # variable set above, when it cannot find the repository root - "could not verify", not a defect.
            Start-GateGoParts './cmd/filedo/' @('./cmd/filedo/', '-count=1', '-vet=off') ([Math]::Max(1, [Math]::Min(8, [Environment]::ProcessorCount / 2)))
            $cliResult = Invoke-GateGoTest 'go test ./cmd/filedo/' @('./cmd/filedo/', '-count=1', '-vet=off') 'FDSEC_SURFACES_REPO_ROOT_MISSING'
        }
    } finally {
        Remove-VersionResource "$root\cmd\filedo"
        if ($null -eq $oldRootRequirement) { Remove-Item Env:FILEDO_FDSEC_REQUIRE_REPO_ROOT -ErrorAction SilentlyContinue }
        else { $env:FILEDO_FDSEC_REQUIRE_REPO_ROOT = $oldRootRequirement }
    }
    $cliCode = $cliResult.Code
    $cliDetails = [System.Collections.Generic.List[string]]::new()
    if ($cliCode -ne 0) { $cliDetails.Add($cliResult.Detail) }

    # CHECK-BASELINE: vet debt is a set, never a suppression. A missing file is
    # "could not verify" (rule 4), never "accept everything". HashSets rather
    # than Compare-Object, which refuses an empty side - and an empty baseline
    # is exactly where this ratchet is meant to end up.
    $vetCode = 0
    $baseline = "$root\cmd\filedo\vet-baseline.txt"
    if (-not (Test-FileDoPath -Path $baseline)) {
        $vetCode = 2; $cliDetails.Add("could not verify: missing $baseline")
    } else {
        $vetOut = go vet ./cmd/filedo/ 2>&1 | Out-String
        $vetNativeCode = $LASTEXITCODE
        $actual = [System.Collections.Generic.HashSet[string]]::new()
        $seen = @{}
        foreach ($line in ($vetOut -split "`r?`n")) {
            if ($line -match '^(.+?):\d+:\d+:\s+(.+)$') {
                $rel = $Matches[1].Replace('\', '/')
                $key = "${rel}: $($Matches[2])"
                $seen[$key] = 1 + [int]($seen[$key])
                [void]$actual.Add("$key #$($seen[$key])")
            }
        }
        $expected = [System.Collections.Generic.HashSet[string]]::new(
            [string[]]@(Get-Content $baseline | Where-Object { $_ -and -not $_.StartsWith('#') }))
        # CHECK-BASELINE rule 4: the committed copy is the snapshot. A line the working file adds and HEAD does not would
        # absorb its finding in silence, so it is a rise and is named. The update path is a committed edit with its reason.
        $committedVet = [System.Collections.Generic.HashSet[string]]::new()
        $headOk = $false
        if (Get-Command git -ErrorAction SilentlyContinue) {
            $null = & git -C $root rev-parse --verify -q HEAD 2>$null
            if ($LASTEXITCODE -eq 0) {
                $headOk = $true
                $null = & git -C $root cat-file -e 'HEAD:cmd/filedo/vet-baseline.txt' 2>$null
                if ($LASTEXITCODE -eq 0) {
                    foreach ($ln in @(& git -C $root show 'HEAD:cmd/filedo/vet-baseline.txt')) { [void]$committedVet.Add($ln.TrimEnd()) }
                }
            }
        }
        if (-not $headOk) {
            $vetCode = 2; $cliDetails.Add("could not verify: no committed copy of cmd\filedo\vet-baseline.txt (git or HEAD unavailable)")
        } elseif ($vetNativeCode -ne 0 -and $actual.Count -eq 0) {
            $vetCode = 2; $cliDetails.Add("could not verify: go vet exited $vetNativeCode with no findings`n$vetOut")
        } else {
            $new = @($actual | Where-Object { -not $expected.Contains($_) } | Sort-Object)
            $gone = @($expected | Where-Object { -not $actual.Contains($_) } | Sort-Object)
            $risen = @($expected | Where-Object { -not $committedVet.Contains($_) } | Sort-Object)
            if ($new.Count -or $gone.Count -or $risen.Count) {
                $vetCode = 1
                $drift = @($new | ForEach-Object { "new vet finding: $_" }) + @($gone | ForEach-Object { "fixed, remove from the baseline: $_" }) +
                    @($risen | ForEach-Object { "baseline rise, not in the committed vet-baseline.txt: $_ - accept it by a committed edit with its reason" })
                $cliDetails.Add("vet baseline drift - fix a new finding; delete a fixed one from cmd\filedo\vet-baseline.txt:`n  " + ($drift -join "`n  "))
            }
        }
    }
    # A defect in either half outranks "could not verify" in the other.
    $stepCode = if ($cliCode -eq 1 -or $vetCode -eq 1) { 1 } elseif ($cliCode -eq 2 -or $vetCode -eq 2) { 2 } else { 0 }
    Record-GateStep 'filedo-cli-and-vet' $stepCode ($cliDetails -join "`n")
    Write-GoTestReport $cliResult

    # The GUI's own gate (filedo_wpf\SelfTest.vb): it builds every job page, checks the
    # command each one would run and the localization keys behind it, then exits 0 or 1. A page
    # that throws on the way up, or a job whose label is missing in a locale, fails here rather
    # than on the first click after a release.
    #
    # It is skipped, not failed, when the GUI was not built (-SkipGui): a gate cannot prove
    # anything about an executable that is not there, and saying so is the honest outcome.
    $guiExe = "$out\filedo_win.exe"
    if ($SkipGui) {
        $gateSkipped++
        Write-Host "filedo_win.exe --selftest ... SKIPPED (-SkipGui)" -ForegroundColor Yellow
    } elseif (Test-FileDoPath -Path $guiExe) {
        Write-Host "filedo_win.exe --selftest ..." -NoNewline
        # SP-0029 SHELL-15: the log from an earlier run must not stand in for this one. A
        # selftest that dies before writing leaves no log, which is "could not verify" - never
        # the previous run's lines printed as this run's details.
        # Keep raw self-test evidence private, including the log the GUI writes beside its exe.
        $guiEvidence = Join-Path $root ("temp\evidence\build-gate-$version-" + [guid]::NewGuid().ToString('N') + '\gui')
        New-FileDoDirectory -Path $guiEvidence
        Copy-FileDoItem -Source $guiExe -Destination (Join-Path $guiEvidence 'filedo_win.exe') -Replace -Permanent
        Copy-FileDoItem -Source "$out\filedo.exe" -Destination (Join-Path $guiEvidence 'filedo.exe') -Replace -Permanent
        # The help set beside the exe, where the application reads it (SP-0168): the self-test's help rows
        # diff the map against the surfaces, and a copy that has no map would read as "nothing to check".
        Copy-FileDoItem -Source "$root\docs\help" -Destination (Join-Path $guiEvidence 'help') -Replace -Permanent
        $log = Join-Path $guiEvidence 'filedo_win_selftest.log'
        $staleLog = $null
        if (Test-FileDoPath -Path $log) {
            try { Remove-FileDoItem -Path $log -Permanent } catch { $staleLog = $_.Exception.Message }
        }
        if ($staleLog) {
            Record-GateStep 'gui-selftest' 2 "could not verify: the previous selftest log could not be removed ($staleLog)"
        } else {
            $stdLog = Join-Path $guiEvidence 'filedo_win_selftest_stdout.txt'
            $selfTest = Invoke-WindowSelfTest -Exe (Join-Path $guiEvidence 'filedo_win.exe') -LimitMinutes 15 -StdLog $stdLog
            if ($selfTest.TimedOut) {
                Record-GateStep 'gui-selftest' 1 "the self-test did not end in $($selfTest.LimitMinutes) minutes and was stopped (last rows: $stdLog)"
            } elseif (-not (Test-FileDoPath -Path $log)) {
                Record-GateStep 'gui-selftest' 2 "could not verify: no selftest log (exit $($selfTest.ExitCode))"
            } elseif ($selfTest.ExitCode -ne 0) {
                $logLines = Get-Content $log
                $failLines = @($logLines | Where-Object { $_ -like 'FAIL *' -or $_ -like 'selftest:*' })
                if (Test-FileDoPath -Path $stdLog) {
                    $failLines += @(Get-Content $stdLog | Where-Object { $_ -like 'FAIL *' })
                }
                Record-GateStep 'gui-selftest' $selfTest.ExitCode ($failLines -join "`n")
            } else {
                Record-GateStep 'gui-selftest' 0
            }
        }
    } else {
        $gateSkipped++
        Write-Host "filedo_win.exe --selftest ... SKIPPED (no GUI in this build)" -ForegroundColor Yellow
    }

    # FileDO Commander's own gate (filedo_commander\SelfTest.vb, FILEDO-0399): the settings round-trip
    # (shared and per-PC parts, atomic writes), language and theme from FileDO's values, and the window's
    # placeholder rows. It shows no window and writes no registry value. Skipped with the GUI.
    if ($SkipGui) {
        $gateSkipped++
        Write-Host "filedo_commander.exe --selftest ... SKIPPED (-SkipGui)" -ForegroundColor Yellow
    } elseif (Test-FileDoPath -Path $commanderExe) {
        Write-Host "filedo_commander.exe --selftest ..." -NoNewline
        $cmdEvidence = Join-Path $root ("temp\evidence\build-gate-$version-" + [guid]::NewGuid().ToString('N') + '\commander')
        New-FileDoDirectory -Path $cmdEvidence
        Copy-FileDoItem -Source $commanderExe -Destination (Join-Path $cmdEvidence (Split-Path $commanderExe -Leaf)) -Replace -Permanent
        # FILEDO-0403 / FILEDO-0606: built-in colour schemes sit in schemes\ beside filedo_commander.exe.
        $cmdSchemesSrc = Join-Path $commanderDir 'schemes'
        if (Test-FileDoPath -Path $cmdSchemesSrc) {
            Copy-FileDoItem -Source $cmdSchemesSrc -Destination (Join-Path $cmdEvidence 'schemes') -Replace -Permanent
        }
        # FILEDO-1534: starter column add-on manifests sit in addons\ beside filedo_commander.exe.
        $cmdAddonsSrc = Join-Path $commanderDir 'addons'
        if (Test-FileDoPath -Path $cmdAddonsSrc) {
            Copy-FileDoItem -Source $cmdAddonsSrc -Destination (Join-Path $cmdEvidence 'addons') -Replace -Permanent
        }
        $cmdLog = Join-Path $cmdEvidence 'filedo_commander_selftest.log'
        # FILEDO-0404: the file-operation rows run this build's filedo.exe in the self-test's scratch folder.
        $cmdCliBefore = $env:FILEDO_CLI
        $env:FILEDO_CLI = Join-Path $out 'filedo.exe'
        try {
            $cmdTest = Invoke-WindowSelfTest -Exe (Join-Path $cmdEvidence 'filedo_commander.exe') -LimitMinutes 30
        } finally {
            $env:FILEDO_CLI = $cmdCliBefore
        }
        if ($cmdTest.TimedOut) {
            Record-GateStep 'commander-selftest' 1 "the self-test did not end in $($cmdTest.LimitMinutes) minutes and was stopped"
        } elseif (-not (Test-FileDoPath -Path $cmdLog)) {
            Record-GateStep 'commander-selftest' 2 "could not verify: no selftest log (exit $($cmdTest.ExitCode))"
        } elseif ($cmdTest.ExitCode -ne 0) {
            $cmdFail = @(Get-Content -LiteralPath $cmdLog | Where-Object { $_ -like 'FAIL *' -or $_ -like 'selftest:*' })
            Record-GateStep 'commander-selftest' 1 ($cmdFail -join "`n")
        } else {
            $cmdLogLines = @(Get-Content -LiteralPath $cmdLog)
            if (-not ($cmdLogLines -contains 'PASS  selftest:no-visible-windows')) {
                Record-GateStep 'commander-selftest' 1 'headless guard missing: expected PASS  selftest:no-visible-windows in filedo_commander_selftest.log'
            } else {
                Record-GateStep 'commander-selftest' 0 '' (($cmdLogLines | Where-Object { $_ -like 'selftest:*' } | Select-Object -Last 1))
            }
        }
    } else {
        $gateSkipped++
        Write-Host "filedo_commander.exe --selftest ... SKIPPED (Commander not built in this run)" -ForegroundColor Yellow
    }

    # A failed step outranks a step that could not verify. All recorded steps run before
    # this decision - smoke, third-party-notices, release-pins, internal-docs, external-docs,
    # build-inputs, help-pages, command-catalog, [help-freshness with -HelpFreshness],
    # compile-test-module, fdsec, vdisk, filedo-cli-and-vet, gui-selftest, commander-selftest (the
    # Record-GateStep names, in the order they run; -ChecksOnly and a -FailFast stop end after the cheap
    # ones) - so one run names every defect it found. A green run therefore prints "ran 14, skipped 0";
    # with -SkipGui, gui-selftest and commander-selftest are counted as skipped instead: "ran 12, skipped 2".
    $gateExit = if ($gateFailures.Count) { 1 } elseif ($gateUnverified.Count) { 2 } else { 0 }
    if ($gateExit -ne 0) {
        Write-BuildSummary
        Write-GateVerdict $gateExit $gateFailures.ToArray() $gateUnverified.ToArray() $gateRan $gateSkipped
        exit $gateExit
    }
}

# ---- Optional installer (-Msi) ---------------------------------------------
# The MSI is what turns four executables into a Windows program: it puts
# filedo on PATH, creates the shortcuts, and - as a feature the user can
# deselect - registers the .fd-sec document type and the two Explorer verbs,
# and, as a second such feature, the .fdd disk-container type
# (packaging\wix\FileDO.wxs). Building it here means an installer defect
# surfaces during a build rather than inside a tagged release run.
#
# Everything the wxs reads comes from a staged folder, exactly as the release
# workflow stages it: the built exes, the GUI's config, the .bat helpers,
# LICENSE, THIRD-PARTY-NOTICES.txt, README.md, and assets\icon.ico under the name the document type
# points at (FileDO.ico).
$wixPresent = [bool](Get-Command wix -ErrorAction SilentlyContinue)
if ($buildInstaller -and -not $wixPresent) {
    Write-Host ""
    Write-Host "== Installer =="
    Write-Host "Skipped: the WiX tool is not on PATH, so dist\ has no installer." -ForegroundColor Yellow
    Write-Host "  dotnet tool install --global wix --version 5.0.2   (the version release.yml pins)"
    # A missing packaging tool is not a defect in the code that was just built
    # - unless the caller asked for the installer by name.
    if ($installerNeeded) { Exit-Gate 2 'installer: no WiX on PATH' }
}

# A function, not an inline block, for one reason: the steps below can decide
# midway that there will be no installer this run (a packaging tool that will
# not install, a stage missing the GUI). Without -Msi that is a skip, and a
# skip has to be able to leave early without taking the whole build with it.
function Build-FileDOInstaller {
    Write-Host ""
    Write-Host "== Installer =="

    # Two WiX extensions are needed, and both must be pinned to the tool's own
    # version: unpinned, `wix extension add` resolves to the newest release
    # (7.x today), which a WiX 5 tool refuses with "Could not find expected
    # package root folder wixext5".
    #   UI                      - WixUI_FeatureTree, the feature checkboxes
    #   BootstrapperApplications - Burn, which turns the MSI into a setup EXE
    #   Util                    - the finish page's unelevated start of FileDO Commander (FILEDO-0508)
    $wixVersion = ((& wix --version) | Select-Object -First 1) -replace '\+.*', ''
    $extList = & wix extension list --global 2>&1 | Out-String
    foreach ($ext in @("WixToolset.UI.wixext", "WixToolset.BootstrapperApplications.wixext", "WixToolset.Util.wixext")) {
        # REL-08: the name AND the tool's version. A 7.x copy of the extension in the global
        # cache matches the name alone, skips the pinned add, and `wix build` then fails on
        # "wixext5".
        if ($extList -match "(?m)^\s*$([regex]::Escape($ext))\s+$([regex]::Escape($wixVersion))(\s|$)") { continue }
        Write-Host "Adding $ext/$wixVersion ..." -NoNewline
        & wix extension add --global "$ext/$wixVersion" 2>&1 | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Host " FAILED"
            Write-Host "No installer this run: $ext/$wixVersion could not be added." -ForegroundColor Yellow
            if ($installerNeeded) { Exit-Gate 2 "installer: $ext/$wixVersion could not be added" }
            return
        }
        Write-Host " OK"
    }

    # The installer version, not the PE one: see Get-InstallerVersion at the top (PKG-01).
    # MSI version fields are numeric and bounded, so the stamp cannot be the
    # product version verbatim; the stamp stays the truth everywhere else.
    $productVersion = $installerVersion

    $dist  = "$root\dist"
    $stage = "$dist\FileDO"
    Remove-FileDoItem -Path $stage -Permanent -IgnoreErrors
    New-FileDoDirectory -Path $stage

    # Every build stamps a new version, so without this dist\ would collect one
    # 20 MB pair per run and the newest would be just another row in a list.
    # What stays here is this build's installer - and anything Windows will not
    # let go of, which is never a surprise worth hiding: a locked artifact means
    # an installer from an earlier build is open right now, and the person who
    # opened it should hear that rather than wonder why dist\ has three files.
    foreach ($stale in @(Get-FileDoListing -Path $dist -Name 'FileDO-*' |
                         Where-Object { (Split-Path $_ -Leaf) -notlike "FileDO-$version*" })) {
        try {
            Remove-FileDoItem -Path $stale -Permanent
        } catch {
            Write-Host "  kept $(Split-Path $stale -Leaf) - in use (an installer from that build is open)." -ForegroundColor Yellow
        }
    }

    Copy-BuildFile $out 'filedo*.exe' $stage
    if (Test-FileDoPath -Path "$out\FileDOShell.dll" -PathType Leaf) {
        Copy-FileDoItem -Source "$out\FileDOShell.dll" -Destination "$stage\FileDOShell.dll" -Replace -Permanent
    }
    Remove-FileDoItem -Path "$stage\filedo_win.exe.config" -Permanent -IgnoreErrors
    # FileDO Commander's colour schemes, beside filedo_commander.exe (FILEDO-0508); the MSI puts
    # both into Commander's own folder.
    if (Test-FileDoPath -Path "$out\schemes" -PathType Container) {
        Copy-FileDoItem -Source "$out\schemes" -Destination "$stage\schemes" -Replace -Permanent
    }
    # FILEDO-1534: and Commander's starter column add-on manifests beside the exe.
    if (Test-FileDoPath -Path "$out\addons" -PathType Container) {
        Copy-FileDoItem -Source "$out\addons" -Destination "$stage\addons" -Replace -Permanent
    }
    # FILEDO-1432: and Commander's share worker, in its own folder beside the exe.
    if (Test-FileDoPath -Path "$out\fms-share-worker" -PathType Container) {
        Copy-FileDoItem -Source "$out\fms-share-worker" -Destination "$stage\fms-share-worker" -Replace -Permanent
    }
    Copy-BuildFile "$root\scripts\bat" '*.bat' $stage
    Copy-FileDoItem -Source "$root\LICENSE" -Destination "$stage\LICENSE" -Replace -Permanent
    Copy-FileDoItem -Source "$root\THIRD-PARTY-NOTICES.txt" -Destination "$stage\THIRD-PARTY-NOTICES.txt" -Replace -Permanent
    Copy-FileDoItem -Source "$root\README.md" -Destination "$stage\README.md" -Replace -Permanent
    Copy-FileDoItem -Source "$root\assets\icon.ico" -Destination "$stage\FileDO.ico" -Replace -Permanent
    # The Explorer entries' and the document type's meaning icons (SP-0016 T8).
    New-FileDoDirectory -Path "$stage\icons"
    Copy-BuildFile "$root\assets\menu-icons" '*.ico' "$stage\icons"
    # The in-app help: pages in every language, their pictures and the help map (SP-0168).
    Copy-FileDoItem -Source "$root\docs\help" -Destination "$stage\help" -Replace -Permanent

    # Publish loose self-contained .NET 10 win-x64 runtime files for the MSI, keeping only the
    # 5 shipped languages (en;ru;uk;de;fr) and moving filedo_win.exe to $stage to avoid duplicates.
    $guiRuntimeDir = "$env:TEMP\filedo_gui_runtime_$([guid]::NewGuid().ToString('N').Substring(0,8))"
    $dotnet = Get-Command dotnet -ErrorAction SilentlyContinue
    if (-not $dotnet) {
        Write-Host "No installer this run: .NET SDK (dotnet) not found for loose WPF runtime." -ForegroundColor Yellow
        if ($installerNeeded) { Exit-Gate 2 "installer: dotnet SDK not found" }
        return
    }
    New-FileDoDirectory -Path $guiRuntimeDir
    $looseOut = & $dotnet.Source publish "$root\filedo_wpf\FileDOWpf.vbproj" `
        -c Release -r win-x64 --self-contained true `
        --configfile "$root\filedo_wpf\nuget.config" `
        -p:PublishSingleFile=false `
        "-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr" `
        -p:DebugType=None -p:DebugSymbols=false `
        "-p:BuildStamp=$version" "-p:AssemblyVersion=$peVersion" `
        -o $guiRuntimeDir 2>&1
    if ($LASTEXITCODE -ne 0) {
        Write-Host " FAILED: dotnet loose publish exit $LASTEXITCODE"
        $looseOut | ForEach-Object { Write-Host "  $_" }
        Exit-Gate 1 'installer: gui loose publish'
    }
    foreach ($pdb in @(Get-FileDoListing -Path $guiRuntimeDir -Name '*.pdb' -Recurse)) { Remove-FileDoItem -Path $pdb -Permanent -IgnoreErrors }
    $badSatellites = @(Get-FileDoListing -Path $guiRuntimeDir -Type dir | ForEach-Object { Split-Path $_ -Leaf } | Where-Object { $_ -notin @('en','ru','uk','de','fr') })
    if ($badSatellites.Count -gt 0) {
        Write-Host " FAILED: unexpected satellite folders in loose publish: $($badSatellites -join ', ')" -ForegroundColor Red
        Exit-Gate 1 'installer: unexpected satellite locales'
    }
    $absentRuntime = @(Get-FileDoMissingPath -Path @('filedo_win.exe', 'filedo_win.dll', 'coreclr.dll' | ForEach-Object { Join-Path $guiRuntimeDir $_ }))
    if ($absentRuntime.Count) {
        $reqRuntime = Split-Path $absentRuntime[0] -Leaf
        Write-Host " FAILED: loose publish missing $reqRuntime" -ForegroundColor Red
        Exit-Gate 1 "installer: missing $reqRuntime"
    }
    Move-FileDoItem -Source (Join-Path $guiRuntimeDir 'filedo_win.exe') -Destination "$stage\filedo_win.exe" -Replace -Permanent

    # Every file the wxs names must be in the stage, or wix reports it one at
    # a time. Saying so here names them all at once.
    $required = @("filedo.exe", "filedo_win.exe", "filedo_check.exe",
                  "filedo_fill.exe", "filedo_test.exe", "filedo_commander.exe", "FileDOShell.dll", "schemes", "fms-share-worker\fms-share-worker.exe", "fms-share-worker\fms-share-worker.exe.sha256", "FileDO.ico", "LICENSE", "THIRD-PARTY-NOTICES.txt", "README.md",
                  "filedo_cd.bat", "filedo_clean.bat", "filedo_fill.bat", "filedo_speed.bat", "filedo_test.bat",
                  "icons\action.secure.ico", "icons\action.unsecure.ico", "icons\action.wipe.ico",
                  "icons\action.verify.ico", "icons\app.info.ico", "icons\content.secret-file.ico",
                  "icons\content.disk-container.ico", "icons\app.disk-manager.ico", "icons\nav.open-external.ico",
                  "help\help-map.json", "help\help.css", "help\uikit\sza-uikit.css", "help\uikit\sza-uikit.js", "help\en\index.html")
    $missing = @(Get-FileDoMissingPath -Path @($required | ForEach-Object { "$stage\$_" }) | ForEach-Object { $_.Substring($stage.Length + 1) })
    if ($missing) {
        Write-Host "No installer this run: the stage is missing $($missing -join ', ')." -ForegroundColor Yellow
        Write-Host "(-SkipGui does not rebuild filedo_win.exe; the stage then carries"
        Write-Host " whatever dist\bin\ already holds, and here it holds nothing.)"
        if ($installerNeeded) { Exit-Gate 2 "installer: the stage is missing $($missing -join ', ')" }
        return
    }

    # FILEDO-1011: the index service never reaches a package. The staged folder is checked before the MSI is built from it.
    & "$root\packaging\check-no-filedoserv.ps1" -Path $stage
    if ($LASTEXITCODE -ne 0) { Exit-Gate 1 "service-excluded: the index service is in the stage ($stage)" }

    # FILEDO-0880: pack and verify the unsigned desktop sparse MSIX alongside FileDOShell.dll
    # (kept in $stage for the MSI; not written to dist\bin or the portable ZIP).
    $sdkBin = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits\10\bin'
    $hasMakeAppx = (Test-FileDoPath -Path $sdkBin -PathType Container) -and [bool](
        Get-FileDoListing -Path $sdkBin -Type dir |
            Where-Object { (Split-Path $_ -Leaf) -match '^10\.\d+\.\d+\.\d+$' -and (Test-FileDoPath -Path (Join-Path $_ 'x64\makeappx.exe') -PathType Leaf) } |
            Select-Object -First 1)
    if (-not $hasMakeAppx) {
        Write-Host "Packing FileDOShellSparse.msix... NOT BUILT: Windows SDK (makeappx.exe) not found" -ForegroundColor Yellow
        if ($installerNeeded) { Exit-Gate 2 'installer: no makeappx.exe found' }
    } else {
        Write-Host "Packing FileDOShellSparse.msix..." -NoNewline
        try {
            & "$root\packaging\wix\build-sparse-msix.ps1" `
                -ProductVersion $productVersion `
                -OutPath (Join-Path $stage 'FileDOShellSparse.msix') | Out-Null
            Write-Host " OK"
        } catch {
            Write-Host " FAILED"
            Write-Host $_.Exception.Message
            Exit-Gate 1 'installer: sparse msix'
        }
    }

    # FILEDO-0567: the per-user install record (SIBLING-INVOCATION rule 1) carries the exe's own version
    # and the commands manifest's cliVersion; the wxs refuses to build without both defines.
    $manifestVersion = [string]((Get-Content -Raw -Encoding UTF8 "$root\docs\cli-commands.json" | ConvertFrom-Json).cliVersion)
    if ([string]::IsNullOrWhiteSpace($manifestVersion)) { Exit-Gate 1 'installer: docs\cli-commands.json has no cliVersion' }

    $msiPath = "$dist\FileDO-$version-windows-x64.msi"
    Write-Host "wix build -> $msiPath ..." -NoNewline
    $wixOut = & wix build "$root\packaging\wix\FileDO.wxs" `
        -arch x64 `
        -ext WixToolset.UI.wixext `
        -ext WixToolset.Util.wixext `
        -d "ProductVersion=$productVersion" `
        -d "AppVersion=$version" `
        -d "ManifestVersion=$manifestVersion" `
        -d "StageDir=$stage" `
        -d "GuiRuntimeDir=$guiRuntimeDir" `
        -d "IconFile=$root\assets\icon.ico" `
        -d "LicenseRtf=$root\packaging\wix\License.rtf" `
        -d "BannerBmp=$root\packaging\wix\banner.bmp" `
        -d "DialogBmp=$root\packaging\wix\dialog.bmp" `
        -loc "$root\packaging\wix\FileDO.en-us.wxl" `
        -pdbtype none `
        -o $msiPath 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        Write-Host " FAILED"
        Write-Host $wixOut
        Exit-Gate 1 'installer: msi'
    }
    Write-Host " OK"
    Write-Host "  SHA256: $(Get-FileDoSha256 -Path $msiPath -Upper)"

    # ---- The setup EXE -----------------------------------------------------
    # A Burn bundle carrying that MSI. This is the artifact a person downloads:
    # one file, double-clickable, and the one an unsigned .msi download often
    # cannot be. Its UI is the MSI's own feature tree, so there is no second
    # wizard to keep in step with the first.
    $setupPath = "$dist\FileDO-$version-setup.exe"
    Write-Host "wix build -> $setupPath ..." -NoNewline
    $burnOut = & wix build "$root\packaging\wix\FileDO-bundle.wxs" `
        -arch x64 `
        -ext WixToolset.BootstrapperApplications.wixext `
        -d "ProductVersion=$productVersion" `
        -d "MsiFile=$msiPath" `
        -d "IconFile=$root\assets\icon.ico" `
        -d "LicenseRtf=$root\packaging\wix\License.rtf" `
        -pdbtype none `
        -o $setupPath 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        Write-Host " FAILED"
        Write-Host $burnOut
        Exit-Gate 1 'installer: setup exe'
    }
    Write-Host " OK"
    Write-Host "  SHA256: $(Get-FileDoSha256 -Path $setupPath -Upper)"

    # The staged payload is 40 MB of copies of files that are already in
    # dist\bin\, and it has done its job the moment the EXE is built.
    # Leaving it next to the two artifacts is what makes a person ask which of
    # the three things in dist\ is the installer.
    Remove-FileDoItem -Path $stage -Permanent -IgnoreErrors
    Remove-FileDoItem -Path $guiRuntimeDir -Permanent -IgnoreErrors

    # PACKAGE-VERSIONING P5 / W4 (SP-0171 W7): the version the two files really carry, read back from the
    # files wix just wrote and compared with the one the stamp maps to. $productVersion was only ever an
    # argument to wix; a package or bundle that came out with another one would upgrade wrongly (Windows
    # Installer compares three fields) and nothing else in this script would notice. A mismatch is a
    # defect (exit 1), a file that cannot be read is "could not verify" (exit 2). Under -Test the gate's
    # own verdict line stays the last line either way.
    $readBack = Test-InstallerVersions $productVersion $msiPath $setupPath
    if ($readBack.Code -eq 0) {
        Write-Host "installer-version ${version}: PASS (the MSI and the setup EXE carry $productVersion)" -ForegroundColor Green
    } else {
        $readBackReasons = @($readBack.Problems) + @($readBack.Unverified)
        foreach ($reason in $readBackReasons) { Write-Host "  $reason" -ForegroundColor Yellow }
        if ($readBack.Code -eq 1) {
            Write-Host "installer-version ${version}: FAIL ($($readBackReasons.Count) problem(s))" -ForegroundColor Red
        } else {
            Write-Host "installer-version ${version}: COULD NOT VERIFY ($($readBack.Unverified -join '; '))" -ForegroundColor Yellow
        }
        if ($Test) { Write-GateVerdict $readBack.Code @('installer-version') $readBack.Unverified $gateRan $gateSkipped }
        exit $readBack.Code
    }

    Write-Host ""
    Write-Host "Install it:"
    Write-Host "  `"$setupPath`"                      # the wizard, feature checkboxes and all"
    Write-Host "  `"$setupPath`" /quiet               # no questions, every feature"
    Write-Host "  msiexec /i `"$msiPath`" /qn ADDLOCAL=Main   # the package alone, no integration"
    Write-Host "Remove it:"
    Write-Host "  `"$setupPath`" /uninstall"
}

if ($buildInstaller -and $wixPresent) {
    Build-FileDOInstaller
    # Standalone service MSI (separate GitHub Release asset; never in dist\bin, dist\FileDO, or -DeployTo).
    $dist = "$root\dist"
    New-FileDoDirectory -Path $dist
    foreach ($stale in @(Get-FileDoListing -Path $dist -Name 'FileDOServ-*' |
                         Where-Object { (Split-Path $_ -Leaf) -notlike "FileDOServ-$version*" })) {
        try {
            Remove-FileDoItem -Path $stale -Permanent
        } catch {
            Write-Host "  kept $(Split-Path $stale -Leaf) - in use (an installer from that build is open)." -ForegroundColor Yellow
        }
    }
    $servMsiPath = "$dist\FileDOServ-$version-x64.msi"
    Write-Host "FileDOServ-$version-x64.msi -> $dist"
    & "$root\scripts\build-filedoserv-installer.ps1" -Version $version -OutDir $dist
    if ($LASTEXITCODE -ne 0) { Exit-Gate 1 'installer: filedoserv msi' }
    if (Test-FileDoPath -Path $servMsiPath -PathType Leaf) {
        Write-Host "  SHA256: $(Get-FileDoSha256 -Path $servMsiPath -Upper)"
    }
}

# The build is done and its installer is built: record it before -Install and -Commit, so a -Commit carries the ledger.
Write-BuildLedger

# ---- Optional install (-Install) -------------------------------------------
# Runs the setup EXE just built. This is the one thing in this script that
# changes the machine it runs on, which is why it needs its own switch: a
# build that silently installed itself would be a build nobody could run
# twice in a row without thinking about it.
#
# It starts the EXE with its window, so Windows asks for elevation the normal
# way and the feature checkboxes are there to be seen. Burn's exit codes are
# MSI's: 0 is done, 3010 is done-and-wants-a-restart, 1602 is the user
# cancelling - which is an answer, not a defect, so it is not exit 1 here.
if ($Install) {
    Write-Host ""
    Write-Host "== Install =="
    $setupPath = "$root\dist\FileDO-$version-setup.exe"
    if (-not (Test-FileDoPath -Path $setupPath)) {
        Write-Host "Cannot verify: $setupPath was not built." -ForegroundColor Yellow
        Exit-Gate 2 'install: no setup EXE'
    }
    Write-Host "Starting $setupPath ..."
    Write-Host "(Windows will ask for elevation; the installer's own window follows.)"
    $proc = Start-Process -FilePath $setupPath -PassThru -Wait
    switch ($proc.ExitCode) {
        0     { Write-Host "Installed. `"filedo`" works in a NEW console - PATH is read at start." }
        3010  { Write-Host "Installed. Windows wants a restart to finish (exit 3010)." }
        1602  { Write-Host "Cancelled by the user (exit 1602). Nothing was installed." -ForegroundColor Yellow }
        1603  { Write-Host "The installer failed (exit 1603). Run it by hand to see the message:" -ForegroundColor Yellow
                Write-Host "  `"$setupPath`" /log `"$root\dist\install.log`""
                Exit-Gate 1 'install: exit 1603' }
        default { Write-Host "The installer ended with exit code $($proc.ExitCode)." -ForegroundColor Yellow
                  Exit-Gate 1 "install: exit $($proc.ExitCode)" }
    }
}

# ---- Optional commit (-Commit "msg") ----------------------------------------
# Reached only if every build succeeded AND the test gate passed (the early
# `exit 1`s above guarantee that). Stages and commits; never tags, never pushes.
if ($Commit) {
    Write-Host ""
    Write-Host "== Commit =="
    Push-Location $root
    try {
        # `git symbolic-ref -q` answers a detached HEAD with exit 1 and no output; the
        # output is what is read here.
        if ($null -eq (git symbolic-ref -q HEAD)) {
            Write-Host "Refusing to commit: detached HEAD."; Exit-Gate 1 'commit: detached HEAD'
        }
        Invoke-Checked 'git add -A' { git add -A } | Out-Null
        $staged = Invoke-Checked 'git diff --cached' { git diff --cached --name-only }
        if (-not $staged) {
            Write-Host "Nothing to commit - working tree clean."
        } else {
            Invoke-Checked 'git commit' { git commit -m $Commit }
            Write-Host "Committed: $Commit"
            Write-Host "(Not pushed, not tagged. Use release.ps1 to publish.)"
        }
    } finally {
        Pop-Location
    }
}

# ---- Optional local deploy (-DeployTo / FILEDO_DEPLOY_DIR) -----------------
# Last, because only now has everything that was asked for passed: the build, the
# gate (-Test), the installer, the install (-Install). It was the first thing
# after the build once, and a build that then failed its gate had already
# overwritten the developer's working tools (REL-07). Only the programs travel -
# the executables, the .bat helpers and the GUI's .config; never a log, a
# history.json or anything else a run leaves in dist\bin\.

# Copies one program into the deploy folder, also over a running one (FILEDO-1479):
# Windows refuses to overwrite a running exe but allows renaming it on the same
# volume, so the old copy is moved into _replaced\ and put back if the new one
# still does not land. Returns $true when the old copy had to be moved aside.
function Copy-DeployFile {
    param([string]$Source, [string]$Folder)
    $target = Join-Path $Folder (Split-Path -Leaf $Source)
    try {
        Copy-Item -LiteralPath $Source -Destination $target -Force -ErrorAction Stop
        return $false
    }
    catch {
        if (-not (Test-Path -LiteralPath $target -PathType Leaf)) { throw }
        $asideDir = Join-Path $Folder '_replaced'
        New-Item -ItemType Directory -Path $asideDir -Force -ErrorAction Stop | Out-Null
        $aside = Join-Path $asideDir "$(Split-Path -Leaf $Source).$(Get-Date -Format 'yyMMddHHmmssfff')"
        Move-Item -LiteralPath $target -Destination $aside -ErrorAction Stop
        try { Copy-Item -LiteralPath $Source -Destination $target -Force -ErrorAction Stop }
        catch {
            Move-Item -LiteralPath $aside -Destination $target -Force
            throw
        }
        return $true
    }
}

# Read-only ACL check (FILEDO-1678): warns when the deploy folder or any parent
# grants write or modify rights to accounts other than the current user, SYSTEM,
# TrustedInstaller, or Administrators. Never changes rights and never fails the build.
function Get-DeployAclWarnings {
    param([Parameter(Mandatory)][string]$Folder)
    $warnings = [System.Collections.Generic.List[string]]::new()
    $writeMask = [System.Security.AccessControl.FileSystemRights]::Write -bor
        [System.Security.AccessControl.FileSystemRights]::Modify -bor
        [System.Security.AccessControl.FileSystemRights]::FullControl -bor
        [System.Security.AccessControl.FileSystemRights]::WriteData -bor
        [System.Security.AccessControl.FileSystemRights]::AppendData -bor
        [System.Security.AccessControl.FileSystemRights]::DeleteSubdirectoriesAndFiles -bor
        [System.Security.AccessControl.FileSystemRights]::Delete -bor
        [System.Security.AccessControl.FileSystemRights]::ChangePermissions -bor
        [System.Security.AccessControl.FileSystemRights]::TakeOwnership
    $allowedSids = @(
        'S-1-5-18',     # SYSTEM
        'S-1-5-32-544', # Administrators
        'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464' # TrustedInstaller
    )
    $currentUserSid = try { [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value } catch { '' }
    if ($currentUserSid) { $allowedSids += $currentUserSid }
    $dir = [System.IO.Path]::GetFullPath($Folder)
    $seen = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
    while ($dir) {
        try {
            $acl = Get-Acl -LiteralPath $dir -ErrorAction Stop
        } catch {
            $parent = Split-Path -Path $dir -Parent
            if (-not $parent -or $parent -eq $dir) { break }
            $dir = $parent
            continue
        }
        foreach ($rule in $acl.Access) {
            if ($rule.AccessControlType -ne [System.Security.AccessControl.AccessControlType]::Allow) { continue }
            if (($rule.FileSystemRights -band $writeMask) -eq 0) { continue }
            $sidValue = ''
            try {
                $sidValue = $rule.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value
            } catch { }
            if ($sidValue -and ($allowedSids -contains $sidValue)) { continue }
            if ($sidValue -eq 'S-1-3-0') { continue } # CREATOR OWNER
            $principal = $rule.IdentityReference.Value
            $key = "$dir|$principal"
            if ($seen.Add($key)) {
                $warnings.Add("Warning: deploy folder or parent '$dir' grants write/modify rights to '$principal'.")
            }
        }
        $parent = Split-Path -Path $dir -Parent
        if (-not $parent -or $parent -eq $dir) { break }
        $dir = $parent
    }
    return @($warnings)
}

if ($DeployTo) {
    Write-Host ""
    if (-not (Test-FileDoPath -Path $DeployTo -PathType Container)) {
        Write-Host "Deploy skipped: $DeployTo is not a folder (from -DeployTo or FILEDO_DEPLOY_DIR)." -ForegroundColor Yellow
    } else {
        $deployFiles = @(@(Get-FileDoListing -Path $out -Name '*.exe') + @(Get-FileDoListing -Path "$root\scripts\bat" -Name '*.bat') |
            ForEach-Object { [IO.FileInfo]$_ })
        Write-Host "Deploying $($deployFiles.Count) files to $DeployTo ..." -NoNewline
        $deployFailed = @()
        $deployReplaced = @()
        # Old copies from earlier deploys go once nothing runs them; a running one
        # refuses deletion and waits for the next deploy.
        Get-ChildItem -LiteralPath (Join-Path $DeployTo '_replaced') -File -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
        foreach ($deployFile in $deployFiles) {
            try {
                if (Copy-DeployFile -Source $deployFile.FullName -Folder $DeployTo) { $deployReplaced += $deployFile.Name }
            }
            catch { $deployFailed += $deployFile.Name }
        }
        # FileDO Commander's colour schemes travel with it (FILEDO-0508).
        if (Test-FileDoPath -Path "$out\schemes" -PathType Container) {
            try { Copy-Item -LiteralPath "$out\schemes" -Destination $DeployTo -Recurse -Force }
            catch { $deployFailed += 'schemes' }
        }
        # FILEDO-1534: and Commander's starter column add-on manifests.
        if (Test-FileDoPath -Path "$out\addons" -PathType Container) {
            try { Copy-Item -LiteralPath "$out\addons" -Destination $DeployTo -Recurse -Force }
            catch { $deployFailed += 'addons' }
        }
        if (Test-FileDoPath -Path "$out\fms-share-worker" -PathType Container) {
            try { Copy-Item -LiteralPath "$out\fms-share-worker" -Destination $DeployTo -Recurse -Force }
            catch { $deployFailed += 'fms-share-worker' }
        }
        if ($deployFailed.Count -eq 0) {
            Write-Host " OK"
        } else {
            Write-Host " PARTIAL" -ForegroundColor Yellow
            Write-Host "  Not copied (in use?): $($deployFailed -join ', ')" -ForegroundColor Yellow
        }
        if ($deployReplaced.Count -gt 0) {
            Write-Host "  Replaced while running (old copy in _replaced\; restart to pick up the new one): $($deployReplaced -join ', ')"
        }
        foreach ($aclWarning in @(Get-DeployAclWarnings -Folder $DeployTo)) {
            Write-Host "  $aclWarning" -ForegroundColor Yellow
        }
    }
}

# ---- What this run produced -------------------------------------------------
Write-BuildSummary
if ($Test) {
    # CHECK-VERDICT rule 5: the gate's machine-readable conclusion is last.
    Write-GateVerdict 0 @() @() $gateRan $gateSkipped
}
# Every failure path above exits on its own. Without this line the script's exit
# code is whatever the last native command left in $LASTEXITCODE - `go vet`,
# which exits 1 on the accepted baseline debt - and a passing gate reads as 1.
exit 0
} catch {
    # A terminating error nobody expected proves nothing - exit 2 with the reason, never a
    # stale $LASTEXITCODE that reads as a pass to the caller (release.ps1 runs this in-process).
    Write-Host "Cannot verify: unexpected error at line $($_.InvocationInfo.ScriptLineNumber): $($_.Exception.Message)" -ForegroundColor Yellow
    Exit-Gate 2 "unexpected error: $($_.Exception.Message)"
} finally {
    # Every exit above leaves through here: the caller gets back its own directory and
    # Go environment (this script may run inside release.ps1's process).
    foreach ($k in @($savedGoEnv.Keys)) { [Environment]::SetEnvironmentVariable($k, $savedGoEnv[$k], 'Process') }
    Pop-Location
}
