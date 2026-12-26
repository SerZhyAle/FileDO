#Requires -Version 7.0
<#
.SYNOPSIS
  The measured scene of FileDO Commander's panel list (FILEDO-0400): 100,000 items in both panels,
  frame time while scrolling, Page Down, time to show a 100,000-file folder - at each display scale
  and in each language - plus the program's start time and, with -PackageCost, the size and start
  time of each way to package it.

.DESCRIPTION
  Runs filedo_commander.exe --measure once per (scale, language) and keeps every raw sample. It opens
  windows and changes the display scale, so it runs on the stage machine (windows-stage), never on
  the owner's desktop; the scale it found is put back at the end, also after a failure.

  The display scale is set with SystemParametersInfo(SPI_SETLOGICALDPIOVERRIDE), the call the
  Settings app makes: a step relative to the screen's recommended scale. A scale the screen does not
  offer (a small screen has no 225 %) is reported as "scale-not-reached" with the scale the window
  really had - never measured under the wrong name.

  Targets (assumed in FILEDO-0400, refined by these numbers): scroll frame time p95 at most
  16.7 ms (+ -FrameJitterMs for the clock's own jitter), Page Down p95 under 50 ms, a 100,000-file
  folder on screen (median of three) under 1000 ms. A missed target is printed and written with its
  numbers.

  Output: <OutDir>\runs\<scale>-<lang>.json (raw samples), <OutDir>\start\*.json,
  <OutDir>\summary.json and <OutDir>\summary.md.

  Exit codes: 0 - every run finished and recorded its samples at the scale it was asked for (targets
  missed are reported, and fail the run only with -StrictTargets); 1 - a run failed, recorded no
  samples, or did not reach its scale (or a target was missed with -StrictTargets); 2 - could not
  start (no program, no dotnet for -PackageCost).

.EXAMPLE
  pwsh -File scripts\measure-commander-list.ps1                       # all four scales, five languages
  pwsh -File scripts\measure-commander-list.ps1 -CurrentScaleOnly -Languages en -Items 20000
  pwsh -File scripts\measure-commander-list.ps1 -PackageCost           # also publish and weigh packages
#>
[CmdletBinding()]
param(
    [string]$Exe = '',
    [string]$OutDir = '',
    [int[]]$Scales = @(100, 150, 175, 225),
    [string[]]$Languages = @('en', 'ru', 'uk', 'de', 'fr'),
    [int]$Items = 100000,
    [string]$Folder = '',
    [switch]$CurrentScaleOnly,
    [int]$StartRuns = 5,
    [switch]$PackageCost,
    [switch]$StrictTargets,
    [double]$FrameJitterMs = 1.0,
    [int]$RunTimeoutSec = 180
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')
if (-not $Exe) { $Exe = Join-Path $repoRoot 'dist\bin\filedo_commander.exe' }
if (-not (Test-Path -LiteralPath $Exe)) {
    Write-Host "measure-commander-list: could not start - program not found: $Exe (build.ps1 builds it)"
    exit 2
}
$Exe = (Resolve-Path -LiteralPath $Exe).Path
if (-not $OutDir) { $OutDir = Join-Path $repoRoot ('temp\measure-commander-list\' + (Get-Date -Format 'yyyyMMdd-HHmmss')) }
foreach ($sub in 'runs', 'start') { New-FileDoDirectory -Path (Join-Path $OutDir $sub) }
$OutDir = (Resolve-Path -LiteralPath $OutDir).Path

$Targets = [ordered]@{ frameP95Ms = 16.7; pageDownP95Ms = 50.0; folderShowMedianMs = 1000.0 }

Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class CommanderScale {
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr ctx);
    [DllImport("user32.dll")] static extern IntPtr MonitorFromPoint(POINT pt, uint flags);
    [DllImport("shcore.dll")] static extern int GetDpiForMonitor(IntPtr mon, int type, out uint x, out uint y);
    [DllImport("user32.dll")] static extern int GetDisplayConfigBufferSizes(uint flags, out uint paths, out uint modes);
    [DllImport("user32.dll")] static extern int QueryDisplayConfig(uint flags, ref uint paths, byte[] pathArray, ref uint modes, byte[] modeArray, IntPtr topology);
    [DllImport("user32.dll")] static extern int DisplayConfigGetDeviceInfo(ref DpiGet packet);
    [DllImport("user32.dll")] static extern int DisplayConfigSetDeviceInfo(ref DpiSet packet);
    [StructLayout(LayoutKind.Sequential)] struct POINT { public int X; public int Y; }
    [StructLayout(LayoutKind.Sequential)] struct Header { public int type; public uint size; public uint adapterLow; public int adapterHigh; public uint id; }
    [StructLayout(LayoutKind.Sequential)] struct DpiGet { public Header header; public int minRel; public int curRel; public int maxRel; }
    [StructLayout(LayoutKind.Sequential)] struct DpiSet { public Header header; public int scaleRel; }
    const int PathSize = 72, ModeSize = 64;

    // The display at (0,0): its adapter and source id, from the active display paths.
    static bool PrimarySource(out Header h) {
        h = new Header();
        uint np, nm;
        if (GetDisplayConfigBufferSizes(2, out np, out nm) != 0) return false;
        byte[] paths = new byte[np * PathSize], modes = new byte[nm * ModeSize];
        if (QueryDisplayConfig(2, ref np, paths, ref nm, modes, IntPtr.Zero) != 0) return false;
        for (int i = 0; i < np; i++) {
            int o = i * PathSize;
            uint modeIdx = BitConverter.ToUInt32(paths, o + 12);
            bool atOrigin = modeIdx < nm && BitConverter.ToInt32(modes, (int)modeIdx * ModeSize + 28) == 0
                                         && BitConverter.ToInt32(modes, (int)modeIdx * ModeSize + 32) == 0;
            if (i == 0 || atOrigin) {
                h.adapterLow = BitConverter.ToUInt32(paths, o);
                h.adapterHigh = BitConverter.ToInt32(paths, o + 4);
                h.id = BitConverter.ToUInt32(paths, o + 8);
                if (atOrigin) return true;
            }
        }
        return np > 0;
    }

    // Steps relative to the recommended scale: {min, current, max}; null when the display does not answer.
    public static int[] RelativeSteps() {
        Header h;
        if (!PrimarySource(out h)) return null;
        DpiGet g = new DpiGet();
        g.header = h; g.header.type = -3; g.header.size = (uint)Marshal.SizeOf(typeof(DpiGet));
        if (DisplayConfigGetDeviceInfo(ref g) != 0) return null;
        return new int[] { g.minRel, g.curRel, g.maxRel };
    }

    public static bool SetRelativeStep(int step) {
        Header h;
        if (!PrimarySource(out h)) return false;
        DpiSet s = new DpiSet();
        s.header = h; s.header.type = -4; s.header.size = (uint)Marshal.SizeOf(typeof(DpiSet));
        s.scaleRel = step;
        return DisplayConfigSetDeviceInfo(ref s) == 0;
    }
    public static int CurrentPercent() {
        SetThreadDpiAwarenessContext(new IntPtr(-4));
        IntPtr mon = MonitorFromPoint(new POINT(), 1);
        uint x, y;
        if (GetDpiForMonitor(mon, 0, out x, out y) != 0) return -1;
        return (int)Math.Round(x * 100.0 / 96.0);
    }
}
"@

# Windows' scale steps; the recommended step sits at |min| of RelativeSteps (the Settings app's own rule).
$ScaleSteps = @(100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500)

function Set-DisplayScale([int]$Percent) {
    if ([CommanderScale]::CurrentPercent() -eq $Percent) { return $true }
    $steps = [CommanderScale]::RelativeSteps()
    $wanted = [array]::IndexOf($ScaleSteps, $Percent)
    if (-not $steps -or $wanted -lt 0) { return $false }
    $rel = $wanted - [math]::Abs($steps[0])
    if ($rel -lt $steps[0] -or $rel -gt $steps[2]) { return $false }   # this screen does not offer it
    [void][CommanderScale]::SetRelativeStep($rel)
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    while ([DateTime]::UtcNow -lt $deadline) {
        if ([CommanderScale]::CurrentPercent() -eq $Percent) { Wait-FileDoDelay -For '1500ms'; return $true }
        Wait-FileDoDelay -For '250ms'
    }
    return $false
}

function Invoke-Commander([string[]]$Arguments, [string]$ExePath = $Exe) {
    $p = Start-Process -FilePath $ExePath -ArgumentList $Arguments -PassThru
    if (-not $p.WaitForExit($RunTimeoutSec * 1000)) {
        try { $p.Kill() } catch { }
        return -1
    }
    return $p.ExitCode
}

function Get-Median([double[]]$Values) {
    if (-not $Values -or $Values.Count -eq 0) { return [double]::NaN }
    $s = @($Values | Sort-Object)
    if ($s.Count % 2) { return $s[[int][math]::Floor($s.Count / 2)] }
    return ($s[$s.Count / 2 - 1] + $s[$s.Count / 2]) / 2
}

# ---- the 100,000-file folder ---------------------------------------------------------------------
if (-not $Folder) {
    $Folder = Join-Path $OutDir "folder-$Items"
    $have = if (Test-Path -LiteralPath $Folder) { @(Get-FileDoListing -Path $Folder).Count } else { 0 }
    if ($have -ne $Items) {
        Write-Host "Creating $Items empty files in $Folder .."
        New-FileDoDirectory -Path $Folder
        for ($i = 1; $i -le $Items; $i++) {
            [IO.File]::Create((Join-Path $Folder ('file_{0:D6}.txt' -f $i))).Dispose()
        }
    }
}

# ---- the scene at each scale and language --------------------------------------------------------
$originalPercent = [CommanderScale]::CurrentPercent()
$originalSteps = [CommanderScale]::RelativeSteps()
$originalStep = if ($originalSteps) { $originalSteps[1] } else { $null }
$scaleList = if ($CurrentScaleOnly) { @($originalPercent) } else { $Scales }
$runs = [System.Collections.Generic.List[object]]::new()
$failed = 0
$missed = 0
try {
    foreach ($scale in $scaleList) {
        $reached = Set-DisplayScale $scale
        foreach ($lang in $Languages) {
            $json = Join-Path $OutDir "runs\$scale-$lang.json"
            Remove-FileDoItem -Path $json -Permanent -IgnoreErrors
            $code = Invoke-Commander @('--measure', "`"$json`"", '--items', "$Items", '--lang', $lang, '--folder', "`"$Folder`"")
            $row = [ordered]@{ scale = $scale; language = $lang; exitCode = $code; verdict = 'ok'; file = $json }
            if (-not (Test-Path -LiteralPath $json)) {
                $row.verdict = 'no-result'
            } else {
                $r = Get-Content -LiteralPath $json -Raw | ConvertFrom-Json
                $row.actualScale = $r.scalePercent
                $row.frameP95Ms = $r.scrollFrameMs.p95
                $row.renderP95Ms = $r.scrollRenderMs.p95
                $row.pageDownP95Ms = $r.pageDownMs.p95
                $row.folderReadMedianMs = Get-Median @($r.folderReadMs.samples)
                $row.folderShowMedianMs = Get-Median @($r.folderShowMs.samples)
                if ($code -ne 0 -or $r.PSObject.Properties['error']) { $row.verdict = 'failed' }
                elseif ($r.scrollFrameMs.count -eq 0 -or $r.pageDownMs.count -eq 0 -or $r.folderShowMs.count -eq 0) { $row.verdict = 'no-samples' }
                elseif (-not $reached -or $r.scalePercent -ne $scale) { $row.verdict = 'scale-not-reached' }
                $misses = @()
                if ($row.frameP95Ms -gt $Targets.frameP95Ms + $FrameJitterMs) { $misses += "frame p95 $($row.frameP95Ms) ms > $($Targets.frameP95Ms)" }
                if ($row.pageDownP95Ms -ge $Targets.pageDownP95Ms) { $misses += "Page Down p95 $($row.pageDownP95Ms) ms >= $($Targets.pageDownP95Ms)" }
                if ($row.folderShowMedianMs -ge $Targets.folderShowMedianMs) { $misses += "folder shown in $($row.folderShowMedianMs) ms >= $($Targets.folderShowMedianMs)" }
                $row.missedTargets = $misses
                $missed += $misses.Count
            }
            if ($row.verdict -ne 'ok') { $failed++ }
            $runs.Add([pscustomobject]$row)
            $line = "{0,4}% {1}: {2}  frame p95 {3} ms, render p95 {4} ms, PgDn p95 {5} ms, folder {6} ms" -f `
                $scale, $lang, $row.verdict, $row['frameP95Ms'], $row['renderP95Ms'], $row['pageDownP95Ms'], $row['folderShowMedianMs']
            Write-Host $line -ForegroundColor $(if ($row.verdict -ne 'ok') { 'Red' } elseif ($row['missedTargets']) { 'Yellow' } else { 'Green' })
            foreach ($m in @($row['missedTargets'])) { if ($m) { Write-Host "      MISSED: $m" -ForegroundColor Yellow } }
        }
    }
} finally {
    $nowSteps = [CommanderScale]::RelativeSteps()
    if ($null -ne $originalStep -and $nowSteps -and $nowSteps[1] -ne $originalStep) {
        [void][CommanderScale]::SetRelativeStep($originalStep)
        Write-Host "Display scale put back to $originalPercent %."
    }
}

# ---- start time ----------------------------------------------------------------------------------
function Measure-Start([string]$ExePath, [string]$Label) {
    $samples = @()
    for ($i = 1; $i -le $StartRuns; $i++) {
        $json = Join-Path $OutDir "start\$Label-$i.json"
        $code = Invoke-Commander @('--measure-start', "`"$json`"") $ExePath
        if ($code -eq 0 -and (Test-Path -LiteralPath $json)) {
            $samples += [double](Get-Content -LiteralPath $json -Raw | ConvertFrom-Json).startToFirstFrameMs
        }
    }
    [pscustomobject]@{ variant = $Label; samples = $samples; firstMs = $(if ($samples) { $samples[0] } else { $null }); medianMs = (Get-Median $samples) }
}
$start = @(Measure-Start $Exe 'as-built')
if ($start[0].samples.Count -eq 0) { $failed++ }
Write-Host ("start to first frame (as built): first {0} ms, median {1} ms" -f $start[0].firstMs, $start[0].medianMs)

# ---- package cost --------------------------------------------------------------------------------
$packages = @()
if ($PackageCost) {
    $dotnet = Get-Command dotnet -ErrorAction SilentlyContinue
    if (-not $dotnet) { Write-Host 'measure-commander-list: could not start -PackageCost - dotnet not found'; exit 2 }
    $proj = Join-Path $repoRoot 'filedo_commander\FileDOCommander.vbproj'
    $common = @('-c', 'Release', '-r', 'win-x64', '--configfile', (Join-Path $repoRoot 'filedo_commander\nuget.config'),
        '-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr', '-p:DebugType=None', '-p:DebugSymbols=false')
    $variants = [ordered]@{
        'single-file'       = @('--self-contained', 'true', '-p:PublishSingleFile=true', '-p:EnableCompressionInSingleFile=false', '-p:IncludeNativeLibrariesForSelfExtract=true')
        'single-file-r2r'   = @('--self-contained', 'true', '-p:PublishSingleFile=true', '-p:EnableCompressionInSingleFile=false', '-p:IncludeNativeLibrariesForSelfExtract=true', '-p:PublishReadyToRun=true')
        'shared-runtime'    = @('--self-contained', 'false')
        'shared-runtime-r2r'= @('--self-contained', 'false', '-p:PublishReadyToRun=true')
        'runtime-folder'    = @('--self-contained', 'true')
    }
    foreach ($v in $variants.GetEnumerator()) {
        $dir = Join-Path $OutDir "pkg\$($v.Key)"
        & $dotnet.Source publish $proj @common @($v.Value) -o $dir 2>&1 | Out-Null
        if ($LASTEXITCODE -ne 0) { Write-Host "publish $($v.Key) FAILED ($LASTEXITCODE)" -ForegroundColor Red; $failed++; continue }
        $bytes = (Get-FileDoListing -Path $dir -Recurse | ForEach-Object { [IO.FileInfo]::new($_).Length } | Measure-Object -Sum).Sum
        $row = [ordered]@{ variant = $v.Key; bytes = $bytes; megabytes = [math]::Round($bytes / 1MB, 1) }
        if ($v.Key -ne 'runtime-folder') {
            $m = Measure-Start (Join-Path $dir 'filedo_commander.exe') $v.Key
            $row.startFirstMs = $m.firstMs
            $row.startMedianMs = $m.medianMs
        }
        $packages += [pscustomobject]$row
        Write-Host ("{0,-20} {1,7} MB  start median {2} ms" -f $v.Key, $row.megabytes, $row['startMedianMs'])
    }
    $rt = $packages | Where-Object variant -eq 'runtime-folder'
    $fd = $packages | Where-Object variant -eq 'shared-runtime'
    if ($rt -and $fd) {
        Write-Host ("A runtime folder shared with filedo_win.exe costs Commander {0} MB; the runtime itself is {1} MB." -f $fd.megabytes, [math]::Round(($rt.bytes - $fd.bytes) / 1MB, 1))
    }
}

# ---- summary -------------------------------------------------------------------------------------
$summary = [ordered]@{
    ticket = 'FILEDO-0400'; when = (Get-Date).ToString('o'); machine = $env:COMPUTERNAME; exe = $Exe; items = $Items
    folder = $Folder; targets = $Targets; frameJitterMs = $FrameJitterMs; originalScale = $originalPercent
    runs = $runs; start = $start; packages = $packages; failedRuns = $failed; missedTargets = $missed
}
$summary | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $OutDir 'summary.json') -Encoding utf8
$md = @('# FILEDO-0400 measured scene', '', "Machine $env:COMPUTERNAME, $Items items, folder $Folder.", '',
    '| Scale | Lang | Verdict | Frame p95 ms | Render p95 ms | PgDn p95 ms | Folder ms | Missed |', '| --- | --- | --- | --- | --- | --- | --- | --- |')
foreach ($r in $runs) {
    $md += "| $($r.scale) | $($r.language) | $($r.verdict) | $($r.PSObject.Properties['frameP95Ms']?.Value) | $($r.PSObject.Properties['renderP95Ms']?.Value) | $($r.PSObject.Properties['pageDownP95Ms']?.Value) | $($r.PSObject.Properties['folderShowMedianMs']?.Value) | $((@($r.PSObject.Properties['missedTargets']?.Value) -join '; ')) |"
}
$md += '', "Start to first frame (as built): first $($start[0].firstMs) ms, median $($start[0].medianMs) ms."
foreach ($p in $packages) { $md += "- $($p.variant): $($p.megabytes) MB, start median $($p.PSObject.Properties['startMedianMs']?.Value) ms" }
$md | Set-Content -LiteralPath (Join-Path $OutDir 'summary.md') -Encoding utf8

Write-Host "measure-commander-list: $($runs.Count) runs, $failed failed, $missed targets missed - $OutDir"
if ($failed -gt 0) { exit 1 }
if ($StrictTargets -and $missed -gt 0) { exit 1 }
exit 0
