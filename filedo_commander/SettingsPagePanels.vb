Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json
Imports System.Windows.Automation
Imports Sza.UiKit.Model

' The five pages of the Panels group (FILEDO-0467): folders and tabs, the hotlist, selection and
' mouse, quick search, drives and network. Every row writes at once and both panels follow.
Public NotInheritable Class SettingsPagePanels

    Public Const ExternalControlGroupId As String = "external-control"
    Public Const ExternalControlSwitchRowId As String = "external-control-switch"
    Public Const ExternalControlOpenRowId As String = "external-control-open"
    ' FILEDO-1655: local-only Personal/Strict choice shown in the advanced group on a linked PC.
    Public Const AccessModeGroupId As String = "access-mode-advanced"
    Public Const AccessModeRowId As String = "access-mode"
    Public Const AccessModeNoteRowId As String = "access-mode-note"
    ' FILEDO-0457: the account rows; neither travels in a settings file.
    Public Const AccountRowId As String = "account-sign"
    Public Const MyDevicesRowId As String = "my-devices"
    Public Const OfferedFoldersRowId As String = "offered-screen"
    Public Const PublishRowId As String = "account-publish"

    Public Shared Function BuildFoldersTabs(context As SettingsContext) As SettingsPage
        Return Page(
            Group("panels-tabs", "grp.panels.tabs",
                Flag(context, "reopen-tabs", "row.tabs.reopen", PanelOptions.ReopenSetting, True, "kw.tabs"),
                Count(context, "tab-width", "row.tabs.width", PanelOptions.TabWidthSetting, PanelOptions.DefaultTabWidth,
                      PanelOptions.TabWidths, "kw.tabs"),
                Flag(context, "tab-close", "row.tabs.close", PanelOptions.TabCloseSetting, False, "kw.tabs"),
                Flag(context, "tab-drive", "row.tabs.drive", PanelOptions.TabDriveSetting, False, "kw.tabs"),
                Hinted(Flag(context, "locked-new-tab", "row.tabs.locked", PanelOptions.LockedNewTabSetting, True, "kw.tabs"), "row.tabs.locked.hint"),
                Choice(context, "new-tab-place", "row.tabs.place", PanelOptions.NewTabPlaceSetting, "next", "tabs.place.", "kw.tabs", "next", "end"),
                New ActionSetting("workspaces", CommanderText.T("row.workspaces")) With {
                    .Description = CommanderText.T("row.workspaces.hint"),
                    .HelpAnchor = "workspaces",
                    .Keywords = SettingsTexts.Words("kw.tabs"),
                    .Commands = {
                        New KitCommand("workspaces-manage", CommanderText.T("row.workspaces.btn"),
                                       Function(ctx)
                                           context.Window.Invoke().ManageWorkspaces()
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }),
            Group("panels-history", "grp.panels.history",
                Count(context, "history-shown", "row.history.shown", PanelOptions.HistoryShownSetting, FolderHistory.DefaultShown,
                      PanelOptions.HistoryShownCounts, "kw.history"),
                Count(context, "history-kept", "row.history.kept", CommanderWindow.HistoryKeptSetting, FolderHistory.DefaultKept,
                      PanelOptions.HistoryKeptCounts, "kw.history"),
                Flag(context, "frequent-folders", "row.history.frequent", PanelOptions.FrequentSetting, True, "kw.history"),
                Flag(context, "launches-off", "row.launches.off", LaunchHistory.OffSetting, False, "kw.history"),
                Count(context, "launches-kept", "row.launches.kept", LaunchHistory.KeptSetting, LaunchHistory.DefaultKept,
                      PanelOptions.HistoryKeptCounts, "kw.history"),
                New ActionSetting("launches-clear", CommanderText.T("row.launches.clear")) With {
                    .Description = CommanderText.T("row.launches.clear.hint"),
                    .Keywords = SettingsTexts.Words("kw.history"),
                    .HelpAnchor = "launches-clear",
                    .Commands = {
                        New KitCommand("launches-clear-now", CommanderText.T("row.launches.clear.btn"),
                                       Function(ctx)
                                           context.Window.Invoke().Launches.Clear()
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                Choice(context, "drive-change", "row.drive.change", PanelOptions.DriveChangeSetting, "root", "drive.change.", "kw.history", "root", "last")))
    End Function

    Public Shared Function BuildHotlist(context As SettingsContext) As SettingsPage
        Return Page(
            Group("panels-hotlist", "grp.panels.hotlist",
                New CustomValueSetting(Of String)("hotlist-list", CommanderText.T("row.hotlist.list")) With {
                    .Description = CommanderText.T("row.hotlist.list.hint"),
                    .Keywords = SettingsTexts.Words("kw.hotlist"),
                    .HelpAnchor = "hotlist-list",
                    .Arrangement = CustomRowArrangement.Wide,
                    .Read = Function() HotlistText(context.Window.Invoke()),
                    .Write = Sub(v) context.Window.Invoke().SetHotlist(Hotlist.FromJson(Nodes.JsonNode.Parse(v))),
                    .DefaultValue = Function() HotlistText(context.Window.Invoke()),
                    .Create = Function(slot) HotlistControl(context)
                },
                New ActionSetting("hotlist-add", CommanderText.T("row.hotlist.add")) With {
                    .Description = CommanderText.T("row.hotlist.add.hint"),
                    .Keywords = SettingsTexts.Words("kw.hotlist"),
                    .HelpAnchor = "hotlist-add",
                    .Commands = {
                        New KitCommand("hotlist-add-current", CommanderText.T("row.hotlist.add.btn"),
                                       Function(ctx)
                                           Dim w = context.Window.Invoke()
                                           w.AddToHotlist(w.ActiveHost.View.Folder)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }))
    End Function

    Public Shared Function BuildSelectionMouse(context As SettingsContext) As SettingsPage
        Return Page(
            Group("panels-mouse", "grp.panels.mouse",
                New ChoiceSetting("right-button", CommanderText.T("row.mouse.right")) With {
                    .HelpAnchor = "right-button",
                    .Keywords = SettingsTexts.Words("kw.mouse"),
                    .Key = CommanderWindow.RightButtonSetting,
                    .Choices = Function() SettingsPageFontList.Items("mouse.right.", "select", "menu"),
                    .Read = Function() If(context.Window.Invoke().PanelChoices.RightButtonMarks, "select", "menu"),
                    .Write = Sub(v) context.Window.Invoke().SetPanelFlag(CommanderWindow.RightButtonSetting, v = "select"),
                    .DefaultValue = Function() "select"
                },
                Flag(context, "image-preview", "row.mouse.imagePreview", PanelOptions.ImagePreviewSetting, True, "kw.mouse"),
                Choice(context, "open-clicks", "row.mouse.clicks", PanelOptions.OpenClicksSetting, "double", "mouse.clicks.", "kw.mouse", "double", "single"),
                Flag(context, "icon-click", "row.mouse.icon", PanelOptions.IconClickSetting, True, "kw.mouse")),
            Group("panels-space", "grp.panels.space",
                Flag(context, "space-moves", "row.space.moves", PanelOptions.SpaceMovesSetting, True, "kw.mouse"),
                Flag(context, "space-counts", "row.space.counts", PanelOptions.SpaceCountsSetting, True, "kw.mouse")),
            Group("panels-masks", "grp.panels.masks",
                New TextSetting("selection-masks", CommanderText.T("row.masks")) With {
                    .Description = CommanderText.T("row.masks.hint"),
                    .Keywords = SettingsTexts.Words("kw.masks"),
                    .HelpAnchor = "selection-masks",
                    .Lines = 8,
                    .Read = Function() String.Join(Environment.NewLine, PanelOptions.ReadMasks(context.Window.Invoke().Store.SharedPart)),
                    .Write = Sub(v) context.Window.Invoke().SetSelectionMasks(v),
                    .DefaultValue = Function() ""
                }))
    End Function

    Public Shared Function BuildQuickSearch(context As SettingsContext) As SettingsPage
        Return Page(
            Group("panels-quick", "grp.panels.quick",
                New ChoiceSetting("quick-search", CommanderText.T("row.quick.action")) With {
                    .HelpAnchor = "quick-search",
                    .Keywords = SettingsTexts.Words("kw.quickSearch"),
                    .Choices = Function() SettingsPageFontList.Items("quick.action.", "followscheme", "filter", "jump", "commandline"),
                    .Read = Function() context.Window.Invoke().Bindings.Typing.ToString().ToLowerInvariant(),
                    .Write = Sub(v) context.Window.Invoke().SetTyping(DirectCast([Enum].Parse(GetType(TypingMode), v, True), TypingMode)),
                    .DefaultValue = Function() "followscheme"
                },
                Choice(context, "quick-keys", "row.quick.keys", PanelOptions.QuickKeysSetting, "letters", "quick.keys.", "kw.quickSearch",
                       "letters", "alt", "ctrlalt"),
                Choice(context, "quick-match", "row.quick.match", PanelOptions.QuickMatchSetting, "start", "quick.match.", "kw.quickSearch",
                       "start", "any"),
                New InfoSetting("quick-paused", CommanderText.T("row.quick.paused")) With {
                    .HelpAnchor = "quick-paused",
                    .Value = Function() CommanderText.T("row.quick.paused.value")
                }))
    End Function

    Public Shared Function BuildDrivesNetwork(context As SettingsContext) As SettingsPage
        Return Page(
            Group("panels-drives", "grp.panels.drives",
                Flag(context, "hide-empty-drives", "row.drives.empty", PanelOptions.HideEmptyDrivesSetting, True, "kw.drives"),
                Flag(context, "network-drives", "row.drives.network", PanelOptions.NetworkDrivesSetting, True, "kw.drives")),
            BuildPlacesGroup(context),
            Group("panels-network", "grp.panels.network",
                Choice(context, "watch-folders", "row.watch", PanelOptions.WatchSetting, "all", "watch.", "kw.network", "local", "all", "never"),
                New TextSetting("never-watched", CommanderText.T("row.watch.never")) With {
                    .Description = CommanderText.T("row.watch.never.hint"),
                    .Keywords = SettingsTexts.Words("kw.network"),
                    .HelpAnchor = "never-watched",
                    .Read = Function() context.Window.Invoke().PanelChoices.NeverWatched,
                    .Write = Sub(v) context.Window.Invoke().SetPanelText(PanelOptions.NeverWatchSetting, If(v, "")),
                    .DefaultValue = Function() ""
                },
                Seconds(context, "waiting-after", "row.network.waiting", PanelOptions.WaitingAfterSetting, PanelOptions.DefaultWaitingAfter,
                        PanelOptions.WaitingAfterChoices),
                Seconds(context, "give-up-after", "row.network.giveUp", CommanderWindow.NetworkWaitSetting, PanelOptions.DefaultNetworkWait,
                        PanelOptions.NetworkWaitChoices.Select(Function(n) CDbl(n)).ToArray())),
            BuildAccountGroup(context),
            BuildExternalControlGroup(context),
            BuildAccessModeGroup(context))
    End Function

    ' FILEDO-0457: the places beyond drives, each with its switch; a Store build has no virtual disks.
    Private Shared Function BuildPlacesGroup(context As SettingsContext) As SettingGroup
        Dim rows As New List(Of SettingBase)()
        If Not VirtualDisks.Hidden() Then
            rows.Add(Flag(context, "drive-disks", "row.bar.disks", PanelOptions.DriveBarDisksSetting, True, "kw.places"))
        End If
        rows.Add(Hinted(Flag(context, "drive-network", "row.bar.network", PanelOptions.DriveBarNetworkSetting, True, "kw.places"),
                        "row.bar.network.hint"))
        rows.Add(Flag(context, "drive-phone", "row.bar.phone", PanelOptions.DriveBarPhoneSetting, True, "kw.places"))
        rows.Add(Hinted(Flag(context, "drive-received", "row.bar.received", PanelOptions.DriveBarReceivedSetting, True, "kw.places"),
                        "row.bar.received.hint"))
        rows.Add(Hinted(Flag(context, "drive-devices", "row.bar.devices", PanelOptions.DriveBarDevicesSetting, True, "kw.places"),
                        "row.bar.devices.hint"))
        Return Group("panels-places", "grp.panels.places", rows.ToArray())
    End Function

    ' FILEDO-0457: who is signed in, with sign in or sign out, and publishing (not in a Store build). The
    ' sign-in itself is kept by the exchange kit outside the settings folder.
    Private Shared Function BuildAccountGroup(context As SettingsContext) As SettingGroup
        Dim keywords = SettingsTexts.Words("kw.account")
        Dim rows As New List(Of SettingBase) From {
            New CustomValueSetting(Of String)(AccountRowId, CommanderText.T("row.account")) With {
                .Keywords = keywords,
                .HelpAnchor = AccountRowId,
                .Arrangement = CustomRowArrangement.Wide,
                .Read = Function() AccountStatus(),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() AccountStatus(),
                .Create = Function(slot) AccountControl(context)
            }}
        Dim myDevicesCaption = CommanderText.T("my-devices")
        rows.Add(New ActionSetting(MyDevicesRowId, myDevicesCaption) With {
            .Keywords = keywords,
            .HelpAnchor = AccountRowId,
            .EnabledWhen = Function() True,
            .Commands = {
                New KitCommand(MyDevicesRowId, myDevicesCaption,
                               Function(ctx)
                                   context.Window.Invoke().OpenMyDevices()
                                   Return Task.CompletedTask
                               End Function)
            }
        })
        Dim offeredCaption = CommanderText.T("offered-screen")
        rows.Add(New ActionSetting(OfferedFoldersRowId, offeredCaption) With {
            .Keywords = keywords,
            .HelpAnchor = AccountRowId,
            .VisibleWhen = Function() ExchangeCommands.IsPersonalNow(),
            .EnabledWhen = Function() True,
            .Commands = {
                New KitCommand(OfferedFoldersRowId, offeredCaption,
                               Function(ctx)
                                   context.Window.Invoke().OpenOfferedFolders()
                                   Return Task.CompletedTask
                               End Function)
            }
        })
        rows.Add(New CustomValueSetting(Of Boolean)(PublishRowId, CommanderText.T("row.account.publish")) With {
            .Description = CommanderText.T("row.account.publish.hint"),
            .Keywords = keywords,
            .HelpAnchor = PublishRowId,
            .Arrangement = CustomRowArrangement.Inline,
            .VisibleWhen = Function() Not ExchangeCommands.IsPersonalNow(),
            .Read = Function() ExchangePublish.IsOn(),
            .Write = Sub(v) context.Window.Invoke().SetPublishing(v),
            .DefaultValue = Function() False,
            .Create = Function(slot) PublishControl(context)
        })
        Return Group("panels-account", "grp.panels.account", rows.ToArray())
    End Function

    ' "Signed in as <this PC> (<server>)", "Not signed in" or that the sign-in no longer works.
    Friend Shared Function AccountStatus() As String
        Select Case CommanderWindow.CurrentState()
            Case ExchangeState.SignedOut
                Return CommanderText.T("account.signedOut")
            Case ExchangeState.AsksAgain
                Return CommanderText.T("account.asksAgain")
            Case Else
                Dim entry = CommanderExchange.Entry()
                If entry Is Nothing Then Return CommanderText.T("account.signedOut")
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("account.signedIn"), entry.DeviceName, entry.ServerLabel)
        End Select
    End Function

    ' The status line with its buttons; it follows the sign-in while it is on screen.
    Private Shared Function AccountControl(context As SettingsContext) As FrameworkElement
        Dim w = context.Window.Invoke()
        Dim lang = SharedPrefs.Language()
        Dim status As New TextBlock() With {.Foreground = w.Role("TextPrimary"), .TextWrapping = TextWrapping.Wrap,
                                            .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 10, 0)}
        Dim linkBtn = AccountButton(w, "account-link")
        linkBtn.Content = PersonalTexts.T("link-screen", lang)
        Dim signIn = AccountButton(w, "account-sign-in")
        Dim signOut = AccountButton(w, "account-sign-out")
        signOut.Content = ExchangeTexts.T("exch.signOut", lang)
        Dim refresh As Action = Sub()
                                    Dim state = CommanderWindow.CurrentState()
                                    status.Text = AccountStatus()
                                    linkBtn.Visibility = If(state = ExchangeState.SignedOut, Visibility.Visible, Visibility.Collapsed)
                                    signIn.Content = ExchangeTexts.T(If(state = ExchangeState.AsksAgain, "exch.signInAgain", "exch.signIn"), lang)
                                    signIn.Visibility = If(state = ExchangeState.SignedIn, Visibility.Collapsed, Visibility.Visible)
                                    signOut.Visibility = If(state = ExchangeState.SignedOut, Visibility.Collapsed, Visibility.Visible)
                                End Sub
        AddHandler linkBtn.Click, Sub()
                                      context.Window.Invoke().LinkDevices()
                                      refresh()
                                  End Sub
        AddHandler signIn.Click, Sub()
                                     context.Window.Invoke().SignInToDevices("")
                                     refresh()
                                 End Sub
        AddHandler signOut.Click, Sub() context.Window.Invoke().SignOutOfDevices()
        Dim panel As New WrapPanel()
        panel.Children.Add(status)
        panel.Children.Add(linkBtn)
        panel.Children.Add(signIn)
        panel.Children.Add(signOut)
        Dim changed As EventHandler = Sub(s, e) panel.Dispatcher.BeginInvoke(refresh)
        AddHandler panel.Loaded, Sub()
                                     RemoveHandler CommanderExchange.Changed, changed
                                     AddHandler CommanderExchange.Changed, changed
                                     refresh()
                                 End Sub
        AddHandler panel.Unloaded, Sub() RemoveHandler CommanderExchange.Changed, changed
        refresh()
        Return panel
    End Function

    Private Shared Function AccountButton(w As CommanderWindow, automationId As String) As Button
        Dim b As New Button() With {.Padding = New Thickness(10, 2, 10, 2), .Margin = New Thickness(0, 0, 6, 0),
                                    .Background = w.Role("Control"), .Foreground = w.Role("TextPrimary"), .BorderBrush = w.Role("Border")}
        AutomationProperties.SetAutomationId(b, automationId)
        Return b
    End Function

    ' The publishing checkbox always shows the switch as it is: a warning answered No leaves it off.
    Private Shared Function PublishControl(context As SettingsContext) As FrameworkElement
        Dim w = context.Window.Invoke()
        Dim box As New CheckBox() With {.IsChecked = ExchangePublish.IsOn(), .Foreground = w.Role("TextPrimary"),
                                        .VerticalAlignment = VerticalAlignment.Center}
        AutomationProperties.SetAutomationId(box, PublishRowId)
        AutomationProperties.SetName(box, CommanderText.T("row.account.publish"))
        Dim reload As Action = Sub() box.IsChecked = ExchangePublish.IsOn()
        AddHandler box.Click, Sub()
                                  context.Window.Invoke().SetPublishing(box.IsChecked.GetValueOrDefault())
                                  reload()
                              End Sub
        Dim changed As EventHandler = Sub(s, e) box.Dispatcher.BeginInvoke(reload)
        AddHandler box.Loaded, Sub()
                                   RemoveHandler ExchangePublish.RolesChanged, changed
                                   AddHandler ExchangePublish.RolesChanged, changed
                                   reload()
                               End Sub
        AddHandler box.Unloaded, Sub() RemoveHandler ExchangePublish.RolesChanged, changed
        Return box
    End Function

    ' External control group (FILEDO-0792, WINDOW.md 0.25 section 2 items 1-6): exactly two rows in
    ' order - the rule-8 listening switch (live-synced bidirectionally with T1) and the always-enabled
    ' action opening ExternalControlWindow. Nothing else of remote control belongs in Settings.
    Private Shared Function BuildExternalControlGroup(context As SettingsContext) As SettingGroup
        Dim lang = SharedPrefs.Language()
        Dim keywords = SettingsTexts.Words("kw.externalControl")
        Dim openCaption = ExternalControlTexts.T("open", lang)
        Return New SettingGroup(ExternalControlGroupId, ExternalControlTexts.T("name", lang)) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New CustomValueSetting(Of Boolean)(ExternalControlSwitchRowId, ExternalControlTexts.T("switch", lang)) With {
                    .Description = ExternalControlTexts.T("switch-note", lang),
                    .Keywords = keywords,
                    .HelpAnchor = "external-control",
                    .Arrangement = CustomRowArrangement.Inline,
                    .Read = Function() SafeTakesCommands(),
                    .Write = Sub(v) ApplyExternalControlSwitch(context, v),
                    .DefaultValue = Function() False,
                    .Create = Function(slot) ExternalControlSwitchControl(context, lang)
                },
                New ActionSetting(ExternalControlOpenRowId, openCaption) With {
                    .Keywords = keywords,
                    .HelpAnchor = "external-control",
                    .EnabledWhen = Function() True,
                    .Commands = {
                        New KitCommand(ExternalControlOpenRowId, openCaption,
                                       Function(ctx)
                                           context.Window.Invoke().OpenExternalControl()
                                           Return Task.CompletedTask
                                       End Function)
                    }
                }
            }
        }
    End Function

    ' Advanced local-only Personal/Strict choice shown only while this PC is linked (FILEDO-1655,
    ' REMOTE-CONTROL 0.29 rules 32 and 35, WINDOW.md 0.29 sections 3, 4a and 6).
    Private Shared Function BuildAccessModeGroup(context As SettingsContext) As SettingGroup
        Dim lang = SharedPrefs.Language()
        Dim keywords = SettingsTexts.Words("kw.externalControl").Concat(SettingsTexts.Words("kw.account")).Distinct(StringComparer.OrdinalIgnoreCase).ToArray()
        Dim modeChoice As New ChoiceSetting(AccessModeRowId, PersonalTexts.T("access-mode", lang)) With {
            .Description = PersonalTexts.T("access-mode-note", lang),
            .Style = ChoiceStyle.Radio,
            .Keywords = keywords,
            .HelpAnchor = "external-control",
            .VisibleWhen = Function() ExchangeCommands.IsLinkedNow(),
            .Choices = Function() New ChoiceItem() {
                New ChoiceItem("personal", PersonalTexts.T("access-mode.personal", lang)) With {.AutomationId = "access-mode.personal"},
                New ChoiceItem("strict", PersonalTexts.T("access-mode.strict", lang)) With {.AutomationId = "access-mode.strict"}
            },
            .Read = Function() If(ExchangeCommands.CurrentAccessMode() = ExchangeKitAccessMode.Personal, "personal", "strict"),
            .Write = Sub(v) ApplyAccessModeSetting(context, v),
            .DefaultValue = Function() "personal"
        }
        Return New SettingGroup(AccessModeGroupId, PersonalTexts.T("access-mode", lang)) With {
            .InitiallyOpen = False,
            .Flow = GroupFlow.OneColumn,
            .VisibleWhen = Function() ExchangeCommands.IsLinkedNow(),
            .Rows = {modeChoice}
        }
    End Function

    Private Shared Sub ApplyAccessModeSetting(context As SettingsContext, value As String)
        If Not ExchangeCommands.IsLinkedNow() Then Return
        Dim mode As ExchangeKitAccessMode
        If String.Equals(value, "personal", StringComparison.OrdinalIgnoreCase) Then
            mode = ExchangeKitAccessMode.Personal
        ElseIf String.Equals(value, "strict", StringComparison.OrdinalIgnoreCase) Then
            mode = ExchangeKitAccessMode.Strict
        Else
            Return
        End If
        context.Window.Invoke().SetAccessMode(mode)
    End Sub

    Private Shared Function SafeTakesCommands() As Boolean
        Try
            Return ExchangeCommands.TakesCommands()
        Catch ex As Exception When TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is IO.IOException
            Return False
        End Try
    End Function

    ' Updates the shared rule-8 listening switch from Settings; turning it ON opens External control on
    ' view-this at section T3, turning it OFF (or resetting to default False) opens nothing.
    Private Shared Sub ApplyExternalControlSwitch(context As SettingsContext, isOn As Boolean)
        Dim w = context.Window.Invoke()
        Dim wasOn = SafeTakesCommands()
        Try
            w.SetTakingCommands(isOn)
        Catch ex As Exception When TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is UnauthorizedAccessException
            Return
        End Try
        If isOn AndAlso Not wasOn Then w.OpenExternalControl(viewThisAtT3:=True)
    End Sub

    ' Live-synced CheckBox for the External control switch row, following the HotlistControl pattern.
    Private Shared Function ExternalControlSwitchControl(context As SettingsContext, lang As String) As FrameworkElement
        Dim w = context.Window.Invoke()
        Dim box As New CheckBox() With {
            .IsChecked = SafeTakesCommands(),
            .Foreground = w.Role("TextPrimary"),
            .VerticalAlignment = VerticalAlignment.Center}
        Dim label = ExternalControlTexts.T("switch", lang)
        AutomationProperties.SetAutomationId(box, "switch")
        AutomationProperties.SetName(box, label)
        Dim syncing = False
        Dim reload As EventHandler(Of Boolean) = Sub(s, isOn)
                                                     box.Dispatcher.Invoke(Sub()
                                                                               syncing = True
                                                                               Try
                                                                                   If CBool(box.IsChecked) <> isOn Then box.IsChecked = isOn
                                                                               Finally
                                                                                   syncing = False
                                                                               End Try
                                                                           End Sub)
                                                 End Sub
        AddHandler box.Click, Sub()
                                  If syncing Then Return
                                  ApplyExternalControlSwitch(context, CBool(box.IsChecked))
                              End Sub
        Dim followed As CommanderWindow = Nothing
        Dim follow = Sub()
                         If followed IsNot Nothing Then RemoveHandler followed.ExternalControlSwitchChanged, reload
                         followed = context.Window.Invoke()
                         AddHandler followed.ExternalControlSwitchChanged, reload
                     End Sub
        follow()
        AddHandler box.Loaded, Sub()
                                   follow()
                                   reload(Nothing, SafeTakesCommands())
                               End Sub
        AddHandler box.Unloaded, Sub()
                                     If followed IsNot Nothing Then RemoveHandler followed.ExternalControlSwitchChanged, reload
                                     followed = Nothing
                                 End Sub
        Return box
    End Function

    ' The hotlist's editor, the same one Ctrl+D opens: each change is kept at once; a change made
    ' elsewhere (Add the current folder) loads it again.
    Private Shared Function HotlistControl(context As SettingsContext) As FrameworkElement
        Dim w = context.Window.Invoke()
        Dim pane As New HotlistPane(w.Hotlist.Clone(), Function() context.Window.Invoke().ActiveHost.View.Folder, w.LanguageCode, AddressOf w.Role) With {
            .Height = 320}
        Dim own = False
        AddHandler pane.Changed, Sub()
                                     own = True
                                     Try
                                         context.Window.Invoke().SetHotlist(pane.Result.Clone())
                                     Finally
                                         own = False
                                     End Try
                                 End Sub
        Dim reload As EventHandler = Sub(s, e)
                                         If Not own Then pane.Load(context.Window.Invoke().Hotlist.Clone())
                                     End Sub
        Dim followed As CommanderWindow = Nothing
        Dim follow = Sub()
                         If followed IsNot Nothing Then RemoveHandler followed.HotlistChanged, reload
                         followed = context.Window.Invoke()
                         AddHandler followed.HotlistChanged, reload
                     End Sub
        follow()
        AddHandler pane.Loaded, Sub()
                                    follow()
                                    reload(Nothing, EventArgs.Empty)
                                End Sub
        AddHandler pane.Unloaded, Sub()
                                      If followed IsNot Nothing Then RemoveHandler followed.HotlistChanged, reload
                                      followed = Nothing
                                  End Sub
        Return pane
    End Function

    Private Shared Function HotlistText(w As CommanderWindow) As String
        Return w.Hotlist.Clone().ToJson().ToJsonString()
    End Function

    ' ---- the row makers ----

    Private Shared Function Page(ParamArray groups As SettingGroup()) As SettingsPage
        Return New SettingsPage With {.Groups = groups}
    End Function

    Private Shared Function Group(id As String, captionKey As String, ParamArray rows As SettingBase()) As SettingGroup
        Return New SettingGroup(id, CommanderText.T(captionKey)) With {.InitiallyOpen = True, .Flow = GroupFlow.OneColumn, .Rows = rows}
    End Function

    Private Shared Function Hinted(row As BoolSetting, key As String) As SettingBase
        Return New BoolSetting(row.Id, row.Caption) With {
            .Description = CommanderText.T(key), .HelpAnchor = row.HelpAnchor, .Keywords = row.Keywords, .Key = row.Key,
            .Read = row.Read, .Write = row.Write, .DefaultValue = row.DefaultValue}
    End Function

    Private Shared Function Flag(context As SettingsContext, id As String, key As String, setting As String, shipped As Boolean,
                                 words As String) As BoolSetting
        Return New BoolSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(words),
            .Key = setting,
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(setting, shipped),
            .Write = Sub(v) context.Window.Invoke().SetPanelFlag(setting, v),
            .DefaultValue = Function() shipped
        }
    End Function

    Private Shared Function Choice(context As SettingsContext, id As String, key As String, setting As String, shipped As String,
                                   prefix As String, words As String, ParamArray ids As String()) As SettingBase
        Return New ChoiceSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(words),
            .Key = setting,
            .Choices = Function() SettingsPageFontList.Items(prefix, ids),
            .Read = Function() context.Window.Invoke().Store.SharedPart.GetString(setting, shipped),
            .Write = Sub(v) context.Window.Invoke().SetPanelText(setting, v),
            .DefaultValue = Function() shipped
        }
    End Function

    ' A whole number chosen from a short list.
    Private Shared Function Count(context As SettingsContext, id As String, key As String, setting As String, shipped As Integer,
                                  offered As Integer(), words As String) As SettingBase
        Return Numbers(context, id, key, setting, shipped, offered.Select(Function(n) CDbl(n)).ToArray(), words)
    End Function

    Private Shared Function Seconds(context As SettingsContext, id As String, key As String, setting As String, shipped As Double,
                                    offered As Double()) As SettingBase
        Return Numbers(context, id, key, setting, shipped, offered, "kw.network")
    End Function

    Private Shared Function Numbers(context As SettingsContext, id As String, key As String, setting As String, shipped As Double,
                                    offered As Double(), words As String) As SettingBase
        Dim current = Function() context.Window.Invoke().Store.SharedPart.GetNumber(setting, shipped)
        Return New ChoiceSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words(words),
            .Key = setting,
            .Choices = Function() offered.Concat({current()}).Distinct().OrderBy(Function(n) n).
                Select(Function(n) New ChoiceItem(PanelOptions.Number(n), PanelOptions.Number(n))).ToArray(),
            .Read = Function() PanelOptions.Number(current()),
            .Write = Sub(v) context.Window.Invoke().SetPanelNumber(setting, Double.Parse(v, CultureInfo.InvariantCulture)),
            .DefaultValue = Function() PanelOptions.Number(shipped)
        }
    End Function

End Class
