#Requires -Version 7.0
<#
.SYNOPSIS
  Writes the generated command blocks of the website command pages from the command database (FILEDO-0352).

.DESCRIPTION
  Reads catalog/commands.json and catalog/i18n/{en,ru,uk,de,fr}.json and renders compact, full-width
  collapsible blocks (<details class="sec cmd-card">) per command showing target kinds, parameters with
  value ranges and defaults, safety badges and copyable examples.

  When executed directly: updates the marker-bounded blocks in docs/guides/commands.html and its de and fr
  copies (commands-app, commands-query, commands-open, commands-developer).
  When dot-sourced: exports Get-SiteCommandCatalog, Format-SiteCommandCardsHtml and Format-SiteOperationsHtml
  so packaging/write-cli-reference.ps1 shares the exact same renderer for docs/{,de/,fr/}guides/cli-reference.html.

    (no switch)  writes every commands guide page whose generated blocks differ (UTF-8 without BOM, LF).
    -Check       writes nothing; prints "  FAIL  <reason>" per stale or unmarked page and a verdict line.

  Exit code (CHECK-VERDICT): 0 = written, or current under -Check; 1 = -Check found a stale/unmarked page;
  2 = could not verify (missing or unparseable catalog or page file).
#>
[CmdletBinding(PositionalBinding = $false)]
param([switch]$Check)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. (Join-Path (Split-Path $PSScriptRoot -Parent) 'scripts\filedo-cli.ps1')
$global:LASTEXITCODE = 0

function Get-SiteCmdProp($obj, [string]$name) {
    if ($null -eq $obj) { return $null }
    $p = $obj.PSObject.Properties[$name]
    if ($p) { return $p.Value } else { return $null }
}

function ConvertTo-SiteHtmlText([string]$s) {
    if ($null -eq $s) { return '' }
    return $s.Replace('&', '&amp;').Replace('<', '&lt;').Replace('>', '&gt;').Replace('"', '&quot;')
}

$script:SiteCodeSpanRe = [regex]::new('(?<!`)(`+)(?!`)(.+?)(?<!`)\1(?!`)')
function ConvertTo-SiteInlineHtml([string]$s) {
    if ($null -eq $s) { return '' }
    if ($s.IndexOf('`') -lt 0) { return ConvertTo-SiteHtmlText $s }
    $sb = [System.Text.StringBuilder]::new()
    $pos = 0
    foreach ($m in $script:SiteCodeSpanRe.Matches($s)) {
        [void]$sb.Append((ConvertTo-SiteHtmlText $s.Substring($pos, $m.Index - $pos)))
        [void]$sb.Append('<code>').Append((ConvertTo-SiteHtmlText $m.Groups[2].Value)).Append('</code>')
        $pos = $m.Index + $m.Length
    }
    [void]$sb.Append((ConvertTo-SiteHtmlText $s.Substring($pos)))
    return $sb.ToString()
}

