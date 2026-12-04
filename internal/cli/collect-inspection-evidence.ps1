[CmdletBinding()]
param(
	[Parameter(Mandatory = $true)][string]$ExecutablePath,
	[Parameter(Mandatory = $true)][string]$SourceRoot,
	[string]$EvidenceDirectory,
	[string]$ArgumentJsonBase64 = 'W10=',
	[string]$RecoverEvidenceDirectory,
	[long]$MaximumStdoutBytes = 8388608,
	[long]$MaximumStderrBytes = 32768
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$script:maximumDiagnosticOrdinal = 999
$script:stage = 'parameters'
$manifest = $null
$capture = $null
$process = $null
$evidence = $null

$runnerTypeName = 'ReviewProofEvidence.CapturedProcess'
$loadedRunnerTypes = Add-Type -PassThru -TypeDefinition @'
using System;
using System.Diagnostics;
using System.IO;
using System.Threading;
using System.Threading.Tasks;

namespace ReviewProofEvidence {
	public sealed class CapturedProcess {
		public Process Process { get; private set; }
		public Task StandardOutputPump { get; private set; }
		public Task StandardErrorPump { get; private set; }
		public int OutputLimitExceeded;
		public int PumpFailed;

		public CapturedProcess(string executable, string arguments, string workingDirectory,
			long maximumStdoutBytes, long maximumStderrBytes, string stdoutPath, string stderrPath) {
			var info = new ProcessStartInfo {
				FileName = executable,
				Arguments = arguments,
				WorkingDirectory = workingDirectory,
				UseShellExecute = false,
				CreateNoWindow = true,
				RedirectStandardOutput = true,
				RedirectStandardError = true
			};
			Process = new Process { StartInfo = info };
			if (!Process.Start()) throw new InvalidOperationException("process_start_failed");
			StandardOutputPump = Task.Run(() => CopyBounded(Process.StandardOutput.BaseStream, stdoutPath,
				maximumStdoutBytes, this));
			StandardErrorPump = Task.Run(() => CopyBounded(Process.StandardError.BaseStream, stderrPath,
				maximumStderrBytes, this));
		}

		private static async Task CopyBounded(Stream input, string path, long maximumBytes, CapturedProcess owner) {
			try {
				using (var output = new FileStream(path, FileMode.Create, FileAccess.Write, FileShare.Read,
					8192, FileOptions.Asynchronous)) {
					var buffer = new byte[8192];
					long written = 0;
					int read;
					while ((read = await input.ReadAsync(buffer, 0, buffer.Length).ConfigureAwait(false)) > 0) {
						long remaining = maximumBytes - written;
						int keep = remaining <= 0 ? 0 : (int)Math.Min((long)read, remaining);
						if (keep > 0) {
							await output.WriteAsync(buffer, 0, keep).ConfigureAwait(false);
							written += keep;
						}
						if (keep < read) Interlocked.Exchange(ref owner.OutputLimitExceeded, 1);
					}
				}
			} catch {
				Interlocked.Exchange(ref owner.PumpFailed, 1);
			}
		}
	}
}
'@
$script:processRunnerType = $loadedRunnerTypes | Where-Object { $_.FullName -ceq $runnerTypeName } | Select-Object -First 1
if ($null -eq $script:processRunnerType) { throw 'evidence_process_runner_unavailable' }

function Write-Manifest([string]$Path, [object]$Manifest) {
	$temp = $Path + '.tmp'
	$script:stage = 'manifest_serialize'
	$json = ConvertTo-Json -InputObject $Manifest -Depth 4
	$script:stage = 'manifest_write'
	[System.IO.File]::WriteAllText($temp, $json + "`n", $script:utf8NoBom)
	[System.IO.File]::WriteAllText($Path, $json + "`n", $script:utf8NoBom)
	Remove-Item -LiteralPath $temp -Force
}

function Get-FileLength([string]$Path) {
	if (-not [System.IO.File]::Exists($Path)) { return [long]0 }
	return [long](Get-Item -LiteralPath $Path).Length
}

function Limit-File([string]$Path, [long]$MaximumBytes) {
	if (-not [System.IO.File]::Exists($Path)) {
		[System.IO.File]::WriteAllBytes($Path, [byte[]]@())
		return
	}
	$stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Write, [System.IO.FileShare]::Read)
	try {
		if ($stream.Length -gt $MaximumBytes) { $stream.SetLength($MaximumBytes) }
	} finally {
		$stream.Dispose()
	}
}

