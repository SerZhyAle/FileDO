Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text

' APP-COMMANDS 0.9 section 13 (items AE, AF.2, AF.3, AF.4): confirmation strength, post-run
' panel refresh target, rule 13 switch gating and localized refusal formatting, pure invocation
' argument building with UTF-8 listFile and no-overwrite output paths, and a themed confirmation
' prompt helper reusing ConfirmPrompt (FILEDO-1545).

Public Enum DeclaredConfirmLevel
    None = 0
    Standard = 1
    Strong = 2
End Enum

Public Enum DeclaredRefreshTarget
    None = 0
    SourcePanel = 1
    OutputFolder = 2
    BothPanels = 3
End Enum

Public NotInheritable Class DeclaredSwitchEvaluation
    Public Property Bypassed As Boolean
    Public Property Blocked As Boolean
    Public Property SettingName As String = ""
    Public Property Message As String = ""
End Class

Public NotInheritable Class DeclaredInvocationRequest
    Public Property Inputs As IList(Of String) = New List(Of String)()
    Public Property OutputPath As String = ""
    Public Property DestinationFolder As String = ""
    Public Property WorkingDir As String = ""
    Public Property TempDir As String = ""
    Public Property ExtraArgs As IList(Of String) = New List(Of String)()
    Public Property PreferListFile As Boolean
    Public Property ListFileThreshold As Integer = 2
End Class

Public NotInheritable Class DeclaredInvocationPlan
    Public Property Steps As List(Of List(Of String)) = New List(Of List(Of String))()
    Public Property ResolvedOutputs As List(Of String) = New List(Of String)()
    Public Property TempListFiles As List(Of String) = New List(Of String)()
    Public Property ErrorKey As String = ""
    Public Property UsedListFile As Boolean

    Public ReadOnly Property Ok As Boolean
        Get
            Return ErrorKey.Length = 0 AndAlso Steps.Count > 0
        End Get
    End Property

    Public Sub CleanupTempFiles()
        For Each filePath In TempListFiles
            If String.IsNullOrWhiteSpace(filePath) Then Continue For
            Try
                If File.Exists(filePath) Then File.Delete(filePath)
            Catch
            End Try
        Next
    End Sub
End Class

