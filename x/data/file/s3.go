package file

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	storefile "github.com/birdordev/plumego/store/file"
)

const (
	s3ErrorBodyLimit            = 4 << 10
	defaultS3MaxSinglePutBytes  = 5 * 1024 * 1024 * 1024
	s3UploadLimitReaderOverhead = 1
)

// S3Storage implements Storage using an S3-compatible object store.
// Objects are organised as: {tenantID}/{YYYY}/{MM}/{DD}/{id}{ext}
type S3Storage struct {
	endpoint          string
	region            string
	bucket            string
	accessKey         string
	secretKey         string
	useSSL            bool
	pathStyle         bool
	tempDir           string
	maxSinglePutBytes int64
	client            *http.Client
	signer            *S3Signer
	metadata          MetadataManager
}

// NewS3Storage creates a new S3-compatible storage.
func NewS3Storage(config S3Config, metadata MetadataManager) (*S3Storage, error) {
	if config.Endpoint == "" || config.Bucket == "" {
		return nil, fmt.Errorf("s3: endpoint and bucket are required")
	}
	if config.MaxSinglePutBytes < 0 {
		return nil, fmt.Errorf("%w: max single PUT bytes must be non-negative", storefile.ErrInvalidSize)
	}
	maxSinglePutBytes := config.MaxSinglePutBytes
	if maxSinglePutBytes == 0 {
		maxSinglePutBytes = defaultS3MaxSinglePutBytes
	}

	s := &S3Storage{
		endpoint:          config.Endpoint,
		region:            config.Region,
		bucket:            config.Bucket,
		accessKey:         config.AccessKey,
		secretKey:         config.SecretKey,
		useSSL:            config.UseSSL,
		pathStyle:         config.PathStyle,
		tempDir:           config.TempDir,
		maxSinglePutBytes: maxSinglePutBytes,
		client:            &http.Client{Timeout: 60 * time.Second},
		metadata:          metadata,
	}

	if s.region == "" {
		s.region = "us-east-1"
	}

	s.signer = NewS3Signer(s.accessKey, s.secretKey, s.region)
	return s, nil
}

// Put uploads a file to S3 storage under the tenant's key prefix.
func (s *S3Storage) Put(ctx context.Context, opts PutOptions) (*File, error) {
	return s.put(ctx, opts, nil)
}

// PutStaged borrows an already validated, immutable file of opts.Size bytes.
// The caller owns the reader and must keep it readable until PutStaged returns.
func (s *S3Storage) PutStaged(ctx context.Context, opts PutOptions, source io.ReaderAt) (*File, error) {
	if source == nil || opts.Size < 0 {
		return nil, &storefile.Error{Op: "Put", Err: storefile.ErrInvalidSize}
	}
	return s.put(ctx, opts, source)
}

