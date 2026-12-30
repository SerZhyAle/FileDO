<#
.SYNOPSIS
  Build filedo_thin.exe, the native C++17 Win32 console thin client (FILEDO-2013).

.DESCRIPTION
  One translation unit, x64, compiled with MSVC from the Visual Studio C++ workload
  (component Microsoft.VisualStudio.Component.VC.Tools.x86.x64) against the Windows SDK.
  The binary is built without CRT startup (/NODEFAULTLIB /ENTRY:thinEntry) against
  libcmt.lib, libvcruntime.lib, kernel32.lib, and mincore.lib while keeping /GS,
  /GUARD:CF, and /DEPENDENTLOADFLAG:0x800 (LOAD_LIBRARY_SEARCH_SYSTEM32). The import
  table and load config are verified with dumpbin so only system DLLs (kernel32.dll
  and api-ms-win-*, without advapi32.dll) are imported.

.PARAMETER OutDir
  Where filedo_thin.exe is written. Default: thinclient\out.

.PARAMETER FileVersion
  Four-part PE file version (a.b.c.d). Default: 0.0.0.0.

.PARAMETER FileDoVersion
  Embedded FileDO binary version string compared against gateway hello_ok.version.
  Default: dev.

.EXAMPLE
  .\thinclient\build-thinclient.ps1
#>
[CmdletBinding()]
param(
    [string]$OutDir,
    [ValidatePattern('^\d{1,5}\.\d{1,5}\.\d{1,5}\.\d{1,5}$')]
    [string]$FileVersion = "0.0.0.0",
    [string]$FileDoVersion = "dev"
)

$ErrorActionPreference = "Stop"
$src = $PSScriptRoot
if (-not $OutDir) { $OutDir = Join-Path $src "out" }
$OutDir = [IO.Path]::GetFullPath($OutDir)
function Fail([string]$m) { throw "build-thinclient: $m" }
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

if ([string]::IsNullOrWhiteSpace($FileDoVersion)) {
    Fail "FileDoVersion must not be empty."
}
if ($FileDoVersion -match '[\x00-\x1f\x7f]') {
    Fail "FileDoVersion must not contain control characters."
}

$vsw = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
if (-not (Test-FileDoPath -Path $vsw)) { Fail "vswhere not found. Install Visual Studio (or Build Tools) with the C++ x64 tools." }
$vs = & $vsw -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | Select-Object -First 1
if (-not $vs) { Fail "no Visual Studio with the MSVC x64 tools. Add the component: Visual Studio Installer > Modify > 'MSVC ... x64/x86 build tools' (Microsoft.VisualStudio.Component.VC.Tools.x86.x64)." }
$vcvars = Join-Path $vs "VC\Auxiliary\Build\vcvars64.bat"
if (-not (Test-FileDoPath -Path $vcvars)) { Fail "vcvars64.bat not found under $vs." }

New-FileDoDirectory -Path $OutDir
$obj = Join-Path $OutDir "obj"
New-FileDoDirectory -Path $obj
$exe = Join-Path $OutDir "filedo_thin.exe"