function Test-SafeDiagnosticLine([string]$Line) {
	$plain = @(
		'inspection setup failed', 'inspection canceled', 'inspection deadline exceeded',
		'GitHub CLI was not found', 'GitHub CLI executable could not be safely resolved',
		'GitHub CLI authentication was canceled', 'GitHub CLI authentication timed out',
		'GitHub CLI authentication failed', 'GitHub CLI did not provide a usable credential',
		'inspection failed; no report produced', 'public visibility could not be confirmed; no report produced',
		'final pull request head could not be confirmed; no report produced',
		'final pull request identity was inconsistent; no report produced',
		'inspection report could not be prepared', 'report output failed'
	)
	if ($plain -ccontains $Line) { return $true }
	return $Line -cmatch '^diagnostic stage=(report_input|report_mapping|record_mapping|collection_reason_mapping|report_validation|serialization|human_rendering|output_writer) invariant=(report_input_not_reportable|report_mapping_failed|record_mapping_failed|collection_reason_mapping_failed|report_validation_failed|record_definitive_reason_incompatible|serialization_failed|human_rendering_failed|output_writer_failed)( record=[1-9][0-9]{0,2} class=(range_overlap_observed|adjacent_insertion_observed|change_elsewhere_in_file|file_unchanged|file_renamed|file_removed|unknown) reason=(missing_original_commit|unsupported_anchor_side|unsupported_subject|invalid_anchor_range|diverged_history|baseline_unavailable|patch_missing|patch_mismatch|comparison_truncated|permission_denied|rate_limited|head_changed|head_recheck_failed|incomplete_threads|incomplete_comments|unmatched_comment|identity_conflict|binary_or_unsupported_encoding|not_found_or_hidden|limit_exceeded|invalid_response|transient_failure|api_version_unsupported|unsupported_rename|unsupported_file_type|file_removed|missing_author|unknown_visibility))?$'
}

function Complete-EvidenceDirectory([string]$Directory, [object]$Manifest, [bool]$Interrupted) {
	$stdoutPartial = Join-Path $Directory ([string]$Manifest.stdout_partial_file)
	$stderrRaw = Join-Path $Directory ([string]$Manifest.stderr_raw_partial_file)
	$stdoutFinal = Join-Path $Directory ([string]$Manifest.stdout_file)
	$stderrFinal = Join-Path $Directory ([string]$Manifest.stderr_file)
	Limit-File $stdoutPartial ([long]$Manifest.maximum_stdout_bytes)
	Limit-File $stderrRaw ([long]$Manifest.maximum_stderr_bytes)
	if ([System.IO.File]::Exists($stdoutPartial)) {
		if (-not [System.IO.File]::Exists($stdoutFinal)) { [System.IO.File]::Copy($stdoutPartial, $stdoutFinal, $true) }
		Remove-Item -LiteralPath $stdoutPartial -Force
	}
	$allowedLines = [System.Collections.Generic.List[string]]::new()
	$omittedLines = 0
	if ([System.IO.File]::Exists($stderrRaw)) {
		foreach ($line in [System.IO.File]::ReadAllLines($stderrRaw)) {
			if (Test-SafeDiagnosticLine $line) {
				$allowedLines.Add($line)
			} else {
				$omittedLines++
			}
		}
	}
	$sanitized = [System.Text.StringBuilder]::new()
	$sanitizedBytes = 0
	foreach ($line in $allowedLines) {
		$encodedLine = $script:utf8NoBom.GetBytes($line + "`n")
		if ($sanitizedBytes + $encodedLine.Length -gt [long]$Manifest.maximum_stderr_bytes) {
			$omittedLines++
			continue
		}
		[void]$sanitized.Append($line).Append("`n")
		$sanitizedBytes += $encodedLine.Length
	}
	[System.IO.File]::WriteAllText($stderrFinal, $sanitized.ToString(), $script:utf8NoBom)
	if ([System.IO.File]::Exists($stderrRaw)) { Remove-Item -LiteralPath $stderrRaw -Force }
	$Manifest.stdout_bytes = Get-FileLength $stdoutFinal
	$Manifest.stderr_bytes = Get-FileLength $stderrFinal
	$Manifest.sanitized_stderr_lines_omitted = $omittedLines
	if ($Interrupted -and $Manifest.collection_status -eq 'capturing') {
		$Manifest.collection_status = 'interrupted'
	}
	if ($Manifest.collection_status -eq 'capturing') { $Manifest.collection_status = 'complete' }
	$Manifest.collection_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
	Write-Manifest (Join-Path $Directory 'manifest.json') $Manifest
}

