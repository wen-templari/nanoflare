package objects

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/clas/nanoflare/internal/nanoflare"
)

type S3 struct {
	client         *s3.Client
	downloadSigner *s3.PresignClient
	uploadSigner   *s3.PresignClient
	bucket         string
	timeout        time.Duration
}

type S3Config struct {
	Endpoint           string
	AccessKey          string
	SecretKey          string
	SessionToken       string
	UploadSessionToken string
	ForcePathStyle     *bool
	Bucket             string
	Secure             bool
	PublicEndpoint     string
	UploadAccessKey    string
	UploadSecretKey    string
	Region             string
	// OperationTimeout bounds retries and body reads. Zero selects 30 seconds.
	// Caller cancellation or an earlier deadline wins.
	OperationTimeout time.Duration
}

func Open(ctx context.Context, config S3Config) (*S3, error) {
	return openS3(ctx, config, nil)
}

func openS3(ctx context.Context, config S3Config, httpClient aws.HTTPClient) (*S3, error) {
	if config.OperationTimeout < 0 {
		return nil, errors.New("object operation timeout must not be negative")
	}
	timeout := config.OperationTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if config.Bucket == "" {
		return nil, errors.New("S3 bucket is required")
	}
	if (config.AccessKey == "") != (config.SecretKey == "") || (config.SessionToken != "" && config.AccessKey == "") {
		return nil, errors.New("S3 access key and secret key must be configured together")
	}
	if config.UploadAccessKey != "" || config.UploadSecretKey != "" || config.UploadSessionToken != "" {
		if config.PublicEndpoint == "" || config.UploadAccessKey == "" || config.UploadSecretKey == "" {
			return nil, errors.New("signed uploads require a public endpoint and separate staging credentials")
		}
	}
	endpoint, err := endpointOrigin(config.Endpoint, config.Secure)
	if err != nil {
		return nil, fmt.Errorf("S3 endpoint: %w", err)
	}
	publicEndpoint, err := endpointOrigin(config.PublicEndpoint, false)
	if err != nil || (config.PublicEndpoint != "" && !strings.Contains(config.PublicEndpoint, "://")) {
		return nil, errors.New("public S3 endpoint must be an HTTP(S) origin")
	}

	var loadOptions []func(*awsconfig.LoadOptions) error
	if httpClient != nil {
		loadOptions = append(loadOptions, awsconfig.WithHTTPClient(httpClient))
	}
	if config.Region != "" {
		loadOptions = append(loadOptions, awsconfig.WithRegion(config.Region))
	}
	if config.AccessKey != "" {
		loadOptions = append(loadOptions, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(config.AccessKey, config.SecretKey, config.SessionToken)))
	}
	sdkConfig, err := awsconfig.LoadDefaultConfig(ctx, loadOptions...)
	if err != nil {
		return nil, err
	}
	discoverRegion := sdkConfig.Region == ""
	if discoverRegion {
		sdkConfig.Region = "us-east-1"
	}
	storagePathStyle := config.ForcePathStyle
	if endpoint != "" && storagePathStyle == nil {
		// The old client selected virtual-hosted addressing automatically for
		// these endpoints. Keep public presigning's separate path-style default.
		origin, _ := url.Parse(endpoint)
		host := origin.Hostname()
		if host == "storage.googleapis.com" || strings.HasSuffix(host, ".aliyuncs.com") ||
			(strings.HasPrefix(host, "s3") && (strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn"))) {
			storagePathStyle = aws.Bool(false)
		}
	}
	client := newS3Client(sdkConfig, endpoint, storagePathStyle)
	head := &s3.HeadBucketInput{Bucket: aws.String(config.Bucket)}
	bucket, err := client.HeadBucket(ctx, head)
	if discoverRegion {
		var region string
		if err == nil {
			region = aws.ToString(bucket.BucketRegion)
		} else {
			var response *smithyhttp.ResponseError
			if errors.As(err, &response) {
				region = response.HTTPResponse().Header.Get("X-Amz-Bucket-Region")
			}
		}
		if region != "" && region != sdkConfig.Region {
			sdkConfig.Region = region
			client = newS3Client(sdkConfig, endpoint, storagePathStyle)
			if err != nil {
				_, err = client.HeadBucket(ctx, head)
			}
		}
	}
	if err != nil && !errors.Is(s3NotFound(err), nanoflare.ErrObjectNotFound) {
		return nil, err
	}
	bucketMissing := err != nil

	store := &S3{client: client, bucket: config.Bucket, timeout: timeout}
	if publicEndpoint != "" {
		store.downloadSigner = s3.NewPresignClient(newS3Client(sdkConfig, publicEndpoint, config.ForcePathStyle))
	}
	if config.UploadAccessKey != "" {
		internalCredentials, err := sdkConfig.Credentials.Retrieve(ctx)
		if err != nil {
			return nil, err
		}
		if config.UploadAccessKey == internalCredentials.AccessKeyID {
			return nil, errors.New("signed uploads require separate staging credentials")
		}
		uploadConfig := sdkConfig
		uploadConfig.Credentials = credentials.NewStaticCredentialsProvider(config.UploadAccessKey, config.UploadSecretKey, config.UploadSessionToken)
		store.uploadSigner = s3.NewPresignClient(newS3Client(uploadConfig, publicEndpoint, config.ForcePathStyle))
	}

	if bucketMissing {
		if endpoint != "" && config.ForcePathStyle != nil && !*config.ForcePathStyle {
			return nil, fmt.Errorf("bucket %q must exist before using virtual-hosted addressing", config.Bucket)
		}
		create := &s3.CreateBucketInput{Bucket: aws.String(config.Bucket)}
		if sdkConfig.Region != "us-east-1" {
			create.CreateBucketConfiguration = &types.CreateBucketConfiguration{LocationConstraint: types.BucketLocationConstraint(sdkConfig.Region)}
		}
		if _, err := client.CreateBucket(ctx, create); err != nil && apiErrorCode(err) != "BucketAlreadyOwnedByYou" {
			return nil, err
		}
	}
	return store, nil
}

