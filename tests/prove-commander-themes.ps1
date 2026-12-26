#Requires -Version 7.0
<#
.SYNOPSIS
  Pictures of FileDO Commander in every colour scheme, and in the scheme the Total Commander take-over makes.
  Stage machine only (it drives a real window); tests/run-commander-themes.ps1 pushes it there.

.DESCRIPTION
  Matrix: every built-in scheme x light and dark window theme, then the take-over done through the product's own
  screens (first start -> Total Commander page -> Take over) from the settings in -TcDir, shown under both window
  themes, then Windows high contrast over one ordinary scheme and the taken-over one. Each case writes four
  pictures: cursor on a marked file, cursor on an unmarked file, an open menu, the copy dialog.
  The colour lab (--selftest colour-lab) runs first; its log and contact sheets are kept.

  Exit codes: 0 every case was pictured, 1 some case was not, 2 COULD NOT VERIFY (no program).
#>
[CmdletBinding()]
param(
    [string]$BinDir = '.\bin',
    [string]$TcDir = '.\tc',
    [string]$OutDir = 'out',
    [string]$Lang = 'ru',
    [string[]]$Only = @(),
    [switch]$SkipLab
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'commander-stage-lib.ps1')
[void][FdStage]::Aware()

$exe = Join-Path (Resolve-Path -LiteralPath $BinDir).Path 'filedo_commander.exe'
if (-not (Test-Path -LiteralPath $exe)) { Write-Host "commander-themes: COULD NOT VERIFY (no $exe)"; exit 2 }
$out = (New-Item -ItemType Directory -Force -Path $OutDir).FullName
$shots = (New-Item -ItemType Directory -Force -Path (Join-Path $out 'shots')).FullName
$work = Join-Path ([IO.Path]::GetTempPath()) 'fdc-themes'
Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
$runs = (New-Item -ItemType Directory -Force -Path (Join-Path $work 'runs')).FullName
$log = Join-Path $out 'themes.log'
$script:rows = [System.Collections.Generic.List[object]]::new()

function Write-Log([string]$Text) { $line = '{0} {1}' -f (Get-Date -Format 'HH:mm:ss'), $Text; Write-Host $line; Add-Content -LiteralPath $log -Value $line -Encoding UTF8 }

# ---- the data the panels show -----------------------------------------------------------------------

# One file of every kind the colour rules tell apart; a fresh one, a day-old one, old ones, a hidden one.
function New-ThemeData {
    $left = (New-Item -ItemType Directory -Force -Path (Join-Path $work 'data\left')).FullName
    $right = (New-Item -ItemType Directory -Force -Path (Join-Path $work 'data\right')).FullName
    foreach ($d in 'Docs', 'Music', 'Photos') { [void](New-Item -ItemType Directory -Force -Path (Join-Path $left $d)) }
    $old = (Get-Date).AddYears(-1)
    $names = 'archive.zip', 'backup.rar', 'clip.mp4', 'config.ini', 'icon.ico', 'image.iso', 'notes.txt', 'photo.jpg', 'report.docx',
        'setup.exe', 'sheet.xlsx', 'song.mp3', 'tool.ps1', 'track.flac', 'unknown.xyz', 'vector.svg'
    foreach ($n in $names) { $p = Join-Path $left $n; [IO.File]::WriteAllText($p, ('x' * 1234)); (Get-Item -LiteralPath $p).LastWriteTime = $old }
    foreach ($n in 'today.log', 'fresh.dat') { [IO.File]::WriteAllText((Join-Path $left $n), 'x') }
    (Get-Item -LiteralPath (Join-Path $left 'today.log')).LastWriteTime = (Get-Date).AddHours(-5)
    $h = Join-Path $left 'hidden.sys'; [IO.File]::WriteAllText($h, 'x'); (Get-Item -LiteralPath $h).Attributes = 'Hidden'
    foreach ($n in 'alpha.txt', 'beta.zip', 'gamma.jpg', 'delta.exe') { $p = Join-Path $right $n; [IO.File]::WriteAllText($p, 'x'); (Get-Item -LiteralPath $p).LastWriteTime = $old }
    return @($left, $right)
}

# ---- pictures ---------------------------------------------------------------------------------------

