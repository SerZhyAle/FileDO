Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Xml
Imports System.Xml.Linq

' Read-only reader of OneClickRunner and CyrFlip Quick launch scenario folders (FILEDO-0435, SCENARIO-FILE 0.15).
' Rules 7-11 and section 7 items A-F:
' - The scenario folder is opened read-only, always; nothing is written, renamed, normalized or deleted there.
' - Every corrupt or unsupported file is skipped, counted and named without breaking its neighbours.
' - Reading never runs anything and never touches or validates the scenario's target program.
' - No secret is ever written to or read from a scenario file.
Public Enum ScenarioType
    Executable = 0
    YtDlp = 1
End Enum

Public NotInheritable Class SavedScenario
    Public Property Id As Guid
    Public Property HasExplicitId As Boolean
    Public Property Name As String = ""
    Public Property Path As String = ""
    Public Property Arguments As String = ""
    Public Property WorkingDirectory As String = ""
    Public Property RunAsAdmin As Boolean
    Public Property Order As Integer
    Public Property Type As ScenarioType = ScenarioType.Executable
    Public Property Hotkey As String = ""
    ' "oneclickrunner" or "cyrflip"
    Public Property Source As String = ""
    Public Property FileName As String = ""

    Public Function DisplayName() As String
        If Not String.IsNullOrWhiteSpace(Name) Then Return Name.Trim()
        If Not String.IsNullOrWhiteSpace(Path) AndAlso Not String.Equals(Path.Trim(), ScenarioReader.YtDlpSentinel, StringComparison.Ordinal) Then
            Try
                Dim n = IO.Path.GetFileNameWithoutExtension(Path.Trim())
                If Not String.IsNullOrWhiteSpace(n) Then Return n
            Catch
            End Try
        End If
        Dim stem = IO.Path.GetFileNameWithoutExtension(If(FileName, ""))
        Return If(String.IsNullOrWhiteSpace(stem), Id.ToString("D"), stem)
    End Function
End Class

Public NotInheritable Class ScenarioProblem
    Public Property FileName As String = ""
    Public Property Reason As String = ""
End Class

Public NotInheritable Class ScenarioReadResult
    Public ReadOnly Property Scenarios As New List(Of SavedScenario)()
    Public ReadOnly Property Skipped As New List(Of ScenarioProblem)()
End Class

