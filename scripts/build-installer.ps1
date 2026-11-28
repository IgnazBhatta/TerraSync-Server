# Builds dist\TerrariaSync-Setup.exe — one file that installs everything on the
# other PC: the app, rclone, the Google Drive login, settings and a shortcut.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-installer.ps1
#   (or just double-click  scripts\Build installer.cmd )
#
# The Google Drive login is copied from %APPDATA%\rclone\rclone.conf, so connect
# Drive once on THIS PC first (TerrariaSync -> Settings -> Set up Google Drive).
# Use -AllowNoCloud to build without it (the other PC then has to sign in).
param(
  [switch]$AllowNoCloud,
  [string]$ZeroTierNetwork = ''
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root

function Find-Go {
  $candidates = @(
    (Join-Path $env:LOCALAPPDATA 'Temp\opencode\gotool\go\bin\go.exe'),
    'C:\Program Files\Go\bin\go.exe',
    'C:\Go\bin\go.exe'
  )
  foreach ($c in $candidates) { if (Test-Path $c) { return $c } }
  $cmd = Get-Command go -ErrorAction SilentlyContinue
  if ($cmd) { return $cmd.Source }
  throw "Go was not found. Install Go, or put go.exe in one of: $($candidates -join ', ')"
}

$go = Find-Go
$env:GOTOOLCHAIN = 'local'
if (-not $env:GOCACHE) { $env:GOCACHE = Join-Path $env:LOCALAPPDATA 'Temp\opencode\gocache' }
if (-not $env:GOPATH)  { $env:GOPATH  = Join-Path $env:LOCALAPPDATA 'Temp\opencode\gopath' }

Write-Host "1/5  Building the app..."
New-Item -ItemType Directory -Force dist | Out-Null
& $go build -trimpath -ldflags "-s -w -H windowsgui" -o dist\TerrariaSync.exe .
if ($LASTEXITCODE -ne 0) { throw "app build failed" }

if (-not (Test-Path 'dist\rclone.exe')) {
  Write-Host "     downloading rclone (85 MB, once)..."
  $zip = 'dist\rclone-download.zip'
  Invoke-WebRequest -Uri 'https://downloads.rclone.org/rclone-current-windows-amd64.zip' -OutFile $zip -UseBasicParsing
  Expand-Archive -Path $zip -DestinationPath 'dist\rclone-download' -Force
  $found = Get-ChildItem 'dist\rclone-download' -Recurse -Filter 'rclone.exe' | Select-Object -First 1
  if (-not $found) { throw "rclone.exe was not found inside the download" }
  Copy-Item $found.FullName 'dist\rclone.exe' -Force
  Remove-Item -Recurse -Force 'dist\rclone-download', $zip
}

Write-Host "2/5  Collecting the files to ship..."
$assets = Join-Path $root 'installer\assets'
New-Item -ItemType Directory -Force $assets | Out-Null
Copy-Item 'dist\TerrariaSync.exe' (Join-Path $assets 'TerrariaSync.exe') -Force
Copy-Item 'dist\rclone.exe' (Join-Path $assets 'rclone.exe') -Force
if (Test-Path 'dist\README.txt') { Copy-Item 'dist\README.txt' (Join-Path $assets 'README.txt') -Force }

# ZeroTier is what actually connects the two PCs. Bundle the official installer
# so the other PC does not have to download anything.
$ztMsi = Join-Path $assets 'ZeroTier One.msi'
if (-not (Test-Path $ztMsi)) {
  Write-Host "     downloading the ZeroTier installer (12 MB, once)..."
  Invoke-WebRequest -Uri 'https://download.zerotier.com/dist/ZeroTier%20One.msi' -OutFile $ztMsi -UseBasicParsing
}

$conf = Join-Path $env:APPDATA 'rclone\rclone.conf'
$stagedConf = Join-Path $assets 'rclone.conf'

Write-Host "3/5  Adding the Google Drive login..."
if ($AllowNoCloud) {
  Write-Host "     -AllowNoCloud: building WITHOUT the Google Drive login."
  Write-Host "     (each user signs in to their own Drive on first run)"
  Set-Content -Path $stagedConf -Value '' -NoNewline
} elseif (Test-Path $conf) {
  Copy-Item $conf $stagedConf -Force
  $remotes = & (Join-Path $assets 'rclone.exe') listremotes --config $conf 2>&1
  if (-not ($remotes -match '^gdrive:')) {
    Write-Warning "Your rclone config has no remote named 'gdrive'. Setup will still install it, but the app expects gdrive:TerrariaSync."
  } else {
    $probe = & (Join-Path $assets 'rclone.exe') lsf 'gdrive:' --max-depth 1 --config $conf 2>&1
    if ($LASTEXITCODE -ne 0) {
      Write-Warning "Could not reach Google Drive right now. The login is embedded anyway; check the connection before sending."
    } elseif ($probe -match '^TerrariaSync/' -or $probe -match 'TerrariaSync/') {
      Write-Host "     gdrive: works and the TerrariaSync folder exists."
    } else {
      Write-Host "     gdrive: works (the shared folder will be created on first upload)."
    }
  }
  Write-Host "     Google Drive login embedded."
} elseif ((Test-Path $stagedConf) -and ((Get-Item $stagedConf).Length -gt 0)) {
  Write-Warning "No $conf found - reusing the previously staged rclone.conf."
} elseif ($AllowNoCloud) {
  Write-Warning "No rclone.conf - building a setup exe WITHOUT the Google Drive login."
  Set-Content -Path $stagedConf -Value '' -NoNewline
} else {
  Write-Host ""
  Write-Host "No Google Drive login found at:" -ForegroundColor Yellow
  Write-Host "  $conf" -ForegroundColor Yellow
  Write-Host ""
  Write-Host "Do this once, then run this script again:" -ForegroundColor Yellow
  Write-Host "  1. start TerrariaSync on this PC"
  Write-Host "  2. Settings -> Set up Google Drive (rclone)"
  Write-Host "  3. Test connection, then save"
  Write-Host ""
  Write-Host "(or pass -AllowNoCloud to build a setup exe that asks the other PC to sign in)"
  exit 1
}

Write-Host "4/5  Building the setup exe..."
$netId = $ZeroTierNetwork
if (-not $netId -and -not $AllowNoCloud) {
  $netDir = 'C:\ProgramData\ZeroTier\One\networks.d'
  if (Test-Path $netDir) {
    $f = Get-ChildItem $netDir -Filter '*.conf' -ErrorAction SilentlyContinue |
         Where-Object { $_.Name -match '^[0-9a-f]{16}\.conf$' } | Select-Object -First 1
    if ($f) { $netId = $f.BaseName }
  }
}
$ldflags = '-s -w'
if ($netId) {
  $ldflags = "$ldflags -X main.zerotierNetwork=$netId"
  Write-Host "     ZeroTier network baked in: $netId"
} elseif ($AllowNoCloud) {
  Write-Host "     No ZeroTier network baked in (generic build; users join their own)."
} else {
  Write-Warning "No ZeroTier network found on this PC - the setup exe will not join one automatically."
}
& $go build -trimpath -ldflags $ldflags -o dist\TerrariaSync-Setup.exe .\installer
if ($LASTEXITCODE -ne 0) { throw "installer build failed" }

Write-Host "5/5  Done."
$size = [math]::Round((Get-Item 'dist\TerrariaSync-Setup.exe').Length / 1MB, 1)
Write-Host ""
Write-Host "  dist\TerrariaSync-Setup.exe  ($size MB)" -ForegroundColor Green
Write-Host ""
Write-Host "  Send that single file to the other PC and double-click it there."
Write-Host "  If Windows says 'Windows protected your PC', click 'More info' -> 'Run anyway'."
Write-Host ""
