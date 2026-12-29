#Requires -Version 7.0
<#
.SYNOPSIS
  Builds filedoserv (the FileDO index service) into dist\filedoserv\ - never into dist\bin\ or the main packages.

.DESCRIPTION
  filedoserv may be shipped only as the separate GitHub Release installer FileDOServ-<version>-x64.msi
  (FILEDO-1777, narrowing FILEDO-1011); it is never included in dist\bin\, the main MSI, setup EXE, portable ZIP,
  winget, Microsoft Store (MSIX), Chocolatey, or Scoop (packaging\check-no-filedoserv.ps1 proves it). It is built
  apart from the release set: dist\filedoserv\filedoserv.exe, with the toolchain that go.mod's `toolchain` line
  pins (the same pin build.ps1 and release.yml use; GOTOOLCHAIN is set to it, and the build stops when the Go it
  runs is another one) and the version stamp given or made from the current time (yyMMddHHmm). The PE version
  resource (yy.M.d.HHmm, as in build.ps1) comes from cmd\filedoserv\versioninfo.json through goversioninfo.

  Exit code: 0 = built, 1 = the go build failed, 2 = could not build (cmd\filedoserv does not exist yet, go.mod
  has no toolchain pin, the version is not yyMMddHHmm, the pinned Go is not the one that ran, or goversioninfo
  did not write the version resource).
#>
[CmdletBinding()]
param(
    # Version stamp yyMMddHHmm; made from the current time when omitted.
    [string]$Version
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$root = Split-Path $PSScriptRoot -Parent
$source = Join-Path $root 'cmd/filedoserv/main.go'
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')
if (-not (Test-FileDoPath -Path $source -PathType Leaf)) {
    Write-Host 'build-filedoserv: COULD NOT BUILD (cmd\filedoserv does not exist yet - nothing was built)' -ForegroundColor Yellow
    exit 2
}

$goMod = Get-Content -LiteralPath (Join-Path $root 'go.mod') -Raw
if ($goMod -notmatch '(?m)^toolchain\s+(go\d+\.\d+(?:\.\d+)?)\s*$') {
    Write-Host 'build-filedoserv: COULD NOT BUILD (go.mod has no toolchain line - the Go version is not pinned)' -ForegroundColor Yellow
    exit 2
}
$pin = $Matches[1]

if (-not $Version) { $Version = (Get-Date).ToString('yyMMddHHmm') }
if ($Version -notmatch '^\d{10}$') {
    Write-Host "build-filedoserv: COULD NOT BUILD (version '$Version' is not yyMMddHHmm)" -ForegroundColor Yellow
    exit 2
}

$outDir = Join-Path $root 'dist/filedoserv'
$exe = Join-Path $outDir 'filedoserv.exe'
New-FileDoDirectory -Path $outDir

$saved = @{
    GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED; GOTOOLCHAIN = $env:GOTOOLCHAIN
}
$code = 0
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOTOOLCHAIN = $pin
    Push-Location $root
    try {
        $running = (& go env GOVERSION 2>&1 | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or $running -ne $pin) {
            Write-Host "build-filedoserv: COULD NOT BUILD (GOTOOLCHAIN=$pin runs '$running', not the pinned $pin)" -ForegroundColor Yellow
            $code = 2
        } elseif (-not (Get-Command goversioninfo -ErrorAction SilentlyContinue)) {
            Write-Host 'build-filedoserv: COULD NOT BUILD (no goversioninfo on PATH: go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.4.1)' -ForegroundColor Yellow
            $code = 2
        } else {
            # resource.syso is linked by `go build` from the package directory and removed right after.
            $pkg = Join-Path $root 'cmd/filedoserv'
            $syso = Join-Path $pkg 'resource.syso'
            $major = [int]$Version.Substring(0, 2); $minor = [int]$Version.Substring(2, 2)
            $patch = [int]$Version.Substring(4, 2); $build = [int]$Version.Substring(6, 4)
            $peVersion = "$major.$minor.$patch.$build"
            try {
                Push-Location $pkg
                try {
                    $resOut = & goversioninfo -64 -ver-major $major -ver-minor $minor -ver-patch $patch -ver-build $build `
                        -product-ver-major $major -product-ver-minor $minor -product-ver-patch $patch -product-ver-build $build `
                        -file-version $peVersion -product-version $peVersion -o resource.syso versioninfo.json 2>&1 | Out-String
                } finally { Pop-Location }
                if ($LASTEXITCODE -ne 0) {
                    Write-Host $resOut.Trim() -ForegroundColor Yellow
                    Write-Host "build-filedoserv: COULD NOT BUILD (goversioninfo exited $LASTEXITCODE)" -ForegroundColor Yellow
                    $code = 2
                } else {
                    $buildOut = & go build -trimpath -ldflags "-X main.version=$Version" -o $exe ./cmd/filedoserv 2>&1 | Out-String
                    if ($LASTEXITCODE -ne 0) {
                        Write-Host $buildOut.Trim() -ForegroundColor Red
                        Write-Host "build-filedoserv: FAIL (go build exited $LASTEXITCODE)" -ForegroundColor Red
                        $code = 1
                    }
                }
            } finally {
                if (Test-FileDoPath -Path $syso) { Remove-FileDoItem -Path $syso -Permanent -IgnoreErrors }
            }
        }
    } finally { Pop-Location }
} finally {
    foreach ($k in $saved.Keys) { Set-Item -Path "Env:$k" -Value $saved[$k] }
}

if ($code -eq 0) {
    Write-Host "build-filedoserv: BUILT dist\filedoserv\filedoserv.exe (version $Version, $pin, windows/amd64). It is not a package input." -ForegroundColor Green
}
exit $code
