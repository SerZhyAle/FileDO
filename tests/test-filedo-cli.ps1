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
param()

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
Remove-Item Env:FILEDO_CLI_DISABLE -ErrorAction SilentlyContinue
Reset-FileDoCliCache

try {
    [void][IO.Directory]::CreateDirectory($scratch)
    $srcDir = Join-Path $scratch 'src'
    $subDir = Join-Path $srcDir 'nested'
    [void][IO.Directory]::CreateDirectory($subDir)

    $f1 = Join-Path $srcDir 'alpha.txt'
    $f2 = Join-Path $subDir 'beta.txt'
    [IO.File]::WriteAllText($f1, "alpha-content`n", [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($f2, "beta-content`n", [Text.UTF8Encoding]::new($false))

    # 1. Capability probing
    $cli = Resolve-FileDoCli
    Check 'Resolve-FileDoCli finds filedo.exe' ($null -ne $cli -and (Test-Path -LiteralPath $cli.Exe -PathType Leaf))
    foreach ($op in @('hash', 'copy', 'delete', 'backup', 'query processes', 'wait')) {
        Check "Capability '$op' discovered" (Test-FileDoCliOperation $op)
    }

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
    Check 'Fallback Test-FileDoProcessRunning detects pwsh' (Test-FileDoProcessRunning -Name 'pwsh')
    Remove-FileDoItem -Path $fbCopy -Permanent
    Check 'Fallback Remove-FileDoItem deletes file' (-not (Test-Path -LiteralPath $fbCopy))
} finally {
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
