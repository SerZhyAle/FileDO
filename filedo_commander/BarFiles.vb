Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Encodings.Web
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports Sza.AtomicFile

' The files of the bars and user commands (FILEDO-0429), readable UTF-8 JSON in Commander's settings
' folder, so they follow that folder wherever the owner puts it (a synced folder included):
'
'   bars\<name>.json    one bar each
'   user-commands.json  every user command
'
' Each carries "schemaVersion". A file that is damaged, written in another version or holding a
' password is refused by name and left exactly as it is: the others load, and no save overwrites it.
' A hand-written file may use comments and trailing commas. Writes are atomic (SettingsStore).

' Why one file was not loaded or not written.
Public NotInheritable Class BarProblem
    Public Const Broken As String = "bars.refused.broken"
    Public Const Version As String = "bars.refused.version"
    Public Const Secret As String = "bars.refused.secret"
    Public Const Place As String = "bars.refused.place"
    Public Const Unreadable As String = "bars.refused.read"

    Public ReadOnly Property FileName As String
    Public ReadOnly Property ReasonKey As String

    Public Sub New(fileName As String, reasonKey As String)
        Me.FileName = fileName
        Me.ReasonKey = reasonKey
    End Sub

    Public Function Message(Optional lang As String = Nothing) As String
        Return String.Format(Globalization.CultureInfo.InvariantCulture, CommanderText.T(ReasonKey, lang), FileName)
    End Function

    Public Overrides Function ToString() As String
        Return Message("en")
    End Function
End Class

