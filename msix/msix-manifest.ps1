<#
.SYNOPSIS
  Manifest helpers shared by build-msix.ps1 and test-store-tools.ps1. Dot-source it; it runs nothing.

.DESCRIPTION
  New-FileDOManifest     fills the AppxManifest.xml template and shapes it for one build: the CLI
                         application (-Cli) and the packaged Explorer command (-ExplorerCommand).
  Test-ExplorerCommand   asserts a packed (or generated) manifest and the package's entry list
                         against the Explorer-command choice the build was made with.
  Test-DiskContainerAssociation  asserts the .fdd declaration (SP-0004 T6.27): once, for the GUI
                         app, with no verb - the Store build cannot mount.
  Test-UnsignedStorePackage  asserts a packed archive's entry list has no AppxSignature.p7x
                         (WINDOWS-STORE rule 2, rung 3): the upload is unsigned.

  The packaged Explorer command (SP-0020 / FILEDO-0873: the desktop4:FileExplorerContextMenus verbs,
  the com:SurrogateServer classes, and FileDOShell.dll) is DEFAULT-ON at build time (FILEDO-0875,
  after live Windows 11 verification in FILEDO-0874). The template keeps both extensions so the
  CLSIDs stay in one reviewed place (TestShellExtClsidAgrees reads them); passing
  -ExplorerCommand:$false removes both extensions, and the package check verifies whichever shape
  the build selected.

  Both functions are pure XML work: no SDK, no build, no file written, so test-store-tools.ps1 can
  prove them against the template without packing anything.
#>

$script:FileDOManifestNs = [ordered]@{
    uap5     = 'http://schemas.microsoft.com/appx/manifest/uap/windows10/5'
    m        = 'http://schemas.microsoft.com/appx/manifest/foundation/windows10'
    uap      = 'http://schemas.microsoft.com/appx/manifest/uap/windows10'
    rescap   = 'http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities'
    desktop4  = 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/4'
    desktop5  = 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/5'
    desktop10 = 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/10'
    com       = 'http://schemas.microsoft.com/appx/manifest/com/windows10'
}

# SP-0081: the OS owns this per-user switch; no packaged Run-key writer exists.
function Test-ApplicationStartup {
    param([System.Xml.XmlDocument]$Manifest)
    $ns = New-FileDOManifestNs $Manifest
    $problems = [System.Collections.Generic.List[string]]::new()
    $extensions = @($Manifest.SelectNodes('//*[@Category="windows.startupTask"]'))
    $startup = @($Manifest.SelectNodes('/m:Package/m:Applications/m:Application[@Id="FileDOGui"]/m:Extensions/uap5:Extension[@Category="windows.startupTask"]', $ns))
    if ($startup.Count -ne 1 -or $extensions.Count -ne 1) {
        $problems.Add('FileDOGui must declare exactly one startupTask, with none on the CLI')
    } else {
        $task = $startup[0].SelectSingleNode('uap5:StartupTask', $ns)
        if (-not $task -or $task.GetAttribute('TaskId') -cne 'FileDOShellStartup' -or $task.GetAttribute('Enabled') -cne 'false' -or
            $startup[0].GetAttribute('Executable') -cne 'filedo_win.exe' -or $startup[0].GetAttribute('EntryPoint') -cne 'Windows.FullTrustApplication') {
            $problems.Add('startupTask must start filedo_win.exe, TaskId FileDOShellStartup, initially disabled')
        }
    }
    $gui = $Manifest.SelectSingleNode('/m:Package/m:Applications/m:Application[@Id="FileDOGui"]', $ns)
    if (-not $gui -or $gui.GetAttribute('SupportsMultipleInstances', 'http://schemas.microsoft.com/appx/manifest/desktop/windows10/4') -cne 'false') {
        $problems.Add('FileDOGui must not support multiple startup instances')
    }
    return $problems.ToArray()
}

# The two extension categories that make up the packaged Explorer command, and the DLL they load.
$script:ExplorerCommandCategories = @('windows.fileExplorerContextMenus', 'windows.comServer')
$script:ExplorerCommandDll        = 'FileDOShell.dll'

