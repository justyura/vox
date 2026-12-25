package blob

import (
	"context"
	"fmt"
	"time"

	"github.com/justyura/vox/02_fileService/internal/model"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// R2Client stores files in Cloudflare R2. R2 speaks the S3 API, so it uses the same SDK as MinIO.
type R2Client struct {
	api    *minio.Client
	bucket string
	ttl    time.Duration
}

// NewR2Client takes the endpoint without https://, for example <account id>.r2.cloudflarestorage.com
func NewR2Client(endpoint, accessKeyID, secretAccessKey, bucket string, ttl time.Duration) (*R2Client, error) {
	if endpoint == "" || accessKeyID == "" || secretAccessKey == "" || bucket == "" {
		return nil, fmt.Errorf("r2: endpoint, access key id, secret access key and bucket are required")
	}
	api, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKeyID, secretAccessKey, ""),
		Secure: true,
		Region: "auto", // the only region R2 has
	})
	if err != nil {
		return nil, fmt.Errorf("create r2 client: %w", err)
	}
	return &R2Client{api: api, bucket: bucket, ttl: ttl}, nil
}

func (r *R2Client) Download(ctx context.Context, fileID string) (string, error) {
	link, err := r.api.PresignedGetObject(ctx, r.bucket, fileID, r.ttl, nil)
	if err != nil {
		return "", err
	}
	return link.String(), nil
}

func (r *R2Client) Upload(ctx context.Context, fileID string) (string, error) {
	link, err := r.api.PresignedPutObject(ctx, r.bucket, fileID, r.ttl)
	if err != nil {
		return "", err
	}
	return link.String(), nil
}

func (r *R2Client) Stat(ctx context.Context, fileID string) (int64, error) {
	info, err := r.api.StatObject(ctx, r.bucket, fileID, minio.StatObjectOptions{})
	if err != nil {
		if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
			return 0, model.ErrNotFound
		}
		return 0, fmt.Errorf("stat object: %w", err)
	}
	return info.Size, nil
}

func (r *R2Client) Delete(ctx context.Context, fileID string) error {
	return r.api.RemoveObject(ctx, r.bucket, fileID, minio.RemoveObjectOptions{})
}
