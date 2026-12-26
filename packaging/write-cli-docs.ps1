#Requires -Version 7.0
<#
.SYNOPSIS
  Writes docs/CLI.md from docs/cli-commands.json, or checks that the committed copy is current (SP-0220).

.DESCRIPTION
  docs/CLI.md is a render target (APP-COMMANDS rule 20): the command table, each command's synopsis, risk,
  exit codes and its cmd and PowerShell examples, all taken from the manifest. It is never edited by hand;
  change docs/cli-commands.json and run this script. The text around the tables - how a command is answered,
  the exit-code and risk vocabulary - is fixed here, and the counts and the lists in it are computed.

    (no switch)  writes docs/CLI.md (UTF-8 without BOM, LF line ends) and prints what it wrote.
    -Check       writes nothing. Prints one "  FAIL  <reason>" line per defect and a last verdict line:
                   manifest   docs/cli-commands.json parses, carries the members of APP-COMMANDS rule 18, and
                              equals cmd/filedo/cli-commands.json byte for byte (the copy filedo.exe embeds)
                   render     docs/CLI.md equals what this script would write now (line ends compared as LF)
                   guides     docs/guides/commands.html and its de and fr pages name every command of the
                              manifest (the text "filedo <command>", or "filedo_win.exe <command>" for the
                              developer tooling), so a verb cannot be added to the manifest and left off the site

  Exit code (CHECK-VERDICT): 0 = written, or current under -Check; 1 = -Check found a defect; 2 = could not
  verify (a file is missing or does not parse). The last line is the verdict.

.PARAMETER Check
  Compare instead of write (see above).
#>
[CmdletBinding()]
param([switch]$Check)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
$manifestPath = Join-Path $root 'docs\cli-commands.json'
$catalogPath = Join-Path $root 'catalog\commands.json'
$embeddedPath = Join-Path $root 'cmd\filedo\cli-commands.json'
$outPath = Join-Path $root 'docs\CLI.md'
$guidePages = @('docs\guides\commands.html', 'docs\de\guides\commands.html', 'docs\fr\guides\commands.html')

