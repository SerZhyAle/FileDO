#requires -Version 7.0
<#
.SYNOPSIS
    Owner policy manager for FileDO MCP external program execution (HKLM\Software\FileDO\McpPrograms).

.DESCRIPTION
    Manages the administrator-owned policy key read by FileDO's MCP program policy evaluator (FILEDO-1965).
    FileDO only reads this key and never writes to it. When absent, policy mode defaults to 'disabled'.

    Policy modes:
      disabled       Refuse all external program runs (default when key/value is absent).
      approved-list  Allow only exact Allow rules; wildcards are ignored; Deny rules win.
      rules          Evaluate ordered Allow/Deny rules (Order ascending, then Name); default deny.
      full-local     Allow local programs unless blocked by an explicit Deny rule or AllowedFolders.

    Examples:
        pwsh -File scripts/mcp-programs.ps1 Status
        pwsh -File scripts/mcp-programs.ps1 List
        pwsh -File scripts/mcp-programs.ps1 Enable
        pwsh -File scripts/mcp-programs.ps1 Enable -Mode rules -Folders C:\Work\app
        pwsh -File scripts/mcp-programs.ps1 SetMode -Mode approved-list
        pwsh -File scripts/mcp-programs.ps1 Allow -Name git -Program git.exe -Order 10 -Folders C:\Work\app
        pwsh -File scripts/mcp-programs.ps1 Deny -Name format -Program format.com -Order 5
        pwsh -File scripts/mcp-programs.ps1 Remove -Name git
        pwsh -File scripts/mcp-programs.ps1 Disable

    Agents: never run Enable, Disable, SetMode, Allow, Deny or Remove without the owner's word.

    Exit 0: done. Exit 1: refused or failed.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('List', 'Status', 'Enable', 'Disable', 'SetMode', 'Allow', 'Deny', 'Remove')]
    [string]$Action = 'Status',
    [ValidateSet('disabled', 'approved-list', 'rules', 'full-local')]
    [string]$Mode,
    [string]$Name,
    [string]$Program,
    [string[]]$Folders = @(),
    [ValidateRange(0, 100000)][int]$Order = 100,
    [switch]$NoArgs,
    [ValidateRange(0, 3600)][int]$TimeoutSeconds = 0
)

$ErrorActionPreference = 'Stop'
$regSubPath = 'Software\FileDO\McpPrograms'
$keyPath = "HKLM:\$regSubPath"
$rulesPath = "$keyPath\Rules"

function Exit-Refused([string]$Message) {
    Write-Error "mcp-programs: $Message" -ErrorAction Continue
    exit 1
}

function Test-ValidFolderList([string[]]$List) {
    foreach ($f in $List) {
        if ([string]::IsNullOrWhiteSpace($f) -or -not [IO.Path]::IsPathFullyQualified($f) -or $f -match '(^|[\\/])\.\.([\\/]|$)') {
            Exit-Refused "folder '$f' must be a fully qualified path without '..'"
        }
    }
}

if ($Action -in 'List', 'Status') {
    if (-not (Test-Path -LiteralPath $keyPath)) {
        'mode: disabled'
        'allowed folders: (any)'
        'rules: none'
        exit 0
    }
    $rootKey = Get-Item -LiteralPath $keyPath
    $rawMode = [string]$rootKey.GetValue('Mode', 'disabled')
    $validModes = 'disabled', 'approved-list', 'rules', 'full-local'
    $effectiveMode = if ($rawMode.Trim().ToLowerInvariant() -in $validModes) { $rawMode.Trim().ToLowerInvariant() } else { 'disabled' }
    "mode: $effectiveMode"
    $allowedFolders = @($rootKey.GetValue('AllowedFolders', @()) | Where-Object { $_ })
    "allowed folders: $(if ($allowedFolders.Count) { $allowedFolders -join '; ' } else { '(any)' })"
    $defTimeout = $rootKey.GetValue('DefaultTimeoutSeconds', 0)
    if ($defTimeout -gt 0) { "default timeout: $defTimeout s" }
    $maxTimeout = $rootKey.GetValue('MaxTimeoutSeconds', 0)
    if ($maxTimeout -gt 0) { "max timeout: $maxTimeout s" }

    if (-not (Test-Path -LiteralPath $rulesPath)) {
        'rules: none'
        exit 0
    }
    $entries = @(Get-ChildItem -LiteralPath $rulesPath | ForEach-Object {
        [pscustomobject]@{
            Name           = $_.PSChildName
            Order          = [int]$_.GetValue('Order', 100)
            Effect         = [string]$_.GetValue('Effect', '')
            Program        = [string]$_.GetValue('Program', '')
            Folders        = @($_.GetValue('Folders', @()) | Where-Object { $_ })
            AllowArgs      = ([int]$_.GetValue('AllowArgs', 1) -eq 1)
            TimeoutSeconds = [int]$_.GetValue('TimeoutSeconds', 0)
        }
    } | Sort-Object Order, { $_.Name.ToLowerInvariant() })

    if ($entries.Count -eq 0) {
        'rules: none'
        exit 0
    }
    foreach ($e in $entries) {
        $folderText = if ($e.Folders.Count) { $e.Folders -join '; ' } else { '(any)' }
        $timeoutText = if ($e.TimeoutSeconds -gt 0) { "$($e.TimeoutSeconds) s" } else { 'default' }
        '{0} [{1}] {2}: {3} | folders: {4} | args: {5} | limit: {6}' -f $e.Order, $e.Effect, $e.Name, $e.Program,
            $folderText, ($(if ($e.AllowArgs) { 'yes' } else { 'no' })), $timeoutText
    }
    exit 0
}

