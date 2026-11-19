#requires -Version 7.0
param(
    [Parameter(Mandatory = $true)][string]$LoginFile,
    [Parameter(Mandatory = $true)][string]$ArtifactDirectory,
    [ValidateSet('Baseline', 'Compare')][string]$Mode = 'Baseline'
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

# The login is the only POST. This verifier never publishes configuration,
# creates channels, invokes inference/probes, requests exports, or sends mail.
$newapiBase = 'http://127.0.0.1:3001'
$newapiRoot = [System.IO.Path]::GetFullPath((Split-Path -Parent $PSScriptRoot))
$newapiArtifactRoot = [System.IO.Path]::GetFullPath($ArtifactDirectory)
if ($newapiArtifactRoot.Equals($newapiRoot, [System.StringComparison]::OrdinalIgnoreCase) -or
    $newapiArtifactRoot.StartsWith($newapiRoot + [System.IO.Path]::DirectorySeparatorChar, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw 'Read-only verification artifacts must be outside the source checkout.'
}
New-Item -ItemType Directory -Path $newapiArtifactRoot -Force | Out-Null
$newapiBaselinePath = Join-Path $newapiArtifactRoot 'baseline.json'
if ($Mode -eq 'Baseline' -and (Test-Path -LiteralPath $newapiBaselinePath)) { throw 'Baseline already exists; choose a new artifact directory to avoid overwriting it.' }
if ($Mode -eq 'Compare' -and -not (Test-Path -LiteralPath $newapiBaselinePath)) { throw 'The original baseline is required for comparison.' }

function ConvertTo-CanonicalValue {
    param([AllowNull()]$Value)
    if ($null -eq $Value) { return $null }
    if ($Value -is [System.Collections.IDictionary] -or $Value -is [pscustomobject]) {
        $result = [System.Collections.Generic.SortedDictionary[string, object]]::new([System.StringComparer]::Ordinal)
        if ($Value -is [System.Collections.IDictionary]) {
            foreach ($key in $Value.Keys) { $result.Add([string]$key, (ConvertTo-CanonicalValue $Value[$key])) }
        } else {
            foreach ($property in $Value.PSObject.Properties) { $result.Add($property.Name, (ConvertTo-CanonicalValue $property.Value)) }
        }
        return $result
    }
    if ($Value -is [System.Collections.IEnumerable] -and $Value -isnot [string]) {
        $result = [System.Collections.Generic.List[object]]::new()
        foreach ($entry in $Value) { $result.Add((ConvertTo-CanonicalValue $entry)) }
        return ,($result.ToArray())
    }
    return $Value
}

function Get-SnapshotHash {
    param([AllowNull()]$Value)
    $canonical = ConvertTo-CanonicalValue $Value
    $json = ConvertTo-Json -InputObject $canonical -Depth 100 -Compress
    $digest = [System.Security.Cryptography.SHA256]::HashData([System.Text.Encoding]::UTF8.GetBytes($json))
    return [System.Convert]::ToHexString($digest).ToLowerInvariant()
}

function Assert-ResponseFields {
    param($Value, [string[]]$Fields, [string]$Label)
    if ($null -eq $Value) { throw "Missing response data: $Label" }
    foreach ($field in $Fields) {
        if ($field -notin $Value.PSObject.Properties.Name) { throw "Missing response field $field at $Label" }
    }
}

function Get-LegacyRecoveryProjection {
    param($Recovery)
    # lines.3 adds coverage/cooldown/spacing. Those defaults must not hide a
    # change to any recovery setting that already existed in lines.2.
    Assert-ResponseFields $Recovery @('enabled', 'interval_seconds', 'attempts', 'successes', 'consecutive', 'timezone', 'start_hour', 'end_hour', 'timeout_seconds') 'protected recovery configuration'
    return [ordered]@{
        enabled = $Recovery.enabled
        interval_seconds = $Recovery.interval_seconds
        attempts = $Recovery.attempts
        successes = $Recovery.successes
        consecutive = $Recovery.consecutive
        timezone = $Recovery.timezone
        start_hour = $Recovery.start_hour
        end_hour = $Recovery.end_hour
        timeout_seconds = $Recovery.timeout_seconds
    }
}

function Assert-PagedResponse {
    param($Value, [string]$Label, [string]$ItemsField = 'items', [switch]$RequirePage)
    Assert-ResponseFields $Value @($ItemsField, 'total') $Label
    if ($null -ne $Value.$ItemsField -and $Value.$ItemsField -isnot [array]) { throw "Expected an array at $Label.$ItemsField" }
    if ($Value.total -isnot [ValueType] -or $Value.total -lt 0 -or [Math]::Truncate([double]$Value.total) -ne [double]$Value.total) { throw "Expected a nonnegative integer total at $Label" }
    if ($RequirePage) {
        Assert-ResponseFields $Value @('page', 'page_size') $Label
        if ($Value.page -lt 1 -or $Value.page_size -lt 1) { throw "Invalid pagination at $Label" }
    }
}

function Get-ProbeTaskPage {
    param($Response)
    Assert-ResponseFields $Response @('data') '/probes/tasks envelope'
    # Accept the previous array, the current array + outer meta, and an
    # items/total page. Never mistake the current page length for its total.
    if ($null -eq $Response.data -or $Response.data -is [array]) {
        $items = @()
        if ($null -ne $Response.data) { $items = $Response.data }
        $total = $items.Count
        if ('meta' -in $Response.PSObject.Properties.Name) {
            Assert-ResponseFields $Response.meta @('total', 'page', 'page_size') '/probes/tasks meta'
            $page = [pscustomobject]@{ items = $items; total = $Response.meta.total; page = $Response.meta.page; page_size = $Response.meta.page_size }
            Assert-PagedResponse $page '/probes/tasks' -RequirePage
            $total = $Response.meta.total
        }
        return [pscustomobject]@{ items = $items; total = $total }
    }
    Assert-PagedResponse $Response.data '/probes/tasks'
    return $Response.data
}

$newapiReceipt = [ordered]@{
    mode = $Mode
    started = [DateTimeOffset]::UtcNow.ToString('o')
    base_url = $newapiBase
    checks = [System.Collections.Generic.List[object]]::new()
    credential_material_saved = $false
    provider_requests_made = $false
    configuration_writes_made = $false
}
$newapiCredentials = Get-Content -LiteralPath $LoginFile -Raw | ConvertFrom-Json
Assert-ResponseFields $newapiCredentials @('username', 'password') 'local login file'
if ('base_url' -in $newapiCredentials.PSObject.Properties.Name -and $newapiCredentials.base_url.TrimEnd('/') -ne $newapiBase) {
    throw 'The credential file does not refer to the fixed local gateway.'
}
$newapiLoginBody = @{ username = $newapiCredentials.username; password = $newapiCredentials.password } | ConvertTo-Json -Compress
try {
    $newapiLogin = Invoke-RestMethod -Uri "$newapiBase/api/user/login" -Method Post -ContentType 'application/json' -Body $newapiLoginBody -SessionVariable newapiSession -TimeoutSec 20
} catch { throw 'Native local login request failed; credential and response details were suppressed.' }
$newapiLoginBody = $null
$newapiCredentials = $null
if (-not $newapiLogin.success) { throw 'Native local administrator login was rejected; response details were suppressed.' }
Assert-ResponseFields $newapiLogin.data @('access_token', 'user') 'native login data'
$newapiUserID = [int]$newapiLogin.data.user.id
if ($newapiUserID -lt 1 -or [string]::IsNullOrWhiteSpace($newapiLogin.data.access_token)) { throw 'Native login did not return a usable session.' }
$newapiHeaders = @{ Authorization = 'Bearer ' + $newapiLogin.data.access_token; 'New-Api-User' = [string]$newapiUserID }
$newapiLogin = $null
$newapiReceipt.checks.Add([ordered]@{ path = '/api/user/login'; result = 'native login succeeded; credentials/session excluded from artifacts' })

function Invoke-LocalRead {
    param([string]$Path)
    if (-not $Path.StartsWith('/api/')) { throw 'Read verifier accepts only local API paths.' }
    try {
        $response = Invoke-RestMethod -Uri ($newapiBase + $Path) -Method Get -Headers $newapiHeaders -WebSession $newapiSession -TimeoutSec 20
    } catch { throw "Read-only local API request failed: GET $Path (response details suppressed)." }
    if ($null -eq $response -or -not $response.success) { throw "Read-only local API reported failure: GET $Path (response details suppressed)." }
    $newapiReceipt.checks.Add([ordered]@{ path = $Path; result = 'success' })
    return $response
}

$newapiStatus = (Invoke-LocalRead '/api/status').data
Assert-ResponseFields $newapiStatus @('version') '/api/status'
$newapiSelf = (Invoke-LocalRead '/api/user/self').data
Assert-ResponseFields $newapiSelf @('id', 'quota', 'used_quota', 'request_count', 'role', 'status') '/api/user/self'
if ([int]$newapiSelf.id -ne $newapiUserID -or [int]$newapiSelf.role -lt 10) { throw 'The authenticated account is not the expected administrator.' }
$newapiLineStatus = (Invoke-LocalRead '/api/line-manager/status').data
Assert-ResponseFields $newapiLineStatus @('ready', 'revision', 'worker_running') '/api/line-manager/status'
if (-not $newapiLineStatus.ready -or -not $newapiLineStatus.worker_running) { throw 'The local line manager and its workers must be ready.' }
$newapiConfig = (Invoke-LocalRead '/api/line-manager/config').data
Assert-ResponseFields $newapiConfig @('revision', 'config') '/api/line-manager/config'
Assert-ResponseFields $newapiConfig.config @('routing', 'quality', 'health', 'recovery', 'notifications') 'existing configuration'
$newapiChannelsResponse = Invoke-LocalRead '/api/line-manager/channels'
if ($newapiChannelsResponse.data -isnot [array]) { throw 'Channel summary must be an array.' }
$newapiChannels = @($newapiChannelsResponse.data | Sort-Object id | ForEach-Object {
    Assert-ResponseFields $_ @('id', 'name', 'status', 'models', 'group') 'channel summary'
    # Explicit projection: no channel key/base URL/headers can reach artifacts.
    [ordered]@{ id = $_.id; name = $_.name; status = $_.status; models = $_.models; group = $_.group }
})
$newapiStates = (Invoke-LocalRead '/api/line-manager/states').data
if ($newapiStates -isnot [array]) { throw 'Health states must be an array.' }
$newapiTraces = (Invoke-LocalRead '/api/line-manager/traces?page=1&page_size=1').data
Assert-ResponseFields $newapiTraces @('items', 'total') 'trace list metadata'
$newapiVersions = (Invoke-LocalRead '/api/line-manager/versions').data
if ($newapiVersions -isnot [array]) { throw 'Configuration versions must be an array.' }

$newapiLegacy = [ordered]@{
    routing = $newapiConfig.config.routing
    quality = $newapiConfig.config.quality
    health = $newapiConfig.config.health
    recovery = Get-LegacyRecoveryProjection $newapiConfig.config.recovery
    notifications = [ordered]@{
        enabled = $newapiConfig.config.notifications.enabled
        recipients = $newapiConfig.config.notifications.recipients
        max_retries = $newapiConfig.config.notifications.max_retries
    }
}
$newapiAccount = [ordered]@{ id = $newapiSelf.id; role = $newapiSelf.role; status = $newapiSelf.status; quota = $newapiSelf.quota; used_quota = $newapiSelf.used_quota; request_count = $newapiSelf.request_count }
$newapiSnapshot = [ordered]@{
    captured_at = [DateTimeOffset]::UtcNow.ToString('o')
    base_url = $newapiBase
    version = $newapiStatus.version
    revision = $newapiConfig.revision
    legacy_config = $newapiLegacy
    legacy_config_hash = Get-SnapshotHash $newapiLegacy
    channels_summary = $newapiChannels
    channels_summary_hash = Get-SnapshotHash $newapiChannels
    account_summary = $newapiAccount
    account_summary_hash = Get-SnapshotHash $newapiAccount
    metadata = [ordered]@{ channel_count = $newapiChannels.Count; state_count = $newapiStates.Count; trace_total = $newapiTraces.total; version_count = $newapiVersions.Count }
}

if ($Mode -eq 'Compare') {
    $newapiBaseline = Get-Content -LiteralPath $newapiBaselinePath -Raw | ConvertFrom-Json
    if ($newapiBaseline.base_url -ne $newapiBase) { throw 'Baseline belongs to a different endpoint.' }
    $newapiDifferences = [System.Collections.Generic.List[string]]::new()
    foreach ($item in @('legacy_config_hash', 'channels_summary_hash', 'account_summary_hash', 'revision')) {
        if ([string]$newapiBaseline.$item -cne [string]$newapiSnapshot[$item]) { $newapiDifferences.Add($item) }
    }
    $newapiReceipt.comparison = [ordered]@{ unchanged = ($newapiDifferences.Count -eq 0); differences = $newapiDifferences.ToArray(); baseline_version = $newapiBaseline.version; current_version = $newapiStatus.version }
    $newapiDiagnostics = (Invoke-LocalRead '/api/line-manager/diagnostics').data
    Assert-ResponseFields $newapiDiagnostics @('database_available', 'pending_backfill', 'retention', 'runs', 'spool', 'execution') '/diagnostics'
    if (-not $newapiDiagnostics.database_available) { throw 'Database-backed diagnostics are unavailable after deployment; spool data alone is insufficient for acceptance.' }
    Assert-ResponseFields $newapiDiagnostics.spool @('enabled', 'ready', 'pending', 'quarantined', 'quarantined_bytes', 'quarantine_total', 'counter_persistence_error') '/diagnostics spool'
    Assert-ResponseFields $newapiDiagnostics.execution @('single_instance', 'counter_scope', 'limited_channel_inflight', 'channel_queued', 'admission_rejections', 'selections') '/diagnostics execution'
    $newapiUntil = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
    $newapiSince = $newapiUntil - 86400
    $newapiAnalytics = (Invoke-LocalRead "/api/line-manager/analytics?start_time=$newapiSince&end_time=$newapiUntil").data
    Assert-ResponseFields $newapiAnalytics @('requests', 'request_statuses', 'attempts', 'channels', 'latencies', 'coverage', 'costs', 'error_distribution', 'retry_distribution', 'switch_reasons', 'retried_requests', 'rescued_requests') '/analytics'
    # Native billing statistics contain numeric metadata, not conversation or
    # error-log bodies. No individual bill or raw log content is requested.
    $newapiNativeBills = (Invoke-LocalRead "/api/log/stat?type=2&start_timestamp=$newapiSince&end_timestamp=$newapiUntil").data
    Assert-ResponseFields $newapiNativeBills @('quota', 'rpm', 'tpm') 'native billing statistics metadata'
    $newapiProbeTasks = Get-ProbeTaskPage (Invoke-LocalRead '/api/line-manager/probes/tasks?page=1&page_size=1')
    $newapiProbeBatches = (Invoke-LocalRead '/api/line-manager/probes/batches?page=1&page_size=1').data
    Assert-PagedResponse $newapiProbeBatches '/probes/batches' -RequirePage
    $newapiProbeAttempts = (Invoke-LocalRead '/api/line-manager/probes/attempts?page=1&page_size=1').data
    Assert-PagedResponse $newapiProbeAttempts '/probes/attempts' -RequirePage
    $newapiUnknownAttempts = (Invoke-LocalRead '/api/line-manager/probes/attempts?page=1&page_size=1&status=unknown_usage').data
    Assert-PagedResponse $newapiUnknownAttempts '/probes/attempts unknown usage' -RequirePage
    $newapiBudgets = (Invoke-LocalRead '/api/line-manager/probes/budgets?page=1&page_size=1').data
    Assert-ResponseFields $newapiBudgets @('config', 'ledgers', 'strict_cost_supported', 'day') '/probes/budgets'
    Assert-PagedResponse $newapiBudgets '/probes/budgets' -ItemsField 'ledgers' -RequirePage
    $newapiQuarantine = (Invoke-LocalRead '/api/line-manager/diagnostics/spool/quarantine?page=1&page_size=1').data
    Assert-ResponseFields $newapiQuarantine @('repair_policy') '/diagnostics/spool/quarantine'
    Assert-PagedResponse $newapiQuarantine '/diagnostics/spool/quarantine'
    # Prometheus is an authenticated text response, not a JSON envelope. Only
    # validate its content type and numeric samples; never persist raw output.
    $newapiMetricsPath = '/api/line-manager/metrics'
    try {
        $newapiMetrics = Invoke-WebRequest -Uri ($newapiBase + $newapiMetricsPath) -Method Get -Headers $newapiHeaders -WebSession $newapiSession -TimeoutSec 20
    } catch { throw 'Read-only metrics request failed; response details suppressed.' }
    if ([string]$newapiMetrics.Headers['Content-Type'] -notmatch '^text/plain') { throw 'Metrics did not return Prometheus text.' }
    $newapiMetricsText = [string]$newapiMetrics.Content
    if ($newapiMetricsText -notmatch '(?m)^# TYPE newapi_line_selection_seconds histogram\r?$') { throw 'Missing Prometheus selection histogram declaration.' }
    foreach ($name in @('newapi_line_selection_seconds_count', 'newapi_line_selection_seconds_sum', 'newapi_line_channel_inflight', 'newapi_line_channel_queued', 'newapi_line_admission_rejections_total', 'newapi_line_spool_pending', 'newapi_line_spool_bytes', 'newapi_line_spool_lost_total')) {
        if ($newapiMetricsText -notmatch ('(?m)^' + [regex]::Escape($name) + ' [0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?\r?$')) { throw "Missing or invalid numeric metric: $name" }
    }
    $newapiMetrics = $null
    $newapiMetricsText = $null
    $newapiReceipt.checks.Add([ordered]@{ path = $newapiMetricsPath; result = 'authenticated Prometheus content type and numeric samples validated; raw output excluded' })
    $newapiNotifications = (Invoke-LocalRead '/api/line-manager/notifications?page=1&page_size=1').data
    Assert-ResponseFields $newapiNotifications @('items', 'total') '/notifications'
    $newapiNotificationCases = (Invoke-LocalRead '/api/line-manager/notifications/cases?page=1&page_size=1').data
    Assert-PagedResponse $newapiNotificationCases '/notifications/cases'
    $newapiNotificationStatus = (Invoke-LocalRead '/api/line-manager/notifications/status').data
    Assert-ResponseFields $newapiNotificationStatus @('enabled', 'pending', 'sending', 'failed', 'unknown_last_hour', 'worker_running') '/notifications/status'
    $newapiExports = (Invoke-LocalRead '/api/line-manager/exports?page=1&page_size=1').data
    Assert-ResponseFields $newapiExports @('items', 'total') '/exports'
    $newapiReceipt.new_api_counts = [ordered]@{ analytics_requests_24h = $newapiAnalytics.requests; probe_tasks = $newapiProbeTasks.total; probe_batches = $newapiProbeBatches.total; probe_attempts = $newapiProbeAttempts.total; unknown_probe_attempts = $newapiUnknownAttempts.total; quarantine_records = $newapiQuarantine.total; budget_ledgers = $newapiBudgets.total; notifications = $newapiNotifications.total; notification_cases = $newapiNotificationCases.total; exports = $newapiExports.total; pending_backfill = $newapiDiagnostics.pending_backfill }
    $newapiSnapshot | ConvertTo-Json -Depth 100 | Set-Content -LiteralPath (Join-Path $newapiArtifactRoot 'after.json') -Encoding utf8
} else {
    $newapiSnapshot | ConvertTo-Json -Depth 100 | Set-Content -LiteralPath $newapiBaselinePath -Encoding utf8
}
$newapiReceipt.completed = [DateTimeOffset]::UtcNow.ToString('o')
$newapiReceipt.version = $newapiStatus.version
$newapiReceipt.revision = $newapiConfig.revision
$newapiReceipt.channel_count = $newapiChannels.Count
$newapiReceiptPath = Join-Path $newapiArtifactRoot ($Mode.ToLowerInvariant() + '-receipt.json')
$newapiReceipt | ConvertTo-Json -Depth 20 | Set-Content -LiteralPath $newapiReceiptPath -Encoding utf8
$newapiHeaders = $null
$newapiSession = $null
if ($Mode -eq 'Compare' -and -not $newapiReceipt.comparison.unchanged) { throw "Read-only comparison detected changed protected summaries; see $newapiReceiptPath. No changes were reverted." }
Write-Output "$Mode read-only verification passed. Version: $($newapiStatus.version). Receipt: $newapiReceiptPath"
