Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows
Imports System.Windows.Media
Imports System.Windows.Media.Imaging
Imports System.Xml.Linq

' Pure WPF Explorer menu-icon ICO writer and window/tray icon loader (zero System.Drawing).
' Ports filedo_win_vb/MenuIcons.vb and DiskManagerIcon.vb onto DrawingVisual + RenderTargetBitmap + PngBitmapEncoder.
Public NotInheritable Class BgraImage
    Public ReadOnly Width As Integer
    Public ReadOnly Height As Integer
    Public ReadOnly Pixels As Byte()

    Public Sub New(width As Integer, height As Integer, pixels As Byte())
        Me.Width = width
        Me.Height = height
        Me.Pixels = pixels
    End Sub

    Public Sub GetPixel(x As Integer, y As Integer, ByRef b As Byte, ByRef g As Byte, ByRef r As Byte, ByRef a As Byte)
        Dim idx = (y * Width + x) * 4
        b = Pixels(idx)
        g = Pixels(idx + 1)
        r = Pixels(idx + 2)
        a = Pixels(idx + 3)
    End Sub
End Class

Public NotInheritable Class MenuIcons

    Private Sub New()
    End Sub

    Public Shared ReadOnly Ids As String() = {
        "action.secure", "action.unsecure", "action.wipe", "action.verify", "app.info", "content.secret-file",
        "content.disk-container", "nav.open-external"
    }

    Public Shared ReadOnly PlatedIds As String() = {"app.disk-manager"}

    Private Shared ReadOnly PlatedGlyphs As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"app.disk-manager", "content.disk-container"}
    }

    Public Shared ReadOnly Property AllIds As String()
        Get
            Return Ids.Concat(PlatedIds).ToArray()
        End Get
    End Property

    Public Shared Function IsPlated(id As String) As Boolean
        Return PlatedGlyphs.ContainsKey(If(id, ""))
    End Function

    Public Shared Function PlatedGlyphId(id As String) As String
        Dim glyph As String = Nothing
        Return If(id IsNot Nothing AndAlso PlatedGlyphs.TryGetValue(id, glyph), glyph, Nothing)
    End Function

    Public Shared ReadOnly Property Tone As Color
        Get
            Return ThemePalette.MenuIconTone
        End Get
    End Property

    Public Shared ReadOnly Sizes As Integer() = {16, 20, 24, 32, 40, 48, 64, 256}

    Public Const PlateCorner As Double = 0.22
    Private Const ResourcePrefix As String = "FileDOWpf.menuicons."

    Public Shared Function PlateRect(size As Integer) As Int32Rect
        Dim margin = If(size <= 20, 0, Math.Max(1, CInt(Math.Round(size * 0.03))))
        Return New Int32Rect(margin, margin, size - 2 * margin, size - 2 * margin)
    End Function

    Public Shared Function PlateGlyphSquare(size As Integer) As Int32Rect
        Dim plate = PlateRect(size)
        Dim side = plate.Width
        Dim aim = If(size <= 20, 0.65, 0.6)
        Dim g = CInt(Math.Round(side * aim))
        If (side - g) Mod 2 <> 0 Then g = If((g + 1) / side <= 0.65, g + 1, g - 1)
        Dim off = (side - g) \ 2
        Return New Int32Rect(plate.X + off, plate.Y + off, g, g)
    End Function

    Public Shared Function LoadGlyphGeometry(glyphId As String) As Geometry
        Using s = GlyphProvenance.OpenAsset("glyphs/" & glyphId & ".svg")
            If s Is Nothing Then Return Nothing
            Dim doc = XDocument.Load(s)
            Dim group As New GeometryGroup() With {.FillRule = FillRule.Nonzero}
            Dim ns = doc.Root.Name.Namespace
            For Each p In doc.Descendants(ns + "path")
                Dim d = CStr(p.Attribute("d"))
                If String.IsNullOrWhiteSpace(d) Then Continue For
                Dim fillRuleAttr = CStr(p.Attribute("fill-rule"))
                Dim rule = If(String.Equals(fillRuleAttr, "evenodd", StringComparison.OrdinalIgnoreCase),
                              FillRule.EvenOdd, FillRule.Nonzero)
                Dim pg As New PathGeometry() With {.FillRule = rule}
                pg.AddGeometry(Geometry.Parse(d))
                pg.Freeze()
                group.Children.Add(pg)
            Next
            If group.Children.Count = 0 Then Return Nothing
            If group.Children.Count = 1 Then Return group.Children(0)
            group.Freeze()
            Return group
        End Using
    End Function

    Public Shared Function Render(id As String, size As Integer) As BgraImage
        If IsPlated(id) Then Return RenderPlated(id, size)
        Dim geom = LoadGlyphGeometry(id)
        Dim dv As New DrawingVisual()
        Using dc = dv.RenderOpen()
            If geom IsNot Nothing Then
                Dim scale = size / 24.0
                dc.PushTransform(New ScaleTransform(scale, scale))
                dc.DrawGeometry(ThemePalette.FrozenBrush(Tone), Nothing, geom)
                dc.Pop()
            End If
        End Using
        Dim rtb As New RenderTargetBitmap(size, size, 96.0, 96.0, PixelFormats.Pbgra32)
        rtb.Render(dv)
        Dim pbgra(size * size * 4 - 1) As Byte
        rtb.CopyPixels(pbgra, size * 4, 0)
        Dim bgra(pbgra.Length - 1) As Byte
        Dim t = Tone
        For idx = 0 To pbgra.Length - 1 Step 4
            Dim a = pbgra(idx + 3)
            If a = 0 Then
                bgra(idx) = 0
                bgra(idx + 1) = 0
                bgra(idx + 2) = 0
                bgra(idx + 3) = 0
            Else
                bgra(idx) = t.B
                bgra(idx + 1) = t.G
                bgra(idx + 2) = t.R
                bgra(idx + 3) = a
            End If
        Next
        Return New BgraImage(size, size, bgra)
    End Function

    Private Shared Function RenderPlated(id As String, size As Integer) As BgraImage
        Dim plate = PlateRect(size)
        Dim radius = plate.Width * PlateCorner
        Dim glyphSq = PlateGlyphSquare(size)
        Dim geom = LoadGlyphGeometry(PlatedGlyphId(id))

        Dim dv As New DrawingVisual()
        Using dc = dv.RenderOpen()
            Dim plateRectD As New Rect(plate.X, plate.Y, plate.Width, plate.Height)
            dc.DrawRoundedRectangle(ThemePalette.FrozenBrush(ThemePalette.AppIconPlate), Nothing, plateRectD, radius, radius)
            If geom IsNot Nothing Then
                dc.PushTransform(New TranslateTransform(glyphSq.X, glyphSq.Y))
                dc.PushTransform(New ScaleTransform(glyphSq.Width / 24.0, glyphSq.Height / 24.0))
                dc.DrawGeometry(ThemePalette.FrozenBrush(ThemePalette.AppIconInk), Nothing, geom)
                dc.Pop()
                dc.Pop()
            End If
        End Using
        Dim rtb As New RenderTargetBitmap(size, size, 96.0, 96.0, PixelFormats.Pbgra32)
        rtb.Render(dv)
        Dim pbgra(size * size * 4 - 1) As Byte
        rtb.CopyPixels(pbgra, size * 4, 0)
        Dim bgra(pbgra.Length - 1) As Byte
        For idx = 0 To pbgra.Length - 1 Step 4
            Dim a = pbgra(idx + 3)
            If a = 0 Then
                bgra(idx) = 0
                bgra(idx + 1) = 0
                bgra(idx + 2) = 0
                bgra(idx + 3) = 0
            ElseIf a = 255 Then
                bgra(idx) = pbgra(idx)
                bgra(idx + 1) = pbgra(idx + 1)
                bgra(idx + 2) = pbgra(idx + 2)
                bgra(idx + 3) = 255
            Else
                Dim ai = CInt(a)
                Dim half = ai \ 2
                bgra(idx) = CByte(Math.Min(255, (CInt(pbgra(idx)) * 255 + half) \ ai))
                bgra(idx + 1) = CByte(Math.Min(255, (CInt(pbgra(idx + 1)) * 255 + half) \ ai))
                bgra(idx + 2) = CByte(Math.Min(255, (CInt(pbgra(idx + 2)) * 255 + half) \ ai))
                bgra(idx + 3) = a
            End If
        Next
        Return New BgraImage(size, size, bgra)
    End Function

    Public Shared Function BuildIco(id As String) As Byte()
        Dim images As New List(Of Byte())()
        For Each size In Sizes
            Dim bmp = Render(id, size)
            images.Add(If(size >= 256, PngBytes(bmp), DibBytes(bmp)))
        Next
        Using ms As New MemoryStream()
            Using w As New BinaryWriter(ms)
                w.Write(CUShort(0))
                w.Write(CUShort(1))
                w.Write(CUShort(Sizes.Length))
                Dim offset = 6 + 16 * Sizes.Length
                For i = 0 To Sizes.Length - 1
                    Dim s = Sizes(i)
                    w.Write(CByte(If(s >= 256, 0, s)))
                    w.Write(CByte(If(s >= 256, 0, s)))
                    w.Write(CByte(0))
                    w.Write(CByte(0))
                    w.Write(CUShort(1))
                    w.Write(CUShort(32))
                    w.Write(CUInt(images(i).Length))
                    w.Write(CUInt(offset))
                    offset += images(i).Length
                Next
                For Each image In images
                    w.Write(image)
                Next
            End Using
            Return ms.ToArray()
        End Using
    End Function

    Public Shared Function WriteAll(folder As String) As IList(Of String)
        Directory.CreateDirectory(folder)
        Dim written As New List(Of String)()
        For Each id In AllIds
            Dim outPath = IO.Path.Combine(folder, id & ".ico")
            File.WriteAllBytes(outPath, BuildIco(id))
            written.Add(outPath)
        Next
        Return written
    End Function

    Public Shared Function EmbeddedIco(id As String) As Byte()
        Using s = GetType(BgraImage).Assembly.GetManifestResourceStream(ResourcePrefix & id & ".ico")
            If s Is Nothing Then Return Nothing
            Using ms As New MemoryStream()
                s.CopyTo(ms)
                Return ms.ToArray()
            End Using
        End Using
    End Function

    Public Shared Function ReadIco(ico As Byte()) As Dictionary(Of Integer, BgraImage)
        Dim result As New Dictionary(Of Integer, BgraImage)()
        If ico Is Nothing OrElse ico.Length < 6 Then Return result
        Using r As New BinaryReader(New MemoryStream(ico))
            If r.ReadUInt16() <> 0 OrElse r.ReadUInt16() <> 1 Then Return result
            Dim count = r.ReadUInt16()
            For i = 0 To count - 1
                If 6 + 16 * (i + 1) > ico.Length Then Exit For
                r.BaseStream.Position = 6 + 16 * i
                Dim w = CInt(r.ReadByte())
                If w = 0 Then w = 256
                r.BaseStream.Position = 6 + 16 * i + 8
                Dim length = CInt(r.ReadUInt32())
                Dim offset = CInt(r.ReadUInt32())
                If offset < 0 OrElse length <= 0 OrElse offset + length > ico.Length Then Continue For
                Dim data(length - 1) As Byte
                Array.Copy(ico, offset, data, 0, length)
                Dim bmp = If(data.Length > 8 AndAlso data(0) = &H89 AndAlso data(1) = &H50,
                             PngToImage(data), DibToImage(data, w))
                If bmp IsNot Nothing Then result(w) = bmp
            Next
        End Using
        Return result
    End Function

    Private Shared Function PngBytes(bmp As BgraImage) As Byte()
        Dim src = BitmapSource.Create(bmp.Width, bmp.Height, 96.0, 96.0, PixelFormats.Bgra32, Nothing, bmp.Pixels, bmp.Width * 4)
        Dim enc As New PngBitmapEncoder()
        enc.Frames.Add(BitmapFrame.Create(src))
        Using ms As New MemoryStream()
            enc.Save(ms)
            Return ms.ToArray()
        End Using
    End Function

    Private Shared Function DibBytes(bmp As BgraImage) As Byte()
        Dim size = bmp.Width
        Dim maskStride = ((size + 31) \ 32) * 4
        Using ms As New MemoryStream()
            Using w As New BinaryWriter(ms)
                w.Write(40)
                w.Write(size)
                w.Write(size * 2)
                w.Write(CUShort(1))
                w.Write(CUShort(32))
                w.Write(0)
                w.Write(size * size * 4 + maskStride * size)
                w.Write(0)
                w.Write(0)
                w.Write(0)
                w.Write(0)
                For y = size - 1 To 0 Step -1
                    For x = 0 To size - 1
                        Dim b, g, r, a As Byte
                        bmp.GetPixel(x, y, b, g, r, a)
                        w.Write(b)
                        w.Write(g)
                        w.Write(r)
                        w.Write(a)
                    Next
                Next
                For y = size - 1 To 0 Step -1
                    Dim row(maskStride - 1) As Byte
                    For x = 0 To size - 1
                        Dim b, g, r, a As Byte
                        bmp.GetPixel(x, y, b, g, r, a)
                        If a = 0 Then row(x \ 8) = row(x \ 8) Or CByte(&H80 >> (x Mod 8))
                    Next
                    w.Write(row)
                Next
            End Using
            Return ms.ToArray()
        End Using
    End Function

    Private Shared Function PngToImage(data As Byte()) As BgraImage
        Using ms As New MemoryStream(data)
            Dim dec As New PngBitmapDecoder(ms, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad)
            If dec.Frames.Count = 0 Then Return Nothing
            Dim frame As BitmapSource = dec.Frames(0)
            If frame.Format <> PixelFormats.Bgra32 Then
                frame = New FormatConvertedBitmap(frame, PixelFormats.Bgra32, Nothing, 0)
            End If
            Dim w = frame.PixelWidth
            Dim h = frame.PixelHeight
            Dim pixels(w * h * 4 - 1) As Byte
            frame.CopyPixels(pixels, w * 4, 0)
            Return New BgraImage(w, h, pixels)
        End Using
    End Function

    Private Shared Function DibToImage(data As Byte(), size As Integer) As BgraImage
        If data.Length < 40 + size * size * 4 OrElse BitConverter.ToInt32(data, 0) <> 40 Then Return Nothing
        If BitConverter.ToInt32(data, 4) <> size OrElse BitConverter.ToInt16(data, 14) <> 32 Then Return Nothing
        Dim pixels(size * size * 4 - 1) As Byte
        For y = 0 To size - 1
            Array.Copy(data, 40 + (size - 1 - y) * size * 4, pixels, y * size * 4, size * 4)
        Next
        Return New BgraImage(size, size, pixels)
    End Function

End Class

Public NotInheritable Class AppIcons

    Private Sub New()
    End Sub

    Public Shared Function LoadShellWindowIcon() As ImageSource
        Try
            Using s = OpenTrayIconStream()
                If s Is Nothing Then Return Nothing
                Dim dec = BitmapDecoder.Create(s, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad)
                If dec.Frames.Count > 0 Then Return dec.Frames(0)
            End Using
        Catch ex As Exception
            ShellLog.Write("load shell window icon", ex)
        End Try
        Return Nothing
    End Function

    Public Shared Function LoadDiskManagerWindowIcon() As ImageSource
        Try
            Dim bytes = MenuIcons.EmbeddedIco("app.disk-manager")
            If bytes Is Nothing Then Return Nothing
            Using ms As New MemoryStream(bytes)
                Dim dec = BitmapDecoder.Create(ms, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad)
                If dec.Frames.Count > 0 Then Return dec.Frames(0)
            End Using
        Catch ex As Exception
            ShellLog.Write("load disk manager window icon", ex)
        End Try
        Return Nothing
    End Function

    Public Shared Function OpenTrayIconStream() As Stream
        Return GetType(BgraImage).Assembly.GetManifestResourceStream("FileDOWpf.icon.ico")
    End Function

End Class
