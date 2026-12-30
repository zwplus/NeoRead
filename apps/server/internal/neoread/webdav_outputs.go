package neoread

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The optional stream has its own numbered files, journal and cursor. A v1
// client can keep writing its normal log without ever seeing these keys.
type davOutputIndex struct {
	Values map[string]string
	// A dirty document has received records that have not yet been installed.
	// Before is the local projection at that point, including concurrent edits.
	Before map[string]string
	Memo   map[string]outputFileMemo `json:",omitempty"`
	Retry  map[string]bool           `json:",omitempty"`
}

func newDAVOutputIndex() *davOutputIndex {
	return &davOutputIndex{Values: map[string]string{}, Before: map[string]string{}}
}

type davLayout struct {
	Format                    int
	PagesDone                 int
	Original, Kind, Structure string
	Files                     map[string]davBlob
}

func resultDigest(v any) string             { data, _ := json.Marshal(v); return davDigest(data) }
func resultPrefix(id, layout string) string { return id + "/row/" + davDigest([]byte(layout)) + "/" }

var resultLang = regexp.MustCompile("^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$")

func resultKey(prefix string, t TranslationBlock) string {
	lang := t.TargetLanguage
	if lang == "" {
		lang = "zh-CN"
	}
	return prefix + strings.ToLower(lang) + "/" + davDigest([]byte(t.BlockID+"\x00"+t.SourceHash))
}
func usableResult(t TranslationBlock) bool {
	if t.Group != nil && len(t.Sentences) == 0 {
		return true
	} // validated with the entire group
	if len(t.Sentences) == 0 {
		return strings.TrimSpace(t.FormulaMarkdown+conversionMarkdown(t)) != ""
	}
	for _, sentence := range t.Sentences {
		if strings.TrimSpace(sentence.Target) == "" {
			return false
		}
	}
	return true
}
func validOutputKey(key, value string) bool {
	parts := strings.Split(key, "/")
	if len(parts) < 2 || !davID.MatchString(parts[0]) {
		return false
	}
	if len(parts) == 2 && parts[1] == "layout" {
		var layout davLayout
		return json.Unmarshal([]byte(value), &layout) == nil && layout.Format == 1 && validAttachmentBlobHash(layout.Original) && strings.HasPrefix(layout.Original, parts[0]) && (layout.Kind == "pdf" || layout.Kind == "epub") && len(layout.Files) > 0
	}
	if len(parts) != 5 || parts[1] != "row" || !validAttachmentBlobHash(parts[2]) || !resultLang.MatchString(parts[3]) || !validAttachmentBlobHash(parts[4]) {
		return false
	}
	if value == "" {
		return true
	}
	var t TranslationBlock
	return json.Unmarshal([]byte(value), &t) == nil && t.Status == "complete" && usableResult(t) && t.Error == "" && t.AttemptID == "" && validAttachmentBlobHash(t.SourceHash) && resultKey(strings.Join(parts[:3], "/")+"/", t) == key
}