# The union of every visible window of the process (dialogs and menu popups are windows of their own).
function Save-ProcessShot($S, [string]$Name) {
    try {
        $x1 = [int]::MaxValue; $y1 = [int]::MaxValue; $x2 = 0; $y2 = 0
        foreach ($h in [FdStage]::WindowsOf($S.Process.Id)) {
            $r = [FdStage]::RectOf($h)
            if ($r[2] -lt 50 -or $r[3] -lt 50) { continue }
            $x1 = [Math]::Min($x1, $r[0]); $y1 = [Math]::Min($y1, $r[1]); $x2 = [Math]::Max($x2, $r[0] + $r[2]); $y2 = [Math]::Max($y2, $r[1] + $r[3])
        }
        $screen = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
        $x1 = [Math]::Max(0, $x1); $y1 = [Math]::Max(0, $y1); $x2 = [Math]::Min($screen.Width, $x2); $y2 = [Math]::Min($screen.Height, $y2)
        $bmp = New-Object System.Drawing.Bitmap ($x2 - $x1), ($y2 - $y1)
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.CopyFromScreen($x1, $y1, 0, 0, $bmp.Size)
        $bmp.Save((Join-Path $shots "$Name.png"), [System.Drawing.Imaging.ImageFormat]::Png)
        $g.Dispose(); $bmp.Dispose()
        return $true
    } catch { Write-Log "shot $Name failed: $($_.Exception.Message)"; return $false }
}

# ---- one case ---------------------------------------------------------------------------------------

function Invoke-ThemeScenes($S, [string]$Case) {
    $got = 0
    # a second tab on each side: active and inactive tabs are both on screen
    [void](Send-StageChord $S.Hwnd 'Ctrl+T' 400); [void](Send-StageChord $S.Hwnd 'Tab' 250)
    [void](Send-StageChord $S.Hwnd 'Ctrl+T' 400); [void](Send-StageChord $S.Hwnd 'Tab' 250)
    [void](Send-StageChord $S.Hwnd 'Home' 200)
    foreach ($i in 1..4) { [void](Send-StageChord $S.Hwnd 'Down' 80) }
    foreach ($i in 1..5) { [void](Send-StageChord $S.Hwnd 'Insert' 100) }
    [void](Send-StageChord $S.Hwnd 'Up' 500)
    $got += [int](Save-ProcessShot $S "$Case-1-cursor-marked")
    foreach ($i in 1..4) { [void](Send-StageChord $S.Hwnd 'Down' 80) }
    Start-Sleep -Milliseconds 400
    $got += [int](Save-ProcessShot $S "$Case-2-cursor-plain")

    $menu = @(Get-StageElements $S.Hwnd 4 500 | Where-Object { $_.Type -eq 'MenuItem' -and -not $_.Offscreen } | Sort-Object Y, X)
    if ($menu.Count -gt 1 -and [FdStage]::Focus($S.Hwnd) -and (Expand-StageElement $menu[1].Element)) {
        Start-Sleep -Milliseconds 500
        [void](Send-StageChord ([IntPtr]::Zero) 'Down' 120); [void](Send-StageChord ([IntPtr]::Zero) 'Down' 400)
        $got += [int](Save-ProcessShot $S "$Case-3-menu")
        [void](Send-StageChord ([IntPtr]::Zero) 'Esc' 250); [void](Send-StageChord ([IntPtr]::Zero) 'Esc' 250)
    } else { Write-Log "$Case`: menu not opened" }

    $known = [IntPtr[]]@([FdStage]::WindowsOf($S.Process.Id))
    [void](Send-StageChord $S.Hwnd 'F5' 300)
    $dlg = @(Wait-StageNewWindow $S $known 4000)
    if ($dlg.Count) { Start-Sleep -Milliseconds 400; $got += [int](Save-ProcessShot $S "$Case-4-dialog") } else { Write-Log "$Case`: copy dialog not opened" }
    [void](Close-StageExtraWindows $S)
    return $got
}

function Invoke-ThemeCase([string]$Case, [string]$Theme, [string]$Settings, [string[]]$Folders) {
    if ($Only.Count -and -not ($Only | Where-Object { $Case -like $_ })) { return }
    Set-StageFileDoPrefs $Lang $Theme
    $s = Start-StageCommander -Exe $exe -Settings $Settings -Runs $runs -Folders $Folders
    $got = 0; $note = ''
    try {
        if ($s.Hwnd -eq [IntPtr]::Zero) { $note = 'no window' }
        else { [void](Close-StageExtraWindows $s); $got = Invoke-ThemeScenes $s $Case }
    } catch { $note = $_.Exception.Message }
    finally { Stop-StageCommander $s }
    $script:rows.Add([pscustomobject]@{ case = $Case; pictures = $got; note = $note })
    Write-Log "$Case`: $got/4 pictures $note"
}

