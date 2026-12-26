#Requires -Version 7.0
<#
.SYNOPSIS
  Verifies the vendored Sza.UiKit.Web 0.1.0 layer, site/help wiring, and offline file:// rendering (PAGE-STYLE 3.15).

.DESCRIPTION
  Checks:
    1. Byte-for-byte SHA-256 of all 10 files in docs/kit/uikit/ and 6 runtime files in docs/help/uikit/.
    2. VERSION.json declares Sza.UiKit.Web 0.1.0, Sza.UiKit 0.3.0, and PAGE-STYLE 3.15.
    3. Offline purity of runtime assets (no http(s):// outside data:image/svg+xml, no import/export or localStorage/sza-theme in sza-uikit.js).
    4. .gitattributes pins docs/kit/uikit/** and docs/help/uikit/** with -text.
    5. All 90 site pages link uikit/tokens.css, uikit/glyphs.css, uikit/sza-uikit.css once after sza-kit.css and load classic uikit/sza-uikit.js once.
    6. filedo_wpf/HelpPages.vb and SelfTestHelp.vb emit and allow the ../uikit/* links and UiKitHelpFiles.
    7. Unless -SkipBrowser, launches parallel headless Edge processes over file:/// with --host-resolver-rules=MAP * 127.0.0.1
       to verify SzaUiKit API, full device width, dark/light theme + non-storage contrast hook, copy fallback chain,
       native <details> disclosure, and all 5 locales for both site landings and synthesized offline help previews.

  Exit codes (CHECK-VERDICT): 0 = PASS, 1 = FAIL, 2 = COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    [switch]$SkipBrowser
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
$sw = [Diagnostics.Stopwatch]::StartNew()

function Exit-Check([int]$Code, [string]$Msg) {
    $word = switch ($Code) { 0 { 'PASS' } 1 { 'FAIL' } default { 'COULD NOT VERIFY' } }
    Write-Host "uikit-web: $word ($Msg)"
    exit $Code
}

$kitDir = Join-Path $root 'docs\kit\uikit'
$helpDir = Join-Path $root 'docs\help\uikit'
if (-not (Test-FileDoPath -Path $kitDir -PathType Container)) { Exit-Check 2 "missing $kitDir" }
if (-not (Test-FileDoPath -Path $helpDir -PathType Container)) { Exit-Check 2 "missing $helpDir" }

$failures = [System.Collections.Generic.List[string]]::new()
function Fail([string]$m) { $failures.Add($m) }

$pinnedAll = [ordered]@{
    'COVERAGE.md'   = 'f20559e118e6b46bd4ec92aa657ac6f4dae313ff30a9985d2f8469c6ce5cf827'
    'gallery.html'  = 'b7fb34f54d93082dfc417aefe540cc10e546eb1d3d75205439f44c54751207ff'
    'glyphs.css'    = '910d1c38bb48e39a0c427619384fefae4d8eeaf43cf6878f99dbe919aeafe329'
    'LICENSE.txt'   = '7b9bd8aab89de19319a0ea7be96519c6ab965b7e983816c8a7d72aa95a5d64a5'
    'README.md'     = '4cd482adcbab155123e19f40eef787c3ec4797e9130fc655c6d432a283887a9e'
    'sza-uikit.css' = 'fcfd16ef6c6dfc53c92be159e8c2ebde5a22391520ff2c6525f9f28aa77d1a5c'
    'sza-uikit.js'  = '8d8a4cb5809afa1509b45e38fa91cc6af4caafab2a76ff3eff24695a40e94ad3'
    'sza-uikit.mjs' = 'd873c99753ee720d0fb952c5a3ed3f96e94e48c598eb7c1e17d0adfe7e0da975'
    'tokens.css'    = '5a80cd029b891acc82530a11dbf653dee3fb837faa55c3f90dda9963e67c2d4e'
    'VERSION.json'  = 'adc2af64022271695afa3e65ca21ba2a0993541b1e9c424f4582d65566003bae'
}
$runtimeNames = @('tokens.css', 'glyphs.css', 'sza-uikit.css', 'sza-uikit.js', 'VERSION.json', 'LICENSE.txt')

$kitHashes = Get-FileDoDirSha256Map -Path $kitDir
$helpHashes = Get-FileDoDirSha256Map -Path $helpDir

# Every pinned file is asked in one `filedo exists` call; the loops below read its answer.
$gone = @(Get-FileDoMissingPath -PathType Leaf -Path @(
    $pinnedAll.Keys | ForEach-Object { Join-Path $kitDir $_ }
    $runtimeNames | ForEach-Object { Join-Path $helpDir $_ }))

foreach ($name in $pinnedAll.Keys) {
    $p = Join-Path $kitDir $name
    if ($gone -contains $p) { Fail "missing docs/kit/uikit/$name"; continue }
    $h = $kitHashes[$name]
    if (-not $h) { $h = Get-FileDoSha256 -Path $p }
    if ($h -ne $pinnedAll[$name]) { Fail "docs/kit/uikit/$name SHA-256 is $h, expected $($pinnedAll[$name])" }
}
foreach ($name in $runtimeNames) {
    $p = Join-Path $helpDir $name
    if ($gone -contains $p) { Fail "missing docs/help/uikit/$name"; continue }
    $h = $helpHashes[$name]
    if (-not $h) { $h = Get-FileDoSha256 -Path $p }
    if ($h -ne $pinnedAll[$name]) { Fail "docs/help/uikit/$name SHA-256 is $h, expected $($pinnedAll[$name])" }
}

$verPath = Join-Path $kitDir 'VERSION.json'
if ($gone -notcontains $verPath) {
    $ver = [IO.File]::ReadAllText($verPath) | ConvertFrom-Json
    if ($ver.library -ne 'Sza.UiKit.Web' -or $ver.version -ne '0.1.0' -or $ver.tokenSource -ne 'Sza.UiKit 0.3.0' -or $ver.governingContract -ne 'PAGE-STYLE 3.15') {
        Fail "VERSION.json stamp mismatch: $($ver.library) $($ver.version) / $($ver.tokenSource) / $($ver.governingContract)"
    }
}

foreach ($name in @('tokens.css', 'glyphs.css', 'sza-uikit.css', 'sza-uikit.js')) {
    $p = Join-Path $kitDir $name
    if ($gone -contains $p) { continue }
    $raw = [IO.File]::ReadAllText($p)
    $stripped = $raw -replace 'data:image/svg\+xml,[^")]+', ''
    if ($stripped -match 'https?://') { Fail "external URL in docs/kit/uikit/$name" }
    if ($name -eq 'sza-uikit.js') {
        if ($raw -match '(?m)^\s*(import|export)\s') { Fail 'module-only import/export in sza-uikit.js' }
        $noComments = ($raw -replace '(?s)/\*.*?\*/', '') -replace '//[^\r\n]*', ''
        if ($noComments -match '\blocalStorage\b|sza-theme') { Fail 'sza-uikit.js references localStorage or sza-theme outside comments' }
    }
}

