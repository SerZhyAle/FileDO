#Requires -Version 7.0
<#
.SYNOPSIS
  Helpers of the FileDO Commander STAGING suite (tests/prove-commander-stage.ps1): Win32 input and window
  queries, UI Automation reads of the live window, text lints, FileDO preference and culture switches.

.DESCRIPTION
  Dot-sourced by prove-commander-stage.ps1; never run alone. Everything here drives a real window, so it runs
  only on the stage machine (canon TESTING_AND_QA section 4), never on the owner's desktop. The pure helpers
  (chord parsing, text lints, natural order) are exercised by `prove-commander-stage.ps1 -SelfTest` without a window.
#>

Set-StrictMode -Version Latest

if (-not ('FdStage' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;

public static class FdStage {
    [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] static extern bool SetForegroundWindow(IntPtr h);
    [DllImport("user32.dll")] static extern bool BringWindowToTop(IntPtr h);
    [DllImport("user32.dll")] static extern bool ShowWindow(IntPtr h, int c);
    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr h);
    [DllImport("user32.dll")] static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr extra);
    [DllImport("user32.dll")] static extern uint MapVirtualKey(uint code, uint type);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
    [DllImport("user32.dll")] static extern bool AttachThreadInput(uint a, uint b, bool attach);
    [DllImport("kernel32.dll")] static extern uint GetCurrentThreadId();
    [DllImport("dwmapi.dll")] static extern int DwmGetWindowAttribute(IntPtr h, int a, out int v, int s);
    [DllImport("user32.dll")] static extern uint GetGuiResources(IntPtr p, uint f);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessageTimeout(IntPtr h, uint m, IntPtr w, IntPtr l, uint f, uint t, out IntPtr r);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessageTimeout(IntPtr h, uint m, IntPtr w, string l, uint f, uint t, out IntPtr r);
    [DllImport("user32.dll")] static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
    delegate bool EnumProc(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] static extern bool EnumWindows(EnumProc cb, IntPtr l);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] static extern bool IsWindow(IntPtr h);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassName(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr h, out RECT r);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr LoadKeyboardLayout(string id, uint flags);
    [DllImport("user32.dll")] static extern IntPtr GetKeyboardLayout(uint thread);
    [DllImport("shlwapi.dll", CharSet = CharSet.Unicode)] static extern int StrCmpLogicalW(string a, string b);
    [DllImport("user32.dll")] static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] static extern void mouse_event(uint f, int dx, int dy, uint data, UIntPtr extra);
    [DllImport("user32.dll")] static extern uint GetDpiForWindow(IntPtr h);
    [DllImport("user32.dll")] static extern bool SetProcessDpiAwarenessContext(IntPtr v);
    [DllImport("user32.dll")] static extern short GetAsyncKeyState(int vk);
    [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }

    // Physical pixels for every coordinate this process reads or sets (cursor, window rectangles, screen copies),
    // so a 150 % stage measures what the person sees.
    public static bool Aware() { try { return SetProcessDpiAwarenessContext(new IntPtr(-4)); } catch { return false; } }
    public static uint Dpi(IntPtr h) { try { return GetDpiForWindow(h); } catch { return 0; } }
    public static void Click(int x, int y, bool right, int holdMs) {
        SetCursorPos(x, y); System.Threading.Thread.Sleep(80);
        mouse_event(right ? 0x0008u : 0x0002u, 0, 0, 0, UIntPtr.Zero);
        System.Threading.Thread.Sleep(Math.Max(30, holdMs));
        mouse_event(right ? 0x0010u : 0x0004u, 0, 0, 0, UIntPtr.Zero);
    }
    public static void MoveTo(int x, int y) { SetCursorPos(x, y); }
    public static bool KeyIsDown(int vk) { return (GetAsyncKeyState(vk) & 0x8000) != 0; }
    // Every visible top-level window of the desktop (menus of the shell are #32768 windows of other processes).
    public static List<IntPtr> TopWindows() {
        var list = new List<IntPtr>();
        EnumWindows((h, l) => { if (IsWindowVisible(h)) list.Add(h); return true; }, IntPtr.Zero);
        return list;
    }
    public static int ProcessOf(IntPtr h) { uint p; GetWindowThreadProcessId(h, out p); return (int)p; }
    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW")] static extern IntPtr GetWindowLongPtr(IntPtr h, int i);
    // A window with a title bar (WS_CAPTION): the ones whose title bar has to follow the dark look.
    public static bool Captioned(IntPtr h) { long s = GetWindowLongPtr(h, -16).ToInt64(); return (s & 0x00C00000L) == 0x00C00000L; }

    public static List<IntPtr> WindowsOf(int pid) {
        var list = new List<IntPtr>();
        EnumWindows((h, l) => { uint p; GetWindowThreadProcessId(h, out p); if (p == (uint)pid && IsWindowVisible(h)) list.Add(h); return true; }, IntPtr.Zero);
        return list;
    }
    public static bool Alive(IntPtr h) { return IsWindow(h) && IsWindowVisible(h); }
    public static string Title(IntPtr h) { var s = new StringBuilder(512); GetWindowText(h, s, 512); return s.ToString(); }
    public static string ClassOf(IntPtr h) { var s = new StringBuilder(256); GetClassName(h, s, 256); return s.ToString(); }
    public static int[] RectOf(IntPtr h) { RECT r; GetWindowRect(h, out r); return new[] { r.Left, r.Top, r.Right - r.Left, r.Bottom - r.Top }; }
    public static IntPtr Foreground() { return GetForegroundWindow(); }

    // A test process started by the task scheduler is not the foreground process: an Alt tap and an attached
    // input queue let it hand the foreground to the window under test.
    public static bool Focus(IntPtr h) {
        if (GetForegroundWindow() == h) return true;
        IntPtr fg = GetForegroundWindow();
        uint dummy;
        uint fgThread = GetWindowThreadProcessId(fg, out dummy);
        uint me = GetCurrentThreadId();
        keybd_event(0x12, 0, 0, UIntPtr.Zero);
        keybd_event(0x12, 0, 2, UIntPtr.Zero);
        if (fgThread != 0 && fgThread != me) AttachThreadInput(me, fgThread, true);
        if (IsIconic(h)) ShowWindow(h, 9);
        BringWindowToTop(h);
        SetForegroundWindow(h);
        if (fgThread != 0 && fgThread != me) AttachThreadInput(me, fgThread, false);
        if (GetForegroundWindow() == h) return true;
        // the foreground lock (a notification left on an idle stage holds it): a real click on the window's own
        // caption is user input, which Windows never refuses
        RECT r;
        if (GetWindowRect(h, out r) && r.Right - r.Left > 200) {
            Click(r.Left + Math.Max(120, (r.Right - r.Left) / 3), r.Top + 12, false, 40);
            System.Threading.Thread.Sleep(250);
        }
        return GetForegroundWindow() == h;
    }

    static bool Extended(byte vk) {
        return (vk >= 0x21 && vk <= 0x28) || vk == 0x2D || vk == 0x2E || vk == 0x6F || vk == 0x5B || vk == 0x5C || vk == 0x5D || vk == 0x90;
    }
    public static void Key(byte vk, bool up) {
        uint flags = (up ? 2u : 0u) | (Extended(vk) ? 1u : 0u);
        keybd_event(vk, (byte)MapVirtualKey(vk, 0), flags, UIntPtr.Zero);
    }
    public static void Chord(byte[] mods, byte vk) {
        foreach (var m in mods) { Key(m, false); System.Threading.Thread.Sleep(15); }
        Key(vk, false); System.Threading.Thread.Sleep(30); Key(vk, true);
        for (int i = mods.Length - 1; i >= 0; i--) { System.Threading.Thread.Sleep(15); Key(mods[i], true); }
    }

    // The UI thread's answer time to a no-op message; -1 when it did not answer within the limit.
    public static long Ping(IntPtr h, uint timeoutMs) {
        var sw = Stopwatch.StartNew();
        IntPtr r;
        var ok = SendMessageTimeout(h, 0, IntPtr.Zero, IntPtr.Zero, 2, timeoutMs, out r);
        sw.Stop();
        return ok == IntPtr.Zero ? -1 : sw.ElapsedMilliseconds;
    }
    // DWMWA_USE_IMMERSIVE_DARK_MODE (20): 1 dark title bar, 0 light, -1 not readable.
    public static int DarkTitle(IntPtr h) { int v; return DwmGetWindowAttribute(h, 20, out v, 4) == 0 ? v : -1; }
    public static uint GdiObjects(IntPtr process) { return GetGuiResources(process, 0); }
    public static uint UserObjects(IntPtr process) { return GetGuiResources(process, 1); }
    public static void Close(IntPtr h) { PostMessage(h, 0x0010, IntPtr.Zero, IntPtr.Zero); }
    public static void BroadcastTheme() {
        IntPtr r;
        SendMessageTimeout(new IntPtr(0xFFFF), 0x001A, IntPtr.Zero, "ImmersiveColorSet", 2, 3000, out r);
    }
    // Activates a keyboard layout ("00000419" Russian, "00000409" US) for the window's thread.
    public static bool Layout(IntPtr h, string klid) {
        IntPtr hkl = LoadKeyboardLayout(klid, 1);
        if (hkl == IntPtr.Zero) return false;
        PostMessage(h, 0x0050, IntPtr.Zero, hkl);
        return true;
    }
    public static int Logical(string a, string b) { return StrCmpLogicalW(a, b); }

}
'@
}

Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes -ErrorAction SilentlyContinue
Add-Type -AssemblyName System.Drawing -ErrorAction SilentlyContinue