function New-FileDOManifestNs([System.Xml.XmlDocument]$doc) {
    $ns = New-Object System.Xml.XmlNamespaceManager($doc.NameTable)
    foreach ($k in $script:FileDOManifestNs.Keys) { $ns.AddNamespace($k, $script:FileDOManifestNs[$k]) }
    return , $ns
}

function New-FileDOManifest {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][string]$TemplatePath,
        [Parameter(Mandatory)][string]$IdentityName,
        [Parameter(Mandatory)][string]$Publisher,
        [Parameter(Mandatory)][string]$PublisherDisplayName,
        [Parameter(Mandatory)][string]$Version,
        [ValidateSet('visible', 'hidden', 'none')][string]$Cli = 'visible',
        [switch]$ExplorerCommand = $true
    )
    $text = Get-Content $TemplatePath -Raw
    $text = $text.Replace("{{IDENTITY_NAME}}", $IdentityName).
                  Replace("{{PUBLISHER}}", $Publisher).
                  Replace("{{PUBLISHER_DISPLAY_NAME}}", $PublisherDisplayName).
                  Replace("{{VERSION}}", $Version)
    if ($text -match '\{\{[A-Z_]+\}\}') { throw "an unfilled placeholder is left in the manifest: $($Matches[0])" }

    $xml = New-Object System.Xml.XmlDocument
    $xml.PreserveWhitespace = $true
    $xml.LoadXml($text)
    $ns = New-FileDOManifestNs $xml

    $cliApp = $xml.SelectSingleNode("//m:Application[@Id='FileDO']", $ns)
    if (-not $cliApp) { throw "the manifest template has no Application Id='FileDO' (the CLI application)." }
    switch ($Cli) {
        'none'   { [void]$cliApp.ParentNode.RemoveChild($cliApp) }
        'hidden' { $cliApp.SelectSingleNode('uap:VisualElements', $ns).SetAttribute('AppListEntry', 'none') }
    }

    $guiExt = $xml.SelectSingleNode("/m:Package/m:Applications/m:Application[@Id='FileDOGui']/m:Extensions", $ns)
    if (-not $guiExt) { throw "the manifest template has no Extensions on Application Id='FileDOGui'." }
    $parts = @($guiExt.ChildNodes | Where-Object {
        $_.NodeType -eq [System.Xml.XmlNodeType]::Element -and $script:ExplorerCommandCategories -contains $_.GetAttribute('Category') })
    if ($ExplorerCommand) {
        foreach ($cat in $script:ExplorerCommandCategories) {
            if (-not ($parts | Where-Object { $_.GetAttribute('Category') -eq $cat })) {
                throw "ExplorerCommand is enabled, but the manifest template has no '$cat' extension on FileDOGui to keep."
            }
        }
    } else {
        foreach ($p in $parts) {
            # Drop the extension, the comment that introduces it, and the whitespace between them,
            # so the staged manifest reads as if the command had never been declared.
            $prev = $p.PreviousSibling
            while ($prev -and $prev.NodeType -in [System.Xml.XmlNodeType]::Whitespace, [System.Xml.XmlNodeType]::SignificantWhitespace) {
                $before = $prev.PreviousSibling
                [void]$guiExt.RemoveChild($prev)
                if ($before -and $before.NodeType -eq [System.Xml.XmlNodeType]::Comment -and $before.Value -match 'SP-0020') {
                    $prev = $before.PreviousSibling
                    [void]$guiExt.RemoveChild($before)
                } else { break }
            }
            [void]$guiExt.RemoveChild($p)
        }
    }
    return , $xml
}

