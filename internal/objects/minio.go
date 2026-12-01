package objects

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type MinIO struct {
	client         *minio.Client
	downloadSigner *minio.Client
	uploadSigner   *minio.Client
	bucket         string
	timeout        time.Duration
}

type MinIOConfig struct {
	Endpoint        string
	AccessKey       string
	SecretKey       string
	Bucket          string
	Secure          bool
	PublicEndpoint  string
	UploadAccessKey string
	UploadSecretKey string
	Region          string
	// BucketAddressing accepts "path" or "virtual-hosted". Empty preserves legacy lookup.
	BucketAddressing string
	// OperationTimeout bounds retries and body reads. Zero selects 30 seconds.
	// Caller cancellation or an earlier deadline wins.
	OperationTimeout time.Duration
}

func Open(ctx context.Context, config MinIOConfig) (*MinIO, error) {
	return openMinIO(ctx, config, nil)
}

func openMinIO(ctx context.Context, config MinIOConfig, transport http.RoundTripper) (*MinIO, error) {
	storageLookup, signerLookup := minio.BucketLookupAuto, minio.BucketLookupPath
	switch config.BucketAddressing {
	case "":
	case "path":
		storageLookup = minio.BucketLookupPath
	case "virtual-hosted":
		storageLookup, signerLookup = minio.BucketLookupDNS, minio.BucketLookupDNS
	default:
		return nil, fmt.Errorf("invalid MINIO_BUCKET_ADDRESSING %q, expected path or virtual-hosted", config.BucketAddressing)
	}

	if config.OperationTimeout < 0 {
		return nil, errors.New("object operation timeout must not be negative")
	}
	timeout := config.OperationTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if config.Endpoint == "" || config.AccessKey == "" || config.SecretKey == "" || config.Bucket == "" {
		return nil, errors.New("MinIO endpoint, credentials, and bucket are required")
	}
	if config.UploadAccessKey != "" || config.UploadSecretKey != "" {
		if config.PublicEndpoint == "" || config.UploadAccessKey == "" || config.UploadSecretKey == "" || config.UploadAccessKey == config.AccessKey {
			return nil, errors.New("signed uploads require a public endpoint and separate staging credentials")
		}
	}
	client, err := minio.New(config.Endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(config.AccessKey, config.SecretKey, ""),
		Secure:       config.Secure,
		Region:       config.Region,
		BucketLookup: storageLookup,
		Transport:    transport,
	})
	if err != nil {
		return nil, err
	}
	store := &MinIO{client: client, bucket: config.Bucket, timeout: timeout}
	if config.PublicEndpoint != "" {
		endpoint, err := url.Parse(config.PublicEndpoint)
		if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
			endpoint.User != nil || (endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return nil, errors.New("public MinIO endpoint must be an HTTP(S) origin")
		}
		region := config.Region
		if region == "" {
			region = "us-east-1"
		}
		store.downloadSigner, err = minio.New(endpoint.Host, &minio.Options{
			Creds:        credentials.NewStaticV4(config.AccessKey, config.SecretKey, ""),
			Secure:       endpoint.Scheme == "https",
			Region:       region,
			BucketLookup: signerLookup,
		})
		if err != nil {
			return nil, err
		}
		if config.UploadAccessKey != "" {
			store.uploadSigner, err = minio.New(endpoint.Host, &minio.Options{
				Creds:        credentials.NewStaticV4(config.UploadAccessKey, config.UploadSecretKey, ""),
				Secure:       endpoint.Scheme == "https",
				Region:       region,
				BucketLookup: signerLookup,
			})
			if err != nil {
				return nil, err
			}
		}
	}

	exists, err := client.BucketExists(ctx, config.Bucket)
	if err != nil {
		return nil, err
	}
	if !exists {
		// The SDK creates buckets using path-style requests even in DNS mode.
		if storageLookup == minio.BucketLookupDNS {
			return nil, fmt.Errorf("bucket %q must exist before using virtual-hosted addressing", config.Bucket)
		}
		if err := client.MakeBucket(ctx, config.Bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func (m *MinIO) PresignDownload(appID, objectPath string, expiry time.Duration) (string, error) {
	ctx, cancel := m.operationContext(context.Background())
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return "", err
	}
	signed, err := m.client.PresignedGetObject(ctx, m.bucket, key, expiry, nil)
	if err != nil {
		return "", err
	}
	return signed.String(), nil
}

func (m *MinIO) PublicPresignedDownloads() bool {
	return m.downloadSigner != nil
}

func (m *MinIO) PresignPublicDownload(ctx context.Context, appID, objectPath string, expiry time.Duration) (string, error) {
	if m.downloadSigner == nil {
		return "", errors.New("public object downloads are unavailable")
	}
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return "", err
	}
	signed, err := m.downloadSigner.PresignedGetObject(ctx, m.bucket, key, expiry, nil)
	if err != nil {
		return "", err
	}
	return signed.String(), nil
}

func (m *MinIO) Put(appID, objectPath string, contentType string, data []byte) (nanoflare.ObjectInfo, error) {
	return m.PutContext(context.Background(), appID, objectPath, contentType, data)
}

func (m *MinIO) PutContext(ctx context.Context, appID, objectPath string, contentType string, data []byte) (nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	options := minio.PutObjectOptions{ContentType: contentType}
	if id := nanoflare.ObjectMutationID(ctx); id != "" {
		options.UserMetadata = map[string]string{"Nanoflare-Mutation": id}
	}
	_, err = m.client.PutObject(ctx, m.bucket, key, bytes.NewReader(data), int64(len(data)), options)
	if err != nil {
		switch minio.ToErrorResponse(err).Code {
		case "InvalidObjectName", "EntityTooLarge", "InvalidDigest", "BadDigest":
			return nanoflare.ObjectInfo{}, errors.Join(nanoflare.ErrObjectPutRejected, err)
		}
		return nanoflare.ObjectInfo{}, err
	}
	return m.HeadContext(ctx, appID, objectPath)
}

