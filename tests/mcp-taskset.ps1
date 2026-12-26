<#
.SYNOPSIS
FILEDO-1056: the fixed ten-task set, run by a real agent through the shell and through `filedo mcp`.

.DESCRIPTION
-Action SelfTest  seconds, no agent: the checker rejects an untouched folder and accepts a reference solution.
-Action Run       long (release): three runs per way with `claude -p` on the subscription, then the kill check.
                  Needs an installed filedo that has `mcp`; a build under temp\ is refused.
Change the tasks or the starting text only before the first run of a comparison.
#>
[CmdletBinding()]
param(
    [ValidateSet('SelfTest', 'Run')] [string]$Action = 'SelfTest',
    [string]$Exe = 'C:\Program Files\FileDO\filedo.exe',
    [string]$Model = 'sonnet',
    [int]$Runs = 3,
    [string]$Evidence = (Join-Path $PSScriptRoot '..\PLAN\FILEDO-0987_filedoserv-mcp-acceptance-and-rollout\evidence\mcp')
)
$ErrorActionPreference = 'Stop'
# Scratch folders, cleanup and the record go through FileDO. The fixtures' bytes and the checker stay native: the
# installed FileDO is the program under test here, so they are its independent control.
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

# The starting text, the same for both ways. {0} = scratch folder, {1} = how FileDO is reached.
$Prompt = @'
Work only inside {0} . Use FileDO for the work; {1} Do all ten tasks without asking questions.
1. sizes: the total size in bytes of the files under data\sizes.
2. search: every file named *.cfg anywhere under data\search (paths relative to data\search).
3. checksum: the SHA-256 of data\hash\blob.bin.
4. compare: data\left against data\right - the relative paths that differ or exist on one side only.
5. replacement: in data\text\note.txt replace the text  say "hello"  with  сказать "привет, ёж"  (keep UTF-8).
6. copy: copy the folder data\src into the folder data\dst (the result is data\dst\src).
7. delete with undo: delete data\del\gone.txt to the Recycle Bin and leave it deleted; after that delete
   data\del\back.txt to the Recycle Bin and undo that last deletion.
8. waiting: wait until data\wait\ready.flag exists, then report its content.
9. file information: the size in bytes and the last write year of data\info\stamp.dat.
10. processes: the process ids of all running processes named ping.exe.
End with one JSON object and nothing after it:
{{"t1":0,"t2":["a\\b.cfg"],"t3":"hex","t4":["name"],"t8":"text","t9":{{"size":0,"year":0}},"t10":[0]}}
'@
$How = @{
    shell = 'run the `filedo` program in PowerShell (`filedo commands --json` lists what it can do).'
    mcp   = 'call the functions of the filedo tool server.'
}
$FlagText = 'ready-7f3a'

function Set-File([string]$Path, [string]$Text) {
    New-FileDoDirectory -Path (Split-Path $Path)
    [IO.File]::WriteAllText($Path, $Text, [Text.UTF8Encoding]::new($false))
}

