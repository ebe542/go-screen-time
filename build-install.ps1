[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$OutputDirectory
)

$ErrorActionPreference = 'Stop'
if (-not (Test-Path -LiteralPath $OutputDirectory -PathType Container)) {
    throw "Output directory does not exist: $OutputDirectory"
}

$outputPath = (Resolve-Path -LiteralPath $OutputDirectory).Path

Push-Location -LiteralPath $PSScriptRoot
try {
    & go build -trimpath -o (Join-Path $outputPath 'screentimed.exe') ./cmd/screentimed
    if ($LASTEXITCODE -ne 0) {
        throw "screentimed build failed with exit code $LASTEXITCODE."
    }

    & go build -trimpath -ldflags '-H windowsgui' `
        -o (Join-Path $outputPath 'sessionhelper.exe') ./cmd/sessionhelper
    if ($LASTEXITCODE -ne 0) {
        throw "sessionhelper build failed with exit code $LASTEXITCODE."
    }

    & go build -trimpath -o (Join-Path $outputPath 'screentime-parent.exe') ./cmd/screentime-parent
    if ($LASTEXITCODE -ne 0) {
        throw "screentime-parent build failed with exit code $LASTEXITCODE."
    }
} finally {
    Pop-Location
}
