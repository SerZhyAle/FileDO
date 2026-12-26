Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Windows.Automation
Imports System.Windows.Threading

' The rule-10 consent of REMOTE-CONTROL 0.25 on Commander (FILEDO-0790, WINDOW.md 0.25 section 5).
' One shared, thread-safe queue holds the requests this device waits on; the topmost prompt window
' and the T2 rows of the External control window read the same queue, so answering in either place
' answers both and the request goes at once. No answer within 60 seconds declines (rule 10).
' All words come from ExternalControlTexts (WINDOW.md section 6); the prompt never names an
' account, device id or key, only the controller's device name.

' One open consent request.
Friend NotInheritable Class ExternalControlPending
    Public ReadOnly Property Id As String
    Public ReadOnly Property DeviceName As String
    Public ReadOnly Property Summary As String
    Public ReadOnly Property ArgText As String
    Public ReadOnly Property ClassKey As String
    Public ReadOnly Property ShownAt As DateTimeOffset
    Public ReadOnly Property Answer As TaskCompletionSource(Of Boolean)

    Public Sub New(id As String, deviceName As String, summary As String, argText As String,
                   classKey As String, shownAt As DateTimeOffset)
        Me.Id = id
        Me.DeviceName = deviceName
        Me.Summary = summary
        Me.ArgText = argText
        Me.ClassKey = classKey
        Me.ShownAt = shownAt
        Me.Answer = New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)
    End Sub

    Public ReadOnly Property BodyText As String
        Get
            Return If(String.IsNullOrEmpty(ArgText), Summary, Summary & Environment.NewLine & ArgText)
        End Get
    End Property

    Friend Function ToPendingItem() As ExternalControlModel.PendingItem
        Return New ExternalControlModel.PendingItem(Id, "", DeviceName, Summary, ShownAt)
    End Function
End Class