function Get-SiteCommandStrings {
    return @{
        en = @{
            Bcp47         = 'en'
            Synopsis      = 'Synopsis'
            Aliases       = 'Also'
            AppliesTo     = 'Applies to'
            ColdStart     = 'When FileDO is not running'
            Safety        = 'Safety'
            Confirm       = 'Requires typing'
            SharedOptions = 'Shared options'
            ExitCodes     = 'Exit codes'
            ParamCol      = 'Parameter'
            RangeCol      = 'Values / range'
            DescCol       = 'Description'
            Default       = 'default'
            Required      = 'required'
            Repeatable    = 'repeatable'
            Copy          = 'Copy'
            Cold          = @{
                oneshot = 'Works without a running window.'
                start   = 'Starts FileDO, then asks it.'
                refuse  = 'Exit 11: nothing is running.'
            }
        }
        ru = @{
            Bcp47         = 'ru'
            Synopsis      = 'Синтаксис'
            Aliases       = 'Также'
            AppliesTo     = 'К чему применяется'
            ColdStart     = 'Если FileDO не запущен'
            Safety        = 'Безопасность'
            Confirm       = 'Требует ввода'
            SharedOptions = 'Общие параметры'
            ExitCodes     = 'Коды завершения'
            ParamCol      = 'Параметр'
            RangeCol      = 'Значения / диапазон'
            DescCol       = 'Описание'
            Default       = 'по умолчанию'
            Required      = 'обязательный'
            Repeatable    = 'повторяемый'
            Copy          = 'Копировать'
            Cold          = @{
                oneshot = 'Работает и без окна.'
                start   = 'Запускает FileDO и затем обращается к нему.'
                refuse  = 'Код 11: ничего не запущено.'
            }
        }
        ua = @{
            Bcp47         = 'uk'
            Synopsis      = 'Синтаксис'
            Aliases       = 'Також'
            AppliesTo     = 'До чого застосовується'
            ColdStart     = 'Якщо FileDO не запущено'
            Safety        = 'Безпека'
            Confirm       = 'Вимагає введення'
            SharedOptions = 'Спільні параметри'
            ExitCodes     = 'Коди завершення'
            ParamCol      = 'Параметр'
            RangeCol      = 'Значення / діапазон'
            DescCol       = 'Опис'
            Default       = 'за замовчуванням'
            Required      = 'обов''язковий'
            Repeatable    = 'повторюваний'
            Copy          = 'Копіювати'
            Cold          = @{
                oneshot = 'Працює й без вікна.'
                start   = 'Запускає FileDO і потім звертається до нього.'
                refuse  = 'Код 11: нічого не запущено.'
            }
        }
        de = @{
            Bcp47         = 'de'
            Synopsis      = 'Syntax'
            Aliases       = 'Auch'
            AppliesTo     = 'Gilt für'
            ColdStart     = 'Wenn FileDO nicht läuft'
            Safety        = 'Sicherheit'
            Confirm       = 'Erfordert Eingabe'
            SharedOptions = 'Gemeinsame Optionen'
            ExitCodes     = 'Exitcodes'
            ParamCol      = 'Parameter'
            RangeCol      = 'Werte / Bereich'
            DescCol       = 'Beschreibung'
            Default       = 'Standard'
            Required      = 'erforderlich'
            Repeatable    = 'wiederholbar'
            Copy          = 'Kopieren'
            Cold          = @{
                oneshot = 'Funktioniert ohne laufendes Fenster.'
                start   = 'Startet FileDO und fragt es dann.'
                refuse  = 'Exit 11: nichts läuft.'
            }
        }
        fr = @{
            Bcp47         = 'fr'
            Synopsis      = 'Syntaxe'
            Aliases       = 'Aussi'
            AppliesTo     = 'S''applique à'
            ColdStart     = 'Si FileDO ne tourne pas'
            Safety        = 'Sécurité'
            Confirm       = 'Exige la saisie de'
            SharedOptions = 'Options communes'
            ExitCodes     = 'Codes de sortie'
            ParamCol      = 'Paramètre'
            RangeCol      = 'Valeurs / plage'
            DescCol       = 'Description'
            Default       = 'par défaut'
            Required      = 'requis'
            Repeatable    = 'répétable'
            Copy          = 'Copier'
            Cold          = @{
                oneshot = 'Fonctionne sans fenêtre ouverte.'
                start   = 'Démarre FileDO, puis le lui demande.'
                refuse  = 'Code 11 : rien ne tourne.'
            }
        }
    }
}

