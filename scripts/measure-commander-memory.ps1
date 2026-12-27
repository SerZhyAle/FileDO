#Requires -Version 7.0
<#
.SYNOPSIS
  What holds FileDO Commander's private bytes at start (FILEDO-1413).

.DESCRIPTION
  Starts each given filedo_commander.exe on a folder of -Rows files with its own settings folder,
  waits until the start-up memory trim has passed, and walks the process address space with
  VirtualQueryEx. Committed private memory is split into:

    gcHeapMB      private commit inside a reservation of 1 GB or more (the managed heap);
    privatePeMB   private allocations that start with a PE header (assemblies unpacked from a
                  compressed single-file bundle: not shared with the file on disk);
    privateExecMB other executable private memory (JIT code and stubs);
    otherMB       all other private memory (native heaps, stacks, WPF and driver buffers);
    imageWriteMB  writable and copy-on-write pages of mapped images.

  It opens windows, so it runs on the stage machine (windows-stage), never on the owner's desktop.
  Exit codes: 0 - every run was measured; 1 - a run had no window or ended early; 2 - a program is missing.

.EXAMPLE
  pwsh -File scripts\measure-commander-memory.ps1 -Exe dist\commander\filedo_commander.exe
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string[]]$Exe,
    [int]$Rows = 1000,
    [int]$Runs = 3,
    [int]$SettleSec = 7,
    [string]$OutFile = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$filedoHelper = Join-Path $PSScriptRoot 'filedo-cli.ps1'
if (Test-Path -LiteralPath $filedoHelper) { . $filedoHelper }

function Test-MemPath([string]$Path) {
    if (Test-Path Function:\Test-FileDoPath) { return (Test-FileDoPath -Path $Path) }
    return (Test-Path -LiteralPath $Path)
}

function Resolve-MemPath([string]$Path) {
    if (Test-Path Function:\Resolve-FileDoPath) { return (Resolve-FileDoPath -Path $Path) }
    return (Resolve-Path -LiteralPath $Path).Path
}

function New-MemDirectory([string]$Path) {
    if (Test-Path Function:\New-FileDoDirectory) { New-FileDoDirectory -Path $Path; return }
    [IO.Directory]::CreateDirectory($Path) | Out-Null
}

function Remove-MemItem([string]$Path) {
    if (Test-Path Function:\Remove-FileDoItem) { Remove-FileDoItem -Path $Path -Permanent -IgnoreErrors; return }
    Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction SilentlyContinue
}

Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
public static class FdMemory {
    [StructLayout(LayoutKind.Sequential)]
    struct Mbi { public IntPtr Base; public IntPtr AllocationBase; public uint AllocationProtect; public ushort Partition;
                 public IntPtr RegionSize; public uint State; public uint Protect; public uint Type; }
    [DllImport("kernel32.dll")] static extern IntPtr VirtualQueryEx(IntPtr p, IntPtr a, out Mbi m, IntPtr len);
    [DllImport("kernel32.dll")] static extern bool ReadProcessMemory(IntPtr p, IntPtr a, byte[] b, IntPtr n, out IntPtr read);
    class Alloc { public long Reserved, Committed, Exec; }
    const uint Commit = 0x1000, Private = 0x20000, Image = 0x1000000;

