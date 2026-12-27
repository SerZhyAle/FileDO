#Requires -Version 7.0
<#
.SYNOPSIS
  Self-test of packaging\release-steps.ps1 (FILEDO-0375): the fingerprints and records that let
  release.ps1 reuse a pre-tag step that passed. Runs in about a second on a scratch git repository;
  nothing in this repository is touched.

.DESCRIPTION
  Proves: a fingerprint is stable; a change under an excluded path (tests\, release.ps1) leaves the gate's
  fingerprint as it was while a change to a source, a doc or the workflow changes it; an extra key (the
  stamp, a tool) changes it; a record round-trips and is refused under another fingerprint, another stamp
  or a non-PASS verdict; the binaries check sees a rebuilt or missing executable; the newest untagged
  stamp with a matching gate record is found, and a tagged or older stamp is not.
  Exit 0 all held, 1 one did not; the last line is the verdict.
#>
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'packaging\release-steps.ps1')

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

$fails = [System.Collections.Generic.List[string]]::new()
$n = 0
function Check([string]$name, [bool]$ok) { $script:n++; if (-not $ok) { $script:fails.Add($name); Write-Host "  FAIL $name" -ForegroundColor Red } }

$repo = Join-Path ([IO.Path]::GetTempPath()) ('filedo-release-steps-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
foreach ($d in "$repo\cmd", "$repo\tests", "$repo\docs", "$repo\.github\workflows", "$repo\dist\bin") { New-FileDoDirectory -Path $d }
try {
    function G { & git -C $repo @args 2>&1 | Out-Null; if ($LASTEXITCODE -ne 0) { throw "git $args failed" } }
    G init -q
    G config user.email 'selftest@invalid'; G config user.name 'selftest'; G config commit.gpgsign false
    Set-FileDoText "$repo\cmd\main.go" 'package main'
    Set-FileDoText "$repo\tests\prove-operations.ps1" 'ops'
    Set-FileDoText "$repo\release.ps1" 'release'
    Set-FileDoText "$repo\docs\index.html" 'page'
    Set-FileDoText "$repo\.github\workflows\release.yml" 'on: push'
    G add -A; G commit -q -m one
    $ex = $script:ReleaseGateExcludes
    $extra = [ordered]@{ step = 'gate'; version = '2612171200'; tools = 'go=go1.26.8' }
    $fp1 = Get-ReleaseTreeFingerprint $repo @('.') $ex $extra
    Check 'fingerprint is stable' ($fp1 -eq (Get-ReleaseTreeFingerprint $repo @('.') $ex $extra))
    Check 'fingerprint is 64 hex' ($fp1 -match '^[0-9a-f]{64}$')

    Set-FileDoText "$repo\tests\prove-operations.ps1" 'ops 2'; Set-FileDoText "$repo\release.ps1" 'release 2'; G add -A; G commit -q -m two
    Check 'excluded paths leave the gate fingerprint' ($fp1 -eq (Get-ReleaseTreeFingerprint $repo @('.') $ex $extra))
    $opsA = Get-ReleaseTreeFingerprint $repo @('tests') @() ([ordered]@{ step = 'operations' })
    Set-FileDoText "$repo\tests\prove-operations.ps1" 'ops 3'; G add -A; G commit -q -m three
    Check 'a test script changes the operations fingerprint' ($opsA -ne (Get-ReleaseTreeFingerprint $repo @('tests') @() ([ordered]@{ step = 'operations' })))

    foreach ($f in 'cmd\main.go', 'docs\index.html', '.github\workflows\release.yml') {
        Add-FileDoLine (Join-Path $repo $f) 'changed'; G add -A; G commit -q -m $f
        $fpNow = Get-ReleaseTreeFingerprint $repo @('.') $ex $extra
        Check "a change to $f changes the gate fingerprint" ($fpNow -ne $fp1)
        $fp1 = $fpNow
    }
    $extra2 = [ordered]@{ step = 'gate'; version = '2612171201'; tools = 'go=go1.26.8' }
    Check 'the stamp is part of the fingerprint' ($fp1 -ne (Get-ReleaseTreeFingerprint $repo @('.') $ex $extra2))
    $extra3 = [ordered]@{ tools = 'go=go1.26.9'; step = 'gate'; version = '2612171200' }
    Check 'a tool version is part of the fingerprint' ($fp1 -ne (Get-ReleaseTreeFingerprint $repo @('.') $ex $extra3))
    $threw = $false; try { [void](Get-ReleaseTreeFingerprint $repo @('nothing-here') @() @{}) } catch { $threw = $true }
    Check 'an empty pathspec refuses to fingerprint' $threw

    # records
    foreach ($b in $script:ReleaseBinNames) { Set-FileDoText (Join-Path $repo "dist\bin\$b") "bin $b" }
    $bins = Get-ReleaseBinHashes (Join-Path $repo 'dist\bin')
    Save-ReleaseStep $repo '2612171200' 'gate' $fp1 $bins
    $rec = Read-ReleaseStep $repo '2612171200' 'gate' $fp1
    Check 'a record round-trips' ($null -ne $rec -and $rec.verdict -eq 'PASS' -and $rec.head -match '^[0-9a-f]{40}$')
    Check 'a record is refused under another fingerprint' ($null -eq (Read-ReleaseStep $repo '2612171200' 'gate' ('0' * 64)))
    Check 'a record is refused under another stamp' ($null -eq (Read-ReleaseStep $repo '2612171201' 'gate' $fp1))
    $p = Get-ReleaseStepPath $repo '2612171200' 'gate'
    Set-FileDoText $p (Get-FileDoText $p).Replace('"PASS"', '"FAIL"')
    Check 'a non-PASS record is refused' ($null -eq (Read-ReleaseStep $repo '2612171200' 'gate' $fp1))
    Save-ReleaseStep $repo '2612171200' 'gate' $fp1 $bins
    $rec = Read-ReleaseStep $repo '2612171200' 'gate' $fp1
    Check 'the recorded binaries match' (Test-ReleaseBinsMatch $rec.outputs $bins)
    Set-FileDoText (Join-Path $repo 'dist\bin\filedo.exe') 'rebuilt'
    Check 'a rebuilt binary does not match' (-not (Test-ReleaseBinsMatch $rec.outputs (Get-ReleaseBinHashes (Join-Path $repo 'dist\bin'))))
    Remove-FileDoItem -Path (Join-Path $repo 'dist\bin\filedo_win.exe') -Permanent
    Check 'a missing binary does not match' (-not (Test-ReleaseBinsMatch $rec.outputs (Get-ReleaseBinHashes (Join-Path $repo 'dist\bin'))))

    # the stamp a rerun takes again
    $gateFp = { param($v) Get-ReleaseTreeFingerprint $repo @('.') $ex ([ordered]@{ step = 'gate'; version = $v; tools = 'go=go1.26.8' }) }
    Save-ReleaseStep $repo '2612171100' 'gate' (& $gateFp '2612171100') @{}
    Save-ReleaseStep $repo '2612171300' 'gate' (& $gateFp '2612171300') @{}
    Check 'the newest matching stamp is found' ((Find-ProvenReleaseVersion $repo $gateFp) -eq '2612171300')
    G tag v2612171300
    Check 'a tagged stamp is not taken again' ((Find-ProvenReleaseVersion $repo $gateFp) -eq $null)
    G tag -d v2612171300; G tag v2612171250
    Check 'a stamp older than a tag is not taken' ((Find-ProvenReleaseVersion $repo $gateFp) -eq '2612171300')
    Add-FileDoLine "$repo\cmd\main.go" 'again'; G add -A; G commit -q -m four
    Check 'a stamp whose inputs changed is not taken' ($null -eq (Find-ProvenReleaseVersion $repo $gateFp))

    # per-page help cache (FILEDO-1774)
    $help = "$repo\docs\help"
    foreach ($d in "$help\en", "$help\img", "$repo\docs\kit") { New-FileDoDirectory -Path $d }
    foreach ($id in 'a', 'b') { foreach ($f in "en\$id.html", "img\$id.en.dark.png", "img\$id.en.light.png") { Set-FileDoText (Join-Path $help $f) $f } }
    Set-FileDoText "$repo\docs\kit\sza-kit.css" 'css'; G add -A; G commit -q -m help
    $sh = Get-HelpSharedFingerprint $repo @{}
    $cacheFile = "$repo\.git\help-pages.json"    # never indexed, as temp\ in the real tree
    Save-HelpPageCache $cacheFile $sh @{ a = Get-HelpPageFingerprint $help 'a' @('en'); b = Get-HelpPageFingerprint $help 'b' @('en') }
    Add-FileDoLine "$help\en\a.html" 'fixed'; G add -A; G commit -q -m page
    Check 'a page fix keeps the shared key' ($sh -eq (Get-HelpSharedFingerprint $repo @{}))
    $read = Read-HelpPageCache $cacheFile $sh
    Check 'the fixed page is not reused' ($read['a'] -ne (Get-HelpPageFingerprint $help 'a' @('en')))
    Check 'the other page is reused' ($read['b'] -eq (Get-HelpPageFingerprint $help 'b' @('en')))
    Check 'a page with a missing file has no hash' ($null -eq (Get-HelpPageFingerprint $help 'c' @('en')))
    Add-FileDoLine "$repo\docs\kit\sza-kit.css" 'x'
    Check 'an uncommitted input refuses the shared key' ($null -eq (Get-HelpSharedFingerprint $repo @{}))
    G add -A; G commit -q -m css
    $sh2 = Get-HelpSharedFingerprint $repo @{}
    Check 'a kit change changes the shared key' ($sh2 -ne $sh)
    Check 'another shared key reads nothing' ((Read-HelpPageCache $cacheFile $sh2).Count -eq 0)
    Add-FileDoLine "$repo\cmd\main.go" 'code'; G add -A; G commit -q -m code
    Check 'a source change changes the shared key' ($sh2 -ne (Get-HelpSharedFingerprint $repo @{}))
} catch {
    $fails.Add("unexpected error: $($_.Exception.Message) at line $($_.InvocationInfo.ScriptLineNumber)")
} finally {
    Remove-FileDoItem -Path $repo -Permanent -IgnoreErrors
}
if ($fails.Count) { Write-Host "release-steps-selftest: FAIL ($($fails.Count) of ${n}: $($fails -join '; '))" -ForegroundColor Red; exit 1 }
Write-Host "release-steps-selftest: PASS ($n checks)" -ForegroundColor Green
exit 0
