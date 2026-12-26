Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' SelfTest for the REMOTE-CONTROL 0.25 grant store and T3/T2/T5 model (FILEDO-0789):
' OFF default and reset, switch sync, row-basics coupling, confirm: device clamp,
' all five bulk operations, undo, save-failure rollback, all-devices mixed, summary
' badges, always-confirm classes, T2 timeout/decline, and the T5 recent-requests reader.
' Runs under the harness scratch places (CommanderExchange.PlacesForTest), so the
' settings file, the ring file and the switch key are all scratch.
Friend Module SelfTestExternalControlGrants

    Private Function FindVerb(catalogue As List(Of RemoteControlVerbInfo), name As String) As RemoteControlVerbInfo
        Return catalogue.FirstOrDefault(Function(c) String.Equals(c.Name, name, StringComparison.Ordinal))
    End Function

    Private Function Levels(grant As RemoteControlGrant, catalogue As List(Of RemoteControlVerbInfo)) As String
        Return String.Join(",", catalogue.Select(Function(v) v.Name & ":" & ExternalControlModel.LevelToken(grant.LevelFor(v, catalogue))))
    End Function

    Private NotInheritable Class FailingStore
        Implements IRemoteControlStore

        Public Function Load() As RemoteControlSettings Implements IRemoteControlStore.Load
            Return RemoteControlSettings.Off
        End Function

        Public Sub Save(settings As RemoteControlSettings) Implements IRemoteControlStore.Save
            Throw New IOException("extctl:grant save failed by test double")
        End Sub
    End Class

    Private NotInheritable Class FakeListener
        Implements IExternalControlListener

        Private ReadOnly _entryId As String
        Private ReadOnly _catalogue As List(Of RemoteControlVerbInfo)
        Public ReadOnly Calls As New List(Of String)()

        Public Sub New(entryId As String, catalogue As List(Of RemoteControlVerbInfo))
            _entryId = entryId
            _catalogue = catalogue
        End Sub

        Public Function ListControllers() As IReadOnlyList(Of ExchangeKitController) Implements IExternalControlListener.ListControllers
            Dim settings = ExternalControlStore.LoadSettings(_entryId)
            Dim result As New List(Of ExchangeKitController)()
            For Each g In settings.Controllers(_entryId)
                Dim access As New Dictionary(Of String, ExchangeKitCommandAccess)(StringComparer.Ordinal)
                For Each v In _catalogue
                    access(v.Name) = ExternalControlStore.ToKitAccess(g.LevelFor(v, _catalogue))
                Next
                result.Add(DirectCast(Activator.CreateInstance(
                    GetType(ExchangeKitController),
                    Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic,
                    Nothing,
                    New Object() {g.DeviceId, g.DeviceName, True, access},
                    Nothing), ExchangeKitController))
            Next
            Return result.AsReadOnly()
        End Function

        Public Function Allow(deviceId As String) As Boolean Implements IExternalControlListener.Allow
            Calls.Add("allow:" & deviceId)
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim grant = RemoteControlGrant.NewController(deviceId, "real-key-" & deviceId, deviceId, _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithControllerOrDrop(_entryId, grant), _entryId)
        End Function

        Public Function SetAccess(deviceId As String, command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetAccess
            Calls.Add("set:" & deviceId & ":" & command & ":" & access.ToString())
            Dim verb = _catalogue.FirstOrDefault(Function(v) String.Equals(v.Name, command, StringComparison.Ordinal))
            If verb Is Nothing Then Return False
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim existing = current.Controller(_entryId, deviceId)
            If existing Is Nothing Then Return False
            Dim level = CType(CInt(access), RemoteControlGrantLevel)
            Dim updated = existing.WithVerb(verb, level, _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithControllerOrDrop(_entryId, updated), _entryId)
        End Function

        Public Function Remove(deviceId As String) As Boolean Implements IExternalControlListener.Remove
            Calls.Add("remove:" & deviceId)
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Return ExternalControlStore.TrySaveSettings(current.WithoutController(_entryId, deviceId), _entryId)
        End Function

        Public Function GetNewDevicesAccess() As IReadOnlyDictionary(Of String, ExchangeKitCommandAccess) Implements IExternalControlListener.GetNewDevicesAccess
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim tpl = current.NewDeviceTemplate(_entryId)
            Dim access As New Dictionary(Of String, ExchangeKitCommandAccess)(StringComparer.Ordinal)
            For Each v In _catalogue
                access(v.Name) = If(tpl Is Nothing, ExchangeKitCommandAccess.NoAccess, ExternalControlStore.ToKitAccess(tpl.LevelFor(v, _catalogue)))
            Next
            Return access
        End Function

        Public Function SetNewDevicesAccess(command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetNewDevicesAccess
            Calls.Add("nd-set:" & command & ":" & access.ToString())
            Dim verb = _catalogue.FirstOrDefault(Function(v) String.Equals(v.Name, command, StringComparison.Ordinal))
            If verb Is Nothing Then Return False
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim tpl = ExternalControlModel.NewDeviceTemplateOrEmpty(current, _entryId, _catalogue)
            Dim updated = tpl.WithVerb(verb, CType(CInt(access), RemoteControlGrantLevel), _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithNewDeviceTemplate(_entryId, updated), _entryId)
        End Function

        Public Function ResetNewDevicesAccess() As Boolean Implements IExternalControlListener.ResetNewDevicesAccess
            Calls.Add("nd-reset")
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Return ExternalControlStore.TrySaveSettings(current.WithoutNewDeviceTemplate(_entryId), _entryId)
        End Function

        Public Function AllowAllToAll() As Boolean Implements IExternalControlListener.AllowAllToAll
            Calls.Add("allow-all-to-all")
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim nextSettings = current
            For Each g In current.Controllers(_entryId)
                nextSettings = nextSettings.WithControllerOrDrop(_entryId, ExternalControlModel.ApplyBulk(g, ExternalControlModel.BulkOp.Always, _catalogue))
            Next
            Dim tpl = ExternalControlModel.ApplyBulk(ExternalControlModel.NewDeviceTemplateOrEmpty(nextSettings, _entryId, _catalogue), ExternalControlModel.BulkOp.Always, _catalogue)
            nextSettings = nextSettings.WithNewDeviceTemplate(_entryId, tpl)
            Return ExternalControlStore.TrySaveSettings(nextSettings, _entryId)
        End Function
    End Class

    Friend Sub Run(scratch As String)
        Dim catalogue = ExternalControlModel.DeclaredCatalogue("1.0")
        SelfTest.Check("extctl:grant-catalogue", catalogue.Count = 5 AndAlso FindVerb(catalogue, "open-folder") IsNot Nothing AndAlso
              FindVerb(catalogue, "open-folder").Confirm = RemoteControlConfirm.Device, catalogue.Count & " verbs")
        Dim entrySettingsPath = ExternalControlStore.SettingsPath("entry-1")
        Dim entryRingPath = ExternalControlStore.RingPath("entry-1")
        Dim expectedSettingsSuffix = Path.Combine("entries", "entry-1", "remote-command-grants.json")
        Dim expectedRingSuffix = Path.Combine("entries", "entry-1", "remote-command-ring.dat")
        SelfTest.Check("extctl:grant-paths",
              ExternalControlStore.SettingsFileName = "remote-command-grants.json" AndAlso
              ExternalControlStore.RingFileName = "remote-command-ring.dat" AndAlso
              entrySettingsPath.EndsWith(expectedSettingsSuffix, StringComparison.OrdinalIgnoreCase) AndAlso
              entryRingPath.EndsWith(expectedRingSuffix, StringComparison.OrdinalIgnoreCase),
              entrySettingsPath & " | " & entryRingPath)
        Try
            ExchangeCommands.SetTakesCommands(False)
            If File.Exists(ExternalControlStore.SettingsPath()) Then File.Delete(ExternalControlStore.SettingsPath())
            SelfTest.Check("extctl:grant-off-default", Not ExternalControlStore.LoadSettings().ListeningOn)

            ExternalControlStore.TrySaveSettings(RemoteControlSettings.Off.WithListening(True))
            ExternalControlStore.ResetStore()
            SelfTest.Check("extctl:grant-reset-off", Not ExternalControlStore.LoadSettings().ListeningOn AndAlso
                  Not ExchangeCommands.TakesCommands())

            ExchangeCommands.SetTakesCommands(True)
            Dim synced = ExternalControlStore.SyncFromSwitch()
            ExchangeCommands.SetTakesCommands(False)
            Dim unsynced = ExternalControlStore.SyncFromSwitch()
            SelfTest.Check("extctl:grant-sync-switch", synced AndAlso unsynced AndAlso
                  Not ExternalControlStore.LoadSettings().ListeningOn)
        Finally
            ExchangeCommands.SetTakesCommands(False)
        End Try

        Dim g0 = RemoteControlGrant.NewController("d1", "k1", "Phone", catalogue)
        Dim basics = ExternalControlModel.ApplyRowBasics(g0, RemoteControlGrantLevel.Always, catalogue)
        Dim basicsOk = catalogue.Where(Function(v) RemoteControlBaseVerbs.IsBaseVerb(v.Name)).
            All(Function(v) basics.LevelFor(v, catalogue) = RemoteControlGrantLevel.Always)
        SelfTest.Check("extctl:grant-row-basics", basicsOk AndAlso
              basics.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.NoAccess, Levels(basics, catalogue))

        Dim migrated = g0.WithClass(RemoteControlRisk.Safe, RemoteControlConsent.Always).Migrate(catalogue)
        SelfTest.Check("extctl:grant-migrate", migrated.LevelFor(FindVerb(catalogue, "version"), catalogue) = RemoteControlGrantLevel.Always, Levels(migrated, catalogue))

        Dim clamped = ExternalControlModel.ApplyBulk(g0, ExternalControlModel.BulkOp.Always, catalogue)
        Dim classed = ExternalControlModel.ApplyClassLevel(g0, RemoteControlRisk.ReadsUserData, RemoteControlGrantLevel.Always, catalogue)
        SelfTest.Check("extctl:grant-device-clamp", clamped.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask AndAlso
              classed.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask, Levels(clamped, catalogue))

        Dim denied = ExternalControlModel.ApplyBulk(clamped, ExternalControlModel.BulkOp.None, catalogue)
        SelfTest.Check("extctl:grant-bulk-none", Not denied.HasAnyGrant())
        Dim safe = ExternalControlModel.ApplyBulk(denied, ExternalControlModel.BulkOp.Safe, catalogue)
        Dim safeOk = catalogue.Where(Function(v) v.Risk = RemoteControlRisk.Safe).
            All(Function(v) safe.LevelFor(v, catalogue) = RemoteControlGrantLevel.Always)
        SelfTest.Check("extctl:grant-bulk-safe", safeOk AndAlso
              safe.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.NoAccess, Levels(safe, catalogue))
        Dim asked = ExternalControlModel.ApplyBulk(denied, ExternalControlModel.BulkOp.Ask, catalogue)
        SelfTest.Check("extctl:grant-bulk-ask", catalogue.
            All(Function(v) asked.LevelFor(v, catalogue) = RemoteControlGrantLevel.Ask), Levels(asked, catalogue))
        SelfTest.Check("extctl:grant-bulk-always", clamped.LevelFor(FindVerb(catalogue, "version"), catalogue) = RemoteControlGrantLevel.Always AndAlso
              clamped.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask, Levels(clamped, catalogue))
        Dim copied = ExternalControlModel.ApplyBulk(RemoteControlGrant.EmptyController("d2", "k2", "Tablet", catalogue),
              ExternalControlModel.BulkOp.Copy, catalogue, asked)
        SelfTest.Check("extctl:grant-bulk-copy", catalogue.
            All(Function(v) copied.LevelFor(v, catalogue) = RemoteControlGrantLevel.Ask), Levels(copied, catalogue))

        Dim s1 = RemoteControlSettings.Off.WithController("entry1", denied)
        Dim bulking = ExternalControlModel.BulkApplyAll(s1, "entry1", {"d1"}, ExternalControlModel.BulkOp.Always, catalogue)
        ExternalControlModel.RememberUndo(s1, bulking.Item2)
        Dim undone = ExternalControlModel.TakeUndo()
        SelfTest.Check("extctl:grant-undo", bulking.Item2 = 5 AndAlso ExternalControlModel.HasUndo() = False AndAlso
              undone IsNot Nothing AndAlso undone.Item2 = 5 AndAlso undone.Item1.ToString() = s1.ToString() AndAlso
              ExternalControlModel.TakeUndo() Is Nothing, "changed " & bulking.Item2)

        Dim memRing As New MemoryRemoteControlRingStorage()
        Dim ringRefused = Not ExternalControlStore.SaveRing(ExternalControlStore.OpenRing()) AndAlso Not File.Exists(ExternalControlStore.RingPath())
        Dim ringRoundTrip = ExternalControlStore.SaveRing(ExternalControlStore.OpenRing(memRing), memRing)
        SelfTest.Check("extctl:grant-ring-persist", ringRefused AndAlso ringRoundTrip, "refused=" & ringRefused & " roundTrip=" & ringRoundTrip)

        Dim testEntry = "selftest-entry"
        Try
            ExternalControlStore.ResetStore(testEntry)
            Dim fake As New FakeListener(testEntry, catalogue)
            Dim emptyBefore = RemoteControlSettings.Off
            Dim onlyOpenFolder = RemoteControlGrant.EmptyController("dev-a", "", "Phone", catalogue).
                WithVerb(FindVerb(catalogue, "open-folder"), RemoteControlGrantLevel.Ask, catalogue)
            Dim afterOpenFolder = emptyBefore.WithControllerOrDrop(testEntry, onlyOpenFolder)
            Dim deltaOk = ExternalControlStore.ApplyGrantDelta(fake, testEntry, {"dev-a"}, emptyBefore, afterOpenFolder, catalogue)
            Dim persistedAfterAllow = ExternalControlStore.LoadSettings(testEntry).Controller(testEntry, "dev-a")
            Dim allowFirst = fake.Calls.Count > 0 AndAlso fake.Calls(0) = "allow:dev-a"
            Dim setRaiseIndex = fake.Calls.IndexOf("set:dev-a:open-folder:Ask")
            Dim firstLowerIndex = fake.Calls.FindIndex(Function(c) c.EndsWith(":NoAccess", StringComparison.Ordinal))
            Dim orderOk = allowFirst AndAlso setRaiseIndex > 0 AndAlso (firstLowerIndex < 0 OrElse setRaiseIndex < firstLowerIndex)
            Dim savedRealKey = persistedAfterAllow IsNot Nothing AndAlso persistedAfterAllow.KeyId = "real-key-dev-a" AndAlso
                persistedAfterAllow.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask AndAlso
                persistedAfterAllow.LevelFor(FindVerb(catalogue, "version"), catalogue) = RemoteControlGrantLevel.NoAccess
            Dim removedOk = ExternalControlStore.ApplyGrantDelta(fake, testEntry, {"dev-a"},
                ExternalControlStore.LoadSettings(testEntry), RemoteControlSettings.Off, catalogue) AndAlso
                ExternalControlStore.LoadSettings(testEntry).Controller(testEntry, "dev-a") Is Nothing
            SelfTest.Check("extctl:grant-listener-delta", deltaOk AndAlso orderOk AndAlso savedRealKey AndAlso removedOk,
                  String.Join(",", fake.Calls))

            Dim offlineNew = ExternalControlStore.SanitizeOfflineUpdate(testEntry, {"dev-b"}, RemoteControlSettings.Off,
                RemoteControlSettings.Off.WithController(testEntry, RemoteControlGrant.EmptyController("dev-b", "", "Tab", catalogue).
                    WithVerb(FindVerb(catalogue, "version"), RemoteControlGrantLevel.Always, catalogue)))
            Dim existingSettings = RemoteControlSettings.Off.WithController(testEntry, RemoteControlGrant.NewController("dev-c", "kept-key", "PC", catalogue))
            Dim offlineEdit = ExternalControlStore.SanitizeOfflineUpdate(testEntry, {"dev-c"}, existingSettings,
                existingSettings.WithController(testEntry, RemoteControlGrant.EmptyController("dev-c", "", "PC", catalogue).
                    WithVerb(FindVerb(catalogue, "open-folder"), RemoteControlGrantLevel.Ask, catalogue)))
            Dim offlineRemove = ExternalControlStore.SanitizeOfflineUpdate(testEntry, {"dev-c"}, existingSettings, RemoteControlSettings.Off)
            SelfTest.Check("extctl:grant-offline-no-empty-keyid",
                  offlineNew Is Nothing AndAlso
                  offlineEdit IsNot Nothing AndAlso offlineEdit.Controller(testEntry, "dev-c").KeyId = "kept-key" AndAlso
                  offlineRemove IsNot Nothing AndAlso offlineRemove.Controller(testEntry, "dev-c") Is Nothing)
        Finally
            ExternalControlStore.ResetStore(testEntry)
        End Try

        Dim mem As New MemoryRemoteControlStore()
        Dim cand = RemoteControlSettings.Off.WithListening(True)
        Dim savedOk = ExternalControlStore.TrySaveSettings(cand, mem)
        Dim failed = ExternalControlStore.TrySaveSettings(cand, New FailingStore())
        SelfTest.Check("extctl:grant-save-failed", savedOk AndAlso mem.Load().ListeningOn AndAlso Not failed, "saved " & savedOk)

        Dim lone = ExternalControlModel.AggregateAllDevices({clamped}, catalogue)
        Dim pair = ExternalControlModel.AggregateAllDevices({asked, clamped}, catalogue)
        SelfTest.Check("extctl:grant-all-devices-mixed", lone("version") = "always" AndAlso pair("version") = "mixed", lone("version") & "/" & pair("version"))

        Dim varied = ExternalControlModel.ApplyBulk(g0, ExternalControlModel.BulkOp.Always, catalogue)
        varied = varied.WithVerb(FindVerb(catalogue, "version"), RemoteControlGrantLevel.Ask, catalogue)
        SelfTest.Check("extctl:grant-badges", ExternalControlModel.SummaryBadge(
              RemoteControlGrant.EmptyController("d9", "k9", "New", catalogue), catalogue) = "sum-none" AndAlso
              ExternalControlModel.SummaryBadge(g0, catalogue) = "sum-safe" AndAlso
              ExternalControlModel.SummaryBadge(clamped, catalogue) = "sum-all" AndAlso
              ExternalControlModel.SummaryBadge(varied, catalogue) = "sum-custom")

        Dim classes = ExternalControlModel.NonSafeAlwaysClasses({"open-folder", "version"}, catalogue)
        SelfTest.Check("extctl:grant-always-confirm", classes.Count = 1 AndAlso classes(0) = "reads-user-data", String.Join(",", classes))

        Dim now = DateTimeOffset.Now
        Dim fresh As New ExternalControlModel.PendingItem("entry1", "d1", "Phone", "open-folder", now)
        Dim stale As New ExternalControlModel.PendingItem("entry1", "d1", "Phone", "open-folder", now.AddSeconds(-400))
        Dim left = ExternalControlModel.ConsentSecondsLeft(fresh, now)
        SelfTest.Check("extctl:grant-t2-timeout-decline", ExternalControlModel.ResolvePending(fresh, now, Nothing) = ExternalControlModel.PendingOutcome.Pending AndAlso
              left > 0 AndAlso left <= RemoteControlLimits.ConsentWindowSeconds AndAlso
              ExternalControlModel.ResolvePending(fresh, now, True) = ExternalControlModel.PendingOutcome.Run AndAlso
              ExternalControlModel.ResolvePending(fresh, now, False) = ExternalControlModel.PendingOutcome.Declined AndAlso
              ExternalControlModel.ResolvePending(stale, now, Nothing) = ExternalControlModel.PendingOutcome.Declined AndAlso
              ExternalControlModel.ResolvePending(stale, now, True) = ExternalControlModel.PendingOutcome.Declined, "left " & left)

        Dim logDir = Path.Combine(scratch, "extctl-grants")
        Directory.CreateDirectory(logDir)
        Dim logFile = Path.Combine(logDir, "remote-commands.log")
        Dim allLines As New List(Of String)()
        For i = 1 To 25
            Dim ts As New DateTimeOffset(2026, 12, 21, 10, 0, i, TimeSpan.Zero)
            Dim entry As RemoteControlLogEntry
            If i = 23 Then
                entry = RemoteControlLogWriter.SealedFailed(ts, "dev-x")
            ElseIf i = 24 Then
                entry = New RemoteControlLogEntry(ts, "Phone", "dev-1", True, "open-folder", "reads-user-data",
                    New String() {"path"}, 0, 1, "refused", "not-permitted", Nothing, "")
            ElseIf i = 25 Then
                entry = New RemoteControlLogEntry(ts, "Phone", "dev-1", True, "commands", "safe",
                    Array.Empty(Of String)(), 0, 0, "done", "", 0, "")
            Else
                entry = New RemoteControlLogEntry(ts, "Phone", "dev-1", True, "version", "safe",
                    Array.Empty(Of String)(), 0, 0, "done", "", 0, "")
            End If
            allLines.Add(RemoteControlLogWriter.Describe(entry))
        Next
        File.WriteAllLines(logFile, allLines)
        Dim recent = ExternalControlModel.ReadRecentRequests(logFile, ExternalControlModel.RecentLogMaxLines)
        Dim expectedEntryLog = Path.Combine(ExternalControlStore.StoreDirectory("entry-1"), ExchangeCommands.LogName)
        SelfTest.Check("extctl:grant-t5-reader", recent.Count = 20 AndAlso
              recent(0).Contains("10:00:25") AndAlso recent(0).Contains(" | verb=commands | ") AndAlso
              recent(1).Contains("refused/not-permitted") AndAlso
              recent(2).Contains("outcome=sealed-failed") AndAlso
              recent(19).Contains("10:00:06") AndAlso
              ExternalControlModel.ReadRecentRequests(Path.Combine(logDir, "missing.log"), 20).Count = 0 AndAlso
              ExternalControlModel.RecentLogPath() = ExchangeCommands.LogPath() AndAlso
              String.Equals(ExchangeCommands.LogPath("entry-1"), expectedEntryLog, StringComparison.OrdinalIgnoreCase),
              recent.Count & " rows")

        ' REMOTE-CONTROL 0.26 R23: new-devices local per-carrier default template, inheritance,
        ' carrier isolation/sign-out clear, and revoked/key-changed protection.
        Dim r23Entry = "r23-entry-a"
        Dim otherEntry = "r23-entry-b"
        Try
            ExternalControlStore.ResetStore(r23Entry)
            ExternalControlStore.ResetStore(otherEntry)
            Dim freshSettings = RemoteControlSettings.Off
            Dim inheritedFresh As IReadOnlyList(Of RemoteControlGrant) = Nothing
            Dim newJoiner = New RemoteControlDirectoryDevice("new-dev-1", "key-new-1", True, "Tablet")
            Dim afterFresh = freshSettings.Reconcile(r23Entry, {newJoiner}, catalogue, "self-id", inheritedFresh, allowInheritance:=True)
            Dim freshNoAccess = freshSettings.NewDeviceTemplate(r23Entry) Is Nothing AndAlso
                (inheritedFresh Is Nothing OrElse inheritedFresh.Count = 0) AndAlso
                afterFresh.Controller(r23Entry, "new-dev-1") Is Nothing

            Dim tplAlways = ExternalControlModel.ApplyBulk(
                ExternalControlModel.NewDeviceTemplateOrEmpty(afterFresh, r23Entry, catalogue),
                ExternalControlModel.BulkOp.Always, catalogue)
            Dim configured = afterFresh.WithNewDeviceTemplate(r23Entry, tplAlways).
                WithNewDeviceTemplate(otherEntry, ExternalControlModel.ApplyBulk(
                    ExternalControlModel.NewDeviceTemplateOrEmpty(afterFresh, otherEntry, catalogue),
                    ExternalControlModel.BulkOp.Safe, catalogue))
            Dim savedTpl = ExternalControlStore.TrySaveSettings(configured, r23Entry)
            Dim reloadedTpl = ExternalControlStore.LoadSettings(r23Entry).NewDeviceTemplate(r23Entry)
            Dim clampedOk = reloadedTpl IsNot Nothing AndAlso
                reloadedTpl.LevelFor(FindVerb(catalogue, "version"), catalogue) = RemoteControlGrantLevel.Always AndAlso
                reloadedTpl.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask AndAlso
                Not ExternalControlStore.LoadSettings(r23Entry).ListeningOn

            ' First-seen trusted e2e-v1 device inherits template and produces a readable log entry.
            Dim inheritedJoin As IReadOnlyList(Of RemoteControlGrant) = Nothing
            Dim joiner2 = New RemoteControlDirectoryDevice("new-dev-2", "key-new-2", True, "Laptop")
            Dim afterJoin = configured.Reconcile(r23Entry, {newJoiner, joiner2}, catalogue, "self-id", inheritedJoin, allowInheritance:=True)
            Dim joinGrant = afterJoin.Controller(r23Entry, "new-dev-2")
            Dim inheritedOk = inheritedJoin IsNot Nothing AndAlso inheritedJoin.Count = 1 AndAlso
                inheritedJoin(0).DeviceId = "new-dev-2" AndAlso joinGrant IsNot Nothing AndAlso
                joinGrant.LevelFor(FindVerb(catalogue, "version"), catalogue) = RemoteControlGrantLevel.Always AndAlso
                joinGrant.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask
            Dim inheritLogFile = Path.Combine(logDir, "r23-inherit.log")
            Dim inheritLine = RemoteControlLogWriter.Describe(
                RemoteControlLogWriter.InheritedFromNewDevices(now, "Laptop", "new-dev-2", "all"))
            File.WriteAllLines(inheritLogFile, {inheritLine})
            Dim inheritLogRead = ExternalControlModel.ReadRecentRequests(inheritLogFile, 5)
            Dim inheritLogOk = inheritLogRead.Count = 1 AndAlso inheritLogRead(0).Contains("new-dev-2")

            ' Revoke new-dev-2 (omit from snapshot) -> dropped and blocked; reappearance never auto-inherits.
            Dim afterRevoke = afterJoin.Reconcile(r23Entry, {newJoiner}, catalogue, "self-id", Nothing, allowInheritance:=True)
            Dim inheritedReappear As IReadOnlyList(Of RemoteControlGrant) = Nothing
            Dim afterReappear = afterRevoke.Reconcile(r23Entry, {newJoiner, joiner2}, catalogue, "self-id", inheritedReappear, allowInheritance:=True)
            Dim revokeBlockedOk = afterRevoke.Controller(r23Entry, "new-dev-2") Is Nothing AndAlso
                afterRevoke.BlockedDevices(r23Entry).Contains("new-dev-2") AndAlso
                afterReappear.Controller(r23Entry, "new-dev-2") Is Nothing AndAlso
                (inheritedReappear Is Nothing OrElse inheritedReappear.Count = 0)

            ' Key-change on new-dev-1 -> dropped and never auto-inherits even with a new key.
            Dim changedKeyDev = New RemoteControlDirectoryDevice("new-dev-1", "key-CHANGED", True, "Tablet")
            Dim inheritedKeyChange As IReadOnlyList(Of RemoteControlGrant) = Nothing
            Dim afterKeyChange = afterJoin.Reconcile(r23Entry, {changedKeyDev, joiner2}, catalogue, "self-id", inheritedKeyChange, allowInheritance:=True)
            Dim keyChangeBlockedOk = afterKeyChange.Controller(r23Entry, "new-dev-1") Is Nothing AndAlso
                afterKeyChange.BlockedDevices(r23Entry).Contains("new-dev-1") AndAlso
                (inheritedKeyChange Is Nothing OrElse inheritedKeyChange.Count = 0)

            ' Per-carrier isolation and sign-out clear.
            Dim isolatedBefore = afterJoin.NewDeviceTemplate(otherEntry) IsNot Nothing
            ExternalControlStore.TrySaveSettings(afterJoin.WithoutEntry(otherEntry), r23Entry)
            ExternalControlStore.TrySaveSettings(afterJoin.WithoutEntry(r23Entry), otherEntry)
            ExternalControlStore.ClearCarrierGrants(r23Entry)
            Dim clearedOk = ExternalControlStore.LoadSettings(r23Entry).NewDeviceTemplate(r23Entry) Is Nothing AndAlso
                ExternalControlStore.LoadSettings(otherEntry).NewDeviceTemplate(otherEntry) IsNot Nothing

            SelfTest.Check("extctl:grant-new-devices-r23",
                  freshNoAccess AndAlso savedTpl AndAlso clampedOk AndAlso inheritedOk AndAlso inheritLogOk AndAlso
                  revokeBlockedOk AndAlso keyChangeBlockedOk AndAlso isolatedBefore AndAlso clearedOk,
                  "fresh=" & freshNoAccess & " clamped=" & clampedOk & " inherited=" & inheritedOk &
                  " log=" & inheritLogOk & " revoke=" & revokeBlockedOk & " keychg=" & keyChangeBlockedOk & " cleared=" & clearedOk)

            ' Listener delta ordering for new-devices (raises before lowers, reset calls ResetNewDevicesAccess)
            ' and offline sanitization (new-devices edit allowed; empty-KeyId controller creation refused).
            Dim fake2 As New FakeListener(r23Entry, catalogue)
            Dim emptyS = RemoteControlSettings.Off
            Dim onlyOpenTpl = ExternalControlModel.NewDeviceTemplateOrEmpty(emptyS, r23Entry, catalogue).
                WithVerb(FindVerb(catalogue, "open-folder"), RemoteControlGrantLevel.Ask, catalogue)
            Dim afterOpenTpl = emptyS.WithNewDeviceTemplate(r23Entry, onlyOpenTpl)
            Dim setOk = ExternalControlStore.ApplyNewDeviceTemplateDelta(fake2, r23Entry, emptyS, afterOpenTpl, catalogue)
            Dim loadedTpl = ExternalControlStore.LoadSettings(r23Entry).NewDeviceTemplate(r23Entry)
            Dim resetOk = ExternalControlStore.ApplyNewDeviceTemplateDelta(fake2, r23Entry, afterOpenTpl, emptyS, catalogue) AndAlso
                fake2.Calls.Contains("nd-reset") AndAlso
                ExternalControlStore.LoadSettings(r23Entry).NewDeviceTemplate(r23Entry) Is Nothing
            Dim offlineTplOk = ExternalControlStore.SanitizeOfflineUpdate(r23Entry, Array.Empty(Of String)(), emptyS, afterOpenTpl) IsNot Nothing
            Dim offlineNewDevRefused = ExternalControlStore.SanitizeOfflineUpdate(r23Entry, {"dev-no-key"}, emptyS,
                afterOpenTpl.WithController(r23Entry, RemoteControlGrant.EmptyController("dev-no-key", "", "New", catalogue).
                    WithVerb(FindVerb(catalogue, "version"), RemoteControlGrantLevel.Always, catalogue))) Is Nothing
            SelfTest.Check("extctl:grant-new-devices-listener",
                  setOk AndAlso loadedTpl IsNot Nothing AndAlso
                  loadedTpl.LevelFor(FindVerb(catalogue, "open-folder"), catalogue) = RemoteControlGrantLevel.Ask AndAlso
                  resetOk AndAlso offlineTplOk AndAlso offlineNewDevRefused,
                  String.Join(",", fake2.Calls))
        Finally
            ExternalControlStore.ResetStore(r23Entry)
            ExternalControlStore.ResetStore(otherEntry)
        End Try
    End Sub

End Module
