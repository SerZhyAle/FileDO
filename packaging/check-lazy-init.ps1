#Requires -Version 7.0
<#
.SYNOPSIS
  Fails when a non-test Go file of the main module calls regexp.MustCompile or crc32.MakeTable in a package-level var.

.DESCRIPTION
  Every start of filedo.exe pays for package-level initializers (FILEDO-1182, FILEDO-1686).
  Patterns and CRC tables belong inside lazyre.New(...) or sync.OnceValue(func() ... { ... })
  so they are built on first use instead of at process startup.

  This script scans all non-test *.go files in the main module (skipping separate modules under
  cmd/filedo-check, cmd/filedo-fill, cmd/filedo-test, plus temp, dist, PLAN, and dot-directories).
  It tracks Go comments, string literals, raw strings, brace depth, and func-body braces so calls
  inside func bodies (including sync.OnceValue(func() ... { ... })) are allowed, while direct
  package-level var initializers (including composite literals like var s = []*regexp.Regexp{ ... })
  are rejected unless listed in $allowList.

  Exit code (CHECK-VERDICT): 0 = pass, 1 = forbidden initializer found, 2 = could not verify.
#>
[CmdletBinding()]
param(
    # Repository root to scan; fixture seam for -Fixtures.
    [string]$Root,
    # Run planted-fixture self-tests in a scratch folder instead of scanning the repo.
    [switch]$Fixtures
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
if (-not $Root) { $Root = Split-Path $PSScriptRoot -Parent }

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

# Explicit allow list (repo-relative normalized paths). Keep empty unless a measured exception is documented.
$allowList = @()

$skipTopDirs = @('temp', 'dist', 'PLAN', 'docs', 'assets', 'msix', 'packaging', 'scripts', 'tests', 'winget', 'shellext', 'thinclient', 'filedo_wpf', 'filedo_commander', 'testdata', 'dev', 'catalog')
$skipSubPaths = @('cmd/filedo-check/', 'cmd/filedo-fill/', 'cmd/filedo-test/')
$forbiddenPattern = '\b(regexp\.MustCompile|crc32\.MakeTable)\s*\('

# Strip Go comments and string/rune literals while preserving line breaks,
# then report any forbidden call that appears outside a func body at package level.
function Find-EagerInitLines([string]$Text) {
    $hits = [System.Collections.Generic.List[object]]::new()
    $len = $Text.Length
    $i = 0
    $line = 1
    $braceStack = [System.Collections.Generic.List[string]]::new() # 'func' or 'other'
    $funcBodyDepth = 0
    $awaitFuncBrace = $false
    $parenDepthAtAwait = 0
    $tokenBuf = [System.Text.StringBuilder]::new()
    $lineBuf = [System.Text.StringBuilder]::new()

    function Test-WordBoundary([string]$s, [int]$idx) {
        if ($idx -lt 0 -or $idx -ge $s.Length) { return $true }
        $ch = $s[$idx]
        return -not (($ch -ge 'a' -and $ch -le 'z') -or ($ch -ge 'A' -and $ch -le 'Z') -or ($ch -ge '0' -and $ch -le '9') -or $ch -eq '_')
    }

    function Test-ForbiddenAt([string]$s, [int]$idx) {
        foreach ($needle in 'regexp.MustCompile', 'crc32.MakeTable') {
            if ($idx + $needle.Length -le $s.Length -and $s.Substring($idx, $needle.Length) -eq $needle) {
                $beforeOk = Test-WordBoundary $s ($idx - 1)
                if (-not $beforeOk) { continue }
                $j = $idx + $needle.Length
                while ($j -lt $s.Length -and ($s[$j] -eq ' ' -or $s[$j] -eq "`t")) { $j++ }
                if ($j -lt $s.Length -and $s[$j] -eq '(') {
                    return $needle
                }
            }
        }
        return $null
    }

    while ($i -lt $len) {
        $c = $Text[$i]
        $next = if ($i + 1 -lt $len) { $Text[$i + 1] } else { [char]0 }

        # Line comment
        if ($c -eq '/' -and $next -eq '/') {
            while ($i -lt $len -and $Text[$i] -ne "`n") { $i++ }
            continue
        }
        # Block comment
        if ($c -eq '/' -and $next -eq '*') {
            $i += 2
            while ($i + 1 -lt $len -and -not ($Text[$i] -eq '*' -and $Text[$i + 1] -eq '/')) {
                if ($Text[$i] -eq "`n") { $line++; [void]$lineBuf.Clear() }
                $i++
            }
            $i += 2
            continue
        }
        # Raw string literal
        if ($c -eq '`') {
            $i++
            while ($i -lt $len -and $Text[$i] -ne '`') {
                if ($Text[$i] -eq "`n") { $line++; [void]$lineBuf.Clear() }
                $i++
            }
            $i++
            continue
        }
        # Interpreted string or rune literal
        if ($c -eq '"' -or $c -eq "'") {
            $q = $c
            $i++
            while ($i -lt $len -and $Text[$i] -ne $q) {
                if ($Text[$i] -eq '\') { $i += 2; continue }
                if ($Text[$i] -eq "`n") { $line++; [void]$lineBuf.Clear() }
                $i++
            }
            $i++
            continue
        }

        if ($c -eq "`n") {
            $line++
            [void]$lineBuf.Clear()
            $i++
            continue
        }

        if ($c -ne "`r") { [void]$lineBuf.Append($c) }

        # Track func keyword -> next '{' at the matching paren level is a func body.
        if (($c -ge 'a' -and $c -le 'z') -or ($c -ge 'A' -and $c -le 'Z') -or $c -eq '_') {
            [void]$tokenBuf.Append($c)
            if ($funcBodyDepth -eq 0) {
                $hit = Test-ForbiddenAt $Text $i
                if ($hit) {
                    $hits.Add([pscustomobject]@{ Line = $line; Symbol = $hit })
                }
            }
            $i++
            continue
        } else {
            if ($tokenBuf.Length -gt 0) {
                $tok = $tokenBuf.ToString()
                [void]$tokenBuf.Clear()
                if ($tok -eq 'func' -and -not $awaitFuncBrace) {
                    $awaitFuncBrace = $true
                    $parenDepthAtAwait = 0
                }
            }
        }

        if ($awaitFuncBrace) {
            if ($c -eq '(') { $parenDepthAtAwait++ }
            elseif ($c -eq ')' -and $parenDepthAtAwait -gt 0) { $parenDepthAtAwait-- }
            elseif ($c -eq ';' -and $parenDepthAtAwait -eq 0) { $awaitFuncBrace = $false }
        }

        if ($c -eq '{') {
            if ($awaitFuncBrace -and $parenDepthAtAwait -eq 0) {
                $braceStack.Add('func')
                $funcBodyDepth++
                $awaitFuncBrace = $false
            } else {
                $braceStack.Add('other')
            }
        } elseif ($c -eq '}' -and $braceStack.Count -gt 0) {
            $top = $braceStack[$braceStack.Count - 1]
            $braceStack.RemoveAt($braceStack.Count - 1)
            if ($top -eq 'func') { $funcBodyDepth-- }
        }

        $i++
    }
    return $hits
}

function Get-MainModuleGoFiles([string]$Base) {
    $files = [System.Collections.Generic.List[string]]::new()
    if (-not (Test-FileDoPath -Path $Base -PathType Container)) { return $null }
    $topEntries = @(Get-FileDoListing -Path $Base -Type dir)
    foreach ($dir in $topEntries) {
        $leaf = [IO.Path]::GetFileName($dir)
        if ($leaf.StartsWith('.') -or $leaf -in $skipTopDirs) { continue }
        foreach ($f in @(Get-FileDoListing -Path $dir -Name '*.go' -Recurse)) {
            $name = [IO.Path]::GetFileName($f)
            if ($name.EndsWith('_test.go')) { continue }
            $rel = [IO.Path]::GetRelativePath($Base, $f).Replace('\', '/')
            if ($rel -match '/(temp|dist|testdata)/') { continue }
            $skip = $false
            foreach ($sp in $skipSubPaths) {
                if ($rel.StartsWith($sp, [StringComparison]::OrdinalIgnoreCase)) { $skip = $true; break }
            }
            if (-not $skip) { $files.Add($f) }
        }
    }
    return ,$files
}

function Invoke-Check([string]$Base, [switch]$Quiet) {
    if (-not (Test-FileDoPath -Path $Base -PathType Container)) {
        if (-not $Quiet) { Write-Host "check-lazy-init: COULD NOT VERIFY (root not found: $Base)" -ForegroundColor Yellow }
        return 2
    }
    $files = Get-MainModuleGoFiles $Base
    $defects = [System.Collections.Generic.List[string]]::new()
    foreach ($f in $files) {
        $rel = [IO.Path]::GetRelativePath($Base, $f).Replace('\', '/')
        if ($rel -in $allowList) { continue }
        $text = [IO.File]::ReadAllText($f)
        if ($text -notmatch $forbiddenPattern) { continue }
        foreach ($hit in @(Find-EagerInitLines $text)) {
            $defects.Add("${rel}:$($hit.Line) calls $($hit.Symbol) at package level")
        }
    }
    if (-not $Quiet) {
        foreach ($d in $defects) { Write-Host "  FAIL  $d" -ForegroundColor Red }
    }
    if ($defects.Count) {
        if (-not $Quiet) { Write-Host "check-lazy-init: FAIL ($($defects.Count) finding(s): package-level regexp.MustCompile or crc32.MakeTable)" -ForegroundColor Red }
        return 1
    }
    if (-not $Quiet) { Write-Host "check-lazy-init: PASS (scanned $($files.Count) non-test Go file(s) in main module)" -ForegroundColor Green }
    return 0
}

function Invoke-Fixtures {
    $scratch = Join-Path ([IO.Path]::GetTempPath()) ('check-lazy-init-' + [guid]::NewGuid().ToString('N'))
    try {
        $cases = @(
            @{
                Name = 'clean OnceValue and lazyre'
                File = 'pkg/clean.go'
                Code = @"
package pkg
import (
	"hash/crc32"
	"regexp"
	"sync"
)
var tbl = sync.OnceValue(func() *crc32.Table { return crc32.MakeTable(crc32.Castagnoli) })
var pats = sync.OnceValue(func() []*regexp.Regexp { return []*regexp.Regexp{regexp.MustCompile("abc")} })
func helper() { _ = regexp.MustCompile("ok") }
// var bad = regexp.MustCompile("commented")
var doc = "regexp.MustCompile(\"str\")"
"@
                Expect = 0
            }
            @{
                Name = 'planted package-level regexp.MustCompile'
                File = 'pkg/bad_re.go'
                Code = "package pkg`nimport `"regexp`"`nvar bad = regexp.MustCompile(`"abc`")`n"
                Expect = 1
            }
            @{
                Name = 'planted package-level crc32.MakeTable'
                File = 'pkg/bad_crc.go'
                Code = "package pkg`nimport `"hash/crc32`"`nvar bad = crc32.MakeTable(crc32.Castagnoli)`n"
                Expect = 1
            }
            @{
                Name = 'planted slice literal regexp.MustCompile'
                File = 'pkg/bad_slice.go'
                Code = "package pkg`nimport `"regexp`"`nvar bad = []*regexp.Regexp{`n`tregexp.MustCompile(`"abc`"),`n}`n"
                Expect = 1
            }
            @{
                Name = 'test file ignored'
                File = 'pkg/ok_test.go'
                Code = "package pkg`nimport `"regexp`"`nvar testRe = regexp.MustCompile(`"abc`")`n"
                Expect = 0
            }
        )
        $failed = 0
        foreach ($c in $cases) {
            $dir = Join-Path $scratch ($c.Name -replace '[^A-Za-z0-9_-]', '_')
            $target = Join-Path $dir $c.File
            New-FileDoDirectory -Path (Split-Path $target -Parent)
            [IO.File]::WriteAllText($target, $c.Code)
            $code = Invoke-Check -Base $dir -Quiet
            if ($code -eq $c.Expect) {
                Write-Host "  PASS  $($c.Name) (exit $code)" -ForegroundColor Green
            } else {
                $failed++
                Write-Host "  FAIL  $($c.Name) (exit $code, expected $($c.Expect))" -ForegroundColor Red
            }
        }
        if ($failed) {
            Write-Host "check-lazy-init: FIXTURES FAIL ($failed of $($cases.Count) case(s))" -ForegroundColor Red
            return 1
        }
        Write-Host "check-lazy-init: FIXTURES PASS ($($cases.Count) of $($cases.Count) cases)" -ForegroundColor Green
        return 0
    } finally {
        Remove-FileDoItem -Path $scratch -Permanent -IgnoreErrors
    }
}

if ($Fixtures) { exit (Invoke-Fixtures) }
exit (Invoke-Check -Base $Root)
