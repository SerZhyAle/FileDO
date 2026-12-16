<#
.SYNOPSIS
  Capture the FileDO window, one PNG per page and interface language, for the Store listing.

.DESCRIPTION
  filedo_win.exe is a WPF window (`filedo_wpf`), so unlike a web UI it cannot be driven by a URL. The
  script starts the freshly staged exe once per language and page, sizes the window, chooses the
  page's row in the left rail by UI Automation (`InvokePattern` / `SelectionItemPattern` - the row
  is found by its label, read from `filedo_wpf\Localization.vb`), and grabs the client area with
  PrintWindow.

  It takes the foreground for a few seconds per shot and parks the mouse pointer in a corner so
  no row is drawn hovered: run it on the stage machine via `windows-stage.ps1 run` (pushing the
  built program folder, `msix\make-screenshots.ps1`, `scripts\filedo-cli.ps1`, and
  `filedo_wpf\Localization.vb`), not on the owner's desktop.

  Everything it changes is put back: the developer's HKCU\Software\FileDO values (language,
  theme, placement, folded rail groups) are snapshotted first and restored in a finally block,
  and the demo file it creates for the "Secure a file" page is deleted. The window is
  killed rather than closed, because a graceful close writes the window placement.

  Output: msix\screenshots\<page>-<store-locale>.png (Partner Center locale codes), PNG,
  never wider than 1920 px. The capture is sized in DESIGN pixels and scaled by the window's
  DPI, so the composition is the same on any display; the Store wants 1366x768 up to 3840x2160.

  Runs under Windows PowerShell 5.1 (UI Automation is a .NET Framework assembly); started from
  PowerShell 7 it re-launches itself.

.PARAMETER Exe
  filedo_win.exe to run. Default: msix\stage\filedo_win.exe, falling back to dist\bin\filedo_win.exe
  when msix\stage\ is not present (for example on a pushed stage run).

.PARAMETER Language
  Interface languages (comma separated). Default: en,ru,uk,de,fr - the five the GUI ships.

.PARAMETER Page
  capacity, speed, duplicates, secure, wipe (comma separated). The ORDER is the order of
  DesktopScreenshot1..N in the listing and is shared with build-store-listing-csv.ps1.

.EXAMPLE
  .\msix\make-screenshots.ps1 -Language en -Page capacity     # one shot to look at
#>
[CmdletBinding()]
param(
    [string]$Exe,
    [string]$Language = "en,ru,uk,de,fr",
    [string]$Page = "capacity,speed,duplicates,secure,wipe",
    # dark or light. The Store set is dark; the light set is the APP-STYLE rung-3 pair. The
    # red-cross check below refuses to save a shot in which a control's paint threw.
    [ValidateSet('light', 'dark')]
    [string]$Theme = 'dark',
    # Client size in design pixels; the window's DPI scales it.
    [int]$ClientWidth = 1600,
    [int]$ClientHeight = 1000,
    [string]$OutDir,
    # Grab the real screen (CopyFromScreen) instead of asking the window to print itself. Slower
    # and needs the window unobstructed, but it is exactly what a user sees: use it to tell a
    # real defect from a PrintWindow artefact.
    [switch]$Live,
    # Display to capture on, by device name (\\.\DISPLAY2). Default: the primary display. A
    # display at another scaling is how the rail is proven at 100 % / 150 % (SP-0016 T3/T4).
    [string]$Monitor,
    # With -Monitor: open the window straight onto that display (as a user whose window was last
    # closed there meets it on the next launch) instead of on the primary display and then
    # dragging it across. SP-0016 T4 needs both paths.
    [switch]$LaunchOnMonitor
)

$ErrorActionPreference = "Stop"

# UI Automation is a .NET Framework assembly: hand over to Windows PowerShell 5.1.
if ($PSVersionTable.PSEdition -ne 'Desktop') {
    $fwd = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $PSCommandPath)
    foreach ($k in $PSBoundParameters.Keys) {
        $v = $PSBoundParameters[$k]
        if ($v -is [System.Management.Automation.SwitchParameter]) { if ($v.IsPresent) { $fwd += "-$k" } }
        else { $fwd += "-$k"; $fwd += [string]$v }
    }
    & powershell.exe @fwd
    exit $LASTEXITCODE
}

