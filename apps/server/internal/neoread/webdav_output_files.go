package neoread

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Hash the same chunks used by the v1 object transport. Only declared files
// may be sent; never walk a cache (which can contain logs and chat material).
func resultBlob(filename string) (davBlob, error) {
	var b davBlob
	fi, e := os.Lstat(filename)
	if e != nil {
		return b, e
	}
	if !fi.Mode().IsRegular() || fi.Size() < 1 || fi.Size() > maxImportBytes {
		return b, davInvalid
	}
	f, e := os.Open(filename)
	if e != nil {
		return b, e
	}
	defer f.Close()
	b.Size = fi.Size()
	h := sha256.New()
	for left := b.Size; left > 0; {
		part := sha256.New()
		n, e := io.CopyN(io.MultiWriter(h, part), f, min(left, int64(davChunk)))
		if e != nil {
			return b, e
		}
		b.Parts = append(b.Parts, hex.EncodeToString(part.Sum(nil)))
		left -= n
	}
	b.Hash = hex.EncodeToString(h.Sum(nil))
	return b, nil
}

func resultPDF(root, original string) (layoutManifest, error) {
	file := filepath.Join(root, "manifest.json")
	m, e := readValidatedLayout(file)
	if e != nil {
		return m, e
	}
	data, e := os.ReadFile(file)
	if e != nil {
		return m, e
	}
	var header struct {
		InputSHA256   string
		SchemaVersion int
		Blocks        []json.RawMessage
	}
	if json.Unmarshal(data, &header) != nil || header.SchemaVersion > 1 || header.InputSHA256 != "" && header.InputSHA256 != original || len(header.Blocks) != len(m.Blocks) || m.Pages > 1000000 {
		return m, davInvalid
	}
	seen := map[string]bool{}
	parsed := map[int]bool{}
	for _, p := range m.ParsedPages {
		if parsed[p] || p < 1 || p > m.Pages {
			return m, davInvalid
		}
		parsed[p] = true
	}
	for _, b := range m.Blocks {
		if seen[b.ID] || len(parsed) > 0 && !parsed[b.Page] {
			return m, davInvalid
		}
		seen[b.ID] = true
	}
	return m, nil
}

func outputFolder(root, id, kind string) string {
	dir := filepath.Join(root, "cache", id)
	if kind == "pdf" {
		return filepath.Join(dir, "analysis")
	}
	return dir
}

type outputFileMemo struct {
	Modified int64
	Blob     davBlob
}

// Keyed by document-relative role. Avoid reading every PDF and crop on each
// timer tick. The receiver still verifies actual bytes before installing.
func cachedResultBlob(memo map[string]outputFileMemo, key, file string) (davBlob, error) {
	fi, e := os.Lstat(file)
	if e != nil {
		return davBlob{}, e
	}
	if !fi.Mode().IsRegular() {
		return davBlob{}, davInvalid
	}
	hit, ok := memo[key]
	if ok && hit.Modified == fi.ModTime().UnixNano() && hit.Blob.Size == fi.Size() {
		return hit.Blob, nil
	}
	b, e := resultBlob(file)
	if e != nil {
		return b, e
	}
	memo[key] = outputFileMemo{fi.ModTime().UnixNano(), b}
	return b, nil
}
func (s *Server) localOutput(doc Document, memo map[string]outputFileMemo) (davLayout, translationInput, map[string]string, error) {
	var out davLayout
	root := outputFolder(s.Store.Root, doc.ID, doc.Type)
	if _, e := os.Stat(filepath.Join(root, "manifest.json")); errors.Is(e, os.ErrNotExist) {
		return out, nil, nil, nil
	}
	if _, e := realDirectory(root); e != nil {
		return out, nil, nil, e
	}
	orig, e := cachedResultBlob(memo, doc.ID+"/original", s.Store.File(doc))
	if e != nil || !strings.HasPrefix(orig.Hash, doc.ID) {
		return out, nil, nil, davInvalid
	}
	out = davLayout{Format: 1, Original: orig.Hash, Kind: doc.Type, Files: map[string]davBlob{}}
	files := map[string]string{}
	add := func(name string, optional bool) error {
		filename := filepath.Join(root, filepath.FromSlash(name))
		if _, e := realDirectory(filepath.Dir(filename)); e != nil {
			if optional && os.IsNotExist(e) {
				return nil
			}
			return e
		}
		blob, e := cachedResultBlob(memo, doc.ID+"/"+name, filename)
		if optional && os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		files[name] = filename
		out.Files[name] = blob
		return nil
	}
	if e = add("manifest.json", false); e != nil {
		return out, nil, nil, e
	}
	var src translationInput
	switch doc.Type {
	case "pdf":
		m, e := resultPDF(root, orig.Hash)
		if e != nil {
			return out, nil, nil, e
		}
		src = m
		out.PagesDone = m.Pages
		if len(m.ParsedPages) > 0 {
			out.PagesDone = len(m.ParsedPages)
		}
		if e = add("paper.md", true); e != nil {
			return out, nil, nil, e
		}
		for _, block := range m.Blocks {
			if block.Image != "" {
				if e = add(block.Image, false); e != nil {
					return out, nil, nil, e
				}
			}
		}
	case "epub":
		if e = add("positions.json", false); e != nil {
			return out, nil, nil, e
		}
		blocks, e := s.Store.readEPUBBlocksAt(root)
		if e != nil {
			return out, nil, nil, e
		}
		out.Structure = resultDigest(blocks)
		src = blocks
		for _, block := range blocks {
			if block.Image != "" && epubBlockIDPattern.MatchString(block.ID) {
				if e = add(epubRasterDir+"/"+block.ID+".png", true); e != nil {
					return out, nil, nil, e
				}
			}
		}
	default:
		return out, nil, nil, davInvalid
	}
	if e = davVerifyFile(files["manifest.json"], out.Files["manifest.json"]); e != nil {
		return out, nil, nil, davChanged
	}
	return out, src, files, nil
}

