package neoread

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Update only derived rows. Reader location, read/unread flags, metadata,
// annotations and the local user's model settings never travel in this lane.
func (p *davPreparedOutput) apply(tx *sql.Tx, id, library string, fresh bool) error {
	var state Processing
	var raw string
	if e := tx.QueryRow("SELECT body FROM document_processing WHERE document_id=?", id).Scan(&raw); e != nil {
		return e
	}
	if json.Unmarshal([]byte(raw), &state) != nil {
		return davInvalid
	}
	if !fresh && (state.Retranslating || state.Reparsing || state.Status == "running" || state.Status == "queued" && state.Phase != "learning" || len(state.TranslationBlocks) > 0 || state.Converting != nil && state.Converting.Status == "running") {
		return davChanged
	}
	// Retire only rows covered by the active source. Other revisions stay in the archive.
	if !fresh {
		remove, e := tx.Prepare("DELETE FROM translations WHERE document_id=? AND block_id=? AND source_hash=? AND status='complete'")
		if e != nil {
			return e
		}
		defer remove.Close()
		for _, unit := range p.src.translationItems() {
			if _, found := p.rows[unit.BlockID+":"+unit.SourceHash]; found {
				continue
			}
			if _, e = remove.Exec(id, unit.BlockID, unit.SourceHash); e != nil {
				return e
			}
			// The reader also projects historical rows when the current row is absent.
			if _, e = tx.Exec("DELETE FROM translation_previous WHERE document_id=? AND block_id=? AND source_hash=?", id, unit.BlockID, unit.SourceHash); e != nil {
				return e
			}
		}
	}
	for _, t := range p.rows {
		data, e := json.Marshal(t)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO translations(document_id,block_id,source_hash,status,body) VALUES(?,?,?,'complete',?)
 ON CONFLICT(document_id,block_id,source_hash) DO UPDATE SET status='complete',body=excluded.body WHERE translations.status IN ('idle','failed','pending','complete')`, id, t.BlockID, t.SourceHash, string(data)); e != nil {
			return e
		}
		if _, e = tx.Exec(`DELETE FROM translation_previous WHERE document_id=? AND block_id=? AND source_hash=? AND EXISTS(SELECT 1 FROM translations WHERE document_id=? AND block_id=? AND source_hash=? AND status='complete')`, id, t.BlockID, t.SourceHash, id, t.BlockID, t.SourceHash); e != nil {
			return e
		}
	}
	if p.texts != nil && !fresh {
		if _, e := tx.Exec("DELETE FROM search_index WHERE document_id=?", id); e != nil {
			return e
		}
		for href, text := range p.texts {
			if _, e := tx.Exec("INSERT INTO search_index(document_id,href,content) VALUES(?,?,?)", id, href, text); e != nil {
				return e
			}
		}
	}
	state.LayoutRevision = p.revision[:32]
	state.TranslationsDone, state.TranslationsTotal, state.ConversionsDone, state.ConversionsTotal = 0, 0, 0, 0
	for _, unit := range p.src.translationItems() {
		_, done := p.rows[unit.BlockID+":"+unit.SourceHash]
		if unit.Conversion != "" {
			state.ConversionsTotal++
			if done {
				state.ConversionsDone++
			}
		} else {
			state.TranslationsTotal++
			if done {
				state.TranslationsDone++
			}
		}
	}
	if m, ok := p.src.(layoutManifest); ok {
		state.PagesDone, state.PagesTotal = m.Pages, m.Pages
		if len(m.ParsedPages) > 0 {
			state.PagesDone = len(m.ParsedPages)
		}
		if library == "books" {
			status := "complete"
			if state.PagesDone < m.Pages {
				status = "queued"
			}
			if _, e := tx.Exec(`INSERT INTO book_layout_jobs(document_id,status,pages_done,pages_total) VALUES(?,?,?,?)
 ON CONFLICT(document_id) DO UPDATE SET status=excluded.status,pages_done=excluded.pages_done,pages_total=excluded.pages_total`, id, status, state.PagesDone, m.Pages); e != nil {
				return e
			}
		}
	}
	state.UpdatedAt = now()
	state.AutoTranslateMaxPages = nil
	state.Converting = nil
	state.ManualTranslation = false
	state.Enabled = true
	state.Translating = &ProcessingStage{Status: "complete", Detail: "已从 WebDAV 恢复"}
	aggregateProcessing(&state)
	if library == "papers" && state.TranslationsDone < state.TranslationsTotal {
		state.Enabled = false
		state.ManualTranslation = true
		state.Phase, state.Status, state.Detail = "translating", "paused", "解析已同步，等待手动翻译"
		state.Translating = &ProcessingStage{Status: "paused", Detail: state.Detail}
		state.CompletedAt = ""
	}
	body, e := json.Marshal(state)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE document_processing SET phase=?,status=?,body=? WHERE document_id=?", state.Phase, state.Status, string(body), id); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO annotation_recovery(document_id,checked) VALUES(?,0)", id); e != nil {
		return e
	}
	_, e = tx.Exec("INSERT OR REPLACE INTO document_corpus_jobs(document_id,status) VALUES(?,'queued')", id)
	return e
}

func (s *Server) installDAVOutputs(ctx context.Context, d *davClient, r *davResult) error {
	for id := range d.outputs.Outputs.Before {
		doc, e := s.Store.Document(id)
		if errors.Is(e, sql.ErrNoRows) || e == nil && doc.DeletedAt != "" {
			continue
		}
		if e != nil {
			return e
		}
		if e = s.installDAVOutput(ctx, d, doc, r); e != nil {
			return e
		}
	}
	return nil
}
func (s *Server) installDAVOutput(ctx context.Context, d *davClient, doc Document, r *davResult) error {
	dir, e := os.MkdirTemp(s.Store.Root, ".dav-results-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	id := doc.ID
	staged := filepath.Join(dir, "cache", id)
	prepared, e := s.Store.prepareDAVOutput(ctx, d, id, doc.Type, s.Store.File(doc), staged)
	if e != nil {
		return e
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	lock := s.bookLayoutLock(id)
	if !lock.TryLock() {
		return davChanged
	}
	defer lock.Unlock()
	if !s.processingMu.TryLock() {
		return davChanged
	}
	defer s.processingMu.Unlock()
	if s.activeProcessing[id] != nil || s.blockedProcessing[id] {
		return davChanged
	}
	if !s.conversionMu.TryLock() {
		return davChanged
	}
	defer s.conversionMu.Unlock()
	if len(s.conversionRuns[id]) != 0 {
		return davChanged
	}
	if !s.translationMu.TryLock() {
		return davChanged
	}
	defer s.translationMu.Unlock()
	if !s.Store.processingWriteMu.TryLock() {
		return davChanged
	}
	defer s.Store.processingWriteMu.Unlock()
	tx, e := s.Store.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var library, deleted string
	if e = tx.QueryRow("SELECT library,deleted_at FROM documents WHERE id=?", id).Scan(&library, &deleted); e != nil {
		return e
	}
	if deleted != "" {
		return nil
	}
	stamp, e := outputStamp(tx, s.Store.Root, id)
	if e != nil {
		return e
	}
	index := d.outputs.Outputs
	before := index.Before[id]
	target := outputFolder(s.Store.Root, id, doc.Type)
	previous := target + ".dav-previous-" + before
	if _, e = os.Lstat(previous); e == nil {
		if _, e = realDirectory(previous); e != nil {
			return e
		}
		// A crash interrupted publication. The pending journal has not moved,
		// so restore the old generation before retrying.
		if _, e = os.Lstat(target); e == nil {
			var layout davLayout
			if json.Unmarshal([]byte(index.Values[id+"/layout"]), &layout) != nil || davVerifyFile(filepath.Join(target, "manifest.json"), layout.Files["manifest.json"]) != nil {
				return davChanged
			}
			if e = os.Rename(target, filepath.Join(dir, "interrupted")); e != nil {
				return e
			}
		}
		if e = os.Rename(previous, target); e != nil {
			return e
		}
		stamp, e = outputStamp(tx, s.Store.Root, id)
		if e != nil {
			return e
		}
	}
	if before != stamp {
		// The reader committed new work in flight. Keep both and rebase local
		// edits on the next pass, never silently overwrite their progress.
		for k, v := range index.Values {
			if strings.HasPrefix(k, id+"/") {
				if _, e = tx.Exec("INSERT INTO webdav_conflicts VALUES(?,?,?,?,?)", d.libraryScope(), now(), k, "本机已修改", v); e != nil {
					return e
				}
			}
		}
		r.Conflicts++
		index.Retry[id] = true
		delete(index.Before, id)
		if e = d.outputs.save(tx, d.libraryScope()+"-results-v1"); e != nil {
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		return davChanged
	}
	if e = prepared.apply(tx, id, library, false); e != nil {
		return e
	}
	delete(index.Before, id)
	if e = d.outputs.save(tx, d.libraryScope()+"-results-v1"); e != nil {
		return e
	}
	if prepared.reuse {
		if e = tx.Commit(); e != nil {
			return e
		}
		for _, t := range prepared.rows {
			s.publishTranslation(id, t)
		}
		s.Store.wakeCorpusWorker()
		return nil
	}
	if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
		return e
	}
	if _, e = realDirectory(filepath.Dir(target)); e != nil {
		return e
	}
	old := false
	if _, e = os.Lstat(target); e == nil {
		if _, e = realDirectory(target); e != nil {
			return e
		}
		if e = os.Rename(target, previous); e != nil {
			return e
		}
		old = true
	} else if !os.IsNotExist(e) {
		return e
	}
	if doc.Type == "pdf" {
		staged = filepath.Join(staged, "analysis")
	}
	if e = os.Rename(staged, target); e != nil {
		if old {
			_ = os.Rename(previous, target)
		}
		return e
	}
	if e = tx.Commit(); e != nil {
		if os.Rename(target, filepath.Join(dir, "rollback")) == nil && old {
			_ = os.Rename(previous, target)
		}
		return e
	}
	if old {
		_ = os.RemoveAll(previous)
	}
	s.Store.wakeCorpusWorker()
	return nil
}