    // returns gcHeap, privatePe, privateExec, other, imageWrite in bytes, then the private PE count
    public static long[] Walk(IntPtr process) {
        var allocs = new Dictionary<long, Alloc>();
        long imageWrite = 0, address = 0;
        Mbi m;
        while (VirtualQueryEx(process, new IntPtr(address), out m, new IntPtr(Marshal.SizeOf(typeof(Mbi)))) != IntPtr.Zero) {
            long size = m.RegionSize.ToInt64(), start = m.Base.ToInt64();
            uint protect = m.Protect & 0xFF;
            if (m.State != 0x10000 && m.Type == Private) {
                long key = m.AllocationBase.ToInt64();
                Alloc a;
                if (!allocs.TryGetValue(key, out a)) { a = new Alloc(); allocs[key] = a; }
                a.Reserved += size;
                if (m.State == Commit) { a.Committed += size; if (protect >= 0x10) a.Exec += size; }
            } else if (m.State == Commit && m.Type == Image && (protect == 0x04 || protect == 0x08 || protect == 0x40 || protect == 0x80)) {
                imageWrite += size;
            }
            if (start + size <= address) break;
            address = start + size;
        }
        long gc = 0, pe = 0, exec = 0, other = 0, peCount = 0;
        var head = new byte[2];
        foreach (var kv in allocs) {
            var a = kv.Value;
            IntPtr read;
            if (a.Reserved >= (1L << 30)) gc += a.Committed;
            else if (ReadProcessMemory(process, new IntPtr(kv.Key), head, new IntPtr(2), out read) && head[0] == 'M' && head[1] == 'Z') { pe += a.Committed; peCount++; }
            else { exec += a.Exec; other += a.Committed - a.Exec; }
        }
        return new long[] { gc, pe, exec, other, imageWrite, peCount };
    }
}
'@

foreach ($e in $Exe) { if (-not (Test-MemPath $e)) { Write-Host "measure-commander-memory: program not found: $e"; exit 2 } }

$work = Join-Path ([IO.Path]::GetTempPath()) ('fd-commander-memory-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$flat = Join-Path $work 'flat'
New-MemDirectory $flat
for ($i = 1; $i -le $Rows; $i++) { [IO.File]::WriteAllText((Join-Path $flat ('item_{0:D5}.txt' -f $i)), "row $i") }

$results = [System.Collections.Generic.List[object]]::new()
$failed = $false
try {
    foreach ($e in $Exe) {
        $path = Resolve-MemPath $e
        $label = Split-Path (Split-Path $path -Parent) -Leaf
        for ($run = 1; $run -le $Runs; $run++) {
            $settings = Join-Path $work ("settings-$label-$run")
            New-MemDirectory $settings
            [IO.File]::WriteAllText((Join-Path $settings 'commander.json'), '{"firstStart.shown":true,"schemaVersion":1,"scope":"shared","look.scheme":"total-commander-light"}')
            $env:FILEDO_COMMANDER_SETTINGS = $settings
            $env:FILEDO_COMMANDER_RUNS = Join-Path $work 'runs'
            $p = Start-Process -FilePath $path -ArgumentList ('"' + $flat + '"') -PassThru
            try {
                $sw = [Diagnostics.Stopwatch]::StartNew()
                while ($sw.ElapsedMilliseconds -lt 30000) {
                    $p.Refresh()
                    if ($p.HasExited -or $p.MainWindowHandle -ne [IntPtr]::Zero) { break }
                    Start-Sleep -Milliseconds 150
                }
                Start-Sleep -Seconds $SettleSec
                $p.Refresh()
                if ($p.HasExited -or $p.MainWindowHandle -eq [IntPtr]::Zero) { Write-Host "$label run $($run): no window"; $failed = $true; continue }
                $w = [FdMemory]::Walk($p.Handle)
                $r = [pscustomobject][ordered]@{
                    variant = $label; run = $run
                    privateMB = [math]::Round($p.PrivateMemorySize64 / 1MB, 1); workingSetMB = [math]::Round($p.WorkingSet64 / 1MB, 1)
                    gcHeapMB = [math]::Round($w[0] / 1MB, 1); privatePeMB = [math]::Round($w[1] / 1MB, 1); privatePeCount = $w[5]
                    privateExecMB = [math]::Round($w[2] / 1MB, 1); otherMB = [math]::Round($w[3] / 1MB, 1); imageWriteMB = [math]::Round($w[4] / 1MB, 1)
                }
                $results.Add($r)
                Write-Host ($r | ConvertTo-Json -Compress)
            } finally {
                if (-not $p.HasExited) { [void]$p.CloseMainWindow(); if (-not $p.WaitForExit(5000)) { $p.Kill($true); [void]$p.WaitForExit(5000) } }
            }
        }
    }
} finally {
    Remove-MemItem $work
}
if ($OutFile) { Set-Content -LiteralPath $OutFile -Value (ConvertTo-Json -InputObject @($results) -Depth 4) }
exit ([int]$failed)
