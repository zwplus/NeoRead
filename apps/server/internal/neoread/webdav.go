package neoread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Credentials live only for the current desktop request. Never format an HTTP
// error, response body, URL or credentials into logs or renderer messages.
type davConfig struct {
	Address, Account, Password, Directory, Device string
	Test, History, Results, Versions              bool
}
type davConflict struct {
	Record  string `json:"record"`
	Created string `json:"created"`
	Local   string `json:"local"`
	Remote  string `json:"remote"`
}
type davResult struct {
	History   []davConflict `json:"history,omitempty"`
	Sent      int           `json:"sent"`
	Received  int           `json:"received"`
	Conflicts int           `json:"conflicts"`
	Error     string        `json:"error,omitempty"`
}
type davError string

func (e davError) Error() string { return string(e) }

const (
	davInvalid davError = "同步数据无效或不完整，已停止。请检查远端目录和文件。"
	davChanged davError = "同步期间书库有变更，请稍后重试。"
	davOffline davError = "无法连接 WebDAV，请检查网络、服务器地址和证书后重试。"
	davLimit   davError = "WebDAV 请求过于频繁或空间不足，请稍后重试。"
	davChunk            = 32 << 20
	davMaxLog           = 64 << 20
)

type davClient struct {
	supplementMode bool
	libraryRecords map[string]davRevision
	outputMode     bool
	outputs        *davState
	outputObjects  bool
	outputStamps   map[string]string
	sameLayout     map[string]string
	cfg            davConfig
	base           *url.URL
	http           *http.Client
	next           time.Time
	calls          int
}

