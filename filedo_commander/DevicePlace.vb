Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.RegularExpressions
Imports System.Threading

' A published folder of another device in a panel (FILEDO-0452): "\\filedo.places\exchange\<resource id>\<inside>".
' Tabs, history, the path line and ".." work as for the other places (FILEDO-0444). The folder is read through its
' connection inside the panel's timed read, so a device that sleeps or drops gives a plain line in that panel only.
' An outside program only ever gets a temporary copy (IVirtualSource, FILEDO-0432).
Public NotInheritable Class DevicePlace
    Implements IVirtualSource

    Public Const PlacesPrefix As String = "\\filedo.places"
    Public Const Root As String = "\\filedo.places\exchange"
    ' The root above a linked device's folders (FILEDO-1652): "\\filedo.places\linked\<device id>" lists what it offers.
    Public Const ListRoot As String = "\\filedo.places\linked"
    Public Shared ReadOnly Current As New DevicePlace()

    Shared Sub New()
        SyncLock VirtualItems.Sources
            VirtualItems.Sources.Add(Current)
        End SyncLock
    End Sub

    Public Shared Function IsDevicePath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso folder.StartsWith(Root & "\", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function PathOf(resourceId As String, Optional inner As String = "") As String
        Dim p = Root & "\" & resourceId
        Return If(String.IsNullOrEmpty(inner), p, p & "\" & inner.Replace("/"c, "\"c))
    End Function

    ' The folder's resource id and the path inside it ("/" between names, "" at its top).
    Public Shared Function Split(folder As String, ByRef resourceId As String, ByRef inner As String) As Boolean
        resourceId = Nothing
        inner = ""
        If Not IsDevicePath(folder) Then Return False
        Dim rest = folder.Substring(Root.Length + 1).Trim("\"c)
        If rest.Length = 0 Then Return False
        Dim slash = rest.IndexOf("\"c)
        resourceId = If(slash < 0, rest, rest.Substring(0, slash))
        inner = If(slash < 0, "", rest.Substring(slash + 1).Replace("\"c, "/"c))
        Return True
    End Function

    Public Function Owns(folder As String) As Boolean Implements IVirtualSource.Owns
        Return IsDevicePath(folder) OrElse IsListPath(folder)
    End Function

    ' A list of places, not a folder: nothing is written, made, renamed or deleted in it.
    Public Shared Function IsListPath(folder As String) As Boolean
        Return folder IsNot Nothing AndAlso (folder.StartsWith(ListRoot & "\", StringComparison.OrdinalIgnoreCase) OrElse
                                             String.Equals(folder, ListRoot, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Shared Function ListPath(deviceId As String) As String
        Return ListRoot & "\" & deviceId
    End Function

    Private Shared Function DeviceOfList(folder As String) As String
        If Not IsListPath(folder) OrElse folder.Length <= ListRoot.Length Then Return ""
        Return folder.Substring(ListRoot.Length + 1).Split("\"c)(0)
    End Function

    Public Shared Function DriveTypeOf(token As String) As DriveType
        Select Case If(token, "").Trim().ToLowerInvariant()
            Case ExchangeKitResourceDrive.DriveTypeFixed : Return DriveType.Fixed
            Case ExchangeKitResourceDrive.DriveTypeRemovable : Return DriveType.Removable
            Case ExchangeKitResourceDrive.DriveTypeNetwork : Return DriveType.Network
            Case ExchangeKitResourceDrive.DriveTypeCdRom : Return DriveType.CDRom
            Case ExchangeKitResourceDrive.DriveTypeRam : Return DriveType.Ram
            Case Else : Return DriveType.Unknown
        End Select
    End Function

    ' DEVICE-EXCHANGE 1.55 section 78 item JV ordering: 0 = lettered drive, 1 = unlettered whole drive, 2 = shared folder.
    Public Shared Function SortGroupOf(f As DeviceFolder) As Integer
        If f IsNot Nothing AndAlso f.IsDrive Then
            Return If(Not String.IsNullOrEmpty(f.Drive.Letter), 0, 1)
        End If
        Return 2
    End Function

    Private Shared Function SafeCulture(lang As String) As Globalization.CultureInfo
        Try
            Return Globalization.CultureInfo.GetCultureInfo(If(String.IsNullOrWhiteSpace(lang), "en", lang))
        Catch
            Return Globalization.CultureInfo.InvariantCulture
        End Try
    End Function

    Private Shared Function StripRedundantLetter(text As String, letter As String) As String
        Dim t = If(text, "").Trim()
        If String.IsNullOrEmpty(letter) OrElse letter.Length <> 1 Then Return t.TrimEnd("\"c, "/"c)
        Dim upper = letter.ToUpperInvariant()
        If String.Equals(t, upper, StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(t, upper & ":", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(t, upper & ":\", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(t, upper & ":/", StringComparison.OrdinalIgnoreCase) Then
            Return ""
        End If
        If t.StartsWith(upper & ":", StringComparison.OrdinalIgnoreCase) Then
            t = t.Substring(2).TrimStart("\"c, "/"c, " "c)
        End If
        For Each suffix In {" (" & upper & ":)", " (" & upper & ":\)", " (" & upper & ":/)"}
            If t.EndsWith(suffix, StringComparison.OrdinalIgnoreCase) Then
                t = t.Substring(0, t.Length - suffix.Length).TrimEnd()
                Exit For
            End If
        Next
        Return t.TrimEnd("\"c, "/"c)
    End Function

    ' Remote drive display text: "D: sz840gb, 212 GB free of 840 GB" (localized drive.space; avoids duplicate labels).
    Public Shared Function DriveRowText(f As DeviceFolder, Optional lang As String = Nothing, Optional includeSpace As Boolean = True) As String
        If f Is Nothing Then Return ""
        If Not f.IsDrive Then Return If(f.Name, "").TrimEnd("\"c, "/"c)
        Dim effLang = If(String.IsNullOrWhiteSpace(lang), SharedPrefs.Language(), lang)
        Dim letter = If(f.Drive.Letter, "").Trim().ToUpperInvariant()
        Dim volLabel = If(f.Drive.VolumeLabel, "").Trim()
        Dim cleanName = StripRedundantLetter(f.Name, letter)
        Dim label As String
        If cleanName.Length > 0 Then
            label = cleanName
        ElseIf volLabel.Length > 0 Then
            label = volLabel
        Else
            label = CommanderText.T(DriveEntry.KindKey(DriveTypeOf(f.Drive.DriveType)), effLang)
        End If
        Dim head = If(letter.Length = 1, letter & ": " & label, label)
        If includeSpace AndAlso f.Drive.FreeBytes.HasValue AndAlso f.Drive.TotalBytes.HasValue AndAlso f.Drive.TotalBytes.Value > 0L Then
            Dim free = Math.Min(Math.Max(0L, f.Drive.FreeBytes.Value), f.Drive.TotalBytes.Value)
            Dim total = f.Drive.TotalBytes.Value
            Dim culture = SafeCulture(effLang)
            Dim spaceText = String.Format(culture, CommanderText.T("drive.space", effLang),
                                          PanelCounts.SizeText(free, culture), PanelCounts.SizeText(total, culture))
            Return head & ", " & spaceText
        End If
        Return head
    End Function

    ' The rows of a device's list: each offered storage under a name that is a plain, unique file name ("C:" is "C").
    Private Shared Function ListRows(deviceId As String) As List(Of Tuple(Of String, DeviceFolder))
        Dim rows As New List(Of Tuple(Of String, DeviceFolder))()
        Dim taken As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each f In DeviceSessions.FoldersOf(deviceId)
            Dim baseToken = If(f.IsDrive AndAlso Not String.IsNullOrEmpty(f.Drive.Letter) AndAlso f.Drive.Letter.Length = 1,
                               f.Drive.Letter.ToUpperInvariant(),
                               f.Name.TrimEnd("\"c, "/"c, ":"c, " "c, "."c))
            Dim name = String.Join("_", baseToken.Split(Path.GetInvalidFileNameChars()))
            If name.Length = 0 Then name = "_"
            name = DeviceTransfer.FreeName(name, Function(x) taken.Contains(x))
            taken.Add(name)
            rows.Add(Tuple.Create(name, f))
        Next
        Return rows
    End Function

    ' A list row's path ("<list>\<row>[\inside]") is the folder behind it; every other path stays as it is.
    Public Shared Function Resolve(folder As String) As String
        If Not IsListPath(folder) OrElse folder.Length <= ListRoot.Length Then Return folder
        Dim parts = folder.Substring(ListRoot.Length + 1).Split({"\"c}, 3, StringSplitOptions.RemoveEmptyEntries)
        If parts.Length < 2 Then Return folder
        Dim row = ListRows(parts(0)).FirstOrDefault(Function(r) String.Equals(r.Item1, parts(1), StringComparison.OrdinalIgnoreCase))
        If row Is Nothing Then Return folder
        Return PathOf(row.Item2.ResourceId, If(parts.Length > 2, parts(2), ""))
    End Function

    ' ".." from the top of a linked device's folder leads back to its list; cursor gets the row left.
    Public Shared Function ListAbove(folder As String, ByRef cursor As String) As String
        cursor = Nothing
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) OrElse inner.Length > 0 Then Return Nothing
        Dim f = DeviceSessions.FolderOf(id)
        If f Is Nothing OrElse LinkedDevices.Find(f.DeviceId) Is Nothing Then Return Nothing
        cursor = ListRows(f.DeviceId).FirstOrDefault(Function(r) r.Item2.ResourceId = id)?.Item1
        Return ListPath(f.DeviceId)
    End Function

    ' Builds the panel rows for a device's offered-storage list from the already-cached folder list.
    Friend Shared Function BuildListResult(folder As String, elapsed As TimeSpan) As FolderReader.Result
        Dim items As New List(Of PanelItem)()
        Dim deviceId = DeviceOfList(folder)
        If deviceId.Length = 0 Then Return New FolderReader.Result(folder, items, 3, elapsed)
        For Each row In ListRows(deviceId)
            Dim f = row.Item2
            items.Add(New PanelItem(row.Item1, 0, DateTime.MinValue, True, FileAttributes.Directory) With {
                .RemoteResourceId = f.ResourceId,
                .SortGroup = SortGroupOf(f),
                .SortKey = If(f.IsDrive AndAlso Not String.IsNullOrEmpty(f.Drive.Letter), f.Drive.Letter, Nothing),
                .RemoteDriveType = If(f.IsDrive, CType(DriveTypeOf(f.Drive.DriveType), DriveType?), Nothing),
                .DisplayName = If(f.IsDrive, DriveRowText(f), Nothing)
            })
        Next
        Return New FolderReader.Result(folder, items, 0, elapsed)
    End Function

    ' The list of what a device offers; no "..", it is a root.
    Private Shared Function ReadList(folder As String, token As CancellationToken) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim deviceId = DeviceOfList(folder)
        If deviceId.Length = 0 Then Return New FolderReader.Result(folder, New List(Of PanelItem)(), 3, watch.Elapsed)
        Try
            DeviceSessions.ReadFoldersAsync(token).GetAwaiter().GetResult()
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As DeviceFailure
            If ex.Device.Length = 0 Then ex.Device = If(LinkedDevices.CaptionOf(deviceId), "")
            Return New FolderReader.Result(folder, New List(Of PanelItem)(), 2, watch.Elapsed) With {.Problem = ex.Words(Nothing)}
        End Try
        Return BuildListResult(folder, watch.Elapsed)
    End Function

    Public Shared Function IsPlacePath(path As String) As Boolean
        If String.IsNullOrEmpty(path) Then Return False
        Dim p = path.Trim()
        If p.Length < PlacesPrefix.Length Then Return False
        Dim starts = p.StartsWith("\\filedo.places", StringComparison.OrdinalIgnoreCase) OrElse
                     p.StartsWith("//filedo.places", StringComparison.OrdinalIgnoreCase)
        If Not starts Then Return False
        If p.Length = PlacesPrefix.Length Then Return True
        Dim sep = p(PlacesPrefix.Length)
        Return sep = "\"c OrElse sep = "/"c
    End Function

    ' The device's name and the folder's, as every line shows them (FILEDO-1863): never an internal id.
    Public Shared Function Caption(folder As String, Optional lang As String = Nothing) As String
        If Not IsListPath(folder) AndAlso Not IsDevicePath(folder) Then Return If(folder, "")
        Return String.Join(" \ ", Parts(folder, lang).Select(Function(p) p.Item1))
    End Function

    ' Drive-bar text for a device place: keeps the full remote drive wording (letter, label, space) even in subfolders.
    Public Shared Function DriveBarText(folder As String, Optional lang As String = Nothing) As String
        If IsListPath(folder) Then Return Caption(folder, lang)
        If IsDevicePath(folder) Then
            Dim id As String = Nothing, inner As String = Nothing
            If Split(folder, id, inner) Then
                Dim f = DeviceSessions.FolderOf(id)
                If f IsNot Nothing AndAlso f.IsDrive Then
                    Dim devLabel = If(LinkedDevices.CaptionOf(f.DeviceId), f.DeviceName)
                    Dim driveLabel = DriveRowText(f, lang)
                    Return If(Not String.IsNullOrWhiteSpace(devLabel), devLabel & " \ " & driveLabel, driveLabel)
                End If
            End If
        End If
        Return Caption(folder, lang)
    End Function

    ' Human-readable place path for dialogs and editable destination boxes: "W25 > C > Downloads".
    Public Shared Function DisplayPath(folder As String, Optional lang As String = Nothing) As String
        If String.IsNullOrEmpty(folder) Then Return ""
        If Not IsPlacePath(folder) Then Return folder
        Dim norm = folder.Trim().Replace("/"c, "\"c)
        Dim unknown = ExchangeTexts.T("exch.devices", lang)
        If IsListPath(norm) Then
            Dim deviceId = DeviceOfList(norm)
            Dim linked = LinkedDevices.CaptionOf(deviceId)
            If Not String.IsNullOrWhiteSpace(linked) Then Return linked
            Dim devName = DeviceSessions.FoldersOf(deviceId).FirstOrDefault()?.DeviceName
            Return If(Not String.IsNullOrWhiteSpace(devName), devName, unknown)
        End If
        If IsDevicePath(norm) Then
            Dim id As String = Nothing, inner As String = Nothing
            If Not Split(norm, id, inner) Then Return unknown
            Dim segs As New List(Of String)()
            Dim f = DeviceSessions.FolderOf(id)
            If f Is Nothing Then
                segs.Add(unknown)
            Else
                Dim linked = LinkedDevices.CaptionOf(f.DeviceId)
                Dim devLabel = If(Not String.IsNullOrWhiteSpace(linked), linked, If(Not String.IsNullOrWhiteSpace(f.DeviceName), f.DeviceName, unknown))
                segs.Add(devLabel)
                Dim folderLabel = If(f.IsDrive, DriveRowText(f, lang, includeSpace:=False), f.Name.TrimEnd("\"c, "/"c, ":"c))
                If folderLabel.Length = 0 Then folderLabel = f.Name.TrimEnd("\"c, "/"c)
                If folderLabel.Length > 0 Then segs.Add(folderLabel)
            End If
            For Each segment In inner.Split({"/"c}, StringSplitOptions.RemoveEmptyEntries)
                segs.Add(segment)
            Next
            Return String.Join(" > ", segs)
        End If
        If AddonPlace.IsAddonPath(norm) Then
            Dim id As String = Nothing, inner As String = Nothing
            If Not AddonPlace.Split(norm, id, inner) Then Return unknown
            Dim segs As New List(Of String)()
            Dim hostDef = AddonRegistry.HostOf(id)?.Definition
            Dim label As String
            If hostDef IsNot Nothing Then
                label = If(Not String.IsNullOrWhiteSpace(hostDef.PlaceLabel), hostDef.PlaceLabel, hostDef.Name)
            ElseIf String.Equals(id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) Then
                label = CommanderText.T("phone.drive", lang)
            Else
                label = id
            End If
            segs.Add(If(Not String.IsNullOrWhiteSpace(label), label, id))
            For Each segment In inner.Split({"/"c, "\"c}, StringSplitOptions.RemoveEmptyEntries)
                segs.Add(segment)
            Next
            Return String.Join(" > ", segs)
        End If
        If NetworkDevices.IsDevicesPath(norm) Then
            Dim segs As New List(Of String) From {CommanderText.T("net.place", lang)}
            For Each segment In NetworkDevices.SegmentsOf(norm)
                If segment.Length > 0 Then segs.Add(segment)
            Next
            Return String.Join(" > ", segs)
        End If
        Return unknown
    End Function

    ' Replaces any embedded \\filedo.places\... address inside dialog or result text with DisplayPath.
    Public Shared Function SanitizeText(text As String, Optional lang As String = Nothing) As String
        If String.IsNullOrEmpty(text) OrElse text.IndexOf("filedo.places", StringComparison.OrdinalIgnoreCase) < 0 Then Return text
        If IsPlacePath(text) AndAlso Not text.Contains(vbLf) AndAlso Not text.Contains(vbCr) Then
            Return DisplayPath(text, lang)
        End If
        Dim result = Regex.Replace(text, "(?:\\\\|//)filedo\.places(?:[\\/][^\s""<>|\r\n]+)*",
            Function(m As Match) As String
                Dim token = m.Value
                Dim suffix = ""
                While token.Length > PlacesPrefix.Length
                    Dim last = token(token.Length - 1)
                    If last = "?"c OrElse last = ":"c OrElse last = "."c OrElse last = ","c OrElse last = ";"c OrElse last = ")"c OrElse last = "]"c Then
                        suffix = last & suffix
                        token = token.Substring(0, token.Length - 1)
                    Else
                        Exit While
                    End If
                End While
                Return DisplayPath(token, lang) & suffix
            End Function, RegexOptions.IgnoreCase)
        If result.IndexOf("filedo.places", StringComparison.OrdinalIgnoreCase) >= 0 Then
            result = Regex.Replace(result, "filedo\.places", ExchangeTexts.T("exch.devices", lang), RegexOptions.IgnoreCase)
        End If
        Return result
    End Function

    ' Parses a displayed remote place ("W25 > C > Downloads", "W25 \ C: \ Downloads", or raw internal path) back to internal form.
    Public Shared Function TryParseDisplay(typed As String, ByRef resolved As String, Optional lang As String = Nothing) As Boolean
        resolved = Nothing
        If typed Is Nothing Then Return False
        Dim t = typed.Trim().Trim(""""c).Trim()
        If t.Length = 0 Then Return False
        If IsPlacePath(t) Then
            Dim norm = t.Replace("/"c, "\"c)
            If IsDevicePath(norm) Then
                Dim id As String = Nothing, inner As String = Nothing
                If Not Split(norm, id, inner) Then Return False
                Dim cleanInner As String
                Try
                    cleanInner = DevicePaths.Clean(inner)
                Catch ex As DeviceFailure
                    Return False
                End Try
                resolved = PathOf(id, cleanInner)
                Return True
            End If
            If IsListPath(norm) Then
                resolved = Resolve(norm)
                Return True
            End If
            If AddonPlace.IsAddonPath(norm) OrElse NetworkDevices.IsDevicesPath(norm) Then
                resolved = norm
                Return True
            End If
            Return False
        End If
        Dim segments As List(Of String)
        If t.Contains(">"c) Then
            segments = t.Split(">"c).Select(Function(s) s.Trim()).Where(Function(s) s.Length > 0).ToList()
        ElseIf t.Contains(" \ ", StringComparison.Ordinal) Then
            segments = t.Split({" \ "}, StringSplitOptions.RemoveEmptyEntries).Select(Function(s) s.Trim()).Where(Function(s) s.Length > 0).ToList()
        Else
            Return False
        End If
        If segments.Count < 2 Then Return False
        Dim devPart = segments(0)
        Dim folderPart = segments(1)

        ' Match 1: linked device published folders.
        Dim allFolders = DeviceSessions.Folders()
        Dim devFolders = allFolders.Where(
            Function(f)
                Dim linked = LinkedDevices.CaptionOf(f.DeviceId)
                Dim shown = If(Not String.IsNullOrWhiteSpace(linked), linked, f.DeviceName)
                Return String.Equals(shown, devPart, StringComparison.CurrentCultureIgnoreCase)
            End Function).ToList()
        If devFolders.Count = 0 Then
            Dim byName = allFolders.Where(Function(f) String.Equals(f.DeviceName, devPart, StringComparison.CurrentCultureIgnoreCase)).ToList()
            If byName.Select(Function(f) f.DeviceId).Distinct(StringComparer.Ordinal).Count() = 1 Then
                devFolders = byName
            End If
        End If
        If devFolders.Count > 0 Then
            Dim matched = devFolders.FirstOrDefault(Function(f) f.IsDrive AndAlso String.Equals(DriveRowText(f, lang, True), folderPart, StringComparison.CurrentCultureIgnoreCase))
            If matched Is Nothing Then
                matched = devFolders.FirstOrDefault(Function(f) f.IsDrive AndAlso String.Equals(DriveRowText(f, lang, False), folderPart, StringComparison.CurrentCultureIgnoreCase))
            End If
            If matched Is Nothing Then
                matched = devFolders.FirstOrDefault(Function(f) String.Equals(f.Name.TrimEnd("\"c, "/"c), folderPart, StringComparison.CurrentCultureIgnoreCase))
            End If
            If matched Is Nothing Then
                matched = devFolders.FirstOrDefault(Function(f) String.Equals(f.Name.TrimEnd("\"c, "/"c, ":"c), folderPart, StringComparison.CurrentCultureIgnoreCase))
            End If
            If matched Is Nothing Then
                matched = devFolders.FirstOrDefault(
                    Function(f)
                        If Not f.IsDrive OrElse String.IsNullOrEmpty(f.Drive.Letter) OrElse f.Drive.Letter.Length <> 1 Then Return False
                        Dim l = f.Drive.Letter
                        Return String.Equals(folderPart, l, StringComparison.OrdinalIgnoreCase) OrElse
                               String.Equals(folderPart, l & ":", StringComparison.OrdinalIgnoreCase) OrElse
                               folderPart.StartsWith(l & ": ", StringComparison.OrdinalIgnoreCase)
                    End Function)
            End If
            If matched Is Nothing Then
                Dim devId = devFolders(0).DeviceId
                Dim row = ListRows(devId).FirstOrDefault(Function(r) String.Equals(r.Item1, folderPart, StringComparison.OrdinalIgnoreCase))
                If row IsNot Nothing Then matched = row.Item2
            End If
            If matched IsNot Nothing Then
                Dim innerParts As New List(Of String)()
                For Each seg In segments.Skip(2)
                    For Each subSeg In seg.Split({"\"c, "/"c}, StringSplitOptions.RemoveEmptyEntries)
                        innerParts.Add(subSeg.Trim())
                    Next
                Next
                Dim cleanInner As String
                Try
                    cleanInner = DevicePaths.Clean(String.Join("/", innerParts))
                Catch ex As DeviceFailure
                    Return False
                End Try
                resolved = PathOf(matched.ResourceId, cleanInner)
                Return True
            End If
        End If

        ' Match 2: place add-ons and built-in phone.
        Dim matchedAddonId As String = Nothing
        For Each def In AddonRegistry.ByKind(AddonKind.Place)
            If String.Equals(def.PlaceLabel, devPart, StringComparison.CurrentCultureIgnoreCase) OrElse
               String.Equals(def.Name, devPart, StringComparison.CurrentCultureIgnoreCase) OrElse
               String.Equals(def.Id, devPart, StringComparison.OrdinalIgnoreCase) Then
                matchedAddonId = def.Id
                Exit For
            End If
        Next
        If matchedAddonId Is Nothing AndAlso
           (String.Equals(devPart, CommanderText.T("phone.drive", lang), StringComparison.CurrentCultureIgnoreCase) OrElse
            String.Equals(devPart, CommanderText.T("phone.drive", "en"), StringComparison.CurrentCultureIgnoreCase) OrElse
            String.Equals(devPart, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase)) Then
            matchedAddonId = PhoneAddon.AddonId
        End If
        If matchedAddonId IsNot Nothing Then
            Dim innerParts As New List(Of String)()
            For Each seg In segments.Skip(1)
                For Each subSeg In seg.Split({"\"c, "/"c}, StringSplitOptions.RemoveEmptyEntries)
                    innerParts.Add(subSeg.Trim())
                Next
            Next
            Dim cleanInner As String
            Try
                cleanInner = DevicePaths.Clean(String.Join("/", innerParts))
            Catch ex As DeviceFailure
                Return False
            End Try
            resolved = AddonPlace.PathOf(matchedAddonId, cleanInner)
            Return True
        End If

        ' Match 3: network devices place.
        If String.Equals(devPart, CommanderText.T("net.place", lang), StringComparison.CurrentCultureIgnoreCase) OrElse
           String.Equals(devPart, CommanderText.T("net.place", "en"), StringComparison.CurrentCultureIgnoreCase) Then
            Dim rest = segments.Skip(1).SelectMany(Function(s) s.Split({"\"c, "/"c}, StringSplitOptions.RemoveEmptyEntries)).ToList()
            If rest.Any(Function(r) r = ".." OrElse r = ".") Then Return False
            resolved = NetworkDevices.Root & "\" & String.Join("\", rest)
            Return True
        End If

        Return False
    End Function

    ' Resolves a typed destination from an editable dialog box, accepting displayed remote forms and preserving initialInternal.
    Public Shared Function ResolveDestination(currentFolder As String, typed As String,
                                              Optional initialInternal As String = Nothing,
                                              Optional lang As String = Nothing) As String
        If typed Is Nothing Then Return Nothing
        Dim t = typed.Trim().Trim(""""c).Trim()
        If t.Length = 0 Then Return Nothing
        If Not String.IsNullOrEmpty(initialInternal) AndAlso IsPlacePath(initialInternal) AndAlso
           String.Equals(t, DisplayPath(initialInternal, lang), StringComparison.CurrentCultureIgnoreCase) Then
            Return initialInternal
        End If
        Dim parsed As String = Nothing
        If TryParseDisplay(t, parsed, lang) Then Return parsed
        If t.Contains(">"c) Then Return Nothing
        If IsDevicePath(currentFolder) AndAlso Not Path.IsPathRooted(t) Then
            Dim curId As String = Nothing, curInner As String = Nothing
            If Not Split(currentFolder, curId, curInner) Then Return Nothing
            Try
                Return PathOf(curId, DevicePaths.Join(curInner, t))
            Catch ex As DeviceFailure
                Return Nothing
            End Try
        End If
        Return CommanderWindow.ResolveFolder(currentFolder, t)
    End Function

    ' The path line's parts of a device place: what each shows and where it leads.
    Public Shared Function Parts(folder As String, Optional lang As String = Nothing) As List(Of Tuple(Of String, String))
        Dim result As New List(Of Tuple(Of String, String))()
        Dim unknown = ExchangeTexts.T("exch.devices", lang)
        If IsListPath(folder) Then
            Dim deviceId = DeviceOfList(folder)
            result.Add(Tuple.Create(If(LinkedDevices.CaptionOf(deviceId), If(DeviceSessions.FoldersOf(deviceId).FirstOrDefault()?.DeviceName, unknown)), folder))
            Return result
        End If
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return result
        Dim f = DeviceSessions.FolderOf(id)
        If f Is Nothing Then
            result.Add(Tuple.Create(unknown, PathOf(id)))
        Else
            Dim linked = LinkedDevices.CaptionOf(f.DeviceId)
            result.Add(Tuple.Create(If(linked, f.DeviceName), If(linked Is Nothing, PathOf(id), ListPath(f.DeviceId))))
            result.Add(Tuple.Create(If(f.IsDrive, DriveRowText(f, lang, includeSpace:=False), f.Name.TrimEnd("\"c, "/"c)), PathOf(id)))
        End If
        Dim at = ""
        For Each segment In inner.Split({"/"c}, StringSplitOptions.RemoveEmptyEntries)
            at = If(at.Length = 0, segment, at & "/" & segment)
            result.Add(Tuple.Create(segment, PathOf(id, at)))
        Next
        Return result
    End Function

    ' The linked device a place belongs to; Nothing when it is no device place or the folder is not known.
    Public Shared Function DeviceIdOf(folder As String) As String
        If IsListPath(folder) Then Return DeviceOfList(folder)
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return Nothing
        Return DeviceSessions.FolderOf(id)?.DeviceId
    End Function

    Public Shared Function Read(folder As String, token As CancellationToken) As FolderReader.Result
        If IsListPath(folder) Then Return ReadList(folder, token)
        Dim watch = Stopwatch.StartNew()
        Dim items As New List(Of PanelItem)() From {PanelItem.Parent()}
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return New FolderReader.Result(folder, items, 3, watch.Elapsed)
        Try
            Dim rows = DeviceSessions.Run(id, Function(c) c.List(inner), token)
            For Each r In rows
                items.Add(New PanelItem(r.Name, r.Size, r.Modified, r.IsFolder, If(r.IsFolder, FileAttributes.Directory, FileAttributes.Normal)))
            Next
            Return New FolderReader.Result(folder, items, 0, watch.Elapsed)
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Return Nothing
        Catch ex As DeviceFailure
            Return New FolderReader.Result(folder, items, 2, watch.Elapsed) With {
                .Problem = ex.Words(Nothing),
                .NeedsPin = ex.Kind = DeviceFailureKind.PinNeeded OrElse ex.Kind = DeviceFailureKind.WrongPin
            }
        End Try
    End Function

    ' One item into target (a file, or a folder with what it holds); the copy's path, or Nothing.
    Public Function CopyOut(folder As String, name As String, target As String) As String Implements IVirtualSource.CopyOut
        Dim id As String = Nothing, inner As String = Nothing
        If Not Split(folder, id, inner) Then Return Nothing
        Dim transfer As New DeviceTransfer()
        Dim ok = transfer.CopyOut(id, inner, {name}, target, False, CancellationToken.None)
        Dim local = Path.Combine(target, name)
        If Not ok Then Throw New IOException(String.Join("; ", transfer.Problems))
        Return If(File.Exists(local) OrElse Directory.Exists(local), local, Nothing)
    End Function
End Class

' Structured record of one failed file inside a DeviceTransfer, carrying retry coordinates for both ends.
Public NotInheritable Class DeviceTransferFailure
    Public Property RelativePath As String = ""
    Public Property Reason As String = ""
    Public Property Kind As DeviceFailureKind = DeviceFailureKind.Failed
    Public Property Failure As DeviceFailure
    Public Property SourceResourceId As String = ""
    Public Property SourcePath As String = ""
    Public Property TargetResourceId As String = ""
    Public Property TargetPath As String = ""
    Public Property Move As Boolean
    Public Property ExpectedBytes As Long
End Class

' A copy or a move between a device folder and a folder of this PC, as one job: file by file with byte progress and
' a stop. A file arrives under a fresh temporary name per attempt and takes its own only when whole, next to what is
' there (a clash keeps both: "name (2).ext"); a moved item's source goes only after the whole item arrived. Transient
' peer or transport failures retry up to MaxTransferAttempts with a forced reconnect before the final attempt.
Public NotInheritable Class DeviceTransfer
    Public Const PartSuffix As String = ".filedo-part"
    Public Const MaxTransferAttempts As Integer = 3

    ' Bounded backoff between retry attempts (ms): 250 ms after attempt 1, 1000 ms after attempt 2.
    Friend Shared Property RetryDelay As Action(Of Integer, CancellationToken) =
        Sub(attempt As Integer, token As CancellationToken)
            token.ThrowIfCancellationRequested()
            Dim ms = If(attempt <= 1, 250, 1000)
            If token.WaitHandle.WaitOne(ms) Then token.ThrowIfCancellationRequested()
        End Sub

    Public Property Done As Integer
    Public Property Total As Integer
    Public Property BytesDone As Long
    Public Property BytesTotal As Long
    Public ReadOnly Property Progress As New TransferProgressModel()
    Friend Property FilesTarget As JobFiles
    Public ReadOnly Property Problems As New List(Of String)()
    Public ReadOnly Property Copied As New List(Of String)()
    Public ReadOnly Property Unfinished As New List(Of String)()
    Public ReadOnly Property Failures As New List(Of DeviceTransferFailure)()
    ' The connection ended the job (its plain words are the first problem).
    Public Property Broke As DeviceFailure
    ' The files arrived, but the device they went to did not keep their dates; not a failure (FILEDO-2060).
    Public Property DatesNotKept As Boolean
    Public Property DatesNotKeptOn As String = ""
    Public Event Progressed As EventHandler

    Public Property Clock As Func(Of DateTime)
        Get
            Return Progress.Clock
        End Get
        Set(value As Func(Of DateTime))
            Progress.Clock = If(value, Function() DateTime.UtcNow)
        End Set
    End Property

    Public ReadOnly Property Percent As Integer
        Get
            Return Progress.Percent
        End Get
    End Property

    Public ReadOnly Property SpeedBps As Double
        Get
            Return Progress.SpeedBps
        End Get
    End Property

    Public ReadOnly Property SecondsLeft As Double
        Get
            Return Progress.SecondsLeft
        End Get
    End Property

    Public ReadOnly Property Phase As TransferPhase
        Get
            Return Progress.Phase
        End Get
    End Property

    Public ReadOnly Property PhaseKey As String
        Get
            Return Progress.PhaseKey
        End Get
    End Property

    Friend Sub SyncFromProgress()
        Done = Progress.DoneFiles
        Total = Progress.TotalFiles
        BytesDone = Progress.BytesDone
        BytesTotal = Progress.BytesTotal
    End Sub

    Friend Sub Tick()
        RaiseEvent Progressed(Me, EventArgs.Empty)
    End Sub

    ' "name (2).ext" .. the first name free by exists.
    Public Shared Function FreeName(name As String, exists As Func(Of String, Boolean)) As String
        If Not exists(name) Then Return name
        Dim stem = Path.GetFileNameWithoutExtension(name)
        Dim ext = Path.GetExtension(name)
        For n = 2 To 9999
            Dim candidate = stem & " (" & n & ")" & ext
            If Not exists(candidate) Then Return candidate
        Next
        Return stem & " (" & Guid.NewGuid().ToString("N").Substring(0, 6) & ")" & ext
    End Function

    Friend Sub NoteDatesNotKept(targetResourceId As String)
        DatesNotKeptOn = If(DeviceSessions.FolderOf(targetResourceId)?.DeviceName, "")
        DatesNotKept = True
    End Sub

    ' SFTP carries whole 32-bit seconds since 1970 and FAT keeps two-second steps.
    Friend Shared Function DateFits(utc As DateTime) As Boolean
        Return utc > DateTime.UnixEpoch AndAlso utc.Year < 2106
    End Function

    Friend Shared Function SameDate(modified As DateTime, wantedUtc As DateTime) As Boolean
        Return (modified.ToUniversalTime() - wantedUtc).Duration() <= TimeSpan.FromSeconds(2)
    End Function

    ' Gives a received file its original's date; a disk that refuses it keeps the file as it is.
    Friend Shared Sub StampLocal(filePath As String, modified As DateTime)
        Dim utc = modified.ToUniversalTime()
        If Not DateFits(utc) Then Return
        Try
            File.SetLastWriteTimeUtc(filePath, utc)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub

    Private Function Stop_(failure As DeviceFailure, items As IEnumerable(Of String)) As Boolean
        Progress.Finish(False)
        Broke = failure
        Problems.Add(failure.Words(Nothing))
        Unfinished.AddRange(items)
        Return False
    End Function

    ' Display path of an entry relative to the transfer base folder (forward slashes).
    Friend Shared Function RelativeDisplayPath(baseInner As String, fullEntry As String) As String
        Dim cleanBase = DevicePaths.Clean(baseInner)
        Dim cleanEntry = DevicePaths.Clean(fullEntry)
        If cleanBase.Length > 0 AndAlso cleanEntry.StartsWith(cleanBase & "/", StringComparison.OrdinalIgnoreCase) Then
            Return cleanEntry.Substring(cleanBase.Length + 1)
        End If
        Return cleanEntry
    End Function

    ' Maps local I/O errors into DeviceFailureKind so disk-full and permission refusals never retry.
    Friend Shared Function ClassifyLocalIo(ex As Exception) As DeviceFailure
        If TypeOf ex Is UnauthorizedAccessException Then Return New DeviceFailure(DeviceFailureKind.Denied, ex.Message, ex)
        If TypeOf ex Is IOException AndAlso (ex.HResult = &H80070070 OrElse ex.HResult = &H80070027) Then
            Return New DeviceFailure(DeviceFailureKind.NoSpace, ex.Message, ex)
        End If
        Return New DeviceFailure(DeviceFailureKind.Failed, ex.Message, ex)
    End Function

    Friend Sub RecordFileFailure(relativePath As String, failure As DeviceFailure,
                                 sourceResourceId As String, sourcePath As String,
                                 targetResourceId As String, targetPath As String,
                                 move As Boolean, expectedBytes As Long,
                                 Optional addProblemAndUnfinished As Boolean = True)
        Dim reason = failure.Words(Nothing)
        Failures.Add(New DeviceTransferFailure With {
            .RelativePath = relativePath,
            .Reason = reason,
            .Kind = failure.Kind,
            .Failure = failure,
            .SourceResourceId = If(sourceResourceId, ""),
            .SourcePath = If(sourcePath, ""),
            .TargetResourceId = If(targetResourceId, ""),
            .TargetPath = If(targetPath, ""),
            .Move = move,
            .ExpectedBytes = expectedBytes
        })
        If addProblemAndUnfinished Then
            Problems.Add(relativePath & ": " & reason)
            If Not Unfinished.Contains(relativePath) Then Unfinished.Add(relativePath)
        End If
    End Sub

    ' An SFTP filename must also be a single usable Windows filename before it can become a local path.
    Friend Shared Function LocalName(name As String) As String
        If String.IsNullOrEmpty(name) OrElse name = "." OrElse name = ".." OrElse
           name.IndexOfAny(Path.GetInvalidFileNameChars()) >= 0 OrElse name.EndsWith(".", StringComparison.Ordinal) OrElse
           name.EndsWith(" ", StringComparison.Ordinal) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        Dim stem = name.Split("."c)(0).TrimEnd().ToUpperInvariant()
        If stem = "CON" OrElse stem = "PRN" OrElse stem = "AUX" OrElse stem = "NUL" OrElse
           (stem.Length = 4 AndAlso (stem.StartsWith("COM", StringComparison.Ordinal) OrElse stem.StartsWith("LPT", StringComparison.Ordinal)) AndAlso
            "123456789¹²³".Contains(stem(3))) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        Return name
    End Function

    ' Out of the device folder into destination (made when missing).
    Public Function CopyOut(resourceId As String, inner As String, names As IList(Of String), destination As String,
                            move As Boolean, token As CancellationToken, Optional receive As Func(Of String, Boolean) = Nothing) As Boolean
        Dim plans As New List(Of Tuple(Of String, List(Of Tuple(Of String, String, Long, DateTime)), List(Of String), Boolean))()
        Dim missingCount = 0
        Try
            Directory.CreateDirectory(destination)
            Dim here = DeviceSessions.Run(resourceId, Function(c) c.List(inner), token)
            For Each n In names
                token.ThrowIfCancellationRequested()
                Dim item = here.FirstOrDefault(Function(i) String.Equals(i.Name, n, StringComparison.Ordinal))
                If item Is Nothing Then
                    missingCount += 1
                    RecordFileFailure(n, New DeviceFailure(DeviceFailureKind.NotFound), resourceId, DevicePaths.Join(inner, n),
                                      "", Path.Combine(destination, n), move, 0)
                    Continue For
                End If
                LocalName(n)
                Dim files As New List(Of Tuple(Of String, String, Long, DateTime))()
                Dim folders As New List(Of String)()
                Dim entry = DevicePaths.Join(inner, n)
                If item.IsFolder Then
                    Dim local = Path.Combine(destination, n)
                    folders.Add(local)
                    Walk(resourceId, entry, local, files, folders, token)
                Else
                    files.Add(Tuple.Create(entry, Path.Combine(destination, n), item.Size, item.Modified))
                End If
                plans.Add(Tuple.Create(n, files, folders, item.IsFolder))
            Next
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Unfinished.AddRange(names.Where(Function(n) Not Unfinished.Contains(n)))
            Return False
        Catch ex As DeviceFailure
            Return Stop_(ex, names.Where(Function(n) Not Unfinished.Contains(n)))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return Stop_(ClassifyLocalIo(ex), names.Where(Function(n) Not Unfinished.Contains(n)))
        End Try
        Progress.BeginPlan(plans.Sum(Function(p) p.Item2.Count) + missingCount, plans.Sum(Function(p) p.Item2.Sum(Function(f) f.Item3)), 1)
        SyncFromProgress()
        Tick()
        For i = 0 To plans.Count - 1
            Dim plan = plans(i)
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.Item1))
                Progress.Finish(False)
                Return False
            End If
            Dim whole = True
            Dim planFailedFile = False
            Dim fileIndex = 0
            Try
                For Each folder In plan.Item3
                    Directory.CreateDirectory(folder)
                    If (File.GetAttributes(folder) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                Next
                For fileIndex = 0 To plan.Item2.Count - 1
                    If token.IsCancellationRequested Then Exit For
                    Dim f = plan.Item2(fileIndex)
                    If Not Fetch(resourceId, inner, f.Item1, f.Item2, f.Item3, f.Item4, move, token) Then
                        whole = False
                        planFailedFile = True
                    End If
                Next
                ' A bridge to another virtual place may delete the source only after that place accepted the whole item.
                If whole AndAlso Not token.IsCancellationRequested AndAlso receive IsNot Nothing Then
                    whole = receive(Path.Combine(destination, plan.Item1))
                End If
            Catch ex As DeviceFailure When ex.IsSessionFatal
                For r = fileIndex To plan.Item2.Count - 1
                    Dim rf = plan.Item2(r)
                    RecordFileFailure(RelativeDisplayPath(inner, rf.Item1), ex, resourceId, rf.Item1, "", rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                Next
                For pIdx = i + 1 To plans.Count - 1
                    For Each rf In plans(pIdx).Item2
                        RecordFileFailure(RelativeDisplayPath(inner, rf.Item1), ex, resourceId, rf.Item1, "", rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                    Next
                Next
                Return Stop_(ex, plans.Skip(i).Select(Function(p) p.Item1))
            Catch ex As DeviceFailure
                Problems.Add(plan.Item1 & ": " & ex.Words(Nothing))
                whole = False
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Problems.Add(plan.Item1 & ": " & ClassifyLocalIo(ex).Words(Nothing))
                whole = False
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                whole = False
            End Try
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) p.Item1))
                Return False
            End If
            If Not whole Then
                If Not planFailedFile Then Unfinished.Add(plan.Item1)
                Continue For
            End If
            If move Then
                Try
                    ' Delete only the entries copied by this job. A newly arrived file keeps its folder from being removed.
                    For Each f In plan.Item2
                        DeleteOne(resourceId, f.Item1, False, token)
                    Next
                    For Each folder In plan.Item3.AsEnumerable().Reverse()
                        DeleteOne(resourceId, DevicePaths.Join(inner, Path.GetRelativePath(destination, folder)), True, token)
                    Next
                Catch ex As DeviceFailure
                    Problems.Add(plan.Item1 & ": " & ex.Words(Nothing))
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    Problems.Add(plan.Item1 & ": " & ClassifyLocalIo(ex).Words(Nothing))
                End Try
            End If
        Next
        Dim allOk = Problems.Count = 0 AndAlso Unfinished.Count = 0 AndAlso Failures.Count = 0
        Progress.Finish(allOk)
        SyncFromProgress()
        Tick()
        Return allOk
    End Function

    Private Sub Walk(resourceId As String, entry As String, local As String, files As List(Of Tuple(Of String, String, Long, DateTime)),
                     folders As List(Of String), token As CancellationToken)
        For Each r In DeviceSessions.Run(resourceId, Function(c) c.List(entry), token)
            token.ThrowIfCancellationRequested()
            LocalName(r.Name)
            Dim child = DevicePaths.Join(entry, r.Name)
            If r.IsFolder Then
                folders.Add(Path.Combine(local, r.Name))
                Walk(resourceId, child, Path.Combine(local, r.Name), files, folders, token)
            Else
                files.Add(Tuple.Create(child, Path.Combine(local, r.Name), r.Size, r.Modified))
            End If
        Next
    End Sub

    Friend Shared Sub WalkRemoteEntries(resourceId As String, sourceEntry As String, targetEntry As String,
                                        files As List(Of Tuple(Of String, String, Long, DateTime)), targetFolders As List(Of String),
                                        sourceFolders As List(Of String), token As CancellationToken)
        For Each r In DeviceSessions.Run(resourceId, Function(c) c.List(sourceEntry), token)
            token.ThrowIfCancellationRequested()
            LocalName(r.Name)
            Dim childSrc = DevicePaths.Join(sourceEntry, r.Name)
            Dim childDst = DevicePaths.Join(targetEntry, r.Name)
            If r.IsFolder Then
                sourceFolders.Add(childSrc)
                targetFolders.Add(childDst)
                WalkRemoteEntries(resourceId, childSrc, childDst, files, targetFolders, sourceFolders, token)
            Else
                files.Add(Tuple.Create(childSrc, childDst, r.Size, r.Modified))
            End If
        Next
    End Sub

    ' Adapter wrapping the shared DeviceSessions entry as an IDeviceSessionRunner.
    Private NotInheritable Class SharedDeviceSessionRunner
        Implements IDeviceSessionRunner

        Private ReadOnly _resourceId As String

        Public Sub New(resourceId As String)
            _resourceId = resourceId
        End Sub

        Public Function Run(Of T)(work As Func(Of IDeviceFolderClient, T), token As CancellationToken) As T Implements IDeviceSessionRunner.Run
            Return DeviceSessions.Run(_resourceId, work, token, canRepeat:=False)
        End Function

        Public Function TryOnOpen(work As Action(Of IDeviceFolderClient)) As Boolean Implements IDeviceSessionRunner.TryOnOpen
            Return DeviceSessions.TryOnOpen(_resourceId, work)
        End Function

        Public Sub Drop() Implements IDeviceSessionRunner.Drop
            DeviceSessions.Drop(_resourceId)
        End Sub
    End Class

    Friend Shared Sub DownloadOneToFile(resourceId As String, entry As String, partPath As String, expectedBytes As Long,
                                        onBytes As Action(Of Long), token As CancellationToken)
        DownloadOneToFile(New SharedDeviceSessionRunner(resourceId), entry, partPath, expectedBytes, onBytes, token)
    End Sub

    Friend Shared Sub DownloadOneToFile(runner As IDeviceSessionRunner, entry As String, partPath As String, expectedBytes As Long,
                                        onBytes As Action(Of Long), token As CancellationToken)
        Dim ownsPart = False
        Dim completed = False
        Try
            Using output = New FileStream(partPath, FileMode.CreateNew, FileAccess.Write, FileShare.None)
                ownsPart = True
                runner.Run(Of Boolean)(
                    Function(c)
                        c.Download(entry, output, onBytes, token)
                        Return True
                    End Function, token)
                If output.Length <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            End Using
            token.ThrowIfCancellationRequested()
            completed = True
        Finally
            If ownsPart AndAlso Not completed Then
                Try
                    If File.Exists(partPath) Then File.Delete(partPath)
                Catch
                End Try
            End If
        End Try
    End Sub

    ' Bounded per-file download with a fresh temp name per attempt and forced reconnect before the final attempt.
    Friend Shared Function DownloadWithRetry(resourceId As String, entry As String, targetDir As String, expectedBytes As Long,
                                             onBytes As Action(Of Long), token As CancellationToken,
                                             Optional onAttempt As Action(Of Integer, String) = Nothing) As String
        Return DownloadWithRetry(New SharedDeviceSessionRunner(resourceId), entry, targetDir, expectedBytes, onBytes, token, onAttempt)
    End Function

    Friend Shared Function DownloadWithRetry(pool As DeviceTransferPool, entry As String, targetDir As String, expectedBytes As Long,
                                             onBytes As Action(Of Long), token As CancellationToken,
                                             Optional onAttempt As Action(Of Integer, String) = Nothing) As String
        If pool Is Nothing Then Throw New ArgumentNullException(NameOf(pool))
        Using lease = pool.Acquire(token)
            Return DownloadWithRetry(lease, entry, targetDir, expectedBytes, onBytes, token, onAttempt)
        End Using
    End Function

    Friend Shared Function DownloadWithRetry(runner As IDeviceSessionRunner, entry As String, targetDir As String, expectedBytes As Long,
                                             onBytes As Action(Of Long), token As CancellationToken,
                                             Optional onAttempt As Action(Of Integer, String) = Nothing) As String
        For attempt = 1 To MaxTransferAttempts
            token.ThrowIfCancellationRequested()
            Dim partPath = Path.Combine(targetDir, Guid.NewGuid().ToString("N") & PartSuffix)
            onAttempt?.Invoke(attempt, partPath)
            Try
                DownloadOneToFile(runner, entry, partPath, expectedBytes, onBytes, token)
                Return partPath
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                Throw
            Catch ex As DeviceFailure
                If Not ex.IsRetryable OrElse attempt >= MaxTransferAttempts Then Throw
                If attempt = MaxTransferAttempts - 1 Then runner.Drop()
                RetryDelay?.Invoke(attempt, token)
            End Try
        Next
        Throw New DeviceFailure(DeviceFailureKind.Failed)
    End Function

    ' One file down: into a uniquely owned temporary file per attempt, then under a free name.
    Private Function Fetch(resourceId As String, baseInner As String, entry As String, local As String,
                           expectedBytes As Long, modified As DateTime, move As Boolean, token As CancellationToken) As Boolean
        Dim part As String = Nothing
        Dim displayName = Path.GetFileName(local)
        Dim relativePath = RelativeDisplayPath(baseInner, entry)
        Dim before = Progress.BytesDone
        Dim maxReported As Long = 0
        Progress.BeginLeg(TransferPhase.Receiving)
        SyncFromProgress()
        FilesTarget?.UpdateCurrent(displayName, 0, expectedBytes, "receiving")
        Tick()
        Try
            part = DownloadWithRetry(resourceId, entry, Path.GetDirectoryName(local), expectedBytes,
                Sub(n)
                    Dim clamped = If(expectedBytes > 0, Math.Min(expectedBytes, Math.Max(0L, n)), Math.Max(0L, n))
                    If clamped > maxReported Then maxReported = clamped
                    Progress.ReportLegBytes(clamped)
                    SyncFromProgress()
                    FilesTarget?.UpdateCurrent(displayName, clamped, expectedBytes, "receiving")
                    Tick()
                End Sub, token)
            Dim folder = Path.GetDirectoryName(local)
            Dim name = FreeName(displayName, Function(x) File.Exists(Path.Combine(folder, x)) OrElse Directory.Exists(Path.Combine(folder, x)))
            StampLocal(part, modified)
            File.Move(part, Path.Combine(folder, name))
            part = Nothing
            Progress.CompleteLeg(expectedBytes)
            Progress.CompleteFile()
            Copied.Add(entry)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "done")
            Tick()
            Return True
        Catch ex As DeviceFailure When Not ex.IsSessionFatal
            RecordFileFailure(relativePath, ex, resourceId, entry, "", local, move, expectedBytes)
            Progress.SkipRemainingBytes(Math.Max(0L, expectedBytes - maxReported), 1)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "failed")
            Tick()
            Return False
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Throw
        Catch ex As DeviceFailure
            Throw
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Dim localFail = ClassifyLocalIo(ex)
            RecordFileFailure(relativePath, localFail, resourceId, entry, "", local, move, expectedBytes)
            Progress.SkipRemainingBytes(Math.Max(0L, expectedBytes - maxReported), 1)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "failed")
            Tick()
            Return False
        Finally
            BytesDone = Math.Max(BytesDone, before)
            If Not String.IsNullOrEmpty(part) Then
                Try
                    If File.Exists(part) Then File.Delete(part)
                Catch
                End Try
            End If
        End Try
    End Function

    ' Into the device folder: files, and folders made there with what they hold. A moved item's source on this PC
    ' goes only after all of it arrived.
    Public Function CopyIn(sources As IList(Of String), resourceId As String, inner As String, move As Boolean,
                           token As CancellationToken) As Boolean
        Dim plans As New List(Of Tuple(Of String, List(Of Tuple(Of String, String, Long, DateTime)), List(Of String)))()
        Dim missingCount = 0
        Try
            For Each src In sources
                Dim name = Path.GetFileName(src.TrimEnd("\"c))
                Dim files As New List(Of Tuple(Of String, String, Long, DateTime))()
                Dim folders As New List(Of String)()
                Dim entry = DevicePaths.Join(inner, name)
                If Directory.Exists(src) Then
                    PlanLocalFolder(src, entry, files, folders, token)
                ElseIf File.Exists(src) Then
                    If (File.GetAttributes(src) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                    Dim info As New FileInfo(src)
                    files.Add(Tuple.Create(src, entry, info.Length, info.LastWriteTime))
                Else
                    missingCount += 1
                    RecordFileFailure(name, New DeviceFailure(DeviceFailureKind.NotFound), "", src, resourceId, entry, move, 0)
                    Continue For
                End If
                plans.Add(Tuple.Create(src, files, folders))
            Next
        Catch ex As DeviceFailure
            Return Stop_(ex, sources.Select(Function(p) Path.GetFileName(p.TrimEnd("\"c))))
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Unfinished.AddRange(sources.Select(Function(p) Path.GetFileName(p.TrimEnd("\"c))))
            Return False
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Problems.Add(ClassifyLocalIo(ex).Words(Nothing))
            Return False
        End Try
        Progress.BeginPlan(plans.Sum(Function(p) p.Item2.Count) + missingCount, plans.Sum(Function(p) p.Item2.Sum(Function(f) f.Item3)), 1)
        SyncFromProgress()
        Tick()
        For i = 0 To plans.Count - 1
            Dim plan = plans(i)
            Dim shown = Path.GetFileName(plan.Item1.TrimEnd("\"c))
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
                Progress.Finish(False)
                Return False
            End If
            Dim whole = True
            Dim planFailedFile = False
            Dim fileIndex = 0
            Try
                For Each folder In plan.Item3
                    EnsureRemoteFolder(resourceId, folder, token)
                Next
                For fileIndex = 0 To plan.Item2.Count - 1
                    If token.IsCancellationRequested Then Exit For
                    Dim f = plan.Item2(fileIndex)
                    If Not Put(resourceId, inner, f.Item1, f.Item2, f.Item3, move, token) Then
                        whole = False
                        planFailedFile = True
                    End If
                Next
            Catch ex As DeviceFailure When ex.IsSessionFatal
                For r = fileIndex To plan.Item2.Count - 1
                    Dim rf = plan.Item2(r)
                    RecordFileFailure(RelativeDisplayPath(inner, rf.Item2), ex, "", rf.Item1, resourceId, rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                Next
                For pIdx = i + 1 To plans.Count - 1
                    For Each rf In plans(pIdx).Item2
                        RecordFileFailure(RelativeDisplayPath(inner, rf.Item2), ex, "", rf.Item1, resourceId, rf.Item2, move, rf.Item3, addProblemAndUnfinished:=False)
                    Next
                Next
                Return Stop_(ex, plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
            Catch ex As DeviceFailure
                Problems.Add(shown & ": " & ex.Words(Nothing))
                whole = False
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                whole = False
            End Try
            If token.IsCancellationRequested Then
                Unfinished.AddRange(plans.Skip(i).Select(Function(p) Path.GetFileName(p.Item1.TrimEnd("\"c))))
                Progress.Finish(False)
                Return False
            End If
            If Not whole Then
                If Not planFailedFile Then Unfinished.Add(shown)
                Continue For
            End If
            If move Then
                Try
                    For Each f In plan.Item2
                        token.ThrowIfCancellationRequested()
                        File.Delete(f.Item1)
                    Next
                    For Each folder In plan.Item3.AsEnumerable().Reverse()
                        token.ThrowIfCancellationRequested()
                        Dim relative = Path.GetRelativePath(DevicePaths.Join(inner, shown), folder)
                        Directory.Delete(Path.Combine(plan.Item1, relative), False)
                    Next
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    Problems.Add(shown & ": " & ClassifyLocalIo(ex).Words(Nothing))
                End Try
            End If
        Next
        Dim allOk = Problems.Count = 0 AndAlso Unfinished.Count = 0 AndAlso Failures.Count = 0
        Progress.Finish(allOk)
        SyncFromProgress()
        Tick()
        Return allOk
    End Function

    Friend Shared Sub EnsureRemoteFolder(resourceId As String, folder As String, token As CancellationToken)
        Dim there = DeviceSessions.Run(resourceId, Function(c) c.Stat(folder), token)
        If there Is Nothing Then
            DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                             c.MakeFolder(folder)
                                                             Return True
                                                         End Function, token)
        ElseIf Not there.IsFolder Then
            Throw New DeviceFailure(DeviceFailureKind.Exists, folder)
        End If
    End Sub

    Friend Shared Sub EnsureRemoteFolderChain(resourceId As String, targetEntry As String, token As CancellationToken)
        Dim cleanTarget = DevicePaths.Clean(targetEntry)
        Dim slash = cleanTarget.LastIndexOf("/"c)
        If slash <= 0 Then Return
        Dim parent = cleanTarget.Substring(0, slash)
        Dim current = ""
        For Each segment In parent.Split({"/"c}, StringSplitOptions.RemoveEmptyEntries)
            token.ThrowIfCancellationRequested()
            current = If(current.Length = 0, segment, current & "/" & segment)
            EnsureRemoteFolder(resourceId, current, token)
        Next
    End Sub

    Friend Shared Function UploadOneFromFile(resourceId As String, sourcePath As String, targetEntry As String, expectedBytes As Long,
                                             onBytes As Action(Of Long), token As CancellationToken) As String
        Return UploadWithRetry(resourceId, sourcePath, targetEntry, expectedBytes, onBytes, token)
    End Function

    ' Bounded per-file upload with a fresh temp name per attempt, orphan cleanup on live sessions,
    ' forced reconnect before the final attempt, and fail-safe stop on uncertain rename publication.
    Friend Shared Function UploadWithRetry(resourceId As String, sourcePath As String, targetEntry As String, expectedBytes As Long,
                                           onBytes As Action(Of Long), token As CancellationToken,
                                           Optional onAttempt As Action(Of Integer, String) = Nothing,
                                           Optional onDatesLost As Action = Nothing) As String
        Return UploadWithRetry(New SharedDeviceSessionRunner(resourceId), sourcePath, targetEntry, expectedBytes, onBytes, token, onAttempt, onDatesLost)
    End Function

    Friend Shared Function UploadWithRetry(pool As DeviceTransferPool, sourcePath As String, targetEntry As String, expectedBytes As Long,
                                           onBytes As Action(Of Long), token As CancellationToken,
                                           Optional onAttempt As Action(Of Integer, String) = Nothing,
                                           Optional onDatesLost As Action = Nothing) As String
        If pool Is Nothing Then Throw New ArgumentNullException(NameOf(pool))
        Using lease = pool.Acquire(token)
            Return UploadWithRetry(lease, sourcePath, targetEntry, expectedBytes, onBytes, token, onAttempt, onDatesLost)
        End Using
    End Function

    Friend Shared Function UploadWithRetry(runner As IDeviceSessionRunner, sourcePath As String, targetEntry As String, expectedBytes As Long,
                                           onBytes As Action(Of Long), token As CancellationToken,
                                           Optional onAttempt As Action(Of Integer, String) = Nothing,
                                           Optional onDatesLost As Action = Nothing) As String
        Dim cleanTarget = DevicePaths.Clean(targetEntry)
        Dim slash = cleanTarget.LastIndexOf("/"c)
        Dim parent = If(slash >= 0, cleanTarget.Substring(0, slash), "")
        Dim baseName = If(slash >= 0, cleanTarget.Substring(slash + 1), cleanTarget)
        Dim orphanParts As New List(Of String)()
        For attempt = 1 To MaxTransferAttempts
            token.ThrowIfCancellationRequested()
            Dim part = DevicePaths.Join(parent, Guid.NewGuid().ToString("N") & PartSuffix)
            onAttempt?.Invoke(attempt, part)
            Try
                Return UploadOneAttempt(runner, sourcePath, parent, baseName, part, expectedBytes, onBytes, orphanParts, onDatesLost, token)
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                Throw
            Catch ex As DeviceFailure
                If Not ex.IsRetryable OrElse attempt >= MaxTransferAttempts Then Throw
                If attempt = MaxTransferAttempts - 1 Then runner.Drop()
                RetryDelay?.Invoke(attempt, token)
            End Try
        Next
        Throw New DeviceFailure(DeviceFailureKind.Failed)
    End Function

    Private Shared Function UploadOneAttempt(runner As IDeviceSessionRunner, sourcePath As String, parent As String, baseName As String,
                                             part As String, expectedBytes As Long, onBytes As Action(Of Long),
                                             orphanParts As List(Of String), onDatesLost As Action, token As CancellationToken) As String
        Dim sent = False
        Dim renaming = False
        Try
            Using input = New FileStream(sourcePath, FileMode.Open, FileAccess.Read, FileShare.Read)
                If input.Length <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                runner.Run(Of Boolean)(
                    Function(c)
                        CleanOrphanPartsOnClient(c, orphanParts)
                        c.Upload(input, part, onBytes, token)
                        Return True
                    End Function, token)
            End Using
            sent = True
            token.ThrowIfCancellationRequested()
            Dim modified = File.GetLastWriteTimeUtc(sourcePath)
            Dim dated = DateFits(modified)
            If dated Then SendDate(runner, part, modified, token)
            Dim staged = runner.Run(Function(c) c.Stat(part), token)
            If staged Is Nothing OrElse staged.IsFolder OrElse staged.Size <> expectedBytes Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Dim name = FreeName(baseName,
                                Function(x) runner.Run(Function(c) c.Stat(DevicePaths.Join(parent, x)), token) IsNot Nothing)
            Dim final = DevicePaths.Join(parent, name)
            renaming = True
            runner.Run(Of Boolean)(Function(c)
                                       c.Rename(part, final)
                                       Return True
                                   End Function, token)
            If dated AndAlso Not SameDate(staged.Modified, modified) Then onDatesLost?.Invoke()
            Return final
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            TryDeletePartIfConnected(runner, part)
            Throw
        Catch ex As DeviceFailure
            If renaming Then
                If ex.IsTransport Then
                    ex.UncertainPublication = True
                ElseIf ex.IsRetryable Then
                    If Not TryDeleteExistingPartIfConnected(runner, part) Then ex.UncertainPublication = True
                Else
                    If ex.Kind <> DeviceFailureKind.Exists OrElse sent Then TryDeletePartIfConnected(runner, part)
                End If
            ElseIf ex.IsTransport Then
                orphanParts.Add(part)
            ElseIf ex.Kind <> DeviceFailureKind.Exists OrElse sent Then
                If Not TryDeletePartIfConnected(runner, part) Then orphanParts.Add(part)
            End If
            Throw
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            If sent Then
                If Not TryDeletePartIfConnected(runner, part) Then orphanParts.Add(part)
            End If
            Throw
        End Try
    End Function

    ' A device that refuses the date still takes the file: only a broken connection stops the attempt.
    Private Shared Sub SendDate(runner As IDeviceSessionRunner, part As String, modifiedUtc As DateTime, token As CancellationToken)
        Try
            runner.Run(Of Boolean)(Function(c)
                                       c.SetModified(part, modifiedUtc)
                                       Return True
                                   End Function, token)
        Catch ex As DeviceFailure When Not ex.IsSessionFatal
        End Try
    End Sub

    Private Shared Sub CleanOrphanPartsOnClient(client As IDeviceFolderClient, orphanParts As List(Of String))
        If orphanParts.Count = 0 Then Return
        For i = orphanParts.Count - 1 To 0 Step -1
            Dim p = orphanParts(i)
            Try
                If client.Stat(p) IsNot Nothing Then client.Delete(p, False)
                orphanParts.RemoveAt(i)
            Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.NotFound
                orphanParts.RemoveAt(i)
            Catch
            End Try
        Next
    End Sub

    Private Shared Sub PlanLocalFolder(source As String, entry As String, files As List(Of Tuple(Of String, String, Long, DateTime)),
                                       folders As List(Of String), token As CancellationToken)
        token.ThrowIfCancellationRequested()
        If (File.GetAttributes(source) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        folders.Add(entry)
        For Each item In New DirectoryInfo(source).EnumerateFileSystemInfos()
            token.ThrowIfCancellationRequested()
            If (item.Attributes And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
            Dim child = DevicePaths.Join(entry, item.Name)
            If TypeOf item Is DirectoryInfo Then
                PlanLocalFolder(item.FullName, child, files, folders, token)
            Else
                files.Add(Tuple.Create(item.FullName, child, DirectCast(item, FileInfo).Length, item.LastWriteTime))
            End If
        Next
    End Sub

    ' One file up: to a fresh temporary name per attempt, then renamed to a free name.
    Private Function Put(resourceId As String, baseInner As String, source As String, entry As String,
                         expectedBytes As Long, move As Boolean, token As CancellationToken) As Boolean
        Dim displayName = Path.GetFileName(source)
        Dim relativePath = RelativeDisplayPath(baseInner, entry)
        Dim before = Progress.BytesDone
        Dim maxReported As Long = 0
        Progress.BeginLeg(TransferPhase.Sending)
        SyncFromProgress()
        FilesTarget?.UpdateCurrent(displayName, 0, expectedBytes, "sending")
        Tick()
        Try
            Dim final = UploadWithRetry(resourceId, source, entry, expectedBytes,
                Sub(n)
                    Dim clamped = If(expectedBytes > 0, Math.Min(expectedBytes, Math.Max(0L, n)), Math.Max(0L, n))
                    If clamped > maxReported Then maxReported = clamped
                    Progress.ReportLegBytes(clamped)
                    SyncFromProgress()
                    FilesTarget?.UpdateCurrent(displayName, clamped, expectedBytes, "sending")
                    Tick()
                End Sub, token, onDatesLost:=Sub() NoteDatesNotKept(resourceId))
            Progress.CompleteLeg(expectedBytes)
            Progress.CompleteFile()
            Copied.Add(final)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "done")
            Tick()
            Return True
        Catch ex As DeviceFailure When Not ex.IsSessionFatal
            RecordFileFailure(relativePath, ex, "", source, resourceId, entry, move, expectedBytes)
            Progress.SkipRemainingBytes(Math.Max(0L, expectedBytes - maxReported), 1)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "failed")
            Tick()
            Return False
        Catch ex As OperationCanceledException When token.IsCancellationRequested
            Throw
        Catch ex As DeviceFailure
            Throw
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Dim localFail = ClassifyLocalIo(ex)
            RecordFileFailure(relativePath, localFail, "", source, resourceId, entry, move, expectedBytes)
            Progress.SkipRemainingBytes(Math.Max(0L, expectedBytes - maxReported), 1)
            SyncFromProgress()
            FilesTarget?.FinishFile(displayName, expectedBytes, "failed")
            Tick()
            Return False
        Finally
            BytesDone = Math.Max(BytesDone, before)
        End Try
    End Function

    ' Retries only the explicitly supplied failed file records across remote->local, local->remote, and remote->remote.
    Public Function RetryFailures(failuresToRetry As IList(Of DeviceTransferFailure), token As CancellationToken) As Boolean
        Dim valid = If(failuresToRetry, New List(Of DeviceTransferFailure)()).
            Where(Function(f) f IsNot Nothing AndAlso Not String.IsNullOrEmpty(f.SourcePath) AndAlso
                              Not String.IsNullOrEmpty(f.TargetPath) AndAlso
                              (Not String.IsNullOrEmpty(f.SourceResourceId) OrElse Not String.IsNullOrEmpty(f.TargetResourceId))).
            ToList()
        If valid.Count = 0 Then Return True

        Dim allTwoLeg = valid.All(Function(f) f.SourceResourceId.Length > 0 AndAlso f.TargetResourceId.Length > 0)
        Dim legs = If(allTwoLeg, 2, 1)
        Dim plannedBytes = valid.Sum(Function(f) Math.Max(0L, f.ExpectedBytes))
        Progress.BeginPlan(valid.Count, plannedBytes, legs)
        SyncFromProgress()
        Tick()

        Dim staging As String = Nothing
        Try
            For i = 0 To valid.Count - 1
                Dim f = valid(i)
                Dim rel = If(Not String.IsNullOrWhiteSpace(f.RelativePath), f.RelativePath, Path.GetFileName(f.SourcePath.Replace("/"c, "\"c)))
                Dim displayName = Path.GetFileName(rel.Replace("/"c, "\"c))
                If token.IsCancellationRequested Then
                    For r = i To valid.Count - 1
                        Dim rf = valid(r)
                        Dim remRel = If(Not String.IsNullOrWhiteSpace(rf.RelativePath), rf.RelativePath, Path.GetFileName(rf.SourcePath.Replace("/"c, "\"c)))
                        If Not Unfinished.Contains(remRel) Then Unfinished.Add(remRel)
                    Next
                    Progress.Finish(False)
                    SyncFromProgress()
                    Tick()
                    Return False
                End If

                Dim fromRemote = f.SourceResourceId.Length > 0
                Dim toRemote = f.TargetResourceId.Length > 0
                Dim fileSize = Math.Max(0L, f.ExpectedBytes)
                Dim leg1Max As Long = 0
                Dim leg2Max As Long = 0
                Dim leg1Completed = False
                Dim stagedPart As String = Nothing
                Dim localPart As String = Nothing
                Try
                    If fromRemote AndAlso Not toRemote Then
                        ' Remote -> Local
                        Dim dir = Path.GetDirectoryName(f.TargetPath)
                        If String.IsNullOrEmpty(dir) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                        Directory.CreateDirectory(dir)
                        If (File.GetAttributes(dir) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                        Dim st = DeviceSessions.Run(f.SourceResourceId, Function(c) c.Stat(f.SourcePath), token)
                        If st Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
                        If st.IsFolder Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                        fileSize = st.Size
                        If fileSize > Math.Max(0L, f.ExpectedBytes) Then Progress.AddPlan(0, fileSize - Math.Max(0L, f.ExpectedBytes), 0)
                        Progress.BeginLeg(TransferPhase.Receiving)
                        SyncFromProgress()
                        FilesTarget?.UpdateCurrent(displayName, 0, fileSize, "receiving")
                        Tick()
                        localPart = DownloadWithRetry(f.SourceResourceId, f.SourcePath, dir, fileSize,
                            Sub(n)
                                Dim clamped = If(fileSize > 0, Math.Min(fileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                If clamped > leg1Max Then leg1Max = clamped
                                Progress.ReportLegBytes(clamped)
                                SyncFromProgress()
                                FilesTarget?.UpdateCurrent(displayName, clamped, fileSize, "receiving")
                                Tick()
                            End Sub, token)
                        Dim name = FreeName(Path.GetFileName(f.TargetPath), Function(x) File.Exists(Path.Combine(dir, x)) OrElse Directory.Exists(Path.Combine(dir, x)))
                        StampLocal(localPart, st.Modified)
                        File.Move(localPart, Path.Combine(dir, name))
                        localPart = Nothing
                        If f.Move Then DeleteOne(f.SourceResourceId, f.SourcePath, False, token)
                        Progress.CompleteLeg(fileSize)
                        leg1Completed = True
                        Progress.CompleteFile()
                        Copied.Add(rel)
                        SyncFromProgress()
                        FilesTarget?.FinishFile(displayName, fileSize, "done")
                        Tick()
                    ElseIf Not fromRemote AndAlso toRemote Then
                        ' Local -> Remote
                        If Not File.Exists(f.SourcePath) Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
                        If (File.GetAttributes(f.SourcePath) And FileAttributes.ReparsePoint) <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                        fileSize = New FileInfo(f.SourcePath).Length
                        If fileSize > Math.Max(0L, f.ExpectedBytes) Then Progress.AddPlan(0, fileSize - Math.Max(0L, f.ExpectedBytes), 0)
                        EnsureRemoteFolderChain(f.TargetResourceId, f.TargetPath, token)
                        Progress.BeginLeg(TransferPhase.Sending)
                        SyncFromProgress()
                        FilesTarget?.UpdateCurrent(displayName, 0, fileSize, "sending")
                        Tick()
                        Dim finalEntry = UploadWithRetry(f.TargetResourceId, f.SourcePath, f.TargetPath, fileSize,
                            Sub(n)
                                Dim clamped = If(fileSize > 0, Math.Min(fileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                If clamped > leg1Max Then leg1Max = clamped
                                Progress.ReportLegBytes(clamped)
                                SyncFromProgress()
                                FilesTarget?.UpdateCurrent(displayName, clamped, fileSize, "sending")
                                Tick()
                            End Sub, token, onDatesLost:=Sub() NoteDatesNotKept(f.TargetResourceId))
                        If f.Move Then
                            token.ThrowIfCancellationRequested()
                            File.Delete(f.SourcePath)
                        End If
                        Progress.CompleteLeg(fileSize)
                        leg1Completed = True
                        Progress.CompleteFile()
                        Copied.Add(finalEntry)
                        SyncFromProgress()
                        FilesTarget?.FinishFile(displayName, fileSize, "done")
                        Tick()
                    Else
                        ' Remote -> Remote
                        If staging Is Nothing Then
                            staging = Path.Combine(CommanderTemp.Root, "device-retry-" & Guid.NewGuid().ToString("N"))
                            Directory.CreateDirectory(staging)
                        End If
                        Dim st = DeviceSessions.Run(f.SourceResourceId, Function(c) c.Stat(f.SourcePath), token)
                        If st Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
                        If st.IsFolder Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                        fileSize = st.Size
                        If fileSize > Math.Max(0L, f.ExpectedBytes) Then Progress.AddPlan(0, fileSize - Math.Max(0L, f.ExpectedBytes), 0)
                        EnsureRemoteFolderChain(f.TargetResourceId, f.TargetPath, token)
                        Progress.BeginLeg(TransferPhase.Receiving)
                        SyncFromProgress()
                        FilesTarget?.UpdateCurrent(displayName, 0, fileSize, "receiving")
                        Tick()
                        stagedPart = DownloadWithRetry(f.SourceResourceId, f.SourcePath, staging, fileSize,
                            Sub(n)
                                Dim clamped = If(fileSize > 0, Math.Min(fileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                If clamped > leg1Max Then leg1Max = clamped
                                Progress.ReportLegBytes(clamped)
                                SyncFromProgress()
                                FilesTarget?.UpdateCurrent(displayName, clamped, fileSize, "receiving")
                                Tick()
                            End Sub, token)
                        StampLocal(stagedPart, st.Modified)
                        Progress.CompleteLeg(fileSize)
                        leg1Completed = True
                        SyncFromProgress()
                        Tick()

                        Progress.BeginLeg(TransferPhase.Sending)
                        SyncFromProgress()
                        FilesTarget?.UpdateCurrent(displayName, 0, fileSize, "sending")
                        Tick()
                        Dim finalEntry = UploadWithRetry(f.TargetResourceId, stagedPart, f.TargetPath, fileSize,
                            Sub(n)
                                Dim clamped = If(fileSize > 0, Math.Min(fileSize, Math.Max(0L, n)), Math.Max(0L, n))
                                If clamped > leg2Max Then leg2Max = clamped
                                Progress.ReportLegBytes(clamped)
                                SyncFromProgress()
                                FilesTarget?.UpdateCurrent(displayName, clamped, fileSize, "sending")
                                Tick()
                            End Sub, token, onDatesLost:=Sub() NoteDatesNotKept(f.TargetResourceId))
                        Progress.CompleteLeg(fileSize)
                        If f.Move Then DeleteOne(f.SourceResourceId, f.SourcePath, False, token)
                        Progress.CompleteFile()
                        Copied.Add(finalEntry)
                        SyncFromProgress()
                        FilesTarget?.FinishFile(displayName, fileSize, "done")
                        Tick()
                    End If
                Catch ex As OperationCanceledException When token.IsCancellationRequested
                    For r = i To valid.Count - 1
                        Dim rf = valid(r)
                        Dim remRel = If(Not String.IsNullOrWhiteSpace(rf.RelativePath), rf.RelativePath, Path.GetFileName(rf.SourcePath.Replace("/"c, "\"c)))
                        If Not Unfinished.Contains(remRel) Then Unfinished.Add(remRel)
                    Next
                    Progress.Finish(False)
                    SyncFromProgress()
                    Tick()
                    Return False
                Catch ex As DeviceFailure When ex.IsSessionFatal
                    Dim remaining As New List(Of String)()
                    For r = i To valid.Count - 1
                        Dim rf = valid(r)
                        Dim remRel = If(Not String.IsNullOrWhiteSpace(rf.RelativePath), rf.RelativePath, Path.GetFileName(rf.SourcePath.Replace("/"c, "\"c)))
                        remaining.Add(remRel)
                        RecordFileFailure(remRel, ex, rf.SourceResourceId, rf.SourcePath, rf.TargetResourceId, rf.TargetPath, rf.Move, rf.ExpectedBytes, addProblemAndUnfinished:=False)
                    Next
                    Return Stop_(ex, remaining)
                Catch ex As DeviceFailure
                    RecordFileFailure(rel, ex, f.SourceResourceId, f.SourcePath, f.TargetResourceId, f.TargetPath, f.Move, fileSize)
                    Dim skippedBytes = If(fromRemote AndAlso toRemote,
                                          If(leg1Completed, Math.Max(0L, fileSize - leg2Max), Math.Max(0L, fileSize - leg1Max) + fileSize),
                                          Math.Max(0L, fileSize - leg1Max))
                    Dim skippedSteps = If(fromRemote AndAlso toRemote, If(leg1Completed, 1, 2), 1)
                    Progress.SkipRemainingBytes(skippedBytes, skippedSteps)
                    SyncFromProgress()
                    FilesTarget?.FinishFile(displayName, fileSize, "failed")
                    Tick()
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    Dim localFail = ClassifyLocalIo(ex)
                    RecordFileFailure(rel, localFail, f.SourceResourceId, f.SourcePath, f.TargetResourceId, f.TargetPath, f.Move, fileSize)
                    Dim skippedBytes = If(fromRemote AndAlso toRemote,
                                          If(leg1Completed, Math.Max(0L, fileSize - leg2Max), Math.Max(0L, fileSize - leg1Max) + fileSize),
                                          Math.Max(0L, fileSize - leg1Max))
                    Dim skippedSteps = If(fromRemote AndAlso toRemote, If(leg1Completed, 1, 2), 1)
                    Progress.SkipRemainingBytes(skippedBytes, skippedSteps)
                    SyncFromProgress()
                    FilesTarget?.FinishFile(displayName, fileSize, "failed")
                    Tick()
                Finally
                    If Not String.IsNullOrEmpty(localPart) Then
                        Try
                            If File.Exists(localPart) Then File.Delete(localPart)
                        Catch
                        End Try
                    End If
                    If Not String.IsNullOrEmpty(stagedPart) Then
                        Try
                            If File.Exists(stagedPart) Then File.Delete(stagedPart)
                        Catch
                        End Try
                    End If
                End Try
            Next
        Finally
            If Not String.IsNullOrEmpty(staging) Then
                Try
                    If Directory.Exists(staging) Then Directory.Delete(staging, True)
                Catch
                End Try
            End If
        End Try
        Dim allOk = Problems.Count = 0 AndAlso Unfinished.Count = 0 AndAlso Failures.Count = 0
        Progress.Finish(allOk)
        SyncFromProgress()
        Tick()
        Return allOk
    End Function

    ' Deletes a temporary upload only when the session is already open; never forces a reconnect.
    Private Shared Function TryDeletePartIfConnected(runner As IDeviceSessionRunner, part As String) As Boolean
        Return runner.TryOnOpen(
            Sub(c)
                If c.Stat(part) IsNot Nothing Then c.Delete(part, False)
            End Sub)
    End Function

    ' Deletes a temporary upload only if confirmed present on the open session; True only when confirmed deleted.
    Private Shared Function TryDeleteExistingPartIfConnected(runner As IDeviceSessionRunner, part As String) As Boolean
        Dim deleted = False
        runner.TryOnOpen(
            Sub(c)
                If c.Stat(part) IsNot Nothing Then
                    c.Delete(part, False)
                    deleted = True
                End If
            End Sub)
        Return deleted
    End Function

    ' F8 and a moved folder's source: when the device deletes to its Recycle Bin, try sending a folder as one item first;
    ' if the server refuses a non-empty folder (Failed), or when deletes are permanent, remove children first then the folder.
    Public Shared Sub DeleteTree(resourceId As String, entry As String, isFolder As Boolean, token As CancellationToken)
        If DevicePaths.Clean(entry).Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        If isFolder Then
            Dim folder = DeviceSessions.FolderOf(resourceId)
            If folder IsNot Nothing AndAlso folder.RecycleBin Then
                Try
                    DeleteOne(resourceId, entry, True, token)
                    Return
                Catch ex As DeviceFailure When ex.Kind = DeviceFailureKind.Failed
                    ' The server cannot remove a non-empty folder as one item; fall back to child-by-child.
                End Try
            End If
            For Each r In DeviceSessions.Run(resourceId, Function(c) c.List(entry), token)
                token.ThrowIfCancellationRequested()
                If r.Name.Contains("\"c) OrElse r.Name.Contains("/"c) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                DeleteTree(resourceId, DevicePaths.Join(entry, r.Name), r.IsFolder, token)
            Next
        End If
        DeleteOne(resourceId, entry, isFolder, token)
    End Sub

    Friend Shared Sub DeleteEntry(resourceId As String, entry As String, isFolder As Boolean, token As CancellationToken)
        DeleteOne(resourceId, entry, isFolder, token)
    End Sub

    Private Shared Sub DeleteOne(resourceId As String, entry As String, isFolder As Boolean, token As CancellationToken)
        token.ThrowIfCancellationRequested()
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.Delete(entry, isFolder)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub

    ' F7: a new folder below the folder's top.
    Public Shared Sub MakeFolder(resourceId As String, entry As String, token As CancellationToken)
        If DeviceSessions.Run(resourceId, Function(c) c.Stat(entry), token) IsNot Nothing Then Throw New DeviceFailure(DeviceFailureKind.Exists)
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.MakeFolder(entry)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub

    ' Shift+F6 / F2: rename a file or folder in place within the same remote subfolder.
    Public Shared Sub Rename(resourceId As String, fromEntry As String, toEntry As String, token As CancellationToken)
        Dim src = DevicePaths.Clean(fromEntry)
        Dim dst = DevicePaths.Clean(toEntry)
        If src.Length = 0 OrElse dst.Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        If String.Equals(src, dst, StringComparison.Ordinal) Then Return
        Dim srcSlash = src.LastIndexOf("/"c)
        Dim dstSlash = dst.LastIndexOf("/"c)
        Dim srcParent = If(srcSlash < 0, "", src.Substring(0, srcSlash))
        Dim dstParent = If(dstSlash < 0, "", dst.Substring(0, dstSlash))
        If Not String.Equals(srcParent, dstParent, StringComparison.Ordinal) Then
            Throw New DeviceFailure(DeviceFailureKind.Denied, "rename stays in folder")
        End If
        token.ThrowIfCancellationRequested()
        Dim caseOnly = String.Equals(src, dst, StringComparison.OrdinalIgnoreCase)
        If Not caseOnly AndAlso DeviceSessions.Run(resourceId, Function(c) c.Stat(dst), token) IsNot Nothing Then
            Throw New DeviceFailure(DeviceFailureKind.Exists)
        End If
        DeviceSessions.Run(Of Boolean)(resourceId, Function(c)
                                                         c.Rename(src, dst)
                                                         Return True
                                                     End Function, token, canRepeat:=False)
    End Sub
End Class

' A folder of this PC standing in for a device folder in the self-test (and nothing else): the same interface,
' with a "drop" switch that ends the connection after the given number of bytes, like a device that goes to sleep.
Public NotInheritable Class FolderDeviceClient
    Implements IDeviceFolderClient

    Private ReadOnly _root As String
    Private _connected As Boolean = True
    ' Bytes left before the connection drops; -1 never.
    Public Property DropAfterBytes As Long = -1
    ' True: every change answers "the folder does not allow this".
    Public Property ReadOnlyFolder As Boolean
    ' True: deleting a folder removes it with its contents as one call.
    Public Property DeletesFolderWhole As Boolean
    ' True: a date is accepted and ignored, like the share workers shipped before FILEDO-2060.
    Public Property IgnoresDates As Boolean
    ' Records each Delete call as "dir:<clean>" or "file:<clean>" for self-test checks.
    Public ReadOnly Property DeleteCalls As New List(Of String)()

    Public Sub New(root As String)
        _root = Path.GetFullPath(root)
    End Sub

    Private Function FullOf(inner As String) As String
        Dim clean = DevicePaths.Clean(inner)
        Return If(clean.Length = 0, _root, Path.Combine(_root, clean.Replace("/"c, "\"c)))
    End Function

    Private Sub Alive()
        If Not _connected Then Throw New DeviceFailure(DeviceFailureKind.Dropped)
    End Sub

    Private Sub Writable()
        Alive()
        If ReadOnlyFolder Then Throw New DeviceFailure(DeviceFailureKind.Denied)
    End Sub

    Public ReadOnly Property IsConnected As Boolean Implements IDeviceFolderClient.IsConnected
        Get
            Return _connected
        End Get
    End Property

    Public Function List(inner As String) As List(Of AddonItem) Implements IDeviceFolderClient.List
        Alive()
        Dim full = FullOf(inner)
        If Not Directory.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
        Return New DirectoryInfo(full).EnumerateFileSystemInfos().Select(
            Function(d) New AddonItem With {.Name = d.Name, .IsFolder = (d.Attributes And FileAttributes.Directory) <> 0,
                                            .Size = If(TypeOf d Is FileInfo, DirectCast(d, FileInfo).Length, 0L), .Modified = d.LastWriteTime}).ToList()
    End Function

    Public Function Stat(inner As String) As AddonItem Implements IDeviceFolderClient.Stat
        Alive()
        Dim full = FullOf(inner)
        If Directory.Exists(full) Then Return New AddonItem With {.Name = Path.GetFileName(full), .IsFolder = True}
        If File.Exists(full) Then
            Dim info As New FileInfo(full)
            Return New AddonItem With {.Name = info.Name, .Size = info.Length, .Modified = info.LastWriteTime}
        End If
        Return Nothing
    End Function

    Private Sub Pump(source As Stream, target As Stream, progress As Action(Of Long), token As CancellationToken)
        Dim buffer(16 * 1024 - 1) As Byte
        Dim done = 0L
        Do
            token.ThrowIfCancellationRequested()
            If DropAfterBytes >= 0 AndAlso done >= DropAfterBytes Then
                _connected = False
                Throw New DeviceFailure(DeviceFailureKind.Dropped)
            End If
            Dim n = source.Read(buffer, 0, buffer.Length)
            If n <= 0 Then Exit Do
            target.Write(buffer, 0, n)
            done += n
            progress?.Invoke(done)
        Loop
    End Sub

    Public Sub Download(inner As String, target As Stream, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Download
        Alive()
        Dim full = FullOf(inner)
        If Not File.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.NotFound)
        Using src = File.OpenRead(full)
            Pump(src, target, progress, token)
        End Using
    End Sub

    Public Sub Upload(source As Stream, inner As String, progress As Action(Of Long), token As CancellationToken) Implements IDeviceFolderClient.Upload
        Writable()
        Dim full = FullOf(inner)
        If File.Exists(full) OrElse Directory.Exists(full) Then Throw New DeviceFailure(DeviceFailureKind.Exists)
        Using dst = New FileStream(full, FileMode.CreateNew, FileAccess.Write)
            Pump(source, dst, progress, token)
        End Using
    End Sub

    Public Sub SetModified(inner As String, modifiedUtc As DateTime) Implements IDeviceFolderClient.SetModified
        Writable()
        If Not IgnoresDates Then File.SetLastWriteTimeUtc(FullOf(inner), modifiedUtc)
    End Sub

    Public Sub MakeFolder(inner As String) Implements IDeviceFolderClient.MakeFolder
        Writable()
        Directory.CreateDirectory(FullOf(inner))
    End Sub

    Public Sub Delete(inner As String, isFolder As Boolean) Implements IDeviceFolderClient.Delete
        Writable()
        Dim clean = DevicePaths.Clean(inner)
        If clean.Length = 0 Then Throw New DeviceFailure(DeviceFailureKind.Denied)
        DeleteCalls.Add(If(isFolder, "dir:", "file:") & clean)
        Dim full = FullOf(inner)
        If isFolder Then
            If Not DeletesFolderWhole AndAlso Directory.Exists(full) AndAlso Directory.EnumerateFileSystemEntries(full).Any() Then
                Throw New DeviceFailure(DeviceFailureKind.Failed, "folder is not empty")
            End If
            Directory.Delete(full, DeletesFolderWhole)
        Else
            File.Delete(full)
        End If
    End Sub

    Public Sub Rename(fromInner As String, toInner As String) Implements IDeviceFolderClient.Rename
        Writable()
        If DevicePaths.Clean(fromInner).Length = 0 OrElse DevicePaths.Clean(toInner).Length = 0 Then
            Throw New DeviceFailure(DeviceFailureKind.Denied, "the folder's top")
        End If
        Dim source = FullOf(fromInner)
        Dim target = FullOf(toInner)
        Dim caseOnly = String.Equals(source, target, StringComparison.OrdinalIgnoreCase)
        If Not caseOnly AndAlso (File.Exists(target) OrElse Directory.Exists(target)) Then
            Throw New DeviceFailure(DeviceFailureKind.Exists)
        End If
        If Directory.Exists(source) Then
            If caseOnly Then
                Dim tmp = Path.Combine(Path.GetDirectoryName(source), ".ren-" & Guid.NewGuid().ToString("N"))
                Directory.Move(source, tmp)
                Directory.Move(tmp, target)
            Else
                Directory.Move(source, target)
            End If
        ElseIf File.Exists(source) Then
            File.Move(source, target)
        Else
            Throw New DeviceFailure(DeviceFailureKind.NotFound)
        End If
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        _connected = False
    End Sub
End Class
