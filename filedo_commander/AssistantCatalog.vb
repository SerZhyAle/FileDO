Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports Microsoft.Win32

' The installed CLI and desktop assistant catalog for FileDO folder handoff (FILEDO-0738,
' upgraded in FILEDO-0680 to SIBLING-INVOCATION 0.6 rule 8, section 7 items B-C, and
' section 8 items B-C). Strictly read-only discovery with carried-copy exclusion, passive
' version tie-breaking across all sources, passive cache identity without cliVersion, and
' per-host pinning with an authoritative stale pin. No launch execution, no Commander menus,
' no Explorer surface, no help or localization strings.
'
' Discovery order (contract order B): pinned path, per-user install record (absolute only),
' Applications<exe>\shell\open\command, PATH + WinGet Links dirs (including .cmd/.bat/.ps1
' shims), App Paths, Uninstall (InstallLocation combine + DisplayIcon exe match), Store
' execution alias (verified WindowsApps alias only; an exe-only package copy is listed but
' not callable) or a GUI AUMID identity for GuiClipboard assistants. No RunningPaths, no
' ExtraFolders, no commands --json / --version / --help probes.
'
' Read-only by construction: File.Exists, passive FileVersionInfo / last-write-time reads,
' registry reads and path combines only. No process start, no clipboard access, no folder
' enumeration, no elevation, no service start.
Public Enum AssistantKind
    Terminal = 1
    GuiPathArg = 2
    GuiClipboard = 3
End Enum

Public NotInheritable Class KnownAssistant
    Public Property Key As String
    Public Property Name As String
    Public Property Kind As AssistantKind
    Public Property ExeNames As String()
    Public Property ProductIds As String() = Array.Empty(Of String)()
    Public Property PackageNames As String() = Array.Empty(Of String)()
    Public Property UninstallPrefixes As String() = Array.Empty(Of String)()
    Public Property DisplayNamePrefixes As String() = Array.Empty(Of String)()
    Public Property StoreAppId As String = ""
End Class

' Passive discovery cache key without cliVersion (SIBLING-INVOCATION 0.6 section 8 item B.5).
Public NotInheritable Class AssistantCacheKey
    Public Property Kind As String = "file"
    Public Property Path As String = ""
    Public Property ModTimeUtcTicks As Long
    Public Property PackageFamily As String = ""
    Public Property AppId As String = ""
    Public Property Version As String = ""

    Public Overrides Function ToString() As String
        If String.Equals(Kind, "aumid", StringComparison.Ordinal) Then
            Return "aumid|" & PackageFamily & "|" & AppId & "|" & Version
        End If
        Return "file|" & Path & "|" & ModTimeUtcTicks.ToString(Globalization.CultureInfo.InvariantCulture) & "|" & Version
    End Function

    Public Shared Function ForCopy(copy As AssistantCopy) As AssistantCacheKey
        If copy Is Nothing Then Return Nothing
        Dim trimmedAumid = If(copy.Aumid, "").Trim()
        If trimmedAumid.Length > 0 Then
            Dim bang = trimmedAumid.IndexOf("!"c)
            Dim family = If(bang >= 0, trimmedAumid.Substring(0, bang), trimmedAumid)
            Dim appId = If(bang >= 0 AndAlso bang + 1 < trimmedAumid.Length, trimmedAumid.Substring(bang + 1), "")
            Return New AssistantCacheKey With {
                .Kind = "aumid",
                .PackageFamily = family.Trim().ToLowerInvariant(),
                .AppId = appId.Trim().ToLowerInvariant(),
                .Version = If(copy.Version, "").Trim()
            }
        End If
        Return New AssistantCacheKey With {
            .Kind = "file",
            .Path = If(copy.Path, "").Trim().ToLowerInvariant(),
            .ModTimeUtcTicks = copy.ModTimeUtcTicks,
            .Version = If(copy.Version, "").Trim()
        }
    End Function
End Class

Public NotInheritable Class AssistantCopy
    Public Property Path As String
    Public Property Source As CopySource
    Public Property Callable As Boolean = True
    Public Property IsShim As Boolean
    Public Property Aumid As String = ""
    Public Property Version As String = ""
    Public Property ModTimeUtcTicks As Long

    Public Function CacheKey() As AssistantCacheKey
        Return AssistantCacheKey.ForCopy(Me)
    End Function

    Friend Function Clone() As AssistantCopy
        Return New AssistantCopy With {
            .Path = Path,
            .Source = Source,
            .Callable = Callable,
            .IsShim = IsShim,
            .Aumid = Aumid,
            .Version = Version,
            .ModTimeUtcTicks = ModTimeUtcTicks
        }
    End Function
End Class

Public NotInheritable Class AssistantStoreCopy
    Public Property PkgPath As String = ""
    Public Property AliasPath As String
    Public Property Version As String = ""
End Class

Public NotInheritable Class AssistantStoreAumid
    Public Property Aumid As String = ""
    Public Property Version As String = ""
End Class