func endpointOrigin(endpoint string, secure bool) (string, error) {
	if endpoint == "" {
		return "", nil
	}
	if !strings.Contains(endpoint, "://") {
		scheme := "http://"
		if secure {
			scheme = "https://"
		}
		endpoint = scheme + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.ForceQuery || parsed.RawQuery != "" ||
		strings.Contains(endpoint, "#") {
		return "", errors.New("endpoint must be an HTTP(S) origin")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func newS3Client(config aws.Config, endpoint string, forcePathStyle *bool) *s3.Client {
	return s3.NewFromConfig(config, func(options *s3.Options) {
		if endpoint != "" {
			options.BaseEndpoint = aws.String(endpoint)
			options.UsePathStyle = true
			// Some S3-compatible servers do not support optional AWS checksum headers or trailers.
			options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			options.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
		if forcePathStyle != nil {
			options.UsePathStyle = *forcePathStyle
		}
	})
}

func (m *S3) PresignDownload(appID, objectPath string, expiry time.Duration) (string, error) {
	return m.presignDownload(context.Background(), s3.NewPresignClient(m.client), appID, objectPath, expiry)
}

func (m *S3) PublicPresignedDownloads() bool {
	return m.downloadSigner != nil
}

func (m *S3) PresignPublicDownload(ctx context.Context, appID, objectPath string, expiry time.Duration) (string, error) {
	if m.downloadSigner == nil {
		return "", errors.New("public object downloads are unavailable")
	}
	return m.presignDownload(ctx, m.downloadSigner, appID, objectPath, expiry)
}

func (m *S3) presignDownload(ctx context.Context, signer *s3.PresignClient, appID, objectPath string, expiry time.Duration) (string, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return "", err
	}
	if expiry < time.Second || expiry > 7*24*time.Hour {
		return "", errors.New("S3 presign expiry must be between one second and seven days")
	}
	signed, err := signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &m.bucket, Key: &key}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", err
	}
	return signed.URL, nil
}

func (m *S3) Put(appID, objectPath string, contentType string, data []byte) (nanoflare.ObjectInfo, error) {
	return m.PutContext(context.Background(), appID, objectPath, contentType, data)
}

func (m *S3) PutContext(ctx context.Context, appID, objectPath string, contentType string, data []byte) (nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	input := &s3.PutObjectInput{
		Bucket: &m.bucket, Key: &key, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data))),
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	input.ContentType = &contentType
	if id := nanoflare.ObjectMutationID(ctx); id != "" {
		input.Metadata = map[string]string{"nanoflare-mutation": id}
	}
	_, err = m.client.PutObject(ctx, input)
	if err != nil {
		switch apiErrorCode(err) {
		case "InvalidObjectName", "EntityTooLarge", "InvalidDigest", "BadDigest":
			return nanoflare.ObjectInfo{}, errors.Join(nanoflare.ErrObjectPutRejected, err)
		}
		return nanoflare.ObjectInfo{}, err
	}
	return m.HeadContext(ctx, appID, objectPath)
}

func (m *S3) Get(appID, objectPath string) (nanoflare.ObjectBody, error) {
	return m.GetContext(context.Background(), appID, objectPath)
}

