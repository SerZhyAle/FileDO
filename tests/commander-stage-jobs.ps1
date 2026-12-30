# The jobs walk of FileDO Commander (FILEDO-0382 section 6), dot-sourced by prove-commander-stage.ps1: it records
# through Add-StageResult and uses the suite's library and folders. Parts: many = check 1; ui = checks 2 and 3;
# lists = checks 6 and 9 (F2); jobs = checks 4 and 7 (safe exit); tools = checks 8 and 9 (Settings, F1);
# updates = check 7 (Setup and MSI over a running copy); pkgmgr = check 7 (winget and Scoop local manifests);
# disk = check 5 (virtual disk detach and attach); headless = check 5 and the progress events of check 1, without a window.

function Invoke-JobsPart([ValidateSet('many', 'ui', 'lists', 'jobs', 'tools')][string]$Part, [int]$Gb) {
    # the walk reads properties that may be absent: the suite's strict mode is off inside this function only
    Set-StrictMode -Off
    $ErrorActionPreference = 'Stop'
    $script:PhaseName = "jobs-$Part"
    Stop-StageFileDoProcesses
    $binDir = Split-Path $script:FileDo -Parent
    $W = Join-Path $script:Work 'jobs'; $null = New-Item -ItemType Directory -Force $W
    $out = Join-Path $script:OutRoot "jobs-$Part"; Remove-Item $out -Recurse -Force -ErrorAction SilentlyContinue; $null = New-Item -ItemType Directory -Force $out
    $stateWas = $env:FILEDO_STATE_DIR
    $env:FILEDO_STATE_DIR = "$W\state-$Part"; Remove-Item $env:FILEDO_STATE_DIR -Recurse -Force -ErrorAction SilentlyContinue; $null = New-Item -ItemType Directory -Force $env:FILEDO_STATE_DIR
    $data = "$W\data-$Part"; Remove-Item $data -Recurse -Force -ErrorAction SilentlyContinue
    # the biggest part holds eight times $Gb (its files and their copies): never more than the disk has free
    $freeGb = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($W)).AvailableFreeSpace / 1GB
    $Gb = [Math]::Max(1, [Math]::Min($Gb, [int][Math]::Floor(($freeGb - 4) / $(if ($Part -eq 'ui') { 20 } else { 8 }))))
    # check 1 copies ten films and 0.8 GB of small files; checks 2 and 3 need the second job to outlive the whole walk
    $filmGb = [Math]::Max(0.1, [Math]::Min(1.0, [Math]::Floor(($freeGb - 6) / 2) / 10))
    $longGb = [Math]::Max(2 * $Gb, [Math]::Min(16, [int][Math]::Floor(($freeGb - 4) / 2) - 2 * $Gb))
    $cmd = $script:CmdExe; $win = $script:WinExe; $cli = $script:FileDo
    $res = [Collections.Generic.List[string]]::new()

    function Say([string]$t) { $l = "$((Get-Date).ToString('HH:mm:ss.f')) $t"; $res.Add($l); Write-Host $l; [IO.File]::WriteAllLines("$out\walk.txt", $res) }
    function Judge([string]$n, [bool]$ok, [string]$t) { Add-StageResult -Id "jobs:$n" $ok $t; $res.Add("$(if ($ok) { 'PASS' } else { 'FAIL' }) $n - $t") }
    function Kill-All { foreach ($n in 'filedo_commander', 'filedo_win', 'filedo') { Get-Process $n -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$binDir\*" } | ForEach-Object { try { $_.Kill() } catch {} } }; Start-Sleep -Milliseconds 400 }
    function Queue-Jobs { try { @((Get-Content "$env:FILEDO_STATE_DIR\job-queue.json" -Raw | ConvertFrom-Json).jobs) } catch { @() } }
    function Job-Of([string]$leaf, [string]$dst) { Queue-Jobs | Where-Object { $l = ''; $i = [array]::IndexOf([string[]]$_.args, '--items-from'); if ($i -ge 0) { $l = Get-Content $_.args[$i + 1] -Raw -ErrorAction SilentlyContinue }; $l -match [regex]::Escape($leaf) -and ($_.args -join ' ') -match [regex]::Escape($dst) } | Select-Object -Last 1 }
    # The newest run card of the job that takes this file (waiting jobs have a card too).
    function Card-Of([string]$leaf, [string]$dst) { Get-ChildItem "$env:FILEDO_STATE_DIR\run-cards" -Filter *.json -ErrorAction SilentlyContinue | Sort-Object LastWriteTime | ForEach-Object { try { Get-Content $_ -Raw | ConvertFrom-Json } catch {} } | Where-Object { $i = [array]::IndexOf([string[]]$_.args, '--items-from'); $i -ge 0 -and (Get-Content $_.args[$i + 1] -Raw -ErrorAction SilentlyContinue) -match [regex]::Escape($leaf) -and ($_.args -join ' ') -match [regex]::Escape($dst) } | Select-Object -Last 1 }
    function New-Big([string]$p, [double]$gb) {
        $fs = [IO.File]::Create($p); $fs.SetLength([long]($gb * 1GB)); $r = [byte[]]::new(1MB); [Random]::new($p.GetHashCode()).NextBytes($r)
        $fs.Write($r, 0, $r.Length); $fs.Position = $fs.Length - 1MB; $fs.Write($r, 0, $r.Length); $fs.Dispose()
    }
    function Same-Big([string]$a, [string]$b) {
        if (-not (Test-Path $b) -or (Get-Item $a).Length -ne (Get-Item $b).Length) { return $false }
        foreach ($pos in 0, ((Get-Item $a).Length - 1MB)) { $x = foreach ($f in $a, $b) { $s = [IO.File]::Open($f, 'Open', 'Read', 'ReadWrite'); $s.Position = $pos; $q = [byte[]]::new(1MB); $s.ReadExactly($q, 0, $q.Length); $s.Dispose(); [Convert]::ToBase64String([Security.Cryptography.SHA256]::HashData($q)) }; if ($x[0] -ne $x[1]) { return $false } }
        $true
    }
    function Wait-For([scriptblock]$c, [int]$sec) { $sw = [Diagnostics.Stopwatch]::StartNew(); while ($sw.Elapsed.TotalSeconds -lt $sec) { if (& $c) { return $true }; Start-Sleep -Milliseconds 200 }; $false }
    function Start-Cmd([string]$l, [string]$r) { Start-StageCommander -Exe $cmd -Settings $jobSettings -Runs "$W\runs-$Part" -Folders @($l, $r) -SettleMs 1500 }
    function Dump($hwnd, [string]$name) { $e = @(Get-StageElements $hwnd 14 3000); $e | Where-Object { $_.Name -or $_.Id } | ForEach-Object { "$($_.Type)`t$($_.Id)`t$($_.Name)`t$($_.Offscreen)" } | Set-Content "$out\$name.txt" -Encoding utf8; $null = Save-StageScreen "$out\$name.png"; $e }
    # The library's Focus taps Alt when another window has the foreground, and that tap opens the window menu, which
    # then eats the next key. So: wait for the foreground to come back by itself, and leave the menu after a forced one.
    $lib = ${function:Send-StageChord}
    function Send-StageChord([IntPtr]$Hwnd, [string]$Chord, [int]$SettleMs = 350) {
        $sw = [Diagnostics.Stopwatch]::StartNew(); while ([FdStage]::Foreground() -ne $Hwnd -and $sw.ElapsedMilliseconds -lt 1500) { Start-Sleep -Milliseconds 50 }
        if ([FdStage]::Foreground() -ne $Hwnd) { $null = [FdStage]::Focus($Hwnd); Start-Sleep -Milliseconds 150; $e = ConvertTo-StageChord 'Esc'; if ($e) { [FdStage]::Chord($e.Mods, $e.Key) }; Start-Sleep -Milliseconds 150; Say "forced the foreground for $Chord" }
        & $lib $Hwnd $Chord $SettleMs
    }
    function Strip-Line($s) { try { $c = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::AutomationIdProperty, 'help:jobs-line'); $x = [Windows.Automation.AutomationElement]::FromHandle($s.Hwnd).FindFirst('Descendants', $c); if ($x) { $x.Current.Name } else { '' } } catch { '' } }
    function Wait-Dialog($s, $known, [int]$ms) { $sw = [Diagnostics.Stopwatch]::StartNew(); while ($sw.ElapsedMilliseconds -lt $ms) { $w = @(Get-StageNewWindows $s $known | Where-Object { [FdStage]::Captioned($_) }); if ($w.Count) { Start-Sleep -Milliseconds 300; return $w }; Start-Sleep -Milliseconds 100 }; @() }
    # F5 on row n of the active panel; button 0 Start, 1 Background, 2 Queue; -F2 presses F2 in the dialog instead
    function Copy-Row($s, [int]$row, [int]$button, [string]$dest = '', [string]$shot = '', [switch]$F2, [string]$queue = 'NAS', [switch]$All) {
        $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id))
        if ($All) { $null = Send-StageChord $s.Hwnd 'Ctrl+A' 300 } else { $null = Send-StageChord $s.Hwnd 'Home' 80; for ($i = 0; $i -lt $row; $i++) { $null = Send-StageChord $s.Hwnd 'Down' 40 } }
        $null = Send-StageChord $s.Hwnd 'F5' 100
        $dlg = @(Wait-Dialog $s $known 5000); if (-not $dlg.Count) { Say 'no copy dialog'; return $false }
        $els = @(Get-StageElements $dlg[0] 12 1500)
        if ($dest) { $null = Set-StageElementValue (@($els | Where-Object Id -eq 'help:destination')[0].Element) $dest }
        if ($shot) { $null = Dump $dlg[0] $shot }
        if ($F2) { $null = Send-StageChord $dlg[0] 'F2' 200 } else {
            $bt = @($els | Where-Object Type -eq 'Button'); $at = [array]::IndexOf(@($bt.Id), 'help:start'); $null = Invoke-StageElement $bt[$at + $button].Element
        }
        if ($F2 -or $button -eq 2) {
            $q = @(Wait-Dialog $s ([IntPtr[]]@($known + $dlg[0])) 4000); if (-not $q.Count) { Say 'no queue prompt'; return $false }
            $bx = @(Get-StageElements $q[0] 8 400 | Where-Object { $_.Type -in 'Edit', 'ComboBox' } | Sort-Object { if ($_.Type -eq 'Edit') { 0 } else { 1 } })
            foreach ($x in $bx) { if (Set-StageElementValue $x.Element $queue) { break } }
            if ($shot) { $null = Dump $q[0] "$shot-queue" }
            $null = Send-StageChord $q[0] 'Enter' 300
        }
        $true
    }
    $key = 'HKCU:\Software\FileDO'; $contWas = (Get-ItemProperty $key -ErrorAction SilentlyContinue).ShellContinueAfterLogon
    Kill-All; Set-StageFileDoPrefs 'en' 'light'; $jobSettings = New-StageSettings "$W\set-$Part" 'total-commander-light'
    try {
        $src = "$data\src"; $null = New-Item -ItemType Directory -Force $src
        if ($Part -in 'ui', 'jobs') { 1..3 | ForEach-Object { New-Big "$src\big$_.bin" $(if ($Part -eq 'ui' -and $_ -eq 2) { $longGb } else { $Gb }) } }
        if ($Part -eq 'many') {
            # check 1: 50 files and folders, one Background job
            $dst = "$data\dst"; $null = New-Item -ItemType Directory -Force $dst; $r = [Random]::new(7); $buf = [byte[]]::new(262144)
            1..40 | ForEach-Object { $f = "$src\folder$_"; $null = New-Item -ItemType Directory $f; 1..75 | ForEach-Object { $r.NextBytes($buf); [IO.File]::WriteAllBytes("$f\$_.bin", $buf) } }
            1..10 | ForEach-Object { New-Big "$src\film$_.bin" $filmGb }
            $s = Start-Cmd $src $dst; $ok = Copy-Row $s 0 1 -All -shot '1-copy-50'; $seen = [Collections.Generic.List[string]]::new(); $slow = 0; $sw = [Diagnostics.Stopwatch]::StartNew(); $shot = $false
            while ($sw.Elapsed.TotalSeconds -lt 180) {
                $l = Strip-Line $s; if ($l -and ($seen.Count -eq 0 -or $seen[$seen.Count - 1] -ne $l)) { $seen.Add($l) }
                $ping = [FdStage]::Ping($s.Hwnd, 2000); if ($ping -lt 0 -or $ping -gt 250) { $slow++ }
                if (-not $shot -and $l -match '[1-9]\d%') { $null = Save-StageScreen "$out\2-one-line.png"; $shot = $true }
                if ($seen.Count -and [IO.Directory]::GetFiles($dst).Count -ge 10 -and (Card-Of 'film1.bin' $dst).state -eq 'done') { break }
                Start-Sleep -Milliseconds 250
            }
            [IO.File]::WriteAllLines("$out\strip-lines.txt", $seen)
            $pct = @($seen | ForEach-Object { if ($_ -match '(\d+)%') { [int]$Matches[1] } }); $back = 0; for ($i = 1; $i -lt $pct.Count; $i++) { if ($pct[$i] -lt $pct[$i - 1]) { $back++ } }
            $left = @($seen | Where-Object { $_ -match '%' -and $_ -match '\d+:\d\d' -and $_ -match '/s' }).Count; $named = @($seen | Where-Object { $_ -match '50' -and $_ -match [regex]::Escape($dst) }).Count
            $fs = @(Get-ChildItem $src -Recurse -File); $good = @($fs | Where-Object { $o = $dst + $_.FullName.Substring($src.Length); (Test-Path $o) -and (Get-Item $o).Length -eq $_.Length -and ($_.Length -gt 1MB -or (Get-FileHash $o).Hash -eq (Get-FileHash $_.FullName).Hash) }).Count
            Judge 'check1-one-line-percent-speed-time-left' ($ok -and $pct.Count -ge 3 -and $back -eq 0 -and $left -ge 2 -and $named -gt 0) "lines=$($seen.Count) percents=$($pct -join ' ') back=$back with speed and time left=$left named=$named e.g. $($seen | Select-Object -Skip 2 -First 1)"
            Judge 'check1-panels-usable' ($slow -eq 0) "answers over 250 ms: $slow"
            Judge 'check1-all-copied' ($good -eq $fs.Count -and $fs.Count -eq 3010) "right=$good/$($fs.Count)"
            Stop-StageCommander $s
        } elseif ($Part -eq 'ui') {
            $dst = "$data\dst"; $null = New-Item -ItemType Directory -Force $dst; Set-Content "$src\note.txt" 'x'
            $s = Start-Cmd $src $dst; Say "commander window=$($s.Hwnd) in $($s.StartMs) ms"
            $null = Copy-Row $s 1 1 -shot '1-copy-dialog'; $null = Copy-Row $s 2 1; $null = Copy-Row $s 3 0
            $okLine = Wait-For { (Card-Of 'big3.bin' $dst).state -eq 'running' } 25
            $st = { param($n) (Card-Of "big$n.bin" $dst).state }; $wins = @(Get-Process filedo_win -ErrorAction SilentlyContinue); $over = @($wins | ForEach-Object { [FdStage]::WindowsOf($_.Id) } | Where-Object { [FdStage]::Captioned($_) } | ForEach-Object { [FdStage]::Title($_) })
            Judge 'check2-tray-stays-in-the-tray' ($wins.Count -eq 1 -and -not $over.Count) "tray programs=$($wins.Count) windows on the screen: $($over -join ', ')"
            $a = & $st 1; $b = & $st 2; $c = & $st 3
            Judge 'check2-line-per-disk' ($a -eq 'running' -and $b -eq 'queued' -and $c -eq 'running') "Background 1=$a, Background 2=$b, Start 3=$c"
            # F8 on that disk meanwhile
            $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id)); $null = Send-StageChord $s.Hwnd 'Home' 80; 1..4 | ForEach-Object { $null = Send-StageChord $s.Hwnd 'Down' 40 }; $null = Send-StageChord $s.Hwnd 'F8' 200
            $q = @(Wait-Dialog $s $known 1200); if ($q.Count) { $null = Send-StageChord $q[0] 'Enter' 100 }
            $gone = Wait-For { -not (Test-Path "$src\note.txt") } 6; $a2 = & $st 1
            # the disk is still busy: with a job of the line, or with the one started beside it
            $b2 = & $st 2; $c2 = & $st 3
            Judge 'check2-delete-at-once' ($gone -and 'running' -in $a2, $b2, $c2) "note.txt gone=$gone while job 1=$a2 job 2=$b2 job 3=$c2"
            $e = Dump $s.Hwnd '2-strip-running'; $rows = @($e | Where-Object { $_.Name -match 'big\d|%' -and $_.Type -in 'Text', 'ListItem', 'Custom', 'Button', 'DataItem' } | ForEach-Object Name | Select-Object -Unique); Say "strip/rows: $($rows -join ' || ')"
            # check 3: close, keep, reopen
            $known = @($s.Hwnd); [FdStage]::Close($s.Hwnd); Start-Sleep -Milliseconds 900; $q = @(Wait-Dialog $s $known 5000); $null = Save-StageScreen "$out\3-after-close.png"; Say "windows after the close: $(@([FdStage]::WindowsOf($s.Process.Id) | ForEach-Object { "$_ '$([FdStage]::Title($_))' captioned=$([FdStage]::Captioned($_))" }) -join ' | ')"
            if ($q.Count) { $e = Dump $q[0] '3-close-question'; $keep = @($e | Where-Object { $_.Type -eq 'Button' -and $_.Name -match 'Keep them' })[0]; Say "question: $(@($e | Where-Object Type -eq 'Text' | ForEach-Object Name) -join ' / ')"; $null = Invoke-StageElement $keep.Element }
            $closed = $s.Process.WaitForExit(6000); $a3 = & $st 1; $b3 = & $st 2; $tray = @(Get-Process filedo_win -ErrorAction SilentlyContinue).Count
            Judge 'check3-close-keeps' ($q.Count -gt 0 -and $closed -and $tray -gt 0 -and ($a3 -eq 'running' -or $b3 -in 'running', 'queued')) "asked=$($q.Count -gt 0) closed=$closed tray=$tray job1=$a3 job2=$b3"
            $s = Start-Cmd $src $dst; $null = Wait-For { @(@(Get-StageElements $s.Hwnd 14 3000) | Where-Object Id -eq 'help:jobs-line').Count } 8
            $e = Dump $s.Hwnd '4-reopened'; $rows = @($e | Where-Object { $_.Id -eq 'help:jobs-line' -or $_.Name -match '^.*big\d.*(running|waiting|done|%)' } | ForEach-Object Name | Select-Object -Unique)
            Judge 'check3-reopened-shows' ($rows.Count -gt 0 -and ($rows -join ' ') -notmatch 'auto-copy' -and ($rows -join ' ') -match [regex]::Escape($dst)) "jobs after the look: $(@(1..3 | ForEach-Object { & $st $_ }) -join ', '); lines: $($rows -join ' || ')"
            $all = Wait-For { @(1..3 | Where-Object { (& $st $_) -eq 'done' }).Count -eq 3 } 120
            $same = @(1..3 | Where-Object { Same-Big "$src\big$_.bin" "$dst\big$_.bin" }).Count
            Judge 'check2-all-finished' ($all -and $same -eq 3) "ended=$all right=$same/3"
            Stop-StageCommander $s
        } elseif ($Part -eq 'lists') {
            # check 6: clashes
            $cs = "$data\csrc"; $cd = "$data\cdst"; $null = New-Item -ItemType Directory -Force $cs, $cd; 'a', 'b', 'c', 'd', 'e' | ForEach-Object { Set-Content "$cs\$_.txt" "new $_" }; 'b', 'd' | ForEach-Object { Set-Content "$cd\$_.txt" "older text of $_" }
            $s = Start-Cmd $cs $cd; $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id)); $null = Copy-Row $s 0 0 -All
            $copied = Wait-For { (Test-Path "$cd\a.txt") -and (Test-Path "$cd\c.txt") -and (Test-Path "$cd\e.txt") } 15; Start-Sleep 3
            $kept = (Get-Content "$cd\b.txt") -match 'older' -and (Get-Content "$cd\d.txt") -match 'older'
            $e = Dump $s.Hwnd '5-after-clash'; $lb = @($e | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^List' })[0]; if ($lb) { $null = Invoke-StageElement $lb.Element }; $extra = @(Wait-Dialog $s $known 4000); $offer = @($e | Where-Object { $_.Name -match 'clash|already|exist' } | ForEach-Object { "$($_.Type): $($_.Name)" } | Select-Object -Unique)
            if ($extra.Count) { $x = Dump $extra[0] '5b-clash-window'; $offer += @($x | Where-Object Name | ForEach-Object Name | Select-Object -First 30) }
            Judge 'check6-rest-copied-clashes-listed' ($copied -and $kept -and $extra.Count -gt 0 -and ($offer -join ' ') -match 'b\.txt' -and ($offer -join ' ') -match 'd\.txt') "rest copied=$copied clashing kept=$kept windows=$($extra.Count) offer: $($offer -join ' || ')"
            # the clash list settles: "replace" for all, one more job, the old copies go to the Recycle Bin
            if ($extra.Count) {
                $all = @($x | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^Replace' })[0]; if ($all) { $null = Invoke-StageElement $all.Element }; Start-Sleep -Milliseconds 300
                $null = Save-StageScreen "$out\5c-replace-all.png"; $go = @($x | Where-Object { $_.Type -eq 'Button' -and $_.Name -eq 'Run' })[0]; if ($go) { $null = Invoke-StageElement $go.Element }
                $new = Wait-For { (Get-Content "$cd\b.txt" -ErrorAction SilentlyContinue) -eq 'new b' -and (Get-Content "$cd\d.txt" -ErrorAction SilentlyContinue) -eq 'new d' } 15; Start-Sleep -Milliseconds 800; $undo = & $cli undo list 2>$null | Select-Object -Last 4
                Judge 'check6-settled-from-the-list' ($new -and (Strip-Line $s) -notmatch '--items-from') "replaced after Replace for all and Run=$new; strip: $(Strip-Line $s); undo: $($undo -join ' / ')"
            }
            # check 6, second half: one file cannot be read; "retry the failed items only" runs just that one
            $fs1 = "$data\fsrc"; $fd = "$data\fdst"; $null = New-Item -ItemType Directory -Force $fs1, $fd; 'p', 'q', 'r' | ForEach-Object { Set-Content "$fs1\$_.txt" "text $_" }
            Stop-StageCommander $s; $s = Start-Cmd $fs1 $fd; $lock = icacls "$fs1\q.txt" /deny "$($env:USERNAME):(R)"; $null = Copy-Row $s 0 0 -All
            $two = Wait-For { (Card-Of 'q.txt' $fd).state -eq 'done' } 20; $null = icacls "$fs1\q.txt" /remove:d $env:USERNAME; $before = @(Get-ChildItem $fd -File | ForEach-Object Name) -join ','; Set-Content "$fd\p.txt" 'edited after the run'; Start-Sleep 2
            $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id)); $null = Send-StageChord $s.Hwnd 'Ctrl+J' 300; $null = Send-StageChord $s.Hwnd 'Enter' 300; $jd = @(Wait-Dialog $s $known 4000)
            $je = if ($jd.Count) { Dump $jd[0] '8-job-details' } else { $null = Save-StageScreen "$out\8-no-details.png"; @() }; $rb = @($je | Where-Object { $_.Type -eq 'Button' -and $_.Name -match '^Retry' })[0]; if ($rb) { $null = Invoke-StageElement $rb.Element }
            $again = Wait-For { Test-Path "$fd\q.txt" } 15; Start-Sleep 1
            Judge 'check6-retry-failed-only' ($two -and $before -eq 'p.txt,r.txt' -and $again -and (Get-Content "$fd\p.txt") -eq 'edited after the run') "first run left: $before; details window=$($jd.Count) retry button='$($rb.Name)'; q.txt after the retry=$again; p.txt='$(Get-Content "$fd\p.txt")'"
            foreach ($h in $jd) { [FdStage]::Close($h) }; Start-Sleep -Milliseconds 500
            # check 9: F5 then F2
            $qd = "$data\qdst"; $null = New-Item -ItemType Directory -Force $qd; Stop-StageCommander $s; $qStart = Get-Date; $s2 = Start-Cmd $cs $cd; $ok = Copy-Row $s2 1 0 -dest $qd -F2 -shot '6-f2'
            $done = Wait-For { @(Get-ChildItem $qd -File).Count -gt 0 } 15; $list = & $cli job list --json 2>$null | Out-String; [IO.File]::WriteAllText("$out\job-list.json", $list)
            # the host names the place in the job's report; the run rewrites the card without it when it starts
            $queuedNas = 0
            $null = Wait-For { $script:NasReports = @(Get-ChildItem "$env:LOCALAPPDATA\FileDO\reports" -Filter '*-job.txt' -ErrorAction SilentlyContinue | Where-Object { $_.LastWriteTime -gt $qStart } | ForEach-Object { Get-Content $_ -Raw } | Where-Object { $_ -match [regex]::Escape($qd) -and $_ -match 'In the queue NAS' }).Count; $script:NasReports -gt 0 } 10
            $queuedNas = $script:NasReports
            Judge 'check9-f2-queue' ($ok -and $done -and $queuedNas -gt 0) "prompt=$ok copied=$done the host took it into the queue NAS=$($queuedNas -gt 0)"
            Stop-StageCommander $s2
        } elseif ($Part -eq 'tools') {
            if (-not ('FdStageInput' -as [type])) {
                Add-Type -TypeDefinition @'
using System.Runtime.InteropServices;
public static class FdStageInput {
    [DllImport("user32.dll")] static extern short VkKeyScanW(char ch);
    public static int[] KeyOf(char ch) {
        short v = VkKeyScanW(ch);
        if (v == -1) return new int[0];
        return new[] { (v >> 8) & 0xFF, v & 0xFF };
    }
}
'@
            }
            function Send-StageAscii([IntPtr]$hwnd, [string]$text) {
                $null = [FdStage]::Focus($hwnd)
                Start-Sleep -Milliseconds 120
                foreach ($ch in $text.ToCharArray()) {
                    $kv = [FdStageInput]::KeyOf($ch)
                    if ($kv.Count -ne 2) { continue }
                    $mods = [Collections.Generic.List[byte]]::new()
                    if ($kv[0] -band 1) { $mods.Add(0x10) }
                    if ($kv[0] -band 2) { $mods.Add(0x11) }
                    if ($kv[0] -band 4) { $mods.Add(0x12) }
                    [FdStage]::Chord([byte[]]$mods.ToArray(), [byte]$kv[1])
                    Start-Sleep -Milliseconds 25
                }
            }
            function Find-PopupMenuItem([int]$processId, [IntPtr[]]$known, [string]$pattern, $parentItem = $null) {
                if ($null -ne $parentItem) {
                    foreach ($ch in @(Get-StageChildren $parentItem 'MenuItem')) {
                        $clean = ([string]$ch.Current.Name) -replace '_', ''
                        if ($clean -match $pattern) { return [pscustomobject]@{ Name = $ch.Current.Name; Element = $ch } }
                    }
                }
                $wins = @([FdStage]::TopWindows() | Where-Object { $known -notcontains $_ -and [FdStage]::ProcessOf($_) -eq $processId -and [FdStage]::ClassOf($_) -ne '#32768' })
                foreach ($wh in $wins) {
                    foreach ($el in @(Get-StageElements $wh 8 800)) {
                        $clean = ([string]$el.Name) -replace '_', ''
                        if ($el.Type -eq 'MenuItem' -and $clean -match $pattern) { return $el }
                    }
                }
                return $null
            }
            function Find-SetElement([IntPtr]$wh, [string]$pattern, [string[]]$types = @()) {
                foreach ($el in @(Get-StageElements $wh 14 3000)) {
                    if ($types.Count -and $el.Type -notin $types) { continue }
                    $clean = ([string]$el.Name) -replace '_', ''
                    if ($clean -match $pattern) { return $el }
                }
                return $null
            }
            function Activate-SetElement($el) {
                if (-not $el) { return $false }
                try { $el.Element.GetCurrentPattern([Windows.Automation.SelectionItemPattern]::Pattern).Select(); return $true } catch {}
                if (Invoke-StageElement $el.Element) { return $true }
                if (Expand-StageElement $el.Element) { return $true }
                if ($el.W -gt 0 -and $el.H -gt 0) {
                    [FdStage]::Click([int]($el.X + $el.W / 2), [int]($el.Y + $el.H / 2), $false, 40)
                    return $true
                }
                return $false
            }
            $lockedPath = ''
            $helpWinsToClose = [Collections.Generic.List[IntPtr]]::new()
            $s = $null
            try {
                # Row 1 (check 8): secure a file from its right-click menu
                $secSrc = "$data\sec-src"; $dst = "$data\dst"; $null = New-Item -ItemType Directory -Force $secSrc, $dst
                Set-Content -LiteralPath "$secSrc\note.txt" -Value 'stage synthetic content'
                $fdsecPath = "$secSrc\note.fd-sec"
                $pw = 'StgWalk7429'
                $s = Start-Cmd $secSrc $dst
                $beforeMenu = [IntPtr[]]@([FdStage]::TopWindows())
                $null = Send-StageChord $s.Hwnd 'Home' 80
                $null = Send-StageChord $s.Hwnd 'Down' 80
                $null = Send-StageChord $s.Hwnd 'Shift+F10' 900
                $toolsItem = Find-PopupMenuItem $s.Process.Id $beforeMenu '^Tools$'
                $menuInvoked = $false
                if ($toolsItem) {
                    $null = Expand-StageElement $toolsItem.Element
                    Start-Sleep -Milliseconds 400
                    $secItem = Find-PopupMenuItem $s.Process.Id $beforeMenu 'Protect with a password' $toolsItem.Element
                    if ($secItem) { $menuInvoked = Invoke-StageElement $secItem.Element }
                }
                $null = Save-StageScreen "$out\1-secure-menu.png"
                if (-not $menuInvoked) { $null = Send-StageChord $s.Hwnd 'Esc' 200; $null = Send-StageChord $s.Hwnd 'Esc' 200 }
                # Commander asks for the new password twice in its own window, then one job on the strip protects the file (FILEDO-1065)
                $askedPw = 0; $stripLines = [Collections.Generic.List[string]]::new()
                if ($menuInvoked) {
                    foreach ($ask in 1, 2) {
                        $pd = @(Wait-Dialog $s ([IntPtr[]]@($beforeMenu)) 5000); if (-not $pd.Count) { Say "password window $ask did not open"; break }
                        $pe = Dump $pd[0] "1-secure-password-$ask"
                        $box = @($pe | Where-Object { $_.Type -eq 'Edit' })[0]
                        if (-not $box -or -not (Set-StageElementValue $box.Element $pw)) { Send-StageAscii $pd[0] $pw }
                        Start-Sleep -Milliseconds 200
                        $go = @($pe | Where-Object { $_.Type -eq 'Button' -and $_.Name -eq 'Protect' })[0]
                        if ($go -and (Invoke-StageElement $go.Element)) { $askedPw++ }
                        $null = Wait-For { [FdStage]::TopWindows() -notcontains $pd[0] } 5
                    }
                }
                # the finished line stays on the strip for 15 s
                $null = Wait-For { $l = Strip-Line $s; if ($l -and ($stripLines.Count -eq 0 -or $stripLines[$stripLines.Count - 1] -ne $l)) { $stripLines.Add($l) }; $l -match 'note\.txt' -and $l -match '\bdone\b|stopped' } 15
                $null = Save-StageScreen "$out\1-secure-strip.png"
                $fdsecExists = (Test-Path -LiteralPath $fdsecPath) -and (Test-Path -LiteralPath "$secSrc\note.txt")
                $stripResult = @($stripLines | Where-Object { $_ -match '^Protecting note\.txt' -and $_ -match '\bdone\b' -and $_ -notmatch 'problems' }).Count -gt 0
                $secEntry = @(); try { $secEntry = @((& $cli hist 20 --json 2>$null | Out-String | ConvertFrom-Json).data.entries | Where-Object { $_.command -eq 'secure' } | Select-Object -Last 1) } catch {}
                $secOrigin = if ($secEntry.Count) { [string]$secEntry[0].origin } else { 'no history line' }
                $pwLeaked = [Collections.Generic.List[string]]::new()
                foreach ($scanRoot in @($env:FILEDO_STATE_DIR, "$env:LOCALAPPDATA\FileDO", "$W\runs-$Part")) {
                    if (-not (Test-Path -LiteralPath $scanRoot)) { continue }
                    foreach ($f in @(Get-ChildItem -LiteralPath $scanRoot -Recurse -File -ErrorAction SilentlyContinue | Where-Object { $_.Length -le 4MB })) {
                        try {
                            $txt = [IO.File]::ReadAllText($f.FullName)
                            if ($txt.IndexOf($pw, [StringComparison]::OrdinalIgnoreCase) -ge 0) { $pwLeaked.Add($f.Name) }
                        } catch {}
                    }
                }
                $histScan = (& $cli hist 20 --json 2>$null | Out-String) + "`n" + (& $cli hist 20 2>$null | Out-String)
                if ($histScan.IndexOf($pw, [StringComparison]::OrdinalIgnoreCase) -ge 0) { $pwLeaked.Add('filedo-hist') }
                $noPwLeak = ($pwLeaked.Count -eq 0)
                Judge 'check8-secure-from-menu' ($menuInvoked -and $askedPw -eq 2 -and $fdsecExists -and $stripResult -and $secOrigin -eq 'owner' -and $noPwLeak) "menu=$menuInvoked passwordWindows=$askedPw container and source=$fdsecExists stripResult=$stripResult strip='$($stripLines -join ' || ')' historySays=$secOrigin noPwLeak=$noPwLeak leakedIn=$($pwLeaked -join ',')"

                # Row 2 (check 8): check a flash card from the drive bar's right-click menu (removable drives only)
                $sysDrive = if ($env:SystemDrive) { $env:SystemDrive.TrimEnd('\') } else { 'C:' }
                $remDrives = @([IO.DriveInfo]::GetDrives() | Where-Object { $_.DriveType -eq [IO.DriveType]::Removable -and $_.IsReady -and -not [string]::Equals($_.Name.TrimEnd('\'), $sysDrive, 'OrdinalIgnoreCase') })
                if (-not $remDrives.Count) {
                    Add-StageResult -Id 'jobs:check8-drive-test-removable' -Status BLOCKED -Detail 'no ready removable drive on stage (Commander offers DriveTool on DriveType.Removable only; requires Device check with a real flash card)'
                } else {
                    $drv = $remDrives[0]
                    $drvRoot = $drv.Name
                    $drvLetter = $drvRoot.Substring(0, 2)
                    $drvBtn = @(Get-StageElements $s.Hwnd 10 3000 | Where-Object { $_.Type -eq 'Button' -and $_.Name -match "^$([regex]::Escape($drvLetter))" } | Select-Object -First 1)
                    $drvClicked = $false
                    if ($drvBtn.Count -and $drvBtn[0].W -gt 0 -and $drvBtn[0].H -gt 0) {
                        $beforeDrv = [IntPtr[]]@([FdStage]::TopWindows())
                        [FdStage]::Click([int]($drvBtn[0].X + $drvBtn[0].W / 2), [int]($drvBtn[0].Y + $drvBtn[0].H / 2), $true, 50)
                        Start-Sleep -Milliseconds 500
                        $testItem = Find-PopupMenuItem $s.Process.Id $beforeDrv 'Check the real size of the drive'
                        if ($testItem) { $drvClicked = Invoke-StageElement $testItem.Element }
                    }
                    # a script block assigns in its own scope, so the card is read again after the wait
                    $readDrvCard = { @(Get-ChildItem "$env:FILEDO_STATE_DIR\run-cards" -Filter *.json -ErrorAction SilentlyContinue | ForEach-Object { try { Get-Content $_ -Raw | ConvertFrom-Json } catch {} } | Where-Object { $_.verb -eq 'test' -and ($_.args -join ' ') -match [regex]::Escape($drvRoot.TrimEnd('\')) } | Select-Object -Last 1)[0] }
                    $null = Wait-For { (& $readDrvCard).state -eq 'done' } 180
                    $drvCard = & $readDrvCard
                    $drvVerdict = if ($drvCard -and $drvCard.verdict) { [string]$drvCard.verdict } else { '' }
                    Judge 'check8-drive-test-removable' ($drvClicked -and $null -ne $drvCard -and $drvCard.state -eq 'done' -and $drvVerdict -ne '') "drive=$drvRoot clicked=$drvClicked state=$(if ($drvCard) { $drvCard.state } else { 'none' }) verdict='$drvVerdict'"
                }

                # Row 3 (check 8): copy in Commander, then FileDO copy from a script, then Ctrl+Z in Commander
                Stop-StageCommander $s; $s = $null
                $uSrc = "$data\undo-src"; $uDst = "$data\undo-dst"; $null = New-Item -ItemType Directory -Force $uSrc, $uDst
                Set-Content -LiteralPath "$uSrc\owner.txt" -Value 'from owner'
                Set-Content -LiteralPath "$uSrc\script.txt" -Value 'from script'
                $s = Start-Cmd $uSrc $uDst
                $copiedCmd = Copy-Row $s 1 0 -dest $uDst -shot '3-owner-copy'
                $ownerDone = Wait-For { (Test-Path -LiteralPath "$uDst\owner.txt") -and ((Card-Of 'owner.txt' $uDst).state -eq 'done') } 25
                $origWas = $env:FILEDO_ORIGIN
                $scriptExit = -1
                try {
                    $env:FILEDO_ORIGIN = 'script'
                    $null = & $cli copy "$uSrc\script.txt" "$uDst\script.txt" --json 2>&1
                    $scriptExit = $LASTEXITCODE
                } finally {
                    if ($null -eq $origWas) { Remove-Item Env:FILEDO_ORIGIN -ErrorAction SilentlyContinue } else { $env:FILEDO_ORIGIN = $origWas }
                }
                Start-Sleep -Milliseconds 500
                $histJsonRaw = & $cli hist 10 --json 2>$null | Out-String
                $histPlain = & $cli hist 10 2>$null | Out-String
                [IO.File]::WriteAllText("$out\hist-check8.json", $histJsonRaw)
                [IO.File]::WriteAllText("$out\hist-check8.txt", $histPlain)
                $entries = @()
                try { $hj = $histJsonRaw | ConvertFrom-Json; $entries = @($hj.data.entries) } catch {}
                $ownerEntry = @($entries | Where-Object {
                    $_.origin -eq 'owner' -and ($_.command -match 'copy' -or $_.operation -match 'copy') -and
                    -not (($_.target -match 'script\.txt') -or ($_.fullCommand -match 'script\.txt'))
                } | Select-Object -Last 1)
                $scriptEntry = @($entries | Where-Object {
                    $_.origin -eq 'script' -and ($_.target -match 'script\.txt' -or $_.fullCommand -match 'script\.txt' -or ($_.parameters.args -join ' ') -match 'script\.txt')
                } | Select-Object -Last 1)
                $histJsonOwner = ($ownerEntry.Count -gt 0)
                $histJsonScript = ($scriptEntry.Count -gt 0)
                $histTextOwner = ($histPlain -match '\bowner\b')
                $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id))
                $null = Send-StageChord $s.Hwnd 'Ctrl+Z' 400
                $ud = @(Wait-Dialog $s $known 5000)
                $ub = @()
                if ($ud.Count) {
                    $ue = Dump $ud[0] '3-undo-confirm'
                    $ub = @($ue | Where-Object { $_.Type -eq 'Button' -and $_.Name -eq 'Undo' } | Select-Object -First 1)
                    if ($ub.Count) { $null = Invoke-StageElement $ub[0].Element }
                }
                $ownerGone = Wait-For { -not (Test-Path -LiteralPath "$uDst\owner.txt") } 20
                Start-Sleep -Milliseconds 800
                $scriptStays = Test-Path -LiteralPath "$uDst\script.txt"
                Judge 'check8-undo-owner-vs-script' ($copiedCmd -and $ownerDone -and $scriptExit -eq 0 -and $ownerGone -and $scriptStays -and $histJsonOwner -and $histJsonScript -and $histTextOwner) "copied=$copiedCmd ownerDone=$ownerDone scriptExit=$scriptExit ownerGone=$ownerGone scriptStays=$scriptStays histJsonOwner=$histJsonOwner histJsonScript=$histJsonScript histTextOwner=$histTextOwner undoDlg=$($ud.Count) undoBtn='$($ub.Name)'"

                # Row 4 (check 9): Settings > Operations pages and Settings search
                $known = [IntPtr[]]@([FdStage]::WindowsOf($s.Process.Id))
                $cfgTop = Find-SetElement $s.Hwnd '^Configuration$' @('MenuItem')
                $cfgOpened = $false
                if ($cfgTop) {
                    $null = Expand-StageElement $cfgTop.Element
                    Start-Sleep -Milliseconds 400
                    $setMi = Find-PopupMenuItem $s.Process.Id $known '^Settings\.\.' $cfgTop.Element
                    if ($setMi) { $cfgOpened = Invoke-StageElement $setMi.Element }
                }
                $setWins = @(Wait-Dialog $s $known 6000)
                $okJobs = $false; $okClose = $false; $okHist = $false; $okSearch = $false
                $searchDetail = @()
                if ($setWins.Count) {
                    $sw0 = $setWins[0]
                    $null = Dump $sw0 '4-settings-open'
                    $pageSpecs = @(
                        @{ Name = 'Jobs and queues'; Shot = '4a-settings-jobs-queues'; Want = @('Background jobs wait for their disk', 'When files already exist', 'The rule', 'Add a queue..') },
                        @{ Name = 'When Commander closes'; Shot = '4b-settings-when-closes'; Want = @('Closing Commander with jobs running or waiting', 'Continue waiting jobs after I log in', 'Show a notice', 'Play a sound') },
                        @{ Name = 'History and undo'; Shot = '4c-settings-history-undo'; Want = @('Lines of history FileDO keeps', 'Show all FileDO runs in the undo list') }
                    )
                    $pageResults = @{}
                    foreach ($ps in $pageSpecs) {
                        $node = Find-SetElement $sw0 "^$([regex]::Escape($ps.Name))$" @('TreeItem', 'ListItem', 'Button', 'TabItem', 'Text')
                        if (-not $node) {
                            $ops = Find-SetElement $sw0 '^Operations$' @('TreeItem', 'ListItem', 'Button', 'Group', 'Text')
                            if ($ops) { $null = Activate-SetElement $ops; Start-Sleep -Milliseconds 300 }
                            $node = Find-SetElement $sw0 "^$([regex]::Escape($ps.Name))$" @('TreeItem', 'ListItem', 'Button', 'TabItem', 'Text')
                        }
                        $hit = $false
                        if ($node) {
                            $null = Activate-SetElement $node
                            Start-Sleep -Milliseconds 450
                            $pEls = Dump $sw0 $ps.Shot
                            $names = @($pEls | ForEach-Object { [string]$_.Name })
                            $missing = @($ps.Want | Where-Object { $w0 = $_; -not (@($names | Where-Object { $_.IndexOf($w0, [StringComparison]::OrdinalIgnoreCase) -ge 0 }).Count) })
                            $hit = ($missing.Count -eq 0)
                            if (-not $hit) { Say "settings '$($ps.Name)' missing: $($missing -join '; ')" }
                        } else { Say "settings page '$($ps.Name)' not found in rail" }
                        $pageResults[$ps.Name] = $hit
                    }
                    $okJobs = [bool]$pageResults['Jobs and queues']
                    $okClose = [bool]$pageResults['When Commander closes']
                    $okHist = [bool]$pageResults['History and undo']
                    $edits = @(Get-StageElements $sw0 14 3000 | Where-Object { $_.Type -eq 'Edit' })
                    $searchBox = @($edits | Where-Object { $_.Name -match 'search|find' -or $_.Id -match 'search' -or $_.Help -match 'search' } | Select-Object -First 1)
                    if (-not $searchBox.Count) { $searchBox = @($edits | Sort-Object Y | Select-Object -First 1) }
                    if ($searchBox.Count) {
                        $sb = $searchBox[0]
                        $queries = @(
                            @{ Q = 'Queue'; Want = 'Add a queue..' },
                            @{ Q = 'Closing Commander'; Want = 'Closing Commander with jobs running or waiting' },
                            @{ Q = 'Lines of history'; Want = 'Lines of history FileDO keeps' }
                        )
                        $sOk = 0
                        foreach ($q in $queries) {
                            if (-not (Set-StageElementValue $sb.Element $q.Q)) {
                                [FdStage]::Click([int]($sb.X + $sb.W / 2), [int]($sb.Y + $sb.H / 2), $false, 40)
                                $null = Send-StageChord $sw0 'Ctrl+A' 100
                                Send-StageAscii $sw0 $q.Q
                            }
                            Start-Sleep -Milliseconds 500
                            $sEls = @(Get-StageElements $sw0 14 3000)
                            $found = @($sEls | Where-Object { ([string]$_.Name).IndexOf($q.Want, [StringComparison]::OrdinalIgnoreCase) -ge 0 }).Count -gt 0
                            if ($found) { $sOk++ }
                            $searchDetail += "$($q.Q)=$found"
                        }
                        $null = Dump $sw0 '4d-settings-search'
                        $null = Set-StageElementValue $sb.Element ''
                        $okSearch = ($sOk -eq $queries.Count)
                    } else { $searchDetail += 'no-search-box' }
                    [FdStage]::Close($sw0)
                    Start-Sleep -Milliseconds 400
                }
                Judge 'check9-settings-operations' ($cfgOpened -and $setWins.Count -gt 0 -and $okJobs -and $okClose -and $okHist -and $okSearch) "opened=$($setWins.Count -gt 0) jobs=$okJobs close=$okClose history=$okHist search=$okSearch ($($searchDetail -join ','))"

                # Row 5 (check 9): F1 on the jobs strip opens commander-jobs-strip
                # Always run a quick copy with one unreadable file so the line stays in Problems state (never expires after DoneLingers).
                $f5Src = "$data\strip-src"; $f5Dst = "$data\strip-dst"; $null = New-Item -ItemType Directory -Force $f5Src, $f5Dst
                Set-Content -LiteralPath "$f5Src\ok.txt" -Value 'ok'
                $lockedPath = "$f5Src\locked.txt"
                Set-Content -LiteralPath $lockedPath -Value 'locked'
                $null = icacls $lockedPath /deny "$($env:USERNAME):(R)"
                Stop-StageCommander $s; $s = $null
                $s = Start-Cmd $f5Src $f5Dst
                $null = Copy-Row $s 0 0 -All
                $null = Wait-For { -not [string]::IsNullOrWhiteSpace((Strip-Line $s)) } 20
                $stripText = Strip-Line $s
                $stripReady = -not [string]::IsNullOrWhiteSpace($stripText)
                $helpOpened = $false; $helpDetail = 'strip empty'
                if ($stripReady) {
                    $beforeHelpWins = [IntPtr[]]@([FdStage]::TopWindows())
                    $beforeHelpPids = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | ForEach-Object { [int]$_.ProcessId })
                    $null = Send-StageChord $s.Hwnd 'Ctrl+J' 350
                    $null = Send-StageChord $s.Hwnd 'F1' 300
                    $sw = [Diagnostics.Stopwatch]::StartNew()
                    while ($sw.Elapsed.TotalSeconds -lt 8 -and -not $helpOpened) {
                        $newWins = @([FdStage]::TopWindows() | Where-Object { $beforeHelpWins -notcontains $_ })
                        foreach ($hw in $newWins) {
                            $ht = [FdStage]::Title($hw)
                            if ($ht -match 'Help - Jobs strip|commander-jobs-strip') {
                                $helpOpened = $true; $helpDetail = "window='$ht'"
                                $helpWinsToClose.Add($hw)
                                break
                            }
                        }
                        if (-not $helpOpened) {
                            $hitProc = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
                                [int]$_.ProcessId -ne $s.Process.Id -and $beforeHelpPids -notcontains [int]$_.ProcessId -and $_.CommandLine -match 'commander-jobs-strip'
                            } | Select-Object -First 1)
                            if ($hitProc.Count) { $helpOpened = $true; $helpDetail = "proc=$($hitProc[0].Name)" }
                        }
                        if (-not $helpOpened) {
                            foreach ($hw in [FdStage]::TopWindows()) {
                                if ([FdStage]::ProcessOf($hw) -eq $s.Process.Id) { continue }
                                $ht = [FdStage]::Title($hw)
                                if ($ht -match 'Help - Jobs strip|commander-jobs-strip') {
                                    $helpOpened = $true; $helpDetail = "existing-window='$ht'"
                                    break
                                }
                            }
                        }
                        if (-not $helpOpened) { Start-Sleep -Milliseconds 250 }
                    }
                    $null = Save-StageScreen "$out\5-f1-jobs-strip.png"
                }
                Judge 'check9-f1-jobs-strip' ($stripReady -and $helpOpened) "stripReady=$stripReady stripLine='$stripText' helpOpened=$helpOpened $helpDetail"
            } finally {
                if ($lockedPath -and (Test-Path -LiteralPath $lockedPath)) { $null = icacls $lockedPath /remove:d $env:USERNAME 2>$null }
                foreach ($hw in $helpWinsToClose) { [FdStage]::Close($hw) }
                if ($s) { Stop-StageCommander $s }
            }
        } else {
            $dst = "$data\dst"; $null = New-Item -ItemType Directory -Force $dst
            Set-ItemProperty $key ShellContinueAfterLogon 0 -Type DWord
            $s = Start-Cmd $src $dst; $null = Copy-Row $s 1 1; $null = Copy-Row $s 2 1; $null = Copy-Row $s 3 1
            $null = Wait-For { (Job-Of 'big1.bin' $dst).state -eq 'running' } 6; Start-Sleep -Milliseconds 1200
            # check 7: what setup does to a running copy
            $sw = [Diagnostics.Stopwatch]::StartNew(); $p = Start-Process $win '--safe-exit --wait 45' -PassThru -Wait; $left = @(Get-Process filedo_win, filedo -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$binDir\*" } | ForEach-Object Name)
            $j1 = Job-Of 'big1.bin' $dst; $j2 = Job-Of 'big2.bin' $dst; $whole = (Test-Path "$dst\big1.bin") -and -not (Same-Big "$src\big1.bin" "$dst\big1.bin")
            Judge 'check7-safe-exit' ($p.ExitCode -eq 0 -and -not $left.Count -and $j1.state -in 'stopped', 'waiting' -and $j2.state -eq 'waiting') "exit=$($p.ExitCode) in $([int]$sw.Elapsed.TotalMilliseconds) ms, left running: '$($left -join ',')', job1=$($j1.state) job2=$($j2.state), unfinished file under the final name=$whole, in dst: $(@(Get-ChildItem $dst -Force | ForEach-Object { "$($_.Name)=$([Math]::Round($_.Length/1GB,2))GB" }) -join ' ')"
            # setting off: nothing starts by itself
            $t = Start-Process $win '--startup --tray' -PassThru; Start-Sleep 6; $run = @(Get-Process filedo -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$binDir\*" }).Count
            Judge 'check4-off-nothing-starts' ($run -eq 0 -and (Queue-Jobs).Count -eq 3) "runs=$run kept jobs=$((Queue-Jobs).Count): $(@(Queue-Jobs | ForEach-Object { $_.state }) -join ',')"
            Kill-All; Set-ItemProperty $key ShellContinueAfterLogon 1 -Type DWord
            # setting on: the stopped copy continues, the others follow
            $t = Start-Process $win '--startup --tray' -PassThru; $null = Wait-For { (Job-Of 'big1.bin' $dst).state -eq 'running' } 8; $j1 = Job-Of 'big1.bin' $dst; $j2 = Job-Of 'big2.bin' $dst
            Judge 'check4-on-continues' ($j1.state -eq 'running' -and $j1.args -contains '--resume' -and $j2.state -eq 'waiting') "job1=$($j1.state) resume=$($j1.args -contains '--resume') job2=$($j2.state)"
            # cut off hard, as a logoff does, then the next logon
            $null = Wait-For { (Job-Of 'big2.bin' $dst).state -eq 'running' } 60; Start-Sleep -Milliseconds 1000; $before = @(Queue-Jobs | ForEach-Object state) -join ','; Kill-All
            $t = Start-Process $win '--startup --tray' -PassThru; $end = Wait-For { -not (Queue-Jobs).Count -and @(Get-Process filedo -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$binDir\*" }).Count -eq 0 } 120
            $same = @(1..3 | Where-Object { Same-Big "$src\big$_.bin" "$dst\big$_.bin" }).Count; $names = @(Get-ChildItem $dst -Force | ForEach-Object Name) -join ','
            Judge 'check4-cut-off-continues' ($end -and $same -eq 3) "at the cut: $before; ended=$end right=$same/3 dst: $names"
            [IO.File]::WriteAllText("$out\job-list.json", (& $cli job list --json 2>$null | Out-String)); $hist = & $cli hist 2>$null | Out-String; [IO.File]::WriteAllText("$out\hist.txt", $hist)
        }
    } catch { Judge "$Part-walk-completed" $false "ERROR $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"; $null = Save-StageScreen "$out\error.png" } finally {
        Kill-All; Restore-StageFileDoPrefs
        if ($null -eq $contWas) { Remove-ItemProperty $key ShellContinueAfterLogon -ErrorAction SilentlyContinue } else { Set-ItemProperty $key ShellContinueAfterLogon $contWas -Type DWord }
        foreach ($f in 'shell.log', 'log.txt') { Get-ChildItem $env:FILEDO_STATE_DIR, "$env:LOCALAPPDATA\FileDO" -Recurse -Filter $f -ErrorAction SilentlyContinue | Select-Object -First 2 | ForEach-Object { Get-Content $_ -Tail 60 | Set-Content "$out\$($_.Directory.Name)-$f" } }
        Remove-Item $data -Recurse -Force -ErrorAction SilentlyContinue
        $env:FILEDO_STATE_DIR = $stateWas
    }
}

# Check 1 without a window: one list of folders is one job with one percent and a time left.
function Invoke-JobsProgressRow([string]$w) {
    Set-StrictMode -Off
    $env:FILEDO_STATE_DIR = "$w\state"; $null = New-Item -ItemType Directory -Force "$w\dst"
    $buf = [byte[]]::new(65536); $r = [Random]::new(3)
    foreach ($f in 1..4) { $null = New-Item -ItemType Directory "$w\src\f$f"; foreach ($i in 1..1200) { $r.NextBytes($buf); [IO.File]::WriteAllBytes("$w\src\f$f\$i.bin", $buf) } }
    [IO.File]::WriteAllLines("$w\l.txt", (1..4 | ForEach-Object { "$w\src\f$_" }))
    $o = & $script:FileDo --events "$w\ev.jsonl" copy --items-from "$w\l.txt" "$w\dst" 2>&1; $code = $LASTEXITCODE
    $p = @(Get-Content "$w\ev.jsonl" | ForEach-Object { $_ | ConvertFrom-Json } | Where-Object kind -eq 'progress' | ForEach-Object data)
    $pct = @($p | Where-Object { $_.totalBytes -gt 0 } | ForEach-Object { [Math]::Floor(100 * $_.doneBytes / $_.totalBytes) })
    $back = 0; for ($i = 1; $i -lt $pct.Count; $i++) { if ($pct[$i] -lt $pct[$i - 1]) { $back++ } }
    $mid = @($p | Where-Object { $_.totalBytes -gt 0 -and $_.doneBytes -gt 0 -and $_.doneBytes -lt $_.totalBytes }); $left = @($mid | Where-Object { $null -ne $_.secondsLeft }).Count
    $files = [IO.Directory]::GetFiles("$w\dst", '*', 'AllDirectories').Count; $last = $p[-1]
    Add-StageResult -Id 'jobs:check1-job-progress-events' ($code -eq 0 -and $files -eq 4800 -and $back -eq 0 -and $left -gt 0 -and $last.totalItems -eq 4800 -and $last.doneItems -eq 4800) "exit=$code files=$files/4800, percent went back $back times; mid events with a time left: $left of $($mid.Count); last: items $($last.doneItems)/$($last.totalItems)"
}

# Check 5: the real tray host class and the real filedo.exe; a subst drive drops during a copy handed the way
# Commander hands it (--items-from) and comes back. -Drop says which side is on the dropping drive.
function Invoke-JobsDropRow([string]$w, [string]$Drop, [string]$Dll, [string]$Letter = 'Q') {
    Set-StrictMode -Off
    $ErrorActionPreference = 'Stop'
    $id = "jobs:check5-disk-drop-$Drop"
    if (-not $Dll -or -not (Test-Path -LiteralPath $Dll)) { Add-StageResult -Id $id -Status BLOCKED -Detail "no filedo_win.dll of this build (-JobHostDll '$Dll')"; return }
    if (Test-Path "${Letter}:\") { Add-StageResult -Id $id -Status BLOCKED -Detail "drive $Letter is taken"; return }
    $real = New-Item -ItemType Directory -Force "$w\drive"; $other = New-Item -ItemType Directory -Force "$w\fixed"
    $env:FILEDO_STATE_DIR = "$w\state"; [Environment]::CurrentDirectory = Split-Path $script:FileDo -Parent   # JobHost takes filedo.exe from here
    $srcReal = if ($Drop -eq 'src') { "$($real.FullName)\photos" } else { "$($other.FullName)\photos" }
    $null = New-Item -ItemType Directory $srcReal
    $rnd = [Random]::new(7); $n = 2500; $buf = [byte[]]::new(65536)
    for ($i = 0; $i -lt $n; $i++) { $rnd.NextBytes($buf); [IO.File]::WriteAllBytes("$srcReal\f$i.bin", $buf) }
    $asm = [Reflection.Assembly]::LoadFrom((Resolve-Path -LiteralPath $Dll).ProviderPath)
    $t = $asm.GetTypes() | Where-Object Name -eq 'JobHost'
    $h = [Activator]::CreateInstance($t); $h.RunsDir = "$w\runs"; $null = New-Item -ItemType Directory -Force $h.RunsDir
    $h.QueueFile = "$w\state\job-queue.json"; $h.DiskPollEvery = [TimeSpan]::FromMilliseconds(300)
    subst "${Letter}:" $real.FullName
    try {
        $src = if ($Drop -eq 'src') { "${Letter}:\photos" } else { $srcReal }
        $dst = if ($Drop -eq 'src') { "$($other.FullName)\out" } else { "${Letter}:\out" }
        $dstReal = if ($Drop -eq 'src') { $dst } else { "$($real.FullName)\out" }
        [IO.File]::WriteAllText("$w\items.txt", "$src`r`n")
        $ref = $null
        $m = $t.GetMethods() | Where-Object { $_.Name -eq 'Submit' } | Select-Object -First 1
        $a = [object[]]::new($m.GetParameters().Count)
        for ($i = 0; $i -lt $a.Count; $i++) { $p = $m.GetParameters()[$i]; if ($p.HasDefaultValue) { $a[$i] = $p.DefaultValue } }
        $a[0] = [string[]]@('copy', '--items-from', "$w\items.txt", $dst); $a[1] = 'line'; $a[2] = ''; $a[3] = 'owner'
        $wd = 0..($a.Count - 1) | Where-Object { $m.GetParameters()[$_].Name -eq 'workingDir' }; $a[$wd] = $w
        $job = $m.Invoke($h, $a); $first = $job.RunId
        $count = { if (Test-Path $dstReal) { [IO.Directory]::GetFiles($dstReal, '*.bin', 'AllDirectories').Count } else { 0 } }
        $sw = [Diagnostics.Stopwatch]::StartNew()
        while ((& $count) -lt 40 -and $sw.Elapsed.TotalSeconds -lt 20 -and $job.State -ne 'done') { $h.Tick(); Start-Sleep -Milliseconds 5 }
        subst "${Letter}:" /D; $atDrop = & $count
        while ($job.State -eq 'running' -and $sw.Elapsed.TotalSeconds -lt 40) { $h.Tick(); Start-Sleep -Milliseconds 50 }
        $waits = $job.State -eq 'queued' -and $job.WaitsForDisk -eq "${Letter}:\" -and $job.RunId -ne $first
        $whileGone = & $count
        1..10 | ForEach-Object { $h.Tick(); Start-Sleep -Milliseconds 60 }; $still = $job.State -eq 'queued'
        $atGone = "drop at $atDrop of $n files; after the drop: state=$($job.State) verdict=$($job.Verdict) waits for '$($job.WaitsForDisk)'; stays waiting=$still"
        subst "${Letter}:" $real.FullName; $sw.Restart()
        while ($job.State -ne 'done' -and $sw.Elapsed.TotalSeconds -lt 40) { $h.Tick(); Start-Sleep -Milliseconds 50 }
        $diff = 0; $got = @{}; if (Test-Path $dstReal) { [IO.Directory]::GetFiles($dstReal, '*.bin', 'AllDirectories') | ForEach-Object { $got[[IO.Path]::GetFileName($_)] = $_ } }
        foreach ($f in [IO.Directory]::GetFiles($srcReal)) { $k = [IO.Path]::GetFileName($f); if (-not $got[$k] -or (Get-FileHash $f).Hash -ne (Get-FileHash $got[$k]).Hash) { $diff++ } }
        $left = @([IO.Directory]::GetFiles($w, '*', 'AllDirectories') | Where-Object { $_ -match '\.(fdpart|partial|tmp|part)$' }).Count
        $numbers = ($job.Numbers.GetEnumerator() | ForEach-Object { "$($_.Key)=$($_.Value)" }) -join ' '
        $atBack = "after it came back: state=$($job.State) verdict=$($job.Verdict) exit=$($job.ExitCode) files=$($got.Count)/$n different=$diff leftovers=$left args=$($job.Args[-1]) $numbers"
        $ok = $atDrop -lt $n -and $waits -and $still -and $job.State -eq 'done' -and $job.Verdict -in 'Passed', 'Done' -and $diff -eq 0 -and $left -eq 0
    } finally { subst "${Letter}:" /D 2>$null | Out-Null }
    Add-StageResult -Id $id $ok "$atGone; $atBack"
}

function Invoke-JobsHeadlessPhase([string]$Dll) {
    $script:PhaseName = 'jobs-headless'
    $stateWas = $env:FILEDO_STATE_DIR; $cwdWas = [Environment]::CurrentDirectory
    $root = Join-Path $script:Work 'jobs\headless'
    Remove-StageTree $root
    try {
        Invoke-Guarded 'jobs:check1-job-progress-events' { Invoke-JobsProgressRow "$root\many" }
        foreach ($side in 'src', 'dst') { Invoke-Guarded "jobs:check5-disk-drop-$side" { Invoke-JobsDropRow "$root\drop-$side" $side $Dll } }
    } finally {
        $env:FILEDO_STATE_DIR = $stateWas; [Environment]::CurrentDirectory = $cwdWas
        Remove-StageTree $root
    }
}

# ---- Shared helpers for the updates, package-manager and virtual-disk phases (FILEDO-1063) ----

function Test-StageElevated {
    $id = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
    return $id.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Stop-StageProcsInDir([string]$Dir) {
    if (-not $Dir) { return }
    $prefix = $Dir.TrimEnd('\') + '\'
    foreach ($n in 'filedo_commander', 'filedo_win', 'filedo') {
        Get-Process -Name $n -ErrorAction SilentlyContinue | Where-Object {
            try { $_.Path -and $_.Path.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) } catch { $false }
        } | ForEach-Object { try { $_.Kill($true) } catch {} }
    }
    Start-Sleep -Milliseconds 400
}

function Get-StageInstalledFileDo {
    $rows = @()
    foreach ($h in 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall', 'HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall') {
        if (-not (Test-Path -LiteralPath $h)) { continue }
        foreach ($k in Get-ChildItem -LiteralPath $h -ErrorAction SilentlyContinue) {
            $p = Get-ItemProperty -LiteralPath $k.PSPath -ErrorAction SilentlyContinue
            if ($p -and $p.DisplayName -eq 'FileDO') {
                $rows += [pscustomobject]@{ Key = $k.PSChildName; Version = $p.DisplayVersion; Msi = ($p.WindowsInstaller -eq 1); Uninstall = [string]$p.UninstallString }
            }
        }
    }
    return $rows
}

function Remove-StageInstalledFileDo {
    foreach ($a in @(Get-StageInstalledFileDo | Where-Object { -not $_.Msi })) {
        if ($a.Uninstall -match '^"?([^"]+?.exe)"?') {
            $exe = $Matches[1]
            if (Test-Path -LiteralPath $exe -PathType Leaf) {
                $null = Start-Process -FilePath $exe -ArgumentList '/uninstall', '/quiet', '/norestart' -Wait -PassThru
            }
        }
    }
    foreach ($a in @(Get-StageInstalledFileDo | Where-Object { $_.Msi })) {
        $null = Start-Process -FilePath 'msiexec.exe' -ArgumentList '/x', $a.Key, '/qn', '/norestart' -Wait -PassThru
    }
}

function New-StageBigFile([string]$Path, [int]$Gb) {
    $fs = [IO.File]::Create($Path); $fs.SetLength([long]$Gb * 1GB)
    $r = [byte[]]::new(1MB); [Random]::new($Path.GetHashCode()).NextBytes($r)
    $fs.Write($r, 0, $r.Length); $fs.Position = $fs.Length - 1MB; $fs.Write($r, 0, $r.Length); $fs.Dispose()
}

function Test-StageSameBig([string]$A, [string]$B) {
    if (-not (Test-Path -LiteralPath $B) -or (Get-Item -LiteralPath $A).Length -ne (Get-Item -LiteralPath $B).Length) { return $false }
    $len = (Get-Item -LiteralPath $A).Length
    foreach ($pos in 0, ($len - 1MB)) {
        $x = foreach ($f in $A, $B) {
            $s = [IO.File]::Open($f, 'Open', 'Read', 'ReadWrite')
            try { $s.Position = $pos; $q = [byte[]]::new(1MB); $s.ReadExactly($q, 0, $q.Length); [Convert]::ToBase64String([Security.Cryptography.SHA256]::HashData($q)) } finally { $s.Dispose() }
        }
        if ($x[0] -ne $x[1]) { return $false }
    }
    return $true
}

function Wait-StageCondition([scriptblock]$Cond, [int]$Sec, [int]$PollMs = 200) {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ($sw.Elapsed.TotalSeconds -lt $Sec) { if (& $Cond) { return $true }; Start-Sleep -Milliseconds $PollMs }
    return $false
}

function Get-StageQueueJobs([string]$StateDir) {
    try { @((Get-Content -LiteralPath "$StateDir\job-queue.json" -Raw | ConvertFrom-Json).jobs) } catch { @() }
}

function Get-StageJobOf([string]$StateDir, [string]$Leaf, [string]$Dst) {
    Get-StageQueueJobs $StateDir | Where-Object {
        $l = ''; $i = [array]::IndexOf([string[]]$_.args, '--items-from')
        if ($i -ge 0) { $l = Get-Content -LiteralPath $_.args[$i + 1] -Raw -ErrorAction SilentlyContinue }
        $l -match [regex]::Escape($Leaf) -and ($_.args -join ' ') -match [regex]::Escape($Dst)
    } | Select-Object -Last 1
}

function Get-StageStripLine($Session) {
    try {
        $c = [Windows.Automation.PropertyCondition]::new([Windows.Automation.AutomationElement]::AutomationIdProperty, 'help:jobs-line')
        $x = [Windows.Automation.AutomationElement]::FromHandle($Session.Hwnd).FindFirst('Descendants', $c)
        if ($x) { $x.Current.Name } else { '' }
    } catch { '' }
}

function Send-StageWalkChord([IntPtr]$Hwnd, [string]$Chord, [int]$SettleMs = 350) {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ([FdStage]::Foreground() -ne $Hwnd -and $sw.ElapsedMilliseconds -lt 1500) { Start-Sleep -Milliseconds 50 }
    if ([FdStage]::Foreground() -ne $Hwnd) {
        $null = [FdStage]::Focus($Hwnd); Start-Sleep -Milliseconds 150
        $e = ConvertTo-StageChord 'Esc'; if ($e) { [FdStage]::Chord($e.Mods, $e.Key) }
        Start-Sleep -Milliseconds 150
    }
    $null = Send-StageChord $Hwnd $Chord $SettleMs
}

function Invoke-StageCopyFromPanel($Session, [int]$Row, [int]$Button, [string]$Dest = '', [switch]$All) {
    $known = [IntPtr[]]@([FdStage]::WindowsOf($Session.Process.Id))
    if ($All) { Send-StageWalkChord $Session.Hwnd 'Ctrl+A' 300 } else {
        Send-StageWalkChord $Session.Hwnd 'Home' 80
        for ($i = 0; $i -lt $Row; $i++) { Send-StageWalkChord $Session.Hwnd 'Down' 40 }
    }
    Send-StageWalkChord $Session.Hwnd 'F5' 100
    $sw = [Diagnostics.Stopwatch]::StartNew(); $dlg = @()
    while ($sw.ElapsedMilliseconds -lt 5000) {
        $dlg = @(Get-StageNewWindows $Session $known | Where-Object { [FdStage]::Captioned($_) })
        if ($dlg.Count) { Start-Sleep -Milliseconds 300; break }
        Start-Sleep -Milliseconds 100
    }
    if (-not $dlg.Count) { return $false }
    $els = @(Get-StageElements $dlg[0] 12 1500)
    if ($Dest) {
        $destEl = @($els | Where-Object Id -eq 'help:destination')
        if ($destEl.Count) { $null = Set-StageElementValue $destEl[0].Element $Dest }
    }
    $bt = @($els | Where-Object Type -eq 'Button')
    $at = [array]::IndexOf(@($bt.Id), 'help:start')
    if ($at -lt 0 -or ($at + $Button) -ge $bt.Count) { return $false }
    return (Invoke-StageElement $bt[$at + $Button].Element)
}

function New-StageLocalZip([string]$Cli, [string]$SourceDir, [string]$ZipPath, [string]$TempDir) {
    $null = New-Item -ItemType Directory -Force -Path $TempDir
    $listFile = Join-Path $TempDir 'zip-items.txt'
    $items = @(Get-ChildItem -LiteralPath $SourceDir | ForEach-Object { $_.FullName })
    [IO.File]::WriteAllLines($listFile, $items, [Text.UTF8Encoding]::new($false))
    Remove-Item -LiteralPath $ZipPath -Force -ErrorAction SilentlyContinue
    $null = & $Cli archive --items-from $listFile to $ZipPath level 0 --json nohist 2>&1
    return ($LASTEXITCODE -eq 0 -and (Test-Path -LiteralPath $ZipPath -PathType Leaf))
}

function Start-StageDirect([string]$Exe, [string[]]$Arguments) {
    $si = [Diagnostics.ProcessStartInfo]::new($Exe); $si.UseShellExecute = $false
    foreach ($a in $Arguments) { $si.ArgumentList.Add($a) }
    [Diagnostics.Process]::Start($si)
}

function Start-StageLoopbackZipServer([hashtable]$Routes) {
    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = ([System.Net.IPEndPoint]$listener.LocalEndpoint).Port
    $state = [hashtable]::Synchronized(@{ Stop = $false; Routes = $Routes })
    $ps = [powershell]::Create()
    $null = $ps.AddScript({
        param($Listener, $State)
        while (-not $State.Stop) {
            $client = $null
            try {
                $client = $Listener.AcceptTcpClient()
                $stream = $client.GetStream()
                $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::ASCII, $false, 1024, $true)
                $reqLine = $reader.ReadLine()
                while ($true) {
                    $ln = $reader.ReadLine()
                    if ([string]::IsNullOrEmpty($ln)) { break }
                }
                if (-not $reqLine) { continue }
                $parts = $reqLine -split '\s+'
                $method = $parts[0]
                $path = if ($parts.Count -ge 2) { ($parts[1] -split '\?')[0] } else { '/' }
                if ($State.Routes.ContainsKey($path) -and (Test-Path -LiteralPath $State.Routes[$path] -PathType Leaf)) {
                    $file = $State.Routes[$path]
                    $len = (Get-Item -LiteralPath $file).Length
                    $hdr = [Text.Encoding]::ASCII.GetBytes("HTTP/1.1 200 OK`r`nContent-Type: application/zip`r`nContent-Length: $len`r`nConnection: close`r`n`r`n")
                    $stream.Write($hdr, 0, $hdr.Length)
                    if ($method -ne 'HEAD') {
                        $fs = [IO.File]::OpenRead($file)
                        try { $fs.CopyTo($stream) } finally { $fs.Dispose() }
                    }
                    $stream.Flush()
                } else {
                    $hdr = [Text.Encoding]::ASCII.GetBytes("HTTP/1.1 404 Not Found`r`nContent-Length: 0`r`nConnection: close`r`n`r`n")
                    $stream.Write($hdr, 0, $hdr.Length); $stream.Flush()
                }
            } catch {
                if ($State.Stop) { break }
            } finally {
                if ($client) { try { $client.Close() } catch {} }
            }
        }
    }).AddArgument($listener).AddArgument($state)
    $async = $ps.BeginInvoke()
    return [pscustomobject]@{
        Port = $port
        Listener = $listener
        State = $state
        PowerShell = $ps
        Async = $async
    }
}

function Stop-StageLoopbackZipServer($Server) {
    if (-not $Server) { return }
    try { $Server.State.Stop = $true } catch {}
    try { $Server.Listener.Stop() } catch {}
    try { if ($Server.PowerShell) { $Server.PowerShell.Stop(); $Server.PowerShell.Dispose() } } catch {}
}

# Check 7 (FILEDO-1063 rows 1 and 2): upgrade an installed FileDO with the Setup EXE and with the MSI while a
# Commander copy runs; the copy stops at a safe point with no unfinished file under its final name and finishes
# identical after the update when the tray starts again.
function Invoke-JobsUpdatesPhase([string]$PrevSetup, [string]$Setup, [string]$PrevMsi, [string]$Msi, [int]$Gb) {
    Set-StrictMode -Off
    $ErrorActionPreference = 'Stop'
    $script:PhaseName = 'jobs-updates'
    Stop-StageFileDoProcesses
    # Three files twice over must fit with the installed product beside them.
    $freeGb = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($script:Work)).AvailableFreeSpace / 1GB
    $Gb = [Math]::Max(1, [Math]::Min($Gb, [int][Math]::Floor(($freeGb - 4) / 6)))
    $W = Join-Path $script:Work 'jobs\updates'; Remove-StageTree $W; $null = New-Item -ItemType Directory -Force $W
    $out = Join-Path $script:OutRoot 'jobs-updates'; Remove-Item -LiteralPath $out -Recurse -Force -ErrorAction SilentlyContinue; $null = New-Item -ItemType Directory -Force $out
    $stateWas = $env:FILEDO_STATE_DIR
    $key = 'HKCU:\Software\FileDO'; $contWas = (Get-ItemProperty -LiteralPath $key -ErrorAction SilentlyContinue).ShellContinueAfterLogon
    Set-StageFileDoPrefs 'en' 'light'

    function Invoke-UpdateRow([string]$Kind, [string]$PrevPkg, [string]$NewPkg) {
        $id = "jobs:check7-$Kind-during-copy"
        if (-not (Test-StageElevated)) { Add-StageResult -Id $id -Status BLOCKED -Detail 'jobs-updates requires elevation (-Elevated)'; return }
        if (-not $PrevPkg -or -not (Test-Path -LiteralPath $PrevPkg -PathType Leaf) -or -not $NewPkg -or -not (Test-Path -LiteralPath $NewPkg -PathType Leaf)) {
            Add-StageResult -Id $id -Status BLOCKED -Detail "need previous and newer $Kind builds in dist\ (-WithInstaller); prev='$PrevPkg' new='$NewPkg'"
            return
        }
        # msiexec refuses a path with ".\" in it (exit 1619).
        $PrevPkg = (Get-Item -LiteralPath $PrevPkg).FullName; $NewPkg = (Get-Item -LiteralPath $NewPkg).FullName
        $rowDir = Join-Path $W $Kind; $stateDir = Join-Path $rowDir 'state'; $runsDir = Join-Path $rowDir 'runs'
        $src = Join-Path $rowDir 'src'; $dst = Join-Path $rowDir 'dst'; $null = New-Item -ItemType Directory -Force $stateDir, $runsDir, $src, $dst
        $instDir = ''; $cmdDir = ''; $s = $null; $tray = $null
        $env:FILEDO_STATE_DIR = $stateDir
        try {
            Remove-StageInstalledFileDo
            $prevLog = Join-Path $out "$Kind-prev.log"
            $prevStart = Get-Date
            $pPrev = if ($Kind -eq 'setup') {
                Start-Process -FilePath $PrevPkg -ArgumentList '/quiet', '/norestart', '/log', "`"$prevLog`"" -Wait -PassThru
            } else {
                Start-Process -FilePath 'msiexec.exe' -ArgumentList '/i', "`"$PrevPkg`"", '/qn', '/norestart', '/l*v', "`"$prevLog`"" -Wait -PassThru
            }
            if ($pPrev.ExitCode -ne 0) { Add-StageResult -Id $id $false "previous $Kind install exited $($pPrev.ExitCode)"; return }
            $reg = Get-ItemProperty -LiteralPath 'HKLM:\Software\FileDO' -ErrorAction SilentlyContinue
            $safeExe = if ($reg) { [string]$reg.SafeExitExe } else { '' }
            $cmdDir = if ($reg) { [string]$reg.CommanderPath } else { '' }
            if (-not $safeExe -or -not (Test-Path -LiteralPath $safeExe -PathType Leaf)) {
                Add-StageResult -Id $id -Status BLOCKED -Detail "installed previous $Kind has no HKLM\Software\FileDO\SafeExitExe (FILEDO-0424 A4)"
                return
            }
            $instDir = Split-Path $safeExe -Parent
            $instCli = Join-Path $instDir 'filedo.exe'
            $instCmd = if ($cmdDir) { Join-Path $cmdDir 'filedo_commander.exe' } else { '' }
            if (-not (Test-Path -LiteralPath $instCli -PathType Leaf) -or -not $instCmd -or -not (Test-Path -LiteralPath $instCmd -PathType Leaf)) {
                Add-StageResult -Id $id $false "installed files missing (cli='$instCli' cmd='$instCmd')"
                return
            }
            $prevVer = (& $instCli --version 2>&1 | Out-String).Trim()
            # Windows Installer may check an unsigned package for minutes before its first action, longer than any copy
            # that fits here lasts. So the copies start just before the point where the previous install reached the
            # safe-exit action, counted from its own start.
            $msiLog = if ($Kind -eq 'setup') { Join-Path $out 'setup-prev_000_FileDOMsi.log' } else { $prevLog }
            $lead = 0
            $mark = Select-String -LiteralPath $msiLog -Pattern '\[(\d\d:\d\d:\d\d):\d{3}\]: .*SafeExitRunningCopy' -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($mark) { $lead = [int]([datetime]::ParseExact($mark.Matches[0].Groups[1].Value, 'HH:mm:ss', [Globalization.CultureInfo]::InvariantCulture).TimeOfDay - $prevStart.TimeOfDay).TotalSeconds }
            1..3 | ForEach-Object { New-StageBigFile "$src\big$_.bin" $Gb }
            New-ItemProperty -Path $key -Name ShellContinueAfterLogon -PropertyType DWord -Value 1 -Force | Out-Null
            $jobSettings = New-StageSettings "$rowDir\settings" 'total-commander-light'
            $tray = Start-Process -FilePath $safeExe -ArgumentList '--startup', '--tray' -PassThru
            Start-Sleep -Milliseconds 1000
            $s = Start-StageCommander -Exe $instCmd -Settings $jobSettings -Runs $runsDir -Folders @($src, $dst) -SettleMs 1500
            if (-not $s -or $s.Hwnd -eq [IntPtr]::Zero) { Add-StageResult -Id $id $false 'installed Commander did not open'; return }
            $upLog = Join-Path $out "$Kind-upgrade.log"
            $startUpgrade = {
                if ($Kind -eq 'setup') {
                    Start-Process -FilePath $NewPkg -ArgumentList '/quiet', '/norestart', '/log', "`"$upLog`"" -PassThru
                } else {
                    Start-Process -FilePath 'msiexec.exe' -ArgumentList '/i', "`"$NewPkg`"", '/qn', '/norestart', '/l*v', "`"$upLog`"" -PassThru
                }
            }
            $pUp = $null
            if ($lead -gt 15) { $pUp = & $startUpgrade; $null = $pUp.Handle; Start-Sleep -Seconds ($lead - 10) }
            $queuedOk = (Invoke-StageCopyFromPanel $s 1 1) -and (Invoke-StageCopyFromPanel $s 2 1) -and (Invoke-StageCopyFromPanel $s 3 1)
            $started = Wait-StageCondition { (Get-StageJobOf $stateDir 'big1.bin' $dst).state -eq 'running' } 20
            if (-not $pUp) { Start-Sleep -Milliseconds 1200 }
            $wasRunning = [bool]@(1..3 | Where-Object { (Get-StageJobOf $stateDir "big$_.bin" $dst).state -eq 'running' }).Count
            if (-not $pUp) { $pUp = & $startUpgrade; $null = $pUp.Handle }
            if (-not $pUp.WaitForExit(420000)) { throw "the $Kind update did not end in 420 s" }
            # Still in the saved queue: the copy the safe exit cut, and the ones behind it.
            $saved = @(1..3 | ForEach-Object { (Get-StageJobOf $stateDir "big$_.bin" $dst).state } | Where-Object { $_ -in 'stopped', 'waiting' })
            $unfinished = @('big1.bin', 'big2.bin', 'big3.bin' | Where-Object { (Test-Path -LiteralPath "$dst\$_") -and -not (Test-StageSameBig "$src\$_" "$dst\$_") })
            $leftProcs = @(Get-Process -Name 'filedo_win', 'filedo' -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($instDir.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase) } catch { $false } } | ForEach-Object Name)
            $safeExitLogged = [bool](Get-ChildItem -LiteralPath $out -Filter "$Kind-upgrade*.log" -ErrorAction SilentlyContinue | Where-Object { Select-String -Path $_.FullName -Pattern 'SafeExitRunningCopy' -Quiet })
            $afterVer = (& $instCli --version 2>&1 | Out-String).Trim()
            $wantVer = if ([IO.Path]::GetFileName($NewPkg) -match 'FileDO-(\d{10})-') { $Matches[1] } else { '' }
            $upgraded = if ($wantVer) { $afterVer -match $wantVer } else { $afterVer -ne $prevVer }
            # Close any lingering Commander process before restarting the updated tray to resume the saved queue.
            Stop-StageProcsInDir $cmdDir
            $tray = Start-Process -FilePath $safeExe -ArgumentList '--startup', '--tray' -PassThru
            $drained = Wait-StageCondition {
                (Get-StageQueueJobs $stateDir).Count -eq 0 -and
                @(Get-Process -Name 'filedo' -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -and $_.Path.StartsWith($instDir.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase) } catch { $false } }).Count -eq 0
            } 180 500
            $same = @(1..3 | Where-Object { Test-StageSameBig "$src\big$_.bin" "$dst\big$_.bin" }).Count
            [IO.File]::WriteAllText("$out\$Kind-job-list.json", (& $instCli job list --json 2>$null | Out-String))
            [IO.File]::WriteAllText("$out\$Kind-hist.txt", (& $instCli hist 2>$null | Out-String))
            $ok = $queuedOk -and $started -and $wasRunning -and $pUp.ExitCode -eq 0 -and $upgraded -and $safeExitLogged -and
                  -not $leftProcs.Count -and ($saved.Count -ge 2 -or $saved -contains 'stopped') -and
                  $unfinished.Count -eq 0 -and $drained -and $same -eq 3
            Add-StageResult -Id $id $ok "upExit=$($pUp.ExitCode) ver='$prevVer'->'$afterVer' safeExitCA=$safeExitLogged wasRunning=$wasRunning left='$($leftProcs -join ',')' lead=${lead}s gb=$Gb saved='$($saved -join ',')' unfinished='$($unfinished -join ',')' drained=$drained same=$same/3"
        } catch {
            Add-StageResult -Id $id $false "ERROR $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"
        } finally {
            if ($s) { Stop-StageCommander $s }
            Stop-StageProcsInDir $cmdDir
            Stop-StageProcsInDir $instDir
            Remove-StageInstalledFileDo
            Remove-StageTree $rowDir
        }
    }

    try {
        Invoke-UpdateRow 'setup' $PrevSetup $Setup
        Invoke-UpdateRow 'msi' $PrevMsi $Msi
    } finally {
        Restore-StageFileDoPrefs
        if ($null -eq $contWas) { Remove-ItemProperty -LiteralPath $key -Name ShellContinueAfterLogon -ErrorAction SilentlyContinue } else { New-ItemProperty -Path $key -Name ShellContinueAfterLogon -PropertyType DWord -Value $contWas -Force | Out-Null }
        $env:FILEDO_STATE_DIR = $stateWas
        Remove-StageTree $W
    }
}

# Check 7 (FILEDO-1063 row 3): Scoop and winget local-manifest update refusal while the tray runs, then success
# after "Stop at a safe point and exit".
function Invoke-JobsPkgMgrPhase {
    Set-StrictMode -Off
    $ErrorActionPreference = 'Stop'
    $script:PhaseName = 'jobs-pkgmgr'
    Stop-StageFileDoProcesses
    $repoBase = Split-Path $PSScriptRoot -Parent
    $binDir = Split-Path $script:FileDo -Parent
    $W = Join-Path $script:Work 'jobs\pkgmgr'; Remove-StageTree $W; $null = New-Item -ItemType Directory -Force $W
    $out = Join-Path $script:OutRoot 'jobs-pkgmgr'; Remove-Item -LiteralPath $out -Recurse -Force -ErrorAction SilentlyContinue; $null = New-Item -ItemType Directory -Force $out
    $stateWas = $env:FILEDO_STATE_DIR
    $env:FILEDO_STATE_DIR = Join-Path $W 'state'; $null = New-Item -ItemType Directory -Force $env:FILEDO_STATE_DIR
    $cli = $script:FileDo; $win = $script:WinExe
    $server = $null; $wingetPkgDir = ''; $wingetInstalled = $false; $scoopInstalled = $false

    try {
        # ---- Scoop ----
        $scoopScriptPath = Join-Path $repoBase 'packaging\update-scoop-bucket.ps1'
        if (-not (Test-Path -LiteralPath $scoopScriptPath -PathType Leaf)) {
            Add-StageResult -Id 'jobs:check7-scoop-refusal' -Status BLOCKED -Detail "missing packaging\update-scoop-bucket.ps1"
        } else {
            $scoopRaw = [IO.File]::ReadAllText($scoopScriptPath)
            $hook = ''
            if ($scoopRaw -match "(?s)Name\s*=\s*'pre_install safe-exit refusal'.*?Re\s*=\s*'([^']+)'.*?New\s*=\s*'((?:[^']|'')*)'") {
                $re = $Matches[1]; $new = $Matches[2] -replace "''", "'"
                $patched = [regex]::Replace("{`n    `"architecture`": {},`n    `"autoupdate`": {}`n}", $re, $new) | ConvertFrom-Json
                $hook = [string]$patched.pre_install[0]
            }
            if (-not $hook) {
                Add-StageResult -Id 'jobs:check7-scoop-refusal' $false 'could not extract pre_install safe-exit hook from packaging\update-scoop-bucket.ps1'
            } else {
                $scoopCmd = Get-Command scoop -ErrorAction SilentlyContinue
                $tray = Start-Process -FilePath $win -ArgumentList '--startup', '--tray' -PassThru
                Start-Sleep -Milliseconds 1200
                if ($scoopCmd) {
                    $sStage = Join-Path $W 'scoop-pkg'; $null = New-Item -ItemType Directory -Force $sStage
                    foreach ($f in 'filedo.exe', 'filedo_win.exe', 'filedo_commander.exe') { Copy-Item -LiteralPath (Join-Path $binDir $f) -Destination $sStage -Force }
                    $sZip = Join-Path $W 'FileDO-2601010001-windows-x64.zip'
                    $zipOk = New-StageLocalZip $cli $sStage $sZip (Join-Path $W 'scoop-zip')
                    if (-not $zipOk) {
                        Add-StageResult -Id 'jobs:check7-scoop-refusal' $false 'filedo archive failed for local Scoop zip'
                    } else {
                        $sHash = (Get-FileHash -LiteralPath $sZip -Algorithm SHA256).Hash.ToLowerInvariant()
                        $sManifest = Join-Path $W 'filedo.json'
                        $manifestObj = [ordered]@{
                            version = '2601010001'
                            pre_install = @($hook)
                            architecture = [ordered]@{ '64bit' = [ordered]@{ url = ([Uri]$sZip).AbsoluteUri; hash = $sHash } }
                            bin = @('filedo.exe', 'filedo_win.exe', 'filedo_commander.exe')
                        }
                        [IO.File]::WriteAllText($sManifest, ($manifestObj | ConvertTo-Json -Depth 5), [Text.UTF8Encoding]::new($false))
                        $refOut = (& scoop install $sManifest 2>&1 | Out-String); $refCode = $LASTEXITCODE
                        [IO.File]::WriteAllText("$out\scoop-running.txt", $refOut)
                        $se = Start-Process -FilePath $win -ArgumentList '--safe-exit', '--wait', '30' -Wait -PassThru
                        $goOut = (& scoop install $sManifest 2>&1 | Out-String); $goCode = $LASTEXITCODE
                        [IO.File]::WriteAllText("$out\scoop-after-safe-exit.txt", $goOut)
                        if ($goCode -eq 0) { $scoopInstalled = $true }
                        $ok = ($refOut -match 'FileDO' -and $refOut -match 'Stop at a safe point and exit') -and $se.ExitCode -eq 0 -and $goCode -eq 0
                        Add-StageResult -Id 'jobs:check7-scoop-refusal' $ok "mode=scoop refExit=$refCode namesSafeExit=$($refOut -match 'Stop at a safe point and exit') safeExit=$($se.ExitCode) afterExit=$goCode"
                    }
                } else {
                    $script:scoopErr = ''
                    function error([string]$m) { $script:scoopErr = $m }
                    $continuedWhile = $false
                    do { . ([scriptblock]::Create($hook)); $continuedWhile = $true } while ($false)
                    $refMsg = $script:scoopErr
                    $se = Start-Process -FilePath $win -ArgumentList '--safe-exit', '--wait', '30' -Wait -PassThru
                    $script:scoopErr = ''
                    $continuedAfter = $false
                    do { . ([scriptblock]::Create($hook)); $continuedAfter = $true } while ($false)
                    $ok = ($refMsg -match 'FileDO' -and $refMsg -match 'Stop at a safe point and exit' -and -not $continuedWhile) -and $se.ExitCode -eq 0 -and ($script:scoopErr -eq '' -and $continuedAfter)
                    Add-StageResult -Id 'jobs:check7-scoop-refusal' $ok "mode=hook-only (scoop not installed) refMsg='$refMsg' blocked=$((-not $continuedWhile)) safeExit=$($se.ExitCode) afterAllowed=$continuedAfter"
                }
                Stop-StageProcsInDir $binDir
            }
        }

        # ---- winget ----
        $wingetCmd = Get-Command winget -ErrorAction SilentlyContinue
        $wingetSrcDir = Join-Path $repoBase 'winget'
        $pkgRoot = Join-Path $env:LOCALAPPDATA 'Microsoft\WinGet\Packages'
        if (-not $wingetCmd) {
            Add-StageResult -Id 'jobs:check7-winget-refusal' -Status BLOCKED -Detail 'winget is not on PATH on stage'
        } elseif (-not (Test-Path -LiteralPath (Join-Path $wingetSrcDir 'SerZhyAle.FileDO.installer.yaml') -PathType Leaf)) {
            Add-StageResult -Id 'jobs:check7-winget-refusal' -Status BLOCKED -Detail 'missing pushed winget\ manifests'
        } elseif (@(Get-ChildItem -LiteralPath $pkgRoot -Directory -Filter 'SerZhyAle.FileDO*' -ErrorAction SilentlyContinue).Count -gt 0) {
            Add-StageResult -Id 'jobs:check7-winget-refusal' -Status BLOCKED -Detail 'SerZhyAle.FileDO is already installed via winget on stage'
        } else {
            $w1Stage = Join-Path $W 'w1-src'; $w2Stage = Join-Path $W 'w2-src'
            $null = New-Item -ItemType Directory -Force $w1Stage, $w2Stage
            $wantFiles = @('filedo.exe', 'filedo_check.exe', 'filedo_fill.exe', 'filedo_test.exe', 'filedo_win.exe', 'filedo_commander.exe')
            $missingExe = @($wantFiles | Where-Object { -not (Test-Path -LiteralPath (Join-Path $binDir $_) -PathType Leaf) })
            if ($missingExe.Count) {
                Add-StageResult -Id 'jobs:check7-winget-refusal' -Status BLOCKED -Detail "missing staged binary for winget manifest: $($missingExe -join ', ')"
            } else {
                foreach ($d in $w1Stage, $w2Stage) {
                    foreach ($f in $wantFiles) { Copy-Item -LiteralPath (Join-Path $binDir $f) -Destination $d -Force }
                    if (Test-Path -LiteralPath (Join-Path $binDir 'schemes')) { Copy-Item -LiteralPath (Join-Path $binDir 'schemes') -Destination $d -Recurse -Force }
                }
                Set-Content -LiteralPath (Join-Path $w2Stage 'update-marker.txt') -Value '2601010002'
                $z1 = Join-Path $W 'FileDO-2601010001-windows-x64.zip'; $z2 = Join-Path $W 'FileDO-2601010002-windows-x64.zip'
                $okZ1 = New-StageLocalZip $cli $w1Stage $z1 (Join-Path $W 'w1-zip')
                $okZ2 = New-StageLocalZip $cli $w2Stage $z2 (Join-Path $W 'w2-zip')
                if (-not ($okZ1 -and $okZ2)) {
                    Add-StageResult -Id 'jobs:check7-winget-refusal' $false "filedo archive failed (z1=$okZ1 z2=$okZ2)"
                } else {
                    $server = Start-StageLoopbackZipServer @{ '/FileDO-2601010001-windows-x64.zip' = $z1; '/FileDO-2601010002-windows-x64.zip' = $z2 }
                    $m1 = Join-Path $W 'm1'; $m2 = Join-Path $W 'm2'; $null = New-Item -ItemType Directory -Force $m1, $m2
                    foreach ($pair in @(@('2601010001', $z1, $m1), @('2601010002', $z2, $m2))) {
                        $ver = $pair[0]; $zip = $pair[1]; $mdir = $pair[2]
                        $sha = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToUpperInvariant()
                        $url = "http://127.0.0.1:$($server.Port)/FileDO-$ver-windows-x64.zip"
                        foreach ($name in 'SerZhyAle.FileDO.yaml', 'SerZhyAle.FileDO.locale.en-US.yaml', 'SerZhyAle.FileDO.installer.yaml') {
                            $txt = [IO.File]::ReadAllText((Join-Path $wingetSrcDir $name))
                            $txt = $txt -replace '(?m)^(PackageVersion:\s*)"?\d{10}"?\s*$', "`${1}`"$ver`""
                            $txt = $txt -replace '(?m)^(\s*InstallerUrl:\s*).*$', "`${1}$url"
                            $txt = $txt -replace '(?m)^(\s*InstallerSha256:\s*).*$', "`${1}$sha"
                            $txt = $txt -replace '(?m)^(ReleaseNotesUrl:\s*).*$', "`${1}https://github.com/SerZhyAle/FileDO/releases/tag/v$ver"
                            [IO.File]::WriteAllText((Join-Path $mdir $name), $txt, [Text.UTF8Encoding]::new($false))
                        }
                    }
                    $i1Out = (& winget install --manifest $m1 --accept-package-agreements --accept-source-agreements --disable-interactivity 2>&1 | Out-String); $i1Code = $LASTEXITCODE
                    [IO.File]::WriteAllText("$out\winget-v1-install.txt", $i1Out)
                    if ($i1Code -ne 0 -and $i1Out -match 'LocalManifestFiles') {
                        Add-StageResult -Id 'jobs:check7-winget-refusal' -Status BLOCKED -Detail 'winget LocalManifestFiles is disabled on stage (enable elevated: winget settings --enable LocalManifestFiles)'
                    } elseif ($i1Code -ne 0) {
                        Add-StageResult -Id 'jobs:check7-winget-refusal' $false "winget v1 local install failed (exit $i1Code): $(($i1Out.Trim() -split "`r?`n" | Select-Object -Last 3) -join ' | ')"
                    } else {
                        $wingetInstalled = $true
                        $wingetPkgDir = (Get-ChildItem -LiteralPath $pkgRoot -Directory -Filter 'SerZhyAle.FileDO*' | Select-Object -First 1).FullName
                        $wWin = Join-Path $wingetPkgDir 'filedo_win.exe'
                        # winget marks the files as downloaded, and a start through the Windows shell (Start-Process) then
                        # stops at its warning. Started directly, as the alias in a terminal does, the tray just runs.
                        $null = Start-StageDirect $wWin @('--startup', '--tray')
                        Start-Sleep -Milliseconds 1200
                        $upOut = (& winget upgrade --manifest $m2 --accept-package-agreements --accept-source-agreements --disable-interactivity 2>&1 | Out-String); $upCode = $LASTEXITCODE
                        [IO.File]::WriteAllText("$out\winget-upgrade-running.txt", $upOut)
                        $refused = ($upCode -ne 0)
                        $namesProg = ($upOut -match 'filedo_win|FileDO')
                        $se = Start-StageDirect $wWin @('--safe-exit', '--wait', '30'); if (-not $se.WaitForExit(60000)) { throw '--safe-exit of the winget copy did not return in 60 s' }
                        $afterOut = (& winget upgrade --manifest $m2 --accept-package-agreements --accept-source-agreements --disable-interactivity 2>&1 | Out-String); $afterCode = $LASTEXITCODE
                        [IO.File]::WriteAllText("$out\winget-upgrade-after-safe-exit.txt", $afterOut)
                        $ok = $refused -and $namesProg -and $se.ExitCode -eq 0 -and $afterCode -eq 0
                        Add-StageResult -Id 'jobs:check7-winget-refusal' $ok "upExit=$upCode refused=$refused namesProg=$namesProg safeExit=$($se.ExitCode) afterExit=$afterCode msg='$(($upOut.Trim() -split "`r?`n" | Select-Object -Last 2) -join ' | ')'"
                    }
                }
            }
        }
    } catch {
        Add-StageResult -Id 'jobs:pkgmgr-phase' $false "ERROR $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"
    } finally {
        if ($wingetPkgDir) { Stop-StageProcsInDir $wingetPkgDir }
        if ($wingetInstalled) { $null = & winget uninstall SerZhyAle.FileDO --disable-interactivity 2>&1 }
        if ($scoopInstalled) { $null = & scoop uninstall filedo 2>&1 }
        Stop-StageLoopbackZipServer $server
        Stop-StageProcsInDir $binDir
        $env:FILEDO_STATE_DIR = $stateWas
        Remove-StageTree $W
    }
}

# Check 5 (FILEDO-1063 row 4): detach a virtual disk (.vhd) during a live Commander copy and re-attach it; the
# strip shows the job waiting for its disk, then the job resumes and finishes identical.
function Invoke-JobsDiskPhase {
    Set-StrictMode -Off
    $ErrorActionPreference = 'Stop'
    $script:PhaseName = 'jobs-disk'
    $id = 'jobs:check5-vdisk-detach-attach'
    if (-not (Test-StageElevated)) { Add-StageResult -Id $id -Status BLOCKED -Detail 'jobs-disk requires elevation (-Elevated)'; return }
    $letter = @('V', 'U', 'T', 'S', 'R', 'Q' | Where-Object { -not (Test-Path "${_}:\") } | Select-Object -First 1)
    if (-not $letter) { Add-StageResult -Id $id -Status BLOCKED -Detail 'no free drive letter among V..Q'; return }
    Stop-StageFileDoProcesses
    $binDir = Split-Path $script:FileDo -Parent
    $W = Join-Path $script:Work 'jobs\disk'; Remove-StageTree $W; $null = New-Item -ItemType Directory -Force $W
    $out = Join-Path $script:OutRoot 'jobs-disk'; Remove-Item -LiteralPath $out -Recurse -Force -ErrorAction SilentlyContinue; $null = New-Item -ItemType Directory -Force $out
    $stateWas = $env:FILEDO_STATE_DIR
    $stateDir = Join-Path $W 'state'; $runsDir = Join-Path $W 'runs'; $src = Join-Path $W 'src'
    $null = New-Item -ItemType Directory -Force $stateDir, $runsDir, $src
    $env:FILEDO_STATE_DIR = $stateDir
    $vhdPath = Join-Path $W 'walk.vhd'
    $dpLog = Join-Path $out 'diskpart.log'
    $s = $null; $attached = $false

    function Invoke-DiskPart([string]$ScriptText, [string]$Tag) {
        $f = Join-Path $W "dp-$Tag.txt"
        [IO.File]::WriteAllText($f, $ScriptText, [Text.Encoding]::ASCII)
        $dpOut = (& diskpart.exe /s $f 2>&1 | Out-String); $dpCode = $LASTEXITCODE
        Add-Content -LiteralPath $dpLog -Value "=== $Tag (exit $dpCode) ===`n$dpOut"
        if ($dpCode -ne 0) { throw "diskpart $Tag failed (exit $dpCode): $dpOut" }
    }

    Set-StageFileDoPrefs 'en' 'light'
    try {
        Invoke-DiskPart "create vdisk file=`"$vhdPath`" maximum=512 type=expandable`r`nselect vdisk file=`"$vhdPath`"`r`nattach vdisk`r`ncreate partition primary`r`nformat fs=ntfs quick label=`"FdWalkDisk`"`r`nassign letter=$letter`r`n" 'create'
        $attached = $true
        if (-not (Wait-StageCondition { Test-Path "${letter}:\" } 10)) { throw "virtual disk ${letter}:\ did not mount" }
        $dst = "${letter}:\out"; $srcPhotos = Join-Path $src 'photos'; $dstPhotos = Join-Path $dst 'photos'
        $null = New-Item -ItemType Directory -Force $dst, $srcPhotos
        $rnd = [Random]::new(11); $n = 2500; $buf = [byte[]]::new(65536)
        for ($i = 0; $i -lt $n; $i++) { $rnd.NextBytes($buf); [IO.File]::WriteAllBytes("$srcPhotos\f$i.bin", $buf) }
        $null = Start-Process -FilePath $script:WinExe -ArgumentList '--startup', '--tray' -PassThru
        Start-Sleep -Milliseconds 1000
        $jobSettings = New-StageSettings "$W\settings" 'total-commander-light'
        $s = Start-StageCommander -Exe $script:CmdExe -Settings $jobSettings -Runs $runsDir -Folders @($src, $dst) -SettleMs 1500
        if (-not $s -or $s.Hwnd -eq [IntPtr]::Zero) { throw 'Commander did not open' }
        $queuedOk = Invoke-StageCopyFromPanel $s 0 1 -All
        $countDst = { try { [IO.Directory]::GetFiles($dstPhotos, '*.bin', 'AllDirectories').Count } catch { 0 } }
        $null = Wait-StageCondition { (& $countDst) -ge 40 } 20 10
        $atDrop = & $countDst
        Invoke-DiskPart "select vdisk file=`"$vhdPath`"`r`ndetach vdisk`r`n" 'detach'
        $attached = $false
        $gone = Wait-StageCondition { -not (Test-Path "${letter}:\") } 10
        $waitJob = $null; $waitCard = $null; $stripLine = ''
        $waited = Wait-StageCondition {
            $waitJob = @(Get-StageQueueJobs $stateDir | Where-Object { $_.state -eq 'waiting' -and $_.waitDisk -eq "${letter}:\" } | Select-Object -Last 1)
            $waitCard = @(Get-ChildItem "$stateDir\run-cards" -Filter '*.json' -ErrorAction SilentlyContinue | ForEach-Object { try { Get-Content $_.FullName -Raw | ConvertFrom-Json } catch {} } | Where-Object { $_.state -eq 'queued' -and $_.reason -eq 'waiting-for-disk' } | Select-Object -Last 1)
            $stripLine = Get-StageStripLine $s
            ($waitJob.Count -gt 0 -and $waitCard.Count -gt 0 -and $stripLine -match 'waiting' -and $stripLine -match 'disk or share is back')
        } 40 250
        $stripLine = Get-StageStripLine $s   # the wait's script block keeps its own copy
        $null = Save-StageScreen "$out\4-strip-waiting-for-disk.png"
        @(Get-StageElements $s.Hwnd 14 3000) | Where-Object { $_.Name -or $_.Id } | ForEach-Object { "$($_.Type)`t$($_.Id)`t$($_.Name)`t$($_.Offscreen)" } | Set-Content "$out\4-strip-waiting-for-disk.txt" -Encoding utf8
        Start-Sleep -Seconds 2
        $stillWaiting = (@(Get-StageQueueJobs $stateDir | Where-Object { $_.state -eq 'waiting' -and $_.waitDisk -eq "${letter}:\" }).Count -gt 0)
        Invoke-DiskPart "select vdisk file=`"$vhdPath`"`r`nattach vdisk`r`n" 'attach'
        $attached = $true
        $autoLetterBack = Wait-StageCondition { Test-Path "${letter}:\" } 5
        if (-not $autoLetterBack) {
            $vol = Get-Volume -FileSystemLabel 'FdWalkDisk' -ErrorAction SilentlyContinue
            if ($vol) { Get-Partition -Volume $vol | Set-Partition -NewDriveLetter $letter -ErrorAction SilentlyContinue }
        }
        $letterBack = Wait-StageCondition { Test-Path "${letter}:\" } 10
        $finished = Wait-StageCondition {
            (Get-StageQueueJobs $stateDir).Count -eq 0 -and
            @(Get-ChildItem "$stateDir\run-cards" -Filter '*.json' -ErrorAction SilentlyContinue | ForEach-Object { try { Get-Content $_.FullName -Raw | ConvertFrom-Json } catch {} } | Where-Object { $_.state -eq 'done' -and $_.verdict -in 'Passed', 'Done' }).Count -gt 0
        } 120 500
        $got = @{}; if (Test-Path $dstPhotos) { [IO.Directory]::GetFiles($dstPhotos, '*.bin', 'AllDirectories') | ForEach-Object { $got[[IO.Path]::GetFileName($_)] = $_ } }
        $diff = 0
        foreach ($f in [IO.Directory]::GetFiles($srcPhotos)) {
            $k = [IO.Path]::GetFileName($f)
            if (-not $got[$k] -or (Get-FileHash -LiteralPath $f).Hash -ne (Get-FileHash -LiteralPath $got[$k]).Hash) { $diff++ }
        }
        $leftovers = if (Test-Path $dst) { @([IO.Directory]::GetFiles($dst, '*', 'AllDirectories') | Where-Object { $_ -match '\.(fdpart|partial|tmp|part)$' }).Count } else { -1 }
        $ok = $queuedOk -and $atDrop -lt $n -and $gone -and $waited -and $stillWaiting -and $letterBack -and $finished -and $got.Count -eq $n -and $diff -eq 0 -and $leftovers -eq 0
        Add-StageResult -Id $id $ok "drive=${letter}:\ atDrop=$atDrop/$n gone=$gone waited=$waited stillWaiting=$stillWaiting autoLetterBack=$autoLetterBack strip='$stripLine' finished=$finished files=$($got.Count)/$n diff=$diff leftovers=$leftovers"
    } catch {
        Add-StageResult -Id $id $false "ERROR $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"
        $null = Save-StageScreen "$out\error.png"
    } finally {
        if ($s) { Stop-StageCommander $s }
        Stop-StageProcsInDir $binDir
        if (Test-Path -LiteralPath $vhdPath) {
            try { Invoke-DiskPart "select vdisk file=`"$vhdPath`"`r`ndetach vdisk`r`n" 'cleanup-detach' } catch {}
        }
        Restore-StageFileDoPrefs
        $env:FILEDO_STATE_DIR = $stateWas
        Remove-StageTree $W
    }
}
