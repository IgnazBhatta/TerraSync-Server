param(
  [string]$Exe = (Join-Path (Split-Path $PSScriptRoot -Parent) 'dist\TerrariaSync.exe'),
  [string]$ServerExe = $env:TERRARIA_SERVER_EXE,
  [string]$SourceWorld = $env:TERRARIA_WORLD
)

# Two-PC end-to-end test against a local cloud folder (no Google Drive needed).
#
#   $env:TERRARIA_SERVER_EXE = "C:\path\to\TerrariaServer.exe"
#   powershell -ExecutionPolicy Bypass -File .\test\e2e.ps1
#
# Optional: -SourceWorld <path to a .wld> (defaults to Hard.wld in Documents).

$ErrorActionPreference = 'Stop'
if (-not $ServerExe) {
  throw "TerrariaServer.exe not set. Pass -ServerExe or set TERRARIA_SERVER_EXE."
}
if (-not (Test-Path $Exe)) {
  throw "TerrariaSync.exe not found at $Exe - run scripts\build.ps1 first."
}
if (-not $SourceWorld) {
  $SourceWorld = Join-Path ([Environment]::GetFolderPath('MyDocuments')) 'My Games\Terraria\Worlds\Hard.wld'
}
if (-not (Test-Path $SourceWorld)) {
  throw "World file not found at $SourceWorld. Pass -SourceWorld or set TERRARIA_WORLD."
}

$root = "$env:LOCALAPPDATA\Temp\opencode\ts-e2e"
$srv  = $ServerExe

Remove-Item -Recurse -Force $root -ErrorAction SilentlyContinue
foreach ($d in "data1","worlds1","data2","worlds2","cloud") {
  New-Item -ItemType Directory -Force "$root\$d" | Out-Null
}
Copy-Item $SourceWorld "$root\worlds1\Hard.wld"
Copy-Item $SourceWorld "$root\worlds2\Hard.wld"
