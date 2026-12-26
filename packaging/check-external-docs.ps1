#Requires -Version 7.0
<#
.SYNOPSIS
  Holds the published site and the five READMEs to DOC-EXTERNAL-QUALITY (SP-0062).

.DESCRIPTION
  The external corpus is what dev/DOCUMENT_REGISTRY.jsonl marks corpus "external": the pages under
  docs/ (a page that only redirects - http-equiv="refresh" - is a stub, not a public page) and the
  root READMEs. Links, anchors and images across it are packaging/check-internal-docs.ps1's walk;
  this script holds the rest, in one run so that one run names every defect:

    structure  rule 1. The guide hub links the glossary and the subject index; the subject index
               links every guide; the glossary carries an entry (id="term-<id>") for every term
               in the termbase.
    sitemap    rule 2. docs/sitemap.xml lists every public page exactly once, at the URL its path
               gives, and nothing else - no stub, no page that is not on disk.
               The file is a render target of packaging/write-sitemap.ps1, which maps the page set the
               same way and sets each lastmod to the page file's last commit date; this step needs no
               git, so it holds the file to the page set and the dates to a calendar (a yyyy-mm-dd
               lastmod no later than tomorrow, UTC - a commit date is the committer's local day), and
               leaves the commit dates to the generator. URLs are compared ordinally (GitHub Pages is
               case-sensitive, so a differently cased URL is a 404), and an entry that carries changefreq or
               priority fails - the generator leaves them out. There is no search index - see the catalog
               proposal named in the pointer.
    seo        rule 5 and PROMOTION section 3 (SP-0166 I1). Every public page: a <title> with the
               product name under 60 characters, a description under 160, canonical = its sitemap
               URL, og:type/url/title/description/image, a Twitter card, parseable JSON-LD, and
               hreflang x-default = the runtime page's URL (the locales share one URL - see the
               proposal) with hreflang en equal to it - except on the landing's five pages
               (SP-0199), which are one page per locale and list each other under en, de, fr, ru
               and uk with x-default at the English root. The share image is held to its file:
               og:image:width and og:image:height are integers equal to the pixel size read from
               the IHDR of the PNG that og:image maps to under docs/assets/ (the file must
               exist under that exact spelling - the host is case-sensitive), og:image:alt is present, and a
               JSON-LD image is that same URL. A JSON-LD block's own url is the page's URL, and on a locale
               page its inLanguage is that locale and its og:image:alt is not the English alt of the runtime
               page it mirrors (a copied head keeps the English one). No page
               carries <meta name="keywords"> (stubs included), and no JSON-LD block carries
               aggregateRating, review, FAQPage, HowTo or softwareVersion (not eligible is the
               honest outcome - PROMOTION section 3; a version is never retyped into a page).
               The per-locale titles and descriptions the page swaps in at runtime are held to
               the same lengths, and no page script rewrites og: or twitter: share-card tags
               at runtime. The page's
               own-language entry (en on a runtime page) carries the static <title> and meta
               description verbatim, so the two never drift apart.
    locales    rule 3. On the runtime pages every run of sibling data-l spans carries ru, en and ua
               exactly once (the shared guide script carries de and fr too), the en span first, so a
               reader without script or CSS meets English first. The landing root is the English page
               of the per-locale split (SP-0199) and carries exactly one en span per group; the
               standalone locale pages docs/de/, docs/fr/, docs/ru/ and docs/uk/ (SP-0154, SP-0199)
               mirror the source page of the same path group for group, one language each, and are read
               against that page's English. Every README translation has the section
               count of README.md. Freshness: the EN text of every span group and every README.md
               section is fingerprinted beside its translations in docs/translation-fingerprints.json.
               EN text whose fingerprint is not recorded fails - naming the locales left untouched as
               stale - until the translations are checked and the fingerprints re-recorded with -Record.
    terms      rule 4. docs/termbase.json: every term's per-locale form is used in that locale, and
               no forbidden synonym appears in that locale's prose (code excluded).
    screens    rule 6. A page whose <main> carries data-ui-steps shows at least one screenshot;
               every <img> on a public page has alt text, width and height, and a file under
               docs/assets/. The pictures are produced by packaging/capture-guide-screens.ps1.
               One alt is empty by contract (PRODUCT-IDENTITY rule 11): the site.identity rendition of
               assets/identity/identity-manifest.json, with the product's name as text right after it.
    addresses  SITE-STRUCTURE rule 8 (SP-0153). packaging/site-held-addresses.json lists every address
               of the site held outside it (the program, the READMEs, the Store listing source, the
               release workflow). Each entry resolves to a public page or a forwarder stub, its anchor
               exists on that page, and every holder still carries it; an address found in a listed
               surface and missing from the list fails.
    positioning SITE-REPRESENTATION rules 1 and 2 (SP-0157). packaging/positioning-source.json is the one
               positioning source: the ordered pillars, and per surface (landing and its locale pages,
               the guides hub, the five READMEs, the Store listing source, the winget manifest) the
               region that lists them. Each region must name the pillars the surface owes and the pillars
               must occur in the source's order - the last word of one pillar before the first word of
               the next.
    tags       PROMOTION section 4 item 5 (SP-0166 P4). Tag lists the build owns carry none of the words
               the feature-to-site flow banned: packaging/positioning-source.json tagDenyList (a tag word
               that starts with an entry fails; a hyphen, underscore or space is one separator) and the
               English plus own-locale "forbidden" fragments of docs/termbase.json. Held against the Tags of
               every winget locale manifest, every @@SearchTerm of every msix/listing/*.txt, and - only when
               the caller names them (-ScoopManifest, -ChocoNuspec) - the tags of a Scoop manifest or a
               Chocolatey nuspec. Competitor names are on no list: the source is tracked and public.
               A comment or blank line inside a winget Tags list does not end it. The entries SP-0166
               criterion 12 names (encryption and file manager, plus the ru, ua, de and fr stems of
               encryption) are pinned here: the step fails when the data file no longer carries them. A
               Scoop manifest with a tags property fails - the Scoop schema rejects it.
    claims     SP-0166 P4, the over-claim traps. The wording of the descriptions carries none of the banned
               claims of positioning-source.json claimDenyList (fast, best, securely, military-grade,
               unrecoverable, a throughput figure, an absolute network claim, and the same in ru, ua, de, fr):
               the winget ShortDescription and Description, the Store @@ShortDescription of every locale, and
               the description, notes, summary and title of the named Scoop manifest and Chocolatey nuspec,
               and the first bold line and the italic line of each of the five READMEs. A named Scoop
               manifest without a description fails (it is the field Scoop searches and this step reads).
    lead       SP-0166 P4. The lead and the tagline are worded once, in positioning-source.json (lead,
               tagline, localized). The H1 of each of the five READMEs is "FileDO - <its lead>", the italic
               summary of README.md, README.ru.md and README.ua.md opens with the tagline, and the winget
               ShortDescription opens with the English tagline; letters and digits are compared, case and
               punctuation ignored. The wording of the rest of the italic summary is free.
    releasenotes SITE-STRUCTURE rule 2 and 14 (SP-0158). docs/guides/release-notes.html and its de and fr pages
               carry one section id="v<stamp>" for every shipped release of the Version History in
               README.md, newest first, and none that README.md does not list. The page is written by
               hand from that history when the release's "What's new" is; this step is what stops the two
               drifting apart. "Unreleased" is not a release and never appears on the page. Each section's
               <time datetime> is the date its stamp's YYMMDD names (SITE-EXPERIENCE 0.5 item D, rule 13).
               The history is held to the public release record (SP-0166 F16): every live github row of the
               release ledger dev/releases/history.jsonl has its own entry, and an entry GitHub does not carry
               is only the release being cut (newer than every GitHub release) or history from before the
               first GitHub release.
    releasemanifest PAGE-STYLE 3.10 and SITE-EXPERIENCE 0.6 item E (SP-0225). packaging/release-manifest.json
               records the published release (version, date, asset URLs, size, SHA-256) and names a
               release recorded by README.md Version History (newest or previous during pre-publish).
               All five landing pages render those facts with scripts off while keeping /releases/latest
               on #releaseLink beside them, and every release asset name in a copy command (a
               <div class="copybox">) of the install guide and its de and fr pages names that release
               (SP-0166 F8; both rendered by packaging/render-site-release.ps1).
    analytics SP-0166 criterion 9, no analytics and no tracker. Every docs/**/*.html and docs/**/*.js
               carries none of the analytics or tag-manager hosts and calls (googletagmanager,
               google-analytics, gtag, plausible, umami), no utm_ parameter, and no <script src> or <iframe src>
               that leaves serzhyale.github.io. Stylesheet links to the disclosed font hosts are not looked at.
    hygiene    rule 7 and the house style: no http:// link, no en or em dash and no three-dot
               ellipsis in prose (code, scripts and styles are quoted, not prose).

  -Record rewrites docs/translation-fingerprints.json from the current text and then checks. Run it
  only after reading the translations against the English that changed.

  Exit code (CHECK-VERDICT): 0 = pass, 1 = a defect was found, 2 = could not verify (a required file
  is missing or unreadable, or a named manifest is not a file or does not parse). The last line is the verdict.

.PARAMETER Record
  Rewrite docs/translation-fingerprints.json from the current text first (see above).

.PARAMETER ScoopManifest
  Path of a Scoop manifest to hold to the steps tags and claims (its tags, description and notes). Optional and
  never defaulted: no path to a draft is built into this script, so the check runs only for a manifest the
  caller names - a bucket checkout, or a draft under review. Several are given as one comma- or semicolon-separated
  value (under pwsh -File a list arrives as one string); a path that contains a comma or a semicolon is not supported.
  A parameter that is given but names no file stops the run (exit 2) instead of switching the check off.

.PARAMETER ChocoNuspec
  Path of a Chocolatey nuspec to hold to the steps tags and claims (its tags, title, summary and description).
  Optional and never defaulted, like -ScoopManifest, and a list is given the same way (comma- or semicolon-separated).
