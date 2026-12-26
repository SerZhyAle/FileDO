Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks
Imports System.Windows.Automation

' The Sort to bar and the sorting mode (FILEDO-0698): FMS_Win's ten destinations, a digit moves the
' selection there, Shift and a digit copies it. FMS_Win's settings are read, never written; every
' operation is a FileDO job that keeps what the destination already holds.
Partial Public Class CommanderWindow

    Friend NotInheritable Class SortSlot
        Public Property Digit As Integer
        Public Property Folder As String = ""
        Public Property Available As Boolean
    End Class

    ' Test seam: reads one FMS_Win setting ("MoveOn1".."MoveOn9", "MoveOn0").
    Friend Property ReadSortSetting As Func(Of String, String) = AddressOf ReadFmsWinSetting

    Friend Property SortMode As Boolean
    Friend ReadOnly Property SortSlots As New List(Of SortSlot)()
    Friend Property SortBarPanel As WrapPanel

    ' Where FMS_Win keeps its destinations: VB's per-user settings, SZA\FastMediaSorter. Read only.
    Private Shared Function ReadFmsWinSetting(name As String) As String
        Return Microsoft.VisualBasic.Interaction.GetSetting("SZA", "FastMediaSorter", name, "")
    End Function

    Private Function BuildSortBar() As WrapPanel
        SortBarPanel = New WrapPanel() With {.Background = SortBarBackground()}
        AutomationProperties.SetName(SortBarPanel, CommanderText.T("sortto.bar", LanguageCode))
        AddHandler SortBarPanel.MouseLeftButtonUp, Sub() EnterSortMode()
        RefreshSortBar()
        Return SortBarPanel
    End Function

    ' Reads the ten destinations again (FMS_Win rewrites them while it runs). The folders are looked at
    ' off the window's thread: an unreachable share must not hold the window.
    Friend Sub RefreshSortBar()
        ' A folder that did not change keeps its marker until it is checked again.
        Dim missing = SortSlots.Where(Function(s) Not s.Available AndAlso s.Folder.Length > 0).Select(Function(s) s.Folder).ToHashSet()
        SortSlots.Clear()
        For Each digit In {1, 2, 3, 4, 5, 6, 7, 8, 9, 0}
            Dim folder = ""
            Try
                folder = If(ReadSortSetting.Invoke("MoveOn" & digit.ToString(Globalization.CultureInfo.InvariantCulture)), "").Trim()
            Catch
                ' Unreadable settings leave the slot empty.
            End Try
            SortSlots.Add(New SortSlot() With {.Digit = digit, .Folder = folder, .Available = folder.Length > 0 AndAlso Not missing.Contains(folder)})
        Next
        DrawSortBar()
        Dim slots = SortSlots.Where(Function(s) s.Folder.Length > 0).ToList()
        If ProgramsInline Then
            For Each s In slots
                s.Available = IsSortTarget(s.Folder)
            Next
            DrawSortBar()
        Else
            Task.Run(Function() slots.Select(Function(s) IsSortTarget(s.Folder)).ToList()).ContinueWith(
                Sub(t)
                    If t.IsFaulted Then Return
                    Dispatcher.BeginInvoke(Sub()
                                               For i = 0 To slots.Count - 1
                                                   slots(i).Available = t.Result(i)
                                               Next
                                               DrawSortBar()
                                           End Sub)
                End Sub)
        End If
    End Sub

    Private Shared Function IsSortTarget(folder As String) As Boolean
        Return Path.IsPathFullyQualified(folder) AndAlso Directory.Exists(folder)
    End Function

    ' The strip takes the panel scheme's header colour, as the bars around it do (FILEDO-0939).
    Private Function SortBarBackground() As Brush
        Return If(_look IsNot Nothing, _look.Brush("header.surface"), Role("SurfaceSunken"))
    End Function

    Private Sub DrawSortBar()
        If SortBarPanel Is Nothing Then Return
        SortBarPanel.Background = SortBarBackground()
        SortBarPanel.Children.Clear()
        SortBarPanel.Children.Add(New TextBlock() With {
            .Text = CommanderText.T(If(SortMode, "sortto.active", "sortto.bar"), LanguageCode),
            .Margin = New Thickness(6, 2, 6, 2), .VerticalAlignment = VerticalAlignment.Center,
            .FontWeight = If(SortMode, FontWeights.Bold, FontWeights.Normal),
            .Foreground = If(_look IsNot Nothing, _look.Brush("header.text"), Role("TextPrimary"))})
        For Each entry In SortSlots
            Dim digit = entry.Digit.ToString(Globalization.CultureInfo.InvariantCulture)
            Dim name = If(entry.Folder.Length = 0, CommanderText.T("sortto.empty", LanguageCode),
                          Path.GetFileName(Path.TrimEndingDirectorySeparator(entry.Folder)))
            If name.Length = 0 Then name = entry.Folder
            If entry.Folder.Length > 0 AndAlso Not entry.Available Then name &= " (" & CommanderText.T("sortto.missing", LanguageCode) & ")"
            Dim button As New Button() With {
                .Content = New TextBlock() With {.Text = digit & "  " & name},
                .Margin = New Thickness(1), .Padding = New Thickness(6, 0, 6, 0), .Focusable = False,
                .Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("Control")),
                .BorderBrush = If(_look IsNot Nothing, _look.Brush("frame"), Role("Border")),
                .Foreground = If(_look IsNot Nothing, _look.Brush("keybar.text"), Role(If(entry.Available, "TextPrimary", "TextMuted"))),
                .ToolTip = If(entry.Folder.Length = 0, Nothing, entry.Folder)}
            AutomationProperties.SetName(button, digit & " " & name)
            ' A click on the bar only turns the mode on; files move by digit.
            AddHandler button.Click, Sub() EnterSortMode()
            SortBarPanel.Children.Add(button)
        Next
    End Sub

    Friend Sub EnterSortMode()
        _filterArmed = False
        ActiveHost.View.JumpText = ""
        SortMode = True
        RefreshSortBar()
    End Sub

    Friend Sub LeaveSortMode()
        SortMode = False
        DrawSortBar()
    End Sub

    ' The mode's own keys: Esc and the digits, top row and number pad.
    Private Function SortModeKey(key As Key, modifiers As ModifierKeys) As Boolean
        If Not SortMode Then Return False
        If key = Key.Escape AndAlso modifiers = ModifierKeys.None Then
            LeaveSortMode()
            Return True
        End If
        If modifiers <> ModifierKeys.None AndAlso modifiers <> ModifierKeys.Shift Then Return False
        Dim digit As Integer
        If key >= Key.D0 AndAlso key <= Key.D9 Then
            digit = key - Key.D0
        ElseIf key >= Key.NumPad0 AndAlso key <= Key.NumPad9 Then
            digit = key - Key.NumPad0
        Else
            Return False
        End If
        SortTo(digit, modifiers = ModifierKeys.Shift)
        Return True
    End Function

    Friend Sub SortTo(digit As Integer, copy As Boolean)
        Dim c = CurrentContext()
        Dim host = c.Host
        Dim sources = c.Paths
        Dim entry = SortSlots.FirstOrDefault(Function(s) s.Digit = digit)
        If sources.Count = 0 OrElse entry Is Nothing Then Return
        If entry.Folder.Length = 0 Then
            ShowNote(host, TF("sortto.slotEmpty", digit))
            Return
        End If
        entry.Available = IsSortTarget(entry.Folder)
        DrawSortBar()
        If Not entry.Available Then
            ShowNote(host, TF("sortto.slotMissing", digit, entry.Folder))
            Return
        End If
        ' Rows that are not files on disk (inside an archive, on a device) are not sorted.
        If Not sources.All(Function(s) File.Exists(s) OrElse Directory.Exists(s)) Then
            ShowNote(host, TT("sortto.notFiles"))
            Return
        End If
        Dim destination = entry.Folder
        If sources.Any(Function(s) SamePath(Path.GetDirectoryName(Path.TrimEndingDirectorySeparator(s)), destination)) Then
            ShowNote(host, TT("run.sameFolder"))
            Return
        End If
        Dim chosen = New HashSet(Of String)(sources, StringComparer.OrdinalIgnoreCase)
        Dim folder = c.Folder
        Dim pathOf As Func(Of PanelItem, String) =
            Function(i) If(Not String.IsNullOrEmpty(i.FullPath), i.FullPath, Path.Combine(If(folder, ""), i.Name))
        ' The next file: the first row after the cursor that is not being sorted.
        Dim list = host.View.List
        Dim nextPath = list.Items.Skip(list.CursorIndex + 1).Where(Function(i) Not i.IsParent).Select(pathOf).
                            FirstOrDefault(Function(p) Not chosen.Contains(p))
        Dim clashes As New List(Of String)()
        Dim build = Function() As RunPlan
                        Dim plan = If(copy, RunPlanner.Copy(sources, destination), RunPlanner.Move(sources, destination))
                        plan.KeepExisting = True
                        ' The steps also run without the job host: they keep existing entries too.
                        For i = 0 To plan.Steps.Count - 1
                            If plan.Steps(i)(0) = "copy" Then plan.Steps(i) = plan.Steps(i).Concat({"--on-conflict", "keep"}).ToArray()
                        Next
                        clashes.AddRange(plan.Clashes)
                        Return plan
                    End Function
        StartJob(build, New JobChoice() With {.Place = JobPlace.Start, .Way = SavedWay()},
                 onStarted:=Sub()
                                If clashes.Count > 0 Then
                                    ShowNote(host, TF("sortto.clash", String.Join(", ", clashes.Take(5).Select(Function(p) Path.GetFileName(p)))))
                                End If
                                If copy Then Return
                                list.SetMarks(Function(i) chosen.Contains(pathOf(i)), False)
                                If Not Store.SharedPart.GetFlag(SettingsPageSortTo.KeyNextFile, True) Then Return
                                For i = 0 To list.Items.Count - 1
                                    If nextPath IsNot Nothing AndAlso Not list.Items(i).IsParent AndAlso
                                       String.Equals(pathOf(list.Items(i)), nextPath, StringComparison.OrdinalIgnoreCase) Then
                                        list.MoveCursor(i)
                                        Exit For
                                    End If
                                Next
                            End Sub)
    End Sub
End Class
