#Requires -Version 5.1
<#
.SYNOPSIS
  Compares two FileDO load test run folders (baseline vs candidate).

.DESCRIPTION
  Reads summary.json from each run folder (or direct summary.json path), checks
  workload and target comparability, computes per-target, per-operation
  (p50/p95/max latency, throughput, failures, memory/handle peaks), state-dir
  growth, and Commander startup/frame deltas when present, and writes
  compare.json and compare-report.txt. Backwards compatible with legacy v1
  CLI-only run folders. Works in PowerShell 5.1 and 7.

  Exit codes:
    0  comparison written successfully
    2  missing or invalid input summary
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [string]$Baseline,
    [Parameter(Mandatory = $true, Position = 1)]
    [string]$Candidate,
    [string]$OutDir = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$script:Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
$script:KnownTargets = @('cli', 'win', 'commander')

# The shared FileDO wrapper exists only in a repository checkout; the portable package stays native.
$filedoHelper = Join-Path (Split-Path $PSScriptRoot -Parent) 'filedo-cli.ps1'
if ((Test-Path -LiteralPath (Join-Path $PSScriptRoot '..\..\go.mod')) -and (Test-Path -LiteralPath $filedoHelper)) { . $filedoHelper }

function Test-ComparePath([string]$Path) {
    if (Test-Path Function:\Test-FileDoPath) { return (Test-FileDoPath -Path $Path) }
    return (Test-Path -LiteralPath $Path)
}

function Get-PropValue($Obj, [string]$Name, $Default = $null) {
    if ($null -eq $Obj) {
        return $Default
    }
    $p = $Obj.PSObject.Properties[$Name]
    if ($null -ne $p -and $null -ne $p.Value) {
        return $p.Value
    }
    return $Default
}

function Resolve-SummaryPath([string]$InputPath) {
    if (-not (Test-ComparePath $InputPath)) {
        Write-Host "compare-runs: REFUSED - path not found: $InputPath" -ForegroundColor Yellow
        exit 2
    }
    $item = Get-Item -LiteralPath $InputPath
    if ($item.PSIsContainer) {
        $p = Join-Path $item.FullName 'summary.json'
        if (-not (Test-ComparePath $p)) {
            Write-Host "compare-runs: REFUSED - summary.json not found in $InputPath" -ForegroundColor Yellow
            exit 2
        }
        return $p
    }
    return $item.FullName
}

function Load-Summary([string]$Path) {
    try {
        $obj = Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json -ErrorAction Stop
    } catch {
        Write-Host "compare-runs: REFUSED - invalid JSON in ${Path}: $($_.Exception.Message)" -ForegroundColor Yellow
        exit 2
    }
    $schemaVer = Get-PropValue $obj 'schemaVersion' $null
    if ($null -eq $obj -or $schemaVer -ne 1) {
        Write-Host "compare-runs: REFUSED - unsupported schemaVersion in $Path" -ForegroundColor Yellow
        exit 2
    }
    return $obj
}

function Get-PctDelta([double]$Base, [double]$Cand) {
    if ($Base -eq 0) {
        return 0.0
    }
    return [math]::Round((($Cand - $Base) / $Base) * 100.0, 2)
}

function Get-RunTargets($Summary) {
    $list = New-Object System.Collections.Generic.List[string]
    $rawTargets = Get-PropValue $Summary 'targets' $null
    if ($null -ne $rawTargets) {
        foreach ($t in @($rawTargets)) {
            $n = ([string]$t).Trim().ToLowerInvariant()
            if ($n.Length -gt 0 -and -not $list.Contains($n)) {
                $list.Add($n)
            }
        }
    }
    if ($list.Count -eq 0) {
        $pt = Get-PropValue $Summary 'perTarget' $null
        if ($null -ne $pt) {
            foreach ($prop in $pt.PSObject.Properties) {
                $n = ([string]$prop.Name).Trim().ToLowerInvariant()
                if ($n.Length -gt 0 -and -not $list.Contains($n)) {
                    $list.Add($n)
                }
            }
        }
    }
    if ($list.Count -eq 0) {
        $list.Add('cli')
    }
    return [string[]]@($list.ToArray())
}

function Get-RunMaxHandles($Summary) {
    $maxH = 0
    $pt = Get-PropValue $Summary 'perTarget' $null
    if ($null -ne $pt) {
        foreach ($prop in $pt.PSObject.Properties) {
            $h = [int](Get-PropValue $prop.Value 'maxHandles' 0)
            if ($h -gt $maxH) { $maxH = $h }
        }
    }
    $ops = Get-PropValue $Summary 'perOperation' @()
    foreach ($o in @($ops)) {
        $h = [int](Get-PropValue $o 'maxHandles' 0)
        if ($h -gt $maxH) { $maxH = $h }
    }
    return $maxH
}

