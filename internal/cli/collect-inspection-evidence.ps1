[CmdletBinding()]
param(
	[Parameter(Mandatory = $true)][string]$ExecutablePath,
	[Parameter(Mandatory = $true)][string]$SourceRoot,
	[string]$EvidenceDirectory,
	[string]$ArgumentJsonBase64 = 'W10=',
	[string]$RecoverEvidenceDirectory,
	[long]$MaximumStdoutBytes = 8388608,
	[long]$MaximumStderrBytes = 32768,
	[ValidateRange(0, 30000)][int]$RecoveryWaitMilliseconds = 5000,
	[ValidateRange(1, 90000)][int]$CaptureTimeoutMilliseconds = 90000,
	[ValidateRange(1, 5000)][int]$TerminationGraceMilliseconds = 5000,
	[ValidateRange(1, 5000)][int]$PostExitDrainMilliseconds = 5000
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$script:maximumManifestBytes = 65536
$script:maximumStdoutLimit = 8388608
$script:maximumStderrLimit = 32768
$script:stdoutPartialName = 'stdout.partial'
$script:stdoutFinalName = 'stdout.bin'
$script:stderrRawName = 'stderr.raw.partial'
$script:stderrFinalName = 'stderr.txt'
$script:manifestName = 'manifest.json'
$script:manifestTempName = 'manifest.json.tmp'
$script:manifestPreviousName = 'manifest.json.prev'
$script:stage = 'parameters'
$manifest = $null
$capture = $null
$process = $null
$evidence = $null
$script:lockHandle = $null
$script:captureClock = $null
$script:terminationDeadlineMilliseconds = $null
$script:drainDeadlineMilliseconds = $null
$script:collectorLifecycleFailed = $false
$collectorTerminatedProcess = $false

$runnerTypeName = 'ReviewProofEvidence.CapturedProcess'
$loadedRunnerTypes = Add-Type -PassThru -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Microsoft.Win32.SafeHandles;

namespace ReviewProofEvidence {
	public static class PathSafety {
		[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
		private static extern SafeFileHandle CreateFile(string name, uint access, uint share, IntPtr security,
			uint creation, uint flags, IntPtr template);
		[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
		private static extern uint GetFinalPathNameByHandle(SafeFileHandle handle, StringBuilder path, uint length, uint flags);
		public static string ResolveFinalPath(string path) {
			using (var handle = CreateFile(path, 0, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
				if (handle.IsInvalid) throw new Win32Exception(Marshal.GetLastWin32Error());
				var buffer = new StringBuilder(32768);
				var length = GetFinalPathNameByHandle(handle, buffer, (uint)buffer.Capacity, 0);
				if (length == 0 || length >= buffer.Capacity) throw new Win32Exception(Marshal.GetLastWin32Error());
				var resolved = buffer.ToString();
				if (resolved.StartsWith("\\\\?\\UNC\\", StringComparison.OrdinalIgnoreCase)) return "\\\\" + resolved.Substring(8);
				if (resolved.StartsWith("\\\\?\\", StringComparison.OrdinalIgnoreCase)) return resolved.Substring(4);
				return resolved;
			}
		}
	}

	public sealed class CapturedProcess {
		private readonly object streamGate = new object();
		private Stream stdoutDestination;
		private Stream stderrDestination;
		private int pumpsAbandoned;
		public Process Process { get; private set; }
		public Task StandardOutputPump { get; private set; }
		public Task StandardErrorPump { get; private set; }
		public int StdoutStreamComplete;
		public int StderrStreamComplete;
		public int StdoutLimitExceeded;
		public int StderrLimitExceeded;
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
			try {
				stdoutDestination = new FileStream(stdoutPath, FileMode.CreateNew, FileAccess.Write, FileShare.Read,
					8192, FileOptions.Asynchronous);
				stderrDestination = new FileStream(stderrPath, FileMode.CreateNew, FileAccess.Write, FileShare.Read,
					8192, FileOptions.Asynchronous);
				var stdoutOutput = stdoutDestination;
				var stderrOutput = stderrDestination;
				StandardOutputPump = Task.Run(() => CopyBounded(Process.StandardOutput.BaseStream, stdoutOutput,
					maximumStdoutBytes, this, false));
				StandardErrorPump = Task.Run(() => CopyBounded(Process.StandardError.BaseStream, stderrOutput,
					maximumStderrBytes, this, true));
			} catch {
				AbandonPumps();
				try { if (!Process.HasExited) Process.Kill(); } catch { }
				Process.Dispose();
				throw;
			}
		}

		private static async Task CopyBounded(Stream input, Stream output, long maximumBytes, CapturedProcess owner, bool isError) {
			try {
				var buffer = new byte[8192];
				long written = 0;
				int read;
				while ((read = await input.ReadAsync(buffer, 0, buffer.Length).ConfigureAwait(false)) > 0) {
					if (Volatile.Read(ref owner.pumpsAbandoned) != 0) return;
					long remaining = maximumBytes - written;
					int keep = remaining <= 0 ? 0 : (int)Math.Min((long)read, remaining);
					lock (owner.streamGate) {
						if (owner.pumpsAbandoned != 0) return;
						if (keep > 0) {
							output.Write(buffer, 0, keep);
							written += keep;
						}
						if (keep < read) {
							if (isError) Interlocked.Exchange(ref owner.StderrLimitExceeded, 1);
							else Interlocked.Exchange(ref owner.StdoutLimitExceeded, 1);
						}
					}
				}
				lock (owner.streamGate) {
					if (owner.pumpsAbandoned != 0) return;
					((FileStream)output).Flush(true);
					output.Dispose();
					if (isError) owner.stderrDestination = null;
					else owner.stdoutDestination = null;
				}
				if (isError) Interlocked.Exchange(ref owner.StderrStreamComplete, 1);
				else Interlocked.Exchange(ref owner.StdoutStreamComplete, 1);
			} catch {
				if (Volatile.Read(ref owner.pumpsAbandoned) == 0) {
					Interlocked.Exchange(ref owner.PumpFailed, 1);
					owner.AbandonPumps();
				}
			}
		}

		public void AbandonPumps() {
			Stream stdout;
			Stream stderr;
			lock (streamGate) {
				if (Interlocked.Exchange(ref pumpsAbandoned, 1) != 0) return;
				stdout = stdoutDestination;
				stderr = stderrDestination;
				stdoutDestination = null;
				stderrDestination = null;
				try { if (stdout != null) stdout.Dispose(); } catch { }
				try { if (stderr != null) stderr.Dispose(); } catch { }
			}
			try { Process.StandardOutput.BaseStream.Dispose(); } catch { }
			try { Process.StandardError.BaseStream.Dispose(); } catch { }
		}
	}
}
'@
$script:processRunnerType = $loadedRunnerTypes | Where-Object { $_.FullName -ceq $runnerTypeName } | Select-Object -First 1
if ($null -eq $script:processRunnerType) { throw 'evidence_process_runner_unavailable' }

function Assert-NoReparsePath([string]$Path) {
	$fullPath = [System.IO.Path]::GetFullPath($Path)
	if ([System.IO.File]::Exists($fullPath) -or [System.IO.Directory]::Exists($fullPath)) {
		$attributes = [System.IO.File]::GetAttributes($fullPath)
		if (($attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw 'evidence_path_contains_reparse_point' }
	}
}

function Get-ResolvedFinalPath([string]$Path) {
	$current = [System.IO.Path]::GetFullPath($Path)
	$remaining = [System.Collections.Generic.List[string]]::new()
	while (-not [System.IO.File]::Exists($current) -and -not [System.IO.Directory]::Exists($current)) {
		$name = [System.IO.Path]::GetFileName($current)
		$parent = [System.IO.Path]::GetDirectoryName($current)
		if ([string]::IsNullOrEmpty($name) -or [string]::IsNullOrEmpty($parent)) { throw 'evidence_path_could_not_be_resolved' }
		$remaining.Insert(0, $name)
		$current = $parent
	}
	$resolved = [ReviewProofEvidence.PathSafety]::ResolveFinalPath($current)
	foreach ($part in $remaining) { $resolved = Join-Path $resolved $part }
	return [System.IO.Path]::GetFullPath($resolved)
}

function Assert-OutsideSource([string]$EvidencePath, [string]$SourcePath) {
	$normalizedEvidence = (Get-ResolvedFinalPath $EvidencePath).TrimEnd('\')
	$normalizedSource = (Get-ResolvedFinalPath $SourcePath).TrimEnd('\')
	$sourcePrefix = $normalizedSource + '\'
	if ([string]::Equals($normalizedEvidence, $normalizedSource, [StringComparison]::OrdinalIgnoreCase) -or
		$normalizedEvidence.StartsWith($sourcePrefix, [StringComparison]::OrdinalIgnoreCase)) {
		throw 'evidence_must_be_outside_source_checkout'
	}
	return $normalizedEvidence
}

function Acquire-EvidenceLock([string]$Directory) {
	$lockPath = Join-Path $Directory '.evidence.lock'
	Assert-NoReparsePath $lockPath
	try {
		$script:lockHandle = [System.IO.File]::Open($lockPath, [System.IO.FileMode]::OpenOrCreate,
			[System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
	} catch {
		throw 'evidence_lock_unavailable'
	}
}

function Write-Manifest([string]$Directory, [object]$Manifest) {
	$path = Join-Path $Directory $script:manifestName
	$temp = Join-Path $Directory $script:manifestTempName
	$previous = Join-Path $Directory $script:manifestPreviousName
	$script:stage = 'manifest_serialize'
	$json = ConvertTo-Json -InputObject $Manifest -Depth 6
	$bytes = $script:utf8NoBom.GetBytes($json + "`n")
	if ($bytes.Length -gt $script:maximumManifestBytes) { throw 'manifest_too_large' }
	$script:stage = 'manifest_write'
	Assert-NoReparsePath $path
	Assert-NoReparsePath $temp
	Assert-NoReparsePath $previous
	$script:stage = 'manifest_temp_open'
	$stream = [System.IO.File]::Open($temp, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
	try {
		$script:stage = 'manifest_temp_flush'
		$stream.Write($bytes, 0, $bytes.Length)
		$stream.Flush($true)
	} finally {
		$stream.Dispose()
	}
	$script:stage = 'manifest_atomic_replace'
	if ([System.IO.File]::Exists($path)) {
		[System.IO.File]::Replace($temp, $path, $previous, $true)
	} else {
		[System.IO.File]::Move($temp, $path)
	}
}

function Restore-PreviousManifest([string]$Directory) {
	$path = Join-Path $Directory $script:manifestName
	$temp = Join-Path $Directory $script:manifestTempName
	$previous = Join-Path $Directory $script:manifestPreviousName
	$rollback = Join-Path $Directory 'manifest.json.restore-backup'
	Assert-NoReparsePath $path
	Assert-NoReparsePath $temp
	Assert-NoReparsePath $previous
	Assert-NoReparsePath $rollback
	$bytes = [System.IO.File]::ReadAllBytes($previous)
	if ($bytes.Length -gt $script:maximumManifestBytes) { throw 'manifest_too_large' }
	$stream = [System.IO.File]::Open($temp, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
	try {
		$stream.Write($bytes, 0, $bytes.Length)
		$stream.Flush($true)
	} finally {
		$stream.Dispose()
	}
	if ([System.IO.File]::Exists($path)) {
		if ([System.IO.File]::Exists($rollback)) { Remove-Item -LiteralPath $rollback -Force }
		[System.IO.File]::Replace($temp, $path, $rollback, $true)
		try { if ([System.IO.File]::Exists($rollback)) { Remove-Item -LiteralPath $rollback -Force } } catch { }
	} else {
		[System.IO.File]::Move($temp, $path)
	}
}

function Get-FileLength([string]$Path) {
	Assert-NoReparsePath $Path
	if (-not [System.IO.File]::Exists($Path)) { return [long]0 }
	return [long](Get-Item -LiteralPath $Path).Length
}

function Wait-ProcessUntil([System.Diagnostics.Process]$Target, [System.Diagnostics.Stopwatch]$Clock, [long]$DeadlineMilliseconds) {
	while ($true) {
		try { if ($Target.HasExited) { return $true } } catch { return $false }
		$remaining = $DeadlineMilliseconds - $Clock.ElapsedMilliseconds
		if ($remaining -le 0) { return $false }
		$waitMilliseconds = [int][Math]::Min(100, [Math]::Max(1, $remaining))
		try { if ($Target.WaitForExit($waitMilliseconds)) { return $true } } catch { return $false }
	}
}

function Test-PumpsComplete([object]$Capture) {
	return $null -ne $Capture.StandardOutputPump -and $Capture.StandardOutputPump.IsCompleted -and
		$null -ne $Capture.StandardErrorPump -and $Capture.StandardErrorPump.IsCompleted
}

function Wait-PumpsUntil([object]$Capture, [System.Diagnostics.Stopwatch]$Clock, [long]$DeadlineMilliseconds) {
	$pumps = [System.Threading.Tasks.Task[]]@($Capture.StandardOutputPump, $Capture.StandardErrorPump)
	while ($true) {
		$remaining = $DeadlineMilliseconds - $Clock.ElapsedMilliseconds
		if ($remaining -le 0) { return $false }
		if (Test-PumpsComplete $Capture) { return ($Clock.ElapsedMilliseconds -lt $DeadlineMilliseconds) }
		$waitMilliseconds = [int][Math]::Min(100, [Math]::Max(1, $remaining))
		try { [void][System.Threading.Tasks.Task]::WaitAll($pumps, $waitMilliseconds) } catch { return $false }
	}
}

function Set-CollectorLifecycleFailure([object]$Manifest) {
	$script:collectorLifecycleFailed = $true
	if ($null -ne $Manifest -and $Manifest.PSObject.Properties['collector_lifecycle_failed']) {
		$Manifest.collector_lifecycle_failed = $true
	}
}

function Test-CollectorLifecycleFailure([object]$Manifest) {
	$property = $Manifest.PSObject.Properties['collector_lifecycle_failed']
	return $null -ne $property -and $property.Value -is [bool] -and $property.Value
}

function Limit-File([string]$Path, [long]$MaximumBytes) {
	Assert-NoReparsePath $Path
	if (-not [System.IO.File]::Exists($Path)) { return $false }
	$stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Write, [System.IO.FileShare]::Read)
	try {
		if ($stream.Length -gt $MaximumBytes) {
			$stream.SetLength($MaximumBytes)
			return $true
		}
	} finally {
		$stream.Dispose()
	}
	return $false
}

function Test-SafeDiagnosticLine([string]$Line) {
	$plain = @(
		'inspection setup failed', 'inspection canceled', 'inspection deadline exceeded',
		'GitHub CLI was not found', 'GitHub CLI executable could not be safely resolved',
		'GitHub CLI authentication was canceled', 'GitHub CLI authentication timed out',
		'GitHub CLI authentication failed', 'GitHub CLI did not provide a usable credential',
		'GitHub authentication failed',
		'inspection failed; no report produced', 'public visibility could not be confirmed; no report produced',
		'final pull request head could not be confirmed; no report produced',
		'final pull request identity was inconsistent; no report produced',
		'inspection report could not be prepared', 'report output failed'
	)
	if ($plain -ccontains $Line) { return $true }
	$baseMessage = '(GitHub authentication is unavailable|GitHub rejected authentication|GitHub denied permission for the request|the requested GitHub resource was not found or is hidden|GitHub rate limit prevented the request|a transient GitHub transport failure prevented the request|the GitHub API version is unsupported|GitHub returned an invalid response|an inspection resource limit was reached|inspection canceled|inspection deadline exceeded|a GitHub request failed a transport security check|a GitHub request could not be formed safely)'
	$operation = '(repository lookup|pull request lookup|review comment collection|commit comparison|file content lookup|Git commit lookup|Git tree lookup|Git blob lookup|review thread collection|thread reply collection|invocation budget)'
	$requestSuffix = '( \(HTTP [1-5][0-9]{2}(, [0-9]{1,3} retries)?\)| \([0-9]{1,3} retries\))?'
	if ($Line -cmatch ('^' + $baseMessage + '( during ' + $operation + ')?' + $requestSuffix + '$')) { return $true }
	$recordInvariant = '(record_definitive_reason_incompatible|record_coverage_state_invalid|record_coverage_reasons_invalid|record_forbidden_visibility_reason|record_incomplete_replies_without_limitation|record_incomplete_range_without_reason|record_unknown_classification_without_reason|record_missing_unsupported_anchor_reason|record_definitive_without_complete_range_coverage|record_rename_removal_coverage_inconsistent|record_missing_rename_removal_reason|record_comparison_truncation_reason_invalid|record_head_consistency_reason_missing)'
	$class = '(range_overlap_observed|adjacent_insertion_observed|change_elsewhere_in_file|file_unchanged|file_renamed|file_removed|unknown)'
	$reason = '(missing_original_commit|unsupported_anchor_side|unsupported_subject|invalid_anchor_range|diverged_history|baseline_unavailable|patch_missing|patch_mismatch|comparison_truncated|permission_denied|rate_limited|head_changed|head_recheck_failed|incomplete_threads|incomplete_comments|unmatched_comment|identity_conflict|binary_or_unsupported_encoding|not_found_or_hidden|limit_exceeded|invalid_response|transient_failure|api_version_unsupported|unsupported_rename|unsupported_file_type|file_removed|missing_author|unknown_visibility)'
	$recordPattern = '^diagnostic stage=report_validation invariant=(?<id>' + $recordInvariant + ') record=(?<ordinal>[1-9][0-9]{0,2}|overflow|invalid)(?: class=(?<class>' + $class + '))?(?: reason=(?<reason>' + $reason + '))?$'
	if ($Line -cmatch $recordPattern) {
		$id = $Matches['id']
		$recordClass = [string]$Matches['class']
		$recordReason = [string]$Matches['reason']
		if ($id -in @('record_definitive_reason_incompatible','record_missing_unsupported_anchor_reason',
			'record_missing_rename_removal_reason','record_comparison_truncation_reason_invalid','record_head_consistency_reason_missing') -and
			[string]::IsNullOrEmpty($recordReason)) { return $false }
		if ($id -in @('record_unknown_classification_without_reason','record_missing_unsupported_anchor_reason',
			'record_definitive_without_complete_range_coverage','record_definitive_reason_incompatible',
			'record_missing_rename_removal_reason','record_comparison_truncation_reason_invalid',
			'record_head_consistency_reason_missing') -and [string]::IsNullOrEmpty($recordClass)) { return $false }
		if ($id -in @('record_unknown_classification_without_reason','record_missing_unsupported_anchor_reason',
			'record_head_consistency_reason_missing') -and $recordClass -cne 'unknown') { return $false }
		if ($id -in @('record_rename_removal_coverage_inconsistent','record_missing_rename_removal_reason') -and
			$recordClass -cnotin @('file_renamed','file_removed')) { return $false }
		if ($id -eq 'record_comparison_truncation_reason_invalid' -and $recordReason -cne 'comparison_truncated') { return $false }
		if ($id -eq 'record_head_consistency_reason_missing' -and $recordReason -cnotin @('head_changed','head_recheck_failed')) { return $false }
		return $true
	}
	$invariant = '(report_input_not_reportable|report_mapping_failed|record_mapping_failed|collection_reason_mapping_failed|report_validation_failed|serialization_failed|human_rendering_failed|output_writer_failed)'
	return $Line -cmatch ('^diagnostic stage=(report_input|report_mapping|record_mapping|collection_reason_mapping|report_validation|serialization|human_rendering|output_writer) invariant=' + $invariant + '$')
}

function Get-FileSHA256([string]$Path) {
	Assert-NoReparsePath $Path
	if (-not [System.IO.File]::Exists($Path)) { return $null }
	return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function New-SanitizedText([string[]]$Lines, [long]$MaximumBytes) {
	$builder = [System.Text.StringBuilder]::new()
	$written = 0
	$omitted = 0
	foreach ($line in $Lines) {
		if (-not (Test-SafeDiagnosticLine $line)) { $omitted++; continue }
		$encoded = $script:utf8NoBom.GetBytes($line + "`n")
		if ($written + $encoded.Length -gt $MaximumBytes) { $omitted++; continue }
		[void]$builder.Append($line).Append("`n")
		$written += $encoded.Length
	}
	return [pscustomobject]@{ Text = $builder.ToString(); Omitted = $omitted }
}

function Write-AtomicStderr([string]$Directory, [string]$Text) {
	$final = Join-Path $Directory $script:stderrFinalName
	$temp = Join-Path $Directory 'stderr.txt.tmp'
	Assert-NoReparsePath $final
	Assert-NoReparsePath $temp
	if ([System.IO.File]::Exists($final)) { return $false }
	$bytes = $script:utf8NoBom.GetBytes($Text)
	$stream = [System.IO.File]::Open($temp, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
	try {
		$stream.Write($bytes, 0, $bytes.Length)
		$stream.Flush($true)
	} finally {
		$stream.Dispose()
	}
	if ([System.IO.File]::Exists($final)) {
		Remove-Item -LiteralPath $temp -Force
		return $false
	}
	[System.IO.File]::Move($temp, $final)
	return $true
}

function Write-EmptyFinal([string]$Path) {
	Assert-NoReparsePath $Path
	if ([System.IO.File]::Exists($Path)) { return $false }
	$stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::CreateNew, [System.IO.FileAccess]::Write, [System.IO.FileShare]::Read)
	try { $stream.Flush($true) } finally { $stream.Dispose() }
	return $true
}

function Complete-EvidenceDirectory([string]$Directory, [object]$Manifest) {
	$stdoutPartial = Join-Path $Directory $script:stdoutPartialName
	$stdoutFinal = Join-Path $Directory $script:stdoutFinalName
	$stderrRaw = Join-Path $Directory $script:stderrRawName
	$stderrFinal = Join-Path $Directory $script:stderrFinalName
	foreach ($path in @($stdoutPartial, $stdoutFinal, $stderrRaw, $stderrFinal)) { Assert-NoReparsePath $path }

	$stdoutWasTooLarge = Limit-File $stdoutPartial ([long]$Manifest.maximum_stdout_bytes)
	$stderrWasTooLarge = Limit-File $stderrRaw ([long]$Manifest.maximum_stderr_bytes)
	if ($stdoutWasTooLarge) { $Manifest.stdout_limit_exceeded = $true }
	if ($stderrWasTooLarge) { $Manifest.stderr_limit_exceeded = $true }
	if ($Manifest.stdout_limit_exceeded -or $Manifest.stderr_limit_exceeded -or $Manifest.output_limit_terminated -or
		$Manifest.collection_status -eq 'output_limit') {
		$Manifest.collection_status = 'output_limit'
	}

	$stdoutFinalized = $false
	$partialExists = [System.IO.File]::Exists($stdoutPartial)
	$finalExists = [System.IO.File]::Exists($stdoutFinal)
	$stdoutCapturePath = if ($partialExists) { $stdoutPartial } elseif ($finalExists) { $stdoutFinal } else { $null }
	if ($Manifest.stdout_stream_complete -and $null -ne $stdoutCapturePath -and
		[long]$Manifest.stdout_stream_bytes -ne (Get-FileLength $stdoutCapturePath)) {
		$Manifest.stdout_stream_complete = $false
	}
	if ($finalExists -and (Get-FileLength $stdoutFinal) -le [long]$Manifest.maximum_stdout_bytes) {
		$finalHash = Get-FileSHA256 $stdoutFinal
		if ($partialExists) {
			if ((Get-FileSHA256 $stdoutPartial) -ceq $finalHash) {
				Remove-Item -LiteralPath $stdoutPartial -Force
				$stdoutFinalized = $true
			}
		} elseif ($Manifest.stdout_finalized -and $Manifest.stdout_sha256 -ceq $finalHash) {
			$stdoutFinalized = $true
		} elseif ($Manifest.stdout_stream_complete -and [long]$Manifest.stdout_stream_bytes -eq (Get-FileLength $stdoutFinal)) {
			$stdoutFinalized = $true
		} elseif ($Manifest.evidence_version -eq 1 -and $Manifest.collection_status -eq 'complete' -and
			[long]$Manifest.stdout_bytes -eq (Get-FileLength $stdoutFinal)) {
			$stdoutFinalized = $true
		}
	} elseif (-not $finalExists -and $partialExists) {
		[System.IO.File]::Move($stdoutPartial, $stdoutFinal)
		$stdoutFinalized = $true
	} elseif (-not $finalExists -and -not $partialExists -and $Manifest.stdout_stream_complete -and
		[long]$Manifest.stdout_stream_bytes -eq 0) {
		$stdoutFinalized = Write-EmptyFinal $stdoutFinal
	}
	if ($stdoutFinalized) {
		$Manifest.stdout_finalized = $true
		$Manifest.stdout_bytes = Get-FileLength $stdoutFinal
		$Manifest.stdout_sha256 = Get-FileSHA256 $stdoutFinal
		$Manifest.finalization_stage = 'stdout_finalized'
		Write-Manifest $Directory $Manifest
	} else {
		$Manifest.stdout_finalized = $false
	}

	$stderrSafe = $false
	$rawExists = [System.IO.File]::Exists($stderrRaw)
	$stderrExists = [System.IO.File]::Exists($stderrFinal)
	$omitted = [int]$Manifest.sanitized_stderr_lines_omitted
	if ($rawExists) {
		if ($Manifest.stderr_stream_complete -and [long]$Manifest.stderr_stream_bytes -ne (Get-FileLength $stderrRaw)) {
			$Manifest.stderr_stream_complete = $false
		}
		$rawCandidate = New-SanitizedText ([System.IO.File]::ReadAllLines($stderrRaw, $script:utf8NoBom)) ([long]$Manifest.maximum_stderr_bytes)
		$omitted = $rawCandidate.Omitted
		if (-not $stderrExists) {
			if (Write-AtomicStderr $Directory $rawCandidate.Text) { $stderrExists = $true }
		}
		if ($stderrExists -and [System.IO.File]::ReadAllText($stderrFinal, $script:utf8NoBom) -ceq $rawCandidate.Text) {
			$stderrSafe = $true
			$Manifest.stderr_sanitized = $true
			$Manifest.stderr_raw_removed = $false
			$Manifest.stderr_bytes = Get-FileLength $stderrFinal
			$Manifest.stderr_sha256 = Get-FileSHA256 $stderrFinal
			$Manifest.sanitized_stderr_lines_omitted = $omitted
			$Manifest.finalization_stage = 'stderr_sanitized'
			Write-Manifest $Directory $Manifest
			Remove-Item -LiteralPath $stderrRaw -Force
			$Manifest.stderr_raw_removed = $true
			$Manifest.finalization_stage = 'stderr_raw_removed'
			Write-Manifest $Directory $Manifest
		}
	} elseif ($stderrExists -and (Get-FileLength $stderrFinal) -le [long]$Manifest.maximum_stderr_bytes) {
		$existingCandidate = New-SanitizedText ([System.IO.File]::ReadAllLines($stderrFinal, $script:utf8NoBom)) ([long]$Manifest.maximum_stderr_bytes)
		$existingText = [System.IO.File]::ReadAllText($stderrFinal, $script:utf8NoBom)
		$existingLength = Get-FileLength $stderrFinal
		$existingHash = Get-FileSHA256 $stderrFinal
		$alreadyFinalized = $Manifest.stderr_sanitized -and $Manifest.stderr_raw_removed -and
			[long]$Manifest.stderr_bytes -eq $existingLength -and $Manifest.stderr_sha256 -ceq $existingHash
		if ($existingText -ceq $existingCandidate.Text -and
			((([string]$Manifest.stderr_sha256) -eq '') -or $Manifest.stderr_sha256 -ceq $existingHash)) {
			$stderrSafe = $true
			if (-not $alreadyFinalized) {
				$Manifest.stderr_sanitized = $true
				$Manifest.stderr_raw_removed = $true
				$Manifest.stderr_bytes = $existingLength
				$Manifest.stderr_sha256 = $existingHash
				$Manifest.sanitized_stderr_lines_omitted = $existingCandidate.Omitted
			}
		}
	} elseif (-not $stderrExists -and $Manifest.stderr_stream_complete -and [long]$Manifest.stderr_stream_bytes -eq 0) {
		if (Write-EmptyFinal $stderrFinal) {
			$stderrSafe = $true
			$Manifest.stderr_sanitized = $true
			$Manifest.stderr_raw_removed = $true
			$Manifest.stderr_bytes = 0
			$Manifest.stderr_sha256 = Get-FileSHA256 $stderrFinal
			$Manifest.sanitized_stderr_lines_omitted = 0
		}
	}
	if ($stderrSafe) {
		$Manifest.finalization_stage = 'stderr_raw_removed'
		Write-Manifest $Directory $Manifest
	}

	$complete = -not (Test-CollectorLifecycleFailure $Manifest) -and
		$Manifest.process_status -eq 'completed' -and $null -ne $Manifest.process_exit_code -and
		$Manifest.stdout_stream_complete -and $Manifest.stderr_stream_complete -and
		-not $Manifest.stdout_limit_exceeded -and -not $Manifest.stderr_limit_exceeded -and
		-not $Manifest.output_limit_terminated -and $Manifest.stdout_finalized -and $stderrSafe -and
		$Manifest.stderr_sanitized -and $Manifest.stderr_raw_removed -and -not [System.IO.File]::Exists($stderrRaw)
	if ($Manifest.collection_status -eq 'output_limit') {
		$Manifest.collection_completed_at_utc = $null
	} elseif ($complete) {
		$Manifest.collection_status = 'complete'
		$Manifest.collection_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
		$Manifest.finalization_stage = 'complete'
	} else {
		$Manifest.collection_status = 'interrupted'
		$Manifest.collection_completed_at_utc = $null
	}
	Write-Manifest $Directory $Manifest
}

function Test-IntegerRange([object]$Value, [long]$Minimum, [long]$Maximum) {
	if ($Value -isnot [byte] -and $Value -isnot [int16] -and $Value -isnot [int] -and
		$Value -isnot [long] -and $Value -isnot [uint16] -and $Value -isnot [uint32] -and $Value -isnot [uint64]) { return $false }
	try { $number = [long]$Value } catch { return $false }
	return $number -ge $Minimum -and $number -le $Maximum
}

function Test-ManifestTimestamp([object]$Value, [bool]$AllowNull) {
	if ($null -eq $Value) { return $AllowNull }
	try {
		[void][DateTimeOffset]::Parse([string]$Value, [System.Globalization.CultureInfo]::InvariantCulture,
			[System.Globalization.DateTimeStyles]::RoundtripKind)
		return $true
	} catch { return $false }
}

function Test-ValidManifest([object]$Manifest) {
	if ($null -eq $Manifest -or $Manifest -isnot [System.Management.Automation.PSCustomObject]) { return $false }
	$common = @('evidence_version','source_sha','executable_sha256','executable_file_version','process_status','process_id',
		'process_started_at_utc','process_completed_at_utc','process_exit_code','collection_status','collection_started_at_utc',
		'collection_completed_at_utc','maximum_stdout_bytes','maximum_stderr_bytes','stdout_partial_file','stdout_file',
		'stderr_raw_partial_file','stderr_file','stdout_bytes','stderr_bytes','sanitized_stderr_lines_omitted')
	$v2 = @('stdout_stream_complete','stderr_stream_complete','stdout_stream_bytes','stderr_stream_bytes','stdout_limit_exceeded',
		'stderr_limit_exceeded','output_limit_terminated','stdout_finalized','stderr_sanitized','stderr_raw_removed',
		'stdout_sha256','stderr_sha256','finalization_stage')
	$names = @($Manifest.PSObject.Properties | ForEach-Object { $_.Name })
	foreach ($name in $common) { if ($names -cnotcontains $name) { return $false } }
	if (-not (Test-IntegerRange $Manifest.evidence_version 1 2)) { return $false }
	$version = [int]$Manifest.evidence_version
	$allowed = $common
	if ($version -eq 2) {
		$allowed += $v2
		foreach ($name in $v2) { if ($names -cnotcontains $name) { return $false } }
		$allowed += 'collector_lifecycle_failed'
		if ($names -ccontains 'collector_lifecycle_failed' -and $Manifest.collector_lifecycle_failed -isnot [bool]) { return $false }
	}
	foreach ($name in $names) { if ($allowed -cnotcontains $name) { return $false } }
	if ($Manifest.stdout_partial_file -cne $script:stdoutPartialName -or $Manifest.stdout_file -cne $script:stdoutFinalName -or
		$Manifest.stderr_raw_partial_file -cne $script:stderrRawName -or $Manifest.stderr_file -cne $script:stderrFinalName) { return $false }
	if ($Manifest.process_status -cnotin @('launching','running','completed','terminated_by_output_limit','terminated_by_collector_failure','unknown')) { return $false }
	if ($Manifest.collection_status -cnotin @('capturing','output_limit','interrupted','complete')) { return $false }
	if (-not (Test-IntegerRange $Manifest.maximum_stdout_bytes 1 $script:maximumStdoutLimit) -or
		-not (Test-IntegerRange $Manifest.maximum_stderr_bytes 1 $script:maximumStderrLimit)) { return $false }
	if (-not (Test-IntegerRange $Manifest.stdout_bytes 0 ([long]$Manifest.maximum_stdout_bytes)) -or
		-not (Test-IntegerRange $Manifest.stderr_bytes 0 ([long]$Manifest.maximum_stderr_bytes)) -or
		-not (Test-IntegerRange $Manifest.sanitized_stderr_lines_omitted 0 1000000)) { return $false }
	if ($null -ne $Manifest.process_id -and -not (Test-IntegerRange $Manifest.process_id 1 2147483647)) { return $false }
	if ($null -ne $Manifest.process_exit_code -and -not (Test-IntegerRange $Manifest.process_exit_code -2147483648 2147483647)) { return $false }
	if ($Manifest.process_status -in @('completed','terminated_by_output_limit','terminated_by_collector_failure') -and $null -eq $Manifest.process_exit_code) { return $false }
	if (-not (Test-ManifestTimestamp $Manifest.collection_started_at_utc $false) -or
		-not (Test-ManifestTimestamp $Manifest.collection_completed_at_utc $true) -or
		-not (Test-ManifestTimestamp $Manifest.process_started_at_utc $true) -or
		-not (Test-ManifestTimestamp $Manifest.process_completed_at_utc $true)) { return $false }
	if ($null -ne $Manifest.source_sha -and [string]$Manifest.source_sha -notmatch '^[0-9a-f]{40,64}$') { return $false }
	if ($null -ne $Manifest.executable_sha256 -and [string]$Manifest.executable_sha256 -notmatch '^[0-9a-f]{64}$') { return $false }
	if ([string]$Manifest.executable_file_version -notmatch '^(unavailable|[A-Za-z0-9.+_-]{1,80})$') { return $false }
	if ($version -eq 2) {
		foreach ($name in @('stdout_stream_complete','stderr_stream_complete','stdout_limit_exceeded','stderr_limit_exceeded',
			'output_limit_terminated','stdout_finalized','stderr_sanitized','stderr_raw_removed')) {
			if ($Manifest.$name -isnot [bool]) { return $false }
		}
		if (-not (Test-IntegerRange $Manifest.stdout_stream_bytes 0 ([long]$Manifest.maximum_stdout_bytes)) -or
			-not (Test-IntegerRange $Manifest.stderr_stream_bytes 0 ([long]$Manifest.maximum_stderr_bytes))) { return $false }
		foreach ($name in @('stdout_sha256','stderr_sha256')) {
			if ($null -ne $Manifest.$name -and [string]$Manifest.$name -notmatch '^[0-9a-f]{64}$') { return $false }
		}
		if ($Manifest.finalization_stage -cnotin @('pending','stdout_finalized','stderr_sanitized','stderr_raw_removed','complete')) { return $false }
		if ($Manifest.collection_status -eq 'output_limit' -and -not $Manifest.stdout_limit_exceeded -and
			-not $Manifest.stderr_limit_exceeded -and -not $Manifest.output_limit_terminated) { return $false }
	}
	return $true
}

function Read-ManifestCandidate([string]$Path) {
	Assert-NoReparsePath $Path
	if (-not [System.IO.File]::Exists($Path) -or (Get-FileLength $Path) -gt $script:maximumManifestBytes) { return $null }
	try {
		$candidate = [System.IO.File]::ReadAllText($Path, $script:utf8NoBom) | ConvertFrom-Json
		if (Test-ValidManifest $candidate) { return $candidate }
	} catch { }
	return $null
}

function New-EvidenceManifest([object]$SourceSHA, [object]$ExecutableHash, [string]$FileVersion, [long]$StdoutLimit, [long]$StderrLimit) {
	return [pscustomobject][ordered]@{
		evidence_version = 2; source_sha = $SourceSHA; executable_sha256 = $ExecutableHash
		executable_file_version = $FileVersion; process_status = 'launching'; process_id = $null
		process_started_at_utc = $null; process_completed_at_utc = $null; process_exit_code = $null
		collection_status = 'capturing'; collection_started_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
		collection_completed_at_utc = $null; maximum_stdout_bytes = $StdoutLimit; maximum_stderr_bytes = $StderrLimit
		stdout_partial_file = $script:stdoutPartialName; stdout_file = $script:stdoutFinalName
		stderr_raw_partial_file = $script:stderrRawName; stderr_file = $script:stderrFinalName
		stdout_bytes = 0; stderr_bytes = 0; sanitized_stderr_lines_omitted = 0
		stdout_stream_complete = $false; stderr_stream_complete = $false; stdout_stream_bytes = 0; stderr_stream_bytes = 0
		stdout_limit_exceeded = $false; stderr_limit_exceeded = $false; output_limit_terminated = $false
		stdout_finalized = $false; stderr_sanitized = $false; stderr_raw_removed = $false
		stdout_sha256 = $null; stderr_sha256 = $null; finalization_stage = 'pending'; collector_lifecycle_failed = $false
	}
}

function Convert-LegacyManifest([object]$Manifest) {
	$Manifest.evidence_version = 2
	$defaults = [ordered]@{
		stdout_stream_complete = $false; stderr_stream_complete = $false; stdout_stream_bytes = 0; stderr_stream_bytes = 0
		stdout_limit_exceeded = $false; stderr_limit_exceeded = $false
		output_limit_terminated = ($Manifest.collection_status -eq 'output_limit' -or $Manifest.process_status -eq 'terminated_by_output_limit')
		stdout_finalized = $false; stderr_sanitized = $false; stderr_raw_removed = $false
		stdout_sha256 = $null; stderr_sha256 = $null; finalization_stage = 'pending'; collector_lifecycle_failed = $false
	}
	foreach ($name in $defaults.Keys) {
		$Manifest | Add-Member -MemberType NoteProperty -Name $name -Value $defaults[$name] -Force
	}
	return $Manifest
}

function Test-LegacyComplete([string]$Directory, [object]$Manifest) {
	$stdout = Join-Path $Directory $script:stdoutFinalName
	$stderr = Join-Path $Directory $script:stderrFinalName
	$raw = Join-Path $Directory $script:stderrRawName
	foreach ($path in @($stdout, $stderr, $raw)) { Assert-NoReparsePath $path }
	if ($Manifest.process_status -cne 'completed' -or $null -eq $Manifest.process_exit_code -or
		-not [System.IO.File]::Exists($stdout) -or -not [System.IO.File]::Exists($stderr) -or [System.IO.File]::Exists($raw)) { return $false }
	$stdoutLength = Get-FileLength $stdout
	$stderrLength = Get-FileLength $stderr
	if ($stdoutLength -gt $Manifest.maximum_stdout_bytes -or $stderrLength -gt $Manifest.maximum_stderr_bytes -or
		$stdoutLength -ne $Manifest.stdout_bytes -or $stderrLength -ne $Manifest.stderr_bytes) { return $false }
	$stderrText = [System.IO.File]::ReadAllText($stderr, $script:utf8NoBom)
	$clean = New-SanitizedText ([System.IO.File]::ReadAllLines($stderr, $script:utf8NoBom)) ([long]$Manifest.maximum_stderr_bytes)
	return $stderrText -ceq $clean.Text
}

function New-ConservativeManifest {
	$manifest = New-EvidenceManifest $null $null 'unavailable' $script:maximumStdoutLimit $script:maximumStderrLimit
	$manifest.process_status = 'unknown'
	$manifest.collection_status = 'interrupted'
	return $manifest
}

function Recover-Evidence([string]$Directory, [string]$SourcePath, [int]$WaitMilliseconds) {
	if (-not [System.IO.Directory]::Exists($Directory)) { throw 'evidence_directory_missing' }
	$null = Assert-OutsideSource $Directory $SourcePath
	$manifestPath = Join-Path $Directory $script:manifestName
	$previousPath = Join-Path $Directory $script:manifestPreviousName
	$tempPath = Join-Path $Directory $script:manifestTempName
	$manifest = Read-ManifestCandidate $manifestPath
	if ($null -eq $manifest) {
		$manifest = Read-ManifestCandidate $previousPath
		if ($null -ne $manifest) {
			Restore-PreviousManifest $Directory
		} else {
			$manifest = Read-ManifestCandidate $tempPath
			if ($null -ne $manifest) {
				if ([System.IO.File]::Exists($manifestPath)) { Remove-Item -LiteralPath $manifestPath -Force }
				[System.IO.File]::Move($tempPath, $manifestPath)
				if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
				if ($manifest.process_status -in @('launching','running')) { $manifest.process_status = 'unknown' }
				if ($manifest.evidence_version -eq 2) {
					$manifest.stdout_stream_complete = $false
					$manifest.stderr_stream_complete = $false
				}
			} else {
				$manifest = New-ConservativeManifest
			}
		}
	}
	if ($manifest.evidence_version -eq 1) {
		if ($manifest.collection_status -eq 'complete' -and (Test-LegacyComplete $Directory $manifest)) {
			$manifest = Convert-LegacyManifest $manifest
			$manifest.stdout_stream_complete = $true
			$manifest.stderr_stream_complete = $true
			$manifest.stdout_stream_bytes = Get-FileLength (Join-Path $Directory $script:stdoutFinalName)
			$manifest.stderr_stream_bytes = Get-FileLength (Join-Path $Directory $script:stderrFinalName)
			$manifest.stdout_finalized = $true
			$manifest.stderr_sanitized = $true
			$manifest.stderr_raw_removed = $true
			$manifest.stdout_sha256 = Get-FileSHA256 (Join-Path $Directory $script:stdoutFinalName)
			$manifest.stderr_sha256 = Get-FileSHA256 (Join-Path $Directory $script:stderrFinalName)
			$manifest.finalization_stage = 'complete'
			Write-Manifest $Directory $manifest
			return [int]0
		}
		$manifest = Convert-LegacyManifest $manifest
		if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
	}
	$processMayStillBeRunning = $false
	if ($manifest.process_status -eq 'running') {
		if ($null -eq $manifest.process_id -or $null -eq $manifest.process_started_at_utc) {
			$processMayStillBeRunning = $true
			if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
		} else {
			try {
				$process = [System.Diagnostics.Process]::GetProcessById([int]$manifest.process_id)
			} catch [System.ArgumentException] {
				$manifest.process_status = 'unknown'
				$manifest.process_exit_code = $null
				$manifest.process_completed_at_utc = $null
				if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
			} catch {
				$processMayStillBeRunning = $true
				if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
			}
			if ($null -ne $process) {
				try {
					$expectedStart = [DateTimeOffset]::Parse([string]$manifest.process_started_at_utc).UtcDateTime
					if ($process.StartTime.ToUniversalTime().Ticks -ne $expectedStart.Ticks) {
						$manifest.process_status = 'unknown'
						$manifest.process_exit_code = $null
						$manifest.process_completed_at_utc = $null
						if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
					} else {
						if (-not $process.HasExited) { [void]$process.WaitForExit($WaitMilliseconds) }
						if ($process.HasExited) {
							$process.Refresh()
							$manifest.process_status = 'completed'
							$manifest.process_exit_code = [int]$process.ExitCode
							$manifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
							if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
						} else {
							$processMayStillBeRunning = $true
							if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
						}
					}
				} catch {
					$processMayStillBeRunning = $true
					if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
				} finally {
					$process.Dispose()
					$process = $null
				}
			}
		}
	} elseif ($manifest.process_status -eq 'launching') {
		$manifest.process_status = 'unknown'
		if ($manifest.collection_status -ne 'output_limit') { $manifest.collection_status = 'interrupted' }
	} elseif ($manifest.collection_status -ne 'output_limit' -and $manifest.collection_status -ne 'complete') {
		$manifest.collection_status = 'interrupted'
	}
	Write-Manifest $Directory $manifest
	if ($processMayStillBeRunning) {
		if ($manifest.collection_status -eq 'output_limit') { return [int]2 }
		return [int]1
	}
	Complete-EvidenceDirectory $Directory $manifest
	switch ($manifest.collection_status) {
		'complete' { return [int]0 }
		'output_limit' { return [int]2 }
		default { return [int]1 }
	}
}

try {
	if ($MaximumStdoutBytes -lt 1 -or $MaximumStdoutBytes -gt $script:maximumStdoutLimit -or
		$MaximumStderrBytes -lt 1 -or $MaximumStderrBytes -gt $script:maximumStderrLimit) { throw 'invalid_output_limit' }
	$script:stage = 'resolve_source'
	$source = (Resolve-Path -LiteralPath $SourceRoot).Path.TrimEnd('\')
	Assert-NoReparsePath $source
	if ($RecoverEvidenceDirectory) {
		$script:stage = 'recovery'
		$recoveryPath = [System.IO.Path]::GetFullPath($RecoverEvidenceDirectory)
		$evidence = Assert-OutsideSource $recoveryPath $source
		Acquire-EvidenceLock $evidence
		$recoveryCode = Recover-Evidence $evidence $source $RecoveryWaitMilliseconds
		[Console]::Out.WriteLine('evidence recovery finished; inspect manifest.json for process and collection state')
		exit $recoveryCode
	}

	$script:stage = 'resolve_executable'
	$executable = (Resolve-Path -LiteralPath $ExecutablePath).Path
	Assert-NoReparsePath $executable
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
	$script:stage = 'resolve_evidence_directory'
	if ([string]::Equals($EvidenceDirectory, '', [StringComparison]::Ordinal)) {
		$localRoot = Join-Path $env:LOCALAPPDATA 'ReviewProof\Evidence'
		$EvidenceDirectory = Join-Path $localRoot ([Guid]::NewGuid().ToString('N'))
	}
	$evidence = Assert-OutsideSource $EvidenceDirectory $source
	$script:stage = 'create_evidence_directory'
	if ([System.IO.Directory]::Exists($evidence) -or [System.IO.File]::Exists($evidence)) { throw 'evidence_directory_already_exists' }
	[void][System.IO.Directory]::CreateDirectory($evidence)
	Assert-NoReparsePath $evidence
	Acquire-EvidenceLock $evidence

	$script:stage = 'source_identity'
	$sourceSHA = (& git -C $source rev-parse HEAD 2>$null | Out-String).Trim()
	if ($LASTEXITCODE -ne 0 -or $sourceSHA -notmatch '^[0-9a-f]{40,64}$') { throw 'source_sha_unavailable' }
	$executableHash = (Get-FileHash -LiteralPath $executable -Algorithm SHA256).Hash.ToLowerInvariant()
	$fileVersion = [System.Diagnostics.FileVersionInfo]::GetVersionInfo($executable).FileVersion
	if ($fileVersion -notmatch '^[A-Za-z0-9.+_-]{1,80}$') { $fileVersion = 'unavailable' }
	$manifest = New-EvidenceManifest $sourceSHA $executableHash $fileVersion $MaximumStdoutBytes $MaximumStderrBytes
	$script:stage = 'initial_manifest'
	Write-Manifest $evidence $manifest

	$stdoutPartial = Join-Path $evidence $script:stdoutPartialName
	$stderrRaw = Join-Path $evidence $script:stderrRawName
	$script:stage = 'process_launch'
	$captureArguments = @(
		[string]$executable, [string]::Join(' ', $processArguments), [string]$source,
		[long]$MaximumStdoutBytes, [long]$MaximumStderrBytes, [string]$stdoutPartial, [string]$stderrRaw)
	$capture = New-Object -TypeName $runnerTypeName -ArgumentList $captureArguments
	$process = $capture.Process
	$script:captureClock = [System.Diagnostics.Stopwatch]::StartNew()
	$processId = [int]$process.Id
	$processStarted = $process.StartTime.ToUniversalTime().ToString('o')
	$manifest.process_id = $processId
	$manifest.process_started_at_utc = $processStarted
	$manifest.process_status = 'running'
	Write-Manifest $evidence $manifest

	$script:stage = 'process_wait'
	$stdoutLimitExceeded = $false
	$stderrLimitExceeded = $false
	$outputLimitTerminated = $false
	$collectorFailed = $false
	$collectorTerminatedProcess = $false
	$processExited = $false
	$processStillRunning = $false
	$pumpsCompleted = $false
	while ($true) {
		if ($process.HasExited) {
			$processExited = $true
			if ($script:captureClock.ElapsedMilliseconds -ge $CaptureTimeoutMilliseconds) {
				$collectorFailed = $true
				Set-CollectorLifecycleFailure $manifest
			}
			break
		}
		if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.PumpFailed, 0, 0) -ne 0) {
			$collectorFailed = $true
			Set-CollectorLifecycleFailure $manifest
			try {
				if (-not $process.HasExited) { $process.Kill(); $collectorTerminatedProcess = $true }
			} catch { }
			break
		}
		$stdoutLimitExceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StdoutLimitExceeded, 0, 0) -ne 0
		$stderrLimitExceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StderrLimitExceeded, 0, 0) -ne 0
		if ($stdoutLimitExceeded -or $stderrLimitExceeded) {
			try {
				if (-not $process.HasExited) { $process.Kill(); $outputLimitTerminated = $true }
			} catch { }
			break
		}
		$remainingCaptureMilliseconds = [long]$CaptureTimeoutMilliseconds - $script:captureClock.ElapsedMilliseconds
		if ($remainingCaptureMilliseconds -le 0) {
			$collectorFailed = $true
			Set-CollectorLifecycleFailure $manifest
			try {
				if (-not $process.HasExited) { $process.Kill(); $collectorTerminatedProcess = $true }
			} catch { }
			break
		}
		$waitMilliseconds = [int][Math]::Min(100, [Math]::Max(1, $remainingCaptureMilliseconds))
		if ($process.WaitForExit($waitMilliseconds)) {
			$processExited = $true
			if ($script:captureClock.ElapsedMilliseconds -ge $CaptureTimeoutMilliseconds) {
				$collectorFailed = $true
				Set-CollectorLifecycleFailure $manifest
			}
			break
		}
	}
	if ($collectorFailed) { Set-CollectorLifecycleFailure $manifest }
	if (-not $processExited -and ($collectorFailed -or $outputLimitTerminated -or $stdoutLimitExceeded -or $stderrLimitExceeded)) {
		if ($null -eq $script:terminationDeadlineMilliseconds) {
			$script:terminationDeadlineMilliseconds = $script:captureClock.ElapsedMilliseconds + $TerminationGraceMilliseconds
		}
		$processExited = Wait-ProcessUntil $process $script:captureClock $script:terminationDeadlineMilliseconds
	}
	try {
		$process.Refresh()
		$processExited = $process.HasExited
		$processStillRunning = -not $processExited
	} catch {
		$processExited = $false
		$processStillRunning = $false
		$collectorFailed = $true
		Set-CollectorLifecycleFailure $manifest
	}
	if ($processExited) {
		if ($null -eq $script:drainDeadlineMilliseconds) {
			$script:drainDeadlineMilliseconds = $script:captureClock.ElapsedMilliseconds + $PostExitDrainMilliseconds
		}
		$pumpsCompleted = Wait-PumpsUntil $capture $script:captureClock $script:drainDeadlineMilliseconds
	} else {
		$collectorFailed = $true
		Set-CollectorLifecycleFailure $manifest
	}
	if (-not $pumpsCompleted) {
		$collectorFailed = $true
		Set-CollectorLifecycleFailure $manifest
	}
	$capture.AbandonPumps()
	if ([System.Threading.Interlocked]::CompareExchange([ref]$capture.PumpFailed, 0, 0) -ne 0) {
		$collectorFailed = $true
		Set-CollectorLifecycleFailure $manifest
	}
	$stdoutLimitExceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StdoutLimitExceeded, 0, 0) -ne 0
	$stderrLimitExceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StderrLimitExceeded, 0, 0) -ne 0
	if ($processExited) {
		$manifest.process_exit_code = [int]$process.ExitCode
		$manifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
		$manifest.process_status = if ($outputLimitTerminated) { 'terminated_by_output_limit' } elseif ($collectorTerminatedProcess) { 'terminated_by_collector_failure' } else { 'completed' }
	} elseif ($processStillRunning) {
		$manifest.process_exit_code = $null
		$manifest.process_completed_at_utc = $null
		$manifest.process_status = 'running'
	} else {
		$manifest.process_exit_code = $null
		$manifest.process_completed_at_utc = $null
		$manifest.process_status = 'unknown'
	}
	$manifest.collection_status = if ($stdoutLimitExceeded -or $stderrLimitExceeded) { 'output_limit' } elseif ($collectorFailed) { 'interrupted' } else { 'capturing' }
	$manifest.stdout_stream_complete = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StdoutStreamComplete, 0, 0) -ne 0
	$manifest.stderr_stream_complete = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StderrStreamComplete, 0, 0) -ne 0
	$manifest.stdout_stream_bytes = Get-FileLength $stdoutPartial
	$manifest.stderr_stream_bytes = Get-FileLength $stderrRaw
	$manifest.stdout_limit_exceeded = $stdoutLimitExceeded
	$manifest.stderr_limit_exceeded = $stderrLimitExceeded
	$manifest.output_limit_terminated = $outputLimitTerminated
	$manifest.collector_lifecycle_failed = $script:collectorLifecycleFailed
	Write-Manifest $evidence $manifest

	$script:stage = 'finalize_files'
	Complete-EvidenceDirectory $evidence $manifest
	[Console]::Out.WriteLine('evidence capture finished; inspect manifest.json for process and collection state')
	switch ($manifest.collection_status) {
		'complete' { exit 0 }
		'output_limit' { exit 2 }
		default { exit 1 }
	}
} catch {
	$failureRecord = $_
	if ($script:stage -eq 'process_wait' -or ($null -ne $capture -and $manifest.process_status -in @('running','unknown')) -or $script:collectorLifecycleFailed) {
		Set-CollectorLifecycleFailure $manifest
	}
	if ($null -ne $manifest -and $null -ne $evidence -and [System.IO.Directory]::Exists($evidence)) {
		try {
			if ($null -ne $capture) {
				$failedProcess = $capture.Process
				$failedProcessExited = $false
				$failedProcessStillRunning = $false
				try {
					if (-not $failedProcess.HasExited) {
						Set-CollectorLifecycleFailure $manifest
						if ($null -eq $script:captureClock) { $script:captureClock = [System.Diagnostics.Stopwatch]::StartNew() }
						if ($null -eq $script:terminationDeadlineMilliseconds) {
							$script:terminationDeadlineMilliseconds = $script:captureClock.ElapsedMilliseconds + $TerminationGraceMilliseconds
						}
						try { $failedProcess.Kill(); $collectorTerminatedProcess = $true } catch { }
						[void](Wait-ProcessUntil $failedProcess $script:captureClock $script:terminationDeadlineMilliseconds)
					}
					$failedProcess.Refresh()
					$failedProcessExited = $failedProcess.HasExited
					$failedProcessStillRunning = -not $failedProcessExited
				} catch { }
				if ($failedProcessExited) {
					$manifest.process_status = if ($manifest.output_limit_terminated) { 'terminated_by_output_limit' } elseif ($collectorTerminatedProcess) { 'terminated_by_collector_failure' } else { 'completed' }
					$manifest.process_exit_code = [int]$failedProcess.ExitCode
					$manifest.process_completed_at_utc = [DateTimeOffset]::UtcNow.ToString('o')
				} elseif ($failedProcessStillRunning) {
					$manifest.process_status = 'running'
					$manifest.process_exit_code = $null
					$manifest.process_completed_at_utc = $null
				} else {
					$manifest.process_status = 'unknown'
					$manifest.process_exit_code = $null
					$manifest.process_completed_at_utc = $null
				}
				if ($failedProcessExited -and $null -ne $script:captureClock) {
					if ($null -eq $script:drainDeadlineMilliseconds) {
						$script:drainDeadlineMilliseconds = $script:captureClock.ElapsedMilliseconds + $PostExitDrainMilliseconds
					}
					[void](Wait-PumpsUntil $capture $script:captureClock $script:drainDeadlineMilliseconds)
				}
				$capture.AbandonPumps()
				$manifest.stdout_stream_complete = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StdoutStreamComplete, 0, 0) -ne 0
				$manifest.stderr_stream_complete = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StderrStreamComplete, 0, 0) -ne 0
				$manifest.stdout_stream_bytes = Get-FileLength (Join-Path $evidence $script:stdoutPartialName)
				$manifest.stderr_stream_bytes = Get-FileLength (Join-Path $evidence $script:stderrRawName)
				$manifest.stdout_limit_exceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StdoutLimitExceeded, 0, 0) -ne 0
				$manifest.stderr_limit_exceeded = [System.Threading.Interlocked]::CompareExchange([ref]$capture.StderrLimitExceeded, 0, 0) -ne 0
			} elseif ($manifest.process_status -eq 'launching') {
				$manifest.process_status = 'unknown'
			}
			if ($manifest.stdout_limit_exceeded -or $manifest.stderr_limit_exceeded -or $manifest.output_limit_terminated) {
				$manifest.collection_status = 'output_limit'
			} else {
				$manifest.collection_status = 'interrupted'
			}
			if ($script:collectorLifecycleFailed) { $manifest.collector_lifecycle_failed = $true }
			Write-Manifest $evidence $manifest
			Complete-EvidenceDirectory $evidence $manifest
		} catch {
			# Keep any raw partial for local recovery; it is untrusted and never publishable.
		}
	}
	$exceptionType = [string]$failureRecord.Exception.GetType().Name
	if ($exceptionType -notmatch '^[A-Za-z]+Exception$') { $exceptionType = 'OperationFailed' }
	[Console]::Error.WriteLine('evidence collection failed at ' + $script:stage + ' (' + $exceptionType + '); inspect the local manifest before retrying')
	exit 1
} finally {
	if ($null -ne $capture) { $capture.AbandonPumps() }
	if ($null -ne $process) { $process.Dispose() }
	if ($null -ne $script:lockHandle) { $script:lockHandle.Dispose(); $script:lockHandle = $null }
}
