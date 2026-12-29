#Requires -Version 7.0
<#
.SYNOPSIS
    Runs the activity log model rows (filedo_commander/SelfTestActivityLog.vb) in seconds, without a build.

.DESCRIPTION
    Compiles the model and the rows with the SDK's vbc into temp/check-commander-activity-log and calls the
    rows by reflection (FILEDO-1321). No window opens; only a scratch folder under TEMP is written and removed.

.OUTPUTS
    Exit 0 - every row passed; 1 - a row or the compile failed; 2 - the .NET SDK is missing.
#>
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
$work = Join-Path $root 'temp\check-commander-activity-log'
New-FileDoDirectory -Path $work

$dotnet = (Get-Command dotnet -ErrorAction SilentlyContinue).Source
if (-not $dotnet) { Write-Host 'check-commander-activity-log: the .NET SDK is not installed'; exit 2 }
$home_ = Split-Path $dotnet
$sdkRoot = Join-Path $home_ 'sdk'
$vbc = if (Test-FileDoPath -Path $sdkRoot -PathType Container) {
    Get-FileDoListing -Path $sdkRoot -Type dir |
        ForEach-Object { Join-Path $_ 'Roslyn\bincore\vbc.dll' } |
        Where-Object { Test-FileDoPath -Path $_ -PathType Leaf } |
        Sort-Object | Select-Object -Last 1
}
$refPackRoot = Join-Path $home_ 'packs\Microsoft.NETCore.App.Ref'
$refs = if (Test-FileDoPath -Path $refPackRoot -PathType Container) {
    Get-FileDoListing -Path $refPackRoot -Name '10.*' -Type dir |
        ForEach-Object { Join-Path $_ 'ref\net10.0' } |
        Where-Object { Test-FileDoPath -Path $_ -PathType Container } |
        Sort-Object | Select-Object -Last 1
}
if (-not $vbc -or -not $refs) { Write-Host 'check-commander-activity-log: vbc or the .NET 10 reference pack is missing'; exit 2 }

# The rows report through SelfTest.Check; this stands in for the program's one.
Set-Content -LiteralPath "$work\Stub.vb" -Encoding utf8 -Value @'
Public Module SelfTest
    Public Failed As Integer
    Public Passed As Integer
    Public Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        If ok Then
            Passed += 1
        Else
            Failed += 1
            System.Console.WriteLine("FAIL " & name & " " & detail)
        End If
    End Sub
    Public Sub RunRows()
        SelfTestActivityLog.Run()
    End Sub
End Module
'@

$atomicPkg = Join-Path $root 'filedo_wpf\packages\atomicfile\Sza.AtomicFile.26.1227.1405.nupkg'
if (-not (Test-FileDoPath -Path $atomicPkg -PathType Leaf)) { Write-Host "check-commander-activity-log: FAIL (missing $atomicPkg)"; exit 1 }
$atomicDll = Join-Path $work 'Sza.AtomicFile.dll'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [IO.Compression.ZipFile]::OpenRead($atomicPkg)
try {
    $entry = $zip.GetEntry('lib/net10.0/Sza.AtomicFile.dll')
    if (-not $entry) { Write-Host 'check-commander-activity-log: FAIL (lib/net10.0/Sza.AtomicFile.dll missing in nupkg)'; exit 1 }
    [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $atomicDll, $true)
} finally {
    $zip.Dispose()
}

$out = "$work\rows-$PID.dll"
$lines = @('/nologo', '/target:library', '/nostdlib', '/vbruntime*', '/optionstrict+', '/optioninfer+',
    '/imports:Microsoft.VisualBasic,System,System.Collections.Generic,System.Linq,System.Threading.Tasks', "/out:`"$out`"")
$lines += Get-FileDoListing -Path $refs -Name '*.dll' | Where-Object { [IO.Path]::GetFileName($_) -ne 'WindowsBase.dll' } | ForEach-Object { "/r:`"$_`"" }
$lines += "/r:`"$atomicDll`""
# The password rule is the program's own, cut out of a file that needs the rest of Commander.
$secrets = [regex]::Match((Get-Content -Raw "$root\filedo_commander\BarModel.vb"), '(?ms)^Public Module BarSecrets.*?^End Module').Value
if (-not $secrets) { Write-Host 'check-commander-activity-log: FAIL (BarSecrets not found)'; exit 1 }
Set-Content -LiteralPath "$work\Secrets.vb" -Value $secrets -Encoding utf8
$lines += "`"$work\Secrets.vb`""
$lines += 'CommanderAppData.vb', 'UsageStatistics.vb', 'ActivityLog.vb', 'LogView.vb', 'StatisticsTexts.vb', 'SelfTestActivityLog.vb' | ForEach-Object { "`"$root\filedo_commander\$_`"" }
$lines += "`"$work\Stub.vb`""
Set-Content -LiteralPath "$work\rows.rsp" -Value $lines -Encoding utf8

& $dotnet $vbc "@$work\rows.rsp"
if ($LASTEXITCODE -ne 0) { Write-Host 'check-commander-activity-log: FAIL (does not compile)'; exit 1 }

[Reflection.Assembly]::LoadFrom($atomicDll) | Out-Null
$module = [Reflection.Assembly]::LoadFile($out).GetType('SelfTest')
$module.GetMethod('RunRows').Invoke($null, $null)
$failed = $module.GetField('Failed').GetValue($null)
$passed = $module.GetField('Passed').GetValue($null)
Write-Host "check-commander-activity-log: $(if ($failed -or -not $passed) { 'FAIL' } else { 'PASS' }) ($passed passed, $failed failed)"
exit [int]($failed -gt 0 -or -not $passed)