function Test-ExplorerCommand {
    <# Returns the problems (strings) of a manifest + entry list against the Explorer-command choice.
       -SourceClsid, -SourceFolderClsid, and -SourceCommanderClsid are the CLSIDs from
       shellext\FileDOShell.cpp (checked only when the command is on). #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][System.Xml.XmlDocument]$Manifest,
        [Parameter(Mandatory)][AllowEmptyCollection()][string[]]$Entries,
        [Parameter(Mandatory)][bool]$ExplorerCommand,
        [string]$SourceClsid,
        [string]$SourceFolderClsid,
        [string]$SourceCommanderClsid
    )
    $problems = New-Object System.Collections.Generic.List[string]
    $ns = New-FileDOManifestNs $Manifest
    # Anywhere in the package, not only on the GUI app: an OFF build must carry neither.
    $anyMenus = @($Manifest.SelectNodes("//*[@Category='windows.fileExplorerContextMenus']"))
    $anyCom   = @($Manifest.SelectNodes("//*[@Category='windows.comServer']"))
    $hasDll   = $Entries -contains $script:ExplorerCommandDll

    if (-not $ExplorerCommand) {
        if ($anyMenus.Count) { $problems.Add("a build with -ExplorerCommand:`$false declares $($anyMenus.Count) windows.fileExplorerContextMenus extension(s); both extensions must be stripped when ExplorerCommand is off") }
        if ($anyCom.Count)   { $problems.Add("a build with -ExplorerCommand:`$false declares $($anyCom.Count) windows.comServer extension(s); the surrogate classes must be stripped when ExplorerCommand is off") }
        if ($hasDll)         { $problems.Add("a build with -ExplorerCommand:`$false packs $($script:ExplorerCommandDll); it must be omitted when ExplorerCommand is off") }
        return , $problems
    }

    # ExplorerCommand ON (default): three distinct COM classes ('*' file group, 'Directory' folder
    # group, and Commander on 'Directory', 'Directory\Background', and 'Drive'), each agreeing across
    # its verb(s), its surrogate COM class, and FileDOShell.cpp, with the DLL in the package.
    $ignorable = @($Manifest.DocumentElement.GetAttribute('IgnorableNamespaces') -split '\s+' | Where-Object { $_ })
    if ($ignorable -notcontains 'desktop10') {
        $problems.Add("IgnorableNamespaces is missing desktop10 (required for Drive verb with MinVersion 10.0.18362.0)")
    }
    $guiExt        = '/m:Package/m:Applications/m:Application[@Id="FileDOGui"]/m:Extensions'
    $menusRoot     = "$guiExt/desktop4:Extension[@Category='windows.fileExplorerContextMenus']/desktop4:FileExplorerContextMenus"
    $fileVerbs     = @($Manifest.SelectNodes("$menusRoot/desktop5:ItemType[@Type='*']/desktop5:Verb[@Id='FileDO']", $ns))
    $folderVerbs   = @($Manifest.SelectNodes("$menusRoot/desktop5:ItemType[@Type='Directory']/desktop5:Verb[@Id='FileDOFolder']", $ns))
    $cmdDirVerbs   = @($Manifest.SelectNodes("$menusRoot/desktop5:ItemType[@Type='Directory']/desktop5:Verb[@Id='FileDOCommander']", $ns))
    $cmdBgVerbs    = @($Manifest.SelectNodes("$menusRoot/desktop5:ItemType[@Type='Directory\Background']/desktop5:Verb[@Id='FileDOCommanderBackground']", $ns))
    $cmdDriveVerbs = @($Manifest.SelectNodes("$menusRoot/desktop10:ItemType[@Type='Drive']/desktop10:Verb[@Id='FileDOCommanderDrive']", $ns))
    $allVerbs      = @($Manifest.SelectNodes("$menusRoot//*[local-name()='Verb']", $ns))
    $classes       = @($Manifest.SelectNodes("$guiExt/com:Extension[@Category='windows.comServer']/com:ComServer/com:SurrogateServer/com:Class", $ns))
    if ($fileVerbs.Count -ne 1)     { $problems.Add("$($fileVerbs.Count) Explorer command verbs on '*', expected 1 (-ExplorerCommand)") }
    if ($folderVerbs.Count -ne 1)   { $problems.Add("$($folderVerbs.Count) FileDOFolder verbs on 'Directory', expected 1 (-ExplorerCommand)") }
    if ($cmdDirVerbs.Count -ne 1)   { $problems.Add("$($cmdDirVerbs.Count) FileDOCommander verbs on 'Directory', expected 1 (-ExplorerCommand)") }
    if ($cmdBgVerbs.Count -ne 1)    { $problems.Add("$($cmdBgVerbs.Count) FileDOCommanderBackground verbs on 'Directory\Background', expected 1 (-ExplorerCommand)") }
    if ($cmdDriveVerbs.Count -ne 1) { $problems.Add("$($cmdDriveVerbs.Count) FileDOCommanderDrive verbs on 'Drive', expected 1 (-ExplorerCommand)") }
    if ($allVerbs.Count -ne 5)      { $problems.Add("$($allVerbs.Count) Explorer command verbs total, expected 5 ('*', 'Directory' x2, 'Directory\Background', 'Drive')") }
    if ($classes.Count -ne 3)       { $problems.Add("$($classes.Count) surrogate COM classes, expected 3 (-ExplorerCommand)") }
    if (-not $hasDll)               { $problems.Add("-ExplorerCommand build does not pack $($script:ExplorerCommandDll)") }

    $classById = @{}
    foreach ($c in $classes) {
        $cid = $c.GetAttribute('Id').ToUpperInvariant()
        if ($classById.ContainsKey($cid)) { $problems.Add("duplicate surrogate COM class CLSID $cid") }
        else { $classById[$cid] = $c }
    }

    $targets = @()
    if ($fileVerbs.Count -eq 1) {
        $targets += [pscustomobject]@{
            Label       = '*'
            Symbol      = 'CLSID_FileDOCommand'
            VerbClsid   = $fileVerbs[0].GetAttribute('Clsid').ToUpperInvariant()
            SourceClsid = $SourceClsid
        }
    }
    if ($folderVerbs.Count -eq 1) {
        $targets += [pscustomobject]@{
            Label       = 'Directory (FileDOFolder)'
            Symbol      = 'CLSID_FileDOFolderCommand'
            VerbClsid   = $folderVerbs[0].GetAttribute('Clsid').ToUpperInvariant()
            SourceClsid = $SourceFolderClsid
        }
    }
    if ($cmdDirVerbs.Count -eq 1) {
        $targets += [pscustomobject]@{
            Label       = 'Directory (FileDOCommander)'
            Symbol      = 'CLSID_FileDOCommanderCommand'
            VerbClsid   = $cmdDirVerbs[0].GetAttribute('Clsid').ToUpperInvariant()
            SourceClsid = $SourceCommanderClsid
        }
    }
    if ($cmdBgVerbs.Count -eq 1) {
        $targets += [pscustomobject]@{
            Label       = 'Directory\Background (FileDOCommanderBackground)'
            Symbol      = 'CLSID_FileDOCommanderCommand'
            VerbClsid   = $cmdBgVerbs[0].GetAttribute('Clsid').ToUpperInvariant()
            SourceClsid = $SourceCommanderClsid
        }
    }
    if ($cmdDriveVerbs.Count -eq 1) {
        $targets += [pscustomobject]@{
            Label       = 'Drive (FileDOCommanderDrive)'
            Symbol      = 'CLSID_FileDOCommanderCommand'
            VerbClsid   = $cmdDriveVerbs[0].GetAttribute('Clsid').ToUpperInvariant()
            SourceClsid = $SourceCommanderClsid
        }
    }

    $distinctSymbols = @{}
    foreach ($t in $targets) {
        if (-not $distinctSymbols.ContainsKey($t.Symbol)) {
            $distinctSymbols[$t.Symbol] = $t.VerbClsid
        } elseif ($t.Symbol -eq 'CLSID_FileDOCommanderCommand' -and $distinctSymbols[$t.Symbol] -ne $t.VerbClsid) {
            $problems.Add("the '$($t.Label)' verb CLSID $($t.VerbClsid) differs from the other Commander verb CLSID $($distinctSymbols[$t.Symbol])")
        }
    }
    $symList = @($distinctSymbols.Keys)
    for ($i = 0; $i -lt $symList.Count; $i++) {
        for ($j = $i + 1; $j -lt $symList.Count; $j++) {
            $a = $symList[$i]; $b = $symList[$j]
            if ($distinctSymbols[$a] -eq $distinctSymbols[$b]) {
                $problems.Add("$a and $b share CLSID $($distinctSymbols[$a]); each requires its own COM class")
            }
        }
    }
    foreach ($t in $targets) {
        if (-not $t.SourceClsid) { $problems.Add("shellext\FileDOShell.cpp carries no $($t.Symbol) comment to compare with") }
        elseif ($t.VerbClsid -ne $t.SourceClsid.ToUpperInvariant()) { $problems.Add("the '$($t.Label)' manifest CLSID $($t.VerbClsid) differs from FileDOShell.cpp's $($t.SourceClsid)") }
        if (-not $classById.ContainsKey($t.VerbClsid)) {
            $problems.Add("the '$($t.Label)' Explorer verb names CLSID $($t.VerbClsid) which has no matching surrogate COM class")
        } else {
            $dllPath = $classById[$t.VerbClsid].GetAttribute('Path')
            if ($Entries -notcontains $dllPath) { $problems.Add("the '$($t.Label)' COM class ($($t.VerbClsid)) names $dllPath, which is not in the package") }
        }
    }
    return , $problems
}

