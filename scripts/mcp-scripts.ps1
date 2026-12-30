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
        pwsh -File scripts/mcp-scripts.ps1 Allow -Name filedo.check -Project P:\WINDOWS\FileDo `
            -Script scripts/check.ps1 -SandboxTier strict -SandboxReadOnly P:\Docs `
            -SandboxReadWrite C:\Work\out -SandboxNet -SandboxMaxMemoryMB 512 -SandboxMaxProcesses 8 -SandboxCPUPercent 50
        pwsh -File scripts/mcp-scripts.ps1 Remove -Name filedo.status
        pwsh -File scripts/mcp-scripts.ps1 On | Off

    A script that takes a command of its own is as wide as a shell. Allow refuses the known ones; for any other,
    -FixedArgs must pin what it does.

    Optional sandbox options on Allow write the values read by run_script (FILEDO-1975): SandboxTier, SandboxReadOnly,
    SandboxReadWrite, SandboxNet, SandboxMaxMemoryMB, SandboxMaxProcesses and SandboxCPUPercent. Re-running Allow clears
    any omitted sandbox values on that entry so stale settings cannot remain.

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
    [ValidateRange(1, 3600)][int]$TimeoutSeconds = 120,
    [ValidateSet('none', 'light', 'strict', 'vm')][string]$SandboxTier = 'none',
    [string[]]$SandboxReadOnly = @(),
    [string[]]$SandboxReadWrite = @(),
    [switch]$SandboxNet,
    [ValidateRange(0, [int]::MaxValue)][int]$SandboxMaxMemoryMB = 0,
    [ValidateRange(0, [int]::MaxValue)][int]$SandboxMaxProcesses = 0,
    [ValidateRange(0, 100)][int]$SandboxCPUPercent = 0
)

$ErrorActionPreference = 'Stop'
$key = 'HKLM:\Software\FileDO\McpScripts'

function Exit-Refused([string]$Message) {
    Write-Error "mcp-scripts: $Message" -ErrorAction Continue
    exit 1
}

