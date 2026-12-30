Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Interop

' The single-act link window (link-screen) and SAS approver confirmation prompt (link-sas-prompt)
' (FILEDO-1649, DEVICE-EXCHANGE 1.43 section 67, REMOTE-CONTROL 0.29 rules 32 to 36,
' WINDOW.md 0.29 sections 3, 4a, and 6).
' Never asks which mode to use:
' - signed out: "Open link file" (link file or QR picture) or paste link; no address/login/password;
'   device name is ExchangeDeviceName.DefaultName().
' - signed in & linked (or no other linked device): QR picture (link-qr) and "Save link file"
'   (link-file-save), closes with a note when joined, renews automatically on expiry.
' - signed in & unlinked while another account device is linked: 6-digit SAS code (link-sas-code).
' - server without circle feature: shows my-devices-server-update.
' Closing the window disposes any active invitation or aborts any pending SAS join.
Public NotInheritable Class ExchangeSasApprovalDialog
    Inherits Window

    Public ReadOnly Property PromptText As TextBlock
    Public ReadOnly Property CodeText As TextBlock
    Public ReadOnly Property ConfirmButton As Button
    Public ReadOnly Property CancelButton As Button
    Public Property Approved As Boolean

    Public Sub New(prompt As ExchangeCircleSasPromptInfo, lang As String, role As Func(Of String, Brush))
        Dim pal = DialogPalette.Resolve(Nothing, role)
        FlatButtons.Dress(Me)
        RunDialogParts.ApplyControlResources(Me, pal)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, pal.IsDarkTitleBar)
        Title = PersonalTexts.T("link-screen", lang)
        AutomationProperties.SetAutomationId(Me, "link-sas-prompt-dialog")
        AutomationProperties.SetName(Me, Title)
        SizeToContent = SizeToContent.WidthAndHeight
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = pal.WindowSurface
        Foreground = pal.TextPrimary

        Dim joinerName = If(prompt Is Nothing OrElse String.IsNullOrWhiteSpace(prompt.JoinerDeviceName),
                            ExchangeTexts.T("exch.recv.unknown", lang),
                            prompt.JoinerDeviceName.Trim())
        Dim code = If(prompt Is Nothing, "", If(prompt.SasCode, "").Trim())

        Dim stack As New StackPanel() With {.Margin = New Thickness(14), .MaxWidth = 520}
        PromptText = New TextBlock() With {
            .Text = PersonalTexts.Format("link-sas-prompt", lang, "{deviceName}", joinerName),
            .FontWeight = FontWeights.SemiBold,
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = pal.TextPrimary
        }
        AutomationProperties.SetAutomationId(PromptText, "link-sas-prompt")
        stack.Children.Add(PromptText)

        CodeText = New TextBlock() With {
            .Text = PersonalTexts.Format("link-sas-code", lang, "{code}", code),
            .TextWrapping = TextWrapping.Wrap,
            .FontSize = 16,
            .FontWeight = FontWeights.Bold,
            .Margin = New Thickness(0, 10, 0, 0),
            .Foreground = pal.Accent
        }
        AutomationProperties.SetAutomationId(CodeText, "link-sas-code")
        stack.Children.Add(CodeText)

        Dim note As New TextBlock() With {
            .Text = PersonalTexts.T("link-opt-in-note", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 10, 0, 0),
            .Foreground = pal.TextMuted
        }
        AutomationProperties.SetAutomationId(note, "link-opt-in-note")
        stack.Children.Add(note)

        ConfirmButton = MakeButton(PersonalTexts.T("link-confirm", lang), pal.HelpRole)
        ConfirmButton.IsDefault = False
        AutomationProperties.SetAutomationId(ConfirmButton, "link-confirm")
        AddHandler ConfirmButton.Click, Sub()
                                            Approved = True
                                            DialogResult = True
                                        End Sub

        CancelButton = MakeButton(CommanderText.T("hed.cancel", lang), pal.HelpRole)
        ' Safe answer is always the default and holds initial focus.
        CancelButton.IsDefault = True
        CancelButton.IsCancel = True
        AddHandler CancelButton.Click, Sub()
                                           Approved = False
                                           DialogResult = False
                                       End Sub

        Dim buttons = ButtonRow(CancelButton, ConfirmButton)
        stack.Children.Add(buttons)
        Content = stack
        AddHandler Loaded, Sub() CancelButton.Focus()
    End Sub

    Public Shared Function Ask(owner As Window, prompt As ExchangeCircleSasPromptInfo, lang As String,
                               role As Func(Of String, Brush), Optional ct As CancellationToken = Nothing) As Boolean
        Dim dlg As New ExchangeSasApprovalDialog(prompt, lang, role)
        If owner IsNot Nothing Then
            dlg.Owner = owner
            dlg.FontFamily = owner.FontFamily
        End If
        Dim reg As CancellationTokenRegistration = Nothing
        If ct.CanBeCanceled Then
            reg = ct.Register(Sub() dlg.Dispatcher.BeginInvoke(Sub()
                                                                   If dlg.IsLoaded Then dlg.Close()
                                                               End Sub))
        End If
        Try
            Return dlg.ShowDialog().GetValueOrDefault() AndAlso dlg.Approved
        Finally
            reg.Dispose()
        End Try
    End Function