function Get-FileDOShellClsidByName([string]$CppPath, [string]$Symbol) {
    $cppText = Get-Content $CppPath -Raw
    $pattern = '//\s*\{([0-9A-Fa-f-]{36})\}\s*\r?\n\s*const CLSID ' + [regex]::Escape($Symbol) + '\b'
    if ($cppText -match $pattern) { return $Matches[1].ToUpperInvariant() }
    return $null
}

function Get-FileDOShellClsid([string]$CppPath) {
    return Get-FileDOShellClsidByName -CppPath $CppPath -Symbol 'CLSID_FileDOCommand'
}

function Get-FileDOShellFolderClsid([string]$CppPath) {
    return Get-FileDOShellClsidByName -CppPath $CppPath -Symbol 'CLSID_FileDOFolderCommand'
}

function Get-FileDOShellCommanderClsid([string]$CppPath) {
    return Get-FileDOShellClsidByName -CppPath $CppPath -Symbol 'CLSID_FileDOCommanderCommand'
}

function Test-DiskContainerAssociation {
    <# Returns the problems (strings) of a manifest's .fdd declaration (SP-0004 T6.27, spec 5.8 item 2):
       .fdd is declared exactly once, for the GUI app (filedo.diskcontainer on FileDOGui, which opens
       the container's Mount page and says this build cannot mount), with no verb of any kind - this build cannot mount, so
       the mount verbs exist only in the classic registration - and no Explorer command on .fdd.
       With -Entries, the association's logo must be in the package too. #>
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)][System.Xml.XmlDocument]$Manifest,
        [AllowEmptyCollection()][string[]]$Entries
    )
    $problems = New-Object System.Collections.Generic.List[string]
    $ns = New-FileDOManifestNs $Manifest
    $gui = '/m:Package/m:Applications/m:Application[@Id="FileDOGui"]/m:Extensions/uap:Extension[@Category="windows.fileTypeAssociation"]/uap:FileTypeAssociation[@Name="filedo.diskcontainer"]'
    $assoc = @($Manifest.SelectNodes($gui, $ns))
    if ($assoc.Count -ne 1) {
        $problems.Add("$($assoc.Count) filedo.diskcontainer associations on FileDOGui, expected 1 (.fdd opens the GUI's info and export page)")
        return , $problems
    }
    $types = @($assoc[0].SelectNodes('uap:SupportedFileTypes/uap:FileType', $ns) | ForEach-Object { $_.InnerText })
    if (($types -join ',') -cne '.fdd') { $problems.Add("the filedo.diskcontainer association declares '$($types -join ',')', expected exactly .fdd") }
    # Anywhere in the package: .fdd belongs to that one association, on that one app.
    $allFdd = @($Manifest.SelectNodes("//*[local-name()='FileType']") | Where-Object { $_.InnerText.Trim() -ieq '.fdd' })
    if ($allFdd.Count -ne 1) { $problems.Add("the manifest declares .fdd $($allFdd.Count) times, expected once (filedo.diskcontainer on FileDOGui)") }
    # No verb: not on the association (uap:SupportedVerbs, any schema version), and no Explorer
    # command registered for the type.
    $verbs = @($assoc[0].SelectNodes(".//*[local-name()='SupportedVerbs' or local-name()='Verb']"))
    if ($verbs.Count) { $problems.Add("the .fdd association declares $($verbs.Count) verb element(s); the Store build carries no mount verb (SP-0004 spec 6.3, Q12)") }
    $menus = @($Manifest.SelectNodes("//*[local-name()='ItemType']") | Where-Object { $_.GetAttribute('Type') -ieq '.fdd' })
    if ($menus.Count) { $problems.Add("an Explorer command is declared on .fdd; the Store build carries no mount verb") }
    $logo = $assoc[0].SelectSingleNode('uap:Logo', $ns)
    if (-not $logo -or -not $logo.InnerText) { $problems.Add("the .fdd association has no logo") }
    elseif ($PSBoundParameters.ContainsKey('Entries') -and $Entries -notcontains $logo.InnerText) { $problems.Add("the .fdd association's logo $($logo.InnerText) is not in the package") }
    return , $problems
}

