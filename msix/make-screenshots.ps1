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
  never wider than 1920 px. Slot 1 (`commander`) defaults to a high-contrast light Explorer
  scheme at 1366x768 (16:9) with localized demo folders/files and a clean top caption strip
  composed from `msix\listing\<lang>.txt` (PRODUCT-IDENTITY rule 7); other pages are sized in
  DESIGN pixels and scaled by the window's DPI. The Store wants 1366x768 up to 3840x2160.

  Runs under Windows PowerShell 5.1 (UI Automation is a .NET Framework assembly); started from
  PowerShell 7 it re-launches itself.

.PARAMETER Exe
  filedo_win.exe to run. Default: msix\stage\filedo_win.exe, falling back to dist\bin\filedo_win.exe
  when msix\stage\ is not present (for example on a pushed stage run).

  The "commander" page is FileDO Commander (filedo_commander.exe), a window of its own. It is
  started over a generated demo tree in <system drive>\FileDO-store-demo (no user name in any path
  on screen) with a scratch settings folder and a scratch job state folder, so nothing of the
  user's Commander settings, folders or jobs is read or shown. The tree is removed afterwards.

.PARAMETER Language
  Interface languages (comma separated). Default: en,ru,uk,de,fr - the five the GUI ships.

.PARAMETER Page
  commander,capacity,speed,duplicates,secure,wipe (comma separated). The ORDER is the order of
  DesktopScreenshot1..N in the listing and is shared with build-store-listing-csv.ps1.

.EXAMPLE
  .\msix\make-screenshots.ps1 -Language en -Page commander    # Slot 1 hero shot to look at
#>
[CmdletBinding()]
param(
    [string]$Exe,
    [string]$Language = "en,ru,uk,de,fr",
    [string]$Page = "commander,capacity,speed,duplicates,secure,wipe",
    # filedo_commander.exe for the "commander" page. Default: beside -Exe, else dist\commander.
    [string]$CommanderExe,
    # dark or light. Non-commander pages default to dark; commander defaults to -CommanderTheme (light).
    [ValidateSet('light', 'dark')]
    [string]$Theme = 'dark',
    # High-contrast light theme and panel scheme for Slot 1 (commander) so text stays crisp at ~360 px card scale.
    [ValidateSet('light', 'dark')]
    [string]$CommanderTheme = 'light',
    [string]$CommanderScheme = 'explorer',
    [int]$CommanderFontSize = 15,
    [int]$HeroWidth = 1366,
    [int]$HeroHeight = 768,
    # Omit the localized caption strip on the commander hero shot (for raw window inspections).
    [switch]$NoHeroCaption,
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
    $absent = @(Get-FileDoMissingPath -Path $candidates)
    $Exe = $candidates | Where-Object { $absent -notcontains $_ } | Select-Object -First 1
    if (-not $Exe) { $Exe = $candidates[0] }
} else {
    $Exe = Resolve-CallerPath $Exe $basePwd
}
if ($CommanderExe) { $CommanderExe = Resolve-CallerPath $CommanderExe $basePwd }
else {
    $candidates = @((Join-Path (Split-Path $Exe -Parent) 'filedo_commander.exe'), (Join-Path $repo 'dist\commander\filedo_commander.exe'))
    $absent = @(Get-FileDoMissingPath -Path $candidates)
    $CommanderExe = $candidates | Where-Object { $absent -notcontains $_ } | Select-Object -First 1
    if (-not $CommanderExe) { $CommanderExe = $candidates[0] }
}
if (-not $OutDir) { $OutDir = Join-Path $msix 'screenshots' }
else { $OutDir = Resolve-CallerPath $OutDir $basePwd }
$Languages = @($Language -split '[,; ]+' | Where-Object { $_ })
$Pages     = @($Page -split '[,; ]+' | Where-Object { $_ })

