[CmdletBinding()]
param([string]$SourceRoot, [switch]$WatchdogChild)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
Import-Module Microsoft.PowerShell.Utility

if ([string]::IsNullOrWhiteSpace($SourceRoot)) { $SourceRoot = Join-Path $PSScriptRoot '..\..' }
$source = (Resolve-Path -LiteralPath $SourceRoot).Path
$tempRoot = [System.IO.Path]::GetFullPath($env:TEMP)

function ConvertTo-WindowsProcessArgument([string]$Argument) {
	if ($Argument.Length -gt 0 -and $Argument -notmatch '[\s"]') { return $Argument }
	$builder = [System.Text.StringBuilder]::new()
	[void]$builder.Append([char]34)
	$backslashes = 0
	foreach ($character in $Argument.ToCharArray()) {
		if ($character -eq [char]92) { $backslashes++; continue }
		if ($character -eq [char]34) {
			[void]$builder.Append([char]92, (2 * $backslashes + 1))
			[void]$builder.Append([char]34)
			$backslashes = 0
			continue
		}
		if ($backslashes -gt 0) { [void]$builder.Append([char]92, $backslashes) }
		[void]$builder.Append($character)
		$backslashes = 0
	}
	if ($backslashes -gt 0) { [void]$builder.Append([char]92, (2 * $backslashes)) }
	[void]$builder.Append([char]34)
	return $builder.ToString()
}