End Class

Public NotInheritable Class ExchangeLinkWindow
    Inherits Window

    Private ReadOnly _ops As IExchangeLinkOperations
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _inviteWaitMs As Integer
    Private ReadOnly _sasWaitMs As Integer
    Private ReadOnly _confirmTrustOverride As Func(Of String, String, Boolean)
    Private ReadOnly _forceJoinOnly As Boolean

    Private ReadOnly _optInNote As TextBlock
    Private ReadOnly _loadingPanel As StackPanel
    Private ReadOnly _unsupportedPanel As StackPanel
    Private ReadOnly _unsupportedText As TextBlock
    Private ReadOnly _invitePanel As StackPanel
    Private ReadOnly _inviteHeading As TextBlock
    Private ReadOnly _qrImage As Image
    Private ReadOnly _saveFileButton As Button
    Private ReadOnly _joinPanel As StackPanel
    Private ReadOnly _joinHeading As TextBlock
    Private ReadOnly _openFileButton As Button
    Private ReadOnly _pasteBox As TextBox
    Private ReadOnly _confirmButton As Button
    Private ReadOnly _sasPanel As StackPanel
    Private ReadOnly _sasPeerText As TextBlock
    Private ReadOnly _sasCodeText As TextBlock
    Private ReadOnly _statusText As TextBlock
    Private ReadOnly _closeButton As Button

    Private _cts As New CancellationTokenSource()
    Private _invite As IExchangeCircleLinkInvite
    Private _sasJoin As IExchangeCircleSasJoin
    Private _pendingInput As ExchangeKitCircleLinkInput
    Private _closed As Boolean
    Private _started As Boolean
    Private _autoRenewCount As Integer
    Private _activeMode As ExchangeLinkMode = ExchangeLinkMode.Loading

    Public Property JoinSucceeded As Boolean
    Public Property JoinReply As ExchangeCircleJoinReply
    Public Property JoinedNote As String = ""
    Public Property DidEnrollNewAccount As Boolean

    Friend ReadOnly Property CurrentMode As ExchangeLinkMode
        Get
            Return _activeMode
        End Get
    End Property

    Friend ReadOnly Property AutoRenewCount As Integer
        Get
            Return _autoRenewCount
        End Get
    End Property

    Friend ReadOnly Property StatusMessage As String
        Get
            Return _statusText.Text
        End Get
    End Property

    Friend ReadOnly Property ActiveInvite As IExchangeCircleLinkInvite
        Get
            Return _invite
        End Get
    End Property

    Friend ReadOnly Property ActiveSasJoin As IExchangeCircleSasJoin
        Get
            Return _sasJoin
        End Get
    End Property

    Friend ReadOnly Property QrImageControl As Image
        Get
            Return _qrImage
        End Get
    End Property

    Friend ReadOnly Property SaveFileButton As Button
        Get
            Return _saveFileButton
        End Get
    End Property

    Friend ReadOnly Property OpenFileButton As Button
        Get
            Return _openFileButton
        End Get
    End Property

    Friend ReadOnly Property ConfirmButtonControl As Button
        Get
            Return _confirmButton
        End Get
    End Property

    Friend ReadOnly Property PasteTextBox As TextBox
        Get
            Return _pasteBox
        End Get
    End Property

    Friend ReadOnly Property SasCodeControl As TextBlock
        Get
            Return _sasCodeText
        End Get
    End Property

    Friend ReadOnly Property OptInNoteControl As TextBlock
        Get
            Return _optInNote
        End Get
    End Property

    Friend ReadOnly Property UnsupportedTextControl As TextBlock
        Get
            Return _unsupportedText
        End Get
    End Property

    Friend ReadOnly Property IsForceJoinOnly As Boolean
        Get
            Return _forceJoinOnly
        End Get
    End Property

    Friend ReadOnly Property InviteHeadingControl As TextBlock
        Get
            Return _inviteHeading
        End Get
    End Property

    Friend ReadOnly Property JoinHeadingControl As TextBlock
        Get
            Return _joinHeading
        End Get
    End Property

    Friend ReadOnly Property InvitePanelControl As StackPanel
        Get
            Return _invitePanel
        End Get
    End Property

    Friend ReadOnly Property JoinPanelControl As StackPanel
        Get
            Return _joinPanel
        End Get
    End Property

    Public Sub New(lang As String, role As Func(Of String, Brush), Optional forceJoinOnly As Boolean = False)
        Me.New(New DefaultExchangeLinkOperations(), lang, role, forceJoinOnly:=forceJoinOnly)
    End Sub

    Friend Sub New(ops As IExchangeLinkOperations, lang As String, role As Func(Of String, Brush),
                   Optional inviteWaitMs As Integer = ExchangeLink.DefaultInviteWaitMs,
                   Optional sasWaitMs As Integer = ExchangeLink.DefaultSasWaitMs,
                   Optional confirmTrust As Func(Of String, String, Boolean) = Nothing,
                   Optional forceJoinOnly As Boolean = False)
        If ops Is Nothing Then Throw New ArgumentNullException(NameOf(ops))
        _ops = ops
        _lang = lang
        _role = role
        _inviteWaitMs = If(inviteWaitMs > 0, inviteWaitMs, ExchangeLink.DefaultInviteWaitMs)
        _sasWaitMs = If(sasWaitMs > 0, sasWaitMs, ExchangeLink.DefaultSasWaitMs)
        _confirmTrustOverride = confirmTrust
        _forceJoinOnly = forceJoinOnly

        Dim pal = DialogPalette.Resolve(Nothing, role)
        FlatButtons.Dress(Me)
        RunDialogParts.ApplyControlResources(Me, pal)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, pal.IsDarkTitleBar)

        Title = PersonalTexts.T("link-screen", lang)
        AutomationProperties.SetAutomationId(Me, "link-screen")
        AutomationProperties.SetName(Me, Title)
        SizeToContent = SizeToContent.WidthAndHeight
        ResizeMode = ResizeMode.NoResize
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        ShowInTaskbar = False
        Background = pal.WindowSurface
        Foreground = pal.TextPrimary

        Dim stack As New StackPanel() With {.Margin = New Thickness(14), .MinWidth = 420, .MaxWidth = 520}

        ' Always present on every state (WINDOW.md 0.29 section 4a, P8).
        _optInNote = New TextBlock() With {
            .Text = PersonalTexts.T("link-opt-in-note", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 0, 0, 10),
            .Foreground = pal.TextPrimary
        }
        AutomationProperties.SetAutomationId(_optInNote, "link-opt-in-note")
        stack.Children.Add(_optInNote)

        ' Loading state.
        _loadingPanel = New StackPanel()
        _loadingPanel.Children.Add(New TextBlock() With {
            .Text = ExchangeTexts.T("exch.link.loading", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = pal.TextMuted
        })
        stack.Children.Add(_loadingPanel)

        ' Server without circle feature.
        _unsupportedPanel = New StackPanel() With {.Visibility = Visibility.Collapsed}
        _unsupportedText = New TextBlock() With {
            .Text = PersonalTexts.T("my-devices-server-update", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = pal.TextPrimary
        }
        AutomationProperties.SetAutomationId(_unsupportedText, "my-devices-server-update")
        _unsupportedPanel.Children.Add(_unsupportedText)
        stack.Children.Add(_unsupportedPanel)

        ' Invite state (QR picture + Save link file).
        _invitePanel = New StackPanel() With {.Visibility = Visibility.Collapsed}
        _inviteHeading = New TextBlock() With {
            .Text = PersonalTexts.T("link-add-mine", lang),
            .FontWeight = FontWeights.SemiBold,
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 0, 0, 8),
            .Foreground = pal.TextPrimary,
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_inviteHeading, "link-add-mine")
        AutomationProperties.SetName(_inviteHeading, _inviteHeading.Text)
        _invitePanel.Children.Add(_inviteHeading)
        _invitePanel.Children.Add(New TextBlock() With {
            .Text = PersonalTexts.T("link-qr", lang),
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 0, 0, 8),
            .Foreground = pal.TextPrimary
        })
        _qrImage = New Image() With {
            .Width = 260,
            .Height = 260,
            .Stretch = Stretch.Uniform
        }
        AutomationProperties.SetAutomationId(_qrImage, "link-qr")
        AutomationProperties.SetName(_qrImage, PersonalTexts.T("link-qr", lang))
        Dim qrFrame As New Border() With {
            .HorizontalAlignment = HorizontalAlignment.Center,
            .Padding = New Thickness(8),
            .Margin = New Thickness(0, 0, 0, 10),
            .Background = pal.RaisedSurface,
            .BorderBrush = pal.Border,
            .BorderThickness = New Thickness(1),
            .Child = _qrImage
        }
        _invitePanel.Children.Add(qrFrame)
        _saveFileButton = MakeButton(PersonalTexts.T("link-file-save", lang), pal.HelpRole)
        _saveFileButton.HorizontalAlignment = HorizontalAlignment.Center
        _saveFileButton.IsEnabled = False
        AutomationProperties.SetAutomationId(_saveFileButton, "link-file-save")
        AddHandler _saveFileButton.Click, Sub() PickAndSaveLinkFile()
        _invitePanel.Children.Add(_saveFileButton)
        stack.Children.Add(_invitePanel)

        ' Join-by-link state (signed out or behind): file/picture opener + paste box + confirm.
        ' Intentionally carries no server address, login, or password field.
        _joinPanel = New StackPanel() With {.Visibility = Visibility.Collapsed}
        _joinHeading = New TextBlock() With {
            .Text = PersonalTexts.T("link-join-mine", lang),
            .FontWeight = FontWeights.SemiBold,
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 0, 0, 8),
            .Foreground = pal.TextPrimary,
            .Visibility = Visibility.Collapsed
        }
        AutomationProperties.SetAutomationId(_joinHeading, "link-join-mine")
        AutomationProperties.SetName(_joinHeading, _joinHeading.Text)
        _joinPanel.Children.Add(_joinHeading)
        _openFileButton = MakeButton(PersonalTexts.T("link-file-open", lang), pal.HelpRole)
        _openFileButton.HorizontalAlignment = HorizontalAlignment.Left
        AutomationProperties.SetAutomationId(_openFileButton, "link-file-open")
        AddHandler _openFileButton.Click, Sub() PickAndLoadLinkFile()
        _joinPanel.Children.Add(_openFileButton)
        _joinPanel.Children.Add(New TextBlock() With {
            .Text = ExchangeTexts.T("exch.link.paste", lang),
            .Margin = New Thickness(0, 10, 0, 4),
            .Foreground = pal.TextPrimary
        })
        _pasteBox = New TextBox() With {
            .MinWidth = 380,
            .Background = pal.EditSurface,
            .Foreground = pal.EditText,
            .CaretBrush = pal.EditText,
            .BorderBrush = pal.Border
        }
        AutomationProperties.SetAutomationId(_pasteBox, "link-paste")
        AutomationProperties.SetName(_pasteBox, ExchangeTexts.T("exch.link.paste", lang))
        AddHandler _pasteBox.TextChanged, AddressOf OnPasteChanged
        _joinPanel.Children.Add(_pasteBox)
        _confirmButton = MakeButton(PersonalTexts.T("link-confirm", lang), pal.HelpRole)
        _confirmButton.HorizontalAlignment = HorizontalAlignment.Left
        _confirmButton.Margin = New Thickness(0, 10, 0, 0)
        _confirmButton.IsDefault = True
        AutomationProperties.SetAutomationId(_confirmButton, "link-confirm")
        AddHandler _confirmButton.Click, Async Sub() Await ConfirmJoinAsync()
        _joinPanel.Children.Add(_confirmButton)
        stack.Children.Add(_joinPanel)

        ' SAS joiner state (signed in, unlinked, another account device is linked).
        _sasPanel = New StackPanel() With {.Visibility = Visibility.Collapsed}
        _sasPeerText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Foreground = pal.TextPrimary
        }
        _sasPanel.Children.Add(_sasPeerText)
        _sasCodeText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .FontSize = 16,
            .FontWeight = FontWeights.Bold,
            .Margin = New Thickness(0, 10, 0, 0),
            .Foreground = pal.Accent
        }
        AutomationProperties.SetAutomationId(_sasCodeText, "link-sas-code")
        _sasPanel.Children.Add(_sasCodeText)
        stack.Children.Add(_sasPanel)

        _statusText = New TextBlock() With {
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 10, 0, 0),
            .Foreground = pal.TextMuted
        }
        AutomationProperties.SetLiveSetting(_statusText, AutomationLiveSetting.Polite)
        stack.Children.Add(_statusText)

        _closeButton = MakeButton(CommanderText.T("hed.cancel", lang), pal.HelpRole)
        _closeButton.IsCancel = True
        AddHandler _closeButton.Click, Sub() Close()
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(Me, CommanderHelpContent.SignInDialog, lang, pal.HelpRole), _closeButton))

        Content = stack
        AddHandler Loaded, Async Sub() Await StartOnceAsync()
        AddHandler Closed, Sub() CloseSession()
    End Sub

    Private Sub SetMode(mode As ExchangeLinkMode)
        _activeMode = mode
        _loadingPanel.Visibility = If(mode = ExchangeLinkMode.Loading, Visibility.Visible, Visibility.Collapsed)
        _unsupportedPanel.Visibility = If(mode = ExchangeLinkMode.ServerUnsupported, Visibility.Visible, Visibility.Collapsed)
        _invitePanel.Visibility = If(mode = ExchangeLinkMode.Invite, Visibility.Visible, Visibility.Collapsed)
        _inviteHeading.Visibility = _invitePanel.Visibility
        _joinPanel.Visibility = If(mode = ExchangeLinkMode.JoinByLink, Visibility.Visible, Visibility.Collapsed)
        _joinHeading.Visibility = _joinPanel.Visibility
        _sasPanel.Visibility = If(mode = ExchangeLinkMode.JoinBySas, Visibility.Visible, Visibility.Collapsed)
        If mode <> ExchangeLinkMode.Invite AndAlso _invite Is Nothing Then
            _qrImage.Source = Nothing
            _saveFileButton.IsEnabled = False
        End If
    End Sub

    Private Sub EnterJoinByLinkMode(showRelinkNote As Boolean)
        SetMode(ExchangeLinkMode.JoinByLink)
        If showRelinkNote Then SetStatus(PersonalTexts.T("my-devices-relink-note", _lang))
        If Not CommanderSettings.HeadlessForTest Then _openFileButton.Focus()
    End Sub

    Private Sub HandleBehindDuringInvite()
        SwapInvite(Nothing)
        _qrImage.Source = Nothing
        _saveFileButton.IsEnabled = False
        EnterJoinByLinkMode(showRelinkNote:=True)
    End Sub

    Private Sub RunOnUi(action As Action)
        If _closed Then Return
        If Dispatcher.CheckAccess() Then
            action()
        Else
            Dispatcher.BeginInvoke(action)
        End If
    End Sub

    Private Sub SetStatus(text As String)
        RunOnUi(Sub() _statusText.Text = If(text, ""))
    End Sub

    Private Sub OnPasteChanged(sender As Object, e As TextChangedEventArgs)
        If _closed Then Return
        Dim raw = _pasteBox.Text
        If String.IsNullOrWhiteSpace(raw) Then
            ReplacePendingInput(Nothing)
            _statusText.Text = ""
            Return
        End If
        Dim parsed = ExchangeKitCircleLinkInput.FromText(raw.Trim())
        ReplacePendingInput(parsed)
        If parsed.IsUsable Then
            _statusText.Text = ExchangeTexts.T("exch.link.ready", _lang)
        Else
            _statusText.Text = ExchangeLink.InputRefusalText(parsed, _lang)
        End If
    End Sub

    Private Sub ReplacePendingInput(nextInput As ExchangeKitCircleLinkInput)
        Dim old = _pendingInput
        _pendingInput = nextInput
        If old IsNot Nothing Then old.Dispose()
    End Sub

    Private Sub PickAndLoadLinkFile()
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Filter = ExchangeTexts.T("exch.link.filter", _lang) & ExchangeLink.LinkFileFilterSuffix
        }
        If dialog.ShowDialog(Me) <> True Then Return
        LoadLinkFromFile(dialog.FileName)
    End Sub

    Friend Function LoadLinkFromFile(filePath As String) As Boolean
        ' Clear the paste box so a previously pasted link does not linger.
        _pasteBox.Text = ""
        Dim parsed As ExchangeKitCircleLinkInput = Nothing
        Try
            If ExchangeLink.IsPictureFile(filePath) Then
                Dim bytes = File.ReadAllBytes(filePath)
                parsed = ExchangeKitCircleLinkInput.FromPicture(bytes)
            Else
                parsed = ExchangeKitCircleLinkInput.FromFile(filePath)
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
            ReplacePendingInput(Nothing)
            SetStatus(ExchangeTexts.T("exch.link.in.unreadable", _lang))
            Return False
        End Try
        ReplacePendingInput(parsed)
        If parsed IsNot Nothing AndAlso parsed.IsUsable Then
            SetStatus(ExchangeTexts.T("exch.link.ready", _lang))
            Return True
        End If
        SetStatus(ExchangeLink.InputRefusalText(parsed, _lang))
        Return False
    End Function

    Friend Sub SetPendingInputForTest(input As ExchangeKitCircleLinkInput)
        ReplacePendingInput(input)
        If input IsNot Nothing AndAlso input.IsUsable Then
            SetStatus(ExchangeTexts.T("exch.link.ready", _lang))
        Else
            SetStatus(ExchangeLink.InputRefusalText(input, _lang))
        End If
    End Sub

    Private Sub PickAndSaveLinkFile()
        If _invite Is Nothing Then Return
        Dim dialog As New Microsoft.Win32.SaveFileDialog() With {
            .Filter = ExchangeTexts.T("exch.link.saveFilter", _lang) & ExchangeLink.SaveLinkFileFilterSuffix,
            .DefaultExt = ".fmslink",
            .FileName = "device-link.fmslink"
        }
        If dialog.ShowDialog(Me) <> True Then Return
        SaveLinkFileTo(dialog.FileName)
    End Sub

    Friend Function SaveLinkFileTo(filePath As String) As Boolean
        If _invite Is Nothing OrElse String.IsNullOrWhiteSpace(filePath) Then Return False
        Try
            If _invite.WriteToFile(filePath) Then
                SetStatus(ExchangeTexts.T("exch.link.saved", _lang))
                Return True
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is Security.SecurityException
        End Try
        SetStatus(ExchangeTexts.T("exch.link.saveFailed", _lang))
        Return False
    End Function

    Friend Async Function StartOnceAsync() As Task
        If _started OrElse _closed Then Return
        _started = True
        Dim ct = _cts.Token
        If _forceJoinOnly OrElse Not _ops.IsSignedIn Then
            EnterJoinByLinkMode(showRelinkNote:=_forceJoinOnly)
            Return
        End If

        SetMode(ExchangeLinkMode.Loading)
        Dim read = Await _ops.ListMyDevicesAsync(ExchangeCircleFacade.DefaultTimeoutMs, ct)
        If _closed OrElse ct.IsCancellationRequested Then Return
        If read IsNot Nothing AndAlso read.Snapshot IsNot Nothing AndAlso read.Snapshot.ServerLacksCircle Then
            SetMode(ExchangeLinkMode.ServerUnsupported)
            Return
        End If

        Dim snap = If(read?.Snapshot, New MyDevicesSnapshot() With {.SignedIn = True, .IsPersonal = _ops.IsPersonal})
        If (read Is Nothing OrElse read.Snapshot Is Nothing) AndAlso snap.IsPersonal Then
            Try
                Dim health = Await _ops.GetCircleHealthAsync(ExchangeCircleFacade.DefaultTimeoutMs, ct)
                If _closed OrElse ct.IsCancellationRequested Then Return
                If health IsNot Nothing Then
                    snap.IsBehind = health.IsBehind
                    snap.ShowRelinkNote = health.ShowRelinkNote
                    snap.MayGiveSecret = health.MayGiveSecret
                End If
            Catch ex As OperationCanceledException
                Return
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            End Try
        End If

        Dim approver As ExchangeCircleDeviceInfo = Nothing
        Dim mode = ExchangeLink.ChooseMode(snap, approver, _forceJoinOnly)
        If mode = ExchangeLinkMode.ServerUnsupported Then
            SetMode(ExchangeLinkMode.ServerUnsupported)
            Return
        End If
        If mode = ExchangeLinkMode.JoinByLink Then
            EnterJoinByLinkMode(showRelinkNote:=snap.ShowRelinkNote OrElse snap.IsBehind OrElse Not snap.MayGiveSecret)
            Return
        End If
        If mode = ExchangeLinkMode.JoinBySas AndAlso approver IsNot Nothing Then
            Await RunSasJoinAsync(approver, ct)
            Return
        End If
        Await RunInviteAsync(ct)
    End Function

    Private Async Function RunInviteAsync(ct As CancellationToken) As Task
        If _forceJoinOnly Then
            EnterJoinByLinkMode(showRelinkNote:=True)
            Return
        End If
        SetMode(ExchangeLinkMode.Invite)
        _saveFileButton.IsEnabled = False
        _qrImage.Source = Nothing
        SetStatus(ExchangeTexts.T("exch.link.loading", _lang))

        If Not _ops.IsPersonal Then
            Dim ensured = Await _ops.EnsureCircleAsync(ExchangeCircleFacade.DefaultTimeoutMs, ct)
            If _closed OrElse ct.IsCancellationRequested Then Return
            If Not ensured.Succeeded Then
                If ensured.Outcome = ExchangeKitCircleOutcome.NotOffered Then
                    SetMode(ExchangeLinkMode.ServerUnsupported)
                    Return
                End If
                If ExchangeLink.IsBehindRefusal(ensured.RefusalReason) Then
                    HandleBehindDuringInvite()
                    Return
                End If
                SetStatus(ExchangeLink.OutcomeText(ensured.Outcome, _lang))
                Return
            End If
        End If

        Dim renewed = False
        Do
            If _closed OrElse ct.IsCancellationRequested Then Return
            Dim created = Await _ops.CreateCircleLinkAsync(ExchangeCircleFacade.DefaultTimeoutMs, ct)
            If _closed OrElse ct.IsCancellationRequested Then
                If created IsNot Nothing AndAlso created.Invite IsNot Nothing Then DisposeInvite(created.Invite)
                Return
            End If
            If Not created.Succeeded Then
                If created.Outcome = ExchangeKitCircleOutcome.NotOffered Then
                    SetMode(ExchangeLinkMode.ServerUnsupported)
                    Return
                End If
                If ExchangeLink.IsBehindRefusal(created.RefusalReason) Then
                    HandleBehindDuringInvite()
                    Return
                End If
                SetStatus(If(renewed, ExchangeTexts.T("exch.link.renewFailed", _lang), ExchangeLink.OutcomeText(created.Outcome, _lang)))
                Return
            End If

            SwapInvite(created.Invite)
            _qrImage.Source = ExchangeLink.RenderQrBitmap(created.Invite.LinkText)
            _saveFileButton.IsEnabled = True
            SetStatus(ExchangeTexts.T(If(renewed, "exch.link.renewed", "exch.link.waiting"), _lang))

            Dim reply As ExchangeCircleJoinReply
            Try
                reply = Await created.Invite.WaitForJoinAsync(_inviteWaitMs, ct)
            Catch ex As OperationCanceledException
                Return
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                reply = ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "wait-failed")
            End Try

            If _closed OrElse ct.IsCancellationRequested Then Return
            If reply IsNot Nothing AndAlso reply.Succeeded Then
                JoinSucceeded = True
                JoinReply = reply
                JoinedNote = ExchangeTexts.T("exch.link.joined.other", _lang)
                CloseAfterSuccess()
                Return
            End If

            If reply IsNot Nothing AndAlso ExchangeLink.IsBehindRefusal(reply.RefusalReason) Then
                HandleBehindDuringInvite()
                Return
            End If

            Dim outcome = If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome)
            If outcome = ExchangeKitCircleOutcome.NotOffered Then
                SwapInvite(Nothing)
                SetMode(ExchangeLinkMode.ServerUnsupported)
                Return
            End If
            If outcome = ExchangeKitCircleOutcome.Expired AndAlso _autoRenewCount < ExchangeLink.MaxAutoRenews Then
                _autoRenewCount += 1
                renewed = True
                SwapInvite(Nothing)
                _saveFileButton.IsEnabled = False
                Continue Do
            End If

            SetStatus(ExchangeLink.OutcomeText(outcome, _lang))
            Return
        Loop
    End Function

    Friend Async Function ConfirmJoinAsync() As Task(Of Boolean)
        If _closed Then Return False
        If _pendingInput Is Nothing OrElse Not _pendingInput.IsUsable Then
            SetStatus(ExchangeLink.InputRefusalText(_pendingInput, _lang))
            Return False
        End If
        _confirmButton.IsEnabled = False
        _openFileButton.IsEnabled = False
        SetStatus(ExchangeTexts.T("exch.link.working", _lang))

        Dim owner As Window = Me
        Dim trust As Func(Of String, String, Boolean) = _confirmTrustOverride
        If trust Is Nothing Then
            trust = Function(server, code) owner.Dispatcher.Invoke(
                Function() ConfirmPrompt.Ask(owner, ExchangeTexts.T("exch.trust.title", _lang),
                                             String.Format(ExchangeTexts.T("exch.trust.ask", _lang), server, code),
                                             ExchangeTexts.T("exch.trust.yes", _lang), _lang, _role))
        End If

        Dim reply As ExchangeCircleJoinReply
        Try
            reply = Await _ops.JoinCircleByLinkAsync(_pendingInput, ExchangeDeviceName.DefaultName(),
                                                     ExchangeCircleFacade.DefaultTimeoutMs, trust, _cts.Token)
        Catch ex As OperationCanceledException
            reply = ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Cancelled, "cancelled")
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            reply = ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "join-failed")
        End Try

        If _closed Then Return False
        If reply IsNot Nothing AndAlso reply.Succeeded Then
            JoinSucceeded = True
            DidEnrollNewAccount = True
            JoinReply = reply
            JoinedNote = ExchangeTexts.T("exch.link.joined.this", _lang)
            _pasteBox.Text = ""
            ReplacePendingInput(Nothing)
            CloseAfterSuccess()
            Return True
        End If

        _confirmButton.IsEnabled = True
        _openFileButton.IsEnabled = True
        Dim outcome = If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome)
        If outcome = ExchangeKitCircleOutcome.NotOffered Then
            SetMode(ExchangeLinkMode.ServerUnsupported)
            Return False
        End If
        SetStatus(ExchangeLink.OutcomeText(outcome, _lang))
        Return False
    End Function

    Private Async Function RunSasJoinAsync(approver As ExchangeCircleDeviceInfo, ct As CancellationToken) As Task
        SetMode(ExchangeLinkMode.JoinBySas)
        Dim peerName = If(String.IsNullOrWhiteSpace(approver.Name), ExchangeTexts.T("exch.recv.unknown", _lang), approver.Name.Trim())
        _sasPeerText.Text = String.Format(ExchangeTexts.T("exch.link.sas.peer", _lang), peerName)
        _sasCodeText.Text = ""
        SetStatus(ExchangeTexts.T("exch.link.waiting", _lang))

        Dim started = Await _ops.StartCircleSasJoinAsync(approver.DeviceId, ExchangeCircleFacade.DefaultTimeoutMs, ct)
        If _closed OrElse ct.IsCancellationRequested Then
            If started IsNot Nothing AndAlso started.Handle IsNot Nothing Then DisposeSasJoin(started.Handle, True)
            Return
        End If
        If Not started.Succeeded Then
            If started.Outcome = ExchangeKitCircleOutcome.NotOffered Then
                SetMode(ExchangeLinkMode.ServerUnsupported)
                Return
            End If
            SetStatus(ExchangeLink.OutcomeText(started.Outcome, _lang))
            Return
        End If

        _sasJoin = started.Handle
        Dim code As String
        Try
            code = Await started.Handle.WaitForSasCodeAsync(_sasWaitMs, ct)
        Catch ex As OperationCanceledException
            Return
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            code = ""
        End Try
        If _closed OrElse ct.IsCancellationRequested Then Return
        If String.IsNullOrWhiteSpace(code) Then
            SetStatus(ExchangeLink.OutcomeText(ExchangeKitCircleOutcome.TimedOut, _lang))
            Return
        End If
        _sasCodeText.Text = PersonalTexts.Format("link-sas-code", _lang, "{code}", code.Trim())

        Dim reply As ExchangeCircleJoinReply
        Try
            reply = Await started.Handle.WaitForCompletionAsync(_sasWaitMs, ct)
        Catch ex As OperationCanceledException
            Return
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            reply = ExchangeCircleJoinReply.Failed(ExchangeKitCircleOutcome.Refused, "sas-failed")
        End Try
        If _closed OrElse ct.IsCancellationRequested Then Return
        If reply IsNot Nothing AndAlso reply.Succeeded Then
            JoinSucceeded = True
            JoinReply = reply
            JoinedNote = ExchangeTexts.T("exch.link.joined.this", _lang)
            DisposeSasJoin(Interlocked.Exchange(_sasJoin, Nothing), False)
            CloseAfterSuccess()
            Return
        End If

        Dim outcome = If(reply Is Nothing, ExchangeKitCircleOutcome.Refused, reply.Outcome)
        DisposeSasJoin(Interlocked.Exchange(_sasJoin, Nothing), False)
        If outcome = ExchangeKitCircleOutcome.NotOffered Then
            SetMode(ExchangeLinkMode.ServerUnsupported)
            Return
        End If
        SetStatus(ExchangeLink.OutcomeText(outcome, _lang))
    End Function

    Private Sub SwapInvite(nextInvite As IExchangeCircleLinkInvite)
        Dim old = Interlocked.Exchange(_invite, nextInvite)
        If old IsNot Nothing Then DisposeInvite(old)
    End Sub

    Private Shared Sub DisposeInvite(invite As IExchangeCircleLinkInvite)
        If invite Is Nothing Then Return
        Try
            invite.Dispose()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    Private Shared Sub DisposeSasJoin(handle As IExchangeCircleSasJoin, abort As Boolean)
        If handle Is Nothing Then Return
        If abort Then
            Try
                Dim abortTask = handle.AbortAsync()
                If abortTask IsNot Nothing AndAlso Not abortTask.IsCompleted Then
                    abortTask.ContinueWith(Sub(t)
                                               Dim unused = t.Exception
                                               Try
                                                   handle.Dispose()
                                               Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                                               End Try
                                           End Sub, TaskScheduler.Default)
                    Return
                End If
            Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            End Try
        End If
        Try
            handle.Dispose()
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
        End Try
    End Sub

    Private Sub CloseAfterSuccess()
        SwapInvite(Nothing)
        DisposeSasJoin(Interlocked.Exchange(_sasJoin, Nothing), False)
        If Not _closed AndAlso IsLoaded AndAlso Not CommanderSettings.HeadlessForTest Then
            Try
                DialogResult = True
            Catch ex As InvalidOperationException
                Close()
            End Try
        Else
            CloseSession()
        End If
    End Sub

    Friend Sub CloseSession()
        If _closed Then Return
        _closed = True
        Try
            _cts.Cancel()
        Catch ex As ObjectDisposedException
        End Try
        SwapInvite(Nothing)
        DisposeSasJoin(Interlocked.Exchange(_sasJoin, Nothing), True)
        ReplacePendingInput(Nothing)
        _pasteBox.Text = ""
        _qrImage.Source = Nothing
        _saveFileButton.IsEnabled = False
        _cts.Dispose()
    End Sub

    Public Shared Function ShowLink(owner As Window, lang As String, role As Func(Of String, Brush), Optional forceJoinOnly As Boolean = False) As ExchangeLinkWindow
        Dim w As New ExchangeLinkWindow(lang, role, forceJoinOnly) With {.Owner = owner}
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        w.ShowDialog()
        Return w
    End Function

End Class
