package nanoflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

type App struct {
	Platform      *WorkerPlatform   `json:"platform,omitempty"`
	ID            string            `json:"id"`
	OrgID         string            `json:"org_id,omitempty"`
	Name          string            `json:"name"`
	Hostname      string            `json:"hostname"`
	Auth          AuthConfig        `json:"auth,omitempty"`
	ExternalID    string            `json:"external_id,omitempty"`
	OAuthClientID string            `json:"oauth_client_id,omitempty"`
	CreatedBy     string            `json:"created_by,omitempty"`
	RuntimeToken  string            `json:"-"`
	SecretValues  map[string]string `json:"-"`
	CreatedAt     time.Time         `json:"created_at"`
}

type AuthConfig struct {
	ProtectedRoutes []string `json:"protected_routes,omitempty"`
}

type Deployment struct {
	ID                   string               `json:"id"`
	AppID                string               `json:"app_id"`
	CommitHash           string               `json:"commit_hash,omitempty"`
	CommitMessage        string               `json:"commit_message,omitempty"`
	CreatedBy            string               `json:"created_by,omitempty"`
	Files                []WorkerFile         `json:"files"`
	Assets               []AssetFile          `json:"assets,omitempty"`
	Entrypoint           string               `json:"entrypoint"`
	Format               string               `json:"format"`
	CompatibilityDate    string               `json:"compatibility_date"`
	Observability        *WorkerObservability `json:"observability,omitempty"`
	sourceMaps           map[string]string
	CompatibilityFlags   []string                     `json:"compatibility_flags,omitempty"`
	DNS                  DNSSelection                 `json:"dns,omitempty"`
	Triggers             TriggerConfig                `json:"triggers,omitempty"`
	Vars                 map[string]json.RawMessage   `json:"vars,omitempty"`
	KVNamespaces         []KVBinding                  `json:"kv_namespaces,omitempty"`
	Databases            []DatabaseBinding            `json:"db,omitempty"`
	ObjectStorageBuckets []ObjectStorageBucketBinding `json:"object_storage_buckets,omitempty"`
	DispatchNamespaces   []DispatchBinding            `json:"dispatch_namespaces,omitempty"`
	Services             []ServiceBinding             `json:"services,omitempty"`
	AssetConfig          AssetConfig                  `json:"asset_config,omitempty"`
	BundleSize           int64                        `json:"-"`
	ObjectKey            string                       `json:"-"`
	Port                 int                          `json:"port"` // Deprecated; retained for stored deployment compatibility.
	CreatedAt            time.Time                    `json:"created_at"`
}

type ActiveDeployment struct {
	RuntimeInstance string     `json:"runtime_instance,omitempty"`
	SocketPath      string     `json:"socket_path,omitempty"`
	App             App        `json:"app"`
	Deployment      Deployment `json:"deployment"`
	TrafficPercent  int        `json:"traffic_percent"`
}

type DeploymentRecord struct {
	App            App
	Deployment     Deployment
	Active         bool
	TrafficPercent int
}

type DeploymentTraffic struct {
	ID             string `json:"id"`
	TrafficPercent int    `json:"traffic_percent"`
}

type CreateAppInput struct {
	OrgID         string     `json:"-"`
	Name          string     `json:"name"`
	Hostname      string     `json:"hostname"`
	Auth          AuthConfig `json:"auth,omitempty"`
	ExternalID    string     `json:"external_id,omitempty"`
	OAuthClientID string     `json:"-"`
	CreatedBy     string     `json:"-"`
}

type CreateKVNamespaceInput struct {
	OrgID         string `json:"-"`
	Name          string `json:"name"`
	ExternalID    string `json:"external_id,omitempty"`
	OAuthClientID string `json:"-"`
}

type CreateDatabaseInput struct {
	OrgID    string `json:"-"`
	Name     string `json:"name"`
	MaxBytes *int64 `json:"max_bytes,omitempty"`
}

type UpdateKVNamespaceInput struct {
	Name string `json:"name"`
}

type CreateObjectStorageBucketInput struct {
	OrgID         string `json:"-"`
	Name          string `json:"name"`
	ExternalID    string `json:"external_id,omitempty"`
	OAuthClientID string `json:"-"`
}

