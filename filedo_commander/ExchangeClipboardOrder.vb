Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Threading

' The order in which "Send the clipboard" reads a clipboard (CLIPBOARD-GUARD 0.13: amendment S, items U and V).
' No window and no WPF here, so the contract's vectors/read-order.json runs against exactly this code.

' One value read from this PC's clipboard, or why there is none.
Public NotInheritable Class ClipboardValue
    Public Property Kind As ExchangeKitClipboardKind = ExchangeKitClipboardKind.None
    Public Property Text As String = ""
    Public Property Png As Byte()
    Public Property FilePath As String = ""
    ' The format the value was read from: CF_HDROP, PNG, CF_DIBV5, CF_DIB or CF_UNICODETEXT.
    Public Property Source As String = ""
    ' "" when the value can go; else the text key that says why not.
    Public Property Refusal As String = ""
End Class

' What the send asks a clipboard: this PC's, or a vector's fake one.
Friend Interface IClipboardSource
    ' The clipboard carries the privacy flags (CLIPBOARD-GUARD item 6).
    ReadOnly Property Sensitive As Boolean
    ' Whether CF_HDROP, PNG, CF_DIBV5 or CF_DIB is announced.
    Function Has(format As String) As Boolean
    ' The files of CF_HDROP; Nothing when the list cannot be read or parsed.
    Function FileList() As IList(Of String)
    ' One picture form as PNG bytes; Nothing when it cannot be read or made into a picture.
    Function Picture(format As String) As Byte()
    ' CF_UNICODETEXT; "" when there is none.
    Function Text() As String
End Interface

