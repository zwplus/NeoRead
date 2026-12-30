package neoread

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConcurrentDocumentNotes(t *testing.T) {
	for _, library := range []string{"books", "papers"} {
		t.Run(library, func(t *testing.T) {
			s := testServer(t)
			var doc Document
			w := uploadTo(t, s, library, "sample.pdf", testPDF(1))
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc.Library != library {
				t.Fatal(w.Body.String())
			}
			server := httptest.NewServer(s.Handler())
			defer server.Close()
			path := "/api/documents/" + doc.ID + "/note"
			a, b := &http.Client{Transport: &http.Transport{}}, &http.Client{Transport: &http.Transport{}}
			defer a.CloseIdleConnections()
			defer b.CloseIdleConnections()
			type result struct {
				documentNote
				Current documentNote
				Code    string
				status  int
			}
			call := func(client *http.Client, method, payload string) result {
				req, err := http.NewRequest(method, server.URL+path, strings.NewReader(payload))
				if err != nil {
					t.Error(err)
					return result{}
				}
				req.Header.Set("Authorization", "Bearer test-secret")
				req.Header.Set("Content-Type", "application/json")
				res, err := client.Do(req)
				if err != nil {
					t.Error(err)
					return result{}
				}
				defer res.Body.Close()
				got := result{status: res.StatusCode}
				if err = json.NewDecoder(res.Body).Decode(&got); err != nil {
					t.Error(err)
				}
				return got
			}
			get := func(c *http.Client) documentNote {
				v := call(c, "GET", "")
				if v.status != 200 || v.Revision != noteRevision(v.Body) {
					t.Fatalf("read: %+v", v)
				}
				return v.documentNote
			}
			put := func(c *http.Client, base documentNote, body string) result {
				return call(c, "PUT", jsonText(map[string]string{"baseRevision": base.Revision, "body": body}))
			}
			first, second := get(a), get(b)
			pngA, pngB := testNotePNG(t, 1), testNotePNG(t, 2)
			imageA, imageB := addTestNoteImage(t, s, doc.ID, pngA, "png"), addTestNoteImage(t, s, doc.ID, pngB, "png")
			mark := pdfUnderline("mark", []annotationRect{{0.1, 0.2, 0.2, 0.02}}, "Synthetic")
			mark.DocumentID = doc.ID
			if _, err := s.Store.saveAnnotation(mark); err != nil {
				t.Fatal(err)
			}
			left := fmt.Sprintf("A 中文\n![a](%s)\n[mark](neoread://open?id=%s&annotation=mark)", imageA, doc.ID)
			right := "B 📝\n![b](" + imageB + ")"
			done := make(chan result, 1)
			go func() { done <- put(a, first, left) }()
			y := put(b, second, right)
			x := <-done
			if y.status == 200 {
				x, y = y, x
				left, right = right, left
				a, b = b, a
			}
			if x.status != 200 || y.status != 409 || y.Code != "note_conflict" || x.Body != left || y.Current != x.documentNote || get(b) != y.Current {
				t.Fatalf("race: %+v %+v", x, y)
			}
			if replay := put(a, first, left); replay.status != 200 || replay.documentNote != x.documentNote {
				t.Fatal("lost response replay", replay)
			}
			if plain := call(b, "PUT", jsonText(map[string]string{"body": "legacy"})); plain.status != 409 {
				t.Fatal("unconditional overwrite", plain)
			}
			// A second writer invalidates a choice made from the first comparison.
			latest := put(a, x.documentNote, left+" revised")
			again := put(b, y.Current, right)
			if latest.status != 200 || again.status != 409 || again.Current != latest.documentNote {
				t.Fatal("stale resolution", again)
			}
			both := latest.Body + "\n\n---\n\n" + right
			if saved := put(b, again.Current, both); saved.status != 200 || get(a).Body != both {
				t.Fatal("combined", saved)
			}
			requireTestNoteImage(t, s, imageA, pngA, "image/png")
			requireTestNoteImage(t, s, imageB, pngB, "image/png")
			var count int
			if err := s.Store.DB.QueryRow("SELECT count(*) FROM annotations WHERE document_id=? AND id='mark'", doc.ID).Scan(&count); err != nil || count != 1 {
				t.Fatal("lost annotation", err)
			}
			for _, value := range []string{jsonText("synced"), ""} {
				before := get(a)
				tx, err := s.Store.DB.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if err = davUpdate(tx, doc.ID, "note", value, "pdf", nil); err != nil {
					tx.Rollback()
					t.Fatal(err)
				}
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				if stale := put(a, before, "delayed"); stale.status != 409 || stale.Current != get(b) {
					t.Fatal("WebDAV change", stale)
				}
			}
			if saved := put(b, get(b), "confirmed"); saved.status != 200 || get(a).Body != "confirmed" {
				t.Fatal(saved)
			}
		})
	}
}
