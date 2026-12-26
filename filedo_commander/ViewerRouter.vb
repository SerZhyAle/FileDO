Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO

' File kind classification for F3 routing (FILEDO-0713, phase P06 of FILEDO-0384).
Public Enum ViewerFileKind
    TextOrBinary = 0
    Media = 1
    Document = 2
End Enum

' Chosen viewer or editor target for one file.
Public Enum ViewerRouteKind
    BuiltInViewer = 0
    CustomViewer = 1
    FmsWin = 2
    DocReader = 3
    WindowsDefault = 4
    Unset = 5
    AddonViewer = 6
End Enum

' How a temporary copy extracted from an archive, container or device should be opened.
Public Enum CopyOpenMode
    DefaultEnter = 0
    View = 1
    ViewByName = 2
    ViewAlt = 3
    Edit = 4
    EditAlt = 5
End Enum

' Pure routing plan returned by ViewerRouter for testing and launching without side effects.
Public NotInheritable Class ViewerRoutePlan
    Public Property Kind As ViewerRouteKind = ViewerRouteKind.BuiltInViewer
    Public Property FileKind As ViewerFileKind = ViewerFileKind.TextOrBinary
    Public Property Executable As String = ""
    Public Property Arguments As List(Of String) = New List(Of String)()
    Public Property TargetPath As String = ""
    Public Property WorkingDirectory As String = ""
    Public Property AddonId As String = ""
    Public Property AddonName As String = ""
    Public Property UsedFallback As Boolean
    Public Property NoteKey As String = ""
End Class

