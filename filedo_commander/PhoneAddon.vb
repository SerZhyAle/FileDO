Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text.Json.Nodes
Imports System.Threading
Imports ComStream = System.Runtime.InteropServices.ComTypes.IStream

' The phone on the cable as Commander's first add-on (FILEDO-0450). "filedo_commander.exe --addon-phone"
' serves the phones Windows shows under This PC (portable devices over MTP, the same driver Explorer uses);
' "--addon-phone --fake-device <folder>" serves a folder standing in for them (the self-test). The add-on
' runs in its own process behind the host's time limit, so a locked phone or a dropped cable never freezes
' the window. It reads and writes only the items the owner picks in the panel.
Public NotInheritable Class PhoneAddon

    Public Const AddonId As String = "phone"
    Public Const PhoneArgument As String = "--addon-phone"
    Public Const FakeDeviceArgument As String = "--fake-device"

    Public Shared Function Definition() As AddonDefinition
        Return New AddonDefinition() With {.Id = AddonId, .Name = "Phone", .Program = Environment.ProcessPath,
                                           .Arguments = New List(Of String) From {PhoneArgument},
                                           .Kinds = New List(Of String) From {AddonKind.Place},
                                           .IsBuiltIn = True}
    End Function

    Public Shared Function IsPhone(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length >= 1 AndAlso String.Equals(args(0), PhoneArgument, StringComparison.Ordinal)
    End Function

    Public Shared Function Run(args As String()) As Integer
        If args.Length = 3 AndAlso String.Equals(args(1), FakeDeviceArgument, StringComparison.Ordinal) Then
            Return AddonServer.Serve(New FolderBackend(args(2), True), False)
        End If
        Return AddonServer.Serve(New ShellPhoneBackend(), True)
    End Function

    ' The connected, unlocked phones for the drive bar: Nothing when the add-on did not answer.
    Public Shared Function Devices(limit As TimeSpan) As List(Of String)
        Dim host = AddonRegistry.HostOf(AddonId)
        If host Is Nothing Then Return Nothing
        Dim reply = host.Request("list", New Dictionary(Of String, String) From {{"path", ""}}, limit)
        If Not reply.Ok Then Return Nothing
        Dim names As New List(Of String)()
        Dim rows = TryCast(reply.Answer("items"), JsonArray)
        If rows Is Nothing Then Return names
        For Each r In rows
            Dim n = r?("name")?.ToString()
            If Not String.IsNullOrEmpty(n) Then names.Add(n)
        Next
        Return names
    End Function
End Class

' The phone's plain messages in FileDO's five languages: en, ru, uk, de, fr. The add-on answers a key; the
' window shows it in its own language in that panel only.
Public NotInheritable Class PhoneTexts
    Public Const Locked As String = "phone.locked"
    Public Const Access As String = "phone.access"
    Public Const Dropped As String = "phone.dropped"
    Public Const Gone As String = "phone.gone"

    Private Shared ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private Shared ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {Locked, {"The phone is locked: unlock it and open the folder again", "Телефон заблокирован: разблокируйте его и откройте папку снова", "Телефон заблоковано: розблокуйте його й відкрийте теку знову", "Das Telefon ist gesperrt: entsperren und den Ordner erneut öffnen", "Le téléphone est verrouillé : déverrouillez-le et rouvrez le dossier"}},
        {Access, {"The phone asks to allow access: tap Allow (File transfer) on the phone, then open the folder again", "Телефон спрашивает разрешение: нажмите на телефоне «Разрешить» (передача файлов) и откройте папку снова", "Телефон питає дозвіл: натисніть на телефоні «Дозволити» (передавання файлів) і відкрийте теку знову", "Das Telefon fragt nach Zugriff: am Telefon Zulassen (Dateiübertragung) tippen, dann den Ordner erneut öffnen", "Le téléphone demande l'accès : touchez Autoriser (transfert de fichiers) sur le téléphone, puis rouvrez le dossier"}},
        {Dropped, {"The phone was disconnected: check the cable", "Телефон отключился: проверьте кабель", "Телефон від'єднався: перевірте кабель", "Das Telefon wurde getrennt: das Kabel prüfen", "Le téléphone a été déconnecté : vérifiez le câble"}},
        {Gone, {"This folder is no longer on the phone", "Этой папки на телефоне больше нет", "Цієї теки на телефоні вже немає", "Dieser Ordner ist nicht mehr auf dem Telefon", "Ce dossier n'est plus sur le téléphone"}},
        {"phone.drive", {"phone", "телефон", "телефон", "Telefon", "téléphone"}},
        {"phone.copyOnly", {"On the phone, items are copied (F5) and deleted (F8); move and change copies on the PC", "На телефоне можно копировать (F5) и удалять (F8); перемещайте и меняйте копии на ПК", "На телефоні можна копіювати (F5) і видаляти (F8); переміщуйте й змінюйте копії на ПК", "Auf dem Telefon wird kopiert (F5) und gelöscht (F8); verschieben und ändern auf dem PC", "Sur le téléphone, on copie (F5) et on supprime (F8) ; déplacez et modifiez les copies sur le PC"}},
        {"phone.top", {"Open a phone storage first, then copy into it", "Сначала откройте хранилище телефона, затем копируйте в него", "Спершу відкрийте сховище телефона, потім копіюйте до нього", "Zuerst einen Speicher des Telefons öffnen, dann hineinkopieren", "Ouvrez d'abord un stockage du téléphone, puis copiez-y"}},
        {"phone.run.out", {"From the phone: {0} to {1}", "С телефона: {0} в {1}", "З телефона: {0} до {1}", "Vom Telefon: {0} nach {1}", "Depuis le téléphone : {0} vers {1}"}},
        {"phone.run.in", {"To the phone: {0} to {1}", "На телефон: {0} в {1}", "На телефон: {0} до {1}", "Auf das Telefon: {0} nach {1}", "Vers le téléphone : {0} vers {1}"}},
        {"phone.run.delete", {"Delete on the phone: {0}", "Удалить на телефоне: {0}", "Видалити на телефоні: {0}", "Auf dem Telefon löschen: {0}", "Supprimer sur le téléphone : {0}"}},
        {"phone.ask.delete", {"Delete {0} on the phone? The phone has no Recycle Bin.", "Удалить {0} на телефоне? У телефона нет корзины.", "Видалити {0} на телефоні? У телефона немає кошика.", "{0} auf dem Telefon löschen? Das Telefon hat keinen Papierkorb.", "Supprimer {0} sur le téléphone ? Le téléphone n'a pas de corbeille."}},
        {"phone.partial", {"Copied {0} of {1}: {2}. Not copied: {3}", "Скопировано {0} из {1}: {2}. Не скопировано: {3}", "Скопійовано {0} з {1}: {2}. Не скопійовано: {3}", "{0} von {1} kopiert: {2}. Nicht kopiert: {3}", "{0} sur {1} copiés : {2}. Non copiés : {3}"}}
    }

    Public Shared Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

    Friend Shared Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            For i = 0 To Math.Min(pair.Value.Length, Order.Length) - 1
                If String.IsNullOrWhiteSpace(pair.Value(i)) Then result.Add(Order(i) & ": " & pair.Key)
            Next
        Next
        Return result
    End Function
