Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The target view of the External control window (FILEDO-0790, WINDOW.md 0.25 section 4): sections
' T1-T5 in the fixed order, every change taking effect at once (no Save, Apply or OK), the stable
' AutomationIds of section 3, ThemePalette roles only, and the T3 table keyboard contract (a row is
' one tab stop, Left and Right move between its level cells). All grant logic runs over the
' FILEDO-0789 model (ExternalControlModel / ExternalControlStore); this file only renders it and
' writes the person's choices back through the store. The T2 consent rows live here too
' (ExternalControlConsentPanel): the window pins them above both views while a confirmation is open.
Friend Class ExternalControlTargetView

    Private Shared ReadOnly ClassOrder As RemoteControlRisk() = {
        RemoteControlRisk.Safe, RemoteControlRisk.ReadsUserData, RemoteControlRisk.WritesUserData,
        RemoteControlRisk.LeavesMachine, RemoteControlRisk.DevicePower, RemoteControlRisk.RunsCode}

    Public Const AllDevices As String = "all"
    Public Const NewDevices As String = "new-devices"

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _store As SettingsStore
    Private ReadOnly _catalogue As List(Of RemoteControlVerbInfo)
    Private ReadOnly _openExchange As Action
    Private ReadOnly _signIn As Action
    Private ReadOnly _openLog As Action
    Private ReadOnly _switchChanged As Action(Of Boolean)
    Private ReadOnly _listenerProvider As Func(Of IExternalControlListener)

    Private ReadOnly _panel As New StackPanel()
    Private _switch As CheckBox
    Private ReadOnly _stateLines As New Dictionary(Of String, TextBlock)(StringComparer.Ordinal)
    Private ReadOnly _actionButtons As New Dictionary(Of String, Button)(StringComparer.Ordinal)
    Private _t3Off As TextBlock
    Private _t3Empty As TextBlock
    Private _t3Main As StackPanel
    Private _picker As ComboBox
    Private ReadOnly _bulk As New Dictionary(Of String, Button)(StringComparer.Ordinal)
    Private _tableHeader As Grid
    Private _rowsPanel As StackPanel
    Private _rowsScroller As ScrollViewer
    Private _undoLine As TextBlock
    Private _undoButton As Button
    Private _saveFailed As TextBlock
    Private _t4Body As StackPanel
    Private _t5Lines As StackPanel
    Private _t5Empty As TextBlock
    Private _openLogButton As Button

    Private _settings As RemoteControlSettings
    Private _entryId As String = ""
    Private _devices As New List(Of ExchangeDeviceRow)()
    Private _target As String = AllDevices
    Private _pickHeld As Boolean
    Private _firstSeen As New Dictionary(Of String, DateTimeOffset)()
    Private _confirmedClasses As New HashSet(Of String)(StringComparer.Ordinal)
    Private _building As Boolean
    Private _lastSwitchOn As Boolean?
    Private _lastPersonal As Boolean?
    Private _lastEntryId As String
    Private _lastSettingsStamp As String
    Private _lastLogStamp As String

    ' The self-test's failing save double; Nothing means the real store/listener path.
    Friend Property SaveForTest As Func(Of RemoteControlSettings, Boolean)
    ' The self-test's live listener double; Nothing falls back to _listenerProvider.
    Friend Property ListenerForTest As Func(Of IExternalControlListener)
    ' The self-test's confirmation double for always-title dialogs; Nothing shows the real dialog.
    Friend Property ConfirmAlwaysForTest As Func(Of String, String, Boolean)

    ' The T1 state-* word shown now; the window repeats it under the view switch (WINDOW.md 0.27).
    Friend Property StateKey As String = "state-off"
    ' The words of that line: in the personal mode they name the mode too (FILEDO-1653).
    Friend Property StateText As String = ""
    ' T3, hidden while this PC is linked.
    Private _t3Section As Expander
    Friend Event StateShown As EventHandler

    Public Sub New(lang As String, role As Func(Of String, Brush), store As SettingsStore, version As String,
                   openExchange As Action, signIn As Action, openLog As Action,
                   switchChanged As Action(Of Boolean),
                   Optional listenerProvider As Func(Of IExternalControlListener) = Nothing)
        _lang = lang
        _role = role
        _store = store
        _catalogue = ExternalControlModel.DeclaredCatalogue(version)
        _openExchange = openExchange
        _signIn = signIn
        _openLog = openLog
        _switchChanged = switchChanged
        _listenerProvider = listenerProvider
        Dim entry = CommanderExchange.Entry()
        _entryId = If(entry?.EntryId, "")
        _settings = ExternalControlStore.EnsureLoaded(_catalogue, _entryId)

        _panel.Children.Add(BuildT1())
        _t3Section = BuildT3()
        _panel.Children.Add(_t3Section)
        _panel.Children.Add(BuildT4())
        _panel.Children.Add(BuildT5())
        UpdateT1()
        RefreshRecent()
        _lastSwitchOn = SafeTakesCommands()
        _lastPersonal = ExchangeCommands.IsPersonalNow()
        _lastEntryId = _entryId
        _lastSettingsStamp = FileStamp(ExternalControlStore.SettingsPath(_entryId))
        _lastLogStamp = FileStamp(ExternalControlModel.RecentLogPath())
    End Sub

    Public ReadOnly Property Panel As StackPanel
        Get
            Return _panel
        End Get
    End Property

    Public ReadOnly Property Catalogue As List(Of RemoteControlVerbInfo)
        Get
            Return _catalogue
        End Get
    End Property

    Friend ReadOnly Property Settings As RemoteControlSettings
        Get
            Return _settings
        End Get
    End Property

    ' ---- words and brushes -----------------------------------------------------------------------

    Private Function T(key As String) As String
        Return ExternalControlTexts.T(key, _lang)
    End Function

    Private Function Role(name As String) As Brush
        Return _role(name)
    End Function

    Private Function VerbId(verb As String) As String
        Return verb.Replace(" "c, "-"c)
    End Function

    Private Function VerbCaption(verb As String) As String
        Return ExternalControlConsent.CaptionOf(verb, _lang)
    End Function

    ' The one a device row shows itself with: name, program, presence, transport, summary badge.
    Private Function DeviceLine(row As ExchangeDeviceRow) As String
        Dim parts As New List(Of String) From {row.Name}
        Dim program = CommanderExchange.ProgramName(row.Product, _lang)
        If Not String.IsNullOrEmpty(program) Then
            parts.Add(program)
        End If
        parts.Add(PresenceWord(row))
        parts.Add(T("transport-server"))
        parts.Add(T(SummaryBadgeOf(row)))
        Return String.Join(" - ", parts)
    End Function

    Private Function PresenceWord(row As ExchangeDeviceRow) As String
        If row.IsOnline Then Return T("online")
        Dim seen = SeenAt(row.DeviceId)
        If seen.HasValue Then
            Return T("offline-since").Replace("{time}", seen.Value.ToString("g", Globalization.CultureInfo.CurrentCulture))
        End If
        Dim first As DateTimeOffset
        If Not _firstSeen.TryGetValue(row.DeviceId, first) Then
            first = DateTimeOffset.Now
            _firstSeen(row.DeviceId) = first
        End If
        Return T("last-seen").Replace("{time}", first.ToString("g", Globalization.CultureInfo.CurrentCulture))
    End Function

    ' The per-PC last-online map (the kit's directory gives no timestamp): a device seen online
    ' remembers the moment, an offline device reads it back. DEVICE-EXCHANGE item EQ: never exchanged.
    Private Function SeenAt(deviceId As String) As DateTimeOffset?
        If String.IsNullOrEmpty(deviceId) Then Return Nothing
        Dim raw = _store.PcPart.GetString("extctl.seen." & deviceId)
        If String.IsNullOrEmpty(raw) Then Return Nothing
        Dim parsed As DateTimeOffset
        If RemoteControlTime.TryParse(raw, parsed) Then Return parsed
        Return Nothing
    End Function

    Private Sub NoteSeen(deviceId As String, at As DateTimeOffset)
        If String.IsNullOrEmpty(deviceId) Then Return
        _store.PcPart.SetString("extctl.seen." & deviceId, RemoteControlTime.Format(at))
    End Sub

    Private Sub SaveSeenMap()
        Try
            _store.PcPart.Save()
        Catch
            ' A settings folder that cannot be written loses the last-online notes, nothing else.
        End Try
    End Sub

    ' ---- T1 - This device ------------------------------------------------------------------------

    Private Function BuildT1() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}

        _switch = New CheckBox() With {.Content = New TextBlock() With {.Text = T("switch"), .TextWrapping = TextWrapping.Wrap},
                                       .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 2)}
        AutomationProperties.SetAutomationId(_switch, "switch")
        AutomationProperties.SetName(_switch, T("switch"))
        AddHandler _switch.Click, Sub() PersonChangedSwitch(CBool(_switch.IsChecked))
        body.Children.Add(_switch)

        Dim note As New TextBlock() With {.Text = T("switch-note"), .TextWrapping = TextWrapping.Wrap,
                                          .Foreground = Role("TextMuted"), .Margin = New Thickness(18, 0, 0, 6)}
        AutomationProperties.SetAutomationId(note, "switch-note")
        body.Children.Add(note)

        For Each key In {"state-off", "state-no-server", "state-sign-in", "state-offline", "state-ready"}
            Dim line As New TextBlock() With {.Text = T(key), .TextWrapping = TextWrapping.Wrap,
                                              .Foreground = Role("TextPrimary"), .Visibility = Visibility.Collapsed}
            AutomationProperties.SetAutomationId(line, key)
            AutomationProperties.SetName(line, T(key))
            _stateLines(key) = line
            body.Children.Add(line)
        Next

        Dim exchange = New Button() With {.Content = T("open-exchange"), .Margin = New Thickness(0, 6, 6, 0),
                                          .Padding = New Thickness(10, 2, 10, 2), .Visibility = Visibility.Collapsed,
                                          .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(exchange, "open-exchange")
        AddHandler exchange.Click, Sub() _openExchange?.Invoke()
        _actionButtons("open-exchange") = exchange
        body.Children.Add(exchange)
        Dim again = New Button() With {.Content = T("sign-in"), .Margin = New Thickness(0, 6, 6, 0),
                                       .Padding = New Thickness(10, 2, 10, 2), .Visibility = Visibility.Collapsed,
                                       .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(again, "sign-in")
        AddHandler again.Click, Sub() _signIn?.Invoke()
        _actionButtons("sign-in") = again
        body.Children.Add(again)

        _switch.IsChecked = SafeTakesCommands()
        Return Section("t1", True, body)
    End Function

    Private Function SafeTakesCommands() As Boolean
        Try
            Return ExchangeCommands.TakesCommands()
        Catch ex As Exception When TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is IO.IOException
            Return False
        End Try
    End Function

    Private Function Section(id As String, expanded As Boolean, body As FrameworkElement) As Expander
        Dim header As New TextBlock() With {.Text = T(id), .FontWeight = FontWeights.SemiBold, .Foreground = Role("TextPrimary")}
        AutomationProperties.SetAutomationId(header, id)
        AutomationProperties.SetName(header, T(id))
        Dim expander As New Expander() With {.Header = header, .IsExpanded = expanded, .Foreground = Role("TextPrimary")}
        expander.Content = body
        Return expander
    End Function

    ' The person turned the switch in the window: the same setting the drive-menu item holds.
    Private Sub PersonChangedSwitch(isOn As Boolean)
        Try
            ExchangeCommands.SetTakesCommands(isOn)
            ExternalControlStore.SyncFromSwitch(_entryId)
        Catch ex As Exception When TypeOf ex Is Security.SecurityException OrElse TypeOf ex Is UnauthorizedAccessException
            UpdateT1()
            Return
        End Try
        _lastSwitchOn = isOn
        _lastSettingsStamp = FileStamp(ExternalControlStore.SettingsPath(_entryId))
        _switchChanged?.Invoke(isOn)
        UpdateT1()
        RebuildTable()
    End Sub

    ' The state ladder of WINDOW.md 0.25 section 4 T1 (Commander has no Drive command carrier, so
    ' the non-channel words apply): first line that holds, at most one action.
    Friend Sub UpdateT1()
        Dim isOn = SafeTakesCommands()
        If CBool(_switch.IsChecked) <> isOn Then _switch.IsChecked = isOn
        ' A link listens whatever the switch says; the checkbox keeps showing the stored switch.
        Dim personal = ExchangeCommands.IsPersonalNow()
        If _t3Section IsNot Nothing Then _t3Section.Visibility = If(personal, Visibility.Collapsed, Visibility.Visible)
        Dim shown = "state-off"
        Dim action As String = Nothing
        If isOn OrElse personal Then
            Dim entry = CommanderExchange.Entry()
            If entry Is Nothing Then
                shown = "state-no-server"
                action = "open-exchange"
            ElseIf CommanderExchange.State() = ExchangeState.AsksAgain Then
                shown = "state-sign-in"
                action = "sign-in"
            ElseIf CommanderExchange.LastUnreachable Then
                shown = "state-offline"
            Else
                shown = "state-ready"
            End If
        End If
        For Each pair In _stateLines
            pair.Value.Visibility = If(String.Equals(pair.Key, shown, StringComparison.Ordinal), Visibility.Visible, Visibility.Collapsed)
        Next
        For Each pair In _actionButtons
            pair.Value.Visibility = If(String.Equals(pair.Key, action, StringComparison.Ordinal), Visibility.Visible, Visibility.Collapsed)
        Next
        StateKey = shown
        StateText = T(shown)
        If personal Then StateText &= " " & CommanderText.T("access-mode", _lang) & ": " & CommanderText.T("access-mode.personal", _lang) & "."
        Dim line = _stateLines(shown)
        line.Text = StateText
        AutomationProperties.SetName(line, StateText)
        RaiseEvent StateShown(Me, EventArgs.Empty)
    End Sub

    ' ---- T3 - Who can control this device ---------------------------------------------------------

    Private Function BuildT3() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}

        _t3Off = WordLine("t3-off")
        body.Children.Add(_t3Off)
        _t3Empty = WordLine("t3-empty")
        body.Children.Add(_t3Empty)

        _t3Main = New StackPanel()
        Dim pickerRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 2, 0, 4)}
        Dim forLabel As New TextBlock() With {.Text = T("t3-for"), .VerticalAlignment = VerticalAlignment.Center,
                                              .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 0, 6, 0)}
        pickerRow.Children.Add(forLabel)
        _picker = New ComboBox() With {.MinWidth = 240, .MaxWidth = 420, .Background = Role("SurfaceSunken"),
                                       .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(_picker, "t3-for")
        AutomationProperties.SetName(_picker, T("t3-for"))
        AddHandler _picker.SelectionChanged, Sub(s, e)
                                                 If _building OrElse _picker.SelectedItem Is Nothing Then Return
                                                 Dim picked = TryCast(_picker.SelectedItem, ComboBoxItem)
                                                 If picked Is Nothing Then Return
                                                 _pickHeld = True
                                                 _target = CStr(picked.Tag)
                                                 RebuildTable()
                                             End Sub
        pickerRow.Children.Add(_picker)
        _t3Main.Children.Add(pickerRow)

        Dim bulkRow As New WrapPanel() With {.Margin = New Thickness(0, 0, 0, 6)}
        For Each key In {"bulk-none", "bulk-safe", "bulk-ask", "bulk-always", "bulk-copy", "bulk-all-to-all"}
            Dim op = key
            Dim b As New Button() With {.Content = T(op), .Margin = New Thickness(0, 0, 6, 4), .Padding = New Thickness(10, 2, 10, 2),
                                       .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
            AutomationProperties.SetAutomationId(b, op)
            AutomationProperties.SetName(b, T(op))
            AddHandler b.Click, Sub() RunBulk(op)
            _bulk(op) = b
            bulkRow.Children.Add(b)
        Next
        _t3Main.Children.Add(bulkRow)

        _tableHeader = BuildHeaderRow()
        _t3Main.Children.Add(_tableHeader)

        _rowsScroller = New ScrollViewer() With {.VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                                                 .HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled,
                                                 .MaxHeight = 320, .Background = Role("SurfaceWindow")}
        _rowsPanel = New StackPanel()
        _rowsScroller.Content = _rowsPanel
        _t3Main.Children.Add(_rowsScroller)

        Dim undoRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 6, 0, 0)}
        _undoLine = New TextBlock() With {.VerticalAlignment = VerticalAlignment.Center, .Foreground = Role("TextPrimary"),
                                          .Visibility = Visibility.Collapsed, .TextWrapping = TextWrapping.Wrap}
        AutomationProperties.SetAutomationId(_undoLine, "bulk-done")
        undoRow.Children.Add(_undoLine)
        _undoButton = New Button() With {.Content = T("undo"), .Margin = New Thickness(8, 0, 0, 0), .Padding = New Thickness(10, 2, 10, 2),
                                        .Visibility = Visibility.Collapsed, .Background = Role("Control"),
                                        .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(_undoButton, "undo")
        AddHandler _undoButton.Click, Sub() RunUndo()
        undoRow.Children.Add(_undoButton)
        _t3Main.Children.Add(undoRow)

        _saveFailed = New TextBlock() With {.Text = T("save-failed"), .TextWrapping = TextWrapping.Wrap,
                                            .Foreground = Role("Danger"), .Visibility = Visibility.Collapsed,
                                            .Margin = New Thickness(0, 6, 0, 0)}
        AutomationProperties.SetAutomationId(_saveFailed, "save-failed")
        AutomationProperties.SetName(_saveFailed, T("save-failed"))
        _t3Main.Children.Add(_saveFailed)

        body.Children.Add(_t3Main)
        Return Section("t3", True, body)
    End Function

    Private Function WordLine(key As String) As TextBlock
        Dim line As New TextBlock() With {.Text = T(key), .TextWrapping = TextWrapping.Wrap,
                                          .Foreground = Role("TextPrimary"), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetAutomationId(line, key)
        AutomationProperties.SetName(line, T(key))
        Return line
    End Function

    ' The sticky column headings: they stay visible while the rows scroll under them.
    Private Function BuildHeaderRow() As Grid
        Dim grid As New Grid()
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        For i = 1 To 3
            grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(60)})
        Next
        For Each pair In {Tuple.Create(0, "col-command"), Tuple.Create(1, "col-none"), Tuple.Create(2, "col-ask"), Tuple.Create(3, "col-always")}
            Dim text As New TextBlock() With {.Text = T(pair.Item2), .FontWeight = FontWeights.SemiBold,
                                              .Foreground = Role("TextPrimary"), .Padding = New Thickness(0, 0, 4, 2),
                                              .TextWrapping = TextWrapping.Wrap}
            AutomationProperties.SetAutomationId(text, pair.Item2)
            AutomationProperties.SetName(text, T(pair.Item2))
            Grid.SetColumn(text, pair.Item1)
            grid.Children.Add(text)
        Next
        Return grid
    End Function

    ' The devices of the account (the window refreshes them); this PC is never a candidate.
    Friend Sub ApplyDevices(rows As IEnumerable(Of ExchangeDeviceRow))
        Dim list = If(rows, Array.Empty(Of ExchangeDeviceRow)()).Where(Function(r) Not r.IsThisDevice AndAlso Not String.IsNullOrEmpty(r.DeviceId)).ToList()
        Dim touched As Boolean = False
        Dim now = DateTimeOffset.Now
        For Each row In list
            If row.IsOnline AndAlso (SeenAt(row.DeviceId).HasValue = False OrElse SeenAt(row.DeviceId).Value < now.AddMinutes(-1)) Then
                NoteSeen(row.DeviceId, now)
                touched = True
            End If
            If Not row.IsOnline AndAlso Not _firstSeen.ContainsKey(row.DeviceId) Then _firstSeen(row.DeviceId) = now
        Next
        If touched Then SaveSeenMap()
        _devices = list
        RebuildPicker()
        RebuildTable()
    End Sub

    Friend ReadOnly Property Devices As List(Of ExchangeDeviceRow)
        Get
            Return _devices
        End Get
    End Property

    ' The live refresh of the open window (its timer) and of the self-test: the switch, the T3
    ' table and the T5 log follow what changed outside the view, with no Refresh button.
    Friend Sub RefreshLive()
        _entryId = If(CommanderExchange.Entry()?.EntryId, "")
        Dim isOn = SafeTakesCommands()
        If SaveForTest Is Nothing Then
            _settings = ExternalControlStore.LoadSettings(_entryId).MigrateForCatalogue(_catalogue).WithListening(isOn)
        End If
        UpdateT1()
        RebuildPicker()
        RebuildTable()
        RefreshRecent()
        _lastSwitchOn = isOn
        _lastPersonal = ExchangeCommands.IsPersonalNow()
        _lastEntryId = _entryId
        _lastSettingsStamp = FileStamp(ExternalControlStore.SettingsPath(_entryId))
    End Sub

    ' Periodic timer tick: updates T1 always and rebuilds T3/T5 only when their inputs changed, so
    ' an open combo dropdown or focused table row is never reset every second.
    Friend Sub RefreshIfChanged()
        Dim entryId = If(CommanderExchange.Entry()?.EntryId, "")
        Dim isOn = SafeTakesCommands()
        Dim isPersonal = ExchangeCommands.IsPersonalNow()
        Dim settingsStamp = FileStamp(ExternalControlStore.SettingsPath(entryId))
        Dim logStamp = FileStamp(ExternalControlModel.RecentLogPath())
        UpdateT1()
        Dim switchOrEntryChanged = (Not _lastSwitchOn.HasValue) OrElse _lastSwitchOn.Value <> isOn OrElse
            (Not _lastPersonal.HasValue) OrElse _lastPersonal.Value <> isPersonal OrElse
            Not String.Equals(_lastEntryId, entryId, StringComparison.Ordinal)
        Dim settingsChanged = Not String.Equals(_lastSettingsStamp, settingsStamp, StringComparison.Ordinal)
        If switchOrEntryChanged OrElse settingsChanged Then
            _entryId = entryId
            _lastSwitchOn = isOn
            _lastPersonal = isPersonal
            _lastEntryId = entryId
            If (settingsChanged OrElse Not isPersonal) AndAlso SaveForTest Is Nothing Then
                _settings = ExternalControlStore.LoadSettings(entryId).MigrateForCatalogue(_catalogue).WithListening(isOn)
            End If
            _lastSettingsStamp = settingsStamp
            RebuildPicker()
            RebuildTable()
        End If
        If Not String.Equals(_lastLogStamp, logStamp, StringComparison.Ordinal) Then
            RefreshRecent()
        End If
    End Sub

    Private Shared Function FileStamp(path As String) As String
        Try
            If String.IsNullOrEmpty(path) OrElse Not IO.File.Exists(path) Then Return "missing"
            Dim info As New IO.FileInfo(path)
            Return info.Length.ToString(Globalization.CultureInfo.InvariantCulture) & ":" & info.LastWriteTimeUtc.Ticks.ToString(Globalization.CultureInfo.InvariantCulture)
        Catch ex As Exception When TypeOf ex Is IO.IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return "unreadable"
        End Try
    End Function

    ' The self-test picks the picker's target the way a person would.
    Friend Sub PickForTest(target As String)
        _pickHeld = True
        _target = target
        RebuildPicker()
        RebuildTable()
    End Sub

    Private Sub RebuildPicker()
        _building = True
        _picker.Items.Clear()
        Dim allItem As New ComboBoxItem() With {.Tag = AllDevices}
        allItem.Content = PickerText(AllDevices)
        AutomationProperties.SetAutomationId(allItem, "all-devices")
        AutomationProperties.SetName(allItem, PickerText(AllDevices))
        _picker.Items.Add(allItem)

        Dim newItem As New ComboBoxItem() With {.Tag = NewDevices}
        Dim newLine = PickerText(NewDevices)
        newItem.Content = New TextBlock() With {.Text = newLine, .TextTrimming = TextTrimming.CharacterEllipsis}
        AutomationProperties.SetAutomationId(newItem, "new-devices")
        AutomationProperties.SetName(newItem, newLine)
        _picker.Items.Add(newItem)

        Dim n = 0
        For Each row In _devices
            n += 1
            Dim item As New ComboBoxItem() With {.Tag = row.DeviceId}
            Dim line = DeviceLine(row)
            item.Content = New TextBlock() With {.Text = line, .TextTrimming = TextTrimming.CharacterEllipsis}
            AutomationProperties.SetAutomationId(item, "device." & n.ToString(Globalization.CultureInfo.InvariantCulture))
            AutomationProperties.SetName(item, line)
            _picker.Items.Add(item)
        Next

        ' The pick stays while the window is open (all-devices included); a vanished device falls
        ' back to the contract's default: the first allowed device when one exists, else all-devices.
        If _pickHeld AndAlso (String.Equals(_target, AllDevices, StringComparison.Ordinal) OrElse
                              String.Equals(_target, NewDevices, StringComparison.Ordinal) OrElse
                              _devices.Any(Function(d) String.Equals(d.DeviceId, _target, StringComparison.Ordinal))) Then
            For Each item In _picker.Items.OfType(Of ComboBoxItem)()
                If String.Equals(CStr(item.Tag), _target, StringComparison.Ordinal) Then
                    _picker.SelectedItem = item
                    Exit For
                End If
            Next
        Else
            Dim first = _devices.FirstOrDefault(Function(d) GrantOf(_settings, d).HasAnyGrant())
            _target = If(first IsNot Nothing, first.DeviceId, AllDevices)
            For Each item In _picker.Items.OfType(Of ComboBoxItem)()
                If String.Equals(CStr(item.Tag), _target, StringComparison.Ordinal) Then
                    _picker.SelectedItem = item
                    Exit For
                End If
            Next
        End If
        _building = False
    End Sub

    Private Function IsNewDevicesTarget() As Boolean
        Return String.Equals(_target, NewDevices, StringComparison.Ordinal)
    End Function

    Private Function NewDeviceGrant(settings As RemoteControlSettings) As RemoteControlGrant
        Return ExternalControlModel.NewDeviceTemplateOrEmpty(settings, _entryId, _catalogue)
    End Function

    Private Function PickerText(target As String) As String
        If String.Equals(target, AllDevices, StringComparison.Ordinal) Then
            Return T("all-devices").Replace("{n}", _devices.Count.ToString(Globalization.CultureInfo.CurrentCulture))
        End If
        If String.Equals(target, NewDevices, StringComparison.Ordinal) Then
            Return T("new-devices") & " - " & T(ExternalControlModel.SummaryBadge(_settings.NewDeviceTemplate(_entryId), _catalogue))
        End If
        Dim row = _devices.FirstOrDefault(Function(d) String.Equals(d.DeviceId, target, StringComparison.Ordinal))
        Return If(row Is Nothing, target, DeviceLine(row))
    End Function

    ' The current target's rows.
    Private Function PickedDevices() As List(Of ExchangeDeviceRow)
        If IsNewDevicesTarget() Then Return New List(Of ExchangeDeviceRow)()
        If String.Equals(_target, AllDevices, StringComparison.Ordinal) Then Return _devices.ToList()
        Return _devices.Where(Function(d) String.Equals(d.DeviceId, _target, StringComparison.Ordinal)).ToList()
    End Function

    ' Read-only display default when a device has no stored grant yet. Live grants always get
    ' their real KeyId from ExchangeKitCommandListener; empty KeyIds are never persisted.
    Private Function GrantOf(settings As RemoteControlSettings, row As ExchangeDeviceRow) As RemoteControlGrant
        Dim grant = settings.Controller(_entryId, row.DeviceId)
        If grant IsNot Nothing Then Return grant
        Return RemoteControlGrant.EmptyController(row.DeviceId, "", row.Name, _catalogue)
    End Function

    Private Function SummaryBadgeOf(row As ExchangeDeviceRow) As String
        Return ExternalControlModel.SummaryBadge(_settings.Controller(_entryId, row.DeviceId), _catalogue)
    End Function

    ' Rebuilds the access table for the current pick: class heading rows in the fixed order, then
    ' each class's verb rows, row-basics first among the safe ones. On all-devices a verb whose
    ' devices differ has no mark and shows mixed.
    Private Sub RebuildTable()
        _building = True
        _rowsPanel.Children.Clear()
        Dim isOn = SafeTakesCommands()
        _t3Off.Visibility = If(isOn, Visibility.Collapsed, Visibility.Visible)
        _t3Empty.Visibility = If(isOn AndAlso _devices.Count = 0, Visibility.Visible, Visibility.Collapsed)
        _t3Main.Visibility = If(isOn AndAlso _devices.Count > 0, Visibility.Visible, Visibility.Collapsed)
        If Not isOn OrElse _devices.Count = 0 Then
            _building = False
            UpdateBulkEnabled(Nothing)
            Return
        End If

        Dim picked = PickedDevices()
        Dim aggregate = AggregateRows(picked)
        For Each risk In ClassOrder
            Dim classVerbs = _catalogue.Where(Function(v) v.Risk = risk).ToList()
            If classVerbs.Count = 0 Then Continue For
            _rowsPanel.Children.Add(BuildClassRow(risk, picked, aggregate))
            If risk = RemoteControlRisk.Safe Then
                Dim basics = classVerbs.Where(Function(v) RemoteControlBaseVerbs.IsBaseVerb(v.Name)).ToList()
                If basics.Count > 0 Then _rowsPanel.Children.Add(BuildBasicsRow(basics, picked, aggregate))
            End If
            For Each verb In classVerbs
                If RemoteControlBaseVerbs.IsBaseVerb(verb.Name) Then Continue For
                _rowsPanel.Children.Add(BuildVerbRow(verb, picked, aggregate))
            Next
        Next
        _building = False
        UpdateBulkEnabled(picked)
    End Sub

    ' Per-verb level tokens of the picked devices (or the new-devices template); a verb whose devices differ is "mixed".
    Private Function AggregateRows(picked As List(Of ExchangeDeviceRow)) As Dictionary(Of String, String)
        Dim rows As New Dictionary(Of String, String)(StringComparer.Ordinal)
        If IsNewDevicesTarget() Then
            Dim tpl = NewDeviceGrant(_settings)
            For Each verb In _catalogue
                rows(verb.Name) = ExternalControlModel.LevelToken(tpl.LevelFor(verb, _catalogue))
            Next
            Return rows
        End If
        For Each verb In _catalogue
            Dim tokens = picked.Select(Function(d) ExternalControlModel.LevelToken(GrantOf(_settings, d).LevelFor(verb, _catalogue))).Distinct().ToList()
            rows(verb.Name) = If(tokens.Count = 1, tokens(0), ExternalControlModel.MixedToken)
        Next
        Return rows
    End Function

    ' ---- T3 rows ----------------------------------------------------------------------------------

    Private Function NewRowGrid() As Grid
        Dim grid As New Grid()
        grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        For i = 1 To 3
            grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(60)})
        Next
        Return grid
    End Function

    Private Function BuildClassRow(risk As RemoteControlRisk, picked As List(Of ExchangeDeviceRow),
                                   aggregate As Dictionary(Of String, String)) As Control
        Dim grid = NewRowGrid()
        Dim classKey = ExternalControlModel.ClassKey(risk)
        Dim caption As New TextBlock() With {.Text = ExternalControlTexts.ClassName(classKey, _lang), .FontWeight = FontWeights.SemiBold,
                                             .Foreground = Role("TextPrimary"), .TextWrapping = TextWrapping.Wrap,
                                             .Margin = New Thickness(0, 6, 4, 0), .VerticalAlignment = VerticalAlignment.Center}
        Grid.SetColumn(caption, 0)
        grid.Children.Add(caption)
        AddCells(grid, "cell.class-" & classKey, ExternalControlTexts.ClassName(classKey, _lang), picked,
                 Function(settings) ClassAggregate(settings, picked, risk),
                 Sub(settings, level) ApplyClassLevelTo(settings, picked, risk, level),
                 alwaysCell:=True)
        Return RowBorder("class-" & classKey, ExternalControlTexts.ClassName(classKey, _lang), grid)
    End Function

    Private Function BuildVerbRow(verb As RemoteControlVerbInfo, picked As List(Of ExchangeDeviceRow),
                                  aggregate As Dictionary(Of String, String)) As Control
        Dim grid = NewRowGrid()
        Dim left As New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim caption As New TextBlock() With {.Text = VerbCaption(verb.Name), .Foreground = Role("TextPrimary"),
                                             .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(12, 0, 6, 0),
                                             .VerticalAlignment = VerticalAlignment.Center}
        left.Children.Add(caption)
        If String.Equals(aggregate(verb.Name), ExternalControlModel.MixedToken, StringComparison.Ordinal) AndAlso picked.Count > 1 Then
            Dim mixed As New TextBlock() With {.Text = T("mixed"), .Foreground = Role("TextMuted"),
                                                .VerticalAlignment = VerticalAlignment.Center}
            AutomationProperties.SetAutomationId(mixed, "mixed")
            AutomationProperties.SetName(mixed, T("mixed"))
            left.Children.Add(mixed)
        End If
        Grid.SetColumn(left, 0)
        grid.Children.Add(left)
        Dim asksHere = verb.Confirm = RemoteControlConfirm.Device
        If asksHere Then
            Dim note As New TextBlock() With {.Text = T("asks-here"), .Foreground = Role("TextMuted"),
                                              .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(4, 0, 4, 0),
                                              .VerticalAlignment = VerticalAlignment.Center}
            AutomationProperties.SetAutomationId(note, "asks-here")
            AutomationProperties.SetName(note, T("asks-here"))
            ' A confirm: device row shows asks-here in place of the col-always cell.
            Grid.SetColumn(note, 3)
            grid.Children.Add(note)
        End If
        AddCells(grid, "cell." & VerbId(verb.Name), VerbCaption(verb.Name), picked,
                 Function(settings) AggregateOf(settings, picked, verb),
                 Sub(settings, level) ApplyVerbLevelTo(settings, picked, {verb.Name}, level),
                 alwaysCell:=Not asksHere)
        Return RowBorder("row." & VerbId(verb.Name), VerbCaption(verb.Name), grid)
    End Function

    Private Function BuildBasicsRow(basics As List(Of RemoteControlVerbInfo), picked As List(Of ExchangeDeviceRow),
                                    aggregate As Dictionary(Of String, String)) As Control
        Dim grid = NewRowGrid()
        Dim left As New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim caption As New TextBlock() With {.Text = T("row-basics"), .Foreground = Role("TextPrimary"),
                                             .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(12, 0, 6, 0),
                                             .VerticalAlignment = VerticalAlignment.Center}
        left.Children.Add(caption)
        Dim tokens = basics.Select(Function(v) aggregate(v.Name)).Distinct().ToList()
        If (tokens.Count > 1 OrElse tokens.Contains(ExternalControlModel.MixedToken)) AndAlso picked.Count > 1 Then
            Dim mixed As New TextBlock() With {.Text = T("mixed"), .Foreground = Role("TextMuted"),
                                                .VerticalAlignment = VerticalAlignment.Center}
            AutomationProperties.SetAutomationId(mixed, "mixed")
            AutomationProperties.SetName(mixed, T("mixed"))
            left.Children.Add(mixed)
        End If
        Grid.SetColumn(left, 0)
        grid.Children.Add(left)
        Dim names = basics.Select(Function(v) v.Name).ToList()
        AddCells(grid, "cell.row-basics", T("row-basics"), picked,
                 Function(settings)
                     If IsNewDevicesTarget() Then
                         Dim tpl = NewDeviceGrant(settings)
                         Dim tplTokens = basics.Select(Function(b) ExternalControlModel.LevelToken(tpl.LevelFor(b, _catalogue))).Distinct().ToList()
                         Return If(tplTokens.Count = 1, tplTokens(0), ExternalControlModel.MixedToken)
                     End If
                     Dim levelTokens = picked.SelectMany(Function(d) basics.Select(Function(b) ExternalControlModel.LevelToken(GrantOf(settings, d).LevelFor(b, _catalogue)))).Distinct().ToList()
                     Return If(levelTokens.Count = 1, levelTokens(0), ExternalControlModel.MixedToken)
                 End Function,
                 Sub(settings, level) ApplyVerbLevelTo(settings, picked, names, level),
                 alwaysCell:=True)
        Return RowBorder("row.row-basics", T("row-basics"), grid)
    End Function

    ' The row's own tab stop: a focusable control that hands the keyboard to its cells, so Tab walks
    ' rows and Left/Right move between the row's level cells (WINDOW.md 0.25 section 4 T3).
    Private Function RowBorder(id As String, name As String, grid As Grid) As Control
        Dim row As New ContentControl() With {.Focusable = True, .IsTabStop = True, .BorderThickness = New Thickness(0),
                                              .Padding = New Thickness(0), .Margin = New Thickness(0, 2, 0, 0),
                                              .HorizontalContentAlignment = HorizontalAlignment.Stretch,
                                              .VerticalContentAlignment = VerticalAlignment.Center,
                                              .Content = grid}
        AutomationProperties.SetAutomationId(row, id)
        AutomationProperties.SetName(row, name)
        AddHandler row.GotKeyboardFocus, Sub(s, e)
                                             If Not ReferenceEquals(e.NewFocus, row) Then Return
                                             Dim radios = CellsOf(grid)
                                             Dim chosen = radios.FirstOrDefault(Function(r) CBool(r.IsChecked))
                                             If chosen Is Nothing AndAlso radios.Count > 0 Then chosen = radios(0)
                                             chosen?.Focus()
                                         End Sub
        Return row
    End Function

    Private Function CellsOf(grid As Grid) As List(Of RadioButton)
        Return grid.Children.OfType(Of RadioButton)().ToList()
    End Function

    ' The three level cells of one row (none/ask and, where the verb may take it, always). The
    ' checked radio is the row's one mark; choosing a level applies it at once.
    Private Sub AddCells(grid As Grid, idPrefix As String, caption As String, picked As List(Of ExchangeDeviceRow),
                         readLevel As Func(Of RemoteControlSettings, String),
                         apply As Action(Of RemoteControlSettings, RemoteControlGrantLevel),
                         alwaysCell As Boolean)
        Dim levels = New List(Of Tuple(Of String, RemoteControlGrantLevel)) From {
            Tuple.Create("none", RemoteControlGrantLevel.NoAccess),
            Tuple.Create("ask", RemoteControlGrantLevel.Ask)}
        If alwaysCell Then levels.Add(Tuple.Create("always", RemoteControlGrantLevel.Always))
        Dim column = 1
        For Each level In levels
            Dim token = readLevel(_settings)
            Dim radio As New RadioButton() With {.GroupName = idPrefix & ":" & _target,
                                                 .Focusable = True, .IsTabStop = False,
                                                 .HorizontalContentAlignment = HorizontalAlignment.Center,
                                                 .Foreground = Role("TextPrimary"),
                                                 .IsChecked = String.Equals(token, level.Item1, StringComparison.Ordinal)}
            ' The cell's accessible name is the command and the full level word (section 6: no-access,
            ' ask, always - the id keeps the section 3 "none" form).
            Dim word = T(If(String.Equals(level.Item1, "none", StringComparison.Ordinal), "no-access", level.Item1))
            AutomationProperties.SetAutomationId(radio, idPrefix & "." & level.Item1)
            AutomationProperties.SetName(radio, caption & ", " & word)
            Dim chosen = level
            AddHandler radio.Checked, Sub()
                                          If _building Then Return
                                          apply(_settings, chosen.Item2)
                                      End Sub
            AddHandler radio.PreviewKeyDown, Sub(s, e)
                                                 If e.Key <> Key.Left AndAlso e.Key <> Key.Right Then Return
                                                 Dim radios = CellsOf(grid)
                                                 Dim index = radios.IndexOf(TryCast(s, RadioButton))
                                                 If index < 0 Then Return
                                                 Dim [next] = index + If(e.Key = Key.Right, 1, -1)
                                                 If [next] < 0 OrElse [next] >= radios.Count Then Return
                                                 e.Handled = True
                                                 radios([next]).Focus()
                                             End Sub
            Grid.SetColumn(radio, column)
            grid.Children.Add(radio)
            column += 1
        Next
    End Sub

    ' The class heading's own mark: the level every verb of the class shares, mixed when they differ.
    Private Function ClassAggregate(settings As RemoteControlSettings, picked As List(Of ExchangeDeviceRow),
                                    risk As RemoteControlRisk) As String
        Dim verbs = _catalogue.Where(Function(v) v.Risk = risk).ToList()
        If IsNewDevicesTarget() Then
            Dim tpl = NewDeviceGrant(settings)
            Dim tplTokens = verbs.Select(Function(v) ExternalControlModel.LevelToken(tpl.LevelFor(v, _catalogue))).Distinct().ToList()
            Return If(tplTokens.Count = 1, tplTokens(0), ExternalControlModel.MixedToken)
        End If
        Dim tokens = picked.SelectMany(Function(d) verbs.Select(Function(v) ExternalControlModel.LevelToken(GrantOf(settings, d).LevelFor(v, _catalogue)))).Distinct().ToList()
        Return If(tokens.Count = 1, tokens(0), ExternalControlModel.MixedToken)
    End Function

    Private Function AggregateOf(settings As RemoteControlSettings, picked As List(Of ExchangeDeviceRow),
                                verb As RemoteControlVerbInfo) As String
        If IsNewDevicesTarget() Then
            Return ExternalControlModel.LevelToken(NewDeviceGrant(settings).LevelFor(verb, _catalogue))
        End If
        Dim tokens = picked.Select(Function(d) ExternalControlModel.LevelToken(GrantOf(settings, d).LevelFor(verb, _catalogue))).Distinct().ToList()
        Return If(tokens.Count = 1, tokens(0), ExternalControlModel.MixedToken)
    End Function

    ' ---- T3 acts ----------------------------------------------------------------------------------

    ' Sets one level on the named verbs of the picked devices or the new-devices template (row-basics couples its four).
    Private Sub ApplyVerbLevelTo(settings As RemoteControlSettings, picked As List(Of ExchangeDeviceRow),
                                 verbNames As IEnumerable(Of String), level As RemoteControlGrantLevel)
        Dim verbs = _catalogue.Where(Function(v) verbNames.Contains(v.Name, StringComparer.Ordinal)).ToList()
        Dim raising = level = RemoteControlGrantLevel.Always AndAlso verbs.Any(Function(v) v.Risk <> RemoteControlRisk.Safe)
        If IsNewDevicesTarget() Then
            If raising AndAlso Not PassAlwaysGate(verbs, singleDevice:=False) Then
                RebuildTable()
                Return
            End If
            Dim tplBefore = settings
            Dim tplAfter = settings
            Dim tpl = NewDeviceGrant(tplAfter)
            For Each verb In verbs
                Dim wanted = RemoteControlGrantLevels.ClampFor(verb.Confirm, level)
                tpl = tpl.WithVerb(verb, wanted, _catalogue)
            Next
            tplAfter = tplAfter.WithNewDeviceTemplate(_entryId, tpl)
            Commit(tplBefore, tplAfter, ExternalControlModel.CountGrantChanges(NewDeviceGrant(tplBefore), NewDeviceGrant(tplAfter), verbs, _catalogue))
            Return
        End If
        If raising AndAlso Not PassAlwaysGate(verbs, picked.Count = 1) Then
            RebuildTable()
            Return
        End If
        Dim before = settings
        Dim after = settings
        Dim changed = 0
        For Each row In picked
            Dim grant = GrantOf(after, row)
            For Each verb In verbs
                Dim wanted = RemoteControlGrantLevels.ClampFor(verb.Confirm, level)
                after = after.WithControllerOrDrop(_entryId, grant.WithVerb(verb, wanted, _catalogue))
                grant = GrantOf(after, row)
            Next
        Next
        changed = CountChanged(before, after, picked, verbs)
        Commit(before, after, changed)
    End Sub

    ' Sets the whole class group of the picked devices or the new-devices template.
    Private Sub ApplyClassLevelTo(settings As RemoteControlSettings, picked As List(Of ExchangeDeviceRow),
                                  risk As RemoteControlRisk, level As RemoteControlGrantLevel)
        Dim verbs = _catalogue.Where(Function(v) v.Risk = risk).ToList()
        Dim raising = level = RemoteControlGrantLevel.Always AndAlso risk <> RemoteControlRisk.Safe
        If IsNewDevicesTarget() Then
            If raising AndAlso Not PassAlwaysGate(verbs, singleDevice:=False) Then
                RebuildTable()
                Return
            End If
            Dim tplBefore = settings
            Dim updated = ExternalControlModel.ApplyClassLevel(NewDeviceGrant(tplBefore), risk, level, _catalogue)
            Dim tplAfter = tplBefore.WithNewDeviceTemplate(_entryId, updated)
            Commit(tplBefore, tplAfter, ExternalControlModel.CountGrantChanges(NewDeviceGrant(tplBefore), NewDeviceGrant(tplAfter), verbs, _catalogue))
            Return
        End If
        If raising AndAlso Not PassAlwaysGate(verbs, picked.Count = 1) Then
            RebuildTable()
            Return
        End If
        Dim before = settings
        Dim after = settings
        For Each row In picked
            Dim grant = GrantOf(after, row)
            after = after.WithControllerOrDrop(_entryId, ExternalControlModel.ApplyClassLevel(grant, risk, level, _catalogue))
        Next
        Commit(before, after, CountChanged(before, after, picked, verbs))
    End Sub

    ' One of the six bulk operations: bulk-all-to-all acts on every listed device plus new-devices;
    ' the others act on the picked device, on new-devices, or on every listed device.
    Private Sub RunBulk(op As String)
        If String.Equals(op, "bulk-all-to-all", StringComparison.Ordinal) Then
            If _devices.Count = 0 Then Return
            Dim classes = ExternalControlModel.NonSafeAlwaysClasses(_catalogue.Select(Function(v) v.Name), _catalogue)
            Dim names = String.Join(", ", ClassOrder.Select(Function(r) ExternalControlModel.ClassKey(r)).
                Where(Function(k) classes.Contains(k)).
                Select(Function(k) ExternalControlTexts.ClassName(k, _lang)))
            Dim body = T("bulk-all-to-all-body").Replace("{class names}", names)
            If Not AskAlways(body, "bulk-all-to-all-body") Then
                RebuildTable()
                Return
            End If
            Dim beforeAll = _settings
            Dim applied = ExternalControlModel.ApplyAllToAll(beforeAll, _entryId, _devices, _catalogue)
            Commit(beforeAll, applied.Item1, applied.Item2, isAllowAllToAll:=True)
            Return
        End If

        If IsNewDevicesTarget() Then
            If String.Equals(op, "bulk-copy", StringComparison.Ordinal) Then Return
            Dim tplOp = ExternalControlModel.BulkOp.None
            Select Case op
                Case "bulk-none" : tplOp = ExternalControlModel.BulkOp.None
                Case "bulk-safe" : tplOp = ExternalControlModel.BulkOp.Safe
                Case "bulk-ask" : tplOp = ExternalControlModel.BulkOp.Ask
                Case "bulk-always" : tplOp = ExternalControlModel.BulkOp.Always
                Case Else : Return
            End Select
            If tplOp = ExternalControlModel.BulkOp.Always AndAlso Not PassAlwaysGate(_catalogue, singleDevice:=False) Then
                RebuildTable()
                Return
            End If
            Dim tplBefore = _settings
            Dim tplUpdated = ExternalControlModel.ApplyBulk(NewDeviceGrant(tplBefore), tplOp, _catalogue)
            Dim tplAfter = tplBefore.WithNewDeviceTemplate(_entryId, tplUpdated)
            Dim tplChanged = ExternalControlModel.CountGrantChanges(NewDeviceGrant(tplBefore), NewDeviceGrant(tplAfter), _catalogue, _catalogue)
            Commit(tplBefore, tplAfter, tplChanged)
            Return
        End If

        Dim picked = PickedDevices()
        If picked.Count = 0 Then Return
        Dim operation = ExternalControlModel.BulkOp.None
        Select Case op
            Case "bulk-none" : operation = ExternalControlModel.BulkOp.None
            Case "bulk-safe" : operation = ExternalControlModel.BulkOp.Safe
            Case "bulk-ask" : operation = ExternalControlModel.BulkOp.Ask
            Case "bulk-always" : operation = ExternalControlModel.BulkOp.Always
            Case "bulk-copy"
                Dim source = picked.FirstOrDefault()
                If source Is Nothing OrElse picked.Count > 1 Then Return
                Dim sourceGrant = GrantOf(_settings, source)
                Dim others = _devices.Where(Function(d) Not String.Equals(d.DeviceId, source.DeviceId, StringComparison.Ordinal)).ToList()
                If others.Count = 0 Then Return
                Dim before = _settings
                Dim after = _settings
                Dim changed = 0
                For Each row In others
                    after = after.WithControllerOrDrop(_entryId, ExternalControlModel.ApplyBulk(GrantOf(after, row), ExternalControlModel.BulkOp.Copy, _catalogue, sourceGrant))
                Next
                changed = CountChanged(before, after, others, _catalogue)
                Commit(before, after, changed)
                Return
            Case Else : Return
        End Select

        If operation = ExternalControlModel.BulkOp.Always AndAlso
           Not PassAlwaysGate(_catalogue, picked.Count = 1) Then
            RebuildTable()
            Return
        End If

        Dim beforeBulk = _settings
        Dim afterBulk = _settings
        Dim count = 0
        For Each row In picked
            afterBulk = afterBulk.WithControllerOrDrop(_entryId, ExternalControlModel.ApplyBulk(GrantOf(afterBulk, row), operation, _catalogue))
        Next
        count = CountChanged(beforeBulk, afterBulk, picked, _catalogue)
        Commit(beforeBulk, afterBulk, count)
    End Sub

    ' The undo of the last act: it restores exactly the levels before it and goes.
    Private Sub RunUndo()
        Dim undo = ExternalControlModel.TakeUndo()
        If undo Is Nothing Then
            UpdateUndoLine(0, False)
            RebuildTable()
            Return
        End If
        Dim persisted As RemoteControlSettings = Nothing
        If TryPersistGrantChange(_settings, undo.Item1, persisted) Then
            _settings = persisted
            _lastSettingsStamp = FileStamp(ExternalControlStore.SettingsPath(_entryId))
            UpdateUndoLine(0, False)
            HideSaveFailed()
        Else
            ShowSaveFailed()
        End If
        RebuildPicker()
        RebuildTable()
    End Sub

    ' Counts the (device, verb) levels an act changed.
    Private Function CountChanged(before As RemoteControlSettings, after As RemoteControlSettings,
                                  picked As List(Of ExchangeDeviceRow), verbs As List(Of RemoteControlVerbInfo)) As Integer
        Dim changed = 0
        For Each row In picked
            Dim b = GrantOf(before, row)
            Dim a = GrantOf(after, row)
            For Each verb In verbs
                If b.LevelFor(verb, _catalogue) <> a.LevelFor(verb, _catalogue) Then changed += 1
            Next
        Next
        Return changed
    End Function

    ' Saves one act: the undo snapshot and the undo line follow it; a failed save restores every
    ' level of the act and shows save-failed (WINDOW.md 0.25/0.26 section 4 T3).
    Private Sub Commit(before As RemoteControlSettings, after As RemoteControlSettings, changed As Integer,
                       Optional isAllowAllToAll As Boolean = False)
        Dim persisted As RemoteControlSettings = Nothing
        If TryPersistGrantChange(before, after, persisted, isAllowAllToAll) Then
            _settings = persisted
            _lastSettingsStamp = FileStamp(ExternalControlStore.SettingsPath(_entryId))
            ExternalControlModel.RememberUndo(before, changed)
            UpdateUndoLine(changed, True)
            HideSaveFailed()
        Else
            _settings = before
            ShowSaveFailed()
        End If
        RebuildPicker()
        RebuildTable()
    End Sub

    Private Function ActiveListener() As IExternalControlListener
        If ListenerForTest IsNot Nothing Then Return ListenerForTest.Invoke()
        Return _listenerProvider?.Invoke()
    End Function

    ' Routes grant edits through ExchangeKitCommandListener whenever live so new controllers
    ' receive real KeyId values from the directory; offline edits refuse empty-KeyId creation.
    Private Function TryPersistGrantChange(before As RemoteControlSettings, after As RemoteControlSettings,
                                           ByRef persisted As RemoteControlSettings,
                                           Optional isAllowAllToAll As Boolean = False) As Boolean
        persisted = before
        If SaveForTest IsNot Nothing Then
            If Not SaveForTest(after) Then Return False
            persisted = after
            Return True
        End If
        Dim changedIds = ExternalControlStore.ChangedDeviceIds(_entryId, before, after, _catalogue)
        Dim tplChanged = ExternalControlStore.NewDeviceTemplateChanged(_entryId, before, after, _catalogue)
        If changedIds.Count = 0 AndAlso Not tplChanged Then
            persisted = before
            Return True
        End If
        Dim listener = ActiveListener()
        If listener IsNot Nothing Then
            If isAllowAllToAll Then
                If listener.AllowAllToAll() Then
                    persisted = ExternalControlStore.LoadSettings(_entryId).MigrateForCatalogue(_catalogue).WithListening(SafeTakesCommands())
                    Return True
                End If
                Return False
            End If
            Dim devicesOk = (changedIds.Count = 0) OrElse ExternalControlStore.ApplyGrantDelta(listener, _entryId, changedIds, before, after, _catalogue)
            Dim tplOk = devicesOk AndAlso ((Not tplChanged) OrElse ExternalControlStore.ApplyNewDeviceTemplateDelta(listener, _entryId, before, after, _catalogue))
            If tplOk Then
                persisted = ExternalControlStore.LoadSettings(_entryId).MigrateForCatalogue(_catalogue).WithListening(SafeTakesCommands())
                Return True
            End If
            ' Best-effort rollback of any partial mutation applied before the failing call.
            Dim currentOnDisk = ExternalControlStore.LoadSettings(_entryId)
            If changedIds.Count > 0 Then
                ExternalControlStore.ApplyGrantDelta(listener, _entryId, changedIds, currentOnDisk, before, _catalogue)
            End If
            If tplChanged Then
                ExternalControlStore.ApplyNewDeviceTemplateDelta(listener, _entryId, currentOnDisk, before, _catalogue)
            End If
            Return False
        End If
        Dim sanitized = ExternalControlStore.SanitizeOfflineUpdate(_entryId, changedIds, before, after)
        If sanitized Is Nothing Then Return False
        If Not ExternalControlStore.TrySaveSettings(sanitized, _entryId) Then Return False
        persisted = sanitized.WithListening(SafeTakesCommands())
        Return True
    End Function

    Private Sub UpdateUndoLine(changed As Integer, visible As Boolean)
        _undoLine.Text = T("bulk-done").Replace("{n}", changed.ToString(Globalization.CultureInfo.CurrentCulture))
        _undoLine.Visibility = If(visible AndAlso changed > 0, Visibility.Visible, Visibility.Collapsed)
        _undoButton.Visibility = _undoLine.Visibility
    End Sub

    Private Sub ShowSaveFailed()
        _saveFailed.Visibility = Visibility.Visible
    End Sub

    Private Sub HideSaveFailed()
        _saveFailed.Visibility = Visibility.Collapsed
    End Sub

    Friend ReadOnly Property SaveFailedVisible As Boolean
        Get
            Return _saveFailed.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property UndoVisible As Boolean
        Get
            Return _undoLine.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property UndoText As String
        Get
            Return _undoLine.Text
        End Get
    End Property

    ' An operation that would change nothing is disabled; bulk-copy wants exactly one listed device
    ' picked (it hands that device's levels to every other listed device); bulk-all-to-all is disabled
    ' only when every listed device and new-devices are already at their highest grantable levels.
    Private Sub UpdateBulkEnabled(picked As List(Of ExchangeDeviceRow))
        If picked Is Nothing OrElse (Not IsNewDevicesTarget() AndAlso picked.Count = 0) Then
            For Each pair In _bulk
                pair.Value.IsEnabled = False
            Next
            Return
        End If
        For Each pair In _bulk
            Dim op = pair.Key
            If String.Equals(op, "bulk-all-to-all", StringComparison.Ordinal) Then
                Dim allMax = _devices.All(Function(d)
                                              Dim g = GrantOf(_settings, d)
                                              Return _catalogue.All(Function(v) g.LevelFor(v, _catalogue) = RemoteControlGrantLevels.ClampFor(v.Confirm, RemoteControlGrantLevel.Always))
                                          End Function)
                Dim tpl = NewDeviceGrant(_settings)
                Dim tplMax = _catalogue.All(Function(v) tpl.LevelFor(v, _catalogue) = RemoteControlGrantLevels.ClampFor(v.Confirm, RemoteControlGrantLevel.Always))
                pair.Value.IsEnabled = _devices.Count > 0 AndAlso (Not allMax OrElse Not tplMax)
                Continue For
            End If
            If String.Equals(op, "bulk-copy", StringComparison.Ordinal) Then
                pair.Value.IsEnabled = Not IsNewDevicesTarget() AndAlso Not String.Equals(_target, AllDevices, StringComparison.Ordinal) AndAlso
                    picked.Count = 1 AndAlso _devices.Count > 1
                Continue For
            End If
            Dim operation = ExternalControlModel.BulkOp.None
            Select Case op
                Case "bulk-none" : operation = ExternalControlModel.BulkOp.None
                Case "bulk-safe" : operation = ExternalControlModel.BulkOp.Safe
                Case "bulk-ask" : operation = ExternalControlModel.BulkOp.Ask
                Case "bulk-always" : operation = ExternalControlModel.BulkOp.Always
                Case Else : Continue For
            End Select
            If IsNewDevicesTarget() Then
                Dim tpl = NewDeviceGrant(_settings)
                Dim afterTpl = ExternalControlModel.ApplyBulk(tpl, operation, _catalogue)
                pair.Value.IsEnabled = ExternalControlModel.CountGrantChanges(tpl, afterTpl, _catalogue, _catalogue) > 0
                Continue For
            End If
            Dim wouldChange = False
            For Each row In picked
                Dim grant = GrantOf(_settings, row)
                Dim after = ExternalControlModel.ApplyBulk(grant, operation, _catalogue)
                For Each verb In _catalogue
                    If grant.LevelFor(verb, _catalogue) <> after.LevelFor(verb, _catalogue) Then
                        wouldChange = True
                        Exit For
                    End If
                Next
                If wouldChange Then Exit For
            Next
            pair.Value.IsEnabled = wouldChange
        Next
    End Sub

    ' ---- the question before always ----------------------------------------------------------------

    ' Who an act names: the picked device's name, new-devices, or the all-devices caption.
    Private Function WhoText() As String
        If String.Equals(_target, AllDevices, StringComparison.Ordinal) Then
            Return T("all-devices").Replace("{n}", _devices.Count.ToString(Globalization.CultureInfo.CurrentCulture))
        End If
        If IsNewDevicesTarget() Then
            Return T("new-devices")
        End If
        Dim row = _devices.FirstOrDefault(Function(d) String.Equals(d.DeviceId, _target, StringComparison.Ordinal))
        Return If(row Is Nothing, _target, row.Name)
    End Function

    ' Raising any command outside safe to always asks first (once per act, once per class for
    ' single rows while the window is open); cancel holds the focus and changes nothing. A
    ' single-device, single-class, single-verb act uses always-body; an act over several commands
    ' or devices uses bulk-always-body naming who and every non-safe class concerned.
    Private Function PassAlwaysGate(verbs As List(Of RemoteControlVerbInfo), singleDevice As Boolean) As Boolean
        Dim classes = ExternalControlModel.NonSafeAlwaysClasses(verbs.Select(Function(v) v.Name), _catalogue)
        If classes.Count = 0 Then Return True
        Dim fresh = classes.Where(Function(k) Not _confirmedClasses.Contains(k)).ToList()
        If fresh.Count = 0 Then Return True
        Dim body As String
        Dim bodyId As String
        If singleDevice AndAlso fresh.Count = 1 AndAlso verbs.Count = 1 Then
            body = T("always-body").Replace("{deviceName}", WhoText())
            bodyId = "always-body"
        Else
            Dim names = String.Join(", ", fresh.Select(Function(k) ExternalControlTexts.ClassName(k, _lang)))
            body = T("bulk-always-body").Replace("{who}", WhoText()).Replace("{class names}", names)
            bodyId = "bulk-always-body"
        End If
        If AskAlways(body, bodyId) Then
            For Each k In fresh
                _confirmedClasses.Add(k)
            Next
            Return True
        End If
        Return False
    End Function

    Private Function AskAlways(bodyText As String, bodyId As String) As Boolean
        If ConfirmAlwaysForTest IsNot Nothing Then Return ConfirmAlwaysForTest.Invoke(bodyText, bodyId)
        Dim dialog = BuildAlwaysDialog(bodyText, bodyId)
        dialog.Owner = Window.GetWindow(_panel)
        Return dialog.ShowDialog().GetValueOrDefault()
    End Function

    ' The themed always question: always / cancel, cancel the default and the focus (the
    ' self-test reads the same builder without showing it).
    Friend Function BuildAlwaysDialog(bodyText As String, Optional bodyId As String = Nothing) As Window
        Dim w = RunDialogParts.MakeWindow(T("always-title"), _role)
        AutomationProperties.SetAutomationId(w, "always-title")
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim text As New TextBlock() With {.Text = bodyText, .MaxWidth = 480, .TextWrapping = TextWrapping.Wrap}
        If Not String.IsNullOrEmpty(bodyId) Then AutomationProperties.SetAutomationId(text, bodyId)
        stack.Children.Add(text)
        Dim always As New Button() With {.Content = T("always"), .Padding = New Thickness(10, 2, 10, 2),
                                         .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(always, "always")
        AutomationProperties.SetName(always, T("always"))
        Dim cancel As New Button() With {.Content = T("cancel"), .Padding = New Thickness(10, 2, 10, 2),
                                        .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")}
        cancel.IsDefault = True
        cancel.IsCancel = True
        AutomationProperties.SetAutomationId(cancel, "cancel")
        AutomationProperties.SetName(cancel, T("cancel"))
        AddHandler always.Click, Sub() w.DialogResult = True
        stack.Children.Add(RunDialogParts.ButtonRow(always, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() cancel.Focus()
        Return w
    End Function

    ' The self-test pre-confirms a class to drive the once-per-class rule without a dialog.
    Friend Sub ConfirmClassForTest(classKey As String)
        _confirmedClasses.Add(classKey)
    End Sub

    ' ---- T4 - Commands this program accepts --------------------------------------------------------

    Private Function BuildT4() As Expander
        _t4Body = New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}
        For Each risk In ClassOrder
            Dim verbs = _catalogue.Where(Function(v) v.Risk = risk).ToList()
            If verbs.Count = 0 Then Continue For
            Dim classKey = ExternalControlModel.ClassKey(risk)
            Dim heading As New TextBlock() With {.Text = ExternalControlTexts.ClassName(classKey, _lang), .FontWeight = FontWeights.SemiBold,
                                                 .Foreground = Role("TextPrimary"), .TextWrapping = TextWrapping.Wrap,
                                                 .Margin = New Thickness(0, 4, 0, 2)}
            AutomationProperties.SetAutomationId(heading, "accepted-class." & classKey)
            AutomationProperties.SetName(heading, heading.Text)
            _t4Body.Children.Add(heading)
            For Each verb In verbs
                Dim line As New TextBlock() With {.Foreground = Role("TextPrimary"), .TextWrapping = TextWrapping.Wrap,
                                                  .Margin = New Thickness(0, 0, 0, 2)}
                Dim text = VerbCaption(verb.Name)
                If verb.Confirm = RemoteControlConfirm.Device Then text &= " - " & T("asks-here")
                line.Text = text
                AutomationProperties.SetName(line, text)
                _t4Body.Children.Add(line)
            Next
        Next
        Return Section("t4", False, _t4Body)
    End Function

    ' ---- T5 - Recent requests ----------------------------------------------------------------------

    Private Function BuildT5() As Expander
        Dim body As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 0)}
        _t5Lines = New StackPanel()
        body.Children.Add(_t5Lines)
        _t5Empty = WordLine("t5-empty")
        body.Children.Add(_t5Empty)
        _openLogButton = New Button() With {.Content = T("open-log"), .Margin = New Thickness(0, 6, 0, 0),
                                            .Padding = New Thickness(10, 2, 10, 2),
                                            .Background = Role("Control"), .Foreground = Role("TextPrimary"),
                                            .BorderBrush = Role("Border")}
        AutomationProperties.SetAutomationId(_openLogButton, "open-log")
        AutomationProperties.SetName(_openLogButton, T("open-log"))
        AddHandler _openLogButton.Click, Sub() _openLog?.Invoke()
        body.Children.Add(_openLogButton)
        Return Section("t5", True, body)
    End Function

    ' The last 20 lines of the rule-11 log, newest first; no Clear (the log is the person's record).
    Friend Sub RefreshRecent()
        Dim lines = ExternalControlModel.ReadRecentRequests(ExternalControlModel.RecentLogPath(), ExternalControlModel.RecentLogMaxLines)
        _t5Lines.Children.Clear()
        For Each line In lines
            _t5Lines.Children.Add(New TextBlock() With {.Text = line, .TextWrapping = TextWrapping.Wrap,
                                                        .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 2)})
        Next
        _t5Empty.Visibility = If(lines.Count = 0, Visibility.Visible, Visibility.Collapsed)
        _openLogButton.IsEnabled = _openLog IsNot Nothing
        _lastLogStamp = FileStamp(ExternalControlModel.RecentLogPath())
    End Sub

    Friend ReadOnly Property RecentLines As List(Of String)
        Get
            Return _t5Lines.Children.OfType(Of TextBlock)().Select(Function(t) t.Text).ToList()
        End Get
    End Property

