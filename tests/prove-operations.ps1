#Requires -Version 7.0
<#
.SYNOPSIS
  Pre-release run of every kind of filedo operation on small data: each one timed, each result checked,
  the whole run compared with the last passing runs so a loss of function or of speed cannot slip by.

.DESCRIPTION
  Runs the shipped dist\bin\filedo.exe (the binary the release builds) against scratch data and
  judges every operation by its own result event (`--events`: verdict and numbers), its exit code and,
  where it moved or sealed data, by the bytes themselves - a SHA-256 manifest of the source compared with
  the result, never filedo's own word for it.

  Tier 1 - a scratch folder under %TEMP%, no elevation, a private state folder (FILEDO_STATE_DIR):
    help, usage errors, info, speed, clean, the seven copy modes, --precount and --stop-file, a repeated
    copy and a copy that must keep a different file, compare, cmp .. del, cd (report, del / move, the
    name rules), check (modes, resume, report) and its companion, history (a password never stored),
    secure / unsecure / fdsec info / verify in suites 1, 2 and 3 with the refusals (wrong password, a
    tampered and a truncated container), reveal -rw, wipe (refused without the typed word, then --force),
    backup / restore (plain, sealed, a wrong password, a taken name, the numbered set of gen 3 with its refusals and a sealed set beside it), a batch run, the network target (the
    machine's own admin share, when it is reachable, a backup from it included) and the
    virtual-disk verbs that need no elevation (new, info, verify, export, add / list / forget, a vault's
    wrong password, tests\vd_batch.lst). Windows and file history queries run without elevation,
    using live Windows facts and a scratch Git worktree with a renamed file.
    Then the load section: the same operations on data sized so each runs for seconds (2400 and 9000 small
    files, 768 MiB in big files, a 384 MiB suite 2 file, a 1.5 GB speed test, 1 GiB virtual-disk containers),
    because on a few kilobytes every step is process start-up and no loss of throughput could show.
    The plan and why each number is what it is: the `$Load` block below.

  Tier 2 - small mounted virtual disks, because `test` and `fill` are sized by the free space of their
  volume and a folder on the system drive would hand them all of it. It needs administrator rights,
  which the mount does (one UAC prompt for the whole tier when this console is not elevated). A 320 MB
  disk: the size it reports, speed, the capacity test, fill / fill verify / clean, a copy and its
  manifest, check, cd, compare, a root backup (refused without root, refused unconfirmed, then restored),
  probe and recover (the data must survive both), folder wipe, the root
  wipe that must be refused, unmount, the container verified, a read-only remount that refuses a write,
  `vd format` (clean) and the size again, destroy. Then an encrypted vault (mount, a wrong password
  refused, the data back under the right one) and a ram disk (save, unmount, remount).

  The mounted drive letter is read from `vd status json` for the scratch container and refused unless it
  is new and not the system drive - nothing here ever points at a drive it did not just mount itself.
  Not covered, on purpose: ui / dm (the shell's own --selftest), vd auto / vd stop (they change the
  machine or drop every mounted disk), fdsec register (the Explorer registration, proven by its own
  tests), reveal without -rw (launches an app), the filedo_fill / filedo_test companions (they fill).

  Coverage is enforced: every verb the exe's own help lists must have an entry in the run's inventory
  (a step, a batch line, or an exemption with a reason), so a verb added later cannot go unexercised.

  Comparison with the last passing runs (temp\evidence\ops-*\timings.json, up to 8, this machine only):
    - function: a step that used to run and no longer does, or whose exit code, verdict or counts changed,
      fails the run - an intentional change is accepted with -Rebaseline;
    - speed: the median of the baseline is the reference. In the load section a step that normally runs 1.5 s
      or more trips the speed gate at 1.5x its median (and 500 ms more), a shorter one at twice (and 300 ms),
      and so does the process start-up figure (the best of seven `filedo -?`, twice its median and 20 ms
      more); a tripped gate repeats the load section once on fresh data and fails only if the best of the
      two still trips. Tier 1 steps, tier 2 and smaller slowdowns of a load step only warn. A load step that
      runs shorter than 1.5 s is reported as too noisy to compare. Gates need 3 passing runs.
  A run that does not pass is never added to the baseline.

  Evidence (per-step output, event streams, timings.json) goes to temp\evidence\ops-<run-id>\ (git-ignored,
  private); the scratch data is removed after a pass and kept after a failure.
  Exit code: 0 passed, 1 a step failed or the comparison did, 2 could not verify (no exe, no mount
  transport, elevation declined).
#>
[CmdletBinding()]
param(
    [string]$Exe = (Join-Path (Split-Path $PSScriptRoot -Parent) 'dist\bin\filedo.exe'),
    [string]$Version,
    # Leave tier 2 out - reported as skipped, never as passed.
    [switch]$SkipMount,
    # Accept what this run shows as the new baseline: a changed behaviour or a slower step is reported but not failed,
    # and the older runs stop counting.
    [switch]$Rebaseline,
    # A step that outlives this many seconds is killed and fails (a hang on small data is a defect).
    [int]$BudgetSeconds = 90,
    [string]$OutDir,
    [string]$RunId,
    # Where the evidence of every run lives, and so where the baseline is read from. Only the tests of this
    # script's own comparison change it.
    [string]$EvidenceRoot,
    # Internal: the elevated child that runs tier 2 and hands its rows back through -ResultFile.
    [switch]$MountTierOnly,
    [string]$ResultFile
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$env:FILEDO_NO_RECYCLE = '0'
$repo = Split-Path $PSScriptRoot -Parent
if (-not $RunId) { $RunId = Get-Date -Format 'yyyyMMdd-HHmmss' }
if (-not $EvidenceRoot) { $EvidenceRoot = Join-Path $repo 'temp\evidence' }
if (-not $OutDir) { $OutDir = Join-Path $EvidenceRoot "ops-$RunId" }
$script:Started = Get-Date
$Work = Join-Path ([IO.Path]::GetTempPath()) ("filedo-ops-$RunId" + $(if ($MountTierOnly) { '-mount' } else { '' }))
$MiB = 1MB
$script:Rows = [System.Collections.Generic.List[object]]::new()
$script:Skipped = [System.Collections.Generic.List[string]]::new()
$script:SkippedPrefix = [System.Collections.Generic.List[string]]::new()
$script:Unverified = [System.Collections.Generic.List[string]]::new()
$script:NameCount = @{}
$script:Seq = 0
$script:Note = ''
$script:Tier = '1'
$script:Exe = $Exe
$script:Work = $Work
$script:OutDir = $OutDir
$script:Sha = [Security.Cryptography.SHA256]::Create()

# CHECK-VERDICT 0.14 item A: an operations proof ends in a test verdict line, each step a test. A FAIL's
# reason goes above the line; a COULD NOT VERIFY names what could not be checked after the tokens.
function Done([int]$code, [string]$verdict, [string]$why = '') {
    $color = switch ($code) { 0 { 'Green' } 1 { 'Red' } default { 'Yellow' } }
    $stamp = if ($Version) { $Version } else { 'unknown' }
    $counts = 'run={0} skipped={1} seconds={2}' -f $script:Rows.Count, (Get-SkippedStepCount), [int]((Get-Date) - $script:Started).TotalSeconds
    if ($code -eq 1 -and $why) { Write-Host "  $why" -ForegroundColor $color }
    Write-Host ("operations-run ${stamp}: $verdict ($counts" + $(if ($code -eq 2 -and $why) { ", $why" } else { '' }) + ')') -ForegroundColor $color
    exit $code
}

# The steps selected and not run: the newest passing run's steps of a tier this run did not reach or of a
# section it skipped. Where no baseline names them, a skipped section still counts once.
function Get-SkippedStepCount {
    $n = 0
    if ($script:base -and $script:base.LatestByTier) {
        $have = @{}; foreach ($row in $script:Rows) { $have[$row.Name] = $true }
        $ran = @($script:Rows | ForEach-Object Tier | Select-Object -Unique)
        foreach ($t in @($script:base.LatestByTier.Keys)) {
            foreach ($s in @($script:base.LatestByTier[$t].steps)) {
                if ([string]$s.tier -ne $t -or $have.ContainsKey([string]$s.name)) { continue }
                $hit = $ran -notcontains $t
                foreach ($p in $script:SkippedPrefix) { if ([string]$s.name -like "$p*") { $hit = $true } }
                if ($hit) { $n++ }
            }
        }
    }
    [math]::Max($n, $script:Skipped.Count)
}

# ---- plumbing ---------------------------------------------------------------------------------

# FILEDO-1153: plumbing, fixtures, clean-up, load and tier 2 go through the installed filedo (never $Exe, the
# program under test); native with FILEDO_CLI_DISABLE=1 or without FileDO. What judges a filedo answer stays
# native. A helper call has its own state folder, so history and `undo list` of the run do not see it.
. (Join-Path $PSScriptRoot '..\scripts\filedo-cli.ps1')
function Invoke-FileDoStep([scriptblock]$Step) {
    $saved = $env:FILEDO_STATE_DIR
    # outside every folder a helper creates or removes: filedo refuses a target that holds its state folder
    $env:FILEDO_STATE_DIR = Join-Path ([IO.Path]::GetTempPath()) "filedo-ops-helper-$RunId"
    try { & $Step } finally { $env:FILEDO_STATE_DIR = $saved }
}
function New-ScratchFolder([string[]]$Path) { Invoke-FileDoStep { foreach ($one in $Path) { New-FileDoDirectory -Path $one } } }
function Remove-ScratchItem([string]$Path, [switch]$IgnoreErrors) { Invoke-FileDoStep { Remove-FileDoItem -Path $Path -Permanent -IgnoreErrors:$IgnoreErrors } }
function Copy-ScratchFile([string]$From, [string]$To) { Invoke-FileDoStep { Copy-FileDoItem -Source $From -Destination $To } }
function Get-ScratchListing([string]$Path, [string]$Name, [switch]$Newest) {
    Invoke-FileDoStep { Get-FileDoListing -Path $Path -Type dir -Name $Name -Newest:$Newest }
}
function Read-ScratchText([string]$Path) {
    Invoke-FileDoStep {
        $argv = @('read-text', $Path)
        if (Test-FileDoCliOption 'read-text' '--keep-eol') { $argv += '--keep-eol' }
        $res = Invoke-FileDoJson -Operation 'read-text' -Arguments $argv
        if ($res.Available -and $res.Ok -and -not $res.Json.data.truncated) { [string]$res.Json.data.text }
        else { Get-Content -LiteralPath $Path -Raw }
    }
}
# UTF-8 without BOM; -Line ends the text with a newline, as Set-Content does. The program is called directly:
# the wrapper passes no standard input (a long document does not fit a command line) and drops an empty text.
function Write-ScratchText([string]$Path, [string]$Text, [switch]$Line) {
    Invoke-FileDoStep {
        if (-not (Test-FileDoCliOperation 'write-text')) {
            if ($Line) { Set-Content -LiteralPath $Path -Value $Text -Encoding utf8NoBOM }
            else { [IO.File]::WriteAllText($Path, $Text, [Text.UTF8Encoding]::new($false)) }
            return
        }
        $exe = (Resolve-FileDoCli).Exe
        $full = ConvertTo-FileDoFullPath $Path
        $OutputEncoding = [Text.UTF8Encoding]::new($false)
        $out = if ($Line) { $Text | & $exe write-text $full --stdin --replace --json nohist }
               else { & $exe write-text $full --text $Text --replace --json nohist }
        if ($LASTEXITCODE -ne 0) { throw "filedo write-text failed for '$Path' (exit $LASTEXITCODE): $out" }
    }
}
# Exactly the given bytes, also into a <file>:<stream>.
function Write-ScratchBytes([string]$Path, [byte[]]$Bytes) { Invoke-FileDoStep { Set-FileDoBytes -Path $Path -Bytes $Bytes } }
# The modified date of a fixture, or with -Created its creation date alone.
function Set-ScratchTime([string]$Path, [datetime]$LocalTime, [switch]$Created) {
    Invoke-FileDoStep {
        $stamp = $LocalTime.ToString('yyyy-MM-dd HH:mm:ss', [Globalization.CultureInfo]::InvariantCulture)
        $argv = @('touch', $Path, '--date', $stamp, '--permanent')
        if ($Created) { $argv += '--created' }
        $res = Invoke-FileDoJson -Operation 'touch' -Arguments $argv
        if (-not $res.Available) {
            if ($Created) { [IO.File]::SetCreationTime($Path, $LocalTime) } else { [IO.File]::SetLastWriteTime($Path, $LocalTime) }
        }
        elseif (-not $res.Ok) { throw "filedo touch failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)" }
    }
}
function Get-DriveRows {
    Invoke-FileDoStep {
        $res = Invoke-FileDoJson -Operation 'query drives' -Arguments @('query', 'drives')
        if ($res.Available -and $res.Ok) { @($res.Json.data.drives) }
        else { [IO.DriveInfo]::GetDrives() | ForEach-Object { [pscustomobject]@{ root = $_.Name; availableBytes = $(if ($_.IsReady) { $_.AvailableFreeSpace } else { 0 }) } } }
    }
}
function Get-OwnHostPath {
    Invoke-FileDoStep {
        $res = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--pid', "$PID", '--details')
        $path = if ($res.Available -and $res.Ok) { [string]@($res.Json.data.processes)[0].path }
        if ($path) { $path } else { (Get-Process -Id $PID).Path }
    }
}

function ConvertTo-ArgString([string[]]$items) {
    ($items | ForEach-Object { if ($_ -eq '' -or $_ -match '[\s"]') { '"' + $_.Replace('"', '\"') + '"' } else { $_ } }) -join ' '
}
function Read-Shared([string]$path) {
    if (-not (Test-Path -LiteralPath $path)) { return '' }
    $fs = [IO.File]::Open($path, 'Open', 'Read', 'ReadWrite')
    try { (New-Object IO.StreamReader($fs, [Text.Encoding]::UTF8)).ReadToEnd() } finally { $fs.Dispose() }
}
function Note([string]$text) { $script:Note = $text }
function N($r, [string]$name) {
    $p = $r.Numbers.PSObject.Properties[$name]
    if ($p) { $p.Value } else { $null }
}
function Test-Elevated {
    ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}
function Get-FileSha256([string]$path) {
    $fs = [IO.File]::Open($path, 'Open', 'Read', 'ReadWrite')
    try { [BitConverter]::ToString($script:Sha.ComputeHash($fs)).Replace('-', '') } finally { $fs.Dispose() }
}

# The behaviour of one run, as far as it is the same on every run: exit code, verdict and the counts of
# the result event. Speeds and times are left out - they are what the speed comparison is for. So is the
# size of a suite 2 container: its tail is random by design (8-32 KiB), so it differs on every run.
function Get-Sig($r) {
    $suite = N $r 'suite'
    $parts = foreach ($p in $r.Numbers.PSObject.Properties) {
        if (($p.Name -cmatch 'Ms$') -or ($p.Name -imatch 'mbps|speed|second|elapsed|duration|^eta')) { continue }
        if ($p.Name -ceq 'containerBytes' -and "$suite" -eq '2') { continue }
        $v = if ($p.Value -is [string] -or $p.Value -is [ValueType]) { [string]::Format([Globalization.CultureInfo]::InvariantCulture, '{0}', $p.Value) } else { ConvertTo-Json $p.Value -Compress -Depth 4 }
        '{0}={1}' -f $p.Name, $v
    }
    '{0}|{1}|{2}' -f $r.Code, $r.Verdict, ((@($parts) | Sort-Object) -join ';')
}

# A recorded signature without what differs between two good runs: the number of the undo run (every new
# step before it moves it on) and the free space of the drive. Applied to both sides of the comparison,
# so the runs recorded before this rule are read by it too.
function Get-StableSig([string]$sig) {
    $head = @($sig -split '\|', 3)
    if ($head.Count -lt 3) { return $sig }
    $kept = @($head[2] -split ';' | Where-Object { $_ -and $_ -cnotmatch '^(runId|availableBytes|freeBytes|usagePercent)=' })
    '{0}|{1}|{2}' -f $head[0], $head[1], ($kept -join ';')
}

# One filedo run. stdin is an empty file, so a prompt sees "nobody can answer"; stdout and stderr go to
# files (a pipe would be held open by the block server a mount leaves behind). A run that outlives its
# budget is killed with its children.
function Invoke-Filedo {
    param([string]$Name, [string[]]$Arguments, [int]$Budget, [bool]$Events = $true, [bool]$RealState = $false, [string]$Exe = $script:Exe, [bool]$Bare = $false, [bool]$History = $false)
    $n = ++$script:Seq
    $stem = Join-Path $script:OutDir ('{0:000}-{1}' -f $n, ($Name -replace '[^A-Za-z0-9.-]+', '_'))
    $ev = "$stem.events.jsonl"
    # -Bare: a companion launcher's command line is pinned by its tests, so it gets exactly the arguments given.
    $full = if ($Bare) { $Arguments } else { @($(if (-not $History) { '--no-history' })) + $(if ($Events) { @('--events', $ev) } else { @() }) + $Arguments }
    $savedState = $env:FILEDO_STATE_DIR
    if ($RealState) { Remove-Item Env:FILEDO_STATE_DIR -ErrorAction SilentlyContinue }
    try {
        $sw = [Diagnostics.Stopwatch]::StartNew()
        $p = Start-Process -FilePath $Exe -ArgumentList (ConvertTo-ArgString $full) -WorkingDirectory $script:Work -NoNewWindow -PassThru `
            -RedirectStandardInput $script:EmptyFile -RedirectStandardOutput "$stem.out.txt" -RedirectStandardError "$stem.err.txt"
        $null = $p.Handle
        $finished = $p.WaitForExit($Budget * 1000)
        if (-not $finished) {
            & taskkill.exe /PID $p.Id /T /F 2>&1 | Out-Null
            [void]$p.WaitForExit(5000)
        }
        $sw.Stop()
    } finally {
        if ($null -ne $savedState) { $env:FILEDO_STATE_DIR = $savedState } else { Remove-Item Env:FILEDO_STATE_DIR -ErrorAction SilentlyContinue }
    }
    $verdict = $null; $numbers = [pscustomobject]@{}; $hasResult = $false
    if ($Events) {
        foreach ($line in ((Read-Shared $ev) -split "`r?`n")) {
            if ($line -like '*"kind":"result"*') {
                try {
                    $o = $line | ConvertFrom-Json
                    $verdict = [string]$o.data.verdict; $hasResult = $true
                    if ($o.data.PSObject.Properties['numbers'] -and $o.data.numbers) { $numbers = $o.data.numbers }
                } catch { }
            }
        }
    }
    [pscustomobject]@{
        Code = if ($finished) { $p.ExitCode } else { -1 }; Ms = [int]$sw.ElapsedMilliseconds; TimedOut = (-not $finished); ProcessId = $p.Id
        Verdict = $verdict; Numbers = $numbers; HasResult = $hasResult; Events = $ev
        Text = ((Read-Shared "$stem.out.txt") + (Read-Shared "$stem.err.txt"))
    }
}

# One recorded operation: run it, judge the exit code and the result event, then whatever -Verify finds
# (it emits one string per problem). Prints one line; the row feeds the table, the baseline comparison
# and timings.json. A password given as p:<word> must never reach the event stream or the output.
function Op {
    param([string]$Name, [string[]]$Arguments, [int[]]$Code = @(0), [string[]]$Verdict = @('Done', 'Passed'),
          [long]$Bytes = 0, [scriptblock]$Verify, [int]$Budget = $BudgetSeconds, [switch]$NoEvents, [switch]$RealState, [switch]$Bare,
          [switch]$History, [switch]$NoSig, [long]$Files = 0, [string]$Exe = $script:Exe)
    $script:Note = ''
    $judgeEvent = -not ($NoEvents -or $Bare)
    $r = Invoke-Filedo -Name $Name -Arguments $Arguments -Budget $Budget -Events $judgeEvent -RealState $RealState.IsPresent -Exe $Exe -Bare $Bare.IsPresent -History $History.IsPresent
    $problems = [System.Collections.Generic.List[string]]::new()
    if ($r.TimedOut) {
        $problems.Add("did not finish within $Budget s (killed)")
    } else {
        if ($Code -notcontains $r.Code) { $problems.Add("exit $($r.Code), want $($Code -join '/')") }
        if ($judgeEvent) {
            if (-not $r.HasResult) { $problems.Add('no result event') }
            elseif ($Verdict -notcontains $r.Verdict) { $problems.Add("verdict '$($r.Verdict)', want $($Verdict -join '/')") }
        }
        foreach ($a in $Arguments) {
            if ($a -match '^p:(.{4,})$') {
                $secret = [regex]::Escape($Matches[1])
                if ($judgeEvent -and (Read-Shared $r.Events) -match $secret) { $problems.Add('the password reached the event stream') }
                if ($r.Text -match $secret) { $problems.Add('the password was printed') }
            }
        }
        if ($Verify) { foreach ($p in @(& $Verify $r)) { if ($p) { $problems.Add([string]$p) } } }
    }
    $mbps = if ($Bytes -gt 0 -and $r.Ms -gt 0) { [math]::Round($Bytes / $MiB / ($r.Ms / 1000.0), 1) } else { $null }
    if ($Files -gt 0 -and $r.Ms -gt 0) { $script:Note = ((@($script:Note, ('{0:N2} ms/file' -f ($r.Ms / $Files))) | Where-Object { $_ }) -join '  ') }
    $sig = if ($NoSig -or $r.TimedOut -or $Bare) { '' } else { Get-Sig $r }
    Add-Row -Name $Name -Ms $r.Ms -MBps $mbps -Note $script:Note -Problems @($problems) -Code $r.Code -Verdict $r.Verdict -Sig $sig
    if ($problems.Count) {
        $tail = (($r.Text -split "`r?`n" | Where-Object { $_.Trim() } | Select-Object -Last 4) -join ' | ')
        if ($tail) { Write-Host "         last output: $tail" -ForegroundColor DarkGray }
    }
    $r
}
function Add-Row {
    param([string]$Name, [int]$Ms, $MBps, [string]$Note, [string[]]$Problems, [int]$Code = 0, [string]$Verdict = '', [string]$Sig = '')
    # A name is the row's identity in the baseline, so a repeated one is numbered rather than shared.
    $script:NameCount[$Name] = 1 + $(if ($script:NameCount.ContainsKey($Name)) { $script:NameCount[$Name] } else { 0 })
    if ($script:NameCount[$Name] -gt 1) { $Name = "$Name #$($script:NameCount[$Name])" }
    $row = [pscustomobject]@{ Name = $Name; Tier = $script:Tier; Ms = $Ms; MBps = $MBps; Note = $Note; Pass = (@($Problems).Count -eq 0); Problems = @($Problems); Code = $Code; Verdict = $Verdict; Sig = $Sig }
    $script:Rows.Add($row)
    Write-RowLine $row
}
function Write-RowLine($row) {
    $speed = if ($null -ne $row.MBps) { '{0,8:N1} MB/s' -f $row.MBps } else { ' ' * 13 }
    $line = '{0} {1,-44} {2,7} ms {3}  {4}' -f $(if ($row.Pass) { '[ OK ]' } else { '[FAIL]' }), $row.Name, $row.Ms, $speed, $row.Note
    Write-Host $line -ForegroundColor $(if ($row.Pass) { 'Gray' } else { 'Red' })
    foreach ($p in $row.Problems) { Write-Host "         - $p" -ForegroundColor Red }
}
function Read-QueryAnswer($run) {
    $line = $run.Text.TrimEnd([char[]]"`r`n")
    if ($line.Contains("`n") -or $line.Contains("`r")) { return $null }
    try { ConvertFrom-Json -InputObject $line -AsHashtable -ErrorAction Stop } catch { $null }
}
function Query-Op {
    param([string]$Label, [string]$Topic, [string[]]$Option = @(), [int]$Budget = 5, [int[]]$Code = @(0),
        [string[]]$Verdict = @('Done'), [scriptblock]$VerifyQueryData)
    Op "query ${Topic}: $Label" (@('--json', 'query', $Topic) + $Option) -Budget $Budget -Code $Code -Verdict $Verdict -NoSig -Verify {
        param($r)
        $answer = Read-QueryAnswer $r
        if ($answer -isnot [System.Collections.IDictionary]) { 'query did not return one JSON object'; return }
        if ($answer['command'] -cne "query $Topic" -or $answer['exitCode'] -ne $r.Code -or $answer['verdict'] -cne $r.Verdict) {
            'query JSON command, verdict or exit code disagrees with the run'
        }
        if ($VerifyQueryData) { & $VerifyQueryData $answer['data'] $r }
    }
}
# A check that is not a filedo run (a file tree, a size) - recorded as a row with no timing.
function Check([string]$name, [string[]]$problems) { Add-Row -Name $name -Ms 0 -MBps $null -Note '' -Problems @($problems | Where-Object { $_ }) }

# ---- fixtures and the byte-level judges --------------------------------------------------------

function Get-Manifest([string]$dir) {
    $m = @{}
    $base = (Get-Item -LiteralPath $dir).FullName.TrimEnd('\')
    foreach ($f in Get-ChildItem -LiteralPath $dir -Recurse -File -Force) {
        $m[$f.FullName.Substring($base.Length + 1)] = [pscustomobject]@{ Size = $f.Length; Hash = (Get-FileSha256 $f.FullName); Time = $f.LastWriteTimeUtc }
    }
    $m
}
# The problems between the source manifest and a result: a missing or extra file, another size or
# hash, a modification time off by more than two seconds (copy and the containers keep it).
function Compare-Manifest($want, $got, [switch]$IgnoreTime) {
    foreach ($k in $want.Keys) {
        if (-not $got.ContainsKey($k)) { "missing: $k"; continue }
        if ($got[$k].Size -ne $want[$k].Size) { "size differs: $k ($($got[$k].Size), want $($want[$k].Size))"; continue }
        if ($got[$k].Hash -ne $want[$k].Hash) { "content differs: $k" }
        elseif (-not $IgnoreTime -and [math]::Abs(($got[$k].Time - $want[$k].Time).TotalSeconds) -gt 2) { "modification time differs: $k" }
    }
    foreach ($k in $got.Keys) { if (-not $want.ContainsKey($k)) { "extra: $k" } }
}
function New-SourceTree([string]$dir) {
    $rnd = [Random]::new(20261002)
    $i = 0
    $put = {
        param([string]$rel, [byte[]]$bytes)
        $path = Join-Path $dir $rel
        New-ScratchFolder (Split-Path $path)
        Write-ScratchBytes $path $bytes
        Set-ScratchTime $path (([datetime]'2025-03-01T10:00:00').AddMinutes((++$script:fixtureStep) * 17))
    }
    $script:fixtureStep = 0
    $rand = { param([int]$size) $b = New-Object byte[] $size; $rnd.NextBytes($b); , $b }
    foreach ($i in 1..24) { & $put ('a\f{0:00}.bin' -f $i) (& $rand ($i * 29KB)) }
    & $put 'big.bin' (& $rand (4 * $MiB))
    & $put 'a\b\empty.bin' ([byte[]]@())
    $uni = [string]::new([char[]](0x444, 0x430, 0x439, 0x43B, 0x2D, 0x451))   # a Cyrillic name, on purpose
    & $put "with space\$uni.txt" ([Text.Encoding]::UTF8.GetBytes('text under a spaced and non-Latin path'))
    $dup = & $rand (64KB)
    foreach ($d in 'd1', 'd2', 'd3') { & $put "dups\$d.bin" $dup }
    Get-Manifest $dir
}
# ---- the load plan -----------------------------------------------------------------------------------
# Every size below is chosen so the operation it feeds runs for seconds: long enough that process start-up and
# scheduling noise is a few percent of it, and a real loss of speed shows. The figures come from measuring
# this build on 2026-10-02 (a NVMe system drive, Defender on): per-file work dominates copy (about 1 ms a
# file; safecopy and synccopy 2.5), check (0.27 ms), cd, wipe (0.09 ms) and cmp .. del (2.3 ms and worse
# above 1000 files); bytes dominate secure / unsecure / fdsec verify (250-700 MB/s), speed and the
# virtual-disk files. compare reads metadata only (0.01 ms a file) and a big-file copy runs at 2 GB/s: neither
# can be made to last seconds with a sane amount of data, so they are timed and cannot gate. A load step
# that runs shorter than MinStepMs is reported, so a plan that has gone stale (an operation got faster) says so.
$Load = [pscustomobject]@{
    CopyFiles = 2400        # the copy modes
    ManyFiles = 4500        # in each of two trees: check, deep check (first runs cost about 1 ms a file); cd and wipe take both
    CmpFiles = 1000         # cmp .. del
    BigFiles = 6; BigMiB = 128   # secure / verify / unsecure: 768 MiB
    Suite2MiB = 640         # secure, suite 2 (one file; about 250 MB/s secure, 400 unsecure)
    SpeedMB = 1536          # folder speed
    VdMiB = 1536            # the virtual-disk container files (clone is the slow one: about 200 MB/s)
    MinFreeGiB = 8          # the plan peaks at about 4.5 GiB of the temp drive (the 1.5 GiB containers and their raw export); a gate against a full disk
    MinStepMs = 1500
    ShortByNature = @('load: compare', 'load: copy again, all there', 'load: copy, big files', 'load: fdsec verify', 'load: vd verify', 'load: wipe the many-file tree', 'load: cd', 'load: unsecure the big tree', 'load: unsecure, suite 2', 'load: vd new, fast (all allocated)')
}
# Small random files in numbered folders, each file its own length; a shared buffer keeps the fixture quick.
function New-SmallFiles([string]$dir, [int]$count, [int]$minSize, [int]$spread, [int]$perDir, [int]$seed) {
    $rnd = [Random]::new($seed)
    $buf = New-Object byte[] ($minSize + $spread)
    $sub = $dir
    for ($i = 0; $i -lt $count; $i++) {
        if ($i % $perDir -eq 0) { $sub = Join-Path $dir ('d{0:000}' -f [int]($i / $perDir)); New-ScratchFolder $sub }
        $rnd.NextBytes($buf)
        $fs = [IO.File]::Create((Join-Path $sub ('f{0:00000}.dat' -f $i)))
        $fs.Write($buf, 0, $minSize + $rnd.Next($spread + 1)); $fs.Dispose()
    }
}
# Big random files, the random bytes made once per file so no two files are alike.
function New-BigFile([string]$path, [int]$sizeMiB, [int]$seed) {   # not "$mib": variable names are case-insensitive and $MiB is the unit
    $rnd = [Random]::new($seed)
    $buf = New-Object byte[] (1 * $MiB)
    $fs = [IO.File]::Create($path)
    try { for ($i = 0; $i -lt $sizeMiB; $i++) { $rnd.NextBytes($buf); $fs.Write($buf, 0, $buf.Length) } } finally { $fs.Dispose() }
}
function New-DupFolder([string]$dir) {
    New-ScratchFolder $dir
    $b = New-Object byte[] (48KB); ([Random]::new(7)).NextBytes($b)
    $year = 2020
    foreach ($d in 'older', 'middle', 'newer') {
        $p = Join-Path $dir "$d.bin"
        Write-ScratchBytes $p $b
        Set-ScratchTime $p ([datetime]"$year-06-01T12:00:00") -Created
        $year += 2
    }
    $u = New-Object byte[] (30KB); ([Random]::new(8)).NextBytes($u)
    Write-ScratchBytes (Join-Path $dir 'unique.bin') $u
}
# Three files with the same bytes and names that sort apart: what the abc / xyz rules choose between.
function New-NameDupFolder([string]$dir) {
    New-ScratchFolder $dir
    $b = New-Object byte[] (4KB); ([Random]::new(5)).NextBytes($b)
    foreach ($d in 'alpha', 'mike', 'zulu') { Write-ScratchBytes (Join-Path $dir "$d.bin") $b }
}
function Remove-Scratch([string]$path) {
    # Only ever something this run made: under the temp folder, named for this run or its parts.
    $temp = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    $full = [IO.Path]::GetFullPath($path)
    if (-not $full.StartsWith($temp, [StringComparison]::OrdinalIgnoreCase) -or -not $full.StartsWith($script:Work, [StringComparison]::OrdinalIgnoreCase)) { return }
    # git writes its objects read-only: filedo deletes them, and the wrapper's native way uses -Force.
    Remove-ScratchItem $full
}
# FILEDO-0375: the undoable verbs this run proves (delete, cmp .. del, the mirror prune) move files to the Recycle
# Bin, and an undoable delete costs time per item already there (FILEDO-0374), so runs that left their files in
# the bin made every later run slower. At the end the run removes from the bin exactly the items whose original
# path was under its own scratch folders - read from this user's $I records - and nothing else. Returns the count.
function Clear-OwnRecycleBinItems([string[]]$Prefixes) {
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $removed = 0
    foreach ($drive in @($Prefixes | ForEach-Object { [IO.Path]::GetPathRoot($_) } | Select-Object -Unique)) {
        $bin = Join-Path $drive "`$Recycle.Bin\$sid"
        if (-not (Test-FileDoPath -Path $bin -PathType Container)) { continue }
        # The $I records are hidden, so the list is asked directly (Get-FileDoListing leaves hidden entries out).
        $records = Invoke-FileDoStep {
            $res = Invoke-FileDoJson -Operation 'list' -Arguments @('list', $bin, '--type', 'file', '--name', '$I*', '--depth', '1')
            if ($res.Available -and $res.Ok -and -not $res.Json.data.truncated -and -not $res.Json.data.incomplete) {
                @($res.Json.data.files) | Where-Object { $_ } | ForEach-Object { [IO.FileInfo]::new([IO.Path]::Combine($bin, [string]$_.path)) }
            } else { Get-ChildItem -LiteralPath $bin -Force -File -Filter '$I*' -ErrorAction SilentlyContinue }
        }
        foreach ($info in @($records)) {
            try {
                $b = [IO.File]::ReadAllBytes($info.FullName)
                if ($b.Length -lt 26) { continue }
                # $I layout: version (8 bytes), size (8), deletion time (8); version 2 then the path length in
                # characters (4) and the path, version 1 a fixed 260-character path.
                $ver = [BitConverter]::ToInt64($b, 0)
                $orig = if ($ver -eq 2 -and $b.Length -ge 30) {
                    [Text.Encoding]::Unicode.GetString($b, 28, [Math]::Min([BitConverter]::ToInt32($b, 24) * 2, $b.Length - 28))
                } elseif ($ver -eq 1) {
                    [Text.Encoding]::Unicode.GetString($b, 24, [Math]::Min(520, $b.Length - 24))
                } else { continue }
                $orig = ($orig -split "`0")[0]
                $ours = $false
                foreach ($p in $Prefixes) {
                    $p = $p.TrimEnd('\')
                    if ($orig.Equals($p, [StringComparison]::OrdinalIgnoreCase) -or $orig.StartsWith("$p\", [StringComparison]::OrdinalIgnoreCase)) { $ours = $true }
                }
                if (-not $ours) { continue }
                $data = Join-Path $bin ('$R' + $info.Name.Substring(2))
                Remove-ScratchItem $data
                Remove-ScratchItem $info.FullName
                $removed++
            } catch { }
        }
    }
    $removed
}
function Count-Files([string]$dir) { if (Test-Path -LiteralPath $dir) { @(Get-ChildItem -LiteralPath $dir -Recurse -File -Force).Count } else { 0 } }

function Test-CopyNumbers($r, [int]$files, [long]$bytes) {
    if ((N $r 'copiedFiles') -ne $files) { "copiedFiles = $(N $r 'copiedFiles'), want $files" }
    if ((N $r 'copiedBytes') -ne $bytes) { "copiedBytes = $(N $r 'copiedBytes'), want $bytes" }
    foreach ($z in 'failedFiles', 'keptFiles', 'nameCollisions', 'damagedSkippedFiles', 'uncheckedFiles', 'notRegularFiles') {
        if ((N $r $z) -ne 0) { "$z = $(N $r $z), want 0" }
    }
}
# SP-0208 (CLI-EVENT-STREAM 0.17 item D): the numbers a generation run publishes, and what its set folder holds.
function Test-GenNumbers($r, [int]$generation, [int]$retired, [int]$keep = 3) {
    if ((N $r 'generation') -ne $generation) { "generation = $(N $r 'generation'), want $generation" }
    if ((N $r 'retiredGeneration') -ne $retired) { "retiredGeneration = $(N $r 'retiredGeneration'), want $retired" }
    if ((N $r 'keepCount') -ne $keep) { "keepCount = $(N $r 'keepCount'), want $keep" }
}
function Test-GenFolder([string]$dir, [string]$stem, [int]$zips, [int]$sealed) {
    $all = @(Get-ChildItem -LiteralPath $dir -File -Force)
    $z = @($all | Where-Object { $_.Name -like '*.zip' }).Count
    $c = @($all | Where-Object { $_.Name -like '*.fd-sec' }).Count
    if ($z -ne $zips) { "$z zip(s) in the set folder, want $zips" }
    if ($c -ne $sealed) { "$c sealed container(s) in the set folder, want $sealed" }
    foreach ($f in $all) { if ($f.Name -notmatch ('^' + [regex]::Escape($stem) + '_\d{3}\.(zip|fd-sec)$')) { "$($f.Name) is not a whole-name member of the $stem set" } }
    if (@($all | Where-Object { $_.Name -like '*.filedo-partial' }).Count) { 'a .filedo-partial was left in the set folder' }
}
# The closed token a refusal carries in details.reason of its error finding ('' when the event stream names none).
function Get-EventReason($r) {
    foreach ($line in ((Read-Shared $r.Events) -split "`r?`n")) {
        if ($line -like '*"reason"*') {
            try {
                $o = $line | ConvertFrom-Json
                if ($o.data.PSObject.Properties['details'] -and $o.data.details.PSObject.Properties['reason']) { return [string]$o.data.details.reason }
            } catch { }
        }
    }
    ''
}

# ---- tier 1: a scratch folder, no elevation ------------------------------------------------------

function Invoke-Tier1 {
    $script:Tier = '1'
    # FILEDO-1152: the fixture and clean-up steps go through the installed filedo (scripts/filedo-cli.ps1;
    # native with FILEDO_CLI_DISABLE=1 or without FileDO). What judges a filedo answer stays native.
    . (Join-Path $PSScriptRoot '..\scripts\filedo-cli.ps1')
    # A helper call has its own state folder: history and `undo list` of the run under test must not see it.
    function Invoke-Helper([scriptblock]$Step) {
        $saved = $env:FILEDO_STATE_DIR
        $env:FILEDO_STATE_DIR = Join-Path $Work 'state-helper'
        try { & $Step } finally { $env:FILEDO_STATE_DIR = $saved }
    }
    function Copy-Fixture([string]$From, [string]$To) { Invoke-Helper { Copy-FileDoItem -Source $From -Destination $To -Replace -Permanent } }
    function Remove-Fixture([string]$Path) { Invoke-Helper { Remove-FileDoItem -Path $Path -Permanent } }
    function New-Folder([string[]]$Path) { Invoke-Helper { foreach ($one in $Path) { New-FileDoDirectory -Path $one } } }
    # UTF-8 without BOM, exactly the given characters.
    function Write-Fixture([string]$Path, [string]$Text) {
        Invoke-Helper {
            $res = Invoke-FileDoJson -Operation 'write-text' -Arguments @('write-text', $Path, '--text', $Text, '--replace')
            if (-not $res.Available) { [IO.File]::WriteAllText($Path, $Text, [Text.UTF8Encoding]::new($false)) }
            elseif (-not $res.Ok) { throw "filedo write-text failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)" }
        }
    }
    function Set-FixtureTime([string]$Path, [datetime]$LocalTime) {
        Invoke-Helper {
            $stamp = $LocalTime.ToString('yyyy-MM-dd HH:mm:ss', [Globalization.CultureInfo]::InvariantCulture)
            $res = Invoke-FileDoJson -Operation 'touch' -Arguments @('touch', $Path, '--date', $stamp, '--permanent')
            if (-not $res.Available) { [IO.File]::SetLastWriteTime($Path, $LocalTime) }
            elseif (-not $res.Ok) { throw "filedo touch failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)" }
        }
    }
    $env:FILEDO_STATE_DIR = Join-Path $Work 'state'
    $src = Join-Path $Work 'src'
    Write-Host "`n== Tier 1: operations on scratch data ($Work) ==" -ForegroundColor Cyan
    $want = New-SourceTree $src
    $nFiles = $want.Count
    $nBytes = ($want.Values | Measure-Object Size -Sum).Sum
    $nReadable = @($want.Values | Where-Object { $_.Size -gt 0 }).Count
    Write-Host ("  source tree: {0} files, {1:N1} MiB" -f $nFiles, ($nBytes / $MiB))

    # -- help and the ways a command line is wrong: they must say so and exit 10
    [void](Op 'help: help is the detailed screen' @('help') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch 'DEVICE OPERATIONS' -or $r.Text -notmatch 'VIRTUAL DISKS') { 'the detailed help lacks its device or virtual-disk sections' }
    })
    [void](Op 'help: -? lists the main operations' @('-?') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch 'MAIN OPERATIONS') { 'the short help does not list the main operations' }
    })
    [void](Op 'help: per-command help for backup' @('help', 'backup') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch 'APPLICABLE OBJECT KINDS' -or $r.Text -notmatch '0\.\.9' -or $r.Text -notmatch 'keep-days') { 'per-command help for backup lacks object kinds or parameter ranges' }
    })
    [void](Op 'help: command --help for vd mount' @('vd', 'mount', '--help') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch 'APPLICABLE OBJECT KINDS' -or $r.Text -notmatch 'Administrator') { 'vd mount --help lacks object kinds or elevation info' }
    })
    [void](Op 'usage: an unknown command' @('bogusverb') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r) if ($r.Text -notmatch 'Unknown command') { 'no "Unknown command" message' }
    })
    [void](Op 'usage: copy without a target' @('copy', $src) -Code @(10) -Verdict @('Not proven') -Verify {
        param($r) if ($r.Text -notmatch 'requires source and target') { 'no "requires source and target" message' }
    })
    [void](Op 'usage: compare with one path' @('compare', $src) -Code @(10) -Verdict @('Not proven'))
    [void](Op 'usage: info of a path that is not there' @((Join-Path $Work 'no-such-folder'), 'info') -Code @(11) -Verdict @('Not proven') -Verify {
        param($r) if ($r.Text -notmatch 'does not exist') { 'no "does not exist" message' }
    })

    # -- information
    [void](Op 'info: folder' @($src, 'info'))
    [void](Op 'info: folder, short' @($src, 'info', 'short') -Verify {
        param($r) if ($r.Text -notmatch "Full Contains:\s+$nFiles files") { "the short info does not count $nFiles files" }
    })
    [void](Op 'info: file' @((Join-Path $src 'big.bin'), 'info') -Verify {
        param($r) if ($r.Text -notmatch 'Access:\s+read:') { 'info does not say who may read the file' }
    })
    [void](Op 'info: program' @((Join-Path $env:SystemRoot 'System32\notepad.exe'), 'info') -Verify {
        param($r) if ($r.Text -notmatch 'Binary:\s+program, \S+.*file version \d') { 'info does not name the build of a program' }
    })
    # `device C: info` walks the whole drive (measured: over 60 s on a system drive), so a device's info
    # is only run on the small mounted disk of tier 2.

    # -- speed, and the clean that follows a kept test file
    [void](Op 'speed: 8 MB, deleted after' @('folder', $Work, 'speed', '8') -Bytes (16 * $MiB) -Verify {
        param($r)
        if ((N $r 'fileSizeMB') -ne 8) { "fileSizeMB = $(N $r 'fileSizeMB'), want 8" }
        if (-not ((N $r 'uploadMBps') -gt 0 -and (N $r 'downloadMBps') -gt 0)) { 'a speed is not positive' }
        Note ('up {0:N0} / down {1:N0} MB/s' -f (N $r 'uploadMBps'), (N $r 'downloadMBps'))
        $left = @(Get-ChildItem -LiteralPath $Work -Filter 'speedtest*').Count
        if ($left) { "$left speedtest file(s) left behind" }
    })
    [void](Op 'speed: 2 MB, nodel' @('folder', $Work, 'speed', '2', 'nodel') -Verify {
        param($r)
        $left = @(Get-ChildItem -LiteralPath $Work -Filter 'speedtest*').Count
        if ($left -ne 1) { "$left speedtest files kept, want 1" }
    })
    [void](Op 'clean: the kept test file' @('folder', $Work, 'clean', '--yes') -Verify {
        param($r)
        if ((N $r 'filesDeleted') -ne 1) { "filesDeleted = $(N $r 'filesDeleted'), want 1" }
        $left = @(Get-ChildItem -LiteralPath $Work -Filter 'speedtest*').Count
        if ($left) { "$left speedtest file(s) still there" }
    })

    # -- the seven copy modes: the bytes, the names and the times must arrive
    foreach ($mode in 'copy', 'fastcopy', 'balanced', 'maxcopy', 'smartcopy', 'safecopy', 'synccopy') {
        $dst = Join-Path $Work "dst-$mode"
        [void](Op "copy: $mode" @($mode, $src, $dst) -Bytes $nBytes -Verify {
            param($r)
            Test-CopyNumbers $r $nFiles $nBytes
            Compare-Manifest $want (Get-Manifest $dst)
        })
        if ($mode -notin 'copy', 'balanced', 'maxcopy') { Remove-Scratch $dst }
    }
    $dstPre = Join-Path $Work 'dst-precount'
    [void](Op 'copy: --precount' @('copy', $src, $dstPre, '--precount') -Bytes $nBytes -Verify {
        param($r)
        Test-CopyNumbers $r $nFiles $nBytes
        Compare-Manifest $want (Get-Manifest $dstPre)
    })
    Remove-Scratch $dstPre
    # A stop that was asked for before the start ends the run Stopped (exit 16), and what is under a final
    # name is whole: copy writes through a temporary name, so nothing half-written may be left.
    $stopFlag = Join-Path $Work 'stop.flag'; Write-Fixture $stopFlag "stop`r`n"
    $dstStop = Join-Path $Work 'dst-stop'
    [void](Op 'copy: --stop-file asked before the start' @('copy', $src, $dstStop, '--stop-file', $stopFlag) -Code @(16) -Verdict @('Stopped') -Verify {
        param($r)
        if (Test-Path -LiteralPath $dstStop) {
            $got = Get-Manifest $dstStop
            foreach ($k in $got.Keys) { if (-not $want.ContainsKey($k) -or $got[$k].Hash -ne $want[$k].Hash) { "not a whole file under its final name: $k" } }
        }
    })
    Remove-Scratch $dstStop; Remove-Scratch $stopFlag
    $dstCopy = Join-Path $Work 'dst-copy'
    [void](Op 'copy: again, nothing to do' @('copy', $src, $dstCopy) -Verify {
        param($r)
        if ((N $r 'alreadyThereFiles') -ne $nFiles) { "alreadyThereFiles = $(N $r 'alreadyThereFiles'), want $nFiles" }
        if ((N $r 'copiedFiles') -ne 0) { "copiedFiles = $(N $r 'copiedFiles'), want 0" }
    })
    [void](Op 'copy: one file' @('file', (Join-Path $src 'big.bin'), 'copy', (Join-Path $Work 'big-copy.bin')) -Bytes (4 * $MiB) -Verify {
        param($r)
        if ((Get-FileSha256 (Join-Path $Work 'big-copy.bin')) -ne $want['big.bin'].Hash) { 'the copied file differs' }
    })

    # -- compare: the counts are in the result event now (SP-0130 rule 16); the
    #    byte-level manifest stays the independent judge of tree equality
    [void](Op 'compare: identical trees' @('compare', $src, $dstCopy) -Verify {
        param($r)
        foreach ($pair in @(@('onlyInSource', 0), @('onlyInTarget', 0), @('differentFiles', 0), @('sameFiles', $nFiles), @('totalSource', $nFiles), @('totalTarget', $nFiles))) {
            if ((N $r $pair[0]) -ne $pair[1]) { "$($pair[0]) = $(N $r $pair[0]), want $($pair[1])" }
        }
    })
    Remove-Fixture (Join-Path $dstCopy 'a\f01.bin')
    Write-Fixture (Join-Path $dstCopy 'a\f02.bin') "cut short`r`n"
    Set-FixtureTime (Join-Path $dstCopy 'a\f02.bin') $want['a\f02.bin'].Time.ToLocalTime()
    [void](Op 'compare: one missing, one cut short' @('compare', $src, $dstCopy, '--strict') -Code @(1) -Verdict @('Failed') -Verify {
        param($r)
        if ((N $r 'onlyInSource') -ne 1) { "onlyInSource = $(N $r 'onlyInSource'), want 1" }
        if ((N $r 'differentFiles') -ne 1) { "differentFiles = $(N $r 'differentFiles'), want 1" }
    })
    [void](Op 'copy: refuses to overwrite a different file' @('copy', $src, $dstCopy) -Code @(2) -Verdict @('Not proven') -Verify {
        param($r)
        if ((N $r 'copiedFiles') -ne 1) { "copiedFiles = $(N $r 'copiedFiles'), want 1 (the missing file)" }
        if ((N $r 'keptFiles') -ne 1) { "keptFiles = $(N $r 'keptFiles'), want 1" }
        if ((Get-Item -LiteralPath (Join-Path $dstCopy 'a\f02.bin')).Length -ge 100) { 'the different file was overwritten' }
        if ((Get-FileSha256 (Join-Path $dstCopy 'a\f01.bin')) -ne $want['a\f01.bin'].Hash) { 'the missing file came back wrong' }
    })
    Remove-Scratch $dstCopy

    $dstA = Join-Path $Work 'dst-balanced'; $dstB = Join-Path $Work 'dst-maxcopy'
    [void](Op 'cmp: del source (identical pairs)' @('cmp', $dstA, $dstB, 'del', 'source', '-y') -Verify {
        param($r)
        $left = Count-Files $dstA
        if ($left) { "$left file(s) still in the source of the pair" }
        Compare-Manifest $want (Get-Manifest $dstB)
    })
    Remove-Scratch $dstA; Remove-Scratch $dstB

    # -- duplicates: the report, the age rules (old / new) and the name rules (abc / xyz)
    [void](Op 'cd: report' @($src, 'cd', 'short') -Verify {
        param($r)
        if ((N $r 'duplicateGroups') -ne 1) { "duplicateGroups = $(N $r 'duplicateGroups'), want 1" }
        if ((N $r 'duplicateFiles') -ne 2) { "duplicateFiles = $(N $r 'duplicateFiles'), want 2" }
        if ((N $r 'filesScanned') -ne $nReadable) { "filesScanned = $(N $r 'filesScanned'), want $nReadable" }
    })
    $dupDel = Join-Path $Work 'dups-del'; New-DupFolder $dupDel
    [void](Op 'cd: del old, keep the newest' @($dupDel, 'cd', 'del', 'old', '-y') -Verify {
        param($r)
        if ((N $r 'deleted') -ne 2) { "deleted = $(N $r 'deleted'), want 2" }
        $left = @(Get-ChildItem -LiteralPath $dupDel -File | ForEach-Object Name | Sort-Object)
        if (($left -join ',') -ne 'newer.bin,unique.bin') { "left: $($left -join ', '); want newer.bin, unique.bin" }
    })
    $dupMove = Join-Path $Work 'dups-move'; New-DupFolder $dupMove
    $moved = Join-Path $Work 'dups-moved'; New-Folder $moved
    [void](Op 'cd: move new, keep the oldest' @($dupMove, 'cd', 'move', $moved, 'new', '-y') -Verify {
        param($r)
        if ((N $r 'moved') -ne 2) { "moved = $(N $r 'moved'), want 2" }
        if ((Count-Files $moved) -ne 2) { "$(Count-Files $moved) file(s) in the move target, want 2" }
        if (-not (Test-Path -LiteralPath (Join-Path $dupMove 'older.bin'))) { 'the oldest copy is gone' }
    })
    foreach ($rule in @(@('abc', 'zulu.bin'), @('xyz', 'alpha.bin'))) {
        $dupName = Join-Path $Work "dups-$($rule[0])"; New-NameDupFolder $dupName
        $keeps = $rule[1]
        [void](Op "cd: del $($rule[0]), keep $keeps" @($dupName, 'cd', 'del', $rule[0], '-y') -Verify {
            param($r)
            $left = @(Get-ChildItem -LiteralPath $dupName -File | ForEach-Object Name)
            if (($left -join ',') -ne $keeps) { "left: $($left -join ', '); want only $keeps" }
        })
    }

    # -- check: the default, its modes, the good list, the report; and the companion launcher over the same verb
    [void](Op 'check: tree' @('check', $src) -Verify {
        param($r)
        if ((N $r 'checkedFiles') -ne $nReadable) { "checkedFiles = $(N $r 'checkedFiles'), want $nReadable (empty files are not read)" }
        if ((N $r 'damagedFiles') -ne 0) { "damagedFiles = $(N $r 'damagedFiles'), want 0" }
    })
    [void](Op 'check: deep mode' @('check', $src, '--mode', 'deep') -Verify {
        param($r) if ((N $r 'checkedFiles') -ne $nReadable) { "checkedFiles = $(N $r 'checkedFiles'), want $nReadable" }
    })
    [void](Op 'check: --include-ext' @('check', $src, '--include-ext', 'txt') -Verify {
        param($r) if ((N $r 'checkedFiles') -ne 1) { "checkedFiles = $(N $r 'checkedFiles'), want 1 (the one .txt)" }
    })
    # --max-files is a hard limit: a read is claimed before the file is opened,
    # so not one file past the limit is read (SP-0130 R5). The sweep stops the moment the
    # limit is hit, so how many files the walk had reached by then (totalFiles, and the
    # checked/unverified split) races with the workers: the limit itself is verified every
    # run, but the counts cannot be compared against the baseline (run ops-20261003-222014
    # failed on nothing else but this count).
    [void](Op 'check: --max-files stops at the limit' @('check', $src, '--max-files', '2', '--single-reader', 'off', '--workers', '20') -NoSig -Verify {
        param($r)
        $read = (N $r 'checkedFiles') + (N $r 'unverifiedFiles')
        if ($read -ne 2) { "checkedFiles + unverifiedFiles = $read, want 2" }
    })
    $report = Join-Path $Work 'check-report.json'
    [void](Op 'check: --report json' @('check', $src, '--report', 'json', '--report-file', $report) -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $report)) { return 'no report file written' }
        $rows = @(Get-Content -LiteralPath $report -Raw | ConvertFrom-Json)
        $ok = @($rows | Where-Object { $_.status -eq 'ok' }).Count
        if ($ok -ne $nReadable) { "$ok ok rows in the report, want $nReadable" }
    })
    # Every file is on the good list by now: a resumed run reads none of them
    # and ends Passed - the good list is check's own proof (SP-0130 D2).
    [void](Op 'check: --resume skips what was read' @('check', $src, '--resume') -Verify {
        param($r)
        if ((N $r 'skippedGoodFiles') -ne $nReadable) { "skippedGoodFiles = $(N $r 'skippedGoodFiles'), want $nReadable" }
        if ((N $r 'checkedFiles') -ne 0) { "checkedFiles = $(N $r 'checkedFiles'), want 0" }
    })
    $companion = Join-Path (Split-Path $script:Exe -Parent) 'filedo_check.exe'
    if (Invoke-FileDoStep { Test-FileDoPath -Path $companion }) {
        [void](Op 'check: companion launcher' @($src, '--no-history') -Exe $companion -Bare)
    } else {
        $script:Skipped.Add('check: companion launcher (filedo_check.exe is not beside filedo.exe)')
        $script:SkippedPrefix.Add('check: companion')
    }

    # -- history: a run leaves an entry, its password never
    $pw = 'p:Pa55word'
    $histFile = Join-Path $Work 'hist-secret.bin'; Copy-Fixture (Join-Path $src 'a\f03.bin') $histFile
    $histSecret = 'Hist-SECRET-7731'
    [void](Op 'history: a password on the line is not stored' @($histFile, 'secure', "p:$histSecret") -History -Verify {
        param($r)
        # A run without an undo stays in history.pending.jsonl until the next fold.
        $files = @(Get-ChildItem -LiteralPath (Join-Path $Work 'state') -Recurse -File -Filter 'history.*' -ErrorAction SilentlyContinue | Where-Object { $_.Name -eq 'history.json' -or $_.Name -like 'history.pending.*' })
        $entries = 0
        if (-not $files.Count) { 'no history file was written' }
        foreach ($f in $files) {
            $raw = Read-Shared $f.FullName
            if ($raw -match [regex]::Escape($histSecret)) { "the password is in $($f.Name)" }
            if ($f.Name -eq 'history.json') { $entries += @(ConvertFrom-Json $raw -ErrorAction SilentlyContinue).Count }
            else { $entries += @($raw -split "`n" | Where-Object { $_.Trim() }).Count }
        }
        if ($files.Count -and $entries -ne 1) { "the history holds $entries entries, want exactly 1 (legacy files leaked into the override state folder)" }
    })
    [void](Op 'history: hist lists the run' @('hist') -NoEvents -Verify {
        param($r)
        if ($r.Text -notmatch 'hist-secret\.bin') { 'hist does not list the secure run' }
        elseif ($r.Text -notmatch 'Last 1 history entries:') { 'hist does not list exactly 1 entry' }
    })

    # -- containers: .fd-sec in the three suites, and every way it must refuse
    $one = Join-Path $Work 'one.bin'; Copy-Fixture (Join-Path $src 'a\f20.bin') $one
    $oneHash = Get-FileSha256 $one
    $oneC = Join-Path $Work 'one.fd-sec'
    [void](Op 'secure: file, suite 1' @($one, 'secure', $pw) -Bytes (Get-Item $one).Length -Verify {
        param($r)
        if (-not (Test-Path $oneC)) { 'no container written' } elseif ((Get-Item $oneC).Length -le (Get-Item $one).Length) { 'the container is not larger than its content' }
    })
    [void](Op 'fdsec: info' @('fdsec', 'info', $oneC, $pw) -Verdict @('Passed'))
    [void](Op 'fdsec: verify' @('fdsec', 'verify', $oneC, $pw) -Verdict @('Passed'))
    $oneOut = Join-Path $Work 'one-out.bin'
    [void](Op 'unsecure: file, suite 1' @($oneC, 'unsecure', 'to', $oneOut, $pw) -Bytes (Get-Item $one).Length -Verify {
        param($r)
        if (-not (Test-Path $oneOut)) { 'nothing restored' } elseif ((Get-FileSha256 $oneOut) -ne $oneHash) { 'the restored file differs' }
    })
    $badOut = Join-Path $Work 'bad-out.bin'
    [void](Op 'unsecure: wrong password refused' @($oneC, 'unsecure', 'to', $badOut, 'p:not-the-password') -Code @(20) -Verdict @('Failed') -Verify {
        param($r) if (Test-Path $badOut) { 'a file was written for a wrong password' }
    })
    $big = Join-Path $Work 'tamper.bin'; Copy-Fixture (Join-Path $src 'big.bin') $big
    [void](Op 'secure: 4 MB, for the damage tests' @($big, 'secure', $pw) -Bytes (4 * $MiB))
    $bigC = Join-Path $Work 'tamper.fd-sec'
    $bytes = [IO.File]::ReadAllBytes($bigC)
    $flip = $bytes.Clone(); $flip[[int]($flip.Length / 2)] = $flip[[int]($flip.Length / 2)] -bxor 0xFF
    Write-ScratchBytes (Join-Path $Work 'flipped.fd-sec') $flip
    Write-ScratchBytes (Join-Path $Work 'cut.fd-sec') ($bytes[0..([int]($bytes.Length / 2))])
    [void](Op 'fdsec: verify, a flipped byte refused' @('fdsec', 'verify', (Join-Path $Work 'flipped.fd-sec'), $pw) -Code @(20, 21) -Verdict @('Failed'))
    [void](Op 'fdsec: verify, a cut container refused' @('fdsec', 'verify', (Join-Path $Work 'cut.fd-sec'), $pw) -Code @(21) -Verdict @('Failed'))
    # list and extract (FILEDO-0442): the password travels by environment, never on the command line
    $env:FILEDO_OPS_FDSEC_PW = $pw.Substring(2)
    $pe = 'pe:FILEDO_OPS_FDSEC_PW'
    [void](Op 'fdsec: list' @('fdsec', 'list', $oneC, $pe) -Verdict @('Passed'))
    $treeSrc = Join-Path $Work 'ftree'; New-Folder (Join-Path $treeSrc 'sub')
    Copy-Fixture (Join-Path $src 'a\f20.bin') (Join-Path $treeSrc 'top.bin')
    Copy-Fixture (Join-Path $src 'a\f12.bin') (Join-Path $treeSrc 'sub\inner.bin')
    $treeHash = Get-FileSha256 (Join-Path $treeSrc 'sub\inner.bin')
    [void](Op 'secure: folder, for list and extract' @($treeSrc, 'secure', $pw))
    $treeC = Join-Path $Work 'ftree.fd-sec'
    [void](Op 'fdsec: list, a folder' @('fdsec', 'list', $treeC, $pe) -Verdict @('Passed') -Verify {
        param($r) if ($r.Text -notmatch 'sub/inner\.bin') { 'the list does not name the entry' }
    })
    $treeOut = Join-Path $Work 'ftree-out'
    [void](Op 'fdsec: extract' @('fdsec', 'extract', $treeC, 'to', $treeOut, '--entry', 'sub', $pe) -Verify {
        param($r)
        if (-not (Test-Path (Join-Path $treeOut 'sub\inner.bin'))) { 'the chosen folder was not extracted' }
        elseif ((Get-FileSha256 (Join-Path $treeOut 'sub\inner.bin')) -ne $treeHash) { 'the extracted file differs' }
        elseif (Test-Path (Join-Path $treeOut 'top.bin')) { 'an entry nobody chose was extracted' }
    })
    Remove-Item Env:FILEDO_OPS_FDSEC_PW -ErrorAction SilentlyContinue
    $s2 = Join-Path $Work 's2.bin'; Copy-Fixture (Join-Path $src 'a\f12.bin') $s2
    $s2Hash = Get-FileSha256 $s2
    [void](Op 'secure: file, suite 2' @($s2, 'secure', $pw, 'suite2') -Bytes (Get-Item $s2).Length)
    $s2Out = Join-Path $Work 's2-out.bin'
    [void](Op 'unsecure: file, suite 2' @((Join-Path $Work 's2.fd-sec'), 'unsecure', 'to', $s2Out, $pw) -Verify {
        param($r) if (-not (Test-Path $s2Out) -or (Get-FileSha256 $s2Out) -ne $s2Hash) { 'the restored file differs' }
    })
    $folderC = Join-Path $Work 'src.fd-sec'
    [void](Op 'secure: folder, suite 3' @($src, 'secure', $pw) -Bytes $nBytes -Verify { param($r) if (-not (Test-Path $folderC)) { 'no container written' } })
    $restored = Join-Path $Work 'restored'
    [void](Op 'unsecure: folder tree' @($folderC, 'unsecure', 'to', $restored, $pw) -Bytes $nBytes -Verify {
        param($r) Compare-Manifest $want (Get-Manifest $restored)
    })
    Remove-Scratch $restored
    $gone = Join-Path $Work 'seal-del.bin'; Copy-Fixture (Join-Path $src 'a\f07.bin') $gone
    $goneHash = Get-FileSha256 $gone
    [void](Op 'secure: del removes the original' @($gone, 'secure', $pw, 'del', '-y') -Verify {
        param($r) if (Test-Path $gone) { 'the original is still there' }; if (-not (Test-Path (Join-Path $Work 'seal-del.fd-sec'))) { 'no container' }
    })
    $goneOut = Join-Path $Work 'seal-del-out.bin'
    [void](Op 'unsecure: the sealed-then-deleted file' @((Join-Path $Work 'seal-del.fd-sec'), 'unsecure', 'to', $goneOut, $pw) -Verify {
        param($r) if (-not (Test-Path $goneOut) -or (Get-FileSha256 $goneOut) -ne $goneHash) { 'the restored file differs' }
    })
    # SP-0126: a del nobody can answer is the usage class - the original and the verified container both stay.
    $kept = Join-Path $Work 'kept.bin'; Copy-Fixture (Join-Path $src 'a\f09.bin') $kept
    $keptHash = Get-FileSha256 $kept
    [void](Op 'secure: del, nobody to ask' @($kept, 'secure', $pw, 'del') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if (-not (Test-Path $kept)) { 'the original is gone although nobody confirmed the delete' }
        elseif ((Get-FileSha256 $kept) -ne $keptHash) { 'the original changed although nobody confirmed the delete' }
        if (-not (Test-Path (Join-Path $Work 'kept.fd-sec'))) { 'no container written' }
        if ($r.Text -notmatch '-y') { 'the refusal does not name -y' }
    })
    $keptOut = Join-Path $Work 'kept-out.bin'
    [void](Op 'unsecure: the container behind an unanswered del' @((Join-Path $Work 'kept.fd-sec'), 'unsecure', 'to', $keptOut, $pw) -Verify {
        param($r) if (-not (Test-Path $keptOut) -or (Get-FileSha256 $keptOut) -ne $keptHash) { 'the container behind an unanswered del does not restore' }
    })
    $revOut = Join-Path $Work 'reveal-out.bin'
    [void](Op 'reveal: -rw to a file' @($oneC, 'reveal', '-rw', 'to', $revOut, $pw) -Verify {
        param($r) if (-not (Test-Path $revOut) -or (Get-FileSha256 $revOut) -ne $oneHash) { 'the revealed file differs' }
    })

    # -- wipe: the typed word is the safety, --force skips only the prompt
    $wipeDir = Join-Path $Work 'wipe-me'
    foreach ($i in 1..3) { New-Folder (Join-Path $wipeDir "sub$i"); Write-Fixture (Join-Path $wipeDir "sub$i\f.txt") "x$i`r`n" }
    Write-Fixture (Join-Path $wipeDir 'top.txt') "top`r`n"
    [void](Op 'wipe: refused without the typed word' @('folder', $wipeDir, 'wipe') -Code @(10) -Verdict @('Not proven', 'Failed') -Verify {
        param($r) $left = Count-Files $wipeDir; if ($left -ne 4) { "$left of 4 files left - a wipe that was not confirmed deleted data" }
    })
    [void](Op 'wipe: --force on a plain folder' @('folder', $wipeDir, 'wipe', '--force') -Verify {
        param($r)
        if (Count-Files $wipeDir) { "$(Count-Files $wipeDir) file(s) left" }
        if (-not (Test-Path -LiteralPath $wipeDir)) { 'the folder itself is gone (it must stay)' }
    })

    # -- backup and restore (SP-0198): a plain zip, a sealed one, a wrong password, a taken name
    $bakDir = Join-Path $Work 'bak'; New-Folder $bakDir
    [void](Op 'backup: plain zip' @('backup', $src, 'to', $bakDir) -Bytes $nBytes -Verify {
        param($r)
        $z = @(Get-ChildItem -LiteralPath $bakDir -Filter '*.zip' -File)
        if ($z.Count -ne 1) { "want one zip in the destination, found $($z.Count)" }
        elseif ($r.Text -notmatch 'density: level [0-9]') { 'the density line is missing' }
    })
    $bakZip = @(Get-ChildItem -LiteralPath $bakDir -Filter '*.zip' -File)
    $bakBack = Join-Path $Work 'bak-back'
    if ($bakZip.Count -eq 1) {
        [void](Op 'backup: verify plain zip' @('backup', 'verify', $bakZip[0].FullName) -Bytes $nBytes -Verdict @('Passed'))
        $badZip = Join-Path $Work 'bak-damaged.zip'
        $zipBytes = [IO.File]::ReadAllBytes($bakZip[0].FullName)
        Write-ScratchBytes $badZip ($zipBytes[0..([int]($zipBytes.Length / 2))])
        [void](Op 'backup: verify truncated zip' @('backup', 'verify', $badZip) -Code @(1) -Verdict @('Failed'))
        Remove-Scratch $badZip
        # FILEDO-0441: test the zip, take the whole of it and a selection out, each as one run
        [void](Op 'archive: test' @('archive', 'test', $bakZip[0].FullName) -Bytes $nBytes -Verdict @('Passed'))
        $allOut = Join-Path $Work 'archive-all'
        [void](Op 'archive: extract whole zip' @('archive', 'extract', $bakZip[0].FullName, 'to', $allOut) -Bytes $nBytes -Verify {
            $want = @(Get-ChildItem -LiteralPath $src -Recurse -File).Count
            $got = @(Get-ChildItem -LiteralPath $allOut -Recurse -File).Count
            if ($got -lt $want) { "$got file(s) extracted, want at least $want" }
        })
        $pickList = Join-Path $Work 'archive-entries.txt'
        $pick = @(Invoke-Helper { Get-FileDoZipEntry -Path $bakZip[0].FullName } | Where-Object { $_.Name -notmatch '/$' } | Select-Object -First 3 | ForEach-Object Name)
        Write-Fixture $pickList (($pick -join "`r`n") + "`r`n")
        $pickOut = Join-Path $Work 'archive-picked'
        [void](Op 'archive: extract a selection' @('archive', 'extract', $bakZip[0].FullName, 'to', $pickOut, '--entries-from', $pickList) -Verify {
            $got = @(Get-ChildItem -LiteralPath $pickOut -Recurse -File).Count
            if ($got -ne $pick.Count) { "$got file(s) extracted, want $($pick.Count)" }
        })
        Remove-Scratch $allOut; Remove-Scratch $pickOut; Remove-Scratch $pickList
        [void](Op 'restore: plain zip' @('restore', $bakZip[0].FullName, 'to', $bakBack) -Bytes $nBytes -Verify {
            param($r) Compare-Manifest $want (Get-Manifest $bakBack)
        })
        $takenParent = Join-Path $Work 'bak-taken'
        $takenFolder = Join-Path $takenParent (Split-Path $src -Leaf)
        New-Folder $takenFolder
        Write-Fixture (Join-Path $takenFolder 'keep.txt') "preserve`r`n"
        [void](Op 'restore: a taken name, nobody to ask' @('restore', $bakZip[0].FullName, 'to', $takenParent) -Code @(10) -Verdict @('Not proven') -Verify {
            param($r) if (-not (Test-Path -LiteralPath (Join-Path $takenFolder 'keep.txt'))) { 'the existing destination changed' }
        })
        Remove-Scratch $takenParent
    }
    Remove-Scratch $bakBack
    [void](Op 'backup: sealed' @('backup', $src, 'to', $bakDir, 'sec', 'level', '1', $pw) -Bytes $nBytes -Verify {
        param($r)
        $c = @(Get-ChildItem -LiteralPath $bakDir -Filter '*.fd-sec' -File)
        if ($c.Count -ne 1) { "want one container in the destination, found $($c.Count)" }
        if (@(Get-ChildItem -LiteralPath $bakDir -File).Count -ne 2) { 'the sealed backup left a file beside the container' }
    })
    $bakSec = @(Get-ChildItem -LiteralPath $bakDir -Filter '*.fd-sec' -File)
    if ($bakSec.Count -eq 1) {
        [void](Op 'backup: verify sealed' @('backup', 'verify', $bakSec[0].FullName, $pw) -Bytes $nBytes -Verdict @('Passed'))
        [void](Op 'backup: verify sealed, wrong password refused' @('backup', 'verify', $bakSec[0].FullName, 'p:not-the-password') -Code @(20) -Verdict @('Failed'))
        $badBack = Join-Path $Work 'bak-bad'
        [void](Op 'restore: sealed, wrong password refused' @('restore', $bakSec[0].FullName, 'to', $badBack, 'p:not-the-password') -Code @(20) -Verdict @('Failed') -Verify {
            param($r) if (Test-Path -LiteralPath $badBack) { 'a folder was written for a wrong password' }
        })
        [void](Op 'restore: sealed' @('restore', $bakSec[0].FullName, 'to', $bakBack, $pw) -Bytes $nBytes -Verify {
            param($r) Compare-Manifest $want (Get-Manifest $bakBack)
        })
    }
    Remove-Scratch $bakBack
    Remove-Scratch $bakDir

    # -- backup generations (SP-0208, CLI-EVENT-STREAM 0.17 item D): a numbered set of three, a fourth run that retires
    # 001, the newest generation read back, two refusals that name their reason (rule 17), and a sealed set beside the plain one
    $genDir = Join-Path $Work 'bak-gen'; New-Folder $genDir
    $genStem = Split-Path $src -Leaf
    [void](Op 'backup: numbered set, run 1 of gen 3' @('backup', $src, 'to', $genDir, 'gen', '3') -Bytes $nBytes -Verdict @('Done') -Verify {
        param($r) Test-GenNumbers $r 1 0; Test-GenFolder $genDir $genStem 1 0
    })
    [void](Op 'backup: numbered set, run 2 of gen 3' @('backup', $src, 'to', $genDir, 'gen', '3') -Bytes $nBytes -Verdict @('Done') -Verify {
        param($r) Test-GenNumbers $r 2 0; Test-GenFolder $genDir $genStem 2 0
    })
    [void](Op 'backup: numbered set, run 3 of gen 3' @('backup', $src, 'to', $genDir, 'gen', '3') -Bytes $nBytes -Verdict @('Done') -Verify {
        param($r) Test-GenNumbers $r 3 0; Test-GenFolder $genDir $genStem 3 0
    })
    [void](Op 'backup: numbered set, run 4 retires 001' @('backup', $src, 'to', $genDir, 'gen', '3') -Bytes $nBytes -Verdict @('Done') -Verify {
        param($r) Test-GenNumbers $r 1 1; Test-GenFolder $genDir $genStem 3 0
    })
    $genBack = Join-Path $Work 'bak-gen-back'
    [void](Op 'restore: the generation that replaced 001' @('restore', (Join-Path $genDir "${genStem}_001.zip"), 'to', $genBack) -Bytes $nBytes -Verify {
        param($r) Compare-Manifest $want (Get-Manifest $genBack)
    })
    Remove-Scratch $genBack
    $genFile = Join-Path $Work 'gen-source.txt'; Write-Fixture $genFile "a file, not a folder`r`n"
    $genTo = Join-Path $Work 'gen-to.txt'; Write-Fixture $genTo "a file where a folder belongs`r`n"
    [void](Op 'backup: gen, the source is a file, refused' @('backup', $genFile, 'to', $genDir, 'gen', '3') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ((Get-EventReason $r) -ne 'backup-source-refused') { "reason '$(Get-EventReason $r)', want backup-source-refused" }
        Test-GenFolder $genDir $genStem 3 0
    })
    [void](Op 'backup: gen, to names a file, refused' @('backup', $src, 'to', $genTo, 'gen', '3') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ((Get-EventReason $r) -ne 'backup-destination-refused') { "reason '$(Get-EventReason $r)', want backup-destination-refused" }
        Test-GenFolder $genDir $genStem 3 0
    })
    # the password comes from a variable named by pe:, set for this one run only and never on the command line
    $genSecret = $pw.Substring(2)
    $env:FILEDO_OPS_GEN_PW = $genSecret
    try {
        [void](Op 'backup: gen, sealed beside the plain set' @('backup', $src, 'to', $genDir, 'gen', '3', 'sec', 'level', '1', 'pe:FILEDO_OPS_GEN_PW') -Bytes $nBytes -Verdict @('Done') -Verify {
            param($r)
            Test-GenNumbers $r 1 0
            Test-GenFolder $genDir $genStem 3 1
            if ((Read-Shared $r.Events) -match [regex]::Escape($genSecret) -or $r.Text -match [regex]::Escape($genSecret)) { 'the password reached the output or the event stream' }
        })
    } finally { Remove-Item Env:FILEDO_OPS_GEN_PW -ErrorAction SilentlyContinue }
    Remove-Scratch $genDir
    Remove-Scratch $genFile
    Remove-Scratch $genTo

    # -- backup dated retention (SP-0230, CLI-EVENT-STREAM 0.18 items I-K): keep-days 7 + keep-monthly
    $retDir = Join-Path $Work 'bak-ret'; New-Folder $retDir
    $retStem = 'OpsRet'
    $nowLocal = Get-Date
    $retM1a = (Get-Date -Year $nowLocal.Year -Month $nowLocal.Month -Day 1 -Hour 13 -Minute 0 -Second 0).AddMonths(-2)
    $retM1b = $retM1a.AddDays(12)
    $retM2a = (Get-Date -Year $nowLocal.Year -Month $nowLocal.Month -Day 1 -Hour 13 -Minute 0 -Second 0).AddMonths(-1)
    $retM2b = $retM2a.AddDays(10)
    if ($retM2b -ge $nowLocal.AddDays(-8)) {
        $retM1a = $retM1a.AddMonths(-1); $retM1b = $retM1b.AddMonths(-1)
        $retM2a = $retM2a.AddMonths(-1); $retM2b = $retM2b.AddMonths(-1)
    }
    $retSeed = @(
        "$retStem-$($retM1a.ToString('yyMMddHHmm')).zip",
        "$retStem-$($retM1b.ToString('yyMMddHHmm')).zip",
        "$retStem-$($retM2a.ToString('yyMMddHHmm')).zip",
        "$retStem-$($retM2b.ToString('yyMMddHHmm')).zip",
        'foreign.txt'
    )
    foreach ($fn in $retSeed) { Write-Fixture (Join-Path $retDir $fn) "seed`r`n" }
    [void](Op 'backup: dated retention with keep-monthly' @('backup', $src, 'to', $retDir, 'stem', $retStem, 'keep-days', '7', 'keep-monthly') -Bytes $nBytes -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'retiredCount') -ne 2) { "retiredCount = $(N $r 'retiredCount'), want 2" }
        if ((N $r 'keptCount') -ne 3) { "keptCount = $(N $r 'keptCount'), want 3" }
        if ((N $r 'keepDays') -ne 7) { "keepDays = $(N $r 'keepDays'), want 7" }
        if ((N $r 'monthlyKept') -ne 2) { "monthlyKept = $(N $r 'monthlyKept'), want 2" }
        if (-not (Test-Path -LiteralPath (Join-Path $retDir $retSeed[0])) -or -not (Test-Path -LiteralPath (Join-Path $retDir $retSeed[2]))) { 'earliest file of a month was retired' }
        if ((Test-Path -LiteralPath (Join-Path $retDir $retSeed[1])) -or (Test-Path -LiteralPath (Join-Path $retDir $retSeed[3]))) { 'expired non-monthly file stayed behind' }
        if (-not (Test-Path -LiteralPath (Join-Path $retDir 'foreign.txt'))) { 'foreign file was touched' }
    })
    [void](Op 'backup: gen with keep-days refused' @('backup', $src, 'to', $retDir, 'stem', $retStem, 'gen', '3', 'keep-days', '7') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if (@(Get-ChildItem -LiteralPath $retDir -File).Count -ne 4) { 'a refused combination changed the destination' }
    })
    Remove-Scratch $retDir

    # -- rehash (FILEDO-0242): a new SHA-256 in place, repeatable, nothing else left behind
    $rhSrc = Join-Path $Work 'rehash-src'
    $rhNested = Join-Path $rhSrc 'sub\deep'
    New-Folder $rhNested
    $rhJson = Join-Path $rhSrc 'item.json'
    $rhXml = Join-Path $rhNested 'doc.xml'
    $rhBin = Join-Path $rhNested 'opaque.bin'
    Write-Fixture $rhJson '{"ticket":"FILEDO-0242","ok":true}'
    Write-Fixture $rhXml '<root><v>1</v></root>'
    Write-ScratchBytes $rhBin ([byte[]]@(0, 1, 2, 3, 4))
    $rhJsonHash = Get-FileSha256 $rhJson
    $rhJsonSize = (Get-Item -LiteralPath $rhJson).Length
    $rhBinHash = Get-FileSha256 $rhBin
    [void](Op 'rehash: single file' @('rehash', $rhJson) -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'processedFiles') -ne 1) { "processedFiles = $(N $r 'processedFiles'), want 1" }
        if ((Get-FileSha256 $rhJson) -eq $rhJsonHash) { 'SHA-256 unchanged' }
        if (((Get-Item -LiteralPath $rhJson).Length - $rhJsonSize) -ne 1) { 'JSON size delta != +1' }
    })
    $rhJsonHash = Get-FileSha256 $rhJson
    $rhXmlHash = Get-FileSha256 $rhXml
    [void](Op 'rehash: nested tree again, skips unknown' @('rehash', $rhSrc) -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'processedFiles') -ne 2) { "processedFiles = $(N $r 'processedFiles'), want 2" }
        if ((N $r 'skippedUnsupported') -ne 1) { "skippedUnsupported = $(N $r 'skippedUnsupported'), want 1" }
        if ((Get-FileSha256 $rhJson) -eq $rhJsonHash) { 'json SHA-256 unchanged on the second run' }
        if ((Get-FileSha256 $rhXml) -eq $rhXmlHash) { 'nested xml SHA-256 unchanged' }
        if ((Get-FileSha256 $rhBin) -ne $rhBinHash) { 'unsupported binary was modified' }
        if (@(Get-ChildItem -LiteralPath $rhSrc -Recurse -File -Force).Count -ne 3) { 'the run left extra files' }
    })
    Remove-Scratch $rhSrc

    # -- list, sizes, hash (FILEDO-0298): read-only file listing, folder sizes and checksums
    $insSrc = Join-Path $Work 'inspect-src'
    New-Folder (Join-Path $insSrc 'big'), (Join-Path $insSrc 'small')
    Write-ScratchBytes (Join-Path $insSrc 'big\payload.bin') (New-Object byte[] 4096)
    Write-Fixture (Join-Path $insSrc 'small\note.txt') 'hello checksum'
    $noteSha = (Get-FileSha256 (Join-Path $insSrc 'small\note.txt')).ToLowerInvariant()
    $sumFile = Join-Path $Work 'inspect-sums.sha256'
    [void](Op 'list: filtered by name and size' @('list', $insSrc, '--name', '*.bin', '--min-size', '1KB') -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'matchedFiles') -ne 1) { "matchedFiles = $(N $r 'matchedFiles'), want 1" }
        if ((N $r 'matchedBytes') -ne 4096) { "matchedBytes = $(N $r 'matchedBytes'), want 4096" }
    })
    [void](Op 'sizes: subfolders largest first' @('sizes', $insSrc) -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'totalFiles') -ne 2) { "totalFiles = $(N $r 'totalFiles'), want 2" }
        if ((N $r 'subfolderCount') -ne 2) { "subfolderCount = $(N $r 'subfolderCount'), want 2" }
    })
    [void](Op 'hash: expect match' @('hash', (Join-Path $insSrc 'small\note.txt'), '--expect', $noteSha) -Verdict @('Passed') -Verify {
        param($r)
        if ((N $r 'matchedFiles') -ne 1) { "matchedFiles = $(N $r 'matchedFiles'), want 1" }
    })
    [void](Op 'hash: write list' @('hash', $insSrc, '--write', $sumFile) -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $sumFile -PathType Leaf)) { 'checksum list not written' }
        if ((N $r 'hashedFiles') -ne 2) { "hashedFiles = $(N $r 'hashedFiles'), want 2" }
    })
    [void](Op 'hash: check list passes' @('hash', $insSrc, '--check', $sumFile) -Verdict @('Passed') -Verify {
        param($r)
        if ((N $r 'matchedFiles') -ne 2) { "matchedFiles = $(N $r 'matchedFiles'), want 2" }
    })
    Remove-Scratch $insSrc
    Remove-Fixture $sumFile

    # -- local Windows queries and Git history
    [void](Op 'query: discover the topics' @('commands', '--json') -Bare -Verify {
        param($r)
        # The shipped manifest itself - not the answer envelope of a query.
        $manifest = try { ConvertFrom-Json -InputObject $r.Text -AsHashtable -ErrorAction Stop } catch { $null }
        if ($manifest -isnot [System.Collections.IDictionary] -or -not $manifest['families']) { 'shipped manifest is missing command families'; return }
        $family = @($manifest.families | Where-Object name -eq 'query')
        $topics = @('system', 'cpu', 'firmware', 'processes', 'memory', 'ports', 'adapters', 'dns', 'drives', 'devices', 'git', 'vm', 'past', 'path', 'env', 'certificates', 'apps', 'registry', 'services', 'tasks', 'events' | ForEach-Object { "query $_" })
        if ($family.Count -ne 1 -or $family[0].operations.Count -ne $topics.Count -or
            @($topics | Where-Object { $_ -notin $family[0].operations.name }).Count) { 'shipped manifest is missing query topics' }
    })
    foreach ($sample in 1..3) {
        [void](Query-Op 'Windows and physical memory' 'system' -Budget 1 -VerifyQueryData {
            param($data)
            if ($data.osVersion -ne [Environment]::OSVersion.Version.ToString(3) -or $data.uptimeSeconds -lt 1 -or $data.logicalProcessors -lt 1) {
                'Windows version, uptime or processor count does not describe the host'
            }
            if ($data.architecture -notin @('x86', 'x64', 'arm', 'arm64') -or
                $data.totalPhysicalBytes -le 0 -or $data.availablePhysicalBytes -gt $data.totalPhysicalBytes) { 'invalid host architecture or memory byte counts' }
            if ([string]::IsNullOrWhiteSpace($data.processorName) -or $data.physicalCores -lt 1 -or $data.physicalCores -gt $data.logicalProcessors) {
                'processor identity is missing or out of range'
            }
            if ($null -ne $data.baseClockMHz -and $data.baseClockMHz -lt 1) { 'baseClockMHz is invalid' }
        })
        [void](Query-Op 'sampled processor use' 'cpu' -Budget 2 -VerifyQueryData {
            param($data)
            if ($data.percent -lt 0 -or $data.percent -gt 100 -or $data.sampleMs -lt 1000) { 'CPU sample or utilization is out of range' }
            if ([string]::IsNullOrWhiteSpace($data.processorName) -or $data.physicalCores -lt 1) {
                'CPU processor identity is missing or out of range'
            }
            if ($null -ne $data.baseClockMHz -and $data.baseClockMHz -lt 1) { 'CPU baseClockMHz is invalid' }
        })
        [void](Query-Op 'motherboard, BIOS and microcode' 'firmware' -Budget 1 -VerifyQueryData {
            param($data)
            if ([string]::IsNullOrWhiteSpace($data.biosVersion)) { 'the BIOS version is missing' }
            if ($data.microcodeRevision -and $data.microcodeRevision -cnotmatch '^0x[0-9A-F]+$') { 'the microcode revision is not hexadecimal' }
        })
        [void](Query-Op 'current process appears' 'processes' -Budget 1 -VerifyQueryData {
            param($data, $run)
            if ($data.processes.pid -notcontains $run.ProcessId) { 'the running FileDO process was absent' }
        })
        [void](Query-Op 'system drive capacity' 'drives' -Code @(0, 2, 11, 12, 13, 14, 15) -Verdict @('Done', 'Not proven') -VerifyQueryData {
            param($data, $run)
            $drive = @($data.drives | Where-Object root -eq ($env:SystemDrive + '\'))
            if ($drive.Count -ne 1 -or $drive[0].status -ne 'ready') { 'system drive missing or unreadable'; return }
            $reference = [IO.DriveInfo]::new($drive[0].root)
            if ($drive[0].totalBytes -ne $reference.TotalSize -or $drive[0].availableBytes -gt $drive[0].totalBytes) {
                'system drive total differs from Windows or free bytes are invalid'
            }
            if ([bool]$data.incomplete -ne ($run.Code -ne 0) -or
                ($data.incomplete -and -not @($data.drives | Where-Object status -eq 'unavailable').Count)) {
                'partial drive inventory did not identify an unavailable drive'
            }
        })
        $deviceQuery = Query-Op 'present Windows devices' 'devices' -VerifyQueryData {
            param($data)
            if (-not @($data.devices | Where-Object { $_.name -and $_.class }).Count) { 'no device names or classes returned' }
        }
    }
    $filedoProcessName = [IO.Path]::GetFileName($script:Exe).ToUpperInvariant()
    [void](Query-Op 'name filter' 'processes' -Option @('--name', $filedoProcessName) -VerifyQueryData {
        param($data, $run)
        if ($data.processes.pid -notcontains $run.ProcessId -or @($data.processes | Where-Object name -ne $filedoProcessName).Count) {
            'case-insensitive process name filter included an incorrect process or omitted FileDO'
        }
    })
    [void](Query-Op 'host snapshot with heaviest process trees' 'memory' -Option @('--group', 'tree', '--limit', '5') -VerifyQueryData {
        param($data)
        if (-not $data.memory.totalPhysicalBytes -or -not $data.memory.commitLimitBytes -or $null -eq $data.memory.loadPercent -or -not $data.memory.pageFileTotals) {
            'host memory figures are missing'
        }
        if (-not $data.top.tree -or @($data.top.entries).Count -lt 1) { 'no process trees were ranked' }
    })
    [void](Query-Op 'details counters of the running process' 'processes' -Option @('--name', $filedoProcessName, '--details') -VerifyQueryData {
        param($data, $run)
        $own = @($data.processes | Where-Object pid -eq $run.ProcessId)
        if ($own.Count -ne 1 -or -not $own[0].privateBytes -or -not $own[0].peakWorkingSetBytes -or -not $own[0].peakPrivateBytes -or
            -not $own[0].handleCount -or -not $own[0].threadCount) { '--details omitted a memory or handle figure' }
    })
    [void](Query-Op 'missing name yields an empty list' 'processes' -Option @('--name', 'filedo-fixture-absent-process.exe') -VerifyQueryData {
        param($data)
        if (@($data.processes).Count -ne 0) { 'missing process name did not return an empty list' }
    })
    [void](Query-Op 'cmdline filter finds running command' 'processes' -Option @('--cmdline', 'processes') -VerifyQueryData {
        param($data, $run)
        if ($data.processes.pid -notcontains $run.ProcessId) { 'cmdline filter omitted the running FileDO process' }
    })
    [void](Query-Op 'tree mode returns current process root' 'processes' -Option @('--name', $filedoProcessName, '--tree') -VerifyQueryData {
        param($data, $run)
        if (-not $data['tree'] -or @($data['tree']).Count -lt 1) { 'tree mode returned no tree roots' }
    })
    [void](Query-Op 'top memory grouped' 'processes' -Option @('--top', 'memory', '--limit', '5') -VerifyQueryData {
        param($data)
        if (-not $data.top -or $data.top.metric -ne 'memory' -or -not $data.top.grouped -or @($data.top.entries).Count -lt 1) {
            'top memory did not return grouped entries'
        }
    })
    [void](Query-Op 'top cpu sampled' 'processes' -Option @('--top', 'cpu', '--sample', '200ms', '--limit', '5') -VerifyQueryData {
        param($data)
        if (-not $data.top -or $data.top.metric -ne 'cpu' -or $data.top.sampleMs -lt 150 -or @($data.top.entries).Count -lt 1) {
            'top cpu did not return sampled entries'
        }
    })
    $deviceAnswer = Read-QueryAnswer $deviceQuery
    if ($deviceAnswer -and $deviceAnswer['data'] -and $deviceAnswer['data'].devices.Count) {
        $class = $deviceAnswer['data'].devices[0].class.ToUpperInvariant()
        [void](Query-Op 'class filter' 'devices' -Option @('--class', $class) -VerifyQueryData {
            param($data)
            if (-not $data.devices.Count -or @($data.devices | Where-Object class -ne $class).Count) { 'device class filter returned the wrong set' }
        })
    }
    [void](Query-Op 'invalid arguments' 'cpu' -Option @('invalid') -Code @(10) -Verdict @('Not proven'))

    # -- Windows state queries (FILEDO-0959): the answer is compared with what Windows itself says
    [void](Query-Op 'identifiers tell devices apart' 'devices' -Option @('--match', '\') -VerifyQueryData {
        param($data)
        $ids = @($data.devices.instanceId)
        if (-not $ids.Count -or @($ids | Sort-Object -Unique).Count -ne $ids.Count) { 'devices share or lack an instance identifier' }
    })
    [void](Query-Op 'program on the search path' 'path' -Option @('cmd') -VerifyQueryData {
        param($data)
        $first = (Get-Command cmd -CommandType Application -All)[0].Source
        if (-not @($data.matches).Count -or $data.matches[0].path -ne $first -or -not $data.matches[0].wins) { 'the winning cmd differs from Windows' }
    })
    $env:FILEDO_FIXTURE_TOKEN = 'synthetic-value'
    try {
        [void](Query-Op 'a token is masked' 'env' -Option @('FILEDO_FIXTURE_TOKEN') -VerifyQueryData {
            param($data, $r)
            if ($data.variables.Count -ne 1 -or -not $data.variables[0].masked -or $r.Text -match 'synthetic-value') { 'the token was not masked' }
        })
    } finally { Remove-Item Env:FILEDO_FIXTURE_TOKEN }
    [void](Query-Op 'trusted roots' 'certificates' -Option @('--store', 'Root', '--scope', 'machine') -VerifyQueryData {
        param($data)
        $expected = @(Get-ChildItem Cert:\LocalMachine\Root).Thumbprint | Sort-Object
        $got = @($data.certificates.thumbprint) | Sort-Object
        if (-not $got.Count -or (Compare-Object $expected $got)) { 'the listed store differs from what Windows says' }
    })
    [void](Query-Op 'installed apps' 'apps' -VerifyQueryData {
        param($data)
        if ($data.incomplete -or -not @($data.apps | Where-Object { $_.name -and $_.source }).Count) { 'no installed app was listed' }
    })
    [void](Query-Op 'one value' 'registry' -Option @('HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion', '--value', 'CurrentBuild') -VerifyQueryData {
        param($data)
        if ($data.values[0].type -ne 'REG_SZ' -or $data.values[0].value -ne "$([Environment]::OSVersion.Version.Build)") { 'the Windows build in the registry differs' }
    })
    [void](Query-Op 'absent key' 'registry' -Option @('HKCU\Software\filedo-fixture-absent-key') -Code @(11) -Verdict @('Not proven') -VerifyQueryData {
        param($data)
        if ($data.status -ne 'not-found') { 'an absent key was not called not-found' }
    })
    [void](Query-Op 'service list' 'services' -VerifyQueryData {
        param($data)
        $log = @($data.services | Where-Object name -eq 'EventLog')
        if ($log.Count -ne 1 -or $log[0].state -ne 'running' -or $log[0].executable -notlike '*svchost.exe') { 'the EventLog service is missing or wrong' }
    })
    [void](Query-Op 'scheduled tasks' 'tasks' -VerifyQueryData {
        param($data)
        if (-not @($data.tasks | Where-Object path -like '\Microsoft\Windows\*').Count) { 'no Windows task was listed' }
    })
    [void](Op 'task show: a Windows task' @('--json', 'task', 'show', '\Microsoft\Windows\Defrag\ScheduledDefrag') -Budget 5 -NoSig -Verify {
        param($r)
        $answer = Read-QueryAnswer $r
        if ($answer -isnot [System.Collections.IDictionary] -or -not ([string]$answer['data']['xml']).StartsWith('<Task')) { 'the task XML was not returned' }
    })
    [void](Op 'task show: absent task' @('--json', 'task', 'show', 'filedo-fixture-absent-task') -Budget 5 -Code @(11) -Verdict @('Not proven') -NoSig)
    # Preview only: a real registration adds a task to the computer.
    [void](Op 'task register: preview' @('--json', 'task', 'register', 'filedo-fixture-task', '--daily', '03:30', '--dry-run', '--', 'cmd.exe') -Budget 5 -NoSig -Verify {
        param($r)
        $answer = Read-QueryAnswer $r
        if ($answer -isnot [System.Collections.IDictionary] -or -not ([string]$answer['data']['xml']).Contains('<RunLevel>LeastPrivilege</RunLevel>')) { 'the preview XML was not returned' }
    })
    [void](Query-Op 'bounded and newest first' 'events' -Option @('--log', 'system', '--last', '90d', '--limit', '5') -VerifyQueryData {
        param($data)
        $newest = (Get-WinEvent -LogName System -MaxEvents 1).RecordId
        if ($data.events.Count -gt 5 -or $data.events.Count -lt 1 -or $data.events[0].recordId -gt $newest) { 'the event list is empty, too long or wrong' }
    })

    $git = (Get-Command git.exe -CommandType Application -ErrorAction Stop).Source
    $historyDir = Join-Path $Work 'query-history'
    New-Folder $historyDir
    $gitFixture = @('-C', $historyDir, '--git-dir', (Join-Path $historyDir '.git'), '--work-tree', $historyDir,
                    '-c', 'core.hooksPath=NUL', '-c', 'core.attributesFile=NUL', '-c', 'commit.gpgsign=false',
                    '-c', 'user.name=FileDO Fixture', '-c', 'user.email=fixture@example.invalid')
    & $git @gitFixture -c init.templateDir= init -q
    if ($LASTEXITCODE -ne 0) { throw 'could not initialize the scratch Git worktree' }
    $before = Join-Path $historyDir 'before.txt'
    $after = Join-Path $historyDir '-after [literal].txt'
    Write-Fixture $before 'synthetic query history'
    [void](Query-Op 'empty checkout' 'git' -Option @('--', $before) -VerifyQueryData {
        param($data)
        if ($data.gitStatus -ne 'no-history' -or @($data.commits).Count) { 'empty Git checkout reported commits or failed' }
    })
    & $git @gitFixture add -- 'before.txt'
    if ($LASTEXITCODE -ne 0) { throw 'could not stage the Git fixture' }
    & $git @gitFixture commit -qm 'Original fixture'
    if ($LASTEXITCODE -ne 0) { throw 'could not commit the first Git fixture' }
    & $git @gitFixture mv -- 'before.txt' '-after [literal].txt'
    if ($LASTEXITCODE -ne 0) { throw 'could not rename the Git fixture' }
    & $git @gitFixture commit -qm 'Renamed fixture'
    if ($LASTEXITCODE -ne 0) { throw 'could not commit the renamed Git fixture' }
    $historyHashes = @(& $git @gitFixture log HEAD --format=%H -2)
    if ($LASTEXITCODE -ne 0 -or $historyHashes.Count -ne 2) { throw 'could not read the two Git fixture hashes' }
    $gitTimings = foreach ($sample in 1..3) {
        (Query-Op 'history follows a literal renamed path' 'git' -Option @('--limit', '2', '--', $after) -VerifyQueryData {
            param($data)
            if ($data.gitStatus -ne 'history' -or ($data.commits.hash -join ' ') -ne ($historyHashes -join ' ')) {
                'Git answers did not follow the rename or changed commit order'
            }
        }).Ms
    }
    [void](Query-Op 'limit to one commit' 'git' -Option @('--limit', '1', '--', $after) -VerifyQueryData {
        param($data)
        if ($data.commits.Count -ne 1 -or $data.commits[0].hash -ne $historyHashes[0]) { 'Git did not limit history to the newest commit' }
    })
    [void](Query-Op 'outside a worktree' 'git' -Option @('--', (Join-Path $Work 'outside.txt')) -Code @(11) -Verdict @('Not proven') -VerifyQueryData {
        param($data)
        if ($data.gitStatus -ne 'not-worktree') { 'Git refused the file without identifying a missing worktree' }
    })
    $savedQueryPath = $env:Path
    try {
        $env:Path = $historyDir
        [void](Query-Op 'Git unavailable' 'git' -Option @('--', $after) -Code @(11) -Verdict @('Not proven') -VerifyQueryData {
            param($data)
            if ($data.gitStatus -ne 'missing-git') { 'FileDO did not report that Git was unavailable' }
        })
    } finally { $env:Path = $savedQueryPath }
    # Hyper-V guests (FILEDO-0362). A host may have no Hyper-V and a caller may lack the right to manage it: both
    # are answers (11, 12), not failures. vm start|stop never reach a real guest here - the name cannot exist, and
    # the owner's switch refuses first (12, switch-off) while it is off.
    [void](Query-Op 'Hyper-V guests' 'vm' -Budget 15 -Code @(0, 11, 12) -Verdict @('Done', 'Not proven') -VerifyQueryData {
        param($data, $r)
        if ($r.Code -eq 0 -and $data.guests -isnot [System.Collections.IList]) { 'query vm did not return a guests list' }
    })
    [void](Query-Op 'absent guest name' 'vm' -Budget 15 -Option @('--name', 'filedo-fixture-absent-guest') -Code @(11, 12) -Verdict @('Not proven'))
    [void](Op 'vm stop: absent guest or switch off' @('--json', 'vm', 'stop', 'filedo-fixture-absent-guest') -Budget 15 -Code @(11, 12) -Verdict @('Not proven') -NoSig -Verify {
        param($r)
        $answer = Read-QueryAnswer $r
        if ($answer -isnot [System.Collections.IDictionary]) { 'vm stop did not return one JSON object'; return }
        if ($answer['command'] -cne 'vm stop' -or $answer['exitCode'] -ne $r.Code) { 'vm stop JSON command or exit code disagrees with the run' }
        if ($r.Code -eq 12 -and $answer['reason'] -cnotin @('switch-off', 'permission')) { 'vm stop exit 12 carries an unexpected reason' }
    })
    [void](Op 'power status: read only' @('--json', 'power', 'status') -Budget 15 -Code @(0) -Verdict @('Done') -NoSig -Verify {
        param($r)
        $answer = Read-QueryAnswer $r
        if ($answer -isnot [System.Collections.IDictionary]) { 'power status did not return one JSON object'; return }
        if ($answer['data']['wakeTimers'] -cnotin @('allowed', 'blocked', 'unknown')) { 'power status does not say whether wake timers work' }
    })
    foreach ($topic in 'system', 'cpu', 'processes', 'drives', 'devices') {
        $samples = @($script:Rows | Where-Object Name -like "query ${topic}: *" | Select-Object -First 3 -ExpandProperty Ms | Sort-Object)
        Write-Host ('  query {0}: median {1} ms, maximum {2} ms' -f $topic, $samples[1], $samples[-1])
    }
    $gitSorted = @($gitTimings | Sort-Object)
    Write-Host ('  query git: median {0} ms, maximum {1} ms' -f $gitSorted[1], $gitSorted[-1])
    Remove-Scratch $historyDir

    # -- mkdir: create nested folders, idempotent repeat, refuse file, undo empty (FILEDO-0363)
    $mkRoot = Join-Path $Work 'mkdir-ops'
    $mkNested = Join-Path $mkRoot 'a\b\c'
    $mkFirst = Op 'mkdir: creates nested folders' @('mkdir', $mkNested, '--json') -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $mkNested -PathType Container)) { 'nested folder was not created' }
        if ((N $r 'createdFolders') -ne 4) { "createdFolders = $(N $r 'createdFolders'), want 4" }
    }
    [void](Op 'mkdir: existing folder says already there' @('mkdir', $mkNested, '--json') -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'createdFolders') -ne 0 -or (N $r 'existingFolders') -ne 1) { "expected 0 created / 1 existing" }
    })
    $mkFile = Join-Path $mkNested 'file.txt'
    Write-Fixture $mkFile 'block'
    [void](Op 'mkdir: refuses existing file' @('mkdir', $mkFile, '--json') -Code @(10) -Verdict @('Not proven'))
    Remove-Fixture $mkFile
    $mkRunId = N $mkFirst 'runId'
    if ($mkRunId) {
        [void](Op 'mkdir: undo removes empty created folders' @('undo', [string]$mkRunId) -Verdict @('Done') -Verify {
            param($r)
            if (Test-Path -LiteralPath $mkRoot) { 'empty created folders were not removed by undo' }
        })
    }
    Remove-Scratch $mkRoot

    # -- split and combine: the parts put together again are the file, byte for byte
    $spDir = Join-Path $Work 'split-ops'
    New-ScratchFolder $spDir
    $spFile = Join-Path $spDir 'big.bin'
    New-BigFile $spFile 3 411
    [void](Op 'split: 3 MiB into 1 MB parts' @('split', $spFile, $spDir, '--size', '1MB', '--json') -Bytes (3 * $MiB) -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath "$spFile.001") -or -not (Test-Path -LiteralPath "$spFile.parts.sha256")) { 'the first part or the checksum list is missing' }
        if ((Get-Item -LiteralPath $spFile).Length -ne 3 * $MiB) { 'the original changed' }
    })
    $spBack = Join-Path $spDir 'back.bin'
    [void](Op 'combine: the parts make the file again' @('combine', "$spFile.001", $spBack, '--json') -Bytes (3 * $MiB) -Verify {
        param($r) if (-not (Test-Path -LiteralPath $spBack) -or (Get-FileSha256 $spBack) -ne (Get-FileSha256 $spFile)) { 'the combined file differs from the original' }
    })
    $spPart = [IO.File]::ReadAllBytes("$spFile.002"); $spPart[7] = $spPart[7] -bxor 1
    Write-ScratchBytes "$spFile.002" $spPart
    $spBad = Join-Path $spDir 'bad.bin'
    [void](Op 'combine: a damaged part is refused' @('combine', "$spFile.001", $spBad, '--json') -Code @(1) -Verdict @('Failed') -Verify {
        param($r)
        if (Test-Path -LiteralPath $spBad) { 'a file was made from a damaged part' }
        if ($r.Text -notmatch 'big\.bin\.002') { 'the damaged part is not named' }
    })
    Remove-Scratch $spDir

    # -- prune: the preview removes nothing, --apply keeps the two newest, undo brings the rest back
    $prDir = Join-Path $Work 'prune-ops'
    New-ScratchFolder $prDir
    foreach ($day in 1..4) {
        $prFile = Join-Path $prDir "log-$day.txt"
        Write-ScratchText $prFile "day $day"
        Set-ScratchTime $prFile ([datetime]::new(2026, 1, $day, 10, 0, 0))
    }
    [void](Op 'prune: the preview removes nothing' @('prune', $prDir, '--older', '14d', '--keep-newest', '2', '--json') -Verify {
        param($r) if ((Count-Files $prDir) -ne 4) { 'the preview removed a file' }
    })
    $prRun = Op 'prune: apply keeps the two newest' @('prune', $prDir, '--older', '14d', '--keep-newest', '2', '--apply', '--yes', '--json') -Verify {
        param($r)
        if ((Count-Files $prDir) -ne 2 -or -not (Test-Path -LiteralPath "$prDir\log-3.txt") -or -not (Test-Path -LiteralPath "$prDir\log-4.txt")) { 'the two newest files are not what is left' }
    }
    [void](Op 'prune: undo brings the files back' @('undo', [string](N $prRun 'runId')) -Verify {
        param($r) if ((Count-Files $prDir) -ne 4) { 'not every file came back' }
    })
    Remove-Scratch $prDir

    # -- exists, tempdir, assistant --list, vd autorepair status, eject of the Windows drive: they read or refuse
    [void](Op 'exists: one there, one missing' @('exists', $script:EmptyFile, (Join-Path $Work 'no-such-file.txt'), '--json') -Verify {
        param($r) if ((N $r 'existingPaths') -ne 1 -or (N $r 'missingPaths') -ne 1 -or (N $r 'unknownPaths') -ne 0) { 'expected 1 existing, 1 missing, 0 unknown' }
    })
    [void](Op 'tempdir: names the folder' @('tempdir', '--json') -Verify {
        param($r) if ($r.Text -notmatch '"candidates"') { 'the drives a TEMP folder could move to are not listed' }
    })
    [void](Op 'assistant: list only' @('assistant', $Work, '--list', '--json'))
    [void](Op 'vd: autorepair status' @('vd', 'autorepair', 'status', '--json') -Verify {
        param($r) if ($r.Text -notmatch '"repairOnMount"') { 'the mount setting is not shown' }
    })
    [void](Op 'eject: refuses the Windows drive' @('eject', $env:SystemDrive, '--dry-run', '--json') -Code @(12) -Verdict @('Not proven'))

    # -- can, copies and mcp take --no-history in front and write no event stream
    [void](Op 'can: an option copy takes' @('can', 'copy', '--keep-tree', '--json') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch '"supported":true') { 'the option is not reported as supported' }
    })
    [void](Op 'can: a misspelled option' @('can', 'copy', '--keep-treee', '--json') -NoEvents -Code @(1) -Verify {
        param($r) if ($r.Text -notmatch '"nearest":"--keep-tree"') { 'the nearest option is not named' }
    })
    [void](Op 'copies: lists the copies of this machine' @('copies', '--json') -NoEvents -Verify {
        param($r) if ($r.Text -notmatch '"copies":\[') { 'no list of copies' }
    })
    [void](Op 'mcp: ends when its input ends' @('mcp') -NoEvents -Budget 15)

    # -- probe-port and fetch, against a server of this run on the loopback
    $web = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $web.Start()
    $webPort = ([Net.IPEndPoint]$web.LocalEndpoint).Port
    $webJob = Start-ThreadJob -ArgumentList $web -ScriptBlock {
        param($listener)
        $body = [Text.Encoding]::ASCII.GetBytes('operations run')
        while ($true) {
            try { $client = $listener.AcceptTcpClient() } catch { return }
            try {
                $client.ReceiveTimeout = 3000
                $stream = $client.GetStream(); $buffer = [byte[]]::new(8192)
                $got = $stream.Read($buffer, 0, $buffer.Length)
                if ($got -gt 0) {
                    $head = [Text.Encoding]::ASCII.GetBytes("HTTP/1.1 200 OK`r`nContent-Type: text/plain`r`nContent-Length: $($body.Length)`r`nConnection: close`r`n`r`n")
                    $stream.Write($head, 0, $head.Length)
                    if (-not [Text.Encoding]::ASCII.GetString($buffer, 0, 4).StartsWith('HEAD')) { $stream.Write($body, 0, $body.Length) }
                }
            } catch { } finally { $client.Dispose() }
        }
    }
    try {
        [void](Op 'probe-port: an open port' @('probe', "127.0.0.1:$webPort", '--timeout', '3s', '--json') -Verdict @('Passed') -Verify {
            param($r) if ((N $r 'open') -ne 1) { "open = $(N $r 'open'), want 1" }
        })
        [void](Op 'fetch: check a page' @('fetch', 'check', "http://127.0.0.1:$webPort/a.txt", '--timeout', '5s', '--json'))
        $webFile = Join-Path $Work 'fetched.txt'
        [void](Op 'fetch: get a file' @('fetch', 'get', "http://127.0.0.1:$webPort/a.txt", $webFile, '--json') -Verify {
            param($r) if ((Read-ScratchText $webFile) -cne 'operations run') { 'the fetched file is not what the server sent' }
        })
        Remove-Scratch $webFile
    } finally { $web.Stop(); $webJob | Wait-Job -Timeout 5 | Out-Null; Remove-Job $webJob -Force }
    [void](Op 'probe-port: a closed port' @('probe', "127.0.0.1:$webPort", '--timeout', '3s', '--json') -Code @(1) -Verdict @('Failed'))
    [void](Op 'ping: loopback answers' @('ping', '127.0.0.1', '--count', '1', '--timeout', '2s', '--json') -Verdict @('Passed') -Verify {
        param($r) if ((N $r 'received') -ne 1) { "received = $(N $r 'received'), want 1" }
    })

    # -- data: validate, read a value, patch it, refuse a broken file
    $dataFile = Join-Path $Work 'data-ops.json'
    Write-ScratchText $dataFile '{"a":{"b":7}}'
    [void](Op 'data: validate' @('data', 'validate', $dataFile, '--json') -Verdict @('Passed'))
    [void](Op 'data: patch a value' @('data', 'patch', $dataFile, '--set', 'a.b=8', '--json') -Verify {
        param($r) if ((Read-ScratchText $dataFile) -cne '{"a":{"b":8}}') { 'the file is not the same with one value changed' }
    })
    [void](Op 'data: get the value' @('data', 'get', $dataFile, 'a.b', '--json') -Verify {
        param($r) if ($r.Text -notmatch '"value":8\b') { 'the new value was not read' }
    })
    Write-ScratchText $dataFile '{"a":'
    [void](Op 'data: a broken file is a defect' @('data', 'validate', $dataFile, '--json') -Code @(1) -Verdict @('Failed'))
    Remove-Scratch $dataFile

    # -- holders: an idle file is held by nothing, a missing one is refused (FILEDO-1045)
    $holdersFile = Join-Path ([IO.Path]::GetTempPath()) ('filedo-holders-' + [Guid]::NewGuid().ToString('N') + '.txt')
    Write-Fixture $holdersFile "idle`r`n"
    [void](Op 'holders: answers about an idle file' @('holders', $holdersFile, '--json'))
    Remove-Fixture $holdersFile
    [void](Op 'holders: refuses a missing file' @('holders', $holdersFile, '--json') -Code @(11) -Verdict @('Not proven'))

    # -- lock: taken once, refused to a second taker, shown, released; nothing left behind (FILEDO-1249)
    $lockFile = Join-Path $Work ('lock-' + [Guid]::NewGuid().ToString('N') + '.lock')
    [void](Op 'lock: acquire takes a free lock' @('lock', 'acquire', $lockFile, '--owner-pid', [string]$PID, '--reason', 'operations run', '--json'))
    [void](Op 'lock: a second acquire names the holder' @('lock', 'acquire', $lockFile, '--owner-pid', [string]$PID, '--json') -Code @(2) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch "is held by process $PID\b") { 'the holder is not named' }
    })
    [void](Op 'lock: status shows the holder' @('lock', 'status', $lockFile, '--json') -Verify {
        param($r)
        if ($r.Text -notmatch 'operations run') { 'the reason is not shown' }
    })
    [void](Op 'lock: a stop during the wait exits 16' @('lock', 'acquire', $lockFile, '--owner-pid', [string]$PID, '--wait', '20s', '--stop-file', $lockFile, '--json') -Code @(16) -Verdict @('Stopped'))
    [void](Op 'lock: release by the owner' @('lock', 'release', $lockFile, '--json'))
    [void](Op 'lock: release of no lock is noticed' @('lock', 'release', $lockFile, '--json') -Code @(11) -Verdict @('Not proven'))

    # -- watch and tail: a duration ends with 0, a stop with 16, every --jsonl line parses alone (FILEDO-1253)
    $streamDir = Join-Path $Work ('stream-' + [Guid]::NewGuid().ToString('N'))
    New-ScratchFolder $streamDir
    $streamLog = Join-Path $streamDir 'a.log'
    Write-ScratchText $streamLog "ERR one`nskip`n"
    [void](Op 'watch: a duration ends the run' @('watch', $streamDir, '--duration', '1s', '--json'))
    [void](Op 'watch: a stop by the caller exits 16' @('watch', $streamDir, '--stop-file', $streamLog, '--json') -Code @(16) -Verdict @('Stopped'))
    [void](Op 'watch: refuses a missing folder' @('watch', (Join-Path $streamDir 'none'), '--json') -Code @(11) -Verdict @('Not proven'))
    [void](Op 'tail: filtered JSON lines' @('tail', $streamLog, '--from-start', '--contains', 'ERR', '--duration', '1s', '--jsonl') -Verify {
        param($r)
        $lines = @($r.Text -split "`r?`n" | Where-Object { $_ })
        foreach ($line in $lines) { try { [void]($line | ConvertFrom-Json) } catch { "not JSON: $line" } }
        if ($r.Text -notmatch '"text":"ERR one"' -or $r.Text -match '"text":"skip"') { 'the filter is not held' }
    })
    Remove-ScratchItem $streamDir -IgnoreErrors

    # -- process stop: refuses name-only and wrong name, dry-runs and stops a scratch child (FILEDO-1104)
    $scratchProc = Start-Process -FilePath (Join-Path $env:SystemRoot 'System32\ping.exe') -ArgumentList @('-n', '30', '127.0.0.1') -WindowStyle Hidden -PassThru
    try {
        $scratchPid = [string]$scratchProc.Id
        # -- process watch: a held budget passes and writes samples, a tight one fails (FILEDO-1247)
        $watchSamples = Join-Path $Work 'watch-samples.csv'
        $watchArgs = @('process', 'watch', '--pid', $scratchPid, '--interval', '200ms', '--duration', '1s', '--json')
        [void](Op 'process watch: generous budget passes' ($watchArgs + @('--max-private', '1GB', '--samples', $watchSamples)) -Code @(0) -Verdict @('Passed') -Verify {
            param($r)
            $ans = try { $r.Text | ConvertFrom-Json } catch { $null }
            if (-not $ans -or $ans.data.watch.verdict -ne 'held' -or $null -eq $ans.data.watch.summary.privateBytes.peak) { 'no held verdict with a peak' }
            if (-not (Test-Path -LiteralPath $watchSamples) -or @(Get-Content -LiteralPath $watchSamples).Count -ne $ans.data.watch.samples + 1) {
                'the sample file does not hold one row per sample'
            }
        })
        [void](Op 'process watch: tight budget fails' ($watchArgs + @('--max-private', '1KB')) -Code @(1) -Verdict @('Failed') -Verify {
            param($r)
            $ans = try { $r.Text | ConvertFrom-Json } catch { $null }
            if (-not $ans -or $ans.data.watch.verdict -ne 'exceeded' -or $ans.data.watch.budgets[0].metric -ne 'privateBytes') { 'the exceeded metric was not named' }
        })
        [void](Op 'process stop: refuses name-only call' @('process', 'stop', '--name', 'ping.exe', '--json') -Code @(10) -Verdict @('Not proven') -Verify {
            param($r)
            $ans = try { $r.Text | ConvertFrom-Json } catch { $null }
            if (-not $ans -or -not $ans.data.matches -or @($ans.data.matches | Where-Object { [string]$_.pid -eq $scratchPid }).Count -lt 1) {
                'name-only refusal did not list the running scratch process in matches'
            }
            if ($scratchProc.HasExited) { 'name-only refusal stopped the scratch process' }
        })
        [void](Op 'process stop: refuses wrong expected name' @('process', 'stop', '--pid', $scratchPid, '--name', 'wrong-name.exe', '--force', '--json') -Code @(12) -Verdict @('Not proven') -Verify {
            param($r)
            if ($scratchProc.HasExited) { 'wrong expected name stopped the scratch process' }
        })
        [void](Op 'process stop: dry-run plans target without stopping' @('process', 'stop', '--pid', $scratchPid, '--name', 'ping.exe', '--force', '--dry-run', '--json') -Code @(0) -Verdict @('Done') -Verify {
            param($r)
            $ans = try { $r.Text | ConvertFrom-Json } catch { $null }
            if (-not $ans -or -not $ans.data.dryRun -or @($ans.data.planned | Where-Object { [string]$_.pid -eq $scratchPid }).Count -ne 1) {
                'dry-run did not plan the scratch process'
            }
            if ($scratchProc.HasExited) { 'dry-run stopped the scratch process' }
        })
        [void](Op 'process stop: stops verified process with --force' @('process', 'stop', '--pid', $scratchPid, '--name', 'ping.exe', '--force', '--json') -Code @(0) -Verdict @('Done') -Verify {
            param($r)
            $ans = try { $r.Text | ConvertFrom-Json } catch { $null }
            if (-not $ans -or @($ans.data.stopped | Where-Object { [string]$_.pid -eq $scratchPid }).Count -ne 1) {
                'stopped list did not record the scratch process'
            }
            if (-not $scratchProc.WaitForExit(3000)) { 'verified scratch process did not exit' }
        })
    } finally {
        if ($scratchProc -and -not $scratchProc.HasExited) {
            try { $scratchProc.Kill() } catch { }
        }
    }

    # -- attrib and touch: set attributes and dates through sub-folders, undo restores them (FILEDO-0398)
    $metaRoot = Join-Path $Work 'meta-ops'
    $metaFile = Join-Path $metaRoot 'sub\m.txt'
    New-Folder (Split-Path $metaFile)
    Write-Fixture $metaFile 'meta'
    $metaAttr = Op 'attrib: sets read-only through sub-folders' @('attrib', (Join-Path $metaRoot '*.txt'), '+r', '--recurse', '--json') -Verdict @('Done') -Verify {
        param($r)
        if (-not ((Get-Item -LiteralPath $metaFile).Attributes -band [IO.FileAttributes]::ReadOnly)) { 'read-only was not set' }
        if ((N $r 'changedItems') -ne 1) { "changedItems = $(N $r 'changedItems'), want 1" }
    }
    $metaAttrRun = N $metaAttr 'runId'
    if ($metaAttrRun) {
        [void](Op 'attrib: undo clears read-only again' @('undo', [string]$metaAttrRun) -Verdict @('Done') -Verify {
            param($r)
            if ((Get-Item -LiteralPath $metaFile).Attributes -band [IO.FileAttributes]::ReadOnly) { 'read-only was not restored' }
        })
    }
    $metaOld = (Get-Item -LiteralPath $metaFile).LastWriteTime
    $metaTouch = Op 'touch: sets the modified date' @('touch', $metaFile, '--date', '2001-02-03 04:05:06', '--json') -Verdict @('Done') -Verify {
        param($r)
        if ((Get-Item -LiteralPath $metaFile).LastWriteTime -ne [datetime]'2001-02-03 04:05:06') { 'modified date was not set' }
    }
    $metaTouchRun = N $metaTouch 'runId'
    if ($metaTouchRun) {
        [void](Op 'touch: undo restores the old date' @('undo', [string]$metaTouchRun) -Verdict @('Done') -Verify {
            param($r)
            if ((Get-Item -LiteralPath $metaFile).LastWriteTime -ne $metaOld) { 'modified date was not restored' }
        })
    }
    [void](Op 'attrib: refuses a drive root' @('attrib', 'C:\', '+r', '--json') -Code @(12) -Verdict @('Not proven'))
    # unblock: remove the download mark, undo puts it back (FILEDO-1048)
    $markStream = "${metaFile}:Zone.Identifier"
    Write-ScratchBytes $markStream ([Text.Encoding]::UTF8.GetBytes("[ZoneTransfer]`r`nZoneId=3`r`n"))
    $unblock = Op 'unblock: removes the download mark' @('unblock', $metaFile, '--json') -Verdict @('Done') -Verify {
        param($r)
        if (Get-Item -LiteralPath $metaFile -Stream Zone.Identifier -ErrorAction SilentlyContinue) { 'the mark is still there' }
    }
    $unblockRun = N $unblock 'runId'
    if ($unblockRun) {
        [void](Op 'unblock: undo puts the mark back' @('undo', [string]$unblockRun) -Verdict @('Done') -Verify {
            param($r)
            if (-not (Get-Item -LiteralPath $metaFile -Stream Zone.Identifier -ErrorAction SilentlyContinue)) { 'the mark did not come back' }
        })
    }
    Remove-Scratch $metaRoot

    # -- link: a junction to a full folder; undo removes the link only (FILEDO-1049)
    $linkRoot = Join-Path $Work 'link-ops'
    $linkTarget = Join-Path $linkRoot 'target'
    $linkFile = Join-Path $linkTarget 'a.txt'
    $linkNew = Join-Path $linkRoot 'new-link'
    New-Folder $linkTarget
    Write-Fixture $linkFile 'link'
    $linkMade = Op 'link: makes a junction' @('link', $linkNew, $linkTarget, '--json') -Verdict @('Done') -Verify {
        param($r)
        if ((Get-Item -LiteralPath $linkNew).LinkType -ne 'Junction') { 'no junction at the new name' }
    }
    $linkRun = N $linkMade 'runId'
    if ($linkRun) {
        [void](Op 'link: undo removes the link only' @('undo', [string]$linkRun) -Verdict @('Done') -Verify {
            param($r)
            if (Test-Path -LiteralPath $linkNew) { 'the link is still there' }
            if ([IO.File]::ReadAllText($linkFile) -ne 'link') { 'the target changed' }
        })
    }
    [void](Op 'link: refuses an occupied name' @('link', $linkTarget, $linkRoot, '--json') -Code @(10) -Verdict @('Not proven'))
    Remove-Scratch $linkRoot

    # -- undoable replace, move, delete and undo (FILEDO-0299)
    $undoDir = Join-Path $Work 'undo-ops'
    New-Folder $undoDir
    $uSrc = Join-Path $undoDir 'new.txt'
    $uDst = Join-Path $undoDir 'target.txt'
    $uMov = Join-Path $undoDir 'moved.txt'
    Write-Fixture $uSrc 'version-two'
    Write-Fixture $uDst 'version-one'
    [void](Op 'copy replace: sets old aside and puts new in place' @('copy', $uSrc, $uDst, 'replace') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($uDst) -ne 'version-two') { 'target was not replaced' }
        if ((N $r 'replacedFiles') -ne 1) { "replacedFiles = $(N $r 'replacedFiles'), want 1" }
    })
    $replaceRunId = $null
    $lastRuns = Op 'undo list: shows recent run' @('undo', 'list') -Verdict @('Done')
    if ($lastRuns.Text -match 'run\s+(\d+)\s+') { $replaceRunId = $Matches[1] }
    if ($replaceRunId) {
        [void](Op 'undo: restores replaced file' @('undo', $replaceRunId) -Verdict @('Done') -Verify {
            param($r)
            if ([IO.File]::ReadAllText($uDst) -ne 'version-one') { 'replaced file was not restored' }
        })
    }
    [void](Op 'move: moves file to new name' @('move', $uDst, $uMov, '--yes') -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $uMov -PathType Leaf)) { 'moved destination missing' }
        if (Test-Path -LiteralPath $uDst -PathType Leaf) { 'moved source still exists' }
    })
    $moveRunId = $null
    $moveList = Op 'undo list: shows move run' @('undo', 'list') -Verdict @('Done')
    if ($moveList.Text -match 'run\s+(\d+)\s+') { $moveRunId = $Matches[1] }
    if ($moveRunId) {
        [void](Op 'undo: restores moved file' @('undo', $moveRunId) -Verdict @('Done') -Verify {
            param($r)
            if (-not (Test-Path -LiteralPath $uDst -PathType Leaf)) { 'moved source not restored' }
        })
    }
    [void](Op 'delete: moves file to Recycle Bin' @('delete', $uDst, '--yes') -Verdict @('Done') -Verify {
        param($r)
        if (Test-Path -LiteralPath $uDst -PathType Leaf) { 'deleted file still exists' }
    })
    $delRunId = $null
    $delList = Op 'undo list: shows delete run' @('undo', 'list') -Verdict @('Done')
    if ($delList.Text -match 'run\s+(\d+)\s+') { $delRunId = $Matches[1] }
    if ($delRunId) {
        [void](Op 'undo: restores deleted file from Recycle Bin' @('undo', $delRunId) -Verdict @('Done') -Verify {
            param($r)
            if (-not (Test-Path -LiteralPath $uDst -PathType Leaf)) { 'deleted file was not restored' }
        })
    }

    # -- many sources and a list file of items: one run, one undo (FILEDO-0413)
    $lfSrc = Join-Path $undoDir 'list-src'
    $lfDst = Join-Path $undoDir 'list-dst'
    New-Folder (Join-Path $lfSrc 'tree')
    Write-Fixture (Join-Path $lfSrc 'one.txt') 'one'
    Write-Fixture (Join-Path $lfSrc 'tree\two.txt') 'two'
    $lfList = Join-Path $undoDir 'items.txt'
    Write-Fixture $lfList (((Join-Path $lfSrc 'one.txt') + "`r`n" + (Join-Path $lfSrc 'tree') + "`r`n"))
    [void](Op 'copy: many items from a list file into one folder' @('copy', '--items-from', $lfList, $lfDst) -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath (Join-Path $lfDst 'one.txt') -PathType Leaf)) { 'one.txt did not land in the folder' }
        if (-not (Test-Path -LiteralPath (Join-Path $lfDst 'tree\two.txt') -PathType Leaf)) { 'the folder item did not land under its own name' }
        if ((N $r 'itemsCopied') -ne 2) { "itemsCopied = $(N $r 'itemsCopied'), want 2" }
        if ((N $r 'copiedFiles') -ne 2) { "copiedFiles = $(N $r 'copiedFiles'), want 2 (the call's total, FILEDO-0809)" }
        if ((N $r 'copiedBytes') -ne 6) { "copiedBytes = $(N $r 'copiedBytes'), want 6 (3+3, FILEDO-0809)" }
    })
    $lfRunId = $null
    $lfRuns = Op 'undo list: shows the list copy run' @('undo', 'list') -Verdict @('Done')
    if ($lfRuns.Text -match 'run\s+(\d+)\s+') { $lfRunId = $Matches[1] }
    if ($lfRunId) {
        [void](Op 'undo: one run removes every item of the list copy' @('undo', $lfRunId) -Verdict @('Done') -Verify {
            param($r)
            if (Test-Path -LiteralPath (Join-Path $lfDst 'one.txt')) { 'one.txt survived the undo' }
            if (Test-Path -LiteralPath (Join-Path $lfDst 'tree')) { 'the copied folder survived the undo' }
        })
    }
    New-Folder $lfDst
    [void](Op 'move: many items from a list file' @('move', '--items-from', $lfList, 'to', $lfDst, '--yes') -Verdict @('Done') -Verify {
        param($r)
        if (Test-Path -LiteralPath (Join-Path $lfSrc 'one.txt')) { 'one.txt was not moved' }
        if (-not (Test-Path -LiteralPath (Join-Path $lfDst 'tree\two.txt') -PathType Leaf)) { 'the folder item was not moved' }
    })
    $selectionFile = Join-Path $undoDir 'selection.txt'
    $selectedFile = Join-Path $lfDst 'one.txt'
    $selectedTree = Join-Path $lfDst 'tree'
    $selectionManifest = Join-Path $undoDir 'selection.sha256'
    Write-Fixture $selectionFile "$selectedFile`r`n$selectedTree`r`n"
    [void](Op 'hash: write one checksum list for a file selection' @('hash', '--items-from', $selectionFile, '--write', $selectionManifest, '--resume') -Verify {
        param($r)
        if ((N $r 'hashedFiles') -ne 2) { 'both selected files must be hashed' }
        if (@(Get-Content -LiteralPath $selectionManifest).Count -ne 2) { 'the selection needs one two-entry manifest' }
    })
    [void](Op 'hash: check one checksum list against the same selection' @('hash', '--items-from', $selectionFile, '--check', $selectionManifest) -Verify {
        param($r)
        if ((N $r 'matchedFiles') -ne 2) { 'both selected files must match' }
    })
    $selectionSealed = Join-Path $undoDir 'selection-sealed'
    New-Folder $selectionSealed
    [void](Op 'secure: one container per selected target' @('secure', '--items-from', $selectionFile, 'to', $selectionSealed, $pw) -Verify {
        if (-not (Test-Path -LiteralPath (Join-Path $selectionSealed 'one.fd-sec') -PathType Leaf)) { 'file container is missing' }
        if (-not (Test-Path -LiteralPath (Join-Path $selectionSealed 'tree.fd-sec') -PathType Leaf)) { 'folder container is missing' }
    })
    [void](Op 'wipe: a selection requires confirmation' @('wipe', '--items-from', $selectionFile) -Code @(10) -Verdict @('Not proven') -Verify {
        if (-not (Test-Path -LiteralPath $selectedFile -PathType Leaf)) { 'unconfirmed wipe removed the selected file' }
        if (-not (Test-Path -LiteralPath (Join-Path $selectedTree 'two.txt') -PathType Leaf)) { 'unconfirmed wipe emptied the selected folder' }
    })
    Write-Fixture $selectionFile "$selectedFile`r`n$selectedTree`r`n$(Join-Path $undoDir 'missing-wipe-item.txt')`r`n"
    [void](Op 'wipe: selected file and folder with a missing item' @('wipe', '--items-from', $selectionFile, '--force') -Code @(11) -Verdict @('Not proven') -Verify {
        param($r)
        if (Test-Path -LiteralPath $selectedFile) { 'selected file survived' }
        if (-not (Test-Path -LiteralPath $selectedTree -PathType Container)) { 'selected folder itself was removed' }
        if (Test-Path -LiteralPath (Join-Path $selectedTree 'two.txt')) { 'selected folder was not emptied' }
        if ((N $r 'wipedTargets') -ne 2 -or (N $r 'failedTargets') -ne 1) { 'expected two completed targets and one failed target' }
    })
    Remove-Scratch $undoDir

    # -- copy empty folders and exclude patterns (FILEDO-0359)
    $cfSrc = Join-Path $Work 'copy-filter-src'
    $cfDstRep = Join-Path $Work 'copy-filter-dst-replace'
    $cfDstEx = Join-Path $Work 'copy-filter-dst-exclude'
    New-Folder (Join-Path $cfSrc 'empty-sub\nested')
    New-Folder (Join-Path $cfSrc 'build')
    Write-Fixture (Join-Path $cfSrc 'keep.txt') 'kept'
    Write-Fixture (Join-Path $cfSrc 'release.jks') 'key'
    Write-Fixture (Join-Path $cfSrc 'build\out.bin') 'bin'
    [void](Op 'copy replace: keeps empty subfolders by default' @('copy', $cfSrc, $cfDstRep, 'replace') -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath (Join-Path $cfDstRep 'empty-sub\nested') -PathType Container)) { 'empty subfolder was dropped by copy replace' }
    })
    [void](Op 'copy: excludes directories and file globs with rule counts' @('copy', $cfSrc, $cfDstEx, '--exclude-dir', 'build', '--exclude-file', '*.jks') -Verdict @('Done') -Verify {
        param($r)
        if (Test-Path -LiteralPath (Join-Path $cfDstEx 'build')) { 'excluded build directory was copied' }
        if (Test-Path -LiteralPath (Join-Path $cfDstEx 'release.jks')) { 'excluded *.jks file was copied' }
        if (-not (Test-Path -LiteralPath (Join-Path $cfDstEx 'empty-sub\nested') -PathType Container)) { 'empty subfolder was dropped' }
        if ((N $r 'excludedDirs') -ne 1) { "excludedDirs = $(N $r 'excludedDirs'), want 1" }
        if ((N $r 'excludedFiles') -ne 1) { "excludedFiles = $(N $r 'excludedFiles'), want 1" }
        if ((N $r 'excludedEntries') -ne 2) { "excludedEntries = $(N $r 'excludedEntries'), want 2" }
    })
    Remove-Scratch $cfSrc; Remove-Scratch $cfDstRep; Remove-Scratch $cfDstEx

    # -- replace-text and text-info (FILEDO-0300): exact file-based replacement and encoding/EOL inspection
    $txtDir = Join-Path $Work 'text-ops'
    New-Folder $txtDir
    $txtTarget = Join-Path $txtDir 'cyrillic.txt'
    $txtMixed = Join-Path $txtDir 'mixed.txt'
    $txtOld = Join-Path $txtDir 'old.txt'
    $txtNew = Join-Path $txtDir 'new.txt'
    $txtDup = Join-Path $txtDir 'dup.txt'
    $utf8NoBom = [Text.UTF8Encoding]::new($false)
    Write-Fixture $txtTarget "Привет мир`r`nСтарая строка`r`nКонец файла`r`n"
    Write-Fixture $txtMixed "first`r`nsecond`nthird`r`n"
    Write-Fixture $txtOld "Старая строка"
    Write-Fixture $txtNew "Новая строка"
    Write-Fixture $txtDup "Старая строка`r`nСтарая строка`r`n"
    [void](Op 'replace-text: single-line Cyrillic CRLF' @('replace-text', $txtTarget, '--old-file', $txtOld, '--new-file', $txtNew, '--no-undo') -Verdict @('Done') -Verify {
        param($r)
        $got = [IO.File]::ReadAllText($txtTarget, $utf8NoBom)
        if ($got -ne "Привет мир`r`nНовая строка`r`nКонец файла`r`n") { 'unexpected replacement content or line endings' }
        if ((N $r 'filesChanged') -ne 1) { "filesChanged = $(N $r 'filesChanged'), want 1" }
    })
    [void](Op 'replace-text: duplicate match refused' @('replace-text', $txtDup, '--old-file', $txtOld, '--new-file', $txtNew, '--no-undo') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtDup, $utf8NoBom) -ne "Старая строка`r`nСтарая строка`r`n") { 'refused replacement modified target' }
    })
    [void](Op 'replace-text: dry-run writes nothing' @('replace-text', $txtTarget, '--old-file', $txtNew, '--new-file', $txtOld, '--dry-run') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtTarget, $utf8NoBom) -ne "Привет мир`r`nНовая строка`r`nКонец файла`r`n") { 'dry-run modified target' }
    })
    $txtRxTarget = Join-Path $txtDir 'regex_cyr.txt'
    $txtRxPat = Join-Path $txtDir 'rx_pat.txt'
    $txtRxRep = Join-Path $txtDir 'rx_rep.txt'
    $txtRxLine = Join-Path $txtDir 'rx_line.txt'
    Write-Fixture $txtRxTarget "Запись_1=10`r`nЗапись_2=20`r`nХвост`r`n"
    Write-Fixture $txtRxPat '^(Запись_\d+)=(\d+)$'
    Write-Fixture $txtRxRep '[$2] $1'
    Write-Fixture $txtRxLine 'Добавлено'
    [void](Op 'replace-text: regex group Cyrillic CRLF' @('replace-text', $txtRxTarget, '--old-file', $txtRxPat, '--new-file', $txtRxRep, '--regex', '--expect', '2', '--no-undo') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtRxTarget, $utf8NoBom) -ne "[10] Запись_1`r`n[20] Запись_2`r`nХвост`r`n") { 'unexpected regex group result' }
    })
    [void](Op 'replace-text: regex second run reports no match' @('replace-text', $txtRxTarget, '--old-file', $txtRxPat, '--new-file', $txtRxRep, '--regex', '--no-undo') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch 'no match') { 'second run did not say no match' }
    })
    [void](Op 'replace-text: insert-after line and delete-lines' @('replace-text', $txtRxTarget, '--insert-after', '1', '--new-file', $txtRxLine, '--no-undo') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtRxTarget, $utf8NoBom) -ne "[10] Запись_1`r`nДобавлено`r`n[20] Запись_2`r`nХвост`r`n") { 'insert-after 1 failed' }
    })
    [void](Op 'replace-text: delete-lines removes range' @('replace-text', $txtRxTarget, '--delete-lines', '2-2', '--no-undo') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtRxTarget, $utf8NoBom) -ne "[10] Запись_1`r`n[20] Запись_2`r`nХвост`r`n") { 'delete-lines 2-2 failed' }
    })
    [void](Op 'replace-text: append preserves CRLF' @('replace-text', $txtRxTarget, '--append', '--new-file', $txtRxLine, '--no-undo') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($txtRxTarget, $utf8NoBom) -ne "[10] Запись_1`r`n[20] Запись_2`r`nХвост`r`nДобавлено`r`n") { 'append CRLF failed' }
    })
    [void](Op 'text-info: folder lists mixed line endings' @('text-info', $txtDir, '--only-mixed') -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'mixedFiles') -ne 1) { "mixedFiles = $(N $r 'mixedFiles'), want 1" }
        if ($r.Text -notmatch 'mixed\.txt') { 'mixed.txt not listed' }
    })

    # -- read-text (FILEDO-0364): encoding-safe text reading, line slicing, binary and size-limit refusals
    $txt1251 = Join-Path $txtDir 'cyr_1251.txt'
    $txtUtf8Bom = Join-Path $txtDir 'cyr_utf8bom.txt'
    $txtLines = Join-Path $txtDir 'lines25.txt'
    $txtBin = Join-Path $txtDir 'payload.bin'
    [Text.Encoding]::RegisterProvider([Text.CodePagesEncodingProvider]::Instance)
    $cp1251 = [Text.Encoding]::GetEncoding(1251)
    $utf8Bom = [Text.UTF8Encoding]::new($true)
    Write-ScratchBytes $txt1251 $cp1251.GetBytes("Привет, мир!`r`nВторая строка`r`n")
    Write-ScratchBytes $txtUtf8Bom ($utf8Bom.GetPreamble() + $utf8Bom.GetBytes("Привет, мир!`nВторая строка`n"))
    Write-Fixture $txtLines (((1..25 | ForEach-Object { "line-$_" }) -join "`r`n") + "`r`n")
    Write-ScratchBytes $txtBin ([byte[]](0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01))
    [void](Op 'read-text: windows-1251 decodes Cyrillic' @('read-text', $txt1251) -Verdict @('Done') -Verify {
        param($r)
        if ($r.Text -notmatch 'Encoding: windows-1251 \(BOM: false\) -> UTF-8') { 'missing windows-1251 encoding header' }
        if ((N $r 'selectedLines') -ne 2) { "selectedLines = $(N $r 'selectedLines'), want 2" }
    })
    [void](Op 'read-text: utf-8 BOM decodes Cyrillic' @('read-text', $txtUtf8Bom) -Verdict @('Done') -Verify {
        param($r)
        if ($r.Text -notmatch 'Encoding: utf-8 \(BOM: true\) -> UTF-8') { 'missing utf-8 BOM encoding header' }
        if ((N $r 'selectedLines') -ne 2) { "selectedLines = $(N $r 'selectedLines'), want 2" }
    })
    [void](Op 'read-text: lines 10-20 prints eleven lines' @('read-text', $txtLines, '--lines', '10-20') -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'selectedLines') -ne 11) { "selectedLines = $(N $r 'selectedLines'), want 11" }
        if ($r.Text -notmatch 'line-10' -or $r.Text -notmatch 'line-20') { 'expected lines 10..20 in output' }
    })
    [void](Op 'read-text: binary file refused' @('read-text', $txtBin) -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch 'binary') { 'expected binary refusal reason' }
    })
    [void](Op 'read-text: max-bytes cap refused' @('read-text', $txtLines, '--max-bytes', '32') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch 'exceeds limit') { 'expected size limit refusal reason' }
    })
    [void](Op 'read-text: two files and two ranges in one call' @('read-text', $txtLines, '--lines', '2-3,24-25', $txt1251) -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'partsRead') -ne 3) { "partsRead = $(N $r 'partsRead'), want 3" }
        if ($r.Text -notmatch 'line-2' -or $r.Text -notmatch 'line-25') { 'expected both ranges in output' }
    })
    [void](Op 'read-text: missing file leaves the other parts' @('read-text', (Join-Path $txtDir 'absent.txt'), $txtLines) -Code @(11) -Verdict @('Not proven') -Verify {
        param($r)
        if ((N $r 'partsRead') -ne 1 -or (N $r 'partsFailed') -ne 1) { "partsRead/partsFailed = $(N $r 'partsRead')/$(N $r 'partsFailed'), want 1/1" }
        if ($r.Text -notmatch 'line-25') { 'expected the readable file in output' }
    })

    # -- write-text (FILEDO-0668): atomic UTF-8 text writing with safe no-replace default
    $wtFile = Join-Path $txtDir 'written.txt'
    [void](Op 'write-text: creates UTF-8 file from --text' @('write-text', $wtFile, '--text', 'Hello UTF-8', '--json') -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $wtFile -PathType Leaf)) { 'written.txt was not created' }
        elseif ([IO.File]::ReadAllText($wtFile, $utf8NoBom) -cne 'Hello UTF-8') { 'written.txt content mismatch' }
    })
    [void](Op 'write-text: refuses existing file without --replace' @('write-text', $wtFile, '--text', 'overwrite', '--json') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($wtFile, $utf8NoBom) -cne 'Hello UTF-8') { 'existing file was modified without --replace' }
    })
    [void](Op 'write-text: --replace overwrites regular file atomically' @('write-text', $wtFile, '--text', 'Replaced', '--replace', '--json') -Verdict @('Done') -Verify {
        param($r)
        if ([IO.File]::ReadAllText($wtFile, $utf8NoBom) -cne 'Replaced') { 'replaced content mismatch' }
    })
    [void](Op 'write-text: refuses directory target' @('write-text', $txtDir, '--text', 'nope', '--replace', '--json') -Code @(10) -Verdict @('Not proven'))
    Remove-Scratch $txtDir

    # -- wait (FILEDO-0301): read-only file, log-line and process readiness waiting
    $waitDir = Join-Path $Work 'wait-ops'
    New-Folder $waitDir
    $waitLog = Join-Path $waitDir 'run.log'
    Write-Fixture $waitLog "started`r`ndone`r`n"
    [void](Op 'wait: contains from-start matches line' @('wait', $waitLog, '--contains', 'done', '--contains', 'failed', '--from-start', '--timeout', '5s') -Verdict @('Done') -Verify {
        param($r)
        if ($r.Text -notmatch 'matched "done"') { 'expected matched "done" in output' }
    })
    [void](Op 'wait: timeout exits 2 with last state' @('wait', (Join-Path $waitDir 'never.tmp'), '--exists', '--timeout', '300ms') -Code @(2) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch 'Timed out') { 'expected timeout message' }
    })
    [void](Op 'wait: absent device is reported at once' @('wait', '--device', 'filedo-fixture-absent-device', '--absent', '--timeout', '5s') -Verdict @('Done'))

    # -- run (FILEDO-1077): a supervised program, its log, verdict and time limit
    $runLog = Join-Path $waitDir 'supervised.log'
    [void](Op 'run: failing program exits 1 with its error line and log' @('run', '--log', $runLog, '--', 'cmd', '/c', 'echo error: fixture&exit 3') -Code @(1) -Verdict @('Failed') -Verify {
        param($r)
        if ($r.Text -notmatch 'exit code 3') { 'expected the program exit code' }
        if ([IO.File]::ReadAllText($runLog) -notmatch 'error: fixture') { 'expected the line in the log' }
    })
    [void](Op 'run: time limit stops the program' @('run', '--log', $runLog, '--timeout', '500ms', '--', 'ping', '-n', '30', '127.0.0.1') -Code @(1) -Verdict @('Failed') -Verify {
        param($r)
        if ($r.Text -notmatch 'timed-out') { 'expected timed-out' }
    })

    # -- mirror (FILEDO-0331): safe one-way folder mirror with empty-source guard and undoable prune
    $mirBase = Join-Path $Work 'mirror-ops'
    $mirSrc = Join-Path $mirBase 'src'
    $mirDst = Join-Path $mirBase 'dst'
    $mirEmpty = Join-Path $mirBase 'empty'
    New-Folder $mirSrc, $mirDst, $mirEmpty, (Join-Path $mirDst 'stale')
    $mirOld = [datetime]'2026-12-01T10:00:00Z'
    $mirNew = [datetime]'2026-12-14T10:00:00Z'
    Write-Fixture (Join-Path $mirSrc 'added.txt') 'brand-new'
    Write-Fixture (Join-Path $mirSrc 'shared.txt') 'new-v2'
    Write-Fixture (Join-Path $mirSrc 'same.txt') 'same-v1'
    Write-Fixture (Join-Path $mirDst 'shared.txt') 'old-v1'
    Write-Fixture (Join-Path $mirDst 'same.txt') 'same-v1'
    Write-Fixture (Join-Path $mirDst 'stale\extra.txt') 'stale-item'
    Set-FixtureTime (Join-Path $mirSrc 'added.txt') $mirNew.ToLocalTime()
    Set-FixtureTime (Join-Path $mirSrc 'shared.txt') $mirNew.ToLocalTime()
    Set-FixtureTime (Join-Path $mirSrc 'same.txt') $mirOld.ToLocalTime()
    Set-FixtureTime (Join-Path $mirDst 'shared.txt') $mirOld.ToLocalTime()
    Set-FixtureTime (Join-Path $mirDst 'same.txt') $mirOld.ToLocalTime()
    Set-FixtureTime (Join-Path $mirDst 'stale\extra.txt') $mirOld.ToLocalTime()
    $mirRes = Op 'mirror: copy, update, verify and prune with undo' @('mirror', $mirSrc, $mirDst, '--verify', '--yes') -Verdict @('Done') -Verify {
        param($r)
        if ((N $r 'copiedFiles') -ne 1) { "copiedFiles = $(N $r 'copiedFiles'), want 1" }
        if ((N $r 'updatedFiles') -ne 1) { "updatedFiles = $(N $r 'updatedFiles'), want 1" }
        if ((N $r 'unchangedFiles') -ne 1) { "unchangedFiles = $(N $r 'unchangedFiles'), want 1" }
        if ((N $r 'prunedFiles') -ne 1) { "prunedFiles = $(N $r 'prunedFiles'), want 1" }
        if ((N $r 'verifiedFiles') -ne 2) { "verifiedFiles = $(N $r 'verifiedFiles'), want 2" }
        if (Test-Path -LiteralPath (Join-Path $mirDst 'stale\extra.txt')) { 'stale file was not pruned' }
    }
    if ($mirRes.Text -match 'undo run (\d+)') {
        $mirRunId = $Matches[1]
        [void](Op 'mirror: undo restores overwritten and pruned files' @('undo', $mirRunId) -Verdict @('Done') -Verify {
            param($r)
            if ([IO.File]::ReadAllText((Join-Path $mirDst 'shared.txt'), $utf8NoBom) -ne 'old-v1') { 'overwritten file was not restored' }
            if (-not (Test-Path -LiteralPath (Join-Path $mirDst 'stale\extra.txt') -PathType Leaf)) { 'pruned stale file was not restored' }
            if (Test-Path -LiteralPath (Join-Path $mirDst 'added.txt')) { 'newly copied file was not removed on undo' }
        })
    }
    [void](Op 'mirror: empty source refused without override' @('mirror', $mirEmpty, $mirDst, '--yes') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath (Join-Path $mirDst 'stale\extra.txt') -PathType Leaf)) { 'empty-source refusal deleted destination file' }
    })
    [void](Op 'mirror: dry-run writes nothing' @('mirror', $mirSrc, $mirDst, '--dry-run') -Verdict @('Done') -Verify {
        param($r)
        if (Test-Path -LiteralPath (Join-Path $mirDst 'added.txt')) { 'dry-run created added.txt' }
    })
    Remove-Scratch $mirBase

    # -- run modes: --turbo (--fastest), --background (--bg), --verified (--verify-write)
    $dstTurbo = Join-Path $Work 'dst-mode-turbo'
    [void](Op 'copy: --turbo' @('copy', $src, $dstTurbo, '--turbo') -Bytes $nBytes -Verify {
        param($r)
        Test-CopyNumbers $r $nFiles $nBytes
        Compare-Manifest $want (Get-Manifest $dstTurbo)
    })
    Remove-Scratch $dstTurbo

    $dstBg = Join-Path $Work 'dst-mode-bg'
    [void](Op 'copy: --background' @('copy', $src, $dstBg, '--background') -Bytes $nBytes -Verify {
        param($r)
        Test-CopyNumbers $r $nFiles $nBytes
        Compare-Manifest $want (Get-Manifest $dstBg)
    })
    Remove-Scratch $dstBg

    $dstVer = Join-Path $Work 'dst-mode-verified'
    [void](Op 'copy: --verified' @('copy', $src, $dstVer, '--verified') -Bytes $nBytes -Verify {
        param($r)
        Test-CopyNumbers $r $nFiles $nBytes
        if ((N $r 'verifiedFiles') -ne $nFiles) { "verifiedFiles = $(N $r 'verifiedFiles'), want $nFiles" }
        if ((N $r 'verifyFailedFiles') -ne 0) { "verifyFailedFiles = $(N $r 'verifyFailedFiles'), want 0" }
        Compare-Manifest $want (Get-Manifest $dstVer)
    })
    Remove-Scratch $dstVer

    $dstTV = Join-Path $Work 'dst-mode-turbo-verified'
    [void](Op 'copy: --turbo --verified' @('copy', $src, $dstTV, '--turbo', '--verified') -Bytes $nBytes -Verify {
        param($r)
        Test-CopyNumbers $r $nFiles $nBytes
        if ((N $r 'verifiedFiles') -ne $nFiles) { "verifiedFiles = $(N $r 'verifiedFiles'), want $nFiles" }
        Compare-Manifest $want (Get-Manifest $dstTV)
    })
    Remove-Scratch $dstTV

    $hashList = Join-Path $Work 'src-hashes.sha256'
    [void](Op 'hash: --write --verified and --verify' @('hash', $src, '--write', $hashList, '--verified') -Verdict @('Done') -Verify {
        param($r)
        if (-not (Test-Path -LiteralPath $hashList -PathType Leaf)) { 'checksum list file not created' }
    })
    [void](Op 'hash: --verify does not collide with --verified' @('hash', $src, '--verify', $hashList) -Verdict @('Passed') -Verify {
        param($r)
        if ((N $r 'differedFiles') -ne 0) { "differedFiles = $(N $r 'differedFiles'), want 0" }
    })
    Remove-Scratch $hashList

    $dstConflict = Join-Path $Work 'dst-mode-conflict'
    [void](Op 'run-mode: --turbo --background refused' @('copy', $src, $dstConflict, '--turbo', '--background') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r)
        if ($r.Text -notmatch 'cannot be combined') { 'the refusal does not say the two modes cannot be combined' }
        if (Test-Path -LiteralPath $dstConflict) { 'something was written for a refused combination' }
    })
    [void](Op 'run-mode: list --verified refused' @('list', $src, '--verified') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r) if ($r.Text -notmatch 'writes no target data to verify') { 'the refusal does not say why --verified does not apply to list' }
    })
    [void](Op 'run-mode: wait --turbo refused' @('wait', $waitLog, '--exists', '--timeout', '5s', '--turbo') -Code @(10) -Verdict @('Not proven') -Verify {
        param($r) if ($r.Text -notmatch 'do not apply to wait') { 'the refusal does not say run modes do not apply to wait' }
    })
    Remove-Scratch $waitDir

    # -- a batch run: the same dispatch with its own tokenizer and stop rule
    $dstBatch = Join-Path $Work 'dst-batch'
    $list = Join-Path $Work 'ops.lst'
    Write-Fixture $list ((@(
        '# the batch path: comments, quotes, several verbs',
        "folder `"$src`" info", "check `"$src`"", "copy `"$src`" `"$dstBatch`"", "compare `"$src`" `"$dstBatch`"") -join "`r`n") + "`r`n")
    [void](Op 'batch: from a list' @('from', $list) -Bytes $nBytes -Verify {
        param($r) Compare-Manifest $want (Get-Manifest $dstBatch)
    })
    Remove-Scratch $dstBatch

    # -- the network target: this machine's own admin share, when this account may reach it
    $drive = Split-Path $Work -Qualifier
    $unc = '\\localhost\' + $drive.Substring(0, 1) + '$' + $Work.Substring(2)
    $reach = $false
    try { $reach = (Test-Path -LiteralPath (Join-Path $unc 'src')) } catch { }
    if ($reach) {
        $uncSrc = Join-Path $unc 'src'
        [void](Op 'network: info' @($uncSrc, 'info') -Verify {
            param($r)
            if ($r.Text -notmatch 'network path') { 'info does not call it a network path' }
            if ($r.Text -notmatch "Full Contains:\s+$nFiles files") { "info does not count $nFiles files" }
        })
        [void](Op 'network: speed 2 MB' @($uncSrc, 'speed', '2') -Bytes (4 * $MiB) -Verify {
            param($r)
            if (-not ((N $r 'uploadMBps') -gt 0 -and (N $r 'downloadMBps') -gt 0)) { 'a speed is not positive' }
            if (@(Get-ChildItem -LiteralPath (Join-Path $Work 'src') -Filter 'speedtest*').Count) { 'a speedtest file was left on the share' }
        })
        $dstNet = Join-Path $Work 'dst-net'
        [void](Op 'network: copy onto a share' @('copy', $src, (Join-Path $unc 'dst-net')) -Bytes $nBytes -Verify {
            param($r) Test-CopyNumbers $r $nFiles $nBytes; Compare-Manifest $want (Get-Manifest $dstNet)
        })
    [void](Op 'network: compare against the share' @('compare', $src, (Join-Path $unc 'dst-net')) -Verify {
        param($r) if ((N $r 'totalTarget') -ne $nFiles) { "totalTarget = $(N $r 'totalTarget'), want $nFiles" }
        })
        Remove-Scratch $dstNet
        # SP-0198: a network folder backs up through the same command, and its zip restores whole
        $bakNet = Join-Path $Work 'bak-net'; New-Folder $bakNet
        [void](Op 'network: backup from a share' @('backup', $uncSrc, 'to', $bakNet) -Bytes $nBytes -Verify {
            param($r) if (@(Get-ChildItem -LiteralPath $bakNet -Filter '*.zip' -File).Count -ne 1) { 'want one zip in the destination' }
        })
        $bakNetZip = @(Get-ChildItem -LiteralPath $bakNet -Filter '*.zip' -File)
        if ($bakNetZip.Count -eq 1) {
            $bakNetBack = Join-Path $Work 'bak-net-back'
            [void](Op 'network: restore the share backup' @('restore', $bakNetZip[0].FullName, 'to', $bakNetBack) -Bytes $nBytes -Verify {
                param($r) Compare-Manifest $want (Get-Manifest $bakNetBack)
            })
            Remove-Scratch $bakNetBack
        }
        Remove-Scratch $bakNet
    } else {
        $script:Skipped.Add("network: the admin share $unc is not reachable by this account - the network target was not exercised")
        $script:SkippedPrefix.Add('network:')
    }

    # -- virtual disks that need no elevation
    $fdd = Join-Path $Work 'v1.fdd'
    [void](Op 'vd: new 64M' @('vd', 'new', $fdd, '64M') -Verify { param($r) if (-not (Test-Path $fdd)) { 'no container file' } })
    [void](Op 'vd: info' @($fdd, 'info') -Verdict @('Passed') -Verify { param($r) if ($r.Text -notmatch '64 MiB') { 'info does not name the 64 MiB volume' } })
    [void](Op 'vd: verify' @($fdd, 'verify') -Verdict @('Passed') -Verify {
        param($r) if ((N $r 'problems') -ne 0) { "problems = $(N $r 'problems'), want 0" }
    })
    $img = Join-Path $Work 'v1.img'
    [void](Op 'vd: export raw' @($fdd, 'export', $img, 'raw') -Bytes (64 * $MiB) -Verify {
        param($r) if (-not (Test-Path $img) -or (Get-Item $img).Length -ne 64 * $MiB) { 'the raw image is not exactly 64 MiB' }
    })
    Remove-Scratch $img
    [void](Op 'vd: add a name' @('vd', 'add', $fdd, 'as', 'opsv') -Verify { param($r) if ($r.Text -notmatch 'Registered') { 'no "Registered" message' } })
    [void](Op 'vd: list shows it' @('vd', 'list') -Verdict @('Done') -Verify { param($r) if ($r.Text -notmatch 'opsv') { 'the name is not listed' } })
    [void](Op 'vd: forget the name' @('vd', 'forget', 'opsv') -Verify {
        param($r) if (-not (Test-Path $fdd)) { 'forget removed the container file (it must not)' }
    })
    [void](Op 'vd: list without it' @('vd', 'list') -Verdict @('Done') -Verify { param($r) if ($r.Text -match 'opsv') { 'the forgotten name is still listed' } })
    [void](Op 'vd: status' @('vd', 'status') -Verdict @('Passed', 'Done'))
    # SP-0148: the disk list reads every disk with access 0 and changes nothing.
    [void](Op 'vd: disks' @('vd', 'disks') -NoSig -Verdict @('Passed', 'Done') -Verify { param($r) if ($r.Text -notmatch '(?m)^Disk \d+ ') { 'no disk was listed' } })
    $vault = Join-Path $Work 'vault1.fdd'
    [void](Op 'vd: new, a vault' @('vd', 'new', $vault, '32M', 'vault', 'p:Right-Pass1') -Verify { param($r) if ($r.Text -notmatch 'encrypted') { 'the vault is not said to be encrypted' } })
    [void](Op 'vd: verify, a wrong password refused' @($vault, 'verify', 'p:wrong-pass') -Code @(20) -Verdict @('Failed'))
    [void](Op 'vd: verify, the right password' @($vault, 'verify', 'p:Right-Pass1') -Verdict @('Passed') -Verify {
        param($r) if ((N $r 'problems') -ne 0) { "problems = $(N $r 'problems'), want 0" }
    })
    $vb = Join-Path $Work 'vdbatch'; New-Folder $vb
    Write-Fixture (Join-Path $vb 'vdb_new.txt') 'batch-new-pass'
    $env:FILEDO_VDB_OLD = 'batch-old-pass'
    try {
        $saved = $script:Work; $script:Work = $vb
        [void](Op 'vd: every verb of tests\vd_batch.lst' @('from', (Join-Path $PSScriptRoot 'vd_batch.lst')) -Budget 240 -Verdict @('Passed', 'Done'))
    } finally { $script:Work = $saved; Remove-Item Env:FILEDO_VDB_OLD -ErrorAction SilentlyContinue }
}

