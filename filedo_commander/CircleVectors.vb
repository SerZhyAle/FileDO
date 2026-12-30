Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' Catalog conformance replay for DEVICE-EXCHANGE 1.57 section 79 (items JW, JX, JY, JZ),
' REMOTE-CONTROL 0.41 cases R50-R53 (consumer leg), and WINDOW.md 0.41 case W38 (FILEDO-2049).
' Follows the ClipboardVectors.vb pattern: skips cleanly if P:/Contracts is absent on a non-dev PC,
' and replays directly against the vendored Sza.ExchangeKit.Core / Sza.ExchangeKit assemblies plus
' Commander's read model (ExchangeCircle.BuildMyDevicesSnapshot / ExchangeLink.ChooseMode).
'
' Note: The exchange-server role of item JZ / case R53 (olderBuildEnroll server record retention)
' is NOT APPLICABLE to FileDO because FileDO ships no exchange server (dev/contracts/DEVICE-EXCHANGE.md
' role is Windows consumer only; exchange-server retention is tracked in fms-lite:FMSWIN-1543).
'
' Sza.ExchangeKit.Core does not list filedo_commander in InternalsVisibleTo, so the kit's internal
' replay types and methods are invoked via System.Reflection on the already-loaded assemblies.
Friend Module CircleVectors

    Public Const BehindAndHandoverPath As String = "P:/Contracts/device-exchange/vectors/circle-v1/07-behind-and-handover.json"
    Public Const TestDevicesPath As String = "P:/Contracts/device-exchange/vectors/circle-v1/00-test-devices.json"

    Private Const AnyStatic As BindingFlags = BindingFlags.Public Or BindingFlags.NonPublic Or BindingFlags.Static
    Private Const AnyInstance As BindingFlags = BindingFlags.Public Or BindingFlags.NonPublic Or BindingFlags.Instance

    Private Function CoreAsm() As Assembly
        Return GetType(RemoteControlJudge).Assembly
    End Function

    Private Function KitAsm() As Assembly
        Return GetType(ExchangeKitClient).Assembly
    End Function

    Private Function GetTypeRequired(asm As Assembly, fullName As String) As Type
        Dim t = asm.GetType(fullName, throwOnError:=False)
        If t Is Nothing Then Throw New MissingMemberException("Missing type " & fullName & " in " & asm.GetName().Name)
        Return t
    End Function

    Private Function GetMethodRequired(type As Type, name As String, flags As BindingFlags, paramCount As Integer) As MethodInfo
        Dim found = type.GetMethods(flags).Where(Function(m) String.Equals(m.Name, name, StringComparison.Ordinal) AndAlso m.GetParameters().Length = paramCount).ToList()
        If found.Count <> 1 Then
            Throw New MissingMemberException("Expected 1 method " & type.FullName & "." & name & "(" & paramCount.ToString() & "), found " & found.Count.ToString())
        End If
        Return found(0)
    End Function

    Private Function GetMember(obj As Object, name As String) As Object
        Dim t = obj.GetType()
        Dim p = t.GetProperty(name, AnyInstance)
        If p IsNot Nothing Then Return p.GetValue(obj)
        Dim f = t.GetField(name, AnyInstance)
        If f IsNot Nothing Then Return f.GetValue(obj)
        Throw New MissingMemberException("Missing member " & t.FullName & "." & name)
    End Function

    Private Sub DisposeIfNeeded(obj As Object)
        Dim d = TryCast(obj, IDisposable)
        If d IsNot Nothing Then d.Dispose()
    End Sub

    Private Function DecodeB64U(text As String, expectedLen As Integer) As Byte()
        Dim cryptoType = GetTypeRequired(CoreAsm(), "ExchangeCircleCrypto")
        Dim m = GetMethodRequired(cryptoType, "TryDecodeBase64Url", AnyStatic, 3)
        Dim args = New Object() {text, expectedLen, Nothing}
        If Not CBool(m.Invoke(Nothing, args)) Then Throw New FormatException("Invalid base64url(" & expectedLen.ToString() & ")")
        Return DirectCast(args(2), Byte())
    End Function

    Private Function DecodeHex(hex As String) As Byte()
        If String.IsNullOrEmpty(hex) OrElse (hex.Length Mod 2) <> 0 Then Throw New FormatException("Invalid hex key")
        Dim bytes(hex.Length \ 2 - 1) As Byte
        For i = 0 To bytes.Length - 1
            bytes(i) = Convert.ToByte(hex.Substring(i * 2, 2), 16)
        Next
        Return bytes
    End Function

    Private Function BuildDeviceRecord(el As JsonElement, Optional overrideCaps As IEnumerable(Of String) = Nothing,
                                       Optional overrideKem As String = Nothing,
                                       Optional overrideCircleRaw As String = Nothing,
                                       Optional deviceName As String = Nothing) As Object
        Dim obj As New JsonObject()
        obj("deviceId") = el.GetProperty("deviceId").GetString()
        obj("deviceName") = If(deviceName, el.GetProperty("name").GetString())
        obj("product") = "fms-windows"
        obj("productVersion") = "1.0"
        obj("platform") = "windows"
        obj("roles") = New JsonArray("resource-consumer")
        Dim online = True
        Dim onlineEl As JsonElement = Nothing
        If el.TryGetProperty("online", onlineEl) Then online = onlineEl.GetBoolean()
        obj("presence") = If(online, "online", "offline")
        obj("lastSeen") = "2026-12-29T16:00:00Z"

        Dim caps As New JsonArray()
        If overrideCaps IsNot Nothing Then
            For Each c In overrideCaps
                caps.Add(c)
            Next
        Else
            For Each c In el.GetProperty("capabilities").EnumerateArray()
                caps.Add(c.GetString())
            Next
        End If
        obj("capabilities") = caps

        If overrideKem IsNot Nothing Then
            Dim e2eObj As New JsonObject()
            e2eObj("v") = 1
            e2eObj("kem") = overrideKem
            obj("e2eKey") = e2eObj
        Else
            Dim keyEl As JsonElement = Nothing
            If el.TryGetProperty("e2eKey", keyEl) AndAlso keyEl.ValueKind = JsonValueKind.Object Then
                obj("e2eKey") = JsonNode.Parse(keyEl.GetRawText())
            End If
        End If

        Dim circleType = GetTypeRequired(CoreAsm(), "ExchangeCircleRecord")
        Dim mCircleTryRead = GetMethodRequired(circleType, "TryRead", AnyStatic, 2)
        If overrideCircleRaw IsNot Nothing Then
            If overrideCircleRaw.Length > 0 Then
                Using circleDoc = JsonDocument.Parse(overrideCircleRaw)
                    Dim cArgs = New Object() {circleDoc.RootElement, Nothing}
                    If Not CBool(mCircleTryRead.Invoke(Nothing, cArgs)) Then Throw New FormatException("Invalid circle record")
                    obj("circle") = JsonNode.Parse(overrideCircleRaw)
                End Using
            End If
        Else
            Dim circleEl As JsonElement = Nothing
            If el.TryGetProperty("circle", circleEl) AndAlso circleEl.ValueKind = JsonValueKind.Object Then
                Dim cArgs = New Object() {circleEl, Nothing}
                If Not CBool(mCircleTryRead.Invoke(Nothing, cArgs)) Then Throw New FormatException("Invalid circle record")
                obj("circle") = JsonNode.Parse(circleEl.GetRawText())
            End If
        End If

        Dim readerType = GetTypeRequired(CoreAsm(), "ExchangeRecordReader")
        Dim mTryReadDev = GetMethodRequired(readerType, "TryReadDevice", AnyStatic, 2)
        Dim rArgs = New Object() {obj.ToJsonString(), Nothing}
        If Not CBool(mTryReadDev.Invoke(Nothing, rArgs)) Then Throw New FormatException("Invalid device record JSON")
        Return rArgs(1)
    End Function

    Private Function BuildSnapshot(devices As List(Of Object)) As Object
        Dim devType = GetTypeRequired(CoreAsm(), "ExchangeDeviceRecord")
        Dim resType = GetTypeRequired(CoreAsm(), "ExchangeResourceRecord")
        Dim bcastType = GetTypeRequired(CoreAsm(), "ExchangeBroadcastRecord")
        Dim snapType = GetTypeRequired(CoreAsm(), "ExchangeDirectorySnapshot")
        Dim devArr = Array.CreateInstance(devType, devices.Count)
        For i = 0 To devices.Count - 1
            devArr.SetValue(devices(i), i)
        Next
        Dim emptyRes = Array.CreateInstance(resType, 0)
        Dim emptyBcast = Array.CreateInstance(bcastType, 0)
        Return Activator.CreateInstance(snapType, New Object() {CLng(1), devArr, emptyRes, emptyBcast, Nothing})
    End Function

    Private Function CreateLocalState(circleId As String, secretBytes As Byte(), epoch As UInteger, removedIds As List(Of String)) As Object
        Dim stateType = GetTypeRequired(CoreAsm(), "ExchangeCircleState")
        Dim mTryCreate = GetMethodRequired(stateType, "TryCreate", AnyStatic, 9)
        Dim args = New Object() {circleId, secretBytes, epoch, "", removedIds, Nothing, Nothing, 0UI, Nothing}
        If Not CBool(mTryCreate.Invoke(Nothing, args)) Then Throw New FormatException("Invalid local circle state")
        Return args(5)
    End Function

    Private Function NewMemoryTrustStore() As Object
        Return Activator.CreateInstance(GetTypeRequired(CoreAsm(), "ExchangeMemorySealedTrustStore"))
    End Function

    Private Function NewMemoryCircleStore() As Object
        Return Activator.CreateInstance(GetTypeRequired(CoreAsm(), "ExchangeMemoryCircleStore"))
    End Function

    Private Function MapClassifiedDevices(classified As Object) As List(Of ExchangeCircleDeviceInfo)
        Dim mapped As New List(Of ExchangeCircleDeviceInfo)()
        For Each item In DirectCast(classified, IEnumerable)
            Dim dev = ExchangeCircleDeviceInfo.FromKit(DirectCast(item, ExchangeKitMyDevice))
            If dev IsNot Nothing Then mapped.Add(dev)
        Next
        Return mapped
    End Function

    Private Function FindDeviceElement(doc00 As JsonDocument, deviceId As String) As JsonElement
        For Each d In doc00.RootElement.GetProperty("devices").EnumerateArray()
            If String.Equals(d.GetProperty("deviceId").GetString(), deviceId, StringComparison.Ordinal) Then Return d
        Next
        Throw New InvalidOperationException("Device not found in 00-test-devices.json: " & deviceId)
    End Function

    ' Replays behind.cases (C17/C19, R50/R52) against CheckFallenOut, ClassifyMyDevices, and Commander's read model.
    Friend Function RunBehind(vector07Json As String, ByRef count As Integer) As List(Of String)
        Dim bad As New List(Of String)()
        count = 0
        Dim mCheck = GetMethodRequired(GetTypeRequired(CoreAsm(), "ExchangeCircleLocalRepair"), "CheckFallenOut", AnyStatic, 5)
        Dim mClassify = GetMethodRequired(KitAsm().GetType("ExchangeKitClient", throwOnError:=True), "ClassifyMyDevices", AnyStatic, 6)

        Using doc07 = JsonDocument.Parse(vector07Json)
            Dim root = doc07.RootElement
            Dim circleId = root.GetProperty("circleId").GetString()
            Dim scopeBytes = Encoding.UTF8.GetBytes(root.GetProperty("scopeBytesUtf8").GetString())
            Dim cases = root.GetProperty("behind").GetProperty("cases")
            If cases.GetArrayLength() <> 6 Then bad.Add("behind.cases count expected 6, got " & cases.GetArrayLength().ToString())

            For Each c In cases.EnumerateArray()
                count += 1
                Dim name = c.GetProperty("name").GetString()
                Dim localDeviceId = c.GetProperty("localDeviceId").GetString()
                Dim localEpoch = c.GetProperty("localEpoch").GetUInt32()
                Dim localSecret = DecodeB64U(c.GetProperty("localCircleSecret").GetString(), 32)
                Dim removedIds As New List(Of String)()
                For Each r In c.GetProperty("localRemovedDeviceIds").EnumerateArray()
                    removedIds.Add(r.GetString())
                Next
                Dim devices As New List(Of Object)()
                For Each d In c.GetProperty("directory").EnumerateArray()
                    devices.Add(BuildDeviceRecord(d))
                Next
                Dim snap = BuildSnapshot(devices)
                Dim trust = NewMemoryTrustStore()
                Dim localState = CreateLocalState(circleId, localSecret, localEpoch, removedIds)
                Try
                    Dim check = mCheck.Invoke(Nothing, New Object() {localState, scopeBytes, snap, localDeviceId, trust})
                    Dim exp = c.GetProperty("expected")
                    Dim expVerified = exp.GetProperty("verifiedPeersAtLocalEpoch").GetInt32()
                    Dim expBehind = exp.GetProperty("behind").GetBoolean()
                    Dim expRelink = exp.GetProperty("relinkNote").GetBoolean()
                    Dim expMayGive = exp.GetProperty("mayGiveSecret").GetBoolean()

                    Dim actVerified = CInt(GetMember(check, "VerifiedPeersAtLocalEpoch"))
                    Dim actBehind = CBool(GetMember(check, "IsFallenOut"))
                    Dim actRelink = CBool(GetMember(check, "ShowRelinkNote"))
                    Dim actMayGive = CBool(GetMember(check, "MayGiveSecret"))
                    Dim actHighest = CUInt(GetMember(check, "HighestPeerEpoch"))

                    If actVerified <> expVerified Then bad.Add(name & ": verifiedPeersAtLocalEpoch expected " & expVerified.ToString() & " got " & actVerified.ToString())
                    If actBehind <> expBehind Then bad.Add(name & ": behind expected " & expBehind.ToString() & " got " & actBehind.ToString())
                    If actRelink <> expRelink Then bad.Add(name & ": relinkNote expected " & expRelink.ToString() & " got " & actRelink.ToString())
                    If actMayGive <> expMayGive Then bad.Add(name & ": mayGiveSecret expected " & expMayGive.ToString() & " got " & actMayGive.ToString())

                    Dim classified = mClassify.Invoke(Nothing, New Object() {snap, localDeviceId, localState, scopeBytes, trust, True})
                    Dim mapped = MapClassifiedDevices(classified)
                    Dim status As New ExchangeCircleStatusInfo With {.EntryId = "vec", .IsActive = True, .CircleId = circleId, .Epoch = localEpoch}
                    Dim health As New ExchangeCircleHealthInfo With {
                        .EntryId = "vec",
                        .IsCircleActive = True,
                        .IsBehind = actBehind,
                        .ShowRelinkNote = actRelink,
                        .MayGiveSecret = actMayGive,
                        .LocalEpoch = localEpoch,
                        .HighestPeerEpoch = actHighest,
                        .VerifiedPeersAtLocalEpoch = actVerified
                    }
                    Dim cmdSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, status, mapped, True, False, health)
                    Dim approver As ExchangeCircleDeviceInfo = Nothing
                    Dim chosenMode = ExchangeLink.ChooseMode(cmdSnap, approver)
                    Dim expectedMode = If(expBehind, ExchangeLinkMode.JoinByLink, ExchangeLinkMode.Invite)
                    If cmdSnap.IsBehind <> expBehind OrElse cmdSnap.ShowRelinkNote <> expRelink OrElse cmdSnap.MayGiveSecret <> expMayGive Then
                        bad.Add(name & ": Commander MyDevicesSnapshot health mismatch")
                    End If
                    If cmdSnap.LinkedMembers.Count <> expVerified Then
                        bad.Add(name & ": Commander LinkedMembers.Count expected " & expVerified.ToString() & " got " & cmdSnap.LinkedMembers.Count.ToString())
                    End If
                    If chosenMode <> expectedMode Then
                        bad.Add(name & ": ChooseMode expected " & expectedMode.ToString() & " got " & chosenMode.ToString())
                    End If
                Finally
                    DisposeIfNeeded(localState)
                End Try
            Next
        End Using
        Return bad
    End Function

    ' Replays handover.orders (C18, R51) against OpenJoinBox, SelectBestLocalJoinReply, and VerifyAndCommitLocalJoin.
    Friend Function RunHandover(vector07Json As String, devices00Json As String, ByRef count As Integer) As List(Of String)
        Dim bad As New List(Of String)()
        count = 0
        Dim keyType = GetTypeRequired(CoreAsm(), "ExchangeDeviceKey")
        Dim boxType = GetTypeRequired(CoreAsm(), "ExchangeSealedBox")
        Dim replyType = GetTypeRequired(CoreAsm(), "ExchangeCircleLocalJoinReply")
        Dim boxesType = GetTypeRequired(CoreAsm(), "ExchangeCircleBoxes")
        Dim clientType = GetTypeRequired(CoreAsm(), "ExchangeCircleLocalHandoverClient")
        Dim trustType = GetTypeRequired(CoreAsm(), "ExchangeMemorySealedTrustStore")

        Dim mFromPriv = GetMethodRequired(keyType, "FromPrivateScalar", AnyStatic, 1)
        Dim mBoxTryRead = GetMethodRequired(boxType, "TryRead", AnyStatic, 2)
        Dim mOpenJoin = GetMethodRequired(boxesType, "OpenJoinBox", AnyStatic, 6)
        Dim mSelectBest = GetMethodRequired(clientType, "SelectBestLocalJoinReply", AnyStatic, 9)
        Dim mVerifyCommit = GetMethodRequired(clientType, "VerifyAndCommitLocalJoin", AnyStatic, 7)
        Dim mTrustTryGet = GetMethodRequired(trustType, "TryGet", AnyInstance, 2)

        Using doc07 = JsonDocument.Parse(vector07Json), doc00 = JsonDocument.Parse(devices00Json)
            Dim scopeText = doc07.RootElement.GetProperty("scopeBytesUtf8").GetString()
            Dim scopeBytes = Encoding.UTF8.GetBytes(scopeText)
            Dim handover = doc07.RootElement.GetProperty("handover")
            Dim joinerId = handover.GetProperty("joinerDeviceId").GetString()
            Dim joinerEl = FindDeviceElement(doc00, joinerId)
            Dim joinerKey = mFromPriv.Invoke(Nothing, New Object() {DecodeHex(joinerEl.GetProperty("privateKey").GetString())})
            Try
                Dim devices As New List(Of Object)()
                For Each d In handover.GetProperty("directory").EnumerateArray()
                    devices.Add(BuildDeviceRecord(d))
                Next
                Dim snap = BuildSnapshot(devices)

                Dim answersByInviter As New Dictionary(Of String, Object)(StringComparer.Ordinal)
                For Each a In handover.GetProperty("answers").EnumerateArray()
                    Dim invId = a.GetProperty("inviterDeviceId").GetString()
                    Dim invKem = a.GetProperty("inviterKem").GetString()
                    Dim linkId = a.GetProperty("linkId").GetString()
                    Dim bArgs = New Object() {a.GetProperty("box"), Nothing}
                    If Not CBool(mBoxTryRead.Invoke(Nothing, bArgs)) Then
                        bad.Add("handover/box/" & invId & ": TryRead failed")
                        Continue For
                    End If
                    Dim box = bArgs(1)
                    Dim reply = Activator.CreateInstance(replyType, New Object() {linkId, invId, invKem, scopeText, box})
                    Dim lookup As Func(Of String, String) = Function(fromId) If(String.Equals(fromId, invId, StringComparison.Ordinal), invKem, Nothing)
                    Dim opened = mOpenJoin.Invoke(Nothing, New Object() {box, joinerId, joinerKey, linkId, invId, lookup})
                    Try
                        If Not CBool(GetMember(opened, "Succeeded")) Then
                            bad.Add("handover/open/" & invId & ": OpenJoinBox failed")
                        Else
                            Dim payload = GetMember(opened, "Payload")
                            Dim expClear = a.GetProperty("expectedClearPayload")
                            If CStr(GetMember(payload, "CircleId")) <> expClear.GetProperty("circleId").GetString() OrElse
                               CUInt(GetMember(payload, "Epoch")) <> expClear.GetProperty("epoch").GetUInt32() OrElse
                               CStr(GetMember(payload, "Method")) <> "local" OrElse
                               CStr(GetMember(payload, "Proof")) <> "" Then
                                bad.Add("handover/open/" & invId & ": decrypted clear payload mismatch")
                            End If
                        End If
                    Finally
                        DisposeIfNeeded(opened)
                    End Try
                    answersByInviter(invId) = reply
                Next

                Dim orders = handover.GetProperty("orders")
                If orders.GetArrayLength() <> 3 Then bad.Add("handover.orders count expected 3, got " & orders.GetArrayLength().ToString())
                Dim listType = GetType(List(Of )).MakeGenericType(replyType)
                For Each ord In orders.EnumerateArray()
                    count += 1
                    Dim name = ord.GetProperty("name").GetString()
                    Dim typedList = DirectCast(Activator.CreateInstance(listType), IList)
                    Dim firstInvId = ""
                    For Each invEl In ord.GetProperty("order").EnumerateArray()
                        Dim id = invEl.GetString()
                        If firstInvId.Length = 0 Then firstInvId = id
                        typedList.Add(answersByInviter(id))
                    Next

                    Dim pick = mSelectBest.Invoke(Nothing, New Object() {typedList, scopeBytes, joinerId, joinerKey, NewMemoryTrustStore(), snap, "", 0UI, Nothing})
                    Dim expInvEl = ord.GetProperty("expectedAcceptedInviterDeviceId")
                    If expInvEl.ValueKind = JsonValueKind.Null Then
                        If CBool(GetMember(pick, "Succeeded")) OrElse
                           GetMember(pick, "Outcome").ToString() <> "AllBehindDirectory" OrElse
                           GetMember(pick, "Reply") IsNot Nothing Then
                            bad.Add(name & ": expected AllBehindDirectory refusal with null reply")
                        End If
                        Dim refusedTrust = NewMemoryTrustStore()
                        Dim refusedStore = NewMemoryCircleStore()
                        Dim commitRefused = mVerifyCommit.Invoke(Nothing, New Object() {typedList(0), scopeBytes, joinerId, joinerKey, refusedTrust, refusedStore, snap})
                        Try
                            Dim exists = CBool(GetMethodRequired(refusedStore.GetType(), "Exists", AnyInstance, 0).Invoke(refusedStore, Nothing))
                            Dim pinnedScope = CStr(mTrustTryGet.Invoke(refusedTrust, New Object() {scopeText, firstInvId}))
                            Dim pinnedJoiner = CStr(mTrustTryGet.Invoke(refusedTrust, New Object() {joinerId, firstInvId}))
                            If CBool(GetMember(commitRefused, "Succeeded")) OrElse
                               GetMember(commitRefused, "Outcome").ToString() <> "BehindDirectory" OrElse
                               exists OrElse pinnedScope <> "" OrElse pinnedJoiner <> "" Then
                                bad.Add(name & ": expected BehindDirectory commit refusal with empty stores")
                            End If
                        Finally
                            DisposeIfNeeded(commitRefused)
                        End Try
                    Else
                        Dim expInv = expInvEl.GetString()
                        Dim expEpoch = ord.GetProperty("expectedEpoch").GetUInt32()
                        Dim pickedReply = GetMember(pick, "Reply")
                        If Not CBool(GetMember(pick, "Succeeded")) OrElse
                           pickedReply Is Nothing OrElse
                           CStr(GetMember(pickedReply, "InviterDeviceId")) <> expInv OrElse
                           CUInt(GetMember(pick, "Epoch")) <> expEpoch Then
                            bad.Add(name & ": expected accepted " & expInv & " at epoch " & expEpoch.ToString())
                            Continue For
                        End If
                        Dim okTrust = NewMemoryTrustStore()
                        Dim okStore = NewMemoryCircleStore()
                        Dim commitOk = mVerifyCommit.Invoke(Nothing, New Object() {pickedReply, scopeBytes, joinerId, joinerKey, okTrust, okStore, snap})
                        Try
                            Dim exists = CBool(GetMethodRequired(okStore.GetType(), "Exists", AnyInstance, 0).Invoke(okStore, Nothing))
                            Dim state = GetMember(commitOk, "State")
                            If Not CBool(GetMember(commitOk, "Succeeded")) OrElse
                               GetMember(commitOk, "Outcome").ToString() <> "Joined" OrElse
                               state Is Nothing OrElse CUInt(GetMember(state, "Epoch")) <> expEpoch OrElse
                               Not exists Then
                                bad.Add(name & ": expected Joined commit at epoch " & expEpoch.ToString())
                            End If
                        Finally
                            DisposeIfNeeded(commitOk)
                        End Try
                    End If
                Next
            Finally
                DisposeIfNeeded(joinerKey)
            End Try
        End Using
        Return bad
    End Function

    ' Replays olderBuildEnroll consumer expectations (C20/R53, item JZ).
    ' Server-side circle record retention is not applicable to FileDO (tracked in fms-lite:FMSWIN-1543).
    Friend Function RunOlderBuildEnroll(vector07Json As String, devices00Json As String, ByRef count As Integer) As List(Of String)
        Dim bad As New List(Of String)()
        count = 0
        Dim mCheck = GetMethodRequired(GetTypeRequired(CoreAsm(), "ExchangeCircleLocalRepair"), "CheckFallenOut", AnyStatic, 5)
        Dim mClassify = GetMethodRequired(KitAsm().GetType("ExchangeKitClient", throwOnError:=True), "ClassifyMyDevices", AnyStatic, 6)

        Using doc07 = JsonDocument.Parse(vector07Json), doc00 = JsonDocument.Parse(devices00Json)
            Dim circleId = doc07.RootElement.GetProperty("circleId").GetString()
            Dim scopeBytes = Encoding.UTF8.GetBytes(doc07.RootElement.GetProperty("scopeBytesUtf8").GetString())
            Dim obe = doc07.RootElement.GetProperty("olderBuildEnroll")
            Dim oldDevId = obe.GetProperty("deviceId").GetString()
            Dim otherMemberId = obe.GetProperty("otherMemberDeviceId").GetString()
            Dim oldDevEl = FindDeviceElement(doc00, oldDevId)
            Dim oldDevKem = oldDevEl.GetProperty("e2eKey").GetProperty("kem").GetString()
            Dim epoch1Secret = DecodeB64U(doc00.RootElement.GetProperty("circle").GetProperty("epoch1Secret").GetString(), 32)
            Dim steps = obe.GetProperty("steps")
            If steps.GetArrayLength() <> 3 Then bad.Add("olderBuildEnroll.steps count expected 3, got " & steps.GetArrayLength().ToString())

            Dim otherState = CreateLocalState(circleId, epoch1Secret, 1UI, New List(Of String)())
            Try
                For Each st In steps.EnumerateArray()
                    count += 1
                    Dim stepName = st.GetProperty("name").GetString()
                    Dim caps As New List(Of String)()
                    For Each capEl In st.GetProperty("capabilities").EnumerateArray()
                        caps.Add(capEl.GetString())
                    Next
                    Dim storedCircleEl = st.GetProperty("expectedStoredCircle")
                    Dim circleRaw = If(storedCircleEl.ValueKind = JsonValueKind.Object, storedCircleEl.GetRawText(), "")
                    Dim peerRec = BuildDeviceRecord(oldDevEl, caps, oldDevKem, circleRaw, stepName)
                    Dim snap = BuildSnapshot(New List(Of Object) From {peerRec})
                    Dim trust = NewMemoryTrustStore()

                    Dim check = mCheck.Invoke(Nothing, New Object() {otherState, scopeBytes, snap, otherMemberId, trust})
                    Dim actBehind = CBool(GetMember(check, "IsFallenOut"))
                    Dim actRelink = CBool(GetMember(check, "ShowRelinkNote"))
                    Dim actMayGive = CBool(GetMember(check, "MayGiveSecret"))
                    Dim expRelink = st.GetProperty("expectedRelinkNoteOnOtherMember").GetBoolean()
                    If actBehind OrElse actRelink <> expRelink OrElse Not actMayGive Then
                        bad.Add(stepName & ": unexpected CheckFallenOut result on other member")
                    End If

                    Dim classified = DirectCast(mClassify.Invoke(Nothing, New Object() {snap, otherMemberId, otherState, scopeBytes, trust, True}), IEnumerable)
                    Dim kitList = classified.Cast(Of ExchangeKitMyDevice)().ToList()
                    If kitList.Count <> 1 Then
                        bad.Add(stepName & ": expected 1 classified device, got " & kitList.Count.ToString())
                        Continue For
                    End If
                    Dim item = kitList(0)
                    Dim mapped = MapClassifiedDevices(kitList)
                    Dim status As New ExchangeCircleStatusInfo With {.EntryId = "vec", .IsActive = True, .CircleId = circleId, .Epoch = 1UI}
                    Dim health As New ExchangeCircleHealthInfo With {.EntryId = "vec", .IsCircleActive = True, .IsBehind = actBehind, .ShowRelinkNote = actRelink, .MayGiveSecret = actMayGive, .LocalEpoch = 1UI}
                    Dim cmdSnap = ExchangeCircle.BuildMyDevicesSnapshot(True, status, mapped, True, False, health)

                    Select Case stepName
                        Case "older-build-enrolls"
                            If item.Status <> ExchangeKitMyDeviceStatus.UpdateNeeded OrElse
                               Not item.InOwnCircleWithoutCapability OrElse
                               item.IsLinked OrElse item.CanReceiveFiles OrElse
                               cmdSnap.UpdateNeededDevices.Count <> 1 OrElse
                               cmdSnap.LinkedMembers.Count <> 0 OrElse
                               cmdSnap.ShowRelinkNote OrElse cmdSnap.IsBehind Then
                                bad.Add(stepName & ": expected UpdateNeeded with InOwnCircleWithoutCapability and no relink note")
                            End If
                        Case "newer-build-returns"
                            If item.Status <> ExchangeKitMyDeviceStatus.LinkedMember OrElse
                               item.InOwnCircleWithoutCapability OrElse
                               Not item.IsLinked OrElse
                               cmdSnap.LinkedMembers.Count <> 1 OrElse
                               cmdSnap.UpdateNeededDevices.Count <> 0 OrElse
                               cmdSnap.ShowRelinkNote Then
                                bad.Add(stepName & ": expected LinkedMember without relink note")
                            End If
                        Case "person-leaves"
                            If item.Status <> ExchangeKitMyDeviceStatus.UnlinkedAccountDevice OrElse
                               item.InOwnCircleWithoutCapability OrElse
                               item.IsLinked OrElse
                               cmdSnap.UnlinkedDevices.Count <> 1 OrElse
                               cmdSnap.LinkedMembers.Count <> 0 OrElse
                               cmdSnap.UpdateNeededDevices.Count <> 0 OrElse
                               cmdSnap.ShowRelinkNote Then
                                bad.Add(stepName & ": expected UnlinkedAccountDevice without relink note")
                            End If
                        Case Else
                            bad.Add("unexpected olderBuildEnroll step: " & stepName)
                    End Select
                Next
            Finally
                DisposeIfNeeded(otherState)
            End Try
        End Using
        Return bad
    End Function

End Module
