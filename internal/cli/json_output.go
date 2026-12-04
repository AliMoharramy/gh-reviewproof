package cli

import (
	"errors"
	"io"

	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

const reportOutputFailureDiagnostic = "report JSON output failed\n"

var (
	errMissingOutputWriter = errors.New("report output writer is unavailable")
	errInvalidWriteCount   = errors.New("report output writer returned an invalid count")
)

// WriteJSON validates and serializes the whole report before writing stdout.
// It returns the C18 process code: 0 for complete, 3 for partial and 1 for an
// invalid report or output failure. A partial write cannot be retracted.
func WriteJSON(value report.Report, stdout, stderr io.Writer) int {
	exitCode := 0
	switch value.Coverage.ReportStatus {
	case report.ReportComplete:
		exitCode = 0
	case report.ReportPartial:
		exitCode = 3
	default:
		writeReportOutputFailure(stderr)
		return 1
	}
	encoded, err := report.Marshal(value)
	if err != nil {
		writeReportOutputFailure(stderr)
		return 1
	}
	document := make([]byte, len(encoded)+1)
	copy(document, encoded)
	document[len(encoded)] = '\n'
	if err := writeAll(stdout, document); err != nil {
		writeReportOutputFailure(stderr)
		return 1
	}
	return exitCode
}

func writeAll(writer io.Writer, data []byte) error {
	if writer == nil {
		return errMissingOutputWriter
	}
	for len(data) > 0 {
		written, err := writer.Write(data)
		if written < 0 || written > len(data) {
			return errInvalidWriteCount
		}
		if written > 0 {
			data = data[written:]
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func writeReportOutputFailure(stderr io.Writer) {
	if stderr == nil {
		return
	}
	_, _ = io.WriteString(stderr, reportOutputFailureDiagnostic)
}