# ---- the take-over, through the product's own screens -------------------------------------------------

function Get-StageDialog($S, [int]$TimeoutMs) {
    $w = @(Wait-StageNewWindow $S ([IntPtr[]]@($S.Hwnd)) $TimeoutMs)
    $cap = @($w | Where-Object { [FdStage]::Captioned($_) })
    if ($cap.Count) { return $cap[0] }
    return [IntPtr]::Zero
}

# Returns the settings folder holding the taken-over scheme, or '' with the reason logged.
function Invoke-TakeOver([string[]]$Folders) {
    $ini = Join-Path (Resolve-Path -LiteralPath $TcDir).Path 'wincmd.ini'
    $env:COMMANDER_INI = $ini
    $set = New-StageSettings $work -FirstStart
    Set-StageFileDoPrefs $Lang 'dark'
    Write-Log "prefs: asked lang='$Lang', stored GuiLang='$((Get-ItemProperty 'HKCU:\Software\FileDO').PSObject.Properties['GuiLang']?.Value)'"
    $s = Start-StageCommander -Exe $exe -Settings $set -Runs $runs -Folders $Folders
    try {
        if ($s.Hwnd -eq [IntPtr]::Zero) { Write-Log 'takeover: no window'; return '' }
        $dlg = Get-StageDialog $s 10000
        if ($dlg -eq [IntPtr]::Zero) { Write-Log 'takeover: no first-start screen'; return '' }
        $radios = @(Get-StageElements $dlg 10 3000 | Where-Object { $_.Type -eq 'RadioButton' })
        Write-Log "takeover: first-start radios: $((0..($radios.Count - 1) | ForEach-Object { "$_=$($radios[$_].Name)" }) -join ' | ')"
        $mine = @($radios | Where-Object { $_.Name -match 'Total Commander' } | Select-Object -First 1)
        if (-not $mine.Count -or $radios.Count -lt 8) { Write-Log 'takeover: the Total Commander look is not offered'; return '' }
        $mine[0].Element.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Select()
        $radios[$radios.Count - 3].Element.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Select()
        Start-Sleep -Milliseconds 700
        [void](Save-ProcessShot $s 'takeover-1-first-start')
        [void](Send-StageChord $dlg 'Enter' 1500)
        $page = Get-StageDialog $s 10000
        if ($page -eq [IntPtr]::Zero) { Write-Log 'takeover: the Total Commander page did not open'; return '' }
        Start-Sleep -Milliseconds 800
        [void](Save-ProcessShot $s 'takeover-2-page')
        $buttons = @(Get-StageElements $page 20 4000 | Where-Object { $_.Type -eq 'Button' })
        $take = @($buttons | Where-Object { $_.Name -eq 'Перенести' -or $_.Name -eq 'Take over' } | Select-Object -First 1)
        if (-not $take.Count) { Write-Log "takeover: no Take over button among: $(@($buttons | ForEach-Object { $_.Name }) -join ' | ')"; return '' }
        if (-not (Invoke-StageElement $take[0].Element)) { Write-Log 'takeover: the button did not answer'; return '' }
        Start-Sleep -Seconds 3
        [void](Save-ProcessShot $s 'takeover-3-taken')
        [void](Close-StageExtraWindows $s)
    } finally { Stop-StageCommander $s; Remove-Item Env:COMMANDER_INI -ErrorAction SilentlyContinue }
    $scheme = Join-Path $set 'schemes\my-total-commander.json'
    if (-not (Test-Path -LiteralPath $scheme)) { Write-Log 'takeover: no scheme was written'; return '' }
    Copy-Item -LiteralPath $scheme -Destination (Join-Path $out 'my-total-commander.json') -Force
    Copy-Item -LiteralPath (Join-Path $set 'commander.json') -Destination (Join-Path $out 'takeover-commander.json') -Force
    Write-Log 'takeover: done, scheme written'
    return $set
}

# ---- high contrast ----------------------------------------------------------------------------------