# ---- the load section: sizes at which a loss of throughput shows ---------------------------------------

function Invoke-Load {
    $script:Tier = 'load'
    $env:FILEDO_STATE_DIR = Join-Path $Work 'state-load'
    $qualifier = (Split-Path $Work -Qualifier) + '\'
    $free = [long](@(Get-DriveRows) | Where-Object { $_.root -eq $qualifier } | Select-Object -First 1).availableBytes
    if ($free -lt $Load.MinFreeGiB * 1GB) {
        $script:Unverified.Add(("load section: {0:N1} GiB free on the temp drive, {1} GiB needed for the load plan" -f ($free / 1GB), $Load.MinFreeGiB))
        return
    }
    Write-Host "`n== Load: operations sized to run for seconds ==" -ForegroundColor Cyan
    # Process start-up is the one thing every step pays, and on a 40 ms step it is most of the time. The best
    # of seven runs is the figure noise cannot inflate (it only ever adds), so it is what gates a start-up
    # regression; the small steps of tier 1 are too noisy to.
    $startup = @(foreach ($i in 1..7) { Invoke-Filedo -Name 'startup' -Arguments @('-?') -Budget 30 -Events $false })
    $bad = @($startup | Where-Object { $_.Code -ne 0 -or $_.TimedOut })
    Add-Row -Name 'startup: filedo -? (best of 7)' -Ms ([int](($startup | Measure-Object Ms -Minimum).Minimum)) -MBps $null -Note ('the others: ' + ((@($startup | ForEach-Object Ms | Sort-Object) | Select-Object -Skip 1) -join ' ')) `
        -Problems @($(if ($bad.Count) { "$($bad.Count) of 7 runs did not exit 0 in time" })) -Code 0 -Verdict '' -Sig ''

    $root = Join-Path $Work 'load'
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $filesDir = Join-Path $root 'files'; New-SmallFiles $filesDir $Load.CopyFiles 1024 3072 100 101
    # Two trees of tiny files: check keeps a good list, and its first run over a tree costs four times what a
    # repeat does, so each of the two modes gets a tree of its own to be a first run on.
    $manyDir = Join-Path $root 'many'; $manyA = Join-Path $manyDir 'a'; $manyB = Join-Path $manyDir 'b'
    New-SmallFiles $manyA $Load.ManyFiles 256 512 100 102; New-SmallFiles $manyB $Load.ManyFiles 256 512 100 104
    # Real duplicates, so `cd` has to read and hash: one small file six times, one 64 KiB file twice.
    foreach ($i in 1..5) { Copy-ScratchFile (Join-Path $manyA 'd000\f00000.dat') (Join-Path $manyA "d000\dup$i.dat") }
    $pb = New-Object byte[] (64KB); ([Random]::new(9)).NextBytes($pb)
    Write-ScratchBytes (Join-Path $manyA 'pair1.bin') $pb; Write-ScratchBytes (Join-Path $manyA 'pair2.bin') $pb
    $bigDir = Join-Path $root 'big'; New-ScratchFolder $bigDir
    foreach ($i in 1..$Load.BigFiles) { New-BigFile (Join-Path $bigDir "b$i.bin") $Load.BigMiB (200 + $i) }
    $wantFiles = Get-Manifest $filesDir; $wantMany = Get-Manifest $manyDir; $wantBig = Get-Manifest $bigDir   # reading them also lets Defender scan once, before anything is timed
    $filesBytes = ($wantFiles.Values | Measure-Object Size -Sum).Sum; $bigBytes = ($wantBig.Values | Measure-Object Size -Sum).Sum
    Write-Host ("  fixtures in {0:N1} s: {1} copy files ({2:N1} MiB), {3} many-files ({4:N1} MiB), {5} big files ({6:N0} MiB)" -f $sw.Elapsed.TotalSeconds,
        $wantFiles.Count, ($filesBytes / $MiB), $wantMany.Count, (($wantMany.Values | Measure-Object Size -Sum).Sum / $MiB), $wantBig.Count, ($bigBytes / $MiB))
    $nFiles = $wantFiles.Count; $nMany = $wantMany.Count; $nB = $Load.ManyFiles; $nA = $nMany - $nB

    # -- the copy modes on a tree of many small files: per-file cost is what they differ in
    foreach ($mode in 'copy', 'fastcopy', 'balanced', 'maxcopy', 'smartcopy', 'safecopy', 'synccopy') {
        $dst = Join-Path $root "dst-$mode"
        [void](Op "load: $mode" @($mode, $filesDir, $dst) -Files $nFiles -Verify {
            param($r) Test-CopyNumbers $r $nFiles $filesBytes; Compare-Manifest $wantFiles (Get-Manifest $dst)
        })
        if ($mode -ne 'copy') { Remove-Scratch $dst }
    }
    $dstTurboLoad = Join-Path $root 'dst-copy-turbo'
    [void](Op 'load: copy --turbo' @('copy', $filesDir, $dstTurboLoad, '--turbo') -Files $nFiles -Verify {
        param($r) Test-CopyNumbers $r $nFiles $filesBytes; Compare-Manifest $wantFiles (Get-Manifest $dstTurboLoad)
    })
    Remove-Scratch $dstTurboLoad
    [void](Op 'load: hash' @('hash', $filesDir) -Files $nFiles -Verify {
        param($r) if ((N $r 'hashedFiles') -ne $nFiles) { "hashedFiles = $(N $r 'hashedFiles'), want $nFiles" }
    })
    [void](Op 'load: hash --turbo' @('hash', $filesDir, '--turbo') -Files $nFiles -Verify {
        param($r) if ((N $r 'hashedFiles') -ne $nFiles) { "hashedFiles = $(N $r 'hashedFiles'), want $nFiles" }
    })
    $dstCopy = Join-Path $root 'dst-copy'
    [void](Op 'load: copy again, all there' @('copy', $filesDir, $dstCopy) -Files $nFiles -Verify {
        param($r)
        if ((N $r 'alreadyThereFiles') -ne $nFiles) { "alreadyThereFiles = $(N $r 'alreadyThereFiles'), want $nFiles" }
        if ((N $r 'copiedFiles') -ne 0) { "copiedFiles = $(N $r 'copiedFiles'), want 0" }
    })
    [void](Op 'load: compare' @('compare', $filesDir, $dstCopy) -Files $nFiles -Verify {
        param($r)
        if ((N $r 'totalSource') -ne $nFiles -or (N $r 'totalTarget') -ne $nFiles) { "the compare totals are not $nFiles" }
        if ((N $r 'onlyInSource') -ne 0) { "onlyInSource = $(N $r 'onlyInSource'), want 0" }
    })
    Remove-Scratch $dstCopy

    # -- cmp .. del over identical pairs: the safety checks run per file, so this is where per-file cost shows worst
    $cmpA = Join-Path $root 'cmp-a'; $cmpB = Join-Path $root 'cmp-b'
    New-ScratchFolder $cmpA, $cmpB
    # One filedo call a side: --items-from puts every listed file straight into the folder.
    $picked = @($wantFiles.Keys | Sort-Object | Select-Object -First $Load.CmpFiles | ForEach-Object { Join-Path $filesDir $_ })
    $made = $picked.Count
    $listPath = Join-Path $root 'cmp-items.txt'
    Write-ScratchText $listPath ($picked -join "`n") -Line
    foreach ($side in $cmpA, $cmpB) {
        Invoke-FileDoStep {
            $res = Invoke-FileDoJson -Operation 'copy' -Arguments @('copy', '--items-from', $listPath, $side)
            if (-not $res.Available) { foreach ($f in $picked) { Copy-Item -LiteralPath $f -Destination $side } }
            elseif (-not $res.Ok) { throw "filedo copy --items-from failed for '$side' (exit $($res.ExitCode)): $($res.Friction)" }
        }
    }
    $wantCmp = Get-Manifest $cmpB; [void](Get-Manifest $cmpA)
    # Undoable delete moves files to the Recycle Bin in batches with one bin scan per wave (FILEDO-0374).
    [void](Op 'load: cmp .. del source' @('cmp', $cmpA, $cmpB, 'del', 'source', '-y') -Files $made -Verify {
        param($r)
        if (Count-Files $cmpA) { "$(Count-Files $cmpA) file(s) still in the source of the pair" }
        Compare-Manifest $wantCmp (Get-Manifest $cmpB)
    })
    Remove-Scratch $cmpA; Remove-Scratch $cmpB

    # -- check, cd and wipe over many tiny files
    [void](Op 'load: check' @('check', $manyA) -Files $nA -Verify {
        param($r)
        if ((N $r 'checkedFiles') -ne $nA) { "checkedFiles = $(N $r 'checkedFiles'), want $nA" }
        if ((N $r 'damagedFiles') -ne 0) { "damagedFiles = $(N $r 'damagedFiles'), want 0" }
    })
    [void](Op 'load: check, deep mode' @('check', $manyB, '--mode', 'deep') -Files $nB -Verify {
        param($r) if ((N $r 'checkedFiles') -ne $nB) { "checkedFiles = $(N $r 'checkedFiles'), want $nB" }
    })
    [void](Op 'load: cd' @($manyDir, 'cd', 'short') -Files $nMany -Verify {
        param($r)
        if ((N $r 'filesScanned') -ne $nMany) { "filesScanned = $(N $r 'filesScanned'), want $nMany" }
        if ((N $r 'duplicateGroups') -ne 2) { "duplicateGroups = $(N $r 'duplicateGroups'), want 2 (the six small files and the 64 KiB pair)" }
        if ((N $r 'duplicateFiles') -ne 6) { "duplicateFiles = $(N $r 'duplicateFiles'), want 6" }
    })
    [void](Op 'load: wipe the many-file tree' @('folder', $manyDir, 'wipe', '--force') -Files $nMany -Verify {
        param($r)
        if (Count-Files $manyDir) { "$(Count-Files $manyDir) file(s) left" }
        if (-not (Test-Path -LiteralPath $manyDir)) { 'the folder itself is gone (it must stay)' }
    })
    Remove-Scratch $manyDir

    # -- bytes: the containers and the copy of big files
    $dstBig = Join-Path $root 'dst-big'
    [void](Op 'load: copy, big files' @('copy', $bigDir, $dstBig) -Bytes $bigBytes -Verify { param($r) Test-CopyNumbers $r $Load.BigFiles $bigBytes })
    Remove-Scratch $dstBig
    $pw = 'p:Pa55word'
    $sealed = Join-Path $root 'big.fd-sec'
    [void](Op 'load: secure the big tree' @($bigDir, 'secure', $pw) -Bytes $bigBytes -Verify { param($r) if (-not (Test-Path $sealed)) { 'no container written' } })
    [void](Op 'load: fdsec verify' @('fdsec', 'verify', $sealed, $pw) -Verdict @('Passed') -Bytes $bigBytes)
    $back = Join-Path $root 'big-back'
    [void](Op 'load: unsecure the big tree' @($sealed, 'unsecure', 'to', $back, $pw) -Bytes $bigBytes -Verify {
        param($r) Compare-Manifest $wantBig (Get-Manifest $back)
    })
    Remove-Scratch $back; Remove-Scratch $sealed; Remove-Scratch $bigDir
    # suite 2 is one file, with a memory-hard key step: its fixed cost and its per-byte cost both show
    $one = Join-Path $root 'one.bin'
    $fs = [IO.File]::Create($one); try { $b1 = New-Object byte[] (1 * $MiB); $r1 = [Random]::new(77); for ($i = 0; $i -lt $Load.Suite2MiB; $i++) { $r1.NextBytes($b1); $fs.Write($b1, 0, $b1.Length) } } finally { $fs.Dispose() }
    $oneHash = Get-FileSha256 $one
    [void](Op 'load: secure, suite 2' @($one, 'secure', $pw, 'suite2') -Bytes ($Load.Suite2MiB * $MiB))
    $oneOut = Join-Path $root 'one-out.bin'
    [void](Op 'load: unsecure, suite 2' @((Join-Path $root 'one.fd-sec'), 'unsecure', 'to', $oneOut, $pw) -Bytes ($Load.Suite2MiB * $MiB) -Verify {
        param($r) if (-not (Test-Path $oneOut) -or (Get-FileSha256 $oneOut) -ne $oneHash) { 'the restored file differs' }
    })
    Remove-Scratch $one; Remove-Scratch $oneOut; Remove-Scratch (Join-Path $root 'one.fd-sec')
    [void](Op "load: speed $($Load.SpeedMB) MB" @('folder', $Work, 'speed', "$($Load.SpeedMB)") -Bytes (2L * $Load.SpeedMB * $MiB) -Verify {
        param($r)
        if (-not ((N $r 'uploadMBps') -gt 0 -and (N $r 'downloadMBps') -gt 0)) { 'a speed is not positive' }
        Note ('up {0:N0} / down {1:N0} MB/s' -f (N $r 'uploadMBps'), (N $r 'downloadMBps'))
        if (@(Get-ChildItem -LiteralPath $Work -Filter 'speedtest*').Count) { 'a speedtest file was left behind' }
    })

    # -- a virtual-disk container of a gigabyte, not mounted: allocation, a clone, a raw export
    $vd = Join-Path $root 'v.fdd'; $vd2 = Join-Path $root 'v2.fdd'; $img = Join-Path $root 'v.img'
    $vdBytes = [long]$Load.VdMiB * $MiB
    [void](Op 'load: vd new, fast (all allocated)' @('vd', 'new', $vd, "$($Load.VdMiB)M", 'fast') -Bytes $vdBytes -Verify { param($r) if (-not (Test-Path $vd)) { 'no container file' } })
    [void](Op 'load: vd verify' @($vd, 'verify') -Verdict @('Passed') -Verify { param($r) if ((N $r 'problems') -ne 0) { "problems = $(N $r 'problems'), want 0" } })
    [void](Op 'load: vd clone' @($vd, 'clone', $vd2) -Bytes $vdBytes -Verify { param($r) if (-not (Test-Path $vd2)) { 'no clone written' } })
    [void](Op 'load: vd export raw' @($vd, 'export', $img, 'raw') -Bytes $vdBytes -Verify {
        param($r) if (-not (Test-Path $img) -or (Get-Item $img).Length -ne $vdBytes) { "the raw image is not exactly $($Load.VdMiB) MiB" }
    })
    Remove-Scratch $img; Remove-Scratch $vd; Remove-Scratch $vd2
    Remove-Scratch $root
    $script:Tier = '1'
}