Partial Public Module ExchangeClipboard

    Private Const MaxDibSide As Integer = 100000

    ' CLIPBOARD-GUARD item N.
    Friend ReadOnly RenderBound As TimeSpan = TimeSpan.FromSeconds(5)

    ' The reader thread's work and quit arrive as thread messages (the WM_APP range; no window is created).
    Private Const MsgRead As Integer = &H401
    Private Const MsgQuit As Integer = &H402
    Private Const PM_NOREMOVE As Integer = 0

    <StructLayout(LayoutKind.Sequential)>
    Private Structure NativePoint
        Public x As Integer
        Public y As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure NativeMessage
        Public hwnd As IntPtr
        Public message As Integer
        Public wParam As IntPtr
        Public lParam As IntPtr
        Public time As Integer
        Public pt As NativePoint
    End Structure

    <DllImport("user32.dll")>
    Private Function PeekMessage(ByRef msg As NativeMessage, hwnd As IntPtr, min As Integer, max As Integer, remove As Integer) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetMessage(ByRef msg As NativeMessage, hwnd As IntPtr, min As Integer, max As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function PostThreadMessage(threadId As UInteger, msg As Integer, wParam As IntPtr, lParam As IntPtr) As Boolean
    End Function

    <DllImport("kernel32.dll")>
    Private Function GetCurrentThreadId() As UInteger
    End Function

    ' The order of CLIPBOARD-GUARD amendment S over what the clipboard holds: exactly one regular file, then a
    ' picture, then text. A file list of more than one, a folder, or nothing of the three is "nothing to send".
    ' sensitive: such a value never leaves the PC.
    Public Function Choose(files As IList(Of String), png As Byte(), text As String, sensitive As Boolean) As ClipboardValue
        If sensitive Then Return New ClipboardValue() With {.Refusal = "exch.clip.private"}
        If files IsNot Nothing AndAlso files.Count > 0 Then
            If files.Count = 1 AndAlso File.Exists(files(0)) Then
                Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.File, .FilePath = files(0), .Source = "CF_HDROP"}
            End If
            Return New ClipboardValue() With {.Refusal = "exch.clip.oneFile"}
        End If
        If png IsNot Nothing Then
            If png.Length = 0 Then Return New ClipboardValue() With {.Refusal = "exch.clip.pictureUnread"}
            Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.Image, .Png = png}
        End If
        If Not String.IsNullOrEmpty(text) Then
            ' the wire carries CRLF on Windows as item CB says; the kit normalises, so the text goes as read
            Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.Text, .Text = text, .Source = "CF_UNICODETEXT"}
        End If
        Return New ClipboardValue() With {.Refusal = "exch.clip.nothing"}
    End Function

    ' The first kind present decides and is final. A file list that cannot be read refuses (item V); the forms of
    ' one picture are tried in turn and text is never sent in the picture's place (item U).
    Friend Function ChooseFrom(source As IClipboardSource) As ClipboardValue
        If source.Sensitive Then Return Choose(Nothing, Nothing, "", True)
        If source.Has("CF_HDROP") Then
            Dim files = source.FileList()
            If files Is Nothing OrElse files.Count = 0 Then Return New ClipboardValue() With {.Refusal = "exch.clip.filesUnread"}
            Return Choose(files, Nothing, "", False)
        End If
        Dim picture = False
        For Each form In {"PNG", "CF_DIBV5", "CF_DIB"}
            If Not source.Has(form) Then Continue For
            picture = True
            Dim clock = Diagnostics.Stopwatch.StartNew()
            Dim png = source.Picture(form)
            If png Is Nothing OrElse png.Length = 0 Then
                ' item U: a render that passed item N's bound stops the send - no further form is asked for
                If clock.Elapsed >= RenderBound Then Exit For
                Continue For
            End If
            Dim value = Choose(Nothing, png, "", False)
            value.Source = form
            Return value
        Next
        If picture Then Return Choose(Nothing, Array.Empty(Of Byte)(), "", False)
        Return Choose(Nothing, Nothing, source.Text(), False)
    End Function

    ' A clipboard another program holds is "busy", whichever call met it.
    Friend Function ReadFrom(open As Func(Of IClipboardSource)) As ClipboardValue
        Try
            Return ChooseFrom(open())
        Catch ex As Exception When TypeOf ex Is ExternalException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is OutOfMemoryException
            Return New ClipboardValue() With {.Refusal = "exch.clip.busy"}
        End Try
    End Function

    ' One read of a clipboard on a dedicated STA thread with a message loop of its own (CLIPBOARD-GUARD items
    ' A and N): the calling thread - the window's - never touches the clipboard, and an owner that does not
    ' render within the bound is abandoned: the read answers with the owner-did-not-answer refusal while the
    ' reader goes on holding the clipboard until Windows releases it at about 30 s (research R1), which a
    ' later send answers as "busy" and never counts as a second hang.
    Friend Function ReadBounded(bound As TimeSpan, open As Func(Of IClipboardSource)) As ClipboardValue
        Using done As New ManualResetEventSlim(False)
            Dim reader As New ReaderState(open, done)
            Dim thread As New Thread(AddressOf reader.Pump) With {.IsBackground = True, .Name = "FileDO clipboard read"}
            thread.SetApartmentState(ApartmentState.STA)
            thread.Start()
            If Not done.Wait(bound) Then Return New ClipboardValue() With {.Refusal = "exch.clip.noAnswer"}
            Return If(reader.Value, New ClipboardValue() With {.Refusal = "exch.clip.failed"})
        End Using
    End Function

    ' The STA reader's state: the opener it reads through, the box the caller waits on, the value it read.
    Private NotInheritable Class ReaderState

        Private ReadOnly _open As Func(Of IClipboardSource)
        Private ReadOnly _done As ManualResetEventSlim
        Public Value As ClipboardValue

        Public Sub New(open As Func(Of IClipboardSource), done As ManualResetEventSlim)
            _open = open
            _done = done
        End Sub

        ' The thread's own message loop (item A): the read arrives as a thread message and runs inside the
        ' pump; the quit message then ends the thread by itself - also when the caller no longer waits.
        Public Sub Pump()
            Dim msg As NativeMessage
            PeekMessage(msg, IntPtr.Zero, 0, 0, PM_NOREMOVE) ' creates this thread's message queue
            Dim id = GetCurrentThreadId()
            PostThreadMessage(id, MsgRead, IntPtr.Zero, IntPtr.Zero)
            While GetMessage(msg, IntPtr.Zero, 0, 0) > 0
                Select Case msg.message
                    Case MsgRead
                        Try
                            Value = ReadFrom(_open)
                        Catch
                            ' nothing a read throws may end the thread without an answer for the caller
                            Value = New ClipboardValue() With {.Refusal = "exch.clip.busy"}
                        Finally
                            Try
                                _done.Set()
                            Catch
                                ' the caller stopped waiting at the bound and dropped the box
                            End Try
                            PostThreadMessage(id, MsgQuit, IntPtr.Zero, IntPtr.Zero)
                        End Try
                    Case MsgQuit
                        Return
                End Select
            End While
        End Sub
    End Class

    ' Starts one read on a dedicated STA thread with its own Win32 message loop (CLIPBOARD-GUARD items A
    ' and N) without blocking the caller. done runs at most once: with the result or error if work finishes
    ' within bound, or with timedOut = True if it does not. exited runs after done when the STA thread ends
    ' (possibly ~30 s later after Windows releases a silent owner, research R1).
    Friend Sub StartStaRead(Of T)(bound As TimeSpan,
                                  work As Func(Of T),
                                  done As Action(Of T, Exception, Boolean),
                                  Optional exited As Action = Nothing)
        Dim state As New StaReadState(Of T)(bound, work, done, exited)
        state.Start()
    End Sub

    Private NotInheritable Class StaReadState(Of T)
        Private ReadOnly _bound As TimeSpan
        Private ReadOnly _work As Func(Of T)
        Private ReadOnly _done As Action(Of T, Exception, Boolean)
        Private ReadOnly _exited As Action
        Private ReadOnly _callbackLock As New Object()
        Private _settled As Boolean
        Private _timer As Timer

        Public Sub New(bound As TimeSpan, work As Func(Of T), done As Action(Of T, Exception, Boolean), exited As Action)
            _bound = If(bound <= TimeSpan.Zero, TimeSpan.FromMilliseconds(1), bound)
            _work = work
            _done = done
            _exited = exited
        End Sub

        Public Sub Start()
            _timer = New Timer(AddressOf OnTimeout, Nothing, Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan)
            _timer.Change(_bound, Timeout.InfiniteTimeSpan)
            Dim thread As New Thread(AddressOf Pump) With {.IsBackground = True, .Name = "FileDO clipboard read"}
            thread.SetApartmentState(ApartmentState.STA)
            Try
                thread.Start()
            Catch ex As Exception
                Complete(Nothing, ex, False)
                SignalExited()
            End Try
        End Sub

        Private Sub OnTimeout(state As Object)
            Complete(Nothing, Nothing, True)
        End Sub

        Private Sub Complete(value As T, err As Exception, timedOut As Boolean)
            Dim timer As Timer = Nothing
            SyncLock _callbackLock
                If _settled Then Return
                _settled = True
                timer = _timer
                _timer = Nothing
                _done?.Invoke(value, err, timedOut)
            End SyncLock
            timer?.Dispose()
        End Sub

        Private Sub SignalExited()
            SyncLock _callbackLock
                _exited?.Invoke()
            End SyncLock
        End Sub

        Private Sub Pump()
            Try
                Dim msg As NativeMessage
                PeekMessage(msg, IntPtr.Zero, 0, 0, PM_NOREMOVE)
                Dim id = GetCurrentThreadId()
                If Not PostThreadMessage(id, MsgRead, IntPtr.Zero, IntPtr.Zero) Then Return
                While GetMessage(msg, IntPtr.Zero, 0, 0) > 0
                    Select Case msg.message
                        Case MsgRead
                            Dim value As T = Nothing
                            Dim err As Exception = Nothing
                            Try
                                value = _work()
                            Catch ex As Exception
                                err = ex
                            End Try
                            Complete(value, err, False)
                            PostThreadMessage(id, MsgQuit, IntPtr.Zero, IntPtr.Zero)
                        Case MsgQuit
                            Exit While
                    End Select
                End While
            Finally
                ' Guarantees completion even if the message pump exits before MsgRead runs.
                Complete(Nothing, New InvalidOperationException("Clipboard reader stopped."), False)
                SignalExited()
            End Try
        End Sub
    End Class

    ' Non-blocking, single-flight cache of clipboard reads keyed by clipboard sequence number.
    ' Transient errors stay uncached without notifying (the next beat retries). A timed-out sequence is
    ' remembered as unanswered so it is not re-opened automatically; a newer sequence arriving while the
    ' abandoned reader still runs triggers onChanged once that thread exits.
    Friend NotInheritable Class BoundedClipCache(Of T As Class)
        Private ReadOnly _sync As New Object()
        Private _hasResult As Boolean
        Private _result As T
        Private _resultSequence As UInteger
        Private _hasUnanswered As Boolean
        Private _unansweredSequence As UInteger
        Private _busy As Boolean
        Private _activeSequence As UInteger
        Private _retryPending As Boolean
        Private _pendingNotify As Action

        Public ReadOnly Property IsBusy As Boolean
            Get
                SyncLock _sync
                    Return _busy
                End SyncLock
            End Get
        End Property

        Public Function Read(sequence As UInteger, reader As Func(Of T), bound As TimeSpan, onChanged As Action) As T
            Dim start = False
            SyncLock _sync
                If _hasResult AndAlso _resultSequence = sequence Then Return _result
                If _hasUnanswered AndAlso _unansweredSequence = sequence Then Return Nothing
                If _hasResult Then
                    _hasResult = False
                    _result = Nothing
                End If
                If _hasUnanswered Then _hasUnanswered = False
                If _busy Then
                    If _activeSequence <> sequence Then
                        _retryPending = True
                        _pendingNotify = onChanged
                    End If
                    Return Nothing
                End If
                _busy = True
                _activeSequence = sequence
                _retryPending = False
                _pendingNotify = Nothing
                start = True
            End SyncLock
            If start Then
                StartStaRead(Of T)(
                    bound,
                    reader,
                    Sub(value, err, timedOut) OnDone(sequence, value, err, timedOut, onChanged),
                    Sub() OnExit(onChanged))
            End If
            Return Nothing
        End Function

        Private Sub OnDone(sequence As UInteger, value As T, err As Exception, timedOut As Boolean, onChanged As Action)
            Dim notify = False
            SyncLock _sync
                If _retryPending OrElse _activeSequence <> sequence Then Return
                If timedOut Then
                    _hasResult = False
                    _result = Nothing
                    _hasUnanswered = True
                    _unansweredSequence = sequence
                ElseIf err Is Nothing Then
                    _hasResult = True
                    _result = value
                    _resultSequence = sequence
                    _hasUnanswered = False
                    notify = value IsNot Nothing
                End If
            End SyncLock
            If notify Then onChanged?.Invoke()
        End Sub

        Private Sub OnExit(onChanged As Action)
            Dim callback As Action = Nothing
            SyncLock _sync
                _busy = False
                If _retryPending Then
                    _retryPending = False
                    callback = _pendingNotify
                    _pendingNotify = Nothing
                End If
            End SyncLock
            callback?.Invoke()
        End Sub
    End Class

    ' A CF_DIB or CF_DIBV5 block as a .bmp file (the 14-byte file header in front); Nothing when it cannot be one.
    Friend Function DibToBmp(dib As Byte()) As Byte()
        If dib Is Nothing OrElse dib.Length < 40 Then Return Nothing
        Dim headerSize = BitConverter.ToInt32(dib, 0)
        If headerSize < 40 OrElse headerSize > dib.Length Then Return Nothing
        Dim width = CLng(BitConverter.ToInt32(dib, 4))
        Dim height = Math.Abs(CLng(BitConverter.ToInt32(dib, 8)))
        Dim bits = CInt(BitConverter.ToUInt16(dib, 14))
        Dim compression = BitConverter.ToInt32(dib, 16)
        Dim colours = CLng(BitConverter.ToUInt32(dib, 32))
        ' the side bound keeps the size arithmetic below inside a Long whatever another program put there
        If width <= 0 OrElse width > MaxDibSide OrElse height = 0 OrElse height > MaxDibSide OrElse bits = 0 OrElse bits > 32 Then Return Nothing
        If colours = 0 AndAlso bits <= 8 Then colours = 1L << bits
        Dim pixels = headerSize + colours * 4
        ' BI_BITFIELDS: the three masks follow a BITMAPINFOHEADER; some writers repeat them after a V4 or V5 header.
        If compression = 3 Then
            If headerSize = 40 Then
                pixels += 12
            ElseIf headerSize >= 108 AndAlso dib.Length - pixels = (width * bits + 31) \ 32 * 4 * height + 12 Then
                pixels += 12
            End If
        End If
        If pixels >= dib.Length Then Return Nothing
        Dim bmp(14 + dib.Length - 1) As Byte
        bmp(0) = &H42
        bmp(1) = &H4D
        BitConverter.GetBytes(bmp.Length).CopyTo(bmp, 2)
        BitConverter.GetBytes(CInt(14 + pixels)).CopyTo(bmp, 10)
        dib.CopyTo(bmp, 14)
        Return bmp
    End Function
End Module
