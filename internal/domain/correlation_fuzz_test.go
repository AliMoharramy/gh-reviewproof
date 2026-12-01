package domain

import (
	"reflect"
	"sort"
	"testing"
)

func FuzzCorrelateIntervalsAndBoundariesAgainstReference(f *testing.F) {
	f.Add(uint16(20), uint8(5), []byte{5, 1, 8, 0, 5, 0}, []byte{4, 9, 18}, false)
	f.Add(uint16(1), uint8(0), []byte{}, []byte{0}, false)
	f.Add(uint16(80), uint8(7), []byte{20, 1}, []byte{19, 20}, true)
	f.Fuzz(func(t *testing.T, rawAnchorStart uint16, rawAnchorWidth uint8, intervalBytes, boundaryBytes []byte, invalidAnchor bool) {
		intervals := generatedIntervals(intervalBytes)
		boundaries := generatedInsertionBoundaries(boundaryBytes)
		if len(intervals) == 0 && len(boundaries) == 0 {
			intervals = []LineRange{{Start: 1, End: 1}}
		}
		anchorStart := int(rawAnchorStart%470) + 1
		anchorEnd := anchorStart + int(rawAnchorWidth%8)
		input := correlationFixture(t)
		input.Anchor.Range = KnownObservation(LineRange{Start: anchorStart, End: anchorEnd})
		if invalidAnchor {
			input.Anchor.Side = KnownObservation(SideLeft)
			input.Anchor.StartSide = KnownObservation(SideLeft)
			input.Anchor.StructuralEligible = false
		}
		const oldLineCount int64 = 600
		removedCount := int64(0)
		for _, interval := range intervals {
			removedCount += int64(interval.End - interval.Start + 1)
		}
		input.OriginalFile.LineCount = KnownObservation(oldLineCount)
		input.HeadFile.LineCount = KnownObservation(oldLineCount - removedCount + int64(len(boundaries)))
		input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, intervals, boundaries)

		got := Correlate(input)
		if !reflect.DeepEqual(got, Correlate(input)) {
			t.Fatal("same input produced different evidence")
		}
		assertSemanticSafety(t, got)
		if invalidAnchor {
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown for unsupported anchor", got.Classification())
			}
			assertUnknownRanges(t, got)
			return
		}

		if got.RangeCoverage() != CoverageComplete {
			t.Fatalf("range coverage = %v, reasons %v", got.RangeCoverage(), got.Reasons())
		}
		wantDistance, wantOverlap, wantNearest := referenceRemovedIntervals(LineRange{Start: anchorStart, End: anchorEnd}, intervals)
		if observed, known := got.DirectOverlap().ValueIfKnown(); !known || observed != wantOverlap {
			t.Fatalf("direct overlap = (%t,%t), want (%t,true)", observed, known, wantOverlap)
		}
		if observed, known := got.NearestChangedOldLineDistance().ValueIfKnown(); known != (len(intervals) != 0) || known && observed != wantDistance {
			t.Fatalf("nearest distance = (%d,%t), want (%d,%t)", observed, known, wantDistance, len(intervals) != 0)
		}
		if observed := got.NearestChangedOldLines(); !observed.Known() || !equalRanges(observed.Value, wantNearest) {
			t.Fatalf("nearest intervals = (%v,%t), want %v", observed.Value, observed.Known(), wantNearest)
		}
		if observed := got.ChangedOldRanges(); !observed.Known() || !equalRanges(observed.Value, intervals) {
			t.Fatalf("changed intervals = (%v,%t), want %v", observed.Value, observed.Known(), intervals)
		}
		if observed := got.InsertionBoundaries(); !observed.Known() || !equalInts(observed.Value, boundaries) {
			t.Fatalf("insertion boundaries = (%v,%t), want %v", observed.Value, observed.Known(), boundaries)
		}
		wantAdjacent := referenceInsertionAdjacent(anchorStart, anchorEnd, boundaries)
		if observed, known := got.AdjacentInsertion().ValueIfKnown(); !known || observed != wantAdjacent {
			t.Fatalf("adjacent insertion = (%t,%t), want (%t,true)", observed, known, wantAdjacent)
		}
		wantClassification := EvidenceChangeElsewhere
		if wantOverlap {
			wantClassification = EvidenceRangeOverlap
		} else if wantAdjacent {
			wantClassification = EvidenceAdjacentInsertion
		}
		if got.Classification() != wantClassification {
			t.Fatalf("classification = %q, want %q", got.Classification(), wantClassification)
		}
	})
}

