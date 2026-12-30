#Requires -Version 7.0
<#
.SYNOPSIS
  STAGING suite of FileDO Commander: load of every task type through FileDO exactly as Commander hands it over,
  the live window across languages, looks and key schemes, a sweep of every action, leak and lifecycle loops,
  and a findings report that maps every past defect to the checks that detect it.

.DESCRIPTION
  Runs on the stage machine (tests/run-commander-stage.ps1 pushes it with the built programs), never on the owner's
  desktop: it opens windows, presses keys and changes the user's regional format and FileDO's language and look.

  Phases (-Phase, several allowed; 'all' = selftests engine live sweep leaks lifecycle jobs report):
    setup      elevated: the network share for the UNC check and long paths for the long-path check
    selftests  both programs' --selftest under every culture of the inventory; their rows feed the report
    engine     every RunKind and planner verb under load in Commander's own command shapes (--items-from lists,
               chain files with --events/--stop-file, the archive shapes), verified, undone, run in parallel,
               stopped by the stop file; the per-file overhead ratio and temporary-file leaks
    live       the window across the inventory's liveMatrix: startup, memory, arguments, panels, crumbs, tabs,
               F-key bar, menus, marks, sorting, jobs from the window with UI latency, undo, self-nesting, UNC delete,
               first start, follow-windows, text lints
    sweep      every keyed action and every main-menu item in every combination: no crash, no hang, no error-log
               line, dark title bars in dark looks, no raw key, no English in other languages
    leaks      handle/GDI/USER/private-memory growth over navigation and scrolling loops
    lifecycle  start/close cycles of both programs; session logs stay bounded
    jobs       Commander's jobs (commander-stage-jobs.ps1): phases jobs-many, jobs-ui, jobs-lists, jobs-jobs,
               jobs-tools, jobs-updates (elevated), jobs-pkgmgr, jobs-disk (elevated) and jobs-headless; 'jobs'
               means all nine; -JobHostDll is this build's filedo_win.dll for the disk-drop rows
    dpi        the context menu at the cursor at 150 % (run-commander-stage switches the stage scale)
    installer  elevated: install with and without Commander, uninstall
    report     merges the results of every phase into stage-results.json and findings.json/findings.md; -StaticFile
               is the host's check-commander-stage-coverage.ps1 -Json answer, which judges the static: detectors
               (without it they report NOT-RUN and their findings INCOMPLETE)

  Every check is recorded with Add-StageResult '<id>'; tests/check-commander-stage-coverage.ps1 holds this file to
  tests/commander-stage-inventory.json (each RunKind, planner verb and regression detector has its id here).
  The suite judges FileDO only through FileDO: no .NET or PowerShell substitute for an archive, attribute or date.
  The owner's rule: no I/O speed measurements on the stage; thresholds are ratios and hang limits.

  -SelfTest checks the suite's own parsing and lints without a window (under 5 seconds, safe anywhere).

  Exit codes: 0 PASS, 1 FAIL, 2 COULD NOT VERIFY (programs or inputs missing).
#>
[CmdletBinding()]
param(
    [string]$BinDir = '.\bin',
    [string]$OutDir = '.\out',
    [string]$WorkRoot = 'C:\FdStage',
    [string]$InventoryPath,
    [string]$SourcesDir,
    [string]$InstallerExe = '',
    [string]$PrevInstallerExe = '',
    [string]$MsiPath = '',
    [string]$PrevMsiPath = '',
    [string[]]$Phase = @('all'),
    [string]$StaticFile = '',
    [string]$JobHostDll = '',
    # one value for all stage calls of a run: a different stamp in OutDir means an older run's files, cleared
    [string]$RunStamp = '',
    [switch]$Quick,
    # the sweep phase without its key half (to look at one menu finding)
    [switch]$SweepMenusOnly,
    [switch]$SelfTest
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Continue'
$global:LASTEXITCODE = 0

if (-not $InventoryPath) { $InventoryPath = Join-Path $PSScriptRoot 'commander-stage-inventory.json' }
if (-not $SourcesDir) {
    $SourcesDir = Join-Path (Split-Path $PSScriptRoot -Parent) 'filedo_commander'
    if (-not (Test-Path -LiteralPath (Join-Path $SourcesDir 'KeySchemes.vb'))) { $SourcesDir = Join-Path $PSScriptRoot 'sources' }
}
. (Join-Path $PSScriptRoot 'commander-stage-lib.ps1')
. (Join-Path $PSScriptRoot 'commander-stage-jobs.ps1')

$script:Inv = $null
try { $script:Inv = Get-Content -LiteralPath $InventoryPath -Raw | ConvertFrom-Json } catch {
    Write-Host "commander-stage: COULD NOT VERIFY (inventory unreadable: $($_.Exception.Message))" -ForegroundColor Yellow
    exit 2
}
$Limits = $script:Inv.thresholds
$script:Static = $null
if ($StaticFile -and -not $SelfTest) {
    try { $script:Static = Get-Content -LiteralPath $StaticFile -Raw -Encoding UTF8 | ConvertFrom-Json } catch { Write-Host "commander-stage: static gate answer unreadable ($StaticFile): $($_.Exception.Message)" -ForegroundColor Yellow }
}

# ============================================================================================================
# Results
# ============================================================================================================

$script:PhaseName = 'preflight'
$script:ComboName = ''
$script:Session = [System.Collections.Generic.List[object]]::new()
$script:ResultsFile = $null

# One check result. The id is the contract with the inventory; a check may be recorded several times (per
# combination); the report folds them (any FAIL fails the id).
function Add-StageResult {
    param(
        [Parameter(Mandatory, Position = 0)][string]$Id,
        [Parameter(Position = 1)][object]$Ok = $null,
        [Parameter(Position = 2)][string]$Detail = '',
        [long]$Ms = 0,
        [ValidateSet('', 'PASS', 'FAIL', 'SKIP', 'BLOCKED')][string]$Status = ''
    )
    $st = if ($Status) { $Status } elseif ([bool]$Ok) { 'PASS' } else { 'FAIL' }
    $row = [ordered]@{ id = $Id; status = $st; phase = $script:PhaseName; combo = $script:ComboName; ms = $Ms; detail = $Detail; at = (Get-Date -Format 'o') }
    $script:Session.Add([pscustomobject]$row)
    if ($script:ResultsFile) { Add-Content -LiteralPath $script:ResultsFile -Value ($row | ConvertTo-Json -Compress -Depth 4) -Encoding UTF8 }
    $color = switch ($st) { 'PASS' { 'Green' } 'SKIP' { 'Yellow' } 'BLOCKED' { 'Yellow' } default { 'Red' } }
    $combo = if ($script:ComboName) { " [$($script:ComboName)]" } else { '' }
    $d = if ($Detail.Length -gt 300) { $Detail.Substring(0, 300) + '..' } else { $Detail }
    Write-Host ("  [{0}] {1}{2}{3}{4}" -f $st, $Id, $combo, $(if ($Ms) { " ($Ms ms)" } else { '' }), $(if ($d) { " - $d" } else { '' })) -ForegroundColor $color
}

function Write-StageLog([string]$Message) {
    $line = "$(Get-Date -Format 'HH:mm:ss') $Message"
    Write-Host $line
    if ($script:OutRoot) { Add-Content -LiteralPath (Join-Path $script:OutRoot 'stage-log.txt') -Value $line -Encoding UTF8 }
}

# ============================================================================================================
# Findings report (also exercised by -SelfTest)
# ============================================================================================================

# Folds result rows to one status per id: FAIL beats PASS beats BLOCKED beats SKIP.
function Get-StageFolded($Rows) {
    $byId = [ordered]@{}
    foreach ($r in $Rows) {
        if (-not $byId.Contains($r.id)) { $byId[$r.id] = [System.Collections.Generic.List[object]]::new() }
        $byId[$r.id].Add($r)
    }
    $out = [ordered]@{}
    foreach ($id in $byId.Keys) {
        $st = @($byId[$id] | ForEach-Object { $_.status })
        $s = if ($st -contains 'FAIL') { 'FAIL' } elseif ($st -contains 'PASS') { 'PASS' } elseif ($st -contains 'BLOCKED') { 'BLOCKED' } else { 'SKIP' }
        $out[$id] = [pscustomobject]@{ Status = $s; Rows = $byId[$id].ToArray() }
    }
    return $out
}

# Status of one detector: stage ids from the results, selftest rows from both programs' logs, static guards on
# the host (check-commander-stage-coverage.ps1).
function Get-StageDetectorStatus([string]$Detector, $Folded, $SelftestRows, [bool]$SelftestsRan) {
    if ($Detector -match '^stage:(.+)$') {
        $id = $Matches[1]
        if ($Folded.Contains($id)) { return [pscustomobject]@{ Status = $Folded[$id].Status; Detail = (@($Folded[$id].Rows | Where-Object { $_.status -eq $Folded[$id].Status } | Select-Object -First 2 | ForEach-Object { ($(if ($_.combo) { "[$($_.combo)] " } else { '' })) + $_.detail }) -join ' | ') } }
        return [pscustomobject]@{ Status = 'NOT-RUN'; Detail = 'no result recorded' }
    }
    if ($Detector -match '^static:(.+)$') {
        # the host's coverage gate (-StaticFile): a guard fails while one of its lines is reported; SG-ORPHANS while
        # any action is reachable from nowhere, the shrink-only baseline included
        $guard = $Matches[1]
        if (-not $script:Static) { return [pscustomobject]@{ Status = 'NOT-RUN'; Detail = 'static gate answer not handed over (-StaticFile, run-commander-stage.ps1 does it)' } }
        $lines = @(@($script:Static.regressionFindings) + @($script:Static.coverageFailures) | Where-Object { "$_".StartsWith("${guard}:") -or "$_".Contains("($guard)") })
        if ($guard -eq 'SG-ORPHANS' -and @($script:Static.orphanActions).Count) { $lines += "SG-ORPHANS: $(@($script:Static.orphanActions).Count) action(s) reachable by no key and no menu: $((@($script:Static.orphanActions) | Select-Object -First 8) -join ', ')" }
        if ($lines.Count) { return [pscustomobject]@{ Status = 'FAIL'; Detail = "$($lines.Count) line(s): $((@($lines) | Select-Object -First 3) -join ' | ')" } }
        return [pscustomobject]@{ Status = 'PASS'; Detail = "no $guard line in the host gate ($($script:Static.tier) tier)" }
    }
    $prog = $null; $pattern = $null
    if ($Detector -match '^selftest:(.+)$') { $pattern = '^' + [regex]::Escape($Matches[1]) + '$' }
    elseif ($Detector -match '^row:(commander|win):(.+)$') { $prog = $Matches[1]; $pattern = $Matches[2] }
    else { return [pscustomobject]@{ Status = 'UNKNOWN'; Detail = "detector kind not known: $Detector" } }
    if (-not $SelftestsRan) { return [pscustomobject]@{ Status = 'NOT-RUN'; Detail = 'selftests phase not run' } }
    $rows = @($SelftestRows | Where-Object { (-not $prog -or $_.prog -eq $prog) -and $_.name -match $pattern })
    if ($rows.Count -eq 0) { return [pscustomobject]@{ Status = 'MISSING'; Detail = 'no selftest row of that name yet (its ticket adds it)' } }
    $bad = @($rows | Where-Object { $_.status -ne 'PASS' })
    if ($bad.Count) { return [pscustomobject]@{ Status = 'FAIL'; Detail = (@($bad | Select-Object -First 3 | ForEach-Object { "$($_.prog)/$($_.culture): $($_.name)" }) -join '; ') } }
    return [pscustomobject]@{ Status = 'PASS'; Detail = "$($rows.Count) row(s) pass" }
}

# The rows of one selftest: those of its log, and those only its output has - the phase harnesses of filedo_win print
# their rows and leave one harness:phaseN line in the log (FILEDO-0972).
function Get-SelftestRows([string]$Log, [string]$Printed) {
    $inLog = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($source in @($Log, $Printed)) {
        $names = [System.Collections.Generic.List[string]]::new()
        foreach ($line in ($source -split "`r?`n")) {
            if ($line -notmatch '^\s*(PASS|FAIL|SKIP)\s+(\S+)') { continue }
            $status = $Matches[1]; $name = $Matches[2]
            if ($inLog.Contains($name)) { continue }
            $names.Add($name)
            [pscustomobject]@{ name = $name; status = $status }
        }
        foreach ($n in $names) { [void]$inLog.Add($n) }
    }
}

function Get-StageFindings($Inventory, $Folded, $SelftestRows, [bool]$SelftestsRan) {
    $list = foreach ($r in @($Inventory.regressions)) {
        $dets = foreach ($d in @($r.detectors)) {
            $s = Get-StageDetectorStatus ([string]$d) $Folded $SelftestRows $SelftestsRan
            [pscustomobject]@{ detector = [string]$d; status = $s.Status; detail = $s.Detail }
        }
        $st = @($dets | ForEach-Object { $_.status })
        $verdict = if ($st -contains 'FAIL') { 'DETECTED' }
        elseif (@($st | Where-Object { $_ -ne 'PASS' }).Count -eq 0) { 'CLEAN' }
        else { 'INCOMPLETE' }
        [pscustomobject]@{ id = [string]$r.id; ticket = [string]$r.ticket; summary = [string]$r.summary; verdict = $verdict; detectors = @($dets) }
    }
    return @($list)
}

# ============================================================================================================
# -SelfTest: the suite's own parts, no window, no load
# ============================================================================================================

if ($SelfTest) {
    $problems = [System.Collections.Generic.List[string]]::new()
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $me = [IO.File]::ReadAllText($PSCommandPath)
    $ids = [System.Collections.Generic.HashSet[string]]::new()
    foreach ($m in [regex]::Matches($me, 'Add-StageResult\s+(?:-Id\s+)?[''"]([a-zA-Z0-9:_.-]+)[''"]')) { [void]$ids.Add($m.Groups[1].Value) }
    foreach ($r in @($script:Inv.regressions)) { foreach ($d in @($r.detectors)) { if ("$d" -match '^stage:(.+)$' -and -not $ids.Contains($Matches[1])) { $problems.Add("regression $($r.id): stage check $($Matches[1]) has no Add-StageResult") } } }
    foreach ($k in @($script:Inv.runKinds)) { if (-not $ids.Contains("runkind:$($k.id)")) { $problems.Add("RunKind $($k.id) has no Add-StageResult 'runkind:$($k.id)'") } }
    $exempt = @($script:Inv.verbExemptions | ForEach-Object { $_.verb })
    foreach ($v in @($script:Inv.plannerVerbs)) { if ($exempt -notcontains $v -and -not $ids.Contains("verb:$v")) { $problems.Add("planner verb $v has no Add-StageResult 'verb:$v'") } }

    # the key tables the sweep presses: every chord must be typeable
    $ks = Join-Path $SourcesDir 'KeySchemes.vb'
    if (Test-Path -LiteralPath $ks) {
        $tables = Read-StageKeyTables $ks
        $bad = @($tables.Values | ForEach-Object { $_ } | Where-Object { -not (ConvertTo-StageChord $_.Chord) } | ForEach-Object { $_.Chord } | Sort-Object -Unique)
        if ($bad.Count) { $problems.Add("chords the driver cannot type: $($bad -join ', ')") }
        if (@($tables['SharedKeys']).Count -lt 20) { $problems.Add('KeySchemes.vb: SharedKeys table not read') }
        $names = Read-StageActionNames (Join-Path $SourcesDir 'ActionTexts.vb') (Join-Path $SourcesDir 'CommanderText.vb')
        if ($names['en'].Count -lt 100 -or $names['ru'].Count -lt 100) { $problems.Add("action captions not read (en=$($names['en'].Count) ru=$($names['ru'].Count))") }
        if ($names['en']['Make .bak copies'] -ne 'files.bak') { $problems.Add('caption map: "Make .bak copies" is not files.bak') }
        $acts = Read-StageActionIds (Join-Path $SourcesDir 'CommanderActions.vb')
        if ($acts.Count -lt 150) { $problems.Add("ActionRegistry.Table not read ($($acts.Count) ids)") }
    } else { $problems.Add("sources not found in $SourcesDir") }

    # text lints: known bad and known good strings
    $cases = @(
        @('82,6 G из 126 G', 'ru', 'latin-unit'), @('0 из 10000 файлах', 'ru', 'ungrouped-number'), @('cmd_menu_file', 'ru', 'raw-key'),
        @('act.files.bak', 'en', 'raw-key'), @('Show what will be taken', 'ru', 'latin-text'), @('Search again', 'de', 'english-text'),
        @('Open in FileDO Commander', 'fr', 'english-text'), @('120 G frei von 476 G', 'de', 'latin-unit'),
        @('38,5 GB frei von 126 G', 'de', 'latin-unit'), @('38,5 GB libres sur 126 GB', 'fr', 'latin-unit'), @('82,9 GB из 126 GB', 'ru', 'latin-unit')
    )
    foreach ($c in $cases) { if (-not (@(Test-StageText $c[0] $c[1]) -match ('^' + $c[2]))) { $problems.Add("lint missed $($c[2]) in '$($c[0])' ($($c[1]))") } }
    foreach ($g in @(@('FileDO Commander', 'ru'), @('Alt+F4 Выход', 'ru'), @('82,9 ГБ из 126 ГБ', 'ru'), @('10 000 файлов', 'ru'), @('F5 Kopieren', 'de'), @('item_00001.txt', 'ru'), @('C:  lokaler Datenträger  38,5 GB frei von 126 GB', 'de'), @('Открыть в doc2html', 'ru'), @('Открыть в Fast Media Sorter & Sharing', 'ru'), @('Войти в Google Диск..', 'ru'), @('Восстановить из .fd-sec', 'ru'), @('Вернуть отметку, NumpadDivide', 'ru'), @('{folder} - папка, {target} - другая, {name} - имя', 'ru'))) {
        $f = @(Test-StageText $g[0] $g[1]); if ($f.Count) { $problems.Add("lint flagged good text '$($g[0])': $($f -join '; ')") }
    }
    $order = (Get-StageNaturalOrder @('file10', 'file2', 'file1')) -join ','
    if ($order -ne 'file1,file2,file10') { $problems.Add("natural order wrong: $order") }

    # pinned-entry detector (STG-10, FILEDO-0963): must ignore clean starts and catch pin-strip Buttons, marker Text, and pinned TabItems
    $cleanEls = @(
        [pscustomobject]@{ Type = 'TabItem'; Name = 'C:\work' },
        [pscustomobject]@{ Type = 'Button'; Name = 'F5 Copy' },
        [pscustomobject]@{ Type = 'Button'; Name = 'pinned_files' },
        [pscustomobject]@{ Type = 'Text'; Name = 'Ready' }
    )
    if (@(Find-StagePinnedEntries $cleanEls).Count -ne 0) { $problems.Add('pinned detector flagged clean elements') }
    $pinCases = @(
        [pscustomobject]@{ Type = 'Button'; Name = 'docs, pinned folder' },
        [pscustomobject]@{ Type = 'Button'; Name = 'docs, закреплённая папка' },
        [pscustomobject]@{ Type = 'Button'; Name = 'docs, закріплена папка' },
        [pscustomobject]@{ Type = 'Button'; Name = 'docs, angehefteter Ordner' },
        [pscustomobject]@{ Type = 'Button'; Name = 'docs, dossier épinglé' },
        [pscustomobject]@{ Type = 'Text'; Name = '📌' },
        [pscustomobject]@{ Type = 'TabItem'; Name = '📌 docs' }
    )
    foreach ($pc in $pinCases) {
        if (@(Find-StagePinnedEntries @($pc)).Count -ne 1) { $problems.Add("pinned detector missed $($pc.Type) '$($pc.Name)'") }
    }

    # findings fold: a failing stage check and a failing selftest row are DETECTED; missing rows are INCOMPLETE
    $fakeInv = [pscustomobject]@{ regressions = @(
            [pscustomobject]@{ id = 'A'; ticket = 't'; summary = 's'; detectors = @('stage:x', 'static:SG-X') },
            [pscustomobject]@{ id = 'B'; ticket = 't'; summary = 's'; detectors = @('selftest:r.ok') },
            [pscustomobject]@{ id = 'C'; ticket = 't'; summary = 's'; detectors = @('row:win:^r\.') },
            [pscustomobject]@{ id = 'D'; ticket = 't'; summary = 's'; detectors = @('selftest:none') }) }
    $fold = Get-StageFolded @([pscustomobject]@{ id = 'x'; status = 'PASS'; combo = ''; detail = '' }, [pscustomobject]@{ id = 'x'; status = 'FAIL'; combo = 'c'; detail = 'bad' })
    $rowsFake = @([pscustomobject]@{ prog = 'commander'; culture = 'en-US'; name = 'r.ok'; status = 'PASS' }, [pscustomobject]@{ prog = 'win'; culture = 'ru-RU'; name = 'r.bad'; status = 'FAIL' })
    $fx = Get-StageFindings $fakeInv $fold $rowsFake $true
    $want = 'A=DETECTED,B=CLEAN,C=DETECTED,D=INCOMPLETE'
    $got = (@($fx | ForEach-Object { "$($_.id)=$($_.verdict)" }) -join ',')
    if ($got -ne $want) { $problems.Add("findings fold: $got, expected $want") }
    # selftest rows: the log's rows, and those only the program's output has (the phase harnesses of filedo_win)
    $got = (@(Get-SelftestRows "PASS  a.one - x`r`nFAIL  a.two - y" "  PASS  nav:tree-1 - z`nPASS  a.two - again`nFAIL  job:03b - w`nselftest: 2 passed" | ForEach-Object { "$($_.name)=$($_.status)" }) -join ',')
    if ($got -ne 'a.one=PASS,a.two=FAIL,nav:tree-1=PASS,job:03b=FAIL') { $problems.Add("selftest rows: $got") }
    # static detectors: judged by the host gate's answer; without it the finding is INCOMPLETE, never CLEAN
    $staticInv = [pscustomobject]@{ regressions = @(
            [pscustomobject]@{ id = 'S1'; ticket = 't'; summary = 's'; detectors = @('static:SG-TITLEBAR') },
            [pscustomobject]@{ id = 'S2'; ticket = 't'; summary = 's'; detectors = @('static:SG-LONGPATH') },
            [pscustomobject]@{ id = 'S3'; ticket = 't'; summary = 's'; detectors = @('static:SG-ORPHANS') }) }
    $script:Static = $null
    $got = (@(Get-StageFindings $staticInv $fold @() $true | ForEach-Object { "$($_.id)=$($_.verdict)" }) -join ',')
    if ($got -ne 'S1=INCOMPLETE,S2=INCOMPLETE,S3=INCOMPLETE') { $problems.Add("static without the host answer: $got") }
    $script:Static = [pscustomobject]@{ tier = 'release'; regressionFindings = @('SG-TITLEBAR: X.vb makes a window'); coverageFailures = @(); orphanActions = @('files.bak') }
    $got = (@(Get-StageFindings $staticInv $fold @() $true | ForEach-Object { "$($_.id)=$($_.verdict)" }) -join ',')
    if ($got -ne 'S1=DETECTED,S2=CLEAN,S3=DETECTED') { $problems.Add("static with the host answer: $got, expected S1=DETECTED,S2=CLEAN,S3=DETECTED") }
    $script:Static = $null

    $sw.Stop()
    if ($problems.Count) {
        foreach ($p in $problems) { Write-Host "  $p" -ForegroundColor Red }
        Write-Host "commander-stage-selftest: FAIL ($($problems.Count) problem(s), $($sw.ElapsedMilliseconds) ms)" -ForegroundColor Red
        exit 1
    }
    Write-Host "commander-stage-selftest: PASS (checks=$($ids.Count) runKinds=$(@($script:Inv.runKinds).Count) regressions=$(@($script:Inv.regressions).Count) $($sw.ElapsedMilliseconds) ms)" -ForegroundColor Green
    exit 0
}

# ============================================================================================================
# Preflight
# ============================================================================================================

[void][FdStage]::Aware()
$script:OutRoot = (New-Item -ItemType Directory -Force -Path $OutDir).FullName
if ($RunStamp) {
    # the stage keeps its work folder: without this, pictures and phase results of older runs join this report
    $stampFile = Join-Path $script:OutRoot 'run-stamp.txt'
    $seen = if (Test-Path -LiteralPath $stampFile) { "$(Get-Content -LiteralPath $stampFile -Raw)".Trim() } else { '' }
    if ($seen -ne $RunStamp) {
        Get-ChildItem -LiteralPath $script:OutRoot -Force | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
        Set-Content -LiteralPath $stampFile -Value $RunStamp -Encoding UTF8
    }
}
$script:ResultsFile = Join-Path $script:OutRoot 'results.jsonl'
$script:FileDo = Join-Path (Resolve-Path -LiteralPath $BinDir -ErrorAction SilentlyContinue) 'filedo.exe'
$script:CmdExe = Join-Path (Split-Path $script:FileDo -Parent) 'filedo_commander.exe'
$script:WinExe = Join-Path (Split-Path $script:FileDo -Parent) 'filedo_win.exe'
foreach ($p in @($script:FileDo, $script:CmdExe, $script:WinExe)) {
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { Write-Host "commander-stage: COULD NOT VERIFY (missing $p)" -ForegroundColor Yellow; exit 2 }
}
$script:Work = (New-Item -ItemType Directory -Force -Path $WorkRoot).FullName
$script:RunsDir = (New-Item -ItemType Directory -Force -Path (Join-Path $script:Work 'runs')).FullName
$script:SettingsRoot = (New-Item -ItemType Directory -Force -Path (Join-Path $script:Work 'settings')).FullName
$script:EngineLog = Join-Path $script:OutRoot 'engine-commands.txt'
$env:FILEDO_STATE_DIR = (New-Item -ItemType Directory -Force -Path (Join-Path $script:Work 'state')).FullName
$env:FILEDO_COMMANDER_RUNS = $script:RunsDir
$script:ErrorsLog = Join-Path $env:LOCALAPPDATA 'FileDO\Commander\filedo_commander_errors.log'
$script:ErrorsMark = if (Test-Path -LiteralPath $script:ErrorsLog) { (Get-Item -LiteralPath $script:ErrorsLog).Length } else { 0 }
$script:Scale = if ($Quick) { 10 } else { 1 }
$script:ShareName = 'FdStageShare'

$Phase = @($Phase | ForEach-Object { $_ -split '[,;\s]+' } | Where-Object { $_ })   # pwsh -File hands "a,b" as one word
$phases = if ($Phase -contains 'all') { @('selftests', 'engine', 'live', 'sweep', 'leaks', 'lifecycle', 'jobs', 'report') } else { @($Phase) }
$phases = @($phases | ForEach-Object { if ($_ -eq 'jobs') { 'jobs-many', 'jobs-ui', 'jobs-lists', 'jobs-jobs', 'jobs-tools', 'jobs-updates', 'jobs-pkgmgr', 'jobs-disk', 'jobs-headless' } else { $_ } })
Write-StageLog "commander-stage: phases=$($phases -join ',') bin=$(Split-Path $script:FileDo -Parent) work=$($script:Work) quick=$([bool]$Quick)"

# Programs of an earlier run in this session would answer the pipe with the wrong environment.
function Stop-StageFileDoProcesses {
    $sid = (Get-Process -Id $PID).SessionId
    foreach ($n in 'filedo_commander', 'filedo_win') {
        Get-Process -Name $n -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq $sid } | ForEach-Object { try { $_.Kill($true) } catch {} }
    }
    Start-Sleep -Milliseconds 500
}

