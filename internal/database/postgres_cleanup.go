package database

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/lib/pq"
)

func (p *Postgres) migrateCleanup(ctx context.Context) error {
	// Deliberately independent of workers: jobs must survive cascading deletes.
	_, err := p.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS deployment_object_deletions (
 worker_id text NOT NULL, object_key text NOT NULL, retry_at timestamptz NOT NULL DEFAULT now(),
 attempts integer NOT NULL DEFAULT 0,last_error text NOT NULL DEFAULT '', PRIMARY KEY(worker_id,object_key));
 CREATE INDEX IF NOT EXISTS deployment_deletions_due ON deployment_object_deletions(retry_at);
 CREATE TABLE IF NOT EXISTS deployment_cleanup_participants (
 id text PRIMARY KEY, started_at timestamptz NOT NULL DEFAULT now());`)
	return err
}

func objectArrays(keys []nanoflare.DeploymentObject) ([]string, []string) {
	workers, paths := make([]string, len(keys)), make([]string, len(keys))
	for i, k := range keys {
		workers[i], paths[i] = k.Worker, k.Key
	}
	return workers, paths
}

func (p *Postgres) QueueDeploymentObjects(keys []nanoflare.DeploymentObject) error {
	workers, paths := objectArrays(keys)
	_, err := p.db.Exec(`INSERT INTO deployment_object_deletions(worker_id,object_key)
 SELECT * FROM unnest($1::text[],$2::text[]) ON CONFLICT DO NOTHING`, pq.Array(workers), pq.Array(paths))
	return err
}

// The metadata deletion and its cleanup jobs commit together, including
// namespace and Worker deletion. JSON null represents deployments without assets.
func deleteDeploymentsTx(tx *sql.Tx, workers []string, id string) error {
	_, err := tx.Exec(`WITH removed AS (
 DELETE FROM deployments WHERE worker_id=ANY($1) OR id=NULLIF($2,'') RETURNING worker_id,object_key,assets
 ), keys AS (
 SELECT worker_id,object_key FROM removed UNION ALL
 SELECT worker_id,a->>'object_key' FROM removed,
 jsonb_array_elements(CASE WHEN jsonb_typeof(assets)='array' THEN assets ELSE '[]'::jsonb END) a
 ) INSERT INTO deployment_object_deletions(worker_id,object_key)
 SELECT worker_id,object_key FROM keys WHERE object_key<>'' ON CONFLICT DO NOTHING`, pq.Array(workers), id)
	return err
}

func (p *Postgres) PendingObjectDeletions(now time.Time, limit int) ([]nanoflare.ObjectDeletion, error) {
	rows, err := p.db.Query(`SELECT worker_id,object_key,retry_at,attempts,last_error FROM deployment_object_deletions WHERE retry_at<=$1 ORDER BY retry_at,worker_id,object_key LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []nanoflare.ObjectDeletion
	for rows.Next() {
		var j nanoflare.ObjectDeletion
		if err := rows.Scan(&j.Worker, &j.Key, &j.RetryAt, &j.Attempts, &j.LastError); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

func (p *Postgres) FinishObjectDeletion(j nanoflare.ObjectDeletion) error {
	if j.RetryAt.IsZero() {
		_, err := p.db.Exec(`DELETE FROM deployment_object_deletions WHERE worker_id=$1 AND object_key=$2`, j.Worker, j.Key)
		return err
	}
	_, err := p.db.Exec(`UPDATE deployment_object_deletions SET retry_at=$3,attempts=$4,last_error=$5 WHERE worker_id=$1 AND object_key=$2`, j.Worker, j.Key, j.RetryAt, j.Attempts, j.LastError)
	return err
}

// Participants must survive the loss of any or all pooled connections. An
// idle connection, timeout or missing heartbeat cannot prove a daemon stopped.
// Join under the publication guard before serving any traffic, including
// private runner requests. Only a clean shutdown clears membership.
func (p *Postgres) RegisterCleanupParticipant(ctx context.Context) error {
	if p.participant != "" {
		return errors.New("cleanup participant already registered")
	}
	release, err := p.lockOperation(ctx, deploymentUpdateLock)
	if err != nil {
		return err
	}
	defer release()
	id, err := randomToken()
	if err != nil {
		return err
	}
	if _, err = p.db.ExecContext(ctx, `INSERT INTO deployment_cleanup_participants(id) VALUES ($1)`, id); err != nil {
		return err
	}
	p.participant = id
	return nil
}

func (p *Postgres) CheckCleanupParticipant(ctx context.Context) error {
	if p.participant == "" {
		return errors.New("deployment cleanup requires daemon registration")
	}
	var sole bool
	if err := p.db.QueryRowContext(ctx, `SELECT count(*)=1 AND count(*) FILTER (WHERE id=$1)=1 FROM deployment_cleanup_participants`, p.participant).Scan(&sole); err != nil {
		return err
	}
	if !sole {
		return errors.New("deployment cleanup paused: verify deployment_cleanup_participants before resuming")
	}
	return nil
}

// Restrict the reference scan to Workers in this page. Include the separate
// management snapshot, which can point at an artifact independently of traffic.
func (p *Postgres) ReferencedDeploymentObjects(keys []nanoflare.DeploymentObject) (map[nanoflare.DeploymentObject]bool, error) {
	workers, paths := objectArrays(keys)
	rows, err := p.db.Query(`WITH refs AS (
 SELECT worker_id,object_key,assets FROM deployments WHERE worker_id=ANY($1)
 UNION ALL
 SELECT m.worker_id,a.payload->>'object_key',a.payload->'deployment'->'assets'
 FROM worker_management m JOIN deployment_artifacts a ON a.deployment_id=m.deployment_id
 WHERE m.worker_id=ANY($1)
 ), keys AS (
 SELECT worker_id,object_key FROM refs UNION ALL
 SELECT worker_id,a->>'object_key' FROM refs,
 jsonb_array_elements(CASE WHEN jsonb_typeof(assets)='array' THEN assets ELSE '[]'::jsonb END) a
 ) SELECT DISTINCT worker_id,object_key FROM keys WHERE object_key=ANY($2)`, pq.Array(workers), pq.Array(paths))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[nanoflare.DeploymentObject]bool{}
	for rows.Next() {
		var k nanoflare.DeploymentObject
		if err := rows.Scan(&k.Worker, &k.Key); err != nil {
			return nil, err
		}
		found[k] = true
	}
	return found, rows.Err()
}

func (p *Postgres) PendingPublications(ctx context.Context) ([]nanoflare.Publication, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT payload FROM deployment_publications
 WHERE COALESCE(payload->>'stage','') NOT IN ('route_published','failed','superseded')`)
	return readPublications(rows, err)
}

func (p *Postgres) RetentionRecords(ctx context.Context, includeKeys bool) ([]nanoflare.RetentionRecord, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT d.worker_id,d.id,d.created_at,
 d.active OR d.traffic_percent>0 OR m.deployment_id IS NOT NULL
 OR COALESCE(p.generation<>p.published_generation,false),
 CASE WHEN $1 THEN array_prepend(d.object_key,ARRAY(
 SELECT a->>'object_key' FROM jsonb_array_elements(
 CASE WHEN jsonb_typeof(d.assets)='array' THEN d.assets ELSE '[]'::jsonb END
 ) a WHERE a->>'object_key' IS NOT NULL)) END
 FROM deployments d LEFT JOIN worker_management m ON m.deployment_id=d.id
 LEFT JOIN worker_publications p ON p.worker_id=d.worker_id`, includeKeys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []nanoflare.RetentionRecord
	for rows.Next() {
		var r nanoflare.RetentionRecord
		var keys pq.StringArray
		if err := rows.Scan(&r.AppID, &r.ID, &r.CreatedAt, &r.Protected, &keys); err != nil {
			return nil, err
		}
		for _, key := range keys {
			if key != "" {
				r.Keys = append(r.Keys, nanoflare.DeploymentObject{Worker: r.AppID, Key: key})
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
