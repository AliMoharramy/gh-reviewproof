package domain

import (
	"testing"
	"time"
)

func TestObservationKeepsKnownFalseSeparateFromUnknown(t *testing.T) {
	unknown := UnknownObservation[bool]()
	knownFalse := KnownObservation(false)
	if unknown.State != ObservationUnknown || knownFalse.State != ObservationValid {
		t.Fatalf("states = %v, %v; want unknown, valid", unknown.State, knownFalse.State)
	}
	if value, ok := knownFalse.ValueIfKnown(); !ok || value {
		t.Fatalf("known false = %v, %v; want false, true", value, ok)
	}
}

func TestReconcileAnchorPreservesConflictingPathAndNeverUsesHead(t *testing.T) {
	original, _ := ParseSHA("0123456789abcdef0123456789abcdef01234567")
	head, _ := ParseSHA("89abcdef0123456789abcdef0123456789abcdef")
	oldPath, _ := NewRepoPath("src/old.go")
	newPath, _ := NewRepoPath("src/new.go")
	line, _ := NewSingleLineRange(7)
	base := AnchorObservation{
		OriginalCommit: KnownObservation(original),
		Path:           KnownObservation(oldPath),
		Side:           KnownObservation(SideRight),
		StartSide:      MissingObservation[Side](),
		Subject:        KnownObservation(SubjectLine),
		Range:          KnownObservation(line),
	}
	graphql := AnchorObservation{
		Path:      KnownObservation(newPath),
		Side:      KnownObservation(SideRight),
		StartSide: KnownObservation(SideRight),
		Subject:   KnownObservation(SubjectLine),
		Range:     KnownObservation(line),
	}
	got := ReconcileAnchor(base, graphql, UnknownObservation[string](), head, true, true)
	if got.Path.State != ObservationConflicted || got.StructuralEligible {
		t.Fatalf("anchor = %#v; conflicting paths must be ineligible", got)
	}
	if value, ok := got.OriginalCommit.ValueIfKnown(); !ok || value != original {
		t.Fatalf("original commit = %v, %v; want original SHA", value, ok)
	}
	if got.OriginalCommit.ValueIfKnownOrZero() == head {
		t.Fatal("current head was substituted for an original commit")
	}
}

func TestReconcileAnchorConfirmsSingleLineRightStartSideAndHunkConflict(t *testing.T) {
	path, _ := NewRepoPath("src/α.go")
	line, _ := NewSingleLineRange(12)
	rest := AnchorObservation{
		Path:      KnownObservation(path),
		Side:      KnownObservation(SideRight),
		StartSide: MissingObservation[Side](),
		Subject:   KnownObservation(SubjectLine),
		Range:     KnownObservation(line),
	}
	graphql := AnchorObservation{
		Path:      KnownObservation(path),
		Side:      KnownObservation(SideRight),
		StartSide: KnownObservation(SideRight),
		Subject:   KnownObservation(SubjectLine),
		Range:     KnownObservation(line),
	}
	hunk := KnownObservation("@@ -1,3 +1,3 @@\n a\n-b\n+c\n d")
	got := ReconcileAnchor(rest, graphql, hunk, SHA{}, true, true)
	if got.StartSide.State != ObservationValid || got.StartSide.Value != SideRight {
		t.Fatalf("start side = %#v; want normalized RIGHT", got.StartSide)
	}
	if got.Hunk != HunkContradictsAnchor || got.StructuralEligible {
		t.Fatalf("hunk = %v, eligible=%v; want contradiction and ineligible", got.Hunk, got.StructuralEligible)
	}
}

func TestHunkCorroborationUsesTheAnchorDiffSide(t *testing.T) {
	line, _ := NewSingleLineRange(12)
	hunk := "@@ -1,1 +12,1 @@\n-old\n+new"
	if got := CorroborateAnchorRange(line, SideRight, hunk); got != HunkSupportsAnchor {
		t.Fatalf("right-side hunk corroboration = %v; want support", got)
	}
	if got := CorroborateAnchorRange(line, SideLeft, hunk); got != HunkContradictsAnchor {
		t.Fatalf("left-side hunk corroboration = %v; want contradiction", got)
	}
}

