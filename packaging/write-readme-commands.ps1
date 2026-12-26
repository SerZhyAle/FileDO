#Requires -Version 7.0
<#
.SYNOPSIS
  Writes the generated command tables of the five README files from the command database (FILEDO-0344).

.DESCRIPTION
  The "Operations" part of each README's Command Reference is a render target: one table per command group,
  every user command of catalog/commands.json with its aliases, what it does, what it applies to, its
  parameters with their allowed values or ranges, its safety badges and an example - the prose taken from
  catalog/i18n/<locale>.json. The block sits between the markers
      <!-- BEGIN GENERATED: command-reference -->  ..  <!-- END GENERATED: command-reference -->
  and is never edited by hand; change the database and run this script. Everything outside the markers
  (target types, shortcuts, modifiers, narrative) stays hand-authored.

  First run on a README with no markers: the block replaces the body of the Operations heading (the third
  heading level after the Command Reference heading, up to the first fourth-level heading below it).

    (no switch)  writes every README whose block differs (UTF-8 without BOM, the file's own line ends).
    -Check       writes nothing; prints "  FAIL  <reason>" per stale or unmarked README and a verdict line.

  Exit code (CHECK-VERDICT): 0 = written, or current under -Check; 1 = -Check found a stale README;
  2 = could not verify (a file is missing, does not parse, or the region cannot be found).
#>
[CmdletBinding()]
param([switch]$Check)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $root 'scripts\filedo-cli.ps1')
$global:LASTEXITCODE = 0
$begin = '<!-- BEGIN GENERATED: command-reference -->'
$end = '<!-- END GENERATED: command-reference -->'