$attrsPath = Join-Path $root '.gitattributes'
$attrs = ([IO.File]::ReadAllText($attrsPath)) -replace "`r`n", "`n"
foreach ($line in @('docs/kit/uikit/** -text', 'docs/help/uikit/** -text')) {
    if (-not $attrs.Contains("`n$line`n") -and -not $attrs.EndsWith("`n$line")) {
        Fail ".gitattributes missing '$line'"
    }
}

$docsRoot = Join-Path $root 'docs'
$sitePages = @(@(Get-FileDoListing -Path $docsRoot -Name '*.html' -Recurse | ForEach-Object { [IO.FileInfo]$_ }) | Where-Object {
    $rel = [IO.Path]::GetRelativePath($docsRoot, $_.FullName) -replace '\\', '/'
    $rel -notmatch '^(ua|kit|assets|help|contracts)/'
} | Sort-Object FullName)
if ($sitePages.Count -ne 90) { Fail "expected 90 site pages, found $($sitePages.Count)" }

foreach ($sp in $sitePages) {
    $rel = [IO.Path]::GetRelativePath($docsRoot, $sp.FullName) -replace '\\', '/'
    $body = [IO.File]::ReadAllText($sp.FullName)
    $order = @('sza-kit.css', 'uikit/tokens.css', 'uikit/glyphs.css', 'uikit/sza-uikit.css', 'uikit/sza-uikit.js')
    $at = -1
    foreach ($tok in $order) {
        $c = ([regex]::Matches($body, [regex]::Escape($tok))).Count
        if ($c -ne 1) { Fail "$rel has $c occurrences of $tok (expected 1)" }
        $idx = $body.IndexOf($tok, $at + 1, [StringComparison]::Ordinal)
        if ($idx -lt 0) { Fail "$rel does not order $tok after previous stylesheet"; break }
        $at = $idx
    }
    if ($body -match 'guide\.js' -and $body.IndexOf('uikit/sza-uikit.js', [StringComparison]::Ordinal) -gt $body.IndexOf('guide.js', [StringComparison]::Ordinal)) {
        Fail "$rel loads uikit/sza-uikit.js after guide.js"
    }
}

