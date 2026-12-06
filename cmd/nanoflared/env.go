package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/clas/nanoflare/internal/objects"
)

func loadEnvFile(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open env file: %w", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !ok || name == "" {
			return fmt.Errorf("parse env file line %d: expected NAME=value", lineNumber)
		}
		if strings.HasPrefix(value, `"`) {
			parsed, err := strconv.Unquote(value)
			if err != nil {
				return fmt.Errorf("parse env file line %d: %w", lineNumber, err)
			}
			value = parsed
		}
		if strings.HasPrefix(value, `'`) {
			if len(value) < 2 || !strings.HasSuffix(value, `'`) {
				return fmt.Errorf("parse env file line %d: unmatched single quote", lineNumber)
			}
			value = strings.TrimSuffix(strings.TrimPrefix(value, `'`), `'`)
		}
		if _, exists := os.LookupEnv(name); exists {
			continue
		}
		if err := os.Setenv(name, value); err != nil {
			return fmt.Errorf("set env file line %d: %w", lineNumber, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read env file: %w", err)
	}
	return nil
}

func s3Env(setting string) string {
	return envOrDefault("S3_"+setting, os.Getenv("MINIO_"+setting))
}

func s3ConfigFromEnv() (objects.S3Config, bool, error) {
	endpoint := strings.TrimSpace(s3Env("ENDPOINT"))
	bucket := strings.TrimSpace(s3Env("BUCKET"))
	// Historically an endpoint enabled storage and selected the default bucket.
	// An explicit S3 bucket also enables the SDK's default AWS endpoint.
	if endpoint == "" && firstEnv("S3_BUCKET") == "" {
		return objects.S3Config{}, false, nil
	}
	if bucket == "" {
		bucket = "nanoflare"
	}
	config := objects.S3Config{
		Endpoint:           endpoint,
		Bucket:             bucket,
		PublicEndpoint:     strings.TrimSpace(s3Env("PUBLIC_ENDPOINT")),
		Region:             strings.TrimSpace(s3Env("REGION")),
		AccessKey:          s3Env("ACCESS_KEY"),
		SecretKey:          s3Env("SECRET_KEY"),
		SessionToken:       firstEnv("S3_SESSION_TOKEN"),
		UploadAccessKey:    s3Env("UPLOAD_ACCESS_KEY"),
		UploadSecretKey:    s3Env("UPLOAD_SECRET_KEY"),
		UploadSessionToken: firstEnv("S3_UPLOAD_SESSION_TOKEN"),
	}
	if value := strings.TrimSpace(s3Env("SECURE")); value != "" && endpoint != "" && !strings.Contains(endpoint, "://") {
		secure, err := strconv.ParseBool(value)
		if err != nil {
			return objects.S3Config{}, false, fmt.Errorf("invalid S3_SECURE or MINIO_SECURE: %w", err)
		}
		config.Secure = secure
	}
	addressing := firstEnv("S3_BUCKET_ADDRESSING")
	if addressing == "" {
		if value := firstEnv("S3_FORCE_PATH_STYLE"); value != "" {
			force, err := strconv.ParseBool(value)
			if err != nil {
				return objects.S3Config{}, false, fmt.Errorf("invalid S3_FORCE_PATH_STYLE: %w", err)
			}
			config.ForcePathStyle = &force
			return config, true, nil
		}
		addressing = firstEnv("MINIO_BUCKET_ADDRESSING")
	}
	switch addressing {
	case "":
	case "path", "virtual-hosted":
		force := addressing == "path"
		config.ForcePathStyle = &force
	default:
		return objects.S3Config{}, false, fmt.Errorf("invalid bucket addressing %q, expected path or virtual-hosted", addressing)
	}
	return config, true, nil
}