func FuzzCorrelateRejectsImpossibleLineCountFacts(f *testing.F) {
	f.Add(uint8(0), uint8(0))
	f.Add(uint8(0), uint8(17))
	f.Add(uint8(0), uint8(255))
	f.Add(uint8(1), uint8(0))
	f.Add(uint8(1), uint8(40))
	f.Add(uint8(1), uint8(41))
	f.Add(uint8(2), uint8(0))
	f.Add(uint8(2), uint8(38))
	f.Add(uint8(2), uint8(255))
	f.Add(uint8(3), uint8(0))
	f.Add(uint8(3), uint8(1))
	f.Fuzz(func(t *testing.T, verificationCase, rawHeadLineCount uint8) {
		input := correlationFixture(t)
		wantFileChanged := true
		wantVerification := PatchFailed
		wantReason := ReasonPatchMismatch
		switch verificationCase % 4 {
		case 0:
			input.OriginalFile.LineCount = KnownObservation[int64](40)
			input.HeadFile.LineCount = KnownObservation(int64(rawHeadLineCount % 35))
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
		case 1:
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.FileContentEqual = KnownObservation(true)
			input.HeadFile.LineCount = KnownObservation(int64(rawHeadLineCount % 42))
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, nil)
			wantFileChanged = false
			wantReason = ReasonIdentityConflict
		case 2:
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.FileContentEqual = KnownObservation(true)
			input.HeadFile.LineCount = KnownObservation(int64(rawHeadLineCount % 39))
			input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
			wantFileChanged = false
			wantReason = ReasonIdentityConflict
		case 3:
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.FileContentEqual = KnownObservation(true)
			input.HeadFile.LineCount = UnknownObservation[int64]()
			if rawHeadLineCount%2 == 0 {
				input.OriginalFile.Text = EndpointTextUnsupported
				input.OriginalFile.LineCount = UnknownObservation[int64]()
			} else {
				input.HeadFile.Text = EndpointTextUnsupported
			}
			input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
			wantFileChanged = false
			wantVerification = PatchUnavailable
			wantReason = ReasonBinaryOrUnsupportedEncoding
		}

		got := Correlate(input)
		if !reflect.DeepEqual(got, Correlate(input)) {
			t.Fatal("same contradictory input produced different evidence")
		}
		if got.Classification() != EvidenceUnknown || got.PatchVerification() != wantVerification {
			t.Fatalf("classification/patch = (%q,%v), want unknown/%v", got.Classification(), got.PatchVerification(), wantVerification)
		}
		if changed, known := got.FileChanged().ValueIfKnown(); !known || changed != wantFileChanged {
			t.Fatalf("file_changed = (%t,%t), want (%t,true)", changed, known, wantFileChanged)
		}
		if !containsCorrelationReason(got.Reasons(), wantReason) {
			t.Fatalf("reasons = %v, want %q", got.Reasons(), wantReason)
		}
		assertUnknownRanges(t, got)
		assertSemanticSafety(t, got)
	})
}

func generatedIntervals(data []byte) []LineRange {
	if len(data) > 12 {
		data = data[:12]
	}
	type candidate struct {
		slot  int
		width int
	}
	candidates := make([]candidate, 0, len(data)/2)
	for i := 0; i+1 < len(data) && len(candidates) < 6; i += 2 {
		candidates = append(candidates, candidate{slot: int(data[i]) % 120, width: int(data[i+1] % 2)})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].slot < candidates[j].slot })
	ranges := make([]LineRange, 0, len(candidates))
	lastSlot := -1
	for _, candidate := range candidates {
		if candidate.slot == lastSlot {
			continue
		}
		start := candidate.slot*4 + 1
		ranges = append(ranges, LineRange{Start: start, End: start + candidate.width})
		lastSlot = candidate.slot
	}
	return ranges
}

func generatedInsertionBoundaries(data []byte) []int {
	if len(data) > 6 {
		data = data[:6]
	}
	boundaries := make([]int, 0, len(data))
	for _, value := range data {
		boundaries = append(boundaries, int(value%120)*4+3)
	}
	sort.Ints(boundaries)
	unique := boundaries[:0]
	for _, boundary := range boundaries {
		if len(unique) == 0 || unique[len(unique)-1] != boundary {
			unique = append(unique, boundary)
		}
	}
	return unique
}

func referenceRemovedIntervals(anchor LineRange, intervals []LineRange) (int64, bool, []LineRange) {
	minimum := int64(-1)
	var nearest []LineRange
	overlap := false
	for _, interval := range intervals {
		var distance int64 = -1
		for oldLine := interval.Start; oldLine <= interval.End; oldLine++ {
			for anchorLine := anchor.Start; anchorLine <= anchor.End; anchorLine++ {
				candidate := int64(oldLine - anchorLine)
				if candidate < 0 {
					candidate = -candidate
				}
				if distance < 0 || candidate < distance {
					distance = candidate
				}
			}
		}
		if distance == 0 {
			overlap = true
		}
		if minimum < 0 || distance < minimum {
			minimum = distance
			nearest = []LineRange{interval}
		} else if distance == minimum {
			nearest = append(nearest, interval)
		}
	}
	if intervals == nil || len(intervals) == 0 {
		return 0, false, []LineRange{}
	}
	return minimum, overlap, nearest
}

func referenceInsertionAdjacent(anchorStart, anchorEnd int, boundaries []int) bool {
	for _, boundary := range boundaries {
		if boundary >= anchorStart-1 && boundary <= anchorEnd {
			return true
		}
	}
	return false
}

func equalInts(left, right []int) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