function Test-UnsignedStorePackage {
    <# Returns the problems (strings) of a packed archive's entry list against WINDOWS-STORE rule 2 and
       conformance rung 3: the file offered for upload is UNSIGNED - Microsoft signs at certification, and
       a signed package is a local test that is never uploaded - so it has no AppxSignature.p7x entry.
       Observable: list the archive. The entries are the package-relative names build-msix.ps1 reads back
       from the packed file. #>
    [CmdletBinding()]
    param([AllowEmptyCollection()][string[]]$Entries)
    $problems = New-Object System.Collections.Generic.List[string]
    $signed = @($Entries | Where-Object { $_ -ieq 'AppxSignature.p7x' })
    if ($signed.Count) { $problems.Add("the package carries an AppxSignature.p7x entry; a Store upload is unsigned (a signed package is a local test and is never uploaded)") }
    return , $problems
}

# FILEDO-0903: both file types name themselves through resources.pri, so Explorer's Type column follows
# the Windows display language (English fallback).
$script:FileDOTypeNames = [ordered]@{
    'filedo.securecontainer' = @{ Key = 'FdsecTypeName'; RcId = 'IDS_FDSEC_TYPE' }
    'filedo.diskcontainer'   = @{ Key = 'FddTypeName';   RcId = 'IDS_FDD_TYPE' }
}

