Option Strict On
Option Explicit On
Option Infer On

' The parts of the window walked by Ctrl+Shift+F6 (forward) and Ctrl+Shift+F7 (back) (FILEDO-0514, INPUT-PARITY
' 0.10, FILE-MANAGER-KEYBOARD section 3): the menu bar, the tab strip of the active panel, the left list, the
' right list, the command line and the jobs strip, round. A part that is not there (a hidden menu bar or panel,
' an empty jobs strip) is skipped. The chord works from every part, the text fields included.
Partial Public NotInheritable Class CommanderWindow

    Friend Const PartNextId As String = "window.partNext"
    Friend Const PartPrevId As String = "window.partPrev"

    Friend Enum WindowPart
        Menu = 0
        Drives = 1
        Tabs = 2
        LeftList = 3
        RightList = 4
        Line = 5
        Jobs = 6
        Corners = 7
    End Enum

    Private Const PartCount As Integer = 8

    Private Sub AttachPartActions()
        Attach(PartNextId, Sub(c) WalkParts(1))
        Attach(PartPrevId, Sub(c) WalkParts(-1))
    End Sub

    ' +1 or -1 when the chord is bound to a part walk, else 0.
    Private Function PartWalkOf(key As Key, modifiers As ModifierKeys) As Integer
        Dim chord = KeyChord.FromKey(key, modifiers)
        If chord Is Nothing Then Return 0
        Dim action = Bindings.Resolve(chord)
        If action Is Nothing OrElse action.IsHeld Then Return 0
        If action.Id = PartNextId Then Return 1
        If action.Id = PartPrevId Then Return -1
        Return 0
    End Function

    ' The part the keyboard focus is in now.
    Friend Function CurrentPart() As WindowPart
        If StripFocused Then Return WindowPart.Jobs
        If CommandLine.IsKeyboardFocusWithin Then Return WindowPart.Line
        If MenuBar.IsKeyboardFocusWithin Then Return WindowPart.Menu
        If DriveBarFocused Then Return WindowPart.Drives
        If TabStripFocused Then Return WindowPart.Tabs
        If CornersFocused Then Return WindowPart.Corners
        Return If(_rightActive, WindowPart.RightList, WindowPart.LeftList)
    End Function

    Friend Function PartAvailable(part As WindowPart) As Boolean
        Select Case part
            Case WindowPart.Menu
                Return MenuBar.Visibility = Visibility.Visible AndAlso MenuBar.Items.OfType(Of MenuItem)().Any()
            Case WindowPart.Drives
                Return DriveBarButtonsOf(ActiveDriveBar()).Count > 0
            Case WindowPart.Tabs
                Return ActiveHost.TabStrip.Children.Count > 0
            Case WindowPart.LeftList
                Return _leftShown
            Case WindowPart.RightList
                Return _rightShown
            Case WindowPart.Line
                Return CommandLine.Visibility = Visibility.Visible
            Case WindowPart.Corners
                Return CornerButtons().Count > 0
            Case Else
                Return _stripLines.Count > 0
        End Select
    End Function

    ' Moves the focus to the next (+1) or previous (-1) part that exists; False when there is none to go to.
    Friend Function WalkParts(delta As Integer) As Boolean
        Dim here = CInt(CurrentPart())
        For i = 1 To PartCount
            Dim target = CType(((here + delta * i) Mod PartCount + PartCount) Mod PartCount, WindowPart)
            If target = CType(here, WindowPart) Then Exit For
            If PartAvailable(target) Then
                LeaveParts()
                FocusPart(target)
                Return True
            End If
        Next
        Return False
    End Function

    ' What the part being left holds on to is let go: the jobs strip's own focus mode, the command line's wish.
    Private Sub LeaveParts()
        If _stripIndex >= 0 Then LeaveStrip(False)
        CommandLineWanted = False
    End Sub

    Friend Sub FocusPart(part As WindowPart)
        Select Case part
            Case WindowPart.Menu
                MenuBar.Items.OfType(Of MenuItem)().First().Focus()
            Case WindowPart.Drives
                FocusDriveBar()
            Case WindowPart.Tabs
                FocusTabStrip()
            Case WindowPart.LeftList
                SetActive(False)
                LeftHost.View.List.Focus()
            Case WindowPart.RightList
                SetActive(True)
                RightHost.View.List.Focus()
            Case WindowPart.Line
                CommandLineWanted = True
                CommandLine.Focus()
            Case WindowPart.Corners
                FocusCorners()
            Case Else
                ToggleStripFocus()
        End Select
    End Sub

    ' ---- the drive bar ----------------------------------------------------------------------------

    Friend Function ActiveDriveBar() As WrapPanel
        If _options IsNot Nothing AndAlso _options.DriveBar = "none" Then Return Nothing
        If _options IsNot Nothing AndAlso _options.DriveBar = "shared" Then
            Return If(_sharedDrives IsNot Nothing AndAlso _sharedDrives.Visibility = Visibility.Visible, _sharedDrives, Nothing)
        End If
        Dim bar = ActiveHost?.DriveButtons
        Return If(bar IsNot Nothing AndAlso bar.Visibility = Visibility.Visible, bar, Nothing)
    End Function

    Friend Shared Function DriveBarButtonsOf(bar As WrapPanel) As List(Of Button)
        If bar Is Nothing Then Return New List(Of Button)()
        Return bar.Children.OfType(Of Button)().Where(Function(b) b.Visibility = Visibility.Visible AndAlso b.IsEnabled).ToList()
    End Function

    Private Function FocusedDriveButton() As Button
        Dim button = TryCast(Keyboard.FocusedElement, Button)
        If button Is Nothing Then Return Nothing
        Dim parent = button.Parent
        If ReferenceEquals(parent, LeftHost.DriveButtons) OrElse
           ReferenceEquals(parent, RightHost.DriveButtons) OrElse
           ReferenceEquals(parent, _sharedDrives) Then
            Return button
        End If
        Return Nothing
    End Function

    Friend ReadOnly Property DriveBarFocused As Boolean
        Get
            Return FocusedDriveButton() IsNot Nothing
        End Get
    End Property

    ' The drive bar is never a Tab stop: its active button (or the first one) takes focus while visited.
    Friend Sub FocusDriveBar()
        Dim buttons = DriveBarButtonsOf(ActiveDriveBar())
        If buttons.Count = 0 Then Return
        Dim selected = buttons.FirstOrDefault(Function(b) TypeOf b Is PanelDriveButton AndAlso DirectCast(b, PanelDriveButton).IsSelected)
        FocusDriveButton(If(selected, buttons(0)))
    End Sub

    Private Shared Sub FocusDriveButton(button As Button)
        If button Is Nothing Then Return
        If TypeOf button Is PanelDriveButton Then
            DirectCast(button, PanelDriveButton).FocusTemporarily()
            Return
        End If
        button.Focusable = True
        Dim release As KeyboardFocusChangedEventHandler = Nothing
        release = Sub(s, e)
                      button.Focusable = False
                      RemoveHandler button.LostKeyboardFocus, release
                  End Sub
        AddHandler button.LostKeyboardFocus, release
        Keyboard.Focus(button)
    End Sub

    Friend Shared Function StepDriveBarButton(buttons As IReadOnlyList(Of Button), current As Button, key As Key) As Button
        If buttons Is Nothing OrElse buttons.Count = 0 Then Return Nothing
        Select Case key
            Case Key.Home
                Return buttons(0)
            Case Key.End
                Return buttons(buttons.Count - 1)
            Case Key.Left, Key.Right
                Dim at = If(current Is Nothing, -1, buttons.ToList().IndexOf(current))
                If at < 0 Then Return If(key = Key.Left, buttons(buttons.Count - 1), buttons(0))
                Dim delta = If(key = Key.Left, -1, 1)
                Return buttons(((at + delta) Mod buttons.Count + buttons.Count) Mod buttons.Count)
            Case Else
                Return Nothing
        End Select
    End Function

    ' A key while a drive bar button has the focus: Left/Right/Home/End step through the bar, Esc returns to
    ' the list; Enter, Space, Apps and Shift+F10 stay with the button. True when the key was used.
    Friend Function DriveBarKey(key As Key, modifiers As ModifierKeys) As Boolean
        If modifiers = ModifierKeys.Shift AndAlso key = Key.F10 Then Return False
        If modifiers = ModifierKeys.None Then
            Select Case key
                Case Key.Left, Key.Right, Key.Home, Key.End
                    Dim current = FocusedDriveButton()
                    Dim bar = If(TryCast(current?.Parent, WrapPanel), ActiveDriveBar())
                    Dim nextBtn = StepDriveBarButton(DriveBarButtonsOf(bar), current, key)
                    FocusDriveButton(nextBtn)
                    Return True
                Case Key.Escape
                    ActiveHost.View.CancelConnecting()
                    ReturnToPanel()
                    Return True
                Case Key.Enter, Key.Space, Key.Apps
                    Return False
            End Select
        End If
        Return HandleWindowKey(key, modifiers)
    End Function

    ' ---- the tab strip ----------------------------------------------------------------------------

    Private Function FocusedTabButton() As Button
        Dim button = TryCast(Keyboard.FocusedElement, Button)
        If button Is Nothing Then Return Nothing
        Return If(ReferenceEquals(button.Parent, LeftHost.TabStrip) OrElse ReferenceEquals(button.Parent, RightHost.TabStrip), button, Nothing)
    End Function

    Friend ReadOnly Property TabStripFocused As Boolean
        Get
            Return FocusedTabButton() IsNot Nothing
        End Get
    End Property

    ' The active tab's button takes the focus for as long as the strip is visited; tabs are never a Tab stop.
    Friend Sub FocusTabStrip()
        Dim host = ActiveHost
        Dim index = Math.Min(Math.Max(host.State.ActiveTab, 0), host.TabStrip.Children.Count - 1)
        If index < 0 Then Return
        Dim button = DirectCast(host.TabStrip.Children(index), Button)
        button.Focusable = True
        Dim release As KeyboardFocusChangedEventHandler = Nothing
        release = Sub(s, e)
                      button.Focusable = False
                      RemoveHandler button.LostKeyboardFocus, release
                  End Sub
        AddHandler button.LostKeyboardFocus, release
        Keyboard.Focus(button)
    End Sub

    ' A key while a tab has the focus: Left and Right step the tabs, Esc returns to the list; Enter and
    ' Space stay with the button. True when the key was used.
    Friend Function TabStripKey(key As Key, modifiers As ModifierKeys) As Boolean
        If modifiers = ModifierKeys.None Then
            Select Case key
                Case Key.Left, Key.Right
                    ActiveHost.StepTab(If(key = Key.Left, -1, 1))
                    FocusTabStrip()
                    Return True
                Case Key.Escape
                    ReturnToPanel()
                    Return True
                Case Key.Enter, Key.Space
                    Return False
            End Select
        End If
        Return HandleWindowKey(key, modifiers)
    End Function
End Class