function Get-SiteCommandCatalog([string]$RepoRoot) {
    $utf8 = [Text.UTF8Encoding]::new($false)
    $dbPath = Join-Path $RepoRoot 'catalog\commands.json'
    $localeFiles = [ordered]@{ en = 'en'; ru = 'ru'; ua = 'uk'; de = 'de'; fr = 'fr' }
    $localePaths = @($localeFiles.Values | ForEach-Object { Join-Path $RepoRoot "catalog\i18n\$_.json" })
    $missing = @(Get-FileDoMissingPath -Path (@($dbPath) + $localePaths) -PathType Leaf)
    if ($missing -contains $dbPath) {
        throw 'catalog/commands.json is missing'
    }
    $db = [IO.File]::ReadAllText($dbPath, $utf8) | ConvertFrom-Json
    $i18n = @{}
    foreach ($k in $localeFiles.Keys) {
        $lp = Join-Path $RepoRoot "catalog\i18n\$($localeFiles[$k]).json"
        if ($missing -contains $lp) {
            throw "catalog/i18n/$($localeFiles[$k]).json is missing"
        }
        $i18n[$k] = [IO.File]::ReadAllText($lp, $utf8) | ConvertFrom-Json
    }
    $sharedById = @{}
    foreach ($so in @($db.sharedOptions)) {
        $sharedById[[string]$so.id] = [string]$so.spelling
    }
    return [pscustomobject]@{
        Db         = $db
        I18n       = $i18n
        Strings    = Get-SiteCommandStrings
        SharedById = $sharedById
    }
}

function Get-SiteCmdDisplayName($cmd, [bool]$FullSpelling) {
    $exe = Get-SiteCmdProp $cmd 'exe'
    $isWinExe = ($exe -and [string]$exe -ne 'filedo.exe')
    if ($FullSpelling) {
        if ($isWinExe) { return "$([IO.Path]::GetFileNameWithoutExtension([string]$exe)).exe $($cmd.name)" }
        return "filedo $($cmd.name)"
    }
    if ($isWinExe) { return "$([IO.Path]::GetFileNameWithoutExtension([string]$exe)).exe $($cmd.name)" }
    return [string]$cmd.name
}

function Get-SiteCmdAliases($cmd) {
    $list = [System.Collections.Generic.List[string]]::new()
    foreach ($a in @($cmd.aliases)) {
        $sp = if ($a -is [string]) { $a } else { [string](Get-SiteCmdProp $a 'spelling') }
        if ($sp -and $sp.Trim()) { [void]$list.Add($sp.Trim()) }
    }
    return ,($list.ToArray())
}

function Get-SiteSafetyBadges($cmd, $loc) {
    $badges = [System.Collections.Generic.List[object]]::new()
    $rev = [string](Get-SiteCmdProp $cmd.safety 'reversibility')
    $revLabel = Get-SiteCmdProp $loc.safetyBadges $rev
    if ($revLabel) {
        $cls = switch ($rev) {
            'read-only'         { 'is-safe' }
            'partly-reversible' { 'is-warn' }
            'permanent'         { 'is-danger' }
            default             { '' }
        }
        $badges.Add(@{ Text = [string]$revLabel; Cls = $cls })
    }
    if ($cmd.safety.needsElevation) {
        $el = Get-SiteCmdProp $loc.safetyBadges 'needs-elevation'
        if ($el) { $badges.Add(@{ Text = [string]$el; Cls = 'is-warn' }) }
    }
    if ($cmd.safety.confirmationWord -or $cmd.safety.isDestructive) {
        $dl = Get-SiteCmdProp $loc.safetyBadges 'destructive'
        if ($dl) { $badges.Add(@{ Text = [string]$dl; Cls = 'is-danger' }) }
    }
    return ,($badges.ToArray())
}

function Format-SiteParamRangeHtml($p, $str) {
    $parts = [System.Collections.Generic.List[string]]::new()
    if ($p.kind -eq 'enum' -and @($p.values).Count) {
        $vals = @($p.values | ForEach-Object { '<code>' + (ConvertTo-SiteHtmlText ([string]$_)) + '</code>' })
        $parts.Add(($vals -join ', '))
    } elseif ($null -ne $p.min -or $null -ne $p.max) {
        $unit = if ($p.unit) { " $($p.unit)" } else { '' }
        $r = if ($null -eq $p.max) { ">= $($p.min)$unit" } elseif ($null -eq $p.min) { "<= $($p.max)$unit" } else { "$($p.min)..$($p.max)$unit" }
        $parts.Add('<code>' + (ConvertTo-SiteHtmlText $r) + '</code>')
    } elseif ($p.kind) {
        $parts.Add('<code>' + (ConvertTo-SiteHtmlText ([string]$p.kind)) + '</code>')
    }
    if ($null -ne $p.default -and $p.default -isnot [bool] -and "$($p.default)" -ne '') {
        $parts.Add("$($str.Default) <code>$(ConvertTo-SiteHtmlText ([string]$p.default))</code>")
    }
    if (-not $parts.Count) { return '-' }
    return ($parts -join ' · ')
}