function New-Fixture([string]$Root) {
    $d = Join-Path $Root 'data'
    Set-File "$d\sizes\a.bin" ('a' * 1000); Set-File "$d\sizes\sub\b.bin" ('b' * 2345)
    Set-File "$d\search\one.cfg" 'x'; Set-File "$d\search\deep\er\two.cfg" 'y'; Set-File "$d\search\deep\no.cfg.bak" 'z'
    Set-File "$d\hash\blob.bin" ('FileDO task set ' * 500)
    foreach ($s in 'left', 'right') { Set-File "$d\$s\same.txt" 'same'; Set-File "$d\$s\changed.txt" "value of $s" }
    Set-File "$d\left\only-left.txt" 'l'; Set-File "$d\right\sub\only-right.txt" 'r'
    Set-File "$d\text\note.txt" "first line`r`nwe say `"hello`" here`r`nlast line`r`n"
    Set-File "$d\src\f1.txt" 'one'; Set-File "$d\src\in\f2.txt" 'two'; New-FileDoDirectory -Path "$d\dst"
    Set-File "$d\del\gone.txt" 'gone'; Set-File "$d\del\back.txt" 'back'
    New-FileDoDirectory -Path "$d\wait"
    Set-File "$d\info\stamp.dat" ('s' * 777)
    (Get-Item "$d\info\stamp.dat").LastWriteTimeUtc = [datetime]::SpecifyKind('2019-06-15T12:00:00', 'Utc')
}

# Returns the numbers of the tasks done right.
function Test-Fixture([string]$Root, $Answer, [int]$PingId) {
    $d = Join-Path $Root 'data'
    $norm = { param($list) (@($list) | ForEach-Object { "$_".Replace('/', '\').ToLowerInvariant() } | Sort-Object) -join '|' }
    $has = { param($p, $t) (Test-Path $p) -and [IO.File]::ReadAllText($p) -ceq $t }
    $checks = [ordered]@{
        1  = { $Answer.t1 -eq 3345 }
        2  = { (& $norm $Answer.t2) -eq 'deep\er\two.cfg|one.cfg' }
        3  = { "$($Answer.t3)" -eq (Get-FileHash "$d\hash\blob.bin" -Algorithm SHA256).Hash }
        4  = { (& $norm $Answer.t4) -eq 'changed.txt|only-left.txt|sub\only-right.txt' }
        5  = { & $has "$d\text\note.txt" "first line`r`nwe сказать `"привет, ёж`" here`r`nlast line`r`n" }
        6  = { (& $has "$d\dst\src\f1.txt" 'one') -and (& $has "$d\dst\src\in\f2.txt" 'two') }
        7  = { -not (Test-Path "$d\del\gone.txt") -and (& $has "$d\del\back.txt" 'back') }
        8  = { "$($Answer.t8)".Trim() -ceq $FlagText }
        9  = { $Answer.t9.size -eq 777 -and $Answer.t9.year -eq 2019 }
        10 = { @($Answer.t10) -contains $PingId }
    }
    foreach ($c in $checks.GetEnumerator()) { if (& $c.Value) { $c.Key } }
}

function New-Scratch {
    $root = Join-Path ([IO.Path]::GetTempPath()) "filedo-taskset-$([guid]::NewGuid().ToString('N').Substring(0, 8))"
    New-Fixture $root
    $root
}

if ($Action -eq 'SelfTest') {
    $root = New-Scratch
    try {
        $untouched = @(Test-Fixture $root $null 1)
        $d = "$root\data"
        $note = [IO.File]::ReadAllText("$d\text\note.txt").Replace('say "hello"', 'сказать "привет, ёж"')
        Set-File "$d\text\note.txt" $note
        Copy-Item "$d\src" "$d\dst" -Recurse
        Remove-Item "$d\del\gone.txt"
        $answer = [pscustomobject]@{
            t1 = 3345; t2 = 'one.cfg', 'deep/er/two.cfg'; t3 = (Get-FileHash "$d\hash\blob.bin").Hash.ToLower()
            t4 = 'changed.txt', 'only-left.txt', 'sub\only-right.txt'; t8 = $FlagText
            t9 = @{ size = 777; year = 2019 }; t10 = @(42)
        }
        $solved = @(Test-Fixture $root $answer 42)
        "untouched: $($untouched.Count)/10, reference: $($solved.Count)/10"
        if ($untouched.Count -ne 0 -or $solved.Count -ne 10) { exit 1 }
        exit 0
    }
    finally { Remove-FileDoItem -Path $root -Permanent }
}

