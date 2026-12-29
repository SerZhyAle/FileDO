Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports Microsoft.Win32
Imports Sza.FileEngineKit

' The finder of the owner's programs (FILEDO-0405, SIBLING-INVOCATION in FILEDO-0567). When Commander starts it
' quietly looks for FMS_Win, Share Manager, CyrFlip, doc2html, OneClickRunner, StreamsPlayer and IP Manager. One
' program may sit on this PC several times (the PATH, winget, a setup, the Store); the finder keeps up to four
' copies per program and uses the first one by this order, rule 2 of SIBLING-INVOCATION first:
'
'   1 the copy the owner pinned   2 the per-user install record   3 the installer's open command
'   4 a running copy   5 the PATH   6 App Paths   7 the Store package   8 the uninstall entries
'   9 the suite's and Scoop's folders
'
' A record whose file is gone is stale and skipped; only an absolute path is ever started. Where several copies
' can be called and the program has a function that needs a listed verb, each is asked and the one with the
' highest answering cliVersion wins, unless one is pinned. A Store copy without an execution alias cannot be
' called by other programs: it is listed, never used.
' Each copy in use is asked "commands --json" hidden, with a time limit; only a process Commander
' started itself is ever closed (an old copy that opens its window instead of answering). The answer
' is kept per exe path and file time in the PC part of the settings, so the next start asks nobody.
' A function item shows only when the copy in use lists its verb; a program that is not found shows
' nothing anywhere. Commander never changes another program's settings.

' Where a program action may appear in the right-click selection menu (FILEDO-0434, FILEDO-0435).
Public Enum ProgramMenuScope
    None = 0
    Selection = 1
    FolderOrEmpty = 2
    MediaOrFolder = 3
End Enum

' One function of an installed program in Commander's built-in table (FILEDO-0434).
Public NotInheritable Class ProgramFunctionSpec
    Public Property ActionId As String = ""
    Public Property ProgramKey As String = ""
    Public Property RequiredVerbs As String() = Array.Empty(Of String)()
    Public Property Target As ActionTarget = ActionTarget.File
    Public Property FileKinds As String()
    Public Property MinItems As Integer
    Public Property MaxItems As Integer
    Public Property CanRunAsJob As Boolean
    Public Property MenuScope As ProgramMenuScope = ProgramMenuScope.None
    Public Property TwinKey As String = ""
    Public Property PrimaryVerb As String = ""

    Public Function EffectiveVerb() As String
        If Not String.IsNullOrWhiteSpace(PrimaryVerb) Then Return PrimaryVerb.Trim()
        If RequiredVerbs IsNot Nothing AndAlso RequiredVerbs.Length > 0 Then Return If(RequiredVerbs(0), "").Trim()
        Return ""
    End Function
End Class

' One of the owner's programs and what Commander knows about it.
Public NotInheritable Class KnownProgram
    Public Property Key As String
    Public Property Name As String
    ' The exe file names, the first one is called.
    Public Property ExeNames As String()
    ' Uninstall entries match by subkey prefix (winget id, setup AppId) or DisplayName prefix.
    Public Property UninstallPrefixes As String()
    Public Property DisplayNamePrefixes As String()
    ' The frozen install identity names the per-user install record is keyed by
    ' (HKCU\Software\SZA\Programs\<ProductId>, SIBLING-INVOCATION rule 1): the winget id where there is one.
    Public Property ProductIds As String() = Array.Empty(Of String)()
    ' Store package name (the part of the family name before "_").
    Public Property PackageNames As String()
    ' Scoop app name / suite receipt key.
    Public Property FolderKeys As String()
    ' Hand-off action id -> the first verb its copy must list; "" = the program itself, no verb needed.
    Public Property Functions As Dictionary(Of String, String)
    ' Full selection, job and twin metadata of each declared function (FILEDO-0434).
    Public Property FunctionSpecs As List(Of ProgramFunctionSpec) = New List(Of ProgramFunctionSpec)()
    ' True for programs discovered solely from HKCU\Software\SZA\Programs\* (APP-COMMANDS 0.9 / SIBLING-INVOCATION).
    Public Property IsDiscovered As Boolean

    Public Function FindFunction(actionId As String) As ProgramFunctionSpec
        Return FunctionSpecs.FirstOrDefault(Function(s) String.Equals(s.ActionId, actionId, StringComparison.Ordinal))
    End Function

    Public Function HasVerbFunctions() As Boolean
        If FunctionSpecs IsNot Nothing AndAlso FunctionSpecs.Any(Function(s) s.RequiredVerbs IsNot Nothing AndAlso s.RequiredVerbs.Any(Function(v) v.Length > 0)) Then
            Return True
        End If
        Return Functions IsNot Nothing AndAlso Functions.Values.Any(Function(v) v.Length > 0)
    End Function
End Class

' Where a copy was found.
Public Enum CopySource
    Pinned = 1
    Running = 2
    PathDir = 3
    AppPaths = 4
    Store = 5
    Uninstall = 6
    Folder = 7
    ' The per-user install record and the installer's open command (SIBLING-INVOCATION rule 2). The numbers
    ' only name the source; the order of the list is the order CopiesOf adds them in.
    Record = 8
    Applications = 9
End Enum

Public NotInheritable Class ProgramCopy
    Public Property Path As String
    Public Property Source As CopySource
    ' False for a Store copy other programs cannot call.
    Public Property Callable As Boolean = True
    Public Property Version As String = ""
    Public Property Running As Boolean
End Class

Public NotInheritable Class RegisteredProgramRecord
    Public Property ProductId As String = ""
    Public Property Exe As String = ""
    Public Property Channel As String = ""
    Public Property Version As String = ""
    Public Property ManifestVersion As String = ""
End Class

' The answer of one copy to "commands --json" (or "commands --lang <tag> --json").
Public NotInheritable Class ProbeResult
    Public Property Answered As Boolean
    Public Property TimedOut As Boolean
    Public Property Verbs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public Property CommandSet As String = ""
    Public Property ProductName As String = ""
    Public Property Language As String = ""
    Public Property RootExe As String = ""
    Public Property VerbExes As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Public Property VerbRisks As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Public Property JsonVerbs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public Property ResultVerbs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public Property ForwardNeverVerbs As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public Property ShowPages As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    Public Property DeclaredActions As New List(Of DeclaredFileAction)()
End Class

