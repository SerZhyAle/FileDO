#requires -Version 7.0
<#
.SYNOPSIS
    Self-test for scripts/mcp-scripts.ps1 sandbox options (FILEDO-1999).

.DESCRIPTION
    Parses scripts/mcp-scripts.ps1, verifies the seven sandbox parameters, extracts its helper functions by AST, and
    exercises write, overwrite-cleanup, list formatting, validation refusal, and malformed registry handling strictly
    against an isolated scratch key under HKCU\Software\FileDO\TestMcpScripts_<guid>. Never modifies HKLM. Also runs
    real CLI List and parameter-refusal checks against scripts/mcp-scripts.ps1.

    Exit 0: all checks passed. Exit 1: one or more checks failed.
#>
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repo = Split-Path -Parent $PSScriptRoot
$scriptPath = Join-Path $repo 'scripts\mcp-scripts.ps1'
$script:ran = 0
$script:fails = 0

function Check([string]$Name, [bool]$Ok, [string]$Detail = '') {
    $script:ran++
    if ($Ok) {
        Write-Host "  PASS  $Name"
    } else {
        $script:fails++
        Write-Host "  FAIL  $Name  $Detail" -ForegroundColor Red
    }
}

$tokens = $null
$parseErrors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($scriptPath, [ref]$tokens, [ref]$parseErrors)
Check 'AST parses scripts/mcp-scripts.ps1 cleanly' ($parseErrors.Count -eq 0) (($parseErrors | ForEach-Object { $_.Message }) -join '; ')

$paramNames = @($ast.ParamBlock.Parameters | ForEach-Object { $_.Name.VariablePath.UserPath })
foreach ($p in 'SandboxTier', 'SandboxReadOnly', 'SandboxReadWrite', 'SandboxNet',
    'SandboxMaxMemoryMB', 'SandboxMaxProcesses', 'SandboxCPUPercent') {
    Check "param -$p exists" ($paramNames -contains $p) "found: $($paramNames -join ', ')"
}
$tierParam = $ast.ParamBlock.Parameters | Where-Object { $_.Name.VariablePath.UserPath -eq 'SandboxTier' }
$tierValidate = $tierParam.Attributes | Where-Object { $_ -is [System.Management.Automation.Language.AttributeAst] -and $_.TypeName.Name -eq 'ValidateSet' }
$tierValues = @($tierValidate.PositionalArguments | ForEach-Object { $_.Value })
Check 'SandboxTier ValidateSet includes none, light, strict, vm' (
    ($tierValues -contains 'none') -and ($tierValues -contains 'light') -and ($tierValues -contains 'strict') -and ($tierValues -contains 'vm')
) "found: $($tierValues -join ', ')"

foreach ($fnName in 'Test-McpScriptSandboxPath', 'ConvertTo-McpScriptSandboxPathList',
    'Resolve-McpScriptSandbox', 'Write-McpScriptEntry', 'Format-McpScriptSandbox', 'Format-McpScriptEntry') {
    $fn = $ast.Find({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $fnName }, $true)
    if (-not $fn) { throw "function $fnName not found in $scriptPath" }
    . ([scriptblock]::Create($fn.Extent.Text))
}

$subKey = 'Software\FileDO\TestMcpScripts_' + [guid]::NewGuid().ToString('N').Substring(0, 12)
$sandboxValues = @(
    'SandboxTier', 'SandboxReadOnly', 'SandboxReadWrite', 'SandboxNet',
    'SandboxMaxMemoryMB', 'SandboxMaxProcesses', 'SandboxCPUPercent'
)

