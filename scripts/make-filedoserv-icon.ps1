#Requires -Version 7.0
<#
.SYNOPSIS
  Generates the dedicated icon for filedoserv.exe (FileDO Index Service).

.DESCRIPTION
  filedoserv is intentionally excluded from shipped FileDO packages and from
  assets/identity/identity-manifest.json (FILEDO-1011, check-no-filedoserv.ps1).
  This standalone script deterministically renders cmd/filedoserv/filedoserv.ico
  at 96 DPI with PNG-encoded frames (16, 24, 32, 48, 64, 128, 256 px).

  Design:
    - Shared FileDO dark emerald-obsidian plate and mint outer border
    - Distinct 3-tier cyan-teal server / disk-index stack with neon-mint LEDs
      and clean horizontal index bars
    - Bottom-right mint service gear badge on a dark cutout halo
      (at 16 px, a bold solid ring stays razor-sharp in Task Manager)

  Usage:
    pwsh -NoProfile -File scripts/make-filedoserv-icon.ps1
    pwsh -NoProfile -File scripts/make-filedoserv-icon.ps1 -Check
    pwsh -NoProfile -File scripts/make-filedoserv-icon.ps1 -Preview temp/evidence/filedoserv-icon-preview.png

  Exit codes: 0 = PASS / written, 1 = FAIL (-Check mismatch or missing), 2 = COULD NOT VERIFY.
