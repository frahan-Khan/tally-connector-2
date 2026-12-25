<#
Builds dist\ExcelTallyConnectorSetup.exe, the one file users download from the importer website, and
dist\agent-setup.json, which tells the importer which version it serves and its SHA-256 (for updates).

  powershell -ExecutionPolicy Bypass -File scripts\build-setup.ps1 -Version 1.2.0 -Server https://importer.example.com

-Server is the website the installed agent connects to (https://, or http:// only for a server on the same PC).
Needs Go and go-winres (go install github.com/tc-hib/go-winres@v0.3.3). Signs both executables when
XLT_SIGN_THUMBPRINT or XLT_SIGN_PFX is set (scripts\sign.ps1); otherwise warns that they are unsigned.
#>
param(
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$Server = "",
    [string]$Out = "dist"
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^\d+\.\d+\.\d+$') { throw "Version must be x.y.z" }
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
$winres = (Get-Command go-winres -ErrorAction SilentlyContinue).Source
if (-not $winres) { $winres = Join-Path (go env GOPATH) 'bin\go-winres.exe' }
if (-not (Test-Path $winres)) { throw "go-winres not found: go install github.com/tc-hib/go-winres@v0.3.3" }
$sign = $env:XLT_SIGN_THUMBPRINT -or $env:XLT_SIGN_PFX
$work = Join-Path $env:TEMP ("xlt-setup-build-" + [guid]::NewGuid())
New-Item -ItemType Directory -Force $work, $Out | Out-Null
$embedded = "cmd\tally-setup\tally-agent.exe"
$sysos = @("cmd\tally-agent\rsrc_windows_amd64.syso", "cmd\tally-setup\rsrc_windows_amd64.syso")

function Resources($dir, $description, $original, [bool]$withUi) {
    $json = @{
        RT_GROUP_ICON = @{ '#1' = @{ '0000' = @("icon.png") } }
        RT_MANIFEST   = @{ '#1' = @{ '0409' = @{
            identity = @{ name = "ExcelTallyConnector.$original"; version = "$Version.0" }
            description = $description; 'minimum-os' = 'win10'; 'execution-level' = 'as invoker'
            'dpi-awareness' = $(if ($withUi) { 'per monitor v2' } else { 'unaware' })
            'use-common-controls-v6' = $withUi; 'long-path-aware' = $true
        } } }
        RT_VERSION    = @{ '#1' = @{ '0000' = @{
            fixed = @{ file_version = "$Version.0"; product_version = "$Version.0" }
            info  = @{ '0409' = @{
                CompanyName = 'Excel to TallyPrime Importer'; FileDescription = $description; FileVersion = $Version
                ProductName = 'Excel to Tally Connector'; ProductVersion = $Version; OriginalFilename = $original
                LegalCopyright = "(c) $((Get-Date).Year)"
            } }
        } } }
    }
    $file = "$work\$original.winres.json"
    [IO.File]::WriteAllText($file, ($json | ConvertTo-Json -Depth 10), (New-Object Text.UTF8Encoding $false))
    & $winres make --in $file --out "$dir\rsrc" --arch amd64
    if ($LASTEXITCODE -ne 0) { throw "go-winres failed for $original" }
}

try {
    if ($Server) {
        $u = [uri]$Server
        if ($u.Scheme -ne 'https' -and -not ($u.Scheme -eq 'http' -and $u.Host -in @('localhost', '127.0.0.1', '::1'))) {
            throw "-Server must be https:// (http:// only for a server on this PC)"
        }
    }
    go run ./scripts/icon "$work\icon.png"
    if ($LASTEXITCODE -ne 0) { throw "icon failed" }
    Resources "cmd\tally-agent" "Excel to Tally Connector agent" "ExcelTallyConnector.exe" $false
    Resources "cmd\tally-setup" "Excel to Tally Connector Setup" "ExcelTallyConnectorSetup.exe" $true

    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    # the agent has no window: started at sign-in it runs hidden; its command line still prints in a console
    go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=$Version" -o $embedded .\cmd\tally-agent
    if ($LASTEXITCODE -ne 0) { throw "building the agent failed" }
    if ($sign) { & "$PSScriptRoot\sign.ps1" -Path $embedded }

    $setup = Join-Path $Out "ExcelTallyConnectorSetup.exe"
    go build -trimpath -tags embedagent -ldflags "-s -w -H windowsgui -X main.version=$Version -X main.defaultServer=$Server" -o $setup .\cmd\tally-setup
    if ($LASTEXITCODE -ne 0) { throw "building the setup failed" }
    if ($sign) { & "$PSScriptRoot\sign.ps1" -Path $setup }
    else { Write-Warning "NOT SIGNED: SmartScreen will warn users and Smart App Control / WDAC may block it. Set XLT_SIGN_THUMBPRINT before release." }

    $item = Get-Item $setup
    $sha = (Get-FileHash $setup -Algorithm SHA256).Hash.ToLower()
    [ordered]@{ app = "ExcelTallyConnector"; version = $Version; file = $item.Name; sha256 = $sha; size = $item.Length; signed = [bool]$sign; server = $Server; builtAt = (Get-Date).ToUniversalTime().ToString('o') } |
        ConvertTo-Json | ForEach-Object { [IO.File]::WriteAllText((Join-Path (Resolve-Path $Out) "agent-setup.json"), $_, (New-Object Text.UTF8Encoding $false)) }
    "$sha  $($item.Name)" | Set-Content -Encoding ascii (Join-Path $Out "ExcelTallyConnectorSetup.exe.sha256")
    Write-Host "built $setup $Version ($([math]::Round($item.Length / 1MB, 1)) MB) sha256 $sha"
}
finally {
    Remove-Item -Path (@($embedded) + $sysos) -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Pop-Location
}
