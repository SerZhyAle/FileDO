Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Windows.Controls.Primitives
Imports System.Windows.Threading

' The clipboard in the corner (FILEDO-0978): the mark of the files that wait after Copy or Cut, the call
' of CyrFlip's clipboard history, and CyrFlip's quick notes and symbols. Commander never reads a copied
' text - it looks only whether files are there, and keeps no history of its own.
Partial Public NotInheritable Class CommanderWindow

    Friend NotInheritable Class ClipFiles
        Public Property Files As List(Of String) = New List(Of String)()
        Public Property Cut As Boolean
    End Class

    Private Const ClipListShown As Integer = 30
    Private Const HistoryShowId As String = "prog.cyrflip.history"
    Private Const HistoryPauseVerb As String = "clipboard-history pause"

    <DllImport("user32.dll")>
    Private Shared Function GetClipboardSequenceNumber() As UInteger
    End Function

    Private _clip As ClipFiles
    Private _clipSeqSeen As UInteger?
    Private ReadOnly _clipCache As New BoundedClipCache(Of ClipFiles)()
    ' A cut pasted by Commander: the mark goes once none of the files is where it was.
    Private _clipPasted As Boolean
    ' CyrFlip has no command that tells it; known only from the answer to our own pause command.
    Private _historyPaused As Boolean?

    ' Test seams.
    Friend ClipSequence As Func(Of UInteger) = Function() GetClipboardSequenceNumber()
    ' Nothing: no files wait. Throws while another program holds the clipboard.
    Friend ClipReader As Func(Of ClipFiles) = AddressOf ReadClipboardFiles
    ' CLIPBOARD-GUARD item N: abandon a silent clipboard owner after 5 s without blocking the window thread.
    Friend ClipReadBound As TimeSpan = ExchangeClipboard.RenderBound
    Friend Property CyrFlipStartDelay As TimeSpan = TimeSpan.FromSeconds(3)

    Private Shared Function ReadClipboardFiles() As ClipFiles
        Dim data = Clipboard.GetDataObject()
        If data Is Nothing Then Return Nothing
        ' Content a program marked as private gets no mark.
        If data.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing") OrElse
           data.GetDataPresent("Clipboard Viewer Ignore") Then Return Nothing
        If data.GetDataPresent("CanIncludeInClipboardHistory") Then
            Dim allowed = TryCast(data.GetData("CanIncludeInClipboardHistory"), MemoryStream)
            If allowed IsNot Nothing AndAlso allowed.ReadByte() = 0 Then Return Nothing
        End If
        If Not data.GetDataPresent(DataFormats.FileDrop) Then Return Nothing
        Dim files = TryCast(data.GetData(DataFormats.FileDrop), String())
        If files Is Nothing OrElse files.Length = 0 Then Return Nothing
        Dim cut = False
        Dim effect = TryCast(data.GetData("Preferred DropEffect"), MemoryStream)
        If effect IsNot Nothing Then
            Dim value = effect.ReadByte()
            cut = value >= 0 AndAlso (value And 2) <> 0 AndAlso (value And 1) = 0
        End If
        Return New ClipFiles With {.Files = files.ToList(), .Cut = cut}
    End Function

    Private Sub NotifyClipChanged()
        If Dispatcher.HasShutdownStarted OrElse Dispatcher.HasShutdownFinished Then Return
        Try
            Dispatcher.BeginInvoke(Sub() UpdateCornerMarks(), DispatcherPriority.Background)
        Catch ex As InvalidOperationException
        End Try
    End Sub

    Friend Function WaitingFiles() As ClipFiles
        Dim sequence = ClipSequence.Invoke()
        If Not _clipSeqSeen.HasValue OrElse _clipSeqSeen.Value <> sequence Then
            _clipSeqSeen = sequence
            _clipPasted = False
        End If
        _clip = _clipCache.Read(sequence, ClipReader, ClipReadBound, AddressOf NotifyClipChanged)
        If _clip IsNot Nothing AndAlso _clip.Cut AndAlso _clipPasted AndAlso
           Not _clip.Files.Any(Function(f) File.Exists(f) OrElse Directory.Exists(f)) Then
            _clip = Nothing
        End If
        Return _clip
    End Function

    Private Function ClipMarkText() As (Text As String, Tip As String)
        Dim waiting = WaitingFiles()
        If waiting Is Nothing Then Return Nothing
        Dim parents = waiting.Files.Select(Function(f) If(Path.GetDirectoryName(f), f)).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
        Dim from = TT("corner.clip.several")
        If parents.Count = 1 Then
            Dim name = Path.GetFileName(parents(0))
            from = If(String.IsNullOrEmpty(name), parents(0), name)
        End If
        Dim sign = ChrW(If(waiting.Cut, &H2702, &H29C9)).ToString()
        Return (sign & " " & waiting.Files.Count.ToString(),
                TF(If(waiting.Cut, "corner.clip.tip.cut", "corner.clip.tip.copy"), waiting.Files.Count, from))
    End Function

    Friend ReadOnly Property ClipboardHistoryOffered As Boolean
        Get
            Dim owner = FoundProgramByKey("cyrflip")
            Return owner IsNot Nothing AndAlso owner.Installed AndAlso IsProgramShown("cyrflip") AndAlso owner.Offers(HistoryShowId)
        End Get
    End Property

    Private Function HistoryMarkText() As (Text As String, Tip As String)
        If Not ClipboardHistoryOffered Then Return Nothing
        Return (ChrW(&H2398).ToString(), TT("corner.history.tip"))
    End Function

    ' ---- the menus -----------------------------------------------------------------------------------

    Friend Sub FillClipLines(menu As ContextMenu)
        Dim waiting = WaitingFiles()
        If waiting IsNot Nothing Then
            AddCornerLine(menu, "corner.clip.paste", Sub() RunAction(Actions.Find("clip.paste")))
            Dim list As New MenuItem() With {.Header = CommanderText.T("corner.clip.list", LanguageCode).Replace("_", "__")}
            For Each entry In waiting.Files.Take(ClipListShown)
                list.Items.Add(New MenuItem() With {.Header = entry.Replace("_", "__"), .IsEnabled = False})
            Next
            If waiting.Files.Count > ClipListShown Then
                list.Items.Add(New MenuItem() With {.Header = TF("corner.clip.more", waiting.Files.Count - ClipListShown), .IsEnabled = False})
            End If
            menu.Items.Add(list)
            AddCornerLine(menu, "corner.clip.empty", Sub()
                                                         Try
                                                             Clipboard.Clear()
                                                         Catch
                                                             ShowNote(ActiveHost, TT("corner.clip.busy"))
                                                         End Try
                                                         UpdateCornerMarks()
                                                     End Sub)
        End If
        AddDeviceClipboardLines(menu)
    End Sub

    Friend Sub FillHistoryLines(menu As ContextMenu)
        Dim owner = FoundProgramByKey("cyrflip")
        If owner IsNot Nothing AndAlso owner.Probe.Verbs.Contains(HistoryPauseVerb) Then
            If _historyPaused.HasValue Then
                Dim paused = _historyPaused.Value
                Dim mi As New MenuItem() With {.Header = CommanderText.T("corner.history.pause", LanguageCode).Replace("_", "__"),
                                               .IsChecked = paused}
                AddHandler mi.Click, Sub() PauseHistory(Not paused)
                menu.Items.Add(mi)
            Else
                AddCornerLine(menu, "corner.history.pause", Sub() PauseHistory(True))
                AddCornerLine(menu, "corner.history.resume", Sub() PauseHistory(False))
            End If
        End If
        AddDeviceClipboardLines(menu)
    End Sub

    Private Sub AddDeviceClipboardLines(menu As ContextMenu)
        If CurrentState() <> ExchangeState.SignedIn Then Return
        For Each entry In ClipboardActions()
            Dim run = entry.Item2
            Dim mi As New MenuItem() With {.Header = entry.Item1.Replace("_", "__")}
            AddHandler mi.Click, Sub() run()
            menu.Items.Add(mi)
        Next
    End Sub

    ' A left click on the files mark: the short menu, so nothing is pasted by accident.
    Private Sub ShowClipMenu()
        Dim menu As New ContextMenu()
        FillClipLines(menu)
        If menu.Items.Count = 0 Then Return
        Dim target = CornerButtons().FirstOrDefault(Function(b) CornerSet.MarkId(TryCast(b.Tag, BarItem)) = CornerSet.ClipMark)
        menu.PlacementTarget = If(target, _cornerMore)
        menu.Placement = PlacementMode.Top
        menu.IsOpen = True
    End Sub

    ' ---- CyrFlip --------------------------------------------------------------------------------------

    Friend Sub ShowClipboardHistory()
        Dim action = Actions.Find(HistoryShowId)
        If action IsNot Nothing AndAlso action.CanRun Then RunAction(action)
    End Sub

    Private Sub PauseHistory(paused As Boolean)
        Dim owner = FoundProgramByKey("cyrflip")
        If owner Is Nothing Then Return
        CallCyrFlip(owner, HistoryPauseVerb,
                    New List(Of String) From {"clipboard-history", "pause", "--paused", If(paused, "true", "false")},
                    "clipboard", "corner.history.off", Sub() _historyPaused = paused)
    End Sub

    ' One safe CyrFlip command. A stopped CyrFlip is started and asked once more; a module switched off is
    ' named and its settings page opened. Commander never turns a switch on itself.
    Friend Sub CallCyrFlip(owner As FoundProgram, verb As String, args As List(Of String), page As String,
                           offKey As String, Optional done As Action = Nothing, Optional started As Boolean = False)
        Dim exe = owner.ExeForVerb(verb)
        If String.IsNullOrEmpty(exe) Then Return
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains(verb)
        Dim passResult = owner.Probe.ResultVerbs.Contains(verb)
        RunProgramWork(
            Function() CallProgramVerb(owner, verb, exe, args, passJson, passResult, ""),
            Sub(reply)
                If reply.Ok Then
                    done?.Invoke()
                ElseIf reply.Reason = "not-running" AndAlso Not started Then
                    StartCyrFlip(owner)
                    AfterCyrFlipStart(Sub() CallCyrFlip(owner, verb, args, page, offKey, done, True))
                ElseIf reply.Reason = "module-off" Then
                    ShowNote(ActiveHost, TT(offKey))
                    StartCyrFlip(owner, "show", "--page", page)
                Else
                    HandleProgramFailure(owner, reply)
                End If
            End Sub)
    End Sub

    Private Sub AfterCyrFlipStart(again As Action)
        If ProgramsInline Then
            again()
            Return
        End If
        Dim wait As New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = CyrFlipStartDelay}
        AddHandler wait.Tick, Sub()
                                  wait.Stop()
                                  again()
                              End Sub
        wait.Start()
    End Sub

End Class
