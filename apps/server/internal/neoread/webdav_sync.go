package neoread

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A single writer owns each UUID directory. Sequence files are immutable,
// require no server-side locks and are discovered by number, not a potentially
// truncated directory listing. Seen records the causal context of a batch.
type davDelta struct {
	Version      int
	Device       string
	Seq, Clock   int64
	Seen         map[string]int64
	Changes      map[string]string
	Blobs        map[string]davBlob
	ResultDigest string `json:",omitempty"`
}
type davRevision struct {
	Device     string
	Seq, Clock int64
	Digest     string
}
type davState struct {
	Seen    map[string]int64
	Clock   int64
	Records map[string]davRevision
	Pending *davDelta
	Outputs *davOutputIndex `json:",omitempty"`
}

func (d *davClient) logName(b *davDelta) string {
	prefix := ""
	if d.supplementMode {
		prefix = "supplements-v1-"
	}
	if d.outputMode {
		prefix = "results-v1-"
	}
	return fmt.Sprintf("%s/%s%012d.json", b.Device, prefix, b.Seq)
}
func (b *davDelta) mark(state *davState, key, value string) {
	state.Records[key] = davRevision{b.Device, b.Seq, b.Clock, davDigest([]byte(value))}
}
func (b *davDelta) advance(st *davState) {
	st.Seen[b.Device] = b.Seq
	st.Clock = max(st.Clock, b.Clock)
}
func (s *Store) davState(scope string) (*davState, error) {
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS webdav_state(scope TEXT PRIMARY KEY, body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS webdav_output_versions(scope TEXT NOT NULL,record TEXT NOT NULL,hash TEXT NOT NULL,body TEXT NOT NULL,created TEXT NOT NULL,UNIQUE(scope,record,hash));
 CREATE TABLE IF NOT EXISTS webdav_conflicts(scope TEXT NOT NULL,created TEXT NOT NULL,record TEXT NOT NULL,local TEXT NOT NULL,remote TEXT NOT NULL);`); err != nil {
		return nil, err
	}
	st := &davState{Seen: map[string]int64{}, Records: map[string]davRevision{}}
	var body string
	err := s.DB.QueryRow("SELECT body FROM webdav_state WHERE scope=?", scope).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal([]byte(body), st) != nil || st.Seen == nil || st.Records == nil {
		return nil, davInvalid
	}
	return st, nil
}
func (s *Store) davHistory(scope string) ([]davConflict, error) {
	if _, e := s.davState(scope); e != nil {
		return nil, e
	}
	rows, e := s.DB.Query("SELECT record,created,local,remote FROM webdav_conflicts WHERE scope=? ORDER BY rowid DESC LIMIT 100", scope)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var history []davConflict
	for rows.Next() {
		var c davConflict
		if e = rows.Scan(&c.Record, &c.Created, &c.Local, &c.Remote); e != nil {
			return nil, e
		}
		history = append(history, c)
	}
	return history, rows.Err()
}
func (st *davState) save(db interface {
	Exec(string, ...any) (sql.Result, error)
}, scope string) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = db.Exec("INSERT OR REPLACE INTO webdav_state VALUES(?,?)", scope, string(b))
	return err
}

// Whitelist user-owned fields. No settings, account, token, cache, host path,
// chat or runtime tables are serialized. Empty string is a child tombstone.
func davSnapshot(tx *sql.Tx, supplements bool) (map[string]string, error) {
	out := map[string]string{}
	queries := []string{
		`SELECT id||'/file',json_object('type',type,'size',size,'created',created_at) FROM documents`,
		`SELECT id||'/meta',json_object('title',title,'author',author,'metadata',metadata) FROM documents`,
		`SELECT id||'/labels',json_object('category',category,'source',category_source,'library',library,'tags',tags,'folders',folders,'favorite',favorite) FROM documents`,
		`SELECT id||'/reading',json_object('status',reading_status,'position',coalesce(progress,''),'percentage',percentage,'opened',last_opened_at) FROM documents`,
		`SELECT id||'/trash',CASE WHEN deleted_at='' THEN 'false' ELSE 'true' END FROM documents`,
		`SELECT document_id||'/note',json_quote(body) FROM document_notes`,
		`SELECT document_id||'/annotation/'||id,body FROM annotations`,
		`SELECT document_id||'/image/'||sha256,json_quote(extension) FROM note_image_pins JOIN note_image_blobs USING(sha256)`,
		`SELECT document_id||'/attachment/'||id,json_object('id',id,'kind',kind,'title',title,'filename',filename,'mediaType',media_type,'size',size,'url',url,'createdAt',created_at,'sha256',sha256) FROM paper_attachments`,
	}
	if supplements {
		// Separate sequence space: older clients still read all library logs.
		queries = []string{queries[0], `SELECT child||'/supplement',json_quote(parent) FROM paper_supplements`}
	}
	for _, q := range queries {
		rows, err := tx.Query(q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key, value string
			if err = rows.Scan(&key, &value); err != nil {
				rows.Close()
				return nil, err
			}
			if len(key) < 34 || !davID.MatchString(key[:32]) || value == "" || !json.Valid([]byte(value)) {
				rows.Close()
				return nil, davInvalid
			}
			if strings.Contains(key, "/attachment/") {
				var a davAttachment
				if json.Unmarshal([]byte(value), &a) != nil {
					return nil, davInvalid
				}
				// Different machines can add the same attachment under different
				// local row IDs. Match immutable content or the normalized link.
				a.ID = davAttachmentID(key[:32], a.SHA, a.URL)
				key = key[:32] + "/attachment/" + a.ID
				raw, e := json.Marshal(a)
				if e != nil {
					return nil, e
				}
				value = string(raw)
			}
			out[key] = value
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
func (s *Store) davChanges(st *davState, device string, supplements bool) (*davDelta, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, err := davSnapshot(tx, supplements)
	if err != nil {
		return nil, err
	}
	b := &davDelta{Version: 1, Device: device, Changes: map[string]string{}}
	for k, v := range current {
		if supplements && strings.HasSuffix(k, "/file") {
			continue
		}
		if st.Records[k].Digest != davDigest([]byte(v)) {
			b.Changes[k] = v
		}
	}
	for k, rev := range st.Records {
		if current[k] != "" {
			continue
		}
		id := strings.SplitN(k, "/", 2)[0]
		// A local purge is never a remote purge. Do not remove annotations or
		// attachments merely because the parent disappeared on this computer.
		if current[id+"/file"] == "" {
			if !supplements && k == id+"/trash" && rev.Digest != davDigest([]byte("true")) {
				b.Changes[k] = "true"
			}
		} else if rev.Digest != davDigest(nil) {
			b.Changes[k] = ""
		}
	}
	return b, nil
}

type davFile struct {
	Type, Created string
	Size          int64
}
type davAttachment struct {
	PaperAttachment
	SHA string `json:"sha256"`
}

func davAttachmentID(document, hash, link string) string {
	return davDigest([]byte(document + "\x00" + hash + "\x00" + link))[:32]
}
func davResource(k, v string) (string, string, error) {
	id, key, _ := strings.Cut(k, "/")
	if !davID.MatchString(id) {
		return "", "", davInvalid
	}
	if v == "" {
		return "", "", nil
	}
	switch {
	case key == "file":
		var file davFile
		if json.Unmarshal([]byte(v), &file) != nil || (file.Type != "pdf" && file.Type != "epub") || file.Size < 1 || file.Size > maxImportBytes {
			return "", "", davInvalid
		}
		return id, file.Type, nil
	case strings.HasPrefix(key, "image/"):
		hash := strings.TrimPrefix(key, "image/")
		if !validAttachmentBlobHash(hash) {
			return "", "", davInvalid
		}
		return hash, "blob", nil
	case strings.HasPrefix(key, "attachment/"):
		var a davAttachment
		if json.Unmarshal([]byte(v), &a) != nil {
			return "", "", davInvalid
		}
		if a.Kind == "file" {
			if !validAttachmentBlobHash(a.SHA) {
				return "", "", davInvalid
			}
			return a.SHA, "blob", nil
		}
	}
	return "", "", nil
}
func (s *Store) davPath(hash, kind string) string {
	if kind == "blob" {
		return filepath.Join(s.Root, "attachments", hash)
	}
	return s.File(Document{ID: hash, Type: kind})
}
func (s *Store) pushDAV(ctx context.Context, d *davClient, st *davState, b *davDelta) error {
	if st.Pending == nil {
		// Guard against a restored local database reusing an old sequence
		// number even on servers that ignore conditional writes.
		if _, status, e := d.request(ctx, "HEAD", d.logName(b), nil, 0); e != nil {
			return e
		} else if status != 404 {
			return davError("检测到重复的设备序号。请先备份本机书库，再移除本机配置并重新连接。")
		}
		if !d.outputMode {
			for k, v := range b.Changes {
				hash, kind, e := davResource(k, v)
				if e != nil {
					return e
				}
				if hash == "" || b.Blobs[hash].Hash != "" {
					continue
				}
				filename := s.davPath(hash, kind)
				if info, e := os.Lstat(filename); e != nil || !info.Mode().IsRegular() {
					return davInvalid
				}
				if len(b.Blobs) == 0 {
					if e = d.mkdir(ctx, "objects"); e != nil {
						return e
					}
				}
				blob, e := d.upload(ctx, filename, hash)
				if e != nil {
					return e
				}
				b.Blobs[hash] = blob
			}
		}
	}
	if d.outputMode {
		b.ResultDigest = ""
		b.ResultDigest = resultDigest(b)
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(data) > davMaxLog {
		return davError("单次同步记录超过 64 MiB，请缩小本次变更范围。")
	}
	if st.Pending == nil {
		// Journal the exact batch before PUT in case the response is lost.
		st.Pending = b
		if err = st.save(s.DB, d.scope()); err != nil {
			return err
		}
	} else {
		existing, status, e := d.request(ctx, "GET", d.logName(b), nil, davMaxLog)
		if e != nil {
			return e
		}
		if status != 404 && (status != 200 || string(existing) != string(data)) {
			return davInvalid
		}
		if status == 200 {
			return s.finishDAV(d, st, b)
		}
	}
	if err = d.put(ctx, d.logName(b), data); err != nil {
		return err
	}
	return s.finishDAV(d, st, b)
}
func (s *Store) finishDAV(d *davClient, st *davState, b *davDelta) error {
	for k, v := range b.Changes {
		b.mark(st, k, v)
		if d.outputMode {
			st.Outputs.Values[k] = v
		}
	}
	b.advance(st)
	st.Pending = nil
	if d.outputMode {
		tx, err := s.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = archiveResults(tx, d.libraryScope(), b); err != nil {
			return err
		}
		if err = st.save(tx, d.scope()); err != nil {
			return err
		}
		return tx.Commit()
	}
	return st.save(s.DB, d.scope())
}
func davBatches(changes map[string]string) []map[string]string {
	var batches []map[string]string
	var batch map[string]string
	var previous string
	var docs, size int
	for _, k := range slices.Sorted(maps.Keys(changes)) {
		id, _, _ := strings.Cut(k, "/")
		if id != previous {
			if batch == nil || docs >= 24 || size >= 8<<20 {
				batch = map[string]string{}
				batches = append(batches, batch)
				docs, size = 0, 0
			}
			previous = id
			docs++
		}
		batch[k] = changes[k]
		size += len(changes[k])
	}
	return batches
}

func (s *Server) syncDAV(ctx context.Context, d *davClient, devices []string, result *davResult) error {
	d.outputs = nil
	if d.cfg.Results {
		d.outputMode = true
		err := s.syncDAVLane(ctx, d, devices, result)
		d.outputMode = false
		if err != nil {
			return err
		}
		devices = append(slices.Clone(devices), d.cfg.Device)
	}
	if err := s.syncDAVLane(ctx, d, devices, result); err != nil {
		return err
	}
	// Both endpoints must arrive before their association. The library
	// lane already created the device directory, including on first sync.
	d.supplementMode = true
	err := s.syncDAVLane(ctx, d, append(slices.Clone(devices), d.cfg.Device), result)
	d.supplementMode = false
	if err != nil {
		return err
	}
	if d.outputs != nil {
		return s.installDAVOutputs(ctx, d, result)
	}
	return nil
}

func (s *Server) syncDAVLane(ctx context.Context, d *davClient, devices []string, result *davResult) error {
	st, err := s.Store.davState(d.scope())
	if err != nil {
		return err
	}
	device := d.cfg.Device
	if !d.outputMode && !d.supplementMode {
		d.libraryRecords = st.Records
	}
	if d.outputMode {
		d.outputs = st
		if st.Outputs == nil {
			st.Outputs = newDAVOutputIndex()
		}
		if st.Outputs.Values == nil || st.Outputs.Before == nil {
			return davInvalid
		}
		for k := range st.Outputs.Values {
			if len(k) < 34 || !davID.MatchString(k[:32]) {
				return davInvalid
			}
		}
	}
	for id, n := range st.Seen {
		if n > 0 && !slices.Contains(devices, id) {
			return davError("已知设备目录缺失，请检查云端历史，未执行删除。")
		}
	}
	if !slices.Contains(devices, device) {
		if err = d.mkdir(ctx, device); err != nil {
			return err
		}
	}
	if st.Pending != nil {
		result.Sent += len(st.Pending.Changes)
		if err = s.Store.pushDAV(ctx, d, st, st.Pending); err != nil {
			return err
		}
	}
	var b *davDelta
	if d.outputMode {
		b, err = s.outputChanges(ctx, d)
	} else {
		b, err = s.Store.davChanges(st, device, d.supplementMode)
	}
	if err != nil {
		return err
	}
	if d.supplementMode {
		// A PDF added during the original-file pass is not yet portable.
		// Retry after publishing its original rather than emitting a dangling link.
		for k, v := range b.Changes {
			if v == "" {
				continue
			}
			var parent string
			if json.Unmarshal([]byte(v), &parent) != nil {
				return davInvalid
			}
			if d.libraryRecords[k[:32]+"/file"].Digest == "" || d.libraryRecords[parent+"/file"].Digest == "" {
				return davChanged
			}
		}
	}
	// Bound replay and checkpoint long initial uploads. A document and all
	// its new children must reach peers in the same transaction.
	for _, batch := range davBatches(b.Changes) {
		b.Changes = batch
		b.Seq = st.Seen[device] + 1
		b.Clock = st.Clock + 1
		b.Seen = maps.Clone(st.Seen)
		b.Blobs = map[string]davBlob{}
		if err = s.Store.pushDAV(ctx, d, st, b); err != nil {
			return err
		}
		result.Sent += len(batch)
	}
	// Pull in causal order, even when devices are listed in a different order.
	waiting := map[string]*davDelta{}
	finished := map[string]bool{device: true}
	for {
		advanced := false
		for _, id := range devices {
			if finished[id] {
				continue
			}
			next := st.Seen[id] + 1
			change := waiting[id]
			if change == nil {
				change = &davDelta{Device: id, Seq: next}
				data, status, e := d.request(ctx, "GET", d.logName(change), nil, davMaxLog)
				if e != nil {
					return e
				}
				if status == 404 {
					finished[id] = true
					continue
				}
				var decoded davDelta
				if status != 200 || json.Unmarshal(data, &decoded) != nil || decoded.Version != 1 || decoded.Device != id || decoded.Seq != next || decoded.Seen[id] != next-1 || decoded.Clock <= 0 || len(decoded.Changes) == 0 {
					return davInvalid
				}
				if d.outputMode {
					digest := decoded.ResultDigest
					decoded.ResultDigest = ""
					if digest != resultDigest(&decoded) {
						return davInvalid
					}
				}
				change = &decoded
				waiting[id] = change
			}
			ready := true
			for author, n := range change.Seen {
				if st.Seen[author] < n {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			if d.outputMode {
				err = s.Store.mergeOutputDelta(d, change, result)
			} else {
				err = s.applyDAV(ctx, d, st, change, result)
			}
			if err != nil {
				return err
			}
			delete(waiting, id)
			advanced = true
		}
		if !advanced {
			if len(waiting) > 0 {
				return davError("远端记录尚未完整，请稍后重试。")
			}
			return nil
		}
	}
}
