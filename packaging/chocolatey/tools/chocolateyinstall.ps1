$ErrorActionPreference = 'Stop'
# Chocolatey owns the package directory and its shims, including cleanup on uninstall.
# Values are written by packaging/update-chocolatey-package.ps1 (FILEDO-0380).
$toolsDir = Split-Path -Parent $MyInvocation.MyCommand.Definition

$packageArgs = @{
  packageName    = $env:ChocolateyPackageName
  unzipLocation  = $toolsDir
  url64bit       = '__URL64__'
  checksum64     = '__SHA256__'
  checksumType64 = 'sha256'
}
Install-ChocolateyZipPackage @packageArgs

# The window apps: their shims must not hold a console open. A helper the programs start themselves gets no shim.
$commands = 'filedo.exe', 'filedo_check.exe', 'filedo_fill.exe', 'filedo_test.exe'
$windows = 'filedo_win.exe', 'filedo_commander.exe'
Get-ChildItem -Path $toolsDir -Recurse -Filter '*.exe' | ForEach-Object {
  if ($windows -contains $_.Name) { New-Item -ItemType File -Path "$($_.FullName).gui" -Force | Out-Null }
  elseif ($commands -notcontains $_.Name) { New-Item -ItemType File -Path "$($_.FullName).ignore" -Force | Out-Null }
}
