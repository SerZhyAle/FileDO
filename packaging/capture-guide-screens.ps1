#Requires -Version 7.0
<#
.SYNOPSIS
  Re-takes the guide screenshots under docs/assets/guides/ from the current build (SP-0062 T6).

.DESCRIPTION
  DOC-EXTERNAL-QUALITY rule 6: a multi-step guide shows the interface as it is today, in the
  reader's language or language-neutral. The pictures are therefore produced, never drawn by hand:

    gui-<page>-<en|ru|ua|de|fr>.png  filedo_win.exe --capture-screens renders its own pages in each
                               language the site authors. It writes no setting (Capture.vb).
    msi-customize.png          The MSI's feature page, reached by driving the stock WiX dialogs
                               to "Choose what to install" and captured there; the dialog is then
                               cancelled, so nothing is installed. The WiX UI is English in every
                               locale, which makes this capture language-neutral.
    commander-<theme>-<lang>.png, commander-first-start-<lang>.png, ../commander-card.png
                               The Commander section's pictures (FILEDO-0519). They are the help
                               pictures Commander draws of itself (filedo_commander.exe --help-capture,
                               run per page, language and theme by filedo_win.exe --build-help) under
                               docs\help\img; -Commander copies them under the guide names, so a help
                               re-capture followed by -Commander refreshes the site. The card is the
                               English dark main window, the section's share image under docs\assets.
                               -Commander runs only this step: it opens no window.

  Run it after a GUI page, a rail label or the installer's feature tree changes, then look at the
  pictures before committing them. It opens windows, so run it on the stage machine via
  `windows-stage.ps1 run` with the built program and MSI pushed (pass `-OutDir` or pull
  `docs\assets\guides`), not on the owner's desktop. -SkipGui retakes only the MSI picture, -SkipMsi only
  the program's pages.

  Exit: 0 = every picture written, 1 = one failed, 2 = a prerequisite is missing.
