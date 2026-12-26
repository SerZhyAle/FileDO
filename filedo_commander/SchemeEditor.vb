Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes

' The user's own panel schemes (FILEDO-0466): a built-in scheme stays read-only, "Save as my scheme"
' writes a copy into the settings folder, and only such a copy takes new colours. A Total Commander
' colour file is read into new user schemes. Every file is parsed before it is written, so a scheme
' the window would refuse never reaches the disk.
Public NotInheritable Class SchemeEditor

    Public Const BaseProperty As String = "base"

    Public Shared Function Hex(c As Color) As String
        Return String.Format(Globalization.CultureInfo.InvariantCulture, "#{0:X2}{1:X2}{2:X2}", c.R, c.G, c.B)
    End Function

    ' A scheme file holds opaque colours: a translucent one is written as it looks on the surface.
    Private Shared Function Opaque(c As Color, surface As Color) As Color
        If c.A = 255 Then Return c
        Return Sza.UiKit.Host.KitPalette.Blend(c, surface, c.A / 255.0)
    End Function

    Friend Shared Function SanitizeSlug(raw As String, fallback As String) As String
        Dim sb As New StringBuilder()
        Dim lastDash = False
        For Each ch In If(raw, "").Trim().ToLowerInvariant()
            If (ch >= "a"c AndAlso ch <= "z"c) OrElse (ch >= "0"c AndAlso ch <= "9"c) Then
                sb.Append(ch)
                lastDash = False
            ElseIf sb.Length > 0 AndAlso Not lastDash Then
                sb.Append("-"c)
                lastDash = True
            End If
        Next
        Dim slug = sb.ToString().Trim("-"c)
        Return If(slug.Length > 0, slug, fallback)
    End Function

    ' A new file id in the user folder that neither a built-in nor a user file holds yet.
    Private Shared Function FreeId(userFolder As String, wanted As String, Optional ByRef number As Integer = 0) As String
        Dim id = wanted
        Dim n = 2
        number = 0
        While File.Exists(Path.Combine(userFolder, id & ".json")) OrElse SchemeLibrary.BuiltinOrder.Contains(id)
            id = wanted & "-" & n.ToString(Globalization.CultureInfo.InvariantCulture)
            number = n
            n += 1
        End While
        Return id
    End Function

    Friend Shared Function WriteNewUserScheme(userFolder As String, wantedSlug As String, name As String, root As JsonObject, ByRef problem As String) As String
        Dim number = 0
        Dim id = FreeId(userFolder, wantedSlug, number)
        Dim finalName = If(String.IsNullOrWhiteSpace(name), wantedSlug, name.Trim())
        If number > 0 Then finalName &= " " & number.ToString(Globalization.CultureInfo.InvariantCulture)
        root("name") = finalName
        Return If(Write(userFolder, id, root, problem), id, Nothing)
    End Function

    Private Shared Function ToPortableJson(shown As PanelScheme, Optional baseId As String = Nothing) As JsonObject
        Dim root As New JsonObject From {
            {"format", PanelScheme.FormatId},
            {"name", shown.Name},
            {"dark", shown.IsDark},
            {"cursor", If(shown.CursorFrame, "frame", "bar")},
            {"folderCapitals", shown.FolderCapitals},
            {"folderBrackets", shown.FolderBrackets},
            {"font", New JsonObject From {{"panel", shown.PanelFont}, {"commandLine", shown.MonoFont}}}
        }
        If Not String.IsNullOrEmpty(baseId) Then root(BaseProperty) = baseId
        If shown.ExactColors Then root("exactColors") = True
        If shown.FollowsWindows Then
            root("follow") = "windows"
            Return root
        End If
        Dim colors As New JsonObject()
        For Each role In shown.Roles.ToList()
            colors(role) = Hex(Opaque(shown.ColorOf(role), shown.ColorOf("surface")))
        Next
        root("colors") = colors
        Return root
    End Function

    Private Shared Function Write(userFolder As String, id As String, root As JsonObject, ByRef problem As String) As Boolean
        Dim json = root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf
        If PanelScheme.Parse(json, id, "user", problem) Is Nothing Then Return False
        Try
            SettingsStore.WriteAtomic(Path.Combine(userFolder, id & ".json"), Encoding.UTF8.GetBytes(json))
            Return True
        Catch ex As Exception
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.cannotWrite"), ex.Message)
            Return False
        End Try
    End Function

    ' A copy of what a scheme draws now as a new user scheme; its id, or Nothing with the reason.
    Public Shared Function SaveAs(userFolder As String, shown As PanelScheme, baseId As String, name As String, ByRef problem As String) As String
        problem = Nothing
        Dim colors As New JsonObject()
        For Each role In shown.Roles.ToList()
            colors(role) = Hex(Opaque(shown.ColorOf(role), shown.ColorOf("surface")))
        Next
        Dim number = 0
        Dim id = FreeId(userFolder, "my-" & If(String.IsNullOrEmpty(baseId), "scheme", baseId), number)
        If number > 0 Then name &= " " & number.ToString(Globalization.CultureInfo.InvariantCulture)
        Dim root As New JsonObject From {
            {"format", PanelScheme.FormatId}, {"name", name}, {BaseProperty, baseId},
            {"dark", shown.IsDark}, {"cursor", If(shown.CursorFrame, "frame", "bar")},
            {"folderCapitals", shown.FolderCapitals}, {"folderBrackets", shown.FolderBrackets},
            {"font", New JsonObject From {{"panel", shown.PanelFont}, {"commandLine", shown.MonoFont}}},
            {"colors", colors}}
        Return If(Write(userFolder, id, root, problem), id, Nothing)
    End Function

    Private Shared Function ReadRoot(scheme As PanelScheme) As JsonObject
        If scheme Is Nothing OrElse scheme.Origin <> "user" OrElse String.IsNullOrEmpty(scheme.SourcePath) Then Return Nothing
        Try
            Return TryCast(JsonNode.Parse(File.ReadAllText(scheme.SourcePath), Nothing,
                                          New JsonDocumentOptions() With {.AllowTrailingCommas = True, .CommentHandling = JsonCommentHandling.Skip}), JsonObject)
        Catch
            Return Nothing
        End Try
    End Function

    ' The id of the scheme a user copy was made from, or Nothing.
    Public Shared Function BaseOf(scheme As PanelScheme) As String
        Dim value = TryCast(ReadRoot(scheme)?(BaseProperty), JsonValue)
        Dim text As String = Nothing
        Return If(value IsNot Nothing AndAlso value.TryGetValue(text), text, Nothing)
    End Function

    Private Shared Function Change(scheme As PanelScheme, edit As Action(Of JsonObject), ByRef problem As String) As Boolean
        problem = Nothing
        Dim root = ReadRoot(scheme)
        If root Is Nothing Then
            problem = CommanderText.T("tc.scheme.ownOnly")
            Return False
        End If
        edit(root)
        Return Write(Path.GetDirectoryName(scheme.SourcePath), scheme.Id, root, problem)
    End Function

    Public Shared Function SetColor(scheme As PanelScheme, role As String, c As Color, ByRef problem As String) As Boolean
        Return Change(scheme, Sub(root)
                                  Dim colors = TryCast(root("colors"), JsonObject)
                                  If colors Is Nothing Then Return
                                  colors(role) = Hex(c)
                                  If role = "mark.text" AndAlso scheme.CursorFrame Then colors("mark.cursor") = Hex(c)
                                  root("exactColors") = True
                              End Sub, problem)
    End Function

    Public Shared Function ClearColor(scheme As PanelScheme, role As String, ByRef problem As String) As Boolean
        If Not PanelScheme.OptionalRoles.Contains(role) AndAlso Not PanelScheme.IsUserRuleRole(role) Then
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.missingRole"), role)
            Return False
        End If
        Return Change(scheme, Sub(root)
                                  Dim colors = TryCast(root("colors"), JsonObject)
                                  If colors IsNot Nothing Then colors.Remove(role)
                              End Sub, problem)
    End Function

    ' Exports a built-in or user scheme (resolved to effective colours) to a single portable JSON file.
    Public Shared Function ExportScheme(scheme As PanelScheme, isDark As Boolean, targetPath As String, ByRef problem As String) As Boolean
        problem = Nothing
        If scheme Is Nothing Then
            problem = CommanderText.T("tc.scheme.missingColors")
            Return False
        End If
        Dim effective = SchemeLibrary.Effective(scheme, isDark, False)
        If effective Is Nothing Then
            problem = CommanderText.T("tc.scheme.missingColors")
            Return False
        End If
        Dim root = ToPortableJson(effective)
        Dim json = root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True}) & vbLf
        If PanelScheme.Parse(json, If(String.IsNullOrEmpty(effective.Id), "exported", effective.Id), "user", problem) Is Nothing Then Return False
        Try
            SettingsStore.WriteAtomic(targetPath, Encoding.UTF8.GetBytes(json))
            Return True
        Catch ex As Exception
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.cannotWrite"), ex.Message)
            Return False
        End Try
    End Function

    ' Imports a single portable scheme JSON file after validating it with PanelScheme.Load/Parse.
    ' Refuses malformed files with a plain reason and leaves the user folder untouched.
    Public Shared Function ImportScheme(sourcePath As String, userFolder As String, ByRef problem As String) As String
        Dim parsed = PanelScheme.Load(sourcePath, "user", problem)
        If parsed Is Nothing Then Return Nothing
        Dim root = ToPortableJson(parsed)
        Dim stem = Path.GetFileNameWithoutExtension(sourcePath)
        Dim slug = SanitizeSlug(If(String.IsNullOrWhiteSpace(stem), parsed.Name, stem), "imported-scheme")
        Return WriteNewUserScheme(userFolder, slug, parsed.Name, root, problem)
    End Function

    ' Reads a Far Manager colour file (.farconfig / .reg) into a validated user scheme.
    Public Shared Function ReadFarFile(path As String, userFolder As String, defaultName As String, ByRef problem As String) As String
        Return FarColorReader.ReadFile(path, userFolder, defaultName, problem)
    End Function

    Public Shared Function SetCursorStyle(scheme As PanelScheme, frame As Boolean, ByRef problem As String) As Boolean
        Return Change(scheme, Sub(root) root("cursor") = If(frame, "frame", "bar"), problem)
    End Function

    ' The schemes of a Total Commander colour file: the light half from [Colors], the dark half from
    ' [ColorsDark]. The ids in that order (Nothing for a half the file has not); Nothing and a reason
    ' when the file holds no colour.
    Public Shared Function ReadTcFile(path As String, userFolder As String, name As String, ByRef problem As String) As String()
        Dim ini = TcIni.Load(path, problem)
        If ini Is Nothing Then Return Nothing
        Dim ids As String() = {Nothing, Nothing}
        Dim sections = {"Colors", "ColorsDark"}
        For half = 0 To 1
            Dim read As New TcSettings()
            TcReader.ReadColours(ini.Lines(sections(half)), read)
            If read.Colors.Count = 0 Then Continue For
            Dim json = TcTakeover.BuildSchemeJson(read, problem)
            If json Is Nothing Then Return Nothing
            Dim root = CType(JsonNode.Parse(json), JsonObject)
            root("name") = If(half = 0, name, name & " (dark)")
            root(BaseProperty) = If(half = 0, "total-commander-light", "total-commander-dark")
            Dim id = FreeId(userFolder, If(half = 0, "tc-colours", "tc-colours-dark"))
            If Not Write(userFolder, id, root, problem) Then Return Nothing
            ids(half) = id
        Next
        If ids(0) Is Nothing AndAlso ids(1) Is Nothing Then
            problem = CommanderText.T("tc.scheme.noColorsSection")
            Return Nothing
        End If
        problem = Nothing
        Return ids
    End Function

End Class
