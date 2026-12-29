#Requires -Version 7.0
<#
.SYNOPSIS
  Proves the standalone FileDOServ MSI lifecycle on the STAGING VM (FILEDO-1820).

.DESCRIPTION
  Three modes:
    * Default (host orchestrator): locates windows-stage.ps1, prepares v1 and v2 MSIs
      (reusing -MsiV1/-MsiV2 or building via scripts\build-filedoserv-installer.ps1),
      pushes them with this script and filedoserv.exe to -Stage (default: STAGING,
      never HW11), runs -GuestMode elevated, pulls logs/results into -OutDir, and
      always runs windows-stage.ps1 release in finally (unless exit 3: another
      session holds the lease) so the lease is released and the VM is saved.
    * -GuestMode (elevated on the stage VM): runs four lifecycle cases and writes
      results.json, guest.log, and verbose msiexec logs under -OutDir:
        1. fresh-install      - defaults: status --json works for installing account,
                                history recording OFF, administrator queries OFF.
        2. upgrade-v1-to-v2   - switches both features ON via Modify, upgrades v1 -> v2
                                with no flags, confirms account, history, and admin
                                queries are preserved.
        3. clean-uninstall    - uninstalls v2, confirms no FileDOServ service, no
                                %ProgramFiles%\FileDO Service\, no %ProgramData%\FileDO Service\,
                                and no Uninstall entry remain.
        4. plain-exe-takeover - installs via plain filedoserv.exe install with asymmetric
                                settings (--history --no-admin-queries), installs v2 MSI
                                over it with no flags, confirms settings preserved, then
                                cleanly uninstalls and confirms no service or folders remain.
    * -SelfTest: fast offline check (no VM, no service, no Program Files/ProgramData)
      verifying AST parse, assertion helpers, script shape, and release-on-exit via a
      stubbed windows-stage.ps1 on both success and failure paths.

  Exit code: 0 = PASS, 1 = FAIL, 2 = COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    [switch]$SelfTest,
    [switch]$GuestMode,
    [string]$Stage = 'STAGING',
    [string]$Work = 'fdservstage',
    [string]$MsiV1,
    [string]$MsiV2,
    [string]$ServiceExe,
    [string]$VersionV1,
    [string]$VersionV2,
    [string]$OutDir,
    [int]$TimeoutSeconds = 900,
    [string]$StageScript
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:ServiceName = 'FileDOServ'
$script:DisplayName = 'FileDO Service'
$script:ProgramDirName = 'FileDO Service'
$script:PassCount = 0
$script:FailCount = 0
$script:StoppedReason = ''
$script:Checks = [System.Collections.Generic.List[object]]::new()
$script:LogPath = ''
$script:MsiStep = 0

function Write-ProofLog([string]$Message) {
    Write-Host $Message
    if ($script:LogPath) {
        Add-Content -LiteralPath $script:LogPath -Value $Message -Encoding UTF8
    }
}

function Add-ProofCheck([string]$Case, [string]$Name, [bool]$Ok, [string]$Detail = '') {
    if ($Ok) {
        $script:PassCount++
        $tag = 'PASS'
    } else {
        $script:FailCount++
        $tag = 'FAIL'
    }
    $script:Checks.Add([pscustomobject]@{
        case   = $Case
        name   = $Name
        ok     = $Ok
        detail = $Detail
    })
    Write-ProofLog "  $tag  [$Case] $Name $Detail"
}

function ConvertTo-FourFieldVersion($Version) {
    $v = [version]"$Version"
    return [version]::new($v.Major, $v.Minor, [Math]::Max(0, $v.Build), [Math]::Max(0, $v.Revision))
}

function ConvertTo-MsiProductVersion([string]$Stamp) {
    $dt = [datetime]::MinValue
    if ($Stamp -notmatch '^\d{10}$' -or -not [datetime]::TryParseExact(
            $Stamp, 'yyMMddHHmm',
            [Globalization.CultureInfo]::InvariantCulture,
            [Globalization.DateTimeStyles]::None,
            [ref]$dt)) {
        throw "Version '$Stamp' is not a valid yyMMddHHmm stamp"
    }
    return "{0}.{1}.{2}" -f ($dt.Year % 100), $dt.Month, (
        ($dt.Day - 1) * 1440 + $dt.Hour * 60 + $dt.Minute)
}

function Get-DefaultStampPair([datetime]$Now = (Get-Date)) {
    $v1 = $Now.AddMinutes(-1).ToString('yyMMddHHmm')
    $v2 = $Now.ToString('yyMMddHHmm')
    if ($v1 -eq $v2) { $v2 = $Now.AddMinutes(1).ToString('yyMMddHHmm') }
    return [pscustomobject]@{ V1 = $v1; V2 = $v2 }
}

function Test-VersionOrder($V1, $V2) {
    return (ConvertTo-FourFieldVersion $V2) -gt (ConvertTo-FourFieldVersion $V1)
}

function Get-OptionalBoolProperty($Obj, [string]$Name, [bool]$Default = $false) {
    if ($null -eq $Obj) { return $Default }
    $prop = $Obj.PSObject.Properties[$Name]
    if ($null -eq $prop -or $null -eq $prop.Value) { return $Default }
    return [bool]$prop.Value
}

function Get-OptionalProperty($Obj, [string]$Name, $Default = $null) {
    if ($null -eq $Obj) { return $Default }
    $prop = $Obj.PSObject.Properties[$Name]
    if ($null -eq $prop) { return $Default }
    return $prop.Value
}

function Test-StatusSnapshot($Status, [bool]$WantHistory, [bool]$WantAdminQueries) {
    if ($null -eq $Status) {
        return [pscustomobject]@{ Ok = $false; Detail = 'status JSON is null' }
    }
    $histProp = $Status.PSObject.Properties['history']
    if ($null -eq $histProp -or $null -eq $histProp.Value) {
        return [pscustomobject]@{ Ok = $false; Detail = 'status JSON missing history object' }
    }
    $adminProp = $Status.PSObject.Properties['adminQueries']
    if ($null -eq $adminProp -or $null -eq $adminProp.Value) {
        return [pscustomobject]@{ Ok = $false; Detail = 'status JSON missing adminQueries field' }
    }
    $gotHistory = Get-OptionalBoolProperty -Obj $histProp.Value -Name 'enabled' -Default $false
    $gotAdmin = [bool]$adminProp.Value
    $ok = ($gotHistory -eq $WantHistory) -and ($gotAdmin -eq $WantAdminQueries)
    return [pscustomobject]@{
        Ok     = $ok
        Detail = "history.enabled=$gotHistory (want $WantHistory), adminQueries=$gotAdmin (want $WantAdminQueries)"
    }
}