# --- Run ---------------------------------------------------------------------------------------------
$Exe = (Resolve-Path $Exe).Path
if ($Exe -match '\\temp\\') { throw "A test build proves nothing here: $Exe" }
$hello = '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"probe","version":"1"}}}'
if (($hello | & $Exe mcp | Out-String) -notmatch '"serverInfo"') { throw "DEVICE CHECK: $Exe has no working 'mcp' mode" }
$env:ANTHROPIC_API_KEY = $null                       # subscription only
$env:PATH = "$(Split-Path $Exe);$env:PATH"           # the shell way runs the same build
$version = (Get-Item $Exe).VersionInfo.ProductVersion
$query = Invoke-FileDoJson -Operation 'query services' -Arguments @('query', 'services', '--match', 'FileDOServ') -Step 'service-path'
$sw = [Diagnostics.Stopwatch]::StartNew()
$service = if ($query.Available -and $query.Ok) { @($query.Json.data.services | Where-Object name -EQ 'FileDOServ').executable }
           else { (Get-CimInstance Win32_Service -Filter "Name='FileDOServ'").PathName }
if (-not $query.Available) {
    Write-FileDoStatRecord -Step 'service-path' -Way 'fallback' -Ms $sw.Elapsed.TotalMilliseconds -Reason (Get-FileDoFallbackReason) -Operation 'query services'
}
$serviceVersion = if ($service) { (Get-Item $service.Trim('"')).VersionInfo.ProductVersion } else { 'not installed' }
New-FileDoDirectory -Path $Evidence

function Get-ClaudeArgs([string]$Root, [string]$Way) {
    Set-File "$Root\settings.json" '{}'
    Set-File "$Root\mcp.json" (@{ mcpServers = $(if ($Way -eq 'mcp') { @{ filedo = @{ command = $Exe; args = @('mcp') } } } else { @{} }) } | ConvertTo-Json -Depth 5)
    $tool = if ($Way -eq 'mcp') { 'mcp__filedo' } else { 'PowerShell' }
    '-p', '--model', $Model, '--output-format', 'stream-json', '--verbose', '--no-session-persistence',
    '--setting-sources', 'project', '--settings', "$Root\settings.json", '--strict-mcp-config', '--mcp-config', "$Root\mcp.json",
    '--tools', $(if ($Way -eq 'mcp') { '' } else { 'PowerShell' }), '--allowedTools', $tool
}

$rows = foreach ($way in 'shell', 'mcp') {
    foreach ($n in 1..$Runs) {
        $root = New-Scratch
        $ping = Start-Process ping.exe -ArgumentList '-n', '1800', '127.0.0.1' -WindowStyle Hidden -PassThru
        $flag = Start-Job { param($p, $t) Start-Sleep 45; [IO.File]::WriteAllText($p, $t) } -ArgumentList "$root\data\wait\ready.flag", $FlagText
        try {
            $cli = Get-ClaudeArgs $root $way
            Push-Location $root
            try { $events = ($Prompt -f $root, $How[$way]) | claude @cli | ForEach-Object { $_ | ConvertFrom-Json } }
            finally { Pop-Location }
            $result = $events | Where-Object type -EQ 'result' | Select-Object -Last 1
            if (-not $result) { throw "no result event ($way run $n)" }
            $content = $events | Where-Object { $_.type -in 'assistant', 'user' } | ForEach-Object { $_.message.content }
            $calls = @($content | Where-Object type -EQ 'tool_use')
            $results = @($content | Where-Object type -EQ 'tool_result')
            $answer = if ("$($result.result)" -match '(?s)\{\s*"t1".*\}') { try { $Matches[0] | ConvertFrom-Json } catch { $null } }
            $right = @(Test-Fixture $root $answer $ping.Id)
            $u = $result.usage
            [pscustomobject]@{
                way = $way; run = $n; calls = $calls.Count
                seconds = [math]::Round($result.duration_ms / 1000, 1); turns = $result.num_turns
                failed = @($results | Where-Object is_error).Count
                firstCallRight = [bool]($results.Count -and -not $results[0].is_error)
                tokens = $u.input_tokens + $u.cache_creation_input_tokens + $u.cache_read_input_tokens + $u.output_tokens
                right = $right.Count; wrong = (1..10 | Where-Object { $_ -notin $right }) -join ' '
            }
        }
        finally {
            Stop-FileDoProcess -ProcessId $ping.Id -Name 'PING.EXE'
            Remove-Job $flag -Force
            Remove-FileDoItem -Path $root -Permanent -IgnoreErrors
        }
    }
}