function Get-TargetSnapshot($Summary, [string]$TargetName) {
    $pt = Get-PropValue $Summary 'perTarget' $null
    if ($null -ne $pt) {
        $tp = $pt.PSObject.Properties[$TargetName]
        if ($null -ne $tp -and $null -ne $tp.Value) {
            $tv = $tp.Value
            return [ordered]@{
                target      = $TargetName
                version     = [string](Get-PropValue $tv 'version' 'unknown')
                totalOps    = [int](Get-PropValue $tv 'totalOps' 0)
                okOps       = [int](Get-PropValue $tv 'okOps' 0)
                failedOps   = [int](Get-PropValue $tv 'failedOps' 0)
                skippedOps  = [int](Get-PropValue $tv 'skippedOps' 0)
                peakWsMB    = [math]::Round([double](Get-PropValue $tv 'peakWsMB' 0.0), 2)
                peakPrivMB  = [math]::Round([double](Get-PropValue $tv 'peakPrivMB' 0.0), 2)
                maxHandles  = [int](Get-PropValue $tv 'maxHandles' 0)
                totalWallMs = [math]::Round([double](Get-PropValue $tv 'totalWallMs' 0.0), 2)
            }
        }
    }
    # Legacy v1 CLI-only synthesis when perTarget is absent.
    $runTargets = Get-RunTargets -Summary $Summary
    if ($TargetName -eq 'cli' -and ($runTargets -contains 'cli')) {
        $mem = Get-PropValue $Summary 'memoryStats' $null
        $totalWall = 0.0
        $maxH = 0
        foreach ($o in @(Get-PropValue $Summary 'perOperation' @())) {
            $oTgt = ([string](Get-PropValue $o 'target' 'cli')).ToLowerInvariant()
            if ($oTgt -ne 'cli') { continue }
            $avgMs = [double](Get-PropValue $o 'avgMs' 0.0)
            $cnt = [int](Get-PropValue $o 'count' 0)
            $totalWall += ($avgMs * $cnt)
            $h = [int](Get-PropValue $o 'maxHandles' 0)
            if ($h -gt $maxH) { $maxH = $h }
        }
        return [ordered]@{
            target      = 'cli'
            version     = [string](Get-PropValue $Summary 'filedoVersion' 'unknown')
            totalOps    = [int](Get-PropValue $Summary 'totalOps' 0)
            okOps       = [int](Get-PropValue $Summary 'okOps' 0)
            failedOps   = [int](Get-PropValue $Summary 'failedOps' 0)
            skippedOps  = [int](Get-PropValue $Summary 'skippedOps' 0)
            peakWsMB    = [math]::Round([double](Get-PropValue $mem 'peakProcessWorkingSetMB' 0.0), 2)
            peakPrivMB  = [math]::Round([double](Get-PropValue $mem 'peakProcessPrivateMB' 0.0), 2)
            maxHandles  = $maxH
            totalWallMs = [math]::Round($totalWall, 2)
        }
    }
    return $null
}

