Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions

' Pure planning, argument builders, validation and response parsers for doc2html, CyrFlip, Share Manager
' and read-only scenario launches on the My programs frame (FILEDO-0435).

Public NotInheritable Class Doc2HtmlConvertOptions
    Public Property OutputFolder As String = ""
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public NotInheritable Class Doc2HtmlTranslateOptions
    Public Property UsePaidGoogle As Boolean
    Public Property MaxCostUsd As Double
    Public Property OllamaModel As String = ""
    Public Property SourceLang As String = "en"
    Public Property TargetLang As String = "ru"
    Public Property OutputFolder As String = ""
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public NotInheritable Class RenamePreviewRow
    Public Property OldPath As String = ""
    Public Property OldName As String = ""
    Public Property NewName As String = ""
    Public Property NewPath As String = ""
    Public Property IsFolder As Boolean
    ' "ok", "same", "clash", "invalid"
    Public Property Status As String = "same"
End Class

Public NotInheritable Class CyrFlipWindowInfo
    Public Property Pid As Integer
    Public Property Title As String = ""
    Public Property Program As String = ""
    Public Function Display() As String
        If String.IsNullOrWhiteSpace(Program) Then Return Title
        If String.IsNullOrWhiteSpace(Title) Then Return Program
        Return Program & " - " & Title
    End Function
End Class

Public NotInheritable Class CaptureOptions
    Public Property UseWindow As Boolean
    Public Property WindowPid As Integer
    Public Property WindowTitle As String = ""
    Public Property Format As String = "mp4"
    Public Property OutputFile As String = ""
End Class

Public NotInheritable Class PictureShrinkOptions
    Public Property DestinationFolder As String = ""
    Public Property WidthPx As Integer = 1280
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public NotInheritable Class PictureCropOptions
    Public Property X As Integer
    Public Property Y As Integer
    Public Property Width As Integer = 640
    Public Property Height As Integer = 480
    Public Property OutputFile As String = ""
End Class

Public NotInheritable Class ShareDeviceInfo
    Public Property DeviceId As String = ""
    Public Property Name As String = ""
    Public Property Product As String = ""
    Public Property Online As Boolean
    Public Property ThisDevice As Boolean
End Class

Public NotInheritable Class ShareSendOptions
    Public Property Device As ShareDeviceInfo
    Public Property Choice As JobChoice = JobChoice.Now_()
End Class

Public NotInheritable Class NightlyBackupOptions
    Public Property DestinationFolder As String = ""
    Public Property DailyTime As String = "02:00"
    Public Property KeepCount As Integer = 7
End Class

Public NotInheritable Class ScenarioLaunchPlan
    Public Property Owner As FoundProgram
    Public Property Executable As String = ""
    Public Property Args As New List(Of String)()
    Public Property UseAnswerCall As Boolean
End Class

