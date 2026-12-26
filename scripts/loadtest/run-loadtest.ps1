#Requires -Version 5.1
<#
.SYNOPSIS
  Runs a bounded, non-destructive long-duration FileDO load test against harness-owned synthetic data.

.DESCRIPTION
  Portable harness compatible with Windows PowerShell 5.1 and PowerShell 7.
  Exercises only allow-listed non-destructive FileDO CLI operations inside a
  marked synthetic working folder, isolates FileDO CLI state via FILEDO_STATE_DIR
  and desktop app-data via FILEDO_APP_DATA_DIR (plus companion overrides),
  records every operation to events.jsonl, samples process/system memory and
  disk growth to memory.csv, and writes summary.json plus report.txt even when
  stopped via Ctrl+C, stop file, or free-disk guardrail.

  Exit codes:
    0  completed cleanly (or stopped cleanly by user/stop-file) with zero operation failures
    1  completed with one or more failed operations, or harness runtime error
    2  refused unsafe target/workload or missing prerequisite (nothing destructive ran)
  Verified by: tests/test-loadtest.ps1
#>
[CmdletBinding()]
param(
    [double]$DurationHours = 4,
    [double]$DurationMinutes = 0,
    [int]$DurationSeconds = 0,
    [int]$MaxCycles = 0,
    [ValidateSet('smoke', 'standard', 'heavy')]
    [string]$Profile = 'standard',
    [string[]]$Targets = @('all'),
    [string]$WorkloadFile = '',
    [string]$Exe = '',
    [string]$WinExe = '',
    [string]$CommanderExe = '',
    [switch]$IncludeInteractiveGui,
    [string]$WorkDir = '',
    [string]$OutDir = '',
    [string]$Label = '',
    [string]$StopFile = '',
    [int]$SampleIntervalSeconds = 0,
    [int]$CyclePauseSeconds = -1,
    [int]$MinFreeDiskMB = 0,
    [int]$OpTimeoutSeconds = 300,
    [switch]$AllowNonTempWorkDir,
    [switch]$KeepWorkData
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$script:OwnerMarkerName = '.filedo-loadtest-owned'
$script:InvariantCulture = [System.Globalization.CultureInfo]::InvariantCulture

# The shared FileDO wrapper exists only in a repository checkout; the portable package stays native.
$filedoHelper = Join-Path (Split-Path $PSScriptRoot -Parent) 'filedo-cli.ps1'
if ((Test-Path -LiteralPath (Join-Path $PSScriptRoot '..\..\go.mod')) -and (Test-Path -LiteralPath $filedoHelper)) { . $filedoHelper }

function New-LtDirectory([string]$Path) {
    if (Test-Path Function:\New-FileDoDirectory) { New-FileDoDirectory -Path $Path; return }
    [System.IO.Directory]::CreateDirectory($Path) | Out-Null
}

function Copy-LtFile([string]$Source, [string]$Destination) {
    if (Test-Path Function:\Copy-FileDoItem) { Copy-FileDoItem -Source $Source -Destination $Destination -Replace; return }
    Copy-Item -LiteralPath $Source -Destination $Destination -Force
}

function Remove-LtItem([string]$Path, [switch]$IgnoreErrors) {
    if (Test-Path Function:\Remove-FileDoItem) { Remove-FileDoItem -Path $Path -Permanent -IgnoreErrors:$IgnoreErrors; return }
    $action = if ($IgnoreErrors) { 'SilentlyContinue' } else { 'Stop' }
    Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction $action
}

function Write-Utf8File([string]$Path, [string]$Text) {
    $parent = Split-Path -Path $Path -Parent
    if ($parent -and -not (Test-Path -LiteralPath $parent)) {
        New-LtDirectory $parent
    }
    [System.IO.File]::WriteAllText($Path, $Text, $script:Utf8NoBom)
}

function Append-Utf8Line([string]$Path, [string]$Line) {
    [System.IO.File]::AppendAllText($Path, ($Line + [Environment]::NewLine), $script:Utf8NoBom)
}

function Refuse-Run([string]$Reason) {
    Write-Host "loadtest: REFUSED - $Reason" -ForegroundColor Yellow
    exit 2
}

function Format-WinArg([string]$Arg) {
    if ($null -eq $Arg -or $Arg.Length -eq 0) {
        return '""'
    }
    if ($Arg -notmatch '[\s"]') {
        return $Arg
    }
    $sb = New-Object System.Text.StringBuilder
    [void]$sb.Append('"')
    $backslashes = 0
    for ($i = 0; $i -lt $Arg.Length; $i++) {
        $ch = $Arg[$i]
        if ($ch -eq '\') {
            $backslashes++
        } elseif ($ch -eq '"') {
            if ($backslashes -gt 0) {
                [void]$sb.Append('\', ($backslashes * 2))
                $backslashes = 0
            }
            [void]$sb.Append('\"')
        } else {
            if ($backslashes -gt 0) {
                [void]$sb.Append('\', $backslashes)
                $backslashes = 0
            }
            [void]$sb.Append($ch)
        }
    }
    if ($backslashes -gt 0) {
        [void]$sb.Append('\', ($backslashes * 2))
    }
    [void]$sb.Append('"')
    return $sb.ToString()
}

function Test-ReparseInPath([string]$FullPath) {
    $cur = $FullPath
    while ($cur) {
        if (Test-Path -LiteralPath $cur) {
            try {
                $item = Get-Item -LiteralPath $cur -Force -ErrorAction Stop
                if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
                    return $cur
                }
            } catch {
                return $cur
            }
        }
        $parent = Split-Path -Path $cur -Parent
        if (-not $parent -or $parent -eq $cur) {
            break
        }
        $cur = $parent
    }
    return $null
}

function Assert-SafeWorkDir([string]$Candidate, [bool]$AllowNonTemp) {
    if ([string]::IsNullOrWhiteSpace($Candidate)) {
        Refuse-Run 'WorkDir is empty.'
    }
    if ($Candidate.StartsWith('\\')) {
        Refuse-Run "Network/UNC path is not allowed as WorkDir: $Candidate"
    }
    try {
        $full = [System.IO.Path]::GetFullPath($Candidate).TrimEnd('\')
    } catch {
        Refuse-Run "WorkDir is not a valid local path: $Candidate"
    }
    if ($full -match '^[A-Za-z]:$') {
        Refuse-Run "Drive root is not allowed as WorkDir: $full\"
    }
    if (-not ($full -match '^[A-Za-z]:\\')) {
        Refuse-Run "WorkDir must be a local drive path: $full"
    }
    $root = [System.IO.Path]::GetPathRoot($full).TrimEnd('\')
    if ($full.Equals($root, [System.StringComparison]::OrdinalIgnoreCase)) {
        Refuse-Run "Drive root is not allowed as WorkDir: $full\"
    }

    $blockedExact = New-Object System.Collections.Generic.List[string]
    foreach ($envPath in @($env:SystemRoot, $env:ProgramFiles, ${env:ProgramFiles(x86)}, $env:ProgramData, $env:USERPROFILE)) {
        if ($envPath) {
            $blockedExact.Add([System.IO.Path]::GetFullPath($envPath).TrimEnd('\'))
        }
    }
    foreach ($b in $blockedExact) {
        if ($full.Equals($b, [System.StringComparison]::OrdinalIgnoreCase)) {
            Refuse-Run "System or profile root is not allowed as WorkDir: $full"
        }
    }
    foreach ($sysSub in @($env:SystemRoot, $env:ProgramFiles, ${env:ProgramFiles(x86)})) {
        if ($sysSub) {
            $prefix = [System.IO.Path]::GetFullPath($sysSub).TrimEnd('\') + '\'
            if (($full + '\').StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)) {
                Refuse-Run "WorkDir inside system/program folder is not allowed: $full"
            }
        }
    }

    $reparse = Test-ReparseInPath -FullPath $full
    if ($reparse) {
        Refuse-Run "Path contains a symlink/junction/reparse point: $reparse"
    }

    $tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    $isUnderTemp = ($full + '\').StartsWith($tempRoot, [System.StringComparison]::OrdinalIgnoreCase) -and -not ($full + '\').Equals($tempRoot, [System.StringComparison]::OrdinalIgnoreCase)
    if (-not $isUnderTemp) {
        if (-not $AllowNonTemp) {
            Refuse-Run "WorkDir '$full' is outside %TEMP% ($tempRoot). Use default %TEMP% or pass -AllowNonTempWorkDir for an empty scratch folder."
        }
        if (Test-Path -LiteralPath $full) {
            $markerPath = Join-Path $full $script:OwnerMarkerName
            $existing = @(Get-ChildItem -LiteralPath $full -Force -ErrorAction SilentlyContinue)
            if ($existing.Count -gt 0 -and -not (Test-Path -LiteralPath $markerPath)) {
                Refuse-Run "Non-temp WorkDir '$full' is not empty and lacks ownership marker '$script:OwnerMarkerName'."
            }
        }
    } else {
        if (Test-Path -LiteralPath $full) {
            $markerPath = Join-Path $full $script:OwnerMarkerName
            $existing = @(Get-ChildItem -LiteralPath $full -Force -ErrorAction SilentlyContinue)
            if ($existing.Count -gt 0 -and -not (Test-Path -LiteralPath $markerPath)) {
                Refuse-Run "Existing %TEMP% WorkDir '$full' is not empty and lacks ownership marker '$script:OwnerMarkerName'."
            }
        }
    }
    return $full
}

function Remove-OwnedDir([string]$BaseWorkDir, [string]$SubPath) {
    if (-not (Test-Path -LiteralPath $SubPath)) {
        return
    }
    $markerPath = Join-Path $BaseWorkDir $script:OwnerMarkerName
    if (-not (Test-Path -LiteralPath $markerPath)) {
        throw "Refusing to delete without ownership marker in $BaseWorkDir"
    }
    $fullBase = [System.IO.Path]::GetFullPath($BaseWorkDir).TrimEnd('\')
    $fullSub = [System.IO.Path]::GetFullPath($SubPath).TrimEnd('\')
    $basePrefix = $fullBase + '\'
    if (-not $fullSub.Equals($fullBase, [System.StringComparison]::OrdinalIgnoreCase) -and -not ($fullSub + '\').StartsWith($basePrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
        throw "Refusing to delete path outside owned WorkDir: $fullSub"
    }
    $reparse = Test-ReparseInPath -FullPath $fullSub
    if ($reparse) {
        throw "Refusing to delete reparse path: $reparse"
    }
    Remove-LtItem $fullSub
}

function Test-SafeOperationList($Operations, [string[]]$AllowedVerbs, [hashtable]$Forbidden, [string]$ScopeLabel) {
    $allowed = @{}
    foreach ($v in @($AllowedVerbs)) {
        $allowed[[string]$v] = $true
    }
    foreach ($op in @($Operations)) {
        $verb = [string]$op.verb
        if (-not $allowed.ContainsKey($verb)) {
            Refuse-Run "Workload operation '$($op.name)' ($ScopeLabel) uses non-allow-listed verb '$verb'."
        }
        foreach ($arg in @($op.args)) {
            $tok = ([string]$arg).ToLowerInvariant()
            if ($Forbidden.ContainsKey($tok)) {
                Refuse-Run "Workload operation '$($op.name)' ($ScopeLabel) contains forbidden token '$arg'."
            }
        }
    }
}

function Assert-SafeWorkload($Workload) {
    if ($null -eq $Workload -or ($Workload.schemaVersion -ne 1 -and $Workload.schemaVersion -ne 2)) {
        Refuse-Run 'Unsupported or missing workload schemaVersion (expected 1 or 2).'
    }
    $forbidden = @{}
    foreach ($t in @($Workload.forbiddenTokens)) {
        $forbidden[([string]$t).ToLowerInvariant()] = $true
    }
    if ($null -ne $Workload.PSObject.Properties['operations'] -and $null -ne $Workload.operations) {
        Test-SafeOperationList -Operations @($Workload.operations) -AllowedVerbs @($Workload.allowedVerbs) -Forbidden $forbidden -ScopeLabel 'cli'
    }
    if ($Workload.schemaVersion -eq 2 -and $null -ne $Workload.PSObject.Properties['targets'] -and $null -ne $Workload.targets) {
        foreach ($tProp in $Workload.targets.PSObject.Properties) {
            $tName = [string]$tProp.Name
            $tObj = $tProp.Value
            if ($null -eq $tObj) { continue }
            $hasOps = ($null -ne $tObj.PSObject.Properties['operations'] -and $null -ne $tObj.operations -and (@($tObj.operations)).Count -gt 0)
            if ($hasOps) {
                $tAllowed = if ($null -ne $tObj.PSObject.Properties['allowedVerbs'] -and $null -ne $tObj.allowedVerbs) {
                    @($tObj.allowedVerbs)
                } else {
                    @($Workload.allowedVerbs)
                }
                Test-SafeOperationList -Operations @($tObj.operations) -AllowedVerbs $tAllowed -Forbidden $forbidden -ScopeLabel $tName
            }
        }
    }
}

$script:KnownTargets = @('cli', 'win', 'commander')
$script:TargetExeNames = @{
    cli       = 'filedo.exe'
    win       = 'filedo_win.exe'
    commander = 'filedo_commander.exe'
}

function Resolve-RequestedTargets([string[]]$RawTargets) {
    $parsed = New-Object System.Collections.Generic.List[string]
    foreach ($entry in @($RawTargets)) {
        if ($null -eq $entry) { continue }
        foreach ($part in ($entry -split ',')) {
            $tok = $part.Trim().ToLowerInvariant()
            if ($tok.Length -eq 0) { continue }
            if ($tok -ne 'all' -and ($script:KnownTargets -notcontains $tok)) {
                Refuse-Run "Unknown target '$tok'. Allowed values: cli, win, commander, all."
            }
            if (-not $parsed.Contains($tok)) {
                $parsed.Add($tok)
            }
        }
    }
    if ($parsed.Count -eq 0) {
        Refuse-Run 'Targets list is empty. Allowed values: cli, win, commander, all.'
    }
    if ($parsed.Contains('all')) {
        return [ordered]@{
            requested = [string[]]@($script:KnownTargets)
            isAll     = $true
        }
    }
    return [ordered]@{
        requested = [string[]]@($parsed.ToArray())
        isAll     = $false
    }
}

function Get-TargetOperations($Workload, [string]$TargetName) {
    if ($null -ne $Workload.PSObject.Properties['targets'] -and $null -ne $Workload.targets) {
        $tProp = $Workload.targets.PSObject.Properties[$TargetName]
        if ($null -ne $tProp -and $null -ne $tProp.Value) {
            $tObj = $tProp.Value
            if ($null -ne $tObj.PSObject.Properties['operations'] -and $null -ne $tObj.operations) {
                return @($tObj.operations)
            }
            if ($null -ne $tObj.PSObject.Properties['operationsFrom'] -and -not [string]::IsNullOrWhiteSpace([string]$tObj.operationsFrom)) {
                $refName = [string]$tObj.operationsFrom
                $refProp = $Workload.PSObject.Properties[$refName]
                if ($null -ne $refProp -and $null -ne $refProp.Value) {
                    return @($refProp.Value)
                }
            }
        }
    }
    if ($TargetName -eq 'cli' -and $null -ne $Workload.PSObject.Properties['operations'] -and $null -ne $Workload.operations) {
        return @($Workload.operations)
    }
    return @()
}

function Test-InteractiveDesktop {
    try {
        if (-not [Environment]::UserInteractive) { return $false }
        $sessId = [System.Diagnostics.Process]::GetCurrentProcess().SessionId
        return ($sessId -gt 0)
    } catch {
        return $false
    }
}

function Get-BinaryVersion([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path)) {
        return 'unknown'
    }
    try {
        # The shipped package has no filedo-cli.ps1 (FILEDO-1441): there the read is native.
        $vi = if (Test-Path Function:\Get-FileDoVersionInfo) { Get-FileDoVersionInfo -Path $Path }
        else { [System.Diagnostics.FileVersionInfo]::GetVersionInfo($Path) }
        if ($vi.ProductVersion) {
            return ($vi.ProductVersion -split '\+')[0].Trim()
        }
        if ($vi.FileVersion) {
            return $vi.FileVersion.Trim()
        }
    } catch { }
    return 'unknown'
}

function Get-OpFlag([object]$Op, [string]$PropName, [bool]$DefaultValue = $false) {
    $p = $Op.PSObject.Properties[$PropName]
    if ($null -ne $p -and $null -ne $p.Value) {
        return [bool]$p.Value
    }
    return $DefaultValue
}

function Get-OpString([object]$Op, [string]$PropName, [string]$DefaultValue = '') {
    $p = $Op.PSObject.Properties[$PropName]
    if ($null -ne $p -and $null -ne $p.Value) {
        return [string]$p.Value
    }
    return $DefaultValue
}

function Get-CommanderItems($ProfileObj, [string]$ProfileName) {
    if ($null -ne $ProfileObj -and $null -ne $ProfileObj.PSObject.Properties['commanderItems'] -and $null -ne $ProfileObj.commanderItems) {
        $v = [int]$ProfileObj.commanderItems
        if ($v -gt 0) { return $v }
    }
    switch ($ProfileName.ToLowerInvariant()) {
        'smoke'    { return 5000 }
        'standard' { return 50000 }
        'heavy'    { return 100000 }
        default    { return 5000 }
    }
}

function Resolve-OperationArgs([string[]]$RawArgs, [hashtable]$Tokens) {
    $resolved = New-Object System.Collections.Generic.List[string]
    foreach ($rawArg in @($RawArgs)) {
        $a = [string]$rawArg
        foreach ($key in $Tokens.Keys) {
            $a = $a.Replace([string]$key, [string]$Tokens[$key])
        }
        $resolved.Add($a)
    }
    return [string[]]@($resolved.ToArray())
}

# Summary counts and the first 3 FAIL lines of one selftest run. The log beside the exe is read
# whenever this run wrote it: a summary on stdout may carry no log path (FILEDO-0894).
function Resolve-SelftestSummary([string]$Stdout, [string]$ExeDir, [string]$LogName, $LogBackup) {
    $m = [regex]::Match($Stdout, 'selftest:\s*(\d+)\s+passed,\s*(\d+)\s+failed(?:\s*\(([^)]+)\))?')
    $parsedLog = ''
    if ($m.Success -and $m.Groups[3].Success) { $parsedLog = $m.Groups[3].Value.Trim() }
    $logText = ''
    if ($LogName) {
        $exeLog = Join-Path $ExeDir $LogName
        if (Test-Path -LiteralPath $exeLog) {
            $curWrite = (Get-Item -LiteralPath $exeLog).LastWriteTimeUtc
            $origEntry = @($LogBackup | Where-Object { $null -ne $_ -and ([string]$_.path).Equals([System.IO.Path]::GetFullPath($exeLog), [System.StringComparison]::OrdinalIgnoreCase) })
            if ($origEntry.Count -eq 0 -or -not $origEntry[0].existed -or $curWrite -gt $origEntry[0].origWrite) {
                try { $logText = [System.IO.File]::ReadAllText($exeLog) } catch { }
            }
        }
    }
    if (-not $m.Success -and $logText) {
        $logMatches = [regex]::Matches($logText, 'selftest:\s*(\d+)\s+passed,\s*(\d+)\s+failed')
        if ($logMatches.Count -gt 0) { $m = $logMatches[$logMatches.Count - 1] }
    }
    $lines = @()
    if ($logText) {
        $lines = @($logText -split "`r?`n")
    } elseif ($parsedLog -and (Test-Path -LiteralPath $parsedLog)) {
        $lines = @(Get-Content -LiteralPath $parsedLog -ErrorAction SilentlyContinue)
    }
    $failLines = @($lines | Where-Object { $_ -like 'FAIL *' } | Select-Object -First 3)
    return [pscustomobject]@{
        matched     = $m.Success
        passed      = if ($m.Success) { [int]$m.Groups[1].Value } else { 0 }
        failed      = if ($m.Success) { [int]$m.Groups[2].Value } else { 0 }
        parsedLog   = $parsedLog
        failSnippet = ($failLines -join ' | ')
    }
}

function Backup-SelftestLogs([string]$LogFileName, [string[]]$CandidateDirs, [string]$BackupDir) {
    $state = New-Object System.Collections.Generic.List[object]
    $seen = @{}
    New-LtDirectory $BackupDir
    foreach ($dir in @($CandidateDirs)) {
        if ([string]::IsNullOrWhiteSpace($dir)) { continue }
        $p = [System.IO.Path]::GetFullPath((Join-Path $dir $LogFileName))
        $key = $p.ToLowerInvariant()
        if ($seen.ContainsKey($key)) { continue }
        $seen[$key] = $true
        $existed = Test-Path -LiteralPath $p
        $backupPath = ''
        $origWrite = [datetime]::MinValue
        if ($existed) {
            $backupPath = Join-Path $BackupDir ([guid]::NewGuid().ToString('N') + '.log')
            Copy-LtFile $p $backupPath
            $origWrite = (Get-Item -LiteralPath $p).LastWriteTimeUtc
        }
        $state.Add([ordered]@{
            path        = $p
            logFileName = $LogFileName
            existed     = $existed
            backupPath  = $backupPath
            origWrite   = $origWrite
        })
    }
    return $state
}

function Restore-SelftestLogs($LogState, [string]$ExtraLogPath) {
    $seen = @{}
    $expectedLeaf = ''
    foreach ($entry in @($LogState)) {
        $p = [string]$entry.path
        $seen[$p.ToLowerInvariant()] = $true
        if (-not $expectedLeaf -and $null -ne $entry.logFileName) {
            $expectedLeaf = [string]$entry.logFileName
        }
        try {
            if ($entry.existed) {
                if ($entry.backupPath -and (Test-Path -LiteralPath $entry.backupPath)) {
                    Copy-LtFile $entry.backupPath $p
                    Remove-LtItem $entry.backupPath -IgnoreErrors
                }
            } elseif (Test-Path -LiteralPath $p) {
                Remove-LtItem $p -IgnoreErrors
            }
        } catch { }
    }
    if ($ExtraLogPath -and $expectedLeaf) {
        try {
            $fullExtra = [System.IO.Path]::GetFullPath($ExtraLogPath)
            $leaf = [System.IO.Path]::GetFileName($fullExtra)
            if ($leaf.Equals($expectedLeaf, [System.StringComparison]::OrdinalIgnoreCase) -and
                -not $seen.ContainsKey($fullExtra.ToLowerInvariant()) -and
                (Test-Path -LiteralPath $fullExtra)) {
                Remove-LtItem $fullExtra -IgnoreErrors
            }
        } catch { }
    }
}

function Test-SelftestLogChanged($Entry) {
    if ($null -eq $Entry) { return $false }
    $p = [string]$Entry.path
    if (-not $p -or -not (Test-Path -LiteralPath $p)) { return $false }
    if (-not [bool]$Entry.existed) { return $true }
    try {
        $curInfo = New-Object System.IO.FileInfo($p)
        if ($curInfo.LastWriteTimeUtc -gt $Entry.origWrite) {
            return $true
        }
        if ($Entry.backupPath -and (Test-Path -LiteralPath $Entry.backupPath)) {
            $bakInfo = New-Object System.IO.FileInfo([string]$Entry.backupPath)
            if ($curInfo.Length -ne $bakInfo.Length) {
                return $true
            }
            $curBytes = [System.IO.File]::ReadAllBytes($p)
            $bakBytes = [System.IO.File]::ReadAllBytes([string]$Entry.backupPath)
            if ($curBytes.Length -ne $bakBytes.Length) {
                return $true
            }
            for ($i = 0; $i -lt $curBytes.Length; $i++) {
                if ($curBytes[$i] -ne $bakBytes[$i]) {
                    return $true
                }
            }
        }
    } catch {
        return $false
    }
    return $false
}

function Save-FailingSelftestLog {
    param(
        [bool]$IsOk,
        $LogState,
        [string]$ExtraLogPath,
        [string]$OutDir,
        [int]$Cycle,
        [int]$StepIndex,
        [string]$OpName
    )
    if ($IsOk -or [string]::IsNullOrWhiteSpace($OutDir)) {
        return ''
    }
    $expectedLeaf = ''
    foreach ($entry in @($LogState)) {
        if ($null -ne $entry -and -not [string]::IsNullOrWhiteSpace([string]$entry.logFileName)) {
            $expectedLeaf = [string]$entry.logFileName
            break
        }
    }
    $sourcePath = ''
    if (-not [string]::IsNullOrWhiteSpace($ExtraLogPath)) {
        try {
            $fullExtra = [System.IO.Path]::GetFullPath($ExtraLogPath)
            $leaf = [System.IO.Path]::GetFileName($fullExtra)
            $leafOk = ([string]::IsNullOrWhiteSpace($expectedLeaf)) -or $leaf.Equals($expectedLeaf, [System.StringComparison]::OrdinalIgnoreCase)
            if ($leafOk -and (Test-Path -LiteralPath $fullExtra)) {
                $matchedEntry = $null
                foreach ($entry in @($LogState)) {
                    if ($null -ne $entry -and ([string]$entry.path).Equals($fullExtra, [System.StringComparison]::OrdinalIgnoreCase)) {
                        $matchedEntry = $entry
                        break
                    }
                }
                if ($null -ne $matchedEntry) {
                    if (Test-SelftestLogChanged -Entry $matchedEntry) {
                        $sourcePath = $fullExtra
                    }
                } else {
                    $sourcePath = $fullExtra
                }
            }
        } catch { }
    }
    if (-not $sourcePath) {
        foreach ($entry in @($LogState)) {
            if (Test-SelftestLogChanged -Entry $entry) {
                $sourcePath = [string]$entry.path
                break
            }
        }
    }
    if (-not $sourcePath) {
        return ''
    }
    $safeOp = if ([string]::IsNullOrWhiteSpace($OpName)) { 'selftest' } else { ($OpName -replace '[^A-Za-z0-9._-]', '_') }
    $fileName = "cycle${Cycle}-step${StepIndex}-${safeOp}.log"
    $relPath = Join-Path 'selftest-logs' $fileName
    $dstDir = Join-Path $OutDir 'selftest-logs'
    $dstPath = Join-Path $dstDir $fileName
    try {
        New-LtDirectory $dstDir
        Copy-LtFile $sourcePath $dstPath
        return $relPath
    } catch {
        return ''
    }
}

function Backup-WinSelftestLogs([string]$ExeDir, [string]$BackupDir, [string]$AppDataDir = '') {
    $dirs = @()
    if ($ExeDir) { $dirs += $ExeDir }
    if (-not [string]::IsNullOrWhiteSpace($AppDataDir)) { $dirs += $AppDataDir }
    return Backup-SelftestLogs -LogFileName 'filedo_win_selftest.log' -CandidateDirs $dirs -BackupDir $BackupDir
}

function Restore-WinSelftestLogs($LogState, [string]$ExtraLogPath) {
    Restore-SelftestLogs -LogState $LogState -ExtraLogPath $ExtraLogPath
}

function Backup-CommanderSelftestLogs([string]$ExeDir, [string]$BackupDir) {
    $dirs = @()
    if ($ExeDir) { $dirs += $ExeDir }
    $tmp = [System.IO.Path]::GetTempPath()
    if ($tmp) { $dirs += $tmp }
    return Backup-SelftestLogs -LogFileName 'filedo_commander_selftest.log' -CandidateDirs $dirs -BackupDir $BackupDir
}

function Get-DirectoryBytes([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) {
        return [int64]0
    }
    $sum = [int64]0
    try {
        foreach ($f in [System.IO.Directory]::EnumerateFiles($Path, '*', [System.IO.SearchOption]::AllDirectories)) {
            try {
                $fi = New-Object System.IO.FileInfo($f)
                $sum += $fi.Length
            } catch { }
        }
    } catch { }
    return $sum
}

function Get-FreeDiskMB([string]$Path) {
    try {
        $root = [System.IO.Path]::GetPathRoot([System.IO.Path]::GetFullPath($Path))
        $di = New-Object System.IO.DriveInfo($root)
        return [math]::Round($di.AvailableFreeSpace / 1MB, 1)
    } catch {
        return -1
    }
}

$script:ComputerInfo = $null
$script:ComputerInfoTried = $false

function Get-AvailableSystemMB {
    if (-not $script:ComputerInfoTried) {
        $script:ComputerInfoTried = $true
        try {
            Add-Type -AssemblyName Microsoft.VisualBasic -ErrorAction Stop
            $script:ComputerInfo = New-Object Microsoft.VisualBasic.Devices.ComputerInfo
        } catch {
            $script:ComputerInfo = $null
        }
    }
    if ($null -ne $script:ComputerInfo) {
        try {
            return [math]::Round($script:ComputerInfo.AvailablePhysicalMemory / 1MB, 1)
        } catch { }
    }
    try {
        $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
        return [math]::Round(($os.FreePhysicalMemory * 1024) / 1MB, 1)
    } catch {
        try {
            $os = Get-WmiObject -Class Win32_OperatingSystem -ErrorAction Stop
            return [math]::Round(($os.FreePhysicalMemory * 1024) / 1MB, 1)
        } catch {
            return -1
        }
    }
}

function Get-Percentile([double[]]$Values, [double]$Percent, [int]$Decimals = 2) {
    if ($null -eq $Values -or $Values.Count -eq 0) {
        return 0.0
    }
    $sorted = [double[]]@($Values | Sort-Object)
    if ($sorted.Count -eq 1) {
        return [math]::Round($sorted[0], $Decimals)
    }
    $rank = ($Percent / 100.0) * ($sorted.Count - 1)
    $low = [int][math]::Floor($rank)
    $high = [int][math]::Ceiling($rank)
    if ($low -eq $high) {
        return [math]::Round($sorted[$low], $Decimals)
    }
    $weight = $rank - $low
    return [math]::Round($sorted[$low] + (($sorted[$high] - $sorted[$low]) * $weight), $Decimals)
}

function New-SyntheticDataset([string]$SrcDir, $ProfileObj, [string]$MarkerText) {
    New-LtDirectory $SrcDir
    $rng = New-Object System.Random(20261221)
    $textTotal = [int64]0
    $srcTotal = [int64]0
    $hashFile = ''

    $nestedDirs = New-Object System.Collections.Generic.List[string]
    $nestedCount = [int]$ProfileObj.nestedDirs
    for ($d = 1; $d -le $nestedCount; $d++) {
        $dirPath = Join-Path $SrcDir ("dir_{0:D2}" -f $d)
        $subPath = Join-Path $dirPath 'sub'
        New-LtDirectory $subPath
        $nestedDirs.Add($dirPath)
        $nestedDirs.Add($subPath)
    }

    $textCount = [int]$ProfileObj.textFileCount
    $textBytes = [int]$ProfileObj.textFileBytes
    $markerLine = "marker=$MarkerText deterministic payload line for repeatable FileDO text and hash checks.`r`n"
    $fillerLine = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-`r`n"
    for ($i = 1; $i -le $textCount; $i++) {
        $targetDir = $nestedDirs[($i - 1) % $nestedDirs.Count]
        $filePath = Join-Path $targetDir ("doc_{0:D3}.txt" -f $i)
        $sb = New-Object System.Text.StringBuilder($textBytes + 256)
        [void]$sb.Append("file=doc_$i`r`n")
        if (($i % 3) -eq 0) {
            [void]$sb.Append($markerLine)
        }
        while ($sb.Length -lt $textBytes) {
            [void]$sb.Append($fillerLine)
        }
        $content = $sb.ToString().Substring(0, $textBytes)
        [System.IO.File]::WriteAllText($filePath, $content, $script:Utf8NoBom)
        $textTotal += $textBytes
        $srcTotal += $textBytes
    }

    $dupDir = Join-Path $SrcDir 'duplicates'
    New-LtDirectory $dupDir
    $dupCount = [int]$ProfileObj.duplicatePairs
    for ($p = 1; $p -le $dupCount; $p++) {
        $buf = New-Object byte[] (32768)
        $rng.NextBytes($buf)
        $a = Join-Path $dupDir ("dup_{0:D2}_a.bin" -f $p)
        $b = Join-Path $dupDir ("dup_{0:D2}_b.bin" -f $p)
        [System.IO.File]::WriteAllBytes($a, $buf)
        [System.IO.File]::WriteAllBytes($b, $buf)
        $srcTotal += ($buf.Length * 2)
    }

    $binDir = Join-Path $SrcDir 'binary'
    New-LtDirectory $binDir
    $chunk = New-Object byte[] (65536)
    $largestBytes = [int64]-1
    foreach ($bf in @($ProfileObj.binaryFiles)) {
        $bName = [string]$bf.name
        $bSize = [int64]$bf.bytes
        $bPath = Join-Path $binDir $bName
        $fs = [System.IO.File]::Create($bPath)
        try {
            $written = [int64]0
            while ($written -lt $bSize) {
                $rng.NextBytes($chunk)
                $toWrite = [int][math]::Min($chunk.Length, ($bSize - $written))
                $fs.Write($chunk, 0, $toWrite)
                $written += $toWrite
            }
        } finally {
            $fs.Dispose()
        }
        $srcTotal += $bSize
        if ($bSize -gt $largestBytes) {
            $largestBytes = $bSize
            $hashFile = $bPath
        }
    }

    return [ordered]@{
        srcTotal  = $srcTotal
        textTotal = $textTotal
        hashFile  = $hashFile
        fileCount = $textCount + ($dupCount * 2) + (@($ProfileObj.binaryFiles)).Count
    }
}

function Resolve-TargetExe([string]$TargetName, [string]$Requested) {
    $exeName = $script:TargetExeNames[$TargetName]
    if ($Requested) {
        if (-not (Test-Path -LiteralPath $Requested)) {
            return $null
        }
        return [System.IO.Path]::GetFullPath($Requested)
    }
    $beside = Join-Path $PSScriptRoot $exeName
    if (Test-Path -LiteralPath $beside) {
        return [System.IO.Path]::GetFullPath($beside)
    }
    $repoRoot = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent
    $repoBin = Join-Path $repoRoot ("dist\bin\" + $exeName)
    if (Test-Path -LiteralPath $repoBin) {
        return [System.IO.Path]::GetFullPath($repoBin)
    }
    if ($TargetName -eq 'commander') {
        $repoCommander = Join-Path $repoRoot ("dist\commander\" + $exeName)
        if (Test-Path -LiteralPath $repoCommander) {
            return [System.IO.Path]::GetFullPath($repoCommander)
        }
    }
    return $null
}

function Invoke-MonitoredProcess {
    param(
        [string]$FilePath,
        [string[]]$Arguments,
        [string]$WorkingDirectory,
        [string]$StateDir,
        [string]$AppDataDir = '',
        [int]$TimeoutSeconds,
        [int]$SampleIntervalSeconds,
        [scriptblock]$OnSample
    )

    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FilePath
    $quotedArgs = @($Arguments | ForEach-Object { Format-WinArg $_ })
    $psi.Arguments = ($quotedArgs -join ' ')
    $psi.WorkingDirectory = $WorkingDirectory
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = $script:Utf8NoBom
    $psi.StandardErrorEncoding = $script:Utf8NoBom
    $psi.EnvironmentVariables['FILEDO_STATE_DIR'] = $StateDir
    $psi.EnvironmentVariables['FILEDO_STATE_LEGACY'] = '0'
    $psi.EnvironmentVariables['FILEDO_CALL_STATISTICS'] = '0'
    if (-not [string]::IsNullOrWhiteSpace($AppDataDir)) {
        $commanderAppDataDir = Join-Path $AppDataDir 'Commander'
        $psi.EnvironmentVariables['FILEDO_APP_DATA_DIR'] = $AppDataDir
        $psi.EnvironmentVariables['FILEDO_COMMANDER_SETTINGS'] = Join-Path $commanderAppDataDir 'settings'
        $psi.EnvironmentVariables['FILEDO_COMMANDER_RUNS'] = Join-Path $commanderAppDataDir 'runs'
        $psi.EnvironmentVariables['FILEDO_FDSEC_REVEAL_ROOT'] = Join-Path $AppDataDir 'reveal'
    }

    $proc = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi

    $peakWs = [int64]0
    $peakPriv = [int64]0
    $lastHandles = 0
    $totalCpuMs = 0.0
    $timedOut = $false
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $nextSampleMs = [int64]($SampleIntervalSeconds * 1000)
    $pidVal = 0

    try {
        [void]$proc.Start()
        $pidVal = $proc.Id
        $stdoutTask = $proc.StandardOutput.ReadToEndAsync()
        $stderrTask = $proc.StandardError.ReadToEndAsync()

        while (-not $proc.HasExited) {
            try {
                $proc.Refresh()
                if (-not $proc.HasExited) {
                    if ($proc.WorkingSet64 -gt $peakWs) { $peakWs = $proc.WorkingSet64 }
                    if ($proc.PeakWorkingSet64 -gt $peakWs) { $peakWs = $proc.PeakWorkingSet64 }
                    if ($proc.PrivateMemorySize64 -gt $peakPriv) { $peakPriv = $proc.PrivateMemorySize64 }
                    if ($proc.PeakPagedMemorySize64 -gt $peakPriv) { $peakPriv = $proc.PeakPagedMemorySize64 }
                    $lastHandles = $proc.HandleCount
                    $totalCpuMs = $proc.TotalProcessorTime.TotalMilliseconds
                }
            } catch { }

            if ($null -ne $OnSample -and $sw.ElapsedMilliseconds -ge $nextSampleMs) {
                $curWsMB = [math]::Round($peakWs / 1MB, 2)
                $curPrivMB = [math]::Round($peakPriv / 1MB, 2)
                $curCpuSec = [math]::Round($totalCpuMs / 1000.0, 3)
                & $OnSample $pidVal $curWsMB $curPrivMB $lastHandles $curCpuSec
                $nextSampleMs += [int64]($SampleIntervalSeconds * 1000)
            }

            if ($TimeoutSeconds -gt 0 -and $sw.Elapsed.TotalSeconds -ge $TimeoutSeconds) {
                $timedOut = $true
                try { $proc.Kill() } catch { }
                break
            }

            [void]$proc.WaitForExit(150)
        }

        try { [void]$proc.WaitForExit(5000) } catch { }
        $sw.Stop()

        try {
            $proc.Refresh()
            if ($proc.PeakWorkingSet64 -gt $peakWs) { $peakWs = $proc.PeakWorkingSet64 }
            if ($proc.PeakPagedMemorySize64 -gt $peakPriv) { $peakPriv = $proc.PeakPagedMemorySize64 }
            $totalCpuMs = $proc.TotalProcessorTime.TotalMilliseconds
        } catch { }

        $stdout = ''
        $stderr = ''
        try { if ($stdoutTask.Wait(5000)) { $stdout = $stdoutTask.GetAwaiter().GetResult() } } catch { }
        try { if ($stderrTask.Wait(5000)) { $stderr = $stderrTask.GetAwaiter().GetResult() } } catch { }
        $exitCode = if ($timedOut) { -1 } else { $proc.ExitCode }

        return [ordered]@{
            pid       = $pidVal
            exitCode  = $exitCode
            timedOut  = $timedOut
            wallMs    = [math]::Round($sw.Elapsed.TotalMilliseconds, 2)
            peakWsMB  = [math]::Round($peakWs / 1MB, 2)
            peakPrivMB = [math]::Round($peakPriv / 1MB, 2)
            handles   = $lastHandles
            cpuMs     = [math]::Round($totalCpuMs, 2)
            stdout    = $stdout
            stderr    = $stderr
        }
    } finally {
        $proc.Dispose()
    }
}

function Parse-FileDoJson([string]$Stdout) {
    if ([string]::IsNullOrWhiteSpace($Stdout)) {
        return $null
    }
    $lines = @($Stdout -split "`r?`n" | Where-Object { $_.Trim().Length -gt 0 })
    for ($i = $lines.Count - 1; $i -ge 0; $i--) {
        $line = $lines[$i].Trim()
        if ($line.StartsWith('{') -and $line.EndsWith('}')) {
            try {
                return ($line | ConvertFrom-Json -ErrorAction Stop)
            } catch { }
        }
    }
    return $null
}

function Parse-CommanderCommandsJson([string]$Stdout) {
    if ([string]::IsNullOrWhiteSpace($Stdout)) {
        return [ordered]@{ ok = $false; verdict = 'NoJson'; product = ''; commandCount = 0; error = 'commands --json returned empty output.' }
    }
    $obj = $null
    try {
        $obj = $Stdout.Trim() | ConvertFrom-Json -ErrorAction Stop
    } catch {
        $obj = Parse-FileDoJson -Stdout $Stdout
    }
    if ($null -eq $obj) {
        return [ordered]@{ ok = $false; verdict = 'InvalidJson'; product = ''; commandCount = 0; error = 'commands --json output could not be parsed as JSON.' }
    }
    $cmdsProp = $obj.PSObject.Properties['commands']
    if ($null -eq $cmdsProp -or $null -eq $cmdsProp.Value) {
        return [ordered]@{ ok = $false; verdict = 'MissingCommands'; product = ''; commandCount = 0; error = 'commands --json output lacks commands array.' }
    }
    $cmdList = @($cmdsProp.Value)
    if ($cmdList.Count -eq 0) {
        return [ordered]@{ ok = $false; verdict = 'EmptyCommands'; product = ''; commandCount = 0; error = 'commands --json returned 0 commands.' }
    }
    $prodProp = $obj.PSObject.Properties['product']
    $prodName = if ($null -ne $prodProp -and $null -ne $prodProp.Value) { [string]$prodProp.Value } else { '' }
    return [ordered]@{
        ok           = $true
        verdict      = 'Pass'
        product      = $prodName
        commandCount = $cmdList.Count
        error        = ''
    }
}

function Get-CommanderSeriesSummary($Obj, [string]$PropertyName) {
    $prop = if ($null -ne $Obj) { $Obj.PSObject.Properties[$PropertyName] } else { $null }
    if ($null -eq $prop -or $null -eq $prop.Value) {
        return [ordered]@{ count = 0; p50 = $null; p95 = $null; max = $null }
    }
    $s = $prop.Value
    $cntProp = $s.PSObject.Properties['count']
    $cnt = if ($null -ne $cntProp -and $null -ne $cntProp.Value) { [int]$cntProp.Value } else { 0 }
    if ($cnt -le 0) {
        return [ordered]@{ count = 0; p50 = $null; p95 = $null; max = $null }
    }
    $p50Prop = $s.PSObject.Properties['p50']
    $p95Prop = $s.PSObject.Properties['p95']
    $maxProp = $s.PSObject.Properties['max']
    $p50Val = if ($null -ne $p50Prop -and $null -ne $p50Prop.Value) { [math]::Round([double]$p50Prop.Value, 3) } else { $null }
    $p95Val = if ($null -ne $p95Prop -and $null -ne $p95Prop.Value) { [math]::Round([double]$p95Prop.Value, 3) } else { $null }
    $maxVal = if ($null -ne $maxProp -and $null -ne $maxProp.Value) { [math]::Round([double]$maxProp.Value, 3) } else { $null }
    return [ordered]@{
        count = $cnt
        p50   = $p50Val
        p95   = $p95Val
        max   = $maxVal
    }
}

function Parse-CommanderMeasureStartJson([string]$JsonPath) {
    if ([string]::IsNullOrWhiteSpace($JsonPath) -or -not (Test-Path -LiteralPath $JsonPath)) {
        return [ordered]@{ ok = $false; verdict = 'NoResult'; startToFirstFrameMs = $null; error = "Measurement file not created: $JsonPath" }
    }
    try {
        $raw = [System.IO.File]::ReadAllText($JsonPath, [System.Text.Encoding]::UTF8).TrimStart([char]0xFEFF)
        $obj = $raw | ConvertFrom-Json -ErrorAction Stop
    } catch {
        return [ordered]@{ ok = $false; verdict = 'InvalidJson'; startToFirstFrameMs = $null; error = "Invalid measure-start JSON: $($_.Exception.Message)" }
    }
    $errProp = $obj.PSObject.Properties['error']
    if ($null -ne $errProp -and $null -ne $errProp.Value -and -not [string]::IsNullOrWhiteSpace([string]$errProp.Value)) {
        return [ordered]@{ ok = $false; verdict = 'MeasureError'; startToFirstFrameMs = $null; error = [string]$errProp.Value }
    }
    $msProp = $obj.PSObject.Properties['startToFirstFrameMs']
    if ($null -eq $msProp -or $null -eq $msProp.Value) {
        return [ordered]@{ ok = $false; verdict = 'MissingMetric'; startToFirstFrameMs = $null; error = 'measure-start JSON lacks startToFirstFrameMs.' }
    }
    $ms = -1.0
    if (-not [double]::TryParse([string]$msProp.Value, [System.Globalization.NumberStyles]::Float, $script:InvariantCulture, [ref]$ms)) {
        return [ordered]@{ ok = $false; verdict = 'InvalidMetric'; startToFirstFrameMs = $null; error = "Invalid startToFirstFrameMs value: $($msProp.Value)" }
    }
    if ($ms -lt 0) {
        return [ordered]@{ ok = $false; verdict = 'InvalidMetric'; startToFirstFrameMs = $null; error = "Negative startToFirstFrameMs value: $ms" }
    }
    return [ordered]@{
        ok                  = $true
        verdict             = 'Pass'
        startToFirstFrameMs = [math]::Round($ms, 3)
        error               = ''
    }
}

function Parse-CommanderMeasureJson([string]$JsonPath) {
    if ([string]::IsNullOrWhiteSpace($JsonPath) -or -not (Test-Path -LiteralPath $JsonPath)) {
        return [ordered]@{ ok = $false; verdict = 'NoResult'; error = "Measurement file not created: $JsonPath" }
    }
    try {
        $raw = [System.IO.File]::ReadAllText($JsonPath, [System.Text.Encoding]::UTF8).TrimStart([char]0xFEFF)
        $obj = $raw | ConvertFrom-Json -ErrorAction Stop
    } catch {
        return [ordered]@{ ok = $false; verdict = 'InvalidJson'; error = "Invalid measure JSON: $($_.Exception.Message)" }
    }
    $errProp = $obj.PSObject.Properties['error']
    if ($null -ne $errProp -and $null -ne $errProp.Value -and -not [string]::IsNullOrWhiteSpace([string]$errProp.Value)) {
        return [ordered]@{ ok = $false; verdict = 'MeasureError'; error = [string]$errProp.Value }
    }
    $frameMs = Get-CommanderSeriesSummary -Obj $obj -PropertyName 'scrollFrameMs'
    $renderMs = Get-CommanderSeriesSummary -Obj $obj -PropertyName 'scrollRenderMs'
    $pageMs = Get-CommanderSeriesSummary -Obj $obj -PropertyName 'pageDownMs'
    $folderReadMs = Get-CommanderSeriesSummary -Obj $obj -PropertyName 'folderReadMs'
    $folderShowMs = Get-CommanderSeriesSummary -Obj $obj -PropertyName 'folderShowMs'

    $itemsProp = $obj.PSObject.Properties['items']
    $langProp = $obj.PSObject.Properties['language']
    $scaleProp = $obj.PSObject.Properties['scalePercent']
    $tierProp = $obj.PSObject.Properties['renderTier']
    $itemsVal = if ($null -ne $itemsProp -and $null -ne $itemsProp.Value) { [int]$itemsProp.Value } else { 0 }
    $langVal = if ($null -ne $langProp -and $null -ne $langProp.Value) { [string]$langProp.Value } else { '' }
    $scaleVal = if ($null -ne $scaleProp -and $null -ne $scaleProp.Value) { [int]$scaleProp.Value } else { 0 }
    $tierVal = if ($null -ne $tierProp -and $null -ne $tierProp.Value) { [string]$tierProp.Value } else { '' }

    $hasSamples = ($frameMs.count -gt 0) -and ($pageMs.count -gt 0) -and ($folderShowMs.count -gt 0)
    $verdict = if ($hasSamples) { 'Pass' } else { 'NoSamples' }
    $errMsg = if ($hasSamples) { '' } else { "measure JSON missing required samples (frame=$($frameMs.count), page=$($pageMs.count), folderShow=$($folderShowMs.count))." }

    return [ordered]@{
        ok           = $hasSamples
        verdict      = $verdict
        items        = $itemsVal
        language     = $langVal
        scalePercent = $scaleVal
        renderTier   = $tierVal
        frameMs      = $frameMs
        renderMs     = $renderMs
        pageMs       = $pageMs
        folderReadMs = $folderReadMs
        folderShowMs = $folderShowMs
        error        = $errMsg
    }
}

function New-CommanderMetricsState([int]$Items) {
    return [ordered]@{
        items               = $Items
        commandCount        = 0
        language            = ''
        scalePercent        = 0
        renderTier          = ''
        startToFirstFrameMs = (New-Object System.Collections.Generic.List[double])
        frameMs             = [ordered]@{ p50 = (New-Object System.Collections.Generic.List[double]); p95 = (New-Object System.Collections.Generic.List[double]); max = (New-Object System.Collections.Generic.List[double]) }
        renderMs            = [ordered]@{ p50 = (New-Object System.Collections.Generic.List[double]); p95 = (New-Object System.Collections.Generic.List[double]); max = (New-Object System.Collections.Generic.List[double]) }
        pageMs              = [ordered]@{ p50 = (New-Object System.Collections.Generic.List[double]); p95 = (New-Object System.Collections.Generic.List[double]); max = (New-Object System.Collections.Generic.List[double]) }
        folderReadMs        = [ordered]@{ p50 = (New-Object System.Collections.Generic.List[double]); p95 = (New-Object System.Collections.Generic.List[double]); max = (New-Object System.Collections.Generic.List[double]) }
        folderShowMs        = [ordered]@{ p50 = (New-Object System.Collections.Generic.List[double]); p95 = (New-Object System.Collections.Generic.List[double]); max = (New-Object System.Collections.Generic.List[double]) }
    }
}

function Add-CommanderSeriesSample($TargetBucket, $Series) {
    if ($null -eq $Series -or $Series.count -le 0) { return }
    if ($null -ne $Series.p50) { $TargetBucket.p50.Add([double]$Series.p50) }
    if ($null -ne $Series.p95) { $TargetBucket.p95.Add([double]$Series.p95) }
    if ($null -ne $Series.max) { $TargetBucket.max.Add([double]$Series.max) }
}

function Aggregate-CommanderSeries($Bucket) {
    $cnt = $Bucket.p50.Count
    if ($cnt -eq 0) {
        return [ordered]@{ count = 0; p50 = $null; p95 = $null; max = $null }
    }
    $p50Val = Get-Percentile -Values ([double[]]$Bucket.p50.ToArray()) -Percent 50 -Decimals 3
    $p95Val = if ($Bucket.p95.Count -gt 0) { Get-Percentile -Values ([double[]]$Bucket.p95.ToArray()) -Percent 95 -Decimals 3 } else { $null }
    $maxVal = if ($Bucket.max.Count -gt 0) { [math]::Round((($Bucket.max | Measure-Object -Maximum).Maximum), 3) } else { $null }
    return [ordered]@{
        count = $cnt
        p50   = $p50Val
        p95   = $p95Val
        max   = $maxVal
    }
}

function Build-CommanderMetricsSummary($State) {
    $startArr = [double[]]$State.startToFirstFrameMs.ToArray()
    $startSummary = if ($startArr.Count -gt 0) {
        [ordered]@{
            count = $startArr.Count
            p50   = Get-Percentile -Values $startArr -Percent 50 -Decimals 3
            p95   = Get-Percentile -Values $startArr -Percent 95 -Decimals 3
            max   = [math]::Round((($startArr | Measure-Object -Maximum).Maximum), 3)
        }
    } else {
        [ordered]@{ count = 0; p50 = $null; p95 = $null; max = $null }
    }
    return [ordered]@{
        items               = [int]$State.items
        commandCount        = [int]$State.commandCount
        language            = [string]$State.language
        scalePercent        = [int]$State.scalePercent
        renderTier          = [string]$State.renderTier
        startToFirstFrameMs = $startSummary
        frameMs             = Aggregate-CommanderSeries -Bucket $State.frameMs
        renderMs            = Aggregate-CommanderSeries -Bucket $State.renderMs
        pageMs              = Aggregate-CommanderSeries -Bucket $State.pageMs
        folderReadMs        = Aggregate-CommanderSeries -Bucket $State.folderReadMs
        folderShowMs        = Aggregate-CommanderSeries -Bucket $State.folderShowMs
    }
}

# ---- Validate inputs & workload ---------------------------------------------
if ([string]::IsNullOrWhiteSpace($WorkloadFile)) {
    $WorkloadFile = Join-Path $PSScriptRoot 'workload.json'
}
if (-not (Test-Path -LiteralPath $WorkloadFile)) {
    Refuse-Run "Workload file not found: $WorkloadFile"
}
try {
    $workload = Get-Content -LiteralPath $WorkloadFile -Raw | ConvertFrom-Json -ErrorAction Stop
} catch {
    Refuse-Run "Workload file is invalid JSON: $($_.Exception.Message)"
}
Assert-SafeWorkload -Workload $workload

$profileProp = $workload.profiles.PSObject.Properties[$Profile]
if ($null -eq $profileProp) {
    Refuse-Run "Profile '$Profile' not found in workload file."
}
$profileObj = $profileProp.Value

$targetSpec = Resolve-RequestedTargets -RawTargets $Targets
$explicitPaths = @{
    cli       = $Exe
    win       = $WinExe
    commander = $CommanderExe
}
$paramNames = @{
    cli       = '-Exe'
    win       = '-WinExe'
    commander = '-CommanderExe'
}
foreach ($tk in $script:KnownTargets) {
    if ($explicitPaths[$tk] -and -not (Test-Path -LiteralPath $explicitPaths[$tk])) {
        Refuse-Run "Specified $($paramNames[$tk]) does not exist: $($explicitPaths[$tk])"
    }
}

$targetPlans = New-Object System.Collections.Generic.List[object]
$activeTargets = New-Object System.Collections.Generic.List[string]
$skippedTargets = New-Object System.Collections.Generic.List[object]
foreach ($tName in $targetSpec.requested) {
    $resolvedExe = Resolve-TargetExe -TargetName $tName -Requested $explicitPaths[$tName]
    $tOps = @(Get-TargetOperations -Workload $workload -TargetName $tName)
    if (-not $resolvedExe) {
        if ($targetSpec.isAll) {
            $skippedTargets.Add([ordered]@{ target = $tName; reason = "executable not found ($($script:TargetExeNames[$tName]))" })
            continue
        }
        Refuse-Run "Target '$tName' executable not found ($($script:TargetExeNames[$tName])). Pass $($paramNames[$tName]) <path> or bundle it beside run-loadtest.ps1."
    }
    if ($tOps.Count -eq 0) {
        if ($targetSpec.isAll) {
            $skippedTargets.Add([ordered]@{ target = $tName; reason = 'no operations defined in workload' })
            continue
        }
        Refuse-Run "Target '$tName' has no operations defined in workload '$($workload.workloadId)'."
    }
    $activeTargets.Add($tName)
    $targetPlans.Add([ordered]@{
        target     = $tName
        exePath    = $resolvedExe
        operations = $tOps
    })
}
if ($activeTargets.Count -eq 0) {
    Refuse-Run 'No runnable targets found. Check bundled executables, path parameters, and workload targets.'
}

$exePath = ''
$winExePath = ''
$commanderExePath = ''
foreach ($tp in $targetPlans) {
    if ($tp.target -eq 'cli') { $exePath = [string]$tp.exePath }
    if ($tp.target -eq 'win') { $winExePath = [string]$tp.exePath }
    if ($tp.target -eq 'commander') { $commanderExePath = [string]$tp.exePath }
}
$isInteractiveSession = Test-InteractiveDesktop
$commanderItems = Get-CommanderItems -ProfileObj $profileObj -ProfileName $Profile

if ($SampleIntervalSeconds -le 0) { $SampleIntervalSeconds = [int]$workload.defaults.sampleIntervalSeconds }
if ($CyclePauseSeconds -lt 0) { $CyclePauseSeconds = [int]$workload.defaults.cyclePauseSeconds }
if ($MinFreeDiskMB -le 0) { $MinFreeDiskMB = [int]$workload.defaults.minFreeDiskMB }

if ($DurationSeconds -gt 0) {
    $targetDurationSec = [double]$DurationSeconds
} elseif ($DurationMinutes -gt 0) {
    $targetDurationSec = $DurationMinutes * 60.0
} else {
    $targetDurationSec = $DurationHours * 3600.0
}
if ($targetDurationSec -le 0 -and $MaxCycles -le 0) {
    Refuse-Run 'Either a positive duration or -MaxCycles must be specified.'
}

$stamp = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss')
if ([string]::IsNullOrWhiteSpace($WorkDir)) {
    $WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) "FileDO_LoadTest_$stamp"
}
$safeWorkDir = Assert-SafeWorkDir -Candidate $WorkDir -AllowNonTemp $AllowNonTempWorkDir.IsPresent

if ([string]::IsNullOrWhiteSpace($OutDir)) {
    $defaultOutBase = Join-Path $PSScriptRoot 'results'
    $OutDir = Join-Path $defaultOutBase "run-$stamp"
}
$fullOutDir = [System.IO.Path]::GetFullPath($OutDir).TrimEnd('\')
$outReparse = Test-ReparseInPath -FullPath $fullOutDir
if ($outReparse) {
    Refuse-Run "OutDir contains a symlink/junction/reparse point: $outReparse"
}

$freeStartMB = Get-FreeDiskMB -Path $safeWorkDir
if ($freeStartMB -ge 0 -and $freeStartMB -lt $MinFreeDiskMB) {
    Refuse-Run "Insufficient free disk space at '$safeWorkDir': ${freeStartMB} MB < MinFreeDiskMB (${MinFreeDiskMB} MB)."
}

# Create owned directories and mark ownership BEFORE writing any synthetic data.
New-LtDirectory $safeWorkDir
$ownerMarkerPath = Join-Path $safeWorkDir $script:OwnerMarkerName
Write-Utf8File -Path $ownerMarkerPath -Text ("FileDO load test workspace created " + (Get-Date).ToUniversalTime().ToString('o'))

$srcDir = Join-Path $safeWorkDir 'src'
$stagingDir = Join-Path $safeWorkDir 'staging'
$cwdDir = Join-Path $safeWorkDir 'cwd'
$stateDir = Join-Path $safeWorkDir 'filedo_state'
$appDataDir = Join-Path $safeWorkDir 'appdata'
New-LtDirectory $stagingDir
New-LtDirectory $cwdDir
New-LtDirectory $stateDir
New-LtDirectory $appDataDir
New-LtDirectory $fullOutDir

if ([string]::IsNullOrWhiteSpace($StopFile)) {
    $StopFile = Join-Path $fullOutDir 'STOP'
}

$eventsPath = Join-Path $fullOutDir 'events.jsonl'
$memoryPath = Join-Path $fullOutDir 'memory.csv'
$metaPath = Join-Path $fullOutDir 'run-meta.json'
$summaryPath = Join-Path $fullOutDir 'summary.json'
$reportPath = Join-Path $fullOutDir 'report.txt'

function Get-Sha256Hex([string]$Path) {
    if (Test-Path Function:\Get-FileDoSha256) { return Get-FileDoSha256 -Path $Path }
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $fs = [System.IO.File]::OpenRead($Path)
    try {
        $hashBytes = $sha.ComputeHash($fs)
        return ([System.BitConverter]::ToString($hashBytes) -replace '-', '').ToLowerInvariant()
    } finally {
        $fs.Dispose()
        $sha.Dispose()
    }
}

# Gather binary and host metadata.
$exeHash = if ($exePath) { Get-Sha256Hex -Path $exePath } else { '' }
$winExeHash = if ($winExePath) { Get-Sha256Hex -Path $winExePath } else { '' }
$commanderExeHash = if ($commanderExePath) { Get-Sha256Hex -Path $commanderExePath } else { '' }
$workloadHash = Get-Sha256Hex -Path $WorkloadFile

$filedoVersion = 'not-run'
$cliVersion = 'not-run'
$hostInfo = $null
if ($exePath) {
    $verRun = Invoke-MonitoredProcess -FilePath $exePath -Arguments @('version', '--json') -WorkingDirectory $cwdDir -StateDir $stateDir -AppDataDir $appDataDir -TimeoutSeconds 15 -SampleIntervalSeconds 60 -OnSample $null
    $verJson = Parse-FileDoJson -Stdout $verRun.stdout
    $filedoVersion = if ($null -ne $verJson -and $verJson.data -and $verJson.data.version) { [string]$verJson.data.version } else { 'unknown' }
    $cliVersion = if ($null -ne $verJson -and $verJson.data -and $verJson.data.cliVersion) { [string]$verJson.data.cliVersion } else { 'unknown' }

    $sysRun = Invoke-MonitoredProcess -FilePath $exePath -Arguments @('query', 'system', '--json') -WorkingDirectory $cwdDir -StateDir $stateDir -AppDataDir $appDataDir -TimeoutSeconds 15 -SampleIntervalSeconds 60 -OnSample $null
    $sysJson = Parse-FileDoJson -Stdout $sysRun.stdout
    $hostInfo = if ($null -ne $sysJson -and $sysJson.data) { $sysJson.data } else { $null }
}

$filedoWinVersion = if ($winExePath) { Get-BinaryVersion -Path $winExePath } else { 'not-run' }
$commanderVersion = if ($commanderExePath) { Get-BinaryVersion -Path $commanderExePath } else { 'not-run' }

$targetVersions = @{
    cli       = $filedoVersion
    win       = $filedoWinVersion
    commander = $commanderVersion
}
$targetHashes = @{
    cli       = $exeHash
    win       = $winExeHash
    commander = $commanderExeHash
}

$needsDataset = ($activeTargets.Contains('cli') -or $activeTargets.Contains('commander'))
if ($needsDataset) {
    $dataset = New-SyntheticDataset -SrcDir $srcDir -ProfileObj $profileObj -MarkerText ([string]$workload.markerText)
} else {
    $dataset = [ordered]@{
        srcTotal  = [int64]0
        textTotal = [int64]0
        hashFile  = ''
        fileCount = 0
    }
}

$startUtc = (Get-Date).ToUniversalTime()
$startAvailMB = Get-AvailableSystemMB
$workDirStartMB = [math]::Round((Get-DirectoryBytes -Path $safeWorkDir) / 1MB, 2)
$stateDirStartMB = [math]::Round((Get-DirectoryBytes -Path $stateDir) / 1MB, 2)

$meta = [ordered]@{
    schemaVersion         = 1
    runId                 = "run-$stamp"
    label                 = $Label
    startedAtUtc          = $startUtc.ToString('o')
    workloadId            = [string]$workload.workloadId
    workloadSchemaVersion = [int]$workload.schemaVersion
    workloadSha256        = $workloadHash
    profile               = $Profile
    requestedTargets      = @($targetSpec.requested)
    targets               = @($activeTargets.ToArray())
    skippedTargets        = @($skippedTargets.ToArray())
    includeInteractiveGui = [bool]$IncludeInteractiveGui.IsPresent
    interactiveSession    = [bool]$isInteractiveSession
    targetDurationSeconds = $targetDurationSec
    maxCycles             = $MaxCycles
    sampleIntervalSeconds = $SampleIntervalSeconds
    cyclePauseSeconds     = $CyclePauseSeconds
    minFreeDiskMB         = $MinFreeDiskMB
    filedoExe             = $exePath
    filedoVersion         = $filedoVersion
    filedoCliVersion      = $cliVersion
    filedoSha256          = $exeHash
    filedoWinExe          = $winExePath
    filedoWinVersion      = $filedoWinVersion
    filedoWinSha256       = $winExeHash
    commanderExe          = $commanderExePath
    commanderVersion      = $commanderVersion
    commanderSha256       = $commanderExeHash
    commanderItems        = $commanderItems
    datasetFiles          = $dataset.fileCount
    datasetBytes          = $dataset.srcTotal
    powershellVersion     = $PSVersionTable.PSVersion.ToString()
    workDir               = $safeWorkDir
    stateDir              = $stateDir
    appDataDir            = $appDataDir
    outDir                = $fullOutDir
    stopFile              = $StopFile
    host                  = $hostInfo
}
Write-Utf8File -Path $metaPath -Text ($meta | ConvertTo-Json -Depth 6)
Write-Utf8File -Path $memoryPath -Text "timestampUtc,elapsedSec,cycle,activePid,procPeakWsMB,procPeakPrivMB,procHandles,procCpuSec,systemAvailMB,workDirMB,stateDirMB,freeDiskMB,totalOps,totalFailures,target,opName`r`n"

$runSw = [System.Diagnostics.Stopwatch]::StartNew()
$totalOps = 0
$okOps = 0
$failedOps = 0
$skippedOps = 0
$completedCycles = 0
$exitCodeCounts = @{}
$opBuckets = @{}
$opOrder = New-Object System.Collections.Generic.List[string]
$targetBuckets = @{}
foreach ($tp in $targetPlans) {
    $tName = [string]$tp.target
    $targetBuckets[$tName] = [ordered]@{
        target         = $tName
        version        = $targetVersions[$tName]
        sha256         = $targetHashes[$tName]
        totalOps       = 0
        okOps          = 0
        failedOps      = 0
        skippedOps     = 0
        peakWsMB       = 0.0
        peakPrivMB     = 0.0
        maxHandles     = 0
        totalWallMs    = 0.0
        exitCodeCounts = @{}
    }
}
$wsSamples = New-Object System.Collections.Generic.List[double]
$privSamples = New-Object System.Collections.Generic.List[double]
$peakProcWsMB = 0.0
$peakProcPrivMB = 0.0
$lastAvailMB = $startAvailMB
$minAvailMB = if ($startAvailMB -ge 0) { $startAvailMB } else { -1 }
$stopReason = 'duration-elapsed'
$lastArchiveSize = [int64]0
$archiveSlots = [int]$workload.defaults.archiveSlots
if ($archiveSlots -lt 1) { $archiveSlots = 2 }
$copySlots = [int]$workload.defaults.copySlots
if ($copySlots -lt 1) { $copySlots = 2 }
$commanderMetricsState = New-CommanderMetricsState -Items $commanderItems
$preservedSelftestLogs = New-Object System.Collections.Generic.List[string]

$writeSample = {
    param([int]$ActivePid, [double]$ProcWsMB, [double]$ProcPrivMB, [int]$Handles, [double]$CpuSec, [int]$CycleNum, [string]$SampleTarget = '', [string]$SampleOp = '')
    $nowIso = (Get-Date).ToUniversalTime().ToString('o')
    $elapsedSec = [math]::Round($runSw.Elapsed.TotalSeconds, 2)
    $sysAvail = Get-AvailableSystemMB
    $wdMB = [math]::Round((Get-DirectoryBytes -Path $safeWorkDir) / 1MB, 2)
    $stMB = [math]::Round((Get-DirectoryBytes -Path $stateDir) / 1MB, 2)
    $fdMB = Get-FreeDiskMB -Path $safeWorkDir
    if ($sysAvail -ge 0) {
        $script:lastAvailMB = $sysAvail
        if ($script:minAvailMB -lt 0 -or $sysAvail -lt $script:minAvailMB) {
            $script:minAvailMB = $sysAvail
        }
    }
    if ($ProcWsMB -gt 0) { $script:wsSamples.Add($ProcWsMB) }
    if ($ProcPrivMB -gt 0) { $script:privSamples.Add($ProcPrivMB) }
    $line = ('{0},{1},{2},{3},{4},{5},{6},{7},{8},{9},{10},{11},{12},{13},{14},{15}' -f
        $nowIso,
        $elapsedSec.ToString($script:InvariantCulture),
        $CycleNum,
        $ActivePid,
        $ProcWsMB.ToString($script:InvariantCulture),
        $ProcPrivMB.ToString($script:InvariantCulture),
        $Handles,
        $CpuSec.ToString($script:InvariantCulture),
        $sysAvail.ToString($script:InvariantCulture),
        $wdMB.ToString($script:InvariantCulture),
        $stMB.ToString($script:InvariantCulture),
        $fdMB.ToString($script:InvariantCulture),
        $script:totalOps,
        $script:failedOps,
        $SampleTarget,
        $SampleOp)
    Append-Utf8Line -Path $memoryPath -Line $line
}

$activeTargetsLabel = ($activeTargets -join ',')
Write-Host "FileDO load test started: profile=$Profile targets=$activeTargetsLabel cliVersion=$filedoVersion winVersion=$filedoWinVersion commanderVersion=$commanderVersion duration=${targetDurationSec}s maxCycles=$MaxCycles"
if ($skippedTargets.Count -gt 0) {
    $skipMsg = ($skippedTargets | ForEach-Object { "$($_.target) ($($_.reason))" }) -join '; '
    Write-Host "  Skipped : $skipMsg"
}
Write-Host "  WorkDir : $safeWorkDir (FILEDO_STATE_DIR and FILEDO_APP_DATA_DIR isolated)"
Write-Host "  OutDir  : $fullOutDir"
Write-Host "  StopFile: $StopFile"

$hadUnhandledError = $false
$unhandledErrorMessage = ''

try {
    & $writeSample 0 0 0 0 0 0 '' 'start'

    while ($true) {
        if ($MaxCycles -gt 0 -and $completedCycles -ge $MaxCycles) {
            $stopReason = 'max-cycles-reached'
            break
        }
        if ($targetDurationSec -gt 0 -and $runSw.Elapsed.TotalSeconds -ge $targetDurationSec) {
            $stopReason = 'duration-elapsed'
            break
        }
        if (Test-Path -LiteralPath $StopFile) {
            $stopReason = 'stop-file'
            break
        }
        $curFreeMB = Get-FreeDiskMB -Path $safeWorkDir
        if ($curFreeMB -ge 0 -and $curFreeMB -lt $MinFreeDiskMB) {
            $stopReason = "low-disk-space(${curFreeMB}MB)"
            break
        }

        $cycle = $completedCycles + 1
        $copySlot = ($cycle - 1) % $copySlots
        $archiveSlot = ($cycle - 1) % $archiveSlots
        $copyDst = Join-Path $stagingDir "copy_slot_$copySlot"
        $fastCopyDst = Join-Path $stagingDir "fastcopy_slot_$copySlot"
        $archiveZip = Join-Path $stagingDir "archive_slot_$archiveSlot.zip"
        $uiDriveDir = Join-Path $stagingDir "win_ui_drive_slot_$copySlot"
        $winBackupDir = Join-Path $stagingDir "win_log_backups"
        $commanderBackupDir = Join-Path $stagingDir "commander_log_backups"
        $commanderStartJson = Join-Path $stagingDir "commander_measure_start_slot_$copySlot.json"
        $commanderMeasureJson = Join-Path $stagingDir "commander_measure_slot_$copySlot.json"

        if ($activeTargets.Contains('cli')) {
            Remove-OwnedDir -BaseWorkDir $safeWorkDir -SubPath $copyDst
            Remove-OwnedDir -BaseWorkDir $safeWorkDir -SubPath $fastCopyDst
            if (Test-Path -LiteralPath $archiveZip) {
                Remove-OwnedDir -BaseWorkDir $safeWorkDir -SubPath $archiveZip
            }
            New-LtDirectory $copyDst
            New-LtDirectory $fastCopyDst
        }

        $stepIndex = 0
        $cycleMaxWs = 0.0
        $cycleMaxPriv = 0.0
        $cycleMaxHandles = 0
        $cycleCpuSec = 0.0
        $lastPid = 0
        $lastTarget = ''
        $stopMidCycle = $false

        foreach ($tp in $targetPlans) {
            $tName = [string]$tp.target
            $tExe = [string]$tp.exePath
            $tExeDir = Split-Path -Path $tExe -Parent
            $tBucket = $targetBuckets[$tName]

            foreach ($op in @($tp.operations)) {
                if (Test-Path -LiteralPath $StopFile) {
                    $stopReason = 'stop-file'
                    $stopMidCycle = $true
                    break
                }

                $opName = [string]$op.name
                $opVerb = [string]$op.verb
                $isInteractive = Get-OpFlag -Op $op -PropName 'interactive' -DefaultValue $false
                $resultFormat = Get-OpString -Op $op -PropName 'resultFormat' -DefaultValue $(if ($tName -eq 'cli') { 'filedo-json' } else { 'exit-code' })
                $bucketKey = "${tName}::${opName}"

                if ($isInteractive -and -not $IncludeInteractiveGui.IsPresent) {
                    continue
                }

                $stepIndex++
                $opTs = (Get-Date).ToUniversalTime().ToString('o')

                if ($isInteractive -and -not $isInteractiveSession) {
                    $skippedOps++
                    $tBucket.skippedOps++
                    if (-not $opBuckets.ContainsKey($bucketKey)) {
                        $opOrder.Add($bucketKey)
                        $opBuckets[$bucketKey] = [ordered]@{
                            target     = $tName
                            opName     = $opName
                            verb       = $opVerb
                            count      = 0
                            ok         = 0
                            failed     = 0
                            skipped    = 0
                            wallMsList = (New-Object System.Collections.Generic.List[double])
                            totalBytes = [int64]0
                            peakWsMB   = 0.0
                            peakPrivMB = 0.0
                            maxHandles = 0
                        }
                    }
                    $opBuckets[$bucketKey].skipped++
                    $skipEvent = [ordered]@{
                        timestampUtc      = $opTs
                        target            = $tName
                        cycle             = $cycle
                        stepIndex         = $stepIndex
                        opName            = $opName
                        verb              = $opVerb
                        pid               = 0
                        exitCode          = 0
                        jsonExitCode      = $null
                        verdict           = 'Skipped(non-interactive)'
                        ok                = $true
                        skipped           = $true
                        wallMs            = 0.0
                        reportedElapsedMs = -1
                        bytesProcessed    = [int64]0
                        throughputMBps    = 0.0
                        procPeakWsMB      = 0.0
                        procPeakPrivMB    = 0.0
                        procHandles       = 0
                        procCpuMs         = 0.0
                        errorSnippet      = 'Skipped interactive operation in non-interactive session.'
                    }
                    Append-Utf8Line -Path $eventsPath -Line ($skipEvent | ConvertTo-Json -Compress -Depth 4)
                    continue
                }

                if ($opVerb -eq '--ui-drive') {
                    Remove-OwnedDir -BaseWorkDir $safeWorkDir -SubPath $uiDriveDir
                    New-LtDirectory $uiDriveDir
                }
                if ($tName -eq 'commander' -and $opVerb -eq '--measure-start' -and (Test-Path -LiteralPath $commanderStartJson)) {
                    Remove-LtItem $commanderStartJson -IgnoreErrors
                }
                if ($tName -eq 'commander' -and $opVerb -eq '--measure' -and (Test-Path -LiteralPath $commanderMeasureJson)) {
                    Remove-LtItem $commanderMeasureJson -IgnoreErrors
                }

                $argTokens = @{
                    '{SRC}'                    = $srcDir
                    '{HASH_FILE}'              = [string]$dataset.hashFile
                    '{MARKER}'                 = [string]$workload.markerText
                    '{COPY_DST}'               = $copyDst
                    '{FASTCOPY_DST}'           = $fastCopyDst
                    '{ARCHIVE_ZIP}'            = $archiveZip
                    '{UI_DRIVE_DIR}'           = $uiDriveDir
                    '{COMMANDER_START_JSON}'   = $commanderStartJson
                    '{COMMANDER_MEASURE_JSON}' = $commanderMeasureJson
                    '{COMMANDER_ITEMS}'        = [string]$commanderItems
                }
                $resolvedArgs = Resolve-OperationArgs -RawArgs @($op.args) -Tokens $argTokens

                $stepSampleCb = {
                    param($p, $ws, $priv, $h, $cpu)
                    & $writeSample $p $ws $priv $h $cpu $cycle $tName $opName
                }

                $selftestLogBackup = $null
                $selftestLogName = ''
                $parsedSelftestLog = ''
                if ($tName -eq 'win' -and $opVerb -eq '--selftest') {
                    $selftestLogName = 'filedo_win_selftest.log'
                    $selftestLogBackup = Backup-WinSelftestLogs -ExeDir $tExeDir -BackupDir $winBackupDir -AppDataDir $appDataDir
                } elseif ($tName -eq 'commander' -and $opVerb -eq '--selftest') {
                    $selftestLogName = 'filedo_commander_selftest.log'
                    $selftestLogBackup = Backup-CommanderSelftestLogs -ExeDir $tExeDir -BackupDir $commanderBackupDir
                }

                $details = $null
                $errSnippet = ''
                $jsonExit = $null
                $reportedMs = -1
                $verdict = ''
                $isOk = $false
                $bytesProcessed = [int64]0

                try {
                    $res = Invoke-MonitoredProcess -FilePath $tExe -Arguments $resolvedArgs -WorkingDirectory $cwdDir -StateDir $stateDir -AppDataDir $appDataDir -TimeoutSeconds $OpTimeoutSeconds -SampleIntervalSeconds $SampleIntervalSeconds -OnSample $stepSampleCb

                    if ($resultFormat -eq 'filedo-json') {
                        $j = Parse-FileDoJson -Stdout $res.stdout
                        $jsonExit = if ($null -ne $j -and $null -ne $j.PSObject.Properties['exitCode']) { [int]$j.exitCode } else { $null }
                        $verdict = if ($null -ne $j -and $null -ne $j.PSObject.Properties['verdict']) { [string]$j.verdict } else { if ($res.timedOut) { 'Timeout' } else { 'NoJson' } }
                        $reportedMs = if ($null -ne $j -and $null -ne $j.PSObject.Properties['elapsedMs']) { [double]$j.elapsedMs } else { -1 }
                        $isOk = (-not $res.timedOut) -and ($res.exitCode -eq 0) -and ($null -ne $jsonExit) -and ($jsonExit -eq 0)

                        $bytesSrc = Get-OpString -Op $op -PropName 'bytesSource' -DefaultValue 'none'
                        switch ($bytesSrc) {
                            'hashFile'    { if ($dataset.hashFile) { $bytesProcessed = (New-Object System.IO.FileInfo([string]$dataset.hashFile)).Length } }
                            'textTotal'   { $bytesProcessed = [int64]$dataset.textTotal }
                            'srcTotal'    { $bytesProcessed = [int64]$dataset.srcTotal }
                            'archiveSize' {
                                if (Test-Path -LiteralPath $archiveZip) {
                                    $lastArchiveSize = (New-Object System.IO.FileInfo($archiveZip)).Length
                                }
                                $bytesProcessed = $lastArchiveSize
                            }
                            'copied'      {
                                if ($null -ne $j -and $null -ne $j.PSObject.Properties['numbers'] -and $null -ne $j.numbers.PSObject.Properties['copiedBytes']) {
                                    $bytesProcessed = [int64]$j.numbers.copiedBytes
                                } else {
                                    $bytesProcessed = [int64]$dataset.srcTotal
                                }
                            }
                            default { $bytesProcessed = [int64]0 }
                        }

                        if ($opName -eq 'archive' -and (Test-Path -LiteralPath $archiveZip)) {
                            $lastArchiveSize = (New-Object System.IO.FileInfo($archiveZip)).Length
                        }

                        # Extra correctness check on compare operations: mismatch must count as failure.
                        if ($opName -like 'compare-*' -and $null -ne $j -and $null -ne $j.PSObject.Properties['numbers']) {
                            $diff = if ($null -ne $j.numbers.PSObject.Properties['differentFiles']) { [int]$j.numbers.differentFiles } else { 0 }
                            $onlyS = if ($null -ne $j.numbers.PSObject.Properties['onlyInSource']) { [int]$j.numbers.onlyInSource } else { 0 }
                            $onlyT = if ($null -ne $j.numbers.PSObject.Properties['onlyInTarget']) { [int]$j.numbers.onlyInTarget } else { 0 }
                            if ($diff -gt 0 -or $onlyS -gt 0 -or $onlyT -gt 0) {
                                $isOk = $false
                                $verdict = "Mismatch(diff=$diff,src=$onlyS,dst=$onlyT)"
                            }
                        }
                    } elseif ($resultFormat -eq 'selftest-summary') {
                        $st = Resolve-SelftestSummary -Stdout $res.stdout -ExeDir $tExeDir -LogName $selftestLogName -LogBackup $selftestLogBackup
                        if ($st.matched) {
                            $passedCount = $st.passed
                            $failedCount = $st.failed
                            if ($st.parsedLog) { $parsedSelftestLog = $st.parsedLog }
                            $details = [ordered]@{
                                selftestPassed = $passedCount
                                selftestFailed = $failedCount
                            }
                            $isOk = (-not $res.timedOut) -and ($res.exitCode -eq 0) -and ($failedCount -eq 0)
                            $verdict = if ($res.timedOut) { 'Timeout' } elseif ($isOk) { 'Pass' } else { "SelftestFail($failedCount)" }
                            if (-not $isOk -and $st.failSnippet) { $errSnippet = $st.failSnippet }
                        } else {
                            $isOk = (-not $res.timedOut) -and ($res.exitCode -eq 0)
                            $verdict = if ($res.timedOut) { 'Timeout' } elseif ($isOk) { 'ExitZero' } else { "ExitCode($($res.exitCode))" }
                        }
                    } elseif ($resultFormat -eq 'commander-commands-json') {
                        if ($res.timedOut) {
                            $isOk = $false
                            $verdict = 'Timeout'
                        } else {
                            $cmdParsed = Parse-CommanderCommandsJson -Stdout $res.stdout
                            $isOk = ($res.exitCode -eq 0) -and [bool]$cmdParsed.ok
                            $verdict = if ($isOk) { 'Pass' } elseif ($res.exitCode -ne 0) { "ExitCode($($res.exitCode))" } else { [string]$cmdParsed.verdict }
                            if ($cmdParsed.error -and -not $isOk) { $errSnippet = [string]$cmdParsed.error }
                            $details = [ordered]@{
                                product      = [string]$cmdParsed.product
                                commandCount = [int]$cmdParsed.commandCount
                            }
                            if ($cmdParsed.commandCount -gt 0) {
                                $commanderMetricsState.commandCount = [int]$cmdParsed.commandCount
                            }
                        }
                    } elseif ($resultFormat -eq 'commander-measure-start-json') {
                        if ($res.timedOut) {
                            $isOk = $false
                            $verdict = 'Timeout'
                        } else {
                            $msParsed = Parse-CommanderMeasureStartJson -JsonPath $commanderStartJson
                            $isOk = ($res.exitCode -eq 0) -and [bool]$msParsed.ok
                            $verdict = if ($isOk) { 'Pass' } elseif ($res.exitCode -ne 0) { "ExitCode($($res.exitCode))" } else { [string]$msParsed.verdict }
                            if ($msParsed.error -and -not $isOk) { $errSnippet = [string]$msParsed.error }
                            if ($null -ne $msParsed.startToFirstFrameMs) {
                                $reportedMs = [double]$msParsed.startToFirstFrameMs
                                $details = [ordered]@{
                                    startToFirstFrameMs = $reportedMs
                                }
                                if ($isOk) {
                                    $commanderMetricsState.startToFirstFrameMs.Add($reportedMs)
                                }
                            }
                        }
                    } elseif ($resultFormat -eq 'commander-measure-json') {
                        if ($res.timedOut) {
                            $isOk = $false
                            $verdict = 'Timeout'
                        } else {
                            $mParsed = Parse-CommanderMeasureJson -JsonPath $commanderMeasureJson
                            $isOk = ($res.exitCode -eq 0) -and [bool]$mParsed.ok
                            $verdict = if ($isOk) { 'Pass' } elseif ($res.exitCode -ne 0) { "ExitCode($($res.exitCode))" } else { [string]$mParsed.verdict }
                            if ($mParsed.error -and -not $isOk) { $errSnippet = [string]$mParsed.error }
                            if ($mParsed.Contains('frameMs')) {
                                $details = [ordered]@{
                                    items        = $mParsed.items
                                    language     = $mParsed.language
                                    scalePercent = $mParsed.scalePercent
                                    renderTier   = $mParsed.renderTier
                                    frameMs      = $mParsed.frameMs
                                    renderMs     = $mParsed.renderMs
                                    pageMs       = $mParsed.pageMs
                                    folderReadMs = $mParsed.folderReadMs
                                    folderShowMs = $mParsed.folderShowMs
                                }
                                if ($isOk) {
                                    if ($mParsed.items -gt 0) { $commanderMetricsState.items = [int]$mParsed.items }
                                    if ($mParsed.language) { $commanderMetricsState.language = [string]$mParsed.language }
                                    if ($mParsed.scalePercent -gt 0) { $commanderMetricsState.scalePercent = [int]$mParsed.scalePercent }
                                    if ($mParsed.renderTier) { $commanderMetricsState.renderTier = [string]$mParsed.renderTier }
                                    Add-CommanderSeriesSample -TargetBucket $commanderMetricsState.frameMs -Series $mParsed.frameMs
                                    Add-CommanderSeriesSample -TargetBucket $commanderMetricsState.renderMs -Series $mParsed.renderMs
                                    Add-CommanderSeriesSample -TargetBucket $commanderMetricsState.pageMs -Series $mParsed.pageMs
                                    Add-CommanderSeriesSample -TargetBucket $commanderMetricsState.folderReadMs -Series $mParsed.folderReadMs
                                    Add-CommanderSeriesSample -TargetBucket $commanderMetricsState.folderShowMs -Series $mParsed.folderShowMs
                                }
                            }
                        }
                    } else {
                        $isOk = (-not $res.timedOut) -and ($res.exitCode -eq 0)
                        $verdict = if ($res.timedOut) { 'Timeout' } elseif ($isOk) { 'Pass' } else { "ExitCode($($res.exitCode))" }
                        if ($opVerb -eq '--ui-drive') {
                            $uiLog = Join-Path $uiDriveDir 'ui-drive.log'
                            if (Test-Path -LiteralPath $uiLog) {
                                try {
                                    $uiLines = @(Get-Content -LiteralPath $uiLog -ErrorAction SilentlyContinue)
                                    $uiPass = @($uiLines | Where-Object { $_ -like 'PASS *' }).Count
                                    $uiFailLines = @($uiLines | Where-Object { $_ -like 'FAIL *' })
                                    $details = [ordered]@{
                                        uiDrivePassed = $uiPass
                                        uiDriveFailed = $uiFailLines.Count
                                    }
                                    if (-not $isOk -and $uiFailLines.Count -gt 0) {
                                        $errSnippet = (($uiFailLines | Select-Object -First 3) -join ' | ')
                                    }
                                } catch { }
                            }
                        }
                    }
                    if ($null -ne $selftestLogBackup -and -not $isOk) {
                        $savedSelftestLog = Save-FailingSelftestLog -IsOk $isOk -LogState $selftestLogBackup -ExtraLogPath $parsedSelftestLog -OutDir $fullOutDir -Cycle $cycle -StepIndex $stepIndex -OpName $opName
                        if ($savedSelftestLog) {
                            if ($null -eq $details) {
                                $details = [ordered]@{}
                            }
                            $details['selftestLog'] = $savedSelftestLog
                            $preservedSelftestLogs.Add($savedSelftestLog)
                        }
                    }
                } finally {
                    if ($null -ne $selftestLogBackup) {
                        Restore-SelftestLogs -LogState $selftestLogBackup -ExtraLogPath $parsedSelftestLog
                    }
                }

                $throughputMBps = 0.0
                if ($bytesProcessed -gt 0 -and $res.wallMs -gt 0) {
                    $throughputMBps = [math]::Round(($bytesProcessed / 1MB) / ($res.wallMs / 1000.0), 2)
                }

                $totalOps++
                $tBucket.totalOps++
                if ($isOk) {
                    $okOps++
                    $tBucket.okOps++
                } else {
                    $failedOps++
                    $tBucket.failedOps++
                }
                $ecKey = [string]$res.exitCode
                if (-not $exitCodeCounts.ContainsKey($ecKey)) { $exitCodeCounts[$ecKey] = 0 }
                $exitCodeCounts[$ecKey]++
                if (-not $tBucket.exitCodeCounts.ContainsKey($ecKey)) { $tBucket.exitCodeCounts[$ecKey] = 0 }
                $tBucket.exitCodeCounts[$ecKey]++

                if ($res.peakWsMB -gt $peakProcWsMB) { $peakProcWsMB = $res.peakWsMB }
                if ($res.peakPrivMB -gt $peakProcPrivMB) { $peakProcPrivMB = $res.peakPrivMB }
                if ($res.peakWsMB -gt $tBucket.peakWsMB) { $tBucket.peakWsMB = $res.peakWsMB }
                if ($res.peakPrivMB -gt $tBucket.peakPrivMB) { $tBucket.peakPrivMB = $res.peakPrivMB }
                if ($res.handles -gt $tBucket.maxHandles) { $tBucket.maxHandles = $res.handles }
                $tBucket.totalWallMs += [double]$res.wallMs

                if ($res.peakWsMB -gt $cycleMaxWs) { $cycleMaxWs = $res.peakWsMB }
                if ($res.peakPrivMB -gt $cycleMaxPriv) { $cycleMaxPriv = $res.peakPrivMB }
                if ($res.handles -gt $cycleMaxHandles) { $cycleMaxHandles = $res.handles }
                $cycleCpuSec += ($res.cpuMs / 1000.0)
                $lastPid = $res.pid
                $lastTarget = $tName

                if (-not $opBuckets.ContainsKey($bucketKey)) {
                    $opOrder.Add($bucketKey)
                    $opBuckets[$bucketKey] = [ordered]@{
                        target     = $tName
                        opName     = $opName
                        verb       = $opVerb
                        count      = 0
                        ok         = 0
                        failed     = 0
                        skipped    = 0
                        wallMsList = (New-Object System.Collections.Generic.List[double])
                        totalBytes = [int64]0
                        peakWsMB   = 0.0
                        peakPrivMB = 0.0
                        maxHandles = 0
                    }
                }
                $bucket = $opBuckets[$bucketKey]
                $bucket.count++
                if ($isOk) { $bucket.ok++ } else { $bucket.failed++ }
                $bucket.wallMsList.Add([double]$res.wallMs)
                $bucket.totalBytes += $bytesProcessed
                if ($res.peakWsMB -gt $bucket.peakWsMB) { $bucket.peakWsMB = $res.peakWsMB }
                if ($res.peakPrivMB -gt $bucket.peakPrivMB) { $bucket.peakPrivMB = $res.peakPrivMB }
                if ($res.handles -gt $bucket.maxHandles) { $bucket.maxHandles = $res.handles }

                if (-not $isOk -and -not $errSnippet) {
                    $rawErr = if ($res.stderr) { $res.stderr.Trim() } else { $res.stdout.Trim() }
                    if ($rawErr.Length -gt 300) {
                        $rawErr = if ($res.timedOut) { $rawErr.Substring($rawErr.Length - 300) } else { $rawErr.Substring(0, 300) }
                    }
                    $errSnippet = ($rawErr -replace '[\r\n]+', ' ')
                } elseif ($errSnippet.Length -gt 300) {
                    $errSnippet = ($errSnippet.Substring(0, 300) -replace '[\r\n]+', ' ')
                }

                $eventObj = [ordered]@{
                    timestampUtc      = $opTs
                    target            = $tName
                    cycle             = $cycle
                    stepIndex         = $stepIndex
                    opName            = $opName
                    verb              = $opVerb
                    pid               = $res.pid
                    exitCode          = $res.exitCode
                    jsonExitCode      = $jsonExit
                    verdict           = $verdict
                    ok                = $isOk
                    skipped           = $false
                    wallMs            = $res.wallMs
                    reportedElapsedMs = $reportedMs
                    bytesProcessed    = $bytesProcessed
                    throughputMBps    = $throughputMBps
                    procPeakWsMB      = $res.peakWsMB
                    procPeakPrivMB    = $res.peakPrivMB
                    procHandles       = $res.handles
                    procCpuMs         = $res.cpuMs
                    errorSnippet      = $errSnippet
                }
                if ($null -ne $details) {
                    $eventObj['details'] = $details
                }
                Append-Utf8Line -Path $eventsPath -Line ($eventObj | ConvertTo-Json -Compress -Depth 4)

                if ($tName -ne 'cli') {
                    & $writeSample $res.pid $res.peakWsMB $res.peakPrivMB $res.handles ([math]::Round($res.cpuMs / 1000.0, 3)) $cycle $tName $opName
                }
            }
            if ($stopMidCycle) {
                break
            }
        }

        & $writeSample $lastPid $cycleMaxWs $cycleMaxPriv $cycleMaxHandles ([math]::Round($cycleCpuSec, 3)) $cycle $lastTarget 'cycle-end'

        if ($stopMidCycle) {
            break
        }
        $completedCycles++
        if (($completedCycles -eq 1) -or (($completedCycles % 10) -eq 0)) {
            $elapsedMin = [math]::Round($runSw.Elapsed.TotalMinutes, 2)
            Write-Host ("  cycle={0} elapsed={1}m ops={2} failed={3} peakWs={4}MB" -f $completedCycles, $elapsedMin, $totalOps, $failedOps, $peakProcWsMB)
        }

        if ($CyclePauseSeconds -gt 0 -and -not (Test-Path -LiteralPath $StopFile)) {
            $pauseEnd = $runSw.Elapsed.TotalSeconds + $CyclePauseSeconds
            while ($runSw.Elapsed.TotalSeconds -lt $pauseEnd) {
                if (Test-Path -LiteralPath $StopFile) { break }
                if ($targetDurationSec -gt 0 -and $runSw.Elapsed.TotalSeconds -ge $targetDurationSec) { break }
                Start-Sleep -Seconds ([math]::Min(1, $SampleIntervalSeconds))
            }
        }
    }
} catch [System.Management.Automation.PipelineStoppedException] {
    $stopReason = 'interrupted'
} catch {
    $hadUnhandledError = $true
    $unhandledErrorMessage = $_.Exception.Message
    $stopReason = 'harness-error'
    Write-Host "loadtest: ERROR - $unhandledErrorMessage" -ForegroundColor Red
} finally {
    $runSw.Stop()
    $endUtc = (Get-Date).ToUniversalTime()
    $actualDurationSec = [math]::Round($runSw.Elapsed.TotalSeconds, 2)
    $workDirEndMB = [math]::Round((Get-DirectoryBytes -Path $safeWorkDir) / 1MB, 2)
    $stateDirEndMB = [math]::Round((Get-DirectoryBytes -Path $stateDir) / 1MB, 2)
    $endAvailMB = Get-AvailableSystemMB
    $stateGrowthMBPerHour = if ($actualDurationSec -ge 60) {
        [math]::Round(($stateDirEndMB - $stateDirStartMB) / ($actualDurationSec / 3600.0), 3)
    } else {
        0.0
    }
    $stateGrowthDisplay = if ($actualDurationSec -ge 60) { "$stateGrowthMBPerHour MB/hour" } else { 'n/a (run < 60s)' }

    # First-half vs second-half process peak working-set trend.
    $firstHalfAvgWs = 0.0
    $secondHalfAvgWs = 0.0
    $wsTrendPct = 0.0
    if ($wsSamples.Count -ge 2) {
        $mid = [int][math]::Floor($wsSamples.Count / 2)
        $sum1 = 0.0; for ($i = 0; $i -lt $mid; $i++) { $sum1 += $wsSamples[$i] }
        $sum2 = 0.0; for ($i = $mid; $i -lt $wsSamples.Count; $i++) { $sum2 += $wsSamples[$i] }
        $firstHalfAvgWs = [math]::Round($sum1 / $mid, 2)
        $secondHalfAvgWs = [math]::Round($sum2 / ($wsSamples.Count - $mid), 2)
        if ($firstHalfAvgWs -gt 0) {
            $wsTrendPct = [math]::Round((($secondHalfAvgWs - $firstHalfAvgWs) / $firstHalfAvgWs) * 100.0, 2)
        }
    }

    $perOpSummary = New-Object System.Collections.Generic.List[object]
    foreach ($bucketKey in $opOrder) {
        $b = $opBuckets[$bucketKey]
        $arr = [double[]]$b.wallMsList.ToArray()
        $sumMs = 0.0
        foreach ($v in $arr) { $sumMs += $v }
        $avgMs = if ($arr.Count -gt 0) { [math]::Round($sumMs / $arr.Count, 2) } else { 0.0 }
        $minMs = if ($arr.Count -gt 0) { [math]::Round(($arr | Measure-Object -Minimum).Minimum, 2) } else { 0.0 }
        $maxMs = if ($arr.Count -gt 0) { [math]::Round(($arr | Measure-Object -Maximum).Maximum, 2) } else { 0.0 }
        $avgMBps = if ($b.totalBytes -gt 0 -and $sumMs -gt 0) { [math]::Round(($b.totalBytes / 1MB) / ($sumMs / 1000.0), 2) } else { 0.0 }
        $perOpSummary.Add([ordered]@{
            target     = $b.target
            opName     = $b.opName
            verb       = $b.verb
            count      = $b.count
            ok         = $b.ok
            failed     = $b.failed
            skipped    = $b.skipped
            minMs      = $minMs
            avgMs      = $avgMs
            p50Ms      = Get-Percentile -Values $arr -Percent 50
            p95Ms      = Get-Percentile -Values $arr -Percent 95
            p99Ms      = Get-Percentile -Values $arr -Percent 99
            maxMs      = $maxMs
            totalBytes = $b.totalBytes
            avgMBps    = $avgMBps
            peakWsMB   = [math]::Round($b.peakWsMB, 2)
            peakPrivMB = [math]::Round($b.peakPrivMB, 2)
            maxHandles = $b.maxHandles
        })
    }

    $perTargetSummary = [ordered]@{}
    foreach ($tp in $targetPlans) {
        $tName = [string]$tp.target
        $tb = $targetBuckets[$tName]
        $perTargetSummary[$tName] = [ordered]@{
            target         = $tb.target
            version        = $tb.version
            sha256         = $tb.sha256
            totalOps       = $tb.totalOps
            okOps          = $tb.okOps
            failedOps      = $tb.failedOps
            skippedOps     = $tb.skippedOps
            peakWsMB       = [math]::Round($tb.peakWsMB, 2)
            peakPrivMB     = [math]::Round($tb.peakPrivMB, 2)
            maxHandles     = $tb.maxHandles
            totalWallMs    = [math]::Round($tb.totalWallMs, 2)
            exitCodeCounts = $tb.exitCodeCounts
        }
    }

    $failureRatePct = if ($totalOps -gt 0) { [math]::Round(($failedOps / $totalOps) * 100.0, 3) } else { 0.0 }
    $verdictStr = if ($hadUnhandledError) { 'ERROR' } elseif ($failedOps -gt 0) { 'FAIL' } else { 'PASS' }
    $availDeltaMB = if ($startAvailMB -ge 0 -and $endAvailMB -ge 0) { [math]::Round($endAvailMB - $startAvailMB, 1) } else { 0.0 }
    $commanderMetricsSummary = if ($activeTargets.Contains('commander')) { Build-CommanderMetricsSummary -State $commanderMetricsState } else { $null }

    $summary = [ordered]@{
        schemaVersion         = 1
        runId                 = "run-$stamp"
        label                 = $Label
        workloadId            = [string]$workload.workloadId
        workloadSchemaVersion = [int]$workload.schemaVersion
        workloadSha256        = $workloadHash
        profile               = $Profile
        targets               = @($activeTargets.ToArray())
        skippedTargets        = @($skippedTargets.ToArray())
        includeInteractiveGui = [bool]$IncludeInteractiveGui.IsPresent
        filedoVersion         = $filedoVersion
        filedoCliVersion      = $cliVersion
        filedoSha256          = $exeHash
        filedoWinExe          = $winExePath
        filedoWinVersion      = $filedoWinVersion
        filedoWinSha256       = $winExeHash
        commanderExe          = $commanderExePath
        commanderVersion      = $commanderVersion
        commanderSha256       = $commanderExeHash
        commanderItems        = $commanderItems
        commanderMetrics      = $commanderMetricsSummary
        startedAtUtc          = $startUtc.ToString('o')
        finishedAtUtc         = $endUtc.ToString('o')
        actualDurationSec     = $actualDurationSec
        completedCycles       = $completedCycles
        totalOps              = $totalOps
        okOps                 = $okOps
        failedOps             = $failedOps
        skippedOps            = $skippedOps
        failureRatePct        = $failureRatePct
        exitCodeCounts        = $exitCodeCounts
        memoryStats           = [ordered]@{
            peakProcessWorkingSetMB = [math]::Round($peakProcWsMB, 2)
            peakProcessPrivateMB    = [math]::Round($peakProcPrivMB, 2)
            firstHalfAvgWsMB        = $firstHalfAvgWs
            secondHalfAvgWsMB       = $secondHalfAvgWs
            wsTrendPct              = $wsTrendPct
            startAvailSystemMB      = $startAvailMB
            endAvailSystemMB        = $endAvailMB
            minAvailSystemMB        = $minAvailMB
            availSystemDeltaMB      = $availDeltaMB
            workDirStartMB          = $workDirStartMB
            workDirEndMB            = $workDirEndMB
            stateDirStartMB         = $stateDirStartMB
            stateDirEndMB           = $stateDirEndMB
            stateGrowthMBPerHour    = $stateGrowthMBPerHour
        }
        perTarget             = $perTargetSummary
        perOperation          = @($perOpSummary.ToArray())
        verdict               = $verdictStr
        stopReason            = $stopReason
        errorMessage          = $unhandledErrorMessage
    }
    Write-Utf8File -Path $summaryPath -Text ($summary | ConvertTo-Json -Depth 8)

    $exeHashShort = if ($exeHash.Length -ge 12) { $exeHash.Substring(0, 12) } else { 'n/a' }
    $winHashShort = if ($winExeHash.Length -ge 12) { $winExeHash.Substring(0, 12) } else { 'n/a' }
    $cmdHashShort = if ($commanderExeHash.Length -ge 12) { $commanderExeHash.Substring(0, 12) } else { 'n/a' }
    $wlHashShort = if ($workloadHash.Length -ge 12) { $workloadHash.Substring(0, 12) } else { 'n/a' }
    $targetsLine = $activeTargets -join ', '
    if ($skippedTargets.Count -gt 0) {
        $targetsLine += ' (skipped: ' + (($skippedTargets | ForEach-Object { [string]$_.target }) -join ', ') + ')'
    }

    $lines = New-Object System.Collections.Generic.List[string]
    $lines.Add('FileDO Long-Duration Load Test Report')
    $lines.Add('=====================================')
    $lines.Add("Run ID         : run-$stamp$(if ($Label) { " ($Label)" } else { '' })")
    $lines.Add("Verdict        : $verdictStr")
    $lines.Add("Stop reason    : $stopReason")
    $lines.Add("Targets        : $targetsLine")
    if ($exePath) {
        $lines.Add("FileDO CLI     : $filedoVersion (CLI $cliVersion, sha256 $exeHashShort)")
    }
    if ($winExePath) {
        $lines.Add("FileDO Win     : $filedoWinVersion (sha256 $winHashShort)")
    }
    if ($commanderExePath) {
        $lines.Add("Commander      : $commanderVersion (sha256 $cmdHashShort, items=$commanderItems)")
    }
    $lines.Add("Workload       : $($workload.workloadId) (v$($workload.schemaVersion)) | profile=$Profile | sha256 $wlHashShort")
    $lines.Add("Started (UTC)  : $($startUtc.ToString('o'))")
    $lines.Add("Finished (UTC) : $($endUtc.ToString('o'))")
    $lines.Add("Duration       : $actualDurationSec s ($([math]::Round($actualDurationSec / 3600.0, 3)) h)")
    $lines.Add("Cycles         : $completedCycles")
    $lines.Add("Operations     : $totalOps total | $okOps ok | $failedOps failed | $skippedOps skipped ($failureRatePct %)")
    if ($unhandledErrorMessage) {
        $lines.Add("Harness error  : $unhandledErrorMessage")
    }
    $lines.Add('')
    $lines.Add('Per-target summary')
    $lines.Add('------------------')
    $lines.Add(('{0,-10} {1,-12} {2,6} {3,6} {4,7} {5,9} {6,9} {7,8} {8,10}' -f 'Target', 'Version', 'Ops', 'Fail', 'Skip', 'PeakWS', 'PeakPriv', 'Handles', 'WallMs'))
    $lines.Add(('{0,-10} {1,-12} {2,6} {3,6} {4,7} {5,9} {6,9} {7,8} {8,10}' -f '------', '-------', '---', '----', '----', '------', '--------', '-------', '------'))
    foreach ($tKey in $perTargetSummary.Keys) {
        $tr = $perTargetSummary[$tKey]
        $lines.Add(('{0,-10} {1,-12} {2,6} {3,6} {4,7} {5,9:F2} {6,9:F2} {7,8} {8,10:F1}' -f
            $tr.target, $tr.version, $tr.totalOps, $tr.failedOps, $tr.skippedOps, $tr.peakWsMB, $tr.peakPrivMB, $tr.maxHandles, $tr.totalWallMs))
    }
    $lines.Add('')
    $lines.Add('Memory and disk trends')
    $lines.Add('----------------------')
    $lines.Add("Process peak working set : $([math]::Round($peakProcWsMB, 2)) MB")
    $lines.Add("Process peak private mem : $([math]::Round($peakProcPrivMB, 2)) MB")
    $lines.Add("Process WS trend (1H->2H): $firstHalfAvgWs MB -> $secondHalfAvgWs MB ($wsTrendPct %)")
    $lines.Add("System avail RAM         : $startAvailMB MB -> $endAvailMB MB (min $minAvailMB MB, delta $availDeltaMB MB)")
    $lines.Add("WorkDir size             : $workDirStartMB MB -> $workDirEndMB MB")
    $lines.Add("FILEDO_STATE_DIR size    : $stateDirStartMB MB -> $stateDirEndMB MB ($stateGrowthDisplay)")
    $lines.Add('')
    $lines.Add('Per-operation metrics')
    $lines.Add('---------------------')
    $lines.Add(('{0,-9} {1,-18} {2,6} {3,6} {4,9} {5,9} {6,9} {7,9} {8,9} {9,9} {10,8}' -f 'Target', 'Operation', 'Count', 'Fail', 'AvgMs', 'P50Ms', 'P95Ms', 'MaxMs', 'AvgMB/s', 'PeakWS', 'Handles'))
    $lines.Add(('{0,-9} {1,-18} {2,6} {3,6} {4,9} {5,9} {6,9} {7,9} {8,9} {9,9} {10,8}' -f '------', '---------', '-----', '----', '-----', '-----', '-----', '-----', '-------', '------', '-------'))
    foreach ($row in $perOpSummary) {
        $lines.Add(('{0,-9} {1,-18} {2,6} {3,6} {4,9:F2} {5,9:F2} {6,9:F2} {7,9:F2} {8,9:F2} {9,9:F2} {10,8}' -f
            $row.target, $row.opName, $row.count, $row.failed, $row.avgMs, $row.p50Ms, $row.p95Ms, $row.maxMs, $row.avgMBps, $row.peakWsMB, $row.maxHandles))
    }
    if ($null -ne $commanderMetricsSummary) {
        $lines.Add('')
        $lines.Add('Commander benchmark metrics')
        $lines.Add('---------------------------')
        $cmScale = if ($commanderMetricsSummary.scalePercent -gt 0) { "$($commanderMetricsSummary.scalePercent)%" } else { 'n/a' }
        $cmLang = if ($commanderMetricsSummary.language) { $commanderMetricsSummary.language } else { 'n/a' }
        $cmTier = if ($commanderMetricsSummary.renderTier) { $commanderMetricsSummary.renderTier } else { 'n/a' }
        $lines.Add("  items=$($commanderMetricsSummary.items) | commands=$($commanderMetricsSummary.commandCount) | scale=$cmScale | lang=$cmLang | renderTier=$cmTier")
        $lines.Add(('{0,-22} {1,6} {2,10} {3,10} {4,10}' -f 'Metric', 'Count', 'P50(ms)', 'P95(ms)', 'Max(ms)'))
        $lines.Add(('{0,-22} {1,6} {2,10} {3,10} {4,10}' -f '------', '-----', '-------', '-------', '-------'))
        foreach ($mName in @('startToFirstFrameMs', 'frameMs', 'renderMs', 'pageMs', 'folderReadMs', 'folderShowMs')) {
            $ms = $commanderMetricsSummary[$mName]
            $p50Txt = if ($null -ne $ms.p50) { ('{0:F3}' -f $ms.p50) } else { 'n/a' }
            $p95Txt = if ($null -ne $ms.p95) { ('{0:F3}' -f $ms.p95) } else { 'n/a' }
            $maxTxt = if ($null -ne $ms.max) { ('{0:F3}' -f $ms.max) } else { 'n/a' }
            $lines.Add(('{0,-22} {1,6} {2,10} {3,10} {4,10}' -f $mName, $ms.count, $p50Txt, $p95Txt, $maxTxt))
        }
    }
    if ($preservedSelftestLogs.Count -gt 0) {
        $lines.Add('')
        $lines.Add('Preserved failing selftest logs')
        $lines.Add('-------------------------------')
        foreach ($relLog in $preservedSelftestLogs) {
            $lines.Add("  $relLog")
        }
    }
    $lines.Add('')
    $lines.Add('Raw artifacts')
    $lines.Add('-------------')
    $lines.Add("  events.jsonl  : $eventsPath")
    $lines.Add("  memory.csv    : $memoryPath")
    $lines.Add("  summary.json  : $summaryPath")
    $lines.Add("  run-meta.json : $metaPath")
    $lines.Add('')
    $lines.Add('Compare with a future run:')
    $lines.Add("  COMPARE.cmd `"$fullOutDir`" `"<path-to-next-run-folder>`"")
    Write-Utf8File -Path $reportPath -Text (($lines -join "`r`n") + "`r`n")

    if (-not $KeepWorkData) {
        try {
            Remove-OwnedDir -BaseWorkDir $safeWorkDir -SubPath $safeWorkDir
        } catch {
            Write-Host "loadtest: warning - could not remove WorkDir '$safeWorkDir': $($_.Exception.Message)" -ForegroundColor Yellow
        }
    }
}

Write-Host "loadtest: $verdictStr (cycles=$completedCycles, ops=$totalOps, failed=$failedOps, reason=$stopReason)"
Write-Host "  Report: $reportPath"
if ($hadUnhandledError -or $failedOps -gt 0) {
    exit 1
}
exit 0
