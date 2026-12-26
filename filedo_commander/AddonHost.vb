Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading

' The minimal add-on host (FILEDO-0449). An add-on is a separate program Commander starts and talks to
' over its standard input and output: one JSON message per line, every message carrying the channel
' version "v". Requests: hello, list, read (the add-on writes one item into a local file), write (the
' add-on takes a local file in), mkdir, delete, stop (ends a running request). An answer may be preceded
' by progress messages for the same request id. Every request has a time limit: an add-on that does not
' answer in time is stopped, and one that hangs or dies is started again on the next request, so a stuck
' device never freezes the window or the other panel. In M5 only the add-ons in the fixed list of
' AddonRegistry are started; M7 (FILEDO-0387) opens the host to others on the same versioned channel.
Public Module AddonChannel
    ' The channel version this Commander speaks; an add-on answering another version is refused.
    Public Const Version As Integer = 1

    Public Function Message(id As Long, op As String) As JsonObject
        Return New JsonObject() From {{"v", Version}, {"id", id}, {"op", op}}
    End Function

    Public Function VersionOf(node As JsonNode) As Integer
        Try
            Return node("v").GetValue(Of Integer)()
        Catch
            Return -1
        End Try
    End Function
End Module

' One entry of an add-on's list.
Public NotInheritable Class AddonItem
    Public Property Name As String = ""
    Public Property Size As Long
    Public Property Modified As DateTime
    Public Property IsFolder As Boolean
End Class

' The outcome of one request: Answer is the final message when it ended well; Problem is the plain words.
Public NotInheritable Class AddonReply
    Public Property Answer As JsonNode
    Public Property Problem As String
    Public Property ProblemCode As String
    Public Property TimedOut As Boolean
    Public Property Crashed As Boolean
    Public Property StartFailed As Boolean
    Public Property VersionMismatch As Boolean
    Public Property ExitCode As Integer?
    Public ReadOnly Property Ok As Boolean
        Get
            Return Problem Is Nothing
        End Get
    End Property
End Class

' One add-on (built-in or owner-installed from addon.json): how to start it and what it declares.
Public NotInheritable Class AddonDefinition
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Version As String = ""
    Public Property Description As String = ""
    Public Property Program As String = ""
    Public Property WorkingDirectory As String = ""
    Public Property Arguments As New List(Of String)()
    Public Property Kinds As New List(Of String)() From {AddonKind.Place}
    Public Property Columns As New List(Of AddonColumnDecl)()
    Public Property Extensions As New List(Of String)()
    Public Property Actions As New List(Of AddonActionDecl)()
    Public Property PlaceLabel As String = ""
    Public Property PlaceWritable As Boolean = True
    Public Property Timeout As TimeSpan = TimeSpan.Zero
    Public Property IsBuiltIn As Boolean
    Public Property IsStarter As Boolean
    Public Property ManifestPath As String = ""

    Public Function HasKind(kind As String) As Boolean
        If String.IsNullOrWhiteSpace(kind) Then Return False
        Return Kinds.Any(Function(k) String.Equals(k, kind, StringComparison.OrdinalIgnoreCase))
    End Function
End Class

