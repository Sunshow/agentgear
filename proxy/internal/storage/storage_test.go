package storage

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testPNGBytes = []byte("\x89PNG\r\n\x1a\nfake-png-payload")
var testTIFFBytes = []byte{'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00}

type fakeStorage struct {
	key         string
	contentType string
	data        []byte
	url         string
	err         error
}

func (f *fakeStorage) Save(_ context.Context, key, contentType string, data []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.key = key
	f.contentType = contentType
	f.data = append([]byte(nil), data...)
	if f.url != "" {
		return f.url, nil
	}
	return "https://cdn.example.com/" + key, nil
}

func TestDecodeImageDataURL(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(testPNGBytes)
	// Conflicting MIME header (jpeg) should be overridden by sniffed PNG magic bytes.
	raw := "DATA:image/jpeg;name=frame.jpg;BaSe64," + b64

	data, ct, err := DecodeImageDataURL(raw, 0)
	if err != nil {
		t.Fatalf("DecodeImageDataURL: %v", err)
	}
	if ct != "image/png" {
		t.Fatalf("contentType = %q, want image/png", ct)
	}
	if !bytes.Equal(data, testPNGBytes) {
		t.Fatalf("decoded bytes mismatch")
	}

	// Unpadded base64 and TIFF detection.
	rawUnpadded := "data:image/tiff;base64," + base64.RawStdEncoding.EncodeToString(testTIFFBytes)
	tiffData, tiffCT, err := DecodeImageDataURL(rawUnpadded, 0)
	if err != nil {
		t.Fatalf("DecodeImageDataURL unpadded tiff: %v", err)
	}
	if tiffCT != "image/tiff" || !bytes.Equal(tiffData, testTIFFBytes) {
		t.Fatalf("tiff decode = (%q, %v)", tiffCT, tiffData)
	}
}

func TestDecodeImageDataURLValidation(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		max     int64
		wantErr string
	}{
		{name: "not data url", url: "https://example.com/a.png", wantErr: "missing data: scheme"},
		{name: "missing comma", url: "data:image/png;base64", wantErr: "missing comma"},
		{name: "non image", url: "data:text/plain;base64,aGVsbG8=", wantErr: "is not an image"},
		{name: "non base64", url: "data:image/png,raw", wantErr: "not base64"},
		{name: "invalid base64", url: "data:image/png;base64,%%%", wantErr: "base64 payload"},
		{name: "invalid media type", url: "data:image/png;bad parameter;base64,aGVsbG8=", wantErr: "invalid media type"},
		{name: "parameter after base64", url: "data:image/png;base64;name=photo.png,aGVsbG8=", wantErr: "base64 marker must be the final header token"},
		{name: "duplicate base64 marker", url: "data:image/png;base64;base64,aGVsbG8=", wantErr: "duplicate base64 marker"},
		{name: "exceeds limit", url: "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("1234")), max: 3, wantErr: "exceeds 3 bytes"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := DecodeImageDataURL(tc.url, tc.max)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestImageUploaderUploadDataURL(t *testing.T) {
	store := &fakeStorage{}
	uploader := NewImageUploader(store, "/seedance/images", 1024)
	uploader.now = func() time.Time {
		return time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	}

	b64 := base64.StdEncoding.EncodeToString(testPNGBytes)
	url, size, err := uploader.UploadDataURL(context.Background(), "data:image/png;base64,"+b64)
	if err != nil {
		t.Fatalf("UploadDataURL: %v", err)
	}
	if size != len(testPNGBytes) {
		t.Fatalf("size = %d, want %d", size, len(testPNGBytes))
	}
	if !strings.HasPrefix(store.key, "seedance/images/2026/12/22/") || !strings.HasSuffix(store.key, ".png") {
		t.Fatalf("unexpected key = %q", store.key)
	}
	if url != "https://cdn.example.com/"+store.key {
		t.Fatalf("url = %q", url)
	}

	// Invalid data URL wraps InvalidDataURLError (400), whereas S3 error does not (502).
	_, _, err = uploader.UploadDataURL(context.Background(), "data:text/plain;base64,aGVsbG8=")
	if !IsInvalidDataURLError(err) {
		t.Fatalf("expected InvalidDataURLError, got %v", err)
	}
	store.err = errors.New("s3 down")
	_, _, err = uploader.UploadDataURL(context.Background(), "data:image/png;base64,"+b64)
	if err == nil || IsInvalidDataURLError(err) {
		t.Fatalf("expected storage error, got %v", err)
	}
}

func TestS3StoragePutPresignPublicURLAndHeadBucket(t *testing.T) {
	var (
		lastMethod string
		lastPath   string
		lastCT     string
		lastBody   []byte
	)
	mockS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastCT = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		lastBody = body
		w.Header().Set("ETag", `"etag-1"`)
		w.WriteHeader(http.StatusOK)
	}))
	defer mockS3.Close()

	// 1. With PublicBaseURL
	s3Public, err := NewS3Storage(context.Background(), S3Params{
		Endpoint:        mockS3.URL,
		Region:          "auto",
		Bucket:          "media-bucket",
		AccessKeyID:     "ak-test",
		SecretAccessKey: "sk-test",
		ForcePathStyle:  true,
		PublicBaseURL:   "https://cdn.media.test/",
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}
	if err := s3Public.HeadBucket(context.Background()); err != nil {
		t.Fatalf("HeadBucket: %v", err)
	}
	if lastMethod != http.MethodHead || lastPath != "/media-bucket" {
		t.Fatalf("HeadBucket call = %s %s", lastMethod, lastPath)
	}

	directURL, err := s3Public.Save(context.Background(), "images/2026/12/22/test.png", "image/png", testPNGBytes)
	if err != nil {
		t.Fatalf("Save public: %v", err)
	}
	if directURL != "https://cdn.media.test/images/2026/12/22/test.png" {
		t.Fatalf("directURL = %q", directURL)
	}
	if lastMethod != http.MethodPut || lastPath != "/media-bucket/images/2026/12/22/test.png" || lastCT != "image/png" || !bytes.Equal(lastBody, testPNGBytes) {
		t.Fatalf("PutObject = %s %s ct=%q", lastMethod, lastPath, lastCT)
	}

	// 2. Without PublicBaseURL -> presigned URL
	s3Presign, err := NewS3Storage(context.Background(), S3Params{
		Endpoint:           mockS3.URL,
		Region:             "auto",
		Bucket:             "media-bucket",
		AccessKeyID:        "ak-test",
		SecretAccessKey:    "sk-test",
		ForcePathStyle:     true,
		PresignExpiryHours: 12,
	})
	if err != nil {
		t.Fatalf("NewS3Storage presign: %v", err)
	}
	presignedURL, err := s3Presign.Save(context.Background(), "images/test.png", "image/png", testPNGBytes)
	if err != nil {
		t.Fatalf("Save presign: %v", err)
	}
	if !strings.HasPrefix(presignedURL, mockS3.URL+"/media-bucket/images/test.png?") ||
		!strings.Contains(presignedURL, "X-Amz-Signature=") ||
		!strings.Contains(presignedURL, "X-Amz-Expires=43200") {
		t.Fatalf("presignedURL = %q", presignedURL)
	}
}
