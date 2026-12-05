package nanoflare

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

type WorkerReferences struct {
	Services          []string
	DispatchOutbounds []WorkerOutboundReference
}

type WorkerOutboundReference struct {
	Script      string `json:"script"`
	NamespaceID string `json:"namespace"`
}

func (s *Service) OrdinaryWorkerReferencesForOrg(orgID, appID string) (WorkerReferences, error) {
	app, err := s.appForOrg(orgID, appID)
	if err != nil {
		return WorkerReferences{}, err
	}
	records, err := s.store.ListDeployments()
	if err != nil {
		return WorkerReferences{}, err
	}
	return ordinaryWorkerReferences(app, records, map[string]bool{app.ID: true}), nil
}

func ordinaryWorkerReferences(target App, records []DeploymentRecord, deleting map[string]bool) WorkerReferences {
	refs := WorkerReferences{Services: []string{}, DispatchOutbounds: []WorkerOutboundReference{}}
	seenServices := map[string]bool{}
	seenOutbounds := map[[2]string]bool{}
	for _, record := range records {
		if !record.Active || record.App.OrgID != target.OrgID || deleting[record.App.ID] {
			continue
		}
		for _, binding := range record.Deployment.Services {
			if !seenServices[record.App.ID] && (binding.WorkerID == target.ID || (binding.WorkerID == "" && binding.Service == target.Name)) {
				seenServices[record.App.ID] = true
				refs.Services = append(refs.Services, record.App.Name)
			}
		}
		for _, binding := range record.Deployment.DispatchNamespaces {
			key := [2]string{record.App.ID, binding.NamespaceID}
			if !seenOutbounds[key] && binding.Outbound != nil && binding.Outbound.WorkerID == target.ID {
				seenOutbounds[key] = true
				refs.DispatchOutbounds = append(refs.DispatchOutbounds, WorkerOutboundReference{Script: record.App.Name, NamespaceID: binding.NamespaceID})
			}
		}
	}
	return refs
}

// Ordinary script names have their own account-scoped identity. Native display
// names are deliberately not adopted: they are not unique and may be unrelated.
func ordinaryScriptID(org, name string) (string, error) {
	if org == "" || strings.TrimSpace(org) != org || !platformName.MatchString(name) {
		return "", errors.New("script name must be 1-63 lowercase letters, digits, underscores or hyphens")
	}
	sum := sha256.Sum256([]byte("nanoflare-ordinary-script-v1\x00" + org + "\x00" + name))
	return "cf-worker-" + hex.EncodeToString(sum[:]), nil
}

func (s *Service) OrdinaryScriptForOrg(org, name string) (App, error) {
	id, err := ordinaryScriptID(org, name)
	if err != nil {
		return App{}, err
	}
	registered, lookupErr := s.store.OrdinaryServiceWorkerID(org, name)
	if lookupErr == nil {
		id = registered
	} else if !errors.Is(lookupErr, ErrAppNotFound) {
		return App{}, lookupErr
	}
	app, err := s.appForOrg(org, id)
	if err == nil && (app.Platform != nil || app.Name != name) {
		return App{}, ErrAppNotFound
	}
	return app, err
}

// EnsureOrdinaryScriptForOrg serializes identity creation with publication and
// deletion across service instances. The database primary key is the final
// uniqueness constraint. New Workers get native default ingress when a base
// hostname is configured. Existing identities retain their hostname unchanged.
func (s *Service) EnsureOrdinaryScriptForOrg(org, name, actor string) (App, error) {
	_, err := ordinaryScriptID(org, name)
	if err != nil {
		return App{}, err
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	release, err := s.store.LockDeploymentUpdates()
	if err != nil {
		return App{}, err
	}
	defer release()
	app, err := s.OrdinaryScriptForOrg(org, name)
	if !errors.Is(err, ErrAppNotFound) {
		return app, err
	}
	if _, err := s.store.GetOrganization(org); err != nil {
		return App{}, err
	}
	if err := s.enforceOrgLimit(org, "worker"); err != nil {
		return App{}, err
	}
	token, err := randomToken()
	if err != nil {
		return App{}, err
	}
	identity, err := randomToken()
	if err != nil {
		return App{}, err
	}
	app = App{ID: "cf-worker-" + identity, OrgID: org, Name: name, RuntimeToken: token, CreatedBy: actor, CreatedAt: time.Now().UTC()}
	for attempt := 0; attempt < 5; attempt++ {
		if s.baseHostname != "" {
			app.Hostname, err = s.generatedHostname(name, org, attempt)
			if err != nil {
				return App{}, err
			}
		}
		err = s.store.CreateOrdinaryService(org, name, app)
		if s.baseHostname == "" || !errors.Is(err, ErrAppExists) {
			return app, err
		}
	}
	return App{}, errors.New("could not generate unique hostname")
}