Friend Module ExternalControlConsent

    Friend Const ProductTitle As String = "FileDO Commander"
    Private ReadOnly _gate As New Object()
    Private ReadOnly _pending As New List(Of ExternalControlPending)()
    Private ReadOnly _captions As New Dictionary(Of String, Dictionary(Of String, String))(StringComparer.Ordinal)
    Private ReadOnly _argTitles As New Dictionary(Of String, String)(StringComparer.Ordinal)

    ' Begins one request: thread-safe; the prompt (when one is wanted) shows after this returns.
    Public Function BeginPending(deviceName As String, summary As String, argText As String,
                                 classKey As String, shownAt As DateTimeOffset) As ExternalControlPending
        Dim item As New ExternalControlPending(Guid.NewGuid().ToString("N"), deviceName, summary, argText, classKey, shownAt)
        SyncLock _gate
            _pending.Add(item)
        End SyncLock
        Return item
    End Function

    ' The open requests, oldest first (the T2 rows and the prompt read this).
    Public Function Pending() As List(Of ExternalControlPending)
        SyncLock _gate
            Return _pending.ToList()
        End SyncLock
    End Function

    ' Seconds left of the 60 s window (never negative, never above the window).
    Public Function SecondsLeft(item As ExternalControlPending, now As DateTimeOffset) As Integer
        Return ExternalControlModel.ConsentSecondsLeft(item.ToPendingItem(), now)
    End Function

    ' Answers a request from the prompt or from T2; True when the request was still open, so the
    ' second answer of the same request changes nothing.
    Public Function Resolve(id As String, accepted As Boolean) As Boolean
        Dim item As ExternalControlPending = Nothing
        SyncLock _gate
            item = _pending.FirstOrDefault(Function(p) String.Equals(p.Id, id, StringComparison.Ordinal))
            If item IsNot Nothing Then _pending.Remove(item)
        End SyncLock
        If item Is Nothing Then Return False
        item.Answer.TrySetResult(accepted)
        Return True
    End Function

    ' Rule 10 ask: runs on the window thread. Shows the topmost prompt that does not take the focus
    ' and returns a task that ends with the person's answer (False on decline or the 60 s timeout).
    Public Function AskAsync(consent As ExchangeKitCommandConsent, lang As String,
                             role As Func(Of String, Brush), owner As Window,
                             Optional ct As Threading.CancellationToken = Nothing) As Task(Of Boolean)
        Dim from = If(String.IsNullOrWhiteSpace(consent.ControllerName), ExchangeTexts.T("exch.recv.unknown", lang), consent.ControllerName)
        Dim risk = DirectCast([Enum].Parse(GetType(RemoteControlRisk), consent.Risk.ToString()), RemoteControlRisk)
        Dim item = BeginPending(from, CaptionOf(consent.Command, lang), ArgTextOf(consent.Command, consent.ArgsJson, lang),
                                ExternalControlModel.ClassKey(risk), DateTimeOffset.Now)
        If ct.CanBeCanceled Then
            Dim reg = ct.Register(Sub() Resolve(item.Id, False))
            item.Answer.Task.ContinueWith(Sub(t) reg.Dispose(), TaskScheduler.Default)
        End If
        Dim prompt As New ExternalControlConsentWindow(item, lang, role)
        If owner IsNot Nothing Then
            prompt.Owner = owner
            prompt.FontFamily = owner.FontFamily
        End If
        prompt.Show()
        Return item.Answer.Task
    End Function

    ' ---- the manifest's words for the prompt body ----------------------------------------------

    ' The verb caption in the asked language: the manifest's remote.title (English fallback), then
    ' the English summary of the declared verbs when the manifest is unreadable.
    Public Function CaptionOf(verb As String, lang As String) As String
        Dim table As Dictionary(Of String, String) = Nothing
        SyncLock _gate
            If Not _captions.TryGetValue(lang, table) Then
                table = LoadCaptions(lang)
                _captions(lang) = table
            End If
        End SyncLock
        Dim caption As String = Nothing
        If verb IsNot Nothing AndAlso table.TryGetValue(verb, caption) AndAlso Not String.IsNullOrWhiteSpace(caption) Then
            Return caption
        End If
        Dim declared = ExchangeCommands.Declared("", Nothing).FirstOrDefault(Function(c) String.Equals(c.Name, verb, StringComparison.Ordinal))
        Return If(declared Is Nothing, If(verb, ""), If(String.IsNullOrWhiteSpace(declared.Summary), declared.Title, declared.Summary))
    End Function

    ' The argument values in words ("Folder: C:\.."), one per line; "" when the verb takes none.
    Public Function ArgTextOf(verb As String, argsJson As String, lang As String) As String
        If String.IsNullOrWhiteSpace(argsJson) Then Return ""
        Dim lines As New List(Of String)()
        Try
            Using doc = JsonDocument.Parse(argsJson)
                If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return ""
                For Each prop In doc.RootElement.EnumerateObject()
                    Dim title = ArgTitleOf(verb, prop.Name, lang)
                    lines.Add(title & ": " & prop.Value.ToString())
                Next
            End Using
        Catch ex As JsonException
            Return ""
        End Try
        Return String.Join(Environment.NewLine, lines)
    End Function

    ' One argument's plain-word name (never --name), from the manifest in the asked language.
    Private Function ArgTitleOf(verb As String, arg As String, lang As String) As String
        CaptionOf(verb, lang) ' makes sure the manifest of this language is loaded
        Dim title As String = Nothing
        SyncLock _gate
            If _argTitles.TryGetValue(lang & "|" & verb & "|" & arg, title) AndAlso Not String.IsNullOrWhiteSpace(title) Then
                Return title
            End If
        End SyncLock
        Return arg
    End Function

    ' Reads the embedded manifest once per language: verb captions and argument titles.
    Private Function LoadCaptions(lang As String) As Dictionary(Of String, String)
        Dim table As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Dim json = CommanderManifest.ManifestJson(lang)
        If json IsNot Nothing Then
            Try
                Using doc = JsonDocument.Parse(json)
                    If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return table
                    Dim commands As JsonElement
                    If Not doc.RootElement.TryGetProperty("commands", commands) OrElse commands.ValueKind <> JsonValueKind.Array Then Return table
                    For Each cmd In commands.EnumerateArray()
                        Dim name = JsonString(cmd, "name")
                        If name Is Nothing Then Continue For
                        Dim remote As JsonElement
                        If cmd.ValueKind = JsonValueKind.Object AndAlso cmd.TryGetProperty("remote", remote) Then
                            Dim title = JsonStringInObject(remote, "title")
                            If Not String.IsNullOrWhiteSpace(title) Then table(name) = title
                        End If
                        Dim args As JsonElement
                        If cmd.TryGetProperty("args", args) AndAlso args.ValueKind = JsonValueKind.Array Then
                            For Each a In args.EnumerateArray()
                                Dim argName = JsonString(a, "name")
                                Dim argTitle = JsonString(a, "title")
                                If argName IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(argTitle) Then
                                    SyncLock _gate
                                        _argTitles(lang & "|" & name & "|" & argName) = argTitle
                                    End SyncLock
                                End If
                            Next
                        End If
                    Next
                End Using
            Catch ex As JsonException
            End Try
        End If
        Return table
    End Function

    Private Function JsonString(element As JsonElement, name As String) As String
        Dim p As JsonElement
        If element.ValueKind = JsonValueKind.Object AndAlso element.TryGetProperty(name, p) AndAlso p.ValueKind = JsonValueKind.String Then
            Return p.GetString()
        End If
        Return Nothing
    End Function

    Private Function JsonStringInObject(element As JsonElement, name As String) As String
        Return JsonString(element, name)
    End Function

End Module

