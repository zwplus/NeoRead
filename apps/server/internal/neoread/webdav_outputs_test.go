package neoread

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func resultWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
}
func outputPDF(t *testing.T, s *Server, id, text string) layoutManifest {
	t.Helper()
	bounds := pdfPageBounds{X: .1, Y: .1, Width: .2, Height: .3}
	m := layoutManifest{Pages: 2, ScanDetectionVersion: 3, Blocks: []PDFBlock{
		{ID: "p1-b1", Label: "text", Page: 1, Text: text, Bounds: bounds, OCR: true, OCRLines: []pdfOCRLine{{Text: text, Bounds: bounds}}},
		{ID: "p1-b2", Label: "image", Page: 1, Bounds: bounds, Image: "assets/p1-b2.png"},
		{ID: "p2-b1", Label: "text", Page: 2, Text: "Unfinished", Bounds: bounds},
	}}
	raw, _ := json.Marshal(m)
	dir := s.analysisDir(id)
	resultWrite(t, filepath.Join(dir, "manifest.json"), raw)
	resultWrite(t, filepath.Join(dir, "paper.md"), []byte(text))
	var buf bytes.Buffer
	if e := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 2))); e != nil {
		t.Fatal(e)
	}
	resultWrite(t, filepath.Join(dir, "assets", "p1-b2.png"), buf.Bytes())
	resultWrite(t, filepath.Join(dir, "private-debug.txt"), []byte("private-settings"))
	return m
}
func outputDoc(t *testing.T, s *Server) string {
	t.Helper()
	r := uploadToFolder(t, s, "paper.pdf", visualPagesPDF(), "papers", "Work")
	if r.Code != 201 {
		t.Fatal(r.Body.String())
	}
	var doc Document
	if e := json.Unmarshal(r.Body.Bytes(), &doc); e != nil {
		t.Fatal(e)
	}
	return doc.ID
}
func outputTranslation(t *testing.T, s *Server, id string, row TranslationBlock, target string) {
	t.Helper()
	row.Status = "complete"
	row.Sentences = []TranslationSentence{{Source: "source", Target: target}}
	row.AttemptID = "private-settings"
	if e := s.saveTranslation(id, row); e != nil {
		t.Fatal(e)
	}
}
func readResult(t *testing.T, s *Server, path string) []byte {
	t.Helper()
	r := request(t, s, "GET", path, nil)
	if r.Code != 200 {
		t.Fatalf("%s %d %s", path, r.Code, r.Body.String())
	}
	return r.Body.Bytes()
}
func checkResult(t *testing.T, s *Server, id, expected string) {
	t.Helper()
	b := readResult(t, s, "/api/documents/"+id+"/translations")
	if !bytes.Contains(b, []byte(expected)) {
		t.Fatalf("missing %s in %.450s", expected, b)
	}
}
func TestWebDAVOutputsOffline(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "Recognized")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "已识别")
	failed := newTranslation(layout.Blocks[2])
	failed.Status = "failed"
	failed.Error = "private-settings"
	if e := a.saveTranslation(id, failed); e != nil {
		t.Fatal(e)
	}
	r := upload(t, a, "book.epub", bookEPUB(t))
	if r.Code != 201 {
		t.Fatal(r.Body.String())
	}
	var book Document
	if e := json.Unmarshal(r.Body.Bytes(), &book); e != nil {
		t.Fatal(e)
	}
	epub, e := a.readEPUBBlocks(book.ID)
	if e != nil {
		t.Fatal(e)
	}
	item := epub.translationItems()[0]
	outputTranslation(t, a, book.ID, item, "电子书译文")
	davOK(t, a, x)
	davOK(t, b, y)
	puts := m.puts
	if res := davOK(t, b, y); res.Sent != 0 || m.puts != puts {
		t.Fatalf("echo %#v", res)
	}
	if res := davOK(t, a, x); res.Sent != 0 || m.puts != puts {
		t.Fatalf("duplicate %#v", res)
	}
	checkResult(t, b, id, "已识别")
	checkResult(t, b, book.ID, "电子书译文")
	if !bytes.Contains(readResult(t, b, "/api/documents/"+id+"/blocks"), []byte("ocrLines")) {
		t.Fatal("OCR")
	}
	if _, e = os.Stat(filepath.Join(b.analysisDir(id), "private-debug.txt")); !os.IsNotExist(e) {
		t.Fatal("debug file")
	}
	if davString(t, b, "SELECT count(*) FROM translations WHERE status!='complete'") != "0" {
		t.Fatal("failed rows")
	}
	state, e := b.Store.processing(id)
	if e != nil || state.Status != "paused" || state.TranslationsDone != 1 || state.PagesDone != 2 {
		t.Fatal(state, e)
	}
	outputTranslation(t, b, id, newTranslation(layout.Blocks[2]), "第二页")
	davOK(t, b, y)
	davOK(t, a, x)
	if m.puts != puts+1 {
		t.Fatalf("incremental puts %d", m.puts-puts)
	}
	checkResult(t, a, id, "第二页")
	m.server.Close()
	checkResult(t, b, book.ID, "电子书译文")
	manifest, e := b.readerManifest(book.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"/pub/test-secret/" + id + "/assets/p1-b2.png", "/pub/test-secret/" + book.ID + "/positions.json", "/api/documents/" + book.ID + "/epub-blocks", "/api/documents/" + book.ID + "/epub-chapter?href=" + url.QueryEscape(manifest.ReadingOrder[0].Href)} {
		if left, right := readResult(t, a, p), readResult(t, b, p); !bytes.Equal(left, right) {
			t.Fatalf("resource mismatch %s", p)
		}
	}
	for _, file := range []string{"manifest.json", "paper.md", "assets/p1-b2.png"} {
		aa, e := os.ReadFile(filepath.Join(a.analysisDir(id), file))
		if e != nil {
			t.Fatal(e)
		}
		bb, e := os.ReadFile(filepath.Join(b.analysisDir(id), file))
		if e != nil || !bytes.Equal(aa, bb) {
			t.Fatal(file, e)
		}
	}
}
func TestWebDAVOutputsOptInReparseAndConflict(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "old")
	item := newTranslation(layout.Blocks[0])
	outputTranslation(t, a, id, item, "original")
	davOK(t, a, x)
	davOK(t, b, y)
	for path := range m.files {
		if strings.Contains(path, "results-v1") {
			t.Fatal("not opted in")
		}
	}
	x.cfg.Results = true
	davOK(t, a, x)
	davOK(t, b, y)
	if _, e := b.readLayout(id); e == nil {
		t.Fatal("legacy read outputs")
	}
	y.cfg.Results = true
	davOK(t, b, y)
	checkResult(t, b, id, "original")
	outputTranslation(t, a, id, item, "writtenA")
	outputTranslation(t, b, id, item, "writtenB")
	davOK(t, a, x)
	if r := davOK(t, b, y); r.Conflicts != 1 {
		t.Fatal(r)
	}
	davOK(t, a, x)
	for _, s := range []*Server{a, b} {
		conflict := davString(t, s, "SELECT local||remote FROM webdav_conflicts WHERE record LIKE '%/row/%'")
		if !strings.Contains(conflict, "writtenA") || !strings.Contains(conflict, "writtenB") {
			t.Fatal(conflict)
		}
	}
	// Attempt IDs are private to the machine that invoked the model.
	for _, s := range []*Server{a, b} {
		got := davString(t, s, "SELECT json_extract(body,'$.sentences[0].target') FROM translations WHERE status='complete'")
		if got != "writtenA" && got != "writtenB" {
			t.Fatal(got)
		}
		checkResult(t, a, id, got)
		checkResult(t, b, id, got)
	}
	davExec(t, b, `UPDATE documents SET percentage=.75,progress='{"type":"pdf","page":2}'`)
	layout = outputPDF(t, a, id, "reparsed")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "new-version")
	davOK(t, a, x)
	davOK(t, b, y)
	checkResult(t, b, id, "new-version")
	doc, e := b.Store.Document(id)
	if e != nil || doc.Percentage != .75 {
		t.Fatal("progress", e)
	}
	if m2, e := b.readLayout(id); e != nil || m2.Blocks[0].Text != "reparsed" {
		t.Fatal("stale layout")
	}
	davExec(t, a, "DELETE FROM translations")
	davOK(t, a, x)
	davOK(t, b, y)
	if bytes.Contains(readResult(t, b, "/api/documents/"+id+"/translations"), []byte("new-version")) {
		t.Fatal("deleted row restored")
	}
}
func TestWebDAVOutputLanguagesAndHistory(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "language sample")
	row := newTranslation(layout.Blocks[0])
	outputTranslation(t, a, id, row, "中文一")
	davOK(t, a, x)
	row.TargetLanguage = "en"
	outputTranslation(t, a, id, row, "English version")
	davOK(t, a, x)
	row.TargetLanguage = "zh-CN"
	outputTranslation(t, a, id, row, "中文二")
	davOK(t, a, x)
	davOK(t, b, y)
	checkResult(t, b, id, "中文二")
	versions, e := b.Store.davVersions(y.libraryScope())
	if e != nil {
		t.Fatal(e)
	}
	if len(versions) != 3 {
		t.Fatal(versions)
	}
	raw, _ := json.Marshal(versions)
	for _, v := range []string{"中文一", "English version", "中文二", "zh-cn", " · en · "} {
		if !bytes.Contains(raw, []byte(v)) {
			t.Fatal(string(raw))
		}
	}
	m.server.Close()
	versions, e = b.Store.davVersions(y.libraryScope())
	if e != nil || len(versions) != 3 {
		t.Fatal(versions, e)
	}
}
func TestWebDAVOutputConcurrentWorkAndTampering(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "reader")
	row := newTranslation(layout.Blocks[0])
	outputTranslation(t, a, id, row, "before")
	davOK(t, a, x)
	davOK(t, b, y)
	outputTranslation(t, a, id, row, "remote-edit")
	davOK(t, a, x)
	key := "/dav/NeoRead/" + x.cfg.Device + "/results-v1-000000000002.json"
	original := m.files[key]
	m.files[key] = bytes.ReplaceAll(original, []byte("remote-edit"), []byte("tampering"))
	if _, e := davRun(b, y); e != davInvalid {
		t.Fatal(e)
	}
	checkResult(t, b, id, "before")
	m.files[key] = original
	transport := y.http.Transport
	changed := false
	y.http.Transport = davTransport(func(req *http.Request) (*http.Response, error) {
		if !changed && req.URL.Path == key {
			changed = true
			outputTranslation(t, b, id, row, "local-during-download")
		}
		return transport.RoundTrip(req)
	})
	if _, e := davRun(b, y); e != davChanged {
		t.Fatal(e)
	}
	checkResult(t, b, id, "local-during-download")
	davOK(t, b, y)
	davOK(t, a, x)
	checkResult(t, a, id, "local-during-download")
}
func TestWebDAVOutputPartialBookAndRepair(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	davExec(t, a, "UPDATE documents SET library='books',category='book'")
	layout := outputPDF(t, a, id, "page one")
	layout.ParsedPages = []int{1}
	layout.Blocks = layout.Blocks[:2]
	raw, _ := json.Marshal(layout)
	resultWrite(t, filepath.Join(a.analysisDir(id), "manifest.json"), raw)
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "first page")
	davOK(t, a, x)
	davOK(t, b, y)
	checkResult(t, b, id, "first page")
	if value := davString(t, b, "SELECT pages_done || '/' || pages_total || '/' || status FROM book_layout_jobs"); value != "1/2/queued" {
		t.Fatal(value)
	}
	if e := os.Remove(filepath.Join(b.analysisDir(id), "assets", "p1-b2.png")); e != nil {
		t.Fatal(e)
	}
	davOK(t, b, y)
	if _, e := os.Stat(filepath.Join(b.analysisDir(id), "assets", "p1-b2.png")); e != nil {
		t.Fatal(e)
	}
	layout = outputPDF(t, a, id, "page one")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[2]), "page two")
	davOK(t, a, x)
	davOK(t, b, y)
	checkResult(t, b, id, "first page")
	checkResult(t, b, id, "page two")
	if value := davString(t, b, "SELECT pages_done || '/' || pages_total || '/' || status FROM book_layout_jobs"); value != "2/2/complete" {
		t.Fatal(value)
	}
}
func TestWebDAVOutputRejectsWrongOriginal(t *testing.T) {
	m := newDAVMock(t)
	s := davTestServer(t)
	d := m.client(t)
	d.cfg.Results = true
	id := outputDoc(t, s)
	layout := outputPDF(t, s, id, "do not publish")
	data, _ := json.Marshal(layout)
	raw := append([]byte(`{"inputSHA256":"other",`), data[1:]...)
	resultWrite(t, filepath.Join(s.analysisDir(id), "manifest.json"), raw)
	if _, e := davRun(s, d); e != davInvalid || m.puts != 0 {
		t.Fatal(e, m.puts)
	}
}

