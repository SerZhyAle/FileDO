Public Class SettingsPanel
    Inherits UserControl
    Public Event ThemeChanged()
    Friend ReadOnly StartupCombo As New ComboBox With {.DropDownStyle = ComboBoxStyle.DropDownList}
    Friend ReadOnly AutoPlayButton As New GlyphButton With {.AutoSize = True, .AutoSizeMode = AutoSizeMode.GrowAndShrink, .Glyph = GlyphRef.Vocabulary("action.autoplay-disable"), .Tier = 16}
    Friend ReadOnly ContextMenuEnabledCheck As New BooleanOption With {.AutoSize = True}
    Friend ReadOnly ContextMenuApplyButton As GlyphButton = Ui.GlyphCommandButton("", GlyphRef.Vocabulary("action.confirm"), New Padding(0))
    Friend ReadOnly ContextMenuOpChecks As New Dictionary(Of String, BooleanOption)(StringComparer.Ordinal)
    Friend ReadOnly Groups As New List(Of SettingsGroup)
    Private ReadOnly themeCombo As New ComboBox With {.DropDownStyle = ComboBoxStyle.DropDownList}
    Private ReadOnly langCombo As New ComboBox With {.DropDownStyle = ComboBoxStyle.DropDownList}
    Private ReadOnly historyCheck As New BooleanOption With {.AutoSize = True}
    Private ReadOnly minimizeCheck As New BooleanOption With {.AutoSize = True}
    Private ReadOnly notifyCheck As New BooleanOption With {.AutoSize = True}
    ' APP-COMMANDS rule 13: the person's one switch for commands from other programs that work with files,
    ' the screen, the clipboard or the network. Nothing but this check box writes it.
    Private ReadOnly commandsCheck As New BooleanOption With {.AutoSize = True}
    Private ReadOnly root As New TableLayoutPanel With {.Dock = DockStyle.Top, .AutoSize = True, .ColumnCount = 1}
    Private ReadOnly autoPlayStatus As New Label With {.AutoSize = True}
    Private ReadOnly ctxStatus As New Label With {.AutoSize = True}
    Private ctxOpsTable As TableLayoutPanel
    Private ctxFilesHeader As Label
    Private ctxFoldersHeader As Label
    Private suppress As Boolean
    Private restoring As Boolean
    Private restorePending As Boolean = True
    Friend Shared ReadOnly NewKeys As String() = {"settings_startup", "settings_startup_off", "settings_startup_shell", "settings_startup_manager", "settings_startup_tray", "settings_startup_hint", "settings_startup_packaged", "settings_startup_failed", "settings_minimize_tray", "settings_notify", "settings_reset", "settings_reset_hint", "settings_close", "tray_open", "tray_manager", "tray_unmount", "tray_stop", "tray_exit", "tray_status", "tray_finished", "settings_autoplay_disable", "settings_autoplay_hint", "settings_autoplay_done", "settings_autoplay_open", "settings_autoplay_failed", "settings_appearance", "settings_windows", "settings_theme_hint", "settings_minimize_hint", "settings_notify_hint", "settings_startup_apply", "settings_ctx_group", "settings_ctx_enable", "settings_ctx_enable_hint", "settings_ctx_files_heading", "settings_ctx_folders_heading", "settings_ctx_apply", "settings_ctx_apply_hint", "settings_ctx_applied", "settings_ctx_removed", "settings_ctx_empty", "settings_ctx_failed", "settings_ctx_packaged"}

    Public Sub New()
        Dock = DockStyle.Fill
        DoubleBuffered = True
        AutoScroll = True
        root.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 100))
        Controls.Add(root)
        ' The groups and rows are built under suspended layout and laid out once at the end: with it
        ' live, every row added made each nested AutoSize panel measure its labels and check boxes
        ' again (about 0.9 s for the Disk Manager's Settings window).
        Ui.SuspendTree(Me)
        restoring = True
        BuildLayout()
        For Each group In Groups
            group.Expanded = ShellSettings.SettingsGroupExpanded(group.GroupId)
            AddHandler group.ExpansionChanged, AddressOf SaveContext
        Next
        restoring = False
        RefreshValues()
        AddHandler ShellSettings.ValuesChanged, AddressOf RefreshValues
        AddHandler VisibleChanged, Sub()
                                      If Visible Then
                                          ApplyTheme()
                                          ' After the page has its layout: a view shown with its tree
                                          ' suspended (ShellForm.RailEntry_Click) has none yet, and the
                                          ' anchor group's position would be read from a stale one.
                                          If restorePending AndAlso IsHandleCreated Then BeginInvoke(New MethodInvoker(AddressOf RestoreViewport))
                                      ElseIf IsHandleCreated Then
                                          SaveContext()
                                      End If
                                  End Sub
        ApplyTheme()
        Ui.ResumeTree(Me)
    End Sub

    Private Function NewGroup(id As String, key As String) As SettingsGroup
        Dim value As New SettingsGroup(id, Localization.T(key))
        value.SuspendLayout()
        value.Body.SuspendLayout()
        root.RowCount += 1
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.Controls.Add(value, 0, root.RowStyles.Count - 1)
        Groups.Add(value)
        Return value
    End Function

    Private Sub AddRow(group As SettingsGroup, id As String, caption As String, hint As String, editor As Control)
        group.AddRow(New SettingRow(id, Localization.T(caption), Localization.T(hint), editor))
    End Sub

    Private Sub BuildLayout()
        Dim appearance = NewGroup("appearance", "settings_appearance")
        For Each key In New String() {"shell_theme_auto", "shell_theme_light", "shell_theme_dark"}
            themeCombo.Items.Add(Localization.T(key))
        Next
        langCombo.Items.AddRange(Localization.LanguageNames)
        AddRow(appearance, "theme", "shell_settings_theme", "settings_theme_hint", themeCombo)
        AddRow(appearance, "language", "shell_settings_lang", "shell_settings_lang_hint", langCombo)
        AddHandler themeCombo.SelectedIndexChanged, Sub()
                                                      If suppress OrElse themeCombo.SelectedIndex < 0 Then Return
                                                      ShellSettings.SetThemeChoice(New String() {"auto", "light", "dark"}(themeCombo.SelectedIndex))
                                                      RaiseEvent ThemeChanged()
                                                  End Sub
        AddHandler langCombo.SelectedIndexChanged, Sub()
                                                     If suppress OrElse langCombo.SelectedIndex < 0 Then Return
                                                     ShellSettings.SetLanguage(Localization.Languages(langCombo.SelectedIndex))
                                                 End Sub
        Dim history = NewGroup("history", "shell_settings_history_title")
        AddRow(history, "history", "shell_settings_history", "shell_settings_history_hint", historyCheck)
        AddHandler historyCheck.CheckedChanged, Sub()
                                                  If Not suppress Then ShellSettings.SetHistoryEnabled(historyCheck.Checked)
                                              End Sub
        Dim startup = NewGroup("startup", "settings_startup")
        For Each choice In StartupLaunch.Choices
            StartupCombo.Items.Add(Localization.T("settings_startup_" & choice))
        Next
        Dim packaged = Packaging.IsPackaged()
        If Not packaged Then
            AddRow(startup, "startup", "settings_startup", "settings_startup_hint", StartupCombo)
            Dim apply As GlyphButton = Ui.GlyphCommandButton(Localization.T("settings_startup_apply"), GlyphRef.Vocabulary("action.confirm"), New Padding(0))
            AddRow(startup, "startup-apply", "settings_startup_apply", "settings_startup_hint", apply)
            AddHandler apply.Click, Sub()
                                       If StartupCombo.SelectedIndex >= 0 Then StartupLaunch.SetChoice(StartupLaunch.Choices(StartupCombo.SelectedIndex), FindForm())
                                       RefreshValues()
                                   End Sub
        Else
            StartupCombo.Visible = False
            Dim openStartup As GlyphButton = Ui.GlyphCommandButton(Localization.T("settings_startup"), GlyphRef.Vocabulary("nav.open-external"), New Padding(0))
            AddRow(startup, "startup-system", "settings_startup", "settings_startup_packaged", openStartup)
            AddHandler openStartup.Click, Sub() Links.Open(FindForm(), "ms-settings:startupapps")
        End If
        AddRow(startup, "minimize", "settings_minimize_tray", "settings_minimize_hint", minimizeCheck)
        AddRow(startup, "notification", "settings_notify", "settings_notify_hint", notifyCheck)
        AddHandler minimizeCheck.CheckedChanged, Sub()
                                                   If Not suppress Then ShellSettings.SetMinimizeToTray(minimizeCheck.Checked)
                                               End Sub
        AddHandler notifyCheck.CheckedChanged, Sub()
                                                 If Not suppress Then ShellSettings.SetFinishNotification(notifyCheck.Checked)
                                             End Sub
        Dim windows = NewGroup("windows", "settings_windows")
        AutoPlayButton.Text = Localization.T("settings_autoplay_disable")
        AutoPlayButton.Visible = Not packaged
        If Not packaged Then
            AddRow(windows, "autoplay", "settings_autoplay_disable", "settings_autoplay_hint", AutoPlayButton)
            AddHandler AutoPlayButton.Click, Sub()
                                                autoPlayStatus.Text = ""
                                                If WindowsAutoPlay.Disable(FindForm()) Then autoPlayStatus.Text = Localization.T("settings_autoplay_done")
                                            End Sub
        End If
        Dim autoplayOpen As GlyphButton = Ui.GlyphCommandButton(Localization.T("settings_autoplay_open"), GlyphRef.Vocabulary("nav.open-external"), New Padding(0))
        AddRow(windows, "autoplay-system", "settings_autoplay_open", "settings_autoplay_hint", autoplayOpen)
        AddHandler autoplayOpen.Click, Sub() Links.Open(FindForm(), WindowsAutoPlay.SettingsUri)
        AddRow(windows, "commands", "settings_commands_restricted", "settings_commands_restricted_hint", commandsCheck)
        commandsCheck.HelpSource = OptionHelpSource.FromHelpElement("settings", "setting-commands")
        AddHandler commandsCheck.CheckedChanged, Sub()
                                                   If Not suppress Then ShellSettings.SetAcceptsRestrictedCommands(commandsCheck.Checked)
                                               End Sub
        Dim reset As GlyphButton = Ui.GlyphCommandButton(Localization.T("settings_reset"), GlyphRef.Vocabulary("action.reset"), New Padding(0))
        AddRow(windows, "reset", "settings_reset", "settings_reset_hint", reset)
        AddHandler reset.Click, Sub() ShellSettings.ResetPlacements()
        windows.Body.RowCount += 1
        windows.Body.Controls.Add(autoPlayStatus)
        Ui.Wrap(autoPlayStatus, windows.Body)

        Dim ctx = NewGroup("context-menu", "settings_ctx_group")
        If Not packaged Then
            AddRow(ctx, "ctx-enable", "settings_ctx_enable", "settings_ctx_enable_hint", ContextMenuEnabledCheck)
            AddHandler ContextMenuEnabledCheck.CheckedChanged, Sub()
                                                                   If Not suppress Then UpdateContextMenuEnabledState()
                                                               End Sub
            ctxOpsTable = BuildContextMenuOpsTable()
            ctx.Body.RowStyles.Add(New RowStyle(SizeType.AutoSize))
            ctx.Body.RowCount = ctx.Body.RowStyles.Count
            ctx.Body.Controls.Add(ctxOpsTable, 0, ctx.Body.RowCount - 1)

            ContextMenuApplyButton.Text = Localization.T("settings_ctx_apply")
            AddRow(ctx, "ctx-apply", "settings_ctx_apply", "settings_ctx_apply_hint", ContextMenuApplyButton)
            AddHandler ContextMenuApplyButton.Click, AddressOf ApplyContextMenu_Click
            ctx.Body.RowStyles.Add(New RowStyle(SizeType.AutoSize))
            ctx.Body.RowCount = ctx.Body.RowStyles.Count
            ctx.Body.Controls.Add(ctxStatus, 0, ctx.Body.RowCount - 1)
            Ui.Wrap(ctxStatus, ctx.Body)
        Else
            ContextMenuEnabledCheck.Visible = False
            ContextMenuApplyButton.Visible = False
            ctxStatus.Text = Localization.T("settings_ctx_packaged")
            ctx.Body.RowStyles.Add(New RowStyle(SizeType.AutoSize))
            ctx.Body.RowCount = ctx.Body.RowStyles.Count
            ctx.Body.Controls.Add(ctxStatus, 0, ctx.Body.RowCount - 1)
            Ui.Wrap(ctxStatus, ctx.Body)
        End If
    End Sub

    Private Function BuildContextMenuOpsTable() As TableLayoutPanel
        Dim table As New TableLayoutPanel With {
            .Dock = DockStyle.Top,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .ColumnCount = 2,
            .RowCount = 2,
            .Margin = Ui.PxPad(Me, 0, 4, 0, 8),
            .Padding = New Padding(0)
        }
        table.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 50.0F))
        table.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 50.0F))
        table.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        table.RowStyles.Add(New RowStyle(SizeType.AutoSize))

        ctxFilesHeader = New Label With {.Text = Localization.T("settings_ctx_files_heading"), .AutoSize = True, .Margin = Ui.PxPad(Me, 0, 0, 12, 6)}
        ctxFoldersHeader = New Label With {.Text = Localization.T("settings_ctx_folders_heading"), .AutoSize = True, .Margin = Ui.PxPad(Me, 12, 0, 0, 6)}

        Dim filesFlow As New FlowLayoutPanel With {
            .Dock = DockStyle.Top,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .FlowDirection = FlowDirection.TopDown,
            .WrapContents = False,
            .Margin = Ui.PxPad(Me, 0, 0, 12, 0),
            .Padding = New Padding(0)
        }
        Dim foldersFlow As New FlowLayoutPanel With {
            .Dock = DockStyle.Top,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .FlowDirection = FlowDirection.TopDown,
            .WrapContents = False,
            .Margin = Ui.PxPad(Me, 12, 0, 0, 0),
            .Padding = New Padding(0)
        }

        For Each op In Global.FileDOGUI.ContextMenu.FileOps()
            Dim chk = NewContextOpCheck(op)
            ContextMenuOpChecks(op.Id) = chk
            filesFlow.Controls.Add(chk)
        Next
        For Each op In Global.FileDOGUI.ContextMenu.FolderOps()
            Dim chk = NewContextOpCheck(op)
            ContextMenuOpChecks(op.Id) = chk
            foldersFlow.Controls.Add(chk)
        Next

        table.Controls.Add(ctxFilesHeader, 0, 0)
        table.Controls.Add(ctxFoldersHeader, 1, 0)
        table.Controls.Add(filesFlow, 0, 1)
        table.Controls.Add(foldersFlow, 1, 1)
        AddHandler table.SizeChanged, Sub() FitContextMenuColumns(filesFlow, foldersFlow)
        Return table
    End Function

    Private Function NewContextOpCheck(op As ContextMenu.ContextMenuOp) As BooleanOption
        Dim title = Localization.T(op.LabelKey)
        Dim hint = Localization.T(op.HintKey)
        Dim chk As New BooleanOption With {
            .Name = "ctx-op:" & op.Id,
            .Text = title,
            .Explanation = hint,
            .AccessibleName = title,
            .AutoSize = True,
            .Margin = Ui.PxPad(Me, 0, 0, 0, 6)
        }
        If Glyphs.IsDrawable(op.IconId) Then chk.Glyph = GlyphRef.Vocabulary(op.IconId)
        Return chk
    End Function

    Private Sub FitContextMenuColumns(filesFlow As FlowLayoutPanel, foldersFlow As FlowLayoutPanel)
        If ctxOpsTable Is Nothing Then Return
        Dim colW = Math.Max(80, (ctxOpsTable.ClientSize.Width \ 2) - Ui.Px(Me, 16))
        ctxFilesHeader.MaximumSize = New Size(colW, 0)
        ctxFoldersHeader.MaximumSize = New Size(colW, 0)
        For Each c As Control In filesFlow.Controls
            c.MaximumSize = New Size(colW, 0)
        Next
        For Each c As Control In foldersFlow.Controls
            c.MaximumSize = New Size(colW, 0)
        Next
    End Sub

    Private Sub UpdateContextMenuEnabledState()
        Dim enabled = ContextMenuEnabledCheck.Checked
        For Each chk In ContextMenuOpChecks.Values
            chk.Enabled = enabled
        Next
    End Sub

    Private Sub ApplyContextMenu_Click(sender As Object, e As EventArgs)
        ctxStatus.Text = ""
        Dim selected As New List(Of String)()
        For Each pair In ContextMenuOpChecks
            If pair.Value.Checked Then selected.Add(pair.Key)
        Next
        If Global.FileDOGUI.ContextMenu.Apply(ContextMenuEnabledCheck.Checked, selected, FindForm()) Then
            If Not ContextMenuEnabledCheck.Checked Then
                ctxStatus.Text = Localization.T("settings_ctx_removed")
            ElseIf selected.Count = 0 Then
                ctxStatus.Text = Localization.T("settings_ctx_empty")
            Else
                ctxStatus.Text = Localization.T("settings_ctx_applied")
            End If
            RefreshValues()
        End If
    End Sub

    Friend Sub RefreshValues()
        If IsDisposed Then Return
        suppress = True
        Try
            themeCombo.SelectedIndex = Array.IndexOf(New String() {"auto", "light", "dark"}, ShellSettings.ThemeChoice())
            langCombo.SelectedIndex = Math.Max(0, Array.IndexOf(Localization.Languages, ShellSettings.Language()))
            historyCheck.Checked = ShellSettings.HistoryEnabled()
            StartupCombo.SelectedIndex = Array.IndexOf(StartupLaunch.Choices, ShellSettings.Autostart())
            minimizeCheck.Checked = ShellSettings.MinimizeToTray()
            notifyCheck.Checked = ShellSettings.FinishNotification()
            commandsCheck.Checked = ShellSettings.AcceptsRestrictedCommands()
            ContextMenuEnabledCheck.Checked = ShellSettings.ContextMenuEnabled()
            Dim savedOps = ShellSettings.ContextMenuOps()
            For Each pair In ContextMenuOpChecks
                pair.Value.Checked = savedOps.Contains(pair.Key)
            Next
            UpdateContextMenuEnabledState()
        Finally
            suppress = False
        End Try
    End Sub

    Friend Sub SaveContext()
        If restoring OrElse IsDisposed Then Return
        For Each group In Groups
            ShellSettings.SetSettingsGroupExpanded(group.GroupId, group.Expanded)
        Next
        If Not IsHandleCreated Then Return
        Dim top = -AutoScrollPosition.Y
        Dim anchor = Groups.LastOrDefault(Function(g) g.Top + root.Top - AutoScrollPosition.Y <= top)
        If anchor Is Nothing Then anchor = Groups.First()
        Dim contentTop = anchor.Top + root.Top - AutoScrollPosition.Y
        ShellSettings.SaveSettingsViewport(anchor.GroupId, CInt(Math.Round((top - contentTop) * 96.0 / Ui.DpiFor(Me))))
        restorePending = True
    End Sub

    Friend Sub RestoreViewport()
        If Not restorePending OrElse Not IsHandleCreated Then Return
        restorePending = False
        PerformLayout()
        Dim offset As Integer
        Dim anchorId = ShellSettings.SettingsViewport(offset)
        Dim anchor = Groups.FirstOrDefault(Function(g) g.GroupId = anchorId)
        If anchor Is Nothing Then Return
        Dim y = anchor.Top + root.Top - AutoScrollPosition.Y + Ui.Px(Me, offset)
        AutoScrollPosition = New Point(0, Math.Max(0, y))
    End Sub

    Friend Sub Reveal(id As String)
        Dim row = Groups.SelectMany(Function(g) g.Body.Controls.OfType(Of SettingRow)()).FirstOrDefault(Function(r) r.Name = "setting:" & id)
        If row Is Nothing Then Return
        Dim group = Groups.First(Function(g) g.Body.Controls.Contains(row))
        group.Expanded = True
        ScrollControlIntoView(row)
        row.Editor.Focus()
    End Sub

    Public Sub ApplyTheme()
        Ui.SuspendTree(Me)
        Try
            BackColor = Theme.Current.Background
            ForeColor = Theme.Current.Text
            root.BackColor = BackColor
            For Each group In Groups
                group.ApplyTheme()
                group.UpdateAccessibility()
            Next
            autoPlayStatus.Font = Theme.FontBody()
            autoPlayStatus.ForeColor = Theme.Current.MutedText
            If ctxOpsTable IsNot Nothing Then
                ctxOpsTable.BackColor = Theme.Current.Surface
                ctxFilesHeader.Font = Theme.FontBodyStrong()
                ctxFilesHeader.ForeColor = Theme.Current.Text
                ctxFoldersHeader.Font = Theme.FontBodyStrong()
                ctxFoldersHeader.ForeColor = Theme.Current.Text
                For Each chk In ContextMenuOpChecks.Values
                    chk.Font = Theme.FontBody()
                    chk.BackColor = Theme.Current.Surface
                    chk.ForeColor = Theme.Current.Text
                Next
                Ui.HitTargetFloor(ctxOpsTable)
            End If
            ctxStatus.Font = Theme.FontBody()
            ctxStatus.ForeColor = Theme.Current.MutedText
        Finally
            Ui.ResumeTree(Me)
        End Try
    End Sub

    Protected Overrides Sub Dispose(disposing As Boolean)
        If disposing Then
            SaveContext()
            RemoveHandler ShellSettings.ValuesChanged, AddressOf RefreshValues
        End If
        MyBase.Dispose(disposing)
    End Sub
End Class
