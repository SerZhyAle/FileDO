#Requires -Version 7.0
<#
.SYNOPSIS
  Writes or verifies packaging/release-binaries.sha256 for the release gate (REL-01 / AUD-68-F1).

.DESCRIPTION
  FileDO keeps compiled executables in dist\bin\ local-only (.gitignore) instead of
  committing ~24 MB of binaries to the public git tree on every release (FILEDO-0271). To keep
  AUD-68-F1 intact - binding a pushed v<stamp> tag to a passing local release.ps1 gate - step 3
  of release.ps1 writes a small SHA-256 manifest of the six freshly built and gated outputs:

    filedo.exe
    filedo_check.exe
    filedo_fill.exe
    filedo_test.exe
    filedo_win.exe
    filedo_commander.exe   (FILEDO-0508)

  and commits that manifest as "Build v<stamp>". The GitHub Actions release workflow then calls
  this script in -Mode Verify on the tagged checkout before building or publishing anything.

  Modes:
    Write   Hash the six files in -BinDir, assert every .exe carries the stamp's PE version, and
            write -ManifestPath (UTF-8 without BOM, LF).
    Format  Same validation and hashing as Write, printing the manifest to stdout without writing.
            Used by release.ps1 -DryRun.
    Verify  Read -ManifestPath and assert it binds -Version and its PE version and lists valid
            64-hex SHA-256 hashes for the exact six files.

  Exit codes (CHECK-VERDICT):
    0 = pass
    1 = defect (version mismatch, malformed or missing manifest, wrong entry set)
    2 = could not verify (missing -BinDir or built files in Write/Format, invalid arguments)
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidateSet('Write', 'Format', 'Verify')]
    [string]$Mode,

    [Parameter(Mandatory)]
    [string]$Version,

    [string]$PeVersion,

    [string]$BinDir = 'dist\bin',

    [string]$ManifestPath = 'packaging\release-binaries.sha256'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

$requiredFiles = @(
    'filedo.exe'
    'filedo_check.exe'
    'filedo_fill.exe'
    'filedo_test.exe'
    'filedo_win.exe'
    'filedo_commander.exe'
)

if ($Version -cnotmatch '^\d{10}$') {
    Write-Host "release-binary-manifest ${Version}: COULD NOT VERIFY (Version must be a 10-digit yyMMddHHmm stamp)" -ForegroundColor Yellow
    exit 2
}
try {
    $when = [datetime]::ParseExact($Version, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture)
} catch {
    Write-Host "release-binary-manifest ${Version}: COULD NOT VERIFY (Version '$Version' is not a real yyMMddHHmm date)" -ForegroundColor Yellow
    exit 2
}

$expectedPe = '{0}.{1}.{2}.{3}' -f ($when.Year % 100), $when.Month, $when.Day, ($when.Hour * 100 + $when.Minute)
if ($PeVersion -and $PeVersion -cne $expectedPe) {
    Write-Host "release-binary-manifest ${Version}: FAIL (PeVersion '$PeVersion' does not match derived '$expectedPe')" -ForegroundColor Red
    exit 1
}

if ($Mode -eq 'Write' -or $Mode -eq 'Format') {
    if (-not (Test-FileDoPath -Path $BinDir -PathType Container)) {
        Write-Host "release-binary-manifest ${Version}: COULD NOT VERIFY (binary folder '$BinDir' does not exist)" -ForegroundColor Yellow
        exit 2
    }

    $missing = @(Get-FileDoMissingPath -Path @($requiredFiles | ForEach-Object { Join-Path $BinDir $_ }) -PathType Leaf | ForEach-Object { Split-Path $_ -Leaf })
    if ($missing.Count -gt 0) {
        Write-Host "release-binary-manifest ${Version}: COULD NOT VERIFY (missing built file(s) in '${BinDir}': $($missing -join ', '))" -ForegroundColor Yellow
        exit 2
    }

    $verProblems = [System.Collections.Generic.List[string]]::new()
    foreach ($name in $requiredFiles) {
        if ($name -notlike '*.exe') { continue }
        $fullPath = Join-Path $BinDir $name
        $actualPe = Get-FileDoFileVersion -Path $fullPath
        if ($actualPe -cne $expectedPe) {
            $verProblems.Add("$name PE FileVersion is '$actualPe', want '$expectedPe'")
        }
    }
    if ($verProblems.Count -gt 0) {
        foreach ($p in $verProblems) { Write-Host "  FAIL  $p" -ForegroundColor Red }
        Write-Host "release-binary-manifest ${Version}: FAIL ($($verProblems.Count) PE version mismatch(es))" -ForegroundColor Red
        exit 1
    }

    $binHashes = Get-FileDoDirSha256Map -Path $BinDir -Upper
    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add('# FileDO release-gate binary manifest (REL-01 / AUD-68-F1)')
    $lines.Add("# Version: $Version")
    $lines.Add("# PE-Version: $expectedPe")
    foreach ($name in $requiredFiles) {
        $fullPath = Join-Path $BinDir $name
        $hash = $binHashes[$name]
        if (-not $hash) { $hash = Get-FileDoSha256 -Path $fullPath -Upper }
        $lines.Add("$hash  $name")
    }

    if ($Mode -eq 'Format') {
        $lines | ForEach-Object { Write-Output $_ }
        exit 0
    }

    $manifestParent = Split-Path -Parent $ManifestPath
    if ($manifestParent -and -not (Test-FileDoPath -Path $manifestParent -PathType Container)) {
        New-FileDoDirectory -Path $manifestParent
    }
    $resolvedPath = [System.IO.Path]::GetFullPath($ManifestPath, (Get-Location).Path)
    $content = ($lines -join "`n") + "`n"
    [System.IO.File]::WriteAllText($resolvedPath, $content, [System.Text.UTF8Encoding]::new($false))
    Write-Host "release-binary-manifest ${Version}: PASS (wrote $($requiredFiles.Count) hashes to $ManifestPath)" -ForegroundColor Green
    exit 0
}