function Test-McpScriptSandboxPath([string]$Path, [string]$ParamName) {
    if ($null -eq $Path -or $Path -match '[\x00-\x1F\x7F]') {
        throw "$ParamName path must not contain control characters"
    }
    $p = $Path.Trim()
    if ([string]::IsNullOrWhiteSpace($p)) {
        throw "$ParamName path must not be empty"
    }
    $p = $p.Replace('/', '\')

    if ($p.StartsWith('\??\') -or $p.StartsWith('\\.\')) {
        throw "$ParamName raw device path '$Path' is not allowed"
    }
    if ($p.StartsWith('\\?\')) {
        $rest = $p.Substring(4)
        if ($rest -match '^[A-Za-z]:\\') {
            $p = $rest
        } else {
            throw "$ParamName raw device path '$Path' is not allowed"
        }
    }

    if ($p -match '[*?<>|"]') {
        throw "$ParamName path '$Path' contains invalid or wildcard characters"
    }
    if ($p -match '^[A-Za-z]:($|[^\\])') {
        throw "$ParamName drive-relative or bare drive path '$Path' is not allowed"
    }

    $rest = ''
    if ($p.StartsWith('\\')) {
        if ($p -notmatch '^\\\\[^\\]+\\[^\\]+(\\|$)') {
            throw "$ParamName incomplete UNC path '$Path'"
        }
        if ($p.Contains(':')) {
            throw "$ParamName colon is not allowed in UNC path '$Path'"
        }
        if ($p -match '^\\\\[^\\]+\\[^\\]+\\(.*)$') {
            $rest = $Matches[1]
        }
    } elseif ($p -match '^[A-Za-z]:\\') {
        if ($p.Substring(2).Contains(':')) {
            throw "$ParamName alternate data stream path '$Path' is not allowed"
        }
        $rest = $p.Substring(3)
    } else {
        throw "$ParamName path '$Path' must be a full Windows path"
    }

    if ($p -match '(^|\\)\.\.(\\|$)') {
        throw "$ParamName path '$Path' must not contain '..'"
    }

    $reserved = @(
        'CON', 'PRN', 'AUX', 'NUL',
        'COM1', 'COM2', 'COM3', 'COM4', 'COM5', 'COM6', 'COM7', 'COM8', 'COM9',
        'LPT1', 'LPT2', 'LPT3', 'LPT4', 'LPT5', 'LPT6', 'LPT7', 'LPT8', 'LPT9'
    )
    foreach ($seg in ($rest -split '\\')) {
        if (-not $seg) { continue }
        $trimmed = $seg.TrimEnd(' ', '.')
        if (-not $trimmed) { continue }
        $base = ($trimmed -split '\.', 2)[0].ToUpperInvariant()
        if ($reserved -contains $base) {
            throw "$ParamName reserved DOS device name in path '$Path'"
        }
    }

    $clean = [IO.Path]::GetFullPath($p)
    if ($clean.Length -gt 3 -and $clean.EndsWith('\')) {
        $clean = $clean.TrimEnd('\')
    }
    if ($clean.StartsWith('\??\') -or $clean.StartsWith('\\.\') -or $clean.StartsWith('\\?\')) {
        throw "$ParamName raw device path '$Path' is not allowed"
    }
    return $clean
}

function ConvertTo-McpScriptSandboxPathList([string[]]$Paths, [string]$ParamName) {
    $out = [System.Collections.Generic.List[string]]::new()
    $seen = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($raw in $Paths) {
        $canon = Test-McpScriptSandboxPath -Path $raw -ParamName $ParamName
        if ($seen.Add($canon)) {
            $out.Add($canon)
        }
    }
    return ,$out.ToArray()
}

function Resolve-McpScriptSandbox {
    param(
        [string]$Tier = 'none',
        [string[]]$ReadOnly = @(),
        [string[]]$ReadWrite = @(),
        [switch]$Net,
        [int]$MaxMemoryMB = 0,
        [int]$MaxProcesses = 0,
        [int]$CPUPercent = 0
    )
    $t = if ($null -eq $Tier) { '' } else { $Tier.Trim().ToLowerInvariant() }
    if ($t -eq '') { $t = 'none' }
    if ($t -notin 'none', 'light', 'strict', 'vm') {
        return @{ Ok = $false; Error = "unknown sandbox tier '$Tier'; use none, light, strict or vm" }
    }
    if ($MaxMemoryMB -lt 0) {
        return @{ Ok = $false; Error = "-SandboxMaxMemoryMB must not be negative ($MaxMemoryMB)" }
    }
    if ($MaxProcesses -lt 0) {
        return @{ Ok = $false; Error = "-SandboxMaxProcesses must not be negative ($MaxProcesses)" }
    }
    if ($CPUPercent -lt 0 -or $CPUPercent -gt 100) {
        return @{ Ok = $false; Error = "-SandboxCPUPercent must be between 0 and 100 ($CPUPercent)" }
    }

    $roCount = if ($null -eq $ReadOnly) { 0 } else { @($ReadOnly).Count }
    $rwCount = if ($null -eq $ReadWrite) { 0 } else { @($ReadWrite).Count }

    if ($t -eq 'none') {
        if ($roCount -gt 0 -or $rwCount -gt 0) {
            return @{ Ok = $false; Error = '-SandboxReadOnly and -SandboxReadWrite require -SandboxTier light, strict or vm' }
        }
        if ($Net) {
            return @{ Ok = $false; Error = '-SandboxNet requires -SandboxTier strict or vm' }
        }
        if ($MaxMemoryMB -gt 0 -or $MaxProcesses -gt 0 -or $CPUPercent -gt 0) {
            return @{ Ok = $false; Error = 'sandbox resource limits require -SandboxTier light, strict or vm' }
        }
        return @{
            Ok = $true
            Tier = 'none'
            ReadOnly = [string[]]@()
            ReadWrite = [string[]]@()
            Net = $false
            MaxMemoryMB = 0
            MaxProcesses = 0
            CPUPercent = 0
        }
    }

    if ($t -eq 'vm') {
        if ($MaxProcesses -gt 0) {
            return @{ Ok = $false; Error = '-SandboxMaxProcesses is not supported with -SandboxTier vm' }
        }
        if ($CPUPercent -gt 0) {
            return @{ Ok = $false; Error = '-SandboxCPUPercent is not supported with -SandboxTier vm' }
        }
        if ($MaxMemoryMB -gt 0 -and $MaxMemoryMB -lt 2048) {
            return @{ Ok = $false; Error = "-SandboxMaxMemoryMB for -SandboxTier vm must be at least 2048 ($MaxMemoryMB)" }
        }
    }

    if ($Net -and $t -notin 'strict', 'vm') {
        return @{ Ok = $false; Error = '-SandboxNet is only supported with -SandboxTier strict or vm' }
    }

    try {
        $roCanon = ConvertTo-McpScriptSandboxPathList -Paths $ReadOnly -ParamName '-SandboxReadOnly'
        $rwCanon = ConvertTo-McpScriptSandboxPathList -Paths $ReadWrite -ParamName '-SandboxReadWrite'
    } catch {
        return @{ Ok = $false; Error = $_.Exception.Message }
    }

    return @{
        Ok = $true
        Tier = $t
        ReadOnly = $roCanon
        ReadWrite = $rwCanon
        Net = [bool]$Net
        MaxMemoryMB = $MaxMemoryMB
        MaxProcesses = $MaxProcesses
        CPUPercent = $CPUPercent
    }
}

function Write-McpScriptEntry {
    param(
        [Parameter(Mandatory)][Microsoft.Win32.RegistryKey]$Entry,
        [Parameter(Mandatory)][string]$Project,
        [Parameter(Mandatory)][string]$Script,
        [string[]]$FixedArgs = @(),
        [bool]$AllowArgs = $false,
        [int]$TimeoutSeconds = 120,
        [hashtable]$Sandbox = $null
    )
    $Entry.SetValue('Project', $Project, 'String')
    $Entry.SetValue('Script', $Script.Replace('/', '\'), 'String')
    $Entry.SetValue('Args', [string[]]$FixedArgs, 'MultiString')
    $Entry.SetValue('AllowArgs', [int]$AllowArgs, 'DWord')
    $Entry.SetValue('TimeoutSeconds', $TimeoutSeconds, 'DWord')

    foreach ($v in 'SandboxTier', 'SandboxReadOnly', 'SandboxReadWrite', 'SandboxNet',
        'SandboxMaxMemoryMB', 'SandboxMaxProcesses', 'SandboxCPUPercent') {
        $Entry.DeleteValue($v, $false)
    }

    if ($null -ne $Sandbox -and $Sandbox.Tier -in 'light', 'strict', 'vm') {
        $Entry.SetValue('SandboxTier', [string]$Sandbox.Tier, 'String')
        if (@($Sandbox.ReadOnly).Count -gt 0) {
            $Entry.SetValue('SandboxReadOnly', [string[]]$Sandbox.ReadOnly, 'MultiString')
        }
        if (@($Sandbox.ReadWrite).Count -gt 0) {
            $Entry.SetValue('SandboxReadWrite', [string[]]$Sandbox.ReadWrite, 'MultiString')
        }
        if ($Sandbox.Net) {
            $Entry.SetValue('SandboxNet', 1, 'DWord')
        }
        if ($Sandbox.MaxMemoryMB -gt 0) {
            $Entry.SetValue('SandboxMaxMemoryMB', [int]$Sandbox.MaxMemoryMB, 'DWord')
        }
        if ($Sandbox.MaxProcesses -gt 0) {
            $Entry.SetValue('SandboxMaxProcesses', [int]$Sandbox.MaxProcesses, 'DWord')
        }
        if ($Sandbox.CPUPercent -gt 0) {
            $Entry.SetValue('SandboxCPUPercent', [int]$Sandbox.CPUPercent, 'DWord')
        }
    }
}

function Format-McpScriptSandbox([Microsoft.Win32.RegistryKey]$Entry) {
    $known = @(
        'SandboxTier', 'SandboxReadOnly', 'SandboxReadWrite', 'SandboxNet',
        'SandboxMaxMemoryMB', 'SandboxMaxProcesses', 'SandboxCPUPercent'
    )
    $names = @($Entry.GetValueNames())
    $byLower = @{}
    foreach ($n in $names) {
        $byLower[$n.ToLowerInvariant()] = $n
    }
    $readOpts = [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames

    $tierText = $null
    $details = [System.Collections.Generic.List[string]]::new()

    if ($byLower.ContainsKey('sandboxtier')) {
        $actual = $byLower['sandboxtier']
        $kind = $Entry.GetValueKind($actual)
        if ($kind -in 'String', 'ExpandString') {
            $val = [string]$Entry.GetValue($actual, '', $readOpts)
            $trimmed = $val.Trim().ToLowerInvariant()
            $tierText = if ($trimmed) { $trimmed } else { '(empty)' }
        } else {
            $tierText = "invalid type ($kind)"
        }
    }

    foreach ($listSpec in @(
        @{ Name = 'SandboxReadOnly'; Label = 'ro' },
        @{ Name = 'SandboxReadWrite'; Label = 'rw' }
    )) {
        $lk = $listSpec.Name.ToLowerInvariant()
        if (-not $byLower.ContainsKey($lk)) { continue }
        $actual = $byLower[$lk]
        $kind = $Entry.GetValueKind($actual)
        if ($kind -eq 'MultiString') {
            $items = @($Entry.GetValue($actual, @(), $readOpts) | Where-Object { $null -ne $_ -and $_ -ne '' })
            if ($items.Count -gt 0) {
                $details.Add("$($listSpec.Label): $($items -join '; ')")
            } else {
                $details.Add("$($listSpec.Label): (empty)")
            }
        } else {
            $details.Add("$($listSpec.Label): invalid type ($kind)")
        }
    }

    if ($byLower.ContainsKey('sandboxnet')) {
        $actual = $byLower['sandboxnet']
        $kind = $Entry.GetValueKind($actual)
        if ($kind -eq 'DWord' -or $kind -eq 'QWord') {
            $rawVal = $Entry.GetValue($actual, 0, $readOpts)
            $u = if ($kind -eq 'DWord') { [uint32]([int64]$rawVal -band 0xFFFFFFFFL) } else { [uint64]$rawVal }
            if ($u -eq 1) {
                $details.Add('net: on')
            } elseif ($u -eq 0) {
                $details.Add('net: off')
            } else {
                $details.Add("net: $u (invalid)")
            }
        } else {
            $details.Add("net: invalid type ($kind)")
        }
    }

    foreach ($numSpec in @(
        @{ Name = 'SandboxMaxMemoryMB'; Label = 'mem'; Suffix = ' MB'; Max = $null },
        @{ Name = 'SandboxMaxProcesses'; Label = 'procs'; Suffix = ''; Max = $null },
        @{ Name = 'SandboxCPUPercent'; Label = 'cpu'; Suffix = '%'; Max = 100 }
    )) {
        $lk = $numSpec.Name.ToLowerInvariant()
        if (-not $byLower.ContainsKey($lk)) { continue }
        $actual = $byLower[$lk]
        $kind = $Entry.GetValueKind($actual)
        if ($kind -eq 'DWord' -or $kind -eq 'QWord') {
            $rawVal = $Entry.GetValue($actual, 0, $readOpts)
            $u = if ($kind -eq 'DWord') { [uint32]([int64]$rawVal -band 0xFFFFFFFFL) } else { [uint64]$rawVal }
            $text = "$($numSpec.Label): $u$($numSpec.Suffix)"
            if ($null -ne $numSpec.Max -and $u -gt $numSpec.Max) {
                $text += ' (invalid)'
            }
            $details.Add($text)
        } else {
            $details.Add("$($numSpec.Label): invalid type ($kind)")
        }
    }

    $unknown = @($names | Where-Object {
        $_.StartsWith('Sandbox', [StringComparison]::OrdinalIgnoreCase) -and $known -notcontains $_
    } | Sort-Object)
    if ($unknown.Count -gt 0) {
        $details.Add("unknown: $($unknown -join '; ')")
    }

    if ($null -eq $tierText -and $details.Count -eq 0) {
        return 'none'
    }
    $head = if ($null -eq $tierText) { 'none' } else { $tierText }
    if ($details.Count -eq 0) {
        return $head
    }
    return "$head ($($details -join ', '))"
}

function Format-McpScriptEntry([Microsoft.Win32.RegistryKey]$Entry) {
    $entryName = if ($Entry.PSObject.Properties['PSChildName'] -and $Entry.PSChildName) {
        [string]$Entry.PSChildName
    } else {
        Split-Path -Leaf $Entry.Name
    }
    $argsList = @($Entry.GetValue('Args', @()))
    $allowText = if ($Entry.GetValue('AllowArgs', 0) -eq 1) { 'yes' } else { 'no' }
    $sandboxText = Format-McpScriptSandbox $Entry
    return '{0}: {1} | {2} {3} | caller arguments: {4} | limit {5} s | sandbox: {6}' -f $entryName,
        $Entry.GetValue('Project'), $Entry.GetValue('Script'), ($argsList -join ' '),
        $allowText, $Entry.GetValue('TimeoutSeconds', 120), $sandboxText
}

if ($Action -eq 'List') {
    if (-not (Test-Path -LiteralPath $key)) { 'switch: off'; 'actions: none'; exit 0 }
    $on = (Get-Item -LiteralPath $key).GetValue('Enabled', 0) -eq 1
    "switch: $($on ? 'on' : 'off')"
    foreach ($entry in Get-ChildItem -LiteralPath $key) {
        Format-McpScriptEntry $entry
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
    $sandbox = Resolve-McpScriptSandbox -Tier $SandboxTier -ReadOnly $SandboxReadOnly -ReadWrite $SandboxReadWrite `
        -Net:$SandboxNet -MaxMemoryMB $SandboxMaxMemoryMB -MaxProcesses $SandboxMaxProcesses -CPUPercent $SandboxCPUPercent
    if (-not $sandbox.Ok) {
        Exit-Refused $sandbox.Error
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
    Write-McpScriptEntry -Entry $entry -Project $Project -Script $Script -FixedArgs $FixedArgs `
        -AllowArgs ([bool]$AllowArgs.IsPresent) -TimeoutSeconds $TimeoutSeconds -Sandbox $sandbox
} finally {
    $entry.Dispose()
}
"allowed: $Name"
exit 0
