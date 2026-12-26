Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Media.Imaging

' The shared clipboard of the account (FILEDO-0455, DEVICE-EXCHANGE section 22 and item CB, CLIPBOARD-GUARD item O
' and amendment S): "Send the clipboard" puts this PC's clipboard on the account, "Take the clipboard" reads the
' newest value. The kit seals and opens the value where the contract seals it and applies its limits. What is read
' here follows CLIPBOARD-GUARD's one order of kinds: a single file, then a picture, then text; the first kind present
' decides. A received file is saved into the active panel's folder; a received text or picture goes on the clipboard.

' One value read from this PC's clipboard, or why there is none.
Public NotInheritable Class ClipboardValue
    Public Property Kind As ExchangeKitClipboardKind = ExchangeKitClipboardKind.None
    Public Property Text As String = ""
    Public Property Png As Byte()
    Public Property FilePath As String = ""
    ' "" when the value can go; else the text key that says why not.
    Public Property Refusal As String = ""
End Class

' What one send or take ended with, in words for the person.
Public NotInheritable Class ClipboardReport
    Public Property Done As Boolean
    Public Property Text As String = ""
    Public Property Received As ExchangeKitClipboardResult
End Class

Public Module ExchangeClipboard

    Public Const TimeoutMs As Integer = 20000
    Private Const ImageMime As String = "image/png"

    ' The self-test answers in the kit's place.
    Friend Property SendForTest As Func(Of ClipboardValue, Task(Of ExchangeKitClipboardResult))
    Friend Property TakeForTest As Func(Of String, Task(Of ExchangeKitClipboardResult))

    ' The order of CLIPBOARD-GUARD amendment S over what the clipboard holds: exactly one regular file, then a
    ' picture, then text. A file list of more than one, a folder, or nothing of the three is "nothing to send".
    ' sensitive: the clipboard carries the privacy flags (CLIPBOARD-GUARD item 6) - such a value never leaves the PC.
    Public Function Choose(files As IList(Of String), png As Byte(), text As String, sensitive As Boolean) As ClipboardValue
        If sensitive Then Return New ClipboardValue() With {.Refusal = "exch.clip.private"}
        If files IsNot Nothing AndAlso files.Count > 0 Then
            If files.Count = 1 AndAlso File.Exists(files(0)) Then
                Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.File, .FilePath = files(0)}
            End If
            Return New ClipboardValue() With {.Refusal = "exch.clip.oneFile"}
        End If
        If png IsNot Nothing Then
            If png.Length = 0 Then Return New ClipboardValue() With {.Refusal = "exch.clip.pictureUnread"}
            Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.Image, .Png = png}
        End If
        If Not String.IsNullOrEmpty(text) Then
            ' the wire carries CRLF on Windows as item CB says; the kit normalises, so the text goes as read
            Return New ClipboardValue() With {.Kind = ExchangeKitClipboardKind.Text, .Text = text}
        End If
        Return New ClipboardValue() With {.Refusal = "exch.clip.nothing"}
    End Function

    ' Reads this PC's clipboard on the window's thread (STA; CLIPBOARD-GUARD item 2 keeps it off worker threads).
    Public Function ReadLocal() As ClipboardValue
        Try
            Dim data = Clipboard.GetDataObject()
            If data Is Nothing Then Return Choose(Nothing, Nothing, "", False)
            Dim sensitive = data.GetDataPresent("Clipboard Viewer Ignore") OrElse data.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing")
            Dim files As IList(Of String) = Nothing
            If data.GetDataPresent(DataFormats.FileDrop) Then files = TryCast(data.GetData(DataFormats.FileDrop), String())
            Dim png As Byte() = Nothing
            If (files Is Nothing OrElse files.Count = 0) AndAlso (data.GetDataPresent("PNG") OrElse data.GetDataPresent(DataFormats.Bitmap)) Then
                png = PictureAsPng()
            End If
            Dim text = ""
            If data.GetDataPresent(DataFormats.UnicodeText) Then text = If(TryCast(data.GetData(DataFormats.UnicodeText), String), "")
            Return Choose(files, png, text, sensitive)
        Catch ex As Exception When TypeOf ex Is Runtime.InteropServices.ExternalException OrElse
                                   TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is OutOfMemoryException
            Return New ClipboardValue() With {.Refusal = "exch.clip.busy"}
        End Try
    End Function

    ' The registered PNG format as it is; else the bitmap converted to PNG; an empty array when it cannot be read.
    Private Function PictureAsPng() As Byte()
        Try
            Dim raw = TryCast(Clipboard.GetData("PNG"), MemoryStream)
            If raw IsNot Nothing Then Return raw.ToArray()
            Dim image = Clipboard.GetImage()
            If image Is Nothing Then Return Array.Empty(Of Byte)()
            Dim encoder As New PngBitmapEncoder()
            encoder.Frames.Add(BitmapFrame.Create(image))
            Using ms As New MemoryStream()
                encoder.Save(ms)
                Return ms.ToArray()
            End Using
        Catch ex As Exception When TypeOf ex Is Runtime.InteropServices.COMException OrElse TypeOf ex Is NotSupportedException OrElse
                                   TypeOf ex Is InvalidOperationException
            Return Array.Empty(Of Byte)()
        End Try
    End Function

    ' Puts the value on the account. Nothing leaves when the clipboard held nothing that can go.
    Public Async Function SendAsync(value As ClipboardValue, lang As String, Optional ct As CancellationToken = Nothing) As Task(Of ClipboardReport)
        If value.Refusal <> "" Then Return New ClipboardReport() With {.Text = ExchangeTexts.T(value.Refusal, lang)}
        Try
            Dim result = Await DeliverAsync(value, ct).ConfigureAwait(False)
            Dim done = result IsNot Nothing AndAlso result.Outcome = ExchangeKitClipboardOutcome.Done
            Return New ClipboardReport() With {.Done = done, .Text = If(done, ExchangeTexts.T("exch.clip.sent", lang), OutcomeText(result, lang))}
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return New ClipboardReport() With {.Text = CommanderExchange.AsksAgainText(ex.Reason, lang)}
        Catch ex As Exception When IsTransient(ex)
            Return New ClipboardReport() With {.Text = ExchangeTexts.T("exch.clip.failed", lang)}
        End Try
    End Function

    ' Reads the newest value; a file value lands in folder (the active panel's), named as it was sent.
    Public Async Function TakeAsync(folder As String, lang As String, Optional ct As CancellationToken = Nothing) As Task(Of ClipboardReport)
        Try
            Dim result = Await ReadAsync(folder, ct).ConfigureAwait(False)
            If result Is Nothing OrElse result.Outcome <> ExchangeKitClipboardOutcome.Done Then
                Return New ClipboardReport() With {.Text = OutcomeText(result, lang), .Received = result}
            End If
            Dim key = If(result.Kind = ExchangeKitClipboardKind.File, "exch.clip.tookFile", "exch.clip.took")
            Dim from = If(String.IsNullOrWhiteSpace(result.SourceDeviceName), ExchangeTexts.T("exch.recv.unknown", lang), result.SourceDeviceName)
            Return New ClipboardReport() With {.Done = True, .Received = result,
                .Text = String.Format(ExchangeTexts.T(key, lang), from, Path.GetFileName(If(result.FilePath, "")))}
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return New ClipboardReport() With {.Text = CommanderExchange.AsksAgainText(ex.Reason, lang)}
        Catch ex As Exception When IsTransient(ex)
            Return New ClipboardReport() With {.Text = ExchangeTexts.T("exch.clip.failed", lang)}
        End Try
    End Function

    ' Puts a taken text or picture on this PC's clipboard (window thread). A file stays where it landed.
    Public Sub PutLocal(result As ExchangeKitClipboardResult)
        If result Is Nothing Then Return
        Select Case result.Kind
            Case ExchangeKitClipboardKind.Text
                Clipboard.SetText(If(result.Text, ""), TextDataFormat.UnicodeText)
            Case ExchangeKitClipboardKind.Image
                If result.Content Is Nothing OrElse result.Content.Length = 0 Then Return
                Using ms As New MemoryStream(result.Content)
                    Dim decoder = BitmapDecoder.Create(ms, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad)
                    Clipboard.SetImage(decoder.Frames(0))
                End Using
        End Select
    End Sub

    Private Async Function DeliverAsync(value As ClipboardValue, ct As CancellationToken) As Task(Of ExchangeKitClipboardResult)
        If SendForTest IsNot Nothing Then Return Await SendForTest(value).ConfigureAwait(False)
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return Nothing
        Dim client = CommanderExchange.Client()
        Select Case value.Kind
            Case ExchangeKitClipboardKind.File
                Return Await client.SendClipboardFileAsync(entry.EntryId, value.FilePath, TimeoutMs, ct).ConfigureAwait(False)
            Case ExchangeKitClipboardKind.Image
                Return Await client.SendClipboardImageAsync(entry.EntryId, value.Png, TimeoutMs, ImageMime, ct).ConfigureAwait(False)
            Case Else
                Return Await client.SendClipboardTextAsync(entry.EntryId, value.Text, TimeoutMs, ct).ConfigureAwait(False)
        End Select
    End Function

    Private Async Function ReadAsync(folder As String, ct As CancellationToken) As Task(Of ExchangeKitClipboardResult)
        If TakeForTest IsNot Nothing Then Return Await TakeForTest(folder).ConfigureAwait(False)
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return Nothing
        Return Await CommanderExchange.Client().GetClipboardAsync(entry.EntryId, folder, TimeoutMs, ct).ConfigureAwait(False)
    End Function

    ' The plain words for an outcome other than Done; Nothing (no sign-in) reads as "sign in first".
    Public Function OutcomeText(result As ExchangeKitClipboardResult, lang As String) As String
        If result Is Nothing Then Return ExchangeTexts.T("exch.clip.signIn", lang)
        Dim key As String
        Select Case result.Outcome
            Case ExchangeKitClipboardOutcome.Done : key = "exch.clip.sent"
            Case ExchangeKitClipboardOutcome.Empty : key = "exch.clip.empty"
            Case ExchangeKitClipboardOutcome.TooLarge : key = "exch.clip.tooLarge"
            Case ExchangeKitClipboardOutcome.Offline, ExchangeKitClipboardOutcome.Transport : key = "exch.clip.offline"
            Case ExchangeKitClipboardOutcome.NotOffered, ExchangeKitClipboardOutcome.ServerNoE2e : key = "exch.clip.unsupported"
            Case ExchangeKitClipboardOutcome.E2eMissing, ExchangeKitClipboardOutcome.KeyChanged, ExchangeKitClipboardOutcome.SealedFailed,
                 ExchangeKitClipboardOutcome.JoinedLater, ExchangeKitClipboardOutcome.Mismatch : key = "exch.clip.sealed"
            Case ExchangeKitClipboardOutcome.NoOtherDevice : key = "exch.clip.noOther"
            Case ExchangeKitClipboardOutcome.Refused, ExchangeKitClipboardOutcome.Declined, ExchangeKitClipboardOutcome.ClearRefused : key = "exch.clip.refused"
            Case Else : key = "exch.clip.failed"
        End Select
        Return ExchangeTexts.T(key, lang)
    End Function

    Friend Function IsTransient(ex As Exception) As Boolean
        Return TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
               TypeOf ex Is OperationCanceledException OrElse TypeOf ex Is TimeoutException OrElse
               TypeOf ex Is Net.Sockets.SocketException OrElse TypeOf ex Is ArgumentException
    End Function
End Module