function Compare-CommanderSeries($BaseCm, $CandCm, [string]$SeriesName) {
    $bSeries = Get-PropValue $BaseCm $SeriesName $null
    $cSeries = Get-PropValue $CandCm $SeriesName $null
    $bCnt = [int](Get-PropValue $bSeries 'count' 0)
    $cCnt = [int](Get-PropValue $cSeries 'count' 0)
    $bP50 = Get-PropValue $bSeries 'p50' $null
    $cP50 = Get-PropValue $cSeries 'p50' $null
    $bP95 = Get-PropValue $bSeries 'p95' $null
    $cP95 = Get-PropValue $cSeries 'p95' $null
    $bMax = Get-PropValue $bSeries 'max' $null
    $cMax = Get-PropValue $cSeries 'max' $null

    if ($bCnt -le 0 -and $cCnt -le 0) {
        return [ordered]@{
            metric      = $SeriesName
            comparable  = $false
            status      = 'NO_DATA'
            baseCount   = 0
            candCount   = 0
            baseP50Ms   = $null
            candP50Ms   = $null
            p50DeltaPct = 0.0
            baseP95Ms   = $null
            candP95Ms   = $null
            p95DeltaPct = 0.0
            baseMaxMs   = $null
            candMaxMs   = $null
            maxDeltaPct = 0.0
        }
    }
    if ($bCnt -le 0 -or $cCnt -le 0) {
        return [ordered]@{
            metric      = $SeriesName
            comparable  = $false
            status      = if ($bCnt -le 0) { 'ONLY_CANDIDATE' } else { 'ONLY_BASELINE' }
            baseCount   = $bCnt
            candCount   = $cCnt
            baseP50Ms   = if ($null -ne $bP50) { [math]::Round([double]$bP50, 3) } else { $null }
            candP50Ms   = if ($null -ne $cP50) { [math]::Round([double]$cP50, 3) } else { $null }
            p50DeltaPct = 0.0
            baseP95Ms   = if ($null -ne $bP95) { [math]::Round([double]$bP95, 3) } else { $null }
            candP95Ms   = if ($null -ne $cP95) { [math]::Round([double]$cP95, 3) } else { $null }
            p95DeltaPct = 0.0
            baseMaxMs   = if ($null -ne $bMax) { [math]::Round([double]$bMax, 3) } else { $null }
            candMaxMs   = if ($null -ne $cMax) { [math]::Round([double]$cMax, 3) } else { $null }
            maxDeltaPct = 0.0
        }
    }

    $bP50D = if ($null -ne $bP50) { [math]::Round([double]$bP50, 3) } else { 0.0 }
    $cP50D = if ($null -ne $cP50) { [math]::Round([double]$cP50, 3) } else { 0.0 }
    $bP95D = if ($null -ne $bP95) { [math]::Round([double]$bP95, 3) } else { 0.0 }
    $cP95D = if ($null -ne $cP95) { [math]::Round([double]$cP95, 3) } else { 0.0 }
    $bMaxD = if ($null -ne $bMax) { [math]::Round([double]$bMax, 3) } else { 0.0 }
    $cMaxD = if ($null -ne $cMax) { [math]::Round([double]$cMax, 3) } else { 0.0 }

    $p50Pct = Get-PctDelta -Base $bP50D -Cand $cP50D
    $p95Pct = Get-PctDelta -Base $bP95D -Cand $cP95D
    $maxPct = Get-PctDelta -Base $bMaxD -Cand $cMaxD

    $status = 'FLAT'
    if ($p95Pct -le -10.0) {
        $status = 'FASTER'
    } elseif ($p95Pct -ge 10.0) {
        $status = 'SLOWER'
    }

    return [ordered]@{
        metric      = $SeriesName
        comparable  = $true
        status      = $status
        baseCount   = $bCnt
        candCount   = $cCnt
        baseP50Ms   = $bP50D
        candP50Ms   = $cP50D
        p50DeltaPct = $p50Pct
        baseP95Ms   = $bP95D
        candP95Ms   = $cP95D
        p95DeltaPct = $p95Pct
        baseMaxMs   = $bMaxD
        candMaxMs   = $cMaxD
        maxDeltaPct = $maxPct
    }
}

function Format-OptNum($Value, [string]$Fmt = '{0:F3}') {
    if ($null -eq $Value) {
        return 'n/a'
    }
    return ($Fmt -f [double]$Value)
}

$basePath = Resolve-SummaryPath -InputPath $Baseline
$candPath = Resolve-SummaryPath -InputPath $Candidate
$base = Load-Summary -Path $basePath
$cand = Load-Summary -Path $candPath

$baseTargets = @(Get-RunTargets -Summary $base)
$candTargets = @(Get-RunTargets -Summary $cand)
$allTargets = New-Object System.Collections.Generic.List[string]
foreach ($kt in $script:KnownTargets) {
    if (($baseTargets -contains $kt) -or ($candTargets -contains $kt)) {
        $allTargets.Add($kt)
    }
}
foreach ($t in ($baseTargets + $candTargets)) {
    if (-not $allTargets.Contains($t)) {
        $allTargets.Add($t)
    }
}

$warnings = New-Object System.Collections.Generic.List[string]
$baseWlId = [string](Get-PropValue $base 'workloadId' '')
$candWlId = [string](Get-PropValue $cand 'workloadId' '')
if ($baseWlId -ne $candWlId) {
    $warnings.Add("workloadId differs: baseline='$baseWlId' candidate='$candWlId'")
}
$baseWlSha = [string](Get-PropValue $base 'workloadSha256' '')
$candWlSha = [string](Get-PropValue $cand 'workloadSha256' '')
if ($baseWlSha -ne $candWlSha) {
    $warnings.Add("workloadSha256 differs: baseline='$baseWlSha' candidate='$candWlSha'")
}
$baseProfile = [string](Get-PropValue $base 'profile' '')
$candProfile = [string](Get-PropValue $cand 'profile' '')
if ($baseProfile -ne $candProfile) {
    $warnings.Add("profile differs: baseline='$baseProfile' candidate='$candProfile'")
}
$baseTargetSet = (@($baseTargets | Sort-Object)) -join ','
$candTargetSet = (@($candTargets | Sort-Object)) -join ','
if ($baseTargetSet -ne $candTargetSet) {
    $warnings.Add("targets differ: baseline='$baseTargetSet' candidate='$candTargetSet'")
}

