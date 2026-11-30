package domain

import "testing"

func BenchmarkCorrelateRepresentative(b *testing.B) {
	input := correlationFixture(b)
	removed := make([]LineRange, 0, 64)
	insertions := make([]int, 0, 64)
	for i := 0; i < 64; i++ {
		start := i*8 + 1
		removed = append(removed, LineRange{Start: start, End: start + 1})
		insertions = append(insertions, start+4)
	}
	input.OriginalFile.LineCount = KnownObservation[int64](1000)
	input.HeadFile.LineCount = KnownObservation[int64](1000)
	input.Anchor.Range = KnownObservation(LineRange{Start: 500, End: 505})
	input.Patch = mustCorrelationPatch(b, PatchLineReconstructionVerified, removed, insertions)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Correlate(input)
	}
}

func BenchmarkCorrelateDenseVerifiedFacts(b *testing.B) {
	input := correlationFixture(b)
	const factCount = 4096
	removed := make([]LineRange, 0, factCount)
	insertions := make([]int, 0, factCount)
	for i := 0; i < factCount; i++ {
		start := i*4 + 1
		removed = append(removed, LineRange{Start: start, End: start + 1})
		insertions = append(insertions, start+2)
	}
	input.OriginalFile.LineCount = KnownObservation[int64](20000)
	input.HeadFile.LineCount = KnownObservation[int64](20000)
	input.Anchor.Range = KnownObservation(LineRange{Start: 18000, End: 18005})
	input.Patch = mustCorrelationPatch(b, PatchLineReconstructionVerified, removed, insertions)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Correlate(input)
	}
}

func BenchmarkCorrelateDenseNearestTies(b *testing.B) {
	input := correlationFixture(b)
	const factCount = 4096
	removed := make([]LineRange, 0, factCount)
	insertions := make([]int, 0, factCount)
	for i := 0; i < factCount; i++ {
		start := i*4 + 1
		removed = append(removed, LineRange{Start: start, End: start + 1})
		insertions = append(insertions, start+2)
	}
	input.OriginalFile.LineCount = KnownObservation[int64](20000)
	input.HeadFile.LineCount = KnownObservation[int64](20000)
	input.Anchor.Range = KnownObservation(LineRange{Start: 1, End: 16384})
	input.Patch = mustCorrelationPatch(b, PatchLineReconstructionVerified, removed, insertions)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Correlate(input)
	}
}
