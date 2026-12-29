Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text.Json
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Media
Imports Sza.UiKit.Help

' In-app help (SP-0168; contract CONTEXT-HELP 0.1): one resolver and one map.
Public Class HelpSurface
    Public Id As String = ""
    Public Name As String = ""
    Public NameKey As String = ""
    Public Form As String = ""
    Public HelpId As String = ""
    Public Parent As String = ""
    Public Reason As String = ""
    Public Rail As String = ""
    Public ClassName As String = ""
    Public Fallback As String = ""
End Class

Public Class HelpTarget
    Public SurfaceId As String = ""
    Public HelpId As String = ""
    Public Anchor As String = ""
End Class

Public Class HelpMap
    Public ReadOnly Surfaces As New List(Of HelpSurface)()
    Public SchemaVersion As Integer = 0
    Public Product As String = ""
    Public Index As String = "index"
    Public Kit As KitHelpMap = Nothing

    Private Structure SurfaceExtras
        Public Rail As String
        Public Fallback As String
        Public RawForm As String
    End Structure

    Public Function ById(id As String) As HelpSurface
        Return Surfaces.FirstOrDefault(Function(s) String.Equals(s.Id, id, StringComparison.Ordinal))
    End Function

    Public Function ByRail(key As String) As HelpSurface
        Return Surfaces.FirstOrDefault(Function(s) String.Equals(s.Rail, key, StringComparison.Ordinal))
    End Function

    Public Shared Function Parse(json As String) As HelpMap
        If String.IsNullOrWhiteSpace(json) Then Return Nothing
        Dim kitMap = KitHelpMap.Parse(json)
        If Not kitMap.IsLoaded Then
            Help.LogFailure("help map", New InvalidDataException(String.Join("; ", kitMap.Problems)))
            Return Nothing
        End If
        Try
            Dim extras As New List(Of SurfaceExtras)()
            Dim docOpts As New JsonDocumentOptions With {
                .CommentHandling = JsonCommentHandling.Skip,
                .AllowTrailingCommas = True,
                .MaxDepth = 32
            }
            Using doc = JsonDocument.Parse(json, docOpts)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return Nothing
                Dim rows As JsonElement
                If Not root.TryGetProperty("surfaces", rows) OrElse rows.ValueKind <> JsonValueKind.Array Then
                    Return Nothing
                End If
                For Each row In rows.EnumerateArray()
                    If row.ValueKind <> JsonValueKind.Object Then Continue For
                    extras.Add(New SurfaceExtras() With {
                        .Rail = StrOf(row, "rail"),
                        .Fallback = StrOf(row, "fallback"),
                        .RawForm = StrOf(row, "form")
                    })
                Next
            End Using
            Dim map As New HelpMap() With {
                .SchemaVersion = kitMap.SchemaVersion,
                .Product = kitMap.Product,
                .Index = kitMap.Index,
                .Kit = kitMap
            }
            Dim count = Math.Min(kitMap.Surfaces.Count, extras.Count)
            For i = 0 To count - 1
                Dim ks = kitMap.Surfaces(i)
                Dim ex = extras(i)
                map.Surfaces.Add(New HelpSurface() With {
                    .Id = ks.Id,
                    .Name = ks.Name,
                    .NameKey = If(ks.NameKey, ""),
                    .Form = ex.RawForm,
                    .HelpId = If(ks.Help, ""),
                    .Parent = If(ks.Parent, ""),
                    .Reason = If(ks.Reason, ""),
                    .Rail = ex.Rail,
                    .ClassName = If(ks.ClassName, ""),
                    .Fallback = ex.Fallback
                })
            Next
            Return map
        Catch ex As Exception
            Help.LogFailure("help map", ex)
            Return Nothing
        End Try
    End Function

    Private Shared Function StrOf(obj As JsonElement, key As String) As String
        Dim el As JsonElement
        If Not obj.TryGetProperty(key, el) Then Return ""
        Select Case el.ValueKind
            Case JsonValueKind.String : Return If(el.GetString(), "")
            Case JsonValueKind.Number, JsonValueKind.True, JsonValueKind.False : Return el.ToString()
            Case Else : Return ""
        End Select
    End Function
End Class

