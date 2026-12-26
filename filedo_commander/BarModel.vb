Option Strict On
Option Explicit On
Option Infer On

' Bars and user commands (FILEDO-0429). A bar is an ordered list of buttons, separators and sub-bars.
' A button names one thing to run, with its caption, icon and key, and may carry a second and a third
' run for Shift-click and Ctrl-click. A user command is a named program with its parameters. The files
' that keep them are BarFiles.vb; drawing them, editing them and running them are later phases.

' Where a bar stands: the bar under the menu, one of the five category bars (Alt+1..Alt+5) that take
' its place, or the slim bar between the panels.
Public Enum BarPlace
    Top
    Category
    Center
End Enum

' What a button runs, and what its target names.
Public Enum ButtonKind
    Action          ' target: an action id of the action model
    FileDo          ' target: a FileDO command id
    Chain           ' target: a saved FileDO chain file
    ProgramFunction ' target: "<program key>:<verb>" of one of the owner's programs
    UserCommand     ' target: a user command id
    Folder          ' target: a folder
    Program         ' target: a program or a script
End Enum

Public Enum ButtonRunMode
    Start
    Background
    Queue
End Enum

' One thing to run and how.
Public NotInheritable Class ButtonRun
    Public Property Kind As ButtonKind
    Public Property Target As String = ""
    Public Property Parameters As String = ""
    Public Property WorkingFolder As String = ""
    Public Property RunMode As ButtonRunMode = ButtonRunMode.Start
    ' The queue's name, for RunMode Queue; empty = the default queue.
    Public Property Queue As String = ""
    Public Property RunAsAdmin As Boolean
End Class

Public Enum BarItemType
    Button
    Separator
    SubBar
End Enum

Public NotInheritable Class BarItem
    Public Property Type As BarItemType
    ' The owner's own caption; empty = the text of TextKey, else the name of what the button runs.
    Public Property Caption As String = ""
    Public Property TextKey As String = ""
    ' A glyph name or an icon file; empty = the icon of what the button runs.
    Public Property Icon As String = ""
    ' The key as stored, in the portfolio's chord notation.
    Public Property Key As String = ""
    Public Property Run As ButtonRun
    Public Property ShiftClick As ButtonRun
    Public Property CtrlClick As ButtonRun
    ' The content of a sub-bar.
    Public ReadOnly Property Items As New List(Of BarItem)()

    Public Shared Function Separator() As BarItem
        Return New BarItem() With {.Type = BarItemType.Separator}
    End Function

    Public Shared Function Button(kind As ButtonKind, target As String, Optional textKey As String = "",
                                  Optional caption As String = "", Optional parameters As String = "") As BarItem
        Return New BarItem() With {.Type = BarItemType.Button, .TextKey = textKey, .Caption = caption,
                                   .Run = New ButtonRun() With {.Kind = kind, .Target = target, .Parameters = parameters}}
    End Function

    ' The key this item answers to, or Nothing: a text outside the notation, or a chord Commander
    ' refuses to give away, stays in the file and does nothing.
    Public ReadOnly Property Chord As KeyChord
        Get
            Dim parsed As KeyChord = Nothing
            If Not KeyChord.TryParse(Key, parsed) Then Return Nothing
            Return If(ChordRules.Refusal(parsed) Is Nothing, parsed, Nothing)
        End Get
    End Property

    Public Function DisplayName(Optional lang As String = Nothing) As String
        If Caption.Length > 0 Then Return Caption
        If TextKey.Length > 0 Then Return CommanderText.T(TextKey, lang)
        If Run Is Nothing Then Return ""
        Return If(Run.Kind = ButtonKind.Action, ActionTexts.ActionName(Run.Target, lang), Run.Target)
    End Function
End Class