' One program after the search: its copies, the one in use and the functions it offers.
Public NotInheritable Class FoundProgram
    Public Property Program As KnownProgram
    Public Property Copies As New List(Of ProgramCopy)()
    Public Property InUse As ProgramCopy
    Public Property Probe As ProbeResult = New ProbeResult()

    Public ReadOnly Property Installed As Boolean
        Get
            Return InUse IsNot Nothing
        End Get
    End Property

    ' Resolves the executable to invoke for one verb: the main InUse copy unless the manifest names a companion
    ' console entry (such as StreamsPlayerCli.exe), which must exist beside InUse.Path.
    Public Function ExeForVerb(verb As String) As String
        If InUse Is Nothing OrElse String.IsNullOrWhiteSpace(InUse.Path) OrElse Not File.Exists(InUse.Path) Then Return Nothing
        If String.IsNullOrWhiteSpace(verb) Then Return InUse.Path
        Dim cmdExe As String = Nothing
        If Not Probe.VerbExes.TryGetValue(verb, cmdExe) OrElse String.IsNullOrWhiteSpace(cmdExe) Then Return InUse.Path
        Dim fileName = IO.Path.GetFileName(cmdExe.Trim())
        If String.Equals(fileName, IO.Path.GetFileName(InUse.Path), StringComparison.OrdinalIgnoreCase) Then Return InUse.Path
        Dim dir = IO.Path.GetDirectoryName(InUse.Path)
        If String.IsNullOrEmpty(dir) Then Return Nothing
        Dim companion = IO.Path.Combine(dir, fileName)
        Return If(File.Exists(companion), companion, Nothing)
    End Function

    ' Whether an action is offered by the copy in use: the copy exists, lists every required verb, and any
    ' manifest-specified companion executable for those verbs is present on disk.
    Public Function Offers(actionId As String) As Boolean
        If InUse Is Nothing OrElse String.IsNullOrWhiteSpace(InUse.Path) OrElse Not File.Exists(InUse.Path) Then Return False
        Dim spec = Program?.FindFunction(actionId)
        If spec IsNot Nothing Then
            If spec.RequiredVerbs Is Nothing OrElse spec.RequiredVerbs.Length = 0 Then Return True
            Return spec.RequiredVerbs.All(Function(v) v.Length = 0 OrElse (Probe.Verbs.Contains(v) AndAlso ExeForVerb(v) IsNot Nothing))
        End If
        Dim verb As String = Nothing
        If Program?.Functions Is Nothing OrElse Not Program.Functions.TryGetValue(actionId, verb) Then Return False
        Return verb.Length = 0 OrElse (Probe.Verbs.Contains(verb) AndAlso ExeForVerb(verb) IsNot Nothing)
    End Function

    ' Returns the valid, callable self-declared APP-COMMANDS 0.9 section 13 fileAction matching `verb`, or Nothing.
    Public Function DeclaredActionForVerb(verb As String) As DeclaredFileAction
        If InUse Is Nothing OrElse String.IsNullOrWhiteSpace(verb) OrElse Probe?.DeclaredActions Is Nothing Then Return Nothing
        Dim clean = verb.Trim()
        For Each d In Probe.DeclaredActions
            If d Is Nothing OrElse String.IsNullOrWhiteSpace(d.Verb) Then Continue For
            If String.Equals(d.Verb.Trim(), clean, StringComparison.OrdinalIgnoreCase) AndAlso
               Not String.IsNullOrEmpty(ExeForVerb(d.Verb)) Then
                Return d
            End If
        Next
        Return Nothing
    End Function

    ' Returns the valid self-declared fileAction that retires a built-in M3 actionId for this program, or Nothing.
    ' Launch-only M3 entries (no required verb) are never retired; malformed fileAction entries are never parsed
    ' into Probe.DeclaredActions so M3 fallback stays active automatically.
    Public Function RetiredByDeclaredAction(actionId As String) As DeclaredFileAction
        If InUse Is Nothing OrElse String.IsNullOrWhiteSpace(actionId) OrElse Program Is Nothing Then Return Nothing
        Dim spec = Program.FindFunction(actionId)
        Dim verb = ""
        If spec IsNot Nothing Then
            verb = spec.EffectiveVerb()
        ElseIf Program.Functions IsNot Nothing Then
            Dim raw As String = Nothing
            If Program.Functions.TryGetValue(actionId, raw) Then verb = If(raw, "").Trim()
        End If
        If verb.Length = 0 Then Return Nothing
        Return DeclaredActionForVerb(verb)
    End Function

    Public Function IsRetiredByDeclaredAction(actionId As String) As Boolean
        Return RetiredByDeclaredAction(actionId) IsNot Nothing
    End Function

    ' Resolves the twin key (e.g. picture.sheet, picture.compare) for a declared action using this program's
    ' built-in FunctionSpecs so programs.twin.<twinKey> deduplicates across M3 and self-declared actions without
    ' suppressing unrelated third-party discovered programs.
    Public Function TwinKeyForDeclaredAction(declared As DeclaredFileAction) As String
        If declared Is Nothing OrElse String.IsNullOrWhiteSpace(declared.Verb) OrElse Program?.FunctionSpecs Is Nothing Then Return ""
        Dim clean = declared.Verb.Trim()
        For Each spec In Program.FunctionSpecs
            If spec IsNot Nothing AndAlso spec.TwinKey.Length > 0 AndAlso
               String.Equals(spec.EffectiveVerb(), clean, StringComparison.OrdinalIgnoreCase) Then
                Return spec.TwinKey
            End If
        Next
        Return ""
    End Function
End Class