$cliBeside = Join-Path (Split-Path $Exe -Parent) 'filedo.exe'
$absent = @(Get-FileDoMissingPath -Path @($Exe, $cliBeside))
if ($absent -contains $Exe) { throw "make-screenshots: $Exe not found. Run msix\build-msix.ps1 first (it stages the exes) or pass -Exe." }
if ($absent -contains $cliBeside) { throw "make-screenshots: filedo.exe is not beside $Exe." }
if (Test-FileDoProcessRunning -Name 'filedo_win.exe') {
    throw "make-screenshots: a filedo_win window is already open. A second launch would hand over to it (single-instance) and the capture would show the wrong window. Close it first."
}

if ($Pages -contains 'commander') {
    if (-not (Test-FileDoPath $CommanderExe)) { throw "make-screenshots: $CommanderExe not found. Build first (build.ps1) or pass -CommanderExe." }
    if (Test-FileDoProcessRunning -Name 'filedo_commander.exe') { throw "make-screenshots: a Commander window is already open. Close it first." }
}

# language code -> Partner Center locale, and page -> the rail row's localization key (Rail.vb)
# or a launch argument
$StoreLocale = @{ en = 'en-us'; ru = 'ru'; uk = 'uk'; de = 'de'; fr = 'fr' }
$PageRow     = @{ capacity = 'rail_job_capacity'; speed = 'rail_job_speed'; duplicates = 'rail_job_duplicates'; wipe = 'rail_job_wipe'; command = 'rail_job_command' }
# The rail is an accordion (one group open at a time), and a row in a folded group is not on
# screen for UI Automation to find. Each shot therefore starts with every group folded but the one
# that holds the page's row; a page that is a lone rail job (command) has no group to open.
$RailGroups = @('rail_group_check', 'rail_group_tidy', 'rail_group_erase', 'rail_group_protect', 'rail_group_disks')
$PageGroup  = @{ capacity = 'rail_group_check'; speed = 'rail_group_check'; duplicates = 'rail_group_tidy'; secure = 'rail_group_protect'; wipe = 'rail_group_erase'; command = ''; commander = '' }
foreach ($l in $Languages) { if (-not $StoreLocale.ContainsKey($l)) { throw "make-screenshots: unknown language '$l' (expected $($StoreLocale.Keys -join ' '))." } }
foreach ($p in $Pages)     { if (-not ($PageRow.ContainsKey($p) -or $p -eq 'secure' -or $p -eq 'commander')) { throw "make-screenshots: unknown page '$p' (expected capacity speed duplicates secure wipe command commander)." } }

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
function Find-CommanderWindow([int]$procId) {
    $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ProcessIdProperty, $procId)
    for ($i = 0; $i -lt 80; $i++) {
        foreach ($w in $AE::RootElement.FindAll('Children', $cond)) {
            if (-not $w.Current.IsOffscreen -and $w.Current.NativeWindowHandle -ne 0 -and $w.Current.Name -like '*Commander*') { return $w }
        }
        Start-Sleep -Milliseconds 250
    }
    return $null
}