func (m *S3) GetContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectBody, error) {
	info, reader, err := m.OpenObjectContext(ctx, appID, objectPath)
	if err != nil {
		return nanoflare.ObjectBody{}, err
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		return nanoflare.ObjectBody{}, s3NotFound(err)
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

func (m *S3) OpenObjectContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectInfo, io.ReadCloser, error) {
	ctx, cancel := m.operationContext(ctx)
	key, err := objectKey(appID, objectPath)
	if err != nil {
		cancel()
		return nanoflare.ObjectInfo{}, nil, err
	}
	// Read metadata from the same response as the body, including during a replacement.
	info, err := m.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &m.bucket, Key: &key})
	if err != nil {
		cancel()
		return nanoflare.ObjectInfo{}, nil, s3NotFound(err)
	}
	return objectInfo(objectPath, info.ContentLength, info.ETag, info.ContentType, info.LastModified, info.Metadata), objectReader{info.Body, cancel}, nil
}

func (m *S3) Head(appID, objectPath string) (nanoflare.ObjectInfo, error) {
	return m.HeadContext(context.Background(), appID, objectPath)
}

func (m *S3) HeadContext(ctx context.Context, appID, objectPath string) (nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	info, err := m.head(ctx, key)
	if err != nil {
		return nanoflare.ObjectInfo{}, s3NotFound(err)
	}
	return headObjectInfo(objectPath, info), nil
}

func (m *S3) List(appID, prefix string) ([]nanoflare.ObjectInfo, error) {
	return m.ListContext(context.Background(), appID, prefix)
}

func (m *S3) ListContext(ctx context.Context, appID, prefix string) ([]nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, prefix)
	if err != nil {
		return nil, err
	}
	objects := make([]nanoflare.ObjectInfo, 0)
	pages := m.listPages(key + "/")
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		// S3 listings omit content type and user metadata.
		for _, object := range page.Contents {
			objectKey := aws.ToString(object.Key)
			info, err := m.head(ctx, objectKey)
			if err != nil {
				return nil, err
			}
			relative := strings.TrimPrefix(objectKey, path.Join("apps", appID)+"/")
			objects = append(objects, headObjectInfo(relative, info))
		}
	}
	return objects, nil
}

func (m *S3) Delete(appID, objectPath string) error {
	return m.DeleteContext(context.Background(), appID, objectPath)
}

func (m *S3) DeleteContext(ctx context.Context, appID, objectPath string) error {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(appID, objectPath)
	if err != nil {
		return err
	}
	return m.delete(ctx, key)
}

func (m *S3) delete(ctx context.Context, key string) error {
	_, err := m.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &m.bucket, Key: &key})
	return err
}

func (m *S3) head(ctx context.Context, key string) (*s3.HeadObjectOutput, error) {
	info, err := m.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &m.bucket, Key: &key})
	return info, s3NotFound(err)
}

func headObjectInfo(objectPath string, info *s3.HeadObjectOutput) nanoflare.ObjectInfo {
	return objectInfo(objectPath, info.ContentLength, info.ETag, info.ContentType, info.LastModified, info.Metadata)
}

func objectInfo(objectPath string, size *int64, etag, contentType *string, updated *time.Time, metadata map[string]string) nanoflare.ObjectInfo {
	unquotedETag := strings.Trim(aws.ToString(etag), `"`)
	return nanoflare.ObjectInfo{
		MutationID:   metadata["nanoflare-mutation"],
		Key:          objectPath,
		Size:         aws.ToInt64(size),
		ETag:         unquotedETag,
		HTTPETag:     unquotedETag,
		Uploaded:     aws.ToTime(updated).UTC(),
		HTTPMetadata: nanoflare.ObjectHTTPMetadata{ContentType: aws.ToString(contentType)},
	}
}

func apiErrorCode(err error) string {
	var response smithy.APIError
	if errors.As(err, &response) {
		return response.ErrorCode()
	}
	return ""
}

func s3NotFound(err error) error {
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) && response.HTTPStatusCode() == 404 {
		return nanoflare.ErrObjectNotFound
	}
	return err
}

func (m *S3) listPages(prefix string) *s3.ListObjectsV2Paginator {
	return s3.NewListObjectsV2Paginator(m.client, &s3.ListObjectsV2Input{
		Bucket: &m.bucket, Prefix: &prefix,
	})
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

func (m *S3) operationContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := m.timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

func (m *S3) UsageContext(ctx context.Context, appID, prefix string) (int64, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	key, err := objectKey(appID, prefix)
	if err != nil {
		return 0, 0, err
	}
	var size, count int64
	pages := m.listPages(key + "/")
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return 0, 0, err
		}
		for _, object := range page.Contents {
			size += aws.ToInt64(object.Size)
			count++
		}
	}
	// Older callers could write the normalized bucket-root key.
	info, err := m.head(ctx, key)
	if err == nil {
		size += aws.ToInt64(info.ContentLength)
		count++
	} else if !errors.Is(err, nanoflare.ErrObjectNotFound) {
		return 0, 0, err
	}
	return size, count, ctx.Err()
}