function Recover-Evidence([string]$Directory) {
	$manifestPath = Join-Path $Directory 'manifest.json'
	if (-not [System.IO.File]::Exists($manifestPath)) { throw 'manifest_missing' }
	try {
		$manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
	} catch {
		$manifestTemp = $manifestPath + '.tmp'
		if (-not [System.IO.File]::Exists($manifestTemp)) { throw 'manifest_unreadable' }
		$manifest = Get-Content -LiteralPath $manifestTemp -Raw | ConvertFrom-Json
	}
	if ($manifest.collection_status -eq 'complete' -or $manifest.collection_status -eq 'output_limit') {
		return [int]0
	}
	if ($manifest.process_status -eq 'running' -and $manifest.process_id) {
		try {
			$process = [System.Diagnostics.Process]::GetProcessById([int]$manifest.process_id)
			$started = $process.StartTime.ToUniversalTime().ToString('o')
			if ($started -cne [string]$manifest.process_started_at_utc) {
				$manifest.process_status = 'unknown'
				$manifest.collection_status = 'interrupted'
			} else {
				$stdoutPartial = Join-Path $Directory ([string]$manifest.stdout_partial_file)
				$stderrRaw = Join-Path $Directory ([string]$manifest.stderr_raw_partial_file)
				while (-not $process.HasExited) {
					if ((Get-FileLength $stdoutPartial) -gt [long]$manifest.maximum_stdout_bytes -or
						(Get-FileLength $stderrRaw) -gt [long]$manifest.maximum_stderr_bytes) {
						$process.Kill()
						[void]$process.WaitForExit()
						$manifest.process_status = 'terminated_by_output_limit'
						$manifest.collection_status = 'output_limit'
						break
					}
					[void]$process.WaitForExit(100)
				}
				if ($process.HasExited -and $manifest.process_status -eq 'running') {
					[void]$process.WaitForExit()
					$process.Refresh()
					$completedAt = [DateTimeOffset]::UtcNow.ToString('o')
					$exitCode = [int]$process.ExitCode
					$outputLimit = (Get-FileLength $stdoutPartial) -gt [long]$manifest.maximum_stdout_bytes -or
						(Get-FileLength $stderrRaw) -gt [long]$manifest.maximum_stderr_bytes
					$manifest.process_status = 'completed'
					$manifest.process_exit_code = $exitCode
					$manifest.process_completed_at_utc = $completedAt
					$manifest.collection_status = if ($outputLimit) { 'output_limit' } else { 'capturing' }
				}
			}
		} catch {
			$manifest.process_status = 'unknown'
			$manifest.collection_status = 'interrupted'
		}
	} elseif ($manifest.process_status -eq 'launching') {
		$manifest.process_status = 'unknown'
		$manifest.collection_status = 'interrupted'
	} elseif ($manifest.process_status -eq 'completed') {
		$manifest.collection_status = 'capturing'
	} else {
		$manifest.collection_status = 'interrupted'
	}
	Write-Manifest $manifestPath $manifest
	Complete-EvidenceDirectory $Directory $manifest ($manifest.collection_status -eq 'interrupted')
	if ($manifest.collection_status -eq 'complete') { return [int]0 }
	return 1
}

