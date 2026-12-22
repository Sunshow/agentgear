package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

// DefaultMaxImageBytes is the default decoded size cap for a single base64 image (32 MiB).
const DefaultMaxImageBytes int64 = 32 << 20

// ObjectStorage writes binary objects to an S3-compatible store and returns an
// HTTP(S) URL (either a public CDN/bucket URL or a presigned GET URL).
type ObjectStorage interface {
	Save(ctx context.Context, key, contentType string, data []byte) (url string, err error)
}

// InvalidDataURLError signals client-side malformed or oversized image data URLs
// so HTTP handlers can respond with 400 Bad Request rather than 502 Bad Gateway.
type InvalidDataURLError struct {
	Err error
}

func (e *InvalidDataURLError) Error() string {
	return e.Err.Error()
}

func (e *InvalidDataURLError) Unwrap() error {
	return e.Err
}

// IsInvalidDataURLError reports whether err came from invalid client data-URL input.
func IsInvalidDataURLError(err error) bool {
	var target *InvalidDataURLError
	return errors.As(err, &target)
}

// IsDataURL reports whether rawURL begins with a "data:" scheme (case-insensitive).
func IsDataURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	return len(trimmed) >= len("data:") && strings.EqualFold(trimmed[:len("data:")], "data:")
}

// ImageUploader decodes base64 image data URLs and uploads them to ObjectStorage
// under a date-partitioned content-addressed key (<prefix>YYYY/MM/DD/<sha256>.<ext>).
type ImageUploader struct {
	storage       ObjectStorage
	prefix        string
	maxImageBytes int64
	now           func() time.Time
}

// NewImageUploader creates an ImageUploader. If storage is nil, nil is returned.
func NewImageUploader(storage ObjectStorage, prefix string, maxImageBytes int64) *ImageUploader {
	if storage == nil {
		return nil
	}
	prefix = strings.TrimLeft(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		prefix = "images/"
	} else if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if maxImageBytes <= 0 {
		maxImageBytes = DefaultMaxImageBytes
	}
	return &ImageUploader{
		storage:       storage,
		prefix:        prefix,
		maxImageBytes: maxImageBytes,
		now:           time.Now,
	}
}

// UploadDataURL decodes a base64 image data URL and stores it in ObjectStorage.
func (u *ImageUploader) UploadDataURL(ctx context.Context, rawURL string) (string, int, error) {
	if u == nil || u.storage == nil {
		return rawURL, 0, nil
	}
	data, contentType, err := DecodeImageDataURL(rawURL, u.maxImageBytes)
	if err != nil {
		return "", 0, &InvalidDataURLError{Err: err}
	}
	key := u.buildKey(data, contentType)
	uploadedURL, err := u.storage.Save(ctx, key, contentType, data)
	if err != nil {
		return "", 0, fmt.Errorf("upload image to S3: %w", err)
	}
	return uploadedURL, len(data), nil
}

func (u *ImageUploader) buildKey(data []byte, contentType string) string {
	sum := sha256.Sum256(data)
	datePart := u.now().UTC().Format("2006/01/02")
	return u.prefix + datePart + "/" + hex.EncodeToString(sum[:]) + ExtensionForContentType(contentType)
}

// DecodeImageDataURL validates and decodes a base64-encoded image data URL
// (e.g. "data:image/png;base64,iVBOR..."), enforcing maxBytes on the decoded
// binary payload and sniffing magic bytes so Content-Type matches actual image data.
func DecodeImageDataURL(rawURL string, maxBytes int64) ([]byte, string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if !IsDataURL(trimmed) {
		return nil, "", errors.New("decode image data URL: missing data: scheme")
	}
	header, payload, ok := strings.Cut(trimmed[len("data:"):], ",")
	if !ok {
		return nil, "", errors.New("decode image data URL: missing comma separator")
	}

	parts := strings.Split(header, ";")
	if strings.TrimSpace(parts[0]) == "" {
		return nil, "", errors.New("decode image data URL: missing media type")
	}
	base64Index := len(parts) - 1
	if base64Index < 1 || !strings.EqualFold(strings.TrimSpace(parts[base64Index]), "base64") {
		for i := 1; i < base64Index; i++ {
			if strings.EqualFold(strings.TrimSpace(parts[i]), "base64") {
				return nil, "", errors.New("decode image data URL: base64 marker must be the final header token")
			}
		}
		return nil, "", errors.New("decode image data URL: payload is not base64 encoded")
	}
	for i := 1; i < base64Index; i++ {
		if strings.EqualFold(strings.TrimSpace(parts[i]), "base64") {
			return nil, "", errors.New("decode image data URL: duplicate base64 marker")
		}
	}
	mediaTypeHeader := strings.Join(parts[:base64Index], ";")
	declaredType, _, err := mime.ParseMediaType(mediaTypeHeader)
	if err != nil {
		return nil, "", fmt.Errorf("decode image data URL: invalid media type: %w", err)
	}
	declaredType = strings.ToLower(declaredType)
	if !strings.HasPrefix(declaredType, "image/") {
		return nil, "", fmt.Errorf("decode image data URL: media type %q is not an image", declaredType)
	}

	if maxBytes <= 0 {
		maxBytes = DefaultMaxImageBytes
	}

	payload = strings.TrimSpace(payload)
	if payload == "" {
		return nil, "", errors.New("decode image data URL: empty base64 payload")
	}
	var payloadReader io.Reader = strings.NewReader(payload)
	if !strings.ContainsAny(payload, "\r\n \t") {
		if rem := len(payload) % 4; rem == 2 || rem == 3 {
			payloadReader = io.MultiReader(payloadReader, strings.NewReader("=="[:4-rem]))
		}
	}

	decoder := base64.NewDecoder(base64.StdEncoding, payloadReader)
	data, err := io.ReadAll(io.LimitReader(decoder, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("decode image data URL base64 payload: %w", err)
	}
	if len(data) == 0 {
		return nil, "", errors.New("decode image data URL: empty decoded image")
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("decoded image data URL exceeds %d bytes", maxBytes)
	}

	contentType := detectedImageContentType(data)
	if contentType == "" {
		contentType = declaredType
	}
	return data, contentType, nil
}

func detectedImageContentType(data []byte) string {
	// TIFF magic bytes: little-endian "II*\x00" or big-endian "MM\x00*"
	if len(data) >= 4 && (bytes.Equal(data[:4], []byte{'I', 'I', 0x2A, 0x00}) || bytes.Equal(data[:4], []byte{'M', 'M', 0x00, 0x2A})) {
		return "image/tiff"
	}
	ct := strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0])
	if strings.HasPrefix(ct, "image/") {
		return ct
	}
	return ""
}

// ExtensionForContentType maps an image MIME type to a canonical file extension.
func ExtensionForContentType(ct string) string {
	ct = strings.ToLower(ct)
	switch {
	case strings.Contains(ct, "png"):
		return ".png"
	case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
		return ".jpg"
	case strings.Contains(ct, "webp"):
		return ".webp"
	case strings.Contains(ct, "gif"):
		return ".gif"
	case strings.Contains(ct, "bmp"):
		return ".bmp"
	case strings.Contains(ct, "tiff"), strings.Contains(ct, "tif"):
		return ".tiff"
	case strings.Contains(ct, "avif"):
		return ".avif"
	case strings.Contains(ct, "heic"):
		return ".heic"
	case strings.Contains(ct, "heif"):
		return ".heif"
	case strings.Contains(ct, "svg"):
		return ".svg"
	case strings.Contains(ct, "icon"):
		return ".ico"
	default:
		return ".png"
	}
}