# Generate embedded version macro header (never named *secret* or *token*).
$escapedVersion = $FileDoVersion.Replace('\', '\\').Replace('"', '\"')
$verHeader = Join-Path $obj "thin_version_gen.h"
@"
#pragma once
#define FILEDO_VERSION "$escapedVersion"
"@ | Set-Content -Path $verHeader -Encoding ASCII

# Generate VS_VERSION_INFO resource script.
$v = $FileVersion.Split('.')
$rc = Join-Path $obj "filedo_thin.rc"
@"
#include <winresrc.h>
LANGUAGE LANG_ENGLISH, SUBLANG_ENGLISH_US
VS_VERSION_INFO VERSIONINFO
 FILEVERSION $($v -join ',')
 PRODUCTVERSION $($v -join ',')
 FILEOS VOS_NT_WINDOWS32
 FILETYPE VFT_APP
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904b0"
    BEGIN
      VALUE "CompanyName", "SZA"
      VALUE "FileDescription", "FileDO native thin client"
      VALUE "FileVersion", "$FileVersion"
      VALUE "InternalName", "filedo_thin"
      VALUE "OriginalFilename", "filedo_thin.exe"
      VALUE "ProductName", "FileDO"
      VALUE "ProductVersion", "$FileVersion"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x409, 1200
  END
END
"@ | Set-Content -Path $rc -Encoding ASCII

$res = Join-Path $obj "filedo_thin.res"
$cpp = Join-Path $src "filedo_thin.cpp"
$objFile = Join-Path $obj "filedo_thin.obj"

# Every tool runs inside one vcvars64 environment, through a script file: cmd.exe's
# quoting rules make an inline command line with quoted paths fragile.
function Invoke-Vc([string[]]$lines) {
    $bat = Join-Path $obj "step.cmd"
    (@('@echo off', "call `"$vcvars`" >nul || exit /b 1") + $lines) | Set-Content -Path $bat -Encoding ASCII
    $o = & cmd.exe /d /c $bat 2>&1 | Out-String
    return @{ Code = $LASTEXITCODE; Out = $o }
}

# Zero-CRT (/NODEFAULTLIB /ENTRY:thinEntry) with /O1 for compact image size,
# /GS and /guard:cf on, /W4 /WX so warnings fail the build, and
# /DEPENDENTLOADFLAG:0x800 to restrict implicit DLL loads to System32.
$r = Invoke-Vc @(
    "rc /nologo /fo `"$res`" `"$rc`" || exit /b 1",
    "cl /nologo /c /O1 /MT /W4 /WX /GS /EHs-c- /GR- /guard:cf /permissive- /std:c++17 /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN /DNOMINMAX /I `"$src`" /I `"$obj`" /FI `"$verHeader`" /Fo`"$objFile`" `"$cpp`" || exit /b 1",
    "link /nologo /NODEFAULTLIB /ENTRY:thinEntry /SUBSYSTEM:CONSOLE /OUT:`"$exe`" /MACHINE:X64 /GUARD:CF /DYNAMICBASE /NXCOMPAT /DEPENDENTLOADFLAG:0x800 /OPT:REF /OPT:ICF `"$objFile`" `"$res`" libcmt.lib libvcruntime.lib kernel32.lib mincore.lib || exit /b 1")
if ($r.Code -ne 0) { Write-Host $r.Out; Fail "compile/link failed ($($r.Code))" }

# Verify imported DLLs: only kernel32.dll and api-ms-win-* are allowed (no advapi32.dll).
$depResult = Invoke-Vc @("dumpbin /nologo /dependents `"$exe`"")
if ($depResult.Code -ne 0) { Write-Host $depResult.Out; Fail "dumpbin /dependents failed ($($depResult.Code))" }
$deps = @([regex]::Matches($depResult.Out, '(?im)^\s+(\S+\.dll)\s*$') | ForEach-Object { $_.Groups[1].Value.ToLowerInvariant() })
$allowed = @('kernel32.dll')
$extra = @($deps | Where-Object { $allowed -notcontains $_ -and $_ -notlike 'api-ms-win-*' })
if (-not $deps.Count) { Fail "dumpbin reported no dependents for $exe." }
if ($extra.Count) { Fail "filedo_thin.exe imports $($extra -join ', '); only $($allowed -join ', ') and api-ms-win-* are allowed." }

# Verify /DEPENDENTLOADFLAG:0x800 (LOAD_LIBRARY_SEARCH_SYSTEM32) in PE load config.
$lcResult = Invoke-Vc @("dumpbin /nologo /loadconfig `"$exe`"")
if ($lcResult.Code -ne 0) { Write-Host $lcResult.Out; Fail "dumpbin /loadconfig failed ($($lcResult.Code))" }
if ($lcResult.Out -notmatch '(?im)^\s*(?:0x)?0*800\s+Dependent Load Flags?\b') {
    Write-Host $lcResult.Out
    Fail "filedo_thin.exe is missing Dependent Load Flag 0x800 (LOAD_LIBRARY_SEARCH_SYSTEM32)."
}

Write-Host "filedo_thin.exe built: $exe (imports: $($deps -join ', '); loadconfig: 0x800)"
