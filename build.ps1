# PowerShell 7, Go 1.26.12, Windows x64
param([string]$Frpc = (Join-Path $PSScriptRoot '.tools\frp\frpc.exe'))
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
    Copy-Item -LiteralPath $Frpc -Destination 'dist\ptun\frpc.exe' -Force
    Copy-Item -LiteralPath 'docs\LICENSE-frp.txt','docs\README.md' -Destination 'dist\ptun' -Force
    $notices = @('Go', (Get-Content -Raw -LiteralPath (Join-Path (& $go env GOROOT) 'LICENSE')))
    foreach ($module in @('github.com/jchv/go-webview2','github.com/jchv/go-winloader','github.com/quic-go/quic-go','golang.org/x/sys','golang.org/x/net','golang.org/x/crypto')) {
        $dir = & $go list -m -f '{{.Dir}}' $module
        $name = if ($module -eq 'github.com/jchv/go-winloader') { 'LICENSE.md' } else { 'LICENSE' }
        $notices += @($module, (Get-Content -Raw -LiteralPath (Join-Path $dir $name)))
        if ($module -eq 'github.com/jchv/go-webview2') {
            $notices += @('Microsoft WebView2 SDK', (Get-Content -Raw -LiteralPath (Join-Path $dir 'webviewloader\sdk\LICENSE.txt')))
        }
    }
    Set-Content -LiteralPath 'dist\ptun\NOTICE.txt' -Value ($notices -join [Environment]::NewLine) -Encoding utf8
    $files = @('ptun.exe','frpc.exe','README.md','LICENSE-frp.txt','NOTICE.txt') | ForEach-Object {Join-Path 'dist\ptun' $_}
    Compress-Archive -LiteralPath $files -DestinationPath 'dist\ptun-win64.zip' -Force
    $archive = "dist\ptun-v$version-win64.zip"
    Copy-Item -LiteralPath 'dist\ptun-win64.zip' -Destination $archive -Force
    Get-FileHash -LiteralPath $archive
} finally {
    Pop-Location
}