# Commander's demo: two folders of localized invented names, fixed dates and sizes, and a settings
# folder that opens the panels in a high-contrast scheme. Non-ASCII literals stay \uXXXX-escaped so
# this script stays pure ASCII and safe under Windows PowerShell 5.1.
function Get-CommanderDemoSpec([string]$lang) {
    $specs = @{
        en = @{
            Left = 'Documents'; Right = 'Pictures'
            LDirs = @('Archive', 'Contracts', 'Invoices', 'Reports')
            RDirs = @('City walks', 'Family', 'Summer')
            LFiles = @('budget-2026.xlsx', 'cover-letter.docx', 'meeting-notes.txt', 'project-plan.pdf', 'price-list.csv', 'presentation.pptx', 'reading-list.md', 'backup-2025.zip', 'user-manual.pdf')
            RFiles = @('beach.jpg', 'mountains.jpg', 'old-town.jpg', 'floor-plan.png', 'logo-draft.png', 'sunset.jpg', 'garden.heic', 'holiday-clip.mp4', 'scan-0001.tif')
        }
        ru = @{
            Left = '\u0414\u043e\u043a\u0443\u043c\u0435\u043d\u0442\u044b'; Right = '\u0424\u043e\u0442\u043e'
            LDirs = @('\u0410\u0440\u0445\u0438\u0432', '\u0414\u043e\u0433\u043e\u0432\u043e\u0440\u044b', '\u041e\u0442\u0447\u0451\u0442\u044b', '\u0421\u0447\u0435\u0442\u0430')
            RDirs = @('\u0413\u043e\u0440\u043e\u0434', '\u041b\u0435\u0442\u043e', '\u0421\u0435\u043c\u044c\u044f')
            LFiles = @('\u0431\u044e\u0434\u0436\u0435\u0442-2026.xlsx', '\u043f\u0438\u0441\u044c\u043c\u043e.docx', '\u0437\u0430\u043c\u0435\u0442\u043a\u0438.txt', '\u043f\u043b\u0430\u043d-\u043f\u0440\u043e\u0435\u043a\u0442\u0430.pdf', '\u043f\u0440\u0430\u0439\u0441-\u043b\u0438\u0441\u0442.csv', '\u043f\u0440\u0435\u0437\u0435\u043d\u0442\u0430\u0446\u0438\u044f.pptx', '\u043a\u043d\u0438\u0433\u0438.md', '\u043a\u043e\u043f\u0438\u044f-2025.zip', '\u0438\u043d\u0441\u0442\u0440\u0443\u043a\u0446\u0438\u044f.pdf')
            RFiles = @('\u043f\u043b\u044f\u0436.jpg', '\u0433\u043e\u0440\u044b.jpg', '\u0441\u0442\u0430\u0440\u044b\u0439-\u0433\u043e\u0440\u043e\u0434.jpg', '\u043f\u043b\u0430\u043d-\u044d\u0442\u0430\u0436\u0430.png', '\u043c\u0430\u043a\u0435\u0442-\u043b\u043e\u0433\u043e.png', '\u0437\u0430\u043a\u0430\u0442.jpg', '\u0441\u0430\u0434.heic', '\u0432\u0438\u0434\u0435\u043e-\u043e\u0442\u043f\u0443\u0441\u043a.mp4', '\u0441\u043a\u0430\u043d-0001.tif')
        }
        uk = @{
            Left = '\u0414\u043e\u043a\u0443\u043c\u0435\u043d\u0442\u0438'; Right = '\u0424\u043e\u0442\u043e'
            LDirs = @('\u0410\u0440\u0445\u0456\u0432', '\u0414\u043e\u0433\u043e\u0432\u043e\u0440\u0438', '\u0417\u0432\u0456\u0442\u0438', '\u0420\u0430\u0445\u0443\u043d\u043a\u0438')
            RDirs = @('\u041b\u0456\u0442\u043e', '\u041c\u0456\u0441\u0442\u043e', '\u0420\u043e\u0434\u0438\u043d\u0430')
            LFiles = @('\u0431\u044e\u0434\u0436\u0435\u0442-2026.xlsx', '\u043b\u0438\u0441\u0442.docx', '\u043d\u043e\u0442\u0430\u0442\u043a\u0438.txt', '\u043f\u043b\u0430\u043d-\u043f\u0440\u043e\u0454\u043a\u0442\u0443.pdf', '\u043f\u0440\u0430\u0439\u0441-\u043b\u0438\u0441\u0442.csv', '\u043f\u0440\u0435\u0437\u0435\u043d\u0442\u0430\u0446\u0456\u044f.pptx', '\u043a\u043d\u0438\u0433\u0438.md', '\u043a\u043e\u043f\u0456\u044f-2025.zip', '\u0456\u043d\u0441\u0442\u0440\u0443\u043a\u0446\u0456\u044f.pdf')
            RFiles = @('\u043f\u043b\u044f\u0436.jpg', '\u0433\u043e\u0440\u0438.jpg', '\u0441\u0442\u0430\u0440\u0435-\u043c\u0456\u0441\u0442\u043e.jpg', '\u043f\u043b\u0430\u043d-\u043f\u043e\u0432\u0435\u0440\u0445\u0443.png', '\u043c\u0430\u043a\u0435\u0442-\u043b\u043e\u0433\u043e.png', '\u0437\u0430\u0445\u0456\u0434-\u0441\u043e\u043d\u0446\u044f.jpg', '\u0441\u0430\u0434.heic', '\u0432\u0456\u0434\u0435\u043e-\u0432\u0456\u0434\u043f\u0443\u0441\u0442\u043a\u0430.mp4', '\u0441\u043a\u0430\u043d-0001.tif')
        }
        de = @{
            Left = 'Dokumente'; Right = 'Bilder'
            LDirs = @('Archiv', 'Berichte', 'Rechnungen', 'Vertr\u00e4ge')
            RDirs = @('Familie', 'Sommer', 'Stadt')
            LFiles = @('budget-2026.xlsx', 'anschreiben.docx', 'notizen.txt', 'projektplan.pdf', 'preisliste.csv', 'pr\u00e4sentation.pptx', 'leseliste.md', 'sicherung-2025.zip', 'handbuch.pdf')
            RFiles = @('strand.jpg', 'berge.jpg', 'altstadt.jpg', 'grundriss.png', 'logo-entwurf.png', 'sonnenuntergang.jpg', 'garten.heic', 'urlaubsvideo.mp4', 'scan-0001.tif')
        }
        fr = @{
            Left = 'Documents'; Right = 'Photos'
            LDirs = @('Archives', 'Contrats', 'Factures', 'Rapports')
            RDirs = @('\u00c9t\u00e9', 'Famille', 'Ville')
            LFiles = @('budget-2026.xlsx', 'lettre.docx', 'notes.txt', 'plan-projet.pdf', 'tarifs.csv', 'pr\u00e9sentation.pptx', 'lectures.md', 'sauvegarde-2025.zip', 'manuel.pdf')
            RFiles = @('plage.jpg', 'montagne.jpg', 'vieille-ville.jpg', 'plan-\u00e9tage.png', 'logo-brouillon.png', 'coucher-soleil.jpg', 'jardin.heic', 'vid\u00e9o-vacances.mp4', 'scan-0001.tif')
        }
    }
    if (-not $specs.ContainsKey($lang)) { $lang = 'en' }
    $raw = $specs[$lang]
    return @{
        Left   = [regex]::Unescape($raw.Left)
        Right  = [regex]::Unescape($raw.Right)
        LDirs  = @($raw.LDirs  | ForEach-Object { [regex]::Unescape($_) })
        RDirs  = @($raw.RDirs  | ForEach-Object { [regex]::Unescape($_) })
        LFiles = @($raw.LFiles | ForEach-Object { [regex]::Unescape($_) })
        RFiles = @($raw.RFiles | ForEach-Object { [regex]::Unescape($_) })
    }
}