Public Module ProgramFunctionsExtra

    Public Const DefaultShrinkWidth As Integer = 1280
    Public Const DefaultKeepAwakeMinutes As Integer = 15
    Public Const MaxShareSendFiles As Integer = 100
    Private ReadOnly TimePattern As New Regex("^([01]\d|2[0-3]):[0-5]\d$")

    ' ---- doc2html ---------------------------------------------------------------------------------

    Public Function IsValidPositiveCost(cost As Double) As Boolean
        Return Not Double.IsNaN(cost) AndAlso Not Double.IsInfinity(cost) AndAlso cost > 0.0
    End Function

    Public Function TryParsePositiveCost(text As String, ByRef value As Double) As Boolean
        value = 0.0
        If String.IsNullOrWhiteSpace(text) Then Return False
        Dim clean = text.Trim().Replace(","c, "."c)
        Dim parsed As Double
        If Not Double.TryParse(clean, NumberStyles.Float, CultureInfo.InvariantCulture, parsed) Then Return False
        If Not IsValidPositiveCost(parsed) Then Return False
        value = parsed
        Return True
    End Function

    ' Builds one sequential job converting selected documents one by one (`convert <file> --noopen`).
    ' doc-html-translate `convert` supports --result and does not accept --json.
    Public Function BuildDoc2HtmlConvertJob(owner As FoundProgram, inputs As IList(Of String),
                                            outputFolder As String, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count = 0 Then Return Nothing
        Dim exe = owner.ExeForVerb("convert")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim folder = If(outputFolder, "").Trim()
        Dim dest = If(folder.Length > 0, folder, If(Path.GetDirectoryName(inputs(0)), ""))
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "convert",
            .Destination = dest,
            .Describe = ActionTexts.ActionName("prog.doc2html.convert", lang).TrimEnd("."c) & " (" & inputs.Count.ToString(CultureInfo.InvariantCulture) & ")",
            .PassJsonFlag = owner.Probe.JsonVerbs.Contains("convert"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("convert")
        }
        For Each src In inputs
            Dim stepArgs As New List(Of String) From {"convert", src, "--noopen"}
            If folder.Length > 0 Then
                stepArgs.Add("--folder")
                stepArgs.Add(folder)
            End If
            payload.Steps.Add(stepArgs)
        Next
        Return payload
    End Function

    ' Builds one sequential convert-and-translate job. Refuses (returns Nothing) when a paid engine
    ' (--google) is requested without a positive finite cost limit (--max-cost).
    Public Function BuildDoc2HtmlTranslateJob(owner As FoundProgram, inputs As IList(Of String),
                                              options As Doc2HtmlTranslateOptions, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count = 0 OrElse options Is Nothing Then Return Nothing
        If options.UsePaidGoogle AndAlso Not IsValidPositiveCost(options.MaxCostUsd) Then Return Nothing
        Dim exe = owner.ExeForVerb("convert")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim folder = If(options.OutputFolder, "").Trim()
        Dim dest = If(folder.Length > 0, folder, If(Path.GetDirectoryName(inputs(0)), ""))
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "convert",
            .Destination = dest,
            .Describe = ActionTexts.ActionName("prog.doc2html.translate", lang).TrimEnd("."c) & " (" & inputs.Count.ToString(CultureInfo.InvariantCulture) & ")",
            .PassJsonFlag = owner.Probe.JsonVerbs.Contains("convert"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("convert")
        }
        For Each src In inputs
            Dim stepArgs As New List(Of String) From {"convert", src, "--noopen"}
            If options.UsePaidGoogle Then
                stepArgs.Add("--google")
                stepArgs.Add("--max-cost")
                stepArgs.Add(options.MaxCostUsd.ToString("0.####", CultureInfo.InvariantCulture))
            Else
                stepArgs.Add("--ollama")
                If Not String.IsNullOrWhiteSpace(options.OllamaModel) Then
                    stepArgs.Add("--ollama-model")
                    stepArgs.Add(options.OllamaModel.Trim())
                End If
            End If
            If Not String.IsNullOrWhiteSpace(options.SourceLang) Then
                stepArgs.Add("--src")
                stepArgs.Add(options.SourceLang.Trim())
            End If
            If Not String.IsNullOrWhiteSpace(options.TargetLang) Then
                stepArgs.Add("--dst")
                stepArgs.Add(options.TargetLang.Trim())
            End If
            If folder.Length > 0 Then
                stepArgs.Add("--folder")
                stepArgs.Add(folder)
            End If
            payload.Steps.Add(stepArgs)
        Next
        Return payload
    End Function

    Public Function Doc2HtmlStatusArgs(filePath As String) As List(Of String)
        Return New List(Of String) From {"output", "status", "--in", filePath}
    End Function

    ' Opens the converted result in FMS_Win (doc2html reuses an existing finished result or converts first).
    ' Omits --noopen because doc2html ignores --open-with when --noopen is set.
    Public Function Doc2HtmlViewerArgs(filePath As String, viewerExe As String) As List(Of String)
        Dim args As New List(Of String) From {"convert", filePath, "--open-with", "viewer"}
        If Not String.IsNullOrWhiteSpace(viewerExe) Then
            args.Add("--viewer-path")
            args.Add(viewerExe.Trim())
        End If
        Return args
    End Function

    ' Opens a .fd-sec file as a web page: passes only the environment variable NAME, never the password.
    Public Function Doc2HtmlSecretArgs(filePath As String, envVarName As String) As List(Of String)
        Return New List(Of String) From {"convert", filePath, "--fdsec-password-env", envVarName}
    End Function

    Public Function NewSecretEnvName() As String
        Return "FILEDO_FDSEC_PW_" & Guid.NewGuid().ToString("N").Substring(0, 12).ToUpperInvariant()
    End Function

    ' Fast local probe for a finished doc2html output folder sitting beside `filePath`
    ' (`<stem>\.doc-html-translate.json` or `<stem> (<ext>)\.doc-html-translate.json`).
    Public Function FindLocalDoc2HtmlResult(filePath As String) As String
        If String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Try
            Dim dir = Path.GetDirectoryName(filePath)
            Dim stem = Path.GetFileNameWithoutExtension(filePath)
            Dim ext = Path.GetExtension(filePath).TrimStart("."c).ToLowerInvariant()
            If String.IsNullOrEmpty(dir) OrElse String.IsNullOrEmpty(stem) Then Return Nothing
            Dim candidates As New List(Of String) From {Path.Combine(dir, stem)}
            If ext.Length > 0 Then candidates.Add(Path.Combine(dir, stem & " (" & ext & ")"))
            For Each folder In candidates
                Dim record = Path.Combine(folder, ".doc-html-translate.json")
                If Not File.Exists(record) Then Continue For
                Dim text = File.ReadAllText(record, Encoding.UTF8)
                Dim root = TryCast(JsonNode.Parse(text), JsonObject)
                Dim complete = TryCast(root?("complete"), JsonObject)
                Dim doneFlag = False
                If complete IsNot Nothing AndAlso TryCast(complete("completed"), JsonValue)?.TryGetValue(doneFlag) = True AndAlso doneFlag Then
                    Return folder
                End If
            Next
        Catch
        End Try
        Return Nothing
    End Function

    ' ---- CyrFlip ----------------------------------------------------------------------------------

    Public Function CyrFlipTextConvertArgs(text As String, fromLayout As String, toLayout As String) As List(Of String)
        Return New List(Of String) From {"text", "convert", "--text", text, "--from", fromLayout, "--to", toLayout}
    End Function

    Public Function CyrFlipFlipCaseArgs(text As String) As List(Of String)
        Return New List(Of String) From {"text", "flip-case", "--text", text}
    End Function

    ' Splits a regular file name into stem + extension so layout conversion turns "ghbdtn.txt" into "привет.txt";
    ' folders convert their full name.
    Public Sub SplitNameForLayout(name As String, isFolder As Boolean, ByRef body As String, ByRef tail As String)
        If isFolder OrElse String.IsNullOrEmpty(name) Then
            body = If(name, "")
            tail = ""
            Return
        End If
        Dim ext = Path.GetExtension(name)
        If ext.Length > 0 AndAlso name.Length > ext.Length Then
            body = name.Substring(0, name.Length - ext.Length)
            tail = ext
        Else
            body = name
            tail = ""
        End If
    End Sub

    ' Converts each item one by one via `converter` and builds the preview rows with clash and invalid-name checks.
    Public Function BuildRenamePreview(folder As String, items As IList(Of PanelItem),
                                       converter As Func(Of String, String), keepExtension As Boolean) As List(Of RenamePreviewRow)
        Dim rows As New List(Of RenamePreviewRow)()
        If items Is Nothing OrElse converter Is Nothing Then Return rows
        Dim invalidChars = Path.GetInvalidFileNameChars()
        Dim claimed As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each it In items
            If it Is Nothing OrElse it.IsParent Then Continue For
            Dim oldName = it.Name
            Dim oldPath = Path.Combine(If(folder, ""), oldName)
            Dim body = oldName
            Dim tail = ""
            If keepExtension Then SplitNameForLayout(oldName, it.IsFolder, body, tail)
            Dim converted = converter.Invoke(body)
            Dim newName = If(converted Is Nothing, oldName, converted & tail)
            Dim newPath = Path.Combine(If(folder, ""), newName)
            Dim status = "ok"
            If String.Equals(oldName, newName, StringComparison.Ordinal) Then
                status = "same"
            ElseIf String.IsNullOrWhiteSpace(newName) OrElse newName = "." OrElse newName = ".." OrElse newName.IndexOfAny(invalidChars) >= 0 Then
                status = "invalid"
            Else
                Dim caseOnly = String.Equals(oldPath, newPath, StringComparison.OrdinalIgnoreCase)
                Dim existsOther = Not caseOnly AndAlso (File.Exists(newPath) OrElse Directory.Exists(newPath))
                If existsOther OrElse Not claimed.Add(newName) Then
                    status = "clash"
                End If
            End If
            rows.Add(New RenamePreviewRow With {
                .OldPath = oldPath, .OldName = oldName,
                .NewName = newName, .NewPath = newPath,
                .IsFolder = it.IsFolder, .Status = status
            })
        Next
        Return rows
    End Function

    Public Function RenamePairsOf(rows As IEnumerable(Of RenamePreviewRow)) As List(Of Tuple(Of String, String))
        Dim list As New List(Of Tuple(Of String, String))()
        If rows Is Nothing Then Return list
        For Each r In rows
            If r IsNot Nothing AndAlso r.Status = "ok" Then
                list.Add(Tuple.Create(r.OldPath, r.NewPath))
            End If
        Next
        Return list
    End Function

    Public Function ParseCyrFlipWindows(data As JsonObject) As List(Of CyrFlipWindowInfo)
        Dim list As New List(Of CyrFlipWindowInfo)()
        Dim arr = TryCast(data?("windows"), JsonArray)
        If arr Is Nothing Then Return list
        For Each el In arr.OfType(Of JsonObject)()
            Dim pid As Integer = 0
            Dim pidVal = TryCast(el("pid"), JsonValue)
            If pidVal IsNot Nothing Then pidVal.TryGetValue(pid)
            Dim title = StrProp(el, "title")
            Dim prog = StrProp(el, "program")
            If pid <= 0 AndAlso String.IsNullOrWhiteSpace(title) Then Continue For
            list.Add(New CyrFlipWindowInfo With {.Pid = pid, .Title = title, .Program = prog})
        Next
        Return list
    End Function

    Public Function CyrFlipScreenshotFullArgs(outPath As String) As List(Of String)
        Return New List(Of String) From {"screenshot", "full", "--out", outPath}
    End Function

    Public Function CyrFlipScreenshotWindowArgs(pid As Integer, windowTitle As String, outPath As String) As List(Of String)
        Dim args As New List(Of String) From {"screenshot", "window"}
        If pid > 0 Then
            args.Add("--window-pid")
            args.Add(pid.ToString(CultureInfo.InvariantCulture))
        ElseIf Not String.IsNullOrWhiteSpace(windowTitle) Then
            args.Add("--window-title")
            args.Add(windowTitle.Trim())
        End If
        args.Add("--out")
        args.Add(outPath)
        Return args
    End Function

    Public Function PrimaryScreenRegion() As String
        Dim w = Math.Max(64, CInt(Math.Round(SystemParameters.PrimaryScreenWidth)))
        Dim h = Math.Max(64, CInt(Math.Round(SystemParameters.PrimaryScreenHeight)))
        Return "0,0," & w.ToString(CultureInfo.InvariantCulture) & "," & h.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Function CyrFlipRecordStartArgs(pid As Integer, windowTitle As String, regionSpec As String,
                                           format As String, outPath As String) As List(Of String)
        Dim args As New List(Of String) From {"record", "start"}
        If pid > 0 Then
            args.Add("--window-pid")
            args.Add(pid.ToString(CultureInfo.InvariantCulture))
        ElseIf Not String.IsNullOrWhiteSpace(windowTitle) Then
            args.Add("--window-title")
            args.Add(windowTitle.Trim())
        Else
            args.Add("--region")
            args.Add(If(String.IsNullOrWhiteSpace(regionSpec), PrimaryScreenRegion(), regionSpec.Trim()))
        End If
        Dim cleanFmt = If(String.Equals(format, "gif", StringComparison.OrdinalIgnoreCase), "gif", "mp4")
        args.Add("--format")
        args.Add(cleanFmt)
        args.Add("--out")
        args.Add(outPath)
        Return args
    End Function

    Public Function CyrFlipRecordStopArgs() As List(Of String)
        Return New List(Of String) From {"record", "stop"}
    End Function

    ' Builds the job payload for CyrFlip `picture sheet` (semicolon-separated --in, no --overwrite).
    Public Function BuildCyrFlipSheetJob(owner As FoundProgram, inputs As IList(Of String),
                                         requestedOutFile As String, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count < 2 OrElse inputs.Count > 64 Then Return Nothing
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
        Dim ext = ProgramFunctions.ResolveOutputFormat(requestedOutFile, If(String.IsNullOrWhiteSpace(Path.GetExtension(requestedOutFile)), "png", Path.GetExtension(requestedOutFile)))
        Dim safeOut = ProgramFunctions.FreeOutputFile(outDir, stem, ext, avoid, "")
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "picture sheet",
            .Destination = safeOut,
            .Describe = ActionTexts.ActionName("prog.cyrflip.sheet", lang).TrimEnd("."c) & " -> " & Path.GetFileName(safeOut),
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture sheet"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture sheet")
        }
        payload.Steps.Add(New List(Of String) From {"picture", "sheet", "--in", String.Join(";", inputs), "--out", safeOut})
        Return payload
    End Function

    Public Function CyrFlipCompareArgs(first As String, second As String) As List(Of String)
        Return New List(Of String) From {"picture", "compare", "--a", first, "--b", second}
    End Function

    Public Function BuildCyrFlipShrinkJob(owner As FoundProgram, inputs As IList(Of String),
                                          destFolder As String, widthPx As Integer, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse inputs Is Nothing OrElse inputs.Count = 0 Then Return Nothing
        Dim exe = owner.ExeForVerb("picture shrink")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim clamped = Math.Max(ProgramFunctions.MinResizeSide, Math.Min(ProgramFunctions.MaxResizeSide, If(widthPx <= 0, DefaultShrinkWidth, widthPx)))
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
            .Verb = "picture shrink",
            .Destination = destFolder,
            .Describe = ActionTexts.ActionName("prog.cyrflip.shrink", lang).TrimEnd("."c) & " -> " & destFolder,
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("picture shrink"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("picture shrink")
        }
        For Each src In inputs
            Dim fmt = ProgramFunctions.ResolveOutputFormat(src, "keep")
            Dim outPath = ProgramFunctions.FreeOutputFile(destFolder, Path.GetFileNameWithoutExtension(src), fmt, avoid, "-small")
            payload.Steps.Add(New List(Of String) From {
                "picture", "shrink", "--in", src, "--width", clamped.ToString(CultureInfo.InvariantCulture), "--out", outPath
            })
        Next
        Return payload
    End Function

    Public Function CyrFlipCropArgs(src As String, x As Integer, y As Integer, width As Integer, height As Integer, outPath As String) As List(Of String)
        Return New List(Of String) From {
            "picture", "crop", "--in", src,
            "--x", Math.Max(0, x).ToString(CultureInfo.InvariantCulture),
            "--y", Math.Max(0, y).ToString(CultureInfo.InvariantCulture),
            "--width", Math.Max(1, width).ToString(CultureInfo.InvariantCulture),
            "--height", Math.Max(1, height).ToString(CultureInfo.InvariantCulture),
            "--out", outPath
        }
    End Function

    Public Function CyrFlipFindTextArgs(query As String, filePath As String) As List(Of String)
        Return New List(Of String) From {"picture", "find-text", "--text", query, "--in", filePath}
    End Function

    Public Function BuildCyrFlipSendFileJob(owner As FoundProgram, filePath As String, lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Dim exe = owner.ExeForVerb("clipboard send")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "clipboard send",
            .Destination = Path.GetFileName(filePath),
            .Describe = ActionTexts.ActionName("prog.cyrflip.sendFile", lang).TrimEnd("."c) & ": " & Path.GetFileName(filePath),
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("clipboard send"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("clipboard send")
        }
        payload.Steps.Add(New List(Of String) From {"clipboard", "send", "--file", filePath})
        Return payload
    End Function

    Public Function CyrFlipKeepAwakeArgs(enabled As Boolean, Optional minutes As Integer = DefaultKeepAwakeMinutes) As List(Of String)
        If enabled Then
            Dim clamped = Math.Max(1, Math.Min(480, minutes))
            Return New List(Of String) From {"keepawake", "set", "--system", "true", "--minutes", clamped.ToString(CultureInfo.InvariantCulture)}
        End If
        Return New List(Of String) From {"keepawake", "set", "--system", "false"}
    End Function

    ' ---- Share Manager ----------------------------------------------------------------------------

    ' Parses `exchange devices` response, hides thisDevice, and orders online devices first.
    Public Function ParseShareDevices(data As JsonObject) As List(Of ShareDeviceInfo)
        Dim list As New List(Of ShareDeviceInfo)()
        Dim arr = TryCast(data?("devices"), JsonArray)
        If arr Is Nothing Then Return list
        For Each el In arr.OfType(Of JsonObject)()
            Dim isThis = False
            BoolProp(el, "thisDevice", isThis)
            If isThis Then Continue For
            Dim online = False
            BoolProp(el, "online", online)
            Dim id = StrProp(el, "deviceId")
            Dim name = StrProp(el, "name")
            Dim prod = StrProp(el, "product")
            If id.Length = 0 AndAlso name.Length = 0 Then Continue For
            list.Add(New ShareDeviceInfo With {
                .DeviceId = id, .Name = If(name.Length > 0, name, id),
                .Product = prod, .Online = online, .ThisDevice = False
            })
        Next
        Return list.OrderByDescending(Function(d) d.Online).ThenBy(Function(d) d.Name, StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    ' Builds one Share Manager `file send` job without --wait so it ends once stored for the phone.
    Public Function BuildShareSendJob(owner As FoundProgram, device As ShareDeviceInfo,
                                      files As IList(Of String), lang As String) As ProgramJobPayload
        If owner Is Nothing OrElse device Is Nothing OrElse files Is Nothing OrElse files.Count = 0 OrElse files.Count > MaxShareSendFiles Then Return Nothing
        Dim exe = owner.ExeForVerb("file send")
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim target = If(Not String.IsNullOrWhiteSpace(device.DeviceId), device.DeviceId, device.Name)
        If String.IsNullOrWhiteSpace(target) Then Return Nothing
        Dim stepArgs As New List(Of String) From {"file", "send", "--device", target}
        For Each f In files
            stepArgs.Add("--file")
            stepArgs.Add(f)
        Next
        Dim payload As New ProgramJobPayload With {
            .ProgramKey = owner.Program.Key,
            .ProgramName = owner.Program.Name,
            .Executable = exe,
            .Verb = "file send",
            .Destination = device.Name,
            .Describe = String.Format(CultureInfo.CurrentCulture, CommanderText.T("prog.share.sending", lang), files.Count, device.Name),
            .PassJsonFlag = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains("file send"),
            .PassResultFlag = owner.Probe.ResultVerbs.Count = 0 OrElse owner.Probe.ResultVerbs.Contains("file send")
        }
        payload.Steps.Add(stepArgs)
        Return payload
    End Function

    Public Function ShareAddArgs(folder As String) As List(Of String)
        Return New List(Of String) From {"share", "add", folder}
    End Function

    Public Function IsValidDailyTime(text As String) As Boolean
        Return Not String.IsNullOrWhiteSpace(text) AndAlso TimePattern.IsMatch(text.Trim())
    End Function

    Public Function ShareNightlyBackupArgs(sourceFolder As String, destFolder As String,
                                           dailyTime As String, keepCount As Integer) As List(Of String)
        If String.IsNullOrWhiteSpace(sourceFolder) OrElse String.IsNullOrWhiteSpace(destFolder) Then Return Nothing
        If String.Equals(sourceFolder.Trim().TrimEnd("\"c), destFolder.Trim().TrimEnd("\"c), StringComparison.OrdinalIgnoreCase) Then Return Nothing
        If Not IsValidDailyTime(dailyTime) Then Return Nothing
        Dim args As New List(Of String) From {
            "schedule", "add", "--action", "backup",
            "--source", sourceFolder.Trim(),
            "--destination", destFolder.Trim(),
            "--daily", dailyTime.Trim()
        }
        If keepCount >= 1 AndAlso keepCount <= 999 Then
            args.Add("--keep")
            args.Add(keepCount.ToString(CultureInfo.InvariantCulture))
        End If
        Return args
    End Function

    Public Function ShareBroadcastArgs(targetPath As String) As List(Of String)
        Return New List(Of String) From {"broadcast", "open", "--path", targetPath}
    End Function

    ' ---- Scenarios (OneClickRunner / CyrFlip quick launch) ----------------------------------------

    ' Chooses how a saved scenario starts: `scenario run --id <guid>` when advertised, or OneClickRunner's
    ' legacy `/run:<guid>` start-by-id hand-off when OneClickRunner has no command list, or CyrFlip quick launch.
    Public Function PlanScenarioLaunch(scenario As SavedScenario, oneClick As FoundProgram,
                                       cyrFlip As FoundProgram) As ScenarioLaunchPlan
        If scenario Is Nothing Then Return Nothing
        Dim idText = scenario.Id.ToString("D")
        Dim cyrCanRun = cyrFlip IsNot Nothing AndAlso cyrFlip.Installed AndAlso cyrFlip.Probe.Verbs.Contains("scenario run") AndAlso
                        Not String.IsNullOrEmpty(cyrFlip.ExeForVerb("scenario run"))
        If String.Equals(scenario.Source, "cyrflip", StringComparison.OrdinalIgnoreCase) Then
            If Not cyrCanRun Then Return Nothing
            Return New ScenarioLaunchPlan With {
                .Owner = cyrFlip, .Executable = cyrFlip.ExeForVerb("scenario run"),
                .Args = New List(Of String) From {"scenario", "run", "--id", idText},
                .UseAnswerCall = True
            }
        End If
        ' OneClickRunner scenario: canonical `scenario run` if advertised, else legacy `/run:<guid>`, else CyrFlip quick launch.
        If oneClick IsNot Nothing AndAlso oneClick.Installed Then
            If oneClick.Probe.Verbs.Contains("scenario run") AndAlso Not String.IsNullOrEmpty(oneClick.ExeForVerb("scenario run")) Then
                Return New ScenarioLaunchPlan With {
                    .Owner = oneClick, .Executable = oneClick.ExeForVerb("scenario run"),
                    .Args = New List(Of String) From {"scenario", "run", "--id", idText},
                    .UseAnswerCall = True
                }
            End If
            Return New ScenarioLaunchPlan With {
                .Owner = oneClick, .Executable = oneClick.InUse.Path,
                .Args = New List(Of String) From {"/run:" & idText},
                .UseAnswerCall = False
            }
        End If
        If cyrCanRun Then
            Return New ScenarioLaunchPlan With {
                .Owner = cyrFlip, .Executable = cyrFlip.ExeForVerb("scenario run"),
                .Args = New List(Of String) From {"scenario", "run", "--id", idText},
                .UseAnswerCall = True
            }
        End If
        Return Nothing
    End Function

    ' ---- small JSON helpers -----------------------------------------------------------------------

    Private Function StrProp(obj As JsonObject, key As String) As String
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return ""
        Dim s As String = Nothing
        If TryCast(node, JsonValue)?.TryGetValue(s) = True Then Return If(s, "")
        Return node.ToString()
    End Function

    Private Sub BoolProp(obj As JsonObject, key As String, ByRef value As Boolean)
        value = False
        Dim node As JsonNode = Nothing
        If obj Is Nothing OrElse Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return
        Dim jv = TryCast(node, JsonValue)
        If jv IsNot Nothing Then jv.TryGetValue(value)
    End Sub

End Module
