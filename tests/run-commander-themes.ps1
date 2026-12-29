#Requires -Version 7.0
<#
.SYNOPSIS
  Runs tests/prove-commander-themes.ps1 on a stage machine and pulls its pictures into
  temp\evidence\commander-themes-<version>\.

.DESCRIPTION
  -TcIni names this PC's Total Commander settings file. Only the colour, font and layout-visibility keys (with the
  saved searches the colour rules name) are copied into the run folder, redirections followed; paths, history,
  hotlist, FTP and password data never leave the PC. The source is only read. Without -TcIni the take-over part is
  skipped.

  Exit codes: 0 every case pictured, 1 some case was not, 2 COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    [string]$BinDir = 'dist\bin',
    [string]$TcIni = '',
    [string]$Version = (Get-Date -Format 'yyMMddHHmm'),
    [string]$Stage = '',
    [string[]]$Only = @(),
    [switch]$SkipLab,
    [string]$Work = 'fdcthemes'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
Set-Location -LiteralPath $repo
. (Join-Path $repo 'scripts\filedo-cli.ps1')

$cache = Join-Path $env:USERPROFILE '.claude\plugins\cache\sza-unified-rules\sza'
$versions = @(if (Test-FileDoPath -Path $cache) { Get-FileDoListing -Path $cache -Type dir | ForEach-Object { [IO.DirectoryInfo]$_ } })
$newest = $versions | Where-Object { $_.Name -match '^\d+(\.\d+)+$' } | Sort-Object { [version]$_.Name } | Select-Object -Last 1
$stageScript = @($(if ($newest) { Join-Path $newest.FullName 'tools\harness\devices\windows-stage.ps1' }), 'P:\WEB\sza-unified-rules\tools\harness\devices\windows-stage.ps1') |
    Where-Object { $_ -and (Test-FileDoPath -Path $_) } | Select-Object -First 1
if (-not $stageScript) { Write-Host 'run-commander-themes: COULD NOT VERIFY (windows-stage.ps1 not found)'; exit 2 }
if (-not (Test-FileDoPath -Path (Join-Path $BinDir 'filedo_commander.exe'))) { Write-Host "run-commander-themes: COULD NOT VERIFY (no filedo_commander.exe in $BinDir)"; exit 2 }

$evidence = Join-Path $repo "temp\evidence\commander-themes-$Version"
$push = Join-Path $evidence 'push'
$pushBin = Join-Path $push 'bin'
$pushTc = Join-Path $push 'tc'
New-FileDoDirectory -Path $pushBin
New-FileDoDirectory -Path $pushTc
Copy-FileDoItem -Source (Join-Path $BinDir 'filedo_commander.exe') -Destination $pushBin -Replace -Permanent
if (Test-FileDoPath -Path (Join-Path $BinDir 'filedo.exe')) { Copy-FileDoItem -Source (Join-Path $BinDir 'filedo.exe') -Destination $pushBin -Replace -Permanent }
Copy-FileDoItem -Source (Join-Path $BinDir 'schemes') -Destination (Join-Path $pushBin 'schemes') -Replace -Permanent
New-FileDoDirectory -Path (Join-Path $push 'tests')
foreach ($script in 'tests\prove-commander-themes.ps1', 'tests\commander-stage-lib.ps1') { Copy-FileDoItem -Source $script -Destination (Join-Path $push 'tests') -Replace -Permanent }

# ---- the cut-down Total Commander settings ----------------------------------------------------------

# Decoded as the product decodes it (a byte-order mark, else strict UTF-8, else Latin-1) and written back as
# UTF-16, which the product reads by its mark: no letter changes on the way.
function Get-IniText([string]$Path) {
    $bytes = [IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE) { return [Text.Encoding]::Unicode.GetString($bytes, 2, $bytes.Length - 2) }
    if ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFE -and $bytes[1] -eq 0xFF) { return [Text.Encoding]::BigEndianUnicode.GetString($bytes, 2, $bytes.Length - 2) }
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) { return [Text.Encoding]::UTF8.GetString($bytes, 3, $bytes.Length - 3) }
    try { return [Text.UTF8Encoding]::new($false, $true).GetString($bytes) } catch { return [Text.Encoding]::Latin1.GetString($bytes) }
}
function Read-Ini([string]$Path) {
    $sections = [ordered]@{}
    $name = ''
    foreach ($line in ((Get-IniText $Path) -split "`r?`n")) {
        if ($line -match '^\s*\[(.+?)\]') { $name = $Matches[1].ToLowerInvariant(); if (-not $sections.Contains($name)) { $sections[$name] = [System.Collections.Generic.List[string]]::new() }; continue }
        if ($name -and $line -match '=') { $sections[$name].Add($line.Trim()) }
    }
    return $sections
}
# A section's lines, following its RedirectSection to another file (same section name there).
function Get-Section($Ini, [string]$Name, [string]$Folder) {
    if (-not $Ini.Contains($Name)) { return @() }
    $redirect = @($Ini[$Name] | Where-Object { $_ -match '^RedirectSection\s*=' } | Select-Object -Last 1)
    if (-not $redirect.Count) { return @($Ini[$Name]) }
    $target = ($redirect[0] -split '=', 2)[1].Trim() -ireplace '%COMMANDER_PATH%', $Folder.Replace('$', '$$')
    $target = [Environment]::ExpandEnvironmentVariables($target)
    if (-not [IO.Path]::IsPathRooted($target)) { $target = Join-Path $Folder $target }
    if (-not (Test-FileDoPath -Path $target)) { return @() }
    $other = Read-Ini $target
    return @(if ($other.Contains($Name)) { $other[$Name] })
}