# ---- tier 2: small mounted virtual disks (elevated) ---------------------------------------------

function Get-MountLetter([string]$fdd) {
    $r = Invoke-Filedo -Name 'vd-status' -Arguments @('vd', 'status', 'json') -Budget 30 -Events $false -RealState $true
    $a = $r.Text.IndexOf('{'); $b = $r.Text.LastIndexOf('}')
    if ($a -lt 0 -or $b -le $a) { return $null }
    $doc = $r.Text.Substring($a, $b - $a + 1) | ConvertFrom-Json
    $want = [IO.Path]::GetFullPath($fdd)
    foreach ($d in @($doc.disks)) {
        # a partition disk is registered with an empty path (it is addressed by name or locator): never the scratch file
        if ($d.PSObject.Properties['path'] -and -not [string]::IsNullOrWhiteSpace([string]$d.path) -and [string]::Equals([IO.Path]::GetFullPath($d.path), $want, 'OrdinalIgnoreCase') -and $d.PSObject.Properties['mount'] -and $d.mount) { return [string]$d.mount.letter }
    }
    $null
}
function Wait-Volume([string]$letter, [int]$seconds = 30) {
    $end = (Get-Date).AddSeconds($seconds)
    if (Test-FileDoCliOperation 'wait') {
        # exit 2 is the timeout: an answer, not a failure
        $root = $letter.TrimEnd('\') + '\'
        $res = Invoke-FileDoStep { Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', $root, '--exists', '--timeout', "${seconds}s") -AllowExitCodes @(0, 2) }
        if ($res.Ok) { return ($res.ExitCode -eq 0) }
    }
    while ((Get-Date) -lt $end) { if (([IO.DriveInfo]::new($letter)).IsReady) { return $true }; Start-Sleep -Milliseconds 400 }
    $false
}
function Wait-NoLetter([string]$fdd, [int]$seconds = 20) {
    $end = (Get-Date).AddSeconds($seconds)
    while ((Get-Date) -lt $end) { if (-not (Get-MountLetter $fdd)) { return $true }; Start-Sleep -Milliseconds 500 }
    $false
}
# Mount a scratch container and return its letter - or $null, with a failed row, when the letter is not
# provably this run's own: it must be new since before the first mount, and never the system drive.
function Mount-Own([string]$fdd, [string]$label, [string[]]$extra = @()) {
    [void](Op "mount: $label" (@($fdd, 'mount') + $extra) -Budget 180 -RealState)
    $l = Get-MountLetter $fdd
    if (-not $l) { Check "mount: $label has a drive letter" @('vd status json lists no mount for the scratch container'); return $null }
    $l = $l.ToUpperInvariant()
    $unsafe = @()
    if ($l -ieq $env:SystemDrive) { $unsafe += "$l is the system drive" }
    if ($script:DrivesBefore -contains $l) { $unsafe += "$l existed before the first mount - not this run's disk" }
    if ($unsafe) { Check "mount: $label - the letter is the new disk" $unsafe; return $null }
    if (-not (Wait-Volume $l)) { Check "mount: $label - the volume is ready" @("$l never became ready"); return $null }
    $l
}
function Dismount-Own([string]$letter, [string]$fdd, [string]$label) {
    [void](Op "unmount: $label" @($letter, 'unmount') -Budget 120 -RealState)
    if (-not (Wait-NoLetter $fdd)) { Check "unmount: $label - the disk is gone" @("$letter is still mounted") }
}

function Invoke-Tier2 {
    $script:Tier = '2'
    Write-Host "`n== Tier 2: mounted virtual disks ($Work) ==" -ForegroundColor Cyan
    $src = Join-Path $Work 'src'
    [void](New-SourceTree $src)
    # More for the disk to hold: 2000 small files and one 96 MiB file, so the copy, the verify after use and the
    # read-only remount have bytes to move (the disk is 320 MB; this is a third of it).
    New-SmallFiles (Join-Path $src 'many') 2000 1024 3072 100 103
    New-BigFile (Join-Path $src 'big96.bin') 96 301
    $want = Get-Manifest $src
    $nBytes = ($want.Values | Measure-Object Size -Sum).Sum
    $nReadable = @($want.Values | Where-Object { $_.Size -gt 0 }).Count
    $fdd = Join-Path $Work 'mnt.fdd'
    $fddVault = Join-Path $Work 'mnt-vault.fdd'
    $fddRam = Join-Path $Work 'mnt-ram.fdd'
    $volume = 320 * $MiB
    $env:FILEDO_STATE_DIR = Join-Path $Work 'state'   # check and the rest keep their lists out of yours; vd verbs say -RealState

    $status = Invoke-Filedo -Name 'vd-status-pre' -Arguments @('vd', 'status', 'json') -Budget 30 -Events $false -RealState $true
    if ($status.Text -notmatch '"ready"\s*:\s*true') {
        $script:Unverified.Add('mount tier: the block-server transport is not ready (see vd status)')
        Write-Host '  the mount transport is not ready - tier 2 cannot run' -ForegroundColor Yellow
        return
    }
    $script:DrivesBefore = @(Get-DriveRows | ForEach-Object { ([string]$_.root).Substring(0, 2).ToUpperInvariant() })
    try {
        # ---- the 320 MB plain disk (the capacity test needs a budget of 100 MB or more; at this size it, and fill, run for seconds)
        [void](Op 'vd: new, the plain disk' @('vd', 'new', $fdd, '320M') -RealState)
        $letter = Mount-Own $fdd 'first mount formats NTFS'
        if (-not $letter) { return }
        $drive = [IO.DriveInfo]::new($letter)
        # The step name carries no drive letter: the letter depends on the machine, and a baseline that
        # names one reports the step as gone on any machine that hands out another.
        Check 'mount: the new drive is of the right size' @(
            $(if ($drive.TotalSize -gt $volume -or $drive.TotalSize -lt 0.8 * $volume) { "TotalSize $($drive.TotalSize) is not within 80..100 % of $volume" })
            $(if ($drive.DriveFormat -ne 'NTFS') { "formatted $($drive.DriveFormat), want NTFS" }))
        $freeStart = $drive.AvailableFreeSpace
        Write-Host ("  {0} mounted: {1:N0} MiB total, {2:N0} MiB free" -f $letter, ($drive.TotalSize / $MiB), ($freeStart / $MiB))

        [void](Op 'device: info' @('device', $letter, 'info') -Verify { param($r) if ($r.Text -notmatch 'NTFS') { 'info does not name NTFS' } })
        [void](Op 'device: speed 16 MB' @('device', $letter, 'speed', '16') -Bytes (32 * $MiB) -Verify {
            param($r)
            if (-not ((N $r 'uploadMBps') -gt 0 -and (N $r 'downloadMBps') -gt 0)) { 'a speed is not positive' }
            Note ('up {0:N0} / down {1:N0} MB/s' -f (N $r 'uploadMBps'), (N $r 'downloadMBps'))
            if (@(Get-ChildItem -LiteralPath "$letter\" -Filter 'speedtest*' -Force).Count) { 'a speedtest file was left behind' }
        })
        [void](Op 'device: capacity test (del)' @('device', $letter, 'test', 'del') -Budget 300 -Verdict @('Passed') -Verify {
            param($r)
            $written = N $r 'bytesWritten'
            if (-not ($written -ge 100 * $MiB)) { "bytesWritten = $written, want at least 100 MiB (the test's own minimum)" }
            if ($written -gt $freeStart) { "bytesWritten $written is more than the $freeStart bytes that were free" }
            Note ('{0:N0} MiB over {1} files, avg {2:N0} MB/s' -f ($written / $MiB), (N $r 'filesWritten'), (N $r 'averageSpeedMBps'))
            $freeNow = ([IO.DriveInfo]::new($letter)).AvailableFreeSpace
            if ([math]::Abs($freeNow - $freeStart) -gt 2 * $MiB) { "free space is $freeNow after the test, was $freeStart - test files were left" }
        })
        [void](Op 'device: checkup, full' @('checkup', $letter, 'full', '--json') -Budget 300 -NoSig -Verify {
            param($r)
            if ($r.Text -notmatch '"Trustworthy"') { 'a sound disk was not answered as trustworthy' }
            $freeNow = ([IO.DriveInfo]::new($letter)).AvailableFreeSpace
            if ([math]::Abs($freeNow - $freeStart) -gt 2 * $MiB) { "free space is $freeNow after the checkup, was $freeStart - test files were left" }
        })
        [void](Op 'device: fill, 1 MB files' @('device', $letter, 'fill', '1') -Budget 300 -Verify {
            param($r)
            $created = N $r 'filesCreated'; $script:filled = $created
            if (-not ($created -ge 100)) { "filesCreated = $created, want 100 or more on a 320 MiB disk" }
            if ((N $r 'bytesWritten') -ne $created * $MiB) { "bytesWritten = $(N $r 'bytesWritten') for $created files of 1 MiB" }
            $freeNow = ([IO.DriveInfo]::new($letter)).AvailableFreeSpace
            if ($freeNow -gt 0.1 * $volume) { "$([int]($freeNow / $MiB)) MiB still free after a fill" }
            Note ("$created files, {0:N0} MiB" -f ((N $r 'bytesWritten') / $MiB))
        })
        [void](Op 'device: fill verify' @('device', $letter, 'fill', 'verify') -Budget 300 -Verify {
            param($r)
            if ((N $r 'filesChecked') -ne $script:filled) { "filesChecked = $(N $r 'filesChecked'), want $($script:filled)" }
            if ((N $r 'headersWrong') -ne 0) { "headersWrong = $(N $r 'headersWrong')" }
            if ((N $r 'unreadable') -ne 0) { "unreadable = $(N $r 'unreadable')" }
        })
        [void](Op 'device: clean the fill files' @('device', $letter, 'clean', '--yes') -Budget 120 -Verify {
            param($r)
            if ((N $r 'filesDeleted') -ne $script:filled) { "filesDeleted = $(N $r 'filesDeleted'), want $($script:filled)" }
            $freeNow = ([IO.DriveInfo]::new($letter)).AvailableFreeSpace
            if ([math]::Abs($freeNow - $freeStart) -gt 2 * $MiB) { "free space is $freeNow after clean, was $freeStart" }
        })

        $data = "$letter\data"
        [void](Op 'fastcopy: tree onto the disk' @('fastcopy', $src, $data) -Bytes $nBytes -Verify {
            param($r) Test-CopyNumbers $r $want.Count $nBytes; Compare-Manifest $want (Get-Manifest $data)
        })
        [void](Op 'check: the copied tree' @('check', $data) -Verify {
            param($r) if ((N $r 'checkedFiles') -ne $nReadable) { "checkedFiles = $(N $r 'checkedFiles'), want $nReadable" }; if ((N $r 'damagedFiles') -ne 0) { 'damaged files reported' }
        })
        [void](Op 'cd: duplicates on the disk' @($data, 'cd', 'short') -Verify {
            param($r) if ((N $r 'duplicateGroups') -ne 1 -or (N $r 'duplicateFiles') -ne 2) { "groups/files = $(N $r 'duplicateGroups')/$(N $r 'duplicateFiles'), want 1/2" }
        })
        [void](Op 'compare: source against the disk' @('compare', $src, $data) -Verify {
            param($r)
            if ((N $r 'totalTarget') -ne $want.Count) { "totalTarget = $(N $r 'totalTarget'), want $($want.Count)" }
            if ((N $r 'onlyInSource') -ne 0) { "onlyInSource = $(N $r 'onlyInSource'), want 0" }
        })

        # SP-0198 D6: a drive root backs up only with root, and only after a confirmation
        $bakRoot = Join-Path $Work 'bak-root'; New-ScratchFolder $bakRoot
        [void](Op 'backup: a drive root without root is refused' @('backup', "$letter\", 'to', $bakRoot) -Code @(10) -Verdict @('Not proven') -Verify {
            param($r) if (@(Get-ChildItem -LiteralPath $bakRoot -Force).Count) { 'something was written for a refused root backup' }
        })
        [void](Op 'backup: root, nobody to confirm' @('backup', "$letter\", 'root', 'to', $bakRoot) -Code @(10) -Verdict @('Not proven') -Verify {
            param($r) if (@(Get-ChildItem -LiteralPath $bakRoot -Force).Count) { 'something was written without the confirmation' }
        })
        [void](Op 'backup: root, confirmed' @('backup', "$letter\", 'root', 'y', 'to', $bakRoot) -Bytes $nBytes -Verify {
            param($r) if (@(Get-ChildItem -LiteralPath $bakRoot -Filter '*.zip' -File).Count -ne 1) { 'want one zip in the destination' }
        })
        $bakRootZip = @(Get-ChildItem -LiteralPath $bakRoot -Filter '*.zip' -File)
        if ($bakRootZip.Count -eq 1) {
            $bakRootBack = Join-Path $Work 'bak-root-back'
            [void](Op 'restore: the root backup' @('restore', $bakRootZip[0].FullName, 'to', $bakRootBack) -Bytes $nBytes -Verify {
                param($r) Compare-Manifest $want (Get-Manifest (Join-Path $bakRootBack 'data'))
            })
            Remove-Scratch $bakRootBack
        }
        Remove-Scratch $bakRoot

        # probe writes raw sectors and restores them; recover runs chkdsk. Neither may touch the data.
        [void](Op 'probe: refused without the typed word' @('device', $letter, 'probe') -Code @(10) -Verdict @('Not proven') -Verify {
            param($r) Compare-Manifest $want (Get-Manifest $data)
        })
        [void](Op 'probe: yes, the sectors are restored' @('device', $letter, 'probe', 'yes') -Budget 300 -Verdict @('Passed') -Verify {
            param($r)
            if ($r.Text -notmatch 'GENUINE') { 'the probe did not call the disk genuine' }
            if ($r.Text -notmatch 'written sectors restored') { 'no "sectors restored" line' }
            Compare-Manifest $want (Get-Manifest $data)
        })
        [void](Op 'recover: chkdsk leaves the data alone' @('device', $letter, 'recover', 'yes') -Budget 300 -Verify {
            param($r)
            if ($r.Text -notmatch 'accessible after chkdsk') { 'the drive is not reported accessible after chkdsk' }
            if (-not ([IO.DriveInfo]::new($letter)).IsReady) { "$letter is not ready after chkdsk" } else { Compare-Manifest $want (Get-Manifest $data) }
        })

        $rhDiskFile = "$letter\rehash_data\nested\vol.json"
        New-ScratchFolder (Split-Path $rhDiskFile -Parent)
        Write-ScratchText $rhDiskFile '{"volume":true}'
        $rhDiskHash = Get-FileSha256 $rhDiskFile
        [void](Op 'rehash: mounted data volume root' @('rehash', $letter) -Verdict @('Done') -Verify {
            param($r)
            if ((Get-FileSha256 $rhDiskFile) -eq $rhDiskHash) { 'mounted volume file SHA-256 unchanged' }
            # The files of a kind rehash does not know stay byte for byte.
            $now = Get-Manifest "$letter\data"
            foreach ($k in $want.Keys) { if ($k -like '*.bin' -and $now[$k].Hash -ne $want[$k].Hash) { "rehash changed a file it does not support: $k" } }
        })
        Remove-ScratchItem "$letter\rehash_data"
        # rehash rewrote the supported files of the whole volume (the text one among them), so what must survive
        # the unmount and chkdsk from here on is the data as rehash left it.
        $wantKept = Get-Manifest "$letter\data"

        $scrap = "$letter\scrap"
        [void](Op 'fastcopy: a small scrap tree' @('fastcopy', (Join-Path $src 'dups'), $scrap))
        [void](Op 'wipe: folder on the disk, --force' @('folder', $scrap, 'wipe', '--force') -Verify {
            param($r) if (Count-Files $scrap) { 'files left in the wiped folder' }; if (-not (Test-Path -LiteralPath $scrap)) { 'the folder itself is gone' }
        })
        Write-ScratchText "$letter\canary.txt" 'must survive an unconfirmed wipe' -Line
        [void](Op 'wipe: a drive root is refused, --force or not' @('device', $letter, 'wipe', '--force') -Code @(10) -Verdict @('Not proven', 'Failed') -Verify {
            param($r) if (-not (Test-Path -LiteralPath "$letter\canary.txt")) { 'the root wipe ran without the typed confirmation' }
        })
        Remove-ScratchItem "$letter\canary.txt"

        # unmount, prove the container, come back read-only
        Dismount-Own $letter $fdd 'plain disk'
        $letter = $null
        [void](Op 'vd: verify after use' @($fdd, 'verify') -Verdict @('Passed') -Budget 120 -RealState -Verify {
            param($r)
            if ((N $r 'problems') -ne 0) { "problems = $(N $r 'problems'), want 0" }
            if (-not ((N $r 'clustersAllocated') -gt 0)) { 'no cluster was allocated by the data that was written' }
        })
        [void](Op 'vd: info says closed clean' @($fdd, 'info') -Verdict @('Passed') -RealState -Verify {
            param($r) if ($r.Text -notmatch 'Closed clean:\s+yes') { 'the container is not marked closed clean after the unmount' }
        })
        $letter = Mount-Own $fdd 'read-only' @('ro')
        if (-not $letter) { return }
        Check 'the data survived the unmount (byte for byte)' @(Compare-Manifest $wantKept (Get-Manifest "$letter\data"))
        $denied = "$letter\denied"
        [void](Op 'write to a read-only disk is refused' @('copy', (Join-Path $src 'dups'), $denied) -Code @(1, 2, 5, 12) -Verdict @('Not proven', 'Failed') -Verify {
            param($r) if (Test-Path -LiteralPath $denied) { 'a folder was created on a read-only mount' }
        })
        Dismount-Own $letter $fdd 'read-only'
        $letter = $null

        # chkdsk on the volume of a disk at rest: the scan writes nothing and says so, the repair of a
        # clean volume finds nothing to repair, and the data is the same after both
        [void](Op 'vd: chkdsk scan' @($fdd, 'chkdsk') -Budget 300 -RealState -Verify {
            param($r) if ($r.Text -notmatch 'found no problems') { 'the scan of a clean volume did not say "found no problems"' }
        })
        [void](Op 'vd: chkdsk fix' @($fdd, 'chkdsk', 'fix', 'force') -Budget 300 -RealState -Verify {
            param($r) if ($r.Text -notmatch 'found no problems|repaired them') { 'the repair did not say what chkdsk found' }
        })
        $letter = Mount-Own $fdd 'after chkdsk'
        if (-not $letter) { return }
        Check 'the data survived chkdsk (byte for byte)' @(Compare-Manifest $wantKept (Get-Manifest "$letter\data"))
        Dismount-Own $letter $fdd 'after chkdsk'
        $letter = $null

        # clean the whole volume and check its size again
        [void](Op 'vd: format (empty NTFS again)' @($fdd, 'format', 'force') -Budget 180 -RealState)
        $letter = Mount-Own $fdd 'after format'
        if (-not $letter) { return }
        $drive = [IO.DriveInfo]::new($letter)
        $left = @(Get-ChildItem -LiteralPath "$letter\" -Force | Where-Object { $_.Name -notin 'System Volume Information', '$RECYCLE.BIN' })
        Check 'format: the volume is empty and still the same size' @(
            $(if ($left.Count) { "$($left.Count) item(s) survived the format: $(($left | ForEach-Object Name) -join ', ')" })
            $(if ($drive.TotalSize -gt $volume -or $drive.TotalSize -lt 0.8 * $volume) { "TotalSize $($drive.TotalSize) is not within 80..100 % of $volume" })
            $(if ([math]::Abs($drive.AvailableFreeSpace - $freeStart) -gt 4 * $MiB) { "free $($drive.AvailableFreeSpace) after the format, was $freeStart on the first mount" }))
        [void](Op 'device: capacity test on the empty disk' @('device', $letter, 'test', 'del') -Budget 300 -Verdict @('Passed'))
        Dismount-Own $letter $fdd 'after format'
        $letter = $null
        [void](Op 'vd: destroy' @($fdd, 'destroy', 'force') -RealState -Verify { param($r) if (Test-Path $fdd) { 'the container file is still there' } })

        # ---- an encrypted vault: the data comes back under the right password and under no other
        $vw = Get-Manifest (Join-Path $src 'a')
        [void](Op 'vault: new 64M' @('vd', 'new', $fddVault, '64M', 'vault', 'p:Right-Pass1') -RealState)
        $letter = Mount-Own $fddVault 'vault' @('p:Right-Pass1')
        if (-not $letter) { return }
        $vdata = "$letter\a"
        [void](Op 'vault: copy a tree onto it' @('fastcopy', (Join-Path $src 'a'), $vdata) -Verify {
            param($r) Test-CopyNumbers $r $vw.Count (($vw.Values | Measure-Object Size -Sum).Sum); Compare-Manifest $vw (Get-Manifest $vdata)
        })
        Dismount-Own $letter $fddVault 'vault'
        $letter = $null
        [void](Op 'vault: mount refused under a wrong password' @($fddVault, 'mount', 'p:wrong-pass') -Code @(20) -Verdict @('Failed') -RealState -Verify {
            param($r) if (Get-MountLetter $fddVault) { 'the vault got a drive letter under a wrong password' }
        })
        $letter = Mount-Own $fddVault 'vault again' @('p:Right-Pass1')
        if (-not $letter) { return }
        Check 'vault: the data is back under the right password' @(Compare-Manifest $vw (Get-Manifest "$letter\a"))
        Dismount-Own $letter $fddVault 'vault again'
        $letter = $null
        [void](Op 'vault: verify after use' @($fddVault, 'verify', 'p:Right-Pass1') -Verdict @('Passed') -RealState -Verify {
            param($r) if ((N $r 'problems') -ne 0) { "problems = $(N $r 'problems'), want 0" }
        })
        [void](Op 'vault: destroy' @($fddVault, 'destroy', 'force') -RealState -Verify { param($r) if (Test-Path $fddVault) { 'the container file is still there' } })

        # ---- a ram disk: the volume lives in memory until it is saved
        $rw = Get-Manifest (Join-Path $src 'dups')
        [void](Op 'ram: new 96M' @('vd', 'new', $fddRam, '96M', 'ram') -RealState)
        $letter = Mount-Own $fddRam 'ram'
        if (-not $letter) { return }
        $rdata = "$letter\dups"
        [void](Op 'ram: copy a tree onto it' @('fastcopy', (Join-Path $src 'dups'), $rdata) -Verify {
            param($r) Compare-Manifest $rw (Get-Manifest $rdata)
        })
        [void](Op 'ram: save to the file' @($letter, 'save') -RealState -Verify { param($r) if ($r.Text -notmatch 'Saved') { 'no "Saved" message' } })
        Dismount-Own $letter $fddRam 'ram'
        $letter = $null
        [void](Op 'ram: info says closed clean' @($fddRam, 'info') -Verdict @('Passed') -RealState -Verify {
            param($r) if ($r.Text -notmatch 'Closed clean:\s+yes') { 'the ram container is not closed clean after the unmount' }
        })
        $letter = Mount-Own $fddRam 'ram again'
        if (-not $letter) { return }
        Check 'ram: the saved data is back after a remount' @(Compare-Manifest $rw (Get-Manifest "$letter\dups"))
        Dismount-Own $letter $fddRam 'ram again'
        $letter = $null
        [void](Op 'ram: destroy' @($fddRam, 'destroy', 'force') -RealState -Verify { param($r) if (Test-Path $fddRam) { 'the container file is still there' } })
    } finally {
        # Whatever happened, no scratch disk is left mounted. Only a letter this run saw for its own containers.
        foreach ($c in @($fdd, $fddVault, $fddRam)) {
            $left = Get-MountLetter $c
            if ($left) {
                Write-Host "  cleanup: $left is still mounted - detaching it" -ForegroundColor Yellow
                [void](Invoke-Filedo -Name 'cleanup-unmount' -Arguments @($left.ToUpperInvariant(), 'unmount', 'force') -Budget 120 -RealState $true)
            }
        }
    }
}

# ---- the inventory: every verb the help lists is a step, a batch line or an exemption with a reason ----

function E([string]$key, [string]$step = '', [string]$tier = '1', [string]$batch = '', [string]$exempt = '', [switch]$optional) {
    [pscustomobject]@{ Key = $key; Step = $step; Tier = $tier; Batch = $batch; Exempt = $exempt; Optional = $optional.IsPresent }
}
$Inventory = @(
    E 'info' '^info: '; E 'speed' '^speed: '; E 'clean' '^clean: '
    E 'test' '^device: capacity test' -tier 2; E 'fill' '^device: fill, ' -tier 2
    E 'cd' '^cd: '; E 'check' '^check: tree$'; E 'compare' '^compare: '; E 'cmp' '^cmp: '
    E 'copy' '^copy: copy$'; E 'mirror' '^mirror: '; E 'fastcopy' '^copy: fastcopy$'; E 'balanced' '^copy: balanced$'; E 'maxcopy' '^copy: maxcopy$'
    E 'smartcopy' '^copy: smartcopy$'; E 'safecopy' '^copy: safecopy$'; E 'synccopy' '^copy: synccopy$'
    E 'link' '^link: '; E 'attrib' '^attrib: '; E 'touch' '^touch: '; E 'unblock' '^unblock: '; E 'holders' '^holders: '; E 'lock' '^lock: '; E 'watch' '^watch: '; E 'tail' '^tail: '; E 'process' '^process (stop|watch): '
    E 'mkdir' '^mkdir: '; E 'delete' '^delete: '; E 'move' '^move: '; E 'undo' '^undo( list)?: '
    E 'archive' '^archive: ' # pack-verify-delete/wipe is proven by cmd\filedo\archive_cmd_test.go
    E 'offload' -exempt 'copy-verify-recycle lifecycle is proven by cmd\filedo\offload_cmd_test.go'
    E 'select' -exempt 'filter-and-act pipeline is proven by cmd\filedo\select_cmd_test.go'
    E 'chain' -exempt 'step pipeline with gates and bindings is proven by cmd\filedo\chain_cmd_test.go'
    E 'apply' -exempt 'dry-run plan verification and execution is proven by cmd\filedo\dryrun_plan_test.go'
    E 'receipt' -exempt 'proof receipt seal verification is proven by cmd\filedo\receipt_test.go'
    E 'wipe' '^wipe: '; E 'secure' '^secure: '; E 'unsecure' '^unsecure: '; E 'reveal' '^reveal: '
    E 'backup' '^backup: '; E 'restore' '^restore: '; E 'rehash' '^rehash: '
    E 'list' '^list: '; E 'sizes' '^sizes: '; E 'hash' '^hash: '
    E 'replace-text' '^replace-text: '; E 'text-info' '^text-info: '; E 'read-text' '^read-text: '; E 'write-text' '^write-text: '; E 'find-text' -exempt 'tree text search is proven by cmd\filedo\find_text_cmd_test.go'; E 'wait' '^wait: '; E 'run' '^run: '
    E 'query' '^query: discover the topics$'
    E 'query:system' '^query system: '; E 'query:cpu' '^query cpu: '; E 'query:firmware' '^query firmware: '; E 'query:processes' '^query processes: '; E 'query:memory' '^query memory: '
    E 'query:drives' '^query drives: '; E 'query:devices' '^query devices: '; E 'query:git' '^query git: '
    E 'query:vm' '^query vm: '; E 'vm' '^vm stop: '; E 'power' '^power status: '
    E 'query:past' -exempt 'answers only where the FileDO service keeps history; proven by cmd\filedo\query_past_windows_test.go'
    E 'query:certificates' '^query certificates: '; E 'query:path' '^query path: '; E 'query:env' '^query env: '; E 'query:apps' '^query apps: '; E 'query:registry' '^query registry: '
    E 'query:services' '^query services: '; E 'query:tasks' '^query tasks: '; E 'query:events' '^query events: '; E 'task' '^task (show|register): '
    E 'from' '^batch: '; E 'hist' '^history: hist'; E 'help' '^help: '
    E 'probe' '^probe: yes' -tier 2; E 'recover' '^recover: ' -tier 2
    E 'network' '^network: ' -optional
    E 'fdsec:info' '^fdsec: info$'; E 'fdsec:verify' '^fdsec: verify$'
    E 'fdsec:list' '^fdsec: list$'; E 'fdsec:extract' '^fdsec: extract$'
    E 'fdsec:register' -exempt 'writes the Explorer registration for this user; proven by its own tests (fdsec_register_*_test.go)'
    E 'fdsec:unregister' -exempt 'the same registration, removed; proven by the same tests'
    E 'ui' -exempt 'the shell window; filedo_win.exe --selftest proves it'
    E 'dm' -exempt 'the Disk Manager window; filedo_win.exe --selftest proves it'
    E 'vd:new' '^vd: new 64M$'; E 'vd:info' '^vd: info$'; E 'vd:verify' '^vd: verify$'; E 'vd:export' '^vd: export raw$'
    E 'vd:list' '^vd: list shows it$'; E 'vd:status' '^vd: status$'; E 'vd:add' '^vd: add a name$'; E 'vd:forget' '^vd: forget the name$'
    E 'vd:destroy' '^vd: destroy$' -tier 2
    E 'vd:mount' '^mount: ' -tier 2; E 'vd:unmount' '^unmount: ' -tier 2; E 'vd:save' '^ram: save to the file$' -tier 2
    E 'vd:format' '^vd: format ' -tier 2
    E 'vd:chkdsk' '^vd: chkdsk scan$' -tier 2
    E 'prune' '^prune: '; E 'split' '^split: '; E 'combine' '^combine: '; E 'exists' '^exists: '; E 'tempdir' '^tempdir: '; E 'assistant' '^assistant: '; E 'eject' '^eject: '
    E 'can' '^can: '; E 'copies' '^copies: '; E 'mcp' '^mcp: '; E 'probe-port' '^probe-port: '; E 'ping' '^ping: '; E 'fetch' '^fetch: '; E 'data' '^data: '
    E 'checkup' '^device: checkup, full$' -tier 2; E 'vd:autorepair' '^vd: autorepair status$'
    E 'vd:compact' -batch 'compact'; E 'vd:grow' -batch 'grow'; E 'vd:seal' -batch 'seal'; E 'vd:clone' -batch 'clone'; E 'vd:pass' -batch 'pass'
    E 'vd:auto' -exempt 'installs the logon task: it changes the machine'
    E 'vd:stop' -exempt 'stops the block server that every mounted disk of this machine depends on'
    # The FMS share verbs (SP-0121) talk to the Fast Media Sorter for Windows worker, which a test machine
    # does not have installed; they are proven by the client and CLI tests (fmsworker, cmd\filedo) and by the
    # joint manual kit of SP-0121 stage S4, not by this run.
    E 'vd:share' -exempt 'offers the disk to the Fast Media Sorter for Windows worker, which must be installed and running; proven by the client and CLI tests and the SP-0121 manual kit'
    E 'vd:open' -exempt 'asks that worker to mount the disk (an elevated session of its own); proven by the same'
    E 'vd:close' -exempt 'asks that worker to close the disk and drain its transfers; proven by the same'
    E 'vd:autostart' -exempt 'stores a credential in that worker''s protected store: it changes the machine'
    # Partition disks (SP-0148). `vd disks` reads every disk with access 0 and changes nothing, so it runs
    # in tier 1. Creating, imaging and adopting a partition change a disk's partition table or read a raw
    # partition: they run only on a disposable VHDX in the elevated tier (tests\prove-partition-disks.ps1)
    # and never on a disk of this machine.
    E 'vd:disks' '^vd: disks$'
    E 'vd:run' -exempt 'scoped mount-and-run lifecycle is proven by cmd\filedo\vdisk_run_test.go'
    E 'vd:guard' -exempt 'shutdown guard registration is proven by cmd\filedo\vdisk_guard_test.go'
    E 'vd:register' -exempt 'writes the .fdd Explorer association; proven by cmd\filedo\vdisk_register_windows_test.go'
    E 'vd:unregister' -exempt 'removes the .fdd Explorer association; proven by cmd\filedo\vdisk_register_windows_test.go'
    E 'vd:image' -exempt 'copies a partition disk to a file: needs a partition, made only on a disposable VHDX by tests\prove-partition-disks.ps1 (elevated)'
    E 'vd:adopt' -exempt 'registers a FileDO partition found on a disk: proven on a disposable VHDX by tests\prove-partition-disks.ps1 (elevated)'
)

function Get-HelpVerbs([string]$helpText) {
    $keys = [System.Collections.Generic.List[string]]::new()
    $block = { param($title) if ($helpText -match "(?s)$title\r?\n(.*?)\r?\n\s*\r?\n") { $Matches[1] -split "`r?`n" } else { @() } }
    foreach ($line in (& $block 'MAIN OPERATIONS:')) { if ($line -match '^\s{2}([a-z][a-z-]*)\s+\S') { if ($Matches[1] -ne 'vd') { $keys.Add($Matches[1]) } } }
    foreach ($line in (& $block 'COPY MODES:')) { if ($line -match '^\s{2}([a-z]+)\s{2,}\S') { $keys.Add($Matches[1]) } }
    if ($helpText -match '(?s)Virtual disks:.*?\((new,.*?)\)') { foreach ($v in ($Matches[1] -split '[,\s]+' | Where-Object { $_ })) { $keys.Add("vd:$v") } }
    $keys | Select-Object -Unique
}
function Test-Coverage([string]$helpText, [bool]$mountRan) {
    $problems = [System.Collections.Generic.List[string]]::new()
    $names = @($script:Rows | ForEach-Object Name)
    $batchTokens = @()
    $listFile = Join-Path $PSScriptRoot 'vd_batch.lst'
    if (Test-Path $listFile) {
        $batchTokens = @((Read-ScratchText $listFile) -split "`r?`n" | Where-Object { $_.Trim() -and $_.TrimStart()[0] -ne '#' } | ForEach-Object { $_ -split '\s+' } | Select-Object -Unique)
    }
    $batchRan = [bool](@($names | Where-Object { $_ -match '^vd: every verb' }).Count)
    $done = 0; $exempt = [System.Collections.Generic.List[string]]::new(); $notRun = [System.Collections.Generic.List[string]]::new()
    foreach ($e in $Inventory) {
        if ($e.Exempt) { $exempt.Add($e.Key); continue }
        if ($e.Tier -eq '2' -and -not $mountRan) { $notRun.Add($e.Key); continue }
        $hit = if ($e.Batch) { $batchRan -and ($batchTokens -contains $e.Batch) } else { [bool](@($names | Where-Object { $_ -match $e.Step }).Count) }
        if ($hit) { $done++ } elseif ($e.Optional) { $notRun.Add($e.Key) } else { $problems.Add("'$($e.Key)' was not exercised - no step matches $(if ($e.Batch) { "a '$($e.Batch)' line of vd_batch.lst" } else { $e.Step })") }
    }
    $keys = @($Inventory | ForEach-Object Key)
    foreach ($v in (Get-HelpVerbs $helpText)) {
        if ($keys -notcontains $v) { $problems.Add("the help lists '$v' but the operations run has no entry for it - add a step, or an exemption with its reason, to the inventory in tests\prove-operations.ps1") }
    }
    [pscustomobject]@{ Problems = @($problems); Done = $done; Exempt = @($exempt); NotRun = @($notRun); Total = $Inventory.Count }
}

# ---- the baseline: the last passing runs of this machine --------------------------------------------

function Get-Median([double[]]$v) {
    if (-not @($v).Count) { return 0.0 }
    $s = @($v | Sort-Object); $m = [int][math]::Floor($s.Count / 2)
    if ($s.Count % 2) { $s[$m] } else { ($s[$m - 1] + $s[$m]) / 2 }
}
function Get-Baseline {
    $root = $EvidenceRoot
    $docs = [System.Collections.Generic.List[object]]::new()
    if (Test-Path $root) {
        foreach ($d in Get-ScratchListing $root 'ops-*') {
            if ($d -eq $script:OutDir) { continue }
            $t = Join-Path $d 'timings.json'
            if (-not (Test-Path $t)) { continue }
            try { $j = Read-ScratchText $t | ConvertFrom-Json } catch { continue }
            if ($j.PSObject.Properties['schema'] -and $j.schema -ge 2 -and $j.pass -eq $true -and $j.machine -eq $env:COMPUTERNAME) { $docs.Add($j) }
        }
    }
    $use = @()
    foreach ($j in @($docs | Sort-Object { [datetime]$_.at } -Descending)) {
        $use += $j
        if ($j.PSObject.Properties['rebaseline'] -and $j.rebaseline) { break }
        if ($use.Count -ge 8) { break }
    }
    $samples = @{}; $lastSig = @{}; $lastAt = @{}; $latestByTier = @{}
    foreach ($j in $use) {   # newest first
        foreach ($s in @($j.steps)) {
            $n = [string]$s.name
            if ($s.ms -gt 0) { if (-not $samples.ContainsKey($n)) { $samples[$n] = [System.Collections.Generic.List[double]]::new() }; $samples[$n].Add([double]$s.ms) }
            if (-not $lastSig.ContainsKey($n)) { $lastSig[$n] = [string]$s.sig; $lastAt[$n] = [datetime]$j.at }
            if (-not $latestByTier.ContainsKey([string]$s.tier)) { $latestByTier[[string]$s.tier] = $j }
        }
    }
    [pscustomobject]@{ Runs = @($use); Samples = $samples; LastSig = $lastSig; LastAt = $lastAt; LatestByTier = $latestByTier }
}

# Speed against the baseline medians. Hard, in the load section only: a step that normally runs 1.5 s or
# more at 1.5x its median and 500 ms more, a shorter one at twice and 300 ms (a short step is noisier),
# and the process start-up figure at twice and 20 ms. Warn: a load step at 1.25x and 250 ms, any other
# step at twice its median and 150 ms more (500 ms in tier 2, whose disks vary more), and a median step
# ratio of 1.5 over tier 1.
function Get-SpeedFindings($rows, $base, [int]$longMs = 1500) {
    $hard = [System.Collections.Generic.List[string]]::new(); $warn = [System.Collections.Generic.List[string]]::new()
    $ratios = [System.Collections.Generic.List[double]]::new()
    foreach ($row in $rows) {
        if ($row.Ms -le 0 -or -not $base.Samples.ContainsKey($row.Name) -or $base.Samples[$row.Name].Count -lt 3) { continue }
        $med = Get-Median $base.Samples[$row.Name].ToArray()
        if ($med -le 0) { continue }
        $ratio = $row.Ms / $med
        if ($row.Tier -eq '1') { $ratios.Add($ratio) }
        $line = '{0}: {1} ms, the median of the last {2} runs is {3:N0} ms ({4:N1}x)' -f $row.Name, $row.Ms, $base.Samples[$row.Name].Count, $med, $ratio
        if ($row.Name -like 'startup:*') { if ($ratio -ge 2 -and ($row.Ms - $med) -ge 20) { $hard.Add($line) } }
        elseif ($row.Tier -eq 'load') {
            $long = $med -ge $longMs
            if ($ratio -ge $(if ($long) { 1.5 } else { 2.0 }) -and ($row.Ms - $med) -ge $(if ($long) { 500 } else { 300 })) { $hard.Add($line) }
            elseif ($ratio -ge 1.25 -and ($row.Ms - $med) -ge 250) { $warn.Add($line) }
        }
        elseif ($ratio -ge 2 -and ($row.Ms - $med) -ge $(if ($row.Tier -eq '2') { 500 } else { 150 })) { $warn.Add($line) }
    }
    $mr = if ($ratios.Count -ge 20) { Get-Median $ratios.ToArray() } else { $null }
    if ($null -ne $mr -and $mr -ge 1.5) { $warn.Add(('tier 1 as a whole: the median step is {0:N1}x its baseline over {1} steps (machine noise, or everything got slower - see the start-up figure)' -f $mr, $ratios.Count)) }
    [pscustomobject]@{ Hard = @($hard); Warn = @($warn); MedianRatio = $mr; Steps = $ratios.Count }
}

# What changed against the baseline in what the run does: steps that vanished, steps that are new, and
# steps whose exit code, verdict or counts are no longer what they were.
function Get-FunctionFindings($rows, $base, [string[]]$tiersRan) {
    $vanished = [System.Collections.Generic.List[string]]::new(); $added = [System.Collections.Generic.List[string]]::new(); $changed = [System.Collections.Generic.List[string]]::new()
    $have = @{}; foreach ($row in $rows) { $have[$row.Name] = $row }
    foreach ($t in $tiersRan) {
        if (-not $base.LatestByTier.ContainsKey($t)) { continue }
        foreach ($s in @($base.LatestByTier[$t].steps)) {
            if ([string]$s.tier -ne $t -or $have.ContainsKey([string]$s.name)) { continue }
            $skipped = $false; foreach ($p in $script:SkippedPrefix) { if ([string]$s.name -like "$p*") { $skipped = $true } }
            if (-not $skipped) { $vanished.Add("$($s.name) (in the passing run of $([datetime]$base.LatestByTier[$t].at))") }
        }
    }
    foreach ($row in $rows) {
        if (-not $base.LastSig.ContainsKey($row.Name)) { if ($base.Runs.Count) { $added.Add($row.Name) }; continue }
        $was = $base.LastSig[$row.Name]
        if ($row.Sig -and $was -and (Get-StableSig $row.Sig) -ne (Get-StableSig $was)) { $changed.Add("$($row.Name): was [$was], now [$($row.Sig)] (baseline of $($base.LastAt[$row.Name]))") }
    }
    [pscustomobject]@{ Vanished = @($vanished); Added = @($added); Changed = @($changed) }
}

# ---- the run ------------------------------------------------------------------------------------

$helpText = ''
$base = $null
$tier1Repeated = $false
try {
    New-ScratchFolder $OutDir, $Work
    $script:EmptyFile = Join-Path $OutDir 'empty-stdin.txt'
    Write-ScratchText $script:EmptyFile ''
    if (-not (Test-Path -LiteralPath $Exe)) { Done 2 'COULD NOT VERIFY' "no filedo at $Exe - run .\build.ps1 first" }
    $helpText = (& $Exe '-?' 2>&1 | Out-String)
    if (-not $Version) { if ($helpText -match 'FileDO v(\d{10})') { $Version = $Matches[1] } }

    if ($MountTierOnly) {
        if (-not (Test-Elevated)) { Done 2 'COULD NOT VERIFY' 'the mount tier needs an elevated console' }
        Invoke-Tier2
    } else {
        $base = Get-Baseline
        Write-Host "operations-run: $Exe (version $Version), evidence in $OutDir"
        Write-Host ("  baseline: {0} passing run(s) of this machine{1}" -f $base.Runs.Count, $(if ($base.Runs.Count -lt 3) { ' - the speed gates start at 3' } else { '' }))
        Invoke-Tier1
        Invoke-Load

        # A tripped speed gate is measured once more, the load section on fresh data: noise is added time, so
        # the best of two is the fair figure, and only a step that is slow both times counts as slow.
        $gated = @($script:Rows | Where-Object { $_.Tier -eq 'load' })
        if ($base.Runs.Count -ge 3 -and -not @($script:Rows | Where-Object { -not $_.Pass }).Count -and $gated.Count -and (Get-SpeedFindings $gated $base $Load.MinStepMs).Hard.Count) {
            Write-Host "`n== The speed gate tripped - the load section again on fresh data, the best of the two counts ==" -ForegroundColor Yellow
            $first = @($gated)
            $rest = @($script:Rows | Where-Object { $_.Tier -ne 'load' })
            $mainWork = $script:Work
            Remove-Scratch (Join-Path $mainWork 'load')
            $script:Rows.Clear(); $script:NameCount = @{}
            $script:Work = "$mainWork-r2"; New-ScratchFolder $script:Work
            Invoke-Load
            $second = @{}; foreach ($row in $script:Rows) { $second[$row.Name] = $row }
            $merged = foreach ($row in $first) {
                $again = $second[$row.Name]
                if (-not $again) { $row.Pass = $false; $row.Problems = @($row.Problems) + 'the step is absent from the second pass' }
                if ($again) {
                    $row.Note = ((@($row.Note, ('best of 2: {0} / {1} ms' -f $row.Ms, $again.Ms)) | Where-Object { $_ }) -join '  ')
                    $row.Ms = [math]::Min($row.Ms, $again.Ms)
                    if (-not $again.Pass) { $row.Pass = $false; $row.Problems = @($row.Problems) + @($again.Problems | ForEach-Object { "second pass: $_" }) }
                    if ($again.Sig -ne $row.Sig) { $row.Pass = $false; $row.Problems = @($row.Problems) + "the two passes disagree: [$($row.Sig)] against [$($again.Sig)]" }
                }
                $row
            }
            $script:Rows.Clear(); foreach ($row in (@($rest) + @($merged))) { $script:Rows.Add($row) }
            Remove-Scratch $script:Work; $script:Work = $mainWork
            $tier1Repeated = $true
        }

        if ($SkipMount) {
            $script:Skipped.Add('mount tier (-SkipMount): test, fill, clean, probe, recover, vault, ram and the size checks on a mounted disk were not run')
        } elseif (Test-Elevated) {
            Invoke-Tier2
        } else {
            Write-Host "`n== Tier 2: needs administrator rights - asking once (UAC) ==" -ForegroundColor Cyan
            $env:FILEDO_STATE_DIR = $null
            $result = Join-Path $OutDir 'mount-tier.json'
            $pwsh = Get-OwnHostPath
            $childArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $PSCommandPath, '-MountTierOnly', '-Exe', $Exe, '-Version', $Version,
                           '-OutDir', (Join-Path $OutDir 'mount'), '-RunId', $RunId, '-BudgetSeconds', $BudgetSeconds, '-ResultFile', $result)
            try {
                $child = Start-Process -FilePath $pwsh -ArgumentList (ConvertTo-ArgString $childArgs) -Verb RunAs -PassThru -WindowStyle Minimized
                if (-not $child.WaitForExit(20 * 60 * 1000)) { $child.Kill($true); $script:Unverified.Add('mount tier: the elevated run did not finish in 20 minutes') }
            } catch {
                $script:Unverified.Add("mount tier: the elevation was not granted ($($_.Exception.Message.Trim()))")
            }
            if (Test-Path $result) {
                $doc = Read-ScratchText $result | ConvertFrom-Json
                foreach ($row in @($doc.rows)) {
                    $row.Problems = @($row.Problems)
                    $script:Rows.Add($row); Write-RowLine $row
                }
                foreach ($u in @($doc.unverified)) { $script:Unverified.Add([string]$u) }
            } elseif (-not $script:Unverified.Count) {
                $script:Unverified.Add('mount tier: the elevated run left no result file')
            }
        }
    }
} catch {
    $script:Unverified.Add("unexpected error: $($_.Exception.Message) at line $($_.InvocationInfo.ScriptLineNumber)")
} finally {
    $env:FILEDO_STATE_DIR = $null
}

# ---- verdict, timings, the comparison with the baseline --------------------------------------------

$failed = @($script:Rows | Where-Object { -not $_.Pass })
if ($MountTierOnly) {
    $doc = [pscustomobject]@{ rows = @($script:Rows); unverified = @($script:Unverified) }
    Write-ScratchText $ResultFile ($doc | ConvertTo-Json -Depth 6) -Line
    if ($failed.Count -eq 0 -and -not $script:Unverified.Count) { Remove-Scratch $Work }
    exit ([int]($failed.Count -gt 0))
}

function Get-MsSum($rows) { $x = @($rows); if ($x.Count) { [int]($x | Measure-Object Ms -Sum).Sum } else { 0 } }
$timed = @($script:Rows | Where-Object { $_.Ms -gt 0 })
$total = Get-MsSum $timed
$tiersRan = @($script:Rows | ForEach-Object Tier | Select-Object -Unique)
$mountRan = $tiersRan -contains '2'
$compareProblems = [System.Collections.Generic.List[string]]::new()
$coverageProblems = [System.Collections.Generic.List[string]]::new()
$coverage = $null
if ($base) {
    $fn = Get-FunctionFindings @($script:Rows) $base $tiersRan
    $sp = Get-SpeedFindings $timed $base $Load.MinStepMs
    $coverage = Test-Coverage $helpText $mountRan
    Write-Host ''
    Write-Host ("operations-run: {0} steps, {1} ms of operation time, {2}" -f $script:Rows.Count, $total,
        $(if ($base.Runs.Count) { "baseline of $($base.Runs.Count) passing run(s), the newest from $(([datetime]$base.Runs[0].at).ToString('yyyy-MM-dd HH:mm'))" } else { 'no passing run to compare with yet - this one becomes the baseline' }))
    $loadRows = @($timed | Where-Object { $_.Tier -eq 'load' })
    if ($base.Runs.Count -and $loadRows.Count) {
        $runTotals = @($base.Runs | ForEach-Object { [double](@($_.steps | Where-Object { $_.tier -eq 'load' } | ForEach-Object { $_.ms }) | Measure-Object -Sum).Sum } | Where-Object { $_ -gt 0 })
        Write-Host ("  load section: {0} ms now{1}{2}" -f (Get-MsSum $loadRows),
            $(if ($runTotals.Count) { ', median {0:N0} ms over the baseline' -f (Get-Median $runTotals) } else { '' }),
            $(if ($null -ne $sp.MedianRatio) { ('; tier 1 median step {0:N2}x' -f $sp.MedianRatio) } else { '' }))
        # How comparable the figures are: the spread of each load step across the baseline runs.
        $cvs = @(foreach ($row in ($loadRows | Where-Object { $_.Name -notlike 'startup:*' -and $Load.ShortByNature -notcontains $_.Name })) {
            if ($base.Samples.ContainsKey($row.Name) -and $base.Samples[$row.Name].Count -ge 3) {
                $v = $base.Samples[$row.Name].ToArray(); $avg = ($v | Measure-Object -Average).Average
                if ($avg -gt 0) { [pscustomobject]@{ Name = $row.Name; Cv = [math]::Sqrt(@($v | ForEach-Object { ($_ - $avg) * ($_ - $avg) } | Measure-Object -Sum).Sum / ($v.Count - 1)) / $avg } }
            }
        })
        if ($cvs.Count) {
            $worst = $cvs | Sort-Object Cv -Descending | Select-Object -First 1
            Write-Host ('  spread of the load steps over the baseline: median {0:P0}, worst {1:P0} ({2})' -f (Get-Median @($cvs | ForEach-Object Cv)), $worst.Cv, $worst.Name)
        }
        $short = @($loadRows | Where-Object { $_.Ms -lt $Load.MinStepMs -and $_.Name -notlike 'startup:*' -and $Load.ShortByNature -notcontains $_.Name } | ForEach-Object { '{0} ({1} ms)' -f $_.Name, $_.Ms })
        if ($short.Count) { Write-Host ("  shorter than {0} ms, so too noisy to compare well - raise its size in the load plan: {1}" -f $Load.MinStepMs, ($short -join '; ')) -ForegroundColor Yellow }
    }
    foreach ($s in $fn.Vanished) { $compareProblems.Add("a step that used to run is gone: $s") }
    foreach ($s in $fn.Changed) { $compareProblems.Add("behaviour changed: $s") }
    if ($base.Runs.Count -ge 3) { foreach ($s in $sp.Hard) { $compareProblems.Add("slower: $s") } }
    foreach ($s in $coverage.Problems) { $coverageProblems.Add($s) }
    if ($fn.Added.Count) {
        $shown = @($fn.Added | Select-Object -First 4) -join '; '
        Write-Host ("  {0} new step(s), no baseline for them yet: {1}{2}" -f $fn.Added.Count, $shown, $(if ($fn.Added.Count -gt 4) { '; ..' } else { '' })) -ForegroundColor DarkGray
    }
    foreach ($s in $sp.Warn) { Write-Host "  slower than usual (advisory): $s" -ForegroundColor Yellow }
    Write-Host ("  coverage: {0} verbs in the inventory, {1} exercised, {2} exempt{3}" -f $coverage.Total, $coverage.Done, $coverage.Exempt.Count,
        $(if ($coverage.NotRun.Count) { ", $($coverage.NotRun.Count) not run here ($($coverage.NotRun -join ', '))" } else { '' }))
    if ($tier1Repeated) { Write-Host '  the speed gate tripped on the first pass; the figures above are the best of two passes' -ForegroundColor Yellow }
}
foreach ($s in $script:Skipped) { Write-Host "  skipped: $s" -ForegroundColor Yellow }
foreach ($u in $script:Unverified) { Write-Host "  could not verify: $u" -ForegroundColor Yellow }
$compareFailed = $compareProblems.Count -gt 0 -and -not $Rebaseline
$coverageFailed = $coverageProblems.Count -gt 0   # no -Rebaseline waives an unexercised verb
foreach ($s in $coverageProblems) { Write-Host "  FAIL: coverage: $s" -ForegroundColor Red }
foreach ($s in $compareProblems) { Write-Host "  $(if ($Rebaseline) { 'accepted by -Rebaseline' } else { 'FAIL' }): $s" -ForegroundColor $(if ($Rebaseline) { 'Yellow' } else { 'Red' }) }

$passed = ($failed.Count -eq 0 -and -not $script:Unverified.Count -and -not $compareFailed -and -not $coverageFailed)
$tierMs = { param($t) Get-MsSum @($timed | Where-Object { $_.Tier -eq $t }) }
[pscustomobject]@{
    schema = 2; version = $Version; at = (Get-Date).ToUniversalTime().ToString('o'); machine = $env:COMPUTERNAME
    pass = $passed; rebaseline = $Rebaseline.IsPresent; tiers = $tiersRan
    totals = [pscustomobject]@{ tier1Ms = (& $tierMs '1'); loadMs = (& $tierMs 'load'); tier2Ms = (& $tierMs '2'); totalMs = [int]$total }
    steps = @($script:Rows | ForEach-Object { [pscustomobject]@{ name = $_.Name; tier = $_.Tier; ms = $_.Ms; mbps = $_.MBps; code = $_.Code; verdict = $_.Verdict; sig = $_.Sig } })
} | ConvertTo-Json -Depth 6 | ForEach-Object { Write-ScratchText (Join-Path $OutDir 'timings.json') $_ -Line }

try {
    $binRemoved = Clear-OwnRecycleBinItems @($Work, "$Work-mount")
    Write-Host "  recycle bin: removed $binRemoved item(s) this run left there"
} catch { Write-Host "  recycle bin: not cleared ($($_.Exception.Message))" -ForegroundColor Yellow }
if ($failed.Count -eq 0 -and -not $script:Unverified.Count) { Remove-Scratch $Work }   # a finding of the comparison leaves nothing to inspect there
if ($passed) {
    # Private evidence is kept for the last dozen runs only.
    $old = @(if (Test-Path -LiteralPath $EvidenceRoot) { Get-ScratchListing $EvidenceRoot 'ops-*' -Newest | Select-Object -Skip 12 })
    foreach ($d in $old) { if ($d -ne $OutDir) { try { Remove-ScratchItem $d -IgnoreErrors } catch { } } }
} elseif (Test-Path -LiteralPath $Work) {
    Write-Host "  scratch data kept: $Work"
}
if ($failed.Count) { Done 1 'FAIL' "$($failed.Count) of $($script:Rows.Count) step(s): $((@($failed | ForEach-Object Name) | Select-Object -First 6) -join '; ')" }
if ($coverageFailed) { Done 1 'FAIL' "coverage: $($coverageProblems.Count) verb(s) without a step - a new verb needs one (or a reasoned exemption) in the inventory of tests\prove-operations.ps1" }
if ($compareFailed) { Done 1 'FAIL' "against the baseline: $($compareProblems.Count) finding(s) - fix them, or accept an intended change with -Rebaseline" }
if ($script:Unverified.Count) { Done 2 'COULD NOT VERIFY' ($script:Unverified -join '; ') }
Done 0 'PASS'
