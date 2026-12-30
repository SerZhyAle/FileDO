#requires -Version 7.0
<#
.SYNOPSIS
    Owner policy manager for FileDO privileged operations (HKLM\Software\FileDO\PrivilegedOps).

.DESCRIPTION
    Manages the administrator-owned per-SID policy switches read by FileDO's privops package
    (FILEDO-2016). FileDO only reads this key and never writes to it. Every category switch
    defaults to OFF (0 or absent); silent auto-enable is forbidden.

    Categories:
      services      Typed Windows service control (start, stop, restart, set-startup, restore)
      env           Typed machine environment variables (set, remove, restore)
      firewall      Ownership-tagged Windows Firewall rules (add, remove, list)
      hosts         Managed hosts file block with rollback (set, remove, restore)
      installer     Mandatory-SHA-256 silent installer runner
      elevated-run  Separate owner allow-listed elevated executable runner

    Examples:
        pwsh -File scripts/priv-ops.ps1 Status
        pwsh -File scripts/priv-ops.ps1 List -Account DOMAIN\User
        pwsh -File scripts/priv-ops.ps1 EnableCategory -Category services -Account DOMAIN\User
        pwsh -File scripts/priv-ops.ps1 DisableCategory -Category services -Account DOMAIN\User
        pwsh -File scripts/priv-ops.ps1 AllowElevated -Account DOMAIN\User -Name mytool -Program C:\Tools\mytool.exe -SHA256 <64-hex>
        pwsh -File scripts/priv-ops.ps1 RemoveElevated -Account DOMAIN\User -Name mytool

    Agents: never run EnableCategory, DisableCategory, AllowElevated or RemoveElevated without the owner's word.

    Exit 0: done. Exit 1: refused or failed.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('Status', 'List', 'EnableCategory', 'DisableCategory', 'AllowElevated', 'RemoveElevated')]
    [string]$Action = 'Status',
    [ValidateSet('services', 'env', 'firewall', 'hosts', 'installer', 'elevated-run')]
    [string]$Category,
    [string]$Account,
    [string]$Name,
    [string]$Program,
    [string]$SHA256,
    [string[]]$Folders = @(),
    [switch]$NoArgs,
    [ValidateRange(0, 3600)][int]$TimeoutSeconds = 0
)

$ErrorActionPreference = 'Stop'
$regSubPath = 'Software\FileDO\PrivilegedOps'
$usersSubPath = "$regSubPath\Users"
$usersKeyPath = "HKLM:\$usersSubPath"

$categoryMap = [ordered]@{
    'services'     = 'CategoryServices'
    'env'          = 'CategoryEnv'
    'firewall'     = 'CategoryFirewall'
    'hosts'        = 'CategoryHosts'
    'installer'    = 'CategoryInstaller'
    'elevated-run' = 'CategoryElevatedRun'
}

function Exit-Refused([string]$Message) {
    Write-Error "priv-ops: $Message" -ErrorAction Continue
    exit 1
}

function Resolve-AccountSid([string]$AccountName) {
    if ([string]::IsNullOrWhiteSpace($AccountName)) {
        Exit-Refused "$Action requires -Account <user|SID>"
    }
    $trimmed = $AccountName.Trim()
    if ($trimmed -match '^S-1-\d+(-\d+)+$' -and $trimmed.Length -le 184) {
        return $trimmed
    }
    try {
        $nt = [Security.Principal.NTAccount]::new($trimmed)
        return $nt.Translate([Security.Principal.SecurityIdentifier]).Value
    } catch {
        Exit-Refused "cannot resolve account '$trimmed' to a Windows SID: $($_.Exception.Message)"
    }
}

function Test-AbsoluteLocalPath([string]$Value, [string]$Label) {
    if ([string]::IsNullOrWhiteSpace($Value)) {
        Exit-Refused "$Label is required"
    }
    if ($Value -match '[\x00-\x1F\x7F]') {
        Exit-Refused "$Label must not contain NUL or control characters"
    }
    if ($Value.StartsWith('\\') -or $Value.StartsWith('//')) {
        Exit-Refused "$Label '$Value' must be a local drive path, not a UNC or device path"
    }
    if ($Value -notmatch '^[A-Za-z]:[\\/]') {
        Exit-Refused "$Label '$Value' must be an absolute local drive path (e.g. C:\...)"
    }
    if ($Value -match '(^|[\\/])\.\.([\\/]|$)') {
        Exit-Refused "$Label '$Value' must not contain '..' path segments"
    }
}