# ---- small helpers ---------------------------------------------------------------------------------

# A nested property of a parsed JSON answer ('undo.runId'); $null when any step is missing (StrictMode-safe).
function Get-StageProp($Object, [string]$Path) {
    $cur = $Object
    foreach ($part in ($Path -split '\.')) {
        if ($null -eq $cur) { return $null }
        if ($cur -is [System.Collections.IDictionary]) { $cur = if ($cur.Contains($part)) { $cur[$part] } else { $null }; continue }
        $p = $cur.PSObject.Properties[$part]
        $cur = if ($p) { $p.Value } else { $null }
    }
    return $cur
}

# Runs filedo.exe with an exact argument list (no shell quoting), captures both streams, stops it at the time
# limit. Returns Exit (-1 when killed), Ms, TimedOut, Json (the parsed answer or $null), Out, Err, RunId.
function Invoke-StageFileDo {
    param(
        [Parameter(Mandatory)][string]$Exe,
        [Parameter(Mandatory)][string[]]$Arguments,
        [int]$TimeoutMs = 180000,
        [string]$LogPath = '',
        [string]$Label = ''
    )
    $psi = [Diagnostics.ProcessStartInfo]::new($Exe)
    foreach ($a in $Arguments) { $psi.ArgumentList.Add($a) }
    $psi.UseShellExecute = $false; $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = [Text.UTF8Encoding]::new($false); $psi.StandardErrorEncoding = [Text.UTF8Encoding]::new($false)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $p = [Diagnostics.Process]::Start($psi)
    $outTask = $p.StandardOutput.ReadToEndAsync(); $errTask = $p.StandardError.ReadToEndAsync()
    $timedOut = -not $p.WaitForExit($TimeoutMs)
    if ($timedOut) { try { $p.Kill($true) } catch {}; [void]$p.WaitForExit(10000) }
    $sw.Stop()
    [void]$outTask.Wait(5000); [void]$errTask.Wait(5000)
    $out = if ($outTask.IsCompleted) { $outTask.Result } else { '' }
    $err = if ($errTask.IsCompleted) { $errTask.Result } else { '' }
    $exit = if ($timedOut) { -1 } else { $p.ExitCode }
    $p.Dispose()
    $json = $null
    $text = $out.Trim()
    if ($text.StartsWith('{')) { try { $json = $text | ConvertFrom-Json -Depth 30 } catch { $json = $null } }
    if (-not $json) {
        $last = @($out -split "`r?`n" | Where-Object { $_.TrimStart().StartsWith('{') }) | Select-Object -Last 1
        if ($last) { try { $json = $last | ConvertFrom-Json -Depth 30 } catch { $json = $null } }
    }
    $runId = $null
    foreach ($k in 'undo.runId', 'data.runId', 'numbers.runId') { $v = Get-StageProp $json $k; if ($null -ne $v -and "$v" -ne '' -and "$v" -ne '0') { $runId = "$v"; break } }
    if ($LogPath) {
        $line = '{0} [{1}] exit={2} ms={3}{4} :: {5}' -f (Get-Date -Format 'HH:mm:ss'), $Label, $exit, $sw.ElapsedMilliseconds, $(if ($timedOut) { ' TIMEOUT' } else { '' }), (($Arguments | ForEach-Object { if ($_ -match '\s') { '"' + $_ + '"' } else { $_ } }) -join ' ')
        if ($exit -ne 0 -and $err) { $line += "`n    stderr: " + ($err.Trim() -split "`r?`n" | Select-Object -First 3) -join ' | ' }
        if ($exit -ne 0 -and $json) { $line += "`n    answer: " + (Get-StageProp $json 'message') + ' ' + (Get-StageProp $json 'reason') }
        Add-Content -LiteralPath $LogPath -Value $line -Encoding UTF8
    }
    return [pscustomobject]@{ Exit = $exit; Ms = $sw.ElapsedMilliseconds; TimedOut = $timedOut; Json = $json; Out = $out; Err = $err; RunId = $runId }
}

