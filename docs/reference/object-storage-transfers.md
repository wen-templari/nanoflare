# Object storage quotas, bucket jobs and direct transfers

Set a bucket's optional quota with the organization-scoped credential that provisions the bucket. It needs the `objects:write` scope.

```http
PATCH /v1/organizations/{orgID}/object-storage-buckets/{bucketID}
Content-Type: application/json

{"max_bytes":10000000000}
```

The PATCH and bucket reads return the configured `max_bytes`. The quota uses bytes, so this example sets 10 decimal GB. A quota can be set below existing usage. The bucket can still be read, deleted from, and overwritten without increasing its stored bytes. Any organization-wide cap also applies.

Worker binding `put` calls in dynamic dispatch still have a 10 MiB request limit. Direct single-part uploads declare the exact size and can be up to 64 MiB. Use multipart for larger objects. Multipart uploads declare each part's size and can contain up to 10,000 parts. Each part can be up to 5 GiB, and every non-final part must be at least 5 MiB. Nanoflare caps a multipart object at 5 TiB, subject to the provider and the bucket and organization quotas. Any lower limit on the public endpoint still applies.

## Empty a bucket without a Worker

Deleting a non-empty bucket returns HTTP 409 with `code` set to `bucket_not_empty`.
To remove the objects, submit a job with an organization credential that has
`objects:write`. This works after the last bound Worker has been deleted.

```http
POST /v1/organizations/{orgID}/object-storage-buckets/{bucketID}/jobs
Content-Type: application/json
Idempotency-Key: teardown-42

{"jobType":"prefixDelete","prefix":""}
```

**An explicit empty string deletes every object in the bucket.** To delete only
keys under a directory, supply a literal prefix such as `"logs/2026/"`. This
leaves `logs/2026`, `logs/20260/file` and other buckets untouched. Non-empty
prefixes must end in a slash. Missing, null, duplicate, absolute and noncanonical
prefixes are rejected, including repeated slashes, dot segments and `..` anywhere.

The response is HTTP 200 with a job descriptor, for example

```json
{
  "id": "abc123",
  "jobType": "prefixDelete",
  "prefixDelete": { "prefix": "" },
  "status": "ENQUEUED",
  "createdAt": "2026-12-28T12:00:00Z"
}
```

Use `objects:read` to poll the job or inspect the bucket's history.

```http
GET /v1/organizations/{orgID}/object-storage-buckets/{bucketID}/jobs/{jobID}
GET /v1/organizations/{orgID}/object-storage-buckets/{bucketID}/jobs
```

The first endpoint returns the descriptor. The second returns `{"jobs":[...]}`
in reverse creation order. Poll while the status is `ENQUEUED` or `RUNNING`.
On `FAILED`, inspect `failureReason`. Some objects may already have been deleted.
Treat `CANCELLED` as terminal too. There is no client cancellation endpoint.

After a full drain reaches `COMPLETED`, send
`DELETE /v1/organizations/{orgID}/object-storage-buckets/{bucketID}`.
Success returns HTTP 204 and removes job history and idempotency records.
An active job or deployment reference still prevents deletion. Stop writers
before teardown because new objects can be accepted as soon as the job finishes.

### Retries, uploads and recovery

- Send the same optional `Idempotency-Key` (1–255 bytes) on every retry. Keys are
  scoped to the bucket for its lifetime. Reusing a key returns the original job
  even after completion, protecting later writes. Changing the prefix with the
  same key returns 409. Use a new key to retry a failed job.
- One job can run per bucket. A request without a key for the same active prefix
  returns the active job. After it finishes, an unkeyed request starts a new
  deletion. Other submissions while a job is active return 409.
- Active matching upload sessions and pending writes block job creation with 409.
  Complete or abort those sessions, or wait for expiry and recovery. Jobs leave
  staging data and reservations to the regular transfer cleanup process.
- While the job is active, matching writes, deletes, new upload sessions and
  upload completions return 409. Reads and writes outside the prefix remain
  eligible. The storage lock serializes admission during each batch.
- The daemon processes up to 256 keys per S3 batch. PostgreSQL stores pending
  jobs across restarts. Each pass lists the first remaining page. An interrupted
  or partially failed deletion triggers a usage recount before the job resumes
  or reports failure. If storage is unavailable, reconciliation waits for it to
  recover. The job deletes current objects, leaving provider version history to
  the provider's retention policy.

## Configure the storage endpoint

