#Requires -Version 7.0
<#
.SYNOPSIS
  Fails when filedoserv (the FileDO index service) reaches a package, a staged folder or an archive.

.DESCRIPTION
  filedoserv may be shipped only as the separate GitHub Release installer FileDOServ-<version>-x64.msi
  (FILEDO-1777, narrowing FILEDO-1011); it is never part of dist\bin\, the main MSI, setup EXE, portable ZIP,
  winget, Microsoft Store (MSIX), Chocolatey, or Scoop. The build proves that instead of trusting that nobody
  adds it. Two parts:
    * Sources (always): the packaging sources must not name the program - packaging\wix\, msix\, winget\,
      packaging\chocolatey\, packaging\update-scoop-bucket.ps1, packaging\release-binary-manifest.ps1,
      build.ps1 and .github\workflows\release.yml.
      The name check-no-filedoserv itself (this script and its callers) does not count. In build.ps1 and
      .github\workflows\release.yml only, exact whole-line allowlists permit (a) unit-test-gate lines running
      `go test ./cmd/filedoserv/` (required by packaging\check-gated-packages.ps1) and (b) separate-installer
      build/sidecar/output/upload lines for FileDOServ-<version>-x64.msi and the govulncheck scan of the built service; any other mention (main stage, zip,
      main MSI, setup EXE, or chained build) fails. All other packaging sources have zero exemptions.
    * Staged files (-Path <folder, .zip, or single file>, repeatable): no file named filedoserv*, and no .exe,
      .dll, .com or .scr that carries the product name "FileDO Service" or the Go main package path
      "filedo/cmd/filedoserv", so a renamed copy is found too. A zip is read entry by entry; nothing is
      extracted. A direct -Path pointing at a standalone FileDOServ-<yyMMddHHmm>-x64.msi (or its .sha256
      sidecar) passes; the same filename planted inside a folder or .zip still fails.
  -Fixtures plants a file, a renamed copy, a zipped renamed copy, source mentions (including Scoop, forbidden
  packaging lines alongside allowed go test and separate-installer lines, chained builds, a go test line in
  WiX, a separate-installer line in Scoop, and "FileDO Service" on allowed lines), allowed test-gate and
  separate-installer lines, standalone MSI and .sha256 pass cases, wrong-name/case standalone rejections,
  MSI planted in a folder and in a .zip, and a clean set in a scratch folder and checks every expected exit
  code (0, 1, or 2 for a path that does not exist).

  Exit code (CHECK-VERDICT): 0 = pass, 1 = filedoserv found, 2 = could not verify (a -Path cannot be read).