# Mode -eq 'Verify'
if (-not (Test-FileDoPath -Path $ManifestPath -PathType Leaf)) {
    Write-Host "  FAIL  $ManifestPath is missing from the tagged tree - no release gate committed this stamp" -ForegroundColor Red
    Write-Host "release-binary-manifest ${Version}: FAIL (1 problem(s))" -ForegroundColor Red
    exit 1
}

$raw = Get-Content -LiteralPath $ManifestPath -Raw
$problems = [System.Collections.Generic.List[string]]::new()
$foundVersion = $null
$foundPe = $null
$seen = [ordered]@{}
$lineNo = 0

foreach ($line in ($raw -split "`r?`n")) {
    $lineNo++
    $trimmed = $line.Trim()
    if (-not $trimmed) { continue }
    if ($trimmed.StartsWith('#')) {
        if ($trimmed -cmatch '^#\s*Version:\s*(\S+)\s*$') {
            if ($null -ne $foundVersion) { $problems.Add("line ${lineNo}: duplicate '# Version:' header") }
            else { $foundVersion = $Matches[1] }
        } elseif ($trimmed -cmatch '^#\s*PE-Version:\s*(\S+)\s*$') {
            if ($null -ne $foundPe) { $problems.Add("line ${lineNo}: duplicate '# PE-Version:' header") }
            else { $foundPe = $Matches[1] }
        }
        continue
    }
    if ($line -cmatch '^([0-9A-Fa-f]{64})  ([^\s/\\]+)$') {
        $hash = $Matches[1].ToUpperInvariant()
        $file = $Matches[2]
        if ($seen.Contains($file)) {
            $problems.Add("line ${lineNo}: duplicate entry for '$file'")
        } else {
            $seen[$file] = $hash
        }
    } else {
        $problems.Add("line ${lineNo}: malformed hash entry '$trimmed' (expected '<64 hex>  <filename>')")
    }
}

if ($null -eq $foundVersion) {
    $problems.Add("missing '# Version: $Version' header")
} elseif ($foundVersion -cne $Version) {
    $problems.Add("manifest Version is '$foundVersion', want '$Version' - release.ps1's gate did not commit this stamp")
}

if ($null -eq $foundPe) {
    $problems.Add("missing '# PE-Version: $expectedPe' header")
} elseif ($foundPe -cne $expectedPe) {
    $problems.Add("manifest PE-Version is '$foundPe', want '$expectedPe' - release.ps1's gate did not commit this stamp")
}

foreach ($req in $requiredFiles) {
    if (-not $seen.Contains($req)) {
        $problems.Add("missing SHA-256 entry for '$req'")
    }
}
foreach ($extra in $seen.Keys) {
    if ($extra -notin $requiredFiles) {
        $problems.Add("unexpected entry '$extra' in release binary manifest")
    }
}

if ($problems.Count -gt 0) {
    foreach ($p in $problems) { Write-Host "  FAIL  $p" -ForegroundColor Red }
    Write-Host "release-binary-manifest ${Version}: FAIL ($($problems.Count) problem(s))" -ForegroundColor Red
    exit 1
}

Write-Host "release-binary-manifest ${Version}: PASS (manifest binds $Version / PE $expectedPe, $($seen.Count) hashes)" -ForegroundColor Green
exit 0