#>
[CmdletBinding(PositionalBinding = $false)]
param(
    [switch]$Record,
    [string[]]$ScoopManifest = @(),
    [string[]]$ChocoNuspec = @()
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
$siteBase = 'https://serzhyale.github.io/FileDO/'
$siteLangs = @('ru', 'en', 'ua')
$allLangs = @('ru', 'en', 'ua', 'de', 'fr')
$readmeLangs = [ordered]@{ 'README.ru.md' = 'ru'; 'README.ua.md' = 'ua'; 'README.de.md' = 'de'; 'README.fr.md' = 'fr' }
# Reference pages declared single-language with their reason (SITE-STRUCTURE rule 10): English text only, no
# de/fr mirror and no per-locale title. A page is added here only by name; nothing is implied by what exists.
$englishOnly = @{
    'docs/commander/add-on-reference.html' = 'the protocol and manifest reference for add-on authors, written in English like the protocol itself (FILEDO-0387)'
}
$registryPath = Join-Path $root 'dev\DOCUMENT_REGISTRY.jsonl'
$sitemapPath = Join-Path $root 'docs\sitemap.xml'
$termbasePath = Join-Path $root 'docs\termbase.json'
$printsPath = Join-Path $root 'docs\translation-fingerprints.json'
$heldPath = Join-Path $root 'packaging\site-held-addresses.json'
$positioningPath = Join-Path $root 'packaging\positioning-source.json'
$manifestPath = Join-Path $root 'packaging\release-manifest.json'
$identityPath = Join-Path $root 'assets\identity\identity-manifest.json'

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

# Names in a folder as the disk spells them (GitHub Pages is case-sensitive), listed once per folder.
$script:folderNames = @{}
function Get-FolderNames([string]$dir) {
    if (-not $script:folderNames.ContainsKey($dir)) {
        $script:folderNames[$dir] = @((Get-FileDoListingSet -Query @{ Path = $dir }, @{ Path = $dir; Type = 'dir' }) | ForEach-Object { $_ } | ForEach-Object { [IO.Path]::GetFileName($_) })
    }
    return $script:folderNames[$dir]
}

# File-existence answers, asked from FileDO in batches and remembered: one `filedo exists` for many paths.
$script:isFile = @{}
function Resolve-IsFile([string[]]$Path) {
    $new = @($Path | Where-Object { $_ -and -not $script:isFile.ContainsKey($_) } | Sort-Object -Unique)
    for ($i = 0; $i -lt $new.Count; $i += 100) {   # 100 paths stay well inside the command-line limit
        $part = @($new[$i..([Math]::Min($i + 99, $new.Count - 1))])
        $gone = @(Get-FileDoMissingPath -Path $part -PathType Leaf)
        foreach ($p in $part) { $script:isFile[$p] = $gone -notcontains $p }
    }
}
function Test-IsFile([string]$Path) {
    Resolve-IsFile $Path
    return $script:isFile[$Path]
}

function Stop-Unverified([string]$why) {
    Write-Host "external-docs: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}

function Read-Text([string]$rel) {
    $full = Join-Path $root $rel
    if (-not (Test-IsFile $full)) { Stop-Unverified "$rel is missing" }
    $t = [IO.File]::ReadAllText($full)
    if ($null -eq $t) { return '' }
    return $t
}

# ---- Inputs --------------------------------------------------------------------------
$registry = @()
try {
    foreach ($line in [IO.File]::ReadAllLines($registryPath)) { if ($line.Trim()) { $registry += , ($line | ConvertFrom-Json) } }
} catch { Stop-Unverified "the document registry cannot be read: $($_.Exception.Message)" }
try { $termbase = [IO.File]::ReadAllText($termbasePath) | ConvertFrom-Json } catch { Stop-Unverified "docs/termbase.json cannot be read: $($_.Exception.Message)" }
try { [xml]$sitemap = [IO.File]::ReadAllText($sitemapPath) } catch { Stop-Unverified "docs/sitemap.xml cannot be read: $($_.Exception.Message)" }
try { $held = [IO.File]::ReadAllText($heldPath) | ConvertFrom-Json } catch { Stop-Unverified "packaging/site-held-addresses.json cannot be read: $($_.Exception.Message)" }
try { $positioning = [IO.File]::ReadAllText($positioningPath) | ConvertFrom-Json } catch { Stop-Unverified "packaging/positioning-source.json cannot be read: $($_.Exception.Message)" }
# The product's name and the files that are its picture on the site (PRODUCT-IDENTITY section 5: the manifest lists
# every rendition with its surface, and site.identity is the picture of the identity block). Rule 11 gives that
# picture an empty alt where the name stands beside it as text; the screens step holds that one case.
$identityMark = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$productName = ''
try {
    $identity = [IO.File]::ReadAllText($identityPath) | ConvertFrom-Json
    $productName = [string]$identity.product
    foreach ($rendition in @($identity.renditions)) { if ([string]$rendition.surface -ceq 'site.identity') { [void]$identityMark.Add(([string]$rendition.path -replace '\\', '/')) } }
} catch { Stop-Unverified "assets/identity/identity-manifest.json cannot be read: $($_.Exception.Message)" }
# The manifests the caller names (-ScoopManifest, -ChocoNuspec; SP-0166 P4). Nothing is looked for by default: the
# drafts of a package channel live wherever the caller keeps them, and this script names no such place.
function Read-NamedFile([string]$given, [string]$what) {
    $full = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($given)
    if (-not (Test-FileDoPath -Path $full -PathType Leaf)) { Stop-Unverified "$what '$given' is not a file" }
    try { return @{ Given = ($given -replace '\\', '/'); Text = [IO.File]::ReadAllText($full) } }
    catch { Stop-Unverified "$what '$given' cannot be read: $($_.Exception.Message)" }
}
$ScoopManifest = @($ScoopManifest | ForEach-Object { $_ -split '[,;]' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
$ChocoNuspec = @($ChocoNuspec | ForEach-Object { $_ -split '[,;]' } | ForEach-Object { $_.Trim() } | Where-Object { $_ })
if ($PSBoundParameters.ContainsKey('ScoopManifest') -and -not $ScoopManifest.Count) { Stop-Unverified '-ScoopManifest was given but names no file' }
if ($PSBoundParameters.ContainsKey('ChocoNuspec') -and -not $ChocoNuspec.Count) { Stop-Unverified '-ChocoNuspec was given but names no file' }
$scoopDocs = @(foreach ($g in $ScoopManifest) {
    $d = Read-NamedFile $g '-ScoopManifest'
    try { $d.Json = $d.Text | ConvertFrom-Json } catch { Stop-Unverified "-ScoopManifest '$g' is not JSON: $($_.Exception.Message)" }
    if ($null -eq $d.Json) { Stop-Unverified "-ScoopManifest '$g' holds no JSON object" }
    $d
})
$chocoDocs = @(foreach ($g in $ChocoNuspec) {
    $d = Read-NamedFile $g '-ChocoNuspec'
    try { $d.Xml = [xml]$d.Text } catch { Stop-Unverified "-ChocoNuspec '$g' is not XML: $($_.Exception.Message)" }
    $d
})
$prints = $null
if (-not $Record) {
    if (-not (Test-FileDoPath -Path $printsPath)) { Stop-Unverified 'docs/translation-fingerprints.json is missing (run with -Record once)' }
    try { $prints = [IO.File]::ReadAllText($printsPath) | ConvertFrom-Json -AsHashtable } catch { Stop-Unverified "docs/translation-fingerprints.json cannot be read: $($_.Exception.Message)" }
}

$external = @($registry | Where-Object { $_.PSObject.Properties.Name -contains 'path' -and $_.corpus -eq 'external' -and $_.role -eq 'source' })
$pages = [ordered]@{}   # public site pages: rel path -> raw text
$stubs = [System.Collections.Generic.List[string]]::new()
$unlisted = [System.Collections.Generic.HashSet[string]]::new()   # served pages that carry robots noindex (the not-found page): kept out of the sitemap
Resolve-IsFile @($external | Where-Object { ([string]$_.path) -match '^docs[\\/].+\.html$' } | ForEach-Object { Join-Path $root ([string]$_.path -replace '\\', '/') })
foreach ($r in $external) {
    $rel = ([string]$r.path) -replace '\\', '/'
    if ($rel -notmatch '^docs/.+\.html$') { continue }
    $text = Read-Text $rel
    if ($text -match '(?i)http-equiv\s*=\s*["'']refresh') { $stubs.Add($rel) }
    else {
        $pages[$rel] = $text
        if ($text -match '(?is)<meta\b[^>]*\bname\s*=\s*["'']robots["''][^>]*\bcontent\s*=\s*["''][^"'']*noindex') { [void]$unlisted.Add($rel) }
    }
}
$readmes = [ordered]@{}
foreach ($rel in @('README.md') + @($readmeLangs.Keys)) { $readmes[$rel] = Read-Text $rel }

$failures = [System.Collections.Generic.List[string]]::new()
$counts = [ordered]@{}
function Add-Section([string]$name, [scriptblock]$body) {
    $before = $failures.Count
    & $body
    $counts[$name] = $failures.Count - $before
}

# ---- Helpers -------------------------------------------------------------------------
# Line numbers by binary search over each text's newline offsets, computed once per text.
$lineIndex = [System.Collections.Generic.Dictionary[object, int[]]]::new([System.Collections.Generic.ReferenceEqualityComparer]::Instance)
function Get-LineAt([string]$text, [int]$index) {
    $starts = $null
    if (-not $lineIndex.TryGetValue($text, [ref]$starts)) {
        $starts = [int[]]@(foreach ($m in [regex]::Matches($text, "`n")) { $m.Index })
        $lineIndex[$text] = $starts
    }
    $i = [Array]::BinarySearch($starts, $index)
    if ($i -lt 0) { $i = -bnot $i }
    return 1 + $i
}

function Get-UrlFor([string]$rel) {
    $p = $rel.Substring('docs/'.Length)
    if ($p -eq 'index.html') { return $siteBase }
    if ($p.EndsWith('/index.html')) { return $siteBase + $p.Substring(0, $p.Length - 'index.html'.Length) }
    return $siteBase + $p
}

# A standalone locale page (SP-0154, SP-0199): docs/de/..., docs/fr/..., docs/ru/... and docs/uk/... are
# written in one language and mirror the source page of the same path (PAGE-STYLE 3.9: a product landing
# publishes one standalone page per served locale; the uk page keys its spans with the ISO code while the
# stored sza-lang keeps its ua key).
function Get-PageLocale([string]$rel) {
    if ($rel -match '^docs/(de|fr|ru|uk)/') { return $Matches[1] }
    return $null
}
function Get-SourceRel([string]$rel) { return $rel -replace '^docs/(?:de|fr|ru|uk)/', 'docs/' }

# Replaces every match with blanks of the same length, so indexes and line numbers still hold.
function Clear-Regions([string]$text, [string]$pattern) {
    return [regex]::Replace($text, $pattern, { param($m) [regex]::Replace($m.Value, '[^\n]', ' ') })
}

# What a reader reads: markup, scripts, styles and code gone, entities decoded.
function Get-HtmlProse([string]$html) {
    $t = Clear-Regions $html '(?is)<(script|style|pre|code)\b.*?</\1\s*>'
    $t = Clear-Regions $t '(?s)<!--.*?-->'
    $t = Clear-Regions $t '(?s)<[^>]*>'
    return [Net.WebUtility]::HtmlDecode($t)
}

function Get-MarkdownProse([string]$md) {
    $out = [System.Text.StringBuilder]::new()
    $fence = $null
    foreach ($line in ($md -split "`n")) {
        if ($fence) {
            if ($line -match "^\s{0,3}$([regex]::Escape($fence))") { $fence = $null }
            [void]$out.Append("`n"); continue
        }
        if ($line -match '^\s{0,3}(```+|~~~+)') { $fence = $Matches[1]; [void]$out.Append("`n"); continue }
        $l = [regex]::Replace($line, '(`+)(?:(?!\1).)+?\1', '')
        $l = [regex]::Replace($l, '\]\([^)]*\)', ']')
        $l = [regex]::Replace($l, '<[^>]+>', '')
        [void]$out.Append($l).Append("`n")
    }
    return $out.ToString()
}

function Get-Fingerprint([string]$s) {
    $norm = ([regex]::Replace($s, '\s+', ' ')).Trim()
    $bytes = [Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($norm))
    return ([Convert]::ToHexString($bytes)).Substring(0, 16).ToLowerInvariant()
}

# The outermost data-l spans of a page, in order, as groups of siblings: two spans belong to one
# group when only whitespace separates them and the second one's language is not in it yet.
function Get-SpanGroups([string]$text) {
    $groups = [System.Collections.Generic.List[object]]::new()
    $depth = 0
    $open = $null
    $current = $null
    $lastEnd = -1
    foreach ($m in [regex]::Matches($text, '(?i)<span\b[^>]*>|</span\s*>')) {
        if ($m.Value.StartsWith('</')) {
            $depth--
            if ($open -and $depth -eq $open.Depth) {
                $inner = $text.Substring($open.InnerStart, $m.Index - $open.InnerStart)
                $gap = if ($lastEnd -ge 0 -and $open.Start -ge $lastEnd) { $text.Substring($lastEnd, $open.Start - $lastEnd) } else { 'x' }
                if (-not $current -or $gap.Trim() -or $current.Langs.Contains($open.Lang)) {
                    $current = @{ Line = (Get-LineAt $text $open.Start); Langs = [ordered]@{} }
                    $groups.Add($current)
                }
                $current.Langs[$open.Lang] = $inner
                $lastEnd = $m.Index + $m.Length
                $open = $null
            }
            continue
        }
        if (-not $open -and $m.Value -match 'data-l\s*=\s*["''](\w+)["'']') {
            $open = @{ Lang = $Matches[1]; Start = $m.Index; InnerStart = $m.Index + $m.Length; Depth = $depth }
        }
        $depth++
    }
    return , $groups
}

# README sections: what precedes the first "## " heading, then one per "## " heading.
function Get-ReadmeSections([string]$md) {
    $sections = [System.Collections.Generic.List[string]]::new()
    $sb = [System.Text.StringBuilder]::new()
    $fence = $null
    foreach ($line in ($md -split "`n")) {
        if (-not $fence -and $line -match '^\s{0,3}(```+|~~~+)') { $fence = $Matches[1] }
        elseif ($fence -and $line -match "^\s{0,3}$([regex]::Escape($fence))") { $fence = $null }
        elseif (-not $fence -and $line -match '^## ') { $sections.Add($sb.ToString()); [void]$sb.Clear() }
        [void]$sb.Append($line).Append("`n")
    }
    $sections.Add($sb.ToString())
    return , $sections
}

$groupsByPage = [ordered]@{}
foreach ($rel in $pages.Keys) { $groupsByPage[$rel] = Get-SpanGroups $pages[$rel] }
$guideJs = 'docs/guides/guide.js'
$groupsByPage[$guideJs] = Get-SpanGroups (Read-Text $guideJs)
# The languages one run of sibling spans must carry: a locale page is one language, the shared guide script
# carries every language (its labels are injected into runtime pages and into locale pages alike), and the
# landing root is the English page of the per-locale split (SP-0199) - one en span per group.
function Get-RequiredLangs([string]$rel) {
    $loc = Get-PageLocale $rel
    if ($loc) { return @($loc) }
    if ($englishOnly.ContainsKey($rel)) { return @('en') }
    if ($rel -eq $guideJs) { return $allLangs }
    if ($rel -eq 'docs/index.html') { return @('en') }
    return $siteLangs
}
$sectionsByReadme = [ordered]@{}
foreach ($rel in $readmes.Keys) { $sectionsByReadme[$rel] = Get-ReadmeSections $readmes[$rel] }

# ---- -Record ---------------------------------------------------------------------------
if ($Record) {
    $out = [ordered]@{
        '_about' = 'Translation freshness record (DOC-EXTERNAL-QUALITY rule 3). Rewritten by packaging/check-external-docs.ps1 -Record after the translations were read against the English; never edited by hand.'
        pages    = [ordered]@{}
        readmes  = [ordered]@{}
    }
    foreach ($rel in $groupsByPage.Keys) {
        $loc = Get-PageLocale $rel
        $units = @(if ($loc) {
            # A locale page is read against the runtime page it mirrors: unit i holds the source's English and its own text.
            $srcGroups = @($groupsByPage[(Get-SourceRel $rel)])
            for ($i = 0; $i -lt @($groupsByPage[$rel]).Count; $i++) {
                $u = [ordered]@{}
                if ($i -lt $srcGroups.Count -and $srcGroups[$i].Langs.Contains('en')) { $u['en'] = Get-Fingerprint $srcGroups[$i].Langs['en'] }
                if (@($groupsByPage[$rel])[$i].Langs.Contains($loc)) { $u[$loc] = Get-Fingerprint @($groupsByPage[$rel])[$i].Langs[$loc] }
                $u
            }
        } else {
            foreach ($g in $groupsByPage[$rel]) {
                $u = [ordered]@{}
                foreach ($l in (Get-RequiredLangs $rel)) { if ($g.Langs.Contains($l)) { $u[$l] = Get-Fingerprint $g.Langs[$l] } }
                $u
            }
        })
        $out.pages[$rel] = $units
    }
    $en = $sectionsByReadme['README.md']
    $units = @(for ($i = 0; $i -lt $en.Count; $i++) {
        $u = [ordered]@{ en = Get-Fingerprint $en[$i] }
        foreach ($f in $readmeLangs.Keys) { $s = $sectionsByReadme[$f]; if ($i -lt $s.Count) { $u[$readmeLangs[$f]] = Get-Fingerprint $s[$i] } }
        $u
    })
    $out.readmes['README.md'] = $units
    [IO.File]::WriteAllText($printsPath, (($out | ConvertTo-Json -Depth 6) -replace "`r`n", "`n") + "`n", [Text.UTF8Encoding]::new($false))
    Write-Host "  recorded  $(@($groupsByPage.Values | ForEach-Object { $_.Count } | Measure-Object -Sum).Sum) span groups, $($en.Count) README sections -> docs/translation-fingerprints.json"
    $prints = [IO.File]::ReadAllText($printsPath) | ConvertFrom-Json -AsHashtable
}

# ---- structure (rule 1) ---------------------------------------------------------------------
$terms = @($termbase.terms)
Add-Section 'structure' {
    # The guide set is held once per published locale: the runtime pages and each standalone locale tree.
    foreach ($prefix in 'docs/', 'docs/de/', 'docs/fr/') {
        $hub = "${prefix}guides/index.html"
        $glossary = "${prefix}guides/glossary.html"
        $topics = "${prefix}guides/topics.html"
        foreach ($need in $hub, $glossary, $topics) { if (-not $pages.Contains($need)) { $failures.Add("$need is not a declared public page") } }
        if ($pages.Contains($hub)) {
            foreach ($href in 'glossary.html', 'topics.html') { if ($pages[$hub] -notmatch "href=[""']$([regex]::Escape($href))[""'#]") { $failures.Add("$hub does not link $href") } }
        }
        if ($pages.Contains($topics)) {
            foreach ($rel in $pages.Keys) {
                if (-not $rel.StartsWith("${prefix}guides/") -or $rel -notmatch '/guides/([^/]+\.html)$' -or $rel -in $hub, $topics) { continue }
                $name = $Matches[1]
                if ($pages[$topics] -notmatch "href=[""']$([regex]::Escape($name))[""'#]") { $failures.Add("$topics does not index $name") }
            }
        }
        if ($pages.Contains($glossary)) {
            foreach ($t in $terms) { if ($pages[$glossary] -notmatch "id=[""']term-$([regex]::Escape($t.id))[""']") { $failures.Add("$glossary has no entry id=""term-$($t.id)"" for termbase term '$($t.id)'") } }
        }
    }
    # A locale tree mirrors the runtime page set exactly: a page in one and not the other is a language control that leads nowhere.
    foreach ($rel in @($pages.Keys)) {
        $loc = Get-PageLocale $rel
        if ($loc -and -not $pages.Contains((Get-SourceRel $rel))) { $failures.Add("$rel mirrors no runtime page ($(Get-SourceRel $rel) is not a public page)") }
        if (-not $loc -and -not $unlisted.Contains($rel) -and -not $englishOnly.ContainsKey($rel)) {
            foreach ($l in 'de', 'fr') { $m = $rel -replace '^docs/', "docs/$l/"; if (-not $pages.Contains($m)) { $failures.Add("$rel has no $l page at $m (the declared locale set is ru, en, ua, de, fr)") } }
        }
        if ($loc -and $englishOnly.ContainsKey((Get-SourceRel $rel))) { $failures.Add("$rel mirrors $(Get-SourceRel $rel), which is declared English only") }
    }
}

# ---- sitemap (rule 2) ------------------------------------------------------------------------
# docs/sitemap.xml is a render of packaging/write-sitemap.ps1, which maps the same page set (Get-UrlFor, stubs,
# noindex pages) and takes each lastmod from git. This section needs no git: the file must list the page set
# exactly, every lastmod must be a calendar date, and none may lie in the future (a commit date is the committer's
# local day, so tomorrow in UTC is the latest a real one can be). Whether a lastmod equals a commit date is the
# generator's business: a stale one is the normal state between a regeneration and a commit.
Add-Section 'sitemap' {
    $latestLastmod = [DateTime]::UtcNow.Date.AddDays(1)
    # Ordinal on purpose: GitHub Pages is case-sensitive, so a differently cased URL is a different (404) address.
    $want = [System.Collections.Generic.Dictionary[string, string]]::new([StringComparer]::Ordinal)
    foreach ($rel in $pages.Keys) { if (-not $unlisted.Contains($rel)) { $want[(Get-UrlFor $rel)] = $rel } }
    $seen = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    $ns = [System.Xml.XmlNamespaceManager]::new($sitemap.NameTable)
    $ns.AddNamespace('s', 'http://www.sitemaps.org/schemas/sitemap/0.9')
    foreach ($u in $sitemap.SelectNodes('/s:urlset/s:url', $ns)) {
        $loc = [string]$u.SelectSingleNode('s:loc', $ns).InnerText
        $mod = $u.SelectSingleNode('s:lastmod', $ns)
        if (-not $seen.Add($loc)) { $failures.Add("docs/sitemap.xml lists $loc twice"); continue }
        if ($u.SelectSingleNode('s:changefreq', $ns) -or $u.SelectSingleNode('s:priority', $ns)) { $failures.Add("docs/sitemap.xml entry $loc carries changefreq/priority, which the generator leaves out") }
        if (-not $want.ContainsKey($loc)) { $failures.Add("docs/sitemap.xml lists $loc, which is not a listed public page (a stub, a noindex page, or not on disk)") }
        if (-not $mod -or $mod.InnerText -notmatch '^\d{4}-\d{2}-\d{2}$') { $failures.Add("docs/sitemap.xml entry $loc has no yyyy-mm-dd lastmod") }
        else {
            $day = [DateTime]::MinValue
            if (-not [DateTime]::TryParseExact($mod.InnerText, 'yyyy-MM-dd', [Globalization.CultureInfo]::InvariantCulture, [Globalization.DateTimeStyles]::None, [ref]$day)) { $failures.Add("docs/sitemap.xml entry $loc has lastmod $($mod.InnerText), which is not a calendar date") }
            elseif ($day -gt $latestLastmod) { $failures.Add("docs/sitemap.xml entry $loc has lastmod $($mod.InnerText), in the future (run packaging/write-sitemap.ps1)") }
        }
    }
    foreach ($url in $want.Keys) { if (-not $seen.Contains($url)) { $failures.Add("$($want[$url]) is a public page absent from docs/sitemap.xml (run packaging/write-sitemap.ps1; it would add <loc>$url</loc>)") } }
    foreach ($s in $stubs) {
        if ((Read-Text $s) -notmatch "rel=[""']canonical[""'][^>]*href=[""']$([regex]::Escape($siteBase))(?:uk/)?[""']") { $failures.Add("$s is a redirect stub without a canonical link to its target") }
    }
}

# ---- seo (rule 5) ----------------------------------------------------------------------------
function Get-MetaContent([string]$head, [string]$attr, [string]$name) {
    foreach ($m in [regex]::Matches($head, '(?is)<meta\b[^>]*>')) {
        if ($m.Value -match "(?is)\b$attr\s*=\s*[""']$([regex]::Escape($name))[""']" -and $m.Value -match '(?is)\bcontent\s*=\s*"([^"]*)"') { return [Net.WebUtility]::HtmlDecode($Matches[1]) }
    }
    return $null
}
function Get-LinkHref([string]$head, [string]$pattern) {
    foreach ($m in [regex]::Matches($head, '(?is)<link\b[^>]*>')) {
        if ($m.Value -match $pattern -and $m.Value -match '(?is)\bhref\s*=\s*"([^"]*)"') { return $Matches[1] }
    }
    return $null
}
# Pixel size of a PNG from its IHDR chunk (8-byte signature, chunk length, 'IHDR', then width and height as
# big-endian 32-bit integers); $null when the file is not a PNG.
function Get-PngSize([string]$full) {
    $buf = [byte[]]::new(24)
    $fs = [IO.File]::OpenRead($full)
    try { $got = $fs.Read($buf, 0, 24) } finally { $fs.Dispose() }
    if ($got -lt 24) { return $null }
    $sig = 137, 80, 78, 71, 13, 10, 26, 10
    for ($i = 0; $i -lt 8; $i++) { if ($buf[$i] -ne $sig[$i]) { return $null } }
    if ([Text.Encoding]::ASCII.GetString($buf, 12, 4) -ne 'IHDR') { return $null }
    $w = [long]$buf[16] * 16777216 + [long]$buf[17] * 65536 + [long]$buf[18] * 256 + [long]$buf[19]
    $h = [long]$buf[20] * 16777216 + [long]$buf[21] * 65536 + [long]$buf[22] * 256 + [long]$buf[23]
    return @($w, $h)
}
# What structured data must not claim (PROMOTION section 3): a rating or review the page does not show, a rich-result
# type FileDO is not eligible for, and a version typed into a page instead of rendered from the release manifest.
$jsonLdBannedKeys = @('aggregateRating', 'review', 'softwareVersion')
$jsonLdBannedTypes = @('FAQPage', 'HowTo', 'Review', 'AggregateRating')
function Find-JsonLdBanned($node, [string]$path, [System.Collections.Generic.List[string]]$found) {
    if ($node -is [pscustomobject]) {
        foreach ($p in $node.PSObject.Properties) {
            $at = "$path.$($p.Name)"
            if ($p.Name -in $jsonLdBannedKeys) { $found.Add($at); continue }
            if ($p.Name -eq '@type') { foreach ($ty in @($p.Value)) { if ($ty -in $jsonLdBannedTypes) { $found.Add("$at=$ty") } } }
            Find-JsonLdBanned $p.Value $at $found
        }
    } elseif ($node -is [System.Collections.IEnumerable] -and $node -isnot [string]) {
        $i = 0
        foreach ($item in $node) { Find-JsonLdBanned $item "$path[$i]" $found; $i++ }
    }
}
$pngSizes = @{}
Add-Section 'seo' {
    foreach ($rel in $pages.Keys) {
        $text = $pages[$rel]
        $url = Get-UrlFor $rel
        $h = [regex]::Match($text, '(?is)<head\b.*?</head>')
        if (-not $h.Success) { $failures.Add("$rel has no <head>"); continue }
        $head = $h.Value
        $title = [regex]::Match($head, '(?is)<title>(.*?)</title>')
        $staticTitle = ''
        if (-not $title.Success) { $failures.Add("$rel has no <title>") }
        else {
            $t = [Net.WebUtility]::HtmlDecode($title.Groups[1].Value.Trim())
            $staticTitle = $t
            if ($t -notmatch 'FileDO') { $failures.Add("$rel <title> '$t' does not name FileDO") }
            if ($t.Length -ge 60) { $failures.Add("$rel <title> is $($t.Length) characters (under 60)") }
        }
        $desc = Get-MetaContent $head 'name' 'description'
        if (-not $desc) { $failures.Add("$rel has no meta description") }
        elseif ($desc.Length -ge 160) { $failures.Add("$rel meta description is $($desc.Length) characters (under 160)") }
        if ($head -match '(?is)<meta\b[^>]*\bname\s*=\s*["'']keywords["'']') { $failures.Add("$rel carries <meta name=""keywords""> (Google ignores it - PROMOTION section 3; remove it)") }
        $staticAlt = Get-MetaContent $head 'property' 'og:image:alt'
        if ($unlisted.Contains($rel)) {
            # A noindex page (the not-found page) has no canonical, share card or structured data: it must not be indexed at all.
            if ($head -match '(?is)<link\b[^>]*rel\s*=\s*"canonical"') { $failures.Add("$rel is noindex but declares a canonical") }
        } else {
            $canon = Get-LinkHref $head '(?i)rel\s*=\s*"canonical"'
            if ($canon -ne $url) { $failures.Add("$rel canonical is '$canon', want '$url'") }
            foreach ($p in 'og:type', 'og:url', 'og:title', 'og:description', 'og:image') {
                $v = Get-MetaContent $head 'property' $p
                if (-not $v) { $failures.Add("$rel has no $p") }
                elseif ($p -eq 'og:url' -and $v -ne $url) { $failures.Add("$rel og:url is '$v', want '$url'") }
                elseif ($p -eq 'og:image' -and $v -notmatch '^https://') { $failures.Add("$rel og:image is not an absolute https URL") }
            }
            if (-not (Get-MetaContent $head 'name' 'twitter:card')) { $failures.Add("$rel has no twitter:card") }
            # The share image is held to its file (PROMOTION section 3): the declared size is the PNG's own, and it has alt text.
            $ogImage = Get-MetaContent $head 'property' 'og:image'
            if (-not $staticAlt) { $failures.Add("$rel has no og:image:alt") }
            $ogDims = [ordered]@{}
            foreach ($name in 'og:image:width', 'og:image:height') {
                $v = Get-MetaContent $head 'property' $name
                if (-not $v) { $failures.Add("$rel has no $name") }
                elseif ($v -notmatch '^[1-9]\d*$') { $failures.Add("$rel $name is '$v', want an integer number of pixels") }
                else { $ogDims[$name] = [long]$v }
            }
            if ($ogImage -and $ogImage -match '^https://') {
                $assetsBase = $siteBase + 'assets/'
                if (-not $ogImage.StartsWith($assetsBase) -or $ogImage.Substring($assetsBase.Length) -notmatch '^[^/\\?#]+$') {
                    $failures.Add("$rel og:image '$ogImage' is not a file directly under $assetsBase (docs/assets/)")
                } else {
                    $assetRel = 'docs/assets/' + $ogImage.Substring($assetsBase.Length)
                    $png = Join-Path $root ($assetRel -replace '/', '\')
                    if (-not (Test-IsFile $png)) { $failures.Add("$rel og:image maps to $assetRel, which does not exist") }
                    else {
                        # GitHub Pages is case-sensitive, Windows is not: the name in the URL must be the file's own spelling.
                        if ((Get-FolderNames (Split-Path $png -Parent)) -cnotcontains (Split-Path $png -Leaf)) { $failures.Add("$rel og:image maps to $assetRel, but the file name differs in case (GitHub Pages is case-sensitive)") }
                        if (-not $pngSizes.ContainsKey($png)) { $pngSizes[$png] = Get-PngSize $png }
                        $size = $pngSizes[$png]
                        if (-not $size) { $failures.Add("$rel og:image maps to $assetRel, which is not a PNG (no IHDR chunk)") }
                        else {
                            if ($ogDims.Contains('og:image:width') -and $ogDims['og:image:width'] -ne $size[0]) { $failures.Add("$rel og:image:width is $($ogDims['og:image:width']), $assetRel is $($size[0]) pixels wide") }
                            if ($ogDims.Contains('og:image:height') -and $ogDims['og:image:height'] -ne $size[1]) { $failures.Add("$rel og:image:height is $($ogDims['og:image:height']), $assetRel is $($size[1]) pixels high") }
                        }
                    }
                }
            }
            # A runtime page is its own x-default; a locale page names the source page it mirrors. Every page
            # lists en, de and fr; the landing's five pages (SP-0199) also list each other under ru and uk.
            $loc = Get-PageLocale $rel
            $xdWant = if ($loc) { Get-UrlFor (Get-SourceRel $rel) } else { $url }
            $xd = Get-LinkHref $head '(?i)hreflang\s*=\s*"x-default"'
            if ($xd -ne $xdWant) { $failures.Add("$rel hreflang x-default is '$xd', want '$xdWant'") }
            $enAlt = Get-LinkHref $head '(?i)hreflang\s*=\s*"en"'
            if ($enAlt -ne $xdWant) { $failures.Add("$rel hreflang en is '$enAlt', want the runtime page '$xdWant'") }
            $srcForAlt = if ($loc) { Get-SourceRel $rel } else { $rel }
            $altLangs = if ((Get-SourceRel $srcForAlt) -eq 'docs/index.html') { @('de', 'fr', 'ru', 'uk') } elseif ($englishOnly.ContainsKey($srcForAlt)) { @() } else { @('de', 'fr') }
            if ($englishOnly.ContainsKey($srcForAlt)) {
                foreach ($l in 'de', 'fr') { if (Get-LinkHref $head "(?i)hreflang\s*=\s*""$l""") { $failures.Add("$rel declares hreflang $l but is declared English only") } }
            }
            foreach ($l in $altLangs) {
                $wantAlt = (Get-UrlFor $srcForAlt) -replace [regex]::Escape($siteBase), "$siteBase$l/"
                $alt = Get-LinkHref $head "(?i)hreflang\s*=\s*""$l"""
                if ($alt -ne $wantAlt) { $failures.Add("$rel hreflang $l is '$alt', want '$wantAlt'") }
            }
            if ($loc) {
                $htmlTag = [regex]::Match($text, '(?is)<html\b[^>]*>').Value
                if ($htmlTag -notmatch "\blang\s*=\s*""$loc""") { $failures.Add("$rel is a $loc page but its <html> lang is not '$loc'") }
                if ($htmlTag -notmatch "\bdata-page-lang\s*=\s*""$loc""") { $failures.Add("$rel is a $loc page but its <html> has no data-page-lang=""$loc""") }
                # A copied head keeps the English alt text: a locale page carries the alt of its own language.
                $srcRel = Get-SourceRel $rel
                if ($staticAlt -and $pages.Contains($srcRel)) {
                    $srcHead = [regex]::Match($pages[$srcRel], '(?is)<head\b.*?</head>').Value
                    if ((Get-MetaContent $srcHead 'property' 'og:image:alt') -eq $staticAlt) { $failures.Add("$rel og:image:alt equals the English alt of $srcRel; a $loc page carries its own language's alt") }
                }
            }
            $ld = [regex]::Matches($head, '(?is)<script\b[^>]*type\s*=\s*"application/ld\+json"[^>]*>(.*?)</script>')
            if (-not $ld.Count) { $failures.Add("$rel has no JSON-LD") }
            foreach ($m in $ld) {
                $j = $null
                try { $j = $m.Groups[1].Value | ConvertFrom-Json; if ([string]$j.'@context' -ne 'https://schema.org') { $failures.Add("$rel JSON-LD @context is not https://schema.org") } }
                catch { $failures.Add("$rel JSON-LD does not parse: $($_.Exception.Message)"); $j = $null }
                if ($null -eq $j) { continue }
                $banned = [System.Collections.Generic.List[string]]::new()
                Find-JsonLdBanned $j '$' $banned
                foreach ($flaw in $banned) { $failures.Add("$rel JSON-LD carries $flaw (aggregateRating, review, FAQPage, HowTo and softwareVersion are never claimed - PROMOTION section 3)") }
                # The block describes this page: its url is the page's URL and, on a locale page, its inLanguage is that locale.
                $ldUrl = $j.PSObject.Properties['url']
                if ($ldUrl -and [string]$ldUrl.Value -ne $url) { $failures.Add("$rel JSON-LD url is '$($ldUrl.Value)', want '$url'") }
                $ldLang = $j.PSObject.Properties['inLanguage']
                if ($loc -and $ldLang -and (@($ldLang.Value) -join ',') -ne $loc) { $failures.Add("$rel JSON-LD inLanguage is '$(@($ldLang.Value) -join ',')', want '$loc'") }
                # A JSON-LD image is the share image the page declares, so the two cannot drift apart.
                $ldImage = $j.PSObject.Properties['image']
                if ($ldImage) {
                    foreach ($item in @($ldImage.Value)) {
                        $iv = if ($item -is [string]) { $item } elseif ($item -and $item.PSObject.Properties['url']) { [string]$item.url } else { '' }
                        if ($iv -ne $ogImage) { $failures.Add("$rel JSON-LD image is '$iv', want the og:image '$ogImage'") }
                    }
                }
            }
        }
        # The per-locale text the page swaps in at runtime (guide.js guideMeta, the landing's meta).
        # A locale page is one language: its static title and description are all it has to say, and its guide script
        # keeps only its own entry.
        $loc = Get-PageLocale $rel
        $rt = [regex]::Match($text, '(?s)(?:window\.guideMeta|var meta)\s*=\s*\{(.*?)\n\s*\};')
        # The landing root is the static English page of the per-locale split (SP-0199): it swaps nothing.
        if (-not $rt.Success) { if (-not $loc -and $rel -ne 'docs/index.html' -and -not $englishOnly.ContainsKey($rel)) { $failures.Add("$rel has no runtime per-locale title and description") }; continue }
        # Share-card tags (og:* / twitter:*) must stay static per URL so crawlers and visitors see the same card.
        if ($text -match 'meta\[(?:property=["'']og:|name=["'']twitter:)[^\]]+\]\s*\)\s*\.content\s*=') { $failures.Add("$rel rewrites og:/twitter: share-card meta tags in JavaScript") }
        foreach ($l in $(if ($loc) { @($loc) } else { $siteLangs })) {
            $b = [regex]::Match($rt.Groups[1].Value, "(?s)\b$l\s*:\s*\{(.*?)\}")
            if (-not $b.Success) { $failures.Add("$rel runtime meta has no '$l' entry"); continue }
            $rtTitle = [regex]::Match($b.Groups[1].Value, '(?s)\b(?:t|title)\s*:\s*"([^"]*)"')
            $rtDesc = [regex]::Match($b.Groups[1].Value, '(?s)\b(?:d|description)\s*:\s*"([^"]*)"')
            if (-not $rtTitle.Success -or $rtTitle.Groups[1].Value -notmatch 'FileDO' -or $rtTitle.Groups[1].Value.Length -ge 60) { $failures.Add("$rel runtime $l title must name FileDO in under 60 characters: '$($rtTitle.Groups[1].Value)'") }
            if (-not $rtDesc.Success -or $rtDesc.Groups[1].Value.Length -lt 50 -or $rtDesc.Groups[1].Value.Length -ge 160) { $failures.Add("$rel runtime $l description must be a summary of 50-159 characters: $($rtDesc.Groups[1].Value.Length)") }
            # The page's own language (en on a runtime page) says in its runtime entry what the static head says.
            $ownLang = if ($loc) { $loc } else { 'en' }
            if ($l -eq $ownLang -and $rtDesc.Success -and $desc -and $rtDesc.Groups[1].Value -ne $desc) { $failures.Add("$rel runtime $l description differs from the static meta description") }
            if ($l -eq $ownLang -and $rtTitle.Success -and $staticTitle -and $rtTitle.Groups[1].Value -ne $staticTitle) { $failures.Add("$rel runtime $l title '$($rtTitle.Groups[1].Value)' differs from the static <title> '$staticTitle'") }
        }
    }
    # A redirect stub is no public page, yet a keywords meta there is the same dead weight.
    foreach ($s in $stubs) {
        if ((Read-Text $s) -match '(?is)<meta\b[^>]*\bname\s*=\s*["'']keywords["'']') { $failures.Add("$s carries <meta name=""keywords""> (Google ignores it - PROMOTION section 3; remove it)") }
    }
}

# ---- locales (rule 3) ------------------------------------------------------------------------
$groupTotal = 0
Add-Section 'locales' {
    foreach ($rel in $groupsByPage.Keys) {
        $recorded = @()
        if ($prints -and $prints.pages.ContainsKey($rel)) { $recorded = @($prints.pages[$rel]) }
        $loc = Get-PageLocale $rel
        $need = Get-RequiredLangs $rel
        $byEn = @{}
        $byLang = @{}
        foreach ($l in ($allLangs + @('uk'))) { $byLang[$l] = @{} }
        foreach ($u in $recorded) {
            if ($u.ContainsKey('en')) { $byEn[$u.en] = $true }
            foreach ($l in $byLang.Keys) { if ($u.ContainsKey($l)) { $byLang[$l][$u[$l]] = $true } }
        }
        $own = @($groupsByPage[$rel])
        $srcGroups = @()
        if ($loc) {
            # A locale page mirrors its runtime page span for span: the same number of groups, in the same order.
            $srcGroups = @($groupsByPage[(Get-SourceRel $rel)])
            if ($own.Count -ne $srcGroups.Count) { $failures.Add("$rel has $($own.Count) span groups, $(Get-SourceRel $rel) has $($srcGroups.Count) - the locale page must mirror it") }
        }
        for ($i = 0; $i -lt $own.Count; $i++) {
            $g = $own[$i]
            $script:groupTotal++
            $missing = @($need | Where-Object { -not $g.Langs.Contains($_) })
            $extra = @($g.Langs.Keys | Where-Object { $_ -notin $need })
            if ($missing.Count -or $extra.Count) {
                $failures.Add("${rel}:$($g.Line) span group has $((@($g.Langs.Keys)) -join '/'), needs $($need -join '/') exactly once")
                continue
            }
            # On a runtime page the en span opens every group, so a reader without script or CSS - a crawler - meets
            # the page's own language first, never the Russian (PAGE-STYLE section 6: without script the page is English).
            if (-not $loc -and @($g.Langs.Keys)[0] -ne 'en') { $failures.Add("${rel}:$($g.Line) span group opens with '$(@($g.Langs.Keys)[0])'; on a runtime page the en span comes first") }
            if ($loc) {
                if ($i -ge $srcGroups.Count -or -not $srcGroups[$i].Langs.Contains('en')) { continue }
                $en = Get-Fingerprint $srcGroups[$i].Langs['en']
                if ($byEn.ContainsKey($en)) { continue }
                if ($byLang[$loc].ContainsKey((Get-Fingerprint $g.Langs[$loc]))) { $failures.Add("${rel}:$($g.Line) the English of $(Get-SourceRel $rel) changed and $loc did not - stale translation") }
                else { $failures.Add("${rel}:$($g.Line) new or changed text is not recorded - read the translation, then run with -Record") }
                continue
            }
            $en = Get-Fingerprint $g.Langs['en']
            if ($byEn.ContainsKey($en)) { continue }
            $stale = @($need | Where-Object { $_ -ne 'en' -and $byLang[$_].ContainsKey((Get-Fingerprint $g.Langs[$_])) })
            if ($stale.Count) { $failures.Add("${rel}:$($g.Line) the English changed and $($stale -join ', ') did not - stale translation") }
            else { $failures.Add("${rel}:$($g.Line) new or changed text is not recorded - read the translations, then run with -Record") }
        }
    }
    $en = $sectionsByReadme['README.md']
    $recorded = @()
    if ($prints -and $prints.readmes.ContainsKey('README.md')) { $recorded = @($prints.readmes['README.md']) }
    foreach ($f in $readmeLangs.Keys) {
        if ($sectionsByReadme[$f].Count -ne $en.Count) { $failures.Add("$f has $($sectionsByReadme[$f].Count - 1) '## ' sections, README.md has $($en.Count - 1)") }
    }
    for ($i = 0; $i -lt $en.Count; $i++) {
        $head = if ($i -eq 0) { '(top)' } else { ($en[$i] -split "`n")[0].Trim() }
        $cur = Get-Fingerprint $en[$i]
        if ($i -lt $recorded.Count -and $recorded[$i].en -eq $cur) { continue }
        $stale = @(foreach ($f in $readmeLangs.Keys) {
            $l = $readmeLangs[$f]
            if ($i -lt $recorded.Count -and $i -lt $sectionsByReadme[$f].Count -and $recorded[$i].ContainsKey($l) -and $recorded[$i][$l] -eq (Get-Fingerprint $sectionsByReadme[$f][$i])) { $f }
        })
        if ($stale.Count) { $failures.Add("README.md section $i $head changed and $($stale -join ', ') did not - stale translation") }
        else { $failures.Add("README.md section $i $head is not recorded - read the translations, then run with -Record") }
    }
}

# ---- terms (rule 4) --------------------------------------------------------------------------
# Prose per locale, with where it came from, so a hit names file and line.
$prose = @{}
foreach ($l in 'en', 'ru', 'ua', 'de', 'fr') { $prose[$l] = [System.Collections.Generic.List[object]]::new() }
foreach ($rel in $groupsByPage.Keys) {
    foreach ($g in $groupsByPage[$rel]) {
        foreach ($l in $g.Langs.Keys) {
            $pk = if ($l -eq 'uk') { 'ua' } else { $l }
            if ($prose.ContainsKey($pk)) { $prose[$pk].Add(@{ Where = "${rel}:$($g.Line)"; Text = (Get-HtmlProse $g.Langs[$l]) }) }
        }
    }
}
$prose['en'].Add(@{ Where = 'README.md'; Text = (Get-MarkdownProse $readmes['README.md']) })
foreach ($f in $readmeLangs.Keys) { $prose[$readmeLangs[$f]].Add(@{ Where = $f; Text = (Get-MarkdownProse $readmes[$f]) }) }

Add-Section 'terms' {
    foreach ($t in $terms) {
        foreach ($l in @($t.forms.PSObject.Properties.Name)) {
            if (-not $prose.ContainsKey($l)) { $failures.Add("docs/termbase.json term '$($t.id)' has a form for unknown locale '$l'"); continue }
            $re = "(?i)(?<![\p{L}\p{Nd}])$([regex]::Escape([string]$t.forms.$l))"
            if (-not @($prose[$l] | Where-Object { $_.Text -match $re }).Count) { $failures.Add("docs/termbase.json term '$($t.id)': the $l form '$($t.forms.$l)' is used nowhere in the $l corpus") }
        }
        if (-not $t.PSObject.Properties['forbidden']) { continue }
        foreach ($l in @($t.forbidden.PSObject.Properties.Name)) {
            foreach ($bad in @($t.forbidden.$l)) {
                $re = [regex]::new("(?<![\p{L}\p{Nd}])(?:$bad)", 'IgnoreCase')
                foreach ($p in $prose[$l]) {
                    foreach ($m in $re.Matches($p.Text)) {
                        $where = if ($p.Where -match ':\d+$') { $p.Where } else { "$($p.Where):$(Get-LineAt $p.Text $m.Index)" }
                        $failures.Add("$where '$($m.Value)' is a forbidden $l synonym (term '$($t.id)': $($t.concept))")
                    }
                }
            }
        }
    }
}

# PRODUCT-IDENTITY rule 11: the product's picture has an empty alt where the product's name stands beside it as
# text, and names the product where it stands alone. An empty alt is right for one picture only - a site.identity
# rendition of the identity manifest - and only while the name is the first text after it: the name is reached
# through opening tags alone, so it sits in the same element as the picture and no other text comes between.
function Test-IdentityBesideName([string]$rel, [string]$text, [System.Text.RegularExpressions.Match]$m) {
    if (-not $productName -or $m.Value -notmatch '(?is)\bsrc\s*=\s*"([^"]+)"') { return $false }
    $src = $Matches[1]
    if ($src -match '^[a-z]+:|^//') { return $false }
    $target = [IO.Path]::GetRelativePath($root, [IO.Path]::GetFullPath((Join-Path $root (Join-Path (Split-Path $rel) $src)))) -replace '\\', '/'
    if (-not $identityMark.Contains($target)) { return $false }
    $after = $text.Substring($m.Index + $m.Length)
    $next = $after.IndexOf('<img', [StringComparison]::OrdinalIgnoreCase)
    if ($next -ge 0) { $after = $after.Substring(0, $next) }
    $beside = $after -match ("(?is)^(?:\s|<[a-z][^>]*>)*(?-i:" + [regex]::Escape($productName) + ')(?![\p{L}\p{Nd}])')
    return $beside
}

# ---- screens (rule 6) ------------------------------------------------------------------------
$imgTotal = 0
Add-Section 'screens' {
    # Every local picture the pages name is asked in one batch ahead of the per-picture checks below.
    Resolve-IsFile @(foreach ($rel in $pages.Keys) {
        foreach ($m in [regex]::Matches($pages[$rel], '(?is)<img\b[^>]*?\bsrc\s*=\s*"([^"]+)"')) {
            $src = $m.Groups[1].Value
            if ($src -notmatch '^[a-z]+:|^//') { Join-Path $root ([IO.Path]::GetRelativePath($root, [IO.Path]::GetFullPath((Join-Path $root (Join-Path (Split-Path $rel) $src)))) -replace '\\', '/') }
        }
    })
    foreach ($rel in $pages.Keys) {
        $text = $pages[$rel]
        $imgs = [regex]::Matches($text, '(?is)<img\b[^>]*>')
        $script:imgTotal += $imgs.Count
        if ($text -match '(?is)<main\b[^>]*\bdata-ui-steps\b' -and -not $imgs.Count) { $failures.Add("$rel is a multi-step UI guide (data-ui-steps) with no screenshot") }
        foreach ($m in $imgs) {
            $line = Get-LineAt $text $m.Index
            $altText = if ($m.Value -match '(?is)\balt\s*=\s*"([^"]*)"') { $Matches[1] } else { $null }
            if ($null -eq $altText) { $failures.Add("${rel}:$line <img> has no alt text") }
            elseif ($altText -notmatch '\S' -and -not (Test-IdentityBesideName $rel $text $m)) { $failures.Add("${rel}:$line <img> has an empty alt - only the site.identity picture with the product's name as text beside it takes one (PRODUCT-IDENTITY rule 11)") }
            if ($m.Value -notmatch '(?is)\bwidth\s*=\s*"\d+"' -or $m.Value -notmatch '(?is)\bheight\s*=\s*"\d+"') { $failures.Add("${rel}:$line <img> has no width and height") }
            if ($m.Value -notmatch '(?is)\bsrc\s*=\s*"([^"]+)"') { $failures.Add("${rel}:$line <img> has no src"); continue }
            $src = $Matches[1]
            if ($src -match '^[a-z]+:|^//') { $failures.Add("${rel}:$line <img> '$src' is remote - vendor it under docs/assets/"); continue }
            $target = [IO.Path]::GetRelativePath($root, [IO.Path]::GetFullPath((Join-Path $root (Join-Path (Split-Path $rel) $src)))) -replace '\\', '/'
            if ($target -notmatch '^docs/assets/') { $failures.Add("${rel}:$line <img> '$src' is not under docs/assets/") }
            elseif (-not (Test-IsFile (Join-Path $root $target))) { $failures.Add("${rel}:$line <img> '$src' -> $target does not exist") }
            elseif ($target -match '\.png$' -and $m.Value -match '(?is)\bwidth\s*=\s*"(\d+)"' -and ($w = [int]$Matches[1]) -and $m.Value -match '(?is)\bheight\s*=\s*"(\d+)"') {
                # A re-taken capture at another size would otherwise be stretched silently: IHDR holds the truth.
                $hgt = [int]$Matches[1]
                $png = [IO.File]::ReadAllBytes((Join-Path $root $target))
                $pw = [int]$png[16] * 16777216 + [int]$png[17] * 65536 + [int]$png[18] * 256 + [int]$png[19]
                $ph = [int]$png[20] * 16777216 + [int]$png[21] * 65536 + [int]$png[22] * 256 + [int]$png[23]
                if ($pw -ne $w -or $ph -ne $hgt) { $failures.Add("${rel}:$line <img> '$src' says ${w}x$hgt, the file is ${pw}x$ph") }
            }
        }
    }
}

# ---- addresses (SITE-STRUCTURE rule 8, SP-0153) --------------------------------------------------
$heldTotal = 0
Add-Section 'addresses' {
    if ([string]$held.base -ne $siteBase) { $failures.Add("packaging/site-held-addresses.json base is '$($held.base)', want '$siteBase'") }
    $byUrl = @{}
    foreach ($rel in $pages.Keys) { $byUrl[(Get-UrlFor $rel)] = $rel }
    foreach ($rel in $stubs) { $byUrl[(Get-UrlFor $rel)] = $rel }   # a forwarder answers too

    # What each listed surface holds: address (relative to the base) -> line of its first mention.
    $addrRe = [regex]::new('https://serzhyale\.github\.io/FileDO(?:/[^\s)"''<>\]`\\|]*)?')
    $surfaces = [ordered]@{}
    $surfaceDirs = @(@($held.surfaces) | ForEach-Object { Split-Path (Join-Path $root $_) -Parent } | Sort-Object -Unique)
    $goneDirs = @(if ($surfaceDirs.Count) { Get-FileDoMissingPath -Path $surfaceDirs })
    $surfaceQueries = @(foreach ($g in @($held.surfaces)) {
        $dir = Split-Path (Join-Path $root $g) -Parent
        if ($goneDirs -notcontains $dir) { @{ Path = $dir; Name = (Split-Path $g -Leaf) } }
    })
    $surfaceLists = if ($surfaceQueries.Count) { Get-FileDoListingSet -Query $surfaceQueries } else { , @() }
    $next = 0
    foreach ($g in @($held.surfaces)) {
        $dir = Split-Path (Join-Path $root $g) -Parent
        $files = @(if ($goneDirs -notcontains $dir) { $surfaceLists[$next++] | ForEach-Object { [IO.FileInfo]$_ } })
        if (-not $files.Count) { $failures.Add("packaging/site-held-addresses.json surface '$g' matches no file"); continue }
        foreach ($f in $files) {
            $rel = [IO.Path]::GetRelativePath($root, $f.FullName) -replace '\\', '/'
            $text = [IO.File]::ReadAllText($f.FullName)
            $held1 = [ordered]@{}
            foreach ($m in $addrRe.Matches($text)) {
                $v = $m.Value.TrimEnd('.', ',', ';', ':', '!', '?')
                $a = if ($v.Length -lt $siteBase.Length) { '' } else { $v.Substring($siteBase.Length) }
                if (-not $held1.Contains($a)) { $held1[$a] = Get-LineAt $text $m.Index }
            }
            $surfaces[$rel] = $held1
        }
    }

    $listed = @{}
    foreach ($e in @($held.addresses)) {
        $addr = [string]$e.address
        $label = "$siteBase$addr"
        if ($listed.ContainsKey($addr)) { $failures.Add("packaging/site-held-addresses.json lists $label twice"); continue }
        $listed[$addr] = $true
        $script:heldTotal++
        $page, $anchor = if ($addr.Contains('#')) { $addr.Substring(0, $addr.IndexOf('#')), $addr.Substring($addr.IndexOf('#') + 1) } else { $addr, '' }
        # A query picks the language of a trilingual guide (?lang=ru|uk|en, the SITE-STRUCTURE rule 11
        # resolver, FILEDO-0247); the page that answers is the one before it.
        if ($page.Contains('?')) { $page = $page.Substring(0, $page.IndexOf('?')) }
        $rel = $byUrl[$siteBase + $page]
        if (-not $rel) { $failures.Add("$label answers no public page and no forwarder stub") }
        elseif ($anchor) {
            if (-not $pages.Contains($rel)) { $failures.Add("$label names an anchor on $rel, which is a forwarder stub") }
            elseif ($pages[$rel] -notmatch "(?i)\b(?:id|name)\s*=\s*[""']$([regex]::Escape($anchor))[""']") { $failures.Add("$label : $rel has no id=""$anchor""") }
        }
        if (-not @($e.heldBy).Count) { $failures.Add("packaging/site-held-addresses.json entry $label names no holder") }
        foreach ($h in @($e.heldBy)) {
            if (-not $surfaces.Contains($h)) { $failures.Add("$label is said to be held by $h, which is not a file of a listed surface") }
            elseif (-not $surfaces[$h].Contains($addr)) { $failures.Add("$h no longer holds $label - drop it from heldBy, or drop the entry") }
        }
    }
    foreach ($h in $surfaces.Keys) {
        foreach ($a in $surfaces[$h].Keys) {
            if (-not $listed.ContainsKey($a)) { $failures.Add("${h}:$($surfaces[$h][$a]) holds $siteBase$a, which packaging/site-held-addresses.json does not list") }
            elseif (-not (@(($held.addresses | Where-Object { [string]$_.address -eq $a }).heldBy) -contains $h)) { $failures.Add("${h}:$($surfaces[$h][$a]) holds $siteBase$a, but the list does not name $h as a holder") }
        }
    }
}

# ---- positioning (SITE-REPRESENTATION rules 1 and 2, SP-0157) -------------------------------------
$positioningRegions = 0
Add-Section 'positioning' {
    $src = 'packaging/positioning-source.json'
    $ids = @($positioning.pillars | ForEach-Object { [string]$_.id })
    if (-not $ids.Count) { $failures.Add("$src lists no pillar"); return }
    if (@($ids | Select-Object -Unique).Count -ne $ids.Count) { $failures.Add("$src repeats a pillar id") }
    foreach ($s in @($positioning.surfaces)) {
        $file = [string]$s.file
        $full = Join-Path $root $file
        if (-not (Test-IsFile $full)) { $failures.Add("$src surface $file is not a file"); continue }
        $text = [IO.File]::ReadAllText($full)
        $anchors = $s.anchors
        $allowed = if ($s.PSObject.Properties.Name -contains 'allowMissing') { @($s.allowMissing | ForEach-Object { [string]$_ }) } else { @() }
        foreach ($k in $anchors.PSObject.Properties.Name) { if ($ids -notcontains $k) { $failures.Add("$src surface $file anchors the unknown pillar '$k'") } }
        $owed = @($ids | Select-Object -First ([int]$s.names) | Where-Object { $allowed -notcontains $_ })
        foreach ($scope in @($s.scopes)) {
            $m = [regex]::Match($text, [string]$scope)
            if (-not $m.Success) { $failures.Add("${file}: the region /$scope/ of the positioning source is not found"); continue }
            $script:positioningRegions++
            $at = "${file}:$(Get-LineAt $text $m.Index)"
            $span = @{}   # pillar id -> first and last index of its words in the region
            foreach ($id in $ids) {
                if ($anchors.PSObject.Properties.Name -notcontains $id) { continue }
                $hits = [regex]::Matches($m.Value, [string]$anchors.$id)
                if ($hits.Count) { $span[$id] = @($hits[0].Index, $hits[$hits.Count - 1].Index) }
            }
            foreach ($id in $owed) {
                if (-not $span.ContainsKey($id)) { $failures.Add("$at does not name the pillar '$id', which the positioning source puts in its first $($s.names)") }
            }
            $prev = $null
            foreach ($id in $ids) {
                if (-not $span.ContainsKey($id)) { continue }
                if ($prev -and $span[$id][0] -lt $span[$prev][1]) { $failures.Add("$at names '$id' before it is done with '$prev' - the order is $($ids -join ', ')") }
                $prev = $id
            }
        }
    }
}

# ---- tags, claims and the lead (PROMOTION section 4 item 5, SP-0166 P4) ---------------------------------
# The words and the wording are owned by packaging/positioning-source.json (lead, tagline, localized,
# tagDenyList, claimDenyList); this block only reads the fields of the channels and holds them to it. It reads
# winget/*.locale.*.yaml, msix/listing/*.txt, README*.md and the Scoop manifests and Chocolatey nuspecs the
# caller named. No competitor name is on any list - the source is tracked and public.
$tagsSrc = 'packaging/positioning-source.json'
$tagFieldCount = 0
$claimTextCount = 0
$leadCount = 0

function Get-Prop($obj, [string]$name) {
    if ($null -eq $obj) { return $null }
    $p = $obj.PSObject.Properties[$name]
    if ($p) { return $p.Value }
    return $null
}
# The code a locale file or manifest carries -> the code the site, the READMEs and the termbase use (uk is ua).
function Get-LocaleKey([string]$code) {
    $c = $code.ToLowerInvariant()
    if ($c.Length -gt 2) { $c = $c.Substring(0, 2) }
    if ($c -eq 'uk') { return 'ua' }
    return $c
}
function Format-At([string]$file, [int]$line) {
    if ($line -gt 0) { return "${file}:$line" }
    return $file
}
# A tag is compared lower-case with every run of space, hyphen and underscore as one space.
function ConvertTo-TagForm([string]$s) { return [regex]::Replace($s.Trim().ToLowerInvariant(), '[\s_-]+', ' ') }
# A lead is compared by its letters and digits alone, case ignored.
function ConvertTo-LeadKey([string]$s) { return ([regex]::Replace($s.ToLowerInvariant(), '[^\p{L}\p{Nd}]+', ' ')).Trim() }
function Get-NamedLine([string]$text, [string]$pattern) {
    $m = [regex]::Match($text, $pattern)
    if ($m.Success) { return (Get-LineAt $text $m.Index) }
    return 0
}

# winget locale manifest: Tags, ShortDescription and Description with the line each starts on (block scalars and
# block lists; flow lists too).
function ConvertFrom-YamlScalar([string]$v) {
    $v = $v.Trim()
    if ($v.Length -ge 2 -and (($v[0] -eq '"' -and $v[$v.Length - 1] -eq '"') -or ($v[0] -eq "'" -and $v[$v.Length - 1] -eq "'"))) { return $v.Substring(1, $v.Length - 2) }
    return $v
}
function Read-WingetLocale([string]$rel) {
    $lines = [regex]::Split((Read-Text $rel), "\r?\n")
    $r = @{ Rel = $rel; Tags = [System.Collections.Generic.List[object]]::new(); HasTags = $false; Short = $null; Desc = $null; Loc = '' }
    for ($i = 0; $i -lt $lines.Count; $i++) {
        $m = [regex]::Match($lines[$i], '^(ShortDescription|Description|Tags):[ \t]*(.*?)[ \t]*$')
        if (-not $m.Success) { continue }
        $key = $m.Groups[1].Value
        $rest = $m.Groups[2].Value
        if ($key -eq 'Tags') {
            $r.HasTags = $true
            if ($rest.StartsWith('[')) {
                foreach ($t in $rest.Trim([char[]]'[]').Split(',')) { if ($t.Trim()) { $r.Tags.Add(@{ Value = (ConvertFrom-YamlScalar $t); Line = $i + 1 }) } }
            } else {
                for ($j = $i + 1; $j -lt $lines.Count; $j++) {
                    # A comment or a blank line inside the sequence does not end it: the tags after it are still the manifest's.
                    if ($lines[$j] -match '^[ \t]*(#.*)?$') { continue }
                    $tm = [regex]::Match($lines[$j], '^[ \t]*-[ \t]*(.*?)[ \t]*$')
                    if (-not $tm.Success) { break }
                    $r.Tags.Add(@{ Value = (ConvertFrom-YamlScalar $tm.Groups[1].Value); Line = $j + 1 })
                }
            }
            continue
        }
        $field = if ($key -eq 'ShortDescription') { 'Short' } else { 'Desc' }
        if ($rest -match '^[|>][+-]?\d*$') {
            $buf = [System.Collections.Generic.List[string]]::new()
            for ($j = $i + 1; $j -lt $lines.Count -and ($lines[$j] -eq '' -or $lines[$j] -match '^[ \t]'); $j++) { $buf.Add($lines[$j].Trim()) }
            $r[$field] = @{ Value = (($buf -join "`n").Trim()); Line = $i + 2 }
        } else {
            $r[$field] = @{ Value = (ConvertFrom-YamlScalar $rest); Line = $i + 1 }
        }
    }
    return $r
}
$wingetDir = Join-Path $root 'winget'
if (-not (Test-FileDoPath -Path $wingetDir -PathType Container)) { Stop-Unverified 'winget/ is missing' }
$wingetLocales = @(foreach ($f in (@(Get-FileDoListing -Path $wingetDir -Name '*.locale.*.yaml' | ForEach-Object { [IO.FileInfo]$_ }) | Sort-Object Name)) {
    $w = Read-WingetLocale "winget/$($f.Name)"
    $w.Loc = Get-LocaleKey ([regex]::Match($f.Name, '\.locale\.([A-Za-z]+)').Groups[1].Value)
    $w
})

# Store listing source: name -> value and the line the value starts on, read the way msix/build-store-listing-csv.ps1
# reads it (a line starting with # is a comment); shared.txt fields are the default of every locale file.
function Read-ListingFields([string]$rel) {
    $fields = [ordered]@{}
    $name = $null
    $buf = [System.Collections.Generic.List[string]]::new()
    $first = 0
    $n = 0
    foreach ($line in [regex]::Split((Read-Text $rel), "\r?\n")) {
        $n++
        if ($line -match '^@@(\w+)\s*$') {
            if ($name) { $fields[$name] = @{ Value = (($buf -join "`n").Trim()); Line = $first; File = $rel } }
            $name = $Matches[1]
            $buf.Clear()
            $first = 0
        } elseif ($name -and $line -notmatch '^#') {
            $buf.Add($line)
            if (-not $first -and $line.Trim()) { $first = $n }
        }
    }
    if ($name) { $fields[$name] = @{ Value = (($buf -join "`n").Trim()); Line = $first; File = $rel } }
    return $fields
}
$listingDir = Join-Path $root 'msix\listing'
if (-not (Test-FileDoPath -Path $listingDir -PathType Container)) { Stop-Unverified 'msix/listing/ is missing' }
$sharedFields = if (Test-FileDoPath -Path (Join-Path $listingDir 'shared.txt')) { Read-ListingFields 'msix/listing/shared.txt' } else { [ordered]@{} }
$listings = [ordered]@{}
foreach ($f in (@(Get-FileDoListing -Path $listingDir -Name '*.txt' | ForEach-Object { [IO.FileInfo]$_ }) | Where-Object { $_.Name -ne 'shared.txt' } | Sort-Object Name)) {
    $eff = [ordered]@{}
    foreach ($k in $sharedFields.Keys) { $eff[$k] = $sharedFields[$k] }
    $mine = Read-ListingFields "msix/listing/$($f.Name)"
    foreach ($k in $mine.Keys) { $eff[$k] = $mine[$k] }
    $listings[[IO.Path]::GetFileNameWithoutExtension($f.Name)] = $eff
}

# The rules, built once per locale. Deny-list words match from a word start of the tag in its normalised form; the
# termbase fragments are the regular expressions of the 'terms' step (English always, plus the field's own locale);
# claim patterns match as whole words.
$denyByLocale = @{}
function Get-DenyRules([string]$loc) {
    if ($denyByLocale.ContainsKey($loc)) { return , $denyByLocale[$loc] }
    $rules = [System.Collections.Generic.List[object]]::new()
    $seen = [System.Collections.Generic.HashSet[string]]::new()
    $deny = Get-Prop $positioning 'tagDenyList'
    $sets = @(@{ Name = 'words'; Obj = (Get-Prop $deny 'words') })
    $own = Get-Prop (Get-Prop $deny 'locale') $loc
    if ($own) { $sets += @{ Name = "locale.$loc"; Obj = $own } }
    foreach ($s in $sets) {
        if ($null -eq $s.Obj) { continue }
        foreach ($p in $s.Obj.PSObject.Properties) {
            $form = ConvertTo-TagForm $p.Name
            if (-not $seen.Add($form)) { continue }
            $rules.Add(@{ Word = $p.Name; Why = [string]$p.Value; From = "tagDenyList.$($s.Name)"; Re = [regex]::new("(?<![\p{L}\p{Nd}])$([regex]::Escape($form))") })
        }
    }
    $denyByLocale[$loc] = $rules
    return , $rules
}
$termRulesByLocale = @{}
function Get-TermbaseRules([string]$loc) {
    if ($termRulesByLocale.ContainsKey($loc)) { return , $termRulesByLocale[$loc] }
    $rules = [System.Collections.Generic.List[object]]::new()
    foreach ($t in $terms) {
        if (-not $t.PSObject.Properties['forbidden']) { continue }
        foreach ($l in @('en', $loc) | Select-Object -Unique) {
            $frag = $t.forbidden.PSObject.Properties[$l]
            if (-not $frag) { continue }
            foreach ($bad in @($frag.Value)) {
                $rules.Add(@{ Locale = $l; Term = [string]$t.id; Concept = [string]$t.concept; Re = [regex]::new("(?<![\p{L}\p{Nd}])(?:$bad)", 'IgnoreCase') })
            }
        }
    }
    $termRulesByLocale[$loc] = $rules
    return , $rules
}
$claimByLocale = @{}
function Get-ClaimRules([string]$loc) {
    if ($claimByLocale.ContainsKey($loc)) { return , $claimByLocale[$loc] }
    $rules = [System.Collections.Generic.List[object]]::new()
    $claims = Get-Prop $positioning 'claimDenyList'
    foreach ($set in @('all', $loc) | Select-Object -Unique) {
        $obj = Get-Prop $claims $set
        if ($null -eq $obj) { continue }
        foreach ($p in $obj.PSObject.Properties) {
            $rules.Add(@{ Pattern = $p.Name; Why = [string]$p.Value; From = "claimDenyList.$set"; Re = [regex]::new("(?<![\p{L}\p{Nd}])(?:$($p.Name))(?![\p{L}\p{Nd}])", 'IgnoreCase') })
        }
    }
    $claimByLocale[$loc] = $rules
    return , $rules
}

# One tag or search term against the deny-list and the termbase: the first hit of each is reported, naming the
# place, the field and the word.
function Test-TagText([string]$text, [string]$loc, [string]$at, [string]$what) {
    if (-not $text.Trim()) { return }
    $script:tagFieldCount++
    $form = ConvertTo-TagForm $text
    foreach ($r in (Get-DenyRules $loc)) {
        if ($r.Re.IsMatch($form)) { $failures.Add("$at $what '$text' is banned by the tag deny-list entry '$($r.Word)' ($tagsSrc $($r.From); any word that starts with the entry is banned): $($r.Why)"); break }
    }
    foreach ($r in (Get-TermbaseRules $loc)) {
        $m = $r.Re.Match($text)
        if (-not $m.Success) { $m = $r.Re.Match($form) }
        if ($m.Success) { $failures.Add("$at $what '$text' contains '$($m.Value)', a forbidden $($r.Locale) fragment of docs/termbase.json (term '$($r.Term)': $($r.Concept))"); break }
    }
}
# One description against the banned claims: every hit is reported with the line it sits on.
function Test-ClaimText([string]$text, [string]$loc, [string]$file, [int]$line, [string]$what) {
    if (-not $text.Trim()) { return }
    $script:claimTextCount++
    foreach ($r in (Get-ClaimRules $loc)) {
        foreach ($m in $r.Re.Matches($text)) {
            $at = Format-At $file $(if ($line -gt 0) { $line + ([regex]::Matches($text.Substring(0, $m.Index), "`n")).Count } else { 0 })
            $failures.Add("$at $what says '$($m.Value)', banned claim wording /$($r.Pattern)/ ($tagsSrc $($r.From)): $($r.Why)")
        }
    }
}

Add-Section 'tags' {
    $deny = Get-Prop $positioning 'tagDenyList'
    if ($null -eq (Get-Prop $deny 'words')) { $failures.Add("$tagsSrc has no tagDenyList.words (SP-0166 P4)"); return }
    # Keep the encryption pin from SP-0166 criterion 12. FILEDO-0381 ships a two-panel file manager.
    $denyForms = @((Get-Prop $deny 'words').PSObject.Properties | ForEach-Object { ConvertTo-TagForm $_.Name })
    if ($denyForms -notcontains 'encryption') { $failures.Add("$tagsSrc tagDenyList.words lacks 'encryption', which SP-0166 criterion 12 names") }
    foreach ($pin in @(@('ru', 'шифр'), @('ua', 'шифр'), @('de', 'verschlüssel'), @('fr', 'chiffr'))) {
        $own = Get-Prop (Get-Prop $deny 'locale') $pin[0]
        $ownForms = if ($null -eq $own) { @() } else { @($own.PSObject.Properties | ForEach-Object { ConvertTo-TagForm $_.Name }) }
        if (-not @($ownForms | Where-Object { $_.StartsWith($pin[1]) }).Count) { $failures.Add("$tagsSrc tagDenyList.locale.$($pin[0]) lacks '$($pin[1])'") }
    }
    if (-not $wingetLocales.Count) { $failures.Add('winget/ holds no *.locale.*.yaml manifest to read the Tags from') }
    foreach ($w in $wingetLocales) {
        if ($w.Loc -eq 'en' -and $w.Tags.Count -eq 0) { $failures.Add("$($w.Rel): no Tags list was read - the tag gate cannot hold an empty read") }
        foreach ($t in $w.Tags) { Test-TagText ([string]$t.Value) $w.Loc (Format-At $w.Rel $t.Line) 'Tags entry' }
    }
    foreach ($code in $listings.Keys) {
        $loc = Get-LocaleKey $code
        $terms7 = @($listings[$code].Keys | Where-Object { $_ -match '^SearchTerm\d+$' })
        if (-not $terms7.Count) { $failures.Add("msix/listing/$code.txt carries no @@SearchTerm field to read") }
        foreach ($k in $terms7) {
            $f = $listings[$code][$k]
            Test-TagText ([string]$f.Value) $loc (Format-At $f.File $f.Line) "@@$k"
        }
    }
    foreach ($d in $scoopDocs) {
        $tg = Get-Prop $d.Json 'tags'
        if ($null -ne $tg) { $failures.Add("$(Format-At $d.Given (Get-NamedLine $d.Text '"tags"\s*:')) 'tags' is not a Scoop manifest property (the schema rejects it); put searchable words in the description") }
        $list = if ($tg -is [string]) { @($tg -split ',') } else { @($tg) }
        foreach ($t in $list) {
            if ($null -eq $t -or -not ([string]$t).Trim()) { continue }
            Test-TagText ([string]$t).Trim() 'en' (Format-At $d.Given (Get-NamedLine $d.Text ('"' + [regex]::Escape(([string]$t).Trim()) + '"'))) 'Scoop tags entry'
        }
    }
    foreach ($d in $chocoDocs) {
        $node = $d.Xml.SelectSingleNode("//*[local-name()='tags']")
        if ($null -eq $node) { continue }
        $off = $d.Text.IndexOf('<tags', [StringComparison]::OrdinalIgnoreCase)
        foreach ($t in @($node.InnerText -split '[\s,]+' | Where-Object { $_ })) {
            $m = if ($off -ge 0) { [regex]::Match($d.Text.Substring($off), '(?<![\w-])' + [regex]::Escape($t) + '(?![\w-])') } else { $null }
            $line = if ($m -and $m.Success) { Get-LineAt $d.Text ($off + $m.Index) } else { 0 }
            Test-TagText $t 'en' (Format-At $d.Given $line) 'Chocolatey tags entry'
        }
    }
}

Add-Section 'claims' {
    if ($null -eq (Get-Prop $positioning 'claimDenyList')) { $failures.Add("$tagsSrc has no claimDenyList (SP-0166 P4)"); return }
    foreach ($w in $wingetLocales) {
        foreach ($pair in @(@('ShortDescription', $w.Short), @('Description', $w.Desc))) {
            if ($null -eq $pair[1] -or -not $pair[1].Value) { if ($w.Loc -eq 'en') { $failures.Add("$($w.Rel): no $($pair[0]) was read - the claims gate cannot hold an empty read") }; continue }
            Test-ClaimText $pair[1].Value $w.Loc $w.Rel $pair[1].Line "winget $($pair[0])"
        }
    }
    foreach ($code in $listings.Keys) {
        $f = if ($listings[$code].Contains('ShortDescription')) { $listings[$code]['ShortDescription'] } else { $null }
        if ($null -eq $f) { $failures.Add("msix/listing/$code.txt carries no @@ShortDescription field to read"); continue }
        Test-ClaimText ([string]$f.Value) (Get-LocaleKey $code) $f.File $f.Line 'Store @@ShortDescription'
    }
    foreach ($d in $scoopDocs) {
        $scoopDesc = Get-Prop $d.Json 'description'
        if ($null -eq $scoopDesc -or -not ((@($scoopDesc) | ForEach-Object { [string]$_ }) -join '').Trim()) { $failures.Add("$($d.Given): a Scoop manifest needs a description - it is the field Scoop searches and this gate reads") }
        foreach ($name in 'description', 'notes') {
            $v = Get-Prop $d.Json $name
            if ($null -eq $v) { continue }
            Test-ClaimText ((@($v) | ForEach-Object { [string]$_ }) -join "`n") 'en' $d.Given (Get-NamedLine $d.Text ('"' + $name + '"\s*:')) "Scoop $name"
        }
    }
    # The first bold line and the italic line of a README are the lead lines of the repository's front page.
    foreach ($rel in $readmes.Keys) {
        $rl = if ($rel -eq 'README.md') { 'en' } else { $readmeLangs[$rel] }
        foreach ($pair in @(@('README bold line', '(?m)^\*\*[^\r\n]+\*\*[ \t\r]*$'), @('README italic line', '(?m)^\*[^*\r\n][^\r\n]*\*[ \t\r]*$'))) {
            $rm = [regex]::Match($readmes[$rel], $pair[1])
            if (-not $rm.Success) { continue }
            Test-ClaimText $rm.Value.Trim() $rl $rel (Get-LineAt $readmes[$rel] $rm.Index) $pair[0]
        }
    }
    foreach ($d in $chocoDocs) {
        foreach ($name in 'title', 'summary', 'description') {
            $node = $d.Xml.SelectSingleNode("//*[local-name()='$name']")
            if ($null -eq $node) { continue }
            Test-ClaimText $node.InnerText 'en' $d.Given (Get-NamedLine $d.Text ("<$name[ >]")) "Chocolatey $name"
        }
    }
}

Add-Section 'lead' {
    $enLead = [string](Get-Prop $positioning 'lead')
    $enTagline = [string](Get-Prop $positioning 'tagline')
    $localized = Get-Prop $positioning 'localized'
    if (-not $enLead.Trim()) { $failures.Add("$tagsSrc has no lead"); return }
    if (-not $enTagline.Trim()) { $failures.Add("$tagsSrc has no tagline (SP-0166 P4)"); return }
    foreach ($rel in $readmes.Keys) {
        $l = if ($rel -eq 'README.md') { 'en' } else { $readmeLangs[$rel] }
        $text = $readmes[$rel]
        $leadFrom = if ($l -eq 'en') { 'lead' } else { "localized.$l.lead" }
        $lead = if ($l -eq 'en') { $enLead } else { [string](Get-Prop (Get-Prop $localized $l) 'lead') }
        if (-not $lead.Trim()) { $failures.Add("$tagsSrc has no $leadFrom, which $rel needs for its H1"); continue }
        $script:leadCount++
        $h1 = [regex]::Match($text, '(?m)^#[ \t]+([^\r\n]*?)[ \t]*\r?$')
        if (-not $h1.Success) { $failures.Add("$rel has no H1 line; it must read '# FileDO - ' plus the lead of $tagsSrc $leadFrom"); continue }
        $h1Line = Get-LineAt $text $h1.Index
        $h1Text = $h1.Groups[1].Value
        $hm = [regex]::Match($h1Text, '^FileDO[ \t]+-[ \t]+(.+)$')
        if (-not $hm.Success) { $failures.Add("${rel}:$h1Line H1 '$h1Text' is not of the form 'FileDO - <lead>' (a plain hyphen)"); continue }
        if ((ConvertTo-LeadKey $hm.Groups[1].Value) -ne (ConvertTo-LeadKey $lead)) {
            $failures.Add("${rel}:$h1Line H1 says '$($hm.Groups[1].Value)', but $tagsSrc $leadFrom is '$lead' - the H1 must be 'FileDO - ' plus that lead (letters and digits compared, case and punctuation ignored)")
        }
        # The italic summary opens with the tagline, in the READMEs that carry one (README.md, .ru, .ua; de and fr have none).
        $tagline = if ($l -eq 'en') { $enTagline } else { [string](Get-Prop (Get-Prop $localized $l) 'tagline') }
        if (-not $tagline.Trim()) { continue }
        $taglineFrom = if ($l -eq 'en') { 'tagline' } else { "localized.$l.tagline" }
        $script:leadCount++
        $it = [regex]::Match($text, '(?m)^\*[^*\r\n][^\r\n]*\*[ \t\r]*$')
        if (-not $it.Success) { $failures.Add("$rel has no italic summary line, which must open with the tagline '$tagline' ($tagsSrc $taglineFrom)"); continue }
        $inner = $it.Value.Trim().Trim('*').Trim()
        $ik = ConvertTo-LeadKey $inner
        $tk = ConvertTo-LeadKey $tagline
        if ($ik -ne $tk -and -not $ik.StartsWith($tk + ' ')) {
            $failures.Add("$(Format-At $rel (Get-LineAt $text $it.Index)) italic summary opens '$($inner.Substring(0, [Math]::Min(60, $inner.Length)))', it must open with the tagline '$tagline' ($tagsSrc $taglineFrom; letters and digits compared, case and punctuation ignored)")
        }
    }
    foreach ($w in $wingetLocales) {
        if ($w.Loc -ne 'en' -or $null -eq $w.Short) { continue }
        $script:leadCount++
        $sk = ConvertTo-LeadKey $w.Short.Value
        $tk = ConvertTo-LeadKey $enTagline
        if ($sk -ne $tk -and -not $sk.StartsWith($tk + ' ')) {
            $failures.Add("$(Format-At $w.Rel $w.Short.Line) ShortDescription opens '$($w.Short.Value.Substring(0, [Math]::Min(60, $w.Short.Value.Length)))', it must open with the tagline '$enTagline' ($tagsSrc tagline; letters and digits compared, case and punctuation ignored)")
        }
    }
}

# ---- release notes (SITE-STRUCTURE rules 2 and 14, SP-0158) -------------------------------------------
$releaseNotesCount = 0
Add-Section 'releasenotes' {
    $vh = [regex]::Match($readmes['README.md'], '(?ms)^## Version History\s*$(.*?)(?=^---\s*$|^## )')
    if (-not $vh.Success) { $failures.Add('README.md has no "## Version History" section to hold the release notes page against'); return }
    $want = @([regex]::Matches($vh.Groups[1].Value, '(?m)^\*\*(v\d{10})\*\*') | ForEach-Object { $_.Groups[1].Value })
    if (-not $want.Count) { $failures.Add('README.md Version History lists no release (**v<stamp>**)'); return }
    $script:releaseNotesCount = $want.Count
    foreach ($rel in 'docs/guides/release-notes.html', 'docs/de/guides/release-notes.html', 'docs/fr/guides/release-notes.html') {
        if (-not $pages.Contains($rel)) { $failures.Add("$rel is not a declared public page (the release notes page, SITE-STRUCTURE rule 2)"); continue }
        $have = @([regex]::Matches($pages[$rel], '<section class="section" id="(v\d{10})"') | ForEach-Object { $_.Groups[1].Value })
        foreach ($v in $want) { if ($v -notin $have) { $failures.Add("$rel has no section id=""$v"" for the release README.md lists") } }
        foreach ($v in $have) { if ($v -notin $want) { $failures.Add("$rel lists $v, which the README.md Version History does not") } }
        foreach ($sec in [regex]::Matches($pages[$rel], '(?s)<section class="section" id="(v\d{10})"[^>]*>\s*<h2>.*?</h2>')) {
            $sid = $sec.Groups[1].Value
            if ($sid -notin $want) { continue }
            $stampDate = '20' + $sid.Substring(1, 2) + '-' + $sid.Substring(3, 2) + '-' + $sid.Substring(5, 2)
            $dt = [regex]::Match($sec.Value, '<time datetime="(\d{4}-\d{2}-\d{2})">')
            if (-not $dt.Success) { $failures.Add("$rel section id=""$sid"" has no <time datetime> for the release date (the stamp says $stampDate)"); continue }
            if ($dt.Groups[1].Value -ne $stampDate) { $failures.Add("$rel dates $sid as $($dt.Groups[1].Value), its stamp says $stampDate") }
        }
        $shared = @($have | Where-Object { $_ -in $want })
        if (($shared -join ',') -ne ((@($want | Where-Object { $_ -in $have })) -join ',')) { $failures.Add("$rel lists the releases in a different order than README.md (newest first)") }
    }
    # The public release record (SP-0166 F16): every release GitHub carries - a live github row of the release ledger
    # dev/releases/history.jsonl, which release.ps1 writes - has its own entry. An entry with no GitHub release is the
    # release being cut (newer than every GitHub release) or history from before the first GitHub release, which the
    # page's lead names; anything between two GitHub releases is an entry no release carries.
    $ledgerPath = Join-Path $root 'dev\releases\history.jsonl'
    if (-not (Test-FileDoPath -Path $ledgerPath -PathType Leaf)) {
        Write-Host '  [note] dev/releases/history.jsonl absent (local-only); skipping release-notes vs ledger check.' -ForegroundColor Yellow
        return
    }
    $published = [System.Collections.Generic.List[string]]::new()
    foreach ($line in [IO.File]::ReadAllLines($ledgerPath)) {
        if (-not $line.Trim()) { continue }
        $row = $null
        try { $row = $line | ConvertFrom-Json } catch { $failures.Add("dev/releases/history.jsonl has a line that does not parse: $($_.Exception.Message)"); continue }
        if (-not $row -or -not $row.PSObject.Properties['key'] -or -not $row.PSObject.Properties['state'] -or -not $row.PSObject.Properties['version']) { continue }
        if ([string]$row.key -ne 'github' -or [string]$row.state -ne 'live' -or [string]$row.version -notmatch '^\d{10}$') { continue }
        $pv = 'v' + [string]$row.version
        if ($pv -notin $published) { $published.Add($pv) }
    }
    if (-not $published.Count) { $failures.Add('dev/releases/history.jsonl records no live GitHub release'); return }
    $byStamp = @($published | Sort-Object)
    foreach ($pv in $published) { if ($pv -notin $want) { $failures.Add("README.md Version History has no entry for $pv, a release GitHub carries (dev/releases/history.jsonl)") } }
    foreach ($v in $want) {
        if ($v -in $published) { continue }
        # A 10-digit stamp sorts as text in time order.
        if ([string]::CompareOrdinal($v, $byStamp[-1]) -gt 0 -or [string]::CompareOrdinal($v, $byStamp[0]) -lt 0) { continue }
        $failures.Add("README.md Version History lists $v, which falls between two GitHub releases but is not one itself (dev/releases/history.jsonl)")
    }
}

# ---- release manifest (PAGE-STYLE 3.10 and SITE-EXPERIENCE 0.6 item E, SP-0225) ---------------
$manifestChecked = 0
$manifestTag = '(none)'
Add-Section 'releasemanifest' {
    if (-not (Test-FileDoPath -Path $manifestPath -PathType Leaf)) {
        $failures.Add('packaging/release-manifest.json is missing (run packaging/set-release-manifest.ps1)')
        return
    }
    $mf = $null
    try { $mf = [IO.File]::ReadAllText($manifestPath) | ConvertFrom-Json }
    catch { $failures.Add("packaging/release-manifest.json cannot be parsed: $($_.Exception.Message)"); return }
    if (-not $mf -or -not $mf.tag -or -not $mf.version -or -not $mf.date -or -not $mf.releaseUrl -or -not $mf.assets) {
        $failures.Add('packaging/release-manifest.json is missing required fields (tag, version, date, releaseUrl, assets)')
        return
    }
    $mTag = [string]$mf.tag
    $script:manifestTag = $mTag
    if ($mTag -cnotmatch '^v(\d{10})$') { $failures.Add("packaging/release-manifest.json tag '$mTag' is not v<yyMMddHHmm>"); return }
    $mVer = $Matches[1]
    if ([string]$mf.version -cne $mVer) { $failures.Add("packaging/release-manifest.json version '$($mf.version)' does not match tag '$mTag'") }
    $expectedDate = '20' + $mVer.Substring(0, 2) + '-' + $mVer.Substring(2, 2) + '-' + $mVer.Substring(4, 2)
    if ([string]$mf.date -cne $expectedDate) { $failures.Add("packaging/release-manifest.json date '$($mf.date)' disagrees with stamp date '$expectedDate'") }
    $expectedReleaseUrl = "https://github.com/SerZhyAle/FileDO/releases/tag/$mTag"
    if ([string]$mf.releaseUrl -cne $expectedReleaseUrl) { $failures.Add("packaging/release-manifest.json releaseUrl '$($mf.releaseUrl)' != '$expectedReleaseUrl'") }

    $allowedNames = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($k in 'setup', 'zip', 'msi') {
        $a = $mf.assets.$k
        if (-not $a -or -not $a.name -or [long]$a.size -le 0 -or -not $a.sizeMb -or -not $a.url -or -not $a.sha256Name -or -not $a.sha256Url -or -not $a.sha256) {
            $failures.Add("packaging/release-manifest.json assets.$k is incomplete")
            continue
        }
        if ([string]$a.name -notmatch [regex]::Escape($mVer)) { $failures.Add("packaging/release-manifest.json assets.$k.name '$($a.name)' does not carry version $mVer") }
        if ([string]$a.sha256 -notmatch '^[0-9a-fA-F]{64}$') { $failures.Add("packaging/release-manifest.json assets.$k.sha256 is not a 64-hex digest") }
        [void]$allowedNames.Add([string]$a.name)
        [void]$allowedNames.Add([string]$a.sha256Name)
    }

    $vh = [regex]::Match($readmes['README.md'], '(?ms)^## Version History\s*$(.*?)(?=^---\s*$|^## )')
    if ($vh.Success) {
        $want = @([regex]::Matches($vh.Groups[1].Value, '(?m)^\*\*(v\d{10})\*\*') | ForEach-Object { $_.Groups[1].Value })
        $allowedTags = if ($want.Count -ge 2) { @($want[0], $want[1]) } elseif ($want.Count -eq 1) { @($want[0]) } else { @() }
        if ($mTag -notin $allowedTags) {
            $failures.Add("packaging/release-manifest.json tag '$mTag' is not the newest or previous release in README.md Version History ($($allowedTags -join ', '))")
        }
    }

    if (-not $mf.assets.PSObject.Properties['setup'] -or -not $mf.assets.PSObject.Properties['zip'] -or -not $mf.assets.PSObject.Properties['msi'] -or
        -not $mf.assets.setup -or -not $mf.assets.zip -or -not $mf.assets.msi) { return }
    $durableLatest = 'https://github.com/SerZhyAle/FileDO/releases/latest'
    $landingRels = @('docs/index.html', 'docs/de/index.html', 'docs/fr/index.html', 'docs/ru/index.html', 'docs/uk/index.html')
    foreach ($rel in $landingRels) {
        if (-not $pages.Contains($rel)) { $failures.Add("$rel is missing from the site page set"); continue }
        $script:manifestChecked++
        $html = $pages[$rel]
        $sf = [regex]::Match($html, '(?s)<span\s+id="setupFile"([^>]*)>')
        if (-not $sf.Success) { $failures.Add("$rel has no #setupFile element") }
        elseif ($sf.Groups[1].Value -match '\bhidden\b') { $failures.Add("$rel keeps #setupFile hidden (PAGE-STYLE 3.10 item 1 requires build-time facts visible with scripts off)") }

        $checks = @(
            @{ Label = 'heroSetupLink'; Pattern = '(?s)<a\b[^>]*?\bid="heroSetupLink"[^>]*?\bhref="([^"]*)"'; Want = [string]$mf.assets.setup.url },
            @{ Label = 'setupLink';     Pattern = '(?s)<a\b[^>]*?\bid="setupLink"[^>]*?\bhref="([^"]*)"';     Want = [string]$mf.assets.setup.url },
            @{ Label = 'setupHash';     Pattern = '(?s)<a\b[^>]*?\bid="setupHash"[^>]*?\bhref="([^"]*)"';     Want = [string]$mf.assets.setup.sha256Url },
            @{ Label = 'zipLink';       Pattern = '(?s)<a\b[^>]*?\bid="zipLink"[^>]*?\bhref="([^"]*)"';       Want = [string]$mf.assets.zip.url },
            @{ Label = 'msiLink';       Pattern = '(?s)<a\b[^>]*?\bid="msiLink"[^>]*?\bhref="([^"]*)"';       Want = [string]$mf.assets.msi.url },
            @{ Label = 'releaseTagLink';Pattern = '(?s)<a\b[^>]*?\bid="releaseTagLink"[^>]*?\bhref="([^"]*)"';PatternGroup = 1; Want = $expectedReleaseUrl },
            @{ Label = 'releaseLink';   Pattern = '(?s)<a\b[^>]*?\bid="releaseLink"[^>]*?\bhref="([^"]*)"';   Want = $durableLatest },
            @{ Label = 'heroVersion';   Pattern = '(?s)<code\s+id="heroVersion">([^<]*)</code>';              Want = $mTag },
            @{ Label = 'heroDate@datetime'; Pattern = '(?s)<time\s+id="heroDate"\s+datetime="([^"]*)">[^<]*</time>'; Want = $expectedDate },
            @{ Label = 'heroDate';      Pattern = '(?s)<time\s+id="heroDate"\s+datetime="[^"]*">([^<]*)</time>'; Want = $expectedDate },
            @{ Label = 'releaseVersion';Pattern = '(?s)<code\s+id="releaseVersion">([^<]*)</code>';           Want = $mTag },
            @{ Label = 'releaseDate@datetime'; Pattern = '(?s)<time\s+id="releaseDate"\s+datetime="([^"]*)">[^<]*</time>'; Want = $expectedDate },
            @{ Label = 'releaseDate';   Pattern = '(?s)<time\s+id="releaseDate"\s+datetime="[^"]*">([^<]*)</time>'; Want = $expectedDate },
            @{ Label = 'setupName';     Pattern = '(?s)<code\s+id="setupName">([^<]*)</code>';                Want = [string]$mf.assets.setup.name },
            @{ Label = 'setupMb';       Pattern = '(?s)<span\s+id="setupMb">([^<]*)</span>';                  Want = [string]$mf.assets.setup.sizeMb }
        )
        foreach ($c in $checks) {
            $cm = [regex]::Match($html, $c.Pattern)
            if (-not $cm.Success) { $failures.Add("$rel is missing #$($c.Label)") }
            elseif ($cm.Groups[1].Value -cne $c.Want) { $failures.Add("$rel #$($c.Label) is '$($cm.Groups[1].Value)', manifest has '$($c.Want)'") }
        }
        foreach ($dl in [regex]::Matches($html, 'https://github\.com/SerZhyAle/FileDO/releases/download/(v\d{10})/([^"''\s>]+)')) {
            if ($dl.Groups[1].Value -cne $mTag -or -not $allowedNames.Contains($dl.Groups[2].Value)) {
                $failures.Add("${rel}:$(Get-LineAt $html $dl.Index) release download link '$($dl.Value)' does not match manifest $mTag")
            }
        }
        foreach ($tl in [regex]::Matches($html, 'https://github\.com/SerZhyAle/FileDO/releases/tag/(v\d{10})')) {
            if ($tl.Groups[1].Value -cne $mTag) {
                $failures.Add("${rel}:$(Get-LineAt $html $tl.Index) release tag link '$($tl.Value)' does not match manifest $mTag")
            }
        }
    }
    # The install guide hands the visitor commands to copy (SP-0166 F8): every release asset name inside a copybox
    # names the manifest's release, as packaging/render-site-release.ps1 renders it. Prose in data-l spans names
    # release files by suffix (-setup.exe, -windows-x64.msi, -windows-x64.zip) and is not looked at here.
    foreach ($rel in @('docs/guides/install-and-explorer.html', 'docs/de/guides/install-and-explorer.html', 'docs/fr/guides/install-and-explorer.html')) {
        if (-not $pages.Contains($rel)) { $failures.Add("$rel is missing from the site page set"); continue }
        $script:manifestChecked++
        $html = $pages[$rel]
        $named = 0
        foreach ($box in [regex]::Matches($html, '(?s)<div class="copybox">.*?</div>')) {
            foreach ($nm in [regex]::Matches($box.Value, 'FileDO-(&lt;version&gt;|\d{10})-(?:setup\.exe|windows-x64\.msi|windows-x64\.zip)')) {
                $named++
                if ($nm.Groups[1].Value -cne $mVer) { $failures.Add("${rel}:$(Get-LineAt $html ($box.Index + $nm.Index)) copy command names '$($nm.Value)', the manifest has $mTag (run packaging/render-site-release.ps1)") }
            }
        }
        if (-not $named) { $failures.Add("$rel has no copy command that names a release asset (packaging/render-site-release.ps1 renders them)") }
    }
}
# ---- analytics (SP-0166 criterion 9: no analytics, no tracker, no redirector) --------------------------
# The site promises no telemetry. Every docs/**/*.html and docs/**/*.js is read for the analytics and tag-manager
# hosts and calls, for a utm_ tracking parameter, and for a <script src> or <iframe src> that leaves the site.
# Stylesheet links to the font hosts the privacy page discloses are not scripts and are not looked at. The patterns are
# host-anchored on purpose: the bare words "plausible" and "umami" would hit prose.
$analyticsFiles = 0
Add-Section 'analytics' {
    $trackerRe = [regex]::new('googletagmanager\.com|google-analytics\.com|gtag\(|/gtag/|plausible\.io|umami\.is|[?&;]utm_[a-z]+=', 'IgnoreCase')
    $embedRe = [regex]::new('(?is)<(script|iframe)\b[^>]*?\bsrc\s*=\s*["'']?((?:https?:)?//[^"''\s>]+)')
    $files = @(Get-FileDoListing -Path (Join-Path $root 'docs') -Recurse | ForEach-Object { [IO.FileInfo]$_ } | Where-Object { $_.Extension -in '.html', '.js' })
    foreach ($f in $files) {
        $script:analyticsFiles++
        $rel = [IO.Path]::GetRelativePath($root, $f.FullName) -replace '\\', '/'
        $text = [IO.File]::ReadAllText($f.FullName)
        foreach ($m in $trackerRe.Matches($text)) { $failures.Add("${rel}:$(Get-LineAt $text $m.Index) carries '$($m.Value)' - the site has no analytics, no tracker and no tracking parameter (SP-0166 criterion 9)") }
        foreach ($m in $embedRe.Matches($text)) {
            $u = $m.Groups[2].Value
            $hostName = ''
            try { $hostName = ([Uri]::new($(if ($u.StartsWith('//')) { "https:$u" } else { $u }))).Host } catch { }
            if ($hostName -ne 'serzhyale.github.io') { $failures.Add("${rel}:$(Get-LineAt $text $m.Index) <$($m.Groups[1].Value)> loads '$u', which is not on serzhyale.github.io - a third-party script or frame is a tracker risk (SP-0166 criterion 9)") }
        }
    }
}
# ---- hygiene (rule 7, house style) -------------------------------------------------------------
$hygieneRules = @(
    @{ Name = 'en or em dash (write -)'; Pattern = '[–—]' },
    @{ Name = 'ellipsis (write ..)'; Pattern = '\.\.\.|…' }
)
Add-Section 'hygiene' {
    $docs = [ordered]@{}
    foreach ($rel in $pages.Keys) { $docs[$rel] = @{ Raw = $pages[$rel]; Prose = (Get-HtmlProse $pages[$rel]) } }
    foreach ($rel in $readmes.Keys) { $docs[$rel] = @{ Raw = $readmes[$rel]; Prose = (Get-MarkdownProse $readmes[$rel]) } }
    foreach ($rel in $docs.Keys) {
        $d = $docs[$rel]
        foreach ($m in [regex]::Matches($d.Raw, '(?i)(?:href|src)\s*=\s*["'']http://|\]\(\s*<?http://')) { $failures.Add("${rel}:$(Get-LineAt $d.Raw $m.Index) http:// link (use https://)") }
        foreach ($r in $hygieneRules) {
            foreach ($m in [regex]::Matches($d.Prose, $r.Pattern)) { $failures.Add("${rel}:$(Get-LineAt $d.Prose $m.Index) $($r.Name)") }
        }
    }
}

Write-Host "  structure $($counts['structure']) problems (hub, subject index, glossary of $($terms.Count) terms)"
Write-Host "  sitemap   $($pages.Count - $unlisted.Count) listed pages, $($unlisted.Count) noindex, $($stubs.Count) stubs - $($counts['sitemap']) problems"
Write-Host "  seo       $($pages.Count) pages - $($counts['seo']) problems"
Write-Host "  locales   $groupTotal span groups, $($sectionsByReadme['README.md'].Count) README sections - $($counts['locales']) problems"
Write-Host "  terms     $($terms.Count) terms - $($counts['terms']) problems"
Write-Host "  screens   $imgTotal images - $($counts['screens']) problems"
Write-Host "  addresses $heldTotal held addresses, $(@($held.surfaces).Count) surface patterns - $($counts['addresses']) problems"
Write-Host "  positioning $($positioning.pillars.Count) pillars, $positioningRegions regions of $(@($positioning.surfaces).Count) surface entries - $($counts['positioning']) problems"
Write-Host "  tags      $tagFieldCount tags and search terms ($($wingetLocales.Count) winget manifest, $($listings.Count) Store listings, $($scoopDocs.Count) Scoop and $($chocoDocs.Count) Chocolatey file named) - $($counts['tags']) problems"
Write-Host "  claims    $claimTextCount descriptions held to the banned claims - $($counts['claims']) problems"
Write-Host "  lead      $leadCount lead and tagline checks (5 README H1, README.md/.ru/.ua italic, winget ShortDescription) - $($counts['lead']) problems"
Write-Host "  releasenotes $releaseNotesCount releases on 3 pages - $($counts['releasenotes']) problems"
Write-Host "  releasemanifest $manifestChecked pages: landings and install guides ($manifestTag) - $($counts['releasemanifest']) problems"
Write-Host "  analytics $analyticsFiles pages and scripts read for trackers - $($counts['analytics']) problems"
Write-Host "  hygiene   $($pages.Count + $readmes.Count) documents - $($counts['hygiene']) problems"
if ($failures.Count) {
    $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
    Write-Host "external-docs: FAIL ($($failures.Count) problems)" -ForegroundColor Red
    exit 1
}
Write-Host "external-docs: PASS ($($pages.Count) pages, $groupTotal span groups, $($terms.Count) terms, $imgTotal images)" -ForegroundColor Green
exit 0
