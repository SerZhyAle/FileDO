Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Automation

' The window's keys (FILEDO-0402): every key press goes through the key map; typed characters go
' to the type-ahead filter, the jump text or the command line by the typing mode; the F-key bar shows
' what the F-keys do under the held modifiers; the command line owns every key while it has the focus.
Partial Public NotInheritable Class CommanderWindow

    ' Test seam: True while the right Alt (AltGr) is down - then no Ctrl+Alt chord fires (INPUT-CHORD rule 7).
    Friend Property AltGrDown As Func(Of Boolean) = Function() Keyboard.IsKeyDown(Key.RightAlt)
    ' Test seam: returns the modifiers the F-key bar reflects when resyncing outside a key event.
    Friend Property FKeyModifiers As Func(Of ModifierKeys) = Function() Keyboard.Modifiers
    ' True after typing sent the focus to the command line (focus itself needs a shown window).
    Friend Property CommandLineWanted As Boolean
    ' Last panel explicitly given focus by keyboard/flow return helpers (observable in headless self-tests).
    Friend Property LastFocusedHost As PanelHost

    Private _filterArmed As Boolean
    Private _lastFilter As String = ""
    Private _barModifiers As ModifierKeys
    Private _barBuilt As Boolean
    Private _completionLine As String = Nothing
    Private _completionCaret As Integer = -1
    Private _completionFolder As String = Nothing
    Private _completionItems As List(Of CommandCompletion)
    Private _completionIndex As Integer = -1
    Private _applyingCompletion As Boolean
    Private _completionPending As Task(Of List(Of CommandCompletion))
    Private _completionSteps As Integer
    ' How long a completion key may hold the window. Ordinary folders answer within it, so Tab then Enter runs
    ' the completed line; a slower answer comes later, while the window goes on (FILEDO-0920).
    Friend Property CompletionGrace As TimeSpan = TimeSpan.FromMilliseconds(150)
    Friend ReadOnly Property CompletionPending As Boolean
        Get
            Return _completionPending IsNot Nothing
        End Get
    End Property
    Private Shared ReadOnly _fkeyWindowsGate As New Object()
    Private Shared ReadOnly _fkeyWindows As New List(Of WeakReference(Of CommanderWindow))()
    Private Shared _contextMenuClosedRegistered As Boolean

    Private Shared Function IsTextFieldFocused() As Boolean
        Return TypeOf Keyboard.FocusedElement Is TextBox OrElse TypeOf Keyboard.FocusedElement Is PasswordBox
    End Function

    Private Sub OnWindowKey(sender As Object, e As KeyEventArgs)
        If RouteHelpKey(e) Then
            e.Handled = True
            Return
        End If
        Dim pressed = If(e.Key = Key.System, e.SystemKey, e.Key)
        If IsModifierKey(pressed) Then
            UpdateFKeyBar(Keyboard.Modifiers)
            Return
        End If
        If RouteKey(pressed, Keyboard.Modifiers, IsTextFieldFocused()) Then e.Handled = True
    End Sub

    Private Sub OnWindowKeyUp(sender As Object, e As KeyEventArgs)
        If IsModifierKey(If(e.Key = Key.System, e.SystemKey, e.Key)) Then UpdateFKeyBar(Keyboard.Modifiers)
    End Sub

    Private Sub OnWindowText(sender As Object, e As TextCompositionEventArgs)
        If IsTextFieldFocused() Then Return
        If StripFocused OrElse BarFocused OrElse CornersFocused OrElse DriveBarFocused Then
            e.Handled = True
            Return
        End If
        If HandleTyped(e.Text) Then e.Handled = True
    End Sub

    Private Shared Function IsModifierKey(k As Key) As Boolean
        Return k = Key.LeftShift OrElse k = Key.RightShift OrElse k = Key.LeftCtrl OrElse k = Key.RightCtrl OrElse
               k = Key.LeftAlt OrElse k = Key.RightAlt OrElse k = Key.LWin OrElse k = Key.RWin
    End Function

    ' A key that types a character when Shift is the only modifier (letters, digits, the number pad,
    ' punctuation, Space).
    Friend Shared Function IsTypingKey(key As Key, modifiers As ModifierKeys) As Boolean
        If modifiers <> ModifierKeys.None AndAlso modifiers <> ModifierKeys.Shift Then Return False
        If (key >= Key.A AndAlso key <= Key.Z) OrElse (key >= Key.D0 AndAlso key <= Key.D9) OrElse
           (key >= Key.NumPad0 AndAlso key <= Key.Divide) Then Return True
        Return key = Key.Space OrElse (key >= Key.Oem1 AndAlso key <= Key.Oem102)
    End Function

    Private Shared Function IsMovingKey(key As Key) As Boolean
        Return key = Key.Up OrElse key = Key.Down OrElse key = Key.PageUp OrElse key = Key.PageDown OrElse
               key = Key.Home OrElse key = Key.End OrElse key = Key.Left OrElse key = Key.Right
    End Function

    ' INPUT-CHORD item M: while a text field (the command line, the path line, a dialog field) has the
    ' focus, every key belongs to it and no chord of the window fires.
    Friend Function RouteKey(key As Key, modifiers As ModifierKeys, textFocused As Boolean) As Boolean
        ' FILEDO-0514: the walk over the parts of the window is the one chord a text field lets through.
        Dim walk = PartWalkOf(key, modifiers)
        If walk <> 0 Then
            WalkParts(walk)
            Return True
        End If
        If StripFocused Then Return StripKey(key, modifiers)
        If textFocused Then Return False
        If BarFocused Then Return BarKey(key, modifiers)
        If DriveBarFocused Then Return DriveBarKey(key, modifiers)
        If TabStripFocused Then Return TabStripKey(key, modifiers)
        If CornersFocused Then Return CornerKey(key, modifiers)
        Return HandleWindowKey(key, modifiers)
    End Function

    ' A key pressed in a panel; True when it was used. Friend for the self-test.
    Friend Function HandleWindowKey(key As Key, modifiers As ModifierKeys) As Boolean
        If SortModeKey(key, modifiers) Then Return True
        Dim view = ActiveHost.View
        Dim typed = If(view.NameFilter.Length > 0, view.NameFilter, view.JumpText)
        If (typed.Length > 0 OrElse _filterArmed) AndAlso modifiers = ModifierKeys.None Then
            If key = Key.Escape Then
                EndTyping()
                Return True
            End If
            If key = Key.Back AndAlso typed.Length > 0 Then
                ShortenTyping()
                Return True
            End If
            If view.JumpText.Length > 0 AndAlso IsMovingKey(key) Then view.JumpText = ""
        End If
        ' While the filter or the jump holds text, every printable key extends it (Shift+letter too).
        If (typed.Length > 0 OrElse _filterArmed) AndAlso IsTypingKey(key, modifiers) Then Return False
        ' Norton: Space types into a command line that holds text.
        If key = Key.Space AndAlso modifiers = ModifierKeys.None AndAlso Bindings.EffectiveTyping = TypingMode.CommandLine AndAlso
           CommandLine.Text.Length > 0 Then Return False
        If (modifiers And (ModifierKeys.Control Or ModifierKeys.Alt)) = (ModifierKeys.Control Or ModifierKeys.Alt) AndAlso AltGrDown.Invoke() Then Return False
        Dim chord = KeyChord.FromKey(key, modifiers)
        If chord Is Nothing Then Return BuiltInKey(key, modifiers)
        ' Norton: letters go to the command line, Shift+letter too (FILEDO-0437).
        If modifiers = ModifierKeys.Shift AndAlso Bindings.EffectiveTyping = TypingMode.CommandLine AndAlso
           chord.TypesText AndAlso chord.Trigger <> "Space" Then Return False
        Dim action = Bindings.Resolve(chord)
        If action Is Nothing Then
            If Bindings.IsUnbound(chord) Then Return True
            If key = Key.Escape AndAlso modifiers = ModifierKeys.None Then Return EscapeKey()
            If QuickSearchChord(key, modifiers, chord.Trigger) Then Return True
            Return False
        End If
        If action.IsHeld Then Return True
        RunAction(action, triggerChord:=chord)
        Return True
    End Function

    ' Hook for self-test to simulate a non-Latin keyboard layout without switching OS input locales.
    Friend QuickSearchLayoutChar As Func(Of Key, String) = AddressOf LayoutCharForKey

    Private Shared Function LayoutCharForKey(key As Key) As String
        Dim vk = KeyInterop.VirtualKeyFromKey(key)
        If vk <= 0 Then Return Nothing
        Dim scan = MapVirtualKeyW(CUInt(vk), 0UI)
        Dim state(255) As Byte
        Dim sb As New System.Text.StringBuilder(4)
        Dim hkl = GetKeyboardLayout(0UI)
        Dim rc = ToUnicodeEx(CUInt(vk), scan, state, sb, sb.Capacity, 0UI, hkl)
        If rc = 1 AndAlso sb.Length = 1 Then Return sb.ToString()
        Return Nothing
    End Function

    <System.Runtime.InteropServices.DllImport("user32.dll")>
    Private Shared Function GetKeyboardLayout(idThread As UInteger) As IntPtr
    End Function

    <System.Runtime.InteropServices.DllImport("user32.dll", CharSet:=System.Runtime.InteropServices.CharSet.Unicode)>
    Private Shared Function MapVirtualKeyW(uCode As UInteger, uMapType As UInteger) As UInteger
    End Function

    <System.Runtime.InteropServices.DllImport("user32.dll", CharSet:=System.Runtime.InteropServices.CharSet.Unicode)>
    Private Shared Function ToUnicodeEx(wVirtKey As UInteger, wScanCode As UInteger, lpKeyState() As Byte,
                                        pwszBuff As System.Text.StringBuilder, cchBuff As Integer,
                                        wFlags As UInteger, dwhkl As IntPtr) As Integer
    End Function

    ' The quick search on letters with Alt or Ctrl+Alt (FILEDO-0467), and Norton's Alt+letter jump
    ' while the letters-alone choice stands.
    Private Function QuickSearchChord(key As Key, modifiers As ModifierKeys, trigger As String) As Boolean
        Dim resolved = QuickSearchLayoutChar?.Invoke(key)
        Dim ch = If(Not String.IsNullOrEmpty(resolved) AndAlso resolved.Length = 1 AndAlso Char.IsLetterOrDigit(resolved(0)), resolved, trigger)
        If ch.Length <> 1 OrElse Not Char.IsLetterOrDigit(ch(0)) Then Return False
        Dim view = ActiveHost.View
        Dim letter = ch.ToLowerInvariant()
        Select Case _panelOptions.QuickKeys
            Case "alt"
                If modifiers <> ModifierKeys.Alt Then Return False
            Case "ctrlalt"
                If modifiers <> (ModifierKeys.Control Or ModifierKeys.Alt) Then Return False
            Case Else
                ' Norton: Alt+letter is the quick search.
                If Bindings.Scheme <> KeyScheme.NortonDos OrElse modifiers <> ModifierKeys.Alt Then Return False
                view.JumpText = ""
                ExtendJump(letter)
                Return True
        End Select
        If view.NameFilter.Length > 0 OrElse _filterArmed OrElse Bindings.EffectiveTyping = TypingMode.Filter Then
            ExtendFilter(letter)
        Else
            ExtendJump(letter)
        End If
        Return True
    End Function

    ' Keys with no token in the chord notation, fixed: the Menu key and Ctrl with the key left of Z.
    Private Function BuiltInKey(key As Key, modifiers As ModifierKeys) As Boolean
        If key = Key.Apps AndAlso modifiers = ModifierKeys.None Then Return RunAction(Actions.Find("panel.selectionMenu"))
        If key = Key.OemBackslash AndAlso modifiers = ModifierKeys.Control Then Return RunAction(Actions.Find("nav.root"))
        Return False
    End Function

    Private Function EscapeKey() As Boolean
        If ActiveHost.View.CancelConnecting() Then
            FocusPanel(ActiveHost)
            Return True
        End If
        If ActiveHost.View.Branch.IsScanning Then
            ActiveHost.View.StopBranchScan()
            Return True
        End If
        If ActiveHost.InfoStrip.Visibility = Visibility.Visible Then
            ActiveHost.HideInfo()
            Return True
        End If
        If CommandLine.Text.Length > 0 Then
            CommandLine.Clear()
            Return True
        End If
        Return False
    End Function

    ' ---- typing -----------------------------------------------------------------------------------

    ' A character typed in a panel; True when it was used.
    Friend Function HandleTyped(text As String) As Boolean
        If String.IsNullOrEmpty(text) OrElse Char.IsControl(text(0)) Then Return False
        ' FILEDO-0698: inside the sorting mode the filter rests.
        If SortMode Then Return True
        Dim view = ActiveHost.View
        If view.NameFilter.Length > 0 OrElse _filterArmed Then Return ExtendFilter(text)
        If view.JumpText.Length > 0 Then Return ExtendJump(text)
        ' Search asked for with a modifier: plain letters go to the command line.
        Select Case If(_panelOptions.QuickKeys = "letters", Bindings.EffectiveTyping, TypingMode.CommandLine)
            Case TypingMode.Filter
                Return ExtendFilter(text)
            Case TypingMode.Jump
                Return ExtendJump(text)
            Case Else
                SendToCommandLine(text)
                Return True
        End Select
    End Function

    ' A character that would leave no name is not taken.
    Private Function ExtendFilter(text As String) As Boolean
        Dim view = ActiveHost.View
        Dim wanted = view.NameFilter & text
        If view.MatchCount(wanted) = 0 Then Return True
        _filterArmed = False
        _lastFilter = wanted
        view.NameFilter = wanted
        Return True
    End Function

    Private Function ExtendJump(text As String) As Boolean
        Dim view = ActiveHost.View
        Dim wanted = view.JumpText & text
        If view.List.FindTyped(wanted) < 0 Then Return True
        view.JumpText = wanted
        Return True
    End Function

    Friend Sub EndTyping()
        _filterArmed = False
        ActiveHost.View.NameFilter = ""
        ActiveHost.View.JumpText = ""
        ActiveHost.UpdateTyping()
        FocusPanel(ActiveHost)
    End Sub

    Private Sub ShortenTyping()
        Dim view = ActiveHost.View
        If view.NameFilter.Length > 0 Then
            view.NameFilter = view.NameFilter.Substring(0, view.NameFilter.Length - 1)
        Else
            view.JumpText = view.JumpText.Substring(0, view.JumpText.Length - 1)
        End If
    End Sub

    ' Ctrl+F, Ctrl+S: the next characters filter the list whatever the typing mode says.
    Friend Sub ArmFilter()
        If ActiveHost.View.NameFilter.Length > 0 Then Return
        ActiveHost.View.JumpText = ""
        _filterArmed = True
        ActiveHost.UpdateTyping(True)
    End Sub

    Friend Sub ApplyLastFilter()
        If _lastFilter.Length = 0 Then Return
        _filterArmed = False
        If ActiveHost.View.MatchCount(_lastFilter) > 0 Then ActiveHost.View.NameFilter = _lastFilter
    End Sub

    ' ---- the command line -------------------------------------------------------------------------

    Friend Sub SendToCommandLine(text As String)
        CommandLine.Text &= text
        CommandLine.CaretIndex = CommandLine.Text.Length
        CommandLineWanted = True
        CommandLine.Focus()
    End Sub

    Friend Sub InsertIntoLine(text As String)
        If String.IsNullOrEmpty(text) Then Return
        Dim at = CommandLine.CaretIndex
        Dim before = If(at > 0 AndAlso CommandLine.Text(at - 1) <> " "c, " ", "")
        CommandLine.Text = CommandLine.Text.Insert(at, before & text & " ")
        CommandLine.CaretIndex = at + before.Length + text.Length + 1
        CommandLineWanted = True
        CommandLine.Focus()
    End Sub

    Private Shared Function Quoted(text As String) As String
        If String.IsNullOrEmpty(text) Then Return text
        Return If(text.Contains(" "c), """" & text & """", text)
    End Function

    ' The cursor row's name, or its full path.
    Private Function CursorText(full As Boolean) As String
        Dim item = ActiveHost.View.List.CursorItem
        If item Is Nothing OrElse item.IsParent Then Return Nothing
        Return Quoted(If(full, IO.Path.Combine(If(ActiveHost.View.Folder, ""), item.Name), item.Name))
    End Function

    Friend Sub FocusPanel(Optional host As PanelHost = Nothing)
        Dim target = If(host, ActiveHost)
        CommandLineWanted = False
        Commands.ResetStep()
        LastFocusedHost = target
        target?.View.List.Focus()
    End Sub

    Friend Sub ReturnToPanel()
        FocusPanel(ActiveHost)
    End Sub

    Private Sub OnCommandLineKey(sender As Object, e As KeyEventArgs)
        If CommandLineKey(If(e.Key = Key.System, e.SystemKey, e.Key), Keyboard.Modifiers) Then e.Handled = True
    End Sub

    ' The command line's own keys; every other key edits the line (INPUT-CHORD item M).
    Friend Function CommandLineKey(key As Key, modifiers As ModifierKeys) As Boolean
        Const Ctrl = ModifierKeys.Control
        Select Case True
            Case (key = Key.Tab AndAlso modifiers = ModifierKeys.None) OrElse (key = Key.Space AndAlso modifiers = Ctrl)
                CompleteCommandLine()
            Case key = Key.Enter AndAlso (modifiers = ModifierKeys.None OrElse modifiers = ModifierKeys.Shift)
                RunCommandLine(modifiers = ModifierKeys.Shift)
            Case key = Key.Escape AndAlso modifiers = ModifierKeys.None
                CommandLine.Clear()
                ReturnToPanel()
            Case (key = Key.Up OrElse key = Key.Down) AndAlso modifiers = ModifierKeys.None
                Dim line = Commands.Step(key = Key.Up)
                If line IsNot Nothing Then
                    CommandLine.Text = line
                    CommandLine.CaretIndex = line.Length
                End If
            Case key = Key.Enter AndAlso modifiers = Ctrl
                InsertIntoLine(CursorText(False))
            Case key = Key.Enter AndAlso modifiers = (Ctrl Or ModifierKeys.Shift)
                InsertIntoLine(CursorText(True))
            Case key = Key.OemOpenBrackets AndAlso modifiers = Ctrl
                InsertIntoLine(Quoted(LeftHost.View.Folder))
            Case key = Key.OemCloseBrackets AndAlso modifiers = Ctrl
                InsertIntoLine(Quoted(RightHost.View.Folder))
            Case (key = Key.F8 AndAlso modifiers = ModifierKeys.Alt) OrElse (key = Key.Down AndAlso modifiers = Ctrl)
                ShowCommandHistory()
            Case Else
                Return False
        End Select
        Return True
    End Function

    ' Tab and Ctrl+Space: the next candidate. With none the line and its focus stay; Esc leaves the line.
    Private Sub CompleteCommandLine()
        Dim line = CommandLine.Text
        Dim caret = CommandLine.CaretIndex
        Dim folder = ActiveHost.View.Folder
        CommandLineWanted = True
        If CompletionStands() Then
            If _completionItems IsNot Nothing Then
                StepCompletion(1)
                Return
            End If
            If _completionPending IsNot Nothing Then
                _completionSteps += 1
                Return
            End If
        End If
        _completionItems = Nothing
        _completionLine = line
        _completionCaret = caret
        _completionFolder = folder
        _completionSteps = 1
        Dim listing = Task.Run(Function() CommandLineRun.Complete(line, caret, folder))
        _completionPending = listing
        If Task.WaitAny({listing}, CompletionGrace) >= 0 Then
            TakeCompletion(listing)
        Else
            listing.ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() TakeCompletion(t)), TaskScheduler.Default)
        End If
    End Sub

    ' True while the line, the caret and the folder are those of the last completion.
    Private Function CompletionStands() As Boolean
        Return _completionLine = CommandLine.Text AndAlso _completionCaret = CommandLine.CaretIndex AndAlso
               _completionFolder = ActiveHost.View.Folder
    End Function

    ' The names have come. A line that was edited or left while they were read stays as it is.
    Private Sub TakeCompletion(listing As Task(Of List(Of CommandCompletion)))
        If listing IsNot _completionPending Then Return
        _completionPending = Nothing
        If listing.Status <> TaskStatus.RanToCompletion OrElse listing.Result.Count = 0 Then Return
        If Not CommandLineWanted OrElse Not CompletionStands() OrElse (IsVisible AndAlso Not CommandLine.IsKeyboardFocused) Then Return
        _completionItems = listing.Result
        _completionIndex = -1
        StepCompletion(_completionSteps)
    End Sub

    Private Sub StepCompletion(steps As Integer)
        _completionIndex = (_completionIndex + steps) Mod _completionItems.Count
        Dim item = _completionItems(_completionIndex)
        _applyingCompletion = True
        Try
            CommandLine.Text = item.Line
        Finally
            _applyingCompletion = False
        End Try
        CommandLine.CaretIndex = item.Start
        _completionLine = item.Line
        _completionCaret = item.Start
    End Sub

    ' Runs the typed line in the active panel's folder; Shift+Enter keeps a console open.
    Friend Function RunCommandLine(keepConsole As Boolean) As LinePlan
        Dim line = CommandLine.Text
        Dim host = ActiveHost
        Dim plan = CommandLineRun.Classify(line, host.View.Folder)
        If plan.Kind = LineKind.None Then
            ReturnToPanel()
            Return plan
        End If
        Commands.Add(line)
        Commands.Save(_store.SharedPart)
        SaveShared()
        CommandLine.Clear()
        If plan.Kind = LineKind.ChangeFolder Then
            host.NavigateTo(plan.Target)
        ElseIf (plan.Kind = LineKind.FileDo AndAlso Not keepConsole AndAlso plan.Arguments.Length > 0) OrElse
               (plan.Kind = LineKind.OpenFile AndAlso JobPlanner.IsBatchFile(plan.Target)) Then
            ' FILEDO-0417: a typed FileDO command and a .lst batch can start now, go to the background or a queue.
            If plan.Kind = LineKind.FileDo Then OfferTypedCommand(plan.Arguments, host.View.Folder) Else OfferBatch(plan.Target)
            Return plan
        Else
            Try
                Dim started = CommandLineRun.Start(plan, line, host.View.Folder, keepConsole)
                If started IsNot Nothing Then
                    started.EnableRaisingEvents = True
                    AddHandler started.Exited, Sub() Dispatcher.BeginInvoke(Sub()
                                                                                LeftHost.Reread()
                                                                                RightHost.Reread()
                                                                            End Sub)
                End If
                RecordCommandLine(plan, line, host.View.Folder, keepConsole)
            Catch
                ShowNote(host, String.Format(CommanderText.T("cmdline.failed", LanguageCode), If(plan.Target.Length > 0, plan.Target, line)))
            End Try
        End If
        ReturnToPanel()
        Return plan
    End Function

    Private Sub ShowNote(host As PanelHost, text As String, Optional actionLabel As String = Nothing, Optional action As Action = Nothing,
                         Optional tone As PanelInfoTone = PanelInfoTone.Normal,
                         Optional secondaryActionLabel As String = Nothing, Optional secondaryAction As Action = Nothing)
        host.SetInfoTone(tone)
        host.SetInfoAction(actionLabel, action)
        host.SetInfoSecondaryAction(secondaryActionLabel, secondaryAction)
        host.InfoText.Text = DevicePlace.SanitizeText(text, LanguageCode)
        host.InfoStrip.Visibility = Visibility.Visible
    End Sub

    Friend Function BuildCommandHistoryMenu() As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, CommanderText.T("act.cmdline.history", LanguageCode))
        Dim items As New List(Of MenuItem)()
        Dim cmdGlyph = MenuGlyphs.ForRole("cmd.history")
        For Each line In Commands.Lines
            Dim l = line
            Dim mi As New MenuItem() With {.Header = l.Replace("_", "__"), .Tag = l}
            SetMenuIcon(mi, cmdGlyph)
            AddHandler mi.Click, Sub()
                                     CommandLine.Text = l
                                     CommandLine.CaretIndex = l.Length
                                     CommandLineWanted = True
                                     CommandLine.Focus()
                                 End Sub
            items.Add(mi)
        Next
        If items.Count = 0 Then
            menu.Items.Add(New MenuItem() With {.Header = CommanderText.T("history.commands.empty", LanguageCode), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
        Else
            MenuGrouping.AddPartitioned(menu.Items, items, LanguageCode, CommanderText.T("act.cmdline.history", LanguageCode), MenuItemBudget(), MenuIconFactory(cmdGlyph))
        End If
        Return menu
    End Function

    Friend Sub ShowCommandHistory()
        Dim menu = BuildCommandHistoryMenu()
        menu.PlacementTarget = CommandLine
        menu.Placement = Controls.Primitives.PlacementMode.Top
        menu.IsOpen = True
    End Sub

    ' ---- the F-key bar ----------------------------------------------------------------------------

    ' Shows what the scheme's F-keys do under the held modifiers; a held key's cell has no label.
    Friend Sub UpdateFKeyBar(modifiers As ModifierKeys, Optional force As Boolean = False)
        modifiers = modifiers And (ModifierKeys.Control Or ModifierKeys.Shift Or ModifierKeys.Alt)
        If _barBuilt AndAlso Not force AndAlso modifiers = _barModifiers Then Return
        _barBuilt = True
        _barModifiers = modifiers
        FKeyBar.Children.Clear()
        For Each cell In Bindings.BarCells(modifiers)
            Dim a = cell.Action
            Dim keyText = cell.Chord.Text
            Dim label = If(a Is Nothing, keyText, keyText & " " & a.Name(LanguageCode))
            Dim button As New Button() With {
                .Content = label, .Tag = a, .IsEnabled = a IsNot Nothing AndAlso a.CanRun, .Focusable = False,
                .Background = Role("Control"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Border")
            }
            AutomationProperties.SetName(button, label)
            If a IsNot Nothing Then AddHandler button.Click, Sub() RunAction(a)
            FKeyBar.Children.Add(button)
        Next
        PaintFKeyBar()
        ' FILEDO-0974: new key captions (a scheme or a key change) move the room the corners have.
        If force Then LayoutCorners()
    End Sub

    ' Any ContextMenu (popup) captures input inside this process and swallows modifier KeyUp without
    ' raising Window.Deactivated; resync the F-key bar from the real modifier state when it closes
    ' (FILEDO-0830).
    Private Sub RegisterContextMenuFKeySync()
        SyncLock _fkeyWindowsGate
            If Not _contextMenuClosedRegistered Then
                EventManager.RegisterClassHandler(GetType(ContextMenu), ContextMenu.ClosedEvent,
                                                  New RoutedEventHandler(AddressOf OnAnyContextMenuClosed), True)
                _contextMenuClosedRegistered = True
            End If
            _fkeyWindows.RemoveAll(Function(wr)
                                       Dim existing As CommanderWindow = Nothing
                                       Return Not wr.TryGetTarget(existing) OrElse existing Is Me
                                   End Function)
            _fkeyWindows.Add(New WeakReference(Of CommanderWindow)(Me))
        End SyncLock
    End Sub

    Private Sub UnregisterContextMenuFKeySync()
        SyncLock _fkeyWindowsGate
            _fkeyWindows.RemoveAll(Function(wr)
                                       Dim existing As CommanderWindow = Nothing
                                       Return Not wr.TryGetTarget(existing) OrElse existing Is Me
                                   End Function)
        End SyncLock
    End Sub

    Private Shared Sub OnAnyContextMenuClosed(sender As Object, e As RoutedEventArgs)
        Dim menu = TryCast(sender, ContextMenu)
        If menu Is Nothing Then Return
        Dim targetWindow = If(menu.PlacementTarget IsNot Nothing, Window.GetWindow(menu.PlacementTarget), Nothing)
        Dim targets As New List(Of CommanderWindow)()
        SyncLock _fkeyWindowsGate
            _fkeyWindows.RemoveAll(Function(wr)
                                       Dim w As CommanderWindow = Nothing
                                       If Not wr.TryGetTarget(w) Then Return True
                                       If w.Dispatcher Is menu.Dispatcher Then
                                           If targetWindow Is w OrElse (targetWindow Is Nothing AndAlso (w.IsActive OrElse PresentationSource.FromVisual(w) Is Nothing)) Then
                                               targets.Add(w)
                                           End If
                                       End If
                                       Return False
                                   End Function)
        End SyncLock
        For Each w In targets
            w.SyncFKeyBar()
        Next
    End Sub

    Private Sub OnFKeyPopupClosed(sender As Object, e As RoutedEventArgs)
        SyncFKeyBar()
    End Sub

    ' Resyncs the bottom F-key bar from the real modifier keys (or clears it when a shown window is
    ' inactive, e.g. Alt+Tab dismissing a menu while Alt is held) (FILEDO-0830).
    Friend Sub SyncFKeyBar()
        If PresentationSource.FromVisual(Me) IsNot Nothing AndAlso Not IsActive Then
            UpdateFKeyBar(ModifierKeys.None)
            Return
        End If
        UpdateFKeyBar(FKeyModifiers.Invoke())
    End Sub

    ' The labels the bar shows now (the self-test reads them).
    Friend Function FKeyLabels() As List(Of String)
        Return FKeyBar.Children.OfType(Of Button)().Select(Function(b) CStr(b.Content)).ToList()
    End Function
End Class
