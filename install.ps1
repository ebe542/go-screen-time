[CmdletBinding()]
param(
    [switch]$Plan,
    [switch]$ValidateOnly,
    [string]$SourceDirectory = $PSScriptRoot
)

$ErrorActionPreference = 'Stop'

function Assert-InstallSources {
    param([string]$Directory)

    foreach ($name in @('screentimed.exe', 'sessionhelper.exe', 'profiles.json', 'broker.json')) {
        $path = Join-Path $Directory $name
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            throw "Required source file is missing: $path"
        }
    }

    foreach ($name in @('profiles.json', 'broker.json')) {
        $path = Join-Path $Directory $name
        try {
            $content = Get-Content -LiteralPath $path -Raw -Encoding UTF8
            if ([string]::IsNullOrWhiteSpace($content) -or
                -not $content.TrimStart().StartsWith('{')) {
                throw 'Expected a JSON object.'
            }
            $config = ConvertFrom-Json -InputObject $content -ErrorAction Stop
            if ($name -eq 'broker.json') {
                if ($config.baseline -isnot [System.Array] -or $config.baseline.Count -eq 0) {
                    throw 'baseline must be a non-empty array of executable paths.'
                }
                foreach ($entry in $config.baseline) {
                    if ($entry -isnot [string] -or [string]::IsNullOrWhiteSpace($entry)) {
                        throw 'Each baseline entry must be a non-empty path string.'
                    }
                }
            }
        } catch {
            throw "Invalid JSON in ${path}: $($_.Exception.Message)"
        }
    }
}

if ($Plan -and $ValidateOnly) {
    throw 'Choose either -Plan or -ValidateOnly.'
}
if ($ValidateOnly) {
    Assert-InstallSources -Directory $SourceDirectory
    return
}

$root = Join-Path $env:ProgramData 'GoScreenTime'
$serviceExe = Join-Path $root 'screentimed.exe'

$brokerConfig = Join-Path $root 'broker.json'
$brokerJournal = Join-Path $root 'launch-policy-journal.json'
$observerConfig = Join-Path $root 'profiles.json'
$database = Join-Path (Join-Path $root 'data') 'usage.db'

$services = @(
    [ordered]@{
        name               = 'GoScreenTimePolicy'
        account            = 'LocalSystem'
        startup            = 'Automatic'
        depends_on         = @()
        executable         = $serviceExe
        restart_on_failure = $true
        arguments          = @(
            '-launch-broker-config', $brokerConfig
            '-launch-broker-journal', $brokerJournal
        )
    }
    [ordered]@{
        name               = 'GoScreenTime'
        account            = 'NT AUTHORITY\LocalService'
        startup            = 'Automatic'
        depends_on         = @('GoScreenTimePolicy')
        executable         = $serviceExe
        restart_on_failure = $true
        service_sid_type   = 'unrestricted'
        arguments          = @(
            '-config', $observerConfig
            '-db', $database
            '-enable-launch-broker'
        )
    }
)

if ($Plan) {
    [ordered]@{ services = $services } | ConvertTo-Json -Depth 5
    return
}

function Invoke-SetupTool {
    param([string]$Tool, [string[]]$Arguments)

    & $Tool @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$Tool failed with exit code $LASTEXITCODE."
    }
}

Assert-InstallSources -Directory $SourceDirectory

$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [System.Security.Principal.WindowsPrincipal]::new($identity)
if (-not $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run the installation from an elevated PowerShell session.'
}

$helperDir = Join-Path $env:ProgramFiles 'GoScreenTime'
$dataDir = [System.IO.Path]::GetDirectoryName($database)

foreach ($path in @($root, $helperDir)) {
    if (Test-Path -LiteralPath $path) {
        throw "Installation target already exists: $path"
    }
}
foreach ($service in $services) {
    if (Get-Service -Name $service.name -ErrorAction SilentlyContinue) {
        throw "Service already exists: $($service.name)"
    }
}

[xml]$localPolicy = Get-AppLockerPolicy -Local -Xml
[xml]$effectivePolicy = Get-AppLockerPolicy -Effective -Xml
if ($localPolicy.SelectNodes('/AppLockerPolicy/RuleCollection').Count -ne 0 -or
    $effectivePolicy.SelectNodes('/AppLockerPolicy/RuleCollection').Count -ne 0) {
    throw 'A fresh broker installation requires empty local and effective AppLocker policies.'
}

$systemDir = Join-Path $env:SystemRoot 'System32'
$icacls = Join-Path $systemDir 'icacls.exe'
$sc = Join-Path $systemDir 'sc.exe'

New-Item -ItemType Directory -Path $root | Out-Null
Invoke-SetupTool $icacls @(
    $root, '/grant:r', '*S-1-5-18:(OI)(CI)F',
    '*S-1-5-32-544:(OI)(CI)F', '*S-1-5-19:(OI)(CI)RX'
)
Invoke-SetupTool $icacls @($root, '/inheritance:r')

New-Item -ItemType Directory -Path $dataDir, $helperDir | Out-Null
Invoke-SetupTool $icacls @($dataDir, '/grant:r', '*S-1-5-19:(OI)(CI)M')

foreach ($file in @(
    @{ Name = 'screentimed.exe'; Destination = $serviceExe }
    @{ Name = 'sessionhelper.exe'; Destination = (Join-Path $helperDir 'sessionhelper.exe') }
    @{ Name = 'profiles.json'; Destination = $observerConfig }
    @{ Name = 'broker.json'; Destination = $brokerConfig }
)) {
    Copy-Item -LiteralPath (Join-Path $SourceDirectory $file.Name) -Destination $file.Destination
}

foreach ($service in $services) {
    $parts = @($service.executable) + $service.arguments
    $imagePath = ($parts | ForEach-Object { '"{0}"' -f $_ }) -join ' '
    $parameters = @{
        Name           = $service.name
        BinaryPathName = $imagePath
        StartupType    = $service.startup
    }
    if ($service.depends_on.Count -gt 0) {
        $parameters.DependsOn = $service.depends_on
    }
    New-Service @parameters | Out-Null

    Invoke-SetupTool $sc @('config', $service.name, 'obj=', $service.account)
    if ($service.service_sid_type) {
        Invoke-SetupTool $sc @('sidtype', $service.name, $service.service_sid_type)
    }
    if ($service.restart_on_failure) {
        Invoke-SetupTool $sc @(
            'failure', $service.name, 'reset=', '86400',
            'actions=', 'restart/5000/restart/5000/restart/5000'
        )
    }
}

foreach ($service in $services) {
    Start-Service -Name $service.name
}
Get-Service -Name $services.name