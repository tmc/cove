<#
.SYNOPSIS
    Runs compiled native Windows ARM64 guest tool test binaries inside a disposable Windows VM.
.DESCRIPTION
    Executes vz-agent.test.exe, cove-screen.test.exe, cove-audio.test.exe, and
    wintransport.test.exe from -TestDir, writes per-binary transcripts and a
    structured JSON summary to -OutDir, and exits non-zero if any test binary
    fails or is missing.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$TestDir,

    [Parameter(Mandatory = $true)]
    [string]$OutDir,

    [switch]$IncludeClipboard
)

$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$suites = @(
    @{ Name = 'vz-agent';     Binary = 'vz-agent.test.exe';     Args = @('-test.v', '-test.count=1', '-test.timeout=3m') },
    @{ Name = 'cove-screen';  Binary = 'cove-screen.test.exe';  Args = @('-test.v', '-test.count=1', '-test.timeout=3m') },
    @{ Name = 'cove-audio';   Binary = 'cove-audio.test.exe';   Args = @('-test.v', '-test.count=1', '-test.timeout=2m') },
    @{ Name = 'wintransport'; Binary = 'wintransport.test.exe'; Args = @('-test.v', '-test.count=1', '-test.timeout=2m') }
)

if ($IncludeClipboard) {
    $env:COVE_TEST_WINDOWS_CLIPBOARD = '1'
}

$results = @()
$failed = 0

foreach ($suite in $suites) {
    $binPath = Join-Path $TestDir $suite.Binary
    $logPath = Join-Path $OutDir ("$($suite.Name).log")
    if (-not (Test-Path $binPath)) {
        $failed++
        $results += [PSCustomObject]@{
            suite       = $suite.Name
            binary      = $suite.Binary
            status      = 'FAIL'
            exit_code   = -1
            duration_ms = 0
            detail      = "missing test binary: $binPath"
            log         = $logPath
        }
        continue
    }

    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        & $binPath @($suite.Args) *> $logPath
        $exitCode = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prevEAP
        $sw.Stop()
    }

    $status = if ($exitCode -eq 0) { 'PASS' } else { 'FAIL' }
    if ($exitCode -ne 0) {
        $failed++
    }

    $results += [PSCustomObject]@{
        suite       = $suite.Name
        binary      = $suite.Binary
        status      = $status
        exit_code   = $exitCode
        duration_ms = [int64]$sw.ElapsedMilliseconds
        detail      = if ($exitCode -eq 0) { 'all tests passed' } else { "exited with code $exitCode" }
        log         = $logPath
    }
}

$summary = [PSCustomObject]@{
    generated_at = (Get-Date).ToUniversalTime().ToString('o')
    os_version   = [System.Environment]::OSVersion.VersionString
    arch         = $env:PROCESSOR_ARCHITECTURE
    clipboard    = [bool]$IncludeClipboard
    failed       = $failed
    suites       = @($results)
}

$summaryPath = Join-Path $OutDir 'guest-tests.json'
$json = $summary | ConvertTo-Json -Depth 5
[System.IO.File]::WriteAllText($summaryPath, $json + "`n", [System.Text.UTF8Encoding]::new($false))
Write-Host "Wrote $summaryPath (failed=$failed)"

if ($failed -gt 0) {
    exit 1
}
