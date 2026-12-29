// Package storage keeps files in two private buckets of an S3-compatible service: browsers
// upload to quarantine, and only checked files are copied to clean. See ADR 0017.
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// ErrNotFound means that there is no such file.
var ErrNotFound = errors.New("file not found in storage")

// Config describes the storage service. The API and the worker have different keys: the API
// may only write to quarantine and read from clean.
type Config struct {
	// Endpoint must be the address that browsers use if the program signs URLs, because the
	// host is part of the signature.
	Endpoint         string `env:"STORAGE_ENDPOINT,required,notEmpty"`
	Region           string `env:"STORAGE_REGION" envDefault:"us-east-1"`
	AccessKey        string `env:"STORAGE_ACCESS_KEY,required,notEmpty"`
	SecretKey        string `env:"STORAGE_SECRET_KEY,required,notEmpty"`
	QuarantineBucket string `env:"STORAGE_QUARANTINE_BUCKET" envDefault:"quarantine"`
	CleanBucket      string `env:"STORAGE_CLEAN_BUCKET" envDefault:"clean"`
}

// Client talks to the storage service.
type Client struct {
	s3                *s3.Client
	signer            *s3.PresignClient
	quarantine, clean string
}

// New returns a Client. It does not connect yet.
func New(cfg Config) *Client {
	client := s3.New(s3.Options{
		BaseEndpoint: &cfg.Endpoint, Region: cfg.Region, UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		// Compatible services do not all support the newer checksum headers.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &Client{s3: client, signer: s3.NewPresignClient(client), quarantine: cfg.QuarantineBucket, clean: cfg.CleanBucket}
}

// SignUpload returns a URL that accepts one file of exactly size bytes into quarantine.
// Until it expires, the file can also be replaced. It needs no connection.
func (c *Client) SignUpload(ctx context.Context, key string, size int64, validFor time.Duration) (string, error) {
	request, err := c.signer.PresignPutObject(ctx,
		&s3.PutObjectInput{Bucket: &c.quarantine, Key: &key, ContentLength: &size}, s3.WithPresignExpires(validFor))
	if err != nil {
		return "", fmt.Errorf("sign upload: %w", err)
	}
	return request.URL, nil
}

// SignDownload returns a URL for a clean file. Browsers save it under fileName and never
// show it as a page. It needs no connection.
func (c *Client) SignDownload(ctx context.Context, key, fileName, contentType string, validFor time.Duration) (string, error) {
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": fileName})
	request, err := c.signer.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: &c.clean, Key: &key, ResponseContentDisposition: &disposition, ResponseContentType: &contentType,
		ResponseCacheControl: aws.String("private, no-store"),
	}, s3.WithPresignExpires(validFor))
	if err != nil {
		return "", fmt.Errorf("sign download: %w", err)
	}
	return request.URL, nil
}

// ReadUploaded returns a file from quarantine, but never more than limit bytes of it.
func (c *Client) ReadUploaded(ctx context.Context, key string, limit int64) (content []byte, err error) {
	object, err := c.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &c.quarantine, Key: &key})
	if _, missing := errors.AsType[*types.NoSuchKey](err); missing {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("open uploaded file: %w", err)
	}
	defer func() { err = errors.Join(err, object.Body.Close()) }()
	content, err = io.ReadAll(io.LimitReader(object.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("read uploaded file: %w", err)
	}
	return content, nil
}

// Release stores checked content in clean.
func (c *Client) Release(ctx context.Context, key string, content []byte, contentType string) error {
	_, err := c.s3.PutObject(ctx, &s3.PutObjectInput{Bucket: &c.clean, Key: &key, Body: bytes.NewReader(content), ContentType: &contentType})
	if err != nil {
		return fmt.Errorf("store clean file: %w", err)
	}
	return nil
}

// RemoveUploaded deletes a file from quarantine. A missing file is not an error.
func (c *Client) RemoveUploaded(ctx context.Context, key string) error {
	_, err := c.s3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &c.quarantine, Key: &key})
	if err != nil {
		return fmt.Errorf("remove uploaded file: %w", err)
	}
	return nil
}
