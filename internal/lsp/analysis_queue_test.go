package lsp

import "testing"

// TestAnalysisQueueCoalesces checks that a document waits in the queue at most
// once and that documents come out in the order they were first queued. The
// worker reads the current text from the document store, so a second request
// for a queued document adds nothing.
func TestAnalysisQueueCoalesces(t *testing.T) {
	submitAnalysisJob("file:///a.asm", nil, true)
	submitAnalysisJob("file:///b.asm", nil, true)
	submitAnalysisJob("file:///a.asm", nil, false)
	submitAnalysisJob("file:///a.asm", nil, false)

	var got []AnalysisJob
	for {
		job, ok := nextAnalysisJob()
		if !ok {
			break
		}
		got = append(got, job)
	}

	if len(got) != 2 || got[0].URI != "file:///a.asm" || got[1].URI != "file:///b.asm" {
		t.Fatalf("queue gave %+v, want a.asm then b.asm once each", got)
	}
	// a.asm was opened before it was changed; the log line should still say so.
	if !got[0].IsOpen {
		t.Errorf("a.asm lost IsOpen when later changes were merged into it")
	}
}
