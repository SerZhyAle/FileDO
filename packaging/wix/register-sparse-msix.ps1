#Requires -Version 5.1
<#
.SYNOPSIS
  Register or remove FileDO's unsigned desktop sparse MSIX (SZA.FileDO.DesktopShell).

.DESCRIPTION
  Called quietly by packaging/wix/FileDO.wxs during elevated MSI install, upgrade,
  Change, and uninstall (FILEDO-0871 / FILEDO-0881). Designed for Windows PowerShell 5.1
  (built into Windows 10/11) with no third-party modules.

  Lifecycle guards (based on FILEDO-0874 empirical proof on Win11 Pro 26300):
    - Windows 10 (OS build < 22000): graceful no-op, exit 0.
    - SYSTEM / service accounts (S-1-5-18, S-1-5-19, S-1-5-20): graceful no-op,
      exit 0 (no interactive user Appx store; classic HKLM menu stays active).
    - Store MSIX coexistence: if SZA.FileDO is already installed for the user,
      remove any stale SZA.FileDO.DesktopShell copy and skip registering so Explorer
      never shows duplicate top-level entries.
    - Elevation: Register requires an elevated installing user token (non-elevated
      Add-AppxPackage -AllowUnsigned fails with 0x80073D2B); if unelevated, log and
      exit 0 so the classic HKLM menu remains active.
    - Deployment errors (e.g. WDAC policy): log HRESULT and message to stdout (captured
      by WixQuietExec64 in the MSI log) and exit 0 so the MSI never fails.
    - Invalid wiring (missing path arguments or files on Register): log ERROR and
      exit 1 (FileDO.wxs uses Return="ignore" so installs stay non-blocking).
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('Register', 'Unregister')]
    [string]$Action,

    [string]$PackagePath = '',

    [string]$ExternalLocation = '',

    [string]$PackageName = 'SZA.FileDO.DesktopShell',

    [string]$StorePackageName = 'SZA.FileDO'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-WindowsBuildNumber {
    try {
        $raw = (Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -Name 'CurrentBuildNumber' -ErrorAction Stop).CurrentBuildNumber
        $parsed = 0
        if ([int]::TryParse([string]$raw, [ref]$parsed) -and $parsed -gt 0) {
            return $parsed
        }
    } catch {
        # Fall back to Environment.OSVersion below when registry read is unavailable.
    }
    return [System.Environment]::OSVersion.Version.Build
}

function Remove-SparseDesktopPackages {
    param([Parameter(Mandatory = $true)][string]$Name)

    $installed = @(Get-AppxPackage -Name $Name -ErrorAction Stop |
        Where-Object { $null -ne $_ -and $_.Name -ieq $Name })
    $removed = @()
    foreach ($pkg in $installed) {
        Remove-AppxPackage -Package $pkg.PackageFullName -ErrorAction Stop
        $removed += [string]$pkg.PackageFullName
    }
    return ,$removed
}

$build = Get-WindowsBuildNumber
if ($build -lt 22000) {
    Write-Output "Windows build $build (< 22000): skipping sparse MSIX $Action for $PackageName (Windows 10 no-op)."
    exit 0
}

$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
$userSid = ''
if ($null -ne $identity -and $null -ne $identity.User) {
    $userSid = $identity.User.Value
}
if ($userSid -in @('S-1-5-18', 'S-1-5-19', 'S-1-5-20')) {
    Write-Output "Running as system/service account ($userSid): skipping per-user sparse MSIX $Action for $PackageName; classic HKLM Explorer menu remains active."
    exit 0
}

if ($Action -eq 'Unregister') {
    try {
        $removed = Remove-SparseDesktopPackages -Name $PackageName
        foreach ($fullName in $removed) {
            Write-Output "Removed sparse package $fullName."
        }
        if ($removed.Count -eq 0) {
            Write-Output "Sparse package $PackageName is not registered for this user (no-op)."
        } else {
            Write-Output "Unregistered $($removed.Count) sparse package instance(s) of $PackageName."
        }
    } catch {
        $hr = ''
        if ($null -ne $_.Exception) {
            $hr = (' (HRESULT 0x{0:X8})' -f $_.Exception.HResult)
        }
        Write-Output "WARN: sparse MSIX Unregister for $PackageName failed$hr; classic HKLM Explorer menu remains unaffected: $($_.Exception.Message)"
    }
    exit 0
}

# Check Store MSIX coexistence before elevation so even a non-elevated Change/Install
# clears a stale desktop sparse package when the Store package is present.
try {
    $storePackages = @(Get-AppxPackage -Name $StorePackageName -ErrorAction Stop |
        Where-Object { $null -ne $_ -and $_.Name -ieq $StorePackageName })
    if ($storePackages.Count -gt 0) {
        $removed = Remove-SparseDesktopPackages -Name $PackageName
        foreach ($fullName in $removed) {
            Write-Output "Removed stale sparse package $fullName."
        }
        Write-Output "Store package $($storePackages[0].PackageFullName) is already installed for this user; skipped registering $PackageName to avoid duplicate Explorer entries."
        exit 0
    }
} catch {
    $hr = ''
    if ($null -ne $_.Exception) {
        $hr = (' (HRESULT 0x{0:X8})' -f $_.Exception.HResult)
    }
    Write-Output "WARN: sparse MSIX Store coexistence check failed$hr; classic HKLM Explorer menu remains active: $($_.Exception.Message)"
    exit 0
}

$principal = New-Object System.Security.Principal.WindowsPrincipal($identity)
$isElevated = $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isElevated) {
    Write-Output "Not running elevated: skipped unsigned sparse MSIX registration for $PackageName (Windows requires elevation for -AllowUnsigned; classic HKLM Explorer menu remains active)."
    exit 0
}

if ([string]::IsNullOrWhiteSpace($PackagePath) -or [string]::IsNullOrWhiteSpace($ExternalLocation)) {
    Write-Output "ERROR: -PackagePath and -ExternalLocation are required for -Action Register."
    exit 1
}

try {
    $resolvedPkg = [System.IO.Path]::GetFullPath($PackagePath)
    $resolvedExt = [System.IO.Path]::GetFullPath($ExternalLocation)
    if ($resolvedExt.Length -gt 3 -and $resolvedExt.EndsWith('\')) {
        $resolvedExt = $resolvedExt.TrimEnd('\')
    }
} catch {
    Write-Output "ERROR: invalid path argument for sparse MSIX Register: $($_.Exception.Message)"
    exit 1
}

if (-not (Test-Path -LiteralPath $resolvedPkg -PathType Leaf)) {
    Write-Output "ERROR: sparse MSIX package not found: $resolvedPkg"
    exit 1
}
if (-not (Test-Path -LiteralPath $resolvedExt -PathType Container)) {
    Write-Output "ERROR: sparse MSIX external location not found: $resolvedExt"
    exit 1
}

try {
    Add-AppxPackage -Path $resolvedPkg -ExternalLocation $resolvedExt -AllowUnsigned -ForceUpdateFromAnyVersion -ErrorAction Stop
    Write-Output "Registered sparse package $PackageName from $resolvedPkg (external location: $resolvedExt)."
} catch {
    $hr = ''
    if ($null -ne $_.Exception) {
        $hr = (' (HRESULT 0x{0:X8})' -f $_.Exception.HResult)
    }
    Write-Output "WARN: sparse MSIX Register for $PackageName failed$hr; classic HKLM Explorer menu remains active: $($_.Exception.Message)"
}
exit 0
