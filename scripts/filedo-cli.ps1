# Shared FileDO CLI wrapper for repository automation scripts (FILEDO-0312, FILEDO-1137).
# Works under both PowerShell 7 (pwsh) and Windows PowerShell 5.1 (powershell).
# Probes `filedo commands --compact --json` (else `commands --json`) once per
# process, keeps the answer in a per-executable disk cache (FILEDO_CLI_PROBE_CACHE:
# a file path, or off), uses `nohist --json` when supported, detects CLI/JSON
# friction, and falls back to native PowerShell when filedo.exe is unavailable or
# lacks the requested operation.
# Every step writes one record (step, operation, way, ms, exit code, reason,
# repo, pid) to FILEDO_CLI_STATS_LOG, else filedo-stats.jsonl in the portfolio
# folder. Statistics are off on CI and never fail the caller.
# Report and measure: scripts/filedo-stats.ps1. Verified by: tests/test-filedo-cli.ps1
#
# This copy follows the canon's tools/harness/lib/filedo-cli.ps1 and differs where
# this repository has to:
#   - dist/bin/filedo.exe is never a candidate: it is the program under test, and a
#     script must not judge a build with that same build;
#   - the delivery folder is a fixed candidate, as before;
#   - statistics are off when CI or GITHUB_ACTIONS is set (the log path override wins);
#   - the record's repo name is this repository when SZA_PROJECT_ROOT is unset;
#   - New-FileDoDirectory, Get-FileDoListing, Get-FileDoListingSet and Compare-FileDoFolder are added;
#   - so are Get-FileDoText, Set-FileDoText, Get-FileDoFreeLetter, Get-FileDoHostPath and Stop-FileDoProcess;
#   - and Add-FileDoLine, Test-FileDoPath and Set-FileDoBytes (FILEDO-1218);
#   - and Get-FileDoMissingPath, the batched form of Test-FileDoPath (FILEDO-1443);
#   - an existence question asked before any probe calls the program at once (FILEDO-1461);
#   - repeated existence questions reuse a lazy resident `filedo mcp` client (FILEDO-1487);
#   - Get-FileDoFileSize and Set-FileDoHidden (FILEDO-1466);
#   - Resolve-FileDoPath, Export-FileDoZipEntry, Get-FileDoUrlStatus, Get-FileDoUrlFile and Get-FileDoUrlText (FILEDO-1598);
#   - Invoke-FileDoRun, supervised external-program logging with --echo and exact child exit code (FILEDO-1846).
#   - repeated Set-FileDoText calls write through one resident `filedo engine serve` session (FILEDO-1867).

if (-not (Get-Variable -Name 'FileDoCliProbed' -Scope Script -ErrorAction SilentlyContinue)) {
    $script:FileDoCliProbed = $false
}
if (-not (Get-Variable -Name 'FileDoCliCache' -Scope Script -ErrorAction SilentlyContinue)) {
    $script:FileDoCliCache = $null
}
if (-not (Get-Variable -Name 'FileDoCliFallbackReason' -Scope Script -ErrorAction SilentlyContinue)) {
    $script:FileDoCliFallbackReason = ''
}
if (-not (Get-Variable -Name 'FileDoExistsExe' -Scope Script -ErrorAction SilentlyContinue)) {
    $script:FileDoExistsExe = $null
}

function Reset-FileDoCliCache {
    Close-FileDoMcpClient
    Close-FileDoEngineClient
    $global:FileDoCliEngineWriteCount = 0
    $global:FileDoCliEngineBrokenExe = ''
    $global:FileDoCliMcpExistsCount = 0
    $global:FileDoCliMcpMissingToolExe = ''
    $global:FileDoCliMcpBrokenExe = ''
    $script:FileDoCliCache = $null
    $script:FileDoCliProbed = $false
    $script:FileDoCliFallbackReason = ''
    $script:FileDoExistsExe = $null
}

function Resolve-FileDoStatsLogPath {
    $override = $env:FILEDO_CLI_STATS_LOG
    if (-not [string]::IsNullOrWhiteSpace($override)) {
        $trimmed = $override.Trim()
        if ($trimmed -iin @('0', 'off', 'none', 'false')) { return '' }
        return $trimmed
    }
    if ($env:CI -or $env:GITHUB_ACTIONS) { return '' }
    $pqRoot = $env:SZA_PORTFOLIO_ROOT
    if ([string]::IsNullOrWhiteSpace($pqRoot)) {
        $profileDir = $env:USERPROFILE
        if ([string]::IsNullOrWhiteSpace($profileDir)) { $profileDir = [Environment]::GetFolderPath('UserProfile') }
        if ([string]::IsNullOrWhiteSpace($profileDir)) { return '' }
        $pqRoot = Join-Path (Join-Path $profileDir '.sza') 'portfolio'
    }
    if (-not [IO.Directory]::Exists($pqRoot)) { return '' }
    return (Join-Path $pqRoot 'filedo-stats.jsonl')
}

function Get-FileDoFallbackReason {
    param([string]$Default = 'op-missing')
    if ($env:FILEDO_CLI_DISABLE -eq '1') { return 'disabled' }
    if (-not [string]::IsNullOrEmpty($script:FileDoCliFallbackReason)) { return $script:FileDoCliFallbackReason }
    return $Default
}

