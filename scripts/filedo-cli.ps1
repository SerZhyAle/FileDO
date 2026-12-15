# Shared FileDO CLI wrapper for repository automation scripts (FILEDO-0312).
# Works under both PowerShell 7 (pwsh) and Windows PowerShell 5.1 (powershell).
# Probes `filedo commands --json` once per process, uses `nohist --json` when
# supported, detects CLI/JSON friction, and falls back to native PowerShell
# only when filedo.exe is unavailable or lacks the requested operation.
# Verified by: tests/test-filedo-cli.ps1

$script:FileDoCliCache = $null
$script:FileDoCliProbed = $false

function Reset-FileDoCliCache {
    $script:FileDoCliCache = $null
    $script:FileDoCliProbed = $false
}

function Resolve-FileDoCli {
    if ($env:FILEDO_CLI_DISABLE -eq '1') {
        return $null
    }
    if ($script:FileDoCliProbed) {
        return $script:FileDoCliCache
    }
    $script:FileDoCliProbed = $true

    $candidates = [System.Collections.Generic.List[string]]::new()
    if ($env:FILEDO_CLI_EXE) { $candidates.Add($env:FILEDO_CLI_EXE) }
    $cmd = Get-Command filedo -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($cmd -and $cmd.Source) { $candidates.Add($cmd.Source) }
    $candidates.Add('C:\GD\tc\SZA\_APP\filedo.exe')
    $repoExe = Join-Path (Split-Path $PSScriptRoot -Parent) 'dist\bin\filedo.exe'
    $candidates.Add($repoExe)

    $exe = $null
    foreach ($c in $candidates) {
        if ($c -and (Test-Path -LiteralPath $c -PathType Leaf)) {
            $exe = $c
            break
        }
    }
    if (-not $exe) {
        $script:FileDoCliCache = $null
        return $null
    }

    $ops = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
    $noHistOps = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::OrdinalIgnoreCase)
    try {
        $raw = & $exe commands --json 2>&1
        $code = $LASTEXITCODE
        $text = ($raw | Out-String).Trim()
        if ($code -ne 0 -or -not $text) {
            Write-Warning "[filedo-cli] friction on 'commands --json': exit=$code"
            $script:FileDoCliCache = $null
            return $null
        }
        $manifest = $text | ConvertFrom-Json
        if ($manifest.PSObject.Properties['families']) {
            foreach ($fam in @($manifest.families)) {
                foreach ($op in @($fam.operations)) {
                    if ($op.name) {
                        $opName = [string]$op.name
                        [void]$ops.Add($opName)
                        if ($op.PSObject.Properties['options'] -and (@($op.options) -contains 'nohist')) {
                            [void]$noHistOps.Add($opName)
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
        Write-Warning "[filedo-cli] friction probing '$exe commands --json': $($_.Exception.Message)"
        $script:FileDoCliCache = $null
        return $null
    }

    $script:FileDoCliCache = @{
        Exe       = $exe
        Ops       = $ops
        NoHistOps = $noHistOps
    }
    return $script:FileDoCliCache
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
        [int[]]$AllowExitCodes = @(0)
    )
    $cli = Resolve-FileDoCli
    if ($null -eq $cli -or -not $cli.Ops.Contains($Operation)) {
        return [pscustomobject]@{
            Available = $false
            Ok        = $false
            ExitCode  = -1
            Json      = $null
            Raw       = ''
            Friction  = $null
        }
    }

    $argv = [System.Collections.Generic.List[string]]::new()
    foreach ($a in $Arguments) {
        if ($null -ne $a -and $a -ne '') { $argv.Add([string]$a) }
    }
    if ($cli.NoHistOps.Contains($Operation) -and $argv -notcontains 'nohist' -and $argv -notcontains 'no_history') {
        $argv.Add('nohist')
    }
    if ($argv -notcontains '--json') {
        $argv.Add('--json')
    }

    $rawLines = @(& $cli.Exe @($argv.ToArray()) 2>&1)
    $exitCode = $LASTEXITCODE
    $rawText = ($rawLines | ForEach-Object { [string]$_ }) -join "`n"
    $lastLine = @($rawLines | ForEach-Object { ([string]$_).Trim() } | Where-Object { $_ }) | Select-Object -Last 1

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
        $friction = "Command '$Operation' exited $exitCode`: $msg"
    }

    if ($friction) {
        Write-Warning "[filedo-cli] $friction"
    }

    $ok = ($AllowExitCodes -contains $exitCode) -and ($null -ne $parsed)
    return [pscustomobject]@{
        Available = $true
        Ok        = $ok
        ExitCode  = $exitCode
        Json      = $parsed
        Raw       = $rawText
        Friction  = $friction
    }
}

function ConvertTo-FileDoFullPath([string]$Path) {
    if ([IO.Path]::IsPathRooted($Path)) {
        return [IO.Path]::GetFullPath($Path)
    }
    return [IO.Path]::GetFullPath((Join-Path (Get-Location).Path $Path))
}

function Get-FileDoSha256 {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$Upper
    )
    $full = ConvertTo-FileDoFullPath $Path
    $res = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', $full)
    if ($res.Available) {
        if (-not $res.Ok -or -not $res.Json.data -or -not $res.Json.data.hash) {
            throw "filedo hash failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)"
        }
        $hex = [string]$res.Json.data.hash
        return $(if ($Upper) { $hex.ToUpperInvariant() } else { $hex.ToLowerInvariant() })
    }
    $hex = (Get-FileHash -LiteralPath $full -Algorithm SHA256).Hash
    return $(if ($Upper) { $hex.ToUpperInvariant() } else { $hex.ToLowerInvariant() })
}

function Get-FileDoDirSha256Map {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [switch]$Upper
    )
    $full = ConvertTo-FileDoFullPath $Path
    $map = @{}
    $res = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', $full)
    if ($res.Available) {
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

    if (Test-Path -LiteralPath $full -PathType Container) {
        $basePrefix = $full.TrimEnd('\', '/') + '\'
        foreach ($f in Get-ChildItem -LiteralPath $full -Recurse -File) {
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
}

function Copy-FileDoItem {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Destination,
        [switch]$Replace,
        [switch]$Permanent
    )
    $srcFull = ConvertTo-FileDoFullPath $Source
    $dstFull = ConvertTo-FileDoFullPath $Destination

    if (Test-FileDoCliOperation 'copy') {
        $srcIsDir = Test-Path -LiteralPath $srcFull -PathType Container
        if ($srcIsDir) {
            if (-not (Test-Path -LiteralPath $dstFull -PathType Container)) {
                [void][IO.Directory]::CreateDirectory($dstFull)
            }
        } else {
            $dstParent = if (Test-Path -LiteralPath $dstFull -PathType Container) { $dstFull } else { Split-Path -Parent $dstFull }
            if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
                [void][IO.Directory]::CreateDirectory($dstParent)
            }
        }

        $args = [System.Collections.Generic.List[string]]::new()
        $args.Add('copy')
        $args.Add($srcFull)
        $args.Add($dstFull)
        if ($Replace) { $args.Add('replace') }
        if ($Permanent) { $args.Add('--permanent') }
        $allow = if ($Replace) { @(0) } else { @(0, 2) }
        $res = Invoke-FileDoJson -Operation 'copy' -Arguments $args.ToArray() -AllowExitCodes $allow
        if (-not $res.Ok) {
            throw "filedo copy failed '$Source' -> '$Destination' (exit $($res.ExitCode)): $($res.Friction)"
        }
        return
    }

    if (Test-Path -LiteralPath $srcFull -PathType Container) {
        if (-not (Test-Path -LiteralPath $dstFull -PathType Container)) {
            [void][IO.Directory]::CreateDirectory($dstFull)
        }
        Copy-Item -LiteralPath (Join-Path $srcFull '*') -Destination $dstFull -Recurse -Force:$Replace
    } else {
        $dstParent = if (Test-Path -LiteralPath $dstFull -PathType Container) { $dstFull } else { Split-Path -Parent $dstFull }
        if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
            [void][IO.Directory]::CreateDirectory($dstParent)
        }
        Copy-Item -LiteralPath $srcFull -Destination $dstFull -Force:$Replace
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

    if (Test-FileDoCliOperation 'delete') {
        $args = [System.Collections.Generic.List[string]]::new()
        $args.Add('delete')
        $args.Add($full)
        $args.Add('--yes')
        if ($Permanent) { $args.Add('--permanent') }
        $res = Invoke-FileDoJson -Operation 'delete' -Arguments $args.ToArray() -AllowExitCodes @(0, 11)
        if ($res.Ok -and -not (Test-Path -LiteralPath $full)) {
            return
        }
        if ($res.ExitCode -eq 11 -and -not (Test-Path -LiteralPath $full)) {
            return
        }
        # Friction fallback if filedo delete refused (e.g., locked or empty/protected edge)
        if ($IgnoreErrors) {
            Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction SilentlyContinue
            return
        }
        throw "filedo delete failed for '$Path' (exit $($res.ExitCode)): $($res.Friction)"
    }

    if ($IgnoreErrors) {
        Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction SilentlyContinue
    } else {
        Remove-Item -LiteralPath $full -Recurse -Force
    }
}

function Test-FileDoProcessRunning {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Name
    )
    $exeName = if ($Name.EndsWith('.exe', [System.StringComparison]::OrdinalIgnoreCase)) { $Name } else { "$Name.exe" }
    $res = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--name', $exeName)
    if ($res.Available -and $res.Ok -and $res.Json.data) {
        return (@($res.Json.data.processes).Count -gt 0)
    }
    $short = [IO.Path]::GetFileNameWithoutExtension($Name)
    return [bool](Get-Process -Name $short -ErrorAction SilentlyContinue)
}

function New-FileDoZip {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Destination,
        [switch]$IncludeRoot
    )
    $srcFull = ConvertTo-FileDoFullPath $Source
    $dstFull = ConvertTo-FileDoFullPath $Destination
    $dstParent = Split-Path -Parent $dstFull
    if ($dstParent -and -not (Test-Path -LiteralPath $dstParent -PathType Container)) {
        [void][IO.Directory]::CreateDirectory($dstParent)
    }
    if (Test-Path -LiteralPath $dstFull) {
        Remove-FileDoItem -Path $dstFull -Permanent
    }

    # Note: `filedo backup <dir> to <zip>` packs the folder's contents at archive root (and
    # `root` is only for drive/share roots), so -IncludeRoot (required e.g. by Partner Center
    # `store-import/<file>`) falls back to Compress-Archive unless/until FileDO supports
    # `--include-root`.
    if (-not $IncludeRoot -and (Test-FileDoCliOperation 'backup')) {
        $res = Invoke-FileDoJson -Operation 'backup' -Arguments @('backup', $srcFull, 'to', $dstFull, 'y')
        if ($res.Ok -and (Test-Path -LiteralPath $dstFull -PathType Leaf)) {
            return
        }
        throw "filedo backup failed '$Source' -> '$Destination' (exit $($res.ExitCode)): $($res.Friction)"
    }

    Compress-Archive -Path $srcFull -DestinationPath $dstFull
}

