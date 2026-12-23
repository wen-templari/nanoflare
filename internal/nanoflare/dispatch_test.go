package nanoflare

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDispatchRejectsAndRemovesExpiredLease(t *testing.T) {
	s := NewService(NewStore(), &recordingWriter{})
	s.SetPlatformDispatchEnabled(true)
	// Expired entries are rejected before consulting any caller identity.
	s.dispatch.leases = map[string]*dispatchLease{"nfi1.expired": {Expires: time.Now().Add(-time.Second)}}
	if _, err := s.authorizeInvocation(context.Background(), "nfi1.expired"); !errors.Is(err, ErrInvocationExpired) {
		t.Fatal(err)
	}
	if _, exists := s.dispatch.leases["nfi1.expired"]; exists {
		t.Fatal("expired lease retained")
	}
}

func TestIngressCompletionBoundsBackgroundAndCancellation(t *testing.T) {
	service := NewService(NewStore(), &recordingWriter{})
	service.SetPlatformDispatchEnabled(true)
	root, deadline, err := service.BeginDispatchRoot(ActiveDeployment{App: App{ID: "platform"}, Deployment: Deployment{ID: "revision"}})
	if err != nil {
		t.Fatal(err)
	}
	if remaining := service.dispatch.roots[root].Remaining; remaining != 10_000 {
		t.Fatalf("initial root budget: %d", remaining)
	}
	service.dispatch.leases = map[string]*dispatchLease{"nfi1.child": {Root: root, Deadline: deadline, Expires: deadline}}
	service.EndDispatchRoot(root, false)
	first := service.dispatch.leases["nfi1.child"].Expires
	if first.After(time.Now().Add(2*time.Second)) || !first.Before(deadline) {
		t.Fatal("response completion did not bound background work")
	}
	service.EndDispatchRoot(root, false)
	if service.dispatch.leases["nfi1.child"].Expires != first {
		t.Fatal("repeated completion extended the background window")
	}
	service.EndDispatchRoot(root, true)
	if service.dispatch.leases["nfi1.child"].Expires.After(time.Now()) {
		t.Fatal("disconnect failed to revoke child effects")
	}
	if _, err = service.authorizeInvocation(context.Background(), "nfi1.child"); !errors.Is(err, ErrInvocationExpired) {
		t.Fatal(err)
	}
}

func TestAdmittedDispatchEffectCanceledByIngress(t *testing.T) {
	service := NewService(NewStore(), &recordingWriter{})
	service.SetPlatformDispatchEnabled(true)
	rootID, deadline, err := service.BeginDispatchRoot(ActiveDeployment{App: App{ID: "platform"}, Deployment: Deployment{ID: "revision"}})
	if err != nil {
		t.Fatal(err)
	}
	root := service.dispatch.roots[rootID]
	leaseContext, leaseCancel := context.WithDeadline(root.Context, deadline)
	defer leaseCancel()
	service.dispatch.leases = map[string]*dispatchLease{"nfi1.query": {Root: rootID, Expires: deadline, Context: leaseContext, Cancel: leaseCancel}}
	effectContext, cancel, err := service.DispatchEffectContext(context.Background(), "nfi1.query")
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	service.EndDispatchRoot(rootID, true)
	select {
	case <-effectContext.Done():
	case <-time.After(time.Second):
		t.Fatal("admitted effect continued after ingress cancellation")
	}
	if _, _, err = service.DispatchEffectContext(context.Background(), "nfi1.query"); !errors.Is(err, ErrInvocationExpired) {
		t.Fatal(err)
	}
}

func TestDispatchRootTimeout(t *testing.T) {
	s := NewService(NewStore(), &recordingWriter{})
	s.SetPlatformDispatchEnabled(true)
	for _, want := range []time.Duration{30 * time.Second, 1250 * time.Millisecond, 2 * time.Minute} {
		if want != 30*time.Second {
			s.SetDispatchTimeout(want)
		}
		start := time.Now()
		id, deadline, err := s.BeginDispatchRoot(ActiveDeployment{})
		if err != nil {
			t.Fatal(err)
		}
		if deadline.Before(start.Add(want)) || deadline.After(time.Now().Add(want)) {
			t.Errorf("deadline %v outside expected %s window", deadline, want)
		}
		s.EndDispatchRoot(id, true)
	}
}

func TestDispatchRootDrainsAfterLastOutbound(t *testing.T) {
	for _, mode := range []string{"finish", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, _, _, _, app, dep := varsFixture(t)
				s.SetPlatformDispatchEnabled(true)
				s.SetDispatchTimeout(2 * time.Minute)
				active := ActiveDeployment{App: app, Deployment: dep}
				id, deadline, err := s.BeginDispatchRoot(active)
				if err != nil {
					t.Fatal(err)
				}
				root := s.dispatch.roots[id]
				released := make(chan struct{}, 2)
				s.HoldDispatchRoot(id, func() { released <- struct{}{} })
				// Use a live capability for FinishDispatch's caller authorization.
				kv := dep.KVNamespaces[0].ID
				caller := RuntimeCapability(active, RuntimeKV, kv)
				s.dispatch.leases = make(map[string]*dispatchLease)
				for _, token := range []string{"first", "last"} {
					s.dispatch.leases[token] = &dispatchLease{
						Root: id, Expires: deadline, Deadline: deadline,
						Started: true, OutboundExecution: true, Target: active,
						TransportToken: "transport", CallerToken: caller,
						Caller: RuntimeGrant{Kind: RuntimeKV, ResourceID: kv},
					}
				}
				s.EndDispatchRoot(id, false)
				if err := s.FinishDispatch(t.Context(), "transport", "first", false); err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * time.Second)
				if root.Context.Err() != nil || len(released) != 0 {
					t.Fatal("released with outbound work still running")
				}
				if err := s.FinishDispatch(t.Context(), "transport", "last", mode == "cancel"); err != nil {
					t.Fatal(err)
				}
				if !root.Expires.Equal(time.Now().Add(2 * time.Second)) {
					t.Fatalf("unexpected grace deadline %v", root.Expires)
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if root.Context.Err() == nil || len(released) != 1 {
					t.Fatal("root and endpoint did not drain after grace")
				}
				next, _, err := s.BeginDispatchRoot(active)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := s.dispatch.roots[id]; ok {
					t.Fatal("finished root still occupies admission slot")
				}
				s.EndDispatchRoot(next, true)
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if len(released) != 1 {
					t.Fatal("released endpoint twice")
				}
			})
		})
	}
}