' The add-ons Commander starts: built-in add-ons (PhoneAddon) plus enabled owner-installed add-ons
' loaded from AddonStore (FILEDO-1528). External add-ons are never auto-installed and are blocked in
' the Microsoft Store build.
Public Module AddonRegistry
    Private ReadOnly Shipped As New List(Of AddonDefinition)() From {PhoneAddon.Definition()}
    Private ReadOnly Hosts As New ConcurrentDictionary(Of String, AddonHost)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly StoreGate As New Object()
    Private _store As AddonStore

    Public Event Changed As EventHandler

    Private Sub NotifyChanged()
        Try
            RaiseEvent Changed(Nothing, EventArgs.Empty)
        Catch
            ' Listener errors must not break registry updates.
        End Try
    End Sub

    Public Function Store() As AddonStore
        SyncLock StoreGate
            If _store Is Nothing Then _store = AddonStore.OpenDefault()
            Return _store
        End SyncLock
    End Function

    Friend Sub UseStore(storeInstance As AddonStore)
        SyncLock StoreGate
            _store = storeInstance
        End SyncLock
        StopExternalHosts()
        NotifyChanged()
    End Sub

    Friend Sub ResetStoreForTest()
        SyncLock StoreGate
            _store = Nothing
        End SyncLock
        StopExternalHosts()
        NotifyChanged()
    End Sub

    Private Sub StopExternalHosts()
        For Each key In Hosts.Keys.ToList()
            If IsBuiltIn(key) Then Continue For
            Dim removed As AddonHost = Nothing
            If Hosts.TryRemove(key, removed) Then removed.Dispose()
        Next
    End Sub

    Public Function IsBuiltIn(id As String) As Boolean
        If String.IsNullOrWhiteSpace(id) Then Return False
        Dim trimmed = id.Trim()
        If String.Equals(trimmed, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then Return True
        If StarterColumnAddons.IsStarterId(trimmed) Then Return True
        Return Shipped.Any(Function(d) String.Equals(d.Id, trimmed, StringComparison.OrdinalIgnoreCase) AndAlso d.IsBuiltIn)
    End Function

    Public Function All() As IReadOnlyList(Of AddonDefinition)
        Dim list As New List(Of AddonDefinition)(Shipped)
        Dim seen As New HashSet(Of String)(Shipped.Select(Function(d) d.Id), StringComparer.OrdinalIgnoreCase)
        Dim storeInstance = Store()
        For Each starterDef In StarterColumnAddons.LoadDefinitions()
            If seen.Contains(starterDef.Id) Then Continue For
            Dim ov = storeInstance.GetStarterOverride(starterDef.Id)
            If ov IsNot Nothing AndAlso Not ov.Enabled Then Continue For
            If ov IsNot Nothing AndAlso ov.TimeoutSeconds > 0 Then
                starterDef.Timeout = TimeSpan.FromSeconds(ov.TimeoutSeconds)
            End If
            seen.Add(starterDef.Id)
            list.Add(starterDef)
        Next
        If AddonPolicy.IsExternalAddonsAllowed() Then
            For Each rec In storeInstance.Records()
                If Not rec.Enabled OrElse Not rec.IsUsable Then Continue For
                If seen.Contains(rec.Id) Then Continue For
                Dim def = rec.ToDefinition()
                If def Is Nothing Then Continue For
                seen.Add(def.Id)
                list.Add(def)
            Next
        End If
        Return list.AsReadOnly()
    End Function

    Public Function StarterStatuses() As IReadOnlyList(Of InstalledAddon)
        Dim storeInstance = Store()
        Dim result As New List(Of InstalledAddon)(3)
        For Each def In StarterColumnAddons.LoadDefinitions()
            Dim ov = storeInstance.GetStarterOverride(def.Id)
            Dim enabled = If(ov IsNot Nothing, ov.Enabled, True)
            Dim timeoutSeconds = If(ov IsNot Nothing AndAlso ov.TimeoutSeconds > 0,
                                    ov.TimeoutSeconds,
                                    If(def.Timeout > TimeSpan.Zero, CInt(Math.Ceiling(def.Timeout.TotalSeconds)), AddonManifest.DefaultTimeoutSecondsValue))
            Dim parsedManifest As AddonManifest = Nothing
            If Not String.IsNullOrEmpty(def.ManifestPath) AndAlso File.Exists(def.ManifestPath) Then
                Dim parsed = AddonManifestLoader.LoadFile(def.ManifestPath, checkStorePolicy:=False)
                If parsed.Ok Then parsedManifest = parsed.Manifest
            End If
            result.Add(New InstalledAddon() With {
                .Id = def.Id,
                .ManifestPath = def.ManifestPath,
                .Enabled = enabled,
                .TimeoutSeconds = timeoutSeconds,
                .Manifest = parsedManifest,
                .StoreBlocked = False
            })
        Next
        Return result.AsReadOnly()
    End Function

    Public Function ByKind(kind As String) As IReadOnlyList(Of AddonDefinition)
        Return All().Where(Function(d) d.HasKind(kind)).ToList().AsReadOnly()
    End Function

    Public Function Installed() As IReadOnlyList(Of InstalledAddon)
        Return Store().Records()
    End Function

    Public Function HostOf(id As String) As AddonHost
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        Dim def = All().FirstOrDefault(Function(d) String.Equals(d.Id, id.Trim(), StringComparison.OrdinalIgnoreCase))
        If def Is Nothing Then Return Nothing
        If Not def.IsBuiltIn AndAlso Not AddonPolicy.IsExternalAddonsAllowed() Then Return Nothing
        Return Hosts.GetOrAdd(def.Id, Function(k) New AddonHost(def))
    End Function

    Public Function Install(manifestPathOrFolder As String, ByRef problem As String, Optional replace As Boolean = False) As InstalledAddon
        Dim rec = Store().Install(manifestPathOrFolder, problem, replace)
        If rec IsNot Nothing AndAlso replace Then
            Dim old As AddonHost = Nothing
            If Hosts.TryRemove(rec.Id, old) Then old.Dispose()
        End If
        If rec IsNot Nothing Then NotifyChanged()
        Return rec
    End Function

    Public Function SetEnabled(id As String, enabled As Boolean, ByRef problem As String) As Boolean
        If StarterColumnAddons.IsStarterId(id) Then
            Dim starterOk = Store().SetStarterEnabled(id, enabled, problem)
            If starterOk AndAlso Not enabled Then
                Dim old As AddonHost = Nothing
                If Hosts.TryRemove(id.Trim(), old) Then old.Dispose()
            End If
            If starterOk Then NotifyChanged()
            Return starterOk
        End If
        Dim ok = Store().SetEnabled(id, enabled, problem)
        If ok AndAlso Not enabled Then
            Dim old As AddonHost = Nothing
            If Hosts.TryRemove(id.Trim(), old) Then old.Dispose()
        End If
        If ok Then NotifyChanged()
        Return ok
    End Function

    Public Function SetTimeout(id As String, timeoutSeconds As Integer, ByRef problem As String) As Boolean
        If StarterColumnAddons.IsStarterId(id) Then
            Dim starterOk = Store().SetStarterTimeout(id, timeoutSeconds, problem)
            If starterOk Then
                Dim live As AddonHost = Nothing
                If Hosts.TryGetValue(id.Trim(), live) Then live.Timeout = TimeSpan.FromSeconds(timeoutSeconds)
                NotifyChanged()
            End If
            Return starterOk
        End If
        Dim ok = Store().SetTimeout(id, timeoutSeconds, problem)
        If ok Then
            Dim live As AddonHost = Nothing
            If Hosts.TryGetValue(id.Trim(), live) Then live.Timeout = TimeSpan.FromSeconds(timeoutSeconds)
            NotifyChanged()
        End If
        Return ok
    End Function

    Public Function Remove(id As String, ByRef problem As String) As Boolean
        If StarterColumnAddons.IsStarterId(id) Then
            problem = AddonTexts.T("addon.builtInProtected", "en")
            Return False
        End If
        Dim ok = Store().Remove(id, problem)
        If ok Then
            Dim old As AddonHost = Nothing
            If Hosts.TryRemove(id.Trim(), old) Then old.Dispose()
            NotifyChanged()
        End If
        Return ok
    End Function

    Public Sub ReloadStore()
        Store().Reload()
        Dim active As New HashSet(Of String)(All().Select(Function(d) d.Id), StringComparer.OrdinalIgnoreCase)
        For Each key In Hosts.Keys.ToList()
            If active.Contains(key) Then Continue For
            Dim old As AddonHost = Nothing
            If Hosts.TryRemove(key, old) Then old.Dispose()
        Next
        NotifyChanged()
    End Sub

    Friend Sub AddForTest(def As AddonDefinition)
        If def Is Nothing Then Return
        If String.IsNullOrEmpty(def.ManifestPath) Then def.IsBuiltIn = True
        RemoveForTest(def.Id)
        Shipped.Add(def)
        NotifyChanged()
    End Sub

    Friend Sub RemoveForTest(id As String)
        Shipped.RemoveAll(Function(d) String.Equals(d.Id, id, StringComparison.OrdinalIgnoreCase))
        Dim host As AddonHost = Nothing
        If Hosts.TryRemove(id, host) Then host.Dispose()
        NotifyChanged()
    End Sub

    Public Sub StopAll()
        For Each h In Hosts.Values
            h.Dispose()
        Next
        Hosts.Clear()
    End Sub
End Module

' The running copy of one add-on and its requests.
Public NotInheritable Class AddonHost
    Implements IDisposable

    Public Shared Property DefaultLimit As TimeSpan = TimeSpan.FromSeconds(15)

    Private ReadOnly _def As AddonDefinition
    Private ReadOnly _gate As New Object()
    Private _process As Process
    Private _processId As Integer
    Private _nextId As Long
    Private _starts As Integer
    Private _timeouts As Integer
    Private _crashes As Integer
    Private _lastProblem As String
    Private _lastExitCode As Integer?
    Private ReadOnly _intentionalStops As New ConcurrentDictionary(Of Integer, Byte)()
    Private ReadOnly _pending As New ConcurrentDictionary(Of Long, Pending)()

    Private NotInheritable Class Pending
        Public ReadOnly Done As New TaskCompletionSource(Of JsonNode)(TaskCreationOptions.RunContinuationsAsynchronously)
        Public Progress As Action(Of Long, Long)
        ' The copy the request was sent to: only its end may end the request (FILEDO-1478).
        Public Owner As Process
        Public DiedUnexpectedly As Boolean
        Public ExitCode As Integer?
    End Class

    Public Sub New(def As AddonDefinition)
        _def = def
        Timeout = def.Timeout
    End Sub

    Public Property Timeout As TimeSpan

    Public Function EffectiveLimit() As TimeSpan
        Return If(Timeout > TimeSpan.Zero, Timeout, DefaultLimit)
    End Function

    Public ReadOnly Property Definition As AddonDefinition
        Get
            Return _def
        End Get
    End Property

    ' How many times the add-on was started; the self-test sees a restart here.
    Public ReadOnly Property Starts As Integer
        Get
            Return Volatile.Read(_starts)
        End Get
    End Property

    Public ReadOnly Property Timeouts As Integer
        Get
            Return Volatile.Read(_timeouts)
        End Get
    End Property

    Public ReadOnly Property Crashes As Integer
        Get
            Return Volatile.Read(_crashes)
        End Get
    End Property

    Public ReadOnly Property LastProblem As String
        Get
            Return _lastProblem
        End Get
    End Property

    Public ReadOnly Property LastExitCode As Integer?
        Get
            Return _lastExitCode
        End Get
    End Property

    Public ReadOnly Property IsRunning As Boolean
        Get
            SyncLock _gate
                Try
                    Return _process IsNot Nothing AndAlso Not _process.HasExited
                Catch
                    Return False
                End Try
            End SyncLock
        End Get
    End Property

    Friend ReadOnly Property ProcessForTest As Process
        Get
            Return _process
        End Get
    End Property

    ' Sends one request and waits for its answer within the limit; never throws.
    Public Function Request(op As String, fields As IDictionary(Of String, String), limit As TimeSpan,
                            Optional progress As Action(Of Long, Long) = Nothing,
                            Optional token As CancellationToken = Nothing) As AddonReply
        Dim payload As New JsonObject()
        If fields IsNot Nothing Then
            For Each kv In fields
                payload(kv.Key) = kv.Value
            Next
        End If
        Return RequestJson(op, payload, limit, progress, token)
    End Function

    ' Sends one request with structured JSON fields and waits within the limit; never throws.
    Public Function RequestJson(op As String, payload As JsonObject, limit As TimeSpan,
                                Optional progress As Action(Of Long, Long) = Nothing,
                                Optional token As CancellationToken = Nothing) As AddonReply
        Dim effective = If(limit > TimeSpan.Zero, limit, EffectiveLimit())
        Dim problem As String = Nothing
        Dim p = Ensure(problem)
        If p Is Nothing Then
            _lastProblem = problem
            Return New AddonReply() With {.Problem = problem, .StartFailed = True, .ProblemCode = "addon.start"}
        End If
        Dim id = Interlocked.Increment(_nextId)
        Dim msg = AddonChannel.Message(id, op)
        If payload IsNot Nothing Then
            For Each kv In payload
                msg(kv.Key) = If(kv.Value Is Nothing, Nothing, kv.Value.DeepClone())
            Next
        End If
        Dim waiting As New Pending() With {.Progress = progress, .Owner = p}
        _pending(id) = waiting
        Try
            If Not Send(p, msg) Then
                Dim stopped = Texts("stopped")
                _lastProblem = stopped
                Return New AddonReply() With {.Problem = stopped, .Crashed = True, .ProblemCode = "addon.stopped"}
            End If
            Dim watch = Stopwatch.StartNew()
            Dim stopSent = False
            Do Until waiting.Done.Task.Wait(50)
                If token.IsCancellationRequested AndAlso Not stopSent Then
                    Dim stopMsg = AddonChannel.Message(Interlocked.Increment(_nextId), "stop")
                    stopMsg("target") = id
                    Send(p, stopMsg)
                    stopSent = True
                End If
                If watch.Elapsed > effective Then
                    Kill(p)
                    Interlocked.Increment(_timeouts)
                    Dim words = String.Format(Texts("timeout"), _def.Name, CInt(Math.Ceiling(effective.TotalSeconds)))
                    _lastProblem = words
                    Return New AddonReply() With {.TimedOut = True, .Problem = words, .ProblemCode = "addon.timeout"}
                End If
            Loop
            Dim answer = waiting.Done.Task.Result
            If answer Is Nothing Then
                Dim words = String.Format(Texts("died"), _def.Name)
                _lastProblem = words
                If waiting.ExitCode.HasValue Then _lastExitCode = waiting.ExitCode
                Return New AddonReply() With {.Problem = words, .Crashed = True, .ExitCode = waiting.ExitCode, .ProblemCode = "addon.died"}
            End If
            If AddonChannel.VersionOf(answer) <> AddonChannel.Version Then
                Kill(p)
                Dim words = String.Format(Texts("version"), _def.Name)
                _lastProblem = words
                Return New AddonReply() With {.Problem = words, .VersionMismatch = True, .ProblemCode = "addon.version"}
            End If
            Dim ok = False
            Try
                ok = answer("ok").GetValue(Of Boolean)()
            Catch
            End Try
            If Not ok Then
                Dim words = If(answer("error")?.ToString(), "")
                ' An add-on may name a text key (FILEDO-0450): the window says it in its own language.
                Dim code = answer("code")?.ToString()
                If Not String.IsNullOrEmpty(code) Then
                    Dim said = CommanderText.T(code)
                    If said <> code Then words = said
                End If
                If words.Length = 0 Then words = String.Format(Texts("failed"), _def.Name)
                _lastProblem = words
                Return New AddonReply() With {.Answer = answer, .Problem = words, .ProblemCode = code}
            End If
            _lastProblem = Nothing
            Return New AddonReply() With {.Answer = answer}
        Finally
            _pending.TryRemove(id, Nothing)
        End Try
    End Function

    Public Function List(inner As String, token As CancellationToken, ByRef problem As String) As List(Of AddonItem)
        Dim reply = Request("list", New Dictionary(Of String, String) From {{"path", inner}}, EffectiveLimit(), Nothing, token)
        problem = reply.Problem
        If Not reply.Ok Then Return Nothing
        Dim items As New List(Of AddonItem)()
        Dim rows = TryCast(reply.Answer("items"), JsonArray)
        If rows Is Nothing Then Return items
        For Each r In rows
            Try
                Dim ticks = If(r("modified") Is Nothing, 0L, r("modified").GetValue(Of Long)())
                items.Add(New AddonItem() With {
                    .Name = r("name").ToString(),
                    .Size = If(r("size") Is Nothing, 0L, r("size").GetValue(Of Long)()),
                    .Modified = If(ticks > 0, DateTime.FromFileTimeUtc(ticks).ToLocalTime(), DateTime.MinValue),
                    .IsFolder = r("folder") IsNot Nothing AndAlso r("folder").GetValue(Of Boolean)()})
            Catch
                ' A malformed row is left out; the rest of the list still shows.
            End Try
        Next
        Return items
    End Function

    Private Function Ensure(ByRef problem As String) As Process
        SyncLock _gate
            If _process IsNot Nothing AndAlso Not _process.HasExited Then Return _process
            DropProcess()
            If Not _def.IsBuiltIn Then
                If Not AddonPolicy.IsExternalAddonsAllowed() Then
                    problem = AddonPolicy.ExternalAddonsBlockedReason()
                    Return Nothing
                End If
                If AddonPolicy.IsDisallowedPluginBinary(_def.Program) Then
                    problem = AddonPolicy.DisallowedPluginReason(_def.Program)
                    Return Nothing
                End If
            End If
            Dim info As New ProcessStartInfo(_def.Program) With {
                .UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardInput = True,
                .RedirectStandardOutput = True, .RedirectStandardError = True,
                .StandardOutputEncoding = New UTF8Encoding(False), .StandardInputEncoding = New UTF8Encoding(False)}
            If Not String.IsNullOrEmpty(_def.WorkingDirectory) AndAlso Directory.Exists(_def.WorkingDirectory) Then
                info.WorkingDirectory = _def.WorkingDirectory
            End If
            For Each a In _def.Arguments
                info.ArgumentList.Add(a)
            Next
            Dim p As Process
            Try
                p = Process.Start(info)
            Catch
                problem = String.Format(Texts("start"), _def.Name)
                Return Nothing
            End Try
            If p Is Nothing Then
                problem = String.Format(Texts("start"), _def.Name)
                Return Nothing
            End If
            Dim pid = 0
            Try
                pid = p.Id
            Catch
            End Try
            _process = p
            _processId = pid
            Interlocked.Increment(_starts)
            Dim reader As New Thread(Sub() ReadAnswers(p, pid)) With {.IsBackground = True, .Name = "addon-" & _def.Id}
            reader.Start()
            Dim drain As New Thread(Sub()
                                        Try
                                            p.StandardError.ReadToEnd()
                                        Catch
                                        End Try
                                    End Sub) With {.IsBackground = True}
            drain.Start()
            Return p
        End SyncLock
    End Function

    Private Function Send(p As Process, msg As JsonObject) As Boolean
        Try
            SyncLock _gate
                p.StandardInput.WriteLine(msg.ToJsonString())
                p.StandardInput.Flush()
            End SyncLock
            Return True
        Catch
            Return False
        End Try
    End Function

    Private Sub ReadAnswers(p As Process, pid As Integer)
        Try
            Do
                Dim line = p.StandardOutput.ReadLine()
                If line Is Nothing Then Exit Do
                Dim node As JsonNode = Nothing
                Try
                    node = JsonNode.Parse(line)
                Catch
                    Continue Do
                End Try
                Dim id As Long
                Try
                    id = node("id").GetValue(Of Long)()
                Catch
                    Continue Do
                End Try
                Dim waiting As Pending = Nothing
                If Not _pending.TryGetValue(id, waiting) Then Continue Do
                Dim progress = node("progress")
                If progress IsNot Nothing Then
                    Try
                        waiting.Progress?.Invoke(progress("done").GetValue(Of Long)(), progress("total").GetValue(Of Long)())
                    Catch
                    End Try
                    Continue Do
                End If
                waiting.Done.TrySetResult(node)
            Loop
        Catch
        End Try
        Dim intentional = (pid <> 0 AndAlso _intentionalStops.TryRemove(pid, Nothing))
        Dim exitCode As Integer? = Nothing
        If Not intentional Then
            Try
                p.WaitForExit(200)
                If p.HasExited Then exitCode = p.ExitCode
            Catch
            End Try
            If exitCode.HasValue Then _lastExitCode = exitCode
            Interlocked.Increment(_crashes)
        End If
        ' The add-on ended: every request still waiting on this copy ends with "died". A request already sent
        ' to the next copy stays (FILEDO-1478: a stopped copy's end comes after the next one started).
        For Each kv In _pending
            If kv.Value.Owner Is p Then
                kv.Value.DiedUnexpectedly = Not intentional
                kv.Value.ExitCode = exitCode
                kv.Value.Done.TrySetResult(Nothing)
            End If
        Next
    End Sub

    ' Stops the given copy; a newer one, started meanwhile by another request, is left running.
    Private Sub Kill(p As Process)
        SyncLock _gate
            If _process Is p Then DropProcess()
        End SyncLock
    End Sub

    Private Sub DropProcess()
        If _process Is Nothing Then Return
        If _processId <> 0 Then _intentionalStops(_processId) = 1
        Try
            If Not _process.HasExited Then _process.Kill(True)
        Catch
        End Try
        Try
            _process.Dispose()
        Catch
        End Try
        _process = Nothing
        _processId = 0
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        SyncLock _gate
            DropProcess()
        End SyncLock
    End Sub

    ' The plain messages (English; the window shows them through its note).
    Friend Shared Function Texts(key As String) As String
        Select Case key
            Case "timeout" : Return "{0} did not answer within {1} s and was stopped. It starts again on the next request."
            Case "died" : Return "{0} stopped working. It starts again on the next request."
            Case "start" : Return "{0} could not be started."
            Case "version" : Return "{0} speaks another version of the add-on channel."
            Case "failed" : Return "{0} could not do this."
            Case Else : Return "The add-on stopped working."
        End Select
    End Function
