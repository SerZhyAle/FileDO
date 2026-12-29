#Requires -Version 7.0
<#
.SYNOPSIS
  Fast (<2 s) self-test for scripts/filedo-cli.ps1 (FILEDO-0312).

.DESCRIPTION
  Verifies capability probing, single-file & batch folder hashing, file/folder copy
  with replace/permanent, zip creation (-IncludeRoot and plain), process detection,
  permanent delete, native fallback when FILEDO_CLI_DISABLE=1, and friction reporting
  on an isolated scratch folder under temp/FILEDO-0312/.

  Exit codes (CHECK-VERDICT): 0 = PASS, 1 = FAIL, 2 = COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    # Only the FileDO-against-native parity of every step, with both times. Split off to keep each run under 5 s.
    [switch]$Parity,
    # Only the resident write session of Set-FileDoText: the same bytes, and the cost of 100 writes (FILEDO-1867).
    [switch]$Write
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$repoRoot = Split-Path $PSScriptRoot -Parent
$helperPath = Join-Path $repoRoot 'scripts\filedo-cli.ps1'
if (-not (Test-Path -LiteralPath $helperPath -PathType Leaf)) {
    Write-Host 'test-filedo-cli: COULD NOT VERIFY (scripts/filedo-cli.ps1 missing)' -ForegroundColor Yellow
    exit 2
}

. $helperPath

$script:pass = 0
$script:fail = 0
function Check([string]$Name, [bool]$Ok, [string]$Detail = '') {
    if ($Ok) {
        $script:pass++
        Write-Host "  PASS  $Name" -ForegroundColor Green
    } else {
        $script:fail++
        Write-Host "  FAIL  $Name  $Detail" -ForegroundColor Red
    }
}

$scratch = Join-Path $repoRoot ("temp\FILEDO-0312\cli-selftest-" + [guid]::NewGuid().ToString('N').Substring(0, 8))
$savedDisable = $env:FILEDO_CLI_DISABLE
$savedStats = $env:FILEDO_CLI_STATS_LOG
$env:FILEDO_CLI_STATS_LOG = 'off'
$savedProbeCache = $env:FILEDO_CLI_PROBE_CACHE
# The run never reads or writes the user's own probe cache.
$env:FILEDO_CLI_PROBE_CACHE = Join-Path $scratch 'probe-cache.tsv'
Remove-Item Env:FILEDO_CLI_DISABLE -ErrorAction SilentlyContinue
Reset-FileDoCliCache

function Start-TestHttpServer {
    $tcp = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $tcp.Start()
    $port = $tcp.LocalEndpoint.Port
    $tcp.Stop()

    $prefix = "http://127.0.0.1:$port/"
    $listener = [Net.HttpListener]::new()
    $listener.Prefixes.Add($prefix)
    $listener.Start()

    $ps = [PowerShell]::Create()
    $null = $ps.AddScript({
        param($l)
        while ($l.IsListening) {
            try { $ctx = $l.GetContext() } catch { break }
            try {
                $path = $ctx.Request.Url.AbsolutePath
                $res = $ctx.Response
                if ($path -eq '/ok') {
                    $bytes = [Text.Encoding]::UTF8.GetBytes("hello-fetch-1598`n")
                    $res.StatusCode = 200
                    $res.ContentType = 'text/plain; charset=utf-8'
                    $res.ContentLength64 = $bytes.Length
                    if ($ctx.Request.HttpMethod -ne 'HEAD') { $res.OutputStream.Write($bytes, 0, $bytes.Length) }
                } elseif ($path -eq '/bin') {
                    $bytes = [Text.Encoding]::UTF8.GetBytes("ABCDEF0123456789  FileDO.zip`n")
                    $res.StatusCode = 200
                    $res.ContentType = 'application/octet-stream'
                    $res.ContentLength64 = $bytes.Length
                    if ($ctx.Request.HttpMethod -ne 'HEAD') { $res.OutputStream.Write($bytes, 0, $bytes.Length) }
                } elseif ($path -eq '/redir') {
                    $res.StatusCode = 302
                    $res.Headers.Add('Location', '/ok')
                } elseif ($path -eq '/head405') {
                    if ($ctx.Request.HttpMethod -eq 'HEAD') {
                        $res.StatusCode = 405
                    } else {
                        $bytes = [Text.Encoding]::UTF8.GetBytes('get-only')
                        $res.StatusCode = 200
                        $res.ContentType = 'text/plain; charset=utf-8'
                        $res.ContentLength64 = $bytes.Length
                        $res.OutputStream.Write($bytes, 0, $bytes.Length)
                    }
                } else {
                    $res.StatusCode = 404
                }
                $res.Close()
            } catch {
                try { $ctx.Response.Abort() } catch { }
            }
        }
    }).AddArgument($listener)
    $async = $ps.BeginInvoke()

    return [pscustomobject]@{
        Prefix   = $prefix
        Listener = $listener
        Runspace = $ps
        Async    = $async
    }
}

function Stop-TestHttpServer($Server) {
    if ($null -eq $Server) { return }
    try { $Server.Listener.Stop() } catch { }
    try { $Server.Listener.Close() } catch { }
    try { $null = $Server.Runspace.EndInvoke($Server.Async) } catch { }
    try { $Server.Runspace.Dispose() } catch { }
}

function Get-ClosedLoopbackPort {
    $tcp = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $tcp.Start()
    $port = $tcp.LocalEndpoint.Port
    $tcp.Stop()
    return $port
}

