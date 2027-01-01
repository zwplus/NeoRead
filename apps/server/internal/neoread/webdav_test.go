package neoread

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Windows can hold a just-closed SQLite WAL briefly. Retry only cleanup
// of this test's private store; never retry an assertion or a sync operation.
func davTestServer(t *testing.T) *Server {
	t.Helper()
	root := filepath.Join(testLibraryDir(t), "isolated-library")
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(store, "test-secret", "")
	t.Cleanup(func() {
		s.Close()
		if e := store.DB.Close(); e != nil {
			t.Error(e)
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			e := os.RemoveAll(root)
			if e == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Error(e)
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
	})
	return s
}

type davMock struct {
	sync.Mutex
	server      *httptest.Server
	dirs        map[string]bool
	files       map[string][]byte
	puts        int
	fail, after bool
}

func newDAVMock(t *testing.T) *davMock {
	m := &davMock{dirs: map[string]bool{}, files: map[string][]byte{}}
	m.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.Lock()
		defer m.Unlock()
		a, p, ok := r.BasicAuth()
		if !ok || a != "test@example.org" || p != "only-for-tests" {
			w.WriteHeader(401)
			return
		}
		path := r.URL.Path
		switch r.Method {
		case "MKCOL":
			if m.dirs[path] {
				w.WriteHeader(405)
				return
			}
			m.dirs[path] = true
			w.WriteHeader(201)
		case "PROPFIND":
			if !m.dirs[path] {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(207)
			fmt.Fprint(w, `<d:multistatus xmlns:d="DAV:">`)
			for dir := range m.dirs {
				fmt.Fprintf(w, "<d:response><d:href>%s</d:href></d:response>", dir)
			}
			fmt.Fprint(w, "</d:multistatus>")
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("unguarded write")
			}
			if m.files[path] != nil {
				w.WriteHeader(412)
				return
			}
			data, _ := io.ReadAll(r.Body)
			if bytes.Contains(data, []byte("only-for-tests")) || bytes.Contains(data, []byte("test@example.org")) || bytes.Contains(data, []byte("private-settings")) {
				t.Error("leaked secrets")
			}
			if strings.HasSuffix(path, ".json") && m.fail {
				if m.after {
					m.files[path] = data
				}
				w.WriteHeader(429)
				return
			}
			m.files[path] = data
			m.puts++
			w.WriteHeader(201)
		case "GET", "HEAD":
			data, ok := m.files[path]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			if r.Method == "GET" {
				w.Write(data)
			}
		default:
			t.Error("unexpected method", r.Method)
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}
func (m *davMock) client(t *testing.T) *davClient {
	d, e := newDAV(davConfig{Address: m.server.URL + "/dav/", Account: "test@example.org", Password: "only-for-tests", Directory: "NeoRead", Device: uuid.NewString()})
	if e != nil {
		t.Fatal(e)
	}
	d.http.Transport = m.server.Client().Transport
	return d
}
func davRun(s *Server, d *davClient) (davResult, error) {
	ctx := context.Background()
	var result davResult
	devices, e := d.devices(ctx)
	if e == nil {
		e = s.syncDAV(ctx, d, devices, &result)
	}
	return result, e
}
func davOK(t *testing.T, s *Server, d *davClient) davResult {
	t.Helper()
	r, e := davRun(s, d)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func davExec(t *testing.T, s *Server, q string, args ...any) {
	t.Helper()
	if _, err := s.Store.DB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func davString(t *testing.T, s *Server, q string) string {
	t.Helper()
	var v string
	if e := s.Store.DB.QueryRow(q).Scan(&v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestWebDAVRoundTrip(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	pdf := visualPagesPDF()
	r := uploadToFolder(t, a, "paper.pdf", pdf, "papers", "Work")
	if r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	var doc Document
	if err := json.Unmarshal(r.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if r = upload(t, a, "book.epub", bookEPUB(t)); r.Code != 201 {
		t.Fatal(r.Code, r.Body.String())
	}
	davExec(t, a, "INSERT INTO settings VALUES('private-settings','only-for-tests')")
	davExec(t, a, `UPDATE documents SET favorite=1,tags='["review"]',metadata='{"doi":"10.1/example"}',reading_status='reading',progress='{"type":"pdf","page":2}',percentage=0.5 WHERE id=?`, doc.ID)
	davExec(t, a, "INSERT INTO document_notes VALUES(?,?,?)", doc.ID, "first", now())
	annotation, _ := json.Marshal(Annotation{ID: "highlight", DocumentID: doc.ID, Kind: "highlight", Location: json.RawMessage(`{"type":"pdf","page":1}`), Quote: "sample"})
	davExec(t, a, "INSERT INTO annotations VALUES(?,?,?)", "highlight", doc.ID, string(annotation))
	content := []byte("attachment")
	hash := davDigest(content)
	if err := os.WriteFile(a.Store.davPath(hash, "blob"), content, 0600); err != nil {
		t.Fatal(err)
	}
	davExec(t, a, "INSERT INTO paper_attachments("+attachmentColumns+") VALUES('extra',?,'file','Data','data.txt','text/plain',?,'',?,?)", doc.ID, len(content), now(), hash)
	davExec(t, a, "INSERT INTO note_image_blobs VALUES(?,'png')", hash)
	davExec(t, a, "INSERT INTO note_image_pins VALUES(?,?)", doc.ID, hash)
	davOK(t, a, x)
	davOK(t, b, y)
	if count := davString(t, b, "SELECT count(*) FROM documents"); count != "2" {
		t.Fatal(count)
	}
	got, e := b.Store.Document(doc.ID)
	if e != nil || !got.Favorite || got.Percentage != 0.5 || got.ReadingStatus != "reading" || got.HighlightCount != 1 || got.AttachmentCount != 1 || len(got.Tags) != 1 || len(got.Folders) != 1 {
		t.Fatal(got, e)
	}
	if data, e := os.ReadFile(b.Store.File(doc)); e != nil || !bytes.Equal(data, pdf) {
		t.Fatal("original", e)
	}
	if data, e := os.ReadFile(b.Store.davPath(hash, "blob")); e != nil || !bytes.Equal(data, content) {
		t.Fatal("attachment", e)
	}
	if v := davString(t, b, "SELECT body FROM document_notes"); v != "first" {
		t.Fatal(v)
	}
	puts := m.puts
	if r := davOK(t, b, y); r.Sent != 0 || m.puts != puts {
		t.Fatalf("unexpected echo %+v", r)
	}
	davExec(t, b, "UPDATE document_notes SET body='second'")
	davOK(t, b, y)
	davOK(t, a, x)
	if m.puts != puts+1 || davString(t, a, "SELECT body FROM document_notes") != "second" {
		t.Fatal("non-incremental")
	}
	davExec(t, a, "UPDATE document_notes SET body='edit A'")
	davExec(t, b, "UPDATE document_notes SET body='edit B'")
	davOK(t, a, x)
	if r := davOK(t, b, y); r.Conflicts != 1 {
		t.Fatal(r)
	}
	if r := davOK(t, a, x); r.Conflicts != 1 {
		t.Fatal(r)
	}
	if davString(t, a, "SELECT body FROM document_notes") != davString(t, b, "SELECT body FROM document_notes") {
		t.Fatal("diverged")
	}
	for _, s := range []*Server{a, b} {
		str := davString(t, s, "SELECT local || remote FROM webdav_conflicts")
		if !strings.Contains(str, "edit A") || !strings.Contains(str, "edit B") {
			t.Fatal(str)
		}
	}
	davExec(t, a, "DELETE FROM annotations")
	davExec(t, a, "DELETE FROM paper_attachments")
	davExec(t, a, "UPDATE documents SET deleted_at=? WHERE id=?", now(), doc.ID)
	davOK(t, a, x)
	davOK(t, b, y)
	got, e = b.Store.Document(doc.ID)
	if e != nil || got.DeletedAt == "" || got.HighlightCount != 0 || got.AttachmentCount != 0 {
		t.Fatal(got, e)
	}
	davExec(t, b, "UPDATE documents SET deleted_at=''")
	davOK(t, b, y)
	davOK(t, a, x)
	if got, e = a.Store.Document(doc.ID); e != nil || got.DeletedAt != "" {
		t.Fatal(got, e)
	}
}
func TestWebDAVRecovery(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	if r := upload(t, a, "paper.pdf", visualPagesPDF()); r.Code != 201 {
		t.Fatal(r.Body.String())
	}
	m.fail = true
	m.after = true
	if _, err := davRun(a, x); err != davLimit {
		t.Fatal(err)
	}
	m.fail = false
	davExec(t, a, "UPDATE documents SET title='after failure'")
	davOK(t, a, x)
	var object string
	for k := range m.files {
		if strings.Contains(k, "/objects/") {
			object = k
		}
	}
	saved := m.files[object]
	m.files[object] = []byte("truncated")
	if _, err := davRun(b, y); err != davInvalid {
		t.Fatal(err)
	}
	if davString(t, b, "SELECT count(*) FROM documents") != "0" {
		t.Fatal("partial document")
	}
	m.files[object] = saved
	davOK(t, b, y)
	if davString(t, b, "SELECT title FROM documents") != "after failure" {
		t.Fatal("lost edit")
	}
	m.dirs = map[string]bool{}
	if _, err := davRun(b, y); err == nil {
		t.Fatal("missing history")
	}
}

// A timeout before the remote commit must be retried without losing the
// previous checkpoint. Also exercise a second independently imported PDF.
func TestWebDAVIndependentImportsAndRetry(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	for _, s := range []*Server{a, b} {
		if r := uploadToFolder(t, s, "same.pdf", visualPagesPDF(), "papers", "Work"); r.Code != 201 {
			t.Fatal(r.Body.String())
		}
		doc := davString(t, s, "SELECT id FROM documents")
		davExec(t, s, "INSERT INTO paper_attachments("+attachmentColumns+") VALUES(?,?,'link','Source','','',0,'https://example.org/paper',?,'')", id(), doc, now())
		if s == b {
			davExec(t, s, "UPDATE documents SET title='peer'")
		}
	}
	davOK(t, a, x)
	m.fail = true
	if _, e := davRun(b, y); e != davLimit {
		t.Fatal(e)
	}
	m.fail = false
	davOK(t, b, y)
	davOK(t, a, x)
	for _, s := range []*Server{a, b} {
		if davString(t, s, "SELECT count(*) FROM paper_attachments") != "1" {
			t.Fatal("duplicate attachment")
		}
	}
	if r := davOK(t, b, y); r.Sent != 0 {
		t.Fatal("unexpected duplicate", r)
	}
	davExec(t, b, "DELETE FROM paper_attachments")
	davOK(t, b, y)
	davOK(t, a, x)
	if davString(t, a, "SELECT count(*) FROM paper_attachments") != "0" {
		t.Fatal("not removed")
	}
	history, e := a.Store.davHistory(x.scope())
	if e != nil || len(history) == 0 {
		t.Fatal(history, e)
	}
}
func TestWebDAVConnectionAndTransientFailure(t *testing.T) {
	m := newDAVMock(t)
	d := m.client(t)
	if _, e := d.devices(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e := d.probe(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e := d.probe(t.Context()); e != nil {
		t.Fatal(e)
	}
	if len(m.files) != 1 {
		t.Fatal("unexpected test write")
	}
	d.cfg.Password = "wrong"
	if _, e := d.devices(t.Context()); e == nil || strings.Contains(e.Error(), "wrong") {
		t.Fatal(e)
	}
	d.cfg.Password = "only-for-tests"
	original := d.http.Transport
	tries := 0
	d.http.Transport = davTransport(func(r *http.Request) (*http.Response, error) {
		tries++
		if tries == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return original.RoundTrip(r)
	})
	if _, e := d.devices(t.Context()); e != nil || tries != 2 {
		t.Fatal(e, tries)
	}
}

type davTransport func(*http.Request) (*http.Response, error)

func (f davTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestWebDAVBatchBoundaries(t *testing.T) {
	values := map[string]string{}
	for i := range 50 {
		prefix := fmt.Sprintf("%032x/", i)
		for _, key := range []string{"file", "meta", "labels", "reading", "note"} {
			values[prefix+key] = "true"
		}
	}
	groups := davBatches(values)
	if len(groups) != 3 {
		t.Fatal(len(groups))
	}
	for _, group := range groups {
		for k := range group {
			if group[k[:33]+"file"] == "" || group[k[:33]+"note"] == "" {
				t.Fatal("split document")
			}
		}
	}
}

func TestWebDAVEditDuringDownload(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	if r := upload(t, a, "paper.pdf", visualPagesPDF()); r.Code != 201 {
		t.Fatal(r.Body.String())
	}
	davOK(t, a, x)
	davOK(t, b, y)
	davExec(t, a, "UPDATE documents SET title='remote'")
	davOK(t, a, x)
	original := y.http.Transport
	changed := false
	y.http.Transport = davTransport(func(r *http.Request) (*http.Response, error) {
		if !changed && r.Method == "GET" && strings.HasSuffix(r.URL.Path, ".json") {
			changed = true
			davExec(t, b, "UPDATE documents SET title='during download'")
		}
		return original.RoundTrip(r)
	})
	if _, e := davRun(b, y); e != davChanged {
		t.Fatal(e)
	}
	if davString(t, b, "SELECT title FROM documents") != "during download" {
		t.Fatal("lost local edit")
	}
	if r := davOK(t, b, y); r.Conflicts != 1 {
		t.Fatal(r)
	}
	davOK(t, a, x)
	if davString(t, a, "SELECT title FROM documents") != davString(t, b, "SELECT title FROM documents") {
		t.Fatal("failed to converge")
	}
	doc := davString(t, a, "SELECT id FROM documents")
	if status, reason := a.purgeDocument(t.Context(), doc); status != 204 {
		t.Fatal(status, reason)
	}
	davOK(t, a, x)
	davOK(t, b, y)
	if davString(t, b, "SELECT deleted_at FROM documents") == "" {
		t.Fatal("purge must only trash on peer")
	}
}
func TestWebDAVCredentials(t *testing.T) {
	s := davTestServer(t)
	for _, address := range []string{"http://host", "https://user:pass@host/", "https://host/?secret=1"} {
		cfg := davConfig{Address: address, Account: "private", Password: "only-for-tests", Directory: "NeoRead", Device: uuid.NewString()}
		data, _ := json.Marshal(cfg)
		r := request(t, s, "POST", "/api/webdav", bytes.NewReader(data))
		if r.Code != 200 || strings.Contains(r.Body.String(), "private") || strings.Contains(r.Body.String(), "only-for-tests") || !strings.Contains(r.Body.String(), "error") {
			t.Fatal(r.Code, r.Body.String())
		}
	}
}
