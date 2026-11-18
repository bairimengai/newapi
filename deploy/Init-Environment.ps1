param([string]$OutputPath = (Join-Path $PSScriptRoot '.env'))
$ErrorActionPreference = 'Stop'
if (Test-Path -LiteralPath $OutputPath) {
    throw "Refusing to replace existing environment file: $OutputPath"
}
$newapiEnvironment = Get-Content -LiteralPath (Join-Path $PSScriptRoot '.env.example') -Raw
foreach ($newapiKey in @('MYSQL_ROOT_PASSWORD', 'MYSQL_PASSWORD', 'REDIS_PASSWORD', 'SESSION_SECRET', 'POSTGRES_PASSWORD')) {
    $newapiBytes = New-Object byte[] 32
    $newapiRng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try { $newapiRng.GetBytes($newapiBytes) } finally { $newapiRng.Dispose() }
    $newapiSecret = [System.BitConverter]::ToString($newapiBytes).Replace('-', '').ToLowerInvariant()
    $newapiEnvironment = $newapiEnvironment -replace "(?m)^$newapiKey=.*$", "$newapiKey=$newapiSecret"
}
[System.IO.File]::WriteAllText([System.IO.Path]::GetFullPath($OutputPath), $newapiEnvironment)
Write-Output "Created $OutputPath. Credentials were not printed."
