#Requires -Version 7.0
<#
.SYNOPSIS
    The diagnostic statistics of filedo and filedoserv (FILEDO-1156): switch them, and show where the time goes.

.DESCRIPTION
    on / off   Switch the mode. filedo.exe reads HKCU\Software\FileDO CallStatistics at each start; filedoserv looks every
               minute for the file call-statistics.on in its data folder, which only an administrator may write.
    status     What is switched on, where the lines are and how many there are.
    report     Total and tail time per verb, the stages it went to, MCP function and client call/failure tables, and
               the places slow calls were seen waiting in. "process start" counts real starts only. A pre-started spare
               and a line of an older build (no launch field, "unknown") are counted apart, with medians per launch kind
               and per console kind.

    A line holds no path and no file name. Lines are kept for 14 days, 2 GB a day and
    6 GB in all, and never leave this PC.

.PARAMETER Client
    Count only the MCP calls whose client name or "name version" matches this wildcard.

.PARAMETER Version
    Count only the calls of one build; two values print both builds side by side per verb.

.PARAMETER SortBy
    Rank the stages by their total time (sum) or by their slow end (tail, the 95th percentile of the calls that had them).

.PARAMETER Path
    Read this file or folder instead of the lines of this user.

.OUTPUTS
    Exit 0 - done; 1 - the switch could not be set; 2 - there are no lines to report.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)][ValidateSet('on', 'off', 'status', 'report')][string]$Action = 'report',
    [string]$Path = (Join-Path $env:LOCALAPPDATA 'FileDO\callstat'),
    [string]$ServicePath = (Join-Path $env:ProgramData 'FileDO Service\callstat'),
    [string]$Verb = '*',
    [string]$Client = '*',
    [string[]]$Version,
    [datetime]$Since = (Get-Date).Date.AddDays(-1),
    [ValidateRange(1, 200)][int]$Top = 15,
    [ValidateSet('sum', 'tail')][string]$SortBy = 'sum',
    [switch]$Service
)
$ErrorActionPreference = 'Stop'
$key = 'HKCU:\Software\FileDO'
$flag = Join-Path (Split-Path $ServicePath) 'call-statistics.on'

function Invoke-Elevated([string]$Command) {
    $encoded = "try { $Command; exit 0 } catch { exit 1 }"
    (Start-Process pwsh -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-Command', $encoded).ExitCode
}

# callstat/report reads the lines: a busy day is 600 MB of them, minutes for a script and two seconds for it.
function Show-Report([string]$From, [string[]]$More) {
    $ask = @('-path', $From, '-verb', $Verb, '-since', $Since.ToString('o'), '-top', $Top, '-sort', $SortBy) + $More
    if ($Since.Kind -eq 'Unspecified') { $ask[5] = [datetime]::SpecifyKind($Since, 'Local').ToString('o') }
    $ask[1] = $PSCmdlet.GetUnresolvedProviderPathFromPSPath($From)
    Push-Location (Split-Path $PSScriptRoot)
    try { & go run ./callstat/report @ask | Out-Host } finally { Pop-Location }
}

switch ($Action) {
    { $_ -in 'on', 'off' } {
        $value = [int]($Action -eq 'on')
        $null = New-Item -Path $key -Force:(-not (Test-Path $key)) -ErrorAction SilentlyContinue
        Set-ItemProperty -Path $key -Name CallStatistics -Value $value -Type DWord
        $do = if ($value) { "[IO.File]::WriteAllText('$flag', '')" } else { "[IO.File]::Delete('$flag')" }
        if (-not (Get-Service FileDOServ -ErrorAction SilentlyContinue)) { "call statistics: filedo $Action; the service is not installed"; exit 0 }
        if (Invoke-Elevated $do) { "call statistics: filedo $Action; the service could not be switched"; exit 1 }
        "call statistics: filedo $Action, filedoserv $Action (within a minute)"
        exit 0
    }
    'status' {
        $on = (Get-ItemProperty $key -ErrorAction SilentlyContinue).CallStatistics -eq 1
        "filedo: $($on ? 'on' : 'off'); lines in $Path"
        Get-ChildItem -LiteralPath $Path -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -like 'calls-*.jsonl' -or $_.Name -like 'calls-*.jsonl.gz' } |
            Group-Object { if ($_.Name -match '^calls-(\d{8})\.') { $Matches[1] } else { $_.Name } } |
            Sort-Object Name |
            ForEach-Object {
                # dayLimit in callstat/callstat.go: a full day takes no more lines.
                $sum = ($_.Group | Measure-Object -Property Length -Sum).Sum
                $lastWrite = ($_.Group | Sort-Object LastWriteTime | Select-Object -Last 1).LastWriteTime
                $gzCount = @($_.Group | Where-Object { $_.Name -like '*.gz' }).Count
                $fullNote = $sum -ge 2GB ? ('; full since {0:t}, later calls of this day are not recorded' -f $lastWrite) : ''
                if ($gzCount -eq 0 -and $_.Group.Count -eq 1) {
                    '  {0}  {1:n0} bytes{2}' -f $_.Group[0].Name, $sum, $fullNote
                } else {
                    '  calls-{0}  {1:n0} bytes ({2} gz, {3} active){4}' -f $_.Name, $sum, $gzCount, ($_.Group.Count - $gzCount), $fullNote
                }
            }
        "filedoserv: switch $flag, lines in $ServicePath (administrator rights to read)"
        exit 0
    }
}

if ($Service) {
    $copy = Join-Path ([IO.Path]::GetTempPath()) "callstat-$PID"
    $null = New-Item -ItemType Directory -Force $copy
    try {
        if (Invoke-Elevated "Copy-Item -Path '$ServicePath\*' -Include 'calls-*.jsonl','calls-*.jsonl.gz' -Destination '$copy'") { 'the lines of the service could not be read'; exit 2 }
        Show-Report $copy '-service'
    } finally { Remove-Item -LiteralPath $copy -Recurse -Force }
    exit ($LASTEXITCODE ? 2 : 0)
}

Show-Report $Path @(
    if ($Client -ne '*') { '-client', $Client }
    if ($Version) { '-version', ($Version -join ',') }
)
exit ($LASTEXITCODE ? 2 : 0)
