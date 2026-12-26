Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' Taking the files sent to Commander itself (FILEDO-0453, DEVICE-EXCHANGE 1.37 items HT to HZ): one pass of the
' kit's receive into Commander's own received folder. The kit opens the sealed files, never writes over one and
' acknowledges each. A pass runs when the window opens, after a sign-in and every half minute while it is open:
' the kit announces arrivals only while another call holds a connection.

' What one pass took.
Public NotInheritable Class ExchangeReceiveReport
    Public Property Paths As New List(Of String)()
    ' The sending devices' names; "" stands for one the account's list does not name.
    Public Property Senders As New List(Of String)()
End Class

Public Module ExchangeReceive

    Public Const IntervalSeconds As Integer = 30
    ' File names the note spells out; the rest are counted.
    Private Const NamedFiles As Integer = 3
    Private _running As Integer

    ' What arrived, or Nothing when no pass ran: not signed in, one is already running, or the devices cannot be
    ' reached now (the next pass tries again). Never throws for those: it runs behind a timer.
    Public Async Function RunOnceAsync(Optional token As CancellationToken = Nothing) As Task(Of ExchangeReceiveReport)
        If Interlocked.Exchange(_running, 1) = 1 Then Return Nothing
        Try
            If CommanderExchange.State() <> ExchangeState.SignedIn Then Return Nothing
            Dim entry = CommanderExchange.Entry()
            If entry Is Nothing Then Return Nothing
            Dim secrets = CommanderExchange.SecretsDirectory()
            Directory.CreateDirectory(secrets)
            ' two Commanders on one PC are one device: only one of them takes the files at a time
            Using hold As New FileStream(Path.Combine(secrets, "receive.lock"), FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.None)
                Dim result = Await CommanderExchange.Client().ReceiveFilesAsync(
                    entry.EntryId, ReceivedPlace.OwnFolderPath(), ExchangeSend.DirectoryTimeoutMs, token).ConfigureAwait(False)
                If result.Outcome = ExchangeKitReceiveOutcome.SignInAgain Then
                    ' the device list read says why, in the words the menu shows
                    Await CommanderExchange.ReadDevicesAsync(token).ConfigureAwait(False)
                    Return Nothing
                End If
                If result.Outcome <> ExchangeKitReceiveOutcome.Done Then Return Nothing
                Dim report As New ExchangeReceiveReport()
                For Each taken In result.Files
                    If taken.FilePaths.Count = 0 Then Continue For
                    report.Paths.AddRange(taken.FilePaths)
                    If Not report.Senders.Contains(taken.SourceDeviceName) Then report.Senders.Add(taken.SourceDeviceName)
                Next
                Return report
            End Using
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            ' a background pass never ends the program; what was not acknowledged stays on the server
            Return Nothing
        Finally
            Interlocked.Exchange(_running, 0)
        End Try
    End Function

    ' The line under the panel after files arrived: from whom, which, and where to find them.
    Public Function NoteText(report As ExchangeReceiveReport, lang As String) As String
        Dim from = String.Join(", ", report.Senders.Select(Function(s) If(s = "", ExchangeTexts.T("exch.recv.unknown", lang), s)).Distinct())
        Dim names = String.Join(", ", report.Paths.Take(NamedFiles).Select(Function(p) Path.GetFileName(p)))
        If report.Paths.Count > NamedFiles Then names &= " (+" & (report.Paths.Count - NamedFiles).ToString(Globalization.CultureInfo.InvariantCulture) & ")"
        Return String.Format(ExchangeTexts.T("exch.recv.note", lang), from, names, CommanderText.T("received.place", lang))
    End Function
End Module