function Get-FileDoStatsRepoName {
    if (-not [string]::IsNullOrWhiteSpace($env:SZA_PROJECT_ROOT)) {
        try { return [IO.Path]::GetFileName($env:SZA_PROJECT_ROOT.TrimEnd('\', '/')) } catch { }
    }
    return [IO.Path]::GetFileName([IO.Path]::GetDirectoryName($PSScriptRoot))
}

function ConvertTo-FileDoJsonString {
    # A JSON string literal. ConvertTo-Json costs tens of milliseconds on its first use in a process.
    param([AllowNull()][string]$Value)
    if ($null -eq $Value) { return '""' }
    $sb = [Text.StringBuilder]::new($Value.Length + 2)
    [void]$sb.Append('"')
    for ($i = 0; $i -lt $Value.Length; $i++) {
        $ch = $Value[$i]
        $code = [int]$ch
        if ($code -eq 34 -or $code -eq 92) { [void]$sb.Append([char]92).Append($ch) }
        elseif ($code -lt 0x20) { [void]$sb.Append('\u').Append($code.ToString('x4')) }
        else { [void]$sb.Append($ch) }
    }
    [void]$sb.Append('"')
    return $sb.ToString()
}

function Write-FileDoStatRecord {
    param(
        [Parameter(Mandatory)][string]$Step,
        [Parameter(Mandatory)][ValidateSet('filedo', 'fallback')][string]$Way,
        [Parameter(Mandatory)][double]$Ms,
        [int]$ExitCode = 0,
        [string]$Reason = '',
        [string]$Operation = '',
        [string]$Repo = ''
    )

    try {
        $logPath = Resolve-FileDoStatsLogPath
        if ([string]::IsNullOrWhiteSpace($logPath)) { return }
        if (-not [string]::IsNullOrWhiteSpace($env:FILEDO_CLI_STATS_LOG)) {
            $dir = Split-Path -Parent $logPath
            if ($dir -and -not [IO.Directory]::Exists($dir)) {
                [void][IO.Directory]::CreateDirectory($dir)
            }
        }
        $repoName = if (-not [string]::IsNullOrWhiteSpace($Repo)) { $Repo } else { Get-FileDoStatsRepoName }
        $inv = [Globalization.CultureInfo]::InvariantCulture
        $line = '{"timestampUtc":' + (ConvertTo-FileDoJsonString ([DateTime]::UtcNow.ToString('o', $inv))) +
            ',"step":' + (ConvertTo-FileDoJsonString $Step) +
            ',"operation":' + (ConvertTo-FileDoJsonString $Operation) +
            ',"way":' + (ConvertTo-FileDoJsonString $Way) +
            ',"ms":' + [Math]::Round([Math]::Max(0.0, $Ms), 2).ToString($inv) +
            ',"exitCode":' + $ExitCode.ToString($inv) +
            ',"reason":' + (ConvertTo-FileDoJsonString $Reason) +
            ',"repo":' + (ConvertTo-FileDoJsonString $repoName) +
            ',"pid":' + $PID.ToString($inv) + '}' + [Environment]::NewLine
        $utf8 = [Text.UTF8Encoding]::new($false)
        for ($attempt = 0; $attempt -lt 2; $attempt++) {
            try {
                [IO.File]::AppendAllText($logPath, $line, $utf8)
                break
            } catch [IO.IOException] {
                if ($attempt -eq 0) { Start-Sleep -Milliseconds 15 }
            }
        }
    } catch {
        # Never turn statistics telemetry into a caller failure.
    }
}

function Write-FileDoFrictionRecord {
    param(
        [Parameter(Mandatory)][string]$Operation,
        [Parameter(Mandatory)][string[]]$Arguments,
        [Parameter(Mandatory)][int]$ExitCode,
        [Parameter(Mandatory)][string]$Friction,
        [string]$FixHint = '',
        [string]$RawTail = ''
    )

    $logPath = $env:FILEDO_CLI_FRICTION_LOG
    if ([string]::IsNullOrWhiteSpace($logPath)) { return }

    try {
        $dir = Split-Path -Parent $logPath
        if ($dir -and -not [IO.Directory]::Exists($dir)) {
            [void][IO.Directory]::CreateDirectory($dir)
        }
        $tail = if ($RawTail.Length -gt 600) { $RawTail.Substring($RawTail.Length - 600) } else { $RawTail }
        $row = [ordered]@{
            timestampUtc = [DateTime]::UtcNow.ToString('o')
            operation    = $Operation
            arguments    = @($Arguments)
            exitCode     = $ExitCode
            friction     = $Friction
            fixHint      = $FixHint
            outputTail   = $tail
        }
        $line = ($row | ConvertTo-Json -Compress -Depth 4) + [Environment]::NewLine
        [IO.File]::AppendAllText($logPath, $line, [Text.UTF8Encoding]::new($false))
    } catch {
        # Never turn friction telemetry into a caller failure.
    }
}

function Get-FileDoFrictionFixHint {
    param(
        [string]$Operation,
        [int]$ExitCode,
        [string]$FrictionText,
        [string]$RawText
    )

    $combined = "$FrictionText $RawText"
    if ($combined -match 'nohist|Expected --name with one non-empty value') {
        return "Accept/ignore 'nohist' across all FileDO command families (query/vd) or filter by 'commands --json' options."
    }
    if ($combined -match 'non-JSON|JSON parse|empty output') {
        return "Ensure 'filedo $Operation --json' emits a single valid JSON object on stdout even on errors."
    }
    if ($combined -match 'ExitCode mismatch') {
        return "Align process exitCode with the JSON payload 'exitCode' field for 'filedo $Operation'."
    }
    if ($ExitCode -eq 10) {
        return "Verify CLI argument order/flags for 'filedo $Operation' against 'filedo commands --json' and consider accepting standard option aliases."
    }
    return "Inspect 'filedo $Operation' failure (exit $ExitCode) and log a FileDO fix ticket if unexpected."
}

function Invoke-FileDoExe {
    # FileDO writes UTF-8, while PowerShell decodes a native program with the console encoding: an OEM console
    # (cp866) would damage every non-ASCII path in the answer.
    param(
        [Parameter(Mandatory)][string]$Exe,
        [Parameter(Mandatory)][string[]]$Arguments
    )
    $saved = $null
    try {
        $saved = [Console]::OutputEncoding
        [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
    } catch {
        $saved = $null
    }
    try {
        & $Exe @Arguments 2>&1
    } finally {
        if ($null -ne $saved) {
            try { [Console]::OutputEncoding = $saved } catch { }
        }
    }
}

function Get-FileDoPathCommand {
    # A direct PATH scan: Get-Command takes about three seconds to say that a program is not there (command
    # discovery over the installed modules), which every CI runner would pay. On Windows only names with an
    # extension count: a PATH entry may hold an extensionless 'filedo' (a Git Bash shim in ~/bin), and calling
    # it opens the "Select an app" dialog, which blocks the caller.
    $names = if ($env:OS -eq 'Windows_NT') { 'filedo.exe', 'filedo.com', 'filedo.cmd', 'filedo.bat' } else { 'filedo' }
    foreach ($dir in ([string]$env:PATH).Split([IO.Path]::PathSeparator)) {
        $dir = $dir.Trim().Trim('"')
        if (-not $dir) { continue }
        foreach ($name in $names) {
            $candidate = "$($dir.TrimEnd('\', '/'))$([IO.Path]::DirectorySeparatorChar)$name"
            if ([IO.File]::Exists($candidate)) { return $candidate }
        }
    }
    return $null
}

function Find-FileDoExe {
    # The first candidate that is a file, or nothing. No program is started.
    $candidates = New-Object System.Collections.Generic.List[string]
    if (-not [string]::IsNullOrWhiteSpace($env:FILEDO_CLI_EXE)) {
        [void]$candidates.Add($env:FILEDO_CLI_EXE)
    }
    $onPath = Get-FileDoPathCommand
    if ($onPath) {
        [void]$candidates.Add($onPath)
    }
    [void]$candidates.Add('C:\GD\tc\SZA\_APP\filedo.exe')

    foreach ($c in $candidates) {
        if (-not $c) { continue }
        # A relative candidate is relative to the PowerShell location, not to the process folder.
        try { $full = ConvertTo-FileDoFullPath $c } catch { continue }
        if ([IO.File]::Exists($full)) { return $full }
    }
    return $null
}

# The probe cache shares its folder, file name and `sza-filedo-probe-v2` layout with the canon's
# tools/harness/lib/filedo-cli.ps1: header, exe path, byte length, LastWriteTimeUtc ticks, the
# operations, the nohist operations, then one tab-separated line of options per operation.
function Resolve-FileDoProbeCachePath {
    param([Parameter(Mandatory)][string]$ExePath)
    $override = $env:FILEDO_CLI_PROBE_CACHE
    if (-not [string]::IsNullOrWhiteSpace($override)) {
        $trimmed = $override.Trim()
        if ($trimmed -iin @('0', 'off', 'none', 'false')) { return '' }
        return $trimmed
    }
    $base = if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        [IO.Path]::Combine($env:LOCALAPPDATA, 'sza', 'filedo-cli-probe-cache')
    } else {
        [IO.Path]::Combine([IO.Path]::GetTempPath(), 'sza-filedo-cli-probe-cache')
    }
    $safe = $ExePath.ToLowerInvariant()
    foreach ($ch in [IO.Path]::GetInvalidFileNameChars()) { $safe = $safe.Replace($ch, [char]'_') }
    $safe = $safe.Replace([char]' ', [char]'_')
    if ($safe.Length -gt 120) { $safe = $safe.Substring(0, 40) + '__' + $safe.Substring($safe.Length - 78) }
    return [IO.Path]::Combine($base, "probe-$safe.tsv")
}

function Read-FileDoProbeCache {
    # The cached probe of exactly this executable, or nothing. Option lines stay unparsed until asked for.
    param(
        [Parameter(Mandatory)][string]$CachePath,
        [Parameter(Mandatory)][string]$ExePath,
        [Parameter(Mandatory)][long]$Length,
        [Parameter(Mandatory)][long]$LastWriteTicks
    )
    if (-not [IO.File]::Exists($CachePath)) { return $null }
    try {
        $lines = [IO.File]::ReadAllLines($CachePath, [Text.Encoding]::UTF8)
        $inv = [Globalization.CultureInfo]::InvariantCulture
        if ($lines.Length -lt 6 -or $lines[0] -cne 'sza-filedo-probe-v2') { return $null }
        if (-not [string]::Equals($lines[1], $ExePath, [StringComparison]::OrdinalIgnoreCase)) { return $null }
        if ($lines[2] -cne $Length.ToString($inv) -or $lines[3] -cne $LastWriteTicks.ToString($inv)) { return $null }
        $ops = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
        foreach ($name in $lines[4].Split([char]9)) { if ($name) { [void]$ops.Add($name) } }
        if ($ops.Count -eq 0) { return $null }
        $noHistOps = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
        foreach ($name in $lines[5].Split([char]9)) { if ($name) { [void]$noHistOps.Add($name) } }
        return @{
            Exe            = $ExePath
            Ops            = $ops
            NoHistOps      = $noHistOps
            Options        = @{}
            RawOptionLines = $lines
        }
    } catch {
        return $null
    }
}

function Write-FileDoProbeCache {
    param(
        [Parameter(Mandatory)][string]$CachePath,
        [Parameter(Mandatory)][long]$Length,
        [Parameter(Mandatory)][long]$LastWriteTicks,
        [Parameter(Mandatory)][hashtable]$Cache
    )
    $tmpPath = ''
    try {
        $inv = [Globalization.CultureInfo]::InvariantCulture
        $sb = [Text.StringBuilder]::new(4096)
        [void]$sb.Append("sza-filedo-probe-v2`n").Append($Cache.Exe).Append("`n")
        [void]$sb.Append($Length.ToString($inv)).Append("`n").Append($LastWriteTicks.ToString($inv)).Append("`n")
        [void]$sb.Append([string]::Join("`t", [string[]]@($Cache.Ops))).Append("`n")
        [void]$sb.Append([string]::Join("`t", [string[]]@($Cache.NoHistOps))).Append("`n")
        foreach ($opName in $Cache.Options.Keys) {
            [void]$sb.Append($opName)
            foreach ($opt in $Cache.Options[$opName]) { [void]$sb.Append("`t").Append([string]$opt) }
            [void]$sb.Append("`n")
        }
        $dir = [IO.Path]::GetDirectoryName($CachePath)
        if ($dir -and -not [IO.Directory]::Exists($dir)) { [void][IO.Directory]::CreateDirectory($dir) }
        # Written beside and then swapped in, so a parallel reader never sees half a file.
        $tmpPath = "$CachePath.$PID." + [guid]::NewGuid().ToString('N').Substring(0, 8) + '.tmp'
        [IO.File]::WriteAllText($tmpPath, $sb.ToString(), [Text.UTF8Encoding]::new($false))
        if ([IO.File]::Exists($CachePath)) { [IO.File]::Delete($CachePath) }
        [IO.File]::Move($tmpPath, $CachePath)
    } catch {
        # Never fail a caller because the probe cache could not be updated.
    } finally {
        if ($tmpPath -and [IO.File]::Exists($tmpPath)) {
            try { [IO.File]::Delete($tmpPath) } catch { }
        }
    }
}

function Resolve-FileDoCli {
    if ($env:FILEDO_CLI_DISABLE -eq '1') {
        $script:FileDoCliFallbackReason = 'disabled'
        return $null
    }
    if ($script:FileDoCliProbed) {
        return $script:FileDoCliCache
    }
    $script:FileDoCliProbed = $true
    $probeSw = [Diagnostics.Stopwatch]::StartNew()

    $exe = Find-FileDoExe
    if (-not $exe) {
        $probeSw.Stop()
        $script:FileDoCliCache = $null
        $script:FileDoCliFallbackReason = 'exe-missing'
        Write-FileDoStatRecord -Step 'probe' -Way 'fallback' -Ms $probeSw.Elapsed.TotalMilliseconds -ExitCode -1 -Reason 'exe-missing' -Operation 'commands'
        return $null
    }

    $cachePath = ''
    $exeLength = -1L
    $exeTicks = -1L
    try {
        $info = [IO.FileInfo]::new($exe)
        $exeLength = $info.Length
        $exeTicks = $info.LastWriteTimeUtc.Ticks
        $cachePath = Resolve-FileDoProbeCachePath -ExePath $exe
        if ($cachePath) {
            $cached = Read-FileDoProbeCache -CachePath $cachePath -ExePath $exe -Length $exeLength -LastWriteTicks $exeTicks
            if ($null -ne $cached) {
                $probeSw.Stop()
                $script:FileDoCliFallbackReason = ''
                $script:FileDoCliCache = $cached
                Write-FileDoStatRecord -Step 'probe' -Way 'filedo' -Ms $probeSw.Elapsed.TotalMilliseconds -ExitCode 0 -Reason 'cache' -Operation 'commands'
                return $script:FileDoCliCache
            }
        }
    } catch {
        $cachePath = ''
    }

    $ops = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
    $noHistOps = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
    $options = @{}
    try {
        # The short list first. A FileDO without the option refuses it with exit 10, which is an
        # expected answer and not friction.
        $probeArgs = @('commands', '--compact', '--json')
        $raw = @(Invoke-FileDoExe -Exe $exe -Arguments $probeArgs)
        $code = $LASTEXITCODE
        if ($code -eq 10) {
            $probeArgs = @('commands', '--json')
            $raw = @(Invoke-FileDoExe -Exe $exe -Arguments $probeArgs)
            $code = $LASTEXITCODE
        }
        $text = [string]::Join("`n", [object[]]$raw).Trim()
        if ($code -ne 0 -or -not $text) {
            $friction = "friction on 'commands --json': exit=$code"
            $hint = "Ensure 'filedo commands --json' returns exit 0 and valid JSON."
            Write-Warning "[filedo-cli] $friction | fix: $hint"
            Write-FileDoFrictionRecord -Operation 'commands' -Arguments $probeArgs -ExitCode $code -Friction $friction -FixHint $hint -RawTail $text
            $probeSw.Stop()
            $script:FileDoCliCache = $null
            $script:FileDoCliFallbackReason = 'probe-failed'
            Write-FileDoStatRecord -Step 'probe' -Way 'fallback' -Ms $probeSw.Elapsed.TotalMilliseconds -ExitCode $code -Reason 'probe-failed' -Operation 'commands'
            return $null
        }
        $manifest = $text | ConvertFrom-Json
        if ($manifest.PSObject.Properties['families']) {
            foreach ($fam in @($manifest.families)) {
                foreach ($op in @($fam.operations)) {
                    if ($op.name) {
                        $opName = [string]$op.name
                        [void]$ops.Add($opName)
                        if ($op.PSObject.Properties['options']) {
                            # A cast, not a pipeline: a pipeline per operation cost a quarter of a second here.
                            $options[$opName] = [string[]]@($op.options)
                            if (@($op.options) -contains 'nohist') { [void]$noHistOps.Add($opName) }
                        }
                    }
                }
            }
        }
        if ($manifest.PSObject.Properties['commands']) {
            foreach ($c in @($manifest.commands)) {
                if ($c.name) { [void]$ops.Add([string]$c.name) }
            }
        }
    } catch {
        $friction = "friction probing '$exe commands --json': $($_.Exception.Message)"
        $hint = "Ensure 'filedo commands --json' outputs valid UTF-8 JSON."
        Write-Warning "[filedo-cli] $friction | fix: $hint"
        Write-FileDoFrictionRecord -Operation 'commands' -Arguments @('commands', '--json') -ExitCode -1 -Friction $friction -FixHint $hint -RawTail $_.Exception.Message
        $probeSw.Stop()
        $script:FileDoCliCache = $null
        $script:FileDoCliFallbackReason = 'probe-error'
        Write-FileDoStatRecord -Step 'probe' -Way 'fallback' -Ms $probeSw.Elapsed.TotalMilliseconds -ExitCode -1 -Reason 'probe-error' -Operation 'commands'
        return $null
    }

    $probeSw.Stop()
    $script:FileDoCliFallbackReason = ''
    $script:FileDoCliCache = @{
        Exe       = $exe
        Ops       = $ops
        NoHistOps = $noHistOps
        Options   = $options
    }
    if ($cachePath) {
        Write-FileDoProbeCache -CachePath $cachePath -Length $exeLength -LastWriteTicks $exeTicks -Cache $script:FileDoCliCache
    }
    Write-FileDoStatRecord -Step 'probe' -Way 'filedo' -Ms $probeSw.Elapsed.TotalMilliseconds -ExitCode 0 -Operation 'commands'
    return $script:FileDoCliCache
}

function Test-FileDoCliOption {
    # Whether the manifest declares an option of an operation. A build may accept an option it does not
    # declare; this answers for the declared ones only.
    param(
        [Parameter(Mandatory)][string]$Operation,
        [Parameter(Mandatory)][string]$Option
    )
    $cli = Resolve-FileDoCli
    if ($null -eq $cli) { return $false }
    if ($cli.ContainsKey('RawOptionLines')) {
        # A cached probe: the option lines are parsed at the first question only.
        $lines = $cli['RawOptionLines']
        $parsedOptions = @{}
        for ($i = 6; $i -lt $lines.Length; $i++) {
            $parts = $lines[$i].Split([char]9)
            if (-not $parts[0]) { continue }
            $list = [string[]]::new($parts.Length - 1)
            [Array]::Copy($parts, 1, $list, 0, $list.Length)
            $parsedOptions[$parts[0]] = $list
        }
        $cli['Options'] = $parsedOptions
        $cli.Remove('RawOptionLines')
    }
    if (-not $cli.Options.ContainsKey($Operation)) { return $false }
    return $cli.Options[$Operation] -contains $Option
}

function Test-FileDoCliOperation {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Name
    )
    $cli = Resolve-FileDoCli
    if ($null -eq $cli) { return $false }
    return $cli.Ops.Contains($Name)
}

function Invoke-FileDoJson {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Operation,
        [Parameter(Mandatory)][string[]]$Arguments,
        [int[]]$AllowExitCodes = @(0),
        [string]$Step = '',
        [switch]$NoStat
    )
    $sw = if (-not $NoStat) { [Diagnostics.Stopwatch]::StartNew() } else { $null }
    $statStep = if (-not [string]::IsNullOrWhiteSpace($Step)) { $Step } else { $Operation }
    $cli = Resolve-FileDoCli
    if ($null -eq $cli -or -not $cli.Ops.Contains($Operation)) {
        # No row here: the native work has not run yet, so only the caller can time it (FILEDO-1201).
        return [pscustomobject]@{
            Available = $false
            Ok        = $false
            ExitCode  = -1
            Json      = $null
            Raw       = ''
            Friction  = $null
            FixHint   = $null
        }
    }

    $argv = New-Object System.Collections.Generic.List[string]
    foreach ($a in $Arguments) {
        if ($null -ne $a -and $a -ne '') { [void]$argv.Add([string]$a) }
    }
    if ($cli.NoHistOps.Contains($Operation) -and ($argv -notcontains 'nohist') -and ($argv -notcontains 'no_history')) {
        [void]$argv.Add('nohist')
    }
    if ($argv -notcontains '--json') {
        [void]$argv.Add('--json')
    }

    $rawLines = @(Invoke-FileDoExe -Exe $cli.Exe -Arguments $argv.ToArray())
    $exitCode = $LASTEXITCODE
    $rawText = if ($rawLines.Count -eq 0) { '' } else { [string]::Join("`n", [object[]]$rawLines) }
    $lastLine = $null
    for ($i = $rawLines.Count - 1; $i -ge 0; $i--) {
        $trimmed = ([string]$rawLines[$i]).Trim()
        if ($trimmed) { $lastLine = $trimmed; break }
    }

    $parsed = $null
    $parseErr = $null
    if ($lastLine -and $lastLine.StartsWith('{')) {
        try {
            $parsed = $lastLine | ConvertFrom-Json
        } catch {
            $parseErr = $_.Exception.Message
        }
    } elseif ($lastLine) {
        $parseErr = "non-JSON output: $lastLine"
    } else {
        $parseErr = 'empty output'
    }

    $friction = $null
    if ($parseErr) {
        $friction = "JSON parse friction on '$Operation' (exit $exitCode): $parseErr"
    } elseif ($parsed.PSObject.Properties['exitCode'] -and [int]$parsed.exitCode -ne $exitCode) {
        $friction = "ExitCode mismatch on '$Operation': process=$exitCode json=$($parsed.exitCode)"
    } elseif ($AllowExitCodes -notcontains $exitCode) {
        $msg = if ($parsed.PSObject.Properties['message'] -and $parsed.message) { [string]$parsed.message } else { $lastLine }
        $friction = "Command '$Operation' exited $($exitCode): $msg"
    }

    $fixHint = $null
    if ($friction) {
        $fixHint = Get-FileDoFrictionFixHint -Operation $Operation -ExitCode $exitCode -FrictionText $friction -RawText $rawText
        Write-Warning "[filedo-cli] $friction | fix: $fixHint"
        Write-FileDoFrictionRecord -Operation $Operation -Arguments $argv.ToArray() -ExitCode $exitCode -Friction $friction -FixHint $fixHint -RawTail $rawText
    }

    if ($null -ne $sw) {
        $sw.Stop()
        Write-FileDoStatRecord -Step $statStep -Way 'filedo' -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Operation $Operation
    }

    $ok = ($AllowExitCodes -contains $exitCode) -and ($null -ne $parsed)
    return [pscustomobject]@{
        Available = $true
        Ok        = $ok
        ExitCode  = $exitCode
        Json      = $parsed
        Raw       = $rawText
        Friction  = $friction
        FixHint   = $fixHint
    }
}

function ConvertTo-FileDoFullPath([string]$Path) {
    if ([IO.Path]::IsPathRooted($Path)) {
        return [IO.Path]::GetFullPath($Path)
    }
    return [IO.Path]::GetFullPath((Join-Path (Get-Location).Path $Path))
}

function New-FileDoDirectory {
    # A folder with its missing parents; already there is success. `filedo mkdir` refuses protected targets,
    # so a refusal goes to .NET, which answers for itself.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    $full = ConvertTo-FileDoFullPath $Path
    if (Test-Path -LiteralPath $full -PathType Container) { return }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOperation 'mkdir') {
            $res = Invoke-FileDoJson -Operation 'mkdir' -Arguments @('mkdir', $full, '--permanent') -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok -and (Test-Path -LiteralPath $full -PathType Container)) {
                $way = 'filedo'
                return
            }
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $exitCode = 0
        [void][IO.Directory]::CreateDirectory($full)
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'mkdir' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'mkdir'
    }
}

function Get-FileDoSha256 {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$Upper
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $res = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', $full) -NoStat
        if ($res.Available) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            if (-not $res.Ok -or -not $res.Json.data -or -not $res.Json.data.hash) {
                throw "filedo hash failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)"
            }
            $hex = [string]$res.Json.data.hash
            if ($Upper) { return $hex.ToUpperInvariant() }
            return $hex.ToLowerInvariant()
        }
        $reason = Get-FileDoFallbackReason 'op-missing'
        $hex = (Get-FileHash -LiteralPath $full -Algorithm SHA256).Hash
        if ($Upper) { return $hex.ToUpperInvariant() }
        return $hex.ToLowerInvariant()
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'hash' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'hash'
    }
}