$targetDeltas = [ordered]@{}
foreach ($tName in $allTargets) {
    $bt = Get-TargetSnapshot -Summary $base -TargetName $tName
    $ct = Get-TargetSnapshot -Summary $cand -TargetName $tName
    if ($null -eq $bt -or $null -eq $ct) {
        $targetDeltas[$tName] = [ordered]@{
            target     = $tName
            comparable = $false
            status     = if ($null -eq $bt) { 'ONLY_CANDIDATE' } else { 'ONLY_BASELINE' }
            baseline   = $bt
            candidate  = $ct
            delta      = $null
        }
        continue
    }

    $tStatus = 'COMPARED'
    if ($ct.failedOps -gt $bt.failedOps) {
        $tStatus = 'REGRESSED_ERRORS'
    } elseif ($ct.failedOps -lt $bt.failedOps) {
        $tStatus = 'IMPROVED_ERRORS'
    }
    $targetDeltas[$tName] = [ordered]@{
        target     = $tName
        comparable = $true
        status     = $tStatus
        baseline   = $bt
        candidate  = $ct
        delta      = [ordered]@{
            failedOpsDelta   = ($ct.failedOps - $bt.failedOps)
            peakWsMBDelta    = [math]::Round(($ct.peakWsMB - $bt.peakWsMB), 2)
            peakWsPct        = Get-PctDelta -Base $bt.peakWsMB -Cand $ct.peakWsMB
            peakPrivMBDelta  = [math]::Round(($ct.peakPrivMB - $bt.peakPrivMB), 2)
            peakPrivPct      = Get-PctDelta -Base $bt.peakPrivMB -Cand $ct.peakPrivMB
            maxHandlesDelta  = ($ct.maxHandles - $bt.maxHandles)
            totalWallMsDelta = [math]::Round(($ct.totalWallMs - $bt.totalWallMs), 2)
            totalWallPct     = Get-PctDelta -Base $bt.totalWallMs -Cand $ct.totalWallMs
        }
    }
}

$baseOps = @{}
$candOps = @{}
$allOpKeys = New-Object System.Collections.Generic.List[string]
foreach ($o in @(Get-PropValue $base 'perOperation' @())) {
    $t = ([string](Get-PropValue $o 'target' 'cli')).ToLowerInvariant()
    $n = [string](Get-PropValue $o 'opName' '')
    $k = "${t}::${n}"
    $baseOps[$k] = $o
    if (-not $allOpKeys.Contains($k)) { $allOpKeys.Add($k) }
}
foreach ($o in @(Get-PropValue $cand 'perOperation' @())) {
    $t = ([string](Get-PropValue $o 'target' 'cli')).ToLowerInvariant()
    $n = [string](Get-PropValue $o 'opName' '')
    $k = "${t}::${n}"
    $candOps[$k] = $o
    if (-not $allOpKeys.Contains($k)) { $allOpKeys.Add($k) }
}

