package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/clas/nanoflare/internal/database"
)

func generatedLitestreamReplicaConfig() (database.LitestreamReplicaConfig, error) {
	if prefix := strings.TrimSpace(os.Getenv("NANOFLARE_LITESTREAM_REPLICA_URL_PREFIX")); prefix != "" {
		return database.LitestreamReplicaConfig{
			URLPrefix:       prefix,
			Endpoint:        strings.TrimSpace(os.Getenv("NANOFLARE_LITESTREAM_ENDPOINT")),
			Region:          envOrDefault("NANOFLARE_LITESTREAM_REGION", "us-east-1"),
			AccessKeyID:     firstEnv("NANOFLARE_LITESTREAM_ACCESS_KEY_ID", "LITESTREAM_ACCESS_KEY_ID", "AWS_ACCESS_KEY_ID"),
			SecretAccessKey: firstEnv("NANOFLARE_LITESTREAM_SECRET_ACCESS_KEY", "LITESTREAM_SECRET_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY"),
			ForcePathStyle:  boolEnv("NANOFLARE_LITESTREAM_FORCE_PATH_STYLE", false),
		}, nil
	}

	storage, enabled, err := s3ConfigFromEnv()
	if err != nil {
		return database.LitestreamReplicaConfig{}, err
	}
	if !enabled || s3Env("BUCKET") == "" {
		return database.LitestreamReplicaConfig{}, errors.New("set NANOFLARE_LITESTREAM_REPLICA_URL_PREFIX or configure S3_BUCKET and object storage when enabling generated Litestream config")
	}
	endpoint := storage.Endpoint
	if endpoint != "" {
		endpoint = s3EndpointURL(endpoint, storage.Secure)
	}
	region := firstEnv("NANOFLARE_LITESTREAM_REGION", "S3_REGION", "MINIO_REGION", "AWS_REGION", "AWS_DEFAULT_REGION")
	if region == "" {
		region = "us-east-1"
	}
	pathStyle := endpoint != ""
	if storage.ForcePathStyle != nil {
		pathStyle = *storage.ForcePathStyle
	}
	return database.LitestreamReplicaConfig{
		URLPrefix:       "s3://" + storage.Bucket + "/litestream",
		Endpoint:        endpoint,
		Region:          region,
		AccessKeyID:     firstEnv("NANOFLARE_LITESTREAM_ACCESS_KEY_ID", "S3_ACCESS_KEY", "MINIO_ACCESS_KEY"),
		SecretAccessKey: firstEnv("NANOFLARE_LITESTREAM_SECRET_ACCESS_KEY", "S3_SECRET_KEY", "MINIO_SECRET_KEY"),
		ForcePathStyle:  pathStyle,
	}, nil
}

func firstEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func boolEnv(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func s3EndpointURL(endpoint string, secure bool) string {
	if strings.Contains(endpoint, "://") {
		return endpoint
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, endpoint)
}