// DeploymentObjectPage scans physical storage so deleted Workers are included.
// Accept only canonical keys written by the deployment pipeline. In particular,
// never normalize a provider key into a different deletion target.
func (m *S3) DeploymentObjectPage(ctx context.Context, cursor string) ([]nanoflare.StoredDeploymentObject, string, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	input := &s3.ListObjectsV2Input{Bucket: aws.String(m.bucket), Prefix: aws.String("apps/"), MaxKeys: aws.Int32(256)}
	if cursor != "" {
		input.ContinuationToken = aws.String(cursor)
	}
	page, err := m.client.ListObjectsV2(ctx, input)
	if err != nil {
		return nil, "", err
	}
	var objects []nanoflare.StoredDeploymentObject
	for _, o := range page.Contents {
		item, ok := deploymentInventoryKey(aws.ToString(o.Key))
		if !ok {
			continue
		}
		item.Uploaded = aws.ToTime(o.LastModified)
		item.Size = aws.ToInt64(o.Size)
		objects = append(objects, item)
	}
	next := aws.ToString(page.NextContinuationToken)
	if aws.ToBool(page.IsTruncated) && (next == "" || next == cursor) {
		return nil, "", errors.New("deployment inventory cursor did not advance")
	}
	return objects, next, nil
}

func deploymentInventoryKey(key string) (nanoflare.StoredDeploymentObject, bool) {
	var item nanoflare.StoredDeploymentObject
	parts := strings.SplitN(key, "/", 5)
	if len(parts) != 5 || parts[0] != "apps" || parts[1] == "" || parts[1] == "object-storage-buckets" || parts[2] != "deployments" || parts[3] == "" {
		return item, false
	}
	if parts[4] != "bundle.json" && !strings.HasPrefix(parts[4], "assets/") {
		return item, false
	}
	relative := strings.Join(parts[2:], "/")
	canonical, err := objectKey(parts[1], relative)
	if err != nil || canonical != key {
		return item, false
	}
	item.Worker = parts[1]
	item.Deployment = parts[3]
	item.Key = relative
	return item, true
}

// PrepareBucketDelete selects the first page on each pass. Deletion itself is the
// checkpoint, so a restart never needs a continuation token for deleted keys.
func (m *S3) PrepareBucketDelete(ctx context.Context, scope, root, prefix string) (nanoflare.BucketDeletePage, error) {
	var batch nanoflare.BucketDeletePage
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	base, err := objectKey(scope, root)
	if err != nil {
		return batch, err
	}
	match := base + "/" + prefix
	page, err := m.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &m.bucket, Prefix: &match, MaxKeys: aws.Int32(256)})
	if err != nil {
		return batch, fmt.Errorf("list objects: %w", err)
	}
	var size int64
	var keys []types.ObjectIdentifier
	for _, obj := range page.Contents {
		// Never clean or re-join a provider key before deleting it.
		if !strings.HasPrefix(aws.ToString(obj.Key), match) {
			return batch, errors.New("unexpected object outside requested prefix")
		}
		keys = append(keys, types.ObjectIdentifier{Key: obj.Key})
		size += aws.ToInt64(obj.Size)
	}
	if len(keys) == 0 {
		if aws.ToBool(page.IsTruncated) {
			return batch, errors.New("empty truncated object listing")
		}
		if prefix != "" {
			return batch, nil
		}
		// UsageContext includes legacy objects at the exact bucket root.
		info, err := m.head(ctx, base)
		if errors.Is(err, nanoflare.ErrObjectNotFound) {
			return batch, nil
		}
		if err != nil {
			return batch, err
		}
		batch.Size, batch.Count = aws.ToInt64(info.ContentLength), 1
		batch.Delete = func(ctx context.Context) error {
			ctx, cancel := m.operationContext(ctx)
			defer cancel()
			return m.delete(ctx, base)
		}
		return batch, nil
	}
	batch.Size, batch.Count = size, int64(len(keys))
	batch.Delete = func(ctx context.Context) error {
		ctx, cancel := m.operationContext(ctx)
		defer cancel()
		result, err := m.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &m.bucket, Delete: &types.Delete{Objects: keys}})
		if err != nil {
			return fmt.Errorf("delete objects: %w", err)
		}
		if len(result.Errors) > 0 {
			return fmt.Errorf("object deletion rejected: %s", aws.ToString(result.Errors[0].Code))
		}
		return nil
	}
	return batch, nil
}