End Class

' T2 - Waiting for your answer (WINDOW.md 0.25 section 4): one row per open request, the words of
' the prompt and its allow and decline buttons. The window pins this panel above both views while a
' confirmation is open; answering here answers the prompt too, and the row goes at once.
Friend Class ExternalControlConsentPanel

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _panel As New StackPanel()
    Private ReadOnly _rows As New StackPanel()
    Private ReadOnly _open As New List(Of ConsentRow)()

    ' The parts of one open request that change after the row is built.
    Private NotInheritable Class ConsentRow
        Public Property Id As String
        Public Property Root As StackPanel
        Public Property Countdown As TextBlock
        Public Property Allow As Button
        Public Property Decline As Button
    End Class

    Public Sub New(lang As String, role As Func(Of String, Brush))
        _lang = lang
        _role = role
        Dim header As New TextBlock() With {.Text = ExternalControlTexts.T("t2", lang), .FontWeight = FontWeights.SemiBold,
                                            .Foreground = role("TextPrimary")}
        System.Windows.Automation.AutomationProperties.SetAutomationId(header, "t2")
        _panel.Children.Add(header)
        _panel.Children.Add(_rows)
    End Sub

    Public ReadOnly Property Panel As StackPanel
        Get
            Return _panel
        End Get
    End Property

    ' Runs every second while a request is open. A row lives as long as its request: only the countdown changes,
    ' so the keyboard focus and a click in progress on its buttons survive the tick.
    Public Sub Update(pending As List(Of ExternalControlPending), now As DateTimeOffset)
        For i = _open.Count - 1 To 0 Step -1
            Dim id = _open(i).Id
            If Not pending.Any(Function(p) String.Equals(p.Id, id, StringComparison.Ordinal)) Then
                _rows.Children.Remove(_open(i).Root)
                _open.RemoveAt(i)
            End If
        Next
        Dim n = 0
        For Each item In pending
            n += 1
            Dim row = _open.FirstOrDefault(Function(r) String.Equals(r.Id, item.Id, StringComparison.Ordinal))
            If row Is Nothing Then
                row = BuildRow(item)
                _open.Add(row)
                _rows.Children.Add(row.Root)
            End If
            Dim number = n.ToString(Globalization.CultureInfo.InvariantCulture)
            System.Windows.Automation.AutomationProperties.SetAutomationId(row.Root, "pending." & number)
            System.Windows.Automation.AutomationProperties.SetAutomationId(row.Allow, "allow." & number)
            System.Windows.Automation.AutomationProperties.SetAutomationId(row.Decline, "decline." & number)
            row.Countdown.Text = ExternalControlTexts.T("prompt-countdown", _lang).Replace("{n}",
                                     ExternalControlConsent.SecondsLeft(item, now).ToString(Globalization.CultureInfo.CurrentCulture))
        Next
    End Sub

    Private Function BuildRow(item As ExternalControlPending) As ConsentRow
        Dim root As New StackPanel() With {.Margin = New Thickness(0, 4, 0, 6)}
        root.Children.Add(New TextBlock() With {.Text = item.BodyText, .TextWrapping = TextWrapping.Wrap,
                                                .Foreground = _role("TextPrimary")})
        root.Children.Add(New TextBlock() With {.Text = ExternalControlTexts.T("prompt-kind", _lang).Replace("{class name}",
                                                            ExternalControlTexts.ClassName(item.ClassKey, _lang)),
                                                .Foreground = _role("TextMuted")})
        Dim countdown As New TextBlock() With {.Foreground = _role("TextMuted")}
        root.Children.Add(countdown)
        Dim buttons As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 4, 0, 0)}
        Dim allow = AnswerButton("allow", item.Id, True)
        allow.Margin = New Thickness(0, 0, 6, 0)
        Dim decline = AnswerButton("decline", item.Id, False)
        buttons.Children.Add(allow)
        buttons.Children.Add(decline)
        root.Children.Add(buttons)
        Return New ConsentRow() With {.Id = item.Id, .Root = root, .Countdown = countdown, .Allow = allow, .Decline = decline}
    End Function

    Private Function AnswerButton(textKey As String, id As String, accepted As Boolean) As Button
        Dim button As New Button() With {.Content = ExternalControlTexts.T(textKey, _lang), .Padding = New Thickness(10, 2, 10, 2),
                                         .Background = _role("Control"), .Foreground = _role("TextPrimary"),
                                         .BorderBrush = _role("Border")}
        System.Windows.Automation.AutomationProperties.SetName(button, ExternalControlTexts.T(textKey, _lang))
        AddHandler button.Click, Sub() ExternalControlConsent.Resolve(id, accepted)
        Return button
    End Function

End Class