Public NotInheritable Class BarLibrary

    Public Const BarsFolderName As String = "bars"
    Public Const UserCommandsFileName As String = "user-commands.json"
    Public Const SchemaVersion As Integer = 1
    Public Const CategoryCount As Integer = 5
    Private Const BarType As String = "bar"
    Private Const UserCommandsType As String = "userCommands"
    Private Const MaxDepth As Integer = 8
    Private Const MaxFileBytes As Long = 4 * 1024 * 1024

    Public ReadOnly Property Folder As String
    Public ReadOnly Property Bars As New List(Of CommandBar)()
    Public ReadOnly Property UserCommands As New List(Of UserCommand)()
    ' The files refused by the last Load.
    Public ReadOnly Property Problems As New List(Of BarProblem)()

    Public Sub New(settingsFolder As String)
        Folder = settingsFolder
    End Sub

    Public ReadOnly Property BarsFolder As String
        Get
            Return Path.Combine(Folder, BarsFolderName)
        End Get
    End Property

    Private ReadOnly Property UserCommandsPath As String
        Get
            Return Path.Combine(Folder, UserCommandsFileName)
        End Get
    End Property

    Private Function BarPath(fileName As String) As String
        Return Path.Combine(BarsFolder, fileName & ".json")
    End Function

    Public Function BarAt(place As BarPlace, Optional slot As Integer = 0) As CommandBar
        Return Bars.FirstOrDefault(Function(b) b.Place = place AndAlso b.Slot = slot)
    End Function

    Public Function FindCommand(id As String) As UserCommand
        Return UserCommands.FirstOrDefault(Function(c) String.Equals(c.Id, id, StringComparison.OrdinalIgnoreCase))
    End Function

    ' Writes the starter bars, only when there is no bars folder yet: a bar the owner deleted does not
    ' come back. True when they were written.
    Public Function SeedStarters() As Boolean
        If Directory.Exists(BarsFolder) Then Return False
        Try
            Dim sample = ChainFiles.Resolve(Folder, ChainFiles.SampleFile)
            If Not System.IO.File.Exists(sample) Then ChainFiles.Save(sample, ChainFiles.Sample())
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ' The button then says its file is missing; the bars are still written.
        End Try
        Return StarterBars.Create().Select(Function(bar) SaveBar(bar)).ToList().All(Function(problem) problem Is Nothing)
    End Function

    ' A loaded starter bar the owner never touched follows the program's newer starter; an edited one
    ' stays as it is. Older builds hide the buttons they do not know.
    Public Sub UpgradeStarters()
        Dim bar = BarAt(BarPlace.Center)
        Dim old = StarterBars.FirstCenterBar()
        If bar Is Nothing OrElse Not SameName(bar, old) OrElse WriteBar(bar).ToJsonString() <> WriteBar(old).ToJsonString() Then Return
        Dim fresh = StarterBars.CenterBar()
        If SaveBar(fresh) Is Nothing Then Bars(Bars.IndexOf(bar)) = fresh
    End Sub

    Public Sub Load()
        Bars.Clear()
        UserCommands.Clear()
        Problems.Clear()
        Dim files As New List(Of String)()
        Try
            If Directory.Exists(BarsFolder) Then
                files = Directory.GetFiles(BarsFolder).
                    Where(Function(f) Path.GetExtension(f).Equals(".json", StringComparison.OrdinalIgnoreCase)).
                    OrderBy(Function(f) Path.GetFileNameWithoutExtension(f), StringComparer.OrdinalIgnoreCase).ToList()
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Problems.Add(New BarProblem(BarsFolderName, BarProblem.Unreadable))
        End Try
        For Each file In files
            Dim bar As CommandBar = Nothing
            Dim reason = ReadFile(file, Sub(root) bar = ReadBar(root, Path.GetFileNameWithoutExtension(file)))
            ' Two files for one place (a sync client's conflict copy): the first by name wins.
            If reason Is Nothing AndAlso BarAt(bar.Place, bar.Slot) IsNot Nothing Then reason = BarProblem.Place
            If reason Is Nothing Then
                Bars.Add(bar)
            Else
                Problems.Add(New BarProblem(Path.GetFileName(file), reason))
            End If
        Next
        If System.IO.File.Exists(UserCommandsPath) Then
            Dim commands As List(Of UserCommand) = Nothing
            Dim reason = ReadFile(UserCommandsPath, Sub(root) commands = ReadCommands(root))
            If reason Is Nothing Then
                UserCommands.AddRange(commands)
            Else
                Problems.Add(New BarProblem(UserCommandsFileName, reason))
            End If
        End If
    End Sub

    ' Nothing = written; else why not. A file on disk that cannot be read is never overwritten.
    Public Function SaveBar(bar As CommandBar) As BarProblem
        Dim shown = bar.FileName & ".json"
        If Not IsFileName(bar.FileName) Then Return New BarProblem(shown, BarProblem.Broken)
        Return Write(BarPath(bar.FileName), shown, WriteBar(bar), Sub(root) ReadBar(root, bar.FileName))
    End Function

    Public Function SaveUserCommands() As BarProblem
        Return Write(UserCommandsPath, UserCommandsFileName, WriteCommands(UserCommands), Sub(root) ReadCommands(root))
    End Function

    ' Deletes a bar's file and removes it from Bars (FILEDO-1622).
    Public Function DeleteBar(bar As CommandBar) As BarProblem
        If bar Is Nothing OrElse Not IsFileName(bar.FileName) Then Return New BarProblem(If(bar?.FileName, ""), BarProblem.Broken)
        Dim shown = bar.FileName & ".json"
        Dim filePath = BarPath(bar.FileName)
        Try
            If File.Exists(filePath) Then File.Delete(filePath)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return New BarProblem(shown, BarProblem.Unreadable)
        End Try
        Bars.Remove(bar)
        Return Nothing
    End Function

    ' Restores the centre bar between the panels to its default starter buttons, removing any
    ' imported centre bar file (such as tc-vertical.json).
    Public Function ResetCenterBar() As BarProblem
        Dim fresh = StarterBars.CenterBar()
        Dim problem = SaveBar(fresh)
        If problem IsNot Nothing Then Return problem
        Dim oldCenters = Bars.Where(Function(b) b.Place = BarPlace.Center).ToList()
        For Each old In oldCenters
            If Not SameName(old, fresh) Then
                Dim delErr = DeleteBar(old)
                If delErr IsNot Nothing Then Return delErr
            Else
                Bars.Remove(old)
            End If
        Next
        Bars.Add(fresh)
        Return Nothing
    End Function

    ' Restores all shipped starter bars (FileDO, My programs, User, Center), removing any custom or
    ' imported bar JSON files in bars\. Never touches user-commands.json.
    Public Function ResetAllToStarters() As BarProblem
        Try
            If Directory.Exists(BarsFolder) Then
                For Each f In Directory.GetFiles(BarsFolder, "*.json")
                    File.Delete(f)
                Next
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return New BarProblem(BarsFolderName, BarProblem.Unreadable)
        End Try
        Bars.Clear()
        Try
            Dim sample = ChainFiles.Resolve(Folder, ChainFiles.SampleFile)
            If Not System.IO.File.Exists(sample) Then ChainFiles.Save(sample, ChainFiles.Sample())
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            ' Starter bars are still written if the sample chain cannot be written.
        End Try
        For Each bar In StarterBars.Create()
            Dim problem = SaveBar(bar)
            If problem IsNot Nothing Then Return problem
        Next
        Load()
        Return Nothing
    End Function

    ' Next available top-bar place: Category slots 1..5 first, then BarPlace.Top (slot 0).
    Public Function NextFreeTopPlace(ByRef place As BarPlace, ByRef slot As Integer) As Boolean
        For s = 1 To CategoryCount
            If BarAt(BarPlace.Category, s) Is Nothing Then
                place = BarPlace.Category
                slot = s
                Return True
            End If
        Next
        If BarAt(BarPlace.Top, 0) Is Nothing Then
            place = BarPlace.Top
            slot = 0
            Return True
        End If
        Return False
    End Function

    ' Builds a safe, unused bar file stem from a display caption.
    Public Function MakeUniqueFileName(caption As String) As String
        Dim raw = If(caption, "").Trim().ToLowerInvariant()
        Dim sb As New StringBuilder()
        Dim lastDash = False
        For Each ch In raw
            If Char.IsLetterOrDigit(ch) OrElse ch = "_"c Then
                sb.Append(ch)
                lastDash = False
            ElseIf ch = " "c OrElse ch = "-"c Then
                If Not lastDash AndAlso sb.Length > 0 Then
                    sb.Append("-"c)
                    lastDash = True
                End If
            End If
            If sb.Length >= 48 Then Exit For
        Next
        Dim stem = sb.ToString().Trim("-"c)
        If stem.Length = 0 Then stem = "custom-bar"
        For n = 1 To 999
            Dim candidate = If(n = 1, stem, stem & "-" & n.ToString(Globalization.CultureInfo.InvariantCulture))
            Dim taken = Bars.Any(Function(b) String.Equals(b.FileName, candidate, StringComparison.OrdinalIgnoreCase)) OrElse
                        File.Exists(BarPath(candidate))
            If Not taken AndAlso IsFileName(candidate) Then Return candidate
        Next
        Return "custom-bar-" & DateTime.UtcNow.Ticks.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

    ' ---- export and import -----------------------------------------------------------------------

    ' Everything loaded, as one object: the bars' and user commands' part of the settings export.
    ' FILEDO-0554: "chains" carries the text of every chain file a button names by bare name (the file in
    ' "chains" beside the settings), so a chain button works on a PC without the shared settings folder.
    ' A file that is missing, too big, unreadable or holding a password stays out. Older readers ignore it.
    Public Function ExportPart() As JsonObject
        Dim barList As New JsonArray()
        For Each bar In Bars
            Dim node = WriteBar(bar)
            node("file") = bar.FileName
            barList.Add(node)
        Next
        Dim chains As New JsonObject()
        For Each chainRun In ChainRuns(Bars.SelectMany(Function(b) b.Items))
            Dim name = BareChainName(chainRun.Target)
            If name Is Nothing OrElse chains.ContainsKey(name) Then Continue For
            Dim text = ReadChainText(Path.Combine(Folder, ChainFiles.FolderName, name))
            If text IsNot Nothing AndAlso Not BarSecrets.HasPassword(text) Then chains(name) = text
        Next
        Return New JsonObject() From {{"schemaVersion", SchemaVersion}, {"bars", barList},
                                      {"userCommands", WriteCommands(UserCommands)}, {"chains", chains}}
    End Function

    ' Every chain run of these items, sub-bars and Shift/Ctrl-click runs included.
    Private Shared Iterator Function ChainRuns(items As IEnumerable(Of BarItem)) As IEnumerable(Of ButtonRun)
        For Each item In items
            For Each chainRun In {item.Run, item.ShiftClick, item.CtrlClick}
                If chainRun IsNot Nothing AndAlso chainRun.Kind = ButtonKind.Chain Then Yield chainRun
            Next
            For Each inner In ChainRuns(item.Items)
                Yield inner
            Next
        Next
    End Function

    ' The target as a bare file name in "chains", or Nothing for a path, a variable or an empty target.
    Public Shared Function BareChainName(target As String) As String
        Dim name = If(target, "").Trim().Trim(""""c)
        If name.Length = 0 OrElse name.Length > 128 OrElse name = "." OrElse name = ".." OrElse name.Contains("%"c) Then Return Nothing
        If name.IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 OrElse name <> name.Trim(" "c, "."c) Then Return Nothing
        Return name
    End Function

    ' A chain file's text, or Nothing when it is missing, too big or unreadable.
    Private Shared Function ReadChainText(filePath As String) As String
        Try
            If Not File.Exists(filePath) OrElse New FileInfo(filePath).Length > MaxFileBytes Then Return Nothing
            Return File.ReadAllText(filePath, Encoding.UTF8)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return Nothing
        End Try
    End Function

    ' Writes an imported chain file into "chains" and returns the name it lives under, or Nothing when it
    ' could not be written. A file of that name with other text is never overwritten: the chain goes under
    ' the first free "<stem>-2", "<stem>-3".. name (or one that already holds the same text).
    Private Function PlaceChain(name As String, text As String) As String
        Dim folderPath = Path.Combine(Folder, ChainFiles.FolderName)
        Dim stem = name
        Dim ending = ""
        If name.EndsWith(ChainFiles.Ending, StringComparison.OrdinalIgnoreCase) AndAlso name.Length > ChainFiles.Ending.Length Then
            stem = name.Substring(0, name.Length - ChainFiles.Ending.Length)
            ending = name.Substring(stem.Length)
        End If
        For n = 1 To 100
            Dim candidate = If(n = 1, name, stem & "-" & n.ToString(Globalization.CultureInfo.InvariantCulture) & ending)
            Dim filePath = Path.Combine(folderPath, candidate)
            If File.Exists(filePath) Then
                If ReadChainText(filePath) = text Then Return candidate
                Continue For
            End If
            Dim temp As String = Nothing
            Try
                Directory.CreateDirectory(folderPath)
                temp = AtomicFile.NewTemporaryPath(filePath)
                Dim bytes = New UTF8Encoding(False).GetBytes(text)
                Using fs As New FileStream(temp, FileMode.CreateNew, FileAccess.Write, FileShare.None, 4096, FileOptions.WriteThrough)
                    fs.Write(bytes, 0, bytes.Length)
                    fs.Flush(True)
                End Using
                File.Move(temp, filePath, False)
                Return candidate
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                CommanderAppData.LogSaveFailure("BarFiles.PlaceChain", filePath, ex)
                Return Nothing
            Finally
                If temp IsNot Nothing AndAlso File.Exists(temp) Then
                    Try
                        File.Delete(temp)
                    Catch
                    End Try
                End If
            End Try
        Next
        Return Nothing
    End Function

    ' Takes a part written by ExportPart. All of it is checked first; a part that is refused changes
    ' nothing. replace = the loaded bars and commands become exactly the part's (a refused file on disk
    ' stays); else the part's bars overwrite those of the same name or place and its commands those of
    ' the same id. The caller keeps the old part for its undo.
    Public Function ImportPart(part As JsonNode, replace As Boolean) As BarProblem
        Const shown = "import"
        Dim incoming As New List(Of CommandBar)()
        Dim commands As New List(Of UserCommand)()
        Dim chains As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim reason = Parse(If(part Is Nothing, "", part.ToJsonString()),
            Sub(root)
                CheckVersion(root)
                For Each element In Member(root, "bars", JsonValueKind.Array).EnumerateArray()
                    Dim name = Text(element, "file")
                    If Not IsFileName(name) Then Throw New RefusedFile(BarProblem.Broken)
                    Dim bar = ReadBar(element, name)
                    If incoming.Any(Function(b) SameName(b, bar) OrElse (b.Place = bar.Place AndAlso b.Slot = bar.Slot)) Then
                        Throw New RefusedFile(BarProblem.Place)
                    End If
                    incoming.Add(bar)
                Next
                commands = ReadCommands(Member(root, "userCommands", JsonValueKind.Object))
                Dim chainsNode As JsonElement = Nothing
                If root.TryGetProperty("chains", chainsNode) Then
                    If chainsNode.ValueKind <> JsonValueKind.Object Then Throw New RefusedFile(BarProblem.Broken)
                    For Each entry In chainsNode.EnumerateObject()
                        If BareChainName(entry.Name) <> entry.Name OrElse entry.Value.ValueKind <> JsonValueKind.String OrElse
                           chains.ContainsKey(entry.Name) Then Throw New RefusedFile(BarProblem.Broken)
                        Dim text = entry.Value.GetString()
                        If text.Length > MaxFileBytes Then Throw New RefusedFile(BarProblem.Broken)
                        If BarSecrets.HasPassword(text) Then Throw New RefusedFile(BarProblem.Secret)
                        chains(entry.Name) = text
                    Next
                End If
            End Sub)
        If reason IsNot Nothing Then Return New BarProblem(shown, reason)

        ' The chain files first, so a renamed one is what the imported buttons name.
        Dim chainFailed As BarProblem = Nothing
        For Each pair In chains
            Dim placed = PlaceChain(pair.Key, pair.Value)
            If placed Is Nothing Then
                chainFailed = New BarProblem(pair.Key, BarProblem.Unreadable)
            ElseIf placed <> pair.Key Then
                For Each chainRun In ChainRuns(incoming.SelectMany(Function(b) b.Items))
                    If String.Equals(BareChainName(chainRun.Target), pair.Key, StringComparison.OrdinalIgnoreCase) Then chainRun.Target = placed
                Next
            End If
        Next

        Load()
        Dim replaced = Bars.Where(Function(old) Not incoming.Any(Function(b) SameName(b, old)) AndAlso
            (replace OrElse incoming.Any(Function(b) b.Place = old.Place AndAlso b.Slot = old.Slot))).ToList()
        Dim failed As BarProblem = Nothing
        For Each bar In incoming
            failed = If(SaveBar(bar), failed)
        Next
        If failed Is Nothing Then
            For Each old In replaced
                Try
                    System.IO.File.Delete(BarPath(old.FileName))
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    failed = New BarProblem(old.FileName & ".json", BarProblem.Unreadable)
                End Try
            Next
        End If
        If Not replace Then
            commands = UserCommands.Where(Function(o) Not commands.Any(Function(c) String.Equals(c.Id, o.Id, StringComparison.OrdinalIgnoreCase))).
                Concat(commands).ToList()
        End If
        UserCommands.Clear()
        UserCommands.AddRange(commands)
        failed = If(SaveUserCommands(), failed)
        Load()
        Return If(failed, chainFailed)
    End Function

    Private Shared Function SameName(a As CommandBar, b As CommandBar) As Boolean
        Return String.Equals(a.FileName, b.FileName, StringComparison.OrdinalIgnoreCase)
    End Function

    ' A bar's name as a file name: letters, digits, space, "-" and "_" only, so no path gets in.
    Public Shared Function IsFileName(name As String) As Boolean
        Return Not String.IsNullOrWhiteSpace(name) AndAlso name.Length <= 64 AndAlso name = name.Trim() AndAlso
               name.All(Function(c) Char.IsLetterOrDigit(c) OrElse c = " "c OrElse c = "-"c OrElse c = "_"c)
    End Function

    ' ---- reading ---------------------------------------------------------------------------------

    Private NotInheritable Class RefusedFile
        Inherits Exception
        Public ReadOnly Property ReasonKey As String
        Public Sub New(reasonKey As String)
            Me.ReasonKey = reasonKey
        End Sub
    End Class

    Private Shared Function ReadFile(filePath As String, take As Action(Of JsonElement)) As String
        Dim content As String
        Try
            If New FileInfo(filePath).Length > MaxFileBytes Then Return BarProblem.Broken
            content = File.ReadAllText(filePath, Encoding.UTF8)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return BarProblem.Unreadable
        End Try
        Return Parse(content, take)
    End Function

    Private Shared Function Parse(content As String, take As Action(Of JsonElement)) As String
        Try
            Dim options As New JsonDocumentOptions With {.CommentHandling = JsonCommentHandling.Skip, .AllowTrailingCommas = True}
            Using document = JsonDocument.Parse(content, options)
                If document.RootElement.ValueKind <> JsonValueKind.Object Then Return BarProblem.Broken
                take.Invoke(document.RootElement)
            End Using
            Return Nothing
        Catch ex As RefusedFile
            Return ex.ReasonKey
        Catch ex As Exception When TypeOf ex Is JsonException OrElse TypeOf ex Is InvalidOperationException
            Return BarProblem.Broken
        End Try
    End Function

    Private Shared Sub CheckVersion(root As JsonElement)
        Dim value As JsonElement = Nothing
        Dim number As Integer
        If Not root.TryGetProperty("schemaVersion", value) OrElse value.ValueKind <> JsonValueKind.Number OrElse
           Not value.TryGetInt32(number) Then Throw New RefusedFile(BarProblem.Broken)
        If number <> SchemaVersion Then Throw New RefusedFile(BarProblem.Version)
    End Sub

    Private Shared Function Member(node As JsonElement, name As String, kind As JsonValueKind) As JsonElement
        Dim value As JsonElement = Nothing
        If Not node.TryGetProperty(name, value) OrElse value.ValueKind <> kind Then Throw New RefusedFile(BarProblem.Broken)
        Return value
    End Function

    ' An optional text member: absent = ""; anything but a string refuses the file.
    Private Shared Function Text(node As JsonElement, name As String) As String
        Dim value As JsonElement = Nothing
        If Not node.TryGetProperty(name, value) Then Return ""
        If value.ValueKind <> JsonValueKind.String Then Throw New RefusedFile(BarProblem.Broken)
        Return value.GetString()
    End Function

    Private Shared Function Number(node As JsonElement, name As String) As Integer
        Dim value As JsonElement = Nothing
        If Not node.TryGetProperty(name, value) Then Return 0
        Dim result As Integer
        If value.ValueKind <> JsonValueKind.Number OrElse Not value.TryGetInt32(result) Then Throw New RefusedFile(BarProblem.Broken)
        Return result
    End Function

    Private Shared Function Flag(node As JsonElement, name As String) As Boolean
        Dim value As JsonElement = Nothing
        If Not node.TryGetProperty(name, value) Then Return False
        If value.ValueKind <> JsonValueKind.True AndAlso value.ValueKind <> JsonValueKind.False Then Throw New RefusedFile(BarProblem.Broken)
        Return value.GetBoolean()
    End Function

    ' An enum written as its camel-case name; a name this version does not know refuses the file.
    Private Shared Function Word(Of T As Structure)(value As String) As T
        For Each candidate In [Enum].GetValues(GetType(T)).Cast(Of T)()
            If String.Equals(Camel(candidate.ToString()), value, StringComparison.Ordinal) Then Return candidate
        Next
        Throw New RefusedFile(BarProblem.Broken)
    End Function

    Private Shared Function Camel(name As String) As String
        Return Char.ToLowerInvariant(name(0)) & name.Substring(1)
    End Function

    Private Shared Function ReadBar(root As JsonElement, fileName As String) As CommandBar
        CheckVersion(root)
        If Text(root, "type") <> BarType Then Throw New RefusedFile(BarProblem.Broken)
        Dim bar As New CommandBar() With {.FileName = fileName, .Place = Word(Of BarPlace)(Text(root, "place")),
                                          .Slot = Number(root, "slot"), .Caption = Text(root, "caption"), .TextKey = Text(root, "textKey")}
        If bar.Place = BarPlace.Category Then
            If bar.Slot < 1 OrElse bar.Slot > CategoryCount Then Throw New RefusedFile(BarProblem.Broken)
        ElseIf bar.Slot <> 0 Then
            Throw New RefusedFile(BarProblem.Broken)
        End If
        ReadItems(Member(root, "items", JsonValueKind.Array), bar.Items, 0)
        Return bar
    End Function

    Friend Shared Sub ReadItems(array As JsonElement, into As List(Of BarItem), depth As Integer)
        If depth > MaxDepth Then Throw New RefusedFile(BarProblem.Broken)
        For Each element In array.EnumerateArray()
            If element.ValueKind <> JsonValueKind.Object Then Throw New RefusedFile(BarProblem.Broken)
            Dim item As New BarItem() With {.Type = Word(Of BarItemType)(Text(element, "type"))}
            If item.Type <> BarItemType.Separator Then
                item.Caption = Text(element, "caption")
                item.TextKey = Text(element, "textKey")
                item.Icon = Text(element, "icon")
                item.Key = Text(element, "key")
            End If
            If item.Type = BarItemType.SubBar Then
                ReadItems(Member(element, "items", JsonValueKind.Array), item.Items, depth + 1)
            ElseIf item.Type = BarItemType.Button Then
                item.Run = ReadRun(Member(element, "run", JsonValueKind.Object))
                Dim variant1 As JsonElement = Nothing
                If element.TryGetProperty("shiftClick", variant1) Then item.ShiftClick = ReadRun(variant1)
                Dim variant2 As JsonElement = Nothing
                If element.TryGetProperty("ctrlClick", variant2) Then item.CtrlClick = ReadRun(variant2)
            End If
            into.Add(item)
        Next
    End Sub

    Private Shared Function ReadRun(node As JsonElement) As ButtonRun
        If node.ValueKind <> JsonValueKind.Object Then Throw New RefusedFile(BarProblem.Broken)
        Dim mode = Text(node, "runMode")
        Dim run As New ButtonRun() With {
            .Kind = Word(Of ButtonKind)(Text(node, "kind")), .Target = Text(node, "target"),
            .Parameters = Text(node, "parameters"), .WorkingFolder = Text(node, "workingFolder"),
            .RunMode = If(mode.Length = 0, ButtonRunMode.Start, Word(Of ButtonRunMode)(mode)),
            .Queue = Text(node, "queue"), .RunAsAdmin = Flag(node, "runAsAdmin")}
        If run.Target.Length = 0 Then Throw New RefusedFile(BarProblem.Broken)
        If BarSecrets.HasPassword(run.Parameters, run.Target) Then Throw New RefusedFile(BarProblem.Secret)
        Return run
    End Function

    Private Shared Function ReadCommands(root As JsonElement) As List(Of UserCommand)
        CheckVersion(root)
        If Text(root, "type") <> UserCommandsType Then Throw New RefusedFile(BarProblem.Broken)
        Dim result As New List(Of UserCommand)()
        Dim ids As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each element In Member(root, "commands", JsonValueKind.Array).EnumerateArray()
            If element.ValueKind <> JsonValueKind.Object Then Throw New RefusedFile(BarProblem.Broken)
            Dim mode = Text(element, "runMode")
            Dim command As New UserCommand() With {
                .Id = Text(element, "id"), .Name = Text(element, "name"), .Program = Text(element, "program"),
                .Parameters = Text(element, "parameters"), .WorkingFolder = Text(element, "workingFolder"),
                .RunMode = If(mode.Length = 0, ButtonRunMode.Start, Word(Of ButtonRunMode)(mode)),
                .Queue = Text(element, "queue"), .RunAsAdmin = Flag(element, "runAsAdmin"),
                .PerFile = Flag(element, "perFile"), .FileKinds = Text(element, "fileKinds")}
            If command.Id.Length = 0 OrElse command.Program.Length = 0 OrElse Not ids.Add(command.Id) Then
                Throw New RefusedFile(BarProblem.Broken)
            End If
            If BarSecrets.HasPassword(command.Parameters, command.Program) Then Throw New RefusedFile(BarProblem.Secret)
            result.Add(command)
        Next
        Return result
    End Function

    ' ---- writing ---------------------------------------------------------------------------------

    ' The new content passes the same reader as a file (so no damaged content and no password is
    ' written), and the file in place must be readable, or it stays.
    Private Function Write(filePath As String, shown As String, content As JsonObject, check As Action(Of JsonElement)) As BarProblem
        Dim options As New JsonSerializerOptions With {.WriteIndented = True, .Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping}
        Dim json = content.ToJsonString(options)
        Dim reason = Parse(json, check)
        If reason Is Nothing AndAlso File.Exists(filePath) Then reason = ReadFile(filePath, check)
        If reason IsNot Nothing Then Return New BarProblem(shown, reason)
        Try
            SettingsStore.WriteAtomic(filePath, Encoding.UTF8.GetBytes(json & vbLf))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return New BarProblem(shown, BarProblem.Unreadable)
        End Try
        Return Nothing
    End Function

    Private Shared Sub Put(node As JsonObject, name As String, value As String)
        If Not String.IsNullOrEmpty(value) Then node(name) = value
    End Sub

    Private Shared Function WriteBar(bar As CommandBar) As JsonObject
        Dim node As New JsonObject() From {{"schemaVersion", SchemaVersion}, {"type", BarType}, {"place", Camel(bar.Place.ToString())}}
        If bar.Slot <> 0 Then node("slot") = bar.Slot
        Put(node, "caption", bar.Caption)
        Put(node, "textKey", bar.TextKey)
        node("items") = WriteItems(bar.Items)
        Return node
    End Function

    Friend Shared Function WriteItems(items As IEnumerable(Of BarItem)) As JsonArray
        Dim array As New JsonArray()
        For Each item In items
            Dim node As New JsonObject() From {{"type", Camel(item.Type.ToString())}}
            If item.Type <> BarItemType.Separator Then
                Put(node, "caption", item.Caption)
                Put(node, "textKey", item.TextKey)
                Put(node, "icon", item.Icon)
                ' Canonical when it is a chord; else as the owner wrote it.
                Put(node, "key", If(KeyChord.Canonical(item.Key), item.Key))
            End If
            If item.Type = BarItemType.SubBar Then
                node("items") = WriteItems(item.Items)
            ElseIf item.Type = BarItemType.Button Then
                node("run") = WriteRun(item.Run)
                If item.ShiftClick IsNot Nothing Then node("shiftClick") = WriteRun(item.ShiftClick)
                If item.CtrlClick IsNot Nothing Then node("ctrlClick") = WriteRun(item.CtrlClick)
            End If
            array.Add(node)
        Next
        Return array
    End Function

    Private Shared Function WriteRun(run As ButtonRun) As JsonObject
        Dim node As New JsonObject() From {{"kind", Camel(run.Kind.ToString())}, {"target", run.Target}}
        Put(node, "parameters", run.Parameters)
        Put(node, "workingFolder", run.WorkingFolder)
        If run.RunMode <> ButtonRunMode.Start Then node("runMode") = Camel(run.RunMode.ToString())
        Put(node, "queue", run.Queue)
        If run.RunAsAdmin Then node("runAsAdmin") = True
        Return node
    End Function

    Private Shared Function WriteCommands(commands As IEnumerable(Of UserCommand)) As JsonObject
        Dim array As New JsonArray()
        For Each entry In commands
            Dim node As New JsonObject() From {{"id", entry.Id}}
            Put(node, "name", entry.Name)
            node("program") = entry.Program
            Put(node, "parameters", entry.Parameters)
            Put(node, "workingFolder", entry.WorkingFolder)
            If entry.RunMode <> ButtonRunMode.Start Then node("runMode") = Camel(entry.RunMode.ToString())
            Put(node, "queue", entry.Queue)
            If entry.RunAsAdmin Then node("runAsAdmin") = True
            If entry.PerFile Then node("perFile") = True
            Put(node, "fileKinds", entry.FileKinds)
            array.Add(node)
        Next
        Return New JsonObject() From {{"schemaVersion", SchemaVersion}, {"type", UserCommandsType}, {"commands", array}}
    End Function

End Class