type UpdateObjectStorageBucketInput struct {
	Name     string `json:"name,omitempty"`
	MaxBytes *int64 `json:"max_bytes,omitempty" minimum:"0"`
}

type UpdateAppInput struct {
	Hostname *string     `json:"hostname,omitempty" doc:"DNS hostname; globally unique. DNS and TLS must be configured externally."`
	Auth     *AuthConfig `json:"auth,omitempty"`
}

func (input *UpdateAppInput) UnmarshalJSON(data []byte) error {
	type updateAppInput UpdateAppInput
	var decoded updateAppInput
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if hostname, present := fields["hostname"]; present && bytes.Equal(bytes.TrimSpace(hostname), []byte("null")) {
		return errors.New("hostname cannot be null")
	}
	*input = UpdateAppInput(decoded)
	return nil
}

// UpdateVarsInput replaces all plain variables while preserving the live artifact.
type UpdateVarsInput struct {
	Vars                 map[string]json.RawMessage `json:"vars" doc:"Complete replacement map. An empty object clears all plain variables; missing or null is invalid."`
	ExpectedDeploymentID string                     `json:"expected_deployment_id" minLength:"1" maxLength:"256" doc:"Must be the sole active deployment receiving 100% of traffic."`
	IdempotencyKey       string                     `json:"idempotency_key" minLength:"1" maxLength:"256" doc:"Worker-scoped retry key. Identical retries return the original revision without reactivating it."`
	CommitMessage        string                     `json:"commit_message,omitempty" maxLength:"4096" doc:"Optional caller publication marker, saved in deployment history."`
	CreatedBy            string                     `json:"-"`
}

func (input *UpdateVarsInput) UnmarshalJSON(data []byte) error {
	type alias UpdateVarsInput
	var value alias
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.Vars == nil {
		return errors.New("vars must be an object (use {} to clear variables)")
	}
	*input = UpdateVarsInput(value)
	return nil
}

type VarsUpdateResult struct {
	ID               string    `json:"id"`
	BaseDeploymentID string    `json:"base_deployment_id"`
	CommitMessage    string    `json:"commit_message,omitempty"`
	CreatedBy        string    `json:"created_by,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// VarsUpdateOperation persists the request outcome separately from deployment
// history so retries never reactivate a revision that has since been superseded.
type VarsUpdateOperation struct {
	AppID       string
	Key         string
	Fingerprint string
	Status      string // pending, rolling_back, succeeded, failed
	Result      VarsUpdateResult
}

type DeployInput struct {
	ExpectedActiveTraffic *[]DeploymentTraffic         `json:"expected_active_traffic,omitempty"`
	IdempotencyKey        string                       `json:"idempotency_key,omitempty"`
	CommitHash            string                       `json:"commit_hash,omitempty"`
	CommitMessage         string                       `json:"commit_message,omitempty"`
	CreatedBy             string                       `json:"-"`
	Files                 []WorkerFile                 `json:"files"`
	Assets                []AssetFile                  `json:"assets,omitempty"`
	Entrypoint            string                       `json:"entrypoint,omitempty"`
	Format                string                       `json:"format,omitempty"`
	CompatibilityDate     string                       `json:"compatibility_date"`
	Observability         *WorkerObservability         `json:"observability,omitempty"`
	SourceMaps            map[string]string            `json:"source_maps,omitempty"`
	CompatibilityFlags    []string                     `json:"compatibility_flags,omitempty"`
	DNS                   DNSSelection                 `json:"dns,omitempty"`
	Triggers              TriggerConfig                `json:"triggers,omitempty"`
	Vars                  map[string]json.RawMessage   `json:"vars,omitempty"`
	KVNamespaces          []KVBinding                  `json:"kv_namespaces,omitempty"`
	Databases             []DatabaseBinding            `json:"db,omitempty"`
	ObjectStorageBuckets  []ObjectStorageBucketBinding `json:"object_storage_buckets,omitempty"`
	DispatchNamespaces    []DispatchBinding            `json:"dispatch_namespaces,omitempty"`
	Services              []ServiceBinding             `json:"services,omitempty"`
	AssetConfig           AssetConfig                  `json:"asset_config,omitempty"`
}

type WorkerDeployment struct {
	ID                   string                       `json:"id"`
	CommitHash           string                       `json:"commit_hash,omitempty"`
	CommitMessage        string                       `json:"commit_message,omitempty"`
	CreatedBy            string                       `json:"created_by,omitempty"`
	Entrypoint           string                       `json:"entrypoint"`
	Format               string                       `json:"format"`
	BundleSize           int64                        `json:"bundle_size"`
	AssetCount           int                          `json:"asset_count,omitempty"`
	CompatibilityDate    string                       `json:"compatibility_date"`
	CompatibilityFlags   []string                     `json:"compatibility_flags,omitempty"`
	DNS                  DNSSelection                 `json:"dns,omitempty"`
	Triggers             TriggerConfig                `json:"triggers,omitempty"`
	Vars                 map[string]json.RawMessage   `json:"vars,omitempty"`
	KVNamespaces         []KVBinding                  `json:"kv_namespaces,omitempty"`
	Databases            []DatabaseBinding            `json:"db,omitempty"`
	ObjectStorageBuckets []ObjectStorageBucketBinding `json:"object_storage_buckets,omitempty"`
	DispatchNamespaces   []DispatchBinding            `json:"dispatch_namespaces,omitempty"`
	Services             []ServiceBinding             `json:"services,omitempty"`
	AssetConfig          AssetConfig                  `json:"asset_config,omitempty"`
	Bindings             []Binding                    `json:"bindings,omitempty"`
	Port                 int                          `json:"port"`
	TrafficPercent       int                          `json:"traffic_percent"`
	CreatedAt            time.Time                    `json:"created_at"`
}

// RuntimeRevisionStatus describes observed runtime state, independently of stored traffic.
type RuntimeRevisionStatus struct {
	AppID        string `json:"worker_id"`
	DeploymentID string `json:"deployment_id"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
}