$opDeltas = New-Object System.Collections.Generic.List[object]
foreach ($k in $allOpKeys) {
    $sepIdx = $k.IndexOf('::')
    $t = $k.Substring(0, $sepIdx)
    $n = $k.Substring($sepIdx + 2)
    $b = if ($baseOps.ContainsKey($k)) { $baseOps[$k] } else { $null }
    $c = if ($candOps.ContainsKey($k)) { $candOps[$k] } else { $null }

    $bP50 = if ($null -ne $b) { [double](Get-PropValue $b 'p50Ms' 0.0) } else { 0.0 }
    $cP50 = if ($null -ne $c) { [double](Get-PropValue $c 'p50Ms' 0.0) } else { 0.0 }
    $bP95 = if ($null -ne $b) { [double](Get-PropValue $b 'p95Ms' 0.0) } else { 0.0 }
    $cP95 = if ($null -ne $c) { [double](Get-PropValue $c 'p95Ms' 0.0) } else { 0.0 }
    $bMax = if ($null -ne $b) { [double](Get-PropValue $b 'maxMs' 0.0) } else { 0.0 }
    $cMax = if ($null -ne $c) { [double](Get-PropValue $c 'maxMs' 0.0) } else { 0.0 }
    $bMbps = if ($null -ne $b) { [double](Get-PropValue $b 'avgMBps' 0.0) } else { 0.0 }
    $cMbps = if ($null -ne $c) { [double](Get-PropValue $c 'avgMBps' 0.0) } else { 0.0 }
    $bFail = if ($null -ne $b) { [int](Get-PropValue $b 'failed' 0) } else { 0 }
    $cFail = if ($null -ne $c) { [int](Get-PropValue $c 'failed' 0) } else { 0 }
    $bSkip = if ($null -ne $b) { [int](Get-PropValue $b 'skipped' 0) } else { 0 }
    $cSkip = if ($null -ne $c) { [int](Get-PropValue $c 'skipped' 0) } else { 0 }
    $bWs = if ($null -ne $b) { [double](Get-PropValue $b 'peakWsMB' 0.0) } else { 0.0 }
    $cWs = if ($null -ne $c) { [double](Get-PropValue $c 'peakWsMB' 0.0) } else { 0.0 }
    $bPriv = if ($null -ne $b) { [double](Get-PropValue $b 'peakPrivMB' 0.0) } else { 0.0 }
    $cPriv = if ($null -ne $c) { [double](Get-PropValue $c 'peakPrivMB' 0.0) } else { 0.0 }
    $bHdl = if ($null -ne $b) { [int](Get-PropValue $b 'maxHandles' 0) } else { 0 }
    $cHdl = if ($null -ne $c) { [int](Get-PropValue $c 'maxHandles' 0) } else { 0 }

    if ($null -eq $b -or $null -eq $c) {
        $opDeltas.Add([ordered]@{
            target         = $t
            opName         = $n
            comparable     = $false
            status         = if ($null -eq $b) { 'ONLY_CANDIDATE' } else { 'ONLY_BASELINE' }
            baseP50Ms      = $bP50
            candP50Ms      = $cP50
            p50DeltaPct    = 0.0
            baseP95Ms      = $bP95
            candP95Ms      = $cP95
            p95DeltaPct    = 0.0
            baseMaxMs      = $bMax
            candMaxMs      = $cMax
            maxDeltaPct    = 0.0
            baseAvgMBps    = $bMbps
            candAvgMBps    = $cMbps
            mbpsDeltaPct   = 0.0
            baseFailed     = $bFail
            candFailed     = $cFail
            baseSkipped    = $bSkip
            candSkipped    = $cSkip
            basePeakWsMB   = $bWs
            candPeakWsMB   = $cWs
            basePeakPrivMB = $bPriv
            candPeakPrivMB = $cPriv
            baseMaxHandles = $bHdl
            candMaxHandles = $cHdl
        })
        continue
    }

    $p50Pct = Get-PctDelta -Base $bP50 -Cand $cP50
    $p95Pct = Get-PctDelta -Base $bP95 -Cand $cP95
    $maxPct = Get-PctDelta -Base $bMax -Cand $cMax
    $mbpsPct = Get-PctDelta -Base $bMbps -Cand $cMbps

    $status = 'FLAT'
    if ($cFail -gt $bFail) {
        $status = 'REGRESSED_ERRORS'
    } elseif ($p95Pct -le -10.0) {
        $status = 'FASTER'
    } elseif ($p95Pct -ge 10.0) {
        $status = 'SLOWER'
    }

    $opDeltas.Add([ordered]@{
        target         = $t
        opName         = $n
        comparable     = $true
        status         = $status
        baseP50Ms      = $bP50
        candP50Ms      = $cP50
        p50DeltaPct    = $p50Pct
        baseP95Ms      = $bP95
        candP95Ms      = $cP95
        p95DeltaPct    = $p95Pct
        baseMaxMs      = $bMax
        candMaxMs      = $cMax
        maxDeltaPct    = $maxPct
        baseAvgMBps    = $bMbps
        candAvgMBps    = $cMbps
        mbpsDeltaPct   = $mbpsPct
        baseFailed     = $bFail
        candFailed     = $cFail
        baseSkipped    = $bSkip
        candSkipped    = $cSkip
        basePeakWsMB   = $bWs
        candPeakWsMB   = $cWs
        basePeakPrivMB = $bPriv
        candPeakPrivMB = $cPriv
        baseMaxHandles = $bHdl
        candMaxHandles = $cHdl
    })
}