function Wait-FileDoPid {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][int]$ProcessId,
        [string]$Timeout = '10s'
    )
    $res = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', '--pid', [string]$ProcessId, '--timeout', $Timeout) -AllowExitCodes @(0, 2)
    if ($res.Available) {
        return ($res.ExitCode -eq 0)
    }
    try {
        $p = Get-Process -Id $ProcessId -ErrorAction SilentlyContinue
        if (-not $p) { return $true }
        $ms = 10000
        if ($Timeout -match '^(\d+)s$') { $ms = [int]$Matches[1] * 1000 }
        elseif ($Timeout -match '^(\d+)ms$') { $ms = [int]$Matches[1] }
        return $p.WaitForExit($ms)
    } catch {
        return $true
    }
}

function Wait-FileDoPath {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$Path,
        [Parameter(Mandatory)][ValidateSet('exists', 'absent', 'stable', 'unlocked')][string]$Condition,
        [string]$Timeout = '10s'
    )
    $full = ConvertTo-FileDoFullPath $Path
    $res = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', $full, "--$Condition", '--timeout', $Timeout) -AllowExitCodes @(0, 2)
    if ($res.Available) {
        return ($res.ExitCode -eq 0)
    }
    $deadline = [datetime]::UtcNow.AddSeconds(10)
    while ([datetime]::UtcNow -lt $deadline) {
        $exists = Test-Path -LiteralPath $full
        if ($Condition -eq 'exists' -and $exists) { return $true }
        if ($Condition -eq 'absent' -and -not $exists) { return $true }
        Start-Sleep -Milliseconds 100
    }
    return $false
}
