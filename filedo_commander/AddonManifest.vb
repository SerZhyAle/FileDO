Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions

' The four open add-on kinds supported by FileDO Commander M7 (FILEDO-1528).
' A NotInheritable Class (not a Module) so constants Place/Action never shadow locals in callers.
Public NotInheritable Class AddonKind
    Public Const Place As String = "place"
    Public Const Column As String = "column"
    Public Const Viewer As String = "viewer"
    Public Const Action As String = "action"

    Public Shared ReadOnly All As String() = {Place, Column, Viewer, Action}

    Private Sub New()
    End Sub

    Public Shared Function IsKnown(kind As String) As Boolean
        If String.IsNullOrWhiteSpace(kind) Then Return False
        Return All.Contains(kind.Trim().ToLowerInvariant(), StringComparer.Ordinal)
    End Function
End Class

' A declared column exposed by a "column" add-on manifest.
Public NotInheritable Class AddonColumnDecl
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Type As String = "text"
    Public Property Align As String = "left"
    Public Property Extensions As New List(Of String)()

    Public Function Clone() As AddonColumnDecl
        Return New AddonColumnDecl() With {
            .Id = Id,
            .Name = Name,
            .Type = Type,
            .Align = Align,
            .Extensions = New List(Of String)(Extensions)
        }
    End Function
End Class

' A declared action exposed by an "action" add-on manifest.
Public NotInheritable Class AddonActionDecl
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Scope As String = "any"
    Public Property Extensions As New List(Of String)()

    Public Function Clone() As AddonActionDecl
        Return New AddonActionDecl() With {
            .Id = Id,
            .Name = Name,
            .Scope = Scope,
            .Extensions = New List(Of String)(Extensions)
        }
    End Function
End Class

