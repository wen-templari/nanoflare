package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	t.Setenv("NANOFLARE_TEST_EXISTING", "shell")
	if err := os.WriteFile(path, []byte("# comment\nNANOFLARE_TEST_ONE=one\nexport NANOFLARE_TEST_TWO=\"two words\"\nNANOFLARE_TEST_THREE='three words'\nNANOFLARE_TEST_EXISTING=file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := loadEnvFile(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("NANOFLARE_TEST_ONE"); got != "one" {
		t.Fatalf("NANOFLARE_TEST_ONE = %q, want one", got)
	}
	if got := os.Getenv("NANOFLARE_TEST_TWO"); got != "two words" {
		t.Fatalf("NANOFLARE_TEST_TWO = %q, want two words", got)
	}
	if got := os.Getenv("NANOFLARE_TEST_THREE"); got != "three words" {
		t.Fatalf("NANOFLARE_TEST_THREE = %q, want three words", got)
	}
	if got := os.Getenv("NANOFLARE_TEST_EXISTING"); got != "shell" {
		t.Fatalf("NANOFLARE_TEST_EXISTING = %q, want shell override", got)
	}
}

func TestLoadEnvFileAllowsMissingFile(t *testing.T) {
	if err := loadEnvFile(filepath.Join(t.TempDir(), ".env")); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratedLitestreamReplicaConfigUsesExplicitPrefix(t *testing.T) {
	t.Setenv("NANOFLARE_LITESTREAM_REPLICA_URL_PREFIX", "s3://backups/nanoflare")
	t.Setenv("NANOFLARE_LITESTREAM_ENDPOINT", "https://s3.example.com")
	t.Setenv("NANOFLARE_LITESTREAM_REGION", "auto")
	t.Setenv("NANOFLARE_LITESTREAM_ACCESS_KEY_ID", "access")
	t.Setenv("NANOFLARE_LITESTREAM_SECRET_ACCESS_KEY", "secret")
	t.Setenv("NANOFLARE_LITESTREAM_FORCE_PATH_STYLE", "true")

	config, err := generatedLitestreamReplicaConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.URLPrefix != "s3://backups/nanoflare" || config.Endpoint != "https://s3.example.com" || config.Region != "auto" {
		t.Fatalf("config = %#v", config)
	}
	if config.AccessKeyID != "access" || config.SecretAccessKey != "secret" || !config.ForcePathStyle {
		t.Fatalf("config = %#v", config)
	}
}

func TestGeneratedLitestreamReplicaConfigFallsBackToMinIO(t *testing.T) {
	t.Setenv("MINIO_ENDPOINT", "minio:9000")
	t.Setenv("MINIO_BUCKET", "nanoflare")
	t.Setenv("MINIO_ACCESS_KEY", "minio-access")
	t.Setenv("MINIO_SECRET_KEY", "minio-secret")
	t.Setenv("MINIO_SECURE", "false")

	config, err := generatedLitestreamReplicaConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.URLPrefix != "s3://nanoflare/litestream" || config.Endpoint != "http://minio:9000" || config.Region != "us-east-1" {
		t.Fatalf("config = %#v", config)
	}
	if config.AccessKeyID != "minio-access" || config.SecretAccessKey != "minio-secret" || !config.ForcePathStyle {
		t.Fatalf("config = %#v", config)
	}
}

func TestS3ConfigFromEnv(t *testing.T) {
	t.Setenv("MINIO_ENDPOINT", "legacy:9000")
	t.Setenv("MINIO_BUCKET", "legacy-bucket")
	t.Setenv("MINIO_ACCESS_KEY", "legacy-key")
	t.Setenv("MINIO_SECRET_KEY", "legacy-secret")
	t.Setenv("MINIO_PUBLIC_ENDPOINT", "https://legacy.example")
	t.Setenv("MINIO_REGION", "us-west-1")
	t.Setenv("MINIO_SECURE", "true")
	t.Setenv("MINIO_UPLOAD_ACCESS_KEY", "legacy-upload")
	t.Setenv("MINIO_UPLOAD_SECRET_KEY", "legacy-upload-secret")

	legacy, enabled, err := s3ConfigFromEnv()
	if err != nil || !enabled {
		t.Fatalf("legacy storage enabled = %v, error = %v", enabled, err)
	}
	if legacy.Endpoint != "legacy:9000" || legacy.Bucket != "legacy-bucket" || !legacy.Secure ||
		legacy.AccessKey != "legacy-key" || legacy.SecretKey != "legacy-secret" ||
		legacy.PublicEndpoint != "https://legacy.example" || legacy.Region != "us-west-1" ||
		legacy.UploadAccessKey != "legacy-upload" || legacy.UploadSecretKey != "legacy-upload-secret" {
		t.Fatal("legacy object storage settings did not carry over")
	}

	t.Setenv("S3_ENDPOINT", "storage:9000")
	t.Setenv("S3_BUCKET", "s3-bucket")
	t.Setenv("S3_REGION", "us-west-2")
	t.Setenv("S3_SECURE", "false")
	t.Setenv("S3_FORCE_PATH_STYLE", "false")
	t.Setenv("S3_ACCESS_KEY", "s3-key")
	t.Setenv("S3_SECRET_KEY", "s3-secret")
	storage, enabled, err := s3ConfigFromEnv()
	if err != nil || !enabled {
		t.Fatalf("S3 storage enabled = %v, error = %v", enabled, err)
	}
	if storage.Endpoint != "storage:9000" || storage.Bucket != "s3-bucket" || storage.Region != "us-west-2" ||
		storage.Secure || storage.ForcePathStyle == nil || *storage.ForcePathStyle ||
		storage.AccessKey != "s3-key" || storage.SecretKey != "s3-secret" || storage.UploadAccessKey != "legacy-upload" {
		t.Fatal("storage did not prefer S3 settings with individual MINIO fallbacks")
	}
	replica, err := generatedLitestreamReplicaConfig()
	if err != nil {
		t.Fatal(err)
	}
	if replica.URLPrefix != "s3://s3-bucket/litestream" || replica.Endpoint != "http://storage:9000" ||
		replica.Region != "us-west-2" || replica.ForcePathStyle || replica.AccessKeyID != "s3-key" {
		t.Fatal("generated replica did not use S3 settings")
	}
}

func TestS3BucketEnablesDefaultAWSEndpoint(t *testing.T) {
	t.Setenv("MINIO_ENDPOINT", "")
	t.Setenv("S3_ENDPOINT", "")
	t.Setenv("S3_BUCKET", "amazon-bucket")
	storage, enabled, err := s3ConfigFromEnv()
	if err != nil || !enabled || storage.Bucket != "amazon-bucket" || storage.Endpoint != "" {
		t.Fatalf("expected AWS endpoint resolution, enabled = %v, error = %v", enabled, err)
	}
}

func TestS3BucketAddressingCompatibility(t *testing.T) {
	t.Setenv("MINIO_ENDPOINT", "storage.example.com")
	t.Setenv("S3_BUCKET_ADDRESSING", "")
	t.Setenv("S3_FORCE_PATH_STYLE", "")
	t.Setenv("MINIO_BUCKET_ADDRESSING", "virtual-hosted")
	config, enabled, err := s3ConfigFromEnv()
	if err != nil || !enabled || config.ForcePathStyle == nil || *config.ForcePathStyle {
		t.Fatalf("legacy virtual-hosted addressing was not preserved: enabled = %v, error = %v", enabled, err)
	}

	t.Setenv("S3_BUCKET_ADDRESSING", "path")
	config, enabled, err = s3ConfigFromEnv()
	if err != nil || !enabled || config.ForcePathStyle == nil || !*config.ForcePathStyle {
		t.Fatalf("new path-style setting did not override legacy setting: enabled = %v, error = %v", enabled, err)
	}

	t.Setenv("S3_BUCKET_ADDRESSING", "unknown")
	if _, _, err := s3ConfigFromEnv(); err == nil {
		t.Fatal("expected invalid bucket addressing to be rejected")
	}
}
