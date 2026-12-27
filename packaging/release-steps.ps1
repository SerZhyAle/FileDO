# ============================================================================
#  Release step records (FILEDO-0375) - functions only; dot-sourcing this file runs nothing.
#
#  release.ps1 records each long pre-tag step that passed, with a fingerprint of everything that step
#  judges: the tracked files it reads (their git blob ids - the preflight has already proven the tree
#  clean, so the index is the disk), the release stamp, the tools and the switches. A later run of the
#  same stamp skips a step whose fingerprint is unchanged and prints where the reused verdict came from.
#  A record is never trusted on its own: its fingerprint is recomputed now, and a step whose input is a
#  built binary (help freshness, govulncheck, the operations run) hashes that binary again.
#
#  Records live in temp\release-steps\<stamp>\<step>.json (temp\ is git-ignored). A step that fails
#  writes nothing; release.ps1 -Fresh ignores every record. "Prove early": release.ps1 -DryRun runs and
#  records the same steps without tagging, so the release later only checks the verdicts.
# ============================================================================

# The tracked paths no long step of the build gate reads: build.ps1 -Test outside its cheap checks
# (the build, the go tests, the GUI selftest, the installer). The cheap checks read some of them, and
# release.ps1 repeats those checks on every run (build.ps1 -Test -ChecksOnly, which also reruns the two
# file checks of the long step compile-test-module: the placement registry, which reads every script under
# packaging\ and tests\ and the runner files it names, and the gated-packages walk), so leaving a path out
# here never skips a check of it. Verified 2026-12-17 with git grep over *.go, filedo_wpf\*.vb and
# *.vbproj, packaging\wix\* and build.ps1's build, test and installer sections: none names these files
# (the go tests do read docs\, msix\, winget\, .github\, README*.md, AGENTS.md and packaging\wix\, so
# those stay in). A path a long gate step starts to read must leave this list.
$script:ReleaseGateExcludes = @(
    'packaging/release-binaries.sha256',
    'packaging/release-steps.ps1',
    'packaging/check-ci-parity.ps1',
    'packaging/check-winget-manifests.ps1',
    'packaging/update-scoop-bucket.ps1',
    'tests',
    'scripts/*.ps1',
    'release.ps1', 'RELEASE.md', 'ENGINEERING.md',
    'r0.ps1', 'r1.ps1', 'r2.ps1', 'r3.ps1', 'rm.ps1', 'rs.ps1', 'rw.ps1', 'run.ps1', 'run.bat', 'build.bat', 'build-commander.ps1', 'build-commander.bat'
)

# The five executables the gate builds into dist\bin and the later steps judge.
$script:ReleaseBinNames = @('filedo.exe', 'filedo_fill.exe', 'filedo_check.exe', 'filedo_test.exe', 'filedo_win.exe')

# SHA-256 of the tracked files under the pathspecs (minus the excludes) plus the extra key=value pairs.
# Throws when git cannot list the files: a fingerprint that could not be computed must not match.
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')

function Get-ReleaseTreeFingerprint([string]$Root, [string[]]$Include, [string[]]$Exclude, [System.Collections.IDictionary]$Extra) {
    $spec = @($Include) + @($Exclude | Where-Object { $_ } | ForEach-Object { ":(exclude)$_" })
    $lines = @(& git -C $Root ls-files -s -- @spec)
    if ($LASTEXITCODE -ne 0) { throw "git ls-files failed (exit $LASTEXITCODE)" }
    if ($lines.Count -eq 0) { throw "no tracked file under $($Include -join ', ')" }
    $sb = [Text.StringBuilder]::new()
    foreach ($l in $lines) { [void]$sb.Append($l).Append("`n") }
    foreach ($k in @($Extra.Keys | ForEach-Object { [string]$_ } | Sort-Object -Culture '')) { [void]$sb.Append("$k=$($Extra[$k])`n") }
    [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($sb.ToString()))).ToLowerInvariant()
}

# Ordered name -> SHA-256 of the five executables in $BinDir; $null for a missing one.
function Get-ReleaseBinHashes([string]$BinDir) {
    $h = [ordered]@{}
    $all = @($script:ReleaseBinNames | ForEach-Object { Join-Path $BinDir $_ })
    $gone = @(Get-FileDoMissingPath -Path $all -PathType Leaf)
    foreach ($n in $script:ReleaseBinNames) {
        $p = Join-Path $BinDir $n
        $h[$n] = if ($gone -notcontains $p) { Get-FileDoSha256 -Path $p } else { $null }
    }
    $h
}

