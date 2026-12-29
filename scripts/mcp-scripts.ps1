#requires -Version 7.0
<#
.SYNOPSIS
    The owner's list of project scripts that the FileDO MCP function run_script may start, and its switch.

.DESCRIPTION
    An agent without a working shell can start only what is on this list, by its action name (FILEDO-1905). The list is
    under HKEY_LOCAL_MACHINE\Software\FileDO\McpScripts, so every change needs an elevated PowerShell. The switch is off
    until the owner turns it on. FileDO only reads this key. Agents: never run On, Off, Allow or Remove without the
    owner's word.

        pwsh -File scripts/mcp-scripts.ps1                                    show the switch and the list
        pwsh -File scripts/mcp-scripts.ps1 Allow -Name filedo.status -Project P:\WINDOWS\FileDo `
            -Script scripts/harness.ps1 -FixedArgs spec_catalog/update -AllowArgs
        pwsh -File scripts/mcp-scripts.ps1 Remove -Name filedo.status
        pwsh -File scripts/mcp-scripts.ps1 On | Off

    A script that takes a command of its own is as wide as a shell. Allow refuses the known ones; for any other,
    -FixedArgs must pin what it does.

    A running MCP session applies a change at its next call; its function list shows it after a restart.

    Exit 0: done. Exit 1: refused or failed.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)][ValidateSet('List', 'Allow', 'Remove', 'On', 'Off')][string]$Action = 'List',
    [string]$Name,
    [string]$Project,
    [string]$Script,
    [string[]]$FixedArgs = @(),
    [switch]$AllowArgs,
    [ValidateRange(1, 3600)][int]$TimeoutSeconds = 120
)

$ErrorActionPreference = 'Stop'
$key = 'HKLM:\Software\FileDO\McpScripts'

function Exit-Refused([string]$Message) {
    Write-Error "mcp-scripts: $Message" -ErrorAction Continue
    exit 1
}

if ($Action -eq 'List') {
    if (-not (Test-Path -LiteralPath $key)) { 'switch: off'; 'actions: none'; exit 0 }
    $on = (Get-Item -LiteralPath $key).GetValue('Enabled', 0) -eq 1
    "switch: $($on ? 'on' : 'off')"
    foreach ($entry in Get-ChildItem -LiteralPath $key) {
        '{0}: {1} | {2} {3} | caller arguments: {4} | limit {5} s' -f $entry.PSChildName, $entry.GetValue('Project'),
            $entry.GetValue('Script'), ($entry.GetValue('Args', @()) -join ' '),
            ($entry.GetValue('AllowArgs', 0) -eq 1 ? 'yes' : 'no'), $entry.GetValue('TimeoutSeconds', 120)
    }
    exit 0
}

$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Exit-Refused "$Action changes the owner's list and needs an elevated PowerShell"
}
if ($Action -in 'Allow', 'Remove' -and $Name -notmatch '^[a-z0-9][a-z0-9._-]{0,63}$') {
    Exit-Refused '-Name takes lower-case letters, digits, dot, hyphen and underscore, up to 64 characters'
}

if ($Action -eq 'Remove') {
    if (-not (Test-Path -LiteralPath "$key\$Name")) { Exit-Refused "there is no action '$Name'" }
    Remove-Item -LiteralPath "$key\$Name" -Recurse -Force -Confirm:$false
    "removed: $Name"
    exit 0
}

if ($Action -eq 'Allow') {
    if (-not [IO.Path]::IsPathFullyQualified("$Project") -or [IO.Path]::IsPathRooted("$Script") -or "$Script" -match '(^|[\\/])\.\.([\\/]|$)') {
        Exit-Refused '-Project is a full folder path and -Script a path below it'
    }
    if ($Script -notlike '*.ps1' -or -not (Test-Path -LiteralPath (Join-Path $Project $Script) -PathType Leaf)) {
        Exit-Refused "there is no .ps1 file '$Script' in '$Project'"
    }
    # These publish, or run any command they are given (plan-tick runs the Check command written in a plan).
    $never = '(^|[\\/])(release|plan-tick|long-run|run-spec-queue|windows-host|windows-stage|android-device|mcp-scripts)(\.ps1)?$'
    if (@($Script) + $FixedArgs | Where-Object { $_ -match $never }) {
        Exit-Refused 'this script publishes or takes a command of its own; it is never on the list'
    }
    if ((Split-Path $Script -Leaf) -eq 'harness.ps1' -and $FixedArgs.Count -eq 0) {
        Exit-Refused 'harness.ps1 starts any canon script; name the one meant in -FixedArgs'
    }
}

[void][Microsoft.Win32.Registry]::LocalMachine.CreateSubKey('Software\FileDO\McpScripts')
if ($Action -in 'On', 'Off') {
    Set-ItemProperty -LiteralPath $key -Name Enabled -Type DWord -Value ($Action -eq 'On' ? 1 : 0)
    "switch: $($Action.ToLowerInvariant())"
    exit 0
}

$entry = [Microsoft.Win32.Registry]::LocalMachine.CreateSubKey("Software\FileDO\McpScripts\$Name")
try {
    $entry.SetValue('Project', $Project, 'String')
    $entry.SetValue('Script', $Script.Replace('/', '\'), 'String')
    $entry.SetValue('Args', [string[]]$FixedArgs, 'MultiString')
    $entry.SetValue('AllowArgs', [int]$AllowArgs.IsPresent, 'DWord')
    $entry.SetValue('TimeoutSeconds', $TimeoutSeconds, 'DWord')
} finally {
    $entry.Dispose()
}
"allowed: $Name"
exit 0