# ---- Commander's own tables, read from the pushed sources ---------------------------------------------

# The key tables of KeySchemes.vb: name -> list of { Chord, Id }.
function Read-StageKeyTables([string]$KeySchemesPath) {
    $text = [IO.File]::ReadAllText($KeySchemesPath)
    $tables = @{}
    foreach ($tbl in @('Fixed', 'SharedKeys', 'TotalCommanderKeys', 'NortonDosKeys')) {
        $pairs = [System.Collections.Generic.List[object]]::new()
        if ($text -match "(?s)ReadOnly $tbl As String\(\) = \{(.*?)\}") {
            foreach ($m in [regex]::Matches($Matches[1], '"([^"=]+)=([a-zA-Z0-9_.-]+)"')) { $pairs.Add([pscustomobject]@{ Chord = $m.Groups[1].Value; Id = $m.Groups[2].Value; Table = $tbl }) }
        }
        $tables[$tbl] = $pairs
    }
    return $tables
}

# The ids of ActionRegistry.Table in CommanderActions.vb, in order, with their milestone.
function Read-StageActionIds([string]$ActionsPath) {
    $text = [IO.File]::ReadAllText($ActionsPath)
    $ids = [ordered]@{}
    if ($text -match '(?s)ReadOnly Table As String\(\) = \{(.*?)\n\s*\}') {
        foreach ($m in [regex]::Matches($Matches[1], '"([a-zA-Z0-9_.-]+)\|(\d+)\|')) { $ids[$m.Groups[1].Value] = [int]$m.Groups[2].Value }
    }
    return $ids
}

# Caption -> action id per language, from ActionTexts.vb (act.<id> rows and the Reuse map) and CommanderText.vb
# (the panel texts the Reuse map points at). A main-menu item shows exactly its action's name.
function Read-StageActionNames([string]$ActionTextsPath, [string]$CommanderTextPath) {
    $langs = @('en', 'ru', 'uk', 'de', 'fr')
    $byLang = @{}; foreach ($l in $langs) { $byLang[$l] = @{} }
    $panel = @{}
    $ct = [IO.File]::ReadAllText($CommanderTextPath)
    if ($ct -match '(?s)Public ReadOnly Keys As String\(\) = \{(.*?)\}') {
        $keys = @([regex]::Matches($Matches[1], '"([^"]+)"') | ForEach-Object { $_.Groups[1].Value })
        foreach ($l in $langs) {
            if ($ct -match ('(?s)\{"' + $l + '", \{(.*?)\}\}')) {
                $vals = @([regex]::Matches($Matches[1], '"((?:[^"]|"")*)"') | ForEach-Object { $_.Groups[1].Value -replace '""', '"' })
                for ($i = 0; $i -lt [Math]::Min($keys.Count, $vals.Count); $i++) { $panel["$l|$($keys[$i])"] = $vals[$i] }
            }
        }
    }
    $at = [IO.File]::ReadAllText($ActionTextsPath)
    foreach ($m in [regex]::Matches($at, '\{"act\.([a-zA-Z0-9_.-]+)",\s*\{"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)"\}\}')) {
        for ($i = 0; $i -lt 5; $i++) { $byLang[$langs[$i]][($m.Groups[$i + 2].Value -replace '""', '"')] = $m.Groups[1].Value }
    }
    if ($at -match '(?s)ReadOnly Reuse As New Dictionary\(Of String, String\)\(StringComparer\.Ordinal\) From \{(.*?)\n\s*\}') {
        foreach ($m in [regex]::Matches($Matches[1], '\{"([a-zA-Z0-9_.-]+)",\s*"([a-zA-Z0-9_.-]+)"\}')) {
            foreach ($l in $langs) { $cap = $panel["$l|$($m.Groups[2].Value)"]; if ($cap) { $byLang[$l][$cap] = $m.Groups[1].Value } }
        }
    }
    return $byLang
}

# ---- UI Automation actions ---------------------------------------------------------------------------