type WorkerDetail struct {
	Runtime    []RuntimeRevisionStatus `json:"runtime,omitempty"`
	App        App                     `json:"app"`
	Deployment *WorkerDeployment       `json:"deployment,omitempty"`
	Secrets    []Secret                `json:"secrets,omitempty"`
}

type ConsoleDeployment struct {
	ID                 string        `json:"id"`
	AppID              string        `json:"app_id"`
	AppName            string        `json:"app_name"`
	Hostname           string        `json:"hostname"`
	CommitHash         string        `json:"commit_hash,omitempty"`
	CommitMessage      string        `json:"commit_message,omitempty"`
	CreatedBy          string        `json:"created_by,omitempty"`
	Entrypoint         string        `json:"entrypoint"`
	Format             string        `json:"format"`
	BundleSize         int64         `json:"bundle_size"`
	AssetCount         int           `json:"asset_count,omitempty"`
	CompatibilityDate  string        `json:"compatibility_date"`
	CompatibilityFlags []string      `json:"compatibility_flags,omitempty"`
	DNS                DNSSelection  `json:"dns,omitempty"`
	Triggers           TriggerConfig `json:"triggers,omitempty"`
	State              string        `json:"state" enum:"active,inactive"`
	TrafficPercent     int           `json:"traffic_percent"`
	CreatedAt          time.Time     `json:"created_at"`
}

type BindingKind string

const (
	BindingKindKV                  BindingKind = "kv"
	BindingKindDatabase            BindingKind = "db"
	BindingKindAsset               BindingKind = "asset"
	BindingKindObjectStorageBucket BindingKind = "object_storage_bucket"
	BindingKindService             BindingKind = "service"
)

type Binding struct {
	Kind          BindingKind `json:"kind" enum:"kv,db,asset,object_storage_bucket,service"`
	Binding       string      `json:"binding"`
	NamespaceID   string      `json:"namespace_id,omitempty"`
	NamespaceName string      `json:"namespace_name,omitempty"`
	DatabaseID    string      `json:"database_id,omitempty"`
	DatabaseName  string      `json:"database_name,omitempty"`
	BucketID      string      `json:"bucket_id,omitempty"`
	BucketName    string      `json:"bucket_name,omitempty"`
	AssetCount    int         `json:"asset_count,omitempty"`
	Service       string      `json:"service,omitempty"`
}

