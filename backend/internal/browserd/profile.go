package browserd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/vault"
)

const (
	// MaxArchiveBytes bounds an unencrypted profile archive to protect worker RAM/disk.
	MaxArchiveBytes = 256 * 1024 * 1024 // 256 MiB
	dekLen          = 32
)

var (
	ErrProfileNotFound = errors.New("profile archive not found")
	ErrBadDEK          = errors.New("profile DEK must be 32 bytes")
)

// profileInclude lists the Chromium paths relative to user-data-dir that hold
// login sessions, cookies, storage and open tabs (excluding caches and locks).
var profileInclude = []string{
	"Local State",
	"Default/Cookies",
	"Default/Cookies-journal",
	"Default/Preferences",
	"Default/Secure Preferences",
	"Default/Local Storage",
	"Default/Session Storage",
	"Default/IndexedDB",
	"Default/Sessions",
	"Default/Web Data",
	"Default/Web Data-journal",
	"Default/Network",
}

// profileExcludeNames are never archived even inside included subtrees.
var profileExcludeNames = map[string]bool{
	"Cache":            true,
	"Code Cache":       true,
	"GPUCache":         true,
	"GrShaderCache":    true,
	"ShaderCache":      true,
	"Service Worker":   true,
	"Crashpad":         true,
	"SingletonLock":    true,
	"SingletonSocket":  true,
	"SingletonCookie":  true,
	"LOCK":             true,
	"TransportSecurity": false,
}

// EnsureRestorePrefs writes session.restore_on_startup=1 in Default/Preferences
// so Chromium reopens previous tabs and keeps session cookies across wake-ups.
func EnsureRestorePrefs(profileDir string) error {
	defDir := filepath.Join(profileDir, "Default")
	if err := os.MkdirAll(defDir, 0o700); err != nil {
		return err
	}
	prefsPath := filepath.Join(defDir, "Preferences")
	prefs := map[string]any{}
	if b, err := os.ReadFile(prefsPath); err == nil && len(b) > 0 {
		_ = json.Unmarshal(b, &prefs)
	}
	sess, _ := prefs["session"].(map[string]any)
	if sess == nil {
		sess = map[string]any{}
	}
	sess["restore_on_startup"] = 1
	prefs["session"] = sess

	prof, _ := prefs["profile"].(map[string]any)
	if prof == nil {
		prof = map[string]any{}
	}
	prof["exit_type"] = "Normal"
	prof["exited_cleanly"] = true
	prefs["profile"] = prof

	out, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	return os.WriteFile(prefsPath, out, 0o600)
}

