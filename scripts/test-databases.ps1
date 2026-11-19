param(
    [Parameter(Mandatory=$true)][string]$EnvironmentFile,
    [Parameter(Mandatory=$true)][string]$UpstreamDirectory,
    [Parameter(Mandatory=$true)][string]$PreviousExtensionDirectory,
    [string]$DockerPath = 'docker',
    [string]$ModuleCache = (Join-Path $env:USERPROFILE 'go\pkg\mod'),
    [string]$Network = 'newapi-test_default',
    [ValidateSet('sqlite','mysql','postgres')][string[]]$Engines = @('sqlite','mysql','postgres'),
    [string]$ArtifactDirectory = (Join-Path $env:TEMP ('newapi-matrix-' + [guid]::NewGuid().ToString('N').Substring(0,12))),
    [switch]$SkipCompile
)
$ErrorActionPreference = 'Stop'
$newapiRoot = Split-Path -Parent $PSScriptRoot
$newapiGoImage = 'golang:1.26.11-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0'
$newapiMysqlImage = 'mysql:8.4@sha256:0f51e63e537a1f176423fa03ef559aabe6fa4372a53160a44bc7e75da7d15364'
$newapiPostgresImage = 'postgres:17-alpine@sha256:a77aa70e641402a21411b92b721c58d10f23b50ae5fdd2333efd22d166e1e5f7'
$EnvironmentFile = (Resolve-Path -LiteralPath $EnvironmentFile).Path
$UpstreamDirectory = (Resolve-Path -LiteralPath $UpstreamDirectory).Path
$PreviousExtensionDirectory = (Resolve-Path -LiteralPath $PreviousExtensionDirectory).Path
$ModuleCache = (Resolve-Path -LiteralPath $ModuleCache).Path
if (-not (Test-Path -LiteralPath (Join-Path $UpstreamDirectory 'model\main.go'))) { throw 'An independently verified upstream checkout is required.' }
New-Item -ItemType Directory -Path $ArtifactDirectory -Force | Out-Null
$ArtifactDirectory = (Resolve-Path -LiteralPath $ArtifactDirectory).Path
$newapiSettings = @{}
foreach ($newapiLine in Get-Content -LiteralPath $EnvironmentFile) {
    if ($newapiLine -match '^([A-Z_]+)=(.*)$') { $newapiSettings[$matches[1]] = $matches[2] }
}
foreach ($newapiName in @('MYSQL_ROOT_PASSWORD','MYSQL_PASSWORD','POSTGRES_PASSWORD')) {
    if (-not $newapiSettings[$newapiName]) { throw "Missing $newapiName in the isolated test environment file." }
}
$newapiRun = 'matrix_' + (Get-Date -Format 'yyyyMMddHHmmss') + '_' + [guid]::NewGuid().ToString('N').Substring(0,6)
$newapiForkSources = [ordered]@{}
foreach ($newapiSource in Get-ChildItem -LiteralPath (Join-Path $newapiRoot 'gateway\linemanager') -Filter '*.go' -File | Sort-Object Name) {
    $newapiForkSources[$newapiSource.Name] = (Get-FileHash -Algorithm SHA256 -LiteralPath $newapiSource.FullName).Hash
}
$newapiReceipt = [ordered]@{
    run = $newapiRun
    started = (Get-Date).ToUniversalTime().ToString('o')
    baseline_method = 'Compile scripts/fixtures/upstream_seed.go from independent official module, run real model.InitDB/InitLogDB, seed User/Channel/Token/Log and snapshot every native index.'
    upstream_ref = 'v1.0.0-rc.51'
    upstream_version_file = [System.IO.File]::ReadAllText((Join-Path $UpstreamDirectory 'VERSION')).Trim()
    upstream_model_main_sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $UpstreamDirectory 'model\main.go')).Hash
	previous_extension_version = [System.IO.File]::ReadAllText((Join-Path $PreviousExtensionDirectory 'gateway\VERSION')).Trim()
	previous_extension_store_sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $PreviousExtensionDirectory 'gateway\linemanager\store.go')).Hash
    build_image = $newapiGoImage
    fork_linemanager_sources = $newapiForkSources
    cases = @()
}

