#Requires -Version 7.0
<#
.SYNOPSIS
  Runs filedo_commander.exe --help-capture over Commander help pages in one language, checks what was
  written and lists what is not in each picture (FILEDO-0500, FILEDO-0489).

.DESCRIPTION
  Opens windows off the screen, so it runs on the stage machine, in its interactive session:

    pwsh -File check-commander-help-capture.ps1 -Exe <dist\commander\filedo_commander.exe> -Out <folder> -Lang en -Theme light

  -Out is the staged output: <page>.<lang>.<theme>.png plus .png.json, and stage.<lang>.<theme>.json
  with the identity of the program that drew them. Nothing goes into docs\help from here: after the
  pictures are reviewed, "filedo_win.exe --build-help docs\help" with FILEDO_HELP_STAGE=<folder> (all
  languages and both themes in it) takes them as they are.

  The page ids come from -Pages; without it, the first 25 pages of filedo_wpf\CommanderHelpContent.vb,
  spelled out below. Without -Theme both themes are taken.

  Exit code: 0 = every page wrote a picture and data that say the asked page, language, theme and
  size, and every absent element has a reason that is not "no element with the locator", 1 =
  otherwise, 2 = could not run.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string]$Exe,
    [Parameter(Mandatory)] [string]$Out,
    [ValidateSet('en', 'ru', 'uk', 'de', 'fr')] [string]$Lang = 'en',
    [ValidateSet('dark', 'light')] [string[]]$Theme = @('dark', 'light'),
    [string[]]$Pages
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

# The width and height a PNG says it has (the IHDR chunk).
function Get-PngSize([string]$Path) {
    $head = [byte[]]::new(24)
    $stream = [IO.File]::OpenRead($Path)
    try { if ($stream.Read($head, 0, 24) -ne 24) { return 'no header' } } finally { $stream.Dispose() }
    $width, $height = foreach ($at in 16, 20) {
        [Net.IPAddress]::NetworkToHostOrder([BitConverter]::ToInt32($head, $at))
    }
    "${width}x${height}"
}

. (Join-Path $PSScriptRoot 'filedo-cli.ps1')
if (-not (Test-FileDoPath -Path $Exe -PathType Leaf)) {
    Write-Host "commander-help-capture: COULD NOT VERIFY (no $Exe)"
    exit 2
}
$Exe = (Resolve-Path -LiteralPath $Exe).Path
if (-not $Pages) {
    $settings = 'general', 'colours', 'file-colours', 'font-list', 'layout', 'folders-tabs', 'hotlist',
    'selection-mouse', 'quick-search', 'drives-network', 'keys', 'copy-move-delete', 'questions',
    'my-programs', 'open-with', 'startup-windows', 'settings-file', 'total-commander', 'about'
    $Pages = @('commander', 'commander-copy-move', 'commander-attributes', 'commander-dates', 'commander-command-line') +
    @($settings | ForEach-Object { "commander-settings-$_" }) + 'commander-first-start'
}
$Pages = @($Pages -split ',' | Where-Object { $_ })
New-FileDoDirectory -Path $Out
$Out = (Resolve-Path -LiteralPath $Out).Path

$failures = 0
$runs = 0
$taken = [Collections.Generic.List[string]]::new()
foreach ($page in $Pages) {
    foreach ($one in $Theme) {
        $runs++
        $png = Join-Path $Out "$page.$Lang.$one.png"
        foreach ($old in $png, "$png.json") { Remove-FileDoItem -Path $old -Permanent -IgnoreErrors }
        $run = Start-Process -FilePath $Exe -ArgumentList '--help-capture', $page, '--out', "`"$png`"", '--lang', $Lang, '--theme', $one -PassThru
        if (-not $run.WaitForExit(120000)) { $run.Kill($true); $run.WaitForExit() }
        $data = $null
        $gone = @(Get-FileDoMissingPath -Path "$png.json", $png)
        if ($gone -notcontains "$png.json") { $data = Get-Content -LiteralPath "$png.json" -Raw | ConvertFrom-Json }
        if ($run.ExitCode -ne 0 -or -not $data -or $gone -contains $png) {
            $why = if ($data -and $data.PSObject.Properties['error']) { $data.error } else { 'no picture or data' }
            Write-Host "  FAIL  $page $one : exit $($run.ExitCode), $why"
            $failures++
            continue
        }
        $size = Get-PngSize $png
        $said = "$($data.page) $($data.lang) $($data.theme) $($data.width)x$($data.height)"
        if ($said -cne "$page $Lang $one $size") {
            Write-Host "  FAIL  $page $one : the data says '$said', asked and drawn '$page $Lang $one $size'"
            $failures++
            continue
        }
        $taken.Add("$page.$Lang.$one.png")
        $notes = foreach ($reason in $data.reasons.PSObject.Properties) {
            if ($reason.Value -like 'no element with the locator*') { $failures++ }
            "$($reason.Name): $($reason.Value)"
        }
        Write-Host "  ok    $page $one : $($data.width)x$($data.height), $(@($data.pins).Count) pin(s)$(if ($notes) { '; absent ' + ($notes -join '; ') })"
    }
}

# The identity of the build, one manifest per language and theme set of this invocation.
$build = [ordered]@{
    file    = Split-Path $Exe -Leaf
    version = Get-FileDoFileVersion -Path $Exe
    sha256  = Get-FileDoSha256 -Path $Exe -Upper
}
$manifest = Join-Path $Out "stage.$Lang.$($Theme -join '-').json"
[ordered]@{ lang = $Lang; themes = $Theme; build = $build; expected = $runs; pictures = $taken } |
    ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $manifest -Encoding utf8
Write-Host "commander-help-capture: build $($build.file) $($build.version) sha256 $($build.sha256)"
Write-Host "commander-help-capture: $($taken.Count) of $runs picture(s) written and matching"

if ($failures) {
    Write-Host "commander-help-capture: FAIL ($failures problem(s) in $runs run(s))"
    exit 1
}
Write-Host "commander-help-capture: PASS ($runs run(s) in $Out)"
exit 0
