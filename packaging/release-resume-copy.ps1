# The clean copy `release.ps1 -Resume` runs in (FILEDO-1570). Functions only; dot-sourcing runs nothing.
#
# The tag is already public, so another session's edits in the shared checkout must not stop the rest of
# the release. The copy is a clone of origin's main under temp\release-resume\<stamp>\, given the
# local-only files the post-tag steps read. Its dev\releases\ is a junction to the main checkout's, so the
# ledger is written there by every writer (release.ps1, msix\build-msix.ps1).

function New-ReleaseResumeCopy {
    param(
        [Parameter(Mandatory)][string]$MainRoot,
        [Parameter(Mandatory)][string]$Stamp
    )
    $required = @('dev\DOCUMENT_REGISTRY.jsonl', 'dev\releases\channels.json')
    foreach ($rel in $required) {
        if (-not [IO.File]::Exists((Join-Path $MainRoot $rel))) { throw "local-only file $rel is missing in $MainRoot" }
    }
    $url = (& git -C $MainRoot remote get-url origin | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $url) { throw "could not read origin's URL of $MainRoot" }

    $copy = Join-Path $MainRoot "temp\release-resume\$Stamp\$(Get-Date -Format 'yyyyMMdd-HHmmssfff')"
    & git clone --quiet --reference-if-able $MainRoot --dissociate --branch main $url $copy | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "git clone of origin's main failed (exit $LASTEXITCODE)" }

    # A commit identity set only in the main checkout must be the copy's too.
    foreach ($key in @('user.name', 'user.email')) {
        $value = (& git -C $MainRoot config --local --get $key | Out-String).Trim()
        if ($value) {
            & git -C $copy config $key $value
            if ($LASTEXITCODE -ne 0) { throw "git config $key in the copy failed (exit $LASTEXITCODE)" }
        }
    }
    $global:LASTEXITCODE = 0

    $null = [IO.Directory]::CreateDirectory((Join-Path $copy 'dev'))
    foreach ($rel in @('dev\DOCUMENT_REGISTRY.jsonl', '.sza-profile.json', '.sza-canon.json')) {
        $from = Join-Path $MainRoot $rel
        if ([IO.File]::Exists($from)) { [IO.File]::Copy($from, (Join-Path $copy $rel), $true) }
    }
    $null = New-Item -ItemType Junction -Path (Join-Path $copy 'dev\releases') -Target (Join-Path $MainRoot 'dev\releases')
    return $copy
}

# Brings the built Store package back to the main checkout. A passed resume removes the copy; a failed one
# keeps it for inspection.
function Complete-ReleaseResumeCopy {
    param(
        [Parameter(Mandatory)][string]$MainRoot,
        [Parameter(Mandatory)][string]$Copy,
        [switch]$Passed
    )
    $out = Join-Path $Copy 'msix\out'
    if ([IO.Directory]::Exists($out)) {
        $packages = @([IO.Directory]::GetFiles($out, '*.msix*'))
        if ($packages.Count) {
            $target = Join-Path $MainRoot 'msix\out'
            $null = [IO.Directory]::CreateDirectory($target)
            foreach ($p in $packages) {
                [IO.File]::Copy($p, (Join-Path $target ([IO.Path]::GetFileName($p))), $true)
                Write-Host "  resume  : msix\out\$([IO.Path]::GetFileName($p)) copied to the main checkout"
            }
        }
    }
    if (-not $Passed) {
        Write-Host "  resume  : the copy is kept for inspection: $Copy" -ForegroundColor Yellow
        return
    }
    # The junction goes first, as a link: a recursive delete must never reach the ledger behind it.
    $link = Join-Path $Copy 'dev\releases'
    if ([IO.Directory]::Exists($link)) {
        if (-not ([IO.File]::GetAttributes($link) -band [IO.FileAttributes]::ReparsePoint)) {
            Write-Host "  resume  : $link is not a link - the copy is left in place: $Copy" -ForegroundColor Yellow
            return
        }
        [IO.Directory]::Delete($link, $false)
    }
    try { Remove-Item -LiteralPath $Copy -Recurse -Force -ErrorAction Stop }
    catch { Write-Host "  resume  : the copy could not be removed ($($_.Exception.Message)): $Copy" -ForegroundColor Yellow }
}