Public Module DeclaredActionPolicy

    Private ReadOnly ForbiddenSecretFlags As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        "password", "pass", "passwd", "passphrase", "secret", "token",
        "api-key", "apikey", "access-token", "auth-token",
        "credential", "credentials", "private-key"
    }

    ' ---- confirmation strength (APP-COMMANDS 0.9 AF.4) -------------------------------------------

    Public Function ConfirmLevelForEffect(effect As DeclaredActionEffect) As DeclaredConfirmLevel
        Select Case effect
            Case DeclaredActionEffect.Reads, DeclaredActionEffect.CreatesBeside, DeclaredActionEffect.CreatesIn
                Return DeclaredConfirmLevel.None
            Case DeclaredActionEffect.ChangesInPlace, DeclaredActionEffect.Moves
                Return DeclaredConfirmLevel.Standard
            Case DeclaredActionEffect.Deletes, DeclaredActionEffect.Sends
                Return DeclaredConfirmLevel.Strong
            Case Else
                Return DeclaredConfirmLevel.Standard
        End Select
    End Function

    Public Function ConfirmLevelForRisk(risk As String) As DeclaredConfirmLevel
        Dim clean = If(risk, "").Trim().ToLowerInvariant()
        Select Case clean
            Case "", "safe", "reads-user-data"
                Return DeclaredConfirmLevel.None
            Case "writes-user-data"
                Return DeclaredConfirmLevel.Standard
            Case "leaves-machine"
                Return DeclaredConfirmLevel.Strong
            Case Else
                Return DeclaredConfirmLevel.Standard
        End Select
    End Function

    Public Function ConfirmLevelOf(effect As DeclaredActionEffect, risk As String) As DeclaredConfirmLevel
        Return CType(Math.Max(CInt(ConfirmLevelForEffect(effect)), CInt(ConfirmLevelForRisk(risk))), DeclaredConfirmLevel)
    End Function

    Public Function ConfirmLevelOf(action As DeclaredFileAction) As DeclaredConfirmLevel
        If action Is Nothing Then Return DeclaredConfirmLevel.None
        Return ConfirmLevelOf(action.Effect, action.Risk)
    End Function

    ' ---- post-run panel refresh target -----------------------------------------------------------

    Public Function RefreshTargetOf(effect As DeclaredActionEffect) As DeclaredRefreshTarget
        Select Case effect
            Case DeclaredActionEffect.Reads, DeclaredActionEffect.Sends
                Return DeclaredRefreshTarget.None
            Case DeclaredActionEffect.CreatesBeside, DeclaredActionEffect.ChangesInPlace, DeclaredActionEffect.Deletes
                Return DeclaredRefreshTarget.SourcePanel
            Case DeclaredActionEffect.CreatesIn
                Return DeclaredRefreshTarget.OutputFolder
            Case DeclaredActionEffect.Moves
                Return DeclaredRefreshTarget.BothPanels
            Case Else
                Return DeclaredRefreshTarget.SourcePanel
        End Select
    End Function

    Public Function RefreshTargetOf(action As DeclaredFileAction) As DeclaredRefreshTarget
        If action Is Nothing Then Return DeclaredRefreshTarget.None
        Return RefreshTargetOf(action.Effect)
    End Function

    ' ---- rule 13 gating and localized refusal formatting (APP-COMMANDS 0.9 AF.2) -----------------

    Public Function IsRule13Gated(action As DeclaredFileAction) As Boolean
        If action Is Nothing Then Return False
        If String.Equals(action.Forward, "never", StringComparison.OrdinalIgnoreCase) Then Return False
        If String.Equals(action.Risk, "safe", StringComparison.OrdinalIgnoreCase) Then Return False
        Return True
    End Function

    Friend Function EffectiveProgramName(programKey As String, programName As String, lang As String) As String
        If Not String.IsNullOrWhiteSpace(programName) Then Return programName.Trim()
        If Not String.IsNullOrWhiteSpace(programKey) Then Return programKey.Trim()
        Return CommanderText.T("decl.switch.programFallback", lang)
    End Function

    Friend Function EffectiveProgramName(owner As FoundProgram, lang As String) As String
        Dim key = If(owner?.Program?.Key, "")
        Dim name = FirstNonEmpty(owner?.Program?.Name, owner?.Probe?.ProductName, key)
        Return EffectiveProgramName(key, name, lang)
    End Function

    Public Function Rule13SettingName(programKey As String, programName As String, lang As String) As String
        Select Case If(programKey, "").Trim().ToLowerInvariant()
            Case "fms", "sharemanager"
                Return CommanderText.T("prog.switch.fms", lang)
            Case "streams"
                Return CommanderText.T("prog.switch.streams", lang)
            Case Else
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("decl.switch.setting", lang),
                                     EffectiveProgramName(programKey, programName, lang))
        End Select
    End Function

    Public Function Rule13SettingName(owner As FoundProgram, lang As String) As String
        Dim key = If(owner?.Program?.Key, "")
        Dim name = FirstNonEmpty(owner?.Program?.Name, owner?.Probe?.ProductName, key)
        Return Rule13SettingName(key, name, lang)
    End Function

    Public Function FormatSwitchRefusal(programKey As String, programName As String, lang As String,
                                        Optional actionTitle As String = "") As String
        Dim name = EffectiveProgramName(programKey, programName, lang)
        Dim setting = Rule13SettingName(programKey, name, lang)
        If Not String.IsNullOrWhiteSpace(actionTitle) Then
            Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("decl.switch.refusalWithAction", lang),
                                 name, actionTitle.Trim(), setting)
        End If
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("decl.switch.refusal", lang), name, setting)
    End Function

    Public Function FormatSwitchRefusal(owner As FoundProgram, lang As String,
                                        Optional action As DeclaredFileAction = Nothing) As String
        Dim key = If(owner?.Program?.Key, "")
        Dim name = FirstNonEmpty(owner?.Program?.Name, owner?.Probe?.ProductName, key)
        Dim title = If(action?.Title, "")
        Return FormatSwitchRefusal(key, name, lang, title)
    End Function

    Public Function EvaluateSwitchGate(owner As FoundProgram, action As DeclaredFileAction,
                                       reply As ProgramCallReply, lang As String) As DeclaredSwitchEvaluation
        If action IsNot Nothing AndAlso String.Equals(action.Forward, "never", StringComparison.OrdinalIgnoreCase) Then
            Return New DeclaredSwitchEvaluation With {.Bypassed = True, .Blocked = False}
        End If
        If reply IsNot Nothing AndAlso reply.Refusal = ProgramRefusalKind.SwitchOff Then
            Return New DeclaredSwitchEvaluation With {
                .Bypassed = False,
                .Blocked = True,
                .SettingName = Rule13SettingName(owner, lang),
                .Message = FormatSwitchRefusal(owner, lang, action)
            }
        End If
        Return New DeclaredSwitchEvaluation With {
            .Bypassed = Not IsRule13Gated(action),
            .Blocked = False
        }
    End Function

    ' ---- AF.3 secret-free CLI rules --------------------------------------------------------------

    Public Function FormatOptionFlag(rawName As String) As String
        Dim clean = If(rawName, "").Trim()
        If clean.Length = 0 Then Return ""
        If clean.StartsWith("-", StringComparison.Ordinal) Then Return clean
        Return "--" & clean
    End Function

    Public Function IsForbiddenSecretOption(arg As String) As Boolean
        If String.IsNullOrWhiteSpace(arg) Then Return False
        Dim trimmed = arg.Trim()
        If Not trimmed.StartsWith("-", StringComparison.Ordinal) Then Return False
        Dim eq = trimmed.IndexOf("="c)
        Dim flagPart = If(eq >= 0, trimmed.Substring(0, eq), trimmed)
        Dim name = flagPart.TrimStart("-"c).ToLowerInvariant()
        If name.Length = 0 Then Return False
        If name.EndsWith("-file", StringComparison.Ordinal) OrElse name.EndsWith("-env", StringComparison.Ordinal) Then
            Return False
        End If
        Return ForbiddenSecretFlags.Contains(name)
    End Function

    Public Function ContainsSecretCliArgument(args As IEnumerable(Of String)) As Boolean
        If args Is Nothing Then Return False
        For Each a In args
            If IsForbiddenSecretOption(a) Then Return True
        Next
        Return False
    End Function

    ' ---- UTF-8 listFile writer -------------------------------------------------------------------

    ' Writes a UTF-8 (no BOM) list file containing one path per line. Returns Nothing on I/O failure.
    Public Function WriteUtf8ListFile(paths As IEnumerable(Of String), Optional tempDir As String = "") As String
        If paths Is Nothing Then Return Nothing
        Dim lines = paths.Where(Function(p) Not String.IsNullOrWhiteSpace(p)).Select(Function(p) p.Trim()).ToList()
        If lines.Count = 0 Then Return Nothing
        Dim folder = If(Not String.IsNullOrWhiteSpace(tempDir), tempDir.Trim(), Path.Combine(CommanderTemp.Root, "lists"))
        Dim filePath = Path.Combine(folder, "decl-" & Guid.NewGuid().ToString("N").Substring(0, 8) & ".txt")
        Try
            Directory.CreateDirectory(folder)
            File.WriteAllLines(filePath, lines, New UTF8Encoding(False))
            Return filePath
        Catch
            Return Nothing
        End Try
    End Function

    ' ---- pure invocation argument builder --------------------------------------------------------

    Public Function BuildInvocationSteps(action As DeclaredFileAction, request As DeclaredInvocationRequest) As DeclaredInvocationPlan
        Dim plan As New DeclaredInvocationPlan()
        If action Is Nothing OrElse String.IsNullOrWhiteSpace(action.Verb) Then
            plan.ErrorKey = "decl.err.invalidAction"
            Return plan
        End If
        Dim verbTokens = action.Verb.Trim().Split({" "c}, StringSplitOptions.RemoveEmptyEntries)
        If verbTokens.Length = 0 Then
            plan.ErrorKey = "decl.err.invalidAction"
            Return plan
        End If

        Dim req = If(request, New DeclaredInvocationRequest())
        Dim inp = If(action.Input, New DeclaredActionInput With {.Positional = True})
        Dim optFlag = FormatOptionFlag(inp.OptionName)
        Dim listFlag = FormatOptionFlag(inp.ListFileOption)
        Dim outFlag = FormatOptionFlag(action.OutputOption)
        Dim extraArgs = If(req.ExtraArgs IsNot Nothing,
                           req.ExtraArgs.Where(Function(a) a IsNot Nothing).ToList(),
                           New List(Of String)())

        ' Enforce AF.3 upfront before writing any temporary list file.
        If IsForbiddenSecretOption(optFlag) OrElse IsForbiddenSecretOption(listFlag) OrElse
           IsForbiddenSecretOption(outFlag) OrElse ContainsSecretCliArgument(extraArgs) Then
            plan.ErrorKey = "decl.err.secretArg"
            Return plan
        End If

        Dim effectiveInputs As New List(Of String)()
        If req.Inputs IsNot Nothing Then
            For Each raw In req.Inputs
                If Not String.IsNullOrWhiteSpace(raw) Then effectiveInputs.Add(raw.Trim())
            Next
        End If
        If effectiveInputs.Count = 0 AndAlso action.Accepts IsNot Nothing AndAlso
           action.Accepts.Items = DeclaredAcceptsItems.Panel AndAlso Not String.IsNullOrWhiteSpace(req.WorkingDir) Then
            effectiveInputs.Add(req.WorkingDir.Trim())
        End If
        If effectiveInputs.Count = 0 Then
            plan.ErrorKey = "decl.err.noItems"
            Return plan
        End If

        Dim avoid As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each src In effectiveInputs
            avoid.Add(SafeFullPath(src))
        Next

        Dim outKind = If(action.OutputKind, "").Trim().ToLowerInvariant()
        Dim rawOut = If(req.OutputPath, "").Trim()
        Dim destFolder = If(req.DestinationFolder, "").Trim()
        Dim isFolderOutput = (outKind = "folder" OrElse outKind = "dir" OrElse outKind = "directory") OrElse
                             (outKind.Length = 0 AndAlso (
                                 (rawOut.Length > 0 AndAlso (Directory.Exists(rawOut) OrElse
                                     rawOut.EndsWith("\"c) OrElse rawOut.EndsWith("/"c) OrElse
                                     (action.Effect = DeclaredActionEffect.CreatesIn AndAlso String.IsNullOrEmpty(Path.GetExtension(rawOut))))) OrElse
                                 (rawOut.Length = 0 AndAlso action.Effect = DeclaredActionEffect.CreatesIn)))

        If inp.PerItem Then
            For Each item In effectiveInputs
                Dim stepArgs As New List(Of String)(verbTokens)
                If optFlag.Length > 0 Then
                    stepArgs.Add(optFlag)
                End If
                stepArgs.Add(item)
                If outFlag.Length > 0 Then
                    Dim stepOut = ResolveStepOutput(item, effectiveInputs.Count, isFolderOutput, rawOut, destFolder, req.WorkingDir, avoid)
                    stepArgs.Add(outFlag)
                    stepArgs.Add(stepOut)
                    plan.ResolvedOutputs.Add(stepOut)
                End If
                stepArgs.AddRange(extraArgs)
                plan.Steps.Add(stepArgs)
            Next
        Else
            Dim stepArgs As New List(Of String)(verbTokens)
            Dim threshold = Math.Max(1, req.ListFileThreshold)
            Dim useListFile = listFlag.Length > 0 AndAlso
                              (req.PreferListFile OrElse (optFlag.Length = 0 AndAlso Not inp.Positional) OrElse effectiveInputs.Count >= threshold)
            If useListFile Then
                Dim listPath = WriteUtf8ListFile(effectiveInputs, req.TempDir)
                If String.IsNullOrEmpty(listPath) Then
                    plan.ErrorKey = "decl.err.listFile"
                    Return plan
                End If
                plan.TempListFiles.Add(listPath)
                plan.UsedListFile = True
                stepArgs.Add(listFlag)
                stepArgs.Add(listPath)
            ElseIf optFlag.Length > 0 Then
                For Each item In effectiveInputs
                    stepArgs.Add(optFlag)
                    stepArgs.Add(item)
                Next
            Else
                stepArgs.AddRange(effectiveInputs)
            End If

            If outFlag.Length > 0 Then
                Dim batchOut = ResolveBatchOutput(effectiveInputs(0), isFolderOutput, rawOut, destFolder, req.WorkingDir, avoid)
                stepArgs.Add(outFlag)
                stepArgs.Add(batchOut)
                plan.ResolvedOutputs.Add(batchOut)
            End If
            stepArgs.AddRange(extraArgs)
            plan.Steps.Add(stepArgs)
        End If

        ' Final AF.3 safety guard across every emitted step.
        For Each stepArgs In plan.Steps
            If ContainsSecretCliArgument(stepArgs) Then
                plan.CleanupTempFiles()
                plan.Steps.Clear()
                plan.ResolvedOutputs.Clear()
                plan.TempListFiles.Clear()
                plan.UsedListFile = False
                plan.ErrorKey = "decl.err.secretArg"
                Return plan
            End If
        Next

        Return plan
    End Function

    Private Function ResolveStepOutput(item As String, totalCount As Integer, isFolderOutput As Boolean,
                                       rawOut As String, destFolder As String, workingDir As String,
                                       avoid As HashSet(Of String)) As String
        If isFolderOutput Then
            Return FirstNonEmpty(rawOut, destFolder, workingDir, SafeDirName(item), ".")
        End If
        If rawOut.Length > 0 AndAlso totalCount = 1 Then
            Dim dir = FirstNonEmpty(SafeDirName(rawOut), destFolder, SafeDirName(item), workingDir, ".")
            Dim stem = FirstNonEmpty(Path.GetFileNameWithoutExtension(rawOut), "output")
            Dim ext = Path.GetExtension(rawOut).TrimStart("."c)
            If ext.Length = 0 Then ext = "out"
            Return ProgramFunctions.FreeOutputFile(dir, stem, ext, avoid, "")
        End If
        Dim itemDir = FirstNonEmpty(destFolder, SafeDirName(rawOut), SafeDirName(item), workingDir, ".")
        Dim itemStem = FirstNonEmpty(Path.GetFileNameWithoutExtension(item), "output")
        Dim itemExt = Path.GetExtension(item).TrimStart("."c)
        If itemExt.Length = 0 Then itemExt = "out"
        Return ProgramFunctions.FreeOutputFile(itemDir, itemStem, itemExt, avoid, "-out")
    End Function

    Private Function ResolveBatchOutput(firstItem As String, isFolderOutput As Boolean,
                                        rawOut As String, destFolder As String, workingDir As String,
                                        avoid As HashSet(Of String)) As String
        If isFolderOutput Then
            Return FirstNonEmpty(rawOut, destFolder, workingDir, SafeDirName(firstItem), ".")
        End If
        If rawOut.Length > 0 Then
            Dim dir = FirstNonEmpty(SafeDirName(rawOut), destFolder, SafeDirName(firstItem), workingDir, ".")
            Dim stem = FirstNonEmpty(Path.GetFileNameWithoutExtension(rawOut), "output")
            Dim ext = Path.GetExtension(rawOut).TrimStart("."c)
            If ext.Length = 0 Then ext = "out"
            Return ProgramFunctions.FreeOutputFile(dir, stem, ext, avoid, "")
        End If
        Dim fallbackDir = FirstNonEmpty(destFolder, SafeDirName(firstItem), workingDir, ".")
        Dim fallbackStem = FirstNonEmpty(Path.GetFileNameWithoutExtension(firstItem), "output")
        Dim fallbackExt = Path.GetExtension(firstItem).TrimStart("."c)
        If fallbackExt.Length = 0 Then fallbackExt = "out"
        Return ProgramFunctions.FreeOutputFile(fallbackDir, fallbackStem, fallbackExt, avoid, "-out")
    End Function

    Private Function SafeDirName(pathText As String) As String
        If String.IsNullOrWhiteSpace(pathText) Then Return ""
        Try
            Dim dir = Path.GetDirectoryName(pathText)
            Return If(dir, "")
        Catch
            Return ""
        End Try
    End Function

    Private Function SafeFullPath(pathText As String) As String
        Try
            Return Path.GetFullPath(pathText)
        Catch
            Return pathText
        End Try
    End Function

    ' ---- surfacing helpers (FILEDO-1546) ---------------------------------------------------------

    Public Function ActionIdOf(programKey As String, verb As String) As String
        Return "decl." & SanitizeIdToken(programKey) & "." & SanitizeIdToken(verb)
    End Function

    Private Function SanitizeIdToken(raw As String) As String
        If String.IsNullOrWhiteSpace(raw) Then Return "item"
        Dim sb As New StringBuilder(raw.Length)
        Dim lastDash = False
        For Each ch In raw.Trim().ToLowerInvariant()
            If (ch >= "a"c AndAlso ch <= "z"c) OrElse (ch >= "0"c AndAlso ch <= "9"c) OrElse ch = "."c OrElse ch = "_"c Then
                sb.Append(ch)
                lastDash = False
            ElseIf Not lastDash Then
                sb.Append("-"c)
                lastDash = True
            End If
        Next
        Dim cleaned = sb.ToString().Trim("-"c)
        Return If(cleaned.Length > 0, cleaned, "item")
    End Function

    Public Function ResolveCaption(action As DeclaredFileAction, lang As String) As String
        If action Is Nothing Then Return "Action"
        If Not String.IsNullOrWhiteSpace(action.Title) Then Return action.Title.Trim()
        Dim meaningCap = DeclaredActionTexts.MeaningCaption(action.Meaning, lang)
        If meaningCap.Length > 0 Then Return meaningCap
        If Not String.IsNullOrWhiteSpace(action.Summary) AndAlso action.Summary.Trim().Length <= DeclaredFileAction.MaxTitleLength Then
            Return action.Summary.Trim()
        End If
        Dim rawVerb = If(action.Verb, "").Replace("-"c, " "c).Replace("_"c, " "c).Trim()
        If rawVerb.Length = 0 Then Return "Action"
        If rawVerb.Length = 1 Then Return rawVerb.ToUpper(CultureInfo.InvariantCulture)
        Return Char.ToUpper(rawVerb(0), CultureInfo.InvariantCulture) & rawVerb.Substring(1)
    End Function

    Public Function CommandListCaption(owner As FoundProgram, action As DeclaredFileAction, lang As String) As String
        Dim caption = ResolveCaption(action, lang)
        Dim progName = EffectiveProgramName(owner, lang)
        If progName.Length > 0 AndAlso caption.IndexOf(progName, StringComparison.CurrentCultureIgnoreCase) < 0 Then
            Return caption & " (" & progName & ")"
        End If
        Return caption
    End Function

    Public Function MatchesPlacement(action As DeclaredFileAction, context As ActionContext) As Boolean
        If action Is Nothing OrElse context Is Nothing Then Return False
        Dim items = If(context.Items, New List(Of PanelItem)()).Where(Function(i) i IsNot Nothing AndAlso Not i.IsParent).ToList()
        Dim kind = If(action.Placement IsNot Nothing, action.Placement.Kind, DeclaredActionPlacementKind.None)
        Select Case kind
            Case DeclaredActionPlacementKind.None
                Return True
            Case DeclaredActionPlacementKind.File
                Return items.Count = 1 AndAlso Not items(0).IsFolder
            Case DeclaredActionPlacementKind.Folder
                Return (items.Count >= 1 AndAlso items.All(Function(i) i.IsFolder)) OrElse
                       (items.Count = 0 AndAlso Not String.IsNullOrWhiteSpace(context.Folder))
            Case DeclaredActionPlacementKind.Selection
                Return items.Count >= 1
            Case DeclaredActionPlacementKind.Panel
                Return Not String.IsNullOrWhiteSpace(context.Folder)
            Case Else
                Return False
        End Select
    End Function

    Public Function IsFolderOutput(action As DeclaredFileAction) As Boolean
        If action Is Nothing Then Return False
        Dim outKind = If(action.OutputKind, "").Trim().ToLowerInvariant()
        If outKind = "folder" OrElse outKind = "dir" OrElse outKind = "directory" Then Return True
        If outKind.Length = 0 AndAlso action.Effect = DeclaredActionEffect.CreatesIn Then Return True
        If action.Input IsNot Nothing AndAlso action.Input.PerItem Then Return True
        Return False
    End Function

    Friend Function FirstNonEmpty(ParamArray values As String()) As String
        If values Is Nothing Then Return ""
        For Each v In values
            If Not String.IsNullOrWhiteSpace(v) Then Return v.Trim()
        Next
        Return ""
    End Function

End Module

' Themed confirmation prompt helper for declared fileAction invocations (APP-COMMANDS 0.9 AF.4).
' Reuses ConfirmPrompt so Cancel is the default focused button and all colours come from palette roles.
Public NotInheritable Class DeclaredActionConfirmPrompt

    Public Shared Function ConfirmButtonText(action As DeclaredFileAction, level As DeclaredConfirmLevel, lang As String) As String
        If level = DeclaredConfirmLevel.Strong Then
            If action IsNot Nothing AndAlso action.Effect = DeclaredActionEffect.Deletes Then
                Return CommanderText.T("decl.confirm.btn.delete", lang)
            End If
            If action IsNot Nothing AndAlso (action.Effect = DeclaredActionEffect.Sends OrElse
                String.Equals(action.Risk, "leaves-machine", StringComparison.OrdinalIgnoreCase)) Then
                Return CommanderText.T("decl.confirm.btn.send", lang)
            End If
            Return CommanderText.T("decl.confirm.btn.continue", lang)
        End If
        Return CommanderText.T("decl.confirm.btn.run", lang)
    End Function

    Public Shared Function EffectNote(action As DeclaredFileAction, level As DeclaredConfirmLevel, lang As String) As String
        If action IsNot Nothing Then
            If action.Effect = DeclaredActionEffect.Deletes Then Return CommanderText.T("decl.effect.deletes", lang)
            If action.Effect = DeclaredActionEffect.Sends OrElse
               String.Equals(action.Risk, "leaves-machine", StringComparison.OrdinalIgnoreCase) Then
                Return CommanderText.T("decl.effect.sends", lang)
            End If
            If action.Effect = DeclaredActionEffect.ChangesInPlace Then Return CommanderText.T("decl.effect.changesInPlace", lang)
            If action.Effect = DeclaredActionEffect.Moves Then Return CommanderText.T("decl.effect.moves", lang)
        End If
        Return CommanderText.T("decl.effect.writes", lang)
    End Function

    Public Shared Function FormatConfirmMessage(action As DeclaredFileAction, owner As FoundProgram,
                                                itemNames As IList(Of String), lang As String,
                                                Optional levelOverride As DeclaredConfirmLevel? = Nothing) As String
        Dim level = If(levelOverride.HasValue, levelOverride.Value, DeclaredActionPolicy.ConfirmLevelOf(action))
        Dim actionCaption = DeclaredActionPolicy.ResolveCaption(action, lang)
        Dim progName = DeclaredActionPolicy.EffectiveProgramName(owner, lang)
        Dim note = EffectNote(action, level, lang)
        Dim count = If(itemNames IsNot Nothing, itemNames.Count, 0)
        If count = 1 Then
            Dim rawName = If(itemNames(0), "")
            Dim leaf = rawName
            Try
                Dim fileName = Path.GetFileName(rawName)
                If Not String.IsNullOrEmpty(fileName) Then leaf = fileName
            Catch
            End Try
            Dim key = If(level = DeclaredConfirmLevel.Strong, "decl.confirm.strong.one", "decl.confirm.standard.one")
            Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key, lang), actionCaption, progName, leaf, note)
        End If
        Dim manyKey = If(level = DeclaredConfirmLevel.Strong, "decl.confirm.strong.many", "decl.confirm.standard.many")
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(manyKey, lang), actionCaption, progName, count, note)
    End Function

    Friend Shared Function Build(owner As Window, action As DeclaredFileAction, found As FoundProgram,
                                 itemNames As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 Optional helpSurface As String = "") As Window
        Dim level = DeclaredActionPolicy.ConfirmLevelOf(action)
        If level = DeclaredConfirmLevel.None Then Return Nothing
        Dim title = DeclaredActionPolicy.ResolveCaption(action, lang)
        Dim body = FormatConfirmMessage(action, found, itemNames, lang, level)
        Dim yesText = ConfirmButtonText(action, level, lang)
        Return ConfirmPrompt.Build(owner, title, body, yesText, lang, role, helpSurface)
    End Function

    Public Shared Function Ask(owner As Window, action As DeclaredFileAction, found As FoundProgram,
                               itemNames As IList(Of String), lang As String, role As Func(Of String, Brush),
                               Optional helpSurface As String = "") As Boolean
        Dim level = DeclaredActionPolicy.ConfirmLevelOf(action)
        If level = DeclaredConfirmLevel.None Then Return True
        Dim title = DeclaredActionPolicy.ResolveCaption(action, lang)
        Dim body = FormatConfirmMessage(action, found, itemNames, lang, level)
        Dim yesText = ConfirmButtonText(action, level, lang)
        Return ConfirmPrompt.Ask(owner, title, body, yesText, lang, role, helpSurface)
    End Function

End Class
