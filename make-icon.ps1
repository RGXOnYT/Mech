Add-Type -AssemblyName System.Drawing

$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$srcPath = Join-Path $root 'Icon.png'
$src = [System.Drawing.Image]::FromFile($srcPath)

# The source is 1749x1216 with the cube centred. A square crop that starts a
# little left of centre keeps the whole cube and its glow, and gives Windows a
# square icon instead of a stretched one.
$side = 1216
$cropX = 150
$crop = New-Object System.Drawing.Rectangle($cropX, 0, $side, $side)

function New-Square([int]$size) {
    $bmp = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
    $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
    $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
    $g.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
    $dest = New-Object System.Drawing.Rectangle(0, 0, $size, $size)
    $g.DrawImage($src, $dest, $crop, [System.Drawing.GraphicsUnit]::Pixel)
    $g.Dispose()
    return $bmp
}

# Wails uses this for the window and installer artwork.
$app = New-Square 1024
$app.Save((Join-Path $root 'desktop\build\appicon.png'), [System.Drawing.Imaging.ImageFormat]::Png)
$app.Dispose()

$sizes = @(16, 24, 32, 48, 64, 128, 256)
$pngs = @()
foreach ($size in $sizes) {
    $bmp = New-Square $size
    $ms = New-Object System.IO.MemoryStream
    $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
    $bmp.Dispose()
    $pngs += ,$ms.ToArray()
}

$out = New-Object System.IO.MemoryStream
$bw = New-Object System.IO.BinaryWriter($out)
$bw.Write([UInt16]0)             # reserved
$bw.Write([UInt16]1)             # type: icon
$bw.Write([UInt16]$sizes.Count)  # image count

$offset = 6 + 16 * $sizes.Count
for ($i = 0; $i -lt $sizes.Count; $i++) {
    $size = $sizes[$i]
    $dim = if ($size -ge 256) { 0 } else { $size }
    $bw.Write([Byte]$dim)        # width (0 means 256)
    $bw.Write([Byte]$dim)        # height
    $bw.Write([Byte]0)           # palette count
    $bw.Write([Byte]0)           # reserved
    $bw.Write([UInt16]1)         # colour planes
    $bw.Write([UInt16]32)        # bits per pixel
    $bw.Write([UInt32]$pngs[$i].Length)
    $bw.Write([UInt32]$offset)
    $offset += $pngs[$i].Length
}
foreach ($png in $pngs) { $bw.Write($png) }
$bw.Flush()
[System.IO.File]::WriteAllBytes((Join-Path $root 'desktop\build\windows\icon.ico'), $out.ToArray())
$bw.Dispose()
$out.Dispose()
$src.Dispose()

Write-Output ("icon.ico: {0} bytes, appicon.png written" -f (Get-Item (Join-Path $root 'desktop\build\windows\icon.ico')).Length)
