#Requires -Version 7.0
<#
.SYNOPSIS
    The one check an unattended pass runs after it edited source: compiles the changed parts and runs the tests of the changed Go files.

.DESCRIPTION
    Declared as commands.compileCheck in .sza-profile.json (HARNESS-PROFILE rule 11, FILEDO-0905). Run it once, in the
    foreground, before the ticket is closed.

    The program has six parts: the main Go module, the three small Go tools, FileDO Commander and the FileDO window
    program. A part is checked only when one of its source files differs from the last green run, which is remembered in
    temp\compile-check\state.json. A part that was never green is compiled whole.

    Go tests (owner decision 2026-12-22): for a changed x.go the tests of x_test.go, x_windows_test.go and x_cli_test.go, for
    a changed test file its own tests. Never the whole suite - `cmd/filedo` alone takes six minutes and belongs to the
    release gate (build.ps1 -Test). The first run of a part has nothing to compare with, so it compiles and runs no tests.

    Nothing is packaged, published or started, and the shipped output folders stay as they are.

.PARAMETER TestLimitSeconds
    How long the chosen tests of one part may take. Tests that need longer are named as not finished; they are a RELEASE
    item of the ticket, not a failure.

.OUTPUTS
    The errors, then one verdict line: compile-check: PASS|FAIL|COULD NOT VERIFY (...).
    Exit 0 - green; 1 - a compile error or a failed test; 2 - a tool is missing, nothing was proven for that part.
#>
[CmdletBinding()]
param([ValidateRange(5, 300)][int]$TestLimitSeconds = 60)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$work = Join-Path $root 'temp\compile-check'
$statePath = Join-Path $work 'state.json'
$started = Get-Date
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')
New-FileDoDirectory -Path $work

$state = @{}
if (Test-FileDoPath -Path $statePath) {
    try { $state = Get-Content -LiteralPath $statePath -Raw | ConvertFrom-Json -AsHashtable } catch { $state = @{} }
}

