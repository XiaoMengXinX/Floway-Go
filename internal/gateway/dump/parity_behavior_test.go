package dump

import (
	"io"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestCaptureDocumentBOM(t *testing.T) {
	doc, err := decodeCapture([]byte("\ufeff{\"capture\":{\"exchanges\":[]}}\n"), "dump record R")
	if err != nil {
		t.Fatal(err)
	}

	if doc.upstream != nil {
		t.Fatal("unexpected upstream")
	}
}

func TestEpochFraction(t *testing.T) {
	g := ulidGenerator{lastTimestamp: -1, lastGenerated: -1, random: func([]byte) {}}
	for i, now := range []float64{0, .5, 1} {
		id, err := g.next(now)
		if err != nil || id[:10] != []string{"0000000000", "0000000001", "0000000001"}[i] || id[25] != alphabet[i] {
			t.Fatal(id, err)
		}
	}
}

func TestConcurrentFinalize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := CreateHTTPCapture()
		r, w := io.Pipe()
		s.CaptureRequest(core.CaptureRequest{}, r)
		done := make(chan error, 1)
		go func() { done <- s.Finalize(t.Context()) }()
		synctest.Wait()
		must(t, s.Finalize(t.Context()))
		_, err := io.WriteString(w, "body")
		must(t, err)
		must(t, w.Close())
		must(t, <-done)
		if s.Exchanges()[0].Body.Length() != 4 {
			t.Fatal("missing upload")
		}
	})
}
func TestFinalizePublishesCompletedUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := CreateHTTPCapture()
		r, w := io.Pipe()
		s.CaptureRequest(core.CaptureRequest{}, r)
		r2, w2 := io.Pipe()
		s.CaptureRequest(core.CaptureRequest{}, r2)
		done := make(chan error, 1)
		go func() { done <- s.Finalize(t.Context()) }()
		synctest.Wait()
		_, err := io.WriteString(w2, "second")
		must(t, err)
		must(t, w2.Close())
		synctest.Wait()
		if s.Exchanges()[1].Body.Length() != 6 {
			t.Error("second upload blocked by first")
		}
		must(t, w.Close())
		must(t, <-done)
	})
}

func TestAbandonedResponseCapture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := CreateHTTPCapture()
		r := s.Capture(core.CaptureRequest{})
		r.RecordResponse(core.ResponseHead{Status: 200})
		r.RecordChunk([]byte("partial"))
		r.Cancel(nil)
	})
}