function Get-FileDoVersionInfo {
    <#
    .SYNOPSIS
        The version resource of a file: FileVersion and ProductVersion (the strings), FileVersionRaw and
        ProductVersionRaw (the numbers), $null where the file has none. `filedo <file> info` while its answer
        carries data.binary (FILEDO-1441), else the native VersionInfo.
    #>
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        if (-not (Test-FileDoCliOperation 'info')) {
            $reason = Get-FileDoFallbackReason 'op-missing'
        } elseif ([IO.File]::Exists($full)) {
            $res = Invoke-FileDoJson -Operation 'info' -Arguments @($full, 'info') -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok -and $res.Json.PSObject.Properties['data'] -and $res.Json.data.PSObject.Properties['binary'] -and $res.Json.data.binary -and $res.Json.data.binary.PSObject.Properties['fileVersionText']) {
                $way = 'filedo'
                $binary = $res.Json.data.binary
                $read = { param($name) if ($binary.PSObject.Properties[$name] -and $binary.$name) { [string]$binary.$name } }
                $fileRaw = & $read 'fileVersion'
                $productRaw = & $read 'productVersion'
                return [pscustomobject]@{
                    FileVersion       = & $read 'fileVersionText'
                    ProductVersion    = & $read 'productVersionText'
                    FileVersionRaw    = if ($fileRaw) { [version]$fileRaw } else { $null }
                    ProductVersionRaw = if ($productRaw) { [version]$productRaw } else { $null }
                }
            }
            # An older build, or a file that is not a program: the native read answers for both.
            $reason = if ($res.Ok) { 'field-missing' } else { 'filedo-failed' }
        }
        $exitCode = 0
        $info = (Get-Item -LiteralPath $full -ErrorAction Stop).VersionInfo
        return [pscustomobject]@{
            FileVersion       = $info.FileVersion
            ProductVersion    = $info.ProductVersion
            FileVersionRaw    = $info.FileVersionRaw
            ProductVersionRaw = $info.ProductVersionRaw
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'file-version' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'info'
    }
}

function Get-FileDoFileSize {
    # The byte length of one file: `filedo <file> info` (numbers.sizeBytes), else the native Get-Item. A missing
    # path or a folder goes to the native read, which answers for itself (FILEDO-1466).
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        if (-not (Test-FileDoCliOperation 'info')) {
            $reason = Get-FileDoFallbackReason 'op-missing'
        } elseif ([IO.File]::Exists($full)) {
            $res = Invoke-FileDoJson -Operation 'info' -Arguments @($full, 'info') -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok -and $res.Json.PSObject.Properties['numbers'] -and $res.Json.numbers.PSObject.Properties['sizeBytes']) {
                $way = 'filedo'
                return [long]$res.Json.numbers.sizeBytes
            }
            # An answer without the size field: the native read answers.
            $reason = if ($res.Ok) { 'field-missing' } else { 'filedo-failed' }
        }
        $exitCode = 0
        return [long](Get-Item -LiteralPath $full -Force -ErrorAction Stop).Length
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'file-size' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'info'
    }
}

function Set-FileDoHidden {
    # Adds the Hidden attribute to existing files or folders: `filedo attrib +h`, else .NET (FILEDO-1466).
    [CmdletBinding()]
    param([Parameter(Mandatory)][string[]]$Path)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = @($Path | ForEach-Object { ConvertTo-FileDoFullPath $_ })
        if (Test-FileDoCliOperation 'attrib') {
            $res = Invoke-FileDoJson -Operation 'attrib' -Arguments (@('attrib') + $full + @('+h', '--no-undo')) -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok) {
                $way = 'filedo'
                return
            }
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $exitCode = 0
        foreach ($p in $full) {
            [IO.File]::SetAttributes($p, ([IO.File]::GetAttributes($p) -bor [IO.FileAttributes]::Hidden))
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'attrib' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'attrib'
    }
}

function Get-FileDoFileVersion {
    # The FileVersion string of a file, as (Get-Item).VersionInfo.FileVersion gives it.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    return (Get-FileDoVersionInfo -Path $Path).FileVersion
}

function Get-FileDoDirSha256Map {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$Upper
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $map = @{}
        $res = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', $full) -NoStat
        if ($res.Available) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            if (-not $res.Ok -or -not $res.Json.data) {
                throw "filedo hash failed for folder '$Path' (exit $($res.ExitCode)): $($res.Friction)"
            }
            foreach ($entry in @($res.Json.data.files)) {
                if (-not $entry -or -not $entry.path -or -not $entry.hash) { continue }
                $rel = ([string]$entry.path) -replace '\\', '/'
                $hex = [string]$entry.hash
                $hex = if ($Upper) { $hex.ToUpperInvariant() } else { $hex.ToLowerInvariant() }
                $map[$rel] = $hex
                $abs = [IO.Path]::GetFullPath((Join-Path $full ($rel -replace '/', '\')))
                $map[$abs] = $hex
            }
            return $map
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        if (Test-Path -LiteralPath $full -PathType Container) {
            $basePrefix = $full.TrimEnd('\', '/') + '\'
            foreach ($f in (Get-ChildItem -LiteralPath $full -Recurse -File)) {
                $rel = if ($f.FullName.StartsWith($basePrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
                    $f.FullName.Substring($basePrefix.Length) -replace '\\', '/'
                } else {
                    $f.Name
                }
                $hex = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash
                $hex = if ($Upper) { $hex.ToUpperInvariant() } else { $hex.ToLowerInvariant() }
                $map[$rel] = $hex
                $map[$f.FullName] = $hex
            }
        }
        return $map
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'hash-dir' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'hash'
    }
}

function Copy-FileDoItem {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Destination,
        [switch]$Replace,
        [switch]$Permanent
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $srcFull = ConvertTo-FileDoFullPath $Source
        $dstFull = ConvertTo-FileDoFullPath $Destination

        if (Test-FileDoCliOperation 'copy') {
            $way = 'filedo'
            $srcIsDir = Test-Path -LiteralPath $srcFull -PathType Container
            # `replace` costs 50-100 times a plain copy (FILEDO-1125) and changes nothing while the target is
            # free, so it is passed only when something is there.
            $occupied = if ($srcIsDir) {
                [IO.Directory]::Exists($dstFull) -and @([IO.Directory]::EnumerateFileSystemEntries($dstFull) | Select-Object -First 1).Count
            } else {
                [IO.File]::Exists($(if ([IO.Directory]::Exists($dstFull)) { Join-Path $dstFull (Split-Path $srcFull -Leaf) } else { $dstFull }))
            }
            if ($srcIsDir) {
                if (-not (Test-Path -LiteralPath $dstFull -PathType Container)) {
                    New-FileDoDirectory -Path $dstFull
                }
            } else {
                $dstParent = if (Test-Path -LiteralPath $dstFull -PathType Container) { $dstFull } else { Split-Path -Parent $dstFull }
                if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
                    New-FileDoDirectory -Path $dstParent
                }
            }

            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('copy')
            [void]$argsList.Add($srcFull)
            [void]$argsList.Add($dstFull)
            if ($Replace -and $occupied) { [void]$argsList.Add('replace') }
            if ($Permanent) { [void]$argsList.Add('--permanent') }
            $allow = if ($Replace) { @(0) } else { @(0, 2) }
            $res = Invoke-FileDoJson -Operation 'copy' -Arguments $argsList.ToArray() -AllowExitCodes $allow -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok) {
                throw "filedo copy failed '$Source' -> '$Destination' (exit $($res.ExitCode)): $($res.Friction)"
            }
            return
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        if (Test-Path -LiteralPath $srcFull -PathType Container) {
            if (-not (Test-Path -LiteralPath $dstFull -PathType Container)) {
                New-FileDoDirectory -Path $dstFull
            }
            foreach ($child in @(Get-ChildItem -LiteralPath $srcFull -Force)) {
                Copy-Item -LiteralPath $child.FullName -Destination $dstFull -Recurse -Force:$Replace
            }
        } else {
            $dstParent = if (Test-Path -LiteralPath $dstFull -PathType Container) { $dstFull } else { Split-Path -Parent $dstFull }
            if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
                New-FileDoDirectory -Path $dstParent
            }
            Copy-Item -LiteralPath $srcFull -Destination $dstFull -Force:$Replace
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'copy' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'copy'
    }
}

function Move-FileDoItem {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Destination,
        [switch]$Replace,
        [switch]$Permanent
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $srcFull = ConvertTo-FileDoFullPath $Source
        $dstFull = ConvertTo-FileDoFullPath $Destination

        $dstParent = Split-Path -Parent $dstFull
        if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
            New-FileDoDirectory -Path $dstParent
        }

        if (Test-FileDoCliOperation 'move') {
            $way = 'filedo'
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('move')
            [void]$argsList.Add($srcFull)
            [void]$argsList.Add($dstFull)
            [void]$argsList.Add('--yes')
            if ($Replace) { [void]$argsList.Add('--replace') }
            if ($Permanent) { [void]$argsList.Add('--permanent') }
            $res = Invoke-FileDoJson -Operation 'move' -Arguments $argsList.ToArray() -AllowExitCodes @(0) -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok) {
                throw "filedo move failed '$Source' -> '$Destination' (exit $($res.ExitCode)): $($res.Friction)"
            }
            return
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        Move-Item -LiteralPath $srcFull -Destination $dstFull -Force:$Replace
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'move' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'move'
    }
}

function Remove-FileDoItem {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$Permanent,
        [switch]$IgnoreErrors
    )
    $full = ConvertTo-FileDoFullPath $Path
    if (-not (Test-Path -LiteralPath $full)) {
        return
    }

    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOperation 'delete') {
            $way = 'filedo'
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('delete')
            [void]$argsList.Add($full)
            [void]$argsList.Add('--yes')
            if ($Permanent) { [void]$argsList.Add('--permanent') }
            $res = Invoke-FileDoJson -Operation 'delete' -Arguments $argsList.ToArray() -AllowExitCodes @(0, 11) -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok -and -not (Test-Path -LiteralPath $full)) {
                return
            }
            if ($res.ExitCode -eq 11 -and -not (Test-Path -LiteralPath $full)) {
                return
            }
            if ($IgnoreErrors) {
                $way = 'fallback'
                $reason = 'filedo-failed'
                Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction SilentlyContinue
                return
            }
            throw "filedo delete failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)"
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        if ($IgnoreErrors) {
            Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction SilentlyContinue
        } else {
            Remove-Item -LiteralPath $full -Recurse -Force
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'delete' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'delete'
    }
}

function Test-FileDoProcessRunning {
    # Moved back onto `filedo query processes` (CANONR-0751 withdraws CANONR-0738's speed gate), with
    # Get-Process as the fallback. FileDO matches image names including `.exe`.
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Name
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $short = $Name -replace '\.exe$', ''
        $exeName = if ($Name -match '\.exe$') { $Name } else { "$Name.exe" }
        if (Test-FileDoCliOperation 'query processes') {
            $res = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--name', $exeName) -AllowExitCodes @(0) -NoStat
            if ($res.Available -and $res.Ok -and $null -ne $res.Json -and $res.Json.PSObject.Properties['data'] -and $null -ne $res.Json.data -and $res.Json.data.PSObject.Properties['processes']) {
                $way = 'filedo'
                $exitCode = $res.ExitCode
                return (@($res.Json.data.processes).Count -gt 0)
            }
            $exitCode = $res.ExitCode
            $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $nativeOk = [bool](Get-Process -Name $short -ErrorAction SilentlyContinue | Select-Object -First 1)
        $exitCode = 0
        return $nativeOk
    } catch {
        $exitCode = 1
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'process-running' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'query processes'
    }
}

function Get-FileDoSessionId {
    # The Windows session of this process: `filedo query processes --pid --details`, else Get-Process.
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $reason = ''
    try {
        if (Test-FileDoCliOperation 'query processes') {
            $res = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--pid', "$PID", '--details') -NoStat
            $found = @(if ($res.Ok -and $res.Json.PSObject.Properties['data']) { $res.Json.data.processes })
            if ($found.Count -eq 1 -and $found[0].PSObject.Properties['sessionId']) {
                $way = 'filedo'
                return [int]$found[0].sessionId
            }
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        return (Get-Process -Id $PID).SessionId
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'session-id' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -Reason $reason -Operation 'query processes'
    }
}

function Edit-FileDoRegex {
    <#
    .SYNOPSIS
        Regex replacements in one UTF-8 file without BOM: `filedo replace-text --regex --pairs`, every match of
        every pair. Where FileDO is absent or refuses (a pattern that matches nothing), the native
        read-replace-write does it, which leaves an unmatched pattern as it is.
    #>
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][object[]]$Pairs
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    $plan = $null
    try {
        $full = ConvertTo-FileDoFullPath $Path
        if (Test-FileDoCliOperation 'replace-text') {
            $plan = [IO.Path]::GetTempFileName()
            $list = @($Pairs | ForEach-Object { [ordered]@{ old = [string]$_[0]; new = [string]$_[1]; expect = 'all' } })
            [IO.File]::WriteAllText($plan, (ConvertTo-Json -InputObject $list -Depth 3), [Text.UTF8Encoding]::new($false))
            $res = Invoke-FileDoJson -Operation 'replace-text' -Arguments @('replace-text', $full, '--pairs', $plan, '--regex', '--allow-shrink', '--no-undo') -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok) { $way = 'filedo'; return }
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $exitCode = 0
        $text = Get-Content -LiteralPath $full -Raw
        foreach ($pair in $Pairs) { $text = $text -replace $pair[0], $pair[1] }
        Set-Content -LiteralPath $full -Value $text -NoNewline -Encoding UTF8
    } finally {
        if ($plan) { [IO.File]::Delete($plan) }
        $sw.Stop()
        Write-FileDoStatRecord -Step 'replace-text' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'replace-text'
    }
}

function Test-FileDoService {
    # Whether the internal FileDO service runs. FILEDO_CLI_NO_SERVICE=1 answers no, which sends every step that
    # asks here to its native way.
    if ($env:FILEDO_CLI_NO_SERVICE -eq '1') { return $false }
    try {
        if (-not ('System.ServiceProcess.ServiceController' -as [type])) { Add-Type -AssemblyName System.ServiceProcess }
        return ([System.ServiceProcess.ServiceController]::new('filedoserv').Status -eq 'Running')
    } catch {
        return $false
    }
}

function Select-FileDoVisible {
    # FileDO lists hidden entries; Get-ChildItem without -Force neither lists them nor enters a hidden folder.
    param([string]$Root, [object[]]$Entry)
    $rootLength = $Root.TrimEnd('\', '/').Length
    $hidden = @{}
    foreach ($e in $Entry) {
        if (-not $e) { continue }
        $path = [IO.Path]::GetFullPath([IO.Path]::Combine($Root, [string]$e.path))
        $at = $path
        $skip = $false
        while (-not $skip -and $at -and $at.TrimEnd('\', '/').Length -gt $rootLength) {
            if (-not $hidden.ContainsKey($at)) {
                # An entry gone since it was listed is skipped as well.
                try { $hidden[$at] = ([IO.File]::GetAttributes($at) -band [IO.FileAttributes]::Hidden) -ne 0 } catch { $hidden[$at] = $true }
            }
            $skip = $hidden[$at]
            $at = [IO.Path]::GetDirectoryName($at)
        }
        if (-not $skip) { $path }
    }
}

function Get-FileDoListing {
    <#
    .SYNOPSIS
        Full paths of the files (or -Type dir: folders) in a folder: the answer of Get-ChildItem (-Force: hidden too),
        optionally -Recurse, filtered by -Name, newest first with -Newest (name order otherwise).
    .DESCRIPTION
        Uses `filedo list` while the FileDO service runs; without it the walk of an older build misses names ending
        in a dot or space (FILEDO-1094), so the native walk is used. Times are read from the files themselves
        (FILEDO-1106). Build 2612242211 answers both correctly, but no field of its answer says so, and an older
        installed build can still be the one found. An answer that skipped links is not Get-ChildItem's answer.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [string]$Name = '',
        [ValidateSet('file', 'dir')][string]$Type = 'file',
        [switch]$Recurse,
        [switch]$Newest,
        [switch]$Force
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $found = $null
        if (-not (Test-FileDoService)) {
            $reason = 'no-service'
        } elseif (-not (Test-FileDoCliOperation 'list')) {
            $reason = Get-FileDoFallbackReason 'op-missing'
        } else {
            $argsList = @('list', $full, '--type', $Type)
            if ($Name) { $argsList += @('--name', $Name) }
            if (-not $Recurse) { $argsList += @('--depth', '1') }
            $res = Invoke-FileDoJson -Operation 'list' -Arguments $argsList -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok -and -not $res.Json.data.truncated -and -not $res.Json.data.incomplete -and [int]$res.Json.numbers.unreadableEntries -eq 0 -and -not ($res.Json.numbers.PSObject.Properties['skippedLinks'] -and [int]$res.Json.numbers.skippedLinks)) {
                $way = 'filedo'
                $property = if ($Type -eq 'dir') { 'entries' } else { 'files' }
                $entries = @($res.Json.data.$property)
                $found = if ($Force) { @($entries | Where-Object { $_ } | ForEach-Object { [IO.Path]::GetFullPath([IO.Path]::Combine($full, [string]$_.path)) }) }
                else { @(Select-FileDoVisible -Root $full -Entry $entries) }
            } else {
                $reason = if ($res.Ok) { 'partial-result' } else { 'filedo-failed' }
            }
        }
        if ($way -eq 'fallback') {
            $exitCode = 0
            $query = @{ LiteralPath = $full; Recurse = [bool]$Recurse; Force = [bool]$Force }
            if ($Name) { $query['Filter'] = $Name }
            if ($Type -eq 'dir') { $query['Directory'] = $true } else { $query['File'] = $true }
            $found = @(Get-ChildItem @query | ForEach-Object FullName)
        }
        if ($Newest) {
            return @($found | Sort-Object -Property @{ Expression = { [IO.File]::GetLastWriteTimeUtc($_) }; Descending = $true }, @{ Expression = { $_ } })
        }
        return @($found | Sort-Object)
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'list' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'list'
    }
}

