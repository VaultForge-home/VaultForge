package storage

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/VaultForge-home/vaultforge/internal/config"
)

// S3Bucket talks to any S3-compatible service: MinIO, Garage, Cloudflare R2,
// Backblaze B2, Wasabi, AWS.
type S3Bucket struct {
	c      *minio.Client
	bucket string
}

// NewS3 connects to a configured target.
func NewS3(t config.S3Target) (*S3Bucket, error) {
	region := t.Region
	if region == "" {
		region = "auto" // what R2 expects; MinIO ignores it
	}
	c, err := minio.New(t.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(t.AccessKey, t.SecretKey, ""),
		Secure: t.UseSSL,
		Region: region,
	})
	if err != nil {
		return nil, err
	}
	return &S3Bucket{c: c, bucket: t.Bucket}, nil
}

// TestBucket checks the credentials and that the bucket exists.
func (s *S3Bucket) TestBucket(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("bucket %q does not exist", s.bucket)
	}
	return nil
}

// List returns key -> size for everything under prefix.
func (s *S3Bucket) List(ctx context.Context, prefix string) (map[string]int64, error) {
	out := map[string]int64{}
	for obj := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		out[obj.Key] = obj.Size
	}
	return out, nil
}

// Put uploads one object. minio-go switches to multipart for large files,
// so multi-GB disk images upload in parts and resume per part on retry.
func (s *S3Bucket) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	_, err := s.c.PutObject(ctx, s.bucket, key, r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
		PartSize:    64 << 20,
	})
	return err
}

// PutOverwrite replaces a small object (the key bundle). Unlike Put it is
// meant for objects that change, so it ignores NoDelete semantics.
func (s *S3Bucket) PutOverwrite(ctx context.Context, key string, r io.Reader, size int64) error {
	return s.Put(ctx, key, r, size)
}

// Get downloads a small object into memory (at most 16 MiB).
func (s *S3Bucket) Get(ctx context.Context, key string) ([]byte, error) {
	obj, err := s.c.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	return io.ReadAll(io.LimitReader(obj, 16<<20))
}

// Delete removes one object. With bucket lock on, this fails until the
// retention period ends, which is exactly the ransomware protection we want.
func (s *S3Bucket) Delete(ctx context.Context, key string) error {
	return s.c.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

// PutStream uploads data of unknown length (a compressed disk image) in
// 64 MiB multipart parts.
func (s *S3Bucket) PutStream(ctx context.Context, key string, r io.Reader) (int64, error) {
	info, err := s.c.PutObject(ctx, s.bucket, key, r, -1, minio.PutObjectOptions{
		ContentType: "application/zstd",
		PartSize:    64 << 20,
	})
	return info.Size, err
}

// Open streams an object.
func (s *S3Bucket) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.c.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
}

// ObjectInfo describes one object.
type ObjectInfo struct {
	Key      string
	Size     int64
	Modified time.Time
}

// ListInfo lists objects under prefix with sizes and times.
func (s *S3Bucket) ListInfo(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	var out []ObjectInfo
	for obj := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		out = append(out, ObjectInfo{Key: obj.Key, Size: obj.Size, Modified: obj.LastModified})
	}
	return out, nil
}