type Secret struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SecretRecord struct {
	Secret
	Nonce      []byte `json:"-"`
	Ciphertext []byte `json:"-"`
}

type ControlRefreshToken struct {
	TokenHash string
	UserID    string
	ExpiresAt time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
}

type PersonalAccessToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	UserID     string     `json:"user_id"`
	OrgID      string     `json:"org_id,omitempty"`
	ScopeType  string     `json:"scope_type"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	TokenHash  string     `json:"-"`
}

type PersonalAccessTokenCreated struct {
	PersonalAccessToken
	Token string `json:"access_token"`
}

type PutSecretInput struct {
	Value string `json:"value"`
}

// WorkerFile carries either JavaScript Content or binary Wasm (base64 in JSON).
type WorkerFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Content string `json:"content"`
	Wasm    []byte `json:"wasm,omitempty"`
}

type AssetFile struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type,omitempty"`
	ObjectKey   string `json:"object_key,omitempty"`
	Data        []byte `json:"data,omitempty"`
}

type AssetConfig struct {
	Binding          string         `json:"binding,omitempty"`
	HTMLHandling     string         `json:"html_handling,omitempty"`
	NotFoundHandling string         `json:"not_found_handling,omitempty"`
	RunWorkerFirst   RunWorkerFirst `json:"run_worker_first,omitempty"`
}

type TriggerConfig struct {
	Crons []string `json:"crons,omitempty"`
}

// DNSSelection chooses a platform-managed resolver profile. An empty profile
// inherits the platform default.
type DNSSelection struct {
	Profile string `json:"profile,omitempty"`
}

type KVBinding struct {
	Binding   string `json:"binding"`
	ID        string `json:"id"`
	PreviewID string `json:"preview_id,omitempty"`
}

type DatabaseBinding struct {
	Binding    string `json:"binding"`
	DatabaseID string `json:"database_id"`
}

type ObjectStorageBucketBinding struct {
	Binding  string `json:"binding"`
	BucketID string `json:"bucket_id"`
}

// ServiceBinding accepts an immutable WorkerID or an unambiguous legacy public
// Worker name within the caller organization. Private targets require WorkerID.
type ServiceBinding struct {
	Execution string `json:"execution,omitempty"`
	WorkerID  string `json:"worker_id,omitempty"`
	Binding   string `json:"binding"`
	Service   string `json:"service,omitempty"`
}

func (d *DeployInput) UnmarshalJSON(data []byte) error {
	type deployInputAlias DeployInput
	type deployInputCompat struct {
		deployInputAlias
		ObjectStorageBucket []ObjectStorageBucketBinding `json:"object_storage_bucket"`
	}
	var value deployInputCompat
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*d = DeployInput(value.deployInputAlias)
	if len(d.ObjectStorageBuckets) == 0 && len(value.ObjectStorageBucket) > 0 {
		d.ObjectStorageBuckets = value.ObjectStorageBucket
	}
	return nil
}

type KVNamespace struct {
	ID            string    `json:"id"`
	OrgID         string    `json:"org_id,omitempty"`
	Name          string    `json:"name"`
	ExternalID    string    `json:"external_id,omitempty"`
	OAuthClientID string    `json:"oauth_client_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type Database struct {
	ID        string    `json:"id"`
	OrgID     string    `json:"org_id,omitempty"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	MaxBytes  int64     `json:"max_bytes,omitempty"`
}

// DatabaseReplicationStatus is the safe, per-database view of Litestream's
// local control socket. It intentionally never contains replica credentials.
type DatabaseReplicationStatus struct {
	Enabled            bool                   `json:"enabled"`
	State              string                 `json:"state"`
	LastSyncAt         *time.Time             `json:"last_sync_at,omitempty"`
	EarliestRecoveryAt *time.Time             `json:"earliest_recovery_at,omitempty"`
	RestorePoints      []DatabaseRestorePoint `json:"restore_points,omitempty"`
	SyncAgeSeconds     float64                `json:"sync_age_seconds,omitempty"`
	LocalTXID          uint64                 `json:"local_txid,omitempty"`
	WALBytes           int64                  `json:"wal_bytes,omitempty"`
	RecoveryHours      int                    `json:"recovery_hours"`
	DaemonVersion      string                 `json:"daemon_version,omitempty"`
	Error              string                 `json:"error,omitempty"`
}

