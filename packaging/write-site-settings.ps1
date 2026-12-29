#Requires -Version 7.0
<#
.SYNOPSIS
  Writes the settings reference of FileDO Commander's settings page (en, de, fr) from Commander's own
  source, or checks that it is current (FILEDO-0532).

.DESCRIPTION
  docs/commander/settings.html (en, ru, ua spans), docs/de/commander/settings.html and
  docs/fr/commander/settings.html carry, between the commander-settings markers, one anchored section
  per page of Commander's Settings window, in the rail's order: the page's name and purpose, then per
  group its rows - each control's name and hint in the interface's own words, its default and, for a
  number, its range. Nothing there is typed by hand. The sources, all under filedo_commander\:
    * SettingsWindow.vb   M1Order (the rail) and Pages (the function that builds each page);
    * SettingsPage*.vb    the groups and rows; a helper that returns a row is read through its
                          parameters, so Flag(context, "id", "key", ..) reads as the row it builds;
    * *Texts.vb, CommanderText.vb   the words, in five languages;
    * *.vb Const and ReadOnly arrays   the defaults and ranges the rows name;
    * schemes\*.json      the name of the default colour scheme.
  Nothing is built and Commander is not run, so a source change fails -Check at once. The head, hero,
  look pictures and footer of each page are hand-written.

  A default the sources compute at run time is shown with a phrase of $computed below, tied to the
  exact source expression: a changed expression is an error until the table follows it. A row form
  the reader does not know is an error too, never a silent gap.

  Exit codes (CHECK-VERDICT): 0 = written or current, 1 = a defect (stale page, a row or a word the
  reader cannot place), 2 = could not verify (a source or a page is missing). The last line is the
  verdict.

.PARAMETER Check
  Write nothing; fail when a page differs from what the sources give.
#>
[CmdletBinding()]
param([switch]$Check)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$global:LASTEXITCODE = 0
$root = Split-Path $PSScriptRoot -Parent
$source = Join-Path $root 'filedo_commander'
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
$label = if ($Check) { 'write-site-settings -Check' } else { 'write-site-settings' }
$order = 'en', 'ru', 'uk', 'de', 'fr'

function Stop-Unverified([string]$why) {
    Write-Host "${label}: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
    exit 2
}
function Stop-Defect([string]$why) {
    Write-Host "  FAIL  $why" -ForegroundColor Red
    Write-Host "${label}: FAIL (1 problem)" -ForegroundColor Red
    exit 1
}
function Read-Source([string]$name) {
    $path = Join-Path $source $name
    if (-not (Test-FileDoPath -Path $path -PathType Leaf)) { Stop-Unverified "filedo_commander\$name is missing" }
    return [IO.File]::ReadAllText($path)
}

