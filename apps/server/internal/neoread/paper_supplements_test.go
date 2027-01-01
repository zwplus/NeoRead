package neoread

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func editGroup(t *testing.T, s *Server, code int, parent string, child ...string) {
	t.Helper()
	w := request(t, s, "PUT", "/api/documents/"+parent+"/supplements", strings.NewReader(jsonText(map[string]any{"children": child})))
	if w.Code != code {
		t.Fatalf("link %d: %s", w.Code, w.Body)
	}
}
func unlinkPDF(t *testing.T, s *Server, parent, child string) {
	t.Helper()
	w := request(t, s, "DELETE", "/api/documents/"+parent+"/supplements/"+child, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
}
func checkParent(t *testing.T, s *Server, id, parent string) {
	t.Helper()
	d, err := s.Store.Document(id)
	if err != nil || d.SupplementOf != parent {
		t.Fatalf("%s parent %q, want %q: %v", id, d.SupplementOf, parent, err)
	}
}
func TestSupplementLifecycle(t *testing.T) {
	root := testLibraryDir(t)
	open := func() *Server {
		store, e := OpenStore(root)
		if e != nil {
			t.Fatal(e)
		}
		return NewServer(store, "test-secret", "")
	}
	s := open()
	closeStore := func() {
		s.Close()
		if err := s.Store.DB.Close(); err != nil {
			t.Fatal(err)
		}
	}
	defer closeStore()
	ids := uploadPapers(t, s, 4)
	p, a, b, c := ids[0], ids[1], ids[2], ids[3]
	for i, id := range ids {
		text := fmt.Sprintf("evidence sample %d", i)
		page := i + 1
		block := PDFBlock{ID: fmt.Sprintf("p%d-b1", page), Page: page, Label: "text", Text: text}
		block.Bounds = pdfPageBounds{X: .1, Y: .2, Width: .7, Height: .1}
		dir := s.analysisDir(id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(jsonText(layoutManifest{Pages: page, Blocks: []PDFBlock{block}})), 0600); err != nil {
			t.Fatal(err)
		}
		if e := s.saveTranslation(id, TranslationBlock{BlockID: block.ID, SourceHash: translationHash(text), Status: "complete", Sentences: []TranslationSentence{{Source: text, Target: "译文" + id}}}); e != nil {
			t.Fatal(e)
		}
		davExec(t, s, "UPDATE documents SET progress=?,percentage=? WHERE id=?", fmt.Sprintf(`{"type":"pdf","page":%d}`, page), float64(page)/10, id)
		davExec(t, s, "INSERT INTO document_notes VALUES(?,?,?)", id, "note"+id, now())
		davExec(t, s, "INSERT INTO annotations VALUES(?,?,?)", "a"+id, id, jsonText(Annotation{ID: "a" + id, DocumentID: id, Kind: "highlight", Quote: text, Location: json.RawMessage(fmt.Sprintf(`{"type":"pdf","page":%d}`, page))}))
		session, e := s.Store.ensureDefaultChatSession(id, "api")
		if e != nil {
			t.Fatal(e)
		}
		if e = s.Store.saveMessage(Message{SessionID: session, DocumentID: id, Role: "user", Content: "chat" + id}); e != nil {
			t.Fatal(e)
		}
	}
	davExec(t, s, "INSERT INTO paper_attachments("+attachmentColumns+") VALUES('extra',?,'link','Project','','',0,'https://example.org',?,'')", p, now())
	snapshot := func() string {
		var data []string
		for i, id := range ids {
			d, e := s.Store.Document(id)
			if e != nil {
				t.Fatal(e)
			}
			d.SupplementOf = ""
			pdf, e := os.ReadFile(s.Store.File(d))
			if e != nil || !bytes.Equal(pdf, testPDF(i+1)) {
				t.Fatal("original", e)
			}
			layout, e := s.readLayout(id)
			if e != nil || len(layout.Blocks) != 1 {
				t.Fatal(e)
			}
			var tr, annotation, note, chat string
			e = s.Store.DB.QueryRow(`SELECT t.body,a.body,n.body,m.body FROM translations t JOIN annotations a USING(document_id) JOIN document_notes n USING(document_id) JOIN messages m USING(document_id) WHERE t.document_id=?`, id).Scan(&tr, &annotation, &note, &chat)
			if e != nil || !strings.Contains(tr, "译文"+id) || !strings.Contains(chat, "chat"+id) || note != "note"+id || d.HighlightCount != 1 {
				t.Fatal(id, e)
			}
			data = append(data, jsonText(d), jsonText(layout), tr, annotation, note, chat)
		}
		return jsonText(data)
	}
	before := snapshot()
	// Reopen a pre-feature library with its own existing content.
	davExec(t, s, "DROP TABLE paper_supplements")
	closeStore()
	s = open()
	editGroup(t, s, 409, p, a, a)
	editGroup(t, s, 409, p, a, p)
	checkParent(t, s, a, "")
	editGroup(t, s, 200, p, a, b)
	editGroup(t, s, 200, p, a)
	editGroup(t, s, 409, a, p)
	editGroup(t, s, 409, c, a)
	editGroup(t, s, 409, c, p)
	editGroup(t, s, 409, a, c)
	checkParent(t, s, c, "")
	closeStore()
	s = open()
	checkParent(t, s, a, p)
	checkParent(t, s, b, p)
	if before != snapshot() {
		t.Fatal("document data changed on link or restart")
	}
	for _, focus := range ids[:3] {
		doc, _, e := s.validateTurnScope(focus, nil, slices.Clone(ids[:3]))
		if e != nil || !s.Store.samePaperGroup(doc, ids[:3]) || s.Store.samePaperGroup(doc, ids) {
			t.Fatal("group boundary", e)
		}
		chat := &chatInput{server: s, SessionID: "session", DocumentID: focus, DocumentIDs: ids[:3]}
		var prompt strings.Builder
		chat.writeTurnScope(&prompt, chatTools{library: true})
		if !strings.Contains(prompt.String(), "正文 PDF") || strings.Contains(prompt.String(), c) {
			t.Fatal(prompt.String())
		}
		raw := callScopedLibraryTool(t, chat, "library_search", `{"query":"evidence"}`)
		result := decodeBody[struct{ Resources []LibraryResource }](t, raw)
		if len(result.Resources) != 3 {
			t.Fatal(string(raw))
		}
		seen := map[string]bool{}
		for _, ref := range result.Resources {
			if ref.Page < 1 || ref.Page > 3 || ids[ref.Page-1] != ref.DocumentID || seen[ref.DocumentID] || ref.ID == "" || ref.Title == "" {
				t.Fatal(ref)
			}
			seen[ref.DocumentID] = true
			w := request(t, s, "POST", "/api/documents/"+ref.DocumentID+"/library-passage", strings.NewReader(jsonText(map[string]any{"blockId": ref.BlockID, "page": ref.Page, "contentHash": ref.ContentHash})))
			loc := decodeBody[struct {
				Page  int
				Rects []pdfPageBounds
			}](t, w.Body.Bytes())
			if w.Code != 200 || loc.Page != ref.Page || len(loc.Rects) != 1 {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
	unlinkPDF(t, s, c, a)
	checkParent(t, s, a, p)
	unlinkPDF(t, s, p, a)
	main, _ := s.Store.Document(p)
	if s.Store.samePaperGroup(main, ids[:3]) {
		t.Fatal("stale scope after detach")
	}
	checkParent(t, s, a, "")
	checkParent(t, s, b, p)
	closeStore()
	s = open()
	checkParent(t, s, a, "")
	if before != snapshot() {
		t.Fatal("document data changed on detach or restart")
	}
	for _, id := range []string{p, b} {
		for _, action := range []string{"trash", "restore"} {
			w := request(t, s, "POST", "/api/documents/"+id+"/"+action, nil)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			if action == "trash" {
				checkParent(t, s, b, "")
			} else {
				checkParent(t, s, b, p)
			}
		}
	}
	davExec(t, s, "DELETE FROM documents WHERE id=?", p)
	checkParent(t, s, b, "")
}
func TestSupplementDAV(t *testing.T) {
	m := newDAVMock(t)
	a, b := davTestServer(t), davTestServer(t)
	x, y := m.client(t), m.client(t)
	ids := uploadPapers(t, a, 4)
	p, q, r, c := ids[0], ids[1], ids[2], ids[3]
	editGroup(t, a, 200, p, q, r)
	davOK(t, a, x)
	davOK(t, b, y)
	checkParent(t, b, q, p)
	checkParent(t, b, r, p)
	if res := davOK(t, b, y); res.Sent != 0 {
		t.Fatal("echo", res)
	}
	unlinkPDF(t, b, p, q)
	if res := davOK(t, b, y); res.Sent != 1 {
		t.Fatal(res)
	}
	davOK(t, a, x)
	checkParent(t, a, q, "")
	checkParent(t, a, r, p)
	editGroup(t, a, 200, p, c)
	editGroup(t, b, 200, q, c)
	davOK(t, a, x)
	res := davOK(t, b, y)
	davOK(t, a, x)
	got, _ := a.Store.Document(c)
	if res.Conflicts == 0 || (got.SupplementOf != p && got.SupplementOf != q) {
		t.Fatal(res, got)
	}
	checkParent(t, b, c, got.SupplementOf)
	unlinkPDF(t, a, got.SupplementOf, c)
	davOK(t, a, x)
	davOK(t, b, y)
	editGroup(t, a, 200, q, c)
	editGroup(t, b, 200, c, q)
	davOK(t, a, x)
	davOK(t, b, y)
	davOK(t, a, x)
	davOK(t, b, y)
	davOK(t, a, x)
	fresh := davTestServer(t)
	davOK(t, fresh, m.client(t))
	for _, s := range []*Server{a, b, fresh} {
		checkParent(t, s, c, "")
		checkParent(t, s, q, "")
		checkParent(t, s, r, p)
	}
}

func TestSupplementImportKeepsExisting(t *testing.T) {
	s := davTestServer(t)
	doc := uploadPapers(t, s, 1)[0]
	staged := filepath.Join(testLibraryDir(t), "new.pdf")
	if e := os.WriteFile(staged, testPDF(1), 0600); e != nil {
		t.Fatal(e)
	}
	existing, status, e := s.importWithPolicy(t.Context(), staged, "new.pdf", "papers", false, "", "", true)
	if e != nil || existing.ID != doc || status != 200 {
		t.Fatal(status, e)
	}
	if w := request(t, s, "POST", "/api/documents/"+doc+"/trash", nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	_, status, e = s.importWithPolicy(t.Context(), staged, "new.pdf", "papers", false, "", "", true)
	d, _ := s.Store.Document(doc)
	if e == nil || status != 409 || d.DeletedAt == "" {
		t.Fatal("restored existing PDF", status, e)
	}
}
