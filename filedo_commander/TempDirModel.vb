Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' What "filedo tempdir --json" answered, as the TEMP folder window shows it, and the sentences for the
' engine's refusals (FILEDO-1298). No window and no process here, so it is checked on its own.
Friend NotInheritable Class TempDirModel

    Friend NotInheritable Class DriveRow
        Public Root As String
        Public Kind As String
        Public FreeBytes As Long
        Public TotalBytes As Long

        Public ReadOnly Property Suggested As String
            Get
                Return Root.TrimEnd("\"c) & "\Temp"
            End Get
        End Property
    End Class

    ' The stored user value, expanded; Nothing when the account has none.
    Public UserTemp As String
    Public UserTmp As String
    Public MachineTemp As String
    Public MachineTmp As String
    Public DriveRoot As String
    Public DriveKind As String
    Public FreeBytes As Long?
    Public ReadOnly Drives As New List(Of DriveRow)()

    ' The folder a new program gets: the user's value, else the machine's.
    Public ReadOnly Property EffectiveTemp As String
        Get
            Return If(UserTemp, MachineTemp)
        End Get
    End Property

    Public ReadOnly Property EffectiveTmp As String
        Get
            Return If(UserTmp, MachineTmp)
        End Get
    End Property

    ' Nothing when the answer carries no TEMP data.
    Friend Shared Function Parse(answer As JsonNode) As TempDirModel
        Try
            Dim data = TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)
            Dim user = TryCast(data?("user"), JsonObject)
            Dim temp = TryCast(user?("TEMP"), JsonObject)
            If temp Is Nothing Then Return Nothing
            Dim machine = TryCast(data("machine"), JsonObject)
            Dim model As New TempDirModel() With {
                .UserTemp = Expanded(temp), .UserTmp = Expanded(user("TMP")),
                .MachineTemp = Expanded(machine?("TEMP")), .MachineTmp = Expanded(machine?("TMP"))}
            Dim folder = TryCast(temp("folder"), JsonObject)
            If folder IsNot Nothing Then
                model.DriveRoot = folder("driveRoot")?.ToString()
                model.DriveKind = folder("driveKind")?.ToString()
                If folder("freeBytes") IsNot Nothing Then model.FreeBytes = folder("freeBytes").GetValue(Of Long)()
            End If
            Dim candidates = TryCast(data("candidates"), JsonArray)
            If candidates IsNot Nothing Then
                For Each item In candidates.OfType(Of JsonObject)()
                    Dim kind = item("kind")?.ToString()
                    ' The engine refuses a RAM disk, so it is not offered.
                    If kind = "RAM" OrElse item("root") Is Nothing Then Continue For
                    model.Drives.Add(New DriveRow() With {
                        .Root = item("root").ToString(), .Kind = kind,
                        .FreeBytes = item("freeBytes").GetValue(Of Long)(), .TotalBytes = item("totalBytes").GetValue(Of Long)()})
                Next
            End If
            Return model
        Catch ex As Exception When TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is FormatException OrElse
                                   TypeOf ex Is NullReferenceException
            Return Nothing
        End Try
    End Function

    Private Shared Function Expanded(node As JsonNode) As String
        Dim value = TryCast(node, JsonObject)
        Dim text = value?("expanded")?.ToString()
        Return If(String.IsNullOrEmpty(text), Nothing, text)
    End Function

    ' The engine's own words (tempdir_set_cmd.go) to a sentence key. The first match wins.
    Private Shared ReadOnly Refusals As String()() = {
        New String() {"cannot contain % or ;", "tmp.ref.chars"},
        New String() {"network drive", "tmp.ref.network"},
        New String() {"network or device path", "tmp.ref.network"},
        New String() {"subst drive", "tmp.ref.subst"},
        New String() {"removable drive", "tmp.ref.external"},
        New String() {"optical drive", "tmp.ref.external"},
        New String() {"on a RAM disk", "tmp.ref.external"},
        New String() {"not on a fixed local drive", "tmp.ref.external"},
        New String() {"not an internal disk", "tmp.ref.external"},
        New String() {"not NTFS or ReFS", "tmp.ref.fileSystem"},
        New String() {"drive root cannot be TEMP", "tmp.ref.root"},
        New String() {"inside the Windows folder", "tmp.ref.system"},
        New String() {"data folder", "tmp.ref.system"},
        New String() {"junction, link or mount point", "tmp.ref.link"},
        New String() {"another account owns", "tmp.ref.owner"},
        New String() {"is not empty", "tmp.ref.notEmpty"},
        New String() {"is a file, not a folder", "tmp.ref.isFile"},
        New String() {"cannot be verified", "tmp.ref.unverified"},
        New String() {"owner cannot be read", "tmp.ref.unverified"},
        New String() {"cannot compare it", "tmp.ref.unverified"}}

    ' A readable sentence for a run that did not end well. An unknown refusal keeps the engine's words.
    Friend Shared Function ProblemText(answer As JsonNode, exitCode As Integer, lang As String) As String
        Dim message As String = Nothing
        Dim reason As String = Nothing
        Try
            message = TryCast(answer, JsonObject)?("message")?.ToString()
            reason = TryCast(answer, JsonObject)?("reason")?.ToString()
        Catch ex As InvalidOperationException
        End Try
        If reason = "protected-target" OrElse reason = "bad-argument" Then
            Dim words = OwnWords(message)
            For Each row In Refusals
                If words.Contains(row(0), StringComparison.OrdinalIgnoreCase) Then Return TempDirTexts.T(row(1), lang)
            Next
        End If
        Dim said = If(String.IsNullOrWhiteSpace(message), "exit " & exitCode.ToString(Globalization.CultureInfo.InvariantCulture), message)
        Return String.Format(TempDirTexts.T("tmp.failed", lang), said)
    End Function

    ' The message without the quoted path, so a folder's name cannot choose the sentence.
    Private Shared Function OwnWords(message As String) As String
        If String.IsNullOrEmpty(message) Then Return ""
        Return Text.RegularExpressions.Regex.Replace(message, """(?:\\.|[^""\\])*""", """""")
    End Function

End Class
