Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Sending the selection to a device of the account (FILEDO-0453, DEVICE-EXCHANGE 1.36 items HT to HZ): targeted
' sealed delivery, stored by the server and then delivered. Files go as they are; a folder is packed into a zip by
' FileDO first and the zip is sent. The kit seals, uploads and applies the contract's limits. The files sent to
' Commander itself are taken by ExchangeReceive.

' What one send ended with, in words for the person.
Public NotInheritable Class ExchangeSendReport
    Public Property Sent As Boolean
    Public Property Stopped As Boolean
    Public Property Text As String = ""
End Class

Public Module ExchangeSend

    Public Const DirectoryTimeoutMs As Integer = 15000
    Private ReadOnly PackLimit As TimeSpan = TimeSpan.FromHours(6)

    ' The self-test answers in the kit's place: device id, files, token.
    Friend Property DeliverForTest As Func(Of String, IReadOnlyList(Of String), CancellationToken, Task(Of ExchangeKitSendOutcome))

    ' The devices files can go to: those that take files, this PC left out, in menu order.
    Public Function Targets(rows As IEnumerable(Of ExchangeDeviceRow)) As List(Of ExchangeDeviceRow)
        Return CommanderExchange.Ordered(rows.Where(Function(r) r.CanReceiveFiles AndAlso Not r.IsThisDevice))
    End Function

    ' The name of a folder's zip: the folder's name, numbered past a name already going. taken collects the names.
    Public Function ZipName(folder As String, taken As ISet(Of String)) As String
        Dim stem = Path.GetFileName(folder.TrimEnd("\"c))
        If String.IsNullOrWhiteSpace(stem) Then stem = "folder"
        Dim name = stem & ".zip"
        Dim number = 2
        While Not taken.Add(name)
            name = stem & " (" & number.ToString(Globalization.CultureInfo.InvariantCulture) & ").zip"
            number += 1
        End While
        Return name
    End Function

    ' What goes: each file as it is, each folder as a verified zip written into staging. Nothing when an item is
    ' gone, a folder could not be packed (problem says which) or the person stopped it.
    Public Function Prepare(paths As IList(Of String), staging As String, cli As String, lang As String,
                            token As CancellationToken, ByRef problem As String) As List(Of String)
        problem = ""
        Dim files As New List(Of String)()
        Dim taken As New HashSet(Of String)(paths.Where(Function(p) File.Exists(p)).Select(Function(p) Path.GetFileName(p)),
                                            StringComparer.OrdinalIgnoreCase)
        For Each item In paths
            If token.IsCancellationRequested Then Return Nothing
            If File.Exists(item) Then
                files.Add(item)
            ElseIf Directory.Exists(item) Then
                If cli Is Nothing Then
                    problem = CommanderText.T("arc.noFileDo", lang)
                    Return Nothing
                End If
                Directory.CreateDirectory(staging)
                Dim zip = Path.Combine(staging, ZipName(item, taken))
                Dim code = 0
                Dim answer = Places.RunFileDo(cli, {"archive", item, "to", zip, "verify", "--json", "nohist"}, token, PackLimit, code)
                If token.IsCancellationRequested Then Return Nothing
                If answer Is Nothing OrElse code <> 0 OrElse Not File.Exists(zip) Then
                    problem = String.Format(ExchangeTexts.T("exch.send.packFailed", lang), Path.GetFileName(item), Places.ProblemOf(answer, code))
                    Return Nothing
                End If
                files.Add(zip)
            Else
                problem = String.Format(ExchangeTexts.T("exch.send.gone", lang), Path.GetFileName(item))
                Return Nothing
            End If
        Next
        Return files
    End Function

    ' Packs what needs packing and hands the files to the device. The staging zips are deleted at the end: the
    ' delivery call returns only after the server holds the files.
    Public Async Function SendAsync(target As ExchangeDeviceRow, paths As IList(Of String), cli As String, lang As String,
                                    Optional token As CancellationToken = Nothing) As Task(Of ExchangeSendReport)
        Dim staging = Path.Combine(CommanderTemp.Root, "send", Guid.NewGuid().ToString("N").Substring(0, 8))
        Try
            Dim problem As String = ""
            Dim files = Prepare(paths, staging, cli, lang, token, problem)
            If token.IsCancellationRequested Then Return StoppedReport(lang)
            If files Is Nothing Then Return New ExchangeSendReport() With {.Text = problem}
            Dim outcome = Await DeliverAsync(target.DeviceId, files, token).ConfigureAwait(False)
            ' the kit answers TimedOut when the person stops an upload
            If token.IsCancellationRequested AndAlso Not IsSent(outcome) Then Return StoppedReport(lang)
            Return New ExchangeSendReport() With {.Sent = IsSent(outcome), .Text = OutcomeText(outcome, files.Count, target.Name, lang)}
        Catch ex As ExchangeKitSignInRequiredException
            CommanderExchange.NoteAsksAgain(ex.Reason)
            Return New ExchangeSendReport() With {.Text = CommanderExchange.AsksAgainText(ex.Reason, lang)}
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return StoppedReport(lang)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is InvalidOperationException OrElse
                                   TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is OperationCanceledException OrElse
                                   TypeOf ex Is TimeoutException OrElse TypeOf ex Is Net.Sockets.SocketException OrElse
                                   TypeOf ex Is ArgumentException
            Return New ExchangeSendReport() With {.Text = ExchangeTexts.T("exch.send.failed", lang)}
        Finally
            Try
                If Directory.Exists(staging) Then Directory.Delete(staging, True)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                ' CommanderTemp.Sweep takes what stays behind
            End Try
        End Try
    End Function

    Private Async Function DeliverAsync(deviceId As String, files As IReadOnlyList(Of String),
                                        token As CancellationToken) As Task(Of ExchangeKitSendOutcome)
        If DeliverForTest IsNot Nothing Then Return Await DeliverForTest(deviceId, files, token).ConfigureAwait(False)
        Dim entry = CommanderExchange.Entry()
        If entry Is Nothing Then Return ExchangeKitSendOutcome.MissingOwnKey
        ' no wait for the device to take them: the server holds the files until it does
        Dim result = Await CommanderExchange.Client().SendFilesAsync(entry.EntryId, deviceId, files, DirectoryTimeoutMs, 0, token).ConfigureAwait(False)
        Return result.Outcome
    End Function

    Public Function IsSent(outcome As ExchangeKitSendOutcome) As Boolean
        Return outcome = ExchangeKitSendOutcome.Stored OrElse outcome = ExchangeKitSendOutcome.Delivered
    End Function

    ' How a delivery ended, in plain words.
    Public Function OutcomeText(outcome As ExchangeKitSendOutcome, count As Integer, deviceName As String, lang As String) As String
        Dim key As String
        Select Case outcome
            Case ExchangeKitSendOutcome.Stored : key = "exch.send.stored"
            Case ExchangeKitSendOutcome.Delivered : key = "exch.send.delivered"
            Case ExchangeKitSendOutcome.Cancelled : key = "exch.send.cancelled"
            Case ExchangeKitSendOutcome.Offline : key = "exch.send.offline"
            Case ExchangeKitSendOutcome.UnsupportedByServer : key = "exch.send.unsupported"
            Case ExchangeKitSendOutcome.TargetNotEligible : key = "exch.send.notEligible"
            Case ExchangeKitSendOutcome.MissingOwnKey : key = "exch.send.ownKey"
            Case ExchangeKitSendOutcome.TooLarge : key = "exch.send.tooLarge"
            Case ExchangeKitSendOutcome.Refused : key = "exch.send.refused"
            Case Else : key = "exch.send.failed"
        End Select
        Return String.Format(ExchangeTexts.T(key, lang), count, deviceName)
    End Function

    Private Function StoppedReport(lang As String) As ExchangeSendReport
        Return New ExchangeSendReport() With {.Stopped = True, .Text = ExchangeTexts.T("exch.send.cancelled", lang)}
    End Function
End Module