# ---- The page's own words (everything else is the program's) -------------------------
$words = @{
    setting  = @{ en = 'Setting'; ru = 'Настройка'; uk = 'Налаштування'; de = 'Einstellung'; fr = 'Paramètre' }
    default  = @{ en = 'Default'; ru = 'По умолчанию'; uk = 'Типово'; de = 'Standard'; fr = 'Par défaut' }
    # Commander delegates ValueOn and ValueOff to UiKit's KitDefaultStrings.
    on       = @{ en = 'On'; ru = 'Включено'; uk = 'Увімкнено'; de = 'Ein'; fr = 'Activé' }
    off      = @{ en = 'Off'; ru = 'Выключено'; uk = 'Вимкнено'; de = 'Aus'; fr = 'Désactivé' }
    empty    = @{ en = 'empty'; ru = 'пусто'; uk = 'порожньо'; de = 'leer'; fr = 'vide' }
    button   = @{ en = 'button'; ru = 'кнопка'; uk = 'кнопка'; de = 'Schaltfläche'; fr = 'bouton' }
    info     = @{ en = 'shown, not set'; ru = 'только показ'; uk = 'лише показ'; de = 'nur Anzeige'; fr = 'affichage seul' }
    link     = @{ en = 'opens a page'; ru = 'открывает страницу'; uk = 'відкриває сторінку'; de = 'öffnet eine Seite'; fr = 'ouvre une page' }
    tester   = @{ en = 'press a key to see its action'; ru = 'нажмите клавишу, чтобы увидеть её действие'; uk = 'натисніть клавішу, щоб побачити її дію'; de = 'Taste drücken, um ihre Aktion zu sehen'; fr = 'appuyez sur une touche pour voir son action' }
    range    = @{ en = 'from {0} to {1}'; ru = 'от {0} до {1}'; uk = 'від {0} до {1}'; de = 'von {0} bis {1}'; fr = 'de {0} à {1}' }
    offered  = @{ en = 'offered: {0}'; ru = 'на выбор: {0}'; uk = 'на вибір: {0}'; de = 'zur Wahl: {0}'; fr = 'au choix : {0}' }
    keysPage = @{ en = 'The list of actions and their keys on this page is the key reference: see <a href="keys.html">Keys</a>.'; ru = 'Список действий и их клавиш на этой странице - это справочник клавиш: см. <a href="keys.html">Клавиши</a>.'; uk = 'Список дій і їхніх клавіш на цій сторінці - це довідник клавіш: див. <a href="keys.html">Клавіші</a>.'; de = 'Die Liste der Aktionen und ihrer Tasten auf dieser Seite ist die Tastenreferenz: siehe <a href="keys.html">Tasten</a>.'; fr = 'La liste des actions et de leurs touches sur cette page est la référence des touches : voir <a href="keys.html">Touches</a>.' }
    queues   = @{ en = 'Each queue you add gets a group of its own here: its fixed rule for name clashes (none by default) and whether it is held (off by default).'; ru = 'Каждая добавленная очередь получает здесь свою группу: постоянное правило при совпадении имён (по умолчанию нет) и пауза очереди (по умолчанию выключена).'; uk = 'Кожна додана черга отримує тут свою групу: постійне правило за збігу імен (типово немає) і пауза черги (типово вимкнена).'; de = 'Jede hinzugefügte Warteschlange erhält hier eine eigene Gruppe: ihre feste Regel bei Namensgleichheit (standardmäßig keine) und ob sie angehalten ist (standardmäßig aus).'; fr = 'Chaque file ajoutée a ici son propre groupe : sa règle fixe en cas de noms identiques (aucune par défaut) et sa mise en pause (désactivée par défaut).' }
    programs = @{ en = 'Each program Commander finds gets a group of its own here: the copy it starts, a switch to show or hide its functions and, where the program has them, a button for its own settings.'; ru = 'Каждая найденная программа получает здесь свою группу: копия, которую запускает Commander, переключатель показа её функций и, если они есть у программы, кнопка её собственных настроек.'; uk = 'Кожна знайдена програма отримує тут свою групу: копія, яку запускає Commander, перемикач показу її функцій і, якщо вони є в програми, кнопка її власних налаштувань.'; de = 'Jedes gefundene Programm erhält hier eine eigene Gruppe: die Kopie, die Commander startet, ein Schalter zum Zeigen oder Ausblenden seiner Funktionen und, wo das Programm sie hat, eine Schaltfläche für seine eigenen Einstellungen.'; fr = 'Chaque programme trouvé a ici son propre groupe : la copie que Commander lance, une case pour afficher ou masquer ses fonctions et, si le programme en a, un bouton pour ses propres paramètres.' }
    columnViews = @{ en = 'One switch for each of the 14 built-in column views shows or hides it in the column menu; Folder sizes and dates, and Photo date taken and size, are on at first. The list below them edits the columns of a view and resets its widths and sorting.'; ru = 'Для каждого из 14 встроенных наборов столбцов есть переключатель, который показывает его в меню столбцов или скрывает; «Размеры папок и даты» и «Дата съемки и размер фото» включены сразу. В списке под ними правят столбцы набора и сбрасывают его ширину и сортировку.'; uk = 'Для кожного з 14 вбудованих наборів стовпців є перемикач, який показує його в меню стовпців або ховає; «Розміри тек і дати» та «Дата зйомки й розмір фото» увімкнені одразу. У списку під ними редагують стовпці набору та скидають його ширину й сортування.'; de = 'Für jede der 14 eingebauten Spaltenansichten gibt es einen Schalter, der sie im Spaltenmenü zeigt oder ausblendet; „Ordnergrößen und Datum“ sowie „Aufnahmedatum und Fotogröße“ sind von Anfang an an. In der Liste darunter bearbeiten Sie die Spalten einer Ansicht und setzen ihre Breiten und Sortierung zurück.'; fr = 'Chacune des 14 vues de colonnes intégrées a une case qui l''affiche ou la masque dans le menu des colonnes ; « Tailles de dossiers et dates » et « Date de prise de vue et taille » sont cochées au départ. La liste en dessous modifie les colonnes d''une vue et réinitialise ses largeurs et son tri.' }
    addonList = @{ en = 'Below these rows the page lists the add-ons: switch each on or off, set its time limit, from 1 to 300 seconds (15 by default), or remove an add-on you installed. See <a href="add-ons.html">Write an add-on</a>.'; ru = 'Под этими строками - список дополнений: включите или выключите каждое, задайте лимит времени от 1 до 300 секунд (по умолчанию 15) или удалите установленное вами. См. <a href="add-ons.html">«Написать дополнение»</a>.'; uk = 'Під цими рядками - список доповнень: увімкніть або вимкніть кожне, задайте ліміт часу від 1 до 300 секунд (типово 15) або видаліть установлене вами. Див. <a href="add-ons.html">«Написати доповнення»</a>.'; de = 'Unter diesen Zeilen stehen die Erweiterungen: jede ein- oder ausschalten, ihr Zeitlimit von 1 bis 300 Sekunden festlegen (standardmäßig 15) oder eine selbst installierte entfernen. Siehe <a href="add-ons.html">Eine Erweiterung schreiben</a>.'; fr = 'Sous ces lignes, la page liste les extensions : activez ou désactivez chacune, fixez son délai de 1 à 300 secondes (15 par défaut) ou supprimez celle que vous avez installée. Voir <a href="add-ons.html">Écrire une extension</a>.' }
    scheme   = @{ en = 'as the colour scheme has it'; ru = 'как в цветовой схеме'; uk = 'як у колірній схемі'; de = 'wie im Farbschema'; fr = 'comme dans le jeu de couleurs' }
    sevenzip = @{ en = 'the copy found on this PC'; ru = 'копия, найденная на этом ПК'; uk = 'копія, знайдена на цьому ПК'; de = 'die auf diesem PC gefundene Kopie'; fr = 'la copie trouvée sur ce PC' }
    hotlist  = @{ en = 'the folders you add'; ru = 'добавленные вами папки'; uk = 'додані вами теки'; de = 'die Ordner, die Sie hinzufügen'; fr = 'les dossiers que vous ajoutez' }
    bars     = @{ en = 'starter bars and buttons you add'; ru = 'стартовые панели и добавленные кнопки'; uk = 'стартові панелі та додані кнопки'; de = 'Startleisten und hinzugefügte Schaltflächen'; fr = 'barres de départ et boutons ajoutés' }
    localapp = @{ en = 'the Commander thumbnails folder in local app data'; ru = 'папка миниатюр Commander в локальных данных приложений'; uk = 'тека мініатюр Commander у локальних даних програм'; de = 'der Ordner für Miniaturansichten in den lokalen Anwendungsdaten'; fr = 'le dossier de miniatures de Commander dans les données locales' }
    signedOut = @{ en = 'not signed in'; ru = 'вход не выполнен'; uk = 'вхід не виконано'; de = 'nicht angemeldet'; fr = 'non connecté' }
}

# A default the sources compute at run time: the source expression (a -like pattern), and the phrase shown for it.
$computed = @{
    'If(BaseScheme(context)?.CursorFrame = True, "frame", "bar")' = 'scheme'
    'ColourOf(BaseScheme(context), "*")'                           = 'scheme'
    'HotlistText(context.Window.Invoke())'                         = 'hotlist'
    'BarsFingerprint(context.Window.Invoke())'                     = 'bars'
    'sevenZipCopy.Path'                                            = 'sevenzip'
    'DefaultCacheFolder()'                                         = 'localapp'
    'AccountStatus()'                                              = 'signedOut'
}
# A default the sources name through a function of a word list: the expression and the word it gives.
$wordOf = @{
    'ClashPlanner.WayWord(ClashWay.AtEnd)'          = 'end'
    'ClashPlanner.ConflictWord(ClashDecision.Skip)' = 'keep'
}

# Rows built in a loop over what this PC has: the start of their id, and the sentence that stands for them.
$rowsOfThisPc = @{}

