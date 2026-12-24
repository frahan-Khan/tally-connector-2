# Builds the Local Tally Agent for Windows into .\dist (run tests first).
#   powershell -ExecutionPolicy Bypass -File build.ps1 [-Version 1.0.0]
param([string]$Version = "1.0.0")
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
go vet ./...
go test ./...
New-Item -ItemType Directory -Force dist | Out-Null
$env:GOOS = "windows"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
go build -trimpath -ldflags "-s -w -X main.version=$Version" -o dist\tally-agent.exe .\cmd\tally-agent
go build -trimpath -ldflags "-s -w" -o dist\fake-tally.exe .\cmd\fake-tally
Get-FileHash dist\*.exe -Algorithm SHA256 | ForEach-Object { "{0}  {1}" -f $_.Hash.ToLower(), (Split-Path $_.Path -Leaf) } | Set-Content dist\SHA256SUMS.txt
Get-Content dist\SHA256SUMS.txt
