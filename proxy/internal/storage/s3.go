package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// S3Params configures an S3-compatible object storage client (AWS S3,
// Cloudflare R2, Aliyun OSS, Volcengine TOS, MinIO, etc.).
type S3Params struct {
	Endpoint           string
	Region             string
	Bucket             string
	AccessKeyID        string
	SecretAccessKey    string
	ForcePathStyle     bool
	PublicBaseURL      string
	PresignExpiryHours int
	HTTPClient         *http.Client
}

// S3Storage implements ObjectStorage backed by an S3-compatible bucket.
type S3Storage struct {
	client        *s3.Client
	bucket        string
	publicBaseURL string
	presignExpiry time.Duration
}

var _ ObjectStorage = (*S3Storage)(nil)

// NewS3Storage builds an S3-compatible storage client.
//
// Like sub2api, it configures SwapComputePayloadSHA256ForUnsignedPayloadMiddleware
// and RequestChecksumCalculationWhenRequired so Aliyun OSS, Cloudflare R2,
// Volcengine TOS, and MinIO all accept PutObject without chunked-signature errors.
func NewS3Storage(ctx context.Context, p S3Params) (*S3Storage, error) {
	bucket := strings.TrimSpace(p.Bucket)
	accessKeyID := strings.TrimSpace(p.AccessKeyID)
	secretAccessKey := strings.TrimSpace(p.SecretAccessKey)
	if bucket == "" || accessKeyID == "" || secretAccessKey == "" {
		return nil, errors.New("incomplete S3 config: bucket, access_key_id, and secret_access_key are required")
	}

	region := strings.TrimSpace(p.Region)
	if region == "" {
		region = "auto"
	}

	loadOpts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(accessKeyID, secretAccessKey, ""),
		),
	}
	if p.HTTPClient != nil {
		loadOpts = append(loadOpts, awsconfig.WithHTTPClient(p.HTTPClient))
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}

	endpoint := strings.TrimSpace(p.Endpoint)
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = &endpoint
		}
		if p.ForcePathStyle {
			o.UsePathStyle = true
		}
		o.APIOptions = append(o.APIOptions, v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware)
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})

	expiry := time.Duration(p.PresignExpiryHours) * time.Hour
	if expiry <= 0 {
		expiry = 24 * time.Hour
	}

	return &S3Storage{
		client:        client,
		bucket:        bucket,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(p.PublicBaseURL), "/"),
		presignExpiry: expiry,
	}, nil
}

// Save uploads data to S3 and returns either a public URL (when PublicBaseURL is
// configured) or a presigned GET URL valid for PresignExpiryHours.
func (s *S3Storage) Save(ctx context.Context, key, contentType string, data []byte) (string, error) {
	key = strings.TrimLeft(strings.TrimSpace(key), "/")
	if key == "" {
		return "", errors.New("S3 object key is required")
	}
	size := int64(len(data))
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           &key,
		Body:          bytes.NewReader(data),
		ContentLength: &size,
		ContentType:   &contentType,
	})
	if err != nil {
		return "", fmt.Errorf("S3 PutObject: %w", err)
	}

	if s.publicBaseURL != "" {
		return s.publicBaseURL + "/" + key, nil
	}

	presignClient := s3.NewPresignClient(s.client)
	result, err := presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: &s.bucket,
		Key:    &key,
	}, s3.WithPresignExpires(s.presignExpiry))
	if err != nil {
		return "", fmt.Errorf("S3 presign GetObject: %w", err)
	}
	return result.URL, nil
}

// HeadBucket verifies bucket reachability and credentials against the S3 endpoint.
func (s *S3Storage) HeadBucket(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: &s.bucket,
	})
	if err != nil {
		return fmt.Errorf("S3 HeadBucket: %w", err)
	}
	return nil
}