function Get-FileDoListingSet {
    <#
    .SYNOPSIS
        Several listings at once: for each query @{ Path; Name; Type; Recurse } the answer of Get-FileDoListing, in the
        order asked. Assign the result; element N answers query N.
    .DESCRIPTION
        One `filedo chain --with-data` answers up to 20 queries for one process start (FILEDO-1196). A query it does not
        answer in full goes to Get-FileDoListing by itself, as does everything where FileDO cannot do this.
    #>
    [CmdletBinding()]
    param([Parameter(Mandatory)][hashtable[]]$Query)
    $answers = [object[]]::new($Query.Count)
    if ($Query.Count -gt 1 -and (Test-FileDoService) -and (Test-FileDoCliOption 'chain' '--with-data')) {
        # A brace would be read as a reference to an earlier step.
        $asked = @(for ($i = 0; $i -lt $Query.Count; $i++) { if ("$($Query[$i]['Path'])$($Query[$i]['Name'])" -notmatch '[{}]') { $i } })
        for ($from = 0; $from -lt $asked.Count; $from += 20) {
            $part = @($asked[$from..([Math]::Min($from + 20, $asked.Count) - 1)])
            $sw = [Diagnostics.Stopwatch]::StartNew()
            $steps = @(foreach ($i in $part) {
                $q = $Query[$i]
                $line = @('list', (ConvertTo-FileDoFullPath $q['Path']), '--type', $(if ($q['Type']) { $q['Type'] } else { 'file' }))
                if ($q['Name']) { $line += @('--name', $q['Name']) }
                if (-not $q['Recurse']) { $line += @('--depth', '1') }
                @{ args = @($line + 'nohist') }
            })
            $file = [IO.Path]::GetTempFileName()
            try {
                [IO.File]::WriteAllText($file, (ConvertTo-Json -InputObject $steps -Depth 4), [Text.UTF8Encoding]::new($false))
                $res = Invoke-FileDoJson -Operation 'chain' -Arguments @('chain', '--file', $file, '--continue-on-error', '--with-data') -NoStat
            } finally {
                [IO.File]::Delete($file)
            }
            if (-not $res.Ok) { break }
            foreach ($step in @($res.Json.data.steps)) {
                if (-not $step.PSObject.Properties['data']) { continue }
                $data = $step.data
                if ($data.PSObject.Properties['dataCut'] -or $data.truncated -or $data.incomplete) { continue }
                if ($step.PSObject.Properties['numbers'] -and $step.numbers.PSObject.Properties['skippedLinks'] -and [int]$step.numbers.skippedLinks) { continue }
                $entries = @(if ($data.type -eq 'dir') { $data.entries } else { $data.files })
                $answers[$part[$step.step - 1]] = @(Select-FileDoVisible -Root $data.root -Entry $entries | Sort-Object)
            }
            Write-FileDoStatRecord -Step 'list-set' -Way 'filedo' -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $res.ExitCode -Operation 'chain'
        }
    }
    for ($i = 0; $i -lt $Query.Count; $i++) {
        if ($null -eq $answers[$i]) { $q = $Query[$i]; $answers[$i] = @(Get-FileDoListing @q) }
    }
    return , $answers
}

function Compare-FileDoFolder {
    <#
    .SYNOPSIS
        File-by-content comparison of two folder trees, hidden files included: Same (bool), Different,
        OnlyInLeft, OnlyInRight (relative paths with '/', sorted).
    .DESCRIPTION
        `--strict` belongs to the call: `compare --by-hash` alone answers "same" for different files of one size
        and second (FILEDO-1145).
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Left,
        [Parameter(Mandatory)][string]$Right
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $a = ConvertTo-FileDoFullPath $Left
        $b = ConvertTo-FileDoFullPath $Right
        foreach ($d in $a, $b) {
            if (-not (Test-Path -LiteralPath $d -PathType Container)) { throw "not a folder: $d" }
        }
        $different = @()
        $onlyLeft = @()
        $onlyRight = @()
        if (Test-FileDoCliOperation 'compare') {
            $res = Invoke-FileDoJson -Operation 'compare' -Arguments @('compare', $a, $b, '--strict', '--by-hash') -AllowExitCodes @(0, 1) -NoStat
            $exitCode = $res.ExitCode
            if ($res.Ok) {
                $numbers = $res.Json.numbers
                $expected = [int]$numbers.differentFiles + [int]$numbers.onlyInSource + [int]$numbers.onlyInTarget
                $items = @(if ($res.Json.PSObject.Properties['items']) { $res.Json.items })
                if ($items.Count -eq $expected) {
                    $way = 'filedo'
                    foreach ($i in $items) {
                        $rel = ([string]$i.path) -replace '\\', '/'
                        switch ([string]$i.reason) {
                            'only in source' { $onlyLeft += $rel }
                            'only in target' { $onlyRight += $rel }
                            default { $different += $rel }
                        }
                    }
                } else {
                    $reason = 'partial-result'
                }
            } else {
                $reason = 'filedo-failed'
            }
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        if ($way -eq 'fallback') {
            $exitCode = 0
            $maps = foreach ($root in $a, $b) {
                $map = @{}
                $prefix = $root.TrimEnd('\', '/').Length + 1
                foreach ($f in Get-ChildItem -LiteralPath $root -Recurse -File -Force) {
                    $map[$f.FullName.Substring($prefix) -replace '\\', '/'] = (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash
                }
                $map
            }
            foreach ($k in $maps[0].Keys) {
                if (-not $maps[1].ContainsKey($k)) { $onlyLeft += $k }
                elseif ($maps[1][$k] -ne $maps[0][$k]) { $different += $k }
            }
            foreach ($k in $maps[1].Keys) { if (-not $maps[0].ContainsKey($k)) { $onlyRight += $k } }
        }
        return [pscustomobject]@{
            Same        = (($different.Count + $onlyLeft.Count + $onlyRight.Count) -eq 0)
            Different   = @($different | Sort-Object)
            OnlyInLeft  = @($onlyLeft | Sort-Object)
            OnlyInRight = @($onlyRight | Sort-Object)
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'compare' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'compare'
    }
}

function Find-FileDoFile {
    <#
    .SYNOPSIS
        Full paths of the files under -Root whose name matches -Name (`*.ext` or a literal name): the answer of
        `Get-ChildItem -LiteralPath <root> -Recurse -File -Filter <name>`, taken from the FileDO service index
        (`filedo list`) while the service runs, and natively otherwise.
    .DESCRIPTION
        Without the service, `filedo list --full-walk` of an older build misses folders ending with a dot or space
        (FILEDO-1094; build 2612242211 does not) and walks roughly 3x slower on large trees (FILEDO-1108), so the native walk is used and recorded with
        reason `no-service`.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Root,
        [Parameter(Mandatory)][string]$Name
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Root
        try {
            if (-not (Test-FileDoService)) {
                $reason = 'no-service'
            } elseif (-not (Test-FileDoCliOperation 'list')) {
                $reason = Get-FileDoFallbackReason 'op-missing'
            } else {
                $res = Invoke-FileDoJson -Operation 'list' -Arguments @('list', $full, '--name', $Name, '--type', 'file') -NoStat
                # A partial answer (cut, incomplete or with unreadable entries) is not used.
                if ($res.Ok -and -not $res.Json.data.truncated -and -not $res.Json.data.incomplete -and [int]$res.Json.numbers.unreadableEntries -eq 0 -and -not ($res.Json.numbers.PSObject.Properties['skippedLinks'] -and [int]$res.Json.numbers.skippedLinks)) {
                    $way = 'filedo'
                    $exitCode = $res.ExitCode
                    $found = Select-FileDoVisible -Root $full -Entry @($res.Json.data.files)
                    return $found
                }
                $reason = if ($res.Ok) { 'partial-result' } else { 'filedo-failed' }
            }
        } catch {
            $reason = 'error'
            Write-Warning "[filedo-cli] list of '$Root' fell back to the native walk: $($_.Exception.Message)"
        }
        $way = 'fallback'
        $exitCode = 0
        Get-ChildItem -LiteralPath $full -Recurse -File -Filter $Name -ErrorAction SilentlyContinue | ForEach-Object FullName
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'find-file' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'list'
    }
}

function New-FileDoZip {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Destination,
        [switch]$IncludeRoot
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $srcFull = ConvertTo-FileDoFullPath $Source
        $dstFull = ConvertTo-FileDoFullPath $Destination
        $dstParent = Split-Path -Parent $dstFull
        if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
            New-FileDoDirectory -Path $dstParent
        }
        if (Test-Path -LiteralPath $dstFull) {
            Remove-FileDoItem -Path $dstFull -Permanent
        }

        # `filedo backup <dir> to <zip>` packs the folder's contents at the archive root; `--include-root` keeps
        # `<dir>/` as the top entry, and a build without it leaves -IncludeRoot to ZipFile.
        if (Test-FileDoCliOperation 'backup') {
            if (-not $IncludeRoot -or (Test-FileDoCliOption -Operation 'backup' -Option '--include-root')) {
                $way = 'filedo'
                $argsList = @('backup', $srcFull, 'to', $dstFull, 'y')
                if ($IncludeRoot) { $argsList += '--include-root' }
                $res = Invoke-FileDoJson -Operation 'backup' -Arguments $argsList -NoStat
                $exitCode = $res.ExitCode
                if ($res.Ok -and (Test-Path -LiteralPath $dstFull -PathType Leaf)) {
                    return
                }
                throw "filedo backup failed '$Source' -> '$Destination' (exit $($res.ExitCode)): $($res.Friction)"
            }
            $reason = 'option-missing'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }

        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [System.IO.Compression.ZipFile]::CreateFromDirectory(
            $srcFull,
            $dstFull,
            [System.IO.Compression.CompressionLevel]::Optimal,
            [bool]$IncludeRoot
        )
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'zip' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'backup'
    }
}

function Get-FileDoZipEntry {
    <#
    .SYNOPSIS
        Every entry of a zip-format file (.zip, .msix, .aab, .apk): Name as stored (a folder keeps its
        trailing slash) and uncompressed Length. Throws when the file cannot be read as an archive.
    #>
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        if (Test-FileDoCliOperation 'archive list') {
            $way = 'filedo'
            $res = Invoke-FileDoJson -Operation 'archive list' -Arguments @('archive', 'list', $full) -AllowExitCodes @(0, 11) -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok -or $res.ExitCode -ne 0) {
                $why = if ($res.Json -and $res.Json.PSObject.Properties['message']) { [string]$res.Json.message } else { [string]$res.Friction }
                throw "filedo archive list failed for '$Path' (exit $($res.ExitCode)): $why"
            }
            foreach ($e in @($res.Json.data.entries)) {
                if ($e) { [pscustomobject]@{ Name = [string]$e.path; Length = [long]$e.uncompressedSize } }
            }
            return
        }
        $reason = Get-FileDoFallbackReason 'op-missing'
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $zip = [IO.Compression.ZipFile]::OpenRead($full)
        try {
            foreach ($e in $zip.Entries) { [pscustomobject]@{ Name = $e.FullName; Length = [long]$e.Length } }
        } finally {
            $zip.Dispose()
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'archive-list' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'archive list'
    }
}

function Get-FileDoZipEntryText {
    <#
    .SYNOPSIS
        The text of one entry of a zip-format file (UTF-8, BOM honoured), or $null when there is no such
        entry. The name is matched exactly unless -IgnoreCase. A caller that already holds the
        Get-FileDoZipEntry answer passes it as -Listed and saves a second listing.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][string]$Entry,
        [switch]$IgnoreCase,
        [object[]]$Listed
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $matching = { param($name) if ($IgnoreCase) { $name -ieq $Entry } else { $name -ceq $Entry } }
        if ((Test-FileDoCliOperation 'archive list') -and (Test-FileDoCliOperation 'archive extract')) {
            $way = 'filedo'
            # Listed first: `archive extract` answers a missing entry and a wrong command line with the same exit 10.
            if (-not $PSBoundParameters.ContainsKey('Listed')) { $Listed = @(Get-FileDoZipEntry -Path $full) }
            $stored = @($Listed | Where-Object { & $matching $_.Name } | ForEach-Object { $_.Name }) | Select-Object -First 1
            if (-not $stored) { return $null }
            $tmp = Join-Path ([IO.Path]::GetTempPath()) ('sza-zip-entry-' + [guid]::NewGuid().ToString('N'))
            try {
                $res = Invoke-FileDoJson -Operation 'archive extract' -Arguments @('archive', 'extract', $full, '--entry', $stored, '--out', $tmp) -NoStat
                $exitCode = $res.ExitCode
                if (-not $res.Ok) {
                    throw "filedo archive extract failed for '$Entry' in '$Path' (exit $($res.ExitCode)): $($res.Friction)"
                }
                return [IO.File]::ReadAllText($tmp)
            } finally {
                if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) }
            }
        }
        $reason = Get-FileDoFallbackReason 'op-missing'
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $zip = [IO.Compression.ZipFile]::OpenRead($full)
        try {
            $found = @($zip.Entries | Where-Object { & $matching $_.FullName }) | Select-Object -First 1
            if (-not $found) { return $null }
            $reader = [IO.StreamReader]::new($found.Open(), [Text.Encoding]::UTF8, $true)
            try { return $reader.ReadToEnd() } finally { $reader.Dispose() }
        } finally {
            $zip.Dispose()
        }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'archive-text' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'archive extract'
    }
}

function ConvertTo-FileDoMilliseconds([string]$Timeout) {
    if ($Timeout -match '^(\d+(?:\.\d+)?)(ms|s|m|h)$') {
        $unit = @{ ms = 1; s = 1000; m = 60000; h = 3600000 }[$Matches[2]]
        return [int]([double]::Parse($Matches[1], [Globalization.CultureInfo]::InvariantCulture) * $unit)
    }
    return 10000
}

