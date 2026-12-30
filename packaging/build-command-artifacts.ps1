#Requires -Version 7.0
<#
.SYNOPSIS
  Projects docs/cli-commands.json and cmd/filedo/cli-commands.json from catalog/commands.json + catalog/i18n/en.json, and regenerates docs/CLI.md.

.DESCRIPTION
  Reads the central command metadata database (catalog/commands.json) and English prose sidecar
  (catalog/i18n/en.json) and produces the compact APP-COMMANDS 0.6 discovery manifest in both
  docs/cli-commands.json and cmd/filedo/cli-commands.json, then runs packaging/write-cli-docs.ps1.

    (no switch)  writes the code artifacts only: docs/cli-commands.json, cmd/filedo/cli-commands.json,
                 cmd/filedo/command_catalog_gen.go, thinclient/thin_verbs_gen.h, cmd/filedo/command-help.json,
                 the gzip copies filedo.exe embeds (cli-commands.json.gz, command-help.json.gz) and docs/CLI.md.
                 Published documentation is closed between releases, so no published page is touched (FILEDO-1294).
    -Published   the full generation, for release preparation: the above, then the README command tables
                 (write-readme-commands.ps1) and the site command pages (write-cli-reference.ps1,
                 write-site-commands.ps1).
    -Check       writes nothing; verifies all generated manifest, Go catalog, thin-client header, and help JSON
                 artifacts match the current catalog. The published pages are judged by check-internal-docs.ps1,
                 so -Check refuses -Published.

  Exit code (CHECK-VERDICT): 0 = written/current, 1 = projection drift, 2 = could not verify.