# $true when every binary a record saw is present now with the same hash.
function Test-ReleaseBinsMatch($Recorded, [System.Collections.IDictionary]$Now) {
    if (-not $Recorded) { return $false }
    foreach ($n in $script:ReleaseBinNames) {
        $was = if ($Recorded -is [System.Collections.IDictionary]) { $Recorded[$n] } elseif ($Recorded.PSObject.Properties[$n]) { $Recorded.$n } else { $null }
        if (-not $was -or -not $Now[$n] -or [string]$was -ne [string]$Now[$n]) { return $false }
    }
    $true
}

# One line per binary hash, for a fingerprint's extra keys.
function Get-ReleaseBinKeys([System.Collections.IDictionary]$Hashes, [string[]]$Names = $script:ReleaseBinNames) {
    $x = [ordered]@{}
    foreach ($n in $Names) { $x["bin:$n"] = [string]$Hashes[$n] }
    $x
}

# Fingerprint of the in-app help freshness step (FILEDO-1773), shared by release.ps1 and build.ps1
# so a verdict saved immediately after step 1i passes matches on a later rerun.
function Get-HelpStepFingerprint([string]$Root, [string]$Version, [System.Collections.IDictionary]$Bins) {
    $extra = [ordered]@{ step = 'help-freshness'; version = $Version }
    foreach ($e in (Get-ReleaseBinKeys $Bins @('filedo_win.exe')).GetEnumerator()) { $extra[$e.Key] = $e.Value }
    Get-ReleaseTreeFingerprint $Root @('docs/help', 'packaging/check-help.ps1') @() $extra
}

# Per-page help freshness cache (FILEDO-1774). The GUI binary embeds the commit hash, so a commit that
# fixes one committed page changes it: the shared key is the tracked inputs of the build, not the exe.
# docs\ is left out except what the capture reads (kit, map, baseline, help.css). $null when those inputs
# differ from HEAD's index - the key would then not describe the binary, and nothing may be reused.
function Get-HelpSharedFingerprint([string]$Root, [System.Collections.IDictionary]$Extra) {
    $code = @('.')
    $exclude = @($script:ReleaseGateExcludes) + @('docs', '*.md', 'winget', '.github')
    $read = @('docs/kit', 'docs/help/help-map.json', 'docs/help/help-baseline.txt', 'docs/help/help.css')
    $spec = $code + @($exclude | ForEach-Object { ":(exclude)$_" })
    $dirty = @(& git -C $Root status --porcelain -- @spec) + @(& git -C $Root status --porcelain -- @read)
    if ($LASTEXITCODE -ne 0) { throw "git status failed (exit $LASTEXITCODE)" }
    if (@($dirty | Where-Object { $_ }).Count) { return $null }
    $x = [ordered]@{}
    foreach ($k in $Extra.Keys) { $x[$k] = $Extra[$k] }
    $present = @($read | Where-Object { @(& git -C $Root ls-files -- $_).Count })
    if ($present.Count) { $x['read'] = Get-ReleaseTreeFingerprint $Root $present @() @{} }
    Get-ReleaseTreeFingerprint $Root $code $exclude $x
}

# Hash of one page's committed files (every language's html, both themes' pictures); $null when one is missing.
function Get-HelpPageFingerprint([string]$Help, [string]$Id, [string[]]$Languages) {
    $sb = [Text.StringBuilder]::new()
    foreach ($l in $Languages) {
        foreach ($rel in "$l\$Id.html", "img\$Id.$l.dark.png", "img\$Id.$l.light.png") {
            $p = Join-Path $Help $rel
            if (-not [IO.File]::Exists($p)) { return $null }
            [void]$sb.Append("$rel=$([Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([IO.File]::ReadAllBytes($p))))`n")
        }
    }
    [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($sb.ToString()))).ToLowerInvariant()
}

# Page id -> hash of the pages proven under this shared key; empty for a missing, unreadable or other-key file.
function Read-HelpPageCache([string]$Path, [string]$Shared) {
    $pages = @{}
    if (-not $Shared -or -not [IO.File]::Exists($Path)) { return $pages }
    try {
        $rec = [IO.File]::ReadAllText($Path) | ConvertFrom-Json -AsHashtable
        if ([string]$rec['shared'] -eq $Shared) { foreach ($k in $rec['pages'].Keys) { $pages[$k] = [string]$rec['pages'][$k] } }
    } catch { return @{} }
    $pages
}

