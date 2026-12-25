<#
Authenticode-signs one file and VERIFIES the result (approach reused from tally-connector's scripts/sign.ps1):
Set-AuthenticodeSignature's return value is not trusted; the file is re-read and four facts are checked.

  1. Status from an allowlist: Valid; or UnknownError only with XLT_SIGN_ALLOW_UNTRUSTED=1 (development certificate)
     and only if 2 holds. HashMismatch / NotSigned / NotTrusted always fail (Status is the only check of the bytes).
  2. For UnknownError: the chain's only complaint is UntrustedRoot, and the certificate has the code-signing EKU.
  3. The signer thumbprint equals the certificate this script used.
  4. A timestamp is present (without one the signature dies with the certificate).

Certificate: XLT_SIGN_THUMBPRINT (Cert:\CurrentUser\My or LocalMachine\My), or XLT_SIGN_PFX + XLT_SIGN_PFX_PASSWORD.
Timestamp server: XLT_SIGN_TIMESTAMP (default http://timestamp.digicert.com).
Development certificate: sign.ps1 -MakeDevCert (never trusted by other PCs).
#>
param([string]$Path, [switch]$MakeDevCert)
$ErrorActionPreference = 'Stop'

if ($MakeDevCert) {
    $c = New-SelfSignedCertificate -Subject 'CN=Excel to Tally Connector DO-NOT-TRUST development signing' -Type CodeSigningCert `
        -KeyUsage DigitalSignature -KeyAlgorithm RSA -KeyLength 3072 -CertStoreLocation Cert:\CurrentUser\My -NotAfter (Get-Date).AddYears(2)
    Write-Host "Development certificate $($c.Thumbprint). Use:"
    Write-Host "  `$env:XLT_SIGN_THUMBPRINT='$($c.Thumbprint)'; `$env:XLT_SIGN_ALLOW_UNTRUSTED='1'"
    exit 0
}
if (-not (Test-Path $Path)) { throw "no such file: $Path" }

$cert = $null
if ($env:XLT_SIGN_THUMBPRINT) {
    $cert = Get-ChildItem Cert:\CurrentUser\My, Cert:\LocalMachine\My -ErrorAction SilentlyContinue |
        Where-Object { $_.Thumbprint -eq $env:XLT_SIGN_THUMBPRINT -and $_.HasPrivateKey } | Select-Object -First 1
} elseif ($env:XLT_SIGN_PFX) {
    $pw = ConvertTo-SecureString $env:XLT_SIGN_PFX_PASSWORD -AsPlainText -Force
    $cert = Get-PfxCertificate -FilePath $env:XLT_SIGN_PFX -Password $pw
}
if (-not $cert) { throw "signing certificate not found (XLT_SIGN_THUMBPRINT / XLT_SIGN_PFX)" }
$ts = if ($env:XLT_SIGN_TIMESTAMP) { $env:XLT_SIGN_TIMESTAMP } else { 'http://timestamp.digicert.com' }

$null = Set-AuthenticodeSignature -FilePath $Path -Certificate $cert -HashAlgorithm SHA256 -TimestampServer $ts
$sig = Get-AuthenticodeSignature -FilePath $Path

$ok = $false
if ($sig.Status -eq 'Valid') {
    $ok = $true
} elseif ($sig.Status -eq 'UnknownError' -and $env:XLT_SIGN_ALLOW_UNTRUSTED -eq '1') {
    $chain = New-Object System.Security.Cryptography.X509Certificates.X509Chain
    $chain.ChainPolicy.RevocationMode = 'NoCheck'
    $null = $chain.Build($sig.SignerCertificate)
    $complaints = @($chain.ChainStatus | ForEach-Object { $_.Status.ToString() } | Where-Object { $_ -ne 'NoError' })
    $eku = @($sig.SignerCertificate.EnhancedKeyUsageList | Where-Object { $_.ObjectId -eq '1.3.6.1.5.5.7.3.3' })
    $ok = ($complaints.Count -eq 1 -and $complaints[0] -eq 'UntrustedRoot' -and $eku.Count -eq 1)
}
if (-not $ok) { throw "signature on $Path is not acceptable: $($sig.Status) $($sig.StatusMessage)" }
if ($sig.SignerCertificate.Thumbprint -ne $cert.Thumbprint) { throw "signed by an unexpected certificate" }
if (-not $sig.TimeStamperCertificate) { throw "no timestamp on $Path (is $ts reachable?)" }
Write-Host "signed and verified: $Path ($($sig.Status), timestamp by $($sig.TimeStamperCertificate.Subject))"
