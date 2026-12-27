#Requires -Version 7.0
<#
.SYNOPSIS
  Fast self-test for root build-commander.ps1 and build-commander.bat (FILEDO-1587).

.DESCRIPTION
  Runs in ~1 s without invoking dotnet publish:
    1. PowerShell AST parse of build-commander.ps1 has zero errors.
    2. build-commander.bat forwards %* to build-commander.ps1 and exits with %ERRORLEVEL%.
    3. Static isolation check proves build-commander.ps1 targets only Commander and
       contains no Go, GUI, shell extension, installer, or git tag/push calls.
    4. -DryRun via pwsh exits 0 with PASS and writes nothing to a scratch -OutDir.
    5. -DryRun via cmd /c build-commander.bat exits 0 with PASS.
    6. Invalid -Version values, -OutDir equal to repo root, and -DryRun -Run exit 2.
    7. Copy-CommanderExecutable and Copy-CommanderPayload (lifted via AST) copy only
       Commander's artifacts and leave filedo.exe, filedo_win.exe, and filedo_cd.bat untouched.

  Exit code: 0 = pass, 1 = fail.
#>
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$root = Split-Path $PSScriptRoot -Parent
$scriptPath = Join-Path $root 'build-commander.ps1'
$batPath = Join-Path $root 'build-commander.bat'
$fails = [System.Collections.Generic.List[string]]::new()
$checks = 0

function Assert-Check([string]$Name, [bool]$Ok, [string]$Detail = '') {
    $script:checks++
    if (-not $Ok) {
        $msg = if ($Detail) { "$Name ($Detail)" } else { $Name }
        $script:fails.Add($msg)
        Write-Host "  FAIL  $msg" -ForegroundColor Red
    }
}