if ($TcIni) {
    if (-not (Test-FileDoPath -Path $TcIni -PathType Leaf)) { Write-Host "run-commander-themes: COULD NOT VERIFY (no file $TcIni)"; exit 2 }
    $folder = Split-Path (Resolve-FileDoPath -Path $TcIni)
    $ini = Read-Ini $TcIni
    $colourKey = '^(BackColor2?|ForeColor|CursorColor|CursorText|MarkColor|ColorFilter\d+(Color)?)\s*='
    $fontKey = '^(FontName|FontSize|FontWeight)\s*='
    $main = [System.Collections.Generic.List[string]]::new()
    $main.Add('[Configuration]')
    foreach ($l in (Get-Section $ini 'configuration' $folder)) { if ($l -match '^(DarkMode)\s*=') { $main.Add($l) } }
    $main.Add('[Layout]')
    foreach ($l in (Get-Section $ini 'layout' $folder)) { if ($l -match '^(CmdLine|StatusBar|KeyButtons|DirectoryTabs|TabHeader|CurDir)\s*=') { $main.Add($l) } }
    $main.Add('[AllResolutions]')
    foreach ($l in (Get-Section $ini 'allresolutions' $folder)) { if ($l -match $fontKey) { $main.Add($l) } }
    $used = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($pair in @(@('colors', 'Colors'), @('colorsdark', 'ColorsDark'))) {
        $lines = @(Get-Section $ini $pair[0] $folder | Where-Object { $_ -match $colourKey })
        $main.Add("[$($pair[1])]")
        foreach ($l in $lines) {
            $main.Add($l)
            if ($l -match '^ColorFilter\d+\s*=\s*>(.*)$') { [void]$used.Add($Matches[1].Trim()) }
        }
    }
    $main.Add('[searches]')
    foreach ($l in (Get-Section $ini 'searches' $folder)) {
        if ($l -match '^(.*)_(SearchFor|SearchFlags|SearchText|plugin)=' -and $used.Contains($Matches[1])) { $main.Add($l) }
    }
    [IO.File]::WriteAllLines((Join-Path $pushTc 'wincmd.ini'), $main, [Text.Encoding]::Unicode)
    Write-Host "run-commander-themes: Total Commander settings cut to $($main.Count) lines ($($used.Count) saved searches)"
}

# ---- run on the stage -------------------------------------------------------------------------------

$Only = @($Only | ForEach-Object { $_ -split '[,;\s]+' } | Where-Object { $_ })   # pwsh -File hands "a,b" as one word
$onlyArg = if ($Only.Count) { ' -Only ' + (($Only | ForEach-Object { "'$_'" }) -join ',') } else { '' }
$labArg = if ($SkipLab) { ' -SkipLab' } else { '' }
$cmd = "& .\tests\prove-commander-themes.ps1 -BinDir .\bin -TcDir .\tc -OutDir out$onlyArg$labArg"
$a = @('-NoProfile', '-File', $stageScript, 'run', '-Base', $push, '-Work', $Work, '-Command', $cmd, '-Push', 'bin,tc,tests',
    '-Pull', 'out', '-Out', $evidence, '-TimeoutSeconds', 3600, '-Reason', 'commander-themes')
if ($Stage) { $a += @('-Stage', $Stage) }
$code = Invoke-FileDoRun -Program 'pwsh' -Arguments $a -LogPath (Join-Path $evidence 'run.log') -Step 'commander-themes'
if (-not (Test-FileDoPath -Path (Join-Path $evidence 'out\cases.json'))) {
    Write-Host "run-commander-themes: COULD NOT VERIFY (no result came back, stage exit $code; $evidence)"
    exit 2
}
Write-Host "run-commander-themes: stage exit $code - $evidence\out"
exit $(if ($code -in 0, 1) { $code } else { 2 })