$helpPagesVb = [IO.File]::ReadAllText((Join-Path $root 'filedo_wpf\HelpPages.vb'))
$selfTestHelpVb = [IO.File]::ReadAllText((Join-Path $root 'filedo_wpf\SelfTestHelp.vb'))
foreach ($tok in @('UiKitHelpFiles', '../uikit/tokens.css', '../uikit/glyphs.css', '../uikit/sza-uikit.css', '../uikit/sza-uikit.js')) {
    if (-not $helpPagesVb.Contains($tok)) { Fail "HelpPages.vb missing '$tok'" }
}
if (-not $selfTestHelpVb.Contains('../uikit/sza-uikit.js')) { Fail 'SelfTestHelp.vb missing ../uikit/sza-uikit.js allow/check' }

if ($failures.Count -gt 0) {
    foreach ($f in $failures) { Write-Host "  FAIL  $f" -ForegroundColor Red }
    $sw.Stop()
    Exit-Check 1 "$($failures.Count) static defect(s) in $([int]$sw.Elapsed.TotalMilliseconds) ms"
}

if ($SkipBrowser) {
    $sw.Stop()
    Exit-Check 0 "static checks PASS across $($sitePages.Count) site pages and HelpPages.vb; browser run SKIPPED in $([int]$sw.Elapsed.TotalMilliseconds) ms"
}

$edge = @(
    "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe",
    "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe",
    "$env:LOCALAPPDATA\Microsoft\Edge\Application\msedge.exe"
) | Where-Object { $_ -and (Test-FileDoPath -Path $_ -PathType Leaf) } | Select-Object -First 1
if (-not $edge) { Exit-Check 2 'Microsoft Edge not found for offline file:// check' }

