package api

import (
	"net/http"

	"github.com/clas/nanoflare/internal/nanoflare"
)

func (s *Server) cfR2BucketByName(org, name string) (nanoflare.ObjectStorageBucket, error) {
	buckets, err := s.service.ListObjectStorageBucketsForOrg(org)
	if err != nil {
		return nanoflare.ObjectStorageBucket{}, err
	}
	for _, bucket := range buckets {
		if bucket.Name == name {
			return bucket, nil
		}
	}
	return nanoflare.ObjectStorageBucket{}, nanoflare.ErrObjectStorageBucketNotFound
}

func (s *Server) cfR2Bucket(w http.ResponseWriter, r *http.Request, name string) {
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) != 0 || len(r.Header.Values("cf-r2-jurisdiction")) != 0 {
		cfError(w, 422, "customer identity and R2 jurisdiction selectors are unsupported")
		return
	}
	if !s.cfScopes(w, r, "objects:read") {
		return
	}
	bucket, err := s.cfR2BucketByName(controlOrgID(r), name)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	cfJSON(w, map[string]any{"name": bucket.Name, "creation_date": bucket.CreatedAt})
}
