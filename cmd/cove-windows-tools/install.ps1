#Requires -RunAsAdministrator
param(
    [ValidateSet('Install', 'Upgrade', 'Rollback', 'Uninstall', 'Verify')]
    [string]$Action = 'Install',
    [switch]$Clipboard,
    [switch]$Display,
    [switch]$GuestTools,
    [switch]$Purge
)

$ErrorActionPreference = 'Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'ARM64') {
    throw 'Run this script in native ARM64 PowerShell.'
}

$ToolsRoot = Join-Path $env:ProgramFiles 'Cove\tools'
$StateDir  = 'C:\ProgramData\cove'
$StateFile = Join-Path $StateDir 'tools-state.json'
$CoveDir   = 'C:\Cove'

function Verify-ToolsManifest {
    $manifestPath = Join-Path $PSScriptRoot 'manifest.json'
    if (-not (Test-Path -LiteralPath $manifestPath)) {
        throw "Missing manifest.json in $PSScriptRoot"
    }
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    if ($manifest.schema_version -ne 1 -or $manifest.os -ne 'windows' -or $manifest.arch -ne 'arm64') {
        throw "Unsupported manifest target: $($manifest.os)/$($manifest.arch) schema=$($manifest.schema_version)"
    }
    foreach ($art in $manifest.artifacts) {
        if ($art.name -eq 'install.ps1') { continue }
        $filePath = Join-Path $PSScriptRoot $art.name
        if (-not (Test-Path -LiteralPath $filePath)) {
            throw "Manifest artifact missing: $($art.name)"
        }
        $hash = (Get-FileHash -LiteralPath $filePath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($hash -ne $art.sha256.ToLowerInvariant()) {
            throw "SHA-256 mismatch for $($art.name): got $hash, want $($art.sha256)"
        }
    }
    return $manifest
}

function Save-ToolsState($version, $previousVersion) {
    New-Item -ItemType Directory -Force -Path $StateDir | Out-Null
    $state = [ordered]@{
        version          = $version
        previous_version = $previousVersion
        updated_at       = (Get-Date).ToUniversalTime().ToString('o')
    }
    $state | ConvertTo-Json | Set-Content -Encoding UTF8 -LiteralPath $StateFile
}

function Load-ToolsState {
    if (-not (Test-Path -LiteralPath $StateFile)) { return $null }
    return (Get-Content -LiteralPath $StateFile -Raw | ConvertFrom-Json)
}

function Stop-CoveGuestTools {
    foreach ($svc in 'CoveScreen') {
        $s = Get-Service -Name $svc -ErrorAction SilentlyContinue
        if ($s -and $s.Status -ne 'Stopped') {
            Stop-Service -Name $svc -Force -ErrorAction SilentlyContinue
        }
    }
    foreach ($task in 'cove-vz-agent', 'cove-vz-agent-user') {
        try { Stop-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue } catch {}
    }
    foreach ($proc in 'cove-screen', 'screen', 'cove-audio', 'vz-agent') {
        Get-Process -Name $proc -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    }
}

function Install-CoveGuestBinaries($versionDir) {
    New-Item -ItemType Directory -Force -Path $versionDir | Out-Null
    New-Item -ItemType Directory -Force -Path $CoveDir | Out-Null
    New-Item -ItemType Directory -Force -Path $StateDir | Out-Null

    # Preserve existing ENDPOINT.JSON, PUSH.URL, and agent tokens untouched.
    foreach ($bin in 'cove-screen.exe', 'vz-agent.exe', 'cove-audio.exe') {
        $src = Join-Path $PSScriptRoot $bin
        if (Test-Path -LiteralPath $src) {
            Copy-Item -LiteralPath $src -Destination (Join-Path $versionDir $bin) -Force
        }
    }
    if (Test-Path -LiteralPath (Join-Path $versionDir 'cove-screen.exe')) {
        Copy-Item -LiteralPath (Join-Path $versionDir 'cove-screen.exe') -Destination (Join-Path $CoveDir 'screen.exe') -Force
    }
    if (Test-Path -LiteralPath (Join-Path $versionDir 'cove-audio.exe')) {
        Copy-Item -LiteralPath (Join-Path $versionDir 'cove-audio.exe') -Destination (Join-Path $CoveDir 'cove-audio.exe') -Force
    }
    if (Test-Path -LiteralPath (Join-Path $versionDir 'vz-agent.exe')) {
        Copy-Item -LiteralPath (Join-Path $versionDir 'vz-agent.exe') -Destination (Join-Path $StateDir 'vz-agent.exe') -Force
    }
}

function Start-CoveGuestTools {
    foreach ($task in 'cove-vz-agent', 'cove-vz-agent-user') {
        if (Get-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue) {
            Start-ScheduledTask -TaskName $task
        }
    }
    $svc = Get-Service -Name 'CoveScreen' -ErrorAction SilentlyContinue
    if ($svc) {
        Start-Service -Name 'CoveScreen'
    }
}

if ($Action -eq 'Verify') {
    $m = Verify-ToolsManifest
    Write-Output "Verified Cove Windows ARM64 tools manifest version $($m.version) ($($m.artifacts.Count) artifacts)."
    exit 0
}

if ($Action -eq 'Rollback') {
    $state = Load-ToolsState
    if (-not $state -or -not $state.previous_version) {
        throw 'No previous Cove guest tools version recorded for rollback.'
    }
    $prevDir = Join-Path $ToolsRoot $state.previous_version
    if (-not (Test-Path -LiteralPath $prevDir)) {
        throw "Previous version directory missing: $prevDir"
    }
    Stop-CoveGuestTools
    foreach ($pair in @(
        @('cove-screen.exe', (Join-Path $CoveDir 'screen.exe')),
        @('cove-audio.exe',  (Join-Path $CoveDir 'cove-audio.exe')),
        @('vz-agent.exe',    (Join-Path $StateDir 'vz-agent.exe'))
    )) {
        $src = Join-Path $prevDir $pair[0]
        if (Test-Path -LiteralPath $src) {
            Copy-Item -LiteralPath $src -Destination $pair[1] -Force
        }
    }
    Save-ToolsState $state.previous_version $state.version
    Start-CoveGuestTools
    Write-Output "Rolled back Cove guest tools to $($state.previous_version)."
    exit 0
}

if ($Action -eq 'Uninstall') {
    Stop-CoveGuestTools
    foreach ($task in 'cove-vz-agent', 'cove-vz-agent-user') {
        try { Unregister-ScheduledTask -TaskName $task -Confirm:$false -ErrorAction SilentlyContinue } catch {}
    }
    foreach ($svc in 'CoveScreen', 'vdservice') {
        if (Get-Service -Name $svc -ErrorAction SilentlyContinue) {
            Stop-Service -Name $svc -Force -ErrorAction SilentlyContinue
            & sc.exe delete $svc | Out-Null
        }
    }
    foreach ($bin in (Join-Path $CoveDir 'screen.exe'), (Join-Path $CoveDir 'cove-audio.exe'), (Join-Path $StateDir 'vz-agent.exe')) {
        if (Test-Path -LiteralPath $bin) { Remove-Item -LiteralPath $bin -Force }
    }
    if (Test-Path -LiteralPath $ToolsRoot) {
        Remove-Item -LiteralPath $ToolsRoot -Recurse -Force
    }
    if ($Purge) {
        foreach ($path in $StateFile, (Join-Path $env:ProgramFiles 'Cove SPICE')) {
            if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Recurse -Force }
        }
    }
    Write-Output 'Uninstalled Cove Windows guest tools.'
    exit 0
}

$manifest = Verify-ToolsManifest

if ($Action -eq 'Upgrade') {
    $prevState = Load-ToolsState
    $prevVersion = if ($prevState) { $prevState.version } else { '' }
    $versionDir = Join-Path $ToolsRoot $manifest.version
    Stop-CoveGuestTools
    try {
        Install-CoveGuestBinaries $versionDir
        Save-ToolsState $manifest.version $prevVersion
        Start-CoveGuestTools
    } catch {
        if ($prevVersion) {
            & $PSCommandPath -Action Rollback
        }
        throw
    }
    Write-Output "Upgraded Cove guest tools to $($manifest.version)."
    exit 0
}

# Action -eq 'Install'
if ($GuestTools) {
    $prevState = Load-ToolsState
    $prevVersion = if ($prevState) { $prevState.version } else { '' }
    $versionDir = Join-Path $ToolsRoot $manifest.version
    Stop-CoveGuestTools
    Install-CoveGuestBinaries $versionDir
    Save-ToolsState $manifest.version $prevVersion
    Start-CoveGuestTools
}

$drivers = @()
if (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'vioser.inf')) {
    $drivers += 'vioser'
}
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