function Wait-FileDoPid {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][int]$ProcessId,
        [string]$Timeout = '10s'
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        # Exit 11 is 'target-missing': the process was gone before the wait began, so the wait is satisfied.
        $res = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', '--pid', [string]$ProcessId, '--timeout', $Timeout) -AllowExitCodes @(0, 2, 11) -NoStat
        if ($res.Available) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            return ($res.ExitCode -eq 0 -or $res.ExitCode -eq 11)
        }
        $reason = Get-FileDoFallbackReason 'op-missing'
        try {
            $p = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
            if (-not $p) { return $true }
            return $p.WaitForExit((ConvertTo-FileDoMilliseconds $Timeout))
        } catch {
            return $true
        }
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'wait-pid' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'wait'
    }
}

function Wait-FileDoDelay {
    # A plain pause: `filedo wait --for`. The statistics row holds only the time above the asked pause, so that
    # pauses of different lengths can be compared (FILEDO-1114).
    [CmdletBinding()]
    param([Parameter(Mandatory)][ValidatePattern('^\d+(\.\d+)?(ms|s|m|h)$')][string]$For)
    $asked = ConvertTo-FileDoMilliseconds $For
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOption -Operation 'wait' -Option '--for') {
            $res = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', '--for', $For) -NoStat
            if ($res.Ok) {
                $way = 'filedo'
                return
            }
            $exitCode = $res.ExitCode
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'option-missing'
        }
        # The rest of the pause, whatever filedo already used of it.
        $left = $asked - [int]$sw.ElapsedMilliseconds
        if ($left -gt 0) { Start-Sleep -Milliseconds $left }
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'wait-delay' -Way $way -Ms ([Math]::Max(0, $sw.Elapsed.TotalMilliseconds - $asked)) -ExitCode $exitCode -Reason $reason -Operation 'wait'
    }
}

function Wait-FileDoPath {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][ValidateSet('exists', 'absent', 'stable', 'unlocked')][string]$Condition,
        [string]$Timeout = '10s'
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $res = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', $full, "--$Condition", '--timeout', $Timeout) -AllowExitCodes @(0, 2) -NoStat
        if ($res.Available) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            return ($res.ExitCode -eq 0)
        }
        $reason = Get-FileDoFallbackReason 'op-missing'
        $deadline = [datetime]::UtcNow.AddMilliseconds((ConvertTo-FileDoMilliseconds $Timeout))
        $seen = ''
        $since = [datetime]::UtcNow
        while ($true) {
            $exists = Test-Path -LiteralPath $full
            if ($Condition -eq 'exists' -and $exists) { return $true }
            if ($Condition -eq 'absent' -and -not $exists) { return $true }
            if ($exists -and $Condition -eq 'unlocked') {
                try { [IO.File]::Open($full, 'Open', 'Read', 'None').Dispose(); return $true } catch { }
            }
            if ($exists -and $Condition -eq 'stable') {
                $item = Get-Item -LiteralPath $full -Force
                $now = "$($item.LastWriteTimeUtc.Ticks)/$(if ($item.PSIsContainer) { 0 } else { $item.Length })"
                if ($now -ne $seen) { $seen = $now; $since = [datetime]::UtcNow }
                elseif (([datetime]::UtcNow - $since).TotalMilliseconds -ge 1000) { return $true }
            }
            if ([datetime]::UtcNow -ge $deadline) { return $false }
            Start-Sleep -Milliseconds 100
        }
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'wait-path' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'wait'
    }
}

function Get-FileDoTextInfo {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$OnlyMixed,
        [switch]$OnlyIssues
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $argsList = New-Object System.Collections.Generic.List[string]
        [void]$argsList.Add('text-info')
        [void]$argsList.Add($full)
        if ($OnlyMixed) { [void]$argsList.Add('--only-mixed') }
        if ($OnlyIssues) { [void]$argsList.Add('--only-issues') }
        $res = Invoke-FileDoJson -Operation 'text-info' -Arguments $argsList.ToArray() -AllowExitCodes @(0) -NoStat
        if ($res.Available) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            if (-not $res.Ok) {
                throw "filedo text-info failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)"
            }
            return $res.Json.data
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        $items = New-Object System.Collections.Generic.List[object]
        $targets = if (Test-Path -LiteralPath $full -PathType Container) {
            # Hidden files count and .git does not, as in `filedo text-info`.
            @(Get-ChildItem -LiteralPath $full -Recurse -File -Force | Where-Object { $_.FullName -notmatch '[\\/]\.git[\\/]' })
        } elseif (Test-Path -LiteralPath $full -PathType Leaf) {
            @(Get-Item -LiteralPath $full)
        } else {
            @()
        }
        foreach ($f in $targets) {
            $raw = [IO.File]::ReadAllText($f.FullName)
            $hasCrLf = $raw.Contains("`r`n")
            $hasBareLf = ($raw -replace "`r`n", '').Contains("`n")
            $mixed = ($hasCrLf -and $hasBareLf)
            $eol = if ($mixed) { 'mixed' } elseif ($hasCrLf) { 'crlf' } elseif ($hasBareLf) { 'lf' } else { 'none' }
            if ($OnlyMixed -and -not $mixed) { continue }
            [void]$items.Add([pscustomobject]@{
                path     = $f.FullName
                lineEnd  = $eol
                mixedEol = $mixed
            })
        }
        return [pscustomobject]@{ files = $items.ToArray() }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'text-info' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'text-info'
    }
}

function Invoke-FileDoReplaceText {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string[]]$Path,
        [Parameter(Mandatory)][string]$OldFile,
        [Parameter(Mandatory)][string]$NewFile,
        [string]$Expect = '',
        [switch]$DryRun
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $oldFull = ConvertTo-FileDoFullPath $OldFile
        $newFull = ConvertTo-FileDoFullPath $NewFile

        if (Test-FileDoCliOperation 'replace-text') {
            $way = 'filedo'
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('replace-text')
            foreach ($p in $Path) {
                [void]$argsList.Add((ConvertTo-FileDoFullPath $p))
            }
            [void]$argsList.Add('--old-file')
            [void]$argsList.Add($oldFull)
            [void]$argsList.Add('--new-file')
            [void]$argsList.Add($newFull)
            if (-not [string]::IsNullOrWhiteSpace($Expect)) {
                [void]$argsList.Add('--expect')
                [void]$argsList.Add($Expect)
            }
            if ($DryRun) { [void]$argsList.Add('--dry-run') }
            $res = Invoke-FileDoJson -Operation 'replace-text' -Arguments $argsList.ToArray() -AllowExitCodes @(0) -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok) {
                throw "filedo replace-text failed (exit $($res.ExitCode)): $($res.Friction)"
            }
            return $res.Json.data
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        $oldText = [IO.File]::ReadAllText($oldFull)
        $newText = [IO.File]::ReadAllText($newFull)
        $total = 0
        foreach ($p in $Path) {
            $full = ConvertTo-FileDoFullPath $p
            $raw = [IO.File]::ReadAllText($full)
            $idx = 0
            $count = 0
            while (($idx = $raw.IndexOf($oldText, $idx, [System.StringComparison]::Ordinal)) -ge 0) {
                $count++
                $idx += $oldText.Length
            }
            if ($Expect -and $Expect -ne 'all') {
                $want = [int]$Expect
                if ($count -ne $want) {
                    throw "replace-text expected $want match(es) in '$p', found $count"
                }
            } elseif ($count -eq 0) {
                throw "replace-text found 0 matches in '$p'"
            }
            $total += $count
            if (-not $DryRun) {
                $updated = $raw.Replace($oldText, $newText)
                [IO.File]::WriteAllText($full, $updated, [Text.UTF8Encoding]::new($false))
            }
        }
        return [pscustomobject]@{ replacements = $total; dryRun = [bool]$DryRun }
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'replace-text' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'replace-text'
    }
}

function Get-FileDoText {
    # The text of a file. With `--keep-eol` (FILEDO-1171) the line endings and the closing newline are the
    # file's own, as Get-Content -Raw gives them; a BOM is not part of the text either way.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path)
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $full = ConvertTo-FileDoFullPath $Path
        $argv = @('read-text', $full)
        if (Test-FileDoCliOption 'read-text' '--keep-eol') { $argv += '--keep-eol' }
        $res = Invoke-FileDoJson -Operation 'read-text' -Arguments $argv -NoStat
        if ($res.Available -and $res.Ok -and -not $res.Json.data.truncated) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            return [string]$res.Json.data.text
        }
        $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } elseif ($res.Ok) { 'partial-result' } else { 'filedo-failed' }
        return (Get-Content -LiteralPath $full -Raw)
    } catch {
        $exitCode = 1
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'read-text' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'read-text'
    }
}

function Invoke-FileDoStdin {
    # One `write-text` call with its content on standard input, so neither the command line limit nor quoting
    # applies. $LASTEXITCODE of the caller is left as it was.
    param([Parameter(Mandatory)][string[]]$Arguments, [AllowEmptyString()][string]$Text)
    $exe = (Resolve-FileDoCli).Exe
    $OutputEncoding = New-Object System.Text.UTF8Encoding($false)
    $saved = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction Ignore
    try {
        $out = $Text | & $exe @Arguments 2>&1
        return [pscustomobject]@{ Code = $LASTEXITCODE; Output = ($out | Out-String).Trim() }
    } finally {
        $global:LASTEXITCODE = $saved
    }
}

function Set-FileDoBytes {
    # Exactly -Bytes into a file or a <file>:<stream>, replacing it (FILEDO-1158).
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][AllowEmptyCollection()][byte[]]$Bytes)
    $full = ConvertTo-FileDoFullPath $Path
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOption 'write-text' '--base64') {
            $res = Invoke-FileDoStdin -Arguments @('write-text', $full, '--stdin', '--base64', '--replace', '--json', 'nohist') -Text ([Convert]::ToBase64String($Bytes))
            $exitCode = $res.Code
            if ($res.Code -eq 0) { $way = 'filedo'; return }
            $reason = 'filedo-failed'
            Write-Warning "[filedo-cli] write-text --base64 exit $($res.Code) on '$full': $($res.Output)"
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $exitCode = 0
        [IO.File]::WriteAllBytes($full, $Bytes)
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'write-bytes' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'write-text'
    }
}

function Resolve-FileDoMcpThreshold {
    if ($env:FILEDO_CLI_DISABLE -eq '1') { return 0 }
    $mode = $env:FILEDO_CLI_MCP
    if (-not [string]::IsNullOrWhiteSpace($mode)) {
        if ($mode.Trim() -iin @('0', 'off', 'none', 'false')) { return 0 }
    }
    $after = $env:FILEDO_CLI_MCP_AFTER
    if (-not [string]::IsNullOrWhiteSpace($after)) {
        $trimmed = $after.Trim()
        if ($trimmed -iin @('0', 'off', 'none', 'false')) { return 0 }
        $parsed = 0
        if ([int]::TryParse($trimmed, [ref]$parsed)) {
            if ($parsed -le 0) { return 0 }
            return $parsed
        }
    }
    return 3
}

function Close-FileDoMcpClient {
    $client = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpClient')
    $global:FileDoCliMcpClient = $null
    if ($null -eq $client) { return }
    try {
        if ($null -ne $client.Stdin) {
            try { $client.Stdin.Close() } catch { }
            try { $client.Stdin.Dispose() } catch { }
        }
    } catch { }
    try {
        $proc = $client.Process
        if ($null -ne $proc) {
            try {
                if (-not $proc.HasExited) {
                    if (-not $proc.WaitForExit(300)) {
                        try { $proc.Kill() } catch { }
                        try { $null = $proc.WaitForExit(200) } catch { }
                    }
                }
            } catch { }
            try { $proc.Dispose() } catch { }
        }
    } catch { }
}

function Register-FileDoMcpExitHandler {
    $registered = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpExitRegistered')
    if ([bool]$registered) { return }
    $global:FileDoCliMcpExitRegistered = $true
    try {
        $null = Register-EngineEvent -SourceIdentifier ([Management.Automation.PsEngineEvent]::Exiting) -Action {
            try {
                # The write session ends on the end of its input.
                $e = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliEngineClient')
                $global:FileDoCliEngineClient = $null
                if ($null -ne $e) { try { $e.Stdin.Close() } catch { } }
            } catch { }
            try {
                $c = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpClient')
                $global:FileDoCliMcpClient = $null
                if ($null -ne $c) {
                    try {
                        if ($null -ne $c.Stdin) {
                            $c.Stdin.Close()
                            $c.Stdin.Dispose()
                        }
                    } catch { }
                    try {
                        if ($null -ne $c.Process) {
                            if (-not $c.Process.HasExited) {
                                if (-not $c.Process.WaitForExit(200)) { try { $c.Process.Kill() } catch { } }
                            }
                            $c.Process.Dispose()
                        }
                    } catch { }
                }
            } catch { }
        }
    } catch {
        # Parent death still closes the anonymous stdin pipe and lets `filedo mcp` exit on EOF.
    }
}

function Read-FileDoMcpResponse {
    param(
        [Parameter(Mandatory)][Diagnostics.Process]$Process,
        [Parameter(Mandatory)][int]$ExpectedId,
        [Parameter(Mandatory)][int]$TimeoutMs
    )
    $deadline = [Diagnostics.Stopwatch]::StartNew()
    while ($true) {
        $remaining = $TimeoutMs - [int]$deadline.ElapsedMilliseconds
        if ($remaining -le 0) { return $null }
        $readTask = $Process.StandardOutput.ReadLineAsync()
        if (-not $readTask.Wait($remaining)) { return $null }
        $line = $readTask.Result
        if ($null -eq $line) { return $null }
        $trimmed = $line.Trim()
        if (-not $trimmed) { continue }
        $parsed = $null
        try {
            $parsed = $trimmed | ConvertFrom-Json
        } catch {
            return $null
        }
        if ($null -eq $parsed) { return $null }
        if ($parsed.PSObject.Properties['id'] -and $null -ne $parsed.id) {
            try {
                if ([int]$parsed.id -eq $ExpectedId) {
                    return [pscustomobject]@{ Line = $trimmed; Json = $parsed }
                }
            } catch {
                return $null
            }
            return $null
        }
        # Skip server-initiated JSON-RPC notifications while waiting for the response matching ExpectedId.
    }
}

