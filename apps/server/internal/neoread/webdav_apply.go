package neoread

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Network and EPUB extraction run before acquiring the SQLite write lock.
// Files are immutable. If a process dies between linking and committing,
// replay verifies and reuses the orphan instead of overwriting it.
type davStaged struct {
	filename, destination, kind string
	texts                       map[string]string
	output                      *davPreparedOutput
}

func davVerifyFile(filename string, b davBlob) error {
	info, err := os.Lstat(filename)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != b.Size {
		return davInvalid
	}
	f, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != b.Hash {
		return davInvalid
	}
	return nil
}
func (s *Store) stageDAV(ctx context.Context, d *davClient, b *davDelta, dir string) (map[string]davStaged, error) {
	staged := map[string]davStaged{}
	for k, v := range b.Changes {
		hash, kind, err := davResource(k, v)
		if err != nil {
			return nil, err
		}
		if hash == "" || staged[hash].destination != "" {
			continue
		}
		blob := b.Blobs[hash]
		if !validAttachmentBlobHash(blob.Hash) || !strings.HasPrefix(blob.Hash, hash) {
			return nil, davInvalid
		}
		dest := s.davPath(hash, kind)
		if _, err = realDirectory(filepath.Dir(dest)); err != nil {
			return nil, err
		}
		entry := davStaged{destination: dest, kind: kind}
		source := dest
		if err = davVerifyFile(dest, blob); errors.Is(err, os.ErrNotExist) {
			source = filepath.Join(dir, hash+"."+kind)
			if err = d.download(ctx, blob, source); err != nil {
				return nil, err
			}
			entry.filename = source
		} else if err != nil {
			return nil, err
		}
		if kind == "pdf" {
			f, e := os.Open(source)
			if e != nil {
				return nil, e
			}
			var header [5]byte
			_, e = io.ReadFull(f, header[:])
			f.Close()
			if e != nil || string(header[:]) != "%PDF-" {
				return nil, davInvalid
			}
		}
		if kind != "blob" && d.outputs != nil && d.outputs.Outputs.Values[hash+"/layout"] != "" {
			entry.output, err = s.prepareDAVOutput(ctx, d, hash, kind, source, filepath.Join(dir, "cache", hash))
			if err != nil {
				return nil, err
			}
			entry.texts = entry.output.texts
		} else if kind == "epub" {
			_, texts, e := prepareEPUB(ctx, source, filepath.Join(dir, "cache", hash))
			if e != nil {
				return nil, davInvalid
			}
			entry.texts = texts
		}
		staged[hash] = entry
	}
	return staged, nil
}