// Return only completed work bound to the exact current reader source.
// Partial batches and in-flight retries must never become deletions.
func davCompleted(tx *sql.Tx, id, prefix string, src translationInput) (map[string]string, map[string]bool, error) {
	expected := map[string]TranslationBlock{}
	for _, t := range src.translationItems() {
		expected[t.BlockID+":"+t.SourceHash] = t
	}
	rows, e := tx.Query(`SELECT block_id,source_hash,status,body FROM translations WHERE document_id=?
 UNION ALL SELECT block_id,source_hash,'complete',body FROM translation_previous WHERE document_id=?`, id, id)
	if e != nil {
		return nil, nil, e
	}
	defer rows.Close()
	rowsByLang := map[string]map[string]TranslationBlock{}
	live := map[string]bool{}
	for rows.Next() {
		var block, hash, status, body string
		if e = rows.Scan(&block, &hash, &status, &body); e != nil {
			return nil, nil, e
		}
		name := block + ":" + hash
		item, ok := expected[name]
		if !ok {
			continue
		}
		live[davDigest([]byte(block+"\x00"+hash))] = true
		if status != "complete" {
			continue
		}
		var t TranslationBlock
		if json.Unmarshal([]byte(body), &t) != nil || t.Status != "complete" || t.BlockID != block || t.SourceHash != hash {
			return nil, nil, davInvalid
		}
		if t.Conversion == "" {
			t.Conversion = item.Conversion
		}
		if t.Conversion != item.Conversion {
			return nil, nil, davInvalid
		}
		if !usableResult(t) {
			continue
		}
		t.AttemptID, t.Error, t.Priority = "", "", 0
		if t.Table != nil {
			t.Table.Error = ""
		}
		lang := strings.ToLower(t.TargetLanguage)
		if lang == "" {
			lang = "zh-cn"
		}
		if !resultLang.MatchString(lang) {
			return nil, nil, davInvalid
		}
		if rowsByLang[lang] == nil {
			rowsByLang[lang] = map[string]TranslationBlock{}
		}
		if _, exists := rowsByLang[lang][name]; !exists {
			rowsByLang[lang][name] = t
		}
	}
	if e = rows.Err(); e != nil {
		return nil, nil, e
	}
	out := map[string]string{}
	for _, saved := range rowsByLang {
		if m, ok := src.(layoutManifest); ok {
			invalidatePDFGroups(m, saved)
		}
		for _, t := range saved {
			v, e := json.Marshal(t)
			if e != nil {
				return nil, nil, e
			}
			out[resultKey(prefix, t)] = string(v)
		}
	}
	return out, live, nil
}
func (s *Server) outputChanges(ctx context.Context, d *davClient) (*davDelta, error) {
	st := d.outputs
	if st.Outputs.Memo == nil {
		st.Outputs.Memo = map[string]outputFileMemo{}
	}
	if st.Outputs.Retry == nil {
		st.Outputs.Retry = map[string]bool{}
	}
	d.outputStamps = map[string]string{}
	d.sameLayout = map[string]string{}
	memoCount := len(st.Outputs.Memo)
	byDoc := map[string][]string{}
	for k := range st.Outputs.Values {
		byDoc[k[:32]] = append(byDoc[k[:32]], k)
	}
	b := &davDelta{Version: 1, Device: d.cfg.Device, Changes: map[string]string{}}
	rows, err := s.Store.DB.QueryContext(ctx, "SELECT id,type FROM documents WHERE deleted_at='' ORDER BY id")
	if err != nil {
		return nil, err
	}
	var docs []Document
	for rows.Next() {
		var doc Document
		if err = rows.Scan(&doc.ID, &doc.Type); err != nil {
			rows.Close()
			return nil, err
		}
		docs = append(docs, doc)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, doc := range docs {
		if !davID.MatchString(doc.ID) || (doc.Type != "pdf" && doc.Type != "epub") {
			return nil, davInvalid
		}
		if _, pending := st.Outputs.Before[doc.ID]; pending {
			continue
		}
		layout, src, files, e := s.localOutput(doc, st.Outputs.Memo)
		// Missing derived files can be repaired from the last verified descriptor.
		// Never treat a missing original or malformed local parse as a deletion.
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		if src == nil {
			tx, err := s.Store.DB.BeginTx(ctx, nil)
			if err != nil {
				return nil, err
			}
			stamp, err := outputStamp(tx, s.Store.Root, doc.ID)
			tx.Rollback()
			if err != nil {
				return nil, err
			}
			d.outputStamps[doc.ID] = stamp
			if st.Outputs.Values[doc.ID+"/layout"] != "" {
				st.Outputs.Before[doc.ID] = stamp
			} else if e != nil {
				return nil, e
			}
			continue
		}
		raw, _ := json.Marshal(layout)
		value := string(raw)
		key := doc.ID + "/layout"
		prefix := resultPrefix(doc.ID, value)
		tx, e := s.Store.DB.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		done, live, e := davCompleted(tx, doc.ID, prefix, src)
		if e == nil {
			d.outputStamps[doc.ID], e = outputStamp(tx, s.Store.Root, doc.ID)
		}
		d.sameLayout[doc.ID] = value
		tx.Rollback()
		if e != nil {
			return nil, e
		}
		if st.Outputs.Values[key] != value {
			var previous davLayout
			_ = json.Unmarshal([]byte(st.Outputs.Values[key]), &previous)
			for name, file := range files {
				blob := layout.Files[name]
				if previous.Files[name].Hash == blob.Hash {
					continue
				}
				if !d.outputObjects {
					if e = d.mkdir(ctx, "objects"); e != nil {
						return nil, e
					}
					d.outputObjects = true
				}
				if _, e = d.upload(ctx, file, blob.Hash); e != nil {
					return nil, e
				}
			}
			b.Changes[key] = value
		}
		for k, v := range done {
			if st.Outputs.Values[k] != v {
				b.Changes[k] = v
			}
		}
		for _, k := range byDoc[doc.ID] {
			v := st.Outputs.Values[k]
			if !strings.HasPrefix(k, prefix) || v == "" || done[k] != "" {
				continue
			}
			// No explicit deletion if this block still exists in another language,
			// is pending/retrying, or if only its layout revision changed.
			if !live[filepath.Base(k)] && !st.Outputs.Retry[doc.ID] {
				b.Changes[k] = ""
			}
		}
		if st.Outputs.Retry[doc.ID] {
			st.Outputs.Before[doc.ID] = d.outputStamps[doc.ID]
			delete(st.Outputs.Retry, doc.ID)
		}
	}
	// A receive-only device may never publish a delta of its own.
	if len(b.Changes) == 0 && len(st.Outputs.Memo) != memoCount {
		if e := st.save(s.Store.DB, d.scope()); e != nil {
			return nil, e
		}
	}
	return b, nil
}

// Keep every immutable translated generation locally, including the loser
// of a concurrent edit. No account settings or provider diagnostics enter it.
func archiveResults(tx *sql.Tx, scope string, b *davDelta) error {
	stmt, e := tx.Prepare("INSERT OR IGNORE INTO webdav_output_versions VALUES(?,?,?,?,?)")
	if e != nil {
		return e
	}
	defer stmt.Close()
	created := now()
	for key, v := range b.Changes {
		if v == "" {
			continue
		}
		if _, e = stmt.Exec(scope, key, davDigest([]byte(v)), v, created); e != nil {
			return e
		}
	}
	return nil
}

func (s *Store) davVersions(scope string) ([]davConflict, error) {
	if _, e := s.davState(scope); e != nil {
		return nil, e
	}
	rows, e := s.DB.Query(`SELECT d.title,v.record,v.body,v.created FROM webdav_output_versions v
 JOIN documents d ON d.id=substr(v.record,1,32)
 WHERE v.scope=? AND v.record LIKE '%/row/%' AND d.deleted_at='' ORDER BY v.rowid DESC LIMIT 100`, scope)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []davConflict
	for rows.Next() {
		var title, key, body, created string
		if e = rows.Scan(&title, &key, &body, &created); e != nil {
			return nil, e
		}
		var row TranslationBlock
		if !validOutputKey(key, body) || json.Unmarshal([]byte(body), &row) != nil {
			return nil, davInvalid
		}
		parts := strings.Split(key, "/")
		var source, target []string
		for _, sentence := range row.Sentences {
			source = append(source, sentence.Source)
			target = append(target, sentence.Target)
		}
		if len(target) == 0 {
			target = []string{row.FormulaMarkdown + conversionMarkdown(row)}
		}
		left, _ := json.Marshal(strings.Join(source, " "))
		right, _ := json.Marshal(strings.Join(target, " "))
		out = append(out, davConflict{Record: title + " · " + row.BlockID + " · " + parts[3] + " · " + parts[2][:10], Created: created, Local: string(left), Remote: string(right)})
	}
	return out, rows.Err()
}
func (s *Store) mergeOutputDelta(d *davClient, b *davDelta, result *davResult) error {
	st := d.outputs
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for k, v := range b.Changes {
		if !validOutputKey(k, v) {
			return davInvalid
		}
		prior, known := st.Records[k]
		old := st.Outputs.Values[k]
		concurrent := known && b.Seen[prior.Device] < prior.Seq
		if concurrent && v != old {
			if _, e = tx.Exec("INSERT INTO webdav_conflicts VALUES(?,?,?,?,?)", d.libraryScope(), now(), k, old, v); e != nil {
				return e
			}
			result.Conflicts++
		}
		if concurrent {
			keepLocal := prior.Clock > b.Clock || prior.Clock == b.Clock && prior.Device > b.Device
			// A stale partial book must not displace the more complete layout.
			if strings.HasSuffix(k, "/layout") {
				var left, right davLayout
				if json.Unmarshal([]byte(old), &left) != nil || json.Unmarshal([]byte(v), &right) != nil {
					return davInvalid
				}
				if left.PagesDone != right.PagesDone {
					keepLocal = left.PagesDone > right.PagesDone
				}
			}
			if keepLocal {
				continue
			}
		}
		if v != old {
			id := k[:32]
			if _, ok := st.Outputs.Before[id]; !ok {
				stamp, tracked := d.outputStamps[id]
				if !tracked {
					var e error
					stamp, e = outputStamp(tx, s.Root, id)
					if e != nil {
						return e
					}
				}
				st.Outputs.Before[id] = stamp
			}
			st.Outputs.Values[k] = v
			result.Received++
		}
		b.mark(st, k, v)
	}
	if e = archiveResults(tx, d.libraryScope(), b); e != nil {
		return e
	}
	b.advance(st)
	if e = st.save(tx, d.scope()); e != nil {
		return e
	}
	return tx.Commit()
}

// Detect a new local generation without relying on wall clocks. Never replace
// work saved while network transfers were in progress.
func outputStamp(tx *sql.Tx, root, id string) (string, error) {
	var kind string
	e := tx.QueryRow("SELECT type FROM documents WHERE id=?", id).Scan(&kind)
	if errors.Is(e, sql.ErrNoRows) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	dir := filepath.Join(root, "cache", id)
	if kind == "pdf" {
		dir = filepath.Join(dir, "analysis")
	}
	data, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	rows, e := tx.Query(`SELECT body FROM translations WHERE document_id=? UNION ALL SELECT body FROM translation_previous WHERE document_id=? ORDER BY body`, id, id)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	values := []string{davDigest(data)}
	for rows.Next() {
		var body string
		if e = rows.Scan(&body); e != nil {
			return "", e
		}
		values = append(values, davDigest([]byte(body)))
	}
	return resultDigest(values), rows.Err()
}

func (st *davState) outputRows(id, layout string, src translationInput) (map[string]TranslationBlock, error) {
	prefix := resultPrefix(id, layout)
	expected := map[string]TranslationBlock{}
	for _, t := range src.translationItems() {
		expected[t.BlockID+":"+t.SourceHash] = t
	}
	rows := map[string]TranslationBlock{}
	for _, k := range slices.Sorted(maps.Keys(st.Outputs.Values)) {
		v := st.Outputs.Values[k]
		if v == "" || !strings.HasPrefix(k, prefix) {
			continue
		}
		var t TranslationBlock
		if !validOutputKey(k, v) || json.Unmarshal([]byte(v), &t) != nil {
			return nil, davInvalid
		}
		name := t.BlockID + ":" + t.SourceHash
		item, ok := expected[name]
		if !ok || item.Conversion != t.Conversion || t.Group != nil && !blockIDPattern.MatchString(t.BlockID) {
			return nil, davInvalid
		}
		// The native reader has one slot per source hash. Keep all languages
		// in the version index and prefer the native zh-CN namespace.
		if _, exists := rows[name]; !exists || t.TargetLanguage == "" || strings.EqualFold(t.TargetLanguage, "zh-CN") {
			rows[name] = t
		}
	}
	if m, ok := src.(layoutManifest); ok {
		n := len(rows)
		invalidatePDFGroups(m, rows)
		if len(rows) != n {
			return nil, davInvalid
		}
	}
	return rows, nil
}
