[CmdletBinding()]
param([string]$SourceRoot)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($SourceRoot)) { $SourceRoot = Join-Path $PSScriptRoot '..\..' }
$source = (Resolve-Path -LiteralPath $SourceRoot).Path
$collector = Join-Path $PSScriptRoot 'collect-inspection-evidence.ps1'
$tempRoot = [System.IO.Path]::GetFullPath($env:TEMP)
$testRoot = Join-Path $tempRoot ('reviewproof-evidence-offline-' + [Guid]::NewGuid().ToString('N'))
[string]$stage = 'setup'
$script:lastCollectorStage = 'none'
$script:lastCollectorExit = -1
[void][System.IO.Directory]::CreateDirectory($testRoot)

function Invoke-Collector([string[]]$Arguments, [string]$Directory, [long]$MaximumStdout = 8388608,
	[switch]$Recover, [string]$Executable = $script:binary) {
	$runnerStdout = Join-Path $testRoot ([Guid]::NewGuid().ToString('N') + '.runner-out')
	$runnerStderr = Join-Path $testRoot ([Guid]::NewGuid().ToString('N') + '.runner-err')
	$childArguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $collector,
		'-ExecutablePath', $Executable, '-SourceRoot', $source, '-MaximumStdoutBytes', [string]$MaximumStdout)
	if ($Recover) {
		$childArguments += @('-RecoverEvidenceDirectory', $Directory)
	} else {
		$argumentJson = '[]'
		if ($Arguments.Count -gt 0) { $argumentJson = ConvertTo-Json -InputObject $Arguments -Compress }
		$argumentJsonBase64 = [Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($argumentJson))
		$childArguments += @('-EvidenceDirectory', $Directory, '-ArgumentJsonBase64', $argumentJsonBase64)
	}
	$previousErrorPreference = $ErrorActionPreference
	$ErrorActionPreference = 'Continue'
	& powershell.exe @childArguments 1> $runnerStdout 2> $runnerStderr
	$code = [int]$LASTEXITCODE
	$ErrorActionPreference = $previousErrorPreference
	$script:lastCollectorExit = $code
	$script:lastCollectorStage = 'none'
	if ($code -ne 0 -and [System.IO.File]::Exists($runnerStderr)) {
		$captured = [System.IO.File]::ReadAllText($runnerStderr)
		if ($captured -match 'evidence collection failed at ([a-z_]+) \(([A-Za-z]+Exception|OperationFailed)\);') {
			$script:lastCollectorStage = $Matches[1] + '_' + $Matches[2]
		}
	}
	return $code
}

