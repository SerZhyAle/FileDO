Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices
Imports System.Text

' A key chord in the shared chord notation (INPUT-CHORD rules 1-3, FILEDO-0402): modifiers in the
' fixed order Ctrl, Shift, Alt, Win, then exactly one trigger, joined by "+". The stored form is
' invariant ASCII and never depends on the keyboard layout. A reader is lenient in spelling and strict
' in meaning: a token it does not know makes the chord inert, it never becomes another chord.
Public NotInheritable Class KeyChord

    Public ReadOnly Property Modifiers As ModifierKeys
    Public ReadOnly Property Trigger As String

    Private Sub New(modifiers As ModifierKeys, trigger As String)
        Me.Modifiers = modifiers
        Me.Trigger = trigger
    End Sub

    ' Canonical trigger token -> WPF key. Rule 1 plus the trigger names admitted by the 2026-10-17
    ' amendment (arrows, number pad, brackets, punctuation) and Backquote (0.8). IntlBackslash and
    ' NumpadEnter are admitted by 0.8 too, but Commander does not store them: it has no use for them.
    Private Shared ReadOnly TokenKeys As New Dictionary(Of String, Key)(StringComparer.OrdinalIgnoreCase)
    Private Shared ReadOnly KeyTokens As New Dictionary(Of Key, String)()
    Private Shared ReadOnly Aliases As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"Return", "Enter"}, {"Escape", "Esc"}, {"Del", "Delete"}, {"Ins", "Insert"}, {"PgUp", "PageUp"},
        {"PgDn", "PageDown"}, {"PrtSc", "PrintScreen"}, {"PrtScn", "PrintScreen"}
    }

    Shared Sub New()
        For c = AscW("A"c) To AscW("Z"c)
            AddToken(ChrW(c).ToString(), CType([Enum].Parse(GetType(Key), ChrW(c).ToString()), Key))
        Next
        For d = 0 To 9
            AddToken(d.ToString(Globalization.CultureInfo.InvariantCulture), CType(CInt(Key.D0) + d, Key))
            AddToken("Numpad" & d.ToString(Globalization.CultureInfo.InvariantCulture), CType(CInt(Key.NumPad0) + d, Key))
        Next
        For f = 1 To 24
            AddToken("F" & f.ToString(Globalization.CultureInfo.InvariantCulture), CType(CInt(Key.F1) + f - 1, Key))
        Next
        AddToken("Space", Key.Space)
        AddToken("Enter", Key.Enter)
        AddToken("Tab", Key.Tab)
        AddToken("Esc", Key.Escape)
        AddToken("Backspace", Key.Back)
        AddToken("Delete", Key.Delete)
        AddToken("Insert", Key.Insert)
        AddToken("Home", Key.Home)
        AddToken("End", Key.End)
        AddToken("PageUp", Key.PageUp)
        AddToken("PageDown", Key.PageDown)
        AddToken("PrintScreen", Key.PrintScreen)
        AddToken("Left", Key.Left)
        AddToken("Right", Key.Right)
        AddToken("Up", Key.Up)
        AddToken("Down", Key.Down)
        AddToken("NumpadAdd", Key.Add)
        AddToken("NumpadSubtract", Key.Subtract)
        AddToken("NumpadMultiply", Key.Multiply)
        AddToken("NumpadDivide", Key.Divide)
        AddToken("NumpadDecimal", Key.Decimal)
        AddToken("BracketLeft", Key.OemOpenBrackets)
        AddToken("BracketRight", Key.OemCloseBrackets)
        AddToken("Period", Key.OemPeriod)
        AddToken("Comma", Key.OemComma)
        AddToken("Equal", Key.OemPlus)
        AddToken("Minus", Key.OemMinus)
        AddToken("Backslash", Key.OemPipe)
        AddToken("Backquote", Key.Oem3)
    End Sub

    Private Shared Sub AddToken(token As String, key As Key)
        TokenKeys(token) = key
        If Not KeyTokens.ContainsKey(key) Then KeyTokens(key) = token
    End Sub

    ' The canonical text: "Ctrl+Shift+Alt+Win+Trigger" with only the modifiers held.
    Public ReadOnly Property Text As String
        Get
            Dim sb As New StringBuilder()
            If (Modifiers And ModifierKeys.Control) <> 0 Then sb.Append("Ctrl+")
            If (Modifiers And ModifierKeys.Shift) <> 0 Then sb.Append("Shift+")
            If (Modifiers And ModifierKeys.Alt) <> 0 Then sb.Append("Alt+")
            If (Modifiers And ModifierKeys.Windows) <> 0 Then sb.Append("Win+")
            sb.Append(Trigger)
            Return sb.ToString()
        End Get
    End Property

    Public Overrides Function ToString() As String
        Return Text
    End Function

    Public ReadOnly Property TriggerKey As Key
        Get
            Return TokenKeys(Trigger)
        End Get
    End Property

    ' The chord a key press makes, or Nothing for a key with no token (a modifier alone, the Menu key,
    ' IntlBackslash ..). The trigger keeps its canonical spelling.
    Public Shared Function FromKey(key As Key, modifiers As ModifierKeys) As KeyChord
        Dim token As String = Nothing
        If Not KeyTokens.TryGetValue(key, token) Then Return Nothing
        Return New KeyChord(modifiers And (ModifierKeys.Control Or ModifierKeys.Shift Or ModifierKeys.Alt Or ModifierKeys.Windows), token)
    End Function

    ' Reads a stored chord (rule 2): case-insensitive, whitespace around "+" ignored, the aliases
    ' accepted, empty parts and repeated modifiers tolerated. Rule 3: no trigger, two triggers or an
    ' unknown token -> False (inert).
    Public Shared Function TryParse(text As String, ByRef chord As KeyChord) As Boolean
        chord = Nothing
        If String.IsNullOrWhiteSpace(text) Then Return False
        Dim mods As ModifierKeys = ModifierKeys.None
        Dim trigger As String = Nothing
        For Each raw In text.Split("+"c)
            Dim part = raw.Trim()
            If part.Length = 0 Then Continue For
            Select Case part.ToUpperInvariant()
                Case "CTRL", "CONTROL" : mods = mods Or ModifierKeys.Control
                Case "SHIFT" : mods = mods Or ModifierKeys.Shift
                Case "ALT" : mods = mods Or ModifierKeys.Alt
                Case "WIN", "META", "SUPER" : mods = mods Or ModifierKeys.Windows
                Case Else
                    If trigger IsNot Nothing Then Return False
                    Dim canonical As String = Nothing
                    If Aliases.TryGetValue(part, canonical) Then part = canonical
                    Dim k As Key
                    If Not TokenKeys.TryGetValue(part, k) Then Return False
                    trigger = KeyTokens(k)
            End Select
        Next
        If trigger Is Nothing Then Return False
        chord = New KeyChord(mods, trigger)
        Return True
    End Function

    ' The canonical form of a stored chord, or Nothing when it is inert.
    Public Shared Function Canonical(text As String) As String
        Dim chord As KeyChord = Nothing
        Return If(TryParse(text, chord), chord.Text, Nothing)
    End Function

    Public Shared Function Parse(text As String) As KeyChord
        Dim chord As KeyChord = Nothing
        If Not TryParse(text, chord) Then Throw New FormatException("Not a chord: " & text)
        Return chord
    End Function

    ' True for a letter, a digit or a punctuation trigger - a key that types when Shift is the only modifier.
    Public ReadOnly Property TypesText As Boolean
        Get
            If Trigger.Length = 1 Then Return True
            Select Case Trigger
                Case "Space", "Period", "Comma", "Equal", "Minus", "BracketLeft", "BracketRight", "Backslash", "Backquote"
                    Return True
            End Select
            Return False
        End Get
    End Property