function Test-ConfigMatches($Cfg, [string]$WantSid, [bool]$WantNoHistory, [bool]$WantNoAdminQueries) {
    if ($null -eq $Cfg) {
        return [pscustomobject]@{ Ok = $false; Detail = 'config.json is null' }
    }
    $gotSid = [string](Get-OptionalProperty -Obj $Cfg -Name 'account' -Default '')
    $gotNoHistory = Get-OptionalBoolProperty -Obj $Cfg -Name 'noHistory' -Default $false
    $gotNoAdmin = Get-OptionalBoolProperty -Obj $Cfg -Name 'noAdminQueries' -Default $false
    $ok = ($gotSid -eq $WantSid) -and ($gotNoHistory -eq $WantNoHistory) -and ($gotNoAdmin -eq $WantNoAdminQueries)
    return [pscustomobject]@{
        Ok     = $ok
        Detail = "account=$gotSid (want $WantSid), noHistory=$gotNoHistory (want $WantNoHistory), noAdminQueries=$gotNoAdmin (want $WantNoAdminQueries)"
    }
}

function Test-CleanState([bool]$ServiceExists, [bool]$ProgramDirExists, [bool]$DataDirExists, [int]$ArpCount) {
    $ok = (-not $ServiceExists) -and (-not $ProgramDirExists) -and (-not $DataDirExists) -and ($ArpCount -eq 0)
    return [pscustomobject]@{
        Ok     = $ok
        Detail = "service=$ServiceExists, programDir=$ProgramDirExists, dataDir=$DataDirExists, arp=$ArpCount"
    }
}

function Format-ProofVerdict([int]$Pass, [int]$Fail, [string]$Stopped = '') {
    $ran = $Pass + $Fail
    if ($Fail -gt 0) {
        return [pscustomobject]@{ Code = 1; Line = "prove-filedoserv-installer: FAIL (run=$ran failed=$Fail)" }
    }
    if ($Stopped) {
        return [pscustomobject]@{ Code = 2; Line = "prove-filedoserv-installer: COULD NOT VERIFY (run=$ran, stopped: $Stopped)" }
    }
    if ($ran -eq 0) {
        return [pscustomobject]@{ Code = 2; Line = 'prove-filedoserv-installer: COULD NOT VERIFY (run=0, no check ran)' }
    }
    return [pscustomobject]@{ Code = 0; Line = "prove-filedoserv-installer: PASS (run=$ran)" }
}

function Find-StageScript([string]$Override) {
    if ($Override) {
        if (Test-Path -LiteralPath $Override -PathType Leaf) { return (Resolve-Path -LiteralPath $Override).ProviderPath }
        return $null
    }
    $candidates = [System.Collections.Generic.List[string]]::new()
    if ($env:SZA_HARNESS_ROOT) { $candidates.Add((Join-Path $env:SZA_HARNESS_ROOT 'devices\windows-stage.ps1')) }
    if ($env:CLAUDE_PLUGIN_ROOT) { $candidates.Add((Join-Path $env:CLAUDE_PLUGIN_ROOT 'tools\harness\devices\windows-stage.ps1')) }
    $cache = Join-Path $env:USERPROFILE '.claude\plugins\cache\sza-unified-rules\sza'
    if (Test-Path -LiteralPath $cache -PathType Container) {
        $newest = Get-ChildItem -LiteralPath $cache -Directory -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -match '^\d+(\.\d+)+$' } |
            Sort-Object { [version]$_.Name } |
            Select-Object -Last 1
        if ($newest) { $candidates.Add((Join-Path $newest.FullName 'tools\harness\devices\windows-stage.ps1')) }
    }
    $candidates.Add('P:\WEB\sza-unified-rules\tools\harness\devices\windows-stage.ps1')
    foreach ($c in $candidates) {
        if (Test-Path -LiteralPath $c -PathType Leaf) { return (Resolve-Path -LiteralPath $c).ProviderPath }
    }
    return $null
}

function Get-MsiProductVersionLocal([string]$MsiPath) {
    $full = (Resolve-Path -LiteralPath $MsiPath).ProviderPath
    $installer = $null; $db = $null; $view = $null; $record = $null
    try {
        $installer = New-Object -ComObject WindowsInstaller.Installer
        $db = $installer.OpenDatabase($full, 0)
        $view = $db.OpenView("SELECT ``Value`` FROM ``Property`` WHERE ``Property``='ProductVersion'")
        [void]$view.Execute()
        $record = $view.Fetch()
        if ($null -eq $record) { throw "$MsiPath has no ProductVersion" }
        return [version]$record.StringData(1)
    } finally {
        if ($null -ne $view) { try { [void]$view.Close() } catch {} }
        foreach ($com in @($record, $view, $db, $installer)) {
            if ($null -ne $com) { try { [void][Runtime.InteropServices.Marshal]::ReleaseComObject($com) } catch {} }
        }
    }
}

function Get-ServiceArpEntries {
    $rows = [System.Collections.Generic.List[object]]::new()
    foreach ($hive in @(
            'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall',
            'HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall')) {
        if (-not (Test-Path -LiteralPath $hive)) { continue }
        foreach ($key in @(Get-ChildItem -LiteralPath $hive -ErrorAction SilentlyContinue)) {
            $props = Get-ItemProperty -LiteralPath $key.PSPath -ErrorAction SilentlyContinue
            if ($null -eq $props) { continue }
            $name = [string](Get-OptionalProperty -Obj $props -Name 'DisplayName' -Default '')
            if ($name -ne $script:DisplayName) { continue }
            $rows.Add([pscustomobject]@{
                Key     = $key.PSChildName
                Version = [string](Get-OptionalProperty -Obj $props -Name 'DisplayVersion' -Default '')
                Hidden  = ([int](Get-OptionalProperty -Obj $props -Name 'SystemComponent' -Default 0) -eq 1)
                Msi     = ([int](Get-OptionalProperty -Obj $props -Name 'WindowsInstaller' -Default 0) -eq 1)
            })
        }
    }
    return $rows.ToArray()
}

