#Requires -Version 7.0
<#
.SYNOPSIS
  Writes the key tables of FileDO Commander's key reference page (en, de, fr) from Commander's own
  source, or checks that they are current (FILEDO-0531).

.DESCRIPTION
  docs/commander/keys.html (en, ru, ua spans), docs/de/commander/keys.html and
  docs/fr/commander/keys.html carry, between the commander-keys markers, one table per group of
  actions: the action's name in the interface's own words, and its keys in the two key schemes.
  Nothing there is typed by hand. The sources, all under filedo_commander\:
    * KeySchemes.vb       KeyTables: Fixed, SharedKeys, TotalCommanderKeys, NortonDosKeys;
    * CommanderActions.vb the action table (id and milestone; a later milestone's action is held);
    * CommanderWindow*.vb the handlers: an action with no handler runs nothing and is not listed;
    * *Texts.vb           the names, in the order CommanderText.T reads them.
  Nothing is built and Commander is not run, so a source change fails -Check at once. The head, hero
  and footer of each page are hand-written.

  A key on an action of milestone 1 that has no handler is an error until it is listed in
  $unwired below; a listed action that gets a handler is an error until it is taken off.

  Exit codes (CHECK-VERDICT): 0 = written or current, 1 = a defect (stale page, a name or a handler
  the sources do not give), 2 = could not verify (a source or a page is missing). The last line is
  the verdict.

.PARAMETER Check
  Write nothing; fail when a page differs from what the sources give.
#>
[CmdletBinding()]
param([switch]$Check)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
$source = Join-Path $root 'filedo_commander'
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
$label = if ($Check) { 'write-site-keys -Check' } else { 'write-site-keys' }

# Keys the schemes give to actions Commander has no handler for: they do nothing, so no page names them.
$unwired = @()
# Actions with a handler whose feature has not shipped yet: no page names them until it ships (FILEDO-0914).
$held = @()

function Stop-Unverified([string]$why) {
    Write-Host "${label}: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}
function Stop-Defect([string]$why) {
    Write-Host "  FAIL  $why" -ForegroundColor Red
    Write-Host "${label}: FAIL (1 problem)" -ForegroundColor Red
    exit 1
}
function Read-Source([string]$name) {
    $path = Join-Path $source $name
    if (-not (Test-FileDoPath -Path $path -PathType Leaf)) { Stop-Unverified "filedo_commander\$name is missing" }
    return [IO.File]::ReadAllText($path)
}

# ---- VB literals ---------------------------------------------------------------------
$literal = '"(?:[^"]|"")*"'
$list = "\{((?:\s*$literal\s*,?|\s*'[^\n]*)*)\s*\}"
function Get-Strings([string]$body) {
    $body = $body -replace "(?m)^\s*'.*$", ''
    return , @([regex]::Matches($body, $literal) | ForEach-Object { $_.Value.Substring(1, $_.Value.Length - 2).Replace('""', '"') })
}
function Get-Array([string]$text, [string]$name, [string]$file) {
    $m = [regex]::Match($text, "\b$name\s+As\s+String\(\)\s*=\s*$list")
    if (-not $m.Success) { Stop-Unverified "$file has no array $name" }
    return , (Get-Strings $m.Groups[1].Value)
}

# ---- Names: the tables CommanderText.T reads, in its order ---------------------------
$order = 'en', 'ru', 'uk', 'de', 'fr'
$texts = [System.Collections.Generic.Dictionary[string, object]]::new([StringComparer]::Ordinal)
foreach ($file in 'CommanderText.vb', 'PanelTexts.vb') {
    $t = Read-Source $file
    $keys = Get-Array $t 'Keys' $file
    $tables = @{}
    foreach ($m in [regex]::Matches($t, "\{\s*""(en|ru|uk|de|fr)""\s*,\s*$list\s*\}")) {
        $values = Get-Strings $m.Groups[2].Value
        if ($values.Count -eq $keys.Count) { $tables[$m.Groups[1].Value] = $values }
    }
    foreach ($lang in $order) { if (-not $tables.ContainsKey($lang)) { Stop-Unverified "$file has no table of $($keys.Count) texts for $lang" } }
    for ($i = 0; $i -lt $keys.Count; $i++) {
        if (-not $texts.ContainsKey($keys[$i])) { $texts[$keys[$i]] = @(foreach ($lang in $order) { $tables[$lang][$i] }) }
    }
}
foreach ($file in 'BarTexts.vb', 'UserCommandTexts.vb', 'ActionTexts.vb', 'SettingsTexts.vb') {
    foreach ($m in [regex]::Matches((Read-Source $file), "\{\s*""([^""]+)""\s*,\s*$list\s*\}")) {
        $values = Get-Strings $m.Groups[2].Value
        if ($values.Count -eq $order.Count -and -not $texts.ContainsKey($m.Groups[1].Value)) { $texts[$m.Groups[1].Value] = $values }
    }
}

$actionTexts = Read-Source 'ActionTexts.vb'
$reuseBlock = [regex]::Match($actionTexts, '(?s)\bReuse\s+As\s+New\s+Dictionary.*?From\s*\{(.*?)\}\s*\r?\n\s*\}')
if (-not $reuseBlock.Success) { Stop-Unverified 'ActionTexts.vb has no Reuse map' }
$reuse = @{}
foreach ($m in [regex]::Matches($reuseBlock.Value, '\{"([^"]+)",\s*"([^"]+)"\}')) { $reuse[$m.Groups[1].Value] = $m.Groups[2].Value }

# The numbered families of ActionTexts.vb NameKey: act.<family>N with the slot number filled in (FILEDO-0555).
function Get-Name([string]$id, [string]$lang) {
    $key = "act.$id"
    $number = $null
    if ($reuse.ContainsKey($id)) { $key = $reuse[$id] }
    elseif ($id -match '^(nav\.hotlist|bar\.category|bar\.pinned)\.(\d+)$') { $key = "act.$($Matches[1])N"; $number = $Matches[2] }
    if (-not $texts.ContainsKey($key)) { Stop-Defect "action $id has no text '$key' in filedo_commander\*Texts.vb" }
    $name = $texts[$key][[array]::IndexOf($order, $lang)]
    if ($null -ne $number) { $name = $name.Replace('{0}', $number) }
    return $name
}

# ---- Actions, handlers, keys ---------------------------------------------------------
$milestone = [ordered]@{}
foreach ($m in [regex]::Matches((Read-Source 'CommanderActions.vb'), '"([A-Za-z0-9.]+)\|(\d+)\|[A-Za-z]+\|')) { $milestone[$m.Groups[1].Value] = [int]$m.Groups[2].Value }
if ($milestone.Count -eq 0) { Stop-Unverified 'CommanderActions.vb has no action table' }

$handled = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$handledPrefixes = [System.Collections.Generic.List[string]]::new()
$windowFiles = @(Get-FileDoListing -Path $source -Name 'CommanderWindow*.vb' | ForEach-Object { [IO.FileInfo]$_ })
if (-not $windowFiles.Count) { Stop-Unverified 'filedo_commander has no CommanderWindow*.vb' }
foreach ($f in $windowFiles) {
    $fileText = [IO.File]::ReadAllText($f.FullName)
    # An id kept in a string constant (Const PartNextId As String = "window.partNext"), attached by its name (FILEDO-0533).
    foreach ($c in [regex]::Matches($fileText, 'Const\s+(\w+)\s+As\s+String\s*=\s*"([^"]+)"')) {
        if ($fileText -match "(?m)^\s*(?:If [^\r\n]*?Then )?Attach(?:Panel)?\($($c.Groups[1].Value)\s*,") { [void]$handled.Add($c.Groups[2].Value) }
    }
    foreach ($m in [regex]::Matches($fileText, '(?m)^\s*(?:If [^\r\n]*?Then )?Attach(?:Panel)?\("([^"]+)"\s*(,|&)')) {
        if ($m.Groups[2].Value -eq '&') { $handledPrefixes.Add($m.Groups[1].Value) } else { [void]$handled.Add($m.Groups[1].Value) }
    }
}
function Test-Handled([string]$id) {
    if ($handled.Contains($id)) { return $true }
    foreach ($p in $handledPrefixes) { if ($id.StartsWith($p, [StringComparison]::Ordinal)) { return $true } }
    return $false
}

$keySource = Read-Source 'KeySchemes.vb'
function Get-Pairs([string]$name) {
    foreach ($line in (Get-Array $keySource $name 'KeySchemes.vb')) {
        $i = $line.LastIndexOf('=')
        [pscustomobject]@{ Chord = $line.Substring(0, $i); Id = $line.Substring($i + 1) }
    }
}
$fixed = @(Get-Pairs 'Fixed')
$shared = @(Get-Pairs 'SharedKeys')
# KeyMap.Resolve with nothing of the user's: Windows' keys win, then the scheme's key over the shared one.
function Get-SchemeKeys([string]$schemeArray) {
    $byChord = [ordered]@{}
    foreach ($p in $fixed) { $byChord[$p.Chord] = $p.Id }
    $base = [ordered]@{}
    foreach ($p in $shared + @(Get-Pairs $schemeArray)) { $base[$p.Chord] = $p.Id }
    foreach ($c in @($base.Keys)) { if (-not $byChord.Contains($c)) { $byChord[$c] = $base[$c] } }
    $byAction = @{}
    foreach ($c in $byChord.Keys) {
        $id = $byChord[$c]
        if (-not $milestone.Contains($id)) { Stop-Defect "key $c runs '$id', which the action table does not list" }
        if (-not $byAction.ContainsKey($id)) { $byAction[$id] = [System.Collections.Generic.List[string]]::new() }
        $byAction[$id].Add($c)
    }
    return $byAction
}
$schemes = @((Get-SchemeKeys 'TotalCommanderKeys'), (Get-SchemeKeys 'NortonDosKeys'))

$shown = [System.Collections.Generic.List[string]]::new()
foreach ($id in $milestone.Keys) {
    if ($milestone[$id] -gt 1) { continue }
    if (-not ($schemes[0].ContainsKey($id) -or $schemes[1].ContainsKey($id))) { continue }
    if ($held -contains $id) { continue }
    $has = Test-Handled $id
    if ($unwired -contains $id) {
        if ($has) { Stop-Defect "$id has a handler now: take it off `$unwired in packaging\write-site-keys.ps1" }
        continue
    }
    if (-not $has) { Stop-Defect "$id has a key and no handler in CommanderWindow*.vb: give it one, or list it in `$unwired" }
    $shown.Add($id)
}

# ---- Groups (the page's own words; action and scheme names come from the program) -----
$groups = @(
    @{ Anchor = 'panels'; Prefixes = 'panel', 'nav', 'path', 'compare', 'sync'; Title = @{ en = 'Panels and folders'; ru = 'Панели и папки'; uk = 'Панелі й теки'; de = 'Felder und Ordner'; fr = 'Panneaux et dossiers' } }
    @{ Anchor = 'tabs'; Prefixes = 'tab', 'workspace'; Title = @{ en = 'Tabs'; ru = 'Вкладки'; uk = 'Вкладки'; de = 'Tabs'; fr = 'Onglets' } }
    @{ Anchor = 'view'; Prefixes = 'view', 'sort', 'filter', 'show'; Title = @{ en = 'View, sorting and filter'; ru = 'Вид, сортировка и фильтр'; uk = 'Вигляд, сортування та фільтр'; de = 'Ansicht, Sortierung und Filter'; fr = 'Affichage, tri et filtre' } }
    @{ Anchor = 'marking'; Prefixes = , 'mark'; Title = @{ en = 'Marking'; ru = 'Выделение'; uk = 'Виділення'; de = 'Markieren'; fr = 'Sélection' } }
    @{ Anchor = 'files'; Prefixes = 'files', 'file', 'folder', 'find', 'clip', 'run', 'arc', 'tool', 'drive', 'jobs'; Title = @{ en = 'Files, archives and runs'; ru = 'Файлы, архивы и запуски'; uk = 'Файли, архіви та запуски'; de = 'Dateien, Archive und Läufe'; fr = 'Fichiers, archives et exécutions' } }
    @{ Anchor = 'command-line'; Prefixes = , 'cmdline'; Title = @{ en = 'Command line'; ru = 'Командная строка'; uk = 'Командний рядок'; de = 'Befehlszeile'; fr = 'Ligne de commande' } }
    @{ Anchor = 'window'; Prefixes = 'app', 'menu', 'bar', 'window'; Title = @{ en = 'Window, menus and bars'; ru = 'Окно, меню и панели кнопок'; uk = 'Вікно, меню та панелі кнопок'; de = 'Fenster, Menüs und Leisten'; fr = 'Fenêtre, menus et barres' } }
)
foreach ($id in $shown) {
    if (-not @($groups | Where-Object { $_.Prefixes -contains $id.Split('.')[0] }).Count) { Stop-Defect "$id belongs to no group of packaging\write-site-keys.ps1" }
}
$actionWord = @{ en = 'Action'; ru = 'Действие'; uk = 'Дія'; de = 'Aktion'; fr = 'Action' }

function ConvertTo-Html([string]$s) { return $s.Replace('&', '&amp;').Replace('<', '&lt;').Replace('>', '&gt;') }
# One data-l span per language of the page; the site spells Ukrainian 'ua', the program 'uk'.
function Get-Spans([scriptblock]$textOf, [string[]]$langs) {
    return -join @(foreach ($lang in $langs) {
        $site = if ($lang -eq 'uk') { 'ua' } else { $lang }
        "<span data-l=`"$site`">$(ConvertTo-Html (& $textOf $lang))</span>"
    })
}
function Get-Caps($byAction, [string]$id) {
    if (-not $byAction.ContainsKey($id)) { return '-' }
    return @(foreach ($chord in $byAction[$id]) {
        $caps = @(foreach ($part in $chord.Split('+')) { "<span class=`"uk-keycap`">$(ConvertTo-Html $part)</span>" })
        "<span class=`"uk-keycaps`">$($caps -join '<span class="uk-plus">+</span>')</span>"
    }) -join ' '
}
function Get-Block([string[]]$langs) {
    $lines = [System.Collections.Generic.List[string]]::new()
    foreach ($g in $groups) {
        $ids = @($shown | Where-Object { $g.Prefixes -contains $_.Split('.')[0] })
        if (-not $ids.Count) { continue }
        $lines.Add("      <section class=`"section`" id=`"$($g.Anchor)`">")
        $lines.Add("        <h2>$(Get-Spans { param($l) $g.Title[$l] } $langs)</h2>")
        $lines.Add('        <div class="tablewrap">')
        $lines.Add('          <table class="keytable keymap">')
        $lines.Add('            <thead>')
        $lines.Add("              <tr><th>$(Get-Spans { param($l) $actionWord[$l] } $langs)</th><th>$(Get-Spans { param($l) Get-Name 'scheme.tc' $l } $langs)</th><th>$(Get-Spans { param($l) Get-Name 'scheme.nc' $l } $langs)</th></tr>")
        $lines.Add('            </thead>')
        $lines.Add('            <tbody>')
        foreach ($id in $ids) {
            $lines.Add("              <tr><td>$(Get-Spans { param($l) Get-Name $id $l } $langs)</td><td>$(Get-Caps $schemes[0] $id)</td><td>$(Get-Caps $schemes[1] $id)</td></tr>")
        }
        $lines.Add('            </tbody>')
        $lines.Add('          </table>')
        $lines.Add('        </div>')
        $lines.Add('      </section>')
    }
    return ($lines -join "`n") + "`n"
}

# ---- Pages ---------------------------------------------------------------------------
$pages = [ordered]@{
    'docs/commander/keys.html'    = 'en', 'ru', 'uk'
    'docs/de/commander/keys.html' = , 'de'
    'docs/fr/commander/keys.html' = , 'fr'
}
$markers = '(?s)(<!-- commander-keys:begin[^\n]*-->\r?\n)(.*?)([ \t]*<!-- commander-keys:end -->)'
$stale = [System.Collections.Generic.List[string]]::new()
$missing = @(Get-FileDoMissingPath -Path @($pages.Keys | ForEach-Object { Join-Path $root $_ }) -PathType Leaf)
foreach ($rel in $pages.Keys) {
    $path = Join-Path $root $rel
    if ($missing -contains $path) { Stop-Unverified "$rel is missing" }
    $page = [IO.File]::ReadAllText($path)
    $m = [regex]::Matches($page, $markers)
    if ($m.Count -ne 1) { Stop-Unverified "$rel must carry one pair of commander-keys markers" }
    $block = Get-Block $pages[$rel]
    if ($page.Contains("`r`n")) { $block = $block.Replace("`n", "`r`n") }
    if ($m[0].Groups[2].Value -ceq $block) { continue }
    $stale.Add($rel)
    if (-not $Check) {
        $new = $page.Substring(0, $m[0].Groups[2].Index) + $block + $page.Substring($m[0].Groups[3].Index)
        [IO.File]::WriteAllText($path, $new, [Text.UTF8Encoding]::new($false))
    }
}

if ($Check -and $stale.Count) {
    foreach ($rel in $stale) { Write-Host "  FAIL  $rel does not show Commander's key map - run packaging/write-site-keys.ps1" -ForegroundColor Red }
    Write-Host "${label}: FAIL ($($stale.Count) stale page(s))" -ForegroundColor Red
    exit 1
}
$done = if ($Check) { 'current' } else { "$($stale.Count) written" }
Write-Host "${label}: PASS ($($pages.Count) pages $done, $($shown.Count) actions)" -ForegroundColor Green
exit 0
