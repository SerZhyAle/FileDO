Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports Sza.ExchangeKit

' FILEDO-1866: a join that enrolls this PC anew leaves the record of its earlier enrollment in the account.
' That record is removed only when it is proven this PC's own: its device id is kept in this PC's secret store,
' and the account just joined lists it as a Commander record that is not this device and is not online (another
' install on this PC may share the store). A name is never a proof.
Friend Module ExchangeOwnRecords

    Private Const KeyFilePrefix As String = "device-key-"
    Private Const KeyFileSuffix As String = ".dat"

    ' The device ids this PC's secret store keeps: one key file per enrollment (the kit's entries folder), and the
    ' Google Drive id file, which outlives a sign-out from the server.
    Public Function KeptDeviceIds(secretsDirectory As String) As HashSet(Of String)
        Dim ids As New HashSet(Of String)(StringComparer.Ordinal)
        If String.IsNullOrEmpty(secretsDirectory) Then Return ids
        Try
            Dim entries = Path.Combine(secretsDirectory, "entries")
            If Directory.Exists(entries) Then
                For Each keyFile In Directory.EnumerateFiles(entries, KeyFilePrefix & "*" & KeyFileSuffix, SearchOption.AllDirectories)
                    Dim name = Path.GetFileName(keyFile)
                    Dim id = name.Substring(KeyFilePrefix.Length, name.Length - KeyFilePrefix.Length - KeyFileSuffix.Length)
                    If CommanderDriveExchange.IsDeviceId(id) Then ids.Add(id)
                Next
            End If
            Dim driveFile = Path.Combine(secretsDirectory, CommanderDriveExchange.DeviceIdFileName)
            If File.Exists(driveFile) Then
                Dim id = File.ReadAllText(driveFile).Trim()
                If CommanderDriveExchange.IsDeviceId(id) Then ids.Add(id)
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ' an unreadable store proves nothing more than what was read
        End Try
        Return ids
    End Function

    ' The listed records that are earlier records of this PC.
    Public Function Earlier(kept As ICollection(Of String), devices As IEnumerable(Of ExchangeCircleDeviceInfo),
                            joinedDeviceId As String) As List(Of String)
        If kept Is Nothing OrElse devices Is Nothing OrElse String.IsNullOrEmpty(joinedDeviceId) Then Return New List(Of String)()
        Return devices.Where(Function(d) d IsNot Nothing AndAlso Not d.IsThisDevice AndAlso Not d.IsOnline AndAlso
                                         String.Equals(d.Product, CommanderExchange.Product, StringComparison.Ordinal) AndAlso
                                         Not String.Equals(d.DeviceId, joinedDeviceId, StringComparison.Ordinal) AndAlso
                                         kept.Contains(d.DeviceId)).
            Select(Function(d) d.DeviceId).Distinct(StringComparer.Ordinal).ToList()
    End Function

    ' After a successful enrolling join. Removes each earlier record through the joined entry, then drops a local
    ' entry that still holds a removed id (the first kept entry is the one Commander uses). Nothing here changes the
    ' outcome of the join. Returns how many records were removed.
    Public Async Function RemoveAfterJoinAsync(client As ExchangeKitClient, joined As ExchangeCircleJoinReply,
                                               timeoutMs As Integer, ct As CancellationToken) As Task(Of Integer)
        Dim removed = 0
        If client Is Nothing OrElse joined Is Nothing OrElse Not joined.Succeeded Then Return removed
        If joined.EntryId.Length = 0 OrElse joined.DeviceId.Length = 0 Then Return removed
        Try
            Dim kept = KeptDeviceIds(CommanderExchange.SecretsDirectory())
            kept.Remove(joined.DeviceId)
            If kept.Count = 0 Then Return removed

            Dim listed = Await client.ListMyDevicesAsync(joined.EntryId, timeoutMs, ct).ConfigureAwait(False)
            If listed Is Nothing Then Return removed
            For Each id In Earlier(kept, listed.Select(AddressOf ExchangeCircleDeviceInfo.FromKit), joined.DeviceId)
                Dim reply = Await client.RemoveCircleMemberAsync(joined.EntryId, id, timeoutMs, ct).ConfigureAwait(False)
                If reply Is Nothing OrElse reply.Outcome <> ExchangeKitCircleOutcome.Ok Then Continue For
                removed += 1
                For Each old In client.ListEntries().Where(
                        Function(e) e.EntryId <> joined.EntryId AndAlso String.Equals(e.DeviceId, id, StringComparison.Ordinal)).ToList()
                    Await client.SignOutAsync(old.EntryId, timeoutMs, ct).ConfigureAwait(False)
                Next
            Next
            CommanderDrive.WriteLog("own records: earlier removed " & removed.ToString(Globalization.CultureInfo.InvariantCulture))
        Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
            CommanderDrive.WriteLog("own records: removal stopped, " & ex.GetType().Name)
        End Try
        Return removed
    End Function

End Module