if (-not $WatchdogChild) {
	$watchdogTimeoutMilliseconds = 600000
	$watchdogRoot = Join-Path $tempRoot ('reviewproof-evidence-watchdog-' + [Guid]::NewGuid().ToString('N'))
	[void][System.IO.Directory]::CreateDirectory($watchdogRoot)
	$watchdogOutput = $null
	$watchdogError = $null
	$watchdogRunner = $null
	try {
		$shellName = if ($PSVersionTable.PSEdition -eq 'Core') { 'pwsh.exe' } else { 'powershell.exe' }
		$shellPath = Join-Path $PSHOME $shellName
		$start = [System.Diagnostics.ProcessStartInfo]::new($shellPath)
		$start.Arguments = (@('-NoProfile','-ExecutionPolicy','Bypass','-File',$PSCommandPath,'-WatchdogChild','-SourceRoot',$source) |
			ForEach-Object { ConvertTo-WindowsProcessArgument ([string]$_) }) -join ' '
		$start.WorkingDirectory = $source
		$start.UseShellExecute = $false
		$start.CreateNoWindow = $true
		$start.RedirectStandardOutput = $true
		$start.RedirectStandardError = $true
		$watchdogRunner = [System.Diagnostics.Process]::Start($start)
		$watchdogOutput = $watchdogRunner.StandardOutput.ReadToEndAsync()
		$watchdogError = $watchdogRunner.StandardError.ReadToEndAsync()
		if (-not $watchdogRunner.WaitForExit($watchdogTimeoutMilliseconds)) {
			$killTree = [System.Diagnostics.Process].GetMethod('Kill', [type[]]@([bool]))
			if ($null -ne $killTree) { [void]$killTree.Invoke($watchdogRunner, [object[]]@($true)) }
			else { $watchdogRunner.Kill() }
			[void]$watchdogRunner.WaitForExit(5000)
			[Console]::Error.WriteLine('offline evidence test outer watchdog expired after 600000 ms')
			exit 1
		}
		[void][System.Threading.Tasks.Task]::WaitAll([System.Threading.Tasks.Task[]]@($watchdogOutput,$watchdogError), 5000)
		if ($watchdogOutput.IsCompleted) { [Console]::Out.Write($watchdogOutput.GetAwaiter().GetResult()) }
		if ($watchdogError.IsCompleted) { [Console]::Error.Write($watchdogError.GetAwaiter().GetResult()) }
		exit $watchdogRunner.ExitCode
	} finally {
		if ($null -ne $watchdogRunner) { $watchdogRunner.Dispose() }
		$resolvedWatchdogRoot = [System.IO.Path]::GetFullPath($watchdogRoot)
		$tempPrefix = [System.IO.Path]::GetFullPath($tempRoot).TrimEnd('\') + '\'
		if (-not $resolvedWatchdogRoot.StartsWith($tempPrefix, [StringComparison]::OrdinalIgnoreCase)) {
			[Console]::Error.WriteLine('offline test watchdog cleanup was skipped outside the temporary root')
			exit 1
		}
		if ([System.IO.Directory]::Exists($resolvedWatchdogRoot)) { Remove-Item -LiteralPath $resolvedWatchdogRoot -Recurse -Force }
	}
}

$collector = Join-Path $PSScriptRoot 'collect-inspection-evidence.ps1'
$testRoot = Join-Path $tempRoot ('reviewproof-evidence-offline-' + [Guid]::NewGuid().ToString('N'))
$testGoCache = Join-Path $source '.tmp-go-build-r3'
$testGoPath = Join-Path $source ('.tmp-go-path-r3-' + [Guid]::NewGuid().ToString('N'))
$previousGoCache = $env:GOCACHE
$previousGoPath = $env:GOPATH
$previousGoProxy = $env:GOPROXY
[string]$stage = 'setup'
$script:lastCollectorStage = 'none'
$script:lastCollectorExit = -1
$script:lastCollectorElapsedMilliseconds = 0
[void][System.IO.Directory]::CreateDirectory($testRoot)

function Invoke-Collector([string[]]$Arguments, [string]$Directory, [long]$MaximumStdout = 8388608,
	[switch]$Recover, [string]$Executable = $script:binary, [long]$MaximumStderr = 32768, [int]$RecoveryWait = 5000,
	[int]$CaptureTimeout = 90000, [int]$TerminationGrace = 5000, [int]$PostExitDrain = 5000) {
	$runnerStdout = Join-Path $testRoot ([Guid]::NewGuid().ToString('N') + '.runner-out')
	$runnerStderr = Join-Path $testRoot ([Guid]::NewGuid().ToString('N') + '.runner-err')
	$childArguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $collector,
		'-ExecutablePath', $Executable, '-SourceRoot', $source, '-MaximumStdoutBytes', [string]$MaximumStdout,
		'-MaximumStderrBytes', [string]$MaximumStderr, '-RecoveryWaitMilliseconds', [string]$RecoveryWait,
		'-CaptureTimeoutMilliseconds', [string]$CaptureTimeout, '-TerminationGraceMilliseconds', [string]$TerminationGrace,
		'-PostExitDrainMilliseconds', [string]$PostExitDrain)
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
	$timer = [System.Diagnostics.Stopwatch]::StartNew()
	& powershell.exe @childArguments 1> $runnerStdout 2> $runnerStderr
	$code = [int]$LASTEXITCODE
	$timer.Stop()
	$script:lastCollectorElapsedMilliseconds = $timer.ElapsedMilliseconds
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

function Set-OfflineStage([string]$Name) {
	$script:stage = $Name
	[Console]::Out.WriteLine('offline evidence check: ' + $Name)
	[Console]::Out.Flush()
}

function Test-EvidenceLockAvailable([string]$Directory) {
	$lockPath = Join-Path $Directory '.evidence.lock'
	try {
		$lock = [System.IO.File]::Open($lockPath, [System.IO.FileMode]::OpenOrCreate, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
		$lock.Dispose()
		return $true
	} catch { return $false }
}

function Stop-SyntheticProcess([int]$ProcessId, [string]$ExpectedExecutable) {
	if ($ProcessId -le 0) { return $true }
	$process = $null
	try { $process = [System.Diagnostics.Process]::GetProcessById($ProcessId) }
	catch [System.ArgumentException] { return $true }
	try {
		try { $actualExecutable = [System.IO.Path]::GetFullPath($process.MainModule.FileName) }
		catch { throw 'offline_synthetic_process_identity_unavailable' }
		if (-not [string]::Equals($actualExecutable, [System.IO.Path]::GetFullPath($ExpectedExecutable), [StringComparison]::OrdinalIgnoreCase)) {
			throw 'offline_synthetic_process_identity_mismatch'
		}
		if (-not $process.HasExited) {
			$process.Kill()
			if (-not $process.WaitForExit(3000)) { throw 'offline_synthetic_process_cleanup_timeout' }
		}
		return $true
	} finally { $process.Dispose() }
}

function Assert-IncompleteWindowsCaptureRejected([string]$Directory, [string]$ExpectedFailure = 'any') {
	$manifestPath = Join-Path $Directory 'manifest.json'
	$pythonScriptPath = Join-Path $testRoot 'check-incomplete-windows-capture.py'
	$pythonCode = @'
import json, pathlib, sys
sys.path.insert(0, sys.argv[1])
import benchmark_analysis
manifest_path = pathlib.Path(sys.argv[2])
manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
build = {"source_sha": manifest["source_sha"], "executable_sha256": manifest["executable_sha256"]}
run = {"collector_exit_code": 1, "manifest_sha256": None, "stdout_sha256": None, "stderr_sha256": None}
valid, process_exit, stdout, failure = benchmark_analysis._validate_windows_capture(manifest, pathlib.Path(sys.argv[3]), run, build)
expected_failure = sys.argv[4]
if valid or stdout is not None or not isinstance(failure, str) or (expected_failure != "any" and failure != expected_failure):
    raise SystemExit("incomplete_windows_capture_failure_unexpected_" + str(failure))
print("incomplete Windows V2 capture rejected; failure=" + failure)
'@
	[System.IO.File]::WriteAllText($pythonScriptPath, $pythonCode, [System.Text.UTF8Encoding]::new($false))
	& python.exe -B $pythonScriptPath (Join-Path $source 'validation') $manifestPath $Directory $ExpectedFailure
	if ($LASTEXITCODE -ne 0) { throw 'offline_incomplete_windows_capture_accepted' }
}

function Assert-CompleteWindowsCaptureAdmitted([string]$Directory, [int]$CollectorExit = 0) {
	$pythonScriptPath = Join-Path $testRoot 'check-complete-windows-capture.py'
	$pythonCode = @'
import hashlib, json, pathlib, sys
sys.path.insert(0, sys.argv[1])
import benchmark_analysis
directory = pathlib.Path(sys.argv[2])
manifest_bytes = (directory / "manifest.json").read_bytes()
manifest = json.loads(manifest_bytes)
build = {"source_sha": manifest["source_sha"], "executable_sha256": manifest["executable_sha256"]}
run = {"collector_exit_code": int(sys.argv[3]), "manifest_sha256": hashlib.sha256(manifest_bytes).hexdigest(),
       "stdout_sha256": manifest["stdout_sha256"], "stderr_sha256": manifest["stderr_sha256"]}
valid, process_exit, stdout, failure = benchmark_analysis._validate_windows_capture(manifest, directory, run, build)
if not valid or stdout is None:
    raise SystemExit("complete_windows_capture_not_admitted_" + str(failure))
print("complete Windows V2 capture accepted; process_exit=%s stdout_bytes=%s" % (process_exit, len(stdout)))
'@
	[System.IO.File]::WriteAllText($pythonScriptPath, $pythonCode, [System.Text.UTF8Encoding]::new($false))
	& python.exe -B $pythonScriptPath (Join-Path $source 'validation') $Directory $CollectorExit
	if ($LASTEXITCODE -ne 0) { throw 'offline_complete_windows_capture_rejected' }
}

function New-V2Manifest([string]$SourceSHA, [string]$ExecutableHash, [string]$ProcessStatus = 'unknown',
	[string]$CollectionStatus = 'interrupted') {
	return [ordered]@{
		evidence_version = 2; source_sha = $SourceSHA; executable_sha256 = $ExecutableHash; executable_file_version = 'synthetic'
		process_status = $ProcessStatus; process_id = $null; process_started_at_utc = $null
		process_completed_at_utc = $null; process_exit_code = $null; collection_status = $CollectionStatus
		collection_started_at_utc = [DateTimeOffset]::UtcNow.ToString('o'); collection_completed_at_utc = $null
		maximum_stdout_bytes = 32; maximum_stderr_bytes = 64
		stdout_partial_file = 'stdout.partial'; stdout_file = 'stdout.bin'
		stderr_raw_partial_file = 'stderr.raw.partial'; stderr_file = 'stderr.txt'
		stdout_bytes = 0; stderr_bytes = 0; sanitized_stderr_lines_omitted = 0
		stdout_stream_complete = $false; stderr_stream_complete = $false; stdout_stream_bytes = 0; stderr_stream_bytes = 0
		stdout_limit_exceeded = ($CollectionStatus -eq 'output_limit'); stderr_limit_exceeded = $false
		output_limit_terminated = ($CollectionStatus -eq 'output_limit'); collector_lifecycle_failed = $false; stdout_finalized = $false
		stderr_sanitized = $false; stderr_raw_removed = $false; stdout_sha256 = $null; stderr_sha256 = $null
		finalization_stage = 'pending'
	}
}

function New-V1Manifest([string]$SourceSHA, [string]$ExecutableHash, [string]$ProcessStatus,
	[string]$CollectionStatus, [long]$StdoutLimit = 32, [long]$StderrLimit = 64) {
	return [ordered]@{
		evidence_version = 1; source_sha = $SourceSHA; executable_sha256 = $ExecutableHash; executable_file_version = 'legacy'
		process_status = $ProcessStatus; process_id = $null; process_started_at_utc = $null
		process_completed_at_utc = if ($ProcessStatus -eq 'completed') { [DateTimeOffset]::UtcNow.ToString('o') } else { $null }
		process_exit_code = if ($ProcessStatus -eq 'completed') { 0 } else { $null }
		collection_status = $CollectionStatus; collection_started_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
		collection_completed_at_utc = if ($CollectionStatus -eq 'complete') { [DateTimeOffset]::UtcNow.ToString('o') } else { $null }
		maximum_stdout_bytes = $StdoutLimit; maximum_stderr_bytes = $StderrLimit
		stdout_partial_file = 'stdout.partial'; stdout_file = 'stdout.bin'
		stderr_raw_partial_file = 'stderr.raw.partial'; stderr_file = 'stderr.txt'
		stdout_bytes = 0; stderr_bytes = 0; sanitized_stderr_lines_omitted = 0
	}
}

function Write-TestManifest([string]$Directory, [object]$Manifest, [string]$Name = 'manifest.json') {
	$json = ConvertTo-Json -InputObject $Manifest -Depth 6
	[System.IO.File]::WriteAllText((Join-Path $Directory $Name), $json, [System.Text.UTF8Encoding]::new($false))
}

try {
	Set-OfflineStage 'build'
	$script:binary = Join-Path $testRoot 'gh-reviewproof.exe'
	$env:GOCACHE = $testGoCache
	$env:GOPATH = $testGoPath
	$env:GOPROXY = 'off'
	Push-Location $source
	try {
		& go build -o $script:binary .
		if ($LASTEXITCODE -ne 0) { throw 'offline_binary_build_failed' }
	} finally {
		Pop-Location
	}

	$versionDirectory = Join-Path $testRoot 'version-capture'
	Set-OfflineStage 'version_capture'
	$versionCode = Invoke-Collector -Arguments ([string[]]@('--version')) -Directory $versionDirectory
	$versionManifest = Get-Content -LiteralPath (Join-Path $versionDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$versionOutput = [System.IO.File]::ReadAllText((Join-Path $versionDirectory 'stdout.bin'))
	$versionErrors = [System.IO.File]::ReadAllText((Join-Path $versionDirectory 'stderr.txt'))
	if ($versionCode -ne 0 -or $versionManifest.process_status -ne 'completed' -or
		$versionManifest.collection_status -ne 'complete' -or $versionManifest.process_exit_code -ne 0 -or
		$versionManifest.collector_lifecycle_failed -ne $false -or
		$versionManifest.evidence_version -ne 2 -or -not $versionManifest.stdout_stream_complete -or
		-not $versionManifest.stderr_stream_complete -or -not $versionManifest.stdout_finalized -or
		-not $versionManifest.stderr_sanitized -or -not $versionManifest.stderr_raw_removed -or
		-not $versionManifest.source_sha -or $versionManifest.executable_sha256 -notmatch '^[0-9a-f]{64}$' -or
		$versionOutput -notmatch '^gh-reviewproof .+ \(development\)\r?\n$' -or $versionErrors -ne '') {
		throw ('offline_version_capture_failed_' + $script:lastCollectorStage)
	}
	Assert-CompleteWindowsCaptureAdmitted $versionDirectory $versionCode
	$historicalV2Directory = Join-Path $testRoot 'historical-v2-markerless-complete'
	[void][System.IO.Directory]::CreateDirectory($historicalV2Directory)
	$historicalManifest = Get-Content -LiteralPath (Join-Path $versionDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$historicalManifest.PSObject.Properties.Remove('collector_lifecycle_failed')
	Write-TestManifest $historicalV2Directory $historicalManifest
	[System.IO.File]::Copy((Join-Path $versionDirectory 'stdout.bin'), (Join-Path $historicalV2Directory 'stdout.bin'))
	[System.IO.File]::Copy((Join-Path $versionDirectory 'stderr.txt'), (Join-Path $historicalV2Directory 'stderr.txt'))
	Assert-CompleteWindowsCaptureAdmitted $historicalV2Directory $versionCode
	if (-not [System.IO.File]::Exists((Join-Path $versionDirectory 'manifest.json.prev'))) { throw 'offline_atomic_manifest_backup_missing' }
	$manifestText = Get-Content -LiteralPath (Join-Path $versionDirectory 'manifest.json') -Raw
	if ($manifestText.Contains($source) -or $manifestText.Contains($script:binary)) { throw 'manifest_contains_local_path' }

	$processFailureDirectory = Join-Path $testRoot 'process-failure-capture'
	Set-OfflineStage 'process_failure'
	$syntheticSource = Join-Path $testRoot 'synthetic-exit.go'
	$syntheticBinary = Join-Path $testRoot 'synthetic-exit.exe'
	$overflowSource = Join-Path $testRoot 'synthetic-overflow.go'
	$overflowBinary = Join-Path $testRoot 'synthetic-overflow.exe'
	$syntheticProgram = @'
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stdout, "synthetic stdout")
	fmt.Fprintln(os.Stderr, "GitHub authentication is unavailable during repository lookup (HTTP 401, 0 retries)")
	fmt.Fprintln(os.Stderr, "GitHub denied permission for the request during pull request lookup (HTTP 403, 0 retries)")
	fmt.Fprintln(os.Stderr, "the requested GitHub resource was not found or is hidden during file content lookup")
	fmt.Fprintln(os.Stderr, "GitHub rate limit prevented the request during commit comparison (HTTP 429, 1 retries)")
	fmt.Fprintln(os.Stderr, "a transient GitHub transport failure prevented the request during Git commit lookup (HTTP 503, 2 retries)")
	fmt.Fprintln(os.Stderr, "a GitHub request failed a transport security check during Git blob lookup")
	fmt.Fprintln(os.Stderr, "inspection canceled")
	fmt.Fprintln(os.Stderr, "inspection deadline exceeded")
	fmt.Fprintln(os.Stderr, "GitHub authentication failed")
	fmt.Fprintln(os.Stderr, "public visibility could not be confirmed; no report produced")
	fmt.Fprintln(os.Stderr, "diagnostic stage=report_validation invariant=record_head_consistency_reason_missing record=overflow class=unknown reason=head_recheck_failed")
	fmt.Fprintln(os.Stderr, "diagnostic stage=report_validation invariant=record_head_consistency_reason_missing")
	fmt.Fprintln(os.Stderr, "diagnostic stage=report_validation invariant=record_head_consistency_reason_missing record=overflow class=unknown reason=head_recheck_failed trailing-diagnostic-canary")
	fmt.Fprintln(os.Stderr, "GitHub denied permission for the request during pull request lookup (HTTP 600, 0 retries) invalid-status-canary")
	fmt.Fprintln(os.Stderr, "GitHub denied permission for the request during pull request lookup (HTTP 403, 1234 retries) invalid-retry-canary")
	fmt.Fprintln(os.Stderr, "GitHub authentication is unavailable during repository lookup (HTTP 401) trailing-secret-canary")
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
	$overflowProgram = @'
package main

import (
	"os"
	"time"
)

func main() {
	for i := 0; i < 128; i++ {
		_, err := os.Stdout.Write([]byte("X"))
		if err != nil { return }
	}
	time.Sleep(2 * time.Second)
}
'@
	[System.IO.File]::WriteAllText($overflowSource, $overflowProgram, [System.Text.UTF8Encoding]::new($false))
	Push-Location $testRoot
	try {
		& go build -o $overflowBinary $overflowSource
		if ($LASTEXITCODE -ne 0) { throw 'offline_overflow_binary_build_failed' }
	} finally {
		Pop-Location
	}
	$lifecycleSource = Join-Path $testRoot 'synthetic-lifecycle.go'
	$lifecycleBinary = Join-Path $testRoot 'synthetic-lifecycle.exe'
	$lifecycleProgram = @'
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	mode := ""
	if len(os.Args) > 1 { mode = os.Args[1] }
	if mode == "hold" {
		fmt.Fprintln(os.Stdout, "synthetic descendant stdout")
		fmt.Fprintln(os.Stderr, "credential-canary")
		time.Sleep(8 * time.Second)
		return
	}
	if mode == "recover-later" {
		directory := os.Getenv("C22P_F01_LATE_RECOVERY_DIRECTORY")
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			_, firstRecovery := os.Stat(filepath.Join(directory, ".first-recovery.lock"))
			_, secondRecovery := os.Stat(filepath.Join(directory, ".evidence.lock"))
			if firstRecovery == nil && secondRecovery == nil {
				// Give recovery time to verify the PID and start waiting on the child.
				time.Sleep(4 * time.Second)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(6)
	}
	if mode == "hold-boundary" {
		time.Sleep(400 * time.Millisecond)
		return
	}
	if mode == "hang" {
		fmt.Fprintln(os.Stdout, "synthetic timeout stdout")
		fmt.Fprintln(os.Stderr, "inspection deadline exceeded")
		time.Sleep(8 * time.Second)
		return
	}
	if mode == "readonly-manifest" {
		manifest := os.Getenv("C22P_F01_EVIDENCE_DIRECTORY") + string(os.PathSeparator) + "manifest.json"
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(manifest); err == nil {
				if err := os.Chmod(manifest, 0400); err != nil { os.Exit(4) }
				fmt.Fprintln(os.Stdout, "synthetic exception trigger")
				fmt.Fprintln(os.Stderr, "inspection canceled")
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(5)
	}
	if mode == "descendant-stdout" || mode == "descendant-stderr" || mode == "boundary-stdout" {
		childMode := "hold"
		if mode == "boundary-stdout" { childMode = "hold-boundary" }
		child := exec.Command(os.Args[0], childMode)
		child.Stdin = nil
		if mode == "descendant-stdout" || mode == "boundary-stdout" { child.Stdout = os.Stdout } else { child.Stdout = io.Discard }
		if mode == "descendant-stderr" { child.Stderr = os.Stderr } else { child.Stderr = io.Discard }
		if err := child.Start(); err != nil { os.Exit(3) }
		if pidFile := os.Getenv("C22P_F01_DESCENDANT_PID_FILE"); pidFile != "" {
			if err := os.WriteFile(pidFile, []byte(fmt.Sprint(child.Process.Pid)), 0600); err != nil { os.Exit(3) }
		}
		fmt.Fprintln(os.Stdout, "synthetic parent stdout")
		fmt.Fprintln(os.Stderr, "inspection canceled")
		return
	}
	os.Exit(2)
}
'@
	[System.IO.File]::WriteAllText($lifecycleSource, $lifecycleProgram, [System.Text.UTF8Encoding]::new($false))
	Push-Location $testRoot
	try {
		& go build -o $lifecycleBinary $lifecycleSource
		if ($LASTEXITCODE -ne 0) { throw 'offline_lifecycle_binary_build_failed' }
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
	Set-OfflineStage 'lifecycle_failure_v2_ingestion_rejection'
	$lifecycleFailureDirectory = Join-Path $testRoot 'lifecycle-failure-v2-rejection'
	[void][System.IO.Directory]::CreateDirectory($lifecycleFailureDirectory)
	$lifecycleFailureManifest = New-V2Manifest $versionManifest.source_sha $syntheticHash 'completed' 'interrupted'
	$lifecycleFailureManifest.collector_lifecycle_failed = $true
	$lifecycleFailureNow = [DateTimeOffset]::UtcNow
	$lifecycleFailureManifest.collection_started_at_utc = $lifecycleFailureNow.AddSeconds(-2).ToString('o')
	$lifecycleFailureManifest.process_started_at_utc = $lifecycleFailureNow.AddSeconds(-1).ToString('o')
	$lifecycleFailureManifest.process_completed_at_utc = $lifecycleFailureNow.ToString('o')
	$lifecycleFailureManifest.process_exit_code = 0
	$lifecycleFailureManifest.stdout_stream_complete = $true
	$lifecycleFailureManifest.stderr_stream_complete = $true
	$lifecycleFailureStdout = [System.Text.Encoding]::UTF8.GetBytes('synthetic stdout')
	$lifecycleFailureStderr = "inspection canceled`ncredential-canary`n"
	$lifecycleFailureManifest.stdout_stream_bytes = $lifecycleFailureStdout.Length
	$lifecycleFailureManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($lifecycleFailureStderr)
	[System.IO.File]::WriteAllBytes((Join-Path $lifecycleFailureDirectory 'stdout.partial'), $lifecycleFailureStdout)
	[System.IO.File]::WriteAllText((Join-Path $lifecycleFailureDirectory 'stderr.raw.partial'), $lifecycleFailureStderr, [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $lifecycleFailureDirectory $lifecycleFailureManifest
	Assert-IncompleteWindowsCaptureRejected $lifecycleFailureDirectory 'collector_lifecycle_failed'
	$lifecycleFailureManifest.collector_lifecycle_failed = 'true'
	Write-TestManifest $lifecycleFailureDirectory $lifecycleFailureManifest
	Assert-IncompleteWindowsCaptureRejected $lifecycleFailureDirectory 'manifest_type_invalid'
	$lifecycleFailureManifest.collector_lifecycle_failed = $true
	Write-TestManifest $lifecycleFailureDirectory $lifecycleFailureManifest
	$lifecycleFailureRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $lifecycleFailureDirectory -Recover
	$lifecycleFailureRecovered = Get-Content -LiteralPath (Join-Path $lifecycleFailureDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$lifecycleFailureStderrFinal = [System.IO.File]::ReadAllText((Join-Path $lifecycleFailureDirectory 'stderr.txt'))
	if ($lifecycleFailureRecoveryCode -ne 1 -or $lifecycleFailureRecovered.collector_lifecycle_failed -ne $true -or
		$lifecycleFailureRecovered.process_status -ne 'completed' -or $lifecycleFailureRecovered.process_exit_code -ne 0 -or
		$lifecycleFailureRecovered.collection_status -ne 'interrupted' -or
		$lifecycleFailureRecovered.stdout_stream_complete -ne $true -or $lifecycleFailureRecovered.stderr_stream_complete -ne $true -or
		$lifecycleFailureRecovered.collection_completed_at_utc -ne $null -or
		-not $lifecycleFailureRecovered.stdout_finalized -or -not $lifecycleFailureRecovered.stderr_raw_removed -or
		$lifecycleFailureStderrFinal -ne "inspection canceled`n" -or $lifecycleFailureStderrFinal.Contains('credential-canary') -or
		[System.IO.File]::Exists((Join-Path $lifecycleFailureDirectory 'stderr.raw.partial'))) {
		throw 'offline_lifecycle_failure_promoted_during_recovery'
	}
	Assert-IncompleteWindowsCaptureRejected $lifecycleFailureDirectory 'collector_lifecycle_failed'
	$lifecycleFailureRepeatedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $lifecycleFailureDirectory -Recover
	$lifecycleFailureRepeated = Get-Content -LiteralPath (Join-Path $lifecycleFailureDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($lifecycleFailureRepeatedCode -ne 1 -or $lifecycleFailureRepeated.collector_lifecycle_failed -ne $true -or
		$lifecycleFailureRepeated.process_status -ne 'completed' -or $lifecycleFailureRepeated.process_exit_code -ne 0 -or
		$lifecycleFailureRepeated.collection_status -ne 'interrupted' -or
		$lifecycleFailureRepeated.collection_completed_at_utc -ne $null) {
		throw 'offline_repeated_lifecycle_failure_recovery_promoted_capture'
	}
	Assert-IncompleteWindowsCaptureRejected $lifecycleFailureDirectory 'collector_lifecycle_failed'

	Set-OfflineStage 'drain_deadline_failure_after_complete_streams'
	$drainFailureDirectory = Join-Path $testRoot 'drain-deadline-complete-streams'
	[void][System.IO.Directory]::CreateDirectory($drainFailureDirectory)
	$drainFailureNow = [DateTimeOffset]::UtcNow
	$drainFailureManifest = New-V2Manifest $versionManifest.source_sha $syntheticHash 'completed' 'interrupted'
	$drainFailureManifest.collector_lifecycle_failed = $true
	$drainFailureManifest.collection_started_at_utc = $drainFailureNow.AddSeconds(-2).ToString('o')
	$drainFailureManifest.process_started_at_utc = $drainFailureNow.AddSeconds(-1).ToString('o')
	$drainFailureManifest.process_completed_at_utc = $drainFailureNow.ToString('o')
	$drainFailureManifest.process_exit_code = 0
	$drainFailureManifest.stdout_stream_complete = $true
	$drainFailureManifest.stderr_stream_complete = $true
	$drainFailureFinalStdout = [System.Text.Encoding]::UTF8.GetBytes('drain boundary stdout')
	$drainFailureFinalStderr = "inspection canceled`n"
	[System.IO.File]::WriteAllBytes((Join-Path $drainFailureDirectory 'stdout.bin'), $drainFailureFinalStdout)
	[System.IO.File]::WriteAllText((Join-Path $drainFailureDirectory 'stderr.txt'), $drainFailureFinalStderr, [System.Text.UTF8Encoding]::new($false))
	$drainFailureManifest.stdout_stream_bytes = $drainFailureFinalStdout.Length
	$drainFailureManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($drainFailureFinalStderr)
	$drainFailureManifest.stdout_bytes = $drainFailureFinalStdout.Length
	$drainFailureManifest.stderr_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($drainFailureFinalStderr)
	$drainFailureManifest.stdout_sha256 = (Get-FileHash -LiteralPath (Join-Path $drainFailureDirectory 'stdout.bin') -Algorithm SHA256).Hash.ToLowerInvariant()
	$drainFailureManifest.stderr_sha256 = (Get-FileHash -LiteralPath (Join-Path $drainFailureDirectory 'stderr.txt') -Algorithm SHA256).Hash.ToLowerInvariant()
	$drainFailureManifest.stdout_finalized = $true
	$drainFailureManifest.stderr_sanitized = $true
	$drainFailureManifest.stderr_raw_removed = $true
	$drainFailureManifest.finalization_stage = 'stderr_raw_removed'
	Write-TestManifest $drainFailureDirectory $drainFailureManifest
	Assert-IncompleteWindowsCaptureRejected $drainFailureDirectory 'collector_lifecycle_failed'
	$drainFailureRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $drainFailureDirectory -Recover
	$drainFailureRecovered = Get-Content -LiteralPath (Join-Path $drainFailureDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($drainFailureRecoveryCode -ne 1 -or $drainFailureRecovered.collector_lifecycle_failed -ne $true -or
		$drainFailureRecovered.collection_status -ne 'interrupted' -or $drainFailureRecovered.process_status -ne 'completed' -or
		$drainFailureRecovered.process_exit_code -ne 0 -or $drainFailureRecovered.stdout_stream_complete -ne $true -or
		$drainFailureRecovered.stderr_stream_complete -ne $true -or $drainFailureRecovered.collection_completed_at_utc -ne $null) {
		throw 'offline_drain_deadline_failure_promoted_after_finalization'
	}
	Assert-IncompleteWindowsCaptureRejected $drainFailureDirectory 'collector_lifecycle_failed'

	Set-OfflineStage 'stream_completion_after_drain_deadline'
	$boundaryDirectory = Join-Path $testRoot 'stream-completes-after-drain-deadline'
	$boundaryPidFile = Join-Path $testRoot 'stream-completes-after-drain-deadline.pid'
	$previousBoundaryPidFile = $env:C22P_F01_DESCENDANT_PID_FILE
	$boundaryPid = 0
	try {
		$env:C22P_F01_DESCENDANT_PID_FILE = $boundaryPidFile
		$boundaryCode = Invoke-Collector -Arguments ([string[]]@('boundary-stdout')) -Directory $boundaryDirectory `
			-Executable $lifecycleBinary -CaptureTimeout 5000 -TerminationGrace 500 -PostExitDrain 300
		$boundaryManifest = Get-Content -LiteralPath (Join-Path $boundaryDirectory 'manifest.json') -Raw | ConvertFrom-Json
		if (-not [System.IO.File]::Exists($boundaryPidFile)) { throw 'offline_drain_boundary_descendant_pid_missing' }
		$boundaryPid = [int]([System.IO.File]::ReadAllText($boundaryPidFile))
		if ($boundaryCode -ne 1 -or $boundaryManifest.collector_lifecycle_failed -ne $true -or
			$boundaryManifest.process_status -ne 'completed' -or $boundaryManifest.process_exit_code -ne 0 -or
			$boundaryManifest.collection_status -ne 'interrupted' -or $null -ne $boundaryManifest.collection_completed_at_utc -or
			$boundaryManifest.stdout_stream_complete -ne $false -or $boundaryManifest.stderr_stream_complete -ne $true -or
			-not $boundaryManifest.stdout_finalized -or -not $boundaryManifest.stderr_sanitized -or
			-not $boundaryManifest.stderr_raw_removed -or -not (Test-EvidenceLockAvailable $boundaryDirectory)) {
			throw 'offline_stream_completion_after_drain_deadline_promoted'
		}
		Assert-IncompleteWindowsCaptureRejected $boundaryDirectory 'collector_lifecycle_failed'
	} finally {
		if ($boundaryPid -gt 0) { [void](Stop-SyntheticProcess $boundaryPid $lifecycleBinary) }
		if ($null -eq $previousBoundaryPidFile) { Remove-Item Env:C22P_F01_DESCENDANT_PID_FILE -ErrorAction SilentlyContinue }
		else { $env:C22P_F01_DESCENDANT_PID_FILE = $previousBoundaryPidFile }
	}

	Set-OfflineStage 'lifecycle_failure_process_exits_after_recovery_wait'
	$lateProcessDirectory = Join-Path $testRoot 'lifecycle-failure-late-process-exit'
	[void][System.IO.Directory]::CreateDirectory($lateProcessDirectory)
	$lateProcessStartInfo = [System.Diagnostics.ProcessStartInfo]::new($lifecycleBinary)
	$lateProcessStartInfo.Arguments = 'recover-later'
	$lateProcessStartInfo.EnvironmentVariables['C22P_F01_LATE_RECOVERY_DIRECTORY'] = $lateProcessDirectory
	$lateProcessStartInfo.UseShellExecute = $false
	$lateProcessStartInfo.CreateNoWindow = $true
	$lateProcess = [System.Diagnostics.Process]::new()
	$lateProcess.StartInfo = $lateProcessStartInfo
	$lateProcessId = 0
	try {
		$lateCollectionStart = [DateTimeOffset]::UtcNow
		if (-not $lateProcess.Start()) { throw 'offline_lifecycle_late_process_start_failed' }
		$lateProcessId = $lateProcess.Id
		$lateProcessStarted = [DateTimeOffset]::new($lateProcess.StartTime.ToUniversalTime())
		$lateProcessManifest = New-V2Manifest $versionManifest.source_sha $syntheticHash 'running' 'interrupted'
		$lateProcessManifest.collector_lifecycle_failed = $true
		$lateProcessManifest.process_id = $lateProcessId
		$lateProcessManifest.process_started_at_utc = $lateProcessStarted.ToString('o')
		$lateProcessManifest.collection_started_at_utc = $lateCollectionStart.ToString('o')
		Write-TestManifest $lateProcessDirectory $lateProcessManifest
		$lateStillRunningCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $lateProcessDirectory -Recover -RecoveryWait 100
		$lateStillRunningManifest = Get-Content -LiteralPath (Join-Path $lateProcessDirectory 'manifest.json') -Raw | ConvertFrom-Json
		if ($lateStillRunningCode -ne 1 -or $lateStillRunningManifest.collector_lifecycle_failed -ne $true -or
			$lateStillRunningManifest.process_status -ne 'running' -or $null -ne $lateStillRunningManifest.process_exit_code) {
			throw ('offline_lifecycle_failure_not_preserved_while_process_running_code_' + $lateStillRunningCode +
				'_marker_' + $lateStillRunningManifest.collector_lifecycle_failed +
				'_process_' + $lateStillRunningManifest.process_status +
				'_exit_' + $lateStillRunningManifest.process_exit_code)
		}
		# Let the fixture distinguish the second recovery lock from the first.
		[System.IO.File]::Move((Join-Path $lateProcessDirectory '.evidence.lock'),
			(Join-Path $lateProcessDirectory '.first-recovery.lock'))
		$lateProcessCompletedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $lateProcessDirectory -Recover -RecoveryWait 6000
		if (-not $lateProcess.WaitForExit(1000)) { throw 'offline_lifecycle_late_process_did_not_exit_during_recovery' }
		$lateProcess.Refresh()
		$lateProcessExitCode = [int]$lateProcess.ExitCode
		$lateProcessCompletedManifest = Get-Content -LiteralPath (Join-Path $lateProcessDirectory 'manifest.json') -Raw | ConvertFrom-Json
		if ($lateProcessCompletedCode -ne 1 -or $lateProcessExitCode -ne 0 -or
			$lateProcessCompletedManifest.collector_lifecycle_failed -ne $true -or
			$lateProcessCompletedManifest.process_status -ne 'completed' -or
			$lateProcessCompletedManifest.process_exit_code -ne $lateProcessExitCode -or
			$lateProcessCompletedManifest.collection_status -ne 'interrupted' -or
			$lateProcessCompletedManifest.collection_completed_at_utc -ne $null) {
			throw ('offline_lifecycle_failure_promoted_after_late_process_exit_code_' + $lateProcessCompletedCode +
				'_marker_' + $lateProcessCompletedManifest.collector_lifecycle_failed +
				'_process_' + $lateProcessCompletedManifest.process_status +
				'_exit_' + $lateProcessCompletedManifest.process_exit_code +
				'_collection_' + $lateProcessCompletedManifest.collection_status)
		}
		Assert-IncompleteWindowsCaptureRejected $lateProcessDirectory 'collector_lifecycle_failed'
	} finally {
		if ($lateProcessId -gt 0) { [void](Stop-SyntheticProcess $lateProcessId $lifecycleBinary) }
		$lateProcess.Dispose()
	}
	if ($processFailureCode -ne 0 -or $processFailureManifest.collector_lifecycle_failed -ne $false -or
		$processFailureManifest.process_status -ne 'completed' -or
		$processFailureManifest.process_exit_code -ne 7 -or $processFailureManifest.collection_status -ne 'complete' -or
		$processFailureManifest.sanitized_stderr_lines_omitted -ne 6 -or
		$processFailureStderr -notmatch 'GitHub authentication is unavailable during repository lookup \(HTTP 401, 0 retries\)' -or
		$processFailureStderr -notmatch 'GitHub denied permission for the request during pull request lookup \(HTTP 403, 0 retries\)' -or
		$processFailureStderr -notmatch 'the requested GitHub resource was not found or is hidden during file content lookup' -or
		$processFailureStderr -notmatch 'GitHub rate limit prevented the request during commit comparison \(HTTP 429, 1 retries\)' -or
		$processFailureStderr -notmatch 'a transient GitHub transport failure prevented the request during Git commit lookup \(HTTP 503, 2 retries\)' -or
		$processFailureStderr -notmatch 'a GitHub request failed a transport security check during Git blob lookup' -or
		$processFailureStderr -notmatch 'inspection canceled' -or $processFailureStderr -notmatch 'inspection deadline exceeded' -or
		$processFailureStderr -notmatch 'GitHub authentication failed' -or
		$processFailureStderr -notmatch 'public visibility could not be confirmed; no report produced' -or
		$processFailureStderr -notmatch 'record=overflow class=unknown reason=head_recheck_failed' -or
		$processFailureStderr.Contains('credential-canary') -or $processFailureStderr.Contains('trailing-secret-canary') -or
		$processFailureStderr.Contains('trailing-diagnostic-canary') -or $processFailureStderr.Contains('invalid-status-canary') -or
		$processFailureStderr.Contains('invalid-retry-canary') -or
		[System.IO.File]::ReadAllText((Join-Path $processFailureDirectory 'stdout.bin')) -ne "synthetic stdout`n") {
		throw ('offline_process_failure_classification_failed_' + $syntheticExit + '_' + $processFailureCode + '_' +
			$processFailureManifest.process_status + '_' + $processFailureManifest.process_exit_code + '_' +
			$processFailureManifest.collection_status + '_hash_' + ($processFailureManifest.executable_sha256 -eq $syntheticHash) +
			'_stdout_' + ($processFailureStdout -eq "synthetic stdout`n") + '_stderr_' + ($processFailureStderr.Length -eq 0))
	}

	$boundedDirectory = Join-Path $testRoot 'bounded-capture'
	Set-OfflineStage 'output_limit_termination'
	$boundedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $boundedDirectory -MaximumStdout 1 -Executable $overflowBinary `
		-CaptureTimeout 5000 -TerminationGrace 1000 -PostExitDrain 500
	$boundedManifest = Get-Content -LiteralPath (Join-Path $boundedDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$boundedOutput = [System.IO.FileInfo]::new((Join-Path $boundedDirectory 'stdout.bin'))
	if ($boundedManifest.collection_status -ne 'output_limit' -or $boundedManifest.collector_lifecycle_failed -ne $false -or
		$boundedOutput.Length -ne 1 -or $boundedCode -ne 2 -or
		$script:lastCollectorElapsedMilliseconds -gt 7500) {
		throw 'offline_output_bound_failed'
	}
	if (-not $boundedManifest.stdout_limit_exceeded -or
		$boundedManifest.process_status -cne 'terminated_by_output_limit' -or
		-not [System.IO.File]::Exists((Join-Path $boundedDirectory 'stderr.txt')) -or
		[System.IO.File]::Exists((Join-Path $boundedDirectory 'stderr.raw.partial')) -or
		-not (Test-EvidenceLockAvailable $boundedDirectory)) {
		throw 'offline_output_limit_termination_not_observed'
	}

	Set-OfflineStage 'capture_deadline_repeated'
	$timeoutDurations = [System.Collections.Generic.List[long]]::new()
	$timeoutExitCodes = [System.Collections.Generic.List[int]]::new()
	for ($repeat = 1; $repeat -le 3; $repeat++) {
		$timeoutDirectory = Join-Path $testRoot ('capture-deadline-' + $repeat)
		$timeoutCode = Invoke-Collector -Arguments ([string[]]@('hang')) -Directory $timeoutDirectory -Executable $lifecycleBinary `
			-CaptureTimeout 350 -TerminationGrace 500 -PostExitDrain 350
		$timeoutManifestPath = Join-Path $timeoutDirectory 'manifest.json'
		$timeoutManifest = Get-Content -LiteralPath $timeoutManifestPath -Raw | ConvertFrom-Json
		$timeoutStderr = [System.IO.File]::ReadAllText((Join-Path $timeoutDirectory 'stderr.txt'))
		$timeoutDurations.Add([long]$script:lastCollectorElapsedMilliseconds)
		$timeoutExitCodes.Add([int]$timeoutManifest.process_exit_code)
		if ($timeoutCode -ne 1 -or $timeoutManifest.process_status -ne 'terminated_by_collector_failure' -or
			$null -eq $timeoutManifest.process_exit_code -or $null -eq $timeoutManifest.process_completed_at_utc -or
			$timeoutManifest.collector_lifecycle_failed -ne $true -or
			$timeoutManifest.collection_status -ne 'interrupted' -or $null -ne $timeoutManifest.collection_completed_at_utc -or
			-not $timeoutManifest.stdout_stream_complete -or -not $timeoutManifest.stderr_stream_complete -or
			-not $timeoutManifest.stdout_finalized -or -not $timeoutManifest.stderr_sanitized -or
			-not $timeoutManifest.stderr_raw_removed -or $timeoutStderr -notmatch '^inspection deadline exceeded\r?\n$' -or
			$timeoutStderr.Contains('credential-canary') -or $script:lastCollectorElapsedMilliseconds -gt 6000 -or
			-not (Test-EvidenceLockAvailable $timeoutDirectory)) {
			throw ('offline_capture_deadline_state_invalid_repeat_' + $repeat)
		}
		Assert-IncompleteWindowsCaptureRejected $timeoutDirectory 'collector_lifecycle_failed'
		$timeoutRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $timeoutDirectory -Recover
		$timeoutRecovered = Get-Content -LiteralPath $timeoutManifestPath -Raw | ConvertFrom-Json
		if ($timeoutRecoveryCode -ne 1 -or $timeoutRecovered.collection_status -ne 'interrupted' -or
			$timeoutRecovered.process_status -ne 'terminated_by_collector_failure' -or
			$timeoutRecovered.collector_lifecycle_failed -ne $true -or
			$null -eq $timeoutRecovered.process_exit_code -or $null -ne $timeoutRecovered.collection_completed_at_utc) {
			throw ('offline_capture_deadline_recovery_completed_incomplete_repeat_' + $repeat)
		}
	}
	[Console]::Out.WriteLine('capture deadline elapsed_ms=' + [string]::Join(',', $timeoutDurations) +
		' observed_process_exit_codes=' + [string]::Join(',', $timeoutExitCodes))

	Set-OfflineStage 'inherited_pipe_handle_drain'
	$previousDescendantPidFile = $env:C22P_F01_DESCENDANT_PID_FILE
	try {
		foreach ($streamMode in @('descendant-stdout','descendant-stderr')) {
			$streamName = if ($streamMode -eq 'descendant-stdout') { 'stdout' } else { 'stderr' }
			$inheritedDirectory = Join-Path $testRoot ('inherited-' + $streamName)
			$descendantPidFile = Join-Path $testRoot ('inherited-' + $streamName + '.pid')
			$env:C22P_F01_DESCENDANT_PID_FILE = $descendantPidFile
			$descendantPid = 0
			$inheritedElapsedMilliseconds = 0
			$descendantCleanupObserved = $false
			try {
				$inheritedCode = Invoke-Collector -Arguments ([string[]]@($streamMode)) -Directory $inheritedDirectory `
					-Executable $lifecycleBinary -CaptureTimeout 5000 -TerminationGrace 500 -PostExitDrain 300
				$inheritedElapsedMilliseconds = [long]$script:lastCollectorElapsedMilliseconds
				$inheritedManifestPath = Join-Path $inheritedDirectory 'manifest.json'
				$inheritedManifest = Get-Content -LiteralPath $inheritedManifestPath -Raw | ConvertFrom-Json
				if (-not [System.IO.File]::Exists($descendantPidFile)) { throw 'offline_synthetic_descendant_pid_missing' }
				$descendantPid = [int]([System.IO.File]::ReadAllText($descendantPidFile))
				$descendant = [System.Diagnostics.Process]::GetProcessById($descendantPid)
				try {
					$descendantExecutable = [System.IO.Path]::GetFullPath($descendant.MainModule.FileName)
					$descendantStillRunning = -not $descendant.HasExited
				} finally { $descendant.Dispose() }
				$stdoutExpectedComplete = $streamMode -ne 'descendant-stdout'
				$stderrExpectedComplete = $streamMode -ne 'descendant-stderr'
				$inheritedStderr = [System.IO.File]::ReadAllText((Join-Path $inheritedDirectory 'stderr.txt'))
				if ($inheritedCode -ne 1 -or $inheritedManifest.collector_lifecycle_failed -ne $true -or
					$inheritedManifest.process_status -ne 'completed' -or
					$inheritedManifest.process_exit_code -ne 0 -or $inheritedManifest.collection_status -ne 'interrupted' -or
					$null -ne $inheritedManifest.collection_completed_at_utc -or
					$inheritedManifest.stdout_stream_complete -ne $stdoutExpectedComplete -or
					$inheritedManifest.stderr_stream_complete -ne $stderrExpectedComplete -or
					-not $inheritedManifest.stdout_finalized -or -not $inheritedManifest.stderr_sanitized -or
					-not $inheritedManifest.stderr_raw_removed -or $inheritedStderr.Contains('credential-canary') -or
					$inheritedStderr -notmatch 'inspection canceled' -or -not $descendantStillRunning -or
					$descendantExecutable -cne [System.IO.Path]::GetFullPath($lifecycleBinary) -or
					$inheritedElapsedMilliseconds -gt 5000 -or -not (Test-EvidenceLockAvailable $inheritedDirectory)) {
					throw ('offline_inherited_' + $streamName + '_drain_state_invalid')
				}
			Assert-IncompleteWindowsCaptureRejected $inheritedDirectory 'collector_lifecycle_failed'
			$recoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $inheritedDirectory -Recover
			$recoveredManifest = Get-Content -LiteralPath $inheritedManifestPath -Raw | ConvertFrom-Json
			if ($recoveryCode -ne 1 -or $recoveredManifest.collector_lifecycle_failed -ne $true -or
				$recoveredManifest.collection_status -ne 'interrupted' -or
				$recoveredManifest.stdout_stream_complete -ne $stdoutExpectedComplete -or
				$recoveredManifest.stderr_stream_complete -ne $stderrExpectedComplete -or
				$recoveredManifest.process_exit_code -ne 0) {
				throw ('offline_inherited_' + $streamName + '_recovery_marked_complete')
			}
			Assert-IncompleteWindowsCaptureRejected $inheritedDirectory 'collector_lifecycle_failed'
		} finally {
			if ($descendantPid -gt 0) { $descendantCleanupObserved = Stop-SyntheticProcess $descendantPid $lifecycleBinary }
		}
		[Console]::Out.WriteLine('inherited ' + $streamName + ' elapsed_ms=' + [string]$inheritedElapsedMilliseconds +
			' descendant_cleanup=' + [string]$descendantCleanupObserved)
	}
} finally {
	if ($null -eq $previousDescendantPidFile) { Remove-Item Env:C22P_F01_DESCENDANT_PID_FILE -ErrorAction SilentlyContinue }
	else { $env:C22P_F01_DESCENDANT_PID_FILE = $previousDescendantPidFile }
}

	Set-OfflineStage 'exception_cleanup_lock_and_recovery'
	$exceptionDirectory = Join-Path $testRoot 'exception-cleanup-capture'
	$previousEvidenceDirectory = $env:C22P_F01_EVIDENCE_DIRECTORY
	try {
		$env:C22P_F01_EVIDENCE_DIRECTORY = $exceptionDirectory
		$exceptionCode = Invoke-Collector -Arguments ([string[]]@('readonly-manifest')) -Directory $exceptionDirectory `
			-Executable $lifecycleBinary -CaptureTimeout 5000 -TerminationGrace 500 -PostExitDrain 500
	} finally {
		if ($null -eq $previousEvidenceDirectory) { Remove-Item Env:C22P_F01_EVIDENCE_DIRECTORY -ErrorAction SilentlyContinue }
		else { $env:C22P_F01_EVIDENCE_DIRECTORY = $previousEvidenceDirectory }
	}
	$exceptionManifestPath = Join-Path $exceptionDirectory 'manifest.json'
	if ($exceptionCode -ne 1 -or -not [System.IO.File]::Exists($exceptionManifestPath) -or
		-not (Test-EvidenceLockAvailable $exceptionDirectory) -or
		-not [System.IO.File]::Exists((Join-Path $exceptionDirectory 'stderr.raw.partial'))) {
		throw 'offline_exception_cleanup_did_not_preserve_untrusted_recovery_state'
	}
	foreach ($manifestCandidate in @($exceptionManifestPath, (Join-Path $exceptionDirectory 'manifest.json.prev'),
		(Join-Path $exceptionDirectory 'manifest.json.tmp'))) {
		if ([System.IO.File]::Exists($manifestCandidate)) {
			[System.IO.File]::SetAttributes($manifestCandidate, [System.IO.FileAttributes]::Normal)
		}
	}
	$exceptionRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $exceptionDirectory -Recover
	$exceptionRecovered = Get-Content -LiteralPath $exceptionManifestPath -Raw | ConvertFrom-Json
	if ($exceptionRecoveryCode -ne 1 -or $exceptionRecovered.process_status -ne 'unknown' -or
		$exceptionRecovered.collection_status -ne 'interrupted' -or $null -ne $exceptionRecovered.process_exit_code -or
		-not $exceptionRecovered.stderr_raw_removed -or
		[System.IO.File]::Exists((Join-Path $exceptionDirectory 'stderr.raw.partial')) -or
		-not (Test-EvidenceLockAvailable $exceptionDirectory)) {
		throw ('offline_exception_cleanup_recovery_failed_closed_code_' + $exceptionRecoveryCode +
			'_process_' + $exceptionRecovered.process_status +
			'_exit_' + $exceptionRecovered.process_exit_code +
			'_collection_' + $exceptionRecovered.collection_status +
			'_lifecycle_' + $exceptionRecovered.collector_lifecycle_failed +
			'_raw_removed_' + $exceptionRecovered.stderr_raw_removed)
	}

	$recoveryDirectory = Join-Path $testRoot 'interrupted-capture'
	Set-OfflineStage 'interrupted_capture_recovery'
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
		throw ('offline_interruption_recovery_failed_exit_' + $recoveryCode + '_process_' + $recovered.process_status +
			'_collection_' + $recovered.collection_status + '_exitcode_null_' + ($null -eq $recovered.process_exit_code) +
			'_stderr_empty_' + ($recoveredError -eq '') + '_omitted_' + $recovered.sanitized_stderr_lines_omitted +
			'_raw_exists_' + [System.IO.File]::Exists((Join-Path $recoveryDirectory 'stderr.raw.partial')))
	}

	$limitRecoveryDirectory = Join-Path $testRoot 'output-limit-recovery'
	[void][System.IO.Directory]::CreateDirectory($limitRecoveryDirectory)
	$limitRecoveryManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'terminated_by_output_limit' 'output_limit'
	$limitRecoveryManifest.process_exit_code = 1
	$limitRecoveryManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$limitRecoveryManifest.stdout_stream_bytes = 16
	Write-TestManifest $limitRecoveryDirectory $limitRecoveryManifest
	[System.IO.File]::WriteAllBytes((Join-Path $limitRecoveryDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes("limited output`n"))
	[System.IO.File]::WriteAllText((Join-Path $limitRecoveryDirectory 'stderr.raw.partial'), "inspection deadline exceeded`ncredential-canary`n", [System.Text.UTF8Encoding]::new($false))
	$limitRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $limitRecoveryDirectory -Recover
	$limitRecovered = Get-Content -LiteralPath (Join-Path $limitRecoveryDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$limitRecoveredError = [System.IO.File]::ReadAllText((Join-Path $limitRecoveryDirectory 'stderr.txt'))
	if ($limitRecoveryCode -ne 2 -or $limitRecovered.collection_status -ne 'output_limit' -or
		-not $limitRecovered.stdout_limit_exceeded -or -not $limitRecovered.output_limit_terminated -or
		[System.IO.File]::ReadAllText((Join-Path $limitRecoveryDirectory 'stdout.bin')) -ne "limited output`n" -or
		$limitRecoveredError -ne "inspection deadline exceeded`n" -or $limitRecoveredError.Contains('credential-canary') -or
		[System.IO.File]::Exists((Join-Path $limitRecoveryDirectory 'stderr.raw.partial'))) {
		throw 'offline_output_limit_recovery_failed'
	}

	$interruptedStreamsDirectory = Join-Path $testRoot 'completed-with-interrupted-streams'
	[void][System.IO.Directory]::CreateDirectory($interruptedStreamsDirectory)
	$interruptedStreamsManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'interrupted'
	$interruptedStreamsManifest.process_exit_code = 7
	$interruptedStreamsManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$interruptedStdout = [System.Text.Encoding]::UTF8.GetBytes('short stdout')
	$interruptedStderr = "inspection canceled`ncredential-canary`n"
	$interruptedStreamsManifest.stdout_stream_bytes = $interruptedStdout.Length
	$interruptedStreamsManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($interruptedStderr)
	[System.IO.File]::WriteAllBytes((Join-Path $interruptedStreamsDirectory 'stdout.partial'), $interruptedStdout)
	[System.IO.File]::WriteAllText((Join-Path $interruptedStreamsDirectory 'stderr.raw.partial'), $interruptedStderr, [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $interruptedStreamsDirectory $interruptedStreamsManifest
	$interruptedStreamsCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $interruptedStreamsDirectory -Recover
	$interruptedStreamsRecovered = Get-Content -LiteralPath (Join-Path $interruptedStreamsDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$interruptedStreamsError = [System.IO.File]::ReadAllText((Join-Path $interruptedStreamsDirectory 'stderr.txt'))
	if ($interruptedStreamsCode -ne 1 -or $interruptedStreamsRecovered.process_status -ne 'completed' -or
		$interruptedStreamsRecovered.process_exit_code -ne 7 -or $interruptedStreamsRecovered.collection_status -ne 'interrupted' -or
		$interruptedStreamsRecovered.stdout_stream_complete -or $interruptedStreamsRecovered.stderr_stream_complete -or
		[System.IO.File]::ReadAllText((Join-Path $interruptedStreamsDirectory 'stdout.bin')) -ne 'short stdout' -or
		$interruptedStreamsError -ne "inspection canceled`n" -or $interruptedStreamsError.Contains('credential-canary')) {
		throw 'offline_completed_process_with_interrupted_streams_was_not_kept_incomplete'
	}

	$mismatchedStreamsDirectory = Join-Path $testRoot 'completed-with-mismatched-stream-lengths'
	[void][System.IO.Directory]::CreateDirectory($mismatchedStreamsDirectory)
	$mismatchedStreamsManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'interrupted'
	$mismatchedStreamsManifest.process_exit_code = 7
	$mismatchedStreamsManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$mismatchedStreamsManifest.stdout_stream_complete = $true
	$mismatchedStreamsManifest.stderr_stream_complete = $true
	$mismatchedStdout = [System.Text.Encoding]::UTF8.GetBytes('captured stdout')
	$mismatchedStderr = "inspection deadline exceeded`n"
	$mismatchedStreamsManifest.stdout_stream_bytes = $mismatchedStdout.Length + 1
	$mismatchedStreamsManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($mismatchedStderr) + 1
	[System.IO.File]::WriteAllBytes((Join-Path $mismatchedStreamsDirectory 'stdout.partial'), $mismatchedStdout)
	[System.IO.File]::WriteAllText((Join-Path $mismatchedStreamsDirectory 'stderr.raw.partial'), $mismatchedStderr, [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $mismatchedStreamsDirectory $mismatchedStreamsManifest
	$mismatchedStreamsCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $mismatchedStreamsDirectory -Recover
	$mismatchedStreamsRecovered = Get-Content -LiteralPath (Join-Path $mismatchedStreamsDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$mismatchedStreamsError = [System.IO.File]::ReadAllText((Join-Path $mismatchedStreamsDirectory 'stderr.txt'))
	if ($mismatchedStreamsCode -ne 1 -or $mismatchedStreamsRecovered.collection_status -ne 'interrupted' -or
		$mismatchedStreamsRecovered.stdout_stream_complete -or $mismatchedStreamsRecovered.stderr_stream_complete -or
		[System.IO.File]::ReadAllText((Join-Path $mismatchedStreamsDirectory 'stdout.bin')) -ne 'captured stdout' -or
		$mismatchedStreamsError -ne $mismatchedStderr -or
		[System.IO.File]::Exists((Join-Path $mismatchedStreamsDirectory 'stderr.raw.partial'))) {
		throw 'offline_mismatched_stream_lengths_were_classified_complete'
	}

	$stdoutFinalizedDirectory = Join-Path $testRoot 'stdout-finalized-recovery'
	[void][System.IO.Directory]::CreateDirectory($stdoutFinalizedDirectory)
	$stdoutFinalizedManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'interrupted'
	$stdoutFinalizedManifest.Remove('collector_lifecycle_failed')
	$stdoutFinalizedManifest.process_exit_code = 7
	$stdoutFinalizedManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$stdoutFinalizedBytes = [System.Text.Encoding]::UTF8.GetBytes('committed stdout')
	[System.IO.File]::WriteAllBytes((Join-Path $stdoutFinalizedDirectory 'stdout.bin'), $stdoutFinalizedBytes)
	$stdoutFinalizedManifest.stdout_stream_complete = $true
	$stdoutFinalizedManifest.stdout_stream_bytes = $stdoutFinalizedBytes.Length
	$stdoutFinalizedManifest.stdout_bytes = $stdoutFinalizedBytes.Length
	$stdoutFinalizedManifest.stdout_sha256 = (Get-FileHash -LiteralPath (Join-Path $stdoutFinalizedDirectory 'stdout.bin') -Algorithm SHA256).Hash.ToLowerInvariant()
	$stdoutFinalizedManifest.stdout_finalized = $false
	$stdoutFinalizedManifest.stderr_stream_complete = $true
	$stdoutFinalizedRawStderr = "inspection canceled`ncredential-canary`n"
	$stdoutFinalizedManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($stdoutFinalizedRawStderr)
	Write-TestManifest $stdoutFinalizedDirectory $stdoutFinalizedManifest
	[System.IO.File]::WriteAllText((Join-Path $stdoutFinalizedDirectory 'stderr.raw.partial'), $stdoutFinalizedRawStderr, [System.Text.UTF8Encoding]::new($false))
	$stdoutFinalizedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $stdoutFinalizedDirectory -Recover
	$stdoutFinalizedRecovered = Get-Content -LiteralPath (Join-Path $stdoutFinalizedDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$stdoutFinalizedError = [System.IO.File]::ReadAllText((Join-Path $stdoutFinalizedDirectory 'stderr.txt'))
	if ($stdoutFinalizedCode -ne 0 -or $stdoutFinalizedRecovered.collection_status -ne 'complete' -or
		[System.IO.File]::ReadAllText((Join-Path $stdoutFinalizedDirectory 'stdout.bin')) -ne 'committed stdout' -or
		$stdoutFinalizedError -ne "inspection canceled`n" -or $stdoutFinalizedError.Contains('credential-canary') -or
		[System.IO.File]::Exists((Join-Path $stdoutFinalizedDirectory 'stderr.raw.partial')) -or
		$stdoutFinalizedRecovered.sanitized_stderr_lines_omitted -ne 1) {
		throw 'offline_stdout_finalized_recovery_failed'
	}
	$stdoutFinalizedHash = [string]$stdoutFinalizedRecovered.stderr_sha256
	$stdoutFinalizedBytes = [long]$stdoutFinalizedRecovered.stderr_bytes
	$stdoutFinalizedOmitted = [int]$stdoutFinalizedRecovered.sanitized_stderr_lines_omitted
	$stdoutFinalizedAgainCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $stdoutFinalizedDirectory -Recover
	$stdoutFinalizedAgain = Get-Content -LiteralPath (Join-Path $stdoutFinalizedDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($stdoutFinalizedAgainCode -ne 0 -or $stdoutFinalizedAgain.collection_status -ne 'complete' -or
		[System.IO.File]::ReadAllText((Join-Path $stdoutFinalizedDirectory 'stderr.txt')) -ne "inspection canceled`n" -or
		$stdoutFinalizedAgain.stderr_bytes -ne $stdoutFinalizedBytes -or
		$stdoutFinalizedAgain.stderr_sha256 -cne $stdoutFinalizedHash -or
		$stdoutFinalizedAgain.sanitized_stderr_lines_omitted -ne $stdoutFinalizedOmitted -or
		$stdoutFinalizedAgain.sanitized_stderr_lines_omitted -ne 1) {
		throw 'offline_repeated_recovery_reset_stderr_omission_metadata'
	}

	Set-OfflineStage 'comparison_truncation_diagnostic_allowlist'
	$comparisonDiagnosticDirectory = Join-Path $testRoot 'comparison-truncation-diagnostics'
	[void][System.IO.Directory]::CreateDirectory($comparisonDiagnosticDirectory)
	$comparisonDiagnosticManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'interrupted'
	$comparisonDiagnosticManifest.process_exit_code = 7
	$comparisonDiagnosticManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$comparisonDiagnosticManifest.stdout_stream_complete = $true
	$comparisonDiagnosticManifest.stderr_stream_complete = $true
	$comparisonDiagnosticManifest.maximum_stderr_bytes = 4096
	$comparisonValidLines = @(
		'diagnostic stage=report_validation invariant=record_comparison_truncation_reason_invalid record=1 class=file_renamed reason=comparison_truncated',
		'diagnostic stage=report_validation invariant=record_comparison_truncation_reason_invalid record=2 class=file_removed reason=comparison_truncated'
	)
	$comparisonHostileLines = @(
		($comparisonValidLines[0] + ' trailing hostile-diagnostic-canary'),
		'diagnostic stage=report_validation invariant=record_comparison_truncation_reason_invalid record=3 class=file_removed reason=unmatched_comment',
		'diagnostic stage=report_validation invariant=record_comparison_truncation_reason_invalid record=4 class=file_removed reason=comparison_truncated extra=hostile-diagnostic-canary'
	)
	$comparisonRawText = [string]::Join("`n", @($comparisonValidLines + $comparisonHostileLines)) + "`n"
	$comparisonDiagnosticManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($comparisonRawText)
	Write-TestManifest $comparisonDiagnosticDirectory $comparisonDiagnosticManifest
	[System.IO.File]::WriteAllText((Join-Path $comparisonDiagnosticDirectory 'stderr.raw.partial'), $comparisonRawText, [System.Text.UTF8Encoding]::new($false))
	$comparisonDiagnosticCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $comparisonDiagnosticDirectory -Recover
	$comparisonDiagnosticRecovered = Get-Content -LiteralPath (Join-Path $comparisonDiagnosticDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$comparisonSafeText = [System.IO.File]::ReadAllText((Join-Path $comparisonDiagnosticDirectory 'stderr.txt'))
	$comparisonExpectedText = [string]::Join("`n", $comparisonValidLines) + "`n"
	if ($comparisonDiagnosticCode -ne 0 -or $comparisonDiagnosticRecovered.collection_status -ne 'complete' -or
		$comparisonSafeText -cne $comparisonExpectedText -or $comparisonSafeText.Contains('hostile-diagnostic-canary') -or
		$comparisonDiagnosticRecovered.sanitized_stderr_lines_omitted -ne 3 -or
		[System.IO.File]::Exists((Join-Path $comparisonDiagnosticDirectory 'stderr.raw.partial'))) {
		throw 'offline_file_level_comparison_truncation_diagnostics_not_safely_allowlisted'
	}

	$sanitizedRecoveryDirectory = Join-Path $testRoot 'stderr-sanitized-recovery'
	[void][System.IO.Directory]::CreateDirectory($sanitizedRecoveryDirectory)
	$sanitizedManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'interrupted'
	$sanitizedManifest.process_exit_code = 7
	$sanitizedManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$sanitizedManifest.stderr_stream_bytes = 20
	$sanitizedFinalText = "inspection canceled`n"
	[System.IO.File]::WriteAllText((Join-Path $sanitizedRecoveryDirectory 'stderr.txt'), $sanitizedFinalText, [System.Text.UTF8Encoding]::new($false))
	$sanitizedManifest.stderr_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($sanitizedFinalText)
	$sanitizedManifest.stderr_sanitized = $true
	$sanitizedManifest.stderr_raw_removed = $false
	$sanitizedManifest.finalization_stage = 'stderr_sanitized'
	Write-TestManifest $sanitizedRecoveryDirectory $sanitizedManifest
	$sanitizedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $sanitizedRecoveryDirectory -Recover
	$sanitizedRecovered = Get-Content -LiteralPath (Join-Path $sanitizedRecoveryDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($sanitizedCode -ne 1 -or $sanitizedRecovered.collection_status -ne 'interrupted' -or
		[System.IO.File]::ReadAllText((Join-Path $sanitizedRecoveryDirectory 'stderr.txt')) -ne $sanitizedFinalText -or
		-not $sanitizedRecovered.stderr_sanitized -or -not $sanitizedRecovered.stderr_raw_removed) {
		throw 'offline_sanitized_stderr_recovery_failed'
	}
	$sanitizedHash = (Get-FileHash -LiteralPath (Join-Path $sanitizedRecoveryDirectory 'stderr.txt') -Algorithm SHA256).Hash
	$sanitizedAgainCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $sanitizedRecoveryDirectory -Recover
	$sanitizedAgainHash = (Get-FileHash -LiteralPath (Join-Path $sanitizedRecoveryDirectory 'stderr.txt') -Algorithm SHA256).Hash
	if ($sanitizedAgainCode -ne 1 -or $sanitizedHash -cne $sanitizedAgainHash) { throw 'offline_recovery_not_idempotent' }

	$legacyCompleteDirectory = Join-Path $testRoot 'legacy-complete-recovery'
	[void][System.IO.Directory]::CreateDirectory($legacyCompleteDirectory)
	$legacyCompleteManifest = New-V1Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'complete'
	$legacyStdout = [System.Text.Encoding]::UTF8.GetBytes('legacy stdout')
	$legacyStderr = "inspection canceled`n"
	[System.IO.File]::WriteAllBytes((Join-Path $legacyCompleteDirectory 'stdout.bin'), $legacyStdout)
	[System.IO.File]::WriteAllText((Join-Path $legacyCompleteDirectory 'stderr.txt'), $legacyStderr, [System.Text.UTF8Encoding]::new($false))
	$legacyCompleteManifest.stdout_bytes = $legacyStdout.Length
	$legacyCompleteManifest.stderr_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($legacyStderr)
	Write-TestManifest $legacyCompleteDirectory $legacyCompleteManifest
	$legacyCompleteJson = Get-Content -LiteralPath (Join-Path $legacyCompleteDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$legacyCompleteJson.evidence_version = 1
	foreach ($name in @('stdout_stream_complete','stderr_stream_complete','stdout_stream_bytes','stderr_stream_bytes',
		'stdout_limit_exceeded','stderr_limit_exceeded','output_limit_terminated','stdout_finalized','stderr_sanitized',
		'stderr_raw_removed','stdout_sha256','stderr_sha256','finalization_stage')) {
		$legacyCompleteJson.PSObject.Properties.Remove($name)
	}
	Write-TestManifest $legacyCompleteDirectory $legacyCompleteJson
	$legacyCompleteCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $legacyCompleteDirectory -Recover
	$legacyCompleteRecovered = Get-Content -LiteralPath (Join-Path $legacyCompleteDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($legacyCompleteCode -ne 0 -or $legacyCompleteRecovered.evidence_version -ne 2 -or
		$legacyCompleteRecovered.collection_status -ne 'complete' -or
		[System.IO.File]::ReadAllBytes((Join-Path $legacyCompleteDirectory 'stdout.bin')).Length -ne $legacyStdout.Length -or
		[System.IO.File]::ReadAllText((Join-Path $legacyCompleteDirectory 'stderr.txt')) -ne $legacyStderr) {
		throw 'offline_legacy_complete_not_preserved'
	}

	$legacyLimitDirectory = Join-Path $testRoot 'legacy-output-limit-recovery'
	[void][System.IO.Directory]::CreateDirectory($legacyLimitDirectory)
	$legacyLimitManifest = New-V1Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'terminated_by_output_limit' 'output_limit'
	$legacyLimitManifest.process_exit_code = 1
	$legacyLimitManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$legacyLimitManifest.stdout_bytes = 12
	Write-TestManifest $legacyLimitDirectory $legacyLimitManifest
	[System.IO.File]::WriteAllBytes((Join-Path $legacyLimitDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes("legacy cap`n"))
	[System.IO.File]::WriteAllText((Join-Path $legacyLimitDirectory 'stderr.raw.partial'), "inspection canceled`n", [System.Text.UTF8Encoding]::new($false))
	$legacyLimitCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $legacyLimitDirectory -Recover
	$legacyLimitRecovered = Get-Content -LiteralPath (Join-Path $legacyLimitDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($legacyLimitCode -ne 2 -or $legacyLimitRecovered.evidence_version -ne 2 -or
		$legacyLimitRecovered.collection_status -ne 'output_limit' -or
		[System.IO.File]::ReadAllText((Join-Path $legacyLimitDirectory 'stdout.bin')) -ne "legacy cap`n" -or
		-not [System.IO.File]::Exists((Join-Path $legacyLimitDirectory 'stderr.txt'))) {
		throw 'offline_legacy_output_limit_not_preserved'
	}

	$backupRecoveryDirectory = Join-Path $testRoot 'backup-manifest-recovery'
	[void][System.IO.Directory]::CreateDirectory($backupRecoveryDirectory)
	$backupManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256
	Write-TestManifest $backupRecoveryDirectory $backupManifest 'manifest.json.prev'
	[System.IO.File]::WriteAllText((Join-Path $backupRecoveryDirectory 'manifest.json'), '{partial', [System.Text.UTF8Encoding]::new($false))
	[System.IO.File]::WriteAllBytes((Join-Path $backupRecoveryDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes('backup stdout'))
	[System.IO.File]::WriteAllText((Join-Path $backupRecoveryDirectory 'stderr.raw.partial'), "inspection canceled`ncredential-canary`n", [System.Text.UTF8Encoding]::new($false))
	$backupRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $backupRecoveryDirectory -Recover
	$backupRecovered = Get-Content -LiteralPath (Join-Path $backupRecoveryDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$backupPrevious = Get-Content -LiteralPath (Join-Path $backupRecoveryDirectory 'manifest.json.prev') -Raw | ConvertFrom-Json
	$backupError = [System.IO.File]::ReadAllText((Join-Path $backupRecoveryDirectory 'stderr.txt'))
	if ($backupRecoveryCode -ne 1 -or $backupRecovered.process_status -ne 'unknown' -or
		$backupRecovered.collection_status -ne 'interrupted' -or
		$backupPrevious.evidence_version -ne 2 -or $backupPrevious.process_status -ne 'unknown' -or
		$backupPrevious.collection_status -ne 'interrupted' -or $backupPrevious.stdout_file -cne 'stdout.bin' -or
		[System.IO.File]::ReadAllText((Join-Path $backupRecoveryDirectory 'stdout.bin')) -ne 'backup stdout' -or
		$backupError -ne "inspection canceled`n" -or $backupError.Contains('credential-canary') -or
		[System.IO.File]::Exists((Join-Path $backupRecoveryDirectory 'stderr.raw.partial'))) {
		throw 'offline_valid_backup_manifest_recovery_failed'
	}

	$malformedRecoveryDirectory = Join-Path $testRoot 'malformed-manifest-recovery'
	[void][System.IO.Directory]::CreateDirectory($malformedRecoveryDirectory)
	[System.IO.File]::WriteAllText((Join-Path $malformedRecoveryDirectory 'manifest.json'), '{partial', [System.Text.UTF8Encoding]::new($false))
	[System.IO.File]::WriteAllBytes((Join-Path $malformedRecoveryDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes('orphan stdout'))
	[System.IO.File]::WriteAllText((Join-Path $malformedRecoveryDirectory 'stderr.raw.partial'), "credential-canary`n", [System.Text.UTF8Encoding]::new($false))
	$malformedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $malformedRecoveryDirectory -Recover
	$malformedRecovered = Get-Content -LiteralPath (Join-Path $malformedRecoveryDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($malformedCode -ne 1 -or $malformedRecovered.evidence_version -ne 2 -or
		$malformedRecovered.process_status -ne 'unknown' -or $malformedRecovered.collection_status -ne 'interrupted' -or
		[System.IO.File]::ReadAllText((Join-Path $malformedRecoveryDirectory 'stdout.bin')) -ne 'orphan stdout' -or
		[System.IO.File]::ReadAllText((Join-Path $malformedRecoveryDirectory 'stderr.txt')) -ne '' -or
		[System.IO.File]::Exists((Join-Path $malformedRecoveryDirectory 'stderr.raw.partial'))) {
		throw 'offline_malformed_manifest_conservative_recovery_failed'
	}

	$tempOnlyDirectory = Join-Path $testRoot 'temporary-manifest-only-recovery'
	[void][System.IO.Directory]::CreateDirectory($tempOnlyDirectory)
	$tempOnlyManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'completed' 'complete'
	$tempOnlyManifest.process_exit_code = 0
	$tempOnlyManifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	$tempOnlyStdout = [System.Text.Encoding]::UTF8.GetBytes('uncommitted stdout')
	$tempOnlyStderr = "inspection canceled`n"
	[System.IO.File]::WriteAllBytes((Join-Path $tempOnlyDirectory 'stdout.bin'), $tempOnlyStdout)
	[System.IO.File]::WriteAllText((Join-Path $tempOnlyDirectory 'stderr.txt'), $tempOnlyStderr, [System.Text.UTF8Encoding]::new($false))
	$tempOnlyManifest.stdout_stream_complete = $true
	$tempOnlyManifest.stderr_stream_complete = $true
	$tempOnlyManifest.stdout_stream_bytes = $tempOnlyStdout.Length
	$tempOnlyManifest.stderr_stream_bytes = ([System.Text.UTF8Encoding]::new($false)).GetByteCount($tempOnlyStderr)
	$tempOnlyManifest.stdout_bytes = $tempOnlyStdout.Length
	$tempOnlyManifest.stderr_bytes = $tempOnlyManifest.stderr_stream_bytes
	$tempOnlyManifest.stdout_finalized = $true
	$tempOnlyManifest.stderr_sanitized = $true
	$tempOnlyManifest.stderr_raw_removed = $true
	$tempOnlyManifest.stdout_sha256 = (Get-FileHash -LiteralPath (Join-Path $tempOnlyDirectory 'stdout.bin') -Algorithm SHA256).Hash.ToLowerInvariant()
	$tempOnlyManifest.stderr_sha256 = (Get-FileHash -LiteralPath (Join-Path $tempOnlyDirectory 'stderr.txt') -Algorithm SHA256).Hash.ToLowerInvariant()
	$tempOnlyManifest.finalization_stage = 'complete'
	Write-TestManifest $tempOnlyDirectory $tempOnlyManifest 'manifest.json.tmp'
	$tempOnlyCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $tempOnlyDirectory -Recover
	$tempOnlyRecovered = Get-Content -LiteralPath (Join-Path $tempOnlyDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($tempOnlyCode -ne 1 -or $tempOnlyRecovered.collection_status -ne 'interrupted' -or
		$tempOnlyRecovered.stdout_stream_complete -or $tempOnlyRecovered.stderr_stream_complete -or
		[System.IO.File]::ReadAllText((Join-Path $tempOnlyDirectory 'stdout.bin')) -ne 'uncommitted stdout' -or
		[System.IO.File]::ReadAllText((Join-Path $tempOnlyDirectory 'stderr.txt')) -ne $tempOnlyStderr) {
		throw 'offline_uncommitted_temp_was_trusted_as_complete'
	}

	$unsafeDirectory = Join-Path $testRoot 'unsafe-filename-recovery'
	[void][System.IO.Directory]::CreateDirectory($unsafeDirectory)
	$sentinelPath = Join-Path $testRoot 'outside-sentinel.txt'
	[System.IO.File]::WriteAllText($sentinelPath, 'unchanged sentinel', [System.Text.UTF8Encoding]::new($false))
	$unsafeManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256
	$unsafeManifest.stdout_file = '..\outside-sentinel.txt'
	Write-TestManifest $unsafeDirectory $unsafeManifest
	[System.IO.File]::WriteAllBytes((Join-Path $unsafeDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes('unsafe path payload'))
	$unsafeCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $unsafeDirectory -Recover
	if ($unsafeCode -ne 1 -or [System.IO.File]::ReadAllText($sentinelPath) -ne 'unchanged sentinel' -or
		[System.IO.File]::ReadAllText((Join-Path $unsafeDirectory 'stdout.bin')) -ne 'unsafe path payload') {
		throw 'offline_manifest_filename_traversal_not_rejected'
	}

	$lockedDirectory = Join-Path $testRoot 'concurrent-recovery-lock'
	[void][System.IO.Directory]::CreateDirectory($lockedDirectory)
	$lockedManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256
	Write-TestManifest $lockedDirectory $lockedManifest
	$lockedManifestPath = Join-Path $lockedDirectory 'manifest.json'
	$lockedBeforeHash = (Get-FileHash -LiteralPath $lockedManifestPath -Algorithm SHA256).Hash
	[System.IO.File]::WriteAllBytes((Join-Path $lockedDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes('must remain partial'))
	$testLock = [System.IO.File]::Open((Join-Path $lockedDirectory '.evidence.lock'), [System.IO.FileMode]::OpenOrCreate,
		[System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
	try { $lockedCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $lockedDirectory -Recover }
	finally { $testLock.Dispose() }
	$lockedAfterHash = (Get-FileHash -LiteralPath $lockedManifestPath -Algorithm SHA256).Hash
	if ($lockedCode -ne 1 -or $lockedBeforeHash -cne $lockedAfterHash -or
		-not [System.IO.File]::Exists((Join-Path $lockedDirectory 'stdout.partial')) -or
		[System.IO.File]::Exists((Join-Path $lockedDirectory 'stdout.bin'))) {
		throw 'offline_recovery_lock_did_not_prevent_concurrent_mutation'
	}

	$sourceLock = Join-Path $source '.evidence.lock'
	$sourceLockExisted = [System.IO.File]::Exists($sourceLock)
	$insideCheckoutCode = Invoke-Collector -Arguments ([string[]]@('--version')) -Directory $source
	if ($insideCheckoutCode -ne 1 -or (-not $sourceLockExisted -and [System.IO.File]::Exists($sourceLock))) {
		throw 'offline_evidence_was_not_rejected_inside_checkout'
	}

	Set-OfflineStage 'active_process_recovery'
	$sleeperSource = Join-Path $testRoot 'synthetic-sleeper.go'
	$sleeperBinary = Join-Path $testRoot 'synthetic-sleeper.exe'
	$sleeperProgram = @'
package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	file, err := os.OpenFile(os.Getenv("REVIEWPROOF_OFFLINE_OUTPUT_FILE"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil { os.Exit(2) }
	defer file.Close()
	for i := 0; i < 80; i++ {
		_, _ = fmt.Fprintln(file, "active untrusted partial")
		_ = file.Sync()
		time.Sleep(100 * time.Millisecond)
	}
}
'@
	[System.IO.File]::WriteAllText($sleeperSource, $sleeperProgram, [System.Text.UTF8Encoding]::new($false))
	Set-OfflineStage 'active_process_build'
	Push-Location $testRoot
	try {
		& go build -o $sleeperBinary $sleeperSource
		if ($LASTEXITCODE -ne 0) { throw 'offline_sleeper_binary_build_failed' }
	} finally {
		Pop-Location
	}
	$runningDirectory = Join-Path $testRoot 'bounded-running-process-recovery'
	[void][System.IO.Directory]::CreateDirectory($runningDirectory)
	Set-OfflineStage 'active_process_start'
	$activePartial = Join-Path $runningDirectory 'stdout.partial'
	$sleeperStart = [System.Diagnostics.ProcessStartInfo]::new($sleeperBinary)
	$sleeperStart.WorkingDirectory = $source
	$sleeperStart.UseShellExecute = $false
	$sleeperStart.CreateNoWindow = $true
	$sleeperStart.EnvironmentVariables['REVIEWPROOF_OFFLINE_OUTPUT_FILE'] = $activePartial
	$sleeperProcess = [System.Diagnostics.Process]::Start($sleeperStart)
	if ($null -eq $sleeperProcess) { throw 'offline_active_process_start_failed' }
	Set-OfflineStage 'active_process_started'
	$trackedProcess = [System.Diagnostics.Process]::GetProcessById($sleeperProcess.Id)
	try { $startedAt = $trackedProcess.StartTime.ToUniversalTime().ToString('o') } finally { $trackedProcess.Dispose() }
	Set-OfflineStage 'active_process_identity'
	$runningManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'running' 'capturing'
	$runningManifest.process_id = $sleeperProcess.Id
	$runningManifest.process_started_at_utc = $startedAt
	Write-TestManifest $runningDirectory $runningManifest
	Set-OfflineStage 'active_process_manifest'
	$activePartialReady = $false
	for ($attempt = 0; $attempt -lt 20; $attempt++) {
		if ([System.IO.File]::Exists($activePartial) -and (Get-Item -LiteralPath $activePartial).Length -gt 0) {
			$activePartialReady = $true
			break
		}
		Start-Sleep -Milliseconds 25
	}
	if (-not $activePartialReady) { Stop-Process -Id $sleeperProcess.Id -Force; throw 'offline_active_stream_not_started' }
	$recoveryTimer = [System.Diagnostics.Stopwatch]::StartNew()
	Set-OfflineStage 'active_process_recover'
	try {
		$runningRecoveryCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $runningDirectory -Recover -RecoveryWait 150
		$recoveryTimer.Stop()
		Set-OfflineStage 'active_process_recovered'
		$runningRecovered = Get-Content -LiteralPath (Join-Path $runningDirectory 'manifest.json') -Raw | ConvertFrom-Json
		$stillRunning = -not $sleeperProcess.HasExited
		$partialPreserved = [System.IO.File]::Exists($activePartial) -and
			-not [System.IO.File]::Exists((Join-Path $runningDirectory 'stdout.bin'))
		$runningLimitManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'running' 'output_limit'
		$runningLimitManifest.process_id = $sleeperProcess.Id
		$runningLimitManifest.process_started_at_utc = $startedAt
		$runningLimitManifest.stdout_limit_exceeded = $true
		$runningLimitManifest.output_limit_terminated = $true
		Write-TestManifest $runningDirectory $runningLimitManifest
		$runningLimitCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $runningDirectory -Recover -RecoveryWait 150
		$runningLimitRecovered = Get-Content -LiteralPath (Join-Path $runningDirectory 'manifest.json') -Raw | ConvertFrom-Json
		$runningLimitStillRunning = -not $sleeperProcess.HasExited
		$runningLimitPartialPreserved = [System.IO.File]::Exists($activePartial) -and
			-not [System.IO.File]::Exists((Join-Path $runningDirectory 'stdout.bin'))
	} finally {
		Set-OfflineStage 'active_process_stop'
		if (-not $sleeperProcess.HasExited) { Stop-Process -Id $sleeperProcess.Id -Force }
		$sleeperProcess.Dispose()
	}
	if ($runningRecoveryCode -ne 1 -or $runningRecovered.process_status -ne 'running' -or
		$runningRecovered.collection_status -ne 'interrupted' -or -not $stillRunning -or -not $partialPreserved -or
		$recoveryTimer.ElapsedMilliseconds -gt 5000) {
		throw 'offline_running_process_recovery_was_not_bounded'
	}
	if ($runningLimitCode -ne 2 -or $runningLimitRecovered.process_status -ne 'running' -or
		$runningLimitRecovered.collection_status -ne 'output_limit' -or -not $runningLimitStillRunning -or
		-not $runningLimitPartialPreserved) {
		throw 'offline_active_output_limit_recovery_did_not_preserve_live_capture'
	}

	Set-OfflineStage 'missing_process_recovery'
	$missingProcessId = 2147483647
	$missingProcessConfirmedAbsent = $false
$missingProcessProbe = $null
	try { $missingProcessProbe = [System.Diagnostics.Process]::GetProcessById($missingProcessId) }
	catch [System.ArgumentException] { $missingProcessConfirmedAbsent = $true }
	finally { if ($null -ne $missingProcessProbe) { $missingProcessProbe.Dispose() } }
	if (-not $missingProcessConfirmedAbsent) { throw 'offline_missing_process_fixture_pid_not_confirmed_absent' }
	$missingProcessDirectory = Join-Path $testRoot 'missing-process-recovery'
	[void][System.IO.Directory]::CreateDirectory($missingProcessDirectory)
	$missingProcessManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'running' 'capturing'
	$missingProcessManifest.process_id = $missingProcessId
	$missingProcessManifest.process_started_at_utc = [DateTimeOffset]::UtcNow.AddMinutes(-1).ToString('o')
	$missingProcessStdout = 'retained absent-process partial'
	$missingProcessStderr = "inspection canceled`ncredential-canary`n"
	$missingProcessStderrPath = Join-Path $missingProcessDirectory 'stderr.txt'
	[System.IO.File]::WriteAllBytes((Join-Path $missingProcessDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes($missingProcessStdout))
	[System.IO.File]::WriteAllText((Join-Path $missingProcessDirectory 'stderr.raw.partial'), $missingProcessStderr, [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $missingProcessDirectory $missingProcessManifest
	$missingProcessCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $missingProcessDirectory -Recover
	$missingProcessRecovered = Get-Content -LiteralPath (Join-Path $missingProcessDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$missingProcessSafeStderr = if ([System.IO.File]::Exists($missingProcessStderrPath)) { [System.IO.File]::ReadAllText($missingProcessStderrPath) } else { '' }
	if ($missingProcessCode -ne 1 -or $missingProcessRecovered.process_status -ne 'unknown' -or
		$null -ne $missingProcessRecovered.process_exit_code -or $null -ne $missingProcessRecovered.process_completed_at_utc -or
		$missingProcessRecovered.collection_status -ne 'interrupted' -or $missingProcessRecovered.stdout_stream_complete -or
		$missingProcessRecovered.stderr_stream_complete -or
		[System.IO.File]::ReadAllText((Join-Path $missingProcessDirectory 'stdout.bin')) -cne $missingProcessStdout -or
		$missingProcessSafeStderr -cne "inspection canceled`n" -or $missingProcessSafeStderr.Contains('credential-canary') -or
		$missingProcessRecovered.sanitized_stderr_lines_omitted -ne 1 -or
		[System.IO.File]::Exists((Join-Path $missingProcessDirectory 'stderr.raw.partial'))) {
		throw 'offline_missing_process_partial_evidence_not_recovered_safely'
	}

	Set-OfflineStage 'reused_process_id_recovery'
	$reusedProcess = [System.Diagnostics.Process]::GetProcessById([int]$PID)
	try { $reusedProcessStart = $reusedProcess.StartTime.ToUniversalTime() } finally { $reusedProcess.Dispose() }
	$reusedProcessDirectory = Join-Path $testRoot 'reused-process-id-recovery'
	[void][System.IO.Directory]::CreateDirectory($reusedProcessDirectory)
	$reusedProcessManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'running' 'capturing'
	$reusedProcessManifest.process_id = [int]$PID
	$reusedProcessManifest.process_started_at_utc = $reusedProcessStart.AddMinutes(-1).ToString('o')
	$reusedProcessStdout = 'retained reused-id partial'
	$reusedProcessStderr = "inspection deadline exceeded`ncredential-canary`n"
	$reusedProcessStderrPath = Join-Path $reusedProcessDirectory 'stderr.txt'
	[System.IO.File]::WriteAllBytes((Join-Path $reusedProcessDirectory 'stdout.partial'), [System.Text.Encoding]::UTF8.GetBytes($reusedProcessStdout))
	[System.IO.File]::WriteAllText((Join-Path $reusedProcessDirectory 'stderr.raw.partial'), $reusedProcessStderr, [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $reusedProcessDirectory $reusedProcessManifest
	$reusedProcessCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $reusedProcessDirectory -Recover
	$reusedProcessRecovered = Get-Content -LiteralPath (Join-Path $reusedProcessDirectory 'manifest.json') -Raw | ConvertFrom-Json
	$reusedProcessSafeStderr = if ([System.IO.File]::Exists($reusedProcessStderrPath)) { [System.IO.File]::ReadAllText($reusedProcessStderrPath) } else { '' }
	$reusedProcessStillExists = [System.Diagnostics.Process]::GetProcessById([int]$PID)
	try { $reusedProcessWasNotTerminated = -not $reusedProcessStillExists.HasExited } finally { $reusedProcessStillExists.Dispose() }
	if ($reusedProcessCode -ne 1 -or $reusedProcessRecovered.process_status -ne 'unknown' -or
		$null -ne $reusedProcessRecovered.process_exit_code -or $reusedProcessRecovered.collection_status -ne 'interrupted' -or
		-not $reusedProcessWasNotTerminated -or
		[System.IO.File]::ReadAllText((Join-Path $reusedProcessDirectory 'stdout.bin')) -cne $reusedProcessStdout -or
		$reusedProcessSafeStderr -cne "inspection deadline exceeded`n" -or
		[System.IO.File]::Exists((Join-Path $reusedProcessDirectory 'stderr.raw.partial'))) {
		throw 'offline_reused_process_id_was_not_treated_as_original_process_absence'
	}

	Set-OfflineStage 'inaccessible_process_identity_recovery'
	$unidentifiedProcessDirectory = Join-Path $testRoot 'unidentified-process-recovery'
	[void][System.IO.Directory]::CreateDirectory($unidentifiedProcessDirectory)
	$unidentifiedProcessManifest = New-V2Manifest $versionManifest.source_sha $versionManifest.executable_sha256 'running' 'capturing'
	[System.IO.File]::WriteAllText((Join-Path $unidentifiedProcessDirectory 'stdout.partial'), 'identity unknown partial', [System.Text.UTF8Encoding]::new($false))
	[System.IO.File]::WriteAllText((Join-Path $unidentifiedProcessDirectory 'stderr.raw.partial'), "inspection canceled`n", [System.Text.UTF8Encoding]::new($false))
	Write-TestManifest $unidentifiedProcessDirectory $unidentifiedProcessManifest
	$unidentifiedProcessCode = Invoke-Collector -Arguments ([string[]]@()) -Directory $unidentifiedProcessDirectory -Recover
	$unidentifiedProcessRecovered = Get-Content -LiteralPath (Join-Path $unidentifiedProcessDirectory 'manifest.json') -Raw | ConvertFrom-Json
	if ($unidentifiedProcessCode -ne 1 -or $unidentifiedProcessRecovered.process_status -ne 'running' -or
		$unidentifiedProcessRecovered.collection_status -ne 'interrupted' -or
		$null -ne $unidentifiedProcessRecovered.process_exit_code -or
		-not [System.IO.File]::Exists((Join-Path $unidentifiedProcessDirectory 'stdout.partial')) -or
		[System.IO.File]::Exists((Join-Path $unidentifiedProcessDirectory 'stdout.bin')) -or
		-not [System.IO.File]::Exists((Join-Path $unidentifiedProcessDirectory 'stderr.raw.partial')) -or
		[System.IO.File]::Exists((Join-Path $unidentifiedProcessDirectory 'stderr.txt'))) {
		throw 'offline_unidentified_process_identity_was_not_kept_conservative'
	}

	Set-OfflineStage 'complete'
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
	$sourcePrefix = $source.TrimEnd('\') + '\'
	foreach ($cachePath in @($testGoCache, $testGoPath)) {
		$resolvedCachePath = [System.IO.Path]::GetFullPath($cachePath)
		if (-not $resolvedCachePath.StartsWith($sourcePrefix, [StringComparison]::OrdinalIgnoreCase) -or
			-not [System.IO.Path]::GetFileName($resolvedCachePath).StartsWith('.tmp-go-', [StringComparison]::Ordinal)) {
			[Console]::Error.WriteLine('offline test cache cleanup was skipped because its temporary path was outside the expected root')
			exit 1
		}
	}
	$env:GOCACHE = [System.IO.Path]::GetFullPath($testGoCache)
	$env:GOPATH = [System.IO.Path]::GetFullPath($testGoPath)
	$env:GOPROXY = 'off'
	& go clean -cache
	if ($LASTEXITCODE -ne 0) {
		[Console]::Error.WriteLine('offline Go build cache cleanup failed')
		exit 1
	}
	foreach ($cachePath in @($testGoCache, $testGoPath)) {
		$resolvedCachePath = [System.IO.Path]::GetFullPath($cachePath)
		if ([System.IO.Directory]::Exists($resolvedCachePath)) { Remove-Item -LiteralPath $resolvedCachePath -Recurse -Force }
	}
	if ($null -eq $previousGoCache) { Remove-Item Env:GOCACHE -ErrorAction SilentlyContinue } else { $env:GOCACHE = $previousGoCache }
	if ($null -eq $previousGoPath) { Remove-Item Env:GOPATH -ErrorAction SilentlyContinue } else { $env:GOPATH = $previousGoPath }
	if ($null -eq $previousGoProxy) { Remove-Item Env:GOPROXY -ErrorAction SilentlyContinue } else { $env:GOPROXY = $previousGoProxy }
	$resolvedTestRoot = [System.IO.Path]::GetFullPath($testRoot)
	$tempPrefix = $tempRoot.TrimEnd('\') + '\'
	if (-not $resolvedTestRoot.StartsWith($tempPrefix, [StringComparison]::OrdinalIgnoreCase)) {
		[Console]::Error.WriteLine('offline test cleanup was skipped because its temporary path was outside the expected root')
		exit 1
	}
	Remove-Item -LiteralPath $resolvedTestRoot -Recurse -Force
}