End Class

' The real phones: the portable devices under This PC, walked through the Windows shell's item interfaces
' (IShellItem over the WPD namespace). A file is read through its stream in chunks (byte progress, stop
' between chunks); a file is put on the phone, a folder made and an item deleted through IFileOperation
' with no window. Every call is serialized: one phone answers one request at a time.
Public NotInheritable Class ShellPhoneBackend
    Implements IAddonBackend

    Private Const ThisPc As String = "::{20D04FE0-3AEA-1069-A2D8-08002B30309D}"
    Private Const Chunk As Integer = 256 * 1024
    Private ReadOnly _gate As New Object()
    ' "Device/Storage/Folder" -> the shell's parsing name, filled by every list.
    Private ReadOnly _known As New ConcurrentDictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)

    Public ReadOnly Property Name As String Implements IAddonBackend.Name
        Get
            Return "Phone"
        End Get
    End Property

    Public Function List(inner As String) As JsonArray Implements IAddonBackend.List
        SyncLock _gate
            Return Guarded(Function()
                               Dim items As New JsonArray()
                               If inner.Length = 0 Then
                                   For Each d In Children(ShellItems.FromParsing(ThisPc))
                                       If Not IsDevice(d) Then Continue For
                                       ' A locked phone shows no storage: it stays off the drive bar.
                                       If Not Children(d).Any() Then Continue For
                                       Dim n = ShellItems.Display(d)
                                       _known(n) = ShellItems.Parsing(d)
                                       items.Add(New JsonObject() From {{"name", n}, {"folder", True}, {"size", 0L}, {"modified", 0L}})
                                   Next
                                   Return items
                               End If
                               Dim folder = Resolve(inner)
                               Dim any = False
                               For Each c In Children(folder)
                                   any = True
                                   Dim n = ShellItems.Display(c)
                                   _known(inner & "/" & n) = ShellItems.Parsing(c)
                                   Dim isFolder = ShellItems.IsFolder(c)
                                   items.Add(New JsonObject() From {{"name", n}, {"folder", isFolder},
                                             {"size", If(isFolder, 0L, ShellItems.Size(c))}, {"modified", ShellItems.Modified(c)}})
                               Next
                               ' A phone with no storage open is locked or has not allowed access.
                               If Not any AndAlso Not inner.Contains("/"c) Then Throw New AddonFailure("The phone is locked.", PhoneTexts.Locked)
                               Return items
                           End Function)
        End SyncLock
    End Function

    Public Function Read(inner As String, target As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Read
        SyncLock _gate
            Return Guarded(Function()
                               Dim item = Resolve(inner)
                               Dim total = ShellItems.Size(item)
                               Dim parent = Path.GetDirectoryName(target)
                               If Not String.IsNullOrEmpty(parent) Then Directory.CreateDirectory(parent)
                               Dim ended = False
                               Dim counted = Marshal.AllocCoTaskMem(4)
                               Try
                                   Dim stream = ShellItems.StreamOf(item)
                                   Try
                                       Using dst = File.Create(target)
                                           Dim buffer(Chunk - 1) As Byte
                                           Dim done = 0L
                                           Do
                                               If token.IsCancellationRequested Then Return False
                                               stream.Read(buffer, buffer.Length, counted)
                                               Dim n = Marshal.ReadInt32(counted)
                                               If n <= 0 Then Exit Do
                                               dst.Write(buffer, 0, n)
                                               done += n
                                               progress(done, Math.Max(total, done))
                                           Loop
                                       End Using
                                   Finally
                                       Marshal.ReleaseComObject(stream)
                                   End Try
                                   ended = True
                                   Return True
                               Finally
                                   Marshal.FreeCoTaskMem(counted)
                                   If Not ended Then
                                       Try
                                           File.Delete(target)
                                       Catch
                                       End Try
                                   End If
                               End Try
                           End Function)
        End SyncLock
    End Function

    Public Function Write(source As String, inner As String, progress As Action(Of Long, Long), token As CancellationToken) As Boolean Implements IAddonBackend.Write
        SyncLock _gate
            Return Guarded(Function()
                               Dim cut = inner.LastIndexOf("/"c)
                               If cut < 0 Then Throw New AddonFailure("Open a phone storage first.")
                               Dim folder = Resolve(inner.Substring(0, cut))
                               Dim total = New FileInfo(source).Length
                               Dim ops = ShellItems.NewOperation()
                               Try
                                   ops.CopyItem(ShellItems.FromParsing(source), folder, Path.GetFileName(inner), IntPtr.Zero)
                                   ops.PerformOperations()
                                   If ops.GetAnyOperationsAborted() Then Throw New AddonFailure("The phone did not take the file.")
                               Finally
                                   Marshal.ReleaseComObject(ops)
                               End Try
                               progress(total, total)
                               Return True
                           End Function)
        End SyncLock
    End Function

    Public Sub MakeFolder(inner As String) Implements IAddonBackend.MakeFolder
        SyncLock _gate
            Guarded(Function()
                        Dim cut = inner.LastIndexOf("/"c)
                        If cut < 0 Then Throw New AddonFailure("Open a phone storage first.")
                        Dim parent = Resolve(inner.Substring(0, cut))
                        Dim name = inner.Substring(cut + 1)
                        If Children(parent).Any(Function(c) String.Equals(ShellItems.Display(c), name, StringComparison.OrdinalIgnoreCase)) Then Return True
                        Dim ops = ShellItems.NewOperation()
                        Try
                            ops.NewItem(parent, FileAttributes.Directory, name, Nothing, IntPtr.Zero)
                            ops.PerformOperations()
                        Finally
                            Marshal.ReleaseComObject(ops)
                        End Try
                        Return True
                    End Function)
        End SyncLock
    End Sub

    Public Sub Delete(inner As String) Implements IAddonBackend.Delete
        SyncLock _gate
            Guarded(Function()
                        If Not inner.Contains("/"c) Then Throw New AddonFailure("A whole phone is not deleted.")
                        Dim ops = ShellItems.NewOperation()
                        Try
                            ops.DeleteItem(Resolve(inner), IntPtr.Zero)
                            ops.PerformOperations()
                        Finally
                            Marshal.ReleaseComObject(ops)
                        End Try
                        _known.TryRemove(inner, Nothing)
                        Return True
                    End Function)
        End SyncLock
    End Sub

    ' "Device/Storage/a/b" -> the shell item, from the names the lists saw or by walking down by name.
    Private Function Resolve(inner As String) As ShellItems.IShellItem2
        Dim known As String = Nothing
        If _known.TryGetValue(inner, known) Then
            Try
                Return ShellItems.FromParsing(known)
            Catch
                _known.TryRemove(inner, Nothing)
            End Try
        End If
        Dim parts = inner.Split("/"c)
        Dim walked = parts(0)
        Dim current = Children(ShellItems.FromParsing(ThisPc)).FirstOrDefault(Function(d) IsDevice(d) AndAlso ShellItems.Display(d) = parts(0))
        If current Is Nothing Then Throw New AddonFailure("The phone is not connected.", PhoneTexts.Dropped)
        For i = 1 To parts.Length - 1
            Dim part = parts(i)
            current = Children(current).FirstOrDefault(Function(c) String.Equals(ShellItems.Display(c), part, StringComparison.OrdinalIgnoreCase))
            If current Is Nothing Then Throw New AddonFailure("The folder is not on the phone.", PhoneTexts.Gone)
            walked &= "/" & part
            _known(walked) = ShellItems.Parsing(current)
        Next
        Return current
    End Function

    ' A portable device: under This PC, not a file system drive, its parsing name a device path.
    Private Shared Function IsDevice(item As ShellItems.IShellItem2) As Boolean
        Dim parsing = ShellItems.Parsing(item)
        Return parsing.Contains("\\?\", StringComparison.Ordinal) AndAlso Not ShellItems.IsFileSystem(item)
    End Function

    Private Shared Function Children(folder As ShellItems.IShellItem2) As List(Of ShellItems.IShellItem2)
        Return ShellItems.Children(folder)
    End Function

    ' The shell's errors as the phone's plain keys.
    Private Shared Function Guarded(Of T)(work As Func(Of T)) As T
        Try
            Return work()
        Catch ex As AddonFailure
            Throw
        Catch ex As COMException
            Select Case CUInt(ex.HResult)
                Case &H80070005UI, &H8007139FUI
                    Throw New AddonFailure("The phone has not allowed access.", PhoneTexts.Access)
                Case &H80070002UI, &H80070003UI
                    Throw New AddonFailure("The item is not on the phone.", PhoneTexts.Gone)
                Case Else
                    Throw New AddonFailure("The phone was disconnected (" & ex.HResult.ToString("X8") & ").", PhoneTexts.Dropped)
            End Select
        Catch ex As IOException
            Throw New AddonFailure(ex.Message)
        Catch ex As UnauthorizedAccessException
            Throw New AddonFailure(ex.Message)
        End Try
    End Function
End Class

' The few Windows shell interfaces the phone add-on uses.
Friend NotInheritable Class ShellItems
    Private Shared ReadOnly IidShellItem2 As New Guid("7e9fb0d3-919f-4307-ab2e-9b1860310c93")
    Private Shared ReadOnly BhidEnumItems As New Guid("94f60519-2850-4924-aa5a-d15e84868039")
    Private Shared ReadOnly BhidStream As New Guid("1cebb3ab-7c10-499a-a417-92ca16c4cb83")
    Private Shared ReadOnly IidEnumShellItems As New Guid("70629033-e363-4a28-a567-0db78006e6d7")
    Private Shared ReadOnly IidStream As New Guid("0000000c-0000-0000-c000-000000000046")
    Private Shared ReadOnly SizeKey As New PropertyKey(New Guid("b725f130-47ef-101a-a5f1-02608c9eebac"), 12)
    Private Shared ReadOnly ModifiedKey As New PropertyKey(New Guid("b725f130-47ef-101a-a5f1-02608c9eebac"), 14)

    Private Const SigdnNormalDisplay As UInteger = 0
    Private Const SigdnDesktopAbsoluteParsing As UInteger = &H80028000UI
    Private Const SfgaoFolder As UInteger = &H20000000UI
    Private Const SfgaoStream As UInteger = &H400000UI
    Private Const SfgaoFileSystem As UInteger = &H40000000UI
    ' FOF_SILENT | FOF_NOCONFIRMATION | FOF_NOERRORUI | FOF_NOCONFIRMMKDIR
    Private Const NoUi As UInteger = &H614UI

    <StructLayout(LayoutKind.Sequential)>
    Friend Structure PropertyKey
        Public FormatId As Guid
        Public PropertyId As UInteger
        Public Sub New(id As Guid, pid As UInteger)
            FormatId = id
            PropertyId = pid
        End Sub
    End Structure

    <ComImport, Guid("7e9fb0d3-919f-4307-ab2e-9b1860310c93"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Friend Interface IShellItem2
        ' IShellItem
        <PreserveSig> Function BindToHandler(pbc As IntPtr, ByRef bhid As Guid, ByRef riid As Guid, <Out> ByRef ppv As IntPtr) As Integer
        Function GetParent() As IShellItem2
        Function GetDisplayName(sigdn As UInteger) As IntPtr
        Function GetAttributes(mask As UInteger) As UInteger
        Function Compare(other As IShellItem2, hint As UInteger) As Integer
        ' IShellItem2
        Sub GetPropertyStore(flags As Integer, ByRef riid As Guid, <Out> ByRef ppv As IntPtr)
        Sub GetPropertyStoreWithCreateObject(flags As Integer, punk As IntPtr, ByRef riid As Guid, <Out> ByRef ppv As IntPtr)
        Sub GetPropertyStoreForKeys(keys As IntPtr, count As UInteger, flags As Integer, ByRef riid As Guid, <Out> ByRef ppv As IntPtr)
        Sub GetPropertyDescriptionList(ByRef key As PropertyKey, ByRef riid As Guid, <Out> ByRef ppv As IntPtr)
        Sub Update(pbc As IntPtr)
        Sub GetProperty(ByRef key As PropertyKey, pv As IntPtr)
        Sub GetCLSID(ByRef key As PropertyKey, <Out> ByRef clsid As Guid)
        <PreserveSig> Function GetFileTime(ByRef key As PropertyKey, <Out> ByRef ft As Long) As Integer
        Sub GetInt32(ByRef key As PropertyKey, <Out> ByRef value As Integer)
        Sub GetString(ByRef key As PropertyKey, <Out> ByRef value As IntPtr)
        Sub GetUInt32(ByRef key As PropertyKey, <Out> ByRef value As UInteger)
        <PreserveSig> Function GetUInt64(ByRef key As PropertyKey, <Out> ByRef value As ULong) As Integer
        Sub GetBool(ByRef key As PropertyKey, <Out> ByRef value As Integer)
    End Interface

    <ComImport, Guid("70629033-e363-4a28-a567-0db78006e6d7"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Friend Interface IEnumShellItems
        <PreserveSig> Function [Next](celt As UInteger, <Out, MarshalAs(UnmanagedType.Interface)> ByRef item As IShellItem2, <Out> ByRef fetched As UInteger) As Integer
        Sub Skip(celt As UInteger)
        Sub Reset()
        Function Clone() As IEnumShellItems
    End Interface

    <ComImport, Guid("947aab5f-0a5c-4c13-b4d6-4bf7836fc9f8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Friend Interface IFileOperation
        Function Advise(sink As IntPtr) As UInteger
        Sub Unadvise(cookie As UInteger)
        Sub SetOperationFlags(flags As UInteger)
        Sub SetProgressMessage(<MarshalAs(UnmanagedType.LPWStr)> message As String)
        Sub SetProgressDialog(dialog As IntPtr)
        Sub SetProperties(properties As IntPtr)
        Sub SetOwnerWindow(hwnd As IntPtr)
        Sub ApplyPropertiesToItem(item As IShellItem2)
        Sub ApplyPropertiesToItems(items As IntPtr)
        Sub RenameItem(item As IShellItem2, <MarshalAs(UnmanagedType.LPWStr)> newName As String, sink As IntPtr)
        Sub RenameItems(items As IntPtr, <MarshalAs(UnmanagedType.LPWStr)> newName As String)
        Sub MoveItem(item As IShellItem2, destination As IShellItem2, <MarshalAs(UnmanagedType.LPWStr)> newName As String, sink As IntPtr)
        Sub MoveItems(items As IntPtr, destination As IShellItem2)
        Sub CopyItem(item As IShellItem2, destination As IShellItem2, <MarshalAs(UnmanagedType.LPWStr)> newName As String, sink As IntPtr)
        Sub CopyItems(items As IntPtr, destination As IShellItem2)
        Sub DeleteItem(item As IShellItem2, sink As IntPtr)
        Sub DeleteItems(items As IntPtr)
        Sub NewItem(destination As IShellItem2, attributes As FileAttributes, <MarshalAs(UnmanagedType.LPWStr)> name As String,
                    <MarshalAs(UnmanagedType.LPWStr)> template As String, sink As IntPtr)
        Sub PerformOperations()
        Function GetAnyOperationsAborted() As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Interface

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode, PreserveSig:=False)>
    Private Shared Sub SHCreateItemFromParsingName(path As String, pbc As IntPtr, ByRef riid As Guid,
                                            <Out, MarshalAs(UnmanagedType.Interface)> ByRef item As IShellItem2)
    End Sub

    Friend Shared Function FromParsing(name As String) As IShellItem2
        Dim item As IShellItem2 = Nothing
        Dim iid = IidShellItem2
        SHCreateItemFromParsingName(name, IntPtr.Zero, iid, item)
        Return item
    End Function

    Friend Shared Function NewOperation() As IFileOperation
        Dim ops = CType(Activator.CreateInstance(Type.GetTypeFromCLSID(New Guid("3ad05575-8857-4850-9277-11b85bdb8e09"))), IFileOperation)
        ops.SetOperationFlags(NoUi)
        Return ops
    End Function

    Friend Shared Function Children(folder As IShellItem2) As List(Of IShellItem2)
        Dim result As New List(Of IShellItem2)()
        Dim bhid = BhidEnumItems, iid = IidEnumShellItems
        Dim raw As IntPtr
        Dim hr = folder.BindToHandler(IntPtr.Zero, bhid, iid, raw)
        If hr < 0 Then Marshal.ThrowExceptionForHR(hr)
        Dim items = CType(Marshal.GetObjectForIUnknown(raw), IEnumShellItems)
        Marshal.Release(raw)
        Do
            Dim item As IShellItem2 = Nothing
            Dim fetched As UInteger
            If items.Next(1, item, fetched) <> 0 OrElse fetched = 0 Then Exit Do
            result.Add(item)
        Loop
        Return result
    End Function

    Friend Shared Function StreamOf(item As IShellItem2) As ComStream
        Dim bhid = BhidStream, iid = IidStream
        Dim raw As IntPtr
        Dim hr = item.BindToHandler(IntPtr.Zero, bhid, iid, raw)
        If hr < 0 Then Marshal.ThrowExceptionForHR(hr)
        Dim stream = CType(Marshal.GetObjectForIUnknown(raw), ComStream)
        Marshal.Release(raw)
        Return stream
    End Function

    Private Shared Function Name(item As IShellItem2, sigdn As UInteger) As String
        Dim p = item.GetDisplayName(sigdn)
        Try
            Return If(Marshal.PtrToStringUni(p), "")
        Finally
            Marshal.FreeCoTaskMem(p)
        End Try
    End Function

    Friend Shared Function Display(item As IShellItem2) As String
        Return Name(item, SigdnNormalDisplay).Replace("/"c, "_"c).Replace("\"c, "_"c)
    End Function

    Friend Shared Function Parsing(item As IShellItem2) As String
        Return Name(item, SigdnDesktopAbsoluteParsing)
    End Function

    Friend Shared Function IsFolder(item As IShellItem2) As Boolean
        ' A zip on the phone is a folder and a stream: it is shown as a file.
        Dim a = item.GetAttributes(SfgaoFolder Or SfgaoStream)
        Return (a And SfgaoFolder) <> 0 AndAlso (a And SfgaoStream) = 0
    End Function

    Friend Shared Function IsFileSystem(item As IShellItem2) As Boolean
        Return (item.GetAttributes(SfgaoFileSystem) And SfgaoFileSystem) <> 0
    End Function

    Friend Shared Function Size(item As IShellItem2) As Long
        Dim key = SizeKey
        Dim value As ULong
        Return If(item.GetUInt64(key, value) = 0, CLng(Math.Min(value, CULng(Long.MaxValue))), 0L)
    End Function

    Friend Shared Function Modified(item As IShellItem2) As Long
        Dim key = ModifiedKey
        Dim value As Long
        Return If(item.GetFileTime(key, value) = 0, value, 0L)
    End Function
End Class
