#Requires -Version 7.0
<#
.SYNOPSIS
  Holds the generated in-app help set to CONTEXT-HELP: pages in every shipped language, links, no request.

.DESCRIPTION
  The static half of rung 1 (CONTEXT-HELP section 4) over docs\help\, the render target of
  `filedo_win.exe --build-help docs\help` (SP-0168). The other half - the surfaces of the source against
  the map, the resolver, the key and the button - is the `help:` rows of `filedo_win.exe --selftest`.

    map        help-map.json parses, ids are unique, every row has a form and a reason where it needs one.
    pages      every page the map names that is not baselined exists in every shipped language, plus the
               index; a baselined page that exists is stale; the language set equals Localization.Languages.
    anatomy    each page has, in order, a title, the purpose line, the picture, the order, the elements,
               related and the footer; lang and dir match its folder; the picture has alt text.
    requests   a page makes none: nothing but an anchor leads to another origin, no web font, no script
               source, no @import or url(); the referrer is withheld (rule 12).
    links      every relative link, picture and style sheet resolves; every #anchor names an id of its
               target page; a link between languages never occurs (a page stays in its own).
    pictures   each page has its dark and light picture in its own language (the picture's language is the
               page's, rule 14); the kit beside the pages is byte-identical to docs\kit\sza-kit.css.
    baseline   help-baseline.txt holds only `page <id>`, `ask <surface>` and `absent <lang> <page> <anchor>` lines
               (CHECK-BASELINE); the `ask` lines are checked against the surfaces by the self-test, which knows the code.
    identity   the generator writes the product's picture before every title, the product's favicon and each
               element's glyph before its name (CONTEXT-HELP 0.6 items Q and R), and the two files the pages name
               stand beside them as byte copies of their PRODUCT-IDENTITY renditions (FILEDO-0236).
    absent     an element a shipped language does not show is recorded in its page (data-absent) and counted here
               (CONTEXT-HELP 0.2 section 7 item C): it needs its baseline line, and a line whose element is shown again is stale.

  Two modes (CONTEXT-HELP 0.11 amendment X, FILEDO-0988). Documentation debt is a page, picture or element
  that is missing or stale and not accepted on help-baseline.txt. By default (between releases) debt is listed,
  counted in the verdict line and passes. With -Release (release preparation, release.ps1) any debt fails.
  A defect of the map, the baseline, the generator source or a page that loads from another origin fails in
  both modes.

  With -Exe <filedo_win.exe> the set is also regenerated into a scratch folder and compared with the
  committed one (rung 2, freshness): every .html byte for byte (the capture date aside), every picture by
  its size. The capture needs a desktop session and takes about a minute and a half.

  With -Cache <file> (FILEDO-1774, build.ps1 during a release) a page that compared clean is recorded, and
  a later run does not capture it again while its committed files and the shared inputs of the build are
  unchanged.

  Exit code (CHECK-VERDICT): 0 = pass, 1 = a defect was found, 2 = could not verify. The last line is
  the verdict.
#>
[CmdletBinding()]
param(
    [string]$Help,
    [string]$Exe,
    [string]$Cache,
    [switch]$Release
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
if (-not $Help) { $Help = Join-Path $root 'docs\help' }

function Stop-Unverified([string]$why) {
    Write-Host "help: COULD NOT VERIFY ($why)"
    exit 2
}

# Existence is asked in batches (FILEDO-1445): one `filedo exists` call per 200 paths, the answers kept for the run.
# Nothing under a path asked here changes while the check runs.
$there = [System.Collections.Generic.Dictionary[string, bool]]::new([StringComparer]::OrdinalIgnoreCase)
function Add-KnownPath([string[]]$Paths) {
    $new = @($Paths | Where-Object { $_ -and -not $there.ContainsKey($_) } | Select-Object -Unique)
    for ($i = 0; $i -lt $new.Count; $i += 200) {
        $chunk = [string[]]@($new[$i..([Math]::Min($i + 199, $new.Count - 1))])
        $gone = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
        foreach ($p in @(Get-FileDoMissingPath -Path $chunk)) { [void]$gone.Add($p) }
        foreach ($p in $chunk) { $there[$p] = -not $gone.Contains($p) }
    }
}
function Test-Known([string]$Path) {
    if (-not $there.ContainsKey($Path)) { Add-KnownPath $Path }
    return $there[$Path]
}

$mapFile = Join-Path $Help 'help-map.json'
$locFile = Join-Path $root 'filedo_wpf\Localization.vb'
$baselineFile = Join-Path $Help 'help-baseline.txt'
$kit = Join-Path $root 'docs\kit\sza-kit.css'
Add-KnownPath $Help, $mapFile, $locFile, $baselineFile, $kit, (Join-Path $Help 'sza-kit.css'), (Join-Path $Help 'help.css')
if (-not (Test-Known $Help)) { Stop-Unverified "no $Help" }
if (-not (Test-Known $mapFile)) { Stop-Unverified 'no help-map.json' }
try { $map = Get-Content $mapFile -Raw | ConvertFrom-Json } catch { Stop-Unverified "help-map.json does not parse: $($_.Exception.Message)" }

$failures = [System.Collections.Generic.List[string]]::new()
function Fail([string]$m) { $failures.Add($m) }
$debt = [System.Collections.Generic.List[string]]::new()
function Add-Debt([string]$m) { $debt.Add($m) }

# ---- the language set ---------------------------------------------------------------------------
$langs = @('en', 'ru', 'uk', 'de', 'fr')
if (Test-Known $locFile) {
    $m = [regex]::Match((Get-Content $locFile -Raw), 'Languages As String\(\) = \{([^}]*)\}')
    if ($m.Success) {
        $declared = @([regex]::Matches($m.Groups[1].Value, '"([a-z]+)"') | ForEach-Object { $_.Groups[1].Value })
        if (($declared -join ',') -ne ($langs -join ',')) { Fail "the UI ships $($declared -join ', '), this check expects $($langs -join ', ')" }
    }
}

# ---- map ----------------------------------------------------------------------------------------
$surfaces = @($map.surfaces)
$forms = 'layer', 'page', 'both', 'inherit', 'none'
$ids = @{}
foreach ($s in $surfaces) {
    if ($ids.ContainsKey($s.id)) { Fail "map: surface $($s.id) twice" }
    $ids[$s.id] = $true
    if ($s.form -notin $forms) { Fail "map: $($s.id) has form '$($s.form)'" }
    if ($s.form -in 'inherit', 'none' -and -not ($s.PSObject.Properties.Name -contains 'reason' -and $s.reason)) { Fail "map: $($s.id) is $($s.form) with no reason" }
    if ($s.form -eq 'inherit' -and ($surfaces.id -notcontains $s.parent)) { Fail "map: $($s.id) inherits from '$($s.parent)', which is no surface" }
}
if ($map.schemaVersion -ne 1) { Fail "map: schemaVersion is $($map.schemaVersion), expected 1" }

# ---- baseline -----------------------------------------------------------------------------------
$owedPages = @()
$owedAsks = @()
$owedAbsent = @()
$baselineKinds = [System.Collections.Generic.List[string]]::new()
if (Test-Known $baselineFile) {
    foreach ($ln in Get-Content $baselineFile) {
        $t = $ln.Trim()
        if ($t -eq '' -or $t.StartsWith('#')) { continue }
        if ($t -match '^page (\S+)$') { $owedPages += $Matches[1]; $baselineKinds.Add('page') }
        elseif ($t -match '^ask (\S+)$') {
            $owedAsks += $Matches[1]; $baselineKinds.Add('ask')
            if (-not $ids.ContainsKey($Matches[1])) { Fail "baseline: 'ask $($Matches[1])' names no surface" }
        }
        elseif ($t -match '^absent (\S+) (\S+) (\S+)$') { $owedAbsent += "$($Matches[1]) $($Matches[2]) $($Matches[3])"; $baselineKinds.Add('absent') }
        else { Fail "baseline: unknown line '$t'" }
    }
}
# CHECK-BASELINE rule 3: a set baseline holds one identifier per line, sorted. The page lines come first and then
# the ask lines and then the absent lines (as the file's own header says), each group in ordinal order - a hand edit
# that lands a line in the wrong place fails here instead of turning the diff of the next edit into noise.
foreach ($group in @(@{ Kind = 'page'; Owed = $owedPages }, @{ Kind = 'ask'; Owed = $owedAsks }, @{ Kind = 'absent'; Owed = $owedAbsent })) {
    $have = [string[]]@($group.Owed)
    $want = [string[]]@($group.Owed)
    [Array]::Sort($want, [StringComparer]::Ordinal)
    for ($i = 0; $i -lt $have.Count; $i++) {
        if ($have[$i] -cne $want[$i]) { Fail "baseline: the $($group.Kind) lines are not in ordinal order - '$($group.Kind) $($have[$i])' stands where '$($group.Kind) $($want[$i])' belongs"; break }
    }
}
if ($baselineKinds.Contains('ask') -and $baselineKinds.LastIndexOf('page') -gt $baselineKinds.IndexOf('ask')) { Fail 'baseline: a page line follows an ask line (the page lines come first)' }
if ($baselineKinds.Contains('absent') -and ($baselineKinds.LastIndexOf('page') -gt $baselineKinds.IndexOf('absent') -or $baselineKinds.LastIndexOf('ask') -gt $baselineKinds.IndexOf('absent'))) { Fail 'baseline: a page or ask line follows an absent line (the absent lines come last)' }

# CHECK-BASELINE rule 4: the committed copy is the snapshot. A line the working file holds and HEAD does not is a rise -
# left alone it would absorb its page or surface in silence - so it fails by name. The update path is a committed edit
# with its reason; once committed, the next run passes.
if (Test-Known $baselineFile) {
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) { Stop-Unverified 'git is not on PATH, so help-baseline.txt cannot be compared with its committed copy' }
    $null = & git -C $root rev-parse --verify -q HEAD 2>$null
    if ($LASTEXITCODE -ne 0) { Stop-Unverified 'no HEAD commit, so help-baseline.txt cannot be compared with its committed copy' }
    $committed = [System.Collections.Generic.HashSet[string]]::new()
    $null = & git -C $root cat-file -e 'HEAD:docs/help/help-baseline.txt' 2>$null
    if ($LASTEXITCODE -eq 0) {
        foreach ($ln in @(& git -C $root show 'HEAD:docs/help/help-baseline.txt')) { [void]$committed.Add($ln.Trim()) }
    }
    foreach ($ln in Get-Content $baselineFile) {
        $t = $ln.Trim()
        if ($t -eq '' -or $t.StartsWith('#') -or $committed.Contains($t)) { continue }
        Fail "baseline: '$t' is not in the committed help-baseline.txt - accept it by a committed edit with its reason (CHECK-BASELINE rule 4)"
    }
}

# ---- pages --------------------------------------------------------------------------------------
$wanted = @($surfaces | Where-Object { $_.PSObject.Properties.Name -contains 'help' -and $_.help } | ForEach-Object { $_.help }) + @($surfaces | Where-Object { $_.PSObject.Properties.Name -contains 'fallback' -and $_.fallback } | ForEach-Object { $_.fallback }) | Sort-Object -Unique
$expected = @($wanted | Where-Object { $_ -notin $owedPages }) + @($map.index)
$pageCount = 0
$seenAbsent = [System.Collections.Generic.List[string]]::new()
$identityCopies = @('filedo-mark.svg', 'favicon.png' | ForEach-Object { Join-Path $Help $_ })
Add-KnownPath (@($identityCopies) + @(foreach ($l in $langs) {
            foreach ($p in @($owedPages) + $expected) { Join-Path $Help "$l\$p.html" }
            foreach ($p in $expected) { foreach ($th in 'dark', 'light') { Join-Path $Help "img\$p.$l.$th.png" } }
        }))
foreach ($p in $owedPages) {
    foreach ($l in $langs) { if (Test-Known (Join-Path $Help "$l\$p.html")) { Add-Debt "baseline: page $p exists in $l - delete its line" } }
}

if (Test-Known $kit) {
    if (-not (Test-Known (Join-Path $Help 'sza-kit.css'))) { Add-Debt 'pictures: sza-kit.css is not beside the pages' }
    elseif ((Get-FileDoSha256 -Path $kit) -ne (Get-FileDoSha256 -Path (Join-Path $Help 'sza-kit.css'))) { Add-Debt 'pictures: sza-kit.css differs from docs\kit\sza-kit.css (regenerate with --build-help)' }
}
$kitUiDir = Join-Path $root 'docs\kit\uikit'
$helpUiDir = Join-Path $Help 'uikit'
foreach ($f in @('COVERAGE.md','gallery.html','glyphs.css','LICENSE.txt','README.md','sza-uikit.css','sza-uikit.js','sza-uikit.mjs','tokens.css','VERSION.json')) {
    if (-not (Test-FileDoPath -Path (Join-Path $kitUiDir $f) -PathType Leaf)) { Fail "uikit: docs\kit\uikit\$f is missing" }
}
$kitUiHashes = if (Test-FileDoPath -Path $kitUiDir -PathType Container) { Get-FileDoDirSha256Map -Path $kitUiDir } else { @{} }
$helpUiHashes = if (Test-FileDoPath -Path $helpUiDir -PathType Container) { Get-FileDoDirSha256Map -Path $helpUiDir } else { @{} }
foreach ($f in @('tokens.css','glyphs.css','sza-uikit.css','sza-uikit.js','VERSION.json','LICENSE.txt')) {
    $srcUi = Join-Path $kitUiDir $f
    $dstUi = Join-Path $helpUiDir $f
    if (-not (Test-FileDoPath -Path $dstUi -PathType Leaf)) { Add-Debt "uikit: docs\help\uikit\$f is missing" }
    elseif ((Test-FileDoPath -Path $srcUi -PathType Leaf) -and $kitUiHashes[$f] -ne $helpUiHashes[$f]) {
        Add-Debt "uikit: docs\help\uikit\$f differs from docs\kit\uikit\$f (regenerate with --build-help)"
    }
}
if (-not (Test-Known (Join-Path $Help 'help.css'))) { Add-Debt 'pictures: help.css is not beside the pages' }

# CONTEXT-HELP 0.2 section 7 item G (SP-0183): a help page carries noindex. The generator source is checked here;
# the committed pages are checked against a fresh build with -Exe, and they carry the tag only after a release regenerates them.
if ((Get-Content (Join-Path $root 'filedo_wpf\HelpPages.vb') -Raw) -notmatch [regex]::Escape('<meta name=""robots"" content=""noindex"">')) {
    Fail 'robots: filedo_wpf\HelpPages.vb does not write <meta name="robots" content="noindex"> (CONTEXT-HELP 0.2 section 7 item G)'
}

# CONTEXT-HELP 0.6 section 11 items Q and R (FILEDO-0236): the generator writes the product's picture before every
# title and the product's favicon, and an element entry's glyph inline before its name. The picture's alt is empty
# where the heading names the product and the product's name where it names only the page (CONTEXT-HELP 0.7 section
# 12, FILEDO-0245). The source is checked here, with the two files the pages name beside them (renditions of
# PRODUCT-IDENTITY, byte copies the identity manifest lists); the committed pages carry both only after a release
# regenerates them.
$pagesSource = Get-Content (Join-Path $root 'filedo_wpf\HelpPages.vb') -Raw
foreach ($q in @(
        @{ Text = 'Friend Const HeadPicture As String = "filedo-mark.svg"'; What = 'Q: the title picture is not docs\help\filedo-mark.svg' }
        @{ Text = '<div class=""title-row""><img class=""product-mark"" src=""../" & HeadPicture & """ width=""48"" height=""48"" alt=""" & HtmlText(alt) & """>"'; What = 'Q: the title row with the product picture is not written' }
        @{ Text = 'Dim alt As String = If(title.IndexOf(MarkName, StringComparison.Ordinal) >= 0, "", MarkName)'; What = 'Q: the title picture''s alt is not empty beside a heading that names FileDO and FileDO beside one that does not (0.7 section 12)' }
        @{ Text = 'Friend Const PageIcon As String = "favicon.png"'; What = 'Q: the page icon is not docs\help\favicon.png' }
        @{ Text = '<link rel=""icon"" type=""image/png"" href=""../").Append(PageIcon)'; What = 'Q: the favicon link is not written' }
        @{ Text = '.Append(InlineGlyph(glyphId)).Append(HtmlText(PartName(dict, e)))'; What = 'R: an element entry does not write its glyph before its name' }
        @{ Text = 'Friend ReadOnly UiKitHelpFiles As String() = {"tokens.css", "glyphs.css", "sza-uikit.css", "sza-uikit.js", "VERSION.json", "LICENSE.txt"}'; What = 'uikit: UiKitHelpFiles list is missing' }
        @{ Text = '<link rel=""stylesheet"" href=""../uikit/tokens.css"">'; What = 'uikit: ../uikit/tokens.css link is missing' }
        @{ Text = '<link rel=""stylesheet"" href=""../uikit/glyphs.css"">'; What = 'uikit: ../uikit/glyphs.css link is missing' }
        @{ Text = '<link rel=""stylesheet"" href=""../uikit/sza-uikit.css"">'; What = 'uikit: ../uikit/sza-uikit.css link is missing' }
        @{ Text = '<script src=""../uikit/sza-uikit.js""></script>'; What = 'uikit: ../uikit/sza-uikit.js classic script is missing' })) {
    if (-not $pagesSource.Contains($q.Text)) { Fail "identity: filedo_wpf\HelpPages.vb - $($q.What) (CONTEXT-HELP 0.6 section 11)" }
}
$pagesSource = $null
foreach ($pair in @(@('filedo-mark.svg', 'assets\identity\master\filedo-mark-medium.svg'), @('favicon.png', 'docs\assets\filedo.png'))) {
    $beside = Join-Path $Help $pair[0]
    $source = Join-Path $root $pair[1]
    if (-not (Test-Known $beside)) { Add-Debt "identity: $($pair[0]) is not beside the pages - run assets\make-product-icons.ps1"; continue }
    if ((Test-Known $source) -and (Get-FileDoSha256 -Path $beside) -ne (Get-FileDoSha256 -Path $source)) {
        Add-Debt "identity: $($pair[0]) beside the pages differs from $($pair[1]) - run assets\make-product-icons.ps1"
    }
}

foreach ($l in $langs) {
    foreach ($id in $expected) {
        $file = Join-Path $Help "$l\$id.html"
        if (-not (Test-Known $file)) { Add-Debt "pages: $l\$id.html is missing"; continue }
        $pageCount++
        $raw = Get-Content $file -Raw
        $html = [regex]::Replace($raw, '<script>.*?</script>', '', 'Singleline')
        $where = "$l\$id.html"

        foreach ($m4 in [regex]::Matches($html, '<details class="el" id="([^"]+)" data-absent="1">')) {
            $key = "$l $id $($m4.Groups[1].Value)"
            $seenAbsent.Add($key)
            if ($key -notin $owedAbsent) { Add-Debt "absent: $where does not show $($m4.Groups[1].Value) in this language (CONTEXT-HELP 0.2 section 7 item C) - fix the layout, or accept 'absent $key' on the baseline with its reason" }
        }

        if ($html -notmatch ('<html lang="' + $l + '" dir="ltr">')) { Add-Debt "anatomy: $where has the wrong lang or dir" }
        if ($html -notmatch '<meta name="referrer" content="no-referrer">') { Fail "requests: $where does not withhold the referrer" }
        if ($html -match '<(?!a )[^>]*\b(src|href)="https?:') { Fail "requests: $where loads a resource from another origin" }
        $badScriptSrc = @([regex]::Matches($html, '<script[^>]*\bsrc=([^\s>]+)') | Where-Object { $_.Groups[1].Value -ne '"../uikit/sza-uikit.js"' }).Count -gt 0
        if ($html -match '@import|url\(' -or $badScriptSrc -or $html -match 'fonts\.googleapis') { Fail "requests: $where imports a style, a script or a font" }

        $isIndex = ($id -eq $map.index)
        $marks = if ($isIndex) { @('<h1>', 'class="lead"', 'class="related"', 'class="help-foot"') } else { @('<h1>', 'class="lead"', 'class="shot"', '<h2>', 'class="elements"', 'class="related"', 'class="help-foot"') }
        $at = -1
        foreach ($mk in $marks) {
            $i = $html.IndexOf($mk, $at + 1, [StringComparison]::Ordinal)
            if ($i -lt 0) { Add-Debt "anatomy: $where lacks '$mk' in its place"; break }
            $at = $i
        }
        if (-not $isIndex) {
            if ($html -notmatch '<img class="on-dark"[^>]* alt="[^"]+"') { Add-Debt "anatomy: $where has no alt text on its picture" }
            foreach ($th in 'dark', 'light') {
                if (-not (Test-Known (Join-Path $Help "img\$id.$l.$th.png"))) { Add-Debt "pictures: img\$id.$l.$th.png is missing" }
                if ($html -notmatch [regex]::Escape("../img/$id.$l.$th.png")) { Add-Debt "pictures: $where does not show its own $l $th picture" }
            }
            foreach ($m2 in [regex]::Matches($html, 'src="\.\./img/([^"]+)"')) {
                if ($m2.Groups[1].Value -notmatch "^$([regex]::Escape($id))\.$l\.(dark|light)\.png$") { Add-Debt "pictures: $where shows $($m2.Groups[1].Value), not a picture of its own page and language" }
            }
        }

        $pageIds = [regex]::Matches($html, '\bid="([^"]+)"') | ForEach-Object { $_.Groups[1].Value }
        foreach ($m3 in [regex]::Matches($html, '(?:href|src)="([^"]+)"')) {
            $target = $m3.Groups[1].Value
            if ($target -match '^(https?:|mailto:|#)') {
                if ($target.StartsWith('#') -and $target.Length -gt 1 -and $target.Substring(1) -notin $pageIds) { Add-Debt "links: $where points at $target, which is no id of the page" }
                continue
            }
            $path, $frag = $target -split '#', 2
            $resolved = [IO.Path]::GetFullPath((Join-Path (Split-Path $file -Parent) $path))
            if (-not (Test-Known $resolved)) { Add-Debt "links: $where links $target, which is not there"; continue }
            if ($frag -and $resolved.EndsWith('.html')) {
                $other = Get-Content $resolved -Raw
                if ($other -notmatch ('\bid="' + [regex]::Escape($frag) + '"')) { Add-Debt "links: $where links $target, which has no such id" }
            }
        }
    }
}

foreach ($a in $owedAbsent) {
    if ($a -notin $seenAbsent) { Add-Debt "baseline: 'absent $a' is stale - the element is shown in that language now; delete its line" }
}

# ---- freshness (rung 2) -------------------------------------------------------------------------
function Test-InteractiveDesktop {
    if (-not [Environment]::UserInteractive) { return $false }
    try { return ((Get-FileDoSessionId) -ne 0) }
    catch { return $false }
}

$fresh = ''
if ($Exe) {
    if (-not (Test-InteractiveDesktop)) { Stop-Unverified 'check-help.ps1 -Exe requires an interactive desktop session' }
    if (-not (Test-Known $Exe)) { Stop-Unverified "no $Exe" }
    $scratch = Join-Path ([IO.Path]::GetTempPath()) ('filedo_help_fresh_' + [guid]::NewGuid().ToString('N'))
    $out = Join-Path $scratch 'help'
    # Commander's pages are drawn by filedo_commander.exe (FILEDO-0500): regenerate them when they are
    # committed, and leave them out (no variable, none beside the copy) when they are not yet.
    $commanderExe = $null
    if (@(if (Test-Known (Join-Path $Help 'en')) { Get-FileDoListing -Path (Join-Path $Help 'en') -Name 'commander*.html' }).Count) {
        $commanderExe = Join-Path (Split-Path (Resolve-FileDoPath -Path $Exe)) 'filedo_commander.exe'
        if (-not (Test-Known $commanderExe)) { Stop-Unverified "Commander pages are committed but there is no $commanderExe" }
    }
    $savedCommanderExe = $env:FILEDO_COMMANDER_EXE
    $hadStateDir = Test-Path Env:FILEDO_STATE_DIR
    $savedStateDir = $env:FILEDO_STATE_DIR
    $unverifiedReason = $null
    $shared = $null
    $proven = @{}
    if ($Cache) {
        . (Join-Path $root 'packaging\release-steps.ps1')
        try {
            $extra = [ordered]@{ step = 'help-pages'; dotnet = "$(if (Get-Command dotnet -ErrorAction SilentlyContinue) { & dotnet --version })" }
            $shared = Get-HelpSharedFingerprint $root $extra
        } catch { Write-Host "  CACHE  not used: $($_.Exception.Message)" }
        $recorded = Read-HelpPageCache $Cache $shared
        foreach ($id in @($recorded.Keys)) {
            if ($recorded[$id] -eq (Get-HelpPageFingerprint $Help $id $langs)) { $proven[$id] = $recorded[$id] }
        }
    }
    $savedOnly = $env:FILEDO_HELP_ONLY
    $savedSkip = $env:FILEDO_HELP_SKIP
    try {
        foreach ($d in $out, (Join-Path $scratch 'kit'), (Join-Path $scratch 'state')) { New-FileDoDirectory -Path $d }
        if (Test-Known $kit) { Copy-FileDoItem -Source $kit -Destination (Join-Path $scratch 'kit\sza-kit.css') -Replace -Permanent }
        if (Test-Known $kitUiDir) { Copy-FileDoItem -Source $kitUiDir -Destination (Join-Path $scratch 'kit\uikit') -Replace -Permanent }
        $copy = Join-Path $scratch 'filedo_win_help.exe'
        Copy-FileDoItem -Source $Exe -Destination $copy -Replace -Permanent
        if (Test-Known "$Exe.config") { Copy-FileDoItem -Source "$Exe.config" -Destination "$copy.config" -Replace -Permanent }
        $env:FILEDO_STATE_DIR = Join-Path $scratch 'state'
        $env:FILEDO_COMMANDER_EXE = $commanderExe
        # The check decides what is captured: an ONLY list left in the caller's shell must not narrow it.
        $env:FILEDO_HELP_ONLY = $null
        $env:FILEDO_HELP_SKIP = @($proven.Keys) -join ','
        $errLog = Join-Path $scratch 'build-help.err'
        # Not -Wait: it also waits for every process the capture leaves behind, without an end.
        $run = Start-Process $copy -ArgumentList '--build-help', $out -PassThru -WindowStyle Hidden -RedirectStandardError $errLog
        $null = $run.Handle   # keeps the exit code readable after the end
        $captureMinutes = 60
        # A failed capture still has its clean pages compared and recorded, then the run is unverified.
        if (-not $run.WaitForExit($captureMinutes * 60000)) {
            $run.Kill($true); $run.WaitForExit()
            $unverifiedReason = "--build-help did not end in $captureMinutes min"
        } elseif ($run.ExitCode -ne 0) { $unverifiedReason = "--build-help exited $($run.ExitCode)" }
        if (-not $unverifiedReason -or ($shared -and (Test-FileDoPath -Path (Join-Path $out $langs[0]) -PathType Container))) {
            $differs = [System.Collections.Generic.HashSet[string]]::new()
            # A failed capture can leave its picture behind (written before its data): never record that page.
            foreach ($line in @(Get-Content -LiteralPath $errLog -ErrorAction SilentlyContinue)) {
                if ($line -match '^capture failed: (\S+) ') { [void]$differs.Add($Matches[1]) }
            }
            $stale = 0
            foreach ($f in @(Get-FileDoListing -Path $out -Name '*.html' -Recurse | ForEach-Object { [IO.FileInfo]$_ })) {
                $rel = [IO.Path]::GetRelativePath($out, $f.FullName)
                $committed = Join-Path $Help $rel
                # The capture line names the build and its date in every language ("Captured against FileDO
                # <stamp>, <date>.", "Снято с FileDO <stamp>, <date>.", ..): the stamp is not content (FILEDO-0375).
                $norm = { param($t) [regex]::Replace($t, 'FileDO \d{10}, \d{4}-\d{2}-\d{2}', 'FileDO <stamp>') }
                if (-not (Test-Known $committed)) { Add-Debt "freshness: $rel is generated but not committed"; $stale++; [void]$differs.Add($f.BaseName); continue }
                if ((& $norm (Get-Content $f.FullName -Raw)) -ne (& $norm (Get-Content $committed -Raw))) { Add-Debt "freshness: $rel differs from the build"; $stale++; [void]$differs.Add($f.BaseName) }
            }
            foreach ($f in @(Get-FileDoListing -Path (Join-Path $out 'img') -Name '*.png' | ForEach-Object { [IO.FileInfo]$_ })) {
                $committed = Join-Path $Help "img\$($f.Name)"
                if (-not (Test-Known $committed)) { Add-Debt "freshness: img\$($f.Name) is generated but not committed"; [void]$differs.Add($f.Name.Split('.')[0]); continue }
                $a = [IO.File]::ReadAllBytes($f.FullName); $b = [IO.File]::ReadAllBytes($committed)
                if ([BitConverter]::ToString($a, 16, 8) -ne [BitConverter]::ToString($b, 16, 8)) { Add-Debt "freshness: img\$($f.Name) has another size"; [void]$differs.Add($f.Name.Split('.')[0]) }
            }
            $fresh = ', regenerated and compared'
            if ($shared) {
                $record = @{}
                foreach ($id in $proven.Keys) { $record[$id] = $proven[$id] }
                foreach ($f in @(Get-FileDoListing -Path (Join-Path $out $langs[0]) -Name '*.html' | ForEach-Object { [IO.FileInfo]$_ })) {
                    $id = $f.BaseName
                    # Proven only when the whole page was generated (a failed capture leaves a file out) and nothing differs.
                    if ($id -eq $map.index -or $differs.Contains($id) -or -not (Get-HelpPageFingerprint $out $id $langs)) { continue }
                    $hash = Get-HelpPageFingerprint $Help $id $langs
                    if ($hash) { $record[$id] = $hash }
                }
                Save-HelpPageCache $Cache $shared $record
                $fresh += " ($($proven.Count) page(s) reused)"
            }
        }
    } finally {
        $env:FILEDO_COMMANDER_EXE = $savedCommanderExe
        $env:FILEDO_HELP_ONLY = $savedOnly
        $env:FILEDO_HELP_SKIP = $savedSkip
        if ($hadStateDir) { $env:FILEDO_STATE_DIR = $savedStateDir }
        else { Remove-Item Env:FILEDO_STATE_DIR -ErrorAction SilentlyContinue }
        Remove-FileDoItem -Path $scratch -Permanent -IgnoreErrors
    }
    if ($unverifiedReason) { Stop-Unverified $unverifiedReason }
}

if ($Release) { foreach ($d in $debt) { Fail $d } }
else { foreach ($d in $debt) { Write-Host "  DEBT  $d" } }
foreach ($f in $failures) { Write-Host "  FAIL  $f" }
$summary = "$pageCount page files in $($langs.Count) languages, $(@($surfaces).Count) surfaces, $(@($owedPages).Count) pages on the baseline, $($seenAbsent.Count) absent element(s)$fresh, documentation debt $($debt.Count)$(if ($Release) { ' (release mode)' })"
if ($failures.Count -gt 0) {
    Write-Host "help: FAIL ($($failures.Count) problem(s); $summary)"
    exit 1
}
Write-Host "help: PASS ($summary)"
exit 0