Public NotInheritable Class FoundAssistant
    Public Property Assistant As KnownAssistant
    Public Property Copies As New List(Of AssistantCopy)()
    Public Property InUse As AssistantCopy
    Public Property StalePin As Boolean

    Public ReadOnly Property Installed As Boolean
        Get
            Return InUse IsNot Nothing
        End Get
    End Property

    Public Function CacheKey() As AssistantCacheKey
        If InUse Is Nothing Then Return Nothing
        Return InUse.CacheKey()
    End Function

    Friend Function Clone() As FoundAssistant
        Dim copy As New FoundAssistant With {
            .Assistant = Assistant,
            .StalePin = StalePin
        }
        For Each c In Copies
            Dim cloned = c.Clone()
            copy.Copies.Add(cloned)
            If Object.ReferenceEquals(c, InUse) Then copy.InUse = cloned
        Next
        If InUse IsNot Nothing AndAlso copy.InUse Is Nothing Then
            copy.InUse = InUse.Clone()
        End If
        Return copy
    End Function
End Class

' The injectable discovery seam. Adds WinGet Links dirs, passive version metadata readers,
' and Store AUMID identities; ProgramFinder.vb stays untouched.
Public Class AssistantSources
    Inherits FinderSources

    Public Overridable Function WinGetLinkDirs() As IEnumerable(Of String)
        Dim local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)
        Return {Path.Combine(local, "Microsoft", "WinGet", "Links")}
    End Function

    Public Overridable Function InstallRecordVersion(productId As String) As String
        If String.IsNullOrWhiteSpace(productId) Then Return Nothing
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\SZA\Programs\" & productId)
                Return TryCast(k?.GetValue("Version"), String)
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    ' Returns (subkey, DisplayName, InstallLocation, DisplayIcon, DisplayVersion).
    ' Keeps elements 0..3 identical to FinderSources.UninstallEntries so 4-element test
    ' fakes continue to work alongside 5-element DisplayVersion entries.
    Public Overrides Function UninstallEntries() As IEnumerable(Of String())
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
                                           If(TryCast(sk.GetValue("DisplayIcon"), String), ""),
                                           If(TryCast(sk.GetValue("DisplayVersion"), String), "")})
                            End Using
                        Next
                    End Using
                End Using
            Catch
            End Try
        Next
        Return found
    End Function

    Public Shared Function StorePackageFamilyName(fullName As String) As String
        If String.IsNullOrWhiteSpace(fullName) Then Return Nothing
        Dim parts = fullName.Trim().Split("_"c)
        If parts.Length < 2 OrElse parts(0).Length = 0 OrElse parts(parts.Length - 1).Length = 0 Then Return Nothing
        Return parts(0) & "_" & parts(parts.Length - 1)
    End Function

    Public Shared Function StorePackageMatches(fullName As String, packageSpec As String) As Boolean
        If String.IsNullOrWhiteSpace(fullName) OrElse String.IsNullOrWhiteSpace(packageSpec) Then Return False
        Dim spec = packageSpec.Trim()
        If spec.IndexOf("_"c) >= 0 Then
            Dim family = StorePackageFamilyName(fullName)
            Return family IsNot Nothing AndAlso String.Equals(family, spec, StringComparison.OrdinalIgnoreCase)
        End If
        Return fullName.StartsWith(spec & "_", StringComparison.OrdinalIgnoreCase)
    End Function

    ' Extracts the passive version segment from an MSIX PackageFullName
    ' (<Name>_<Version>_<Arch>_<ResourceId>_<PublisherId>).
    Public Shared Function StorePackageVersion(fullName As String) As String
        If String.IsNullOrWhiteSpace(fullName) Then Return ""
        Dim parts = fullName.Trim().Split("_"c)
        If parts.Length < 2 Then Return ""
        Dim candidate = parts(1).Trim()
        Dim parsed As ULong() = Nothing
        Dim isPre As Boolean = False
        If AssistantFinder.TryParseVersion(candidate, parsed, isPre) Then Return candidate
        Return ""
    End Function

    Private Function ReadRegistryStoreCopies(packageName As String, exeName As String) As List(Of AssistantStoreCopy)
        Dim found As New List(Of AssistantStoreCopy)()
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages")
                If k Is Nothing Then Return found
                Dim apps = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Microsoft", "WindowsApps")
                For Each full In k.GetSubKeyNames()
                    If Not StorePackageMatches(full, packageName) Then Continue For
                    Using pk = k.OpenSubKey(full)
                        Dim root = TryCast(pk?.GetValue("PackageRootFolder"), String)
                        If String.IsNullOrEmpty(root) Then Continue For
                        Dim exe = Path.Combine(root, exeName)
                        Dim family = StorePackageFamilyName(full)
                        Dim aliasPath = Path.Combine(apps, exeName)
                        Dim verified = family IsNot Nothing AndAlso File.Exists(aliasPath) AndAlso File.Exists(Path.Combine(apps, family, exeName))
                        found.Add(New AssistantStoreCopy With {
                            .PkgPath = exe,
                            .AliasPath = If(verified, aliasPath, CStr(Nothing)),
                            .Version = StorePackageVersion(full)
                        })
                    End Using
                Next
            End Using
        Catch
        End Try
        Return found
    End Function

    Public Overrides Function StoreCopies(packageName As String, exeName As String) As IEnumerable(Of Tuple(Of String, String))
        Return ReadRegistryStoreCopies(packageName, exeName).Select(Function(s) Tuple.Create(s.PkgPath, s.AliasPath)).ToList()
    End Function

    Public Overridable Function StoreCopiesWithVersion(packageName As String, exeName As String) As IEnumerable(Of AssistantStoreCopy)
        If Me.GetType() Is GetType(AssistantSources) Then
            Return ReadRegistryStoreCopies(packageName, exeName)
        End If
        Dim found As New List(Of AssistantStoreCopy)()
        For Each entry In StoreCopies(packageName, exeName)
            If entry Is Nothing Then Continue For
            found.Add(New AssistantStoreCopy With {.PkgPath = entry.Item1, .AliasPath = entry.Item2, .Version = ""})
        Next
        Return found
    End Function

    Private Function ReadRegistryStoreAumids(packagePrefix As String, appId As String) As List(Of AssistantStoreAumid)
        Dim found As New List(Of AssistantStoreAumid)()
        If String.IsNullOrWhiteSpace(packagePrefix) OrElse String.IsNullOrWhiteSpace(appId) Then Return found
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages")
                If k Is Nothing Then Return found
                For Each full In k.GetSubKeyNames()
                    If StorePackageMatches(full, packagePrefix) Then
                        Dim family = StorePackageFamilyName(full)
                        If family IsNot Nothing Then
                            found.Add(New AssistantStoreAumid With {
                                .Aumid = family & "!" & appId.Trim(),
                                .Version = StorePackageVersion(full)
                            })
                        End If
                    End If
                Next
            End Using
        Catch
        End Try
        Return found
    End Function

    Public Overridable Function StoreAumid(packagePrefix As String, appId As String) As String
        Dim first = ReadRegistryStoreAumids(packagePrefix, appId).FirstOrDefault()
        Return If(first IsNot Nothing, first.Aumid, CStr(Nothing))
    End Function

    Public Overridable Function StoreAumids(packagePrefix As String, appId As String) As IEnumerable(Of AssistantStoreAumid)
        If Me.GetType() Is GetType(AssistantSources) Then
            Return ReadRegistryStoreAumids(packagePrefix, appId)
        End If
        Dim singleAumid = StoreAumid(packagePrefix, appId)
        If String.IsNullOrWhiteSpace(singleAumid) Then Return Enumerable.Empty(Of AssistantStoreAumid)()
        Return {New AssistantStoreAumid With {.Aumid = singleAumid.Trim(), .Version = ""}}
    End Function

    ' Reads PE VS_VERSIONINFO passively without executing the file. Non-PE, empty, or
    ' zero-version files return "".
    Public Overridable Function ReadPassiveFileVersion(filePath As String) As String
        If String.IsNullOrWhiteSpace(filePath) Then Return ""
        Try
            Dim info = FileVersionInfo.GetVersionInfo(filePath)
            Dim fv = If(info.FileVersion, "").Trim()
            If AssistantFinder.HasNonZeroVersion(fv) Then Return fv
            Dim pv = If(info.ProductVersion, "").Trim()
            If AssistantFinder.HasNonZeroVersion(pv) Then Return pv
            Return ""
        Catch
            Return ""
        End Try
    End Function

    Public Overridable Function FileWriteTimeUtcTicks(filePath As String) As Long
        If String.IsNullOrWhiteSpace(filePath) Then Return 0
        Try
            If Not File.Exists(filePath) Then Return 0
            Return File.GetLastWriteTimeUtc(filePath).Ticks
        Catch
            Return 0
        End Try
    End Function