function Invoke-MatrixDocker {
    param([string[]]$Arguments, [string]$LogPath)
    if ($LogPath) {
        & $DockerPath @Arguments 2>&1 | Tee-Object -FilePath $LogPath | Where-Object { $_ -match '^=== RUN|^--- PASS|^--- FAIL|^PASS$|^FAIL$|PASS (sqlite|mysql|postgres)/|Official rc.51 migration' } | ForEach-Object { Write-Output $_ }
    } else {
        & $DockerPath @Arguments
    }
    if ($LASTEXITCODE -ne 0) {
        if ($LogPath) { Get-Content -LiteralPath $LogPath -Tail 55 }
        throw "Docker matrix command failed with exit code $LASTEXITCODE. Credentials were not printed."
    }
}

$newapiBuildArgs = @('run','--rm','--mount',"type=bind,source=$newapiRoot,target=/src,readonly",'--mount',"type=bind,source=$UpstreamDirectory,target=/upstream,readonly",'--mount',"type=bind,source=$ArtifactDirectory,target=/matrix",'--mount',"type=bind,source=$ModuleCache,target=/go/pkg/mod",'--mount','type=volume,source=newapi-go-build-cache,target=/root/.cache/go-build','--env','GOTOOLCHAIN=local','--env','GOWORK=off','--env','CGO_ENABLED=0','--env','GOMAXPROCS=4','--env','GOFLAGS=-mod=readonly','--env','GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct')
if (-not $SkipCompile) {
    Invoke-MatrixDocker -Arguments ($newapiBuildArgs + @('--mount',"type=bind,source=$PreviousExtensionDirectory,target=/previous,readonly",'--workdir','/previous/gateway',$newapiGoImage,'go','build','-p','4','-o','/matrix/extension-seed','/src/scripts/fixtures/extension_seed.go')) -LogPath (Join-Path $ArtifactDirectory 'compile-extension.log')
    Invoke-MatrixDocker -Arguments ($newapiBuildArgs + @('--workdir','/upstream',$newapiGoImage,'go','build','-p','4','-o','/matrix/upstream-seed','/src/scripts/fixtures/upstream_seed.go')) -LogPath (Join-Path $ArtifactDirectory 'compile-upstream.log')
    Invoke-MatrixDocker -Arguments ($newapiBuildArgs + @('--workdir','/src/gateway',$newapiGoImage,'go','test','-p','4','-c','-o','/matrix/linemanager.test','./linemanager')) -LogPath (Join-Path $ArtifactDirectory 'compile-fork.log')
}
foreach ($newapiBinary in @('upstream-seed','extension-seed','linemanager.test')) {
    if (-not (Test-Path -LiteralPath (Join-Path $ArtifactDirectory $newapiBinary))) { throw "Missing compiled binary $newapiBinary" }
}

