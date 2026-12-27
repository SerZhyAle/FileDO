#requires -Version 7.0
<#
.SYNOPSIS
    FileDO's one door to the release ledger writer (RELEASE-LEDGER 0.5; the ledger is dev/releases/).

.DESCRIPTION
    The writer is the canon's harness script releases/release-ledger, shipped in the sza plugin. FileDO has no
    tools/harness.ps1 forwarder (its harness forwarder is scripts/harness.ps1), so this file is the ledger forwarder: it finds the writer the way the canon's own
    forwarder does and hands the call over for this repository (-RepoRoot is added unless the caller names one).
    Everything after it is passed through untouched; the script declares no parameters on purpose, so a declared
    name never swallows a prefix of the writer's own parameters.

        pwsh -NoProfile -File packaging\release-ledger.ps1 show
        pwsh -NoProfile -File packaging\release-ledger.ps1 build -Package filedo -Kind test -Version 2611171800
        pwsh -NoProfile -File packaging\release-ledger.ps1 publish -Key github -Version 2611171800 -State live
        pwsh -NoProfile -File packaging\release-ledger.ps1 probe

    Who calls it: build.ps1 and msix\build-msix.ps1 (verb build, last step of a successful build) and
    release.ps1 (verb publish, at each channel step). A caller that records on the way - a build, a release -
    reports a non-zero exit and goes on: the ledger never fails a build or a release.

    Where the writer is looked up, first hit wins:
      1. $env:SZA_HARNESS_ROOT (a harness directory, for a local canon checkout: <checkout>\tools\harness);
      2. $env:CLAUDE_PLUGIN_ROOT (tools\harness inside the running plugin);
      3. the installed sza plugin versions under the user's Claude plugin cache, newest first, compared as
         versions, the first one that has releases\release-ledger.ps1.

Exit codes: the writer's own (0 done, 1 the ledger could not be read or written, 2 invalid invocation);
2 when the writer cannot be found, with one line saying how to point at it.
#>

$repoRoot = Split-Path -Parent $PSScriptRoot

if ($args.Count -lt 1 -or [string]::IsNullOrWhiteSpace([string]$args[0])) {
    Write-Host 'usage: packaging\release-ledger.ps1 <verb> [writer arguments]   e.g. show | build | publish | confirm | probe | import | history | render'
    exit 2
}

$passThrough = @($args | ForEach-Object { [string]$_ })
$filedoHelper = Join-Path $repoRoot 'scripts\filedo-cli.ps1'
if ([IO.File]::Exists($filedoHelper)) {
    . $filedoHelper
} else {
    function Test-FileDoPath([string]$Path, [string]$PathType = 'Any') { Test-Path -LiteralPath $Path -PathType $PathType }
    function Get-FileDoListing([string]$Path, [string]$Type = 'file') {
        if ($Type -eq 'dir') { Get-ChildItem -LiteralPath $Path -Directory | ForEach-Object FullName }
        else { Get-ChildItem -LiteralPath $Path -File | ForEach-Object FullName }
    }
}

function Get-WriterCandidates {
    if ($env:SZA_HARNESS_ROOT) { Join-Path $env:SZA_HARNESS_ROOT 'releases\release-ledger.ps1' }
    if ($env:CLAUDE_PLUGIN_ROOT) { Join-Path $env:CLAUDE_PLUGIN_ROOT 'tools\harness\releases\release-ledger.ps1' }
    $home_ = if ($env:USERPROFILE) { $env:USERPROFILE } else { $env:HOME }
    if (-not $home_) { return }
    $cache = Join-Path $home_ '.claude\plugins\cache\sza-unified-rules\sza'
    if (-not (Test-FileDoPath -Path $cache)) { return }
    Get-FileDoListing -Path $cache -Type dir |
        ForEach-Object { [IO.DirectoryInfo]$_ } |
        ForEach-Object {
            $v = $null
            [pscustomobject]@{ Dir = $_.FullName; IsVersion = [version]::TryParse($_.Name, [ref]$v); Version = $v }
        } |
        Sort-Object -Property @{ Expression = 'IsVersion'; Descending = $true }, @{ Expression = 'Version'; Descending = $true } |
        ForEach-Object { Join-Path $_.Dir 'tools\harness\releases\release-ledger.ps1' }
}

$writer = $null
foreach ($candidate in @(Get-WriterCandidates)) {
    if (Test-FileDoPath -Path $candidate -PathType Leaf) { $writer = $candidate; break }
}
if (-not $writer) {
    Write-Host 'release-ledger: the writer (tools/harness/releases/release-ledger.ps1) is not in the installed sza plugin; update the plugin, or set SZA_HARNESS_ROOT to <canon checkout>\tools\harness. Nothing was recorded.'
    exit 2
}

if ($passThrough -cnotcontains '-RepoRoot') { $passThrough += @('-RepoRoot', $repoRoot) }
& pwsh -NoProfile -File $writer @passThrough
exit $LASTEXITCODE