$runId = [guid]::NewGuid().ToString('N').Substring(0, 8)
$smokeBase = Join-Path $root "temp\FILEDO-0267\uikit-smoke-$runId"
$enc = [System.Text.UTF8Encoding]::new($false)
try {
    New-FileDoDirectory -Path $smokeBase

    # Stage a synthesized offline help tree using real docs/help/ assets and HelpPages.vb-emitted links.
    $helpStage = Join-Path $smokeBase 'help'
    New-FileDoDirectory -Path $helpStage
    Copy-FileDoItem -Source (Join-Path $root 'docs\help\sza-kit.css') -Destination (Join-Path $helpStage 'sza-kit.css') -Replace -Permanent
    Copy-FileDoItem -Source (Join-Path $root 'docs\help\help.css') -Destination (Join-Path $helpStage 'help.css') -Replace -Permanent
    Copy-FileDoItem -Source (Join-Path $root 'docs\help\favicon.png') -Destination (Join-Path $helpStage 'favicon.png') -Replace -Permanent
    Copy-FileDoItem -Source (Join-Path $root 'docs\help\filedo-mark.svg') -Destination (Join-Path $helpStage 'filedo-mark.svg') -Replace -Permanent
    Copy-FileDoItem -Source $helpDir -Destination (Join-Path $helpStage 'uikit') -Replace -Permanent
    New-FileDoDirectory -Path (Join-Path $helpStage 'img')

    $targets = [System.Collections.Generic.List[hashtable]]::new()

    # 1. Dedicated kit + guide.css smoke page using real docs/kit/uikit assets via relative paths.
    $kitSmokeHtml = Join-Path $smokeBase 'kit-smoke.html'
    $kitRel = '../../../docs/kit' -replace '\\', '/'
    $guideCssRel = '../../../docs/guides/guide.css' -replace '\\', '/'
    $smokeBody = @"
<!doctype html>
<html lang="en" data-theme="dark">
<head>
<meta charset="utf-8">
<title>UiKit Smoke</title>
<link rel="stylesheet" href="$kitRel/sza-kit.css">
<link rel="stylesheet" href="$kitRel/uikit/tokens.css">
<link rel="stylesheet" href="$kitRel/uikit/glyphs.css">
<link rel="stylesheet" href="$kitRel/uikit/sza-uikit.css">
<link rel="stylesheet" href="$guideCssRel">
</head>
<body>
<main class="container">
  <h1>Smoke</h1>
  <sza-copy value="filedo test E:"></sza-copy>
  <details class="uk-disclosure" id="d1"><summary><span class="uk-tri"></span>Details</summary><div class="uk-disclosure-body">Body</div></details>
</main>
<script src="$kitRel/uikit/sza-uikit.js"></script>
<script>
(function () {
  var ok = true, msgs = [];
  function chk(n, c) { if (!c) { ok = false; msgs.push(n); } }
  chk('ver', window.SzaUiKit && window.SzaUiKit.version === '0.1.0');
  var r = document.querySelector('main').getBoundingClientRect();
  chk('width', r.width >= window.innerWidth - 80);
  window.SzaUiKit.setTheme('light');
  chk('theme-light', document.documentElement.getAttribute('data-theme') === 'light');
  window.SzaUiKit.setTheme('contrast');
  chk('theme-contrast', document.documentElement.getAttribute('data-theme') === 'contrast');
  var szaTheme = null;
  try { szaTheme = localStorage.getItem('sza-theme'); } catch (e) {}
  chk('no-sza-theme-write', szaTheme !== 'contrast');
  window.SzaUiKit.setTheme('dark');
  var d = document.getElementById('d1'); d.open = true; chk('details-open', d.open === true);
  var c = document.querySelector('sza-copy');
  var btn = c && c.querySelector('button');
  chk('copy-btn', !!btn);
  if (btn) {
    c.setAttribute('data-deny', '');
    var origExec = document.execCommand;
    document.execCommand = function () { return false; };
    btn.click();
    setTimeout(function () {
      document.execCommand = origExec;
      var st = c.querySelector('.uk-copy-state');
      var sel = window.getSelection && window.getSelection().rangeCount > 0;
      chk('copy-fallback', !!(st && st.textContent.length > 0 && sel));
      document.documentElement.setAttribute('data-smoke', ok ? 'PASS' : ('FAIL:' + msgs.join(',')));
    }, 80);
  } else {
    document.documentElement.setAttribute('data-smoke', ok ? 'PASS' : ('FAIL:' + msgs.join(',')));
  }
})();
</script>
</body>
</html>
"@ -replace "`r`n", "`n"
    [IO.File]::WriteAllText($kitSmokeHtml, $smokeBody, $enc)
    $targets.Add(@{ Name = 'kit-smoke'; Url = ('file:///' + ($kitSmokeHtml -replace '\\', '/').TrimStart('/')); Token = 'data-smoke="PASS"' })

    # 2. All 5 site landing locales via real file:/// URLs.
    foreach ($pair in @(
        @{ Name = 'site-en'; Path = 'docs\index.html' },
        @{ Name = 'site-ru'; Path = 'docs\ru\index.html' },
        @{ Name = 'site-uk'; Path = 'docs\uk\index.html' },
        @{ Name = 'site-de'; Path = 'docs\de\index.html' },
        @{ Name = 'site-fr'; Path = 'docs\fr\index.html' }
    )) {
        $p = Join-Path $root $pair.Path
        $targets.Add(@{ Name = $pair.Name; Url = ('file:///' + ($p -replace '\\', '/').TrimStart('/')); Token = 'id="themeBtn"' })
    }

    # 3. Synthesized offline help pages in all 5 locales (mirrors HelpPages.vb output + live probe).
    foreach ($lang in @('en', 'ru', 'uk', 'de', 'fr')) {
        $langDir = Join-Path $helpStage $lang
        New-FileDoDirectory -Path $langDir
        $srcHtml = [IO.File]::ReadAllText((Join-Path $root "docs\help\$lang\job-page.html"))
        $patched = $srcHtml.Replace('<link rel="stylesheet" href="../help.css">',
            "<link rel=`"stylesheet`" href=`"../uikit/tokens.css`">`n<link rel=`"stylesheet`" href=`"../uikit/glyphs.css`">`n<link rel=`"stylesheet`" href=`"../uikit/sza-uikit.css`">`n<link rel=`"stylesheet`" href=`"../help.css`">")
        $probe = @"
<script src="../uikit/sza-uikit.js"></script>
<script>
(function () {
  var ok = !!(window.SzaUiKit && window.SzaUiKit.version === '0.1.0');
  var r = document.querySelector('main').getBoundingClientRect();
  ok = ok && (r.width >= window.innerWidth - 80);
  var d = document.querySelector('details.el');
  if (d) { d.open = true; ok = ok && d.open; d.open = false; }
  document.documentElement.setAttribute('data-help-smoke', ok ? 'PASS' : 'FAIL');
})();
</script>
"@ -replace "`r`n", "`n"
        $patched = $patched.Replace('</body>', "$probe`n</body>")
        $outHtml = Join-Path $langDir 'job-page.html'
        [IO.File]::WriteAllText($outHtml, $patched, $enc)
        $targets.Add(@{ Name = "help-$lang"; Url = ('file:///' + ($outHtml -replace '\\', '/').TrimStart('/')) + '?theme=light'; Token = 'data-help-smoke="PASS"' })
    }

    $jobs = @()
    foreach ($i in 0..($targets.Count - 1)) {
        $t = $targets[$i]
        $prof = Join-Path $smokeBase "edge-$i"
        $jobs += Start-Job -ScriptBlock {
            param($exe, $profDir, $url)
            $out = & $exe --headless --disable-gpu --no-first-run --no-default-browser-check "--user-data-dir=$profDir" '--host-resolver-rules=MAP * 127.0.0.1' '--virtual-time-budget=1500' --dump-dom $url 2>$null | Out-String
            return $out
        } -ArgumentList $edge, $prof, $t.Url
    }
    $null = Wait-Job -Job $jobs -Timeout 25
    $edgeFailures = [System.Collections.Generic.List[string]]::new()
    for ($i = 0; $i -lt $targets.Count; $i++) {
        $t = $targets[$i]
        $j = $jobs[$i]
        if ($j.State -ne 'Completed') {
            $edgeFailures.Add("$($t.Name) timed out ($($j.State))")
            continue
        }
        $dom = (Receive-Job -Job $j) -join "`n"
        if (-not $dom.Contains($t.Token)) {
            $edgeFailures.Add("$($t.Name) missing '$($t.Token)'")
        }
        if ($t.Name -like 'site-*') {
            $m = [regex]::Match($dom, 'data-theme="([^"]+)"')
            if (-not $m.Success) { $edgeFailures.Add("$($t.Name) missing data-theme") }
        }
    }
    $jobs | Remove-Job -Force -ErrorAction SilentlyContinue
    if ($edgeFailures.Count -gt 0) {
        foreach ($ef in $edgeFailures) { Write-Host "  FAIL  $ef" -ForegroundColor Red }
        $sw.Stop()
        Exit-Check 1 "$($edgeFailures.Count) offline file:// Edge failure(s) in $([int]$sw.Elapsed.TotalMilliseconds) ms"
    }
    $sw.Stop()
    Exit-Check 0 "10/10 kit + 6/6 help SHA-256 verified, $($sitePages.Count) site pages + HelpPages.vb clean, $($targets.Count) offline file:// Edge checks PASS in $([int]$sw.Elapsed.TotalMilliseconds) ms"
} finally {
    Remove-FileDoItem -Path $smokeBase -Permanent -IgnoreErrors
}