$baseCm = Get-PropValue $base 'commanderMetrics' $null
$candCm = Get-PropValue $cand 'commanderMetrics' $null
$commanderDelta = $null
if ($null -ne $baseCm -or $null -ne $candCm) {
    $bItems = [int](Get-PropValue $baseCm 'items' 0)
    $cItems = [int](Get-PropValue $candCm 'items' 0)
    if ($bItems -gt 0 -and $cItems -gt 0 -and $bItems -ne $cItems) {
        $warnings.Add("commanderItems differs: baseline=$bItems candidate=$cItems")
    }
    $cmSeriesList = New-Object System.Collections.Generic.List[object]
    foreach ($sName in @('startToFirstFrameMs', 'frameMs', 'renderMs', 'pageMs', 'folderReadMs', 'folderShowMs')) {
        $cmSeriesList.Add((Compare-CommanderSeries -BaseCm $baseCm -CandCm $candCm -SeriesName $sName))
    }
    $commanderDelta = [ordered]@{
        baseItems        = $bItems
        candItems        = $cItems
        baseCommandCount = [int](Get-PropValue $baseCm 'commandCount' 0)
        candCommandCount = [int](Get-PropValue $candCm 'commandCount' 0)
        baseScalePercent = [int](Get-PropValue $baseCm 'scalePercent' 0)
        candScalePercent = [int](Get-PropValue $candCm 'scalePercent' 0)
        series           = @($cmSeriesList.ToArray())
    }
}

$memB = Get-PropValue $base 'memoryStats' $null
$memC = Get-PropValue $cand 'memoryStats' $null
$basePeakWs = [double](Get-PropValue $memB 'peakProcessWorkingSetMB' 0.0)
$candPeakWs = [double](Get-PropValue $memC 'peakProcessWorkingSetMB' 0.0)
$basePeakPriv = [double](Get-PropValue $memB 'peakProcessPrivateMB' 0.0)
$candPeakPriv = [double](Get-PropValue $memC 'peakProcessPrivateMB' 0.0)
$baseStateGrowth = [double](Get-PropValue $memB 'stateGrowthMBPerHour' 0.0)
$candStateGrowth = [double](Get-PropValue $memC 'stateGrowthMBPerHour' 0.0)
$baseMaxHdl = Get-RunMaxHandles -Summary $base
$candMaxHdl = Get-RunMaxHandles -Summary $cand

$compareObj = [ordered]@{
    schemaVersion  = 1
    comparable     = ($warnings.Count -eq 0)
    warnings       = @($warnings.ToArray())
    baseline       = [ordered]@{
        runId            = [string](Get-PropValue $base 'runId' '')
        label            = [string](Get-PropValue $base 'label' '')
        targets          = @($baseTargets)
        filedoVersion    = [string](Get-PropValue $base 'filedoVersion' 'unknown')
        filedoWinVersion = [string](Get-PropValue $base 'filedoWinVersion' 'not-run')
        commanderVersion = [string](Get-PropValue $base 'commanderVersion' 'not-run')
        profile          = $baseProfile
        durationSec      = [double](Get-PropValue $base 'actualDurationSec' 0.0)
        cycles           = [int](Get-PropValue $base 'completedCycles' 0)
        totalOps         = [int](Get-PropValue $base 'totalOps' 0)
        failedOps        = [int](Get-PropValue $base 'failedOps' 0)
        skippedOps       = [int](Get-PropValue $base 'skippedOps' 0)
        failureRatePct   = [double](Get-PropValue $base 'failureRatePct' 0.0)
        peakWsMB         = $basePeakWs
        peakPrivMB       = $basePeakPriv
        maxHandles       = $baseMaxHdl
        stateGrowthMBHr  = $baseStateGrowth
    }
    candidate      = [ordered]@{
        runId            = [string](Get-PropValue $cand 'runId' '')
        label            = [string](Get-PropValue $cand 'label' '')
        targets          = @($candTargets)
        filedoVersion    = [string](Get-PropValue $cand 'filedoVersion' 'unknown')
        filedoWinVersion = [string](Get-PropValue $cand 'filedoWinVersion' 'not-run')
        commanderVersion = [string](Get-PropValue $cand 'commanderVersion' 'not-run')
        profile          = $candProfile
        durationSec      = [double](Get-PropValue $cand 'actualDurationSec' 0.0)
        cycles           = [int](Get-PropValue $cand 'completedCycles' 0)
        totalOps         = [int](Get-PropValue $cand 'totalOps' 0)
        failedOps        = [int](Get-PropValue $cand 'failedOps' 0)
        skippedOps       = [int](Get-PropValue $cand 'skippedOps' 0)
        failureRatePct   = [double](Get-PropValue $cand 'failureRatePct' 0.0)
        peakWsMB         = $candPeakWs
        peakPrivMB       = $candPeakPriv
        maxHandles       = $candMaxHdl
        stateGrowthMBHr  = $candStateGrowth
    }
    memoryDelta    = [ordered]@{
        peakWsMBDelta      = [math]::Round(($candPeakWs - $basePeakWs), 2)
        peakWsPct          = Get-PctDelta -Base $basePeakWs -Cand $candPeakWs
        peakPrivMBDelta    = [math]::Round(($candPeakPriv - $basePeakPriv), 2)
        peakPrivPct        = Get-PctDelta -Base $basePeakPriv -Cand $candPeakPriv
        maxHandlesDelta    = ($candMaxHdl - $baseMaxHdl)
        stateGrowthDeltaHr = [math]::Round(($candStateGrowth - $baseStateGrowth), 3)
    }
    targets        = $targetDeltas
    operations     = @($opDeltas.ToArray())
    commanderDelta = $commanderDelta
}

