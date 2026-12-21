#Requires -RunAsAdministrator
param([switch]$Clipboard, [switch]$Display)

$ErrorActionPreference = 'Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'ARM64') {
    throw 'Run this script in native ARM64 PowerShell.'
}
$drivers = @('vioser')
if ($Display) {
    $drivers += 'viogpudo'
}
foreach ($name in $drivers) {
    $catalog = Join-Path $PSScriptRoot "$name.cat"
    if ((Get-AuthenticodeSignature $catalog).Status -ne 'Valid') {
        throw "Missing or invalid $name catalog. Build the image with -virtio-iso."
    }
}
foreach ($name in $drivers) {
    & "$env:SystemRoot\System32\pnputil.exe" /add-driver (Join-Path $PSScriptRoot "$name.inf") /install
    if ($LASTEXITCODE -ne 0) {
        throw "pnputil returned $LASTEXITCODE for $name"
    }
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