func (s *S3Storage) put(ctx context.Context, opts PutOptions, staged io.ReaderAt) (*File, error) {
	if ctx == nil {
		return nil, &storefile.Error{Op: "Put", Err: errors.New("missing context")}
	}
	tenantID, err := cleanTenantID(opts.TenantID)
	if err != nil {
		return nil, &storefile.Error{Op: "Put", Path: opts.TenantID, Err: err}
	}

	fileID, err := generateID()
	if err != nil {
		return nil, &storefile.Error{Op: "Put", Path: opts.TenantID, Err: err}
	}

	ext := path.Ext(opts.FileName)
	if ext == "" && opts.ContentType != "" {
		ext = mimeToExt(opts.ContentType)
	}

	now := time.Now()
	objectKey := path.Join(
		tenantID,
		fmt.Sprintf("%d", now.Year()),
		fmt.Sprintf("%02d", now.Month()),
		fmt.Sprintf("%02d", now.Day()),
		fileID+ext,
	)
	if err := s.validateS3PutSize(opts.Size, objectKey); err != nil {
		return nil, err
	}

	var body io.Reader
	var size int64
	var hashString string
	if staged != nil {
		hash := sha256.New()
		size, err = io.Copy(hash, localUploadReader{ctx, io.NewSectionReader(staged, 0, opts.Size)})
		if err != nil {
			return nil, err
		}
		if size != opts.Size {
			return nil, &storefile.Error{Op: "Put", Path: objectKey, Err: storefile.ErrInvalidSize}
		}
		hashString = hex.EncodeToString(hash.Sum(nil))
		body = io.NewSectionReader(staged, 0, size)
	} else {
		var cleanup func()
		body, size, hashString, cleanup, err = s.stageUpload(ctx, opts.Reader, objectKey)
		if err != nil {
			return nil, err
		}
		defer cleanup()
	}

	if s.metadata != nil {
		existing, err := s.metadata.GetByHash(ctx, tenantID, hashString)
		if err == nil && existing != nil {
			return existing, nil
		}
	}

	if err := s.uploadObject(ctx, objectKey, opts.ContentType, body, size, hashString); err != nil {
		return nil, err
	}

	file := &File{
		File: storefile.File{
			ID:          fileID,
			Name:        opts.FileName,
			Path:        objectKey,
			Size:        size,
			MimeType:    opts.ContentType,
			Extension:   ext,
			Hash:        hashString,
			StorageType: "s3",
			Metadata:    opts.Metadata,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		TenantID:   tenantID,
		UploadedBy: opts.UploadedBy,
	}

	if s.metadata != nil {
		if err := s.metadata.Save(ctx, file); err != nil {
			if cleanupErr := s.Delete(ctx, objectKey); cleanupErr != nil {
				return nil, errors.Join(
					fmt.Errorf("save metadata: %w", err),
					fmt.Errorf("cleanup uploaded object %q after metadata failure: %w", objectKey, cleanupErr),
				)
			}
			return nil, fmt.Errorf("save metadata: %w", err)
		}
	}

	return file, nil
}

func (s *S3Storage) uploadObject(ctx context.Context, objectKey, contentType string, body io.Reader, size int64, hashString string) error {
	reqURL := s.buildURL(objectKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, reqURL, body)
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", contentType)
	req.ContentLength = size

	if err := s.signer.SignRequest(req, hashString); err != nil {
		return err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return &storefile.Error{Op: "Put", Path: objectKey, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body := readS3ErrorBody(resp.Body)
		return &storefile.Error{
			Op:   "Put",
			Path: objectKey,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}
	return nil
}

// stageUpload signs and sends the same private bytes. The prefix bounds memory
// for unknown-size input and doubles as the start of the disk staging file.
func (s *S3Storage) stageUpload(ctx context.Context, src io.Reader, key string) (io.Reader, int64, string, func(), error) {
	const memoryLimit = 128 << 10
	source := s.limitUploadReader(localUploadReader{ctx, src})
	prefix, err := io.ReadAll(io.LimitReader(source, memoryLimit+1))
	if err != nil {
		return nil, 0, "", nil, err
	}
	if len(prefix) <= memoryLimit {
		size := int64(len(prefix))
		if err := s.validateS3PutSize(size, key); err != nil {
			return nil, 0, "", nil, err
		}
		sum := sha256.Sum256(prefix)
		return bytes.NewReader(prefix), size, hex.EncodeToString(sum[:]), func() {}, nil
	}
	tmp, err := os.CreateTemp(s.tempDir, "plumego-s3-upload-*")
	if err != nil {
		return nil, 0, "", nil, &storefile.Error{Op: "Put", Path: key, Err: err}
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), io.MultiReader(bytes.NewReader(prefix), source))
	if err == nil {
		err = s.validateS3PutSize(size, key)
	}
	if err == nil {
		if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
			err = &storefile.Error{Op: "Put", Path: key, Err: seekErr}
		}
	}
	if err != nil {
		cleanup()
		return nil, 0, "", nil, err
	}
	// The request borrows the file until cleanup, including on transport errors.
	return struct{ io.Reader }{tmp}, size, hex.EncodeToString(hash.Sum(nil)), cleanup, nil
}

func (s *S3Storage) validateS3PutSize(size int64, objectKey string) error {
	if size < 0 {
		return nil
	}
	if size > s.maxSinglePutBytes {
		return &storefile.Error{
			Op:   "Put",
			Path: objectKey,
			Err:  fmt.Errorf("%w: object size %d exceeds S3 single PUT limit %d", storefile.ErrInvalidSize, size, s.maxSinglePutBytes),
		}
	}
	return nil
}

func (s *S3Storage) limitUploadReader(r io.Reader) io.Reader {
	if s.maxSinglePutBytes <= 0 {
		return r
	}
	return &io.LimitedReader{R: r, N: s.maxSinglePutBytes + s3UploadLimitReaderOverhead}
}

// Get retrieves a file from S3 storage.
func (s *S3Storage) Get(ctx context.Context, p string) (io.ReadCloser, error) {
	return s.get(ctx, p, "Get", "", "", 0)
}

// GetRange 打开指定对象的一段内容。offset 从零开始，size 为对象总字节数。
// 调用方负责关闭返回的流。
func (s *S3Storage) GetRange(ctx context.Context, p string, offset, length, size int64) (io.ReadCloser, error) {
	if offset < 0 || length <= 0 || size < length || offset > size-length {
		return nil, &storefile.Error{Op: "GetRange", Path: p, Err: storefile.ErrInvalidSize}
	}
	last := offset + length - 1
	return s.get(ctx, p, "GetRange", fmt.Sprintf("bytes=%d-%d", offset, last),
		fmt.Sprintf("bytes %d-%d/%d", offset, last, size), length)
}

func (s *S3Storage) get(ctx context.Context, p, op, rangeRequest, contentRange string, length int64) (io.ReadCloser, error) {
	if !isPathSafe(p) {
		return nil, &storefile.Error{Op: op, Path: p, Err: storefile.ErrInvalidPath}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.buildURL(p), nil)
	if err != nil {
		return nil, err
	}

	expected := http.StatusOK
	if rangeRequest != "" {
		expected = http.StatusPartialContent
		req.Header.Set("Range", rangeRequest)
		req.Header.Set("Accept-Encoding", "identity")
	}
	if err := s.signer.SignRequest(req, ""); err != nil {
		return nil, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &storefile.Error{Op: op, Path: p, Err: err}
	}

	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, &storefile.Error{Op: op, Path: p, Err: storefile.ErrNotFound}
	}

	if resp.StatusCode != expected {
		if rangeRequest != "" {
			_ = resp.Body.Close()
			return nil, &storefile.Error{Op: op, Path: p, Err: fmt.Errorf("unexpected S3 range status %d", resp.StatusCode)}
		}
		body := readS3ErrorBody(resp.Body)
		_ = resp.Body.Close()
		return nil, &storefile.Error{
			Op:   op,
			Path: p,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}
	if rangeRequest != "" && (resp.Header.Get("Content-Range") != contentRange ||
		resp.ContentLength >= 0 && resp.ContentLength != length) {
		_ = resp.Body.Close()
		return nil, &storefile.Error{Op: op, Path: p, Err: errors.New("unexpected S3 content range")}
	}

	return resp.Body, nil
}

// Delete removes a file from S3 storage.
func (s *S3Storage) Delete(ctx context.Context, p string) error {
	if !isPathSafe(p) {
		return &storefile.Error{Op: "Delete", Path: p, Err: storefile.ErrInvalidPath}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.buildURL(p), nil)
	if err != nil {
		return err
	}

	if err := s.signer.SignRequest(req, ""); err != nil {
		return err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return &storefile.Error{Op: "Delete", Path: p, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return &storefile.Error{Op: "Delete", Path: p, Err: storefile.ErrNotFound}
	}

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body := readS3ErrorBody(resp.Body)
		return &storefile.Error{
			Op:   "Delete",
			Path: p,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}

	return nil
}

// Exists checks if a file exists in S3 storage.
func (s *S3Storage) Exists(ctx context.Context, p string) (bool, error) {
	if !isPathSafe(p) {
		return false, &storefile.Error{Op: "Exists", Path: p, Err: storefile.ErrInvalidPath}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.buildURL(p), nil)
	if err != nil {
		return false, err
	}

	if err := s.signer.SignRequest(req, ""); err != nil {
		return false, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return false, &storefile.Error{Op: "Exists", Path: p, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body := readS3ErrorBody(resp.Body)
		return false, &storefile.Error{
			Op:   "Exists",
			Path: p,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}

	return true, nil
}

// Stat returns file information from S3 storage.
func (s *S3Storage) Stat(ctx context.Context, p string) (*storefile.FileStat, error) {
	if !isPathSafe(p) {
		return nil, &storefile.Error{Op: "Stat", Path: p, Err: storefile.ErrInvalidPath}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.buildURL(p), nil)
	if err != nil {
		return nil, err
	}

	if err := s.signer.SignRequest(req, ""); err != nil {
		return nil, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &storefile.Error{Op: "Stat", Path: p, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, &storefile.Error{Op: "Stat", Path: p, Err: storefile.ErrNotFound}
	}

	if resp.StatusCode != http.StatusOK {
		body := readS3ErrorBody(resp.Body)
		return nil, &storefile.Error{
			Op:   "Stat",
			Path: p,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}

	return &storefile.FileStat{
		Path:        p,
		Size:        resp.ContentLength,
		ContentType: resp.Header.Get("Content-Type"),
	}, nil
}

// List returns files in S3 storage matching the prefix.
func (s *S3Storage) List(ctx context.Context, prefix string, limit int) ([]*storefile.FileStat, error) {
	if !isListPrefixSafe(prefix) {
		return nil, &storefile.Error{Op: "List", Path: prefix, Err: storefile.ErrInvalidPath}
	}
	var results []*storefile.FileStat
	continuationToken := ""

	for {
		page, err := s.listPage(ctx, prefix, continuationToken, remainingListLimit(limit, len(results)))
		if err != nil {
			return nil, err
		}

		for _, item := range page.Contents {
			if limit > 0 && len(results) >= limit {
				return results, nil
			}
			results = append(results, &storefile.FileStat{
				Path:         item.Key,
				Size:         item.Size,
				ModifiedTime: item.LastModified,
			})
		}

		if limit > 0 && len(results) >= limit {
			return results, nil
		}
		if !page.IsTruncated {
			return results, nil
		}
		if page.NextContinuationToken == "" {
			return nil, &storefile.Error{Op: "List", Path: prefix, Err: errors.New("s3: truncated list response missing continuation token")}
		}
		continuationToken = page.NextContinuationToken
	}
}

type s3ListPage struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string    `xml:"Key"`
		Size         int64     `xml:"Size"`
		LastModified time.Time `xml:"LastModified"`
	} `xml:"Contents"`
}

func (s *S3Storage) listPage(ctx context.Context, prefix, continuationToken string, maxKeys int) (*s3ListPage, error) {
	reqURL := s.buildURL("")
	query := url.Values{}
	query.Set("list-type", "2")
	if prefix != "" {
		query.Set("prefix", prefix)
	}
	if continuationToken != "" {
		query.Set("continuation-token", continuationToken)
	}
	if maxKeys > 0 {
		query.Set("max-keys", fmt.Sprintf("%d", maxKeys))
	}
	reqURL += "?" + query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}

	if err := s.signer.SignRequest(req, ""); err != nil {
		return nil, err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &storefile.Error{Op: "List", Path: prefix, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body := readS3ErrorBody(resp.Body)
		return nil, &storefile.Error{
			Op:   "List",
			Path: prefix,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}

	var page s3ListPage
	if err := xml.NewDecoder(resp.Body).Decode(&page); err != nil {
		return nil, err
	}
	return &page, nil
}

func remainingListLimit(limit, current int) int {
	if limit <= 0 {
		return 0
	}
	remaining := limit - current
	if remaining < 0 {
		return 0
	}
	return remaining
}

// GetURL returns a presigned URL for accessing the file.
func (s *S3Storage) GetURL(ctx context.Context, p string, expiry time.Duration) (string, error) {
	if !isPathSafe(p) {
		return "", &storefile.Error{Op: "GetURL", Path: p, Err: storefile.ErrInvalidPath}
	}
	if expiry <= 0 {
		expiry = 15 * time.Minute
	}

	req, err := http.NewRequest(http.MethodGet, s.buildURL(p), nil)
	if err != nil {
		return "", err
	}

	return s.signer.PresignRequest(req, expiry)
}

// Copy copies a file within S3 storage.
func (s *S3Storage) Copy(ctx context.Context, srcPath, dstPath string) error {
	if !isPathSafe(srcPath) {
		return &storefile.Error{Op: "Copy", Path: srcPath, Err: storefile.ErrInvalidPath}
	}
	if !isPathSafe(dstPath) {
		return &storefile.Error{Op: "Copy", Path: dstPath, Err: storefile.ErrInvalidPath}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.buildURL(dstPath), nil)
	if err != nil {
		return err
	}

	req.Header.Set("x-amz-copy-source", "/"+escapeObjectKey(s.bucket+"/"+strings.TrimLeft(srcPath, "/")))

	if err := s.signer.SignRequest(req, ""); err != nil {
		return err
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return &storefile.Error{Op: "Copy", Path: dstPath, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body := readS3ErrorBody(resp.Body)
		return &storefile.Error{
			Op:   "Copy",
			Path: dstPath,
			Err:  fmt.Errorf("s3: status %d: %s", resp.StatusCode, body),
		}
	}

	return nil
}

func (s *S3Storage) buildURL(objectKey string) string {
	objectKey = escapeObjectKey(objectKey)

	scheme := "https"
	if !s.useSSL {
		scheme = "http"
	}

	if s.pathStyle {
		return fmt.Sprintf("%s://%s/%s/%s", scheme, s.endpoint, s.bucket, objectKey)
	}

	return fmt.Sprintf("%s://%s.%s/%s", scheme, s.bucket, s.endpoint, objectKey)
}

func escapeObjectKey(objectKey string) string {
	objectKey = strings.TrimLeft(objectKey, "/")
	if objectKey == "" {
		return ""
	}

	parts := strings.Split(objectKey, "/")
	escaped := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			escaped = append(escaped, "%2E%2E")
		default:
			escaped = append(escaped, url.PathEscape(part))
		}
	}
	return strings.Join(escaped, "/")
}

func readS3ErrorBody(body io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(body, s3ErrorBodyLimit+1))
	if len(data) <= s3ErrorBodyLimit {
		return string(data)
	}
	return string(data[:s3ErrorBodyLimit]) + "...(truncated)"
}