# ---- Words of the program ------------------------------------------------------------
$literal = '"(?:[^"]|"")*"'
$list = "\{((?:\s*$literal\s*,?|\s*'[^\n]*|\s*_\s*)*)\s*\}"
# A word the source builds as ".." & ChrW(n) & ".." (typographic quotes) becomes one literal, so that the
# table readers below see it; without this the whole entry is skipped as if it were not there.
$piece = "(?:ChrW\(\d+\)|$literal)"
function Join-Literals([string]$text) {
    $text = $text -replace "(?m)^\s*'.*$", ''
    return [regex]::Replace($text, "$piece(?:\s*&\s*(?:_\s+)?$piece)*", [System.Text.RegularExpressions.MatchEvaluator] {
            param($chain)
            $parts = [regex]::Matches($chain.Value, $piece) | ForEach-Object {
                if ($_.Value -match '^ChrW\((\d+)\)$') { ([string][char][int]$Matches[1]).Replace('"', '""') }
                else { $_.Value.Substring(1, $_.Value.Length - 2) }
            }
            return '"' + (-join $parts) + '"'
        })
}
function Get-Strings([string]$body) {
    $body = $body -replace "(?m)^\s*'.*$", ''
    return , @([regex]::Matches($body, $literal) | ForEach-Object { $_.Value.Substring(1, $_.Value.Length - 2).Replace('""', '"') })
}
$texts = [System.Collections.Generic.Dictionary[string, object]]::new([StringComparer]::Ordinal)
foreach ($file in 'CommanderText.vb', 'PanelTexts.vb') {
    $t = Join-Literals (Read-Source $file)
    $m = [regex]::Match($t, "\bKeys\s+As\s+String\(\)\s*=\s*$list")
    if (-not $m.Success) { Stop-Unverified "$file has no array Keys" }
    $keys = Get-Strings $m.Groups[1].Value
    $tables = @{}
    foreach ($m in [regex]::Matches($t, "\{\s*""(en|ru|uk|de|fr)""\s*,\s*$list\s*\}")) {
        $values = Get-Strings $m.Groups[2].Value
        if ($values.Count -eq $keys.Count) { $tables[$m.Groups[1].Value] = $values }
    }
    foreach ($lang in $order) { if (-not $tables.ContainsKey($lang)) { Stop-Unverified "$file has no table of $($keys.Count) texts for $lang" } }
    for ($i = 0; $i -lt $keys.Count; $i++) {
        if (-not $texts.ContainsKey($keys[$i])) { $texts[$keys[$i]] = @(foreach ($lang in $order) { $tables[$lang][$i] }) }
    }
}
$textFiles = Get-FileDoListing -Path $source -Name '*Texts.vb' | ForEach-Object { [IO.FileInfo]$_ } | Sort-Object Name
foreach ($f in $textFiles) {
    foreach ($m in [regex]::Matches((Join-Literals ([IO.File]::ReadAllText($f.FullName))), "\{\s*""([^""]+)""\s*,\s*$list\s*\}")) {
        $values = Get-Strings $m.Groups[2].Value
        if ($values.Count -eq $order.Count -and -not $texts.ContainsKey($m.Groups[1].Value)) { $texts[$m.Groups[1].Value] = $values }
    }
}
function Get-Text([string]$key, [string]$where) {
    if (-not $texts.ContainsKey($key)) { Stop-Defect "$where names the text '$key', which no filedo_commander\*Texts.vb holds" }
    return , $texts[$key]
}
function Get-Fixed([string]$s) { return , @(foreach ($lang in $order) { $s }) }
function Get-Words([string]$name) { return , @(foreach ($lang in $order) { $words[$name][$lang] }) }

# ---- Constants, arrays and helpers of the sources -------------------------------------
$all = @{}
foreach ($f in @(Get-FileDoListing -Path $source -Name '*.vb' | ForEach-Object { [IO.FileInfo]$_ })) { $all[$f.Name] = [IO.File]::ReadAllText($f.FullName) }
$sharedPrefs = Join-Path $root 'filedo_wpf\SharedPrefs.vb'
if (-not (Test-FileDoPath -Path $sharedPrefs)) { Stop-Unverified 'filedo_wpf\SharedPrefs.vb is missing' }
$all['SharedPrefs.vb'] = [IO.File]::ReadAllText($sharedPrefs)
$consts = @{}
$arrays = @{}
foreach ($text in $all.Values) {
    foreach ($m in [regex]::Matches($text, '(?m)\bConst\s+(\w+)\s+As\s+\w+\s*=\s*("[^"]*"|-?[\d.]+|True|False)\s*$')) { $consts[$m.Groups[1].Value] = $m.Groups[2].Value.Trim('"') }
    foreach ($m in [regex]::Matches($text, '\bReadOnly\s+(\w+)\s+As\s+(?:Integer|Double|String)\(\)\s*=\s*\{([^}]*)\}')) {
        $arrays[$m.Groups[1].Value] = @($m.Groups[2].Value -split ',' | ForEach-Object { $_.Trim().Trim('"') } | Where-Object { $_ -ne '' })
    }
}

# ---- A small reader of VB expressions -------------------------------------------------
# Index of the quote that ends the string starting at $at ("" inside is a quote); the end of $s when none does.
function Skip-String([string]$s, [int]$at) {
    $j = $at + 1
    while ($j -lt $s.Length) {
        if ($s[$j] -eq '"') { if ($j + 1 -lt $s.Length -and $s[$j + 1] -eq '"') { $j += 2; continue }; return $j }
        $j++
    }
    return $s.Length
}# Index of the bracket that closes the one at $open; strings are skipped.
function Find-Close([string]$s, [int]$open) {
    $depth = 0
    for ($i = $open; $i -lt $s.Length; $i++) {
        $c = $s[$i]
        if ($c -eq '"') { $i = Skip-String $s $i; continue }
        if ($c -eq '(' -or $c -eq '{') { $depth++ }
        elseif ($c -eq ')' -or $c -eq '}') { $depth--; if ($depth -eq 0) { return $i } }
    }
    return -1
}
function Split-Args([string]$s) {
    $out = [System.Collections.Generic.List[string]]::new()
    $depth = 0; $start = 0
    for ($i = 0; $i -lt $s.Length; $i++) {
        $c = $s[$i]
        if ($c -eq '"') { $i = Skip-String $s $i; continue }
        if ($c -eq '(' -or $c -eq '{') { $depth++ } elseif ($c -eq ')' -or $c -eq '}') { $depth-- }
        elseif ($c -eq ',' -and $depth -eq 0) { $out.Add($s.Substring($start, $i - $start).Trim()); $start = $i + 1 }
    }
    if ($s.Trim().Length) { $out.Add($s.Substring($start).Trim()) }
    return , $out
}
# "a" & "b" -> "ab"; "a.b".Replace("."c, "-"c) -> "a-b".
function Join-Literals([string]$s) {
    do {
        $before = $s
        $s = [regex]::Replace($s, '"([^"]*)"\.Replace\("(.)"c,\s*"(.)"c\)', { param($m) '"' + $m.Groups[1].Value.Replace($m.Groups[2].Value, $m.Groups[3].Value) + '"' })
        $s = [regex]::Replace($s, '"([^"]*)"\s*&\s*"([^"]*)"', { param($m) '"' + $m.Groups[1].Value + $m.Groups[2].Value + '"' })
    } while ($s -ne $before)
    return $s
}
# Put the call's arguments in place of the helper's parameters.
function Expand-Helper($helper, $callArgs, [string]$where) {
    $body = $helper.Body
    $map = @{}
    for ($i = 0; $i -lt $helper.Params.Count; $i++) {
        $p = $helper.Params[$i]
        if ($p.Rest) { $map[$p.Name] = ($callArgs | Select-Object -Skip $i) -join ', '; break }
        if ($i -lt $callArgs.Count) { $map[$p.Name] = $callArgs[$i] }
        elseif ($p.Default) { $map[$p.Name] = $p.Default }
        else { Stop-Defect "$where calls $($helper.Class) with too few arguments" }
    }
    foreach ($m in [regex]::Matches($body, '(?m)^\s*Dim\s+(\w+)\s*=\s*(.+?)\s*$')) {
        $value = $m.Groups[2].Value
        # Outside the quotes only: a parameter called path must not change the literal "defender-path-".
        foreach ($k in @($map.Keys)) {
            $value = [regex]::Replace($value, "$literal|(?<![\w.""])$k\b", { param($f) if ($f.Value[0] -eq '"') { $f.Value } else { $map[$k] } })
        }
        $map[$m.Groups[1].Value] = $value
    }
    $body = [regex]::Replace($body, '(?m)^\s*Dim\s+\w+\s*=.*$', '')
    $body = $body -replace '(?m)^\s*Return\s+', ''
    $names = @($map.Keys | Where-Object { $_ } | Sort-Object Length -Descending)
    if ($names.Count) {
        $pattern = '(?<![\w."])(' + (($names | ForEach-Object { [regex]::Escape($_) }) -join '|') + ')\b(?!")'
        $out = [Text.StringBuilder]::new()
        $i = 0
        $guard = 0
        while ($i -lt $body.Length) {
            if (++$guard -gt 100000) { throw "stuck at $i [$($body[$i])] in: $body" }
            if ($body[$i] -eq '"') {
                $j = [Math]::Min((Skip-String $body $i), $body.Length - 1)
                [void]$out.Append($body.Substring($i, $j - $i + 1)); $i = $j + 1; continue
            }
            $m = [regex]::Match($body.Substring($i), "^$pattern")
            if ($m.Success -and ($i -eq 0 -or $body[$i - 1] -notmatch '[\w.]')) { [void]$out.Append($map[$m.Groups[1].Value]); $i += $m.Length; continue }
            [void]$out.Append($body[$i]); $i++
        }
        $body = $out.ToString()
    }
    return (Join-Literals $body.Trim())
}

