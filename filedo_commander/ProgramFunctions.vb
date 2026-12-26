Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Windows.Automation

' Pure planning, argument builders, safe no-overwrite output naming, response/refusal classification
' and small themed dialogs for the owner's installed programs (FILEDO-0434).
Public Enum ProgramRefusalKind
    None = 0
    SwitchOff = 1
    OtherRefusal = 2
    Failed = 3
End Enum

Public NotInheritable Class ProgramCallReply
    Public Property ExitCode As Integer
    Public Property Status As String = ""
    Public Property Reason As String = ""
    Public Property Message As String = ""
    Public Property Refusal As ProgramRefusalKind = ProgramRefusalKind.None
    Public Property NeedsStatusCheck As Boolean
    Public Property Data As JsonObject

    Public ReadOnly Property Ok As Boolean
        Get
            Return Refusal = ProgramRefusalKind.None AndAlso ExitCode = 0
        End Get
    End Property
End Class

Public NotInheritable Class PictureResizeOptions
    Public Property DestinationFolder As String = ""
    Public Property MaxSide As Integer = 1600
    Public Property Format As String = "keep"
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public NotInheritable Class PictureSheetOptions
    Public Property OutputFile As String = ""
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public Module ProgramFunctions

    Public Const DefaultMaxSide As Integer = 1600
    Public Const MinResizeSide As Integer = 64
    Public Const MaxResizeSide As Integer = 32768
    Public Const DefaultCallTimeoutMs As Integer = 60000

    ' Picks a file path inside `folder` that does not exist on disk and is not in `avoid`, without ever
    ' overwriting an input or existing output file.
    Public Function FreeOutputFile(folder As String, stem As String, ext As String,
                                   Optional avoid As HashSet(Of String) = Nothing,
                                   Optional collisionTag As String = "-small") As String
        Dim cleanFolder = If(String.IsNullOrWhiteSpace(folder), ".", folder.Trim())
        Dim cleanStem = If(String.IsNullOrWhiteSpace(stem), "output", stem.Trim())
        Dim cleanExt = If(ext, "png").Trim().TrimStart("."c).ToLowerInvariant()
        If cleanExt.Length = 0 Then cleanExt = "png"
        Dim reserved = If(avoid, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        Dim isTaken = Function(candidate As String) As Boolean
                          Dim full As String
                          Try
                              full = Path.GetFullPath(candidate)
                          Catch
                              full = candidate
                          End Try
                          Return reserved.Contains(full) OrElse File.Exists(full) OrElse Directory.Exists(full)
                      End Function

        Dim first = Path.Combine(cleanFolder, cleanStem & "." & cleanExt)
        If Not isTaken(first) Then
            reserved.Add(Path.GetFullPath(first))
            Return first
        End If
        Dim tag = If(String.IsNullOrEmpty(collisionTag), "", collisionTag)
        Dim tagged = Path.Combine(cleanFolder, cleanStem & tag & "." & cleanExt)
        If tag.Length > 0 AndAlso Not isTaken(tagged) Then
            reserved.Add(Path.GetFullPath(tagged))
            Return tagged
        End If
        Dim n = 2
        Do
            Dim suffix = If(tag.Length > 0, tag & "-" & n.ToString(CultureInfo.InvariantCulture),
                            " (" & n.ToString(CultureInfo.InvariantCulture) & ")")
            Dim candidate = Path.Combine(cleanFolder, cleanStem & suffix & "." & cleanExt)
            If Not isTaken(candidate) Then
                reserved.Add(Path.GetFullPath(candidate))
                Return candidate
            End If
            n += 1
        Loop
    End Function

    Public Function ResolveOutputFormat(sourcePath As String, requestedFormat As String) As String
        Dim fmt = If(requestedFormat, "").Trim().TrimStart("."c).ToLowerInvariant()
        If fmt.Length = 0 OrElse fmt = "keep" Then
            fmt = Path.GetExtension(If(sourcePath, "")).TrimStart("."c).ToLowerInvariant()
        End If
        If fmt = "jpeg" Then fmt = "jpg"
        If fmt = "tif" Then fmt = "tiff"
        If ProgramFinder.PictureWriteFormats.Contains(fmt) Then Return fmt
        Return "jpg"
    End Function

    ' Builds the one-job sequential payload for FMS_Win `picture resize` over the selected picture files.
    ' Deliberately omits --overwrite.
    Public Function BuildResizeJob(owner As FoundProgram, inputs As IList(Of String), destFolder As String,
                                   maxSide As Integer, requestedFormat As String, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count = 0 Then Return Nothing
        Dim exe = owner.ExeForVerb("picture resize")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim clamped = Math.Max(MinResizeSide, Math.Min(MaxResizeSide, If(maxSide <= 0, DefaultMaxSide, maxSide)))
        Dim avoid As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each src In inputs
            Try
                avoid.Add(Path.GetFullPath(src))
            Catch
                avoid.Add(src)
            End Try
        Next
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "picture resize",
            .Destination = destFolder,
            .Describe = ActionTexts.ActionName("prog.fms.resize", lang).TrimEnd("."c) & " -> " & destFolder,
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture resize"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture resize")
        }
        For Each src In inputs
            Dim fmt = ResolveOutputFormat(src, requestedFormat)
            Dim outPath = FreeOutputFile(destFolder, Path.GetFileNameWithoutExtension(src), fmt, avoid, "-small")
            payload.Steps.Add(New List(Of String) From {
                "picture", "resize", src, "--out", outPath,
                "--max-side", clamped.ToString(CultureInfo.InvariantCulture),
                "--format", fmt
            })
        Next
        Return payload
    End Function

    ' Builds the job payload for FMS_Win `picture sheet` over the selected picture files (no --overwrite).
    Public Function BuildSheetJob(owner As FoundProgram, inputs As IList(Of String), requestedOutFile As String,
                                  lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count < 2 Then Return Nothing
        Dim exe = owner.ExeForVerb("picture sheet")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim avoid As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each src In inputs
            Try
                avoid.Add(Path.GetFullPath(src))
            Catch
                avoid.Add(src)
            End Try
        Next
        Dim outDir = Path.GetDirectoryName(If(requestedOutFile, ""))
        If String.IsNullOrWhiteSpace(outDir) Then outDir = Path.GetDirectoryName(inputs(0))
        Dim stem = Path.GetFileNameWithoutExtension(If(requestedOutFile, ""))
        If String.IsNullOrWhiteSpace(stem) Then stem = "contact-sheet"
        Dim ext = ResolveOutputFormat(requestedOutFile, If(String.IsNullOrWhiteSpace(Path.GetExtension(requestedOutFile)), "png", Path.GetExtension(requestedOutFile)))
        Dim safeOut = FreeOutputFile(outDir, stem, ext, avoid, "")
        Dim stepArgs As New List(Of String) From {"picture", "sheet"}
        For Each src In inputs
            stepArgs.Add("--in")
            stepArgs.Add(src)
        Next
        stepArgs.Add("--out")
        stepArgs.Add(safeOut)
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "picture sheet",
            .Destination = safeOut,
            .Describe = ActionTexts.ActionName("prog.fms.sheet", lang).TrimEnd("."c) & " -> " & Path.GetFileName(safeOut),
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture sheet"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture sheet")
        }
        payload.Steps.Add(stepArgs)
        Return payload
    End Function

    ' Structured argument vectors for immediate calls.
    Public Function CompareArgs(first As String, second As String) As List(Of String)
        Return New List(Of String) From {"picture", "compare", first, second}
    End Function

    Public Function InfoArgs(target As String) As List(Of String)
        Return New List(Of String) From {"picture", "info", target}
    End Function

    Public Function SlideshowOpenArgs(folder As String) As List(Of String)
        Return New List(Of String) From {"open", folder}
    End Function

    Public Function SlideshowStartArgs() As List(Of String)
        Return New List(Of String) From {"slideshow", "start"}
    End Function

    Public Function StreamsPlayArgs(filePath As String) As List(Of String)
        Return New List(Of String) From {"play", "--file", filePath}
    End Function

    Public Function StreamsRecordArgs(folder As String) As List(Of String)
        Return New List(Of String) From {"record", "start", "--out", folder}
    End Function

    ' Classifies a producer reply (status JSON, response JSON line, --result JSON and exit code).
    ' Distinguishes the local-commands off flag and exit 12 `switch-off` from non-switch exit-12 refusals
    ' such as `needs-person` or `elevation`.
    Public Function ClassifyReply(exitCode As Integer, stdOutText As String, stdErrText As String,
                                  Optional resultJsonText As String = "") As ProgramCallReply
        Dim reply As New ProgramCallReply With {.ExitCode = exitCode}
        Dim acceptsFlag As Boolean? = Nothing
        For Each raw In If(stdOutText, "").Split({ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
            Dim trimmed = raw.Trim()
            Dim brace = trimmed.IndexOf("{"c)
            If brace < 0 Then Continue For
            Try
                Dim obj = TryCast(JsonNode.Parse(trimmed.Substring(brace)), JsonObject)
                If obj Is Nothing Then Continue For
                Dim st = StrOf(obj, "status")
                Dim rs = StrOf(obj, "reason")
                Dim msg = StrOf(obj, "message")
                If st.Length > 0 Then reply.Status = st
                If rs.Length > 0 Then reply.Reason = rs
                If msg.Length > 0 Then reply.Message = msg
                If obj("exitCode") IsNot Nothing AndAlso reply.ExitCode = 0 Then
                    Dim parsedCode As Integer
                    If TryCast(obj("exitCode"), JsonValue)?.TryGetValue(parsedCode) = True Then reply.ExitCode = parsedCode
                End If
                Dim dataObj = TryCast(obj("data"), JsonObject)
                If dataObj IsNot Nothing Then
                    reply.Data = dataObj
                    Dim flag As Boolean
                    If TryBoolOf(dataObj, "acceptsRestrictedCommands", flag) Then acceptsFlag = flag
                    If TryBoolOf(dataObj, "allowCommands", flag) AndAlso Not acceptsFlag.HasValue Then acceptsFlag = flag
                Else
                    Dim rootFlag As Boolean
                    If TryBoolOf(obj, "acceptsRestrictedCommands", rootFlag) Then acceptsFlag = rootFlag
                End If
            Catch
            End Try
        Next

        If Not String.IsNullOrWhiteSpace(resultJsonText) Then
            Try
                Dim resObj = TryCast(JsonNode.Parse(resultJsonText), JsonObject)
                If resObj IsNot Nothing Then
                    Dim innerData = TryCast(resObj("data"), JsonObject)
                    reply.Data = If(innerData, resObj)
                    If reply.Status.Length = 0 Then
                        Dim st = StrOf(resObj, "status")
                        If st.Length > 0 Then reply.Status = st
                    End If
                    If reply.Reason.Length = 0 Then
                        Dim rs = StrOf(resObj, "reason")
                        If rs.Length > 0 Then reply.Reason = rs
                    End If
                    If reply.Message.Length = 0 Then
                        Dim msg = StrOf(resObj, "message")
                        If msg.Length > 0 Then reply.Message = msg
                    End If
                    If resObj("exitCode") IsNot Nothing AndAlso reply.ExitCode = 0 Then
                        Dim parsedCode As Integer
                        If TryCast(resObj("exitCode"), JsonValue)?.TryGetValue(parsedCode) = True Then reply.ExitCode = parsedCode
                    End If
                    Dim flag As Boolean
                    If TryBoolOf(reply.Data, "acceptsRestrictedCommands", flag) OrElse TryBoolOf(resObj, "acceptsRestrictedCommands", flag) Then acceptsFlag = flag
                    If Not acceptsFlag.HasValue AndAlso (TryBoolOf(reply.Data, "allowCommands", flag) OrElse TryBoolOf(resObj, "allowCommands", flag)) Then acceptsFlag = flag
                End If
            Catch
            End Try
        End If

        If reply.Message.Length = 0 Then
            For Each raw In (If(stdErrText, "") & ChrW(10) & If(stdOutText, "")).Split({ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
                Dim clean = raw.Trim()
                If clean.Length > 0 AndAlso Not clean.StartsWith("{", StringComparison.Ordinal) Then
                    reply.Message = clean
                    Exit For
                End If
            Next
        End If

        If acceptsFlag.HasValue AndAlso Not acceptsFlag.Value Then
            reply.Refusal = ProgramRefusalKind.SwitchOff
            If reply.Reason.Length = 0 Then reply.Reason = "switch-off"
            Return reply
        End If

        If reply.ExitCode = 12 Then
            If String.Equals(reply.Reason, "switch-off", StringComparison.OrdinalIgnoreCase) Then
                reply.Refusal = ProgramRefusalKind.SwitchOff
            ElseIf reply.Reason.Length > 0 Then
                reply.Refusal = ProgramRefusalKind.OtherRefusal
            Else
                reply.Refusal = ProgramRefusalKind.OtherRefusal
                reply.NeedsStatusCheck = True
            End If
            Return reply
        End If

        If reply.ExitCode <> 0 OrElse String.Equals(reply.Status, "refused", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(reply.Status, "failed", StringComparison.OrdinalIgnoreCase) Then
            If String.Equals(reply.Reason, "switch-off", StringComparison.OrdinalIgnoreCase) Then
                reply.Refusal = ProgramRefusalKind.SwitchOff
            ElseIf String.Equals(reply.Status, "refused", StringComparison.OrdinalIgnoreCase) Then
                reply.Refusal = ProgramRefusalKind.OtherRefusal
            Else
                reply.Refusal = ProgramRefusalKind.Failed
            End If
            If reply.ExitCode = 0 Then reply.ExitCode = 1
        End If
        Return reply
    End Function

    ' Runs one structured external command synchronously (callers invoke off the UI thread, or inline in self-tests).
    ' extraEnv sets child-only environment variables (such as --fdsec-password-env) and clears them after start;
    ' values never enter ProcessStartInfo.ArgumentList, history or logs.
    Public Function RunCommand(exePath As String, args As IList(Of String), passJson As Boolean, passResult As Boolean,
                               Optional workingDir As String = "", Optional timeoutMs As Integer = DefaultCallTimeoutMs,
                               Optional extraEnv As IDictionary(Of String, String) = Nothing) As ProgramCallReply
        If String.IsNullOrWhiteSpace(exePath) OrElse Not File.Exists(exePath) Then
            Return New ProgramCallReply With {.ExitCode = 11, .Reason = "target-missing", .Refusal = ProgramRefusalKind.Failed}
        End If
        Dim resultFile As String = Nothing
        If passResult AndAlso Not args.Any(Function(a) String.Equals(a, "--result", StringComparison.OrdinalIgnoreCase)) Then
            Dim tempDir = Path.Combine(CommanderTemp.Base, "FileDO-prog")
            Directory.CreateDirectory(tempDir)
            resultFile = Path.Combine(tempDir, "r-" & Guid.NewGuid().ToString("N") & ".json")
        End If
        Dim info As New ProcessStartInfo(exePath) With {
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .RedirectStandardInput = True,
            .WindowStyle = ProcessWindowStyle.Hidden,
            .WorkingDirectory = If(Not String.IsNullOrEmpty(workingDir) AndAlso Directory.Exists(workingDir),
                                   workingDir, If(Path.GetDirectoryName(exePath), ""))
        }
        If extraEnv IsNot Nothing Then
            For Each kv In extraEnv
                If Not String.IsNullOrWhiteSpace(kv.Key) Then info.Environment(kv.Key) = If(kv.Value, "")
            Next
        End If
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        If passJson AndAlso Not args.Any(Function(a) String.Equals(a, "--json", StringComparison.OrdinalIgnoreCase)) Then
            info.ArgumentList.Add("--json")
        End If
        If resultFile IsNot Nothing Then
            info.ArgumentList.Add("--result")
            info.ArgumentList.Add(resultFile)
        End If
        Dim stdOutText = ""
        Dim stdErrText = ""
        Dim resultText = ""
        Dim code = 2
        Try
            Using p = Process.Start(info)
                If extraEnv IsNot Nothing Then
                    For Each kv In extraEnv
                        If Not String.IsNullOrWhiteSpace(kv.Key) Then info.Environment.Remove(kv.Key)
                    Next
                End If
                If p Is Nothing Then
                    Return New ProgramCallReply With {.ExitCode = 2, .Reason = "start-failed", .Refusal = ProgramRefusalKind.Failed}
                End If
                Try
                    p.StandardInput.Close()
                Catch
                End Try
                Dim outTask = p.StandardOutput.ReadToEndAsync()
                Dim errTask = p.StandardError.ReadToEndAsync()
                Dim bound = If(timeoutMs > 0, timeoutMs, DefaultCallTimeoutMs)
                If Not p.WaitForExit(bound) Then
                    Try
                        p.Kill(entireProcessTree:=True)
                    Catch
                    End Try
                    Return New ProgramCallReply With {.ExitCode = 2, .Reason = "timeout", .Refusal = ProgramRefusalKind.Failed}
                End If
                Try
                    If outTask.Wait(1000) Then stdOutText = If(outTask.Result, "")
                    If errTask.Wait(1000) Then stdErrText = If(errTask.Result, "")
                Catch
                End Try
                code = p.ExitCode
            End Using
            If resultFile IsNot Nothing AndAlso File.Exists(resultFile) Then
                resultText = File.ReadAllText(resultFile, Encoding.UTF8)
            End If
        Catch
            Return New ProgramCallReply With {.ExitCode = 2, .Reason = "start-failed", .Refusal = ProgramRefusalKind.Failed}
        Finally
            If resultFile IsNot Nothing Then
                Try
                    If File.Exists(resultFile) Then File.Delete(resultFile)
                Catch
                End Try
            End If
        End Try
        Return ClassifyReply(code, stdOutText, stdErrText, resultText)
    End Function

    ' ---- localized refusal, update and result texts -----------------------------------------------

    Public Function SwitchNameFor(programKey As String, programName As String, lang As String) As String
        Select Case If(programKey, "").ToLowerInvariant()
            Case "fms", "sharemanager"
                Return CommanderText.T("prog.switch.fms", lang)
            Case "streams"
                Return CommanderText.T("prog.switch.streams", lang)
            Case Else
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.switch.other", lang), programName)
        End Select
    End Function

    Public Function SwitchRefusalLine(owner As FoundProgram, lang As String) As String
        Dim name = owner.Program.Name
        Dim sw = SwitchNameFor(owner.Program.Key, name, lang)
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.sayNo.line", lang), name, sw)
    End Function

    Public Function UpdateNeededLine(programName As String, lang As String) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.tooOld", lang), programName)
    End Function

    Public Function FormatCompareResult(data As JsonObject, lang As String) As String
        If data Is Nothing Then Return ""
        Dim same = False
        TryBoolOf(data, "same", same)
        If Not same AndAlso String.Equals(StrOf(data, "verdict"), "same", StringComparison.OrdinalIgnoreCase) Then same = True
        Dim w1 = LongOf(data, "firstWidth")
        If w1 = 0 Then w1 = LongOf(data, "widthA")
        Dim h1 = LongOf(data, "firstHeight")
        If h1 = 0 Then h1 = LongOf(data, "heightA")
        Dim w2 = LongOf(data, "secondWidth")
        If w2 = 0 Then w2 = LongOf(data, "widthB")
        Dim h2 = LongOf(data, "secondHeight")
        If h2 = 0 Then h2 = LongOf(data, "heightB")
        If same Then
            Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.compare.same", lang), w1, h1)
        End If
        Dim pctVal = If(data("diffPercent") IsNot Nothing, DoubleOf(data, "diffPercent"), DoubleOf(data, "differentPercent"))
        Dim pct = pctVal.ToString("0.##", CultureInfo.CurrentCulture)
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.compare.differ", lang), pct, w1, h1, w2, h2)
    End Function

    Public Function FormatInfoLines(items As IEnumerable(Of JsonObject), lang As String) As List(Of String)
        Dim lines As New List(Of String)()
        Dim alphaWord = CommanderText.T("prog.info.alpha", lang)
        For Each item In If(items, Enumerable.Empty(Of JsonObject)())
            Dim name = StrOf(item, "name")
            If name.Length = 0 Then name = Path.GetFileName(StrOf(item, "path"))
            Dim readable = True
            If item("readable") IsNot Nothing Then TryBoolOf(item, "readable", readable)
            If Not readable Then
                Dim err = StrOf(item, "error")
                lines.Add(name & " - " & If(err.Length > 0, err, "?"))
                Continue For
            End If
            Dim w = LongOf(item, "width")
            Dim h = LongOf(item, "height")
            Dim fmt = StrOf(item, "format").ToUpperInvariant()
            Dim bytes = LongOf(item, "bytes")
            Dim hasAlpha = False
            TryBoolOf(item, "hasAlpha", hasAlpha)
            Dim orient = StrOf(item, "orientation")
            Dim parts As New List(Of String) From {
                w.ToString(CultureInfo.InvariantCulture) & "x" & h.ToString(CultureInfo.InvariantCulture)
            }
            If fmt.Length > 0 Then parts.Add(fmt)
            If hasAlpha Then parts.Add(alphaWord)
            If orient.Length > 0 AndAlso Not String.Equals(orient, "normal", StringComparison.OrdinalIgnoreCase) Then parts.Add(orient)
            If bytes > 0 Then parts.Add(FormatBytes(bytes))
            lines.Add(name & ": " & String.Join(", ", parts))
        Next
        Return lines
    End Function

    Private Function FormatBytes(bytes As Long) As String
        If bytes < 1024 Then Return bytes.ToString(CultureInfo.CurrentCulture) & " B"
        If bytes < 1024 * 1024 Then Return (bytes / 1024.0).ToString("0.0", CultureInfo.CurrentCulture) & " KB"
        Return (bytes / (1024.0 * 1024.0)).ToString("0.00", CultureInfo.CurrentCulture) & " MB"
    End Function

    Private Function StrOf(obj As JsonObject, key As String) As String
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return ""
        Dim s As String = Nothing
        If TryCast(node, JsonValue)?.TryGetValue(s) = True Then Return If(s, "")
        Return node.ToString()
    End Function

    Private Function TryBoolOf(obj As JsonObject, key As String, ByRef value As Boolean) As Boolean
        value = False
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Dim jv = TryCast(node, JsonValue)
        Return jv IsNot Nothing AndAlso jv.TryGetValue(value)
    End Function

    Private Function LongOf(obj As JsonObject, key As String) As Long
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return 0
        Dim v As Long
        If TryCast(node, JsonValue)?.TryGetValue(v) = True Then Return v
        Dim d As Double
        If TryCast(node, JsonValue)?.TryGetValue(d) = True Then Return CLng(Math.Round(d))
        Return 0
    End Function

    Private Function DoubleOf(obj As JsonObject, key As String) As Double
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return 0
        Dim d As Double
        If TryCast(node, JsonValue)?.TryGetValue(d) = True Then Return d
        Dim v As Long
        If TryCast(node, JsonValue)?.TryGetValue(v) = True Then Return v
        Return 0
    End Function

End Module

' Small themed dialogs for program switch refusal, resize/format, contact sheet and read-only results.
' Built through RunDialogParts.MakeWindow so every colour comes from palette roles and safe answers are default.
Public NotInheritable Class ProgramSwitchPrompt

    Friend Shared Function Build(owner As Window, found As FoundProgram, canOpenSettings As Boolean,
                                 openSettings As Action, lang As String, role As Func(Of String, Brush),
                                 Optional customLine As String = Nothing) As Window
        Dim w = RunDialogParts.MakeWindow(found.Program.Name, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim line = If(Not String.IsNullOrWhiteSpace(customLine), customLine, ProgramFunctions.SwitchRefusalLine(found, lang))
        stack.Children.Add(New TextBlock() With {.Text = line, .MaxWidth = 560, .TextWrapping = TextWrapping.Wrap})
        Dim close = RunDialogParts.MakeButton(CommanderText.T("info.close", lang), role)
        close.IsDefault = True
        close.IsCancel = True
        AddHandler close.Click, Sub() w.Close()
        Dim buttons As StackPanel
        If canOpenSettings AndAlso openSettings IsNot Nothing Then
            Dim settingsBtn = RunDialogParts.MakeButton(
                String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.sayNo.openSettings", lang), found.Program.Name), role)
            AutomationProperties.SetAutomationId(settingsBtn, "prog:open-settings")
            AddHandler settingsBtn.Click, Sub()
                                              openSettings.Invoke()
                                              w.Close()
                                          End Sub
            buttons = RunDialogParts.ButtonRow(settingsBtn, close)
        Else
            buttons = RunDialogParts.ButtonRow(close)
        End If
        stack.Children.Add(buttons)
        w.Content = stack
        AddHandler w.Loaded, Sub() close.Focus()
        Return w
    End Function

    Public Shared Sub Show(owner As Window, found As FoundProgram, canOpenSettings As Boolean,
                           openSettings As Action, lang As String, role As Func(Of String, Brush),
                           Optional customLine As String = Nothing)
        Build(owner, found, canOpenSettings, openSettings, lang, role, customLine).ShowDialog()
    End Sub

End Class

Public NotInheritable Class PictureResizePrompt

    Public Shared Function Ask(owner As Window, initialFolder As String, queues As IList(Of String),
                               lang As String, role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As PictureResizeOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.fms.resize", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim folderLabel = CommanderText.T("prog.resize.folder", lang)
        stack.Children.Add(New TextBlock() With {.Text = folderLabel, .Margin = New Thickness(0, 0, 0, 4)})
        Dim folderBox As New TextBox() With {.Text = If(initialFolder, ""), .MinWidth = 460, .Background = role("SurfaceSunken"),
                                             .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(folderBox, folderLabel)
        stack.Children.Add(folderBox)

        Dim sizeLabel = CommanderText.T("prog.resize.maxSide", lang)
        stack.Children.Add(New TextBlock() With {.Text = sizeLabel, .Margin = New Thickness(0, 8, 0, 4)})
        Dim sizeBox As New ComboBox() With {.IsEditable = True, .MinWidth = 180, .Foreground = role("TextPrimary")}
        AutomationProperties.SetName(sizeBox, sizeLabel)
        For Each preset In {"800", "1280", "1600", "1920", "2560"}
            sizeBox.Items.Add(preset)
        Next
        sizeBox.Text = ProgramFunctions.DefaultMaxSide.ToString(CultureInfo.InvariantCulture)
        stack.Children.Add(sizeBox)

        Dim formatLabel = CommanderText.T("prog.resize.format", lang)
        stack.Children.Add(New TextBlock() With {.Text = formatLabel, .Margin = New Thickness(0, 8, 0, 4)})
        Dim formatBox As New ComboBox() With {.MinWidth = 180, .Foreground = role("TextPrimary")}
        AutomationProperties.SetName(formatBox, formatLabel)
        formatBox.Items.Add(New ComboBoxItem() With {.Content = CommanderText.T("prog.resize.keepFormat", lang), .Tag = "keep"})
        For Each fmt In ProgramFinder.PictureWriteFormats
            formatBox.Items.Add(New ComboBoxItem() With {.Content = fmt.ToUpperInvariant(), .Tag = fmt})
        Next
        formatBox.SelectedIndex = 0
        stack.Children.Add(formatBox)

        Dim bad As New TextBlock() With {.Text = CommanderText.T("prog.resize.badSize", lang), .Foreground = role("TextMuted"),
                                         .Margin = New Thickness(0, 6, 0, 0), .Visibility = Visibility.Collapsed}
        stack.Children.Add(bad)

        Dim start = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        Dim background = RunDialogParts.MakeButton(CommanderText.T("job.background", lang), role)
        Dim queue = RunDialogParts.MakeButton(CommanderText.T("job.queue", lang), role)
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim result As PictureResizeOptions = Nothing
        Dim accept = Sub(choice As JobChoice)
                         Dim side As Integer
                         If Not Integer.TryParse(If(sizeBox.Text, "").Trim(), NumberStyles.None, CultureInfo.InvariantCulture, side) OrElse
                            side < ProgramFunctions.MinResizeSide OrElse side > ProgramFunctions.MaxResizeSide OrElse
                            String.IsNullOrWhiteSpace(folderBox.Text) Then
                             bad.Visibility = Visibility.Visible
                             Return
                         End If
                         Dim fmtItem = TryCast(formatBox.SelectedItem, ComboBoxItem)
                         result = New PictureResizeOptions With {
                             .DestinationFolder = folderBox.Text.Trim(),
                             .MaxSide = side,
                             .Format = If(CStr(fmtItem?.Tag), "keep"),
                             .Choice = choice
                         }
                         w.DialogResult = True
                     End Sub
        AddHandler start.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Start})
        AddHandler background.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Background})
        Dim toQueue = Sub()
                          Dim q = QueuePrompt.Ask(w, queues, lang, role)
                          If q IsNot Nothing Then accept(New JobChoice With {.Place = JobPlace.Queue, .QueueName = q})
                      End Sub
        AddHandler queue.Click, Sub() toQueue()
        AddHandler w.PreviewKeyDown, Sub(s, e)
                                         If e.Key = Key.F2 AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                                             e.Handled = True
                                             toQueue()
                                         End If
                                     End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 folderBox.Focus()
                                 folderBox.SelectAll()
                             End Sub
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class PictureSheetPrompt

    Public Shared Function Ask(owner As Window, initialFile As String, queues As IList(Of String),
                               lang As String, role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As PictureSheetOptions
        Dim choice As JobChoice = Nothing
        Dim chosen = CopyMovePrompt.Ask(owner, ActionTexts.ActionName("prog.fms.sheet", lang).TrimEnd("."c),
                                        CommanderText.T("prog.sheet.out", lang), initialFile, isCopy:=False,
                                        way:=CopyWay.Smart, queues:=queues, lang:=lang, role:=role,
                                        choice:=choice, enter:=enter)
        If String.IsNullOrWhiteSpace(chosen) OrElse choice Is Nothing Then Return Nothing
        Return New PictureSheetOptions With {.OutputFile = chosen.Trim(), .Choice = choice}
    End Function

End Class

Public NotInheritable Class ProgramResultWindow

    Public Shared Sub Show(owner As Window, title As String, lines As IList(Of String), lang As String, role As Func(Of String, Brush))
        Dim w = RunDialogParts.MakeWindow(title, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(720, SystemParameters.WorkArea.Width * 0.55)
        w.Height = Math.Min(420, SystemParameters.WorkArea.Height * 0.5)
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim close = RunDialogParts.MakeButton(CommanderText.T("info.close", lang), role)
        close.IsCancel = True
        close.IsDefault = True
        close.HorizontalAlignment = HorizontalAlignment.Right
        close.Margin = New Thickness(0, 8, 0, 0)
        DockPanel.SetDock(close, Dock.Bottom)
        layout.Children.Add(close)
        Dim box As New TextBox() With {.Text = String.Join(Environment.NewLine, If(lines, Array.Empty(Of String)())),
                                       .IsReadOnly = True, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                                       .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
                                       .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(box, title)
        layout.Children.Add(box)
        w.Content = layout
        AddHandler w.Loaded, Sub() close.Focus()
        w.ShowDialog()
    End Sub

End Class
