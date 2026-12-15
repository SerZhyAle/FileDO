#Requires -Version 7.0
<#
.SYNOPSIS
  Repeatable Windows x64 CLI startup, parity, recovery, ETW diagnostic, and
  Windows Sandbox first-run benchmark harness for FileDO (FILEDO-0303).
#>
[CmdletBinding()]
param(
    [ValidateSet('VerifyParity', 'HostWarm', 'Diagnostics', 'SandboxCold')]
    [string]$Mode = 'HostWarm',
    [string]$BuildA = 'temp\FILEDO-0303\build-a\filedo.exe',
    [string]$BuildB = 'temp\FILEDO-0303\build-b\filedo.exe',
    [string]$OutDir = 'temp\FILEDO-0303',
    [int]$WarmSamples = 35,
    [int]$ColdSamples = 10,
    [int]$Warmups = 3
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path $PSScriptRoot -Parent
Push-Location $repoRoot
try {
    New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
    $OutDir = (Resolve-Path -LiteralPath $OutDir).Path
    $BuildAPath = (Resolve-Path -LiteralPath $BuildA).Path
    $BuildBPath = (Resolve-Path -LiteralPath $BuildB).Path

    $probeSource = @'
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;

internal static class CliBenchProbe
{
    [StructLayout(LayoutKind.Sequential)]
    private struct PROCESS_MEMORY_COUNTERS_EX
    {
        public uint cb;
        public uint PageFaultCount;
        public UIntPtr PeakWorkingSetSize;
        public UIntPtr WorkingSetSize;
        public UIntPtr QuotaPeakPagedPoolUsage;
        public UIntPtr QuotaPagedPoolUsage;
        public UIntPtr QuotaPeakNonPagedPoolUsage;
        public UIntPtr QuotaNonPagedPoolUsage;
        public UIntPtr PagefileUsage;
        public UIntPtr PeakPagefileUsage;
        public UIntPtr PrivateUsage;
    }

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool K32GetProcessMemoryInfo(IntPtr Process, out PROCESS_MEMORY_COUNTERS_EX ppsCounters, uint cb);

    private static string JsonEscape(string s)
    {
        if (s == null) return "null";
        var sb = new StringBuilder(s.Length + 8);
        sb.Append('"');
        foreach (char c in s)
        {
            switch (c)
            {
                case '\\': sb.Append("\\\\"); break;
                case '"': sb.Append("\\\""); break;
                case '\r': sb.Append("\\r"); break;
                case '\n': sb.Append("\\n"); break;
                case '\t': sb.Append("\\t"); break;
                default:
                    if (c < 0x20) sb.AppendFormat(CultureInfo.InvariantCulture, "\\u{0:x4}", (int)c);
                    else sb.Append(c);
                    break;
            }
        }
        sb.Append('"');
        return sb.ToString();
    }

    private static void WarmupHostProcess(int count)
    {
        string cmd = Environment.GetEnvironmentVariable("ComSpec");
        if (string.IsNullOrEmpty(cmd)) cmd = "cmd.exe";
        for (int i = 0; i < count; i++)
        {
            var psi = new ProcessStartInfo(cmd, "/c exit 0")
            {
                UseShellExecute = false,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                CreateNoWindow = true
            };
            using (var p = Process.Start(psi))
            {
                p.StandardOutput.ReadToEnd();
                p.StandardError.ReadToEnd();
                p.WaitForExit(5000);
            }
        }
    }

    private static string QuoteArg(string arg)
    {
        if (string.IsNullOrEmpty(arg)) return "\"\"";
        if (arg.IndexOfAny(new[] { ' ', '\t', '"', '\n', '\r' }) < 0) return arg;
        var sb = new StringBuilder();
        sb.Append('"');
        int backslashes = 0;
        foreach (char c in arg)
        {
            if (c == '\\')
            {
                backslashes++;
            }
            else if (c == '"')
            {
                sb.Append('\\', backslashes * 2 + 1);
                sb.Append('"');
                backslashes = 0;
            }
            else
            {
                if (backslashes > 0)
                {
                    sb.Append('\\', backslashes);
                    backslashes = 0;
                }
                sb.Append(c);
            }
        }
        if (backslashes > 0) sb.Append('\\', backslashes * 2);
        sb.Append('"');
        return sb.ToString();
    }

    public static int Main(string[] args)
    {
        string exe = null;
        string marker = null;
        string outFile = null;
        string stateDir = null;
        string localAppData = null;
        string workDir = null;
        int warmup = 2;
        var targetArgs = new List<string>();

        int i = 0;
        for (; i < args.Length; i++)
        {
            string a = args[i];
            if (a == "--")
            {
                i++;
                break;
            }
            if (a == "--exe" && i + 1 < args.Length) { exe = args[++i]; continue; }
            if (a == "--marker" && i + 1 < args.Length) { marker = args[++i]; continue; }
            if (a == "--out" && i + 1 < args.Length) { outFile = args[++i]; continue; }
            if (a == "--state-dir" && i + 1 < args.Length) { stateDir = args[++i]; continue; }
            if (a == "--local-appdata" && i + 1 < args.Length) { localAppData = args[++i]; continue; }
            if (a == "--workdir" && i + 1 < args.Length) { workDir = args[++i]; continue; }
            if (a == "--warmup" && i + 1 < args.Length) { warmup = int.Parse(args[++i], CultureInfo.InvariantCulture); continue; }
            Console.Error.WriteLine("Unknown probe option: " + a);
            return 2;
        }
        for (; i < args.Length; i++) targetArgs.Add(args[i]);

        if (string.IsNullOrEmpty(exe))
        {
            Console.Error.WriteLine("--exe is required");
            return 2;
        }

        if (warmup > 0) WarmupHostProcess(warmup);

        Regex markerRx = string.IsNullOrEmpty(marker) ? null : new Regex(marker, RegexOptions.Compiled);
        var argLineBuilder = new StringBuilder();
        for (int j = 0; j < targetArgs.Count; j++)
        {
            if (j > 0) argLineBuilder.Append(' ');
            argLineBuilder.Append(QuoteArg(targetArgs[j]));
        }

        var psi = new ProcessStartInfo(exe, argLineBuilder.ToString())
        {
            UseShellExecute = false,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            CreateNoWindow = true,
            StandardOutputEncoding = Encoding.UTF8,
            StandardErrorEncoding = Encoding.UTF8
        };
        if (!string.IsNullOrEmpty(workDir)) psi.WorkingDirectory = workDir;
        if (!string.IsNullOrEmpty(stateDir)) psi.EnvironmentVariables["FILEDO_STATE_DIR"] = stateDir;
        if (!string.IsNullOrEmpty(localAppData)) psi.EnvironmentVariables["LOCALAPPDATA"] = localAppData;

        var stdoutBuf = new StringBuilder();
        var stderrBuf = new StringBuilder();
        bool markerMatched = false;
        double firstAnswerMs = -1.0;
        double exitMs = -1.0;
        int exitCode = -1;
        int pid = 0;

        ulong? peakWs = null;
        ulong? peakPrivate = null;
        uint? pageFaults = null;

        var sw = Stopwatch.StartNew();
        using (var proc = Process.Start(psi))
        {
            pid = proc.Id;
            var outThread = new Thread(() =>
            {
                string line;
                while ((line = proc.StandardOutput.ReadLine()) != null)
                {
                    if (!markerMatched)
                    {
                        bool hit = markerRx == null ? line.Length > 0 : markerRx.IsMatch(line);
                        if (hit)
                        {
                            firstAnswerMs = sw.Elapsed.TotalMilliseconds;
                            markerMatched = true;
                        }
                    }
                    stdoutBuf.AppendLine(line);
                }
            });
            var errThread = new Thread(() =>
            {
                stderrBuf.Append(proc.StandardError.ReadToEnd());
            });
            outThread.Start();
            errThread.Start();

            if (!proc.WaitForExit(30000))
            {
                try { proc.Kill(); } catch { }
                outThread.Join(2000);
                errThread.Join(2000);
                Console.Error.WriteLine("Target timed out after 30000 ms");
                return 3;
            }
            outThread.Join();
            errThread.Join();
            exitMs = sw.Elapsed.TotalMilliseconds;
            exitCode = proc.ExitCode;

            var pmc = new PROCESS_MEMORY_COUNTERS_EX();
            pmc.cb = (uint)Marshal.SizeOf(typeof(PROCESS_MEMORY_COUNTERS_EX));
            if (K32GetProcessMemoryInfo(proc.Handle, out pmc, pmc.cb))
            {
                peakWs = pmc.PeakWorkingSetSize.ToUInt64();
                peakPrivate = pmc.PeakPagefileUsage.ToUInt64();
                pageFaults = pmc.PageFaultCount;
            }
        }

        if (!markerMatched)
        {
            firstAnswerMs = exitMs;
        }

        string stdoutText = stdoutBuf.ToString();
        string shaHex;
        using (var sha = SHA256.Create())
        {
            byte[] hash = sha.ComputeHash(Encoding.UTF8.GetBytes(stdoutText));
            var hsb = new StringBuilder(hash.Length * 2);
            foreach (byte b in hash) hsb.AppendFormat(CultureInfo.InvariantCulture, "{0:x2}", b);
            shaHex = hsb.ToString();
        }

        string json = string.Format(
            CultureInfo.InvariantCulture,
            "{{\"pid\":{0},\"exitCode\":{1},\"firstAnswerMs\":{2:F3},\"exitMs\":{3:F3},\"markerMatched\":{4},\"peakWorkingSetBytes\":{5},\"peakPrivateCommitBytes\":{6},\"pageFaultCount\":{7},\"stdoutBytes\":{8},\"stderrBytes\":{9},\"stdoutSha256\":{10}}}",
            pid,
            exitCode,
            firstAnswerMs,
            exitMs,
            markerMatched ? "true" : "false",
            peakWs.HasValue ? peakWs.Value.ToString(CultureInfo.InvariantCulture) : "null",
            peakPrivate.HasValue ? peakPrivate.Value.ToString(CultureInfo.InvariantCulture) : "null",
            pageFaults.HasValue ? pageFaults.Value.ToString(CultureInfo.InvariantCulture) : "null",
            Encoding.UTF8.GetByteCount(stdoutText),
            Encoding.UTF8.GetByteCount(stderrBuf.ToString()),
            JsonEscape(shaHex)
        );

        if (!string.IsNullOrEmpty(outFile))
        {
            string dir = Path.GetDirectoryName(outFile);
            if (!string.IsNullOrEmpty(dir)) Directory.CreateDirectory(dir);
            File.WriteAllText(outFile, json + Environment.NewLine, new UTF8Encoding(false));
        }
        else
        {
            Console.WriteLine(json);
        }
        return 0;
    }
}
'@

    function Ensure-ProbeExe([string]$Dir) {
        $probeExe = Join-Path $Dir 'CliBenchProbe.exe'
        $probeCs = Join-Path $Dir 'CliBenchProbe.cs'
        Set-Content -Path $probeCs -Value $probeSource -Encoding UTF8
        $csc = 'C:\Windows\Microsoft.NET\Framework64\v4.0.30319\csc.exe'
        if (-not (Test-Path -LiteralPath $csc)) { throw "csc.exe not found at $csc" }
        $out = & $csc /nologo /optimize+ /out:$probeExe $probeCs 2>&1
        if ($LASTEXITCODE -ne 0) {
            throw "csc failed ($LASTEXITCODE): $($out | Out-String)"
        }
        return $probeExe
    }

    function Initialize-Fixtures([string]$FixtureRoot, [string]$PathRootInBatch) {
        New-Item -ItemType Directory -Force -Path $FixtureRoot | Out-Null
        $smallPath = Join-Path $FixtureRoot 'fixture-small.txt'
        $secondPath = Join-Path $FixtureRoot 'fixture-second.txt'
        $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
        # Deterministic 256-byte and 128-byte UTF-8 fixtures
        $smallText = ("FileDO-0303-small-fixture-line-0123456789ABCDEF`r`n" * 5) + "END-OF-SMALL-FIXTURE-1234567890"
        $smallBytes = $utf8NoBom.GetBytes($smallText)
        if ($smallBytes.Length -gt 256) { $smallBytes = $smallBytes[0..255] }
        elseif ($smallBytes.Length -lt 256) { $smallBytes = $smallBytes + ([byte[]](@(0x78) * (256 - $smallBytes.Length))) }
        [System.IO.File]::WriteAllBytes($smallPath, $smallBytes)

        $secondText = ("FileDO-0303-second-fixture-line-0123456789`r`n" * 2) + "END-SECOND"
        $secondBytes = $utf8NoBom.GetBytes($secondText)
        if ($secondBytes.Length -gt 128) { $secondBytes = $secondBytes[0..127] }
        elseif ($secondBytes.Length -lt 128) { $secondBytes = $secondBytes + ([byte[]](@(0x79) * (128 - $secondBytes.Length))) }
        [System.IO.File]::WriteAllBytes($secondPath, $secondBytes)

        $bSmall = Join-Path $PathRootInBatch 'fixture-small.txt'
        $bSecond = Join-Path $PathRootInBatch 'fixture-second.txt'
        $batchLines = @(
            "$bSmall short",
            "hash $bSmall",
            "$bSecond short",
            "hash $bSecond",
            "text-info $bSmall"
        )
        [System.IO.File]::WriteAllLines((Join-Path $FixtureRoot 'batch.lst'), $batchLines, $utf8NoBom)

        $emptyRoot = Join-Path $FixtureRoot 'state-empty'
        New-Item -ItemType Directory -Force -Path (Join-Path $emptyRoot 'state') | Out-Null
        New-Item -ItemType Directory -Force -Path (Join-Path $emptyRoot 'localappdata\FileDO\reveal') | Out-Null

        $popRoot = Join-Path $FixtureRoot 'state-populated'
        $popState = Join-Path $popRoot 'state'
        $popUndo = Join-Path $popState 'undo'
        $popReveal = Join-Path $popRoot 'localappdata\FileDO\reveal'
        New-Item -ItemType Directory -Force -Path $popUndo | Out-Null
        New-Item -ItemType Directory -Force -Path $popReveal | Out-Null

        # 50 representative history entries (~25 KB)
        $histEntries = @()
        $baseTs = [datetime]::Parse('2026-12-01T10:00:00Z').ToUniversalTime()
        for ($n = 1; $n -le 50; $n++) {
            $ts = $baseTs.AddMinutes($n * 15).ToString('yyyy-MM-ddTHH:mm:ssZ')
            $histEntries += [ordered]@{
                timestamp = $ts
                command = 'hash'
                target = "D:\\Fixtures\\item_$n.bin"
                operation = 'hash'
                fullCommand = "hash D:\\Fixtures\\item_$n.bin"
                parameters = @{ algo = 'sha256' }
                results = @{ hashedFiles = 1; totalBytes = 4096 }
                resultSummary = '1 file hashed'
                duration = '12ms'
                success = $true
            }
        }
        [System.IO.File]::WriteAllText((Join-Path $popState 'history.json'), ($histEntries | ConvertTo-Json -Depth 5), $utf8NoBom)

        # 10 completed undo journal runs
        for ($u = 1; $u -le 10; $u++) {
            $jLines = @(
                '{"kind":"header","runId":' + $u + ',"operation":"delete","createdAt":"2026-12-10T10:00:00Z"}',
                '{"kind":"entry","seq":1,"op":"delete","src":"D:\\Temp\\f' + $u + '.txt","phase":"done","size":128}',
                '{"kind":"finish","finishedAt":"2026-12-10T10:00:01Z","status":"done","affectedFiles":1,"affectedBytes":128}'
            )
            [System.IO.File]::WriteAllLines((Join-Path $popUndo "run-$u.jsonl"), $jLines, $utf8NoBom)
        }
        [System.IO.File]::WriteAllText((Join-Path $popReveal 'unrelated.txt'), 'keep-me', $utf8NoBom)

        return @{
            Small = $smallPath
            Second = $secondPath
            Batch = (Join-Path $FixtureRoot 'batch.lst')
            StateEmpty = $emptyRoot
            StatePopulated = $popRoot
        }
    }

    function Copy-StateTemplate([string]$TemplateRoot, [string]$DestRoot) {
        if (Test-Path -LiteralPath $DestRoot) {
            Remove-Item -LiteralPath $DestRoot -Recurse -Force
        }
        New-Item -ItemType Directory -Force -Path $DestRoot | Out-Null
        Copy-Item -LiteralPath (Join-Path $TemplateRoot 'state') -Destination $DestRoot -Recurse -Force
        Copy-Item -LiteralPath (Join-Path $TemplateRoot 'localappdata') -Destination $DestRoot -Recurse -Force
    }

    function Get-ScenarioDefs($Fix) {
        return @(
            [ordered]@{ name = 'version'; args = @('version'); marker = '^\s*version:\s+'; stateKind = 'none' },
            [ordered]@{ name = 'commands-json'; args = @('commands', '--json'); marker = '^\}$'; stateKind = 'none' },
            [ordered]@{ name = 'file-short-empty'; args = @($Fix.Small, 'short'); marker = '^\s*Modified:\s+'; stateKind = 'empty' },
            [ordered]@{ name = 'file-short-state'; args = @($Fix.Small, 'short'); marker = '^\s*Modified:\s+'; stateKind = 'populated' },
            [ordered]@{ name = 'hash-empty'; args = @('hash', $Fix.Small); marker = '^[0-9a-f]{64}\s+'; stateKind = 'empty' },
            [ordered]@{ name = 'hash-state'; args = @('hash', $Fix.Small); marker = '^[0-9a-f]{64}\s+'; stateKind = 'populated' },
            [ordered]@{ name = 'batch-empty'; args = @('from', $Fix.Batch); marker = '^Batch execution complete:\s+\d+/\d+\s+commands\s+succeeded'; stateKind = 'empty' },
            [ordered]@{ name = 'batch-state'; args = @('from', $Fix.Batch); marker = '^Batch execution complete:\s+\d+/\d+\s+commands\s+succeeded'; stateKind = 'populated' }
        )
    }

    function Get-Quantile([double[]]$Values, [double]$Q) {
        if (-not $Values -or $Values.Count -eq 0) { return $null }
        $s = @($Values | Sort-Object)
        if ($s.Count -eq 1) { return [math]::Round([double]$s[0], 3) }
        $idx = [int][math]::Ceiling($Q * $s.Count) - 1
        $idx = [math]::Max(0, [math]::Min($s.Count - 1, $idx))
        return [math]::Round([double]$s[$idx], 3)
    }

    function Get-Median([double[]]$Values) {
        if (-not $Values -or $Values.Count -eq 0) { return $null }
        $s = @($Values | Sort-Object)
        $n = $s.Count
        if ($n % 2 -eq 1) { return [math]::Round([double]$s[[int]($n / 2)], 3) }
        return [math]::Round(([double]$s[$n / 2 - 1] + [double]$s[$n / 2]) / 2.0, 3)
    }

    function Normalize-CliOutput([string]$Text) {
        $t = $Text -replace '\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}', '<TS>'
        $t = $t -replace 'Duration: [^\r\n]+', 'Duration: <DUR>'
        $t = $t -replace '"requestId":"[^"]+"', '"requestId":"<ID>"'
        return $t
    }

    $probeExe = Ensure-ProbeExe $OutDir
    $fixturesHost = Initialize-Fixtures (Join-Path $OutDir 'fixtures') (Join-Path $OutDir 'fixtures')

    if ($Mode -eq 'VerifyParity') {
        $verifyDir = Join-Path $OutDir 'verify-parity'
        New-Item -ItemType Directory -Force -Path $verifyDir | Out-Null
        $results = [System.Collections.Generic.List[string]]::new()
        $failCount = 0

        function Invoke-Captured([string]$Exe, [string[]]$CmdArgs, [string]$StateDir, [string]$LocalApp) {
            $psi = [System.Diagnostics.ProcessStartInfo]::new($Exe)
            foreach ($a in $CmdArgs) { [void]$psi.ArgumentList.Add($a) }
            $psi.UseShellExecute = $false
            $psi.RedirectStandardOutput = $true
            $psi.RedirectStandardError = $true
            $psi.CreateNoWindow = $true
            $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
            $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
            if ($StateDir) { $psi.EnvironmentVariables['FILEDO_STATE_DIR'] = $StateDir }
            if ($LocalApp) { $psi.EnvironmentVariables['LOCALAPPDATA'] = $LocalApp }
            $proc = [System.Diagnostics.Process]::Start($psi)
            try {
                $errTask = $proc.StandardError.ReadToEndAsync()
                $stdout = $proc.StandardOutput.ReadToEnd()
                $proc.WaitForExit()
                $stderr = $errTask.GetAwaiter().GetResult()
                return @{ Code = $proc.ExitCode; Stdout = $stdout; Stderr = $stderr; Out = ($stdout + $stderr) }
            } finally {
                $proc.Dispose()
            }
        }

        $parityCases = @(
            @{ name = 'version'; args = @('version') },
            @{ name = 'version-json'; args = @('version', '--json') },
            @{ name = 'commands'; args = @('commands') },
            @{ name = 'commands-json'; args = @('commands', '--json') },
            @{ name = 'file-short'; args = @($fixturesHost.Small, 'short', '--no-history') },
            @{ name = 'file-short-json'; args = @($fixturesHost.Small, 'short', '--json', '--no-history') },
            @{ name = 'hash'; args = @('hash', $fixturesHost.Small, '--no-history') },
            @{ name = 'hash-json'; args = @('hash', $fixturesHost.Small, '--json', '--no-history') },
            @{ name = 'batch'; args = @('from', $fixturesHost.Batch, '--no-history') },
            @{ name = 'short-help'; args = @('?') },
            @{ name = 'full-help'; args = @('help') },
            @{ name = 'unknown-verb'; args = @('unknown_verb_0303', '--no-history') }
        )

        foreach ($pc in $parityCases) {
            $envA = Join-Path $verifyDir 'envA'
            $envB = Join-Path $verifyDir 'envB'
            Copy-StateTemplate $fixturesHost.StateEmpty $envA
            Copy-StateTemplate $fixturesHost.StateEmpty $envB
            $resA = Invoke-Captured $BuildAPath $pc.args (Join-Path $envA 'state') (Join-Path $envA 'localappdata')
            $resB = Invoke-Captured $BuildBPath $pc.args (Join-Path $envB 'state') (Join-Path $envB 'localappdata')
            $normOutA = Normalize-CliOutput $resA.Stdout
            $normOutB = Normalize-CliOutput $resB.Stdout
            $normErrA = Normalize-CliOutput $resA.Stderr
            $normErrB = Normalize-CliOutput $resB.Stderr
            $ok = ($resA.Code -eq $resB.Code) -and ($normOutA -ceq $normOutB) -and ($normErrA -ceq $normErrB)
            if (-not $ok) {
                $failCount++
                $results.Add("FAIL parity/$($pc.name): codeA=$($resA.Code) codeB=$($resB.Code) eqOut=$($normOutA -ceq $normOutB) eqErr=$($normErrA -ceq $normErrB)")
            } else {
                $results.Add("PASS parity/$($pc.name): exit=$($resB.Code)")
            }
        }

        # --events parity
        $evA = Join-Path $verifyDir 'eventsA.jsonl'
        $evB = Join-Path $verifyDir 'eventsB.jsonl'
        Remove-Item $evA, $evB -Force -ErrorAction SilentlyContinue
        $rEvA = Invoke-Captured $BuildAPath @('hash', $fixturesHost.Small, '--no-history', '--events', $evA) (Join-Path $verifyDir 'envA\state') (Join-Path $verifyDir 'envA\localappdata')
        $rEvB = Invoke-Captured $BuildBPath @('hash', $fixturesHost.Small, '--no-history', '--events', $evB) (Join-Path $verifyDir 'envB\state') (Join-Path $verifyDir 'envB\localappdata')
        $evLinesA = @(Get-Content $evA | ForEach-Object { $_ | ConvertFrom-Json })
        $evLinesB = @(Get-Content $evB | ForEach-Object { $_ | ConvertFrom-Json })
        $resEvA = $evLinesA | Where-Object { $_.kind -eq 'result' } | Select-Object -Last 1
        $resEvB = $evLinesB | Where-Object { $_.kind -eq 'result' } | Select-Object -Last 1
        if ($rEvA.Code -eq 0 -and $rEvB.Code -eq 0 -and $evLinesA.Count -eq $evLinesB.Count -and $resEvA.data.verdict -eq $resEvB.data.verdict) {
            $results.Add("PASS parity/events: count=$($evLinesB.Count) verdict=$($resEvB.data.verdict)")
        } else {
            $failCount++
            $results.Add("FAIL parity/events: codeA=$($rEvA.Code) codeB=$($rEvB.Code)")
        }

        # --stop-file cancellation parity
        $stopFile = Join-Path $verifyDir 'stop.flag'
        Set-Content -Path $stopFile -Value 'stop' -Encoding ASCII
        $rStA = Invoke-Captured $BuildAPath @('from', $fixturesHost.Batch, '--no-history', '--stop-file', $stopFile) (Join-Path $verifyDir 'envA\state') (Join-Path $verifyDir 'envA\localappdata')
        $rStB = Invoke-Captured $BuildBPath @('from', $fixturesHost.Batch, '--no-history', '--stop-file', $stopFile) (Join-Path $verifyDir 'envB\state') (Join-Path $verifyDir 'envB\localappdata')
        if ($rStA.Code -eq $rStB.Code -and $rStB.Code -ne 0) {
            $results.Add("PASS parity/stop-file: exit=$($rStB.Code)")
        } else {
            $failCount++
            $results.Add("FAIL parity/stop-file: codeA=$($rStA.Code) codeB=$($rStB.Code)")
        }

        # Synthetic stale and active recovery artifacts (reveal sandbox + undo journal)
        $recRoot = Join-Path $verifyDir 'recovery'
        Copy-StateTemplate $fixturesHost.StateEmpty $recRoot
        $revRoot = Join-Path $recRoot 'localappdata\FileDO\reveal'
        $staleDir = Join-Path $revRoot 'rv-stale-0303'
        New-Item -ItemType Directory -Force -Path $staleDir | Out-Null
        Set-Content -Path (Join-Path $staleDir 'secret.txt') -Value 'stale' -Encoding ASCII
        Set-Content -Path ($staleDir + '.lock') -Value '' -Encoding ASCII

        $activeDir = Join-Path $revRoot 'rv-active-0303'
        New-Item -ItemType Directory -Force -Path $activeDir | Out-Null
        Set-Content -Path (Join-Path $activeDir 'secret.txt') -Value 'active' -Encoding ASCII
        $activeLockPath = $activeDir + '.lock'
        $lockStream = [System.IO.File]::Open($activeLockPath, [System.IO.FileMode]::OpenOrCreate, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)

        $undoDir = Join-Path $recRoot 'state\undo'
        New-Item -ItemType Directory -Force -Path $undoDir | Out-Null
        $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
        # Stale undo journal (dead PID 999999)
        [System.IO.File]::WriteAllText((Join-Path $undoDir 'active-1'), '999999', $utf8NoBom)
        [System.IO.File]::WriteAllLines((Join-Path $undoDir 'run-1.jsonl'), @(
            '{"kind":"header","runId":1,"operation":"delete","createdAt":"2026-12-14T10:00:00Z"}',
            '{"kind":"entry","seq":1,"op":"delete","src":"Z:\\nonexistent\\missing-0303.txt","phase":"intent","size":10}'
        ), $utf8NoBom)
        # Active undo journal (current PID)
        [System.IO.File]::WriteAllText((Join-Path $undoDir 'active-2'), "$PID", $utf8NoBom)
        [System.IO.File]::WriteAllLines((Join-Path $undoDir 'run-2.jsonl'), @(
            '{"kind":"header","runId":2,"operation":"delete","createdAt":"2026-12-14T10:05:00Z"}',
            '{"kind":"entry","seq":1,"op":"delete","src":"Z:\\nonexistent\\active-0303.txt","phase":"intent","size":10}'
        ), $utf8NoBom)

        try {
            $rRec = Invoke-Captured $BuildBPath @($fixturesHost.Small, 'short') (Join-Path $recRoot 'state') (Join-Path $recRoot 'localappdata')
            $staleGone = -not (Test-Path -LiteralPath $staleDir)
            $activeKept = Test-Path -LiteralPath $activeDir
            $staleUndoGone = -not (Test-Path -LiteralPath (Join-Path $undoDir 'active-1'))
            $staleUndoInter = (Get-Content (Join-Path $undoDir 'run-1.jsonl') -Raw) -match '"status":"interrupted"'
            $activeUndoKept = Test-Path -LiteralPath (Join-Path $undoDir 'active-2')
            if ($rRec.Code -eq 0 -and $staleGone -and $activeKept -and $staleUndoGone -and $staleUndoInter -and $activeUndoKept) {
                $results.Add("PASS recovery/stale-and-active: reveal stale reclaimed, reveal active kept, undo active-1 interrupted, undo active-2 kept")
            } else {
                $failCount++
                $results.Add("FAIL recovery/stale-and-active: code=$($rRec.Code) staleGone=$staleGone activeKept=$activeKept undoGone=$staleUndoGone undoInter=$staleUndoInter undoActiveKept=$activeUndoKept")
            }
        } finally {
            $lockStream.Dispose()
        }

        # Companion launcher compatibility (filedo_check, filedo_fill, filedo_test delegating to Build B filedo.exe)
        $compatDir = Join-Path $OutDir 'compat'
        $compatCleanTarget = Join-Path $compatDir 'empty-target'
        New-Item -ItemType Directory -Force -Path $compatCleanTarget | Out-Null
        Copy-Item -LiteralPath $BuildBPath -Destination (Join-Path $compatDir 'filedo.exe') -Force
        $compatCases = @(
            @{ exe = 'filedo_check.exe'; args = @($fixturesHost.Small, '--no-history') },
            @{ exe = 'filedo_fill.exe'; args = @($compatCleanTarget, 'clean', '--yes', '--no-history') },
            @{ exe = 'filedo_test.exe'; args = @($compatCleanTarget, 'clean', '--yes', '--no-history') }
        )
        foreach ($cc in $compatCases) {
            $comp = $cc.exe
            $srcComp = Join-Path $repoRoot "dist\bin\$comp"
            $dstComp = Join-Path $compatDir $comp
            Copy-Item -LiteralPath $srcComp -Destination $dstComp -Force
            $cRes = Invoke-Captured $dstComp $cc.args (Join-Path $compatDir 'state') (Join-Path $compatDir 'localappdata')
            $compCode = $cRes.Code
            $compOut = $cRes.Out
            if ($compCode -eq 0 -and $compOut -match 'FileDO 2612141200') {
                $results.Add("PASS compat/${comp}: delegated to Build B (exit=$compCode)")
            } else {
                $failCount++
                $results.Add("FAIL compat/${comp}: exit=$compCode matchedVersion=$($compOut -match 'FileDO 2612141200')")
            }
        }

        $results | ForEach-Object { Write-Output $_ }
        if ($failCount -gt 0) { exit 1 }
        exit 0
    }

    if ($Mode -eq 'HostWarm') {
        $samplesFile = Join-Path $OutDir 'host-warm-samples.jsonl'
        $summaryFile = Join-Path $OutDir 'host-warm-summary.json'
        if (Test-Path -LiteralPath $samplesFile) { Remove-Item -LiteralPath $samplesFile -Force }

        $scenarios = Get-ScenarioDefs $fixturesHost
        $envA = Join-Path $OutDir 'host-env-a'
        $envB = Join-Path $OutDir 'host-env-b'

        function Invoke-ProbeOne($BuildName, $ExePath, $Scenario, $SampleIndex, $EnvRoot) {
            $stateDir = ''
            $localApp = ''
            if ($Scenario.stateKind -eq 'empty') {
                Copy-StateTemplate $fixturesHost.StateEmpty $EnvRoot
                $stateDir = Join-Path $EnvRoot 'state'
                $localApp = Join-Path $EnvRoot 'localappdata'
            } elseif ($Scenario.stateKind -eq 'populated') {
                Copy-StateTemplate $fixturesHost.StatePopulated $EnvRoot
                $stateDir = Join-Path $EnvRoot 'state'
                $localApp = Join-Path $EnvRoot 'localappdata'
            }
            $probeArgs = @('--exe', $ExePath, '--marker', $Scenario.marker, '--warmup', '2')
            if ($stateDir) { $probeArgs += @('--state-dir', $stateDir, '--local-appdata', $localApp) }
            $probeArgs += '--'
            $probeArgs += $Scenario.args
            $raw = & $probeExe @probeArgs
            if ($LASTEXITCODE -ne 0) { throw "CliBenchProbe failed ($LASTEXITCODE) on $BuildName $($Scenario.name)" }
            $obj = $raw | ConvertFrom-Json
            if ($obj.exitCode -ne 0 -or -not $obj.markerMatched) {
                throw "Target failed on $BuildName $($Scenario.name) sample ${SampleIndex}: exitCode=$($obj.exitCode) markerMatched=$($obj.markerMatched)"
            }
            return [ordered]@{
                series = 'host-warm'
                scenario = $Scenario.name
                build = $BuildName
                sample = $SampleIndex
                firstAnswerMs = [double]$obj.firstAnswerMs
                exitMs = [double]$obj.exitMs
                peakWorkingSetBytes = $obj.peakWorkingSetBytes
                peakPrivateCommitBytes = $obj.peakPrivateCommitBytes
                pageFaultCount = $obj.pageFaultCount
                exitCode = $obj.exitCode
                stdoutSha256 = $obj.stdoutSha256
            }
        }

        $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
        foreach ($sc in $scenarios) {
            Write-Host "HostWarm scenario: $($sc.name) ($Warmups warmups + $WarmSamples interleaved samples)..."
            for ($w = 1; $w -le $Warmups; $w++) {
                $null = Invoke-ProbeOne 'A' $BuildAPath $sc (-$w) $envA
                $null = Invoke-ProbeOne 'B' $BuildBPath $sc (-$w) $envB
            }
            for ($s = 1; $s -le $WarmSamples; $s++) {
                $order = if ($s % 2 -eq 1) {
                    @(@{ b = 'A'; p = $BuildAPath; e = $envA }, @{ b = 'B'; p = $BuildBPath; e = $envB })
                } else {
                    @(@{ b = 'B'; p = $BuildBPath; e = $envB }, @{ b = 'A'; p = $BuildAPath; e = $envA })
                }
                foreach ($item in $order) {
                    $rec = Invoke-ProbeOne $item.b $item.p $sc $s $item.e
                    $line = ($rec | ConvertTo-Json -Compress) + "`n"
                    [System.IO.File]::AppendAllText($samplesFile, $line, $utf8NoBom)
                }
            }
        }

        # Summarize
        $all = @(Get-Content $samplesFile | ForEach-Object { $_ | ConvertFrom-Json })
        $summaryRows = @()
        foreach ($sc in $scenarios) {
            $aRows = @($all | Where-Object { $_.scenario -eq $sc.name -and $_.build -eq 'A' })
            $bRows = @($all | Where-Object { $_.scenario -eq $sc.name -and $_.build -eq 'B' })
            $aFirst = [double[]]@($aRows | ForEach-Object { [double]$_.firstAnswerMs })
            $bFirst = [double[]]@($bRows | ForEach-Object { [double]$_.firstAnswerMs })
            $aExit = [double[]]@($aRows | ForEach-Object { [double]$_.exitMs })
            $bExit = [double[]]@($bRows | ForEach-Object { [double]$_.exitMs })
            $aWs = [double[]]@($aRows | Where-Object { $null -ne $_.peakWorkingSetBytes } | ForEach-Object { [double]$_.peakWorkingSetBytes })
            $bWs = [double[]]@($bRows | Where-Object { $null -ne $_.peakWorkingSetBytes } | ForEach-Object { [double]$_.peakWorkingSetBytes })
            $aPriv = [double[]]@($aRows | Where-Object { $null -ne $_.peakPrivateCommitBytes } | ForEach-Object { [double]$_.peakPrivateCommitBytes })
            $bPriv = [double[]]@($bRows | Where-Object { $null -ne $_.peakPrivateCommitBytes } | ForEach-Object { [double]$_.peakPrivateCommitBytes })

            $aP50 = Get-Median $aExit
            $bP50 = Get-Median $bExit
            $aP95 = Get-Quantile $aExit 0.95
            $bP95 = Get-Quantile $bExit 0.95
            $deltaP95 = [math]::Round($aP95 - $bP95, 3)
            $pctP95 = if ($aP95 -gt 0) { [math]::Round(100.0 * $deltaP95 / $aP95, 2) } else { 0.0 }

            $summaryRows += [pscustomobject][ordered]@{
                scenario = $sc.name
                n = $aRows.Count
                A_firstMedMs = Get-Median $aFirst
                A_firstP95Ms = Get-Quantile $aFirst 0.95
                A_exitMedMs = $aP50
                A_exitP95Ms = $aP95
                B_firstMedMs = Get-Median $bFirst
                B_firstP95Ms = Get-Quantile $bFirst 0.95
                B_exitMedMs = $bP50
                B_exitP95Ms = $bP95
                p95ReductionMs = $deltaP95
                p95ReductionPct = $pctP95
                A_peakWsMedBytes = Get-Median $aWs
                B_peakWsMedBytes = Get-Median $bWs
                A_peakPrivMedBytes = Get-Median $aPriv
                B_peakPrivMedBytes = Get-Median $bPriv
            }
        }
        $summaryObj = [ordered]@{
            series = 'host-warm'
            osVersion = [System.Environment]::OSVersion.VersionString
            samplesPerBuildScenario = $WarmSamples
            warmups = $Warmups
            rows = $summaryRows
        }
        $summaryObj | ConvertTo-Json -Depth 6 | Set-Content -Path $summaryFile -Encoding UTF8
        $summaryRows | Format-Table scenario, A_exitMedMs, A_exitP95Ms, B_exitMedMs, B_exitP95Ms, p95ReductionMs, p95ReductionPct -AutoSize | Out-String | Write-Output
        exit 0
    }

    if ($Mode -eq 'Diagnostics' -or $Mode -eq 'SandboxCold') {
        $wsb = Get-Command wsb -ErrorAction SilentlyContinue
        if (-not $wsb) { throw 'wsb.exe not found on PATH' }

        function Start-SandboxWithRetry {
            $raw = (& wsb start --raw) -join "`n"
            if ($LASTEXITCODE -ne 0) { throw "wsb start failed ($LASTEXITCODE): $raw" }
            $obj = $raw | ConvertFrom-Json
            if (-not $obj.Id) { throw "wsb start returned no Id: $raw" }
            return [string]$obj.Id
        }

        function Wait-SandboxReady([string]$Id, [int]$TimeoutSec = 90) {
            $deadline = (Get-Date).AddSeconds($TimeoutSec)
            while ((Get-Date) -lt $deadline) {
                $null = & wsb exec --id $Id -r System -c "cmd.exe /c echo ready > nul" 2>&1
                if ($LASTEXITCODE -eq 0) { return }
                Start-Sleep -Milliseconds 1500
            }
            throw "Sandbox $Id did not become ready within $TimeoutSec s"
        }

        function Invoke-SandboxExec([string]$Id, [string]$Command) {
            $out = & wsb exec --id $Id -r System -c $Command 2>&1
            $code = $LASTEXITCODE
            if ($code -ne 0) {
                throw "wsb exec failed (exit $code) for: $Command`n$($out | Out-String)"
            }
        }

        function Restart-Sandbox([string]$Id) {
            $sw = [System.Diagnostics.Stopwatch]::StartNew()
            $null = & wsb exec --id $Id -r System -c "shutdown.exe /r /t 0" 2>&1
            $sawDisconnect = $false
            $discDeadline = (Get-Date).AddSeconds(30)
            while ((Get-Date) -lt $discDeadline) {
                Start-Sleep -Milliseconds 1000
                $null = & wsb exec --id $Id -r System -c "cmd.exe /c echo up > nul" 2>&1
                if ($LASTEXITCODE -ne 0) {
                    $sawDisconnect = $true
                    break
                }
            }
            if (-not $sawDisconnect) {
                throw "Sandbox $Id did not disconnect after shutdown /r /t 0 within 30 s"
            }
            Wait-SandboxReady $Id 90
            $sw.Stop()
            return [math]::Round($sw.Elapsed.TotalSeconds, 2)
        }

        $shareDir = Join-Path $OutDir 'sandbox-share'
        if (Test-Path -LiteralPath $shareDir) { Remove-Item -LiteralPath $shareDir -Recurse -Force }
        New-Item -ItemType Directory -Force -Path $shareDir | Out-Null
        Copy-Item -LiteralPath $BuildAPath -Destination (Join-Path $shareDir 'filedo-a.exe') -Force
        Copy-Item -LiteralPath $BuildBPath -Destination (Join-Path $shareDir 'filedo-b.exe') -Force
        Copy-Item -LiteralPath $probeExe -Destination (Join-Path $shareDir 'CliBenchProbe.exe') -Force
        $sbFixtures = Initialize-Fixtures (Join-Path $shareDir 'fixtures') 'C:\bench\fixtures'

        if ($Mode -eq 'Diagnostics') {
            $diagFile = Join-Path $OutDir 'diagnostics.txt'
            $diagSb = [System.Text.StringBuilder]::new()
            [void]$diagSb.AppendLine('=== HOST GODEBUG=inittrace=1 (Build A vs Build B, warm) ===')
            foreach ($pair in @(@{ name = 'Build A'; exe = $BuildAPath }, @{ name = 'Build B'; exe = $BuildBPath })) {
                foreach ($cmdArgs in @(@('version'), @($fixturesHost.Small, 'short', '--no-history'))) {
                    [void]$diagSb.AppendLine("--- $($pair.name): $($cmdArgs -join ' ') ---")
                    $oldDbg = $env:GODEBUG
                    $env:GODEBUG = 'inittrace=1'
                    try {
                        $traceOut = (& $pair.exe @cmdArgs 2>&1 | Out-String)
                    } finally {
                        if ($null -eq $oldDbg) { Remove-Item Env:GODEBUG -ErrorAction SilentlyContinue } else { $env:GODEBUG = $oldDbg }
                    }
                    foreach ($line in ($traceOut -split "`r?`n")) {
                        if ($line -match '^init ' -and ($line -notmatch '0 ms clock, 0 bytes' -or $line -match 'mime|main|vdisk|net')) {
                            [void]$diagSb.AppendLine($line)
                        }
                    }
                }
            }

            $sbId = Start-SandboxWithRetry
            try {
                Write-Host "Started sandbox $sbId for diagnostics..."
                & wsb share --id $sbId -f $shareDir -s 'C:\in' --allow-write | Out-Null
                if ($LASTEXITCODE -ne 0) { throw "wsb share failed ($LASTEXITCODE)" }
                Wait-SandboxReady $sbId 60

                Invoke-SandboxExec $sbId 'cmd.exe /c mkdir C:\bench\fixtures & copy /Y C:\in\filedo-a.exe C:\bench\filedo-a.exe & copy /Y C:\in\filedo-b.exe C:\bench\filedo-b.exe & copy /Y C:\in\CliBenchProbe.exe C:\bench\CliBenchProbe.exe & xcopy /E /I /Y C:\in\fixtures C:\bench\fixtures > nul'
                $bootSec = Restart-Sandbox $sbId
                [void]$diagSb.AppendLine("")
                [void]$diagSb.AppendLine("=== SANDBOX REBOOT CYCLE: ${bootSec}s ===")

                # In-sandbox cold inittrace + ETW via wpr
                $innerDiag = @'
$ErrorActionPreference = 'Continue'
$out = [System.Text.StringBuilder]::new()
[void]$out.AppendLine('=== SANDBOX OS & ENV ===')
[void]$out.AppendLine((Get-CimInstance Win32_OperatingSystem | Select-Object Caption, Version, BuildNumber | Out-String))
[void]$out.AppendLine("User: $(whoami)")

[void]$out.AppendLine('=== SANDBOX GODEBUG=inittrace=1 ===')
foreach ($pair in @(@{n='Build A';p='C:\bench\filedo-a.exe'},@{n='Build B';p='C:\bench\filedo-b.exe'})) {
  foreach ($line in @("version", "C:\bench\fixtures\fixture-small.txt short --no-history")) {
    [void]$out.AppendLine("--- $($pair.n): $line ---")
    $env:GODEBUG = 'inittrace=1'
    $parts = $line -split ' '
    $t = (& $pair.p @parts 2>&1 | Out-String)
    Remove-Item Env:GODEBUG -ErrorAction SilentlyContinue
    foreach ($l in ($t -split "`r?`n")) {
      if ($l -match '^init ' -and ($l -notmatch '0 ms clock, 0 bytes' -or $l -match 'mime|main|vdisk|net')) {
        [void]$out.AppendLine($l)
      }
    }
  }
}

[void]$out.AppendLine('=== SANDBOX ETW (WPR GeneralProfile) ===')
$env:FILEDO_STATE_DIR = 'C:\bench\fixtures\state-populated\state'
$env:LOCALAPPDATA = 'C:\bench\fixtures\state-populated\localappdata'
& wpr.exe -cancel 2>&1 | Out-Null
& wpr.exe -start GeneralProfile -filemode 2>&1 | Out-String | ForEach-Object { [void]$out.AppendLine("wpr start: $($_.Trim())") }
$etwRecords = @()
foreach ($b in @(@{name='A';exe='C:\bench\filedo-a.exe'},@{name='B';exe='C:\bench\filedo-b.exe'})) {
  foreach ($sc in @(
    @{n='version';a=@('version');m='^\s*version:'},
    @{n='file-short';a=@('C:\bench\fixtures\fixture-small.txt','short','--no-history');m='^\s*Modified:'},
    @{n='hash';a=@('hash','C:\bench\fixtures\fixture-small.txt','--no-history');m='^[0-9a-f]{64}\s+'},
    @{n='batch';a=@('from','C:\bench\fixtures\batch.lst','--no-history');m='^Batch execution complete:'}
  )) {
    $resJson = & C:\bench\CliBenchProbe.exe --exe $b.exe --marker $sc.m --warmup 0 -- @($sc.a)
    $etwRecords += "$($b.name)|$($sc.n)|$resJson"
  }
}
& wpr.exe -stop C:\in\etw-diag.etl 2>&1 | Out-String | ForEach-Object { [void]$out.AppendLine("wpr stop: $($_.Trim())") }
[void]$out.AppendLine('=== ETW TRACED INVOCATIONS ===')
foreach ($r in $etwRecords) { [void]$out.AppendLine($r) }
$out.ToString() | Set-Content C:\in\sb-diag.txt -Encoding UTF8
'@
                Set-Content -Path (Join-Path $shareDir 'run-diag.ps1') -Value $innerDiag -Encoding UTF8
                Invoke-SandboxExec $sbId 'powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\in\run-diag.ps1'

                if (Test-Path (Join-Path $shareDir 'sb-diag.txt')) {
                    [void]$diagSb.AppendLine((Get-Content (Join-Path $shareDir 'sb-diag.txt') -Raw))
                }
            } finally {
                & wsb stop --id $sbId 2>&1 | Out-Null
            }

            # Export ETW details on host using xperf if etw-diag.etl exists
            $etlPath = Join-Path $shareDir 'etw-diag.etl'
            if (Test-Path -LiteralPath $etlPath) {
                $etwTxt = Join-Path $OutDir 'etw-xperf-summary.txt'
                $xperf = Get-Command xperf -ErrorAction SilentlyContinue
                if ($xperf) {
                    $sbText = Get-Content (Join-Path $shareDir 'sb-diag.txt') -Raw
                    $pids = [regex]::Matches($sbText, '"pid":(\d+)') | ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique
                    [void]$diagSb.AppendLine("=== XPERF ETW SUMMARY FOR PIDs: $($pids -join ', ') ===")
                    $xOut = & xperf -i $etlPath -o $etwTxt -a process -withcmdline 2>&1
                    if ($LASTEXITCODE -eq 0 -and (Test-Path $etwTxt)) {
                        $procLines = Get-Content $etwTxt | Where-Object { $_ -match 'filedo-[ab]\.exe' }
                        foreach ($pl in $procLines) { [void]$diagSb.AppendLine("proc: $pl") }
                    } else {
                        [void]$diagSb.AppendLine("xperf process action failed/unavailable ($LASTEXITCODE)")
                    }
                    $imgTxt = Join-Path $OutDir 'etw-xperf-images.txt'
                    $xImg = & xperf -i $etlPath -o $imgTxt -a imageload 2>&1
                    if ($LASTEXITCODE -eq 0 -and (Test-Path $imgTxt)) {
                        $imgLines = Get-Content $imgTxt | Where-Object { $_ -match 'filedo-[ab]\.exe' } | Select-Object -First 40
                        foreach ($il in $imgLines) { [void]$diagSb.AppendLine("img: $il") }
                    }
                    $dskTxt = Join-Path $OutDir 'etw-xperf-diskio.txt'
                    $xDsk = & xperf -i $etlPath -o $dskTxt -a diskio -detail 2>&1
                    if ($LASTEXITCODE -eq 0 -and (Test-Path $dskTxt)) {
                        $dskLines = Get-Content $dskTxt | Where-Object { $_ -match 'filedo-[ab]\.exe' } | Select-Object -First 40
                        foreach ($dl in $dskLines) { [void]$diagSb.AppendLine("diskio: $dl") }
                    }
                } else {
                    [void]$diagSb.AppendLine("xperf unavailable on host")
                }
            }
            $diagSb.ToString() | Set-Content -Path $diagFile -Encoding UTF8
            Write-Host "Diagnostics written to $diagFile (reboot cycle ${bootSec}s)"
            exit 0
        }

        if ($Mode -eq 'SandboxCold') {
            $coldFile = Join-Path $OutDir 'sandbox-cold-samples.jsonl'
            $coldSummaryFile = Join-Path $OutDir 'sandbox-cold-summary.json'
            if (Test-Path -LiteralPath $coldFile) { Remove-Item -LiteralPath $coldFile -Force }

            $coldScenarios = @(
                [ordered]@{ name = 'version'; args = @('version'); marker = '^\s*version:\s+'; usesState = $false },
                [ordered]@{ name = 'file-short-state'; args = @('C:\bench\fixtures\fixture-small.txt', 'short'); marker = '^\s*Modified:\s+'; usesState = $true },
                [ordered]@{ name = 'hash-state'; args = @('hash', 'C:\bench\fixtures\fixture-small.txt'); marker = '^[0-9a-f]{64}\s+'; usesState = $true },
                [ordered]@{ name = 'batch-state'; args = @('from', 'C:\bench\fixtures\batch.lst'); marker = '^Batch\sexecution\scomplete:\s+\d+/\d+\s+commands\s+succeeded'; usesState = $true }
            )

            $sbId = Start-SandboxWithRetry
            $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
            try {
                Write-Host "Started sandbox $sbId for SandboxCold ($ColdSamples samples x $($coldScenarios.Count) scenarios x 2 builds = $($ColdSamples * $coldScenarios.Count * 2) restarts)..."
                & wsb share --id $sbId -f $shareDir -s 'C:\in' --allow-write | Out-Null
                if ($LASTEXITCODE -ne 0) { throw "wsb share failed ($LASTEXITCODE)" }
                Wait-SandboxReady $sbId 60

                # Stage binaries, fixtures, and pre-populated disposable state dirs per sample BEFORE discard reboot
                $setupScript = @'
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path 'C:\bench\fixtures', 'C:\bench\envs' | Out-Null
Copy-Item 'C:\in\filedo-a.exe' 'C:\bench\filedo-a.exe' -Force
Copy-Item 'C:\in\filedo-b.exe' 'C:\bench\filedo-b.exe' -Force
Copy-Item 'C:\in\CliBenchProbe.exe' 'C:\bench\CliBenchProbe.exe' -Force
Copy-Item 'C:\in\fixtures\*' 'C:\bench\fixtures\' -Recurse -Force
for ($s = 1; $s -le __COLD_SAMPLES__; $s++) {
  foreach ($b in @('A','B')) {
    foreach ($sc in @('file-short-state','hash-state','batch-state')) {
      $dst = "C:\bench\envs\${sc}_${b}_${s}"
      New-Item -ItemType Directory -Force -Path $dst | Out-Null
      Copy-Item 'C:\bench\fixtures\state-populated\state' $dst -Recurse -Force
      Copy-Item 'C:\bench\fixtures\state-populated\localappdata' $dst -Recurse -Force
    }
  }
}
'@
                $setupScript = $setupScript.Replace('__COLD_SAMPLES__', "$ColdSamples")
                Set-Content -Path (Join-Path $shareDir 'setup-bench.ps1') -Value $setupScript -Encoding UTF8
                Invoke-SandboxExec $sbId 'powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\in\setup-bench.ps1'

                # Discard reboot so copied files are cold on disk before sample 1
                $discardSec = Restart-Sandbox $sbId
                Write-Host "Discard reboot completed in ${discardSec}s"

                $stepNum = 0
                $totalRestarts = $ColdSamples * $coldScenarios.Count * 2
                for ($s = 1; $s -le $ColdSamples; $s++) {
                    foreach ($sc in $coldScenarios) {
                        $order = if ($s % 2 -eq 1) { @('A', 'B') } else { @('B', 'A') }
                        foreach ($b in $order) {
                            $stepNum++
                            $exeInSb = if ($b -eq 'A') { 'C:\bench\filedo-a.exe' } else { 'C:\bench\filedo-b.exe' }
                            $outJsonSb = 'C:\in\one-result.json'
                            $outJsonHost = Join-Path $shareDir 'one-result.json'
                            if (Test-Path -LiteralPath $outJsonHost) { Remove-Item -LiteralPath $outJsonHost -Force }

                            $stateFlags = ''
                            if ($sc.usesState) {
                                $envDir = "C:\bench\envs\$($sc.name)_${b}_${s}"
                                $stateFlags = "--state-dir `"$envDir\state`" --local-appdata `"$envDir\localappdata`""
                            }
                            $cmdArgsJoined = ($sc.args | ForEach-Object { if ($_ -match '\s') { "`"$_`"" } else { $_ } }) -join ' '
                            $cmd = "C:\bench\CliBenchProbe.exe --exe $exeInSb --marker `"$($sc.marker)`" --warmup 2 --out $outJsonSb $stateFlags -- $cmdArgsJoined"

                            Invoke-SandboxExec $sbId $cmd
                            $rawOne = Get-Content -LiteralPath $outJsonHost -Raw
                            $obj = $rawOne | ConvertFrom-Json
                            if ($obj.exitCode -ne 0 -or -not $obj.markerMatched) {
                                throw "Sandbox sample failed ($($sc.name) $b #$s): $rawOne"
                            }

                            $rec = [ordered]@{
                                series = 'sandbox-first-run'
                                scenario = $sc.name
                                build = $b
                                sample = $s
                                firstAnswerMs = [double]$obj.firstAnswerMs
                                exitMs = [double]$obj.exitMs
                                peakWorkingSetBytes = $obj.peakWorkingSetBytes
                                peakPrivateCommitBytes = $obj.peakPrivateCommitBytes
                                pageFaultCount = $obj.pageFaultCount
                                exitCode = $obj.exitCode
                                stdoutSha256 = $obj.stdoutSha256
                            }
                            [System.IO.File]::AppendAllText($coldFile, (($rec | ConvertTo-Json -Compress) + "`n"), $utf8NoBom)

                            if ($stepNum -lt $totalRestarts) {
                                $rSec = Restart-Sandbox $sbId
                                if ($stepNum % 10 -eq 0 -or $stepNum -eq 1) {
                                    Write-Host ("  [{0}/{1}] {2} {3} #{4}: exitMs={5} ms (reboot {6}s)" -f $stepNum, $totalRestarts, $sc.name, $b, $s, $rec.exitMs, $rSec)
                                }
                            } else {
                                Write-Host ("  [{0}/{1}] {2} {3} #{4}: exitMs={5} ms (done)" -f $stepNum, $totalRestarts, $sc.name, $b, $s, $rec.exitMs)
                            }
                        }
                    }
                }
            } finally {
                & wsb stop --id $sbId 2>&1 | Out-Null
            }

            $allCold = @(Get-Content $coldFile | ForEach-Object { $_ | ConvertFrom-Json })
            $coldRows = @()
            foreach ($sc in $coldScenarios) {
                $aRows = @($allCold | Where-Object { $_.scenario -eq $sc.name -and $_.build -eq 'A' })
                $bRows = @($allCold | Where-Object { $_.scenario -eq $sc.name -and $_.build -eq 'B' })
                $aExit = [double[]]@($aRows | ForEach-Object { [double]$_.exitMs })
                $bExit = [double[]]@($bRows | ForEach-Object { [double]$_.exitMs })
                $aFirst = [double[]]@($aRows | ForEach-Object { [double]$_.firstAnswerMs })
                $bFirst = [double[]]@($bRows | ForEach-Object { [double]$_.firstAnswerMs })
                $aWs = [double[]]@($aRows | Where-Object { $null -ne $_.peakWorkingSetBytes } | ForEach-Object { [double]$_.peakWorkingSetBytes })
                $bWs = [double[]]@($bRows | Where-Object { $null -ne $_.peakWorkingSetBytes } | ForEach-Object { [double]$_.peakWorkingSetBytes })
                $aPriv = [double[]]@($aRows | Where-Object { $null -ne $_.peakPrivateCommitBytes } | ForEach-Object { [double]$_.peakPrivateCommitBytes })
                $bPriv = [double[]]@($bRows | Where-Object { $null -ne $_.peakPrivateCommitBytes } | ForEach-Object { [double]$_.peakPrivateCommitBytes })

                $aMed = Get-Median $aExit
                $bMed = Get-Median $bExit
                $redMs = [math]::Round($aMed - $bMed, 3)
                $redPct = if ($aMed -gt 0) { [math]::Round(100.0 * $redMs / $aMed, 2) } else { 0.0 }

                $coldRows += [pscustomobject][ordered]@{
                    scenario = $sc.name
                    n = $aRows.Count
                    A_firstMedMs = Get-Median $aFirst
                    A_exitMedMs = $aMed
                    A_exitMinMs = [math]::Round((($aExit | Measure-Object -Minimum).Minimum), 3)
                    A_exitMaxMs = [math]::Round((($aExit | Measure-Object -Maximum).Maximum), 3)
                    B_firstMedMs = Get-Median $bFirst
                    B_exitMedMs = $bMed
                    B_exitMinMs = [math]::Round((($bExit | Measure-Object -Minimum).Minimum), 3)
                    B_exitMaxMs = [math]::Round((($bExit | Measure-Object -Maximum).Maximum), 3)
                    medReductionMs = $redMs
                    medReductionPct = $redPct
                    A_peakWsMedBytes = Get-Median $aWs
                    B_peakWsMedBytes = Get-Median $bWs
                    A_peakPrivMedBytes = Get-Median $aPriv
                    B_peakPrivMedBytes = Get-Median $bPriv
                }
            }
            $coldSummaryObj = [ordered]@{
                series = 'sandbox-first-run'
                sandboxLimits = 'Windows Sandbox OS build 26100, user SYSTEM, Microsoft Defender stopped; compares builds A and B against each other rather than host absolute latencies; first-after-reboot in sandbox, not proven empty host/hypervisor file cache'
                samplesPerBuildScenario = $ColdSamples
                rows = $coldRows
            }
            $coldSummaryObj | ConvertTo-Json -Depth 6 | Set-Content -Path $coldSummaryFile -Encoding UTF8
            $coldRows | Format-Table scenario, A_exitMedMs, A_exitMinMs, A_exitMaxMs, B_exitMedMs, B_exitMinMs, B_exitMaxMs, medReductionMs, medReductionPct -AutoSize | Out-String | Write-Output
            exit 0
        }
    }
} finally {
    Pop-Location
}