function Stop-Unverified([string]$why) {
    Write-Host "cli-docs: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}

$missing = @(Get-FileDoMissingPath -Path $manifestPath, $embeddedPath, $catalogPath -PathType Leaf)
if ($missing.Count) { Stop-Unverified "$([IO.Path]::GetRelativePath($root, $missing[0])) is missing" }
try {
    $manifest = [IO.File]::ReadAllText($manifestPath, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json
} catch {
    Stop-Unverified "docs/cli-commands.json does not parse: $($_.Exception.Message)"
}
try {
    $reasons = @(([IO.File]::ReadAllText($catalogPath, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json).reasonCatalog)
} catch {
    Stop-Unverified "catalog/commands.json has no readable reasonCatalog: $($_.Exception.Message)"
}

$failures = [System.Collections.Generic.List[string]]::new()

# ---- manifest ---------------------------------------------------------------------
foreach ($m in 'schemaVersion', 'product', 'exe', 'cliVersion', 'commands') {
    if (-not $manifest.PSObject.Properties[$m]) { $failures.Add("manifest has no '$m' member (APP-COMMANDS rule 18)") }
}
if ($failures.Count) { $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }; Write-Host "cli-docs: FAIL ($($failures.Count) problems)" -ForegroundColor Red; exit 1 }

$entryMembers = 'name', 'aliases', 'summary', 'synopsis', 'args', 'returns', 'risk', 'coldStart', 'wait', 'timeoutMs',
    'interactive', 'idempotent', 'exitCodes', 'examples', 'since'
$commands = @($manifest.commands)
foreach ($c in $commands) {
    foreach ($m in $entryMembers) {
        if (-not $c.PSObject.Properties[$m]) { $failures.Add("command '$($c.name)' has no '$m' member (APP-COMMANDS rule 18)") }
    }
}
$manifestHash = Get-FileDoSha256 -Path $manifestPath -Upper
$embeddedHash = Get-FileDoSha256 -Path $embeddedPath -Upper
if ($manifestHash -ne $embeddedHash) { $failures.Add('docs/cli-commands.json and cmd/filedo/cli-commands.json differ (filedo.exe embeds the second; copy the first over it)') }
if ($failures.Count) { $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }; Write-Host "cli-docs: FAIL ($($failures.Count) problems)" -ForegroundColor Red; exit 1 }

# ---- render -----------------------------------------------------------------------
function Cell([object]$text) { return ([string]$text) -replace '\|', '\|' -replace "`r?`n", ' ' }
function Seconds([int]$ms) { if ($ms -le 0) { return 'no bound' }; if ($ms % 1000 -eq 0) { return "$($ms / 1000) s" } else { return "$ms ms" } }
function Own([object]$c) { return ($c.PSObject.Properties['exe'] -and [string]$c.exe -ne [string]$manifest.exe) }
function IsDeveloper([object]$c) { return ($c.PSObject.Properties['audience'] -and [string]$c.audience -eq 'developer') }
function Spelling([object]$c) {
    if (Own $c) { return "$([IO.Path]::GetFileNameWithoutExtension([string]$c.exe)).exe $($c.name)" }
    return "filedo $($c.name)"
}
function FormatAlias([object]$a, [string]$defaultExe) {
    if ($a -is [string]) {
        if ($a -eq '') { return '(no arguments)' }
        return "``$a``"
    }
    $sp = [string]$a.spelling
    $label = if ($sp -eq '') { '(no arguments)' } else { "``$sp``" }
    $notes = [System.Collections.Generic.List[string]]::new()
    if ($a.PSObject.Properties['exe'] -and [string]$a.exe -and [string]$a.exe -ne $defaultExe) {
        $notes.Add([string]$a.exe)
    }
    if ($a.PSObject.Properties['implies'] -and @($a.implies).Count) {
        $notes.Add("implies ``$(@($a.implies) -join ' ')``")
    }
    if ($a.PSObject.Properties['answers'] -and $a.answers -eq $false) {
        $notes.Add('no answer')
    }
    if ($a.PSObject.Properties['legacy'] -and $a.legacy -eq $true) {
        $notes.Add('legacy')
    }
    if ($notes.Count) { return "$label ($($notes -join ', '))" }
    return $label
}

$coldText = @{
    start   = 'starts FileDO, then asks it'
    oneshot = 'does the work on the spot'
    refuse  = 'refuses: exit 11, reason `not-running`'
}
$riskText = [ordered]@{
    'safe'             = 'changes only FileDO''s own windows and runs and reads nothing of yours'
    'reads-user-data'  = 'puts something of yours - screen content, the clipboard, file contents or file names - into its answer or into a file the caller names'
    'writes-user-data' = 'creates, changes or deletes your files or settings outside FileDO''s own data folder, or acts inside another program'
    'leaves-machine'   = 'sends anything off this computer'
}
# String keys on purpose: an ordered dictionary indexed by an integer reads a position, not a key.
# Exit codes are worded once: the labels of catalog/i18n/en.json, the words and notes of catalog/commands.json.
$catalog = [IO.File]::ReadAllText($catalogPath, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json
$exitLabels = ([IO.File]::ReadAllText((Join-Path $root 'catalog\i18n\en.json'), [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json).exitCodes

# 0, 1, 2, 10, 11, 12 -> "0-2, 10-12"
function CodeList([object[]]$codes) {
    $n = @($codes | ForEach-Object { [int]$_ } | Sort-Object)
    $parts = [System.Collections.Generic.List[string]]::new()
    for ($i = 0; $i -lt $n.Count; $i++) {
        $j = $i
        while ($j + 1 -lt $n.Count -and $n[$j + 1] -eq $n[$j] + 1) { $j++ }
        if ($j - $i -ge 2) { $parts.Add("$($n[$i])-$($n[$j])"); $i = $j } else { $parts.Add([string]$n[$i]) }
    }
    return $parts -join ', '
}

$userCommands = @($commands | Where-Object { -not (IsDeveloper $_) })
$devCommands = @($commands | Where-Object { IsDeveloper $_ })
$families = if ($manifest.PSObject.Properties['families']) { @($manifest.families) } else { @() }

$sb = [System.Text.StringBuilder]::new()
function Line([string]$s = '') { [void]$sb.Append($s).Append("`n") }

function RenderCommandSection([object]$c) {
    Line "### ``$(Spelling $c)``"
    Line
    Line (Cell $c.summary)
    Line
    Line "- **Synopsis:** ``$($c.synopsis)``"
    Line "- **Risk:** $($c.risk) - $($riskText[[string]$c.risk])"
    $cold = $coldText[[string]$c.coldStart]
    if (-not $cold) { $cold = [string]$c.coldStart }
    Line "- **With no window program running:** $cold"
    if ([int]$c.timeoutMs -le 0) { Line "- **Waits for:** $($c.wait), no bound of its own" }
    else { Line "- **Waits for:** $($c.wait), at most $(Seconds ([int]$c.timeoutMs))" }
    if ($c.idempotent) { Line '- **Repeat after exit 2:** safe, a second run leaves the same state as one' }
    else { Line '- **Repeat after exit 2:** not safe, a second run may repeat the work' }
    if ($c.interactive) { Line '- **Interactive:** yes, it waits for the person' }
    if ($c.PSObject.Properties['defaultFor'] -and [string]$c.defaultFor) { Line "- **Default verb for:** ``$($c.defaultFor)`` (or just a path)" }
    if ($c.PSObject.Properties['forward'] -and [string]$c.forward -eq 'never') { Line '- **Process:** runs in the receiving process (`forward: never`), never through the running window' }
    if (IsDeveloper $c) { Line '- **Audience:** developer (listed by `filedo commands --developer` and `filedo commands --json`)' }
    if (Own $c) {
        if (IsDeveloper $c) { Line "- **Run by:** ``$($c.exe)`` itself, in its own process and never through the running window; developer tooling" }
        else { Line "- **Run by:** ``$($c.exe)`` itself, in its own process (one window per target)" }
    }
    $aliases = @($c.aliases)
    if ($aliases.Count) {
        $cmdExe = if ($c.PSObject.Properties['exe'] -and [string]$c.exe) { [string]$c.exe } else { [string]$manifest.exe }
        # Only an alias marked legacy is an older, kept spelling; any other alias gets the neutral label.
        $isLegacy = { param($a) ($a -isnot [string]) -and ($a.PSObject.Properties['legacy'] -and $a.legacy -eq $true) }
        $kept = @($aliases | Where-Object { & $isLegacy $_ })
        $plain = @($aliases | Where-Object { -not (& $isLegacy $_) })
        if ($plain.Count) {
            $shownPlain = @($plain | ForEach-Object { FormatAlias $_ $cmdExe })
            Line "- **Aliases:** $($shownPlain -join ', ')"
        }
        if ($kept.Count) {
            $shown = @($kept | ForEach-Object { FormatAlias $_ $cmdExe })
            Line "- **Kept spellings:** $($shown -join ', ') - older forms that still start the same thing"
        }
    }
    if ($c.PSObject.Properties['deprecated'] -and $c.deprecated) { Line "- **Deprecated:** $($c.deprecated)" }
    Line "- **Since:** command set $($c.since)"
    Line

    $cargs = @($c.args)
    if ($cargs.Count) {
        Line '| Option | Kind | Required | Default | Meaning |'
        Line '| --- | --- | --- | --- | --- |'
        foreach ($a in $cargs) {
            $kind = [string]$a.kind
            if ($a.PSObject.Properties['values'] -and @($a.values).Count) { $kind = "${kind}: $(@($a.values) -join ', ')" }
            $def = ''
            if ($a.PSObject.Properties['default']) { $def = ([string]$a.default).ToLowerInvariant() }
            $req = if ($a.required) { 'yes' } else { 'no' }
            Line "| ``--$($a.name)`` | $(Cell $kind) | $req | $(Cell $def) | $(Cell $a.description) |"
        }
        Line
    }
    $rets = @($c.returns)
    if ($rets.Count) {
        Line 'Answer (`data`):'
        Line
        Line '| Key | Kind | Meaning |'
        Line '| --- | --- | --- |'
        foreach ($r in $rets) { Line "| ``$($r.name)`` | $($r.kind) | $(Cell $r.description) |" }
        Line
    }
    Line '| Exit code | Meaning |'
    Line '| --- | --- |'
    foreach ($e in @($c.exitCodes)) { Line "| $($e.code) | $(Cell $e.meaning) |" }
    Line

    foreach ($x in @($c.examples)) {
        Line "Example ($($x.shell)):"
        Line
        Line ('```' + $(if ($x.shell -eq 'powershell') { 'powershell' } else { 'bat' }))
        Line ([string]$x.line)
        Line '```'
        Line
        Line "Expect: $($x.expect)."
        Line
    }
}

Line '# FileDO commands'
Line
Line '> This file is generated from [cli-commands.json](cli-commands.json) by `packaging/write-cli-docs.ps1`. Do not edit it by hand: change the manifest and run the script.'
Line
$userFiledo = @($userCommands | Where-Object { -not (Own $_) }).Count
$userWin = $userCommands.Count - $userFiledo
$winPart = if ($userWin -gt 0) { " ($userFiledo on ``filedo.exe``, $userWin on ``filedo_win.exe``)" } else { ' that ``filedo.exe`` answers, most of them by asking the running window program' }
Line "FileDO answers commands from scripts, scheduled tasks, shortcuts and development tools. Type ``filedo <command>`` in cmd or PowerShell. Command set version **$($manifest.cliVersion)**: $($userCommands.Count) user commands$winPart, $($devCommands.Count) developer tools that ``filedo_win.exe`` runs in its own process, and $($families.Count) non-forwarded console families."
Line
Line 'To see what a FileDO on a machine can be asked, run `filedo commands --json`. It prints the manifest as shipped, starts no window, and is the same list as this file.'
Line
Line '## How a command is answered'
Line
Line '- `filedo.exe` carries the command to the FileDO window program (`filedo_win.exe`: the main window, the Disk Manager and the tray icon) when it is running. The carrying is a local pipe that only your own Windows account, in your own session, can reach - never the network. The running copy does the work and answers; `filedo` prints the answer and exits with its exit code.'
Line '- With no window program running, each command''s own rule decides, as the table says: start it and ask it, do the work on the spot, or refuse with exit 11.'
Line '- Add `--json` to get the answer as one JSON line with `command`, `verdict`, `exitCode`, `status`, `reason`, `message` and operation-specific `data` (plus `numbers`, `items`, `filesLeft`, `reports` on console operations). In text mode, console operations end with `Result: <command> | <Verdict> (exit <N>[, reason: <r>])`.'
Line '- A command waits for the answer for at most its time bound. If the bound passes, `filedo` exits 2 and the running copy may still be working; it never reports a command done that it did not see end.'
Line '- One command is answered at a time. A second caller meets exit 11 (busy) when the first has not finished.'
Line '- FileDO''s console verbs - `filedo C: info`, `filedo copy`, `filedo vd mount` and the rest of `filedo -?` - are listed under Command families below and share this same unified exit-code table, `--json` shape and `history.json` outcome fields (`command`, `exitCode`, `verdict`, `reason`, `targetKind`, `success`).'
Line
Line '## Commands'
Line
Line '| Command | What it does | Risk | With no window program running | Time bound |'
Line '| --- | --- | --- | --- | --- |'
foreach ($c in $userCommands) {
    $cold = $coldText[[string]$c.coldStart]
    if (-not $cold) { $cold = [string]$c.coldStart }
    Line "| ``$(Cell (Spelling $c))`` | $(Cell $c.summary) | $($c.risk) | $cold | $(Seconds ([int]$c.timeoutMs)) |"
}
Line

foreach ($c in $userCommands) {
    RenderCommandSection $c
}

if ($devCommands.Count) {
    Line '## Developer tools'
    Line
    Line 'Hidden from plain `filedo commands`; pass `filedo commands --developer` or `filedo commands --json` to list them.'
    Line
    Line '| Command | What it does | Risk | With no window program running | Time bound |'
    Line '| --- | --- | --- | --- | --- |'
    foreach ($c in $devCommands) {
        $cold = $coldText[[string]$c.coldStart]
        if (-not $cold) { $cold = [string]$c.coldStart }
        Line "| ``$(Cell (Spelling $c))`` | $(Cell $c.summary) | $($c.risk) | $cold | $(Seconds ([int]$c.timeoutMs)) |"
    }
    Line

    foreach ($c in $devCommands) {
        RenderCommandSection $c
    }
}

if ($families.Count) {
    Line '## Command families'
    Line
    Line 'These grammars are not forwarded through the running window program; each runs in `filedo.exe` and shares the unified exit-code vocabulary, `--json` answer shape and `history.json` outcome schema.'
    Line
    foreach ($f in $families) {
        Line "### ``$($f.name)``"
        Line
        Line (Cell $f.summary)
        Line
        Line "- **Executable:** ``$($f.exe)``"
        Line "- **Usage:** ``$($f.help)``"
        Line "- **Exit contract:** $($f.exitContract)"
        Line "- **Event contract:** $($f.eventContract)"
        Line
        if ($f.PSObject.Properties['operations'] -and @($f.operations).Count) {
            Line '| Operation | Synopsis | Options | What it does | Exit codes |'
            Line '| --- | --- | --- | --- | --- |'
            foreach ($op in @($f.operations)) {
                $opts = if ($op.PSObject.Properties['options'] -and @($op.options).Count) { (@($op.options) | ForEach-Object { "``$_``" }) -join ', ' } else { '-' }
                Line "| ``$(Cell $op.name)`` | ``$(Cell $op.synopsis)`` | $opts | $(Cell $op.summary) | $(CodeList @($op.exitCodes)) |"
            }
            Line
            # What a code says about this command in particular; the manifest carries the numbers only (FILEDO-0968).
            $own = @($catalog.commands | Where-Object { $_.family -eq $f.name } | ForEach-Object {
                    $name = $_.name
                    $_.exitCodes | Where-Object { $_.PSObject.Properties['meaning'] -and $_.meaning } |
                        ForEach-Object { "| ``$(Cell $name)`` | $($_.code) | $(Cell $_.meaning) |" }
                })
            if ($own.Count) {
                Line 'What a code means for one operation. Every other code has the meaning of the table under Exit codes.'
                Line
                Line '| Operation | Exit code | Meaning |'
                Line '| --- | --- | --- |'
                foreach ($row in $own) { Line $row }
                Line
            }
        }
    }
}



# Shared switches are catalog data, not manifest data: read them from the catalog and its English sidecar.
$enCliPath = Join-Path $root 'catalog\i18n\en.json'
$enCli = [IO.File]::ReadAllText($enCliPath, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json
$sharedOpts = @(([IO.File]::ReadAllText($catalogPath, [Text.UTF8Encoding]::new($false)) | ConvertFrom-Json).sharedOptions)
Line '## Shared options'
Line
Line 'Switches that more than one command accepts. `filedo -?` and `filedo help` list all of them; a command''s own help card lists the ones it takes.'
Line
Line '| Switch | Kind | Meaning |'
Line '| --- | --- | --- |'
foreach ($so in $sharedOpts) {
    $soText = $enCli.sharedOptions.PSObject.Properties[[string]$so.id].Value
    Line "| ``$(Cell $so.spelling)`` | $(Cell $so.kind) | $(Cell $soText.tooltip) |"
}
Line

Line '## Exit codes'
Line
Line 'Every FileDO command - forwarded window commands, target-first operations, `fdsec` and `vd` - returns a code from one unified vocabulary:'
Line
Line '`filedo help exit-codes` prints this table, with `--json` too.'
Line
Line '| Code | Verdict | Meaning |'
Line '| --- | --- | --- |'
foreach ($ec in @($catalog.exitCodeCatalog | Sort-Object { [int]$_.code })) {
    Line "| $($ec.code) | $($ec.verdict) | $(Cell $exitLabels.PSObject.Properties[[string]$ec.code].Value) |"
}
Line
foreach ($note in @($catalog.exitCodeNotes)) { Line "- $note" }
Line
Line '## Answers and console behaviour'
Line
Line '- A read-only question such as `vd status` answers `Passed` while a holder or a state in its answer is `unknown`: the verdict word is about the question asked, not about the disk.'
Line '- A second Ctrl+C within 3 seconds ends the program at once with 2, `Not proven`, not 16: a forced exit proves nothing. A defect the run had already found is kept, and the run then ends with 1, `Failed`.'
Line '- App commands print their answer without a header and without a `Result:` line. `hist` and `help` print no `Result:` line either, but keep the usual header and `Finish:` line, which `--quiet` removes.'
Line '- `--quiet` is the common switch that shortens console text. Some verbs also keep their older words: `quiet`, `q`, `short`, `s` and `--summary`, each only on the verbs that list it. `nohist` is the word spelling of `--no-history`: it keeps a run out of the history and does not change the text. There is no common `--verbose`.'
Line '- `check` has its own `--quiet`, `--verbose` and `--precount` switches. Each option of `check` can also be set by a `FILEDO_CHECK_*` environment variable, such as `FILEDO_CHECK_QUIET=1`, `FILEDO_CHECK_VERBOSE=1` and `FILEDO_CHECK_PRECOUNT=0`; an option on the command line wins over the variable.'
Line
Line 'A `--json` answer has one of three shapes:'
Line
Line '| Shape | Who gives it | Members |'
Line '| --- | --- | --- |'
Line '| A run | console operations, `vd`, `fdsec`, `query`, `hist`, `help` | `schemaVersion`, `command`, `status`, `verdict`, `exitCode`, `elapsedMs`, and when they apply `reason`, `message`, `startedAt`, `finishedAt`, `numbers`, `artifacts`, `undo`, `next`, `items`, `moreItems`, `data`, `filesLeft`, `reports`, `detailFile` |'
Line '| An app command | the commands of the table above, such as `status` or `version` | `schemaVersion`, `requestId`, `command`, `status`, `verdict`, `exitCode`, and when they apply `reason`, `message`, `data` |'
Line '| The command list | `commands --json` | `schemaVersion`, `product`, `exe`, `cliVersion`, `families`, `commands` |'
Line
Line 'A value in `numbers` is not always a number: it may hold words, such as the file system or the volume name in the answer of `info`.'
Line
# The members of `data`, `numbers` and `items`, per command, are catalog data (FILEDO-1316).
Line '## Answer fields'
Line
Line 'The members of `data`, `numbers` and `items[]` of a `--json` answer. A member is present only when it applies to the run. A name with `[]` is a member of each element of a list. The common members can stand in the answer of any command below.'
Line
foreach ($cmd in $catalog.answerFields.PSObject.Properties) {
    Line $(if ($cmd.Name -eq 'common') { '### Common members' } else { "### Answer of ``filedo $($cmd.Name)``" })
    Line
    if ($cmd.Value.PSObject.Properties['sameAs']) {
        Line "The same members as the answer of ``filedo $($cmd.Value.sameAs)``."
        Line
        continue
    }
    if (-not @($cmd.Value.PSObject.Properties).Count) {
        Line 'The answer has no `data`, `numbers` or `items` members of its own.'
        Line
        continue
    }
    Line '| Member | Meaning |'
    Line '| --- | --- |'
    foreach ($section in @(@('numbers', 'numbers.'), @('data', 'data.'), @('items', 'items[].'))) {
        $members = $cmd.Value.PSObject.Properties[$section[0]]
        if (-not $members) { continue }
        foreach ($f in $members.Value.PSObject.Properties) { Line "| ``$($section[1])$($f.Name)`` | $(Cell $f.Value) |" }
    }
    Line
    if ($cmd.Value.PSObject.Properties['open']) {
        foreach ($at in @($cmd.Value.open)) {
            Line "The member names below ``data.$at`` come from the run itself."
            Line
        }
    }
    if ($cmd.Value.PSObject.Properties['recursive']) {
        foreach ($at in @($cmd.Value.recursive)) {
            Line "Each element of ``data.$at[]`` is a node of the same shape as the list it stands in."
            Line
        }
    }
    if ($cmd.Value.PSObject.Properties['repeatedIn']) {
        foreach ($at in @($cmd.Value.repeatedIn)) {
            Line "Each element of ``data.$at`` also carries the ``data`` members above that describe one part."
            Line
        }
    }
}

Line '## Reason tokens'
Line
Line 'The short fixed words FileDO writes where an answer, an event or a report says why. `filedo help reasons` prints the same list, with `--json` too. The list is kept in `catalog/commands.json`.'
Line
Line '| Token | Meaning |'
Line '| --- | --- |'
foreach ($r in $reasons) { Line "| ``$($r.token)`` | $(Cell $r.meaning) |" }
Line
Line '## Risk classes and the one setting'
Line
Line 'Every command declares one risk class, and the class decides who may ask.'
Line
Line '| Risk | What a command of this class does | Commands in this set |'
Line '| --- | --- | --- |'
foreach ($k in $riskText.Keys) {
    $names = @($commands | Where-Object { [string]$_.risk -eq $k } | ForEach-Object { "``$(Spelling $_)``" })
    $list = if ($names.Count) { $names -join ', ' } else { 'none' }
    Line "| $k | $($riskText[$k]) | $(Cell $list) |"
}
Line
Line 'A `safe` command is always accepted. A command of any other class that goes through the running window program is refused with exit 12 until the person turns on one setting: **Let other programs ask FileDO to work with my files, screen, clipboard or the network**, in Settings under "Windows and window positions". The setting is off until the person turns it on, and no command can change it. `filedo status` reports whether it is on.'
Line

$text = $sb.ToString()

# ---- compare or write ---------------------------------------------------------------
if (-not $Check) {
    [IO.File]::WriteAllText($outPath, $text, [Text.UTF8Encoding]::new($false))
    Write-Host "cli-docs: wrote docs/CLI.md ($($commands.Count) commands, $($text.Split("`n").Count - 1) lines)" -ForegroundColor Green
    exit 0
}

$missing = @(Get-FileDoMissingPath -Path (@($outPath) + @($guidePages | ForEach-Object { Join-Path $root $_ })) -PathType Leaf)
if ($missing -contains $outPath) {
    $failures.Add('docs/CLI.md does not exist (run packaging/write-cli-docs.ps1)')
} else {
    $have = ([IO.File]::ReadAllText($outPath, [Text.UTF8Encoding]::new($false))) -replace "`r`n", "`n"
    if ($have -ne $text) { $failures.Add('docs/CLI.md is stale: it differs from what docs/cli-commands.json renders to (run packaging/write-cli-docs.ps1)') }
}

foreach ($rel in $guidePages) {
    $page = Join-Path $root $rel
    if ($missing -contains $page) { $failures.Add("$($rel -replace '\\', '/') does not exist (the commands guide has a page in en, de and fr)"); continue }
    $html = [IO.File]::ReadAllText($page, [Text.UTF8Encoding]::new($false))
    foreach ($c in $commands) {
        $want = Spelling $c
        if (-not $html.Contains($want)) { $failures.Add("$($rel -replace '\\', '/') does not name the command '$want'") }
    }
}

if ($failures.Count) {
    $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
    Write-Host "cli-docs: FAIL ($($failures.Count) problems)" -ForegroundColor Red
    exit 1
}
Write-Host "cli-docs: PASS ($($commands.Count) commands, docs/CLI.md current, $($guidePages.Count) guide pages name them all)" -ForegroundColor Green
exit 0
