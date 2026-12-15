Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text.Json
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Input
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Theme

' Data model and in-flow WPF preview card for duplicate cleanup (FILEDO-0293).
' Displays the active rule, counts, space to free/move, a bounded scrollable list of groups
' clearly distinguishing kept vs deleted/moved files, a shortcut to open the full list report,
' and Cancel (safe default) vs Apply cleanup (danger-toned).

Public NotInheritable Class DuplicatePreviewFile
    Public Property Path As String = ""
    Public Property Size As Long = 0
End Class

Public NotInheritable Class DuplicatePreviewGroup
    Public Property Size As Long = 0
    Public Property Keeper As DuplicatePreviewFile = New DuplicatePreviewFile()
    Public Property Victims As List(Of DuplicatePreviewFile) = New List(Of DuplicatePreviewFile)()
End Class

Public NotInheritable Class DuplicatePreviewPlan
    Public Const ExpectedSchemaVersion As Integer = 1
    Public Const MaxPreviewGroupsShown As Integer = 100

    Public Property SchemaVersion As Integer = ExpectedSchemaVersion
    Public Property RootPath As String = ""
    Public Property SelectionMode As String = ""
    Public Property RuleDescription As String = ""
    Public Property TotalFiles As Integer = 0
    Public Property Unreadable As Integer = 0
    Public Property DuplicateGroups As Integer = 0
    Public Property DuplicateFiles As Integer = 0
    Public Property DuplicateSize As Long = 0
    Public Property ReportPath As String = ""
    Public Property Groups As List(Of DuplicatePreviewGroup) = New List(Of DuplicatePreviewGroup)()

    Public Shared Function LoadFromFile(path As String) As DuplicatePreviewPlan
        If String.IsNullOrWhiteSpace(path) OrElse Not File.Exists(path) Then Return Nothing
        Try
            Dim text = File.ReadAllText(path)
            Return ParseJson(text)
        Catch ex As Exception
            ShellLog.Write("read duplicate preview plan " & path, ex)
            Return Nothing
        End Try
    End Function

    Public Shared Function ParseJson(json As String) As DuplicatePreviewPlan
        If String.IsNullOrWhiteSpace(json) Then Return Nothing
        Try
            Using doc = JsonDocument.Parse(json)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return Nothing
                Dim sv = ReadInt(root, "schemaVersion", 0)
                If sv <> ExpectedSchemaVersion Then Return Nothing

                Dim plan As New DuplicatePreviewPlan With {
                    .SchemaVersion = sv,
                    .RootPath = ReadStr(root, "rootPath"),
                    .SelectionMode = ReadStr(root, "selectionMode"),
                    .RuleDescription = ReadStr(root, "ruleDescription"),
                    .TotalFiles = ReadInt(root, "totalFiles", 0),
                    .Unreadable = ReadInt(root, "unreadable", 0),
                    .DuplicateGroups = ReadInt(root, "duplicateGroups", 0),
                    .DuplicateFiles = ReadInt(root, "duplicateFiles", 0),
                    .DuplicateSize = ReadLong(root, "duplicateSize", 0L),
                    .ReportPath = ReadStr(root, "reportPath")
                }

                Dim groupsEl As JsonElement
                If root.TryGetProperty("groups", groupsEl) AndAlso groupsEl.ValueKind = JsonValueKind.Array Then
                    For Each gEl In groupsEl.EnumerateArray()
                        If gEl.ValueKind <> JsonValueKind.Object Then Continue For
                        Dim g As New DuplicatePreviewGroup With {
                            .Size = ReadLong(gEl, "size", 0L)
                        }
                        Dim kEl As JsonElement
                        If gEl.TryGetProperty("keeper", kEl) AndAlso kEl.ValueKind = JsonValueKind.Object Then
                            g.Keeper = New DuplicatePreviewFile With {
                                .Path = ReadStr(kEl, "path"),
                                .Size = ReadLong(kEl, "size", g.Size)
                            }
                        End If
                        Dim vEl As JsonElement
                        If gEl.TryGetProperty("victims", vEl) AndAlso vEl.ValueKind = JsonValueKind.Array Then
                            For Each item In vEl.EnumerateArray()
                                If item.ValueKind <> JsonValueKind.Object Then Continue For
                                g.Victims.Add(New DuplicatePreviewFile With {
                                    .Path = ReadStr(item, "path"),
                                    .Size = ReadLong(item, "size", g.Size)
                                })
                            Next
                        End If
                        If Not String.IsNullOrEmpty(g.Keeper.Path) AndAlso g.Victims.Count > 0 Then
                            plan.Groups.Add(g)
                        End If
                    Next
                End If

                If plan.DuplicateGroups <= 0 AndAlso plan.Groups.Count > 0 Then
                    plan.DuplicateGroups = plan.Groups.Count
                End If
                Return plan
            End Using
        Catch ex As Exception
            ShellLog.Write("parse duplicate preview plan", ex)
            Return Nothing
        End Try
    End Function

    Public Shared Function FormatBytes(bytes As Long) As String
        If bytes <= 0 Then Return "0 B"
        Dim kb = 1024.0
        Dim mb = kb * 1024.0
        Dim gb = mb * 1024.0
        If bytes >= gb Then Return (bytes / gb).ToString("0.00", CultureInfo.InvariantCulture) & " GB"
        If bytes >= mb Then Return (bytes / mb).ToString("0.00", CultureInfo.InvariantCulture) & " MB"
        If bytes >= kb Then Return (bytes / kb).ToString("0.0", CultureInfo.InvariantCulture) & " KB"
        Return bytes.ToString(CultureInfo.InvariantCulture) & " B"
    End Function

    Public Shared Function RuleKeyForToken(token As String) As String
        Dim norm = If(token, "").Trim().ToLowerInvariant()
        For i = 0 To CliRules.DupRuleTokens.Length - 1
            If String.Equals(CliRules.DupRuleTokens(i), norm, StringComparison.OrdinalIgnoreCase) Then
                Return CliRules.DupRuleKeys(i)
            End If
        Next
        Return "cdrule_default"
    End Function

    Private Shared Function ReadStr(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Private Shared Function ReadInt(obj As JsonElement, name As String, fallback As Integer) As Integer
        Dim el As JsonElement
        Dim v As Integer
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt32(v) Then
            Return v
        End If
        Return fallback
    End Function

    Private Shared Function ReadLong(obj As JsonElement, name As String, fallback As Long) As Long
        Dim el As JsonElement
        Dim v As Long
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt64(v) Then
            Return v
        End If
        Return fallback
    End Function

End Class

Public NotInheritable Class PendingDuplicateCleanup
    Public Property PlanPath As String = ""
    Public Property ReportPath As String = ""
    Public Property ReportIsTemp As Boolean = True
    Public Property TargetPath As String = ""
    Public Property Action As String = "del" ' "del" or "move"
    Public Property MoveDir As String = ""
    Public Property RuleToken As String = ""
    Public Property NoHist As Boolean = False
    Public Property Plan As DuplicatePreviewPlan = Nothing

    Public Sub CleanupTempFiles()
        DeleteQuietly(PlanPath)
        If ReportIsTemp Then DeleteQuietly(ReportPath)
    End Sub

    Private Shared Sub DeleteQuietly(path As String)
        If String.IsNullOrWhiteSpace(path) Then Return
        Try
            If File.Exists(path) Then File.Delete(path)
        Catch
        End Try
    End Sub
End Class

Public NotInheritable Class WpfDuplicatePreviewPanel
    Inherits Border

    Public Event ApplyRequested()
    Public Event CancelRequested()
    Public Event OpenFullListRequested()

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _headerLabel As TextBlock
    Private ReadOnly _subtitleLabel As TextBlock
    Private ReadOnly _ruleLabel As TextBlock
    Private ReadOnly _statsLabel As TextBlock
    Private ReadOnly _unreadableLabel As TextBlock
    Private ReadOnly _emptyBox As StackPanel
    Private ReadOnly _emptyTitleLabel As TextBlock
    Private ReadOnly _emptyDetailLabel As TextBlock
    Private ReadOnly _listFrame As Border
    Private ReadOnly _listScroll As ScrollViewer
    Private ReadOnly _groupsStack As StackPanel
    Private ReadOnly _moreLabel As TextBlock
    Private ReadOnly _cancelBtn As Button
    Private ReadOnly _openListBtn As Button
    Private ReadOnly _applyBtn As Button

    Public Sub New(dict As Dictionary(Of String, String))
        _dict = dict

        BorderThickness = New Thickness(1)
        CornerRadius = New CornerRadius(6)
        Padding = New Thickness(16, 14, 16, 14)
        Margin = New Thickness(0, 0, 0, 12)
        UseLayoutRounding = True
        SnapsToDevicePixels = True
        Visibility = Visibility.Collapsed
        SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("SurfaceRaised"))
        SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))
        AutomationProperties.SetAutomationId(Me, "dup:preview-card")

        Dim root As New StackPanel() With {.Orientation = Orientation.Vertical}

        _headerLabel = WpfControlKit.MakeStepHeader(L("shell_dup_preview_title"))
        _subtitleLabel = WpfControlKit.MakeLabel("", "TextPrimary")
        _ruleLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _statsLabel = WpfControlKit.MakeLabel("", "TextPrimary", bold:=True)
        _unreadableLabel = WpfControlKit.MakeLabel("", "Warning", bold:=True)
        _unreadableLabel.Visibility = Visibility.Collapsed

        _emptyBox = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(0, 8, 0, 8),
            .Visibility = Visibility.Collapsed
        }
        Dim emptyHead As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 4)}
        Dim okGlyph As New KitGlyph() With {
            .GlyphId = "status.ok",
            .Side = 20,
            .Margin = New Thickness(0, 0, 8, 0),
            .VerticalAlignment = VerticalAlignment.Center
        }
        okGlyph.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key("Success"))
        _emptyTitleLabel = WpfControlKit.MakeLabel(L("shell_dup_preview_none_title"), "Success", bold:=True)
        _emptyTitleLabel.VerticalAlignment = VerticalAlignment.Center
        emptyHead.Children.Add(okGlyph)
        emptyHead.Children.Add(_emptyTitleLabel)
        _emptyDetailLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _emptyBox.Children.Add(emptyHead)
        _emptyBox.Children.Add(_emptyDetailLabel)

        _groupsStack = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Margin = New Thickness(8, 6, 8, 6)
        }
        _listScroll = New ScrollViewer() With {
            .Content = _groupsStack,
            .MaxHeight = 320,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
            .VerticalScrollBarVisibility = ScrollBarVisibility.Auto
        }
        _listFrame = New Border() With {
            .Child = _listScroll,
            .BorderThickness = New Thickness(1),
            .CornerRadius = New CornerRadius(4),
            .Margin = New Thickness(0, 6, 0, 6),
            .UseLayoutRounding = True
        }
        _listFrame.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("Surface"))
        _listFrame.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))

        _moreLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _moreLabel.Visibility = Visibility.Collapsed

        Dim btnRow As New WrapPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 8, 0, 0)
        }
        ' Cancel comes first and is the safe default (APP-BEHAVIOUR rule 5, BUTTONS).
        _cancelBtn = WpfControlKit.MakeGlyphButton(L("shell_btn_cancel"), "action.cancel", Nothing)
        _cancelBtn.IsDefault = True
        _cancelBtn.IsCancel = True
        AutomationProperties.SetAutomationId(_cancelBtn, "dup:preview-cancel")
        AddHandler _cancelBtn.Click, Sub() RaiseEvent CancelRequested()

        _openListBtn = WpfControlKit.MakeGlyphButton(L("shell_dup_preview_open_list"), "nav.open-external", Nothing)
        AutomationProperties.SetAutomationId(_openListBtn, "dup:preview-open-list")
        AddHandler _openListBtn.Click, Sub() RaiseEvent OpenFullListRequested()

        _applyBtn = WpfControlKit.MakeGlyphButton(L("shell_dup_preview_apply"), "action.delete", "Danger")
        _applyBtn.IsDefault = False
        AutomationProperties.SetAutomationId(_applyBtn, "dup:preview-apply")
        AddHandler _applyBtn.Click, Sub() RaiseEvent ApplyRequested()

        btnRow.Children.Add(_cancelBtn)
        btnRow.Children.Add(_openListBtn)
        btnRow.Children.Add(_applyBtn)

        For Each el As UIElement In New UIElement() {
            _headerLabel, _subtitleLabel, _ruleLabel, _statsLabel, _unreadableLabel,
            _emptyBox, _listFrame, _moreLabel, btnRow
        }
            root.Children.Add(el)
        Next
        Child = root

        AddHandler KeyDown,
            Sub(s, e)
                If e.Key = Key.Escape Then
                    e.Handled = True
                    RaiseEvent CancelRequested()
                End If
            End Sub
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Public Sub ShowPreview(pending As PendingDuplicateCleanup)
        If pending Is Nothing OrElse pending.Plan Is Nothing Then
            Visibility = Visibility.Collapsed
            Return
        End If
        Dim plan = pending.Plan
        Dim isMove = String.Equals(pending.Action, "move", StringComparison.OrdinalIgnoreCase)

        Dim ruleKey = DuplicatePreviewPlan.RuleKeyForToken(If(String.IsNullOrEmpty(plan.SelectionMode), pending.RuleToken, plan.SelectionMode))
        _ruleLabel.Text = Localization.Format(L("shell_dup_preview_rule_fmt"), L(ruleKey))

        If plan.Unreadable > 0 Then
            _unreadableLabel.Text = Localization.Format(L("shell_dup_preview_unreadable_fmt"), plan.Unreadable)
            _unreadableLabel.Visibility = Visibility.Visible
        Else
            _unreadableLabel.Visibility = Visibility.Collapsed
        End If

        _groupsStack.Children.Clear()

        If plan.DuplicateGroups <= 0 OrElse plan.Groups.Count = 0 Then
            WpfControlKit.SetCardAccent(Me, False)
            _subtitleLabel.Visibility = Visibility.Collapsed
            _statsLabel.Visibility = Visibility.Collapsed
            _emptyBox.Visibility = Visibility.Visible
            _emptyDetailLabel.Text = Localization.Format(L("shell_dup_preview_none_fmt"), plan.TotalFiles)
            _listFrame.Visibility = Visibility.Collapsed
            _moreLabel.Visibility = Visibility.Collapsed
            _applyBtn.Visibility = Visibility.Collapsed
            _applyBtn.IsEnabled = False
            _openListBtn.Visibility = If(Not pending.ReportIsTemp AndAlso Not String.IsNullOrEmpty(pending.ReportPath) AndAlso File.Exists(pending.ReportPath), Visibility.Visible, Visibility.Collapsed)
            WpfControlKit.UpdateGlyphButtonText(_cancelBtn, L("shell_btn_close"), "nav.close")
        Else
            WpfControlKit.SetCardAccent(Me, True)
            _subtitleLabel.Visibility = Visibility.Visible
            _subtitleLabel.Text = If(isMove,
                                     Localization.Format(L("shell_dup_preview_subtitle_move_fmt"), pending.MoveDir),
                                     L("shell_dup_preview_subtitle_del"))
            _statsLabel.Visibility = Visibility.Visible
            Dim statsFmt = If(isMove, L("shell_dup_preview_stats_move_fmt"), L("shell_dup_preview_stats_del_fmt"))
            _statsLabel.Text = Localization.Format(statsFmt, plan.DuplicateGroups, plan.DuplicateGroups, plan.DuplicateFiles, DuplicatePreviewPlan.FormatBytes(plan.DuplicateSize))

            _emptyBox.Visibility = Visibility.Collapsed
            _listFrame.Visibility = Visibility.Visible

            Dim shownCount = Math.Min(plan.Groups.Count, DuplicatePreviewPlan.MaxPreviewGroupsShown)
            Dim actionTag = If(isMove, L("shell_dup_preview_tag_move"), L("shell_dup_preview_tag_delete"))
            Dim actionBg = If(isMove, "WarningTint", "DangerTint")
            Dim actionFg = If(isMove, "Warning", "Danger")
            Dim keepTag = L("shell_dup_preview_tag_keep")

            For i = 0 To shownCount - 1
                Dim g = plan.Groups(i)
                Dim grpPanel As New StackPanel() With {
                    .Orientation = Orientation.Vertical,
                    .Margin = New Thickness(0, If(i = 0, 0, 8), 0, 4)
                }
                Dim grpHdr = WpfControlKit.MakeLabel(
                    Localization.Format(L("shell_dup_preview_group_fmt"), i + 1, 1 + g.Victims.Count, DuplicatePreviewPlan.FormatBytes(g.Size)),
                    "TextMuted", bold:=True)
                grpHdr.Margin = New Thickness(0, 0, 0, 3)
                grpPanel.Children.Add(grpHdr)

                grpPanel.Children.Add(MakeFileRow(keepTag, "SuccessTint", "Success", g.Keeper.Path))
                For Each v In g.Victims
                    grpPanel.Children.Add(MakeFileRow(actionTag, actionBg, actionFg, v.Path))
                Next
                _groupsStack.Children.Add(grpPanel)
            Next

            If plan.DuplicateGroups > shownCount Then
                _moreLabel.Text = Localization.Format(L("shell_dup_preview_more_fmt"), shownCount, plan.DuplicateGroups)
                _moreLabel.Visibility = Visibility.Visible
            Else
                _moreLabel.Visibility = Visibility.Collapsed
            End If

            _openListBtn.Visibility = If(Not String.IsNullOrEmpty(pending.ReportPath), Visibility.Visible, Visibility.Collapsed)
            _applyBtn.Visibility = Visibility.Visible
            _applyBtn.IsEnabled = True
            WpfControlKit.UpdateGlyphButtonText(_applyBtn, L("shell_dup_preview_apply"), If(isMove, "action.run", "action.delete"))
            WpfControlKit.ApplyButtonTone(_applyBtn, "Danger")
            WpfControlKit.UpdateGlyphButtonText(_cancelBtn, L("shell_btn_cancel"), "action.cancel")
        End If

        _cancelBtn.IsDefault = True
        _applyBtn.IsDefault = False
        Visibility = Visibility.Visible
    End Sub

    Public Sub FocusSafeDefault()
        If Visibility = Visibility.Visible Then
            _cancelBtn.Focus()
        End If
    End Sub

    Private Shared Function MakeFileRow(tagText As String, bgRole As String, fgRole As String, filePath As String) As DockPanel
        Dim row As New DockPanel() With {
            .LastChildFill = True,
            .Margin = New Thickness(0, 1, 0, 2)
        }
        Dim badge = WpfControlKit.MakeBadge(tagText, bgRole, fgRole)
        badge.Margin = New Thickness(0, 0, 8, 0)
        badge.VerticalAlignment = VerticalAlignment.Center
        DockPanel.SetDock(badge, Dock.Left)

        Dim pathLbl = WpfControlKit.MakeLabel(filePath, "TextPrimary")
        pathLbl.Margin = New Thickness(0)
        pathLbl.VerticalAlignment = VerticalAlignment.Center

        row.Children.Add(badge)
        row.Children.Add(pathLbl)
        Return row
    End Function

    ' ---- Test seams ----
    Friend ReadOnly Property ApplyButtonVisibleForTest As Boolean
        Get
            Return _applyBtn.Visibility = Visibility.Visible AndAlso _applyBtn.IsEnabled
        End Get
    End Property

    Friend ReadOnly Property CancelIsDefaultForTest As Boolean
        Get
            Return _cancelBtn.IsDefault AndAlso Not _applyBtn.IsDefault
        End Get
    End Property

    Friend ReadOnly Property ShownGroupCountForTest As Integer
        Get
            Return _groupsStack.Children.Count
        End Get
    End Property

    Friend ReadOnly Property EmptyStateVisibleForTest As Boolean
        Get
            Return _emptyBox.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property MoreNoticeVisibleForTest As Boolean
        Get
            Return _moreLabel.Visibility = Visibility.Visible
        End Get
    End Property

End Class