' Parsed and validated addon.json manifest v1 (FILEDO-1528).
Public NotInheritable Class AddonManifest
    Public Const CurrentManifestVersion As Integer = 1
    Public Const MinTimeoutSeconds As Integer = 1
    Public Const MaxTimeoutSeconds As Integer = 300
    Public Const DefaultTimeoutSecondsValue As Integer = 15

    Public Property ManifestVersion As Integer = CurrentManifestVersion
    Public Property ChannelVersion As Integer = AddonChannel.Version
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Version As String = ""
    Public Property Description As String = ""
    Public Property Kinds As New List(Of String)()
    Public Property Executable As String = ""
    Public Property ResolvedExecutable As String = ""
    Public Property Arguments As New List(Of String)()
    Public Property DefaultTimeoutSeconds As Integer = DefaultTimeoutSecondsValue
    Public Property Columns As New List(Of AddonColumnDecl)()
    Public Property Extensions As New List(Of String)()
    Public Property Actions As New List(Of AddonActionDecl)()
    Public Property PlaceLabel As String = ""
    Public Property PlaceWritable As Boolean = True
    Public Property ManifestPath As String = ""
    Public Property ManifestDirectory As String = ""

    Public Function HasKind(kind As String) As Boolean
        If String.IsNullOrWhiteSpace(kind) Then Return False
        Return Kinds.Any(Function(k) String.Equals(k, kind, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function ToDefinition(Optional timeoutSeconds As Integer = 0) As AddonDefinition
        Dim effectiveSeconds = If(timeoutSeconds > 0, timeoutSeconds, DefaultTimeoutSeconds)
        effectiveSeconds = Math.Max(MinTimeoutSeconds, Math.Min(MaxTimeoutSeconds, effectiveSeconds))
        Return New AddonDefinition() With {
            .Id = Id,
            .Name = Name,
            .Version = Version,
            .Description = Description,
            .Program = ResolvedExecutable,
            .WorkingDirectory = ManifestDirectory,
            .Arguments = New List(Of String)(Arguments),
            .Kinds = New List(Of String)(Kinds),
            .Columns = Columns.Select(Function(c) c.Clone()).ToList(),
            .Extensions = New List(Of String)(Extensions),
            .Actions = Actions.Select(Function(a) a.Clone()).ToList(),
            .PlaceLabel = PlaceLabel,
            .PlaceWritable = PlaceWritable,
            .Timeout = TimeSpan.FromSeconds(effectiveSeconds),
            .IsBuiltIn = False,
            .ManifestPath = ManifestPath
        }
    End Function
End Class

' Outcome of parsing or loading an addon.json manifest.
Public NotInheritable Class AddonManifestResult
    Public Property Manifest As AddonManifest
    Public Property Problem As String
    Public Property Code As String

    Public ReadOnly Property Ok As Boolean
        Get
            Return Manifest IsNot Nothing AndAlso Problem Is Nothing
        End Get
    End Property
End Class

' Policy guards for external add-ons: Store build restriction and binary plugin refusal.
Public Module AddonPolicy
    Private ReadOnly DisallowedExtensions As String() = {
        ".dll", ".wdx", ".wdx64", ".wlx", ".wlx64", ".wcx", ".wcx64", ".wfx", ".wfx64"
    }

    Public Function IsDisallowedPluginBinary(path As String) As Boolean
        If String.IsNullOrWhiteSpace(path) Then Return False
        Dim ext As String
        Try
            ext = IO.Path.GetExtension(path.Trim())
        Catch
            Return False
        End Try
        If String.IsNullOrEmpty(ext) Then Return False
        Return DisallowedExtensions.Contains(ext.ToLowerInvariant(), StringComparer.Ordinal)
    End Function

    Public Function DisallowedPluginReason(path As String) As String
        Dim name = If(String.IsNullOrWhiteSpace(path), "", IO.Path.GetFileName(path.Trim()))
        Dim base = AddonTexts.T("addon.tcDllRefused", "en")
        Return If(name.Length = 0, base, name & ": " & base)
    End Function

    Public Function IsExternalAddonsAllowed() As Boolean
        Return Not CommanderPlace.IsStoreBuild()
    End Function

    Public Function ExternalAddonsBlockedReason() As String
        Return AddonTexts.T("addon.storeBlocked", "en")
    End Function
End Module

' Strict reader and validator for addon.json v1 manifests.
Public Module AddonManifestLoader
    Public Const ManifestFileName As String = "addon.json"

    Private ReadOnly IdPattern As New Regex("^[a-z0-9][a-z0-9._-]{0,63}$", RegexOptions.Compiled)
    Private ReadOnly ColumnTypes As String() = {"text", "number", "size", "date"}
    Private ReadOnly ColumnAligns As String() = {"left", "right"}
    Private ReadOnly ActionScopes As String() = {"file", "folder", "selection", "any"}

    Private Function Fail(problem As String, Optional code As String = Nothing) As AddonManifestResult
        Return New AddonManifestResult() With {.Problem = problem, .Code = code}
    End Function

    Public Function ResolveManifestPath(pathOrFolder As String) As String
        If String.IsNullOrWhiteSpace(pathOrFolder) Then Return Nothing
        Dim trimmed = pathOrFolder.Trim().Trim(""""c)
        If trimmed.Length = 0 Then Return Nothing
        Try
            Dim full = Path.GetFullPath(trimmed)
            If Directory.Exists(full) Then Return Path.Combine(full, ManifestFileName)
            Return full
        Catch
            Return Nothing
        End Try
    End Function

    Public Function LoadFile(pathOrFolder As String, Optional checkStorePolicy As Boolean = False) As AddonManifestResult
        If checkStorePolicy AndAlso Not AddonPolicy.IsExternalAddonsAllowed() Then
            Return Fail(AddonPolicy.ExternalAddonsBlockedReason(), "addon.storeBlocked")
        End If
        Dim manifestPath = ResolveManifestPath(pathOrFolder)
        If manifestPath Is Nothing Then
            Return Fail("The manifest path is not valid.")
        End If
        If Not File.Exists(manifestPath) Then
            Return Fail("The manifest file was not found: " & manifestPath)
        End If
        Dim text As String
        Try
            text = File.ReadAllText(manifestPath, Encoding.UTF8)
        Catch
            Return Fail("The manifest file could not be read: " & manifestPath)
        End Try
        Return Parse(text, Path.GetDirectoryName(manifestPath), checkStorePolicy, manifestPath)
    End Function

    Public Function Parse(jsonText As String, manifestDir As String,
                          Optional checkStorePolicy As Boolean = False,
                          Optional manifestPath As String = Nothing) As AddonManifestResult
        If checkStorePolicy AndAlso Not AddonPolicy.IsExternalAddonsAllowed() Then
            Return Fail(AddonPolicy.ExternalAddonsBlockedReason(), "addon.storeBlocked")
        End If
        If String.IsNullOrWhiteSpace(jsonText) Then
            Return Fail("The manifest is empty.")
        End If
        Dim root As JsonObject
        Try
            root = TryCast(JsonNode.Parse(jsonText), JsonObject)
        Catch
            Return Fail("The manifest is not valid JSON.")
        End Try
        If root Is Nothing Then
            Return Fail("The manifest root must be a JSON object.")
        End If

        Dim manifestVersion As Integer
        If Not TryGetInt(root, "manifestVersion", manifestVersion) Then
            Return Fail("manifestVersion must be an integer.")
        End If
        If manifestVersion <> AddonManifest.CurrentManifestVersion Then
            Return Fail("Unsupported manifestVersion: " & manifestVersion & " (expected " & AddonManifest.CurrentManifestVersion & ").")
        End If

        Dim channelVersion As Integer
        If Not TryGetInt(root, "channelVersion", channelVersion) Then
            Return Fail("channelVersion must be an integer.")
        End If
        If channelVersion <> AddonChannel.Version Then
            Return Fail("Unsupported channelVersion: " & channelVersion & " (expected " & AddonChannel.Version & ").")
        End If

        Dim id = GetString(root, "id").Trim()
        If id.Length = 0 OrElse Not IdPattern.IsMatch(id) Then
            Return Fail("id must match ^[a-z0-9][a-z0-9._-]{0,63}$.")
        End If
        If String.Equals(id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
            Return Fail(AddonTexts.T("addon.builtInProtected", "en"), "addon.builtInProtected")
        End If

        Dim name = GetString(root, "name").Trim()
        If name.Length = 0 Then Return Fail("name must not be empty.")

        Dim version = GetString(root, "version").Trim()
        If version.Length = 0 Then Return Fail("version must not be empty.")

        Dim description = GetString(root, "description").Trim()

        Dim kindsArr = TryCast(root("kinds"), JsonArray)
        If kindsArr Is Nothing OrElse kindsArr.Count = 0 Then
            Return Fail("kinds must be a non-empty array of place, column, viewer, or action.")
        End If
        Dim kinds As New List(Of String)()
        For Each entry In kindsArr
            Dim raw = GetScalarString(entry).Trim().ToLowerInvariant()
            If raw.Length = 0 OrElse Not AddonKind.IsKnown(raw) Then
                Return Fail("Unsupported add-on kind: '" & raw & "'. Allowed kinds: place, column, viewer, action.")
            End If
            If Not kinds.Contains(raw, StringComparer.Ordinal) Then kinds.Add(raw)
        Next

        Dim executable = GetString(root, "executable").Trim()
        If executable.Length = 0 Then Return Fail("executable must not be empty.")
        If AddonPolicy.IsDisallowedPluginBinary(executable) Then
            Return Fail(AddonPolicy.DisallowedPluginReason(executable), "addon.tcDllRefused")
        End If

        Dim baseDir = ""
        If Not String.IsNullOrWhiteSpace(manifestDir) Then
            Try
                baseDir = Path.GetFullPath(manifestDir.Trim())
            Catch
                Return Fail("The manifest directory is not valid.")
            End Try
        End If

        Dim resolvedExe As String
        Try
            If Path.IsPathRooted(executable) Then
                resolvedExe = Path.GetFullPath(executable)
            Else
                If baseDir.Length = 0 Then Return Fail("Relative executable requires a manifest directory.")
                resolvedExe = Path.GetFullPath(Path.Combine(baseDir, executable))
            End If
        Catch
            Return Fail("executable path is not valid: " & executable)
        End Try
        If AddonPolicy.IsDisallowedPluginBinary(resolvedExe) Then
            Return Fail(AddonPolicy.DisallowedPluginReason(resolvedExe), "addon.tcDllRefused")
        End If
        If Not File.Exists(resolvedExe) Then
            Return Fail("The add-on executable was not found: " & resolvedExe)
        End If

        Dim arguments As New List(Of String)()
        Dim argsNode = root("arguments")
        If argsNode IsNot Nothing Then
            Dim argsArr = TryCast(argsNode, JsonArray)
            If argsArr Is Nothing Then Return Fail("arguments must be an array of strings.")
            For Each entry In argsArr
                Dim s As String = Nothing
                If Not TryGetScalarString(entry, s) Then Return Fail("Each entry in arguments must be a string.")
                arguments.Add(s)
            Next
        End If

        Dim timeoutSeconds = AddonManifest.DefaultTimeoutSecondsValue
        If root.ContainsKey("defaultTimeoutSeconds") AndAlso root("defaultTimeoutSeconds") IsNot Nothing Then
            If Not TryGetInt(root, "defaultTimeoutSeconds", timeoutSeconds) Then
                Return Fail("defaultTimeoutSeconds must be an integer.")
            End If
            If timeoutSeconds < AddonManifest.MinTimeoutSeconds OrElse timeoutSeconds > AddonManifest.MaxTimeoutSeconds Then
                Return Fail("defaultTimeoutSeconds must be between " & AddonManifest.MinTimeoutSeconds & " and " & AddonManifest.MaxTimeoutSeconds & ".")
            End If
        End If

        Dim columns As New List(Of AddonColumnDecl)()
        If root.ContainsKey("columns") AndAlso root("columns") IsNot Nothing Then
            Dim colArr = TryCast(root("columns"), JsonArray)
            If colArr Is Nothing Then Return Fail("columns must be an array.")
            Dim seenColIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each entry In colArr
                Dim colObj = TryCast(entry, JsonObject)
                If colObj Is Nothing Then Return Fail("Each column entry must be an object.")
                Dim colId = GetString(colObj, "id").Trim()
                If colId.Length = 0 Then Return Fail("Each column must have a non-empty id.")
                If Not seenColIds.Add(colId) Then Return Fail("Duplicate column id: " & colId)
                Dim colName = GetString(colObj, "name").Trim()
                If colName.Length = 0 Then Return Fail("Column '" & colId & "' must have a non-empty name.")
                Dim colType = GetString(colObj, "type").Trim().ToLowerInvariant()
                If colType.Length = 0 Then colType = "text"
                If Not ColumnTypes.Contains(colType, StringComparer.Ordinal) Then
                    Return Fail("Column '" & colId & "' has unsupported type: '" & colType & "'.")
                End If
                Dim colAlign = GetString(colObj, "align").Trim().ToLowerInvariant()
                If colAlign.Length = 0 Then colAlign = "left"
                If Not ColumnAligns.Contains(colAlign, StringComparer.Ordinal) Then
                    Return Fail("Column '" & colId & "' has unsupported align: '" & colAlign & "'.")
                End If
                Dim colExts As New List(Of String)()
                Dim errMsg = ReadExtensions(colObj, "extensions", colExts)
                If errMsg IsNot Nothing Then Return Fail("Column '" & colId & "': " & errMsg)
                columns.Add(New AddonColumnDecl() With {
                    .Id = colId, .Name = colName, .Type = colType, .Align = colAlign, .Extensions = colExts})
            Next
        End If
        If kinds.Contains(AddonKind.Column, StringComparer.Ordinal) AndAlso columns.Count = 0 Then
            Return Fail("An add-on with kind 'column' must declare at least one column.")
        End If

        Dim viewerExts As New List(Of String)()
        If root.ContainsKey("extensions") AndAlso root("extensions") IsNot Nothing Then
            Dim errMsg = ReadExtensions(root, "extensions", viewerExts)
            If errMsg IsNot Nothing Then Return Fail(errMsg)
        End If
        If kinds.Contains(AddonKind.Viewer, StringComparer.Ordinal) AndAlso viewerExts.Count = 0 Then
            Return Fail("An add-on with kind 'viewer' must declare at least one extension.")
        End If

        Dim actions As New List(Of AddonActionDecl)()
        If root.ContainsKey("actions") AndAlso root("actions") IsNot Nothing Then
            Dim actArr = TryCast(root("actions"), JsonArray)
            If actArr Is Nothing Then Return Fail("actions must be an array.")
            Dim seenActIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each entry In actArr
                Dim actObj = TryCast(entry, JsonObject)
                If actObj Is Nothing Then Return Fail("Each action entry must be an object.")
                Dim actId = GetString(actObj, "id").Trim()
                If actId.Length = 0 Then Return Fail("Each action must have a non-empty id.")
                If Not seenActIds.Add(actId) Then Return Fail("Duplicate action id: " & actId)
                Dim actName = GetString(actObj, "name").Trim()
                If actName.Length = 0 Then Return Fail("Action '" & actId & "' must have a non-empty name.")
                Dim scope = GetString(actObj, "scope").Trim().ToLowerInvariant()
                If scope.Length = 0 Then scope = "any"
                If Not ActionScopes.Contains(scope, StringComparer.Ordinal) Then
                    Return Fail("Action '" & actId & "' has unsupported scope: '" & scope & "'.")
                End If
                Dim actExts As New List(Of String)()
                Dim errMsg = ReadExtensions(actObj, "extensions", actExts)
                If errMsg IsNot Nothing Then Return Fail("Action '" & actId & "': " & errMsg)
                actions.Add(New AddonActionDecl() With {
                    .Id = actId, .Name = actName, .Scope = scope, .Extensions = actExts})
            Next
        End If
        If kinds.Contains(AddonKind.Action, StringComparer.Ordinal) AndAlso actions.Count = 0 Then
            Return Fail("An add-on with kind 'action' must declare at least one action.")
        End If

        Dim placeLabel = name
        Dim placeWritable = True
        If root.ContainsKey("place") AndAlso root("place") IsNot Nothing Then
            Dim placeObj = TryCast(root("place"), JsonObject)
            If placeObj Is Nothing Then Return Fail("place must be an object.")
            Dim lbl = GetString(placeObj, "label").Trim()
            If lbl.Length > 0 Then placeLabel = lbl
            If placeObj.ContainsKey("writable") AndAlso placeObj("writable") IsNot Nothing Then
                Try
                    placeWritable = placeObj("writable").GetValue(Of Boolean)()
                Catch
                    Return Fail("place.writable must be a boolean.")
                End Try
            End If
        End If

        Dim fullManifestPath = ""
        If Not String.IsNullOrWhiteSpace(manifestPath) Then
            Try
                fullManifestPath = Path.GetFullPath(manifestPath)
            Catch
                fullManifestPath = manifestPath
            End Try
        ElseIf baseDir.Length > 0 Then
            fullManifestPath = Path.Combine(baseDir, ManifestFileName)
        End If

        Return New AddonManifestResult() With {
            .Manifest = New AddonManifest() With {
                .ManifestVersion = manifestVersion,
                .ChannelVersion = channelVersion,
                .Id = id,
                .Name = name,
                .Version = version,
                .Description = description,
                .Kinds = kinds,
                .Executable = executable,
                .ResolvedExecutable = resolvedExe,
                .Arguments = arguments,
                .DefaultTimeoutSeconds = timeoutSeconds,
                .Columns = columns,
                .Extensions = viewerExts,
                .Actions = actions,
                .PlaceLabel = placeLabel,
                .PlaceWritable = placeWritable,
                .ManifestPath = fullManifestPath,
                .ManifestDirectory = baseDir
            }
        }
    End Function

    Private Function ReadExtensions(obj As JsonObject, key As String, target As List(Of String)) As String
        If Not obj.ContainsKey(key) OrElse obj(key) Is Nothing Then Return Nothing
        Dim arr = TryCast(obj(key), JsonArray)
        If arr Is Nothing Then Return key & " must be an array of strings."
        For Each entry In arr
            Dim raw As String = Nothing
            If Not TryGetScalarString(entry, raw) Then Return key & " entries must be strings."
            Dim norm = NormalizeExtension(raw)
            If norm.Length = 0 Then Return key & " contains an empty extension."
            If Not target.Contains(norm, StringComparer.OrdinalIgnoreCase) Then target.Add(norm)
        Next
        Return Nothing
    End Function

    Public Function NormalizeExtension(raw As String) As String
        If raw Is Nothing Then Return ""
        Dim trimmed = raw.Trim().ToLowerInvariant()
        If trimmed.Length = 0 Then Return ""
        If trimmed = "*" OrElse trimmed = ".*" Then Return "*"
        If Not trimmed.StartsWith(".", StringComparison.Ordinal) Then trimmed = "." & trimmed
        Return trimmed
    End Function

    Private Function TryGetInt(obj As JsonObject, key As String, ByRef value As Integer) As Boolean
        value = 0
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Dim val = TryCast(node, JsonValue)
        If val Is Nothing Then Return False
        Dim intVal As Integer
        If val.TryGetValue(Of Integer)(intVal) Then
            value = intVal
            Return True
        End If
        Return False
    End Function

    Private Function TryGetScalarString(node As JsonNode, ByRef value As String) As Boolean
        value = ""
        Dim val = TryCast(node, JsonValue)
        If val Is Nothing Then Return False
        Return val.TryGetValue(Of String)(value)
    End Function

    Private Function GetScalarString(node As JsonNode) As String
        Dim value As String = Nothing
        Return If(TryGetScalarString(node, value), value, "")
    End Function

    Private Function GetString(obj As JsonObject, key As String) As String
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return ""
        Return GetScalarString(node)
    End Function
End Module