Public Module ScenarioReader

    Public Const YtDlpSentinel As String = "SPECIAL_YTDLP"
    Public Const MaxSupportedSchemaVersion As Integer = 1

    ' OneClickRunner's frozen folder (SCENARIO-FILE section 7 item F).
    Public Function DefaultOneClickRunnerFolder() As String
        Return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "OneClickRunner", "Scenarios")
    End Function

    ' CyrFlip Quick launch's folder.
    Public Function DefaultCyrFlipFolder() As String
        Return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "CyrFlip", "Scenarios")
    End Function

    ' Reads every *.xml file in `folder` read-only. Corrupt files are skipped, counted and named in Result.Skipped.
    Public Function ReadFolder(folder As String, source As String) As ScenarioReadResult
        Dim result As New ScenarioReadResult()
        If String.IsNullOrWhiteSpace(folder) OrElse Not Directory.Exists(folder) Then Return result
        Dim files As List(Of String)
        Try
            files = Directory.EnumerateFiles(folder, "*.xml", SearchOption.TopDirectoryOnly).
                OrderBy(Function(f) Path.GetFileName(f), StringComparer.OrdinalIgnoreCase).ToList()
        Catch
            Return result
        End Try
        For Each filePath In files
            Dim problem As ScenarioProblem = Nothing
            Dim item = ReadOne(filePath, source, problem)
            If item IsNot Nothing Then
                result.Scenarios.Add(item)
            ElseIf problem IsNot Nothing Then
                result.Skipped.Add(problem)
            End If
        Next
        ' SCENARIO-FILE rule 5 and section 7 item E: total order by Order, then Name CI, then Name ordinal, then Id ordinal.
        Dim allZero = result.Scenarios.All(Function(s) s.Order = 0)
        result.Scenarios.Sort(
            Function(a, b)
                If Not allZero Then
                    Dim cOrd = a.Order.CompareTo(b.Order)
                    If cOrd <> 0 Then Return cOrd
                End If
                Dim cNameCi = StringComparer.OrdinalIgnoreCase.Compare(a.DisplayName(), b.DisplayName())
                If cNameCi <> 0 Then Return cNameCi
                Dim cName = StringComparer.Ordinal.Compare(a.DisplayName(), b.DisplayName())
                If cName <> 0 Then Return cName
                Return StringComparer.Ordinal.Compare(a.Id.ToString("D"), b.Id.ToString("D"))
            End Function)
        Return result
    End Function

    Private Function FailProblem(fileName As String, reason As String, ByRef problem As ScenarioProblem) As SavedScenario
        problem = New ScenarioProblem With {.FileName = fileName, .Reason = reason}
        Return Nothing
    End Function

    ' Parses one scenario XML file strictly per SCENARIO-FILE 0.14 without writing or launching anything.
    Public Function ReadOne(filePath As String, source As String, ByRef problem As ScenarioProblem) As SavedScenario
        problem = Nothing
        Dim fileName = Path.GetFileName(If(filePath, ""))
        Dim doc As XDocument
        Try
            Dim settings As New XmlReaderSettings With {
                .DtdProcessing = DtdProcessing.Prohibit,
                .XmlResolver = Nothing,
                .IgnoreComments = True,
                .IgnoreProcessingInstructions = True
            }
            Using fs As New FileStream(filePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using xr = XmlReader.Create(fs, settings)
                    doc = XDocument.Load(xr, LoadOptions.None)
                End Using
            End Using
        Catch
            Return FailProblem(fileName, "unreadable-xml", problem)
        End Try

        Dim root = doc.Root
        ' Rule 2 and section 7 item C(6): root must be unqualified AppItem.
        If root Is Nothing OrElse Not String.Equals(root.Name.LocalName, "AppItem", StringComparison.Ordinal) OrElse
           root.Name.NamespaceName.Length > 0 Then
            Return FailProblem(fileName, "invalid-root", problem)
        End If

        ' Section 7 item A: optional schemaVersion attribute, absent = 1, > 1 refused per rule 9.
        Dim schemaAttr = root.Attribute("schemaVersion")
        If schemaAttr IsNot Nothing Then
            Dim ver As Integer
            If Not Integer.TryParse(schemaAttr.Value.Trim(), NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, ver) OrElse
               ver < 1 OrElse ver > MaxSupportedSchemaVersion Then
                Return FailProblem(fileName, "unsupported-schema", problem)
            End If
        End If

        ' Section 7 item C(5): first occurrence wins for repeated child elements.
        Dim fields As New Dictionary(Of String, String)(StringComparer.Ordinal)
        For Each child In root.Elements()
            If child.Name.NamespaceName.Length > 0 Then Continue For
            Dim key = child.Name.LocalName
            If Not fields.ContainsKey(key) Then fields(key) = child.Value
        Next

        Dim scenario As New SavedScenario With {
            .Source = If(source, ""),
            .FileName = fileName
        }

        ' Id: absent -> fresh GUID; present -> hyphenated 8-4-4-4-12 hex GUID (no version-nibble check).
        Dim rawId As String = Nothing
        If fields.TryGetValue("Id", rawId) Then
            Dim parsedId As Guid
            If String.IsNullOrEmpty(rawId) OrElse Not Guid.TryParseExact(rawId.Trim(), "D", parsedId) Then
                Return FailProblem(fileName, "invalid-id", problem)
            End If
            scenario.Id = parsedId
            scenario.HasExplicitId = True
        Else
            scenario.Id = Guid.NewGuid()
            scenario.HasExplicitId = False
        End If

        ' String elements: empty element means empty string (absent or empty).
        Dim sVal As String = Nothing
        If fields.TryGetValue("Name", sVal) Then scenario.Name = If(sVal, "")
        If fields.TryGetValue("Path", sVal) Then scenario.Path = If(sVal, "")
        If fields.TryGetValue("Arguments", sVal) Then scenario.Arguments = If(sVal, "")
        If fields.TryGetValue("WorkingDirectory", sVal) Then scenario.WorkingDirectory = If(sVal, "")
        If fields.TryGetValue("Hotkey", sVal) Then scenario.Hotkey = If(sVal, "")

        ' RunAsAdmin: absent -> False; present -> exact "true", "false", "1" or "0".
        Dim rawAdmin As String = Nothing
        If fields.TryGetValue("RunAsAdmin", rawAdmin) Then
            Select Case rawAdmin
                Case "true", "1"
                    scenario.RunAsAdmin = True
                Case "false", "0"
                    scenario.RunAsAdmin = False
                Case Else
                    Return FailProblem(fileName, "invalid-bool", problem)
            End Select
        End If

        ' Order: absent -> 0; present -> integer (negative allowed; empty is malformed).
        Dim rawOrder As String = Nothing
        If fields.TryGetValue("Order", rawOrder) Then
            Dim ord As Integer
            If String.IsNullOrEmpty(rawOrder) OrElse
               Not Integer.TryParse(rawOrder, NumberStyles.AllowLeadingSign, CultureInfo.InvariantCulture, ord) Then
                Return FailProblem(fileName, "invalid-order", problem)
            End If
            scenario.Order = ord
        End If

        ' Type: absent -> Executable; present -> closed set Executable | YtDlp (section 7 item B).
        Dim rawType As String = Nothing
        If fields.TryGetValue("Type", rawType) Then
            Select Case rawType
                Case "Executable"
                    scenario.Type = ScenarioType.Executable
                Case "YtDlp"
                    scenario.Type = ScenarioType.YtDlp
                Case Else
                    Return FailProblem(fileName, "unknown-type", problem)
            End Select
        End If

        ' Rule 4: Path equal to SPECIAL_YTDLP is always the download type (never rewrites the file).
        If String.Equals(scenario.Path.Trim(), YtDlpSentinel, StringComparison.Ordinal) Then
            scenario.Type = ScenarioType.YtDlp
        End If

        Return scenario
    End Function

    ' Computes SHA-256 hashes of every file in `folder` (read-only) to prove SCENARIO-FILE rule 7 in self-tests.
    Public Function FolderHashes(folder As String) As Dictionary(Of String, String)
        Dim map As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        If String.IsNullOrWhiteSpace(folder) OrElse Not Directory.Exists(folder) Then Return map
        For Each f In Directory.EnumerateFiles(folder, "*", SearchOption.AllDirectories).OrderBy(Function(p) p, StringComparer.OrdinalIgnoreCase)
            Using fs As New FileStream(f, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim digest = SHA256.HashData(fs)
                Dim rel = Path.GetRelativePath(folder, f)
                map(rel) = Convert.ToHexString(digest)
            End Using
        Next
        Return map
    End Function

End Module