$scratch = Join-Path $root ('temp\FILEDO-1587\test-build-commander-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
try {
    # 1. AST parse of build-commander.ps1
    $tokens = $null
    $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseFile($scriptPath, [ref]$tokens, [ref]$errors)
    Assert-Check 'build-commander.ps1 parses with zero AST errors' ($errors.Count -eq 0) "errors=$($errors.Count)"

    # 2. build-commander.bat wrapper contract
    $batText = if (Test-Path -LiteralPath $batPath -PathType Leaf) { Get-Content -LiteralPath $batPath -Raw } else { '' }
    Assert-Check 'build-commander.bat exists' ([bool]$batText)
    Assert-Check 'build-commander.bat invokes build-commander.ps1 with %*' ($batText -match 'build-commander\.ps1"\s+%\*')
    Assert-Check 'build-commander.bat forwards %ERRORLEVEL%' ($batText -match 'exit\s+/b\s+%ERRORLEVEL%')

    # 3. Static isolation check
    $src = Get-Content -LiteralPath $scriptPath -Raw
    foreach ($req in @('FileDOCommander.vbproj', 'PublishSingleFile=true', 'EnableCompressionInSingleFile=false', 'dist\commander', 'Copy-CommanderPayload')) {
        Assert-Check "build-commander.ps1 contains $req" ($src.Contains($req))
    }
    foreach ($forbidden in @('go build', 'go test', 'goversioninfo', 'FileDOWpf.vbproj', 'build-shellext.ps1', 'wix build', 'FileDO.wxs', 'git tag', 'git push', 'filedoserv')) {
        Assert-Check "build-commander.ps1 excludes $forbidden" (-not $src.Contains($forbidden, [StringComparison]::OrdinalIgnoreCase))
    }

    # 4. -DryRun via pwsh leaves scratch -OutDir untouched
    $dryOutDir = Join-Path $scratch 'dry-out'
    $dryOut = (& pwsh -NoProfile -File $scriptPath -DryRun -OutDir $dryOutDir -DeployTo '' 2>&1 | Out-String)
    $dryCode = $LASTEXITCODE
    Assert-Check 'pwsh -DryRun exits 0' ($dryCode -eq 0) "exit=$dryCode out=$($dryOut.Trim())"
    Assert-Check 'pwsh -DryRun prints PASS' ($dryOut -match 'build-commander:\s+PASS')
    Assert-Check 'pwsh -DryRun creates no OutDir' (-not (Test-Path -LiteralPath $dryOutDir))

    # 5. -DryRun via cmd /c build-commander.bat
    $batOut = (& cmd /c "`"$batPath`" -DryRun -DeployTo `"`"" 2>&1 | Out-String)
    $batCode = $LASTEXITCODE
    Assert-Check 'build-commander.bat -DryRun exits 0' ($batCode -eq 0) "exit=$batCode out=$($batOut.Trim())"
    Assert-Check 'build-commander.bat -DryRun prints PASS' ($batOut -match 'build-commander:\s+PASS')

    # 6. Invalid inputs exit 2 with COULD NOT VERIFY
    $badCases = @(
        @{ Name = 'invalid date -Version 2613329999'; Args = @('-DryRun', '-Version', '2613329999', '-DeployTo', '') }
        @{ Name = 'non-numeric -Version notadate';   Args = @('-DryRun', '-Version', 'notadate', '-DeployTo', '') }
        @{ Name = '-OutDir equal to repo root';      Args = @('-DryRun', '-OutDir', $root, '-DeployTo', '') }
        @{ Name = '-DryRun combined with -Run';      Args = @('-DryRun', '-Run', '-DeployTo', '') }
    )
    foreach ($case in $badCases) {
        $out = (& pwsh -NoProfile -File $scriptPath @($case.Args) 2>&1 | Out-String)
        $code = $LASTEXITCODE
        Assert-Check "$($case.Name) exits 2" ($code -eq 2) "exit=$code"
        Assert-Check "$($case.Name) prints COULD NOT VERIFY" ($out -match 'build-commander:\s+COULD NOT VERIFY')
    }

    # 7. AST-lifted Copy-CommanderExecutable & Copy-CommanderPayload deploy isolation test
    $fnDefs = @($ast.FindAll({
        param($node)
        $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -in @('Copy-CommanderExecutable', 'Copy-CommanderPayload')
    }, $false))
    Assert-Check 'lifted both helper functions via AST' ($fnDefs.Count -eq 2) "count=$($fnDefs.Count)"
    if ($fnDefs.Count -eq 2) {
        foreach ($fn in $fnDefs) { . ([scriptblock]::Create($fn.Extent.Text)) }
        $srcDir = Join-Path $scratch 'src'
        $dstDir = Join-Path $scratch 'dst'
        foreach ($d in @("$srcDir\schemes", "$srcDir\addons\img", "$srcDir\fms-share-worker", $dstDir)) {
            New-Item -ItemType Directory -Path $d -Force | Out-Null
        }
        [IO.File]::WriteAllText("$srcDir\filedo_commander.exe", 'NEW_COMMANDER')
        [IO.File]::WriteAllText("$srcDir\schemes\dark.json", '{"scheme":"dark"}')
        [IO.File]::WriteAllText("$srcDir\addons\img\addon.json", '{"addon":"img"}')
        [IO.File]::WriteAllText("$srcDir\fms-share-worker\fms-share-worker.exe", 'WORKER')
        # Decoys that must NEVER be copied to destination
        [IO.File]::WriteAllText("$srcDir\filedo.exe", 'DECOY_FILEDO')
        [IO.File]::WriteAllText("$srcDir\filedo_win.exe", 'DECOY_GUI')

        [IO.File]::WriteAllText("$dstDir\filedo_commander.exe", 'OLD_COMMANDER')
        [IO.File]::WriteAllText("$dstDir\filedo.exe", 'KEEP_FILEDO')
        [IO.File]::WriteAllText("$dstDir\filedo_win.exe", 'KEEP_GUI')
        [IO.File]::WriteAllText("$dstDir\filedo_cd.bat", 'KEEP_BAT')

        $res = Copy-CommanderPayload -SourceDir $srcDir -DestinationDir $dstDir
        Assert-Check 'Copy-CommanderPayload reported zero failures' ($res.Failed.Count -eq 0) "failed=$($res.Failed -join ',')"
        Assert-Check 'filedo_commander.exe updated' ([IO.File]::ReadAllText("$dstDir\filedo_commander.exe") -eq 'NEW_COMMANDER')
        Assert-Check 'schemes\dark.json copied' ((Test-Path "$dstDir\schemes\dark.json") -and [IO.File]::ReadAllText("$dstDir\schemes\dark.json") -eq '{"scheme":"dark"}')
        Assert-Check 'addons\img\addon.json copied' ((Test-Path "$dstDir\addons\img\addon.json") -and [IO.File]::ReadAllText("$dstDir\addons\img\addon.json") -eq '{"addon":"img"}')
        Assert-Check 'fms-share-worker.exe copied' ((Test-Path "$dstDir\fms-share-worker\fms-share-worker.exe") -and [IO.File]::ReadAllText("$dstDir\fms-share-worker\fms-share-worker.exe") -eq 'WORKER')
        Assert-Check 'filedo.exe untouched' ([IO.File]::ReadAllText("$dstDir\filedo.exe") -eq 'KEEP_FILEDO')
        Assert-Check 'filedo_win.exe untouched' ([IO.File]::ReadAllText("$dstDir\filedo_win.exe") -eq 'KEEP_GUI')
        Assert-Check 'filedo_cd.bat untouched' ([IO.File]::ReadAllText("$dstDir\filedo_cd.bat") -eq 'KEEP_BAT')
    }
} catch {
    $fails.Add("unexpected error: $($_.Exception.Message) at line $($_.InvocationInfo.ScriptLineNumber)")
} finally {
    if (Test-Path -LiteralPath $scratch) {
        Remove-Item -LiteralPath $scratch -Recurse -Force -ErrorAction SilentlyContinue
    }
}

if ($fails.Count -gt 0) {
    Write-Host "test-build-commander: FAIL ($($fails.Count) of ${checks}: $($fails -join '; '))" -ForegroundColor Red
    exit 1
}
Write-Host "test-build-commander: PASS ($checks checks)" -ForegroundColor Green
exit 0