Public NotInheritable Class CommandBar
    ' The file's name without ".json"; the bar's identity.
    Public Property FileName As String = ""
    Public Property Place As BarPlace = BarPlace.Category
    ' 1..5 for a category bar, else 0.
    Public Property Slot As Integer
    Public Property Caption As String = ""
    Public Property TextKey As String = ""
    Public ReadOnly Property Items As New List(Of BarItem)()

    Public Function DisplayName(Optional lang As String = Nothing) As String
        If Caption.Length > 0 Then Return Caption
        Return If(TextKey.Length > 0, CommanderText.T(TextKey, lang), FileName)
    End Function

    ' The items to show: an action button shows only when its action is available (a program that is
    ' not installed, or a function that has not shipped, shows nowhere); a sub-bar with nothing left
    ' goes too, and no separator stands first, last or twice.
    Public Shared Function Visible(items As IEnumerable(Of BarItem), available As Func(Of String, Boolean)) As List(Of BarItem)
        Dim shown As New List(Of BarItem)()
        For Each item In items
            Select Case item.Type
                Case BarItemType.Separator
                    If shown.Count > 0 AndAlso shown(shown.Count - 1).Type <> BarItemType.Separator Then shown.Add(item)
                Case BarItemType.SubBar
                    If item.Items.Count = 0 OrElse Visible(item.Items, available).Count > 0 Then shown.Add(item)
                Case Else
                    If item.Run.Kind = ButtonKind.Action Then
                        If available.Invoke(item.Run.Target) Then shown.Add(item)
                    ElseIf item.Run.Kind = ButtonKind.ProgramFunction Then
                        Dim actId = CommanderWindow.ProgramFunctionAction(item.Run.Target)
                        If actId.Length = 0 OrElse available.Invoke(actId) Then shown.Add(item)
                    Else
                        shown.Add(item)
                    End If
            End Select
        Next
        If shown.Count > 0 AndAlso shown(shown.Count - 1).Type = BarItemType.Separator Then shown.RemoveAt(shown.Count - 1)
        Return shown
    End Function
End Class

Public NotInheritable Class UserCommand
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Program As String = ""
    Public Property Parameters As String = ""
    Public Property WorkingFolder As String = ""
    Public Property RunMode As ButtonRunMode = ButtonRunMode.Start
    Public Property Queue As String = ""
    Public Property RunAsAdmin As Boolean
    ' FILEDO-0432: once per selected file instead of once for all, and the file kinds it fits
    ' (extensions separated by spaces; empty = any item).
    Public Property PerFile As Boolean
    Public Property FileKinds As String = ""

    Public Function DisplayName(Optional lang As String = Nothing) As String
        If Name.Length > 0 Then Return Name
        Dim key = "ucmd." & Id
        Dim text = CommanderText.T(key, lang)
        Return If(text = key, Id, text)
    End Function
End Class

' The files never hold a secret: a parameter line with a literal password is refused.
Public Module BarSecrets

    Private ReadOnly Archivers As String() = {"7z", "7za", "7zg", "rar", "winrar"}

    ' True for FileDO's "p:<password>" (rule of fdsec_redact.go: "p:\.." and "P:.." are paths on a
    ' drive, "pe:", "pf:" and "k:" name where the password is), a --password switch, and the "-p<password>"
    ' of the common archivers.
    Public Function HasPassword(parameters As String, Optional program As String = Nothing) As Boolean
        If String.IsNullOrWhiteSpace(parameters) Then Return False
        Dim archiver = False
        If Not String.IsNullOrWhiteSpace(program) Then
            Dim name = program.Trim().Trim(""""c)
            name = name.Substring(name.LastIndexOfAny({"\"c, "/"c}) + 1)
            If name.EndsWith(".exe", StringComparison.OrdinalIgnoreCase) Then name = name.Substring(0, name.Length - 4)
            archiver = Archivers.Contains(name.ToLowerInvariant())
        End If
        For Each raw In parameters.Split({" "c, ChrW(9), ChrW(10), ChrW(13)}, StringSplitOptions.RemoveEmptyEntries)
            Dim token = raw.Trim(""""c, "'"c)
            If token.StartsWith("p:", StringComparison.Ordinal) AndAlso token.Length > 2 AndAlso
               token(2) <> "\"c AndAlso token(2) <> "/"c Then Return True
            Dim bare = token.TrimStart("-"c, "/"c)
            ' "--password=x", "/passwd:x", "--password x"; not "--password-file".
            Dim switchName = bare.Split("="c, ":"c)(0)
            If bare.Length < token.Length AndAlso (switchName.Equals("password", StringComparison.OrdinalIgnoreCase) OrElse
                                                   switchName.Equals("passwd", StringComparison.OrdinalIgnoreCase)) Then Return True
            If archiver AndAlso token.Length > 2 AndAlso token.StartsWith("-p", StringComparison.Ordinal) Then Return True
        Next
        Return False
    End Function
End Module