// Reuse the already synced original as the source of EPUB resources. The
// transferred Readium manifest and positions avoid reopening the parser;
// still sanitize active content at the trust boundary, just like import.
func restoreResultEPUB(source, root string) (map[string]string, error) {
	data, e := os.ReadFile(filepath.Join(root, "manifest.json"))
	if e != nil {
		return nil, e
	}
	var manifest epubReaderManifest
	if json.Unmarshal(data, &manifest) != nil || len(manifest.ReadingOrder) == 0 {
		return nil, davInvalid
	}
	data, e = os.ReadFile(filepath.Join(root, "positions.json"))
	if e != nil {
		return nil, e
	}
	var positions struct {
		Positions []json.RawMessage
		Total     int
	}
	if json.Unmarshal(data, &positions) != nil || len(positions.Positions) == 0 || positions.Total != 0 && positions.Total != len(positions.Positions) {
		return nil, davInvalid
	}
	z, e := zip.OpenReader(source)
	if e != nil {
		return nil, e
	}
	defer z.Close()
	if len(z.File) > 10000 {
		return nil, davInvalid
	}
	need := map[string]bool{}
	active := map[string]bool{}
	for _, link := range append(manifest.Resources, manifest.ReadingOrder...) {
		name, e := safeResource(link.Href)
		if e != nil {
			return nil, davInvalid
		}
		switch strings.ToLower(strings.Split(link.Type, ";")[0]) {
		case "text/html", "application/xhtml+xml", "image/svg+xml":
			active[name] = true
		}
	}
	for _, link := range manifest.ReadingOrder {
		name, _ := safeResource(link.Href)
		need[name] = true
	}
	texts := map[string]string{}
	var total uint64
	for _, file := range z.File {
		if file.FileInfo().IsDir() {
			continue
		}
		name, e := safeResource(file.Name)
		if e != nil || file.UncompressedSize64 > 32<<20 || name == "manifest.json" || name == "positions.json" || strings.HasPrefix(name, "block-images/") {
			return nil, davInvalid
		}
		total += file.UncompressedSize64
		if total > maxImportBytes {
			return nil, davInvalid
		}
		ext := strings.ToLower(path.Ext(name))
		if ext == ".js" {
			continue
		}
		r, e := file.Open()
		if e != nil {
			return nil, e
		}
		body, e := io.ReadAll(io.LimitReader(r, (32<<20)+1))
		r.Close()
		if e != nil || len(body) > 32<<20 {
			return nil, davInvalid
		}
		if active[name] || ext == ".html" || ext == ".htm" || ext == ".xhtml" || ext == ".svg" {
			var text string
			body, text, e = sanitizeContent(body)
			if e != nil {
				return nil, e
			}
			if need[name] {
				texts[name] = text
			}
		}
		delete(need, name)
		target := filepath.Join(root, filepath.FromSlash(name))
		if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
			return nil, e
		}
		if e = os.WriteFile(target, body, 0600); e != nil {
			return nil, e
		}
	}
	if len(need) > 0 {
		return nil, davInvalid
	}
	return texts, nil
}

