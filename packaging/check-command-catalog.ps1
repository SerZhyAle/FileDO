#Requires -Version 7.0
<#
.SYNOPSIS
  Fast-gate parity checker for FileDO's central command metadata database (FILEDO-0341).

.DESCRIPTION
  Verifies in under 2 seconds (no Go or VB.NET compilation):
    1. Schema & referential integrity of catalog/commands.json
    2. 100% 5-language translation key parity across catalog/i18n/{en,ru,uk,de,fr}.json
    3. House text style (.., plain -, no ellipsis/em-dash), docs/termbase.json compliance, and no placeholder
       parameter text of the form "Parameter <name> (<type>)" in any language (FILEDO-1274)
    4. Bidirectional parity with Go dispatchers (dispatch.go, command_handlers.go, vdisk_verbs.go,
       query_cmd_windows.go, fdsec_cmd.go, appcmd.go)
    5. Capability & help wiring parity (runModeCapsFor -> catalogRunModeCaps, guardrailSupport -> catalogGuardrailCaps, main.go -> catalogShortUsageTemplate)
    5b. Desktop window wiring: the catalog is embedded, the Command page list is built from it, and every
       catalog rail job is registered by JobCatalogue.vb (FILEDO-0343)
    4g. Parsed option words of wait, query processes and restore against their manifest entries, with the
       shrink-only baseline packaging/command-option-parity-baseline.txt (FILEDO-0390)
    6. Projected APP-COMMANDS manifest, Go catalog & help JSON freshness (via packaging/build-command-artifacts.ps1 -Check)

  Exit code (CHECK-VERDICT): 0 = pass, 1 = defect found, 2 = could not verify.