function Save-HelpPageCache([string]$Path, [string]$Shared, [System.Collections.IDictionary]$Pages) {
    try {
        [void][IO.Directory]::CreateDirectory((Split-Path $Path -Parent))
        [IO.File]::WriteAllText($Path, (([ordered]@{ shared = $Shared; pages = $Pages }) | ConvertTo-Json -Depth 4))
    } catch {
        Write-Host "  record  : help pages not recorded ($($_.Exception.Message)) - a rerun captures them again" -ForegroundColor Yellow
    }
}

function Get-ReleaseStepPath([string]$Root, [string]$Version, [string]$Step) {
    Join-Path $Root "temp\release-steps\$Version\$Step.json"
}

# The record of a passed step whose fingerprint equals $Fingerprint, else $null (missing, unreadable,
# another fingerprint, not a PASS).
function Read-ReleaseStep([string]$Root, [string]$Version, [string]$Step, [string]$Fingerprint) {
    $p = Get-ReleaseStepPath $Root $Version $Step
    if (-not (Test-FileDoPath -Path $p -PathType Leaf)) { return $null }
    try { $rec = Get-Content -LiteralPath $p -Raw | ConvertFrom-Json } catch { return $null }
    foreach ($k in 'fingerprint', 'verdict', 'version', 'passedAt', 'head') {
        if (-not $rec.PSObject.Properties[$k]) { return $null }
    }
    if ([string]$rec.verdict -ne 'PASS' -or [string]$rec.version -ne $Version -or [string]$rec.fingerprint -ne $Fingerprint) { return $null }
    $rec
}

# Records a step that passed. A record that cannot be written costs only a rerun later: one yellow line.
function Save-ReleaseStep([string]$Root, [string]$Version, [string]$Step, [string]$Fingerprint, [System.Collections.IDictionary]$Outputs = @{}) {
    $p = Get-ReleaseStepPath $Root $Version $Step
    try {
        New-FileDoDirectory -Path (Split-Path $p -Parent)
        $head = (& git -C $Root rev-parse HEAD 2>$null | Out-String).Trim()
        $rec = [ordered]@{
            step        = $Step
            version     = $Version
            verdict     = 'PASS'
            fingerprint = $Fingerprint
            passedAt    = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')
            head        = $head
            outputs     = $Outputs
        }
        $tmp = "$p.tmp"
        $rec | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $tmp -Encoding utf8NoBOM
        Move-FileDoItem -Source $tmp -Destination $p -Replace -Permanent
    } catch {
        Write-Host "  record  : $Step not recorded ($($_.Exception.Message)) - a rerun repeats it" -ForegroundColor Yellow
    }
}

# The newest recorded stamp whose gate record still matches the tree, so a rerun without -Version
# reuses its verdicts instead of minting a new stamp (every binary carries its stamp). Only a stamp with
# no local tag and newer than every local v<stamp> tag qualifies; the preflight still checks origin.
# $GateFingerprint is a scriptblock taking a stamp and returning that stamp's gate fingerprint.
function Find-ProvenReleaseVersion([string]$Root, [scriptblock]$GateFingerprint) {
    $dir = Join-Path $Root 'temp\release-steps'
    if (-not (Test-FileDoPath -Path $dir -PathType Container)) { return $null }
    $tags = @(& git -C $Root tag --list 'v*' | Where-Object { $_ -match '^v\d{10}$' } | ForEach-Object { [long]$_.Substring(1) })
    $highest = if ($tags.Count) { ($tags | Measure-Object -Maximum).Maximum } else { 0 }
    $stamps = @(Get-FileDoListing -Path $dir -Type dir | ForEach-Object { [IO.DirectoryInfo]$_ } | Where-Object { $_.Name -match '^\d{10}$' } |
        ForEach-Object Name | Sort-Object -Descending)
    foreach ($s in $stamps) {
        if ([long]$s -le $highest -or $tags -contains [long]$s) { continue }
        $fp = & $GateFingerprint $s
        if (Read-ReleaseStep $Root $s 'gate' $fp) { return $s }
    }
    return $null
}
