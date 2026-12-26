' Copyright (c) SZA. All rights reserved.

Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows
Imports System.Windows.Media
Imports System.Windows.Media.Imaging

' The contact sheet of the colour lab (FILEDO-0588): a capture aid for the owner's eye, never a gate.
' With FILEDO_COLOUR_SHEET naming a folder, each lab also pictures what it measures and writes one PNG
' per scheme and mode there; unset, nothing is rendered. No Commander type appears here, so the file is
' linked into the GUI shell too. tests/colour-sheet.ps1 runs both programs this way.
Friend Module ContactSheet

    Public Const FolderVariable As String = "FILEDO_COLOUR_SHEET"

    Private Const SheetWidth As Double = 2600
    Private Const Gap As Double = 16
    Private Const CaptionHeight As Double = 20

    Friend NotInheritable Class Tile
        Public Label As String
        Public Picture As BitmapSource
    End Class

    Private Function Folder() As String
        Return Environment.GetEnvironmentVariable(FolderVariable)
    End Function

    ' Pictures a laid-out element as it is now, over back (a popup or a bench may paint no surface).
    Public Sub Shot(tiles As List(Of Tile), label As String, element As FrameworkElement, back As Color)
        If String.IsNullOrEmpty(Folder()) Then Return
        Dim width = Math.Ceiling(element.ActualWidth)
        Dim height = Math.Ceiling(element.ActualHeight)
        If width < 1 OrElse height < 1 Then Return
        Dim area As New Rect(0, 0, width, height)
        Dim visual As New DrawingVisual()
        ' An element at its parent's corner is rendered as it is: a VisualBrush over the whole window changes
        ' what the lab reads from its list afterwards. One placed elsewhere needs the brush to lose its offset.
        Dim atCorner = VisualTreeHelper.GetOffset(element).Length = 0
        Using dc = visual.RenderOpen()
            dc.DrawRectangle(New SolidColorBrush(back), Nothing, area)
            If Not atCorner Then
                dc.DrawRectangle(New VisualBrush(element) With {.Stretch = Stretch.None, .AlignmentX = AlignmentX.Left,
                                                                .AlignmentY = AlignmentY.Top}, Nothing, area)
            End If
        End Using
        Dim bitmap = Render(visual, width, height)
        If atCorner Then bitmap.Render(element)
        tiles.Add(New Tile() With {.Label = label, .Picture = bitmap})
    End Sub

    ' The tiles left to right, wrapped, each under its label; writes <folder>\<name>.png.
    Public Sub Save(name As String, tiles As List(Of Tile))
        Dim target = Folder()
        If String.IsNullOrEmpty(target) OrElse tiles.Count = 0 Then Return
        Dim places As New List(Of Point)()
        Dim x = Gap, y = Gap, row = 0.0, widest = SheetWidth
        For Each item In tiles
            Dim w = Math.Max(item.Picture.Width, 420)
            If x > Gap AndAlso x + w + Gap > SheetWidth Then
                x = Gap
                y += row + Gap
                row = 0
            End If
            places.Add(New Point(x, y))
            x += w + Gap
            widest = Math.Max(widest, x)
            row = Math.Max(row, item.Picture.Height + CaptionHeight)
        Next
        Dim height = Math.Ceiling(y + row + Gap)
        Dim visual As New DrawingVisual()
        Using dc = visual.RenderOpen()
            dc.DrawRectangle(Brushes.Gray, Nothing, New Rect(0, 0, widest, height))
            For i = 0 To tiles.Count - 1
                Dim caption As New FormattedText(name & "  " & tiles(i).Label, CultureInfo.InvariantCulture,
                                                 FlowDirection.LeftToRight, New Typeface("Segoe UI"), 13, Brushes.White, 1.0)
                dc.DrawText(caption, places(i))
                dc.DrawImage(tiles(i).Picture, New Rect(places(i).X, places(i).Y + CaptionHeight,
                                                        tiles(i).Picture.Width, tiles(i).Picture.Height))
            Next
        End Using
        Directory.CreateDirectory(target)
        Dim png As New PngBitmapEncoder()
        png.Frames.Add(BitmapFrame.Create(Render(visual, widest, height)))
        Using out = File.Create(Path.Combine(target, name & ".png"))
            png.Save(out)
        End Using
    End Sub

    Private Function Render(visual As DrawingVisual, width As Double, height As Double) As RenderTargetBitmap
        Dim bitmap As New RenderTargetBitmap(CInt(Math.Ceiling(width)), CInt(Math.Ceiling(height)), 96, 96, PixelFormats.Pbgra32)
        bitmap.Render(visual)
        Return bitmap
    End Function

End Module