// DatabaseRestorePoint is a snapshot checkpoint published by Litestream.
// Choosing it avoids asking operators to infer a valid timestamp from WAL files.
type DatabaseRestorePoint struct {
	Timestamp time.Time `json:"timestamp"`
	TXID      string    `json:"txid,omitempty"`
}

type RestoreDatabaseInput struct {
	// Timestamp is RFC3339 in UTC. An empty value restores the latest replica.
	Timestamp string `json:"timestamp,omitempty"`
}

type RestoreDatabaseResult struct {
	RestoredAt time.Time  `json:"restored_at"`
	Timestamp  *time.Time `json:"timestamp,omitempty"`
}

type ObjectStorageBucket struct {
	MaxBytes      *int64    `json:"max_bytes,omitempty"`
	ID            string    `json:"id"`
	OrgID         string    `json:"org_id,omitempty"`
	Name          string    `json:"name"`
	ExternalID    string    `json:"external_id,omitempty"`
	OAuthClientID string    `json:"oauth_client_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	PasswordHash []byte    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type UserOIDCIdentity struct {
	UserID    string    `json:"user_id"`
	Issuer    string    `json:"issuer"`
	Subject   string    `json:"subject"`
	CreatedAt time.Time `json:"created_at"`
}

type Organization struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	UsageLevel           string    `json:"usage_level"`
	PartnerIntegrationID string    `json:"partner_integration_id,omitempty"`
	ExternalAccountID    string    `json:"external_account_id,omitempty"`
	Role                 string    `json:"role,omitempty"`
	Scopes               []string  `json:"scopes,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
}

type OrganizationMembership struct {
	UserID    string    `json:"user_id"`
	UserEmail string    `json:"user_email,omitempty"`
	OrgID     string    `json:"org_id"`
	Role      string    `json:"role"`
	Scopes    []string  `json:"scopes"`
	CreatedAt time.Time `json:"created_at"`
}

