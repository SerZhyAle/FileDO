Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.RegularExpressions
Imports Sza.UiKit.Glyphs

' Verifies SHA-256 hashes of embedded overrides/data files and KitGlyphPack.Default glyphs against PROVENANCE.txt.
' Maintained by assets/sync-icon-glyphs.ps1 (sync-icon-glyphs.ps1 -Check).
Public Module GlyphProvenance

    Public Const MappedIconSetMajor As Integer = 0

    Private Const MainPrefix As String = "FileDOWpf.glyphs."
    Private Const ProvenanceName As String = "PROVENANCE.txt"
    Private ReadOnly Utf8NoBom As New UTF8Encoding(encoderShouldEmitUTF8Identifier:=False)

    Private loaded As Boolean = False
    Private ReadOnly sync As New Object()
    Private ReadOnly recordedGlyphIds As New HashSet(Of String)(StringComparer.Ordinal)
    Private ReadOnly verifiedSvg As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
    Private ReadOnly verifiedData As New Dictionary(Of String, Byte())(StringComparer.Ordinal)
    Private ReadOnly problemList As New List(Of String)()
    Private catalogVersionsValue As String = ""
    Private recordedFiles As Integer = 0

    Private Sub EnsureLoaded()
        SyncLock sync
            If loaded Then Return
            loaded = True
            Try
                Dim asm = GetType(GlyphProvenance).Assembly
                LoadSet(asm, MainPrefix, isRequired:=True)
            Catch ex As Exception
                ShellLog.Write("glyph provenance load", ex)
                problemList.Add("glyph provenance failed: " & ex.GetType().Name)
                verifiedSvg.Clear()
                verifiedData.Clear()
            End Try
        End SyncLock
    End Sub

    Private Sub LoadSet(asm As Assembly, prefix As String, isRequired As Boolean)
        Dim provBytes = ReadResource(asm, prefix & ProvenanceName)
        If provBytes Is Nothing Then
            If isRequired Then problemList.Add(prefix & ProvenanceName & " is not embedded")
            Return
        End If

        Dim lines = Encoding.UTF8.GetString(provBytes).Split(New String() {vbCrLf, vbLf}, StringSplitOptions.None)
        Dim recorded As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Dim major As Integer = -1
        For Each raw In lines
            Dim line = raw.Trim()
            If line.StartsWith("Catalog versions:", StringComparison.Ordinal) Then
                Dim versions = line.Substring("Catalog versions:".Length).Trim()
                If String.IsNullOrEmpty(catalogVersionsValue) Then catalogVersionsValue = versions
                Dim m = Regex.Match(versions, "ICON-SET (\d+)\.")
                If m.Success Then major = Integer.Parse(m.Groups(1).Value)
                Continue For
            End If
            Dim parts = line.Split(New Char() {" "c}, StringSplitOptions.RemoveEmptyEntries)
            If parts.Length = 2 AndAlso (parts(0).EndsWith(".svg", StringComparison.Ordinal) OrElse
                                         parts(0).EndsWith(".json", StringComparison.Ordinal)) Then
                recorded(parts(0)) = parts(1).ToLowerInvariant()
                If parts(0).EndsWith(".svg", StringComparison.Ordinal) Then
                    recordedGlyphIds.Add(parts(0).Substring(0, parts(0).Length - ".svg".Length))
                End If
            End If
        Next
        recordedFiles += recorded.Count

        If major <> MappedIconSetMajor Then
            problemList.Add(prefix & ProvenanceName & " records ICON-SET " &
                            If(major < 0, "(none)", major.ToString() & ".x") &
                            ", expected " & MappedIconSetMajor.ToString() & ".x")
            Return
        End If

        Dim pack = KitGlyphPack.Default
        Dim packMajor = ParseIconSetMajor(pack.IconSetVersion)
        If packMajor <> MappedIconSetMajor Then
            problemList.Add("KitGlyphPack.Default reports ICON-SET " &
                            If(String.IsNullOrEmpty(pack.IconSetVersion), "(none)", pack.IconSetVersion) &
                            ", expected " & MappedIconSetMajor.ToString() & ".x")
            Return
        End If

        For Each name In asm.GetManifestResourceNames()
            If Not name.StartsWith(prefix, StringComparison.Ordinal) Then Continue For
            Dim file = name.Substring(prefix.Length)
            If file <> ProvenanceName AndAlso Not recorded.ContainsKey(file) Then
                problemList.Add(prefix & file & " is embedded but missing from PROVENANCE.txt")
            End If
        Next

        For Each kv In recorded
            Dim bytes = ReadResource(asm, prefix & kv.Key)
            If bytes IsNot Nothing Then
                Dim hash = Sha256Hex(bytes)
                If hash <> kv.Value Then
                    problemList.Add(prefix & kv.Key & " SHA-256 mismatch (" & hash & ")")
                    Continue For
                End If
                If kv.Key.EndsWith(".svg", StringComparison.Ordinal) Then
                    Dim id = kv.Key.Substring(0, kv.Key.Length - ".svg".Length)
                    verifiedSvg(id) = bytes
                Else
                    verifiedData(kv.Key) = bytes
                End If
            ElseIf kv.Key.EndsWith(".svg", StringComparison.Ordinal) Then
                Dim id = kv.Key.Substring(0, kv.Key.Length - ".svg".Length)
                Dim packSvg As String = Nothing
                Dim packSha As String = Nothing
                If Not pack.TryGetSvg(id, packSvg) OrElse Not pack.TryGetSha256(id, packSha) Then
                    problemList.Add(prefix & kv.Key & " is in PROVENANCE.txt but neither embedded nor in KitGlyphPack.Default")
                    Continue For
                End If
                ' KitGlyphPack.Default strips the trailing LF from entry.Svg while keeping the raw catalog hash in entry.Sha256.
                Dim svgBytes = Utf8NoBom.GetBytes(packSvg)
                Dim contentHash = Sha256Hex(svgBytes)
                Dim contentHashLf = Sha256HexWithLf(svgBytes)
                If Not String.Equals(packSha, kv.Value, StringComparison.OrdinalIgnoreCase) OrElse
                   (contentHash <> kv.Value AndAlso contentHashLf <> kv.Value) Then
                    problemList.Add(prefix & kv.Key & " SHA-256 mismatch in KitGlyphPack.Default (" & packSha & ")")
                    Continue For
                End If
                verifiedSvg(id) = svgBytes
            Else
                problemList.Add(prefix & kv.Key & " is in PROVENANCE.txt but not embedded")
            End If
        Next
    End Sub

    Private Function ParseIconSetMajor(version As String) As Integer
        If String.IsNullOrWhiteSpace(version) Then Return -1
        Dim m = Regex.Match(version.Trim(), "^(\d+)\.")
        If Not m.Success Then Return -1
        Dim parsed As Integer
        Return If(Integer.TryParse(m.Groups(1).Value, parsed), parsed, -1)
    End Function

    Private Function Sha256HexWithLf(bytes As Byte()) As String
        Dim withLf(bytes.Length) As Byte
        Buffer.BlockCopy(bytes, 0, withLf, 0, bytes.Length)
        withLf(bytes.Length) = &HA
        Return Sha256Hex(withLf)
    End Function

    Private Function ReadResource(asm As Assembly, name As String) As Byte()
        Using s = asm.GetManifestResourceStream(name)
            If s Is Nothing Then Return Nothing
            Using ms As New MemoryStream()
                s.CopyTo(ms)
                Return ms.ToArray()
            End Using
        End Using
    End Function

    Private Function Sha256Hex(bytes As Byte()) As String
        Using sha = SHA256.Create()
            Dim sb As New StringBuilder()
            For Each b In sha.ComputeHash(bytes)
                sb.Append(b.ToString("x2"))
            Next
            Return sb.ToString()
        End Using
    End Function

    Public Function Problems() As IList(Of String)
        EnsureLoaded()
        Return problemList.AsReadOnly()
    End Function

    Public Function CatalogVersions() As String
        EnsureLoaded()
        Return catalogVersionsValue
    End Function

    Public Function RecordedCount() As Integer
        EnsureLoaded()
        Return recordedFiles
    End Function

    Public Function HasGlyph(id As String) As Boolean
        EnsureLoaded()
        Return Not String.IsNullOrEmpty(id) AndAlso verifiedSvg.ContainsKey(id)
    End Function

    Public Function IsRecordedGlyph(id As String) As Boolean
        EnsureLoaded()
        Return Not String.IsNullOrEmpty(id) AndAlso recordedGlyphIds.Contains(id)
    End Function

    Public Function VerifiedSvgText(id As String) As String
        EnsureLoaded()
        If String.IsNullOrEmpty(id) Then Return Nothing
        Dim bytes As Byte() = Nothing
        If verifiedSvg.TryGetValue(id, bytes) Then
            Return Encoding.UTF8.GetString(bytes)
        End If
        Return Nothing
    End Function

    Public Function VerifiedGlyphIds() As IReadOnlyCollection(Of String)
        EnsureLoaded()
        Return verifiedSvg.Keys.ToList().AsReadOnly()
    End Function

    Public Function OpenAsset(logicalName As String) As Stream
        EnsureLoaded()
        If String.IsNullOrWhiteSpace(logicalName) Then Return Nothing
        Dim norm = logicalName.Replace("\"c, "/"c).TrimStart("/"c)
        If norm.StartsWith("glyphs/", StringComparison.OrdinalIgnoreCase) AndAlso
           norm.EndsWith(".svg", StringComparison.OrdinalIgnoreCase) Then
            Dim id = norm.Substring("glyphs/".Length, norm.Length - "glyphs/".Length - ".svg".Length)
            Dim bytes As Byte() = Nothing
            If verifiedSvg.TryGetValue(id, bytes) Then
                Return New MemoryStream(bytes, writable:=False)
            End If
            Return Nothing
        End If
        Dim dataBytes As Byte() = Nothing
        If verifiedData.TryGetValue(norm, dataBytes) Then
            Return New MemoryStream(dataBytes, writable:=False)
        End If
        Return Nothing
    End Function

End Module