function Resolve-CallerPath([string]$p, [string]$base) {
    if ([IO.Path]::IsPathRooted($p)) { return [IO.Path]::GetFullPath($p) }
    return [IO.Path]::GetFullPath((Join-Path $base $p))
}
$msix = $PSScriptRoot
$repo = Split-Path $msix -Parent
. (Join-Path $repo 'scripts\filedo-cli.ps1')
$basePwd = (Get-Location).ProviderPath
if (-not $Exe) {
    $candidates = @(
        (Join-Path $msix 'stage\filedo_win.exe'),
        (Join-Path $repo 'dist\bin\filedo_win.exe')
    )
    $Exe = $candidates | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
    if (-not $Exe) { $Exe = $candidates[0] }
} else {
    $Exe = Resolve-CallerPath $Exe $basePwd
}
if (-not $OutDir) { $OutDir = Join-Path $msix 'screenshots' }
else { $OutDir = Resolve-CallerPath $OutDir $basePwd }
$Languages = @($Language -split '[,; ]+' | Where-Object { $_ })
$Pages     = @($Page -split '[,; ]+' | Where-Object { $_ })

if (-not (Test-Path $Exe)) { throw "make-screenshots: $Exe not found. Run msix\build-msix.ps1 first (it stages the exes) or pass -Exe." }
foreach ($need in @('filedo.exe')) {
    if (-not (Test-Path (Join-Path (Split-Path $Exe -Parent) $need))) { throw "make-screenshots: $need is not beside $Exe." }
}
if (Test-FileDoProcessRunning -Name 'filedo_win.exe') {
    throw "make-screenshots: a filedo_win window is already open. A second launch would hand over to it (single-instance) and the capture would show the wrong window. Close it first."
}

# language code -> Partner Center locale, and page -> the rail row's localization key (Rail.vb)
# or a launch argument
$StoreLocale = @{ en = 'en-us'; ru = 'ru'; uk = 'uk'; de = 'de'; fr = 'fr' }
$PageRow     = @{ capacity = 'rail_job_capacity'; speed = 'rail_job_speed'; duplicates = 'rail_job_duplicates'; wipe = 'rail_job_wipe'; command = 'rail_job_command' }
# The rail is an accordion (one group open at a time), and a row in a folded group is not on
# screen for UI Automation to find. Each shot therefore starts with every group folded but the one
# that holds the page's row; a page that is a lone rail job (command) has no group to open.
$RailGroups = @('rail_group_check', 'rail_group_tidy', 'rail_group_erase', 'rail_group_protect', 'rail_group_disks')
$PageGroup  = @{ capacity = 'rail_group_check'; speed = 'rail_group_check'; duplicates = 'rail_group_tidy'; secure = 'rail_group_protect'; wipe = 'rail_group_erase'; command = '' }
foreach ($l in $Languages) { if (-not $StoreLocale.ContainsKey($l)) { throw "make-screenshots: unknown language '$l' (expected $($StoreLocale.Keys -join ' '))." } }
foreach ($p in $Pages)     { if (-not ($PageRow.ContainsKey($p) -or $p -eq 'secure')) { throw "make-screenshots: unknown page '$p' (expected capacity speed duplicates secure wipe command)." } }