function Start-FileDoMcpClient {
    param(
        [Parameter(Mandatory)][string]$Exe,
        [int]$InitTimeoutMs = 5000
    )
    $proc = $null
    $stdin = $null
    try {
        $utf8 = [Text.UTF8Encoding]::new($false)
        $ext = [IO.Path]::GetExtension($Exe)
        if ($env:OS -eq 'Windows_NT' -and ($ext -ieq '.cmd' -or $ext -ieq '.bat')) {
            $comspec = if (-not [string]::IsNullOrWhiteSpace($env:ComSpec)) { $env:ComSpec } else { 'cmd.exe' }
            $psi = [Diagnostics.ProcessStartInfo]::new($comspec, '/d /c ""' + $Exe + '" mcp"')
        } else {
            $psi = [Diagnostics.ProcessStartInfo]::new($Exe, 'mcp')
        }
        $psi.UseShellExecute = $false
        $psi.CreateNoWindow = $true
        $psi.RedirectStandardInput = $true
        $psi.RedirectStandardOutput = $true
        $psi.RedirectStandardError = $true
        $psi.StandardOutputEncoding = $utf8
        $psi.StandardErrorEncoding = $utf8

        $proc = [Diagnostics.Process]::Start($psi)
        if ($null -eq $proc) {
            return [pscustomobject]@{ Client = $null; Reason = 'start-failed' }
        }
        # StreamWriter over BaseStream guarantees UTF-8 without BOM on both PS 5.1 (.NET Framework) and PS 7.
        $stdin = [IO.StreamWriter]::new($proc.StandardInput.BaseStream, $utf8)
        $stdin.AutoFlush = $true
        # Drain stderr on the .NET threadpool so the pipe buffer never fills and deadlocks the child.
        $errTask = $proc.StandardError.ReadToEndAsync()

        $initLine = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"filedo-cli","version":"1"}}}'
        $stdin.WriteLine($initLine)
        $resp = Read-FileDoMcpResponse -Process $proc -ExpectedId 1 -TimeoutMs $InitTimeoutMs
        if ($null -eq $resp -or $resp.Json.PSObject.Properties['error'] -or -not $resp.Json.PSObject.Properties['result'] -or $null -eq $resp.Json.result) {
            throw 'invalid initialize response'
        }
        $stdin.WriteLine('{"jsonrpc":"2.0","method":"notifications/initialized"}')

        $stdin.WriteLine('{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}')
        $listResp = Read-FileDoMcpResponse -Process $proc -ExpectedId 2 -TimeoutMs $InitTimeoutMs
        if ($null -eq $listResp -or $listResp.Json.PSObject.Properties['error'] -or -not $listResp.Json.PSObject.Properties['result'] -or $null -eq $listResp.Json.result -or -not $listResp.Json.result.PSObject.Properties['tools']) {
            throw 'invalid tools/list response'
        }
        $hasExists = $false
        foreach ($tool in @($listResp.Json.result.tools)) {
            if ($null -ne $tool -and $tool.PSObject.Properties['name'] -and [string]$tool.name -ceq 'exists') {
                $hasExists = $true
                break
            }
        }
        if (-not $hasExists) {
            try { $stdin.Close(); $stdin.Dispose() } catch { }
            $stdin = $null
            try {
                if (-not $proc.HasExited) {
                    if (-not $proc.WaitForExit(300)) {
                        try { $proc.Kill() } catch { }
                        try { $null = $proc.WaitForExit(200) } catch { }
                    }
                }
                $proc.Dispose()
            } catch { }
            $proc = $null
            return [pscustomobject]@{ Client = $null; Reason = 'missing-exists' }
        }

        Register-FileDoMcpExitHandler
        return [pscustomobject]@{
            Client = @{
                Exe     = $Exe
                Process = $proc
                Stdin   = $stdin
                ErrTask = $errTask
                NextId  = 3
            }
            Reason = ''
        }
    } catch {
        try { if ($null -ne $stdin) { $stdin.Close(); $stdin.Dispose() } } catch { }
        try {
            if ($null -ne $proc) {
                if (-not $proc.HasExited) {
                    try { $proc.Kill() } catch { }
                    try { $null = $proc.WaitForExit(200) } catch { }
                }
                $proc.Dispose()
            }
        } catch { }
        return [pscustomobject]@{ Client = $null; Reason = 'start-failed' }
    }
}

function Get-FileDoMcpExistsClient {
    $threshold = Resolve-FileDoMcpThreshold
    if ($threshold -le 0) {
        Close-FileDoMcpClient
        return $null
    }

    # Avoid calling Resolve-FileDoCli so existence questions keep skipping the capability probe (FILEDO-1461).
    $exe = $null
    if ($script:FileDoCliProbed) {
        if ($null -eq $script:FileDoCliCache) { return $null }
        $exe = [string]$script:FileDoCliCache.Exe
    } else {
        if (-not $script:FileDoExistsExe) { $script:FileDoExistsExe = Find-FileDoExe }
        $exe = $script:FileDoExistsExe
    }
    if ([string]::IsNullOrWhiteSpace($exe)) { return $null }

    $cmp = if ($env:OS -eq 'Windows_NT') { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    $missingExe = [string]($ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpMissingToolExe'))
    if (-not [string]::IsNullOrEmpty($missingExe) -and [string]::Equals($missingExe, $exe, $cmp)) {
        return $null
    }
    $brokenExe = [string]($ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpBrokenExe'))
    if (-not [string]::IsNullOrEmpty($brokenExe) -and [string]::Equals($brokenExe, $exe, $cmp)) {
        return $null
    }

    $prevCount = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpExistsCount')
    $count = if ($null -eq $prevCount) { 1 } else { ([int]$prevCount) + 1 }
    $global:FileDoCliMcpExistsCount = $count

    $client = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliMcpClient')
    if ($null -ne $client) {
        $alive = $false
        try {
            $alive = ($null -ne $client.Process -and -not $client.Process.HasExited -and [string]::Equals([string]$client.Exe, $exe, $cmp))
        } catch {
            $alive = $false
        }
        if (-not $alive) {
            Close-FileDoMcpClient
            $client = $null
        }
    }

    if ($null -eq $client) {
        if ($count -lt $threshold) { return $null }
        $started = Start-FileDoMcpClient -Exe $exe
        if ($null -eq $started -or $null -eq $started.Client) {
            if ($null -ne $started -and $started.Reason -eq 'missing-exists') {
                $global:FileDoCliMcpMissingToolExe = $exe
            } else {
                $global:FileDoCliMcpBrokenExe = $exe
            }
            Write-Verbose "[filedo-cli] resident 'filedo mcp' unavailable for exists; falling back to one-shot CLI"
            return $null
        }
        $client = $started.Client
        $global:FileDoCliMcpClient = $client
    }

    return $client
}

function Invoke-FileDoMcpExists {
    param(
        [Parameter(Mandatory)][string[]]$Full,
        [int]$TimeoutMs = 15000
    )
    $client = Get-FileDoMcpExistsClient
    if ($null -eq $client) { return $null }

    $reqId = [int]$client.NextId
    $client.NextId = $reqId + 1
    $sb = [Text.StringBuilder]::new(128)
    [void]$sb.Append('{"jsonrpc":"2.0","id":')
    [void]$sb.Append($reqId.ToString([Globalization.CultureInfo]::InvariantCulture))
    [void]$sb.Append(',"method":"tools/call","params":{"name":"exists","arguments":{"paths":[')
    for ($i = 0; $i -lt $Full.Count; $i++) {
        if ($i -gt 0) { [void]$sb.Append(',') }
        [void]$sb.Append((ConvertTo-FileDoJsonString $Full[$i]))
    }
    [void]$sb.Append(']}}}')

    $resp = $null
    try {
        $client.Stdin.WriteLine($sb.ToString())
        $resp = Read-FileDoMcpResponse -Process $client.Process -ExpectedId $reqId -TimeoutMs $TimeoutMs
    } catch {
        $resp = $null
    }

    if ($null -eq $resp) {
        Close-FileDoMcpClient
        $global:FileDoCliMcpBrokenExe = [string]$client.Exe
        return $null
    }

    if ($resp.Json.PSObject.Properties['error']) {
        $errMsg = ''
        if ($null -ne $resp.Json.error -and $resp.Json.error.PSObject.Properties['message']) {
            $errMsg = [string]$resp.Json.error.message
        }
        Close-FileDoMcpClient
        if ($errMsg -match 'Unknown tool:\s*exists') {
            $global:FileDoCliMcpMissingToolExe = [string]$client.Exe
        } else {
            $global:FileDoCliMcpBrokenExe = [string]$client.Exe
        }
        return $null
    }

    if (-not $resp.Json.PSObject.Properties['result'] -or $null -eq $resp.Json.result) {
        Close-FileDoMcpClient
        $global:FileDoCliMcpBrokenExe = [string]$client.Exe
        return $null
    }

    $result = $resp.Json.result
    $parsed = $null
    if ($result.PSObject.Properties['structuredContent'] -and $null -ne $result.structuredContent) {
        $parsed = $result.structuredContent
    } elseif ($result.PSObject.Properties['content']) {
        $first = @($result.content)
        if ($first.Count -gt 0 -and $null -ne $first[0] -and $first[0].PSObject.Properties['text'] -and $first[0].text) {
            try { $parsed = [string]$first[0].text | ConvertFrom-Json } catch { $parsed = $null }
        }
    }

    if ($null -eq $parsed -or -not $parsed.PSObject.Properties['exitCode']) {
        Close-FileDoMcpClient
        $global:FileDoCliMcpBrokenExe = [string]$client.Exe
        return $null
    }

    if (-not $parsed.PSObject.Properties['command'] -or $parsed.command -ne 'exists' -or [int]$parsed.exitCode -ne 0) {
        return $null
    }

    return [pscustomobject]@{
        Available = $true
        Ok        = $true
        ExitCode  = 0
        Json      = $parsed
        Via       = 'mcp'
    }
}

function Invoke-FileDoExists {
    # One `filedo exists` call for full paths. Repeated calls reuse a lazy resident `filedo mcp` client
    # (FILEDO-1487). While no probe has run, the program is called at once: the probe costs about 100 ms,
    # and a clean `exists` answer proves the operation by itself (FILEDO-1461). Any other answer goes the
    # ordinary way, which probes, records the friction and answers for itself.
    param([Parameter(Mandatory)][string[]]$Full)
    if ($env:FILEDO_CLI_DISABLE -ne '1') {
        $mcpRes = Invoke-FileDoMcpExists -Full $Full
        if ($null -ne $mcpRes) { return $mcpRes }
    }
    if (-not $script:FileDoCliProbed -and $env:FILEDO_CLI_DISABLE -ne '1') {
        if (-not $script:FileDoExistsExe) { $script:FileDoExistsExe = Find-FileDoExe }
        if ($script:FileDoExistsExe) {
            try {
                $lines = @(Invoke-FileDoExe -Exe $script:FileDoExistsExe -Arguments (@('exists') + $Full + @('nohist', '--json')))
                if ($LASTEXITCODE -eq 0) {
                    $parsed = ([string]($lines | Select-Object -Last 1)) | ConvertFrom-Json
                    if ($parsed.command -eq 'exists' -and $parsed.exitCode -eq 0) {
                        return [pscustomobject]@{ Available = $true; Ok = $true; ExitCode = 0; Json = $parsed }
                    }
                }
            } catch {
                # Not an answer: the ordinary way below reports what is wrong with the program.
                Write-Verbose "[filedo-cli] direct exists: $($_.Exception.Message)"
            }
        }
    }
    return Invoke-FileDoJson -Operation 'exists' -Arguments (@('exists') + $Full) -NoStat
}

function Test-FileDoPath {
    # Test-Path -LiteralPath for a file-system path (FILEDO-1165). Not for an independent control of a FileDO
    # answer. A path filedo cannot judge is asked natively.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path, [ValidateSet('Any', 'Leaf', 'Container')][string]$PathType = 'Any')
    $full = ConvertTo-FileDoFullPath $Path
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    $saved = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction Ignore
    try {
        $res = Invoke-FileDoExists -Full $full
        if ($res.Available -and $res.Ok -and $res.Json.data -and $res.Json.numbers.unknownPaths -eq 0) {
            $way = 'filedo'
            if ($res.PSObject.Properties['Via'] -and $res.Via -eq 'mcp') { $reason = 'mcp' }
            $row = @($res.Json.data.paths)[0]
            if (-not $row.exists) { return $false }
            if ($PathType -eq 'Leaf') { return $row.kind -ne 'folder' }
            if ($PathType -eq 'Container') { return $row.kind -eq 'folder' }
            return $true
        }
        $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        return (Test-Path -LiteralPath $full -PathType $PathType)
    } finally {
        $global:LASTEXITCODE = $saved
        $sw.Stop()
        Write-FileDoStatRecord -Step 'path-exists' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'exists'
    }
}

function Get-FileDoMissingPath {
    # The paths of -Path that are not there, in the given order, asked in one `filedo exists` call (FILEDO-1443).
    # Files and folders both count as there; -PathType narrows that as Test-Path does. Without filedo, or when it cannot judge one of them, all are
    # asked natively.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string[]]$Path, [ValidateSet('Any', 'Leaf', 'Container')][string]$PathType = 'Any')
    $full = @($Path | ForEach-Object { ConvertTo-FileDoFullPath $_ })
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    $saved = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction Ignore
    try {
        $res = Invoke-FileDoExists -Full $full
        if ($res.Available -and $res.Ok -and $res.Json.data -and $res.Json.numbers.unknownPaths -eq 0 -and
            @($res.Json.data.paths).Count -eq $full.Count) {
            $way = 'filedo'
            if ($res.PSObject.Properties['Via'] -and $res.Via -eq 'mcp') { $reason = 'mcp' }
            $rows = @($res.Json.data.paths)
            for ($i = 0; $i -lt $full.Count; $i++) {
                $there = $rows[$i].exists
                if ($there -and $PathType -ne 'Any') { $there = ($rows[$i].kind -eq 'folder') -eq ($PathType -eq 'Container') }
                if (-not $there) { $Path[$i] }
            }
            return
        }
        $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        for ($i = 0; $i -lt $full.Count; $i++) { if (-not (Test-Path -LiteralPath $full[$i] -PathType $PathType)) { $Path[$i] } }
    } finally {
        $global:LASTEXITCODE = $saved
        $sw.Stop()
        Write-FileDoStatRecord -Step 'paths-exist' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'exists'
    }
}

function Close-FileDoEngineClient {
    $client = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliEngineClient')
    $global:FileDoCliEngineClient = $null
    if ($null -eq $client) { return }
    try { $client.Stdin.Close() } catch { }
    try {
        if (-not $client.Process.WaitForExit(1000)) {
            try { $client.Process.Kill() } catch { }
            $null = $client.Process.WaitForExit(200)
        }
        $client.Process.Dispose()
    } catch { }
}

function Start-FileDoEngineClient {
    # `filedo engine serve`: UTF-8 NDJSON on private pipes, one call a line (WINDOWS-FILE-ENGINE v0.1).
    param([Parameter(Mandatory)][string]$Exe)
    try {
        $utf8 = [Text.UTF8Encoding]::new($false)
        $line = 'engine serve --idle-timeout 10m'
        $ext = [IO.Path]::GetExtension($Exe)
        if ($env:OS -eq 'Windows_NT' -and ($ext -ieq '.cmd' -or $ext -ieq '.bat')) {
            $comspec = if (-not [string]::IsNullOrWhiteSpace($env:ComSpec)) { $env:ComSpec } else { 'cmd.exe' }
            $psi = [Diagnostics.ProcessStartInfo]::new($comspec, '/d /c ""' + $Exe + '" ' + $line + '"')
        } else {
            $psi = [Diagnostics.ProcessStartInfo]::new($Exe, $line)
        }
        $psi.UseShellExecute = $false
        $psi.CreateNoWindow = $true
        $psi.RedirectStandardInput = $true
        $psi.RedirectStandardOutput = $true
        $psi.RedirectStandardError = $true
        $psi.StandardOutputEncoding = $utf8
        $psi.StandardErrorEncoding = $utf8
        # The child must not hold the caller's folder: a script removes its fixtures while the session lives.
        $psi.WorkingDirectory = [IO.Path]::GetTempPath()
        $proc = [Diagnostics.Process]::Start($psi)
        if ($null -eq $proc) { return $null }
        $stdin = [IO.StreamWriter]::new($proc.StandardInput.BaseStream, $utf8)
        $stdin.AutoFlush = $true
        $errTask = $proc.StandardError.ReadToEndAsync()
        Register-FileDoMcpExitHandler
        return @{ Exe = $Exe; Process = $proc; Stdin = $stdin; ErrTask = $errTask; NextId = 1; StateDir = [string]$env:FILEDO_STATE_DIR }
    } catch {
        Write-Verbose "[filedo-cli] engine serve did not start: $($_.Exception.Message)"
        return $null
    }
}

function Get-FileDoEngineClient {
    # The write session, started at the third write of this process (FILEDO_CLI_ENGINE_AFTER), or $null.
    # FILEDO_CLI_ENGINE_SERVE=0 turns it off.
    if (([string]$env:FILEDO_CLI_ENGINE_SERVE).Trim() -iin @('0', 'off', 'none', 'false')) {
        Close-FileDoEngineClient
        return $null
    }
    $cli = Resolve-FileDoCli
    if ($null -eq $cli -or -not $cli.Ops.Contains('engine serve')) { return $null }
    $exe = [string]$cli.Exe
    if ([string]$ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliEngineBrokenExe') -ieq $exe) { return $null }

    $client = $ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliEngineClient')
    # The session keeps the state folder it started with.
    if ($null -ne $client -and ($client.Exe -ine $exe -or $client.StateDir -cne [string]$env:FILEDO_STATE_DIR -or $client.Process.HasExited)) {
        Close-FileDoEngineClient
        $client = $null
    }
    if ($null -ne $client) { return $client }

    $threshold = 3
    $parsed = 0
    if ([int]::TryParse(([string]$env:FILEDO_CLI_ENGINE_AFTER).Trim(), [ref]$parsed) -and $parsed -gt 0) { $threshold = $parsed }
    $count = 1 + [int]$ExecutionContext.SessionState.PSVariable.GetValue('global:FileDoCliEngineWriteCount')
    $global:FileDoCliEngineWriteCount = $count
    if ($count -lt $threshold) { return $null }

    $client = Start-FileDoEngineClient -Exe $exe
    if ($null -eq $client) {
        $global:FileDoCliEngineBrokenExe = $exe
        return $null
    }
    $global:FileDoCliEngineClient = $client
    return $client
}

function Invoke-FileDoEngineWrite {
    # One `write-text <path> --text <text> --replace` in the write session: its result frame, or $null when the
    # one-shot call has to do it (no session, or a value the program would read as a switch).
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][AllowEmptyString()][string]$Text, [int]$TimeoutMs = 15000)
    # 30000: the session hands some writes to a child process, which has the command line limit.
    if ($Text.Length -ge 30000 -or ($Text.Length -gt 0 -and $Text[0] -eq [char]'-') -or $Text -match '^no[_-]?hist(ory)?$') { return $null }
    $client = Get-FileDoEngineClient
    if ($null -eq $client) { return $null }

    $reqId = 'w' + $client.NextId
    $client.NextId = 1 + $client.NextId
    $argv = @('write-text', $Path, '--text', $Text, '--replace') | ForEach-Object { ConvertTo-FileDoJsonString $_ }
    $request = '{"schemaVersion":1,"kind":"call","requestId":"' + $reqId + '","argv":[' + ($argv -join ',') + '],"timeoutMs":' + $TimeoutMs + '}'
    try {
        $client.Stdin.WriteLine($request)
        $wait = [Diagnostics.Stopwatch]::StartNew()
        while ($true) {
            $read = $client.Process.StandardOutput.ReadLineAsync()
            if (-not $read.Wait([Math]::Max(0, $TimeoutMs + 2000 - [int]$wait.ElapsedMilliseconds))) { break }
            if ($null -eq $read.Result) { break }
            $frame = $read.Result | ConvertFrom-Json
            if ($frame.kind -ceq 'result' -and $frame.requestId -ceq $reqId) { return $frame }
        }
    } catch {
        Write-Verbose "[filedo-cli] engine serve call: $($_.Exception.Message)"
    }
    # The write replaces the whole file, so the one-shot call may repeat it.
    $global:FileDoCliEngineBrokenExe = [string]$client.Exe
    Close-FileDoEngineClient
    return $null
}

function Set-FileDoText {
    # UTF-8 without BOM with a closing newline, as Set-Content writes; an existing file is replaced. The program
    # is called directly: the text goes on standard input (the pipeline adds the newline), so it is not quoted
    # into the command line. From the third write of a process on, the writes go through one resident
    # `filedo engine serve` session instead of a process each (FILEDO-1867).
    # -NoNewline writes exactly -Text, as [IO.File]::WriteAllText does, and -Bom puts a UTF-8 BOM first. The exact
    # form passes the text as an argument, so it needs PowerShell 7.3 (5.1 mangles quotes) and a short text.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][string]$Text, [switch]$NoNewline, [switch]$Bom)
    $full = ConvertTo-FileDoFullPath $Path
    $exact = $NoNewline -or $Bom
    if ($Bom) { $Text = [string][char]0xFEFF + $Text }
    $argSafe = $PSVersionTable.PSVersion -ge [version]'7.3' -and $Text.Length -lt 30000
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOperation 'write-text') {
            $sent = if ($exact) { $Text } else { $Text + [Environment]::NewLine }
            $frame = Invoke-FileDoEngineWrite -Path $full -Text $sent
            if ($null -ne $frame -and $frame.exitCode -eq 0) {
                $global:LASTEXITCODE = 0
                $way = 'filedo'
                $reason = 'engine'
                return
            }
        }
        if ((Test-FileDoCliOperation 'write-text') -and (-not $exact -or $argSafe)) {
            $exe = (Resolve-FileDoCli).Exe
            $OutputEncoding = New-Object System.Text.UTF8Encoding($false)
            $out = if ($exact) { & $exe write-text $full --text $Text --replace --json nohist }
                   else { $Text | & $exe write-text $full --stdin --replace --json nohist }
            $exitCode = $LASTEXITCODE
            if ($exitCode -eq 0) { $way = 'filedo'; return }
            Write-Warning "[filedo-cli] write-text exited $exitCode for '$full': $out"
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $tail = if ($NoNewline) { '' } else { [Environment]::NewLine }
        [IO.File]::WriteAllText($full, $Text + $tail, (New-Object System.Text.UTF8Encoding($false)))
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'write-text' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'write-text'
    }
}

function Add-FileDoLine {
    # Appends a line to a UTF-8 log, as Add-Content does; a missing file is created (FILEDO-1166). A refusal
    # of filedo goes to Add-Content: a log line is never lost to the choice of tool.
    [CmdletBinding()]
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][AllowEmptyString()][Alias('Value')][string]$Text)
    $full = ConvertTo-FileDoFullPath $Path
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        if (Test-FileDoCliOption 'write-text' '--append') {
            $res = Invoke-FileDoStdin -Arguments @('write-text', $full, '--stdin', '--append', '--json', 'nohist') -Text $Text
            $exitCode = $res.Code
            if ($res.Code -eq 0) { $way = 'filedo'; return }
            $reason = 'filedo-failed'
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }
        $exitCode = 0
        Add-Content -LiteralPath $full -Value $Text -Encoding UTF8
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'append-line' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'write-text'
    }
}