' What the finder reads from this PC; the self-test hands in fake sources.
Public Class FinderSources
    Public Const DefaultProgramsRegistryPath As String = WindowsSiblingRecordStore.RecordRoot
    Public Property ProgramsRegistryPath As String = DefaultProgramsRegistryPath
    Public Property Pinned As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
    Public Overridable Function RunningPaths(exeName As String) As IEnumerable(Of String)
        Dim found As New List(Of String)()
        For Each p In Process.GetProcessesByName(IO.Path.GetFileNameWithoutExtension(exeName))
            Try
                Dim file = p.MainModule?.FileName
                If Not String.IsNullOrEmpty(file) Then found.Add(file)
            Catch
                ' Another user's or an elevated process: not readable, not ours to call.
            Finally
                p.Dispose()
            End Try
        Next
        Return found
    End Function
    Public Overridable Function PathDirs() As IEnumerable(Of String)
        Return If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c).Select(Function(d) d.Trim().Trim(""""c)).Where(Function(d) d.Length > 0)
    End Function
    Public Overridable Function AppPath(exeName As String) As String
        For Each hive In {Registry.CurrentUser, Registry.LocalMachine}
            Try
                Using k = hive.OpenSubKey("Software\Microsoft\Windows\CurrentVersion\App Paths\" & exeName)
                    Dim v = TryCast(k?.GetValue(""), String)
                    If Not String.IsNullOrEmpty(v) Then Return Environment.ExpandEnvironmentVariables(v.Trim().Trim(""""c))
                End Using
            Catch
            End Try
        Next
        Return Nothing
    End Function
    ' The Exe value of the per-user install record of one product (HKCU only: rule 1 says per-user), or Nothing.
    ' Read only; whether the file is still there is the finder's question, not this one's.
    Public Overridable Function InstallRecordExe(productId As String) As String
        If String.IsNullOrWhiteSpace(productId) Then Return Nothing
        Try
            Dim rec = New WindowsSiblingRecordStore(ProgramsRegistryPath).Read(productId.Trim())
            Return If(rec Is Nothing OrElse String.IsNullOrEmpty(rec.Exe), Nothing, rec.Exe)
        Catch
            Return Nothing
        End Try
    End Function
    ' Read-only enumeration of all valid per-user install records under HKCU\Software\SZA\Programs\*
    ' (SIBLING-INVOCATION rules 1, 2, 7). Skips empty, relative, stale missing, and .carried paths.
    Public Overridable Function RegisteredProgramRecords() As IEnumerable(Of RegisteredProgramRecord)
        Dim found As New List(Of RegisteredProgramRecord)()
        Try
            For Each rec In New WindowsSiblingRecordStore(ProgramsRegistryPath).ReadAll()
                If rec Is Nothing OrElse String.IsNullOrWhiteSpace(rec.ProductId) OrElse String.IsNullOrWhiteSpace(rec.Exe) Then Continue For
                Dim exePath = rec.Exe.Trim().Trim(""""c)
                If Not IO.Path.IsPathFullyQualified(exePath) Then Continue For
                Dim fullExe As String
                Try
                    fullExe = IO.Path.GetFullPath(exePath)
                Catch
                    Continue For
                End Try
                If Not File.Exists(fullExe) OrElse ProgramFinder.IsCarried(fullExe) Then Continue For
                found.Add(New RegisteredProgramRecord With {
                    .ProductId = rec.ProductId.Trim(),
                    .Exe = fullExe,
                    .Channel = If(rec.Channel, "").Trim(),
                    .Version = If(rec.Version, "").Trim(),
                    .ManifestVersion = If(rec.ManifestVersion, "").Trim()
                })
            Next
        Catch
        End Try
        Return found
    End Function
    ' The exe in the installer's Applications\<exe>\shell\open\command entry (user and machine merged), or Nothing.
    Public Overridable Function ApplicationsOpen(exeName As String) As String
        Try
            Using k = Registry.ClassesRoot.OpenSubKey("Applications\" & exeName & "\shell\open\command")
                Return ProgramFinder.ExeOfCommand(TryCast(k?.GetValue(""), String))
            End Using
        Catch
            Return Nothing
        End Try
    End Function
    ' Store copies: (exe inside the package, execution alias or Nothing).
    Public Overridable Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
        Dim found As New List(Of Tuple(Of String, String))()
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages")
                If k Is Nothing Then Return found
                For Each full In k.GetSubKeyNames()
                    If Not full.StartsWith(packageName & "_", StringComparison.OrdinalIgnoreCase) Then Continue For
                    Using pk = k.OpenSubKey(full)
                        Dim root = TryCast(pk?.GetValue("PackageRootFolder"), String)
                        If String.IsNullOrEmpty(root) Then Continue For
                        Dim exe = IO.Path.Combine(root, exeName)
                        Dim aliasPath As String = IO.Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Microsoft", "WindowsApps", exeName)
                        found.Add(Tuple.Create(exe, If(File.Exists(aliasPath) AndAlso AliasBelongs(aliasPath, packageName), aliasPath, CStr(Nothing))))
                    End Using
                Next
            End Using
        Catch
        End Try
        Return found
    End Function
    ' An execution alias of the same name may belong to another package: its folder twin tells.
    Private Shared Function AliasBelongs(aliasPath As String, packageName As String) As Boolean
        Dim apps = IO.Path.GetDirectoryName(aliasPath)
        Try
            Return Directory.EnumerateDirectories(apps, packageName & "_*").Any(Function(d) File.Exists(IO.Path.Combine(d, IO.Path.GetFileName(aliasPath))))
        Catch
            Return False
        End Try
    End Function
    ' Uninstall entries: (subkey, DisplayName, InstallLocation, DisplayIcon).
    Public Overridable Function UninstallEntries() As IEnumerable(Of String())
        Dim found As New List(Of String())()
        Dim roots = {Tuple.Create(RegistryHive.CurrentUser, RegistryView.Default),
                     Tuple.Create(RegistryHive.LocalMachine, RegistryView.Registry64),
                     Tuple.Create(RegistryHive.LocalMachine, RegistryView.Registry32)}
        For Each r In roots
            Try
                Using hive = RegistryKey.OpenBaseKey(r.Item1, r.Item2)
                    Using k = hive.OpenSubKey("Software\Microsoft\Windows\CurrentVersion\Uninstall")
                        If k Is Nothing Then Continue For
                        For Each name In k.GetSubKeyNames()
                            Using sk = k.OpenSubKey(name)
                                If sk Is Nothing Then Continue For
                                found.Add({name, If(TryCast(sk.GetValue("DisplayName"), String), ""),
                                           If(TryCast(sk.GetValue("InstallLocation"), String), ""),
                                           If(TryCast(sk.GetValue("DisplayIcon"), String), "")})
                            End Using
                        Next
                    End Using
                End Using
            Catch
            End Try
        Next
        Return found
    End Function
    ' The suite's offline receipt folder and Scoop's current folder of a program.
    Public Overridable Function ExtraFolders(folderKey As String) As IEnumerable(Of String)
        Dim local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)
        Dim home = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile)
        Return {IO.Path.Combine(local, "SzaWindowsSuite", "OfflineApps", folderKey),
                IO.Path.Combine(home, "scoop", "apps", folderKey, "current")}
    End Function
End Class

Public NotInheritable Class ProgramFinder
    Public Const MaxCopies As Integer = 4
    Public Const DefaultProbeMs As Integer = 3000

    ' Pictures and videos open in FMS_Win; picture commands accept PictureKinds; documents and books open in doc2html;
    ' broadcast resources open in StreamsPlayer.
    Public Shared ReadOnly MediaKinds As String() = {
        "jpg", "jpeg", "png", "gif", "bmp", "webp", "tif", "tiff", "heic", "heif", "avif", "ico", "jfif",
        "mp4", "mkv", "avi", "mov", "wmv", "webm", "m4v", "mpg", "mpeg", "3gp", "ts", "flv"}
    Public Shared ReadOnly AudioKinds As String() = {
        "mp3", "flac", "wav", "ogg", "m4a", "aac", "wma", "opus"}
    Public Shared ReadOnly BroadcastTargetKinds As String() = MediaKinds.Concat(AudioKinds).ToArray()
    Public Shared ReadOnly PictureKinds As String() = {
        "png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff",
        "avif", "heic", "heif", "jxl", "qoi", "tga", "pbm", "pgm", "ppm", "pnm"}
    Public Shared ReadOnly PictureWriteFormats As String() = {"jpg", "png", "webp", "bmp", "tiff"}
    Public Shared ReadOnly BroadcastKinds As String() = {"spres"}
    Public Shared ReadOnly DocumentKinds As String() = {
        "epub", "pdf", "txt", "md", "fb2", "rtf", "html", "htm", "mobi", "azw3", "cbz", "cbr", "cb7", "cbt", "docx", "odt"}
    Public Shared ReadOnly SecretKinds As String() = {"fd-sec"}

    Public Const TwinSheet As String = "picture.sheet"
    Public Const TwinCompare As String = "picture.compare"
    Public Const TwinSettingPrefix As String = "programs.twin."
    Public Const ShowSettingPrefix As String = "programs.show."

    ' The built-in table of known functions (assumed in FILEDO-0381 until a shared rule lets programs
    ' declare them, PROPOSAL-2026-12-17-file-action-declaration).
    Private Shared Function Spec(programKey As String, actionId As String, verbs As String(), target As ActionTarget,
                                 Optional kinds As String() = Nothing, Optional minItems As Integer = 0, Optional maxItems As Integer = 0,
                                 Optional isJob As Boolean = False, Optional menuScope As ProgramMenuScope = ProgramMenuScope.None,
                                 Optional twinKey As String = "", Optional primaryVerb As String = "") As ProgramFunctionSpec
        Return New ProgramFunctionSpec With {
            .ProgramKey = programKey, .ActionId = actionId, .RequiredVerbs = If(verbs, Array.Empty(Of String)()),
            .Target = target, .FileKinds = kinds, .MinItems = minItems, .MaxItems = maxItems,
            .CanRunAsJob = isJob, .MenuScope = menuScope, .TwinKey = If(twinKey, ""), .PrimaryVerb = If(primaryVerb, "")}
    End Function

    Private Shared Function WithSpecs(program As KnownProgram, ParamArray specs As ProgramFunctionSpec()) As KnownProgram
        program.FunctionSpecs = specs.ToList()
        Dim d As New Dictionary(Of String, String)(StringComparer.Ordinal)
        For Each s In specs
            d(s.ActionId) = If(s.RequiredVerbs IsNot Nothing AndAlso s.RequiredVerbs.Length > 0, s.RequiredVerbs(0), "")
        Next
        program.Functions = d
        Return program
    End Function

    Public Shared Function AllFunctionSpecs() As List(Of ProgramFunctionSpec)
        Return Known().SelectMany(Function(k) k.FunctionSpecs).ToList()
    End Function

    Public Shared Function Known() As List(Of KnownProgram)
        Return New List(Of KnownProgram) From {
            WithSpecs(New KnownProgram With {.Key = "fms", .Name = "Fast Media Sorter & Sharing", .ProductIds = {"SerZhyAle.FastMediaSorter"}, .ExeNames = {"FastMediaSorter_LITE.exe"},
                .UninstallPrefixes = {"{7371E7F1-B8A8-4786-8173-5F5B2B6E6AC9}", "SerZhyAle.FastMediaSorter_", "SerZhyAle.FastMediaSorter__"},
                .DisplayNamePrefixes = {"FastMediaSorter LITE"}, .PackageNames = {"SZA.FastMediaSorterLITE"}, .FolderKeys = {"fms", "fastmediasorter"}},
                Spec("fms", "prog.fms.open", {"open"}, ActionTarget.File, MediaKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("fms", "prog.fms.folder", {"open"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty),
                Spec("fms", "prog.fms.slideshow", {"open", "slideshow start"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty, primaryVerb:="slideshow start"),
                Spec("fms", "prog.fms.resize", {"picture resize"}, ActionTarget.File, PictureKinds, minItems:=1, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("fms", "prog.fms.sheet", {"picture sheet"}, ActionTarget.File, PictureKinds, minItems:=2, isJob:=True, menuScope:=ProgramMenuScope.Selection, twinKey:=TwinSheet),
                Spec("fms", "prog.fms.compare", {"picture compare"}, ActionTarget.File, PictureKinds, minItems:=2, maxItems:=2, menuScope:=ProgramMenuScope.Selection, twinKey:=TwinCompare),
                Spec("fms", "prog.fms.info", {"picture info"}, ActionTarget.File, PictureKinds, minItems:=1, menuScope:=ProgramMenuScope.Selection)),
            WithSpecs(New KnownProgram With {.Key = "sharemanager", .Name = "Share Manager", .ProductIds = {"SerZhyAle.FastMediaSorter.ShareManager"}, .ExeNames = {"FastMediaSorterCompanion.exe"},
                .UninstallPrefixes = {"{7371E7F1-B8A8-4786-8173-5F5B2B6E6AC9}", "{A9F3C61B-4D2E-4F58-9C7A-1E6B0D3F82A4}"},
                .DisplayNamePrefixes = {"FastMediaSorter LITE"}, .PackageNames = {"SZA.FastMediaSorterLITE"}, .FolderKeys = {"fms"}},
                Spec("sharemanager", "prog.sharemanager.open", {}, ActionTarget.Panel),
                Spec("sharemanager", "prog.sharemanager.send", {"file send", "exchange devices"}, ActionTarget.File, Nothing, minItems:=1, maxItems:=100, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("sharemanager", "prog.sharemanager.shareFolder", {"share add"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty),
                Spec("sharemanager", "prog.sharemanager.nightlyBackup", {"schedule add"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty),
                Spec("sharemanager", "prog.sharemanager.broadcast", {"broadcast open"}, ActionTarget.Panel, BroadcastTargetKinds, menuScope:=ProgramMenuScope.MediaOrFolder),
                Spec("sharemanager", "prog.schedule.new", {"schedule open"}, ActionTarget.Panel),
                Spec("sharemanager", "prog.schedule.monitor", {"schedule open"}, ActionTarget.Panel)),
            WithSpecs(New KnownProgram With {.Key = "cyrflip", .Name = "CyrFlip", .ProductIds = {"SerZhyAle.CyrFlip"}, .ExeNames = {"CyrFlip.exe"},
                .UninstallPrefixes = {"SerZhyAle.CyrFlip_", "SerZhyAle.CyrFlip__"}, .DisplayNamePrefixes = {"CyrFlip"},
                .PackageNames = {"SZA.CyrFlip", "SerZhyAle.CyrFlip"}, .FolderKeys = {"cyrflip"}},
                Spec("cyrflip", "prog.cyrflip.open", {}, ActionTarget.Panel),
                Spec("cyrflip", "prog.cyrflip.fixLayout", {"text convert"}, ActionTarget.Items, minItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.flipCase", {"text flip-case"}, ActionTarget.Items, minItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.screenshot", {"screenshot full"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty),
                Spec("cyrflip", "prog.cyrflip.record", {"record start", "record stop"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty),
                Spec("cyrflip", "prog.cyrflip.sheet", {"picture sheet"}, ActionTarget.File, PictureKinds, minItems:=2, maxItems:=64, isJob:=True, menuScope:=ProgramMenuScope.Selection, twinKey:=TwinSheet),
                Spec("cyrflip", "prog.cyrflip.compare", {"picture compare"}, ActionTarget.File, PictureKinds, minItems:=2, maxItems:=2, menuScope:=ProgramMenuScope.Selection, twinKey:=TwinCompare),
                Spec("cyrflip", "prog.cyrflip.shrink", {"picture shrink"}, ActionTarget.File, PictureKinds, minItems:=1, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.crop", {"picture crop"}, ActionTarget.File, PictureKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.findText", {"picture find-text"}, ActionTarget.File, PictureKinds, minItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.sendFile", {"clipboard send"}, ActionTarget.File, Nothing, minItems:=1, maxItems:=1, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("cyrflip", "prog.cyrflip.keepAwake", {"keepawake set"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.None),
                Spec("cyrflip", "prog.cyrflip.history", {"clipboard-history show"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.None),
                Spec("cyrflip", "prog.cyrflip.notes", {"note show"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.None),
                Spec("cyrflip", "prog.cyrflip.symbols", {"symbols show"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.None),
                Spec("cyrflip", "prog.cyrflip.startup", {"startup show"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.None)),
            WithSpecs(New KnownProgram With {.Key = "doc2html", .Name = "doc2html", .ProductIds = {"SerZhyAle.DocHtmlTranslate"}, .ExeNames = {"doc-html-translate.exe"},
                .UninstallPrefixes = {"{E8B4F1C7-", "SerZhyAle.DocHtmlTranslate_", "SerZhyAle.DocHtmlTranslate__"},
                .DisplayNamePrefixes = {"doc-html-translate"}, .PackageNames = {"SZA.Doc-HTML-Translate", "SerZhyAle.DocHtmlTranslate"},
                .FolderKeys = {"epub2html", "doc-html-translate"}},
                Spec("doc2html", "prog.doc2html.open", {}, ActionTarget.File, DocumentKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("doc2html", "prog.doc2html.convert", {"convert"}, ActionTarget.File, DocumentKinds, minItems:=1, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("doc2html", "prog.doc2html.translate", {"convert"}, ActionTarget.File, DocumentKinds, minItems:=1, isJob:=True, menuScope:=ProgramMenuScope.Selection),
                Spec("doc2html", "prog.doc2html.status", {"output status"}, ActionTarget.File, DocumentKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("doc2html", "prog.doc2html.viewer", {"convert"}, ActionTarget.File, DocumentKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("doc2html", "prog.doc2html.secret", {"convert"}, ActionTarget.File, SecretKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection)),
            WithSpecs(New KnownProgram With {.Key = "oneclickrunner", .Name = "OneClickRunner", .ProductIds = {"SerZhyAle.OneClickRunner"}, .ExeNames = {"OneClickRunner.exe"},
                .UninstallPrefixes = {"SerZhyAle.OneClickRunner_"}, .DisplayNamePrefixes = {"OneClickRunner"},
                .PackageNames = {}, .FolderKeys = {"oneclickrunner"}}),
            WithSpecs(New KnownProgram With {.Key = "streams", .Name = "StreamsPlayer", .ProductIds = {"SerZhyAle.StreamsPlayer"}, .ExeNames = {"StreamsPlayer.exe", "StreamsPlayerCli.exe"},
                .UninstallPrefixes = {"{15F4F08C-E78B-41B7-9039-6A3332D7D080}", "SerZhyAle.StreamsPlayer_"},
                .DisplayNamePrefixes = {"StreamsPlayer", "Streams Player"}, .PackageNames = {"SZA.StreamsPlayer"}, .FolderKeys = {"streams"}},
                Spec("streams", "prog.streams.play", {"play"}, ActionTarget.File, BroadcastKinds, minItems:=1, maxItems:=1, menuScope:=ProgramMenuScope.Selection),
                Spec("streams", "prog.streams.record", {"record start"}, ActionTarget.Panel, menuScope:=ProgramMenuScope.FolderOrEmpty)),
            WithSpecs(New KnownProgram With {.Key = "ipmanager", .Name = "IP Manager", .ProductIds = {"SerZhyAle.InternalIPManager"}, .ExeNames = {"internal_IP_manager.exe"},
                .UninstallPrefixes = {"SerZhyAle.InternalIPManager_", "SerZhyAle.InternalIPManager__"},
                .DisplayNamePrefixes = {"IP Manager", "internal_IP_manager"}, .PackageNames = {}, .FolderKeys = {"internalip"}},
                Spec("ipmanager", "prog.ipmanager.open", {}, ActionTarget.Panel))
        }
    End Function

    Public ReadOnly Property Sources As FinderSources
    ' exe path -> answer; the self-test replaces it, the default runs the copy.
    Public Property Prober As Func(Of String, ProbeResult)
    Public Property ProbeMs As Integer = DefaultProbeMs
    ' Optional language tag passed as "commands --lang <tag> --json" (with fallback to "commands --json").
    Public Property Language As String = ""
    ' The answers kept from earlier starts: "<path>|<file time>[|<lang>]" -> answer.
    Public Property Cache As Dictionary(Of String, ProbeResult) = New Dictionary(Of String, ProbeResult)(StringComparer.OrdinalIgnoreCase)

    Public Sub New(sources As FinderSources)
        Me.Sources = sources
        Prober = Function(p) Probe(p, ProbeMs, Language)
    End Sub

    ' A carried copy (SIBLING-INVOCATION rule 7): <name>.carried beside the exe or its resolved target marks a private copy.
    Public Shared Function IsCarried(exePath As String) As Boolean
        Return SiblingRecordWriter.IsCarried(exePath)
    End Function

    Public Function FindAll(Optional programs As IEnumerable(Of KnownProgram) = Nothing) As List(Of FoundProgram)
        Dim entries As List(Of String()) = Nothing
        Dim result As New List(Of FoundProgram)()
        Dim includeDiscovered = (programs Is Nothing)
        Dim knownProductIds As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim knownInUsePaths As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each program In If(programs, Known())
            If program.ProductIds IsNot Nothing Then
                For Each pid In program.ProductIds
                    If Not String.IsNullOrWhiteSpace(pid) Then knownProductIds.Add(pid.Trim())
                Next
            End If
            If entries Is Nothing Then entries = Safe(Function() Sources.UninstallEntries().ToList(), New List(Of String())())
            Dim found = SearchProgram(program, entries, probeCopies:=program.HasVerbFunctions())
            If found.InUse IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(found.InUse.Path) Then
                knownInUsePaths.Add(SafeFull(found.InUse.Path))
            End If
            result.Add(found)
        Next
        If includeDiscovered Then
            Dim discoveredRecords = Safe(Function() Sources.RegisteredProgramRecords().ToList(), New List(Of RegisteredProgramRecord)())
            For Each rec In discoveredRecords
                If rec Is Nothing OrElse String.IsNullOrWhiteSpace(rec.ProductId) OrElse String.IsNullOrWhiteSpace(rec.Exe) Then Continue For
                Dim pid = rec.ProductId.Trim()
                If knownProductIds.Contains(pid) Then Continue For
                Dim exeTrim = rec.Exe.Trim().Trim(""""c)
                If Not Safe(Function() IO.Path.IsPathFullyQualified(exeTrim), False) Then Continue For
                Dim fullExe = SafeFull(exeTrim)
                If Not File.Exists(fullExe) OrElse IsCarried(fullExe) Then Continue For
                If knownInUsePaths.Contains(fullExe) Then Continue For
                knownProductIds.Add(pid)
                knownInUsePaths.Add(fullExe)

                Dim key = "reg." & SanitizeDiscoveredKey(pid)
                Dim exeName = IO.Path.GetFileName(fullExe)
                Dim program As New KnownProgram With {
                    .Key = key,
                    .Name = DefaultDisplayName(pid),
                    .ProductIds = {pid},
                    .ExeNames = {exeName},
                    .UninstallPrefixes = Array.Empty(Of String)(),
                    .DisplayNamePrefixes = Array.Empty(Of String)(),
                    .PackageNames = Array.Empty(Of String)(),
                    .FolderKeys = Array.Empty(Of String)(),
                    .Functions = New Dictionary(Of String, String)(StringComparer.Ordinal),
                    .FunctionSpecs = New List(Of ProgramFunctionSpec)(),
                    .IsDiscovered = True
                }
                Dim found As New FoundProgram With {.Program = program}
                Dim pinned As String = Nothing
                Dim hasPin = Sources.Pinned.TryGetValue(key, pinned) AndAlso Not String.IsNullOrWhiteSpace(pinned)
                If hasPin Then
                    Dim pinTrim = pinned.Trim().Trim(""""c)
                    Dim pinFull = SafeFull(pinTrim)
                    If Safe(Function() IO.Path.IsPathFullyQualified(pinTrim), False) AndAlso File.Exists(pinFull) AndAlso Not IsCarried(pinFull) Then
                        Dim pinCopy As New ProgramCopy With {.Path = pinFull, .Source = CopySource.Pinned, .Callable = True, .Version = VersionOf(pinFull)}
                        found.Copies.Add(pinCopy)
                        found.InUse = pinCopy
                    Else
                        found.InUse = Nothing
                    End If
                Else
                    Dim recVer = If(Not String.IsNullOrWhiteSpace(rec.Version), rec.Version, VersionOf(fullExe))
                    Dim runningSet As New HashSet(Of String)(
                        Safe(Function() Sources.RunningPaths(exeName).ToList(), New List(Of String)()).Select(Function(r) SafeFull(r)),
                        StringComparer.OrdinalIgnoreCase)
                    Dim copy As New ProgramCopy With {
                        .Path = fullExe,
                        .Source = CopySource.Record,
                        .Callable = True,
                        .Version = recVer,
                        .Running = runningSet.Contains(fullExe)
                    }
                    found.Copies.Add(copy)
                    found.InUse = copy
                End If
                If found.InUse IsNot Nothing Then
                    found.Probe = ProbeCached(found.InUse.Path)
                    If Not String.IsNullOrWhiteSpace(found.Probe.ProductName) Then
                        found.Program.Name = found.Probe.ProductName.Trim()
                    End If
                End If
                result.Add(found)
            Next
        End If
        Return result
    End Function

    Private Shared Function SanitizeDiscoveredKey(productId As String) As String
        Dim sb As New StringBuilder(productId.Length)
        For Each ch In productId.Trim().ToLowerInvariant()
            If (ch >= "a"c AndAlso ch <= "z"c) OrElse (ch >= "0"c AndAlso ch <= "9"c) OrElse ch = "."c OrElse ch = "-"c OrElse ch = "_"c Then
                sb.Append(ch)
            Else
                sb.Append("-"c)
            End If
        Next
        Return If(sb.Length > 0, sb.ToString(), "program")
    End Function

    Private Shared Function DefaultDisplayName(productId As String) As String
        Dim clean = If(productId, "").Trim()
        Dim dot = clean.LastIndexOf("."c)
        If dot >= 0 AndAlso dot < clean.Length - 1 Then Return clean.Substring(dot + 1)
        Return clean
    End Function

    ' Dotted numbers compared part by part (1.10 is above 1.4); a missing or non-numeric part counts as 0.
    Public Shared Function CompareCommandSet(a As String, b As String) As Integer
        Dim pa = If(a, "").Trim().Split("."c)
        Dim pb = If(b, "").Trim().Split("."c)
        For i = 0 To Math.Max(pa.Length, pb.Length) - 1
            Dim x As Long = 0
            Dim y As Long = 0
            If i < pa.Length Then Long.TryParse(pa(i), Globalization.NumberStyles.None, Globalization.CultureInfo.InvariantCulture, x)
            If i < pb.Length Then Long.TryParse(pb(i), Globalization.NumberStyles.None, Globalization.CultureInfo.InvariantCulture, y)
            If x <> y Then Return If(x > y, 1, -1)
        Next
        Return 0
    End Function

    ' The exe in front of the arguments of an Applications\<exe>\shell\open\command value, or Nothing.
    Public Shared Function ExeOfCommand(command As String) As String
        Dim exe = FileEnginePaths.ExtractExecutableFromShellCommand(command)
        Return If(exe.Length > 0, exe, Nothing)
    End Function

    ' Every copy of one program in finder order, at most four, no path twice.
    Public Function CopiesOf(program As KnownProgram, entries As IEnumerable(Of String())) As List(Of ProgramCopy)
        Return SearchProgram(program, entries, probeCopies:=False).Copies
    End Function

    ' Runs Sza.FileEngineKit's SiblingFinder.FindAll with Commander's source order, cap, cache, and pin policy.
    Private Function SearchProgram(program As KnownProgram, entries As IEnumerable(Of String()), probeCopies As Boolean) As FoundProgram
        Dim found As New FoundProgram With {.Program = program}
        If program Is Nothing OrElse program.ExeNames Is Nothing OrElse program.ExeNames.Length = 0 Then Return found
        Dim exe = program.ExeNames(0)
        Dim running = Safe(Function() Sources.RunningPaths(exe).ToList(), New List(Of String)())
        Dim beforePath As New List(Of SiblingCandidate)()
        For Each p In running
            beforePath.Add(New SiblingCandidate With {.ExePath = p, .Source = SiblingSourceKind.RunningProcess, .Callable = True})
        Next
        Dim afterPath As New List(Of SiblingCandidate)()
        Dim appPath = Safe(Function() Sources.AppPath(exe), Nothing)
        If Not String.IsNullOrWhiteSpace(appPath) Then
            afterPath.Add(New SiblingCandidate With {.ExePath = appPath, .Source = SiblingSourceKind.AppPaths, .Callable = True})
        End If
        For Each name In program.PackageNames
            For Each s In Safe(Function() Sources.StoreCopies(name, exe).ToList(), New List(Of Tuple(Of String, String))())
                If s.Item2 IsNot Nothing Then
                    afterPath.Add(New SiblingCandidate With {.ExePath = s.Item2, .Source = SiblingSourceKind.StorePackage, .Callable = True})
                Else
                    afterPath.Add(New SiblingCandidate With {.ExePath = s.Item1, .Source = SiblingSourceKind.StorePackage, .Callable = False})
                End If
            Next
        Next
        For Each e In If(entries, Enumerable.Empty(Of String())())
            If e Is Nothing OrElse e.Length < 4 Then Continue For
            Dim byKey = program.UninstallPrefixes.Any(Function(p) e(0).StartsWith(p, StringComparison.OrdinalIgnoreCase))
            Dim byName = program.DisplayNamePrefixes.Any(Function(p) e(1).StartsWith(p, StringComparison.OrdinalIgnoreCase))
            If Not byKey AndAlso Not byName Then Continue For
            If e(2).Length > 0 Then
                afterPath.Add(New SiblingCandidate With {.ExePath = SafeCombine(e(2).Trim().Trim(""""c), exe), .Source = SiblingSourceKind.UninstallEntry, .Callable = True})
            End If
            Dim icon = e(3).Split(","c)(0).Trim().Trim(""""c)
            If icon.Length > 0 AndAlso String.Equals(IO.Path.GetFileName(icon), exe, StringComparison.OrdinalIgnoreCase) Then
                afterPath.Add(New SiblingCandidate With {.ExePath = icon, .Source = SiblingSourceKind.UninstallEntry, .Callable = True})
            End If
        Next
        For Each k In program.FolderKeys
            For Each folder In Safe(Function() Sources.ExtraFolders(k).ToList(), New List(Of String)())
                afterPath.Add(New SiblingCandidate With {.ExePath = SafeCombine(folder, exe), .Source = SiblingSourceKind.ExtraFolder, .Callable = True})
            Next
        Next

        Dim pinned As String = Nothing
        Sources.Pinned.TryGetValue(program.Key, pinned)
        Dim probedResults As New Dictionary(Of String, ProbeResult)(StringComparer.OrdinalIgnoreCase)
        Dim query As New SiblingQuery With {
            .ProductId = If(program.ProductIds IsNot Nothing AndAlso program.ProductIds.Length > 0, program.ProductIds(0), ""),
            .ProductIds = program.ProductIds,
            .ExeName = exe,
            .PinnedPath = If(pinned, ""),
            .BeforePathCandidates = beforePath,
            .AfterPathCandidates = afterPath,
            .MaxCopies = MaxCopies,
            .ProbeCopies = probeCopies,
            .ProbeTimeoutMs = ProbeMs
        }
        If probeCopies Then
            query.ManifestProbe = Function(exePath As String, timeoutMs As Integer) As FileEngineProbeOutput
                                      Dim answer = ProbeCached(exePath)
                                      probedResults(exePath) = answer
                                      If Not answer.Answered Then
                                          Return New FileEngineProbeOutput With {.Started = False, .ExitCode = 1}
                                      End If
                                      Return New FileEngineProbeOutput With {
                                          .Started = True,
                                          .ExitCode = 0,
                                          .StandardOutput = "{""cliVersion"":" & JsonSerializer.Serialize(If(answer.CommandSet, "")) & "}"
                                      }
                                  End Function
        End If

        Dim finder As New SiblingFinder(New FinderSourcesEnvironment(Sources), New FinderSourcesRecordStore(Sources))
        Dim sibResult = finder.FindAll(query)
        Dim runningSet As New HashSet(Of String)(running.Select(Function(r) SafeFull(r)), StringComparer.OrdinalIgnoreCase)
        Dim selectedIndex = -1
        For i = 0 To sibResult.Copies.Count - 1
            Dim sc = sibResult.Copies(i)
            Dim copy As New ProgramCopy With {
                .Path = sc.ExePath,
                .Source = MapSource(sc.Source),
                .Callable = sc.Callable,
                .Version = VersionOf(sc.ExePath),
                .Running = runningSet.Contains(SafeFull(sc.ExePath))
            }
            found.Copies.Add(copy)
            If sibResult.Selected Is sc Then selectedIndex = i
        Next
        ' An explicitly pinned path that no longer exists on disk leaves InUse empty (no silent fallback to
        ' another installed copy on this PC, FILEDO-0434).
        If Not sibResult.StalePin AndAlso selectedIndex >= 0 Then
            found.InUse = found.Copies(selectedIndex)
            If probeCopies Then
                Dim answer As ProbeResult = Nothing
                found.Probe = If(probedResults.TryGetValue(found.InUse.Path, answer), answer, ProbeCached(found.InUse.Path))
            End If
        End If
        Return found
    End Function

    Private Shared Function MapSource(kind As SiblingSourceKind) As CopySource
        Select Case kind
            Case SiblingSourceKind.Pinned : Return CopySource.Pinned
            Case SiblingSourceKind.InstallRecord : Return CopySource.Record
            Case SiblingSourceKind.RegisteredApplication : Return CopySource.Applications
            Case SiblingSourceKind.RunningProcess : Return CopySource.Running
            Case SiblingSourceKind.PathOrWingetLink : Return CopySource.PathDir
            Case SiblingSourceKind.AppPaths : Return CopySource.AppPaths
            Case SiblingSourceKind.StorePackage : Return CopySource.Store
            Case SiblingSourceKind.UninstallEntry : Return CopySource.Uninstall
            Case Else : Return CopySource.Folder
        End Select
    End Function

    Private NotInheritable Class FinderSourcesRecordStore
        Implements ISiblingRecordStore

        Private ReadOnly _sources As FinderSources

        Public Sub New(sources As FinderSources)
            _sources = sources
        End Sub

        Public Function Read(productId As String) As FileEngineInstallRecord Implements ISiblingRecordStore.Read
            Dim exe = Safe(Function() _sources.InstallRecordExe(productId), CStr(Nothing))
            If String.IsNullOrWhiteSpace(exe) Then Return Nothing
            Return New FileEngineInstallRecord With {.ProductId = productId, .Exe = exe}
        End Function

        Public Sub Write(productId As String, record As FileEngineInstallRecord) Implements ISiblingRecordStore.Write
            Throw New NotSupportedException("ProgramFinder is read-only.")
        End Sub
    End Class

    Private NotInheritable Class FinderSourcesEnvironment
        Implements IFileEngineDiscoveryEnvironment

        Private ReadOnly _sources As FinderSources

        Public Sub New(sources As FinderSources)
            _sources = sources
        End Sub

        Public Function GetEnvironmentVariable(name As String) As String Implements IFileEngineDiscoveryEnvironment.GetEnvironmentVariable
            Return Environment.GetEnvironmentVariable(name)
        End Function

        Public Function FileExists(path As String) As Boolean Implements IFileEngineDiscoveryEnvironment.FileExists
            Return File.Exists(path)
        End Function

        Public Function GetLastWriteTimeUtc(path As String) As DateTime Implements IFileEngineDiscoveryEnvironment.GetLastWriteTimeUtc
            Return Safe(Function() File.GetLastWriteTimeUtc(path), DateTime.MinValue)
        End Function

        Public Function ResolveFinalPath(path As String) As String Implements IFileEngineDiscoveryEnvironment.ResolveFinalPath
            Return FileEnginePaths.ResolveFinalFilePath(path)
        End Function

        Public Function ReadInstallRecords() As IReadOnlyList(Of FileEngineInstallRecord) Implements IFileEngineDiscoveryEnvironment.ReadInstallRecords
            Return New List(Of FileEngineInstallRecord)().AsReadOnly()
        End Function

        Public Function ReadRegisteredApplicationCommand(exeName As String) As String Implements IFileEngineDiscoveryEnvironment.ReadRegisteredApplicationCommand
            Dim exe = Safe(Function() _sources.ApplicationsOpen(exeName), CStr(Nothing))
            If String.IsNullOrWhiteSpace(exe) Then Return ""
            Dim trimmed = exe.Trim().Trim(""""c)
            Return If(trimmed.Length > 0, """" & trimmed & """", "")
        End Function

        Public Function GetPathDirectories() As IReadOnlyList(Of String) Implements IFileEngineDiscoveryEnvironment.GetPathDirectories
            Dim dirs As New List(Of String)()
            For Each d In Safe(Function() _sources.PathDirs().ToList(), New List(Of String)())
                If String.IsNullOrWhiteSpace(d) Then Continue For
                dirs.Add(Environment.ExpandEnvironmentVariables(d.Trim().Trim(""""c)))
            Next
            Return dirs.AsReadOnly()
        End Function

        Public Function GetRealApplicationDirectory() As String Implements IFileEngineDiscoveryEnvironment.GetRealApplicationDirectory
            Return ""
        End Function

        Public Function ProbeManifest(exePath As String, timeoutMs As Integer) As FileEngineProbeOutput Implements IFileEngineDiscoveryEnvironment.ProbeManifest
            Return New FileEngineProbeOutput With {.Started = False, .ExitCode = 1}
        End Function
    End Class

    Private Function ProbeCached(path As String) As ProbeResult
        Dim ticks = Safe(Function() File.GetLastWriteTimeUtc(path).Ticks.ToString(Globalization.CultureInfo.InvariantCulture), "0")
        Dim langKey = If(Language, "").Trim().ToLowerInvariant()
        Dim key = path & "|" & ticks & If(langKey.Length > 0, "|" & langKey, "")
        Dim hit As ProbeResult = Nothing
        If Cache.TryGetValue(key, hit) AndAlso hit.Answered Then Return hit
        Dim answer = Safe(Function() Prober(path), New ProbeResult())
        If answer.Answered Then Cache(key) = answer
        Return answer
    End Function

    ' Asks one copy for its functions: no window, a time limit, and on a timeout closes only the
    ' process tree it started itself. When lang is given, tries "commands --lang <tag> --json" first
    ' and falls back cleanly to "commands --json" on a non-timeout failure.
    Public Shared Function Probe(path As String, timeoutMs As Integer, Optional lang As String = Nothing) As ProbeResult
        Dim cleanLang = If(lang, "").Trim()
        If cleanLang.Length > 0 Then
            Dim localized = RunProbeArgs(path, timeoutMs, {"commands", "--lang", cleanLang, "--json"})
            If localized.Answered Then
                localized.Language = cleanLang
                Return localized
            End If
            If localized.TimedOut Then Return localized
        End If
        Dim plain = RunProbeArgs(path, timeoutMs, {"commands", "--json"})
        plain.Language = ""
        Return plain
    End Function

    Private Shared Function RunProbeArgs(path As String, timeoutMs As Integer, args As String()) As ProbeResult
        Dim result As New ProbeResult()
        Dim info As New ProcessStartInfo(path) With {
            .UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True,
            .RedirectStandardError = True, .WindowStyle = ProcessWindowStyle.Hidden,
            .StandardOutputEncoding = Encoding.UTF8,
            .StandardErrorEncoding = Encoding.UTF8,
            .WorkingDirectory = If(IO.Path.GetDirectoryName(path), "")}
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Dim p As Process
        Try
            p = Process.Start(info)
        Catch
            Return result
        End Try
        If p Is Nothing Then Return result
        Using p
            Dim output = p.StandardOutput.ReadToEndAsync()
            p.StandardError.ReadToEndAsync()
            If Not p.WaitForExit(timeoutMs) Then
                result.TimedOut = True
                Try
                    p.Kill(entireProcessTree:=True)
                Catch
                End Try
                Return result
            End If
            If Not output.Wait(1000) Then Return result
            ReadManifest(output.Result, result)
        End Using
        Return result
    End Function

    ' Reads the verbs, per-verb execution metadata, and optional fileAction declarations of an APP-COMMANDS manifest ("commands"[]).
    Public Shared Sub ReadManifest(text As String, into As ProbeResult)
        If String.IsNullOrWhiteSpace(text) Then Return
        Dim start = text.IndexOf("{"c)
        If start < 0 Then Return
        Try
            Dim root = TryCast(JsonNode.Parse(text.Substring(start)), JsonObject)
            Dim commands = TryCast(root?("commands"), JsonArray)
            If commands Is Nothing Then Return
            Dim productName As String = Nothing
            Dim productNode = TryCast(root("product"), JsonValue)
            If productNode IsNot Nothing AndAlso productNode.TryGetValue(productName) AndAlso Not String.IsNullOrWhiteSpace(productName) Then
                into.ProductName = productName.Trim()
            End If
            Dim rootExe As String = Nothing
            Dim rootExeNode = TryCast(root("exe"), JsonValue)
            If rootExeNode IsNot Nothing AndAlso rootExeNode.TryGetValue(rootExe) AndAlso Not String.IsNullOrWhiteSpace(rootExe) Then
                into.RootExe = rootExe.Trim()
            End If
            For Each c In commands
                Dim obj = TryCast(c, JsonObject)
                If obj Is Nothing Then Continue For
                Dim nameNode = TryCast(obj("name"), JsonValue)
                Dim verbName As String = Nothing
                If nameNode Is Nothing OrElse Not nameNode.TryGetValue(verbName) OrElse String.IsNullOrWhiteSpace(verbName) Then Continue For
                verbName = verbName.Trim()
                into.Verbs.Add(verbName)
                Dim exeNode = TryCast(obj("exe"), JsonValue)
                Dim verbExe As String = Nothing
                If exeNode IsNot Nothing AndAlso exeNode.TryGetValue(verbExe) AndAlso Not String.IsNullOrWhiteSpace(verbExe) Then
                    into.VerbExes(verbName) = verbExe.Trim()
                End If
                Dim riskNode = TryCast(obj("risk"), JsonValue)
                Dim risk As String = Nothing
                If riskNode IsNot Nothing AndAlso riskNode.TryGetValue(risk) AndAlso Not String.IsNullOrWhiteSpace(risk) Then
                    into.VerbRisks(verbName) = risk.Trim()
                End If
                Dim fwdNode = TryCast(obj("forward"), JsonValue)
                Dim fwd As String = Nothing
                If fwdNode IsNot Nothing AndAlso fwdNode.TryGetValue(fwd) AndAlso String.Equals(fwd.Trim(), "never", StringComparison.OrdinalIgnoreCase) Then
                    into.ForwardNeverVerbs.Add(verbName)
                End If
                Dim args = TryCast(obj("args"), JsonArray)
                If args IsNot Nothing Then
                    For Each a In args.OfType(Of JsonObject)()
                        Dim argNameNode = TryCast(a("name"), JsonValue)
                        Dim argName As String = Nothing
                        If argNameNode Is Nothing OrElse Not argNameNode.TryGetValue(argName) OrElse String.IsNullOrWhiteSpace(argName) Then Continue For
                        argName = argName.Trim()
                        If String.Equals(argName, "json", StringComparison.OrdinalIgnoreCase) Then into.JsonVerbs.Add(verbName)
                        If String.Equals(argName, "result", StringComparison.OrdinalIgnoreCase) Then into.ResultVerbs.Add(verbName)
                        If String.Equals(verbName, "show", StringComparison.OrdinalIgnoreCase) AndAlso String.Equals(argName, "page", StringComparison.OrdinalIgnoreCase) Then
                            Dim values = TryCast(a("values"), JsonArray)
                            If values IsNot Nothing Then
                                For Each pageVal As JsonValue In values.OfType(Of JsonValue)()
                                    Dim page As String = Nothing
                                    If pageVal.TryGetValue(page) AndAlso Not String.IsNullOrWhiteSpace(page) Then into.ShowPages.Add(page.Trim())
                                Next
                            End If
                        End If
                    Next
                End If
                If obj.ContainsKey("fileAction") Then
                    Dim declared = DeclaredFileAction.ReadFileAction(obj, into.RootExe)
                    If declared IsNot Nothing Then into.DeclaredActions.Add(declared)
                End If
            Next
            Dim setNode = TryCast(root("cliVersion"), JsonValue)
            Dim cs As String = Nothing
            If setNode IsNot Nothing AndAlso setNode.TryGetValue(cs) Then into.CommandSet = cs
            into.Answered = True
        Catch
        End Try
    End Sub

    ' ---- the kept answers in the PC part of the settings ------------------------------------------

    Public Const CacheNode As String = "programs.answers"
    Public Const PinnedNode As String = "programs.pinned"
    Public Const CacheMetaVersion As Integer = 3

    Public Shared Function ReadCache(file As SettingsStore.SettingsFile) As Dictionary(Of String, ProbeResult)
        Dim d As New Dictionary(Of String, ProbeResult)(StringComparer.OrdinalIgnoreCase)
        Dim obj = TryCast(file.GetNode(CacheNode), JsonObject)
        If obj Is Nothing Then Return d
        For Each kv In obj
            Dim o = TryCast(kv.Value, JsonObject)
            Dim verbs = TryCast(o?("verbs"), JsonArray)
            If verbs Is Nothing Then Continue For
            ' Entries written before meta v3 lack fileAction/lang details: skip so ProbeCached refreshes them once.
            Dim metaVal As Integer = 0
            Dim metaNode = TryCast(o("meta"), JsonValue)
            If metaNode Is Nothing OrElse Not metaNode.TryGetValue(metaVal) OrElse metaVal < CacheMetaVersion Then Continue For
            Dim r As New ProbeResult With {.Answered = True}
            Dim cs As String = Nothing
            Dim setValue = TryCast(o("set"), JsonValue)
            If setValue IsNot Nothing AndAlso setValue.TryGetValue(cs) Then r.CommandSet = cs
            Dim prod As String = Nothing
            Dim prodValue = TryCast(o("product"), JsonValue)
            If prodValue IsNot Nothing AndAlso prodValue.TryGetValue(prod) Then r.ProductName = If(prod, "")
            Dim lang As String = Nothing
            Dim langValue = TryCast(o("lang"), JsonValue)
            If langValue IsNot Nothing AndAlso langValue.TryGetValue(lang) Then r.Language = If(lang, "")
            Dim rx As String = Nothing
            Dim rxValue = TryCast(o("rootExe"), JsonValue)
            If rxValue IsNot Nothing AndAlso rxValue.TryGetValue(rx) Then r.RootExe = If(rx, "")
            ReadStringSet(TryCast(o("verbs"), JsonArray), r.Verbs)
            ReadStringSet(TryCast(o("jsonVerbs"), JsonArray), r.JsonVerbs)
            ReadStringSet(TryCast(o("resultVerbs"), JsonArray), r.ResultVerbs)
            ReadStringSet(TryCast(o("forwardNever"), JsonArray), r.ForwardNeverVerbs)
            ReadStringSet(TryCast(o("showPages"), JsonArray), r.ShowPages)
            ReadStringMap(TryCast(o("verbExes"), JsonObject), r.VerbExes)
            ReadStringMap(TryCast(o("verbRisks"), JsonObject), r.VerbRisks)
            Dim declaredArr = TryCast(o("declaredActions"), JsonArray)
            If declaredArr IsNot Nothing Then
                For Each el In declaredArr
                    Dim itemObj = TryCast(el, JsonObject)
                    Dim parsed = DeclaredFileAction.FromCacheJson(itemObj)
                    If parsed IsNot Nothing Then r.DeclaredActions.Add(parsed)
                Next
            End If
            d(kv.Key) = r
        Next
        Return d
    End Function

    Private Shared Sub ReadStringSet(arr As JsonArray, into As HashSet(Of String))
        If arr Is Nothing Then Return
        For Each v In arr
            Dim s As String = Nothing
            Dim jv = TryCast(v, JsonValue)
            If jv IsNot Nothing AndAlso jv.TryGetValue(s) AndAlso Not String.IsNullOrEmpty(s) Then into.Add(s)
        Next
    End Sub

    Private Shared Sub ReadStringMap(obj As JsonObject, into As Dictionary(Of String, String))
        If obj Is Nothing Then Return
        For Each kv In obj
            Dim s As String = Nothing
            Dim jv = TryCast(kv.Value, JsonValue)
            If jv IsNot Nothing AndAlso jv.TryGetValue(s) AndAlso Not String.IsNullOrEmpty(s) Then into(kv.Key) = s
        Next
    End Sub

    Private Shared Function ToJsonArray(items As IEnumerable(Of String)) As JsonArray
        Dim arr As New JsonArray()
        For Each v In items.OrderBy(Function(x) x, StringComparer.Ordinal)
            arr.Add(v)
        Next
        Return arr
    End Function

    Private Shared Function ToJsonMap(map As Dictionary(Of String, String)) As JsonObject
        Dim obj As New JsonObject()
        For Each kv In map.OrderBy(Function(x) x.Key, StringComparer.Ordinal)
            obj(kv.Key) = kv.Value
        Next
        Return obj
    End Function

    Public Shared Sub WriteCache(file As SettingsStore.SettingsFile, cache As Dictionary(Of String, ProbeResult))
        Dim obj As New JsonObject()
        For Each kv In cache
            Dim entry As New JsonObject From {
                {"meta", CacheMetaVersion},
                {"set", kv.Value.CommandSet},
                {"verbs", ToJsonArray(kv.Value.Verbs)}
            }
            If kv.Value.RootExe.Length > 0 Then entry("rootExe") = kv.Value.RootExe
            If kv.Value.ProductName.Length > 0 Then entry("product") = kv.Value.ProductName
            If kv.Value.Language.Length > 0 Then entry("lang") = kv.Value.Language
            If kv.Value.VerbExes.Count > 0 Then entry("verbExes") = ToJsonMap(kv.Value.VerbExes)
            If kv.Value.VerbRisks.Count > 0 Then entry("verbRisks") = ToJsonMap(kv.Value.VerbRisks)
            If kv.Value.JsonVerbs.Count > 0 Then entry("jsonVerbs") = ToJsonArray(kv.Value.JsonVerbs)
            If kv.Value.ResultVerbs.Count > 0 Then entry("resultVerbs") = ToJsonArray(kv.Value.ResultVerbs)
            If kv.Value.ForwardNeverVerbs.Count > 0 Then entry("forwardNever") = ToJsonArray(kv.Value.ForwardNeverVerbs)
            If kv.Value.ShowPages.Count > 0 Then entry("showPages") = ToJsonArray(kv.Value.ShowPages)
            If kv.Value.DeclaredActions.Count > 0 Then
                Dim declaredArr As New JsonArray()
                For Each d In kv.Value.DeclaredActions
                    If d IsNot Nothing Then declaredArr.Add(d.ToCacheJson())
                Next
                If declaredArr.Count > 0 Then entry("declaredActions") = declaredArr
            End If
            obj(kv.Key) = entry
        Next
        file.SetNode(CacheNode, obj)
    End Sub

    ' The copy the owner chose per program ("use another copy" on Settings > My programs).
    Public Shared Function ReadPinned(file As SettingsStore.SettingsFile) As Dictionary(Of String, String)
        Dim d As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim obj = TryCast(file.GetNode(PinnedNode), JsonObject)
        If obj Is Nothing Then Return d
        For Each kv In obj
            Dim s As String = Nothing
            Dim v = TryCast(kv.Value, JsonValue)
            If v IsNot Nothing AndAlso v.TryGetValue(s) AndAlso Not String.IsNullOrWhiteSpace(s) Then d(kv.Key) = s
        Next
        Return d
    End Function

    Public Shared Sub Pin(file As SettingsStore.SettingsFile, key As String, path As String)
        Dim obj = TryCast(file.GetNode(PinnedNode)?.DeepClone(), JsonObject)
        If obj Is Nothing Then obj = New JsonObject()
        If String.IsNullOrWhiteSpace(path) Then obj.Remove(key) Else obj(key) = path
        file.SetNode(PinnedNode, obj)
    End Sub

    ' ---- the rows of Settings > My programs -------------------------------------------------------

    ' One row per program: name, the copy in use, its version, running or not, the other copies.
    Public Shared Function Rows(found As IEnumerable(Of FoundProgram)) As List(Of MyProgramRow)
        Return found.Select(Function(f) New MyProgramRow With {
            .Key = f.Program.Key, .Name = f.Program.Name, .Installed = f.Installed,
            .Path = If(f.InUse?.Path, ""), .Version = If(f.InUse?.Version, ""),
            .Running = f.InUse IsNot Nothing AndAlso f.InUse.Running,
            .OtherCopies = f.Copies.Where(Function(c) c IsNot f.InUse).ToList()}).ToList()
    End Function

    ' ---- helpers ----------------------------------------------------------------------------------

    Private Shared Function VersionOf(path As String) As String
        Try
            Dim v = FileVersionInfo.GetVersionInfo(path)
            Dim text = If(String.IsNullOrWhiteSpace(v.ProductVersion), v.FileVersion, v.ProductVersion)
            Return If(text, "").Split("+"c)(0).Trim()
        Catch
            Return ""
        End Try
    End Function

    Private Shared Function SafeCombine(folder As String, exe As String) As String
        Try
            Return IO.Path.Combine(Environment.ExpandEnvironmentVariables(folder), exe)
        Catch
            Return Nothing
        End Try
    End Function

    Private Shared Function SafeFull(path As String) As String
        Try
            Return IO.Path.GetFullPath(path)
        Catch
            Return path
        End Try
    End Function

    Private Shared Function Safe(Of T)(f As Func(Of T), fallback As T) As T
        Try
            Return f()
        Catch
            Return fallback
        End Try
    End Function
End Class

Public NotInheritable Class MyProgramRow
    Public Property Key As String
    Public Property Name As String
    Public Property Installed As Boolean
    Public Property Path As String
    Public Property Version As String
    Public Property Running As Boolean
    Public Property OtherCopies As List(Of ProgramCopy)
End Class
