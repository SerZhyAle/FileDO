<#
.SYNOPSIS
  Generates docs/guides/search-index.js for offline 5-language site search.
#>
[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$docs = Join-Path $root 'docs'
$outPath = Join-Path $docs 'guides\search-index.js'

function Strip-Html([string]$s) {
    if (-not $s) { return '' }
    $s = [regex]::Replace($s, '<script[\s\S]*?</script>', ' ')
    $s = [regex]::Replace($s, '<style[\s\S]*?</style>', ' ')
    $s = [regex]::Replace($s, '<[^>]+>', ' ')
    $s = [System.Net.WebUtility]::HtmlDecode($s)
    $s = [regex]::Replace($s, '\s+', ' ').Trim()
    return $s
}

function Extract-LangSpan([string]$html, [string]$lang) {
    $pattern = '<span\s+data-l="' + $lang + '"[^>]*>([\s\S]*?)</span>'
    $matches = [regex]::Matches($html, $pattern)
    if ($matches.Count -eq 0) { return '' }
    $parts = foreach ($m in $matches) { Strip-Html $m.Groups[1].Value }
    return ($parts -join ' ')
}

$entries = New-Object System.Collections.Generic.List[object]

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
$global:LASTEXITCODE = 0
$pages = @()
foreach ($folder in 'commander', 'guides') {
    # Ordinal order, as the disk walk gave it: the written index keeps the pages in this order.
    $files = [string[]]@(Get-FileDoListing -Path (Join-Path $docs $folder) -Name '*.html')
    [Array]::Sort($files, [StringComparer]::OrdinalIgnoreCase)
    $pages += $files | ForEach-Object { @{ Path = $_; Rel = "$folder/$([IO.Path]::GetFileName($_))"; Kind = 'multi' } }
}

$missing = @(Get-FileDoMissingPath -Path @($pages | ForEach-Object { foreach ($l in 'de', 'fr') { Join-Path $docs ("$l\" + $_.Rel.Replace('/', '\')) } }))
foreach ($p in $pages) {
    $html = [IO.File]::ReadAllText($p.Path, [Text.Encoding]::UTF8)
    $titleMatch = [regex]::Match($html, '<title>([\s\S]*?)</title>')
    $enTitle = if ($titleMatch.Success) { Strip-Html $titleMatch.Groups[1].Value } else { $p.Rel }
    $h1Match = [regex]::Match($html, '<h1[^>]*>([\s\S]*?)</h1>')
    $h1Html = if ($h1Match.Success) { $h1Match.Groups[1].Value } else { '' }
    $ruTitle = (Extract-LangSpan $h1Html 'ru'); if (-not $ruTitle) { $ruTitle = $enTitle }
    $uaTitle = (Extract-LangSpan $h1Html 'ua'); if (-not $uaTitle) { $uaTitle = $enTitle }

    $enBody = (Extract-LangSpan $html 'en'); if (-not $enBody) { $enBody = Strip-Html $html }
    $ruBody = (Extract-LangSpan $html 'ru'); if (-not $ruBody) { $ruBody = $enBody }
    $uaBody = (Extract-LangSpan $html 'ua'); if (-not $uaBody) { $uaBody = $enBody }

    $dePath = Join-Path $docs ("de\" + $p.Rel.Replace('/', '\'))
    $deTitle = $enTitle; $deBody = $enBody
    if ($missing -notcontains $dePath) {
        $deHtml = [IO.File]::ReadAllText($dePath, [Text.Encoding]::UTF8)
        $m = [regex]::Match($deHtml, '<title>([\s\S]*?)</title>')
        if ($m.Success) { $deTitle = Strip-Html $m.Groups[1].Value }
        $deBody = Strip-Html $deHtml
    }

    $frPath = Join-Path $docs ("fr\" + $p.Rel.Replace('/', '\'))
    $frTitle = $enTitle; $frBody = $enBody
    if ($missing -notcontains $frPath) {
        $frHtml = [IO.File]::ReadAllText($frPath, [Text.Encoding]::UTF8)
        $m = [regex]::Match($frHtml, '<title>([\s\S]*?)</title>')
        if ($m.Success) { $frTitle = Strip-Html $m.Groups[1].Value }
        $frBody = Strip-Html $frHtml
    }

    $entries.Add([ordered]@{
        url = $p.Rel
        title = [ordered]@{ en = $enTitle; ru = $ruTitle; ua = $uaTitle; de = $deTitle; fr = $frTitle }
        text = [ordered]@{
            en = $enBody.Substring(0, [Math]::Min(600, $enBody.Length))
            ru = $ruBody.Substring(0, [Math]::Min(600, $ruBody.Length))
            ua = $uaBody.Substring(0, [Math]::Min(600, $uaBody.Length))
            de = $deBody.Substring(0, [Math]::Min(600, $deBody.Length))
            fr = $frBody.Substring(0, [Math]::Min(600, $frBody.Length))
        }
    })
}

$json = $entries | ConvertTo-Json -Depth 4 -Compress
$js = "window.SZA_SITE_SEARCH_INDEX = $json;`n"
[IO.File]::WriteAllText($outPath, $js, [Text.UTF8Encoding]::new($false))
Write-Host "write-site-search: wrote $outPath ($($entries.Count) pages)"