$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Exit-Refused "$Action changes HKLM\$regSubPath and needs an elevated PowerShell (Administrator)"
}

if ($Action -eq 'Enable') {
    $targetMode = if ($Mode) { $Mode } else { 'full-local' }
    if ($targetMode -eq 'disabled') {
        Exit-Refused "Enable cannot use -Mode disabled; use Disable instead"
    }
    if ($Folders.Count -gt 0) {
        Test-ValidFolderList $Folders
    }
    $rootKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey($regSubPath)
    try {
        $rootKey.SetValue('Mode', $targetMode, 'String')
        if ($Folders.Count -gt 0) {
            $rootKey.SetValue('AllowedFolders', [string[]]$Folders, 'MultiString')
        }
        if ($TimeoutSeconds -gt 0) {
            $rootKey.SetValue('DefaultTimeoutSeconds', $TimeoutSeconds, 'DWord')
        }
    } finally {
        $rootKey.Dispose()
    }
    "mode: $targetMode"
    exit 0
}

if ($Action -eq 'Disable') {
    $rootKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey($regSubPath)
    try {
        $rootKey.SetValue('Mode', 'disabled', 'String')
    } finally {
        $rootKey.Dispose()
    }
    'mode: disabled'
    exit 0
}

if ($Action -eq 'SetMode') {
    if (-not $Mode) {
        Exit-Refused 'SetMode requires -Mode disabled|approved-list|rules|full-local'
    }
    $rootKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey($regSubPath)
    try {
        $rootKey.SetValue('Mode', $Mode, 'String')
    } finally {
        $rootKey.Dispose()
    }
    "mode: $Mode"
    exit 0
}

if ($Action -in 'Allow', 'Deny', 'Remove' -and $Name -notmatch '^[a-z0-9][a-z0-9._-]{0,63}$') {
    Exit-Refused '-Name takes lower-case letters, digits, dot, hyphen and underscore, up to 64 characters'
}

if ($Action -eq 'Remove') {
    if (-not (Test-Path -LiteralPath "$rulesPath\$Name")) {
        Exit-Refused "there is no rule '$Name'"
    }
    Remove-Item -LiteralPath "$rulesPath\$Name" -Recurse -Force -Confirm:$false
    "removed: $Name"
    exit 0
}

if ($Action -in 'Allow', 'Deny') {
    if ([string]::IsNullOrWhiteSpace($Program)) {
        Exit-Refused "$Action requires -Program"
    }
    if ($Program -match '[\x00-\x1F\x7F]') {
        Exit-Refused '-Program must not contain NUL or control characters'
    }
    if ($Folders.Count -gt 0) {
        Test-ValidFolderList $Folders
    }
    $effect = $Action.ToLowerInvariant()
    $ruleKey = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey("$regSubPath\Rules\$Name")
    try {
        $ruleKey.SetValue('Effect', $effect, 'String')
        $ruleKey.SetValue('Program', $Program.Trim(), 'String')
        $ruleKey.SetValue('Order', $Order, 'DWord')
        $ruleKey.SetValue('AllowArgs', [int](-not $NoArgs.IsPresent), 'DWord')
        if ($Folders.Count -gt 0) {
            $ruleKey.SetValue('Folders', [string[]]$Folders, 'MultiString')
        } elseif ($null -ne $ruleKey.GetValue('Folders', $null)) {
            $ruleKey.DeleteValue('Folders')
        }
        if ($TimeoutSeconds -gt 0) {
            $ruleKey.SetValue('TimeoutSeconds', $TimeoutSeconds, 'DWord')
        } elseif ($null -ne $ruleKey.GetValue('TimeoutSeconds', $null)) {
            $ruleKey.DeleteValue('TimeoutSeconds')
        }
    } finally {
        $ruleKey.Dispose()
    }
    "${effect}: $Name"
    exit 0
}