function Write-UserPolicyStatus([string]$Sid) {
    $userKeyPath = "$usersKeyPath\$Sid"
    "user: $Sid"
    if (-not (Test-Path -LiteralPath $userKeyPath)) {
        foreach ($cat in $categoryMap.Keys) {
            "  $cat ($($categoryMap[$cat])): off"
        }
        '  elevated allow-list: none'
        return
    }
    $uk = Get-Item -LiteralPath $userKeyPath
    foreach ($cat in $categoryMap.Keys) {
        $valName = $categoryMap[$cat]
        $raw = $uk.GetValue($valName, $null)
        $kind = if ($null -ne $raw) { $uk.GetValueKind($valName) } else { $null }
        $state = if ($kind -eq [Microsoft.Win32.RegistryValueKind]::DWord -and [int]$raw -eq 1) { 'on' } else { 'off' }
        "  $cat ($valName): $state"
    }
    $allowPath = "$userKeyPath\ElevatedAllowList"
    if (-not (Test-Path -LiteralPath $allowPath)) {
        '  elevated allow-list: none'
        return
    }
    $entries = @(Get-ChildItem -LiteralPath $allowPath | Sort-Object { $_.PSChildName.ToLowerInvariant() })
    if ($entries.Count -eq 0) {
        '  elevated allow-list: none'
        return
    }
    '  elevated allow-list:'
    foreach ($e in $entries) {
        $prog = [string]$e.GetValue('Program', '')
        $sha = [string]$e.GetValue('SHA256', '')
        $shaText = if ($sha) { $sha } else { '(unpinned)' }
        $allowArgsVal = $e.GetValue('AllowArgs', $null)
        $argsText = if ($null -eq $allowArgsVal -or [int]$allowArgsVal -eq 1) { 'yes' } else { 'no' }
        $folders = @($e.GetValue('Folders', @()) | Where-Object { $_ })
        $folderText = if ($folders.Count) { $folders -join '; ' } else { '(any)' }
        $timeout = $e.GetValue('TimeoutSeconds', 0)
        $timeoutText = if ([int]$timeout -gt 0) { "$timeout s" } else { 'default' }
        "    $($e.PSChildName): $prog | sha256: $shaText | args: $argsText | folders: $folderText | limit: $timeoutText"
    }
}

if ($Action -in 'Status', 'List') {
    if ($Account) {
        $sid = Resolve-AccountSid $Account
        Write-UserPolicyStatus $sid
        exit 0
    }
    if (-not (Test-Path -LiteralPath $usersKeyPath)) {
        'configured users: none (all privileged categories off by default)'
        exit 0
    }
    $userKeys = @(Get-ChildItem -LiteralPath $usersKeyPath | Sort-Object { $_.PSChildName })
    if ($userKeys.Count -eq 0) {
        'configured users: none (all privileged categories off by default)'
        exit 0
    }
    foreach ($uk in $userKeys) {
        Write-UserPolicyStatus $uk.PSChildName
    }
    exit 0
}

$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Exit-Refused "$Action changes HKLM\$regSubPath and needs an elevated PowerShell (Administrator)"
}

$sid = Resolve-AccountSid $Account
$userSubKey = "$usersSubPath\$sid"

if ($Action -in 'EnableCategory', 'DisableCategory') {
    if (-not $Category) {
        Exit-Refused "$Action requires -Category services|env|firewall|hosts|installer|elevated-run"
    }
    $valName = $categoryMap[$Category]
    $val = if ($Action -eq 'EnableCategory') { 1 } else { 0 }
    $userKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey($userSubKey)
    try {
        $userKey.SetValue($valName, $val, [Microsoft.Win32.RegistryValueKind]::DWord)
    } finally {
        $userKey.Dispose()
    }
    $stateText = if ($val -eq 1) { 'on' } else { 'off' }
    "${sid}: $Category ($valName) = $stateText"
    exit 0
}

if ($Name -notmatch '^[a-z0-9][a-z0-9._-]{0,63}$') {
    Exit-Refused '-Name takes lower-case letters, digits, dot, hyphen and underscore, up to 64 characters'
}

$allowEntrySubKey = "$userSubKey\ElevatedAllowList\$Name"
$allowEntryPath = "HKLM:\$allowEntrySubKey"

if ($Action -eq 'RemoveElevated') {
    if (-not (Test-Path -LiteralPath $allowEntryPath)) {
        Exit-Refused "there is no elevated allow-list entry '$Name' for $sid"
    }
    Remove-Item -LiteralPath $allowEntryPath -Recurse -Force -Confirm:$false
    "removed elevated: $sid/$Name"
    exit 0
}

if ($Action -eq 'AllowElevated') {
    Test-AbsoluteLocalPath $Program '-Program'
    $canonicalSha = ''
    if ($SHA256) {
        $t = $SHA256.Trim()
        if ($t -notmatch '^[0-9a-fA-F]{64}$') {
            Exit-Refused '-SHA256 must be exactly 64 hexadecimal characters'
        }
        $canonicalSha = $t.ToLowerInvariant()
    }
    foreach ($f in $Folders) {
        Test-AbsoluteLocalPath $f 'folder'
    }
    $entryKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey($allowEntrySubKey)
    try {
        $entryKey.SetValue('Program', $Program.Trim(), [Microsoft.Win32.RegistryValueKind]::String)
        $entryKey.SetValue('AllowArgs', [int](-not $NoArgs.IsPresent), [Microsoft.Win32.RegistryValueKind]::DWord)
        if ($canonicalSha) {
            $entryKey.SetValue('SHA256', $canonicalSha, [Microsoft.Win32.RegistryValueKind]::String)
        } elseif ($null -ne $entryKey.GetValue('SHA256', $null)) {
            $entryKey.DeleteValue('SHA256')
        }
        if ($Folders.Count -gt 0) {
            $entryKey.SetValue('Folders', [string[]]$Folders, [Microsoft.Win32.RegistryValueKind]::MultiString)
        } elseif ($null -ne $entryKey.GetValue('Folders', $null)) {
            $entryKey.DeleteValue('Folders')
        }
        if ($TimeoutSeconds -gt 0) {
            $entryKey.SetValue('TimeoutSeconds', $TimeoutSeconds, [Microsoft.Win32.RegistryValueKind]::DWord)
        } elseif ($null -ne $entryKey.GetValue('TimeoutSeconds', $null)) {
            $entryKey.DeleteValue('TimeoutSeconds')
        }
    } finally {
        $entryKey.Dispose()
    }
    "allowed elevated: $sid/$Name ($($Program.Trim())) - CategoryElevatedRun switch is unchanged"
    exit 0
}