# A text expression: CommanderText.T("k"), T("k"), ActionTexts.ActionName("x"), Format("k", "word"), "".
function Get-TextOf([string]$expr, [string]$where) {
    $expr = (Join-Literals $expr).Trim()
    if ($expr -eq '""') { return $null }
    $m = [regex]::Match($expr, '^(?:CommanderText\.)?T\("([^"]+)"\)$')
    if ($m.Success) { return , (Get-Text $m.Groups[1].Value $where) }
    $m = [regex]::Match($expr, '^(?:ExternalControlTexts|PersonalTexts)\.T\("([^"]+)",\s*[\w.]+(?:\(\))?\)$')
    if ($m.Success) { return , (Get-Text $m.Groups[1].Value $where) }
    $m = [regex]::Match($expr, '^ActionTexts\.ActionName\("([^"]+)"\)$')
    if ($m.Success) { return , (Get-Text "act.$($m.Groups[1].Value)" $where) }
    $m = [regex]::Match($expr, '^Format\("([^"]+)",\s*"([^"]*)"\)$')
    if ($m.Success) {
        $word = $m.Groups[2].Value
        return , @(Get-Text $m.Groups[1].Value $where | ForEach-Object { $_.Replace('{0}', $word) })
    }
    Stop-Defect "$where has the caption '$expr', which packaging\write-site-settings.ps1 cannot read"
}

function Format-Number([string]$n) {
    $d = [double]::Parse($n, [Globalization.CultureInfo]::InvariantCulture)
    return $d.ToString('0.###', [Globalization.CultureInfo]::InvariantCulture)
}

# The value an expression names: a literal, a constant, a word of $wordOf, or $null.
function Get-Value([string]$expr) {
    $expr = $expr.Trim()
    $m = [regex]::Match($expr, '^PanelOptions\.Number\((.+)\)$')
    if ($m.Success) { $v = Get-Value $m.Groups[1].Value; return $(if ($null -eq $v) { $null } else { Format-Number $v }) }
    if ($expr -match '^"(.*)"$') { return $Matches[1] }
    if ($expr -match '^(-?[\d.]+)D$') { return (Format-Number $Matches[1]) }
    if ($expr -match '^(True|False|-?[\d.]+)$') { return $expr }
    if ($wordOf.ContainsKey($expr)) { return $wordOf[$expr] }
    $name = ($expr -split '\.')[-1]
    if ($expr -match '^[\w.]+$' -and $consts.ContainsKey($name)) { return $consts[$name] }
    return $null
}

# Inline a call of a local function with no arguments (RuleChoices()) so its words are visible.
function Expand-Calls([string]$text, [string]$class) {
    foreach ($m in [regex]::Matches($text, '\b(\w+)\(\)')) {
        $key = "$class.$($m.Groups[1].Value)"
        if ($helpers.ContainsKey($key) -and $helpers[$key].Params.Count -eq 0) { $text = $text.Replace($m.Value, $helpers[$key].Body) }
    }
    return $text
}

# Shared functions of the SettingsPage* classes: Class.Name -> parameters and body.
$helpers = @{}
foreach ($name in @($all.Keys | Where-Object { $_ -like 'SettingsPage*.vb' })) {
    $text = $all[$name]
    $class = [regex]::Match($text, 'Class\s+(\w+)').Groups[1].Value
    foreach ($m in [regex]::Matches($text, '(?ms)^    (?:(?:Public|Private|Friend)\s+)?Shared Function (\w+)\((.*?)\) As ([\w.()]+)\s*\r?\n(.*?)^    End Function')) {
        $params = [System.Collections.Generic.List[object]]::new()
        foreach ($p in (Split-Args $m.Groups[2].Value)) {
            $pm = [regex]::Match($p.Trim(), '^(Optional\s+)?(ParamArray\s+)?(\w+)\s+As\s+(?:[^=]+?)(?:\s*=\s*(.+))?$')
            $params.Add([pscustomobject]@{ Name = $pm.Groups[3].Value; Rest = $pm.Groups[2].Success; Default = $pm.Groups[4].Value })
        }
        # The class at column 0: a nested type (a list's row class) is not where the page's functions live.
        $class = ([regex]::Matches($text.Substring(0, $m.Index), '(?m)^(?:\w+ )*Class\s+(\w+)') | Select-Object -Last 1).Groups[1].Value
        $helpers["$class.$($m.Groups[1].Value)"] = [pscustomobject]@{ Class = $class; Params = $params; Body = $m.Groups[4].Value; Returns = $m.Groups[3].Value; File = $name }
    }
}