function Test-TypeDisplayName {
    param([Parameter(Mandatory)][xml]$Manifest)
    $ns = New-FileDOManifestNs $Manifest
    foreach ($type in $script:FileDOTypeNames.Keys) {
        $want = "ms-resource:$($script:FileDOTypeNames[$type].Key)"
        $node = $Manifest.SelectSingleNode("//uap:FileTypeAssociation[@Name='$type']/uap:DisplayName", $ns)
        $got = if ($node) { $node.InnerText } else { '' }
        if ($got -cne $want) { "the $type association DisplayName is '$got', expected '$want'" }
    }
}

# makepri's default config splits languages into separate resources.language-*.pri packs; this package
# is one .msix, so every language has to stay in resources.pri.
function Remove-FileDOPriPackaging {
    param([Parameter(Mandatory)][string]$ConfigPath)
    $cfg = New-Object System.Xml.XmlDocument
    $cfg.PreserveWhitespace = $true
    $cfg.Load($ConfigPath)
    $node = $cfg.SelectSingleNode('/resources/packaging')
    if ($node) { [void]$node.ParentNode.RemoveChild($node); $cfg.Save($ConfigPath) }
}

# Reads a 'makepri dump' and asserts every type name of every Strings\<lang> folder is in the PRI.
function Test-TypeNamePri {
    param([Parameter(Mandatory)][string]$DumpPath, [Parameter(Mandatory)][string]$StringsDir)
    $dump = [xml](Get-Content -LiteralPath $DumpPath -Raw -Encoding UTF8)
    $dirs = if (Get-Command Get-FileDoListing -ErrorAction SilentlyContinue) {
        Get-FileDoListing -Path $StringsDir -Type dir | ForEach-Object { Get-Item -LiteralPath $_ }
    } else { Get-ChildItem -LiteralPath $StringsDir -Directory }
    foreach ($dir in $dirs) {
        $resw = [xml](Get-Content -LiteralPath (Join-Path $dir.FullName 'Resources.resw') -Raw -Encoding UTF8)
        foreach ($data in $resw.root.data) {
            $values = @($dump.SelectNodes("//NamedResource[@name='$($data.name)']/Candidate") |
                Where-Object { $_.GetAttribute('qualifiers') -match "(?i)Language-$($dir.Name)(,|$)" } | ForEach-Object { $_.Value })
            if ($values -cnotcontains $data.value) { "$($data.name) has no '$($dir.Name)' value '$($data.value)'" }
        }
    }
}