func (s *Server) applyDAV(ctx context.Context, d *davClient, st *davState, b *davDelta, result *davResult) error {
	for k, v := range b.Changes {
		id, key, _ := strings.Cut(k, "/")
		if d.supplementMode {
			var parent string
			if !davID.MatchString(id) || key != "supplement" || (v != "" && (json.Unmarshal([]byte(v), &parent) != nil || !davID.MatchString(parent) || parent == id || v != jsonText(parent))) {
				return davInvalid
			}
		} else if key == "supplement" {
			return davInvalid
		}
	}
	dir, err := os.MkdirTemp(s.Store.Root, ".dav-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	staged, err := s.Store.stageDAV(ctx, d, b, dir)
	if err != nil {
		return err
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.documentMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.documentMu.Unlock()
		}
	}()
	tx, err := s.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := davSnapshot(tx, d.supplementMode)
	if err != nil {
		return err
	}
	scope := d.libraryScope()
	keys := slices.Sorted(maps.Keys(b.Changes))
	// Install originals before any dependent rows. Missing children alone
	// cannot create a document. An edit during download must be sent first.
	var trash []string
	var originals []string
	for _, filePass := range []bool{true, false} {
		for _, k := range keys {
			id, key, _ := strings.Cut(k, "/")
			if (key == "file") != filePass {
				continue
			}
			value := b.Changes[k]
			local := current[k]
			rev, known := st.Records[k]
			if value != "" && !json.Valid([]byte(value)) {
				return davInvalid
			}
			var parent string
			if d.supplementMode && value != "" {
				_ = json.Unmarshal([]byte(value), &parent)
			}
			if current[id+"/file"] == "" && (!filePass || known) || parent != "" && current[parent+"/file"] == "" {
				// A peer can publish both logs between our two pulls. Retry
				// unseen files next time, but respect a known local purge.
				if d.supplementMode && (d.libraryRecords[id+"/file"].Digest == "" || parent != "" && d.libraryRecords[parent+"/file"].Digest == "") {
					return davChanged
				}
				// A permanent local purge never triggers automatic reinstallation.
				// Keep the incoming record available for manual recovery.
				if _, e := tx.Exec("INSERT INTO webdav_conflicts VALUES(?,?,?,?,?)", scope, now(), k, local, value); e != nil {
					return e
				}
				result.Conflicts++
				continue
			}
			// Replaying a conflict cleanup on a new device may already
			// have removed this edge before its tombstone arrives.
			alreadyRemoved := d.supplementMode && local == "" && value == ""
			if !alreadyRemoved && (known && rev.Digest != davDigest([]byte(local)) || !known && local != "") {
				return davChanged
			}
			concurrent := known && b.Seen[rev.Device] < rev.Seq
			wins := !concurrent || b.Clock > rev.Clock || b.Clock == rev.Clock && b.Device > rev.Device
			if concurrent && local != value && !filePass {
				if _, err = tx.Exec("INSERT INTO webdav_conflicts VALUES(?,?,?,?,?)", scope, now(), k, local, value); err != nil {
					return err
				}
				result.Conflicts++
			}
			if !wins {
				continue
			}
			if filePass && local != "" {
				// Same immutable bytes may have been imported at different times.
				// Keep the local creation date, avoiding a perpetual change.
				b.mark(st, k, local)
				continue
			}
			if local != value {
				if filePass {
					file := staged[id]
					if file.destination == "" {
						return davInvalid
					}
					var info davFile
					if json.Unmarshal([]byte(value), &info) != nil || info.Size != b.Blobs[id].Size {
						return davInvalid
					}
					var labels struct{ Library string }
					if json.Unmarshal([]byte(b.Changes[id+"/labels"]), &labels) != nil || !validLibrary(labels.Library) {
						return davInvalid
					}
					if err = davInsertFile(tx, id, info, file.texts, labels.Library); err != nil {
						return err
					}
					if file.output != nil {
						if err = file.output.apply(tx, id, labels.Library, true); err != nil {
							return err
						}
					}
					originals = append(originals, id)
				} else {
					var info davFile
					if json.Unmarshal([]byte(current[id+"/file"]), &info) != nil {
						return davInvalid
					}
					if d.supplementMode {
						if info.Type != "pdf" {
							return davInvalid
						}
						if parent == "" {
							_, err = tx.Exec("DELETE FROM paper_supplements WHERE child=?", id)
						} else {
							var p davFile
							if json.Unmarshal([]byte(current[parent+"/file"]), &p) != nil || p.Type != "pdf" {
								return davInvalid
							}
							_, err = tx.Exec("INSERT INTO paper_supplements(child,parent) VALUES(?,?) ON CONFLICT(child) DO UPDATE SET parent=excluded.parent", id, parent)
						}
					} else {
						err = davUpdate(tx, id, key, value, info.Type, b.Blobs)
					}
					if err != nil {
						return err
					}
					if key == "trash" && value == "true" {
						trash = append(trash, id)
					}
				}
				current[k] = value
				result.Received++
			}
			b.mark(st, k, value)
		}
	}
	if d.supplementMode {
		// Concurrent edits to different children can turn a parent into a
		// child. Drop every nested edge (both in a two-cycle), archive it
		// and let the next delta publish the resulting tombstones.
		const nested = ` FROM paper_supplements WHERE parent IN (SELECT child FROM paper_supplements)`
		if _, err = tx.Exec(`INSERT INTO webdav_conflicts SELECT ?,?,child||'/supplement',json_quote(parent),''`+nested, scope, now()); err != nil {
			return err
		}
		removed, e := tx.Exec("DELETE" + nested)
		if e != nil {
			return e
		}
		n, e := removed.RowsAffected()
		if e != nil {
			return e
		}
		result.Conflicts += int(n)
	}
	for hash, f := range staged {
		if f.kind != "blob" && !slices.Contains(originals, hash) {
			continue
		}
		if f.filename != "" {
			if err = os.Link(f.filename, f.destination); err != nil {
				return err
			}
		}
		if (f.kind == "epub" || f.output != nil) && slices.Contains(originals, hash) {
			target := filepath.Join(s.Store.Root, "cache", hash)
			if _, e := os.Lstat(target); errors.Is(e, os.ErrNotExist) {
				if err = os.Rename(filepath.Join(dir, "cache", hash), target); err != nil {
					return err
				}
			} else if e != nil {
				return e
			} else if f.output != nil {
				// A prior process may have published files just before a failed commit.
				// Never pair new rows with a stale or incomplete orphan directory.
				var layout davLayout
				if json.Unmarshal([]byte(d.outputs.Outputs.Values[hash+"/layout"]), &layout) != nil {
					return davInvalid
				}
				for name, blob := range layout.Files {
					if !filepath.IsLocal(filepath.FromSlash(name)) || davVerifyFile(filepath.Join(outputFolder(s.Store.Root, hash, f.kind), filepath.FromSlash(name)), blob) != nil {
						return davChanged
					}
				}
			}
		}
	}
	if !d.supplementMode && d.outputs != nil {
		for _, id := range originals {
			if staged[id].output != nil {
				delete(d.outputs.Outputs.Before, id)
			}
		}
		if err = d.outputs.save(tx, d.libraryScope()+"-results-v1"); err != nil {
			return err
		}
	}
	b.advance(st)
	if err = st.save(tx, d.scope()); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	var work []trashWork
	for _, id := range trash {
		work = append(work, s.snapshotTrashWork(id, true))
	}
	s.documentMu.Unlock()
	locked = false
	if len(work) > 0 {
		s.stopTrashWork(ctx, work)
	}
	for _, id := range originals {
		s.sealOriginal(staged[id].destination)
	}
	for _, k := range keys {
		if strings.Contains(k, "/annotation/") {
			s.publishAnnotationChange(k[:32])
		}
	}
	if len(originals) > 0 {
		s.Store.wakeCorpusWorker()
	}
	return nil
}
func davInsertFile(tx *sql.Tx, id string, f davFile, texts map[string]string, library string) error {
	if _, e := tx.Exec("INSERT INTO documents(id,type,title,author,size,created_at,last_opened_at,classification_status) VALUES(?,?,'','',?,?,'','done')", id, f.Type, f.Size, f.Created); e != nil {
		return e
	}
	for href, text := range texts {
		if _, e := tx.Exec("INSERT INTO search_index(document_id,href,content) VALUES(?,?,?)", id, href, text); e != nil {
			return e
		}
	}
	p := initialDocumentProcessing(Document{ID: id, Type: f.Type, Size: f.Size, Library: library}, "")
	data, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO document_processing(document_id,phase,status,body) VALUES(?,?,?,?)", id, p.Phase, p.Status, string(data)); e != nil {
		return e
	}
	_, e = tx.Exec("INSERT INTO document_corpus_jobs(document_id,status) VALUES(?,'queued')", id)
	return e
}
func davUpdate(tx *sql.Tx, id, key, value, kind string, blobs map[string]davBlob) error {
	run := func(q string, args ...any) error { _, err := tx.Exec(q, args...); return err }
	data := []byte(value)
	group, child, _ := strings.Cut(key, "/")
	switch group {
	case "meta":
		var m struct{ Title, Author, Metadata string }
		var metadata PaperMetadata
		if json.Unmarshal(data, &m) != nil || json.Unmarshal([]byte(m.Metadata), &metadata) != nil {
			return davInvalid
		}
		return run("UPDATE documents SET title=?,author=?,metadata=? WHERE id=?", m.Title, m.Author, m.Metadata, id)
	case "labels":
		var l struct {
			Category, Source, Library, Tags, Folders string
			Favorite                                 int
		}
		var tags, folders []string
		if json.Unmarshal(data, &l) != nil || !validCategory(l.Category) || !validLibrary(l.Library) || kind == "epub" && l.Library == "papers" || json.Unmarshal([]byte(l.Tags), &tags) != nil || json.Unmarshal([]byte(l.Folders), &folders) != nil {
			return davInvalid
		}
		return run("UPDATE documents SET category=?,category_source=?,library=?,tags=?,folders=?,favorite=? WHERE id=?", l.Category, l.Source, l.Library, l.Tags, l.Folders, l.Favorite, id)
	case "reading":
		var r struct {
			Status, Position, Opened string
			Percentage               float64
		}
		if json.Unmarshal(data, &r) != nil || !validReadingStatus(r.Status) || r.Position != "" && !validLocation([]byte(r.Position), kind) || r.Percentage < 0 || r.Percentage > 1 {
			return davInvalid
		}
		return run("UPDATE documents SET reading_status=?,progress=NULLIF(?,''),percentage=?,last_opened_at=? WHERE id=?", r.Status, r.Position, r.Percentage, r.Opened, id)
	case "trash":
		if value == "true" {
			return run("UPDATE documents SET deleted_at=? WHERE id=?", now(), id)
		}
		if value == "false" {
			return run("UPDATE documents SET deleted_at='' WHERE id=?", id)
		}
	case "note":
		if value == "" {
			return run("DELETE FROM document_notes WHERE document_id=?", id)
		}
		var body string
		if json.Unmarshal(data, &body) != nil || utf8.RuneCountInString(body) > 100000 {
			return davInvalid
		}
		return run("INSERT INTO document_notes VALUES(?,?,?) ON CONFLICT(document_id) DO UPDATE SET body=excluded.body,updated_at=excluded.updated_at", id, body, now())
	case "annotation":
		if child == "" || len(child) > 256 {
			return davInvalid
		}
		if value == "" {
			return run("DELETE FROM annotations WHERE document_id=? AND id=?", id, child)
		}
		var a Annotation
		if json.Unmarshal(data, &a) != nil || a.DocumentID != id || a.ID != child || !validAnnotationKind(a, kind) || !validLocation(a.Location, kind) {
			return davInvalid
		}
		return run("INSERT INTO annotations(id,document_id,body) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body WHERE annotations.document_id=excluded.document_id", child, id, value)
	case "image":
		if value == "" {
			return run("DELETE FROM note_image_pins WHERE document_id=? AND sha256=?", id, child)
		}
		var ext string
		if json.Unmarshal(data, &ext) != nil || !validAttachmentBlobHash(child) {
			return davInvalid
		}
		if err := run("INSERT INTO note_image_blobs VALUES(?,?) ON CONFLICT(sha256) DO NOTHING", child, ext); err != nil {
			return err
		}
		return run("INSERT OR IGNORE INTO note_image_pins VALUES(?,?)", id, child)
	case "attachment":
		if child == "" || len(child) > 256 {
			return davInvalid
		}
		rows, e := tx.Query("SELECT id,sha256,url FROM paper_attachments WHERE document_id=?", id)
		if e != nil {
			return e
		}
		localID := child
		for rows.Next() {
			var rowID, hash, link string
			if e = rows.Scan(&rowID, &hash, &link); e != nil {
				rows.Close()
				return e
			}
			if davAttachmentID(id, hash, link) == child {
				localID = rowID
			}
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
		if value == "" {
			return run("DELETE FROM paper_attachments WHERE document_id=? AND id=?", id, localID)
		}
		var a davAttachment
		if json.Unmarshal(data, &a) != nil || a.ID != child || a.ID != davAttachmentID(id, a.SHA, a.URL) || a.DocumentID != "" || !validAttachmentTitle(a.Title) || strings.ContainsAny(a.Filename, "/\\\x00") || strings.ContainsAny(a.MediaType, "\r\n") {
			return davInvalid
		}
		if a.Kind == "link" {
			if _, ok := attachmentLink(a.URL); !ok || a.SHA != "" {
				return davInvalid
			}
		} else if a.Kind != "file" || a.Size != blobs[a.SHA].Size || a.URL != "" {
			return davInvalid
		}
		return run("INSERT INTO paper_attachments("+attachmentColumns+") VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,filename=excluded.filename,media_type=excluded.media_type,created_at=excluded.created_at WHERE paper_attachments.document_id=excluded.document_id", localID, id, a.Kind, a.Title, a.Filename, a.MediaType, a.Size, a.URL, a.CreatedAt, a.SHA)
	}
	return davInvalid
}
