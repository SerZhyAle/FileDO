#Requires -Version 7.0
# ============================================================================
#  FileDO Commander - standalone local build script.
#
#  Builds ONLY filedo_commander.exe (with its schemes\, addons\ and
#  fms-share-worker\ runtime folders) into an isolated output directory
#  (dist\commander\ by default), without rebuilding or reinstalling the FileDO
#  core CLI, GUI window, shell extension, or installer.
#
#  Usage (from the repo root or any directory):
#    .\build-commander.ps1                     # build into dist\commander\ + deploy Commander only
#    .\build-commander.ps1 -DeployTo ''        # build into dist\commander\ only (no deploy)
#    .\build-commander.ps1 -Test               # ..and run PE/worker smoke + headless --selftest
#    .\build-commander.ps1 -Run                # ..and launch filedo_commander.exe from OutDir
#    .\build-commander.ps1 -DryRun             # check prerequisites and print plan; write nothing
#    .\build-commander.ps1 -OutDir <dir>       # override output directory
#    .\build-commander.ps1 -Version yyMMddHHmm # pin build stamp
#
#  Deploy target resolution mirrors build.ps1: -DeployTo <folder>, else
#  FILEDO_DEPLOY_DIR, else C:\GD\tc\SZA\_APP when that folder exists
#  (-DeployTo '' disables deploying). Only Commander's own artifacts are copied;
#  no other executable or batch file in the target folder is ever touched.
#
#  Exit codes:
#    0  succeeded
#    1  a defect was found (publish failed, smoke/selftest failed, or immediate exit on -Run)
#    2  could not verify (invalid args, missing prerequisite, or unexpected error)
# ============================================================================
[CmdletBinding()]
param(
    # Optional yyMMddHHmm stamp; defaults to current date/time.
    [string]$Version,
    # Isolated output directory for the standalone Commander build.
    [string]$OutDir = (Join-Path $PSScriptRoot 'dist\commander'),
    # Run PE/payload smoke checks and headless filedo_commander.exe --selftest before deploy/run.
    [switch]$Test,
    # Start the built filedo_commander.exe from OutDir after build (and optional -Test/deploy).
    [switch]$Run,
    # Validate prerequisites and print the build plan without publishing or writing files.
    [switch]$DryRun,
    # Optional deploy folder for Commander-only artifacts ('' disables deploy).
    [string]$DeployTo = $(if ($env:FILEDO_DEPLOY_DIR) { $env:FILEDO_DEPLOY_DIR } elseif (Test-Path -LiteralPath 'C:\GD\tc\SZA\_APP' -PathType Container) { 'C:\GD\tc\SZA\_APP' } else { '' })
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = $PSScriptRoot
. (Join-Path $root 'scripts\filedo-cli.ps1')

# Copies filedo_commander.exe into $Folder, swapping a running copy into _replaced\ on the same volume.
# Returns $true when an existing locked copy had to be moved aside.
function Copy-CommanderExecutable {
    param(
        [Parameter(Mandatory)][string]$Source,
        [Parameter(Mandatory)][string]$Folder
    )
    $target = Join-Path $Folder (Split-Path $Source -Leaf)
    try {
        Copy-Item -LiteralPath $Source -Destination $target -Force -ErrorAction Stop
        return $false
    } catch {
        if (-not (Test-Path -LiteralPath $target -PathType Leaf)) { throw }
        $asideDir = Join-Path $Folder '_replaced'
        New-Item -ItemType Directory -Path $asideDir -Force -ErrorAction Stop | Out-Null
        $aside = Join-Path $asideDir "$(Split-Path $Source -Leaf).$(Get-Date -Format 'yyMMddHHmmssfff')"
        Move-Item -LiteralPath $target -Destination $aside -ErrorAction Stop
        try {
            Copy-Item -LiteralPath $Source -Destination $target -Force -ErrorAction Stop
        } catch {
            Move-Item -LiteralPath $aside -Destination $target -Force
            throw
        }
        return $true
    }
}

# Copies strictly Commander's own artifacts from $SourceDir to $DestinationDir.
# Never enumerates *.exe or *.bat and never touches any other file in $DestinationDir.
function Copy-CommanderPayload {
    param(
        [Parameter(Mandatory)][string]$SourceDir,
        [Parameter(Mandatory)][string]$DestinationDir
    )
    $replaced = $false
    $failed = [System.Collections.Generic.List[string]]::new()
    if (-not (Test-Path -LiteralPath $DestinationDir -PathType Container)) {
        New-Item -ItemType Directory -Path $DestinationDir -Force -ErrorAction Stop | Out-Null
    }
    $asideDir = Join-Path $DestinationDir '_replaced'
    if (Test-Path -LiteralPath $asideDir -PathType Container) {
        Get-ChildItem -LiteralPath $asideDir -File -Filter 'filedo_commander.exe.*' -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
    }
    $exeSrc = Join-Path $SourceDir 'filedo_commander.exe'
    try {
        if (Copy-CommanderExecutable -Source $exeSrc -Folder $DestinationDir) { $replaced = $true }
    } catch {
        $failed.Add('filedo_commander.exe')
    }
    foreach ($subName in @('schemes', 'addons', 'fms-share-worker')) {
        $subSrc = Join-Path $SourceDir $subName
        if (Test-Path -LiteralPath $subSrc -PathType Container) {
            try {
                Copy-Item -LiteralPath $subSrc -Destination $DestinationDir -Recurse -Force -ErrorAction Stop
            } catch {
                $failed.Add($subName)
            }
        }
    }
    return @{
        Replaced = $replaced
        Failed   = $failed.ToArray()
    }
}

function Get-DriveClientConfig {
    $driveId = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_ID
    $driveSecret = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_SECRET
    if (-not $driveId -or -not $driveSecret) {
        $driveId = ''
        $driveSecret = ''
        $driveJson = Join-Path $env:USERPROFILE '.sza\secrets\filedo-commander-drive-client.json'
        if (Test-FileDoPath -Path $driveJson -PathType Leaf) {
            try {
                $installed = (Get-Content -LiteralPath $driveJson -Raw -Encoding utf8 | ConvertFrom-Json).installed
                if ($installed) {
                    $driveId = [string]$installed.client_id
                    $driveSecret = [string]$installed.client_secret
                }
            } catch {
                $driveId = ''
                $driveSecret = ''
            }
        }
    }
    return @{
        Id     = $driveId
        Secret = $driveSecret
        Word   = if ($driveId -and $driveSecret) { 'Drive client: set' } else { 'Drive client: none, Drive channel hidden' }
    }
}

function Resolve-CallerPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    return [IO.Path]::GetFullPath($PathValue, (Get-Location).ProviderPath).TrimEnd('\', '/')
}

$resolvedRoot = [IO.Path]::GetFullPath($root).TrimEnd('\', '/')
$resolvedOut = Resolve-CallerPath $OutDir
$resolvedDeploy = Resolve-CallerPath $DeployTo

Push-Location $root
try {
    if ($DryRun -and $Run) {
        Write-Host 'build-commander: COULD NOT VERIFY (-DryRun cannot be combined with -Run)' -ForegroundColor Yellow
        exit 2
    }

    if (-not $Version) { $Version = Get-Date -Format 'yyMMddHHmm' }
    $stampDate = $null
    try {
        if ($Version -notmatch '^\d{10}$') { throw 'expected 10 digits' }
        $stampDate = [datetime]::ParseExact($Version, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture)
    } catch {
        Write-Host "build-commander: COULD NOT VERIFY (invalid version stamp '$Version' - expected yyMMddHHmm)" -ForegroundColor Yellow
        exit 2
    }

    if (-not $resolvedOut) {
        Write-Host 'build-commander: COULD NOT VERIFY (OutDir is empty)' -ForegroundColor Yellow
        exit 2
    }
    if ([string]::Equals($resolvedOut, $resolvedRoot, [StringComparison]::OrdinalIgnoreCase)) {
        Write-Host "build-commander: COULD NOT VERIFY (OutDir cannot be the repository root: $resolvedOut)" -ForegroundColor Yellow
        exit 2
    }

    $vMaj = $stampDate.Year % 100
    $vMin = $stampDate.Month
    $vPat = $stampDate.Day
    $vBld = $stampDate.Hour * 100 + $stampDate.Minute
    $peVersion = "$vMaj.$vMin.$vPat.$vBld"

    $projPath = Join-Path $root 'filedo_commander\FileDOCommander.vbproj'
    $nugetCfg = Join-Path $root 'filedo_commander\nuget.config'
    $dotnet = Get-Command dotnet -ErrorAction SilentlyContinue
    if (-not $dotnet) {
        Write-Host 'build-commander: COULD NOT VERIFY (.NET SDK (dotnet) not found on PATH)' -ForegroundColor Yellow
        exit 2
    }
    if (-not (Test-FileDoPath -Path $projPath -PathType Leaf)) {
        Write-Host "build-commander: COULD NOT VERIFY (missing project file: $projPath)" -ForegroundColor Yellow
        exit 2
    }
    if (-not (Test-FileDoPath -Path $nugetCfg -PathType Leaf)) {
        Write-Host "build-commander: COULD NOT VERIFY (missing nuget config: $nugetCfg)" -ForegroundColor Yellow
        exit 2
    }

    $driveCfg = Get-DriveClientConfig

    if ($DryRun) {
        Write-Host "Plan: version $Version (PE $peVersion), out $resolvedOut, deploy $(if ($resolvedDeploy) { $resolvedDeploy } else { 'off' }), test $([bool]$Test), $($driveCfg.Word)"
        Write-Host "build-commander: PASS (dry-run; version $Version, PE $peVersion, out $resolvedOut, $($driveCfg.Word))" -ForegroundColor Green
        exit 0
    }

    Write-Host "Building FileDO Commander ($Version, PE $peVersion) -> $resolvedOut ..."
    $cmdPubDir = Join-Path $env:TEMP ('filedo_commander_pub_' + [guid]::NewGuid().ToString('N').Substring(0, 8))
    New-FileDoDirectory -Path $cmdPubDir

    $priorDriveId = $env:CommanderDriveClientId
    $priorDriveSecret = $env:CommanderDriveClientSecret
    $priorEnvVersion = $env:VERSION
    $hasPriorEnvVersion = Test-Path Env:VERSION
    if ($driveCfg.Id -and $driveCfg.Secret) {
        $env:CommanderDriveClientId = $driveCfg.Id
        $env:CommanderDriveClientSecret = $driveCfg.Secret
    } else {
        Remove-Item Env:CommanderDriveClientId, Env:CommanderDriveClientSecret -ErrorAction SilentlyContinue
    }
    # Clear VERSION so MSBuild does not interpret it as an invalid property during publish.
    Remove-Item Env:VERSION -ErrorAction SilentlyContinue

    try {
        # FILEDO-1987: PublishReadyToRun cuts Commander start time and first-5s UI stalls.
        $pubOut = & $dotnet.Source publish $projPath `
            -c Release -r win-x64 --self-contained true `
            --configfile $nugetCfg `
            -p:PublishSingleFile=true `
            -p:EnableCompressionInSingleFile=false `
            -p:IncludeNativeLibrariesForSelfExtract=true `
            -p:PublishReadyToRun=true `
            '-p:SatelliteResourceLanguages=en%3Bru%3Buk%3Bde%3Bfr' `
            -p:DebugType=None -p:DebugSymbols=false `
            "-p:BuildStamp=$Version" "-p:AssemblyVersion=$peVersion" `
            -o $cmdPubDir 2>&1
        if ($LASTEXITCODE -ne 0) {
            $pubOut | ForEach-Object { Write-Host "  $_" }
            Write-Host "build-commander: FAIL (dotnet publish exited $LASTEXITCODE)" -ForegroundColor Red
            exit 1
        }
        $stageResult = Copy-CommanderPayload -SourceDir $cmdPubDir -DestinationDir $resolvedOut
        if ($stageResult.Failed.Count -gt 0) {
            Write-Host "build-commander: FAIL (could not stage: $($stageResult.Failed -join ', '))" -ForegroundColor Red
            exit 1
        }
        Write-Host "  Built OK ($($driveCfg.Word))"
    } finally {
        Remove-FileDoItem -Path $cmdPubDir -Permanent -IgnoreErrors
        $env:CommanderDriveClientId = $priorDriveId
        $env:CommanderDriveClientSecret = $priorDriveSecret
        if ($hasPriorEnvVersion) { $env:VERSION = $priorEnvVersion } else { Remove-Item Env:VERSION -ErrorAction SilentlyContinue }
        $driveCfg = $null
        $priorDriveId = $null
        $priorDriveSecret = $null
    }

    $builtExe = Join-Path $resolvedOut 'filedo_commander.exe'

    if ($Test) {
        Write-Host 'Testing FileDO Commander (smoke + headless --selftest) ...'
        $problems = [System.Collections.Generic.List[string]]::new()
        if (-not (Test-FileDoPath -Path $builtExe -PathType Leaf)) {
            $problems.Add('filedo_commander.exe is missing')
        } else {
            $cmdStamp = Get-FileDoFileVersion -Path $builtExe
            if ($cmdStamp -ne $peVersion) {
                $problems.Add("filedo_commander.exe PE version is '$cmdStamp', want '$peVersion'")
            }
        }
        foreach ($reqDir in @('schemes', 'addons', 'fms-share-worker')) {
            if (-not (Test-FileDoPath -Path (Join-Path $resolvedOut $reqDir) -PathType Container)) {
                $problems.Add("missing runtime folder: $reqDir")
            }
        }
        $workerExe = Join-Path $resolvedOut 'fms-share-worker\fms-share-worker.exe'
        if (-not (Test-FileDoPath -Path $workerExe -PathType Leaf) -or -not (Test-FileDoPath -Path "$workerExe.sha256" -PathType Leaf)) {
            $problems.Add('fms-share-worker\fms-share-worker.exe or its .sha256 is missing')
        } else {
            $workerWant = ((Get-Content -LiteralPath "$workerExe.sha256" -Raw).Trim() -split '\s+')[0]
            if ((Get-FileDoSha256 -Path $workerExe -Upper) -ne $workerWant) {
                $problems.Add('fms-share-worker.exe does not match its .sha256')
            }
        }
        if ($problems.Count -gt 0) {
            foreach ($p in $problems) { Write-Host "  FAIL  $p" -ForegroundColor Red }
            Write-Host "build-commander: FAIL (smoke: $($problems -join '; '))" -ForegroundColor Red
            exit 1
        }

        $cmdEvidence = Join-Path $root ("temp\evidence\build-commander-$Version-" + [guid]::NewGuid().ToString('N').Substring(0, 8))
        New-FileDoDirectory -Path $cmdEvidence
        $evResult = Copy-CommanderPayload -SourceDir $resolvedOut -DestinationDir $cmdEvidence
        if ($evResult.Failed.Count -gt 0) {
            Write-Host "build-commander: COULD NOT VERIFY (could not stage selftest copy: $($evResult.Failed -join ', '))" -ForegroundColor Yellow
            exit 2
        }
        $cmdLog = Join-Path $cmdEvidence 'filedo_commander_selftest.log'
        $priorCli = $env:FILEDO_CLI
        $hasPriorCli = Test-Path Env:FILEDO_CLI
        if (-not $env:FILEDO_CLI) {
            $existingCli = Find-FileDoExe
            if (-not $existingCli) {
                $distCli = Join-Path $root 'dist\bin\filedo.exe'
                if (Test-FileDoPath -Path $distCli -PathType Leaf) { $existingCli = $distCli }
            }
            if ($existingCli) { $env:FILEDO_CLI = $existingCli }
        }
        try {
            $cmdTest = Start-Process (Join-Path $cmdEvidence 'filedo_commander.exe') -ArgumentList '--selftest' -WorkingDirectory $cmdEvidence -PassThru -Wait -WindowStyle Hidden
        } finally {
            if ($hasPriorCli) { $env:FILEDO_CLI = $priorCli } else { Remove-Item Env:FILEDO_CLI -ErrorAction SilentlyContinue }
        }
        if (-not (Test-FileDoPath -Path $cmdLog -PathType Leaf)) {
            Write-Host "build-commander: COULD NOT VERIFY (no selftest log; exit $($cmdTest.ExitCode))" -ForegroundColor Yellow
            exit 2
        }
        $cmdLogLines = @(Get-Content -LiteralPath $cmdLog)
        if ($cmdTest.ExitCode -ne 0) {
            $cmdFail = @($cmdLogLines | Where-Object { $_ -like 'FAIL *' -or $_ -like 'selftest:*' })
            foreach ($line in $cmdFail) { Write-Host "  $line" -ForegroundColor Red }
            Write-Host "build-commander: FAIL (selftest exited $($cmdTest.ExitCode))" -ForegroundColor Red
            exit 1
        }
        if (-not ($cmdLogLines -contains 'PASS  selftest:no-visible-windows')) {
            Write-Host 'build-commander: FAIL (headless guard missing: expected PASS  selftest:no-visible-windows)' -ForegroundColor Red
            exit 1
        }
        $selftestVerdict = ($cmdLogLines | Where-Object { $_ -like 'selftest:*' } | Select-Object -Last 1)
        Write-Host "  Selftest OK  $selftestVerdict"
    }

    if ($resolvedDeploy) {
        if (-not (Test-FileDoPath -Path $resolvedDeploy -PathType Container)) {
            Write-Host "Deploy skipped: $resolvedDeploy is not a folder." -ForegroundColor Yellow
        } elseif ([string]::Equals($resolvedDeploy, $resolvedOut, [StringComparison]::OrdinalIgnoreCase)) {
            Write-Host "Deploy skipped: target equals OutDir ($resolvedOut)."
        } else {
            Write-Host "Deploying Commander only to $resolvedDeploy ..." -NoNewline
            $deployResult = Copy-CommanderPayload -SourceDir $resolvedOut -DestinationDir $resolvedDeploy
            if ($deployResult.Failed.Count -eq 0) {
                Write-Host ' OK'
            } else {
                Write-Host " PARTIAL (not copied: $($deployResult.Failed -join ', '))" -ForegroundColor Yellow
            }
            if ($deployResult.Replaced) {
                Write-Host '  Replaced while running (old copy in _replaced\; restart Commander to pick up the new one).'
            }
        }
    }

    if ($Run) {
        Write-Host "Starting $builtExe ..."
        $proc = Start-Process -FilePath $builtExe -WorkingDirectory $resolvedOut -PassThru
        $waited = Invoke-FileDoJson -Operation 'wait' -Arguments @('wait', '--pid', "$($proc.Id)", '--timeout', '2s') -AllowExitCodes @(0, 2) -Step 'build-commander-startup-wait'
        if (-not $waited.Ok) {
            $sw = [Diagnostics.Stopwatch]::StartNew()
            Start-Sleep -Seconds 2
            if (-not $waited.Available) {
                Write-FileDoStatRecord -Step 'build-commander-startup-wait' -Way 'fallback' -Ms $sw.Elapsed.TotalMilliseconds -Reason (Get-FileDoFallbackReason) -Operation 'wait'
            }
        }
        $proc.Refresh()
        if ($proc.HasExited) {
            Write-Host "build-commander: FAIL (Commander exited during startup with code $($proc.ExitCode))" -ForegroundColor Red
            exit 1
        }
        Write-Host "Commander running (PID $($proc.Id))."
    }

    Write-Host "build-commander: PASS (version $Version, PE $peVersion, out $resolvedOut)" -ForegroundColor Green
    exit 0
} catch {
    Write-Host "build-commander: COULD NOT VERIFY (unexpected error at line $($_.InvocationInfo.ScriptLineNumber): $($_.Exception.Message))" -ForegroundColor Yellow
    exit 2
} finally {
    Pop-Location
}
