package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/clas/nanoflare/internal/nanoflare"
)

type createBucketJobInput struct {
	JobType string `json:"jobType" enum:"prefixDelete"`
	Prefix  string `json:"prefix" doc:"Use an empty string for the whole bucket or a directory ending in /."`
}

type bucketJobList struct {
	Jobs []nanoflare.BucketJob `json:"jobs" nullable:"false"`
}

// The empty string is destructive. Reject missing, null and duplicate fields
// instead of letting a later field silently replace a narrower prefix.
func decodeBucketJob(r io.Reader) (createBucketJobInput, error) {
	var input createBucketJobInput
	d := json.NewDecoder(r)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return input, nanoflare.ErrBucketJobInput
	}
	fields := map[string]*string{"jobType": &input.JobType, "prefix": &input.Prefix}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] == nil {
			return input, nanoflare.ErrBucketJobInput
		}
		value, err := d.Token()
		str, ok := value.(string)
		if err != nil || !ok {
			return input, nanoflare.ErrBucketJobInput
		}
		*fields[name] = str
		delete(fields, name)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return input, nanoflare.ErrBucketJobInput
	}
	return input, nil
}

func (s *Server) createBucketJob(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "objects:write") {
		return
	}
	defer r.Body.Close()
	input, err := decodeBucketJob(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if keys := r.Header.Values("Idempotency-Key"); len(keys) > 1 || len(keys) == 1 && (key == "" || len(key) > 255) {
		writeError(w, 400, errors.New("expected one Idempotency-Key of 1 to 255 bytes"))
		return
	}
	job, err := s.service.CreateBucketJob(r.Context(), controlOrgID(r), r.PathValue("bucketID"), input.JobType, &input.Prefix, key)
	if err != nil {
		writeBucketJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) readBucketJobs(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "objects:read") {
		return
	}
	id := r.PathValue("jobID")
	jobs, err := s.service.ListBucketJobs(r.Context(), controlOrgID(r), r.PathValue("bucketID"), id)
	if err != nil {
		writeBucketJobError(w, err)
		return
	}
	if id != "" {
		writeJSON(w, http.StatusOK, jobs[0])
		return
	}
	writeJSON(w, http.StatusOK, bucketJobList{Jobs: jobs})
}

func writeBucketJobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, nanoflare.ErrBucketJobNotFound), errors.Is(err, nanoflare.ErrObjectStorageBucketNotFound):
		writeError(w, 404, err)
	case errors.Is(err, nanoflare.ErrBucketJobInput):
		writeError(w, 400, err)
	case errors.Is(err, nanoflare.ErrBucketJobActive), errors.Is(err, nanoflare.ErrIdempotencyConflict), errors.Is(err, nanoflare.ErrObjectTransferConflict):
		writeError(w, 409, err)
	default:
		writeError(w, 503, nanoflare.ErrBucketJobsUnavailable)
	}
}
