#Requires -Version 7.0
<#
.SYNOPSIS
    Imports the catalog glyphs the shell draws, or checks that the vendored copies still match.

.DESCRIPTION
    The iconography catalog (contracts ICON-SET / ICON-RENDER / ICON-EXTERNAL) is the source of truth.
    FileDO vendors only the glyph files it draws, plus the shared palette its state colours are held
    to, into assets/glyphs/ with the SHA-256 of every file in assets/glyphs/PROVENANCE.txt. The shell
    embeds that folder and refuses to draw a byte whose hash does not match (filedo_wpf/GlyphProvenance.vb).
    Never hand-edit the folder - re-run this script.

    Without -Check the script re-imports the declared glyphs and palette.json and rewrites
    PROVENANCE.txt. It refuses when the catalog's ICON-SET MAJOR differs from the one recorded: a
    MAJOR is a changed shape or a changed name (the contract's section 5), which a person re-maps
    before it ships - never a copy.

    With -Check it writes nothing and compares the vendored files against the CATALOG, not against
    the local provenance record, so a glyph redrawn in the catalog is drift even while every local
    hash still matches. It also reports a meaning the shell is still waiting for (GlyphRef.Waiting
    in filedo_wpf) once the catalog has a glyph for it, because that is the day the rail row can
    move to the vocabulary.

    The catalog root: -CatalogRoot, then SZA_CONTRACTS_ROOT in the process, then the same variable
    at user scope. AGENTS.md names the location; this script never carries a literal path to it.

.NOTES
    Exit codes (CHECK-VERDICT):
      0 - -Check: every vendored file matches the catalog; import: the import completed.
      1 - -Check: drift - a vendored file differs from the catalog, is missing, is not declared, a
          provenance record disagrees, or a waiting meaning has landed; import: refused (MAJOR).
      2 - could not verify / could not import: no catalog root, or the catalog is unreachable or
          lacks a declared glyph.
#>
[CmdletBinding()]
param(
    [string]$CatalogRoot = '',
    [switch]$Check
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

# An unexpected terminating error must not surface as exit 1, which reads as drift.
trap {
    Write-Host "  $($_.Exception.Message)"
    Write-Host 'sync-icon-glyphs: COULD NOT VERIFY (the script failed)'
    exit 2
}

# The declared subset: every vocabulary id the shell and Sza.UiKit chrome draw.
# The catalog remains the source of truth; mapping a new meaning means adding it here as well, and
# the shell's self-test fails on an id it draws that is not vendored.
$glyphIds = @(
    'action.add', 'action.archive', 'action.auto-mount', 'action.autostart', 'action.cancel', 'action.change-password', 'action.choose-file',
    'action.choose-folder',
    'action.clear-all', 'action.clear-input', 'action.compact',
    'action.compare', 'action.copy', 'action.confirm', 'action.create-disk',
    'action.delete', 'action.email', 'action.export', 'action.fill-space', 'action.find-duplicates', 'action.format', 'action.grow',
    'action.image-to-file', 'action.install', 'action.mount-disk', 'action.paste', 'action.recover-drive', 'action.redo', 'action.refresh', 'action.remember-name',
    'action.remove', 'action.reset', 'action.run', 'action.save',
    'action.seal', 'action.search', 'action.secure', 'action.share', 'action.sort', 'action.unarchive', 'action.undo', 'action.unmount-disk', 'action.unsecure', 'action.verify',
    'action.wipe',
    'action.autoplay-disable', 'action.create-shortcut', 'action.retry', 'action.skip',
    'app.command-line', 'app.help', 'app.info', 'app.settings', 'app.tour', 'content.disk-container', 'content.folder',
    'content.history', 'content.partition-disk', 'content.secret-file',
    'feature.capacity-test', 'feature.raw-probe', 'feature.speed-test',
    'nav.back', 'nav.close', 'nav.collapse', 'nav.dropdown', 'nav.exit', 'nav.expand', 'nav.forward', 'nav.go-to', 'nav.menu', 'nav.more', 'nav.open-external',
    'status.error', 'status.locked', 'status.not-proven', 'status.ok', 'status.stopped', 'status.unknown', 'status.warning',
    'system.storage', 'view.grid', 'view.table',
    # Commander's Settings tree: one distinct picture per page (FILEDO-0574).
    'action.favorite', 'action.import', 'app.colour', 'app.gestures', 'app.shortcuts', 'app.theme',
    'content.apps', 'source.network-folder', 'system.split-screen', 'view.list',
    # Commander's button bars: every built-in bar button is an icon with a tooltip (FILEDO-0576).
    'action.convert-layout', 'action.create-folder', 'action.filter', 'action.move', 'app.schedule',
    'action.send-to', 'action.swap', 'action.sync',
    'content.document', 'content.image', 'content.time', 'media.zoom-in', 'source.camera-photos', 'system.ethernet',
    # Commander's own window buttons in the title row (FILEDO-1082).
    'media.exit-fullscreen', 'media.fullscreen', 'nav.maximize', 'nav.minimize', 'nav.restore',
    'view.always-on-top', 'view.always-on-top--off',
    # Commander's main, group, and dynamic/context menu icons (FILEDO-1596).
    'action.cut', 'action.rename', 'action.edit', 'action.print', 'action.select-all', 'action.deselect-all',
    'action.pin', 'action.translate', 'action.reveal', 'action.compress', 'action.crop', 'action.fix-case',
    'action.convert', 'action.adjust', 'action.unhide', 'action.create-note', 'action.extract-text',
    'action.find-replace', 'action.text-settings', 'action.upload',
    'content.note', 'content.checklist', 'content.free-space', 'content.devices', 'content.chart', 'content.diagnostic-logs',
    'device.computer', 'device.phone',
    'media.play', 'media.record', 'media.slideshow', 'media.picture-in-picture',
    'app.language', 'app.developer', 'app.shortcut-overview', 'app.behavior',
    'system.screenshot', 'system.screen-record', 'system.calendar', 'system.assistant', 'system.local-network', 'system.hardware',
    'feature.clipboard-history', 'feature.keep-awake', 'feature.symbols', 'feature.publishing',
    'feature.transfer-queue', 'feature.live-broadcast', 'feature.remote-admin', 'feature.selection-menu',
    'view.compact', 'view.as-text', 'view.fit-screen',
    'nav.scroll-top', 'nav.contents', 'nav.page-up', 'nav.page-down',
    'source.recent', 'source.local', 'source.removable', 'source.favorites', 'source.hidden', 'source.exchange-server'
)
$dataFiles = @('palette.json')

# Provisional drawings (ICON-SET 0.30 section 15): meanings the vocabulary had no record for, drawn
# to the catalog's style by FileDO, shipped here, and proposed in the same change. The master file
# lives in assets/glyph-sources/ and is copied beside the vendored set; the check pins it to that
# source, not to the catalog, until the owner folds the record in and the id moves to $glyphIds.
# None is open: ICON-SET 0.31 recorded the first three (action.autoplay-disable,
# action.create-shortcut, action.skip) and 0.39 recorded action.unarchive (FILEDO-0248). A new one
# adds its id here and names its proposal file below.
$provisionalIds = @()
$provisionalProposal = ''
$provisionalSources = Join-Path $PSScriptRoot 'glyph-sources'

$subject = 'sync-icon-glyphs'

function Stop-Verdict([int]$Code, [string]$Word, [string[]]$Lines = @()) {
    foreach ($l in $Lines) { Write-Host "  $l" }
    Write-Host "${subject}: $Word"
    exit $Code
}

function Get-Sha256([string]$Path) {
    Get-FileDoSha256 -Path $Path
}

if (-not $CatalogRoot) { $CatalogRoot = $env:SZA_CONTRACTS_ROOT }
if (-not $CatalogRoot) { $CatalogRoot = [Environment]::GetEnvironmentVariable('SZA_CONTRACTS_ROOT', 'User') }
if (-not $CatalogRoot) {
    Stop-Verdict 2 'COULD NOT VERIFY' @('no catalog root: pass -CatalogRoot or set SZA_CONTRACTS_ROOT (AGENTS.md names the location)')
}

$iconography = Join-Path $CatalogRoot 'iconography'
$sourceGlyphs = Join-Path $iconography 'glyphs'
$sourceVocabulary = Join-Path $iconography 'vocabulary.jsonl'
$sourceReadme = Join-Path $iconography 'README.md'
$unreachable = @(Get-FileDoMissingPath -Path $sourceGlyphs, $sourceVocabulary, $sourceReadme)
if ($unreachable.Count) {
    Stop-Verdict 2 'COULD NOT VERIFY' @("the iconography catalog is unreachable: '$($unreachable[0])' was not found")
}
$catalogFiles = [ordered]@{}
foreach ($id in $glyphIds) { $catalogFiles[(Join-Path $sourceGlyphs ($id + '.svg'))] = $id }
foreach ($name in $dataFiles) { $catalogFiles[(Join-Path $iconography $name)] = $name }
$missingInCatalog = @(Get-FileDoMissingPath -Path @($catalogFiles.Keys) | ForEach-Object { $catalogFiles[$_] })
if ($missingInCatalog.Count -gt 0) {
    Stop-Verdict 2 'COULD NOT VERIFY' @($missingInCatalog | ForEach-Object { "declared file '$_' is missing from the catalog" })
}

# "ICON-SET 0.13; ICON-RENDER 0.11; ICON-EXTERNAL 0.9", read from the contract blocks.
$contractVersions = [System.Collections.Generic.List[string]]::new()
$pendingId = $null
foreach ($line in Get-Content -LiteralPath $sourceReadme) {
    if ($line -match '^id:\s*(\S+)') { $pendingId = $Matches[1] }
    elseif ($line -match '^version:\s*(\S+)' -and $pendingId) { $contractVersions.Add("$pendingId $($Matches[1])"); $pendingId = $null }
}
$versionsText = $contractVersions -join '; '
$iconSetVersion = ($contractVersions | Where-Object { $_ -like 'ICON-SET *' } | Select-Object -First 1) -replace '^ICON-SET ', ''
if (-not $iconSetVersion) { Stop-Verdict 2 'COULD NOT VERIFY' @('the catalog README carries no ICON-SET version block') }
$catalogMajor = ($iconSetVersion -split '\.')[0]
$vocabularyHash = Get-Sha256 $sourceVocabulary

$repoRoot = Split-Path -Parent $PSScriptRoot
$destination = Join-Path $PSScriptRoot 'glyphs'
$provenancePath = Join-Path $destination 'PROVENANCE.txt'

# The MAJOR the vendored set was mapped against, from the provenance on disk (none on a first import).
$recordedMajor = $null
$recorded = @{}
$hasProvenance = Test-FileDoPath $provenancePath
if ($hasProvenance) {
    foreach ($line in Get-Content -LiteralPath $provenancePath) {
        if ($line -match '^Catalog versions: ICON-SET (\d+)\.') { $recordedMajor = $Matches[1] }
        $parts = @($line -split '\s+' | Where-Object { $_ })
        if ($parts.Count -eq 2 -and ($parts[0].EndsWith('.svg') -or $parts[0] -in $dataFiles)) { $recorded[$parts[0]] = $parts[1] }
    }
}

# The meanings the shell draws a stand-in for while the vocabulary has no record (GlyphRef.Waiting).
$waiting = [System.Collections.Generic.SortedSet[string]]::new()
foreach ($source in @(Get-FileDoListing -Path (Join-Path $repoRoot 'filedo_wpf') -Name '*.vb' | ForEach-Object { [IO.FileInfo]$_ })) {
    foreach ($m in [regex]::Matches((Get-Content -LiteralPath $source.FullName -Raw), 'GlyphRef\.Waiting\("([a-z0-9.-]+)"')) {
        [void]$waiting.Add($m.Groups[1].Value)
    }
}

if ($Check) {
    $drift = [System.Collections.Generic.List[string]]::new()

    if (-not $hasProvenance) {
        $drift.Add('assets/glyphs/PROVENANCE.txt is missing')
    } else {
        if (-not (Select-String -LiteralPath $provenancePath -SimpleMatch "Catalog versions: $versionsText" -Quiet)) {
            $drift.Add("PROVENANCE.txt does not record the catalog versions '$versionsText'")
        }
        if ($recordedMajor -ne $null -and $recordedMajor -ne $catalogMajor) {
            $drift.Add("ICON-SET MAJOR is $catalogMajor in the catalog and $recordedMajor in PROVENANCE.txt - re-map by a person, then import")
        }
        if (-not (Select-String -LiteralPath $provenancePath -SimpleMatch "Vocabulary SHA-256: $vocabularyHash" -Quiet)) {
            $drift.Add('the vocabulary changed since the import (PROVENANCE.txt records a different SHA-256) - re-read the mapped meanings')
        }
    }

    $sourceGlyphHashes = Get-FileDoDirSha256Map -Path $sourceGlyphs
    $destHashes = if (Test-FileDoPath $destination -PathType Container) { Get-FileDoDirSha256Map -Path $destination } else { @{} }
    $declared = @($glyphIds | ForEach-Object { $_ + '.svg' }) + $dataFiles
    $provisional = @($provisionalIds | ForEach-Object { $_ + '.svg' })
    $asked = @(
        foreach ($name in $declared) { Join-Path $destination $name }
        foreach ($name in $provisional) { Join-Path $destination $name; Join-Path $provisionalSources $name; Join-Path $sourceGlyphs $name }
    )
    $absent = @{}
    foreach ($path in @(Get-FileDoMissingPath -Path $asked)) { $absent[$path] = $true }
    foreach ($name in $declared) {
        $target = Join-Path $destination $name
        $source = if ($name.EndsWith('.svg')) { Join-Path $sourceGlyphs $name } else { Join-Path $iconography $name }
        if ($absent.ContainsKey($target)) { $drift.Add("$name is declared but not vendored"); continue }
        $vendored = if ($destHashes.ContainsKey($name)) { $destHashes[$name] } else { Get-Sha256 $target }
        $expected = if ($name.EndsWith('.svg') -and $sourceGlyphHashes.ContainsKey($name)) { $sourceGlyphHashes[$name] } else { Get-Sha256 $source }
        if ($vendored -ne $expected) { $drift.Add("$name differs from the catalog") }
        if (-not $recorded.ContainsKey($name)) { $drift.Add("$name has no line in PROVENANCE.txt") }
        elseif ($recorded[$name] -ne $vendored) { $drift.Add("$name does not match its PROVENANCE.txt line") }
    }
    foreach ($name in $provisional) {
        $target = Join-Path $destination $name
        $source = Join-Path $provisionalSources $name
        if ($absent.ContainsKey($source)) { $drift.Add("$name has no master file in assets/glyph-sources/"); continue }
        if ($absent.ContainsKey($target)) { $drift.Add("$name is declared but not vendored"); continue }
        $vendored = Get-Sha256 $target
        if ($vendored -ne (Get-Sha256 $source)) { $drift.Add("$name differs from its assets/glyph-sources/ master") }
        if (-not $recorded.ContainsKey($name)) { $drift.Add("$name has no line in PROVENANCE.txt") }
        elseif ($recorded[$name] -ne $vendored) { $drift.Add("$name does not match its PROVENANCE.txt line") }
        if (-not $absent.ContainsKey((Join-Path $sourceGlyphs $name))) {
            $drift.Add("the catalog now has $name - fold the record in, drop the provisional copy and import from the catalog")
        }
    }
    if (Test-FileDoPath $destination) {
        foreach ($file in @(Get-FileDoListing -Path $destination | ForEach-Object { [IO.FileInfo]$_ })) {
            if ($file.Name -eq 'PROVENANCE.txt') { continue }
            if (($declared + $provisional) -notcontains $file.Name) { $drift.Add("$($file.Name) is vendored but not declared in this script") }
        }
    }

    foreach ($id in $waiting) {
        if (Test-FileDoPath (Join-Path $sourceGlyphs ($id + '.svg'))) {
            $drift.Add("the shell still waits for '$id', and the catalog now has its glyph - map it (SP-0016 T1) and import")
        }
    }

    if ($drift.Count -gt 0) {
        Stop-Verdict 1 "FAIL ($($drift.Count) drift, catalog $versionsText)" $drift
    }
    Stop-Verdict 0 "PASS ($($glyphIds.Count) glyphs and $($dataFiles.Count) data file match the catalog, $versionsText; $($waiting.Count) meanings still waiting)"
}

if ($recordedMajor -ne $null -and $recordedMajor -ne $catalogMajor) {
    Stop-Verdict 1 "REFUSED (ICON-SET MAJOR $recordedMajor -> $catalogMajor)" @(
        'a MAJOR changes a shape or a name: re-read every mapped meaning, then delete PROVENANCE.txt and import')
}

New-FileDoDirectory -Path $destination

# A vendored file the lists no longer declare would otherwise linger with no provenance line.
$declaredNames = @($glyphIds | ForEach-Object { $_ + '.svg' }) + @($provisionalIds | ForEach-Object { $_ + '.svg' }) + $dataFiles + @('PROVENANCE.txt')
foreach ($file in @(Get-FileDoListing -Path $destination | ForEach-Object { [IO.FileInfo]$_ })) {
    if ($declaredNames -notcontains $file.Name) { Remove-FileDoItem -Path $file.FullName -Permanent }
}

$provenance = [System.Collections.Generic.List[string]]::new()
$provenance.Add('ICONOGRAPHY VENDORED ARTIFACT')
$provenance.Add('Do not hand-edit the files in this folder. Regenerate with assets/sync-icon-glyphs.ps1.')
$provenance.Add("Catalog versions: $versionsText")
$provenance.Add("Vocabulary SHA-256: $vocabularyHash")
$provenance.Add('Source: iconography/glyphs/<id>.svg and iconography/palette.json in the shared contracts catalog')
if ($provisionalIds.Count -gt 0) {
    $provenance.Add('Provisional (drawn by FileDO, masters in assets/glyph-sources/, proposed as ' +
        $provisionalProposal + '): ' + ($provisionalIds -join ', '))
}
$provenance.Add("Taken: $(Get-Date -Format 'yyyy-MM-dd')")
$provenance.Add('Licence: the drawings are Material Icons (Apache-2.0) - see THIRD-PARTY-NOTICES.txt')
$provenance.Add('')

foreach ($id in $glyphIds) {
    $target = Join-Path $destination ($id + '.svg')
    Copy-FileDoItem -Source (Join-Path $sourceGlyphs ($id + '.svg')) -Destination $target -Replace -Permanent
    $provenance.Add("$id.svg  $(Get-Sha256 $target)")
}
foreach ($id in $provisionalIds) {
    $target = Join-Path $destination ($id + '.svg')
    Copy-FileDoItem -Source (Join-Path $provisionalSources ($id + '.svg')) -Destination $target -Replace -Permanent
    $provenance.Add("$id.svg  $(Get-Sha256 $target)")
}
foreach ($name in $dataFiles) {
    $target = Join-Path $destination $name
    Copy-FileDoItem -Source (Join-Path $iconography $name) -Destination $target -Replace -Permanent
    $provenance.Add("$name  $(Get-Sha256 $target)")
}

$utf8 = [System.Text.UTF8Encoding]::new($false)
[System.IO.File]::WriteAllLines($provenancePath, $provenance, $utf8)

Stop-Verdict 0 "SYNCED ($($glyphIds.Count) glyphs and $($dataFiles.Count) data file, $versionsText)"
