# PowerShell 7, Go 1.26.12, Windows x64
param([string]$Frpc = (Join-Path $PSScriptRoot '.tools\frp\frpc.exe'), [switch]$WithLinux)
$ErrorActionPreference = 'Stop'
$Frpc = (Resolve-Path -LiteralPath $Frpc).Path
$go = Join-Path $PSScriptRoot '.tools\go\bin\go.exe'
if (!(Test-Path -LiteralPath $go)) { $go = (Get-Command go.exe -ErrorAction Stop).Source }
Push-Location -LiteralPath $PSScriptRoot
try {
    $version = (Get-Content -Raw -LiteralPath 'app\VERSION').Trim()
    if ($version -notmatch '^\d+\.\d+\.\d+$') { throw 'Invalid app/VERSION' }
    if ((& $Frpc --version) -ne '0.71.0') { throw 'Expected frpc 0.71.0' }
    New-Item -ItemType Directory -Path 'dist\ptun' -Force | Out-Null
    & $go tool rsrc -arch amd64 -manifest app/web/ptun.manifest -ico app/web/ptun.ico -o app/rsrc_windows_amd64.syso
    if ($LASTEXITCODE) { throw 'Could not embed Windows resources' }
    & $go build -trimpath -ldflags '-s -w -H=windowsgui' -o dist/ptun/ptun.exe ./app
    if ($LASTEXITCODE) { throw 'Build failed' }
    $client = 'dist\ptun\frpc.exe'
    if (!(Test-Path -LiteralPath $client) -or (Get-FileHash -LiteralPath $client).Hash -ne (Get-FileHash -LiteralPath $Frpc).Hash) {
        Copy-Item -LiteralPath $Frpc -Destination $client -Force
    }
    Copy-Item -LiteralPath 'docs\LICENSE-frp.txt','docs\README.md' -Destination 'dist\ptun' -Force
    $notices = @('Go', (Get-Content -Raw -LiteralPath (Join-Path (& $go env GOROOT) 'LICENSE')))
    foreach ($module in @('github.com/quic-go/quic-go','golang.org/x/sys','golang.org/x/net','golang.org/x/crypto')) {
        $dir = & $go list -m -f '{{.Dir}}' $module
        $notices += @($module, (Get-Content -Raw -Encoding utf8 -LiteralPath (Join-Path $dir 'LICENSE')))
    }
    Set-Content -LiteralPath 'dist\ptun\NOTICE.txt' -Value ($notices -join [Environment]::NewLine) -Encoding utf8
    $files = @('ptun.exe','frpc.exe','README.md','LICENSE-frp.txt','NOTICE.txt') | ForEach-Object {Join-Path 'dist\ptun' $_}
    Compress-Archive -LiteralPath $files -DestinationPath 'dist\ptun-win64.zip' -Force
    $archive = "dist\ptun-v$version-win64.zip"
    Copy-Item -LiteralPath 'dist\ptun-win64.zip' -Destination $archive -Force
    Get-FileHash -LiteralPath $archive
    if ($WithLinux) {
        # PowerShell 7.4+ provides TarWriter with explicit Unix permissions.
        $src = '.tools/frp-linux.tar.gz'
        if (!(Test-Path -LiteralPath $src)) {
            Invoke-WebRequest -Uri 'https://github.com/fatedier/frp/releases/download/v0.71.0/frp_0.71.0_linux_amd64.tar.gz' -OutFile $src
        }
        if ((Get-FileHash -LiteralPath $src).Hash -ne '84f27e39f11169f7adcef8e8b70c9329de17747b1f14dad9fb95eef5682ea716') {
            throw 'Unexpected Linux FRP archive hash. Check .tools/frp-linux.tar.gz.'
        }
        $out = Join-Path $PSScriptRoot 'dist/ptun-linux-amd64'
        New-Item -ItemType Directory -Path $out -Force | Out-Null
        tar.exe -xzf $src -C $out --strip-components=1 frp_0.71.0_linux_amd64/frpc
        if ($LASTEXITCODE) { throw 'Could not extract Linux frpc' }
        $previous = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
        try {
            $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = 'linux', 'amd64', '0'
            & $go build -trimpath -ldflags '-s -w' -o "$out/ptun" ./app
            if ($LASTEXITCODE) { throw 'Linux build failed' }
        } finally {
            $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $previous
        }
        $archive = Join-Path $PSScriptRoot "dist/ptun-v$version-linux-amd64.tar.gz"
        $stream = [IO.File]::Create($archive)
        try {
            $gzip = [IO.Compression.GZipStream]::new($stream, [IO.Compression.CompressionLevel]::Optimal)
            $tar = [System.Formats.Tar.TarWriter]::new($gzip)
            foreach ($name in 'ptun','frpc','README.md','LICENSE-frp.txt','NOTICE.txt') {
                $executable = $name -in 'ptun','frpc'
                $file = if ($executable) { "$out/$name" } else { "$PSScriptRoot/dist/ptun/$name" }
                $entry = [System.Formats.Tar.UstarTarEntry]::new([System.Formats.Tar.TarEntryType]::RegularFile, "ptun/$name")
                $entry.Mode = if ($executable) { 493 } else { 420 } # 0755 / 0644
                $entry.DataStream = [IO.File]::OpenRead($file)
                try { $tar.WriteEntry($entry) } finally { $entry.DataStream.Dispose() }
            }
        } finally {
            if ($tar) { $tar.Dispose() }
            if ($gzip) { $gzip.Dispose() }
            $stream.Dispose()
        }
        Get-FileHash -LiteralPath $archive
    }
} finally {
    Pop-Location
}