function Set-DemoStamp([string[]]$Paths, [datetime]$When) {
    if (Test-FileDoCliOperation 'touch') {
        $date = $When.ToString('yyyy-MM-dd HH:mm:ss', [Globalization.CultureInfo]::InvariantCulture)
        $res = Invoke-FileDoJson -Operation 'touch' -Arguments (@('touch') + $Paths + @('--date', $date, '--modified', '--permanent'))
        if ($res.Ok) { return }
    }
    foreach ($p in $Paths) {
        if ([IO.Directory]::Exists($p)) { [IO.Directory]::SetLastWriteTime($p, $When) } else { [IO.File]::SetLastWriteTime($p, $When) }
    }
}

function New-CommanderDemo([string]$root, [string]$lang) {
    $marker = Join-Path $root '.filedo-store-demo'
    $absent = @(Get-FileDoMissingPath -Path @($root, $marker))
    if ($absent -notcontains $root -and $absent -contains $marker) { throw "make-screenshots: $root exists and is not a demo folder of this script; move it away." }
    Remove-CommanderDemo $root
    New-FileDoDirectory -Path $root
    [System.IO.File]::WriteAllText($marker, 'msix\make-screenshots.ps1')
    $spec = Get-CommanderDemoSpec $lang
    $stamp = [datetime]'2026-01-15T10:30:00'
    $leftRoot = Join-Path $root $spec.Left
    $rightRoot = Join-Path $root $spec.Right
    foreach ($d in $spec.LDirs) { New-FileDoDirectory -Path (Join-Path $leftRoot $d) }
    foreach ($d in $spec.RDirs) { New-FileDoDirectory -Path (Join-Path $rightRoot $d) }
    $lSizes = @(48213, 24576, 3912, 824800, 12044, 4218880, 1630, 73400320, 2310144)
    $rSizes = @(3572864, 4125696, 2981888, 351000, 88412, 3014656, 1802240, 52428800, 6291456)
    $i = 0
    for ($k = 0; $k -lt $spec.LFiles.Count; $k++) {
        $path = Join-Path $leftRoot $spec.LFiles[$k]
        $s = [System.IO.File]::Create($path); $s.SetLength($lSizes[$k]); $s.Dispose()
        Set-DemoStamp $path $stamp.AddDays(-3 * $i).AddMinutes(17 * $i)
        $i++
    }
    for ($k = 0; $k -lt $spec.RFiles.Count; $k++) {
        $path = Join-Path $rightRoot $spec.RFiles[$k]
        $s = [System.IO.File]::Create($path); $s.SetLength($rSizes[$k]); $s.Dispose()
        Set-DemoStamp $path $stamp.AddDays(-3 * $i).AddMinutes(17 * $i)
        $i++
    }
    $demoFolders = @(Get-FileDoListing -Path $root -Type dir -Recurse)
    if ($demoFolders.Count) { Set-DemoStamp $demoFolders $stamp }
    $settings = Join-Path $root '.settings'
    $state = Join-Path $root '.state'
    foreach ($d in $settings, $state) { New-FileDoDirectory -Path $d }
    Set-FileDoHidden -Path $settings, $state
    # commander.json keeps the first-start screen away and sets a crisp high-contrast presentation.
    $cfg = @{
        'look.scheme'        = $CommanderScheme
        'look.panelFontSize' = $CommanderFontSize
        'look.panelFontBold' = $true
        'look.sizeFormat'    = 'auto'
        'look.extColumn'     = $false
        'layout.commandLine' = $false
        'layout.driveBar'    = 'shared'
        # The names stay whole at this font size: the bar between the panels would take their room.
        'bars.center' = $false
    }
    [System.IO.File]::WriteAllText((Join-Path $settings 'commander.json'), (ConvertTo-Json $cfg -Depth 4), (New-Object System.Text.UTF8Encoding($false)))
    $leftPanel = @{ tabs = @(@{ folder = $leftRoot }); activeTab = 0 }
    $rightPanel = @{ tabs = @(@{ folder = $rightRoot }); activeTab = 0 }
    if ($lang -eq 'en') {
        # en-US 12-hour timestamps (e.g. 12/25/2025 12:29 PM) need a wider Date column at bold 15 pt.
        $leftPanel['columnWidths'] = @{ date = 240 }
        $rightPanel['columnWidths'] = @{ date = 240 }
    }
    $pc = @{
        'panels.window0' = @{
            left   = $leftPanel
            right  = $rightPanel
            ratio  = 0.5
            active = 'left'
        }
        # Total Commander is looked for in the demo only, never on this computer
        'tc.folder'      = (Join-Path $root '.totalcmd')
    }
    $safe = -join ($env:COMPUTERNAME.ToCharArray() | Where-Object { [char]::IsLetterOrDigit($_) -or $_ -eq '-' -or $_ -eq '_' })
    [System.IO.File]::WriteAllText((Join-Path $settings "pc-$safe.json"), (ConvertTo-Json $pc -Depth 8), (New-Object System.Text.UTF8Encoding($false)))
}