try {
	$stage = 'build'
	$script:binary = Join-Path $testRoot 'gh-reviewproof.exe'
	$env:GOCACHE = Join-Path $source '.tmp-go-build'
	$env:GOPATH = Join-Path $source '.tmp-go-path'
	$env:GOPROXY = 'off'
	Push-Location $source
	try {
		& go build -o $script:binary .
		if ($LASTEXITCODE -ne 0) { throw 'offline_binary_build_failed' }
	} finally {
		Pop-Location
	}

	$versionDirectory = Join-Path $testRoot 'version-capture'
	$stage = 'version_capture'
	$versionCode = Invoke-Collector -Arguments ([string[]]@('--version')) -Directory $versionDirectory
	$versionManifest = Get-Content -LiteralPath (Join-Path $versionDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$versionOutput = [System.IO.File]::ReadAllText((Join-Path $versionDirectory 'stdout.bin'))
	$versionErrors = [System.IO.File]::ReadAllText((Join-Path $versionDirectory 'stderr.txt'))
	if ($versionCode -ne 0 -or $versionManifest.process_status -ne 'completed' -or
		$versionManifest.collection_status -ne 'complete' -or $versionManifest.process_exit_code -ne 0 -or
		-not $versionManifest.source_sha -or $versionManifest.executable_sha256 -notmatch '^[0-9a-f]{64}$' -or
		$versionOutput -notmatch '^gh-reviewproof .+ \(development\)\r?\n$' -or $versionErrors -ne '') {
		throw ('offline_version_capture_failed_' + $script:lastCollectorStage)
	}
	$manifestText = Get-Content -LiteralPath (Join-Path $versionDirectory 'manifest.json') -Raw
	if ($manifestText.Contains($source) -or $manifestText.Contains($script:binary)) { throw 'manifest_contains_local_path' }

	$processFailureDirectory = Join-Path $testRoot 'process-failure-capture'
	$stage = 'process_failure'
	$syntheticSource = Join-Path $testRoot 'synthetic-exit.go'
	$syntheticBinary = Join-Path $testRoot 'synthetic-exit.exe'
	$syntheticProgram = @'
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stdout, "synthetic stdout")
	fmt.Fprintln(os.Stderr, "credential-canary")
	os.Exit(7)
}
'@
	[System.IO.File]::WriteAllText($syntheticSource, $syntheticProgram, [System.Text.UTF8Encoding]::new($false))
	Push-Location $testRoot
	try {
		& go build -o $syntheticBinary $syntheticSource
		if ($LASTEXITCODE -ne 0) { throw 'offline_synthetic_binary_build_failed' }
	} finally {
		Pop-Location
	}
	$verifySyntheticOut = Join-Path $testRoot 'synthetic-verify-out'
	$verifySyntheticErr = Join-Path $testRoot 'synthetic-verify-err'
	$previousErrorPreference = $ErrorActionPreference
	$ErrorActionPreference = 'Continue'
	& $syntheticBinary 1> $verifySyntheticOut 2> $verifySyntheticErr
	$syntheticExit = [int]$LASTEXITCODE
	$ErrorActionPreference = $previousErrorPreference
	$processFailureCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $processFailureDirectory -Executable $syntheticBinary
	$processFailureManifest = Get-Content -LiteralPath (Join-Path $processFailureDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$processFailureStderr = [System.IO.File]::ReadAllText((Join-Path $processFailureDirectory 'stderr.txt'))
	$processFailureStdout = [System.IO.File]::ReadAllText((Join-Path $processFailureDirectory 'stdout.bin'))
	$syntheticHash = (Get-FileHash -LiteralPath $syntheticBinary -Algorithm SHA256).Hash.ToLowerInvariant()
	if ($processFailureCode -ne 0 -or $processFailureManifest.process_status -ne 'completed' -or
		$processFailureManifest.process_exit_code -ne 7 -or $processFailureManifest.collection_status -ne 'complete' -or
		$processFailureManifest.sanitized_stderr_lines_omitted -ne 1 -or $processFailureStderr -ne '' -or
		[System.IO.File]::ReadAllText((Join-Path $processFailureDirectory 'stdout.bin')) -ne "synthetic stdout`n") {
		throw ('offline_process_failure_classification_failed_' + $syntheticExit + '_' + $processFailureCode + '_' +
			$processFailureManifest.process_status + '_' + $processFailureManifest.process_exit_code + '_' +
			$processFailureManifest.collection_status + '_hash_' + ($processFailureManifest.executable_sha256 -eq $syntheticHash) +
			'_stdout_' + ($processFailureStdout -eq "synthetic stdout`n") + '_stderr_' + ($processFailureStderr.Length -eq 0))
	}

	$boundedDirectory = Join-Path $testRoot 'bounded-capture'
	$stage = 'bounded_capture'
	$boundedCode = Invoke-Collector -Arguments ([string[]]@('--help')) -Directory $boundedDirectory -MaximumStdout 1
	$boundedManifest = Get-Content -LiteralPath (Join-Path $boundedDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$boundedOutput = [System.IO.FileInfo]::new((Join-Path $boundedDirectory 'stdout.bin'))
	if ($boundedManifest.collection_status -ne 'output_limit' -or $boundedOutput.Length -ne 1 -or $boundedCode -ne 2) {
		throw 'offline_output_bound_failed'
	}

	$recoveryDirectory = Join-Path $testRoot 'interrupted-capture'
	$stage = 'recovery'
	[void][System.IO.Directory]::CreateDirectory($recoveryDirectory)
	$recoveryManifest = [ordered]@{
		evidence_version = 1; source_sha = $versionManifest.source_sha
		executable_sha256 = $versionManifest.executable_sha256; executable_file_version = 'synthetic'
		process_status = 'launching'; process_id = $null; process_started_at_utc = $null
		process_completed_at_utc = $null; process_exit_code = $null; collection_status = 'capturing'
		collection_started_at_utc = [DateTimeOffset]::UtcNow.ToString('o'); collection_completed_at_utc = $null
		maximum_stdout_bytes = 32; maximum_stderr_bytes = 64
		stdout_partial_file = 'stdout.partial'; stdout_file = 'stdout.bin'
		stderr_raw_partial_file = 'stderr.raw.partial'; stderr_file = 'stderr.txt'
		stdout_bytes = 0; stderr_bytes = 0; sanitized_stderr_lines_omitted = 0
	}
	$manifestJson = ConvertTo-Json -InputObject $recoveryManifest -Depth 4
[System.IO.File]::WriteAllText((Join-Path $recoveryDirectory 'manifest.json'), $manifestJson, [System.Text.UTF8Encoding]::new($false))
	[System.IO.File]::WriteAllBytes((Join-Path $recoveryDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes('synthetic partial stdout'))
	[System.IO.File]::WriteAllText((Join-Path $recoveryDirectory 'stderr.raw.partial'), "credential-canary`n", [System.Text.UTF8Encoding]::new($false))
	$recoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $recoveryDirectory -Recover
	$recovered = Get-Content -LiteralPath (Join-Path $recoveryDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$recoveredError = [System.IO.File]::ReadAllText((Join-Path $recoveryDirectory 'stderr.txt'))
	if ($recoveryCode -ne 1 -or $recovered.process_status -ne 'unknown' -or
		$recovered.collection_status -ne 'interrupted' -or $recovered.process_exit_code -ne $null -or
		$recoveredError -ne '' -or $recovered.sanitized_stderr_lines_omitted -ne 1 -or
		[System.IO.File]::Exists((Join-Path $recoveryDirectory 'stderr.raw.partial'))) {
		throw 'offline_interruption_recovery_failed'
	}

	[Console]::Out.WriteLine('offline evidence collection checks passed')
} catch {
	$failure = [string]$_.Exception.Message
	foreach ($name in @('source', 'testRoot', 'collector', 'binary')) {
		$value = Get-Variable -Name $name -Scope Script -ValueOnly -ErrorAction SilentlyContinue
		if ($value) { $failure = $failure.Replace([string]$value, '<local>') }
	}
	if ($failure.Length -gt 180) { $failure = $failure.Substring(0, 180) }
	$safeDetail = $failure -replace '[\r\n\t]+', ' '
	$errorId = [string]$_.FullyQualifiedErrorId
	if ($failure -notmatch '^(offline_[a-z0-9_]+|manifest_contains_local_path|evidence_directory_already_exists|source_sha_unavailable)$') {
		if ($errorId -notmatch '^[A-Za-z0-9_]+$') { $errorId = 'unknown_error' }
		$failure = 'offline_test_failure_' + $errorId + '_collector_' + $script:lastCollectorStage + '_exit_' + $script:lastCollectorExit
	}
	[Console]::Error.WriteLine('offline evidence collection checks failed at ' + $stage + ': ' + $failure + ' (' + $safeDetail + ')')
	exit 1
} finally {
	$resolvedTestRoot = [System.IO.Path]::GetFullPath($testRoot)
	$tempPrefix = $tempRoot.TrimEnd('\') + '\'
	if (-not $resolvedTestRoot.StartsWith($tempPrefix, [StringComparison]::OrdinalIgnoreCase)) {
		[Console]::Error.WriteLine('offline test cleanup was skipped because its temporary path was outside the expected root')
		exit 1
	}
	Remove-Item -LiteralPath $resolvedTestRoot -Recurse -Force
}
