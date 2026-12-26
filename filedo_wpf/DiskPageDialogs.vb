Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Page-style dialogs on Sza.UiKit ReportDialog (DiskPageDialog base, DiskAutostartDialog,
' DiskHelpDialog, DiskWelcomeDialog). Ports filedo_win_vb/DiskAutostartDialog.vb and DiskHelp.vb.
Public Module DiskPageDialogs

    Public Enum DiskWelcomeAnswer
        NotNow
        CreateDisk
        AddExisting
        OpenGuide
    End Enum

    Public ReadOnly HelpLegendStates As DiskRowState() = {
        DiskRowState.Mounted, DiskRowState.Unsaved, DiskRowState.ServerGone, DiskRowState.Image,
        DiskRowState.NotMounted, DiskRowState.Unclean, DiskRowState.Missing, DiskRowState.Different,
        DiskRowState.Unreadable, DiskRowState.Busy
    }

    Public Function LegendKey(state As DiskRowState) As String
        Return "vd_help_state_" & state.ToString().ToLowerInvariant()
    End Function

    Public Function StateWordKey(state As DiskRowState) As String
        Select Case state
            Case DiskRowState.Mounted : Return "vd_mgr_state_mounted"
            Case DiskRowState.Unsaved : Return "vd_help_state_unsaved_word"
            Case DiskRowState.ServerGone : Return "vd_mgr_state_server_gone"
            Case DiskRowState.Image : Return "vd_mgr_state_image"
            Case DiskRowState.NotMounted : Return "vd_mgr_state_not_mounted"
            Case DiskRowState.Unclean : Return "vd_mgr_state_unclean"
            Case DiskRowState.Missing : Return "vd_mgr_state_missing"
            Case DiskRowState.Different : Return "vd_mgr_state_different"
            Case DiskRowState.Unreadable : Return "vd_mgr_state_unreadable"
        End Select
        Return "vd_mgr_state_busy_other"
    End Function

    Public Function CreatePageReportDialog(id As String, title As String, summary As String,
                                           sections As ReportSection(),
                                           Optional commands As KitCommand() = Nothing,
                                           Optional table As ListSpec = Nothing,
                                           Optional answers As DialogAnswer() = Nothing,
                                           Optional closeCaption As String = Nothing) As ReportDialog
        Dim closeWord = If(String.IsNullOrEmpty(closeCaption), Localization.T("shell_btn_close"), closeCaption)
        Dim finalAnswers = If(answers, {
            New DialogAnswer("close", closeWord, AnswerRole.Cancel) With {
                .Glyph = "nav.close",
                .IsDefault = True
            }
        })
        Return New ReportDialog(id, title, summary) With {
            .Severity = Tone.Info,
            .Width = DialogWidth.Wide,
            .Sections = If(table IsNot Nothing, Nothing, If(sections, Array.Empty(Of ReportSection)())),
            .Commands = commands,
            .Table = table,
            .Answers = finalAnswers
        }
    End Function

    ' ---- DiskAutostartDialog ----

    Public NotInheritable Class AutostartLogonRow
        Public Property Record As DiskRecord
        Public Property Name As String = ""
        Public Property StatusText As String = ""
        Public Property Action As DiskAction
        Public Property ActionCaption As String = ""
        Public Property RefusalReason As String = ""
    End Class

    Public Function BuildAutostartDialog(dict As Dictionary(Of String, String), ownerHandle As IntPtr,
                                         recordsFn As Func(Of List(Of DiskRecord)),
                                         guardFn As Func(Of DiskGuardState),
                                         performFn As Action(Of DiskAction, List(Of DiskRecord)),
                                         guardRunFn As Action(Of Boolean)) As ReportDialog
        Dim rows = If(recordsFn IsNot Nothing, If(recordsFn(), New List(Of DiskRecord)()), New List(Of DiskRecord)())
        Dim guard = If(guardFn IsNot Nothing, guardFn(), Nothing)
        Dim guardOn = guard IsNot Nothing AndAlso guard.Installed

        Dim logonSummary = If(rows.Count = 0, T(dict, "vd_auto_logon_none"),
                              Localization.Format(T(dict, "vd_auto_logon_count_fmt"), rows.Count))

        Dim logonLines As New List(Of ReportLine) From {
            New ReportLine(T(dict, "vd_auto_logon_title"), logonSummary),
            New ReportLine("", T(dict, "vd_auto_logon_intro"))
        }

        Dim ctx As New DiskContext With {.Packaged = False}
        Dim tableItems As New List(Of AutostartLogonRow)()
        For Each r In rows
            Dim name = If(r.Name <> "", r.Name, r.BaseName)
            Dim switchingOn = Not r.AutoMount
            Dim act = If(switchingOn, DiskAction.AutoOn, DiskAction.AutoOff)
            Dim why = DiskStates.WhyNot(act, r, DiskStates.StateOf(r, ""), ctx)
            Dim reasonText = If(why = "", "", T(dict, why))
            tableItems.Add(New AutostartLogonRow With {
                .Record = r,
                .Name = name,
                .StatusText = T(dict, DiskAutostart.RowWordKey(r)),
                .Action = act,
                .ActionCaption = T(dict, DiskStates.LabelKey(act, Nothing)),
                .RefusalReason = reasonText
            })
        Next

        Dim logonTable As New ListSpec(Of AutostartLogonRow)(
            "autostart-logon-rows",
            Function(item) item.Record.Key,
            Function(ct) Task.FromResult(Of IReadOnlyList(Of AutostartLogonRow))(tableItems)) With {
            .Empty = Function() New EmptyState(T(dict, "vd_auto_logon_none")) With {.Glyph = DiskGlyphs.AutoMount},
            .Columns = {
                New ListColumn(Of AutostartLogonRow)("name", T(dict, "vd_col_name"), Function(item) item.Name) With {.MinWidth = 140, .Required = True},
                New ListColumn(Of AutostartLogonRow)("state", T(dict, "vd_col_state"), Function(item) item.StatusText) With {.MinWidth = 130},
                New ListColumn(Of AutostartLogonRow)("note", T(dict, "vd_auto_notes_title"), Function(item) item.RefusalReason) With {.Weight = 1.5, .MinWidth = 160}
            },
            .Commands = {
                New KitCommand("toggle-logon", T(dict, "vd_mgr_act_auto_on"),
                               Function(c)
                                   Dim sel = TryCast(c.SelectedRows.FirstOrDefault(), AutostartLogonRow)
                                   If sel IsNot Nothing AndAlso performFn IsNot Nothing Then
                                       performFn(sel.Action, New List(Of DiskRecord) From {sel.Record})
                                   End If
                                   Return Task.CompletedTask
                               End Function) With {
                    .Glyph = DiskGlyphs.AutoMount,
                    .NeedsSelection = True,
                    .SingleSelection = True,
                    .Place = CommandPlace.Bar Or CommandPlace.RowMenu,
                    .CanRun = Function(c)
                                  Dim sel = TryCast(c.SelectedRows.FirstOrDefault(), AutostartLogonRow)
                                  Return sel IsNot Nothing AndAlso sel.RefusalReason = ""
                              End Function,
                    .DisabledReason = Function(c)
                                          Dim sel = TryCast(c.SelectedRows.FirstOrDefault(), AutostartLogonRow)
                                          Return If(sel Is Nothing, T(dict, "vd_mgr_why_no_selection"), sel.RefusalReason)
                                      End Function
                }
            }
        }

        Dim guardLines As New List(Of ReportLine) From {
            New ReportLine(T(dict, "vd_auto_guard_title"), T(dict, DiskAutostart.GuardWordKey(guard)))
        }
        For Each line In DiskAutostart.GuardRunLines(guard, dict)
            guardLines.Add(New ReportLine("", line))
        Next

        Dim notesLines As ReportLine() = {
            New ReportLine("", T(dict, "vd_auto_note_consent")),
            New ReportLine("", T(dict, "vd_auto_note_signout")),
            New ReportLine("", T(dict, "vd_auto_note_encrypted")),
            New ReportLine("", T(dict, "vd_auto_note_uninstall"))
        }

        Dim guardCmdCaption = T(dict, If(guardOn, "vd_mgr_btn_turn_off", "vd_mgr_btn_turn_on"))
        Dim guardCmd As New KitCommand("guard-switch", guardCmdCaption,
                                       Function(c)
                                           Dim turnOn = Not guardOn
                                           Dim titleKey = If(turnOn, "vd_auto_switch_on_title", "vd_auto_switch_off_title")
                                           Dim textKey = If(turnOn, "vd_auto_switch_on_text", "vd_auto_switch_off_text")
                                           Dim goKey = If(turnOn, "vd_mgr_btn_turn_on", "vd_mgr_btn_turn_off")
                                           If WpfShellDialogs.Ask(ownerHandle, "autostart-guard-confirm",
                                                                  T(dict, titleKey), T(dict, textKey),
                                                                  {T(dict, goKey), T(dict, "shell_btn_cancel")},
                                                                  1, 0, -1, {DiskGlyphs.AutoMount, "action.cancel"}) = 0 Then
                                               guardRunFn?.Invoke(turnOn)
                                           End If
                                           Return Task.CompletedTask
                                       End Function) With {
            .Glyph = DiskGlyphs.AutoMount,
            .Place = CommandPlace.Bar
        }

        Dim summaryParts As New List(Of String) From {
            T(dict, "vd_auto_intro"),
            T(dict, "vd_auto_logon_title") & ": " & logonSummary & Environment.NewLine & T(dict, "vd_auto_logon_intro"),
            T(dict, "vd_auto_guard_title") & ": " & T(dict, DiskAutostart.GuardWordKey(guard)) &
            If(guardLines.Count > 1, Environment.NewLine & String.Join(Environment.NewLine, guardLines.Skip(1).Select(Function(l) l.Value)), ""),
            T(dict, "vd_auto_notes_title") & Environment.NewLine & String.Join(Environment.NewLine, notesLines.Select(Function(l) "- " & l.Value))
        }

        Return CreatePageReportDialog("disk-autostart",
                                      T(dict, "vd_auto_title"),
                                      String.Join(Environment.NewLine & Environment.NewLine, summaryParts),
                                      Nothing,
                                      commands:={guardCmd},
                                      table:=logonTable)
    End Function

    Public Sub ShowAutostartDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String),
                                    recordsFn As Func(Of List(Of DiskRecord)),
                                    guardFn As Func(Of DiskGuardState),
                                    performFn As Action(Of DiskAction, List(Of DiskRecord)),
                                    guardRunFn As Action(Of Boolean))
        Dim spec = BuildAutostartDialog(dict, ownerHandle, recordsFn, guardFn, performFn, guardRunFn)
        KitDialogs.Show(ownerHandle, spec)
    End Sub

    ' ---- DiskHelpDialog ----

    Public Function BuildHelpDialog(dict As Dictionary(Of String, String), packaged As Boolean,
                                    ownerHandle As IntPtr) As ReportDialog
        Dim sections As New List(Of ReportSection)()
        If packaged Then
            sections.Add(New ReportSection(T(dict, "vd_help_heading"), {
                New ReportLine("", T(dict, "vd_welcome_packaged")) With {.Tone = Tone.Info}
            }))
        End If

        Dim stateLines As New List(Of ReportLine)(HelpLegendStates.Length)
        For Each st In HelpLegendStates
            stateLines.Add(New ReportLine(T(dict, StateWordKey(st)), T(dict, LegendKey(st))) With {
                .Tone = DiskStates.ToneOf(st)
            })
        Next
        sections.Add(New ReportSection(T(dict, "vd_help_states_title"), stateLines.ToArray()))

        Dim keyLines As New List(Of ReportLine)()
        For Each kv In DiskShortcuts.HelpRows()
            keyLines.Add(New ReportLine(kv.Key, T(dict, kv.Value)))
        Next
        sections.Add(New ReportSection(T(dict, "vd_help_keys_title"), keyLines.ToArray()))

        sections.Add(New ReportSection(T(dict, "vd_help_notes_title"), {
            New ReportLine("", T(dict, "vd_share_help")),
            New ReportLine("", T(dict, "vd_help_state_fms")),
            New ReportLine("", T(dict, "vd_mgr_close_mounted")),
            New ReportLine("", T(dict, "vd_help_note_uac")),
            New ReportLine("", T(dict, "vd_help_note_autostart")),
            New ReportLine("", T(dict, "vd_facts_obfuscated")),
            New ReportLine("", T(dict, "vd_facts_encrypted")),
            New ReportLine("", T(dict, "vd_mgr_detail_open_while_mounted"))
        }))

        Dim cmds As New List(Of KitCommand) From {
            New KitCommand("link-fms", T(dict, "vd_share_install"),
                           Function(c)
                               Links.Open(ownerHandle, Links.FMSInstall)
                               Return Task.CompletedTask
                           End Function) With {.Glyph = DiskGlyphs.OpenExternal, .Place = CommandPlace.More}
        }
        For Each kv In DiskHelpLinks.All
            Dim url = kv.Value
            cmds.Add(New KitCommand("link-" & kv.Key, T(dict, kv.Key),
                                    Function(c)
                                        Links.Open(ownerHandle, url)
                                        Return Task.CompletedTask
                                    End Function) With {.Glyph = DiskGlyphs.OpenExternal, .Place = CommandPlace.More})
        Next

        Return CreatePageReportDialog("disk-help",
                                      T(dict, "vd_help_title"),
                                      T(dict, "vd_help_heading") & Environment.NewLine & T(dict, "vd_help_intro"),
                                      sections.ToArray(),
                                      commands:=cmds.ToArray())
    End Function

    Private _helpHeightCapRegistered As Boolean = False

    Public Function HelpDialogHeightCap(workAreaHeight As Double) As Double
        If workAreaHeight <= 0 OrElse Double.IsNaN(workAreaHeight) OrElse Double.IsInfinity(workAreaHeight) Then Return 680.0
        Return Math.Max(360.0, Math.Min(680.0, Math.Round(workAreaHeight * 0.72)))
    End Function

    Private Sub EnsureHelpDialogHeightCap()
        If _helpHeightCapRegistered Then Return
        _helpHeightCapRegistered = True
        EventManager.RegisterClassHandler(GetType(Window), FrameworkElement.LoadedEvent,
                                          New RoutedEventHandler(AddressOf OnDialogWindowLoaded))
    End Sub

    Private Sub OnDialogWindowLoaded(sender As Object, e As RoutedEventArgs)
        Dim w = TryCast(sender, Window)
        If w Is Nothing OrElse Not String.Equals(AutomationProperties.GetAutomationId(w), "disk-help", StringComparison.Ordinal) Then Return
        Dim wa = SystemParameters.WorkArea
        Dim cap = HelpDialogHeightCap(wa.Height)
        If w.ActualHeight <= cap Then Return
        w.SizeToContent = SizeToContent.Manual
        w.Height = cap
        Dim targetTop = wa.Top + (wa.Height - cap) / 2.0
        If w.Owner IsNot Nothing AndAlso w.Owner.IsVisible AndAlso Not Double.IsNaN(w.Owner.Top) AndAlso w.Owner.ActualHeight > 0 Then
            targetTop = w.Owner.Top + (w.Owner.ActualHeight - cap) / 2.0
        End If
        Dim minTop = wa.Top + 16.0
        Dim maxTop = Math.Max(minTop, wa.Bottom - cap - 16.0)
        w.Top = Math.Max(minTop, Math.Min(maxTop, Math.Round(targetTop)))
    End Sub

    Public Sub ShowHelpDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String), packaged As Boolean)
        EnsureHelpDialogHeightCap()
        KitDialogs.Show(ownerHandle, BuildHelpDialog(dict, packaged, ownerHandle))
    End Sub

    ' ---- DiskWelcomeDialog ----

    Public Function BuildWelcomeDialog(dict As Dictionary(Of String, String), packaged As Boolean) As QuestionDialog
        Dim paragraphs As String() = {
            T(dict, "vd_welcome_what"),
            T(dict, "vd_facts_obfuscated"),
            T(dict, "vd_facts_encrypted"),
            T(dict, If(packaged, "vd_welcome_packaged", "vd_help_note_uac")) &
                If(packaged, "", " " & T(dict, "vd_mgr_close_mounted")),
            T(dict, "vd_welcome_hint")
        }
        Dim message = String.Join(Environment.NewLine & Environment.NewLine, paragraphs)

        Return New QuestionDialog("disk-welcome", T(dict, "vd_welcome_title"), message) With {
            .Severity = Tone.Info,
            .Width = DialogWidth.Wide,
            .Answers = {
                New DialogAnswer("create", T(dict, "vd_welcome_create"), AnswerRole.Affirmative) With {
                    .Glyph = DiskGlyphs.CreateDisk,
                    .IsDefault = True
                },
                New DialogAnswer("add", T(dict, "vd_welcome_add"), AnswerRole.Other) With {
                    .Glyph = DiskGlyphs.For(DiskAction.AddToList)
                },
                New DialogAnswer("guide", T(dict, "vd_welcome_guide"), AnswerRole.Other) With {
                    .Glyph = DiskGlyphs.OpenExternal
                },
                New DialogAnswer("later", T(dict, "vd_welcome_later"), AnswerRole.Cancel) With {
                    .Glyph = "action.cancel"
                }
            }
        }
    End Function

    Public Function ShowWelcomeDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String), packaged As Boolean) As DiskWelcomeAnswer
        Dim outcome = KitDialogs.Show(ownerHandle, BuildWelcomeDialog(dict, packaged))
        If outcome Is Nothing Then Return DiskWelcomeAnswer.NotNow
        Select Case If(outcome.AnswerId, "")
            Case "create" : Return DiskWelcomeAnswer.CreateDisk
            Case "add" : Return DiskWelcomeAnswer.AddExisting
            Case "guide" : Return DiskWelcomeAnswer.OpenGuide
            Case Else : Return DiskWelcomeAnswer.NotNow
        End Select
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.Multiline(Localization.T(key))
    End Function

End Module