func TestMalformedHunkRowsAndNumericGrammarRemainAmbiguous(t *testing.T) {
	line, _ := NewSingleLineRange(12)
	for name, hunk := range map[string]string{
		"arbitrary backslash marker": "@@ -10,1 +12,1 @@\n-old\n+new\n\\unexpected marker",
		"empty interior row":         "@@ -10,1 +12,1 @@\n-old\n\n+new",
		"signed count":               "@@ -10,+1 +12,+1 @@\n-old\n+new",
		"signed coordinate":          "@@ -10,1 +++12,1 @@\n-old\n+new",
		"overflowing coordinate":     "@@ -9223372036854775807,2 +12,1 @@\n-old\n+new",
	} {
		t.Run(name, func(t *testing.T) {
			if got := CorroborateAnchorRange(line, SideRight, hunk); got != HunkAmbiguous {
				t.Fatalf("malformed hunk consistency = %v; want ambiguous", got)
			}
		})
	}
}

func TestAuthorReplyDecisionUsesPositiveEvidenceOnPartialCoverage(t *testing.T) {
	rootTime := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	replyTime := rootTime.Add(time.Second)
	got := DecideAuthorReply(true, false, true, false, true, []ReplyCandidate{{
		LinkKnown:       true,
		LinkedToRoot:    true,
		IdentityTrusted: true,
		AuthorMatches:   KnownObservation(true),
		RootCreatedAt:   KnownObservation(rootTime),
		ReplyCreatedAt:  KnownObservation(replyTime),
	}, {
		LinkKnown: false,
	}})
	if value, known := got.Value(); !known || !value {
		t.Fatalf("author reply = %v, %v; want true despite incomplete coverage", value, known)
	}
}

func TestAuthorReplyDecisionRequiresCompleteUnambiguousEvidenceForFalse(t *testing.T) {
	rootTime := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	base := []ReplyCandidate{{
		LinkKnown:       true,
		LinkedToRoot:    true,
		IdentityTrusted: true,
		AuthorMatches:   KnownObservation(false),
		RootCreatedAt:   KnownObservation(rootTime),
		ReplyCreatedAt:  KnownObservation(rootTime.Add(time.Second)),
	}}
	got := DecideAuthorReply(true, true, true, true, true, base)
	if value, known := got.Value(); !known || value {
		t.Fatalf("complete author reply = %v, %v; want known false", value, known)
	}
	got = DecideAuthorReply(true, true, true, false, true, base)
	if got.Known() {
		t.Fatal("partial enumeration produced a known negative")
	}
}

func TestAuthorReplyDecisionRequiresStrictChronologyAndExplicitLink(t *testing.T) {
	rootTime := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	for name, candidate := range map[string]ReplyCandidate{
		"equal time": {
			LinkKnown: true, LinkedToRoot: true, IdentityTrusted: true,
			AuthorMatches: KnownObservation(true), RootCreatedAt: KnownObservation(rootTime), ReplyCreatedAt: KnownObservation(rootTime),
		},
		"unlinked": {
			LinkKnown: true, LinkedToRoot: false, IdentityTrusted: true,
			AuthorMatches: KnownObservation(true), RootCreatedAt: KnownObservation(rootTime), ReplyCreatedAt: KnownObservation(rootTime.Add(time.Second)),
		},
		"missing author": {
			LinkKnown: true, LinkedToRoot: true, IdentityTrusted: true,
			AuthorMatches: MissingObservation[bool](), RootCreatedAt: KnownObservation(rootTime), ReplyCreatedAt: KnownObservation(rootTime.Add(time.Second)),
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := DecideAuthorReply(true, true, true, true, true, []ReplyCandidate{candidate})
			value, _ := got.Value()
			if got.Known() && value {
				t.Fatal("unsupported positive author reply was produced")
			}
		})
	}
}

func TestDecimalIdentityIsExactAndFloatFree(t *testing.T) {
	if !ValidDecimalIdentity("90071992547409931234567890") {
		t.Fatal("large exact decimal identity rejected")
	}
	if ValidDecimalIdentity("9.007199254740993e+25") || ValidDecimalIdentity("-1") || ValidDecimalIdentity("") {
		t.Fatal("malformed decimal identity accepted")
	}
	if got := CanonicalDecimalIdentity("00042"); got != "42" {
		t.Fatalf("canonical numeric ID = %q; want 42", got)
	}
}
