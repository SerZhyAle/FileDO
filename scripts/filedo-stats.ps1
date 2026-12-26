#Requires -Version 7.0
# Report recorded FileDO helper statistics, or measure a step both ways (FILEDO-1137).
# Runs the canon's tools/harness/filedo-stats.ps1 over this repository's helper: that tool loads
# `lib/filedo-cli.ps1` from its own folder, so it is copied beside a one-line loader in a temp folder.
#   pwsh -File scripts/filedo-stats.ps1 report [-Json] [-Repo FileDo] [-Step hash]
#   pwsh -File scripts/filedo-stats.ps1 measure -Step <name|all> [-Runs 5] [-Fresh] [-Json]
# Exit codes: 0 ok; 1 measurement failure; 2 invalid arguments or no canon checkout.
$canon = if ($env:SZA_CANON_ROOT) { $env:SZA_CANON_ROOT } else { 'P:\WEB\sza-unified-rules' }
$tool = Join-Path $canon 'tools\harness\filedo-stats.ps1'
if (-not (Test-Path -LiteralPath $tool -PathType Leaf)) {
    Write-Host "filedo-stats: canon tool not found ($tool); set SZA_CANON_ROOT" -ForegroundColor Yellow
    exit 2
}
$work = Join-Path ([IO.Path]::GetTempPath()) ('filedo-stats-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$code = 1
try {
    [void][IO.Directory]::CreateDirectory((Join-Path $work 'lib'))
    [IO.File]::Copy($tool, (Join-Path $work 'filedo-stats.ps1'))
    $helper = (Join-Path $PSScriptRoot 'filedo-cli.ps1').Replace("'", "''")
    [IO.File]::WriteAllText((Join-Path $work 'lib\filedo-cli.ps1'), ". '$helper'`n")
    # The old compile-check-hash fallback rows timed the availability check only: the log keeps them, the
    # report does not take them for the native time (FILEDO-1202). The step now records as compile-check-sha1.
    $extra = @()
    if ($args -notcontains 'measure' -and $args -notcontains '-LogPath') {
        . (Join-Path $PSScriptRoot 'filedo-cli.ps1')
        $log = Resolve-FileDoStatsLogPath
        if ($log -and [IO.File]::Exists($log)) {
            $copy = Join-Path $work 'stats.jsonl'
            [IO.File]::WriteAllLines($copy, [string[]]@([IO.File]::ReadLines($log) |
                    Where-Object { -not ($_.Contains('"step":"compile-check-hash"') -and $_.Contains('"way":"fallback"')) }))
            $extra = '-LogPath', $copy
        }
    }
    & pwsh -NoProfile -File (Join-Path $work 'filedo-stats.ps1') @args @extra
    $code = $LASTEXITCODE
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}
exit $code
