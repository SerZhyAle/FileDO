Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Threading
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe

' `ui-showcase capture --out <folder>` (legacy `--capture-ui-showcase <folder>`): unified UI showcase
' over Sza.UiKit.Probe (UI-SIZING, BUTTONS, BOOLEAN-OPTION, COLLAPSIBLE-GROUP, SETTINGS-NAVIGATION).
' Renders the 18 risk-based combinations off-screen to showcase-*.png and dialog-*.png, measures layout &
' contrast with LayoutProbe + PageRenderer, writes geometry.csv + summary.txt (zero System.Drawing).
Public Module Showcase

    Private NotInheritable Class Combo
        Friend ReadOnly Id As String
        Friend ReadOnly Palette As String
        Friend ReadOnly Scale As Double
        Friend ReadOnly TextScale As Double
        Friend ReadOnly Lang As String
        Friend ReadOnly Narrow As Boolean

        Friend Sub New(palette As String, scale As Double, textScale As Double, lang As String, narrow As Boolean)
            Me.Palette = palette
            Me.Scale = scale
            Me.TextScale = textScale
            Me.Lang = lang
            Me.Narrow = narrow
            Id = palette & "-s" & Num(scale) & "-t" & Num(textScale) & "-" & lang & "-" & If(narrow, "narrow", "wide")
        End Sub
    End Class

    Private Const WideWidth As Integer = 960
    Private Const NarrowWidth As Integer = 360
    Private Const SampleHeight As Integer = 760
    Private Const MinScale As Double = 0.85
    Private Const MaxScale As Double = 2.0

    Private Function Combos() As List(Of Combo)
        Dim list As New List(Of Combo)()
        ' Baseline: all 5 languages at ordinary size, light, wide.
        For Each lang In Localization.Languages
            list.Add(New Combo("light", 1.0, 1.0, lang, False))
        Next
        ' Palettes.
        list.Add(New Combo("dark", 1.0, 1.0, "en", False))
        list.Add(New Combo("contrast", 1.0, 1.0, "en", False))
        ' Interface scales, compact to huge.
        For Each s In New Double() {MinScale, 1.25, 1.5, MaxScale}
            list.Add(New Combo("light", s, 1.0, "en", False))
        Next
        ' Independent text enlargement and narrow width.
        list.Add(New Combo("light", 1.0, 1.5, "en", False))
        list.Add(New Combo("light", 1.0, 1.0, "en", True))
        ' Risky combinations: longest translations large/narrow, dark narrow, compact narrow, contrast+text.
        list.Add(New Combo("light", MaxScale, 1.5, "de", True))
        list.Add(New Combo("dark", 1.0, 1.0, "fr", True))
        list.Add(New Combo("light", MinScale, 1.0, "ru", True))
        list.Add(New Combo("contrast", 1.5, 1.5, "uk", False))
        list.Add(New Combo("dark", MaxScale, 1.0, "de", False))
        Return list
    End Function

    Public Function Run(folder As String) As Integer
        If SynchronizationContext.Current Is Nothing Then
            SynchronizationContext.SetSynchronizationContext(New DispatcherSynchronizationContext(Dispatcher.CurrentDispatcher))
        End If
        If String.IsNullOrWhiteSpace(folder) Then
            Console.WriteLine("ui-showcase: FAIL (output folder required)")
            Return 1
        End If
        Directory.CreateDirectory(folder)

        Dim rows As New List(Of String) From {"combo,palette,scale,text,lang,width,dpi,kind,name,check,value,need,result"}
        Dim failures As New List(Of String)()
        Dim failed = False
        Dim shots = 0
        Dim dpiSeen = 96

        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedPkg = PackagingInfo.OverrideForTest
        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
            PackagingInfo.OverrideForTest = False
            FileDoKitHost.EnsureKitSession(host, ownsHost)

            For Each c In Combos()
                Try
                    ApplyCombo(host, c)
                    Dim scene = SceneFor(c)
                    Dim spec = BuildShowcaseWindowSpec(host, c.Narrow)
                    Dim pagePath = Path.Combine(folder, "showcase-" & c.Id & ".png")
                    Dim rendered = PageRenderer.RenderPage(spec, "showcase", scene, host)
                    rendered.SavePng(pagePath)
                    dpiSeen = Math.Max(96, CInt(Math.Round(rendered.DpiScale * 96.0)))
                    Console.WriteLine(pagePath)
                    shots += 1

                    Dim pageFaults = LayoutProbe.Check(spec, "showcase", scene, host)
                    RecordLayoutMeasurements(rows, failures, c, dpiSeen, "page", rendered, pageFaults)
                    MeasureContrast(rows, failures, c, dpiSeen)

                    Dim dict = Localization.GetDict(c.Lang)
                    Dim dlgSpec = DestructiveDialogs.CleanTestFiles(dict, "D:\Test")
                    Dim dlgPath = Path.Combine(folder, "dialog-" & c.Id & ".png")
                    Dim dlgRendered = PageRenderer.RenderDialog(dlgSpec, scene, host)
                    dlgRendered.SavePng(dlgPath)
                    Console.WriteLine(dlgPath)
                    shots += 1

                    Dim dlgFaults = LayoutProbe.CheckDialog(dlgSpec, scene, host)
                    RecordLayoutMeasurements(rows, failures, c, dpiSeen, "dialog", dlgRendered, dlgFaults)
                Catch ex As Exception
                    failed = True
                    failures.Add(c.Id & ": " & ex.GetType().Name)
                    ShellLog.Write("ui-showcase " & c.Id, ex)
                    Console.Error.WriteLine("showcase failed: " & c.Id & " (" & ex.GetType().Name & ", see the shell log)")
                End Try
            Next

            File.WriteAllLines(Path.Combine(folder, "geometry.csv"), rows.ToArray(), New UTF8Encoding(False))
            Dim summary As New List(Of String) From {
                "ui-showcase: " & If(failed OrElse failures.Count > 0, "FAIL", "PASS"),
                "combinations " & Combos().Count.ToString(CultureInfo.InvariantCulture) &
                ", pictures " & shots.ToString(CultureInfo.InvariantCulture) &
                ", measurements " & (rows.Count - 1).ToString(CultureInfo.InvariantCulture) &
                ", failed " & failures.Count.ToString(CultureInfo.InvariantCulture) &
                ", dpi " & dpiSeen.ToString(CultureInfo.InvariantCulture)
            }
            summary.AddRange(failures)
            File.WriteAllLines(Path.Combine(folder, "summary.txt"), summary.ToArray(), New UTF8Encoding(False))
            Console.WriteLine(summary(0) & " (" & summary(1) & ")")
        Catch ex As Exception
            failed = True
            ShellLog.Write("ui-showcase", ex)
            Console.Error.WriteLine("showcase failed (" & ex.GetType().Name & ", see the shell log)")
        Finally
            If host IsNot Nothing Then
                host.ThemeOverride = Nothing
                host.HighContrastOverride = Nothing
                If ownsHost Then host.Dispose()
            End If
            PackagingInfo.OverrideForTest = savedPkg
            ShellSettings.ValuesForTest = savedValues
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
        End Try
        Return If(failed OrElse failures.Count > 0, 1, 0)
    End Function

    Private Sub ApplyCombo(host As FileDoKitHost, c As Combo)
        ShellSettings.LanguageOverride = c.Lang
        Localization.ResetShellDict()
        Select Case c.Palette
            Case "dark"
                host.ThemeOverride = "dark"
                host.HighContrastOverride = False
            Case "contrast"
                host.ThemeOverride = "light"
                host.HighContrastOverride = True
            Case Else
                host.ThemeOverride = "light"
                host.HighContrastOverride = False
        End Select
    End Sub

    Private Function SceneFor(c As Combo) As ProbeScene
        Dim w = If(c.Narrow, NarrowWidth, WideWidth)
        Dim scalePct = Math.Max(100, CInt(Math.Round(c.Scale * 100.0)))
        Return New ProbeScene With {
            .Language = c.Lang,
            .ScalePercent = 100,
            .InterfacePercent = scalePct,
            .TextPercent = CInt(Math.Round(c.TextScale * 100.0)),
            .Profile = If(c.Scale <= 1.0, KitProfile.Compact, KitProfile.Ordinary),
            .Theme = c.Palette,
            .SetId = "unpackaged",
            .Size = w.ToString(CultureInfo.InvariantCulture) & "x" & SampleHeight.ToString(CultureInfo.InvariantCulture)
        }
    End Function

    Private Function BuildShowcaseWindowSpec(host As FileDoKitHost, narrow As Boolean) As WindowSpec
        Dim noopCmd = Function(ctx As CommandContext) As Task
                          Return Task.CompletedTask
                      End Function

        Dim buttonGroup As New SettingGroup("showcase-buttons", Localization.T("shell_settings_theme")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.Auto,
            .Rows = {
                New ActionSetting("btn-ranks", Localization.T("shell_run")) With {
                    .Description = Localization.T("shell_copy_cmd_hint"),
                    .Commands = {
                        New KitCommand("cmd-primary", Localization.T("shell_run"), noopCmd) With {.Rank = CommandRank.Primary, .Glyph = "action.confirm"},
                        New KitCommand("cmd-standard", Localization.T("shell_copy_cmd"), noopCmd) With {.Rank = CommandRank.Normal, .Glyph = "action.copy"},
                        New KitCommand("cmd-destructive", Localization.T("shell_btn_clean_remove"), noopCmd) With {.Rank = CommandRank.Destructive, .Glyph = "action.delete"}
                    }
                },
                New BoolSetting("opt-on", Localization.T("settings_history")) With {
                    .Description = Localization.T("shell_settings_history_hint"),
                    .Read = Function() True,
                    .Write = Sub(v)
                             End Sub
                },
                New BoolSetting("opt-off", Localization.T("settings_minimize_tray")) With {
                    .Description = Localization.T("settings_minimize_hint"),
                    .EnabledWhen = Function() False,
                    .Read = Function() False,
                    .Write = Sub(v)
                             End Sub
                }
            }
        }

        Dim openGroup As New SettingGroup("showcase-open", Localization.T("settings_appearance")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ChoiceSetting("theme-sample", Localization.T("shell_settings_theme")) With {
                    .Choices = Function() {
                        New ChoiceItem("auto", Localization.T("shell_theme_auto")),
                        New ChoiceItem("light", Localization.T("shell_theme_light")),
                        New ChoiceItem("dark", Localization.T("shell_theme_dark"))
                    },
                    .Read = Function() "light",
                    .Write = Sub(v)
                             End Sub
                }
            }
        }

        Dim shutGroup As New SettingGroup("showcase-shut", Localization.T("settings_group_startup")) With {
            .InitiallyOpen = False,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("hidden-sample", Localization.T("settings_notify")) With {
                    .Read = Function() True,
                    .Write = Sub(v)
                             End Sub
                }
            }
        }

        Dim showcasePage As New SettingsPage With {
            .Groups = {buttonGroup, openGroup, shutGroup}
        }

        Dim showcaseNode As New PageNode("showcase", Localization.T("rail_job_settings"), "app.settings") With {
            .Content = Function() showcasePage
        }
        Dim nav As NavTree
        If narrow Then
            nav = NavTree.Single(showcaseNode)
        Else
            nav = New NavTree With {
                .Sections = {
                    New NavSection("showcase-rail", "") With {
                        .Collapsible = False,
                        .Entries = {
                            showcaseNode,
                            New PageNode("rail_job_command", Localization.T("rail_job_command"), "app.command-line") With {
                                .Content = Function() showcasePage
                            },
                            New PageNode("rail_job_history", Localization.T("rail_job_history"), "content.history") With {
                                .Content = Function() HistoryPageSpec.Build(host)
                            },
                            New PageNode("rail_job_about", Localization.T("rail_job_about"), "app.info") With {
                                .Content = Function() AboutPageSpec.Build(host)
                            }
                        }
                    }
                }
            }
        End If

        Return New WindowSpec("filedo.showcase", Function() Localization.T("app_title"), Function() nav) With {
            .Kind = If(narrow, WindowKind.SinglePage, WindowKind.Shell),
            .DefaultWidth = If(narrow, NarrowWidth, WideWidth),
            .DefaultHeight = SampleHeight,
            .FirstPage = "showcase"
        }
    End Function

    Private Sub RecordLayoutMeasurements(rows As List(Of String), failures As List(Of String),
                                         c As Combo, dpiSeen As Integer, kind As String,
                                         rendered As RenderedPage, faults As IReadOnlyList(Of ProbeFault))
        Dim hasImage = rendered IsNot Nothing AndAlso rendered.PixelWidth > 0 AndAlso rendered.PixelHeight > 0
        AddRow(rows, failures, c, dpiSeen, kind, "image", "rendered",
               If(hasImage, $"{rendered.PixelWidth}x{rendered.PixelHeight}", "empty"), "> 0x0", hasImage)

        Dim clientW = If(rendered IsNot Nothing, rendered.ClientSize.Width, 0.0)
        Dim outOfBounds = 0
        If rendered IsNot Nothing AndAlso rendered.Elements IsNot Nothing Then
            For Each el In rendered.Elements
                If el.Bounds.Right > clientW + 2.0 Then outOfBounds += 1
            Next
        End If
        AddRow(rows, failures, c, dpiSeen, kind, "width", "fits-client",
               outOfBounds.ToString(CultureInfo.InvariantCulture), "0", outOfBounds = 0)

        Dim seriousFaults = 0
        Dim faultMessages As New List(Of String)()
        If faults IsNot Nothing Then
            For Each f In faults
                ' Scrollable narrow preview at 2x scale may legitimately clip horizontal overflow only if flagged as an error;
                ' LayoutProbe checks target sizes, overlap, truncation, contrast, containment.
                seriousFaults += 1
                faultMessages.Add(f.Code.ToString() & ":" & f.ElementId)
            Next
        End If
        AddRow(rows, failures, c, dpiSeen, kind, "layout-probe", "zero-faults",
               If(seriousFaults = 0, "0", String.Join(" ", faultMessages)), "0", seriousFaults = 0)
    End Sub

    Private Sub MeasureContrast(rows As List(Of String), failures As List(Of String), c As Combo, dpiSeen As Integer)
        Dim pal = ThemePalette.Build(c.Palette = "dark", c.Palette = "contrast")
        Dim minText = If(c.Palette = "contrast", 4.5, 4.5)
        Dim checks = New Tuple(Of String, String, String, Double)() {
            Tuple.Create("text-on-window", "TextPrimary", "SurfaceWindow", minText),
            Tuple.Create("text-on-surface", "TextPrimary", "SurfaceRaised", minText),
            Tuple.Create("muted-on-surface", "TextMuted", "SurfaceRaised", 3.0),
            Tuple.Create("accent-ink", "AccentInk", "Accent", 3.0),
            Tuple.Create("danger-on-surface", "Danger", "SurfaceRaised", 3.0)
        }
        For Each item In checks
            Dim ratio = ThemePalette.ContrastRatio(pal.ColorOf(item.Item2), pal.ColorOf(item.Item3))
            AddRow(rows, failures, c, dpiSeen, "palette", item.Item1, "contrast",
                   ratio.ToString("0.00", CultureInfo.InvariantCulture),
                   ">= " & item.Item4.ToString("0.0", CultureInfo.InvariantCulture),
                   ratio >= item.Item4)
        Next
    End Sub

    Private Sub AddRow(rows As List(Of String), failures As List(Of String),
                       c As Combo, dpiSeen As Integer, kind As String, name As String,
                       check As String, value As String, need As String, pass As Boolean)
        rows.Add(String.Join(",", New String() {
            c.Id, c.Palette, Num(c.Scale), Num(c.TextScale), c.Lang,
            If(c.Narrow, "narrow", "wide"), dpiSeen.ToString(CultureInfo.InvariantCulture),
            kind, Csv(name), check, Csv(value), Csv(need), If(pass, "PASS", "FAIL")
        }))
        If Not pass Then failures.Add(c.Id & " " & kind & " " & name & " " & check & ": " & value & " (need " & need & ")")
    End Sub

    Private Function Num(v As Double) As String
        Return v.ToString("0.###", CultureInfo.InvariantCulture)
    End Function

    Private Function Csv(s As String) As String
        Dim v = If(s, "").Replace(vbCr, " ").Replace(vbLf, " ")
        If v.IndexOfAny(New Char() {","c, """"c}) >= 0 Then Return """" & v.Replace("""", """""") & """"
        Return v
    End Function

End Module