function Format-ArpVersions($Rows) {
    return (@($Rows | ForEach-Object { [string]$_.Version }) -join ',')
}

function Get-ServiceStatusText {
    $svc = Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue
    if ($null -eq $svc) { return 'missing' }
    return [string]$svc.Status
}

function Invoke-MsiAction([string]$Label, [string[]]$MsiArgs, [string]$MsiLogDir) {
    $script:MsiStep++
    $logFile = Join-Path $MsiLogDir ("{0:D2}-{1}.log" -f $script:MsiStep, $Label)
    $allArgs = @($MsiArgs) + @('/qn', '/norestart', '/l*v', "`"$logFile`"")
    for ($attempt = 1; $attempt -le 15; $attempt++) {
        $proc = Start-Process -FilePath 'msiexec.exe' -ArgumentList $allArgs -Wait -PassThru
        Write-ProofLog "    msiexec [$Label] exit=$($proc.ExitCode) attempt=$attempt log=$(Split-Path -Leaf $logFile)"
        if ($proc.ExitCode -ne 1618 -or $attempt -eq 15) {
            return [pscustomobject]@{ ExitCode = $proc.ExitCode; LogFile = $logFile }
        }
        Write-ProofLog "    msiexec [$Label] waiting 10s for Windows Installer mutex (1618)"
        Start-Sleep -Seconds 10
    }
}

function Wait-ServiceState([bool]$WantRunning, [int]$Seconds = 20) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ($true) {
        $svc = Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue
        if ($WantRunning) {
            if ($null -ne $svc -and $svc.Status -eq [ServiceProcess.ServiceControllerStatus]::Running) { return $true }
        } else {
            if ($null -eq $svc) { return $true }
        }
        if ((Get-Date) -ge $deadline) { return $false }
        Start-Sleep -Milliseconds 300
    }
}

function Read-InstalledStatus([string]$ExePath, [int]$WaitSeconds = 10) {
    $deadline = (Get-Date).AddSeconds($WaitSeconds)
    $lastOut = ''
    $lastExit = -1
    while ($true) {
        $lastOut = (& $ExePath status --json 2>&1 | Out-String).Trim()
        $lastExit = $LASTEXITCODE
        if ($lastExit -eq 0) {
            try {
                $obj = $lastOut | ConvertFrom-Json
                return [pscustomobject]@{ Ok = $true; ExitCode = 0; Status = $obj; Raw = $lastOut }
            } catch {
                return [pscustomobject]@{ Ok = $false; ExitCode = 0; Status = $null; Raw = "invalid JSON: $lastOut" }
            }
        }
        if ((Get-Date) -ge $deadline) {
            return [pscustomobject]@{ Ok = $false; ExitCode = $lastExit; Status = $null; Raw = $lastOut }
        }
        Start-Sleep -Milliseconds 300
    }
}

function Read-ServiceConfig([string]$ConfigPath) {
    if (-not (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) { return $null }
    return (Get-Content -LiteralPath $ConfigPath -Raw -Encoding UTF8 | ConvertFrom-Json)
}

function Clear-ServiceState([string]$FallbackExe, [string]$MsiLogDir) {
    foreach ($entry in @(Get-ServiceArpEntries | Where-Object { $_.Msi })) {
        [void](Invoke-MsiAction -Label 'cleanup-msi' -MsiArgs @('/x', $entry.Key) -MsiLogDir $MsiLogDir)
    }
    $svc = Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue
    $programDir = Join-Path $env:ProgramFiles $script:ProgramDirName
    $dataDir = Join-Path $env:ProgramData $script:ProgramDirName
    if ($null -ne $svc -or (Test-Path -LiteralPath $programDir) -or (Test-Path -LiteralPath $dataDir)) {
        $installedExe = Join-Path $programDir 'filedoserv.exe'
        $exe = if ($FallbackExe -and (Test-Path -LiteralPath $FallbackExe -PathType Leaf)) { $FallbackExe }
               elseif (Test-Path -LiteralPath $installedExe -PathType Leaf) { $installedExe }
               else { $null }
        if ($exe) {
            $out = (& $exe uninstall 2>&1 | Out-String).Trim()
            Write-ProofLog "    cleanup exe uninstall exit=$LASTEXITCODE out=$out"
        }
    }
    [void](Wait-ServiceState -WantRunning $false -Seconds 10)
}

function Invoke-GuestLifecycle {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [Security.Principal.WindowsPrincipal]$identity
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        Write-Host 'prove-filedoserv-installer: COULD NOT VERIFY (run=0, GuestMode must run elevated)'
        return 2
    }
    if (-not $MsiV1 -or -not $MsiV2 -or -not $ServiceExe) {
        Write-Host 'prove-filedoserv-installer: COULD NOT VERIFY (run=0, GuestMode requires -MsiV1, -MsiV2, -ServiceExe)'
        return 2
    }
    if (-not $OutDir) { $OutDir = Join-Path (Get-Location).ProviderPath 'out' }
    $msiLogDir = Join-Path $OutDir 'msi-logs'
    if (Test-Path -LiteralPath $msiLogDir) { Remove-Item -LiteralPath $msiLogDir -Recurse -Force -ErrorAction SilentlyContinue }
    New-Item -ItemType Directory -Force -Path $msiLogDir | Out-Null
    $script:LogPath = Join-Path $OutDir 'guest.log'
    '' | Set-Content -LiteralPath $script:LogPath -Encoding UTF8

    $msiV1Full = (Resolve-Path -LiteralPath $MsiV1).ProviderPath
    $msiV2Full = (Resolve-Path -LiteralPath $MsiV2).ProviderPath
    $svcExeFull = (Resolve-Path -LiteralPath $ServiceExe).ProviderPath
    $programDir = Join-Path $env:ProgramFiles $script:ProgramDirName
    $installedExe = Join-Path $programDir 'filedoserv.exe'
    $dataDir = Join-Path $env:ProgramData $script:ProgramDirName
    $configPath = Join-Path $dataDir 'config.json'
    $userName = $identity.Name
    $userSid = $identity.User.Value
    $v1Ver = $null
    $v2Ver = $null

    try {
        $v1Ver = ConvertTo-FourFieldVersion (Get-MsiProductVersionLocal -MsiPath $msiV1Full)
        $v2Ver = ConvertTo-FourFieldVersion (Get-MsiProductVersionLocal -MsiPath $msiV2Full)
        Write-ProofLog "FileDOServ MSI proof on $env:COMPUTERNAME as $userName ($userSid)"
        Write-ProofLog "v1=$v1Ver ($(Split-Path -Leaf $msiV1Full)) v2=$v2Ver ($(Split-Path -Leaf $msiV2Full))"
        Add-ProofCheck 'setup' 'versions-ordered' (Test-VersionOrder $v1Ver $v2Ver) "$v1Ver < $v2Ver"

        $baseSvc = Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue
        $baseArp = @(Get-ServiceArpEntries)
        if ($null -ne $baseSvc -or $baseArp.Count -gt 0 -or (Test-Path -LiteralPath $programDir) -or (Test-Path -LiteralPath $dataDir)) {
            Write-ProofLog 'baseline: pre-existing FileDOServ state detected; cleaning before Case 1'
            Clear-ServiceState -FallbackExe $svcExeFull -MsiLogDir $msiLogDir
        }

        # Case 1: Fresh install (defaults: history OFF, admin queries OFF)
        Write-ProofLog '== Case 1: fresh-install =='
        $r = Invoke-MsiAction -Label 'fresh-v1' -MsiArgs @('/i', "`"$msiV1Full`"") -MsiLogDir $msiLogDir
        Add-ProofCheck 'fresh-install' 'msiexec-exit-0' ($r.ExitCode -eq 0) "exit=$($r.ExitCode)"
        $arp = @(Get-ServiceArpEntries | Where-Object { -not $_.Hidden })
        $arpVerOk = ($arp.Count -eq 1) -and ((ConvertTo-FourFieldVersion $arp[0].Version) -eq $v1Ver)
        Add-ProofCheck 'fresh-install' 'arp-entry-v1' $arpVerOk "count=$($arp.Count) version=$(Format-ArpVersions $arp)"
        $running = Wait-ServiceState -WantRunning $true -Seconds 20
        Add-ProofCheck 'fresh-install' 'service-running' $running "state=$(Get-ServiceStatusText)"
        $st = Read-InstalledStatus -ExePath $installedExe -WaitSeconds 10
        Add-ProofCheck 'fresh-install' 'status-answers-installer-account' $st.Ok "exit=$($st.ExitCode) $($st.Raw)"
        $stCheck = if ($st.Ok) { Test-StatusSnapshot -Status $st.Status -WantHistory $false -WantAdminQueries $false } else { [pscustomobject]@{ Ok = $false; Detail = 'no status' } }
        Add-ProofCheck 'fresh-install' 'defaults-off-in-status' $stCheck.Ok $stCheck.Detail
        $licensesOk = (Test-Path -LiteralPath (Join-Path $programDir 'LICENSE.txt')) -and (Test-Path -LiteralPath (Join-Path $programDir 'THIRD-PARTY-NOTICES.txt'))
        Add-ProofCheck 'fresh-install' 'license-files-installed' $licensesOk "dir=$programDir"
        $cfg = Read-ServiceConfig -ConfigPath $configPath
        $cfgCheck = Test-ConfigMatches -Cfg $cfg -WantSid $userSid -WantNoHistory $true -WantNoAdminQueries $true
        Add-ProofCheck 'fresh-install' 'defaults-off-and-account-in-config' $cfgCheck.Ok $cfgCheck.Detail

        # Case 2: In-place upgrade (v1 -> v2) keeping non-default settings (history ON, admin queries ON)
        Write-ProofLog '== Case 2: upgrade-v1-to-v2 =='
        $rMod = Invoke-MsiAction -Label 'modify-v1-enable-both' -MsiArgs @('/i', "`"$msiV1Full`"", 'ADDLOCAL=HistoryRecording,AdminQueries') -MsiLogDir $msiLogDir
        Add-ProofCheck 'upgrade-v1-to-v2' 'modify-v1-enable-both-exit-0' ($rMod.ExitCode -eq 0) "exit=$($rMod.ExitCode)"
        $running = Wait-ServiceState -WantRunning $true -Seconds 20
        Add-ProofCheck 'upgrade-v1-to-v2' 'service-running-after-modify' $running "state=$(Get-ServiceStatusText)"
        $stMod = Read-InstalledStatus -ExePath $installedExe -WaitSeconds 10
        $stModCheck = if ($stMod.Ok) { Test-StatusSnapshot -Status $stMod.Status -WantHistory $true -WantAdminQueries $true } else { [pscustomobject]@{ Ok = $false; Detail = $stMod.Raw } }
        Add-ProofCheck 'upgrade-v1-to-v2' 'modify-enabled-both-in-status' $stModCheck.Ok $stModCheck.Detail
        $cfgMod = Read-ServiceConfig -ConfigPath $configPath
        $cfgModCheck = Test-ConfigMatches -Cfg $cfgMod -WantSid $userSid -WantNoHistory $false -WantNoAdminQueries $false
        Add-ProofCheck 'upgrade-v1-to-v2' 'modify-enabled-both-in-config' $cfgModCheck.Ok $cfgModCheck.Detail

        $rUpg = Invoke-MsiAction -Label 'upgrade-v2' -MsiArgs @('/i', "`"$msiV2Full`"") -MsiLogDir $msiLogDir
        Add-ProofCheck 'upgrade-v1-to-v2' 'upgrade-exit-0' ($rUpg.ExitCode -eq 0) "exit=$($rUpg.ExitCode)"
        $arp = @(Get-ServiceArpEntries | Where-Object { -not $_.Hidden })
        $arpVerOk = ($arp.Count -eq 1) -and ((ConvertTo-FourFieldVersion $arp[0].Version) -eq $v2Ver)
        Add-ProofCheck 'upgrade-v1-to-v2' 'arp-entry-v2-single' $arpVerOk "count=$($arp.Count) version=$(Format-ArpVersions $arp)"
        $running = Wait-ServiceState -WantRunning $true -Seconds 20
        Add-ProofCheck 'upgrade-v1-to-v2' 'service-running-after-upgrade' $running "state=$(Get-ServiceStatusText)"
        $stUpg = Read-InstalledStatus -ExePath $installedExe -WaitSeconds 10
        $stUpgCheck = if ($stUpg.Ok) { Test-StatusSnapshot -Status $stUpg.Status -WantHistory $true -WantAdminQueries $true } else { [pscustomobject]@{ Ok = $false; Detail = $stUpg.Raw } }
        Add-ProofCheck 'upgrade-v1-to-v2' 'settings-preserved-in-status' $stUpgCheck.Ok $stUpgCheck.Detail
        $licensesOk = (Test-Path -LiteralPath (Join-Path $programDir 'LICENSE.txt')) -and (Test-Path -LiteralPath (Join-Path $programDir 'THIRD-PARTY-NOTICES.txt'))
        Add-ProofCheck 'upgrade-v1-to-v2' 'license-files-kept' $licensesOk "dir=$programDir"
        $cfgUpg = Read-ServiceConfig -ConfigPath $configPath
        $cfgUpgCheck = Test-ConfigMatches -Cfg $cfgUpg -WantSid $userSid -WantNoHistory $false -WantNoAdminQueries $false
        Add-ProofCheck 'upgrade-v1-to-v2' 'settings-preserved-in-config' $cfgUpgCheck.Ok $cfgUpgCheck.Detail

        # Case 3: Clean uninstall
        Write-ProofLog '== Case 3: clean-uninstall =='
        $rDel = Invoke-MsiAction -Label 'uninstall-v2' -MsiArgs @('/x', "`"$msiV2Full`"") -MsiLogDir $msiLogDir
        Add-ProofCheck 'clean-uninstall' 'uninstall-exit-0' ($rDel.ExitCode -eq 0) "exit=$($rDel.ExitCode)"
        [void](Wait-ServiceState -WantRunning $false -Seconds 15)
        $clean = Test-CleanState `
            -ServiceExists ($null -ne (Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue)) `
            -ProgramDirExists (Test-Path -LiteralPath $programDir) `
            -DataDirExists (Test-Path -LiteralPath $dataDir) `
            -ArpCount @(Get-ServiceArpEntries).Count
        Add-ProofCheck 'clean-uninstall' 'service-and-folders-removed' $clean.Ok $clean.Detail

        # Case 4: Takeover of a plain-exe install (asymmetric: history ON, admin queries OFF) + clean uninstall
        Write-ProofLog '== Case 4: plain-exe-takeover =='
        $plainOut = (& $svcExeFull install --account $userName --history --no-admin-queries 2>&1 | Out-String).Trim()
        $plainExit = $LASTEXITCODE
        Add-ProofCheck 'plain-exe-takeover' 'plain-exe-install-exit-0' ($plainExit -eq 0) "exit=$plainExit $plainOut"
        $running = Wait-ServiceState -WantRunning $true -Seconds 20
        Add-ProofCheck 'plain-exe-takeover' 'plain-exe-service-running' $running "state=$(Get-ServiceStatusText)"
        $stPlain = Read-InstalledStatus -ExePath $installedExe -WaitSeconds 10
        $stPlainCheck = if ($stPlain.Ok) { Test-StatusSnapshot -Status $stPlain.Status -WantHistory $true -WantAdminQueries $false } else { [pscustomobject]@{ Ok = $false; Detail = $stPlain.Raw } }
        Add-ProofCheck 'plain-exe-takeover' 'plain-exe-asymmetric-in-status' $stPlainCheck.Ok $stPlainCheck.Detail
        $cfgPlain = Read-ServiceConfig -ConfigPath $configPath
        $cfgPlainCheck = Test-ConfigMatches -Cfg $cfgPlain -WantSid $userSid -WantNoHistory $false -WantNoAdminQueries $true
        Add-ProofCheck 'plain-exe-takeover' 'plain-exe-asymmetric-in-config' $cfgPlainCheck.Ok $cfgPlainCheck.Detail

        $rTake = Invoke-MsiAction -Label 'takeover-v2' -MsiArgs @('/i', "`"$msiV2Full`"") -MsiLogDir $msiLogDir
        Add-ProofCheck 'plain-exe-takeover' 'msi-takeover-exit-0' ($rTake.ExitCode -eq 0) "exit=$($rTake.ExitCode)"
        $arp = @(Get-ServiceArpEntries | Where-Object { -not $_.Hidden })
        $arpVerOk = ($arp.Count -eq 1) -and ((ConvertTo-FourFieldVersion $arp[0].Version) -eq $v2Ver)
        Add-ProofCheck 'plain-exe-takeover' 'arp-entry-v2-after-takeover' $arpVerOk "count=$($arp.Count) version=$(Format-ArpVersions $arp)"
        $running = Wait-ServiceState -WantRunning $true -Seconds 20
        Add-ProofCheck 'plain-exe-takeover' 'service-running-after-takeover' $running "state=$(Get-ServiceStatusText)"
        $stTake = Read-InstalledStatus -ExePath $installedExe -WaitSeconds 10
        $stTakeCheck = if ($stTake.Ok) { Test-StatusSnapshot -Status $stTake.Status -WantHistory $true -WantAdminQueries $false } else { [pscustomobject]@{ Ok = $false; Detail = $stTake.Raw } }
        Add-ProofCheck 'plain-exe-takeover' 'settings-preserved-in-status' $stTakeCheck.Ok $stTakeCheck.Detail
        $cfgTake = Read-ServiceConfig -ConfigPath $configPath
        $cfgTakeCheck = Test-ConfigMatches -Cfg $cfgTake -WantSid $userSid -WantNoHistory $false -WantNoAdminQueries $true
        Add-ProofCheck 'plain-exe-takeover' 'settings-preserved-in-config' $cfgTakeCheck.Ok $cfgTakeCheck.Detail

        $rDel2 = Invoke-MsiAction -Label 'uninstall-after-takeover' -MsiArgs @('/x', "`"$msiV2Full`"") -MsiLogDir $msiLogDir
        Add-ProofCheck 'plain-exe-takeover' 'post-takeover-uninstall-exit-0' ($rDel2.ExitCode -eq 0) "exit=$($rDel2.ExitCode)"
        [void](Wait-ServiceState -WantRunning $false -Seconds 15)
        $clean2 = Test-CleanState `
            -ServiceExists ($null -ne (Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue)) `
            -ProgramDirExists (Test-Path -LiteralPath $programDir) `
            -DataDirExists (Test-Path -LiteralPath $dataDir) `
            -ArpCount @(Get-ServiceArpEntries).Count
        Add-ProofCheck 'plain-exe-takeover' 'post-takeover-clean' $clean2.Ok $clean2.Detail
    } catch {
        $script:StoppedReason = $_.Exception.Message
        Write-ProofLog "STOPPED: $($_.Exception.Message)"
    } finally {
        try {
            $leftover = (Get-Service -Name $script:ServiceName -ErrorAction SilentlyContinue) -or
                        (@(Get-ServiceArpEntries).Count -gt 0) -or
                        (Test-Path -LiteralPath $programDir) -or
                        (Test-Path -LiteralPath $dataDir)
            if ($leftover) {
                Write-ProofLog 'finally: cleaning leftover FileDOServ state'
                Clear-ServiceState -FallbackExe $svcExeFull -MsiLogDir $msiLogDir
            }
        } catch {
            Write-ProofLog "finally cleanup error: $($_.Exception.Message)"
        }
    }

    $verdict = Format-ProofVerdict -Pass $script:PassCount -Fail $script:FailCount -Stopped $script:StoppedReason
    Write-ProofLog $verdict.Line
    $report = [ordered]@{
        computer  = $env:COMPUTERNAME
        user      = $userName
        userSid   = $userSid
        v1Version = if ($v1Ver) { "$v1Ver" } else { '' }
        v2Version = if ($v2Ver) { "$v2Ver" } else { '' }
        pass      = $script:PassCount
        fail      = $script:FailCount
        stopped   = $script:StoppedReason
        exitCode  = $verdict.Code
        verdict   = $verdict.Line
        timestamp = (Get-Date).ToString('o')
        checks    = $script:Checks.ToArray()
    }
    $report | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $OutDir 'results.json') -Encoding UTF8
    return $verdict.Code
}

function Invoke-BuildMsiIfNeeded([string]$Root, [string]$Version, [string]$ExePath, [string]$MsiOutDir) {
    $builder = Join-Path $Root 'scripts\build-filedoserv-installer.ps1'
    $argsList = @('-NoProfile', '-File', $builder, '-Version', $Version, '-ServiceExe', $ExePath, '-OutDir', $MsiOutDir)
    $permit = if ($env:SZA_HARNESS_ROOT) { Join-Path $env:SZA_HARNESS_ROOT 'portfolio\with-build-permit.ps1' } else { '' }
    if ($env:SZA_PQ_PERMIT_ID -and $permit -and (Test-Path -LiteralPath $permit -PathType Leaf)) {
        & pwsh -NoProfile -File $permit -- pwsh @argsList | Out-Host
    } else {
        & pwsh @argsList | Out-Host
    }
    if ($LASTEXITCODE -ne 0) {
        throw "build-filedoserv-installer.ps1 failed for version $Version (exit $LASTEXITCODE)"
    }
    return Join-Path $MsiOutDir "FileDOServ-$Version-x64.msi"
}

function Invoke-HostOrchestrator {
    $repo = Split-Path -Parent $PSScriptRoot
    $resolvedStage = Find-StageScript -Override $StageScript
    if (-not $resolvedStage) {
        Write-Host 'prove-filedoserv-installer: COULD NOT VERIFY (windows-stage.ps1 not found)'
        return 2
    }

    $stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
    if (-not $OutDir) {
        $OutDir = Join-Path $repo "temp\evidence\filedoserv-installer-$stamp"
    }
    $outFull = [IO.Path]::GetFullPath($OutDir)
    New-Item -ItemType Directory -Force -Path $outFull | Out-Null

    if (-not $ServiceExe) {
        $ServiceExe = Join-Path $repo 'dist\filedoserv\filedoserv.exe'
    }
    if (-not (Test-Path -LiteralPath $ServiceExe -PathType Leaf)) {
        Write-Host "prove-filedoserv-installer: COULD NOT VERIFY (service exe not found: $ServiceExe)"
        return 2
    }
    $svcFull = (Resolve-Path -LiteralPath $ServiceExe).ProviderPath

    $pair = Get-DefaultStampPair
    if (-not $VersionV1) { $VersionV1 = $pair.V1 }
    if (-not $VersionV2) { $VersionV2 = $pair.V2 }

    $msiDir = Join-Path $outFull 'msi'
    try {
        if (-not $MsiV1) {
            $MsiV1 = Invoke-BuildMsiIfNeeded -Root $repo -Version $VersionV1 -ExePath $svcFull -MsiOutDir $msiDir
        }
        if (-not $MsiV2) {
            $MsiV2 = Invoke-BuildMsiIfNeeded -Root $repo -Version $VersionV2 -ExePath $svcFull -MsiOutDir $msiDir
        }
    } catch {
        Write-Host "prove-filedoserv-installer: COULD NOT VERIFY ($($_.Exception.Message))"
        return 2
    }

    if (-not (Test-Path -LiteralPath $MsiV1 -PathType Leaf) -or -not (Test-Path -LiteralPath $MsiV2 -PathType Leaf)) {
        Write-Host "prove-filedoserv-installer: COULD NOT VERIFY (MSI input missing: v1=$MsiV1 v2=$MsiV2)"
        return 2
    }
    $v1Full = (Resolve-Path -LiteralPath $MsiV1).ProviderPath
    $v2Full = (Resolve-Path -LiteralPath $MsiV2).ProviderPath
    $v1Name = Split-Path -Leaf $v1Full
    $v2Name = Split-Path -Leaf $v2Full
    if ($v1Name -eq $v2Name) {
        Write-Host "prove-filedoserv-installer: COULD NOT VERIFY (MsiV1 and MsiV2 must have distinct file names)"
        return 2
    }

    $stageBase = Join-Path $outFull 'push'
    New-Item -ItemType Directory -Force -Path (Join-Path $stageBase 'tests'), (Join-Path $stageBase 'msi'), (Join-Path $stageBase 'filedoserv') | Out-Null
    Copy-Item -LiteralPath $PSCommandPath -Destination (Join-Path $stageBase 'tests\prove-filedoserv-installer.ps1') -Force
    Copy-Item -LiteralPath $v1Full -Destination (Join-Path $stageBase "msi\$v1Name") -Force
    Copy-Item -LiteralPath $v2Full -Destination (Join-Path $stageBase "msi\$v2Name") -Force
    Copy-Item -LiteralPath $svcFull -Destination (Join-Path $stageBase 'filedoserv\filedoserv.exe') -Force

    $guestCmd = "& .\tests\prove-filedoserv-installer.ps1 -GuestMode -MsiV1 '.\msi\$v1Name' -MsiV2 '.\msi\$v2Name' -ServiceExe '.\filedoserv\filedoserv.exe' -OutDir '.\out'"
    $runExit = 2
    $claimedByOther = $false
    $releaseExit = 0
    try {
        Write-Host "prove-filedoserv-installer: running on stage '$Stage' via $resolvedStage"
        & pwsh -NoProfile -File $resolvedStage run `
            -Stage $Stage `
            -Base $stageBase `
            -Push 'tests\prove-filedoserv-installer.ps1,msi,filedoserv' `
            -Elevated `
            -Work $Work `
            -Hold `
            -TimeoutSeconds $TimeoutSeconds `
            -Reason 'FILEDO-1820 filedoserv installer lifecycle proof' `
            -Command $guestCmd `
            -Pull 'out' `
            -Out $outFull | Out-Host
        $runExit = $LASTEXITCODE
        if ($runExit -eq 3) { $claimedByOther = $true }
    } finally {
        if (-not $claimedByOther) {
            & pwsh -NoProfile -File $resolvedStage release -Stage $Stage | Out-Host
            $releaseExit = $LASTEXITCODE
            Write-Host "prove-filedoserv-installer: release -Stage $Stage exit=$releaseExit"
        }
    }

    if ($releaseExit -ne 0 -and $runExit -eq 0) {
        Write-Host "prove-filedoserv-installer: COULD NOT VERIFY (stage release exited $releaseExit after run passed)"
        return 2
    }
    foreach ($candidate in @(
            (Join-Path $outFull 'out\results.json'),
            (Join-Path $outFull 'pull\out\results.json'))) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            $res = Get-Content -LiteralPath $candidate -Raw -Encoding UTF8 | ConvertFrom-Json
            Write-Host $res.verdict
            return [int]$res.exitCode
        }
    }
    if ($runExit -eq 0) {
        Write-Host 'prove-filedoserv-installer: COULD NOT VERIFY (run exited 0 but results.json was not pulled)'
        return 2
    }
    Write-Host "prove-filedoserv-installer: $(if ($runExit -eq 1) { 'FAIL' } else { 'COULD NOT VERIFY' }) (stage run exited $runExit, no results.json)"
    return [int]$(if ($runExit -in 1, 2) { $runExit } else { 2 })
}

function Invoke-SelfTest {
    $failed = 0
    function Assert-ST([string]$Name, [bool]$Ok, [string]$Detail = '') {
        if ($Ok) {
            Write-Host "  PASS  $Name" -ForegroundColor Green
        } else {
            $script:stFailed++
            Write-Host "  FAIL  $Name $Detail" -ForegroundColor Red
        }
    }
    $script:stFailed = 0

    # 1. PowerShell AST syntax parse
    $tokens = $null; $errors = $null
    $ast = [Management.Automation.Language.Parser]::ParseFile($PSCommandPath, [ref]$tokens, [ref]$errors)
    Assert-ST 'ast-parse-clean' ($errors.Count -eq 0) ($errors -join '; ')

    # 2. Version helpers
    $pair = Get-DefaultStampPair -Now ([datetime]'2026-12-27T19:00:00')
    $pv1 = ConvertTo-MsiProductVersion $pair.V1
    $pv2 = ConvertTo-MsiProductVersion $pair.V2
    Assert-ST 'stamp-pair-ordered' (Test-VersionOrder $pv1 $pv2) "$pv1 < $pv2"
    Assert-ST 'same-version-not-ordered' (-not (Test-VersionOrder '26.12.38580' '26.12.38580.0')) 'equal versions'
    $badRejected = $false
    try { [void](ConvertTo-MsiProductVersion '2613999999') } catch { $badRejected = $true }
    Assert-ST 'invalid-stamp-rejected' $badRejected ''

    # 3. Status snapshot assertions
    $stOff = '{"volumes":[],"memoryBytes":1,"history":{"enabled":false},"adminQueries":false}' | ConvertFrom-Json
    $stOn = '{"volumes":[],"memoryBytes":1,"history":{"enabled":true},"adminQueries":true}' | ConvertFrom-Json
    $stAsym = '{"volumes":[],"memoryBytes":1,"history":{"enabled":true},"adminQueries":false}' | ConvertFrom-Json
    Assert-ST 'status-defaults-off-pass' (Test-StatusSnapshot $stOff $false $false).Ok ''
    Assert-ST 'status-defaults-off-catches-history-on' (-not (Test-StatusSnapshot $stOn $false $false).Ok) ''
    Assert-ST 'status-asymmetric-pass' (Test-StatusSnapshot $stAsym $true $false).Ok ''
    Assert-ST 'status-missing-field-fails' (-not (Test-StatusSnapshot ('{}' | ConvertFrom-Json) $false $false).Ok) ''

    # 4. Config snapshot assertions (handling omitempty missing booleans)
    $cfgOff = '{"account":"S-1-5-21-1-2-3-1001","noHistory":true,"noAdminQueries":true}' | ConvertFrom-Json
    $cfgOn = '{"account":"S-1-5-21-1-2-3-1001"}' | ConvertFrom-Json
    $cfgAsym = '{"account":"S-1-5-21-1-2-3-1001","noAdminQueries":true}' | ConvertFrom-Json
    Assert-ST 'config-off-pass' (Test-ConfigMatches $cfgOff 'S-1-5-21-1-2-3-1001' $true $true).Ok ''
    Assert-ST 'config-on-omitempty-pass' (Test-ConfigMatches $cfgOn 'S-1-5-21-1-2-3-1001' $false $false).Ok ''
    Assert-ST 'config-asymmetric-pass' (Test-ConfigMatches $cfgAsym 'S-1-5-21-1-2-3-1001' $false $true).Ok ''
    Assert-ST 'config-wrong-sid-fails' (-not (Test-ConfigMatches $cfgOff 'S-1-5-21-9-9-9-1002' $true $true).Ok) ''

    # 5. Clean-state and verdict assertions
    Assert-ST 'clean-state-pass' (Test-CleanState $false $false $false 0).Ok ''
    Assert-ST 'clean-state-catches-data-dir' (-not (Test-CleanState $false $false $true 0).Ok) ''
    Assert-ST 'clean-state-catches-program-dir' (-not (Test-CleanState $false $true $false 0).Ok) ''
    Assert-ST 'clean-state-catches-service' (-not (Test-CleanState $true $false $false 0).Ok) ''
    Assert-ST 'verdict-pass' ((Format-ProofVerdict 4 0 '').Code -eq 0) ''
    Assert-ST 'verdict-fail-outranks-stop' ((Format-ProofVerdict 2 1 'boom').Code -eq 1) ''
    Assert-ST 'verdict-stopped-is-2' ((Format-ProofVerdict 2 0 'boom').Code -eq 2) ''
    Assert-ST 'verdict-zero-is-2' ((Format-ProofVerdict 0 0 '').Code -eq 2) ''

    # 6. Script shape checks
    $raw = Get-Content -LiteralPath $PSCommandPath -Raw -Encoding UTF8
    Assert-ST 'default-stage-is-staging' ($raw -match "\[string\]\`$Stage = 'STAGING'") ''
    Assert-ST 'covers-all-four-cases' (
        $raw.Contains('fresh-install') -and
        $raw.Contains('upgrade-v1-to-v2') -and
        $raw.Contains('clean-uninstall') -and
        $raw.Contains('plain-exe-takeover')) ''
    Assert-ST 'checks-both-fixed-folders' (
        $raw.Contains('$env:ProgramFiles') -and
        $raw.Contains('$env:ProgramData') -and
        $raw.Contains("'FileDO Service'")) ''

    # 7. Stubbed windows-stage.ps1 proves release runs on BOTH success and failure paths
    $scratch = Join-Path ([IO.Path]::GetTempPath()) ('filedoserv-proof-st-' + [guid]::NewGuid().ToString('N'))
    try {
        New-Item -ItemType Directory -Force -Path $scratch | Out-Null
        $fakeMsi1 = Join-Path $scratch 'FileDOServ-2612271900-x64.msi'
        $fakeMsi2 = Join-Path $scratch 'FileDOServ-2612271901-x64.msi'
        $fakeExe = Join-Path $scratch 'filedoserv.exe'
        [IO.File]::WriteAllText($fakeMsi1, 'v1')
        [IO.File]::WriteAllText($fakeMsi2, 'v2')
        [IO.File]::WriteAllText($fakeExe, 'exe')
        $stubLog = Join-Path $scratch 'calls.log'
        $stubScript = Join-Path $scratch 'stub-stage.ps1'
        @'
param(
    [Parameter(Position = 0)][string]$Verb,
    [string]$Stage,
    [string]$Base,
    [string]$Push,
    [switch]$Elevated,
    [string]$Work,
    [switch]$Hold,
    [int]$TimeoutSeconds,
    [string]$Reason,
    [string]$Command,
    [string]$Pull,
    [string]$Out
)
Add-Content -LiteralPath $env:STUB_STAGE_LOG -Value "$Verb|$Stage|$Elevated|$Hold"
Write-Output "stub noisy stdout line for $Verb"
if ($Verb -eq 'run') {
    $resDir = Join-Path $Out 'out'
    New-Item -ItemType Directory -Force -Path $resDir | Out-Null
    $ec = [int]$env:STUB_RUN_EXIT
    if ($ec -in 0, 1) {
        @{ verdict = "stub: $ec"; exitCode = $ec } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $resDir 'results.json') -Encoding UTF8
    }
    exit $ec
}
exit 0
'@ | Set-Content -LiteralPath $stubScript -Encoding UTF8

        $savedLog = $env:STUB_STAGE_LOG; $savedExit = $env:STUB_RUN_EXIT
        try {
            $env:STUB_STAGE_LOG = $stubLog
            $env:STUB_RUN_EXIT = '0'
            $null = & pwsh -NoProfile -File $PSCommandPath -Stage STAGING -MsiV1 $fakeMsi1 -MsiV2 $fakeMsi2 -ServiceExe $fakeExe -StageScript $stubScript -OutDir (Join-Path $scratch 'out-ok')
            $okCode = $LASTEXITCODE
            $okCalls = @(Get-Content -LiteralPath $stubLog)
            Assert-ST 'orchestrator-releases-on-success' ($okCode -eq 0 -and ($okCalls -contains 'run|STAGING|True|True') -and ($okCalls -contains 'release|STAGING|False|False')) "exit=$okCode calls=$($okCalls -join ',')"

            '' | Set-Content -LiteralPath $stubLog
            $env:STUB_RUN_EXIT = '1'
            $null = & pwsh -NoProfile -File $PSCommandPath -Stage STAGING -MsiV1 $fakeMsi1 -MsiV2 $fakeMsi2 -ServiceExe $fakeExe -StageScript $stubScript -OutDir (Join-Path $scratch 'out-fail')
            $failCode = $LASTEXITCODE
            $failCalls = @(Get-Content -LiteralPath $stubLog)
            Assert-ST 'orchestrator-releases-on-failure' ($failCode -eq 1 -and ($failCalls -contains 'release|STAGING|False|False')) "exit=$failCode calls=$($failCalls -join ',')"

            '' | Set-Content -LiteralPath $stubLog
            $env:STUB_RUN_EXIT = '3'
            $null = & pwsh -NoProfile -File $PSCommandPath -Stage STAGING -MsiV1 $fakeMsi1 -MsiV2 $fakeMsi2 -ServiceExe $fakeExe -StageScript $stubScript -OutDir (Join-Path $scratch 'out-busy')
            $busyCode = $LASTEXITCODE
            $busyCalls = @(Get-Content -LiteralPath $stubLog)
            Assert-ST 'orchestrator-skips-release-when-busy' ($busyCode -eq 2 -and -not ($busyCalls | Where-Object { $_ -like 'release|*' })) "exit=$busyCode calls=$($busyCalls -join ',')"
        } finally {
            $env:STUB_STAGE_LOG = $savedLog
            $env:STUB_RUN_EXIT = $savedExit
        }
    } finally {
        if (Test-Path -LiteralPath $scratch) { Remove-Item -LiteralPath $scratch -Recurse -Force -ErrorAction SilentlyContinue }
    }

    if ($script:stFailed -gt 0) {
        Write-Host "prove-filedoserv-installer: SELFTEST FAIL ($($script:stFailed) failure(s))" -ForegroundColor Red
        return 1
    }
    Write-Host 'prove-filedoserv-installer: SELFTEST PASS' -ForegroundColor Green
    return 0
}

if ($SelfTest) { exit (Invoke-SelfTest) }
if ($GuestMode) { exit (Invoke-GuestLifecycle) }
exit (Invoke-HostOrchestrator)