try {
    # A. Write & List light
    $sLight = Resolve-McpScriptSandbox -Tier 'light' -ReadOnly @('P:\Docs') -ReadWrite @('C:\Work\out') `
        -MaxMemoryMB 512 -MaxProcesses 8 -CPUPercent 50
    Check 'A1 Resolve light succeeds' ($sLight.Ok -eq $true -and $sLight.Tier -eq 'light') ([string]$sLight['Error'])
    $kLight = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey("$subKey\act-light")
    try {
        Write-McpScriptEntry -Entry $kLight -Project 'P:\WINDOWS\FileDo' -Script 'scripts/check.ps1' `
            -FixedArgs @('a', 'b') -AllowArgs $true -TimeoutSeconds 90 -Sandbox $sLight
        Check 'A2 SandboxTier is String light' ($kLight.GetValueKind('SandboxTier') -eq 'String' -and $kLight.GetValue('SandboxTier') -eq 'light')
        Check 'A3 SandboxReadOnly is MultiString' ($kLight.GetValueKind('SandboxReadOnly') -eq 'MultiString' -and (@($kLight.GetValue('SandboxReadOnly')) -join ';') -eq 'P:\Docs')
        Check 'A4 SandboxReadWrite is MultiString' ($kLight.GetValueKind('SandboxReadWrite') -eq 'MultiString' -and (@($kLight.GetValue('SandboxReadWrite')) -join ';') -eq 'C:\Work\out')
        Check 'A5 SandboxNet is absent for light' ($null -eq $kLight.GetValue('SandboxNet', $null))
        Check 'A6 SandboxMaxMemoryMB is DWord 512' ($kLight.GetValueKind('SandboxMaxMemoryMB') -eq 'DWord' -and $kLight.GetValue('SandboxMaxMemoryMB') -eq 512)
        Check 'A7 SandboxMaxProcesses is DWord 8' ($kLight.GetValueKind('SandboxMaxProcesses') -eq 'DWord' -and $kLight.GetValue('SandboxMaxProcesses') -eq 8)
        Check 'A8 SandboxCPUPercent is DWord 50' ($kLight.GetValueKind('SandboxCPUPercent') -eq 'DWord' -and $kLight.GetValue('SandboxCPUPercent') -eq 50)
        $line = Format-McpScriptEntry $kLight
        $expected = 'sandbox: light (ro: P:\Docs, rw: C:\Work\out, mem: 512 MB, procs: 8, cpu: 50%)'
        Check 'A9 List formats light entry' ($line.Contains($expected)) "got: $line"
    } finally {
        $kLight.Dispose()
    }

    # B. Write & List strict with net, slash normalization, case-insensitive dedup, and UNC path
    $sStrict = Resolve-McpScriptSandbox -Tier 'Strict' `
        -ReadOnly @('P:/Docs/', 'p:\docs', '\\server\share\ro') `
        -ReadWrite @('C:/Work/out', 'c:\WORK\out\') -Net `
        -MaxMemoryMB 1024 -MaxProcesses 4 -CPUPercent 25
    Check 'B1 Resolve strict succeeds with dedup and normalization' (
        $sStrict.Ok -eq $true -and
        $sStrict.Tier -eq 'strict' -and
        $sStrict.Net -eq $true -and
        (@($sStrict.ReadOnly) -join ';') -eq 'P:\Docs;\\server\share\ro' -and
        (@($sStrict.ReadWrite) -join ';') -eq 'C:\Work\out'
    ) "ro=$(@($sStrict.ReadOnly) -join ';') rw=$(@($sStrict.ReadWrite) -join ';') err=$($sStrict['Error'])"
    $kStrict = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey("$subKey\act-strict")
    try {
        Write-McpScriptEntry -Entry $kStrict -Project 'P:\WINDOWS\FileDo' -Script 'scripts/check.ps1' -Sandbox $sStrict
        Check 'B2 SandboxNet is DWord 1' ($kStrict.GetValueKind('SandboxNet') -eq 'DWord' -and $kStrict.GetValue('SandboxNet') -eq 1)
        $line = Format-McpScriptEntry $kStrict
        $expected = 'sandbox: strict (ro: P:\Docs; \\server\share\ro, rw: C:\Work\out, net: on, mem: 1024 MB, procs: 4, cpu: 25%)'
        Check 'B3 List formats strict entry' ($line.Contains($expected)) "got: $line"

        # C. Overwrite cleanup: strict -> light only -> none
        $sLightOnly = Resolve-McpScriptSandbox -Tier 'light'
        Write-McpScriptEntry -Entry $kStrict -Project 'P:\WINDOWS\FileDo' -Script 'scripts/check.ps1' -Sandbox $sLightOnly
        $left = @('SandboxReadOnly', 'SandboxReadWrite', 'SandboxNet', 'SandboxMaxMemoryMB', 'SandboxMaxProcesses', 'SandboxCPUPercent' |
            Where-Object { $null -ne $kStrict.GetValue($_, $null) })
        Check 'C1 Re-allow light only clears all other Sandbox* values' ($left.Count -eq 0 -and $kStrict.GetValue('SandboxTier') -eq 'light') "left: $($left -join ', ')"
        $line = Format-McpScriptEntry $kStrict
        Check 'C2 List shows sandbox: light' ($line.EndsWith('| sandbox: light')) "got: $line"

        $sNone = Resolve-McpScriptSandbox -Tier 'none'
        Write-McpScriptEntry -Entry $kStrict -Project 'P:\WINDOWS\FileDo' -Script 'scripts/check.ps1' -Sandbox $sNone
        $leftAll = @($sandboxValues | Where-Object { $null -ne $kStrict.GetValue($_, $null) })
        Check 'C3 Re-allow none clears all 7 Sandbox* values' ($leftAll.Count -eq 0) "left: $($leftAll -join ', ')"
        $line = Format-McpScriptEntry $kStrict
        Check 'C4 List shows sandbox: none' ($line.EndsWith('| sandbox: none')) "got: $line"
        # C2. Write & List vm
        $sVMDefault = Resolve-McpScriptSandbox -Tier 'vm'
        Check 'C5 Resolve vm default succeeds' ($sVMDefault.Ok -eq $true -and $sVMDefault.Tier -eq 'vm' -and $sVMDefault.Net -eq $false -and $sVMDefault.MaxMemoryMB -eq 0) ([string]$sVMDefault['Error'])
        $sVMFull = Resolve-McpScriptSandbox -Tier 'VM' -ReadOnly @('P:\Docs') -ReadWrite @('C:\Work\out') -Net -MaxMemoryMB 2048
        Check 'C6 Resolve vm full succeeds' ($sVMFull.Ok -eq $true -and $sVMFull.Tier -eq 'vm' -and $sVMFull.Net -eq $true -and $sVMFull.MaxMemoryMB -eq 2048) ([string]$sVMFull['Error'])
        Write-McpScriptEntry -Entry $kStrict -Project 'P:\WINDOWS\FileDo' -Script 'scripts/check.ps1' -Sandbox $sVMFull
        $line = Format-McpScriptEntry $kStrict
        $expectedVM = 'sandbox: vm (ro: P:\Docs, rw: C:\Work\out, net: on, mem: 2048 MB)'
        Check 'C7 List formats vm entry' ($line.Contains($expectedVM)) "got: $line"
    } finally {
        $kStrict.Dispose()
    }

    # D. Refusal matrix
    $badCases = @(
        @{ Name = 'vm with MaxProcesses'; Args = @{ Tier = 'vm'; MaxProcesses = 4 } },
        @{ Name = 'vm with CPUPercent'; Args = @{ Tier = 'vm'; CPUPercent = 50 } },
        @{ Name = 'vm with MaxMemoryMB below 2048'; Args = @{ Tier = 'vm'; MaxMemoryMB = 512 } },
        @{ Name = 'tier tight'; Args = @{ Tier = 'tight' } },
        @{ Name = 'none with ReadOnly'; Args = @{ Tier = 'none'; ReadOnly = @('C:\a') } },
        @{ Name = 'none with ReadWrite'; Args = @{ Tier = 'none'; ReadWrite = @('C:\a') } },
        @{ Name = 'none with Net'; Args = @{ Tier = 'none'; Net = $true } },
        @{ Name = 'none with MaxMemoryMB'; Args = @{ Tier = 'none'; MaxMemoryMB = 64 } },
        @{ Name = 'none with MaxProcesses'; Args = @{ Tier = 'none'; MaxProcesses = 4 } },
        @{ Name = 'none with CPUPercent'; Args = @{ Tier = 'none'; CPUPercent = 25 } },
        @{ Name = 'light with Net'; Args = @{ Tier = 'light'; Net = $true } },
        @{ Name = 'relative path'; Args = @{ Tier = 'light'; ReadOnly = @('work\sub') } },
        @{ Name = 'traversal path'; Args = @{ Tier = 'light'; ReadOnly = @('C:\work\..\other') } },
        @{ Name = 'bare drive'; Args = @{ Tier = 'light'; ReadOnly = @('C:') } },
        @{ Name = 'drive-relative'; Args = @{ Tier = 'light'; ReadWrite = @('C:work') } },
        @{ Name = 'wildcard path'; Args = @{ Tier = 'light'; ReadOnly = @('C:\work\*') } },
        @{ Name = 'raw device \\.\'; Args = @{ Tier = 'light'; ReadOnly = @('\\.\PhysicalDrive0') } },
        @{ Name = 'raw device \??\'; Args = @{ Tier = 'light'; ReadOnly = @('\??\C:\x') } },
        @{ Name = 'raw device \\?\Volume'; Args = @{ Tier = 'light'; ReadOnly = @('\\?\Volume{1}\') } },
        @{ Name = 'NTFS ADS'; Args = @{ Tier = 'light'; ReadWrite = @('C:\work\a:stream') } },
        @{ Name = 'reserved DOS CON'; Args = @{ Tier = 'light'; ReadOnly = @('C:\work\CON\a') } },
        @{ Name = 'reserved DOS nul.txt'; Args = @{ Tier = 'light'; ReadOnly = @('C:\work\nul.txt') } },
        @{ Name = 'incomplete UNC'; Args = @{ Tier = 'light'; ReadOnly = @('\\server') } },
        @{ Name = 'UNC with colon'; Args = @{ Tier = 'light'; ReadOnly = @('\\server\share\a:b') } },
        @{ Name = 'empty path'; Args = @{ Tier = 'light'; ReadOnly = @('   ') } },
        @{ Name = 'control char in path'; Args = @{ Tier = 'light'; ReadOnly = @("C:\work\a`nb") } },
        @{ Name = 'negative MaxMemoryMB'; Args = @{ Tier = 'light'; MaxMemoryMB = -1 } },
        @{ Name = 'negative MaxProcesses'; Args = @{ Tier = 'light'; MaxProcesses = -1 } },
        @{ Name = 'CPUPercent 101'; Args = @{ Tier = 'light'; CPUPercent = 101 } },
        @{ Name = 'negative CPUPercent'; Args = @{ Tier = 'light'; CPUPercent = -1 } }
    )
    foreach ($case in $badCases) {
        $params = $case.Args
        $res = Resolve-McpScriptSandbox @params
        Check "D refuse $($case.Name)" ($res.Ok -eq $false -and [bool]$res['Error']) "got Ok=$($res.Ok)"
    }
    $okExt = Resolve-McpScriptSandbox -Tier 'light' -ReadOnly @('\\?\C:\work\sub')
    Check 'D accept \\?\C:\ extended drive prefix' ($okExt.Ok -eq $true -and $okExt.ReadOnly[0] -eq 'C:\work\sub') "got: $($okExt['Error']) $($okExt.ReadOnly -join ';')"

    # E. Malformed / hand-edited registry values in List
    $kBad = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey("$subKey\act-bad")
    try {
        $kBad.SetValue('Project', 'P:\WINDOWS\FileDo', 'String')
        $kBad.SetValue('Script', 'scripts\check.ps1', 'String')
        $kBad.SetValue('SandboxTier', 1, 'DWord')
        $kBad.SetValue('SandboxReadWrite', 'C:\x', 'String')
        $kBad.SetValue('SandboxMaxMemoryMB', '64', 'String')
        $kBad.SetValue('SandboxNet', 2, 'DWord')
        $kBad.SetValue('SandboxTeir', 'strict', 'String')
        $line = Format-McpScriptEntry $kBad
        Check 'E1 List formats wrong types without throwing' (
            $line.Contains('sandbox: invalid type (DWord)') -and
            $line.Contains('rw: invalid type (String)') -and
            $line.Contains('mem: invalid type (String)') -and
            $line.Contains('net: 2 (invalid)') -and
            $line.Contains('unknown: SandboxTeir')
        ) "got: $line"

        $kBad.DeleteValue('SandboxTier')
        $kBad.DeleteValue('SandboxReadWrite')
        $kBad.DeleteValue('SandboxNet')
        $kBad.DeleteValue('SandboxTeir')
        $kBad.SetValue('SandboxMaxMemoryMB', 512, 'DWord')
        $line = Format-McpScriptEntry $kBad
        Check 'E2 List shows limit without SandboxTier' ($line.EndsWith('| sandbox: none (mem: 512 MB)')) "got: $line"
    } finally {
        $kBad.Dispose()
    }

    # F. Real CLI invocations
    $listOut = @(& pwsh -NoProfile -File $scriptPath List 2>&1)
    $listCode = $LASTEXITCODE
    Check 'F1 CLI List exits 0 and prints switch:' ($listCode -eq 0 -and ($listOut -join "`n") -match '(?m)^switch:') "code=$listCode out=$($listOut -join ' | ')"

    foreach ($cliCase in @(
        @{ Name = 'vm with cpu'; ArgList = @('Allow', '-Name', 't', '-Project', 'P:\WINDOWS\FileDo', '-Script', 'scripts/mcp-scripts.ps1', '-SandboxTier', 'vm', '-SandboxCPUPercent', '50') },
        @{ Name = 'bogus tier'; ArgList = @('Allow', '-Name', 't', '-Project', 'P:\WINDOWS\FileDo', '-Script', 'scripts/mcp-scripts.ps1', '-SandboxTier', 'bogus') },
        @{ Name = 'cpu 101'; ArgList = @('Allow', '-Name', 't', '-Project', 'P:\WINDOWS\FileDo', '-Script', 'scripts/mcp-scripts.ps1', '-SandboxTier', 'light', '-SandboxCPUPercent', '101') },
        @{ Name = 'mem -1'; ArgList = @('Allow', '-Name', 't', '-Project', 'P:\WINDOWS\FileDo', '-Script', 'scripts/mcp-scripts.ps1', '-SandboxTier', 'light', '-SandboxMaxMemoryMB', '-1') },
        @{ Name = 'procs -1'; ArgList = @('Allow', '-Name', 't', '-Project', 'P:\WINDOWS\FileDo', '-Script', 'scripts/mcp-scripts.ps1', '-SandboxTier', 'light', '-SandboxMaxProcesses', '-1') }
    )) {
        $cliArgs = $cliCase.ArgList
        $null = @(& pwsh -NoProfile -File $scriptPath @cliArgs 2>&1)
        $cliCode = $LASTEXITCODE
        Check "F2 CLI refuses $($cliCase.Name) (exit != 0)" ($cliCode -ne 0) "exit=$cliCode"
    }
} finally {
    try {
        [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($subKey, $false)
    } catch { }
}

if ($script:fails -gt 0) {
    Write-Host "test-mcp-scripts: FAIL ($($script:fails)/$($script:ran) failed)"
    exit 1
}
Write-Host "test-mcp-scripts: PASS ($($script:ran) checks)"
exit 0