End Class

Public NotInheritable Class AssistantFinder
    Public Const MaxCopies As Integer = 4
    Public Const PinnedNode As String = "assistants.pinned"

    Public ReadOnly Property Sources As AssistantSources

    Public Sub New(sources As AssistantSources)
        Me.Sources = sources
    End Sub

    Public Shared Function KnownAssistants() As List(Of KnownAssistant)
        Return New List(Of KnownAssistant) From {
            New KnownAssistant With {.Key = "claude", .Name = "Claude Code", .Kind = AssistantKind.Terminal,
                .ExeNames = {"claude.exe", "claude.cmd", "claude.bat", "claude.ps1"}},
            New KnownAssistant With {.Key = "gemini", .Name = "Gemini CLI", .Kind = AssistantKind.Terminal,
                .ExeNames = {"gemini.exe", "gemini.cmd", "gemini.bat", "gemini.ps1"}},
            New KnownAssistant With {.Key = "codex", .Name = "Codex CLI", .Kind = AssistantKind.Terminal,
                .ExeNames = {"codex.exe", "codex.cmd", "codex.bat", "codex.ps1"}},
            New KnownAssistant With {.Key = "opencode", .Name = "OpenCode", .Kind = AssistantKind.Terminal,
                .ExeNames = {"opencode.exe", "opencode.cmd", "opencode.bat", "opencode.ps1"}},
            New KnownAssistant With {.Key = "copilot", .Name = "GitHub Copilot CLI", .Kind = AssistantKind.Terminal,
                .ExeNames = {"copilot.exe", "copilot.cmd"}},
            New KnownAssistant With {.Key = "code", .Name = "Visual Studio Code", .Kind = AssistantKind.GuiPathArg,
                .ExeNames = {"code.exe", "code.cmd"}, .DisplayNamePrefixes = {"Visual Studio Code"}},
            New KnownAssistant With {.Key = "code-insiders", .Name = "Visual Studio Code Insiders", .Kind = AssistantKind.GuiPathArg,
                .ExeNames = {"code-insiders.exe", "code-insiders.cmd"}, .DisplayNamePrefixes = {"Visual Studio Code Insiders"}},
            New KnownAssistant With {.Key = "cursor", .Name = "Cursor", .Kind = AssistantKind.GuiPathArg,
                .ExeNames = {"cursor.exe", "cursor.cmd"}, .DisplayNamePrefixes = {"Cursor"}},
            New KnownAssistant With {.Key = "windsurf", .Name = "Windsurf", .Kind = AssistantKind.GuiPathArg,
                .ExeNames = {"windsurf.exe", "windsurf.cmd"}, .DisplayNamePrefixes = {"Windsurf"}},
            New KnownAssistant With {.Key = "claude-desktop", .Name = "Claude Desktop", .Kind = AssistantKind.GuiClipboard,
                .ExeNames = {"claude-desktop.exe"}, .PackageNames = {"Claude_pzs8sxrjxfjjc"}, .StoreAppId = "Claude"},
            New KnownAssistant With {.Key = "gemini-desktop", .Name = "Google Gemini desktop app", .Kind = AssistantKind.GuiClipboard,
                .ExeNames = {"Gemini.exe"}, .UninstallPrefixes = {"Gemini"}, .DisplayNamePrefixes = {"Gemini"}},
            New KnownAssistant With {.Key = "copilot-desktop", .Name = "Microsoft Copilot", .Kind = AssistantKind.GuiClipboard,
                .ExeNames = {"Copilot.exe"}, .PackageNames = {"Microsoft.Copilot"}, .StoreAppId = "Copilot"}
        }
    End Function

    ' True when the file's name, in the case written on disk, is a desktop assistant's program.
    Private Shared Function IsDesktopExe(filePath As String) As Boolean
        Dim onDisk As String
        Try
            onDisk = Directory.EnumerateFiles(Path.GetDirectoryName(filePath), Path.GetFileName(filePath)).
                Select(Function(f) Path.GetFileName(f)).FirstOrDefault()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is ArgumentException
            Return False
        End Try
        Return onDisk IsNot Nothing AndAlso KnownAssistants().Any(
            Function(a) a.Kind = AssistantKind.GuiClipboard AndAlso
                        If(a.ExeNames, Array.Empty(Of String)()).Contains(onDisk, StringComparer.Ordinal))
    End Function

    ' Parses a passive numeric version string (1..8 dot-separated decimal parts, optional
    ' leading v/V, optional -prerelease and +build metadata).
    Public Shared Function TryParseVersion(raw As String, ByRef parts As ULong(), ByRef isPre As Boolean) As Boolean
        parts = Nothing
        isPre = False
        If String.IsNullOrWhiteSpace(raw) Then Return False
        Dim s = raw.Trim()
        If s.Length >= 2 AndAlso (s(0) = "v"c OrElse s(0) = "V"c) AndAlso s(1) >= "0"c AndAlso s(1) <= "9"c Then
            s = s.Substring(1)
        End If
        If s.Length = 0 Then Return False
        Dim plus = s.IndexOf("+"c)
        If plus >= 0 Then
            s = s.Substring(0, plus)
            If s.Length = 0 Then Return False
        End If
        Dim dash = s.IndexOf("-"c)
        If dash >= 0 Then
            If dash + 1 >= s.Length Then Return False
            isPre = True
            s = s.Substring(0, dash)
            If s.Length = 0 Then Return False
        End If
        Dim segs = s.Split("."c)
        If segs.Length < 1 OrElse segs.Length > 8 Then Return False
        Dim parsed(segs.Length - 1) As ULong
        For i = 0 To segs.Length - 1
            Dim seg = segs(i)
            If seg.Length = 0 Then Return False
            For j = 0 To seg.Length - 1
                If seg(j) < "0"c OrElse seg(j) > "9"c Then Return False
            Next
            Dim v As ULong
            If Not ULong.TryParse(seg, Globalization.NumberStyles.None, Globalization.CultureInfo.InvariantCulture, v) Then Return False
            parsed(i) = v
        Next
        parts = parsed
        Return True
    End Function

    Friend Shared Function HasNonZeroVersion(raw As String) As Boolean
        Dim parts As ULong() = Nothing
        Dim isPre As Boolean = False
        If Not TryParseVersion(raw, parts, isPre) Then Return False
        Return parts.Any(Function(p) p <> 0UL)
    End Function

    ' Compares two passive version strings: >0 when a>b, <0 when a<b, 0 when equal or both
    ' unparseable. Any parseable version ranks above an unparseable or missing one.
    Public Shared Function CompareVersions(a As String, b As String) As Integer
        Dim pa As ULong() = Nothing
        Dim pb As ULong() = Nothing
        Dim preA As Boolean = False
        Dim preB As Boolean = False
        Dim okA = TryParseVersion(a, pa, preA)
        Dim okB = TryParseVersion(b, pb, preB)
        If Not okA AndAlso Not okB Then Return 0
        If okA AndAlso Not okB Then Return 1
        If Not okA AndAlso okB Then Return -1
        Dim maxLen = Math.Max(pa.Length, pb.Length)
        For i = 0 To maxLen - 1
            Dim va = If(i < pa.Length, pa(i), 0UL)
            Dim vb = If(i < pb.Length, pb(i), 0UL)
            If va > vb Then Return 1
            If va < vb Then Return -1
        Next
        If Not preA AndAlso preB Then Return 1
        If preA AndAlso Not preB Then Return -1
        Return 0
    End Function

    ' Selects the winning copy index and stale-pin flag (SIBLING-INVOCATION 0.6 section 8
    ' item B.4): a pin is authoritative (stalePin=True if no live pinned copy exists);
    ' without a pin, the callable copy with the highest passive version wins, breaking ties
    ' by earliest contract source order (Store execution alias before Store AUMID).
    Public Shared Function SelectWinner(copies As IList(Of AssistantCopy), hasPin As Boolean, ByRef stalePin As Boolean) As Integer
        stalePin = False
        If hasPin Then
            If copies IsNot Nothing Then
                For i = 0 To copies.Count - 1
                    If copies(i).Source = CopySource.Pinned Then Return i
                Next
            End If
            stalePin = True
            Return -1
        End If
        Dim best = -1
        If copies IsNot Nothing Then
            For i = 0 To copies.Count - 1
                If Not copies(i).Callable Then Continue For
                If best < 0 OrElse CompareVersions(copies(i).Version, copies(best).Version) > 0 Then
                    best = i
                End If
            Next
        End If
        Return best
    End Function

    Public Function FindAll(Optional assistants As IEnumerable(Of KnownAssistant) = Nothing) As List(Of FoundAssistant)
        Dim entries As List(Of String()) = Nothing
        Dim result As New List(Of FoundAssistant)()
        For Each assistant In If(assistants, KnownAssistants())
            Dim found As New FoundAssistant With {.Assistant = assistant}
            If entries Is Nothing Then entries = Safe(Function() Sources.UninstallEntries().ToList(), New List(Of String())())
            found.Copies = CopiesOf(assistant, entries)
            Dim pinned As String = Nothing
            Dim hasPin = Sources.Pinned.TryGetValue(assistant.Key, pinned) AndAlso Not String.IsNullOrWhiteSpace(pinned)
            Dim stalePin As Boolean = False
            Dim winnerIdx = SelectWinner(found.Copies, hasPin, stalePin)
            found.StalePin = stalePin
            found.InUse = If(winnerIdx >= 0 AndAlso winnerIdx < found.Copies.Count, found.Copies(winnerIdx), Nothing)
            result.Add(found)
        Next
        Return result
    End Function

    ' Collects every copy of one assistant across all contract order B sources without early
    ' truncation, ranks passively via SelectWinner, and caps the returned list at MaxCopies
    ' while retaining the winning copy.
    Public Function CopiesOf(assistant As KnownAssistant, entries As IEnumerable(Of String())) As List(Of AssistantCopy)
        Dim copies As New List(Of AssistantCopy)()
        Dim seen As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        Dim aumidIndex As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        Dim add = Sub(candidatePath As String, source As CopySource, metaVersion As String, preferMeta As Boolean, callable As Boolean)
                      If String.IsNullOrWhiteSpace(candidatePath) Then Return
                      Dim trimmed = candidatePath.Trim().Trim(""""c)
                      If Not Safe(Function() Path.IsPathFullyQualified(trimmed), False) Then Return
                      Dim full As String
                      Try
                          full = Path.GetFullPath(trimmed)
                      Catch
                          Return
                      End Try
                      Dim metaTrim = If(metaVersion, "").Trim()
                      Dim existingIdx As Integer
                      If seen.TryGetValue(full, existingIdx) Then
                          If CompareVersions(metaTrim, copies(existingIdx).Version) > 0 Then
                              copies(existingIdx).Version = metaTrim
                          End If
                          Return
                      End If
                      If Not File.Exists(full) OrElse IsCarried(full) Then Return
                      ' Windows finds "gemini.exe" in a folder that holds the desktop app's "Gemini.exe": the
                      ' name written on disk tells a desktop program from the terminal one (FILEDO-0897).
                      If source <> CopySource.Pinned AndAlso assistant.Kind = AssistantKind.Terminal AndAlso IsDesktopExe(full) Then Return
                      seen(full) = copies.Count
                      Dim isShim = IsShimPath(full)
                      Dim peVer = If(isShim, "", Safe(Function() If(Sources.ReadPassiveFileVersion(full), "").Trim(), ""))
                      Dim chosenVer = PickVersion(metaTrim, peVer, preferMeta)
                      Dim modTicks = Safe(Function() Sources.FileWriteTimeUtcTicks(full), 0L)
                      copies.Add(New AssistantCopy With {
                          .Path = full,
                          .Source = source,
                          .Callable = callable,
                          .IsShim = isShim,
                          .Version = chosenVer,
                          .ModTimeUtcTicks = modTicks
                      })
                  End Sub
        Dim addAumid = Sub(aumid As String, version As String)
                           If String.IsNullOrWhiteSpace(aumid) Then Return
                           Dim trimmed = aumid.Trim()
                           Dim verTrim = If(version, "").Trim()
                           Dim key = "aumid:" & trimmed
                           Dim existingIdx As Integer
                           If aumidIndex.TryGetValue(key, existingIdx) Then
                               If CompareVersions(verTrim, copies(existingIdx).Version) > 0 Then
                                   copies(existingIdx).Version = verTrim
                               End If
                               Return
                           End If
                           aumidIndex(key) = copies.Count
                           copies.Add(New AssistantCopy With {
                               .Path = trimmed,
                               .Source = CopySource.Store,
                               .Callable = True,
                               .Aumid = trimmed,
                               .Version = verTrim
                           })
                       End Sub
        Dim pinned As String = Nothing
        Dim hasPin = Sources.Pinned.TryGetValue(assistant.Key, pinned) AndAlso Not String.IsNullOrWhiteSpace(pinned)
        If hasPin Then add(pinned, CopySource.Pinned, "", False, True)
        For Each id In If(assistant.ProductIds, Array.Empty(Of String)())
            Dim recorded = Safe(Function() Sources.InstallRecordExe(id), CStr(Nothing))
            If Not String.IsNullOrWhiteSpace(recorded) Then
                Dim rp = recorded.Trim().Trim(""""c)
                If Safe(Function() Path.IsPathFullyQualified(rp), False) Then
                    Dim recVer = Safe(Function() Sources.InstallRecordVersion(id), "")
                    add(rp, CopySource.Record, recVer, True, True)
                End If
            End If
        Next
        For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
            add(Safe(Function() Sources.ApplicationsOpen(exe), CStr(Nothing)), CopySource.Applications, "", False, True)
        Next
        Dim dirs = Safe(Function() Sources.PathDirs().ToList(), New List(Of String)())
        Dim links = Safe(Function() Sources.WinGetLinkDirs().ToList(), New List(Of String)())
        For Each d In dirs.Concat(links)
            For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
                add(SafeCombine(d, exe), CopySource.PathDir, "", False, True)
            Next
        Next
        For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
            add(Safe(Function() Sources.AppPath(exe), CStr(Nothing)), CopySource.AppPaths, "", False, True)
        Next
        For Each e In If(entries, Enumerable.Empty(Of String())())
            If e Is Nothing OrElse e.Length < 4 Then Continue For
            Dim byKey = If(assistant.UninstallPrefixes, Array.Empty(Of String)()).Any(Function(p) e(0).StartsWith(p, StringComparison.OrdinalIgnoreCase))
            Dim byName = If(assistant.DisplayNamePrefixes, Array.Empty(Of String)()).Any(Function(p) e(1).StartsWith(p, StringComparison.OrdinalIgnoreCase))
            If Not byKey AndAlso Not byName Then Continue For
            Dim displayVer = If(e.Length >= 5, If(e(4), ""), "")
            If e(2).Length > 0 Then
                For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
                    add(SafeCombine(e(2).Trim().Trim(""""c), exe), CopySource.Uninstall, displayVer, True, True)
                Next
            End If
            Dim icon = e(3).Split(","c)(0).Trim().Trim(""""c)
            If icon.Length > 0 Then
                For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
                    If String.Equals(Path.GetFileName(icon), exe, StringComparison.OrdinalIgnoreCase) Then
                        add(icon, CopySource.Uninstall, displayVer, True, True)
                        Exit For
                    End If
                Next
            End If
        Next
        For Each pkg In If(assistant.PackageNames, Array.Empty(Of String)())
            Dim sawPkgHit = False
            Dim hasNonCarriedPkg = False
            For Each exe In If(assistant.ExeNames, Array.Empty(Of String)())
                For Each s In Safe(Function() Sources.StoreCopiesWithVersion(pkg, exe).ToList(), New List(Of AssistantStoreCopy)())
                    If s Is Nothing Then Continue For
                    sawPkgHit = True
                    If Not String.IsNullOrWhiteSpace(s.AliasPath) Then
                        add(s.AliasPath, CopySource.Store, s.Version, True, True)
                        If Not IsCarried(s.AliasPath) Then hasNonCarriedPkg = True
                    Else
                        add(s.PkgPath, CopySource.Store, s.Version, True, False)
                        Dim carriedPkg = Not String.IsNullOrWhiteSpace(s.PkgPath) AndAlso IsCarried(s.PkgPath)
                        If Not carriedPkg Then hasNonCarriedPkg = True
                    End If
                Next
            Next
            If assistant.Kind = AssistantKind.GuiClipboard AndAlso (Not sawPkgHit OrElse hasNonCarriedPkg) Then
                For Each aumidEntry In Safe(Function() Sources.StoreAumids(pkg, assistant.StoreAppId).ToList(), New List(Of AssistantStoreAumid)())
                    If aumidEntry Is Nothing Then Continue For
                    addAumid(aumidEntry.Aumid, aumidEntry.Version)
                Next
            End If
        Next
        Dim unusedStale As Boolean = False
        Dim winnerIdx = SelectWinner(copies, hasPin, unusedStale)
        If copies.Count > MaxCopies Then
            If winnerIdx >= MaxCopies Then
                Dim winner = copies(winnerIdx)
                copies = copies.Take(MaxCopies - 1).ToList()
                copies.Add(winner)
            Else
                copies = copies.Take(MaxCopies).ToList()
            End If
        End If
        Return copies
    End Function

    Private Shared Function PickVersion(metaVer As String, peVer As String, preferMeta As Boolean) As String
        Dim parsed As ULong() = Nothing
        Dim isPre As Boolean = False
        If preferMeta Then
            If TryParseVersion(metaVer, parsed, isPre) Then Return metaVer
            If TryParseVersion(peVer, parsed, isPre) Then Return peVer
            Return metaVer
        End If
        If TryParseVersion(peVer, parsed, isPre) Then Return peVer
        Return metaVer
    End Function

    ' The per-host pin in the PC part of the settings (mirrors ProgramFinder.ReadPinned/Pin).
    Public Shared Function ReadPinned(file As SettingsStore.SettingsFile) As Dictionary(Of String, String)
        Dim d As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        Dim obj = TryCast(file.GetNode(PinnedNode), System.Text.Json.Nodes.JsonObject)
        If obj Is Nothing Then Return d
        For Each kv In obj
            Dim s As String = Nothing
            Dim v = TryCast(kv.Value, System.Text.Json.Nodes.JsonValue)
            If v IsNot Nothing AndAlso v.TryGetValue(s) AndAlso Not String.IsNullOrWhiteSpace(s) Then
                Dim t = s.Trim().Trim(""""c)
                Try
                    If Path.IsPathFullyQualified(t) Then d(kv.Key) = t
                Catch
                End Try
            End If
        Next
        Return d
    End Function

    Public Shared Sub Pin(file As SettingsStore.SettingsFile, key As String, targetPath As String)
        Dim obj = TryCast(file.GetNode(PinnedNode)?.DeepClone(), System.Text.Json.Nodes.JsonObject)
        If obj Is Nothing Then obj = New System.Text.Json.Nodes.JsonObject()
        If String.IsNullOrWhiteSpace(targetPath) Then
            obj.Remove(key)
        Else
            Dim t = targetPath.Trim().Trim(""""c)
            Dim absolute As Boolean
            Try
                absolute = Path.IsPathFullyQualified(t)
            Catch
                absolute = False
            End Try
            If absolute Then
                obj(key) = t
            Else
                obj.Remove(key)
            End If
        End If
        file.SetNode(PinnedNode, obj)
    End Sub

    ' A carried copy (SIBLING-INVOCATION rule 7): <name>.carried beside the exe marks a private
    ' copy that is never an installation. Its content is not read.
    Public Shared Function IsCarried(exePath As String) As Boolean
        Try
            Dim dir = Path.GetDirectoryName(exePath)
            If String.IsNullOrEmpty(dir) Then Return False
            Return File.Exists(Path.Combine(dir, Path.GetFileNameWithoutExtension(exePath) & ".carried"))
        Catch
            Return False
        End Try
    End Function

    Private Shared Function IsShimPath(filePath As String) As Boolean
        Dim ext As String = Nothing
        Try
            ext = Path.GetExtension(filePath)
        Catch
            Return False
        End Try
        Return String.Equals(ext, ".cmd", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(ext, ".bat", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(ext, ".ps1", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Shared Function SafeCombine(folder As String, exe As String) As String
        Try
            Return Path.Combine(Environment.ExpandEnvironmentVariables(folder), exe)
        Catch
            Return Nothing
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

' Passive discovery cache without cliVersion (SIBLING-INVOCATION 0.6 section 8 item B.5).
' Reuses cached discovery results across menu opens when catalog keys, pins, and resolved
' file existence/carried state/write times are unchanged, never spawning any probes.
Public NotInheritable Class AssistantDiscoveryCache
    Private ReadOnly _gate As New Object()
    Private _valid As Boolean
    Private _keys As List(Of String)
    Private _pinned As Dictionary(Of String, String)
    Private _results As List(Of FoundAssistant)

    Friend Property FileExistsProbe As Func(Of String, Boolean) = AddressOf File.Exists
    Friend Property FileWriteTimeProbe As Func(Of String, Long) = AddressOf DefaultWriteTimeTicks

    Public Sub Invalidate()
        SyncLock _gate
            _valid = False
            _keys = Nothing
            _pinned = Nothing
            _results = Nothing
        End SyncLock
    End Sub

    Public Function Resolve(assistants As IEnumerable(Of KnownAssistant),
                            pinned As IDictionary(Of String, String),
                            loadSources As Func(Of Dictionary(Of String, String), AssistantSources)) As List(Of FoundAssistant)
        Dim hit As Boolean = False
        Return Resolve(assistants, pinned, loadSources, hit)
    End Function

    Public Function Resolve(assistants As IEnumerable(Of KnownAssistant),
                            pinned As IDictionary(Of String, String),
                            loadSources As Func(Of Dictionary(Of String, String), AssistantSources),
                            ByRef cacheHit As Boolean) As List(Of FoundAssistant)
        Dim list = If(assistants, AssistantFinder.KnownAssistants()).ToList()
        Dim normPinned = NormalizePinned(pinned)
        Dim keys = list.Select(Function(a) If(a?.Key, "").Trim().ToLowerInvariant()).ToList()
        SyncLock _gate
            If _valid AndAlso _keys IsNot Nothing AndAlso _keys.SequenceEqual(keys, StringComparer.Ordinal) AndAlso
               MapsEqual(_pinned, normPinned) AndAlso IsFresh(_results, normPinned) Then
                cacheHit = True
                Return CloneList(_results)
            End If
            Dim src = loadSources.Invoke(New Dictionary(Of String, String)(normPinned, StringComparer.OrdinalIgnoreCase))
            If src.Pinned.Count = 0 AndAlso normPinned.Count > 0 Then
                For Each kv In normPinned
                    src.Pinned(kv.Key) = kv.Value
                Next
            End If
            Dim found = New AssistantFinder(src).FindAll(list)
            _valid = True
            _keys = keys
            _pinned = normPinned
            _results = CloneList(found)
            cacheHit = False
            Return CloneList(found)
        End SyncLock
    End Function

    Private Function IsFresh(results As List(Of FoundAssistant), normPinned As Dictionary(Of String, String)) As Boolean
        If results Is Nothing Then Return False
        Dim exists = If(FileExistsProbe, AddressOf File.Exists)
        Dim mtime = If(FileWriteTimeProbe, AddressOf DefaultWriteTimeTicks)
        For Each f In results
            If f.InUse IsNot Nothing AndAlso String.IsNullOrWhiteSpace(f.InUse.Aumid) Then
                If Not exists(f.InUse.Path) OrElse AssistantFinder.IsCarried(f.InUse.Path) Then Return False
                If mtime(f.InUse.Path) <> f.InUse.ModTimeUtcTicks Then Return False
            End If
            If f.StalePin AndAlso f.Assistant IsNot Nothing Then
                Dim pinPath As String = Nothing
                If normPinned.TryGetValue(f.Assistant.Key.ToLowerInvariant(), pinPath) AndAlso Not String.IsNullOrWhiteSpace(pinPath) Then
                    Try
                        Dim trimmed = pinPath.Trim().Trim(""""c)
                        If Path.IsPathFullyQualified(trimmed) Then
                            Dim full = Path.GetFullPath(trimmed)
                            If exists(full) AndAlso Not AssistantFinder.IsCarried(full) Then Return False
                        End If
                    Catch
                    End Try
                End If
            End If
        Next
        Return True
    End Function

    Private Shared Function DefaultWriteTimeTicks(filePath As String) As Long
        If String.IsNullOrWhiteSpace(filePath) Then Return 0
        Try
            If Not File.Exists(filePath) Then Return 0
            Return File.GetLastWriteTimeUtc(filePath).Ticks
        Catch
            Return 0
        End Try
    End Function

    Private Shared Function NormalizePinned(pinned As IDictionary(Of String, String)) As Dictionary(Of String, String)
        Dim d As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        If pinned Is Nothing Then Return d
        For Each kv In pinned
            Dim k = If(kv.Key, "").Trim().ToLowerInvariant()
            Dim v = If(kv.Value, "").Trim()
            If k.Length > 0 AndAlso v.Length > 0 Then d(k) = v
        Next
        Return d
    End Function

    Private Shared Function MapsEqual(a As Dictionary(Of String, String), b As Dictionary(Of String, String)) As Boolean
        If a Is Nothing OrElse b Is Nothing Then Return False
        If a.Count <> b.Count Then Return False
        For Each kv In a
            Dim bv As String = Nothing
            If Not b.TryGetValue(kv.Key, bv) OrElse Not String.Equals(kv.Value, bv, StringComparison.Ordinal) Then Return False
        Next
        Return True
    End Function

    Private Shared Function CloneList(items As List(Of FoundAssistant)) As List(Of FoundAssistant)
        Return items.Select(Function(f) f.Clone()).ToList()
    End Function
End Class