# ---- The About page's model ----------------------------------------------------------
# SettingsPageAbout.Build takes its captions and link rows from BuildModel (a KitAboutModel). They are
# written out in Build's body, so that Read-Rows sees rows like those of any other page. A form this does
# not handle stays in the body and is a defect, never a silent gap.
function Get-Members([string]$text, [int]$open) {
    $members = @{}
    $close = Find-Close $text $open
    if ($close -lt 0) { return $members }
    foreach ($a in (Split-Args $text.Substring($open + 1, $close - $open - 1))) {
        if ($a -match '(?s)^\.(\w+)\s*=\s*(.+)$') { $members[$Matches[1]] = $Matches[2] }
    }
    return $members
}
# The items of a "{ a, b }" initializer.
function Get-Items([string]$list, [string]$where) {
    if ($list -notmatch '(?s)^\{.*\}$') { Stop-Defect "$where has '$list' where packaging\write-site-settings.ps1 expects a list" }
    return , (Split-Args $list.Substring(1, $list.Length - 2))
}
# New KitAboutLink(label, address, id) [With {..}]
function Read-Link([string]$expr, [string]$where) {
    $m = [regex]::Match($expr, '^New KitAboutLink\(')
    $close = if ($m.Success) { Find-Close $expr ($m.Length - 1) } else { -1 }
    $linkArgs = if ($close -ge 0) { Split-Args $expr.Substring($m.Length, $close - $m.Length) }
    if ($close -lt 0 -or $linkArgs.Count -ne 3) { Stop-Defect "$where has the link '$expr', which packaging\write-site-settings.ps1 cannot read" }
    $with = [regex]::Match($expr.Substring($close + 1), '^\s*With\s*\{')
    $extra = if ($with.Success) { Get-Members $expr ($close + $with.Length) } else { @{} }
    $note = if ($extra.ContainsKey('Description')) { $extra['Description'] } else { 'Nothing' }
    $anchor = if ($extra.ContainsKey('HelpAnchor')) { $extra['HelpAnchor'] } else { $linkArgs[2] }
    return @{ Label = $linkArgs[0]; Id = $linkArgs[2]; HelpAnchor = $anchor; Call = "LinkRow($($linkArgs[2]), $($linkArgs[0]), $($linkArgs[1]), $note)" }
}
function Expand-Model([string]$body, [string]$class, [string]$where) {
    if ($body -notmatch '\bDim\s+model\s*=\s*BuildModel\(context\)') { return $body }
    if (-not $helpers.ContainsKey("$class.BuildModel")) { Stop-Defect "$where calls BuildModel, which $class does not declare" }
    $made = $helpers["$class.BuildModel"].Body -replace "(?m)^\s*'.*$", ''
    $m = [regex]::Match($made, 'New KitAboutModel With\s*\{')
    if (-not $m.Success) { Stop-Defect "$where builds no KitAboutModel in BuildModel" }
    $model = Get-Members $made ($m.Index + $m.Length - 1)
    foreach ($need in 'Labels', 'WebsiteLink', 'HelpLinks', 'Links', 'Companions') {
        if (-not $model.ContainsKey($need)) { Stop-Defect "$where has no $need in BuildModel" }
    }
    $maps = @{
        model    = $model
        labels   = Get-Members $model['Labels'] $model['Labels'].IndexOf('{')
        helpLink = Read-Link (Get-Items $model['HelpLinks'] $where)[0] $where
    }
    $body = [regex]::Replace($body, '(?<![\w.])(model|labels|helpLink)\.(\w+)\b(?!\()', {
            param($f)
            $v = $maps[$f.Groups[1].Value][$f.Groups[2].Value]
            if ($v -and $v -match '^(CommanderText\.T\("[^"]*"\)|"[^"]*"|\w+)$') { $v } else { $f.Value }
        })
    $body = $body.Replace('LinkRow(model.WebsiteLink)', (Read-Link $model['WebsiteLink'] $where).Call)
    $companions = @(foreach ($item in (Get-Items $model['Companions'] $where)) { (Read-Link $item $where).Call }) -join ", "
    $body = [regex]::Replace($body, 'model\.Companions\.Select\(Function\(c\)\s*DirectCast\(LinkRow\(c\),\s*SettingBase\)\)\.ToArray\(\)', { "{ $companions }" })
    # The rows gathered before their group is named: they move into the group's .Rows.
    $list = [regex]::Match($body, 'Dim\s+linkRows\s+As\s+New\s+List\(Of SettingBase\)\s+From\s*\{')
    if ($list.Success) {
        $open = $list.Index + $list.Length - 1
        $close = Find-Close $body $open
        if ($close -lt 0) { Stop-Defect "$where has an unbalanced bracket" }
        $rows = $body.Substring($open + 1, $close - $open - 1).TrimEnd()
        $body = $body.Remove($list.Index, $close - $list.Index + 1)
        $loop = 'For Each link In model\.Links\s+linkRows\.Add\(LinkRow\(link\)\)\s+Next'
        if ($body -match $loop) {
            foreach ($item in (Get-Items $model['Links'] $where)) { $rows += ",`n" + (Read-Link $item $where).Call }
            $body = $body -replace $loop, ''
        }
        $body = $body.Replace('linkRows.ToArray()', "{ $rows }")
    }
    if ($body -match '\blinkRows\b|\bmodel\.(Links|Companions|WebsiteLink)\b') { Stop-Defect "$where adds rows from BuildModel in a form packaging\write-site-settings.ps1 cannot read" }
    return $body
}