try {
	if ($MaximumStdoutBytes -lt 1 -or $MaximumStderrBytes -lt 1) { throw 'invalid_output_limit' }
	if ($RecoverEvidenceDirectory) {
		$script:stage = 'recovery'
		$recoveryPath = [System.IO.Path]::GetFullPath($RecoverEvidenceDirectory)
		$recoveryCode = Recover-Evidence $recoveryPath
		[Console]::Out.WriteLine('evidence recovery finished; inspect manifest.json for process and collection state')
		exit $recoveryCode
	}

	$script:stage = 'resolve_executable'
	$executable = (Resolve-Path -LiteralPath $ExecutablePath).Path
	$script:stage = 'resolve_source'
	$source = (Resolve-Path -LiteralPath $SourceRoot).Path.TrimEnd('\')
	if ([System.IO.Path]::GetExtension($executable) -ine '.exe') { throw 'executable_must_be_built_binary' }
	$script:stage = 'decode_arguments'
	try {
		$argumentJson = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($ArgumentJsonBase64))
		$decodedArguments = ConvertFrom-Json -InputObject $argumentJson
	} catch {
		throw 'arguments_invalid'
	}
	$processArguments = @()
	$script:stage = 'validate_arguments'
	if ($decodedArguments -is [string]) {
		$decodedArguments = @($decodedArguments)
	} elseif ($null -eq $decodedArguments) {
		$decodedArguments = @()
	} elseif ($decodedArguments -isnot [System.Array]) {
		throw 'arguments_must_be_json_array'
	}
	foreach ($argument in $decodedArguments) {
		if ($argument -isnot [string]) { throw 'arguments_must_be_strings' }
		if ($argument -match '[\s"]') { throw 'arguments_must_be_single_tokens' }
		$processArguments += $argument
	}
	$sourcePrefix = $source + '\'
	$script:stage = 'resolve_evidence_directory'
	if ([string]::Equals($EvidenceDirectory, '', [StringComparison]::Ordinal)) {
		$localRoot = Join-Path $env:LOCALAPPDATA 'ReviewProof\Evidence'
		$EvidenceDirectory = Join-Path $localRoot ([Guid]::NewGuid().ToString('N'))
	}
	$evidence = [System.IO.Path]::GetFullPath($EvidenceDirectory)
	if ([string]::Equals($evidence.TrimEnd('\'), $source, [StringComparison]::OrdinalIgnoreCase) -or
		$evidence.StartsWith($sourcePrefix, [StringComparison]::OrdinalIgnoreCase)) {
		throw 'evidence_must_be_outside_source_checkout'
	}
	$script:stage = 'create_evidence_directory'
	if ([System.IO.Directory]::Exists($evidence) -or [System.IO.File]::Exists($evidence)) { throw 'evidence_directory_already_exists' }
	[void][System.IO.Directory]::CreateDirectory($evidence)

	$script:stage = 'source_identity'
	$sourceSHA = (& git -C $source rev-parse HEAD 2>$null | Out-String).Trim()
	if ($LASTEXITCODE -ne 0 -or $sourceSHA -notmatch '^[0-9a-f]{40,64}$') { throw 'source_sha_unavailable' }
	$executableHash = (Get-FileHash -LiteralPath $executable -Algorithm SHA256).Hash.ToLowerInvariant()
	$fileVersion = [System.Diagnostics.FileVersionInfo]::GetVersionInfo($executable).FileVersion
	if ($fileVersion -notmatch '^[A-Za-z0-9.+_-]{1,80}$') { $fileVersion = 'unavailable' }
	$manifestPath = Join-Path $evidence 'manifest.json'
	$manifest = [ordered]@{
		evidence_version = 1
		source_sha = $sourceSHA
		executable_sha256 = $executableHash
		executable_file_version = $fileVersion
		process_status = 'launching'
		process_id = $null
		process_started_at_utc = $null
		process_completed_at_utc = $null
		process_exit_code = $null
		collection_status = 'capturing'
		collection_started_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
		collection_completed_at_utc = $null
		maximum_stdout_bytes = $MaximumStdoutBytes
		maximum_stderr_bytes = $MaximumStderrBytes
		stdout_partial_file = 'stdout.partial'
		stdout_file = 'stdout.bin'
		stderr_raw_partial_file = 'stderr.raw.partial'
		stderr_file = 'stderr.txt'
		stdout_bytes = 0
		stderr_bytes = 0
		sanitized_stderr_lines_omitted = 0
	}
	$script:stage = 'initial_manifest'
	Write-Manifest $manifestPath $manifest

	$stdoutPartial = Join-Path $evidence $manifest.stdout_partial_file
	$stderrRaw = Join-Path $evidence $manifest.stderr_raw_partial_file
	$script:stage = 'process_launch'
	$captureArguments = @(
		[string]$executable, [string]::Join(' ', $processArguments), [string]$source,
		[long]$MaximumStdoutBytes, [long]$MaximumStderrBytes, [string]$stdoutPartial, [string]$stderrRaw)
	$capture = New-Object -TypeName $runnerTypeName -ArgumentList $captureArguments
	$process = $capture.Process
	$processId = [int]$process.Id
	$processStarted = $process.StartTime.ToUniversalTime().ToString('o')
	$manifest.process_id = $processId
	$manifest.process_started_at_utc = $processStarted
	$manifest.process_status = 'running'
	Write-Manifest $manifestPath $manifest

	$script:stage = 'process_wait'
	$outputLimitExceeded = $false
	$outputLimitTerminated = $false
	while (-not $process.HasExited) {
		if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.PumpFailed, 0, 0) -ne 0) {
			try { if (-not $process.HasExited) { $process.Kill() } } catch { }
			[void]$process.WaitForExit()
			throw 'evidence_stream_capture_failed'
		}
		if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.OutputLimitExceeded, 0, 0) -ne 0) {
			$outputLimitExceeded = $true
			if (-not $process.HasExited) {
				$outputLimitTerminated = $true
				try { $process.Kill() } catch { }
			}
			[void]$process.WaitForExit()
			break
		}
		[void]$process.WaitForExit(100)
	}
	[void]$process.WaitForExit()
	try { [System.Threading.Tasks.Task]::WaitAll(@($capture.StandardOutputPump, $capture.StandardErrorPump)) } catch { }
	if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.PumpFailed, 0, 0) -ne 0) { throw 'evidence_stream_capture_failed' }
	if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.OutputLimitExceeded, 0, 0) -ne 0) { $outputLimitExceeded = $true }
	$process.Refresh()
	$completedAt = [DateTimeOffset]::UtcNow.ToString('o')
	$exitCode = [int]$process.ExitCode
	$manifest.process_exit_code = $exitCode
	$manifest.process_completed_at_utc = $completedAt
	$manifest.process_status = if ($outputLimitTerminated) { 'terminated_by_output_limit' } else { 'completed' }
	$manifest.collection_status = if ($outputLimitExceeded) { 'output_limit' } else { 'capturing' }
	Write-Manifest $manifestPath $manifest

	$script:stage = 'finalize_files'
	Complete-EvidenceDirectory $evidence $manifest $false
	[Console]::Out.WriteLine('evidence capture finished; inspect manifest.json for process and collection state')
	if ($manifest.collection_status -eq 'complete') { exit 0 }
	exit 2
} catch {
	if ($null -ne $manifest -and $null -ne $evidence -and [System.IO.Directory]::Exists($evidence)) {
		try {
			if ($null -ne $capture) {
				$failedProcess = $capture.Process
				if (-not $failedProcess.HasExited) {
					try { $failedProcess.Kill() } catch { }
					[void]$failedProcess.WaitForExit()
					$manifest.process_status = 'terminated_by_collector_failure'
				} else {
					[void]$failedProcess.WaitForExit()
					$failedProcess.Refresh()
					$manifest.process_status = 'completed'
					$manifest.process_exit_code = [int]$failedProcess.ExitCode
				}
				$manifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
				try { [System.Threading.Tasks.Task]::WaitAll(@($capture.StandardOutputPump, $capture.StandardErrorPump)) } catch { }
			} elseif ($manifest.process_status -eq 'launching') {
				$manifest.process_status = 'unknown'
			}
			if ($manifest.collection_status -ne 'complete') { $manifest.collection_status = 'interrupted' }
			Complete-EvidenceDirectory $evidence $manifest $true
		} catch {
			try {
				$rawError = Join-Path $evidence ([string]$manifest.stderr_raw_partial_file)
				if ([System.IO.File]::Exists($rawError)) { Remove-Item -LiteralPath $rawError -Force }
			} catch { }
		}
	}
	$exceptionType = [string]$_.Exception.GetType().Name
	if ($exceptionType -notmatch '^[A-Za-z]+Exception$') { $exceptionType = 'OperationFailed' }
	[Console]::Error.WriteLine('evidence collection failed at ' + $script:stage + ' (' + $exceptionType + '); inspect the local manifest before retrying')
	exit 1
}