foreach ($newapiEngine in $Engines) {
    foreach ($newapiScenario in @('fresh','upgrade','extension')) {
        $newapiCase = "${newapiRun}_${newapiEngine}_${newapiScenario}"
        $newapiLogDatabase = "${newapiCase}_log"
        $newapiCaseEnv = @('NEWAPI_MATRIX_ALLOW=isolated-fixtures',"NEWAPI_MATRIX_ENGINE=$newapiEngine","NEWAPI_MATRIX_SCENARIO=$newapiScenario","NEWAPI_MATRIX_BASELINE=/matrix/$newapiCase-baseline.json",'SQL_MAX_IDLE_CONNS=2','SQL_MAX_OPEN_CONNS=6','SQL_SLOW_THRESHOLD_MS=0','GIN_MODE=release')
        Write-Output "Starting $newapiEngine / $newapiScenario in isolated schema $newapiCase"
        switch ($newapiEngine) {
            'sqlite' {
                $newapiCaseEnv += @('SQL_DSN=local','LOG_SQL_DSN=',"SQLITE_PATH=/matrix/$newapiCase.sqlite?_pragma=busy_timeout(10000)")
            }
            'mysql' {
                $newapiSQL = "CREATE DATABASE $newapiCase CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; CREATE DATABASE $newapiLogDatabase CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL ON $newapiCase.* TO 'newapi_test'@'%'; GRANT ALL ON $newapiLogDatabase.* TO 'newapi_test'@'%';"
                Invoke-MatrixDocker -Arguments @('run','--rm','--network',$Network,'--env-file',$EnvironmentFile,'--env',"MATRIX_SQL=$newapiSQL",$newapiMysqlImage,'sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql --host=mysql --user=root --execute="$MATRIX_SQL"')
                $newapiCaseEnv += @("SQL_DSN=newapi_test:$($newapiSettings['MYSQL_PASSWORD'])@tcp(mysql:3306)/${newapiCase}?charset=utf8mb4&parseTime=True&loc=Local","LOG_SQL_DSN=newapi_test:$($newapiSettings['MYSQL_PASSWORD'])@tcp(mysql:3306)/${newapiLogDatabase}?charset=utf8mb4&parseTime=True&loc=Local")
            }
            'postgres' {
                foreach ($newapiDatabase in @($newapiCase,$newapiLogDatabase)) {
                    Invoke-MatrixDocker -Arguments @('run','--rm','--network',$Network,'--env-file',$EnvironmentFile,'--env',"MATRIX_DATABASE=$newapiDatabase",$newapiPostgresImage,'sh','-c','PGPASSWORD="$POSTGRES_PASSWORD" exec psql --host=postgres --username=newapi_test --dbname=postgres --set=ON_ERROR_STOP=1 --command="CREATE DATABASE $MATRIX_DATABASE"')
                }
                $newapiPgPassword = [uri]::EscapeDataString($newapiSettings['POSTGRES_PASSWORD'])
                $newapiCaseEnv += @("SQL_DSN=postgres://newapi_test:${newapiPgPassword}@postgres:5432/${newapiCase}?sslmode=disable","LOG_SQL_DSN=postgres://newapi_test:${newapiPgPassword}@postgres:5432/${newapiLogDatabase}?sslmode=disable")
            }
        }
        $newapiCaseEnvPath = Join-Path $ArtifactDirectory "$newapiCase.env"
        [System.IO.File]::WriteAllLines($newapiCaseEnvPath, $newapiCaseEnv)
        $newapiRunArgs = @('run','--rm','--network',$Network,'--env-file',$newapiCaseEnvPath,'--mount',"type=bind,source=$ArtifactDirectory,target=/matrix",'--workdir','/matrix',$newapiGoImage)
        $newapiResult = [ordered]@{engine=$newapiEngine;scenario=$newapiScenario;schema=$newapiCase;separate_log_database=($newapiEngine -ne 'sqlite');status='running'}
        try {
            if ($newapiScenario -in @('upgrade','extension')) {
                Invoke-MatrixDocker -Arguments ($newapiRunArgs + @('/matrix/upstream-seed')) -LogPath (Join-Path $ArtifactDirectory "$newapiCase-upstream.log")
            }
            if ($newapiScenario -eq 'extension') {
                Invoke-MatrixDocker -Arguments ($newapiRunArgs + @('/matrix/extension-seed')) -LogPath (Join-Path $ArtifactDirectory "$newapiCase-extension.log")
            }
            Invoke-MatrixDocker -Arguments ($newapiRunArgs + @('/matrix/linemanager.test','-test.run','^TestStoreIntegration$','-test.v','-test.timeout','5m')) -LogPath (Join-Path $ArtifactDirectory "$newapiCase-test.log")
            $newapiResult.status = 'passed'
        } catch {
            $newapiResult.status = 'failed'
            throw
        } finally {
            $newapiReceipt.cases += $newapiResult
            $newapiReceipt | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $ArtifactDirectory 'receipt.json') -Encoding UTF8
        }
    }
}
$newapiReceipt.completed = (Get-Date).ToUniversalTime().ToString('o')
$newapiReceipt | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $ArtifactDirectory 'receipt.json') -Encoding UTF8
Write-Output "All $($newapiReceipt.cases.Count) database cases passed. Receipt: $ArtifactDirectory\receipt.json"
Write-Output 'Fixture schemas, logs, and local secret environment files were preserved for review; none were added to Git.'
