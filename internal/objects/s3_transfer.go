package objects

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/clas/nanoflare/internal/nanoflare"
)

const objectTransferScope = "object-storage-buckets"
const objectTransferMetadata = "nanoflare-upload"
const discardedTransferMetadata = "nanoflare-discarded"

func (m *S3) PublicPresignedUploads() bool {
	return m.uploadSigner != nil
}

func (m *S3) CreateMultipartObjectTransfer(ctx context.Context, transfer nanoflare.ObjectTransfer) (string, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(objectTransferScope, transfer.UploadKey())
	if err != nil {
		return "", err
	}
	output, err := m.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &m.bucket, Key: &key, Metadata: map[string]string{objectTransferMetadata: transfer.ID},
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(output.UploadId), nil
}

func (m *S3) SignObjectTransfer(ctx context.Context, transfer nanoflare.ObjectTransfer, part int) (string, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	if m.uploadSigner == nil {
		return "", nanoflare.ErrObjectTransferUnavailable
	}
	key, err := objectKey(objectTransferScope, transfer.UploadKey())
	if err != nil {
		return "", err
	}
	expiry := time.Until(transfer.ExpiresAt).Truncate(time.Second)
	if expiry < time.Second {
		return "", nanoflare.ErrObjectTransferNotFound
	}

	var signed *v4.PresignedHTTPRequest
	var size int64
	if part == 0 {
		// The single-part body becomes immutable as soon as its first PUT succeeds.
		size = transfer.Size
		signed, err = m.uploadSigner.PresignPutObject(ctx, &s3.PutObjectInput{
			Bucket: &m.bucket, Key: &key, ContentLength: &size, IfNoneMatch: aws.String("*"),
		}, s3.WithPresignExpires(expiry), func(options *s3.PresignOptions) {
			if size == 0 {
				options.Presigner = emptyUploadPresigner{}
			}
		})
	} else {
		if part < 1 || part > len(transfer.Parts) {
			return "", nanoflare.ErrObjectTransferInput
		}
		size = transfer.Parts[part-1]
		signed, err = m.uploadSigner.PresignUploadPart(ctx, &s3.UploadPartInput{
			Bucket: &m.bucket, Key: &key, ContentLength: &size,
			UploadId: &transfer.UploadID, PartNumber: aws.Int32(int32(part)),
		}, s3.WithPresignExpires(expiry))
	}
	if err != nil {
		return "", err
	}
	signedURL, err := url.Parse(signed.URL)
	if err != nil {
		return "", err
	}
	headers := strings.Split(signedURL.Query().Get("X-Amz-SignedHeaders"), ";")
	if !slices.Contains(headers, "content-length") || (part == 0 && !slices.Contains(headers, "if-none-match")) {
		return "", errors.New("S3 signer omitted upload constraints")
	}
	return signed.URL, nil
}

// The SDK omits Content-Length from the signature for zero-byte bodies.
// Keep signing it so a zero-byte reservation can't be used to upload data.
type emptyUploadPresigner struct{}

func (emptyUploadPresigner) PresignHTTP(ctx context.Context, creds aws.Credentials, req *http.Request, payloadHash, service, region string, signingTime time.Time, options ...func(*v4.SignerOptions)) (string, http.Header, error) {
	signedURL, headers, err := v4.NewSigner().PresignHTTP(ctx, creds, req, payloadHash, service, region, signingTime, options...)
	if err != nil {
		return "", nil, err
	}
	parsed, err := url.Parse(signedURL)
	if err != nil {
		return "", nil, err
	}
	query := parsed.Query()
	if query.Get("X-Amz-SignedHeaders") != "host;if-none-match" || payloadHash != "UNSIGNED-PAYLOAD" {
		return "", nil, errors.New("unexpected S3 signing parameters for empty upload")
	}
	const signedHeaders = "content-length;host;if-none-match"
	query.Set("X-Amz-SignedHeaders", signedHeaders)
	query.Del("X-Amz-Signature")
	canonicalQuery := strings.ReplaceAll(query.Encode(), "+", "%20")
	canonicalHeaders := "content-length:0\nhost:" + headers.Get("Host") + "\nif-none-match:*\n"
	canonicalRequest := strings.Join([]string{req.Method, parsed.EscapedPath(), canonicalQuery, canonicalHeaders, signedHeaders, payloadHash}, "\n")

	date := signingTime.UTC().Format("20060102")
	scope := strings.Join([]string{date, region, service, "aws4_request"}, "/")
	digest := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", query.Get("X-Amz-Date"), scope, hex.EncodeToString(digest[:])}, "\n")
	signingKey := []byte("AWS4" + creds.SecretAccessKey)
	for _, value := range []string{date, region, service, "aws4_request", stringToSign} {
		mac := hmac.New(sha256.New, signingKey)
		mac.Write([]byte(value))
		signingKey = mac.Sum(nil)
	}
	query.Set("X-Amz-Signature", hex.EncodeToString(signingKey))
	parsed.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	headers.Set("Content-Length", "0")
	return parsed.String(), headers, nil
}