func (m *MinIO) Get(appID, objectPath string) (nanoflare.ObjectBody, error) {
	return m.GetContext(context.Background(), appID, objectPath)
}

func (m *MinIO) GetContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectBody, error) {
	info, reader, err := m.OpenObjectContext(ctx, appID, objectPath)
	if err != nil {
		return nanoflare.ObjectBody{}, err
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		return nanoflare.ObjectBody{}, minioNotFound(err)
	}
	return nanoflare.ObjectBody{ObjectInfo: info, Body: body}, nil
}

type objectReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r objectReader) Close() error {
	defer r.cancel()
	return r.ReadCloser.Close()
}

func (m *MinIO) OpenObjectContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectInfo, io.ReadCloser, error) {
	ctx, cancel := m.operationContext(ctx)
	key, err := objectKey(appID, objectPath)
	if err != nil {
		cancel()
		return nanoflare.ObjectInfo{}, nil, err
	}
	// Read metadata from the same response as the body, including during a replacement.
	object, info, _, err := (minio.Core{Client: m.client}).GetObject(ctx, m.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		cancel()
		return nanoflare.ObjectInfo{}, nil, minioNotFound(err)
	}
	return objectInfo(objectPath, info), objectReader{object, cancel}, nil
}

func (m *MinIO) Head(appID, objectPath string) (nanoflare.ObjectInfo, error) {
	return m.HeadContext(context.Background(), appID, objectPath)
}

func (m *MinIO) HeadContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	info, err := m.client.StatObject(ctx, m.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return nanoflare.ObjectInfo{}, minioNotFound(err)
	}
	return objectInfo(objectPath, info), nil
}

func (m *MinIO) List(appID, prefix string) ([]nanoflare.ObjectInfo, error) {
	return m.ListContext(context.Background(), appID, prefix)
}

func (m *MinIO) ListContext(ctx context.Context, appID, prefix string) ([]nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, prefix)
	if err != nil {
		return nil, err
	}
	objects := make([]nanoflare.ObjectInfo, 0)
	for object := range m.client.ListObjects(ctx, m.bucket, minio.ListObjectsOptions{
		Prefix:    key + "/",
		Recursive: true,
	}) {
		if object.Err != nil {
			return nil, object.Err
		}
		// ListObjects does not consistently populate ContentType. Stat each object so
		// callers receive the same HTTP metadata from list and object-detail views.
		info, err := m.client.StatObject(ctx, m.bucket, object.Key, minio.StatObjectOptions{})
		if err != nil {
			return nil, minioNotFound(err)
		}
		relative := strings.TrimPrefix(info.Key, path.Join("apps", appID)+"/")
		objects = append(objects, objectInfo(relative, info))
	}
	return objects, nil
}

func (m *MinIO) Delete(appID, objectPath string) error {
	return m.DeleteContext(context.Background(), appID, objectPath)
}

func (m *MinIO) DeleteContext(ctx context.Context, appID, objectPath string) error {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return err
	}
	return m.client.RemoveObject(ctx, m.bucket, key, minio.RemoveObjectOptions{})
}

func objectInfo(objectPath string, info minio.ObjectInfo) nanoflare.ObjectInfo {
	return nanoflare.ObjectInfo{
		MutationID: info.Metadata.Get("X-Amz-Meta-Nanoflare-Mutation"),
		Key:        objectPath,
		Size:       info.Size,
		ETag:       strings.Trim(info.ETag, `"`),
		HTTPETag:   info.ETag,
		Uploaded:   info.LastModified.UTC(),
		HTTPMetadata: nanoflare.ObjectHTTPMetadata{
			ContentType: info.ContentType,
		},
	}
}

func minioNotFound(err error) error {
	var response minio.ErrorResponse
	if errors.As(err, &response) && response.StatusCode == 404 {
		return nanoflare.ErrObjectNotFound
	}
	return err
}

func objectKey(appID, objectPath string) (string, error) {
	if objectPath == "" || strings.Contains(objectPath, "..") {
		return "", errors.New("object path must not be empty or contain '..'")
	}
	clean := strings.TrimPrefix(path.Clean("/"+objectPath), "/")
	if clean == "." || clean == "" {
		return "", errors.New("object path is required")
	}
	return path.Join("apps", appID, clean), nil
}

func (m *MinIO) operationContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := m.timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

func (m *MinIO) UsageContext(ctx context.Context, appID, prefix string) (int64, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	key, err := objectKey(appID, prefix)
	if err != nil {
		return 0, 0, err
	}
	var size, count int64
	for object := range m.client.ListObjects(ctx, m.bucket, minio.ListObjectsOptions{Prefix: key + "/", Recursive: true}) {
		if object.Err != nil {
			return 0, 0, object.Err
		}
		size += object.Size
		count++
	}
	// Older callers could write the normalized bucket-root key.
	info, err := m.client.StatObject(ctx, m.bucket, key, minio.StatObjectOptions{})
	if err == nil {
		size += info.Size
		count++
	} else if !errors.Is(minioNotFound(err), nanoflare.ErrObjectNotFound) {
		return 0, 0, err
	}
	return size, count, ctx.Err()
}