#>
[CmdletBinding()]
param(
    [string]$CatalogDir,
    [switch]$SkipProjectionCheck
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0

$sw = [System.Diagnostics.Stopwatch]::StartNew()
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
if (-not $CatalogDir) { $CatalogDir = Join-Path $root 'catalog' }
$utf8NoBom = [Text.UTF8Encoding]::new($false)

function Stop-Unverified([string]$why) {
    Write-Host "command-catalog: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}

$commandsPath = Join-Path $CatalogDir 'commands.json'
$locales = @('en', 'ru', 'uk', 'de', 'fr')
$termbasePath = Join-Path $root 'docs\termbase.json'

$localePaths = @($locales | ForEach-Object { Join-Path $CatalogDir "i18n\$_.json" })
$missing = @(Get-FileDoMissingPath -Path (@($commandsPath) + $localePaths))
if ($commandsPath -in $missing) {
    Stop-Unverified "catalog/commands.json is missing"
}
foreach ($loc in $locales) {
    if ((Join-Path $CatalogDir "i18n\$loc.json") -in $missing) {
        Stop-Unverified "catalog/i18n/$loc.json is missing"
    }
}

try {
    $cat = [IO.File]::ReadAllText($commandsPath, $utf8NoBom) | ConvertFrom-Json
    $i18n = @{}
    foreach ($loc in $locales) {
        $i18n[$loc] = [IO.File]::ReadAllText((Join-Path $CatalogDir "i18n\$loc.json"), $utf8NoBom) | ConvertFrom-Json
    }
    $termbase = if (Test-FileDoPath -Path $termbasePath -PathType Leaf) {
        [IO.File]::ReadAllText($termbasePath, $utf8NoBom) | ConvertFrom-Json
    } else { $null }
} catch {
    Stop-Unverified "JSON parse error: $($_.Exception.Message)"
}

$failures = [System.Collections.Generic.List[string]]::new()
function Fail([string]$msg) { $failures.Add($msg) }

# ---- 1. Schema & Referential Integrity --------------------------------------
foreach ($req in @('schemaVersion', 'product', 'exe', 'cliVersion', 'targetKinds', 'sharedOptions', 'exitCodeCatalog', 'families', 'commands')) {
    if (-not $cat.PSObject.Properties[$req]) { Fail "commands.json missing root property '$req'" }
}
if ([int]$cat.schemaVersion -ne 1) { Fail "commands.json schemaVersion is $($cat.schemaVersion), expected 1" }

$targetKindIds = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$grammarPrefixes = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
foreach ($tk in @($cat.targetKinds)) {
    $tkId = [string]$tk.id
    if (-not $tkId -or -not $targetKindIds.Add($tkId)) { Fail "duplicate or empty targetKind id '$tkId'" }
    if ($tk.PSObject.Properties['grammarPrefix'] -and [string]$tk.grammarPrefix) {
        [void]$grammarPrefixes.Add([string]$tk.grammarPrefix)
    }
}

$sharedOptIds = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($so in @($cat.sharedOptions)) {
    $soId = [string]$so.id
    if (-not $soId -or -not $sharedOptIds.Add($soId)) { Fail "duplicate or empty sharedOption id '$soId'" }
}
foreach ($so in @($cat.sharedOptions)) {
    foreach ($ref in @($so.conflictsWith)) {
        if (-not $sharedOptIds.Contains([string]$ref)) { Fail "sharedOption '$($so.id)' conflictsWith unknown '$ref'" }
    }
    foreach ($ref in @($so.requires)) {
        if (-not $sharedOptIds.Contains([string]$ref)) { Fail "sharedOption '$($so.id)' requires unknown '$ref'" }
    }
}

$exitCodeSet = [System.Collections.Generic.HashSet[int]]::new()
foreach ($ec in @($cat.exitCodeCatalog)) {
    $code = [int]$ec.code
    if (-not $exitCodeSet.Add($code)) { Fail "duplicate exitCodeCatalog code $code" }
}

$familyNames = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($f in @($cat.families)) {
    $fn = [string]$f.name
    if (-not $fn -or -not $familyNames.Add($fn)) { Fail "duplicate or empty family '$fn'" }
}

$validFamilies = @('target-first', 'fdsec', 'vd', 'query', 'android', 'app', 'developer')
$validGroups = @('check', 'tidy', 'copy', 'erase', 'protect', 'disks', 'tools')
$validGrammars = @('target-first', 'verb-first', 'subcommand', 'no-target')
$validAudiences = @('user', 'developer')
$validRisks = @('safe', 'reads-user-data', 'writes-user-data', 'leaves-machine')
$validRevs = @('read-only', 'reversible', 'partly-reversible', 'permanent')
$validPositions = @('flag', 'positional', 'keyword-value')
$validKinds = @('bool', 'int', 'size', 'duration', 'enum', 'path', 'string', 'glob', 'credential')
$validRoles = @('target', 'source', 'destination', 'container', 'none')
$validCard = @('0', '0..1', '1', '1..N')

$cmdById = @{}
$cmdByName = @{}
$dispatchVerbsInCatalog = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)

foreach ($c in @($cat.commands)) {
    $cid = [string]$c.id
    $cname = [string]$c.name
    if (-not $cid) { Fail "command missing id ($cname)"; continue }
    if (-not $cname) { Fail "command '$cid' missing name"; continue }
    if ($cmdById.ContainsKey($cid)) { Fail "duplicate command id '$cid'" } else { $cmdById[$cid] = $c }
    if ($cmdByName.ContainsKey($cname)) { Fail "duplicate command name '$cname'" } else { $cmdByName[$cname] = $c }

    if ([string]$c.family -notin $validFamilies) { Fail "${cid}: invalid family '$($c.family)'" }
    if ([string]$c.group -notin $validGroups) { Fail "${cid}: invalid group '$($c.group)'" }
    if ([string]$c.grammar -notin $validGrammars) { Fail "${cid}: invalid grammar '$($c.grammar)'" }
    if ([string]$c.audience -notin $validAudiences) { Fail "${cid}: invalid audience '$($c.audience)'" }
    if ([string]$c.safety.risk -notin $validRisks) { Fail "${cid}: invalid safety.risk '$($c.safety.risk)'" }
    if ([string]$c.safety.reversibility -notin $validRevs) { Fail "${cid}: invalid safety.reversibility '$($c.safety.reversibility)'" }

    if ([string]$c.dispatchVerb) { [void]$dispatchVerbsInCatalog.Add([string]$c.dispatchVerb) }
    foreach ($al in @($c.aliases)) {
        if ($al -is [string] -and $al) { [void]$dispatchVerbsInCatalog.Add($al) }
        elseif ($al.PSObject.Properties['spelling'] -and [string]$al.spelling) {
            [void]$dispatchVerbsInCatalog.Add([string]$al.spelling)
        }
    }

    if (@($c.targets).Count -eq 0) { Fail "${cid}: targets[] must not be empty" }
    foreach ($t in @($c.targets)) {
        if (-not $targetKindIds.Contains([string]$t.kind)) { Fail "${cid}: unknown target kind '$($t.kind)'" }
        if ([string]$t.role -notin $validRoles) { Fail "${cid}: invalid target role '$($t.role)'" }
        if ([string]$t.cardinality -notin $validCard) { Fail "${cid}: invalid target cardinality '$($t.cardinality)'" }
    }
    foreach ($sr in @($c.sharedOptionRefs)) {
        if (-not $sharedOptIds.Contains([string]$sr)) { Fail "${cid}: unknown sharedOptionRef '$sr'" }
    }

    $localParamIds = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($p in @($c.parameters)) {
        $pidName = [string]$p.id
        if (-not $pidName -or -not $localParamIds.Add($pidName)) { Fail "${cid}: duplicate or empty param id '$pidName'" }
        if ([string]$p.position -notin $validPositions) { Fail "${cid}.${pidName}: invalid position '$($p.position)'" }
        if ([string]$p.kind -notin $validKinds) { Fail "${cid}.${pidName}: invalid kind '$($p.kind)'" }
        if ($null -ne $p.min -and $null -ne $p.max -and ($p.min -is [ValueType]) -and ($p.max -is [ValueType])) {
            if ([double]$p.min -gt [double]$p.max) { Fail "${cid}.${pidName}: min ($($p.min)) > max ($($p.max))" }
        }
    }
    foreach ($p in @($c.parameters)) {
        $pidName = [string]$p.id
        foreach ($ref in @($p.conflictsWith)) {
            if (-not $localParamIds.Contains([string]$ref) -and -not $sharedOptIds.Contains([string]$ref)) {
                Fail "${cid}.${pidName}: conflictsWith unknown '$ref'"
            }
        }
        foreach ($ref in @($p.requires)) {
            if (-not $localParamIds.Contains([string]$ref) -and -not $sharedOptIds.Contains([string]$ref)) {
                Fail "${cid}.${pidName}: requires unknown '$ref'"
            }
        }
    }
    foreach ($ec in @($c.exitCodes)) {
        if (-not $exitCodeSet.Contains([int]$ec.code)) { Fail "${cid}: exitCode $($ec.code) not in exitCodeCatalog" }
    }
    if ([string]$c.family -in @('app', 'developer')) {
        if (-not $c.PSObject.Properties['appCommand'] -or $null -eq $c.appCommand) {
            Fail "${cid}: app/developer command missing appCommand block"
        } else {
            if ([string]$c.appCommand.coldStart -notin @('start', 'oneshot', 'refuse')) {
                Fail "${cid}: invalid appCommand.coldStart '$($c.appCommand.coldStart)'"
            }
            if ([string]$c.family -eq 'developer' -and [string]$c.appCommand.forward -ne 'never') {
                Fail "${cid}: developer command must declare forward: never"
            }
        }
    }
}

# ---- 2 & 3. 5-Language Parity + House Style + Termbase ----------------------
$forbiddenRegexByLocale = @{}
if ($termbase -and $termbase.PSObject.Properties['terms']) {
    $patsByLoc = @{}
    foreach ($t in @($termbase.terms)) {
        if (-not $t.PSObject.Properties['forbidden'] -or $null -eq $t.forbidden) { continue }
        foreach ($prop in $t.forbidden.PSObject.Properties) {
            $tbLoc = if ($prop.Name -eq 'ua') { 'uk' } else { $prop.Name }
            if (-not $patsByLoc.ContainsKey($tbLoc)) {
                $patsByLoc[$tbLoc] = [System.Collections.Generic.List[string]]::new()
            }
            foreach ($pat in @($prop.Value)) { $patsByLoc[$tbLoc].Add([string]$pat) }
        }
    }
    foreach ($k in $patsByLoc.Keys) {
        if ($patsByLoc[$k].Count -gt 0) {
            $joined = ($patsByLoc[$k] | ForEach-Object { "(?:$_)" }) -join '|'
            $forbiddenRegexByLocale[$k] = [regex]::new("(?i)(?:^|[^\p{L}\p{Nd}_])($joined)", [System.Text.RegularExpressions.RegexOptions]::Compiled)
        }
    }
}
$styleRegex = [regex]::new('(\.\.\.|…|[–—])', [System.Text.RegularExpressions.RegexOptions]::Compiled)
$backtickRegex = [regex]::new('`[^`]+`|\([a-z0-9_-]+(?:\|[a-z0-9_-]+)+\)', [System.Text.RegularExpressions.RegexOptions]::Compiled)

# A placeholder names the parameter and its type and says nothing about what it does (FILEDO-1274).
$placeholderRegex = [regex]::new('^\s*(?:Parameter|Paramètre|Параметр)\s+[^().]{1,60}\((?:bool|int|size|duration|enum|path|string|glob|credential)\b', [System.Text.RegularExpressions.RegexOptions]'IgnoreCase, Compiled')

$styleChars = [char[]](0x2026, 0x2013, 0x2014)
$backtickChars = [char[]]('`', '(')
function Check-Text([string]$loc, [string]$where, [string]$val) {
    if ([string]::IsNullOrWhiteSpace($val)) { Fail "${loc}:${where} is empty"; return }
    if ($val.IndexOf('(') -ge 0 -and $placeholderRegex.IsMatch($val)) { Fail "${loc}:${where} is a placeholder '$val' (say what the parameter does)" }
    if ($val.Contains('...') -or $val.IndexOfAny($styleChars) -ge 0) {
        $sm = $styleRegex.Match($val)
        if ($sm.Success) { Fail "${loc}:${where} uses forbidden punctuation '$($sm.Groups[1].Value)' (write '..' or plain '-')" }
    }
    if ($forbiddenRegexByLocale.ContainsKey($loc)) {
        $prose = if ($val.IndexOfAny($backtickChars) -ge 0) { $backtickRegex.Replace($val, ' ') } else { $val }
        $fm = $forbiddenRegexByLocale[$loc].Match($prose)
        if ($fm.Success) {
            Fail "${loc}:${where} contains forbidden termbase match '$($fm.Groups[1].Value)'"
        }
    }
}

function Check-KeySet([string]$loc, [string]$section, [object]$obj, [object]$expected) {
    $props = $obj.PSObject.Properties
    $expSet = $null
    if ($expected -is [System.Collections.Generic.HashSet[string]] -and $expected.Comparer -eq [StringComparer]::Ordinal) {
        $expSet = $expected
    } else {
        $expSet = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        if ($null -ne $expected) {
            foreach ($e in $expected) { [void]$expSet.Add([string]$e) }
        }
    }
    $matched = 0
    foreach ($p in $props) {
        if ($expSet.Contains($p.Name)) { $matched++ }
        else { Fail "${loc}.${section} has extra unknown key '$($p.Name)'" }
    }
    if ($matched -ne $expSet.Count) {
        $actual = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        foreach ($p in $props) { [void]$actual.Add($p.Name) }
        foreach ($e in $expSet) {
            if (-not $actual.Contains($e)) { Fail "${loc}.${section} missing key '$e'" }
        }
    }
}

$expectedSafetyBadges = @('read-only', 'reversible', 'partly-reversible', 'permanent', 'needs-elevation', 'destructive')
$expectedExitKeys = @($exitCodeSet | ForEach-Object { [string]$_ })

foreach ($loc in $locales) {
    $ldoc = $i18n[$loc]
    if ([string]$ldoc.locale -ne $loc) { Fail "$loc.json has locale '$($ldoc.locale)'" }
    Check-KeySet $loc 'targetKinds' $ldoc.targetKinds $targetKindIds
    foreach ($tkId in $targetKindIds) {
        if ($ldoc.targetKinds.PSObject.Properties[$tkId]) {
            $tv = $ldoc.targetKinds.$tkId
            Check-Text $loc "targetKinds.$tkId.label" ([string]$tv.label)
            Check-Text $loc "targetKinds.$tkId.description" ([string]$tv.description)
        }
    }
    Check-KeySet $loc 'safetyBadges' $ldoc.safetyBadges $expectedSafetyBadges
    foreach ($sb in $expectedSafetyBadges) {
        if ($ldoc.safetyBadges.PSObject.Properties[$sb]) { Check-Text $loc "safetyBadges.$sb" ([string]$ldoc.safetyBadges.$sb) }
    }
    Check-KeySet $loc 'groups' $ldoc.groups $validGroups
    foreach ($g in $validGroups) {
        if ($ldoc.groups.PSObject.Properties[$g]) { Check-Text $loc "groups.$g" ([string]$ldoc.groups.$g) }
    }
    Check-KeySet $loc 'exitCodes' $ldoc.exitCodes $expectedExitKeys
    foreach ($ek in $expectedExitKeys) {
        if ($ldoc.exitCodes.PSObject.Properties[$ek]) { Check-Text $loc "exitCodes.$ek" ([string]$ldoc.exitCodes.$ek) }
    }
    Check-KeySet $loc 'families' $ldoc.families $familyNames
    foreach ($fn in $familyNames) {
        if ($ldoc.families.PSObject.Properties[$fn]) { Check-Text $loc "families.$fn.summary" ([string]$ldoc.families.$fn.summary) }
    }
    Check-KeySet $loc 'sharedOptions' $ldoc.sharedOptions $sharedOptIds
    foreach ($soId in $sharedOptIds) {
        if ($ldoc.sharedOptions.PSObject.Properties[$soId]) {
            $sv = $ldoc.sharedOptions.$soId
            Check-Text $loc "sharedOptions.$soId.label" ([string]$sv.label)
            Check-Text $loc "sharedOptions.$soId.tooltip" ([string]$sv.tooltip)
            Check-Text $loc "sharedOptions.$soId.help" ([string]$sv.help)
        }
    }
    $locForbRe = if ($forbiddenRegexByLocale.ContainsKey($loc)) { $forbiddenRegexByLocale[$loc] } else { $null }
    Check-KeySet $loc 'commands' $ldoc.commands $cmdById.Keys
    $cmdProps = $ldoc.commands.PSObject.Properties
    foreach ($cid in $cmdById.Keys) {
        $cp = $cmdProps[$cid]
        if ($null -eq $cp) { continue }
        $cv = $cp.Value
        $cvProps = $cv.PSObject.Properties
        foreach ($fld in 'short', 'summary', 'whatItDoes', 'whenToUse', 'whatItChanges') {
            $fp = $cvProps[$fld]
            if ($null -eq $fp) { Fail "${loc}.commands.$cid missing '$fld'"; continue }
            $val = [string]$fp.Value
            if ([string]::IsNullOrWhiteSpace($val)) { Fail "${loc}:commands.$cid.$fld is empty"; continue }
            if ($val.IndexOf('(') -ge 0 -and $placeholderRegex.IsMatch($val)) { Fail "${loc}:commands.$cid.$fld is a placeholder '$val' (say what the parameter does)" }
            if ($val.Contains('...') -or $val.IndexOfAny($styleChars) -ge 0) {
                $sm = $styleRegex.Match($val)
                if ($sm.Success) { Fail "${loc}:commands.$cid.$fld uses forbidden punctuation '$($sm.Groups[1].Value)' (write '..' or plain '-')" }
            }
            if ($null -ne $locForbRe) {
                $prose = if ($val.IndexOfAny($backtickChars) -ge 0) { $backtickRegex.Replace($val, ' ') } else { $val }
                $fm = $locForbRe.Match($prose)
                if ($fm.Success) { Fail "${loc}:commands.$cid.$fld contains forbidden termbase match '$($fm.Groups[1].Value)'" }
            }
        }
        $expectedParams = @($cmdById[$cid].parameters | ForEach-Object { [string]$_.id })
        $paramsProp = $cvProps['params']
        if ($null -eq $paramsProp) { Fail "${loc}.commands.$cid missing 'params'"; continue }
        $paramsObj = $paramsProp.Value
        Check-KeySet $loc "commands.$cid.params" $paramsObj $expectedParams
        $paramProps = $paramsObj.PSObject.Properties
        foreach ($pidName in $expectedParams) {
            $pp = $paramProps[$pidName]
            if ($null -eq $pp) { continue }
            $pvProps = $pp.Value.PSObject.Properties
            foreach ($pf in 'label', 'tooltip', 'help') {
                $val = [string]$pvProps[$pf].Value
                if ([string]::IsNullOrWhiteSpace($val)) { Fail "${loc}:commands.$cid.params.$pidName.$pf is empty"; continue }
                if ($val.IndexOf('(') -ge 0 -and $placeholderRegex.IsMatch($val)) { Fail "${loc}:commands.$cid.params.$pidName.$pf is a placeholder '$val' (say what the parameter does)" }
                if ($val.Contains('...') -or $val.IndexOfAny($styleChars) -ge 0) {
                    $sm = $styleRegex.Match($val)
                    if ($sm.Success) { Fail "${loc}:commands.$cid.params.$pidName.$pf uses forbidden punctuation '$($sm.Groups[1].Value)' (write '..' or plain '-')" }
                }
                if ($null -ne $locForbRe) {
                    $prose = if ($val.IndexOfAny($backtickChars) -ge 0) { $backtickRegex.Replace($val, ' ') } else { $val }
                    $fm = $locForbRe.Match($prose)
                    if ($fm.Success) { Fail "${loc}:commands.$cid.params.$pidName.$pf contains forbidden termbase match '$($fm.Groups[1].Value)'" }
                }
            }
        }
    }
}

# ---- 4. Go Dispatcher Parity ------------------------------------------------
$dispatchGo = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\dispatch.go'), $utf8NoBom)
$handlersGo = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\command_handlers.go'), $utf8NoBom)
$vdGo       = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\vdisk_verbs.go'), $utf8NoBom)
$queryGo    = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\query_cmd_windows.go'), $utf8NoBom)
$appCmdGo   = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\appcmd.go'), $utf8NoBom)

# 4a. dispatch.go verbOf
if ($dispatchGo -match '(?ms)func verbOf\(word string\) string \{(.*?)^\}') {
    $verbBlock = $Matches[1]
    foreach ($m in [regex]::Matches($verbBlock, '\{"([^"]+)",\s*list_of_flags_for_')) {
        $v = $m.Groups[1].Value
        if (-not $dispatchVerbsInCatalog.Contains($v) -and -not $grammarPrefixes.Contains($v)) {
            Fail "dispatch.go verbOf '$v' is not covered in catalog/commands.json"
        }
    }
} else {
    Stop-Unverified 'could not locate verbOf in cmd/filedo/dispatch.go'
}

# 4b. command_handlers.go canonicalGenericOp
if ($handlersGo -match '(?ms)func canonicalGenericOp\([^)]*\)[^{]*\{(.*?)^\}') {
    $canonBlock = $Matches[1]
    foreach ($m in [regex]::Matches($canonBlock, 'return "([^"]+)",\s*run(Acts|Judges)')) {
        $op = $m.Groups[1].Value
        $catOp = if ($op -eq 'fill-verify') { 'fill verify' } else { $op }
        if (-not $cmdByName.ContainsKey($catOp)) {
            Fail "command_handlers.go canonicalGenericOp '$op' is missing from catalog/commands.json"
        }
    }
} else {
    Stop-Unverified 'could not locate canonicalGenericOp in cmd/filedo/command_handlers.go'
}

# 4c. vdisk_verbs.go vdVerbs (bidirectional)
if ($vdGo -match '(?ms)var vdVerbs = \[\]vdVerb\{(.*?)^\}') {
    $vdBlock = $Matches[1]
    $goVd = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($m in [regex]::Matches($vdBlock, '\{name:\s*"([^"]+)"')) {
        $vn = $m.Groups[1].Value
        [void]$goVd.Add($vn)
        if (-not $cmdByName.ContainsKey("vd $vn")) {
            Fail "vdisk_verbs.go vdVerbs '$vn' is missing from catalog/commands.json"
        }
    }
    foreach ($c in @($cat.commands)) {
        if ([string]$c.family -eq 'vd') {
            $shortV = ([string]$c.name) -replace '^vd ', ''
            if (-not $goVd.Contains($shortV)) {
                Fail "catalog vd command '$($c.name)' does not exist in vdisk_verbs.go vdVerbs"
            }
        }
    }
} else {
    Stop-Unverified 'could not locate vdVerbs in cmd/filedo/vdisk_verbs.go'
}

# 4d. query_cmd_windows.go queryCollectors (bidirectional)
if ($queryGo -match '(?ms)var queryCollectors = map\[string\]queryCollector\{(.*?)^\}') {
    $qBlock = $Matches[1]
    $goQ = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($m in [regex]::Matches($qBlock, '"([^"]+)":\s*query')) {
        $qt = $m.Groups[1].Value
        [void]$goQ.Add($qt)
        if (-not $cmdByName.ContainsKey("query $qt")) {
            Fail "query_cmd_windows.go queryCollectors '$qt' is missing from catalog/commands.json"
        }
    }
    foreach ($c in @($cat.commands)) {
        if ([string]$c.family -eq 'query') {
            $shortQ = ([string]$c.name) -replace '^query ', ''
            if (-not $goQ.Contains($shortQ)) {
                Fail "catalog query command '$($c.name)' does not exist in query_cmd_windows.go queryCollectors"
            }
        }
    }
} else {
    Stop-Unverified 'could not locate queryCollectors in cmd/filedo/query_cmd_windows.go'
}

# 4e. fdsec verbs
foreach ($fv in @('secure', 'unsecure', 'reveal', 'fdsec info', 'fdsec verify', 'fdsec register', 'fdsec unregister')) {
    if (-not $cmdByName.ContainsKey($fv)) { Fail "fdsec verb '$fv' is missing from catalog/commands.json" }
}

# 4f. appCmdFirstWords
if ($appCmdGo -match '(?ms)var appCmdFirstWords = map\[string\]bool\{(.*?)^\}') {
    $awBlock = $Matches[1]
    $appCommands = @($cat.commands | Where-Object { $_.family -eq 'app' -and $_.exe -eq 'filedo.exe' })
    $appFirstWordsCat = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($ac in $appCommands) {
        [void]$appFirstWordsCat.Add(([string]$ac.name -split ' ')[0])
    }
    foreach ($m in [regex]::Matches($awBlock, '"([^"]+)":\s*true')) {
        $w = $m.Groups[1].Value
        if (-not $appFirstWordsCat.Contains($w)) {
            Fail "appcmd.go appCmdFirstWords '$w' has no matching app command in catalog/commands.json"
        }
    }
} else {
    Stop-Unverified 'could not locate appCmdFirstWords in cmd/filedo/appcmd.go'
}

# ---- 4g. Parsed option words against the manifest (FILEDO-0390) --------------
# Each row names a parser and the catalog command it serves. Every option word that the parser accepts - a literal
# case label, plus the keys of the shared option table when the parser has one - must be declared by that command:
# in its manifestOptions, or as a parameter's id, spelling or alias. An accepted word that is not declared passes only
# when packaging/command-option-parity-baseline.txt names it. The baseline shrinks: a line whose word is now declared,
# or no longer accepted, fails the check.
$optionParityRows = @(
    [pscustomobject]@{ Command = 'copy';           File = 'cmd\filedo\copy_handler.go';             Func = 'parseCopyFlags';          Table = '' }
    [pscustomobject]@{ Command = 'wait';            File = 'cmd\filedo\wait_cmd.go';                Func = 'parseWaitArgs';          Table = '' }
    [pscustomobject]@{ Command = 'watch';           File = 'cmd\filedo\stream_cmd.go';              Func = 'parseWatchArgs';         Table = '' }
    [pscustomobject]@{ Command = 'tail';            File = 'cmd\filedo\stream_cmd.go';              Func = 'parseTailArgs';          Table = '' }
    [pscustomobject]@{ Command = 'query processes'; File = 'cmd\filedo\query_inventory_windows.go'; Func = 'parseQueryProcessArgs'; Table = '' }
    [pscustomobject]@{ Command = 'query memory';    File = 'cmd\filedo\query_memory_windows.go';     Func = 'parseQueryMemoryArgs';   Table = '' }
    [pscustomobject]@{ Command = 'process watch';   File = 'cmd\filedo\process_watch_cmd.go';        Func = 'parseProcessWatchArgs';  Table = '' }
    [pscustomobject]@{ Command = 'restore';         File = 'cmd\filedo\backup_cmd.go';              Func = 'parseBackupArgs';        Table = 'backupOptionWords'; Refused = @('sec','keep-zip','keep-monthly','root','include-root','skip-links','hash') }
)
function ConvertTo-OptionWord([string]$word) { return $word.Trim().TrimStart('-').ToLowerInvariant() }

$baselinePath = Join-Path $root 'packaging\command-option-parity-baseline.txt'
if (-not (Test-FileDoPath -Path $baselinePath -PathType Leaf)) { Stop-Unverified 'packaging/command-option-parity-baseline.txt is missing' }
$optionBaseline = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($line in [IO.File]::ReadAllLines($baselinePath, $utf8NoBom)) {
    $t = $line.Trim()
    if ($t -eq '' -or $t.StartsWith('#')) { continue }
    $parts = $t -split '\|', 2
    if ($parts.Count -ne 2) { Fail "command-option-parity-baseline.txt: malformed line '$t' (want command|word)"; continue }
    [void]$optionBaseline.Add("$($parts[0].Trim())|$(ConvertTo-OptionWord $parts[1])")
}
$baselineUsed = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$missingSources = @(Get-FileDoMissingPath -Path @($optionParityRows | ForEach-Object { Join-Path $root $_.File } | Sort-Object -Unique))
foreach ($row in $optionParityRows) {
    $srcPath = Join-Path $root $row.File
    if ($srcPath -in $missingSources) { Stop-Unverified "$($row.File) is missing" }
    $src = [IO.File]::ReadAllText($srcPath, $utf8NoBom)
    $fn = [regex]::Match($src, "(?ms)^func $([regex]::Escape($row.Func))\(.*?^\}")
    if (-not $fn.Success) { Stop-Unverified "could not locate $($row.Func) in $($row.File)" }
    $accepted = [System.Collections.Generic.SortedSet[string]]::new([StringComparer]::Ordinal)
    foreach ($m in [regex]::Matches($fn.Value, '(?m)^\s*case ((?:"[^"]+"\s*,?\s*)+):')) {
        foreach ($q in [regex]::Matches($m.Groups[1].Value, '"([^"]+)"')) { [void]$accepted.Add((ConvertTo-OptionWord $q.Groups[1].Value)) }
    }
    if ($row.Table) {
        $tb = [regex]::Match($src, "(?ms)^var $([regex]::Escape($row.Table)) = map\[string\]bool\{(.*?)^\}")
        if (-not $tb.Success) { Stop-Unverified "could not locate $($row.Table) in $($row.File)" }
        foreach ($m in [regex]::Matches($tb.Groups[1].Value, '"([^"]+)"\s*:')) { [void]$accepted.Add((ConvertTo-OptionWord $m.Groups[1].Value)) }
    }
    $found = @($cat.commands | Where-Object { [string]$_.name -eq $row.Command })
    if ($found.Count -ne 1) { Stop-Unverified "catalog does not hold exactly one command named '$($row.Command)'" }
    $declared = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($o in @($found[0].manifestOptions)) { [void]$declared.Add((ConvertTo-OptionWord ([string]$o))) }
    foreach ($p in @($found[0].parameters)) {
        [void]$declared.Add((ConvertTo-OptionWord ([string]$p.id)))
        [void]$declared.Add((ConvertTo-OptionWord ([string]$p.spelling)))
        foreach ($a in @($p.aliases)) { [void]$declared.Add((ConvertTo-OptionWord ([string]$a))) }
    }
    # Shared options the command references declare their spellings too; a word the verb refuses is not accepted.
    foreach ($ref in @($found[0].sharedOptionRefs)) {
        foreach ($so in @($cat.sharedOptions | Where-Object { [string]$_.id -eq [string]$ref })) {
            [void]$declared.Add((ConvertTo-OptionWord ([string]$so.id)))
            [void]$declared.Add((ConvertTo-OptionWord ([string]$so.spelling)))
            foreach ($a in @($so.aliases)) { [void]$declared.Add((ConvertTo-OptionWord ([string]$a))) }
        }
    }
    foreach ($w in $accepted) {
        if ($row.PSObject.Properties['Refused'] -and ($row.Refused -contains $w)) { continue }
        if ($declared.Contains($w)) { continue }
        $key = "$($row.Command)|$w"
        if ($optionBaseline.Contains($key)) { [void]$baselineUsed.Add($key); continue }
        Fail "option parity: '$($row.Command)' accepts '$w' in $($row.Func) but the manifest does not declare it (declare it in catalog/commands.json; a new undeclared word is never added to the baseline)"
    }
}
foreach ($key in $optionBaseline) {
    if (-not $baselineUsed.Contains($key)) { Fail "command-option-parity-baseline.txt: '$key' is stale (the word is declared now, no longer accepted, or its command is not a parity row) - remove the line" }
}

# ---- 4h. Global --stop-file parity (FILEDO-1839) ----------------------------
# cmd/filedo/main.go parses --stop-file in extractGlobalFlags and watches it in main() for every command that does not
# exit earlier (app, developer, can, copies, mcp, engine serve). Under WINDOWS-FILE-ENGINE rule 3, clients only pass
# options listed in commands --json, so every supervised command must declare stop-file in sharedOptionRefs,
# --stop-file in manifestOptions, and --stop-file in synopsis; non-supervised commands must not.
$mainGoForStop = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\main.go'), $utf8NoBom)
if ($mainGoForStop -notmatch '(?m)lower == "--stop-file"' -or $mainGoForStop -notmatch 'globalInterruptHandler\.WatchStopFile\(stopFilePath\)') {
    Stop-Unverified 'could not locate global --stop-file parsing or WatchStopFile wiring in cmd/filedo/main.go'
}
$nonSupervisedStop = [System.Collections.Generic.HashSet[string]]::new([string[]]@('can', 'copies', 'mcp', 'engine serve'), [StringComparer]::Ordinal)
foreach ($c in @($cat.commands)) {
    $cname = [string]$c.name
    $cfam = [string]$c.family
    $wantStop = ($cfam -notin @('app', 'developer')) -and (-not $nonSupervisedStop.Contains($cname))
    $hasShared = @($c.sharedOptionRefs) -contains 'stop-file'
    $hasManifest = @($c.manifestOptions) -contains '--stop-file'
    $hasSynopsis = ([string]$c.synopsis).Contains('--stop-file')
    if ($wantStop) {
        if (-not $hasShared) { Fail "stop-file parity: '$cname' obeys global --stop-file but sharedOptionRefs omits 'stop-file'" }
        if (-not $hasManifest) { Fail "stop-file parity: '$cname' obeys global --stop-file but manifestOptions omits '--stop-file'" }
        if (-not $hasSynopsis) { Fail "stop-file parity: '$cname' obeys global --stop-file but synopsis omits '--stop-file'" }
    } else {
        if ($hasShared -or $hasManifest -or $hasSynopsis) {
            Fail "stop-file parity: non-supervised '$cname' (family=$cfam) must not declare --stop-file (shared=$hasShared, manifest=$hasManifest, synopsis=$hasSynopsis)"
        }
    }
}

# ---- 5. Capability & Help Wiring Parity (catalog-driven lookups) -------------
$runModeGo = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\run_mode_windows.go'), $utf8NoBom)
$guardGo   = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\guardrails.go'), $utf8NoBom)
$mainGo    = [IO.File]::ReadAllText((Join-Path $root 'cmd\filedo\main.go'), $utf8NoBom)

if ($runModeGo -match '(?ms)func runModeCapsFor\(op string\) RunModeCaps \{(.*?)^\}') {
    $rmBody = $Matches[1]
    if ($rmBody -notmatch 'catalogRunModeCaps\[') {
        Fail 'run_mode_windows.go runModeCapsFor does not read from catalogRunModeCaps'
    }
    if ($rmBody -match 'case\s+"copy",\s*"auto-copy"') {
        Fail 'run_mode_windows.go runModeCapsFor still contains hardcoded capability switch cases'
    }
} else {
    Stop-Unverified 'could not locate runModeCapsFor in cmd/filedo/run_mode_windows.go'
}

if ($guardGo -match '(?ms)func guardrailSupport\(verb string\)[^{]*\{(.*?)^\}') {
    $gsBody = $Matches[1]
    if ($gsBody -notmatch 'catalogGuardrailCaps\[') {
        Fail 'guardrails.go guardrailSupport does not read from catalogGuardrailCaps'
    }
    if ($gsBody -match 'case\s+"copy",\s*"auto-copy"') {
        Fail 'guardrails.go guardrailSupport still contains hardcoded capability switch cases'
    }
} else {
    Stop-Unverified 'could not locate guardrailSupport in cmd/filedo/guardrails.go'
}

if ($mainGo -notmatch 'fmt\.Sprintf\(catalogShortUsageTemplate,\s*version\)') {
    Fail 'cmd/filedo/main.go shortUsage does not derive from catalogShortUsageTemplate'
}
if ($mainGo -match '(?m)^const\s+usageTemplate\s*=') {
    Fail 'cmd/filedo/main.go still defines hardcoded usageTemplate'
}

# ---- 5b. Desktop window wiring (FILEDO-0343) -----------------------------------
# The window embeds the catalog and builds its Command page, picker and guide from it; every rail job
# the catalog names is registered by JobCatalogue.vb.
$wpfDir = Join-Path $root 'filedo_wpf'
$vbproj = [IO.File]::ReadAllText((Join-Path $wpfDir 'FileDOWpf.vbproj'), $utf8NoBom)
if ($vbproj -notmatch 'FileDOWpf\.catalog\.commands\.json' -or $vbproj -notmatch 'FileDOWpf\.catalog\.i18n\.') {
    Fail 'filedo_wpf/FileDOWpf.vbproj does not embed catalog/commands.json and catalog/i18n/*.json'
}
$jobsVb = [IO.File]::ReadAllText((Join-Path $wpfDir 'JobCatalogue.vb'), $utf8NoBom)
foreach ($c in @($cat.commands)) {
    $rail = [string]$c.ui.railJobId
    if (-not $rail) { continue }
    $registered = $jobsVb.Contains('"' + $rail + '"')
    if (-not $registered -and $rail.StartsWith('rail_job_vd_')) {
        $registered = $jobsVb.Contains('RegisterDisk("' + $rail.Substring(12) + '"')
    }
    if (-not $registered) { Fail "catalog command '$($c.name)' names rail job '$rail', which JobCatalogue.vb does not register" }
}
$commandPageVb = [IO.File]::ReadAllText((Join-Path $wpfDir 'CommandPageSpec.vb'), $utf8NoBom)
if ($commandPageVb -notmatch 'Operations As String\(\) = BuildOperations\(\)') {
    Fail 'filedo_wpf/CommandPageSpec.vb Operations is not built from the command catalog'
}

# ---- 6. Projected Manifest Freshness ----------------------------------------
if (-not $SkipProjectionCheck) {
    $projOut = & "$PSScriptRoot\build-command-artifacts.ps1" -Check -CatalogDir $CatalogDir *>&1 | Out-String
    $projCode = $LASTEXITCODE
    if ($projCode -eq 2) {
        Stop-Unverified "build-command-artifacts.ps1 -Check returned 2: $($projOut.Trim())"
    }
    if ($projCode -ne 0) {
        foreach ($line in ($projOut -split "`r?`n")) {
            if ($line -match '^\s*FAIL\s+(.+)$') { Fail $Matches[1] }
        }
        if ($failures.Count -eq 0) { Fail "build-command-artifacts.ps1 -Check exited $projCode" }
    }
}

$elapsed = $sw.Elapsed.TotalSeconds
if ($failures.Count) {
    $failures | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
    Write-Host ("command-catalog: FAIL ({0} problems in {1:N2} s)" -f $failures.Count, $elapsed) -ForegroundColor Red
    exit 1
}

Write-Host ("command-catalog: PASS ({0} commands, 5 locales, {1} shared options, {2} target kinds, Go dispatch + manifest in sync in {3:N2} s)" -f `
    $cmdById.Count, $sharedOptIds.Count, $targetKindIds.Count, $elapsed) -ForegroundColor Green
exit 0