function Remove-CommanderDemo([string]$root) {
    if (-not (Test-FileDoPath (Join-Path $root '.filedo-store-demo'))) { return }
    # The demo's state folder is set for Commander only: filedo refuses to delete a tree that holds its own state.
    if ($env:FILEDO_STATE_DIR -eq (Join-Path $root '.state')) {
        [Environment]::SetEnvironmentVariable('FILEDO_STATE_DIR', $savedEnv['FILEDO_STATE_DIR'])
    }
    Remove-FileDoItem -Path $root -Permanent
}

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

function Get-HeroCaption([string]$lang) {
    # Compose the Slot 1 strip strictly from msix\listing\<lang>.txt (PRODUCT-IDENTITY rule 7):
    # take the first four uppercase pillar headings from @@Description.
    $deck = Join-Path $msix ("listing\{0}.txt" -f $lang)
    if (-not (Test-FileDoPath $deck)) { throw "make-screenshots: listing source $deck not found (required for hero caption strip; pass -NoHeroCaption to omit)." }
    $lines = [System.IO.File]::ReadAllLines($deck, [System.Text.Encoding]::UTF8)
    $inDesc = $false
    $headings = New-Object System.Collections.ArrayList
    foreach ($rawLine in $lines) {
        $line = $rawLine.Trim()
        if ($line -match '^@@(\w+)$') {
            if ($inDesc) { break }
            $inDesc = ($Matches[1] -eq 'Description')
            continue
        }
        if (-not $inDesc) { continue }
        if ($line -match '^[\p{Lu}][\p{Lu}, ]+$') {
            [void]$headings.Add($line)
            if ($headings.Count -ge 4) { break }
        }
    }
    if ($headings.Count -eq 0) { throw "make-screenshots: no @@Description pillar headings found in $deck." }
    $sep = '  ' + [char]0x00B7 + '  '
    return ($headings -join $sep)
}