function Stop-Unverified([string]$why) {
    Write-Host "readme-commands: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}

$utf8 = [Text.UTF8Encoding]::new($false)
$dbPath = Join-Path $root 'catalog\commands.json'
if (-not (Test-FileDoPath -Path $dbPath)) { Stop-Unverified 'catalog/commands.json is missing' }
try { $db = [IO.File]::ReadAllText($dbPath, $utf8) | ConvertFrom-Json } catch { Stop-Unverified "catalog/commands.json does not parse: $($_.Exception.Message)" }

# README file, catalog locale, the Operations heading text, and the fixed table words of that language.
$targets = @(
    @{ File = 'README.md';    Locale = 'en'; Heading = '### Operations';
       Cols = 'Command', 'What it does', 'Applies to', 'Parameters', 'Safety', 'Example'; Aliases = 'also'; Default = 'default'; Note = 'Generated from the command database (`catalog/`); run `packaging/write-readme-commands.ps1` after changing it.' }
    @{ File = 'README.ru.md'; Locale = 'ru'; Heading = '### Операции';
       Cols = 'Команда', 'Что делает', 'К чему применяется', 'Параметры', 'Безопасность', 'Пример'; Aliases = 'также'; Default = 'по умолчанию'; Note = 'Таблицы собраны из базы команд (`catalog/`); после её изменения запустите `packaging/write-readme-commands.ps1`.' }
    @{ File = 'README.ua.md'; Locale = 'uk'; Heading = '### Операції';
       Cols = 'Команда', 'Що робить', 'До чого застосовується', 'Параметри', 'Безпека', 'Приклад'; Aliases = 'також'; Default = 'за замовчуванням'; Note = 'Таблиці зібрано з бази команд (`catalog/`); після її зміни запустіть `packaging/write-readme-commands.ps1`.' }
    @{ File = 'README.de.md'; Locale = 'de'; Heading = '### Operationen';
       Cols = 'Befehl', 'Was er tut', 'Gilt für', 'Parameter', 'Sicherheit', 'Beispiel'; Aliases = 'auch'; Default = 'Standard'; Note = 'Aus der Befehlsdatenbank (`catalog/`) erzeugt; nach einer Änderung `packaging/write-readme-commands.ps1` ausführen.' }
    @{ File = 'README.fr.md'; Locale = 'fr'; Heading = '### Opérations';
       Cols = 'Commande', 'Ce qu''elle fait', 'S''applique à', 'Paramètres', 'Sécurité', 'Exemple'; Aliases = 'aussi'; Default = 'par défaut'; Note = 'Généré depuis la base des commandes (`catalog/`) ; après une modification, lancez `packaging/write-readme-commands.ps1`.' }
)

function Get-Prop($obj, [string]$name) {
    if ($null -eq $obj) { return $null }
    $p = $obj.PSObject.Properties[$name]
    if ($p) { return $p.Value } else { return $null }
}

function Format-Cell([string]$s) {
    if ($null -eq $s) { return '' }
    return (($s -replace '\r?\n', ' ') -replace '\|', '\|').Trim()
}

function Format-Param($p, $t) {
    $text = "``$($p.spelling)``"
    $range = $null
    if ($p.kind -eq 'enum' -and @($p.values).Count) { $range = (@($p.values) | ForEach-Object { "``$_``" }) -join ', ' }
    elseif ($null -ne $p.min -or $null -ne $p.max) {
        $unit = if ($p.unit) { " $($p.unit)" } else { '' }
        $range = if ($null -eq $p.max) { ">= $($p.min)$unit" } elseif ($null -eq $p.min) { "<= $($p.max)$unit" } else { "$($p.min)..$($p.max)$unit" }
    }
    if ($range) { $text += " ($range)" }
    if ($null -ne $p.default -and $p.default -isnot [bool] -and "$($p.default)" -ne '') { $text += " - $($t.Default) $($p.default)" }
    return $text
}

function New-Block($t, $loc) {
    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add($begin)
    $lines.Add('')
    $lines.Add("_$($t.Note)_")
    $users = @($db.commands | Where-Object { $_.audience -eq 'user' -and -not $_.deprecated })
    $groupOrder = @($loc.groups.PSObject.Properties.Name)
    foreach ($g in $groupOrder) {
        $cmds = @($users | Where-Object { $_.group -eq $g })
        if (-not $cmds.Count) { continue }
        $lines.Add('')
        $lines.Add("**$(Format-Cell (Get-Prop $loc.groups $g))**")
        $lines.Add('')
        $lines.Add('| ' + ($t.Cols -join ' | ') + ' |')
        $lines.Add('|' + (($t.Cols | ForEach-Object { '---' }) -join '|') + '|')
        foreach ($c in $cmds) {
            $txt = Get-Prop $loc.commands $c.id
            $name = "``$($c.name)``"
            if (@($c.aliases).Count) { $name += " ($($t.Aliases) " + ((@($c.aliases) | ForEach-Object { $a = if ($_ -is [string]) { $_ } else { Get-Prop $_ 'spelling' }; "``$a``" }) -join ', ') + ')' }
            $what = Get-Prop $txt 'summary'
            if (-not $what) { $what = Get-Prop $txt 'short' }
            $kinds = @($c.targets | ForEach-Object { $_.kind } | Select-Object -Unique)
            $applies = ($kinds | ForEach-Object { $k = Get-Prop $loc.targetKinds $_; if ($k) { $k.label } else { $_ } }) -join ', '
            $params = (@($c.parameters) | ForEach-Object { Format-Param $_ $t }) -join '; '
            $badges = [System.Collections.Generic.List[string]]::new()
            $rev = Get-Prop $loc.safetyBadges $c.safety.reversibility
            if ($rev) { $badges.Add($rev) }
            if ($c.safety.needsElevation) { $badges.Add($loc.safetyBadges.'needs-elevation') }
            if ($c.safety.confirmationWord -or $c.safety.isDestructive) { $badges.Add($loc.safetyBadges.destructive) }
            $ex = @($c.examples | Where-Object { $_.shell -eq 'cmd' }) + @($c.examples) | Select-Object -First 1
            $exText = if ($ex) { "``$($ex.line)``" } else { '' }
            $cells = @($name, (Format-Cell $what), (Format-Cell $applies), (Format-Cell $params), (Format-Cell ($badges -join ', ')), (Format-Cell $exText))
            $lines.Add('| ' + ($cells -join ' | ') + ' |')
        }
    }
    $lines.Add('')
    $lines.Add($end)
    return $lines
}

$stale = [System.Collections.Generic.List[string]]::new()
$written = 0
$missing = @(Get-FileDoMissingPath -Path @($targets | ForEach-Object { Join-Path $root $_.File; Join-Path $root "catalog\i18n\$($_.Locale).json" }))
foreach ($t in $targets) {
    $path = Join-Path $root $t.File
    $locPath = Join-Path $root "catalog\i18n\$($t.Locale).json"
    if ($missing -contains $path) { Stop-Unverified "$($t.File) is missing" }
    if ($missing -contains $locPath) { Stop-Unverified "catalog/i18n/$($t.Locale).json is missing" }
    try { $loc = [IO.File]::ReadAllText($locPath, $utf8) | ConvertFrom-Json } catch { Stop-Unverified "catalog/i18n/$($t.Locale).json does not parse" }

    $raw = [IO.File]::ReadAllText($path, $utf8)
    $nl = if ($raw.Contains("`r`n")) { "`r`n" } else { "`n" }
    $lines = [System.Collections.Generic.List[string]]::new([string[]]($raw -split '\r?\n'))
    $block = New-Block $t $loc

    $b = $lines.IndexOf($begin); $e = $lines.IndexOf($end)
    if ($b -ge 0 -and $e -gt $b) {
        $from = $b; $count = $e - $b + 1
    } else {
        $h = $lines.IndexOf($t.Heading)
        if ($h -lt 0) { Stop-Unverified "$($t.File) has no markers and no '$($t.Heading)' heading" }
        $stop = -1
        for ($i = $h + 1; $i -lt $lines.Count; $i++) { if ($lines[$i] -match '^#{2,4} ') { $stop = $i; break } }
        if ($stop -lt 0 -or $lines[$stop] -notmatch '^#### ') { Stop-Unverified "$($t.File): no fourth-level heading closes '$($t.Heading)'" }
        $from = $h + 1; $count = $stop - $from
        $block = @('') + $block + @('')
    }
    $current = $lines.GetRange($from, $count)
    if (($current -join "`n") -ceq ($block -join "`n")) { continue }
    if ($Check) {
        $why = if ($b -ge 0) { 'block differs from the command database' } else { 'has no generated block yet' }
        $stale.Add("$($t.File): $why")
        continue
    }
    $lines.RemoveRange($from, $count)
    $lines.InsertRange($from, [string[]]$block)
    [IO.File]::WriteAllText($path, ($lines -join $nl), $utf8)
    Write-Host "  wrote $($t.File)"
    $written++
}

if ($Check) {
    if ($stale.Count) {
        $stale | ForEach-Object { Write-Host "  FAIL  $_" -ForegroundColor Red }
        Write-Host "readme-commands: FAIL ($($stale.Count) stale)" -ForegroundColor Red
        exit 1
    }
    Write-Host "readme-commands: PASS ($($targets.Count) READMEs current)"
    exit 0
}
Write-Host "readme-commands: WROTE ($written of $($targets.Count) READMEs changed)"
exit 0