#>
[CmdletBinding()]
param(
    [string]$Gui,
    [string]$Msi,
    [string]$OutDir,
    [switch]$SkipMsi,
    [switch]$SkipGui,
    [switch]$Commander
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
function Resolve-CallerPath([string]$p, [string]$base) {
    if ([IO.Path]::IsPathRooted($p)) { return [IO.Path]::GetFullPath($p) }
    return [IO.Path]::GetFullPath((Join-Path $base $p))
}
$root = Split-Path $PSScriptRoot -Parent
$basePwd = (Get-Location).ProviderPath
$filedoHelper = Join-Path $root 'scripts\filedo-cli.ps1'
if (Test-Path -LiteralPath $filedoHelper) { . $filedoHelper }
$useFileDo = [bool](Get-Command Copy-FileDoItem -ErrorAction SilentlyContinue)
function Test-Guard([string]$p) { if ($useFileDo) { Test-FileDoPath $p } else { Test-Path -LiteralPath $p } }
$out = if ($OutDir) { Resolve-CallerPath $OutDir $basePwd } else { Join-Path $root 'docs\assets\guides' }
if ($useFileDo) { New-FileDoDirectory -Path $out } else { New-Item -ItemType Directory -Force -Path $out | Out-Null }

$failed = $false
if ($Commander) {
    # Help languages are uk-named; the guide pictures use the site's ua (gui-<page>-ua.png).
    $helpImg = Join-Path $root 'docs\help\img'
    $copies = [System.Collections.Generic.List[object]]::new()
    foreach ($lang in 'en', 'ru', 'uk', 'de', 'fr') {
        $siteLang = if ($lang -eq 'uk') { 'ua' } else { $lang }
        foreach ($theme in 'dark', 'light') { $copies.Add(@("commander.$lang.$theme.png", (Join-Path $out "commander-$theme-$siteLang.png"))) }
        $copies.Add(@("commander-first-start.$lang.dark.png", (Join-Path $out "commander-first-start-$siteLang.png")))
    }
    $copies.Add(@('commander.en.dark.png', (Join-Path (Split-Path $out -Parent) 'commander-card.png')))
    foreach ($c in $copies) {
        $src = Join-Path $helpImg $c[0]
        if (-not (Test-Guard $src)) { Write-Host "capture: COULD NOT VERIFY (no help picture $src - run filedo_win.exe --build-help first)" -ForegroundColor Yellow; exit 2 }
        if ($useFileDo) { Copy-FileDoItem -Source $src -Destination $c[1] -Replace -Permanent } else { Copy-Item -LiteralPath $src -Destination $c[1] -Force }
        Write-Host "  cmdr  $($c[1])"
    }
    $SkipGui = $true; $SkipMsi = $true
}
if (-not $SkipGui) {
    if (-not $Gui) {
        $candidates = @(
            (Join-Path $root 'filedo_wpf\bin\Release\net10.0-windows\filedo_win.exe'),
            (Join-Path $root 'dist\bin\filedo_win.exe')
        )
        $Gui = $candidates | Where-Object { Test-Guard $_ } | Select-Object -First 1
        if (-not $Gui) { $Gui = $candidates[0] }
    } else {
        $Gui = Resolve-CallerPath $Gui $basePwd
    }
    if (-not (Test-Guard $Gui)) { Write-Host "capture: COULD NOT VERIFY (no GUI build at $Gui - run build.ps1 first)" -ForegroundColor Yellow; exit 2 }
    $p = Start-Process -FilePath $Gui -ArgumentList '--capture-screens', "`"$out`"" -Wait -PassThru
    if ($p.ExitCode -ne 0) { Write-Host "  FAIL  filedo_win.exe --capture-screens exit $($p.ExitCode)" -ForegroundColor Red; $failed = $true }
    else { Write-Host "  gui   pages written to $out" }
}

if (-not $SkipMsi) {
    if ($Msi) { $Msi = Resolve-CallerPath $Msi $basePwd }
    elseif ($useFileDo) {
        $distDir = Join-Path $root 'dist'
        if (Test-FileDoPath -Path $distDir -PathType Container) { $Msi = Get-FileDoListing -Path $distDir -Name '*-windows-x64.msi' -Newest | Select-Object -First 1 }
    } else {
        $Msi = Get-ChildItem (Join-Path $root 'dist') -Filter '*-windows-x64.msi' -ErrorAction SilentlyContinue | Sort-Object LastWriteTime -Descending | Select-Object -First 1 -ExpandProperty FullName
    }
    if (-not $Msi) { Write-Host "capture: COULD NOT VERIFY (no MSI in dist\ - build.ps1 without -SkipInstaller, or pass -Msi)" -ForegroundColor Yellow; exit 2 }

    Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Drawing
    if (-not ('CaptureNative' -as [type])) {
        Add-Type @'
using System; using System.Runtime.InteropServices;
public static class CaptureNative {
  [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h, IntPtr hdc, uint f);
  [DllImport("user32.dll")] public static extern IntPtr SendMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool SystemParametersInfo(uint action, uint u, ref int v, uint ini);
  [DllImport("user32.dll", EntryPoint = "SystemParametersInfo")] public static extern bool SetParameter(uint action, uint u, IntPtr v, uint ini);
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int L, T, R, B; }
}
'@
    }
    $A = [System.Windows.Automation.AutomationElement]
    $scope = [System.Windows.Automation.TreeScope]
    # MSI dialogs are replaced, not updated, on every page: the window is found again each step.
    function Find-SetupWindow([int]$procId) {
        # Up to 120 s: Windows Installer shows "Preparing to install" for most of a minute on a first open.
        for ($i = 0; $i -lt 600; $i++) {
            $c = [System.Windows.Automation.PropertyCondition]::new($A::ProcessIdProperty, $procId)
            foreach ($w in $A::RootElement.FindAll($scope::Children, $c)) { if ($w.Current.Name -like '*Setup*') { return $w } }
            Start-Sleep -Milliseconds 200
        }
        throw 'the setup window did not open'
    }
    # The window found may be the page that is just closing, so each try looks it up again (30 s: the
    # licence page is slow to fill on a first open).
    function Find-Control([int]$procId, [string]$name) {
        for ($i = 0; $i -lt 150; $i++) {
            $e = (Find-SetupWindow $procId).FindFirst($scope::Descendants, [System.Windows.Automation.PropertyCondition]::new($A::NameProperty, $name))
            if ($e) { return $e }
            Start-Sleep -Milliseconds 200
        }
        throw "the setup dialog has no control '$name'"
    }
    # The MSI's controls expose no Invoke pattern; a BM_CLICK is what a mouse click sends.
    function Click([int]$procId, [string]$name) {
        $e = Find-Control $procId $name
        [void][CaptureNative]::SendMessage([IntPtr]$e.Current.NativeWindowHandle, 0x00F5, [IntPtr]::Zero, [IntPtr]::Zero)
        Start-Sleep -Milliseconds 700
    }

    $file = Join-Path $out 'msi-customize.png'
    # With a screen reader flagged (a stage machine may carry one) Windows Installer appends each feature's
    # state to its name in the tree; the flag is cleared for the capture and put back.
    $reader = 0
    [void][CaptureNative]::SystemParametersInfo(0x0046, 0, [ref]$reader, 0)
    if ($reader) { [void][CaptureNative]::SetParameter(0x0047, 0, [IntPtr]::Zero, 2) }
    $m = Start-Process msiexec.exe -ArgumentList '/i', "`"$Msi`"" -PassThru
    try {
        Click $m.Id 'Next'
        Click $m.Id 'I accept the terms in the License Agreement'
        Click $m.Id 'Next'
        [void](Find-Control $m.Id 'Choose what to install')
        $w = Find-SetupWindow $m.Id
        Start-Sleep -Milliseconds 600
        $h = [IntPtr]$w.Current.NativeWindowHandle
        $r = [CaptureNative+RECT]::new()
        [void][CaptureNative]::GetWindowRect($h, [ref]$r)
        $bmp = [System.Drawing.Bitmap]::new($r.R - $r.L, $r.B - $r.T)
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $hdc = $g.GetHdc()
        [void][CaptureNative]::PrintWindow($h, $hdc, 2)
        $g.ReleaseHdc($hdc); $g.Dispose()
        $bmp.Save($file, [System.Drawing.Imaging.ImageFormat]::Png); $bmp.Dispose()
        Write-Host "  msi   $file"
    } catch {
        Write-Host "  FAIL  MSI capture: $($_.Exception.Message)" -ForegroundColor Red
        $failed = $true
    } finally {
        try { Click $m.Id 'Cancel'; Click $m.Id 'Yes' } catch { }
        if ($useFileDo) { [void](Wait-FileDoPid -ProcessId $m.Id -Timeout '2s') } else { Start-Sleep -Seconds 2 }
        if (-not $m.HasExited) {
            if ($useFileDo) { Stop-FileDoProcess -ProcessId $m.Id -Name 'msiexec.exe' } else { Stop-Process -Id $m.Id -Force }
        }
        if ($reader) { [void][CaptureNative]::SetParameter(0x0047, 1, [IntPtr]::Zero, 2) }
    }
}

if ($failed) { Write-Host 'capture: FAIL' -ForegroundColor Red; exit 1 }
Write-Host 'capture: PASS - review the pictures before committing them' -ForegroundColor Green
exit 0