type davPreparedOutput struct {
	texts    map[string]string
	src      translationInput
	rows     map[string]TranslationBlock
	revision string
	reuse    bool
}

func (s *Store) prepareDAVOutput(ctx context.Context, d *davClient, id, kind, source, dest string) (*davPreparedOutput, error) {
	raw := d.outputs.Outputs.Values[id+"/layout"]
	var layout davLayout
	if !validOutputKey(id+"/layout", raw) || json.Unmarshal([]byte(raw), &layout) != nil || layout.Kind != kind {
		return nil, davInvalid
	}
	orig, e := resultBlob(source)
	if e != nil || orig.Hash != layout.Original {
		return nil, davInvalid
	}
	root := dest
	if kind == "pdf" {
		root = filepath.Join(dest, "analysis")
	}
	if d.sameLayout[id] == raw {
		p := &davPreparedOutput{revision: davDigest([]byte(raw)), reuse: true}
		current := outputFolder(s.Root, id, kind)
		if kind == "pdf" {
			p.src, e = resultPDF(current, orig.Hash)
		} else {
			p.src, e = s.readEPUBBlocksAt(current)
		}
		if e != nil {
			return nil, e
		}
		p.rows, e = d.outputs.outputRows(id, raw, p.src)
		return p, e
	}
	if e = os.MkdirAll(root, 0700); e != nil {
		return nil, e
	}
	p := &davPreparedOutput{revision: davDigest([]byte(raw))}
	// Only names derived from validated manifests are ever materialized.
	used := map[string]bool{}
	var total int64
	get := func(name string) error {
		b, ok := layout.Files[name]
		if !ok || used[name] || b.Size < 1 || b.Size > maxImportBytes || !filepath.IsLocal(filepath.FromSlash(name)) {
			return davInvalid
		}
		total += b.Size
		if total > 2<<30 {
			return davInvalid
		}
		used[name] = true
		filename := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(filename), 0700); e != nil {
			return e
		}
		local := filepath.Join(outputFolder(s.Root, id, kind), filepath.FromSlash(name))
		if davVerifyFile(local, b) == nil {
			data, e := os.ReadFile(local)
			if e != nil || davDigest(data) != b.Hash {
				return davChanged
			}
			if e = os.WriteFile(filename, data, 0600); e != nil {
				return e
			}
		} else if e := d.download(ctx, b, filename); e != nil {
			return e
		}
		if strings.HasSuffix(name, ".png") {
			f, e := os.Open(filename)
			if e != nil {
				return e
			}
			defer f.Close()
			cfg, e := png.DecodeConfig(f)
			if e != nil || cfg.Width > 32768 || cfg.Height > 32768 {
				return davInvalid
			}
		}
		return nil
	}
	if layout.Files["manifest.json"].Size > 32<<20 {
		return nil, davInvalid
	}
	if e = get("manifest.json"); e != nil {
		return nil, e
	}
	if kind == "pdf" {
		m, e := resultPDF(root, orig.Hash)
		if e != nil {
			return nil, e
		}
		p.src = m
		if _, ok := layout.Files["paper.md"]; ok {
			if e = get("paper.md"); e != nil {
				return nil, e
			}
		}
		for _, block := range m.Blocks {
			if block.Image != "" {
				if e = get(block.Image); e != nil {
					return nil, e
				}
			}
		}
	} else {
		if e = get("positions.json"); e != nil {
			return nil, e
		}
		p.texts, e = restoreResultEPUB(source, root)
		if e != nil {
			return nil, e
		}
		blocks, e := s.readEPUBBlocksAt(root)
		if e != nil || resultDigest(blocks) != layout.Structure {
			return nil, davInvalid
		}
		p.src = blocks
		for _, block := range blocks {
			name := epubRasterDir + "/" + block.ID + ".png"
			if _, ok := layout.Files[name]; ok && block.Image != "" && epubBlockIDPattern.MatchString(block.ID) {
				if e = get(name); e != nil {
					return nil, e
				}
			}
		}
	}
	if len(used) != len(layout.Files) {
		return nil, davInvalid
	}
	p.rows, e = d.outputs.outputRows(id, raw, p.src)
	if e != nil {
		return nil, e
	}
	return p, nil
}