Public Module Help

    Public Const IndexId As String = "index"
    Public Const MapFile As String = "help-map.json"

    Private mapValue As HelpMap = Nothing
    Private mapLoaded As Boolean = False

    Friend RootForTest As String = Nothing
    Friend OpenerForTest As Action(Of String) = Nothing

    Public Function Root() As String
        If RootForTest IsNot Nothing Then Return RootForTest
        Try
            Dim bases As New List(Of String)()
            Dim procDir = Path.GetDirectoryName(If(Environment.ProcessPath, ""))
            If Not String.IsNullOrEmpty(procDir) Then bases.Add(procDir)
            If Not String.IsNullOrEmpty(AppContext.BaseDirectory) AndAlso
               Not bases.Any(Function(b) String.Equals(b, AppContext.BaseDirectory, StringComparison.OrdinalIgnoreCase)) Then
                bases.Add(AppContext.BaseDirectory)
            End If
            For Each b In bases
                Dim beside = Path.Combine(b, "help")
                If File.Exists(Path.Combine(beside, MapFile)) Then Return beside
            Next
            For Each b In bases
                Dim dir As New DirectoryInfo(b)
                For i = 1 To 7
                    dir = dir.Parent
                    If dir Is Nothing Then Exit For
                    Dim candidate = Path.Combine(dir.FullName, "docs", "help")
                    If File.Exists(Path.Combine(candidate, MapFile)) Then Return candidate
                Next
            Next
        Catch ex As Exception
            LogFailure("help root", ex)
        End Try
        Return ""
    End Function

    Public Function Map() As HelpMap
        If Not mapLoaded Then
            mapLoaded = True
            Dim r = Help.Root()
            If r <> "" Then
                Try
                    mapValue = HelpMap.Parse(File.ReadAllText(Path.Combine(r, MapFile)))
                Catch ex As Exception
                    LogFailure("help map read", ex)
                End Try
            End If
#If COMMANDER Then
            Const EmbeddedMapName As String = "FileDOCommander.help-map.json"
#Else
            Const EmbeddedMapName As String = "FileDOWpf.help-map.json"
