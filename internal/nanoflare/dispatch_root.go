package nanoflare

import (
	"context"
	"time"
)

type dispatchRoot struct {
	Context      context.Context
	Cancel       context.CancelFunc
	InstanceID   string
	AppID        string
	DeploymentID string
	Objects      []DeploymentObject
	Deadline     time.Time
	Expires      time.Time
	Finished     bool
	Cancelled    bool
	Remaining    int
}

// BeginDispatchRoot is called by the trusted ingress gateway, not a public API.
// Its opaque ID binds child effects to the actual source request and revision.
func (s *Service) BeginDispatchRoot(active ActiveDeployment) (string, time.Time, error) {
	s.executionRegistration.RLock()
	defer s.executionRegistration.RUnlock()
	if !s.dispatch.enabled.Load() {
		return "", time.Time{}, ErrDispatchUnavailable
	}
	token, err := randomToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	deadline := now.Add(s.dispatch.timeout)
	s.dispatch.mu.Lock()
	defer s.dispatch.mu.Unlock()
	if s.dispatch.roots == nil {
		s.dispatch.roots = map[string]*dispatchRoot{}
	}
	for id, root := range s.dispatch.roots {
		if !now.Before(root.Expires) {
			if root.Cancel != nil {
				root.Cancel()
			}
			delete(s.dispatch.roots, id)
		}
	}
	if len(s.dispatch.roots) >= 1024 {
		return "", time.Time{}, ErrDispatchOverloaded
	}
	rootContext, rootCancel := context.WithDeadline(context.Background(), deadline)
	s.dispatch.roots[token] = &dispatchRoot{Context: rootContext, Cancel: rootCancel, AppID: active.App.ID, DeploymentID: active.Deployment.ID, Objects: DeploymentObjects(active.Deployment), Deadline: deadline, Expires: deadline, Remaining: defaultInvocationSubrequestBudget}
	return token, deadline, nil
}
func (s *Service) EndDispatchRoot(id string, cancel bool) {
	s.dispatch.mu.Lock()
	var observations []DispatchObservation
	root := s.dispatch.roots[id]
	if root == nil {
		s.dispatch.mu.Unlock()
		return
	}
	root.Finished = true
	if cancel {
		root.Cancelled = true
		root.Expires = minTime(root.Expires, time.Now())
		root.Cancel()
		for token, lease := range s.dispatch.leases {
			if lease.Root != id {
				continue
			}
			lease.Expires = minTime(lease.Expires, root.Expires)
			if event, ok := s.observeDispatchLocked(token, lease, "canceled"); ok {
				observations = append(observations, event)
			}
		}
	} else {
		s.drainDispatchRootLocked(id)
	}
	sink := s.dispatch.observe
	s.dispatch.mu.Unlock()
	if sink != nil {
		for _, event := range observations {
			sink(event)
		}
	}
}

// A response may finish before an outbound Worker's waitUntil tasks. Recheck
// after each completion so the last such task starts the normal grace period.
func (s *Service) drainDispatchRootLocked(id string) {
	root := s.dispatch.roots[id]
	if root == nil || !root.Finished || root.Cancelled {
		return
	}
	now := time.Now()
	expires := now.Add(2 * time.Second)
	if !expires.Before(root.Expires) {
		return
	}
	for _, lease := range s.dispatch.leases {
		if lease.Root == id && lease.OutboundExecution && lease.Started && !lease.Finished && now.Before(lease.Expires) {
			return
		}
	}
	root.Expires = expires
	for _, lease := range s.dispatch.leases {
		if lease.Root == id {
			lease.Expires = minTime(lease.Expires, expires)
		}
	}
	time.AfterFunc(time.Until(expires), root.Cancel)
}

// HoldDispatchRoot keeps a draining source pool alive through bounded background
// work. The root context covers deadline, early completion and cancellation.
func (s *Service) HoldDispatchRoot(id string, release func()) {
	s.dispatch.mu.Lock()
	root := s.dispatch.roots[id]
	s.dispatch.mu.Unlock()
	if root == nil {
		release()
		return
	}
	context.AfterFunc(root.Context, release)
}