#>
[CmdletBinding()]
param(
    [switch]$Check,
    [string]$Preview
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing

$root = Split-Path $PSScriptRoot -Parent
. (Join-Path $PSScriptRoot 'filedo-cli.ps1')

$targetIco = Join-Path $root 'cmd\filedoserv\filedoserv.ico'
$icoSizes = @(16, 24, 32, 48, 64, 128, 256)

function Exit-Verdict([int]$Code, [string]$Text) {
    Write-Output "filedoserv-icon: $Text"
    exit $Code
}

if ($Check -and $Preview) {
    Exit-Verdict 2 'COULD NOT VERIFY (-Check writes nothing, so it cannot write -Preview)'
}

# Palette: FileDO family plate + distinct cyan-teal server/index hue
$cBgDark      = [System.Drawing.Color]::FromArgb(255, 10, 16, 12)     # #0A100C
$cBgSurface   = [System.Drawing.Color]::FromArgb(255, 15, 26, 18)     # #0F1A12
$cBgPlateEnd  = [System.Drawing.Color]::FromArgb(255, 8, 14, 10)      # #080E0A
$cBorderOuter = [System.Drawing.Color]::FromArgb(180, 94, 214, 132)   # #5ED684 (alpha 180)
$cTrack       = [System.Drawing.Color]::FromArgb(25, 94, 214, 132)    # #5ED684 (alpha 25)
$cAccentMint  = [System.Drawing.Color]::FromArgb(255, 94, 214, 132)   # #5ED684
$cAccentNeon  = [System.Drawing.Color]::FromArgb(255, 0, 230, 118)    # #00E676
$cAccentLight = [System.Drawing.Color]::FromArgb(255, 167, 243, 208)  # #A7F3D0
$cBladeTop    = [System.Drawing.Color]::FromArgb(255, 14, 165, 233)   # #0EA5E9
$cBladeBottom = [System.Drawing.Color]::FromArgb(255, 3, 105, 161)    # #0369A1
$cBladeStroke = [System.Drawing.Color]::FromArgb(255, 125, 211, 252)  # #7DD3FC
$cIndexBar    = [System.Drawing.Color]::FromArgb(255, 224, 242, 254)  # #E0F2FE

function New-Canvas([int]$W, [int]$H) {
    $bmp = [System.Drawing.Bitmap]::new($W, $H)
    $bmp.SetResolution(96.0, 96.0)
    return $bmp
}

function New-RoundedRectPath([float]$X, [float]$Y, [float]$W, [float]$H, [float]$R) {
    $path = [System.Drawing.Drawing2D.GraphicsPath]::new()
    $maxR = [float]([Math]::Min($W, $H) / 2.0)
    $radius = [float][Math]::Min($R, $maxR)
    if ($radius -le 0.01) {
        $path.AddRectangle([System.Drawing.RectangleF]::new($X, $Y, $W, $H))
        return $path
    }
    $d = [float]($radius * 2.0)
    $path.AddArc($X, $Y, $d, $d, 180.0, 90.0)
    $path.AddArc([float]($X + $W - $d), $Y, $d, $d, 270.0, 90.0)
    $path.AddArc([float]($X + $W - $d), [float]($Y + $H - $d), $d, $d, 0.0, 90.0)
    $path.AddArc($X, [float]($Y + $H - $d), $d, $d, 90.0, 90.0)
    $path.CloseFigure()
    return $path
}

function New-GearPath([float]$Cx, [float]$Cy, [float]$OuterR, [float]$RootR, [float]$HoleR, [int]$Teeth) {
    $path = [System.Drawing.Drawing2D.GraphicsPath]::new()
    $path.FillMode = [System.Drawing.Drawing2D.FillMode]::Alternate
    $pts = [System.Collections.Generic.List[System.Drawing.PointF]]::new()
    $step = (2.0 * [Math]::PI) / $Teeth
    # Flat-tipped geometric gear teeth with clean flank transitions
    $fractions = @(
        @{ F = -0.34; R = $RootR },
        @{ F = -0.20; R = $OuterR },
        @{ F =  0.20; R = $OuterR },
        @{ F =  0.34; R = $RootR }
    )
    for ($i = 0; $i -lt $Teeth; $i++) {
        $base = $i * $step - ([Math]::PI / 2.0)
        foreach ($pt in $fractions) {
            $ang = $base + $pt.F * $step
            $px = [float]($Cx + $pt.R * [Math]::Cos($ang))
            $py = [float]($Cy + $pt.R * [Math]::Sin($ang))
            $pts.Add([System.Drawing.PointF]::new($px, $py))
        }
    }
    $path.AddPolygon($pts.ToArray())
    if ($HoleR -gt 0.01) {
        $path.AddEllipse([float]($Cx - $HoleR), [float]($Cy - $HoleR), [float]($HoleR * 2.0), [float]($HoleR * 2.0))
    }
    return $path
}

function Fill-RoundedRect([System.Drawing.Graphics]$G, [float]$X, [float]$Y, [float]$W, [float]$H, [float]$R, [System.Drawing.Brush]$Brush) {
    $p = New-RoundedRectPath $X $Y $W $H $R
    try { $G.FillPath($Brush, $p) } finally { $p.Dispose() }
}

function Stroke-RoundedRect([System.Drawing.Graphics]$G, [float]$X, [float]$Y, [float]$W, [float]$H, [float]$R, [System.Drawing.Pen]$Pen) {
    $p = New-RoundedRectPath $X $Y $W $H $R
    try { $G.DrawPath($Pen, $p) } finally { $p.Dispose() }
}

function Render-ServiceIcon([int]$Size) {
    $scale = [float]$Size / 256.0
    $small = $Size -le 32
    $full  = $Size -ge 64

    $bmp = New-Canvas $Size $Size
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.SmoothingMode     = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
    $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $g.Clear([System.Drawing.Color]::Transparent)

    try {
        # 1. Shared FileDO plate
        $pad     = if ($small) { [float](1.0 * $scale) } else { [float](14.0 * $scale) }
        $cornerR = if ($small) { [float](6.0 * $scale) } else { [float](48.0 * $scale) }
        $plateW  = [float]($Size - 2.0 * $pad)
        $plateH  = $plateW

        $plateBrush = [System.Drawing.Drawing2D.LinearGradientBrush]::new(
            [System.Drawing.PointF]::new($pad, $pad),
            [System.Drawing.PointF]::new([float]($pad + $plateW), [float]($pad + $plateH)),
            $cBgSurface,
            $cBgPlateEnd
        )
        try { Fill-RoundedRect $g $pad $pad $plateW $plateH $cornerR $plateBrush } finally { $plateBrush.Dispose() }

        # Faint circuit tracks on full form only (matching icon.ico)
        if ($full) {
            $trackPen = [System.Drawing.Pen]::new($cTrack, [float](1.5 * $scale))
            try {
                $g.DrawLine($trackPen, [float]($pad + 20 * $scale), [float]($pad + 34 * $scale), [float]($pad + 60 * $scale), [float]($pad + 34 * $scale))
                $g.DrawLine($trackPen, [float]($pad + 60 * $scale), [float]($pad + 34 * $scale), [float]($pad + 80 * $scale), [float]($pad + 54 * $scale))
                $g.DrawLine($trackPen, [float]($pad + $plateW - 60 * $scale), [float]($pad + $plateH - 28 * $scale), [float]($pad + $plateW - 20 * $scale), [float]($pad + $plateH - 28 * $scale))
            } finally { $trackPen.Dispose() }
        }

        $borderPen = [System.Drawing.Pen]::new($cBorderOuter, [float][Math]::Max(1.0, 2.5 * $scale))
        try { Stroke-RoundedRect $g $pad $pad $plateW $plateH $cornerR $borderPen } finally { $borderPen.Dispose() }

        # 2. 3-tier cyan-teal server / disk-index stack
        if ($full) {
            $bx = 46.0; $bw = 164.0; $bh = 36.0; $br = 9.0
            $bladeYs = @(54.0, 106.0, 158.0)
            $ledCx = 66.0; $ledR = 7.0
            $barX = 86.0; $barH = 7.0
            $barEnds = @(192.0, 192.0, 136.0)
        } elseif (-not $small) {
            $bx = 42.0; $bw = 172.0; $bh = 40.0; $br = 9.0
            $bladeYs = @(48.0, 102.0, 156.0)
            $ledCx = 64.0; $ledR = 8.0
            $barX = 86.0; $barH = 8.5
            $barEnds = @(196.0, 196.0, 136.0)
        } else {
            $bx = 28.0; $bw = 200.0; $bh = 46.0; $br = 10.0
            $bladeYs = @(34.0, 105.0, 176.0)
            $ledCx = 0.0; $ledR = 0.0
            $barX = 0.0; $barH = 0.0
            $barEnds = @()
        }

        $ledBrush = [System.Drawing.SolidBrush]::new($cAccentNeon)
        $barBrush = [System.Drawing.SolidBrush]::new($cIndexBar)
        $bladePen = [System.Drawing.Pen]::new($cBladeStroke, [float][Math]::Max(1.0, 2.0 * $scale))

        try {
            for ($i = 0; $i -lt 3; $i++) {
                $x = [float]($bx * $scale)
                $y = [float]($bladeYs[$i] * $scale)
                $w = [float]($bw * $scale)
                $h = [float]($bh * $scale)
                $r = [float]($br * $scale)

                $bladeBrush = [System.Drawing.Drawing2D.LinearGradientBrush]::new(
                    [System.Drawing.PointF]::new($x, $y),
                    [System.Drawing.PointF]::new($x, [float]($y + $h)),
                    $cBladeTop,
                    $cBladeBottom
                )
                try { Fill-RoundedRect $g $x $y $w $h $r $bladeBrush } finally { $bladeBrush.Dispose() }

                if (-not $small) {
                    Stroke-RoundedRect $g $x $y $w $h $r $bladePen
                    $lx = [float](($ledCx - $ledR) * $scale)
                    $ly = [float](($bladeYs[$i] + $bh / 2.0 - $ledR) * $scale)
                    $ld = [float]($ledR * 2.0 * $scale)
                    $g.FillEllipse($ledBrush, $lx, $ly, $ld, $ld)

                    $ix = [float]($barX * $scale)
                    $iw = [float](($barEnds[$i] - $barX) * $scale)
                    $ih = [float]($barH * $scale)
                    $iy = [float](($bladeYs[$i] + $bh / 2.0 - $barH / 2.0) * $scale)
                    Fill-RoundedRect $g $ix $iy $iw $ih ([float]($ih / 2.0)) $barBrush
                } else {
                    # High-contrast rectangular status indicator on left of each blade
                    $lx = [float](40.0 * $scale)
                    $lw = [float](26.0 * $scale)
                    $lh = [float](24.0 * $scale)
                    $ly = [float](($bladeYs[$i] + ($bh - 24.0) / 2.0) * $scale)
                    Fill-RoundedRect $g $lx $ly $lw $lh ([float](4.0 * $scale)) $ledBrush

                    # Subtle clean bright horizontal bar on small > 16 px so blades read as an index stack
                    if ($Size -gt 16) {
                        $ix = [float](82.0 * $scale)
                        $iEnd = if ($i -eq 2) { 128.0 } else { 208.0 }
                        $iw = [float](($iEnd - 82.0) * $scale)
                        $ih = [float](14.0 * $scale)
                        $iy = [float](($bladeYs[$i] + ($bh - 14.0) / 2.0) * $scale)
                        Fill-RoundedRect $g $ix $iy $iw $ih ([float]($ih / 2.0)) $barBrush
                    }
                }
            }
        } finally {
            $ledBrush.Dispose()
            $barBrush.Dispose()
            $bladePen.Dispose()
        }

        # 3. Bottom-right service gear badge with dark cutout halo
        if ($full) {
            $gcx = 186.0; $gcy = 186.0; $cutR = 46.0; $outerR = 36.0; $rootR = 26.0; $holeR = 12.0; $teeth = 8
        } elseif (-not $small) {
            $gcx = 184.0; $gcy = 184.0; $cutR = 48.0; $outerR = 38.0; $rootR = 27.0; $holeR = 12.0; $teeth = 6
        } else {
            $gcx = 188.0; $gcy = 188.0; $cutR = 54.0; $outerR = 42.0; $rootR = 30.0; $holeR = 16.0; $teeth = 6
        }

        $cx = [float]($gcx * $scale)
        $cy = [float]($gcy * $scale)
        $cr = [float]($cutR * $scale)

        $cutBrush = [System.Drawing.SolidBrush]::new($cBgDark)
        try {
            $g.FillEllipse($cutBrush, [float]($cx - $cr), [float]($cy - $cr), [float]($cr * 2.0), [float]($cr * 2.0))
        } finally { $cutBrush.Dispose() }

        $or = [float]($outerR * $scale)
        $rr = [float]($rootR * $scale)
        $hr = [float]($holeR * $scale)

        if ($Size -eq 16) {
            # Razor-sharp solid mint ring with dark center hole at 16x16 (no tooth aliasing mush)
            $ringBrush = [System.Drawing.SolidBrush]::new($cAccentMint)
            $holeBrush = [System.Drawing.SolidBrush]::new($cBgDark)
            try {
                $g.FillEllipse($ringBrush, [float]($cx - $or), [float]($cy - $or), [float]($or * 2.0), [float]($or * 2.0))
                $g.FillEllipse($holeBrush, [float]($cx - $hr), [float]($cy - $hr), [float]($hr * 2.0), [float]($hr * 2.0))
            } finally {
                $ringBrush.Dispose()
                $holeBrush.Dispose()
            }
        } else {
            $gearPath = New-GearPath $cx $cy $or $rr $hr $teeth
            $gearBrush = [System.Drawing.Drawing2D.LinearGradientBrush]::new(
                [System.Drawing.PointF]::new([float]($cx - $or), [float]($cy - $or)),
                [System.Drawing.PointF]::new([float]($cx + $or), [float]($cy + $or)),
                $cAccentLight,
                $cAccentMint
            )
            try { $g.FillPath($gearBrush, $gearPath) } finally {
                $gearBrush.Dispose()
                $gearPath.Dispose()
            }
        }
    } finally {
        $g.Dispose()
    }
    return $bmp
}

function Save-MultiFrameIcon([string]$IcoPath, [System.Drawing.Bitmap[]]$Bitmaps) {
    $dir = Split-Path -Parent $IcoPath
    if ($dir -and -not (Test-FileDoPath $dir)) { New-FileDoDirectory -Path $dir }
    $fs = [System.IO.FileStream]::new($IcoPath, [System.IO.FileMode]::Create)
    try {
        $bw = [System.IO.BinaryWriter]::new($fs)
        $count = $Bitmaps.Length
        $bw.Write([uint16]0)
        $bw.Write([uint16]1)
        $bw.Write([uint16]$count)

        $pngList = [System.Collections.Generic.List[byte[]]]::new()
        foreach ($b in $Bitmaps) {
            $ms = [System.IO.MemoryStream]::new()
            try {
                $b.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
                $pngList.Add($ms.ToArray())
            } finally { $ms.Dispose() }
        }

        $offset = 6 + (16 * $count)
        for ($i = 0; $i -lt $count; $i++) {
            $b = $Bitmaps[$i]
            $bytes = $pngList[$i]
            $w = if ($b.Width -ge 256) { [byte]0 } else { [byte]$b.Width }
            $h = if ($b.Height -ge 256) { [byte]0 } else { [byte]$b.Height }
            $bw.Write([byte]$w)
            $bw.Write([byte]$h)
            $bw.Write([byte]0)
            $bw.Write([byte]0)
            $bw.Write([uint16]1)
            $bw.Write([uint16]32)
            $bw.Write([uint32]$bytes.Length)
            $bw.Write([uint32]$offset)
            $offset += $bytes.Length
        }
        for ($i = 0; $i -lt $count; $i++) {
            $bw.Write($pngList[$i])
        }
        $bw.Flush()
    } finally {
        $fs.Dispose()
    }
}

function Write-PreviewSheet([string]$PreviewPath, [System.Drawing.Bitmap[]]$Frames) {
    $frameBySize = @{}
    for ($i = 0; $i -lt $icoSizes.Length; $i++) {
        $frameBySize[$icoSizes[$i]] = $Frames[$i]
    }
    $fullPreview = if ([IO.Path]::IsPathRooted($PreviewPath)) { $PreviewPath } else { Join-Path $root $PreviewPath }
    $dir = Split-Path -Parent $fullPreview
    if ($dir -and -not (Test-FileDoPath $dir)) { New-FileDoDirectory -Path $dir }

    $sheetW = 1180
    $sheetH = 680
    $canvas = New-Canvas $sheetW $sheetH
    $g = [System.Drawing.Graphics]::FromImage($canvas)
    $g.SmoothingMode     = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
    $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::ClearTypeGridFit

    $darkBg  = [System.Drawing.SolidBrush]::new([System.Drawing.Color]::FromArgb(255, 24, 24, 27))
    $lightBg = [System.Drawing.SolidBrush]::new([System.Drawing.Color]::FromArgb(255, 243, 244, 246))
    $txtLight = [System.Drawing.SolidBrush]::new([System.Drawing.Color]::FromArgb(255, 240, 242, 245))
    $txtDark  = [System.Drawing.SolidBrush]::new([System.Drawing.Color]::FromArgb(255, 30, 32, 36))
    $txtMuted = [System.Drawing.SolidBrush]::new([System.Drawing.Color]::FromArgb(255, 160, 168, 178))
    $fTitle = [System.Drawing.Font]::new('Segoe UI', 14.0, [System.Drawing.FontStyle]::Bold)
    $fLabel = [System.Drawing.Font]::new('Segoe UI', 10.0)

    try {
        # Top half: dark background (Task Manager dark mode)
        $g.FillRectangle($darkBg, 0, 0, $sheetW, 516)
        # Bottom half: light background (Explorer Properties dialog)
        $g.FillRectangle($lightBg, 0, 516, $sheetW, 164)

        $g.DrawString('FileDO Family Comparison (256 px): filedo.exe  |  filedo_commander.exe  |  filedoserv.exe', $fTitle, $txtLight, 24.0, 18.0)

        $filedoPngPath = Join-Path $root 'assets\icon.png'
        $cmdPngPath    = Join-Path $root 'assets\commander.png'
        $fImg = [System.Drawing.Image]::FromFile($filedoPngPath)
        $cImg = [System.Drawing.Image]::FromFile($cmdPngPath)
        try {
            $g.DrawImage($fImg, 28, 56, 180, 180)
            $g.DrawString('filedo.exe', $fLabel, $txtMuted, 82.0, 242.0)

            $g.DrawImage($cImg, 236, 56, 180, 180)
            $g.DrawString('filedo_commander.exe', $fLabel, $txtMuted, 256.0, 242.0)
        } finally {
            $fImg.Dispose()
            $cImg.Dispose()
        }

        $g.DrawImage($frameBySize[256], 444, 56, 180, 180)
        $g.DrawString('filedoserv.exe (new)', $fLabel, $txtLight, 468.0, 242.0)

        # Native sizes on dark background
        $g.DrawString('Native sizes (dark):', $fLabel, $txtMuted, 668.0, 56.0)
        $nx = 668
        foreach ($s in 128, 64, 48, 32, 24, 16) {
            $g.DrawImage($frameBySize[$s], $nx, 88, $s, $s)
            $g.DrawString("${s}px", $fLabel, $txtMuted, [float]$nx, 224.0)
            $nx += [Math]::Max($s + 18, 52)
        }

        # 4x NearestNeighbor zoomed pixels on dark background
        $g.DrawString('4x pixel view (NearestNeighbor, dark):', $fLabel, $txtMuted, 28.0, 274.0)
        $prevInterp = $g.InterpolationMode
        $prevOffset = $g.PixelOffsetMode
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::NearestNeighbor
        $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::Half
        $zx = 28
        foreach ($s in 48, 32, 24, 16) {
            $zw = $s * 4
            $g.DrawImage($frameBySize[$s], $zx, 298, $zw, $zw)
            $g.DrawString("${s}px x4", $fLabel, $txtMuted, [float]$zx, [float](298 + $zw + 4))
            $zx += $zw + 28
        }
        $g.InterpolationMode = $prevInterp
        $g.PixelOffsetMode   = $prevOffset

        # Light strip icons: 16..64 native + 4x small
        $g.DrawString('Light background (Explorer Properties / light Task Manager):', $fLabel, $txtDark, 28.0, 528.0)
        $lx = 28
        foreach ($s in 64, 48, 32, 24, 16) {
            $g.DrawImage($frameBySize[$s], $lx, 564, $s, $s)
            $g.DrawString("${s}px", $fLabel, $txtDark, [float]$lx, 636.0)
            $lx += [Math]::Max($s + 28, 64)
        }
        $g.DrawString('4x (light):', $fLabel, $txtDark, 440.0, 528.0)
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::NearestNeighbor
        $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::Half
        $lx = 440
        foreach ($s in 24, 16) {
            $zw = $s * 4
            $g.DrawImage($frameBySize[$s], $lx, 556, $zw, $zw)
            $g.DrawString("${s}px x4", $fLabel, $txtDark, [float]$lx, [float](556 + $zw + 4))
            $lx += $zw + 36
        }
        $g.InterpolationMode = $prevInterp
        $g.PixelOffsetMode   = $prevOffset

        # Also show side-by-side 16px & 24px (Task Manager scale) of all 3 products on dark
        $g.DrawString('Task Manager 16px / 24px comparison:', $fLabel, $txtLight, 668.0, 274.0)
        $fIco = [System.Drawing.Icon]::new((Join-Path $root 'assets\icon.ico'), 16, 16)
        $cIco = [System.Drawing.Icon]::new((Join-Path $root 'assets\commander.ico'), 16, 16)
        try {
            $f16 = $fIco.ToBitmap()
            $c16 = $cIco.ToBitmap()
            try {
                $g.DrawImage($f16, 668, 306, 16, 16)
                $g.DrawString('filedo.exe', $fLabel, $txtLight, 692.0, 305.0)
                $g.DrawImage($c16, 668, 330, 16, 16)
                $g.DrawString('filedo_commander.exe', $fLabel, $txtLight, 692.0, 329.0)
                $g.DrawImage($frameBySize[16], 668, 354, 16, 16)
                $g.DrawString('filedoserv.exe', $fLabel, $txtLight, 692.0, 353.0)

                $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::NearestNeighbor
                $g.PixelOffsetMode   = [System.Drawing.Drawing2D.PixelOffsetMode]::Half
                $g.DrawImage($f16, 890, 302, 64, 64)
                $g.DrawImage($c16, 974, 302, 64, 64)
                $g.DrawImage($frameBySize[16], 1058, 302, 64, 64)
                $g.DrawString('16x4', $fLabel, $txtMuted, 890.0, 370.0)
                $g.DrawString('16x4', $fLabel, $txtMuted, 974.0, 370.0)
                $g.DrawString('16x4', $fLabel, $txtMuted, 1058.0, 370.0)
            } finally {
                $f16.Dispose()
                $c16.Dispose()
            }
        } finally {
            $fIco.Dispose()
            $cIco.Dispose()
        }

        $canvas.Save($fullPreview, [System.Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $darkBg.Dispose(); $lightBg.Dispose(); $txtLight.Dispose(); $txtDark.Dispose(); $txtMuted.Dispose()
        $fTitle.Dispose(); $fLabel.Dispose()
        $g.Dispose()
        $canvas.Dispose()
    }
}

$scratch = $null
$frames = @()
try {
    $frames = @(foreach ($s in $icoSizes) { Render-ServiceIcon $s })

    if ($Check) {
        if (-not (Test-FileDoPath -Path $targetIco -PathType Leaf)) {
            Exit-Verdict 1 'FAIL (cmd/filedoserv/filedoserv.ico is missing)'
        }
        $scratch = Join-Path ([IO.Path]::GetTempPath()) ('filedoserv-icon-' + [guid]::NewGuid().ToString('N'))
        New-FileDoDirectory -Path $scratch
        $tempIco = Join-Path $scratch 'filedoserv.ico'
        Save-MultiFrameIcon -IcoPath $tempIco -Bitmaps $frames
        $want = Get-FileDoSha256 -Path $tempIco
        $have = Get-FileDoSha256 -Path $targetIco
        if ($want -ne $have) {
            Exit-Verdict 1 "FAIL (cmd/filedoserv/filedoserv.ico differs: have $have, want $want)"
        }
        Exit-Verdict 0 "PASS (cmd/filedoserv/filedoserv.ico matches, sha256 $($have.Substring(0, 12)), $($icoSizes.Count) frames)"
    }

    Save-MultiFrameIcon -IcoPath $targetIco -Bitmaps $frames
    if ($Preview) {
        Write-PreviewSheet -PreviewPath $Preview -Frames $frames
    }
    $sha = Get-FileDoSha256 -Path $targetIco
    Exit-Verdict 0 "PASS (wrote cmd/filedoserv/filedoserv.ico, sha256 $($sha.Substring(0, 12)), $($icoSizes.Count) frames)"
} catch {
    Exit-Verdict 2 "COULD NOT VERIFY ($($_.Exception.Message))"
} finally {
    foreach ($f in $frames) { if ($f) { $f.Dispose() } }
    if ($scratch -and (Test-FileDoPath -Path $scratch)) {
        Remove-FileDoItem -Path $scratch -Permanent -IgnoreErrors
    }
}
