#Requires -Version 7.0
<#
.SYNOPSIS
  Opens the winget-pkgs pull request through the GitHub API when `wingetcreate submit` cannot (FILEDO-1570).

.DESCRIPTION
  `wingetcreate submit` first syncs the fork with upstream, which a gh token without the workflow scope is
  refused. This route needs no sync: a branch from the fork's own master, one contents-API PUT for each
  manifest in winget\, then `gh pr create` with the upstream template as the body. An open pull request for
  the version is left as it is, so a second run opens no second one.

  release.ps1 runs it only after its own manifest checks passed and `wingetcreate submit` failed.

  Exit codes: 0 = the pull request is open (opened now, or already there); 1 = it is not.

.EXAMPLE
  pwsh -NoProfile -File .\packaging\submit-winget-pr-api.ps1 -Version 2612260100
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^\d{10}$')][string]$Version,
    [string]$ManifestDir = (Join-Path (Split-Path -Parent $PSScriptRoot) 'winget')
)

$ErrorActionPreference = 'Stop'
$upstream = 'microsoft/winget-pkgs'
$package = 'SerZhyAle.FileDO'

function Stop-Submit([string]$Message) {
    Write-Host "winget-pr-api: FAIL ($Message)" -ForegroundColor Red
    exit 1
}

# One gh call; a non-zero exit stops the script.
function Invoke-Gh([string]$Label, [string[]]$GhArgs) {
    $out = (& gh @GhArgs | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { Stop-Submit "$Label failed (gh exit $LASTEXITCODE)" }
    return $out
}

$manifests = @([IO.Directory]::GetFiles($ManifestDir, "$package*.yaml") | Sort-Object)
if ($manifests.Count -ne 3) { Stop-Submit "expected 3 manifests in $ManifestDir, found $($manifests.Count)" }
foreach ($m in $manifests) {
    if (-not [IO.File]::ReadAllText($m).Contains($Version)) { Stop-Submit "$([IO.Path]::GetFileName($m)) does not carry $Version" }
}

$title = "New version: $package version $Version"
$open = Invoke-Gh 'gh pr list' @('pr', 'list', '--repo', $upstream, '--author', '@me', '--state', 'open', '--limit', '20', '--json', 'number,title,url')
$hit = @($open | ConvertFrom-Json | Where-Object { $_.title -match [regex]::Escape("$package version $Version") })
if ($hit.Count) {
    Write-Host "winget-pr-api: PASS (PR #$($hit[0].number) is already open: $($hit[0].url))"
    exit 0
}

$login = Invoke-Gh 'gh api user' @('api', 'user', '--jq', '.login')
$fork = "$login/winget-pkgs"
$branch = "$package-$Version"
$head = Invoke-Gh "reading $fork master" @('api', "repos/$fork/git/ref/heads/master", '--jq', '.object.sha')

$null = & gh api -X POST "repos/$fork/git/refs" -f "ref=refs/heads/$branch" -f "sha=$head" 2>&1
if ($LASTEXITCODE -ne 0) {
    # A branch left by an earlier run is taken again.
    Invoke-Gh "creating branch $branch" @('api', "repos/$fork/git/ref/heads/$branch", '--jq', '.object.sha') | Out-Null
}

$work = Join-Path ([IO.Path]::GetTempPath()) "filedo-winget-pr-$([guid]::NewGuid().ToString('N'))"
$null = [IO.Directory]::CreateDirectory($work)
try {
    foreach ($m in $manifests) {
        $name = [IO.Path]::GetFileName($m)
        $path = "manifests/s/SerZhyAle/FileDO/$Version/$name"
        $existing = (& gh api "repos/$fork/contents/$path`?ref=$branch" --jq '.sha' 2>$null | Out-String).Trim()
        $body = [ordered]@{
            message = "$title ($name)"
            content = [Convert]::ToBase64String([IO.File]::ReadAllBytes($m))
            branch  = $branch
        }
        # A 404 answer prints its JSON on stdout, so only a real blob id counts.
        if ($LASTEXITCODE -eq 0 -and $existing -match '^[0-9a-f]{40}$') { $body['sha'] = $existing }
        $request = Join-Path $work "$name.json"
        [IO.File]::WriteAllText($request, ($body | ConvertTo-Json))
        Invoke-Gh "uploading $name" @('api', '-X', 'PUT', "repos/$fork/contents/$path", '--input', $request) | Out-Null
    }

    # set-winget-pr-checklist.ps1 ticks the template's boxes, so the body must be the template.
    $encoded = (& gh api "repos/$upstream/contents/.github/PULL_REQUEST_TEMPLATE.md" --jq '.content' 2>$null | Out-String) -replace '\s', ''
    $template = ''
    if ($LASTEXITCODE -eq 0 -and $encoded) {
        try { $template = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($encoded)) } catch { $template = '' }
    }
    $bodyFile = Join-Path $work 'body.md'
    [IO.File]::WriteAllText($bodyFile, $template)
    $url = Invoke-Gh 'gh pr create' @('pr', 'create', '--repo', $upstream, '--base', 'master', '--head', "${login}:$branch", '--title', $title, '--body-file', $bodyFile)
    Write-Host "winget-pr-api: PASS (opened $url)"
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}
exit 0
