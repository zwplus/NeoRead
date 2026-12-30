package neoread

import (
	"database/sql"
	"errors"
	"net/http"
)

// Validate the explicit, bounded turn snapshot. Never infer extra IDs
// from a changed group or fall back to unrestricted library search.
func (s *Store) samePaperGroup(focus Document, ids []string) bool {
	if focus.Library != "papers" || focus.Type != "pdf" || len(ids) < 2 {
		return false
	}
	root := focus.SupplementOf
	if root == "" {
		root = focus.ID
	}
	hasRoot := false
	for _, id := range ids {
		if id == root {
			hasRoot = true
			continue
		}
		d, e := s.Document(id)
		if e != nil || d.SupplementOf != root {
			return false
		}
	}
	return hasRoot
}

var errSupplementConflict = errors.New("请选择独立的论文 PDF，已关联的附录请先解除关联")

// Reserve both roles even while a document is in the trash or the book
// library, so restoration can never introduce a cycle.
func linkSupplements(tx *sql.Tx, parent string, children []string) error {
	seen := map[string]bool{parent: true}
	for _, child := range children {
		if child == "" || seen[child] {
			return errSupplementConflict
		}
		seen[child] = true
		var valid bool
		err := tx.QueryRow(`
            SELECT (SELECT count(*) FROM documents WHERE id IN (?1,?2)
              AND type='pdf' AND library='papers' AND deleted_at='')=2
            AND NOT EXISTS(SELECT 1 FROM paper_supplements
              WHERE child=?1 OR parent=?2 OR (child=?2 AND parent<>?1))
        `, parent, child).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return errSupplementConflict
		}
		if _, err = tx.Exec("INSERT INTO paper_supplements(child,parent) VALUES(?,?) ON CONFLICT(child) DO NOTHING", child, parent); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) editSupplements(w http.ResponseWriter, r *http.Request) {
	parent := r.PathValue("id")
	var body struct {
		Children []string `json:"children"`
	}
	if r.Method == http.MethodPut {
		if !decode(w, r, &body) {
			return
		}
		if len(body.Children) == 0 || len(body.Children) > 31 {
			fail(w, 400, "每次请选择 1 到 31 份附录")
			return
		}
	}
	tx, err := s.Store.DB.BeginTx(r.Context(), nil)
	if err == nil {
		defer tx.Rollback()
		if r.Method == http.MethodDelete {
			// A stale dialog cannot remove a different parent's newer link.
			_, err = tx.Exec("DELETE FROM paper_supplements WHERE parent=? AND child=?", parent, r.PathValue("child"))
		} else {
			err = linkSupplements(tx, parent, body.Children)
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if errors.Is(err, errSupplementConflict) {
		fail(w, 409, err.Error())
		return
	}
	if err != nil {
		fail(w, 500, "附录关联保存失败")
		return
	}
	s.connectorRevision.Add(1)
	respond(w, 200, map[string]bool{"ok": true})
}