if ([string]::IsNullOrWhiteSpace($OutDir)) {
    $OutDir = Split-Path -Path $candPath -Parent
}
if (Test-Path Function:\New-FileDoDirectory) { New-FileDoDirectory -Path $OutDir }
else { [System.IO.Directory]::CreateDirectory($OutDir) | Out-Null }
$jsonOut = Join-Path $OutDir 'compare.json'
$txtOut = Join-Path $OutDir 'compare-report.txt'
[System.IO.File]::WriteAllText($jsonOut, ($compareObj | ConvertTo-Json -Depth 10), $script:Utf8NoBom)

$baseInfo = $compareObj.baseline
$candInfo = $compareObj.candidate
$baseVerParts = New-Object System.Collections.Generic.List[string]
$candVerParts = New-Object System.Collections.Generic.List[string]
if ($baseTargets -contains 'cli') { $baseVerParts.Add("cli=$($baseInfo.filedoVersion)") }
if ($baseTargets -contains 'win') { $baseVerParts.Add("win=$($baseInfo.filedoWinVersion)") }
if ($baseTargets -contains 'commander') { $baseVerParts.Add("commander=$($baseInfo.commanderVersion)") }
if ($candTargets -contains 'cli') { $candVerParts.Add("cli=$($candInfo.filedoVersion)") }
if ($candTargets -contains 'win') { $candVerParts.Add("win=$($candInfo.filedoWinVersion)") }
if ($candTargets -contains 'commander') { $candVerParts.Add("commander=$($candInfo.commanderVersion)") }

$lines = New-Object System.Collections.Generic.List[string]
$lines.Add('FileDO Load Test Comparison Report')
$lines.Add('==================================')
$lines.Add("Baseline  : $($baseInfo.runId) (targets [$($baseTargets -join ',')], $($baseVerParts -join ' '), profile $($baseInfo.profile), $($baseInfo.durationSec)s, $($baseInfo.cycles) cycles, $($baseInfo.failedOps) failed, $($baseInfo.skippedOps) skipped)")
$lines.Add("Candidate : $($candInfo.runId) (targets [$($candTargets -join ',')], $($candVerParts -join ' '), profile $($candInfo.profile), $($candInfo.durationSec)s, $($candInfo.cycles) cycles, $($candInfo.failedOps) failed, $($candInfo.skippedOps) skipped)")
$lines.Add("Comparable: $($compareObj.comparable)")
foreach ($w in $warnings) {
    $lines.Add("WARNING   : $w")
}
$lines.Add('')
$lines.Add('Per-target comparison')
$lines.Add('---------------------')
$lines.Add(('{0,-10} {1,9} {2,9} {3,15} {4,15} {5,11} {6,-16}' -f 'Target', 'BaseOps/F', 'CandOps/F', 'WS(MB B->C)', 'Priv(MB B->C)', 'Hdl(B->C)', 'Status'))
$lines.Add(('{0,-10} {1,9} {2,9} {3,15} {4,15} {5,11} {6,-16}' -f '------', '---------', '---------', '-----------', '-------------', '---------', '------'))
foreach ($tKey in $targetDeltas.Keys) {
    $td = $targetDeltas[$tKey]
    $bOpsStr = if ($null -ne $td.baseline) { "$($td.baseline.totalOps)/$($td.baseline.failedOps)" } else { 'n/a' }
    $cOpsStr = if ($null -ne $td.candidate) { "$($td.candidate.totalOps)/$($td.candidate.failedOps)" } else { 'n/a' }
    $wsStr = ('{0:F1}->{1:F1}' -f
        $(if ($null -ne $td.baseline) { $td.baseline.peakWsMB } else { 0.0 }),
        $(if ($null -ne $td.candidate) { $td.candidate.peakWsMB } else { 0.0 }))
    $privStr = ('{0:F1}->{1:F1}' -f
        $(if ($null -ne $td.baseline) { $td.baseline.peakPrivMB } else { 0.0 }),
        $(if ($null -ne $td.candidate) { $td.candidate.peakPrivMB } else { 0.0 }))
    $hdlStr = ('{0}->{1}' -f
        $(if ($null -ne $td.baseline) { $td.baseline.maxHandles } else { 0 }),
        $(if ($null -ne $td.candidate) { $td.candidate.maxHandles } else { 0 }))
    $lines.Add(('{0,-10} {1,9} {2,9} {3,15} {4,15} {5,11} {6,-16}' -f
        $td.target, $bOpsStr, $cOpsStr, $wsStr, $privStr, $hdlStr, $td.status))
}
$lines.Add('')
$lines.Add('Memory and state growth delta')
$lines.Add('-----------------------------')
$lines.Add("Peak process WS     : $basePeakWs MB -> $candPeakWs MB ($($compareObj.memoryDelta.peakWsMBDelta) MB, $($compareObj.memoryDelta.peakWsPct) %)")
$lines.Add("Peak process private: $basePeakPriv MB -> $candPeakPriv MB ($($compareObj.memoryDelta.peakPrivMBDelta) MB, $($compareObj.memoryDelta.peakPrivPct) %)")
$lines.Add("Peak process handles: $baseMaxHdl -> $candMaxHdl ($($compareObj.memoryDelta.maxHandlesDelta))")
$lines.Add("State dir growth/hr : $baseStateGrowth MB/h -> $candStateGrowth MB/h ($($compareObj.memoryDelta.stateGrowthDeltaHr) MB/h)")
$lines.Add('')
$lines.Add('Per-operation comparison (p50/p95/max latency, failures)')
$lines.Add('--------------------------------------------------------')
$lines.Add(('{0,-9} {1,-18} {2,8} {3,8} {4,8} {5,8} {6,7} {7,8} {8,8} {9,5} {10,5} {11,-16}' -f
    'Target', 'Operation', 'BaseP50', 'CandP50', 'BaseP95', 'CandP95', 'P95%', 'BaseMax', 'CandMax', 'BFail', 'CFail', 'Status'))