End Class

' Add-on places in the panels: "\\filedo.places\addons\<id>\<folder inside>". Tabs, history, the path
' line and ".." work as for the other places (FILEDO-0444); another program gets a temporary copy
' through VirtualItems (FILEDO-0432).
Public NotInheritable Class AddonPlace
    Implements IVirtualSource

    Public Const Root As String = "\\filedo.places\addons"
    Public Shared ReadOnly Current As New AddonPlace()

    Shared Sub New()
        VirtualItems.Sources.Add(Current)
    End Sub

    Public Shared Function IsAddonPath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso folder.StartsWith(Root & "\", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function PathOf(id As String, Optional inner As String = "") As String
        Dim p = Root & "\" & id
        Return If(String.IsNullOrEmpty(inner), p, p & "\" & inner.Replace("/"c, "\"c))
    End Function

    ' The add-on id and the folder inside it ("/" between names, "" at its top).
    Public Shared Function Split(folder As String, ByRef id As String, ByRef inner As String) As Boolean
        id = Nothing
        inner = ""
        If Not IsAddonPath(folder) Then Return False
        Dim rest = folder.Substring(Root.Length + 1).Trim("\"c)
        If rest.Length = 0 Then Return False
        Dim slash = rest.IndexOf("\"c)
        id = If(slash < 0, rest, rest.Substring(0, slash))
        inner = If(slash < 0, "", rest.Substring(slash + 1).Replace("\"c, "/"c))
        Return True
    End Function

    Public Function Owns(folder As String) As Boolean Implements IVirtualSource.Owns
        Return IsAddonPath(folder)
    End Function

    Public Shared Function Read(folder As String, token As CancellationToken) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)() From {PanelItem.Parent()}
        Dim id As String = Nothing, inner As String = Nothing
        Dim host = If(Split(folder, id, inner), AddonRegistry.HostOf(id), Nothing)
        If host Is Nothing Then Return New FolderReader.Result(folder, items, 3, watch.Elapsed)
        Dim problem As String = Nothing
        Dim rows = host.List(inner, token, problem)
        If rows Is Nothing Then
            LastProblem = problem
            Return New FolderReader.Result(folder, items, 2, watch.Elapsed) With {.Problem = problem}
        End If
        For Each r In rows
            items.Add(New PanelItem(r.Name, r.Size, r.Modified, r.IsFolder,
                                    If(r.IsFolder, FileAttributes.Directory, FileAttributes.Normal)))
        Next
        Return New FolderReader.Result(folder, items, 0, watch.Elapsed)
    End Function

    ' The plain words of the last list that did not end well (for the panel's note).
    Public Shared Property LastProblem As String

    Public Function CopyOut(folder As String, name As String, target As String) As String Implements IVirtualSource.CopyOut
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return Nothing
        Dim host = AddonRegistry.HostOf(id)
        If host Is Nothing Then Return Nothing
        Dim local = Path.Combine(target, name)
        Dim reply = host.Request("read", New Dictionary(Of String, String) From {
            {"path", Places.EntryOf(inner, name)}, {"file", local}}, host.EffectiveLimit())
        Return If(reply.Ok AndAlso File.Exists(local), local, Nothing)
    End Function
End Class

' A copy to or from an add-on place as a job: off the screen thread, file by file with progress, with a
' stop; each file has the host's time limit. Out of an add-on the files land in the destination folder;
' into one each local file is handed over.
Public NotInheritable Class AddonTransfer
    Public Property Done As Integer
    Public Property Total As Integer
    Public Property BytesDone As Long
    Public Property BytesTotal As Long
    Public ReadOnly Property Problems As New List(Of String)()
    Public Event Progressed As EventHandler

    Private Sub Report(doneNow As Long, totalNow As Long)
        BytesDone = doneNow
        BytesTotal = totalNow
        RaiseEvent Progressed(Me, EventArgs.Empty)
    End Sub

    ' The items that came through whole ("docs/a.jpg"), so a job that ends early names what was copied.
    Public ReadOnly Property Copied As New List(Of String)()

    ' Out of the add-on: files and whole folders (walked through the add-on's list) into destination.
    Public Function CopyOut(id As String, inner As String, names As IList(Of String), destination As String,
                            token As CancellationToken) As Boolean
        Dim host = AddonRegistry.HostOf(id)
        If host Is Nothing Then Return False
        Dim files As New List(Of Tuple(Of String, String))()
        Dim problem As String = Nothing
        Dim here = host.List(inner, token, problem)
        For Each n In names
            If token.IsCancellationRequested Then Exit For
            Dim entry = Places.EntryOf(inner, n)
            Dim item = here?.FirstOrDefault(Function(i) String.Equals(i.Name, n, StringComparison.OrdinalIgnoreCase))
            If item IsNot Nothing AndAlso item.IsFolder Then
                CollectFolder(host, entry, Path.Combine(destination, n), files, token)
            Else
                files.Add(Tuple.Create(entry, Path.Combine(destination, n)))
            End If
        Next
        Total = files.Count
        For Each f In files
            If token.IsCancellationRequested Then Exit For
            Dim reply = host.Request("read", New Dictionary(Of String, String) From {{"path", f.Item1}, {"file", f.Item2}},
                                     host.EffectiveLimit(), AddressOf Report, token)
            If reply.Ok Then
                Done += 1
                Copied.Add(f.Item1)
            Else
                Problems.Add(Path.GetFileName(f.Item2) & ": " & reply.Problem)
            End If
            RaiseEvent Progressed(Me, EventArgs.Empty)
        Next
        Return Problems.Count = 0 AndAlso Done = Total
    End Function

    ' A folder is made locally and its list walked down.
    Private Sub CollectFolder(host As AddonHost, entry As String, local As String,
                              files As List(Of Tuple(Of String, String)), token As CancellationToken)
        Directory.CreateDirectory(local)
        Dim problem As String = Nothing
        Dim rows = host.List(entry, token, problem)
        If rows Is Nothing Then
            Problems.Add(entry & ": " & problem)
            Return
        End If
        For Each r In rows
            If token.IsCancellationRequested Then Return
            If r.IsFolder Then
                CollectFolder(host, entry & "/" & r.Name, Path.Combine(local, r.Name), files, token)
            Else
                files.Add(Tuple.Create(entry & "/" & r.Name, Path.Combine(local, r.Name)))
            End If
        Next
    End Sub

    ' Into the add-on: files, and folders made there with their files inside.
    Public Function CopyIn(items As IList(Of String), id As String, inner As String, token As CancellationToken) As Boolean
        Dim host = AddonRegistry.HostOf(id)
        If host Is Nothing Then Return False
        Dim files As New List(Of Tuple(Of String, String))()
        Dim folders As New List(Of String)()
        For Each it In items
            Dim entry = Places.EntryOf(inner, Path.GetFileName(it.TrimEnd("\"c)))
            If Directory.Exists(it) Then
                folders.Add(entry)
                For Each d In Directory.EnumerateDirectories(it, "*", SearchOption.AllDirectories)
                    folders.Add(entry & "/" & Path.GetRelativePath(it, d).Replace("\"c, "/"c))
                Next
                For Each f In Directory.EnumerateFiles(it, "*", SearchOption.AllDirectories)
                    files.Add(Tuple.Create(f, entry & "/" & Path.GetRelativePath(it, f).Replace("\"c, "/"c)))
                Next
            Else
                files.Add(Tuple.Create(it, entry))
            End If
        Next
        Total = files.Count
        For Each folder In folders
            If token.IsCancellationRequested Then Exit For
            Dim made = host.Request("mkdir", New Dictionary(Of String, String) From {{"path", folder}}, host.EffectiveLimit(), Nothing, token)
            If Not made.Ok Then Problems.Add(folder & ": " & made.Problem)
        Next
        For Each f In files
            If token.IsCancellationRequested Then Exit For
            Dim reply = host.Request("write", New Dictionary(Of String, String) From {{"path", f.Item2}, {"file", f.Item1}},
                                     host.EffectiveLimit(), AddressOf Report, token)
            If reply.Ok Then
                Done += 1
                Copied.Add(f.Item2)
            Else
                Problems.Add(Path.GetFileName(f.Item1) & ": " & reply.Problem)
            End If
            RaiseEvent Progressed(Me, EventArgs.Empty)
        Next
        Return Problems.Count = 0 AndAlso Done = Total
    End Function
End Class
