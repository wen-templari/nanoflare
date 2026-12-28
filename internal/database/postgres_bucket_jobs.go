package database

import (
	"context"

	"github.com/clas/nanoflare/internal/nanoflare"
)

func (p *Postgres) SaveBucketJob(ctx context.Context, j nanoflare.BucketJob) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO object_bucket_jobs(id,bucket_id,request_key,prefix,status,created_at,failure)
 VALUES ($1,$2,NULLIF($3,''),$4,$5,$6,$7)
 ON CONFLICT(id) DO UPDATE SET status=EXCLUDED.status,failure=EXCLUDED.failure`,
		j.ID, j.BucketID, j.RequestKey, j.PrefixDelete.Prefix, j.Status, j.CreatedAt, j.Failure)
	return err
}

func (p *Postgres) BucketJobs(ctx context.Context, q nanoflare.BucketJobQuery) ([]nanoflare.BucketJob, error) {
	query := `SELECT id,bucket_id,COALESCE(request_key,''),prefix,status,created_at,failure
 FROM object_bucket_jobs WHERE ($1='' OR bucket_id=$1) AND ($2='' OR id=$2) AND ($3='' OR request_key=$3)`
	if q.ActiveOnly {
		query += " AND status IN ('ENQUEUED','RUNNING')"
	}
	rows, err := p.db.QueryContext(ctx, query+" ORDER BY created_at DESC,id", q.BucketID, q.ID, q.RequestKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []nanoflare.BucketJob{}
	for rows.Next() {
		j := nanoflare.BucketJob{JobType: "prefixDelete"}
		if err := rows.Scan(&j.ID, &j.BucketID, &j.RequestKey, &j.PrefixDelete.Prefix, &j.Status, &j.CreatedAt, &j.Failure); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}