End Class

' Which chords Commander refuses to give an action, with the reason (INPUT-CHORD rule 6). Commander's
' window hands every key to a focused text field (the command line, the path line, every dialog field)
' and fires none of its own chords there, and the panel's type-ahead line is a state of the list with no
' caret, selection or clipboard, so the editing chords of rule 6 (Ctrl+C .., Shift+letter) never meet
' typed text (INPUT-CHORD item M) and may carry file actions in the list. What stays refused: the keys
' Windows keeps, the keys that are the same in every scheme, and a Ctrl+Alt chord that types a
' character on an installed keyboard layout.
Public Module ChordRules

    ' The keys that are the same in every scheme (F1 help, F10 the menu, Shift+F10 the right-click menu,
    ' Alt+F4 close) - Windows keys always win.
    Public ReadOnly FixedChords As String() = {"F1", "F10", "Shift+F10", "Alt+F4"}

    ' Test seam: answers "does this Ctrl+Alt chord type a character on an installed layout?".
    Public Property TypesOnLayouts As Func(Of KeyChord, Boolean) = AddressOf CtrlAltTypes

    ' The text key of the reason a chord is refused, or Nothing when it may be bound.
    Public Function Refusal(chord As KeyChord) As String
        If chord Is Nothing Then Return "refuse.inert"
        Dim t = chord.Text
        If t = "Alt+F4" OrElse t = "Alt+Space" Then Return "refuse.windows"
        If FixedChords.Contains(t) Then Return "refuse.fixed"
        If (chord.Modifiers And (ModifierKeys.Control Or ModifierKeys.Alt)) = (ModifierKeys.Control Or ModifierKeys.Alt) AndAlso
           (chord.Modifiers And ModifierKeys.Windows) = 0 AndAlso TypesOnLayouts.Invoke(chord) Then
            Return "refuse.altgr"
        End If
        Return Nothing
    End Function

    ' A key the panels and the command line need for typing and editing text: a character or editing
    ' key without Ctrl or Alt, and the editing chords Ctrl+A/C/V/X/Y/Z, Ctrl+Insert, Shift+Insert and
    ' Shift+Delete. Shift with a letter, a digit or punctuation is not one: it runs in a panel whose
    ' filter is empty (the Total Commander scheme) and types everywhere else (FILEDO-0437).
    Public Function StealsTyping(chord As KeyChord) As Boolean
        Dim k = chord.TriggerKey
        If chord.Modifiers = ModifierKeys.None Then
            Return chord.TypesText OrElse (k >= Key.NumPad0 AndAlso k <= Key.Divide) OrElse
                   k = Key.Back OrElse k = Key.Enter OrElse k = Key.Tab OrElse k = Key.Delete
        End If
        If chord.Modifiers = ModifierKeys.Shift Then
            Return chord.Trigger = "Space" OrElse k = Key.Back OrElse k = Key.Enter OrElse k = Key.Tab OrElse
                   k = Key.Delete OrElse k = Key.Insert
        End If
        If chord.Modifiers <> ModifierKeys.Control Then Return False
        Return k = Key.A OrElse k = Key.C OrElse k = Key.V OrElse k = Key.X OrElse k = Key.Y OrElse k = Key.Z OrElse k = Key.Insert
    End Function

    ' Why the owner cannot give a key of their own to anything (an action on the Keys page, a bar
    ' button), or Nothing. Commander's own editing keys in the list are not the owner's keys.
    Public Function UserRefusal(chord As KeyChord) As String
        Dim reason = Refusal(chord)
        If reason IsNot Nothing Then Return reason
        Return If(StealsTyping(chord), "refuse.typing", Nothing)
    End Function

    ' Asks every installed keyboard layout, not only the active one (rule 6), whether Ctrl+Alt (+Shift)
    ' and the key make a character.
    Private Function CtrlAltTypes(chord As KeyChord) As Boolean
        Try
            Dim vk = CUInt(KeyInterop.VirtualKeyFromKey(chord.TriggerKey))
            Dim count = GetKeyboardLayoutList(0, Nothing)
            If count <= 0 Then Return False
            Dim layouts(count - 1) As IntPtr
            count = GetKeyboardLayoutList(count, layouts)
            Dim state(255) As Byte
            state(&H11) = &H80
            state(&H12) = &H80
            If (chord.Modifiers And ModifierKeys.Shift) <> 0 Then state(&H10) = &H80
            For i = 0 To count - 1
                Dim scan = MapVirtualKeyEx(vk, 0, layouts(i))
                Dim buffer As New StringBuilder(8)
                Dim rc = ToUnicodeEx(vk, scan, state, buffer, buffer.Capacity, 4, layouts(i))
                If rc < 0 Then
                    ' A dead key: clear it from the layout's state, and it still types.
                    ToUnicodeEx(vk, scan, state, buffer, buffer.Capacity, 4, layouts(i))
                    Return True
                End If
                If rc > 0 AndAlso Not Char.IsControl(buffer(0)) Then Return True
            Next
        Catch
            ' A layout that cannot be asked refuses nothing; the chord is still matched exactly.
        End Try
        Return False
    End Function

    <DllImport("user32.dll")>
    Private Function GetKeyboardLayoutList(count As Integer, <Out> list As IntPtr()) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function MapVirtualKeyEx(code As UInteger, mapType As UInteger, layout As IntPtr) As UInteger
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function ToUnicodeEx(vk As UInteger, scan As UInteger, state As Byte(), <Out> buffer As StringBuilder,
                                 size As Integer, flags As UInteger, layout As IntPtr) As Integer
    End Function
End Module
