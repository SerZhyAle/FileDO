#Requires -Version 7.0
# FILEDO-1570: the clean copy of -Resume, the API route of the winget pull request and the choco lookup.
# No network: the remote is a local bare repository and gh is a function. Exit 0 pass, 1 fail.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$work = Join-Path ([IO.Path]::GetTempPath()) "filedo-resume-test-$([guid]::NewGuid().ToString('N'))"
$script:failed = 0
function Check([string]$Name, [bool]$Ok) {
    if ($Ok) { Write-Host "  ok   $Name" } else { Write-Host "  FAIL $Name" -ForegroundColor Red; $script:failed++ }
}

try {
    # --- the clean copy ------------------------------------------------------
    . (Join-Path $root 'packaging\release-resume-copy.ps1')
    $origin = Join-Path $work 'origin.git'
    $main = Join-Path $work 'main'
    $null = [IO.Directory]::CreateDirectory($work)
    git init --quiet --bare --initial-branch=main $origin
    git init --quiet --initial-branch=main $main
    [IO.File]::WriteAllText((Join-Path $main '.gitignore'), "/dev/`n/temp/`nmsix/out/`n/.sza-profile.json`n")
    [IO.File]::WriteAllText((Join-Path $main 'tracked.txt'), "committed`n")
    git -C $main config user.name test
    git -C $main config user.email test@example.invalid
    git -C $main add -- .gitignore tracked.txt
    git -C $main commit --quiet -m init
    git -C $main remote add origin $origin
    git -C $main push --quiet origin main
    $null = [IO.Directory]::CreateDirectory((Join-Path $main 'dev\releases'))
    [IO.File]::WriteAllText((Join-Path $main 'dev\DOCUMENT_REGISTRY.jsonl'), "{}`n")
    [IO.File]::WriteAllText((Join-Path $main 'dev\releases\channels.json'), '{}')
    [IO.File]::WriteAllText((Join-Path $main 'tracked.txt'), "another session's edit`n")

    [IO.File]::WriteAllText((Join-Path $main '.sza-profile.json'), '{}')

    $copy = New-ReleaseResumeCopy -MainRoot $main -Stamp '2601010000'
    Check 'the copy carries the committed file, not the edit' ([IO.File]::ReadAllText((Join-Path $copy 'tracked.txt')).Trim() -eq 'committed')
    Check 'the document registry is in the copy' ([IO.File]::Exists((Join-Path $copy 'dev\DOCUMENT_REGISTRY.jsonl')))
    Check 'the repository profile is in the copy' ([IO.File]::Exists((Join-Path $copy '.sza-profile.json')))
    Check 'the copy is clean for git' (-not (git -C $copy status --porcelain --untracked-files=all))
    Check 'the copy is on main' ((git -C $copy symbolic-ref --short HEAD) -eq 'main')
    [IO.File]::WriteAllText((Join-Path $copy 'dev\releases\history.jsonl'), "row`n")
    Check 'a ledger write lands in the main checkout' ([IO.File]::Exists((Join-Path $main 'dev\releases\history.jsonl')))
    $null = [IO.Directory]::CreateDirectory((Join-Path $copy 'msix\out'))
    [IO.File]::WriteAllText((Join-Path $copy 'msix\out\FileDO_1.msix'), 'x')
    Complete-ReleaseResumeCopy -MainRoot $main -Copy $copy -Passed
    Check 'the passed copy is removed' (-not [IO.Directory]::Exists($copy))
    Check 'the ledger survives the removal' ([IO.File]::Exists((Join-Path $main 'dev\releases\history.jsonl')))
    Check 'the MSIX is copied back' ([IO.File]::Exists((Join-Path $main 'msix\out\FileDO_1.msix')))

    # --- the API route of the pull request -----------------------------------
    $manifests = Join-Path $work 'winget'
    $null = [IO.Directory]::CreateDirectory($manifests)
    foreach ($n in 'SerZhyAle.FileDO.yaml', 'SerZhyAle.FileDO.installer.yaml', 'SerZhyAle.FileDO.locale.en-US.yaml') {
        [IO.File]::WriteAllText((Join-Path $manifests $n), "PackageVersion: `"2601010000`"`r`n")
    }
    $global:ghCalls = [Collections.Generic.List[string]]::new()
    $global:ghOpenPr = '[]'
    function global:gh {
        $line = $args -join ' '
        $global:ghCalls.Add($line)
        $global:LASTEXITCODE = 0
        if ($line -like 'pr list*') { return $global:ghOpenPr }
        if ($line -like 'api user*') { return 'someone' }
        if ($line -like '*git/ref/heads/master*') { return ('a' * 40) }
        if ($line -like '*contents/manifests/*?ref=*') { $global:LASTEXITCODE = 1; return '{"message":"Not Found"}' }
        if ($line -like 'pr create*') { return 'https://example.invalid/pull/1' }
        return ''
    }
    $submit = Join-Path $root 'packaging\submit-winget-pr-api.ps1'
    & $submit -Version '2601010000' -ManifestDir $manifests 6>$null
    Check 'the API route exits 0' ($LASTEXITCODE -eq 0)
    Check 'three manifests are uploaded' (@($global:ghCalls | Where-Object { $_ -like 'api -X PUT *' }).Count -eq 3)
    Check 'one pull request is created from the fork branch' (@($global:ghCalls | Where-Object { $_ -like 'pr create*someone:SerZhyAle.FileDO-2601010000*' }).Count -eq 1)
    $global:ghCalls.Clear()
    $global:ghOpenPr = '[{"number":7,"title":"New version: SerZhyAle.FileDO version 2601010000","url":"u"}]'
    & $submit -Version '2601010000' -ManifestDir $manifests 6>$null
    Check 'an open pull request is not duplicated' ($LASTEXITCODE -eq 0 -and $global:ghCalls.Count -eq 1)
    Remove-Item Function:\gh

    # --- Chocolatey outside PATH ---------------------------------------------
    $ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $root 'packaging\update-chocolatey-package.ps1'), [ref]$null, [ref]$null)
    $find = $ast.Find({ param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Find-Choco' }, $true)
    . ([scriptblock]::Create($find.Extent.Text))
    $fake = Join-Path $work 'chocolatey\bin'
    $null = [IO.Directory]::CreateDirectory($fake)
    [IO.File]::WriteAllText((Join-Path $fake 'choco.exe'), '')
    $savedPath = $env:PATH; $savedInstall = $env:ChocolateyInstall
    try {
        $env:PATH = $work; $env:ChocolateyInstall = Join-Path $work 'chocolatey'
        Check 'choco is found in its install folder' ((Find-Choco) -eq (Join-Path $fake 'choco.exe'))
    } finally { $env:PATH = $savedPath; $env:ChocolateyInstall = $savedInstall }
} catch {
    Write-Host "  FAIL $($_.Exception.Message) (line $($_.InvocationInfo.ScriptLineNumber))" -ForegroundColor Red
    $script:failed++
} finally {
    if ([IO.Directory]::Exists($work)) { Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue }
}

if ($script:failed) { Write-Host "release-resume: FAIL ($($script:failed))" -ForegroundColor Red; exit 1 }
Write-Host 'release-resume: PASS'
exit 0
