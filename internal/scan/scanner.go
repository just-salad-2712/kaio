package scan

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Scanner runs doctor periodically and stores the reports.
type Scanner struct {
	Store store.Store
	// Run performs one doctor run.
	Run      func(ctx context.Context) (*doctor.Report, error)
	Interval time.Duration
	Version  string
	Log      *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// OnScan, when set, is called after each attempt (metrics).
	OnScan func(m Meta, d time.Duration, err error)
}

func (s *Scanner) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Once runs doctor, stores the report and prunes old scans.
func (s *Scanner) Once(ctx context.Context) (Meta, error) {
	start := s.now()
	m := Meta{ID: NewID(start), StartedAt: start.UTC(), KAIOVersion: s.Version}
	rep, err := s.Run(ctx)
	if err == nil {
		m.FinishedAt = s.now().UTC()
		m, err = Save(ctx, s.Store, m, rep)
	}
	if err == nil {
		err = Prune(ctx, s.Store, Keep)
	}
	if s.OnScan != nil {
		s.OnScan(m, s.now().Sub(start), err)
	}
	if err != nil {
		return m, fmt.Errorf("scan %s: %w", m.ID, err)
	}
	return m, nil
}

// Loop scans now and then every Interval until ctx is done. A failed scan
// is logged and retried at the next tick.
func (s *Scanner) Loop(ctx context.Context) {
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		m, err := s.Once(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			s.Log.Error("doctor scan failed", "error", err)
		case err == nil:
			s.Log.Info("doctor scan stored", "scan", m.ID, "findings", m.Findings, "chunks", m.Chunks)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Election timings (ADR-0017): a replica takes over within 30 s of the
// leader's loss (spec 500 AC1).
type Election struct {
	LeaseDuration, RenewDeadline, RetryPeriod time.Duration
}

// DefaultElection is the production timing.
var DefaultElection = Election{LeaseDuration: 15 * time.Second, RenewDeadline: 10 * time.Second, RetryPeriod: 2 * time.Second}

// LeaseName is the Lease the server replicas campaign for.
const LeaseName = "kaio-server-scanner"

// Lead campaigns for the scanner Lease in namespace and runs lead while
// this replica is the leader, campaigning again after losing it, until
// ctx is done.
func Lead(ctx context.Context, cs kubernetes.Interface, namespace, identity string, el Election, log *slog.Logger, lead func(context.Context)) {
	lock := &resourcelock.LeaseLock{
		LeaseMeta:  metav1.ObjectMeta{Name: LeaseName, Namespace: namespace},
		Client:     cs.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{Identity: identity},
	}
	for ctx.Err() == nil {
		leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{
			Lock: lock, ReleaseOnCancel: true, Name: LeaseName,
			LeaseDuration: el.LeaseDuration, RenewDeadline: el.RenewDeadline, RetryPeriod: el.RetryPeriod,
			Callbacks: leaderelection.LeaderCallbacks{
				OnStartedLeading: func(ctx context.Context) {
					log.Info("leading doctor scans", "identity", identity)
					lead(ctx)
				},
				OnStoppedLeading: func() { log.Info("stopped leading doctor scans", "identity", identity) },
			},
		})
	}
}
