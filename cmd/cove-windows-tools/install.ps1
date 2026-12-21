#Requires -RunAsAdministrator
param([switch]$Clipboard, [switch]$Display)

$ErrorActionPreference = 'Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'ARM64') {
    throw 'Run this script in native ARM64 PowerShell.'
}
$drivers = @('vioser')
if ($Display) {
    $drivers += 'viogpudo'
    if (Get-Service -Name vgpusrv -ErrorAction SilentlyContinue) {
        throw 'vgpusrv already exists.'
    }
    foreach ($name in 'vgpusrv.exe','viogpuap.exe') {
        if ((Get-AuthenticodeSignature (Join-Path $PSScriptRoot $name)).Status -ne 'Valid') {
            throw "Missing or invalid $name signature."
        }
        if (Test-Path -LiteralPath (Join-Path $env:SystemRoot "System32\$name")) {
            throw "System32\$name already exists."
        }
    }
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

if ($Display) {
    foreach ($name in 'vgpusrv.exe','viogpuap.exe') {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination (Join-Path $env:SystemRoot "System32\$name")
    }
    & "$env:SystemRoot\System32\vgpusrv.exe" -i
    if ((Get-Service -Name vgpusrv).Status -ne 'Running') {
        throw 'VioGpu resolution service did not start.'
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
