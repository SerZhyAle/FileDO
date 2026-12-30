#Requires -Version 7.0
# ============================================================================
#  FileDO - "RELIZ" (RELEASE): the public, CI-driven flow.
#
#  This is the RELEASE half of the project's two-flow model (see RELEASE.md):
#
#    BUILD  (build.ps1)   -> compile, test locally, commit. Never touches CI.
#    RELEASE (this script) -> the ONLY thing that tags v* and triggers GitHub.
#
#  Pushing a `v*` tag is the single action that starts the public GitHub
#  release (.github/workflows/release.yml). Everything that publishes lives
#  here so a plain `build.ps1` can never accidentally ship anything.
#
#  Full pipeline (all automatic, per chosen policy):
#    1. preflight  - tools present, gh authed, on main, tree clean (nothing outside
#                    packaging\release-binaries.sha256, docs\releases\, and dev\releases\), the stamp a real date newer than every v* tag,
#                    the MSI version newer than the last published one, winget anchors intact
#    2. gate       - CI parity (release.yml's build steps on a clean clone, check-ci-parity.ps1),
#                    build.ps1 -Test -FailFast -HelpFreshness (the cheap checks and the in-app help
#                    freshness first, then the go tests), the full fdsec run, govulncheck and the
#                    operations run (every verb on small data, timed and checked) - BEFORE tagging.
#                    Each long step that passed is recorded with a fingerprint of its inputs
#                    (packaging\release-steps.ps1, temp\release-steps\<stamp>\); a rerun of the same
#                    stamp reuses a verdict whose inputs did not change and prints the list
#    3. commit     - write and commit packaging\release-binaries.sha256 - and nothing else - binding the tag to the gate (compiled binaries stay local-only in dist\bin\)
#    4. push       - push main, then create + push tag v<version>  <-- triggers CI
#    5. wait       - poll until the GitHub Release + all eight assets exist
#    6. winget     - sync winget/*.yaml (version, URL, SHA256, date), CHECK them, commit, push
#    7. submit     - wingetcreate submit -> PR to microsoft/winget-pkgs
#   7b. scoop      - bring bucket/filedo.json in the own Scoop bucket (SerZhyAle/scoop-bucket) to this
#                    release: SHA256 from the .sha256 file and GitHub's digest, one commit, read back
#                    (packaging\update-scoop-bucket.ps1)
#   7c. chocolatey - render + pack the Chocolatey package for this release (packaging\update-chocolatey-package.ps1);
#                    pushed to the community feed only with -ChocolateyPush (the owner's go per release)
#    8. store      - build the MSIX for Microsoft Store (upload stays manual), only from
#                    sources equal to the tag (HEAD = tag outside winget\, tree clean)
#    9. site       - write packaging\release-manifest.json from the published release,
#                    render the five landing pages, check external-docs, commit, push
#   10. checklist  - print what is done, what failed and why, and the manual step left
#
#  The release ledger (RELEASE-LEDGER 0.5, dev\releases\): the gate's build records itself as a release
#  build, and each channel step records its state through packaging\release-ledger.ps1 (GitHub and the
#  installer live at step 5, winget submitted at step 7, the MSIX pending at step 8); what is written after
#  the tag is committed apart as "Ledger: v<stamp>" before the site sync. The ledger never fails a release.
#
#  Usage (from the repo root):
#    .\release.ps1                 # full release with version = now (yyMMddHHmm)
#    .\release.ps1 -Version 2606271600
#    .\release.ps1 -DryRun         # do everything EXCEPT push tag / submit / Store - and record
#                                  # the gate's verdicts: prove early, release later on them
#    .\release.ps1                 # after a failure before the tag: without -Version it takes the
#                                  # newest untagged stamp whose gate record still matches the tree
#                                  # and reruns only the steps whose inputs changed
#    .\release.ps1 -Fresh          # ignore every recorded verdict: a new stamp, every step runs
#    .\release.ps1 -SkipStore      # skip the MSIX build (CLI + winget only)
#    .\release.ps1 -SkipWinget     # skip winget sync + submit
#    .\release.ps1 -SkipScoop      # skip the Scoop bucket update (step 7b)
#    .\release.ps1 -SkipOpsMount   # operations run without its mounted-disk tier (no UAC prompt)
#    .\release.ps1 -OpsRebaseline  # accept this operations run as the new baseline (an intended
#                                  # change of behaviour or speed that its comparison would fail)
#    .\release.ps1 -HelpProvenAt <commit>  # owner's word only: the in-app help was proven at that commit
#    .\release.ps1 -WingetInstallTest   # also install the synced manifest here, then uninstall
#    .\release.ps1 -Resume -Version 2606271600 [-SkipStore]
#                                  # the tag is already on origin: skip steps 1-4 and carry
#                                  # on from the wait (after a failed winget or Store step, a
#                                  # CI re-dispatch, or a wait that timed out)
#
#  The winget manifests are checked twice by packaging\check-winget-manifests.ps1: in the
#  preflight (frozen anchors, offline - still no tag) and in step 6 against the synced files
#  (schema, version, published hash - before the commit and the winget-pkgs PR).
#
#  A channel that fails after the tag (winget sync, submit, the MSIX) does not stop the
#  others; the checklist marks it [ ] with the reason, and the script exits 1 (REL-03).
#
#  Store identity: read from msix\identity.json (SZA.FileDO, reserved in Partner Center) or
#  passed here. There is no placeholder default: without a reserved identity the MSIX step
#  refuses and says so. The package is pinned to this release's stamp, so the exe inside
#  prints the tag's version.
#    .\release.ps1 -StoreIdentityName "..." [-StorePublisher "CN=..."] [-StorePublisherDisplayName "..."]
#
#  Store preflight (before the tag; not with -SkipStore or -Resume): one read-only look at the live
#  submission through the sza plugin's shared Store-Preflight.ps1 (WINDOWS-STORE 0.4 section D). A
#  refusal stops the release before the tag; an unavailable channel prints one manual line and the
#  release goes on. -StoreCredentialExpiry yyyy-MM-dd (the owner's expiry list) adds the expiry check.
#  Not tested there: rule 22, rule 23 (c), (e) and (f). Evidence: temp\evidence\store-preflight.log.
# ============================================================================
[CmdletBinding()]
param(
    [string]$Version,
    [switch]$DryRun,
    # The tag v<Version> is already on origin: skip preflight-to-push and continue from the
    # wait for the GitHub Release (REL-02). Needs -Version. Runs in its own clean copy of origin's main
    # (FILEDO-1570), so edits in this checkout do not stop it.
    [switch]$Resume,
    [switch]$SkipStore,
    [switch]$SkipWinget,
    # Leave the own Scoop bucket (SerZhyAle/scoop-bucket) at the release it carries (step 7b).
    [switch]$SkipScoop,
    # Push the Chocolatey package (step 7c) to the community feed - one-way and public, the owner's go only.
    [switch]$ChocolateyPush,
    # Leave the mounted-virtual-disk tier out of the operations run (it needs administrator rights).
    [switch]$SkipOpsMount,
    # Leave the FileDO Commander STAGING load and regression suite out of the pre-tag gate.
    [switch]$SkipCommanderStage,
    # The owner's word to release without the long checks: every package is built and the short checks run (docs,
    # help pages, notices, govulncheck, speed budget, engine session, stage coverage). CI parity, the help capture,
    # the go tests and GUI selftests, the full fdsec run, the operations run and the stage suite are left out.
    [switch]$QuickGate,
    # The operations run compares itself with the last passing runs (function and speed); this
    # accepts what it shows as the new baseline instead of failing on an intended change.
    [switch]$OpsRebaseline,
    # The owner's word that the in-app help was already compared with the build at this commit: the
    # capture is not repeated. Refused when anything but this script changed since that commit.
    [string]$HelpProvenAt,
    # Ignore the recorded verdicts of earlier runs (packaging\release-steps.ps1): every pre-tag step runs,
    # and without -Version the stamp is now, not the newest recorded one.
    [switch]$Fresh,
    [string]$StoreIdentityName,
    [string]$StorePublisher,
    [string]$StorePublisherDisplayName,
    # The credential's expiry date from the owner's list (yyyy-MM-dd). Without it the Store
    # preflight does not check the expiry.
    [string]$StoreCredentialExpiry,
    # Also install the synced manifest on this machine, run a portable shim and uninstall it
    # (packaging\check-winget-manifests.ps1 -Install). Off by default: it proves the zip layout
    # is real, but it writes into the operator's own profile.
    [switch]$WingetInstallTest,
    # How long to wait for the GitHub Release to appear after pushing the tag.
    [int]$WaitMinutes = 25
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
# StrictMode refuses to read an automatic variable no native command has set yet.
# Global, never script-scoped: a script-scoped copy would shadow every later exit code.
$global:LASTEXITCODE = 0
$root = $PSScriptRoot
$repo = "SerZhyAle/FileDO"
$script:inPreflight = $true
$storeFailure = $null
$wingetFailure = $null
$scoopFailure = $null
$chocolateyFailure = $null
$siteFailure = $null
if ($Resume -and -not $Version) {
    Write-Host "release-preflight: COULD NOT VERIFY (-Resume needs -Version <stamp> - the tag it resumes)" -ForegroundColor Yellow
    exit 2
}
$versionGiven = [bool]$Version
if (-not $Version) { $Version = Get-Date -Format "yyMMddHHmm" }

# The eight assets release.yml publishes. The site and winget read the first six by these names; the last two are
# the separate service installer, which releases up to 2612260100 do not carry (-Resume of one must not wait for it).
function Get-AssetNames([string]$v) {
    "FileDO-$v-setup.exe", "FileDO-$v-setup.exe.sha256"
    "FileDO-$v-windows-x64.zip", "FileDO-$v-windows-x64.zip.sha256"
    "FileDO-$v-windows-x64.msi", "FileDO-$v-windows-x64.msi.sha256"
    if ($v -gt '2612260100') { "FileDOServ-$v-x64.msi", "FileDOServ-$v-x64.msi.sha256" }
}
$assetNames = Get-AssetNames $Version

function Fail([string]$msg, [int]$code = 1) {
    $subject = if ($script:inPreflight) { "release-preflight $Version" } else { "release $Version" }
    if ($code -eq 2) {
        Write-Host "${subject}: COULD NOT VERIFY ($msg)" -ForegroundColor Yellow
    } else {
        Write-Host "${subject}: FAIL ($msg)" -ForegroundColor Red
    }
    exit $code
}
function Step($n)   { Write-Host ""; Write-Host "== $n ==" -ForegroundColor Cyan }

# REL-16: every native command goes through one of these two, so no exit code is left
# unread. Invoke-Checked stops the release on a non-zero exit; Invoke-Native hands the code
# back to a caller that records the failure and carries on (the post-tag channels).
function Invoke-Checked([string]$Label, [scriptblock]$Block, [int]$FailCode = 1) {
    $nativeOut = & $Block
    if ($LASTEXITCODE -ne 0) {
        if ($nativeOut) { Write-Host ($nativeOut | Out-String) }
        Fail "$Label failed (exit $LASTEXITCODE)." $FailCode
    }
    # No output is no output: emitting $null would make @(...) a one-element array.
    if ($null -ne $nativeOut) { $nativeOut }
}
function Invoke-Native([scriptblock]$Block) {
    & $Block | Out-Host
    return $LASTEXITCODE
}

# RELEASE-LEDGER 0.1 (RELEASE_AND_DISTRIBUTION section 10): each channel step is recorded in docs\releases\history.jsonl
# through packaging\release-ledger.ps1, at the moment it happens. The ledger never fails a release: a non-zero exit
# or a throw is one yellow line, and the exit code the caller read before is left as it was.
function Write-Ledger([string[]]$LedgerArgs) {
    $savedExit = if (Test-Path variable:global:LASTEXITCODE) { $global:LASTEXITCODE } else { 0 }
    try {
        $ledgerOut = @(& pwsh -NoProfile -File (Join-Path $root 'packaging\release-ledger.ps1') @LedgerArgs 2>&1)
        if ($LASTEXITCODE -eq 0) { Write-Host "  ledger  : $($ledgerOut | Select-Object -Last 1)" }
        else { Write-Host "  ledger  : not recorded (exit $LASTEXITCODE): $($ledgerOut | Select-Object -Last 1)" -ForegroundColor Yellow }
    } catch {
        Write-Host "  ledger  : not recorded ($($_.Exception.Message))" -ForegroundColor Yellow
    } finally {
        $global:LASTEXITCODE = $savedExit
    }
}
# REL-05: a stamp is a real date, not ten digits - month 13 must not become a tag.
function Get-StampDate([string]$stamp) {
    if ($stamp -notmatch '^\d{10}$') { return $null }
    try { return [datetime]::ParseExact($stamp, 'yyMMddHHmm', [Globalization.CultureInfo]::InvariantCulture) }
    catch { return $null }
}

# PKG-01: the MSI ProductVersion derived from a stamp - yy . M . ((d-1)*1440 + H*60 + m), the
# same arithmetic as build.ps1's Get-InstallerVersion and release.yml's "Resolve version".
function Get-InstallerVersion([datetime]$when) {
    [version]("{0}.{1}.{2}" -f ($when.Year % 100), $when.Month, (($when.Day - 1) * 1440 + $when.Hour * 60 + $when.Minute))
}

. (Join-Path $PSScriptRoot 'scripts\filedo-cli.ps1')

# Shared sza plugin tool lookup: prefers $env:CLAUDE_PLUGIN_ROOT, then the newest cached sza
# plugin copy under ~/.claude/plugins/cache. $null when none is installed.
function Get-SzaPluginTool([string]$relativePath) {
    if ($env:CLAUDE_PLUGIN_ROOT) {
        $inEnv = Join-Path $env:CLAUDE_PLUGIN_ROOT $relativePath
        if (Test-FileDoPath -Path $inEnv) { return $inEnv }
    }
    $cache = Join-Path $env:USERPROFILE '.claude\plugins\cache\sza-unified-rules\sza'
    $newest = @(if (Test-FileDoPath -Path $cache) { Get-FileDoListing -Path $cache -Type dir }) |
        ForEach-Object { [IO.DirectoryInfo]$_ } |
        Where-Object { $_.Name -match '^\d+(\.\d+)+$' } |
        Sort-Object { [version]$_.Name } | Select-Object -Last 1
    if (-not $newest) { return $null }
    $found = Join-Path $newest.FullName $relativePath
    if (Test-FileDoPath -Path $found) { return $found }
    return $null
}

# Store preflight: the sza plugin's shared read-only check (WINDOWS-STORE 0.4 section D). This finds
# the newest installed copy and does not duplicate the check. $null when none is installed.
function Get-StorePreflightScript {
    return (Get-SzaPluginTool 'tools\Store-Preflight.ps1')
}

# Contract catch-up preflight (CONTRACTS section 6 item 6): first step of every release (when not
# -Resume). Fails closed (exit 2) when the sza plugin contract tools or catalog are unreachable, and
# blocks (exit 1) when any row of the repository key `filedo` (REGISTRY section 2: the Product cell starts
# with the key, a surface in parentheses) is behind, pending, unparsed, ahead, partial without an active
# Section 3 dated reason/migration row, or flagged with a FileDO error by check-contracts.ps1.
function Invoke-ContractCatchupPreflight {
    $lagTool = Get-SzaPluginTool 'tools\contract-lag.ps1'
    $checkTool = Get-SzaPluginTool 'tools\check-contracts.ps1'
    if (-not $lagTool -or -not $checkTool) {
        Fail "contract catch-up preflight could not find tools\contract-lag.ps1 or tools\check-contracts.ps1 in the installed sza plugin - nothing tagged." 2
    }
    $lagArgs = @('-NoProfile', '-File', $lagTool, '-Product', 'filedo', '-Json')
    if ($env:SZA_CONTRACTS_ROOT) { $lagArgs += @('-CatalogRoot', $env:SZA_CONTRACTS_ROOT) }
    $lagRaw = (& pwsh @lagArgs 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0) {
        Fail "contract-lag preflight could not read FileDO rows (exit $LASTEXITCODE): $lagRaw" 2
    }
    try { $lag = $lagRaw | ConvertFrom-Json } catch {
        Fail "contract-lag preflight returned invalid JSON: $($_.Exception.Message)" 2
    }
    $catalogPath = [string]$lag.catalog
    if (-not $catalogPath -or -not (Test-FileDoPath -Path (Join-Path $catalogPath '_meta\REGISTRY.md'))) {
        Fail "contract catch-up preflight could not reach the catalog registry from '$catalogPath' - nothing tagged." 2
    }
    $regLines = Get-Content -LiteralPath (Join-Path $catalogPath '_meta\REGISTRY.md')
    $sec3Idx = ($regLines | Select-String -Pattern '^##\s+3\.\s+' | Select-Object -First 1).LineNumber
    if (-not $sec3Idx) { $sec3Idx = 900 }
    # A Section 3 row is ours when its Product cell starts with the key, matched case-sensitively as
    # contract-lag.ps1 matches it, so another product's row that only mentions FileDO in its text is not.
    $activeSec3 = @($regLines | Select-Object -Skip ($sec3Idx - 1) | Where-Object {
        $cells = $_ -split '\|'
        $_ -match '^\|' -and $cells.Count -gt 2 -and $cells[2].Trim() -cmatch '^filedo(\s|\(|$)' -and
            $_ -notmatch '\|\s*closed\s*\|\s*$' -and $_ -notmatch '\|\s*closed\s*$'
    })
    $badLag = @()
    foreach ($r in @($lag.rows)) {
        if ($r.state -in @('behind', 'pending', 'unparsed', 'ahead')) {
            $badLag += "$($r.contract) ($($r.product)): $($r.state) (synced $($r.synced) vs current $($r.current))"
        } elseif ([string]$r.verified -eq 'pending') {
            $badLag += "$($r.contract) ($($r.product)): verified=pending"
        } elseif ($r.state -eq 'partial') {
            $cPattern = "\b$([regex]::Escape([string]$r.contract))\b"
            if (-not ($activeSec3 | Where-Object { $_ -match $cPattern })) {
                $badLag += "$($r.contract) ($($r.product)): partial without an active dated reason in REGISTRY section 3"
            }
        }
    }
    $checkOut = @(& pwsh -NoProfile -File $checkTool -CatalogRoot $catalogPath 2>&1)
    $filedoErrors = @($checkOut | Where-Object { "$_" -match '^\s*error\b' -and "$_" -match '\bFileDO\b' } | ForEach-Object { "$_" })
    if ($badLag.Count -gt 0 -or $filedoErrors.Count -gt 0) {
        $reasons = @($badLag) + @($filedoErrors)
        $reasons | ForEach-Object { Write-Host "    $_" -ForegroundColor Red }
        Fail "contract catch-up preflight blocked the release ($($reasons.Count) FileDO row issue(s); sync against the catalog first) - nothing tagged." 1
    }
    Write-Host "  contracts: PASS ($($lag.rows.Count) FileDO rows; current $($lag.counts.current), partial $($lag.counts.partial) with dated reasons, 0 behind/pending/unparsed/errors)"

    # PRODUCT-IDENTITY 0.4 section 6 rung 2 / rule 10 (FILEDO-0243): -Release turns a rendition row whose
    # renderedFrom differs from master.sha256 (such as the 21 Store logo files before assets\make-product-icons.ps1
    # -StoreLogos runs) from a between-releases NOTE into a pre-flight finding, stopping the release before the tag.
    $identityChecker = Join-Path $catalogPath 'product-identity\reference\Test-ProductIdentity.ps1'
    if (-not (Test-FileDoPath -Path $identityChecker -PathType Leaf)) {
        Fail "product-identity preflight could not find '$identityChecker' in the catalog - nothing tagged." 2
    }
    $identityOut = @(& pwsh -NoProfile -File $identityChecker -RepoRoot $root -Release 2>&1)
    $identityCode = $LASTEXITCODE
    if ($identityCode -ne 0) {
        $identityOut | ForEach-Object { Write-Host "    $_" -ForegroundColor $(if ($identityCode -eq 2) { 'Yellow' } else { 'Red' }) }
        Fail "product-identity preflight (-Release) did not pass (run assets\make-product-icons.ps1 -StoreLogos if Store logos are rendered from an earlier master) - nothing tagged." $(if ($identityCode -eq 2) { 2 } else { 1 })
    }
    Write-Host "  identity : $(($identityOut | Select-Object -Last 1))"
}

# The four-part MSIX version build-msix.ps1 stamps for a release stamp (its storeVer): yy.MMdd.HHmm.0.
function Get-StoreVersion([datetime]$when) {
    "{0}.{1}.{2}.0" -f ($when.Year % 100), ($when.Month * 100 + $when.Day), ($when.Hour * 100 + $when.Minute)
}

# Get-MsiProductVersion: the ProductVersion a published MSI really carries, read from its Property
# table. Read, not derived: the tags before PKG-01 used another mapping, and the arithmetic is exactly
# what this comparison must not have to trust. It lives in the one helper build.ps1 also uses to read
# the version back from the MSI and the setup EXE it builds (PACKAGE-VERSIONING P5 / W4); the file
# holds functions only, so dot-sourcing it runs nothing.
. (Join-Path $PSScriptRoot 'packaging\wix\installer-version.ps1')

# FILEDO-0375: the records of the pre-tag steps that passed (functions only, like the file above).
. (Join-Path $PSScriptRoot 'packaging\release-steps.ps1')
function Get-StepFingerprint([string[]]$Include, [string[]]$Exclude, [System.Collections.IDictionary]$Extra) {
    try { Get-ReleaseTreeFingerprint $root $Include $Exclude $Extra }
    catch { Fail "could not fingerprint the inputs of a release step: $($_.Exception.Message)" 2 }
}

# Git status lines for anything outside the given allowed paths (a top-level folder or an exact
# repo-relative file path). Untracked files count: an unignored *.pfx at the root is exactly what
# must never reach a public commit (REL-01).
function Get-DirtyOutside([string[]]$allowed) {
    $lines = @(Invoke-Checked 'git status' { git status --porcelain --untracked-files=all } 2)
    @($lines | Where-Object {
        $path = $_.Substring(3).Trim('"')
        if ($path -match ' -> (.+)$') { $path = $Matches[1].Trim('"') }
        $inside = $false
        foreach ($a in $allowed) {
            if ($path.Equals($a, [StringComparison]::OrdinalIgnoreCase) -or $path.StartsWith("$a/", [StringComparison]::OrdinalIgnoreCase)) { $inside = $true }
        }
        -not $inside
    })
}

# T3-F2: $null when the sources here equal the tag's - HEAD's tree equals the tag's outside
# winget\, docs\releases\, and dev\releases\ (the manifests and the release
# ledger) and nothing is changed or untracked outside them - otherwise the reason. Never exits: the Store step records it and carries on
# (REL-03). msix\build-msix.ps1 holds the same rule for a hand run with -Stamp.
function Get-TagSourceDrift([string]$tagName) {
    $null = git rev-parse -q --verify "refs/tags/$tagName^{commit}" 2>$null
    if ($LASTEXITCODE -ne 0) { return "$tagName is not a local tag (git fetch origin refs/tags/${tagName}:refs/tags/${tagName})" }
    git diff --quiet $tagName HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases'
    $diffCode = $LASTEXITCODE
    if ($diffCode -eq 1) { return "HEAD's sources differ from $tagName outside winget\, docs\releases\, and dev\releases\ (git diff --stat $tagName HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases') - the Store package must be built from the tagged sources" }
    if ($diffCode -ne 0) { return "could not compare HEAD with $tagName (git diff exit $diffCode)" }
    $status = @(git status --porcelain --untracked-files=all -- . ':!winget' ':!docs/releases' ':!dev/releases')
    if ($LASTEXITCODE -ne 0) { return "git status failed (exit $LASTEXITCODE)" }
    if ($status.Count) { return "the working tree has $($status.Count) change(s) outside winget\, docs\releases\, and dev\releases\ - the Store package must be built from the tagged sources" }
    return $null
}

# ---------------------------------------------------------------------------
# FILEDO-1570: -Resume runs in its own clean copy of origin's main (packaging\release-resume-copy.ps1),
# so another session's edits in this checkout never stop a release whose tag is already public. The copy
# runs this script again with FILEDO_RELEASE_MAIN_ROOT set; the ledger is written here through it.
# ---------------------------------------------------------------------------
if ($Resume -and -not $env:FILEDO_RELEASE_MAIN_ROOT) {
    if (-not (Get-StampDate $Version)) { Fail "Version must be a real yyMMddHHmm date (10 digits); got '$Version'." }
    . (Join-Path $PSScriptRoot 'packaging\release-resume-copy.ps1')
    try { $copy = New-ReleaseResumeCopy -MainRoot $root -Stamp $Version }
    catch { Fail "could not prepare the clean copy for -Resume: $($_.Exception.Message)" 2 }
    Write-Host "  resume  : running in a clean copy of origin's main: $copy" -ForegroundColor DarkCyan
    $childArgs = @('-NoProfile', '-File', (Join-Path $copy 'release.ps1'))
    foreach ($p in $PSBoundParameters.GetEnumerator()) {
        if ($p.Value -is [System.Management.Automation.SwitchParameter]) {
            if ($p.Value.IsPresent) { $childArgs += "-$($p.Key)" }
        } else {
            $childArgs += @("-$($p.Key)", [string]$p.Value)
        }
    }
    $childCode = 2
    $env:FILEDO_RELEASE_MAIN_ROOT = $root
    try {
        & pwsh @childArgs
        $childCode = $LASTEXITCODE
    } finally {
        Remove-Item Env:FILEDO_RELEASE_MAIN_ROOT -ErrorAction SilentlyContinue
        Complete-ReleaseResumeCopy -MainRoot $root -Copy $copy -Passed:($childCode -eq 0)
    }
    Write-Host "  resume  : this checkout was not touched and may be behind origin/main (git pull --ff-only)."
    exit $childCode
}

# ---------------------------------------------------------------------------
# 1. Preflight
# ---------------------------------------------------------------------------
Step "1/10 Preflight$(if ($Resume) { ' (-Resume)' })"

if (-not $Resume) {
    Invoke-ContractCatchupPreflight
}

foreach ($t in @('git','gh','go')) {
    if (-not (Get-Command $t -ErrorAction SilentlyContinue)) { Fail "$t not found on PATH." 2 }
}
if (-not $SkipWinget -and -not (Get-Command wingetcreate -ErrorAction SilentlyContinue)) {
    Fail "wingetcreate not found. Install: winget install Microsoft.WingetCreate (or use -SkipWinget)." 2
}
if (-not $Resume -and -not (Get-Command govulncheck -ErrorAction SilentlyContinue)) {
    Fail "govulncheck not found. Install: go install golang.org/x/vuln/cmd/govulncheck@v1.8.0" 2
}

function Test-InteractiveDesktop {
    if (-not [Environment]::UserInteractive) { return $false }
    try { return ((Get-FileDoSessionId) -ne 0) }
    catch { return $false }
}

if (-not $Resume -and -not (Test-InteractiveDesktop)) {
    Fail "an interactive desktop session is required for the pre-release in-app help freshness check (packaging\check-help.ps1 -Exe). Nothing tagged." 2
}

gh auth status 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "GitHub CLI is not authenticated. Run: gh auth login" 2 }