func TestWebDAVOutputLegacyPeerAndIndependentEdits(t *testing.T) {
	m := newDAVMock(t)
	a, b, legacy := davTestServer(t), davTestServer(t), davTestServer(t)
	x, y, z := m.client(t), m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "parallel")
	one, two := newTranslation(layout.Blocks[0]), newTranslation(layout.Blocks[2])
	outputTranslation(t, a, id, one, "one")
	davOK(t, a, x)
	davOK(t, legacy, z)
	davExec(t, legacy, "UPDATE documents SET title='legacy edit'")
	davOK(t, legacy, z)
	for k := range m.files {
		if strings.Contains(k, z.cfg.Device+"/results-") {
			t.Fatal(k)
		}
	}
	davOK(t, b, y)
	checkResult(t, b, id, "one")
	if davString(t, b, "SELECT title FROM documents") != "legacy edit" {
		t.Fatal("v1 metadata")
	}
	outputTranslation(t, a, id, one, "edited")
	outputTranslation(t, b, id, two, "separate")
	davOK(t, a, x)
	davOK(t, b, y)
	davOK(t, a, x)
	for _, s := range []*Server{a, b} {
		checkResult(t, s, id, "edited")
		checkResult(t, s, id, "separate")
	}
	before := m.puts
	davOK(t, b, y)
	if m.puts != before {
		t.Fatal("unexpected results echo")
	}
}
func TestWebDAVOutputInvalidRowAndPath(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "bound")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "intact")
	davOK(t, a, x)
	key := "/dav/NeoRead/" + x.cfg.Device + "/results-v1-000000000001.json"
	original := m.files[key]
	var delta davDelta
	if e := json.Unmarshal(original, &delta); e != nil {
		t.Fatal(e)
	}
	for k, v := range delta.Changes {
		if strings.Contains(k, "/row/") {
			var row TranslationBlock
			if e := json.Unmarshal([]byte(v), &row); e != nil {
				t.Fatal(e)
			}
			row.SourceHash = davDigest([]byte("wrong"))
			bad, _ := json.Marshal(row)
			delta.Changes[k] = string(bad)
		}
	}
	delta.ResultDigest = ""
	delta.ResultDigest = resultDigest(&delta)
	m.files[key], _ = json.Marshal(delta)
	if _, e := davRun(b, y); e != davInvalid {
		t.Fatal(e)
	}
	m.files[key] = original
	davOK(t, b, y)
	checkResult(t, b, id, "intact")
	layout.Blocks[1].Image = "../private-debug.txt"
	raw, _ := json.Marshal(layout)
	resultWrite(t, filepath.Join(a.analysisDir(id), "manifest.json"), raw)
	before := m.puts
	if _, e := davRun(a, x); e == nil || before != m.puts {
		t.Fatal("unsafe path")
	}
}
func TestWebDAVOutputCorruptionAndResume(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	x.cfg.Results = true
	y.cfg.Results = true
	id := outputDoc(t, a)
	layout := outputPDF(t, a, id, "old")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "before")
	davOK(t, a, x)
	davOK(t, b, y)
	layout = outputPDF(t, a, id, "changed")
	outputTranslation(t, a, id, newTranslation(layout.Blocks[0]), "after")
	m.fail = true
	m.after = true
	if _, e := davRun(a, x); e != davLimit {
		t.Fatal(e)
	}
	m.fail = false
	davOK(t, a, x)
	raw, _ := json.Marshal(layout)
	name := "/dav/NeoRead/objects/" + davDigest(raw)
	data := m.files[name]
	if len(data) == 0 {
		t.Fatal("missing manifest object")
	}
	m.files[name] = []byte("broken")
	if _, e := davRun(b, y); e == nil {
		t.Fatal("corruption not detected")
	}
	checkResult(t, b, id, "before")
	m.files[name] = data
	davOK(t, b, y)
	checkResult(t, b, id, "after")
}