Add-Type -AssemblyName System.Drawing, System.Windows.Forms, UIAutomationClient, UIAutomationTypes, WindowsBase
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class FdWin {
    [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
    [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
    [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
    [DllImport("user32.dll")] public static extern bool GetClientRect(IntPtr h, out RECT r);
    [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int cx, int cy, uint flags);
    [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h, IntPtr hdc, uint flags);
    [DllImport("user32.dll")] public static extern uint GetDpiForWindow(IntPtr h);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
    [StructLayout(LayoutKind.Sequential)] public struct POINT { public int X, Y; }
    [DllImport("user32.dll")] public static extern bool ClientToScreen(IntPtr h, ref POINT p);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int cmd);
    [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] public static extern IntPtr MonitorFromPoint(POINT p, uint flags);
    [DllImport("shcore.dll")] public static extern int GetDpiForMonitor(IntPtr mon, int type, out uint dx, out uint dy);
    public static int DpiAtPoint(int x, int y) { POINT p; p.X = x; p.Y = y; uint dx, dy; IntPtr m = MonitorFromPoint(p, 2); return GetDpiForMonitor(m, 0, out dx, out dy) == 0 ? (int)dx : 96; }
    // BGRA pixels; counted in compiled code because a PowerShell loop over ~5M pixels takes seconds.
    public static int CountPureRed(byte[] b) { int n = 0; for (int i = 0; i + 3 < b.Length; i += 4) if (b[i + 2] == 255 && b[i + 1] == 0 && b[i] == 0) n++; return n; }
}
'@
Add-Type -ReferencedAssemblies Accessibility -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class FdMsaa {
    [DllImport("oleacc.dll")]
    static extern int AccessibleObjectFromWindow(IntPtr hwnd, int id, ref Guid iid, [MarshalAs(UnmanagedType.Interface)] out object o);
    static Accessibility.IAccessible Of(IntPtr h) {
        Guid g = new Guid("618736E0-3C3D-11CF-810C-00AA00389B71");   // IID_IAccessible
        object o;
        int hr = AccessibleObjectFromWindow(h, unchecked((int)0xFFFFFFFC), ref g, out o);   // OBJID_CLIENT
        if (hr != 0) throw new Exception("AccessibleObjectFromWindow 0x" + hr.ToString("X8"));
        return (Accessibility.IAccessible)o;
    }
    public static string DefaultAction(IntPtr h) { return Of(h).get_accDefaultAction(0); }
    public static void DoDefault(IntPtr h) { Of(h).accDoDefaultAction(0); }
}
'@
# Per-monitor v2, like the GUI itself: otherwise every rectangle below is virtualized.
[void][FdWin]::SetProcessDpiAwarenessContext([IntPtr](-4))

# --- snapshot the developer's GUI settings; restored in finally -----------------------------
$keyPath = 'Software\FileDO'
function Get-Snapshot {
    $snap = @{}
    $k = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($keyPath)
    if ($k) {
        foreach ($n in $k.GetValueNames()) { $snap[$n] = @{ Value = $k.GetValue($n, $null, 'DoNotExpandEnvironmentNames'); Kind = $k.GetValueKind($n) } }
        $k.Close()
    }
    return $snap
}
function Restore-Snapshot($snap) {
    $k = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($keyPath)
    foreach ($n in @($k.GetValueNames())) { if (-not $snap.ContainsKey($n)) { $k.DeleteValue($n) } }
    foreach ($n in $snap.Keys) { $k.SetValue($n, $snap[$n].Value, $snap[$n].Kind) }
    $k.Close()
}
function Set-GuiSetting([string]$name, $value, [string]$kind = 'String') {
    $k = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($keyPath)
    $k.SetValue($name, $value, [Microsoft.Win32.RegistryValueKind]$kind)
    $k.Close()
}
function Clear-GuiSetting([string]$name) {
    $k = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($keyPath)
    if ($k.GetValueNames() -contains $name) { $k.DeleteValue($name) }
    $k.Close()
}

$AE = [System.Windows.Automation.AutomationElement]
function Find-ShellWindow([int]$procId) {
    $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ProcessIdProperty, $procId)
    for ($i = 0; $i -lt 80; $i++) {
        foreach ($w in $AE::RootElement.FindAll('Children', $cond)) {
            # The shell's window is titled "FileDO" or "<Page> - FileDO"; a question it asks is a second window.
            if (($w.Current.Name -eq 'FileDO' -or $w.Current.Name -like '* - FileDO') -and -not $w.Current.IsOffscreen -and $w.Current.NativeWindowHandle -ne 0) { return $w }
        }
        Start-Sleep -Milliseconds 250
    }
    return $null
}

# WinForms replaces a control whose OnPaint threw with a red-bordered box crossed by two red
# lines (pure 255,0,0) and never paints it again. The app's own reds are Theme tokens, never
# pure red, so a few hundred pure-red pixels mean a broken control is in the shot.
function Get-PureRedCount($bmp) {
    $rect = New-Object System.Drawing.Rectangle(0, 0, $bmp.Width, $bmp.Height)
    $data = $bmp.LockBits($rect, [System.Drawing.Imaging.ImageLockMode]::ReadOnly, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    try {
        $bytes = New-Object byte[] ($data.Stride * $data.Height)
        [System.Runtime.InteropServices.Marshal]::Copy($data.Scan0, $bytes, 0, $bytes.Length)
    } finally { $bmp.UnlockBits($data) }
    return [FdWin]::CountPureRed($bytes)
}

function Save-Png($bmp, [string]$path) {
    $maxW = 1920
    if ($bmp.Width -gt $maxW) {
        $h = [int][Math]::Round($bmp.Height * $maxW / $bmp.Width)
        $small = New-Object System.Drawing.Bitmap($maxW, $h)
        $g = [System.Drawing.Graphics]::FromImage($small)
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
        $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
        $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
        $g.DrawImage($bmp, 0, 0, $maxW, $h)
        $g.Dispose()
        $small.Save($path, [System.Drawing.Imaging.ImageFormat]::Png)
        $small.Dispose()
    } else {
        $bmp.Save($path, [System.Drawing.Imaging.ImageFormat]::Png)
    }
}

function Get-RailLabel([string]$lang, [string]$key) {
    # The row's label in the language the window was started in, read from the one table the
    # window reads it from, so the script never carries a second copy of the strings.
    $fn = @{ en = 'EnLines'; ru = 'RuLines'; uk = 'UkLines'; de = 'DeLines'; fr = 'FrLines' }[$lang]
    $src = [System.IO.File]::ReadAllText((Join-Path $msix "..\filedo_wpf\Localization.vb"))
    $start = $src.IndexOf("Private Function $fn()")
    if ($start -lt 0) { throw "Localization.vb has no $fn table" }
    $m = [regex]::Match($src.Substring($start), '"' + [regex]::Escape($key) + '\|([^"]*)"')
    if (-not $m.Success) { throw "Localization.vb $fn has no $key" }
    return $m.Groups[1].Value
}

function Invoke-RailRow($win, [string]$lang, [string]$key) {
    $label = Get-RailLabel $lang $key
    $cond = New-Object System.Windows.Automation.PropertyCondition($AE::NameProperty, $label)
    $candidates = @($win.FindAll('Descendants', $cond))
    foreach ($row in $candidates) {
        $ip = $null
        if ($row.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$ip)) {
            $ip.Invoke()
            return
        }
        $sp = $null
        if ($row.TryGetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern, [ref]$sp)) {
            $sp.Select()
            return
        }
        $tp = $null
        if ($row.TryGetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern, [ref]$tp)) {
            $tp.Toggle()
            return
        }
    }
    if ($candidates.Count -eq 0) { throw "the rail row '$label' ($key) was not found" }
    $h = [IntPtr]$candidates[0].Current.NativeWindowHandle
    if ($h -ne [IntPtr]::Zero -and [FdMsaa]::DefaultAction($h)) {
        [FdMsaa]::DoDefault($h)
        return
    }
    throw "the rail row '$label' ($key) supports neither InvokePattern, SelectionItemPattern, nor MSAA default action"
}

