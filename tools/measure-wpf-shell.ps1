#Requires -Version 7.0
<#
.SYNOPSIS
  Measures cold start, first page visit, and warm page switch for WinForms (exe_to_download\filedo_win.exe)
  and WPF (filedo_wpf\bin\Release\net10.0-windows\filedo_wpf.exe) on the same machine.
#>
[CmdletBinding()]
param(
    [string]$OutDir = '',
    [int]$ColdRuns = 5
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path $PSScriptRoot -Parent
if (-not $OutDir) {
    $OutDir = Join-Path $repoRoot 'temp\measure-wpf-shell'
}
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$OutDir = (Resolve-Path -LiteralPath $OutDir).Path

$winFormsExe = Join-Path $repoRoot 'exe_to_download\filedo_win.exe'
$wpfExe = Join-Path $repoRoot 'filedo_wpf\bin\Release\net10.0-windows\filedo_wpf.exe'
if (-not (Test-Path -LiteralPath $winFormsExe)) {
    throw "WinForms executable not found: $winFormsExe"
}
if (-not (Test-Path -LiteralPath $wpfExe)) {
    throw "WPF executable not found: $wpfExe"
}

$existingWin = @(Get-Process -Name 'filedo_win' -ErrorAction SilentlyContinue)
$existingWpf = @(Get-Process -Name 'filedo_wpf' -ErrorAction SilentlyContinue)
if ($existingWin.Count -gt 0 -or $existingWpf.Count -gt 0) {
    throw "An active filedo_win or filedo_wpf window is already open; close it before running cold-start measurements."
}

Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class DwmWait {
    [DllImport("dwmapi.dll")]
    public static extern int DwmFlush();
}
"@

function Get-RegistrySnapshot([string]$Path) {
    $snap = @{}
    if (-not (Test-Path -LiteralPath $Path)) { return $snap }
    $item = Get-Item -LiteralPath $Path
    foreach ($name in $item.GetValueNames()) {
        $snap[$name] = @{
            Value = $item.GetValue($name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            Kind  = $item.GetValueKind($name)
        }
    }
    return $snap
}

function Restore-RegistrySnapshot([string]$Path, [hashtable]$Snap, [bool]$Existed) {
    if (-not $Existed -and $Snap.Count -eq 0) {
        if (Test-Path -LiteralPath $Path) {
            Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
        }
        return
    }
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey(($Path -replace '^HKCU:\\', ''))
    try {
        foreach ($name in $key.GetValueNames()) {
            if (-not $Snap.ContainsKey($name)) {
                $key.DeleteValue($name, $false)
            }
        }
        foreach ($entry in $Snap.GetEnumerator()) {
            $key.SetValue($entry.Key, $entry.Value.Value, $entry.Value.Kind)
        }
    } finally {
        $key.Dispose()
    }
}

function Get-NearestRank([double[]]$Values, [double]$Fraction) {
    if (-not $Values -or $Values.Count -eq 0) { return 0.0 }
    $sorted = @($Values | Sort-Object)
    $rank = [int][Math]::Ceiling($Fraction * $sorted.Count)
    $idx = [Math]::Max(1, [Math]::Min($sorted.Count, $rank)) - 1
    return [double]$sorted[$idx]
}

function Measure-ColdStarts([string]$ShellLabel, [string]$ExePath, [int]$Count) {
    $rows = [System.Collections.Generic.List[object]]::new()
    for ($i = 1; $i -le $Count; $i++) {
        $psi = [System.Diagnostics.ProcessStartInfo]::new($ExePath)
        $psi.WorkingDirectory = Split-Path -Parent $ExePath
        $psi.UseShellExecute = $true
        $sw = [System.Diagnostics.Stopwatch]::StartNew()
        $proc = [System.Diagnostics.Process]::Start($psi)
        try {
            $deadline = [System.Diagnostics.Stopwatch]::StartNew()
            while ($deadline.ElapsedMilliseconds -lt 15000) {
                if ($proc.HasExited) { break }
                $proc.Refresh()
                if ($proc.MainWindowHandle -ne [IntPtr]::Zero) { break }
                Start-Sleep -Milliseconds 10
            }
            if ($proc.MainWindowHandle -eq [IntPtr]::Zero) {
                throw "$ShellLabel run $i did not create a main window within 15 s (HasExited=$($proc.HasExited))"
            }
            $null = [DwmWait]::DwmFlush()
            $sw.Stop()
            $ms = [Math]::Round($sw.Elapsed.TotalMilliseconds, 1)
            $null = $proc.CloseMainWindow()
            if (-not $proc.WaitForExit(5000)) {
                $proc.Kill()
                $proc.WaitForExit(2000) | Out-Null
            }
            $rows.Add([pscustomobject]@{
                shell     = $ShellLabel
                run       = $i
                cold_ms   = $ms
                exit_code = $proc.ExitCode
            })
        } finally {
            if (-not $proc.HasExited) {
                try { $proc.Kill() } catch {}
            }
            $proc.Dispose()
        }
        Start-Sleep -Milliseconds 250
    }
    return $rows
}

$regPath = 'HKCU:\Software\FileDO'
$regExisted = Test-Path -LiteralPath $regPath
$regBackup = Get-RegistrySnapshot $regPath

try {
    # Ensure both shells start cold on the same real Phase 1 screen (History, English, Auto theme).
    # Unmodified filedo_win.exe hangs >15 s before creating a visible main window when launched cold
    # directly onto rail_job_settings; rail_job_settings first visit and warm switch are still
    # measured in the 20-round in-process page benchmark below.
    if (-not (Test-Path -LiteralPath $regPath)) {
        New-Item -Path $regPath -Force | Out-Null
    }
    Set-ItemProperty -LiteralPath $regPath -Name 'ShellPage' -Value 'rail_job_history' -Type String
    Set-ItemProperty -LiteralPath $regPath -Name 'GuiLang' -Value 'en' -Type String
    Set-ItemProperty -LiteralPath $regPath -Name 'ShellTheme' -Value 'auto' -Type String

    Write-Host "Measuring cold starts ($ColdRuns runs each)..."
    $coldRows = [System.Collections.Generic.List[object]]::new()
    foreach ($r in (Measure-ColdStarts 'winforms' $winFormsExe $ColdRuns)) { $coldRows.Add($r) }
    foreach ($r in (Measure-ColdStarts 'wpf' $wpfExe $ColdRuns)) { $coldRows.Add($r) }

    $coldCsv = Join-Path $OutDir 'cold-start.csv'
    $coldRows | Export-Csv -LiteralPath $coldCsv -NoTypeInformation -Encoding utf8

    Write-Host 'Measuring WPF first visit & warm switch (20 rounds)...'
    $wpfOut = Join-Path $OutDir 'bench-wpf.out.txt'
    $wpfErr = Join-Path $OutDir 'bench-wpf.err.txt'
    $pWpf = Start-Process -FilePath $wpfExe -ArgumentList @('--bench-pages', $OutDir) -Wait -PassThru -NoNewWindow -RedirectStandardOutput $wpfOut -RedirectStandardError $wpfErr
    if ($pWpf.ExitCode -ne 0) {
        $errTxt = if (Test-Path $wpfErr) { Get-Content $wpfErr -Raw } else { '' }
        throw "WPF --bench-pages failed (exit $($pWpf.ExitCode)): $errTxt"
    }

    Write-Host 'Measuring WinForms first visit & warm switch (20 rounds, STA PS 5.1)...'
    $wfScript = Join-Path $OutDir '_winforms_bench.ps1'
    $wfScriptContent = @'
param([string]$ExePath, [string]$OutDir)
$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.Windows.Forms
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class WinFormsSettle {
    [DllImport("dwmapi.dll")]
    public static extern int DwmFlush();
    [DllImport("user32.dll")]
    public static extern uint GetQueueStatus(uint flags);
    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static extern bool RedrawWindow(IntPtr hWnd, IntPtr lprcUpdate, IntPtr hrgnUpdate, uint flags);
    public const uint QS_PAINT = 0x20;
    public const uint QS_POSTMESSAGE = 0x08;
    public const uint QS_SENDMESSAGE = 0x40;
    public const uint RDW_UPDATENOW = 0x100;
    public const uint RDW_ALLCHILDREN = 0x80;
}
"@

$asm = [System.Reflection.Assembly]::LoadFrom($ExePath)
$flagsStatic = [System.Reflection.BindingFlags]'Static,NonPublic,Public'
$flagsInst   = [System.Reflection.BindingFlags]'Instance,NonPublic,Public'
$settingsType = $asm.GetType('FileDOGUI.ShellSettings')
$shellType    = $asm.GetType('FileDOGUI.ShellForm')
$locType      = $asm.GetType('FileDOGUI.Localization')
$selectMethod = $shellType.GetMethod('SelectPageForTest', $flagsInst)

$valuesField = $settingsType.GetField('ValuesForTest', $flagsStatic)
$dict = New-Object 'System.Collections.Generic.Dictionary[string, object]'
$valuesField.SetValue($null, $dict)
$langOverride = $settingsType.GetField('LanguageOverride', $flagsStatic)
$langOverride.SetValue($null, 'en')
$locType.GetMethod('ResetShellDict', $flagsStatic).Invoke($null, @()) | Out-Null

function Complete-WinFormsFrame($form) {
    $cap = [System.Diagnostics.Stopwatch]::StartNew()
    do {
        [System.Windows.Forms.Application]::DoEvents()
        $pending = ([WinFormsSettle]::GetQueueStatus([WinFormsSettle]::QS_POSTMESSAGE -bor [WinFormsSettle]::QS_SENDMESSAGE -bor [WinFormsSettle]::QS_PAINT) -shr 16) -band 0xFFFF
        if ($pending -eq 0) { break }
    } while ($cap.ElapsedMilliseconds -lt 3000)
    if ($form.IsHandleCreated) {
        [void][WinFormsSettle]::RedrawWindow($form.Handle, [IntPtr]::Zero, [IntPtr]::Zero, ([WinFormsSettle]::RDW_UPDATENOW -bor [WinFormsSettle]::RDW_ALLCHILDREN))
    }
    [void][WinFormsSettle]::DwmFlush()
}

function Open-WinFormsShell([string]$startPage, [int]$winIdx, $samples) {
    $settingsType.GetMethod('SetLastPage', $flagsStatic).Invoke($null, @($startPage)) | Out-Null
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $form = [Activator]::CreateInstance($shellType)
    $form.Show()
    $handlerMs = $sw.Elapsed.TotalMilliseconds
    Complete-WinFormsFrame $form
    $frameMs = $sw.Elapsed.TotalMilliseconds
    if ($null -ne $samples) {
        $samples.Add([pscustomobject]@{
            kind = 'first'; destination = 'window-open'; window = $winIdx; round = 1; from = '';
            handler_ms = [Math]::Round($handlerMs, 1); frame_ms = [Math]::Round($frameMs, 1)
        })
    }
    return $form
}

function Visit-WinForms($form, [string]$dest, [string]$from, [string]$kind, [int]$winIdx, [int]$round) {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $selectMethod.Invoke($form, @($dest)) | Out-Null
    $handlerMs = $sw.Elapsed.TotalMilliseconds
    Complete-WinFormsFrame $form
    $frameMs = $sw.Elapsed.TotalMilliseconds
    return [pscustomobject]@{
        kind = $kind; destination = $dest; window = $winIdx; round = $round; from = $from;
        handler_ms = [Math]::Round($handlerMs, 1); frame_ms = [Math]::Round($frameMs, 1)
    }
}

function Close-WinForms($form) {
    if ($null -eq $form) { return }
    try { $form.Close(); $form.Dispose() } catch {}
    [System.Windows.Forms.Application]::DoEvents()
}

$rounds = 20
$samples = New-Object 'System.Collections.Generic.List[object]'
$destinations = @('rail_job_settings', 'rail_job_history')

for ($w = 1; $w -le $rounds; $w++) {
    $order = if ($w % 2 -eq 1) { @('rail_job_settings', 'rail_job_history') } else { @('rail_job_history', 'rail_job_settings') }
    $form = Open-WinFormsShell 'rail_job_about' $w $samples
    try {
        $from = 'rail_job_about'
        foreach ($dest in $order) {
            $samples.Add((Visit-WinForms $form $dest $from 'first' $w 1))
            $from = $dest
        }
    } finally {
        Close-WinForms $form
    }
}

$warmForm = Open-WinFormsShell 'rail_job_about' ($rounds + 1) $null
try {
    $from = 'rail_job_about'
    foreach ($dest in $destinations) {
        $null = Visit-WinForms $warmForm $dest $from 'prime' 0 0
        $from = $dest
    }
    for ($r = 1; $r -le $rounds; $r++) {
        foreach ($dest in $destinations) {
            $samples.Add((Visit-WinForms $warmForm $dest $from 'warm' ($rounds + 1) $r))
            $from = $dest
        }
    }
} finally {
    Close-WinForms $warmForm
}

$csvPath = Join-Path $OutDir 'winforms-page-timings.csv'
$samples | Export-Csv -LiteralPath $csvPath -NoTypeInformation -Encoding utf8
'@
    [System.IO.File]::WriteAllText($wfScript, $wfScriptContent, [System.Text.UTF8Encoding]::new($false))
    try {
        $wfOut = & powershell.exe -NoProfile -STA -File $wfScript -ExePath $winFormsExe -OutDir $OutDir 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "WinForms STA benchmark failed (exit $LASTEXITCODE): $($wfOut | Out-String)"
        }
    } finally {
        Remove-Item -LiteralPath $wfScript -Force -ErrorAction SilentlyContinue
    }

    $wpfCsv = Import-Csv -LiteralPath (Join-Path $OutDir 'wpf-page-timings.csv')
    $wfCsv  = Import-Csv -LiteralPath (Join-Path $OutDir 'winforms-page-timings.csv')

    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add("FileDO Phase 1 Speed Comparison (same machine, $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss'))")
    $lines.Add("WinForms: $winFormsExe")
    $lines.Add("WPF:      $wpfExe")
    $lines.Add('Cold start page: rail_job_history (unmodified filedo_win.exe hangs >15 s on cold start directly onto rail_job_settings; Settings is benchmarked in-process below)')
    $lines.Add('')
    $lines.Add('--- Cold Start (ms, launch to window visible + DwmFlush) ---')
    foreach ($sh in @('winforms', 'wpf')) {
        $vals = @($coldRows | Where-Object { $_.shell -eq $sh } | ForEach-Object { [double]$_.cold_ms })
        $med = [Math]::Round((Get-NearestRank $vals 0.5), 1)
        $p95 = [Math]::Round((Get-NearestRank $vals 0.95), 1)
        $max = [Math]::Round(($vals | Measure-Object -Maximum).Maximum, 1)
        $raw = ($vals | ForEach-Object { $_.ToString('0.0', [System.Globalization.CultureInfo]::InvariantCulture) }) -join ', '
        $lines.Add(("{0,-10} count={1} median={2,7:0.0} p95={3,7:0.0} max={4,7:0.0}  raw=[{5}]" -f $sh, $vals.Count, $med, $p95, $max, $raw))
    }

    $lines.Add('')
    $lines.Add('--- Page Timings (ms, navigation/open to presented frame + DwmFlush, 20 samples per bucket) ---')
    $buckets = @(
        @{ kind = 'first'; dest = 'window-open';       budget = $null },
        @{ kind = 'first'; dest = 'rail_job_settings'; budget = 500.0 },
        @{ kind = 'first'; dest = 'rail_job_history';  budget = 500.0 },
        @{ kind = 'warm';  dest = 'rail_job_settings'; budget = 150.0 },
        @{ kind = 'warm';  dest = 'rail_job_history';  budget = 150.0 }
    )
    $lines.Add(("{0,-7} {1,-19} {2,-9} {3,8} {4,8} {5,8} {6,8}" -f 'kind', 'destination', 'shell', 'median', 'p95', 'max', 'budget'))
    foreach ($b in $buckets) {
        foreach ($pair in @(@{ name = 'winforms'; rows = $wfCsv }, @{ name = 'wpf'; rows = $wpfCsv })) {
            $vals = @($pair.rows | Where-Object { $_.kind -eq $b.kind -and $_.destination -eq $b.dest } | ForEach-Object { [double]$_.frame_ms })
            $med = Get-NearestRank $vals 0.5
            $p95 = Get-NearestRank $vals 0.95
            $max = ($vals | Measure-Object -Maximum).Maximum
            $bStr = if ($null -eq $b.budget) { 'n/a' } else {
                $ok = if ($p95 -lt $b.budget) { 'PASS' } else { 'MISS' }
                "<$($b.budget) ($ok)"
            }
            $lines.Add(("{0,-7} {1,-19} {2,-9} {3,8:0.0} {4,8:0.0} {5,8:0.0}  {6}" -f $b.kind, $b.dest, $pair.name, $med, $p95, $max, $bStr))
        }
    }

    $compPath = Join-Path $OutDir 'comparison.txt'
    [System.IO.File]::WriteAllLines($compPath, $lines, [System.Text.UTF8Encoding]::new($false))
    $lines | ForEach-Object { Write-Host $_ }
} finally {
    Restore-RegistrySnapshot $regPath $regBackup $regExisted
}
exit 0
