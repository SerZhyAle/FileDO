Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.RegularExpressions
Imports System.Windows.Automation

' "Split file" and "Combine parts" (FILEDO-1073). Commander only asks for the part size and the folder; the
' work, the checks and the refusals are FileDO's "split" and "combine", run as background jobs.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachSplitActions()
        Attach("tool.split", Sub(c) SplitFile(c))
        Attach("tool.combine", Sub(c) CombineParts(c))
        Actions.Find("tool.split").MaxItems = 1
        Actions.Find("tool.combine").MaxItems = 1
        Actions.Find("tool.combine").FileKinds = SplitCommands.FirstPartKinds
    End Sub

    ' The other panel's folder when files can be written there; Nothing otherwise.
    Private Function WritableOtherFolder() As String
        Dim other = If(OtherHost.View.Folder, "")
        If Places.IsInsideArchive(other) OrElse SecretPlace.IsInside(other) OrElse Not Directory.Exists(other) Then Return Nothing
        Return other
    End Function

    Private Sub SplitFile(c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim source = c.Paths(0)
        Dim other = WritableOtherFolder()
        Dim w = SplitWindow("tool.split")
        Dim stack = SplitStack(w, Path.GetFileName(source))

        stack.Children.Add(New TextBlock() With {.Text = TT("split.size")})
        Dim size As New ComboBox() With {.Margin = New Thickness(0, 2, 0, 4)}
        For Each label In {TT("split.fat32"), TT("split.dvd"), "2 GB", "100 MB", TT("split.custom")}
            size.Items.Add(label)
        Next
        size.SelectedIndex = 0
        AutomationProperties.SetName(size, TT("split.size"))
        stack.Children.Add(size)
        Dim custom As New TextBox() With {.Text = "700 MB", .IsEnabled = False, .Margin = New Thickness(0, 0, 0, 8)}
        AutomationProperties.SetName(custom, TT("split.custom"))
        stack.Children.Add(custom)
        AddHandler size.SelectionChanged, Sub() custom.IsEnabled = size.SelectedIndex = SplitCommands.Presets.Length

        Dim inOther = SplitDestination(stack, other)
        Dim checksum As New CheckBox() With {.Content = TT("split.checksum"), .IsChecked = True,
                                             .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 8, 0, 0)}
        stack.Children.Add(checksum)
        If Not SplitConfirmed(w, stack, "split.start") Then Return

        Dim chosen = If(size.SelectedIndex >= 0 AndAlso size.SelectedIndex < SplitCommands.Presets.Length,
                        SplitCommands.Presets(size.SelectedIndex), SplitCommands.CustomSize(custom.Text))
        If chosen Is Nothing Then
            ShowNote(If(c.Host, ActiveHost), TT("split.badSize"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim dest = If(inOther.IsChecked.GetValueOrDefault(), other, Path.GetDirectoryName(source))
        ToolJob(c, SplitCommands.Split(source, dest, chosen, checksum.IsChecked.GetValueOrDefault()))
    End Sub

    Private Sub CombineParts(c As ActionContext)
        If c.Paths.Count <> 1 Then Return
        Dim first = c.Paths(0)
        Dim other = WritableOtherFolder()
        Dim w = SplitWindow("tool.combine")
        Dim stack = SplitStack(w, Path.GetFileName(first))
        Dim inOther = SplitDestination(stack, other)
        If Not SplitConfirmed(w, stack, "split.join") Then Return
        ToolJob(c, SplitCommands.Combine(first, If(inOther.IsChecked.GetValueOrDefault(), other, Path.GetDirectoryName(first))))
    End Sub

    Private Function SplitWindow(actionId As String) As Window
        Dim w = MakeWindow(Actions.Find(actionId).Name(LanguageCode), AddressOf Role)
        w.Owner = Me
        w.FontFamily = FontFamily
        ChecksumHelpKey(w)
        Return w
    End Function

    Private Function SplitStack(w As Window, name As String) As StackPanel
        Dim stack As New StackPanel() With {.Margin = New Thickness(12), .MinWidth = 380}
        stack.Children.Add(New TextBlock() With {.Text = name, .Margin = New Thickness(0, 0, 0, 8),
                                                 .MaxWidth = 520, .TextWrapping = TextWrapping.Wrap})
        w.Content = stack
        Return stack
    End Function

    ' Where to write: the other panel when it takes files, else beside the source. Returns the "other panel" button.
    Private Function SplitDestination(stack As StackPanel, other As String) As RadioButton
        Dim inOther As New RadioButton() With {.Content = TT("sum.other"), .GroupName = "place", .IsEnabled = other IsNot Nothing,
                                               .IsChecked = other IsNot Nothing, .Foreground = Role("TextPrimary"),
                                               .Margin = New Thickness(0, 2, 0, 2)}
        Dim beside As New RadioButton() With {.Content = TT("split.beside"), .GroupName = "place", .IsChecked = other Is Nothing,
                                              .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 2)}
        stack.Children.Add(inOther)
        stack.Children.Add(beside)
        Return inOther
    End Function

    Private Function SplitConfirmed(w As Window, stack As StackPanel, okKey As String) As Boolean
        Dim ok = MakeButton(TT(okKey), AddressOf Role)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", LanguageCode), AddressOf Role)
        ok.IsDefault = True
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        stack.Children.Add(ButtonRow(ok, cancel))
        Return w.ShowDialog().GetValueOrDefault()
    End Function
End Class

' The pure part of the split workflows.
Public Module SplitCommands

    ' FileDO's --size values, in the order of the dialog's list; "custom" follows them.
    Public ReadOnly Presets As String() = {"fat32", "dvd", "2GB", "100MB"}

    ' A first part, or the checksum list split wrote.
    Public ReadOnly FirstPartKinds As String() = {"001", "sha256"}

    ' "700 mb" as "700MB"; Nothing when it is not a size FileDO takes.
    Public Function CustomSize(text As String) As String
        Dim s = If(text, "").Replace(" ", "").ToUpperInvariant()
        Return If(Regex.IsMatch(s, "\A[1-9][0-9]{0,11}(KB|MB|GB)\z"), s, Nothing)
    End Function

    Public Function Split(source As String, folder As String, size As String, checksum As Boolean) As List(Of String)
        Dim command As New List(Of String) From {"split", source, folder, "--size", size}
        If Not checksum Then command.Add("--no-checksum")
        Return command
    End Function

    Public Function Combine(firstPart As String, folder As String) As List(Of String)
        Return New List(Of String) From {"combine", firstPart, folder}
    End Function
End Module
