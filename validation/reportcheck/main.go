// reportcheck delegates benchmark report validation to the production decoder.
// It deliberately emits no diagnostics because report bytes may be private.
package main

import (
	"io"
	"os"

	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

const maxReportBytes = 8 * 1024 * 1024

func main() {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxReportBytes+1))
	if err != nil || len(data) > maxReportBytes {
		os.Exit(1)
	}
	if _, err := report.Decode(data); err != nil {
		os.Exit(1)
	}
}