func newDAV(cfg davConfig) (*davClient, error) {
	u, err := url.Parse(cfg.Address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		cfg.Account == "" || strings.ContainsAny(cfg.Account, ":\r\n") || cfg.Password == "" ||
		cfg.Directory == "" || cfg.Directory == "." || cfg.Directory == ".." || strings.ContainsAny(cfg.Directory, "/\\?#\r\n") ||
		!davDevice(cfg.Device) {
		return nil, davError("请填写 HTTPS 地址、账号、应用密码和单层目录名。")
	}
	return &davClient{cfg: cfg, base: u.JoinPath(url.PathEscape(cfg.Directory)), http: &http.Client{
		Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func davDevice(s string) bool   { v, e := uuid.Parse(s); return e == nil && v.String() == s }
func davDigest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func (d *davClient) scope() string {
	base := d.libraryScope()
	if d.supplementMode {
		return base + "-supplements-v1"
	}
	if d.outputMode {
		return base + "-results-v1"
	}
	return base
}
func (d *davClient) libraryScope() string {
	return davDigest([]byte(d.base.String() + "\x00" + d.cfg.Account + "\x00" + d.cfg.Device))
}
func davWait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Only ever request locally constructed relative names. PROPFIND hrefs are
// untrusted: extract UUIDs but never follow server-provided URLs.
func (d *davClient) request(ctx context.Context, method, name string, body []byte, limit int64) ([]byte, int, error) {
	u := d.base.JoinPath(name)
	if method == "MKCOL" || method == "PROPFIND" {
		u.Path = strings.TrimRight(u.Path, "/") + "/"
		u.RawPath = ""
	}
	for attempt := 0; attempt < 3; attempt++ {
		if d.base.Hostname() == "dav.jianguoyun.com" {
			d.calls++
			if d.calls > 12 {
				if err := davWait(ctx, time.Until(d.next)); err != nil {
					return nil, 0, err
				}
				d.next = time.Now().Add(3500 * time.Millisecond)
			}
		}
		if attempt > 0 {
			if err := davWait(ctx, time.Duration(attempt)*time.Second); err != nil {
				return nil, 0, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
		if err != nil {
			return nil, 0, davOffline
		}
		req.SetBasicAuth(d.cfg.Account, d.cfg.Password)
		if method == "PROPFIND" {
			req.Header.Set("Depth", "1")
			req.Header.Set("Content-Type", "application/xml; charset=utf-8")
		}
		if method == "PUT" {
			req.Header.Set("If-None-Match", "*")
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		resp, err := d.http.Do(req)
		if err != nil {
			continue
		}
		code := resp.StatusCode
		if method == "HEAD" && code == 200 && limit > 0 && resp.ContentLength >= 0 && resp.ContentLength != limit {
			resp.Body.Close()
			return nil, code, davInvalid
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if code == 429 || code == 507 {
			return nil, code, davLimit
		}
		if code == 401 || code == 403 {
			return nil, code, davError("WebDAV 拒绝访问，请检查账号、应用密码及目录权限。")
		}
		if code == 408 || code >= 500 || readErr != nil {
			continue
		}
		if code == 404 || code == 412 || method == "MKCOL" && code == 405 {
			return nil, code, nil
		}
		if code < 200 || code >= 300 {
			return nil, code, davError(fmt.Sprintf("WebDAV 返回 HTTP %d，请检查目录和服务器配置。", code))
		}
		if int64(len(b)) > limit {
			return nil, code, davInvalid
		}
		return b, code, nil
	}
	return nil, 0, davOffline
}
func (d *davClient) mkdir(ctx context.Context, name string) error {
	_, code, err := d.request(ctx, "MKCOL", name, nil, 1<<20)
	if err != nil {
		return err
	}
	if code != 201 && code != 405 && code != 200 && code != 204 {
		return davError("无法创建同步目录，请确认 WebDAV 根地址已存在并可写。")
	}
	return nil
}
func (d *davClient) devices(ctx context.Context) ([]string, error) {
	data, code, err := d.request(ctx, "PROPFIND", "", []byte(`<propfind xmlns="DAV:"><prop><resourcetype/></prop></propfind>`), 2<<20)
	if err != nil {
		return nil, err
	}
	if code == 404 {
		if err = d.mkdir(ctx, ""); err != nil {
			return nil, err
		}
		data, code, err = d.request(ctx, "PROPFIND", "", nil, 2<<20)
		if err != nil {
			return nil, err
		}
	}
	var listing struct {
		Items []struct {
			Href string `xml:"href"`
		} `xml:"response"`
	}
	if code != 207 || xml.Unmarshal(data, &listing) != nil || len(listing.Items) == 0 || len(listing.Items) >= 750 {
		return nil, davError("无法完整列出 WebDAV 目录，请使用独立空目录或已有的 NeoRead 同步目录。")
	}
	var devices []string
	for _, item := range listing.Items {
		u, e := url.Parse(item.Href)
		if e != nil {
			return nil, davInvalid
		}
		id := path.Base(u.Path)
		if davDevice(id) {
			devices = append(devices, id)
		}
	}
	sort.Strings(devices)
	return devices, nil
}

// Probe with one fixed, non-private marker, never a real library item.
func (d *davClient) probe(ctx context.Context) error {
	const name = "neoread-webdav-v1.check"
	marker := []byte("NeoRead WebDAV v1")
	data, status, e := d.request(ctx, "GET", name, nil, 128)
	if e != nil {
		return e
	}
	if status == 404 {
		if e = d.put(ctx, name, marker); e != nil {
			return e
		}
		data, status, e = d.request(ctx, "GET", name, nil, 128)
		if e != nil {
			return e
		}
	}
	if status != 200 || !bytes.Equal(data, marker) {
		return davInvalid
	}
	return nil
}
func (d *davClient) put(ctx context.Context, name string, b []byte) error {
	_, code, err := d.request(ctx, "PUT", name, b, 1<<20)
	if err != nil {
		return err
	}
	if code == 412 {
		existing, status, e := d.request(ctx, "GET", name, nil, int64(len(b)))
		if e != nil {
			return e
		}
		if status != 200 || !bytes.Equal(existing, b) {
			return davInvalid
		}
	} else if code != 200 && code != 201 && code != 204 {
		return davInvalid
	}
	return nil
}

// Immutable content-addressed chunks. A failed transfer resumes at the
// first absent chunk; the change log is always published last.
func (d *davClient) upload(ctx context.Context, filename string, expected string) (davBlob, error) {
	f, err := os.Open(filename)
	if err != nil {
		return davBlob{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > maxImportBytes {
		return davBlob{}, davInvalid
	}
	h := sha256.New()
	b := davBlob{Size: info.Size()}
	buf := make([]byte, min(int64(davChunk), b.Size))
	for remaining := b.Size; remaining > 0; {
		part := buf[:min(remaining, int64(len(buf)))]
		if _, err = io.ReadFull(f, part); err != nil {
			return b, err
		}
		h.Write(part)
		hash := davDigest(part)
		b.Parts = append(b.Parts, hash)
		name := "objects/" + hash
		_, status, e := d.request(ctx, "HEAD", name, nil, int64(len(part)))
		if e != nil {
			return b, e
		}
		if status == 404 {
			if e = d.put(ctx, name, part); e != nil {
				return b, e
			}
		} else if status != 200 {
			return b, davInvalid
		}
		remaining -= int64(len(part))
	}
	b.Hash = hex.EncodeToString(h.Sum(nil))
	if !strings.HasPrefix(b.Hash, expected) {
		return b, davInvalid
	}
	return b, nil
}

type davBlob struct {
	Hash  string
	Size  int64
	Parts []string
}

func (d *davClient) download(ctx context.Context, b davBlob, filename string) error {
	if !validAttachmentBlobHash(b.Hash) || b.Size < 1 || b.Size > maxImportBytes || int64(len(b.Parts)) != (b.Size+davChunk-1)/davChunk {
		return davInvalid
	}
	f, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	left := b.Size
	for _, hash := range b.Parts {
		if !validAttachmentBlobHash(hash) {
			return davInvalid
		}
		n := min(left, int64(davChunk))
		data, status, e := d.request(ctx, "GET", "objects/"+hash, nil, n)
		if e != nil {
			return e
		}
		if status != 200 || int64(len(data)) != n || davDigest(data) != hash {
			return davInvalid
		}
		if _, e = f.Write(data); e != nil {
			return e
		}
		h.Write(data)
		left -= n
	}
	if hex.EncodeToString(h.Sum(nil)) != b.Hash {
		return davInvalid
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

var davID = regexp.MustCompile("^[a-f0-9]{32}$")

func (s *Server) webDAV(w http.ResponseWriter, r *http.Request) {
	var cfg davConfig
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&cfg) != nil {
		fail(w, 400, "无效的同步设置")
		return
	}
	if !s.davMu.TryLock() {
		fail(w, 409, "已有同步任务")
		return
	}
	defer s.davMu.Unlock()
	d, err := newDAV(cfg)
	var result davResult
	if err == nil && cfg.Versions {
		result.History, err = s.Store.davVersions(d.libraryScope())
	} else if err == nil && cfg.History {
		result.History, err = s.Store.davHistory(d.scope())
	} else if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Hour)
		defer cancel()
		var devices []string
		devices, err = d.devices(ctx)
		if err == nil && cfg.Test {
			err = d.probe(ctx)
		}
		if err == nil && !cfg.Test {
			err = s.syncDAV(ctx, d, devices, &result)
		}
	}
	if err != nil {
		var safe davError
		result.Error = "同步未完成，请检查本机空间和书库，稍后重试。"
		if errors.As(err, &safe) {
			result.Error = string(safe)
		}
		category := "storage"
		if safe != "" {
			category = "protocol"
		}
		switch safe {
		case davOffline:
			category = "offline"
		case davLimit:
			category = "quota"
		case davInvalid:
			category = "integrity"
		case davChanged:
			category = "local_edit"
		}
		s.diagnosticEvent(slog.LevelWarn, "webdav.failed", "requestId", requestID(r.Context()), "errorCode", category, "sent", result.Sent, "received", result.Received)
	} else {
		s.diagnosticEvent(slog.LevelInfo, "webdav.completed", "requestId", requestID(r.Context()), "sent", result.Sent, "received", result.Received, "conflicts", result.Conflicts)
	}
	respond(w, 200, result)
}
