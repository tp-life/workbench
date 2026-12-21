package module

import (
	"context"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type stubMod struct {
	id     string
	blocks []HomeBlockSpec
}

func (s stubMod) ID() string                  { return s.id }
func (s stubMod) Mount(chi.Router)            {}
func (s stubMod) Close() error                { return nil }
func (s stubMod) HomeBlocks() []HomeBlockSpec { return s.blocks }

type stubSummarizer struct {
	fn func(ctx context.Context) (Summary, error)
}

func (s stubSummarizer) Summary(ctx context.Context) (Summary, error) { return s.fn(ctx) }

func TestDescribeAndStateFromAlerts(t *testing.T) {
	man := Describe(stubMod{
		id:     "sample",
		blocks: []HomeBlockSpec{{ID: "sample-card", Title: "Sample"}},
	})
	if man.ID != "sample" || man.Title != "sample" || man.Kind != KindBuiltin || man.ManifestVersion != 2 {
		t.Fatalf("unexpected default manifest: %+v", man)
	}
	if len(man.HomeBlocks) != 1 || man.HomeBlocks[0].ID != "sample-card" {
		t.Fatalf("expected HomeContributor blocks populated, got %+v", man.HomeBlocks)
	}

	if st := StateFromAlerts(nil); st != ToneOK {
		t.Fatalf("empty alerts state = %q, want ok", st)
	}
	if st := StateFromAlerts([]Alert{{Severity: ToneWarn}}); st != ToneWarn {
		t.Fatalf("warn state = %q", st)
	}
	if st := StateFromAlerts([]Alert{{Severity: ToneWarn}, {Severity: ToneError}}); st != ToneError {
		t.Fatalf("error must override warn, got %q", st)
	}
}

func TestCollectHandlesSuccessPanicAndTimeout(t *testing.T) {
	sum, err := Collect(context.Background(), time.Second, stubSummarizer{
		fn: func(context.Context) (Summary, error) {
			return Summary{Headline: "healthy"}, nil
		},
	})
	if err != nil || sum.Headline != "healthy" {
		t.Fatalf("Collect ok = %+v err=%v", sum, err)
	}

	if _, err := Collect(context.Background(), time.Second, stubSummarizer{
		fn: func(context.Context) (Summary, error) { panic("boom") },
	}); err == nil {
		t.Fatal("expected error on panic")
	}

	if _, err := Collect(context.Background(), 20*time.Millisecond, stubSummarizer{
		fn: func(ctx context.Context) (Summary, error) {
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			return Summary{}, nil
		},
	}); err == nil {
		t.Fatal("expected timeout error")
	}
}