function Get-RelativePath([string]$Path) { [IO.Path]::GetRelativePath($root, $Path).Replace('\', '/') }

function Get-SourceFile([string]$Folder, [string[]]$Extension) {
    # `testdata` stays in: a changed fixture changes what a test proves.
    Get-FileDoListing -Path $Folder -Recurse |
        Where-Object { [IO.Path]::GetExtension($_) -in $Extension -and "/$(Get-RelativePath $_)" -notmatch '/(bin|obj|temp|dist)/' }
}

function Get-HashMap([string[]]$File) {
    $map = @{}
    $script:wanted = $File
    foreach ($f in $File) {
        # One `filedo hash <folder>` answers for every file below it; anything it did not name is hashed here.
        if (-not $script:hashed.ContainsKey($f)) { Add-FolderHash (Split-Path $f) }
        $map[(Get-RelativePath $f)] = if ($script:hashed.ContainsKey($f)) { $script:hashed[$f] } else { (Get-FileHash -LiteralPath $f -Algorithm SHA1).Hash }
    }
    $map
}

# SHA-1 as before, so state.json reads the same with and without filedo.
$script:hashed = @{}
$script:hashedFolders = @{}
function Add-FolderHash([string]$Folder) {
    # The repository root is never hashed whole: only go.mod comes from there.
    if ($Folder -eq $root -or $script:hashedFolders.ContainsKey($Folder)) { return }
    $script:hashedFolders[$Folder] = $true
    $res = Invoke-FileDoJson -Operation 'hash' -Arguments @('hash', $Folder, '--sha1') -Step 'compile-check-sha1'
    if (-not $res.Available) {
        # The native way for this folder, timed so the step statistics can compare it (FILEDO-1202).
        $sw = [Diagnostics.Stopwatch]::StartNew()
        foreach ($f in $script:wanted) {
            if ((Split-Path $f) -eq $Folder) { $script:hashed[$f] = (Get-FileHash -LiteralPath $f -Algorithm SHA1).Hash }
        }
        Write-FileDoStatRecord -Step 'compile-check-sha1' -Way 'fallback' -Ms $sw.Elapsed.TotalMilliseconds -Reason (Get-FileDoFallbackReason) -Operation 'hash'
        return
    }
    if (-not $res.Ok -or $res.ExitCode -ne 0) { return }
    foreach ($entry in @($res.Json.data.files)) {
        $script:hashed[[IO.Path]::GetFullPath([IO.Path]::Combine($Folder, [string]$entry.path))] = ([string]$entry.hash).ToUpperInvariant()
    }
}

# --- the parts -------------------------------------------------------------------------------------
$small = @('filedo-test', 'filedo-check', 'filedo-fill')
$goFolders = @(Get-FileDoListing -Path $root -Type dir |
        Where-Object { $name = Split-Path $_ -Leaf; $name -notin 'temp', 'dist', 'PLAN', 'cmd' -and $name -notlike '.*' } |
        Where-Object { @(Get-FileDoListing -Path $_ -Name '*.go' -Recurse).Count })
$goFolders += Join-Path $root 'cmd\filedo'
$goFolders += Join-Path $root 'cmd\filedoserv'
$parts = [ordered]@{}
$parts['go'] = @{ Kind = 'go'; Dir = $root; Files = @($goFolders | ForEach-Object { Get-SourceFile $_ '.go' }) + "$root\go.mod" }
foreach ($m in $small) {
    $dir = Join-Path $root "cmd\$m"
    $parts[$m] = @{ Kind = 'go'; Dir = $dir; Files = @(Get-SourceFile $dir '.go', '.mod') }
}
foreach ($p in @(@('commander', 'filedo_commander\FileDOCommander.vbproj'), @('window', 'filedo_wpf\FileDOWpf.vbproj'))) {
    $project = Join-Path $root $p[1]
    $dir = Split-Path $project
    $linked = @([regex]::Matches((Get-Content -LiteralPath $project -Raw), '<Compile Include="(\.\.\\[^"]+\.vb)"') |
            ForEach-Object { [IO.Path]::GetFullPath((Join-Path $dir $_.Groups[1].Value)) })
    if ($linked.Count) {
        $gone = @(Get-FileDoMissingPath -Path $linked)
        $linked = @($linked | Where-Object { $gone -notcontains $_ })
    }
    $parts[$p[0]] = @{ Kind = 'dotnet'; Dir = $dir; Project = $project; Files = @(Get-SourceFile $dir '.vb', '.vbproj', '.xaml') + $linked }
}

# --- how a part is checked: each returns Code, Note, Text --------------------------------------------
function Get-TestStem([string]$Name) { ($Name -replace '\.go$', '') -replace '_test$', '' -replace '_(windows|other|cli|amd64)$', '' }

function Get-TestsOf([string[]]$Changed) {
    # package folder -> the names of the tests that belong to its changed files
    $byFolder = [ordered]@{}
    foreach ($group in ($Changed | Where-Object { $_ -like '*.go' } | Group-Object { Split-Path $_ })) {
        $folder = Join-Path $root $group.Name
        if (-not (Test-FileDoPath -Path $folder)) { continue }
        $stems = @($group.Group | ForEach-Object { Get-TestStem (Split-Path $_ -Leaf) } | Sort-Object -Unique)
        $names = @(Get-FileDoListing -Path $folder -Name '*_test.go' | Where-Object { (Get-TestStem (Split-Path $_ -Leaf)) -in $stems } |
                ForEach-Object { Get-Item -LiteralPath $_ } | Select-String -Pattern '^func (Test[A-Z_0-9]\w*)\(\w+ \*testing\.T\)' | ForEach-Object { $_.Matches[0].Groups[1].Value })
        $byFolder[$folder] = $names
    }
    $byFolder
}

function Test-GoPart($Part, [string[]]$Changed, [bool]$First) {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) { return @{ Code = 2; Note = 'go is not installed'; Text = '' } }
    Push-Location $Part.Dir
    try {
        $packages = @($Part.Files | Where-Object { $_ -like '*.go' -and $_ -notmatch '\\testdata\\' } | ForEach-Object { Split-Path $_ } | Sort-Object -Unique |
                ForEach-Object { './' + [IO.Path]::GetRelativePath($Part.Dir, $_).Replace('\', '/') })
        New-FileDoDirectory -Path (Join-Path $work 'go')
        $out = & go build -o (Join-Path $work 'go\') @packages 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { return @{ Code = 1; Note = 'does not compile'; Text = $out } }
        if ($First) { return @{ Code = 0; Note = 'compiled, first run - no tests chosen'; Text = '' } }
        $ran = 0; $late = @()
        $chosen = Get-TestsOf $Changed
        foreach ($folder in $chosen.Keys) {
            $names = @($chosen[$folder])
            $package = './' + [IO.Path]::GetRelativePath($Part.Dir, $folder).Replace('\', '/')
            # No test of its own: an empty pattern still compiles the package's test files.
            $pattern = if ($names.Count) { '^(' + ($names -join '|') + ')$' } else { '^$' }
            $out = & go test -count=1 -vet=off -timeout "${TestLimitSeconds}s" -run $pattern $package 2>&1 | Out-String
            if ($LASTEXITCODE -ne 0) {
                if ($out -match 'panic: test timed out after' -and $out -notmatch '(?m)^\s*--- FAIL') { $late += "$package ($($names.Count) tests)"; continue }
                return @{ Code = 1; Note = "tests of $package failed"; Text = $out }
            }
            $ran += $names.Count
        }
        $note = "compiled, $ran tests of the changed files passed"
        if ($late) { $note += "; not finished in $TestLimitSeconds s, leave to the release gate: $($late -join ', ')" }
        return @{ Code = 0; Note = $note; Text = '' }
    } finally { Pop-Location }
}

function Test-DotnetPart($Part, [string]$Name) {
    if (-not (Get-Command dotnet -ErrorAction SilentlyContinue)) { return @{ Code = 2; Note = 'the .NET SDK is not installed'; Text = '' } }
    $out = & dotnet build $Part.Project -c Debug -o (Join-Path $work $Name) --nologo -v quiet --configfile (Join-Path $Part.Dir 'nuget.config') 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0) { return @{ Code = 0; Note = 'compiled'; Text = '' } }
    $errors = @($out -split "`r?`n" | Where-Object { $_ -match ': error ' } | ForEach-Object { $_.Trim() } | Sort-Object -Unique)
    @{ Code = 1; Note = "does not compile, $($errors.Count) errors"; Text = $(if ($errors) { $errors -join "`n" } else { $out }) }
}

# --- run ---------------------------------------------------------------------------------------------
# The same toolchain and target as build.ps1 and the release.
$saved = @{}; foreach ($k in 'GOTOOLCHAIN', 'GOOS', 'GOARCH', 'CGO_ENABLED') { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
if ((Get-Content -LiteralPath "$root\go.mod" -Raw) -match '(?m)^toolchain\s+(go\S+)\s*$') { $env:GOTOOLCHAIN = $Matches[1] }
$env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
$worst = 0; $notes = [System.Collections.Generic.List[string]]::new()
try {
    foreach ($name in $parts.Keys) {
        $part = $parts[$name]
        $now = Get-HashMap $part.Files
        $before = $state[$name]
        $changed = if ($before) {
            @($now.Keys | Where-Object { $before[$_] -ne $now[$_] }) + @($before.Keys | Where-Object { -not $now.ContainsKey($_) })
        } else { @($now.Keys) }
        if (-not $changed.Count) { continue }
        $t = Get-Date
        $r = if ($part.Kind -eq 'go') { Test-GoPart $part $changed (-not $before) } else { Test-DotnetPart $part $name }
        $seconds = ((Get-Date) - $t).TotalSeconds.ToString('0.0', [cultureinfo]::InvariantCulture)
        if ($r.Text) { (($r.Text.TrimEnd() -split "`r?`n") | Select-Object -First 60) -join "`n" | Write-Host }
        $notes.Add("${name}: $($r.Note), $($changed.Count) changed files, $seconds s")
        if ($r.Code -eq 0) { $state[$name] = $now } elseif ($worst -ne 1) { $worst = $r.Code }
    }
} finally {
    foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    $state | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $statePath -Encoding utf8NoBOM
}
$word = @('PASS', 'FAIL', 'COULD NOT VERIFY')[$worst]
if (-not $notes.Count) { $notes.Add('nothing changed since the last green run') }
$total = ((Get-Date) - $started).TotalSeconds.ToString('0.0', [cultureinfo]::InvariantCulture)
Write-Host "compile-check: $word ($($notes -join '; '); $total s in all)"
exit $worst