function Get-FileDoFreeLetter {
    # The first letter of -Candidates that no drive has, as 'T:'; 'Z:' when all are taken.
    [CmdletBinding()]
    param([string]$Candidates = 'TUVWXYZRSQ')
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $res = Invoke-FileDoJson -Operation 'query drives' -Arguments @('query', 'drives') -NoStat
        $taken = $null
        if ($res.Available -and $res.Ok) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            $taken = @($res.Json.data.drives | ForEach-Object { ([string]$_.root).Substring(0, 1) })
        } else {
            $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        }
        foreach ($c in $Candidates.ToCharArray()) {
            $used = if ($null -ne $taken) { $taken -contains [string]$c } else { Test-Path "${c}:\" }
            if (-not $used) { return "${c}:" }
        }
        return 'Z:'
    } catch {
        $exitCode = 1
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'free-letter' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'query drives'
    }
}

function Get-FileDoHostPath {
    # The program file of this PowerShell process.
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $res = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--pid', "$PID", '--details') -NoStat
        if ($res.Available -and $res.Ok) {
            $path = [string]@($res.Json.data.processes)[0].path
            if ($path) {
                $way = 'filedo'
                $exitCode = $res.ExitCode
                return $path
            }
        }
        $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        return (Get-Process -Id $PID).Path
    } catch {
        $exitCode = 1
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'host-path' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'query processes'
    }
}

function Stop-FileDoProcess {
    # Kills one process at once, as Stop-Process -Force does. A process that is already gone is not an error.
    [CmdletBinding()]
    param([Parameter(Mandatory)][int]$ProcessId, [Parameter(Mandatory)][string]$Name)
    # --name is required by `process stop`: a reused process id then names another image and is left alone.
    if (-not (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue)) { return }
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $res = Invoke-FileDoJson -Operation 'process stop' -Arguments @('process', 'stop', '--pid', "$ProcessId", '--name', $Name, '--force', '--wait', '10s') -AllowExitCodes @(0, 11) -NoStat
        if ($res.Available -and $res.Ok) {
            $way = 'filedo'
            $exitCode = $res.ExitCode
            return
        }
        $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
        Stop-Process -Id $ProcessId -Force -ErrorAction SilentlyContinue
    } catch {
        $exitCode = 1
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'process-stop' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'process stop'
    }
}

function ConvertTo-FileDoDurationSpec {
    # Normalizes -Timeout (duration string or numeric seconds) and -TimeoutSec into both a CLI duration string
    # and whole seconds for native Invoke-WebRequest -TimeoutSec (FILEDO-1598).
    param(
        [string]$Timeout = '',
        [int]$TimeoutSec = 0
    )
    if (-not [string]::IsNullOrWhiteSpace($Timeout)) {
        $trimmed = $Timeout.Trim()
        $dur = if ($trimmed -match '^\d+(?:\.\d+)?$') { "${trimmed}s" } else { $trimmed }
        $ms = ConvertTo-FileDoMilliseconds $dur
        $sec = [Math]::Max(1, [int][Math]::Ceiling($ms / 1000.0))
        return [pscustomobject]@{ Duration = $dur; Seconds = $sec }
    }
    if ($TimeoutSec -gt 0) {
        return [pscustomobject]@{ Duration = "${TimeoutSec}s"; Seconds = $TimeoutSec }
    }
    return [pscustomobject]@{ Duration = ''; Seconds = 0 }
}

function Resolve-FileDoPath {
    <#
    .SYNOPSIS
        Resolves a file-system path to its canonical on-disk path (links/junctions followed, on-disk letter case)
        via `filedo exists <path> --resolve nohist --json`, falling back to `(Resolve-Path -LiteralPath $Path).Path`
        when FileDO is disabled, unavailable, lacks `--resolve`, reports a different drive root, or the path is missing.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    $saved = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction Ignore
    try {
        if ((Test-FileDoCliOperation 'exists') -and (Test-FileDoCliOption -Operation 'exists' -Option '--resolve')) {
            $full = ConvertTo-FileDoFullPath $Path
            $res = Invoke-FileDoJson -Operation 'exists' -Arguments @('exists', $full, '--resolve') -AllowExitCodes @(0, 11) -NoStat
            if ($res.Available -and $res.Ok -and $res.ExitCode -eq 0 -and $res.Json -and $res.Json.PSObject.Properties['data'] -and $res.Json.data -and @($res.Json.data.paths).Count -gt 0) {
                $entry = @($res.Json.data.paths)[0]
                if ($entry.exists -and $entry.PSObject.Properties['finalPath'] -and $entry.finalPath) {
                    if ([string]::Equals([IO.Path]::GetPathRoot([string]$entry.finalPath), [IO.Path]::GetPathRoot($full), [StringComparison]::OrdinalIgnoreCase)) {
                        $way = 'filedo'
                        $exitCode = 0
                        return [string]$entry.finalPath
                    }
                    $reason = 'root-mismatch'
                } elseif (-not $entry.exists) {
                    $reason = 'target-missing'
                } else {
                    $reason = 'field-missing'
                }
            } else {
                $reason = if (-not $res.Available) { Get-FileDoFallbackReason 'op-missing' } else { 'filedo-failed' }
            }
        } else {
            $reason = if (-not (Test-FileDoCliOperation 'exists')) { Get-FileDoFallbackReason 'op-missing' } else { Get-FileDoFallbackReason 'option-missing' }
        }
        $exitCode = 0
        return (Resolve-Path -LiteralPath $Path).Path
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if (-not $reason) { $reason = 'error' }
        throw
    } finally {
        $global:LASTEXITCODE = $saved
        $sw.Stop()
        Write-FileDoStatRecord -Step 'path-resolve' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'exists'
    }
}