# FILEDO-1569: resolve Commander's Google Drive Desktop-app OAuth client pair from the same sources
# build.ps1 uses (FILEDO-0570): FILEDO_COMMANDER_DRIVE_CLIENT_ID/_SECRET, else the client JSON outside
# git, else manual CommanderDriveClientId/_Secret env vars. Never puts id or secret into Status, Source
# or thrown error messages.
function Resolve-CommanderDriveClient {
    [CmdletBinding()]
    param(
        [string]$EnvClientId        = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_ID,
        [string]$EnvClientSecret    = [string]$env:FILEDO_COMMANDER_DRIVE_CLIENT_SECRET,
        [string]$JsonPath           = $(if ($env:USERPROFILE) { Join-Path $env:USERPROFILE '.sza\secrets\filedo-commander-drive-client.json' } else { '' }),
        [string]$LegacyClientId     = [string]$env:CommanderDriveClientId,
        [string]$LegacyClientSecret = [string]$env:CommanderDriveClientSecret,
        [switch]$RequireForRelease
    )
    $id = ''; $secret = ''; $source = ''

    if (-not [string]::IsNullOrWhiteSpace($EnvClientId) -and -not [string]::IsNullOrWhiteSpace($EnvClientSecret)) {
        $id = $EnvClientId.Trim()
        $secret = $EnvClientSecret.Trim()
        $source = 'env: FILEDO_COMMANDER_DRIVE_CLIENT_ID/_SECRET'
    } elseif ($JsonPath) {
        $jsonExists = if (Get-Command Test-FileDoPath -ErrorAction SilentlyContinue) {
            Test-FileDoPath -Path $JsonPath -PathType Leaf
        } else {
            Test-Path -LiteralPath $JsonPath -PathType Leaf
        }
        if ($jsonExists) {
            try {
                $parsed = Get-Content -LiteralPath $JsonPath -Raw -Encoding utf8 | ConvertFrom-Json
                $installed = if ($parsed -and $parsed.PSObject.Properties['installed']) { $parsed.installed } else { $null }
                $jsonId = if ($installed -and $installed.PSObject.Properties['client_id']) { [string]$installed.client_id } else { '' }
                $jsonSecret = if ($installed -and $installed.PSObject.Properties['client_secret']) { [string]$installed.client_secret } else { '' }
                if (-not [string]::IsNullOrWhiteSpace($jsonId) -and -not [string]::IsNullOrWhiteSpace($jsonSecret)) {
                    $id = $jsonId.Trim()
                    $secret = $jsonSecret.Trim()
                    $source = "secrets file: $(Split-Path -Leaf $JsonPath)"
                }
            } catch {
                $id = ''; $secret = ''; $source = ''
            }
        }
    }

    if (-not $id -or -not $secret) {
        if (-not [string]::IsNullOrWhiteSpace($LegacyClientId) -and -not [string]::IsNullOrWhiteSpace($LegacyClientSecret)) {
            $id = $LegacyClientId.Trim()
            $secret = $LegacyClientSecret.Trim()
            $source = 'env: CommanderDriveClientId/_Secret'
        } else {
            $id = ''; $secret = ''; $source = ''
        }
    }

    $configured = [bool]($id -and $secret)
    $missingMessage = 'Google Drive client credentials are missing for a release-stamped Store package (set FILEDO_COMMANDER_DRIVE_CLIENT_ID and FILEDO_COMMANDER_DRIVE_CLIENT_SECRET, or place the Desktop-app client JSON at %USERPROFILE%\.sza\secrets\filedo-commander-drive-client.json). Without them FileDO Commander hides the Google Drive place. For a local test build without them use -SelfSign or -Register.'

    if ($RequireForRelease -and -not $configured) {
        throw $missingMessage
    }

    $status = if ($configured) { "set ($source)" } else { 'none (Google Drive place hidden in Commander)' }
    [pscustomobject]@{
        Configured     = $configured
        ClientId       = $id
        ClientSecret   = $secret
        Source         = $source
        Status         = $status
        MissingMessage = if ($configured) { '' } else { $missingMessage }
    }
}
