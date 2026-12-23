# Deployment retention

Nanoflare keeps inactive revisions indefinitely by default. To preview a
30-day policy that keeps at least the newest ten revisions per Worker, add
these flags to the existing `nanoflared` command and inspect the daemon logs.

```sh
-deployment-retention \
-deployment-retention-keep=10 \
-deployment-retention-age=720h \
-deployment-cleanup-dry-run
```

The preview runs at startup and hourly. It reports Worker and deployment IDs,
object counts and bytes from object storage. Shared keys count once, against
the last retiring owner. An old configuration revision may free zero bytes.
The preview leaves deployment records, files and queued cleanup jobs alone.
Remove `-deployment-cleanup-dry-run` to apply the enabled policies.

## Choosing a rollback window

The count and age tests must both pass. Age starts at deployment creation,
even for a version that was serving until recently. The count includes live
and staged revisions. Each service environment has its own Worker and window.
An old staged version outside the window can expire before it receives traffic.

Active revisions, every member of a traffic split, the management snapshot,
running executions and pending publication or rollback targets are protected.
Dispatch leases keep the selected revision and any outbound Worker snapshot
until the lease expires or is canceled, including the retry grace period.
An unacknowledged routing change pauses retention for that Worker.
Configuration changes can share a bundle and assets with older revisions.
Cleanup checks individual object keys across retained owners and executions.

Retirement removes the deployment and its unpinned artifact before file
deletion. Traffic history may still mention expired IDs. Rollback to an
expired revision fails without changing traffic. Choose a retained version
or redeploy the source with a new idempotency key. Historical publication
requests cannot restore a removed artifact.

## Recovering storage

- Enable `-deployment-orphan-grace=48h` to scan for unreferenced deployment
  files, including files from deleted Workers. The default of zero disables
  scanning. Use the dry-run flag first. Each pass starts at startup or 24
  hours after the previous pass completes. Only objects older than the grace
  period with a known modification time qualify. Choose a grace period longer
  than the longest upload and allow for clock skew.
- Set `DATABASE_URL` and configure S3 storage. Use a dedicated storage namespace
  for this database. An unrelated deployment that shares the same bucket and
  prefix can look orphaned. Upgrade all daemons before enabling cleanup.
  Execution leases are local to a daemon. Cleanup pauses when multiple
  registered daemons share the database. Run one daemon for cleanup.
- PostgreSQL records deletion work before uploads and atomically with
  deployment removal. Failed uploads and explicit Worker deletions use this
  queue even with retention disabled. The daemon processes up to 32 files
  every five seconds, independently of the limit of 32 retirements per pass.
  Full retirement batches resume after a minute. Failures appear in logs
  and `deployment_object_deletions`. Retry delay doubles from one minute
  to a maximum of 64 minutes. A clean restart resumes pending work.
- Do not apply age-based object lifecycle rules to `apps/`. An old bundle
  may still be serving traffic or backing a newer revision. Inactive revisions
  use distinct current keys, so rules for noncurrent object versions alone
  do not retire them. On versioned storage, deletion may leave historical
  provider versions subject to separate storage charges.

User bucket contents never expire under this policy. Empty the bucket before
deleting it. A nonempty bucket returns HTTP 409, including when its only
object has zero bytes. A failed storage check leaves the bucket registered.

## Recovering after an unclean shutdown

Every daemon registers in `deployment_cleanup_participants` before accepting
runtime requests. Losing a PostgreSQL connection does not release this
registration. Expiring registrations by age could delete assets still used
by a running daemon.

A crash or failed shutdown can leave an extra registration and pause cleanup.
To recover, stop all daemons using this database and prevent automatic
restarts. Only after confirming they are all stopped, run
`DELETE FROM deployment_cleanup_participants;` in the Nanoflare database.
Start one daemon. It registers again and resumes the existing deletion queue.
Never clear registrations while a daemon might still be serving requests.