#>
[CmdletBinding()]
param(
    [switch]$Check,
    [switch]$Published,
    [string]$CatalogDir
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
if (-not $CatalogDir) { $CatalogDir = Join-Path $root 'catalog' }
$commandsPath = Join-Path $CatalogDir 'commands.json'
$enPath = Join-Path $CatalogDir 'i18n\en.json'
$docsManifestPath = Join-Path $root 'docs\cli-commands.json'
$embeddedManifestPath = Join-Path $root 'cmd\filedo\cli-commands.json'
$genGoPath = Join-Path $root 'cmd\filedo\command_catalog_gen.go'
$thinVerbsHeaderPath = Join-Path $root 'thinclient\thin_verbs_gen.h'
$helpJsonPath = Join-Path $root 'cmd\filedo\command-help.json'
$utf8NoBom = [Text.UTF8Encoding]::new($false)

# filedo.exe embeds the gzip copies (FILEDO-1643), not the plain JSON. A copy is judged and rewritten by what it
# unpacks to: the compressed bytes may differ between .NET versions.
function Read-GzipText([string]$path) {
    $in = [IO.File]::OpenRead($path)
    try {
        $gz = [IO.Compression.GZipStream]::new($in, [IO.Compression.CompressionMode]::Decompress)
        try {
            $out = [IO.MemoryStream]::new()
            $gz.CopyTo($out)
            $utf8NoBom.GetString($out.ToArray())
        } finally { $gz.Dispose() }
    } finally { $in.Dispose() }
}

function Write-GzipText([string]$path, [string]$text) {
    if ((Test-Path -LiteralPath $path -PathType Leaf) -and ((Read-GzipText $path) -ceq $text)) { return }
    $bytes = $utf8NoBom.GetBytes($text)
    $out = [IO.MemoryStream]::new()
    $gz = [IO.Compression.GZipStream]::new($out, [IO.Compression.CompressionLevel]::SmallestSize, $true)
    try { $gz.Write($bytes, 0, $bytes.Length) } finally { $gz.Dispose() }
    [IO.File]::WriteAllBytes($path, $out.ToArray())
}

function Stop-Unverified([string]$why) {
    Write-Host "command-artifacts: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}

if ($Check -and $Published) { Stop-Unverified '-Check does not judge published pages; run check-internal-docs.ps1 for them' }

$missingInputs = @(Get-FileDoMissingPath -Path @($commandsPath, $enPath))
foreach ($p in @($commandsPath, $enPath)) {
    if ($p -in $missingInputs) {
        Stop-Unverified "$([IO.Path]::GetRelativePath($root, $p)) is missing"
    }
}

try {
    $cat = [IO.File]::ReadAllText($commandsPath, $utf8NoBom) | ConvertFrom-Json
    $en = [IO.File]::ReadAllText($enPath, $utf8NoBom) | ConvertFrom-Json
} catch {
    Stop-Unverified "catalog JSON parse failed: $($_.Exception.Message)"
}

function To-JsonArray([object]$items) {
    $list = [System.Collections.Generic.List[object]]::new()
    if ($null -ne $items) {
        foreach ($item in @($items)) {
            if ($null -ne $item) { $list.Add($item) }
        }
    }
    return ,($list.ToArray())
}

$projectedFamilies = [System.Collections.Generic.List[object]]::new()
$totalFamilyOps = 0

foreach ($fam in @($cat.families)) {
    $fname = [string]$fam.name
    $famText = $en.families.PSObject.Properties[$fname]
    if (-not $famText) { Stop-Unverified "en.json is missing families.$fname" }
    $ops = [System.Collections.Generic.List[object]]::new()
    foreach ($cmd in @($cat.commands)) {
        if ([string]$cmd.family -ne $fname) { continue }
        $cid = [string]$cmd.id
        $ctext = $en.commands.PSObject.Properties[$cid]
        if (-not $ctext) { Stop-Unverified "en.json is missing commands.$cid" }
        $opObj = [ordered]@{
            name         = [string]$cmd.name
            aliases      = To-JsonArray $cmd.aliases
            summary      = [string]$ctext.Value.summary
            synopsis     = [string]$cmd.synopsis
            options      = To-JsonArray $cmd.manifestOptions
            supportsJson = [bool]$cmd.capabilities.supportsJson
            exitCodes    = [int[]]@($cmd.exitCodes | ForEach-Object { [int]$_.code })
        }
        if ($fname -eq 'query' -and $cmd.PSObject.Properties['since'] -and [string]$cmd.since) {
            $opObj['since'] = [string]$cmd.since
        }
        $ops.Add($opObj)
        $totalFamilyOps++
    }
    $projectedFamilies.Add([ordered]@{
        name          = $fname
        summary       = [string]$famText.Value.summary
        exe           = [string]$fam.exe
        help          = [string]$fam.help
        exitContract  = [string]$fam.exitContract
        eventContract = [string]$fam.eventContract
        operations    = $ops.ToArray()
    })
}

$projectedCommands = [System.Collections.Generic.List[object]]::new()
foreach ($cmd in @($cat.commands)) {
    if ([string]$cmd.family -notin @('app', 'developer')) { continue }
    $cid = [string]$cmd.id
    $ctext = $en.commands.PSObject.Properties[$cid]
    if (-not $ctext) { Stop-Unverified "en.json is missing commands.$cid" }
    if (-not $cmd.PSObject.Properties['appCommand'] -or $null -eq $cmd.appCommand) {
        Stop-Unverified "commands.$cid is missing appCommand metadata"
    }
    $ac = $cmd.appCommand
    $exits = [System.Collections.Generic.List[object]]::new()
    foreach ($e in @($cmd.exitCodes)) {
        $exits.Add([ordered]@{
            code    = [int]$e.code
            meaning = [string]$e.meaning
        })
    }
    $examples = [System.Collections.Generic.List[object]]::new()
    foreach ($x in @($cmd.examples)) {
        $examples.Add([ordered]@{
            shell  = [string]$x.shell
            line   = [string]$x.line
            expect = [string]$x.expect
        })
    }
    $obj = [ordered]@{
        name        = [string]$cmd.name
        aliases     = To-JsonArray $cmd.aliases
        summary     = [string]$ctext.Value.summary
        synopsis    = [string]$cmd.synopsis
        args        = To-JsonArray $ac.manifestArgs
        returns     = To-JsonArray $ac.returns
        risk        = [string]$cmd.safety.risk
    }
    if ([string]$cmd.audience -eq 'developer') { $obj['audience'] = 'developer' }
    if ($ac.PSObject.Properties['forward'] -and [string]$ac.forward) { $obj['forward'] = [string]$ac.forward }
    if ($ac.PSObject.Properties['defaultFor'] -and [string]$ac.defaultFor) { $obj['defaultFor'] = [string]$ac.defaultFor }
    $obj['coldStart']   = [string]$ac.coldStart
    $obj['wait']        = [string]$ac.wait
    $obj['timeoutMs']   = [int]$ac.timeoutMs
    $obj['interactive'] = [bool]$ac.interactive
    $obj['idempotent']  = [bool]$ac.idempotent
    $obj['exitCodes']   = $exits.ToArray()
    $obj['examples']    = $examples.ToArray()
    $obj['since']       = [string]$cmd.since
    if ($cmd.PSObject.Properties['exe'] -and [string]$cmd.exe -and [string]$cmd.exe -ne [string]$cat.exe) {
        $obj['exe'] = [string]$cmd.exe
    }
    $projectedCommands.Add($obj)
}

$manifestObj = [ordered]@{
    '$comment'      = [string]$cat.manifestComment
    schemaVersion   = [int]$cat.schemaVersion
    product         = [string]$cat.product
    exe             = [string]$cat.exe
    cliVersion      = [string]$cat.cliVersion
    families        = $projectedFamilies.ToArray()
    commands        = $projectedCommands.ToArray()
}

$projectedText = (($manifestObj | ConvertTo-Json -Depth 20) -replace "`r`n", "`n")
if (-not $projectedText.EndsWith("`n")) { $projectedText += "`n" }

# ---- Build cmd/filedo/command-help.json (English help catalog) --------------
$enTargetKinds = [System.Collections.Generic.List[object]]::new()
foreach ($tk in @($cat.targetKinds)) {
    $tkId = [string]$tk.id
    $tkText = $en.targetKinds.PSObject.Properties[$tkId]
    if (-not $tkText) { Stop-Unverified "en.json is missing targetKinds.$tkId" }
    $enTargetKinds.Add([ordered]@{
        id            = $tkId
        label         = [string]$tkText.Value.label
        description   = [string]$tkText.Value.description
        grammarPrefix = if ($tk.PSObject.Properties['grammarPrefix']) { $tk.grammarPrefix } else { $null }
        detectionRule = [string]$tk.detectionRule
        constraints   = To-JsonArray $tk.constraints
    })
}

$sharedOptById = @{}
$enSharedOptions = [System.Collections.Generic.List[object]]::new()
foreach ($so in @($cat.sharedOptions)) {
    $soId = [string]$so.id
    $soText = $en.sharedOptions.PSObject.Properties[$soId]
    if (-not $soText) { Stop-Unverified "en.json is missing sharedOptions.$soId" }
    $soEntry = [ordered]@{
        id            = $soId
        spelling      = [string]$so.spelling
        aliases       = To-JsonArray $so.aliases
        kind          = [string]$so.kind
        min           = $so.min
        max           = $so.max
        unit          = $so.unit
        values        = To-JsonArray $so.values
        default       = $so.default
        conflictsWith = To-JsonArray $so.conflictsWith
        requires      = To-JsonArray $so.requires
        label         = [string]$soText.Value.label
        tooltip       = [string]$soText.Value.tooltip
        help          = [string]$soText.Value.help
    }
    $sharedOptById[$soId] = $soEntry
    $enSharedOptions.Add($soEntry)
}

$enExitCodeMap = @{}
$enExitCodes = [System.Collections.Generic.List[object]]::new()
foreach ($ec in @($cat.exitCodeCatalog | Sort-Object { [int]$_.code })) {
    $codeNum = [int]$ec.code
    $codeStr = [string]$codeNum
    $ecText = $en.exitCodes.PSObject.Properties[$codeStr]
    $label = if ($ecText) { [string]$ecText.Value } else { [string]$ec.meaning }
    $enExitCodeMap[$codeStr] = $label
    $enExitCodes.Add([ordered]@{
        code    = $codeNum
        verdict = [string]$ec.verdict
        label   = $label
    })
}

$enSafetyBadges = [ordered]@{}
foreach ($prop in $en.safetyBadges.PSObject.Properties) {
    $enSafetyBadges[$prop.Name] = [string]$prop.Value
}

$groupOrder = @('check', 'copy', 'tidy', 'erase', 'protect', 'disks', 'tools')
$enGroups = [System.Collections.Generic.List[object]]::new()
foreach ($gid in $groupOrder) {
    $gProp = $en.groups.PSObject.Properties[$gid]
    if ($gProp) {
        $enGroups.Add([ordered]@{ id = $gid; label = [string]$gProp.Value })
    }
}

$enFamilies = [System.Collections.Generic.List[object]]::new()
foreach ($fam in @($cat.families)) {
    $fname = [string]$fam.name
    $famText = $en.families.PSObject.Properties[$fname]
    $enFamilies.Add([ordered]@{
        name    = $fname
        summary = if ($famText) { [string]$famText.Value.summary } else { '' }
        exe     = [string]$fam.exe
        help    = [string]$fam.help
    })
}

$enCommands = [System.Collections.Generic.List[object]]::new()
$cmdLookupByName = @{}
foreach ($cmd in @($cat.commands)) {
    $cid = [string]$cmd.id
    $ctext = $en.commands.PSObject.Properties[$cid]
    if (-not $ctext) { Stop-Unverified "en.json is missing commands.$cid" }
    $cv = $ctext.Value

    $aliasList = [System.Collections.Generic.List[string]]::new()
    foreach ($al in @($cmd.aliases)) {
        if ($al -is [string] -and $al) {
            $aliasList.Add($al)
        } elseif ($al -and $al.PSObject.Properties['spelling'] -and [string]$al.spelling) {
            $aliasList.Add([string]$al.spelling)
        }
    }

    $targetsList = [System.Collections.Generic.List[object]]::new()
    foreach ($t in @($cmd.targets)) {
        $targetsList.Add([ordered]@{
            kind        = [string]$t.kind
            role        = [string]$t.role
            cardinality = [string]$t.cardinality
            required    = [bool]$t.required
            constraints = To-JsonArray $t.constraints
        })
    }

    $paramsList = [System.Collections.Generic.List[object]]::new()
    foreach ($p in @($cmd.parameters)) {
        $pidName = [string]$p.id
        $pText = if ($cv.params -and $cv.params.PSObject.Properties[$pidName]) { $cv.params.$pidName } else { $null }
        $paramsList.Add([ordered]@{
            id               = $pidName
            spelling         = [string]$p.spelling
            aliases          = To-JsonArray $p.aliases
            position         = [string]$p.position
            kind             = [string]$p.kind
            min              = $p.min
            max              = $p.max
            unit             = $p.unit
            values           = To-JsonArray $p.values
            default          = $p.default
            required         = [bool]$p.required
            repeatable       = [bool]$p.repeatable
            conflictsWith    = To-JsonArray $p.conflictsWith
            requires         = To-JsonArray $p.requires
            appliesToTargets = To-JsonArray $p.appliesToTargets
            label            = if ($pText) { [string]$pText.label } else { [string]$p.spelling }
            tooltip          = if ($pText) { [string]$pText.tooltip } else { '' }
            help             = if ($pText) { [string]$pText.help } else { '' }
        })
    }

    $exitList = [System.Collections.Generic.List[object]]::new()
    foreach ($e in @($cmd.exitCodes)) {
        $codeStr = [string]([int]$e.code)
        $meaning = if ($e.PSObject.Properties['meaning'] -and [string]$e.meaning) {
            [string]$e.meaning
        } elseif ($enExitCodeMap.ContainsKey($codeStr)) {
            $enExitCodeMap[$codeStr]
        } else {
            ''
        }
        $exitList.Add([ordered]@{
            code    = [int]$e.code
            meaning = $meaning
        })
    }

    $exampleList = [System.Collections.Generic.List[object]]::new()
    foreach ($x in @($cmd.examples)) {
        $exampleList.Add([ordered]@{
            shell  = [string]$x.shell
            line   = [string]$x.line
            expect = [string]$x.expect
        })
    }

    $cmdObj = [ordered]@{
        id               = $cid
        name             = [string]$cmd.name
        family           = [string]$cmd.family
        group            = [string]$cmd.group
        grammar          = [string]$cmd.grammar
        aliases          = $aliasList.ToArray()
        exe              = [string]$cmd.exe
        audience         = [string]$cmd.audience
        synopsis         = [string]$cmd.synopsis
        short            = [string]$cv.short
        summary          = [string]$cv.summary
        whatItDoes       = [string]$cv.whatItDoes
        whenToUse        = [string]$cv.whenToUse
        whatItChanges    = [string]$cv.whatItChanges
        targets          = $targetsList.ToArray()
        sharedOptionRefs = To-JsonArray $cmd.sharedOptionRefs
        parameters       = $paramsList.ToArray()
        capabilities     = $cmd.capabilities
        safety           = $cmd.safety
        exitCodes        = $exitList.ToArray()
        examples         = $exampleList.ToArray()
    }
    $cmdLookupByName[[string]$cmd.name] = $cmdObj
    $enCommands.Add($cmdObj)
}

$helpCatalogObj = [ordered]@{
    schemaVersion = [int]$cat.schemaVersion
    product       = [string]$cat.product
    cliVersion    = [string]$cat.cliVersion
    targetKinds   = $enTargetKinds.ToArray()
    sharedOptions = $enSharedOptions.ToArray()
    exitCodes     = $enExitCodes.ToArray()
    safetyBadges  = $enSafetyBadges
    groups        = $enGroups.ToArray()
    families      = $enFamilies.ToArray()
    commands      = $enCommands.ToArray()
    reasons       = To-JsonArray $cat.reasonCatalog
    exitCodeNotes = To-JsonArray $cat.exitCodeNotes
}
$helpJsonText = (($helpCatalogObj | ConvertTo-Json -Depth 20 -Compress) -replace "`r`n", "`n")
if (-not $helpJsonText.EndsWith("`n")) { $helpJsonText += "`n" }

# ---- Build cmd/filedo/command_catalog_gen.go --------------------------------
function Format-FmtLiteral([string]$s) {
    return ($s -replace '`', "'" -replace '%', '%%')
}
function Wrap-HelpText([string]$text, [int]$indent, [int]$width = 78) {
    $words = ($text -replace '\s+', ' ').Trim() -split ' '
    $lines = [System.Collections.Generic.List[string]]::new()
    $cur = ''
    $limit = [Math]::Max(20, $width - $indent)
    foreach ($w in $words) {
        if (-not $cur) {
            $cur = $w
        } elseif (($cur.Length + 1 + $w.Length) -le $limit) {
            $cur += ' ' + $w
        } else {
            $lines.Add($cur)
            $cur = $w
        }
    }
    if ($cur) { $lines.Add($cur) }
    return $lines
}

$rmRows = [System.Collections.Generic.SortedDictionary[string, object]]::new([StringComparer]::Ordinal)
$grRows = [System.Collections.Generic.SortedDictionary[string, object]]::new([StringComparer]::Ordinal)
foreach ($cmd in @($cat.commands)) {
    $rm = $cmd.capabilities.runModes
    if ([bool]$rm.turbo -or [bool]$rm.background -or [bool]$rm.verified) {
        $rmRows[[string]$cmd.name] = $rm
    }
    $gr = $cmd.capabilities.guardrails
    if ([bool]$gr.maxFiles -or [bool]$gr.maxBytes -or [bool]$gr.maxDuration) {
        $grRows[[string]$cmd.name] = $gr
    }
}
if ($rmRows.ContainsKey('copy')) { $rmRows['auto-copy'] = $rmRows['copy'] }
if ($rmRows.ContainsKey('from')) { $rmRows['batch'] = $rmRows['from'] }
if ($rmRows.ContainsKey('fill verify')) { $rmRows['fill-verify'] = $rmRows['fill verify'] }
if ($grRows.ContainsKey('copy')) { $grRows['auto-copy'] = $grRows['copy'] }
if ($grRows.ContainsKey('from')) { $grRows['batch'] = $grRows['from'] }

function Format-GoBool([bool]$b) { if ($b) { 'true' } else { 'false' } }

$rmMaxKeyLen = 0
foreach ($k in $rmRows.Keys) {
    $litLen = $k.Length + 3 # "key":
    if ($litLen -gt $rmMaxKeyLen) { $rmMaxKeyLen = $litLen }
}
$grMaxKeyLen = 0
foreach ($k in $grRows.Keys) {
    $litLen = $k.Length + 3
    if ($litLen -gt $grMaxKeyLen) { $grMaxKeyLen = $litLen }
}

$shortLines = [System.Collections.Generic.List[string]]::new()
$shortLines.Add('')
$shortLines.Add('                            FileDO v%s')
$shortLines.Add('                    Advanced File & Storage Operations Tool')
$shortLines.Add('               Author: Serhii Zhyhunenko - https://sza.od.ua')
$shortLines.Add('═══════════════════════════════════════════════════════════════════════════════')
$shortLines.Add('BASIC USAGE:')
$shortLines.Add('  filedo.exe <target> [operation] [options]')
$shortLines.Add('  filedo.exe <command> [target] [options]')
$shortLines.Add('')
$shortLines.Add('MAIN OPERATIONS:')

$copyModeNames = @('copy', 'fastcopy', 'synccopy', 'balanced', 'maxcopy', 'smartcopy', 'safecopy')
$copySecondary = @('fastcopy', 'synccopy', 'balanced', 'maxcopy', 'smartcopy', 'safecopy')

foreach ($appRef in @(
    @{ Label = 'ui'; Id = 'app.show'; Suffix = ' (ui or -ui)' },
    @{ Label = 'dm'; Id = 'app.disk-manager_show'; Suffix = ' (dm or -dm)' }
)) {
    $acmd = $enCommands | Where-Object { $_.id -eq $appRef.Id } | Select-Object -First 1
    if ($acmd) {
        $shortLines.Add(('  {0,-12} → {1}{2}' -f $appRef.Label, (Format-FmtLiteral $acmd.short), (Format-FmtLiteral $appRef.Suffix)))
    }
}

foreach ($c in $enCommands) {
    if ($c.family -ne 'target-first') { continue }
    if ($c.name -in $copySecondary) { continue }
    if ($c.name -in @('backup verify', 'fill verify')) { continue }
    $label = switch ($c.name) {
        'check-duplicates' { 'cd' }
        'receipt verify'   { 'receipt' }
        default            { $c.name }
    }
    $desc = Format-FmtLiteral $c.short
    if ($c.name -eq 'check-duplicates') { $desc = "Check for duplicate files (check-duplicates): $desc" }
    elseif ($c.name -eq 'backup') { $desc = "$desc (also: backup verify <archive>)" }
    elseif ($c.name -eq 'fill') { $desc = "$desc (also: fill verify)" }
    elseif ($c.name -eq 'receipt verify') { $desc = "receipt verify: $desc" }
    $shortLines.Add(('  {0,-12} → {1}' -f $label, $desc))
}

foreach ($fdName in @('secure', 'unsecure', 'reveal')) {
    if ($cmdLookupByName.ContainsKey($fdName)) {
        $shortLines.Add(('  {0,-12} → {1}' -f $fdName, (Format-FmtLiteral $cmdLookupByName[$fdName].short)))
    }
}

$shortLines.Add('  query        → Read live Windows facts or local Git history (system, firmware, processes, drives, devices, path, env, apps, registry, services, tasks, events, git, vm, past)')

$vdSubVerbs = @('new')
foreach ($c in $enCommands) {
    if ($c.family -eq 'vd') {
        $sv = $c.name -replace '^vd ', ''
        if ($sv -ne 'new') { $vdSubVerbs += $sv }
    }
}
$vdPrefix = 'Virtual disks: .fdd containers & GPT partitions (' + ($vdSubVerbs -join ', ') + ')'
$vdWrapped = Wrap-HelpText $vdPrefix 17 78
for ($vi = 0; $vi -lt $vdWrapped.Count; $vi++) {
    if ($vi -eq 0) {
        $shortLines.Add(('  {0,-12} → {1}' -f 'vd', (Format-FmtLiteral $vdWrapped[$vi])))
    } else {
        $shortLines.Add(('                 {0}' -f (Format-FmtLiteral $vdWrapped[$vi])))
    }
}

$shortLines.Add('')
$shortLines.Add('COPY MODES:')
foreach ($cmName in $copyModeNames) {
    if ($cmdLookupByName.ContainsKey($cmName)) {
        $shortLines.Add(('  {0,-10} → {1}' -f $cmName, (Format-FmtLiteral $cmdLookupByName[$cmName].short)))
    }
}

$shortLines.Add('')
$shortLines.Add('CONTAINER & APP COMMANDS:')
$shortLines.Add('  fdsec        → fdsec info | verify | register | unregister (.fd-sec inspection & Explorer menu)')
$appNames = @($enCommands | Where-Object { $_.family -eq 'app' } | ForEach-Object name)
$shortLines.Add(('  app pipe     → {0}' -f ($appNames -join ', ')))

$shortLines.Add('')
$shortLines.Add('TARGETS:')
foreach ($tk in $enTargetKinds) {
    if ($tk.id -in @('device', 'folder', 'file', 'network', 'fdd-container', 'fdsec-container')) {
        $shortLines.Add(('  {0,-15} → {1}' -f $tk.label, (Format-FmtLiteral $tk.description)))
    }
}

$shortLines.Add('')
$shortLines.Add('OPTIONS:')
foreach ($so in $enSharedOptions) {
    $shortLines.Add(('  {0,-18} → {1}' -f (Format-FmtLiteral $so.spelling), (Format-FmtLiteral $so.tooltip)))
}
$shortLines.Add('  --no-ui            → Suppress GUI launch on empty args (or FILEDO_NO_UI=1)')
$shortLines.Add('  --pause            → Wait for Enter before the window closes')

$shortLines.Add('')
$shortLines.Add('EXIT CODES (unified across all operations):')
$ecParts = @($enExitCodes | ForEach-Object { "$($_.code) $(Format-FmtLiteral $_.label)" })
foreach ($el in (Wrap-HelpText ($ecParts -join '; ') 2 78)) {
    $shortLines.Add("  $el")
}
foreach ($note in @($cat.exitCodeNotes)) {
    foreach ($el in (Wrap-HelpText ([string]$note) 2 78)) {
        $shortLines.Add("  $(Format-FmtLiteral $el)")
    }
}
$shortLines.Add('  filedo.exe help exit-codes      → The codes with their verdict words')

$shortLines.Add('')
$shortLines.Add('MORE INFO:')
$shortLines.Add('  filedo.exe help                 → Show full command reference')
$shortLines.Add('  filedo.exe help <command>       → Show object types, options, ranges, safety & examples')
$shortLines.Add('  filedo.exe <command> --help     → Same per-command help card')
$shortLines.Add('  filedo.exe commands --json      → Machine-readable command manifest')
$shortLines.Add('  Website: https://serzhyale.github.io/FileDO/')
$shortLines.Add('  GitHub:  https://github.com/SerZhyAle/FileDO')

$shortUsageBody = $shortLines -join "`n"

$goLines = [System.Collections.Generic.List[string]]::new()
$goLines.Add('// Code generated by packaging/build-command-artifacts.ps1 from catalog/commands.json and catalog/i18n/en.json. DO NOT EDIT.')
$goLines.Add('package main')
$goLines.Add('')
$goLines.Add('// catalogCLIVersion is the manifest cliVersion: an ordinary start reads it without unpacking the manifest.')
$goLines.Add('const catalogCLIVersion = "' + [string]$cat.cliVersion + '"')
$goLines.Add('')
$goLines.Add('type catalogRunModeEntry struct {')
$goLines.Add("`tTurbo      bool")
$goLines.Add("`tBackground bool")
$goLines.Add("`tVerified   bool")
$goLines.Add('}')
$goLines.Add('')
$goLines.Add('type catalogGuardrailEntry struct {')
$goLines.Add("`tMaxFiles    bool")
$goLines.Add("`tMaxBytes    bool")
$goLines.Add("`tMaxDuration bool")
$goLines.Add('}')
$goLines.Add('')
$goLines.Add('var catalogRunModeCaps = map[string]catalogRunModeEntry{')
foreach ($k in $rmRows.Keys) {
    $rm = $rmRows[$k]
    $kp = ('"' + $k + '":').PadRight($rmMaxKeyLen + 1)
    $goLines.Add(("`t{0}{{Turbo: {1}, Background: {2}, Verified: {3}}}," -f $kp, (Format-GoBool ([bool]$rm.turbo)), (Format-GoBool ([bool]$rm.background)), (Format-GoBool ([bool]$rm.verified))))
}
$goLines.Add('}')
$goLines.Add('')
$goLines.Add('var catalogGuardrailCaps = map[string]catalogGuardrailEntry{')
foreach ($k in $grRows.Keys) {
    $gr = $grRows[$k]
    $kp = ('"' + $k + '":').PadRight($grMaxKeyLen + 1)
    $goLines.Add(("`t{0}{{MaxFiles: {1}, MaxBytes: {2}, MaxDuration: {3}}}," -f $kp, (Format-GoBool ([bool]$gr.maxFiles)), (Format-GoBool ([bool]$gr.maxBytes)), (Format-GoBool ([bool]$gr.maxDuration))))
}
$goLines.Add('}')
$goLines.Add('')
# Every spelling a console command is typed with, and the command's own name: the result line repeats the typed one.
$spellings = [System.Collections.Generic.SortedDictionary[string, string]]::new([StringComparer]::Ordinal)
foreach ($cmd in @($cat.commands)) {
    if ([string]$cmd.exe -cne 'filedo.exe' -or ([string]$cmd.id).StartsWith('app.')) { continue }
    $spellings[[string]$cmd.name] = [string]$cmd.name
}
foreach ($cmd in @($cat.commands)) {
    if ([string]$cmd.exe -cne 'filedo.exe' -or ([string]$cmd.id).StartsWith('app.')) { continue }
    foreach ($al in @($cmd.aliases)) {
        if ($al -isnot [string] -or $al.StartsWith('-')) { continue }
        $typed = if (([string]$cmd.name).StartsWith('vd ')) { "vd $al" } else { $al }
        if (-not $spellings.ContainsKey($typed)) { $spellings[$typed] = [string]$cmd.name }
    }
}
$spMaxKeyLen = ($spellings.Keys | Measure-Object -Property Length -Maximum).Maximum + 2
$goLines.Add('// catalogSpellings: a typed command, one to three words, and the name of the command it means.')
$goLines.Add('var catalogSpellings = map[string]string{')
foreach ($k in $spellings.Keys) {
    $goLines.Add(("`t{0} {1}," -f ('"' + $k + '":').PadRight($spMaxKeyLen + 1), ('"' + $spellings[$k] + '"')))
}
$goLines.Add('}')
$goLines.Add('')
$goLines.Add('const catalogShortUsageTemplate = `' + $shortUsageBody + '`')
# catalogWordList (FILEDO-1683): every text between two adjacent quote bytes of command-help.json, which is
# exactly the set of words the old byte scan `"w"` accepted. Piece 0 and the last piece are not between two quotes.
# Sorted by UTF-8 bytes (hex keys, ordinal) so that catalogWord can binary-search it with sort.SearchStrings.
$wordPieces = $helpJsonText.Split([char]'"')
$wordSeen = if ($wordPieces.Count -gt 2) {
    $wordSlice = [System.ArraySegment[string]]::new($wordPieces, 1, $wordPieces.Count - 2)
    [System.Collections.Generic.HashSet[string]]::new($wordSlice, [System.StringComparer]::Ordinal)
} else {
    [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
}
$wordKeys = [string[]]::new($wordSeen.Count)
$wordTexts = [string[]]::new($wordSeen.Count)
$wi = 0
foreach ($ws in $wordSeen) {
    $wordKeys[$wi] = [Convert]::ToHexString($utf8NoBom.GetBytes($ws)).ToLowerInvariant()
    $wordTexts[$wi] = $ws
    $wi++
}
[Array]::Sort($wordKeys, $wordTexts, [System.StringComparer]::Ordinal)
$goLines.Add('// catalogWordList: every word the statistics may record, sorted by UTF-8 bytes. It is each text between two')
$goLines.Add('// adjacent quote bytes of command-help.json, the words the old byte scan accepted. catalogWord binary-searches it.')
$goLines.Add('var catalogWordList = []string{')
$wordEscChars = [char[]]@((0..31) + 92)
foreach ($wt in $wordTexts) {
    if ($wt.IndexOfAny($wordEscChars) -lt 0) {
        $goLines.Add("`t`"" + $wt + "`",")
        continue
    }
    $wsb = [System.Text.StringBuilder]::new()
    foreach ($wc in $wt.ToCharArray()) {
        if ($wc -eq [char]92) { [void]$wsb.Append('\\') }
        elseif ([int]$wc -lt 32) { [void]$wsb.Append(('\x{0:x2}' -f [int]$wc)) }
        else { [void]$wsb.Append($wc) }
    }
    $goLines.Add("`t`"" + $wsb.ToString() + "`",")
}
$goLines.Add('}')
$goLines.Add('')
$goText = ((@($goLines) -join "`n") -replace "`r`n", "`n") + "`n"

# ---- Build thinclient/thin_verbs_gen.h (pure C++17 constexpr tables) --------
# Aligned with tryInProcess and stripInProcessWrapperFlags in cmd/filedo/engine_serve.go
# and sessionMaxFile in cmd/filedo/session_file.go (FILEDO-2012).
$thinReadTextMaxBytes = 1048576L # 1 MiB (sessionMaxFile = 1 << 20)
$thinInProcessSpecs = @(
    @{ Command = 'exists';          IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'list';            IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'read-text';       IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $true  }
    @{ Command = 'find-text';       IncludeAliases = $true;  TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'hash';            IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'archive extract'; IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'write-text';      IncludeAliases = $true;  TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'replace-text';    IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'copy';            IncludeAliases = $true;  TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'move';            IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'mkdir';           IncludeAliases = $true;  TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'delete';          IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'sizes';           IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'query processes'; IncludeAliases = $false; TargetFirst = $false; CheckReadTextSize = $false }
    @{ Command = 'info';            IncludeAliases = $false; TargetFirst = $true;  CheckReadTextSize = $false }
)

$thinVerbRows = [System.Collections.Generic.List[object]]::new()
$thinVerbSeen = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($spec in $thinInProcessSpecs) {
    $cname = [string]$spec.Command
    if (-not $cmdLookupByName.ContainsKey($cname)) {
        Stop-Unverified "catalog/commands.json is missing thin-client eligible command '$cname'"
    }
    $parts = $cname -split ' ', 2
    if ($parts.Count -eq 2) {
        $tok = $parts[0].ToLowerInvariant()
        $sub = $parts[1].ToLowerInvariant()
        $key = "$tok`0$sub"
        if ($thinVerbSeen.Add($key)) {
            $thinVerbRows.Add([pscustomobject]@{
                Key               = $key
                Token             = $tok
                Subverb           = $sub
                Canonical         = $cname
                TargetFirst       = [bool]$spec.TargetFirst
                CheckReadTextSize = [bool]$spec.CheckReadTextSize
            })
        }
    } else {
        $tokens = [System.Collections.Generic.List[string]]::new()
        $tokens.Add($cname.ToLowerInvariant())
        if ([bool]$spec.IncludeAliases) {
            foreach ($al in @($cmdLookupByName[$cname].aliases)) {
                if ($al -is [string] -and $al -and -not $al.StartsWith('-')) {
                    $tokens.Add($al.ToLowerInvariant())
                }
            }
        }
        foreach ($tok in $tokens) {
            $key = "$tok`0"
            if ($thinVerbSeen.Add($key)) {
                $thinVerbRows.Add([pscustomobject]@{
                    Key               = $key
                    Token             = $tok
                    Subverb           = ''
                    Canonical         = $cname
                    TargetFirst       = [bool]$spec.TargetFirst
                    CheckReadTextSize = [bool]$spec.CheckReadTextSize
                })
            }
        }
    }
}
$thinVerbRows.Sort([Comparison[object]]{
    param($a, $b)
    [StringComparer]::Ordinal.Compare([string]$a.Key, [string]$b.Key)
})

foreach ($reqShared in @('json', 'quiet', 'nohist')) {
    if (-not $sharedOptById.ContainsKey($reqShared)) {
        Stop-Unverified "catalog/commands.json is missing sharedOption '$reqShared' for thin_verbs_gen.h"
    }
}

$thinAllowedWrapperFlags = [string[]]@('--json', '--json=true', '--no-history', '--quiet', 'no_history', 'nohist')
[Array]::Sort($thinAllowedWrapperFlags, [StringComparer]::Ordinal)

$thinDisallowedFlags = [System.Collections.Generic.List[object]]::new()
foreach ($entry in @(
    @{ Flag = '--background';   Prefix = $false }
    @{ Flag = '--bg';           Prefix = $false }
    @{ Flag = '--dry-run';      Prefix = $false }
    @{ Flag = '--entries-from'; Prefix = $true  }
    @{ Flag = '--events';       Prefix = $true  }
    @{ Flag = '--fastest';      Prefix = $false }
    @{ Flag = '--from-host';    Prefix = $true  }
    @{ Flag = '--help';         Prefix = $false }
    @{ Flag = '--host';         Prefix = $true  }
    @{ Flag = '--items-from';   Prefix = $true  }
    @{ Flag = '--json=false';   Prefix = $false }
    @{ Flag = '--logon-task';   Prefix = $false }
    @{ Flag = '--no-ui';        Prefix = $false }
    @{ Flag = '--origin';       Prefix = $true  }
    @{ Flag = '--pause';        Prefix = $false }
    @{ Flag = '--plan-out';     Prefix = $true  }
    @{ Flag = '--run-id';       Prefix = $true  }
    @{ Flag = '--stop-file';    Prefix = $true  }
    @{ Flag = '--to-host';      Prefix = $true  }
    @{ Flag = '--turbo';        Prefix = $false }
    @{ Flag = '--verified';     Prefix = $false }
    @{ Flag = '--verify-write'; Prefix = $false }
    @{ Flag = '--writes-from';  Prefix = $true  }
    @{ Flag = '-?';             Prefix = $false }
    @{ Flag = '-dry-run';       Prefix = $false }
    @{ Flag = '-entries-from';  Prefix = $true  }
    @{ Flag = '-from-host';     Prefix = $true  }
    @{ Flag = '-h';             Prefix = $false }
    @{ Flag = '-host';          Prefix = $true  }
    @{ Flag = '-items-from';    Prefix = $true  }
    @{ Flag = '-pause';         Prefix = $false }
    @{ Flag = '-plan-out';      Prefix = $true  }
    @{ Flag = '-to-host';       Prefix = $true  }
    @{ Flag = '-writes-from';   Prefix = $true  }
    @{ Flag = '/?';             Prefix = $false }
    @{ Flag = '/help';          Prefix = $false }
    @{ Flag = '/pause';         Prefix = $false }
)) {
    $thinDisallowedFlags.Add([pscustomobject]@{ Flag = [string]$entry.Flag; Prefix = [bool]$entry.Prefix })
}
$thinDisallowedFlags.Sort([Comparison[object]]{
    param($a, $b)
    [StringComparer]::Ordinal.Compare([string]$a.Flag, [string]$b.Flag)
})

$thinStdinFlags = [System.Collections.Generic.List[object]]::new()
foreach ($entry in @(
    @{ Flag = '--ranges-stdin'; Prefix = $true }
    @{ Flag = '--stdin';        Prefix = $true }
    @{ Flag = '-ranges-stdin';  Prefix = $true }
    @{ Flag = '-stdin';         Prefix = $true }
)) {
    $thinStdinFlags.Add([pscustomobject]@{ Flag = [string]$entry.Flag; Prefix = [bool]$entry.Prefix })
}
$thinStdinFlags.Sort([Comparison[object]]{
    param($a, $b)
    [StringComparer]::Ordinal.Compare([string]$a.Flag, [string]$b.Flag)
})

function Format-CppBool([bool]$b) { if ($b) { 'true' } else { 'false' } }

$cppLines = [System.Collections.Generic.List[string]]::new()
$cppLines.Add('// Code generated by packaging/build-command-artifacts.ps1 from catalog/commands.json. DO NOT EDIT.')
$cppLines.Add('#pragma once')
$cppLines.Add('')
$cppLines.Add('#include <cstddef>')
$cppLines.Add('#include <cstdint>')
$cppLines.Add('#include <string_view>')
$cppLines.Add('')
$cppLines.Add('namespace filedo_thin {')
$cppLines.Add('')
$cppLines.Add("inline constexpr std::uint64_t kReadTextFastPathMaxBytes = ${thinReadTextMaxBytes}ULL;")
$cppLines.Add('')
$cppLines.Add('struct ThinVerbEntry {')
$cppLines.Add('    std::string_view token;')
$cppLines.Add('    std::string_view subverb;')
$cppLines.Add('    std::string_view canonical;')
$cppLines.Add('    bool targetFirst;')
$cppLines.Add('    bool checkReadTextSize;')
$cppLines.Add('};')
$cppLines.Add('')
$cppLines.Add('struct ThinFlagRule {')
$cppLines.Add('    std::string_view flag;')
$cppLines.Add('    bool matchValuePrefix;')
$cppLines.Add('};')
$cppLines.Add('')
$cppLines.Add('inline constexpr ThinVerbEntry kEligibleVerbs[] = {')
foreach ($row in $thinVerbRows) {
    $cppLines.Add(('    {{"{0}", "{1}", "{2}", {3}, {4}}},' -f $row.Token, $row.Subverb, $row.Canonical, (Format-CppBool $row.TargetFirst), (Format-CppBool $row.CheckReadTextSize)))
}
$cppLines.Add('};')
$cppLines.Add('inline constexpr std::size_t kEligibleVerbCount = sizeof(kEligibleVerbs) / sizeof(kEligibleVerbs[0]);')
$cppLines.Add('')
$cppLines.Add('inline constexpr std::string_view kAllowedWrapperFlags[] = {')
foreach ($wf in $thinAllowedWrapperFlags) {
    $cppLines.Add(('    "{0}",' -f $wf))
}
$cppLines.Add('};')
$cppLines.Add('inline constexpr std::size_t kAllowedWrapperFlagCount = sizeof(kAllowedWrapperFlags) / sizeof(kAllowedWrapperFlags[0]);')
$cppLines.Add('')
$cppLines.Add('inline constexpr ThinFlagRule kDisallowedFlags[] = {')
foreach ($df in $thinDisallowedFlags) {
    $cppLines.Add(('    {{"{0}", {1}}},' -f $df.Flag, (Format-CppBool $df.Prefix)))
}
$cppLines.Add('};')
$cppLines.Add('inline constexpr std::size_t kDisallowedFlagCount = sizeof(kDisallowedFlags) / sizeof(kDisallowedFlags[0]);')
$cppLines.Add('')
$cppLines.Add('inline constexpr ThinFlagRule kStdinFlags[] = {')
foreach ($sf in $thinStdinFlags) {
    $cppLines.Add(('    {{"{0}", {1}}},' -f $sf.Flag, (Format-CppBool $sf.Prefix)))
}
$cppLines.Add('};')
$cppLines.Add('inline constexpr std::size_t kStdinFlagCount = sizeof(kStdinFlags) / sizeof(kStdinFlags[0]);')
$cppLines.Add('')
$cppLines.Add('}  // namespace filedo_thin')
$thinHeaderText = ((@($cppLines) -join "`n") -replace "`r`n", "`n") + "`n"

if ($Check) {
    $failures = [System.Collections.Generic.List[string]]::new()
    $missingOutputs = @(Get-FileDoMissingPath -Path @($docsManifestPath, $embeddedManifestPath, $genGoPath, $thinVerbsHeaderPath, $helpJsonPath))
    foreach ($pair in @(
        @{ Path = $docsManifestPath; Rel = 'docs/cli-commands.json'; Expected = $projectedText },
        @{ Path = $embeddedManifestPath; Rel = 'cmd/filedo/cli-commands.json'; Expected = $projectedText },
        @{ Path = $genGoPath; Rel = 'cmd/filedo/command_catalog_gen.go'; Expected = $goText },
        @{ Path = $thinVerbsHeaderPath; Rel = 'thinclient/thin_verbs_gen.h'; Expected = $thinHeaderText },
        @{ Path = $helpJsonPath; Rel = 'cmd/filedo/command-help.json'; Expected = $helpJsonText }
    )) {
        if ($pair.Path -in $missingOutputs) {
            $failures.Add("$($pair.Rel) is missing")
            continue
        }
        $actual = ([IO.File]::ReadAllText($pair.Path, $utf8NoBom)) -replace "`r`n", "`n"
        if ($actual -cne $pair.Expected) {
            $failures.Add("$($pair.Rel) differs from catalog projection (run packaging/build-command-artifacts.ps1)")
        }
    }
    if ($docsManifestPath -notin $missingOutputs -and $embeddedManifestPath -notin $missingOutputs) {
        $b1 = [IO.File]::ReadAllBytes($docsManifestPath)
        $b2 = [IO.File]::ReadAllBytes($embeddedManifestPath)
        if ($b1.Length -ne $b2.Length -or [System.Linq.Enumerable]::SequenceEqual($b1, $b2) -eq $false) {
            $failures.Add('docs/cli-commands.json and cmd/filedo/cli-commands.json are not byte-for-byte identical')
        }
    }
    foreach ($pair in @(
        @{ Path = "$embeddedManifestPath.gz"; Rel = 'cmd/filedo/cli-commands.json.gz'; Expected = $projectedText },
        @{ Path = "$helpJsonPath.gz"; Rel = 'cmd/filedo/command-help.json.gz'; Expected = $helpJsonText }
    )) {
        if (-not (Test-Path -LiteralPath $pair.Path -PathType Leaf)) {
            $failures.Add("$($pair.Rel) is missing")
        } elseif ((Read-GzipText $pair.Path) -cne $pair.Expected) {
            $failures.Add("$($pair.Rel) differs from catalog projection (run packaging/build-command-artifacts.ps1)")
        }
    }
    if ($failures.Count) {
        $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
        Write-Host "command-artifacts: FAIL ($($failures.Count) problems)" -ForegroundColor Red
        exit 1
    }
    Write-Host "command-artifacts: PASS ($($projectedCommands.Count) app commands, $totalFamilyOps family ops across $($projectedFamilies.Count) families, Go catalog, thinclient/thin_verbs_gen.h & help JSON current)" -ForegroundColor Green
    exit 0
}

$docsChanged = $true
if (Test-FileDoPath -Path $docsManifestPath -PathType Leaf) {
    $existingDocs = ([IO.File]::ReadAllText($docsManifestPath, $utf8NoBom)) -replace "`r`n", "`n"
    if ($existingDocs -ceq $projectedText) { $docsChanged = $false }
}
if ($docsChanged) {
    [IO.File]::WriteAllText($docsManifestPath, $projectedText, $utf8NoBom)
}
[IO.File]::WriteAllText($embeddedManifestPath, $projectedText, $utf8NoBom)
[IO.File]::WriteAllText($genGoPath, $goText, $utf8NoBom)
New-FileDoDirectory -Path (Split-Path $thinVerbsHeaderPath -Parent)
[IO.File]::WriteAllText($thinVerbsHeaderPath, $thinHeaderText, $utf8NoBom)
[IO.File]::WriteAllText($helpJsonPath, $helpJsonText, $utf8NoBom)
Write-GzipText "$embeddedManifestPath.gz" $projectedText
Write-GzipText "$helpJsonPath.gz" $helpJsonText

# docs/CLI.md also lists the reason tokens of the catalog, so it is rendered even when the manifest is unchanged.
& {
    $cliDocsOut = & "$PSScriptRoot\write-cli-docs.ps1" *>&1 | Out-String
    $cliDocsCode = $LASTEXITCODE
    if ($cliDocsCode -ne 0) {
        Write-Host $cliDocsOut
        Write-Host "command-artifacts: FAIL (write-cli-docs.ps1 exited $cliDocsCode)" -ForegroundColor Red
        exit $cliDocsCode
    }
}
# The README command tables and website command pages render from the database itself (FILEDO-0344, FILEDO-0352).
# They are published documentation: written only for release preparation (FILEDO-1294).
$publishedWriters = if ($Published) { 'write-readme-commands.ps1', 'write-cli-reference.ps1', 'write-site-commands.ps1' } else { @() }
foreach ($genScript in $publishedWriters) {
    $genOut = & "$PSScriptRoot\$genScript" *>&1 | Out-String
    $genCode = $LASTEXITCODE
    if ($genCode -ne 0) {
        Write-Host $genOut
        Write-Host "command-artifacts: FAIL ($genScript exited $genCode)" -ForegroundColor Red
        exit $genCode
    }
}

Write-Host "command-artifacts: PASS (projected $($projectedCommands.Count) app commands, $totalFamilyOps family ops across $($projectedFamilies.Count) families; synced command_catalog_gen.go, thinclient/thin_verbs_gen.h, command-help.json, manifests, docs/CLI.md$(if ($Published) { ', READMEs, site command pages' } else { '; published pages left for release preparation (-Published)' }))" -ForegroundColor Green
exit 0
