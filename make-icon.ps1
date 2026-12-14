# Regenerate the app icon: capture the cube from ../nexus.html and center it
# in a square frame (see make-icon.py). The old version cropped a square out
# of a 1749x1216 screenshot, which is why the cube sat off-centre and bled
# off the edges. logo.svg keeps the flat geometric variant.
$ErrorActionPreference = 'Stop'
$py = (Get-Command python -ErrorAction SilentlyContinue).Source
if (-not $py) { throw "python not found - install Python + Pillow (pip install pillow numpy), or keep the existing Icon.png / icon.ico as-is" }
& $py (Join-Path $PSScriptRoot 'make-icon.py')
if ($LASTEXITCODE -ne 0) { throw "make-icon.py failed ($LASTEXITCODE)" }
