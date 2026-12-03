& {
    $ErrorActionPreference = 'Stop'

    $cpu = Get-CimInstance -ClassName Win32_Processor | Select-Object -First 1
    $architecture = switch ($cpu.Architecture) {
        9 { 'amd64' }
        12 { 'arm64' }
        default { throw "Unsupported CPU architecture: $($cpu.Architecture)" }
    }

    $asset = "agate-windows-$architecture.exe"
    $uri = "https://github.com/Skurik-SA/AcheronGateCLI/releases/latest/download/$asset"
    $directory = Join-Path $env:LOCALAPPDATA 'Programs\Agate'
    $target = Join-Path $directory 'agate.exe'
    New-Item -ItemType Directory -Force -Path $directory | Out-Null
    $staged = Join-Path $directory ('.agate-' + [guid]::NewGuid().ToString('N') + '.exe')

    try {
        Invoke-WebRequest -UseBasicParsing -Uri $uri -OutFile $staged
        if ([IO.File]::Exists($target)) {
            [IO.File]::Replace($staged, $target, [NullString]::Value)
        } else {
            [IO.File]::Move($staged, $target)
        }
    } finally {
        if (Test-Path -LiteralPath $staged) {
            Remove-Item -LiteralPath $staged
        }
    }

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if ($directory -notin ($userPath -split ';')) {
        [Environment]::SetEnvironmentVariable('Path', "$userPath;$directory".Trim(';'), 'User')
    }
    if ($directory -notin ($env:Path -split ';')) {
        $env:Path = "$env:Path;$directory".Trim(';')
    }

    Write-Output "Installed $target"
    Write-Output 'Run agate --help'
}