Push-Location $root
try {
    # Read by its output: a detached HEAD exits 1 and prints nothing, which is "not main" too.
    $branch = (git symbolic-ref --short -q HEAD)
    if ($branch -ne 'main') { Fail "Releases must be cut from 'main' (you are on '$branch')." }


    # REL-01: the tree is clean. The only thing a release commits before the tag is
    # packaging/release-binaries.sha256 (the SHA-256 manifest of the binaries the gate
    # rebuilds; the binaries themselves stay local-only via .gitignore), so an uncommitted source
    # edit or an unignored file - a signing key at the root, a runtime list, an edited .bat -
    # stops the release here instead of riding into the public "Build v<version>" commit. -Resume
    # commits only winget\, which a failed step 6 may have left rewritten. dev\releases\ (the
    # release ledger) is local-only and gitignored per RELEASE-LEDGER 0.5, so local writes there
    # do not pollute git status or commits.
    $manifestRel = 'packaging/release-binaries.sha256'
    $allowedDirty = if ($Resume) { @('winget') } else { @($manifestRel) }
    $dirty = @(Get-DirtyOutside $allowedDirty)
    if ($dirty.Count) {
        $dirty | ForEach-Object { Write-Host "    $_" -ForegroundColor Red }
        Fail "the working tree has $($dirty.Count) change(s) outside $($allowedDirty -join ', ') - commit, stash or ignore them first. Nothing tagged."
    }

    # FILEDO-0375: the tools a gate verdict depends on and the gate's fingerprint for a stamp - here, after
    # the clean-tree check, because a fingerprint reads the index as the disk. Without -Version (and -Fresh)
    # the newest untagged stamp whose gate record still matches the tree is taken again, so a rerun after a
    # failure reuses what passed instead of minting a stamp that every binary would have to carry anew.
    if (-not $Resume) {
        $goVersion = (& go env GOVERSION 2>$null | Out-String).Trim()
        $dotnetVersion = if (Get-Command dotnet -ErrorAction SilentlyContinue) { (& dotnet --version 2>$null | Out-String).Trim() } else { 'none' }
        $wixVersion = if (Get-Command wix -ErrorAction SilentlyContinue) { (& wix --version 2>$null | Out-String).Trim() } else { 'none' }
        $global:LASTEXITCODE = 0
        $toolKey = "go=$goVersion; dotnet=$dotnetVersion; wix=$wixVersion"
        $gateFingerprint = { param($v) Get-StepFingerprint @('.') $script:ReleaseGateExcludes ([ordered]@{ step = 'gate'; version = $v; tools = $toolKey }) }
        if (-not $versionGiven -and -not $Fresh) {
            $proven = Find-ProvenReleaseVersion $root $gateFingerprint
            if ($proven) {
                $Version = $proven
                $assetNames = Get-AssetNames $Version
                Write-Host "  reuse   : stamp $Version - an earlier run passed its gate on these same inputs (temp\release-steps\$Version; -Fresh starts anew)" -ForegroundColor DarkCyan
            }
        }
    }

    # Version + tag. REL-05: ten digits AND a real yyMMddHHmm date.
    $stampDate = Get-StampDate $Version
    if (-not $stampDate) { Fail "Version must be a real yyMMddHHmm date (10 digits); got '$Version'." }
    $tag = "v$Version"

    Write-Host "  repo    : $repo"
    Write-Host "  branch  : $branch"
    Write-Host "  version : $Version   (MSI $(Get-InstallerVersion $stampDate))"
    Write-Host "  tag     : $tag"
    if (-not $SkipStore -and -not $StoreIdentityName -and -not (Test-FileDoPath -Path (Join-Path $root 'msix\identity.json'))) {
        Write-Host "  Store   : no reserved identity (msix\identity.json is missing, no -StoreIdentityName) - step 8 will not build the MSIX." -ForegroundColor Yellow
        Write-Host "            Restore msix\identity.json (SZA.FileDO), or pass -SkipStore." -ForegroundColor Yellow
    }
    if ($DryRun) { Write-Host "  MODE    : DRY RUN (no tag push, no submit, no Store upload)" -ForegroundColor Yellow }

    if ($Resume) {
        # REL-02: resuming is only honest when the tag really is public - otherwise the
        # release never started and there is nothing to resume.
        $remoteTag = Invoke-Checked 'git ls-remote' { git ls-remote --tags origin "refs/tags/$tag" } 2
        if (-not $remoteTag) { Fail "$tag is not on origin, so there is no release to resume. Run without -Resume." }
        # T3-F2: step 8 compares HEAD's sources with the tag, so the tag must be here, and be
        # origin's. Without --force a local tag that points elsewhere makes this fail.
        Invoke-Checked "git fetch $tag" { git fetch --quiet origin "refs/tags/${tag}:refs/tags/${tag}" } 2 | Out-Null
        Write-Host "  resume  : $tag is on origin - steps 2-4 are skipped." -ForegroundColor Yellow
    } else {
        Invoke-Checked 'git fetch --tags' { git fetch --tags --quiet } 2 | Out-Null
        $existing = Invoke-Checked 'git tag --list' { git tag --list $tag } 2
        if ($existing) { Fail "Tag $tag already exists. Pick a new version, or resume it with -Resume -Version $Version." }

        # REL-05: newer than every stamp tag. A typo, a wrong clock or a DST fall-back that
        # goes backwards would otherwise tag a release that downgrades winget, the MSIX and
        # the setup EXE.
        $stampTags = @(Invoke-Checked 'git tag --list' { git tag --list 'v*' } 2 | Where-Object { $_ -match '^v\d{10}$' } | Sort-Object)
        if ($stampTags.Count) {
            $highest = $stampTags[-1]
            if ([long]$Version -le [long]$highest.Substring(1)) {
                Fail "$tag is not newer than the highest release tag $highest - a release must never go backwards."
            }
            Write-Host "  newest  : $highest (this one is newer)"
        }

        # PKG-01: the MSI must upgrade over the last one published. Windows Installer compares
        # three fields, so the new triple has to be greater than the ProductVersion the latest
        # release's MSI actually carries - read from that MSI, not recomputed.
        $latestTag = (& gh release view --repo $repo --json tagName --jq .tagName 2>&1 | Out-String).Trim()
        $latestCode = $LASTEXITCODE
        if ($latestCode -ne 0 -and $latestTag -match 'release not found|HTTP 404') {
            Write-Host "  MSI     : no published release yet - nothing to upgrade over."
        } elseif ($latestCode -ne 0) {
            Fail "could not read the latest GitHub release to compare MSI versions: $latestTag" 2
        } else {
            $msiDir = Join-Path ([IO.Path]::GetTempPath()) "filedo-rel-msi-$Version"
            New-FileDoDirectory -Path $msiDir
            try {
                Invoke-Checked "gh release download $latestTag" { gh release download $latestTag --repo $repo --pattern '*-windows-x64.msi' --dir $msiDir --clobber } 2 | Out-Null
                $lastMsi = @(Get-FileDoListing -Path $msiDir -Name '*-windows-x64.msi' | ForEach-Object { [IO.FileInfo]$_ })
                if ($lastMsi.Count -ne 1) { Fail "the $latestTag release carries $($lastMsi.Count) '*-windows-x64.msi' assets, expected 1." 2 }
                try { $lastVersion = Get-MsiProductVersion $lastMsi[0].FullName } catch { Fail "could not read the ProductVersion of $($lastMsi[0].Name): $($_.Exception.Message)" 2 }
                $lastTriple = [version]("{0}.{1}.{2}" -f $lastVersion.Major, $lastVersion.Minor, [Math]::Max(0, $lastVersion.Build))
                $newTriple = Get-InstallerVersion $stampDate
                if ($newTriple -le $lastTriple) {
                    Fail "the MSI version $newTriple is not greater than $lastTriple, which $latestTag's MSI carries ($lastVersion) - Windows Installer would not upgrade it."
                }
                Write-Host "  MSI     : $newTriple > $lastTriple ($latestTag, $lastVersion) - upgrades"
            } finally {
                Remove-FileDoItem -Path $msiDir -Permanent -IgnoreErrors
            }
        }
    }

    # Store preflight (WINDOWS-STORE 0.4 section D): one read-only look at the live submission before the
    # tag. Refused (exit 1) stops the release here with nothing tagged. Channel unavailable (exit 2) prints
    # one manual line and the release goes on (rule 21). Not tested here: rule 22, rule 23 (c), (e), (f).
    if (-not $SkipStore -and -not $Resume) {
        $storeVer = Get-StoreVersion $stampDate
        $storeIdentityFile = Join-Path $root 'msix\identity.json'
        $storeScript = Get-StorePreflightScript
        $storeRecord = [ordered]@{ release = $Version; packageVersion = $storeVer; listingPath = 'csv' }
        if ($storeScript) {
            $storeArgs = @('-NoProfile', '-File', $storeScript, '-ProductName', 'FileDO', '-PackageVersion', $storeVer,
                '-IdentityFile', $storeIdentityFile, '-Json')
            if ($StoreCredentialExpiry) { $storeArgs += @('-CredentialExpiry', $StoreCredentialExpiry) }
            $storeOut = @(& pwsh @storeArgs)
            $storeCode = $LASTEXITCODE
            $storeJson = @($storeOut | Where-Object { $_ -match '^\{' }) | Select-Object -Last 1
            if (-not $storeJson) { Fail "the Store preflight printed no evidence (exit $storeCode) - nothing tagged." 1 }
            if (Test-FileDoPath -Path $storeIdentityFile) {
                $storeIdentity = Get-Content -LiteralPath $storeIdentityFile -Raw | ConvertFrom-Json
                if ($storeIdentity.PSObject.Properties['StoreId']) { $storeRecord['storeId'] = [string]$storeIdentity.StoreId }
            }
            foreach ($p in ($storeJson | ConvertFrom-Json).PSObject.Properties) { $storeRecord[$p.Name] = $p.Value }
        } else {
            $storeCode = 2
            $storeRecord['mode'] = 'manual'
            $storeRecord['reason'] = 'the shared Store preflight is not installed'
        }
        $storeLogDir = Join-Path $root 'temp\evidence'
        New-FileDoDirectory -Path $storeLogDir
        Add-FileDoLine -Path (Join-Path $storeLogDir 'store-preflight.log') -Text (ConvertTo-Json $storeRecord -Compress)
        if ($storeCode -eq 2) {
            Write-Host "  Store   : manual - the Store channel is unavailable; the Store step is yours (temp\evidence\store-preflight.log). The release goes on." -ForegroundColor Yellow
        } elseif ($storeCode -ne 0) {
            Fail "the Store preflight refused this run ($($storeRecord['refusal'])) - nothing tagged. Evidence: temp\evidence\store-preflight.log" 1
        } else {
            Write-Host "  Store   : preflight passed (submission $($storeRecord['submission']), pricing $($storeRecord['pricing']))."
        }
    }

    # The frozen anchors of the winget manifests, read before anything irreversible happens.
    # Step 6 re-runs these against the SYNCED manifests, but a broken PackageIdentifier or a
    # renamed PortableCommandAlias is already broken here, and here there is still no tag.
    # Offline and version-free on purpose: winget\ still carries the previous release.
    if (-not $SkipWinget -and -not $Resume) {
        & "$root\packaging\check-winget-manifests.ps1" -NoNetwork
        $manifestCode = $LASTEXITCODE
        if ($manifestCode -ne 0) { Fail "winget manifest checks did not pass on the current winget\ - nothing tagged." $manifestCode }
    }

    if ($Resume) {
        Write-Host "release-preflight ${Version}: PASS (resume)" -ForegroundColor Green
        $script:inPreflight = $false
        Step "2-4/10 Gate, commit, push"
        Write-Host "  skipped (-Resume: $tag is already on origin)."
    } else {
    # -----------------------------------------------------------------------
    # 2. Build + test gate (fail BEFORE we tag anything)
    # -----------------------------------------------------------------------
    Step "2/10 Build + test gate"
    # FILEDO-0375: every long step below is recorded when it passes (packaging\release-steps.ps1) with a
    # fingerprint of what it judges - the tracked files it reads, the stamp, the tools, the binaries. A rerun
    # of the same stamp reuses a verdict whose inputs did not change and says so; -Fresh runs everything.
    # The cheap checks are never reused: build.ps1 runs them on every pass (with -ChecksOnly when the long
    # steps of the gate are reused), and runs them before its long steps (-FailFast).
    # Order: CI parity first (about 1.5 min, it catches what only the tagged run would see), then the gate
    # (build, cheap checks, help freshness, go tests, GUI selftest, installer), then the full fdsec run,
    # govulncheck and the operations run.
    $binDir = Join-Path $root 'dist\bin'
    $reusedSteps = [System.Collections.Generic.List[string]]::new()
    function Get-ReusedStep([string]$StepName, [string]$Fingerprint) {
        if ($Fresh) { return $null }
        Read-ReleaseStep $root $Version $StepName $Fingerprint
    }
    function Show-ReusedStep([string]$StepName, $Record) {
        $head = [string]$Record.head
        $line = "{0,-15} passed {1} at {2} (temp\release-steps\{3}\{0}.json)" -f $StepName, $Record.passedAt, $head.Substring(0, [Math]::Min(7, $head.Length)), $Version
        Write-Host "  reused  : $line" -ForegroundColor DarkCyan
        $script:reusedSteps.Add($line)
    }
    function Get-HelpFingerprint($Bins) {
        try { Get-HelpStepFingerprint $root $Version $Bins }
        catch { Fail "could not fingerprint the inputs of a release step: $($_.Exception.Message)" 2 }
    }

    # -- CI parity: release.yml's build and packaging steps on a clean clone of HEAD (the commit to be tagged).
    $ciFp = Get-StepFingerprint @('.') $script:ReleaseGateExcludes ([ordered]@{ step = 'ci-parity'; version = $Version; tools = $toolKey })
    $ciRec = Get-ReusedStep 'ci-parity' $ciFp
    if ($QuickGate) {
        $SkipCommanderStage = $true
        Write-Host "  QUICK GATE (-QuickGate, the owner's word). NOT RUN: CI parity, help capture, go tests, GUI and Commander selftests, full fdsec run, operations run, stage suite." -ForegroundColor Yellow
    } elseif ($ciRec) {
        Show-ReusedStep 'ci-parity' $ciRec
    } else {
        Write-Host "CI parity (packaging\check-ci-parity.ps1: release.yml's build steps on a clean clone) ..."
        & pwsh -NoProfile -File "$root\packaging\check-ci-parity.ps1" -Version $Version
        $ciCode = $LASTEXITCODE
        if ($ciCode -ne 0) { Fail "CI parity did not pass: the tagged run would stop the same way (log: temp\evidence\ci-parity-$Version-*.log). Nothing tagged." $ciCode }
        Save-ReleaseStep $root $Version 'ci-parity' $ciFp
    }

    # -- The gate. build.ps1 builds the installer on any plain run; -Msi is what makes a
    # missing WiX exit 2 instead of a printed skip. For a release that
    # distinction matters: the installer is what most users actually get, and a
    # wxs that does not compile must surface here and not inside the tagged CI
    # run, after the one irreversible step. On a machine with no WiX the gate
    # still runs - the workflow builds the real artifacts on the runner.
    # The ledger records this build as a release build (build.ps1 reads FILEDO_BUILD_KIND).
    # A reused gate still needs the very binaries it judged: dist\bin is hashed again, and anything that
    # rebuilt them since (another build.ps1 run) makes this run build and test again.
    $wixPresent = [bool](Get-Command wix -ErrorAction SilentlyContinue)
    $gateFp = & $gateFingerprint $Version
    $gateRec = Get-ReusedStep 'gate' $gateFp
    $binsNow = Get-ReleaseBinHashes $binDir
    if ($gateRec -and -not (Test-ReleaseBinsMatch $gateRec.outputs $binsNow)) {
        Write-Host "  gate    : an earlier pass of these inputs is recorded, but dist\bin was rebuilt since - building again" -ForegroundColor Yellow
        $gateRec = $null
    }
    # ReleaseDocs: documentation debt refuses the release (FILEDO-0988), a reused gate included.
    $gateArgs = @{ Test = $true; FailFast = $true; Version = $Version; ReleaseDocs = $true }
    $helpRan = $true
    if ($gateRec) {
        Show-ReusedStep 'gate' $gateRec
        $gateArgs['ChecksOnly'] = $true
        $helpRec = Get-ReusedStep 'help-freshness' (Get-HelpFingerprint $binsNow)
        if ($helpRec) { Show-ReusedStep 'help-freshness' $helpRec; $helpRan = $false } else { $gateArgs['HelpFreshness'] = $true }
    } else {
        $gateArgs['HelpFreshness'] = $true
        if ($wixPresent) { $gateArgs['Msi'] = $true }
    }
    if ($QuickGate) {
        # build and package here, then only the cheap checks of the gate on what was built
        $env:FILEDO_BUILD_KIND = 'release'
        & "$root\build.ps1" -Version $Version -Msi:$wixPresent
        $quickCode = $LASTEXITCODE
        Remove-Item Env:FILEDO_BUILD_KIND -ErrorAction SilentlyContinue
        if ($quickCode -ne 0) { Fail "build.ps1 -Version $Version did not build every package. Nothing tagged." $quickCode }
        $gateArgs = @{ Test = $true; FailFast = $true; Version = $Version; ReleaseDocs = $true; ChecksOnly = $true }
        $helpRan = $false
    }
    if ($HelpProvenAt -and $helpRan) {
        $since = @(git diff --name-only $HelpProvenAt HEAD)
        if ($LASTEXITCODE -ne 0) { Fail "-HelpProvenAt ${HelpProvenAt}: no such commit. Nothing tagged." 2 }
        $other = @($since | Where-Object { $_ -ne 'release.ps1' })
        if ($other.Count) { Fail "-HelpProvenAt ${HelpProvenAt}: changed since then: $($other -join ', '). Nothing tagged." }
        $gateArgs.Remove('HelpFreshness')
        $helpRan = $false
        Write-Host "  help    : capture NOT repeated on the owner's word, proven at $HelpProvenAt (only release.ps1 changed since)" -ForegroundColor Yellow
    }
    if ($gateArgs.ContainsKey('HelpFreshness')) {
        # FILEDO-1773: record help-freshness as soon as step 1i passes (before Go tests, GUI selftest
        # and MSI run), and reuse it on a rerun for the same inputs unless -Fresh is set.
        $gateArgs['RecordHelpFreshness'] = $true
        if (-not $Fresh) { $gateArgs['ReuseHelpFreshness'] = $true }
    }
    if ($helpRan -and -not (Test-InteractiveDesktop)) {
        Fail "in-app help freshness check (packaging\check-help.ps1 -Exe) requires an interactive desktop session. Nothing tagged." 2
    }
    $env:FILEDO_BUILD_KIND = 'release'
    & "$root\build.ps1" @gateArgs
    $gateCode = $LASTEXITCODE
    Remove-Item Env:FILEDO_BUILD_KIND -ErrorAction SilentlyContinue
    $gateLine = 'build.ps1 ' + (@($gateArgs.Keys | Sort-Object | ForEach-Object { if ($_ -eq 'Version') { "-Version $Version" } else { "-$_" } }) -join ' ')
    if ($gateCode -ne 0) { Fail "$gateLine did not pass. Nothing tagged." $gateCode }
    if (-not $gateRec -and -not $wixPresent) {
        Write-Host "  note: WiX is not installed here, so the MSI was not built locally." -ForegroundColor Yellow
        Write-Host "        dotnet tool install --global wix --version 5.0.2" -ForegroundColor Yellow
    }
    $binsNow = Get-ReleaseBinHashes $binDir
    if (-not $gateRec -and -not $QuickGate) { Save-ReleaseStep $root $Version 'gate' $gateFp $binsNow }
    # help-freshness is saved (or reused) inside build.ps1 right after step 1i (FILEDO-1773).

    # The full round trip, as the architecture that ships (REL-04): build.ps1 puts its own
    # Go environment back when it ends, so this run sets windows/amd64 again.
    $fdsecFp = Get-StepFingerprint @('fdsec', 'go.mod', 'go.sum') @() ([ordered]@{ step = 'fdsec-full'; version = $Version; go = $goVersion })
    $fdsecRec = Get-ReusedStep 'fdsec-full' $fdsecFp
    if ($QuickGate) {
        Write-Host "go test ./fdsec/ (full release run) ... SKIPPED (-QuickGate)" -ForegroundColor Yellow
    } elseif ($fdsecRec) {
        Show-ReusedStep 'fdsec-full' $fdsecRec
    } else {
        Write-Host "go test ./fdsec/ (full release run, windows/amd64) ..." -NoNewline
        $savedArch = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
        $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
        try {
            $fullFdsec = go test ./fdsec/ -count=1 2>&1 | Out-String
            $fullCode = $LASTEXITCODE
        } finally {
            foreach ($k in @($savedArch.Keys)) { [Environment]::SetEnvironmentVariable($k, $savedArch[$k], 'Process') }
        }
        if ($fullCode -ne 0) {
            Write-Host " FAILED" -ForegroundColor Red
            Write-Host $fullFdsec
            Fail "the full fdsec release run found a defect. Nothing tagged."
        }
        Write-Host " OK"
        Save-ReleaseStep $root $Version 'fdsec-full' $fdsecFp
    }

    # CI-03: release.yml refuses to publish a build in which govulncheck finds reachable
    # vulnerable code - but that runs after the tag. The same scan runs here first, on the
    # executables the gate just built the way the workflow builds them. Its database changes
    # daily, so a recorded scan is reused on the day it ran only.
    $gvc = Get-Command govulncheck -ErrorAction SilentlyContinue
    if (-not $gvc) {
        Fail "govulncheck is not on PATH (go install golang.org/x/vuln/cmd/govulncheck@v1.8.0); the workflow runs it after the tag, so it must pass here first." 2
    }
    $vulnExes = @('filedo.exe', 'filedo_fill.exe', 'filedo_check.exe', 'filedo_test.exe')
    # filedoserv.exe ships in its own MSI and is not in dist\bin. It is built here with the release stamp: a
    # reused gate, or a machine without WiX, leaves none or an older one in dist\filedoserv.
    & "$root\scripts\build-filedoserv.ps1" -Version $Version
    if ($LASTEXITCODE -ne 0) { Fail "scripts\build-filedoserv.ps1 did not build filedoserv.exe for govulncheck. Nothing tagged." $LASTEXITCODE }
    $servExe = Join-Path $root 'dist\filedoserv\filedoserv.exe'
    $vulnExtra = [ordered]@{ step = 'govulncheck'; version = $Version; day = (Get-Date -Format 'yyyy-MM-dd'); tool = (Get-FileDoSha256 -Path $gvc.Source -Upper) }
    foreach ($e in (Get-ReleaseBinKeys $binsNow $vulnExes).GetEnumerator()) { $vulnExtra[$e.Key] = $e.Value }
    $vulnExtra['bin:filedoserv.exe'] = Get-FileDoSha256 -Path $servExe
    $vulnFp = Get-StepFingerprint @('go.mod') @() $vulnExtra
    $vulnRec = Get-ReusedStep 'govulncheck' $vulnFp
    if ($vulnRec) {
        Show-ReusedStep 'govulncheck' $vulnRec
    } else {
        foreach ($exePath in @($vulnExes | ForEach-Object { Join-Path $binDir $_ }) + $servExe) {
            $exe = Split-Path $exePath -Leaf
            Write-Host "govulncheck -mode=binary $exe ..." -NoNewline
            $vulnOut = & $gvc.Source -mode=binary $exePath 2>&1 | Out-String
            $vulnCode = $LASTEXITCODE
            if ($vulnCode -eq 3) {
                Write-Host " VULNERABLE" -ForegroundColor Red
                Write-Host $vulnOut
                Fail "govulncheck: $exe links reachable vulnerable code - the workflow would refuse to publish it. Bump the module (or the toolchain pin) first. Nothing tagged."
            } elseif ($vulnCode -ne 0) {
                Write-Host " COULD NOT VERIFY" -ForegroundColor Yellow
                Fail "govulncheck could not scan $exe (exit $vulnCode): $($vulnOut.Trim())" 2
            }
            Write-Host " OK"
        }
        Save-ReleaseStep $root $Version 'govulncheck' $vulnFp
    }

    # Every kind of operation, run on small data with the shipped filedo.exe: each one timed and its
    # result checked against the bytes (tests\prove-operations.ps1), and the whole run compared with
    # the last passing runs: a step that vanished, a changed result or a confirmed loss of speed fails
    # it. The mounted-disk tier needs administrator rights and asks once (UAC); -SkipOpsMount drops
    # that tier and the run says so. A step that outlives its budget, or any wrong result, stops the
    # release before the tag; -OpsRebaseline accepts an intended change of behaviour or speed (and is
    # never answered from a record). Its inputs: the five binaries, tests\ and the mount switch.
    $opsExtra = [ordered]@{ step = 'operations'; version = $Version; skipMount = [bool]$SkipOpsMount }
    foreach ($e in (Get-ReleaseBinKeys $binsNow).GetEnumerator()) { $opsExtra[$e.Key] = $e.Value }
    $opsFp = Get-StepFingerprint @('tests') @() $opsExtra
    $opsRec = if ($OpsRebaseline) { $null } else { Get-ReusedStep 'operations' $opsFp }
    if ($QuickGate) {
        Write-Host "operations run ... SKIPPED (-QuickGate)" -ForegroundColor Yellow
    } elseif ($opsRec) {
        Show-ReusedStep 'operations' $opsRec
    } else {
        $opsArgs = @('-Version', $Version)
        if ($SkipOpsMount) { $opsArgs += '-SkipMount' }
        if ($OpsRebaseline) { $opsArgs += '-Rebaseline' }
        Write-Host "operations run (tests\prove-operations.ps1$(if ($SkipOpsMount) { ' -SkipMount' })$(if ($OpsRebaseline) { ' -Rebaseline' })) ..."
        & pwsh -NoProfile -File "$root\tests\prove-operations.ps1" @opsArgs
        $opsCode = $LASTEXITCODE
        if ($opsCode -ne 0) { Fail "the operations run did not pass (a wrong result, or its comparison with the last passing runs; an intended change is accepted with -OpsRebaseline). Nothing tagged." $opsCode }
        Save-ReleaseStep $root $Version 'operations' $opsFp
    }

    # Speed budget of small calls (tests\check-speed-budget.ps1, FILEDO-1638): the shipped filedo.exe, one-shot
    # and inside the mcp and engine sessions, against tests\speed-budget.json, about a quarter of a minute. It
    # measures this PC as it is now, so no verdict is reused. An inconclusive run is repeated once; a second one
    # is a missing verdict and stops the release like a red one.
    Write-Host "speed budget (tests\check-speed-budget.ps1) ..."
    foreach ($speedTry in 1, 2) {
        & pwsh -NoProfile -File "$root\tests\check-speed-budget.ps1" -Exe (Join-Path $binDir 'filedo.exe')
        $speedCode = $LASTEXITCODE
        if ($speedCode -ne 2) { break }
    }
    if ($speedCode -ne 0) { Fail "the speed budget did not pass (a row over budget, or two inconclusive runs: the PC is busy). Nothing tagged." $speedCode }

    # The engine other programs of the family call (tests\prove-engine-serve.ps1, FILEDO-1568): engineclient against the
    # shipped filedo.exe - 1,000 small calls in one session, a cancelled copy, a busy file, undo, a killed child, and a
    # person's history left alone. About ten seconds, so no verdict is reused.
    Write-Host "engine session (tests\prove-engine-serve.ps1) ..."
    & pwsh -NoProfile -File "$root\tests\prove-engine-serve.ps1" -Exe (Join-Path $binDir 'filedo.exe')
    $engineCode = $LASTEXITCODE
    if ($engineCode -ne 0) { Fail "the live engine session run did not pass (WINDOWS-FILE-ENGINE E7-E13): programs that call this filedo.exe would break. Nothing tagged." $engineCode }

    # FileDO Commander STAGING coverage guard (release tier: every RunKind, planner verb, action and scheme has a
    # test, and every past defect's detector is present and its static guard is clean).
    Write-Host "commander stage coverage (tests\check-commander-stage-coverage.ps1) ..."
    & pwsh -NoProfile -File "$root\tests\check-commander-stage-coverage.ps1"
    $cmdCovCode = $LASTEXITCODE
    if ($cmdCovCode -ne 0) { Fail "commander stage coverage/regression check did not pass (expand tests\commander-stage-inventory.json and tests\prove-commander-stage.ps1 for new features, or fix the reported regression). Nothing tagged." $cmdCovCode }

    # Full FileDO Commander STAGING suite (every RunKind and planner verb under load in Commander's command shapes,
    # selftests under four cultures, the live window across languages/looks/key schemes, the action sweep, leaks,
    # lifecycle, 150 % context menus, installer; findings.md maps every past defect to its detectors).
    # Skipped only with -SkipCommanderStage.
    if ($SkipCommanderStage) {
        Write-Host "commander stage suite ... SKIPPED (-SkipCommanderStage)" -ForegroundColor Yellow
    } else {
        $stageExtra = [ordered]@{ step = 'commander-stage'; version = $Version }
        foreach ($e in (Get-ReleaseBinKeys $binsNow).GetEnumerator()) { $stageExtra[$e.Key] = $e.Value }
        $stageFp = Get-StepFingerprint @('tests/commander-stage-inventory.json', 'tests/commander-stage-jobs.ps1', 'tests/prove-commander-stage.ps1', 'tests/commander-stage-lib.ps1', 'tests/run-commander-stage.ps1', 'filedo_commander/schemes', 'filedo_commander/KeySchemes.vb', 'filedo_commander/CommanderActions.vb', 'filedo_commander/ActionTexts.vb', 'filedo_commander/CommanderText.vb') @() $stageExtra
        $stageRec = Get-ReusedStep 'commander-stage' $stageFp
        if ($stageRec) {
            Show-ReusedStep 'commander-stage' $stageRec
        } else {
            Write-Host "commander stage suite (tests\run-commander-stage.ps1 -Version $Version -WithInstaller) ..."
            & pwsh -NoProfile -File "$root\tests\run-commander-stage.ps1" -Version $Version -WithInstaller
            $stageCode = $LASTEXITCODE
            if ($stageCode -ne 0) { Fail "commander stage suite did not pass (evidence: temp\evidence\commander-stage-$Version). Nothing tagged." $stageCode }
            Save-ReleaseStep $root $Version 'commander-stage' $stageFp
        }
    }

    if ($reusedSteps.Count) {
        Write-Host "  reused $($reusedSteps.Count) step(s) that passed earlier on the same inputs (-Fresh runs them again):"
        $reusedSteps | ForEach-Object { Write-Host "    $_" }
    } else {
        Write-Host "  reused nothing$(if ($Fresh) { ' (-Fresh)' } else { " (no earlier pass of $Version on the same inputs)" })."
    }

    # The gate built from the tree the preflight saw. Anything it changed outside
    # packaging/release-binaries.sha256 would make the tagged commit differ from what was tested.
    $dirtyAfter = @(Get-DirtyOutside @($manifestRel))
    if ($dirtyAfter.Count) {
        $dirtyAfter | ForEach-Object { Write-Host "    $_" -ForegroundColor Red }
        Fail "the gate changed $($dirtyAfter.Count) file(s) outside $manifestRel - the tested tree is not the one that would be tagged. Nothing tagged."
    }
    Write-Host "release-preflight ${Version}: PASS" -ForegroundColor Green
    $script:inPreflight = $false

    # -----------------------------------------------------------------------
    # 3. Commit release-gate binary manifest (compiled binaries stay local-only)
    # -----------------------------------------------------------------------
    Step "3/10 Commit"
    # REL-01 / AUD-68-F1 (FILEDO-0271): commit only packaging/release-binaries.sha256
    # (compiled executables stay gitignored in dist\bin\; dev\releases\ stays local-only per RELEASE-LEDGER 0.5).
    # A dry run validates and prints the manifest without touching disk or the index.
    $manifestScript = Join-Path $root 'packaging\release-binary-manifest.ps1'
    $manifestFile = Join-Path $root 'packaging\release-binaries.sha256'
    $binDir = Join-Path $root 'dist\bin'
    if ($DryRun) {
        $manifestPreview = @(Invoke-Checked 'release-binary-manifest (Format)' { pwsh -NoProfile -File $manifestScript -Mode Format -Version $Version -BinDir $binDir } 1)
        Write-Host "  [dry-run] would write and commit $manifestRel :" -ForegroundColor Yellow
        $manifestPreview | ForEach-Object { Write-Host "      $_" }
    } else {
        $manifestOut = @(Invoke-Checked 'release-binary-manifest (Write)' { pwsh -NoProfile -File $manifestScript -Mode Write -Version $Version -BinDir $binDir -ManifestPath $manifestFile } 1)
        $manifestOut | ForEach-Object { Write-Host "  $_" }
        Invoke-Checked "git add $manifestRel" { git add -- $manifestRel } | Out-Null
        $staged = Invoke-Checked 'git diff --cached' { git diff --cached --name-only }
        if ($staged) {
            Invoke-Checked "git commit" { git commit -m "Build $tag" }
            Write-Host "  committed release-gate binary manifest ($manifestRel)."
        } else {
            Write-Host "  nothing to commit ($manifestRel already matches build output)."
        }
    }

    # -----------------------------------------------------------------------
    # 4. Push main + tag  (the tag push is what triggers release.yml)
    # -----------------------------------------------------------------------
    Step "4/10 Push main + tag"
    if ($DryRun) {
        Write-Host "  [dry-run] would: git push origin main" -ForegroundColor Yellow
        Write-Host "  [dry-run] would: git tag $tag; git push origin $tag" -ForegroundColor Yellow
        Write-Host ""
        Write-Host "Dry run complete. To release for real, re-run without -DryRun." -ForegroundColor Yellow
        exit 0
    }
    Invoke-Checked 'git push origin main' { git push origin main }
    Invoke-Checked "git tag $tag" { git tag $tag }
    Invoke-Checked "git push origin $tag" { git push origin $tag }
    Write-Host "  pushed $tag -> GitHub Actions release is now building."
    }

    # -----------------------------------------------------------------------
    # 5. Wait for the Release + assets to appear
    # -----------------------------------------------------------------------
    Step "5/10 Wait for GitHub Release"
    $zipName = "FileDO-$Version-windows-x64.zip"
    $deadline = (Get-Date).AddMinutes($WaitMinutes)
    $ready = $false
    $missingAssets = $assetNames
    while ((Get-Date) -lt $deadline) {
        # The poll reads the exit code itself: "no release yet" is the expected answer
        # for the first minutes, not a failure.
        $published = @(gh release view $tag --repo $repo --json assets --jq '.assets[].name' 2>$null)
        if ($LASTEXITCODE -eq 0) {
            $missingAssets = @($assetNames | Where-Object { $published -notcontains $_ })
            if ($missingAssets.Count -eq 0) { $ready = $true; break }
        }
        # A failed build never publishes, so its newest run ends the wait at once. After the tag push only a run of
        # that tag counts: GitHub still lists an older one for a moment. A re-dispatched run belongs to main.
        $ciBranch = @(if (-not $Resume) { '--branch', $tag })
        $ciRun = "$(gh run list --repo $repo --workflow release.yml @ciBranch --limit 1 --json 'databaseId,status,conclusion' --jq '.[0] | [.databaseId, .status, .conclusion] | join(" ")' 2>$null)" -split ' '
        if ($LASTEXITCODE -eq 0 -and $ciRun.Count -ge 3 -and $ciRun[1] -eq 'completed' -and $ciRun[2] -ne 'success') {
            Fail "The release build of $tag ended with '$($ciRun[2])'. Read it: gh run view $($ciRun[0]) --repo $repo --log-failed - then fix, run the workflow again for the tag, and re-run with -Resume -Version $Version."
        }
        Write-Host "  ...waiting for $tag assets (CI ~10 min)"
        Wait-FileDoDelay -For '20s'
    }
    if (-not $ready) {
        Fail "Release $tag is not complete after $WaitMinutes min (missing: $($missingAssets -join ', ')). Check: gh run list --repo $repo - then re-run with -Resume -Version $Version."
    }
    Write-Host "  Release $tag is live with all $($assetNames.Count) assets."
    if ($DryRun) {
        # Only a resumed dry run gets here; the release exists, and nothing below is read-only.
        Write-Host "  [dry-run] would: sync + check winget\, commit, push, wingetcreate submit, build the MSIX, sync site release manifest" -ForegroundColor Yellow
        Write-Host "Dry run complete." -ForegroundColor Yellow
        exit 0
    }

    # RELEASE-LEDGER: the Release is live with all its assets - GitHub, and the setup installer that is one of them.
    Write-Ledger @('publish', '-Key', 'github', '-Version', $Version, '-State', 'live', '-Ref', $tag, '-Url', "https://github.com/$repo/releases/tag/$tag")
    Write-Ledger @('publish', '-Key', 'installer', '-Version', $Version, '-State', 'live', '-Ref', $tag, '-Url', "https://github.com/$repo/releases/tag/$tag", '-Note', 'the setup EXE and the MSI are assets of the Release')

    # -----------------------------------------------------------------------
    # 6. Sync winget/*.yaml
    # -----------------------------------------------------------------------
    # From here on the tag is public. A failing channel is recorded and reported, never
    # silently passed over, and never allowed to stop the channels after it (REL-03).
    if (-not $SkipWinget) {
        Step "6/10 Sync winget manifests"
        $tmp = Join-Path $env:TEMP "filedo-rel-$Version"
        New-FileDoDirectory -Path $tmp
        $wd = Join-Path $root "winget"
        $dlCode = Invoke-Native { gh release download $tag --repo $repo --pattern "$zipName.sha256" --dir $tmp --clobber }
        if ($dlCode -ne 0) {
            $wingetFailure = "could not download $zipName.sha256 (gh exit $dlCode)"
        } else {
            $sha = ((Get-Content (Join-Path $tmp "$zipName.sha256") -Raw).Trim() -split '\s+')[0].ToUpper()
            Write-Host "  SHA256: $sha"

            $url  = "https://github.com/$repo/releases/download/$tag/$zipName"
            $date = Get-Date -Format "yyyy-MM-dd"

            # version bump in all three manifests, one call each
            $bump = @('PackageVersion:\s*"\d{10}"', "PackageVersion: `"$Version`"")
            Edit-FileDoRegex -Path (Join-Path $wd 'SerZhyAle.FileDO.yaml') -Pairs @(, $bump)
            # installer: url + sha + release date
            Edit-FileDoRegex -Path (Join-Path $wd 'SerZhyAle.FileDO.installer.yaml') -Pairs @(
                $bump,
                @('InstallerUrl:\s*\S+', "InstallerUrl: $url"),
                @('InstallerSha256:\s*\S+', "InstallerSha256: $sha"),
                @('ReleaseDate:\s*\S+', "ReleaseDate: $date"))
            # locale: release notes url -> this tag
            Edit-FileDoRegex -Path (Join-Path $wd 'SerZhyAle.FileDO.locale.en-US.yaml') -Pairs @(
                $bump,
                @('ReleaseNotesUrl:\s*\S+', "ReleaseNotesUrl: https://github.com/$repo/releases/tag/$tag"))

            # Gate the synced manifests BEFORE committing them. microsoft/winget-pkgs re-validates
            # every PR in its own CI, which is after the tag is already pushed - the one place a
            # schema slip or a broken frozen anchor must not first surface. The install test is
            # opt-in because it writes to this machine's profile.
            $checkArgs = @{ Version = $Version }
            if ($WingetInstallTest) { $checkArgs['Install'] = $true }
            & "$root\packaging\check-winget-manifests.ps1" @checkArgs
            $manifestCode = $LASTEXITCODE
            if ($manifestCode -ne 0) {
                $wingetFailure = "the synced manifests did not pass their checks (exit $manifestCode) - winget\ is rewritten but not committed"
            }
        }

        if (-not $wingetFailure) {
            $addCode = Invoke-Native { git add -- winget }
            if ($addCode -ne 0) { $wingetFailure = "git add winget failed (exit $addCode)" }
        }
        if (-not $wingetFailure) {
            $stagedWinget = @(git diff --cached --name-only -- winget)
            if ($LASTEXITCODE -ne 0) {
                $wingetFailure = "git diff --cached failed (exit $LASTEXITCODE)"
            } elseif ($stagedWinget.Count) {
                $commitCode = Invoke-Native { git commit -m "Sync winget/ to $tag" }
                if ($commitCode -ne 0) {
                    $wingetFailure = "git commit of winget\ failed (exit $commitCode)"
                } else {
                    $pushCode = Invoke-Native { git push origin main }
                    if ($pushCode -ne 0) {
                        # Most often main moved on origin. -Resume starts from a fresh copy of it.
                        $wingetFailure = "git push origin main failed (exit $pushCode) - run -Resume again"
                    } else {
                        Write-Host "  winget/ synced and pushed."
                    }
                }
            } else {
                Write-Host "  winget/ already carries $tag."
            }
        }

        # -------------------------------------------------------------------
        # 7. Submit PR to microsoft/winget-pkgs
        # -------------------------------------------------------------------
        Step "7/10 winget submit"
        if ($wingetFailure) {
            Write-Host "  not submitted: $wingetFailure" -ForegroundColor Yellow
        } else {
            # REL-09: the token reaches wingetcreate through its environment variable, for this
            # one call - never on a command line, where the process list and audit logs see it.
            $token = (& gh auth token 2>$null | Out-String).Trim()
            if ($LASTEXITCODE -ne 0 -or -not $token) {
                $wingetFailure = "gh auth token returned no token - wingetcreate was not run"
            } else {
                $env:WINGET_CREATE_GITHUB_TOKEN = $token
                try {
                    $submitCode = Invoke-Native { wingetcreate submit $wd }
                } finally {
                    Remove-Item Env:WINGET_CREATE_GITHUB_TOKEN -ErrorAction SilentlyContinue
                    $token = $null
                }
                # FILEDO-1570: a refused fork sync (a token without the workflow scope) needs no hand
                # work - the API route opens the same pull request, and never a second one.
                if ($submitCode -ne 0) {
                    Write-Host "  wingetcreate submit failed (exit $submitCode) - opening the pull request by the API route." -ForegroundColor Yellow
                    $apiCode = Invoke-Native { pwsh -NoProfile -File "$root\packaging\submit-winget-pr-api.ps1" -Version $Version }
                    if ($apiCode -eq 0) { $submitCode = 0 }
                    else { $wingetFailure = "wingetcreate submit failed (exit $submitCode) and the API route failed (exit $apiCode)" }
                }
                if ($submitCode -eq 0) {
                    Write-Host "  winget-pkgs PR submitted."
                    # RELEASE-LEDGER: the pull request is submitted, not live (its merge makes it live, and a probe
                    # sees that). The number is looked up best-effort; a miss only drops the reference.
                    $ledgerPr = $null
                    try {
                        $ledgerPr = @(& gh pr list --repo microsoft/winget-pkgs --author '@me' --state open --limit 20 --json number,title,url 2>$null | ConvertFrom-Json |
                            Where-Object { $_.title -match [regex]::Escape("SerZhyAle.FileDO version $Version") }) | Select-Object -First 1
                    } catch { $ledgerPr = $null }
                    $ledgerWinget = @('publish', '-Key', 'winget', '-Version', $Version, '-State', 'submitted')
                    if ($ledgerPr) { $ledgerWinget += @('-Ref', "PR#$($ledgerPr.number)", '-Url', [string]$ledgerPr.url) }
                    Write-Ledger $ledgerWinget
                    # The PR opens with every template box empty and a blank Description. Fill them
                    # from evidence (CLA status, validate, schema, one manifest, no other PR; the
                    # install box only when -WingetInstallTest just passed). A box left empty is
                    # reported, not fatal: the PR exists and the owner can tick it by hand.
                    $prArgs = @{ Version = $Version }
                    if ($WingetInstallTest) { $prArgs['InstallTested'] = $true }
                    & "$root\packaging\set-winget-pr-checklist.ps1" @prArgs
                    if ($LASTEXITCODE -ne 0) {
                        Write-Host "  winget PR checklist: not every box was ticked (see above) - tick the rest on the PR." -ForegroundColor Yellow
                    }
                }
            }
        }
        if ($wingetFailure) {
            Write-Host "  winget FAILED: $wingetFailure" -ForegroundColor Red
            Write-Ledger @('publish', '-Key', 'winget', '-Version', $Version, '-State', 'pending', '-Note', "not submitted: $wingetFailure")
        }
    } else {
        Step "6-7/10 winget"; Write-Host "  skipped (-SkipWinget)."
    }

    # -----------------------------------------------------------------------
    # 7b. Own Scoop bucket: bucket/filedo.json in SerZhyAle/scoop-bucket to this release
    # -----------------------------------------------------------------------
    # The template's Excavator schedule does not keep the bucket current (GitHub never registered it), so the
    # release does: one commit through the contents API, read back. Idempotent, so -Resume repeats it safely.
    if (-not $SkipScoop) {
        Step "7b/10 Scoop bucket"
        $scoopCode = Invoke-Native { pwsh -NoProfile -File "$root\packaging\update-scoop-bucket.ps1" -Version $Version }
        if ($scoopCode -ne 0) {
            $scoopFailure = "update-scoop-bucket.ps1 exited $scoopCode - SerZhyAle/scoop-bucket still serves an older release"
            Write-Host "  Scoop FAILED: $scoopFailure" -ForegroundColor Red
        }
    } else {
        Step "7b/10 Scoop bucket"; Write-Host "  skipped (-SkipScoop)."
    }

    # 7c. Chocolatey package (FILEDO-0380): rendered and packed every release, pushed only on -ChocolateyPush.
    # Continue with the remaining channels if Chocolatey fails.
    Step "7c/10 Chocolatey package"
    $chocoArgs = @('-NoProfile', '-File', "$root\packaging\update-chocolatey-package.ps1", '-Version', $Version)
    if ($ChocolateyPush) { $chocoArgs += '-Push' }
    $chocoCode = Invoke-Native { pwsh @chocoArgs }
    if ($chocoCode -ne 0) {
        $chocolateyFailure = "update-chocolatey-package.ps1 exited $chocoCode"
        Write-Host "  Chocolatey FAILED: $chocolateyFailure" -ForegroundColor Yellow
    }
    # RELEASE-LEDGER: submitted only when the push passed; moderation and the listing come later.
    $chocoState = if ($ChocolateyPush -and -not $chocolateyFailure) { 'submitted' } else { 'pending' }
    $chocoNote = if ($chocolateyFailure) { "not submitted: $chocolateyFailure" }
        elseif ($ChocolateyPush) { 'pushed to the community feed, moderation follows' }
        else { 'packed only; the push waits for the owner''s go' }
    Write-Ledger @('publish', '-Key', 'chocolatey', '-Version', $Version, '-State', $chocoState, '-Note', $chocoNote)

    # -----------------------------------------------------------------------
    # 8. Microsoft Store (MSIX build; the upload and the submission stay manual - no write call through the Store API or msstore)
    # -----------------------------------------------------------------------
    if (-not $SkipStore) {
        Step "8/10 Store MSIX"
        # Pinned to this release's stamp (the tag without the v), so the exe inside the package
        # prints the version the release carries. build-msix.ps1 refuses without a reserved
        # identity; by now the tag is out, so a refusal is recorded and reported, not fatal here.
        $msixArgs = @{ Stamp = $Version }
        if ($StoreIdentityName)        { $msixArgs['IdentityName'] = $StoreIdentityName }
        if ($StorePublisher)           { $msixArgs['Publisher'] = $StorePublisher }
        if ($StorePublisherDisplayName){ $msixArgs['PublisherDisplayName'] = $StorePublisherDisplayName }
        # T3-F2 / AUD-68-F1 (owner decision 2026-10-01): the Store package stamped $Version is
        # compiled only from sources equal to $tag. In the normal flow HEAD is the tag plus the
        # winget commit; under -Resume main may have moved on since, and a package built from
        # that would carry code no gate judged and differ from GitHub's $Version. build-msix.ps1
        # repeats this check for a hand run with -Stamp.
        $storeFailure = Get-TagSourceDrift $tag
        if ($storeFailure) {
            Write-Host "  MSIX NOT built: $storeFailure" -ForegroundColor Yellow
        } else {
            try {
                & "$root\msix\build-msix.ps1" @msixArgs
                if ($LASTEXITCODE -ne 0) { throw "build-msix.ps1 exited $LASTEXITCODE" }
            } catch {
                $storeFailure = "$($_.Exception.Message)".Trim()
                Write-Host "  MSIX build did NOT produce a Store package:" -ForegroundColor Yellow
                Write-Host "    $storeFailure" -ForegroundColor Yellow
            }
            if (-not $storeFailure) {
                # RELEASE-LEDGER: the package is prepared, not handed to the Store (the upload and the
                # submission are manual), so the channel step is pending.
                Write-Ledger @('publish', '-Key', 'msstore', '-Version', (Get-StoreVersion $stampDate), '-State', 'pending', '-Note', 'MSIX built from the tag, unsigned; upload and submission are manual')
            }
        }
    } else {
        Step "8/10 Store MSIX"; Write-Host "  skipped (-SkipStore)."
    }

    # RELEASE-LEDGER 0.5: dev/releases/ is local-only and gitignored, so channel steps and the
    # Store build stay recorded on disk without a Ledger commit or push.
    Write-Host "  ledger  : dev\releases\ updated locally (gitignored)."

    # -----------------------------------------------------------------------
    # 9. Sync site release manifest + landing pages (PAGE-STYLE 3.10)
    # -----------------------------------------------------------------------
    # Runs after Store MSIX so Get-TagSourceDrift keeps verifying exact tag equality
    # outside winget\. Updates packaging\release-manifest.json and the five landing
    # pages, verifies external-docs, commits, and pushes main (REL-03 on failure).
    Step "9/10 Sync site release manifest"
    # What this version published joins the compatibility promise (FILEDO-1568): the baseline of
    # cmd\filedo\engine_compat_test.go takes the new names, so a later build that loses one fails its test. The update
    # only adds lines and goes into the commit below.
    $compatFailure = $null
    $savedCompat = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED; FILEDO_UPDATE_COMPAT = $env:FILEDO_UPDATE_COMPAT }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'; $env:FILEDO_UPDATE_COMPAT = '1'
    try {
        $compatCode = Invoke-Native { go test -count=1 -vet=off -run '^TestEngineCompatBaseline$' ./cmd/filedo }
    } finally {
        foreach ($k in @($savedCompat.Keys)) { [Environment]::SetEnvironmentVariable($k, $savedCompat[$k], 'Process') }
    }
    if ($compatCode -ne 0) { $compatFailure = "the compatibility baseline was not updated (go test exit $compatCode)" }
    $siteFiles = @(
        'cmd/filedo/testdata/engine_compat_baseline.json',
        'packaging/release-manifest.json',
        'docs/index.html',
        'docs/de/index.html',
        'docs/fr/index.html',
        'docs/ru/index.html',
        'docs/uk/index.html',
        # render-site-release.ps1 also rewrites the copy commands of the install guide
        'docs/guides/install-and-explorer.html',
        'docs/de/guides/install-and-explorer.html',
        'docs/fr/guides/install-and-explorer.html'
    )
    $manifestCode = Invoke-Native { pwsh -NoProfile -File "$root\packaging\set-release-manifest.ps1" -Tag $tag }
    if ($manifestCode -ne 0) {
        $siteFailure = "set-release-manifest.ps1 failed (exit $manifestCode)"
    }
    if (-not $siteFailure) {
        $renderCode = Invoke-Native { pwsh -NoProfile -File "$root\packaging\render-site-release.ps1" }
        if ($renderCode -ne 0) {
            $siteFailure = "render-site-release.ps1 failed (exit $renderCode)"
        }
    }
    if (-not $siteFailure) {
        $extCode = Invoke-Native { pwsh -NoProfile -File "$root\packaging\check-external-docs.ps1" }
        if ($extCode -ne 0) {
            $siteFailure = "check-external-docs.ps1 failed after site render (exit $extCode)"
        }
    }
    if (-not $siteFailure) {
        $addSiteCode = Invoke-Native { git add -- @siteFiles }
        if ($addSiteCode -ne 0) { $siteFailure = "git add site release files failed (exit $addSiteCode)" }
    }
    if (-not $siteFailure) {
        $stagedSite = @(git diff --cached --name-only -- @siteFiles)
        if ($LASTEXITCODE -ne 0) {
            $siteFailure = "git diff --cached failed (exit $LASTEXITCODE)"
        } elseif ($stagedSite.Count) {
            $commitSiteCode = Invoke-Native { git commit -m "Sync site to $tag" }
            if ($commitSiteCode -ne 0) {
                $siteFailure = "git commit of site release files failed (exit $commitSiteCode)"
            } else {
                $pushSiteCode = Invoke-Native { git push origin main }
                if ($pushSiteCode -ne 0) {
                    $siteFailure = "git push origin main for site failed (exit $pushSiteCode) - run -Resume again"
                } else {
                    Write-Host "  site manifest and landing pages synced and pushed."
                }
            }
        } else {
            Write-Host "  site manifest and landing pages already carry $tag."
        }
    }
    if ($siteFailure) { Write-Host "  site FAILED: $siteFailure" -ForegroundColor Red }
    if ($compatFailure) { Write-Host "  compatibility baseline FAILED: $compatFailure" -ForegroundColor Red }

    # -----------------------------------------------------------------------
    # 10. Final checklist
    # -----------------------------------------------------------------------
    Step "10/10 Done"
    $wTxt = if ($SkipWinget) { "skipped" } elseif ($wingetFailure) { "FAILED - $wingetFailure" } else { "synced + PR submitted" }
    $scoopTxt = if ($SkipScoop) { "skipped" } elseif ($scoopFailure) { "FAILED - $scoopFailure" } else { "SerZhyAle/scoop-bucket serves $Version" }
    $chocoTxt = if ($chocolateyFailure) { "FAILED - $chocolateyFailure" } elseif ($ChocolateyPush) { "submitted for moderation" } else { "packed locally" }
    $sTxt = if ($SkipStore) { "skipped" } elseif ($storeFailure) { "NOT BUILT - $storeFailure" } else { "built into msix\out\ (unsigned, stamp $Version)" }
    $siteTxt = if ($siteFailure) { "FAILED - $siteFailure" } else { "manifest + 5 landing pages synced to $tag" }
    Write-Host "  [x] GitHub Release : https://github.com/$repo/releases/tag/$tag"
    Write-Host "  [$(if ($wingetFailure -or $SkipWinget) { ' ' } else { 'x' })] winget/ : $wTxt"
    Write-Host "  [$(if ($scoopFailure -or $SkipScoop) { ' ' } else { 'x' })] Scoop  : $scoopTxt"
    Write-Host "  [$(if ($chocolateyFailure) { ' ' } else { 'x' })] Chocolatey : $chocoTxt"
    Write-Host "  [$(if ($storeFailure -or $SkipStore) { ' ' } else { 'x' })] Store MSIX : $sTxt"
    Write-Host "  [$(if ($siteFailure) { ' ' } else { 'x' })] site   : $siteTxt"
    Write-Host ""
    if ($wingetFailure) {
        Write-Host "  RECOVER winget (the tag and the GitHub Release stand; do not cut a new version):" -ForegroundColor Yellow
        Write-Host "    .\release.ps1 -Resume -Version $Version -SkipStore" -ForegroundColor Yellow
        Write-Host "  or by hand - RELEASE.md, 'If something fails mid-release'." -ForegroundColor Yellow
    }
    if ($scoopFailure) {
        Write-Host "  RECOVER Scoop: pwsh -NoProfile -File .\packaging\update-scoop-bucket.ps1 -Version $Version   (or .\release.ps1 -Resume -Version $Version -SkipWinget -SkipStore)" -ForegroundColor Yellow
    }
    if ($storeFailure) {
        Write-Host "  RECOVER Store: fix the cause, then .\msix\build-msix.ps1 -Stamp $Version from sources equal to $tag" -ForegroundColor Yellow
        Write-Host "    (it refuses unless: git diff --quiet $tag HEAD -- . ':!winget' ':!docs/releases' ':!dev/releases' and no change outside winget\, docs\releases\, and dev\releases\;" -ForegroundColor Yellow
        Write-Host "     if main has moved on: git worktree add ..\FileDO-$tag $tag, and run it there)" -ForegroundColor Yellow
    }
    if ($siteFailure) {
        Write-Host "  RECOVER site: .\packaging\set-release-manifest.ps1 -Tag $tag; .\packaging\render-site-release.ps1; .\packaging\check-external-docs.ps1" -ForegroundColor Yellow
    }
    if ($compatFailure) {
        Write-Host "  RECOVER compatibility baseline: `$env:FILEDO_UPDATE_COMPAT = '1'; go test -count=1 -vet=off -run '^TestEngineCompatBaseline`$' ./cmd/filedo; then commit cmd\filedo\testdata\engine_compat_baseline.json" -ForegroundColor Yellow
    }
    if (-not $SkipStore -and -not $storeFailure) {
        Write-Host "  MANUAL (the upload and the submission are yours; nothing writes to the Store for you), in this order - msix\README.md sections 4-6:" -ForegroundColor Yellow
        Write-Host "    1. Partner Center > Create new submission > Packages: upload msix\out\FileDO_*.msix" -ForegroundColor Yellow
        Write-Host "    2. Store listings: export, .\msix\build-store-listing-csv.ps1 -Refresh ReleaseNotes, import msix\out\store-import" -ForegroundColor Yellow
        Write-Host "       (ReleaseNotes come from msix\listing\<code>.txt: write this release's notes there first)" -ForegroundColor Yellow
        Write-Host "    3. Submit, then update over a real prior install and check the version and the notes." -ForegroundColor Yellow
    }
    Write-Host "  Then verify: winget show SerZhyAle.FileDO   (after the winget-pkgs PR merges)"
    Write-Host "  Ledger: packaging\release-ledger.ps1 show   (run its probe verb after the winget PR merges or the Store submission is committed)"
    $failedChannels = @()
    if ($wingetFailure) { $failedChannels += 'winget' }
    if ($scoopFailure)  { $failedChannels += 'Scoop bucket' }
    if ($ChocolateyPush -and $chocolateyFailure) { $failedChannels += 'Chocolatey' }
    if ($storeFailure)  { $failedChannels += 'Store MSIX' }
    if ($siteFailure)   { $failedChannels += 'site' }
    if ($compatFailure) { $failedChannels += 'compatibility baseline' }
    if ($failedChannels.Count) {
        Write-Host "release ${Version}: FAIL (published to GitHub; not completed: $($failedChannels -join ', '))" -ForegroundColor Red
        exit 1
    }
    Write-Host "release ${Version}: PASS" -ForegroundColor Green
    exit 0
}
catch {
    # A terminating error nobody expected still ends in a verdict and a non-zero exit code,
    # never in a stale $LASTEXITCODE that reads as success to whoever called this script.
    Fail "unexpected error at line $($_.InvocationInfo.ScriptLineNumber): $($_.Exception.Message)" 2
}
finally {
    Pop-Location
}
