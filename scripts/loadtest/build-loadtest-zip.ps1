#Requires -Version 5.1
<#
.SYNOPSIS
  Packages the portable FileDO multi-target load test harness into a ZIP file.

.DESCRIPTION
  Bundles run-loadtest.ps1, compare-runs.ps1, workload.json, START.cmd,
  COMPARE.cmd, README.txt, pinned target binaries (filedo.exe, filedo_win.exe,
  filedo_commander.exe plus Commander's schemes/ folder when present beside
  filedo_commander.exe), and manifest.json (versions and SHA-256 checksums)
  into a single portable ZIP. Compatible with PowerShell 5.1 and PowerShell 7.

  Default output lands under temp\loadtest\ (never in the repository root).
#>
[CmdletBinding()]
param(
    [string]$Exe = '',
    [string]$WinExe = '',
    [string]$CommanderExe = '',
    [string[]]$Targets = @('all'),
    [string]$OutZip = '',
    [switch]$SkipExe
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)

Add-Type -AssemblyName System.IO.Compression
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'filedo-cli.ps1')

$script:KnownTargets = @('cli', 'win', 'commander')
$script:TargetExeNames = @{
    cli       = 'filedo.exe'
    win       = 'filedo_win.exe'
    commander = 'filedo_commander.exe'
}

function Refuse-Package([string]$Reason) {
    Write-Host "build-loadtest-zip: REFUSED - $Reason" -ForegroundColor Yellow
    exit 2
}

function Get-Sha256Hex([string]$Path) {
    return Get-FileDoSha256 -Path $Path
}

function Get-BinaryPeVersion([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-FileDoPath -Path $Path)) {
        return 'unknown'
    }
    try {
        $vi = Get-FileDoVersionInfo -Path $Path
        if ($vi.ProductVersion) {
            return ($vi.ProductVersion -split '\+')[0].Trim()
        }
        if ($vi.FileVersion) {
            return $vi.FileVersion.Trim()
        }
    } catch { }
    return 'unknown'
}

function Resolve-RequestedTargets([string[]]$RawTargets) {
    $parsed = New-Object System.Collections.Generic.List[string]
    foreach ($entry in @($RawTargets)) {
        if ($null -eq $entry) { continue }
        foreach ($part in ($entry -split ',')) {
            $tok = $part.Trim().ToLowerInvariant()
            if ($tok.Length -eq 0) { continue }
            if ($tok -ne 'all' -and ($script:KnownTargets -notcontains $tok)) {
                Refuse-Package "Unknown target '$tok'. Allowed values: cli, win, commander, all."
            }
            if (-not $parsed.Contains($tok)) {
                $parsed.Add($tok)
            }
        }
    }
    if ($parsed.Count -eq 0) {
        Refuse-Package 'Targets list is empty. Allowed values: cli, win, commander, all.'
    }
    if ($parsed.Contains('all')) {
        return [ordered]@{
            requested = [string[]]@($script:KnownTargets)
            isAll     = $true
        }
    }
    return [ordered]@{
        requested = [string[]]@($parsed.ToArray())
        isAll     = $false
    }
}