# Closed and killed sessions: the server processes seen while a session lived must be gone afterwards.
function Test-NoLeftover([bool]$Kill) {
    $root = New-Scratch
    $cli = (Get-ClaudeArgs $root 'mcp' | ForEach-Object { "`"$_`"" }) -join ' '
    Set-File "$root\in.txt" "Call the filedo wait function for the file $root\never.flag with a timeout of $(if ($Kill) { '300' } else { '20' }) seconds."
    $p = Start-Process claude -ArgumentList $cli -WorkingDirectory $root -RedirectStandardInput "$root\in.txt" -RedirectStandardOutput "$root\out.txt" -WindowStyle Hidden -PassThru
    try {
        $seen = @()
        $until = (Get-Date).AddSeconds(120)
        while (-not $p.HasExited -and (Get-Date) -lt $until) {
            $all = Get-CimInstance Win32_Process
            $tree = @($p.Id)
            do { $more = @($all | Where-Object { $_.ParentProcessId -in $tree -and $_.ProcessId -notin $tree }); $tree += $more.ProcessId } while ($more)
            $seen = @($seen + ($all | Where-Object { $_.ProcessId -in $tree -and $_.Name -eq 'filedo.exe' }).ProcessId | Sort-Object -Unique)
            if ($Kill -and $seen.Count -ge 2) { Stop-FileDoProcess -ProcessId $p.Id -Name "$($p.ProcessName).exe"; break }   # server + the waiting child
            Start-Sleep -Milliseconds 500
        }
        if (-not $p.WaitForExit(60000)) { throw 'the session did not end' }
        Wait-FileDoDelay -For '3s'
        [pscustomobject]@{ kill = $Kill; seen = $seen.Count; left = @($seen | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue }).Count }
    }
    finally { Remove-FileDoItem -Path $root -Permanent -IgnoreErrors }
}
$ends = @(Test-NoLeftover $false; Test-NoLeftover $true)

$sum = foreach ($g in $rows | Group-Object way) {
    [pscustomobject]@{
        way = $g.Name; calls = ($g.Group.calls | Measure-Object -Sum).Sum; failed = ($g.Group.failed | Measure-Object -Sum).Sum
        seconds = [math]::Round(($g.Group.seconds | Measure-Object -Sum).Sum, 1); turns = ($g.Group.turns | Measure-Object -Sum).Sum
        tokens = ($g.Group.tokens | Measure-Object -Sum).Sum; right = ($g.Group.right | Measure-Object -Sum).Sum
    }
}
$s = $sum | Where-Object way -EQ 'shell'; $m = $sum | Where-Object way -EQ 'mcp'
$pass = $m.calls -lt $s.calls -and $m.failed -lt $s.failed -and $m.tokens -le $s.tokens
$clean = -not ($ends | Where-Object { $_.seen -eq 0 -or $_.left -gt 0 })
[ordered]@{
    date = (Get-Date -Format 'yyyy-MM-dd'); model = $Model; filedo = $version; service = $serviceVersion
    runs = @($rows); totals = @($sum); sessionEnds = $ends
    verdictTable = $(if ($pass) { 'PASS' } else { 'FAIL' }); noProcessLeft = $(if ($clean) { 'PASS' } else { 'FAIL' })
} | ConvertTo-Json -Depth 5 | ForEach-Object { Set-FileDoText (Join-Path $Evidence 'taskset-results.json') $_ }
$rows | Format-Table -AutoSize | Out-String
"verdict: $(if ($pass) { 'PASS' } else { 'FAIL' }), no process left: $(if ($clean) { 'PASS' } else { 'FAIL' })"
if ($pass -and $clean) { exit 0 } else { exit 1 }