# New lines of Commander's error log since the last call ('' when none).
function Get-StageNewErrors {
    if (-not (Test-Path -LiteralPath $script:ErrorsLog)) { return '' }
    $len = (Get-Item -LiteralPath $script:ErrorsLog).Length
    if ($len -le $script:ErrorsMark) { $script:ErrorsMark = $len; return '' }
    $fs = [IO.File]::Open($script:ErrorsLog, 'Open', 'Read', 'ReadWrite')
    try { [void]$fs.Seek($script:ErrorsMark, 'Begin'); $text = [IO.StreamReader]::new($fs).ReadToEnd() } finally { $fs.Dispose() }
    $script:ErrorsMark = $len
    return $text.Trim()
}

# ============================================================================================================
# Files and corpora
# ============================================================================================================

function Remove-StageTree([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return }
    try { Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction Stop; return } catch {}
    try {
        foreach ($f in [IO.Directory]::EnumerateFileSystemEntries($Path, '*', 'AllDirectories')) { try { [IO.File]::SetAttributes($f, 'Normal') } catch {} }
        [IO.Directory]::Delete($Path, $true)
    } catch { Write-StageLog "could not remove $Path : $($_.Exception.Message)" }
}

function Get-StageFileCount([string]$Dir) {
    if (-not [IO.Directory]::Exists($Dir)) { return 0 }
    $n = 0; foreach ($f in [IO.Directory]::EnumerateFiles($Dir, '*', 'AllDirectories')) { $n++ }
    return $n
}

function Write-StageList([string]$Path, [string[]]$Items) {
    [IO.Directory]::CreateDirectory((Split-Path $Path -Parent)) | Out-Null
    [IO.File]::WriteAllLines($Path, $Items, [Text.UTF8Encoding]::new($false))
    return $Path
}

function New-StageFiles([string]$Dir, [int]$Count, [string]$Pattern = 'f_{0:D5}.txt', [int]$Start = 1) {
    [IO.Directory]::CreateDirectory($Dir) | Out-Null
    for ($i = $Start; $i -lt $Start + $Count; $i++) { [IO.File]::WriteAllText((Join-Path $Dir ($Pattern -f $i)), "payload $i $Dir") }
}