type OrganizationInvite struct {
	ID           string     `json:"id"`
	TokenHash    string     `json:"-"`
	OrgID        string     `json:"org_id"`
	OrgName      string     `json:"org_name,omitempty"`
	Email        string     `json:"email"`
	Role         string     `json:"role"`
	Scopes       []string   `json:"scopes"`
	InviterID    string     `json:"inviter_id"`
	InviterEmail string     `json:"inviter_email,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at"`
	AcceptedAt   *time.Time `json:"accepted_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type RunWorkerFirst []string

const runWorkerFirstAlways = "\x00always"

func (r RunWorkerFirst) Always() bool {
	return len(r) == 1 && r[0] == runWorkerFirstAlways
}

func (r RunWorkerFirst) Routes() []string {
	if r.Always() {
		return nil
	}
	return []string(r)
}

func (r RunWorkerFirst) MarshalJSON() ([]byte, error) {
	if r.Always() {
		return []byte("true"), nil
	}
	return json.Marshal([]string(r))
}

func (r *RunWorkerFirst) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	switch {
	case bytes.Equal(data, []byte("true")):
		*r = RunWorkerFirst{runWorkerFirstAlways}
		return nil
	case bytes.Equal(data, []byte("false")), bytes.Equal(data, []byte("null")):
		*r = nil
		return nil
	case len(data) > 0 && data[0] == '[':
		var routes []string
		if err := json.Unmarshal(data, &routes); err != nil {
			return err
		}
		*r = RunWorkerFirst(routes)
		return nil
	default:
		return errors.New(`run_worker_first must be true, false, or an array of route patterns`)
	}
}

type WorkerOutputLine struct {
	OrgID              string    `json:"org_id,omitempty"`
	NamespaceID        string    `json:"namespace_id,omitempty"`
	CustomerID         string    `json:"customer_id,omitempty"`
	RequestChainID     string    `json:"request_chain_id,omitempty"`
	InvocationID       string    `json:"invocation_id,omitempty"`
	ParentInvocationID string    `json:"parent_invocation_id,omitempty"`
	Timestamp          time.Time `json:"timestamp"`
	Level              string    `json:"level"`
	Message            string    `json:"message"`
	AppID              string    `json:"app_id,omitempty"`
	DeploymentID       string    `json:"deployment_id,omitempty"`
}

type WorkerStatusCode struct {
	Code  string  `json:"code"`
	Value float64 `json:"value"`
}

type WorkerTrafficDuration struct {
	DurationMsAvg       float64   `json:"duration_ms_avg"`
	DurationMsP95       float64   `json:"duration_ms_p95"`
	DurationMsPerSecond float64   `json:"duration_ms_per_second"`
	DurationSeries      []float64 `json:"duration_series"`
}

type WorkerTraffic struct {
	Available         bool               `json:"available"`
	RequestsPerSecond float64            `json:"requests_per_second"`
	P95Latency        float64            `json:"p95_latency"`
	ErrorRate         float64            `json:"error_rate"`
	Invocations       float64            `json:"invocations"`
	Errors            float64            `json:"errors"`
	BundleSize        int64              `json:"bundle_size"`
	Traffic           []float64          `json:"traffic"`
	StatusCodes       []WorkerStatusCode `json:"status_codes"`
	WorkerTrafficDuration
}

type KVNamespaceMetrics struct {
	Available bool  `json:"available"`
	Reads     int64 `json:"reads"`
	Writes    int64 `json:"writes"`
	Size      int64 `json:"size"`
}

type KVNamespaceMetricsItem struct {
	NamespaceID string `json:"namespace_id"`
	KVNamespaceMetrics
}

type RepositoryPoolStats struct {
	MaxOpenConnections int   `json:"max_open_connections"`
	OpenConnections    int   `json:"open_connections"`
	InUse              int   `json:"in_use"`
	Idle               int   `json:"idle"`
	WaitCount          int64 `json:"wait_count"`
	WaitDurationMS     int64 `json:"wait_duration_ms"`
	MaxIdleClosed      int64 `json:"max_idle_closed"`
	MaxIdleTimeClosed  int64 `json:"max_idle_time_closed"`
	MaxLifetimeClosed  int64 `json:"max_lifetime_closed"`
}

type ObjectStorageBucketMetrics struct {
	Available   bool  `json:"available"`
	Reads       int64 `json:"reads"`
	Writes      int64 `json:"writes"`
	Size        int64 `json:"size"`
	ObjectCount int64 `json:"object_count"`
}

type ObjectStorageBucketMetricsItem struct {
	BucketID string `json:"bucket_id"`
	ObjectStorageBucketMetrics
}

type DatabaseMetrics struct {
	Available          bool    `json:"available"`
	Queries            int64   `json:"queries"`
	ReadQueries        int64   `json:"read_queries"`
	WriteQueries       int64   `json:"write_queries"`
	RowsRead           int64   `json:"rows_read"`
	RowsReturned       int64   `json:"rows_returned"`
	RowsWritten        int64   `json:"rows_written"`
	StorageBytes       int64   `json:"storage_bytes"`
	TableCount         int64   `json:"table_count"`
	TotalDurationMS    float64 `json:"total_duration_ms"`
	P50DurationMS      float64 `json:"p50_duration_ms"`
	P99DurationMS      float64 `json:"p99_duration_ms"`
	DurationBucket0_5  int64   `json:"duration_bucket_0_5"`
	DurationBucket1    int64   `json:"duration_bucket_1"`
	DurationBucket2_5  int64   `json:"duration_bucket_2_5"`
	DurationBucket5    int64   `json:"duration_bucket_5"`
	DurationBucket10   int64   `json:"duration_bucket_10"`
	DurationBucket25   int64   `json:"duration_bucket_25"`
	DurationBucket50   int64   `json:"duration_bucket_50"`
	DurationBucket100  int64   `json:"duration_bucket_100"`
	DurationBucket250  int64   `json:"duration_bucket_250"`
	DurationBucket500  int64   `json:"duration_bucket_500"`
	DurationBucket1000 int64   `json:"duration_bucket_1000"`
	DurationBucketInf  int64   `json:"duration_bucket_inf"`
}

type DatabaseMetricsItem struct {
	DatabaseID string `json:"database_id"`
	DatabaseMetrics
}

type MetricPoint struct {
	Timestamp time.Time `json:"timestamp"`
	Value     float64   `json:"value"`
}

type DatabaseMetricsTimeseries struct {
	Available       bool          `json:"available"`
	Queries         []MetricPoint `json:"queries"`
	ReadQueries     []MetricPoint `json:"read_queries"`
	WriteQueries    []MetricPoint `json:"write_queries"`
	RowsRead        []MetricPoint `json:"rows_read"`
	RowsReturned    []MetricPoint `json:"rows_returned"`
	RowsWritten     []MetricPoint `json:"rows_written"`
	StorageBytes    []MetricPoint `json:"storage_bytes"`
	TableCount      []MetricPoint `json:"table_count"`
	DurationTotalMS []MetricPoint `json:"duration_total_ms"`
	P50LatencyMS    []MetricPoint `json:"p50_latency_ms"`
	P95LatencyMS    []MetricPoint `json:"p95_latency_ms"`
	P99LatencyMS    []MetricPoint `json:"p99_latency_ms"`
}

type KVNamespaceMetricsTimeseries struct {
	Available bool          `json:"available"`
	Reads     []MetricPoint `json:"reads"`
	Writes    []MetricPoint `json:"writes"`
	Size      []MetricPoint `json:"size"`
}

type ObjectStorageBucketMetricsTimeseries struct {
	Available bool          `json:"available"`
	Reads     []MetricPoint `json:"reads"`
	Writes    []MetricPoint `json:"writes"`
	Size      []MetricPoint `json:"size"`
}

type WorkerStatusCodeTimeseries struct {
	Code   string        `json:"code"`
	Points []MetricPoint `json:"points"`
}

type WorkerMetricsTimeseries struct {
	Available              bool                         `json:"available"`
	TotalRequests          []MetricPoint                `json:"total_requests"`
	Invocations            []MetricPoint                `json:"invocations"`
	Requests               []MetricPoint                `json:"requests"`
	Errors                 []MetricPoint                `json:"errors"`
	ErrorRate              []MetricPoint                `json:"error_rate"`
	P95LatencyMS           []MetricPoint                `json:"p95_latency_ms"`
	StatusCodes            []WorkerStatusCodeTimeseries `json:"status_codes"`
	DurationAvgMS          []MetricPoint                `json:"duration_avg_ms"`
	DurationP95MS          []MetricPoint                `json:"duration_p95_ms"`
	DurationMSPerSecond    []MetricPoint                `json:"duration_ms_per_second"`
	CPUAccountingAvailable bool                         `json:"cpu_accounting_available"`
	DurationP90MS          []MetricPoint                `json:"duration_p90_ms"`
}

type DatabaseQueryMetricsInput struct {
	DatabaseID   string
	DurationMS   float64
	RowsRead     int64
	RowsReturned int64
	RowsWritten  int64
	ChangedDB    bool
	SizeAfter    int64
	TableCount   int64
}

type WorkerKVKey struct {
	Key  string `json:"key"`
	Size int64  `json:"size"`
}

type RuntimeKVPutOptions struct {
	Expiration *time.Time
}

type RuntimeKVListOptions struct {
	Prefix string
	Cursor string
	Limit  int
}

type RuntimeKVListKey struct {
	Name       string `json:"name"`
	Expiration *int64 `json:"expiration,omitempty"`
}

type RuntimeKVListResult struct {
	Keys         []RuntimeKVListKey `json:"keys"`
	ListComplete bool               `json:"list_complete"`
	Cursor       string             `json:"cursor,omitempty"`
}

type ObjectHTTPMetadata struct {
	ContentType string `json:"contentType,omitempty"`
}

type ObjectInfo struct {
	MutationID   string             `json:"-"`
	Key          string             `json:"key"`
	Size         int64              `json:"size"`
	ETag         string             `json:"etag,omitempty"`
	HTTPETag     string             `json:"httpEtag,omitempty"`
	Uploaded     time.Time          `json:"uploaded"`
	HTTPMetadata ObjectHTTPMetadata `json:"httpMetadata,omitempty"`
}

type ObjectBody struct {
	ObjectInfo
	Body []byte `json:"-"`
}
