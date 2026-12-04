package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

func TestWriteJSONPublishesCompleteAndPartialReports(t *testing.T) {
	for _, test := range []struct {
		name       string
		fixture    string
		wantStatus int
	}{
		{name: "complete", fixture: "complete.json", wantStatus: 0},
		{name: "partial", fixture: "partial.json", wantStatus: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := readJSONOutputFixture(t, test.fixture)
			var stdout, stderr bytes.Buffer
			if got := WriteJSON(value, &stdout, &stderr); got != test.wantStatus {
				t.Fatalf("WriteJSON exit code = %d, want %d", got, test.wantStatus)
			}
			encoded, err := report.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			want := append(encoded, '\n')
			if !bytes.Equal(stdout.Bytes(), want) {
				t.Fatalf("stdout = %q, want one JSON document and newline %q", stdout.Bytes(), want)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestWriteJSONValidatesBeforeWritingAndSanitizesErrors(t *testing.T) {
	value := readJSONOutputFixture(t, "complete.json")
	value.ToolVersion = ""
	var stdout, stderr bytes.Buffer
	if got := WriteJSON(value, &stdout, &stderr); got != 1 {
		t.Fatalf("WriteJSON exit code = %d, want 1", got)
	}
	if stdout.Len() != 0 {
		t.Fatalf("invalid report wrote stdout bytes: %q", stdout.Bytes())
	}
	if got, want := stderr.String(), "report JSON output failed\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestWriteJSONHandlesShortWrites(t *testing.T) {
	value := readJSONOutputFixture(t, "partial.json")
	writer := &limitedWriter{maxPerWrite: 7}
	var stderr bytes.Buffer
	if got := WriteJSON(value, writer, &stderr); got != 3 {
		t.Fatalf("WriteJSON exit code = %d, want 3", got)
	}
	encoded, err := report.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if want := append(encoded, '\n'); !bytes.Equal(writer.data.Bytes(), want) {
		t.Fatalf("short-write output = %q, want %q", writer.data.Bytes(), want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestWriteJSONHandlesNoProgressAndWriterFailure(t *testing.T) {
	value := readJSONOutputFixture(t, "complete.json")
	failure := errors.New("untrusted writer detail")
	for _, test := range []struct {
		name     string
		writer   *limitedWriter
		wantByte int
	}{
		{name: "zero progress", writer: &limitedWriter{maxPerWrite: 0}},
		{name: "failure before output", writer: &limitedWriter{maxPerWrite: 16, failAt: 0, fail: failure}},
		{name: "failure after partial output", writer: &limitedWriter{maxPerWrite: 16, failAt: 11, fail: failure}, wantByte: 11},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := WriteJSON(value, test.writer, &stderr); got != 1 {
				t.Fatalf("WriteJSON exit code = %d, want 1", got)
			}
			if got := test.writer.data.Len(); got != test.wantByte {
				t.Fatalf("stdout bytes written = %d, want %d", got, test.wantByte)
			}
			if got, want := stderr.String(), "report JSON output failed\n"; got != want {
				t.Fatalf("stderr = %q, want %q", got, want)
			}
			if bytes.Contains(stderr.Bytes(), []byte("untrusted writer detail")) {
				t.Fatal("stderr exposed raw writer error")
			}
		})
	}
}

func TestWriteJSONRejectsInvalidWriterCounts(t *testing.T) {
	value := readJSONOutputFixture(t, "complete.json")
	var stderr bytes.Buffer
	if got := WriteJSON(value, invalidCountWriter{}, &stderr); got != 1 {
		t.Fatalf("WriteJSON exit code = %d, want 1", got)
	}
	if got, want := stderr.String(), "report JSON output failed\n"; got != want {
		t.Fatalf("WriteJSON stderr = %q, want %q", got, want)
	}
}

func readJSONOutputFixture(t *testing.T, name string) report.Report {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "contracts", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	value, err := report.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

type limitedWriter struct {
	data        bytes.Buffer
	maxPerWrite int
	failAt      int
	fail        error
}

type invalidCountWriter struct{}

func (invalidCountWriter) Write(data []byte) (int, error) { return len(data) + 1, nil }

func (writer *limitedWriter) Write(data []byte) (int, error) {
	if writer.fail != nil && writer.data.Len() >= writer.failAt {
		return 0, writer.fail
	}
	limit := len(data)
	if writer.maxPerWrite < limit {
		limit = writer.maxPerWrite
	}
	if writer.fail != nil && writer.data.Len()+limit > writer.failAt {
		limit = writer.failAt - writer.data.Len()
	}
	if limit <= 0 {
		if writer.fail != nil {
			return 0, writer.fail
		}
		return 0, nil
	}
	n, _ := writer.data.Write(data[:limit])
	if writer.fail != nil && writer.data.Len() == writer.failAt {
		return n, writer.fail
	}
	return n, nil
}