function Export-FileDoZipEntry {
    <#
    .SYNOPSIS
        Extracts a single entry from a zip-format archive (.zip, .nupkg, .msix, .aab, .apk) to -Destination
        via `filedo archive extract <zip> --entry <entry> --out <dst> [--no-undo] [--replace] nohist --json`,
        falling back to `[IO.Compression.ZipFile]::OpenRead` + `ExtractToFile` when FileDO is disabled or unavailable.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][string]$Entry,
        [Parameter(Mandatory)][Alias('OutFile')][string]$Destination,
        [switch]$Replace,
        [switch]$IgnoreCase
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $overwrite = if ($PSBoundParameters.ContainsKey('Replace')) { [bool]$Replace } else { $true }
        $srcFull = ConvertTo-FileDoFullPath $Path
        $dstFull = ConvertTo-FileDoFullPath $Destination
        $normEntry = $Entry.Replace('\', '/')
        $dstParent = Split-Path -Parent $dstFull
        if ($dstParent -and -not [IO.Directory]::Exists($dstParent)) {
            [void][IO.Directory]::CreateDirectory($dstParent)
        }

        if (Test-FileDoCliOperation 'archive extract') {
            $way = 'filedo'
            $targetEntry = $normEntry
            if ($IgnoreCase -and (Test-FileDoCliOperation 'archive list')) {
                $listed = @(Get-FileDoZipEntry -Path $srcFull)
                $matched = @($listed | Where-Object { $_.Name.Replace('\', '/') -ieq $normEntry } | ForEach-Object { $_.Name }) | Select-Object -First 1
                if (-not $matched) {
                    $exitCode = 11
                    throw "Zip entry '$Entry' not found in '$Path'"
                }
                $targetEntry = [string]$matched
            }
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('archive')
            [void]$argsList.Add('extract')
            [void]$argsList.Add($srcFull)
            [void]$argsList.Add('--entry')
            [void]$argsList.Add($targetEntry)
            [void]$argsList.Add('--out')
            [void]$argsList.Add($dstFull)
            if (Test-FileDoCliOption -Operation 'archive extract' -Option '--no-undo') {
                [void]$argsList.Add('--no-undo')
            }
            if ($overwrite) {
                [void]$argsList.Add('--replace')
            }
            $res = Invoke-FileDoJson -Operation 'archive extract' -Arguments $argsList.ToArray() -AllowExitCodes @(0, 11) -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok -or $res.ExitCode -ne 0) {
                $why = if ($res.Json -and $res.Json.PSObject.Properties['message'] -and $res.Json.message) { [string]$res.Json.message } else { [string]$res.Friction }
                throw "filedo archive extract failed for '$Entry' in '$Path' (exit $($res.ExitCode)): $why"
            }
            return
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $zip = [IO.Compression.ZipFile]::OpenRead($srcFull)
        try {
            $found = $null
            if ($IgnoreCase) {
                $found = @($zip.Entries | Where-Object { $_.FullName.Replace('\', '/') -ieq $normEntry }) | Select-Object -First 1
            } else {
                $found = $zip.GetEntry($normEntry)
                if ($null -eq $found) {
                    $found = @($zip.Entries | Where-Object { $_.FullName.Replace('\', '/') -ceq $normEntry }) | Select-Object -First 1
                }
            }
            if ($null -eq $found) {
                $exitCode = 11
                throw "Zip entry '$Entry' not found in '$Path'"
            }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($found, $dstFull, $overwrite)
        } finally {
            $zip.Dispose()
        }
        $exitCode = 0
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'archive-extract' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'archive extract'
    }
}

function Get-FileDoUrlStatus {
    <#
    .SYNOPSIS
        Checks an HTTP(S) URL status code via `filedo fetch check`, falling back to `Invoke-WebRequest -UseBasicParsing`
        (HEAD, retrying GET on 403/405/501) when FileDO is disabled, unavailable, or lacks `fetch check`.
        Returns 0 on network, DNS, TLS, or timeout failure.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][Alias('Uri')][string]$Url,
        [int]$MaxRedirects = 10,
        [int]$TimeoutSec = 15,
        [string]$Timeout = ''
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $spec = ConvertTo-FileDoDurationSpec -Timeout $Timeout -TimeoutSec $TimeoutSec
        if (Test-FileDoCliOperation 'fetch check') {
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('fetch')
            [void]$argsList.Add('check')
            [void]$argsList.Add($Url)
            if ($MaxRedirects -le 0 -and (Test-FileDoCliOption -Operation 'fetch check' -Option '--no-follow')) {
                [void]$argsList.Add('--no-follow')
            } elseif ($MaxRedirects -ge 1) {
                [void]$argsList.Add('--max-redirects')
                [void]$argsList.Add([string]$MaxRedirects)
            }
            if ($spec.Duration) {
                [void]$argsList.Add('--timeout')
                [void]$argsList.Add($spec.Duration)
            }
            $res = Invoke-FileDoJson -Operation 'fetch check' -Arguments $argsList.ToArray() -AllowExitCodes @(0, 1, 2, 15) -NoStat
            if ($res.Available) {
                $way = 'filedo'
                $exitCode = $res.ExitCode
                if ($res.ExitCode -eq 0 -and $res.Json -and $res.Json.PSObject.Properties['data'] -and $res.Json.data -and $res.Json.data.PSObject.Properties['statusCode']) {
                    return [int]$res.Json.data.statusCode
                }
                if ($res.ExitCode -in @(1, 2, 15)) {
                    if ($res.Json -and $res.Json.PSObject.Properties['reason'] -and $res.Json.reason) { $reason = [string]$res.Json.reason }
                    return 0
                }
                $way = 'fallback'
                $reason = if ($res.Json -and $res.Json.PSObject.Properties['reason'] -and $res.Json.reason) { [string]$res.Json.reason } else { "exit-$($res.ExitCode)" }
            } else {
                $reason = Get-FileDoFallbackReason 'op-missing'
            }
        } else {
            $reason = Get-FileDoFallbackReason 'op-missing'
        }

        $exitCode = 0
        foreach ($method in 'Head', 'Get') {
            $iwrParams = @{
                Uri                = $Url
                Method             = $method
                UseBasicParsing    = $true
                MaximumRedirection = [Math]::Max(0, $MaxRedirects)
                ErrorAction        = 'Stop'
            }
            if ($spec.Seconds -gt 0) { $iwrParams['TimeoutSec'] = $spec.Seconds }
            if ($PSVersionTable.PSVersion.Major -ge 7) { $iwrParams['SkipHttpErrorCheck'] = $true }
            try {
                $response = Invoke-WebRequest @iwrParams
                $code = [int]$response.StatusCode
            } catch {
                $respObj = if ($_.Exception.PSObject.Properties['Response']) { $_.Exception.Response } else { $null }
                if ($null -ne $respObj -and $respObj.PSObject.Properties['StatusCode']) {
                    $code = [int]$respObj.StatusCode
                } else {
                    return 0
                }
            }
            if ($method -eq 'Head' -and $code -in 403, 405, 501) { continue }
            return $code
        }
        return 0
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'fetch-check' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'fetch check'
    }
}

function Get-FileDoUrlFile {
    <#
    .SYNOPSIS
        Downloads an HTTP(S) URL to -Destination atomically via `filedo fetch get <url> <dst> --replace`,
        falling back to `Invoke-WebRequest -UseBasicParsing -OutFile` when FileDO is disabled or unavailable.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][Alias('Uri')][string]$Url,
        [Parameter(Mandatory)][Alias('OutFile', 'Path')][string]$Destination,
        [int]$MaxRedirects = 10,
        [int]$TimeoutSec = 0,
        [string]$Timeout = ''
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $dstFull = ConvertTo-FileDoFullPath $Destination
        $dstParent = Split-Path -Parent $dstFull
        if ($dstParent -and -not [IO.Directory]::Exists($dstParent)) {
            [void][IO.Directory]::CreateDirectory($dstParent)
        }
        $spec = ConvertTo-FileDoDurationSpec -Timeout $Timeout -TimeoutSec $TimeoutSec

        if (Test-FileDoCliOperation 'fetch get') {
            $way = 'filedo'
            $argsList = New-Object System.Collections.Generic.List[string]
            [void]$argsList.Add('fetch')
            [void]$argsList.Add('get')
            [void]$argsList.Add($Url)
            [void]$argsList.Add($dstFull)
            [void]$argsList.Add('--replace')
            if ($MaxRedirects -ge 1) {
                [void]$argsList.Add('--max-redirects')
                [void]$argsList.Add([string]$MaxRedirects)
            }
            if ($spec.Duration) {
                [void]$argsList.Add('--timeout')
                [void]$argsList.Add($spec.Duration)
            }
            $res = Invoke-FileDoJson -Operation 'fetch get' -Arguments $argsList.ToArray() -AllowExitCodes @(0, 1, 15) -NoStat
            $exitCode = $res.ExitCode
            if (-not $res.Ok -or $res.ExitCode -ne 0) {
                $why = if ($res.Json -and $res.Json.PSObject.Properties['message'] -and $res.Json.message) { [string]$res.Json.message } else { [string]$res.Friction }
                throw "filedo fetch get failed for '$Url' (exit $($res.ExitCode)): $why"
            }
            return
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        $iwrParams = @{
            Uri                = $Url
            OutFile            = $dstFull
            UseBasicParsing    = $true
            MaximumRedirection = [Math]::Max(0, $MaxRedirects)
            ErrorAction        = 'Stop'
        }
        if ($spec.Seconds -gt 0) { $iwrParams['TimeoutSec'] = $spec.Seconds }
        Invoke-WebRequest @iwrParams
        $exitCode = 0
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'fetch-get' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'fetch get'
    }
}

function Get-FileDoUrlText {
    <#
    .SYNOPSIS
        Downloads an HTTP(S) URL and returns its UTF-8 text (BOM honoured) via `filedo fetch get`,
        falling back to `Invoke-WebRequest -UseBasicParsing` (handling both [byte[]] and [string] content)
        when FileDO is disabled or unavailable.
    #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][Alias('Uri')][string]$Url,
        [int]$MaxRedirects = 10,
        [int]$TimeoutSec = 0,
        [string]$Timeout = ''
    )
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $spec = ConvertTo-FileDoDurationSpec -Timeout $Timeout -TimeoutSec $TimeoutSec

        if (Test-FileDoCliOperation 'fetch get') {
            $way = 'filedo'
            $tmp = Join-Path ([IO.Path]::GetTempPath()) ('filedo-fetch-' + [guid]::NewGuid().ToString('N') + '.tmp')
            try {
                $argsList = New-Object System.Collections.Generic.List[string]
                [void]$argsList.Add('fetch')
                [void]$argsList.Add('get')
                [void]$argsList.Add($Url)
                [void]$argsList.Add($tmp)
                [void]$argsList.Add('--replace')
                if ($MaxRedirects -ge 1) {
                    [void]$argsList.Add('--max-redirects')
                    [void]$argsList.Add([string]$MaxRedirects)
                }
                if ($spec.Duration) {
                    [void]$argsList.Add('--timeout')
                    [void]$argsList.Add($spec.Duration)
                }
                $res = Invoke-FileDoJson -Operation 'fetch get' -Arguments $argsList.ToArray() -AllowExitCodes @(0, 1, 15) -NoStat
                $exitCode = $res.ExitCode
                if (-not $res.Ok -or $res.ExitCode -ne 0) {
                    $why = if ($res.Json -and $res.Json.PSObject.Properties['message'] -and $res.Json.message) { [string]$res.Json.message } else { [string]$res.Friction }
                    throw "filedo fetch get failed for '$Url' (exit $($res.ExitCode)): $why"
                }
                return [IO.File]::ReadAllText($tmp, [Text.Encoding]::UTF8)
            } finally {
                if ([IO.File]::Exists($tmp)) {
                    try { [IO.File]::Delete($tmp) } catch { }
                }
            }
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        $iwrParams = @{
            Uri                = $Url
            UseBasicParsing    = $true
            MaximumRedirection = [Math]::Max(0, $MaxRedirects)
            ErrorAction        = 'Stop'
        }
        if ($spec.Seconds -gt 0) { $iwrParams['TimeoutSec'] = $spec.Seconds }
        $resp = Invoke-WebRequest @iwrParams
        $exitCode = 0
        if ($resp.Content -is [byte[]]) {
            $ms = [IO.MemoryStream]::new([byte[]]$resp.Content)
            try {
                $sr = [IO.StreamReader]::new($ms, [Text.Encoding]::UTF8, $true)
                try { return $sr.ReadToEnd() } finally { $sr.Dispose() }
            } finally {
                $ms.Dispose()
            }
        }
        return [string]$resp.Content
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step 'fetch-get' -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'fetch get'
    }
}

function Invoke-FileDoRun {
    # Runs an external program under one supervised `filedo run [--echo] --log <path> --json` call (FILEDO-1846),
    # streaming live output to the console while writing the full log in parallel, and returning the program's
    # own exit code (`data.exitCode`). Falls back to native PowerShell when filedo.exe is absent, disabled, or
    # lacks a required option (`--echo` for live output, `--log`, `--keep-descendants`, `--timeout`, `--cwd`).
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Program,
        [string[]]$Arguments = @(),
        [Parameter(Mandatory)][string]$LogPath,
        [switch]$Append,
        [switch]$NoEcho,
        [switch]$KeepDescendants,
        [string]$Timeout = '',
        [string]$WorkingDirectory = '',
        [string]$Step = 'run'
    )
    $fullLog = ConvertTo-FileDoFullPath $LogPath
    $parentDir = Split-Path -Path $fullLog -Parent
    if ($parentDir -and -not [IO.Directory]::Exists($parentDir)) {
        [void][IO.Directory]::CreateDirectory($parentDir)
    }

    $sw = [Diagnostics.Stopwatch]::StartNew()
    $way = 'fallback'
    $exitCode = 0
    $reason = ''
    try {
        $cli = Resolve-FileDoCli
        $canUse = ($null -ne $cli) -and $cli.Ops.Contains('run') -and (Test-FileDoCliOption 'run' '--log')
        if ($canUse -and -not $NoEcho) { $canUse = Test-FileDoCliOption 'run' '--echo' }
        if ($canUse -and $KeepDescendants) { $canUse = Test-FileDoCliOption 'run' '--keep-descendants' }
        if ($canUse -and -not [string]::IsNullOrWhiteSpace($Timeout)) { $canUse = Test-FileDoCliOption 'run' '--timeout' }
        if ($canUse -and -not [string]::IsNullOrWhiteSpace($WorkingDirectory)) { $canUse = Test-FileDoCliOption 'run' '--cwd' }

        if ($canUse) {
            $way = 'filedo'
            $runLog = if ($Append) {
                Join-Path $parentDir ("." + [IO.Path]::GetFileName($fullLog) + ".run-" + [Guid]::NewGuid().ToString('N').Substring(0, 8) + ".tmp")
            } else {
                $fullLog
            }
            $argv = New-Object System.Collections.Generic.List[string]
            [void]$argv.Add('run')
            if (-not $NoEcho) { [void]$argv.Add('--echo') }
            [void]$argv.Add('--log')
            [void]$argv.Add($runLog)
            if ($KeepDescendants) { [void]$argv.Add('--keep-descendants') }
            if (-not [string]::IsNullOrWhiteSpace($Timeout)) {
                [void]$argv.Add('--timeout')
                [void]$argv.Add($Timeout)
            }
            if (-not [string]::IsNullOrWhiteSpace($WorkingDirectory)) {
                [void]$argv.Add('--cwd')
                [void]$argv.Add((ConvertTo-FileDoFullPath $WorkingDirectory))
            }
            [void]$argv.Add('--json')
            if ($cli.NoHistOps.Contains('run')) { [void]$argv.Add('nohist') }
            [void]$argv.Add('--')
            [void]$argv.Add($Program)
            foreach ($a in $Arguments) { [void]$argv.Add([string]$a) }

            $savedEnc = $null
            try {
                $savedEnc = [Console]::OutputEncoding
                [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
            } catch { $savedEnc = $null }
            try {
                # Do not merge stderr (2>&1): with --json --echo, stdout carries only the JSON answer line
                # while stderr streams the child's live output to the console.
                $stdoutLines = @(& $cli.Exe @($argv.ToArray()))
                $filedoExit = if ($null -ne $LASTEXITCODE) { [int]$LASTEXITCODE } else { 0 }
            } finally {
                if ($null -ne $savedEnc) {
                    try { [Console]::OutputEncoding = $savedEnc } catch { }
                }
                if ($Append -and [IO.File]::Exists($runLog)) {
                    try {
                        $src = [IO.File]::OpenRead($runLog)
                        try {
                            $dst = [IO.FileStream]::new($fullLog, [IO.FileMode]::Append, [IO.FileAccess]::Write, [IO.FileShare]::Read)
                            try { $src.CopyTo($dst) } finally { $dst.Dispose() }
                        } finally { $src.Dispose() }
                    } finally {
                        try { [IO.File]::Delete($runLog) } catch { }
                    }
                }
            }

            $raw = $stdoutLines | Where-Object { $null -ne $_ -and ([string]$_).Trim().StartsWith('{') } | Select-Object -Last 1
            $parsed = $null
            if ($raw) { try { $parsed = ([string]$raw) | ConvertFrom-Json } catch { $parsed = $null } }
            if ($null -ne $parsed -and $null -ne $parsed.PSObject.Properties['data'] -and $null -ne $parsed.data -and $null -ne $parsed.data.PSObject.Properties['exitCode']) {
                $reported = [int]$parsed.data.exitCode
                $exitCode = if ($reported -ge 0) { $reported } elseif ($filedoExit -ne 0) { $filedoExit } else { 1 }
            } else {
                $exitCode = $filedoExit
            }
            return $exitCode
        }

        $reason = Get-FileDoFallbackReason 'op-missing'
        $savedEap = $ErrorActionPreference
        $pushed = $false
        try {
            $ErrorActionPreference = 'Continue'
            if (-not [string]::IsNullOrWhiteSpace($WorkingDirectory)) {
                Push-Location -LiteralPath $WorkingDirectory
                $pushed = $true
            }
            if ($NoEcho) {
                if ($Append) {
                    & $Program @Arguments 2>&1 | Out-String -Stream | Add-Content -LiteralPath $fullLog -Encoding UTF8
                } else {
                    & $Program @Arguments 2>&1 | Out-String -Stream | Set-Content -LiteralPath $fullLog -Encoding UTF8
                }
            } else {
                if ($Append) {
                    & $Program @Arguments 2>&1 | Tee-Object -FilePath $fullLog -Append | Out-Host
                } else {
                    & $Program @Arguments 2>&1 | Tee-Object -FilePath $fullLog | Out-Host
                }
            }
            $exitCode = if ($null -ne $LASTEXITCODE) { [int]$LASTEXITCODE } else { 0 }
        } finally {
            $ErrorActionPreference = $savedEap
            if ($pushed) { Pop-Location }
        }
        return $exitCode
    } catch {
        if ($exitCode -eq 0) { $exitCode = 1 }
        if ($way -eq 'fallback' -and -not $reason) { $reason = 'error' }
        throw
    } finally {
        $sw.Stop()
        Write-FileDoStatRecord -Step $Step -Way $way -Ms $sw.Elapsed.TotalMilliseconds -ExitCode $exitCode -Reason $reason -Operation 'run'
    }
}