# The default of a row in the words of each language.
function Get-Default([string]$kind, [string]$block, [string]$class, [string]$where) {
    if ($kind -in 'Action', 'Link', 'Info', 'KeyTester') {
        return , (Get-Words $(switch ($kind) { 'Action' { 'button' } 'Link' { 'link' } 'Info' { 'info' } 'KeyTester' { 'tester' } }))
    }
    $m = [regex]::Match($block, '(?m)\.DefaultValue\s*=\s*Function\(\)\s*(.+?),?\s*$')
    if (-not $m.Success) { Stop-Defect "$where has no default" }
    $expr = $m.Groups[1].Value.Trim()
    foreach ($k in $computed.Keys) { if ($expr -like $k) { return , (Get-Words $computed[$k]) } }
    # A list of words shown joined: the words of the ReadOnly array it names.
    $m = [regex]::Match($expr, '^String\.Join\(" ",\s*(?:\w+\.)?(\w+)\)$')
    if ($m.Success -and $arrays.ContainsKey($m.Groups[1].Value)) { return , (Get-Fixed ($arrays[$m.Groups[1].Value] -join ' ')) }
    if ($expr -match '(^|\.)DefaultSchemeId$') {
        $id = $consts['DefaultSchemeId']
        $file = Join-Path $source "schemes\$id.json"
        if (-not (Test-FileDoPath -Path $file)) { Stop-Unverified "filedo_commander\schemes\$id.json is missing" }
        return , (Get-Fixed (Get-Content -LiteralPath $file -Raw | ConvertFrom-Json).name)
    }
    $value = Get-Value $expr
    if ($null -eq $value) { Stop-Defect "$where has the default '$expr': add it to `$computed or `$wordOf in packaging\write-site-settings.ps1" }
    if ($kind -eq 'Bool' -or ($kind -eq 'CustomValue' -and $value -in 'True', 'False')) {
        if ($value -notin 'True', 'False') { Stop-Defect "$where is on / off with the default '$expr'" }
        return , (Get-Words $(if ($value -eq 'True') { 'on' } else { 'off' }))
    }
    if ($kind -eq 'Number') {
        $low = Get-Value ([regex]::Match($block, '\.(?:Minimum|Min)\s*=\s*([\w.]+)').Groups[1].Value)
        $high = Get-Value ([regex]::Match($block, '\.(?:Maximum|Max)\s*=\s*([\w.]+)').Groups[1].Value)
        if ($null -eq $low -or $null -eq $high) { Stop-Defect "$where is a number with no readable range" }
        return , @(foreach ($lang in $order) { "$value (" + [string]::Format($words.range[$lang], $low, $high) + ')' })
    }
    if ($value -eq '' -and $kind -in 'Text', 'Path') { return , (Get-Words 'empty') }
    if ($kind -in 'Text', 'Path' -and $block -notmatch '(?m)\.Choices\s*=') { return , (Get-Fixed $value) }
    $choices = [regex]::Match($block, '(?s)\.Choices\s*=\s*(.*?)(?=\r?\n\s*\.\w+\s*=)').Groups[1].Value
    $choices = Join-Literals (Expand-Calls $choices $class)
    $m = [regex]::Match($choices, "New ChoiceItem\(""$([regex]::Escape($value))"",\s*((?:CommanderText\.)?T\(""[^""]+""\)|(?:ExternalControlTexts|PersonalTexts)\.T\(""[^""]+"",\s*[\w.]+(?:\(\))?\)|ActionTexts\.ActionName\(""[^""]+""\))\)")
    if ($m.Success) { return , (Get-TextOf $m.Groups[1].Value $where) }
    foreach ($m in [regex]::Matches($choices, 'New ChoiceItem\("([^"]+)",\s*"([^"]+)"\)')) {
        if ($m.Groups[1].Value -ceq $value) { return , (Get-Fixed $m.Groups[2].Value) }
    }
    $m = [regex]::Match($choices, '\bItems\("([^"]+)"')
    if ($m.Success) { return , (Get-Text ($m.Groups[1].Value + $value) $where) }
    $m = [regex]::Match($choices, '\b(?:Mono)?FontChoices\("([^"]+)"\)')
    if ($m.Success -and $value -eq '') { return , (Get-Text $m.Groups[1].Value $where) }
    $m = [regex]::Match($choices, 'CommanderText\.T\("([^"]+\.)"\s*&')
    if ($m.Success) { return , (Get-Text ($m.Groups[1].Value + $value) $where) }
    if ($choices -match '\bLanguageNames\(i\)') {
        $i = [array]::IndexOf($arrays['Languages'], $value)
        if ($i -lt 0) { Stop-Defect "$where has the language '$value', which SharedPrefs.Languages does not list" }
        return , (Get-Fixed $arrays['LanguageNames'][$i])
    }
    if ($choices -match 'New ChoiceItem\(PanelOptions\.Number\(n\)') {
        $array = [regex]::Matches($choices, '\b(\w+)\b') | ForEach-Object { $_.Groups[1].Value } | Where-Object { $arrays.ContainsKey($_) } | Select-Object -First 1
        if (-not $array) { Stop-Defect "$where offers numbers from a list packaging\write-site-settings.ps1 cannot read" }
        $values = ($arrays[$array] | ForEach-Object { Format-Number $_ }) -join ', '
        return , @(foreach ($lang in $order) { "$value (" + [string]::Format($words.offered[$lang], $values) + ')' })
    }
    Stop-Defect "$where has the choice '$value' and no word packaging\write-site-settings.ps1 can find for it"
}

function Get-Description([string]$block, [string]$where) {
    $m = [regex]::Match($block, '(?m)\.Description\s*=\s*(.+?),?\s*$')
    # A formatted hint holds a value of this PC (a count, a version): the page shows none.
    if (-not $m.Success -or $m.Groups[1].Value -match '^(String\.)?Format\(') { return $null }
    $t = [regex]::Match((Join-Literals $m.Groups[1].Value), '(?:CommanderText\.)?\bT\("([^"]+)"\)|(?:ExternalControlTexts|PersonalTexts)\.T\("([^"]+)",\s*[\w.]+(?:\(\))?\)')
    if (-not $t.Success) { return $null }
    $key = if ($t.Groups[1].Success) { $t.Groups[1].Value } else { $t.Groups[2].Value }
    return , (Get-Text $key $where)
}

# ---- Pages, groups, rows -------------------------------------------------------------
$windowText = Read-Source 'SettingsWindow.vb'
$m1 = [regex]::Match($windowText, "\bM1Order\s+As\s+String\(\)\s*=\s*$list")
if (-not $m1.Success) { Stop-Unverified 'SettingsWindow.vb has no M1Order' }
$rail = @((Get-Strings $m1.Groups[1].Value) | ForEach-Object { $_.Substring($_.IndexOf('|') + 1) })
$builders = @{}
# The page id is a literal or the builder class's own PageId constant.
foreach ($m in [regex]::Matches($windowText, 'New SettingsPageEntry\((?:"([^"]+)"|(\w+)\.PageId),\s*"[^"]*",\s*AddressOf (\w+)\.(\w+)')) {
    $id = $m.Groups[1].Value
    if (-not $id) {
        $cls = $m.Groups[2].Value
        $owner = $all.Values | Where-Object { $_ -match "\bClass\s+$cls\b" } | Select-Object -First 1
        $id = [regex]::Match([string]$owner, '(?m)\bConst\s+PageId\s+As\s+String\s*=\s*"([^"]+)"').Groups[1].Value
        if (-not $id) { Stop-Defect "SettingsWindow.vb names $cls.PageId, which the class does not declare" }
    }
    $builders[$id] = "$($m.Groups[3].Value).$($m.Groups[4].Value)"
}

function Add-Row($group, [string]$kind, [string]$id, [string]$captionExpr, [string]$block, [string]$class, [string]$where) {
    $caption = Get-TextOf $captionExpr "$where row $id"
    if ($null -eq $caption) { return }
    $group.Rows.Add([pscustomobject]@{
        Id = $id; Name = $caption; Hint = (Get-Description $block "$where row $id"); Default = (Get-Default $kind $block $class "$where row $id")
    })
}

