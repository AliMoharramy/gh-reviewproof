package github

import "testing"

func FuzzDecodeGraphQLEnvelope(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte(`{"data":{},"errors":[]}`),
		[]byte(`{"data":null,"errors":[{"extensions":{"code":"FORBIDDEN"}}]}`),
		[]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`),
		[]byte(`{"data":{},"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]}`),
		[]byte(`{"data":{},"errors":[{"path":["node","comments","pageInfo","endCursor"]}]}`),
		[]byte(`{"data":{},"errors":[{"path":["x",1.5]}]}`),
		[]byte(`{"Data":{},"errors":[]}`),
		[]byte(`{"data":{},"x":"\ud800"}`),
		[]byte(`[]`),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 128<<10 {
			return
		}
		envelope, err := decodeGraphQLEnvelope(body, nil)
		if err != nil || envelope.dataState != ThreadFieldValid || envelope.errorsState == graphqlErrorsMalformed {
			return
		}
		if envelope.errorCount > 0 {
			if page, decodeErr := decodeOuterThreadPage(envelope, 1, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil); decodeErr == nil {
				_ = applyOuterGraphQLErrors(&page, envelope)
			}
			if page, decodeErr := decodeNestedThreadPage(envelope, threadCommentAcquisitionLimit, nil); decodeErr == nil {
				_ = applyNestedGraphQLErrors(&page, envelope)
			}
		}
	})
}