- Set `S3_BUCKET_ADDRESSING=virtual-hosted` when the provider requires the bucket in the hostname, such as Alibaba Cloud OSS. Provision `S3_BUCKET` before startup. Use the base S3 API origin for `S3_ENDPOINT` and `S3_PUBLIC_ENDPOINT`. The resulting bucket hostname must resolve and have a matching TLS certificate for HTTPS.
- Set `S3_BUCKET_ADDRESSING=path` to use path-style requests and presigned URLs. With a custom endpoint and no override, public URLs use path-style addressing. The legacy `MINIO_BUCKET_ADDRESSING` setting still works.
- Set `S3_PUBLIC_ENDPOINT` to the browser-reachable HTTP(S) origin of the S3 API. Set `S3_REGION` if the S3 endpoint uses a region other than `us-east-1`. Use HTTPS for HTTPS Sites. Forward the original host and request path when proxying this endpoint. The matching `MINIO_*` variables remain available as fallbacks.
- Signed uploads require PostgreSQL and a separate S3 identity configured through `S3_UPLOAD_ACCESS_KEY` and `S3_UPLOAD_SECRET_KEY`. Grant that identity only `s3:PutObject` for `arn:aws:s3:::BUCKET/apps/object-storage-buckets/staged-uploads/*` and `arn:aws:s3:::BUCKET/apps/object-storage-buckets/buckets/*`, where `BUCKET` is `S3_BUCKET`. Amazon S3 and the bundled MinIO release authorize UploadPart with the same `s3:PutObject` action as a normal PUT. A leaked signing credential could therefore write directly to final keys and bypass Nanoflare quotas. Keep it in the server secret store, restrict access and rotate it if exposed. Give this identity no source read permission and keep the bucket private. The daemon's internal identity creates and completes multipart uploads and publishes verified objects.
- Configure S3 CORS for the consuming browser origins. Allow GET, HEAD, and PUT, and include `If-None-Match` and `Content-Type` in allowed request headers. Check the CORS response on the public endpoint including any reverse proxy.
- Configure staging object expiry and incomplete multipart abort as backstops for interrupted requests. Apply object expiry only to the `apps/object-storage-buckets/staged-uploads/` prefix. Leave staging objects for at least six hours and keep incomplete multipart uploads long enough for the largest transfers you support. If storage versioning is enabled, expire noncurrent staging versions too.
- The legacy internal endpoint that issued direct PUTs to the final key returns HTTP 410 after upgrade. Upgrade all Nanoflare instances, then drain previously issued URLs and their in-flight PUTs or revoke the signing credential used by those URLs before enabling bucket quotas.

## Worker binding

The same binding that can read or write the bucket can create transfer URLs for it. Return a URL to the browser only after applying the Site's own authorization to the requested key.

- `await env.OBJECTS.presignDownload(key)` returns a GET URL valid for five minutes.
- `await env.OBJECTS.createUpload(key, size)` returns `{ id, url, expires_at }`. PUT a fixed-length body such as a `Blob` to `url` with the header `If-None-Match: *`. The browser supplies the length from the body. Call `await env.OBJECTS.completeUpload(id)` after the PUT succeeds. Single-part URLs allow one hour to upload and an additional hour to complete after URL expiry.
- `await env.OBJECTS.createMultipartUpload(key, partSizes)` returns a session ID and expiry. Use `await env.OBJECTS.signUploadPart(id, partNumber)` for each one-based part number and PUT that part to its URL. Each signing request renews the session for 24 hours, and completion can run for an additional hour after URL expiry. Call `await env.OBJECTS.completeUpload(id)` after uploading every part. Nanoflare reads the part sizes and ETags directly from storage before completing the upload.
- `await env.OBJECTS.abortUpload(id)` aborts an unfinished session. The background cleanup removes staging data and releases reservations for expired sessions. A repeated completion returns the recorded object metadata while the session is retained.

Only completion publishes the key. Single-part uploads target staging and discard the staged payload after completion or abort. Multipart part URLs authorize a specific part of a pending upload at the final key. Worker writes to different keys can run concurrently. A write or delete for a key with an active upload or another mutation in progress returns HTTP 409. The quota includes committed bytes and positive growth reserved by active sessions. In-flight uploads also consume a separate staging budget based on the configured byte limit. An existing object above a lowered quota can still be replaced without growth. The daemon rebuilds usage for existing and interrupted buckets in the background. Quota-checked growth returns HTTP 503 while the bucket or its organization is waiting for a rebuild. The metrics view can show the last recorded usage during that interval.

An admitted buffered PUT can finish after a client disconnect. If its response is lost, Nanoflare checks the object with a separate timeout. A confirmed commit or definitive rejection releases the key immediately. An ambiguous provider outcome retains its reservation until recovery to guard against a late commit.

Deleting a bucket aborts its unfinished direct uploads. Background cleanup discards their staging data and aborts incomplete multipart uploads. A bucket still referenced by a deployment or protected by an outstanding storage mutation claim returns HTTP 409 on deletion.