function Invoke-StageElement($Element) {
    try { $Element.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke(); return $true } catch { return $false }
}
function Set-StageElementValue($Element, [string]$Value) {
    try { $Element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern).SetValue($Value); return $true } catch { return $false }
}
function Expand-StageElement($Element) {
    try { $Element.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern).Expand(); return $true } catch { return $false }
}
function Close-StageElement($Element) {
    try { $Element.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern).Collapse(); return $true } catch { return $false }
}
function Get-StageChildren($Element, [string]$ControlType = '') {
    $out = [System.Collections.Generic.List[object]]::new()
    try {
        $w = [System.Windows.Automation.TreeWalker]::ControlViewWalker
        $c = $w.GetFirstChild($Element)
        while ($c) {
            if (-not $ControlType -or $c.Current.ControlType.ProgrammaticName -eq "ControlType.$ControlType") { $out.Add($c) }
            $c = $w.GetNextSibling($c)
        }
    } catch {}
    return $out
}
# Elements of one control type anywhere under the element (FindAll; cheaper than a full walk).
function Find-StageAll($Element, [string]$ControlType) {
    try {
        $ct = [System.Windows.Automation.ControlType]::$ControlType
        $cond = New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::ControlTypeProperty, $ct)
        return @($Element.FindAll([System.Windows.Automation.TreeScope]::Descendants, $cond))
    } catch { return @() }
}

# The vertical scrollbar of a panel list. It is the list's neighbour, not its child (the panel grid has no
# automation element of its own), so it is picked by position: at the list's right edge, level with it.
function Select-StagePanelScrollBar($Bars, $ListRect) {
    $right = $ListRect.X + $ListRect.Width
    return @($Bars | Where-Object {
        $r = $_.Current.BoundingRectangle
        $mid = $r.Y + $r.Height / 2
        $r.Height -gt $r.Width -and [Math]::Abs($r.X - $right) -le 4 -and $mid -ge $ListRect.Y -and $mid -le ($ListRect.Y + $ListRect.Height)
    } | Select-Object -First 1)
}

# Mean relative luminance (0..1) of a screen rectangle; -1 when it could not be read.
function Get-StageLuma([int]$X, [int]$Y, [int]$W, [int]$H) {
    if ($W -le 0 -or $H -le 0) { return -1 }
    try {
        $bmp = New-Object System.Drawing.Bitmap $W, $H
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.CopyFromScreen($X, $Y, 0, 0, (New-Object System.Drawing.Size $W, $H))
        $g.Dispose()
        $step = [Math]::Max(1, [int]([Math]::Min($W, $H) / 30))
        $sum = 0.0; $n = 0
        for ($yy = 0; $yy -lt $H; $yy += $step) {
            for ($xx = 0; $xx -lt $W; $xx += $step) {
                $c = $bmp.GetPixel($xx, $yy)
                $sum += (0.2126 * $c.R + 0.7152 * $c.G + 0.0722 * $c.B) / 255.0; $n++
            }
        }
        $bmp.Dispose()
        if ($n -eq 0) { return -1 }
        return [Math]::Round($sum / $n, 3)
    } catch { return -1 }
}

function Save-StageScreen([string]$Path) {
    try {
        Add-Type -AssemblyName System.Windows.Forms -ErrorAction SilentlyContinue
        $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
        $bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
        $bmp.Save($Path, [System.Drawing.Imaging.ImageFormat]::Png)
        $g.Dispose(); $bmp.Dispose()
        return $true
    } catch { return $false }
}

# ---- keys ------------------------------------------------------------------------------------------

$script:StageVk = @{
    'Ctrl' = 0x11; 'Shift' = 0x10; 'Alt' = 0x12; 'Win' = 0x5B
    'Backspace' = 0x08; 'Tab' = 0x09; 'Enter' = 0x0D; 'Esc' = 0x1B; 'Escape' = 0x1B; 'Space' = 0x20
    'PageUp' = 0x21; 'PageDown' = 0x22; 'End' = 0x23; 'Home' = 0x24; 'Left' = 0x25; 'Up' = 0x26; 'Right' = 0x27; 'Down' = 0x28
    'Insert' = 0x2D; 'Delete' = 0x2E; 'Apps' = 0x5D
    'NumpadMultiply' = 0x6A; 'NumpadAdd' = 0x6B; 'NumpadSubtract' = 0x6D; 'NumpadDivide' = 0x6F
    'BracketLeft' = 0xDB; 'Backslash' = 0xDC; 'BracketRight' = 0xDD
}

# "Ctrl+Shift+F10" -> @{ Mods = byte[]; Key = byte }; $null for a chord this driver cannot type.
function ConvertTo-StageChord([string]$Chord) {
    $parts = @($Chord -split '\+' | Where-Object { $_ })
    if ($parts.Count -eq 0) { return $null }
    $mods = [System.Collections.Generic.List[byte]]::new()
    foreach ($m in $parts[0..($parts.Count - 2)]) {
        if ($parts.Count -eq 1) { break }
        if (-not $script:StageVk.ContainsKey($m)) { return $null }
        $mods.Add([byte]$script:StageVk[$m])
    }
    $k = $parts[-1]
    $vk = $null
    if ($script:StageVk.ContainsKey($k)) { $vk = $script:StageVk[$k] }
    elseif ($k -match '^F([1-9]|1[0-2])$') { $vk = 0x6F + [int]$Matches[1] }
    elseif ($k -match '^[A-Z]$') { $vk = [int][char]$k }
    elseif ($k -match '^[0-9]$') { $vk = 0x30 + [int]$k }
    elseif ($k -match '^D([0-9])$') { $vk = 0x30 + [int]$Matches[1] }
    if ($null -eq $vk) { return $null }
    return [pscustomobject]@{ Mods = [byte[]]$mods.ToArray(); Key = [byte]$vk; Text = $Chord }
}

# Types a chord into the window after giving it the foreground; $false when the foreground could not be had.
function Send-StageChord([IntPtr]$Hwnd, [string]$Chord, [int]$SettleMs = 350) {
    $c = ConvertTo-StageChord $Chord
    if (-not $c) { throw "chord not typeable: $Chord" }
    if ($Hwnd -ne [IntPtr]::Zero -and -not [FdStage]::Focus($Hwnd)) {
        Start-Sleep -Milliseconds 200
        if (-not [FdStage]::Focus($Hwnd)) { return $false }
    }
    [FdStage]::Chord($c.Mods, $c.Key)
    if ($SettleMs -gt 0) { Start-Sleep -Milliseconds $SettleMs }
    return $true
}

# ---- FileDO preferences and Windows culture ---------------------------------------------------------