function Format-SiteCommandCardHtml($cmd, $catalog, [string[]]$langs, [bool]$runtime, [string]$indent, [bool]$fullSpelling, [bool]$showColdStart) {
    $sb = [System.Text.StringBuilder]::new()
    $slug = (([string]$cmd.id).ToLowerInvariant() -replace '[^a-z0-9]+', '-').Trim('-')
    $displayName = Get-SiteCmdDisplayName $cmd $fullSpelling

    [void]$sb.Append("$indent<details class=`"sec cmd-card`" id=`"cmd-$slug`">`n")

    # Summary: command name + localized short description + localized safety badges.
    $shortSpans = [System.Text.StringBuilder]::new()
    $badgeSpans = [System.Text.StringBuilder]::new()
    foreach ($l in $langs) {
        $loc = $catalog.I18n[$l]
        $txt = Get-SiteCmdProp $loc.commands ([string]$cmd.id)
        $short = Get-SiteCmdProp $txt 'short'
        if (-not $short) { $short = Get-SiteCmdProp $txt 'summary' }
        [void]$shortSpans.Append("<span data-l=`"$l`">$(ConvertTo-SiteInlineHtml ([string]$short))</span>")

        $badges = Get-SiteSafetyBadges $cmd $loc
        $bHtml = ($badges | ForEach-Object {
            $cAttr = if ($_.Cls) { "cmd-badge $($_.Cls)" } else { 'cmd-badge' }
            "<b class=`"$cAttr`">$(ConvertTo-SiteHtmlText $_.Text)</b>"
        }) -join ''
        [void]$badgeSpans.Append("<span data-l=`"$l`">$bHtml</span>")
    }
    [void]$sb.Append("$indent  <summary><code class=`"cmd-name`">$(ConvertTo-SiteHtmlText $displayName)</code><span class=`"cmd-short`">$($shortSpans.ToString())</span><span class=`"cmd-badges`">$($badgeSpans.ToString())</span></summary>`n")

    $aliases = Get-SiteCmdAliases $cmd
    $kinds = @($cmd.targets | ForEach-Object { [string]$_.kind } | Select-Object -Unique)
    $sharedRefs = @($cmd.sharedOptionRefs | Where-Object { $catalog.SharedById.ContainsKey([string]$_) })
    $exitCodes = @($cmd.exitCodes)
    $params = @($cmd.parameters)
    $ex = @($cmd.examples | Where-Object { $_.shell -eq 'cmd' }) + @($cmd.examples) | Select-Object -First 1
    $appCmd = Get-SiteCmdProp $cmd 'appCommand'
    $coldKey = if ($showColdStart -and $appCmd) { [string](Get-SiteCmdProp $appCmd 'coldStart') } else { '' }

    foreach ($l in $langs) {
        $loc = $catalog.I18n[$l]
        $str = $catalog.Strings[$l]
        $txt = Get-SiteCmdProp $loc.commands ([string]$cmd.id)
        $langAttr = if ($runtime) { " lang=`"$($str.Bcp47)`"" } else { '' }
        [void]$sb.Append("$indent  <div class=`"cmd-body`" data-l=`"$l`"$langAttr>`n")

        $summary = [string](Get-SiteCmdProp $txt 'summary')
        $short = [string](Get-SiteCmdProp $txt 'short')
        $whatItDoes = [string](Get-SiteCmdProp $txt 'whatItDoes')
        $descText = if ($whatItDoes -and $whatItDoes -cne $short) { $whatItDoes } elseif ($summary -and $summary -cne $short) { $summary } else { '' }
        if ($descText) {
            [void]$sb.Append("$indent    <p class=`"cmd-desc`">$(ConvertTo-SiteInlineHtml $descText)</p>`n")
        }

        [void]$sb.Append("$indent    <div class=`"tablewrap`">`n")
        [void]$sb.Append("$indent      <table class=`"keytable cmd-meta`">`n")
        [void]$sb.Append("$indent        <tbody>`n")
        if ($cmd.synopsis) {
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.Synopsis)</th><td><code>$(ConvertTo-SiteHtmlText ([string]$cmd.synopsis))</code></td></tr>`n")
        }
        if ($aliases.Count) {
            $alHtml = ($aliases | ForEach-Object { '<code>' + (ConvertTo-SiteHtmlText $_) + '</code>' }) -join ', '
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.Aliases)</th><td>$alHtml</td></tr>`n")
        }
        if ($kinds.Count) {
            $applies = ($kinds | ForEach-Object {
                $tk = Get-SiteCmdProp $loc.targetKinds $_
                if ($tk -and $tk.label) { ConvertTo-SiteHtmlText ([string]$tk.label) } else { ConvertTo-SiteHtmlText $_ }
            }) -join ', '
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.AppliesTo)</th><td>$applies</td></tr>`n")
        }
        if ($coldKey -and $str.Cold.ContainsKey($coldKey)) {
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.ColdStart)</th><td>$(ConvertTo-SiteHtmlText $str.Cold[$coldKey])</td></tr>`n")
        }
        $badges = Get-SiteSafetyBadges $cmd $loc
        if ($badges.Count) {
            $safeParts = [System.Collections.Generic.List[string]]::new()
            foreach ($b in $badges) { $safeParts.Add((ConvertTo-SiteHtmlText $b.Text)) }
            if ($cmd.safety.confirmationWord) {
                $safeParts.Add("$(ConvertTo-SiteHtmlText $str.Confirm) <code>$(ConvertTo-SiteHtmlText ([string]$cmd.safety.confirmationWord))</code>")
            }
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.Safety)</th><td>$($safeParts -join ' · ')</td></tr>`n")
        }
        if ($sharedRefs.Count) {
            $soHtml = ($sharedRefs | ForEach-Object { '<code>' + (ConvertTo-SiteHtmlText $catalog.SharedById[[string]$_]) + '</code>' }) -join ', '
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.SharedOptions)</th><td>$soHtml</td></tr>`n")
        }
        if ($exitCodes.Count) {
            $ecHtml = ($exitCodes | ForEach-Object { '<code>' + [int]$_.code + '</code>' }) -join ', '
            [void]$sb.Append("$indent          <tr><th>$(ConvertTo-SiteHtmlText $str.ExitCodes)</th><td>$ecHtml</td></tr>`n")
        }
        [void]$sb.Append("$indent        </tbody>`n")
        [void]$sb.Append("$indent      </table>`n")
        [void]$sb.Append("$indent    </div>`n")

        if ($params.Count) {
            $pMap = Get-SiteCmdProp $txt 'params'
            [void]$sb.Append("$indent    <div class=`"tablewrap`">`n")
            [void]$sb.Append("$indent      <table class=`"keytable cmd-params`">`n")
            [void]$sb.Append("$indent        <thead><tr><th>$(ConvertTo-SiteHtmlText $str.ParamCol)</th><th>$(ConvertTo-SiteHtmlText $str.RangeCol)</th><th>$(ConvertTo-SiteHtmlText $str.DescCol)</th></tr></thead>`n")
            [void]$sb.Append("$indent        <tbody>`n")
            foreach ($p in $params) {
                $pName = '<code>' + (ConvertTo-SiteHtmlText ([string]$p.spelling)) + '</code>'
                $pAliases = @($p.aliases | Where-Object { $_ -and ([string]$_).Trim() })
                if ($pAliases.Count) {
                    $pName += ' (' + (($pAliases | ForEach-Object { '<code>' + (ConvertTo-SiteHtmlText ([string]$_)) + '</code>' }) -join ', ') + ')'
                }
                if ($p.required) { $pName += " <span class=`"cmd-req`">($(ConvertTo-SiteHtmlText $str.Required))</span>" }
                if ($p.repeatable) { $pName += " <span class=`"cmd-req`">($(ConvertTo-SiteHtmlText $str.Repeatable))</span>" }
                $rangeHtml = Format-SiteParamRangeHtml $p $str
                $pText = Get-SiteCmdProp $pMap ([string]$p.id)
                $pDesc = ''
                if ($pText) {
                    $pDesc = [string](Get-SiteCmdProp $pText 'tooltip')
                    if (-not $pDesc) { $pDesc = [string](Get-SiteCmdProp $pText 'help') }
                }
                $pDescHtml = if ($pDesc) { ConvertTo-SiteInlineHtml $pDesc } else { '-' }
                [void]$sb.Append("$indent          <tr><td>$pName</td><td>$rangeHtml</td><td>$pDescHtml</td></tr>`n")
            }
            [void]$sb.Append("$indent        </tbody>`n")
            [void]$sb.Append("$indent      </table>`n")
            [void]$sb.Append("$indent    </div>`n")
        }

        if ($ex -and $ex.line) {
            $lineStr = [string]$ex.line
            $lineEsc = ConvertTo-SiteHtmlText $lineStr
            [void]$sb.Append("$indent    <div class=`"copybox`"><code class=`"cb-text`">$lineEsc</code><button class=`"copy`" data-copy=`"$lineEsc`">$(ConvertTo-SiteHtmlText $str.Copy)</button></div>`n")
        }

        [void]$sb.Append("$indent  </div>`n")
    }
    [void]$sb.Append("$indent</details>`n")
    return $sb.ToString()
}

function Format-SiteCommandCardsHtml($commands, $catalog, [string[]]$langs, [bool]$runtime, [string]$indent, [bool]$fullSpelling, [bool]$showColdStart) {
    $sb = [System.Text.StringBuilder]::new()
    [void]$sb.Append("$indent<div class=`"cmd-group`">`n")
    foreach ($c in @($commands)) {
        [void]$sb.Append((Format-SiteCommandCardHtml $c $catalog $langs $runtime ($indent + '  ') $fullSpelling $showColdStart))
    }
    [void]$sb.Append("$indent</div>`n")
    return $sb.ToString()
}

function Format-SiteOperationsHtml($catalog, [string[]]$langs, [bool]$runtime, [string]$indent = '        ') {
    $sb = [System.Text.StringBuilder]::new()
    $users = @($catalog.Db.commands | Where-Object { $_.audience -eq 'user' -and -not $_.deprecated })
    $groupOrder = @($catalog.I18n['en'].groups.PSObject.Properties.Name)
    foreach ($g in $groupOrder) {
        $cmds = @($users | Where-Object { $_.group -eq $g })
        if (-not $cmds.Count) { continue }
        $gSpans = foreach ($l in $langs) {
            $gLabel = [string](Get-SiteCmdProp $catalog.I18n[$l].groups $g)
            "<span data-l=`"$l`">$(ConvertTo-SiteHtmlText $gLabel)</span>"
        }
        [void]$sb.Append("$indent<h4>$($gSpans -join '')</h4>`n")
        [void]$sb.Append((Format-SiteCommandCardsHtml $cmds $catalog $langs $runtime $indent $false $false))
    }
    return $sb.ToString()
}

if ($MyInvocation.InvocationName -ne '.') {
    $global:LASTEXITCODE = 0
    $root = Split-Path $PSScriptRoot -Parent

    function Stop-Unverified([string]$why) {
        Write-Host "site-commands: COULD NOT VERIFY ($why)" -ForegroundColor Yellow
        exit 2
    }

    try { $catalog = Get-SiteCommandCatalog $root }
    catch { Stop-Unverified $_.Exception.Message }

    $sections = @(
        @{
            Key           = 'commands-app'
            FullSpelling  = $true
            ShowColdStart = $true
            Commands      = @($catalog.Db.commands | Where-Object { $_.family -eq 'app' -and -not $_.deprecated -and [string]$_.exe -eq 'filedo.exe' })
        }
        @{
            Key           = 'commands-query'
            FullSpelling  = $true
            ShowColdStart = $false
            Commands      = @($catalog.Db.commands | Where-Object { $_.family -eq 'query' -and -not $_.deprecated })
        }
        @{
            Key           = 'commands-open'
            FullSpelling  = $true
            ShowColdStart = $false
            Commands      = @($catalog.Db.commands | Where-Object { $_.family -eq 'app' -and -not $_.deprecated -and [string]$_.exe -ne 'filedo.exe' })
        }
        @{
            Key           = 'commands-developer'
            FullSpelling  = $true
            ShowColdStart = $false
            Commands      = @($catalog.Db.commands | Where-Object { $_.family -eq 'developer' -and -not $_.deprecated })
        }
    )

    $pages = [ordered]@{
        'docs/guides/commands.html'    = @('en', 'ru', 'ua')
        'docs/de/guides/commands.html' = @('de')
        'docs/fr/guides/commands.html' = @('fr')
    }

    $problems = [System.Collections.Generic.List[string]]::new()
    $written = 0
    $missing = @(Get-FileDoMissingPath -Path @($pages.Keys | ForEach-Object { Join-Path $root ($_ -replace '/', '\') }) -PathType Leaf)
    foreach ($rel in $pages.Keys) {
        $full = Join-Path $root ($rel -replace '/', '\')
        if ($missing -contains $full) { Stop-Unverified "$rel is missing" }
        $bytes = [IO.File]::ReadAllBytes($full)
        $bom = $bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF
        $orig = ([IO.File]::ReadAllText($full)) -replace "`r`n", "`n"
        $next = $orig
        $langs = $pages[$rel]
        $runtime = ($langs.Count -gt 1)
        $pageBad = $false
        foreach ($sec in $sections) {
            $beginTag = "<!-- BEGIN GENERATED: $($sec.Key) -->"
            $endTag = "<!-- END GENERATED: $($sec.Key) -->"
            $pat = "(?s)$([regex]::Escape($beginTag)).*?$([regex]::Escape($endTag))"
            $m = [regex]::Matches($next, $pat)
            if ($m.Count -ne 1) {
                $problems.Add("${rel}: expected one $($sec.Key) generated block between its markers, found $($m.Count)")
                $pageBad = $true
                continue
            }
            $body = Format-SiteCommandCardsHtml $sec.Commands $catalog $langs $runtime '        ' $sec.FullSpelling $sec.ShowColdStart
            $replacement = "$beginTag`n$body        $endTag"
            $next = $next.Substring(0, $m[0].Index) + $replacement + $next.Substring($m[0].Index + $m[0].Length)
        }
        if ($pageBad) { continue }
        if ($next -cne $orig) {
            if ($Check) {
                $problems.Add("${rel}: generated command blocks differ from the command database - run packaging/write-site-commands.ps1")
            } else {
                [IO.File]::WriteAllText($full, $next, [Text.UTF8Encoding]::new($bom))
                Write-Host "  wrote $rel"
                $written++
            }
        }
    }

    if ($problems.Count) {
        foreach ($p in $problems) { Write-Host "  FAIL  $p" -ForegroundColor Red }
        Write-Host "site-commands: FAIL ($($problems.Count) problem(s))" -ForegroundColor Red
        exit 1
    }
    $cmdCount = ($sections | ForEach-Object { $_.Commands.Count } | Measure-Object -Sum).Sum
    if ($Check) {
        Write-Host "site-commands: PASS ($($pages.Count) pages current, $cmdCount commands)" -ForegroundColor Green
    } else {
        Write-Host "site-commands: PASS ($written of $($pages.Count) pages written, $cmdCount commands)" -ForegroundColor Green
    }
    exit 0
}