$lines.Add(('{0,-9} {1,-18} {2,8} {3,8} {4,8} {5,8} {6,7} {7,8} {8,8} {9,5} {10,5} {11,-16}' -f
    '------', '---------', '-------', '-------', '-------', '-------', '----', '-------', '-------', '-----', '-----', '------'))
foreach ($d in $opDeltas) {
    $lines.Add(('{0,-9} {1,-18} {2,8:F1} {3,8:F1} {4,8:F1} {5,8:F1} {6,7:F1} {7,8:F1} {8,8:F1} {9,5} {10,5} {11,-16}' -f
        $d.target, $d.opName, $d.baseP50Ms, $d.candP50Ms, $d.baseP95Ms, $d.candP95Ms, $d.p95DeltaPct,
        $d.baseMaxMs, $d.candMaxMs, $d.baseFailed, $d.candFailed, $d.status))
}
if ($null -ne $commanderDelta) {
    $lines.Add('')
    $lines.Add('Commander benchmark comparison (ms)')
    $lines.Add('-----------------------------------')
    $lines.Add("  items: $($commanderDelta.baseItems) -> $($commanderDelta.candItems) | commands: $($commanderDelta.baseCommandCount) -> $($commanderDelta.candCommandCount) | scale: $($commanderDelta.baseScalePercent)% -> $($commanderDelta.candScalePercent)%")
    $lines.Add(('{0,-20} {1,9} {2,9} {3,9} {4,9} {5,7} {6,9} {7,9} {8,-14}' -f
        'Metric', 'BaseP50', 'CandP50', 'BaseP95', 'CandP95', 'P95%', 'BaseMax', 'CandMax', 'Status'))
    $lines.Add(('{0,-20} {1,9} {2,9} {3,9} {4,9} {5,7} {6,9} {7,9} {8,-14}' -f
        '------', '-------', '-------', '-------', '-------', '----', '-------', '-------', '------'))
    foreach ($cs in $commanderDelta.series) {
        $lines.Add(('{0,-20} {1,9} {2,9} {3,9} {4,9} {5,7:F1} {6,9} {7,9} {8,-14}' -f
            $cs.metric,
            (Format-OptNum $cs.baseP50Ms),
            (Format-OptNum $cs.candP50Ms),
            (Format-OptNum $cs.baseP95Ms),
            (Format-OptNum $cs.candP95Ms),
            $cs.p95DeltaPct,
            (Format-OptNum $cs.baseMaxMs),
            (Format-OptNum $cs.candMaxMs),
            $cs.status))
    }
}
$lines.Add('')
$lines.Add("compare.json: $jsonOut")

$reportText = ($lines -join "`r`n") + "`r`n"
[System.IO.File]::WriteAllText($txtOut, $reportText, $script:Utf8NoBom)
Write-Host $reportText
exit 0