#End If
            If mapValue Is Nothing Then
                Try
                    Using stream = GetType(HelpMap).Assembly.GetManifestResourceStream(EmbeddedMapName)
                        If stream IsNot Nothing Then
                            Using reader As New StreamReader(stream)
                                mapValue = HelpMap.Parse(reader.ReadToEnd())
                            End Using
                        End If
                    End Using
                Catch ex As Exception
                    LogFailure("help map read", ex)
                End Try
            End If
        End If
        Return mapValue
    End Function

    Public Sub ResetForTest()
        mapLoaded = False
        mapValue = Nothing
    End Sub

    Public Function NormalizeSurfaceId(surfaceId As String) As String
        If String.IsNullOrWhiteSpace(surfaceId) Then Return IndexId
        Select Case surfaceId
            Case "filedo.disk-manager" : Return "disk-manager"
            Case "filedo.shell" : Return "shell"
            Case "filedo.disk-settings" : Return "disk.settings"
        End Select
        If surfaceId.StartsWith("rail_job_", StringComparison.Ordinal) Then
            Return ShellSurfaceId(surfaceId)
        End If
        Return surfaceId
    End Function

    Public Function ShellSurfaceId(railKey As String) As String
        Const prefix As String = "rail_job_"
        If railKey IsNot Nothing AndAlso railKey.StartsWith(prefix, StringComparison.Ordinal) Then
            Return "shell." & railKey.Substring(prefix.Length)
        End If
        Return "shell"
    End Function

    Public Function NormalizeAnchor(anchor As String) As String
        If String.IsNullOrWhiteSpace(anchor) Then Return Nothing
        Dim a = anchor.Trim()
        If String.Equals(a, "help", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(a, "e-help", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        If a.StartsWith("e-", StringComparison.Ordinal) Then Return a.Substring(2)
        Return a
    End Function

    Public Function Exists(surfaceId As String, anchor As String) As Boolean
        If String.IsNullOrWhiteSpace(surfaceId) Then Return False
        Dim element = NormalizeAnchor(anchor)
        If Not String.IsNullOrEmpty(element) AndAlso Not KitHelpMap.IsValidAnchor(element) Then Return False
        Dim target = Resolve(surfaceId, element)
        If target Is Nothing OrElse String.IsNullOrEmpty(target.HelpId) Then Return False
        Return Not String.Equals(target.HelpId, IndexId, StringComparison.OrdinalIgnoreCase) AndAlso
               (String.IsNullOrEmpty(element) OrElse target.Anchor <> "")
    End Function

    Private Function ResolveOwner(m As HelpMap, normId As String) As HelpSurface
        Dim s As HelpSurface = If(m Is Nothing, Nothing, m.ById(normId))
        Dim visited As New HashSet(Of String)(StringComparer.Ordinal)
        Dim hops = 0
        While s IsNot Nothing AndAlso s.Form = "inherit" AndAlso s.Parent <> "" AndAlso hops < KitHelpMap.MaximumInheritHops
            If Not visited.Add(s.Id) Then Return Nothing
            s = m.ById(s.Parent)
            hops += 1
        End While
        Return s
    End Function

    Public Function Resolve(surfaceId As String, Optional elementId As String = Nothing, Optional language As String = Nothing) As HelpTarget
        Dim normId = NormalizeSurfaceId(surfaceId)
        If String.Equals(normId, IndexId, StringComparison.OrdinalIgnoreCase) Then
            Return IndexTarget()
        End If
        If String.IsNullOrEmpty(elementId) Then elementId = CommanderHelpContent.InheritedElement(normId)
        Dim m = Map()
        Dim helpId = ""
        Dim s As HelpSurface = Nothing
        If m IsNot Nothing AndAlso m.Kit IsNot Nothing Then
            Dim kitTarget = m.Kit.Resolve(normId)
            If kitTarget Is Nothing OrElse String.IsNullOrWhiteSpace(kitTarget.HelpId) Then
                Return New HelpTarget() With {.SurfaceId = normId, .HelpId = IndexId}
            End If
            helpId = kitTarget.HelpId
            s = ResolveOwner(m, normId)
        Else
            s = ResolveOwner(m, normId)
            If s Is Nothing OrElse s.HelpId = "" OrElse s.Form = "none" OrElse s.Form = "inherit" Then
                Return New HelpTarget() With {.SurfaceId = normId, .HelpId = IndexId}
            End If
            helpId = s.HelpId
        End If
        Dim lang = If(language, CurrentLanguage())
        If s IsNot Nothing AndAlso Not PageExists(helpId, lang) AndAlso s.Fallback <> "" Then helpId = s.Fallback
        Dim anchor = ""
        If Not String.IsNullOrEmpty(elementId) AndAlso HelpContent.HasElement(helpId, elementId) Then
            anchor = HelpContent.AnchorOf(elementId)
        End If
        Return New HelpTarget() With {.SurfaceId = If(s IsNot Nothing, s.Id, normId), .HelpId = helpId, .Anchor = anchor}
    End Function

    Public Function IndexTarget() As HelpTarget
        Return New HelpTarget() With {.HelpId = IndexId}
    End Function

    Public Function ElementOf(d As DependencyObject) As String
        Dim cur = d
        While cur IsNot Nothing
            Dim candidates As New List(Of String)(2)
            Dim autoId = AutomationProperties.GetAutomationId(cur)
            If Not String.IsNullOrEmpty(autoId) Then candidates.Add(autoId)
            Dim fe = TryCast(cur, FrameworkElement)
            If fe IsNot Nothing AndAlso Not String.IsNullOrEmpty(fe.Name) Then candidates.Add(fe.Name)
            For Each n In candidates
                If n = "help:help" OrElse n = "@help" Then Return ""
                If n.StartsWith("help:", StringComparison.Ordinal) Then Return n.Substring(5)
                If n.StartsWith("setting:", StringComparison.Ordinal) Then Return "setting-" & n.Substring(8)
                If n.StartsWith("settings-group:", StringComparison.Ordinal) Then
                    Dim id = n.Substring(15)
                    Dim colon = id.IndexOf(":"c)
                    Return "group-" & If(colon > 0, id.Substring(0, colon), id)
                End If
            Next
            Dim parent As DependencyObject = Nothing
            Try
                parent = VisualTreeHelper.GetParent(cur)
            Catch
                parent = Nothing
            End Try
            If parent Is Nothing Then
                Try
                    parent = LogicalTreeHelper.GetParent(cur)
                Catch
                    parent = Nothing
                End Try
            End If
            cur = parent
        End While
        Return ""
    End Function

    Public Function PageFile(helpId As String, lang As String) As String
        Dim r = Help.Root()
        If r = "" OrElse helpId = "" Then Return ""
        For Each l In New String() {lang, "en"}
            Dim f = Path.Combine(r, l, helpId & ".html")
            If File.Exists(f) Then Return f
        Next
        Return ""
    End Function

    Public Function PageExists(helpId As String, lang As String) As Boolean
        Return PageFile(helpId, lang) <> ""
    End Function

    Public Function Address(target As HelpTarget, Optional language As String = Nothing, Optional dark As Boolean? = Nothing) As String
        Dim lang = If(language, CurrentLanguage())
        Dim themeName = If(If(dark, ThemePalette.ResolveIsDark()), "dark", "light")
        Dim found = PageFile(target.HelpId, lang)
        Dim tail = "?theme=" & themeName & If(target.Anchor <> "", "#" & target.Anchor, "")
        If found <> "" Then
            Dim readable = ReadableCopyOf(found)
            Return New Uri(readable).AbsoluteUri & tail
        End If
#If COMMANDER Then
        Return CommanderKitHost.HelpBase & lang & "/" & target.HelpId & ".html" & tail
#Else
        Return Links.Site & "help/" & lang & "/" & target.HelpId & ".html" & tail
#End If
    End Function

    Private Function CurrentLanguage() As String
#If COMMANDER Then
        Return SharedPrefs.Language()
#Else
        Return ShellSettings.Language()
#End If
    End Function

    Private Function ReadableCopyOf(source As String) As String
#If COMMANDER Then
        Return source
#Else
        If RootForTest IsNot Nothing OrElse Not PackagingInfo.IsPackaged() Then Return source
        Try
            Dim r = Help.Root()
            Dim dest = Path.Combine(Path.GetTempPath(), "FileDO-help", LogReport.BuildStamp())
            Dim marker = Path.Combine(dest, "copied")
            If Not File.Exists(marker) Then
                CopyTree(r, dest)
                File.WriteAllText(marker, "")
            End If
            Return Path.Combine(dest, source.Substring(r.Length).TrimStart("\"c))
        Catch ex As Exception
            LogFailure("help copy", ex)
            Return source
        End Try
#End If
    End Function

    Private Sub CopyTree(src As String, dest As String)
        Directory.CreateDirectory(dest)
        For Each f In Directory.GetFiles(src)
            File.Copy(f, Path.Combine(dest, Path.GetFileName(f)), True)
        Next
        For Each d In Directory.GetDirectories(src)
            CopyTree(d, Path.Combine(dest, Path.GetFileName(d)))
        Next
    End Sub

    Public Sub Open(ownerHandle As IntPtr, surfaceId As String, Optional elementId As String = Nothing,
                    Optional language As String = Nothing, Optional dark As Boolean? = Nothing)
        Go(ownerHandle, Address(Resolve(surfaceId, elementId, language), language, dark))
    End Sub

    Public Sub OpenIndex(ownerHandle As IntPtr)
        Go(ownerHandle, Address(IndexTarget()))
    End Sub

    Private Sub Go(ownerHandle As IntPtr, address As String)
        If OpenerForTest IsNot Nothing Then
            OpenerForTest(address)
        ElseIf address.StartsWith("file:", StringComparison.OrdinalIgnoreCase) AndAlso TryDefaultBrowser(address) Then
            Return
        Else
#If COMMANDER Then
            Try
                Process.Start(New ProcessStartInfo(address) With {.UseShellExecute = True})
            Catch ex As Exception
                LogFailure("help browser", ex)
            End Try
#Else
            Links.Open(ownerHandle, address)
#End If
        End If
    End Sub

    Private Function TryDefaultBrowser(address As String) As Boolean
        Try
            Dim command As String = Nothing
            For Each scheme In New String() {"https", "http"}
                Dim progId = TryCast(Microsoft.Win32.Registry.GetValue(
                    "HKEY_CURRENT_USER\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\" & scheme & "\UserChoice", "ProgId", Nothing), String)
                If String.IsNullOrEmpty(progId) Then Continue For
                command = TryCast(Microsoft.Win32.Registry.GetValue("HKEY_CLASSES_ROOT\" & progId & "\shell\open\command", "", Nothing), String)
                If Not String.IsNullOrEmpty(command) Then Exit For
            Next
            Dim exe As String = Nothing
            Dim args As String = Nothing
            If Not SplitBrowserCommand(command, address, exe, args) Then Return False
            Process.Start(New ProcessStartInfo(exe, args) With {.UseShellExecute = False})
            Return True
        Catch ex As Exception
            LogFailure("help browser", ex)
            Return False
        End Try
    End Function

    Public Function SplitBrowserCommand(command As String, address As String, ByRef exe As String, ByRef args As String) As Boolean
        If String.IsNullOrWhiteSpace(command) Then Return False
        Dim text = command.Trim()
        Dim rest As String
        If text.StartsWith("""", StringComparison.Ordinal) Then
            Dim close = text.IndexOf(""""c, 1)
            If close < 0 Then Return False
            exe = text.Substring(1, close - 1)
            rest = text.Substring(close + 1).Trim()
        Else
            Dim space = text.IndexOf(" "c)
            exe = If(space < 0, text, text.Substring(0, space))
            rest = If(space < 0, "", text.Substring(space + 1).Trim())
        End If
        exe = Environment.ExpandEnvironmentVariables(exe)
        If exe = "" OrElse Not exe.EndsWith(".exe", StringComparison.OrdinalIgnoreCase) Then Return False
        If rest.Contains("%1") OrElse rest.Contains("%L") OrElse rest.Contains("%l") Then
            args = rest.Replace("%1", address).Replace("%L", address).Replace("%l", address)
        Else
            args = (rest & " """ & address & """").Trim()
        End If
        Return True
    End Function

    Friend Sub LogFailure(context As String, ex As Exception)
#If COMMANDER Then
        Trace.TraceError("{0}: {1}", context, ex.GetType().Name)
#Else
        ShellLog.Write(context, ex)
#End If
    End Sub

#If Not COMMANDER Then
    Public Function ButtonName() As String
        Return Localization.T("vd_mgr_name_help")
    End Function

    Public Function ButtonTip() As String
        Return ButtonName() & " (F1)"
    End Function
#End If

End Module
