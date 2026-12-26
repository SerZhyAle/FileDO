#Requires -Version 7.0
<#
.SYNOPSIS
  Pack and verify the unsigned desktop sparse MSIX (FileDOShellSparse.msix).

.DESCRIPTION
  Stamps packaging\wix\FileDOSparseManifest.xml mechanically from ProductVersion
  (a.b.c -> a.b.c.0, matching Windows Installer's 3-field version), stages the
  three referenced logo PNGs from assets\identity\renditions\msix\, packs
  FileDOShellSparse.msix via `makeappx pack /o /nv`, and reads the packed
  archive back to verify identity, unsigned publisher OID, AllowExternalContent,
  namespaces, capabilities, 3 COM classes, and all 5 Explorer verbs.

  Called by build.ps1 (Build-FileDOInstaller) and .github/workflows/release.yml
  (Build MSI) so the MSI can register the Windows 11 top-level Explorer menu
  alongside FileDOShell.dll (FILEDO-0871 / FILEDO-0880).

.PARAMETER ProductVersion
  Installer version (yy.M.<minute-of-month>, or 4-part ending in .0).

.PARAMETER OutPath
  Destination .msix path. Default: dist\bin\FileDOShellSparse.msix.

.PARAMETER TemplatePath
  Sparse manifest template. Default: packaging\wix\FileDOSparseManifest.xml.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ProductVersion,
    [string]$OutPath,
    [string]$TemplatePath
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$wixDir = $PSScriptRoot
$root = Split-Path (Split-Path $wixDir -Parent) -Parent
if (-not $TemplatePath) { $TemplatePath = Join-Path $wixDir 'FileDOSparseManifest.xml' }
if (-not $OutPath) { $OutPath = Join-Path $root 'dist\bin\FileDOShellSparse.msix' }
$OutPath = [System.IO.Path]::GetFullPath($OutPath)

function Fail([string]$Message) { throw "build-sparse-msix: $Message" }

# File steps go through the installed FileDO; the helper falls back to PowerShell on CI and without it.
. (Join-Path $root 'scripts\filedo-cli.ps1')

# --- version conversion (a.b.c or a.b.c.0 -> a.b.c.0) ------------------------
if ($ProductVersion -cnotmatch '^(\d{1,5})\.(\d{1,5})\.(\d{1,5})(?:\.(\d{1,5}))?$') {
    Fail "ProductVersion '$ProductVersion' must be a 3-part version (a.b.c) or 4-part version ending in .0."
}
$vParts = @($Matches[1], $Matches[2], $Matches[3])
if ($Matches[4]) {
    if ($Matches[4] -cne '0') { Fail "ProductVersion '$ProductVersion' has non-zero revision '$($Matches[4])'; sparse MSIX requires revision 0." }
}
foreach ($part in $vParts) {
    if ($part.Length -gt 1 -and $part.StartsWith('0')) { Fail "ProductVersion '$ProductVersion' has a leading zero in '$part'." }
    if ([int]$part -gt 65535) { Fail "ProductVersion '$ProductVersion' part '$part' exceeds 65535." }
}
$msixVersion = "$($vParts[0]).$($vParts[1]).$($vParts[2]).0"

# --- prerequisites -----------------------------------------------------------
function Find-MakeAppx {
    $kit = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits\10\bin'
    if (-not (Test-FileDoPath -Path $kit -PathType Container)) {
        Fail "Windows SDK not found under $kit. Install: winget install Microsoft.WindowsSDK.10.0.26100"
    }
    $dirs = @(Get-FileDoListing -Path $kit -Type dir |
        Where-Object { (Split-Path $_ -Leaf) -match '^10\.\d+\.\d+\.\d+$' } |
        Sort-Object { [version](Split-Path $_ -Leaf) } -Descending)
    foreach ($d in $dirs) {
        $cand = Join-Path $d 'x64\makeappx.exe'
        if (Test-FileDoPath -Path $cand -PathType Leaf) { return $cand }
    }
    Fail "makeappx.exe not found under $kit\10.*\x64."
}

$makeappx = Find-MakeAppx
if (-not (Test-FileDoPath -Path $TemplatePath -PathType Leaf)) {
    Fail "template manifest not found: $TemplatePath"
}

. (Join-Path $root 'msix\msix-manifest.ps1')
$shellCpp = Join-Path $root 'shellext\FileDOShell.cpp'
$srcFileClsid = Get-FileDOShellClsid $shellCpp
$srcFolderClsid = Get-FileDOShellFolderClsid $shellCpp
$srcCommanderClsid = Get-FileDOShellCommanderClsid $shellCpp
if (-not $srcFileClsid -or -not $srcFolderClsid -or -not $srcCommanderClsid) {
    Fail "could not read all three CLSID constants from $shellCpp"
}

$expectedName = 'SZA.FileDO.DesktopShell'
$expectedOid = 'OID.2.25.311729368913984317654407730594956997722=1'
$expectedPublisher = "CN=Serhii Zhyhunenko, $expectedOid"
$expectedLanguages = @('en-us', 'ru', 'uk', 'de', 'fr')
$logoLeaves = @('StoreLogo.png', 'Square150x150Logo.png', 'Square44x44Logo.png')
$logoSrcDir = Join-Path $root 'assets\identity\renditions\msix'
$missingLogos = @(Get-FileDoMissingPath -Path @($logoLeaves | ForEach-Object { Join-Path $logoSrcDir $_ }))
foreach ($leaf in $logoLeaves) {
    $src = Join-Path $logoSrcDir $leaf
    if ($src -in $missingLogos) {
        Fail "missing logo $src - run assets\make-product-icons.ps1"
    }
}

$storeIdentityPath = Join-Path $root 'msix\identity.json'
$storeIdentityName = 'SZA.FileDO'
if (Test-FileDoPath -Path $storeIdentityPath -PathType Leaf) {
    $storeIdentity = Get-Content -LiteralPath $storeIdentityPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($storeIdentity.IdentityName) { $storeIdentityName = [string]$storeIdentity.IdentityName }
}

# --- stage and pack ----------------------------------------------------------
$stageDir = Join-Path $env:TEMP ('filedo_sparse_msix_' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$assetsOut = Join-Path $stageDir 'Assets'
try {
    New-FileDoDirectory -Path $assetsOut

    $manifestText = Get-Content -LiteralPath $TemplatePath -Raw -Encoding UTF8
    $manifestText = $manifestText.Replace('{{VERSION}}', $msixVersion)
    if ($manifestText -match '\{\{[A-Z_]+\}\}') {
        Fail "unfilled placeholder left in $TemplatePath`: $($Matches[0])"
    }
    $xml = New-Object System.Xml.XmlDocument
    $xml.PreserveWhitespace = $true
    $xml.LoadXml($manifestText)
    [System.IO.File]::WriteAllText((Join-Path $stageDir 'AppxManifest.xml'), $xml.OuterXml, (New-Object System.Text.UTF8Encoding($false)))

    foreach ($leaf in $logoLeaves) {
        Copy-FileDoItem -Source (Join-Path $logoSrcDir $leaf) -Destination (Join-Path $assetsOut $leaf) -Replace -Permanent
    }

    $outParent = Split-Path $OutPath -Parent
    if (-not (Test-FileDoPath -Path $outParent -PathType Container)) {
        New-FileDoDirectory -Path $outParent
    }
    if (Test-FileDoPath -Path $OutPath -PathType Leaf) {
        Remove-FileDoItem -Path $OutPath -Permanent
    }

    # /nv skips package-local file existence checks because Executable and FileDOShell.dll
    # reside in the external install directory (ExternalLocation, verified in FILEDO-0874).
    $packOut = & $makeappx pack /o /nv /d $stageDir /p $OutPath 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        Fail "makeappx pack failed (exit $LASTEXITCODE):`n$packOut"
    }
    if (-not (Test-FileDoPath -Path $OutPath -PathType Leaf) -or (Get-Item -LiteralPath $OutPath).Length -eq 0) {
        Fail "makeappx did not create a non-empty file at $OutPath"
    }
} finally {
    Remove-FileDoItem -Path $stageDir -Permanent -IgnoreErrors
}

# --- read back and verify packed manifest ------------------------------------
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [System.IO.Compression.ZipFile]::OpenRead($OutPath)
try {
    $entries = @($zip.Entries | ForEach-Object { [uri]::UnescapeDataString($_.FullName).Replace('/', '\') })
    $manifestEntry = $zip.GetEntry('AppxManifest.xml')
    if (-not $manifestEntry) { Fail 'packed sparse MSIX has no AppxManifest.xml' }
    $reader = New-Object System.IO.StreamReader($manifestEntry.Open())
    try { $packed = [xml]$reader.ReadToEnd() } finally { $reader.Dispose() }
} finally {
    $zip.Dispose()
}

$problems = [System.Collections.Generic.List[string]]::new()
if ($entries | Where-Object { $_ -ieq 'AppxSignature.p7x' }) {
    $problems.Add('sparse MSIX carries AppxSignature.p7x; expected an unsigned package')
}
foreach ($leaf in $logoLeaves) {
    $assetEntry = "Assets\$leaf"
    if ($entries -notcontains $assetEntry) { $problems.Add("missing packed logo $assetEntry") }
}

$ns = New-Object System.Xml.XmlNamespaceManager($packed.NameTable)
$ns.AddNamespace('m', 'http://schemas.microsoft.com/appx/manifest/foundation/windows10')
$ns.AddNamespace('uap', 'http://schemas.microsoft.com/appx/manifest/uap/windows10')
$ns.AddNamespace('uap10', 'http://schemas.microsoft.com/appx/manifest/uap/windows10/10')
$ns.AddNamespace('desktop4', 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/4')
$ns.AddNamespace('desktop5', 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/5')
$ns.AddNamespace('desktop10', 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/10')
$ns.AddNamespace('com', 'http://schemas.microsoft.com/appx/manifest/com/windows10')
$ns.AddNamespace('rescap', 'http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities')

$id = $packed.SelectSingleNode('/m:Package/m:Identity', $ns)
if (-not $id) {
    $problems.Add('missing Identity element')
} else {
    $gotName = $id.GetAttribute('Name')
    $gotPub = $id.GetAttribute('Publisher')
    $gotVer = $id.GetAttribute('Version')
    $gotArch = $id.GetAttribute('ProcessorArchitecture')
    if ($gotName -cne $expectedName) { $problems.Add("Identity Name is '$gotName', want '$expectedName'") }
    if ($gotName -ieq $storeIdentityName) { $problems.Add("Identity Name '$gotName' collides with Store identity '$storeIdentityName'") }
    if ($gotName -match 'LocalTest') { $problems.Add("Identity Name '$gotName' carries LocalTest marker") }
    if ($gotPub -cne $expectedPublisher) { $problems.Add("Identity Publisher is '$gotPub', want '$expectedPublisher'") }
    if (-not $gotPub.Contains($expectedOid)) { $problems.Add("Identity Publisher is missing unsigned sparse OID $expectedOid") }
    if ($gotVer -cne $msixVersion) { $problems.Add("Identity Version is '$gotVer', want '$msixVersion'") }
    if ($gotArch -cne 'x64') { $problems.Add("ProcessorArchitecture is '$gotArch', want 'x64'") }
}

$allowExt = $packed.SelectSingleNode('/m:Package/m:Properties/uap10:AllowExternalContent', $ns)
if (-not $allowExt -or $allowExt.InnerText -cne 'true') {
    $problems.Add('Properties/uap10:AllowExternalContent must be true')
}

$ignorable = @($packed.DocumentElement.GetAttribute('IgnorableNamespaces') -split '\s+' | Where-Object { $_ })
foreach ($reqNs in 'uap10', 'desktop10') {
    if ($ignorable -notcontains $reqNs) { $problems.Add("IgnorableNamespaces is missing '$reqNs'") }
}

$tdf = $packed.SelectSingleNode('/m:Package/m:Dependencies/m:TargetDeviceFamily', $ns)
if (-not $tdf -or $tdf.GetAttribute('Name') -cne 'Windows.Desktop' -or $tdf.GetAttribute('MinVersion') -cne '10.0.19041.0') {
    $problems.Add('TargetDeviceFamily must be Windows.Desktop with MinVersion="10.0.19041.0"')
}

$langs = @($packed.SelectNodes('/m:Package/m:Resources/m:Resource', $ns) | ForEach-Object { $_.GetAttribute('Language') })
if (($langs -join ',') -cne ($expectedLanguages -join ',')) {
    $problems.Add("Resource languages are '$($langs -join ',')', want '$($expectedLanguages -join ',')'")
}

$caps = @($packed.SelectNodes('/m:Package/m:Capabilities/*', $ns) | ForEach-Object { $_.GetAttribute('Name') })
if (($caps -join ',') -cne 'runFullTrust') {
    $problems.Add("Capabilities are '$($caps -join ',')', want exactly 'runFullTrust'")
}

$apps = @($packed.SelectNodes('/m:Package/m:Applications/m:Application', $ns))
if ($apps.Count -ne 1) {
    $problems.Add("found $($apps.Count) Application elements, want 1")
} else {
    $app = $apps[0]
    if ($app.GetAttribute('Executable') -cne 'filedo.exe') {
        $problems.Add("Application Executable is '$($app.GetAttribute('Executable'))', want 'filedo.exe'")
    }
    if ($app.GetAttribute('EntryPoint') -cne 'Windows.FullTrustApplication') {
        $problems.Add("Application EntryPoint is '$($app.GetAttribute('EntryPoint'))', want 'Windows.FullTrustApplication'")
    }
    $ve = $app.SelectSingleNode('uap:VisualElements', $ns)
    if (-not $ve -or $ve.GetAttribute('AppListEntry') -cne 'none') {
        $problems.Add('VisualElements must set AppListEntry="none"')
    }
}

$extRoot = '/m:Package/m:Applications/m:Application/m:Extensions'
$menusRoot = "$extRoot/desktop4:Extension[@Category='windows.fileExplorerContextMenus']/desktop4:FileExplorerContextMenus"
$classes = @($packed.SelectNodes("$extRoot/com:Extension[@Category='windows.comServer']/com:ComServer/com:SurrogateServer/com:Class", $ns))
if ($classes.Count -ne 3) {
    $problems.Add("found $($classes.Count) surrogate COM classes, want 3")
}
$classMap = @{}
foreach ($c in $classes) {
    $cid = $c.GetAttribute('Id').ToUpperInvariant()
    if ($classMap.ContainsKey($cid)) { $problems.Add("duplicate surrogate COM class CLSID $cid") }
    $classMap[$cid] = $c
    if ($c.GetAttribute('Path') -cne 'FileDOShell.dll') { $problems.Add("COM class $cid Path is '$($c.GetAttribute('Path'))', want 'FileDOShell.dll'") }
    if ($c.GetAttribute('ThreadingModel') -cne 'STA') { $problems.Add("COM class $cid ThreadingModel is '$($c.GetAttribute('ThreadingModel'))', want 'STA'") }
}

$allVerbs = @($packed.SelectNodes("$menusRoot//*[local-name()='Verb']", $ns))
if ($allVerbs.Count -ne 5) {
    $problems.Add("found $($allVerbs.Count) Explorer verbs, want 5")
}
$expectedVerbs = @(
    @{ XPath = "$menusRoot/desktop5:ItemType[@Type='*']/desktop5:Verb[@Id='FileDO']"; Label = '* / FileDO'; Clsid = $srcFileClsid },
    @{ XPath = "$menusRoot/desktop5:ItemType[@Type='Directory']/desktop5:Verb[@Id='FileDOFolder']"; Label = 'Directory / FileDOFolder'; Clsid = $srcFolderClsid },
    @{ XPath = "$menusRoot/desktop5:ItemType[@Type='Directory']/desktop5:Verb[@Id='FileDOCommander']"; Label = 'Directory / FileDOCommander'; Clsid = $srcCommanderClsid },
    @{ XPath = "$menusRoot/desktop5:ItemType[@Type='Directory\Background']/desktop5:Verb[@Id='FileDOCommanderBackground']"; Label = 'Directory\Background / FileDOCommanderBackground'; Clsid = $srcCommanderClsid },
    @{ XPath = "$menusRoot/desktop10:ItemType[@Type='Drive']/desktop10:Verb[@Id='FileDOCommanderDrive']"; Label = 'Drive / FileDOCommanderDrive'; Clsid = $srcCommanderClsid }
)
foreach ($ev in $expectedVerbs) {
    $nodes = @($packed.SelectNodes($ev.XPath, $ns))
    if ($nodes.Count -ne 1) {
        $problems.Add("verb $($ev.Label): found $($nodes.Count), want 1")
        continue
    }
    $gotClsid = $nodes[0].GetAttribute('Clsid').ToUpperInvariant()
    $wantClsid = $ev.Clsid.ToUpperInvariant()
    if ($gotClsid -cne $wantClsid) { $problems.Add("verb $($ev.Label) CLSID is $gotClsid, want $wantClsid") }
    if (-not $classMap.ContainsKey($wantClsid)) { $problems.Add("verb $($ev.Label) CLSID $wantClsid has no surrogate COM class") }
}

if ($problems.Count) {
    foreach ($p in $problems) { Write-Host "  FAIL  $p" -ForegroundColor Red }
    Fail "$($problems.Count) problem(s) in packed manifest of $OutPath"
}

$size = (Get-Item -LiteralPath $OutPath).Length
$sha = Get-FileDoSha256 -Path $OutPath -Upper
Write-Host "build-sparse-msix: PASS ($OutPath, version $msixVersion, $size bytes, sha256 $sha, 3 CLSIDs, 5 verbs)"
