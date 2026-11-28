# Builds dist\TerrariaSync.exe (GUI build, no console window)
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot -Parent)
New-Item -ItemType Directory -Force dist | Out-Null
go build -ldflags "-s -w -H windowsgui" -o dist\TerrariaSync.exe .
if ($LASTEXITCODE -ne 0) { throw "build failed" }
Write-Host "Built dist\TerrariaSync.exe"