' The prompt itself (WINDOW.md 0.25 section 5, Windows row): a small topmost window of its own,
' non-modal, that does not take the focus from the program the person is typing in; decline holds
' the focus and answers Enter and Escape; no answer within 60 seconds declines.
Friend NotInheritable Class ExternalControlConsentWindow
    Inherits Window

    Private ReadOnly _item As ExternalControlPending
    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _countdown As TextBlock
    Private ReadOnly _timer As DispatcherTimer
    Private _closing As Boolean

    Public Sub New(item As ExternalControlPending, lang As String, role As Func(Of String, Brush))
        _item = item
        _lang = lang
        _role = role
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        Title = ExternalControlTexts.T("prompt-title", lang).Replace("{deviceName}", item.DeviceName).Replace("{program}", ProductTitle)
        AutomationProperties.SetAutomationId(Me, "prompt-title")
        AutomationProperties.SetName(Me, Title)
        ShowActivated = False
        Topmost = True
        ShowInTaskbar = False
        SizeToContent = SizeToContent.WidthAndHeight
        ResizeMode = ResizeMode.NoResize
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")
        MinWidth = 320
        MaxWidth = 460

        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim body As New TextBlock() With {.Text = item.BodyText, .TextWrapping = TextWrapping.Wrap,
                                          .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 6)}
        AutomationProperties.SetName(body, item.BodyText)
        stack.Children.Add(body)
        Dim kind As New TextBlock() With {.Text = ExternalControlTexts.T("prompt-kind", lang).Replace("{class name}",
                                                                ExternalControlTexts.ClassName(item.ClassKey, lang)),
                                          .TextWrapping = TextWrapping.Wrap, .Foreground = role("TextMuted")}
        AutomationProperties.SetAutomationId(kind, "prompt-kind")
        stack.Children.Add(kind)
        _countdown = New TextBlock() With {.Text = CountdownText(ExternalControlConsent.SecondsLeft(item, DateTimeOffset.Now)),
                                           .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 4, 0, 0),
                                           .Foreground = role("TextMuted")}
        AutomationProperties.SetAutomationId(_countdown, "prompt-countdown")
        stack.Children.Add(_countdown)

        Dim allow = New Button() With {.Content = "_" & ExternalControlTexts.T("allow", lang), .ContentTemplate = ControlLooks.Keyed, .MinWidth = 90,
                                       .Margin = New Thickness(6, 12, 0, 0), .Padding = New Thickness(10, 2, 10, 2),
                                       .Background = role("Control"), .Foreground = role("TextPrimary"),
                                       .BorderBrush = role("Border")}
        AutomationProperties.SetAutomationId(allow, "allow")
        AutomationProperties.SetName(allow, ExternalControlTexts.T("allow", lang))
        AddHandler allow.Click, Sub() Answer(True)
        Dim decline = New Button() With {.Content = "_" & ExternalControlTexts.T("decline", lang), .ContentTemplate = ControlLooks.Keyed, .MinWidth = 90,
                                        .Margin = New Thickness(6, 12, 0, 0), .Padding = New Thickness(10, 2, 10, 2),
                                        .Background = role("Control"), .Foreground = role("TextPrimary"),
                                        .BorderBrush = role("Border")}
        decline.IsDefault = True
        decline.IsCancel = True
        AutomationProperties.SetAutomationId(decline, "decline")
        AutomationProperties.SetName(decline, ExternalControlTexts.T("decline", lang))
        AddHandler decline.Click, Sub() Answer(False)
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right}
        row.Children.Add(allow)
        row.Children.Add(decline)
        stack.Children.Add(row)
        Content = stack

        ' The person's typing keeps the focus; when the prompt does get it, decline holds it.
        AddHandler Activated, Sub() decline.Focus()

        _timer = New DispatcherTimer(DispatcherPriority.Background) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler _timer.Tick, Sub()
                                     Dim left = ExternalControlConsent.SecondsLeft(item, DateTimeOffset.Now)
                                     _countdown.Text = CountdownText(left)
                                     If left <= 0 Then Answer(False)
                                 End Sub
        AddHandler Closed, Sub()
                               _timer.Stop()
                               If Not _closing Then
                                   _closing = True
                                   ExternalControlConsent.Resolve(_item.Id, False)
                               End If
                           End Sub
        ' Answering from T2 resolves the shared queue item; close this prompt at once.
        _item.Answer.Task.ContinueWith(Sub(t)
                                           If Not _closing Then
                                               Dispatcher.BeginInvoke(Sub()
                                                                          If Not _closing Then
                                                                              _closing = True
                                                                              _timer.Stop()
                                                                              Close()
                                                                          End If
                                                                      End Sub)
                                           End If
                                       End Sub, TaskScheduler.Default)
        _timer.Start()

        ' The toast place: the bottom-right corner of the work area, clear of the person's typing.
        Dim area = SystemParameters.WorkArea
        WindowStartupLocation = WindowStartupLocation.Manual
        AddHandler Loaded, Sub()
                                Left = area.Right - ActualWidth - 12
                                Top = area.Bottom - ActualHeight - 12
                            End Sub
    End Sub

    Private Function CountdownText(left As Integer) As String
        Return ExternalControlTexts.T("prompt-countdown", _lang).Replace("{n}", left.ToString(Globalization.CultureInfo.CurrentCulture))
    End Function

    ' Answers the request once: the second answer of the same request changes nothing.
    Private Sub Answer(accepted As Boolean)
        If _closing Then Return
        _closing = True
        _timer.Stop()
        ExternalControlConsent.Resolve(_item.Id, accepted)
        Close()
    End Sub
End Class