function Hide-VolumeLabel($win) {
    # The target box opens on a drive row, "C:\ (<label>, NTFS, ..)", and the label is whatever the
    # machine that takes the shot calls its volumes - the maintainer's own, once (AUD-61-F5). Rewrite
    # the box's text to the bare drive root through its Value pattern; the list and the volume itself
    # are not touched, and the page reads "C:\" as the same drive (TargetText).
    $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ControlTypeProperty, [System.Windows.Automation.ControlType]::ComboBox)
    foreach ($c in $win.FindAll('Descendants', $cond)) {
        $vp = $null
        if (-not $c.TryGetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern, [ref]$vp)) { continue }
        $m = [regex]::Match([string]$vp.Current.Value, '^([A-Za-z]:\\) \(')
        if ($m.Success) { $vp.SetValue($m.Groups[1].Value) }
    }
}

# A neutral path for the "Secure a file" page: temp paths carry the user name.
$demoDir  = Join-Path $env:PUBLIC "Documents\FileDO-demo"
$demoFile = Join-Path $demoDir "quarterly-report.docx"

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$snapshot = Get-Snapshot
$work = Split-Path $Exe -Parent
$made = New-Object System.Collections.ArrayList
try {
    if ($Pages -contains 'secure') {
        New-Item -ItemType Directory -Force -Path $demoDir | Out-Null
        [System.IO.File]::WriteAllText($demoFile, "FileDO screenshot demo file`r`n")
    }
    $target = [System.Windows.Forms.Screen]::PrimaryScreen
    if ($Monitor) {
        $target = [System.Windows.Forms.Screen]::AllScreens | Where-Object { $_.DeviceName -eq $Monitor } | Select-Object -First 1
        if (-not $target) { throw "make-screenshots: no display named '$Monitor' (have $(([System.Windows.Forms.Screen]::AllScreens | ForEach-Object DeviceName) -join ' '))." }
    }
    $screen = $target.WorkingArea
    # The window always opens on the primary display and is then moved, the way a user drags it:
    # a window opened straight onto a display at another scaling gets no WM_DPICHANGED.
    $launchArea = [System.Windows.Forms.Screen]::PrimaryScreen.WorkingArea
    $launchDpi = 0
    if ($Monitor -and $LaunchOnMonitor) {
        $launchArea = $screen
        $launchDpi = [FdWin]::DpiAtPoint($screen.Left + 50, $screen.Top + 50)
    }

    foreach ($lang in $Languages) {
        foreach ($pg in $Pages) {
            # settings first: the window reads them once, in its constructor
            Set-GuiSetting 'GuiLang' $lang
            Set-GuiSetting 'ShellTheme' $Theme
            Set-GuiSetting 'ShellRailCollapsed' ((@($RailGroups | Where-Object { $_ -ne $PageGroup[$pg] })) -join ';')
            Set-GuiSetting 'ShellPlacementV' 3 'DWord'
            if ($launchDpi) { Set-GuiSetting ShellDpi $launchDpi DWord }   # saved on that display: the rectangle is in its pixels
            else { Clear-GuiSetting ShellDpi }                               # no saved DPI: the rectangle is taken as it stands
            Set-GuiSetting 'ShellX' ($launchArea.Left + 40) 'DWord'
            Set-GuiSetting 'ShellY' ($launchArea.Top + 40) 'DWord'
            Set-GuiSetting 'ShellW' 1400 'DWord'
            Set-GuiSetting 'ShellH' 900 'DWord'
            Set-GuiSetting 'ShellMax' 0 'DWord'

            $launchArgs = @()
            if ($pg -eq 'secure') { $launchArgs = @("`"$demoFile`"") }
            $proc = if ($launchArgs.Count) { Start-Process $Exe -ArgumentList $launchArgs -PassThru -WorkingDirectory $env:TEMP } else { Start-Process $Exe -PassThru -WorkingDirectory $env:TEMP }
            try {
                $win = Find-ShellWindow $proc.Id
                if (-not $win) { throw "the shell window did not appear for $lang/$pg" }
                $h = [IntPtr]$win.Current.NativeWindowHandle
                Start-Sleep -Milliseconds 800
                if ($Monitor -and -not $LaunchOnMonitor) {
                    [void][FdWin]::SetWindowPos($h, [IntPtr]::Zero, $screen.Left + 40, $screen.Top + 40, 0, 0, 0x0001 -bor 0x0004)  # NOSIZE, NOZORDER
                    Start-Sleep -Milliseconds 1500   # the window re-scales to the new display's DPI
                }

                # size: client = design size * DPI/96, then move to the top-left of the work area
                $scale = [FdWin]::GetDpiForWindow($h) / 96.0
                $cw = [int][Math]::Round($ClientWidth * $scale); $ch = [int][Math]::Round($ClientHeight * $scale)
                $wr = New-Object FdWin+RECT; $cr = New-Object FdWin+RECT
                [void][FdWin]::GetWindowRect($h, [ref]$wr); [void][FdWin]::GetClientRect($h, [ref]$cr)
                $ncW = ($wr.Right - $wr.Left) - ($cr.Right - $cr.Left); $ncH = ($wr.Bottom - $wr.Top) - ($cr.Bottom - $cr.Top)
                [void][FdWin]::ShowWindow($h, 1)
                # HWND_TOPMOST (-1): the capture is of the window as a user sees it, so nothing may
                # cover it, and SetForegroundWindow alone is refused for a process not in the foreground.
                [void][FdWin]::SetWindowPos($h, [IntPtr](-1), $screen.Left, $screen.Top, $cw + $ncW, $ch + $ncH, 0x0040)  # SHOWWINDOW
                [void][FdWin]::SetForegroundWindow($h)
                Start-Sleep -Milliseconds 1500   # labels re-wrap after a resize

                [void][FdWin]::SetCursorPos($screen.Right - 5, $screen.Bottom - 5)   # out of the window: no hover state in the shot
                if ($PageRow.ContainsKey($pg)) {
                    $win = Find-ShellWindow $proc.Id
                    Invoke-RailRow $win $lang $PageRow[$pg]
                    Start-Sleep -Milliseconds 1200
                } else {
                    Start-Sleep -Milliseconds 800
                }
                Hide-VolumeLabel (Find-ShellWindow $proc.Id)
                Start-Sleep -Milliseconds 400

                [void][FdWin]::GetClientRect($h, [ref]$cr)
                $w = $cr.Right - $cr.Left; $hh = $cr.Bottom - $cr.Top
                $bmp = New-Object System.Drawing.Bitmap($w, $hh)
                $g = [System.Drawing.Graphics]::FromImage($bmp)
                if ($Live) {
                    $origin = New-Object FdWin+POINT
                    [void][FdWin]::ClientToScreen($h, [ref]$origin)
                    $g.CopyFromScreen($origin.X, $origin.Y, 0, 0, (New-Object System.Drawing.Size($w, $hh)))
                    $g.Dispose()
                } else {
                    $hdc = $g.GetHdc()
                    $ok = [FdWin]::PrintWindow($h, $hdc, 3)   # PW_CLIENTONLY | PW_RENDERFULLCONTENT
                    $g.ReleaseHdc($hdc); $g.Dispose()
                    if (-not $ok) { throw "PrintWindow failed for $lang/$pg" }
                }
                $red = Get-PureRedCount $bmp
                if ($red -gt 200) { $bmp.Dispose(); throw "a control in the $lang/$pg shot painted as a WinForms red-cross placeholder ($red pure-red pixels). That is an OnPaint exception in the app: not saved." }
                $out = Join-Path $OutDir ("{0}-{1}.png" -f $pg, $StoreLocale[$lang])
                Save-Png $bmp $out
                $bmp.Dispose()
                $img = [System.Drawing.Image]::FromFile($out)
                Write-Host ("  {0,-24} {1}x{2}  (window {3}x{4} @ {5:P0})" -f (Split-Path $out -Leaf), $img.Width, $img.Height, $w, $hh, $scale) -ForegroundColor Green
                $img.Dispose()
                [void]$made.Add($out)
            } finally {
                # killed, not closed: a graceful close writes the window placement
                if ($proc -and -not $proc.HasExited) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue }
                Start-Sleep -Milliseconds 500
            }
        }
    }
} finally {
    Restore-Snapshot $snapshot
    if (Test-Path $demoFile) { [System.IO.File]::Delete($demoFile) }
    if ((Test-Path $demoDir) -and -not (Get-ChildItem $demoDir -Force)) { [System.IO.Directory]::Delete($demoDir) }
}
Write-Host "$($made.Count) screenshot(s) written to $OutDir" -ForegroundColor Cyan