$script:StagePrefsSaved = $null
function Set-StageFileDoPrefs([string]$Lang, [string]$Theme) {
    $key = 'HKCU:\Software\FileDO'
    if (-not (Test-Path $key)) { New-Item -Path $key -Force | Out-Null }
    if ($null -eq $script:StagePrefsSaved) {
        $cur = Get-ItemProperty -Path $key -ErrorAction SilentlyContinue
        $script:StagePrefsSaved = @{
            GuiLang    = if ($cur -and $cur.PSObject.Properties['GuiLang']) { [string]$cur.GuiLang } else { $null }
            ShellTheme = if ($cur -and $cur.PSObject.Properties['ShellTheme']) { [string]$cur.ShellTheme } else { $null }
            ShellFinishNotification = if ($cur -and $cur.PSObject.Properties['ShellFinishNotification']) { [int]$cur.ShellFinishNotification } else { $null }
        }
    }
    if ($Lang) { Set-ItemProperty -Path $key -Name GuiLang -Value $Lang }
    if ($Theme) { Set-ItemProperty -Path $key -Name ShellTheme -Value $Theme }
    # the end notice of a background job (a Windows notification) stays on an idle stage and keeps the suite's
    # windows from the foreground: off for the run (FileDO's own preference, restored afterwards)
    New-ItemProperty -Path $key -Name ShellFinishNotification -PropertyType DWord -Value 0 -Force | Out-Null
}
function Restore-StageFileDoPrefs {
    if ($null -eq $script:StagePrefsSaved) { return }
    $key = 'HKCU:\Software\FileDO'
    foreach ($n in 'GuiLang', 'ShellTheme', 'ShellFinishNotification') {
        if ($null -eq $script:StagePrefsSaved[$n]) { Remove-ItemProperty -Path $key -Name $n -ErrorAction SilentlyContinue }
        elseif ($script:StagePrefsSaved[$n] -is [int]) { New-ItemProperty -Path $key -Name $n -PropertyType DWord -Value $script:StagePrefsSaved[$n] -Force | Out-Null }
        else { Set-ItemProperty -Path $key -Name $n -Value $script:StagePrefsSaved[$n] }
    }
    $script:StagePrefsSaved = $null
}

$script:StageCultureSaved = $null
# The user's regional format: a new process reads it for numbers and dates (STG-04 / PNL-17 class).
function Set-StageCulture([string]$Name) {
    if ($null -eq $script:StageCultureSaved) { $script:StageCultureSaved = (Get-Culture).Name }
    Set-Culture -CultureInfo $Name
}
function Restore-StageCulture {
    if ($script:StageCultureSaved) { Set-Culture -CultureInfo $script:StageCultureSaved }
    $script:StageCultureSaved = $null
}

# Windows' own light/dark choice for apps (UI-10: follow-windows has to follow it live).
function Set-StageAppsTheme([bool]$Light) {
    $key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize'
    if (-not (Test-Path $key)) { New-Item -Path $key -Force | Out-Null }
    Set-ItemProperty -Path $key -Name AppsUseLightTheme -Value ([int]$Light) -Type DWord
    [FdStage]::BroadcastTheme()
}
function Get-StageAppsTheme {
    $v = Get-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize' -Name AppsUseLightTheme -ErrorAction SilentlyContinue
    if ($v) { return [bool]$v.AppsUseLightTheme }
    return $true
}

# ---- Commander process -----------------------------------------------------------------------------

# A fresh settings folder per start: nothing of an earlier scenario (or of the person) leaks in.
function New-StageSettings([string]$Root, [string]$Scheme = '', [hashtable]$Extra = @{}, [switch]$FirstStart) {
    $dir = Join-Path $Root ('settings-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    if (-not $FirstStart) {
        $o = [ordered]@{ 'firstStart.shown' = $true; schemaVersion = 1; scope = 'shared' }
        if ($Scheme) { $o['look.scheme'] = $Scheme }
        foreach ($k in $Extra.Keys) { $o[$k] = $Extra[$k] }
        [IO.File]::WriteAllText((Join-Path $dir 'commander.json'), ($o | ConvertTo-Json -Depth 6), [Text.UTF8Encoding]::new($false))
    }
    return $dir
}

