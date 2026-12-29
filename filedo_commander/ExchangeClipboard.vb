Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Media.Imaging

' The shared clipboard of the account (FILEDO-0455, DEVICE-EXCHANGE section 22 and item CB, CLIPBOARD-GUARD item O
' and amendment S): "Send the clipboard" puts this PC's clipboard on the account, "Take the clipboard" reads the
' newest value. The kit seals and opens the value where the contract seals it and applies its limits. What is read
' follows CLIPBOARD-GUARD's one order of kinds, in ExchangeClipboardOrder.vb; this file reads the real clipboard.
' A received file is saved into the active panel's folder; a received text or picture goes on the clipboard.

' What one send or take ended with, in words for the person.
Public NotInheritable Class ClipboardReport
    Public Property Done As Boolean
    Public Property Text As String = ""
    Public Property Received As ExchangeKitClipboardResult
End Class

Partial Public Module ExchangeClipboard

    Public Const TimeoutMs As Integer = 20000
    Private Const ImageMime As String = "image/png"

    ' The self-test answers in the kit's place.
    Friend Property SendForTest As Func(Of ClipboardValue, Task(Of ExchangeKitClipboardResult))
    Friend Property TakeForTest As Func(Of String, Task(Of ExchangeKitClipboardResult))

    ' Reads this PC's clipboard for a send (CLIPBOARD-GUARD items A and N): off the window's thread, on a
    ' dedicated STA thread with a message loop, and bounded - an owner that does not render within the
    ' bound ends the send with the plain sentence; research R1 behind the contract's 5 s says the silent
    ' owner keeps the clipboard for about 30 s, which a later send answers as "busy".
    Friend Function ReadLocalBounded() As ClipboardValue
        Return ReadBounded(RenderBound, Function() New LiveClipboard(If(Clipboard.GetDataObject(), New DataObject())))
    End Function

    ' This PC's clipboard as the order asks for it. A form its owner does not render, or that cannot be decoded,
    ' answers Nothing; the order decides what that means.
    Private NotInheritable Class LiveClipboard
        Implements IClipboardSource

        Private ReadOnly _data As IDataObject
        ' WPF has no name of its own for CF_DIBV5.
        Private ReadOnly _dibV5 As String = DataFormats.GetDataFormat(17).Name

        Friend Sub New(data As IDataObject)
            _data = data
        End Sub

        Public ReadOnly Property Sensitive As Boolean Implements IClipboardSource.Sensitive
            Get
                Return _data.GetDataPresent("Clipboard Viewer Ignore") OrElse _data.GetDataPresent("ExcludeClipboardContentFromMonitorProcessing")
            End Get
        End Property

        Public Function Has(format As String) As Boolean Implements IClipboardSource.Has
            Select Case format
                Case "CF_HDROP" : Return _data.GetDataPresent(DataFormats.FileDrop, False)
                Case "PNG" : Return _data.GetDataPresent("PNG", False)
                Case "CF_DIBV5" : Return _data.GetDataPresent(_dibV5, False)
                Case "CF_DIB" : Return _data.GetDataPresent(DataFormats.Dib, False) OrElse _data.GetDataPresent(DataFormats.Bitmap)
                Case Else : Return False
            End Select
        End Function

        Public Function FileList() As IList(Of String) Implements IClipboardSource.FileList
            Try
                Return TryCast(_data.GetData(DataFormats.FileDrop, False), String())
            Catch ex As Exception When IsUnreadable(ex)
                Return Nothing
            End Try
        End Function

        Public Function Picture(format As String) As Byte() Implements IClipboardSource.Picture
            Select Case format
                Case "PNG"
                    Dim raw = Block("PNG")
                    Return If(DecodedPng(raw) Is Nothing, Nothing, raw)
                Case "CF_DIBV5" : Return DibAsPng(Block(_dibV5))
                Case Else : Return If(DibAsPng(Block(DataFormats.Dib)), BitmapAsPng())
            End Select
        End Function

        Public Function Text() As String Implements IClipboardSource.Text
            If Not _data.GetDataPresent(DataFormats.UnicodeText) Then Return ""
            Return If(TryCast(_data.GetData(DataFormats.UnicodeText), String), "")
        End Function

        Private Function Block(format As String) As Byte()
            Try
                Return TryCast(_data.GetData(format, False), MemoryStream)?.ToArray()
            Catch ex As Exception When IsUnreadable(ex)
                Return Nothing
            End Try
        End Function

        ' A picture held only as CF_BITMAP.
        Private Function BitmapAsPng() As Byte()
            Try
                Dim image = Clipboard.GetImage()
                Return If(image Is Nothing, Nothing, EncodePng(BitmapFrame.Create(image)))
            Catch ex As Exception When IsUnreadable(ex)
                Return Nothing
            End Try
        End Function
    End Class

    ' A CF_DIB or CF_DIBV5 block as PNG; Nothing when it is no picture.
    Friend Function DibAsPng(dib As Byte()) As Byte()
        Dim frame = DecodedPng(DibToBmp(dib))
        If frame Is Nothing Then Return Nothing
        Try
            Return EncodePng(BitmapFrame.Create(Opaque(frame)))
        Catch ex As Exception When IsUnreadable(ex)
            Return Nothing
        End Try
    End Function

    ' A 32-bit DIB whose alpha bytes are all zero has no alpha; it is not a blank picture.
    Private Function Opaque(frame As BitmapSource) As BitmapSource
        If frame.Format <> PixelFormats.Bgra32 Then Return frame
        Dim stride = frame.PixelWidth * 4
        Dim pixels(stride * frame.PixelHeight - 1) As Byte
        frame.CopyPixels(pixels, stride, 0)
        For i = 3 To pixels.Length - 1 Step 4
            If pixels(i) <> 0 Then Return frame
        Next
        Return New FormatConvertedBitmap(frame, PixelFormats.Bgr32, Nothing, 0)
    End Function

    ' The first frame of an encoded picture; Nothing when the bytes are no picture.
    Private Function DecodedPng(bytes As Byte()) As BitmapFrame
        If bytes Is Nothing OrElse bytes.Length = 0 Then Return Nothing
        Try
            Using ms As New MemoryStream(bytes)
                Return BitmapDecoder.Create(ms, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad).Frames(0)
            End Using
        Catch ex As Exception When IsUnreadable(ex)
            Return Nothing
        End Try
    End Function

    Private Function EncodePng(frame As BitmapFrame) As Byte()
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(frame)
        Using ms As New MemoryStream()
            encoder.Save(ms)
            Return ms.ToArray()
        End Using
    End Function

    ' FileFormatException is a FormatException.
    Private Function IsUnreadable(ex As Exception) As Boolean
        Return TypeOf ex Is Runtime.InteropServices.ExternalException OrElse TypeOf ex Is NotSupportedException OrElse
               TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is ArgumentException OrElse
               TypeOf ex Is FormatException OrElse TypeOf ex Is OverflowException OrElse TypeOf ex Is IOException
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
