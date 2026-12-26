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

# filedo_win is the window app: its shim must not hold a console open.
Get-ChildItem -Path $toolsDir -Recurse -Filter 'filedo_win.exe' | ForEach-Object {
  New-Item -ItemType File -Path "$($_.FullName).gui" -Force | Out-Null
}