func (m *S3) CompleteMultipartObjectTransfer(ctx context.Context, transfer nanoflare.ObjectTransfer) error {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(objectTransferScope, transfer.UploadKey())
	if err != nil {
		return err
	}
	if info, err := m.head(ctx, key); err == nil {
		if !transfer.DirectMultipart || info.Metadata[objectTransferMetadata] == transfer.ID {
			return nil
		}
	} else if !errors.Is(err, nanoflare.ErrObjectNotFound) {
		return err
	}
	parts := make([]types.CompletedPart, 0, len(transfer.Parts))
	input := &s3.ListPartsInput{Bucket: &m.bucket, Key: &key, UploadId: &transfer.UploadID}
	for {
		page, err := m.client.ListParts(ctx, input)
		if err != nil {
			return err
		}
		for _, part := range page.Parts {
			index := len(parts)
			if index >= len(transfer.Parts) || aws.ToInt32(part.PartNumber) != int32(index+1) || aws.ToInt64(part.Size) != transfer.Parts[index] || aws.ToString(part.ETag) == "" {
				return fmt.Errorf("%w: unexpected size or ETag for part %d", nanoflare.ErrObjectTransferInput, aws.ToInt32(part.PartNumber))
			}
			parts = append(parts, types.CompletedPart{PartNumber: part.PartNumber, ETag: part.ETag})
		}
		if !aws.ToBool(page.IsTruncated) {
			break
		}
		marker, err := strconv.Atoi(aws.ToString(page.NextPartNumberMarker))
		previous, _ := strconv.Atoi(aws.ToString(input.PartNumberMarker))
		if err != nil || marker <= previous {
			return errors.New("S3 provider did not advance part listing")
		}
		input.PartNumberMarker = page.NextPartNumberMarker
	}
	if len(parts) != len(transfer.Parts) {
		return fmt.Errorf("%w: upload is missing parts", nanoflare.ErrObjectTransferInput)
	}
	return m.completeMultipart(ctx, key, transfer.UploadID, parts)
}

func (m *S3) completeMultipart(ctx context.Context, key, uploadID string, parts []types.CompletedPart) error {
	_, err := m.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &m.bucket, Key: &key, UploadId: &uploadID,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	return err
}

func (m *S3) PublishObjectTransfer(ctx context.Context, transfer nanoflare.ObjectTransfer, destination string) (nanoflare.ObjectInfo, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	source, err := objectKey(objectTransferScope, transfer.StagingKey())
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	key, err := objectKey(objectTransferScope, destination)
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	current, err := m.head(ctx, key)
	if err == nil && aws.ToInt64(current.ContentLength) == transfer.Size && current.Metadata[objectTransferMetadata] == transfer.ID {
		return headObjectInfo(destination, current), nil
	}
	if err != nil && !errors.Is(err, nanoflare.ErrObjectNotFound) {
		return nanoflare.ObjectInfo{}, err
	}
	if transfer.DirectMultipart {
		return nanoflare.ObjectInfo{}, errors.New("completed multipart object is missing or has unexpected metadata")
	}
	info, err := m.head(ctx, source)
	if errors.Is(err, nanoflare.ErrObjectNotFound) {
		return nanoflare.ObjectInfo{}, fmt.Errorf("%w: staged upload is missing", nanoflare.ErrObjectTransferInput)
	}
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	if aws.ToInt64(info.ContentLength) != transfer.Size || aws.ToString(info.ETag) == "" || info.Metadata[discardedTransferMetadata] != "" {
		return nanoflare.ObjectInfo{}, fmt.Errorf("%w: staged object does not match reserved upload", nanoflare.ErrObjectTransferInput)
	}
	copySource := strings.ReplaceAll((&url.URL{Path: m.bucket + "/" + source}).EscapedPath(), "+", "%2B")
	if version := aws.ToString(info.VersionId); version != "" {
		copySource += "?" + url.Values{"versionId": {version}}.Encode()
	}
	if aws.ToInt64(info.ContentLength) <= 5<<30 {
		_, err = m.client.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket: &m.bucket, Key: &key, CopySource: &copySource, CopySourceIfMatch: info.ETag,
			MetadataDirective: types.MetadataDirectiveReplace,
			ContentType:       info.ContentType, Metadata: map[string]string{objectTransferMetadata: transfer.ID},
		})
	} else {
		err = m.copyMultipart(ctx, key, copySource, transfer.ID, info)
	}
	if err != nil {
		return nanoflare.ObjectInfo{}, err
	}
	return m.HeadContext(ctx, objectTransferScope, destination)
}