' Per-kind F3 viewer routing, Shift+F3 scheme behavior, Alt+F3/Alt+Shift+F4 secondary programs
' and Shift+F4 non-overwriting new text file creation (FILEDO-0713, phase P06 of FILEDO-0384).
' Pure planning functions stay free of UI so SelfTestViewerRouting can verify every branch.
Public Module ViewerRouter

    Public Const DefaultNewTextBaseName As String = "New file.txt"

    ' Pictures, video and audio route to FMS_Win when installed.
    Public ReadOnly MediaKinds As String() =
        ProgramFinder.MediaKinds.Concat(ProgramFinder.AudioKinds).Distinct(StringComparer.OrdinalIgnoreCase).ToArray()

    ' Books and rich documents route to doc2html or the configured reader when available.
    ' Plain text/markup (.txt, .log, .md, .html, .htm, source code, etc.) stays in the built-in viewer.
    Public ReadOnly BookDocumentKinds As String() = {
        "epub", "fb2", "pdf", "docx", "doc", "odt", "rtf", "mobi", "azw3", "djvu", "cbz", "cbr", "cb7", "cbt"
    }

    Public Function Classify(filePath As String) As ViewerFileKind
        Dim ext = Path.GetExtension(If(filePath, "")).TrimStart("."c).ToLowerInvariant()
        If ext.Length = 0 Then Return ViewerFileKind.TextOrBinary
        If MediaKinds.Contains(ext, StringComparer.OrdinalIgnoreCase) Then Return ViewerFileKind.Media
        If BookDocumentKinds.Contains(ext, StringComparer.OrdinalIgnoreCase) Then Return ViewerFileKind.Document
        Return ViewerFileKind.TextOrBinary
    End Function

    ' Plans F3 routing for one file. When primaryViewerExe is set, it overrides per-kind routing
    ' (preserving the existing Settings > Open with "open.viewer" contract).
    ' Note: FMS_Win receives {"open", filePath}, which opens the folder at that file until
    ' explicit file-list selection lands (fms-lite:FMSWIN-1022 / FILEDO-0708).
    Public Function PlanView(filePath As String,
                             options As PanelOptions,
                             fmsWinExe As String,
                             doc2HtmlExe As String,
                             Optional primaryViewerExe As String = "",
                             Optional mediaOpensInFms As Boolean = True,
                             Optional workingDir As String = Nothing) As ViewerRoutePlan
        Dim target = If(filePath, "")
        Dim workDir = ResolveWorkingDir(target, workingDir)
        Dim fileKind = Classify(target)

        If Not String.IsNullOrWhiteSpace(primaryViewerExe) Then
            Return New ViewerRoutePlan With {
                .Kind = ViewerRouteKind.CustomViewer,
                .FileKind = fileKind,
                .Executable = primaryViewerExe.Trim(),
                .Arguments = New List(Of String) From {target},
                .TargetPath = target,
                .WorkingDirectory = workDir
            }
        End If

        Dim viewerAddon = AddonViewerWiring.FindViewerFor(target)
        If viewerAddon IsNot Nothing Then
            Return New ViewerRoutePlan With {
                .Kind = ViewerRouteKind.AddonViewer,
                .FileKind = fileKind,
                .AddonId = viewerAddon.Id,
                .AddonName = viewerAddon.Name,
                .TargetPath = target,
                .WorkingDirectory = workDir
            }
        End If

        Dim fallbackToWindows = String.Equals(options?.MediaViewFallback, "windows", StringComparison.OrdinalIgnoreCase)
        Dim fallbackKind = If(fallbackToWindows, ViewerRouteKind.WindowsDefault, ViewerRouteKind.BuiltInViewer)

        Select Case fileKind
            Case ViewerFileKind.Media
                If mediaOpensInFms Then
                    Dim fmsExe = FirstNonEmpty(options?.FmsWinPath, fmsWinExe)
                    If fmsExe.Length > 0 Then
                        Return New ViewerRoutePlan With {
                            .Kind = ViewerRouteKind.FmsWin,
                            .FileKind = fileKind,
                            .Executable = fmsExe,
                            .Arguments = New List(Of String) From {"open", target},
                            .TargetPath = target,
                            .WorkingDirectory = workDir
                        }
                    End If
                    Return New ViewerRoutePlan With {
                        .Kind = fallbackKind,
                        .FileKind = fileKind,
                        .TargetPath = target,
                        .WorkingDirectory = workDir,
                        .UsedFallback = True,
                        .NoteKey = "vroute.fmsFallback"
                    }
                End If
                Return New ViewerRoutePlan With {
                    .Kind = fallbackKind,
                    .FileKind = fileKind,
                    .TargetPath = target,
                    .WorkingDirectory = workDir
                }

            Case ViewerFileKind.Document
                Dim readerExe = FirstNonEmpty(options?.DocReaderPath, doc2HtmlExe)
                If readerExe.Length > 0 Then
                    Return New ViewerRoutePlan With {
                        .Kind = ViewerRouteKind.DocReader,
                        .FileKind = fileKind,
                        .Executable = readerExe,
                        .Arguments = New List(Of String) From {target},
                        .TargetPath = target,
                        .WorkingDirectory = workDir
                    }
                End If
                Return New ViewerRoutePlan With {
                    .Kind = fallbackKind,
                    .FileKind = fileKind,
                    .TargetPath = target,
                    .WorkingDirectory = workDir,
                    .UsedFallback = True,
                    .NoteKey = "vroute.docFallback"
                }

            Case Else
                Return New ViewerRoutePlan With {
                    .Kind = ViewerRouteKind.BuiltInViewer,
                    .FileKind = fileKind,
                    .TargetPath = target,
                    .WorkingDirectory = workDir
                }
        End Select
    End Function

    ' Plans F3 for a selection of files. When multiple media files route to FMS_Win, only the
    ' first selected file is launched (FMS_Win opens its folder at that file).
    Public Function PlanViewSelection(paths As IList(Of String),
                                      options As PanelOptions,
                                      fmsWinExe As String,
                                      doc2HtmlExe As String,
                                      Optional primaryViewerExe As String = "",
                                      Optional mediaOpensInFms As Boolean = True,
                                      Optional workingDirResolver As Func(Of String, String) = Nothing) As List(Of ViewerRoutePlan)
        Dim plans As New List(Of ViewerRoutePlan)()
        If paths Is Nothing Then Return plans
        Dim fmsAdded = False
        For Each p In paths
            If String.IsNullOrWhiteSpace(p) Then Continue For
            Dim wd = If(workingDirResolver IsNot Nothing, workingDirResolver(p), Nothing)
            Dim plan = PlanView(p, options, fmsWinExe, doc2HtmlExe, primaryViewerExe, mediaOpensInFms, wd)
            If plan.Kind = ViewerRouteKind.FmsWin Then
                If fmsAdded Then Continue For
                fmsAdded = True
            End If
            plans.Add(plan)
        Next
        Return plans
    End Function

    ' Plans Shift+F3: cursor file only in Total Commander scheme; selected files routed by name/extension in NC/DN scheme.
    Public Function PlanViewByName(paths As IList(Of String),
                                   cursorPath As String,
                                   scheme As KeyScheme,
                                   options As PanelOptions,
                                   fmsWinExe As String,
                                   doc2HtmlExe As String,
                                   Optional mediaOpensInFms As Boolean = True,
                                   Optional workingDirResolver As Func(Of String, String) = Nothing) As List(Of ViewerRoutePlan)
        If scheme = KeyScheme.TotalCommander Then
            Dim singleTarget = FirstNonEmpty(cursorPath, If(paths IsNot Nothing AndAlso paths.Count > 0, paths(0), ""))
            If singleTarget.Length = 0 Then Return New List(Of ViewerRoutePlan)()
            Dim wd = If(workingDirResolver IsNot Nothing, workingDirResolver(singleTarget), Nothing)
            Return New List(Of ViewerRoutePlan) From {
                PlanView(singleTarget, options, fmsWinExe, doc2HtmlExe, "", mediaOpensInFms, wd)
            }
        End If
        Dim targets As IList(Of String) = If(paths IsNot Nothing AndAlso paths.Count > 0,
                                             paths,
                                             If(String.IsNullOrWhiteSpace(cursorPath), New List(Of String)(), New List(Of String) From {cursorPath}))
        Return PlanViewSelection(targets, options, fmsWinExe, doc2HtmlExe, "", mediaOpensInFms, workingDirResolver)
    End Function

    ' Plans Alt+F3 (second configured viewer).
    Public Function PlanAltView(filePath As String, options As PanelOptions, Optional workingDir As String = Nothing) As ViewerRoutePlan
        Dim target = If(filePath, "")
        Dim workDir = ResolveWorkingDir(target, workingDir)
        Dim exe = FirstNonEmpty(options?.SecondViewerPath)
        If exe.Length = 0 Then
            Return New ViewerRoutePlan With {
                .Kind = ViewerRouteKind.Unset,
                .FileKind = Classify(target),
                .TargetPath = target,
                .WorkingDirectory = workDir,
                .NoteKey = "vroute.altViewerUnset"
            }
        End If
        Return New ViewerRoutePlan With {
            .Kind = ViewerRouteKind.CustomViewer,
            .FileKind = Classify(target),
            .Executable = exe,
            .Arguments = New List(Of String) From {target},
            .TargetPath = target,
            .WorkingDirectory = workDir
        }
    End Function

    ' Plans Alt+Shift+F4 (second configured editor).
    Public Function PlanAltEdit(filePath As String, options As PanelOptions, Optional workingDir As String = Nothing) As ViewerRoutePlan
        Dim target = If(filePath, "")
        Dim workDir = ResolveWorkingDir(target, workingDir)
        Dim exe = FirstNonEmpty(options?.SecondEditorPath)
        If exe.Length = 0 Then
            Return New ViewerRoutePlan With {
                .Kind = ViewerRouteKind.Unset,
                .FileKind = Classify(target),
                .TargetPath = target,
                .WorkingDirectory = workDir,
                .NoteKey = "vroute.altEditorUnset"
            }
        End If
        Return New ViewerRoutePlan With {
            .Kind = ViewerRouteKind.CustomViewer,
            .FileKind = Classify(target),
            .Executable = exe,
            .Arguments = New List(Of String) From {target},
            .TargetPath = target,
            .WorkingDirectory = workDir
        }
    End Function

    ' Plans F4 (primary editor; Notepad when none is configured).
    Public Function PlanPrimaryEdit(filePath As String, editorExe As String, Optional workingDir As String = Nothing) As ViewerRoutePlan
        Dim target = If(filePath, "")
        Dim workDir = ResolveWorkingDir(target, workingDir)
        Dim exe = FirstNonEmpty(editorExe, "notepad.exe")
        Return New ViewerRoutePlan With {
            .Kind = ViewerRouteKind.CustomViewer,
            .FileKind = Classify(target),
            .Executable = exe,
            .Arguments = New List(Of String) From {target},
            .TargetPath = target,
            .WorkingDirectory = workDir
        }
    End Function

    ' Builds a ProcessStartInfo for an external viewer/editor/default route.
    Public Function BuildProcessStartInfo(plan As ViewerRoutePlan) As ProcessStartInfo
        If plan Is Nothing Then Return Nothing
        If plan.Kind = ViewerRouteKind.WindowsDefault Then
            Return New ProcessStartInfo(plan.TargetPath) With {
                .UseShellExecute = True,
                .WorkingDirectory = If(plan.WorkingDirectory, "")
            }
        End If
        If String.IsNullOrWhiteSpace(plan.Executable) Then Return Nothing
        Dim info As New ProcessStartInfo(plan.Executable) With {
            .UseShellExecute = True,
            .WorkingDirectory = If(plan.WorkingDirectory, "")
        }
        If plan.Arguments IsNot Nothing AndAlso plan.Arguments.Count > 0 Then
            info.Arguments = String.Join(" ", plan.Arguments.Select(Function(a) ArgQuoting.EscapeArg(a)))
        End If
        Return info
    End Function

    ' Computes the next non-existing file path using portfolio numeric-suffix naming (name.txt, name (2).txt, ...).
    Public Function NextFreeTextFilePath(folder As String, Optional baseName As String = DefaultNewTextBaseName) As String
        Dim cleanName = If(String.IsNullOrWhiteSpace(baseName), DefaultNewTextBaseName, baseName.Trim())
        Dim ext = Path.GetExtension(cleanName).TrimStart("."c)
        Dim stem = Path.GetFileNameWithoutExtension(cleanName)
        If String.IsNullOrWhiteSpace(stem) Then stem = "New file"
        If String.IsNullOrWhiteSpace(ext) Then ext = "txt"
        Return ProgramFunctions.FreeOutputFile(folder, stem, ext, Nothing, "")
    End Function

    ' Atomically creates a new empty text file in folder without ever overwriting an existing file.
    ' If the requested name already exists, picks the next free numeric-suffix name.
    Public Function CreateNewTextFile(folder As String, requestedName As String, ByRef problemKey As String) As String
        problemKey = Nothing
        If String.IsNullOrWhiteSpace(folder) OrElse Not Directory.Exists(folder) Then
            problemKey = "vroute.newText.noFolder"
            Return Nothing
        End If
        Dim trimmed = If(requestedName, "").Trim()
        If Not IsValidFileName(trimmed) Then
            problemKey = "vroute.newText.badName"
            Return Nothing
        End If
        Dim stem = Path.GetFileNameWithoutExtension(trimmed)
        Dim ext = Path.GetExtension(trimmed).TrimStart("."c)
        If String.IsNullOrWhiteSpace(stem) Then
            problemKey = "vroute.newText.badName"
            Return Nothing
        End If

        For attempt = 1 To 50
            Dim candidate = If(attempt = 1 AndAlso Not File.Exists(Path.Combine(folder, trimmed)) AndAlso Not Directory.Exists(Path.Combine(folder, trimmed)),
                               Path.Combine(folder, trimmed),
                               If(String.IsNullOrEmpty(ext),
                                  NextFreeNoExtPath(folder, stem),
                                  ProgramFunctions.FreeOutputFile(folder, stem, ext, Nothing, "")))
            Try
                Using fs As New FileStream(candidate, FileMode.CreateNew, FileAccess.Write, FileShare.ReadWrite Or FileShare.Delete)
                    ' Created empty file without overwriting any existing entry.
                End Using
                Return candidate
            Catch ex As IOException
                If File.Exists(candidate) OrElse Directory.Exists(candidate) Then Continue For
                problemKey = "vroute.newText.createFailed"
                Return Nothing
            Catch
                problemKey = "vroute.newText.createFailed"
                Return Nothing
            End Try
        Next
        problemKey = "vroute.newText.createFailed"
        Return Nothing
    End Function

    Public Function IsValidFileName(name As String) As Boolean
        If String.IsNullOrWhiteSpace(name) Then Return False
        Dim trimmed = name.Trim()
        If trimmed = "." OrElse trimmed = ".." Then Return False
        If trimmed.IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 Then Return False
        If trimmed.Contains("\"c) OrElse trimmed.Contains("/"c) Then Return False
        Return True
    End Function

    Private Function NextFreeNoExtPath(folder As String, stem As String) As String
        Dim candidate = Path.Combine(folder, stem)
        Dim n = 2
        While File.Exists(candidate) OrElse Directory.Exists(candidate)
            candidate = Path.Combine(folder, stem & " (" & n.ToString(CultureInfo.InvariantCulture) & ")")
            n += 1
        End While
        Return candidate
    End Function

    Private Function ResolveWorkingDir(targetPath As String, explicitWorkingDir As String) As String
        If Not String.IsNullOrEmpty(explicitWorkingDir) Then Return explicitWorkingDir
        If String.IsNullOrEmpty(targetPath) Then Return ""
        Try
            Return If(Path.GetDirectoryName(targetPath), "")
        Catch
            Return ""
        End Try
    End Function

    Private Function FirstNonEmpty(ParamArray values As String()) As String
        If values Is Nothing Then Return ""
        For Each v In values
            If Not String.IsNullOrWhiteSpace(v) Then Return v.Trim()
        Next
        Return ""
    End Function

End Module