// PackAndEncrypt archives session-relevant files from profileDir, compresses
// with gzip, and seals with AES-256-GCM using dek and AAD "browser-profile:<id>".
func PackAndEncrypt(profileDir, profileID string, dek []byte) ([]byte, error) {
	if len(dek) != dekLen {
		return nil, ErrBadDEK
	}
	if err := EnsureRestorePrefs(profileDir); err != nil {
		return nil, err
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(gz)
	var total int64

	for _, rel := range profileInclude {
		abs := filepath.Join(profileDir, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if err := addToTar(tw, profileDir, abs, info, &total); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return sealProfile(dek, profileID, gzBuf.Bytes())
}

func addToTar(tw *tar.Writer, root, abs string, info os.FileInfo, total *int64) error {
	if profileExcludeNames[info.Name()] {
		return nil
	}
	// Never follow symlinks out of the profile directory.
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	rel = filepath.ToSlash(rel)

	if info.IsDir() {
		if err := tw.WriteHeader(&tar.Header{
			Name:     rel + "/",
			Mode:     0o700,
			Typeflag: tar.TypeDir,
			ModTime:  info.ModTime(),
		}); err != nil {
			return err
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if profileExcludeNames[e.Name()] {
				continue
			}
			child := filepath.Join(abs, e.Name())
			ci, err := os.Lstat(child)
			if err != nil {
				continue
			}
			if err := addToTar(tw, root, child, ci, total); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	*total += info.Size()
	if *total > MaxArchiveBytes {
		return fmt.Errorf("profile exceeds max size (%d bytes)", MaxArchiveBytes)
	}
	f, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tw.WriteHeader(&tar.Header{
		Name:     rel,
		Mode:     0o600,
		Size:     info.Size(),
		Typeflag: tar.TypeReg,
		ModTime:  info.ModTime(),
	}); err != nil {
		return err
	}
	_, err = io.Copy(tw, io.LimitReader(f, info.Size()))
	return err
}

// DecryptAndUnpack verifies and decrypts blob with dek and AAD
// "browser-profile:<id>", then extracts safely into profileDir (preventing
// path traversal, symlinks and oversized archives).
func DecryptAndUnpack(blob []byte, profileDir, profileID string, dek []byte) error {
	if len(dek) != dekLen {
		return ErrBadDEK
	}
	plain, err := openProfile(dek, profileID, blob)
	if err != nil {
		return err
	}
	defer vault.Zero(plain)

	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var written int64
	cleanRoot := filepath.Clean(profileDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		cleanRel := path.Clean("/" + hdr.Name)
		cleanRel = strings.TrimPrefix(cleanRel, "/")
		if cleanRel == "" || cleanRel == "." {
			continue
		}
		dst := filepath.Join(cleanRoot, filepath.FromSlash(cleanRel))
		if dst != cleanRoot && !strings.HasPrefix(dst, cleanRoot+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe archive path: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			written += hdr.Size
			if written > MaxArchiveBytes {
				return fmt.Errorf("profile archive too large")
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, hdr.Size)); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
	return EnsureRestorePrefs(profileDir)
}

func profileAAD(profileID string) []byte { return []byte("browser-profile:" + profileID) }

func sealProfile(key []byte, profileID string, plaintext []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, profileAAD(profileID)), nil
}

func openProfile(key []byte, profileID string, blob []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(blob) < ns+gcm.Overhead() {
		return nil, errors.New("profile ciphertext truncated")
	}
	return gcm.Open(nil, blob[:ns], blob[ns:], profileAAD(profileID))
}

// ProfileStore stores encrypted profile archives by opaque storageKey.
type ProfileStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, data []byte) error
	Delete(ctx context.Context, key string) error
}

// LocalStore stores encrypted profile blobs on disk (dev & tests).
type LocalStore struct {
	Dir string
}

func (s *LocalStore) pathFor(key string) (string, error) {
	clean := path.Clean("/" + key)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || strings.Contains(clean, "..") {
		return "", errors.New("invalid storage key")
	}
	return filepath.Join(s.Dir, filepath.FromSlash(clean)), nil
}

func (s *LocalStore) Get(_ context.Context, key string) ([]byte, error) {
	p, err := s.pathFor(key)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, ErrProfileNotFound
	}
	return b, err
}

func (s *LocalStore) Put(_ context.Context, key string, data []byte) error {
	p, err := s.pathFor(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (s *LocalStore) Delete(_ context.Context, key string) error {
	p, err := s.pathFor(key)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// S3Store stores encrypted profile blobs on any S3-compatible object storage
// bucket using AWS SigV4 (pure stdlib, no external SDK).
type S3Store struct {
	Endpoint  string // e.g. https://s3.example.com
	Region    string // e.g. us-east-1
	Bucket    string
	AccessKey string
	SecretKey string
	Client    *http.Client
}

func (s *S3Store) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (s *S3Store) objectURL(key string) (string, error) {
	base := strings.TrimRight(s.Endpoint, "/")
	if base == "" || s.Bucket == "" || key == "" {
		return "", errors.New("S3 store misconfigured")
	}
	clean := strings.TrimPrefix(path.Clean("/"+key), "/")
	return base + "/" + url.PathEscape(s.Bucket) + "/" + escapeS3Path(clean), nil
}

func (s *S3Store) Get(ctx context.Context, key string) ([]byte, error) {
	u, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	s.signV4(req, nil)
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrProfileNotFound
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("s3 get %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return io.ReadAll(io.LimitReader(resp.Body, MaxArchiveBytes+1024*1024))
}

func (s *S3Store) Put(ctx context.Context, key string, data []byte) error {
	u, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	md5sum := md5.Sum(data)
	req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(md5sum[:]))
	s.signV4(req, data)
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("s3 put %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	u, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	s.signV4(req, nil)
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("s3 delete %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
}

func (s *S3Store) signV4(req *http.Request, payload []byte) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	sum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(sum[:])

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if md5hdr := req.Header.Get("Content-MD5"); md5hdr != "" {
		headers["content-md5"] = md5hdr
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHdrs strings.Builder
	for _, k := range names {
		canonHdrs.WriteString(k + ":" + headers[k] + "\n")
	}
	signedHeaders := strings.Join(names, ";")
	canonReq := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonHdrs.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	ch := sha256.Sum256([]byte(canonReq))
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.Region)
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(ch[:])

	kDate := hmacSHA256([]byte("AWS4"+s.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.AccessKey, scope, signedHeaders, sig))
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func escapeS3Path(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