function Resolve-DefaultTargetExe([string]$RepoRoot, [string]$TargetName) {
    $exeName = $script:TargetExeNames[$TargetName]
    $binPath = Join-Path $RepoRoot ("dist\bin\" + $exeName)
    if (Test-FileDoPath -Path $binPath) {
        return [System.IO.Path]::GetFullPath($binPath)
    }
    if ($TargetName -eq 'commander') {
        $cmdPath = Join-Path $RepoRoot ("dist\commander\" + $exeName)
        if (Test-FileDoPath -Path $cmdPath) {
            return [System.IO.Path]::GetFullPath($cmdPath)
        }
    }
    return $null
}

$repoRoot = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent
$targetSpec = Resolve-RequestedTargets -RawTargets $Targets

$explicitPaths = @{
    cli       = $Exe
    win       = $WinExe
    commander = $CommanderExe
}
$paramNames = @{
    cli       = '-Exe'
    win       = '-WinExe'
    commander = '-CommanderExe'
}

$resolvedExes = @{}
$bundledTargets = New-Object System.Collections.Generic.List[string]
$skippedTargets = New-Object System.Collections.Generic.List[object]

if (-not $SkipExe) {
    foreach ($tk in $script:KnownTargets) {
        if ($explicitPaths[$tk] -and -not (Test-FileDoPath -Path $explicitPaths[$tk])) {
            Refuse-Package "Specified $($paramNames[$tk]) does not exist: $($explicitPaths[$tk])"
        }
    }

    foreach ($tName in $targetSpec.requested) {
        $path = $null
        if ($explicitPaths[$tName]) {
            $path = [System.IO.Path]::GetFullPath($explicitPaths[$tName])
        } else {
            $path = Resolve-DefaultTargetExe -RepoRoot $repoRoot -TargetName $tName
        }

        if (-not $path) {
            if ($targetSpec.isAll) {
                $skippedTargets.Add([ordered]@{
                    target = $tName
                    reason = "executable not found ($($script:TargetExeNames[$tName]))"
                })
                continue
            }
            Refuse-Package "$($script:TargetExeNames[$tName]) not found for target '$tName'. Pass $($paramNames[$tName]) <path>."
        }

        $resolvedExes[$tName] = $path
        $bundledTargets.Add($tName)
    }

    if ($bundledTargets.Count -eq 0) {
        Refuse-Package 'No target executables found to bundle. Pass -Exe/-WinExe/-CommanderExe or use -SkipExe.'
    }
}

$filedoVersion = 'no-exe'
$cliVersion = 'no-exe'
$filedoWinVersion = 'no-exe'
$commanderVersion = 'no-exe'

if (-not $SkipExe) {
    if ($resolvedExes.ContainsKey('cli')) {
        $cliExe = $resolvedExes['cli']
        $verRaw = & $cliExe version --json 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) {
            Refuse-Package "'$cliExe version --json' failed with exit $LASTEXITCODE"
        }
        $filedoVersion = 'unknown'
        $cliVersion = 'unknown'
        $verLine = ($verRaw -split "`r?`n" | Where-Object { $_.Trim().StartsWith('{') } | Select-Object -Last 1)
        if ($verLine) {
            $verObj = $verLine | ConvertFrom-Json
            if ($verObj.data -and $verObj.data.PSObject.Properties['version'] -and $verObj.data.version) {
                $filedoVersion = [string]$verObj.data.version
            }
            if ($verObj.data -and $verObj.data.PSObject.Properties['cliVersion'] -and $verObj.data.cliVersion) {
                $cliVersion = [string]$verObj.data.cliVersion
            }
        }
        if ($filedoVersion -eq 'unknown') {
            $peVer = Get-BinaryPeVersion -Path $cliExe
            if ($peVer -ne 'unknown') { $filedoVersion = $peVer }
        }
    } else {
        $filedoVersion = 'not-bundled'
        $cliVersion = 'not-bundled'
    }

    if ($resolvedExes.ContainsKey('win')) {
        $filedoWinVersion = Get-BinaryPeVersion -Path $resolvedExes['win']
    } else {
        $filedoWinVersion = 'not-bundled'
    }

    if ($resolvedExes.ContainsKey('commander')) {
        $commanderVersion = Get-BinaryPeVersion -Path $resolvedExes['commander']
    } else {
        $commanderVersion = 'not-bundled'
    }
}

$zipStamp = 'no-exe'
if (-not $SkipExe) {
    if ($resolvedExes.ContainsKey('cli') -and $filedoVersion -ne 'unknown') {
        $zipStamp = $filedoVersion
    } elseif ($resolvedExes.ContainsKey('win') -and $filedoWinVersion -ne 'unknown') {
        $zipStamp = $filedoWinVersion
    } elseif ($resolvedExes.ContainsKey('commander') -and $commanderVersion -ne 'unknown') {
        $zipStamp = $commanderVersion
    } else {
        $zipStamp = (Get-Date).ToUniversalTime().ToString('yyMMddHHmm')
    }
}

if ([string]::IsNullOrWhiteSpace($OutZip)) {
    $outDir = Join-Path $repoRoot 'temp\loadtest'
    New-FileDoDirectory -Path $outDir
    $OutZip = Join-Path $outDir "FileDO-LoadTest-$zipStamp.zip"
} else {
    $parent = Split-Path -Path $OutZip -Parent
    if ($parent) { New-FileDoDirectory -Path $parent }
}
$OutZip = [System.IO.Path]::GetFullPath($OutZip)

$requiredFiles = @(
    'run-loadtest.ps1',
    'compare-runs.ps1',
    'workload.json',
    'START.cmd',
    'COMPARE.cmd',
    'README.txt'
)

$stageDir = Join-Path ([System.IO.Path]::GetTempPath()) ("FileDO_LoadTest_Stage_" + [guid]::NewGuid().ToString('N'))
New-FileDoDirectory -Path $stageDir

try {
    $fileEntries = New-Object System.Collections.Generic.List[object]
    $expectedEntries = New-Object System.Collections.Generic.List[object]

    foreach ($name in $requiredFiles) {
        $src = Join-Path $PSScriptRoot $name
        if (-not (Test-FileDoPath -Path $src)) {
            throw "Missing required harness file: $src"
        }
        $dst = Join-Path $stageDir $name
        Copy-FileDoItem -Source $src -Destination $dst -Replace -Permanent
        $fi = New-Object System.IO.FileInfo($dst)
        $sha = Get-Sha256Hex -Path $dst
        $fileEntries.Add([ordered]@{
            name   = $name
            bytes  = $fi.Length
            sha256 = $sha
        })
        $expectedEntries.Add([ordered]@{ name = $name; bytes = $fi.Length })
    }

    $targetManifest = [ordered]@{}
    $versionMap = @{
        cli       = $filedoVersion
        win       = $filedoWinVersion
        commander = $commanderVersion
    }

    foreach ($tk in $script:KnownTargets) {
        $exeName = $script:TargetExeNames[$tk]
        if (-not $SkipExe -and $resolvedExes.ContainsKey($tk)) {
            $exeSrc = $resolvedExes[$tk]
            $exeDst = Join-Path $stageDir $exeName
            Copy-FileDoItem -Source $exeSrc -Destination $exeDst -Replace -Permanent
            $fi = New-Object System.IO.FileInfo($exeDst)
            $sha = Get-Sha256Hex -Path $exeDst
            $fileEntries.Add([ordered]@{
                name   = $exeName
                bytes  = $fi.Length
                sha256 = $sha
            })
            $expectedEntries.Add([ordered]@{ name = $exeName; bytes = $fi.Length })

            $tInfo = [ordered]@{
                included   = $true
                executable = $exeName
                version    = $versionMap[$tk]
                bytes      = $fi.Length
                sha256     = $sha
            }
            if ($tk -eq 'cli') {
                $tInfo['cliVersion'] = $cliVersion
            }
            if ($tk -eq 'commander') {
                $schemesCount = 0
                $exeDir = Split-Path -Path $exeSrc -Parent
                $schemesSrc = Join-Path $exeDir 'schemes'
                if (Test-FileDoPath -Path $schemesSrc -PathType Container) {
                    $schemesRoot = [System.IO.Path]::GetFullPath($schemesSrc).TrimEnd('\')
                    $schemeFiles = @(Get-FileDoListing -Path $schemesRoot -Recurse | ForEach-Object { [System.IO.FileInfo]::new($_) })
                    foreach ($sf in $schemeFiles) {
                        $rel = $sf.FullName.Substring($schemesRoot.Length).TrimStart('\')
                        $entryName = ('schemes/' + ($rel -replace '\\', '/'))
                        $dstScheme = Join-Path $stageDir ('schemes\' + $rel)
                        $dstSchemeDir = Split-Path -Path $dstScheme -Parent
                        if (-not (Test-FileDoPath -Path $dstSchemeDir)) {
                            New-FileDoDirectory -Path $dstSchemeDir
                        }
                        Copy-FileDoItem -Source $sf.FullName -Destination $dstScheme -Replace -Permanent
                        $sfi = New-Object System.IO.FileInfo($dstScheme)
                        $sSha = Get-Sha256Hex -Path $dstScheme
                        $fileEntries.Add([ordered]@{
                            name   = $entryName
                            bytes  = $sfi.Length
                            sha256 = $sSha
                        })
                        $expectedEntries.Add([ordered]@{ name = $entryName; bytes = $sfi.Length })
                        $schemesCount++
                    }
                }
                $tInfo['schemesCount'] = $schemesCount
            }
            $targetManifest[$tk] = $tInfo
        } else {
            $tInfo = [ordered]@{
                included   = $false
                executable = $exeName
                version    = $versionMap[$tk]
                bytes      = [int64]0
                sha256     = ''
            }
            if ($tk -eq 'cli') {
                $tInfo['cliVersion'] = $cliVersion
            }
            if ($tk -eq 'commander') {
                $tInfo['schemesCount'] = 0
            }
            $targetManifest[$tk] = $tInfo
        }
    }

    $workloadObj = Get-Content -LiteralPath (Join-Path $stageDir 'workload.json') -Raw | ConvertFrom-Json
    $workloadSha = Get-Sha256Hex -Path (Join-Path $stageDir 'workload.json')
    $workloadSchemaVer = if ($null -ne $workloadObj.PSObject.Properties['schemaVersion']) { [int]$workloadObj.schemaVersion } else { 1 }

    $sortedFiles = @($fileEntries.ToArray() | Sort-Object { [string]$_.name })
    $manifest = [ordered]@{
        schemaVersion         = 2
        packageName           = 'FileDO-LoadTest'
        builtAtUtc            = (Get-Date).ToUniversalTime().ToString('o')
        filedoVersion         = $filedoVersion
        filedoCliVersion      = $cliVersion
        filedoWinVersion      = $filedoWinVersion
        commanderVersion      = $commanderVersion
        workloadId            = [string]$workloadObj.workloadId
        workloadSchemaVersion = $workloadSchemaVer
        workloadSha256        = $workloadSha
        includesExe           = (-not $SkipExe)
        requestedTargets      = @($targetSpec.requested)
        bundledTargets        = @($bundledTargets.ToArray())
        skippedTargets        = @($skippedTargets.ToArray())
        targets               = $targetManifest
        files                 = $sortedFiles
    }
    $manifestPath = Join-Path $stageDir 'manifest.json'
    $manifestText = $manifest | ConvertTo-Json -Depth 8
    [System.IO.File]::WriteAllText($manifestPath, $manifestText, $utf8NoBom)
    $manifestBytes = (New-Object System.IO.FileInfo($manifestPath)).Length
    $expectedEntries.Add([ordered]@{ name = 'manifest.json'; bytes = $manifestBytes })

    New-FileDoZip -Source $stageDir -Destination $OutZip

    # Verify ZIP opens cleanly and contains every expected entry with matching byte size.
    $zipEntries = @(Get-FileDoZipEntry -Path $OutZip | Where-Object { -not $_.Name.EndsWith('/') })
    $entryMap = @{}
    foreach ($e in $zipEntries) {
        $entryMap[$e.Name] = $e.Length
    }
        foreach ($exp in $expectedEntries) {
            $reqName = [string]$exp.name
            if (-not $entryMap.ContainsKey($reqName)) {
                throw "ZIP verification failed: missing entry '$reqName'"
            }
            if ([int64]$entryMap[$reqName] -ne [int64]$exp.bytes) {
                throw "ZIP verification failed: size mismatch for '$reqName' (expected $($exp.bytes), got $($entryMap[$reqName]))"
            }
        }
    $verifiedCount = $zipEntries.Count

    $zipInfo = New-Object System.IO.FileInfo($OutZip)
    $targetsSummary = if ($SkipExe) { 'no-exe' } else { ($bundledTargets -join ',') }
    Write-Host ("build-loadtest-zip: PASS ({0}, {1:N0} bytes, {2} entries, targets={3})" -f $OutZip, $zipInfo.Length, $verifiedCount, $targetsSummary) -ForegroundColor Green
    if ($skippedTargets.Count -gt 0) {
        $skipMsg = ($skippedTargets | ForEach-Object { "$($_.target) ($($_.reason))" }) -join '; '
        Write-Host "  Skipped: $skipMsg" -ForegroundColor Yellow
    }
} finally {
    if (Test-FileDoPath -Path $stageDir) {
        Remove-FileDoItem -Path $stageDir -Permanent -IgnoreErrors
    }
}
exit 0
