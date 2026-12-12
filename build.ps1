# Build the MechGo desktop app and put the ONE binary at .\mech.exe.
#
#   ./build.ps1
#
# Wails (not plain `go build`) is required: only `wails build` produces a
# working window. The plain-go binary at desktop.exe showed an Error window
# — that file is deleted on purpose; this script is the only supported way
# to produce a launchable exe, and it always lands at the same path.
$ErrorActionPreference = 'Stop'

$wails = Join-Path $env:USERPROFILE 'go\bin\wails.exe'
if (-not (Test-Path $wails)) { throw "wails not found at $wails (go install github.com/wailsapp/wails/v2/cmd/wails@latest)" }

# A running mech.exe locks its own file; stop it so the copy cannot fail
# halfway and leave a half-written binary behind.
Get-Process mech -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 300

$env:CGO_ENABLED = '0'
Push-Location (Join-Path $PSScriptRoot 'desktop')
try {
    & $wails build -skipbindings
    if ($LASTEXITCODE -ne 0) { throw "wails build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}

$built = Join-Path $PSScriptRoot 'desktop\build\bin\mech.exe'
if (-not (Test-Path $built)) { throw "build output missing: $built" }
Copy-Item $built (Join-Path $PSScriptRoot 'mech.exe') -Force
Write-Output "built: $(Join-Path $PSScriptRoot 'mech.exe')"
Write-Output "launch with .\mech.exe"