function Start-StageCommander {
    param(
        [Parameter(Mandatory)][string]$Exe,
        [string]$Settings = '',
        [Parameter(Mandatory)][string]$Runs,
        [string[]]$Folders = @(),
        [string[]]$Arguments = @(),
        [int]$TimeoutMs = 20000,
        [int]$SettleMs = 2500
    )
    # no -Settings: the program finds its settings itself (the --settings switch, the folder beside it)
    if ($Settings) { $env:FILEDO_COMMANDER_SETTINGS = $Settings } else { Remove-Item Env:FILEDO_COMMANDER_SETTINGS -ErrorAction SilentlyContinue }
    $env:FILEDO_COMMANDER_RUNS = $Runs
    $argList = @(@($Arguments) + @($Folders) | Where-Object { $_ } | ForEach-Object { if ($_ -match '[\s"]' -or $_.EndsWith('\')) { '"' + $_.TrimEnd('\') + '"' } else { $_ } })
    # park the pointer off the window: a tooltip under it can be reported as the process's main window
    [FdStage]::MoveTo(0, 0)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $p = if ($argList.Count) { Start-Process -FilePath $Exe -ArgumentList $argList -PassThru } else { Start-Process -FilePath $Exe -PassThru }
    $null = $p.Handle   # without it the exit code cannot be read once the program is gone
    $hwnd = [IntPtr]::Zero
    while ($sw.ElapsedMilliseconds -lt $TimeoutMs) {
        Start-Sleep -Milliseconds 150
        $p.Refresh()
        if ($p.HasExited) { break }
        if ($p.MainWindowHandle -ne [IntPtr]::Zero) { $hwnd = $p.MainWindowHandle; break }
    }
    $startMs = $sw.ElapsedMilliseconds
    if ($hwnd -ne [IntPtr]::Zero -and $SettleMs -gt 0) { Start-Sleep -Milliseconds $SettleMs }
    return [pscustomobject]@{ Process = $p; Hwnd = $hwnd; StartMs = $startMs; Settings = $Settings }
}

function Stop-StageCommander($Session, [int]$GraceMs = 4000) {
    if (-not $Session -or -not $Session.Process) { return }
    $p = $Session.Process
    if ($p.HasExited) { return }
    foreach ($h in [FdStage]::WindowsOf($p.Id)) { if ($h -ne $Session.Hwnd) { [FdStage]::Close($h) } }
    Start-Sleep -Milliseconds 200
    [FdStage]::Close($Session.Hwnd)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while (-not $p.HasExited -and $sw.ElapsedMilliseconds -lt $GraceMs) {
        Start-Sleep -Milliseconds 150
        # a close question (jobs running, unsaved) takes Esc, then the window is closed again
        foreach ($h in [FdStage]::WindowsOf($p.Id)) { if ($h -ne $Session.Hwnd) { [FdStage]::Close($h) } }
    }
    if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
}

# A tooltip under the resting mouse pointer is a top-level window of the process (UI Automation class Popup
# holding a ToolTip); it is neither a dialog nor a queue window. Menus are Popups too and stay counted.
function Test-StageTooltip([IntPtr]$Hwnd) {
    try {
        $el = Get-StageElement $Hwnd
        if ($el.Current.ClassName -ne 'Popup') { return $false }
        $cond = New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::ControlTypeProperty, [System.Windows.Automation.ControlType]::ToolTip)
        return [bool]$el.FindFirst([System.Windows.Automation.TreeScope]::Subtree, $cond)
    } catch { return $false }
}

# Top-level windows of the process other than the ones given (dialogs, popups, menus); tooltips are left out.
function Get-StageNewWindows($Session, [IntPtr[]]$Known) {
    $all = [FdStage]::WindowsOf($Session.Process.Id)
    return @($all | Where-Object { $Known -notcontains $_ -and -not (Test-StageTooltip $_) })
}

function Wait-StageNewWindow($Session, [IntPtr[]]$Known, [int]$TimeoutMs = 3000) {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ($sw.ElapsedMilliseconds -lt $TimeoutMs) {
        $new = @(Get-StageNewWindows $Session $Known)
        if ($new.Count) { Start-Sleep -Milliseconds 300; return @(Get-StageNewWindows $Session $Known) }
        Start-Sleep -Milliseconds 100
    }
    return @()
}

# Closes every window of the process but the main one: Esc to the dialog first (its safe answer), then WM_CLOSE.
function Close-StageExtraWindows($Session) {
    for ($round = 0; $round -lt 4; $round++) {
        $extra = @(Get-StageNewWindows $Session @($Session.Hwnd))
        if ($extra.Count -eq 0) { return $true }
        foreach ($h in $extra) {
            if ($round -lt 2) { [void](Send-StageChord $h 'Esc' 250) } else { [FdStage]::Close($h) }
        }
        Start-Sleep -Milliseconds 300
    }
    return (@(Get-StageNewWindows $Session @($Session.Hwnd)).Count -eq 0)
}

# ---- UI Automation reads -----------------------------------------------------------------------------

function Get-StageElement([IntPtr]$Hwnd) {
    return [System.Windows.Automation.AutomationElement]::FromHandle($Hwnd)
}

# Every element under the window in the control view, flattened, with the properties the lints read.
# -SkipPanelRows leaves the rows of the panel lists out: a folder of 10,000 files alone would use up $MaxCount
# before anything below the panels (the jobs strip) is reached.
function Get-StageElements([IntPtr]$Hwnd, [int]$MaxDepth = 14, [int]$MaxCount = 6000, [switch]$SkipPanelRows) {
    $out = [System.Collections.Generic.List[object]]::new()
    $walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
    $stack = [System.Collections.Generic.Stack[object]]::new()
    try { $stack.Push(@((Get-StageElement $Hwnd), 0, '')) } catch { return $out }
    while ($stack.Count -gt 0 -and $out.Count -lt $MaxCount) {
        $item = $stack.Pop()
        $e = $item[0]; $d = $item[1]
        try {
            $c = $e.Current
            $r = $c.BoundingRectangle
            $obj = [pscustomobject]@{
                Type = $c.ControlType.ProgrammaticName -replace '^ControlType\.', ''
                Class = $c.ClassName; Name = $c.Name; Id = $c.AutomationId; AccessKey = $c.AccessKey
                Help = $c.HelpText; Offscreen = $c.IsOffscreen; Depth = $d; Parent = $item[2]
                X = $r.X; Y = $r.Y; W = $r.Width; H = $r.Height; Element = $e
            }
            $out.Add($obj)
        } catch { continue }
        if ($d -ge $MaxDepth) { continue }
        if ($SkipPanelRows -and $obj.Class -eq 'FileDOCommanderPanelList') { continue }
        $children = [System.Collections.Generic.List[object]]::new()
        try {
            $ch = $walker.GetFirstChild($e)
            while ($ch) { $children.Add($ch); $ch = $walker.GetNextSibling($ch) }
        } catch {}
        for ($i = $children.Count - 1; $i -ge 0; $i--) { $stack.Push(@($children[$i], ($d + 1), $obj.Name)) }
    }
    return $out
}

# The two panel lists, left first: element, grid pattern, row count and the first names in order.
function Get-StagePanels([IntPtr]$Hwnd, [int]$Names = 60) {
    $root = Get-StageElement $Hwnd
    $cond = New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::ClassNameProperty, 'FileDOCommanderPanelList')
    $lists = @($root.FindAll([System.Windows.Automation.TreeScope]::Descendants, $cond))
    $result = foreach ($ls in ($lists | Sort-Object { $_.Current.BoundingRectangle.X })) {
        $grid = $null; $rows = 0; $cols = 0
        try { $grid = $ls.GetCurrentPattern([System.Windows.Automation.GridPattern]::Pattern); $rows = $grid.Current.RowCount; $cols = $grid.Current.ColumnCount } catch {}
        $visible = [System.Collections.Generic.List[string]]::new()
        $rowNames = [System.Collections.Generic.List[string]]::new()
        try {
            $rowCond = New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::ClassNameProperty, 'FileDOCommanderPanelRow')
            foreach ($r in $ls.FindAll([System.Windows.Automation.TreeScope]::Children, $rowCond)) { $rowNames.Add($r.Current.Name) }
        } catch {}
        if ($grid) {
            for ($i = 0; $i -lt [Math]::Min($rows, $Names); $i++) {
                try { $visible.Add($grid.GetItem($i, 0).Current.Name) } catch { $visible.Add('') }
            }
        }
        [pscustomobject]@{ Element = $ls; Grid = $grid; RowCount = $rows; ColumnCount = $cols; Names = $visible.ToArray(); RowNames = $rowNames.ToArray(); X = $ls.Current.BoundingRectangle.X; W = $ls.Current.BoundingRectangle.Width }
    }
    return @($result)
}

# The accessible names of every row of a panel, not only the rows on screen: the grid reaches any row, so the
# answer does not depend on the window height.
function Get-StageAllRowNames($Panel) {
    $walker = [System.Windows.Automation.TreeWalker]::RawViewWalker
    $names = [System.Collections.Generic.List[string]]::new()
    for ($i = 0; $i -lt $Panel.RowCount; $i++) {
        try { $names.Add($walker.GetParent($Panel.Grid.GetItem($i, 0)).Current.Name) } catch { $names.Add('') }
    }
    return $names.ToArray()
}

# The folder a panel shows, read from its path crumbs (the buttons and "\" texts in the panel's column above the list).
function Get-StagePanelFolder($Elements, $Panel) {
    $left = $Panel.X; $right = $Panel.X + $Panel.W
    $top = ($Panel.Element.Current.BoundingRectangle.Y)
    $row = @($Elements | Where-Object { $_.Depth -eq 1 -and $_.X -ge ($left - 2) -and $_.X -lt $right -and $_.Y -lt $top -and $_.Y -ge ($top - 40) -and ($_.Type -eq 'Button' -or ($_.Type -eq 'Text' -and $_.Name -eq '\')) } | Sort-Object X)
    $parts = foreach ($e in $row) {
        if ($e.Type -eq 'Text') { continue }
        # the crumb's own text: the TextBlock under the button keeps the underscores an access key would eat
        $child = @($Elements | Where-Object { $_.Depth -eq 2 -and $_.Type -eq 'Text' -and [Math]::Abs($_.Y - $e.Y) -lt 6 -and $_.X -ge $e.X -and $_.X -lt ($e.X + $e.W) } | Select-Object -First 1)
        if ($child.Count) { $child[0].Name } else { $e.Name }
    }
    $parts = @($parts | Where-Object { $_ -and $_ -notin @('★', '▾', '+') })
    if ($parts.Count -eq 0) { return '' }
    return (($parts -join '\') -replace '\\+', '\')
}

# ---- text lints over the live window -----------------------------------------------------------------

# Words a non-English window may show in Latin letters: product names, key names, units it never translates.
$script:StageLatinAllow = @(
    'FileDO', 'Commander', 'FMS', 'Fast', 'Media', 'Sorter', 'FastMediaStreams', 'CyrFlip', 'Share', 'Manager', 'OneClickRunner', 'IP', 'doc2html',
    'Streams', 'StreamsPlayer', 'Total', 'Norton', 'DOS', 'Navigator', 'Far', 'Volkov', 'Explorer', 'Windows', 'PowerShell',
    'Ctrl', 'Shift', 'Alt', 'Enter', 'Esc', 'Tab', 'Space', 'Insert', 'Delete', 'Backspace', 'Home', 'End', 'PageUp', 'PageDown',
    'Num', 'Win', 'Apps', 'F1', 'F2', 'F3', 'F4', 'F5', 'F6', 'F7', 'F8', 'F9', 'F10', 'F11', 'F12', 'OK', 'USB', 'NAS', 'UNC',
    'zip', '7z', 'tar', 'txt', 'json', 'jpg', 'png', 'mp4', 'pdf', 'docx', 'csv', 'go', 'vb', 'md', 'tmp', 'log', 'gz', 'bak', 'lst',
    'C', 'D', 'E', 'GUID', 'URL', 'SHA', 'MD5', 'CRC', 'NTFS', 'FAT', 'exFAT', 'SSD', 'HDD', 'DIR', 'Everything', '7-Zip', 'winget',
    'Total Commander', 'Notepad', 'Code', 'sza', 'Users', 'AppData',
    'Google', 'Sharing', 'NumpadMultiply', 'NumpadAdd', 'NumpadSubtract', 'NumpadDivide', 'fd-sec',
    # a folder of the stage machine that the tab list shows
    'ExchangeLab'
)

# English function words: one of them in a German or French window is an untranslated sentence.
$script:StageEnglishOnly = @('the', 'what', 'will', 'with', 'from', 'this', 'that', 'not', 'and', 'you', 'your', 'show', 'open',
    'close', 'search', 'again', 'taken', 'exit', 'cancel', 'file', 'files', 'folder', 'folders', 'copy', 'move', 'delete', 'run', 'runs')

# Findings of one element's text: a raw text key, a Latin unit after a number in a non-English window,
# an ungrouped long number, a Latin-only word in a Cyrillic window. Returns a list of "kind: text".
function Test-StageText([string]$Text, [string]$Lang, [string[]]$Allow = @()) {
    $f = [System.Collections.Generic.List[string]]::new()
    if ([string]::IsNullOrWhiteSpace($Text)) { return $f }
    $t = $Text.Trim()
    if ($t -match '\bcmd_menu_[a-z_]+\b' -or $t -match '^(?:act|cmd|menu|panel|tool|files?|nav|view|mark|tab|jobs?|run|look|keys|bars?|adv|prog|arc|strip|clash|settings|colour|drive|msg|info|status|row|col|fkey|hed|btn|sec|page)\.[a-zA-Z0-9]+(?:\.[a-zA-Z0-9]+)*$') {
        $f.Add("raw-key: $t")
    }
    if ($Lang -and $Lang -ne 'en') {
        # German writes B/KB/MB/GB/TB itself (PanelCounts.SizeUnits); ru/uk use Cyrillic units and fr uses o/Ko/Go
        $ownUnits = if ($Lang -eq 'de') { @('KB', 'MB', 'GB', 'TB') } else { @() }
        foreach ($m in [regex]::Matches($t, '\d(?:[\d\s.,]*\d)?\s?(?<u>[KMGT]i?B?|bytes?)(?![\p{L}\d])')) {
            if ($m.Groups['u'].Value -cnotin $ownUnits) { $f.Add("latin-unit: $t"); break }
        }
        foreach ($m in [regex]::Matches($t, '(?<![\d.,:/\\\-])\d{5,}(?![\d.,:/\\\-])')) { $f.Add("ungrouped-number: $t"); break }
    }
    $hasCyrillic = $t -match '\p{IsCyrillic}'
    if ($Lang -in @('ru', 'uk', 'de', 'fr') -and $t -match '[A-Za-z]{3,}' -and $t -notmatch '[\\/]' -and $t -notmatch '\.[A-Za-z0-9]{1,5}$') {
        # words of three Latin letters or more that are not names, keys or abbreviations
        # {placeholder} tokens are typed as they are; doc2html holds a digit the word pattern would split at
        $scan = $t -replace '\{[a-z]+\}|\bdoc2html\b', ' '
        $words = @([regex]::Matches($scan, '[A-Za-z][A-Za-z''-]{2,}') | ForEach-Object { $_.Value })
        $bad = @($words | Where-Object { $_ -notin $script:StageLatinAllow -and $_ -notin $Allow -and $_ -cnotmatch '^[A-Z0-9.+-]{1,5}$' })
        # a Cyrillic window with an English word, or a German/French window with an English-only phrase
        if ($Lang -in @('ru', 'uk') -and $bad.Count -gt 0) { $f.Add("latin-text: $t") }
        elseif ($Lang -in @('de', 'fr') -and -not $hasCyrillic -and $bad.Count -gt 0 -and @($bad | Where-Object { $_ -in $script:StageEnglishOnly }).Count -gt 0) { $f.Add("english-text: $t") }
    }
    return $f
}

# Lints a whole window: texts, unnamed buttons, crumb buttons that lost an underscore (access key).
function Test-StageWindowLint($Elements, [string]$Lang, [string[]]$Allow = @(), [string[]]$SkipNames = @()) {
    $findings = [System.Collections.Generic.List[string]]::new()
    foreach ($e in $Elements) {
        if ($e.Class -in @('FileDOCommanderPanelRow', 'FileDOCommanderPanelCell')) { continue }
        if ($SkipNames -contains $e.Name) { continue }
        foreach ($x in (Test-StageText $e.Name $Lang $Allow)) { $findings.Add("$x [$($e.Type)]") }
        if ($e.Type -eq 'Button' -and $e.Class -ne 'RepeatButton' -and $e.Class -ne 'Thumb' -and [string]::IsNullOrWhiteSpace($e.Name) -and $e.W -gt 0) {
            $findings.Add("unnamed-button: at $([int]$e.X),$([int]$e.Y)")
        }
    }
    return $findings
}

# A Button whose accessible name is its TextBlock without the underscores (WPF read "_" as an access key; PNL-04).
# A top item of the menu bar (parent class "Menu") is exempt when it holds one underscore: its header comes from
# the translation table and that underscore is the intended access key. Submenus and context menus are not exempt.
function Find-StageEatenUnderscores($Elements) {
    $bad = [System.Collections.Generic.List[string]]::new()
    $classAt = @{}
    for ($i = 0; $i -lt $Elements.Count - 1; $i++) {
        $b = $Elements[$i]
        $classAt[$b.Depth] = $b.Class
        if ($b.Type -notin @('Button', 'MenuItem', 'TabItem')) { continue }
        $c = $Elements[$i + 1]
        if ($c.Depth -ne $b.Depth + 1 -or $c.Type -ne 'Text') { continue }
        if ($b.Type -eq 'MenuItem' -and $classAt[$b.Depth - 1] -ceq 'Menu' -and ([string]$c.Name).Split('_').Count -eq 2) { continue }
        if ($c.Name -match '_' -and $b.Name -eq ($c.Name -replace '_', '') ) { $bad.Add("$($c.Name) shown as '$($b.Name)'") }
        elseif ($c.Name -match '_' -and $b.AccessKey -and $b.Type -ne 'MenuItem') { $bad.Add("$($c.Name) has access key $($b.AccessKey)") }
    }
    return $bad
}

# The localized "pin.name" values from filedo_commander/PanelsTexts.vb (en, ru, uk, de, fr).
$script:StagePinNames = @('pinned folder', 'закреплённая папка', 'закріплена папка', 'angehefteter Ordner', 'dossier épinglé')

# Finds pinned entries shown in the main window: pin-strip Buttons ("<folder>, <pin.name>", PanelHost.RebuildPins),
# the pin-strip "📌" marker TextBlock, or any TabItem carrying a pin marker.
function Find-StagePinnedEntries($Elements) {
    $suffix = '(?i),\s*(?:' + (($script:StagePinNames | ForEach-Object { [regex]::Escape($_) }) -join '|') + ')\s*$'
    return @($Elements | Where-Object {
        ($_.Type -eq 'Button' -and $_.Name -match $suffix) -or
        ($_.Type -eq 'Text' -and $_.Name -eq '📌') -or
        ($_.Type -eq 'TabItem' -and $_.Name -match '📌|\bpinned\b')
    })
}

# The order a person expects: folders first, then names in Windows' natural order (StrCmpLogicalW).
function Get-StageNaturalOrder([string[]]$Names) {
    $list = [System.Collections.Generic.List[string]]::new()
    foreach ($n in $Names) { $list.Add($n) }
    $list.Sort([Comparison[string]] { param($a, $b) [FdStage]::Logical($a, $b) })
    return $list.ToArray()
}
