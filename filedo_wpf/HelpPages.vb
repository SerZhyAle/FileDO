Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text

' The help pages, written (SP-0168; contract CONTEXT-HELP 0.1 rules 8-14).
Public Module HelpPages

    Public ReadOnly HelpLanguages As String() = Localization.Languages
    Public ReadOnly HelpThemes As String() = {"dark", "light"}

    Friend Const HeadPicture As String = "filedo-mark.svg"
    Friend Const PageIcon As String = "favicon.png"
    Private Const ContactEmail As String = "sza@ukr.net"
    Friend ReadOnly UiKitHelpFiles As String() = {"tokens.css", "glyphs.css", "sza-uikit.css", "sza-uikit.js", "VERSION.json", "LICENSE.txt"}

    Public Function Build(folder As String) As Integer
        Dim failed = False
        ' FILEDO-0489: from reviewed stage output only Commander's pages are written - the others would
        ' need a new capture over their approved pictures - and nothing is written from a partial set.
        Dim stage = HelpCapture.StageFolder()
        If stage <> "" Then
            Dim problems = HelpCapture.StageProblems(stage)
            For Each line In problems
                Console.Error.WriteLine("stage: " & line)
            Next
            If problems.Count > 0 Then
                Console.Error.WriteLine("build-help failed: " & problems.Count.ToString() & " staged picture(s) missing or not matching, nothing written")
                Return 1
            End If
        End If
        Dim saved = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
        Try
            Directory.CreateDirectory(folder)
            Directory.CreateDirectory(Path.Combine(folder, "img"))
            CopyKit(folder)
            Dim stamp = LogReport.BuildStamp()
            ' A comma-separated list of page ids in FILEDO_HELP_ONLY captures those pages again and leaves the rest.
            Dim only = If(Environment.GetEnvironmentVariable("FILEDO_HELP_ONLY"), "").Split({","c, " "c}, StringSplitOptions.RemoveEmptyEntries)
            ' FILEDO-1774: FILEDO_HELP_SKIP names pages check-help.ps1 has already proven - not captured either.
            Dim skip = If(Environment.GetEnvironmentVariable("FILEDO_HELP_SKIP"), "").Split({","c, " "c}, StringSplitOptions.RemoveEmptyEntries)
            Dim wanted As Func(Of String, Boolean) = Function(id) (only.Length = 0 OrElse only.Contains(id, StringComparer.OrdinalIgnoreCase)) AndAlso Not skip.Contains(id, StringComparer.OrdinalIgnoreCase)
            ' FILEDO-0500: Commander's pictures are drawn by Commander itself; without it their pages are left.
            Dim commander = If(stage = "", HelpCapture.CommanderExe(), "")
            If stage <> "" Then
                Console.WriteLine("commander pages only, pictures from " & HelpCapture.StageVariable)
            ElseIf commander = "" Then
                Console.WriteLine("commander pages skipped: filedo_commander.exe not found (set " & HelpCapture.CommanderExeVariable & ")")
            End If
            Dim batchResults As Dictionary(Of String, HelpCapture.CommanderBatchResult) = Nothing
            If stage = "" AndAlso commander <> "" Then
                Dim batchItems As New List(Of HelpCapture.CommanderBatchItem)()
                For Each lang In HelpLanguages
                    For Each page In HelpContent.Pages
                        If Not wanted(page.Id) Then Continue For
                        If Not HelpCapture.IsCommanderPage(page) Then Continue For
                        For Each themeName In HelpThemes
                            batchItems.Add(New HelpCapture.CommanderBatchItem() With {
                                .Page = page,
                                .Lang = lang,
                                .Dark = (themeName = "dark"),
                                .File = Path.Combine(folder, "img", page.Id & "." & lang & "." & themeName & ".png")
                            })
                        Next
                    Next
                Next
                batchResults = HelpCapture.CaptureCommanderBatch(batchItems)
            End If
            For Each lang In HelpLanguages
                ShellSettings.LanguageOverride = lang
                Localization.ResetShellDict()
                Dim dict = Localization.GetDict(lang)
                Directory.CreateDirectory(Path.Combine(folder, lang))
                For Each page In HelpContent.Pages
                    If Not wanted(page.Id) Then Continue For
                    Dim isCommander = HelpCapture.IsCommanderPage(page)
                    If If(stage = "", commander = "" AndAlso isCommander, Not isCommander) Then Continue For
                    Dim shots As New Dictionary(Of String, HelpShot)()
                    For Each themeName In HelpThemes
                        Try
                            Dim png = Path.Combine(folder, "img", page.Id & "." & lang & "." & themeName & ".png")
                            If isCommander AndAlso batchResults IsNot Nothing Then
                                Dim batched As HelpCapture.CommanderBatchResult = Nothing
                                If Not batchResults.TryGetValue(HelpCapture.CommanderBatchKey(page.Id, lang, themeName = "dark"), batched) Then
                                    Throw New InvalidOperationException("commander batch produced no result")
                                End If
                                If batched.Failure IsNot Nothing Then Throw batched.Failure
                                shots(themeName) = batched.Shot
                            Else
                                shots(themeName) = HelpCapture.Take(page, themeName = "dark", png)
                            End If
                            Console.WriteLine(png)
                        Catch ex As Exception
                            failed = True
                            ShellLog.Write("help capture " & page.Id & " " & lang & " " & themeName, ex)
                            Console.Error.WriteLine("capture failed: " & page.Id & " " & lang & " " & themeName & " (" & ex.GetType().Name & ", see the shell log)")
                        End Try
                    Next
                    If shots.ContainsKey("dark") Then
                        Dim pageFile = Path.Combine(folder, lang, page.Id & ".html")
                        WriteText(pageFile, RenderPage(page, lang, dict, shots("dark"), stamp))
                        Console.WriteLine(pageFile)
                    End If
                Next
                Dim indexFile = Path.Combine(folder, lang, Help.IndexId & ".html")
                WriteText(indexFile, RenderIndex(lang, dict, stamp))
                Console.WriteLine(indexFile)
            Next
        Catch ex As Exception
            failed = True
            ShellLog.Write("build-help", ex)
            Console.Error.WriteLine("build-help failed (" & ex.GetType().Name & ", see the shell log)")
        Finally
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            ShellSettings.ValuesForTest = saved
        End Try
        Return If(failed, 1, 0)
    End Function

    Private Sub CopyKit(folder As String)
        Dim kit = Path.GetFullPath(Path.Combine(folder, "..", "kit", "sza-kit.css"))
        If File.Exists(kit) Then File.Copy(kit, Path.Combine(folder, "sza-kit.css"), True)
        Dim uikitSrc = Path.GetFullPath(Path.Combine(folder, "..", "kit", "uikit"))
        If Directory.Exists(uikitSrc) Then
            Dim uikitDst = Path.Combine(folder, "uikit")
            Directory.CreateDirectory(uikitDst)
            For Each name In UiKitHelpFiles
                Dim srcFile = Path.Combine(uikitSrc, name)
                If File.Exists(srcFile) Then File.Copy(srcFile, Path.Combine(uikitDst, name), True)
            Next
        End If
    End Sub

    Private Sub WriteText(target As String, text As String)
        File.WriteAllText(target, text.Replace(vbCrLf, vbLf), New UTF8Encoding(False))
    End Sub

    Public Function HtmlText(text As String) As String
        If text Is Nothing Then Return ""
        Return text.Replace("&", "&amp;").Replace("<", "&lt;").Replace(">", "&gt;").Replace("""", "&quot;")
    End Function

    Private Function Pct(v As Double) As String
        Return v.ToString("0.0", CultureInfo.InvariantCulture) & "%"
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If key <> "" AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return key
    End Function

    Private Function PartName(dict As Dictionary(Of String, String), e As HelpElementDef) As String
        Return T(dict, e.NameKey).Trim().TrimEnd(":"c).Trim()
    End Function

    Private Function Kbd(chord As String) As String
        Dim parts = chord.Split("+"c)
        Return String.Join(" + ", parts.Select(Function(p) "<kbd>" & HtmlText(p.Trim()) & "</kbd>"))
    End Function

    Public Function VersionOf(stamp As String) As String
        Return stamp
    End Function

    Public Function DateOf(stamp As String) As String
        Dim d As DateTime
        If stamp IsNot Nothing AndAlso stamp.Length = 10 AndAlso
           DateTime.TryParseExact(stamp, "yyMMddHHmm", CultureInfo.InvariantCulture, DateTimeStyles.None, d) Then
            Return d.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture)
        End If
        Return DateTime.Now.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture)
    End Function

    Private Const ThemeScript As String =
        "<script>" & vbLf &
        "(function () {" & vbLf &
        "  try {" & vbLf &
        "    var q = new URLSearchParams(location.search).get('theme');" & vbLf &
        "    var t = (q === 'light' || q === 'dark') ? q : (matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark');" & vbLf &
        "    document.documentElement.setAttribute('data-theme', t);" & vbLf &
        "  } catch (e) { /* no script: help.css follows the system */ }" & vbLf &
        "})();" & vbLf &
        "</script>"

    Private Const EnhanceScript As String =
        "<script>" & vbLf &
        "/* Progressive enhancement only: the page is complete without it. */" & vbLf &
        "(function () {" & vbLf &
        "  function openHash() {" & vbLf &
        "    var id = location.hash.slice(1);" & vbLf &
        "    var el = id && document.getElementById(id);" & vbLf &
        "    if (el && el.tagName === 'DETAILS') { el.open = true; }" & vbLf &
        "  }" & vbLf &
        "  addEventListener('hashchange', openHash);" & vbLf &
        "  openHash();" & vbLf &
        "  document.querySelectorAll('details.el').forEach(function (d) {" & vbLf &
        "    var pin = document.querySelector('.pin[href=""#' + d.id + '""]');" & vbLf &
        "    if (!pin) { return; }" & vbLf &
        "    function on() { pin.classList.add('on'); d.classList.add('on'); }" & vbLf &
        "    function off() { pin.classList.remove('on'); d.classList.remove('on'); }" & vbLf &
        "    d.addEventListener('mouseenter', on); d.addEventListener('mouseleave', off);" & vbLf &
        "    d.addEventListener('focusin', on); d.addEventListener('focusout', off);" & vbLf &
        "    pin.addEventListener('mouseenter', on); pin.addEventListener('mouseleave', off);" & vbLf &
        "    pin.addEventListener('focus', on); pin.addEventListener('blur', off);" & vbLf &
        "  });" & vbLf &
        "})();" & vbLf &
        "</script>"

    Private Function Head(lang As String, title As String, dict As Dictionary(Of String, String)) As String
        Dim sb As New StringBuilder()
        sb.Append("<!doctype html>").Append(vbLf)
        sb.Append("<html lang=""").Append(lang).Append(""" dir=""").Append(If(Localization.IsRightToLeft(lang), "rtl", "ltr")).Append(""">").Append(vbLf)
        sb.Append("<head>").Append(vbLf)
        sb.Append("<meta charset=""utf-8"">").Append(vbLf)
        sb.Append("<meta name=""viewport"" content=""width=device-width, initial-scale=1"">").Append(vbLf)
        sb.Append("<meta name=""referrer"" content=""no-referrer"">").Append(vbLf)
        sb.Append("<meta name=""robots"" content=""noindex"">").Append(vbLf)
        sb.Append("<title>").Append(HtmlText(T(dict, "help_ui_kind_index") & " - " & title)).Append("</title>").Append(vbLf)
        sb.Append("<link rel=""icon"" type=""image/png"" href=""../").Append(PageIcon).Append(""">").Append(vbLf)
        sb.Append(ThemeScript).Append(vbLf)
        sb.Append("<link rel=""stylesheet"" href=""../sza-kit.css"">").Append(vbLf)
        sb.Append("<link rel=""stylesheet"" href=""../uikit/tokens.css"">").Append(vbLf)
        sb.Append("<link rel=""stylesheet"" href=""../uikit/glyphs.css"">").Append(vbLf)
        sb.Append("<link rel=""stylesheet"" href=""../uikit/sza-uikit.css"">").Append(vbLf)
        sb.Append("<link rel=""stylesheet"" href=""../help.css"">").Append(vbLf)
        sb.Append("</head>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function Footer(dict As Dictionary(Of String, String), stamp As String) As String
        Dim sb As New StringBuilder()
        sb.Append("  <footer class=""help-foot"">").Append(vbLf)
        sb.Append("    <span>").Append(HtmlText(Localization.Format(T(dict, "help_ui_captured"), VersionOf(stamp), DateOf(stamp)))).Append("</span>").Append(vbLf)
        sb.Append("    <a href=""index.html"">").Append(HtmlText(T(dict, "help_ui_index"))).Append("</a>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText(Links.Site & "guides/support.html")).Append(""">").Append(HtmlText(T(dict, "help_ui_support"))).Append("</a>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText(Links.Issues)).Append(""">").Append(HtmlText(T(dict, "help_ui_issues"))).Append("</a>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText("mailto:" & ContactEmail)).Append(""">").Append(HtmlText(ContactEmail)).Append("</a>").Append(vbLf)
        sb.Append("  </footer>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Const MarkName As String = "FileDO"

    Private Function TitleRow(title As String) As String
        Dim alt As String = If(title.IndexOf(MarkName, StringComparison.Ordinal) >= 0, "", MarkName)
        Return "    <div class=""title-row""><img class=""product-mark"" src=""../" & HeadPicture & """ width=""48"" height=""48"" alt=""" & HtmlText(alt) & """>" &
               "<h1>" & HtmlText(title) & "</h1></div>" & vbLf
    End Function

    Public Function InlineGlyph(glyphId As String) As String
        If String.IsNullOrEmpty(glyphId) Then Return ""
        Dim svg = GlyphProvenance.VerifiedSvgText(glyphId)
        If svg Is Nothing Then Return ""
        Dim open = svg.IndexOf("<svg", StringComparison.Ordinal)
        If open < 0 Then Return ""
        Dim openEnd = svg.IndexOf(">"c, open)
        Dim close = svg.LastIndexOf("</svg>", StringComparison.Ordinal)
        If openEnd < 0 OrElse close <= openEnd Then Return ""
        Dim rootTag = svg.Substring(open, openEnd - open)
        Dim viewBox = "0 0 24 24"
        Dim at = rootTag.IndexOf("viewBox=""", StringComparison.Ordinal)
        If at >= 0 Then
            Dim valueEnd = rootTag.IndexOf(""""c, at + 9)
            If valueEnd > at + 9 Then viewBox = rootTag.Substring(at + 9, valueEnd - at - 9)
        End If
        Dim inner = String.Join("", svg.Substring(openEnd + 1, close - openEnd - 1).Split({vbCr, vbLf}, StringSplitOptions.RemoveEmptyEntries).Select(Function(l) l.Trim()))
        If inner.Contains("url(") OrElse inner.Contains("href") Then Return ""
        Return "<svg class=""glyph"" viewBox=""" & HtmlText(viewBox) & """ aria-hidden=""true"" focusable=""false"">" & inner & "</svg>"
    End Function

    Private Function StepHtml(text As String, page As HelpPageDef) As String
        Dim sb As New StringBuilder()
        Dim i = 0
        While i < text.Length
            Dim open = text.IndexOf("["c, i)
            If open < 0 Then
                sb.Append(HtmlText(text.Substring(i)))
                Exit While
            End If
            Dim close = text.IndexOf("]"c, open)
            If close < 0 Then
                sb.Append(HtmlText(text.Substring(i)))
                Exit While
            End If
            sb.Append(HtmlText(text.Substring(i, open - i)))
            Dim id = text.Substring(open + 1, close - open - 1)
            Dim n = Array.FindIndex(page.Elements, Function(e) String.Equals(e.Id, id, StringComparison.Ordinal)) + 1
            If n > 0 Then
                sb.Append("<a class=""ref"" href=""#").Append(HelpContent.AnchorOf(id)).Append(""">").Append(n.ToString()).Append("</a>")
            End If
            i = close + 1
        End While
        Return sb.ToString()
    End Function

    Public Function RenderPage(page As HelpPageDef, lang As String, dict As Dictionary(Of String, String),
                               shot As HelpShot, stamp As String) As String
        Dim title = T(dict, page.TitleKey)
        Dim sb As New StringBuilder()
        sb.Append(Head(lang, title, dict))
        sb.Append("<body class=""help"">").Append(vbLf)
        sb.Append("<main class=""container"">").Append(vbLf).Append(vbLf)

        sb.Append("  <nav class=""help-crumbs"" aria-label=""Breadcrumb"">").Append(vbLf)
        sb.Append("    <a href=""index.html"">").Append(HtmlText(T(dict, "help_ui_index"))).Append("</a><span class=""sep"" aria-hidden=""true"">/</span><span>").Append(HtmlText(title)).Append("</span>").Append(vbLf)
        sb.Append("  </nav>").Append(vbLf)
        sb.Append("  <header class=""hero"">").Append(vbLf)
        sb.Append("    <p class=""kicker"">").Append(HtmlText(T(dict, "help_ui_kind_window"))).Append("</p>").Append(vbLf)
        sb.Append(TitleRow(title))
        sb.Append("    <p class=""lead"">").Append(HtmlText(T(dict, page.ForKey))).Append("</p>").Append(vbLf)
        sb.Append("  </header>").Append(vbLf).Append(vbLf)

        sb.Append("  <figure class=""shot"">").Append(vbLf)
        sb.Append("    <div class=""frame"">").Append(vbLf)
        Dim size = " width=""" & shot.Width.ToString() & """ height=""" & shot.Height.ToString() & """"
        Dim alt = Localization.Format(T(dict, "help_ui_alt"), title)
        sb.Append("      <img class=""on-dark"" src=""../img/").Append(page.Id).Append(".").Append(lang).Append(".dark.png""").Append(size).Append(" alt=""").Append(HtmlText(alt)).Append(""">").Append(vbLf)
        sb.Append("      <img class=""on-light"" src=""../img/").Append(page.Id).Append(".").Append(lang).Append(".light.png""").Append(size).Append(" alt="""">").Append(vbLf)
        For i = 0 To page.Elements.Length - 1
            Dim e = page.Elements(i)
            Dim pin = shot.PinFor(e.Id)
            If pin Is Nothing Then Continue For
            sb.Append("      <a class=""pin"" style=""--x:").Append(Pct(pin.X)).Append(";--y:").Append(Pct(pin.Y)).Append(""" href=""#").Append(HelpContent.AnchorOf(e.Id)).Append(""" aria-label=""")
            sb.Append((i + 1).ToString()).Append(", ").Append(HtmlText(PartName(dict, e))).Append(""">").Append((i + 1).ToString()).Append("</a>").Append(vbLf)
        Next
        sb.Append("    </div>").Append(vbLf)
        sb.Append("    <figcaption>").Append(HtmlText(T(dict, "help_ui_demo"))).Append("</figcaption>").Append(vbLf)
        sb.Append("  </figure>").Append(vbLf).Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ui_order"))).Append("</h2>").Append(vbLf)
        If page.StepKeys.Length = 0 Then
            sb.Append("  <p>").Append(HtmlText(T(dict, page.NoOrderKey))).Append("</p>").Append(vbLf)
        Else
            sb.Append("  <ol class=""order"">").Append(vbLf)
            For Each k In page.StepKeys
                sb.Append("    <li>").Append(StepHtml(T(dict, k), page)).Append("</li>").Append(vbLf)
            Next
            sb.Append("  </ol>").Append(vbLf)
        End If
        sb.Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ui_elements"))).Append("</h2>").Append(vbLf)
        sb.Append("  <div class=""elements"">").Append(vbLf)
        For i = 0 To page.Elements.Length - 1
            Dim e = page.Elements(i)
            sb.Append(ElementHtml(e, i + 1, dict, shot.PinFor(e.Id) IsNot Nothing, shot.Absent.Contains(e.Id), shot.GlyphOf(e.Id)))
        Next
        sb.Append("  </div>").Append(vbLf).Append(vbLf)

        sb.Append(CatalogSectionHtml(page, lang, dict))

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ui_related"))).Append("</h2>").Append(vbLf)
        sb.Append("  <ul class=""related"">").Append(vbLf)
        For Each r In page.Related
            sb.Append(RelatedHtml(r, dict))
        Next
        sb.Append("  </ul>").Append(vbLf).Append(vbLf)

        sb.Append(Footer(dict, stamp)).Append(vbLf)
        sb.Append("</main>").Append(vbLf)
        sb.Append("<script src=""../uikit/sza-uikit.js""></script>").Append(vbLf)
        sb.Append(EnhanceScript).Append(vbLf)
        sb.Append("</body>").Append(vbLf)
        sb.Append("</html>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function ElementHtml(e As HelpElementDef, number As Integer, dict As Dictionary(Of String, String), pinned As Boolean, absent As Boolean,
                                 glyphId As String) As String
        Dim sb As New StringBuilder()
        sb.Append("    <details class=""el"" id=""").Append(HelpContent.AnchorOf(e.Id)).Append("""").Append(If(absent, " data-absent=""1""", "")).Append(">").Append(vbLf)
        sb.Append("      <summary><span class=""mk"">").Append(number.ToString()).Append("</span><span><span class=""name"">").Append(InlineGlyph(glyphId)).Append(HtmlText(PartName(dict, e)))
        sb.Append("</span><span class=""one"">").Append(HtmlText(T(dict, e.OneKey))).Append("</span></span></summary>").Append(vbLf)
        sb.Append("      <div class=""full"">").Append(vbLf)
        sb.Append("        <p>").Append(HtmlText(T(dict, e.FullKey))).Append("</p>").Append(vbLf)
        If e.NextKey <> "" OrElse e.UndoKey <> "" OrElse e.KeyText <> "" Then
            sb.Append("        <dl class=""facts"">").Append(vbLf)
            If e.NextKey <> "" Then sb.Append("          <dt>").Append(HtmlText(T(dict, "help_ui_next"))).Append("</dt><dd>").Append(HtmlText(T(dict, e.NextKey))).Append("</dd>").Append(vbLf)
            If e.UndoKey <> "" Then sb.Append("          <dt>").Append(HtmlText(T(dict, "help_ui_undo"))).Append("</dt><dd>").Append(HtmlText(T(dict, e.UndoKey))).Append("</dd>").Append(vbLf)
            If e.KeyText <> "" Then sb.Append("          <dt>").Append(HtmlText(T(dict, "help_ui_shortcut"))).Append("</dt><dd>").Append(Kbd(e.KeyText)).Append("</dd>").Append(vbLf)
            sb.Append("        </dl>").Append(vbLf)
        End If
        If e.Extra = "legend" Then sb.Append(LegendHtml(dict))
        If e.Extra = "keys" Then sb.Append(KeysHtml(dict))
        If Not pinned Then
            sb.Append("        <p class=""one""><small>").Append(HtmlText(T(dict, "help_ui_unpinned"))).Append("</small></p>").Append(vbLf)
        End If
        sb.Append("      </div>").Append(vbLf)
        sb.Append("    </details>").Append(vbLf)
        Return sb.ToString()
    End Function

    ' FILEDO-0345: the operations a page lets the user build or run, explained from the central command
    ' database (catalog/commands.json + catalog/i18n) - the same sentences the Command page, the About
    ' operations guide and the console help read. Only the job page and the Command page carry the section;
    ' their numbered walkthroughs and the window pictures stay as they were.
    Private Function CatalogCommandsOf(page As HelpPageDef) As CatalogCommand()
        Select Case page.Id
            Case "command"
                Return CommandCatalog.GuideCommands().Where(Function(c) c.ShowInCommandPage).ToArray()
            Case "job-page"
                Return CommandCatalog.GuideCommands().Where(Function(c) c.RailJobId <> "").ToArray()
        End Select
        Return Array.Empty(Of CatalogCommand)()
    End Function

    Private Function CatalogAnchor(cmd As CatalogCommand) As String
        Return "op-" & cmd.Name.Replace(" "c, "-"c)
    End Function

    Private Function CatalogSectionHtml(page As HelpPageDef, lang As String, dict As Dictionary(Of String, String)) As String
        Dim cmds = CatalogCommandsOf(page)
        If cmds.Length = 0 Then Return ""
        Dim sb As New StringBuilder()
        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ui_catalog"))).Append("</h2>").Append(vbLf)
        sb.Append("  <div class=""elements catalog"">").Append(vbLf)
        For Each cmd In cmds
            Dim oneLine = CommandCatalog.CommandText(cmd.Name, "short", lang)
            ' "el op": the look of a window-part entry, but not one - the anatomy check counts the two apart.
            sb.Append("    <details class=""el op"" id=""").Append(CatalogAnchor(cmd)).Append("""><summary><span><span class=""name"">").Append(HtmlText(cmd.Name))
            sb.Append("</span><span class=""one"">").Append(HtmlText(oneLine)).Append("</span></span></summary>").Append(vbLf)
            sb.Append("      <div class=""full"">").Append(vbLf)
            sb.Append("        <p>").Append(HtmlText(CommandCatalog.FullText(cmd.Name, lang).Replace(vbCrLf & vbCrLf, " "))).Append("</p>").Append(vbLf)
            sb.Append("        <dl class=""facts"">").Append(vbLf)
            sb.Append("          <dt>").Append(HtmlText(T(dict, "opguide_col_objects")))
            sb.Append("</dt><dd>").Append(HtmlText(CommandCatalog.ObjectsText(cmd, lang))).Append("</dd>").Append(vbLf)
            sb.Append("          <dt>").Append(HtmlText(T(dict, "opguide_col_safety"))).Append("</dt><dd>").Append(HtmlText(CommandCatalog.SafetyText(cmd, lang))).Append("</dd>").Append(vbLf)
            Dim opts = cmd.Parameters.Concat(cmd.SharedOptionRefs.Select(Function(id) CommandCatalog.SharedOption(id)).Where(Function(p) p IsNot Nothing))
            For Each p In opts
                Dim meaning = CommandCatalog.ParamText(cmd, p, "tooltip", lang)
                If meaning = "" Then meaning = CommandCatalog.ParamText(cmd, p, "label", lang)
                Dim range = p.RangeHint()
                If range = "" AndAlso p.Kind <> "bool" Then range = p.Kind
                If p.DefaultValue <> "" AndAlso p.DefaultValue <> "false" Then range = (range & " (" & p.DefaultValue & ")").Trim()
                sb.Append("          <dt><code>").Append(HtmlText(p.Spelling)).Append("</code>")
                If range <> "" Then sb.Append(" <code>").Append(HtmlText(range)).Append("</code>")
                sb.Append("</dt><dd>").Append(HtmlText(meaning)).Append("</dd>").Append(vbLf)
            Next
            sb.Append("        </dl>").Append(vbLf)
            sb.Append("      </div>").Append(vbLf)
            sb.Append("    </details>").Append(vbLf)
        Next
        sb.Append("  </div>").Append(vbLf).Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function LegendHtml(dict As Dictionary(Of String, String)) As String
        Dim sb As New StringBuilder()
        sb.Append("        <dl class=""facts states"">").Append(vbLf)
        For Each st In DiskPageDialogs.HelpLegendStates
            sb.Append("          <dt>").Append(HtmlText(T(dict, DiskPageDialogs.StateWordKey(st)))).Append("</dt><dd>").Append(HtmlText(T(dict, DiskPageDialogs.LegendKey(st)))).Append("</dd>").Append(vbLf)
        Next
        sb.Append("        </dl>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function KeysHtml(dict As Dictionary(Of String, String)) As String
        Dim sb As New StringBuilder()
        sb.Append("        <dl class=""facts keys"">").Append(vbLf)
        For Each s In DiskShortcuts.All
            sb.Append("          <dt>").Append(Kbd(DiskShortcuts.KeyText(s.ChordKey, s.Modifiers))).Append("</dt><dd>").Append(HtmlText(T(dict, s.LabelKey))).Append("</dd>").Append(vbLf)
        Next
        sb.Append("        </dl>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function RelatedHtml(r As HelpLinkDef, dict As Dictionary(Of String, String)) As String
        Dim href As String
        Dim pill As String
        Select Case r.Kind
            Case "window"
                href = r.Target & ".html"
                pill = "<span class=""pill"">" & HtmlText(T(dict, "help_ui_pill_window")) & "</span>"
            Case "site"
                href = Links.Site & r.Target
                pill = "<span class=""pill gold"">" & HtmlText(T(dict, "help_ui_pill_site")) & "</span>"
            Case "sibling"
                href = r.Target
                pill = "<span class=""pill gold"">" & HtmlText(T(dict, "help_ui_pill_sibling")) & "</span>"
            Case Else
                href = r.Target
                pill = "<span class=""pill gold"">" & HtmlText(T(dict, "help_ui_pill_portal")) & "</span>"
        End Select
        Return "    <li><a href=""" & HtmlText(href) & """><b>" & HtmlText(T(dict, r.TitleKey)) & "</b>" & pill & "<small>" & HtmlText(T(dict, r.NoteKey)) & "</small></a></li>" & vbLf
    End Function

    Public Function RenderIndex(lang As String, dict As Dictionary(Of String, String), stamp As String) As String
        Dim title = T(dict, "help_ix_title")
        Dim sb As New StringBuilder()
        sb.Append(Head(lang, title, dict))
        sb.Append("<body class=""help"">").Append(vbLf)
        sb.Append("<main class=""container"">").Append(vbLf).Append(vbLf)
        sb.Append("  <header class=""hero"">").Append(vbLf)
        sb.Append("    <p class=""kicker"">").Append(HtmlText(T(dict, "help_ui_kind_index"))).Append("</p>").Append(vbLf)
        sb.Append(TitleRow(title))
        sb.Append("    <p class=""lead"">").Append(HtmlText(T(dict, "help_ix_lead"))).Append("</p>").Append(vbLf)
        sb.Append("  </header>").Append(vbLf).Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ix_main"))).Append("</h2>").Append(vbLf)
        sb.Append("  <ul class=""related"">").Append(vbLf)
        For Each p In HelpContent.Pages.Where(Function(x) x.Capture.StartsWith("shell", StringComparison.Ordinal))
            sb.Append(RelatedHtml(New HelpLinkDef("window", p.Id, p.TitleKey, IndexNoteKey(p)), dict))
        Next
        sb.Append("  </ul>").Append(vbLf).Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ix_disks"))).Append("</h2>").Append(vbLf)
        sb.Append("  <ul class=""related"">").Append(vbLf)
        For Each p In HelpContent.Pages.Where(Function(x) x.Capture.StartsWith("disk-manager", StringComparison.Ordinal))
            sb.Append(RelatedHtml(New HelpLinkDef("window", p.Id, p.TitleKey, IndexNoteKey(p)), dict))
        Next
        sb.Append("  </ul>").Append(vbLf).Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_cmdr_title"))).Append("</h2>").Append(vbLf)
        sb.Append("  <ul class=""related"">").Append(vbLf)
        For Each p In CommanderHelpContent.Pages
            sb.Append(RelatedHtml(New HelpLinkDef("window", p.Id, p.TitleKey, p.ForKey), dict))
        Next
        sb.Append("  </ul>").Append(vbLf).Append(vbLf)

        sb.Append("  <h2>").Append(HtmlText(T(dict, "help_ix_site"))).Append("</h2>").Append(vbLf)
        sb.Append("  <ul class=""related"">").Append(vbLf)
        sb.Append(RelatedHtml(New HelpLinkDef("site", "guides/", "help_ix_guides_title", "help_ix_guides_note"), dict))
        sb.Append(RelatedHtml(New HelpLinkDef("site", "guides/support.html", "help_rel_support_title", "help_rel_support_note"), dict))
        sb.Append(RelatedHtml(New HelpLinkDef("site", "privacy.html", "help_rel_privacy_title", "help_rel_privacy_note"), dict))
        sb.Append("  </ul>").Append(vbLf).Append(vbLf)

        sb.Append("  <footer class=""help-foot"">").Append(vbLf)
        sb.Append("    <span>").Append(HtmlText(Localization.Format(T(dict, "help_ui_captured"), VersionOf(stamp), DateOf(stamp)))).Append("</span>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText(Links.Site & "guides/support.html")).Append(""">").Append(HtmlText(T(dict, "help_ui_support"))).Append("</a>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText(Links.Issues)).Append(""">").Append(HtmlText(T(dict, "help_ui_issues"))).Append("</a>").Append(vbLf)
        sb.Append("    <a href=""").Append(HtmlText("mailto:" & ContactEmail)).Append(""">").Append(HtmlText(ContactEmail)).Append("</a>").Append(vbLf)
        sb.Append("  </footer>").Append(vbLf)
        sb.Append("</main>").Append(vbLf)
        sb.Append("<script src=""../uikit/sza-uikit.js""></script>").Append(vbLf)
        sb.Append("</body>").Append(vbLf)
        sb.Append("</html>").Append(vbLf)
        Return sb.ToString()
    End Function

    Private Function IndexNoteKey(p As HelpPageDef) As String
        Select Case p.Id
            Case "job-page" : Return "help_rel_jobpage_note"
            Case "command" : Return "help_rel_command_note"
            Case "history" : Return "help_rel_history_note"
            Case "settings" : Return "help_rel_settings_note"
            Case "about" : Return "help_rel_about_note"
        End Select
        Return "help_ix_dm_note"
    End Function

End Module
