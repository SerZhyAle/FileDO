#Requires -Version 7.0
<#
.SYNOPSIS
  Static gate of FileDO Commander's STAGING suite: the suite grows with every feature, every past defect keeps
  a detector, and whole classes of defects are caught in the source before a build.

.DESCRIPTION
  Reads tests/commander-stage-inventory.json (the coverage contract), the Commander sources, the CLI catalog
  and tests/prove-commander-stage.ps1, and checks:

  Growth (fails in both tiers)
    - every RunKind of FileRuns.vb has an inventory row and a `runkind:<Kind>` check in the suite;
    - every FileDO verb Commander's planners hand over is in plannerVerbs (or exempted) and has a `verb:<verb>` check;
    - every action of CommanderActions.vb is tested (a selftest names it, the key sweep presses its key, or the
      menu sweep reaches it) or sits in actionBaseline; every scheme file is listed;
    - baselines only shrink: an entry whose action got a test, a key or a menu entry, or no longer exists, fails
      until it is removed;
    - the suite never judges FileDO with a substitute (Compress-Archive, System.IO.Compression, attribute or date
      setters of .NET);
    - every regression row names a ticket and at least one detector of a known kind.

  Regression guards (warnings in -Fast, failures in the release tier)
    - static:SG-* guards of defect classes (raw text keys, MessageBox, title bars, long paths, access keys, orphaned
      actions, menu families, double-bound keys);
    - every `selftest:<row>` detector exists as a Check("<row>" literal in the Commander or GUI sources, every
      `row:` detector names a program and a pattern, every `stage:<id>` detector is a check id of the suite.

  -Fast is the fast-gate tier (build.ps1 -Fast): it fails only on growth problems, so a developer learns at once
  that a new feature needs a test, while the release tier also demands every regression detector and a clean
  source. -CoverageOnly is the old name of -Fast. -Json prints one JSON object. -ShowBaselines prints the lists a
  baseline would hold today (for a reviewer, never written by the script).

  Exit codes: 0 PASS, 1 FAIL, 2 COULD NOT VERIFY (an input is missing or unreadable).
#>
[CmdletBinding()]
param(
    [string]$RepoRoot = (Split-Path $PSScriptRoot -Parent),
    [string]$InventoryPath,
    [string]$SuitePath,
    [switch]$Fast,
    [switch]$CoverageOnly,
    [switch]$Json,
    [switch]$ShowBaselines
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ($CoverageOnly) { $Fast = [switch]::new($true) }
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

if (-not $InventoryPath) { $InventoryPath = Join-Path $PSScriptRoot 'commander-stage-inventory.json' }
if (-not $SuitePath) { $SuitePath = Join-Path $PSScriptRoot 'prove-commander-stage.ps1' }
$cmdDir = Join-Path $RepoRoot 'filedo_commander'
$wpfDir = Join-Path $RepoRoot 'filedo_wpf'
$catalogPath = Join-Path $RepoRoot 'catalog\commands.json'
$need = @($InventoryPath, $SuitePath, $cmdDir, $catalogPath,
    (Join-Path $cmdDir 'FileRuns.vb'), (Join-Path $cmdDir 'CommanderActions.vb'), (Join-Path $cmdDir 'KeySchemes.vb'),
    (Join-Path $cmdDir 'CommanderWindow.Actions.vb'), (Join-Path $cmdDir 'app.manifest'), (Join-Path $cmdDir 'schemes'))
foreach ($p in $need) {
    if (-not (Test-Path -LiteralPath $p)) {
        Write-Host "commander-stage-coverage: COULD NOT VERIFY (missing $p)" -ForegroundColor Yellow
        exit 2
    }
}

try {
    $inv = Get-Content -LiteralPath $InventoryPath -Raw | ConvertFrom-Json
    $catalog = Get-Content -LiteralPath $catalogPath -Raw | ConvertFrom-Json
} catch {
    Write-Host "commander-stage-coverage: COULD NOT VERIFY (unreadable JSON: $($_.Exception.Message))" -ForegroundColor Yellow
    exit 2
}

$coverage = [System.Collections.Generic.List[string]]::new()    # growth: fails in both tiers
$regression = [System.Collections.Generic.List[string]]::new()  # regression guards: fail in the release tier
$notes = [System.Collections.Generic.List[string]]::new()

function Read-Source([string]$path) { return [IO.File]::ReadAllText($path) }
function Get-Prop($obj, [string]$name, $default = $null) {
    if ($null -ne $obj -and $obj.PSObject.Properties[$name]) { return $obj.$name }
    return $default
}

# The full external-docs gate is intentionally release-tier only. Keep the small Commander Jobs
# invariants fail-closed in both tiers so a metadata or locale regression is caught by -Fast.
$runtimeJobsUrl = 'https://serzhyale.github.io/FileDO/commander/jobs.html'
$deJobsUrl = 'https://serzhyale.github.io/FileDO/de/commander/jobs.html'
$frJobsUrl = 'https://serzhyale.github.io/FileDO/fr/commander/jobs.html'
$jobsPages = @(
    @{ Path = 'docs/commander/jobs.html'; Url = $runtimeJobsUrl; Locale = 'en' },
    @{ Path = 'docs/de/commander/jobs.html'; Url = $deJobsUrl; Locale = 'de' },
    @{ Path = 'docs/fr/commander/jobs.html'; Url = $frJobsUrl; Locale = 'fr' }
)
$jobsHreflangs = [ordered]@{ 'x-default' = $runtimeJobsUrl; 'en' = $runtimeJobsUrl; 'de' = $deJobsUrl; 'fr' = $frJobsUrl }
foreach ($page in $jobsPages) {
    $pagePath = Join-Path $RepoRoot $page.Path
    if (-not (Test-Path -LiteralPath $pagePath -PathType Leaf)) { $coverage.Add("jobs-page: missing $($page.Path)"); continue }
    $html = Read-Source $pagePath
    $head = [regex]::Match($html, '(?is)<head\b[^>]*>(.*?)</head>').Groups[1].Value
    $htmlTag = [regex]::Match($html, '(?is)<html\b[^>]*>').Value
    $htmlLang = [regex]::Match($htmlTag, '(?is)(?<!\S)lang\s*=\s*["'']([^"'']+)["'']').Groups[1].Value
    if ($htmlLang -ne $page.Locale) { $coverage.Add("jobs-page: $($page.Path) html lang is '$htmlLang', want '$($page.Locale)'") }
    if (-not [regex]::IsMatch($head, '(?is)<link\b(?=[^>]*\brel\s*=\s*["'']canonical["''])[^>]*\bhref\s*=\s*["'']' + [regex]::Escape($page.Url) + '["'']')) { $coverage.Add("jobs-page: $($page.Path) canonical URL is not '$($page.Url)'") }
    if (-not [regex]::IsMatch($head, '(?is)<meta\b(?=[^>]*\bproperty\s*=\s*["'']og:url["''])[^>]*\bcontent\s*=\s*["'']' + [regex]::Escape($page.Url) + '["'']')) { $coverage.Add("jobs-page: $($page.Path) og:url is not '$($page.Url)'") }
    foreach ($hl in $jobsHreflangs.Keys) {
        $wantHl = $jobsHreflangs[$hl]
        if (-not [regex]::IsMatch($head, '(?is)<link\b(?=[^>]*\bhreflang\s*=\s*["'']' + [regex]::Escape($hl) + '["''])[^>]*\bhref\s*=\s*["'']' + [regex]::Escape($wantHl) + '["'']')) {
            $coverage.Add("jobs-page: $($page.Path) hreflang '$hl' is not '$wantHl'")
        }
    }
    $titleMatch = [regex]::Match($head, '(?is)<title>(.*?)</title>')
    $staticTitle = if ($titleMatch.Success) { [Net.WebUtility]::HtmlDecode($titleMatch.Groups[1].Value.Trim()) } else { '' }
    if (-not $staticTitle -or $staticTitle -notmatch 'FileDO' -or $staticTitle.Length -ge 60) {
        $coverage.Add("jobs-page: $($page.Path) static title missing, lacks FileDO, or >= 60 chars")
    }
    $description = [regex]::Match($head, '(?is)<meta\b(?=[^>]*\bname\s*=\s*["'']description["''])[^>]*?\bcontent\s*=\s*(?:"([^"]*)"|''([^'']*)'')[^>]*>')
    $staticDesc = if ($description.Success) { [Net.WebUtility]::HtmlDecode(($description.Groups[1].Value + $description.Groups[2].Value).Trim()) } else { '' }
    if (-not $description.Success -or $staticDesc.Length -lt 50 -or $staticDesc.Length -ge 160) { $coverage.Add("jobs-page: $($page.Path) description missing or outside 50-159 characters") }
    $gmBlock = [regex]::Match($html, '(?s)window\.guideMeta\s*=\s*\{(.*?)\n\s*\};')
    if (-not $gmBlock.Success) {
        $coverage.Add("jobs-page: $($page.Path) missing window.guideMeta")
    } else {
        $locBlock = [regex]::Match($gmBlock.Groups[1].Value, "(?s)\b$($page.Locale)\s*:\s*\{(.*?)\}")
        if (-not $locBlock.Success) {
            $coverage.Add("jobs-page: $($page.Path) window.guideMeta missing '$($page.Locale)' entry")
        } else {
            $rtTitle = [regex]::Match($locBlock.Groups[1].Value, '(?s)\b(?:t|title)\s*:\s*"([^"]*)"')
            $rtDesc = [regex]::Match($locBlock.Groups[1].Value, '(?s)\b(?:d|description)\s*:\s*"([^"]*)"')
            if (-not $rtTitle.Success -or $rtTitle.Groups[1].Value -cne $staticTitle) {
                $coverage.Add("jobs-page: $($page.Path) runtime $($page.Locale) title differs from static <title>")
            }
            if (-not $rtDesc.Success -or $rtDesc.Groups[1].Value -cne $staticDesc) {
                $coverage.Add("jobs-page: $($page.Path) runtime $($page.Locale) description differs from static meta description")
            }
        }
    }
    $jsonScripts = [regex]::Matches($head, '(?is)<script\b(?=[^>]*\btype\s*=\s*["'']application/ld\+json["''])[^>]*>(.*?)</script>')
    $techArticles = 0
    $localeJsonOk = $true
    foreach ($script in $jsonScripts) {
        $rawJson = $script.Groups[1].Value
        if ($rawJson -notmatch '(?is)"@type"\s*:\s*"TechArticle"') { continue }
        $techArticles++
        try {
            $articleObj = $rawJson | ConvertFrom-Json
            $artUrl = [string]$articleObj.url
            $artLang = (@($articleObj.inLanguage) -join ',')
            if ($artUrl -cne $page.Url -or $artLang -cne $page.Locale) { $localeJsonOk = $false }
        } catch {
            $coverage.Add("jobs-page: $($page.Path) JSON-LD TechArticle does not parse")
            $localeJsonOk = $false
        }
    }
    if ($techArticles -eq 0 -or -not $localeJsonOk) { $coverage.Add("jobs-page: $($page.Path) JSON-LD TechArticle url/inLanguage do not match '$($page.Url)' / '$($page.Locale)'") }
    if ($page.Locale -ne 'en') {
        if ($htmlTag -notmatch ('(?is)(?<!\S)data-page-lang\s*=\s*["'']' + [regex]::Escape($page.Locale) + '["'']')) {
            $coverage.Add("jobs-page: $($page.Path) missing data-page-lang=""$($page.Locale)""")
        }
        $foreignSpans = [regex]::Matches($html, '(?is)<span\b[^>]*\bdata-l\s*=\s*["''](en|ru|ua)["''][^>]*>')
        if ($foreignSpans.Count -gt 0) {
            $coverage.Add("jobs-page: $($page.Path) contains $($foreignSpans.Count) runtime en/ru/ua span(s)")
        }
        $ownSpans = [regex]::Matches($html, '(?is)<span\b[^>]*\bdata-l\s*=\s*["'']' + [regex]::Escape($page.Locale) + '["''][^>]*>')
        if ($ownSpans.Count -eq 0) {
            $coverage.Add("jobs-page: $($page.Path) has no data-l=""$($page.Locale)"" spans")
        }
        $badAssets = [regex]::Matches($html, '(?i)(?:href|src)\s*=\s*["'']\.\./(?:assets/|kit/|guides/guide\.(?:css|js))')
        if ($badAssets.Count -gt 0) {
            $coverage.Add("jobs-page: $($page.Path) has $($badAssets.Count) single-parent asset link(s) (must use ../../)")
        }
    }
}
$jobsGuardFailures = @($coverage | Where-Object { $_ -like 'jobs-page:*' }).Count
$jobsGuardVerdict = if ($jobsGuardFailures -eq 0) { 'PASS' } else { 'FAIL' }

$sources = @(Get-FileDoListing -Path $cmdDir -Name '*.vb' | ForEach-Object { [IO.FileInfo]$_ })
$productSources = @($sources | Where-Object { $_.Name -notlike 'SelfTest*' -and $_.Name -notlike '*Harness*' })
$testSources = @($sources | Where-Object { $_.Name -like 'SelfTest*' -or $_.Name -like '*Harness*' })
$text = @{}
foreach ($f in $sources) { $text[$f.Name] = Read-Source $f.FullName }
$suiteText = Read-Source $SuitePath
$testText = ($testSources | ForEach-Object { $text[$_.Name] }) -join "`n"
$wpfTestText = ''
if (Test-Path -LiteralPath $wpfDir) {
    $wpfTestText = (Get-FileDoListing -Path $wpfDir -Name '*.vb' -Recurse | ForEach-Object { [IO.FileInfo]$_ } |
        Where-Object { $_.Name -match 'SelfTest|Harness' } | ForEach-Object { Read-Source $_.FullName }) -join "`n"
}

# ---- 1. RunKinds -------------------------------------------------------------------------------------
$runKinds = [System.Collections.Generic.List[string]]::new()
if ($text['FileRuns.vb'] -match '(?s)Public Enum RunKind\s+(.*?)\s+End Enum') {
    foreach ($line in ($Matches[1] -split "`r?`n")) {
        $clean = ($line -replace "'.*$", '').Trim()
        if ($clean -match '^([A-Za-z][A-Za-z0-9_]*)$') { $runKinds.Add($Matches[1]) }
    }
} else {
    Write-Host 'commander-stage-coverage: COULD NOT VERIFY (Public Enum RunKind not found in FileRuns.vb)' -ForegroundColor Yellow
    exit 2
}
$invKinds = @((Get-Prop $inv 'runKinds' @()) | ForEach-Object { [string]$_.id })
foreach ($k in $runKinds) {
    if ($invKinds -notcontains $k) { $coverage.Add("RunKind $k (FileRuns.vb) has no row in runKinds of the inventory: add its shape and load") }
    if ($suiteText -notmatch "runkind:$([regex]::Escape($k))\b") { $coverage.Add("RunKind $k has no 'runkind:$k' check in prove-commander-stage.ps1: add a load scenario with Commander's command shape") }
}
foreach ($k in $invKinds) { if ($runKinds -notcontains $k) { $coverage.Add("inventory lists RunKind $k that FileRuns.vb no longer has: remove the row") } }

# The suite judges FileDO only through FileDO.
foreach ($sub in @('Compress-Archive', 'Expand-Archive', 'IO\.Compression', '\.IsReadOnly\s*=', 'SetLastWriteTime', 'SetCreationTime', 'Set-ItemProperty\s+-LiteralPath\s+\S+\s+-Name\s+Attributes')) {
    if ($suiteText -match $sub) { $coverage.Add("prove-commander-stage.ps1 uses a substitute for FileDO ($($sub -replace '\\', '')): drive the verb Commander hands over instead") }
}

# ---- 2. Planner verbs --------------------------------------------------------------------------------
$catalogVerbs = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($c in @(Get-Prop $catalog 'commands' @())) { $n = [string](Get-Prop $c 'name' ''); if ($n) { [void]$catalogVerbs.Add(($n -split ' ')[0]) } }
$usedVerbs = @{}
foreach ($f in $productSources) {
    foreach ($m in [regex]::Matches($text[$f.Name], '(?:Steps\.Add\(|From |Return |RunFileDo\([^,]+,\s*)\{\s*(?:If\([^,]+,\s*"([a-z][a-z-]*)"\s*,\s*)?"([a-z][a-z-]*)"')) {
        foreach ($g in 1, 2) {
            $v = $m.Groups[$g].Value
            if ($v -and $catalogVerbs.Contains($v)) {
                if (-not $usedVerbs.ContainsKey($v)) { $usedVerbs[$v] = [System.Collections.Generic.List[string]]::new() }
                if (-not $usedVerbs[$v].Contains($f.Name)) { $usedVerbs[$v].Add($f.Name) }
            }
        }
    }
}
$plannerVerbs = @((Get-Prop $inv 'plannerVerbs' @()) | ForEach-Object { [string]$_ })
$exemptVerbs = @((Get-Prop $inv 'verbExemptions' @()) | ForEach-Object { [string]$_.verb })
foreach ($v in $usedVerbs.Keys) {
    if ($plannerVerbs -notcontains $v -and $exemptVerbs -notcontains $v) {
        $coverage.Add("Commander hands FileDO the verb '$v' ($($usedVerbs[$v] -join ', ')) that plannerVerbs does not list: add it and a 'verb:$v' load check, or a verbExemptions row with the reason")
    }
}
foreach ($v in $plannerVerbs) {
    if ($exemptVerbs -contains $v) { continue }
    if ($suiteText -notmatch "verb:$([regex]::Escape($v))\b") { $coverage.Add("planner verb '$v' has no 'verb:$v' check in prove-commander-stage.ps1") }
}

# ---- 3. Actions: tests, keys, menus ------------------------------------------------------------------
$actionsText = $text['CommanderActions.vb']
if ($actionsText -notmatch '(?s)ReadOnly Table As String\(\) = \{(.*?)\n\s*\}') {
    Write-Host 'commander-stage-coverage: COULD NOT VERIFY (ActionRegistry.Table not found in CommanderActions.vb)' -ForegroundColor Yellow
    exit 2
}
$actions = [ordered]@{}
foreach ($m in [regex]::Matches($Matches[1], '"([a-zA-Z0-9_.-]+)\|(\d+)\|')) { $actions[$m.Groups[1].Value] = [int]$m.Groups[2].Value }

$keysText = $text['KeySchemes.vb']
$keyed = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$schemeTables = @{}
foreach ($tbl in @('Fixed', 'SharedKeys', 'TotalCommanderKeys', 'NortonDosKeys')) {
    $pairs = [System.Collections.Generic.List[object]]::new()
    if ($keysText -match "(?s)ReadOnly $tbl As String\(\) = \{(.*?)\}") {
        foreach ($m in [regex]::Matches($Matches[1], '"([^"=]+)=([a-zA-Z0-9_.-]+)"')) {
            $pairs.Add([pscustomobject]@{ Chord = $m.Groups[1].Value; Id = $m.Groups[2].Value })
            [void]$keyed.Add($m.Groups[2].Value)
        }
    }
    $schemeTables[$tbl] = $pairs
}
$menuText = $text['CommanderWindow.Actions.vb']
$menuIds = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($b in [regex]::Matches($menuText, '(?s)ReadOnly (?:File|Mark|Command|Panel|Look|Scheme)Items As String\(\) = \{(.*?)\}')) {
    foreach ($m in [regex]::Matches($b.Groups[1].Value, '"([a-zA-Z0-9_.-]+)"')) { [void]$menuIds.Add($m.Groups[1].Value) }
}
$sweep = Get-Prop $inv 'sweep'
$skipActions = @((Get-Prop $sweep 'skipActions' @()) | ForEach-Object { [string]$_ })
$skipPrefixes = @((Get-Prop $sweep 'skipPrefixes' @()) | ForEach-Object { [string]$_ })
function Test-Swept([string]$id) {
    if ($skipActions -contains $id) { return $false }
    foreach ($p in $skipPrefixes) { if ($id.StartsWith($p, [StringComparison]::Ordinal)) { return $false } }
    return ($keyed.Contains($id) -or $menuIds.Contains($id))
}
$sweepInSuite = ($suiteText -match "sweep:keys") -and ($suiteText -match "sweep:menus")
if (-not $sweepInSuite) { $coverage.Add("prove-commander-stage.ps1 has no 'sweep:keys' / 'sweep:menus' checks: the action sweep is what tests every keyed action") }

$untested = [System.Collections.Generic.List[string]]::new()
$orphans = [System.Collections.Generic.List[string]]::new()
foreach ($id in $actions.Keys) {
    $byTest = ($testText -match ('"' + [regex]::Escape($id) + '"')) -or ($suiteText -match ("\[Action:" + [regex]::Escape($id) + "\]"))
    if (-not $byTest -and -not ($sweepInSuite -and (Test-Swept $id))) { $untested.Add($id) }
    if (-not $keyed.Contains($id) -and -not $menuIds.Contains($id)) { $orphans.Add($id) }
}
$actionBase = @((Get-Prop (Get-Prop $inv 'actionBaseline') 'ids' @()) | ForEach-Object { [string]$_ })
$orphanBase = @((Get-Prop (Get-Prop $inv 'orphanBaseline') 'ids' @()) | ForEach-Object { [string]$_ })
foreach ($id in $untested) { if ($actionBase -notcontains $id) { $coverage.Add("action $id has no test: name it in a selftest, give it a key the sweep presses, a main-menu entry, or an [Action:$id] scenario in the suite") } }
foreach ($id in $actionBase) {
    if (-not $actions.Contains($id)) { $coverage.Add("actionBaseline lists $id that no longer exists: remove it") }
    elseif ($untested -notcontains $id) { $coverage.Add("actionBaseline lists $id that is tested now: remove it (the baseline only shrinks)") }
}
foreach ($id in $orphans) { if ($orphanBase -notcontains $id) { $coverage.Add("action $id is reachable by no key and no main-menu entry: give it one (SG-ORPHANS)") } }
foreach ($id in $orphanBase) {
    if (-not $actions.Contains($id)) { $coverage.Add("orphanBaseline lists $id that no longer exists: remove it") }
    elseif ($orphans -notcontains $id) { $coverage.Add("orphanBaseline lists $id that is reachable now: remove it (the baseline only shrinks)") }
}

# ---- 4. Schemes --------------------------------------------------------------------------------------
$schemeFiles = @(Get-FileDoListing -Path (Join-Path $cmdDir 'schemes') -Name '*.json' | ForEach-Object { [IO.FileInfo]$_ } | Sort-Object Name)
$invSchemes = @((Get-Prop $inv 'schemes' @()) | ForEach-Object { [string]$_ })
foreach ($sf in $schemeFiles) {
    if ($invSchemes -notcontains $sf.Name) { $coverage.Add("scheme $($sf.Name) is not in the inventory: list it (the colour lab and the live matrix read it)") }
    try { $null = Get-Content -LiteralPath $sf.FullName -Raw | ConvertFrom-Json } catch { $regression.Add("scheme $($sf.Name) does not parse: $($_.Exception.Message)") }
}
foreach ($s in $invSchemes) { if (@($schemeFiles.Name) -notcontains $s) { $coverage.Add("inventory lists scheme $s that no longer exists: remove it") } }

# ---- 5. Regression rows and their detectors ----------------------------------------------------------
$guardIds = @((Get-Prop $inv 'staticGuards').PSObject.Properties.Name)
$stageIds = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($m in [regex]::Matches($suiteText, 'Add-StageResult\s+(?:-Id\s+)?[''"]([a-zA-Z0-9:_.-]+)[''"]')) { [void]$stageIds.Add($m.Groups[1].Value) }
foreach ($m in [regex]::Matches($suiteText, '#\s*\[Check:([a-zA-Z0-9:_.-]+)\]')) { [void]$stageIds.Add($m.Groups[1].Value) }
$allRowText = $testText + "`n" + $wpfTestText + "`n" + (($productSources | ForEach-Object { $text[$_.Name] }) -join "`n")
$seenIds = @{}
foreach ($r in @(Get-Prop $inv 'regressions' @())) {
    $rid = [string]$r.id
    if ($seenIds.ContainsKey($rid)) { $coverage.Add("regression $rid is listed twice") }
    $seenIds[$rid] = $true
    if (-not (Get-Prop $r 'ticket' '')) { $coverage.Add("regression $rid names no ticket") }
    $dets = @((Get-Prop $r 'detectors' @()) | ForEach-Object { [string]$_ })
    if ($dets.Count -eq 0) { $coverage.Add("regression $rid has no detector: a fixed defect keeps one for the product's life"); continue }
    foreach ($d in $dets) {
        if ($d -match '^stage:(.+)$') {
            if (-not $stageIds.Contains($Matches[1])) { $coverage.Add("regression ${rid}: stage check '$($Matches[1])' is not in prove-commander-stage.ps1") }
        } elseif ($d -match '^static:(.+)$') {
            if ($guardIds -notcontains $Matches[1]) { $coverage.Add("regression ${rid}: static guard '$($Matches[1])' is not in staticGuards") }
        } elseif ($d -match '^selftest:(.+)$') {
            $row = $Matches[1]
            if ($allRowText -notmatch ('Check\(\s*"' + [regex]::Escape($row) + '"')) {
                $regression.Add("regression ${rid}: selftest row '$row' does not exist yet - its ticket $($r.ticket) adds it with the fix")
            }
        } elseif ($d -match '^row:(commander|win):(.+)$') {
            try { [void][regex]::new($Matches[2]) } catch { $coverage.Add("regression ${rid}: row pattern '$($Matches[2])' is not a regular expression") }
        } else {
            $coverage.Add("regression ${rid}: detector '$d' is of no known kind (stage:, static:, selftest:, row:commander:, row:win:)")
        }
    }
}

# ---- 6. Static guards of defect classes --------------------------------------------------------------
function Add-Guard([string]$id, [string]$message) { $regression.Add("${id}: $message") }

# SG-TEXTKEYS (UI-01 class): every literal text key has a table entry.
$defined = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
# The files of FileDO's window that Commander compiles in bring their own tables (DiskSpaceTexts).
$tableTexts = @($sources | ForEach-Object { $text[$_.Name] })
foreach ($m in [regex]::Matches((Read-Source (Join-Path $cmdDir 'FileDOCommander.vbproj')), 'Include="\.\.\\filedo_wpf\\([\w.]+\.vb)"')) {
    $tableTexts += Read-Source (Join-Path $wpfDir $m.Groups[1].Value)
}
foreach ($t in $tableTexts) {
    foreach ($m in [regex]::Matches($t, '\{\s*"([A-Za-z0-9_.\-]+)"\s*,\s*(\{|")')) { [void]$defined.Add($m.Groups[1].Value) }
    foreach ($b in [regex]::Matches($t, '(?s)ReadOnly Keys As String\(\) = \{(.*?)\}')) { foreach ($m in [regex]::Matches($b.Groups[1].Value, '"([^"]+)"')) { [void]$defined.Add($m.Groups[1].Value) } }
}
$missingKeys = [ordered]@{}
foreach ($f in $productSources) {
    foreach ($m in [regex]::Matches($text[$f.Name], '(?<![A-Za-z0-9_])(?:CommanderText\.T|TT|T)\(\s*"([A-Za-z0-9_.\-]+)"(\s*&)?')) {
        $k = $m.Groups[1].Value
        # "arc.pack.level" & n: the literal is the start of a key.
        if ($m.Groups[2].Success -and @($defined | Where-Object { $_.StartsWith($k, [StringComparison]::Ordinal) }).Count) { continue }
        if ($k.EndsWith('.') -or $defined.Contains($k) -or $missingKeys.Contains($k)) { continue }
        $missingKeys[$k] = $f.Name
    }
}
foreach ($k in $missingKeys.Keys) { Add-Guard 'SG-TEXTKEYS' "text key '$k' ($($missingKeys[$k])) is in no text table: the window shows the raw key in every language" }

# SG-MSGBOX (NAV-09 class)
$msgBase = @((Get-Prop $inv 'messageBoxBaseline' @()) | ForEach-Object { [string]$_ })
foreach ($f in $productSources) {
    if ($msgBase -contains $f.Name) { continue }
    if ($text[$f.Name] -match 'MessageBox\.Show\(') { Add-Guard 'SG-MSGBOX' "$($f.Name) shows an unstyled MessageBox: use the themed prompt" }
}

# SG-TITLEBAR (UI-04 class)
$wc = Get-Prop $inv 'windowClasses'
$tbTokens = @((Get-Prop $wc 'titleBarTokens' @('ApplyTitleBar')) | ForEach-Object { [string]$_ })
$tbBase = @((Get-Prop $wc 'titleBarBaseline' @()) | ForEach-Object { [string]$_ })
foreach ($f in $productSources) {
    $t = $text[$f.Name]
    if ($t -notmatch '(?m)^\s*Inherits Window\s*$' -and $t -notmatch 'New Window\(\)' -and $t -notmatch 'New Window With') { continue }
    $themed = $false
    foreach ($tok in $tbTokens) { if ($t.Contains($tok)) { $themed = $true; break } }
    if (-not $themed -and $tbBase -notcontains $f.Name) { Add-Guard 'SG-TITLEBAR' "$($f.Name) makes a window but never themes its title bar ($($tbTokens -join ' / ')): white title bar in dark mode" }
}

# SG-LONGPATH (PNL-14)
if ((Read-Source (Join-Path $cmdDir 'app.manifest')) -notmatch '<longPathAware[^>]*>\s*true\s*</longPathAware>') {
    Add-Guard 'SG-LONGPATH' 'app.manifest does not declare <longPathAware>true</longPathAware>'
}

# SG-KEYS-UNIQUE: no chord twice inside one effective scheme.
foreach ($scheme in @(@{ Name = 'Total Commander'; Tables = @('Fixed', 'SharedKeys', 'TotalCommanderKeys') }, @{ Name = 'Norton/DOS'; Tables = @('Fixed', 'SharedKeys', 'NortonDosKeys') })) {
    foreach ($tbl in $scheme.Tables) {
        $dups = @($schemeTables[$tbl] | Group-Object Chord | Where-Object { @($_.Group.Id | Sort-Object -Unique).Count -gt 1 })
        foreach ($d in $dups) { Add-Guard 'SG-KEYS-UNIQUE' "$($scheme.Name) table $tbl binds $($d.Name) to $(@($d.Group.Id | Sort-Object -Unique) -join ' and ')" }
    }
}

# SG-REACHABLE (NAV-04) and SG-MENU-FAMILIES (NAV-07)
foreach ($id in @((Get-Prop $inv 'reachableRequired' @()) | ForEach-Object { [string]$_ })) {
    if (-not $actions.Contains($id)) { $coverage.Add("reachableRequired lists $id that no longer exists: update NAV-04") }
    elseif ($orphans -contains $id) { Add-Guard 'SG-REACHABLE' "$id has no key in any scheme and no main-menu entry" }
}
foreach ($fam in @((Get-Prop $inv 'menuFamiliesRequired' @()) | ForEach-Object { [string]$_ })) {
    if (-not @($menuIds | Where-Object { $_.StartsWith($fam, [StringComparison]::Ordinal) }).Count) { Add-Guard 'SG-MENU-FAMILIES' "the main menu holds no $fam* action" }
}

# SG-MNEMONIC (UI-06 class): top-level menu captions per language and scheme.
$langs = @('en', 'ru', 'uk', 'de', 'fr')
$captions = @{}
$ctText = $text['CommanderText.vb']
if ($ctText -match '(?s)Public ReadOnly Keys As String\(\) = \{(.*?)\}') {
    $ctKeys = @([regex]::Matches($Matches[1], '"([^"]+)"') | ForEach-Object { $_.Groups[1].Value })
    foreach ($lang in $langs) {
        if ($ctText -match ('(?s)\{"' + $lang + '", \{(.*?)\}\}')) {
            $vals = @([regex]::Matches($Matches[1], '"((?:[^"]|"")*)"') | ForEach-Object { $_.Groups[1].Value })
            for ($i = 0; $i -lt [Math]::Min($ctKeys.Count, $vals.Count); $i++) { $captions["$lang|$($ctKeys[$i])"] = $vals[$i] }
        }
    }
}
foreach ($f in $sources) {
    foreach ($m in [regex]::Matches($text[$f.Name], '\{"(menu\.[a-zA-Z]+)",\s*\{"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)",\s*"((?:[^"]|"")*)"\}\}')) {
        for ($i = 0; $i -lt 5; $i++) { $captions["$($langs[$i])|$($m.Groups[1].Value)"] = $m.Groups[$i + 2].Value }
    }
}
$layouts = @{}
if ($menuText -match '(?s)If Bindings\.Scheme = KeyScheme\.TotalCommander Then(.*?)End If(.*?)End Function') {
    $layouts['Total Commander'] = @([regex]::Matches($Matches[1], 'Tuple\.Create\("(menu\.[a-zA-Z]+)"') | ForEach-Object { $_.Groups[1].Value })
    $layouts['Norton/DOS'] = @([regex]::Matches($Matches[2], 'Tuple\.Create\("(menu\.[a-zA-Z]+)"') | ForEach-Object { $_.Groups[1].Value })
}
if ($layouts.Count -eq 0) { $notes.Add('SG-MNEMONIC: MenuLayout not found, the access-key guard did not run') }
$nortonAlt = @($schemeTables['NortonDosKeys'] | Where-Object { $_.Chord -match '^Alt\+([A-Z])$' } | ForEach-Object { $_.Chord.Substring(4) })
foreach ($scheme in $layouts.Keys) {
    foreach ($lang in $langs) {
        $letters = @{}
        foreach ($key in $layouts[$scheme]) {
            $cap = $captions["$lang|$key"]
            if (-not $cap) { continue }
            $ch = if ($cap -match '_([^\s_])') { $Matches[1].ToUpperInvariant() } else { [string]::new($cap[0], 1).ToUpperInvariant() }
            if ($letters.ContainsKey($ch)) { Add-Guard 'SG-MNEMONIC' "$scheme menus in ${lang}: '$($letters[$ch])' and '$cap' share the access key Alt+$ch" }
            else { $letters[$ch] = $cap }
            if ($scheme -eq 'Norton/DOS' -and $lang -in @('en', 'de', 'fr') -and $nortonAlt -contains $ch) { Add-Guard 'SG-MNEMONIC' "Norton/DOS menu '$cap' ($lang) takes Alt+$ch that the scheme binds to an action" }
        }
    }
}

# ---- output ------------------------------------------------------------------------------------------
$failRegression = (-not $Fast) -and $regression.Count -gt 0
$exitCode = if ($coverage.Count -gt 0 -or $failRegression) { 1 } else { 0 }
$verdict = if ($exitCode -eq 0) { 'PASS' } else { 'FAIL' }
$tier = if ($Fast) { 'fast' } else { 'release' }
$summary = "tier=$tier runKinds=$($runKinds.Count) verbs=$($usedVerbs.Count) actions=$($actions.Count) untested=$($untested.Count) orphans=$($orphans.Count) schemes=$($schemeFiles.Count) regressions=$(@(Get-Prop $inv 'regressions' @()).Count) growthFailures=$($coverage.Count) regressionFindings=$($regression.Count)"

if ($Json) {
    [ordered]@{
        verdict = $verdict; tier = $tier; summary = $summary; jobsGuard = [ordered]@{ verdict = $jobsGuardVerdict; failures = $jobsGuardFailures }
        coverageFailures = $coverage.ToArray(); regressionFindings = $regression.ToArray(); notes = $notes.ToArray()
        untestedActions = $untested.ToArray(); orphanActions = $orphans.ToArray(); plannerVerbs = @($usedVerbs.Keys | Sort-Object)
    } | ConvertTo-Json -Depth 5
    exit $exitCode
}

foreach ($c in $coverage) { Write-Host "  [GROWTH]     $c" -ForegroundColor Red }
Write-Host "  jobs-guard: $jobsGuardVerdict ($jobsGuardFailures findings)" -ForegroundColor $(if ($jobsGuardFailures -eq 0) { 'Green' } else { 'Red' })
$regColor = if ($Fast) { 'Yellow' } else { 'Red' }
foreach ($r in $regression) { Write-Host "  [REGRESSION] $r" -ForegroundColor $regColor }
foreach ($n in $notes) { Write-Host "  [NOTE]       $n" -ForegroundColor Yellow }
if ($ShowBaselines) {
    Write-Host "  untested actions today ($($untested.Count)): $($untested -join ', ')"
    Write-Host "  orphan actions today ($($orphans.Count)): $($orphans -join ', ')"
}
$color = if ($exitCode -eq 0) { 'Green' } else { 'Red' }
Write-Host "commander-stage-coverage: $verdict ($summary)" -ForegroundColor $color
exit $exitCode