function Copy-StageTree([string]$From, [string]$To) {
    foreach ($f in [IO.Directory]::EnumerateFiles($From, '*', 'AllDirectories')) {
        $rel = $f.Substring($From.TrimEnd('\').Length + 1)
        $t = Join-Path $To $rel
        [IO.Directory]::CreateDirectory((Split-Path $t -Parent)) | Out-Null
        [IO.File]::Copy($f, $t, $true)
    }
}

function New-ScenarioDir([string]$Name) {
    $d = Join-Path $script:Work "engine\$Name"
    Remove-StageTree $d
    return (New-Item -ItemType Directory -Force -Path $d).FullName
}

# The corpora every phase reads: built once per work folder (a marker file names the spec), never changed by a test.
# The suite's own folder names (work area, corpus, the stage profile) are data, not text of the program: the lint
# of other languages lets them through.
function Add-StageFolderWordsToAllow {
    # path segments only: a profile folder that is also a UI word ("Settings") must still be caught in a menu
    $names = @($script:Work -split '[\\/:]') + @($env:USERPROFILE -split '[\\/:]')
    $names += @(Get-ChildItem -LiteralPath $script:Work -Directory -Recurse -Depth 2 -ErrorAction SilentlyContinue | ForEach-Object { $_.Name })
    foreach ($n in $names) { foreach ($w in [regex]::Matches([string]$n, '[A-Za-z][A-Za-z''-]{2,}')) { if ($script:StageLatinAllow -notcontains $w.Value) { $script:StageLatinAllow += $w.Value } } }
}

function Initialize-StageCorpus {
    $root = Join-Path $script:Work 'corpus'
    $spec = "v2 scale=$($script:Scale)"
    $marker = Join-Path $root 'ready.txt'
    $c = [ordered]@{
        Root = $root
        Flat = Join-Path $root 'flat'; FlatCount = [int](10000 / $script:Scale)
        Tree = Join-Path $root 'tree'; TreeCount = [int](2000 / $script:Scale)
        Big = Join-Path $root 'big'; BigCount = [int](5000 / $script:Scale)
        Edge = Join-Path $root 'edge'; Sort = Join-Path $root 'sort'; Deep = ''; Long = ''
        Under = Join-Path $root 'underscore\left_folder_a'; Nav = Join-Path $root 'nav'; Marks = Join-Path $root 'marks'
        Left = Join-Path $root 'A_left'; Right = Join-Path $root 'B_right'; Sweep = Join-Path $root 'sweep'
    }
    # deep but under 260 characters: the crumbs overflow the panel, the path itself stays ordinary (PNL-08 apart from PNL-14)
    $deep = Join-Path $root 'deep'
    for ($i = 1; $i -le 12; $i++) { $deep = Join-Path $deep ("Глубокая папка {0:D2}" -f $i) }
    $c.Deep = $deep
    $long = Join-Path $root 'long'
    while ($long.Length -lt 300) { $long = Join-Path $long ('segment_' + ('x' * 40)) }
    $c.Long = $long
    $obj = [pscustomobject]$c
    if ((Test-Path -LiteralPath $marker) -and (Get-Content -LiteralPath $marker -Raw).Trim() -eq $spec) { Add-StageFolderWordsToAllow; return $obj }

    Write-StageLog "building the corpus ($spec)"
    Remove-StageTree $root
    [IO.Directory]::CreateDirectory($c.Flat) | Out-Null
    for ($i = 1; $i -le $c.FlatCount; $i++) {
        $n = if ($i % 50 -eq 0) { 'Документ_Україна_{0:D5}.txt' -f $i } elseif ($i % 33 -eq 0) { 'file with spaces (copy) {0:D5}.txt' -f $i } else { 'item_{0:D5}.txt' -f $i }
        [IO.File]::WriteAllText((Join-Path $c.Flat $n), "load test $i")
    }
    $k = 0
    for ($d = 1; $d -le 20; $d++) {
        for ($s = 1; $s -le 5; $s++) {
            $dir = Join-Path $c.Tree ("d{0:D2}\s{1}" -f $d, $s)
            [IO.Directory]::CreateDirectory($dir) | Out-Null
            for ($f = 1; $f -le [Math]::Max(2, [int](20 / $script:Scale)); $f++) {
                $k++; $n = if ($k % 41 -eq 0) { 'вложенный_{0:D5}.txt' -f $k } else { 't_{0:D5}.txt' -f $k }
                [IO.File]::WriteAllText((Join-Path $dir $n), "tree $k")
            }
        }
    }
    $c.TreeCount = $k; $obj.TreeCount = $k
    $k = 0
    for ($d = 1; $d -le 50; $d++) {
        $dir = if ($d % 7 -eq 0) { Join-Path $c.Big ("p{0:D2}\вложенная папка" -f $d) } else { Join-Path $c.Big ("p{0:D2}" -f $d) }
        [IO.Directory]::CreateDirectory($dir) | Out-Null
        for ($f = 1; $f -le [int](100 / $script:Scale); $f++) {
            $k++; $n = if ($k % 37 -eq 0) { 'файл_{0:D5}.txt' -f $k } else { 'b_{0:D5}.dat' -f $k }
            [IO.File]::WriteAllText((Join-Path $dir $n), ('big ' + $k + ' ') * 8)
        }
    }
    $c.BigCount = $k; $obj.BigCount = $k

    [IO.Directory]::CreateDirectory($c.Edge) | Out-Null
    foreach ($n in @('zero-byte.txt', 'file.with.multiple.dots.backup.tar.gz', 'brackets [1] (2) {3} #hash & $dollar @at !bang.txt',
            'a_b_c_underscore_access_key_test.txt', 'Кириллица_І_Є_Ї_Ґ_Тест.txt', '日本語テスト_文件.txt', ('a' * 180 + '.txt'))) {
        $p = Join-Path $c.Edge $n
        if ($n -eq 'zero-byte.txt') { [IO.File]::WriteAllBytes($p, [byte[]]@()) } else { [IO.File]::WriteAllText($p, "edge $n") }
    }
    [IO.File]::WriteAllText((Join-Path $c.Edge 'readonly.txt'), 'readonly'); [IO.File]::SetAttributes((Join-Path $c.Edge 'readonly.txt'), 'ReadOnly')
    [IO.File]::WriteAllText((Join-Path $c.Edge 'hidden.txt'), 'hidden'); [IO.File]::SetAttributes((Join-Path $c.Edge 'hidden.txt'), 'Hidden')

    [IO.Directory]::CreateDirectory($c.Sort) | Out-Null
    foreach ($n in @('file1.txt', 'file2.txt', 'file10.txt', 'File3.txt', 'apple.txt', 'item_9.txt', 'item_10.txt', 'Яблоко.txt', 'ёж.txt', 'абрикос.txt', 'Галка.txt', 'Ґанок.txt', 'Їжак.txt')) {
        [IO.File]::WriteAllText((Join-Path $c.Sort $n), $n)
    }
    foreach ($n in @('dir2', 'dir10', 'dir1')) { [IO.Directory]::CreateDirectory((Join-Path $c.Sort $n)) | Out-Null }

    [IO.Directory]::CreateDirectory($c.Deep) | Out-Null; [IO.File]::WriteAllText((Join-Path $c.Deep 'deep.txt'), 'deep')
    [IO.Directory]::CreateDirectory($c.Long) | Out-Null; New-StageFiles $c.Long 30 'long_{0:D2}.txt'
    [IO.Directory]::CreateDirectory((Join-Path $c.Under 'sub_folder_b')) | Out-Null
    foreach ($n in @('a_b_c.txt', '__init__.py', 'x_.txt')) { [IO.File]::WriteAllText((Join-Path $c.Under $n), $n) }
    for ($d = 1; $d -le 20; $d++) { New-StageFiles (Join-Path $c.Nav ("folder_{0:D2}" -f $d)) 50 'n_{0:D3}.txt' }
    New-StageFiles $c.Marks 20 'mark_{0:D2}.txt'
    New-StageFiles $c.Left 3 'left_{0}.txt'; [IO.File]::WriteAllText((Join-Path $c.Left 'left-marker.txt'), 'L')
    New-StageFiles $c.Right 3 'right_{0}.txt'; [IO.File]::WriteAllText((Join-Path $c.Right 'right-marker.txt'), 'R')
    New-StageFiles $c.Sweep 30 'sweep_{0:D2}.txt'
    foreach ($n in @('sub_one', 'sub_two', 'Подпапка')) { New-StageFiles (Join-Path $c.Sweep $n) 5 's_{0}.txt' }
    [IO.File]::WriteAllText((Join-Path $c.Sweep 'sweep-marker.txt'), 'sweep')
    $null = Invoke-StageFileDo -Exe $script:FileDo -Arguments @('archive', (Join-Path $c.Sweep 'sub_one'), 'to', (Join-Path $c.Sweep 'packed.zip'), '--json', 'nohist') -TimeoutMs 60000
    Set-Content -LiteralPath $marker -Value $spec -Encoding UTF8
    Add-StageFolderWordsToAllow
    return $obj
}

# ============================================================================================================
# Phase: setup (elevated)
# ============================================================================================================

function Invoke-SetupPhase {
    $script:PhaseName = 'setup'
    $shareDir = Join-Path $script:Work 'share'
    New-Item -ItemType Directory -Force -Path $shareDir | Out-Null
    $okShare = $false; $detail = ''
    try {
        if (-not (Get-SmbShare -Name $script:ShareName -ErrorAction SilentlyContinue)) {
            New-SmbShare -Name $script:ShareName -Path $shareDir -FullAccess ([Security.Principal.SecurityIdentifier]'S-1-1-0').Translate([Security.Principal.NTAccount]).Value -ErrorAction Stop | Out-Null
        }
        $okShare = $true; $detail = "\\localhost\$($script:ShareName) -> $shareDir"
    } catch { $detail = $_.Exception.Message }
    Add-StageResult -Id 'setup:unc-share' $okShare $detail
    try {
        Set-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name LongPathsEnabled -Value 1 -Type DWord -ErrorAction Stop
        Add-StageResult -Id 'setup:long-paths' $true 'LongPathsEnabled=1 (Windows needs it beside the program manifest)'
    } catch { Add-StageResult -Id 'setup:long-paths' $false $_.Exception.Message }
}

# ============================================================================================================
# Phase: selftests under every culture
# ============================================================================================================

function Invoke-SelftestRun([string]$Exe, [string]$Prog, [string]$Culture) {
    $logName = if ($Prog -eq 'commander') { 'filedo_commander_selftest.log' } else { 'filedo_win_selftest.log' }
    $beside = Join-Path (Split-Path $Exe -Parent) $logName
    $tmpLog = Join-Path ([IO.Path]::GetTempPath()) $logName
    foreach ($p in @($beside, $tmpLog)) { Remove-Item -LiteralPath $p -Force -ErrorAction SilentlyContinue }
    $stdout = Join-Path $script:OutRoot "selftest-$Prog-$Culture.out.txt"
    $env:FILEDO_COMMANDER_SETTINGS = Join-Path $script:SettingsRoot "selftest-$Prog-$Culture"
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $p = Start-Process -FilePath $Exe -ArgumentList '--selftest' -PassThru -RedirectStandardOutput $stdout -RedirectStandardError "$stdout.err"
    $done = $p.WaitForExit(1200000)
    if (-not $done) { try { $p.Kill($true) } catch {} }
    $sw.Stop()
    $exit = if ($done) { $p.ExitCode } else { -1 }
    $text = ''
    foreach ($p2 in @($beside, $tmpLog)) { if (Test-Path -LiteralPath $p2) { $text = [IO.File]::ReadAllText($p2); Copy-Item -LiteralPath $p2 (Join-Path $script:OutRoot "selftest-$Prog-$Culture.log") -Force; break } }
    $printed = if (Test-Path -LiteralPath $stdout) { [IO.File]::ReadAllText($stdout) } else { '' }
    $rows = @(Get-SelftestRows $text $printed | ForEach-Object { [pscustomobject]@{ prog = $Prog; culture = $Culture; name = $_.name; status = $_.status } })
    foreach ($r in $rows) { Add-Content -LiteralPath (Join-Path $script:OutRoot 'selftest-rows.jsonl') -Value ($r | ConvertTo-Json -Compress) -Encoding UTF8 }
    return [pscustomobject]@{ Exit = $exit; Ms = $sw.ElapsedMilliseconds; Rows = $rows; TimedOut = -not $done }
}

function Invoke-SelftestsPhase {
    $script:PhaseName = 'selftests'
    Remove-Item -LiteralPath (Join-Path $script:OutRoot 'selftest-rows.jsonl') -Force -ErrorAction SilentlyContinue
    $cultures = @($script:Inv.cultures); if ($Quick) { $cultures = @('en-US', 'ru-RU') }
    # Each row is judged by its own detector (selftest:/row:); this check is about the culture: a row that passes
    # under the first culture and fails under another one (numbers, dates, sorting read from the culture; PNL-17).
    $summary = @{ commander = [System.Collections.Generic.List[string]]::new(); win = [System.Collections.Generic.List[string]]::new() }
    $base = @{}; $onlyHere = @{ commander = [System.Collections.Generic.List[string]]::new(); win = [System.Collections.Generic.List[string]]::new() }
    $broken = @{ commander = 0; win = 0 }
    try {
        foreach ($cul in $cultures) {
            Set-StageCulture $cul
            foreach ($pair in @(@('commander', $script:CmdExe), @('win', $script:WinExe))) {
                Stop-StageFileDoProcesses
                $r = Invoke-SelftestRun $pair[1] $pair[0] $cul
                $fails = @($r.Rows | Where-Object { $_.status -eq 'FAIL' } | ForEach-Object { $_.name })
                $passes = @($r.Rows | Where-Object { $_.status -eq 'PASS' } | ForEach-Object { $_.name })
                if (-not $base.ContainsKey($pair[0])) { $base[$pair[0]] = $passes }
                else { foreach ($n in $fails) { if ($base[$pair[0]] -contains $n) { $onlyHere[$pair[0]].Add("$n ($cul)") } } }
                $summary[$pair[0]].Add("${cul}: exit=$($r.Exit) rows=$($r.Rows.Count) fail=$($fails.Count)$(if ($r.TimedOut) { ' TIMEOUT' }) $([int]($r.Ms / 1000)) s")
                if ($r.TimedOut -or $r.Rows.Count -eq 0) { $broken[$pair[0]]++ }
            }
        }
    } finally { Restore-StageCulture }
    $cultureDetail = { param($p) "$($summary[$p] -join ' | '); failing only under another culture: $($onlyHere[$p].Count)$(if ($onlyHere[$p].Count) { ' - ' + (($onlyHere[$p] | Select-Object -First 8) -join ', ') })" }
    if ($broken.commander) { Add-StageResult 'selftest-cultures:commander' -Status BLOCKED -Detail "a run gave no rows or timed out - $(& $cultureDetail 'commander')" }
    else { Add-StageResult 'selftest-cultures:commander' ($onlyHere.commander.Count -eq 0) (& $cultureDetail 'commander') }
    if ($broken.win) { Add-StageResult 'selftest-cultures:win' -Status BLOCKED -Detail "a run gave no rows or timed out - $(& $cultureDetail 'win')" }
    else { Add-StageResult 'selftest-cultures:win' ($onlyHere.win.Count -eq 0) (& $cultureDetail 'win') }
}

# ============================================================================================================
# Phase: engine - every task type under load, in Commander's exact command shapes
# ============================================================================================================

function Invoke-FD([string]$Label, [string[]]$Arguments, [int]$TimeoutMs = 0) {
    if ($TimeoutMs -le 0) { $TimeoutMs = [int]$Limits.loadStepMaxMs + 30000 }
    return Invoke-StageFileDo -Exe $script:FileDo -Arguments $Arguments -TimeoutMs $TimeoutMs -LogPath $script:EngineLog -Label $Label
}

function Test-Budget($R) { return (-not $R.TimedOut) -and $R.Ms -le [long]$Limits.loadStepMaxMs }

# The run path of FileRuns.vb: one filedo.exe with --events/--stop-file and a chain file of the steps.
function Invoke-RunPath([string]$Name, [object[]]$Steps, [switch]$StopOnError) {
    $dir = Join-Path $script:RunsDir "engine-$Name"
    Remove-StageTree $dir; [IO.Directory]::CreateDirectory($dir) | Out-Null
    $chain = Join-Path $dir 'chain.json'; $ev = Join-Path $dir 'events.jsonl'; $stop = Join-Path $dir 'stop'
    $stepObjs = [System.Collections.Generic.List[object]]::new()
    foreach ($s in $Steps) { $stepObjs.Add([ordered]@{ args = [string[]]$s }) }
    $root = [ordered]@{ continueOnError = (-not $StopOnError); steps = $stepObjs.ToArray() }
    [IO.File]::WriteAllText($chain, ($root | ConvertTo-Json -Depth 6 -Compress), [Text.UTF8Encoding]::new($false))
    $r = Invoke-FD "run:$Name" @('--events', $ev, '--stop-file', $stop, 'chain', '--file', $chain, '--json')
    $events = if (Test-Path -LiteralPath $ev) { @([IO.File]::ReadAllLines($ev)).Count } else { 0 }
    $r | Add-Member -NotePropertyName Events -NotePropertyValue $events
    return $r
}

function Test-CompareSame($R, [int]$Count) {
    if (-not $R -or $R.Exit -ne 0 -or -not $R.Json) { return $false }
    $n = Get-StageProp $R.Json 'numbers'
    return ([int](Get-StageProp $n 'differentFiles') -eq 0 -and [int](Get-StageProp $n 'onlyInSource') -eq 0 -and
        [int](Get-StageProp $n 'onlyInTarget') -eq 0 -and [int](Get-StageProp $n 'sameFiles') -eq $Count)
}

function Get-ZipFileEntries([string]$Zip) {
    $r = Invoke-FD 'archive-list' @('archive', 'list', $Zip, '--json', 'nohist')
    return @(@(Get-StageProp $r.Json 'data.entries') | Where-Object { $_ -and -not $_.dir } | ForEach-Object { [string]$_.path })
}

function Invoke-EnginePhase {
    $script:PhaseName = 'engine'
    $c = Initialize-StageCorpus
    Remove-Item -LiteralPath $script:EngineLog -Force -ErrorAction SilentlyContinue
    $verbs = @{}
    $note = { param($v, $ok, $detail) if (-not $verbs.ContainsKey($v)) { $verbs[$v] = [System.Collections.Generic.List[object]]::new() }; $verbs[$v].Add([pscustomobject]@{ Ok = [bool]$ok; Detail = $detail }) }
    $undos = [System.Collections.Generic.List[string]]::new()
    $undoFail = [System.Collections.Generic.List[string]]::new()
    $undoRun = {
        param([string]$what, $r, [scriptblock]$restored)
        if (-not $r.RunId) { $undoFail.Add("${what}: no runId in the answer"); return $null }
        $u = Invoke-FD "undo:$what" @('undo', $r.RunId, '--json')
        $back = & $restored
        if ($u.Exit -eq 0 -and $back) { $undos.Add($what) } else { $undoFail.Add("${what}: exit=$($u.Exit) restored=$back") }
        return $u
    }
    $leaf = { param($p) Split-Path $p -Leaf }

    # ---- Copy (job): copy|safecopy --items-from <list> <dest> [--verified]; compare; undo ---------------------
    $d = New-ScenarioDir 'copy'
    $list = Write-StageList (Join-Path $d 'items.txt') @($c.Flat, $c.Tree)
    $dst = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'dst')).FullName
    $r = Invoke-FD 'copy' @('copy', '--items-from', $list, $dst, '--json')
    $nf = Get-StageFileCount (Join-Path $dst (& $leaf $c.Flat)); $nt = Get-StageFileCount (Join-Path $dst (& $leaf $c.Tree))
    $copyOk = $r.Exit -eq 0 -and $nf -eq $c.FlatCount -and $nt -eq $c.TreeCount -and (Test-Budget $r)
    & $note 'copy' $copyOk "copy exit=$($r.Exit) flat=$nf/$($c.FlatCount) tree=$nt/$($c.TreeCount) $($r.Ms) ms"
    $cmp = Invoke-FD 'compare' @('compare', $c.Flat, (Join-Path $dst (& $leaf $c.Flat)), '--json')
    $cmpDiff = Invoke-FD 'compare-diff' @('compare', $c.Tree, (Join-Path $dst (& $leaf $c.Flat)), '--json')
    $seesDiff = [int](Get-StageProp $cmpDiff.Json 'numbers.onlyInSource') -gt 0
    & $note 'compare' ((Test-CompareSame $cmp $c.FlatCount) -and $seesDiff) "same=$(Test-CompareSame $cmp $c.FlatCount) differenceSeen=$seesDiff"
    $list2 = Write-StageList (Join-Path $d 'items-tree.txt') @($c.Tree)
    $dst2 = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'dst-safe')).FullName
    $r2 = Invoke-FD 'safecopy' @('safecopy', '--items-from', $list2, $dst2, '--json')
    $n2 = Get-StageFileCount (Join-Path $dst2 (& $leaf $c.Tree))
    & $note 'safecopy' ($r2.Exit -eq 0 -and $n2 -eq $c.TreeCount -and (Test-Budget $r2)) "safecopy exit=$($r2.Exit) files=$n2/$($c.TreeCount)"
    $dst3 = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'dst-verified')).FullName
    $r3 = Invoke-FD 'copy-verified' @('copy', '--items-from', $list2, $dst3, '--verified', '--json')
    $n3 = Get-StageFileCount (Join-Path $dst3 (& $leaf $c.Tree))
    & $note 'copy' ($r3.Exit -eq 0 -and $n3 -eq $c.TreeCount) "verified exit=$($r3.Exit) files=$n3"
    $null = & $undoRun 'copy' $r { (Get-StageFileCount (Join-Path $dst (& $leaf $c.Flat))) -eq 0 -and (Get-StageFileCount (Join-Path $dst (& $leaf $c.Tree))) -eq 0 }
    $again = if ($r.RunId) { Invoke-FD 'undo-again' @('undo', $r.RunId, '--json') } else { $null }
    # a second undo of one run restores nothing: refused, or answered as already undone (data.alreadyUndone)
    $secondRefused = $again -and ($again.Exit -ne 0 -or ((Get-StageProp $again.Json 'data.alreadyUndone') -eq $true -and [int](Get-StageProp $again.Json 'numbers.restoredCount') -eq 0))
    Add-StageResult 'runkind:Copy' ($copyOk -and $r2.Exit -eq 0 -and $n2 -eq $c.TreeCount -and $r3.Exit -eq 0 -and $n3 -eq $c.TreeCount) "copy $($r.Ms) ms, safecopy $($r2.Ms) ms, verified $($r3.Ms) ms; flat=$nf tree=$nt safe=$n2 verified=$n3" -Ms $r.Ms

    # per-file overhead (STG-02): FileDO against a plain File.Copy loop of the same files on the same disk
    $base = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'baseline')).FullName
    $sw = [Diagnostics.Stopwatch]::StartNew()
    foreach ($f in [IO.Directory]::EnumerateFiles($c.Flat)) { [IO.File]::Copy($f, (Join-Path $base ([IO.Path]::GetFileName($f))), $true) }
    $sw.Stop()
    $listR = Write-StageList (Join-Path $d 'items-ratio.txt') @($c.Flat)
    $dstR = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'dst-ratio')).FullName
    $rr = Invoke-FD 'copy-ratio' @('copy', '--items-from', $listR, $dstR, '--json', 'nohist')
    $ratio = [Math]::Round($rr.Ms / [Math]::Max(1, $sw.ElapsedMilliseconds), 2)
    Add-StageResult 'load:copy-overhead-ratio' ($rr.Exit -eq 0 -and $ratio -le [double]$Limits.copyOverheadRatioMax) ("filedo copy {0} ms / File.Copy loop {1} ms = {2} (max {3}) for {4} files" -f $rr.Ms, $sw.ElapsedMilliseconds, $ratio, $Limits.copyOverheadRatioMax, $c.FlatCount)

    # ---- Move (job): move --items-from <list> to <dest> --yes --on-conflict keep; undo -------------------------
    $d = New-ScenarioDir 'move'
    $n = [int](2000 / $script:Scale)
    $src = Join-Path $d 'src'; New-StageFiles $src $n 'mv_{0:D5}.txt'
    $dst = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'dst')).FullName
    [IO.File]::WriteAllText((Join-Path $dst 'mv_00007.txt'), 'existing')
    $list = Write-StageList (Join-Path $d 'items.txt') @([IO.Directory]::GetFiles($src) | Sort-Object)
    $r = Invoke-FD 'move' @('move', '--items-from', $list, 'to', $dst, '--yes', '--on-conflict', 'keep', '--json')
    $inDst = Get-StageFileCount $dst; $inSrc = Get-StageFileCount $src
    $kept = ([IO.File]::ReadAllText((Join-Path $dst 'mv_00007.txt'))) -eq 'existing'
    $moveOk = $r.Exit -eq 0 -and $inDst -eq $n -and $inSrc -eq 1 -and $kept -and (Test-Budget $r)
    & $note 'move' $moveOk "exit=$($r.Exit) dst=$inDst/$n src=$inSrc/1 clashKept=$kept"
    $null = & $undoRun 'move' $r { (Get-StageFileCount $src) -eq $n -and (Get-StageFileCount $dst) -eq 1 }
    Add-StageResult 'runkind:Move' $moveOk "exit=$($r.Exit) moved=$($inDst - 1) of $n, kept clash=$kept, left in source=$inSrc" -Ms $r.Ms

    # ---- Delete (job): delete --items-from <list> --yes (Recycle Bin); undo ----------------------------------
    $d = New-ScenarioDir 'delete'
    $n = [int](1000 / $script:Scale)
    $src = Join-Path $d 'src'; New-StageFiles $src $n 'del_{0:D5}.txt'
    $list = Write-StageList (Join-Path $d 'items.txt') @([IO.Directory]::GetFiles($src))
    $r = Invoke-FD 'delete' @('delete', '--items-from', $list, '--yes', '--json')
    $left = Get-StageFileCount $src
    $delOk = $r.Exit -eq 0 -and $left -eq 0 -and (Test-Budget $r)
    & $note 'delete' $delOk "recycle exit=$($r.Exit) left=$left"
    $null = & $undoRun 'delete' $r { (Get-StageFileCount $src) -eq $n }
    Add-StageResult 'runkind:Delete' $delOk "exit=$($r.Exit) deleted=$($n - $left) of $n to the Recycle Bin" -Ms $r.Ms

    # ---- DeleteNow (job): delete --items-from <list> --yes --permanent; a drive root refused -----------------
    $d = New-ScenarioDir 'deletenow'
    $n = [int](2000 / $script:Scale)
    $src = Join-Path $d 'src'; New-StageFiles $src $n 'now_{0:D5}.txt'
    $list = Write-StageList (Join-Path $d 'items.txt') @([IO.Directory]::GetFiles($src))
    $r = Invoke-FD 'delete-permanent' @('delete', '--items-from', $list, '--yes', '--permanent', '--json')
    $left = Get-StageFileCount $src
    # a drive root: a subst drive over a scratch folder, so a missing guard costs only the scratch folder
    $substDir = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'substroot')).FullName
    [IO.File]::WriteAllText((Join-Path $substDir 'canary.txt'), 'canary')
    $letter = @('R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z' | Where-Object { -not (Test-Path "${_}:\") }) | Select-Object -Last 1
    $rootRefused = $false; $rootDetail = 'no free drive letter'
    if ($letter) {
        & subst.exe "${letter}:" $substDir | Out-Null
        try {
            $rl = Write-StageList (Join-Path $d 'root.txt') @("${letter}:\")
            $rr = Invoke-FD 'delete-root' @('delete', '--items-from', $rl, '--yes', '--permanent', '--json')
            $rootRefused = $rr.Exit -ne 0 -and (Test-Path -LiteralPath (Join-Path $substDir 'canary.txt'))
            $rootDetail = "root ${letter}:\ exit=$($rr.Exit) canary=$(Test-Path -LiteralPath (Join-Path $substDir 'canary.txt'))"
        } finally { & subst.exe "${letter}:" /D | Out-Null }
    }
    $dnOk = $r.Exit -eq 0 -and $left -eq 0 -and $rootRefused -and (Test-Budget $r)
    & $note 'delete' $dnOk "permanent exit=$($r.Exit) left=$left; $rootDetail"
    Add-StageResult 'runkind:DeleteNow' $dnOk "exit=$($r.Exit) left=$left of $n; $rootDetail" -Ms $r.Ms

    # ---- NewFolder (run): chain of mkdir steps - Cyrillic, spaces, depth 12, past 260 characters; undo --------
    $d = New-ScenarioDir 'newfolder'
    $steps = [System.Collections.Generic.List[object]]::new(); $want = [System.Collections.Generic.List[string]]::new()
    $count = [int](200 / $script:Scale)
    for ($i = 1; $i -le $count; $i++) {
        $p = switch ($i % 4) {
            0 { Join-Path $d ("Новая папка {0:D3}" -f $i) }
            1 { Join-Path $d ("folder with spaces {0:D3}" -f $i) }
            2 { $x = Join-Path $d ("deep{0:D3}" -f $i); for ($k = 1; $k -le 12; $k++) { $x = Join-Path $x "l$k" }; $x }
            default { $x = Join-Path $d ("long{0:D3}" -f $i); while ($x.Length -lt 280) { $x = Join-Path $x ('p' * 30) }; $x }
        }
        $steps.Add([string[]]@('mkdir', $p)); $want.Add($p)
    }
    $r = Invoke-RunPath 'newfolder' $steps.ToArray()
    $made = @($want | Where-Object { [IO.Directory]::Exists($_) }).Count
    $nfOk = $r.Exit -eq 0 -and $made -eq $want.Count -and $r.Events -gt 0 -and (Test-Budget $r)
    & $note 'mkdir' $nfOk "exit=$($r.Exit) made=$made/$($want.Count) events=$($r.Events)"
    $null = & $undoRun 'mkdir' $r { @($want | Where-Object { [IO.Directory]::Exists($_) }).Count -eq 0 }
    Add-StageResult 'runkind:NewFolder' $nfOk "exit=$($r.Exit) made=$made of $($want.Count) (long, deep, Cyrillic) events=$($r.Events)" -Ms $r.Ms

    # ---- Rename (run): one move <src> <new> --yes step per item, case-only and Cyrillic; undo ----------------
    $d = New-ScenarioDir 'rename'
    $n = [int](500 / $script:Scale)
    New-StageFiles $d $n 'ren_{0:D4}.txt'
    # two runs, as two Shift+F6 batches: new names (Latin, Cyrillic), then case-only renames, each undone on its own
    $steps = [System.Collections.Generic.List[object]]::new(); $pairs = [System.Collections.Generic.List[object]]::new()
    $caseSteps = [System.Collections.Generic.List[object]]::new(); $casePairs = [System.Collections.Generic.List[object]]::new()
    for ($i = 1; $i -le $n; $i++) {
        $old = 'ren_{0:D4}.txt' -f $i
        if ($i % 5 -eq 0) { $new = 'REN_{0:D4}.TXT' -f $i; $caseSteps.Add([string[]]@('move', (Join-Path $d $old), (Join-Path $d $new), '--yes')); $casePairs.Add(@($old, $new)); continue }
        $new = if ($i % 7 -eq 0) { 'Переименован_{0:D4}.txt' -f $i } else { 'renamed_{0:D4}.txt' -f $i }
        $steps.Add([string[]]@('move', (Join-Path $d $old), (Join-Path $d $new), '--yes')); $pairs.Add(@($old, $new))
    }
    $namesNow = { [System.Collections.Generic.HashSet[string]]::new([string[]]@([IO.Directory]::GetFiles($d) | ForEach-Object { [IO.Path]::GetFileName($_) }), [StringComparer]::Ordinal) }
    $r = Invoke-RunPath 'rename' $steps.ToArray()
    $rc = Invoke-RunPath 'rename-case' $caseSteps.ToArray()
    $names = & $namesNow
    $renamed = @($pairs | Where-Object { $names.Contains($_[1]) }).Count
    $caseRenamed = @($casePairs | Where-Object { $names.Contains($_[1]) }).Count
    $renOk = $r.Exit -eq 0 -and $rc.Exit -eq 0 -and $renamed -eq $pairs.Count -and $caseRenamed -eq $casePairs.Count -and (Test-Budget $r)
    & $note 'move' $renOk "rename steps exit=$($r.Exit) renamed=$renamed/$($pairs.Count); case-only exit=$($rc.Exit) renamed=$caseRenamed/$($casePairs.Count)"
    $null = & $undoRun 'rename' $r { $now = & $namesNow; @($pairs | Where-Object { $now.Contains($_[0]) }).Count -eq $pairs.Count }
    # FILEDO-0654: the undo of a case-only rename must give the old casing back
    $uc = if ($rc.RunId) { Invoke-FD 'undo:rename-case' @('undo', $rc.RunId, '--json') } else { $null }
    $caseBack = @($casePairs | Where-Object { (& $namesNow).Contains($_[0]) }).Count
    Add-StageResult 'engine:undo-case-only-rename' ($uc -and $uc.Exit -eq 0 -and $caseBack -eq $casePairs.Count) "undo of $($casePairs.Count) case-only renames: exit=$(if ($uc) { $uc.Exit } else { 'no runId' }) old casing back on $caseBack$(if ($uc -and $uc.Exit -ne 0) { ' - ' + (Get-StageProp $uc.Json 'message') })"
    Add-StageResult 'runkind:Rename' $renOk "exit=$($r.Exit) renamed=$renamed of $($pairs.Count); case-only exit=$($rc.Exit) renamed=$caseRenamed of $($casePairs.Count) (exact case checked)" -Ms $r.Ms

    # ---- CopyAs (run): copy <src> <newPath> per item ------------------------------------------------------
    $d = New-ScenarioDir 'copyas'
    $n = [int](200 / $script:Scale)
    New-StageFiles (Join-Path $d 'src') $n 'ca_{0:D4}.txt'
    $steps = [System.Collections.Generic.List[object]]::new()
    for ($i = 1; $i -le $n; $i++) { $steps.Add([string[]]@('copy', (Join-Path $d ('src\ca_{0:D4}.txt' -f $i)), (Join-Path $d ('as\копия_{0:D4}.txt' -f $i)))) }
    $r = Invoke-RunPath 'copyas' $steps.ToArray()
    $same = 0
    for ($i = 1; $i -le $n; $i++) {
        $a = Join-Path $d ('src\ca_{0:D4}.txt' -f $i); $b = Join-Path $d ('as\копия_{0:D4}.txt' -f $i)
        if ((Test-Path -LiteralPath $a) -and (Test-Path -LiteralPath $b) -and [IO.File]::ReadAllText($a) -eq [IO.File]::ReadAllText($b)) { $same++ }
    }
    $caOk = $r.Exit -eq 0 -and $same -eq $n -and (Test-Budget $r)
    & $note 'copy' $caOk "copy-as exit=$($r.Exit) same=$same/$n"
    Add-StageResult 'runkind:CopyAs' $caOk "exit=$($r.Exit) copies equal to their source: $same of $n" -Ms $r.Ms

    # ---- Attributes (run): attrib <items..> +r +h in one step; undo; --recurse ----------------------------------
    $d = New-ScenarioDir 'attrib'
    $n = [int](2000 / $script:Scale)
    New-StageFiles $d $n 'at_{0:D5}.txt'
    $items = @([IO.Directory]::GetFiles($d))
    $r = Invoke-RunPath 'attrib' @(, [string[]](@('attrib') + $items + @('+r', '+h')))
    $both = @($items | Where-Object { $a = [IO.File]::GetAttributes($_); ($a -band [IO.FileAttributes]::ReadOnly) -and ($a -band [IO.FileAttributes]::Hidden) }).Count
    $atOk = $r.Exit -eq 0 -and $both -eq $n -and (Test-Budget $r)
    & $note 'attrib' $atOk "exit=$($r.Exit) +r+h on $both/$n"
    $null = & $undoRun 'attrib' $r { @($items | Where-Object { $a = [IO.File]::GetAttributes($_); ($a -band [IO.FileAttributes]::ReadOnly) -or ($a -band [IO.FileAttributes]::Hidden) }).Count -eq 0 }
    $rec = Join-Path $d 'tree'; New-StageFiles (Join-Path $rec 'a\b') 20 'r_{0:D2}.txt'
    $r2 = Invoke-RunPath 'attrib-recurse' @(, [string[]]@('attrib', $rec, '+r', '--recurse'))
    $ro = @([IO.Directory]::GetFiles($rec, '*', 'AllDirectories') | Where-Object { [IO.File]::GetAttributes($_) -band [IO.FileAttributes]::ReadOnly }).Count
    $r3 = Invoke-RunPath 'attrib-recurse-off' @(, [string[]]@('attrib', $rec, '-r', '--recurse'))
    $ro2 = @([IO.Directory]::GetFiles($rec, '*', 'AllDirectories') | Where-Object { [IO.File]::GetAttributes($_) -band [IO.FileAttributes]::ReadOnly }).Count
    & $note 'attrib' ($r2.Exit -eq 0 -and $ro -eq 20 -and $r3.Exit -eq 0 -and $ro2 -eq 0) "recurse +r=$ro/20 then -r left=$ro2"
    Add-StageResult 'runkind:Attributes' ($atOk -and $ro -eq 20 -and $ro2 -eq 0) "one step of $n items exit=$($r.Exit) set=$both; recurse +r=$ro -r left=$ro2" -Ms $r.Ms

    # ---- Dates (run): touch <items..> --date 'yyyy-MM-dd HH:mm:ss' --modified --created; undo -------------------
    $d = New-ScenarioDir 'dates'
    $n = [int](1000 / $script:Scale)
    New-StageFiles $d $n 'dt_{0:D4}.txt'
    $items = @([IO.Directory]::GetFiles($d))
    $stamp = [datetime]::new(2001, 2, 3, 4, 5, 6, [DateTimeKind]::Local)
    $r = Invoke-RunPath 'touch' @(, [string[]](@('touch') + $items + @('--date', '2001-02-03 04:05:06', '--modified', '--created')))
    $set = @($items | Where-Object { [Math]::Abs(([IO.File]::GetLastWriteTime($_) - $stamp).TotalSeconds) -lt 2.5 -and [Math]::Abs(([IO.File]::GetCreationTime($_) - $stamp).TotalSeconds) -lt 2.5 }).Count
    $dtOk = $r.Exit -eq 0 -and $set -eq $n -and (Test-Budget $r)
    & $note 'touch' $dtOk "exit=$($r.Exit) both stamps set on $set/$n"
    $null = & $undoRun 'touch' $r { @($items | Where-Object { [IO.File]::GetLastWriteTime($_).Year -eq 2001 }).Count -eq 0 }
    Add-StageResult 'runkind:Dates' $dtOk "exit=$($r.Exit) modified+created = 2001-02-03 04:05:06 on $set of $n" -Ms $r.Ms

    # ---- Bak (run): copy <item> <item>.bak, numbered when taken; undo ----------------------------------------
    $d = New-ScenarioDir 'bak'
    $n = [int](300 / $script:Scale)
    New-StageFiles $d $n 'bk_{0:D4}.txt'
    for ($i = 1; $i -le 10; $i++) { [IO.File]::WriteAllText((Join-Path $d ('bk_{0:D4}.txt.bak' -f $i)), 'older bak') }
    $steps = [System.Collections.Generic.List[object]]::new(); $targets = [System.Collections.Generic.List[string]]::new()
    foreach ($s in @([IO.Directory]::GetFiles($d, 'bk_*') | Where-Object { $_.EndsWith('.txt') } | Sort-Object)) {
        $t = "$s.bak"; $k = 2
        while ((Test-Path -LiteralPath $t)) { $t = "$s ($k).bak"; $k++ }
        $steps.Add([string[]]@('copy', $s, $t)); $targets.Add($t)
    }
    $r = Invoke-RunPath 'bak' $steps.ToArray()
    $madeBak = @($targets | Where-Object { Test-Path -LiteralPath $_ }).Count
    $olderKept = @(1..10 | Where-Object { [IO.File]::ReadAllText((Join-Path $d ('bk_{0:D4}.txt.bak' -f $_))) -eq 'older bak' }).Count
    $bkOk = $r.Exit -eq 0 -and $madeBak -eq $n -and $olderKept -eq 10 -and (Test-Budget $r)
    & $note 'copy' $bkOk "bak exit=$($r.Exit) made=$madeBak/$n olderKept=$olderKept/10"
    $null = & $undoRun 'bak' $r { @($targets | Where-Object { Test-Path -LiteralPath $_ }).Count -eq 0 -and @(1..10 | Where-Object { Test-Path -LiteralPath (Join-Path $d ('bk_{0:D4}.txt.bak' -f $_)) }).Count -eq 10 }
    Add-StageResult 'runkind:Bak' $bkOk "exit=$($r.Exit) .bak copies $madeBak of $n, 10 taken names numbered, older .bak kept=$olderKept" -Ms $r.Ms

    # ---- Command (job): chain --file <chain.json> and a .lst batch through from ---------------------------------
    $d = New-ScenarioDir 'command'
    $n = [int](1000 / $script:Scale)
    $src = Join-Path $d 'src'; New-StageFiles $src $n 'cm_{0:D4}.txt'
    $cdst = Join-Path $d 'chain-dst'
    $chainFile = Join-Path $d 'chain.json'
    $chainObj = [ordered]@{ continueOnError = $false; steps = @([ordered]@{ args = @('mkdir', $cdst) }, [ordered]@{ args = @('copy', $src, $cdst) }, [ordered]@{ args = @('compare', $src, $cdst) }) }
    [IO.File]::WriteAllText($chainFile, ($chainObj | ConvertTo-Json -Depth 6), [Text.UTF8Encoding]::new($false))
    $r = Invoke-FD 'chain' @('chain', '--file', $chainFile, '--json')
    $nc = Get-StageFileCount $cdst
    $chOk = $r.Exit -eq 0 -and $nc -eq $n -and (Test-Budget $r)
    & $note 'chain' $chOk "exit=$($r.Exit) copied=$nc/$n"
    $ldst = Join-Path $d 'lst-dst'
    $lst = Join-Path $d 'batch.lst'
    [IO.File]::WriteAllLines($lst, [string[]]@("mkdir $ldst", "copy $src $ldst", "compare $src $ldst"), [Text.UTF8Encoding]::new($false))
    $r2 = Invoke-FD 'from' @('from', $lst, '--json')
    $nl = Get-StageFileCount $ldst
    & $note 'from' ($r2.Exit -eq 0 -and $nl -eq $n) "exit=$($r2.Exit) copied=$nl/$n"
    Add-StageResult 'runkind:Command' ($chOk -and $r2.Exit -eq 0 -and $nl -eq $n) "chain exit=$($r.Exit) files=$nc; from .lst exit=$($r2.Exit) files=$nl" -Ms $r.Ms

    # ---- Pack (job): archive <sources..> to <zip> verify --------------------------------------------------
    $d = New-ScenarioDir 'archives'
    $zip = Join-Path $d 'big.zip'
    $r = Invoke-FD 'pack' @('archive', $c.Big, 'to', $zip, 'verify', '--json')
    $entries = Get-ZipFileEntries $zip
    $pkOk = $r.Exit -eq 0 -and $entries.Count -eq $c.BigCount -and (Test-Budget $r)
    & $note 'archive' $pkOk "pack exit=$($r.Exit) entries=$($entries.Count)/$($c.BigCount)"
    Add-StageResult 'runkind:Pack' $pkOk "exit=$($r.Exit) file entries=$($entries.Count) of $($c.BigCount)" -Ms $r.Ms

    # ---- Unpack (job): archive extract <zip> to <dest> [--replace]; compared by FileDO ---------------------------
    $un = Join-Path $d 'unpacked'
    $r = Invoke-FD 'unpack' @('archive', 'extract', $zip, 'to', $un, '--json')
    $cmp = Invoke-FD 'compare-unpack' @('compare', $c.Big, $un, '--json')
    $same = Test-CompareSame $cmp $c.BigCount
    $r2 = Invoke-FD 'unpack-replace' @('archive', 'extract', $zip, 'to', $un, '--replace', '--json')
    $unOk = $r.Exit -eq 0 -and $same -and $r2.Exit -eq 0 -and (Test-Budget $r)
    & $note 'archive' $unOk "extract exit=$($r.Exit) same=$same replace exit=$($r2.Exit)"
    & $note 'compare' $same "unpacked tree equals its source=$same"
    Add-StageResult 'runkind:Unpack' $unOk "exit=$($r.Exit) tree equals source=$same; again with --replace exit=$($r2.Exit)" -Ms $r.Ms

    # ---- TestArchive (job): archive test <zip>; a damaged copy refused ------------------------------------------
    $bad = Join-Path $d 'damaged.zip'
    $bytes = [IO.File]::ReadAllBytes($zip)
    $mid = [int]($bytes.Length / 2); for ($i = 0; $i -lt 256 -and $mid + $i -lt $bytes.Length; $i++) { $bytes[$mid + $i] = $bytes[$mid + $i] -bxor 0x5A }
    [IO.File]::WriteAllBytes($bad, $bytes)
    $r = Invoke-FD 'test-good' @('archive', 'test', $zip, '--json')
    $r2 = Invoke-FD 'test-damaged' @('archive', 'test', $bad, '--json')
    $taOk = $r.Exit -eq 0 -and $r2.Exit -ne 0 -and -not $r2.TimedOut
    & $note 'archive' $taOk "test good exit=$($r.Exit) damaged exit=$($r2.Exit)"
    Add-StageResult 'runkind:TestArchive' $taOk "good exit=$($r.Exit); damaged exit=$($r2.Exit) (must refuse)" -Ms $r.Ms

    # ---- Extract (job): archive extract <zip> to <dest> --entries-from <list> -----------------------------------
    $pick = @($entries | Where-Object { $_ -match '/' } | Select-Object -First 45) + @($entries | Where-Object { $_ -match '[а-я]' } | Select-Object -First 5)
    $pick = @($pick | Sort-Object -Unique)
    $elist = Write-StageList (Join-Path $d 'entries.txt') $pick
    $ex = Join-Path $d 'extracted'
    $r = Invoke-FD 'extract-entries' @('archive', 'extract', $zip, 'to', $ex, '--entries-from', $elist, '--json')
    $got = @($pick | Where-Object { Test-Path -LiteralPath (Join-Path $ex ($_ -replace '/', '\')) }).Count
    $extra = (Get-StageFileCount $ex) - $got
    $exOk = $r.Exit -eq 0 -and $got -eq $pick.Count -and $extra -eq 0
    & $note 'archive' $exOk "extract entries exit=$($r.Exit) got=$got/$($pick.Count) extra=$extra"
    Add-StageResult 'runkind:Extract' $exOk "exit=$($r.Exit) chosen entries out: $got of $($pick.Count), others out: $extra" -Ms $r.Ms

    # ---- AddToArchive (job): archive add <zip> <files..> | --name-in-archive ------------------------------------
    $addZip = Join-Path $d 'add.zip'; Copy-Item -LiteralPath $zip -Destination $addZip
    $addSrc = Join-Path $d 'add-src'; New-StageFiles $addSrc 50 'added_{0:D2}.txt'
    $r = Invoke-FD 'archive-add' (@('archive', 'add', $addZip) + @([IO.Directory]::GetFiles($addSrc)) + @('--json'))
    $one = Join-Path $addSrc 'named.txt'; [IO.File]::WriteAllText($one, 'named')
    $r2 = Invoke-FD 'archive-add-named' @('archive', 'add', $addZip, $one, '--name-in-archive', 'внутри/named-ü.txt', '--json')
    $after = Get-ZipFileEntries $addZip
    $adOk = $r.Exit -eq 0 -and $r2.Exit -eq 0 -and $after.Count -eq ($entries.Count + 51) -and ($after -contains 'внутри/named-ü.txt')
    & $note 'archive' $adOk "add exit=$($r.Exit) named exit=$($r2.Exit) entries=$($after.Count)/$($entries.Count + 51)"
    Add-StageResult 'runkind:AddToArchive' $adOk "add 50 exit=$($r.Exit), one into a folder exit=$($r2.Exit); entries $($after.Count) of $($entries.Count + 51)" -Ms $r.Ms

    # ---- PackMove (job): archive <sources..> to <zip> verify del --yes -----------------------------------------
    $pmSrc = Join-Path $d 'pm-src'; $n = [int](1000 / $script:Scale); New-StageFiles $pmSrc $n 'pm_{0:D4}.txt'
    $pmZip = Join-Path $d 'pm.zip'
    $r = Invoke-FD 'pack-move' @('archive', $pmSrc, 'to', $pmZip, 'verify', 'del', '--yes', '--json')
    $pmEntries = Get-ZipFileEntries $pmZip
    $pmLeft = Get-StageFileCount $pmSrc
    $pmOk = $r.Exit -eq 0 -and $pmEntries.Count -eq $n -and $pmLeft -eq 0 -and (Test-Budget $r)
    & $note 'archive' $pmOk "pack+delete exit=$($r.Exit) entries=$($pmEntries.Count)/$n left=$pmLeft"
    Add-StageResult 'runkind:PackMove' $pmOk "exit=$($r.Exit) entries=$($pmEntries.Count) of $n; sources left=$pmLeft" -Ms $r.Ms

    # ---- Undo: every undo above, and a second undo of one run restores nothing ----------------------------------
    & $note 'undo' ($undoFail.Count -eq 0 -and $secondRefused) "undone: $($undos -join ', ')$(if ($undoFail.Count) { '; failed: ' + ($undoFail -join '; ') })"
    Add-StageResult 'runkind:Undo' ($undoFail.Count -eq 0 -and $undos.Count -ge 7 -and $secondRefused) "undone $($undos.Count): $($undos -join ', '); second undo restores nothing=$secondRefused$(if ($undoFail.Count) { '; FAILED: ' + ($undoFail -join '; ') })"

    # ---- Tool verbs Commander hands over: hash, backup, offload, wipe ---------------------------------------------
    $d = New-ScenarioDir 'tools'
    $hl = Write-StageList (Join-Path $d 'hash.txt') @([IO.Directory]::GetFiles($c.Flat) | Select-Object -First ([int](1000 / $script:Scale)))
    $r = Invoke-FD 'hash-list' @('hash', '--items-from', $hl, '--json')
    $one = [IO.Directory]::GetFiles($c.Flat) | Select-Object -First 1
    $r2 = Invoke-FD 'hash-one' @('hash', $one, '--json')
    $expect = (Get-FileHash -LiteralPath $one -Algorithm SHA256).Hash
    $hashOk = $r.Exit -eq 0 -and $r2.Exit -eq 0 -and $r2.Out -match "(?i)$expect"
    & $note 'hash' $hashOk "list exit=$($r.Exit) one exit=$($r2.Exit) sha256 matches=$($r2.Out -match "(?i)$expect")"
    $bk = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'backup-target')).FullName
    $r = Invoke-FD 'backup' @('backup', $c.Tree, 'to', $bk, 'y', '--verified', '--json')
    $archives = @(Get-ChildItem -LiteralPath $bk -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Extension -in '.zip', '.fdsec', '.gz' })
    & $note 'backup' ($r.Exit -eq 0 -and $archives.Count -ge 1 -and (Test-Budget $r)) "exit=$($r.Exit) archives=$($archives.Count) $($r.Ms) ms"
    $offSrc = Join-Path $d 'off-src'; $n = [int](1000 / $script:Scale); New-StageFiles $offSrc $n 'off_{0:D4}.txt'
    $offDst = Join-Path $d 'off-dst'
    $r = Invoke-FD 'offload' @('offload', $offSrc, 'to', $offDst, '--yes', '--json')
    $offIn = Get-StageFileCount $offDst; $offLeft = Get-StageFileCount $offSrc
    & $note 'offload' ($r.Exit -eq 0 -and $offIn -eq $n -and $offLeft -eq 0) "exit=$($r.Exit) moved=$offIn/$n left=$offLeft"
    $wSrc = Join-Path $d 'wipe'; New-StageFiles $wSrc 100 'w_{0:D3}.txt'
    $wl = Write-StageList (Join-Path $d 'wipe.txt') @([IO.Directory]::GetFiles($wSrc))
    $r = Invoke-FD 'wipe' @('wipe', '--items-from', $wl, '--yes', '--json')
    & $note 'wipe' ($r.Exit -eq 0 -and (Get-StageFileCount $wSrc) -eq 0) "exit=$($r.Exit) left=$(Get-StageFileCount $wSrc)"

    # ---- parallel jobs and the stop file ---------------------------------------------------------------------
    $d = New-ScenarioDir 'parallel'
    $procs = foreach ($i in 1..3) {
        $pl = Write-StageList (Join-Path $d "items$i.txt") @($c.Tree)
        $pd = (New-Item -ItemType Directory -Force -Path (Join-Path $d "dst$i")).FullName
        $psi = [Diagnostics.ProcessStartInfo]::new($script:FileDo)
        foreach ($a in @('copy', '--items-from', $pl, $pd, '--json', 'nohist')) { $psi.ArgumentList.Add($a) }
        $psi.UseShellExecute = $false; $psi.CreateNoWindow = $true; $psi.RedirectStandardOutput = $true
        [pscustomobject]@{ P = [Diagnostics.Process]::Start($psi); Dst = $pd }
    }
    $parOk = $true; $parDetail = [System.Collections.Generic.List[string]]::new()
    foreach ($x in $procs) {
        $null = $x.P.StandardOutput.ReadToEndAsync()
        $fin = $x.P.WaitForExit([int]$Limits.loadStepMaxMs)
        $cnt = Get-StageFileCount (Join-Path $x.Dst (& $leaf $c.Tree))
        if (-not $fin) { try { $x.P.Kill($true) } catch {} }
        $code = if ($fin) { $x.P.ExitCode } else { -1 }
        $parDetail.Add("exit=$code files=$cnt"); if ($code -ne 0 -or $cnt -ne $c.TreeCount) { $parOk = $false }
    }
    Add-StageResult 'load:parallel-jobs' $parOk ("three copies at once: " + ($parDetail -join '; '))

    $stopDir = Join-Path $script:RunsDir 'engine-stop'; Remove-StageTree $stopDir; [IO.Directory]::CreateDirectory($stopDir) | Out-Null
    $stopFile = Join-Path $stopDir 'stop'; $sdst = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'stopped')).FullName
    $sl = Write-StageList (Join-Path $d 'stop-items.txt') @($c.Flat, $c.Big)
    $psi = [Diagnostics.ProcessStartInfo]::new($script:FileDo)
    foreach ($a in @('--events', (Join-Path $stopDir 'events.jsonl'), '--stop-file', $stopFile, 'copy', '--items-from', $sl, $sdst, '--json', 'nohist')) { $psi.ArgumentList.Add($a) }
    $psi.UseShellExecute = $false; $psi.CreateNoWindow = $true; $psi.RedirectStandardOutput = $true
    $sp = [Diagnostics.Process]::Start($psi); $null = $sp.StandardOutput.ReadToEndAsync()
    Start-Sleep -Milliseconds 1500
    $finishedEarly = $sp.HasExited
    [IO.File]::WriteAllText($stopFile, 'stop')
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $stopped = $sp.WaitForExit(20000); $sw.Stop()
    if (-not $stopped) { try { $sp.Kill($true) } catch {} }
    $copied = Get-StageFileCount $sdst
    $total = $c.FlatCount + $c.BigCount
    $stopOk = $finishedEarly -or ($stopped -and $copied -lt $total)
    Add-StageResult 'load:stop-file' $stopOk "stopped=$stopped in $($sw.ElapsedMilliseconds) ms exit=$(if ($stopped) { $sp.ExitCode } else { 'killed' }) copied=$copied of $total$(if ($finishedEarly) { ' (finished before the stop file; judged by time only)' })"

    # ---- the job host's gate: a foreign caller (this script, not Commander) may hand a read-only verb, never a write
    # without the owner's switch "allow other programs" (APP-COMMANDS AG.1). Commander's own jobs pass as the owner's:
    # the places (background line, queue) are driven through Commander's F5/F6 dialog in the live phase.
    $d = New-ScenarioDir 'jobhost'
    Stop-StageFileDoProcesses
    $host1 = Start-Process -FilePath $script:WinExe -ArgumentList '--startup', '--tray' -PassThru
    $jl = Write-StageList (Join-Path $d 'items.txt') @($c.Tree)
    $pdst = (New-Item -ItemType Directory -Force -Path (Join-Path $d 'foreign-copy')).FullName
    $one = [IO.Directory]::GetFiles($c.Flat) | Select-Object -First 1
    $rRead = $null; $sw = [Diagnostics.Stopwatch]::StartNew()
    do {
        Start-Sleep -Milliseconds 700
        $rRead = Invoke-FD 'job-read' @('job', 'run', '--place', 'now', '--origin', 'owner', '--json', '--', 'hash', $one) 30000
    } while ($rRead.Exit -ne 0 -and $sw.ElapsedMilliseconds -lt 20000)
    $rWrite = Invoke-FD 'job-write' @('job', 'run', '--place', 'line', '--origin', 'owner', '--json', '--', 'copy', '--items-from', $jl, $pdst) 30000
    Start-Sleep -Seconds 2
    $wrote = Get-StageFileCount $pdst
    $reason = Get-StageProp $rWrite.Json 'reason'
    Add-StageResult 'engine:job-host-gate' ($rRead.Exit -eq 0 -and $rWrite.Exit -eq 12 -and $reason -eq 'switch-off' -and $wrote -eq 0) "foreign hash accepted: exit=$($rRead.Exit) after $($sw.ElapsedMilliseconds) ms; foreign copy: exit=$($rWrite.Exit) reason=$reason, files written=$wrote (must be refused: 12 switch-off)"
    try { if (-not $host1.HasExited) { $host1.Kill($true) } } catch {}
    Stop-StageFileDoProcesses

    # ---- temporary files left by any of the above ----------------------------------------------------------
    $leaks = @(Get-ChildItem -LiteralPath $script:Work, ([IO.Path]::GetTempPath()) -Recurse -Force -File -ErrorAction SilentlyContinue -Include '*.settled', '*.tool', '*.redo', '*.tool.txt' | Select-Object -First 20)
    Add-StageResult 'load:no-temp-leaks' ($leaks.Count -eq 0) "left behind: $($leaks.Count)$(if ($leaks.Count) { ' - ' + (($leaks | Select-Object -First 5 | ForEach-Object { $_.FullName }) -join '; ') })"

    # ---- one result per planner verb --------------------------------------------------------------------------
    $verdict = { param($v) if (-not $verbs.ContainsKey($v)) { return @($false, 'not exercised') }; $bad = @($verbs[$v] | Where-Object { -not $_.Ok }); return @(($bad.Count -eq 0), (@($verbs[$v] | ForEach-Object { $_.Detail }) -join ' | ')) }
    $x = & $verdict 'copy'; Add-StageResult 'verb:copy' $x[0] $x[1]
    $x = & $verdict 'safecopy'; Add-StageResult 'verb:safecopy' $x[0] $x[1]
    $x = & $verdict 'move'; Add-StageResult 'verb:move' $x[0] $x[1]
    $x = & $verdict 'delete'; Add-StageResult 'verb:delete' $x[0] $x[1]
    $x = & $verdict 'mkdir'; Add-StageResult 'verb:mkdir' $x[0] $x[1]
    $x = & $verdict 'attrib'; Add-StageResult 'verb:attrib' $x[0] $x[1]
    $x = & $verdict 'touch'; Add-StageResult 'verb:touch' $x[0] $x[1]
    $x = & $verdict 'undo'; Add-StageResult 'verb:undo' $x[0] $x[1]
    $x = & $verdict 'chain'; Add-StageResult 'verb:chain' $x[0] $x[1]
    $x = & $verdict 'from'; Add-StageResult 'verb:from' $x[0] $x[1]
    $x = & $verdict 'archive'; Add-StageResult 'verb:archive' $x[0] $x[1]
    $x = & $verdict 'hash'; Add-StageResult 'verb:hash' $x[0] $x[1]
    $x = & $verdict 'backup'; Add-StageResult 'verb:backup' $x[0] $x[1]
    $x = & $verdict 'offload'; Add-StageResult 'verb:offload' $x[0] $x[1]
    $x = & $verdict 'wipe'; Add-StageResult 'verb:wipe' $x[0] $x[1]
    $x = & $verdict 'compare'; Add-StageResult 'verb:compare' $x[0] $x[1]
}

# ============================================================================================================
# Live window helpers
# ============================================================================================================

# One check that must not take the rest of the phase down with it: an error becomes its FAIL row.
function Invoke-Guarded([string]$Id, [scriptblock]$Body) {
    try { & $Body } catch {
        Add-StageResult -Id $Id -Status FAIL -Detail "check stopped by an error: $($_.Exception.Message) (line $($_.InvocationInfo.ScriptLineNumber))"
        Save-LiveShot "error-$Id"
        foreach ($n in 'filedo_commander') { Get-Process -Name $n -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq (Get-Process -Id $PID).SessionId } | ForEach-Object { try { $_.Kill($true) } catch {} } }
    }
}

function Get-ComboName($Combo) { return "$($Combo.lang)/$($Combo.theme)/$($Combo.scheme)$(if ((Get-StageProp $Combo 'keys') -eq 'nc') { '/nc-keys' })" }

function Start-Live($Combo, [string[]]$Folders = @(), [hashtable]$Extra = @{}, [switch]$FirstStart, [string[]]$Arguments = @(), [switch]$NoSettingsEnv) {
    Set-StageFileDoPrefs $Combo.lang $Combo.theme
    $ex = @{} + $Extra
    $keys = Get-StageProp $Combo 'keys'; if ($keys) { $ex['keys.scheme'] = $keys }
    $set = if ($NoSettingsEnv) { '' } else { New-StageSettings $script:SettingsRoot $Combo.scheme $ex -FirstStart:$FirstStart }
    $s = Start-StageCommander -Exe $script:CmdExe -Settings $set -Runs $script:RunsDir -Folders $Folders -Arguments $Arguments
    if ($s.Hwnd -eq [IntPtr]::Zero) { Stop-StageCommander $s; return $null }
    return $s
}

# Waits until both panel lists show rows; returns the panels.
function Wait-LivePanels($S, [int]$TimeoutMs = 10000, [int]$MinRows = 1) {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    do {
        $p = @(Get-StagePanels $S.Hwnd 80)
        if ($p.Count -ge 2 -and $p[0].RowCount -ge $MinRows -and $p[1].RowCount -ge 1) { return $p }
        Start-Sleep -Milliseconds 300
    } while ($sw.ElapsedMilliseconds -lt $TimeoutMs)
    return @(Get-StagePanels $S.Hwnd 80)
}

function Get-PanelNames($Panel) { return @($Panel.Names | Where-Object { $_ -and $_ -ne '..' }) }

function Get-Chord([string]$ActionId, [string]$Keys = 'tc') {
    $own = if ($Keys -eq 'nc') { 'NortonDosKeys' } else { 'TotalCommanderKeys' }
    foreach ($t in @($own, 'SharedKeys', 'Fixed')) {
        $hit = @($script:KeyTables[$t] | Where-Object { $_.Id -eq $ActionId } | Select-Object -First 1)
        if ($hit.Count) { return $hit[0].Chord }
    }
    return $null
}

# Points a panel at a folder through Commander's own command line ("cd <folder>").
function Set-LivePanelFolder($S, [string]$Folder, [switch]$Right) {
    if ($Right) { [void](Send-StageChord $S.Hwnd 'Tab' 300) }
    $line = @(Get-StageElements $S.Hwnd 8 3000 | Where-Object { $_.Id -eq 'help:line' -or ($_.Type -eq 'Edit' -and $_.Name -match 'Command line|Командная строка|Командний рядок|Befehlszeile|Ligne de commande') } | Select-Object -First 1)
    $ok = $false
    if ($line.Count) {
        try { $line[0].Element.SetFocus() } catch {}
        if (Set-StageElementValue $line[0].Element "cd $Folder") { [void](Send-StageChord $S.Hwnd 'Enter' 900); $ok = $true }
    }
    if ($Right) { [void](Send-StageChord $S.Hwnd 'Tab' 300) }
    return $ok
}

function Measure-LiveLatency($S, [int]$DurationMs, [scriptblock]$Until = $null) {
    $samples = [System.Collections.Generic.List[long]]::new()
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ($sw.ElapsedMilliseconds -lt $DurationMs) {
        $samples.Add([FdStage]::Ping($S.Hwnd, 5000))
        if ($Until -and (& $Until)) { break }
        Start-Sleep -Milliseconds 100
    }
    $hung = @($samples | Where-Object { $_ -lt 0 }).Count
    $ok = @($samples | Where-Object { $_ -ge 0 } | Sort-Object)
    $max = if ($ok.Count) { $ok[-1] } else { 0 }
    $p95 = if ($ok.Count) { $ok[[Math]::Min($ok.Count - 1, [int]([Math]::Ceiling($ok.Count * 0.95)) - 1)] } else { 0 }
    return [pscustomobject]@{ Max = $max; P95 = $p95; Hung = $hung; Count = $samples.Count; Ms = $sw.ElapsedMilliseconds }
}

# The first window of the process other than the main one that appears within the time.
function Wait-LiveDialog($S, [int]$TimeoutMs = 4000) {
    $known = [IntPtr[]]@($S.Hwnd)
    $w = @(Wait-StageNewWindow $S $known $TimeoutMs)
    $cap = @($w | Where-Object { [FdStage]::Captioned($_) })
    if ($cap.Count) { return $cap[0] }
    if ($w.Count) { return $w[0] }
    return [IntPtr]::Zero
}

# Answers the Ctrl+Z question with "Undo". Enter would press Cancel, the default, and the button names
# clash in some languages, so it is the left button of the bottom row. False when nothing was asked.
function Confirm-LiveUndo($S, [int]$TimeoutMs) {
    $q = Wait-LiveDialog $S $TimeoutMs
    if ($q -eq [IntPtr]::Zero) { return $false }
    $buttons = @(Get-StageElements $q 8 200 | Where-Object { $_.Type -eq 'Button' } | Sort-Object Y -Descending)
    if ($buttons.Count -eq 0) { return $false }
    $row = @($buttons | Where-Object { [math]::Abs($_.Y - $buttons[0].Y) -lt 4 } | Sort-Object X)
    if ($row.Count -lt 2) { return $false }
    $pressed = Invoke-StageElement $row[0].Element
    Start-Sleep -Milliseconds 300
    return $pressed
}

function Save-LiveShot([string]$Name) {
    $dir = Join-Path $script:OutRoot 'shots'; New-Item -ItemType Directory -Force -Path $dir | Out-Null
    [void](Save-StageScreen (Join-Path $dir (($Name -replace '[^\w.-]', '_') + '.png')))
}

function Get-StageHistUndos([datetime]$Since) {
    $r = Invoke-StageFileDo -Exe $script:FileDo -Arguments @('hist', '200', '--json') -TimeoutMs 20000
    return @(@(Get-StageProp $r.Json 'data.entries') | Where-Object { $_ -and $_.command -eq 'undo' -and $_.target -ne 'list' -and [datetime]$_.timestamp -ge $Since })
}

# ============================================================================================================
# Phase: live window across the matrix
# ============================================================================================================

function Invoke-LiveChecksPerCombo($Combo, $c, [bool]$First) {
    $s = Start-Live $Combo @($c.Flat)
    if (-not $s) {
        foreach ($id in 'live:fkey-bar-f1-f2', 'live:menu-access-keys-unique') { Add-StageResult -Id $id -Status BLOCKED -Detail 'Commander did not open a window' }
        return
    }
    try {
        $panels = @(Wait-LivePanels $s 15000 ([Math]::Min(50, $c.FlatCount)))
        $s.Process.Refresh()
        if ($First) {
            Add-StageResult 'live:startup-time' ($s.StartMs -le [long]$Limits.commanderStartupMaxMs) "main window in $($s.StartMs) ms (max $($Limits.commanderStartupMaxMs))" -Ms $s.StartMs
            Start-Sleep -Seconds 3; $s.Process.Refresh()
            $ws = [Math]::Round($s.Process.WorkingSet64 / 1MB, 1); $pm = [Math]::Round($s.Process.PrivateMemorySize64 / 1MB, 1)
            Add-StageResult 'live:commander-memory' ($ws -le [double]$Limits.commanderWorkingSetMaxMB -and $pm -le [double]$Limits.commanderPrivateMemoryMaxMB) "working set $ws MB (max $($Limits.commanderWorkingSetMaxMB)), private $pm MB (max $($Limits.commanderPrivateMemoryMaxMB)), left panel rows=$(if ($panels.Count) { $panels[0].RowCount })"
            $idle = Measure-LiveLatency $s 3000
            Add-StageResult 'live:ui-latency-idle' ($idle.Hung -eq 0 -and $idle.Max -le [long]$Limits.uiLatencyIdleMaxMs) "max $($idle.Max) ms p95 $($idle.P95) ms over $($idle.Count) pings (max $($Limits.uiLatencyIdleMaxMs))"
        }
        $els = @(Get-StageElements $s.Hwnd 16 8000)

        # F-key bar: F2 shown, plain F1 Help omitted (STG-11, FILEDO-0941); labels follow a held modifier (NAV-05)
        $fkeys = @($els | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^(?:(?:Alt|Ctrl|Shift)\+)?F\d{1,2}\b' } | ForEach-Object { $_.Name })
        $hasF1 = @($fkeys | Where-Object { $_ -match '^F1\b' }).Count -gt 0; $hasF2 = @($fkeys | Where-Object { $_ -match '^F2\b' }).Count -gt 0
        Add-StageResult 'live:fkey-bar-f1-f2' (-not $hasF1 -and $hasF2) "F1=$hasF1 F2=$hasF2; bar: $($fkeys -join ' | ')"
        if ([FdStage]::Focus($s.Hwnd)) {
            [FdStage]::Key(0x10, $false); Start-Sleep -Milliseconds 600
            $held = @(Get-StageElements $s.Hwnd 16 8000 | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^(?:(?:Alt|Ctrl|Shift)\+)?F\d{1,2}\b' } | ForEach-Object { $_.Name })
            [FdStage]::Key(0x10, $true)
            $prefixed = @($held | Where-Object { $_ -match '^Shift\+F\d' }).Count
            Add-StageResult 'live:fkey-bar-modifier-labels' ($prefixed -gt 0) "with Shift held: $($held -join ' | ')"
        } else { Add-StageResult 'live:fkey-bar-modifier-labels' -Status BLOCKED -Detail 'could not take the foreground' }

        # one FileDO button (STG-09)
        $fd = @($els | Where-Object { $_.Type -in @('Button', 'TabItem', 'SplitButton', 'MenuItem') -and $_.Name -match '^\s*FileDO\s*$' })
        Add-StageResult 'live:single-filedo-button' ($fd.Count -le 1) "elements named FileDO: $($fd.Count) ($(@($fd | ForEach-Object { "$($_.Type)@$([int]$_.X),$([int]$_.Y)" }) -join ', '))"

        # command line prompt shows the folder (STG-09)
        $prompt = @($els | Where-Object { $_.Type -in @('Text', 'Edit') -and $_.Name -match '(?:^[A-Za-z]:\\|^\\\\).*>\s*$' })
        Add-StageResult 'live:cmdline-prompt' ($prompt.Count -gt 0) "prompt: $(if ($prompt.Count) { $prompt[0].Name } else { 'none next to the command line' })"

        # menu access keys unique (UI-06)
        $menuBar = @($els | Where-Object { $_.Type -eq 'MenuItem' -and $_.Depth -le 3 -and $_.AccessKey })
        $dupes = @($menuBar | Group-Object { $_.AccessKey.ToUpperInvariant() } | Where-Object { $_.Count -gt 1 } | ForEach-Object { "$($_.Name): $(@($_.Group | ForEach-Object { $_.Name }) -join ' / ')" })
        if ($menuBar.Count) { Add-StageResult 'live:menu-access-keys-unique' ($dupes.Count -eq 0) "$(if ($dupes.Count) { $dupes -join '; ' } else { "$($menuBar.Count) menus, keys unique" })" }
        else { Add-StageResult 'live:menu-access-keys-unique' -Status BLOCKED -Detail 'no main-menu items with access keys found' }

        # UI Automation cells carry real bounds (PNL-15)
        if ($panels.Count -and $panels[0].Grid) {
            $b = $null; try { $b = $panels[0].Grid.GetItem(0, 0).Current.BoundingRectangle } catch {}
            $okB = $b -and -not [double]::IsInfinity($b.Width) -and $b.Width -gt 0 -and $b.Height -gt 0
            Add-StageResult 'uia:cells-have-bounds' $okB "cell(0,0) bounds: $(if ($b) { "$($b.X),$($b.Y) $($b.Width)x$($b.Height)" } else { 'none' })"
        }

        # dark title bar of the main window, dark scrollbar of a dark scheme (STG-09)
        if ($Combo.theme -eq 'dark') {
            $dt = [FdStage]::DarkTitle($s.Hwnd)
            Add-StageResult 'sweep:dark-title-bars' ($dt -eq 1) "main window DWM dark=$dt"
            $sb = @(if ($panels.Count) { Select-StagePanelScrollBar (Find-StageAll (Get-StageElement $s.Hwnd) 'ScrollBar') $panels[0].Element.Current.BoundingRectangle })
            if ($sb.Count) {
                $r = $sb[0].Current.BoundingRectangle
                $l = Get-StageLuma ([int]$r.X) ([int]$r.Y) ([int]$r.Width) ([int]$r.Height)
                Add-StageResult 'live:dark-scrollbar' ($l -ge 0 -and $l -le [double]$Limits.darkScrollbarLumaMax) "vertical scrollbar luma $l (max $($Limits.darkScrollbarLumaMax))"
            } else { Add-StageResult 'live:dark-scrollbar' $false 'no vertical scrollbar found on a 10,000-row list' }
        }

        # texts: raw keys, untranslated text, units and number grouping (STG-08, PNL-17, UI-01, UI-07)
        $markAll = Get-Chord 'mark.all' $(Get-StageProp $Combo 'keys')
        if ($markAll) { [void](Send-StageChord $s.Hwnd $markAll 900) }
        $els2 = @(Get-StageElements $s.Hwnd 16 8000)
        $lint = @(Test-StageWindowLint $els2 $Combo.lang)
        $units = @($lint | Where-Object { $_ -match '^(latin-unit|ungrouped-number)' } | Sort-Object -Unique)
        $other = @($lint | Where-Object { $_ -notmatch '^(latin-unit|ungrouped-number)' } | Sort-Object -Unique)
        if ($Combo.lang -ne 'en') { Add-StageResult 'lint:units-and-numbers' ($units.Count -eq 0) "$($units.Count) finding(s)$(if ($units.Count) { ': ' + (($units | Select-Object -First 8) -join ' || ') })" }
        Add-StageResult 'sweep:lint' ($other.Count -eq 0) "main window: $($other.Count) finding(s)$(if ($other.Count) { ': ' + (($other | Select-Object -First 10) -join ' || ') })"
        $markNone = Get-Chord 'mark.none' $(Get-StageProp $Combo 'keys'); if ($markNone) { [void](Send-StageChord $s.Hwnd $markNone 400) }

        # no stray pinned folder or tab on a fresh start (STG-10)
        $pinned = @(Find-StagePinnedEntries $els)
        Add-StageResult 'live:no-stray-pinned-tabs' ($pinned.Count -eq 0) "pinned entries on a fresh start: $($pinned.Count) $(@($pinned | ForEach-Object { "$($_.Type): $($_.Name)" }) -join ', ')"

        if ($First) {
            # drive bar buttons expose UIA Button, Invoke, SelectionItem, and leaf structure (FILEDO-1904)
            $driveButtons = @(Get-StageElements $s.Hwnd 10 6000 | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^Drive [A-Z]$' })
            $driveAllLeaf = $driveButtons.Count -gt 0
            $driveAllInvoke = $driveButtons.Count -gt 0
            $driveAllSel = $driveButtons.Count -gt 0
            $driveAnySelected = $false
            foreach ($db in $driveButtons) {
                if (@(Get-StageChildren $db.Element).Count -ne 0) { $driveAllLeaf = $false }
                try { [void]$db.Element.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern) } catch { $driveAllInvoke = $false }
                try {
                    $sp = $db.Element.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
                    if ($sp.Current.IsSelected) { $driveAnySelected = $true }
                } catch { $driveAllSel = $false }
            }
            $driveInvoked = if ($driveButtons.Count -gt 0) { Invoke-StageElement $driveButtons[0].Element } else { $false }
            Start-Sleep -Milliseconds 300
            Add-StageResult 'live:drive-bar-uia-invoke' ($driveButtons.Count -gt 0 -and $driveAllLeaf -and $driveAllInvoke -and $driveAllSel -and $driveAnySelected -and $driveInvoked -and ([FdStage]::Ping($s.Hwnd, 2000) -ge 0)) "count=$($driveButtons.Count) leaf=$driveAllLeaf invoke=$driveAllInvoke sel=$driveAllSel selected=$driveAnySelected invoked=$driveInvoked"

            # many tabs keep the selected one visible (PNL-09)
            $newTab = Get-Chord 'tab.new'
            for ($i = 0; $i -lt 25; $i++) { [void](Send-StageChord $s.Hwnd $newTab 120) }
            Start-Sleep -Milliseconds 800
            $tabs = @(Get-StageElements $s.Hwnd 10 6000 | Where-Object { $_.Type -eq 'TabItem' })
            $sel = @($tabs | Where-Object { try { $_.Element.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Current.IsSelected } catch { $false } })
            $rect = [FdStage]::RectOf($s.Hwnd)
            $visible = @($sel | Where-Object { -not $_.Offscreen -and $_.W -gt 0 -and $_.X -ge $rect[0] -and ($_.X + $_.W) -le ($rect[0] + $rect[2]) })
            Add-StageResult 'live:many-tabs-selected-visible' ($sel.Count -gt 0 -and $visible.Count -eq $sel.Count) "tabs=$($tabs.Count) selected=$($sel.Count) visible=$($visible.Count)"
            # Shift+F10 opens Commander's own selection menu, not the shell's (NAV-01) [Action:panel.explorer]
            $before = [FdStage]::TopWindows()
            [void](Send-StageChord $s.Hwnd 'Shift+F10' 1200)
            $after = @([FdStage]::TopWindows() | Where-Object { $before -notcontains $_ })
            # the shell's menu (IContextMenu + TrackPopupMenu) is a #32768 window even inside Commander's own process;
            # Commander's own menu is a WPF popup of its process
            $shell = @($after | Where-Object { [FdStage]::ClassOf($_) -eq '#32768' })
            $own = @($after | Where-Object { [FdStage]::ProcessOf($_) -eq $s.Process.Id -and [FdStage]::ClassOf($_) -ne '#32768' })
            if ($shell.Count) { [void](Send-StageChord $s.Hwnd 'Esc' 300) }
            Add-StageResult 'live:shift-f10-selection-menu' ($shell.Count -eq 0 -and $own.Count -gt 0) "own windows=$($own.Count) shell menus=$($shell.Count) ($(@($after | ForEach-Object { [FdStage]::ClassOf($_) }) -join ', '))"
            [void](Send-StageChord $s.Hwnd 'Esc' 300); [void](Send-StageChord $s.Hwnd 'Esc' 300)
            foreach ($h in $shell) { [FdStage]::Close($h) }
        }
        $err = Get-StageNewErrors
        Add-StageResult 'live:no-error-log' (-not $err) $(if ($err) { (($err -split "`r?`n" | Select-Object -First 3) -join ' | ') } else { 'no new error-log lines' })
    } finally { Stop-StageCommander $s }

    # sorting and underscores in every language (PNL-06, PNL-04)
    $s = Start-Live $Combo @($c.Sort)
    if ($s) {
        try {
            $p = @(Wait-LivePanels $s 8000)
            if ($p.Count) {
                $names = Get-PanelNames $p[0]
                $dirs = @('dir1', 'dir2', 'dir10'); $files = @([IO.Directory]::GetFiles($c.Sort) | ForEach-Object { [IO.Path]::GetFileName($_) })
                $stems = -not (@($names | Where-Object { $_ -match '\.txt$' }).Count)
                if ($stems) { $files = @($files | ForEach-Object { [IO.Path]::GetFileNameWithoutExtension($_) }) }
                $expect = @(Get-StageNaturalOrder $dirs) + @(Get-StageNaturalOrder $files)
                $actual = @($names | Where-Object { $expect -contains $_ })
                Add-StageResult 'live:natural-sort-order' (($actual -join '|') -eq ($expect -join '|')) "shown: $($actual -join ', ') / expected: $($expect -join ', ')"
            }
        } finally { Stop-StageCommander $s }
    }
    $s = Start-Live $Combo @($c.Under)
    if ($s) {
        try {
            $null = Wait-LivePanels $s 8000
            # the rows can be there before the path bar is laid out: read again for up to 6 s
            $sw = [Diagnostics.Stopwatch]::StartNew()
            do {
                $els = @(Get-StageElements $s.Hwnd 12 6000)
                $crumb = @($els | Where-Object { $_.Name -eq 'left_folder_a' }).Count -gt 0
                if (-not $crumb) { Start-Sleep -Milliseconds 400 }
            } while (-not $crumb -and $sw.ElapsedMilliseconds -lt 6000)
            $eaten = @(Find-StageEatenUnderscores $els)
            Add-StageResult 'live:underscores-kept' ($eaten.Count -eq 0 -and $crumb) "crumb 'left_folder_a' readable=$crumb; eaten: $(if ($eaten.Count) { $eaten -join '; ' } else { 'none' })"
        } finally { Stop-StageCommander $s }
    }
}

function Invoke-LiveOnce($Combo, $c) {
    # two folders on the command line (STG-01)
    Invoke-Guarded 'live:two-folder-args' {
    $s = Start-Live $Combo @($c.Left, $c.Right)
    if ($s) {
        try {
            $p = @(Wait-LivePanels $s 8000)
            $l = @(if ($p.Count -ge 1) { Get-PanelNames $p[0] }); $r = @(if ($p.Count -ge 2) { Get-PanelNames $p[1] })
            $okL = @($l | Where-Object { $_ -like 'left-marker*' }).Count -gt 0; $okR = @($r | Where-Object { $_ -like 'right-marker*' }).Count -gt 0
            Add-StageResult 'live:two-folder-args' ($okL -and $okR) "left shows A_left=$okL, right shows B_right=$okR (left: $(($l | Select-Object -First 4) -join ', '); right: $(($r | Select-Object -First 4) -join ', '))"
        } finally { Stop-StageCommander $s }
    } else { Add-StageResult 'live:two-folder-args' $false 'no window with two folder arguments' }
    }

    # --settings <dir> with a folder (STG-01): the settings of that folder (Norton blue) and the folder
    Invoke-Guarded 'live:settings-and-folder-args' {
    $beside = Join-Path (Split-Path $script:CmdExe -Parent) 'settings'
    Remove-StageTree $beside
    $set = New-StageSettings $script:SettingsRoot 'norton-commander'
    $s = Start-Live $Combo @($c.Left) -Arguments @('--settings', $set) -NoSettingsEnv
    if ($s) {
        try {
            $p = @(Wait-LivePanels $s 8000)
            $dialog = @(Get-StageNewWindows $s @($s.Hwnd)).Count
            $l = @(if ($p.Count) { Get-PanelNames $p[0] })
            $okF = @($l | Where-Object { $_ -like 'left-marker*' }).Count -gt 0
            $blue = $false
            if ($p.Count) {
                $r = $p[0].Element.Current.BoundingRectangle
                $bmpL = Get-StageLuma ([int]($r.X + $r.Width / 2)) ([int]($r.Y + $r.Height - 40)) 30 20
                $blue = $bmpL -ge 0 -and $bmpL -lt 0.25
            }
            Add-StageResult 'live:settings-and-folder-args' ($okF -and $dialog -eq 0 -and $blue) "folder shown=$okF, first-start or other window=$dialog, Norton look from --settings=$blue"
        } finally { Stop-StageCommander $s; Remove-StageTree $beside }
    } else { Add-StageResult 'live:settings-and-folder-args' $false 'no window with --settings <dir> <folder>' }
    }

    # system junctions of the profile hidden (STG-10)
    Invoke-Guarded 'live:no-junctions-shown' {
    $junctions = @(Get-ChildItem -LiteralPath $env:USERPROFILE -Force -Directory -ErrorAction SilentlyContinue | Where-Object { ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -and ($_.Attributes -band [IO.FileAttributes]::Hidden) -and ($_.Attributes -band [IO.FileAttributes]::System) } | ForEach-Object { $_.Name })
    if ($junctions.Count) {
        $s = Start-Live $Combo @($env:USERPROFILE)
        if ($s) {
            try {
                $p = @(Wait-LivePanels $s 8000)
                $shown = @(if ($p.Count) { Get-PanelNames $p[0] | Where-Object { $junctions -contains $_ } })
                Add-StageResult 'live:no-junctions-shown' ($p.Count -and $shown.Count -eq 0) "system junctions shown: $($shown.Count) of $($junctions.Count) ($($shown -join ', '))"
            } finally { Stop-StageCommander $s }
        }
    } else { Add-StageResult 'live:no-junctions-shown' -Status SKIP -Detail 'the profile has no hidden system junctions' }
    }

    # deep path: the current folder's crumb stays visible (PNL-08)
    Invoke-Guarded 'live:deep-path-crumb-visible' {
    $s = Start-Live $Combo @($c.Deep)
    if ($s) {
        try {
            $p = @(Wait-LivePanels $s 8000)
            $leafName = Split-Path $c.Deep -Leaf
            $els = @(Get-StageElements $s.Hwnd 12 6000)
            $crumb = @($els | Where-Object { $_.Name -eq $leafName -and $_.Type -in @('Button', 'Text') } | Select-Object -First 1)
            $inside = $crumb.Count -and -not $crumb[0].Offscreen -and $p.Count -and $crumb[0].X -ge ($p[0].X - 2) -and ($crumb[0].X + $crumb[0].W) -le ($p[0].X + $p[0].W + 4)
            Add-StageResult 'live:deep-path-crumb-visible' ([bool]$inside) "current folder crumb found=$($crumb.Count -gt 0) inside the panel=$([bool]$inside)"
        } finally { Stop-StageCommander $s }
    }
    }

    # a folder past 260 characters lists its files (PNL-14)
    Invoke-Guarded 'live:long-path-folder-lists' {
    $s = Start-Live $Combo @($c.Long)
    if ($s) {
        try {
            $p = @(Wait-LivePanels $s 8000)
            $rows = if ($p.Count) { @(Get-PanelNames $p[0] | Where-Object { $_ -like 'long_*' }).Count } else { 0 }
            Add-StageResult 'live:long-path-folder-lists' ($rows -ge 30) "path length $($c.Long.Length); files listed $rows of 30"
        } finally { Stop-StageCommander $s }
    } else { Add-StageResult 'live:long-path-folder-lists' $false "no window for a $($c.Long.Length)-character folder" }
    }

    # marks survive a reread (PNL-05)
    Invoke-Guarded 'live:marks-survive-reread' {
    $s = Start-Live $Combo @($c.Marks)
    if ($s) {
        try {
            $null = Wait-LivePanels $s 8000
            [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all') 700)
            $before = @(Get-StageAllRowNames (Get-StagePanels $s.Hwnd 1)[0] | Where-Object { $_ -match 'marked|отмечен|позначен|markiert|marqué' }).Count
            [IO.File]::WriteAllText((Join-Path $c.Marks 'appeared.tmp'), 'x')
            [void](Send-StageChord $s.Hwnd (Get-Chord 'panel.reread') 1500)
            $after = @(Get-StageAllRowNames (Get-StagePanels $s.Hwnd 1)[0] | Where-Object { $_ -match 'marked|отмечен|позначен|markiert|marqué' }).Count
            Add-StageResult 'live:marks-survive-reread' ($before -ge 20 -and $after -ge $before) "marked before reread=$before after=$after"
        } finally { Stop-StageCommander $s; Remove-Item -LiteralPath (Join-Path $c.Marks 'appeared.tmp') -Force -ErrorAction SilentlyContinue }
    }
    }

    # first start without Total Commander offers no take-over (UI-12)
    Invoke-Guarded 'live:first-start-tc-button-disabled' {
    $tc = (Test-Path 'HKCU:\Software\Ghisler') -or (Test-Path (Join-Path $env:APPDATA 'GHISLER')) -or (Test-Path 'C:\Program Files\totalcmd')
    if ($tc) { Add-StageResult 'live:first-start-tc-button-disabled' -Status SKIP -Detail 'Total Commander is installed on the stage' }
    else {
        $s = Start-Live $Combo @($c.Left) -FirstStart
        if ($s) {
            try {
                # Without Total Commander the first start does not ask about it at all; a disabled choice is as good.
                $found = $null; $welcome = [IntPtr]::Zero
                $sw = [Diagnostics.Stopwatch]::StartNew()
                while ($welcome -eq [IntPtr]::Zero -and $sw.ElapsedMilliseconds -lt 8000) {
                    Start-Sleep -Milliseconds 500
                    foreach ($h in [FdStage]::WindowsOf($s.Process.Id)) { if ([FdStage]::Title($h) -like 'Welcome to FileDO Commander*') { $welcome = $h } }
                }
                $asked = @()
                if ($welcome -ne [IntPtr]::Zero) {
                    Start-Sleep -Milliseconds 500
                    $asked = @(Get-StageElements $welcome 14 4000)
                    $hit = @($asked | Where-Object { $_.Name -like 'Show what will be taken*' } | Select-Object -First 1)
                    if ($hit.Count) { $found = $hit[0] }
                }
                if (-not $found -and @($asked | Where-Object { $_.Name -eq 'Done' }).Count) {
                    Add-StageResult 'live:first-start-tc-button-disabled' $true 'the first start window has no take-over question without Total Commander'
                } elseif ($found) {
                    $enabled = $found.Element.Current.IsEnabled
                    Add-StageResult 'live:first-start-tc-button-disabled' (-not $enabled) "take-over choice enabled=$enabled without Total Commander"
                } else { Add-StageResult 'live:first-start-tc-button-disabled' -Status BLOCKED -Detail 'first start window or its take-over choice not found' }
            } finally { Stop-StageCommander $s }
        }
    }
    }

    # follow-windows follows a live light/dark switch (UI-10)
    Invoke-Guarded 'live:follow-windows-theme-switch' {
    $orig = Get-StageAppsTheme
    try {
        Set-StageAppsTheme $true
        $fw = [pscustomobject]@{ lang = 'en'; theme = 'auto'; scheme = 'follow-windows' }
        $s = Start-Live $fw @($c.Marks)
        if ($s) {
            try {
                $p = @(Wait-LivePanels $s 8000)
                if (-not $p.Count) { Add-StageResult 'live:follow-windows-theme-switch' -Status BLOCKED -Detail 'no panel list found'; return }
                $r = $p[0].Element.Current.BoundingRectangle
                $probe = { Get-StageLuma ([int]($r.X + $r.Width / 2)) ([int]($r.Y + $r.Height - 60)) 40 30 }
                $l1 = & $probe
                Set-StageAppsTheme $false; Start-Sleep -Milliseconds 2500
                $l2 = & $probe
                Add-StageResult 'live:follow-windows-theme-switch' ($l1 -gt 0.5 -and $l2 -ge 0 -and $l2 -lt 0.45) "panel luma light=$l1 then dark=$l2"
            } finally { Stop-StageCommander $s }
        }
    } finally { Set-StageAppsTheme $orig }
    }
}

# Jobs from the window: F5 of 10,000 files with UI latency, progress, Ctrl+Z twice, self-nesting, a missing
# destination, a network delete.
function Invoke-LiveJobs($Combo, $c) {
    $jobs = Join-Path $script:Work 'live-jobs'; Remove-StageTree $jobs
    $dst = (New-Item -ItemType Directory -Force -Path (Join-Path $jobs 'dst')).FullName
    Invoke-Guarded 'live:ui-latency-during-job' {
    $s = Start-Live $Combo @($c.Flat)
    if (-not $s) { foreach ($id in 'live:ui-latency-during-job', 'live:job-progress-shown', 'live:ctrlz-twice-one-undo') { Add-StageResult -Id $id -Status BLOCKED -Detail 'no window' }; return }
    try {
        $null = Wait-LivePanels $s 15000 50
        $okDst = Set-LivePanelFolder $s $dst -Right
        [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all') 800)
        [void](Send-StageChord $s.Hwnd 'F5' 200)
        $dlg = Wait-LiveDialog $s 5000
        if ($dlg -ne [IntPtr]::Zero) { [void](Send-StageChord $dlg 'Enter' 300) }
        # the marked files of the left panel land in the right panel's folder itself
        $target = $dst
        # progress is looked for twice a second (a 1000-file job lasts about 3 s); the window is pinged in between
        $script:LiveProgress = ''; $script:LiveScanAt = 500
        $jobClock = [Diagnostics.Stopwatch]::StartNew()
        $lat = Measure-LiveLatency $s ([int]$Limits.loadStepMaxMs) {
            if (-not $script:LiveProgress -and $jobClock.ElapsedMilliseconds -gt $script:LiveScanAt) {
                $script:LiveScanAt = $jobClock.ElapsedMilliseconds + 500
                foreach ($h in [FdStage]::WindowsOf($s.Process.Id)) {
                    $hit = @(Get-StageElements $h 14 4000 -SkipPanelRows | Where-Object { $_.Type -eq 'ProgressBar' -or $_.Name -match '\d+\s?%' } | Select-Object -First 1)
                    if ($hit.Count) { $script:LiveProgress = "$($hit[0].Type) '$($hit[0].Name)'"; break }
                }
            }
            (Get-StageFileCount $target) -ge $c.FlatCount
        }
        $progress = [bool]$script:LiveProgress
        $copied = Get-StageFileCount $target
        Add-StageResult 'live:ui-latency-during-job' ($lat.Hung -eq 0 -and $lat.Max -le [long]$Limits.uiLatencyMaxMs -and $copied -eq $c.FlatCount) "F5 of $($c.FlatCount) files (right panel set=$okDst, dialog=$($dlg -ne [IntPtr]::Zero)): copied $copied in $($lat.Ms) ms; window answer max $($lat.Max) ms p95 $($lat.P95) ms, no answer $($lat.Hung) time(s) (max $($Limits.uiLatencyMaxMs))"
        Add-StageResult 'live:job-progress-shown' $progress "progress seen while the job ran: $(if ($progress) { $script:LiveProgress } else { 'none' })"
        Save-LiveShot 'job-done'
        # Ctrl+Z twice makes one undo (OPS-03)
        Start-Sleep -Seconds 2
        $t0 = Get-Date
        [void](Send-StageChord $s.Hwnd 'Ctrl+Z' 40); [void](Send-StageChord $s.Hwnd 'Ctrl+Z' 600)
        $confirmed = Confirm-LiveUndo $s 2500
        # once more while that undo still runs: it must start nothing, and a second question is answered too
        [void](Send-StageChord $s.Hwnd 'Ctrl+Z' 600)
        $again = Confirm-LiveUndo $s 1500
        $wait = [Diagnostics.Stopwatch]::StartNew()
        while ($wait.ElapsedMilliseconds -lt 60000 -and (Get-StageFileCount $target) -gt 0) { Start-Sleep -Milliseconds 500 }
        Start-Sleep -Seconds 3
        $undos = @(Get-StageHistUndos $t0)
        $left = Get-StageFileCount $target
        Add-StageResult 'live:ctrlz-twice-one-undo' ($undos.Count -eq 1 -and $left -eq 0) "undo runs after Ctrl+Z twice: $($undos.Count), confirmed=$confirmed, asked again=$again (exit codes $(@($undos | ForEach-Object { $_.exitCode }) -join ',')); files left in the destination: $left"
        Close-StageExtraWindows $s | Out-Null
    } finally { Stop-StageCommander $s }
    }

    # the job host's places as the owner presses them: F5/F6, destination typed, then Background or Queue (F2 name);
    # Commander starts FileDO in the tray itself (cold start) and hands each job as its own
    # [Action:files.copyBackground] [Action:files.copyQueue] [Action:files.moveBackground] [Action:files.moveQueue]
    Invoke-Guarded 'load:job-host-places' {
    Stop-StageFileDoProcesses
    $hp = Join-Path $jobs 'places'
    $n = [int](500 / $script:Scale)
    $cases = @(
        @{ Name = 'copy-line'; Action = 'files.copy'; Button = 1 }, @{ Name = 'copy-queue'; Action = 'files.copy'; Button = 2 },
        @{ Name = 'move-line'; Action = 'files.move'; Button = 1 }, @{ Name = 'move-queue'; Action = 'files.move'; Button = 2 }
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    foreach ($k in $cases) {
        $k['Src'] = Join-Path $hp "$($k.Name)-src"; New-StageFiles $k.Src $n 'hp_{0:D4}.txt'
        $k['Dst'] = Join-Path $hp "$($k.Name)-dst"; $k['Handed'] = 'no window'
        $s = Start-Live $Combo @($k.Src)
        if (-not $s) { continue }
        try {
            $null = Wait-LivePanels $s 10000 2
            [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all' (Get-StageProp $Combo 'keys')) 600)
            [void](Send-StageChord $s.Hwnd (Get-Chord $k.Action (Get-StageProp $Combo 'keys')) 200)
            $dlg = Wait-LiveDialog $s 5000
            if ($dlg -eq [IntPtr]::Zero) { $k['Handed'] = 'no dialog'; continue }
            $els = @(Get-StageElements $dlg 12 2000)
            $edit = @($els | Where-Object { $_.Id -eq 'help:destination' } | Select-Object -First 1)
            $typed = $edit.Count -and (Set-StageElementValue $edit[0].Element $k.Dst)
            $buttons = @($els | Where-Object { $_.Type -eq 'Button' })
            $at = -1; for ($i = 0; $i -lt $buttons.Count; $i++) { if ($buttons[$i].Id -eq 'help:start') { $at = $i; break } }
            if (-not $typed -or $at -lt 0 -or $at + $k.Button -ge $buttons.Count) { $k['Handed'] = "dialog without destination ($typed) or buttons ($at of $($buttons.Count))"; [void](Send-StageChord $dlg 'Esc' 300); continue }
            $known = [IntPtr[]]@($s.Hwnd, $dlg)
            Invoke-StageElement $buttons[$at + $k.Button].Element
            $k['Handed'] = "pressed '$($buttons[$at + $k.Button].Name)'"
            if ($k.Button -eq 2) {
                $qp = @(Wait-StageNewWindow $s $known 4000)
                # the editable combo box: its inner text box first, then the box itself
                $box = @(if ($qp.Count) { Get-StageElements $qp[0] 8 400 | Where-Object { $_.Type -in 'ComboBox', 'Edit' } | Sort-Object { if ($_.Type -eq 'Edit') { 0 } else { 1 } } })
                $named = $false
                foreach ($bx in $box) { if (Set-StageElementValue $bx.Element 'StageQ') { $named = $true; break } }
                if ($qp.Count) { [void](Send-StageChord $qp[0] 'Enter' 400) }
                $k['Handed'] += "; queue named=$named"
            }
            $w = [Diagnostics.Stopwatch]::StartNew()
            while ($w.ElapsedMilliseconds -lt [long]$Limits.loadStepMaxMs -and (Get-StageFileCount $k.Dst) -lt $n) { Start-Sleep -Milliseconds 500 }
            Close-StageExtraWindows $s | Out-Null
        } finally { Stop-StageCommander $s }
    }
    $done = @($cases | Where-Object { (Get-StageFileCount $_.Dst) -eq $n -and ($_.Action -ne 'files.move' -or (Get-StageFileCount $_.Src) -eq 0) })
    $placesDetail = @($cases | ForEach-Object { "$($_.Name): $($_.Handed); in destination $(Get-StageFileCount $_.Dst)/$n, left in source $(Get-StageFileCount $_.Src)" })
    Add-StageResult 'load:job-host-places' ($done.Count -eq $cases.Count) "through Commander's dialog and FileDO in the tray in $($sw.ElapsedMilliseconds) ms - $($placesDetail -join ' | ')"
    Stop-StageFileDoProcesses
    }

    # copy into a missing folder creates it (OPS-06)
    Invoke-Guarded 'live:copy-to-missing-folder' {
    $src = Join-Path $jobs 'one'; New-StageFiles $src 3 'one_{0}.txt'
    $missing = Join-Path $jobs ('missing-' + [guid]::NewGuid().ToString('N').Substring(0, 6) + '\deeper')
    $s = Start-Live $Combo @($src)
    if ($s) {
        try {
            $null = Wait-LivePanels $s 8000
            [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all') 600)
            [void](Send-StageChord $s.Hwnd 'F5' 200)
            $dlg = Wait-LiveDialog $s 5000
            $set = $false
            if ($dlg -ne [IntPtr]::Zero) {
                $edit = @(Get-StageElements $dlg 10 2000 | Where-Object { $_.Type -eq 'Edit' } | Select-Object -First 1)
                if ($edit.Count) { $set = Set-StageElementValue $edit[0].Element $missing }
                [void](Send-StageChord $dlg 'Enter' 300)
            }
            $w = [Diagnostics.Stopwatch]::StartNew()
            while ($w.ElapsedMilliseconds -lt 20000 -and (Get-StageFileCount $missing) -lt 3) { Start-Sleep -Milliseconds 400 }
            Add-StageResult 'live:copy-to-missing-folder' ((Get-StageFileCount $missing) -eq 3) "dialog=$($dlg -ne [IntPtr]::Zero) destination typed=$set; files in the new folder: $(Get-StageFileCount $missing) of 3"
            Close-StageExtraWindows $s | Out-Null
        } finally { Stop-StageCommander $s }
    }
    }

    # a folder into its own subfolder is refused (OPS-04)
    Invoke-Guarded 'live:self-nesting-refused' {
    $parent = Join-Path $jobs 'nest'; $x = Join-Path $parent 'X'; New-StageFiles $x 2 'x_{0}.txt'; $sub = (New-Item -ItemType Directory -Force -Path (Join-Path $x 'sub')).FullName
    $s = Start-Live $Combo @($parent)
    if ($s) {
        try {
            $null = Wait-LivePanels $s 8000
            $okSub = Set-LivePanelFolder $s $sub -Right
            [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all') 600)
            [void](Send-StageChord $s.Hwnd 'F5' 200)
            $dlg = Wait-LiveDialog $s 4000
            if ($dlg -ne [IntPtr]::Zero) { [void](Send-StageChord $dlg 'Enter' 300) }
            Start-Sleep -Seconds 6
            $nested = Test-Path -LiteralPath (Join-Path $sub 'X')
            $eng = Invoke-StageFileDo -Exe $script:FileDo -Arguments @('copy', '--items-from', (Write-StageList (Join-Path $jobs 'nest.txt') @($x)), $sub, '--json', 'nohist') -TimeoutMs 30000
            $engNested = Test-Path -LiteralPath (Join-Path $sub 'X\sub')
            Add-StageResult 'live:self-nesting-refused' (-not $nested -and $eng.Exit -ne 0 -and -not $engNested) "window: copy into own subfolder created=$nested (right panel set=$okSub); filedo copy exit=$($eng.Exit) nested=$engNested"
            Close-StageExtraWindows $s | Out-Null
        } finally { Stop-StageCommander $s }
    }
    }

    # delete on a network folder asks and the window keeps answering (OPS-05)
    Invoke-Guarded 'live:unc-delete-asks' {
    $share = "\\localhost\$($script:ShareName)"
    if (Test-Path -LiteralPath $share) {
        $uncDir = Join-Path $share 'unc-del'; Remove-StageTree $uncDir; New-StageFiles $uncDir 3 'u_{0}.txt'
        $s = Start-Live $Combo @($uncDir)
        if ($s) {
            try {
                $null = Wait-LivePanels $s 10000
                [void](Send-StageChord $s.Hwnd (Get-Chord 'mark.all') 600)
                [void](Send-StageChord $s.Hwnd 'F8' 0)
                $lat = Measure-LiveLatency $s 3000
                $q = @([FdStage]::WindowsOf($s.Process.Id) | Where-Object { $_ -ne $s.Hwnd })
                foreach ($h in $q) { [void](Send-StageChord $h 'Esc' 300) }
                Start-Sleep -Seconds 2
                $left = Get-StageFileCount $uncDir
                Add-StageResult 'live:unc-delete-asks' ($q.Count -gt 0 -and $left -eq 3 -and $lat.Hung -eq 0 -and $lat.Max -le 1000) "question shown=$($q.Count -gt 0); files left after Esc=$left of 3; window answer max $($lat.Max) ms, no answer $($lat.Hung) time(s)"
                Close-StageExtraWindows $s | Out-Null
            } finally { Stop-StageCommander $s }
        }
    } else { Add-StageResult 'live:unc-delete-asks' -Status BLOCKED -Detail "share $share missing (run -Phase setup elevated first)" }
    }

    $leaks = @(Get-ChildItem -LiteralPath $script:RunsDir -Recurse -Force -File -ErrorAction SilentlyContinue -Include '*.settled', '*.tool', '*.redo', '*.tool.txt')
    Add-StageResult 'live:no-run-temp-leaks' ($leaks.Count -eq 0) "run files left: $($leaks.Count)$(if ($leaks.Count) { ' - ' + (($leaks | Select-Object -First 5 | ForEach-Object { $_.Name }) -join ', ') })"
}

function Invoke-LivePhase {
    $script:PhaseName = 'live'
    $c = Initialize-StageCorpus
    Stop-StageFileDoProcesses
    $matrix = @($script:Inv.liveMatrix); if ($Quick) { $matrix = @($matrix | Select-Object -First 2) }
    try {
        $first = $true
        foreach ($m in $matrix) {
            $combo = [pscustomobject]@{ lang = $m.lang; theme = $m.theme; scheme = $m.scheme; keys = $(if ($m.scheme -eq 'norton-commander') { 'nc' } else { 'tc' }) }
            $script:ComboName = Get-ComboName $combo
            Write-StageLog "live: $($script:ComboName)"
            Invoke-Guarded 'live:combo' { Invoke-LiveChecksPerCombo $combo $c $first }
            if ($first) { Invoke-Guarded 'live:once' { Invoke-LiveOnce $combo $c }; Invoke-Guarded 'live:jobs' { Invoke-LiveJobs $combo $c } }
            $first = $false
        }
    } finally { $script:ComboName = ''; Restore-StageFileDoPrefs; Stop-StageFileDoProcesses }
}

# ============================================================================================================
# Phase: sweep - every keyed action and every main-menu item
# ============================================================================================================

function Test-SweepSkip([string]$Id) {
    if (@($script:Inv.sweep.skipActions) -contains $Id) { return $true }
    foreach ($p in @($script:Inv.sweep.skipPrefixes)) { if ($Id.StartsWith($p, [StringComparison]::Ordinal)) { return $true } }
    return $false
}

function Invoke-SweepStep($State, [string]$Label, [scriptblock]$Act) {
    $s = $State.S
    $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id))
    $before = [FdStage]::TopWindows()
    [void](Get-StageNewErrors)
    & $Act
    Start-Sleep -Milliseconds ([int]$Limits.sweepSettleMs)
    if ($s.Process.HasExited) { $State.Crashes.Add("$Label (exit $('0x{0:X}' -f $s.Process.ExitCode))"); Save-LiveShot "crash-$($script:ComboName)-$Label"; return $false }
    $ping = [FdStage]::Ping($s.Hwnd, 5000)
    if ($ping -lt 0) { $State.Hangs.Add($Label); Save-LiveShot "hang-$($script:ComboName)-$Label"; return $false }
    $err = Get-StageNewErrors
    if ($err) { $State.Errors.Add("${Label}: $(($err -split "`r?`n" | Select-Object -First 1))") }
    foreach ($h in @(Get-StageNewWindows $s $known)) {
        $title = [FdStage]::Title($h)
        if ($State.Dark -and [FdStage]::Captioned($h)) {
            $dt = [FdStage]::DarkTitle($h)
            if ($dt -ne 1) { $State.Light.Add("$Label -> '$title' dark=$dt") }
        }
        $els = @(Get-StageElements $h 12 2500)
        foreach ($f in (Test-StageWindowLint $els $State.Lang)) { $State.Lint.Add("$Label -> '$title': $f") }
    }
    # a window another program opened for the action (Explorer, a shell menu): closed, never judged
    foreach ($h in @([FdStage]::TopWindows() | Where-Object { $before -notcontains $_ -and [FdStage]::ProcessOf($_) -ne $s.Process.Id })) {
        if ([FdStage]::ClassOf($h) -eq '#32768') { [void](Send-StageChord $s.Hwnd 'Esc' 200) } else { $State.Foreign.Add("$Label -> $([FdStage]::ClassOf($h)) '$([FdStage]::Title($h))'"); [FdStage]::Close($h) }
    }
    if (-not (Close-StageExtraWindows $s)) { $State.Stuck.Add($Label) }
    [void](Send-StageChord $s.Hwnd 'Esc' 150)
    return $true
}

function Start-SweepSession($State, $Combo, $c) {
    if ($State.S) { Stop-StageCommander $State.S }
    # a fresh copy of the sweep folder per start: a delete or rename an action makes never changes the corpus
    $here = Join-Path $script:Work "sweep-run\$($Combo.lang)-$($Combo.theme)"
    Remove-StageTree $here; Copy-StageTree $c.Sweep $here
    Remove-StageTree $State.Target; [IO.Directory]::CreateDirectory($State.Target) | Out-Null
    $State.S = Start-Live $Combo @($here)
    if ($State.S) {
        $null = Wait-LivePanels $State.S 8000
        $State.Starts++
        # the right panel on a scratch copy of the sweep folder: copy and move actions land there
        $null = Set-LivePanelFolder $State.S $State.Target -Right
    }
    return [bool]$State.S
}

function Test-StageMenuLevelFits([object[]]$Items, [double]$PanelHeight) {
    if ($Items.Count -le 9) { return @{ Fits = $true; Limit = 9 } }
    if ($PanelHeight -le 0) { return @{ Fits = $false; Limit = 9 } }
    $heights = @($Items | ForEach-Object {
            try { $_.Current.BoundingRectangle.Height } catch { 0.0 }
        } | Where-Object { $_ -gt 4 -and $_ -lt 200 } | Sort-Object)
    if ($heights.Count -eq 0) { return @{ Fits = $false; Limit = 9 } }
    $rowHeight = [double]$heights[[int][Math]::Floor($heights.Count / 2)]
    $limit = [Math]::Max(4, [int][Math]::Floor($PanelHeight / $rowHeight)) + 2
    return @{ Fits = ($Items.Count -le $limit); Limit = $limit }
}

function Invoke-SweepCombo($Combo, $c, [bool]$Menus) {
    $State = [pscustomobject]@{
        S = $null; Lang = $Combo.lang; Dark = ($Combo.theme -eq 'dark'); Starts = 0
        Target = (New-Item -ItemType Directory -Force -Path (Join-Path $script:Work "sweep-target\$($Combo.lang)-$($Combo.theme)")).FullName
        Crashes = [System.Collections.Generic.List[string]]::new(); Hangs = [System.Collections.Generic.List[string]]::new()
        Errors = [System.Collections.Generic.List[string]]::new(); Lint = [System.Collections.Generic.List[string]]::new()
        Light = [System.Collections.Generic.List[string]]::new(); Foreign = [System.Collections.Generic.List[string]]::new()
        Stuck = [System.Collections.Generic.List[string]]::new()
        Pressed = [System.Collections.Generic.List[string]]::new(); Skipped = [System.Collections.Generic.List[string]]::new()
        MenuItems = [System.Collections.Generic.List[string]]::new()
    }
    if (-not (Start-SweepSession $State $Combo $c)) { Add-StageResult 'sweep:keys' -Status BLOCKED -Detail 'Commander did not start'; return }
    try {
        # keys: the scheme's own table, then shared and fixed keys
        $own = if ($Combo.keys -eq 'nc') { 'NortonDosKeys' } else { 'TotalCommanderKeys' }
        $seen = [System.Collections.Generic.HashSet[string]]::new()
        $n = 0
        foreach ($t in @(if (-not $SweepMenusOnly) { $own, 'SharedKeys', 'Fixed' })) {
            foreach ($b in $script:KeyTables[$t]) {
                if (-not $seen.Add($b.Chord)) { continue }
                if ((Test-SweepSkip $b.Id) -or -not (ConvertTo-StageChord $b.Chord)) { $State.Skipped.Add("$($b.Chord)=$($b.Id)"); continue }
                if (-not $State.S -or $State.S.Process.HasExited -or ($n -gt 0 -and $n % 30 -eq 0)) { if (-not (Start-SweepSession $State $Combo $c)) { break } }
                $n++
                $chord = $b.Chord
                $ok = Invoke-SweepStep $State "$chord=$($b.Id)" { [void](Send-StageChord $State.S.Hwnd $chord 0) }
                $State.Pressed.Add("$chord=$($b.Id)")
                if (-not $ok) { [void](Start-SweepSession $State $Combo $c) }
            }
        }
        Add-StageResult 'sweep:keys' ($State.Crashes.Count + $State.Hangs.Count + $State.Errors.Count -eq 0) "pressed $($State.Pressed.Count), skipped $($State.Skipped.Count), starts $($State.Starts); crashes: $($State.Crashes -join ', '); hangs: $($State.Hangs -join ', '); error log: $(($State.Errors | Select-Object -First 5) -join ' || ')"

        if ($Menus) {
            $crash0 = $State.Crashes.Count; $hang0 = $State.Hangs.Count; $err0 = $State.Errors.Count
            [void](Start-SweepSession $State $Combo $c)
            $names = $script:ActionNames[$Combo.lang]
            $tops = @(Get-StageElements $State.S.Hwnd 6 3000 | Where-Object { $_.Type -eq 'MenuItem' -and $_.Depth -le 3 } | ForEach-Object { $_.Name })
            $panelHeight = 0.0
            $panels = @(Get-StagePanels $State.S.Hwnd 0)
            if ($panels.Count) {
                try {
                    $pr = $panels[0].Element.Current.BoundingRectangle
                    if (-not [double]::IsInfinity($pr.Height) -and $pr.Height -gt 0) { $panelHeight = [double]$pr.Height }
                } catch {}
            }
            $overLimit = [System.Collections.Generic.List[string]]::new()
            foreach ($top in $tops) {
                $topEl = @(Get-StageElements $State.S.Hwnd 6 3000 | Where-Object { $_.Type -eq 'MenuItem' -and $_.Name -eq $top } | Select-Object -First 1)
                if (-not $topEl.Count) { continue }
                [void](Expand-StageElement $topEl[0].Element); Start-Sleep -Milliseconds 400
                $level1 = @(Get-StageChildren $topEl[0].Element 'MenuItem')
                $fit1 = Test-StageMenuLevelFits $level1 $panelHeight
                if (-not $fit1.Fits) { $overLimit.Add("menu '$top' has $($level1.Count) direct items (limit $($fit1.Limit))") }
                foreach ($f in @(Test-StageText $top $Combo.lang)) { $State.Lint.Add("menu '$top': $f") }
                $targets = [System.Collections.Generic.List[object]]::new()
                foreach ($el1 in $level1) {
                    $name1 = $el1.Current.Name
                    foreach ($f in @(Test-StageText $name1 $Combo.lang)) { $State.Lint.Add("menu '$top' > '$name1': $f") }
                    if (Expand-StageElement $el1) {
                        Start-Sleep -Milliseconds 250
                        $level2 = @(Get-StageChildren $el1 'MenuItem')
                        $fit2 = Test-StageMenuLevelFits $level2 $panelHeight
                        if (-not $fit2.Fits) { $overLimit.Add("menu '$top' > '$name1' has $($level2.Count) direct items (limit $($fit2.Limit))") }
                        foreach ($el2 in $level2) {
                            $name2 = $el2.Current.Name
                            foreach ($f in @(Test-StageText $name2 $Combo.lang)) { $State.Lint.Add("menu '$top' > '$name1' > '$name2': $f") }
                            if ($names.ContainsKey($name2)) {
                                $targets.Add([pscustomobject]@{ Group = $name1; Item = $name2; Id = $names[$name2] })
                            }
                        }
                        [void](Close-StageElement $el1)
                    } elseif ($names.ContainsKey($name1)) {
                        $targets.Add([pscustomobject]@{ Group = $null; Item = $name1; Id = $names[$name1] })
                    } else {
                        $State.Skipped.Add("menu '$top' > '$name1' (caption of no known action)")
                    }
                }
                [void](Close-StageElement $topEl[0].Element); [void](Send-StageChord $State.S.Hwnd 'Esc' 150)
                foreach ($t in $targets) {
                    $id = $t.Id
                    if (Test-SweepSkip $id) { $State.Skipped.Add("menu $id"); continue }
                    if (-not $State.S -or $State.S.Process.HasExited) { if (-not (Start-SweepSession $State $Combo $c)) { break } }
                    $topName = $top; $groupName = $t.Group; $itemName = $t.Item
                    $ok = Invoke-SweepStep $State "menu:$id" {
                        $te = @(Get-StageElements $State.S.Hwnd 6 3000 | Where-Object { $_.Type -eq 'MenuItem' -and $_.Name -eq $topName } | Select-Object -First 1)
                        if ($te.Count -and (Expand-StageElement $te[0].Element)) {
                            Start-Sleep -Milliseconds 300
                            if ($groupName) {
                                $ge = @(Get-StageChildren $te[0].Element 'MenuItem' | Where-Object { $_.Current.Name -eq $groupName } | Select-Object -First 1)
                                if ($ge.Count -and (Expand-StageElement $ge[0])) {
                                    Start-Sleep -Milliseconds 250
                                    $mi = @(Get-StageChildren $ge[0] 'MenuItem' | Where-Object { $_.Current.Name -eq $itemName } | Select-Object -First 1)
                                    if ($mi.Count) { [void](Invoke-StageElement $mi[0]) } else { [void](Close-StageElement $ge[0]); [void](Close-StageElement $te[0].Element) }
                                } else {
                                    [void](Close-StageElement $te[0].Element)
                                }
                            } else {
                                $mi = @(Get-StageChildren $te[0].Element 'MenuItem' | Where-Object { $_.Current.Name -eq $itemName } | Select-Object -First 1)
                                if ($mi.Count) { [void](Invoke-StageElement $mi[0]) } else { [void](Close-StageElement $te[0].Element) }
                            }
                        }
                    }
                    $State.MenuItems.Add($id)
                    if (-not $ok) { [void](Start-SweepSession $State $Combo $c) }
                }
            }
            $mc = $State.Crashes.Count - $crash0; $mh = $State.Hangs.Count - $hang0; $me = $State.Errors.Count - $err0
            Add-StageResult 'sweep:menus' ($State.MenuItems.Count -gt 0 -and $mc + $mh + $me + $overLimit.Count -eq 0) "invoked $($State.MenuItems.Count) items of $($tops.Count) menus; crashes $mc, hangs $mh, error-log lines $me, over-limit $($overLimit.Count)$(if ($overLimit.Count) { ': ' + ($overLimit -join '; ') })$(if ($mc + $mh) { ': ' + ((@($State.Crashes) + @($State.Hangs) | Select-Object -Last ($mc + $mh)) -join ', ') })"
        }
    } finally { if ($State.S) { Stop-StageCommander $State.S } }

    $lint = @($State.Lint | Sort-Object -Unique)
    Add-StageResult 'sweep:lint' ($lint.Count -eq 0) "$($lint.Count) finding(s) in windows the actions opened$(if ($lint.Count) { ': ' + (($lint | Select-Object -First 12) -join ' || ') })"
    if ($State.Dark) {
        $light = @($State.Light | Sort-Object -Unique)
        Add-StageResult 'sweep:dark-title-bars' ($light.Count -eq 0) "$($light.Count) window(s) with a light title bar$(if ($light.Count) { ': ' + (($light | Select-Object -First 12) -join ' || ') })"
    }
    [ordered]@{ combo = $script:ComboName; pressed = $State.Pressed; menuItems = $State.MenuItems; skipped = $State.Skipped; crashes = $State.Crashes; hangs = $State.Hangs
        errors = $State.Errors; lint = $lint; lightTitleBars = $State.Light; foreignWindows = $State.Foreign; stuckWindows = $State.Stuck } |
        ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $script:OutRoot ("sweep-" + ($script:ComboName -replace '[^\w-]', '_') + '.json')) -Encoding UTF8
}

function Invoke-SweepPhase {
    $script:PhaseName = 'sweep'
    $c = Initialize-StageCorpus
    Stop-StageFileDoProcesses
    $matrix = @($script:Inv.liveMatrix); if ($Quick) { $matrix = @($matrix | Select-Object -First 1) }
    try {
        foreach ($m in $matrix) {
            $combo = [pscustomobject]@{ lang = $m.lang; theme = $m.theme; scheme = $m.scheme; keys = $(if ($m.scheme -eq 'norton-commander') { 'nc' } else { 'tc' }) }
            $script:ComboName = Get-ComboName $combo
            Write-StageLog "sweep: $($script:ComboName)"
            Invoke-Guarded 'sweep:combo' { Invoke-SweepCombo $combo $c $true }
        }
    } finally { $script:ComboName = ''; Restore-StageFileDoPrefs; Stop-StageFileDoProcesses }
}

# ============================================================================================================
# Phase: leaks
# ============================================================================================================

function Get-LiveCounters($S) {
    $S.Process.Refresh()
    return [pscustomobject]@{ Handles = $S.Process.HandleCount; Gdi = [FdStage]::GdiObjects($S.Process.Handle); User = [FdStage]::UserObjects($S.Process.Handle); PrivateMB = [Math]::Round($S.Process.PrivateMemorySize64 / 1MB, 1) }
}

function Test-Growth($A, $B) {
    $g = [pscustomobject]@{ Handles = $B.Handles - $A.Handles; Gdi = $B.Gdi - $A.Gdi; User = $B.User - $A.User; PrivateMB = [Math]::Round($B.PrivateMB - $A.PrivateMB, 1) }
    $ok = $g.Handles -le [int]$Limits.leakHandlesMax -and $g.Gdi -le [int]$Limits.leakGdiMax -and $g.User -le [int]$Limits.leakUserMax -and $g.PrivateMB -le [double]$Limits.leakPrivateMBMax
    return [pscustomobject]@{ Ok = $ok; Text = "growth handles +$($g.Handles) (max $($Limits.leakHandlesMax)), GDI +$($g.Gdi) (max $($Limits.leakGdiMax)), USER +$($g.User) (max $($Limits.leakUserMax)), private +$($g.PrivateMB) MB (max $($Limits.leakPrivateMBMax))" }
}

function Invoke-LeaksPhase {
    $script:PhaseName = 'leaks'
    $c = Initialize-StageCorpus
    Stop-StageFileDoProcesses
    $combo = [pscustomobject]@{ lang = 'en'; theme = 'light'; scheme = 'total-commander-light'; keys = 'tc' }
    $loops = if ($Quick) { 40 } else { 200 }
    try {
        $s = Start-Live $combo @($c.Nav)
        if ($s) {
            try {
                $null = Wait-LivePanels $s 8000
                $nav = { param($k) for ($i = 0; $i -lt $k; $i++) { [void](Send-StageChord $s.Hwnd 'Home' 30); for ($j = 0; $j -le ($i % 19) + 1; $j++) { [void](Send-StageChord $s.Hwnd 'Down' 0) }; [void](Send-StageChord $s.Hwnd 'Enter' 120); [void](Send-StageChord $s.Hwnd 'Backspace' 120) } }
                & $nav 20; Start-Sleep -Seconds 2; $a = Get-LiveCounters $s
                & $nav $loops; Start-Sleep -Seconds 3; $b = Get-LiveCounters $s
                $g = Test-Growth $a $b
                Add-StageResult 'leak:navigation' ($g.Ok -and -not $s.Process.HasExited) "$loops folder changes: $($g.Text)"
            } finally { Stop-StageCommander $s }
        } else { Add-StageResult 'leak:navigation' -Status BLOCKED -Detail 'no window' }
        $s = Start-Live $combo @($c.Flat)
        if ($s) {
            try {
                $null = Wait-LivePanels $s 15000 50
                $scroll = { param($k) for ($i = 0; $i -lt $k; $i++) { [void](Send-StageChord $s.Hwnd 'PageDown' 15); if ($i % 100 -eq 99) { [void](Send-StageChord $s.Hwnd 'Home' 100) } } }
                & $scroll 60; Start-Sleep -Seconds 2; $a = Get-LiveCounters $s
                & $scroll ($loops * 3); Start-Sleep -Seconds 3; $b = Get-LiveCounters $s
                $g = Test-Growth $a $b
                Add-StageResult 'leak:scrolling' ($g.Ok -and -not $s.Process.HasExited) "$($loops * 3) pages over $($c.FlatCount) rows: $($g.Text)"
            } finally { Stop-StageCommander $s }
        } else { Add-StageResult 'leak:scrolling' -Status BLOCKED -Detail 'no window' }
    } finally { Restore-StageFileDoPrefs }
}

# ============================================================================================================
# Phase: lifecycle - start/close cycles; session logs stay bounded
# ============================================================================================================

function Get-SessionLogs {
    $dirs = @((Join-Path $env:LOCALAPPDATA 'FileDO'), (Join-Path $env:LOCALAPPDATA 'FileDO\Commander'))
    return @($dirs | Where-Object { Test-Path -LiteralPath $_ } | ForEach-Object { Get-ChildItem -LiteralPath $_ -File -Filter '*.session-*.log' -ErrorAction SilentlyContinue })
}

function Invoke-LifecyclePhase {
    $script:PhaseName = 'lifecycle'
    $c = Initialize-StageCorpus
    Stop-StageFileDoProcesses
    $cycles = [int]$Limits.lifecycleCycles
    $before = (Get-SessionLogs).Count
    $fails = [System.Collections.Generic.List[string]]::new()
    $combo = [pscustomobject]@{ lang = 'en'; theme = 'light'; scheme = 'total-commander-light'; keys = 'tc' }
    for ($i = 1; $i -le $cycles; $i++) {
        $p = Start-Process -FilePath $script:WinExe -PassThru
        $sw = [Diagnostics.Stopwatch]::StartNew()
        while ($sw.ElapsedMilliseconds -lt 15000) { Start-Sleep -Milliseconds 200; $p.Refresh(); if ($p.HasExited -or $p.MainWindowHandle -ne [IntPtr]::Zero) { break } }
        if ($p.MainWindowHandle -eq [IntPtr]::Zero) { $fails.Add("filedo_win cycle $i : no window") }
        Start-Sleep -Milliseconds 800
        # closed as a person closes it; only a window that stays is killed
        if ($p.MainWindowHandle -ne [IntPtr]::Zero) { [FdStage]::Close($p.MainWindowHandle) }
        if (-not $p.WaitForExit(4000)) { try { $p.Kill($true) } catch {} }
        $s = Start-Live $combo @($c.Marks)
        if (-not $s) { $fails.Add("commander cycle $i : no window") } else { Stop-StageCommander $s }
        Stop-StageFileDoProcesses
    }
    Restore-StageFileDoPrefs
    $after = @(Get-SessionLogs)
    Add-StageResult 'lifecycle:session-logs-bounded' ($after.Count -le [int]$Limits.maxSessionLogFiles -and $fails.Count -eq 0) "$cycles start/close cycles of both programs: session logs $before -> $($after.Count) (max $($Limits.maxSessionLogFiles))$(if ($fails.Count) { '; ' + ($fails -join '; ') })"
    $err = Get-StageNewErrors
    Add-StageResult 'lifecycle:no-error-log' (-not $err) "$(if ($err) { ($err -split "`r?`n" | Select-Object -First 3) -join ' | ' } else { 'no new error-log lines' })"
}

# ============================================================================================================
# Phase: dpi - context menu at the cursor at 150 %
# ============================================================================================================

function Invoke-DpiPhase {
    $script:PhaseName = 'dpi'
    $c = Initialize-StageCorpus
    Stop-StageFileDoProcesses
    $combo = [pscustomobject]@{ lang = 'en'; theme = 'light'; scheme = 'total-commander-light'; keys = 'tc' }
    $s = Start-Live $combo @($c.Marks)
    if (-not $s) { Add-StageResult 'dpi:context-menu-at-cursor' -Status BLOCKED -Detail 'no window'; return }
    try {
        $dpi = [FdStage]::Dpi($s.Hwnd)
        if ($dpi -ne 144) { Add-StageResult 'dpi:context-menu-at-cursor' -Status SKIP -Detail "stage scale is $([int]($dpi * 100 / 96)) %, the check needs 150 % (run-commander-stage switches it)"; return }
        $p = @(Wait-LivePanels $s 8000)
        $r = $p[0].Element.Current.BoundingRectangle
        $x = [int]($r.X + $r.Width / 3); $y = [int]($r.Y + 60)
        $results = foreach ($hold in @(60, 900)) {
            $before = [FdStage]::TopWindows()
            [void][FdStage]::Focus($s.Hwnd)
            [FdStage]::Click($x, $y, $true, $hold)
            Start-Sleep -Milliseconds 900
            $menus = @([FdStage]::TopWindows() | Where-Object { $before -notcontains $_ })
            foreach ($h in $menus) {
                $mr = [FdStage]::RectOf($h)
                # the comma binds tighter than +: every sum in its own parentheses
                $right = $mr[0] + $mr[2]; $bottom = $mr[1] + $mr[3]
                $corners = @(@($mr[0], $mr[1]), @($right, $mr[1]), @($mr[0], $bottom), @($right, $bottom))
                $dist = ($corners | ForEach-Object { [Math]::Sqrt([Math]::Pow($_[0] - $x, 2) + [Math]::Pow($_[1] - $y, 2)) } | Measure-Object -Minimum).Minimum
                [pscustomobject]@{ Hold = $hold; Class = [FdStage]::ClassOf($h); Dist = [int]$dist }
            }
            [void](Send-StageChord $s.Hwnd 'Esc' 300); [void](Send-StageChord $s.Hwnd 'Esc' 300)
        }
        $results = @($results)
        $far = @($results | Where-Object { $_.Dist -gt 40 })
        Add-StageResult 'dpi:context-menu-at-cursor' ($results.Count -gt 0 -and $far.Count -eq 0) "menus at 150 %: $(@($results | ForEach-Object { "hold $($_.Hold) ms $($_.Class) corner $($_.Dist) px from the cursor" }) -join '; ')"
    } finally { Stop-StageCommander $s; Restore-StageFileDoPrefs }
}

# ============================================================================================================
# Phase: installer (elevated)
# ============================================================================================================

function Invoke-InstallerPhase {
    $script:PhaseName = 'installer'
    if (-not $InstallerExe -or -not (Test-Path -LiteralPath $InstallerExe)) { Add-StageResult 'installer:commander-on' -Status SKIP -Detail 'no installer given'; return }
    $on = Start-Process -FilePath $InstallerExe -ArgumentList '/quiet', '/norestart', '/log', (Join-Path $script:OutRoot 'inst-on.log') -Wait -PassThru
    $reg = Get-ItemProperty 'HKLM:\Software\FileDO' -ErrorAction SilentlyContinue
    $cp = if ($reg -and $reg.PSObject.Properties['CommanderPath']) { [string]$reg.CommanderPath } else { '' }
    Add-StageResult 'installer:commander-on' ($on.ExitCode -eq 0 -and $cp -and (Test-Path -LiteralPath $cp)) "exit=$($on.ExitCode) CommanderPath=$cp"
    $u1 = Start-Process -FilePath $InstallerExe -ArgumentList '/uninstall', '/quiet', '/norestart', '/log', (Join-Path $script:OutRoot 'uninst-1.log') -Wait -PassThru
    Add-StageResult 'installer:uninstall' ($u1.ExitCode -eq 0 -and -not ($cp -and (Test-Path -LiteralPath $cp))) "exit=$($u1.ExitCode) program left=$($cp -and (Test-Path -LiteralPath $cp))"
    $off = Start-Process -FilePath $InstallerExe -ArgumentList '/quiet', '/norestart', 'COMMANDER=0', '/log', (Join-Path $script:OutRoot 'inst-off.log') -Wait -PassThru
    $reg2 = Get-ItemProperty 'HKLM:\Software\FileDO' -ErrorAction SilentlyContinue
    $cp2 = if ($reg2 -and $reg2.PSObject.Properties['CommanderPath']) { [string]$reg2.CommanderPath } else { '' }
    Add-StageResult 'installer:commander-off' ($off.ExitCode -eq 0 -and -not $cp2) "exit=$($off.ExitCode) CommanderPath=$cp2"
    $u2 = Start-Process -FilePath $InstallerExe -ArgumentList '/uninstall', '/quiet', '/norestart' -Wait -PassThru
    Add-StageResult 'installer:cleanup' ($u2.ExitCode -eq 0) "exit=$($u2.ExitCode)"
}

# ============================================================================================================
# Phase: report
# ============================================================================================================

function Invoke-ReportPhase {
    $script:PhaseName = 'report'
    $rows = @()
    if (Test-Path -LiteralPath $script:ResultsFile) { $rows = @(Get-Content -LiteralPath $script:ResultsFile -Encoding UTF8 | Where-Object { $_.Trim() } | ForEach-Object { $_ | ConvertFrom-Json }) }
    $rowsFile = Join-Path $script:OutRoot 'selftest-rows.jsonl'
    $st = @(); $ran = Test-Path -LiteralPath $rowsFile
    if ($ran) { $st = @(Get-Content -LiteralPath $rowsFile -Encoding UTF8 | Where-Object { $_.Trim() } | ForEach-Object { $_ | ConvertFrom-Json }) }
    $folded = Get-StageFolded $rows
    $findings = Get-StageFindings $script:Inv $folded $st $ran
    $pass = @($folded.Values | Where-Object { $_.Status -eq 'PASS' }).Count
    $fail = @($folded.Values | Where-Object { $_.Status -eq 'FAIL' }).Count
    $other = $folded.Count - $pass - $fail
    $det = @($findings | Where-Object { $_.verdict -eq 'DETECTED' }); $clean = @($findings | Where-Object { $_.verdict -eq 'CLEAN' }); $inc = @($findings | Where-Object { $_.verdict -eq 'INCOMPLETE' })
    [ordered]@{ timestamp = (Get-Date -Format 'o'); checks = $folded.Count; pass = $pass; fail = $fail; other = $other
        results = @($folded.Keys | ForEach-Object { [ordered]@{ id = $_; status = $folded[$_].Status; rows = $folded[$_].Rows } }) } |
        ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $script:OutRoot 'stage-results.json') -Encoding UTF8
    $findings | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $script:OutRoot 'findings.json') -Encoding UTF8
    $md = [System.Collections.Generic.List[string]]::new()
    $md.Add("# Commander STAGING findings ($(Get-Date -Format 'yyyy-MM-dd HH:mm'))"); $md.Add('')
    $md.Add("Checks: $($folded.Count), pass $pass, fail $fail, other $other. Regressions: detected $($det.Count), clean $($clean.Count), incomplete $($inc.Count)."); $md.Add('')
    $md.Add('| Finding | Ticket | Verdict | Detectors |'); $md.Add('|---|---|---|---|')
    foreach ($f in $findings) { $md.Add("| $($f.id) | $($f.ticket) | $($f.verdict) | $(@($f.detectors | ForEach-Object { "$($_.detector) = $($_.status)" }) -join '<br>') |") }
    $md.Add(''); $md.Add('## Failed checks'); $md.Add('')
    foreach ($id in $folded.Keys) { if ($folded[$id].Status -eq 'FAIL') { foreach ($r in @($folded[$id].Rows | Where-Object { $_.status -eq 'FAIL' })) { $md.Add("- **$id** $(if ($r.combo) { "[$($r.combo)] " })$($r.detail)") } } }
    Set-Content -LiteralPath (Join-Path $script:OutRoot 'findings.md') -Value ($md -join "`n") -Encoding UTF8
    Write-Host "regressions: detected=$($det.Count) clean=$($clean.Count) incomplete=$($inc.Count) - $(Join-Path $script:OutRoot 'findings.md')"
    return [pscustomobject]@{ Fail = $fail; Pass = $pass; Other = $other; Detected = $det.Count; Clean = $clean.Count; Incomplete = $inc.Count; Checks = $folded.Count }
}

# ============================================================================================================
# Main
# ============================================================================================================

$script:KeyTables = $null; $script:ActionNames = $null
if (@($phases | Where-Object { $_ -in @('live', 'sweep', 'leaks', 'lifecycle', 'dpi') -or $_ -like 'jobs-*' }).Count) {
    $ks = Join-Path $SourcesDir 'KeySchemes.vb'
    if (-not (Test-Path -LiteralPath $ks)) { Write-Host "commander-stage: COULD NOT VERIFY (Commander sources missing in $SourcesDir)" -ForegroundColor Yellow; exit 2 }
    $script:KeyTables = Read-StageKeyTables $ks
    $script:ActionNames = Read-StageActionNames (Join-Path $SourcesDir 'ActionTexts.vb') (Join-Path $SourcesDir 'CommanderText.vb')
}

$started = Get-Date
$report = $null
foreach ($ph in $phases) {
    Write-StageLog "=== phase $ph ==="
    # the work folder lives across runs: a phase that runs again replaces its own rows of an earlier run
    if ($ph -ne 'report' -and (Test-Path -LiteralPath $script:ResultsFile)) {
        $keep = @(Get-Content -LiteralPath $script:ResultsFile -Encoding UTF8 | Where-Object { $_.Trim() -and -not ($_ -match '"phase":"([^"]*)"' -and $Matches[1] -eq $ph) })
        Set-Content -LiteralPath $script:ResultsFile -Value $keep -Encoding UTF8
    }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    try {
        switch ($ph) {
            'setup' { Invoke-SetupPhase }
            'selftests' { Invoke-SelftestsPhase }
            'engine' { Invoke-EnginePhase }
            'live' { Invoke-LivePhase }
            'sweep' { Invoke-SweepPhase }
            'leaks' { Invoke-LeaksPhase }
            'lifecycle' { Invoke-LifecyclePhase }
            'dpi' { Invoke-DpiPhase }
            { $_ -in 'jobs-many', 'jobs-ui', 'jobs-lists', 'jobs-jobs', 'jobs-tools' } { Invoke-JobsPart ($ph -replace '^jobs-') $(if ($Quick) { 2 } else { 8 }) }
            'jobs-updates' { Invoke-JobsUpdatesPhase $PrevInstallerExe $InstallerExe $PrevMsiPath $MsiPath $(if ($Quick) { 2 } else { 8 }) }
            'jobs-pkgmgr' { Invoke-JobsPkgMgrPhase }
            'jobs-disk' { Invoke-JobsDiskPhase }
            'jobs-headless' { Invoke-JobsHeadlessPhase $JobHostDll }
            'installer' { Invoke-InstallerPhase }
            'report' { $report = Invoke-ReportPhase }
            default { Write-StageLog "unknown phase $ph" }
        }
    } catch {
        $script:ComboName = ''
        Add-StageResult -Id "phase:$ph" -Status FAIL -Detail "stopped by an error: $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"
        Stop-StageFileDoProcesses; Restore-StageFileDoPrefs; Restore-StageCulture
    }
    Write-StageLog "=== phase $ph done in $([int]($sw.ElapsedMilliseconds / 1000)) s ==="
}

$elapsed = [int]((Get-Date) - $started).TotalSeconds
if ($report) {
    $verdict = if ($report.Fail -eq 0) { 'PASS' } else { 'FAIL' }
    Write-Host "commander-stage: $verdict (checks=$($report.Checks) pass=$($report.Pass) fail=$($report.Fail) other=$($report.Other) detected=$($report.Detected) clean=$($report.Clean) incomplete=$($report.Incomplete) seconds=$elapsed)" -ForegroundColor $(if ($report.Fail -eq 0) { 'Green' } else { 'Red' })
    exit $(if ($report.Fail -eq 0) { 0 } else { 1 })
}
$failed = @($script:Session | Where-Object { $_.status -eq 'FAIL' }).Count
Write-Host "commander-stage: $(if ($failed) { 'FAIL' } else { 'PASS' }) (phases=$($phases -join ',') results=$($script:Session.Count) fail=$failed seconds=$elapsed)" -ForegroundColor $(if ($failed) { 'Red' } else { 'Green' })
exit $(if ($failed) { 1 } else { 0 })