if (-not ('FdContrast' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class FdContrast {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    public struct HIGHCONTRAST { public int cbSize; public int dwFlags; public IntPtr scheme; }
    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern bool SystemParametersInfo(uint action, uint param, ref HIGHCONTRAST value, uint winIni);
    public static bool IsOn() { var h = new HIGHCONTRAST(); h.cbSize = Marshal.SizeOf(h); SystemParametersInfo(0x42, (uint)h.cbSize, ref h, 0); return (h.dwFlags & 1) != 0; }
    public static bool Set(bool on, string name) {
        var h = new HIGHCONTRAST(); h.cbSize = Marshal.SizeOf(h); SystemParametersInfo(0x42, (uint)h.cbSize, ref h, 0);
        h.dwFlags = on ? (h.dwFlags | 1) : (h.dwFlags & ~1);
        var p = Marshal.StringToHGlobalUni(name); h.scheme = p;
        try { return SystemParametersInfo(0x43, (uint)h.cbSize, ref h, 3); } finally { Marshal.FreeHGlobal(p); }
    }
}
'@
}

# ---- run --------------------------------------------------------------------------------------------

Add-Type -AssemblyName System.Windows.Forms
$sw = [Diagnostics.Stopwatch]::StartNew()
$folders = New-ThemeData
$schemes = @(Get-ChildItem -LiteralPath (Join-Path (Split-Path $exe) 'schemes') -Filter '*.json' | ForEach-Object { $_.BaseName } | Sort-Object)
Write-Log "schemes: $($schemes -join ', ')"

try {
    if (-not $SkipLab) {
        $env:FILEDO_COLOUR_SHEET = (New-Item -ItemType Directory -Force -Path (Join-Path $out 'lab')).FullName
        $p = Start-Process -FilePath $exe -ArgumentList '--selftest', 'colour-lab' -PassThru -Wait
        Remove-Item Env:FILEDO_COLOUR_SHEET
        $labLog = Join-Path (Split-Path $exe) 'filedo_commander_selftest.log'
        if (Test-Path -LiteralPath $labLog) { Copy-Item -LiteralPath $labLog -Destination (Join-Path $out 'colour-lab.log') -Force }
        Write-Log "colour lab: exit $($p.ExitCode)"
    }

    foreach ($id in $schemes) {
        foreach ($theme in 'light', 'dark') {
            Invoke-ThemeCase "$id-$theme" $theme (New-StageSettings $work $id) $folders
        }
    }

    if (Test-Path -LiteralPath (Join-Path $TcDir 'wincmd.ini')) {
        $taken = Invoke-TakeOver $folders
        if ($taken) {
            foreach ($theme in 'light', 'dark') { Invoke-ThemeCase "my-total-commander-$theme" $theme $taken $folders }
        } else { $script:rows.Add([pscustomobject]@{ case = 'my-total-commander'; pictures = 0; note = 'take-over failed' }) }
    } else {
        $taken = ''
        Write-Log "takeover: skipped (no wincmd.ini in $TcDir)"
    }

    $was = [FdContrast]::IsOn()
    try {
        if ([FdContrast]::Set($true, 'High Contrast Black')) {
            Start-Sleep -Seconds 6
            Write-Log "high contrast on: $([FdContrast]::IsOn())"
            Invoke-ThemeCase 'highcontrast-total-commander-light' 'dark' (New-StageSettings $work 'total-commander-light') $folders
            if ($taken) { Invoke-ThemeCase 'highcontrast-my-total-commander' 'dark' $taken $folders }
        } else { $script:rows.Add([pscustomobject]@{ case = 'highcontrast'; pictures = 0; note = 'Windows refused high contrast' }) }
    } finally { [void][FdContrast]::Set($was, ''); Start-Sleep -Seconds 3 }
} finally {
    Restore-StageFileDoPrefs
    Get-Process -Name filedo_commander -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
}

$script:rows | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $out 'cases.json') -Encoding UTF8
$short = @($script:rows | Where-Object { $_.pictures -lt 4 })
Write-Log "commander-themes: $(if ($short.Count) { 'FAIL' } else { 'PASS' }) (cases=$($script:rows.Count) incomplete=$($short.Count) seconds=$([int]$sw.Elapsed.TotalSeconds))"
exit $(if ($short.Count) { 1 } else { 0 })
