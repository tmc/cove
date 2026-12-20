#Requires -RunAsAdministrator
param([switch]$Clipboard)

$ErrorActionPreference = 'Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'ARM64') {
    throw 'Run this script in native ARM64 PowerShell.'
}
if ((Get-AuthenticodeSignature (Join-Path $PSScriptRoot 'vioser.cat')).Status -ne 'Valid') {
    throw 'Invalid VirtIO serial catalog signature.'
}
& "$env:SystemRoot\System32\pnputil.exe" /add-driver (Join-Path $PSScriptRoot 'vioser.inf') /install
if ($LASTEXITCODE -ne 0) {
    throw "pnputil returned $LASTEXITCODE"
}

if ($Clipboard) {
    if (Get-Service -Name vdservice -ErrorAction SilentlyContinue) {
        throw 'vdservice already exists.'
    }
    $root = Join-Path $env:ProgramFiles 'Cove SPICE'
    New-Item -ItemType Directory -Path $root | Out-Null
    foreach ($name in 'vdagent.exe','vdservice.exe') {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $root
    }
    New-Service -Name vdservice -DisplayName 'SPICE VDAgent' -BinaryPathName ('"' + $root + '\vdservice.exe"') -StartupType Manual
    Start-Service vdservice
}