// Older transfer records can contain multipart objects in staging. Copy them
// server-side, pinning the source version and ETag for every part.
func (m *S3) copyMultipart(ctx context.Context, key, source, transferID string, info *s3.HeadObjectOutput) error {
	upload, err := m.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &m.bucket, Key: &key, ContentType: info.ContentType,
		Metadata: map[string]string{objectTransferMetadata: transferID},
	})
	if err != nil {
		return err
	}
	uploadID := aws.ToString(upload.UploadId)
	completed := false
	defer func() {
		if !completed {
			_ = m.abortMultipart(ctx, key, uploadID)
		}
	}()
	const partSize = int64(1 << 30)
	size := aws.ToInt64(info.ContentLength)
	parts := make([]types.CompletedPart, 0, (size+partSize-1)/partSize)
	for start := int64(0); start < size; start += partSize {
		partNumber := int32(len(parts) + 1)
		end := min(start+partSize, size) - 1
		part, err := m.client.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
			Bucket: &m.bucket, Key: &key, UploadId: &uploadID, PartNumber: &partNumber, CopySource: &source,
			CopySourceIfMatch: info.ETag, CopySourceRange: aws.String(fmt.Sprintf("bytes=%d-%d", start, end)),
		})
		if err != nil {
			return err
		}
		if part.CopyPartResult == nil || aws.ToString(part.CopyPartResult.ETag) == "" {
			return errors.New("S3 provider omitted the copied part ETag")
		}
		parts = append(parts, types.CompletedPart{PartNumber: &partNumber, ETag: part.CopyPartResult.ETag})
	}
	err = m.completeMultipart(ctx, key, uploadID, parts)
	completed = err == nil
	return err
}

func (m *S3) CleanupObjectTransfer(ctx context.Context, transfer nanoflare.ObjectTransfer) error {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	key, err := objectKey(objectTransferScope, transfer.UploadKey())
	if err != nil {
		return err
	}
	if transfer.DirectMultipart && transfer.UploadID == "" {
		return nil
	}
	if transfer.UploadID != "" {
		if err := m.abortMultipart(ctx, key, transfer.UploadID); err != nil {
			return err
		}
	} else if len(transfer.Parts) != 0 {
		// Recover a staging upload created just before the process lost its durable save.
		input := &s3.ListMultipartUploadsInput{Bucket: &m.bucket, Prefix: &key}
		for {
			uploads, err := m.client.ListMultipartUploads(ctx, input)
			if err != nil {
				return err
			}
			for _, upload := range uploads.Uploads {
				if aws.ToString(upload.Key) == key {
					if err := m.abortMultipart(ctx, key, aws.ToString(upload.UploadId)); err != nil {
						return err
					}
				}
			}
			if !aws.ToBool(uploads.IsTruncated) {
				break
			}
			if aws.ToString(input.KeyMarker) == aws.ToString(uploads.NextKeyMarker) &&
				aws.ToString(input.UploadIdMarker) == aws.ToString(uploads.NextUploadIdMarker) {
				return errors.New("S3 provider did not advance multipart upload listing")
			}
			input.KeyMarker = uploads.NextKeyMarker
			input.UploadIdMarker = uploads.NextUploadIdMarker
		}
	}
	if transfer.DirectMultipart {
		return nil
	}
	if len(transfer.Parts) == 0 && time.Now().Before(transfer.ExpiresAt.Add(time.Hour)) {
		// Keep a zero-byte tombstone so a still-valid conditional PUT cannot
		// recreate the staging payload after completion or abort.
		_, err := m.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &m.bucket, Key: &key, Metadata: map[string]string{discardedTransferMetadata: "true"},
		})
		return err
	}
	return m.delete(ctx, key)
}

func (m *S3) abortMultipart(ctx context.Context, key, uploadID string) error {
	_, err := m.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: &m.bucket, Key: &key, UploadId: &uploadID,
	})
	if apiErrorCode(err) == "NoSuchUpload" {
		return nil
	}
	return err
}