$rowPattern = 'New (\w+?)Setting(?:\(Of \w+\))?\('
function Read-Rows([string]$body, [string]$class, $page, [string]$where) {
    $i = 0
    while ($i -lt $body.Length) {
        $rest = $body.Substring($i)
        $m = [regex]::Match($rest, "New SettingGroup\(|(?<![\w.])Group\(|$rowPattern|(?<![\w])(?:(SettingsPage\w+)\.)?(\w+)\(")
        if (-not $m.Success) { break }
        $at = $i + $m.Index
        $open = $at + $m.Length - 1
        $close = Find-Close $body $open
        if ($close -lt 0) { Stop-Defect "$where has an unbalanced bracket" }
        $callArgs = Split-Args $body.Substring($open + 1, $close - $open - 1)
        if ($m.Value -match '^(New SettingGroup|Group)\($') {
            $caption = if ($callArgs.Count -gt 1) { $callArgs[1] } else { '""' }
            # A literal is a text key (they are dotted) or a product name shown as it is.
            $title = if ($caption -match '^"([^".]+)"$') { Get-Fixed $Matches[1] }
                     elseif ($caption -match '^"([^"]+)"$') { Get-Text $Matches[1] "$where group $($callArgs[0])" }
                     else { Get-TextOf $caption "$where group $($callArgs[0])" }
            $page.Groups.Add([pscustomobject]@{ Name = $title; Rows = [System.Collections.Generic.List[object]]::new() })
            $i = $open + 1 + $(if ($callArgs.Count) { $body.Substring($open + 1).IndexOf($callArgs[0]) + $callArgs[0].Length } else { 0 })
            continue
        }
        if ($m.Groups[1].Success) {
            $kind = $m.Groups[1].Value
            $end = $close
            $with = [regex]::Match($body.Substring($close + 1), '^\s*With\s*\{')
            if ($with.Success) { $end = Find-Close $body ($close + $with.Length) }
            $id = if ($callArgs[0] -match '^"([^"]+)"$') { $Matches[1] }
                  elseif ($callArgs[0] -match '^[\w.]+$' -and $consts.ContainsKey(($callArgs[0] -split '\.')[-1])) { $consts[($callArgs[0] -split '\.')[-1]] }
                  else { $null }
            $ofThisPc = if ($null -eq $id) { $rowsOfThisPc.Keys | Where-Object { $callArgs[0].StartsWith("`"$_`" &") } | Select-Object -First 1 }
            if ($ofThisPc) {
                $page.Notes.Add($rowsOfThisPc[$ofThisPc])
                $i = $end + 1
                continue
            }
            if ($null -eq $id) { Stop-Defect "$where builds a row with the id $($callArgs[0])" }
            if (-not $page.Groups.Count) { Stop-Defect "$where has the row $id outside a group" }
            Add-Row $page.Groups[-1] $kind $id $callArgs[1] $body.Substring($close + 1, $end - $close) $class $where
            $i = $end + 1
            continue
        }
        $owner = if ($m.Groups[2].Success) { $m.Groups[2].Value } else { $class }
        $name = $m.Groups[3].Value
        $key = "$owner.$name"
        if ($name -eq 'Hinted') {
            $inner = [pscustomobject]@{ Groups = [System.Collections.Generic.List[object]]::new() }
            $inner.Groups.Add([pscustomobject]@{ Name = $null; Rows = [System.Collections.Generic.List[object]]::new() })
            Read-Rows $callArgs[0] $class $inner $where
            $row = $inner.Groups[0].Rows[0]
            $row.Hint = Get-Text $callArgs[1].Trim('"') "$where row $($row.Id)"
            $page.Groups[-1].Rows.Add($row)
            $i = $close + 1
            continue
        }
        if ($name -in 'QueueGroup', 'ProgramGroup') {
            $page.Notes.Add($(if ($name -eq 'QueueGroup') { 'queues' } else { 'programs' }))
            $i = $close + 1
            continue
        }
        if ($name -eq 'GroupRows') {
            $prefix = $callArgs[1].Trim('"')
            $anchor = 'colours-' + $prefix.TrimEnd('.')
            Add-Row $page.Groups[-1] 'Info' $anchor 'CommanderText.T("row.fileColours.scheme")' '' $class $where
            foreach ($rule in @($arrays['RuleIds'] | Where-Object { $_.StartsWith($prefix) })) {
                Add-Row $page.Groups[-1] 'Bool' ('rule-' + $rule.Replace('.', '-')) "CommanderText.T(`"rule.$rule`")" '.DefaultValue = Function() True' $class $where
            }
            $i = $close + 1
            continue
        }
        if ($helpers.ContainsKey($key) -and $helpers[$key].Returns -match 'Setting|SettingBase|SettingGroup' -and $key -notmatch '\.(Items|Number|FontChoices|MonoFontChoices|BaseScheme|ColourOf|Words)$') {
            $h = $helpers[$key]
            $expanded = Expand-Helper $h $callArgs "$where ($name)"
            # A helper that gathers its rows first and names their group last: the group is read first.
            if ($h.Returns -eq 'SettingGroup') {
                $groups = [regex]::Matches($expanded, 'New SettingGroup\(')
                if ($groups.Count -eq 1 -and [regex]::IsMatch($expanded.Substring(0, $groups[0].Index), $rowPattern)) {
                    $expanded = $expanded.Substring($groups[0].Index) + "`n" + $expanded.Substring(0, $groups[0].Index)
                }
            }
            $before = $page.Groups.Count
            Read-Rows $expanded $h.Class $page "$where ($name)"
            # groups.Insert(0, X(..)): the window shows that group first.
            if ($body.Substring(0, $at) -match '\.Insert\(0,\s*$') {
                for ($n = $before; $n -lt $page.Groups.Count; $n++) {
                    $moved = $page.Groups[$n]; $page.Groups.RemoveAt($n); $page.Groups.Insert($n - $before, $moved)
                }
            }
            $i = $close + 1
            continue
        }
        $i = $open + 1
    }
}

$pages = [System.Collections.Generic.List[object]]::new()
foreach ($pageId in $rail) {
    if (-not $builders.ContainsKey($pageId)) { Stop-Defect "the rail names the page '$pageId', for which SettingsWindow.vb has no SettingsPageEntry this reader can read" }
    $builder = $builders[$pageId]
    if (-not $helpers.ContainsKey($builder)) { Stop-Unverified "the builder $builder of page $pageId is not in filedo_commander\SettingsPage*.vb" }
    $h = $helpers[$builder]
    $body = $h.Body -replace "(?m)^\s*'.*$", ''
    $body = Expand-Model $body $h.Class "page $pageId"
    # A loop over rows the user creates at run time (the user colour rules, FILEDO-1541): no shipped default, so no row here.
    $body = [regex]::Replace($body, '(?s)For Each (\w+) In UserRoles\(context\)\s+rows\.Add\(\w+\(context, \1\)\)\s+Next', '')
    # One switch per built-in column view, named and described at run time (FILEDO-1535): a note stands for them.
    $body = [regex]::Replace($body, '(?s)For Each (\w+) In BuiltInViewIds\s+visibleRows\.Add\(VisibilityRow\(context, \1\)\)\s+Next', '')
    # A loop that adds one row per word of an array (the colour roles).
    foreach ($loop in [regex]::Matches($body, '(?s)For Each (\w+) In (\w+)\s+rows\.Add\((\w+)\(context, \1\)\)\s+Next')) {
        $own = [regex]::Match($all[$h.File], "\bReadOnly\s+$($loop.Groups[2].Value)\s+As\s+String\(\)\s*=\s*$list")
        $items = if ($own.Success) { Get-Strings $own.Groups[1].Value } else { $arrays[$loop.Groups[2].Value] }
        if (-not $items) { Stop-Defect "page $pageId loops over $($loop.Groups[2].Value), which no ReadOnly array holds" }
        $calls = ($items | ForEach-Object { "$($loop.Groups[3].Value)(context, ""$_"")" }) -join "`n"
        $body = $body.Replace($loop.Value, $calls)
    }
    $page = [pscustomobject]@{
        Id = $pageId; Name = (Get-Text "page.$pageId" "page $pageId"); Purpose = (Get-Text "page.$pageId.purpose" "page $pageId")
        Groups = [System.Collections.Generic.List[object]]::new(); Notes = [System.Collections.Generic.List[string]]::new()
    }
    Read-Rows $body $h.Class $page "page $pageId"
    if ($pageId -eq 'keys') { $page.Notes.Add('keysPage') }
    # List pages: the list itself is no setting row.
    if ($pageId -eq 'columns') { $page.Notes.Add('columnViews') }
    if ($pageId -eq 'add-ons') { $page.Notes.Add('addonList') }
    $pages.Add($page)
}
$rowCount = ($pages | ForEach-Object { $_.Groups | ForEach-Object { $_.Rows.Count } } | Measure-Object -Sum).Sum
if ($pages.Count -lt 10 -or $rowCount -lt 50) { Stop-Defect "the reader found only $($pages.Count) pages and $rowCount rows" }

# ---- Render --------------------------------------------------------------------------
function ConvertTo-Html([string]$s) { return $s.Replace('&', '&amp;').Replace('<', '&lt;').Replace('>', '&gt;') }
function Get-Spans($values, [string[]]$langs, [switch]$Raw) {
    return -join @(foreach ($lang in $langs) {
        $site = if ($lang -eq 'uk') { 'ua' } else { $lang }
        $v = $values[[array]::IndexOf($order, $lang)]
        "<span data-l=`"$site`">$(if ($Raw) { $v } else { ConvertTo-Html $v })</span>"
    })
}
function Get-Block([string[]]$langs) {
    $lines = [System.Collections.Generic.List[string]]::new()
    foreach ($p in $pages) {
        $lines.Add("      <section class=`"section`" id=`"$($p.Id)`">")
        $lines.Add("        <h2>$(Get-Spans $p.Name $langs)</h2>")
        $lines.Add("        <p>$(Get-Spans $p.Purpose $langs).</p>")
        foreach ($note in $p.Notes) { $lines.Add("        <p>$(Get-Spans (Get-Words $note) $langs -Raw)</p>") }
        foreach ($g in $p.Groups) {
            if (-not $g.Rows.Count) { continue }
            if ($null -ne $g.Name) { $lines.Add("        <h3>$(Get-Spans $g.Name $langs)</h3>") }
            $lines.Add('        <div class="tablewrap">')
            $lines.Add('          <table class="keytable">')
            $lines.Add("            <thead><tr><th>$(Get-Spans (Get-Words 'setting') $langs)</th><th>$(Get-Spans (Get-Words 'default') $langs)</th></tr></thead>")
            $lines.Add('            <tbody>')
            foreach ($r in $g.Rows) {
                $hint = if ($null -ne $r.Hint) { "<br /><small>$(Get-Spans $r.Hint $langs)</small>" } else { '' }
                $lines.Add("              <tr id=`"$($p.Id)--$($r.Id)`"><td>$(Get-Spans $r.Name $langs)$hint</td><td>$(Get-Spans $r.Default $langs)</td></tr>")
            }
            $lines.Add('            </tbody>')
            $lines.Add('          </table>')
            $lines.Add('        </div>')
        }
        $lines.Add('      </section>')
    }
    return ($lines -join "`n") + "`n"
}

$targets = [ordered]@{
    'docs/commander/settings.html'    = 'en', 'ru', 'uk'
    'docs/de/commander/settings.html' = , 'de'
    'docs/fr/commander/settings.html' = , 'fr'
}
$markers = '(?s)(<!-- commander-settings:begin[^\n]*-->\r?\n)(.*?)([ \t]*<!-- commander-settings:end -->)'
$stale = [System.Collections.Generic.List[string]]::new()
$missing = @(Get-FileDoMissingPath -Path @($targets.Keys | ForEach-Object { Join-Path $root $_ }) -PathType Leaf)
foreach ($rel in $targets.Keys) {
    $path = Join-Path $root $rel
    if ($missing -contains $path) { Stop-Unverified "$rel is missing" }
    $text = [IO.File]::ReadAllText($path)
    $m = [regex]::Matches($text, $markers)
    if ($m.Count -ne 1) { Stop-Unverified "$rel must carry one pair of commander-settings markers" }
    $block = Get-Block $targets[$rel]
    if ($text.Contains("`r`n")) { $block = $block.Replace("`n", "`r`n") }
    if ($m[0].Groups[2].Value -ceq $block) { continue }
    $stale.Add($rel)
    if (-not $Check) {
        $new = $text.Substring(0, $m[0].Groups[2].Index) + $block + $text.Substring($m[0].Groups[3].Index)
        [IO.File]::WriteAllText($path, $new, [Text.UTF8Encoding]::new($false))
    }
}

if ($Check -and $stale.Count) {
    foreach ($rel in $stale) { Write-Host "  FAIL  $rel does not show Commander's Settings window - run packaging/write-site-settings.ps1" -ForegroundColor Red }
    Write-Host "${label}: FAIL ($($stale.Count) stale page(s))" -ForegroundColor Red
    exit 1
}
$done = if ($Check) { 'current' } else { "$($stale.Count) written" }
Write-Host "${label}: PASS ($($targets.Count) pages $done, $($pages.Count) Settings pages, $rowCount rows)" -ForegroundColor Green
exit 0