#>
[CmdletBinding()]
param(
    # Folders or .zip archives (or single files) to scan for the program. Without it only the sources are checked.
    [string[]]$Path = @(),
    # The repository whose sources are checked; the fixture seam of the self-test.
    [string]$Root,
    # Run the planted-fixture test (console only, in a scratch folder) instead of a check.
    [switch]$Fixtures
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
if (-not $Root) { $Root = Split-Path $PSScriptRoot -Parent }

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem

# Packaging sources: folders are read recursively, files whole. Keep in step with the gates that pack the
# payload (build.ps1 stage, release.yml package and MSI steps, msix\build-msix.ps1).
$sourceFolders = @('packaging/wix', 'msix', 'winget', 'packaging/chocolatey')
$sourceFiles   = @('packaging/release-binary-manifest.ps1', 'packaging/update-scoop-bucket.ps1', 'build.ps1', '.github/workflows/release.yml')
# The program's name in text; the check's own name check-no-filedoserv is excluded by the look-behind.
$sourcePattern = '(?i)(?<!check-no-)filedoserv|FileDO Service'
# Narrow whole-line allowlist for the two runners that execute `go test ./cmd/filedoserv/` (required by
# packaging/check-gated-packages.ps1) alongside packaging steps. All other packaging sources have zero exemptions.
$testGateLinePatterns = @{
    'build.ps1' = @(
        '^Write-Host\s+"go test (?:\./[A-Za-z0-9_/-]+/(?:,\s*|\s+and\s+|\s+))+\.\.\."\s*(?:-NoNewline)?$'
        '^\$filedoservResult\s*=\s*Invoke-GateGoTest\s+''go test \./cmd/filedoserv/''\s+@\(''\./cmd/filedoserv/'',\s*''-count=1''\)$'
        '^\$vdiskDetails\s*=\s*@\(@\(\s*(?:\$[A-Za-z0-9_]+Result\s*,\s*)*\$filedoservResult(?:\s*,\s*\$[A-Za-z0-9_]+Result)*\s*\)\s*\|\s*Where-Object\s*\{\s*\$_\.Code\s*-ne\s*0\s*\}\s*\|\s*ForEach-Object\s*\{\s*\$_\.Detail\s*\}\)$'
        '^Record-GateStep\s+''vdisk''\s+\(Get-WorstGateCode\s+@\(\s*(?:\$[A-Za-z0-9_]+Result\.Code\s*,\s*)*\$filedoservResult\.Code(?:\s*,\s*\$[A-Za-z0-9_]+Result\.Code)*\s*\)\)\s+\(\$vdiskDetails\s+-join\s+"`n"\)$'
        '^Write-GoTestReport\s+\$filedoservResult$'
    )
    '.github/workflows/release.yml' = @(
        '^go test \./cmd/filedoserv/(?:\s+(?:-count=1|-short|-v))*$'
        '^if\s*\(\$LASTEXITCODE\s*-ne\s*0\)\s*\{\s*throw\s+"go test \./cmd/filedoserv/ failed - nothing is built or published"\s*\}$'
        '^Write-Host\s+"go test gate:\s*PASS\s*\([A-Za-z0-9_\\/\s,-]+\)"$'
    )
}
# Narrow whole-line allowlist for the separate GitHub Release MSI (FILEDO-1777) in build.ps1 and
# .github/workflows/release.yml only. Zero exemptions for packaging/wix/, msix/, winget/,
# packaging/chocolatey/, packaging/update-scoop-bucket.ps1, and packaging/release-binary-manifest.ps1.
$separateMsiLinePatterns = @{
    'build.ps1' = @(
        '^foreach\s*\(\$stale\s+in\s+@\(Get-FileDoListing\s+-Path\s+\$dist\s+-Name\s+''FileDOServ-\*''\s*\|$'
        '^Where-Object\s*\{\s*\(Split-Path\s+\$_\s+-Leaf\)\s+-notlike\s+"FileDOServ-\$version\*"\s*\}\)\)\s*\{$'
        '^&\s+"\$root[\\/]scripts[\\/]build-filedoserv-installer\.ps1"\s+-Version\s+\$version(?:\s+-OutDir\s+\$dist)?$'
        '^\$servMsiPath\s*=\s*"\$dist[\\/]FileDOServ-\$version-x64\.msi"$'
        '^Write-Host\s+"FileDOServ-\$version-x64\.msi\s+(?:->\s+\$dist|\.\.\.)"(?:\s+-NoNewline)?$'
        '^if\s*\(\$LASTEXITCODE\s+-ne\s+0\)\s*\{\s*Exit-Gate\s+[12]\s+[''"]installer:\s*filedoserv\s+msi[''"]\s*\}$'
    )
    '.github/workflows/release.yml' = @(
        '^-\s+name:\s+Build filedoserv MSI$'
        '^(?:pwsh\s+-NoProfile\s+-File\s+|&\s+\.[\\/])scripts[\\/]build-filedoserv-installer\.ps1\s+-Version\s+\$env:VERSION(?:\s+-OutDir\s+(?:dist|\$distDir))?$'
        '^if\s*\(\$LASTEXITCODE\s+-ne\s+0\)\s*\{\s*throw\s+"(?:build-filedoserv-installer\.ps1|filedoserv MSI build)\s+failed(?:\s+\(exit\s+\$LASTEXITCODE\))?"\s*\}$'
        '^&\s+\(Join-Path\s+\(go env GOPATH\)\s+''bin\\govulncheck\.exe''\)\s+-mode=binary\s+dist\\filedoserv\\filedoserv\.exe$'
        '^if\s*\(\$LASTEXITCODE\s+-ne\s+0\)\s*\{\s*throw\s+"govulncheck reports a vulnerability in filedoserv\.exe - nothing is published"\s*\}$'
        '^\$servMsiName\s*=\s*"FileDOServ-\$env:VERSION-x64\.msi"$'
        '^Write-Host\s+"FileDOServ\s+MSI\s+SHA256:\s+\$sha"$'
        '^dist/FileDOServ-\$\{\{\s*(?:steps\.ver|needs\.build)\.outputs\.version\s*\}\}-x64\.msi(?:\.sha256)?$'
        '^\*\*SHA256\*\*\s+\(`FileDOServ-\$\{\{\s*needs\.build\.outputs\.version\s*\}\}-x64\.msi`\):$'
    )
}
# File names and bytes that name the program. The product name is compared with its case: the service spells
# it "FileDO Service", while filedo.exe, its client, talks about "the FileDO service" in messages and help.
$namePattern          = '(?i)^filedoserv'
$standaloneMsiPattern = '^FileDOServ-\d{10}-x64\.msi(\.sha256)?$'
$binaryExts    = @('.exe', '.dll', '.com', '.scr')
# The kinds of source whose text is read for the name; other files are checked by their name only.
$sourceTextExts = @('.ps1', '.psm1', '.psd1', '.wxs', '.wxl', '.wxi', '.xml', '.yml', '.yaml', '.json', '.jsonl',
                    '.txt', '.md', '.bat', '.cmd', '.manifest', '.vbproj', '.csproj', '.sln', '.config', '.ini', '.csv')
$binaryNames   = @(
    @{ Text = 'FileDO Service';        Compare = [StringComparison]::Ordinal }
    @{ Text = 'filedo/cmd/filedoserv'; Compare = [StringComparison]::OrdinalIgnoreCase }
)

# Each name as ASCII and as UTF-16LE, held in Latin-1 text so that one byte is one character.
$script:needles = foreach ($n in $binaryNames) {
    foreach ($encoding in [System.Text.Encoding]::ASCII, [System.Text.Encoding]::Unicode) {
        @{ Bytes = [System.Text.Encoding]::Latin1.GetString($encoding.GetBytes($n.Text)); Compare = $n.Compare }
    }
}

. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

function Test-BinaryNamesProgram([byte[]]$Bytes) {
    $text = [System.Text.Encoding]::Latin1.GetString($Bytes)
    foreach ($needle in $script:needles) {
        if ($text.IndexOf($needle.Bytes, $needle.Compare) -ge 0) { return $true }
    }
    return $false
}

function Test-AllowedSourceLine([string]$RelNorm, [string]$Line) {
    $trimmed = $Line.Trim()
    if ($trimmed -match '(?i)FileDO Service') { return $false }
    foreach ($table in $testGateLinePatterns, $separateMsiLinePatterns) {
        if (-not $table.ContainsKey($RelNorm)) { continue }
        foreach ($pat in $table[$RelNorm]) {
            if ($trimmed -match $pat) { return $true }
        }
    }
    return $false
}

function Get-SourceDefects([string]$Base, [System.Collections.Generic.List[string]]$Defects) {
    $files = [System.Collections.Generic.List[string]]::new()
    $missing = @(Get-FileDoMissingPath -Path @(@($sourceFolders) + @($sourceFiles) | ForEach-Object { Join-Path $Base $_ }))
    foreach ($folder in $sourceFolders) {
        $dir = Join-Path $Base $folder
        if ($dir -notin $missing) {
            foreach ($f in @(Get-FileDoListing -Path $dir -Recurse)) { $files.Add($f) }
        }
    }
    foreach ($file in $sourceFiles) {
        $p = Join-Path $Base $file
        if ($p -notin $missing) { $files.Add($p) }
    }
    foreach ($file in $files) {
        $rel = [IO.Path]::GetRelativePath($Base, $file)
        # A file name counts everywhere; the text of a file only in the text kinds (pictures and fonts are binary).
        if ([IO.Path]::GetFileName($file) -match $sourcePattern) {
            $Defects.Add("$rel is named after filedoserv")
        } elseif ([IO.Path]::GetExtension($file).ToLowerInvariant() -in $sourceTextExts) {
            $relNorm = $rel.Replace('\', '/')
            $lineNo = 0
            foreach ($line in [IO.File]::ReadLines($file)) {
                $lineNo++
                if ($line -match $sourcePattern -and -not (Test-AllowedSourceLine $relNorm $line)) {
                    $Defects.Add("${rel}:$lineNo names filedoserv in a packaging source")
                }
            }
        }
    }
    return $files.Count
}

function Get-PathDefects([string]$Target, [System.Collections.Generic.List[string]]$Defects) {
    if (Test-FileDoPath -Path $Target -PathType Container) {
        foreach ($f in @(Get-FileDoListing -Path $Target -Recurse -Force | ForEach-Object { [IO.FileInfo]$_ })) {
            $rel = [IO.Path]::GetRelativePath($Target, $f.FullName)
            if ($f.Name -match $namePattern) { $Defects.Add("$rel is named filedoserv*"); continue }
            if ($f.Extension.ToLowerInvariant() -in $binaryExts -and
                (Test-BinaryNamesProgram ([IO.File]::ReadAllBytes($f.FullName)))) {
                $Defects.Add("$rel carries the program's name or main package path")
            }
        }
        return
    }
    if (-not (Test-FileDoPath -Path $Target -PathType Leaf)) { throw 'the path does not exist' }
    if ([IO.Path]::GetExtension($Target).ToLowerInvariant() -eq '.zip') {
        $zip = [IO.Compression.ZipFile]::OpenRead((Resolve-Path -LiteralPath $Target).ProviderPath)
        try {
            foreach ($entry in $zip.Entries) {
                if ($entry.FullName.EndsWith('/')) { continue }
                $leaf = $entry.FullName.Split('/')[-1]
                $label = "$Target!$($entry.FullName)"
                if ($leaf -match $namePattern) { $Defects.Add("$label is named filedoserv*"); continue }
                if ([IO.Path]::GetExtension($leaf).ToLowerInvariant() -notin $binaryExts) { continue }
                $ms = [IO.MemoryStream]::new()
                $stream = $entry.Open()
                try { $stream.CopyTo($ms) } finally { $stream.Dispose() }
                if (Test-BinaryNamesProgram $ms.ToArray()) {
                    $Defects.Add("$label carries the program's name or main package path")
                }
                $ms.Dispose()
            }
        } finally { $zip.Dispose() }
        return
    }
    $leaf = [IO.Path]::GetFileName($Target)
    if ($leaf -cmatch $standaloneMsiPattern) { return }
    if ($leaf -match $namePattern) { $Defects.Add("$leaf is named filedoserv*"); return }
    if ([IO.Path]::GetExtension($leaf).ToLowerInvariant() -in $binaryExts -and
        (Test-BinaryNamesProgram ([IO.File]::ReadAllBytes($Target)))) {
        $Defects.Add("$leaf carries the program's name or main package path")
    }
}

function Invoke-Check([string]$Base, [string[]]$Targets = @(), [switch]$Quiet) {
    $defects = [System.Collections.Generic.List[string]]::new()
    $unreadable = [System.Collections.Generic.List[string]]::new()
    $sourceCount = Get-SourceDefects $Base $defects
    foreach ($target in $Targets) {
        try { Get-PathDefects $target $defects }
        catch { $unreadable.Add("$target ($($_.Exception.Message))") }
    }
    if (-not $Quiet) {
        foreach ($d in $defects) { Write-Host "  FAIL  $d" -ForegroundColor Red }
        foreach ($u in $unreadable) { Write-Host "  ERROR cannot read $u" -ForegroundColor Yellow }
    }
    if ($defects.Count) {
        if (-not $Quiet) { Write-Host "check-no-filedoserv: FAIL ($($defects.Count) finding(s): filedoserv must never be in a package)" -ForegroundColor Red }
        return 1
    }
    if ($unreadable.Count) {
        if (-not $Quiet) { Write-Host "check-no-filedoserv: COULD NOT VERIFY ($($unreadable.Count) path(s) cannot be read)" -ForegroundColor Yellow }
        return 2
    }
    if (-not $Quiet) { Write-Host "check-no-filedoserv: PASS (no filedoserv in $sourceCount packaging source(s) or $($Targets.Count) path(s))" -ForegroundColor Green }
    return 0
}

function Invoke-Fixtures {
    $scratch = Join-Path ([IO.Path]::GetTempPath()) ('check-no-filedoserv-' + [guid]::NewGuid().ToString('N'))
    try {
        # A clean source tree; it mentions the check's own name, which must not count.
        $clean = Join-Path $scratch 'clean-root'
        foreach ($d in 'packaging/wix', 'msix', 'winget', 'packaging/chocolatey') {
            New-FileDoDirectory -Path (Join-Path $clean $d)
        }
        [IO.File]::WriteAllText((Join-Path $clean 'msix/build-msix.ps1'), "# runs packaging/check-no-filedoserv.ps1 first`n")
        [IO.File]::WriteAllText((Join-Path $clean 'packaging/update-scoop-bucket.ps1'), "# clean scoop updater`n")
        [IO.File]::WriteAllText((Join-Path $clean 'build.ps1'), "# clean`n")
        # A tree whose WiX source names the program.
        $dirty = Join-Path $scratch 'dirty-root'
        New-FileDoDirectory -Path (Join-Path $dirty 'packaging/wix')
        [IO.File]::WriteAllText((Join-Path $dirty 'packaging/wix/product.wxs'), "<Component Id='filedoserv' />`n")

        # A clean tree whose build.ps1 and release.yml run only the unit-test gate for cmd/filedoserv.
        $testGateRoot = Join-Path $scratch 'testgate-root'
        New-FileDoDirectory -Path (Join-Path $testGateRoot '.github/workflows')
        $allowedBuild = @"
    Write-Host "go test ./vdisk/ and ./cmd/filedoserv/ ..." -NoNewline
    `$filedoservResult = Invoke-GateGoTest 'go test ./cmd/filedoserv/' @('./cmd/filedoserv/', '-count=1')
    `$vdiskDetails = @(@(`$vdiskResult, `$filedoservResult) | Where-Object { `$_.Code -ne 0 } | ForEach-Object { `$_.Detail })
    Record-GateStep 'vdisk' (Get-WorstGateCode @(`$vdiskResult.Code, `$filedoservResult.Code)) (`$vdiskDetails -join "``n")
    Write-GoTestReport `$filedoservResult
"@
        $allowedWorkflow = @"
          go test ./cmd/filedoserv/ -count=1
          if (`$LASTEXITCODE -ne 0) { throw "go test ./cmd/filedoserv/ failed - nothing is built or published" }
          Write-Host "go test gate: PASS (vdisk, filedoserv, gated-package check)"
"@
        [IO.File]::WriteAllText((Join-Path $testGateRoot 'build.ps1'), $allowedBuild)
        [IO.File]::WriteAllText((Join-Path $testGateRoot '.github/workflows/release.yml'), $allowedWorkflow)

        # build.ps1 runs the unit-test gate AND also tries to copy filedoserv.exe.
        $dirtyBuild = Join-Path $scratch 'dirty-build'
        New-FileDoDirectory -Path $dirtyBuild
        [IO.File]::WriteAllText((Join-Path $dirtyBuild 'build.ps1'),
            $allowedBuild + "`n    Copy-Item dist\filedoserv.exe `$stage`n")

        # release.yml runs the unit-test gate AND also tries to build filedoserv.
        $dirtyWorkflow = Join-Path $scratch 'dirty-workflow'
        New-FileDoDirectory -Path (Join-Path $dirtyWorkflow '.github/workflows')
        [IO.File]::WriteAllText((Join-Path $dirtyWorkflow '.github/workflows/release.yml'),
            $allowedWorkflow + "`n          @{ Name = 'filedoserv'; Pkg = './cmd/filedoserv' }`n")

        # release.yml chains a build onto the go test line.
        $chainedWorkflow = Join-Path $scratch 'chained-workflow'
        New-FileDoDirectory -Path (Join-Path $chainedWorkflow '.github/workflows')
        [IO.File]::WriteAllText((Join-Path $chainedWorkflow '.github/workflows/release.yml'),
            "          go test ./cmd/filedoserv/ -count=1; go build ./cmd/filedoserv/`n")

        # A WiX file must never get the go test exemption.
        $wixTestLine = Join-Path $scratch 'wix-testline'
        New-FileDoDirectory -Path (Join-Path $wixTestLine 'packaging/wix')
        [IO.File]::WriteAllText((Join-Path $wixTestLine 'packaging/wix/product.wxs'),
            "go test ./cmd/filedoserv/ -count=1`n")

        # "FileDO Service" on a go test gate message line must still fail.
        $serviceOnPass = Join-Path $scratch 'service-on-pass'
        New-FileDoDirectory -Path (Join-Path $serviceOnPass '.github/workflows')
        [IO.File]::WriteAllText((Join-Path $serviceOnPass '.github/workflows/release.yml'),
            "          Write-Host `"go test gate: PASS (FileDO Service)`"`n")

        # Scoop bucket updater must have zero exemptions (plain mention and separate-MSI line both fail).
        $dirtyScoop = Join-Path $scratch 'dirty-scoop'
        New-FileDoDirectory -Path (Join-Path $dirtyScoop 'packaging')
        [IO.File]::WriteAllText((Join-Path $dirtyScoop 'packaging/update-scoop-bucket.ps1'),
            "`$servAsset = 'FileDOServ-2612271900-x64.msi'`n")
        $scoopMsiLine = Join-Path $scratch 'scoop-msiline'
        New-FileDoDirectory -Path (Join-Path $scoopMsiLine 'packaging')
        [IO.File]::WriteAllText((Join-Path $scoopMsiLine 'packaging/update-scoop-bucket.ps1'),
            "dist/FileDOServ-`${{ needs.build.outputs.version }}-x64.msi`n")

        # Allowed separate-installer lines in build.ps1 and release.yml alongside allowed test-gate lines.
        $separateMsiRoot = Join-Path $scratch 'separate-msi-root'
        New-FileDoDirectory -Path (Join-Path $separateMsiRoot '.github/workflows')
        $allowedBuildMsi = $allowedBuild + @"

    foreach (`$stale in @(Get-FileDoListing -Path `$dist -Name 'FileDOServ-*' |
                         Where-Object { (Split-Path `$_ -Leaf) -notlike "FileDOServ-`$version*" })) {
        Remove-FileDoItem -Path `$stale -Permanent
    }
    `$servMsiPath = "`$dist\FileDOServ-`$version-x64.msi"
    Write-Host "FileDOServ-`$version-x64.msi -> `$dist" -NoNewline
    & "`$root\scripts\build-filedoserv-installer.ps1" -Version `$version -OutDir `$dist
    if (`$LASTEXITCODE -ne 0) { Exit-Gate 1 'installer: filedoserv msi' }
"@
        $allowedWorkflowMsi = $allowedWorkflow + @"

      - name: Build filedoserv MSI
        id: serv_msi
        run: |
          pwsh -NoProfile -File scripts\build-filedoserv-installer.ps1 -Version `$env:VERSION -OutDir dist
          if (`$LASTEXITCODE -ne 0) { throw "build-filedoserv-installer.ps1 failed (exit `$LASTEXITCODE)" }
          & (Join-Path (go env GOPATH) 'bin\govulncheck.exe') -mode=binary dist\filedoserv\filedoserv.exe
          if (`$LASTEXITCODE -ne 0) { throw "govulncheck reports a vulnerability in filedoserv.exe - nothing is published" }
          `$servMsiName = "FileDOServ-`$env:VERSION-x64.msi"
          Write-Host "FileDOServ MSI SHA256: `$sha"
          dist/FileDOServ-`${{ steps.ver.outputs.version }}-x64.msi
          dist/FileDOServ-`${{ needs.build.outputs.version }}-x64.msi.sha256
          **SHA256** (``FileDOServ-`${{ needs.build.outputs.version }}-x64.msi``):
"@
        [IO.File]::WriteAllText((Join-Path $separateMsiRoot 'build.ps1'), $allowedBuildMsi)
        [IO.File]::WriteAllText((Join-Path $separateMsiRoot '.github/workflows/release.yml'), $allowedWorkflowMsi)

        # Forbidden chained build and main-stage copy in build.ps1.
        $chainedBuildMsi = Join-Path $scratch 'chained-build-msi'
        New-FileDoDirectory -Path $chainedBuildMsi
        [IO.File]::WriteAllText((Join-Path $chainedBuildMsi 'build.ps1'),
            "    & `"`$root\scripts\build-filedoserv-installer.ps1`" -Version `$version -OutDir `$dist; Copy-Item dist\filedoserv\filedoserv.exe `$stage`n")

        $stageCopyMsi = Join-Path $scratch 'stage-copy-msi'
        New-FileDoDirectory -Path $stageCopyMsi
        [IO.File]::WriteAllText((Join-Path $stageCopyMsi 'build.ps1'),
            "    Copy-Item `"`$dist\FileDOServ-`$version-x64.msi`" `$stage`n")

        $serviceOnMsiLine = Join-Path $scratch 'service-on-msi-line'
        New-FileDoDirectory -Path $serviceOnMsiLine
        [IO.File]::WriteAllText((Join-Path $serviceOnMsiLine 'build.ps1'),
            "    Write-Host `"FileDOServ-`$version-x64.msi FileDO Service`"`n")

        # Forbidden main-MSI suffix and chained build in release.yml.
        $wrongSuffixWorkflow = Join-Path $scratch 'wrong-suffix-workflow'
        New-FileDoDirectory -Path (Join-Path $wrongSuffixWorkflow '.github/workflows')
        [IO.File]::WriteAllText((Join-Path $wrongSuffixWorkflow '.github/workflows/release.yml'),
            "          dist/FileDOServ-`${{ needs.build.outputs.version }}-windows-x64.msi`n")

        $chainedWorkflowMsi = Join-Path $scratch 'chained-workflow-msi'
        New-FileDoDirectory -Path (Join-Path $chainedWorkflowMsi '.github/workflows')
        [IO.File]::WriteAllText((Join-Path $chainedWorkflowMsi '.github/workflows/release.yml'),
            "          pwsh -NoProfile -File scripts\build-filedoserv-installer.ps1 -Version `$env:VERSION -OutDir dist; Copy-Item dist\FileDOServ-`$env:VERSION-x64.msi dist\FileDO`n")

        # A clean folder: the program's own filedo.exe with its own name.
        $cleanDir = Join-Path $scratch 'clean-set'
        New-FileDoDirectory -Path $cleanDir
        [IO.File]::WriteAllBytes((Join-Path $cleanDir 'filedo.exe'), [Text.Encoding]::ASCII.GetBytes('filedo program'))

        # The client's own messages name the service with a small "s"; they are not the service.
        $clientSet = Join-Path $scratch 'client-set'
        New-FileDoDirectory -Path $clientSet
        [IO.File]::WriteAllBytes((Join-Path $clientSet 'filedo.exe'),
            [Text.Encoding]::ASCII.GetBytes('timed out waiting for the FileDO service history'))

        # A planted file named after the service.
        $planted = Join-Path $scratch 'planted'
        New-FileDoDirectory -Path $planted
        [IO.File]::WriteAllBytes((Join-Path $planted 'filedoserv.exe'), [Text.Encoding]::ASCII.GetBytes('x'))

        # Standalone separate MSI and sidecar files (pass only when given directly as -Path).
        $standaloneDir = Join-Path $scratch 'standalone'
        New-FileDoDirectory -Path $standaloneDir
        $standaloneMsi = Join-Path $standaloneDir 'FileDOServ-2612271900-x64.msi'
        $standaloneSha = Join-Path $standaloneDir 'FileDOServ-2612271900-x64.msi.sha256'
        $wrongCaseMsi  = Join-Path $standaloneDir 'filedoserv-2612271900-x64.msi'
        $wrongNameMsi  = Join-Path $standaloneDir 'FileDOServ-2612271900-windows-x64.msi'
        [IO.File]::WriteAllBytes($standaloneMsi, [Text.Encoding]::ASCII.GetBytes('msi'))
        [IO.File]::WriteAllText($standaloneSha, "0000  FileDOServ-2612271900-x64.msi`n")
        [IO.File]::WriteAllBytes($wrongCaseMsi, [Text.Encoding]::ASCII.GetBytes('msi'))
        [IO.File]::WriteAllBytes($wrongNameMsi, [Text.Encoding]::ASCII.GetBytes('msi'))

        # The separate MSI planted inside a staged folder must still fail.
        $msiInFolder = Join-Path $scratch 'msi-in-folder'
        New-FileDoDirectory -Path $msiInFolder
        [IO.File]::WriteAllBytes((Join-Path $msiInFolder 'FileDOServ-2612271900-x64.msi'), [Text.Encoding]::ASCII.GetBytes('msi'))

        # A renamed copy: the product name inside a file called tool.exe.
        $renamed = Join-Path $scratch 'renamed'
        New-FileDoDirectory -Path $renamed
        [IO.File]::WriteAllBytes((Join-Path $renamed 'tool.exe'),
            [Text.Encoding]::Unicode.GetBytes('FileDO Service'))

        # A zipped renamed copy: the Go main package path inside an entry called helper.dll.
        $zipPath = Join-Path $scratch 'zipped.zip'
        $zip = [IO.Compression.ZipFile]::Open($zipPath, [IO.Compression.ZipArchiveMode]::Create)
        try {
            $entry = $zip.CreateEntry('bin/helper.dll')
            $stream = $entry.Open()
            try {
                $bytes = [Text.Encoding]::ASCII.GetBytes('build info: path filedo/cmd/filedoserv')
                $stream.Write($bytes, 0, $bytes.Length)
            } finally { $stream.Dispose() }
        } finally { $zip.Dispose() }

        # A zipped separate MSI must still fail.
        $zipMsiPath = Join-Path $scratch 'zipped-msi.zip'
        $zipMsi = [IO.Compression.ZipFile]::Open($zipMsiPath, [IO.Compression.ZipArchiveMode]::Create)
        try {
            $entry = $zipMsi.CreateEntry('FileDOServ-2612271900-x64.msi')
            $stream = $entry.Open()
            try {
                $bytes = [Text.Encoding]::ASCII.GetBytes('msi')
                $stream.Write($bytes, 0, $bytes.Length)
            } finally { $stream.Dispose() }
        } finally { $zipMsi.Dispose() }

        $cases = @(
            @{ Name = 'clean set';                                      Root = $clean;               Paths = @($cleanDir);                                               Expect = 0 }
            @{ Name = 'client message naming the service';              Root = $clean;               Paths = @($clientSet);                                              Expect = 0 }
            @{ Name = 'allowed test-gate lines';                        Root = $testGateRoot;        Paths = @($cleanDir);                                               Expect = 0 }
            @{ Name = 'allowed separate-installer lines';               Root = $separateMsiRoot;     Paths = @($cleanDir);                                               Expect = 0 }
            @{ Name = 'standalone FileDOServ MSI';                      Root = $clean;               Paths = @($standaloneMsi);                                          Expect = 0 }
            @{ Name = 'standalone FileDOServ MSI sidecar';              Root = $clean;               Paths = @($standaloneSha);                                          Expect = 0 }
            @{ Name = 'planted filedoserv.exe';                         Root = $clean;               Paths = @($planted);                                                Expect = 1 }
            @{ Name = 'renamed copy (product name)';                    Root = $clean;               Paths = @($renamed);                                                Expect = 1 }
            @{ Name = 'zipped copy (main package path)';                Root = $clean;               Paths = @($zipPath);                                                Expect = 1 }
            @{ Name = 'separate MSI planted in folder';                 Root = $clean;               Paths = @($msiInFolder);                                            Expect = 1 }
            @{ Name = 'separate MSI planted in zip';                    Root = $clean;               Paths = @($zipMsiPath);                                             Expect = 1 }
            @{ Name = 'wrong-case standalone MSI';                      Root = $clean;               Paths = @($wrongCaseMsi);                                           Expect = 1 }
            @{ Name = 'wrong-suffix standalone MSI';                    Root = $clean;               Paths = @($wrongNameMsi);                                           Expect = 1 }
            @{ Name = 'source mention';                                 Root = $dirty;               Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'Scoop mention';                                  Root = $dirtyScoop;          Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'separate-MSI line in Scoop';                     Root = $scoopMsiLine;        Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'forbidden packaging line in build.ps1';          Root = $dirtyBuild;          Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'forbidden packaging line in release.yml';        Root = $dirtyWorkflow;       Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'chained build on go test line';                  Root = $chainedWorkflow;     Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'chained build on separate-MSI line (build.ps1)'; Root = $chainedBuildMsi;     Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'main-stage copy of separate MSI in build.ps1';   Root = $stageCopyMsi;        Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'FileDO Service on separate-MSI line';            Root = $serviceOnMsiLine;    Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'main-MSI suffix in release.yml';                 Root = $wrongSuffixWorkflow; Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'chained build on separate-MSI line (workflow)';  Root = $chainedWorkflowMsi;  Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'go test line in packaging/wix';                  Root = $wixTestLine;         Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'FileDO Service on go test PASS line';            Root = $serviceOnPass;       Paths = @($cleanDir);                                               Expect = 1 }
            @{ Name = 'unreadable path';                                Root = $clean;               Paths = @((Join-Path $scratch 'missing'));                         Expect = 2 }
            @{ Name = 'missing standalone MSI';                         Root = $clean;               Paths = @((Join-Path $scratch 'FileDOServ-2612271900-x64.msi'));   Expect = 2 }
        )
        $failed = 0
        foreach ($case in $cases) {
            $code = Invoke-Check -Base $case.Root -Targets $case.Paths -Quiet
            if ($code -eq $case.Expect) {
                Write-Host "  PASS  $($case.Name) (exit $code)" -ForegroundColor Green
            } else {
                $failed++
                Write-Host "  FAIL  $($case.Name) (exit $code, expected $($case.Expect))" -ForegroundColor Red
            }
        }
        if ($failed) {
            Write-Host "check-no-filedoserv: FIXTURES FAIL ($failed of $($cases.Count) case(s))" -ForegroundColor Red
            return 1
        }
        Write-Host "check-no-filedoserv: FIXTURES PASS ($($cases.Count) of $($cases.Count) cases)" -ForegroundColor Green
        return 0
    } finally {
        Remove-FileDoItem -Path $scratch -Permanent -IgnoreErrors
    }
}

if ($Fixtures) { exit (Invoke-Fixtures) }
exit (Invoke-Check -Base $Root -Targets $Path)