try {
    [void][IO.Directory]::CreateDirectory($scratch)
    $srcDir = Join-Path $scratch 'src'
    $subDir = Join-Path $srcDir 'nested'
    [void][IO.Directory]::CreateDirectory($subDir)

    $f1 = Join-Path $srcDir 'alpha.txt'
    $f2 = Join-Path $subDir 'beta.txt'
    [IO.File]::WriteAllText($f1, "alpha-content`n", [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($f2, "beta-content`n", [Text.UTF8Encoding]::new($false))

    if (-not $Parity -and -not $Write) {
    # 1. Capability probing
    $cli = Resolve-FileDoCli
    Check 'Resolve-FileDoCli finds filedo.exe' ($null -ne $cli -and (Test-Path -LiteralPath $cli.Exe -PathType Leaf))
    foreach ($op in @('hash', 'copy', 'delete', 'backup', 'query processes', 'wait', 'exists', 'archive extract', 'fetch check', 'fetch get')) {
        Check "Capability '$op' discovered" (Test-FileDoCliOperation $op)
    }
    Check "Option 'exists --resolve' discovered" (Test-FileDoCliOption -Operation 'exists' -Option '--resolve')

    # 1b. An existence question is answered by FileDO without a probe (FILEDO-1461)
    Reset-FileDoCliCache
    $gone = Join-Path $scratch 'not-there.txt'
    Check 'Test-FileDoPath finds a file' (Test-FileDoPath -Path $f1 -PathType Leaf)
    Check 'Test-FileDoPath finds a folder' (Test-FileDoPath -Path $srcDir -PathType Container)
    Check 'Test-FileDoPath says a missing path is missing' (-not (Test-FileDoPath -Path $gone))
    $missing = @(Get-FileDoMissingPath -Path @($f1, $gone))
    Check 'Get-FileDoMissingPath names only the missing path' ($missing.Count -eq 1 -and $missing[0] -ceq $gone) ($missing -join ', ')
    Check 'Existence questions made no probe' (-not $script:FileDoCliProbed)
    Check 'Existence questions were answered by FileDO' ((Invoke-FileDoExists -Full @($f1)).Json.command -eq 'exists')
    Check 'Existence questions left the probe for later' (-not $script:FileDoCliProbed)

    # 1c. A program that does not answer `exists` changes no answer
    $savedExe = $env:FILEDO_CLI_EXE
    try {
        $deaf = Join-Path $scratch 'deaf.cmd'
        [IO.File]::WriteAllText($deaf, "@exit /b 10`r`n")
        $env:FILEDO_CLI_EXE = $deaf
        Reset-FileDoCliCache
        Check 'A program without exists: a file is still found' (Test-FileDoPath -Path $f1 3>$null)
        Check 'A program without exists: a missing path stays missing' (-not (Test-FileDoPath -Path $gone 3>$null))
    } finally {
        $env:FILEDO_CLI_EXE = $savedExe
        Reset-FileDoCliCache
    }

    # 1d. Compact probe and disk cache, on a stand-in program that logs each call (FILEDO-1484)
    $savedExe = $env:FILEDO_CLI_EXE
    $savedCache = $env:FILEDO_CLI_PROBE_CACHE
    try {
        $calls = Join-Path $scratch 'fake-calls.txt'
        $fake = Join-Path $scratch 'fake.cmd'
        $json = '{"families":[{"name":"f","operations":[{"name":"hash","options":["--x","nohist"]},{"name":"wait","options":[]}]}],"commands":[{"name":"open","options":[]}]}'
        $body = "@echo off`r`n>>`"%~dp0fake-calls.txt`" echo %*`r`necho $json`r`n"
        [IO.File]::WriteAllText($fake, $body)
        $env:FILEDO_CLI_EXE = $fake
        $env:FILEDO_CLI_PROBE_CACHE = Join-Path $scratch 'fake-cache.tsv'
        function Get-FakeCalls { if ([IO.File]::Exists($calls)) { @([IO.File]::ReadAllLines($calls)).Count } else { 0 } }

        Reset-FileDoCliCache
        $first = Resolve-FileDoCli
        Check 'Probe asks for the compact list first' (([IO.File]::ReadAllLines($calls))[0] -match '^commands --compact --json')
        Check 'Probe writes the disk cache' ([IO.File]::Exists($env:FILEDO_CLI_PROBE_CACHE))
        Reset-FileDoCliCache
        $second = Resolve-FileDoCli
        Check 'Cache hit starts no program' ((Get-FakeCalls) -eq 1)
        Check 'Cache hit holds the same operations' (($second.Ops.Count -eq $first.Ops.Count) -and $second.Ops.Contains('open') -and $second.NoHistOps.Contains('hash'))
        Check 'Option lines stay unparsed until asked' ($second.ContainsKey('RawOptionLines'))
        Check 'Cached option is found' (Test-FileDoCliOption 'hash' '--x')
        Check 'Cached absent option is refused' (-not (Test-FileDoCliOption 'wait' '--x'))

        [IO.File]::AppendAllText($fake, "rem longer`r`n")
        Reset-FileDoCliCache
        $null = Resolve-FileDoCli
        Check 'A changed size invalidates the cache' ((Get-FakeCalls) -eq 2)
        [IO.File]::SetLastWriteTimeUtc($fake, [DateTime]::UtcNow.AddHours(-1))
        Reset-FileDoCliCache
        $null = Resolve-FileDoCli
        Check 'A changed write time invalidates the cache' ((Get-FakeCalls) -eq 3)

        $env:FILEDO_CLI_PROBE_CACHE = 'off'
        Reset-FileDoCliCache
        $null = Resolve-FileDoCli
        Check 'FILEDO_CLI_PROBE_CACHE=off probes again' ((Get-FakeCalls) -eq 4)

        # A program without --compact: exit 10, then the full list, and no friction.
        $old = Join-Path $scratch 'old.cmd'
        [IO.File]::WriteAllText($old, "@echo off`r`nif `"%2`"==`"--compact`" exit /b 10`r`necho $json`r`n")
        $env:FILEDO_CLI_EXE = $old
        Reset-FileDoCliCache
        $oldCli = Resolve-FileDoCli 3>&1
        Check 'Exit 10 on compact falls back without friction' (@($oldCli).Count -eq 1 -and $oldCli.Ops.Contains('hash'))

        $savedLog = $env:FILEDO_CLI_STATS_LOG
        $env:FILEDO_CLI_STATS_LOG = Join-Path $scratch 'row.jsonl'
        Write-FileDoStatRecord -Step "a`"b\c`td" -Way 'filedo' -Ms 1.5
        $env:FILEDO_CLI_STATS_LOG = $savedLog
        $row = [IO.File]::ReadAllText((Join-Path $scratch 'row.jsonl')) | ConvertFrom-Json
        Check 'A statistics row is valid JSON' ($row.step -ceq "a`"b\c`td" -and $row.ms -eq 1.5 -and $row.pid -eq $PID)
    } finally {
        $env:FILEDO_CLI_EXE = $savedExe
        $env:FILEDO_CLI_PROBE_CACHE = $savedCache
        Reset-FileDoCliCache
    }

    # 1e. Resident MCP client for exists (FILEDO-1487)
    $savedExe = $env:FILEDO_CLI_EXE
    $savedMcp = $env:FILEDO_CLI_MCP
    $savedMcpAfter = $env:FILEDO_CLI_MCP_AFTER
    $savedLog = $env:FILEDO_CLI_STATS_LOG
    try {
        $mcpLog = Join-Path $scratch 'mcp-calls.txt'
        $mcpServerScript = Join-Path $scratch 'fake-mcp.ps1'
        $mcpServerCmd = Join-Path $scratch 'fake-mcp.cmd'
        $hostExe = (Get-Process -Id $PID).Path
        $fakeMcpBody = @'
param([string]$Mode = 'ok', [string]$LogPath = '')
$ErrorActionPreference = 'Stop'
$utf8 = [Text.UTF8Encoding]::new($false)
$writer = [IO.StreamWriter]::new([Console]::OpenStandardOutput(), $utf8)
$writer.AutoFlush = $true
$reader = [IO.StreamReader]::new([Console]::OpenStandardInput(), $utf8)
if ($LogPath) { [IO.File]::AppendAllText($LogPath, "start:$Mode`n", $utf8) }
while ($null -ne ($line = $reader.ReadLine())) {
    if (-not $line.Trim()) { continue }
    $msg = $line | ConvertFrom-Json
    if (-not $msg.PSObject.Properties['id'] -or $null -eq $msg.id) { continue }
    $id = [int]$msg.id
    $method = [string]$msg.method
    if ($LogPath) { [IO.File]::AppendAllText($LogPath, "req:$method`n", $utf8) }
    if ($method -eq 'initialize') {
        $writer.WriteLine('{"jsonrpc":"2.0","id":' + $id + ',"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"fake-filedo","version":"1"}}}')
    } elseif ($method -eq 'tools/list') {
        $tools = if ($Mode -eq 'no-exists') { '[{"name":"list"}]' } else { '[{"name":"list"},{"name":"exists"}]' }
        $writer.WriteLine('{"jsonrpc":"2.0","id":' + $id + ',"result":{"tools":' + $tools + '}}')
    } elseif ($method -eq 'tools/call') {
        if ($Mode -eq 'unknown-tool') {
            $writer.WriteLine('{"jsonrpc":"2.0","id":' + $id + ',"error":{"code":-32602,"message":"Unknown tool: exists"}}')
        } else {
            $paths = @($msg.params.arguments.paths)
            $rows = New-Object System.Collections.Generic.List[string]
            $there = 0; $missing = 0
            foreach ($p in $paths) {
                $ps = [string]$p
                $ex = [IO.File]::Exists($ps) -or [IO.Directory]::Exists($ps)
                $kind = if ([IO.Directory]::Exists($ps)) { 'folder' } elseif ([IO.File]::Exists($ps)) { 'file' } else { 'missing' }
                if ($ex) { $there++ } else { $missing++ }
                $ep = $ps.Replace('\', '\\').Replace('"', '\"')
                [void]$rows.Add('{"path":"' + $ep + '","exists":' + ($ex.ToString().ToLowerInvariant()) + ',"kind":"' + $kind + '"}')
            }
            $allEx = ($there -eq $paths.Count).ToString().ToLowerInvariant()
            $ans = '{"schemaVersion":1,"command":"exists","status":"done","verdict":"Done","exitCode":0,"elapsedMs":0,"numbers":{"existingPaths":' + $there + ',"missingPaths":' + $missing + ',"unknownPaths":0},"data":{"paths":[' + ([string]::Join(',', $rows)) + '],"allExist":' + $allEx + '}}'
            $writer.WriteLine('{"jsonrpc":"2.0","id":' + $id + ',"result":{"structuredContent":' + $ans + ',"content":[{"type":"text","text":"ok"}],"isError":false}}')
        }
    }
}
'@
        [IO.File]::WriteAllText($mcpServerScript, $fakeMcpBody, [Text.UTF8Encoding]::new($false))
        $cmdBody = "@echo off`r`nif `"%1`"==`"mcp`" (`r`n  `"$hostExe`" -NoProfile -File `"$mcpServerScript`" -Mode `"%FAKE_MCP_MODE%`" -LogPath `"$mcpLog`"`r`n  exit /b %ERRORLEVEL%`r`n)`r`nif `"%1`"==`"exists`" (`r`n  >>`"$mcpLog`" echo oneshot:exists`r`n  `"$hostExe`" -NoProfile -Command `"`$p='%2'; `$d=[IO.Directory]::Exists(`$p); `$f=[IO.File]::Exists(`$p); `$ex=`$d -or `$f; `$k=if(`$d){'folder'}elseif(`$f){'file'}else{'missing'}; `$ep=`$p.Replace('\','\\'); Write-Output ('{""""schemaVersion"""":1,""""command"""":""""exists"""",""""status"""":""""done"""",""""verdict"""":""""Done"""",""""exitCode"""":0,""""numbers"""":{""""unknownPaths"""":0},""""data"""":{""""paths"""":[{""""path"""":""""'+`$ep+'"""",""""exists"""":'+`$ex.ToString().ToLowerInvariant()+',""""kind"""":""""'+`$k+'""""}]}}')`"`r`n  exit /b 0`r`n)`r`nexit /b 10`r`n"
        [IO.File]::WriteAllText($mcpServerCmd, $cmdBody, [Text.UTF8Encoding]::new($false))

        function Get-McpStarts {
            if (-not [IO.File]::Exists($mcpLog)) { return 0 }
            $n = 0
            foreach ($l in [IO.File]::ReadAllLines($mcpLog)) { if ($l.StartsWith('start:')) { $n++ } }
            return $n
        }
        function Get-OneShotCalls {
            if (-not [IO.File]::Exists($mcpLog)) { return 0 }
            $n = 0
            foreach ($l in [IO.File]::ReadAllLines($mcpLog)) { if ($l -eq 'oneshot:exists') { $n++ } }
            return $n
        }

        $mcpStats = Join-Path $scratch 'mcp-stats.jsonl'
        $env:FILEDO_CLI_EXE = $mcpServerCmd
        $env:FILEDO_CLI_STATS_LOG = $mcpStats
        Remove-Item Env:FILEDO_CLI_MCP -ErrorAction SilentlyContinue
        $env:FILEDO_CLI_MCP_AFTER = '3'
        $env:FAKE_MCP_MODE = 'ok'
        $mcpGone = Join-Path $scratch 'mcp-missing.txt'

        # Threshold activation + reuse + parity + no probe + stats reason + cleanup
        if ([IO.File]::Exists($mcpLog)) { [IO.File]::Delete($mcpLog) }
        Reset-FileDoCliCache
        $r1 = Test-FileDoPath -Path $f1 -PathType Leaf
        $r2 = Test-FileDoPath -Path $srcDir -PathType Container
        Check 'MCP does not start before threshold' ($r1 -and $r2 -and (Get-McpStarts) -eq 0 -and (Get-OneShotCalls) -eq 2) "starts=$(Get-McpStarts) oneshot=$(Get-OneShotCalls)"
        $r3 = Test-FileDoPath -Path $f1 -PathType Container
        $r4 = Test-FileDoPath -Path $mcpGone
        $missMcp = @(Get-FileDoMissingPath -Path @($f1, $mcpGone, $srcDir))
        $mcpPid = if ($null -ne $global:FileDoCliMcpClient -and $null -ne $global:FileDoCliMcpClient.Process) { $global:FileDoCliMcpClient.Process.Id } else { 0 }
        Check 'MCP starts at threshold and is reused across calls' ((Get-McpStarts) -eq 1 -and (Get-OneShotCalls) -eq 2 -and $mcpPid -gt 0) "starts=$(Get-McpStarts) oneshot=$(Get-OneShotCalls) pid=$mcpPid"
        Check 'MCP parity matches file/folder/missing/batch' ((-not $r3) -and (-not $r4) -and $missMcp.Count -eq 1 -and $missMcp[0] -ceq $mcpGone) ($missMcp -join ', ')
        Check 'MCP exists calls made no capability probe' (-not $script:FileDoCliProbed)
        $statLines = @(Get-Content -LiteralPath $mcpStats | ForEach-Object { $_ | ConvertFrom-Json })
        Check 'MCP exists stats record reason=mcp' (@($statLines | Where-Object { $_.way -eq 'filedo' -and $_.reason -eq 'mcp' }).Count -eq 3)
        Reset-FileDoCliCache
        Check 'Reset-FileDoCliCache clears resident MCP client' ($null -eq $global:FileDoCliMcpClient)

        # Opt-out via FILEDO_CLI_MCP=0
        if ([IO.File]::Exists($mcpLog)) { [IO.File]::Delete($mcpLog) }
        $env:FILEDO_CLI_MCP = '0'
        $env:FILEDO_CLI_MCP_AFTER = '1'
        Reset-FileDoCliCache
        $opt1 = Test-FileDoPath -Path $f1
        $opt2 = Test-FileDoPath -Path $mcpGone
        Check 'FILEDO_CLI_MCP=0 keeps MCP disabled' ($opt1 -and (-not $opt2) -and (Get-McpStarts) -eq 0 -and (Get-OneShotCalls) -eq 2) "starts=$(Get-McpStarts)"

        # Missing `exists` in tools/list -> silent fallback, no respawn
        if ([IO.File]::Exists($mcpLog)) { [IO.File]::Delete($mcpLog) }
        Remove-Item Env:FILEDO_CLI_MCP -ErrorAction SilentlyContinue
        $env:FILEDO_CLI_MCP_AFTER = '1'
        $env:FAKE_MCP_MODE = 'no-exists'
        Reset-FileDoCliCache
        $w1 = @(Test-FileDoPath -Path $f1 3>&1)
        $w2 = @(Test-FileDoPath -Path $mcpGone 3>&1)
        Check 'Missing exists in tools/list falls back silently once' (($w1.Count -eq 1 -and $w1[0] -eq $true) -and ($w2.Count -eq 1 -and $w2[0] -eq $false) -and (Get-McpStarts) -eq 1 -and $null -eq $global:FileDoCliMcpClient) "starts=$(Get-McpStarts) w1=$($w1 -join '|') w2=$($w2 -join '|')"

        # `Unknown tool: exists` on tools/call -> silent fallback, no respawn
        if ([IO.File]::Exists($mcpLog)) { [IO.File]::Delete($mcpLog) }
        $env:FAKE_MCP_MODE = 'unknown-tool'
        Reset-FileDoCliCache
        $u1 = @(Test-FileDoPath -Path $f1 3>&1)
        $u2 = @(Test-FileDoPath -Path $mcpGone 3>&1)
        Check 'Unknown tool exists falls back silently once' (($u1.Count -eq 1 -and $u1[0] -eq $true) -and ($u2.Count -eq 1 -and $u2[0] -eq $false) -and (Get-McpStarts) -eq 1 -and $null -eq $global:FileDoCliMcpClient) "starts=$(Get-McpStarts) u1=$($u1 -join '|') u2=$($u2 -join '|')"

        # Live filedo.exe fallback (whether current _APP exposes exists in MCP or not)
        $env:FILEDO_CLI_EXE = $savedExe
        $env:FILEDO_CLI_MCP_AFTER = '1'
        Reset-FileDoCliCache
        $liveOut = @(Test-FileDoPath -Path $f1 3>&1)
        $liveOut2 = @(Test-FileDoPath -Path $mcpGone 3>&1)
        Check 'Live filedo.exe exists works with MCP enabled and no warnings' (($liveOut.Count -eq 1 -and $liveOut[0] -eq $true) -and ($liveOut2.Count -eq 1 -and $liveOut2[0] -eq $false)) "o1=$($liveOut -join '|') o2=$($liveOut2 -join '|')"
    } finally {
        $env:FILEDO_CLI_EXE = $savedExe
        $env:FILEDO_CLI_STATS_LOG = $savedLog
        if ($null -ne $savedMcp) { $env:FILEDO_CLI_MCP = $savedMcp } else { Remove-Item Env:FILEDO_CLI_MCP -ErrorAction SilentlyContinue }
        if ($null -ne $savedMcpAfter) { $env:FILEDO_CLI_MCP_AFTER = $savedMcpAfter } else { Remove-Item Env:FILEDO_CLI_MCP_AFTER -ErrorAction SilentlyContinue }
        Remove-Item Env:FAKE_MCP_MODE -ErrorAction SilentlyContinue
        Reset-FileDoCliCache
    }

    # 1e. File size and the Hidden attribute (FILEDO-1466)
    Check 'Get-FileDoFileSize matches Get-Item' ((Get-FileDoFileSize -Path $f1) -eq (Get-Item -LiteralPath $f1).Length)
    $hid = Join-Path $scratch 'hid'
    [void][IO.Directory]::CreateDirectory($hid)
    Set-FileDoHidden -Path $hid
    Check 'Set-FileDoHidden hides a folder' (([IO.File]::GetAttributes($hid) -band [IO.FileAttributes]::Hidden) -ne 0)

    # 2. Single-file hash
    $native1 = (Get-FileHash -LiteralPath $f1 -Algorithm SHA256).Hash
    $gotLower = Get-FileDoSha256 -Path $f1
    $gotUpper = Get-FileDoSha256 -Path $f1 -Upper
    Check 'Get-FileDoSha256 lowercase matches native' ($gotLower -ceq $native1.ToLowerInvariant()) "got=$gotLower want=$($native1.ToLowerInvariant())"
    Check 'Get-FileDoSha256 -Upper matches native' ($gotUpper -ceq $native1.ToUpperInvariant()) "got=$gotUpper want=$($native1.ToUpperInvariant())"

    # 3. Batch directory hash map
    $native2 = (Get-FileHash -LiteralPath $f2 -Algorithm SHA256).Hash.ToLowerInvariant()
    $map = Get-FileDoDirSha256Map -Path $srcDir
    Check 'Get-FileDoDirSha256Map maps top-level file' ($map['alpha.txt'] -ceq $gotLower) "got=$($map['alpha.txt'])"
    Check 'Get-FileDoDirSha256Map maps nested file (slash)' ($map['nested/beta.txt'] -ceq $native2) "got=$($map['nested/beta.txt'])"
    Check 'Get-FileDoDirSha256Map maps full path' ($map[$f2] -ceq $native2)

    # 4. Copy: file -> dir, file -> renamed file, overwrite -Replace -Permanent, dir -> dir
    $dstDir = Join-Path $scratch 'dst'
    [void][IO.Directory]::CreateDirectory($dstDir)
    Copy-FileDoItem -Source $f1 -Destination $dstDir -Replace -Permanent
    Check 'Copy-FileDoItem file -> existing dir' (Test-Path -LiteralPath (Join-Path $dstDir 'alpha.txt') -PathType Leaf)

    $renamed = Join-Path $dstDir 'alpha-renamed.txt'
    Copy-FileDoItem -Source $f1 -Destination $renamed -Replace -Permanent
    Check 'Copy-FileDoItem file -> renamed file' ((Test-Path -LiteralPath $renamed -PathType Leaf) -and (Get-FileDoSha256 $renamed) -ceq $gotLower)

    [IO.File]::WriteAllText($f1, "alpha-v2`n", [Text.UTF8Encoding]::new($false))
    $v2Hash = Get-FileDoSha256 -Path $f1
    Copy-FileDoItem -Source $f1 -Destination $renamed -Replace -Permanent
    Check 'Copy-FileDoItem overwrite with -Replace -Permanent' ((Get-FileDoSha256 $renamed) -ceq $v2Hash)

    $treeDst = Join-Path $scratch 'tree-copy'
    Copy-FileDoItem -Source $srcDir -Destination $treeDst -Replace -Permanent
    Check 'Copy-FileDoItem directory -> new directory' (Test-Path -LiteralPath (Join-Path $treeDst 'nested\beta.txt') -PathType Leaf)

    # 5. Zip creation: plain (uses filedo backup) and -IncludeRoot (preserves <folder>/ prefix)
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $plainZip = Join-Path $scratch 'plain.zip'
    New-FileDoZip -Source $srcDir -Destination $plainZip
    $zp = [IO.Compression.ZipFile]::OpenRead($plainZip)
    $plainEntries = @($zp.Entries | ForEach-Object { $_.FullName })
    $zp.Dispose()
    Check 'New-FileDoZip plain contains alpha.txt' ($plainEntries -contains 'alpha.txt') ($plainEntries -join ', ')

    $rootZip = Join-Path $scratch 'with-root.zip'
    New-FileDoZip -Source $srcDir -Destination $rootZip -IncludeRoot
    $zr = [IO.Compression.ZipFile]::OpenRead($rootZip)
    $rootEntries = @($zr.Entries | ForEach-Object { $_.FullName })
    $zr.Dispose()
    Check 'New-FileDoZip -IncludeRoot prefixes entries with src/' (($rootEntries | Where-Object { $_ -like 'src/*' }).Count -ge 2) ($rootEntries -join ', ')
    # A folder entry of its own is what `filedo backup` writes and a native zip of this tree does not.
    Check 'New-FileDoZip -IncludeRoot is made by filedo backup' ($rootEntries -contains 'src/') ($rootEntries -join ', ')

    # 5b. A non-ASCII name survives an OEM console
    $uniDir = Join-Path $scratch 'uni'
    [void][IO.Directory]::CreateDirectory($uniDir)
    $uniName = -join [char[]](0x0444, 0x0430, 0x0439, 0x043B, 0x0451, 0x002E, 0x0074, 0x0078, 0x0074)
    [IO.File]::WriteAllText((Join-Path $uniDir $uniName), 'u')
    $savedEncoding = [Console]::OutputEncoding
    try {
        [Text.Encoding]::RegisterProvider([Text.CodePagesEncodingProvider]::Instance)
        [Console]::OutputEncoding = [Text.Encoding]::GetEncoding(866)
        $uniMap = Get-FileDoDirSha256Map -Path $uniDir
        Check 'Non-ASCII name intact under cp866' ($uniMap.ContainsKey($uniName)) (($uniMap.Keys) -join ', ')
        Check 'Console encoding restored after a call' ([Console]::OutputEncoding.CodePage -eq 866)
    } finally {
        [Console]::OutputEncoding = $savedEncoding
    }

    # 5c. An extensionless 'filedo' earlier on PATH is skipped. Selection only: running such a file would
    # open the "Select an app" dialog.
    $shimDir = Join-Path $scratch 'shim'
    [void][IO.Directory]::CreateDirectory($shimDir)
    [IO.File]::WriteAllText((Join-Path $shimDir 'filedo'), "#!/bin/sh`n")
    $savedPath = $env:PATH
    try {
        $env:PATH = $shimDir + [IO.Path]::PathSeparator + $env:PATH
        $picked = Get-FileDoPathCommand
        Check 'Extensionless filedo on PATH is skipped' (-not $picked -or $picked -ne (Join-Path $shimDir 'filedo')) $picked
    } finally {
        $env:PATH = $savedPath
    }

    # 5d. Resolve-FileDoPath, Export-FileDoZipEntry, Get-FileDoUrlStatus, Get-FileDoUrlFile, Get-FileDoUrlText (FILEDO-1598)
    $savedStats1598 = $env:FILEDO_CLI_STATS_LOG
    $stats1598 = Join-Path $scratch 'stats-1598.jsonl'
    $httpSrv = Start-TestHttpServer
    $closedPort = Get-ClosedLoopbackPort
    try {
        $env:FILEDO_CLI_STATS_LOG = $stats1598
        $relTarget = Join-Path $srcDir 'nested\..\alpha.txt'
        $savedExit1598 = $global:LASTEXITCODE
        $global:LASTEXITCODE = 42
        $resolvedFile = Resolve-FileDoPath -Path $relTarget
        $exitKept1598 = ($global:LASTEXITCODE -eq 42)
        $global:LASTEXITCODE = $savedExit1598
        $nativeResolved = (Resolve-Path -LiteralPath $relTarget).Path
        Check 'Resolve-FileDoPath matches native on relative path' ($resolvedFile -ceq $nativeResolved) "got=$resolvedFile want=$nativeResolved"
        Check 'Resolve-FileDoPath resolves folder path' ((Resolve-FileDoPath -Path $srcDir) -ceq (Resolve-Path -LiteralPath $srcDir).Path)
        Check 'Resolve-FileDoPath preserves LASTEXITCODE' $exitKept1598
        $resolveMissingThrew = $false
        try { $null = Resolve-FileDoPath -Path (Join-Path $scratch 'missing-1598.txt') } catch { $resolveMissingThrew = $true }
        Check 'Resolve-FileDoPath throws on missing path' $resolveMissingThrew

        $extNested = Join-Path $scratch 'ext-1598\deep\beta.txt'
        Export-FileDoZipEntry -Path $plainZip -Entry 'nested/beta.txt' -Destination $extNested
        Check 'Export-FileDoZipEntry extracts nested entry creating parent dir' ([IO.File]::Exists($extNested) -and [IO.File]::ReadAllText($extNested).Trim() -ceq 'beta-content')
        [IO.File]::WriteAllText($extNested, 'stale-1598', [Text.UTF8Encoding]::new($false))
        Export-FileDoZipEntry -Path $plainZip -Entry 'nested/beta.txt' -Destination $extNested
        Check 'Export-FileDoZipEntry overwrites existing file (--no-undo --replace)' ([IO.File]::ReadAllText($extNested).Trim() -ceq 'beta-content')
        $extNupkg = Join-Path $scratch 'sample-1598.nupkg'
        [IO.File]::Copy($plainZip, $extNupkg)
        $extNupkgOut = Join-Path $scratch 'ext-1598\from-nupkg.txt'
        Export-FileDoZipEntry -Path $extNupkg -Entry 'nested/beta.txt' -Destination $extNupkgOut
        Check 'Export-FileDoZipEntry extracts from .nupkg archive' ([IO.File]::Exists($extNupkgOut) -and [IO.File]::ReadAllText($extNupkgOut).Trim() -ceq 'beta-content')
        $extMissingOut = Join-Path $scratch 'ext-1598\nope.txt'
        $extMissingThrew = $false
        try { Export-FileDoZipEntry -Path $plainZip -Entry 'nope/missing.txt' -Destination $extMissingOut } catch { $extMissingThrew = $true }
        Check 'Export-FileDoZipEntry throws on missing entry without writing' ($extMissingThrew -and -not [IO.File]::Exists($extMissingOut))

        $p = $httpSrv.Prefix
        Check 'Get-FileDoUrlStatus HTTP 200' ((Get-FileDoUrlStatus -Url "${p}ok" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Get-FileDoUrlStatus HTTP 404' ((Get-FileDoUrlStatus -Url "${p}404" -MaxRedirects 5 -Timeout '5s') -eq 404)
        Check 'Get-FileDoUrlStatus follows 302 redirect' ((Get-FileDoUrlStatus -Url "${p}redir" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Get-FileDoUrlStatus retries GET on HEAD 405' ((Get-FileDoUrlStatus -Url "${p}head405" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Get-FileDoUrlStatus returns 0 on unreachable port' ((Get-FileDoUrlStatus -Url "http://127.0.0.1:$closedPort/" -Timeout '2s') -eq 0)

        $dlFile = Join-Path $scratch 'dl-1598\ok.txt'
        Get-FileDoUrlFile -Url "${p}ok" -Destination $dlFile -MaxRedirects 5 -Timeout '5s'
        Check 'Get-FileDoUrlFile downloads HTTP 200' ([IO.File]::Exists($dlFile) -and [IO.File]::ReadAllText($dlFile) -ceq "hello-fetch-1598`n")
        [IO.File]::WriteAllText($dlFile, 'old-download', [Text.UTF8Encoding]::new($false))
        Get-FileDoUrlFile -Url "${p}ok" -Destination $dlFile -MaxRedirects 5 -Timeout '5s'
        Check 'Get-FileDoUrlFile overwrites existing file' ([IO.File]::ReadAllText($dlFile) -ceq "hello-fetch-1598`n")
        $dl404 = Join-Path $scratch 'dl-1598\missing.txt'
        $dl404Threw = $false
        try { Get-FileDoUrlFile -Url "${p}404" -Destination $dl404 -MaxRedirects 5 -Timeout '5s' } catch { $dl404Threw = $true }
        Check 'Get-FileDoUrlFile throws on HTTP 404 without writing' ($dl404Threw -and -not [IO.File]::Exists($dl404))

        Check 'Get-FileDoUrlText downloads text/plain' ((Get-FileDoUrlText -Url "${p}ok" -MaxRedirects 5 -Timeout '5s') -ceq "hello-fetch-1598`n")
        Check 'Get-FileDoUrlText downloads octet-stream' ((Get-FileDoUrlText -Url "${p}bin" -MaxRedirects 5 -Timeout '5s') -ceq "ABCDEF0123456789  FileDO.zip`n")
        $txt404Threw = $false
        try { $null = Get-FileDoUrlText -Url "${p}404" -MaxRedirects 5 -Timeout '5s' } catch { $txt404Threw = $true }
        Check 'Get-FileDoUrlText throws on HTTP 404' $txt404Threw

        $rows1598 = @(Get-Content -LiteralPath $stats1598 | ForEach-Object { $_ | ConvertFrom-Json })
        foreach ($st in @('path-resolve', 'archive-extract', 'fetch-check', 'fetch-get')) {
            Check "Telemetry records step '$st' via filedo" (@($rows1598 | Where-Object { $_.step -eq $st -and $_.way -eq 'filedo' }).Count -gt 0)
        }
    } finally {
        Stop-TestHttpServer $httpSrv
        $env:FILEDO_CLI_STATS_LOG = $savedStats1598
    }

    # 6. Process detection (must pass without falling back or emitting friction)
    $procProbe = Invoke-FileDoJson -Operation 'query processes' -Arguments @('query', 'processes', '--name', 'pwsh.exe')
    Check 'Invoke-FileDoJson query processes succeeds cleanly' ($procProbe.Ok -and -not $procProbe.Friction -and @($procProbe.Json.data.processes).Count -gt 0) $procProbe.Friction
    Check 'Test-FileDoProcessRunning detects pwsh' (Test-FileDoProcessRunning -Name 'pwsh')
    Check 'Test-FileDoProcessRunning returns false for absent exe' (-not (Test-FileDoProcessRunning -Name 'definitely-not-running-0312.exe'))

    # 7. Permanent delete (file, folder, missing no-op)
    Remove-FileDoItem -Path $renamed -Permanent
    Check 'Remove-FileDoItem deletes single file' (-not (Test-Path -LiteralPath $renamed))
    Remove-FileDoItem -Path $treeDst -Permanent
    Check 'Remove-FileDoItem deletes folder tree' (-not (Test-Path -LiteralPath $treeDst))
    Remove-FileDoItem -Path (Join-Path $scratch 'does-not-exist.txt') -Permanent
    Check 'Remove-FileDoItem missing path is no-op' $true

    # 8. Friction detection
    $badRes = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', '--definitely-invalid-flag-0312') 3>$null
    Check 'Invoke-FileDoJson flags friction on bad option' (-not $badRes.Ok -and [bool]$badRes.Friction) $badRes.Friction

    # 9. Native fallback when FILEDO_CLI_DISABLE=1
    $env:FILEDO_CLI_DISABLE = '1'
    Reset-FileDoCliCache
    Check 'Fallback mode disables Resolve-FileDoCli' ($null -eq (Resolve-FileDoCli))
    $fbHash = Get-FileDoSha256 -Path $f1
    Check 'Fallback Get-FileDoSha256 matches' ($fbHash -ceq $v2Hash)
    $fbMap = Get-FileDoDirSha256Map -Path $srcDir
    Check 'Fallback Get-FileDoDirSha256Map maps nested file' ($fbMap['nested/beta.txt'] -ceq $native2)
    $fbCopy = Join-Path $scratch 'fb-copy.txt'
    Copy-FileDoItem -Source $f1 -Destination $fbCopy -Replace -Permanent
    Check 'Fallback Copy-FileDoItem copies file' (Test-Path -LiteralPath $fbCopy -PathType Leaf)
    $fbZip = Join-Path $scratch 'fb.zip'
    New-FileDoZip -Source $srcDir -Destination $fbZip -IncludeRoot
    Check 'Fallback New-FileDoZip writes zip' (Test-Path -LiteralPath $fbZip -PathType Leaf)
    $fbPlain = Join-Path $scratch 'fb-plain.zip'
    New-FileDoZip -Source $srcDir -Destination $fbPlain
    $zf = [IO.Compression.ZipFile]::OpenRead($fbPlain)
    $fbEntries = @($zf.Entries | ForEach-Object { $_.FullName.Replace('\', '/') })
    $zf.Dispose()
    Check 'Fallback New-FileDoZip plain keeps the contents at the root' ($fbEntries -contains 'alpha.txt' -and $fbEntries -contains 'nested/beta.txt') ($fbEntries -join ', ')
    $fbTree = Join-Path $scratch 'fb-tree'
    Copy-FileDoItem -Source $srcDir -Destination $fbTree -Replace -Permanent
    Check 'Fallback Copy-FileDoItem copies a folder tree' (Test-Path -LiteralPath (Join-Path $fbTree 'nested\beta.txt') -PathType Leaf)
    Check 'Fallback Test-FileDoProcessRunning detects pwsh' (Test-FileDoProcessRunning -Name 'pwsh')
    Remove-FileDoItem -Path $fbCopy -Permanent
    Check 'Fallback Remove-FileDoItem deletes file' (-not (Test-Path -LiteralPath $fbCopy))

    # 9b. Native fallback for FILEDO-1598 helpers
    $savedStatsFb = $env:FILEDO_CLI_STATS_LOG
    $statsFb = Join-Path $scratch 'stats-1598-fb.jsonl'
    $httpSrvFb = Start-TestHttpServer
    $closedPortFb = Get-ClosedLoopbackPort
    try {
        $env:FILEDO_CLI_STATS_LOG = $statsFb
        $relTargetFb = Join-Path $srcDir 'nested\..\alpha.txt'
        Check 'Fallback Resolve-FileDoPath matches native' ((Resolve-FileDoPath -Path $relTargetFb) -ceq (Resolve-Path -LiteralPath $relTargetFb).Path)
        $fbResMissing = $false
        try { $null = Resolve-FileDoPath -Path (Join-Path $scratch 'missing-1598-fb.txt') } catch { $fbResMissing = $true }
        Check 'Fallback Resolve-FileDoPath throws on missing path' $fbResMissing

        $fbExt = Join-Path $scratch 'ext-1598-fb\deep\beta.txt'
        Export-FileDoZipEntry -Path $plainZip -Entry 'nested/beta.txt' -Destination $fbExt
        Check 'Fallback Export-FileDoZipEntry extracts nested entry' ([IO.File]::Exists($fbExt) -and [IO.File]::ReadAllText($fbExt).Trim() -ceq 'beta-content')
        [IO.File]::WriteAllText($fbExt, 'stale-fb', [Text.UTF8Encoding]::new($false))
        Export-FileDoZipEntry -Path $plainZip -Entry 'nested/beta.txt' -Destination $fbExt
        Check 'Fallback Export-FileDoZipEntry overwrites existing file' ([IO.File]::ReadAllText($fbExt).Trim() -ceq 'beta-content')
        $fbExtMiss = Join-Path $scratch 'ext-1598-fb\nope.txt'
        $fbExtMissThrew = $false
        try { Export-FileDoZipEntry -Path $plainZip -Entry 'nope/missing.txt' -Destination $fbExtMiss } catch { $fbExtMissThrew = $true }
        Check 'Fallback Export-FileDoZipEntry throws on missing entry' ($fbExtMissThrew -and -not [IO.File]::Exists($fbExtMiss))

        $pf = $httpSrvFb.Prefix
        Check 'Fallback Get-FileDoUrlStatus HTTP 200' ((Get-FileDoUrlStatus -Url "${pf}ok" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Fallback Get-FileDoUrlStatus HTTP 404' ((Get-FileDoUrlStatus -Url "${pf}404" -MaxRedirects 5 -Timeout '5s') -eq 404)
        Check 'Fallback Get-FileDoUrlStatus follows 302 redirect' ((Get-FileDoUrlStatus -Url "${pf}redir" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Fallback Get-FileDoUrlStatus retries GET on HEAD 405' ((Get-FileDoUrlStatus -Url "${pf}head405" -MaxRedirects 5 -Timeout '5s') -eq 200)
        Check 'Fallback Get-FileDoUrlStatus returns 0 on unreachable port' ((Get-FileDoUrlStatus -Url "http://127.0.0.1:$closedPortFb/" -Timeout '2s') -eq 0)

        $fbDl = Join-Path $scratch 'dl-1598-fb\ok.txt'
        Get-FileDoUrlFile -Url "${pf}ok" -Destination $fbDl -MaxRedirects 5 -Timeout '5s'
        Check 'Fallback Get-FileDoUrlFile downloads HTTP 200' ([IO.File]::Exists($fbDl) -and [IO.File]::ReadAllText($fbDl) -ceq "hello-fetch-1598`n")
        [IO.File]::WriteAllText($fbDl, 'old-fb', [Text.UTF8Encoding]::new($false))
        Get-FileDoUrlFile -Url "${pf}ok" -Destination $fbDl -MaxRedirects 5 -Timeout '5s'
        Check 'Fallback Get-FileDoUrlFile overwrites existing file' ([IO.File]::ReadAllText($fbDl) -ceq "hello-fetch-1598`n")
        $fbDl404 = Join-Path $scratch 'dl-1598-fb\missing.txt'
        $fbDl404Threw = $false
        try { Get-FileDoUrlFile -Url "${pf}404" -Destination $fbDl404 -MaxRedirects 5 -Timeout '5s' } catch { $fbDl404Threw = $true }
        Check 'Fallback Get-FileDoUrlFile throws on HTTP 404' ($fbDl404Threw -and -not [IO.File]::Exists($fbDl404))

        Check 'Fallback Get-FileDoUrlText downloads text/plain' ((Get-FileDoUrlText -Url "${pf}ok" -MaxRedirects 5 -Timeout '5s') -ceq "hello-fetch-1598`n")
        Check 'Fallback Get-FileDoUrlText downloads octet-stream' ((Get-FileDoUrlText -Url "${pf}bin" -MaxRedirects 5 -Timeout '5s') -ceq "ABCDEF0123456789  FileDO.zip`n")
        $fbTxt404Threw = $false
        try { $null = Get-FileDoUrlText -Url "${pf}404" -MaxRedirects 5 -Timeout '5s' } catch { $fbTxt404Threw = $true }
        Check 'Fallback Get-FileDoUrlText throws on HTTP 404' $fbTxt404Threw

        $rowsFb = @(Get-Content -LiteralPath $statsFb | ForEach-Object { $_ | ConvertFrom-Json })
        foreach ($st in @('path-resolve', 'archive-extract', 'fetch-check', 'fetch-get')) {
            Check "Telemetry records step '$st' via fallback (disabled)" (@($rowsFb | Where-Object { $_.step -eq $st -and $_.way -eq 'fallback' -and $_.reason -eq 'disabled' }).Count -gt 0)
        }
    } finally {
        Stop-TestHttpServer $httpSrvFb
        $env:FILEDO_CLI_STATS_LOG = $savedStatsFb
    }
    }
    if ($Write) {
    # 11. Resident write session for Set-FileDoText (FILEDO-1867)
    $savedAfter = $env:FILEDO_CLI_ENGINE_AFTER
    $savedServe = $env:FILEDO_CLI_ENGINE_SERVE
    try {
        $cases = @(
            @{ Name = 'line'; Text = "two`nlines, `"quoted`" \ back"; Switches = @{}; Tail = [Environment]::NewLine; Head = '' }
            @{ Name = 'exact'; Text = "$([char]0x0401)$([char]0x0436) `"q`" \"; Switches = @{ NoNewline = $true }; Tail = ''; Head = '' }
            @{ Name = 'bom'; Text = 'marked'; Switches = @{ Bom = $true }; Tail = ''; Head = [string][char]0xFEFF }
            @{ Name = 'dash'; Text = '-leading dash'; Switches = @{ NoNewline = $true }; Tail = ''; Head = '' }
            @{ Name = 'word'; Text = 'nohist'; Switches = @{ NoNewline = $true }; Tail = ''; Head = '' }
        )
        $written = @{}
        foreach ($route in 'engine', 'oneshot') {
            $env:FILEDO_CLI_ENGINE_AFTER = '1'
            $env:FILEDO_CLI_ENGINE_SERVE = if ($route -eq 'engine') { '1' } else { '0' }
            Reset-FileDoCliCache
            $dir = Join-Path $scratch "write-$route"
            [void][IO.Directory]::CreateDirectory($dir)
            $warned = @(foreach ($case in $cases) {
                $switches = $case.Switches
                $target = Join-Path $dir "$($case.Name).txt"
                Set-FileDoText -Path $target -Text 'first' @switches 3>&1
                Set-FileDoText -Path $target -Text $case.Text @switches 3>&1
            })
            $written[$route] = @(foreach ($case in $cases) { [Convert]::ToBase64String([IO.File]::ReadAllBytes((Join-Path $dir "$($case.Name).txt"))) })
            Check "Set-FileDoText writes without a warning ($route)" ($warned.Count -eq 0) ($warned -join ' | ')
            if ($route -eq 'engine') {
                $client = $global:FileDoCliEngineClient
                $first = if ($null -ne $client) { $client.Process.Id } else { 0 }
                Set-FileDoText -Path (Join-Path $dir 'again.txt') -Text 'again'
                Check 'The write session starts once and is reused' ($first -gt 0 -and $global:FileDoCliEngineClient.Process.Id -eq $first)
                $global:FileDoCliEngineClient.Process.Kill()
                $null = $global:FileDoCliEngineClient.Process.WaitForExit(1000)
                Set-FileDoText -Path (Join-Path $dir 'after.txt') -Text 'after' -NoNewline
                Check 'A write after the session ended starts a new one' ([IO.File]::ReadAllText((Join-Path $dir 'after.txt')) -ceq 'after' -and $global:FileDoCliEngineClient.Process.Id -ne $first)
                $last = $global:FileDoCliEngineClient.Process.Id
                [IO.Directory]::Delete($dir, $true)
                Check 'The write session holds no folder it wrote in' (-not [IO.Directory]::Exists($dir))
                Reset-FileDoCliCache
                Check 'Reset-FileDoCliCache ends the write session' ($null -eq $global:FileDoCliEngineClient -and $null -eq (Get-Process -Id $last -ErrorAction SilentlyContinue))
            } else {
                Check 'FILEDO_CLI_ENGINE_SERVE=0 keeps the write session off' ($null -eq $global:FileDoCliEngineClient)
            }
        }
        $expected = @(foreach ($case in $cases) { [Convert]::ToBase64String([Text.UTF8Encoding]::new($false).GetBytes($case.Head + $case.Text + $case.Tail)) })
        Check 'The write session writes the expected bytes' (($written.engine -join ',') -ceq ($expected -join ',')) ($written.engine -join ',')
        Check 'The one-shot route writes the same bytes' (($written.oneshot -join ',') -ceq ($expected -join ',')) ($written.oneshot -join ',')
    } finally {
        if ($null -ne $savedAfter) { $env:FILEDO_CLI_ENGINE_AFTER = $savedAfter } else { Remove-Item Env:FILEDO_CLI_ENGINE_AFTER -ErrorAction SilentlyContinue }
        if ($null -ne $savedServe) { $env:FILEDO_CLI_ENGINE_SERVE = $savedServe } else { Remove-Item Env:FILEDO_CLI_ENGINE_SERVE -ErrorAction SilentlyContinue }
        Reset-FileDoCliCache
    }

        # 12. 100 small files one by one cost under 1 s more than native writes (FILEDO-1867)
        $nativeDir = Join-Path $scratch 'cost-native'
        $wrapDir = Join-Path $scratch 'cost-wrapper'
        [void][IO.Directory]::CreateDirectory($nativeDir)
        [void][IO.Directory]::CreateDirectory($wrapDir)
        $text = 'x' * 200
        $sw = [Diagnostics.Stopwatch]::StartNew()
        foreach ($i in 1..100) { [IO.File]::WriteAllText((Join-Path $nativeDir "f$i.txt"), $text) }
        $native = $sw.Elapsed.TotalMilliseconds
        $sw.Restart()
        foreach ($i in 1..100) { Set-FileDoText -Path (Join-Path $wrapDir "f$i.txt") -Text $text -NoNewline }
        $wrapper = $sw.Elapsed.TotalMilliseconds
        Write-Host ('  100 writes: native {0:N0} ms, Set-FileDoText {1:N0} ms' -f $native, $wrapper)
        $wrong = @(1..100 | Where-Object { [IO.File]::ReadAllText((Join-Path $wrapDir "f$_.txt")) -cne $text })
        Check '100 writes have the expected content' ($wrong.Count -eq 0) "wrong=$($wrong.Count)"
        Check '100 writes cost under 1 s more than native writes' (($wrapper - $native) -lt 1000) ('over={0:N0} ms' -f ($wrapper - $native))
    }

    if ($Parity) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    # 10. The same answer through FileDO and natively, with both times (FILEDO-1137)
    $env:FILEDO_CLI_STATS_LOG = Join-Path $scratch 'stats.jsonl'
    [IO.File]::WriteAllText((Join-Path $srcDir 'hidden.txt'), "h`n")
    (Get-Item -LiteralPath (Join-Path $srcDir 'hidden.txt')).Attributes = 'Hidden'
    $other = Join-Path $scratch 'other'
    [void][IO.Directory]::CreateDirectory((Join-Path $other 'nested'))
    [IO.File]::WriteAllText((Join-Path $other 'alpha.txt'), "ALPHA-V2`n", [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText((Join-Path $other 'extra.txt'), "extra`n")
    [IO.File]::WriteAllText((Join-Path $scratch 'old.txt'), 'beta')
    [IO.File]::WriteAllText((Join-Path $scratch 'new.txt'), 'gamma')
    $cmpZip = Join-Path $scratch 'cmp.zip'
    [IO.Compression.ZipFile]::CreateFromDirectory($srcDir, $cmpZip)
    $parityHttp = Start-TestHttpServer
    try {
    $pp = $parityHttp.Prefix

    $steps = [ordered]@{
        'list'          = { (Get-FileDoListing -Path $srcDir) -join '|' }
        'list-recurse'  = { (Get-FileDoListing -Path $srcDir -Recurse -Name '*.txt' -Newest) -join '|' }
        'list-dirs'     = { (Get-FileDoListing -Path $srcDir -Type dir) -join '|' }
        'list-set'      = {
            $set = Get-FileDoListingSet -Query @(@{ Path = $srcDir }, @{ Path = $srcDir; Name = '*.none' }, @{ Path = $srcDir; Name = '*.txt'; Recurse = $true }, @{ Path = $srcDir; Type = 'dir' })
            "$($set.Count):" + (($set | ForEach-Object { @($_) -join '|' }) -join ';')
        }
        'find-file'     = { (@(Find-FileDoFile -Root $srcDir -Name '*.txt') | Sort-Object) -join '|' }
        'compare'       = { Compare-FileDoFolder -Left $srcDir -Right $other | ConvertTo-Json -Compress }
        'mkdir'         = { $d = Join-Path $scratch "mk-$mode\a\b"; New-FileDoDirectory -Path $d; [string](Test-Path -LiteralPath $d) }
        'move'          = {
            $s = Join-Path $scratch "mv-$mode.txt"; [IO.File]::WriteAllText($s, 'm')
            $d = Join-Path $scratch "mv-$mode\to.txt"
            Move-FileDoItem -Source $s -Destination $d -Replace -Permanent
            "$(Test-Path -LiteralPath $s)/$([IO.File]::ReadAllText($d))"
        }
        'archive-list'  = { (@(Get-FileDoZipEntry -Path $cmpZip) | ForEach-Object { "$($_.Name.Replace('\', '/')):$($_.Length)" } | Sort-Object) -join '|' }
        'archive-text'  = { [string](Get-FileDoZipEntryText -Path $cmpZip -Entry 'alpha.txt') }
        'path-resolve'  = { [string](Resolve-FileDoPath -Path (Join-Path $srcDir 'nested\..\alpha.txt')) }
        'archive-extract' = {
            $out = Join-Path $scratch "extract-$mode\sub\beta.txt"
            Export-FileDoZipEntry -Path $cmpZip -Entry 'nested/beta.txt' -Destination $out
            [IO.File]::ReadAllText($out)
        }
        'fetch-check-200' = { [string](Get-FileDoUrlStatus -Url "${pp}ok" -MaxRedirects 5 -Timeout '5s') }
        'fetch-check-404' = { [string](Get-FileDoUrlStatus -Url "${pp}404" -MaxRedirects 5 -Timeout '5s') }
        'fetch-get-file'  = {
            $out = Join-Path $scratch "dl-$mode.txt"
            Get-FileDoUrlFile -Url "${pp}ok" -Destination $out -MaxRedirects 5 -Timeout '5s'
            [IO.File]::ReadAllText($out)
        }
        'fetch-get-text'  = { [string](Get-FileDoUrlText -Url "${pp}bin" -MaxRedirects 5 -Timeout '5s') }
        'text-info'     = { [string]@((Get-FileDoTextInfo -Path $srcDir).files).Count }
        'replace-text'  = {
            $t = Join-Path $scratch "rt-$mode.txt"; [IO.File]::WriteAllText($t, "beta beta`n")
            $null = Invoke-FileDoReplaceText -Path @($t) -OldFile (Join-Path $scratch 'old.txt') -NewFile (Join-Path $scratch 'new.txt') -Expect '2'
            [IO.File]::ReadAllText($t)
        }
        'wait-pid'      = { [string](Wait-FileDoPid -ProcessId 999999 -Timeout '1s') }
        'wait-exists'   = { [string](Wait-FileDoPath -Path $f1 -Condition exists -Timeout '1s') }
        'wait-delay'    = { $t = [Diagnostics.Stopwatch]::StartNew(); Wait-FileDoDelay -For '200ms'; [string]($t.ElapsedMilliseconds -ge 200) }
        'wait-timeout'  = { [string](Wait-FileDoPath -Path (Join-Path $scratch 'never') -Condition exists -Timeout '300ms') }
        'run-pass'      = {
            $rl = Join-Path $scratch "run-pass-$mode.log"
            $c = Invoke-FileDoRun -Program 'cmd.exe' -Arguments @('/c', 'echo line-one& echo line-two') -LogPath $rl -NoEcho
            "$c|" + ([IO.File]::ReadAllText($rl).Trim() -replace "`r?`n", ',')
        }
        'run-fail-code' = {
            $rl = Join-Path $scratch "run-fail-$mode.log"
            $c = Invoke-FileDoRun -Program 'cmd.exe' -Arguments @('/c', 'echo boom& exit /b 7') -LogPath $rl -NoEcho
            "$c|" + ([IO.File]::ReadAllText($rl).Trim())
        }
        'run-append'    = {
            $rl = Join-Path $scratch "run-append-$mode.log"
            [IO.File]::WriteAllText($rl, "header`n")
            $c = Invoke-FileDoRun -Program 'cmd.exe' -Arguments @('/c', 'echo body') -LogPath $rl -Append -NoEcho
            "$c|" + ([IO.File]::ReadAllText($rl).Trim() -replace "`r?`n", ',')
        }
        'run-echo-pass' = {
            $rl = Join-Path $scratch "run-echo-$mode.log"
            $c = Invoke-FileDoRun -Program 'cmd.exe' -Arguments @('/c', 'echo live-ok') -LogPath $rl
            "$c|" + ([IO.File]::ReadAllText($rl).Trim())
        }
    }
    foreach ($name in $steps.Keys) {
        $answers = @{}
        $times = @{}
        foreach ($mode in 'filedo', 'native') {
            if ($mode -eq 'native') { $env:FILEDO_CLI_DISABLE = '1' } else { Remove-Item Env:FILEDO_CLI_DISABLE -ErrorAction SilentlyContinue }
            Reset-FileDoCliCache
            $null = Resolve-FileDoCli
            $sw = [Diagnostics.Stopwatch]::StartNew()
            $answers[$mode] = (& $steps[$name] | Out-String).Trim()
            $times[$mode] = [Math]::Round($sw.Elapsed.TotalMilliseconds)
        }
        Check ("Same answer: {0} (filedo {1} ms, native {2} ms)" -f $name, $times.filedo, $times.native) ($answers.filedo -ceq $answers.native -and $answers.filedo -ne '') "filedo=[$($answers.filedo)] native=[$($answers.native)]"
    }
    $rows = @(Get-Content -LiteralPath $env:FILEDO_CLI_STATS_LOG | ForEach-Object { $_ | ConvertFrom-Json })
    Check 'Statistics record every step both ways' (@($rows | Where-Object way -eq 'filedo').Count -gt 0 -and @($rows | Where-Object reason -eq 'disabled').Count -gt 0)
    $rows | Where-Object { $_.way -eq 'fallback' -and $_.reason -ne 'disabled' } | ForEach-Object { Write-Host "  note  fallback: $($_.step) reason=$($_.reason)" }
    $env:FILEDO_CLI_STATS_LOG = Join-Path $scratch 'no-such-dir-is-a-file'
    [void][IO.Directory]::CreateDirectory($env:FILEDO_CLI_STATS_LOG)
    Check 'An unwritable statistics log does not fail the caller' (Wait-FileDoPath -Path $f1 -Condition exists -Timeout '1s')
    } finally {
        Stop-TestHttpServer $parityHttp
    }
    }
} finally {
    $env:FILEDO_CLI_STATS_LOG = $savedStats
    $env:FILEDO_CLI_PROBE_CACHE = $savedProbeCache
    if ($null -ne $savedDisable) { $env:FILEDO_CLI_DISABLE = $savedDisable } else { Remove-Item Env:FILEDO_CLI_DISABLE -ErrorAction SilentlyContinue }
    Reset-FileDoCliCache
    Remove-Item -LiteralPath $scratch -Recurse -Force -ErrorAction SilentlyContinue
}

$ran = $script:pass + $script:fail
if ($script:fail -eq 0) {
    Write-Host "test-filedo-cli: PASS (run=$ran skipped=0)" -ForegroundColor Green
    exit 0
}
Write-Host "test-filedo-cli: FAIL (run=$ran skipped=0 failed=$($script:fail))" -ForegroundColor Red
exit 1