function Save-HeroPng($bmp, [string]$path, [string]$lang) {
    # Exact 16:9 canvas: brand top strip (92 px, #0A100C from identity-manifest master.background)
    # + 4 px accent bar (#3FB950 from ThemePalette) + real-build Commander screenshot below.
    $stripH = 92
    $barH = 4
    $headerH = $stripH + $barH
    $canvas = New-Object System.Drawing.Bitmap($HeroWidth, $HeroHeight)
    $g = [System.Drawing.Graphics]::FromImage($canvas)
    try {
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
        $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
        $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
        $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::ClearTypeGridFit

        $bgBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(10, 16, 12))
        $accentBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(63, 185, 80))
        $fgBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(241, 245, 238))
        try {
            $g.FillRectangle($bgBrush, 0, 0, $HeroWidth, $stripH)
            $g.FillRectangle($accentBrush, 0, $stripH, $HeroWidth, $barH)

            $logoPath = Join-Path $repo 'assets\identity\renditions\msix\Square150x150Logo.png'
            $textLeft = 24
            if (Test-FileDoPath $logoPath) {
                $logo = [System.Drawing.Image]::FromFile($logoPath)
                try { $g.DrawImage($logo, 22, 16, 60, 60) } finally { $logo.Dispose() }
                $textLeft = 100
            }

            $caption = Get-HeroCaption $lang
            $maxTextW = $HeroWidth - $textLeft - 24
            $sf = New-Object System.Drawing.StringFormat
            $sf.LineAlignment = [System.Drawing.StringAlignment]::Center
            $sf.Alignment = [System.Drawing.StringAlignment]::Near
            $sf.FormatFlags = [System.Drawing.StringFormatFlags]::NoWrap
            $font = $null
            for ($pt = 26; $pt -ge 13; $pt--) {
                $candidate = New-Object System.Drawing.Font('Segoe UI', [float]$pt, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Point)
                $sz = $g.MeasureString($caption, $candidate, 4000, $sf)
                if ($sz.Width -le $maxTextW) { $font = $candidate; break }
                $candidate.Dispose()
            }
            if (-not $font) {
                $sf.FormatFlags = 0
                $font = New-Object System.Drawing.Font('Segoe UI', 14.0, [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Point)
            }
            try {
                $rect = New-Object System.Drawing.RectangleF($textLeft, 0, $maxTextW, $stripH)
                $g.DrawString($caption, $font, $fgBrush, $rect, $sf)
            } finally {
                $font.Dispose()
                $sf.Dispose()
            }
            $g.DrawImage($bmp, 0, $headerH, $HeroWidth, ($HeroHeight - $headerH))
        } finally {
            $bgBrush.Dispose()
            $accentBrush.Dispose()
            $fgBrush.Dispose()
        }
        $canvas.Save($path, [System.Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $g.Dispose()
        $canvas.Dispose()
    }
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
$commanderDemo = Join-Path $env:SystemDrive '\FileDO-store-demo'
$commanderEnv = 'FILEDO_COMMANDER_SETTINGS', 'FILEDO_STATE_DIR', 'FILEDO_CLI'
$savedEnv = @{}
foreach ($n in $commanderEnv) { $savedEnv[$n] = [Environment]::GetEnvironmentVariable($n) }

New-FileDoDirectory -Path $OutDir
$snapshot = Get-Snapshot
$work = Split-Path $Exe -Parent
$made = New-Object System.Collections.ArrayList
try {
    if ($Pages -contains 'secure') {
        New-FileDoDirectory -Path $demoDir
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

    $explicitTheme = $PSBoundParameters.ContainsKey('Theme')
    foreach ($lang in $Languages) {
        foreach ($pg in $Pages) {
            $isHeroCommander = ($pg -eq 'commander' -and -not $NoHeroCaption)
            $effectiveTheme = if ($pg -eq 'commander' -and -not $explicitTheme) { $CommanderTheme } else { $Theme }
            $targetCW = if ($isHeroCommander) { $HeroWidth } else { $ClientWidth }
            $targetCH = if ($isHeroCommander) { $HeroHeight - 96 } else { $ClientHeight }
            # settings first: the window reads them once, in its constructor
            Set-GuiSetting 'GuiLang' $lang
            Set-GuiSetting 'ShellTheme' $effectiveTheme
            Set-GuiSetting 'ShellRailCollapsed' ((@($RailGroups | Where-Object { $_ -ne $PageGroup[$pg] })) -join ';')
            Set-GuiSetting 'ShellPlacementV' 3 'DWord'
            if ($launchDpi) { Set-GuiSetting ShellDpi $launchDpi DWord }   # saved on that display: the rectangle is in its pixels
            else { Clear-GuiSetting ShellDpi }                               # no saved DPI: the rectangle is taken as it stands
            Set-GuiSetting 'ShellX' ($launchArea.Left + 40) 'DWord'
            Set-GuiSetting 'ShellY' ($launchArea.Top + 40) 'DWord'
            Set-GuiSetting 'ShellW' $targetCW 'DWord'
            Set-GuiSetting 'ShellH' $targetCH 'DWord'
            Set-GuiSetting 'ShellMax' 0 'DWord'

            $launchArgs = @()
            if ($pg -eq 'secure') { $launchArgs = @("`"$demoFile`"") }
            if ($pg -eq 'commander') {
                # rebuilt for each language: a start saves the panels and the history
                New-CommanderDemo $commanderDemo $lang
                $env:FILEDO_COMMANDER_SETTINGS = Join-Path $commanderDemo '.settings'
                $env:FILEDO_STATE_DIR = Join-Path $commanderDemo '.state'
                $env:FILEDO_CLI = Join-Path (Split-Path $Exe -Parent) 'filedo.exe'
                $proc = Start-Process $CommanderExe -PassThru -WorkingDirectory $commanderDemo
            }
            else { $proc = if ($launchArgs.Count) { Start-Process $Exe -ArgumentList $launchArgs -PassThru -WorkingDirectory $env:TEMP } else { Start-Process $Exe -PassThru -WorkingDirectory $env:TEMP } }
            try {
                $win = if ($pg -eq 'commander') { Find-CommanderWindow $proc.Id } else { Find-ShellWindow $proc.Id }
                if (-not $win) { throw "the shell window did not appear for $lang/$pg" }
                $h = [IntPtr]$win.Current.NativeWindowHandle
                Start-Sleep -Milliseconds 800
                if ($Monitor -and -not $LaunchOnMonitor) {
                    [void][FdWin]::SetWindowPos($h, [IntPtr]::Zero, $screen.Left + 40, $screen.Top + 40, 0, 0, 0x0001 -bor 0x0004)  # NOSIZE, NOZORDER
                    Start-Sleep -Milliseconds 1500   # the window re-scales to the new display's DPI
                }

                # size: client = design size * DPI/96, then move to the top-left of the work area
                $scale = [FdWin]::GetDpiForWindow($h) / 96.0
                $cw = [int][Math]::Round($targetCW * $scale); $ch = [int][Math]::Round($targetCH * $scale)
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
                } elseif ($pg -eq 'commander') {
                    Start-Sleep -Milliseconds 3000   # the icons and the program finder come after the first frame
                } else {
                    Start-Sleep -Milliseconds 800
                }
                if ($pg -ne 'commander') { Hide-VolumeLabel (Find-ShellWindow $proc.Id) }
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
                if ($isHeroCommander) { Save-HeroPng $bmp $out $lang } else { Save-Png $bmp $out }
                $bmp.Dispose()
                $img = [System.Drawing.Image]::FromFile($out)
                Write-Host ("  {0,-24} {1}x{2}  (window {3}x{4} @ {5:P0})" -f (Split-Path $out -Leaf), $img.Width, $img.Height, $w, $hh, $scale) -ForegroundColor Green
                $img.Dispose()
                [void]$made.Add($out)
            } finally {
                # killed, not closed: a graceful close writes the window placement
                if ($proc -and -not $proc.HasExited) { Stop-FileDoProcess -ProcessId $proc.Id -Name "$($proc.ProcessName).exe" }
                if ($proc) { [void](Wait-FileDoPid -ProcessId $proc.Id) }
            }
        }
    }
} finally {
    Restore-Snapshot $snapshot
    foreach ($n in $commanderEnv) { [Environment]::SetEnvironmentVariable($n, $savedEnv[$n]) }
    Remove-CommanderDemo $commanderDemo
    $absent = @(Get-FileDoMissingPath -Path @($demoFile, $demoDir))
    if ($absent -notcontains $demoFile) { Remove-FileDoItem -Path $demoFile -Permanent }
    if ($absent -notcontains $demoDir) {
        # The folder goes only on a complete answer that says it is empty.
        $left = $null
        try {
            $left = @(Get-FileDoListing -Path $demoDir -Type file -Force -ErrorAction Stop) + @(Get-FileDoListing -Path $demoDir -Type dir -Force -ErrorAction Stop)
        } catch {
            Write-Warning "make-screenshots: cannot list $demoDir, keeping it: $($_.Exception.Message)"
        }
        if ($null -ne $left -and $left.Count -eq 0) { Remove-FileDoItem -Path $demoDir -Permanent }
    }
}
Write-Host "$($made.Count) screenshot(s) written to $OutDir" -ForegroundColor Cyan
